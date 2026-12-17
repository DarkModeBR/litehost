// Package panelbackup backs up the panel itself — its database, the key that opens the bots'
// variables and the HTTPS certificates — to a machine in another cloud account every day, and
// restores such a backup on a new machine (litehost-panel restore-backup).
//
// A backup is a zip with manifest.json, panel.db (a VACUUM INTO copy of the live database),
// secret.key and acme/* (the certificate cache). It is streamed: the database copy goes to a
// temporary file in the data dir and from there into the zip writer, so memory stays small
// whatever the database's size.
package panelbackup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"litehost/internal/panel/secret"
)

// FormatVersion is the version of the backup zip's layout (manifest.json "version").
const FormatVersion = 1

// PanelVersion is the panel build recorded in new manifests (set by main).
var PanelVersion = "dev"

// Manifest describes a panel backup (manifest.json).
type Manifest struct {
	Version      int       `json:"version"`
	PanelVersion string    `json:"panelVersion,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	Domain       string    `json:"domain"`

	// DroppedTombstones (Restore only, never in the zip): the pending bot-copy deletions
	// ("<bot>@<machine>") the restored database carried and Restore cleared.
	DroppedTombstones []string `json:"-"`
}

const (
	dbName       = "panel.db"
	keyName      = "secret.key"
	manifestName = "manifest.json"
	acmeDir      = "acme"

	keySize        = 32
	maxManifest    = 64 << 10
	maxAcmeFile    = 1 << 20
	maxAcmeTotal   = 64 << 20
	maxDB          = 8 << 30
	maxEntries     = 10000
	copyBuffer     = 32 << 10
	spaceFactorNum = 12 // free space needed = 1.2 × what is copied
	spaceFactorDen = 10
)

var (
	// ErrExists: the data dir already has a panel.db and force was not given.
	ErrExists = errors.New("Já existe um painel nesta pasta (panel.db). Use --force para substituir: os arquivos atuais ficam guardados com o sufixo .antes-restauracao-<data>.")

	errNoDiskSnapshot = errors.New("Espaço em disco insuficiente para copiar o banco do painel.")
	errNoDiskRestore  = errors.New("Espaço em disco insuficiente para restaurar o backup do painel.")
	errNotBackup      = errors.New("O arquivo não é um backup do painel LiteHost.")
)

// diskFree returns the bytes free for writes on the filesystem holding path (test hook).
var diskFree = statFree

// rename moves a file in the restore swap (test hook).
var rename = os.Rename

// CheckSpace reports whether dataDir has room for the temporary copy of the database that a
// snapshot makes (1.2 × panel.db and its WAL).
func CheckSpace(dataDir string) error {
	var need uint64
	for _, name := range []string{dbName, dbName + "-wal"} {
		if fi, err := os.Stat(filepath.Join(dataDir, name)); err == nil {
			need += uint64(fi.Size())
		}
	}
	need = need * spaceFactorNum / spaceFactorDen
	free, err := diskFree(dataDir)
	if err != nil {
		return fmt.Errorf("Não foi possível ver o espaço livre em disco: %v", err)
	}
	if free < need {
		return errNoDiskSnapshot
	}
	return nil
}

// Snapshot writes a backup zip of the panel whose database is db and whose files are in
// dataDir to w: the database is copied with VACUUM INTO to a temporary file in dataDir (removed
// on every path) and streamed from there. Nothing is written to w when the copy itself fails.
func Snapshot(ctx context.Context, db *sql.DB, dataDir string, w io.Writer) error {
	if err := CheckSpace(dataDir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dataDir, ".snapshot-")
	if err != nil {
		return fmt.Errorf("Falha ao preparar a cópia do banco do painel: %v", err)
	}
	defer os.RemoveAll(tmp)
	dbCopy := filepath.Join(tmp, dbName)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dbCopy); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, syscall.ENOSPC) || strings.Contains(err.Error(), "full") {
			return errNoDiskSnapshot
		}
		return fmt.Errorf("Falha ao copiar o banco do painel: %v", err)
	}
	var domain string
	if err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='domain'`).Scan(&domain); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("Falha ao ler o domínio do painel: %v", err)
	}
	m, _ := json.MarshalIndent(Manifest{Version: FormatVersion, PanelVersion: PanelVersion, CreatedAt: time.Now().UTC(), Domain: domain}, "", "  ")

	zw := zip.NewWriter(w)
	buf := make([]byte, copyBuffer)
	add := func(name, path string, body []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
		hdr.SetMode(0o600)
		zf, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		if body != nil {
			_, err = zf.Write(body)
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.CopyBuffer(zf, ctxReader{ctx, f}, buf)
		return err
	}
	if err := add(manifestName, "", m); err != nil {
		return err
	}
	if err := add(dbName, dbCopy, nil); err != nil {
		return err
	}
	if err := os.Remove(dbCopy); err != nil { // free the space before the rest is sent
		return err
	}
	if err := add(keyName, filepath.Join(dataDir, keyName), nil); err != nil {
		return err
	}
	acme := filepath.Join(dataDir, acmeDir)
	err = filepath.WalkDir(acme, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() { // dirs are implied by their files; links and devices skipped
			return nil
		}
		rel, err := filepath.Rel(acme, p)
		if err != nil {
			return err
		}
		return add(acmeDir+"/"+filepath.ToSlash(rel), p, nil)
	})
	if err != nil {
		return err
	}
	return zw.Close()
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// allowedName reports whether a zip entry may be restored: panel.db, secret.key,
// manifest.json, or a file under acme/ with a clean relative path.
func allowedName(name string) bool {
	switch name {
	case dbName, keyName, manifestName:
		return true
	}
	rest, ok := strings.CutPrefix(name, acmeDir+"/")
	return ok && rest != "" && !strings.ContainsAny(rest, `\:`) && fs.ValidPath(rest)
}

