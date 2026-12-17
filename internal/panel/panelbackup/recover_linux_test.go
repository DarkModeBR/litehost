//go:build linux

package panelbackup

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func ownerOf(t *testing.T, p string) uint32 {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Sys().(*syscall.Stat_t).Uid
}

// A root restore-backup interrupted in the middle of its swap leaves the journal and the
// staging dir to the data dir's owner (the panel's user), so the panel can undo it at start.
func TestInterruptedRootRestoreBelongsToDataDirOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("precisa de root (chown)")
	}
	const panelUID, panelGID = 65534, 65534 // nobody: stands for the litehost user
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	dst := t.TempDir()
	oldPanel(t, dst)
	if err := filepath.Walk(dst, func(p string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, panelUID, panelGID)
	}); err != nil {
		t.Fatal(err)
	}
	// The machine "stops" when panel.db is about to move in; note who owns the staging dir
	// and the database in it at that moment (a kill would leave them there).
	var stagingUID, stagedDBUID uint32
	orig := rename
	t.Cleanup(func() { rename = orig })
	rename = func(from, to string) error {
		if to == filepath.Join(dst, "panel.db") {
			stagingUID, stagedDBUID = ownerOf(t, filepath.Dir(from)), ownerOf(t, from)
			panic("queda simulada")
		}
		return orig(from, to)
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = Restore(zp, dst, true)
	}()
	rename = orig
	if stagingUID != panelUID || stagedDBUID != panelUID {
		t.Fatalf("staging dir owned by %d, its panel.db by %d", stagingUID, stagedDBUID)
	}
	if got := ownerOf(t, filepath.Join(dst, journalName)); got != panelUID {
		t.Fatalf("journal owned by %d", got)
	}
	for _, name := range []string{"secret.key", "acme"} { // already moved in
		if got := ownerOf(t, filepath.Join(dst, name)); got != panelUID {
			t.Fatalf("%s owned by %d", name, got)
		}
	}
}
