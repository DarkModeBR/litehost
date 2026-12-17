package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

func staleSetup(t *testing.T) (*Hub, *store.Store, store.Node, string, *httptest.Server) {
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
	if err := st.CreateBot(store.Bot{ID: "bot00001", Name: "b", NodeID: n.ID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: protocol.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	h := New(st, "https://painel.test")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", h.ServeAgent)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return h, st, n, tok, srv
}

// liveConn registers a placeholder for the node's current connection.
func liveConn(h *Hub, nodeID string, gen uint64) *agentConn {
	ctx, cancel := context.WithCancel(context.Background())
	ac := &agentConn{nodeID: nodeID, gen: gen, ctx: ctx, cancel: cancel,
		out: make(chan protocol.Envelope, agentQueue), owned: map[string]ownEntry{}}
	h.mu.Lock()
	h.agents[nodeID] = ac
	h.mu.Unlock()
	return ac
}

func TestStaleConnectionEventsIgnored(t *testing.T) {
	h, st, n, _, _ := staleSetup(t)
	cur := liveConn(h, n.ID, 10)
	defer cur.cancel()
	stale := &agentConn{nodeID: n.ID, gen: 9, owned: map[string]ownEntry{}}
	env, _ := protocol.NewEnvelope("", protocol.TypeBotStatus, protocol.BotState{ID: "bot00001", Status: protocol.StatusFailed})
	h.onBotStatus(stale, env)
	if b, _ := st.GetBot("bot00001"); b.Status != protocol.StatusRunning {
		t.Fatalf("replaced connection changed the status: %s", b.Status)
	}
	env, _ = protocol.NewEnvelope("", protocol.TypeLog, protocol.LogLine{BotID: "bot00001", Source: "install", Line: "velho"})
	h.onLog(stale, env)
	if l := h.InstallLog("bot00001"); len(l) != 0 {
		t.Fatalf("replaced connection's log kept: %+v", l)
	}
	// The current connection is still heard.
	env, _ = protocol.NewEnvelope("", protocol.TypeBotStatus, protocol.BotState{ID: "bot00001", Status: protocol.StatusFailed})
	h.onBotStatus(cur, env)
	if b, _ := st.GetBot("bot00001"); b.Status != protocol.StatusFailed {
		t.Fatalf("current connection ignored: %s", b.Status)
	}
}

func TestOlderConnectionRefusedBeforeReconcile(t *testing.T) {
	h, st, n, tok, srv := staleSetup(t)
	// A connection accepted later than the one we are about to dial is already live.
	newer := liveConn(h, n.ID, 1<<60)
	defer newer.cancel()
	a, _, err := hubtest.Dial(srv.URL+"/api/agent/ws", tok)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Hello(protocol.Hello{Bots: []protocol.BotState{{ID: "bot00001", Status: protocol.StatusStopped}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Recv(3 * time.Second); err != hubtest.ErrClosed {
		t.Fatalf("older connection not refused: %v", err)
	}
	if b, _ := st.GetBot("bot00001"); b.Status != protocol.StatusRunning {
		t.Fatalf("older connection's hello reconciled: %s", b.Status)
	}
}
