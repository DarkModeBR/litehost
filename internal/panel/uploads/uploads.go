// Package uploads stores uploaded bot zips: pending uploads (identified by a random id) and
// the current zip of every bot, which the agents download.
//
// Layout: <Dir>/incoming/<uploadId>.zip (pending, mode 0600) and <Dir>/bots/<botId>.zip.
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
	Dir string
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

// Promote makes a pending upload the bot's current zip (replacing any previous one).
func (u *Uploads) Promote(uploadID, botID string) error {
	if !ValidID(uploadID) {
		return ErrInvalidUpload
	}
	if !protocol.ValidBotID(botID) {
		return fmt.Errorf("id de bot inválido: %q", botID)
	}
	src := filepath.Join(u.incoming(), uploadID+".zip")
	if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
		return ErrInvalidUpload
	}
	if err := os.MkdirAll(u.bots(), 0o700); err != nil {
		return err
	}
	return os.Rename(src, filepath.Join(u.bots(), botID+".zip"))
}

// Discard removes a pending upload (invalid ids are ignored).
func (u *Uploads) Discard(id string) {
	if ValidID(id) {
		os.Remove(filepath.Join(u.incoming(), id+".zip"))
	}
}

// BotZip is the path of the bot's current zip ("" for an invalid id).
func (u *Uploads) BotZip(botID string) string {
	if !protocol.ValidBotID(botID) {
		return ""
	}
	return filepath.Join(u.bots(), botID+".zip")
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
