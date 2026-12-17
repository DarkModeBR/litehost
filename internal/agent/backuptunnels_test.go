package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// openKind sends tunnel.open for kind with args and returns the dialed tunnel.
func openKind(t *testing.T, pc *websocket.Conn, tuns chan dialedTunnel, cmdID, kind string, args any) *websocket.Conn {
	t.Helper()
	req := protocol.TunnelOpenReq{TunnelID: protocol.NewTunnelID(), Kind: kind, BotID: tid}
	if args != nil {
		req.Args, _ = json.Marshal(args)
	}
	b, _ := json.Marshal(req)
	sendCmd(t, pc, cmdID, protocol.TypeTunnelOpen, string(b))
	if e := readEnv(t, pc); e.ID != cmdID || e.Error != "" {
		t.Fatalf("tunnel.open reply: %+v", e)
	}
	return nextTunnel(t, tuns).conn
}

func call(t *testing.T, pc *websocket.Conn, cmdID, typ string, payload any) protocol.Envelope {
	t.Helper()
	b, _ := json.Marshal(payload)
	sendCmd(t, pc, cmdID, typ, string(b))
	for {
		e := readEnv(t, pc)
		if e.Type == protocol.TypeReply && e.ID == cmdID {
			return e
		}
	}
}

func TestBackupTunnelsStoreRoundTrip(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	e := newDep(t, newRunning(), nil)
	s := newStore(t)
	startTunnelClient(t, srv.URL, func(c *Client) { c.ServeBackups(e.d, s) })
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	payload := bytes.Repeat([]byte("backup-data-"), 20000)
	put := openKind(t, pc, tuns, "1", protocol.TunnelStorePut, protocol.StoreArgs{BackupID: bid1})
	if _, err := tunnel.NewWriter(ctx, put).Write(payload); err != nil {
		t.Fatal(err)
	}
	tunnel.CloseOK(put)
	if r := call(t, pc, "2", protocol.TypeBackupConfirm, protocol.BackupConfirmReq{BotID: tid, BackupID: bid1, Size: int64(len(payload))}); r.Error != "" {
		t.Fatalf("confirm: %q", r.Error)
	}
	if r := call(t, pc, "3", protocol.TypeBackupConfirm, protocol.BackupConfirmReq{BotID: tid, BackupID: bid1, Size: 1}); r.Error == "" {
		t.Fatal("size mismatch confirmed")
	}

	get := openKind(t, pc, tuns, "4", protocol.TunnelStoreGet, protocol.StoreArgs{BackupID: bid1})
	got, err := io.ReadAll(tunnel.NewReader(ctx, get))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("store-get: %d bytes, %v", len(got), err)
	}

	// A put the panel aborts never becomes a backup, and confirm says why.
	bad := openKind(t, pc, tuns, "5", protocol.TunnelStorePut, protocol.StoreArgs{BackupID: bid2})
	tunnel.NewWriter(ctx, bad).Write([]byte("partial"))
	tunnel.CloseErr(bad, "a origem falhou")
	r := call(t, pc, "6", protocol.TypeBackupConfirm, protocol.BackupConfirmReq{BotID: tid, BackupID: bid2, Size: 7})
	if !strings.Contains(r.Error, "a origem falhou") {
		t.Fatalf("confirm of aborted put: %q", r.Error)
	}
	if files := storeFiles(t, s, tid); len(files) != 1 || files[0] != bid1+".zip" {
		t.Fatalf("files = %v", files)
	}

	// A missing backup: store-get fails with the pt-BR reason.
	miss := openKind(t, pc, tuns, "7", protocol.TunnelStoreGet, protocol.StoreArgs{BackupID: bid2})
	_, err = io.ReadAll(tunnel.NewReader(ctx, miss))
	if err == nil || err.Error() != "Backup não encontrado nesta máquina." {
		t.Fatalf("missing get: %v", err)
	}

	if r := call(t, pc, "8", protocol.TypeBackupDelete, protocol.BackupDeleteReq{BotID: tid, BackupIDs: []string{bid1}}); r.Error != "" {
		t.Fatalf("delete: %q", r.Error)
	}
	if files := storeFiles(t, s, tid); len(files) != 0 {
		t.Fatalf("files after delete = %v", files)
	}
	if r := call(t, pc, "9", protocol.TypeBackupDelete, protocol.BackupDeleteReq{BotID: "../x", All: true}); r.Error == "" {
		t.Fatal("invalid delete accepted")
	}
	if r := call(t, pc, "10", protocol.TypeBackupDelete, protocol.BackupDeleteReq{BotID: tid, All: true}); r.Error != "" {
		t.Fatalf("delete all: %q", r.Error)
	}
}

func TestBackupTunnelsArchiveAndRestore(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	writeApp(t, e, map[string]string{"data.json": "before"})
	startTunnelClient(t, srv.URL, func(c *Client) { c.ServeBackups(e.d, newStore(t)) })
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ar := openKind(t, pc, tuns, "1", protocol.TunnelArchive, nil)
	zipBytes, err := io.ReadAll(tunnel.NewReader(ctx, ar))
	if err != nil {
		t.Fatal(err)
	}
	if got := readZip(t, zipBytes); string(got["data.json"]) != "before" || got[".litehost/manifest.json"] == nil {
		t.Fatalf("archive entries: %v", names(got))
	}

	writeApp(t, e, map[string]string{"data.json": "after"})
	rs := openKind(t, pc, tuns, "2", protocol.TunnelRestore, protocol.RestoreArgs{})
	if _, err := tunnel.NewWriter(ctx, rs).Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	tunnel.CloseOK(rs)
	p := filepath.Join(e.lay.AppDir(tid), "data.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(p)
		if string(b) == "before" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restore did not happen: %q", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
		// the spooled zip is removed once the restore finished
		time.Sleep(200 * time.Millisecond)
		if ents, _ := os.ReadDir(filepath.Join(e.lay.DataRoot, "tmp")); len(ents) != 0 {
			t.Fatalf("tmp leftovers: %v", ents)
		}
	}

	// A truncated restore stream (the panel aborted) changes nothing.
	writeApp(t, e, map[string]string{"data.json": "kept"})
	rs = openKind(t, pc, tuns, "3", protocol.TunnelRestore, protocol.RestoreArgs{})
	tunnel.NewWriter(ctx, rs).Write(zipBytes[:len(zipBytes)/2])
	tunnel.CloseErr(rs, "a origem falhou")
	time.Sleep(300 * time.Millisecond)
	if b, _ := os.ReadFile(p); string(b) != "kept" {
		t.Fatalf("aborted restore changed the bot: %q", b)
	}
}

