package webdist

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func fixture() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte("<html>INDEX</html>")},
		"assets/a-1.js": {Data: []byte("console.log(1)")},
	}
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestSPAFallback(t *testing.T) {
	h := newHandler(fixture(), false)
	for _, p := range []string{"/", "/qualquer", "/bots/abc123", "/index.html"} {
		rec := get(h, p)
		b, _ := io.ReadAll(rec.Body)
		if rec.Code != 200 || !strings.Contains(string(b), "INDEX") {
			t.Fatalf("%s: %d %q", p, rec.Code, b)
		}
		if rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: cache-control %q", p, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestAssetsCachedLong(t *testing.T) {
	rec := get(newHandler(fixture(), false), "/assets/a-1.js")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec.Body.String() != "console.log(1)" {
		t.Fatalf("body %q", rec.Body.String())
	}
}

func TestMissingAssetIs404(t *testing.T) {
	rec := get(newHandler(fixture(), false), "/assets/nope.js")
	if rec.Code != 404 {
		t.Fatalf("got %d", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	want := map[string]string{
		"Content-Security-Policy": "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
	}
	for _, p := range []string{"/", "/assets/a-1.js"} {
		rec := get(newHandler(fixture(), false), p)
		for k, v := range want {
			if rec.Header().Get(k) != v {
				t.Errorf("%s %s = %q", p, k, rec.Header().Get(k))
			}
		}
		if rec.Header().Get("Strict-Transport-Security") != "max-age=31536000" {
			t.Errorf("%s: HSTS missing in non-dev", p)
		}
	}
	if get(newHandler(fixture(), true), "/").Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS must not be set in dev")
	}
}

func TestNoFrontendBuild(t *testing.T) {
	rec := get(newHandler(fstest.MapFS{}, false), "/")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d", rec.Code)
	}
}
