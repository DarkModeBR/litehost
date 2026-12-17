package agent

import (
	"context"
	"encoding/json"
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
}

func (f *fakeOps) Deploy(ctx context.Context, req protocol.DeployReq) error {
	f.mu.Lock()
	f.deployCtx = ctx
	f.mu.Unlock()
	if f.deployGo != nil {
		<-f.deployGo
	}
	if f.deployed != nil {
		close(f.deployed)
	}
	return nil
}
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
func (f *fakeOps) Restore(context.Context, string) error                   { return nil }
func (f *fakeOps) Delete(context.Context, string) error                    { return nil }
func (f *fakeOps) SetEnv(context.Context, string, map[string]string) error { return nil }
func (f *fakeOps) SetConfig(context.Context, protocol.BotSpec) error       { return nil }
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
	p, cleanup, err := c.Fetch(context.Background(), "abcd1234")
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
	if _, _, err := c.Fetch(context.Background(), "zzzz9999"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("want 404 error, got %v", err)
	}
	c.Token = "bad"
	if _, _, err := c.Fetch(context.Background(), "abcd1234"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401 error, got %v", err)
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
