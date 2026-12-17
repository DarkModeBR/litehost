package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

type fakeOps struct {
	mu        sync.Mutex
	started   []string
	deployGo  chan struct{}
	deployed  chan struct{}
	deployCtx context.Context
	prepErr   error
	runErr    error

	restoreGo  chan struct{}
	restored   chan struct{}
	restoreCtx context.Context
	restoreErr error
	appended   []string
}

func (f *fakeOps) PrepareRestore(id string) (func(context.Context) error, error) {
	if f.prepErr != nil {
		return nil, f.prepErr
	}
	return func(ctx context.Context) error {
		f.mu.Lock()
		f.restoreCtx = ctx
		f.mu.Unlock()
		if f.restoreGo != nil {
			<-f.restoreGo
		}
		if f.restored != nil {
			close(f.restored)
		}
		return f.restoreErr
	}, nil
}

func (f *fakeOps) AppendInstallLog(id, line string) {
	f.mu.Lock()
	f.appended = append(f.appended, id+": "+line)
	f.mu.Unlock()
}

func (f *fakeOps) PrepareDeploy(req protocol.DeployReq) (func(context.Context) error, error) {
	if f.prepErr != nil {
		return nil, f.prepErr
	}
	return func(ctx context.Context) error {
		f.mu.Lock()
		f.deployCtx = ctx
		f.mu.Unlock()
		if f.deployGo != nil {
			<-f.deployGo
		}
		if f.deployed != nil {
			close(f.deployed)
		}
		return f.runErr
	}, nil
}
func (f *fakeOps) Status(string) protocol.BotStatus { return protocol.StatusMissing }
func (f *fakeOps) PreviewUpdate(context.Context, string, []string) (protocol.PreviewUpdateResp, error) {
	return protocol.PreviewUpdateResp{}, nil
}
func (f *fakeOps) Start(_ context.Context, id string) error {
	f.mu.Lock()
	f.started = append(f.started, id)
	f.mu.Unlock()
	return nil
}
func (f *fakeOps) Stop(context.Context, string) error                      { return nil }
func (f *fakeOps) Restart(context.Context, string) error                   { return nil }
func (f *fakeOps) Delete(context.Context, string) error                    { return nil }
func (f *fakeOps) SetEnv(context.Context, string, map[string]string) error { return nil }
func (f *fakeOps) SetConfig(context.Context, protocol.BotSpec) error       { return nil }
func (f *fakeOps) PollStatuses(func([]protocol.BotState)) error            { return nil }
func (f *fakeOps) States(context.Context) []protocol.BotState {
	return []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}
}

// testPanel accepts agent websockets and hands each accepted conn to conns.
func testPanel(t *testing.T) (*httptest.Server, chan *websocket.Conn, chan http.Header) {
	t.Helper()
	conns := make(chan *websocket.Conn, 8)
	hdrs := make(chan http.Header, 8)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		hdrs <- r.Header.Clone()
		conns <- c
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, conns, hdrs
}

