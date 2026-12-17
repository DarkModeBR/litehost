package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	maxTunnels = 72
	// maxTCPTunnels bounds the bot-site connections (tcp tunnels) apart from the others, so a
	// busy site can never take the slots a backup, restore or file transfer needs.
	maxTCPTunnels     = 512
	tunnelDialTimeout = 15 * time.Second
)

var errUnknownTunnel = errors.New("tipo de túnel desconhecido")

// TunnelHandler serves one tunnel the panel opened. It reads and writes c with
// tunnel.NewReader / tunnel.NewWriter; returning nil ends the stream successfully
// (normal closure), an error ends it with that error as the reason the panel sees.
type TunnelHandler func(ctx context.Context, req protocol.TunnelOpenReq, c *websocket.Conn) error

// HandleTunnel registers the handler for a tunnel kind. Call it before Run.
func (c *Client) HandleTunnel(kind string, h TunnelHandler) {
	c.tunMu.Lock()
	defer c.tunMu.Unlock()
	if c.tunnels == nil {
		c.tunnels = map[string]TunnelHandler{}
	}
	c.tunnels[kind] = h
}

func (c *Client) tunnelHandler(kind string) TunnelHandler {
	c.tunMu.Lock()
	defer c.tunMu.Unlock()
	return c.tunnels[kind]
}

// tunnelSlots is the semaphore bounding concurrent tunnels of kind: tcp tunnels (bot sites)
// have their own.
func (c *Client) tunnelSlots(kind string) chan struct{} {
	c.tunMu.Lock()
	defer c.tunMu.Unlock()
	if kind == protocol.TunnelTCP {
		if c.tcpSem == nil {
			c.tcpSem = make(chan struct{}, maxTCPTunnels)
		}
		return c.tcpSem
	}
	if c.tunSem == nil {
		c.tunSem = make(chan struct{}, maxTunnels)
	}
	return c.tunSem
}

// openTunnel answers tunnel.open: it validates the request and, in the background, dials the
// panel back and runs the kind's handler. The tunnel outlives the control session.
func (c *Client) openTunnel(env protocol.Envelope) (any, error) {
	var req protocol.TunnelOpenReq
	if env.Decode(&req) != nil || !protocol.ValidTunnelID(req.TunnelID) {
		return nil, errBadRequest
	}
	h := c.tunnelHandler(req.Kind)
	if h == nil {
		return nil, errUnknownTunnel
	}
	go c.runTunnel(c.backgroundCtx(), req, h)
	return struct{}{}, nil
}

func (c *Client) runTunnel(ctx context.Context, req protocol.TunnelOpenReq, h TunnelHandler) {
	slots := c.tunnelSlots(req.Kind)
	acquired := false
	select {
	case slots <- struct{}{}:
		acquired = true
		defer func() { <-slots }()
	default:
	}
	conn, err := c.dialTunnel(ctx, req.TunnelID)
	if err != nil {
		slog.Warn("falha ao abrir túnel com o painel", "kind", req.Kind, "error", err.Error())
		return
	}
	if !acquired {
		if ok, n := c.tunnelLogOK(req, "limite"); ok {
			slog.Warn("túnel recusado: limite de conexões", "kind", req.Kind, "suprimidos", n)
		}
		_ = tunnel.CloseErr(conn, "A máquina está com muitas conexões abertas; tente de novo.")
		return
	}
	if err := safeHandle(ctx, req, conn, h); err != nil {
		if ok, n := c.tunnelLogOK(req, "erro"); ok {
			slog.Warn("túnel terminou com erro", "kind", req.Kind, "bot", req.BotID, "error", err.Error(), "suprimidos", n)
		}
		_ = tunnel.CloseErr(conn, err.Error())
		return
	}
	_ = tunnel.CloseOK(conn)
}

// tunnelLogOK says whether to log a tunnel failure: always, except for tcp tunnels (one per
// site visitor connection), which log at most once a minute per bot and event; n is how many
// were held back since.
func (c *Client) tunnelLogOK(req protocol.TunnelOpenReq, event string) (ok bool, n int) {
	if req.Kind != protocol.TunnelTCP {
		return true, 0
	}
	return c.tcpLog.allow(req.BotID+"/"+event, time.Now(), time.Minute)
}

// safeHandle runs h, turning a panic into an error so one bad tunnel can't kill the agent.
func safeHandle(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn, h TunnelHandler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico no túnel", "kind", req.Kind, "panic", fmt.Sprint(r))
			err = errors.New("erro interno no agente")
		}
	}()
	return h(ctx, req, conn)
}

func (c *Client) dialTunnel(ctx context.Context, id string) (*websocket.Conn, error) {
	u, err := c.baseURL()
	if err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	dctx, cancel := context.WithTimeout(ctx, tunnelDialTimeout)
	defer cancel()
	conn, _, err := websocket.Dial(dctx, u.String()+"/api/agent/tunnel/"+id, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.Token}},
	})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(tunnel.MaxMessage)
	return conn, nil
}
