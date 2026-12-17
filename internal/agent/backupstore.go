package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"litehost/internal/protocol"
)

// DefaultBackupDir is where a machine keeps the backups it holds for bots of other machines.
const DefaultBackupDir = "/var/lib/litehost/backups" // = <DefaultLayout.DataRoot>/backups

const (
	defaultConfirmWait = 60 * time.Second
	putResultTTL       = 15 * time.Minute
)

var (
	errBackupNotFound = errors.New("Backup não encontrado nesta máquina.")
	errBackupExists   = errors.New("Este backup já existe nesta máquina.")
	errBackupBusy     = errors.New("Este backup já está sendo gravado.")
	errBackupNoDisk   = errors.New("Sem espaço em disco na máquina que guarda os backups.")
	errBackupMissing  = errors.New("A cópia do backup não chegou à máquina de destino.")
	errStillWriting   = errors.New("O backup ainda está sendo gravado na máquina de destino; tempo esgotado.")
	errBackupReserve  = errors.New("Pouco espaço livre na máquina que guarda os backups: a cópia parou para não encher o disco dos bots dessa máquina.")
)

const (
	// minHolderReserve / holderReservePct: a put always leaves max(1 GB, 10% of the disk) free
	// on the holder, whose own bots run on the same disk.
	minHolderReserve = 1 << 30
	holderReservePct = 10
	// reserveCheckEvery: free space is measured again at least this often (bytes written).
	reserveCheckEvery = 8 << 20
)

// holderReserve is the free space a put never goes below on a disk of total bytes.
func holderReserve(total uint64) uint64 {
	return max(total/100*holderReservePct, minHolderReserve)
}

// diskStatFunc reports the free and total bytes of the filesystem holding path.
type diskStatFunc func(path string) (free, total uint64, err error)

// storeFile is what Put writes to (test hook: BackupStore.create).
type storeFile interface {
	io.Writer
	Sync() error
	Close() error
}

// putState is one store-put, in flight or finished (kept putResultTTL for Confirm).
type putState struct {
	done     chan struct{}
	n        int64
	err      error
	finished time.Time
}

// BackupStore keeps backup zips on this machine: <Dir>/<botId>/<backupId>.zip, written as
// <backupId>.zip.part and renamed only once complete and synced. Dirs are 0700, files 0600
// (root only). Use it by pointer; the zero value with Dir set is ready.
type BackupStore struct {
	Dir string

	tracker putTracker // key: botId/backupId

	confirmWait time.Duration                        // test hook; defaults to 60 s
	create      func(name string) (storeFile, error) // test hook; defaults to an 0600 file
	diskStat    diskStatFunc                         // test hook; defaults to the real filesystem
}

// putTracker follows the puts of a store, in flight and recently finished, so a confirm can
// wait for one (also one whose tunnel has not started yet) and get its result.
type putTracker struct {
	mu      sync.Mutex
	puts    map[string]*putState
	changed chan struct{} // closed (and replaced) whenever a put starts
}

func validBackupRef(botID, backupID string) error {
	if !protocol.ValidBotID(botID) {
		return fmt.Errorf("id de bot inválido: %q", botID)
	}
	if !protocol.ValidBackupID(backupID) {
		return fmt.Errorf("id de backup inválido: %q", backupID)
	}
	return nil
}

func (s *BackupStore) botDir(botID string) string { return filepath.Join(s.Dir, botID) }

func (s *BackupStore) path(botID, backupID string) string {
	return filepath.Join(s.botDir(botID), backupID+".zip")
}

