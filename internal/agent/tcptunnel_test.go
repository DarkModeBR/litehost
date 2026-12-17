package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

func openTCP(t *testing.T, pc *websocket.Conn, cmdID, botID string, args string) {
	t.Helper()
	req := protocol.TunnelOpenReq{TunnelID: protocol.NewTunnelID(), Kind: protocol.TunnelTCP, BotID: botID}
	if args != "" {
		req.Args = json.RawMessage(args)
	}
	b, _ := json.Marshal(req)
	sendCmd(t, pc, cmdID, protocol.TypeTunnelOpen, string(b))
	if e := readEnv(t, pc); e.ID != cmdID || e.Error != "" {
		t.Fatalf("reply: %+v", e)
	}
}

// startTCPClient runs a client whose only bot, abcd1234, has PORT=<port>.
func startTCPClient(t *testing.T, port int) (*websocket.Conn, chan dialedTunnel) {
	t.Helper()
	srv, conns, tuns := tunnelPanel(t)
	startTunnelClient(t, srv.URL, func(c *Client) {
		c.serveTCP(func(id string) (int, bool) { return port, id == "abcd1234" })
	})
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	return pc, tuns
}

func TestTCPTunnelRejectsBadPort(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().(*net.TCPAddr).Port
	l.Close()
	pc, tuns := startTCPClient(t, closed) // the bot's PORT: nobody listens there
	other := 3000
	if other == closed {
		other = 3001
	}
	cases := []struct{ bot, args, want string }{
		{"abcd1234", `{"port":80}`, "Porta inválida"},
		{"abcd1234", `{"port":1023}`, "Porta inválida"},
		{"abcd1234", `{"port":65536}`, "Porta inválida"},
		{"abcd1234", `{"port":0}`, "Porta inválida"},
		{"abcd1234", ``, "requisição inválida"},
		{"abcd1234", `"x"`, "requisição inválida"},
		{"zzzz9999", `{"port":3000}`, "Bot não encontrado."},
		{"../etc", `{"port":3000}`, "Bot não encontrado."},
		{"abcd1234", `{"port":` + strconv.Itoa(other) + `}`, "A porta " + strconv.Itoa(other) + " não é a do site deste bot."},
		{"abcd1234", `{"port":` + strconv.Itoa(closed) + `}`, "não está aceitando conexões na porta " + strconv.Itoa(closed)},
	}
	for i, c := range cases {
		openTCP(t, pc, strconv.Itoa(i), c.bot, c.args)
		d := nextTunnel(t, tuns)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := io.ReadAll(tunnel.NewReader(ctx, d.conn))
		cancel()
		var re *tunnel.RemoteError
		if !errors.As(err, &re) || !strings.Contains(re.Reason, c.want) {
			t.Errorf("%s %s: want %q, got %v", c.bot, c.args, c.want, err)
		}
	}
}

// TestTCPTunnelBridgesBothWays: bytes flow both ways at once, the bot closing its side ends
// the tunnel normally, and the panel closing the tunnel closes the bot's connection.
func TestTCPTunnelBridgesBothWays(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	pc, tuns := startTCPClient(t, port)
	botSaw := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						botSaw <- "eof"
						return
					}
					if line == "fim\n" {
						io.WriteString(c, "tchau\n")
						return // the bot closes: the tunnel must end normally
					}
					io.WriteString(c, "eco:"+line)
				}
			}(c)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1) a big exchange, then the bot closes.
	openTCP(t, pc, "1", "abcd1234", `{"port":`+strconv.Itoa(port)+`}`)
	d := nextTunnel(t, tuns)
	nc := websocket.NetConn(ctx, d.conn, websocket.MessageBinary)
	line := strings.Repeat("a", 200<<10) + "\n"
	go func() {
		io.WriteString(nc, line)
		io.WriteString(nc, "fim\n")
	}()
	got, err := io.ReadAll(nc) // io.EOF only on a normal close
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "eco:" + line + "tchau\n"; !bytes.Equal(got, []byte(want)) {
		t.Fatalf("got %d bytes, want %d", len(got), len(want))
	}

	// 2) the panel closes the tunnel: the bot's connection gets EOF.
	openTCP(t, pc, "2", "abcd1234", `{"port":`+strconv.Itoa(port)+`}`)
	d = nextTunnel(t, tuns)
	nc = websocket.NetConn(ctx, d.conn, websocket.MessageBinary)
	io.WriteString(nc, "oi\n")
	buf := make([]byte, len("eco:oi\n"))
	if _, err := io.ReadFull(nc, buf); err != nil || string(buf) != "eco:oi\n" {
		t.Fatalf("echo %q %v", buf, err)
	}
	nc.Close()
	select {
	case s := <-botSaw:
		if s != "eof" {
			t.Fatalf("bot saw %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the bot's connection stayed open after the panel closed the tunnel")
	}
}

