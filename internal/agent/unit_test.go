package agent

import (
	"strings"
	"testing"

	"litehost/internal/protocol"
)

func lay() Layout { return DefaultLayout }

func TestRenderUnitNode(t *testing.T) {
	u, err := RenderUnit(protocol.BotSpec{ID: "abcd1234", Name: "Meu Bot", Language: protocol.LangNode, Entry: "src/bot.js", MemoryMB: 128}, lay())
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"Description=LiteHost bot Meu Bot (abcd1234)",
		"ExecStart=/usr/bin/node src/bot.js",
		"MemoryMax=128M", "MemorySwapMax=64M",
		"User=lh-abcd1234", "Group=lh-abcd1234",
		"WorkingDirectory=/var/lib/litehost/bots/abcd1234/app",
		"ReadWritePaths=/var/lib/litehost/bots/abcd1234/app /var/lib/litehost/bots/abcd1234/home",
		`Environment="HOME=/var/lib/litehost/bots/abcd1234/home" "NODE_ENV=production" "PYTHONUNBUFFERED=1"`,
		"EnvironmentFile=-/etc/litehost/env/abcd1234.env",
		"StartLimitIntervalSec=300", "StartLimitBurst=5", "Restart=on-failure", "RestartSec=5",
		"NoNewPrivileges=yes", "PrivateTmp=yes", "ProtectSystem=strict", "ProtectHome=yes",
		"SyslogIdentifier=lh-abcd1234", "WantedBy=multi-user.target",
	} {
		if !strings.Contains(u, w) {
			t.Errorf("missing %q in:\n%s", w, u)
		}
	}
}

func TestRenderUnitPython(t *testing.T) {
	u, err := RenderUnit(protocol.BotSpec{ID: "abcd1234", Name: "x", Language: protocol.LangPython, Entry: "./bot.py", MemoryMB: 64}, lay())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u, "ExecStart=/var/lib/litehost/bots/abcd1234/app/.venv/bin/python -u bot.py\n") {
		t.Errorf("bad exec:\n%s", u)
	}
}

func TestRenderUnitQuotesSpaces(t *testing.T) {
	u, err := RenderUnit(protocol.BotSpec{ID: "abcd1234", Name: "x", Language: protocol.LangNode, Entry: "my bot/a.js", MemoryMB: 64}, lay())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u, `ExecStart=/usr/bin/node "my bot/a.js"`+"\n") {
		t.Errorf("not quoted:\n%s", u)
	}
}

func TestRenderUnitNameSanitised(t *testing.T) {
	u, err := RenderUnit(protocol.BotSpec{ID: "abcd1234", Name: "a\nExecStart=/bin/sh %n\t", Language: protocol.LangNode, Entry: "a.js", MemoryMB: 64}, lay())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(u, "\nExecStart=") != 1 || strings.Contains(u, "%n") ||
		!strings.Contains(u, "Description=LiteHost bot aExecStart=/bin/sh n (abcd1234)\n") {
		t.Errorf("name not sanitised:\n%s", u)
	}
}

func TestRenderUnitRejects(t *testing.T) {
	base := protocol.BotSpec{ID: "abcd1234", Name: "x", Language: protocol.LangNode, Entry: "a.js", MemoryMB: 128}
	for _, e := range []string{"../x.js", "/etc/x.js", "", "a/../../x.js", "a\\b.js", "a\nb.js", `a"b.js`, "a%b.js", "a$b.js", "a;b.js", ".", "a\x00b"} {
		s := base
		s.Entry = e
		if _, err := RenderUnit(s, lay()); err == nil {
			t.Errorf("entry %q accepted", e)
		}
	}
	s := base
	s.MemoryMB = 31
	if _, err := RenderUnit(s, lay()); err == nil {
		t.Error("memory 31 accepted")
	}
	s = base
	s.ID = "../etc"
	if _, err := RenderUnit(s, lay()); err == nil {
		t.Error("bad id accepted")
	}
	s = base
	s.Language = "ruby"
	if _, err := RenderUnit(s, lay()); err == nil {
		t.Error("bad language accepted")
	}
}

func TestRenderEnvFile(t *testing.T) {
	got, err := RenderEnvFile(map[string]string{"TOKEN": `a"b\c$d #e 'f`, "A": "1"})
	if err != nil {
		t.Fatal(err)
	}
	want := "A=\"1\"\nTOKEN=\"a\\\"b\\\\c$d #e 'f\"\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestRenderEnvFileRejects(t *testing.T) {
	for _, m := range []map[string]string{{"1BAD": "x"}, {"A-B": "x"}, {"A": "x\ny"}, {"A": "x\ry"}, {"A": "x\x00y"}} {
		if _, err := RenderEnvFile(m); err == nil {
			t.Errorf("%v accepted", m)
		}
	}
}
