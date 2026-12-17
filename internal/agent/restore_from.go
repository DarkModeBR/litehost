package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

// RestoreArgs says how RestoreFrom treats the bot (see protocol.RestoreArgs).
type RestoreArgs = protocol.RestoreArgs

// restoreLimits bound a backup zip: a bot's whole app/ with its data, not an upload.
var restoreLimits = zipx.Limits{MaxFiles: 200_000, MaxTotalBytes: 32 << 30}

const (
	// restoreSpoolMax bounds the zip a restore tunnel may send (the unpacked limit plus
	// room for the zip's own headers).
	restoreSpoolMax = int64(32<<30) + 64<<20
	// spoolReserve is the free space a spooled restore always leaves to the bots.
	spoolReserve = 256 << 20
	// spoolCheckEvery is how often (in bytes written) the spool re-checks free space.
	spoolCheckEvery = 8 << 20
)

var (
	errRestoreTooBig = errors.New("O backup excede o tamanho máximo que pode ser restaurado.")
	errRestoreSpec   = errors.New("Faltam os dados do bot para restaurá-lo nesta máquina.")
	errRestoreDisk   = errors.New("Espaço em disco insuficiente para restaurar o backup.")
)

const (
	restoreStagingPrefix = "app.restore-"
	restoreAsidePrefix   = "app.old-"
	restoreManifestName  = ".manifest-restore.json"
)

func (d *Deployer) renameFn() func(oldpath, newpath string) error {
	if d.rename != nil {
		return d.rename
	}
	return os.Rename
}

// RestoreFrom replaces the bot's app/ with the content of a backup zip (an Archive) and
// reinstalls and starts it like a deploy. It holds the bot's lock throughout.
//
// With a.Create the bot must not exist here: it is created from a.Spec and a.Env first
// (user, dirs, env file, unit), as a deploy "create" does. Otherwise the bot must exist and
// a non-nil a.Spec / a.Env replace its unit config / env file.
//
// The zip is validated (zipx.Inspect) and extracted into bots/<id>/app.restore-*; then the
// bot is stopped and app/ is swapped for it with two renames. Until the swap, a failure
// leaves an existing bot exactly as it was (restarted if it was enabled). The manifest comes
// from the zip's .litehost/manifest.json (removed from app/); a zip without one treats every
// file as code. The previous-version point (prev/) belonged to the replaced app and is
// removed.
func (d *Deployer) RestoreFrom(ctx context.Context, botID, zipPath string, a RestoreArgs) error {
	return d.restoreFrom(ctx, botID, zipPath, a, nil)
}

