package api_test

import (
	"net/http"
	"strings"
	"testing"

	"litehost/internal/panel/assets"
)

func TestServeInstallScript(t *testing.T) {
	f := setup(t, 0)
	r := f.do("GET", "/install/agent.sh", nil, nil) // no session cookie
	if r.code != 200 {
		t.Fatalf("code %d: %s", r.code, r.body)
	}
	if !strings.Contains(string(r.body), `"panelUrl":"`+origin+`"`) {
		t.Fatalf("script lacks origin: %.200s", r.body)
	}
	if ct := r.hdr.Get("Content-Type"); !strings.HasPrefix(ct, "text/x-shellscript") {
		t.Fatalf("content-type %q", ct)
	}
}

func TestServeInstallBinary(t *testing.T) {
	f := setup(t, 0)
	r := f.do("GET", "/install/litehost-agent", nil, nil)
	bin, err := assets.AgentBinary()
	if err != nil {
		if r.code != http.StatusServiceUnavailable || r.errMsg(t) != "Binário do agente não incluído nesta build." {
			t.Fatalf("got %d %s", r.code, r.body)
		}
		return
	}
	if r.code != 200 || len(r.body) != len(bin) {
		t.Fatalf("got %d, %d bytes", r.code, len(r.body))
	}
}
