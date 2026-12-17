package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// beatBuffer is an archive destination that takes keepalives and a final flush.
type beatBuffer struct {
	bytes.Buffer
	beats, flushes atomic.Int32
}

func (b *beatBuffer) Beat() error  { b.beats.Add(1); return nil }
func (b *beatBuffer) Flush() error { b.flushes.Add(1); return nil }

// While a snapshot runs nothing flows to the panel: Archive beats so the panel's stall
// watchdog does not abort a backup of a big database, and stops beating once it is done.
func TestArchiveBeatsWhileSnapshotting(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	sqliteFile(t, e, "data.db")
	e.d.beatEvery = 5 * time.Millisecond
	e.d.archiveSnapshot = func(string) func() {
		time.Sleep(80 * time.Millisecond) // a slow VACUUM INTO
		return func() {}
	}
	var w beatBuffer
	if err := e.d.Archive(context.Background(), tid, &w); err != nil {
		t.Fatal(err)
	}
	if n := w.beats.Load(); n < 3 {
		t.Fatalf("beats = %d", n)
	}
	after := w.beats.Load()
	time.Sleep(30 * time.Millisecond)
	if w.beats.Load() != after {
		t.Fatal("still beating after the archive ended")
	}
	if w.flushes.Load() != 1 {
		t.Fatalf("flushes = %d", w.flushes.Load())
	}
	if got := readZip(t, w.Bytes()); got["data.db"] == nil {
		t.Fatalf("db missing: %v", names(got))
	}
}

// dbValue reads the single value of table t from a database snapshot.
func dbValue(t *testing.T, snap []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "snap.db")
	if err := os.WriteFile(p, snap, 0o600); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t, p, false)
	var v string
	if err := db.QueryRow(`SELECT v FROM t`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// valueDB creates a database with one value at path.
func valueDB(t *testing.T, path, v string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db := openTestDB(t, path, false)
	if _, err := db.Exec(`CREATE TABLE t(v TEXT); INSERT INTO t VALUES (?)`, v); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

// A bot that swaps a directory of its app/ for a symlink (to another bot's files, or the
// panel's) between the archive's check and SQLite's open must not get those files into its
// backup: SQLite reads the inode the archive opened, through links in a root-only dir.
func TestArchiveSnapshotIgnoresSwappedDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the database is pinned by inode only on Linux")
	}
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	valueDB(t, filepath.Join(app, "data", "bot.db"), "dados-do-bot")
	other := filepath.Join(t.TempDir(), "outro")
	valueDB(t, filepath.Join(other, "bot.db"), "segredo-de-outro")
	var swapped bool
	e.d.archiveSnapshot = func(rel string) func() {
		if rel != filepath.Join("data", "bot.db") {
			return func() {}
		}
		if err := os.Rename(filepath.Join(app, "data"), filepath.Join(app, "data.real")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, filepath.Join(app, "data")); err != nil {
			t.Fatal(err)
		}
		swapped = true
		return func() { // put it back, so the copy is accepted and its content can be checked
			if err := os.Remove(filepath.Join(app, "data")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(app, "data.real"), filepath.Join(app, "data")); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := archiveZip(t, e)
	if !swapped {
		t.Fatal("hook not called")
	}
	if v := dbValue(t, got["data/bot.db"]); v != "dados-do-bot" {
		t.Fatalf("snapshot holds %q", v)
	}
	for n, b := range got {
		if bytes.Contains(b, []byte("segredo-de-outro")) {
			t.Fatalf("%s holds the other database", n)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
		t.Fatalf("tmp leftovers: %v", ents)
	}
	if ents, _ := os.ReadDir(other); len(ents) != 1 {
		t.Fatalf("files appeared beside the other database: %v", ents)
	}
}

// A database replaced (or a directory swapped and left) while the snapshot ran fails the
// backup instead of archiving a copy of a file that is no longer the bot's.
func TestArchiveSnapshotFailsWhenDatabaseReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an open file cannot be replaced on Windows")
	}
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	app := e.lay.AppDir(tid)
	valueDB(t, filepath.Join(app, "bot.db"), "velho")
	valueDB(t, filepath.Join(app, "novo.tmp"), "novo")
	e.d.archiveSnapshot = func(rel string) func() {
		if rel == "bot.db" {
			if err := os.Rename(filepath.Join(app, "novo.tmp"), filepath.Join(app, "bot.db")); err != nil {
				t.Fatal(err)
			}
		}
		return func() {}
	}
	var buf bytes.Buffer
	err := e.d.Archive(context.Background(), tid, &buf)
	if err == nil || !strings.Contains(err.Error(), "mudou durante a cópia") {
		t.Fatalf("err = %v", err)
	}
}