// restoreFrom is RestoreFrom calling handoff (when non-nil) once the new files are in place
// and the bot's config is written, right before the install and start: the point from which
// the restore can no longer be undone and a failure is a failed install.
func (d *Deployer) restoreFrom(ctx context.Context, botID, zipPath string, a RestoreArgs, handoff func()) error {
	unlock, err := d.begin(botID)
	if err != nil {
		return err
	}
	defer unlock()
	spec, err := d.restoreSpec(botID, a)
	if err != nil {
		return err
	}
	f, err := os.Open(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	l, err := zipx.Inspect(f, fi.Size(), restoreLimits)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.Lay.DataRoot, 0o755); err != nil {
		return err
	}
	if free, err := d.free(d.Lay.DataRoot); err != nil || free < l.TotalBytes+l.TotalBytes/10 {
		return errRestoreDisk
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// abort reports a failure before the swap: an existing bot is left as it was; a bot
	// being created is recorded as a failed install, like a failed deploy "create".
	stopped := false
	wasFailed := d.State.InstallFailed(botID)
	abort := func(err error) error {
		if a.Create {
			return d.failInstall(botID, err)
		}
		err = fmt.Errorf("Falha ao restaurar o backup; o bot foi mantido como estava: %w", err)
		if stopped {
			if serr := d.State.SetInstallFailed(botID, wasFailed); serr != nil {
				slog.Warn("falha ao gravar o estado do bot", "bot", botID, "error", serr.Error())
			}
			return d.resume(spec, err)
		}
		return err
	}
	if a.Create {
		if err := d.State.Put(spec); err != nil {
			return err
		}
		if err := d.setupBot(spec, a.Env); err != nil {
			return d.failInstall(botID, err)
		}
	} else {
		d.resetInstallLog(botID)
	}
	d.removeRestoreLeftovers(botID)

	botDir := d.Lay.BotDir(botID)
	staging, err := os.MkdirTemp(botDir, restoreStagingPrefix)
	if err != nil {
		return abort(err)
	}
	mtmp := filepath.Join(botDir, restoreManifestName)
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = os.RemoveAll(staging)
		}
		_ = os.Remove(mtmp)
	}()
	if err := os.Chmod(staging, 0o700); err != nil {
		return abort(err)
	}
	written, err := zipx.ExtractToKeepExec(l, staging, nil)
	if err != nil {
		return abort(err)
	}
	m, err := restoredManifest(staging, written)
	if err != nil {
		return abort(err)
	}
	if err := m.Save(mtmp); err != nil {
		return abort(err)
	}
	if err := d.Sys.StopUnit(botID); err != nil {
		return abort(err)
	}
	stopped = true
	// From the swap until installAndStart's chown and install, app/ holds root-owned,
	// uninstalled files: if the agent dies in between, the bot must come back as
	// install_failed, never as a stopped bot that "Ligar" would start (M2).
	if err := d.State.SetInstallFailed(botID, true); err != nil {
		return abort(err)
	}

	aside := filepath.Join(botDir, restoreAsidePrefix+strings.TrimPrefix(filepath.Base(staging), restoreStagingPrefix))
	old, err := d.swapIn(staging, d.Lay.AppDir(botID), aside)
	if err != nil {
		var broken *swapBrokenError
		if errors.As(err, &broken) {
			keepStaging = true // RepairRestores puts the old app back at the next start
			return d.failInstall(botID, err)
		}
		return abort(err)
	}
	keepStaging = true // staging is app/ now, or (after an exchange) holds the old app
	if old != "" {
		if err := os.RemoveAll(old); err != nil {
			slog.Warn("falha ao apagar a pasta antiga do bot", "bot", botID, "error", err.Error())
		}
	}

	// The swap happened: from here on a failure is a failed install.
	err = func() error {
		if err := os.Rename(mtmp, d.Lay.ManifestPath(botID)); err != nil {
			return err
		}
		if err := os.RemoveAll(d.Lay.PrevDir(botID)); err != nil {
			return err
		}
		if err := os.Remove(d.Lay.PrevManifestPath(botID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if a.Create {
			return nil
		}
		if a.Env != nil {
			if err := d.writeEnv(botID, a.Env); err != nil {
				return err
			}
		}
		if a.Spec != nil {
			if err := d.writeUnit(spec); err != nil {
				return err
			}
			if err := d.State.Put(spec); err != nil {
				return err
			}
			return d.Sys.DaemonReload()
		}
		return nil
	}()
	if err != nil {
		return d.failInstall(botID, fmt.Errorf("%snão foi possível concluir a configuração do bot: %w", protocol.RestoreSwappedPrefix, err))
	}
	if handoff != nil {
		handoff()
	}
	return d.installAndStart(ctx, spec)
}

var errExchangeUnsupported = errors.New("troca atômica de pastas não suportada")

// swapBrokenError means the swap failed half-way and putting the old app back failed too:
// app/ is missing and the old app is in the aside dir (RepairRestores moves it back).
type swapBrokenError struct{ err, rerr error }

func (e *swapBrokenError) Error() string {
	return fmt.Sprintf("falha ao restaurar o backup e ao recolocar a versão anterior: %v; %v", e.err, e.rerr)
}

// swapIn puts staging in place of app and returns the path now holding the old app ("" when
// there was none), for the caller to remove. On Linux it is one atomic renameat2 exchange
// (staging then holds the old app); elsewhere, or when the test hook d.rename is set, it is
// app → aside then staging → app, undone if the second rename fails. A crash between those
// two renames leaves app/ missing and the old app in aside; RepairRestores fixes that.
func (d *Deployer) swapIn(staging, app, aside string) (string, error) {
	if _, err := os.Lstat(app); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", d.renameFn()(staging, app)
	}
	if d.rename == nil {
		err := exchangeDirs(staging, app)
		if err == nil {
			return staging, nil
		}
		if !errors.Is(err, errExchangeUnsupported) {
			return "", err
		}
	}
	ren := d.renameFn()
	if err := ren(app, aside); err != nil {
		return "", err
	}
	if err := ren(staging, app); err != nil {
		if rerr := ren(aside, app); rerr != nil {
			return "", &swapBrokenError{err, rerr}
		}
		return "", err
	}
	return aside, nil
}

