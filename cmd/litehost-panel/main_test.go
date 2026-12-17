package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"litehost/internal/panel/auth"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/secret"
	"litehost/internal/panel/sites"
	"litehost/internal/panel/store"
)

func TestReadPassword(t *testing.T) {
	for in, want := range map[string]string{
		"senha-de-teste-123\n": "senha-de-teste-123", "senha-de-teste-123\r\n": "senha-de-teste-123",
		"senha-de-teste-123": "senha-de-teste-123", " com espaço \n": " com espaço ", "a\nb\n": "a",
	} {
		got, err := readPassword(strings.NewReader(in))
		if err != nil || got != want {
			t.Errorf("%q → %q, %v", in, got, err)
		}
	}
}

func TestValidDomain(t *testing.T) {
	for _, d := range []string{"localhost", "x.duckdns.org", "a-b.example.com"} {
		if !validDomain(d) {
			t.Errorf("%q rejected", d)
		}
	}
	for _, d := range []string{"", "X.duckdns.org", "-a.org", "a_b.org", "a.org/x", "a.org:80", "semponto", "a..org", "https://a.org"} {
		if validDomain(d) {
			t.Errorf("%q accepted", d)
		}
	}
}

func TestAppRouting(t *testing.T) {
	spa := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("SPA")) })
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("API:" + r.URL.Path)) })
	app := newApp(api, spa)
	for path, want := range map[string]string{"/qualquer": "SPA", "/": "SPA", "/api/nope": "API:/api/nope", "/install/agent.sh": "API:/install/agent.sh"} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Body.String() != want {
			t.Errorf("%s → %q, want %q", path, rec.Body.String(), want)
		}
	}
}

// TestRootRoutesSitesFirst: a bot site's host never reaches the panel's API or SPA (their
// sessions and CSP), whatever the path; the panel's own host still does.
// TestHTTPServerTimeouts: the visitor's side of panel and sites is bounded while it sends
// headers and while idle, never overall (WebSockets, long downloads and uploads).
func TestHTTPServerTimeouts(t *testing.T) {
	s := newHTTPServer(":0", http.NotFoundHandler())
	if s.ReadHeaderTimeout <= 0 || s.ReadHeaderTimeout > 30*time.Second || s.IdleTimeout <= 0 {
		t.Fatalf("header %v idle %v", s.ReadHeaderTimeout, s.IdleTimeout)
	}
	if s.ReadTimeout != 0 || s.WriteTimeout != 0 {
		t.Fatalf("read %v write %v would cut WebSockets and downloads", s.ReadTimeout, s.WriteTimeout)
	}
}

func TestRootRoutesSitesFirst(t *testing.T) {
	st := testStore(t, t.TempDir())
	reg, err := sites.NewRegistry(st)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st, "https://x.duckdns.org")
	spa := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("SPA")) })
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("API:" + r.URL.Path)) })
	root := newRoot("x.duckdns.org", reg, h, api, spa)
	for _, c := range []struct{ host, path, want string }{
		{"x.duckdns.org", "/", "SPA"},
		{"x.duckdns.org", "/api/me", "API:/api/me"},
		{"meubot.x.duckdns.org", "/api/me", ""},
		{"meubot.x.duckdns.org", "/install/agent.sh", ""},
		{"meubot.x.duckdns.org", "/", ""},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", c.path, nil)
		req.Host = c.host
		root.ServeHTTP(rec, req)
		if c.want != "" && rec.Body.String() != c.want {
			t.Errorf("%s%s → %q, want %q", c.host, c.path, rec.Body.String(), c.want)
		}
		if c.want == "" && (rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Site não encontrado")) {
			t.Errorf("%s%s reached the panel: %d %q", c.host, c.path, rec.Code, rec.Body.String())
		}
	}
}

var _ = fstest.MapFS{}

func runCmd(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	err := run(args, strings.NewReader(stdin), &out, &errb)
	return out.String(), errb.String(), err
}

func testStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestSetupResetAddNode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if _, _, err := runCmd(t, "curta\n", "setup", "--domain", "x.duckdns.org", "--data", dir); err == nil {
		t.Fatal("short password accepted")
	}
	if _, _, err := runCmd(t, "senha-de-teste-123\n", "setup", "--domain", "Inválido", "--data", dir); err == nil {
		t.Fatal("bad domain accepted")
	}
	if _, _, err := runCmd(t, "senha-de-teste-123\r\n", "setup", "--domain", "x.duckdns.org", "--data", dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
		t.Fatalf("data dir: %v %v", fi, err)
	}
	// second setup refuses
	if _, _, err := runCmd(t, "outra-senha-123456\n", "setup", "--domain", "x.duckdns.org", "--data", dir); err == nil || !strings.Contains(err.Error(), "Já configurado") {
		t.Fatalf("err %v", err)
	}
	if _, _, err := runCmd(t, "outra-senha-123456\n", "setup", "--force", "--domain", "y.duckdns.org", "--data", dir); err != nil {
		t.Fatal(err)
	}
	st := testStore(t, dir)
	h, _ := st.GetSetting("admin_hash")
	if !auth.VerifyPassword(h, "outra-senha-123456") {
		t.Fatal("password not stored")
	}
	if d, _ := st.GetSetting("domain"); d != "y.duckdns.org" {
		t.Fatalf("domain %q", d)
	}
	st.CreateSession("s1", timeFuture())
	st.Close()

	if _, _, err := runCmd(t, "terceira-senha-123\n", "reset-password", "--data", dir); err != nil {
		t.Fatal(err)
	}
	st = testStore(t, dir)
	if ok, _ := st.SessionValid("s1", timeNow()); ok {
		t.Fatal("sessions survived reset-password")
	}
	h, _ = st.GetSetting("admin_hash")
	if !auth.VerifyPassword(h, "terceira-senha-123") {
		t.Fatal("reset did not store")
	}
	st.Close()

	out, _, err := runCmd(t, "", "add-node", "--name", "vps1", "--local", "--data", dir)
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimSuffix(out, "\n")
	if len(tok) != 43 || strings.ContainsAny(tok, " \n") {
		t.Fatalf("stdout must be only the token, got %q", out)
	}
	st = testStore(t, dir)
	n, err := st.NodeByTokenHash(auth.HashToken(tok))
	if err != nil || n.Name != "vps1" || !n.IsLocal {
		t.Fatalf("%+v %v", n, err)
	}
}

func TestSubcommands(t *testing.T) {
	out, _, err := runCmd(t, "", "provision-script")
	if err != nil || !strings.Contains(out, "set -euo pipefail") {
		t.Fatalf("%v %q", err, out)
	}
	out, _, _ = runCmd(t, "", "--version")
	if strings.TrimSpace(out) != version {
		t.Fatalf("version %q", out)
	}
	if _, _, err := runCmd(t, "", "nada"); err == nil {
		t.Fatal("unknown subcommand accepted")
	}
}

func TestServeRequiresSetup(t *testing.T) {
	_, _, err := runCmd(t, "", "serve", "--data", filepath.Join(t.TempDir(), "d"))
	if err == nil || !strings.Contains(err.Error(), "litehost-panel setup") {
		t.Fatalf("err %v", err)
	}
}

func timeNow() time.Time    { return time.Now() }
func timeFuture() time.Time { return time.Now().Add(time.Hour) }

func TestOpenStoreModes(t *testing.T) {
	root := t.TempDir()
	os.Chmod(root, 0o755)
	parent := filepath.Join(root, "litehost")
	data := filepath.Join(parent, "panel")
	st, err := openStore(data)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if runtime.GOOS == "windows" {
		t.Skip("modos POSIX não são verificáveis no Windows (criação verificada acima)")
	}
	if m := modeOf(t, parent); m != 0o755 {
		t.Errorf("parent mode %o, want 755", m)
	}
	if m := modeOf(t, data); m != 0o700 {
		t.Errorf("data mode %o, want 700", m)
	}
	os.Chmod(data, 0o755) // an existing, looser data dir is tightened
	st, err = openStore(data)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if m := modeOf(t, data); m != 0o700 {
		t.Errorf("existing data mode %o, want 700", m)
	}
}

func modeOf(t *testing.T, p string) os.FileMode {
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}
