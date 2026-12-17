package backups

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// ---- fixture: a real store and hub, fake agents over real WebSockets ----

type env struct {
	t   *testing.T
	st  *store.Store
	h   *hub.Hub
	srv *httptest.Server
	svc *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := hub.New(st, "http://127.0.0.1")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/agent/ws", h.ServeAgent)
	mux.HandleFunc("GET /api/agent/tunnel/{id}", h.ServeTunnel)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{t: t, st: st, h: h, srv: srv, svc: &Service{St: st, Hub: h, Jobs: jobs.New(), startRetry: 10 * time.Millisecond}}
}

type machine struct {
	node  store.Node
	token string
}

func (e *env) machine(name, account string) machine {
	e.t.Helper()
	tok, hash := auth.NewToken()
	n, err := e.st.CreateNode(name, hash, false)
	if err != nil {
		e.t.Fatal(err)
	}
	n, err = e.st.UpdateNodeMeta(n.ID, store.NodeMeta{Name: name, Icon: "bi-hdd-rack", Color: "#a3a3a3", Account: account})
	if err != nil {
		e.t.Fatal(err)
	}
	return machine{node: n, token: tok}
}

func (e *env) bot(id, nodeID string) store.Bot {
	e.t.Helper()
	b := store.Bot{ID: id, Name: "bot " + id, NodeID: nodeID, Language: protocol.LangNode, Entry: "index.js",
		MemoryMB: 128, Enabled: true, Status: protocol.StatusRunning}
	if err := e.st.CreateBot(b); err != nil {
		e.t.Fatal(err)
	}
	return b
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fakeAgent answers like a real agent: archive tunnels run archive, store-put keeps the bytes
// per backup id, store-get serves them, backup.confirm/backup.delete behave like the store's.
type fakeAgent struct {
	t       *testing.T
	m       machine
	panel   string
	a       *hubtest.Agent
	archive func(c *websocket.Conn)

	mu       sync.Mutex
	stored   map[string][]byte
	putErr   map[string]error
	putDone  map[string]chan struct{}
	confirms []protocol.BackupConfirmReq
	deletes  []protocol.BackupDeleteReq
	opens    []string

	// restore side (restore.go / move.go)
	restoreErr  error             // outcome restore.confirm reports
	restored    map[string][]byte // tunnel id → zip bytes received
	restoreArgs map[string]protocol.RestoreArgs
	restoreDone map[string]chan struct{}
	rconfirms   []protocol.RestoreConfirmReq
	cmds        []string         // "bot.stop:<id>", "bot.start:<id>", "bot.delete:<id>" in arrival order
	cmdErr      map[string]error // command type → error to answer with
	onCmd       func(typ string) // called (under mu) after a command's answer is chosen
	onConfirm   func()           // called (under mu) when restore.confirm arrives
}

func (e *env) agent(m machine, diskFreeGB float64, bots ...protocol.BotState) *fakeAgent {
	e.t.Helper()
	f := &fakeAgent{t: e.t, m: m, panel: e.srv.URL, stored: map[string][]byte{}, putErr: map[string]error{},
		putDone: map[string]chan struct{}{}, restored: map[string][]byte{}, restoreArgs: map[string]protocol.RestoreArgs{},
		restoreDone: map[string]chan struct{}{}, cmdErr: map[string]error{}}
	a, _, err := hubtest.Dial(e.srv.URL+"/api/agent/ws", m.token)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(a.Close)
	f.a = a
	a.Handle(f.handle)
	if err := a.Hello(protocol.Hello{TotalMB: 1004, Bots: bots, Caps: protocol.AgentCaps()}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "agent online", func() bool { return e.h.Online(m.node.ID) })
	if diskFreeGB > 0 {
		if err := a.Send(protocol.TypeMetrics, protocol.Metrics{Node: protocol.NodeMetrics{DiskTotalGB: 100, DiskUsedGB: 100 - diskFreeGB}}); err != nil {
			e.t.Fatal(err)
		}
		waitFor(e.t, "metrics", func() bool { _, ok := e.h.LatestMetrics(m.node.ID); return ok })
	}
	return f
}

func (f *fakeAgent) done(id string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.putDone[id]
	if !ok {
		ch = make(chan struct{})
		f.putDone[id] = ch
	}
	return ch
}

func (f *fakeAgent) rdone(tunnelID string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.restoreDone[tunnelID]
	if !ok {
		ch = make(chan struct{})
		f.restoreDone[tunnelID] = ch
	}
	return ch
}

func (f *fakeAgent) handle(env protocol.Envelope) (any, error) {
	switch env.Type {
	case protocol.TypeStop, protocol.TypeStart, protocol.TypeDelete, protocol.TypeRestart:
		var ref protocol.BotRef
		_ = env.Decode(&ref)
		f.mu.Lock()
		f.cmds = append(f.cmds, env.Type+":"+ref.BotID)
		err := f.cmdErr[env.Type]
		if f.onCmd != nil {
			f.onCmd(env.Type)
		}
		f.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case protocol.TypeRestoreConfirm:
		var req protocol.RestoreConfirmReq
		_ = env.Decode(&req)
		f.mu.Lock()
		f.rconfirms = append(f.rconfirms, req)
		if f.onConfirm != nil {
			f.onConfirm()
		}
		f.mu.Unlock()
		select {
		case <-f.rdone(req.TunnelID):
		case <-time.After(10 * time.Second):
			return nil, errors.New("A restauração não chegou a esta máquina.")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.restoreErr != nil {
			return nil, f.restoreErr
		}
		return struct{}{}, nil
	case protocol.TypeTunnelOpen:
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.opens = append(f.opens, req.Kind)
		f.mu.Unlock()
		var args protocol.StoreArgs
		if len(req.Args) > 0 {
			_ = json.Unmarshal(req.Args, &args)
		}
		go f.serveTunnel(req, args)
		return struct{}{}, nil
	case protocol.TypeBackupConfirm:
		var req protocol.BackupConfirmReq
		_ = env.Decode(&req)
		f.mu.Lock()
		f.confirms = append(f.confirms, req)
		f.mu.Unlock()
		select {
		case <-f.done(req.BackupID):
		case <-time.After(10 * time.Second):
			return nil, errors.New("A cópia do backup não chegou à máquina de destino.")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if err := f.putErr[req.BackupID]; err != nil {
			return nil, err
		}
		if got := int64(len(f.stored[req.BackupID])); got != req.Size {
			return nil, fmt.Errorf("O backup gravado tem tamanho diferente do enviado (%d de %d bytes).", got, req.Size)
		}
		return struct{}{}, nil
	case protocol.TypeBackupDelete:
		var req protocol.BackupDeleteReq
		_ = env.Decode(&req)
		f.mu.Lock()
		f.deletes = append(f.deletes, req)
		for _, id := range req.BackupIDs {
			delete(f.stored, id)
		}
		if req.All {
			clear(f.stored)
		}
		f.mu.Unlock()
		return struct{}{}, nil
	}
	return struct{}{}, nil
}

func (f *fakeAgent) serveTunnel(req protocol.TunnelOpenReq, args protocol.StoreArgs) {
	c, _, err := hubtest.DialTunnel(f.panel, req.TunnelID, f.m.token)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	switch req.Kind {
	case protocol.TunnelArchive:
		if f.archive != nil {
			f.archive(c)
		}
	case protocol.TunnelStorePut:
		data, err := io.ReadAll(tunnel.NewReader(ctx, c))
		f.mu.Lock()
		if err != nil {
			f.putErr[args.BackupID] = err
		} else {
			f.stored[args.BackupID] = data
		}
		f.mu.Unlock()
		close(f.done(args.BackupID))
	case protocol.TunnelRestore:
		var ra protocol.RestoreArgs
		if len(req.Args) > 0 {
			_ = json.Unmarshal(req.Args, &ra)
		}
		data, err := io.ReadAll(tunnel.NewReader(ctx, c))
		f.mu.Lock()
		if err == nil {
			f.restored[req.TunnelID] = data
			f.restoreArgs[req.TunnelID] = ra
		}
		f.mu.Unlock()
		close(f.rdone(req.TunnelID))
	case protocol.TunnelStoreGet:
		f.mu.Lock()
		data, ok := f.stored[args.BackupID]
		f.mu.Unlock()
		if !ok {
			_ = tunnel.CloseErr(c, "Backup não encontrado nesta máquina.")
			return
		}
		_, _ = tunnel.NewWriter(ctx, c).Write(data)
		_ = tunnel.CloseOK(c)
	}
}

func (f *fakeAgent) snapshot() (confirms []protocol.BackupConfirmReq, deletes []protocol.BackupDeleteReq, stored map[string][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stored = map[string][]byte{}
	for k, v := range f.stored {
		stored[k] = v
	}
	return append([]protocol.BackupConfirmReq(nil), f.confirms...), append([]protocol.BackupDeleteReq(nil), f.deletes...), stored
}

// sendArchive makes an archive handler that streams data and ends normally.
func sendArchive(data []byte) func(c *websocket.Conn) {
	return func(c *websocket.Conn) {
		_, _ = tunnel.NewWriter(context.Background(), c).Write(data)
		_ = tunnel.CloseOK(c)
	}
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// ---- PickTarget ----

// pickEnv returns a service whose online/free state comes from the maps (free in MB; absent = no metrics).
func pickSvc(online map[string]bool, freeMB map[string]int64) *Service {
	return &Service{
		online: func(id string) bool { return online[id] },
		free: func(id string) (int64, bool) {
			v, ok := freeMB[id]
			return v << 20, ok
		},
	}
}

func nodes(spec ...string) []store.Node { // "id:account"
	var out []store.Node
	for _, s := range spec {
		id, acc, _ := strings.Cut(s, ":")
		out = append(out, store.Node{ID: id, Account: acc})
	}
	return out
}

func TestPickTargetPrefersOtherAccount(t *testing.T) {
	ns := nodes("bot0000a:c1", "same000b:C1", "othr000c:c2", "othr000d:c3", "nacc000e:")
	on := map[string]bool{"bot0000a": true, "same000b": true, "othr000c": true, "othr000d": true, "nacc000e": true}
	free := map[string]int64{"bot0000a": 9000, "same000b": 9000, "othr000c": 1000, "othr000d": 3000, "nacc000e": 2000}
	s := pickSvc(on, free)
	id, same, err := s.PickTarget(ns[0], ns, "", 0)
	if err != nil || id != "othr000d" || same { // most free disk outside account c1 (account match ignores case)
		t.Fatalf("%q %v %v", id, same, err)
	}
	// The previous holder is kept while it still qualifies.
	if id, same, err := s.PickTarget(ns[0], ns, "othr000c", 100<<20); err != nil || id != "othr000c" || same {
		t.Fatalf("last holder: %q %v %v", id, same, err)
	}
	// ...but not when it is in the bot's account now.
	if id, _, _ := s.PickTarget(ns[0], ns, "same000b", 0); id != "othr000d" {
		t.Fatalf("same-account last holder kept: %q", id)
	}
	// A bot machine without an account: every other machine is "another account".
	noAcc := store.Node{ID: "bot0000a"}
	if id, same, _ := s.PickTarget(noAcc, ns, "", 0); id != "same000b" || same {
		t.Fatalf("no account: %q %v", id, same)
	}
	// Machines without metrics come after the ones known to fit.
	delete(free, "othr000d")
	delete(free, "othr000c")
	if id, _, _ := s.PickTarget(ns[0], ns, "", 0); id != "nacc000e" {
		t.Fatalf("unknown disk ranked first: %q", id)
	}
	delete(free, "nacc000e")
	if id, _, _ := s.PickTarget(ns[0], ns, "", 0); id != "othr000c" { // all unknown: list order
		t.Fatalf("all unknown: %q", id)
	}
}

func TestPickTargetFallsBackSameAccount(t *testing.T) {
	ns := nodes("bot0000a:c1", "same000b:c1", "same000c:c1", "othr000d:c2")
	on := map[string]bool{"bot0000a": true, "same000b": true, "same000c": true, "othr000d": false}
	s := pickSvc(on, map[string]int64{"same000b": 500, "same000c": 800, "othr000d": 9000})
	id, same, err := s.PickTarget(ns[0], ns, "", 0)
	if err != nil || id != "same000c" || !same {
		t.Fatalf("%q %v %v", id, same, err)
	}
}

func TestPickTargetNoneOnline(t *testing.T) {
	ns := nodes("bot0000a:c1", "othr000b:c2", "othr000c:c3")
	s := pickSvc(map[string]bool{"bot0000a": true}, map[string]int64{"bot0000a": 9000, "othr000b": 9000})
	_, _, err := s.PickTarget(ns[0], ns, "", 0)
	if !errors.Is(err, ErrNoTarget) || err.Error() != "Nenhuma outra máquina online para guardar o backup." {
		t.Fatalf("%v", err)
	}
	// The bot's own machine never holds its backups.
	if _, _, err := s.PickTarget(ns[0], ns[:1], "bot0000a", 0); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("own machine: %v", err)
	}
}

func TestPickTargetSkipsLowDisk(t *testing.T) {
	ns := nodes("bot0000a:c1", "small00b:c2", "big0000c:c1")
	on := map[string]bool{"bot0000a": true, "small00b": true, "big0000c": true}
	s := pickSvc(on, map[string]int64{"small00b": 150, "big0000c": 5000})
	// 150 MB < the 200 MB minimum: the other account is skipped, the same account is used.
	if id, same, err := s.PickTarget(ns[0], ns, "", 0); err != nil || id != "big0000c" || !same {
		t.Fatalf("%q %v %v", id, same, err)
	}
	// Twice the last backup's size when that is more than 200 MB, even for the last holder.
	s = pickSvc(on, map[string]int64{"small00b": 900, "big0000c": 5000})
	if id, _, _ := s.PickTarget(ns[0], ns, "small00b", 400<<20); id != "small00b" {
		t.Fatalf("fits: %q", id)
	}
	if id, same, _ := s.PickTarget(ns[0], ns, "small00b", 500<<20); id != "big0000c" || !same {
		t.Fatalf("too small for 2×last: %q", id)
	}
	s = pickSvc(on, map[string]int64{"small00b": 10, "big0000c": 10})
	if _, _, err := s.PickTarget(ns[0], ns, "", 0); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("all full: %v", err)
	}
}

// ---- Run ----

func TestRunBackupPipesAndRecords(t *testing.T) {
	e := newEnv(t)
	src := e.machine("origem", "conta1")
	hold := e.machine("guarda", "conta2")
	same := e.machine("vizinha", "conta1")
	b := e.bot("abcd1234", src.node.ID)
	if _, err := e.st.AddVersion(store.Version{ID: "00000000000000aa", BotID: b.ID, Size: 1, FileCount: 1}); err != nil {
		t.Fatal(err)
	}
	data := randBytes(t, 3<<20)
	fs := e.agent(src, 50)
	fs.archive = sendArchive(data)
	fh := e.agent(hold, 20)
	fv := e.agent(same, 90) // more disk, but in the bot's account

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rec, err := e.svc.Run(ctx, b.ID, store.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != store.BackupOK || rec.Size != int64(len(data)) || rec.NodeID != hold.node.ID || rec.SameAccount ||
		rec.VersionID != "00000000000000aa" || rec.Kind != store.BackupManual || !protocol.ValidBackupID(rec.ID) {
		t.Fatalf("%+v", rec)
	}
	got, err := e.st.GetBackup(rec.ID)
	if err != nil || got.Status != store.BackupOK || got.Size != int64(len(data)) || got.Error != "" {
		t.Fatalf("%v %+v", err, got)
	}
	confirms, _, stored := fh.snapshot()
	if !bytes.Equal(stored[rec.ID], data) {
		t.Fatalf("holder got %d bytes", len(stored[rec.ID]))
	}
	if len(confirms) != 1 || confirms[0] != (protocol.BackupConfirmReq{BotID: b.ID, BackupID: rec.ID, Size: int64(len(data))}) {
		t.Fatalf("confirms %+v", confirms)
	}
	if c, _, _ := fv.snapshot(); len(c) != 0 {
		t.Fatal("same-account machine was used")
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("job lock leaked")
	}
	// Download streams it back from the holder.
	var buf bytes.Buffer
	if err := e.svc.Download(ctx, b.ID, rec.ID, &buf); err != nil || !bytes.Equal(buf.Bytes(), data) {
		t.Fatalf("download: %v (%d bytes)", err, buf.Len())
	}
	if err := e.svc.Download(ctx, "efgh5678", rec.ID, &buf); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other bot: %v", err)
	}
	// The next backup goes to the same holder.
	rec2, err := e.svc.Run(ctx, b.ID, store.BackupAuto)
	if err != nil || rec2.NodeID != hold.node.ID {
		t.Fatalf("%v %+v", err, rec2)
	}
}

func TestRunBackupConfirmFailureIsFailed(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("dados"))
	fh := e.agent(hold, 50)
	fh.a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type == protocol.TypeBackupConfirm {
			return nil, errors.New("Sem espaço em disco na máquina que guarda os backups.")
		}
		return fh.handle(env)
	})
	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupManual)
	if err == nil || err.Error() != "Sem espaço em disco na máquina que guarda os backups." {
		t.Fatalf("%v", err)
	}
	got, _ := e.st.GetBackup(rec.ID)
	if got.Status != store.BackupFailed || got.Error != err.Error() {
		t.Fatalf("%+v", got)
	}
	_, deletes, _ := fh.snapshot()
	if len(deletes) != 1 || len(deletes[0].BackupIDs) != 1 || deletes[0].BackupIDs[0] != rec.ID {
		t.Fatalf("leftover not removed: %+v", deletes)
	}
}

