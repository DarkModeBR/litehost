package panelbackup

import (
	"archive/zip"
	"bytes"
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oldPanel fills dst with the files of a panel that a restore replaces.
func oldPanel(t *testing.T, dst string) map[string]string {
	t.Helper()
	old := map[string]string{"panel.db": "antigo", "panel.db-wal": "wal antigo", "secret.key": "chave antiga"}
	for name, body := range old {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dst, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "acme", "cert"), []byte("cert antigo"), 0o600); err != nil {
		t.Fatal(err)
	}
	old["acme/cert"] = "cert antigo"
	return old
}

func assertOldPanel(t *testing.T, dst string, old map[string]string) {
	t.Helper()
	for name, body := range old {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil || string(got) != body {
			t.Fatalf("%s = %q, %v (want %q)", name, got, err, body)
		}
	}
	if aside, _ := filepath.Glob(filepath.Join(dst, "*.antes-restauracao-*")); len(aside) != 0 {
		t.Fatalf("left aside: %v", aside)
	}
	if _, err := os.Stat(filepath.Join(dst, journalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left: %v", err)
	}
}

// failRenameTo makes the swap's rename of anything onto dst/name fail (or panic, standing for
// the machine stopping there).
func failRenameTo(t *testing.T, target string, crash bool) {
	t.Helper()
	orig := rename
	t.Cleanup(func() { rename = orig })
	rename = func(from, to string) error {
		if to == target {
			if crash {
				panic("queda simulada")
			}
			return errors.New("disco com defeito")
		}
		return orig(from, to)
	}
}

func TestRestoreSwapFailureIsUndone(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	dst := t.TempDir()
	old := oldPanel(t, dst)
	failRenameTo(t, filepath.Join(dst, "panel.db"), false) // the last step: key and acme are already in

	_, err := Restore(zp, dst, true)
	if err == nil || !strings.Contains(err.Error(), "disco com defeito") {
		t.Fatalf("err %v", err)
	}
	assertOldPanel(t, dst, old)
	if left, _ := filepath.Glob(filepath.Join(dst, ".restore-*")); len(left) != 0 {
		t.Fatalf("staging left: %v", left)
	}
}

func TestRecoverUndoesInterruptedSwap(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	dst := t.TempDir()
	old := oldPanel(t, dst)
	failRenameTo(t, filepath.Join(dst, "panel.db"), true)
	func() {
		defer func() { _ = recover() }()
		_, _ = Restore(zp, dst, true)
		t.Fatal("no crash")
	}()
	rename = os.Rename

	// Half-way: no panel.db, the backup's key in place, the journal says how to go back.
	if _, err := os.Stat(filepath.Join(dst, "panel.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("panel.db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, journalName)); err != nil {
		t.Fatalf("journal: %v", err)
	}
	if _, err := Restore(zp, dst, true); err == nil || !strings.Contains(err.Error(), "interrompida") {
		t.Fatalf("restore over an interrupted one: %v", err)
	}
	// A crash also leaves temporary dirs with copies of the database.
	for _, d := range []string{".snapshot-123", ".restore-456"} {
		if err := os.MkdirAll(filepath.Join(dst, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, d, "panel.db"), []byte("copia"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rec, err := Recover(dst)
	if err != nil || !rec.Repaired || len(rec.Leftovers) != 0 {
		t.Fatalf("recover %+v %v", rec, err)
	}
	assertOldPanel(t, dst, old)
	for _, pat := range []string{".snapshot-*", ".restore-*"} {
		if left, _ := filepath.Glob(filepath.Join(dst, pat)); len(left) != 0 {
			t.Fatalf("left %v", left)
		}
	}
	// Nothing to do the second time; and the restore now works.
	if rec, err := Recover(dst); err != nil || rec.Repaired {
		t.Fatalf("second recover %+v %v", rec, err)
	}
	if _, err := Restore(zp, dst, true); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverInterruptedFreshRestore(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	dst := t.TempDir() // a new machine: nothing to put aside
	failRenameTo(t, filepath.Join(dst, "panel.db"), true)
	func() {
		defer func() { _ = recover() }()
		_, _ = Restore(zp, dst, false)
	}()
	rename = os.Rename
	if _, err := os.Stat(filepath.Join(dst, "secret.key")); err != nil {
		t.Fatalf("the key was not in yet: %v", err)
	}
	if rec, err := Recover(dst); err != nil || !rec.Repaired {
		t.Fatalf("recover %+v %v", rec, err)
	}
	// Back to an empty data dir (a half restore never looks like a panel).
	if left, _ := os.ReadDir(dst); len(left) != 0 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Fatalf("left %v", names)
	}
}

func TestRecoverRejectsForeignJournal(t *testing.T) {
	dst := t.TempDir()
	outside := filepath.Join(filepath.Dir(dst), "fora.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(outside)
	j := `{"staging":".restore-1","aside":{"panel.db":"../fora.txt","panel.db-wal":"","panel.db-shm":"","panel.db-journal":"","secret.key":"","acme":""}}`
	if err := os.WriteFile(filepath.Join(dst, journalName), []byte(j), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(dst); err == nil {
		t.Fatal("journal pointing outside the data dir accepted")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file touched: %v", err)
	}
}

func TestRestoreRejectsSymlinkEntry(t *testing.T) {
	entries := validEntries(t)
	zp := filepath.Join(t.TempDir(), "x.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, _ := zw.Create(e[0])
		_, _ = w.Write([]byte(e[1]))
	}
	hdr := &zip.FileHeader{Name: "acme/link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, _ := zw.CreateHeader(hdr)
	_, _ = w.Write([]byte("/etc/shadow"))
	_ = zw.Close()
	if err := os.WriteFile(zp, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if _, err := Restore(zp, dst, false); err == nil || !strings.Contains(err.Error(), "acme/link") {
		t.Fatalf("symlink entry: %v", err)
	}
	if _, err := Check(zp); err == nil {
		t.Fatal("Check accepted a symlink entry")
	}
	if left, _ := os.ReadDir(dst); len(left) != 0 {
		t.Fatalf("wrote %d entries", len(left))
	}
}

// lyingZip has a valid backup whose secret.key entry declares 32 bytes but holds more.
func lyingZip(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range validEntries(t) {
		if e[0] == "secret.key" {
			continue
		}
		w, _ := zw.Create(e[0])
		_, _ = w.Write([]byte(e[1]))
	}
	body := bytes.Repeat([]byte("k"), 4096)
	hdr := &zip.FileHeader{Name: "secret.key", Method: zip.Store, CRC32: crc32.ChecksumIEEE(body),
		CompressedSize64: uint64(len(body)), UncompressedSize64: 32}
	w, err := zw.CreateRaw(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(body)
	_ = zw.Close()
	zp := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(zp, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return zp
}

func TestRestoreRejectsEntryLargerThanDeclared(t *testing.T) {
	zp := lyingZip(t)
	dst := t.TempDir()
	if _, err := Restore(zp, dst, false); err == nil {
		t.Fatal("entry larger than declared accepted")
	}
	if left, _ := os.ReadDir(dst); len(left) != 0 {
		t.Fatalf("wrote %d entries", len(left))
	}
	if _, err := Check(zp); err == nil {
		t.Fatal("Check accepted it")
	}
}

func TestCheckReadsWholeZip(t *testing.T) {
	dir, st := panelDir(t)
	zp := snapshotFile(t, st, dir)
	m, err := Check(zp)
	if err != nil || m.Domain != "painel.duckdns.org" {
		t.Fatalf("good zip: %+v %v", m, err)
	}
	// A damaged byte inside panel.db's data fails its CRC.
	b, _ := os.ReadFile(zp)
	zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	var off int64
	for _, f := range zr.File {
		if f.Name == "panel.db" {
			off, _ = f.DataOffset()
		}
	}
	bad := append([]byte(nil), b...)
	bad[off+40] ^= 0xff
	bp := filepath.Join(t.TempDir(), "bad.zip")
	_ = os.WriteFile(bp, bad, 0o600)
	if _, err := Check(bp); err == nil {
		t.Fatal("damaged zip accepted")
	}
	// A cut download is not a zip.
	cut := filepath.Join(t.TempDir(), "cut.zip")
	_ = os.WriteFile(cut, b[:len(b)/2], 0o600)
	if _, err := Check(cut); err == nil {
		t.Fatal("cut zip accepted")
	}
}

// A journal missing any of the swap's files is corrupt: nothing is undone (a missing entry
// would read as "absent before the swap" and its undo would remove the live file).
func TestRecoverRefusesIncompleteJournal(t *testing.T) {
	for _, j := range []string{
		`{"aside":{}}`,
		`{"staging":".restore-1","aside":{}}`,
		`{"staging":".restore-1","aside":{"panel.db":"","panel.db-wal":"","panel.db-shm":"","panel.db-journal":"","secret.key":""}}`,
		`{"staging":"../x","aside":{"panel.db":"","panel.db-wal":"","panel.db-shm":"","panel.db-journal":"","secret.key":"","acme":""}}`,
	} {
		dst := t.TempDir()
		old := oldPanel(t, dst)
		if err := os.WriteFile(filepath.Join(dst, journalName), []byte(j), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Recover(dst)
		if err == nil || !strings.Contains(err.Error(), "incompleto") {
			t.Fatalf("%s: %v", j, err)
		}
		for name, body := range old {
			if got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name))); err != nil || string(got) != body {
				t.Fatalf("%s: %s = %q, %v", j, name, got, err)
			}
		}
	}
}

// What an interrupted root restore-backup leaves, seen by the panel's own user: a journal it
// can't read stops the start with the way out; a staging dir it can't remove is only listed.
func TestRecoverPermissionDenied(t *testing.T) {
	denied := &fs.PathError{Op: "open", Err: fs.ErrPermission}
	origRead, origRemove := readJournal, removeAll
	t.Cleanup(func() { readJournal, removeAll = origRead, origRemove })

	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, journalName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	readJournal = func(string) ([]byte, error) { return nil, denied }
	_, err := Recover(dst)
	if err == nil || !strings.Contains(err.Error(), "sudo litehost-panel restore-backup --force --data "+dst) ||
		!strings.Contains(err.Error(), "sudo chown -R litehost:litehost "+dst) {
		t.Fatalf("unreadable journal: %v", err)
	}

	readJournal = origRead
	dst = t.TempDir()
	for _, d := range []string{".restore-9", ".snapshot-9"} {
		if err := os.MkdirAll(filepath.Join(dst, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	removeAll = func(p string) error {
		if strings.Contains(p, ".restore-") {
			return denied
		}
		return os.RemoveAll(p)
	}
	rec, err := Recover(dst)
	if err != nil || rec.Repaired || len(rec.Leftovers) != 1 || rec.Leftovers[0] != ".restore-9" {
		t.Fatalf("leftovers: %+v %v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".snapshot-9")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot leftover kept: %v", err)
	}
}

// The journal's temp file is created afresh: a link (or file) left at its name by whoever can
// write the data dir is removed, never followed or written through.
func TestWriteJournalDoesNotFollowLinks(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "alvo")
	if err := os.WriteFile(victim, []byte("intacto"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, journalName+".tmp")
	if err := os.Symlink(victim, tmp); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	j := journal{Staging: "x", Aside: map[string]string{"panel.db": ""}}
	if err := writeJournal(dir, j); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "intacto" {
		t.Fatalf("link followed: %q", b)
	}
	b, err := os.ReadFile(filepath.Join(dir, journalName))
	if err != nil || !strings.Contains(string(b), `"staging":"x"`) {
		t.Fatalf("journal %q %v", b, err)
	}
	if fi, err := os.Lstat(filepath.Join(dir, journalName)); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("journal is not a regular file: %v", err)
	}
}