func startClient(t *testing.T, url string, ops Ops) {
	t.Helper()
	c := &Client{PanelURL: url, Token: "tok", Version: "t1", Ops: ops,
		HelloInfo: func() protocol.Hello { return protocol.Hello{Hostname: "h", Bots: ops.States(context.Background())} }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func readEnv(t *testing.T, c *websocket.Conn) protocol.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var e protocol.Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func sendCmd(t *testing.T, c *websocket.Conn, id, typ, payload string) {
	t.Helper()
	b, _ := json.Marshal(protocol.Envelope{ID: id, Type: typ, Payload: json.RawMessage(payload)})
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func nextConn(t *testing.T, conns chan *websocket.Conn) *websocket.Conn {
	t.Helper()
	select {
	case c := <-conns:
		return c
	case <-time.After(3 * time.Second):
		t.Fatal("agente não conectou")
		return nil
	}
}

func TestClientSendsHelloWithAuth(t *testing.T) {
	srv, conns, hdrs := testPanel(t)
	startClient(t, srv.URL, &fakeOps{})
	c := nextConn(t, conns)
	if got := (<-hdrs).Get("Authorization"); got != "Bearer tok" {
		t.Fatalf("auth header = %q", got)
	}
	e := readEnv(t, c)
	var h protocol.Hello
	if e.Type != protocol.TypeHello || e.Decode(&h) != nil {
		t.Fatalf("first message: %+v", e)
	}
	if h.AgentVersion != "t1" || len(h.Bots) != 1 || h.Bots[0].ID != "abcd1234" {
		t.Fatalf("hello: %+v", h)
	}
}

func TestClientDispatchStart(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &fakeOps{}
	startClient(t, srv.URL, ops)
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "7", protocol.TypeStart, `{"botId":"abcd1234"}`)
	e := readEnv(t, c)
	if e.Type != protocol.TypeReply || e.ID != "7" || e.Error != "" {
		t.Fatalf("reply: %+v", e)
	}
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if len(ops.started) != 1 || ops.started[0] != "abcd1234" {
		t.Fatalf("started: %v", ops.started)
	}
}

func TestClientRejectsUnknownCommand(t *testing.T) {
	srv, conns, _ := testPanel(t)
	startClient(t, srv.URL, &fakeOps{})
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "9", "shell", `{"cmd":"ls"}`)
	e := readEnv(t, c)
	if e.ID != "9" || e.Error != "comando desconhecido" {
		t.Fatalf("reply: %+v", e)
	}
}

func TestClientDeployRepliesImmediately(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &fakeOps{deployGo: make(chan struct{}), deployed: make(chan struct{})}
	startClient(t, srv.URL, ops)
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "3", protocol.TypeDeploy, `{"spec":{"id":"abcd1234"},"mode":"create"}`)
	e := readEnv(t, c) // arrives while Deploy is still blocked
	if e.ID != "3" || e.Error != "" || string(e.Payload) != "{}" {
		t.Fatalf("reply: %+v", e)
	}
	select {
	case <-ops.deployed:
		t.Fatal("deploy should still be blocked")
	default:
	}
	close(ops.deployGo)
	select {
	case <-ops.deployed:
	case <-time.After(3 * time.Second):
		t.Fatal("deploy never ran")
	}
}

func TestClientReconnects(t *testing.T) {
	srv, conns, _ := testPanel(t)
	startClient(t, srv.URL, &fakeOps{})
	c := nextConn(t, conns)
	readEnv(t, c)
	_ = c.Close(websocket.StatusNormalClosure, "bye")
	c2 := nextConn(t, conns)
	if e := readEnv(t, c2); e.Type != protocol.TypeHello {
		t.Fatalf("second message: %+v", e)
	}
}

func TestClientRefusesInsecureURL(t *testing.T) {
	c := &Client{PanelURL: "http://example.com", Token: "tok"}
	if err := c.Run(context.Background()); err == nil {
		t.Fatal("expected error for http:// non-loopback")
	}
	c = &Client{PanelURL: "ws://example.com", Token: "tok"}
	if err := c.Run(context.Background()); err == nil {
		t.Fatal("expected error for ws://")
	}
}

func TestClientFetch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/download/abcd1234", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 401)
			return
		}
		_, _ = w.Write([]byte("zipdata"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Client{PanelURL: srv.URL, Token: "tok"}
	p, cleanup, err := c.Fetch(context.Background(), "abcd1234", "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "zipdata" {
		t.Fatalf("content %q", b)
	}
	cleanup()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("cleanup did not remove file")
	}
	if _, _, err := c.Fetch(context.Background(), "zzzz9999", ""); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("want 404 error, got %v", err)
	}
	c.Token = "bad"
	if _, _, err := c.Fetch(context.Background(), "abcd1234", ""); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401 error, got %v", err)
	}
}

