package hub_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// tunnelRequests makes the fake agent answer tunnel.open with {} and hand each request to
// the returned channel (without dialing).
func tunnelRequests(t *testing.T, a *hubtest.Agent) <-chan protocol.TunnelOpenReq {
	t.Helper()
	ch := make(chan protocol.TunnelOpenReq, 8)
	a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type != protocol.TypeTunnelOpen {
			return struct{}{}, nil
		}
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		ch <- req
		return struct{}{}, nil
	})
	return ch
}

type openResult struct {
	c   *websocket.Conn
	err error
}

func (f *fixture) openAsync(nodeID string, req protocol.TunnelOpenReq) <-chan openResult {
	ch := make(chan openResult, 1)
	go func() {
		c, err := f.h.OpenTunnel(context.Background(), nodeID, req)
		ch <- openResult{c, err}
	}()
	return ch
}

func nextReq(t *testing.T, ch <-chan protocol.TunnelOpenReq) protocol.TunnelOpenReq {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("agent got no tunnel.open")
		return protocol.TunnelOpenReq{}
	}
}

func waitOpen(t *testing.T, ch <-chan openResult) openResult {
	t.Helper()
	select {
	case r := <-ch:
		if r.c != nil {
			t.Cleanup(func() { _ = r.c.CloseNow() })
		}
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("OpenTunnel did not return")
		return openResult{}
	}
}

func dialTunnel(t *testing.T, f *fixture, id, token string) (*websocket.Conn, int) {
	t.Helper()
	c, resp, err := hubtest.DialTunnel(f.srv.URL, id, token)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		return nil, code
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c, http.StatusSwitchingProtocols
}

func TestOpenTunnelRoundTrip(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	reqs := tunnelRequests(t, a)
	res := f.openAsync(f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelArchive, BotID: "abcd1234",
		Args: []byte(`{"x":1}`)})
	req := nextReq(t, reqs)
	if !protocol.ValidTunnelID(req.TunnelID) || req.Kind != protocol.TunnelArchive || req.BotID != "abcd1234" ||
		string(req.Args) != `{"x":1}` {
		t.Fatalf("request: %+v", req)
	}
	ac, code := dialTunnel(t, f, req.TunnelID, f.token)
	if ac == nil {
		t.Fatalf("agent dial refused: %d", code)
	}
	r := waitOpen(t, res)
	if r.err != nil {
		t.Fatal(r.err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	agentDone := make(chan error, 1)
	go func() { // agent: read "ping", answer "pong", end OK
		buf := make([]byte, 4)
		if _, err := io.ReadFull(tunnel.NewReader(ctx, ac), buf); err != nil {
			agentDone <- err
			return
		}
		if string(buf) != "ping" {
			agentDone <- errors.New("agent read " + string(buf))
			return
		}
		if _, err := tunnel.NewWriter(ctx, ac).Write([]byte("pong")); err != nil {
			agentDone <- err
			return
		}
		agentDone <- tunnel.CloseOK(ac)
	}()
	if _, err := tunnel.NewWriter(ctx, r.c).Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(tunnel.NewReader(ctx, r.c))
	if err != nil || string(got) != "pong" {
		t.Fatalf("panel read %q, %v", got, err)
	}
	if err := <-agentDone; err != nil {
		t.Fatal(err)
	}
	if n := f.h.PendingTunnels(); n != 0 {
		t.Fatalf("pending tunnels = %d", n)
	}
}

func TestServeTunnelRejectsOtherNode(t *testing.T) {
	f := setup(t)
	nodeB, tokB := f.addNode(t, "vps2")
	a := f.connect(t, f.node.ID, f.token)
	f.connect(t, nodeB.ID, tokB)
	reqs := tunnelRequests(t, a)
	res := f.openAsync(f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelStoreGet})
	req := nextReq(t, reqs)

	if c, code := dialTunnel(t, f, req.TunnelID, tokB); c != nil || code != http.StatusNotFound {
		t.Fatalf("other node's token: conn=%v code=%d", c != nil, code)
	}
	if c, code := dialTunnel(t, f, req.TunnelID, "token-errado"); c != nil || code != http.StatusUnauthorized {
		t.Fatalf("bad token: conn=%v code=%d", c != nil, code)
	}
	if n := f.h.PendingTunnels(); n != 1 {
		t.Fatalf("tunnel must still be pending, got %d", n)
	}
	if c, code := dialTunnel(t, f, req.TunnelID, f.token); c == nil {
		t.Fatalf("owner refused after a foreign attempt: %d", code)
	}
	if r := waitOpen(t, res); r.err != nil {
		t.Fatal(r.err)
	}
}

