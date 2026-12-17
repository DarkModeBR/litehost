package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"litehost/internal/panel/api"
	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/panelbackup"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
	"litehost/internal/panel/uploads"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	origin   = "http://127.0.0.1"
	password = "senha-muito-segura-123"
)

type fixture struct {
	t      *testing.T
	st     *store.Store
	h      *hub.Hub
	up     *uploads.Uploads
	srv    *httptest.Server
	client *http.Client
	node   store.Node
	token  string
	jb     *jobs.Jobs
}

func (f *fixture) jobs() *jobs.Jobs { return f.jb }

func setup(t *testing.T, maxUpload int64) *fixture {
	t.Helper()
	return setupWith(t, maxUpload, nil)
}

func setupWith(t *testing.T, maxUpload int64, mod func(*api.Config)) *fixture {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ph, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting("admin_hash", ph); err != nil {
		t.Fatal(err)
	}
	tok, hash := auth.NewToken()
	n, err := st.CreateNode("vps1", hash, false)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st, origin)
	up := &uploads.Uploads{Dir: filepath.Join(dir, "files"), Store: st}
	cfg := api.Config{Origin: origin, Dev: true, MaxUploadBytes: maxUpload, Version: "test", LoginDelayUnit: time.Millisecond,
		PanelBackup: &panelbackup.Service{St: st, Hub: h, DataDir: dir}}
	if mod != nil {
		mod(&cfg)
	}
	if cfg.Jobs == nil {
		cfg.Jobs = jobs.New()
	}
	srv := httptest.NewServer(api.NewServer(cfg, st, h, up, auth.NewLimiter(5, 15*time.Minute)))
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &fixture{t: t, st: st, h: h, up: up, srv: srv, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}, node: n, token: tok, jb: cfg.Jobs}
}

type resp struct {
	code int
	hdr  http.Header
	body []byte
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("bad json %q: %v", r.body, err)
	}
}

func (r resp) errMsg(t *testing.T) string {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	r.json(t, &e)
	return e.Error
}

func (f *fixture) do(method, path string, body io.Reader, hdr map[string]string) resp {
	f.t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, hdr: res.Header, body: b}
}

func (f *fixture) doJSON(method, path string, v any) resp {
	f.t.Helper()
	var body io.Reader
	if v != nil {
		b, _ := json.Marshal(v)
		body = bytes.NewReader(b)
	}
	return f.do(method, path, body, map[string]string{"Content-Type": "application/json"})
}

func (f *fixture) login() {
	f.t.Helper()
	if r := f.doJSON("POST", "/api/login", map[string]string{"password": password}); r.code != 200 {
		f.t.Fatalf("login %d %s", r.code, r.body)
	}
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var nodeZip = map[string]string{
	"bot/package.json": `{"main":"index.js","dependencies":{"discord.js":"^14"}}`,
	"bot/index.js":     "console.log('oi')",
}

func (f *fixture) upload(data []byte) resp {
	f.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "bot.zip")
	fw.Write(data)
	mw.Close()
	return f.do("POST", "/api/uploads", &buf, map[string]string{"Content-Type": mw.FormDataContentType()})
}

func (f *fixture) uploadID(files map[string]string) string {
	f.t.Helper()
	r := f.upload(makeZip(f.t, files))
	if r.code != 200 {
		f.t.Fatalf("upload %d %s", r.code, r.body)
	}
	var out struct {
		UploadID string `json:"uploadId"`
	}
	r.json(f.t, &out)
	return out.UploadID
}

// agent connects a fake agent for node with the given hello and waits until it is online.
func (f *fixture) agent(nodeID, token string, hello protocol.Hello) *hubtest.Agent {
	f.t.Helper()
	return f.agentWith(nodeID, token, hello, nil)
}

// agentWith is agent with handler (when non-nil) installed before the hello, so requests the
// panel sends as soon as the machine connects (e.g. tombstone deletes) are answered.
func (f *fixture) agentWith(nodeID, token string, hello protocol.Hello, handler func(protocol.Envelope) (any, error)) *hubtest.Agent {
	f.t.Helper()
	a, _, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", token)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(a.Close)
	if handler != nil {
		a.Handle(handler)
	}
	if err := a.Hello(hello); err != nil {
		f.t.Fatal(err)
	}
	waitFor(f.t, func() bool { return f.h.Online(nodeID) })
	return a
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for condition")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *fixture) addBot(id, nodeID string) {
	f.t.Helper()
	if err := f.st.CreateBot(store.Bot{ID: id, Name: "bot " + id, NodeID: nodeID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: protocol.StatusRunning}); err != nil {
		f.t.Fatal(err)
	}
}

// okAgent answers every command with an empty payload and records them.
func okAgent(a *hubtest.Agent) {
	a.Handle(func(env protocol.Envelope) (any, error) { return struct{}{}, nil })
}

// ---- brief tests ----

func TestUploadSizeLimit(t *testing.T) {
	f := setup(t, 1024)
	f.login()
	big := makeZip(t, map[string]string{"package.json": "{}", "blob.bin": strings.Repeat("ab", 2048)})
	big = append(big, make([]byte, 2048)...)
	r := f.upload(big)
	if r.code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code %d %s", r.code, r.body)
	}
	if msg := r.errMsg(t); !strings.HasPrefix(msg, "O zip passa de") {
		t.Fatalf("msg %q", msg)
	}
}

