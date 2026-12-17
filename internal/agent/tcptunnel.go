package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

const (
	tcpDialTimeout = 2 * time.Second
	// tcpCloseGrace: once the panel's side is closed, how long the bot gets to close its own
	// connection after its FIN before the agent closes it.
	tcpCloseGrace = 2 * time.Second
)

// ServeSites wires the bot sites into the client: the tcp tunnel kind, which connects the
// panel's proxy to the bot's own web server at 127.0.0.1:<port>. Call it before Run.
func (c *Client) ServeSites(d *Deployer) {
	c.serveTCP(func(id string) bool {
		_, ok := d.State.Get(id)
		return ok
	})
}

// serveTCP registers the tcp kind; known says whether a bot lives on this machine.
func (c *Client) serveTCP(known func(botID string) bool) {
	c.HandleTunnel(protocol.TunnelTCP, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.TCPArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		if !protocol.ValidSitePort(a.Port) {
			return fmt.Errorf("Porta inválida: use de %d a %d.", protocol.MinSitePort, protocol.MaxSitePort)
		}
		if !protocol.ValidBotID(req.BotID) || !known(req.BotID) {
			return errNoBot
		}
		d := net.Dialer{Timeout: tcpDialTimeout}
		tcp, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(a.Port)))
		if err != nil {
			return fmt.Errorf("O bot não está aceitando conexões na porta %d.", a.Port)
		}
		bridgeTCP(ctx, conn, tcp)
		return nil
	})
}

// bridgeTCP copies bytes both ways between the tunnel (as a net.Conn) and the bot's
// connection until either side is done, with constant memory (io.Copy's 32 KB buffer).
//
// A WebSocket has no half-close, so closing the tunnel is closing it both ways:
//   - the bot ends its side (EOF): what it sent is already written, the tunnel closes
//     normally (the panel reads EOF) and the bot's connection is closed;
//   - the panel closes the tunnel (or it breaks): the bot gets an orderly FIN (CloseWrite)
//     and tcpCloseGrace to close; then its connection is closed.
func bridgeTCP(ctx context.Context, ws *websocket.Conn, tcp net.Conn) {
	nc := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer nc.Close()
	defer tcp.Close()
	fromBot := make(chan struct{})
	go func() {
		defer close(fromBot)
		_, _ = io.Copy(nc, tcp)
		// Normal closure, so the panel reads EOF. Not nc.Close: that cancels the read the
		// other copy has in flight, which drops the connection before the close frame.
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()
	_, _ = io.Copy(tcp, nc) // panel → bot, until the tunnel closes
	if cw, ok := tcp.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	select {
	case <-fromBot:
	case <-time.After(tcpCloseGrace):
		_ = tcp.Close()
		<-fromBot
	}
}
