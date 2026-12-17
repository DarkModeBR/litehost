package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

func newPanelStore(t *testing.T) *PanelStore {
	t.Helper()
	return &PanelStore{Dir: filepath.Join(t.TempDir(), "panel-backups")}
}

func panelFiles(t *testing.T, s *PanelStore) []string {
	t.Helper()
	ents, _ := os.ReadDir(s.Dir)
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func panelName(i int) string { return fmt.Sprintf("202612%02d-040000", i) }

func TestPanelPutKeepsSeven(t *testing.T) {
	s := newPanelStore(t)
	ctx := context.Background()
	for i := 1; i <= 9; i++ {
		body := []byte(strings.Repeat("p", i))
		n, err := s.Put(panelName(i), bytes.NewReader(body))
		if err != nil || n != int64(i) {
			t.Fatalf("put %d: %d, %v", i, n, err)
		}
		// Until confirmed, the copy is only a .part: it neither counts nor is pruned.
		if _, err := os.Stat(filepath.Join(s.Dir, panelName(i)+".zip")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("put %d final before confirm: %v", i, err)
		}
		if err := s.Confirm(ctx, panelName(i), int64(i)); err != nil {
			t.Fatalf("confirm %d: %v", i, err)
		}
	}
	var want []string
	for i := 3; i <= 9; i++ {
		want = append(want, panelName(i)+".zip")
	}
	if got := panelFiles(t, s); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files %v, want %v", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, panelName(9)+".zip")); string(b) != strings.Repeat("p", 9) {
		t.Fatalf("content %q", b)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(s.Dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode %v, %v", fi.Mode(), err)
		}
		if fi, err := os.Stat(filepath.Join(s.Dir, panelName(9)+".zip")); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode %v, %v", fi.Mode(), err)
		}
	}

	// An unconfirmed put never makes the retention drop a good copy, and a confirm with the
	// wrong size removes the partial file and keeps the 7.
	if _, err := s.Put(panelName(10), bytes.NewReader([]byte("abc"))); err != nil {
		t.Fatal(err)
	}
	if got := panelFiles(t, s); len(got) != 8 || got[7] != panelName(10)+".zip.part" {
		t.Fatalf("files %v", got)
	}
	err := s.Confirm(ctx, panelName(10), 4)
	if err == nil || !strings.Contains(err.Error(), "tamanho diferente") {
		t.Fatalf("mismatch: %v", err)
	}
	if got := panelFiles(t, s); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("after mismatch %v", got)
	}
	// Foreign files in the dir are never pruned.
	os.WriteFile(filepath.Join(s.Dir, "leia-me.txt"), []byte("x"), 0o600)
	if _, err := s.Put(panelName(11), bytes.NewReader([]byte("z"))); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(ctx, panelName(11), 1); err != nil {
		t.Fatal(err)
	}
	got := panelFiles(t, s)
	if len(got) != 8 || got[0] != panelName(4)+".zip" || got[7] != "leia-me.txt" {
		t.Fatalf("files %v", got)
	}
}