func TestLoginRateLimit(t *testing.T) {
	f := setup(t, 1<<20)
	for i := 0; i < 5; i++ {
		r := f.doJSON("POST", "/api/login", map[string]string{"password": "errada-errada-errada"})
		if r.code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i, r.code, r.body)
		}
	}
	r := f.doJSON("POST", "/api/login", map[string]string{"password": password})
	if r.code != http.StatusTooManyRequests || r.errMsg(t) != "Muitas tentativas; tente novamente mais tarde." {
		t.Fatalf("6th: %d %s", r.code, r.body)
	}
}

func TestCreateBotAuto(t *testing.T) {
	f := setup(t, 1<<20)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	okAgent(a)
	f.login()
	up := f.uploadID(nodeZip)
	r := f.doJSON("POST", "/api/bots", map[string]any{"uploadId": up, "name": "Meu bot", "language": "node",
		"entry": "index.js", "memoryMb": 128, "nodeId": "auto", "env": map[string]string{"TOKEN": "x"}})
	if r.code != http.StatusCreated {
		t.Fatalf("create %d %s", r.code, r.body)
	}
	var bot struct {
		ID, NodeID, Status string
	}
	r.json(t, &bot)
	env, err := a.Expect(protocol.TypeDeploy, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var req protocol.DeployReq
	if err := env.Decode(&req); err != nil {
		t.Fatal(err)
	}
	if req.Spec.Entry != "index.js" || req.Env["TOKEN"] != "x" || len(req.Env) != 1 || req.Mode != "create" ||
		req.Spec.ID != bot.ID || req.Spec.MemoryMB != 128 || !req.Spec.Enabled || req.Spec.Language != protocol.LangNode {
		t.Fatalf("deploy %+v", req)
	}
	if bot.NodeID != f.node.ID || bot.Status != "installing" {
		t.Fatalf("bot %+v", bot)
	}
	if cur, err := f.st.CurrentVersion(bot.ID); err != nil {
		t.Fatal("zip not promoted")
	} else if _, err := os.Stat(f.up.VersionPath(bot.ID, cur.ID)); err != nil {
		t.Fatal("version file missing")
	}
	if e, _ := f.st.GetEnv(bot.ID); e["TOKEN"] != "x" {
		t.Fatalf("env %v", e)
	}
}

func TestCreateBotNoRoom(t *testing.T) {
	f := setup(t, 1<<20)
	f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	f.login()
	up := f.uploadID(nodeZip)
	r := f.doJSON("POST", "/api/bots", map[string]any{"uploadId": up, "name": "Grande", "language": "node",
		"entry": "index.js", "memoryMb": 900, "nodeId": "auto"})
	var out struct {
		Error       string `json:"error"`
		NeedsChoice bool   `json:"needsChoice"`
	}
	r.json(t, &out)
	if r.code != http.StatusConflict || !out.NeedsChoice || out.Error != "Nenhuma máquina tem RAM livre suficiente." {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 0 {
		t.Fatal("bot created")
	}
	if _, _, err := f.up.Open(up); err != nil {
		t.Fatal("upload consumed on 409; user must be able to choose a node")
	}
}

func TestAgentDownloadScoped(t *testing.T) {
	f := setup(t, 1<<20)
	tokB, hashB := auth.NewToken()
	nodeB, err := f.st.CreateNode("vps2", hashB, false)
	if err != nil {
		t.Fatal(err)
	}
	f.addBot("botonbbb", nodeB.ID)
	data := makeZip(t, nodeZip)
	id, _, err := f.up.Save(bytes.NewReader(data), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.up.Promote(id, "botonbbb"); err != nil {
		t.Fatal(err)
	}
	get := func(tok, bot string) resp {
		return f.do("GET", "/api/agent/download/"+bot, nil, map[string]string{"Authorization": "Bearer " + tok})
	}
	if r := get(f.token, "botonbbb"); r.code != http.StatusForbidden {
		t.Fatalf("other node: %d", r.code)
	}
	if r := get("nope", "botonbbb"); r.code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", r.code)
	}
	if r := get(tokB, "..%2f..%2fx"); r.code == http.StatusOK {
		t.Fatalf("bad id: %d", r.code)
	}
	r := get(tokB, "botonbbb")
	if r.code != 200 || !bytes.Equal(r.body, data) {
		t.Fatalf("own: %d %d bytes", r.code, len(r.body))
	}
}

func TestDisplayStatusOffline(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004,
		Bots: []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}})
	f.login()
	var bot struct {
		Status        string `json:"status"`
		DisplayStatus string `json:"displayStatus"`
		NodeName      string `json:"nodeName"`
	}
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &bot)
	if bot.DisplayStatus != "running" || bot.NodeName != "vps1" {
		t.Fatalf("online %+v", bot)
	}
	a.Close()
	waitFor(t, func() bool { return !f.h.Online(f.node.ID) })
	r := f.do("GET", "/api/bots/abcd1234", nil, nil)
	r.json(t, &bot)
	if r.code != 200 || bot.DisplayStatus != "offline" || bot.Status != "running" {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var list []struct {
		DisplayStatus string `json:"displayStatus"`
	}
	f.do("GET", "/api/bots", nil, nil).json(t, &list)
	if len(list) != 1 || list[0].DisplayStatus != "offline" {
		t.Fatalf("list %+v", list)
	}
}

