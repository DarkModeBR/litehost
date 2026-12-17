// Package uploads stores uploaded bot zips: pending uploads (identified by a random id) and
// the last few zips of every bot (one is current), which the agents download.
//
// Layout: <Dir>/incoming/<uploadId>.zip (pending, mode 0600) and <Dir>/bots/<botId>/<versionId>.zip.
// Every id is validated against a strict format before it is used in a path.
package uploads

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

// ErrInvalidUpload is returned for a malformed, unknown or expired upload id.
var ErrInvalidUpload = errors.New("Upload inválido ou expirado.")

// InputError is a problem with the uploaded file itself; its message is pt-BR and safe to show.
type InputError struct {
	Msg      string
	TooLarge bool
}

func (e *InputError) Error() string { return e.Msg }

var uploadIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidID reports whether id has the format of an upload id (32 lowercase hex chars).
func ValidID(id string) bool { return uploadIDRe.MatchString(id) }

// Uploads manages the files under Dir.
type Uploads struct {
	Dir   string
	Store *store.Store // versions of every bot's zips
}

func (u *Uploads) incoming() string { return filepath.Join(u.Dir, "incoming") }
func (u *Uploads) bots() string     { return filepath.Join(u.Dir, "bots") }

// ErrReceive is returned (wrapping the cause) when reading the uploaded data fails.
var ErrReceive = errors.New("O envio do arquivo foi interrompido.")

