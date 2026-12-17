package hub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

const origin = "https://painel.test"

type fixture struct {
	st    *store.Store
	h     *hub.Hub
	srv   *httptest.Server
	node  store.Node
	token string
}

func setup(t *testing.T) *fixture {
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
	tok, hash := auth.NewToken()
	n, err := st.CreateNode("vps1", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st, origin)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", h.ServeAgent)
	mux.HandleFunc("GET /api/agent/tunnel/{id}", h.ServeTunnel)
	mux.HandleFunc("/api/ws", h.ServeBrowser)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &fixture{st: st, h: h, srv: srv, node: n, token: tok}
}

func (f *fixture) addNode(t *testing.T, name string) (store.Node, string) {
	t.Helper()
	tok, hash := auth.NewToken()
	n, err := f.st.CreateNode(name, hash, false)
	if err != nil {
		t.Fatal(err)
	}
	return n, tok
}

func (f *fixture) addBot(t *testing.T, id, nodeID string, st protocol.BotStatus) {
	t.Helper()
	if err := f.st.CreateBot(store.Bot{ID: id, Name: "bot-" + id, NodeID: nodeID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: st}); err != nil {
		t.Fatal(err)
	}
}

// connect dials as the agent of nodeID with token, sends hello and waits until online.
func (f *fixture) connect(t *testing.T, nodeID, token string, bots ...protocol.BotState) *hubtest.Agent {
	t.Helper()
	a, _, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if err := a.Hello(protocol.Hello{AgentVersion: "1.0", Hostname: "host", TotalMB: 1004, Bots: bots}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "node online", func() bool { return f.h.Online(nodeID) })
	return a
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func (f *fixture) botStatus(t *testing.T, id string) protocol.BotStatus {
	t.Helper()
	b, err := f.st.GetBot(id)
	if err != nil {
		t.Fatal(err)
	}
	return b.Status
}

type browser struct {
	c   *websocket.Conn
	evs chan hub.Event
}

func (f *fixture) browser(t *testing.T) *browser {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{c: c, evs: make(chan hub.Event, 1024)}
	go func() {
		defer close(b.evs)
		for {
			_, data, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var ev hub.Event
			if json.Unmarshal(data, &ev) == nil {
				b.evs <- ev
			}
		}
	}()
	t.Cleanup(func() { _ = c.CloseNow() })
	return b
}

func (b *browser) send(t *testing.T, typ, botID string) {
	t.Helper()
	msg, _ := json.Marshal(map[string]string{"type": typ, "botId": botID})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := b.c.Write(ctx, websocket.MessageText, msg); err != nil {
		t.Fatal(err)
	}
}

func (b *browser) expect(t *testing.T, match func(hub.Event) bool) hub.Event {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-b.evs:
			if !ok {
				t.Fatal("browser connection closed")
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timeout waiting for browser event")
		}
	}
}

func expectEnv(t *testing.T, a *hubtest.Agent, typ string) protocol.Envelope {
	t.Helper()
	env, err := a.Expect(typ, 3*time.Second)
	if err != nil {
		t.Fatalf("waiting for %s: %v", typ, err)
	}
	return env
}

func botRef(t *testing.T, env protocol.Envelope) string {
	t.Helper()
	var ref protocol.BotRef
	if err := env.Decode(&ref); err != nil {
		t.Fatal(err)
	}
	return ref.BotID
}

// ---------------------------------------------------------------------------

func TestAgentAuth(t *testing.T) {
	f := setup(t)
	_, resp, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", "token-errado")
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: want 401, got %v %v", resp, err)
	}
	r, err := http.Get(f.srv.URL + "/api/agent/ws")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: want 401, got %d", r.StatusCode)
	}
	if f.h.Online(f.node.ID) {
		t.Fatal("must not be online")
	}
	f.connect(t, f.node.ID, f.token)
}

