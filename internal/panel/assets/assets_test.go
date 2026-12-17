package assets

import (
	"os/exec"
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
	if last := lastLine(s); last != `main "$@"` {
		t.Errorf("last line %q, want main \"$@\" (truncated download must not run)", last)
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

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n \t"), "\n")
	return lines[len(lines)-1]
}

func TestRenderedScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash não disponível")
	}
	s, err := AgentScript("https://x.duckdns.org")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"agent.sh": s, "provision.sh": ProvisionScript()} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(body)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("bash -n %s: %v\n%s", name, err, out)
		}
	}
}

func TestProvisionAptLock(t *testing.T) {
	p := ProvisionScript()
	for _, want := range []string{`DPkg::Lock::Timeout "600"`, "trap 'rm -f \"$APT_CONF\"' EXIT", "chmod 0755 /var/lib/litehost /var/lib/litehost/bots"} {
		if !strings.Contains(p, want) {
			t.Errorf("provision missing %q", want)
		}
	}
}

func TestOpenAgentBinaryMatches(t *testing.T) {
	b, err := AgentBinary()
	f, size, oerr := OpenAgentBinary()
	if (err == nil) != (oerr == nil) {
		t.Fatalf("AgentBinary err %v vs Open err %v", err, oerr)
	}
	if oerr == nil {
		defer f.Close()
		if size != int64(len(b)) {
			t.Fatalf("size %d vs %d", size, len(b))
		}
	}
}
