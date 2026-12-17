// Package hubtest provides a fake LiteHost agent for tests of the panel hub and API.
package hubtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

// Agent is a fake agent connected to the panel over WebSocket.
//
// A background goroutine reads every envelope the panel sends; Recv/Expect consume them.
// If a handler is set with Handle, commands are answered automatically (and still queued).
type Agent struct {
	Conn *websocket.Conn

	ctx    context.Context
	cancel context.CancelFunc
	in     chan protocol.Envelope
	wmu    sync.Mutex

	hmu     sync.Mutex
	handler func(protocol.Envelope) (any, error)
}

// Dial connects to the panel's agent endpoint. url may be http(s):// or ws(s)://.
// On an HTTP-level refusal the response is returned with the error.
func Dial(url, token string) (*Agent, *http.Response, error) {
	if strings.HasPrefix(url, "http") {
		url = "ws" + strings.TrimPrefix(url, "http")
	}
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	c, resp, err := websocket.Dial(dctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		return nil, resp, err
	}
	c.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{Conn: c, ctx: ctx, cancel: cancel, in: make(chan protocol.Envelope, 1024)}
	go a.read()
	return a, resp, nil
}

// DialTunnel dials the panel's tunnel endpoint for tunnelID as the agent owning token.
// panelURL is the panel's base http(s):// URL. On an HTTP-level refusal the response is
// returned with the error.
func DialTunnel(panelURL, tunnelID, token string) (*websocket.Conn, *http.Response, error) {
	u := "ws" + strings.TrimPrefix(panelURL, "http") + "/api/agent/tunnel/" + tunnelID
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	return websocket.Dial(dctx, u, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
}

func (a *Agent) read() {
	defer close(a.in)
	for {
		_, data, err := a.Conn.Read(a.ctx)
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		a.hmu.Lock()
		h := a.handler
		a.hmu.Unlock()
		if h != nil && env.ID != "" {
			p, herr := h(env)
			msg := ""
			if herr != nil {
				msg = herr.Error()
			}
			_ = a.Reply(env.ID, p, msg)
		}
		select {
		case a.in <- env:
		default: // test isn't consuming; drop
		}
	}
}

// Handle installs an auto-responder for requests carrying an ID.
func (a *Agent) Handle(fn func(protocol.Envelope) (any, error)) {
	a.hmu.Lock()
	a.handler = fn
	a.hmu.Unlock()
}

func (a *Agent) write(env protocol.Envelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	wctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	return a.Conn.Write(wctx, websocket.MessageText, b)
}

// Hello sends the hello frame (must be the first frame).
func (a *Agent) Hello(h protocol.Hello) error {
	if h.Bots == nil {
		h.Bots = []protocol.BotState{}
	}
	return a.Send(protocol.TypeHello, h)
}

// Send sends an event (empty ID) of type typ.
func (a *Agent) Send(typ string, payload any) error {
	env, err := protocol.NewEnvelope("", typ, payload)
	if err != nil {
		return err
	}
	return a.write(env)
}

// Reply answers request id; errMsg non-empty makes it an error reply.
func (a *Agent) Reply(id string, payload any, errMsg string) error {
	env, err := protocol.NewEnvelope(id, protocol.TypeReply, payload)
	if err != nil {
		return err
	}
	env.Error = errMsg
	return a.write(env)
}

// ErrTimeout is returned by Recv/Expect when nothing arrives in time.
var ErrTimeout = errors.New("hubtest: timeout")

// ErrClosed is returned once the connection is gone.
var ErrClosed = errors.New("hubtest: connection closed")

// Recv returns the next envelope from the panel.
func (a *Agent) Recv(timeout time.Duration) (protocol.Envelope, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case env, ok := <-a.in:
		if !ok {
			return protocol.Envelope{}, ErrClosed
		}
		return env, nil
	case <-t.C:
		return protocol.Envelope{}, ErrTimeout
	}
}

// Expect skips envelopes until one of type typ arrives.
func (a *Agent) Expect(typ string, timeout time.Duration) (protocol.Envelope, error) {
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return protocol.Envelope{}, ErrTimeout
		}
		env, err := a.Recv(left)
		if err != nil {
			return env, err
		}
		if env.Type == typ {
			return env, nil
		}
	}
}

// Close closes the connection.
func (a *Agent) Close() {
	a.cancel()
	_ = a.Conn.CloseNow()
}