func TestRunBackupSourceDropMidway(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = func(c *websocket.Conn) {
		_, _ = tunnel.NewWriter(context.Background(), c).Write(randBytes(t, 200<<10))
		_ = tunnel.CloseErr(c, "Falha ao copiar o banco data.db.")
	}
	fh := e.agent(hold, 50)
	// An older, good backup on the holder must survive the failed attempt.
	old := store.Backup{ID: "00000000000000a1", BotID: b.ID, NodeID: hold.node.ID, Kind: store.BackupAuto, CreatedAt: time.Now().Add(-time.Hour)}
	if err := e.st.CreateBackup(old); err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishBackup(old.ID, 10, ""); err != nil {
		t.Fatal(err)
	}

	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupManual)
	if err == nil || err.Error() != "Falha ao copiar o banco data.db." {
		t.Fatalf("%v", err)
	}
	got, _ := e.st.GetBackup(rec.ID)
	if got.Status != store.BackupFailed || got.Error != "Falha ao copiar o banco data.db." || got.Size != 0 {
		t.Fatalf("%+v", got)
	}
	select {
	case <-fh.done(rec.ID):
	case <-time.After(5 * time.Second):
		t.Fatal("holder's put never ended")
	}
	fh.mu.Lock()
	putErr := fh.putErr[rec.ID]
	fh.mu.Unlock()
	var re *tunnel.RemoteError
	if !errors.As(putErr, &re) || re.Reason != "Falha ao copiar o banco data.db." {
		t.Fatalf("holder saw %v", putErr)
	}
	confirms, _, _ := fh.snapshot()
	if len(confirms) != 0 {
		t.Fatal("confirm sent for a broken stream")
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("job lock leaked")
	}
	if o, _ := e.st.GetBackup(old.ID); o.Status != store.BackupOK {
		t.Fatalf("older backup touched: %+v", o)
	}
}