func TestTCPTunnelsHaveTheirOwnSlots(t *testing.T) {
	c := &Client{}
	if c.tunnelSlots(protocol.TunnelTCP) == c.tunnelSlots(protocol.TunnelArchive) {
		t.Fatal("a busy site could take every tunnel a backup needs")
	}
	if cap(c.tunnelSlots(protocol.TunnelTCP)) != maxTCPTunnels || cap(c.tunnelSlots(protocol.TunnelFileGet)) != maxTunnels {
		t.Fatal("slot sizes")
	}
}

// envOps is fakeOps that records which env path a set-env took.
type envOps struct {
	fakeOps
	mu    sync.Mutex
	calls []string
}

func (o *envOps) SetEnv(_ context.Context, id string, env map[string]string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, "set:"+id+":"+env["PORT"])
	return nil
}

func (o *envOps) WriteEnv(_ context.Context, id string, env map[string]string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, "write:"+id+":"+env["PORT"])
	return nil
}

func TestSetEnvNoRestartOnlyWritesTheFile(t *testing.T) {
	srv, conns, _ := testPanel(t)
	ops := &envOps{}
	startClient(t, srv.URL, ops)
	pc := nextConn(t, conns)
	readEnv(t, pc) // hello
	sendCmd(t, pc, "1", protocol.TypeSetEnv, `{"botId":"abcd1234","env":{"PORT":"3000"},"noRestart":true}`)
	if e := readEnv(t, pc); e.ID != "1" || e.Error != "" {
		t.Fatalf("reply %+v", e)
	}
	sendCmd(t, pc, "2", protocol.TypeSetEnv, `{"botId":"abcd1234","env":{"PORT":"1"}}`)
	if e := readEnv(t, pc); e.ID != "2" || e.Error != "" {
		t.Fatalf("reply %+v", e)
	}
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if strings.Join(ops.calls, ",") != "write:abcd1234:3000,set:abcd1234:1" {
		t.Fatalf("calls %v", ops.calls)
	}
}

// TestSitePortFromEnvFile: the agent takes a bot's site port from the PORT in the env file it
// wrote (the panel's set-env), and nothing else.
func TestSitePortFromEnvFile(t *testing.T) {
	dir := t.TempDir()
	write := func(env map[string]string) string {
		txt, err := RenderEnvFile(env)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "x.env")
		if err := os.WriteFile(p, []byte(txt), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p, ok := envFilePort(write(map[string]string{"A": "1", "PORT": "3000", "XPORT": "9"})); !ok || p != 3000 {
		t.Fatalf("port %d %v", p, ok)
	}
	for _, env := range []map[string]string{{"A": "1"}, {"PORT": "80"}, {"PORT": "abc"}, {"PORT": "3000 "}, {"MYPORT": "3000"}} {
		if p, ok := envFilePort(write(env)); ok {
			t.Errorf("%v gave %d", env, p)
		}
	}
	if _, ok := envFilePort(filepath.Join(dir, "missing.env")); ok {
		t.Fatal("missing file")
	}
}

func TestLogLimiter(t *testing.T) {
	var l logLimiter
	t0 := time.Unix(1000, 0)
	if ok, n := l.allow("a", t0, time.Minute); !ok || n != 0 {
		t.Fatal("first")
	}
	for i := 0; i < 5; i++ {
		if ok, _ := l.allow("a", t0.Add(time.Duration(i)*time.Second), time.Minute); ok {
			t.Fatal("within the minute")
		}
	}
	if ok, _ := l.allow("b", t0, time.Minute); !ok {
		t.Fatal("another bot is its own key")
	}
	if ok, n := l.allow("a", t0.Add(61*time.Second), time.Minute); !ok || n != 5 {
		t.Fatalf("after the minute: %v %d", ok, n)
	}
}