// TooLargeMsg is the pt-BR message for a zip bigger than max bytes.
func TooLargeMsg(max int64) string {
	if max >= 1<<20 {
		return fmt.Sprintf("O zip passa de %d MB.", max>>20)
	}
	return fmt.Sprintf("O zip passa de %d KB.", (max+1023)>>10)
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("uploads: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Save streams r to a new pending upload, rejecting it if it exceeds maxBytes or is not a
// safe zip. Errors about the file are *InputError; a read error of r is returned wrapped
// (so callers can detect *http.MaxBytesError). The listing stays readable after Save returns.
func (u *Uploads) Save(r io.Reader, maxBytes int64) (id string, l *zipx.Listing, err error) {
	if err := os.MkdirAll(u.incoming(), 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(u.incoming(), "up-*.part") // mode 0600
	if err != nil {
		return "", nil, err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	rr := &recReader{r: io.LimitReader(r, maxBytes+1)}
	n, err := io.Copy(f, rr)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if rr.err != nil {
		return "", nil, fmt.Errorf("%w (%w)", ErrReceive, rr.err)
	}
	if err != nil {
		return "", nil, err
	}
	if n > maxBytes {
		return "", nil, &InputError{Msg: TooLargeMsg(maxBytes), TooLarge: true}
	}
	id = newID()
	final := filepath.Join(u.incoming(), id+".zip")
	if err = os.Rename(tmp, final); err != nil {
		return "", nil, err
	}
	if l, err = inspect(final); err != nil {
		os.Remove(final)
		return "", nil, err
	}
	return id, l, nil
}

// Open returns the path and listing of a pending upload.
func (u *Uploads) Open(id string) (path string, l *zipx.Listing, err error) {
	if !ValidID(id) {
		return "", nil, ErrInvalidUpload
	}
	path = filepath.Join(u.incoming(), id+".zip")
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		return "", nil, ErrInvalidUpload
	}
	l, err = inspect(path)
	if err != nil {
		return "", nil, err
	}
	return path, l, nil
}

// Promote makes a pending upload the bot's newest and current version, stored as
// <Dir>/bots/<botID>/<versionID>.zip. Only the newest store.MaxVersions are kept; the files of
// the pruned ones are deleted.
func (u *Uploads) Promote(uploadID, botID string) (store.Version, error) {
	if !ValidID(uploadID) {
		return store.Version{}, ErrInvalidUpload
	}
	if !protocol.ValidBotID(botID) {
		return store.Version{}, fmt.Errorf("id de bot inválido: %q", botID)
	}
	if u.Store == nil {
		return store.Version{}, errors.New("uploads: sem store")
	}
	src := filepath.Join(u.incoming(), uploadID+".zip")
	if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
		return store.Version{}, ErrInvalidUpload
	}
	l, err := inspect(src)
	if err != nil {
		return store.Version{}, err
	}
	fi, err := os.Stat(src)
	if err != nil {
		return store.Version{}, err
	}
	v := store.Version{ID: NewVersionID(), BotID: botID, CreatedAt: time.Now(), Size: fi.Size(), FileCount: len(l.Files), Current: true}
	if err := os.MkdirAll(u.botDir(botID), 0o700); err != nil {
		return store.Version{}, err
	}
	dst := u.VersionPath(botID, v.ID)
	if err := os.Rename(src, dst); err != nil {
		return store.Version{}, err
	}
	removed, err := u.Store.AddVersion(v)
	if err != nil {
		os.Remove(dst)
		return store.Version{}, err
	}
	for _, id := range removed {
		os.Remove(u.VersionPath(botID, id))
	}
	return v, nil
}

var versionIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidVersionID reports whether id has the format of a version id (16 lowercase hex chars).
func ValidVersionID(id string) bool { return versionIDRe.MatchString(id) }

// NewVersionID returns a fresh random version id.
func NewVersionID() string { return newID()[:16] }

func (u *Uploads) botDir(botID string) string { return filepath.Join(u.bots(), botID) }

// VersionPath is the path of one stored zip ("" for an invalid bot or version id).
func (u *Uploads) VersionPath(botID, versionID string) string {
	if !protocol.ValidBotID(botID) || !ValidVersionID(versionID) {
		return ""
	}
	return filepath.Join(u.botDir(botID), versionID+".zip")
}

// ErrNoVersionZip is returned when a version's zip is not on disk.
var ErrNoVersionZip = errors.New("O zip desta versão não foi encontrado.")

// OpenVersion inspects a stored version's zip (for the update preview and detection).
func (u *Uploads) OpenVersion(botID, versionID string) (*zipx.Listing, error) {
	p := u.VersionPath(botID, versionID)
	if p == "" {
		return nil, ErrInvalidUpload
	}
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return nil, ErrNoVersionZip
	}
	return inspect(p)
}

// RemoveBot deletes every stored zip of a bot (and a legacy single zip, if any).
func (u *Uploads) RemoveBot(botID string) error {
	if !protocol.ValidBotID(botID) {
		return nil
	}
	err := os.RemoveAll(u.botDir(botID))
	if lerr := os.Remove(filepath.Join(u.bots(), botID+".zip")); lerr != nil && !errors.Is(lerr, os.ErrNotExist) && err == nil {
		err = lerr
	}
	return err
}

// MigrateLegacy turns a pre-versions <Dir>/bots/<botID>.zip into the bot's current version.
// It is crash-safe and idempotent: the zip is copied (temp name, fsync, rename) into the version
// folder, then the row is added, and only then is the legacy file removed. Whatever point a crash
// hits, the next run converges: a bot whose current version file is present just loses a
// leftover legacy zip; a half-done copy or a version file without a row is discarded and redone.
// Bots that no longer exist are left alone.
func (u *Uploads) MigrateLegacy() error {
	if u.Store == nil {
		return errors.New("uploads: sem store")
	}
	ents, err := os.ReadDir(u.bots())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range ents {
		botID, ok := strings.CutSuffix(e.Name(), ".zip")
		if !ok || !e.Type().IsRegular() || !protocol.ValidBotID(botID) {
			continue
		}
		if err := u.migrateOne(botID, filepath.Join(u.bots(), e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (u *Uploads) migrateOne(botID, legacy string) error {
	if _, err := u.Store.GetBot(botID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	cur, err := u.Store.CurrentVersion(botID)
	if err == nil {
		if fi, serr := os.Stat(u.VersionPath(botID, cur.ID)); serr == nil && fi.Mode().IsRegular() {
			return removeIfExists(legacy) // already migrated; the legacy file is a leftover
		}
		// A row without its file (e.g. the file was lost): fall through and restore it from the legacy zip.
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	fi, err := os.Stat(legacy)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(u.botDir(botID), 0o700); err != nil {
		return err
	}
	u.dropUnreferenced(botID)
	v := cur
	if v.ID == "" {
		count := 0
		if l, err := inspect(legacy); err == nil {
			count = len(l.Files)
		}
		v = store.Version{ID: NewVersionID(), BotID: botID, CreatedAt: fi.ModTime(), Size: fi.Size(), FileCount: count, Current: true}
	}
	if err := copyDurable(legacy, u.VersionPath(botID, v.ID)); err != nil {
		return err
	}
	if cur.ID == "" {
		if _, err := u.Store.AddVersion(v); err != nil {
			return err // the copy stays; the next run drops it as unreferenced and redoes it
		}
	}
	return removeIfExists(legacy)
}

// dropUnreferenced removes files in the bot's version folder that no version row names
// (partial copies and orphans left by an interrupted migration).
func (u *Uploads) dropUnreferenced(botID string) {
	vs, err := u.Store.ListVersions(botID)
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, v := range vs {
		known[v.ID+".zip"] = true
	}
	ents, err := os.ReadDir(u.botDir(botID))
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.Type().IsRegular() && !known[e.Name()] {
			os.Remove(filepath.Join(u.botDir(botID), e.Name()))
		}
	}
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// copyDurable copies src to dst through a temp file in dst's folder: write, fsync, rename, so
// dst is either absent or complete.
func copyDurable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "mig-*.part")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(name)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

// Discard removes a pending upload (invalid ids are ignored).
func (u *Uploads) Discard(id string) {
	if ValidID(id) {
		os.Remove(filepath.Join(u.incoming(), id+".zip"))
	}
}

// Cleanup removes pending uploads (and interrupted partial files) older than olderThan.
func (u *Uploads) Cleanup(olderThan time.Duration, now time.Time) {
	ents, err := os.ReadDir(u.incoming())
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".zip") && !strings.HasSuffix(name, ".part") {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < olderThan {
			continue
		}
		os.Remove(filepath.Join(u.incoming(), name))
	}
}

// inspect validates the zip at path. Its listing reads through a fileAt, which opens the file
// per read, so no handle stays open (the file can then be renamed or removed, even on Windows).
func inspect(path string) (*zipx.Listing, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	l, err := zipx.Inspect(fileAt(path), fi.Size(), zipx.DefaultLimits)
	if err == nil {
		return l, nil
	}
	for _, known := range []error{zipx.ErrUnsafePath, zipx.ErrSymlink, zipx.ErrTooManyFiles, zipx.ErrTooLarge, zipx.ErrEmpty} {
		if errors.Is(err, known) {
			return nil, &InputError{Msg: sentence(err.Error())}
		}
	}
	return nil, &InputError{Msg: "O arquivo enviado não é um zip válido."}
}

// sentence capitalises the first letter and ends the message with a period.
func sentence(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// recReader records the first non-EOF read error, so it can be told apart from write errors.
type recReader struct {
	r   io.Reader
	err error
}

func (rr *recReader) Read(b []byte) (int, error) {
	n, err := rr.r.Read(b)
	if err != nil && err != io.EOF && rr.err == nil {
		rr.err = err
	}
	return n, err
}

// fileAt is an io.ReaderAt that opens the file for each read.
type fileAt string

func (p fileAt) ReadAt(b []byte, off int64) (int, error) {
	f, err := os.Open(string(p))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return f.ReadAt(b, off)
}
