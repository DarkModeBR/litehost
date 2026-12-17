package agent

import (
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

func TestBackupRestore(t *testing.T) {
	root := t.TempDir()
	app, prev := filepath.Join(root, "app"), filepath.Join(root, "prev")
	write(t, app, "a.js", "orig")
	write(t, app, "data.db", "db")
	write(t, app, "node_modules/x", "nm")
	write(t, app, "sub/deep.js", "deep")
	if err := Backup(app, prev); err != nil {
		t.Fatal(err)
	}
	if exists(prev, "node_modules") {
		t.Error("backup copied node_modules")
	}
	write(t, app, "a.js", "edited")
	write(t, app, "b.js", "new")
	write(t, app, "sub/extra.js", "e")
	write(t, app, "sub/node_modules/z", "keep")
	if err := Restore(prev, app); err != nil {
		t.Fatal(err)
	}
	if read(t, app, "a.js") != "orig" {
		t.Error("a.js not restored")
	}
	if exists(app, "b.js") || exists(app, "sub/extra.js") {
		t.Error("new files not removed")
	}
	if read(t, app, "data.db") != "db" || read(t, app, "sub/deep.js") != "deep" {
		t.Error("data lost")
	}
	if read(t, app, "node_modules/x") != "nm" || read(t, app, "sub/node_modules/z") != "keep" {
		t.Error("node_modules touched")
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
	if err := Restore(prev, app); err != nil {
		t.Fatal(err)
	}
	if exists(app, "link.txt") || exists(app, "linkdir") {
		t.Error("restore left symlinks")
	}
	if read(t, outside, "secret.txt") != "secret" || read(t, outside, "dir/inner.txt") != "inner" {
		t.Error("outside files touched")
	}
}

func TestRestoreMissingPrevLeavesAppUntouched(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	write(t, app, "a.js", "orig")
	write(t, app, "data.db", "db")
	if err := Restore(filepath.Join(root, "prev"), app); err == nil {
		t.Fatal("expected error")
	}
	if read(t, app, "a.js") != "orig" || read(t, app, "data.db") != "db" {
		t.Error("app modified")
	}
}