// entryLimit is the largest a restored entry may be.
func entryLimit(name string) int64 {
	switch name {
	case dbName:
		return maxDB
	case keyName:
		return keySize
	case manifestName:
		return maxManifest
	}
	return maxAcmeFile
}

// checkEntries validates every entry of the zip before anything is written: only allowed
// names, regular files, no duplicates, sizes within limits, and the three required files.
func checkEntries(files []*zip.File) (map[string]*zip.File, error) {
	if len(files) > maxEntries {
		return nil, errNotBackup
	}
	out := make(map[string]*zip.File, len(files))
	var acme uint64
	for _, f := range files {
		if !allowedName(f.Name) || !f.Mode().IsRegular() {
			return nil, fmt.Errorf("O backup tem um arquivo que não pode ser restaurado: %q.", f.Name)
		}
		if _, dup := out[f.Name]; dup {
			return nil, fmt.Errorf("O backup tem o arquivo %q repetido.", f.Name)
		}
		if f.UncompressedSize64 > uint64(entryLimit(f.Name)) {
			return nil, fmt.Errorf("O arquivo %q do backup é grande demais.", f.Name)
		}
		if strings.HasPrefix(f.Name, acmeDir+"/") {
			if acme += f.UncompressedSize64; acme > maxAcmeTotal {
				return nil, errors.New("Os certificados do backup são grandes demais.")
			}
		}
		out[f.Name] = f
	}
	for _, need := range []string{manifestName, dbName, keyName} {
		if out[need] == nil {
			return nil, fmt.Errorf("O backup não tem o arquivo %s.", need)
		}
	}
	return out, nil
}

func parseManifest(f *zip.File) (Manifest, error) {
	rc, err := f.Open()
	if err != nil {
		return Manifest{}, errNotBackup
	}
	defer rc.Close()
	var m Manifest
	b, err := io.ReadAll(io.LimitReader(rc, maxManifest+1))
	if err != nil || len(b) > maxManifest || json.Unmarshal(b, &m) != nil || m.Version < 1 {
		return Manifest{}, errors.New("O manifest.json do backup é inválido.")
	}
	if m.Version > FormatVersion {
		return Manifest{}, errors.New("Este backup foi feito por uma versão mais nova do LiteHost; atualize o painel antes de restaurar.")
	}
	return m, nil
}

