//go:build linux

package agent

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// pinnedDB is a bot's SQLite database made reachable through a path the bot cannot change:
// hard links, in a root-only dir outside app/, to the very inodes the archive opened through
// os.Root (the database and its -wal and -shm). SQLite opens the links, so a directory of app/
// swapped for a symlink (to another bot's or the panel's files) is never followed. The links
// share the inodes, and so the locks and the WAL index, with the bot's own connections.
type pinnedDB struct {
	root  *os.Root
	rel   string
	path  string                 // the link to the database, in the private dir
	db    fs.FileInfo            // the database the walk found
	sides map[string]fs.FileInfo // -wal/-shm linked (nil: absent when pinned)
	wal   bool                   // the database's header says WAL mode
}

// pinnedSides are the sidecars SQLite shares with the bot's connections through their inode.
// The rollback journal is not linked: SQLite deletes and recreates it on every write
// transaction, so a link would keep a stale one (checked with hotJournal instead).
var pinnedSides = []string{"-wal", "-shm"}

// sqliteJournalMagic starts a rollback journal that holds a transaction.
var sqliteJournalMagic = []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}

// linkHandle hard-links the file open as f at dst, by its inode (no path is resolved).
func linkHandle(f *os.File, dst string) error {
	err := unix.Linkat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(int(f.Fd())), unix.AT_FDCWD, dst, unix.AT_SYMLINK_FOLLOW)
	if errors.Is(err, syscall.EXDEV) {
		return errors.New("a pasta temporária do agente está em outro disco")
	}
	return err
}

// pinSQLite links the database open as f (fi: its fstat, the file the walk listed) into dir
// as "db", and its -wal and -shm, opened through root without following links, beside it.
func pinSQLite(a *archiver, rel string, f *os.File, fi fs.FileInfo, dir string) (*pinnedDB, error) {
	p := &pinnedDB{root: a.root, rel: rel, path: filepath.Join(dir, "db"), db: fi, sides: map[string]fs.FileInfo{}}
	var hdr [20]byte
	if n, _ := f.ReadAt(hdr[:], 0); n == len(hdr) {
		p.wal = hdr[18] == 2 // file format write version: 2 = WAL
	}
	if err := linkHandle(f, p.path); err != nil {
		return nil, err
	}
	if li, err := os.Lstat(p.path); err != nil || !os.SameFile(li, fi) {
		return nil, errors.New("o link do banco não confere")
	}
	for _, suf := range pinnedSides {
		sf, err := a.root.OpenFile(rel+suf, os.O_RDONLY|openNoFollow|openNonblock, 0)
		if errors.Is(err, fs.ErrNotExist) {
			p.sides[suf] = nil
			continue
		}
		if err != nil {
			return nil, err
		}
		si, err := sf.Stat()
		if err == nil && !si.Mode().IsRegular() {
			err = fmt.Errorf("%s não é um arquivo comum", filepath.Base(rel)+suf)
		}
		if err == nil {
			err = linkHandle(sf, p.path+suf)
		}
		sf.Close()
		if err != nil {
			return nil, err
		}
		p.sides[suf] = si
	}
	if hot, err := hotJournal(a.root, rel, f); err != nil || hot {
		return nil, errors.New("há uma gravação interrompida no banco (journal pendente); ligue o bot para ele se recuperar e tente de novo")
	}
	return p, nil
}

func (p *pinnedDB) src() string { return p.path }

// unchanged reports whether the bot's database and its -wal/-shm are still the files pinned
// (the bot did not replace the database, nor open it afresh with new sidecars, which SQLite
// would not have coordinated with the snapshot).
func (p *pinnedDB) unchanged(f *os.File) bool {
	if cur, err := p.root.Lstat(p.rel); err != nil || !cur.Mode().IsRegular() || !os.SameFile(cur, p.db) {
		return false
	}
	for suf, was := range p.sides {
		cur, err := p.root.Lstat(p.rel + suf)
		if was == nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return false
			}
			continue
		}
		if err != nil || !os.SameFile(cur, was) {
			return false
		}
	}
	// A WAL database pinned without its -wal or -shm (no connection had it open) may have
	// been opened by the bot during the copy, its new sidecars unseen by the snapshot (and
	// gone again by now): any write it made to the database file shows in its size or mtime.
	if p.wal && (p.sides["-wal"] == nil || p.sides["-shm"] == nil) {
		now, err := f.Stat()
		if err != nil || now.Size() != p.db.Size() || !now.ModTime().Equal(p.db.ModTime()) {
			return false
		}
	}
	hot, err := hotJournal(p.root, p.rel, f)
	return err == nil && !hot
}

// hotJournal reports whether the database (open as db) has a hot rollback journal: one that
// holds a transaction while no connection holds the RESERVED lock (its writer died). Such a
// database is only consistent after the journal is rolled back, which the read-only snapshot
// cannot do. A journal of a live writer (RESERVED held) is not hot.
func hotJournal(root *os.Root, rel string, db *os.File) (bool, error) {
	jf, err := root.OpenFile(rel+"-journal", os.O_RDONLY|openNoFollow|openNonblock, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer jf.Close()
	if ji, err := jf.Stat(); err != nil || !ji.Mode().IsRegular() {
		return false, errors.New("journal inválido")
	}
	head := make([]byte, len(sqliteJournalMagic))
	if n, _ := jf.ReadAt(head, 0); n < len(head) || !bytes.Equal(head, sqliteJournalMagic) {
		return false, nil
	}
	// SQLite's RESERVED lock is a write lock on the byte after PENDING_BYTE (0x40000000).
	lk := unix.Flock_t{Type: unix.F_WRLCK, Whence: 0, Start: 0x40000001, Len: 1}
	if err := unix.FcntlFlock(db.Fd(), unix.F_GETLK, &lk); err != nil {
		return false, err
	}
	return lk.Type == unix.F_UNLCK, nil
}
