package panelbackup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/backups"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

type env struct {
	t   *testing.T
	dir string
	st  *store.Store
	h   *hub.Hub
	srv *httptest.Server
	svc *Service

	mu     sync.Mutex
	events []hub.Event
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir, st := panelDir(t)
	h := hub.New(st, "http://127.0.0.1")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/agent/ws", h.ServeAgent)
	mux.HandleFunc("GET /api/agent/tunnel/{id}", h.ServeTunnel)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	jb := jobs.New()
	e := &env{t: t, dir: dir, st: st, h: h, srv: srv}
	e.svc = &Service{St: st, Hub: h, Jobs: jb, Backups: &backups.Service{St: st, Hub: h, Jobs: jb}, DataDir: dir,
		confirmWait: 5 * time.Second}
	e.svc.emit = func(ev hub.Event) { e.mu.Lock(); e.events = append(e.events, ev); e.mu.Unlock() }
	return e
}

// node creates a machine; local marks the panel's own.
func (e *env) node(name, account string, local bool) (store.Node, string) {
	e.t.Helper()
	tok, hash := auth.NewToken()
	n, err := e.st.CreateNode(name, hash, local)
	if err != nil {
		e.t.Fatal(err)
	}
	n, err = e.st.UpdateNodeMeta(n.ID, store.NodeMeta{Name: name, Icon: "bi-hdd-rack", Color: "#a3a3a3", Account: account})
	if err != nil {
		e.t.Fatal(err)
	}
	return n, tok
}

// holder is a fake agent that keeps panel-put streams and answers panel.backup.confirm.
type holder struct {
	t     *testing.T
	panel string
	token string
	a     *hubtest.Agent

	mu         sync.Mutex
	stored     map[string][]byte
	putErr     map[string]error
	done       map[string]chan struct{}
	confirms   []protocol.PanelBackupConfirmReq
	confirmErr error
	failPut    string // close every put with this reason after reading a little
}

func (e *env) holder(n store.Node, tok string) *holder {
	e.t.Helper()
	f := &holder{t: e.t, panel: e.srv.URL, token: tok, stored: map[string][]byte{}, putErr: map[string]error{}, done: map[string]chan struct{}{}}
	a, _, err := hubtest.Dial(e.srv.URL+"/api/agent/ws", tok)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(a.Close)
	f.a = a
	a.Handle(f.handle)
	if err := a.Hello(protocol.Hello{TotalMB: 1004}); err != nil {
		e.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !e.h.Online(n.ID) {
		if time.Now().After(deadline) {
			e.t.Fatal("agent not online")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return f
}

func (f *holder) doneCh(name string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.done[name]
	if !ok {
		ch = make(chan struct{})
		f.done[name] = ch
	}
	return ch
}

func (f *holder) handle(env protocol.Envelope) (any, error) {
	switch env.Type {
	case protocol.TypeTunnelOpen:
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		if req.Kind != protocol.TunnelPanelPut {
			return nil, errors.New("tipo de túnel desconhecido")
		}
		var a protocol.PanelPutArgs
		_ = json.Unmarshal(req.Args, &a)
		go f.serve(req.TunnelID, a.Name)
		return struct{}{}, nil
	case protocol.TypePanelBackupConfirm:
		var req protocol.PanelBackupConfirmReq
		_ = env.Decode(&req)
		f.mu.Lock()
		f.confirms = append(f.confirms, req)
		cerr := f.confirmErr
		f.mu.Unlock()
		select {
		case <-f.doneCh(req.Name):
		case <-time.After(5 * time.Second):
			return nil, errors.New("A cópia do backup não chegou à máquina de destino.")
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if err := f.putErr[req.Name]; err != nil {
			return nil, err
		}
		if cerr != nil {
			return nil, cerr
		}
		if got := int64(len(f.stored[req.Name])); got != req.Size {
			return nil, fmt.Errorf("O backup gravado tem tamanho diferente do enviado (%d de %d bytes).", got, req.Size)
		}
		return struct{}{}, nil
	}
	return struct{}{}, nil
}

func (f *holder) serve(tunnelID, name string) {
	c, _, err := hubtest.DialTunnel(f.panel, tunnelID, f.token)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f.mu.Lock()
	failPut := f.failPut
	f.mu.Unlock()
	var data []byte
	if failPut != "" {
		buf := make([]byte, 10)
		_, err = io.ReadFull(tunnel.NewReader(ctx, c), buf)
		if err == nil {
			err = errors.New(failPut)
		}
		_ = tunnel.CloseErr(c, failPut)
	} else {
		data, err = io.ReadAll(tunnel.NewReader(ctx, c))
		_ = tunnel.CloseOK(c)
	}
	f.mu.Lock()
	if err != nil {
		f.putErr[name] = err
	} else {
		f.stored[name] = data
	}
	f.mu.Unlock()
	close(f.doneCh(name))
}

func (e *env) last() Status {
	e.t.Helper()
	st, ok, err := e.svc.Last()
	if err != nil || !ok {
		e.t.Fatalf("no status: %v", err)
	}
	return st
}

func (e *env) lastEvent() hub.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.events) == 0 {
		return hub.Event{}
	}
	return e.events[len(e.events)-1]
}

func TestPanelTargetAvoidsLocalAccount(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	same, stok := e.node("mesma", "Conta-A ", false)
	other, otok := e.node("outra", "conta-b", false)
	e.holder(local, ltok)
	e.holder(same, stok)

	// Only the local machine and one of its account are online: the copy goes to the latter,
	// flagged as same account, never to the panel's own machine.
	id, sameAcc, err := e.svc.Target()
	if err != nil || id != same.ID || !sameAcc {
		t.Fatalf("target %s same=%v, %v", id, sameAcc, err)
	}
	// A machine of another account wins once it is online.
	e.holder(other, otok)
	id, sameAcc, err = e.svc.Target()
	if err != nil || id != other.ID || sameAcc {
		t.Fatalf("target %s same=%v, %v", id, sameAcc, err)
	}
}

func TestPanelTargetNoneButLocal(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	e.holder(local, ltok)
	if _, _, err := e.svc.Target(); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("err %v", err)
	}
	// The scheduled run records the failure; the API's Start only returns it.
	if _, err := e.svc.Run(context.Background()); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("run %v", err)
	}
	if st := e.last(); st.Error != ErrNoTarget.Error() || st.At == 0 {
		t.Fatalf("status %+v", st)
	}
	if err := e.svc.Start(); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("start %v", err)
	}
}

