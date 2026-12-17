package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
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
	c.serveTCP(func(id string) (int, bool) {
		if _, ok := d.State.Get(id); !ok {
			return 0, false
		}
		port, _ := envFilePort(d.Lay.EnvPath(id))
		return port, true
	})
}

// envFilePort reads PORT from a bot's env file (as RenderEnvFile wrote it); ok only for a
// valid site port. With the bot's site on, the panel sets PORT to the site's port.
func envFilePort(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		v, found := strings.CutPrefix(line, `PORT="`)
		if !found {
			continue
		}
		v, found = strings.CutSuffix(v, `"`)
		if !found {
			return 0, false
		}
		p, err := strconv.Atoi(v) // digits only: an escaped value is never a port
		if err != nil || !protocol.ValidSitePort(p) {
			return 0, false
		}
		return p, true
	}
	return 0, false
}

// serveTCP registers the tcp kind. sitePort says whether a bot lives on this machine and the
// only port its site may be reached on (the PORT its env file gives it; 0 = none), so the
// panel can never use a tunnel to reach another local port.
func (c *Client) serveTCP(sitePort func(botID string) (port int, known bool)) {
	c.HandleTunnel(protocol.TunnelTCP, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.TCPArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		if !protocol.ValidSitePort(a.Port) {
			return fmt.Errorf("Porta inválida: use de %d a %d.", protocol.MinSitePort, protocol.MaxSitePort)
		}
		if !protocol.ValidBotID(req.BotID) {
			return errNoBot
		}
		own, known := sitePort(req.BotID)
		if !known {
			return errNoBot
		}
		if own != a.Port {
			return fmt.Errorf("A porta %d não é a do site deste bot.", a.Port)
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

// logLimiter lets a message through at most once per period for each key, counting the ones
// it held back. Visitors of a site whose bot is down must not flood the agent's log.
type logLimiter struct {
	mu      sync.Mutex
	last    map[string]time.Time
	dropped map[string]int
}

func (l *logLimiter) allow(key string, now time.Time, every time.Duration) (ok bool, dropped int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last, l.dropped = map[string]time.Time{}, map[string]int{}
	}
	if t, seen := l.last[key]; seen && now.Sub(t) < every {
		l.dropped[key]++
		return false, 0
	}
	if len(l.last) > 1024 { // forget quiet keys
		for k, t := range l.last {
			if now.Sub(t) >= every {
				delete(l.last, k)
				delete(l.dropped, k)
			}
		}
	}
	dropped = l.dropped[key]
	l.last[key], l.dropped[key] = now, 0
	return true, dropped
}
