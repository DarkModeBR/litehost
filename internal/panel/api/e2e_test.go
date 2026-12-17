package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
)

// browser opens the SPA's live socket with the fixture's session cookie.
func (f *fixture) browser() *websocket.Conn {
	f.t.Helper()
	u, _ := url.Parse(f.srv.URL)
	hdr := http.Header{"Origin": {origin}}
	for _, c := range f.client.Jar.Cookies(u) {
		hdr.Add("Cookie", c.Name+"="+c.Value)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+"/api/ws", &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.CloseNow() })
	return c
}

// nextBotStatus reads browser events until a bot.status for botID arrives.
func nextBotStatus(t *testing.T, c *websocket.Conn, botID string) protocol.BotStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for bot.status of %s: %v", botID, err)
		}
		var ev struct {
			Type   string             `json:"type"`
			BotID  string             `json:"botId"`
			Status protocol.BotStatus `json:"status"`
		}
		if json.Unmarshal(data, &ev) == nil && ev.Type == "bot.status" && ev.BotID == botID {
			return ev.Status
		}
	}
}

// TestBotLifecycleEndToEnd drives the real API and hub with a fake agent: a bot is created,
// its install fails, the owner sends a fixed zip and the bot ends up running. Both the
// stored status and what an open browser sees must follow every step.
func TestBotLifecycleEndToEnd(t *testing.T) {
	f := setup(t, 1<<20)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	okAgent(a)
	f.login()
	ws := f.browser()

	r := f.doJSON("POST", "/api/bots", map[string]any{"uploadId": f.uploadID(nodeZip), "name": "Meu bot",
		"language": "node", "entry": "index.js", "memoryMb": 128, "nodeId": "auto"})
	if r.code != http.StatusCreated {
		t.Fatalf("create %d %s", r.code, r.body)
	}
	var bot struct{ ID string }
	r.json(t, &bot)
	if _, err := a.Expect(protocol.TypeDeploy, 2*time.Second); err != nil {
		t.Fatal(err)
	}

	stored := func(want protocol.BotStatus) {
		t.Helper()
		waitFor(t, func() bool { b, err := f.st.GetBot(bot.ID); return err == nil && b.Status == want })
	}
	report := func(s protocol.BotStatus) {
		t.Helper()
		if err := a.Send(protocol.TypeBotStatus, protocol.BotState{ID: bot.ID, Status: s}); err != nil {
			t.Fatal(err)
		}
		if got := nextBotStatus(t, ws, bot.ID); got != s {
			t.Fatalf("browser saw %q, want %q", got, s)
		}
		stored(s)
	}

	report(protocol.StatusInstallFailed)

	r = f.doJSON("POST", "/api/bots/"+bot.ID+"/update", map[string]any{"uploadId": f.uploadID(nodeZip)})
	if r.code != http.StatusOK {
		t.Fatalf("update %d %s", r.code, r.body)
	}
	env, err := a.Expect(protocol.TypeDeploy, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var req protocol.DeployReq
	if err := env.Decode(&req); err != nil || req.Mode != "update" || req.Spec.ID != bot.ID {
		t.Fatalf("update deploy %+v (%v)", req, err)
	}
	stored(protocol.StatusInstalling)

	report(protocol.StatusInstalling)
	report(protocol.StatusRunning)

	var got struct{ Status string }
	if r := f.do("GET", "/api/bots/"+bot.ID, nil, nil); r.code != 200 {
		t.Fatalf("get %d %s", r.code, r.body)
	} else {
		r.json(t, &got)
	}
	if got.Status != string(protocol.StatusRunning) {
		t.Fatalf("API status %q", got.Status)
	}
}