func TestHelloReconcile(t *testing.T) {
	f := setup(t)
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	f.addBot(t, "bot00002", f.node.ID, protocol.StatusRunning)
	f.addBot(t, "bot00003", other.ID, protocol.StatusRunning)
	f.connect(t, f.node.ID, f.token,
		protocol.BotState{ID: "bot00001", Status: protocol.StatusStopped},
		protocol.BotState{ID: "bot00003", Status: protocol.StatusStopped}, // foreign: ignored
		protocol.BotState{ID: "zzzzzzzz", Status: protocol.StatusRunning}, // unknown: ignored
	)
	if s := f.botStatus(t, "bot00001"); s != protocol.StatusStopped {
		t.Fatalf("bot1: %s", s)
	}
	if s := f.botStatus(t, "bot00002"); s != protocol.StatusMissing {
		t.Fatalf("bot2: %s", s)
	}
	if s := f.botStatus(t, "bot00003"); s != protocol.StatusRunning {
		t.Fatalf("foreign bot changed: %s", s)
	}
	n, _ := f.st.NodeByTokenHash(auth.HashToken(f.token))
	if n.Hostname != "host" || n.TotalMB != 1004 || n.AgentVersion != "1.0" {
		t.Fatalf("node info not updated: %+v", n)
	}
}

func TestHelloBroadcastsAndDisconnectOffline(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	b := f.browser(t)
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "bot00001", Status: protocol.StatusRunning})
	ev := b.expect(t, func(e hub.Event) bool { return e.Type == "node.status" })
	if ev.NodeID != f.node.ID || ev.Online == nil || !*ev.Online {
		t.Fatalf("node.status online: %+v", ev)
	}
	ev = b.expect(t, func(e hub.Event) bool { return e.Type == "bot.status" })
	if ev.BotID != "bot00001" || ev.Status != protocol.StatusRunning || ev.NodeID != f.node.ID {
		t.Fatalf("bot.status: %+v", ev)
	}
	a.Close()
	ev = b.expect(t, func(e hub.Event) bool { return e.Type == "node.status" })
	if ev.Online == nil || *ev.Online {
		t.Fatalf("node.status offline: %+v", ev)
	}
	if f.h.Online(f.node.ID) {
		t.Fatal("still online")
	}
	if s := f.botStatus(t, "bot00001"); s != protocol.StatusRunning {
		t.Fatalf("disconnect must not touch DB status: %s", s)
	}
}

