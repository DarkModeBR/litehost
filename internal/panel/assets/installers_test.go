package assets

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readPanelInstaller(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "install-panel.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// heredoc returns the body of the first `cat > <path> <<'UNIT'` / <<UNIT heredoc for path.
func heredoc(t *testing.T, script, path string) string {
	t.Helper()
	i := strings.Index(script, "cat > "+path+" <<")
	if i < 0 {
		t.Fatalf("no heredoc for %s", path)
	}
	rest := script[i:]
	start := strings.Index(rest, "\n") + 1
	end := strings.Index(rest[start:], "\nUNIT\n")
	if end < 0 {
		t.Fatalf("unterminated heredoc for %s", path)
	}
	return rest[start : start+end+1]
}

func TestAgentUnitIdenticalInBothInstallers(t *testing.T) {
	s, err := AgentScript("https://x.duckdns.org")
	if err != nil {
		t.Fatal(err)
	}
	a := heredoc(t, s, "/etc/systemd/system/litehost-agent.service")
	p := heredoc(t, readPanelInstaller(t), "/etc/systemd/system/litehost-agent.service")
	if a != p {
		t.Fatalf("agent unit differs:\nagent.sh:\n%s\ninstall-panel.sh:\n%s", a, p)
	}
	if !strings.Contains(a, "\nEnvironment=GOMEMLIMIT=24MiB\n") {
		t.Fatalf("agent unit without GOMEMLIMIT (R31):\n%s", a)
	}
}

func TestPanelUnitMemoryLimit(t *testing.T) {
	u := heredoc(t, readPanelInstaller(t), "/etc/systemd/system/litehost-panel.service")
	if !strings.Contains(u, "\nEnvironment=GOMEMLIMIT=48MiB\n") {
		t.Fatalf("panel unit without GOMEMLIMIT (R31):\n%s", u)
	}
}

func TestPanelInstallerPromptsAndDNS(t *testing.T) {
	s := readPanelInstaller(t)
	for _, want := range []string{
		"IFS= read -rs pw1 </dev/tty", "IFS= read -rs pw2 </dev/tty", // keep leading/trailing spaces
		`getent ahostsv4 "$domain"`, // an AAAA answer is not "this machine's IPv4"
	} {
		if !strings.Contains(s, want) {
			t.Errorf("install-panel.sh missing %q", want)
		}
	}
	if strings.Contains(s, "getent hosts ") {
		t.Error("getent hosts may return an IPv6 address")
	}
}

func TestPanelInstallerWaitsForHTTPSBeforeLocalAgent(t *testing.T) {
	s := readPanelInstaller(t)
	wait := strings.Index(s, `"https://$domain/api/me"`)
	enable := strings.Index(s, "systemctl enable litehost-agent.service")
	if wait < 0 || enable < 0 || wait > enable {
		t.Fatalf("the local agent must be enabled only after the HTTPS check (wait at %d, enable at %d)", wait, enable)
	}
	for _, want := range []string{"--max-time 10", `= "401"`, "Let's Encrypt", "uma hora"} {
		if !strings.Contains(s, want) {
			t.Errorf("install-panel.sh missing %q", want)
		}
	}
}

func TestAgentScriptChecksBinaryBeforeProvisioning(t *testing.T) {
	s, err := AgentScript("https://x.duckdns.org")
	if err != nil {
		t.Fatal(err)
	}
	check := strings.Index(s, `curl -fsI -o /dev/null "$ORIGIN/install/litehost-agent"`)
	apt := strings.Index(s, "apt-get -o DPkg::Lock::Timeout=600 update")
	if check < 0 || check > apt {
		t.Fatalf("binary pre-check must come before provisioning (check %d, apt %d)", check, apt)
	}
	dl := strings.Index(s, `curl -fsSL -o "$tmp" "$ORIGIN/install/litehost-agent"`)
	if dl < 0 || !strings.Contains(s[dl:], `if [ ! -s "$tmp" ]; then`) {
		t.Fatal("an empty agent download must be rejected")
	}
}

func TestProvisionVerifiesNode24(t *testing.T) {
	p := ProvisionScript()
	i := strings.Index(p, "setup_24.x")
	if i < 0 || !strings.Contains(p[i:], `case "$(node -v 2>/dev/null || true)" in`) || !strings.Contains(p[i:], "v24.*)") {
		t.Fatal("provision must verify node -v starts with v24. after installing")
	}
}

func TestPanelInstallerParses(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash não disponível")
	}
	cmd := exec.Command("bash", "-n")
	cmd.Stdin = strings.NewReader(readPanelInstaller(t))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n install-panel.sh: %v\n%s", err, out)
	}
}