// ReadManifest returns the manifest of a panel backup zip.
func ReadManifest(zipPath string) (Manifest, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return Manifest{}, errNotBackup
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == manifestName {
			return parseManifest(f)
		}
	}
	return Manifest{}, fmt.Errorf("O backup não tem o arquivo %s.", manifestName)
}

// Check validates a panel backup zip without restoring it: the same entry rules as Restore,
// a readable manifest, and every entry read to the end (so a damaged or cut zip fails its
// CRC here, before an installation spends minutes on other steps). The database itself is
// only checked (integrity_check, key) by Restore.
func Check(zipPath string) (Manifest, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return Manifest{}, errNotBackup
	}
	defer zr.Close()
	files, err := checkEntries(zr.File)
	if err != nil {
		return Manifest{}, err
	}
	m, err := parseManifest(files[manifestName])
	if err != nil {
		return Manifest{}, err
	}
	buf := make([]byte, copyBuffer)
	for name, f := range files {
		rc, err := f.Open()
		if err != nil {
			return Manifest{}, errNotBackup
		}
		limit := entryLimit(name)
		n, err := io.CopyBuffer(io.Discard, io.LimitReader(rc, limit+1), buf)
		rc.Close()
		if err != nil {
			return Manifest{}, fmt.Errorf("O arquivo %q do backup está danificado: %v", name, err)
		}
		if n > limit {
			return Manifest{}, fmt.Errorf("O arquivo %q do backup é grande demais.", name)
		}
		if name == keyName && n != keySize {
			return Manifest{}, errors.New("A chave secret.key do backup é inválida.")
		}
	}
	return m, nil
}

// Restore puts the panel backup zipPath in dataDir: it validates every entry, unpacks into a
// temporary dir inside dataDir, checks that panel.db opens, passes PRAGMA integrity_check and
// that secret.key opens its sealed values, and only then swaps the files in. It refuses when
// dataDir already has a panel.db, unless force: the current files (panel.db with its -wal and
// -shm, secret.key, acme/) are then kept as <name>.antes-restauracao-<AAAAMMDD-HHMMSS>.
// Files are written 0600 and dirs 0700; when run as root they get dataDir's owner.
// The panel must not be running (the caller checks).
func Restore(zipPath, dataDir string, force bool) (Manifest, error) {
	if _, err := os.Lstat(filepath.Join(dataDir, journalName)); err == nil {
		return Manifest{}, errors.New("Uma restauração anterior foi interrompida no meio; rode Recover (o restore-backup e o painel fazem isso ao iniciar) antes de restaurar de novo.")
	}
	dbPath := filepath.Join(dataDir, dbName)
	if _, err := os.Lstat(dbPath); err == nil && !force {
		return Manifest{}, ErrExists
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return Manifest{}, errNotBackup
	}
	defer zr.Close()
	files, err := checkEntries(zr.File)
	if err != nil {
		return Manifest{}, err
	}
	m, err := parseManifest(files[manifestName])
	if err != nil {
		return Manifest{}, err
	}
	var need uint64
	for _, f := range files {
		need += f.UncompressedSize64
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return Manifest{}, err
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return Manifest{}, err
	}
	if free, err := diskFree(dataDir); err == nil && free < need*spaceFactorNum/spaceFactorDen {
		return Manifest{}, errNoDiskRestore
	}
	staging, err := os.MkdirTemp(dataDir, ".restore-")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(staging)
	if err := os.Chmod(staging, 0o700); err != nil {
		return Manifest{}, err
	}
	// Everything a restore creates in the data dir belongs to the data dir's owner from the
	// start: if a root restore-backup is interrupted, the panel (its own user) can still undo
	// it and sweep the staging dir.
	if err := chownLike(dataDir, staging); err != nil {
		return Manifest{}, err
	}
	for name, f := range files {
		if name == manifestName {
			continue
		}
		if err := extract(f, staging, dataDir); err != nil {
			return Manifest{}, err
		}
	}
	domain, err := verify(filepath.Join(staging, dbName), filepath.Join(staging, keyName))
	if err != nil {
		return Manifest{}, err
	}
	if m.Domain == "" {
		m.Domain = domain
	} else if m.Domain != domain {
		return Manifest{}, fmt.Errorf("O domínio do manifest.json (%s) não confere com o do banco (%s).", m.Domain, domain)
	}
	dropped, err := clearTombstones(filepath.Join(staging, dbName))
	if err != nil {
		return Manifest{}, err
	}
	m.DroppedTombstones = dropped
	if err := swapIn(staging, dataDir); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// extract writes one validated entry under dir (0600 files, 0700 dirs, owned like dataDir),
// enforcing its size limit on the bytes actually read.
func extract(f *zip.File, dir, dataDir string) (err error) {
	dst := filepath.Join(dir, filepath.FromSlash(f.Name))
	if err := mkdirs(dir, filepath.Dir(dst), dataDir); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return errNotBackup
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := chownLike(dataDir, dst); err != nil {
		out.Close()
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	limit := entryLimit(f.Name)
	n, err := io.CopyBuffer(out, io.LimitReader(rc, limit+1), make([]byte, copyBuffer))
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			return errNoDiskRestore
		}
		return fmt.Errorf("Falha ao extrair %s do backup: %v", f.Name, err)
	}
	if n > limit {
		return fmt.Errorf("O arquivo %q do backup é grande demais.", f.Name)
	}
	if f.Name == keyName && n != keySize {
		return errors.New("A chave secret.key do backup é inválida.")
	}
	return out.Sync()
}

