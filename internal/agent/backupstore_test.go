package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	bid1 = "0123456789abcdef"
	bid2 = "fedcba9876543210"
)

func newStore(t *testing.T) *BackupStore {
	t.Helper()
	return &BackupStore{Dir: filepath.Join(t.TempDir(), "backups")}
}

func storeFiles(t *testing.T, s *BackupStore, bot string) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(s.Dir, bot))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// failingReader returns data, then err.
type failingReader struct {
	data []byte
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, f.err
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}

func TestBackupStorePutOpenDelete(t *testing.T) {
	s := newStore(t)
	n, err := s.Put(tid, bid1, strings.NewReader("zip-bytes"))
	if err != nil || n != 9 {
		t.Fatalf("put: %d %v", n, err)
	}
	f, err := s.Open(tid, bid1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "zip-bytes" {
		t.Fatalf("content %q", b)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{s.Dir: 0o700, filepath.Join(s.Dir, tid): 0o700, filepath.Join(s.Dir, tid, bid1+".zip"): 0o600} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %v %v", p, fi.Mode(), err)
			}
		}
	}
	if _, err := s.Put(tid, bid1, strings.NewReader("again")); err == nil {
		t.Fatal("overwrote an existing backup")
	}
	if _, err := s.Put(tid, bid2, strings.NewReader("two")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(tid, []string{bid1, "1111111111111111"}); err != nil { // missing ids are fine
		t.Fatal(err)
	}
	if got := storeFiles(t, s, tid); len(got) != 1 || got[0] != bid2+".zip" {
		t.Fatalf("files = %v", got)
	}
	if _, err := s.Open(tid, bid1); err == nil || err.Error() != "Backup não encontrado nesta máquina." {
		t.Fatalf("open deleted: %v", err)
	}
	if err := s.DeleteAll(tid); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, tid)); !os.IsNotExist(err) {
		t.Fatalf("bot dir kept: %v", err)
	}
	if err := s.DeleteAll(tid); err != nil { // idempotent
		t.Fatal(err)
	}
}

func TestBackupStorePutFailureRemovesPart(t *testing.T) {
	s := newStore(t)
	if _, err := s.Put(tid, bid2, strings.NewReader("older backup")); err != nil {
		t.Fatal(err)
	}
	n, err := s.Put(tid, bid1, &failingReader{data: make([]byte, 100<<10), err: errors.New("conexão interrompida")})
	if err == nil || !strings.Contains(err.Error(), "conexão interrompida") {
		t.Fatalf("err = %v (n=%d)", err, n)
	}
	if got := storeFiles(t, s, tid); len(got) != 1 || got[0] != bid2+".zip" {
		t.Fatalf("files = %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, tid, bid2+".zip")); string(b) != "older backup" {
		t.Fatalf("sibling changed: %q", b)
	}
	// A write failure (disk full) is reported in pt-BR and cleaned up too.
	s.create = func(name string) (storeFile, error) {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, err
		}
		return &fullFile{f: f}, nil
	}
	_, err = s.Put(tid, "2222222222222222", strings.NewReader(strings.Repeat("x", 1000)))
	if err == nil || err.Error() != "Sem espaço em disco na máquina que guarda os backups." {
		t.Fatalf("disk full err = %v", err)
	}
	if got := storeFiles(t, s, tid); len(got) != 1 {
		t.Fatalf("files = %v", got)
	}
}

// fullFile fails every write with ENOSPC, as a full disk does.
type fullFile struct{ f *os.File }

func (f *fullFile) Write([]byte) (int, error) {
	return 0, &os.PathError{Op: "write", Path: f.f.Name(), Err: syscall.ENOSPC}
}
func (f *fullFile) Sync() error  { return f.f.Sync() }
func (f *fullFile) Close() error { return f.f.Close() }