func TestServeBackupsRemovesLeftovers(t *testing.T) {
	e := newDep(t, newRunning(), nil)
	s := newStore(t)
	if _, err := s.Put(tid, bid1, strings.NewReader("kept")); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(s.Dir, tid, bid2+".zip.part")
	os.WriteFile(part, []byte("half"), 0o600)
	snap := filepath.Join(e.lay.DataRoot, "tmp", "snap-123", "db")
	os.MkdirAll(filepath.Dir(snap), 0o700)
	os.WriteFile(snap, []byte("old"), 0o600)
	(&Client{}).ServeBackups(e.d, s)
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part kept: %v", err)
	}
	if _, err := os.Stat(snap); !os.IsNotExist(err) {
		t.Fatalf("snapshot kept: %v", err)
	}
	if files := storeFiles(t, s, tid); len(files) != 1 || files[0] != bid1+".zip" {
		t.Fatalf("files = %v", files)
	}
}

// openKindID is openKind that also returns the tunnel's id.
func openKindID(t *testing.T, pc *websocket.Conn, tuns chan dialedTunnel, cmdID, kind string, args any) (*websocket.Conn, string) {
	t.Helper()
	req := protocol.TunnelOpenReq{TunnelID: protocol.NewTunnelID(), Kind: kind, BotID: tid}
	if args != nil {
		req.Args, _ = json.Marshal(args)
	}
	b, _ := json.Marshal(req)
	sendCmd(t, pc, cmdID, protocol.TypeTunnelOpen, string(b))
	for {
		e := readEnv(t, pc)
		if e.Type != protocol.TypeReply {
			continue
		}
		if e.ID != cmdID || e.Error != "" {
			t.Fatalf("tunnel.open reply: %+v", e)
		}
		break
	}
	return nextTunnel(t, tuns).conn, req.TunnelID
}

func TestRestoreConfirmReportsFailure(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	e := newDep(t, newRunning(), nil)
	create(t, e, true)
	writeApp(t, e, map[string]string{"data.json": "before"})
	startTunnelClient(t, srv.URL, func(c *Client) {
		c.ServeBackups(e.d, newStore(t))
		c.restores.arrive = 300 * time.Millisecond
	})
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := filepath.Join(e.lay.AppDir(tid), "data.json")

	ar := openKind(t, pc, tuns, "1", protocol.TunnelArchive, nil)
	zipBytes, err := io.ReadAll(tunnel.NewReader(ctx, ar))
	if err != nil {
		t.Fatal(err)
	}

	// A restore that fails (the zip is not a zip): the piped tunnel closed normally on the
	// panel's side, so only restore.confirm can tell; it carries the reason.
	writeApp(t, e, map[string]string{"data.json": "after"})
	rs, id := openKindID(t, pc, tuns, "2", protocol.TunnelRestore, protocol.RestoreArgs{})
	if _, err := tunnel.NewWriter(ctx, rs).Write([]byte("isto não é um zip")); err != nil {
		t.Fatal(err)
	}
	tunnel.CloseOK(rs)
	r := call(t, pc, "3", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: tid, TunnelID: id})
	if r.Error == "" {
		t.Fatal("failed restore confirmed")
	}
	if b, _ := os.ReadFile(p); string(b) != "after" {
		t.Fatalf("failed restore changed the bot: %q", b)
	}
	// Asking again gives the same answer (the result is kept).
	if r2 := call(t, pc, "4", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: tid, TunnelID: id}); r2.Error != r.Error {
		t.Fatalf("second confirm: %q vs %q", r2.Error, r.Error)
	}

	// A good restore: confirm answers {} once the files are in place.
	rs, id = openKindID(t, pc, tuns, "5", protocol.TunnelRestore, protocol.RestoreArgs{})
	if _, err := tunnel.NewWriter(ctx, rs).Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	tunnel.CloseOK(rs)
	if r := call(t, pc, "6", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: tid, TunnelID: id}); r.Error != "" {
		t.Fatalf("confirm: %q", r.Error)
	}
	if b, _ := os.ReadFile(p); string(b) != "before" {
		t.Fatalf("confirmed before the swap: %q", b)
	}

	// A confirm for a restore that never arrived, or for another bot, fails.
	r = call(t, pc, "7", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: tid, TunnelID: protocol.NewTunnelID()})
	if r.Error != "A restauração não chegou a esta máquina." {
		t.Fatalf("never arrived: %q", r.Error)
	}
	r = call(t, pc, "8", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: "zzzz9999", TunnelID: id})
	if r.Error != "A restauração não chegou a esta máquina." {
		t.Fatalf("other bot: %q", r.Error)
	}
	r = call(t, pc, "9", protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: "../x", TunnelID: id})
	if r.Error != "requisição inválida" {
		t.Fatalf("invalid bot id: %q", r.Error)
	}
}
