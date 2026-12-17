package sites_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/sites"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

type fixture struct {
	st    *store.Store
	h     *hub.Hub
	reg   *sites.Registry
	srv   *httptest.Server
	panel atomic.Int32 // requests that reached the panel's own handler
	seen  chan *http.Request
}

// setup serves, like the real panel, the agent endpoints and a stand-in for the panel's own
// handler behind sites.Handler on one server.
func setup(t *testing.T) *fixture {
	t.Helper()
	return setupWith(t, sites.Options{})
}

func setupWith(t *testing.T, opts sites.Options) *fixture {
	t.Helper()
	f := &fixture{st: newStore(t), seen: make(chan *http.Request, 16)}
	f.h = hub.New(f.st, "http://"+domain)
	var err error
	if f.reg, err = sites.NewRegistry(f.st); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", f.h.ServeAgent)
	mux.HandleFunc("GET /api/agent/tunnel/{id}", f.h.ServeTunnel)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.panel.Add(1)
		f.seen <- r
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		io.WriteString(w, "painel")
	})
	f.srv = httptest.NewServer(sites.HandlerWith(domain, f.reg, f.h, mux, opts))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) node(t *testing.T, name string) (store.Node, string) {
	t.Helper()
	tok, hash := auth.NewToken()
	n, err := f.st.CreateNode(name, hash, false)
	if err != nil {
		t.Fatal(err)
	}
	return n, tok
}