func TestUpdatePreview(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	got := make(chan protocol.PreviewUpdateReq, 1)
	a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type != protocol.TypePreviewUpdate {
			return struct{}{}, nil
		}
		var req protocol.PreviewUpdateReq
		env.Decode(&req)
		got <- req
		return protocol.PreviewUpdateResp{Conflicts: []string{"data.db"}, DataFiles: []string{"data.db", "x.json"}}, nil
	})
	f.login()
	up := f.uploadID(map[string]string{"package.json": "{}", "index.js": "", "data.db": ""})
	r := f.doJSON("POST", "/api/bots/abcd1234/update/preview", map[string]string{"uploadId": up})
	var out struct {
		Conflicts     []string       `json:"conflicts"`
		ConflictCount int            `json:"conflictCount"`
		DataFileCount int            `json:"dataFileCount"`
		Detection     map[string]any `json:"detection"`
	}
	r.json(t, &out)
	// An agent that sends no counts (older version): the counts come from the lists.
	if r.code != 200 || len(out.Conflicts) != 1 || out.Conflicts[0] != "data.db" || out.DataFileCount != 2 ||
		out.ConflictCount != 1 || out.Detection["language"] != "node" {
		t.Fatalf("%d %s", r.code, r.body)
	}
	req := <-got
	if req.BotID != "abcd1234" || len(req.ZipFiles) != 3 {
		t.Fatalf("req %+v", req)
	}
}

func TestRejectsCrossOrigin(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	r := f.do("POST", "/api/bots/x/start", nil, map[string]string{"Origin": "https://evil"})
	if r.code != http.StatusForbidden {
		t.Fatalf("%d %s", r.code, r.body)
	}
}

// Browsers mark requests another site makes (a sibling subdomain included) with
// Sec-Fetch-Site; every session route refuses them, reads too.
func TestRejectsOtherSiteFetches(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	for _, c := range []struct {
		method, path, site string
		want               int
	}{
		{"GET", "/api/bots", "cross-site", http.StatusForbidden},
		{"GET", "/api/bots", "same-site", http.StatusForbidden},
		{"POST", "/api/logout", "same-site", http.StatusForbidden},
		{"GET", "/api/me", "cross-site", http.StatusForbidden},
		{"GET", "/api/bots", "same-origin", http.StatusOK},
		{"GET", "/api/bots", "none", http.StatusOK},
		{"GET", "/api/bots", "", http.StatusOK},
	} {
		h := map[string]string{}
		if c.site != "" {
			h["Sec-Fetch-Site"] = c.site
		}
		r := f.do(c.method, c.path, nil, h)
		if r.code != c.want {
			t.Fatalf("%s %s (%q): %d %s", c.method, c.path, c.site, r.code, r.body)
		}
		if c.want == http.StatusForbidden && r.errMsg(t) != "Requisição de outro site recusada." {
			t.Fatalf("message %s", r.body)
		}
	}
	// The session survived the refused logout.
	if r := f.do("GET", "/api/me", nil, nil); r.code != http.StatusOK {
		t.Fatalf("me: %d", r.code)
	}
}

func TestEnvRejectsBadKey(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	okAgent(a)
	f.login()
	r := f.doJSON("PUT", "/api/bots/abcd1234/env", map[string]string{"1X": "y"})
	if r.code != http.StatusBadRequest || !strings.Contains(r.errMsg(t), "1X") {
		t.Fatalf("%d %s", r.code, r.body)
	}
	r = f.doJSON("PUT", "/api/bots/abcd1234/env", map[string]string{"TOKEN": "a\nb"})
	if r.code != http.StatusBadRequest || !strings.Contains(r.errMsg(t), "TOKEN") {
		t.Fatalf("newline: %d %s", r.code, r.body)
	}
	val := `a b "c" $d #e \f`
	r = f.doJSON("PUT", "/api/bots/abcd1234/env", map[string]string{"TOKEN": val})
	if r.code != 200 {
		t.Fatalf("good env: %d %s", r.code, r.body)
	}
	env, err := a.Expect(protocol.TypeSetEnv, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var req protocol.SetEnvReq
	env.Decode(&req)
	if req.BotID != "abcd1234" || req.Env["TOKEN"] != val {
		t.Fatalf("setEnv %+v", req)
	}
	var got map[string]string
	f.do("GET", "/api/bots/abcd1234/env", nil, nil).json(t, &got)
	if got["TOKEN"] != val {
		t.Fatalf("stored %v", got)
	}
}

// ---- additional coverage ----

func TestLoginCookieAndSession(t *testing.T) {
	f := setup(t, 1<<20)
	if r := f.do("GET", "/api/bots", nil, nil); r.code != http.StatusUnauthorized {
		t.Fatalf("unauth: %d", r.code)
	}
	r := f.doJSON("POST", "/api/login", map[string]string{"password": password})
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	sc := r.hdr.Get("Set-Cookie")
	for _, want := range []string{auth.DevSessionCookie + "=", "HttpOnly", "SameSite=Strict", "Path=/", "Max-Age=604800"} {
		if !strings.HasPrefix(sc, auth.DevSessionCookie+"=") || !strings.Contains(sc, want) {
			t.Fatalf("cookie %q missing %q", sc, want)
		}
	}
	if strings.Contains(sc, "Secure") || len(r.hdr.Values("Set-Cookie")) != 1 {
		t.Fatalf("dev cookies %q", r.hdr.Values("Set-Cookie"))
	}
	r = f.do("GET", "/api/me", nil, nil)
	if r.code != 200 || r.hdr.Get("Content-Type") != "application/json" || r.hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("me %d %v", r.code, r.hdr)
	}
	if r := f.do("POST", "/api/logout", nil, nil); r.code != 200 {
		t.Fatalf("logout %d", r.code)
	}
	if r := f.do("GET", "/api/me", nil, nil); r.code != http.StatusUnauthorized {
		t.Fatalf("after logout %d", r.code)
	}
}

