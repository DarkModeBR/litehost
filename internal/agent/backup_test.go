package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, base, rel, content string) {
	t.Helper()
	p := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, base, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(base, rel string) bool {
	_, err := os.Lstat(filepath.Join(base, filepath.FromSlash(rel)))
	return err == nil
}

func TestBackupSkipsIgnored(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, app, "a.js", "a")
	write(t, app, "node_modules/x", "nm")
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	if exists(prev, "node_modules") || !exists(prev, "a.js") {
		t.Error("backup content wrong")
	}
	if matches, _ := filepath.Glob(prev + ".tmp-*"); len(matches) != 0 {
		t.Errorf("temp dirs left: %v", matches)
	}
}

func TestBackupFailureKeepsOldPrev(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, prev, "old.js", "old")
	write(t, app, "a.js", "a")
	// A directory with no read permission is not portable; force a failure
	// through a missing source dir instead.
	if err := Backup(filepath.Join(root, "missing"), prev); err == nil {
		t.Fatal("expected error")
	}
	if read(t, prev, "old.js") != "old" {
		t.Error("old prev damaged")
	}
	if matches, _ := filepath.Glob(prev + ".tmp-*"); len(matches) != 0 {
		t.Errorf("temp dirs left: %v", matches)
	}
}

func TestRestoreCodeKeepsData(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	// v1
	write(t, app, "index.js", "v1")
	write(t, app, "old-only.js", "o")
	m1, _ := HashTree(app)
	// update to v2: backup v1, code changes, bot writes data
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	write(t, app, "index.js", "v2")
	write(t, app, "v2-only.js", "n")
	os.Remove(filepath.Join(app, "old-only.js"))
	m2, _ := HashTree(app)
	write(t, app, "data.db", "db")
	write(t, app, "data.db-wal", "wal")
	write(t, app, "data.db-shm", "shm")
	write(t, app, "node_modules/x", "nm")
	if err := RestoreCode(prev, app, m1, m2); err != nil {
		t.Fatal(err)
	}
	if read(t, app, "index.js") != "v1" || read(t, app, "old-only.js") != "o" {
		t.Error("code not restored")
	}
	if exists(app, "v2-only.js") {
		t.Error("v2-only file not removed")
	}
	if read(t, app, "data.db") != "db" || read(t, app, "data.db-wal") != "wal" || read(t, app, "data.db-shm") != "shm" {
		t.Error("data rolled back")
	}
	if read(t, app, "node_modules/x") != "nm" {
		t.Error("node_modules touched")
	}
}

func TestRestoreCodeDataWinsOverPrevPath(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, prev, "cfg.json", "from-prev")
	write(t, app, "cfg.json", "bot-edited")
	prevM := Manifest{"cfg.json": "x"}
	if err := RestoreCode(prev, app, prevM, Manifest{}); err != nil {
		t.Fatal(err)
	}
	if read(t, app, "cfg.json") != "bot-edited" {
		t.Error("data overwritten")
	}
}

func TestBackupReplacesPrev(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, prev, "stale.js", "s")
	write(t, app, "a.js", "a")
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	if exists(prev, "stale.js") || !exists(prev, "a.js") {
		t.Error("prev not replaced")
	}
}

func TestSymlinksNeverFollowed(t *testing.T) {
	root := t.TempDir()
	app, prev, outside := filepath.Join(root, "app"), filepath.Join(root, "prev"), filepath.Join(root, "outside")
	write(t, app, "a.js", "a")
	write(t, outside, "secret.txt", "secret")
	write(t, outside, "dir/inner.txt", "inner")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(app, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "dir"), filepath.Join(app, "linkdir")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	m, err := HashTree(app)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 || m["a.js"] == "" {
		t.Errorf("HashTree = %v", m)
	}
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	if exists(prev, "link.txt") || exists(prev, "linkdir") {
		t.Error("backup copied a symlink")
	}
	if err := RestoreCode(prev, app, m, m); err != nil {
		t.Fatal(err)
	}
	if !exists(app, "link.txt") || !exists(app, "linkdir") {
		t.Error("restore must not remove bot symlinks it does not own")
	}
	if read(t, outside, "secret.txt") != "secret" || read(t, outside, "dir/inner.txt") != "inner" {
		t.Error("outside files touched")
	}
}

func TestRestoreCodeMissingPrevFileLeavesAppUntouched(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, app, "a.js", "orig")
	m, _ := HashTree(app)
	write(t, prev, "b.js", "b")
	err := RestoreCode(prev, app, Manifest{"b.js": "x", "gone.js": "y"}, m)
	if !errors.Is(err, ErrRestorePreflight) {
		t.Fatalf("err %v", err)
	}
	if read(t, app, "a.js") != "orig" || exists(app, "b.js") {
		t.Error("app modified")
	}
	if err := RestoreCode(filepath.Join(root, "nope"), app, Manifest{}, m); !errors.Is(err, ErrRestorePreflight) {
		t.Fatalf("err %v", err)
	}
}

func TestBackupSwapLeavesNoAside(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, prev, "old.js", "o")
	write(t, app, "a.js", "a")
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	if exists(prev, "old.js") || !exists(prev, "a.js") {
		t.Error("prev not replaced")
	}
	if m, _ := filepath.Glob(prev + ".old-*"); len(m) != 0 {
		t.Errorf("aside left: %v", m)
	}
}