// RepairRestores finishes, at agent start, what an interrupted RestoreFrom left in bot dirs.
// If app/ is missing and a set-aside old app (app.old-*) exists, the swap was cut half-way:
// the old app is renamed back (the newest one if there are several). Only once app/ exists
// are staging dirs, set-aside dirs and the staged manifest removed; a dir that may be the
// only copy of a bot's files is never deleted.
func (d *Deployer) RepairRestores() {
	bots := filepath.Join(d.Lay.DataRoot, "bots")
	ents, err := os.ReadDir(bots)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() || !protocol.ValidBotID(e.Name()) {
			continue
		}
		id := e.Name()
		app := d.Lay.AppDir(id)
		if _, err := os.Lstat(app); errors.Is(err, os.ErrNotExist) {
			if old := newestDir(d.Lay.BotDir(id), restoreAsidePrefix); old != "" {
				if err := os.Rename(old, app); err != nil {
					slog.Error("falha ao recolocar a pasta do bot após uma restauração interrompida", "bot", id, "error", err.Error())
					continue
				}
				slog.Warn("restauração interrompida desfeita: versão anterior recolocada", "bot", id)
			}
		}
		if fi, err := os.Lstat(app); err == nil && fi.IsDir() {
			d.removeRestoreLeftovers(id)
		}
	}
}

// newestDir returns the most recently modified dir in parent whose name has prefix, or "".
func newestDir(parent, prefix string) string {
	ents, err := os.ReadDir(parent)
	if err != nil {
		return ""
	}
	best, bestT := "", int64(0)
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if t := fi.ModTime().UnixNano(); best == "" || t > bestT {
			best, bestT = filepath.Join(parent, e.Name()), t
		}
	}
	return best
}

// restoreSpec validates a's bot data against this machine and returns the spec to use.
func (d *Deployer) restoreSpec(botID string, a RestoreArgs) (protocol.BotSpec, error) {
	if a.Spec != nil && a.Spec.ID != botID {
		return protocol.BotSpec{}, errRestoreSpec
	}
	if a.Env != nil || a.Create {
		if _, err := RenderEnvFile(a.Env); err != nil {
			return protocol.BotSpec{}, err
		}
	}
	if a.Create {
		if a.Spec == nil {
			return protocol.BotSpec{}, errRestoreSpec
		}
		if _, err := RenderUnit(*a.Spec, d.Lay); err != nil {
			return protocol.BotSpec{}, err
		}
		if _, exists := d.State.Get(botID); exists {
			return protocol.BotSpec{}, errExists
		}
		return *a.Spec, nil
	}
	old, ok := d.State.Get(botID)
	if !ok {
		return protocol.BotSpec{}, errNoBot
	}
	if a.Spec == nil {
		return old, nil
	}
	spec := *a.Spec
	spec.Enabled = old.Enabled
	if _, err := RenderUnit(spec, d.Lay); err != nil {
		return protocol.BotSpec{}, err
	}
	return spec, nil
}

