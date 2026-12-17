package agent

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/sites"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

// TestSiteEndToEnd: a visitor's GET and WebSocket go through the real panel proxy
// (sites.Handler, hub tunnels) and the real agent bridge (tcp kind) to the bot's server.
func TestSiteEndToEnd(t *testing.T) {
	const domain = "litehost.example.test"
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
	h := hub.New(st, "https://"+domain)
	reg, err := sites.NewRegistry(st)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", h.ServeAgent)
	mux.HandleFunc("GET /api/agent/tunnel/{id}", h.ServeTunnel)
	panel := httptest.NewServer(sites.Handler(domain, reg, h, mux))
	t.Cleanup(panel.Close)

	// The bot's own server: a page and a WebSocket echo.
	botMux := http.NewServeMux()
	botMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "pagina do bot %s via %s", r.URL.Path, r.Header.Get("X-Forwarded-Host"))
	})
	botMux.HandleFunc("/socket.io/", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if c.Write(r.Context(), typ, append([]byte("eco:"), msg...)) != nil {
				return
			}
		}
	})
	bot := httptest.NewServer(botMux)
	t.Cleanup(bot.Close)
	port := bot.Listener.Addr().(*net.TCPAddr).Port

	if err := st.CreateBot(store.Bot{ID: "abcd1234", Name: "bot", NodeID: n.ID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: protocol.StatusRunning,
		Site: store.Site{Enabled: true, Slug: "meubot", Port: port}}); err != nil {
		t.Fatal(err)
	}

	c := &Client{PanelURL: panel.URL, Token: tok, Version: "t1", Ops: &fakeOps{},
		HelloInfo: func() protocol.Hello { return protocol.Hello{Hostname: "h"} }}
	c.serveTCP(func(id string) (int, bool) { return port, id == "abcd1234" })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for !h.Online(n.ID) {
		if time.Now().After(deadline) {
			t.Fatal("agent never came online")
		}
		time.Sleep(10 * time.Millisecond)
	}

	addr := panel.Listener.Addr().String()
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}}}
	for i := 0; i < 3; i++ { // the second and third may reuse the pooled tunnel
		res, err := client.Get("http://meubot." + domain + "/inicio")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || string(b) != "pagina do bot /inicio via meubot."+domain {
			t.Fatalf("GET %d %q", res.StatusCode, b)
		}
	}

	wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wcancel()
	ws, _, err := websocket.Dial(wctx, "ws://meubot."+domain+"/socket.io/?EIO=4&transport=websocket",
		&websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	defer ws.CloseNow()
	for _, m := range []string{"40", strings.Repeat("y", 20000), `42["msg","oi"]`} {
		if err := ws.Write(wctx, websocket.MessageText, []byte(m)); err != nil {
			t.Fatal(err)
		}
		_, back, err := ws.Read(wctx)
		if err != nil || string(back) != "eco:"+m {
			t.Fatalf("echo: %d bytes, %v", len(back), err)
		}
	}
	if err := ws.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatalf("close: %v", err)
	}

	// The bot stops listening: the visitor gets the 502 page.
	bot.Close()
	client.CloseIdleConnections()
	res, err := client.Get("http://meubot." + domain + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(string(b), "não está respondendo") {
		t.Fatalf("bot down: %d %q", res.StatusCode, b)
	}
}