func TestOpenTunnelTimesOut(t *testing.T) {
	f := setup(t)
	f.h.SetTunnelTimeout(300 * time.Millisecond)
	a := f.connect(t, f.node.ID, f.token)
	reqs := tunnelRequests(t, a)
	start := time.Now()
	res := f.openAsync(f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelArchive})
	req := nextReq(t, reqs)
	r := waitOpen(t, res)
	if !errors.Is(r.err, hub.ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", r.err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if n := f.h.PendingTunnels(); n != 0 {
		t.Fatalf("pending tunnels = %d", n)
	}
	if c, code := dialTunnel(t, f, req.TunnelID, f.token); c != nil || code != http.StatusNotFound {
		t.Fatalf("late dial: conn=%v code=%d", c != nil, code)
	}
}

func TestServeTunnelSingleUse(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	reqs := tunnelRequests(t, a)
	res := f.openAsync(f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelFileGet})
	req := nextReq(t, reqs)
	if c, code := dialTunnel(t, f, req.TunnelID, f.token); c == nil {
		t.Fatalf("first dial refused: %d", code)
	}
	if r := waitOpen(t, res); r.err != nil {
		t.Fatal(r.err)
	}
	if c, code := dialTunnel(t, f, req.TunnelID, f.token); c != nil || code != http.StatusNotFound {
		t.Fatalf("second dial: conn=%v code=%d", c != nil, code)
	}
}

func TestServeTunnelUnknownID(t *testing.T) {
	f := setup(t)
	for _, id := range []string{protocol.NewTunnelID(), "nao-hex", "ABCDEF0123456789ABCDEF0123456789"} {
		if c, code := dialTunnel(t, f, id, f.token); c != nil || code != http.StatusNotFound {
			t.Fatalf("%q: conn=%v code=%d", id, c != nil, code)
		}
	}
}

func TestOpenTunnelAgentErrorAndOffline(t *testing.T) {
	f := setup(t)
	if _, err := f.h.OpenTunnel(context.Background(), f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelTCP}); !errors.Is(err, hub.ErrNodeOffline) {
		t.Fatalf("offline: %v", err)
	}
	a := f.connect(t, f.node.ID, f.token)
	a.Handle(func(env protocol.Envelope) (any, error) {
		return nil, errors.New("tipo de túnel desconhecido")
	})
	_, err := f.h.OpenTunnel(context.Background(), f.node.ID, protocol.TunnelOpenReq{Kind: "x"})
	if err == nil || err.Error() != "tipo de túnel desconhecido" {
		t.Fatalf("agent error: %v", err)
	}
	if n := f.h.PendingTunnels(); n != 0 {
		t.Fatalf("pending tunnels = %d", n)
	}
}

// The agent dials right after its reply; the dial is accepted even if it wins the race.
func TestOpenTunnelAgentDialsBeforeReply(t *testing.T) {
	f := setup(t)
	a := f.connect(t, f.node.ID, f.token)
	dialed := make(chan *websocket.Conn, 1)
	a.Handle(func(env protocol.Envelope) (any, error) {
		var req protocol.TunnelOpenReq
		_ = env.Decode(&req)
		c, _, err := hubtest.DialTunnel(f.srv.URL, req.TunnelID, f.token)
		if err != nil {
			return nil, err
		}
		dialed <- c
		return struct{}{}, nil
	})
	c, err := f.h.OpenTunnel(context.Background(), f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelArchive})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.CloseNow()
	_ = (<-dialed).CloseNow()
}