// mkdirs creates the store and bot dirs (0700, also when they existed with other modes).
func (s *BackupStore) mkdirs(botID string) error {
	for _, p := range []string{s.Dir, s.botDir(botID)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// start registers an in-flight put of key, refusing a second concurrent one.
func (t *putTracker) start(key string) (*putState, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.puts == nil {
		t.puts = map[string]*putState{}
	}
	now := time.Now()
	for k, st := range t.puts {
		if !st.finished.IsZero() && now.Sub(st.finished) > putResultTTL {
			delete(t.puts, k)
		}
	}
	if st, ok := t.puts[key]; ok && st.finished.IsZero() {
		return nil, errBackupBusy
	}
	st := &putState{done: make(chan struct{})}
	t.puts[key] = st
	if t.changed != nil {
		close(t.changed)
		t.changed = nil
	}
	return st, nil
}

func (t *putTracker) finish(st *putState, n int64, err error) {
	t.mu.Lock()
	st.n, st.err, st.finished = n, err, time.Now()
	t.mu.Unlock()
	close(st.done)
}

// inFlight reports whether a put of key is being written now.
func (t *putTracker) inFlight(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.puts[key]
	return ok && st.finished.IsZero()
}

// await waits, until ctx ends, for the put of key to finish (also one that has not started
// yet) and returns its error. It returns nil at once when no put of key is known but
// present() says its result is already on disk (a put from before an agent restart).
func (t *putTracker) await(ctx context.Context, key string, present func() bool) error {
	for {
		t.mu.Lock()
		st := t.puts[key]
		if t.changed == nil {
			t.changed = make(chan struct{})
		}
		changed := t.changed
		t.mu.Unlock()
		if st != nil {
			select {
			case <-st.done:
			case <-ctx.Done():
				return errStillWriting
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			return st.err
		}
		if present() {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return errBackupMissing
		}
	}
}

// Put stores the backup read from r. On any error (r failing, disk full, …) the partial
// file is removed and other backups are untouched. It returns the bytes stored.
func (s *BackupStore) Put(botID, backupID string, r io.Reader) (int64, error) {
	if err := validBackupRef(botID, backupID); err != nil {
		return 0, err
	}
	st, err := s.tracker.start(botID + "/" + backupID)
	if err != nil {
		return 0, err
	}
	n, err := s.put(botID, backupID, r)
	s.tracker.finish(st, n, err)
	return n, err
}

// readErr marks an error of the source reader, as opposed to the file being written.
type readErr struct{ error }

type taggedReader struct{ r io.Reader }

func (t taggedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		err = readErr{err}
	}
	return n, err
}

func (s *BackupStore) put(botID, backupID string, r io.Reader) (n int64, err error) {
	if err := s.mkdirs(botID); err != nil {
		return 0, writeFailure(err)
	}
	final := s.path(botID, backupID)
	if _, err := os.Lstat(final); err == nil {
		return 0, errBackupExists
	}
	part := final + ".part"
	n, err = writePart(part, r, s.create, s.diskStat)
	if err == nil {
		err = os.Rename(part, final)
		if err != nil {
			_ = os.Remove(part)
			return n, writeFailure(err)
		}
	}
	if err != nil {
		return n, err
	}
	syncDir(s.botDir(botID))
	return n, nil
}

// writePart writes r to part (0600; create and stat are test hooks) and syncs it. It never
// lets the filesystem's free space drop below holderReserve: checked before the file is
// created and again while it is written (errBackupReserve). On any error the file is removed;
// a failure of r is returned as it is, a local write failure in pt-BR.
func writePart(part string, r io.Reader, create func(name string) (storeFile, error), stat diskStatFunc) (n int64, err error) {
	if create == nil {
		create = func(name string) (storeFile, error) {
			f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
			if err != nil {
				return nil, err
			}
			if err := f.Chmod(0o600); err != nil {
				f.Close()
				return nil, err
			}
			return f, nil
		}
	}
	if stat == nil {
		stat = diskStat
	}
	rw := &reserveWriter{dir: filepath.Dir(part), stat: stat}
	if err := rw.measure(0); err != nil {
		return 0, err
	}
	f, err := create(part)
	if err != nil {
		return 0, writeFailure(err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(part)
		}
	}()
	rw.w = f
	n, err = io.Copy(rw, taggedReader{r})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		var re readErr
		if errors.As(err, &re) {
			return n, re.error
		}
		if errors.Is(err, errBackupReserve) {
			return n, errBackupReserve
		}
		return n, writeFailure(err)
	}
	return n, nil
}

// reserveWriter writes to w while the filesystem of dir keeps more than holderReserve free.
// It estimates the free space from the last measure minus what it wrote since, and measures
// again when the estimate would cross the reserve or every reserveCheckEvery bytes.
type reserveWriter struct {
	w     io.Writer
	dir   string
	stat  diskStatFunc
	free  uint64 // at the last measure
	total uint64
	since int64 // bytes written since the last measure
}

// measure reads the free space and fails with errBackupReserve when writing next more bytes
// would leave less than the reserve.
func (rw *reserveWriter) measure(next int) error {
	free, total, err := rw.stat(rw.dir)
	if err != nil {
		return writeFailure(err)
	}
	rw.free, rw.total, rw.since = free, total, 0
	if free < holderReserve(total)+uint64(next) {
		return errBackupReserve
	}
	return nil
}

func (rw *reserveWriter) Write(p []byte) (int, error) {
	used := uint64(rw.since) + uint64(len(p))
	if rw.since >= reserveCheckEvery || used > rw.free || rw.free-used < holderReserve(rw.total) {
		if err := rw.measure(len(p)); err != nil {
			return 0, err
		}
	}
	n, err := rw.w.Write(p)
	rw.since += int64(n)
	return n, err
}

// writeFailure turns a local write error into the pt-BR reason the panel shows.
func writeFailure(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return errBackupNoDisk
	}
	return fmt.Errorf("Falha ao gravar o backup: %v", err)
}