func TestRunBackupStalls(t *testing.T) {
	e := newEnv(t)
	e.svc.stall = 300 * time.Millisecond
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	fs.archive = func(c *websocket.Conn) {
		_, _ = tunnel.NewWriter(context.Background(), c).Write([]byte("começo"))
		<-release // then nothing more
	}
	fh := e.agent(hold, 50)
	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupAuto)
	if err == nil || err.Error() != "A transferência parou de responder." {
		t.Fatalf("%v", err)
	}
	if got, _ := e.st.GetBackup(rec.ID); got.Status != store.BackupFailed || got.Error != err.Error() {
		t.Fatalf("%+v", got)
	}
	if c, _, _ := fh.snapshot(); len(c) != 0 {
		t.Fatal("confirmed a stalled transfer")
	}
}

// A source busy snapshotting a big database sends keepalives, not bytes, for longer than the
// stall limit: the backup carries on.
func TestRunBackupKeepalivesAreNotAStall(t *testing.T) {
	e := newEnv(t)
	e.svc.stall = 300 * time.Millisecond
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = func(c *websocket.Conn) {
		ctx := context.Background()
		_, _ = tunnel.NewWriter(ctx, c).Write([]byte("começo"))
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			_ = tunnel.Keepalive(ctx, c)
		}
		_, _ = tunnel.NewWriter(ctx, c).Write([]byte(" e fim"))
		_ = tunnel.CloseOK(c)
	}
	fh := e.agent(hold, 50)
	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupAuto)
	if err != nil || rec.Status != store.BackupOK {
		t.Fatalf("%v %+v", err, rec)
	}
	if _, _, stored := fh.snapshot(); string(stored[rec.ID]) != "começo e fim" {
		t.Fatalf("stored %q", stored)
	}
}

