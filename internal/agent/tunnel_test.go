package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

type dialedTunnel struct {
	id   string
	auth string
	conn *websocket.Conn
}

// tunnelPanel is testPanel plus the tunnel endpoint; every dial is accepted and handed over.
func tunnelPanel(t *testing.T) (*httptest.Server, chan *websocket.Conn, chan dialedTunnel) {
	t.Helper()
	conns := make(chan *websocket.Conn, 8)
	tuns := make(chan dialedTunnel, 128)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conns <- c
		<-r.Context().Done()
	})
	mux.HandleFunc("GET /api/agent/tunnel/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		tuns <- dialedTunnel{id: r.PathValue("id"), auth: r.Header.Get("Authorization"), conn: c}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, conns, tuns
}

func startTunnelClient(t *testing.T, url string, setup func(c *Client)) {
	t.Helper()
	ops := &fakeOps{}
	c := &Client{PanelURL: url, Token: "tok", Version: "t1", Ops: ops,
		HelloInfo: func() protocol.Hello { return protocol.Hello{Hostname: "h"} }}
	setup(c)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func openTunnel(t *testing.T, c *websocket.Conn, cmdID, kind string) string {
	t.Helper()
	id := protocol.NewTunnelID()
	b, _ := json.Marshal(protocol.TunnelOpenReq{TunnelID: id, Kind: kind, BotID: "abcd1234"})
	sendCmd(t, c, cmdID, protocol.TypeTunnelOpen, string(b))
	return id
}

func nextTunnel(t *testing.T, ch chan dialedTunnel) dialedTunnel {
	t.Helper()
	select {
	case d := <-ch:
		t.Cleanup(func() { _ = d.conn.CloseNow() })
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not dial the tunnel")
		return dialedTunnel{}
	}
}

func TestClientRunsTunnelHandler(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	var mu sync.Mutex
	var seen []protocol.TunnelOpenReq
	startTunnelClient(t, srv.URL, func(c *Client) {
		c.HandleTunnel("echo", func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
			mu.Lock()
			seen = append(seen, req)
			mu.Unlock()
			buf := make([]byte, 5)
			if _, err := io.ReadFull(tunnel.NewReader(ctx, conn), buf); err != nil {
				return err
			}
			_, err := tunnel.NewWriter(ctx, conn).Write(buf)
			return err
		})
		c.HandleTunnel("fail", func(context.Context, protocol.TunnelOpenReq, *websocket.Conn) error {
			return errors.New("disco cheio")
		})
		c.HandleTunnel("panic", func(context.Context, protocol.TunnelOpenReq, *websocket.Conn) error {
			panic("boom")
		})
	})
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello

	id := openTunnel(t, pc, "1", "echo")
	if e := readEnv(t, pc); e.ID != "1" || e.Type != protocol.TypeReply || e.Error != "" {
		t.Fatalf("reply: %+v", e)
	}
	d := nextTunnel(t, tuns)
	if d.id != id || d.auth != "Bearer tok" {
		t.Fatalf("dial: id=%q auth=%q", d.id, d.auth)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := tunnel.NewWriter(ctx, d.conn).Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(tunnel.NewReader(ctx, d.conn))
	if err != nil || string(got) != "hello" {
		t.Fatalf("echo: %q, %v", got, err)
	}
	mu.Lock()
	if len(seen) != 1 || seen[0].TunnelID != id || seen[0].BotID != "abcd1234" || seen[0].Kind != "echo" {
		t.Fatalf("handler req: %+v", seen)
	}
	mu.Unlock()

	openTunnel(t, pc, "2", "fail")
	if e := readEnv(t, pc); e.ID != "2" || e.Error != "" {
		t.Fatalf("reply: %+v", e)
	}
	d = nextTunnel(t, tuns)
	_, err = io.ReadAll(tunnel.NewReader(ctx, d.conn))
	var re *tunnel.RemoteError
	if !errors.As(err, &re) || re.Reason != "disco cheio" {
		t.Fatalf("want RemoteError disco cheio, got %#v", err)
	}

	openTunnel(t, pc, "3", "panic")
	readEnv(t, pc)
	d = nextTunnel(t, tuns)
	_, err = io.ReadAll(tunnel.NewReader(ctx, d.conn))
	if !errors.As(err, &re) || re.Reason != "erro interno no agente" {
		t.Fatalf("panic: got %#v", err)
	}
}

func TestUnknownTunnelKindRejected(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	startTunnelClient(t, srv.URL, func(c *Client) {
		c.HandleTunnel("echo", func(context.Context, protocol.TunnelOpenReq, *websocket.Conn) error { return nil })
	})
	pc := nextConn(t, conns)
	readEnv(t, pc)
	openTunnel(t, pc, "3", "shell")
	if e := readEnv(t, pc); e.ID != "3" || e.Error != "tipo de túnel desconhecido" {
		t.Fatalf("reply: %+v", e)
	}
	// a malformed id is refused before anything is dialed
	sendCmd(t, pc, "4", protocol.TypeTunnelOpen, `{"tunnelId":"../../ws","kind":"echo"}`)
	if e := readEnv(t, pc); e.ID != "4" || e.Error == "" {
		t.Fatalf("reply: %+v", e)
	}
	select {
	case d := <-tuns:
		t.Fatalf("unexpected dial %q", d.id)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTunnelWorksWithoutOps(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	c := &Client{PanelURL: srv.URL, Token: "tok", Version: "t1"}
	c.HandleTunnel("ok", func(context.Context, protocol.TunnelOpenReq, *websocket.Conn) error { return nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	pc := nextConn(t, conns)
	readEnv(t, pc)
	openTunnel(t, pc, "5", "ok")
	if e := readEnv(t, pc); e.Error != "" {
		t.Fatalf("reply: %+v", e)
	}
	d := nextTunnel(t, tuns)
	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	if _, err := io.ReadAll(tunnel.NewReader(rctx, d.conn)); err != nil {
		t.Fatalf("want normal close, got %v", err)
	}
}

func TestTunnelConcurrencyLimit(t *testing.T) {
	srv, conns, tuns := tunnelPanel(t)
	release := make(chan struct{})
	startTunnelClient(t, srv.URL, func(c *Client) {
		c.HandleTunnel("hold", func(ctx context.Context, _ protocol.TunnelOpenReq, _ *websocket.Conn) error {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		})
	})
	defer close(release)
	pc := nextConn(t, conns)
	readEnv(t, pc)
	for i := 0; i < maxTunnels; i++ {
		openTunnel(t, pc, "h", "hold")
		readEnv(t, pc)
	}
	for i := 0; i < maxTunnels; i++ {
		nextTunnel(t, tuns)
	}
	openTunnel(t, pc, "x", "hold")
	readEnv(t, pc)
	d := nextTunnel(t, tuns)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := io.ReadAll(tunnel.NewReader(ctx, d.conn))
	var re *tunnel.RemoteError
	if !errors.As(err, &re) || !strings.Contains(re.Reason, "muitas conexões") {
		t.Fatalf("want 'muitas conexões', got %#v", err)
	}
}