func TestClientFetchVersion(t *testing.T) {
	var gotQuery string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/download/abcd1234", func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte("old"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Client{PanelURL: srv.URL, Token: "tok"}
	p, cleanup, err := c.Fetch(context.Background(), "abcd1234", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if gotQuery != "version=0123456789abcdef" {
		t.Fatalf("query %q", gotQuery)
	}
	_ = p
	if _, _, err := c.Fetch(context.Background(), "abcd1234", "../x"); err == nil {
		t.Fatal("bad version id accepted")
	}
}

func TestLoadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent.json")
	_ = os.WriteFile(p, []byte(`{"panelUrl":"https://x","token":"t"}`), 0o600)
	c, err := LoadConfig(p)
	if err != nil || c.PanelURL != "https://x" || c.Token != "t" {
		t.Fatalf("%+v %v", c, err)
	}
	_ = os.WriteFile(p, []byte(`{"panelUrl":"https://x"}`), 0o600)
	if _, err := LoadConfig(p); err == nil {
		t.Fatal("expected error for missing token")
	}
}

func TestClientDeployPrepareErrorIsReplied(t *testing.T) {
	srv, conns, _ := testPanel(t)
	startClient(t, srv.URL, &fakeOps{prepErr: ErrBusy})
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "4", protocol.TypeDeploy, `{"spec":{"id":"abcd1234"},"mode":"create"}`)
	e := readEnv(t, c)
	if e.ID != "4" || e.Error != ErrBusy.Error() {
		t.Fatalf("reply: %+v", e)
	}
}

func TestClientDeployRunErrorSurfaced(t *testing.T) {
	srv, conns, _ := testPanel(t)
	startClient(t, srv.URL, &fakeOps{runErr: errors.New("boom")})
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "5", protocol.TypeDeploy, `{"spec":{"id":"abcd1234"},"mode":"create"}`)
	var gotLog, gotStatus bool
	for i := 0; i < 3; i++ {
		e := readEnv(t, c)
		switch e.Type {
		case protocol.TypeLog:
			var l protocol.LogLine
			_ = e.Decode(&l)
			gotLog = l.BotID == "abcd1234" && l.Source == "install" && l.Line == "Erro: boom"
		case protocol.TypeBotStatus:
			var st protocol.BotState
			_ = e.Decode(&st)
			gotStatus = st.ID == "abcd1234" && st.Status == protocol.StatusInstallFailed
		}
	}
	if !gotLog || !gotStatus {
		t.Fatalf("log=%v status=%v", gotLog, gotStatus)
	}
}

func TestClientLogsSubscribeAfterTeardownUnsubscribes(t *testing.T) {
	br := &logBlockRunner{started: make(chan struct{}, 4), ended: make(chan struct{}, 4)}
	m := &LogManager{R: br, Lay: testLayout(t), Emit: func(protocol.Envelope) {}, Status: func(string) protocol.BotStatus { return protocol.StatusRunning }}
	c := &Client{Ops: &fakeOps{}, Logs: m}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // session already torn down
	s := &session{c: c, ctx: ctx, cancel: cancel}
	env, _ := protocol.NewEnvelope("1", protocol.TypeLogsSub, protocol.BotRef{BotID: "abcd1234"})
	if _, err := c.handle(s, env); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	select {
	case <-br.started: // a stream that did start must have been stopped
		select {
		case <-br.ended:
		case <-time.After(2 * time.Second):
			t.Fatal("subscription leaked past teardown")
		}
	default:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.subs) != 0 {
		t.Fatal("subscription leaked past teardown")
	}
}

func TestClientRestoreRepliesImmediatelyAndSurvivesDisconnect(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &fakeOps{restoreGo: make(chan struct{}), restored: make(chan struct{})}
	startClient(t, srv.URL, ops)
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "r1", protocol.TypeRestore, `{"botId":"abcd1234"}`)
	if e := readEnv(t, c); e.ID != "r1" || e.Error != "" || string(e.Payload) != "{}" {
		t.Fatalf("reply: %+v", e)
	}
	// The panel restarts mid-restore: the session goes away, the agent reconnects.
	_ = c.Close(websocket.StatusGoingAway, "restart")
	c2 := nextConn(t, conns)
	readEnv(t, c2)
	close(ops.restoreGo)
	select {
	case <-ops.restored:
	case <-time.After(3 * time.Second):
		t.Fatal("restore never finished")
	}
	ops.mu.Lock()
	ctx := ops.restoreCtx
	ops.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		t.Fatalf("restore ran on a cancelled context: %v", ctx)
	}
}