func TestRunBackupBotOfflineOrNoTarget(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupAuto)
	if !errors.Is(err, ErrBotOffline) || rec.Status != store.BackupFailed {
		t.Fatalf("%v %+v", err, rec)
	}
	if _, err := e.svc.Start(b.ID, store.BackupManual); !errors.Is(err, ErrBotOffline) {
		t.Fatalf("start: %v", err)
	}
	e.agent(src, 50)
	rec, err = e.svc.Run(context.Background(), b.ID, store.BackupAuto)
	if !errors.Is(err, ErrNoTarget) || rec.Status != store.BackupFailed || rec.Error != ErrNoTarget.Error() {
		t.Fatalf("%v %+v", err, rec)
	}
	list, _ := e.st.ListBackups(b.ID)
	if len(list) != 2 || e.svc.Jobs.Busy(b.ID) {
		t.Fatalf("%+v", list)
	}
	_ = hold
	// Busy bot.
	unlock, _ := e.svc.Jobs.TryLock(b.ID, "deploy")
	defer unlock()
	if _, err := e.svc.Run(context.Background(), b.ID, store.BackupAuto); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	if _, err := e.svc.Start(b.ID, store.BackupManual); !errors.Is(err, ErrBusy) {
		t.Fatalf("start busy: %v", err)
	}
}