func TestCallRoundTrip(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	errc := make(chan error, 1)
	go func() { errc <- f.h.Call(ctx, f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil) }()
	env := expectEnv(t, a, protocol.TypeStart)
	if env.ID == "" || botRef(t, env) != "bot00001" {
		t.Fatalf("bad request envelope: %+v", env)
	}
	// a reply with an unknown id is ignored
	if err := a.Reply("nao-existe", nil, "falso"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reply(env.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("want nil, got %v", err)
	}

	go func() { errc <- f.h.Call(ctx, f.node.ID, protocol.TypeStop, protocol.BotRef{BotID: "bot00001"}, nil) }()
	env = expectEnv(t, a, protocol.TypeStop)
	_ = a.Reply(env.ID, nil, "x")
	if err := <-errc; err == nil || err.Error() != "x" {
		t.Fatalf("want error x, got %v", err)
	}

	var out protocol.PreviewUpdateResp
	go func() {
		errc <- f.h.Call(ctx, f.node.ID, protocol.TypePreviewUpdate, protocol.PreviewUpdateReq{BotID: "bot00001"}, &out)
	}()
	env = expectEnv(t, a, protocol.TypePreviewUpdate)
	_ = a.Reply(env.ID, protocol.PreviewUpdateResp{Conflicts: []string{"data.db"}, DataFiles: []string{"data.db", "x.json"}}, "")
	if err := <-errc; err != nil || len(out.Conflicts) != 1 || len(out.DataFiles) != 2 {
		t.Fatalf("decode reply: %+v %v", out, err)
	}

	if err := f.h.Call(ctx, f.node.ID, "shell.exec", nil, nil); err == nil {
		t.Fatal("non-command type must be refused")
	}
}

func TestCallOffline(t *testing.T) {
	f := setup(t)
	err := f.h.Call(context.Background(), f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil)
	if !errors.Is(err, hub.ErrNodeOffline) || err.Error() != "A máquina está offline." {
		t.Fatalf("want ErrNodeOffline, got %v", err)
	}
}

func TestCallFailsOnDisconnect(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	errc := make(chan error, 1)
	go func() {
		errc <- f.h.Call(context.Background(), f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil)
	}()
	expectEnv(t, a, protocol.TypeStart)
	a.Close()
	select {
	case err := <-errc:
		if !errors.Is(err, hub.ErrNodeOffline) {
			t.Fatalf("want ErrNodeOffline, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pending call not failed on disconnect")
	}
}

func TestCallTimeout(t *testing.T) {
	f := setup(t)
	f.connect(t, f.node.ID, f.token)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := f.h.Call(ctx, f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil)
	if !errors.Is(err, hub.ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
}

func TestReconnectNoRestart(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	f.addBot(t, "bot00002", f.node.ID, protocol.StatusStopped)
	states := []protocol.BotState{
		{ID: "bot00001", Status: protocol.StatusRunning},
		{ID: "bot00002", Status: protocol.StatusStopped},
	}
	b := f.browser(t)
	a := f.connect(t, f.node.ID, f.token, states...)
	b.send(t, "logs.subscribe", "bot00001")
	expectEnv(t, a, protocol.TypeLogsSub)
	a.Close()
	waitFor(t, "offline", func() bool { return !f.h.Online(f.node.ID) })

	a2 := f.connect(t, f.node.ID, f.token, states...)
	allowed := map[string]bool{protocol.TypeMetricsSub: true, protocol.TypeMetricsUnsub: true,
		protocol.TypeLogsSub: true, protocol.TypeLogsUnsub: true}
	gotLogsSub := false
	for {
		env, err := a2.Recv(500 * time.Millisecond)
		if err != nil {
			break
		}
		if !allowed[env.Type] {
			t.Fatalf("panel sent command on reconnect: %s", env.Type)
		}
		if env.Type == protocol.TypeLogsSub && botRef(t, env) == "bot00001" {
			gotLogsSub = true
		}
	}
	if !gotLogsSub {
		t.Fatal("logs.subscribe not re-sent on reconnect")
	}
	if s := f.botStatus(t, "bot00001"); s != protocol.StatusRunning {
		t.Fatalf("bot1: %s", s)
	}
	if s := f.botStatus(t, "bot00002"); s != protocol.StatusStopped {
		t.Fatalf("bot2: %s", s)
	}
}

func TestReplaceConnection(t *testing.T) {
	f := setup(t)
	a1 := f.connect(t, f.node.ID, f.token)
	a2 := f.connect(t, f.node.ID, f.token)
	// the old connection is closed by the panel
	for {
		if _, err := a1.Recv(3 * time.Second); err == hubtest.ErrClosed {
			break
		} else if err == hubtest.ErrTimeout {
			t.Fatal("old connection not closed")
		}
	}
	time.Sleep(100 * time.Millisecond) // let the old teardown finish
	if !f.h.Online(f.node.ID) {
		t.Fatal("old teardown marked node offline")
	}
	a2.Handle(func(protocol.Envelope) (any, error) { return nil, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.h.Call(ctx, f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil); err != nil {
		t.Fatalf("call over new connection: %v", err)
	}
}

func TestMetricsSubscribeOnFirstBrowser(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	b1 := f.browser(t)
	expectEnv(t, a, protocol.TypeMetricsSub)
	b2 := f.browser(t)

	m := protocol.Metrics{Node: protocol.NodeMetrics{MemTotalMB: 1004, MemUsedMB: 400}}
	if err := a.Send(protocol.TypeMetrics, m); err != nil {
		t.Fatal(err)
	}
	ev := b2.expect(t, func(e hub.Event) bool { return e.Type == "metrics" })
	if ev.NodeID != f.node.ID || ev.Metrics == nil || ev.Metrics.Node.MemUsedMB != 400 {
		t.Fatalf("metrics event: %+v", ev)
	}
	got, ok := f.h.LatestMetrics(f.node.ID)
	if !ok || got.Node.MemUsedMB != 400 {
		t.Fatalf("LatestMetrics: %+v %v", got, ok)
	}

	_ = b1.c.CloseNow()
	_ = b2.c.CloseNow()
	expectEnv(t, a, protocol.TypeMetricsUnsub)

	// an agent connecting while a browser is open is subscribed immediately
	_ = f.browser(t)
	n2, tok2 := f.addNode(t, "vps2")
	a2 := f.connect(t, n2.ID, tok2)
	expectEnv(t, a2, protocol.TypeMetricsSub)
}

func TestLogsSubscribeForwarding(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	a := f.connect(t, f.node.ID, f.token)
	b1 := f.browser(t)
	b2 := f.browser(t)
	b1.send(t, "logs.subscribe", "bot00001")
	if env := expectEnv(t, a, protocol.TypeLogsSub); botRef(t, env) != "bot00001" {
		t.Fatal("wrong bot")
	}
	b2.send(t, "logs.subscribe", "bot00001")
	b1.send(t, "logs.subscribe", "zzzzzzzz") // unknown bot: ignored
	b1.send(t, "rm -rf", "bot00001")         // unknown type: ignored

	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "ola", Time: 1})
	for _, b := range []*browser{b1, b2} {
		ev := b.expect(t, func(e hub.Event) bool { return e.Type == "log" })
		if ev.BotID != "bot00001" || ev.Log == nil || ev.Log.Line != "ola" {
			t.Fatalf("log event: %+v", ev)
		}
	}
	b1.send(t, "logs.unsubscribe", "bot00001")
	b2.send(t, "logs.unsubscribe", "bot00001")
	if env := expectEnv(t, a, protocol.TypeLogsUnsub); botRef(t, env) != "bot00001" {
		t.Fatal("wrong bot")
	}
	// only one subscribe was sent for two browsers
	b3 := f.browser(t)
	b3.send(t, "logs.subscribe", "bot00001")
	expectEnv(t, a, protocol.TypeLogsSub)
	// a browser closing releases its subscriptions
	_ = b3.c.CloseNow()
	expectEnv(t, a, protocol.TypeLogsUnsub)
}

func TestInstallLogRing(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusInstalling)
	a := f.connect(t, f.node.ID, f.token)
	for i := 0; i < 600; i++ {
		if err := a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "install",
			Line: fmt.Sprintf("linha %d", i), Time: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "nao conta"})
	waitFor(t, "600 lines", func() bool {
		l := f.h.InstallLog("bot00001")
		return len(l) > 0 && l[len(l)-1].Line == "linha 599"
	})
	l := f.h.InstallLog("bot00001")
	if len(l) != 500 || l[0].Line != "linha 100" {
		t.Fatalf("ring: len %d first %q", len(l), l[0].Line)
	}
	f.h.ClearInstallLog("bot00001")
	if len(f.h.InstallLog("bot00001")) != 0 {
		t.Fatal("ClearInstallLog")
	}
	// the hub doesn't trust the agent's own 8 KB line cap
	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "install", Line: strings.Repeat("é", 1<<20)})
	waitFor(t, "huge line", func() bool { return len(f.h.InstallLog("bot00001")) == 1 })
	if l := f.h.InstallLog("bot00001")[0].Line; len(l) > 8<<10 || !utf8.ValidString(l) {
		t.Fatalf("line not capped: %d bytes, valid utf8 %v", len(l), utf8.ValidString(l))
	}
}

