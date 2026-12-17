package hub

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// tunnelTimeout is how long a tunnel stays pending: the agent must answer tunnel.open and
// dial back within it.
const tunnelTimeout = 15 * time.Second

var errTunnelAccept = errors.New("A máquina não conseguiu abrir a conexão de dados.")

// pendingTunnel waits for its agent's dial. Once ServeTunnel removes it from Hub.tunnels it
// sends exactly one value on ch (the accepted conn, or nil if the upgrade failed).
type pendingTunnel struct {
	nodeID string
	ch     chan *websocket.Conn // buffered 1
}

// OpenTunnel asks the node's agent to open a tunnel of req.Kind (req.TunnelID is filled in
// here) and waits for the agent to dial back. It returns the panel's end of the tunnel,
// read limit set to tunnel.MaxMessage; the caller owns it and must close it. If the agent
// does not dial within 15 s it returns ErrTimeout (ErrNodeOffline if the node is offline,
// or the agent's error if it refused the request).
func (h *Hub) OpenTunnel(ctx context.Context, nodeID string, req protocol.TunnelOpenReq) (*websocket.Conn, error) {
	c, _, err := h.OpenTunnelID(ctx, nodeID, req)
	return c, err
}

// OpenTunnelID is OpenTunnel that also returns the tunnel's id (a restore is confirmed by it).
func (h *Hub) OpenTunnelID(ctx context.Context, nodeID string, req protocol.TunnelOpenReq) (*websocket.Conn, string, error) {
	req.TunnelID = protocol.NewTunnelID()
	p := &pendingTunnel{nodeID: nodeID, ch: make(chan *websocket.Conn, 1)}
	h.mu.Lock()
	h.tunnels[req.TunnelID] = p
	h.mu.Unlock()

	tctx, cancel := context.WithTimeout(ctx, h.tunnelTimeout)
	defer cancel()
	// Pending before the request: the agent may dial before its reply arrives.
	if err := h.Call(tctx, nodeID, protocol.TypeTunnelOpen, req, nil); err != nil {
		h.abandonTunnel(req.TunnelID, p)
		return nil, "", err
	}
	select {
	case c := <-p.ch:
		if c == nil {
			return nil, "", errTunnelAccept
		}
		return c, req.TunnelID, nil
	case <-tctx.Done():
		h.abandonTunnel(req.TunnelID, p)
		return nil, "", ctxErr(tctx)
	}
}

// abandonTunnel forgets a tunnel nobody will use. If the agent already claimed it, the conn
// it delivers is closed with an error.
func (h *Hub) abandonTunnel(id string, p *pendingTunnel) {
	h.mu.Lock()
	pending := h.tunnels[id] == p
	if pending {
		delete(h.tunnels, id)
	}
	h.mu.Unlock()
	if !pending {
		go func() {
			if c := <-p.ch; c != nil {
				_ = tunnel.CloseErr(c, "o painel desistiu da conexão")
			}
		}()
	}
}

// ServeTunnel accepts an agent's dial for a pending tunnel. The bearer token must belong to
// the node the tunnel was opened for; any other id or node gets 404. Each id is used once.
func (h *Hub) ServeTunnel(w http.ResponseWriter, r *http.Request) {
	node, ok := h.authAgent(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	var p *pendingTunnel
	if protocol.ValidTunnelID(id) {
		h.mu.Lock()
		p = h.tunnels[id]
		if p != nil && p.nodeID == node.ID {
			delete(h.tunnels, id)
		} else {
			if p != nil {
				slog.Warn("máquina tentou usar túnel de outra máquina", "node", node.ID)
			}
			p = nil
		}
		h.mu.Unlock()
	}
	if p == nil {
		writeJSONError(w, http.StatusNotFound, "Túnel não encontrado.")
		return
	}
	conn, err := websocket.Accept(w, r, nil) // agents send no Origin; a browser Origin is still checked
	if err != nil {
		p.ch <- nil
		return
	}
	conn.SetReadLimit(tunnel.MaxMessage)
	p.ch <- conn
}