// syncDir makes a rename in dir durable (best effort).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// removeParts deletes the partial files of puts that a previous run never finished.
func (s *BackupStore) removeParts() {
	parts, _ := filepath.Glob(filepath.Join(s.Dir, "*", "*.zip.part"))
	for _, p := range parts {
		_ = os.Remove(p)
	}
}

// Open opens a stored backup for reading.
func (s *BackupStore) Open(botID, backupID string) (*os.File, error) {
	if err := validBackupRef(botID, backupID); err != nil {
		return nil, err
	}
	p := s.path(botID, backupID)
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errBackupNotFound
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errBackupNotFound
	}
	return os.Open(p)
}

// Delete removes the listed backups of a bot (and any partial copy of them). Missing
// backups are not an error. Every id is validated before anything is removed.
func (s *BackupStore) Delete(botID string, ids []string) error {
	if !protocol.ValidBotID(botID) {
		return fmt.Errorf("id de bot inválido: %q", botID)
	}
	for _, id := range ids {
		if err := validBackupRef(botID, id); err != nil {
			return err
		}
	}
	var first error
	for _, id := range ids {
		for _, p := range []string{s.path(botID, id), s.path(botID, id) + ".part"} {
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
				first = err
			}
		}
	}
	return first
}

// DeleteAll removes every backup of a bot held here.
func (s *BackupStore) DeleteAll(botID string) error {
	if !protocol.ValidBotID(botID) {
		return fmt.Errorf("id de bot inválido: %q", botID)
	}
	return os.RemoveAll(s.botDir(botID))
}

// Confirm is the commit point of a store-put: it waits (up to 60 s) for the put of backupID
// to finish — also one that has not started yet — and succeeds only if <backupID>.zip exists
// with exactly size bytes. Otherwise it returns the put's failure reason.
func (s *BackupStore) Confirm(ctx context.Context, botID, backupID string, size int64) error {
	if err := validBackupRef(botID, backupID); err != nil {
		return err
	}
	wait := s.confirmWait
	if wait <= 0 {
		wait = defaultConfirmWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	present := func() bool { _, err := os.Lstat(s.path(botID, backupID)); return err == nil }
	if err := s.tracker.await(ctx, botID+"/"+backupID, present); err != nil {
		return err
	}
	return s.checkSize(botID, backupID, size)
}

func (s *BackupStore) checkSize(botID, backupID string, size int64) error {
	fi, err := os.Lstat(s.path(botID, backupID))
	if err != nil || !fi.Mode().IsRegular() {
		return errBackupMissing
	}
	if fi.Size() != size {
		return fmt.Errorf("O backup gravado tem tamanho diferente do enviado (%d de %d bytes).", fi.Size(), size)
	}
	return nil
}
