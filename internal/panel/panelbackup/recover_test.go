package panelbackup

import (
	"archive/zip"
	"bytes"
	"errors"
	"hash/crc32"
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

	repaired, err := Recover(dst)
	if err != nil || !repaired {
		t.Fatalf("recover %v %v", repaired, err)
	}
	assertOldPanel(t, dst, old)
	for _, pat := range []string{".snapshot-*", ".restore-*"} {
		if left, _ := filepath.Glob(filepath.Join(dst, pat)); len(left) != 0 {
			t.Fatalf("left %v", left)
		}
	}
	// Nothing to do the second time; and the restore now works.
	if repaired, err := Recover(dst); err != nil || repaired {
		t.Fatalf("second recover %v %v", repaired, err)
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
	if repaired, err := Recover(dst); err != nil || !repaired {
		t.Fatalf("recover %v %v", repaired, err)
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
	j := `{"staging":".restore-1","aside":{"panel.db":"../fora.txt"}}`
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