// TestSessionCookieHostPrefix: over HTTPS the session cookie is __Host-lh_session and meets
// the prefix's rules (Secure, Path=/, no Domain); only that name opens a session, logout
// clears it, and the old lh_session is expired.
func TestSessionCookieHostPrefix(t *testing.T) {
	f := setupWith(t, 1<<20, func(c *api.Config) { c.Dev = false })
	r := f.doJSON("POST", "/api/login", map[string]string{"password": password})
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var session *http.Cookie
	legacyDropped := false
	for _, line := range r.hdr.Values("Set-Cookie") {
		c, err := http.ParseSetCookie(line)
		if err != nil {
			t.Fatal(err)
		}
		switch c.Name {
		case "__Host-lh_session":
			session = c
			if !c.Secure || c.Path != "/" || c.Domain != "" || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode ||
				c.MaxAge != 604800 || strings.Contains(strings.ToLower(line), "domain=") {
				t.Fatalf("__Host- rules broken: %q", line)
			}
		case auth.DevSessionCookie:
			legacyDropped = c.MaxAge < 0 && c.Value == "" && c.Secure
		default:
			t.Fatalf("unexpected cookie %q", line)
		}
	}
	if session == nil || session.Value == "" || !legacyDropped {
		t.Fatalf("cookies %q", r.hdr.Values("Set-Cookie"))
	}
	call := func(method, path, name string) int {
		req, _ := http.NewRequest(method, f.srv.URL+path, nil)
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: name, Value: session.Value})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := call("GET", "/api/me", auth.DevSessionCookie); code != http.StatusUnauthorized {
		t.Fatalf("the old name opened a session: %d", code)
	}
	if code := call("GET", "/api/me", "__Host-lh_session"); code != 200 {
		t.Fatalf("me %d", code)
	}
	if code := call("POST", "/api/logout", "__Host-lh_session"); code != 200 {
		t.Fatalf("logout %d", code)
	}
	if code := call("GET", "/api/me", "__Host-lh_session"); code != http.StatusUnauthorized {
		t.Fatalf("after logout %d", code)
	}
}

func TestPasswordChange(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	if r := f.doJSON("POST", "/api/password", map[string]string{"current": "errada-errada", "new": "nova-senha-segura-1"}); r.code != http.StatusForbidden {
		t.Fatalf("wrong current: %d %s", r.code, r.body)
	}
	if r := f.doJSON("POST", "/api/password", map[string]string{"current": password, "new": "curta"}); r.code != 400 {
		t.Fatalf("short: %d", r.code)
	}
	if r := f.doJSON("POST", "/api/password", map[string]string{"current": password, "new": "nova-senha-segura-1"}); r.code != 200 {
		t.Fatalf("change: %d %s", r.code, r.body)
	}
	if r := f.do("GET", "/api/me", nil, nil); r.code != 200 {
		t.Fatal("new cookie not set")
	}
	if r := f.doJSON("POST", "/api/login", map[string]string{"password": "nova-senha-segura-1"}); r.code != 200 {
		t.Fatalf("login with new: %d", r.code)
	}
}

func TestBrowserWSNeedsSession(t *testing.T) {
	f := setup(t, 1<<20)
	if r := f.do("GET", "/api/ws", nil, nil); r.code != http.StatusUnauthorized {
		t.Fatalf("%d", r.code)
	}
}