// setupBot does a deploy "create"'s steps other than the code: the bot's user, its dirs with
// their modes (R7), env file and unit.
func (d *Deployer) setupBot(spec protocol.BotSpec, env map[string]string) error {
	id := spec.ID
	if err := d.Sys.EnsureUser(id); err != nil {
		return err
	}
	if err := os.MkdirAll(d.Lay.BotDir(id), 0o711); err != nil {
		return err
	}
	for _, p := range []string{d.Lay.AppDir(id), d.Lay.HomeDir(id)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return err
		}
	}
	if err := d.writeEnv(id, env); err != nil {
		return err
	}
	if err := d.writeUnit(spec); err != nil {
		return err
	}
	return d.Sys.DaemonReload()
}

// removeRestoreLeftovers removes what an interrupted restore left in the bot dir (staging
// dirs, set-aside old apps, the staged manifest), but only when app/ itself is in place.
func (d *Deployer) removeRestoreLeftovers(id string) {
	botDir := d.Lay.BotDir(id)
	ents, err := os.ReadDir(botDir)
	if err != nil {
		return
	}
	if fi, err := os.Lstat(d.Lay.AppDir(id)); err != nil || !fi.IsDir() {
		return // a leftover may be the only copy of the bot's files: RepairRestores decides
	}
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, restoreStagingPrefix) || strings.HasPrefix(n, restoreAsidePrefix) {
			_ = os.RemoveAll(filepath.Join(botDir, n))
		}
	}
	_ = os.Remove(filepath.Join(botDir, restoreManifestName))
}

// restoredManifest reads the archive's manifest out of the extracted dir and removes the
// archive's own dir from it. Without one, every extracted file counts as code.
func restoredManifest(dir string, written []string) (Manifest, error) {
	var m Manifest
	var err error
	mp := filepath.Join(dir, filepath.FromSlash(archiveManifest))
	if fi, lerr := os.Lstat(mp); lerr == nil && fi.Mode().IsRegular() {
		m, err = LoadManifest(mp)
	} else {
		var files []string
		for _, p := range written {
			if p != archiveMetaDir && !strings.HasPrefix(p, archiveMetaDir+"/") {
				files = append(files, p)
			}
		}
		m, err = HashFiles(dir, files)
	}
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(filepath.Join(dir, archiveMetaDir)); err != nil {
		return nil, err
	}
	return m, nil
}

// spoolRestore copies a restore zip from r into a new file in the agent's tmp dir and
// returns its path; the caller removes it. It refuses more than max bytes and stops as soon
// as the filesystem would keep less than spoolReserve free, so a restore never fills the disk
// the bots run on. On error nothing is left behind.
func (d *Deployer) spoolRestore(r io.Reader, max int64) (path string, err error) {
	tmp, err := d.tmpDir()
	if err != nil {
		return "", err
	}
	if free, err := d.free(tmp); err != nil || free < spoolReserve {
		return "", errRestoreDisk
	}
	f, err := os.CreateTemp(tmp, "restore-*.zip")
	if err != nil {
		return "", err
	}
	name := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	w := &spoolWriter{f: f, d: d, dir: tmp}
	n, err := io.Copy(w, io.LimitReader(r, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil && (errors.Is(err, errRestoreDisk) || errors.Is(err, syscall.ENOSPC)):
		return "", errRestoreDisk
	case err != nil:
		return "", err
	case n > max:
		return "", errRestoreTooBig
	}
	return name, nil
}

// spoolWriter writes to f and re-checks the free space every spoolCheckEvery bytes.
type spoolWriter struct {
	f     *os.File
	d     *Deployer
	dir   string
	since int64
}

func (w *spoolWriter) Write(p []byte) (int, error) {
	if w.since >= spoolCheckEvery {
		w.since = 0
		if free, err := w.d.free(w.dir); err != nil || free < spoolReserve {
			return 0, errRestoreDisk
		}
	}
	n, err := w.f.Write(p)
	w.since += int64(n)
	return n, err
}