// A copy whose name sorts older than the 7 kept (a panel restored with its clock behind) is
// what the panel now counts as its backup: the retention never deletes the copy it confirms.
func TestPanelConfirmNeverPrunesTheConfirmedCopy(t *testing.T) {
	s := newPanelStore(t)
	ctx := context.Background()
	for i := 2; i <= 8; i++ {
		if _, err := s.Put(panelName(i), bytes.NewReader([]byte("x"))); err != nil {
			t.Fatal(err)
		}
		if err := s.Confirm(ctx, panelName(i), 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(panelName(1), bytes.NewReader([]byte("velho"))); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(ctx, panelName(1), 5); err != nil {
		t.Fatal(err)
	}
	got := panelFiles(t, s)
	if len(got) != 7 || got[0] != panelName(1)+".zip" || got[1] != panelName(3)+".zip" {
		t.Fatalf("files %v", got)
	}
}

func TestPanelPutFailureRemovesPart(t *testing.T) {
	s := newPanelStore(t)
	_, err := s.Put(panelName(1), &failingReader{data: []byte("meio"), err: errors.New("a origem falhou")})
	if err == nil || err.Error() != "a origem falhou" {
		t.Fatalf("err %v", err)
	}
	if got := panelFiles(t, s); len(got) != 0 {
		t.Fatalf("files %v", got)
	}
	// The confirm reports the put's reason.
	if err := s.Confirm(context.Background(), panelName(1), 4); err == nil || err.Error() != "a origem falhou" {
		t.Fatalf("confirm %v", err)
	}
	// Disk full → pt-BR message.
	s.create = func(string) (storeFile, error) { return &enospcFile{}, nil }
	_, err = s.Put(panelName(2), bytes.NewReader([]byte("x")))
	if err == nil || err.Error() != "Sem espaço em disco na máquina que guarda os backups." {
		t.Fatalf("enospc %v", err)
	}
}

type enospcFile struct{}

func (enospcFile) Write([]byte) (int, error) { return 0, syscall.ENOSPC }
func (enospcFile) Sync() error               { return nil }
func (enospcFile) Close() error              { return nil }

func TestPanelPutValidatesName(t *testing.T) {
	s := newPanelStore(t)
	for _, bad := range []string{"", "../x", "20261217-04000", "20261217_040000", "/etc/passwd", "20261217-040000.zip"} {
		if _, err := s.Put(bad, bytes.NewReader(nil)); err == nil {
			t.Errorf("put %q accepted", bad)
		}
		if err := s.Confirm(context.Background(), bad, 0); err == nil {
			t.Errorf("confirm %q accepted", bad)
		}
	}
}

func TestPanelConfirmWaitsAndTimesOut(t *testing.T) {
	s := newPanelStore(t)
	s.confirmWait = 2 * time.Second
	done := make(chan error, 1)
	go func() { done <- s.Confirm(context.Background(), panelName(1), 3) }()
	time.Sleep(50 * time.Millisecond)
	if _, err := s.Put(panelName(1), bytes.NewReader([]byte("abc"))); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("confirm %v", err)
	}
	s.confirmWait = 100 * time.Millisecond
	if err := s.Confirm(context.Background(), panelName(2), 3); err == nil || !strings.Contains(err.Error(), "não chegou") {
		t.Fatalf("unknown: %v", err)
	}
}

func TestPanelStoreRemovesStaleParts(t *testing.T) {
	s := newPanelStore(t)
	os.MkdirAll(s.Dir, 0o700)
	os.WriteFile(filepath.Join(s.Dir, panelName(1)+".zip.part"), []byte("velho"), 0o600)
	os.WriteFile(filepath.Join(s.Dir, panelName(2)+".zip"), []byte("bom"), 0o600)
	s.removeParts()
	if got := panelFiles(t, s); len(got) != 1 || got[0] != panelName(2)+".zip" {
		t.Fatalf("files %v", got)
	}
	// A new put also drops a part no put is writing (the panel died before confirming).
	os.WriteFile(filepath.Join(s.Dir, panelName(3)+".zip.part"), []byte("velho"), 0o600)
	if _, err := s.Put(panelName(4), bytes.NewReader([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	if got := panelFiles(t, s); strings.Join(got, ",") != panelName(2)+".zip,"+panelName(4)+".zip.part" {
		t.Fatalf("files %v", got)
	}
}

// The panel-put tunnel and panel.backup.confirm through a real client: a whole put confirmed
// becomes a copy; an aborted one never does, and its confirm says why.
func TestPanelPutTunnel(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	s := newPanelStore(t)
	startTunnelClient(t, srv.URL, func(c *Client) { c.ServePanelBackups(s) })
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	payload := bytes.Repeat([]byte("painel-"), 30000)
	put := openKind(t, pc, tuns, "1", protocol.TunnelPanelPut, protocol.PanelPutArgs{Name: panelName(1)})
	if _, err := tunnel.NewWriter(ctx, put).Write(payload); err != nil {
		t.Fatal(err)
	}
	tunnel.CloseOK(put)
	if r := call(t, pc, "2", protocol.TypePanelBackupConfirm, protocol.PanelBackupConfirmReq{Name: panelName(1), Size: int64(len(payload))}); r.Error != "" {
		t.Fatalf("confirm: %q", r.Error)
	}
	if b, err := os.ReadFile(filepath.Join(s.Dir, panelName(1)+".zip")); err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("stored %d bytes, %v", len(b), err)
	}

	bad := openKind(t, pc, tuns, "3", protocol.TunnelPanelPut, protocol.PanelPutArgs{Name: panelName(2)})
	tunnel.NewWriter(ctx, bad).Write([]byte("metade"))
	tunnel.CloseErr(bad, "o painel falhou")
	r := call(t, pc, "4", protocol.TypePanelBackupConfirm, protocol.PanelBackupConfirmReq{Name: panelName(2), Size: 6})
	if !strings.Contains(r.Error, "o painel falhou") {
		t.Fatalf("confirm of aborted put: %q", r.Error)
	}
	if got := panelFiles(t, s); len(got) != 1 || got[0] != panelName(1)+".zip" {
		t.Fatalf("files %v", got)
	}
	// A malformed name is refused before anything is written.
	evil := openKind(t, pc, tuns, "5", protocol.TunnelPanelPut, protocol.PanelPutArgs{Name: "../../etc/x"})
	if _, err := io.ReadAll(tunnel.NewReader(ctx, evil)); err == nil {
		t.Fatal("bad name accepted")
	}
	if r := call(t, pc, "6", protocol.TypePanelBackupConfirm, protocol.PanelBackupConfirmReq{Name: "../x", Size: 1}); r.Error == "" {
		t.Fatal("bad confirm accepted")
	}
}