func TestNodesListAndCreate(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004, Hostname: "h1"})
	f.login()
	r := f.doJSON("POST", "/api/nodes", map[string]string{"name": "  vps2  "})
	if r.code != http.StatusCreated {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var created struct {
		Node struct {
			ID, Name string
		} `json:"node"`
		InstallCommand string `json:"installCommand"`
	}
	r.json(t, &created)
	prefix := "curl -fsSL " + origin + "/install/agent.sh | sudo bash -s -- "
	tok, ok := strings.CutPrefix(created.InstallCommand, prefix)
	if !ok || created.Node.Name != "vps2" {
		t.Fatalf("%+v", created)
	}
	if n, err := f.st.NodeByTokenHash(auth.HashToken(tok)); err != nil || n.ID != created.Node.ID {
		t.Fatal("token does not match node")
	}
	r = f.do("GET", "/api/nodes", nil, nil)
	if strings.Contains(string(r.body), "oken") {
		t.Fatalf("token leaked: %s", r.body)
	}
	var nodes []struct {
		ID         string `json:"id"`
		Online     bool   `json:"online"`
		ReservedMB int    `json:"reservedMb"`
		BotCount   int    `json:"botCount"`
		TotalMB    int    `json:"totalMb"`
	}
	r.json(t, &nodes)
	if len(nodes) != 2 {
		t.Fatalf("%s", r.body)
	}
	for _, n := range nodes {
		mine := n.ID == f.node.ID
		if n.Online != mine || (mine && (n.ReservedMB != 128 || n.BotCount != 1 || n.TotalMB != 1004)) ||
			(!mine && (n.ReservedMB != 0 || n.BotCount != 0)) {
			t.Fatalf("%s", r.body)
		}
	}
	if r := f.do("DELETE", "/api/nodes/"+f.node.ID, nil, nil); r.code != http.StatusConflict {
		t.Fatalf("delete with bots: %d", r.code)
	}
	if r := f.do("DELETE", "/api/nodes/"+created.Node.ID, nil, nil); r.code != 200 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if r := f.do("DELETE", "/api/nodes/zz", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("bad id: %d", r.code)
	}
}

func TestCreateBotRollbackOnAgentError(t *testing.T) {
	f := setup(t, 1<<20)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	a.Handle(func(env protocol.Envelope) (any, error) { return nil, errors.New("Arquivo de entrada inválido.") })
	f.login()
	up := f.uploadID(nodeZip)
	r := f.doJSON("POST", "/api/bots", map[string]any{"uploadId": up, "name": "X", "language": "node",
		"entry": "index.js", "memoryMb": 128, "nodeId": f.node.ID, "env": map[string]string{"A": "b"}})
	if r.code != 400 || r.errMsg(t) != "Arquivo de entrada inválido." {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 0 {
		t.Fatal("bot row kept")
	}
	ents, _ := os.ReadDir(filepath.Join(f.up.Dir, "bots"))
	if len(ents) != 0 {
		t.Fatal("promoted zip kept")
	}
}

func TestCreateBotValidation(t *testing.T) {
	f := setup(t, 1<<20)
	okAgent(f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}))
	f.login()
	up := f.uploadID(nodeZip)
	base := func() map[string]any {
		return map[string]any{"uploadId": up, "name": "ok", "language": "node", "entry": "index.js", "memoryMb": 128, "nodeId": "auto"}
	}
	cases := []func(m map[string]any){
		func(m map[string]any) { m["uploadId"] = "../../../etc/passwd" },
		func(m map[string]any) { m["uploadId"] = "0123456789abcdef0123456789abcdef" },
		func(m map[string]any) { m["name"] = "   " },
		func(m map[string]any) { m["name"] = strings.Repeat("é", 41) },
		func(m map[string]any) { m["language"] = "ruby" },
		func(m map[string]any) { m["memoryMb"] = 31 },
		func(m map[string]any) { m["memoryMb"] = 901 },
		func(m map[string]any) { m["entry"] = "" },
		func(m map[string]any) { m["nodeId"] = "../x" },
		func(m map[string]any) { m["env"] = map[string]string{"A-B": "x"} },
	}
	for i, mod := range cases {
		m := base()
		mod(m)
		r := f.doJSON("POST", "/api/bots", m)
		if r.code != 400 || r.errMsg(t) == "" {
			t.Fatalf("case %d: %d %s", i, r.code, r.body)
		}
	}
	if r := f.doJSON("POST", "/api/bots", base()); r.code != 201 {
		t.Fatalf("valid: %d %s", r.code, r.body)
	}
}

func TestDeleteBot(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.login()
	if r := f.do("DELETE", "/api/bots/abcd1234", nil, nil); r.code != http.StatusServiceUnavailable ||
		r.errMsg(t) != "A máquina está offline; tente novamente quando ela voltar." {
		t.Fatalf("offline: %d %s", r.code, r.body)
	}
	if _, err := f.st.GetBot("abcd1234"); err != nil {
		t.Fatal("row deleted while offline")
	}
	okAgent(f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}))
	if r := f.do("DELETE", "/api/bots/abcd1234", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if _, err := f.st.GetBot("abcd1234"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("row kept")
	}
}

func TestPatchBot(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	var fail atomic.Bool
	fail.Store(true)
	a.Handle(func(env protocol.Envelope) (any, error) {
		if fail.Load() {
			return nil, errors.New("Recusado.")
		}
		return struct{}{}, nil
	})
	f.login()
	if r := f.doJSON("PATCH", "/api/bots/abcd1234", map[string]any{"memoryMb": 256}); r.code != 400 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if b, _ := f.st.GetBot("abcd1234"); b.MemoryMB != 128 {
		t.Fatal("db updated before agent accepted")
	}
	fail.Store(false)
	if r := f.doJSON("PATCH", "/api/bots/abcd1234", map[string]any{"memoryMb": 256, "name": "Novo"}); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if b, _ := f.st.GetBot("abcd1234"); b.MemoryMB != 256 || b.Name != "Novo" || b.Entry != "index.js" {
		t.Fatalf("%+v", b)
	}
}