// tcpAgent connects a fake agent for the node that serves tcp tunnels like the real one: it
// dials the tunnel back and bridges it to 127.0.0.1:<port> with websocket.NetConn.
func (f *fixture) tcpAgent(t *testing.T, n store.Node, token string, tunnels *atomic.Int32) {
	t.Helper()
	a, _, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type != protocol.TypeTunnelOpen {
			return struct{}{}, nil
		}
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil || req.Kind != protocol.TunnelTCP {
			return nil, errors.New("tipo de túnel desconhecido")
		}
		var args protocol.TCPArgs
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return nil, err
		}
		if tunnels != nil {
			tunnels.Add(1)
		}
		go func() {
			ws, _, err := hubtest.DialTunnel(f.srv.URL, req.TunnelID, token)
			if err != nil {
				return
			}
			tcp, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(args.Port), 2*time.Second)
			if err != nil {
				_ = tunnel.CloseErr(ws, "O bot não está aceitando conexões na porta "+strconv.Itoa(args.Port)+".")
				return
			}
			nc := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
			done := make(chan struct{}, 2)
			go func() { io.Copy(tcp, nc); tcp.Close(); done <- struct{}{} }()
			go func() { io.Copy(nc, tcp); ws.Close(websocket.StatusNormalClosure, ""); done <- struct{}{} }()
			<-done
			<-done
		}()
		return struct{}{}, nil
	})
	if err := a.Hello(protocol.Hello{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !f.h.Online(n.ID) {
		if time.Now().After(deadline) {
			t.Fatal("agent never came online")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// client sends every request to the test server, whatever host the URL names.
func (f *fixture) client() *http.Client {
	addr := f.srv.Listener.Addr().String()
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (f *fixture) get(t *testing.T, url string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := f.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// botServer is the bot's own web server: it echoes what it got and serves a WebSocket echo.
func botServer(t *testing.T, got chan<- *http.Request) (*httptest.Server, int) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(1 << 20)
		for {
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if err := c.Write(r.Context(), typ, append([]byte("eco:"), msg...)); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- r
		w.Header().Set("X-Bot", "sim")
		w.Header().Add("Set-Cookie", "sessao_do_bot=1; Path=/")
		fmt.Fprintf(w, "ola %s %d", r.URL.RequestURI(), len(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	return srv, port
}

func TestProxyRoutesBySubdomain(t *testing.T) {
	f := setup(t)
	n1, tok1 := f.node(t, "vps1")
	var tunnels1 atomic.Int32
	f.tcpAgent(t, n1, tok1, &tunnels1)
	got := make(chan *http.Request, 16)
	_, port := botServer(t, got)
	addBot(t, f.st, "bot00001", n1.ID, store.Site{Enabled: true, Slug: "meubot", Port: port})

	res, body := f.get(t, "http://meubot."+domain+"/painel/x?y=1", map[string]string{
		"Cookie":          "a=1; " + auth.SessionCookie + "=segredo; b=2; " + auth.DevSessionCookie + "=outro",
		"X-Forwarded-For": "6.6.6.6", // a client can't forge its address
	})
	if res.StatusCode != 200 || body != "ola /painel/x?y=1 0" {
		t.Fatalf("GET %d %q", res.StatusCode, body)
	}
	if res.Header.Get("X-Bot") != "sim" || !strings.HasPrefix(res.Header.Get("Set-Cookie"), "sessao_do_bot=1") {
		t.Fatalf("the bot's own headers were not kept: %v", res.Header)
	}
	if res.Header.Get("Content-Security-Policy") != "" {
		t.Fatalf("panel CSP on a bot response: %q", res.Header.Get("Content-Security-Policy"))
	}
	r := <-got
	if r.Host != "meubot."+domain || r.Header.Get("X-Forwarded-Host") != "meubot."+domain ||
		r.Header.Get("X-Forwarded-Proto") != "http" || r.Header.Get("X-Forwarded-For") != "127.0.0.1" {
		t.Fatalf("forwarded headers: host %q %v", r.Host, r.Header)
	}
	if c := r.Header.Get("Cookie"); strings.Contains(c, "lh_session") || c != "a=1; b=2" {
		t.Fatalf("cookies the bot got: %q", c)
	}
	if f.panel.Load() != 0 {
		t.Fatal("a site request reached the panel")
	}

	// A big body goes up and the answer comes back through the same tunnel.
	big := bytes.Repeat([]byte("x"), 300<<10)
	req, _ := http.NewRequest("POST", "http://meubot."+domain+":8080/up", bytes.NewReader(big))
	pres, err := f.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := io.ReadAll(pres.Body)
	pres.Body.Close()
	if string(pb) != fmt.Sprintf("ola /up %d", len(big)) {
		t.Fatalf("POST %q", pb)
	}
	<-got

	// A WebSocket upgrade (socket.io and friends) works end to end.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://meubot."+domain+"/ws", &websocket.DialOptions{HTTPClient: f.client()})
	if err != nil {
		t.Fatalf("websocket through the proxy: %v", err)
	}
	ws.SetReadLimit(1 << 20)
	for _, m := range []string{"oi", strings.Repeat("z", 100<<10), "tchau"} {
		if err := ws.Write(ctx, websocket.MessageText, []byte(m)); err != nil {
			t.Fatal(err)
		}
		_, back, err := ws.Read(ctx)
		if err != nil || string(back) != "eco:"+m {
			t.Fatalf("echo of %d bytes: %d bytes, %v", len(m), len(back), err)
		}
	}
	ws.Close(websocket.StatusNormalClosure, "")

	// After a move the site follows the bot: the proxy dials the new machine.
	n2, tok2 := f.node(t, "vps2")
	var tunnels2 atomic.Int32
	f.tcpAgent(t, n2, tok2, &tunnels2)
	if err := f.st.SetBotNode("bot00001", n2.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	before := tunnels1.Load()
	if res, body := f.get(t, "http://meubot."+domain+"/depois", nil); res.StatusCode != 200 || body != "ola /depois 0" {
		t.Fatalf("after move %d %q", res.StatusCode, body)
	}
	<-got
	if tunnels2.Load() == 0 || tunnels1.Load() != before {
		t.Fatalf("after the move: %d tunnels to the old machine, %d to the new", tunnels1.Load()-before, tunnels2.Load())
	}
}

func TestProxyBotOfflineReturns502Page(t *testing.T) {
	f := setup(t)
	n1, tok1 := f.node(t, "vps1")
	f.tcpAgent(t, n1, tok1, nil)
	n2, _ := f.node(t, "vps2") // never connects

	// A port nobody listens on: the agent can't reach the bot.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().(*net.TCPAddr).Port
	l.Close()
	addBot(t, f.st, "bot00001", n1.ID, store.Site{Enabled: true, Slug: "parado", Port: closed})
	addBot(t, f.st, "bot00002", n2.ID, store.Site{Enabled: true, Slug: "semmaquina", Port: 3000})
	addBot(t, f.st, "bot00003", n1.ID, store.Site{Enabled: false, Slug: "desligado", Port: 3001})

	check := func(host string, code int, want string) {
		t.Helper()
		res, body := f.get(t, "http://"+host+"/", nil)
		if res.StatusCode != code {
			t.Fatalf("%s: %d %q", host, res.StatusCode, body)
		}
		if ct := res.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("%s: content type %q", host, ct)
		}
		if !strings.Contains(body, want) || !strings.Contains(body, `lang="pt-BR"`) || !strings.Contains(body, "#0a0a0a") {
			t.Fatalf("%s: page %q", host, body)
		}
		for _, ext := range []string{"src=", "href=", "@import", "url("} {
			if strings.Contains(body, ext) {
				t.Fatalf("%s: page loads an external asset (%s)", host, ext)
			}
		}
	}
	check("parado."+domain, http.StatusBadGateway, "não está respondendo")
	check("semmaquina."+domain, http.StatusBadGateway, "não está respondendo")
	check("desligado."+domain, http.StatusNotFound, "Site não encontrado")
	check("nenhum."+domain, http.StatusNotFound, "Site não encontrado")
	check("a.b."+domain, http.StatusNotFound, "Site não encontrado")
	check("PARADO."+domain+".", http.StatusBadGateway, "não está respondendo") // a trailing dot is the same name
	if f.panel.Load() != 0 {
		t.Fatal("a site request reached the panel")
	}
}

func TestPanelHostUnaffected(t *testing.T) {
	f := setup(t)
	n1, tok1 := f.node(t, "vps1")
	f.tcpAgent(t, n1, tok1, nil)
	got := make(chan *http.Request, 4)
	_, port := botServer(t, got)
	addBot(t, f.st, "bot00001", n1.ID, store.Site{Enabled: true, Slug: "meubot", Port: port})

	for _, host := range []string{domain, strings.ToUpper(domain), domain + ".", domain + ":443", "127.0.0.1:8080", "outro.test", "meubot.outro.test"} {
		res, body := f.get(t, "http://"+host+"/api/me", map[string]string{"Cookie": auth.SessionCookie + "=segredo"})
		if res.StatusCode != 200 || body != "painel" {
			t.Fatalf("%s: %d %q", host, res.StatusCode, body)
		}
		r := <-f.seen
		if c, err := r.Cookie(auth.SessionCookie); err != nil || c.Value != "segredo" {
			t.Fatalf("%s: the panel lost its own cookie", host)
		}
		if res.Header.Get("Content-Security-Policy") == "" {
			t.Fatalf("%s: panel response without its CSP", host)
		}
	}
	select {
	case <-got:
		t.Fatal("a panel request reached the bot")
	default:
	}
}

// holdServer is a bot server whose /hold requests wait for release; it reports each arrival.
func holdServer(t *testing.T, name string, arrived chan<- string, release <-chan struct{}) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			arrived <- name
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		io.WriteString(w, name)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

func TestProxyTimesOutSilentBot(t *testing.T) {
	f := setupWith(t, sites.Options{ResponseHeaderTimeout: 300 * time.Millisecond})
	n, tok := f.node(t, "vps1")
	f.tcpAgent(t, n, tok, nil)
	// A bot that accepts connections and never answers.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	addBot(t, f.st, "bot00001", n.ID, store.Site{Enabled: true, Slug: "mudo", Port: l.Addr().(*net.TCPAddr).Port})
	start := time.Now()
	res, body := f.get(t, "http://mudo."+domain+"/", nil)
	if res.StatusCode != http.StatusGatewayTimeout || !strings.Contains(body, "demorou demais") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestProxySiteBusy(t *testing.T) {
	f := setupWith(t, sites.Options{MaxConns: 2, SlotWait: 300 * time.Millisecond})
	n, tok := f.node(t, "vps1")
	f.tcpAgent(t, n, tok, nil)
	arrived, release := make(chan string, 8), make(chan struct{})
	port := holdServer(t, "bot", arrived, release)
	addBot(t, f.st, "bot00001", n.ID, store.Site{Enabled: true, Slug: "cheio", Port: port})

	done := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			res, _ := f.get(t, "http://cheio."+domain+"/hold", nil)
			done <- res.StatusCode
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("the bot did not get both requests")
		}
	}
	// Both connections of the site are taken: the next request waits SlotWait, then fails.
	start := time.Now()
	res, body := f.get(t, "http://cheio."+domain+"/", nil)
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "Site sobrecarregado, tente de novo.") ||
		res.Header.Get("Retry-After") == "" {
		t.Fatalf("busy: %d %q", res.StatusCode, body)
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 5*time.Second {
		t.Fatalf("waited %v", d)
	}
	close(release)
	for i := 0; i < 2; i++ {
		if code := <-done; code != 200 {
			t.Fatalf("held request %d", code)
		}
	}
	if res, body := f.get(t, "http://cheio."+domain+"/", nil); res.StatusCode != 200 || body != "bot" {
		t.Fatalf("after: %d %q", res.StatusCode, body)
	}
}

func TestProxyCapsUpgradedWebSockets(t *testing.T) {
	f := setupWith(t, sites.Options{MaxConns: 2, SlotWait: 300 * time.Millisecond})
	n, tok := f.node(t, "vps1")
	f.tcpAgent(t, n, tok, nil)
	got := make(chan *http.Request, 16)
	_, port := botServer(t, got)
	addBot(t, f.st, "bot00001", n.ID, store.Site{Enabled: true, Slug: "ws", Port: port})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dial := func() (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws://ws."+domain+"/ws", &websocket.DialOptions{HTTPClient: f.client()})
	}
	var open []*websocket.Conn
	for i := 0; i < 2; i++ {
		c, _, err := dial()
		if err != nil {
			t.Fatalf("ws %d: %v", i, err)
		}
		open = append(open, c)
	}
	// Upgraded connections still count: the third waits, then gets the busy page.
	if c, res, err := dial(); err == nil || res == nil || res.StatusCode != http.StatusServiceUnavailable {
		if c != nil {
			c.CloseNow()
		}
		t.Fatalf("third websocket: %v %v", res, err)
	}
	// Closing one gives its slot back.
	open[0].Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, _, err := dial()
		if err == nil {
			c.Close(websocket.StatusNormalClosure, "")
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot never came back: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	open[1].Close(websocket.StatusNormalClosure, "")
}

// TestStaleRouteNeverReused: a connection to a site's old place, still busy when the slug
// moved to another bot, must not serve a request once it goes back to the pool.
func TestStaleRouteNeverReused(t *testing.T) {
	f := setup(t)
	n1, tok1 := f.node(t, "vps1")
	f.tcpAgent(t, n1, tok1, nil)
	n2, tok2 := f.node(t, "vps2")
	f.tcpAgent(t, n2, tok2, nil)
	arrived, release := make(chan string, 8), make(chan struct{})
	portA := holdServer(t, "A", arrived, release)
	portB := holdServer(t, "B", arrived, nil)
	addBot(t, f.st, "bot0000a", n1.ID, store.Site{Enabled: true, Slug: "foo", Port: portA})
	addBot(t, f.st, "bot0000b", n2.ID, store.Site{})

	first := make(chan string, 1)
	go func() {
		_, body := f.get(t, "http://foo."+domain+"/hold", nil)
		first <- body
	}()
	if who := <-arrived; who != "A" {
		t.Fatalf("arrived %s", who)
	}
	// The slug goes to bot B while A's connection is still busy.
	if err := f.st.SetBotSite("bot0000a", store.Site{}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetBotSite("bot0000b", store.Site{Enabled: true, Slug: "foo", Port: portB}); err != nil {
		t.Fatal(err)
	}
	if _, body := f.get(t, "http://foo."+domain+"/", nil); body != "B" {
		t.Fatalf("after the switch: %q", body)
	}
	close(release)
	if body := <-first; body != "A" {
		t.Fatalf("held request %q", body)
	}
	for i := 0; i < 3; i++ {
		if _, body := f.get(t, "http://foo."+domain+"/", nil); body != "B" {
			t.Fatalf("request %d after A's connection went back to the pool reached %q", i, body)
		}
	}
}