// ---- retention, delete ----

func (e *env) okBackup(id, botID, nodeID, kind string, age time.Duration) {
	e.t.Helper()
	if err := e.st.CreateBackup(store.Backup{ID: id, BotID: botID, NodeID: nodeID, Kind: kind, CreatedAt: time.Now().Add(-age)}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.FinishBackup(id, 100, ""); err != nil {
		e.t.Fatal(err)
	}
}

func TestPruneKeepsSevenAuto(t *testing.T) {
	e := newEnv(t)
	src, on, off := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("desligada", "c3")
	b := e.bot("abcd1234", src.node.ID)
	fon := e.agent(on, 50)
	for i := 0; i < 9; i++ { // a0 newest … a8 oldest
		e.okBackup(fmt.Sprintf("00000000000000a%d", i), b.ID, on.node.ID, store.BackupAuto, time.Duration(i)*time.Hour)
	}
	for i := 0; i < 6; i++ {
		e.okBackup(fmt.Sprintf("00000000000000b%d", i), b.ID, off.node.ID, store.BackupManual, time.Duration(i)*time.Hour)
	}
	for i := 0; i < 2; i++ {
		e.okBackup(fmt.Sprintf("00000000000000c%d", i), b.ID, on.node.ID, store.BackupSafety, time.Duration(i)*time.Hour)
	}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("00000000000000d%d", i)
		if err := e.st.CreateBackup(store.Backup{ID: id, BotID: b.ID, NodeID: on.node.ID, Kind: store.BackupAuto,
			Status: store.BackupFailed, Error: "x", CreatedAt: time.Now().Add(-time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.Prune(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := e.st.ListBackups(b.ID)
	n := map[string]int{}
	for _, bk := range list {
		n[bk.Kind+"/"+bk.Status]++
	}
	if n["auto/ok"] != 7 || n["manual/ok"] != 5 || n["manual/deleting"] != 1 || n["seguranca/ok"] != 1 || n["auto/failed"] != 3 {
		t.Fatalf("%v", n)
	}
	if g, _ := e.st.GetBackup("00000000000000b5"); g.Status != store.BackupDeleting { // oldest manual, holder offline
		t.Fatalf("%+v", g)
	}
	for _, id := range []string{"00000000000000a7", "00000000000000a8", "00000000000000c1"} {
		if _, err := e.st.GetBackup(id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s kept", id)
		}
	}
	_, deletes, _ := fon.snapshot()
	var ids []string
	for _, d := range deletes {
		if d.BotID != b.ID || d.All {
			t.Fatalf("%+v", d)
		}
		ids = append(ids, d.BackupIDs...)
	}
	sort.Strings(ids)
	// The two oldest failed attempts go through the holder too (a put may have left a file).
	if strings.Join(ids, ",") != "00000000000000a7,00000000000000a8,00000000000000c1,00000000000000d3,00000000000000d4" {
		t.Fatalf("deleted on holder: %v", ids)
	}
}

func TestDeleteOnOfflineHolderMarksDeleting(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.okBackup("00000000000000a1", b.ID, hold.node.ID, store.BackupAuto, time.Hour)
	e.okBackup("00000000000000a2", b.ID, hold.node.ID, store.BackupAuto, 2*time.Hour)
	ctx := context.Background()
	if _, err := e.svc.Delete(ctx, "efgh5678", "00000000000000a1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other bot: %v", err)
	}
	if _, err := e.svc.Delete(ctx, b.ID, "../../x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad id: %v", err)
	}
	pending, err := e.svc.Delete(ctx, b.ID, "00000000000000a1")
	if err != nil || !pending {
		t.Fatalf("%v %v", pending, err)
	}
	if g, _ := e.st.GetBackup("00000000000000a1"); g.Status != store.BackupDeleting {
		t.Fatalf("%+v", g)
	}
	// A backup being deleted is no longer offered.
	if err := e.svc.Download(ctx, b.ID, "00000000000000a1", io.Discard); !errors.Is(err, ErrNotFound) {
		t.Fatalf("download deleting: %v", err)
	}
	if err := e.svc.Download(ctx, b.ID, "00000000000000a2", io.Discard); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("download offline: %v", err)
	}
	// When the holder connects, the pending removal is sent and the record forgotten.
	fh := e.agent(hold, 50)
	waitFor(t, "record removed", func() bool {
		_, err := e.st.GetBackup("00000000000000a1")
		return errors.Is(err, store.ErrNotFound)
	})
	_, deletes, _ := fh.snapshot()
	if len(deletes) != 1 || deletes[0].BotID != b.ID || deletes[0].All || len(deletes[0].BackupIDs) != 1 || deletes[0].BackupIDs[0] != "00000000000000a1" {
		t.Fatalf("%+v", deletes)
	}
	if g, _ := e.st.GetBackup("00000000000000a2"); g.Status != store.BackupOK {
		t.Fatalf("other backup: %+v", g)
	}
	// Online now: deleted right away.
	if pending, err := e.svc.Delete(ctx, b.ID, "00000000000000a2"); err != nil || pending {
		t.Fatalf("%v %v", pending, err)
	}
	if _, err := e.st.GetBackup("00000000000000a2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("record kept")
	}
}

func TestDeleteAllForBotAndOrphansOnConnect(t *testing.T) {
	e := newEnv(t)
	src, on, off := e.machine("origem", "c1"), e.machine("guarda", "c2"), e.machine("desligada", "c3")
	b := e.bot("abcd1234", src.node.ID)
	fon := e.agent(on, 50)
	e.okBackup("00000000000000a1", b.ID, on.node.ID, store.BackupAuto, time.Hour)
	e.okBackup("00000000000000a2", b.ID, off.node.ID, store.BackupAuto, 2*time.Hour)
	if err := e.svc.DeleteAllForBot(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	_, deletes, _ := fon.snapshot()
	if len(deletes) != 1 || !deletes[0].All || deletes[0].BotID != b.ID {
		t.Fatalf("%+v", deletes)
	}
	if _, err := e.st.GetBackup("00000000000000a1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("online record kept")
	}
	if g, _ := e.st.GetBackup("00000000000000a2"); g.Status != store.BackupDeleting {
		t.Fatalf("%+v", g)
	}
	// The bot is gone by the time the holder connects: everything of it is removed there.
	if err := e.st.DeleteBot(b.ID); err != nil {
		t.Fatal(err)
	}
	foff := e.agent(off, 50)
	waitFor(t, "record removed", func() bool {
		_, err := e.st.GetBackup("00000000000000a2")
		return errors.Is(err, store.ErrNotFound)
	})
	_, deletes, _ = foff.snapshot()
	if len(deletes) != 1 || !deletes[0].All || deletes[0].BotID != b.ID {
		t.Fatalf("%+v", deletes)
	}
}

// ---- scheduler ----

func TestNextRun(t *testing.T) {
	loc := time.FixedZone("BRT", -3*3600)
	cases := []struct{ now, want string }{
		{"2026-12-17 03:59", "2026-12-17 04:00"},
		{"2026-12-17 04:00", "2026-12-18 04:00"},
		{"2026-12-17 23:30", "2026-12-18 04:00"},
		{"2026-12-31 05:00", "2027-01-01 04:00"},
	}
	for _, c := range cases {
		now, _ := time.ParseInLocation("2006-01-02 15:04", c.now, loc)
		if got := NextRun(now, 4).Format("2006-01-02 15:04"); got != c.want {
			t.Errorf("%s → %s, want %s", c.now, got, c.want)
		}
	}
}

func TestSchedulerCatchUpAfter26h(t *testing.T) {
	e := newEnv(t)
	n := e.machine("origem", "c1")
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	e.svc.Now = func() time.Time { return now }
	stale, fresh, failedOnly := e.bot("staleaaa", n.node.ID), e.bot("freshbbb", n.node.ID), e.bot("failddd1", n.node.ID)
	e.bot("neverccc", n.node.ID)
	mk := func(id, botID, kind, status string, at time.Time) {
		if err := e.st.CreateBackup(store.Backup{ID: id, BotID: botID, NodeID: n.node.ID, Kind: kind, Status: status, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	mk("00000000000000a1", stale.ID, store.BackupAuto, store.BackupOK, now.Add(-27*time.Hour))
	mk("00000000000000a2", stale.ID, store.BackupManual, store.BackupOK, now.Add(-time.Hour)) // manual doesn't count
	mk("00000000000000b1", fresh.ID, store.BackupAuto, store.BackupOK, now.Add(-25*time.Hour))
	mk("00000000000000d1", failedOnly.ID, store.BackupAuto, store.BackupFailed, now.Add(-time.Hour))

	var mu sync.Mutex
	var ran []string
	after, afterCatchUp := 0, 0
	waits := make(chan time.Duration, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sc := &Scheduler{Svc: e.svc, Hour: 4,
		AfterBots:    func(context.Context) { mu.Lock(); after++; mu.Unlock() },
		AfterCatchUp: func(context.Context) { mu.Lock(); afterCatchUp++; mu.Unlock() },
		run: func(_ context.Context, botID, kind string) (store.Backup, error) {
			mu.Lock()
			defer mu.Unlock()
			if kind != store.BackupAuto {
				t.Errorf("kind %q", kind)
			}
			ran = append(ran, botID)
			return store.Backup{}, nil
		},
		wait: func(_ context.Context, d time.Duration) bool {
			waits <- d
			if len(waits) == 1 { // the start delay: nothing ran yet
				mu.Lock()
				defer mu.Unlock()
				if len(ran) != 0 {
					t.Errorf("ran before the start delay: %v", ran)
				}
				return true
			}
			cancel() // stop at the wait for the next 04:00
			return false
		},
	}
	done := make(chan struct{})
	go func() { sc.Loop(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Loop did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	sort.Strings(ran)
	// The catch-up round runs AfterCatchUp (the panel backup decides if it is due), not the
	// daily AfterBots.
	if strings.Join(ran, ",") != "failddd1,neverccc,staleaaa" || after != 0 || afterCatchUp != 1 {
		t.Fatalf("ran %v, after %d, afterCatchUp %d", ran, after, afterCatchUp)
	}
	if d1, d2 := <-waits, <-waits; d1 != startDelay || d2 != 18*time.Hour { // 10:00 → next day 04:00
		t.Fatalf("waited %v then %v", d1, d2)
	}
}

// With no bot due, the catch-up still hands over to AfterCatchUp; a daily round always ends
// with AfterBots.
func TestSchedulerHooks(t *testing.T) {
	e := newEnv(t)
	calls := []string{}
	sc := &Scheduler{Svc: e.svc, Hour: 4,
		AfterBots:    func(context.Context) { calls = append(calls, "bots") },
		AfterCatchUp: func(context.Context) { calls = append(calls, "catchup") },
		run:          func(context.Context, string, string) (store.Backup, error) { return store.Backup{}, nil },
	}
	sc.CatchUp(context.Background())
	sc.Round(context.Background(), nil)
	if strings.Join(calls, ",") != "catchup,bots" {
		t.Fatalf("calls %v", calls)
	}
	// A hook that panics does not take the scheduler down.
	sc.AfterBots = func(context.Context) { panic("defeito") }
	sc.AfterCatchUp = sc.AfterBots
	sc.CatchUp(context.Background())
	sc.Round(context.Background(), nil)
}

func TestSchedulerRoundRetriesBusyOnce(t *testing.T) {
	e := newEnv(t)
	n := e.machine("origem", "c1")
	e.bot("aaaa1111", n.node.ID)
	e.bot("bbbb2222", n.node.ID)
	e.bot("cccc3333", n.node.ID)
	calls := map[string]int{}
	var order []string
	sc := &Scheduler{Svc: e.svc, Hour: 4, run: func(_ context.Context, botID, _ string) (store.Backup, error) {
		calls[botID]++
		order = append(order, botID)
		if botID == "aaaa1111" {
			return store.Backup{}, ErrBusy
		}
		return store.Backup{}, nil
	}}
	sc.Round(context.Background(), nil)
	if strings.Join(order, ",") != "aaaa1111,bbbb2222,cccc3333,aaaa1111" || calls["aaaa1111"] != 2 {
		t.Fatalf("%v", order)
	}
}

// ---- fix round 1 ----

type events struct {
	mu  sync.Mutex
	evs []hub.Event
}

func (e *env) captureEvents() *events {
	ev := &events{}
	e.svc.emit = func(x hub.Event) { ev.mu.Lock(); ev.evs = append(ev.evs, x); ev.mu.Unlock() }
	return ev
}

func (ev *events) last() hub.Event {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if len(ev.evs) == 0 {
		return hub.Event{}
	}
	return ev.evs[len(ev.evs)-1]
}

func TestRestoreProtectsSafetyBackup(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("estado atual"))
	fh := e.agent(hold, 50)
	const old = "00000000000000e1"
	e.okBackup(old, b.ID, hold.node.ID, store.BackupSafety, time.Hour)
	ctx := context.Background()

	// A restore of the existing safety backup: it is protected while the new safety backup is taken.
	release := e.svc.Protect(old)
	rec, err := e.svc.RunLocked(ctx, b.ID, store.BackupSafety, old)
	if err != nil || rec.Status != store.BackupOK {
		t.Fatalf("%v %+v", err, rec)
	}
	list, _ := e.st.ListBackups(b.ID)
	if len(list) != 2 || list[1].ID != old || list[1].Status != store.BackupOK {
		t.Fatalf("protected backup pruned: %+v", list)
	}
	if _, deletes, _ := fh.snapshot(); len(deletes) != 0 {
		t.Fatalf("delete sent for a protected backup: %+v", deletes)
	}
	if _, err := e.svc.Delete(ctx, b.ID, old); !errors.Is(err, ErrInUse) {
		t.Fatalf("delete while in use: %v", err)
	}
	if err := e.svc.Prune(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.st.ListBackups(b.ID); len(list) != 2 {
		t.Fatalf("pruned while still protected: %+v", list)
	}

	// Protection ends: the next prune trims back to one safety backup.
	release()
	if err := e.svc.Prune(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = e.st.ListBackups(b.ID)
	if len(list) != 1 || list[0].ID != rec.ID {
		t.Fatalf("%+v", list)
	}
	_, deletes, _ := fh.snapshot()
	if len(deletes) != 1 || len(deletes[0].BackupIDs) != 1 || deletes[0].BackupIDs[0] != old {
		t.Fatalf("%+v", deletes)
	}
}

func TestPruneFailedGoesThroughHolder(t *testing.T) {
	e := newEnv(t)
	src, off := e.machine("origem", "c1"), e.machine("desligada", "c2")
	b := e.bot("abcd1234", src.node.ID)
	for i := 0; i < 5; i++ {
		if err := e.st.CreateBackup(store.Backup{ID: fmt.Sprintf("00000000000000d%d", i), BotID: b.ID, NodeID: off.node.ID,
			Kind: store.BackupAuto, Status: store.BackupFailed, Error: "x", CreatedAt: time.Now().Add(-time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.CreateBackup(store.Backup{ID: "00000000000000f0", BotID: b.ID, Kind: store.BackupAuto,
		Status: store.BackupFailed, Error: "sem máquina", CreatedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Prune(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"00000000000000d3", "00000000000000d4"} {
		if g, _ := e.st.GetBackup(id); g.Status != store.BackupDeleting {
			t.Fatalf("%s: %+v", id, g)
		}
	}
	if _, err := e.st.GetBackup("00000000000000f0"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed record without a holder kept")
	}
	// The holder connects: the leftovers are removed there and the records forgotten.
	fo := e.agent(off, 50)
	waitFor(t, "flush", func() bool {
		_, err := e.st.GetBackup("00000000000000d4")
		return errors.Is(err, store.ErrNotFound)
	})
	_, deletes, _ := fo.snapshot()
	if len(deletes) != 1 || len(deletes[0].BackupIDs) != 2 {
		t.Fatalf("%+v", deletes)
	}
}

func TestPanicInTransferIsRecordedFailed(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("dados"))
	e.agent(hold, 50)
	ev := e.captureEvents()
	e.svc.stage = func(stage string) {
		if stage == "pipe" {
			panic("falha simulada")
		}
	}
	rec, err := e.svc.Run(context.Background(), b.ID, store.BackupAuto)
	if err == nil || err.Error() != "Erro interno durante o backup." {
		t.Fatalf("%v", err)
	}
	if g, _ := e.st.GetBackup(rec.ID); g.Status != store.BackupFailed || g.Error != err.Error() {
		t.Fatalf("%+v", g)
	}
	if l := ev.last(); l.Phase != "failed" || l.Job != "backup" || l.Message != err.Error() {
		t.Fatalf("%+v", l)
	}
	if e.svc.Jobs.Busy(b.ID) {
		t.Fatal("lock leaked")
	}
	// The async path (API) too.
	rec, err = e.svc.Start(b.ID, store.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "async failure", func() bool {
		g, _ := e.st.GetBackup(rec.ID)
		return g.Status == store.BackupFailed && !e.svc.Jobs.Busy(b.ID)
	})
}

func TestSchedulerRecoversPanic(t *testing.T) {
	e := newEnv(t)
	n := e.machine("origem", "c1")
	e.bot("aaaa1111", n.node.ID)
	e.bot("bbbb2222", n.node.ID)
	var ran []string
	sc := &Scheduler{Svc: e.svc, Hour: 4, run: func(_ context.Context, botID, _ string) (store.Backup, error) {
		ran = append(ran, botID)
		if botID == "aaaa1111" {
			panic("bot ruim")
		}
		return store.Backup{}, nil
	}}
	sc.Round(context.Background(), nil)
	if strings.Join(ran, ",") != "aaaa1111,bbbb2222" {
		t.Fatalf("%v", ran)
	}
}

func TestFinishFailureEmitsFailed(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fs := e.agent(src, 50)
	fs.archive = sendArchive([]byte("dados"))
	e.agent(hold, 50)
	ev := e.captureEvents()
	e.svc.stage = func(stage string) {
		if stage == "confirmed" { // the record vanished meanwhile (e.g. its holder was removed)
			list, _ := e.st.ListBackups(b.ID)
			for _, x := range list {
				_ = e.st.DeleteBackupRecord(x.ID)
			}
		}
	}
	if _, err := e.svc.Run(context.Background(), b.ID, store.BackupManual); err == nil {
		t.Fatal("expected an error")
	}
	if l := ev.last(); l.Phase != "failed" || l.Message != "Não foi possível registrar o backup no painel." {
		t.Fatalf("%+v", l)
	}
}

// commands returns the bot commands the agent received ("bot.stop:<id>", …).
func (f *fakeAgent) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

// tunnels returns the tunnel kinds opened on the agent, in order.
func (f *fakeAgent) tunnels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opens...)
}

// restores returns what restore tunnels received (zip bytes and args, by tunnel id) and the
// restore.confirm requests.
func (f *fakeAgent) restores() (map[string][]byte, map[string]protocol.RestoreArgs, []protocol.RestoreConfirmReq) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := map[string][]byte{}
	for k, v := range f.restored {
		data[k] = v
	}
	args := map[string]protocol.RestoreArgs{}
	for k, v := range f.restoreArgs {
		args[k] = v
	}
	return data, args, append([]protocol.RestoreConfirmReq(nil), f.rconfirms...)
}

func (f *fakeAgent) setStored(id string, data []byte) {
	f.mu.Lock()
	f.stored[id] = data
	f.mu.Unlock()
}

// A backup being downloaded is not removed with the rest of a deleted bot's backups: it is
// marked deleting, and the holder drops it when it next connects.
func TestDeleteAllForBotSkipsProtected(t *testing.T) {
	e := newEnv(t)
	src, on := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	fon := e.agent(on, 50)
	e.okBackup("00000000000000a1", b.ID, on.node.ID, store.BackupAuto, time.Hour)
	e.okBackup("00000000000000a2", b.ID, on.node.ID, store.BackupAuto, 2*time.Hour)
	release := e.svc.Protect("00000000000000a2")
	defer release()
	if err := e.svc.DeleteAllForBot(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	_, deletes, _ := fon.snapshot()
	if len(deletes) != 1 || deletes[0].All || len(deletes[0].BackupIDs) != 1 || deletes[0].BackupIDs[0] != "00000000000000a1" {
		t.Fatalf("%+v", deletes)
	}
	if _, err := e.st.GetBackup("00000000000000a1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("unprotected record kept")
	}
	if g, _ := e.st.GetBackup("00000000000000a2"); g.Status != store.BackupDeleting {
		t.Fatalf("protected: %+v", g)
	}
}