func TestUpdateRestoresStatusOnFailure(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004,
		Bots: []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}})
	a.Handle(func(env protocol.Envelope) (any, error) { return nil, errors.New("Ocupado.") })
	f.login()
	up := f.uploadID(nodeZip)
	r := f.doJSON("POST", "/api/bots/abcd1234/update", map[string]any{"uploadId": up, "overwrite": []string{"data.db"}})
	if r.code != 400 || r.errMsg(t) != "Ocupado." {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if b, _ := f.st.GetBot("abcd1234"); b.Status != protocol.StatusRunning {
		t.Fatalf("status %s", b.Status)
	}
}

func TestActionsAndInstallLog(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004,
		Bots: []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}})
	okAgent(a)
	f.login()
	for _, act := range []string{"stop", "start", "restart", "restore"} {
		if r := f.do("POST", "/api/bots/abcd1234/"+act, nil, nil); r.code != 200 {
			t.Fatalf("%s: %d %s", act, r.code, r.body)
		}
	}
	if r := f.do("POST", "/api/bots/nonexist/start", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("missing bot: %d", r.code)
	}
	a.Send(protocol.TypeLog, protocol.LogLine{BotID: "abcd1234", Source: "install", Line: "npm ok"})
	waitFor(t, func() bool { return len(f.h.InstallLog("abcd1234")) == 1 })
	var out struct {
		Lines []protocol.LogLine `json:"lines"`
	}
	f.do("GET", "/api/bots/abcd1234/install-log", nil, nil).json(t, &out)
	if len(out.Lines) != 1 || out.Lines[0].Line != "npm ok" {
		t.Fatalf("%+v", out)
	}
}

func TestRestoreClearsInstallLog(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004,
		Bots: []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}})
	okAgent(a)
	f.login()
	a.Send(protocol.TypeLog, protocol.LogLine{BotID: "abcd1234", Source: "install", Line: "instalação antiga"})
	waitFor(t, func() bool { return len(f.h.InstallLog("abcd1234")) == 1 })
	if r := f.do("POST", "/api/bots/abcd1234/restore", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	if lines := f.h.InstallLog("abcd1234"); len(lines) != 0 {
		t.Fatalf("old install lines kept: %+v", lines)
	}
}

// promoteZip gives bot id a stored zip, as a real creation would.
func (f *fixture) promoteZip(id string) string {
	f.t.Helper()
	up := f.uploadID(nodeZip)
	v, err := f.up.Promote(up, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.up.VersionPath(id, v.ID)
}

func TestForceDeleteBotOnlyWhenNodeOffline(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.login()
	zip := f.promoteZip("abcd1234")
	if err := f.st.SetEnv("abcd1234", map[string]string{"TOKEN": "x"}); err != nil {
		t.Fatal(err)
	}
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004,
		Bots: []protocol.BotState{{ID: "abcd1234", Status: protocol.StatusRunning}}})
	okAgent(a)
	if r := f.do("DELETE", "/api/bots/abcd1234?force=1", nil, nil); r.code != http.StatusConflict || r.errMsg(t) == "" {
		t.Fatalf("online force delete: %d %s", r.code, r.body)
	}
	if _, err := f.st.GetBot("abcd1234"); err != nil {
		t.Fatal("row deleted while the node is online")
	}
	a.Close()
	waitFor(t, func() bool { return !f.h.Online(f.node.ID) })
	if r := f.do("DELETE", "/api/bots/abcd1234", nil, nil); r.code != http.StatusServiceUnavailable {
		t.Fatalf("plain delete while offline: %d %s", r.code, r.body)
	}
	if r := f.do("DELETE", "/api/bots/abcd1234?force=1", nil, nil); r.code != 200 {
		t.Fatalf("offline force delete: %d %s", r.code, r.body)
	}
	if _, err := f.st.GetBot("abcd1234"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("row kept")
	}
	if env, err := f.st.GetEnv("abcd1234"); err != nil || len(env) != 0 {
		t.Fatalf("env kept: %v %v", env, err)
	}
	if _, err := os.Stat(zip); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("zip kept")
	}
	// Its files on the machine are tombstoned: deleted when the machine reconnects.
	if ids, _ := f.st.ListTombstones(f.node.ID); len(ids) != 1 || ids[0] != "abcd1234" {
		t.Fatalf("tombstones %v", ids)
	}
}

