package assets

import (
	"strings"
	"testing"
)

func TestAgentScriptHasOrigin(t *testing.T) {
	s, err := AgentScript("https://x.duckdns.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"panelUrl":"https://x.duckdns.org"`, "apt-get install", "ORIGIN='https://x.duckdns.org'",
		"set -euo pipefail", "{43}$", "umask 077", "Restart=always", "RestartSec=3",
		"Agente instalado. Ele já deve aparecer online no painel.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q", want)
		}
	}
	if strings.Contains(s, "{{") {
		t.Error("unrendered template action")
	}
	if strings.Count(s, "#!") != 1 {
		t.Error("provision shebang should be stripped")
	}
}

func TestAgentScriptRejectsBadOrigin(t *testing.T) {
	for _, o := range []string{"", "x.org", "https://a'b.org", "https://a.org;rm -rf /", "https://a\"b", "https://a b", "ftp://a.org", "https://a.org\n"} {
		if _, err := AgentScript(o); err == nil {
			t.Errorf("origin %q accepted", o)
		}
	}
	if _, err := AgentScript("http://127.0.0.1:8080"); err != nil {
		t.Errorf("dev origin rejected: %v", err)
	}
}

func TestProvisionScript(t *testing.T) {
	p := ProvisionScript()
	for _, want := range []string{"set -euo pipefail", "setup_24.x", "SystemMaxUse=300M", "chmod 0700 /etc/litehost/env", "DEBIAN_FRONTEND=noninteractive"} {
		if !strings.Contains(p, want) {
			t.Errorf("provision missing %q", want)
		}
	}
}

func TestAgentBinaryMissing(t *testing.T) {
	// Only the README is committed; a dev build may or may not have the binary.
	b, err := AgentBinary()
	if err != nil && err != ErrNoAgentBinary {
		t.Fatal(err)
	}
	if err == nil && len(b) == 0 {
		t.Fatal("empty binary without error")
	}
}