func TestPanelBackupRunStoresConfirmedZip(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	other, otok := e.node("guarda", "conta-b", false)
	e.holder(local, ltok)
	f := e.holder(other, otok)
	now := time.Date(2026, 12, 17, 4, 30, 5, 0, time.Local)
	e.svc.Now = func() time.Time { return now }

	st, err := e.svc.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.NodeID != other.ID || st.NodeName != "guarda" || st.Error != "" || st.Size <= 0 || st.At != now.Unix() {
		t.Fatalf("status %+v", st)
	}
	if got := e.last(); got != st {
		t.Fatalf("recorded %+v, want %+v", got, st)
	}
	if ok, found, _ := e.svc.LastOK(); !found || ok != st {
		t.Fatalf("last ok %+v", ok)
	}
	f.mu.Lock()
	data := f.stored["20261217-043005"]
	confirms := append([]protocol.PanelBackupConfirmReq(nil), f.confirms...)
	f.mu.Unlock()
	if int64(len(data)) != st.Size || len(confirms) != 1 || confirms[0].Size != st.Size || confirms[0].Name != "20261217-043005" {
		t.Fatalf("stored %d bytes, confirms %+v", len(data), confirms)
	}
	// What the holder got is a whole panel backup.
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, zf := range zr.File {
		names = append(names, zf.Name)
	}
	if j := strings.Join(names, ","); !strings.Contains(j, "panel.db") || !strings.Contains(j, "secret.key") || !strings.Contains(j, "acme/") {
		t.Fatalf("zip %s", j)
	}
	if left, _ := filepath.Glob(filepath.Join(e.dir, ".snapshot-*")); len(left) != 0 {
		t.Fatalf("leftovers %v", left)
	}
	if e.svc.Running() {
		t.Fatal("still running")
	}
	e.mu.Lock()
	evs := append([]hub.Event(nil), e.events...)
	e.mu.Unlock()
	if len(evs) == 0 || evs[len(evs)-1].Type != EventType || evs[len(evs)-1].Phase != "done" {
		t.Fatalf("events %+v", evs)
	}
}

func TestPanelBackupFailuresAreRecorded(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	other, otok := e.node("guarda", "conta-b", false)
	e.holder(local, ltok)
	f := e.holder(other, otok)
	ok := func() Status {
		st, err := e.svc.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	good := ok()

	// The holder confirms a different size: not ok, and the last good copy is still known.
	f.mu.Lock()
	f.confirmErr = errors.New("O backup gravado tem tamanho diferente do enviado (1 de 2 bytes).")
	f.mu.Unlock()
	e.svc.Now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := e.svc.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "tamanho diferente") {
		t.Fatalf("err %v", err)
	}
	if st := e.last(); !strings.Contains(st.Error, "tamanho diferente") || st.Size != 0 || st.NodeID != other.ID {
		t.Fatalf("status %+v", st)
	}
	if lok, found, _ := e.svc.LastOK(); !found || lok != good {
		t.Fatalf("last ok %+v, want %+v", lok, good)
	}

	// The holder fails mid-stream (disk full): its reason is recorded.
	f.mu.Lock()
	f.confirmErr = nil
	f.failPut = "Sem espaço em disco na máquina que guarda os backups."
	f.mu.Unlock()
	e.svc.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := e.svc.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if st := e.last(); st.Error == "" {
		t.Fatalf("status %+v", st)
	}
	if left, _ := filepath.Glob(filepath.Join(e.dir, ".snapshot-*")); len(left) != 0 {
		t.Fatalf("leftovers %v", left)
	}
	if e.svc.Running() {
		t.Fatal("still running")
	}
}