func TestBackupStorePathsValidated(t *testing.T) {
	s := newStore(t)
	for _, c := range []struct{ bot, id string }{
		{"../x", bid1}, {"", bid1}, {"ABCD1234", bid1}, {tid, "../../etc/passwd"}, {tid, ""},
		{tid, "0123456789ABCDEF"}, {tid, bid1 + "0"}, {tid, "/etc/passwd"}, {"abcd/234", bid1},
	} {
		if _, err := s.Put(c.bot, c.id, strings.NewReader("x")); err == nil {
			t.Errorf("put %q/%q accepted", c.bot, c.id)
		}
		if f, err := s.Open(c.bot, c.id); err == nil {
			f.Close()
			t.Errorf("open %q/%q accepted", c.bot, c.id)
		}
		if err := s.Delete(c.bot, []string{c.id}); err == nil {
			t.Errorf("delete %q/%q accepted", c.bot, c.id)
		}
		if err := s.Confirm(context.Background(), c.bot, c.id, 1); err == nil {
			t.Errorf("confirm %q/%q accepted", c.bot, c.id)
		}
	}
	for _, bot := range []string{"../x", "", ".."} {
		if err := s.DeleteAll(bot); err == nil {
			t.Errorf("delete all %q accepted", bot)
		}
	}
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatalf("store dir touched: %v", err)
	}
}

func TestBackupConfirmWaitsForPut(t *testing.T) {
	s := newStore(t)
	pr, pw := io.Pipe()
	putDone := make(chan error, 1)
	go func() { _, err := s.Put(tid, bid1, pr); putDone <- err }()
	pw.Write([]byte("hello "))

	confirmed := make(chan error, 1)
	go func() { confirmed <- s.Confirm(context.Background(), tid, bid1, 11) }()
	select {
	case err := <-confirmed:
		t.Fatalf("confirm returned before the put finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	pw.Write([]byte("world"))
	pw.Close()
	if err := <-putDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-confirmed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("confirm never returned")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, tid, bid1+".zip")); err != nil {
		t.Fatal(err)
	}
	// Confirming again (a retried command) still succeeds.
	if err := s.Confirm(context.Background(), tid, bid1, 11); err != nil {
		t.Fatal(err)
	}
}

func TestBackupConfirmBeforePutStarts(t *testing.T) {
	s := newStore(t)
	confirmed := make(chan error, 1)
	go func() { confirmed <- s.Confirm(context.Background(), tid, bid1, 3) }()
	time.Sleep(50 * time.Millisecond)
	if _, err := s.Put(tid, bid1, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-confirmed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("confirm never returned")
	}
}

func TestBackupConfirmReportsPutFailure(t *testing.T) {
	s := newStore(t)
	pr, pw := io.Pipe()
	putDone := make(chan error, 1)
	go func() { _, err := s.Put(tid, bid1, pr); putDone <- err }()
	pw.Write([]byte("partial"))
	confirmed := make(chan error, 1)
	go func() { confirmed <- s.Confirm(context.Background(), tid, bid1, 7) }()
	time.Sleep(50 * time.Millisecond)
	pw.CloseWithError(errors.New("conexão interrompida"))
	<-putDone
	err := <-confirmed
	if err == nil || !strings.Contains(err.Error(), "conexão interrompida") {
		t.Fatalf("confirm err = %v", err)
	}
	// Later confirms report the same failure.
	if err := s.Confirm(context.Background(), tid, bid1, 7); err == nil || !strings.Contains(err.Error(), "conexão interrompida") {
		t.Fatalf("second confirm err = %v", err)
	}
}

func TestBackupConfirmSizeMismatch(t *testing.T) {
	s := newStore(t)
	if _, err := s.Put(tid, bid1, strings.NewReader("0123456789")); err != nil {
		t.Fatal(err)
	}
	err := s.Confirm(context.Background(), tid, bid1, 11)
	if err == nil || !strings.Contains(err.Error(), "tamanho") {
		t.Fatalf("err = %v", err)
	}
	if err := s.Confirm(context.Background(), tid, bid1, 10); err != nil {
		t.Fatal(err)
	}
}

func TestBackupConfirmUnknownTimesOut(t *testing.T) {
	s := newStore(t)
	s.confirmWait = 100 * time.Millisecond
	start := time.Now()
	err := s.Confirm(context.Background(), tid, bid1, 1)
	if err == nil || err.Error() != "A cópia do backup não chegou à máquina de destino." {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("did not honour the wait")
	}
}