func TestCreateBotDeployFailureTombstonesTheCopy(t *testing.T) {
	f := setup(t, 1<<20)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	var mu sync.Mutex
	var deletes []string
	a.Handle(func(env protocol.Envelope) (any, error) {
		switch env.Type {
		case protocol.TypeDeploy:
			return nil, errors.New("Falha ao instalar.")
		case protocol.TypeDelete:
			var ref protocol.BotRef
			_ = env.Decode(&ref)
			mu.Lock()
			deletes = append(deletes, ref.BotID)
			n := len(deletes)
			mu.Unlock()
			if n == 1 {
				return nil, errors.New("ocupado") // the first try fails: the tombstone stays
			}
		}
		return struct{}{}, nil
	})
	f.login()
	up := f.uploadID(nodeZip)
	r := f.doJSON("POST", "/api/bots", map[string]any{"uploadId": up, "name": "Meu bot", "language": "node",
		"entry": "index.js", "memoryMb": 128, "nodeId": f.node.ID})
	if r.code == http.StatusCreated {
		t.Fatalf("create %d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 0 {
		t.Fatal("bot kept")
	}
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(deletes) == 1 })
	ids, _ := f.st.ListTombstones(f.node.ID)
	if len(ids) != 1 || ids[0] != deletes[0] {
		t.Fatalf("tombstones %v, deletes %v", ids, deletes)
	}
	// The next connection of the machine deletes it and clears the tombstone.
	a.Close()
	waitFor(t, func() bool { return !f.h.Online(f.node.ID) })
	f.agentWith(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}, func(protocol.Envelope) (any, error) { return struct{}{}, nil })
	waitFor(t, func() bool { ids, _ := f.st.ListTombstones(f.node.ID); return len(ids) == 0 })
}

func TestDeleteNodeWithBotsOnlyWhenOffline(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	f.addBot("efgh5678", f.node.ID)
	f.login()
	zip := f.promoteZip("abcd1234")
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	okAgent(a)
	path := "/api/nodes/" + f.node.ID
	if r := f.do("DELETE", path, nil, nil); r.code != http.StatusConflict {
		t.Fatalf("with bots: %d %s", r.code, r.body)
	}
	if r := f.do("DELETE", path+"?withBots=1", nil, nil); r.code != http.StatusConflict || r.errMsg(t) == "" {
		t.Fatalf("online withBots: %d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 2 {
		t.Fatal("bots deleted while the node is online")
	}
	a.Close()
	waitFor(t, func() bool { return !f.h.Online(f.node.ID) })
	if r := f.do("DELETE", path+"?withBots=1", nil, nil); r.code != 200 {
		t.Fatalf("offline withBots: %d %s", r.code, r.body)
	}
	if bots, _ := f.st.ListBots(); len(bots) != 0 {
		t.Fatalf("bots kept: %+v", bots)
	}
	if nodes, _ := f.st.ListNodes(); len(nodes) != 0 {
		t.Fatal("node kept")
	}
	if _, err := os.Stat(zip); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("zip kept")
	}
	// The token is revoked: the agent can no longer connect.
	if _, resp, err := hubtest.Dial(f.srv.URL+"/api/agent/ws", f.token); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token accepted: %v", err)
	}
}

func TestDeleteNodeDropsLiveAgent(t *testing.T) {
	f := setup(t, 1<<20)
	f.login()
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	if r := f.do("DELETE", "/api/nodes/"+f.node.ID, nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	waitFor(t, func() bool { return !f.h.Online(f.node.ID) })
	if _, err := a.Expect("never", 3*time.Second); !errors.Is(err, hubtest.ErrClosed) {
		t.Fatalf("agent connection still open: %v", err)
	}
}

func TestLoginProgressiveDelay(t *testing.T) {
	unit := 60 * time.Millisecond
	f := setupWith(t, 1<<20, func(c *api.Config) { c.LoginDelayUnit = unit })
	for i := 1; i <= 3; i++ {
		start := time.Now()
		r := f.doJSON("POST", "/api/login", map[string]string{"password": "errada-errada-errada"})
		el := time.Since(start)
		if r.code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, r.code)
		}
		if el < time.Duration(i)*unit {
			t.Fatalf("attempt %d answered after %v, want at least %v", i, el, time.Duration(i)*unit)
		}
	}
	start := time.Now()
	f.login()
	if el := time.Since(start); el > 2*unit+200*time.Millisecond {
		// a successful login is not delayed (only the argon2 check)
		t.Logf("successful login took %v", el)
	}
}

func TestActionWritesOnlyEnabled(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	a.Handle(func(env protocol.Envelope) (any, error) {
		if env.Type == protocol.TypeStop {
			// A settings PATCH lands while the stop is in flight.
			b, _ := f.st.GetBot("abcd1234")
			b.Name, b.MemoryMB = "Renomeado", 256
			if err := f.st.UpdateBot(b); err != nil {
				return nil, err
			}
		}
		return struct{}{}, nil
	})
	f.login()
	if r := f.do("POST", "/api/bots/abcd1234/stop", nil, nil); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	b, _ := f.st.GetBot("abcd1234")
	if b.Enabled || b.Name != "Renomeado" || b.MemoryMB != 256 {
		t.Fatalf("stale row written back: %+v", b)
	}
}