func TestPanelBackupStartIsExclusive(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	other, otok := e.node("guarda", "conta-b", false)
	e.holder(local, ltok)
	e.holder(other, otok)
	release, err := e.svc.Jobs.Heavy(context.Background(), local.ID) // hold the panel machine's heavy slot
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Start(); err != nil {
		t.Fatal(err)
	}
	if !e.svc.Running() {
		t.Fatal("not running")
	}
	if err := e.svc.Start(); !errors.Is(err, ErrRunning) {
		t.Fatalf("second start %v", err)
	}
	if _, err := e.svc.Run(context.Background()); !errors.Is(err, ErrRunning) {
		t.Fatalf("run while running %v", err)
	}
	// A download would queue behind it: the probe says so instead of hanging.
	if err := e.svc.CheckDownload(); !errors.Is(err, ErrBusyDownload) {
		t.Fatalf("download probe while running %v", err)
	}
	release()
	deadline := time.Now().Add(10 * time.Second)
	for e.svc.Running() {
		if time.Now().After(deadline) {
			t.Fatal("never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := e.last(); st.Error != "" {
		t.Fatalf("status %+v", st)
	}
}

func TestPanelBackupCatchUp(t *testing.T) {
	e := newEnv(t)
	local, ltok := e.node("principal", "conta-a", true)
	other, otok := e.node("guarda", "conta-b", false)
	e.holder(local, ltok)
	f := e.holder(other, otok)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	e.svc.Now = func() time.Time { return now }
	puts := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.confirms) }

	e.svc.CatchUp(context.Background()) // never backed up → runs
	if puts() != 1 {
		t.Fatalf("puts %d", puts())
	}
	now = now.Add(25 * time.Hour) // fresh: a restart must not back up again
	e.svc.CatchUp(context.Background())
	if puts() != 1 {
		t.Fatalf("puts %d after a fresh one", puts())
	}
	now = now.Add(2 * time.Hour) // 27 h → stale
	e.svc.CatchUp(context.Background())
	if puts() != 2 {
		t.Fatalf("puts %d after 27 h", puts())
	}
	// The last attempt failed → the next start retries even though it is recent.
	if err := e.st.SetSetting(SettingLast, `{"at":`+fmt.Sprint(now.Unix())+`,"error":"falhou"}`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	e.svc.CatchUp(context.Background())
	if puts() != 3 {
		t.Fatalf("puts %d after a failure", puts())
	}
}

func TestPanelBackupDownloadStreamsSnapshot(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	if err := e.svc.CheckDownload(); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Download(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	zp := filepath.Join(t.TempDir(), "p.zip")
	os.WriteFile(zp, buf.Bytes(), 0o600)
	if m, err := ReadManifest(zp); err != nil || m.Domain != "painel.duckdns.org" {
		t.Fatalf("manifest %+v, %v", m, err)
	}
}

func TestPanelBackupPanicIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.svc.pick = func() (string, bool, error) { panic("defeito") }
	e.svc.Daily(context.Background()) // must not take the scheduler down
	if e.svc.Running() {
		t.Fatal("slot not released")
	}
	if st := e.last(); st.Error != errInternal.Error() {
		t.Fatalf("status %+v", st)
	}
	if ev := e.lastEvent(); ev.Phase != "failed" {
		t.Fatalf("last event %+v", ev)
	}
	if _, err := e.svc.Run(context.Background()); !errors.Is(err, errInternal) {
		t.Fatalf("run %v", err)
	}
	e.svc.CatchUp(context.Background())
	// "Fazer agora" (the API) recovers too, and leaves the slot free.
	if err := e.svc.Start(); !errors.Is(err, errInternal) || e.svc.Running() {
		t.Fatalf("start %v, running %v", err, e.svc.Running())
	}
}

func TestPanelSnapshotUsesItsOwnConnection(t *testing.T) {
	e := newEnv(t)
	// Hold the store's only connection, as a long request would: the database copy must not
	// wait for it.
	conn, err := e.st.DB().Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var buf bytes.Buffer
	if err := e.svc.snapshot(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	zp := filepath.Join(t.TempDir(), "p.zip")
	os.WriteFile(zp, buf.Bytes(), 0o600)
	if _, err := Check(zp); err != nil {
		t.Fatal(err)
	}
}
