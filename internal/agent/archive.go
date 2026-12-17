package agent

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"litehost/internal/zipx"
)

// archiveManifest is where a bot archive carries the bot's manifest (which files are code),
// so "update by zip" still tells code from data after a restore.
const archiveManifest = ".litehost/manifest.json"

// archiveMetaDir is the archive's own top-level dir; a bot's app/.litehost is never archived.
const archiveMetaDir = ".litehost"

// tmpDir is the agent's root-only scratch dir (SQLite snapshots, spooled restores).
func (d *Deployer) tmpDir() (string, error) {
	p := filepath.Join(d.Lay.DataRoot, "tmp")
	if err := os.MkdirAll(p, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(p, 0o700); err != nil {
		return "", err
	}
	return p, nil
}

// free reports the bytes available on the filesystem holding path (test hook: freeBytes).
func (d *Deployer) free(path string) (uint64, error) {
	if d.freeBytes != nil {
		return d.freeBytes(path)
	}
	return diskFree(path)
}

// sqliteSidecarSuffixes name SQLite's journal, WAL and shared-memory files.
var sqliteSidecarSuffixes = []string{"-wal", "-shm", "-journal"}

// isSQLiteSidecar reports whether rel is the journal/WAL/shared-memory file of a SQLite
// database: its name ends in -wal, -shm or -journal and, without that suffix, names a sibling
// regular file with the SQLite header. Such files are never archived (the database itself is
// copied as a consistent snapshot); any other file with those suffixes is the bot's data.
func isSQLiteSidecar(root *os.Root, rel string) bool {
	for _, suf := range sqliteSidecarSuffixes {
		base, ok := strings.CutSuffix(rel, suf)
		if !ok || base == "" {
			continue
		}
		f, err := root.OpenFile(base, os.O_RDONLY|openNoFollow|openNonblock, 0)
		if err != nil {
			return false
		}
		defer f.Close()
		if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
			return false // a FIFO or device the bot put there is never read
		}
		return hasSQLiteHeader(f)
	}
	return false
}