func TestForeignBotEventsIgnored(t *testing.T) {
	f := setup(t)
	other, _ := f.addNode(t, "vps2")
	f.addBot(t, "mine0001", f.node.ID, protocol.StatusStopped)
	f.addBot(t, "theirs01", other.ID, protocol.StatusRunning)
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "mine0001", Status: protocol.StatusStopped})

	_ = a.Send(protocol.TypeBotStatus, protocol.BotState{ID: "theirs01", Status: protocol.StatusStopped})
	_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "theirs01", Source: "install", Line: "falso"})
	_ = a.Send(protocol.TypeBotStatus, protocol.BotState{ID: "mine0001", Status: "bogus"}) // invalid status
	_ = a.Send("whatever", map[string]string{})                                            // unknown type
	_ = a.Send(protocol.TypeBotStatus, protocol.BotState{ID: "mine0001", Status: protocol.StatusRunning})
	waitFor(t, "own status applied", func() bool { return f.botStatus(t, "mine0001") == protocol.StatusRunning })

	if s := f.botStatus(t, "theirs01"); s != protocol.StatusRunning {
		t.Fatalf("foreign status applied: %s", s)
	}
	if l := f.h.InstallLog("theirs01"); len(l) != 0 {
		t.Fatalf("foreign log accepted: %v", l)
	}
}