func TestClientRestoreFailureSurfaced(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &fakeOps{restoreErr: errors.New("disco cheio")}
	startClient(t, srv.URL, ops)
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "r2", protocol.TypeRestore, `{"botId":"abcd1234"}`)
	var gotLog, gotStatus bool
	for i := 0; i < 3; i++ {
		e := readEnv(t, c)
		switch e.Type {
		case protocol.TypeLog:
			var l protocol.LogLine
			_ = e.Decode(&l)
			gotLog = l.Source == "install" && l.Line == "Erro: disco cheio"
		case protocol.TypeBotStatus:
			var st protocol.BotState
			_ = e.Decode(&st)
			gotStatus = st.Status == protocol.StatusInstallFailed
		}
	}
	if !gotLog || !gotStatus {
		t.Fatalf("log=%v status=%v", gotLog, gotStatus)
	}
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if len(ops.appended) != 1 || ops.appended[0] != "abcd1234: Erro: disco cheio" {
		t.Fatalf("install.log not written: %v", ops.appended)
	}
}

func TestClientRestorePrepareErrorIsReplied(t *testing.T) {
	srv, conns, _ := testPanel(t)
	startClient(t, srv.URL, &fakeOps{prepErr: errors.New("Não há versão anterior para restaurar.")})
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "r3", protocol.TypeRestore, `{"botId":"abcd1234"}`)
	if e := readEnv(t, c); e.ID != "r3" || e.Error != "Não há versão anterior para restaurar." {
		t.Fatalf("reply: %+v", e)
	}
}

func TestClientDeployFailureWrittenToInstallLog(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &fakeOps{runErr: errors.New("boom")}
	startClient(t, srv.URL, ops)
	c := nextConn(t, conns)
	readEnv(t, c)
	sendCmd(t, c, "6", protocol.TypeDeploy, `{"spec":{"id":"abcd1234"},"mode":"create"}`)
	for i := 0; i < 3; i++ {
		readEnv(t, c)
	}
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if len(ops.appended) != 1 || ops.appended[0] != "abcd1234: Erro: boom" {
		t.Fatalf("appended %v", ops.appended)
	}
}

func TestClientLogsSubscribeUnsubscribeKeepOrder(t *testing.T) {
	srv, conns, _ := testPanel(t)
	br := &logBlockRunner{started: make(chan struct{}, 4), ended: make(chan struct{}, 4)}
	// A slow status check (systemctl show) must not let the unsubscribe overtake the subscribe.
	slowStatus := func(string) protocol.BotStatus { time.Sleep(50 * time.Millisecond); return protocol.StatusRunning }
	c := &Client{PanelURL: srv.URL, Token: "tok", Version: "t1", Ops: &fakeOps{},
		Logs: &LogManager{R: br, Lay: testLayout(t), Emit: func(protocol.Envelope) {}, Status: slowStatus}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	conn := nextConn(t, conns)
	readEnv(t, conn)
	sendCmd(t, conn, "s", protocol.TypeLogsSub, `{"botId":"abcd1234"}`)
	sendCmd(t, conn, "u", protocol.TypeLogsUnsub, `{"botId":"abcd1234"}`)
	if a, b := readEnv(t, conn), readEnv(t, conn); a.ID != "s" || b.ID != "u" {
		t.Fatalf("replies out of order: %q %q", a.ID, b.ID)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case <-br.started: // it may start, but it must have been stopped
		select {
		case <-br.ended:
		case <-time.After(2 * time.Second):
			t.Fatal("journalctl left running after logs.unsubscribe")
		}
	default:
	}
	c.Logs.mu.Lock()
	n := len(c.Logs.subs)
	c.Logs.mu.Unlock()
	if n != 0 {
		t.Fatalf("subscription leaked: %d", n)
	}
}