// Archive writes a zip of the bot's app/ to w, streaming: every regular file except the
// ignored paths (zipx.IsIgnored), SQLite sidecars (-wal, -shm, -journal) and app/.litehost,
// plus .litehost/manifest.json (the current manifest). Sidecars are only skipped next to a
// database (see isSQLiteSidecar). SQLite databases (found by their
// header) are archived as a VACUUM INTO snapshot made in <DataRoot>/tmp, so a bot writing to
// its database while it runs still yields a consistent copy; if a snapshot fails, the archive
// fails (never a raw copy). SQLite reads the database through hard links, in a root-only dir,
// to the inode Archive opened (see pinSQLite), never through the bot's paths. While a snapshot
// runs, a w with a Beat method gets a Beat every keepalive interval (no bytes flow meanwhile),
// and a w with a Flush method is flushed at the end. Symlinks and other non-regular files are
// skipped, never followed.
// It holds the bot's lock, so no deploy, restore or delete changes app/ meanwhile. On error
// the zip written so far is incomplete and must be discarded. Paths the bot removes while
// the walk is under way are skipped.
func (d *Deployer) Archive(ctx context.Context, botID string, w io.Writer) error {
	unlock, err := d.begin(botID)
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := d.State.Get(botID); !ok {
		return errNoBot
	}
	m, err := LoadManifest(d.Lay.ManifestPath(botID))
	if err != nil {
		return err
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return err
	}
	app := d.Lay.AppDir(botID)
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	realApp, err := filepath.EvalSymlinks(app)
	if err != nil {
		return err
	}
	a := &archiver{d: d, ctx: ctx, zw: zip.NewWriter(w), root: root, app: app, realApp: realApp}
	if b, ok := w.(interface{ Beat() error }); ok {
		a.beat = b.Beat
	}
	err = filepath.WalkDir(app, func(p string, de fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed by the bot while walking (a cache or temp dir)
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(app, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.archiveVisit != nil {
			d.archiveVisit(rel)
		}
		slash := filepath.ToSlash(rel)
		if zipx.IsIgnored(slash) || slash == archiveMetaDir || strings.HasPrefix(slash, archiveMetaDir+"/") {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !de.Type().IsRegular() || isSQLiteSidecar(root, rel) {
			return nil // dirs are implied by their files; links and devices are never archived
		}
		return a.add(rel, slash)
	})
	if err != nil {
		return err
	}
	zf, err := a.zw.CreateHeader(&zip.FileHeader{Name: archiveManifest, Method: zip.Deflate})
	if err != nil {
		return err
	}
	if _, err := zf.Write(mb); err != nil {
		return err
	}
	if err := a.zw.Close(); err != nil {
		return err
	}
	if f, ok := w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// keepaliveEvery is how often Archive beats while a snapshot sends nothing; well under the
// panel's stall limit (2 min).
const keepaliveEvery = 20 * time.Second

// keepalive calls a.beat every keepalive interval until the returned stop is called.
func (a *archiver) keepalive() (stop func()) {
	if a.beat == nil {
		return func() {}
	}
	every := a.d.beatEvery
	if every <= 0 {
		every = keepaliveEvery
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				_ = a.beat() // a dead connection ends ctx (watchPeer), which ends the snapshot
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

type archiver struct {
	d            *Deployer
	ctx          context.Context
	zw           *zip.Writer
	root         *os.Root
	app, realApp string
	tmp          string       // created on the first SQLite snapshot
	beat         func() error // nil: the writer takes no keepalives
}

// add archives one regular file of app/ (rel: OS path, slash: zip name). It is opened without
// following a final link and without blocking (a FIFO swapped in is never waited on), then
// checked to be a regular file.
func (a *archiver) add(rel, slash string) error {
	f, err := a.root.OpenFile(rel, os.O_RDONLY|openNoFollow|openNonblock, 0)
	if err != nil {
		if fi, lerr := a.root.Lstat(rel); errors.Is(lerr, fs.ErrNotExist) || (lerr == nil && !fi.Mode().IsRegular()) {
			return nil // removed, or replaced by a link, by the bot while walking
		}
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	if hasSQLiteHeader(f) {
		return a.addSQLite(rel, slash, f, fi)
	}
	return a.copyEntry(slash, fi, f)
}

func (a *archiver) copyEntry(slash string, fi fs.FileInfo, r io.Reader) error {
	h := &zip.FileHeader{Name: slash, Method: zip.Deflate, Modified: fi.ModTime()}
	h.SetMode(fi.Mode().Perm())
	zf, err := a.zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(zf, r)
	return err
}

// addSQLite archives a snapshot of the database open as f (fi: its fstat) instead of its
// bytes. SQLite never opens the bot's path: pinSQLite links the open inode (and its -wal and
// -shm) into a fresh root-only dir under <DataRoot>/tmp, and the copy is written to a file
// created there exclusively. After the copy the bot's database and sidecars must still be the
// files that were linked.
func (a *archiver) addSQLite(rel, slash string, f *os.File, fi fs.FileInfo) error {
	if a.tmp == "" {
		tmp, err := a.d.tmpDir()
		if err != nil {
			return err
		}
		a.tmp = tmp
	}
	size := fi.Size()
	if wal, err := a.root.Lstat(rel + "-wal"); err == nil && wal.Mode().IsRegular() {
		size += wal.Size() // the snapshot also holds the commits still in the WAL
	}
	free, err := a.d.free(a.tmp)
	if err != nil || free < uint64(size)+uint64(size)/5 {
		return fmt.Errorf("Espaço em disco insuficiente para copiar o banco %s.", slash)
	}
	dir, err := os.MkdirTemp(a.tmp, "snap-") // 0700, in the root-only tmp dir
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // only links and the copy: the bot's files keep their other names
	pin, err := pinSQLite(a, rel, f, fi, dir)
	if err != nil {
		return fmt.Errorf("O banco %s não pôde ser copiado com segurança: %v.", slash, err)
	}
	snap := filepath.Join(dir, "snap")
	out, err := os.OpenFile(snap, os.O_WRONLY|os.O_CREATE|os.O_EXCL|openNoFollow, 0o600)
	if err != nil {
		return err
	}
	out.Close() // VACUUM INTO accepts an empty file
	stop := a.keepalive()
	after := func() {}
	if a.d.archiveSnapshot != nil {
		after = a.d.archiveSnapshot(rel)
	}
	err = snapshotSQLite(a.ctx, pin.src(), snap)
	after()
	stop()
	if err != nil {
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		return fmt.Errorf("Falha ao copiar o banco %s: %v", slash, err)
	}
	if !pin.unchanged(f) {
		return fmt.Errorf("O banco %s mudou durante a cópia; tente de novo.", slash)
	}
	sf, err := os.Open(snap)
	if err != nil {
		return err
	}
	defer sf.Close()
	return a.copyEntry(slash, fi, sf)
}