func TestUpdatePreviewCapped(t *testing.T) {
	f := setup(t, 1<<20)
	f.addBot("abcd1234", f.node.ID)
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	a.Handle(func(env protocol.Envelope) (any, error) {
		return protocol.PreviewUpdateResp{Conflicts: []string{"a.json", "b.json"}, ConflictCount: 1500,
			DataFiles: []string{"a.json"}, DataFileCount: 40000}, nil
	})
	f.login()
	up := f.uploadID(map[string]string{"package.json": "{}", "index.js": ""})
	r := f.doJSON("POST", "/api/bots/abcd1234/update/preview", map[string]string{"uploadId": up})
	var out struct {
		Conflicts     []string `json:"conflicts"`
		ConflictCount int      `json:"conflictCount"`
		DataFileCount int      `json:"dataFileCount"`
	}
	r.json(t, &out)
	if r.code != 200 || len(out.Conflicts) != 2 || out.ConflictCount != 1500 || out.DataFileCount != 40000 {
		t.Fatalf("%d %s", r.code, r.body)
	}
}

func TestPatchNode(t *testing.T) {
	f := setup(t, 1<<20)
	path := "/api/nodes/" + f.node.ID
	good := map[string]string{"name": "  Principal ", "description": "  VPS de SP ", "icon": "bi-cpu", "color": "#FF00AA", "account": ""}

	if r := f.doJSON("PATCH", path, good); r.code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", r.code)
	}
	f.login()
	if r := f.do("PATCH", path, strings.NewReader(`{}`), map[string]string{"Origin": "https://evil", "Content-Type": "application/json"}); r.code != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", r.code)
	}

	r := f.doJSON("PATCH", path, good)
	if r.code != 200 {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var v struct {
		ID, Name, Description, Icon, Color, IP string
	}
	r.json(t, &v)
	if v.ID != f.node.ID || v.Name != "Principal" || v.Description != "VPS de SP" || v.Icon != "bi-cpu" || v.Color != "#ff00aa" {
		t.Fatalf("%s", r.body)
	}
	r = f.do("GET", "/api/nodes", nil, nil)
	var list []struct {
		Name, Description, Icon, Color, IP string
	}
	r.json(t, &list)
	if len(list) != 1 || list[0].Name != "Principal" || list[0].Description != "VPS de SP" || list[0].Icon != "bi-cpu" || list[0].Color != "#ff00aa" {
		t.Fatalf("%s", r.body)
	}
	for _, k := range []string{`"ip"`, `"description"`, `"icon"`, `"color"`} {
		if !strings.Contains(string(r.body), k) {
			t.Fatalf("missing %s: %s", k, r.body)
		}
	}

	with := func(k, val string) map[string]string {
		m := map[string]string{"name": "ok", "description": "", "icon": "bi-hdd", "color": "#000000", "account": ""}
		m[k] = val
		return m
	}
	bad := []struct {
		body map[string]string
		msg  string
	}{
		{with("icon", "bi-<script>"), "Ícone inválido."},
		{with("icon", "fa-solid"), "Ícone inválido."},
		{with("color", "red"), "Cor inválida."},
		{with("color", "#12345"), "Cor inválida."},
		{with("description", strings.Repeat("é", 121)), "Descrição inválida (até 120 caracteres)."},
		{with("description", "a\x00b"), "Descrição inválida (até 120 caracteres)."},
		{with("name", "  "), "Informe um nome."},
	}
	for _, c := range bad {
		r := f.doJSON("PATCH", path, c.body)
		if r.code != http.StatusBadRequest || r.errMsg(t) != c.msg {
			t.Fatalf("%v: %d %s", c.body, r.code, r.body)
		}
	}
	if r := f.doJSON("PATCH", path, with("description", strings.Repeat("é", 120))); r.code != 200 {
		t.Fatalf("120 runes: %d %s", r.code, r.body)
	}
	for _, id := range []string{"zzzzzzzz", "zz", "Bad!"} {
		r := f.doJSON("PATCH", "/api/nodes/"+id, good)
		if r.code != http.StatusNotFound || r.errMsg(t) != "Máquina não encontrada." {
			t.Fatalf("%s: %d %s", id, r.code, r.body)
		}
	}
}

func TestAgentTunnelRoute(t *testing.T) {
	f := setup(t, 1<<20)
	if r := f.do("GET", "/api/agent/tunnel/"+protocol.NewTunnelID(), nil, nil); r.code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", r.code)
	}
	hdr := map[string]string{"Authorization": "Bearer " + f.token}
	if r := f.do("GET", "/api/agent/tunnel/"+protocol.NewTunnelID(), nil, hdr); r.code != http.StatusNotFound {
		t.Fatalf("unknown tunnel: %d", r.code)
	}
	a := f.agent(f.node.ID, f.token, protocol.Hello{TotalMB: 1004})
	a.Handle(func(env protocol.Envelope) (any, error) {
		var req protocol.TunnelOpenReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		go func() {
			c, _, err := hubtest.DialTunnel(f.srv.URL, req.TunnelID, f.token)
			if err == nil {
				_, _ = tunnel.NewWriter(context.Background(), c).Write([]byte("dados"))
				_ = tunnel.CloseOK(c)
			}
		}()
		return struct{}{}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := f.h.OpenTunnel(ctx, f.node.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelArchive})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(tunnel.NewReader(ctx, c))
	if err != nil || string(got) != "dados" {
		t.Fatalf("got %q, %v", got, err)
	}
}