// mkdirs creates dst and its parents up to root with mode 0700, owned like dataDir.
func mkdirs(root, dst, dataDir string) error {
	rel, err := filepath.Rel(root, dst)
	if err != nil || rel == "." {
		return err
	}
	p := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		p = filepath.Join(p, part)
		if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := chownLike(dataDir, p); err != nil {
			return err
		}
	}
	return nil
}

// verify opens the restored database: it must pass PRAGMA integrity_check, be a panel's
// (have its domain setting) and its sealed values must open with the restored key. It
// returns the panel's domain.
func verify(dbPath, keyPath string) (string, error) {
	box, err := secret.LoadOrCreateKey(keyPath)
	if err != nil {
		return "", errors.New("A chave secret.key do backup é inválida.")
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(dbPath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var res string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		return "", errors.New("O banco panel.db do backup está corrompido (integrity_check falhou).")
	}
	var domain string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='domain'`).Scan(&domain); err != nil || domain == "" {
		return "", errors.New("O banco do backup não é de um painel LiteHost configurado (sem domínio).")
	}
	var sealed []byte
	switch err := db.QueryRow(`SELECT value FROM bot_env LIMIT 1`).Scan(&sealed); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return "", fmt.Errorf("Falha ao ler o banco do backup: %v", err)
	default:
		if _, err := box.Open(sealed); err != nil {
			return "", errors.New("A chave secret.key do backup não abre as variáveis dos bots guardadas no banco.")
		}
	}
	return domain, nil
}

// clearTombstones empties bot_tombstones in the restored database (before it is swapped in)
// and returns what it held as "<bot>@<machine>". Those were the copies to delete on the day of
// the snapshot; by now the bot may live on that machine again (a move that finished after the
// snapshot, a move back), and the hub would delete the live copy. Leaving an orphan copy on a
// machine is the safe side: the panel never deletes what it does not know.
func clearTombstones(dbPath string) ([]string, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(dbPath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query(`SELECT bot_id, node_id FROM bot_tombstones ORDER BY bot_id, node_id`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") { // a database from before tombstones
			return nil, nil
		}
		return nil, fmt.Errorf("Falha ao ler o banco do backup: %v", err)
	}
	var out []string
	for rows.Next() {
		var bot, node string
		if err := rows.Scan(&bot, &node); err != nil {
			rows.Close()
			return nil, fmt.Errorf("Falha ao ler o banco do backup: %v", err)
		}
		out = append(out, bot+"@"+node)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("Falha ao ler o banco do backup: %v", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	if _, err := db.Exec(`DELETE FROM bot_tombstones`); err != nil {
		return nil, fmt.Errorf("Falha ao preparar o banco do backup: %v", err)
	}
	for _, t := range out {
		bot, node, _ := strings.Cut(t, "@")
		slog.Warn("marca de remoção do backup descartada; a cópia do bot fica na máquina", "bot", bot, "node", node)
	}
	return out, nil
}

// journalName is written in the data dir for the length of a restore's swap: if the machine
// stops half-way, Recover (at the panel's start, or the next restore-backup) puts the files
// that were there before back in place.
const journalName = ".restauracao-em-andamento.json"

// swapNames are the panel's files a restore replaces (the database's sidecars only move
// aside); swapIns are the ones it brings, in order (panel.db last).
var (
	swapNames = []string{dbName, dbName + "-wal", dbName + "-shm", dbName + "-journal", keyName, acmeDir}
	swapIns   = []string{keyName, acmeDir, dbName}
)

type journal struct {
	Staging string            `json:"staging"` // the staging dir's name in the data dir
	Aside   map[string]string `json:"aside"`   // file name → the name it was moved to ("" = absent)
}

// swapIn moves the current panel files aside (<name>.antes-restauracao-<ts>) and the staged
// ones into dataDir, panel.db last. A journal makes the swap recoverable: on failure it is
// undone at once; after a crash, Recover undoes it.
func swapIn(staging, dataDir string) error {
	stamp := time.Now().Format("20060102-150405")
	j := journal{Staging: filepath.Base(staging), Aside: map[string]string{}}
	for _, name := range swapNames {
		p := filepath.Join(dataDir, name)
		if _, err := os.Lstat(p); err != nil {
			j.Aside[name] = ""
			continue
		}
		to := name + ".antes-restauracao-" + stamp
		for i := 2; ; i++ {
			if _, err := os.Lstat(filepath.Join(dataDir, to)); errors.Is(err, fs.ErrNotExist) {
				break
			}
			to = fmt.Sprintf("%s.antes-restauracao-%s-%d", name, stamp, i)
		}
		j.Aside[name] = to
	}
	if err := writeJournal(dataDir, j); err != nil {
		return fmt.Errorf("Falha ao preparar a troca dos arquivos: %v", err)
	}
	fail := func(err error) error {
		if uerr := undoSwap(dataDir, j); uerr != nil {
			return fmt.Errorf("%v (e a troca não pôde ser desfeita: %v; ela será desfeita na próxima vez que o painel iniciar)", err, uerr)
		}
		return err
	}
	for _, name := range swapNames {
		if j.Aside[name] == "" {
			continue
		}
		if err := rename(filepath.Join(dataDir, name), filepath.Join(dataDir, j.Aside[name])); err != nil {
			return fail(fmt.Errorf("Falha ao guardar %s: %v", name, err))
		}
	}
	for _, name := range swapIns {
		from := filepath.Join(staging, name)
		if _, err := os.Lstat(from); err != nil {
			continue // no acme/ in the backup
		}
		to := filepath.Join(dataDir, name)
		if err := rename(from, to); err != nil {
			return fail(fmt.Errorf("Falha ao colocar %s no lugar: %v", name, err))
		}
		if err := chownLike(dataDir, to); err != nil {
			return fail(fmt.Errorf("Falha ao ajustar o dono de %s: %v", name, err))
		}
	}
	syncDir(dataDir)
	if err := os.Remove(filepath.Join(dataDir, journalName)); err != nil {
		return fmt.Errorf("Falha ao concluir a troca dos arquivos: %v", err)
	}
	syncDir(dataDir)
	return nil
}

func writeJournal(dataDir string, j journal) error {
	b, _ := json.Marshal(j)
	tmp := filepath.Join(dataDir, journalName+".tmp")
	// The data dir belongs to the panel's user: whatever is at tmp (a leftover, or a link put
	// there) is removed, and the file is created anew, never through a link.
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollow, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := chownLike(dataDir, tmp); err != nil { // the panel's user must be able to read it
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dataDir, journalName)); err != nil {
		return err
	}
	syncDir(dataDir)
	return nil
}

// undoSwap puts back what a swap moved aside and removes what it brought in (a file that was
// absent before the swap can only have come from the backup), then drops the journal.
func undoSwap(dataDir string, j journal) error {
	var errs []error
	for _, name := range swapNames {
		p := filepath.Join(dataDir, name)
		aside := j.Aside[name]
		if aside == "" {
			if isSwapIn(name) {
				if err := os.RemoveAll(p); err != nil {
					errs = append(errs, err)
				}
			}
			continue
		}
		if !validAside(name, aside) {
			errs = append(errs, fmt.Errorf("nome inválido no diário da restauração: %q", aside))
			continue
		}
		ap := filepath.Join(dataDir, aside)
		if _, err := os.Lstat(ap); err != nil {
			continue // never moved: the old file is still in place
		}
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(ap, p); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dataDir, journalName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	syncDir(dataDir)
	return nil
}

func isSwapIn(name string) bool {
	for _, n := range swapIns {
		if n == name {
			return true
		}
	}
	return false
}

// validAside accepts only the names swapIn gives (a journal is never trusted to move
// anything outside the data dir).
func validAside(name, aside string) bool {
	rest, ok := strings.CutPrefix(aside, name+".antes-restauracao-")
	return ok && rest != "" && !strings.ContainsAny(rest, `/\:`) && !strings.Contains(rest, "..")
}

// Recovery is what Recover did.
type Recovery struct {
	// Repaired: a restore stopped in the middle of its swap was undone.
	Repaired bool
	// Leftovers are temporary dirs that could not be removed (e.g. left by a root
	// restore-backup and seen by the panel's user): only disk space, never a reason to stop.
	Leftovers []string
}

// interrupted is the error for an interrupted restore that this process cannot undo (its
// journal or files belong to root and the panel runs as its own user).
func interrupted(dataDir string, cause error) error {
	return fmt.Errorf("Restauração interrompida em %s e não foi possível desfazê-la daqui (%v): rode `sudo litehost-panel restore-backup --force --data %s <zip>` de novo (ou `sudo chown -R litehost:litehost %s` e reinicie o painel para desfazê-la).", dataDir, cause, dataDir, dataDir)
}

// readJournal and removeAll are Recover's file access (test hooks).
var (
	readJournal = os.ReadFile
	removeAll   = os.RemoveAll
)

// Recover makes dataDir safe to open: a restore that stopped in the middle of its swap is
// undone (the files that were there before go back), and the temporary dirs a crash can
// leave (.snapshot-*, .restore-*, each with a copy of the database) are removed. A journal
// that can't be read, is incomplete, or whose swap can't be undone is an error: the caller
// must not open the database. Call it holding the data dir's lock, before the database is
// opened.
func Recover(dataDir string) (Recovery, error) {
	var out Recovery
	b, err := readJournal(filepath.Join(dataDir, journalName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return out, interrupted(dataDir, err)
	default:
		j, err := parseJournal(b)
		if err != nil {
			return out, fmt.Errorf("O diário da restauração interrompida (%s) está ilegível ou incompleto, então nada foi desfeito; confira os arquivos *.antes-restauracao-* em %s (veja \"Backup do painel e recuperação\" em docs/INSTALACAO.md).", journalName, dataDir)
		}
		if err := undoSwap(dataDir, j); err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return out, interrupted(dataDir, err)
			}
			return out, fmt.Errorf("Falha ao desfazer a restauração interrompida: %v", err)
		}
		out.Repaired = true
	}
	_ = os.Remove(filepath.Join(dataDir, journalName+".tmp"))
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() && (strings.HasPrefix(n, ".snapshot-") || strings.HasPrefix(n, ".restore-")) {
			if err := removeAll(filepath.Join(dataDir, n)); err != nil {
				out.Leftovers = append(out.Leftovers, n)
			}
		}
	}
	return out, nil
}

// parseJournal reads a swap journal and refuses an incomplete one: every file of the swap
// must be listed (a missing entry would read as "absent before the swap", and its undo would
// remove the live file) and the staging dir must be a restore's.
func parseJournal(b []byte) (journal, error) {
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		return j, err
	}
	if !strings.HasPrefix(j.Staging, ".restore-") || strings.ContainsAny(j.Staging, `/\:`) || strings.Contains(j.Staging, "..") {
		return j, errors.New("staging inválido")
	}
	for _, name := range swapNames {
		if _, ok := j.Aside[name]; !ok {
			return j, fmt.Errorf("falta %s", name)
		}
	}
	return j, nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