func TestBotStatusEventBroadcast(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusStopped)
	a := f.connect(t, f.node.ID, f.token, protocol.BotState{ID: "bot00001", Status: protocol.StatusStopped})
	b := f.browser(t)
	_ = a.Send(protocol.TypeBotStatus, protocol.BotState{ID: "bot00001", Status: protocol.StatusFailed})
	ev := b.expect(t, func(e hub.Event) bool { return e.Type == "bot.status" && e.Status == protocol.StatusFailed })
	if ev.BotID != "bot00001" || ev.NodeID != f.node.ID {
		t.Fatalf("event: %+v", ev)
	}
	if s := f.botStatus(t, "bot00001"); s != protocol.StatusFailed {
		t.Fatalf("db: %s", s)
	}
}

func TestBrowserOriginEnforced(t *testing.T) {
	f := setup(t)
	for _, o := range []string{"", "https://evil.test", origin + ".evil.test", "http://painel.test"} {
		req, _ := http.NewRequest(http.MethodGet, f.srv.URL+"/api/ws", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		if o != "" {
			req.Header.Set("Origin", o)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("origin %q: want 403, got %d", o, resp.StatusCode)
		}
	}
	_ = f.browser(t) // exact origin is accepted
}

func TestSlowBrowserDropped(t *testing.T) {
	f := setup(t)
	// a browser that never reads: broadcasting a lot must not block and must close it
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	big := strings.Repeat("x", 32<<10)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5000; i++ {
			f.h.Broadcast(hub.Event{Type: "log", BotID: "bot00001", Log: &protocol.LogLine{Line: big}})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Broadcast blocked on a slow browser")
	}
	// the hub must have closed it: draining ends in an error instead of blocking
	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	for {
		if _, _, err := c.Read(rctx); err != nil {
			if rctx.Err() != nil {
				t.Fatal("slow browser was not disconnected")
			}
			break
		}
	}
}

func TestReplyFromOtherNodeIgnored(t *testing.T) {
	f := setup(t)
	n2, tok2 := f.addNode(t, "vps2")
	a := f.connect(t, f.node.ID, f.token)
	evil := f.connect(t, n2.ID, tok2)
	errc := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		errc <- f.h.Call(ctx, f.node.ID, protocol.TypeStart, protocol.BotRef{BotID: "bot00001"}, nil)
	}()
	env := expectEnv(t, a, protocol.TypeStart)
	_ = evil.Reply(env.ID, nil, "forjado") // another node guessing the request id
	select {
	case err := <-errc:
		t.Fatalf("reply from another node accepted: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = a.Reply(env.ID, nil, "")
	if err := <-errc; err != nil {
		t.Fatalf("real reply: %v", err)
	}
}

func TestLogBurstDropsLinesNotBrowser(t *testing.T) {
	f := setup(t)
	f.addBot(t, "bot00001", f.node.ID, protocol.StatusRunning)
	a := f.connect(t, f.node.ID, f.token)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	sub, _ := json.Marshal(map[string]string{"type": "logs.subscribe", "botId": "bot00001"})
	if err := c.Write(ctx, websocket.MessageText, sub); err != nil {
		t.Fatal(err)
	}
	expectEnv(t, a, protocol.TypeLogsSub)
	// The browser reads nothing while a long replay arrives.
	big := strings.Repeat("x", 8<<10)
	for i := 0; i < 3000; i++ {
		if err := a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: big}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	f.h.Broadcast(hub.Event{Type: "bot.status", BotID: "bot00001", Status: protocol.StatusFailed})
	// Now the browser catches up: it must still be connected, get the status, a marker for
	// the skipped lines, and the lines sent after the burst.
	var sawStatus, sawMarker bool
	sent := false
	rctx, rcancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer rcancel()
	for {
		_, data, err := c.Reader(rctx)
		if err != nil {
			t.Fatalf("browser disconnected (status %v marker %v): %v", sawStatus, sawMarker, err)
		}
		var ev hub.Event
		if b, err := io.ReadAll(data); err != nil || json.Unmarshal(b, &ev) != nil {
			t.Fatal("bad event")
		}
		switch {
		case ev.Type == "bot.status":
			sawStatus = true
		case ev.Type == "log" && strings.Contains(ev.Log.Line, "omitida(s)"):
			sawMarker = true
		case ev.Type == "log" && ev.Log.Line == "fim":
			if !sawStatus || !sawMarker {
				t.Fatalf("status %v marker %v", sawStatus, sawMarker)
			}
			return
		}
		if !sent && sawStatus {
			sent = true
			go func() {
				time.Sleep(300 * time.Millisecond)
				_ = a.Send(protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "bot", Line: "fim"})
			}()
		}
	}
}

func TestDisconnectUpdatesLastSeen(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	old := time.Unix(1600000000, 0)
	if err := f.st.SetNodeLastSeen(f.node.ID, old); err != nil {
		t.Fatal(err)
	}
	a.Close()
	waitFor(t, "offline", func() bool { return !f.h.Online(f.node.ID) })
	waitFor(t, "last_seen", func() bool {
		nodes, _ := f.st.ListNodes()
		return len(nodes) == 1 && time.Since(nodes[0].LastSeen) < time.Minute
	})
}

func TestReplacedConnectionDoesNotTouchLastSeen(t *testing.T) {
	f := setup(t)
	a1 := f.connect(t, f.node.ID, f.token)
	_ = f.connect(t, f.node.ID, f.token)
	for {
		if _, err := a1.Recv(3 * time.Second); err == hubtest.ErrClosed {
			break
		} else if err == hubtest.ErrTimeout {
			t.Fatal("old connection not closed")
		}
	}
	time.Sleep(100 * time.Millisecond) // let the old teardown finish
	old := time.Unix(1600000000, 0)
	if err := f.st.SetNodeLastSeen(f.node.ID, old); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if nodes, _ := f.st.ListNodes(); !nodes[0].LastSeen.Equal(old) {
		t.Fatalf("replaced connection's teardown wrote last_seen: %v", nodes[0].LastSeen)
	}
}

func TestAgentConnectRecordsIP(t *testing.T) {
	f := setup(t)
	f.connect(t, f.node.ID, f.token)
	waitFor(t, "node ip", func() bool {
		n, err := f.st.NodeByTokenHash(auth.HashToken(f.token))
		return err == nil && n.IP == "127.0.0.1"
	})
}
