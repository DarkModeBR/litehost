package agent

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"litehost/internal/protocol"
)

// cleanEntry validates a bot entry path (relative to the app dir) and returns
// it normalised, safe to place on a systemd ExecStart line.
func cleanEntry(entry string) (string, error) {
	if entry == "" {
		return "", errors.New("entry vazio")
	}
	for _, r := range entry {
		if unicode.IsControl(r) || strings.ContainsRune(`"\%$;`, r) {
			return "", fmt.Errorf("entry contém caractere inválido: %q", r)
		}
	}
	if strings.HasPrefix(entry, "/") {
		return "", errors.New("entry não pode ser absoluto")
	}
	for _, seg := range strings.Split(entry, "/") {
		if seg == ".." {
			return "", errors.New("entry não pode conter '..'")
		}
	}
	c := path.Clean(entry)
	if c == "." || c == ".." {
		return "", errors.New("entry inválido")
	}
	return c, nil
}

// cleanName makes a bot name safe for a single-line Description=.
func cleanName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) || r == '%' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// RenderUnit renders the hardened systemd unit for a bot.
func RenderUnit(spec protocol.BotSpec, lay Layout) (string, error) {
	if !protocol.ValidBotID(spec.ID) {
		return "", errors.New("id de bot inválido")
	}
	entry, err := cleanEntry(spec.Entry)
	if err != nil {
		return "", err
	}
	if spec.MemoryMB < 32 {
		return "", errors.New("memória mínima é 32 MB")
	}
	if strings.ContainsRune(entry, ' ') {
		entry = `"` + entry + `"`
	}
	id := spec.ID
	app := filepath.ToSlash(lay.AppDir(id))
	home := filepath.ToSlash(lay.HomeDir(id))
	var exec string
	switch spec.Language {
	case protocol.LangNode:
		exec = "/usr/bin/node " + entry
	case protocol.LangPython:
		exec = app + "/.venv/bin/python -u " + entry
	default:
		return "", fmt.Errorf("linguagem não suportada: %q", spec.Language)
	}
	user := UserName(id)
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	w("[Unit]")
	w("Description=LiteHost bot %s (%s)", cleanName(spec.Name), id)
	w("After=network-online.target")
	w("Wants=network-online.target")
	w("StartLimitIntervalSec=300")
	w("StartLimitBurst=5")
	w("")
	w("[Service]")
	w("Type=simple")
	w("User=%s", user)
	w("Group=%s", user)
	w("WorkingDirectory=%s", app)
	w(`Environment="HOME=%s" "NODE_ENV=production" "PYTHONUNBUFFERED=1"`, home)
	w("EnvironmentFile=-%s", filepath.ToSlash(lay.EnvPath(id)))
	w("ExecStart=%s", exec)
	w("Restart=on-failure")
	w("RestartSec=5")
	w("MemoryMax=%dM", spec.MemoryMB)
	w("MemorySwapMax=%dM", spec.MemoryMB/2)
	w("NoNewPrivileges=yes")
	w("PrivateTmp=yes")
	w("ProtectSystem=strict")
	w("ProtectHome=yes")
	w("ReadWritePaths=%s %s", app, home)
	w("StandardOutput=journal")
	w("StandardError=journal")
	w("SyslogIdentifier=%s", user)
	w("")
	w("[Install]")
	w("WantedBy=multi-user.target")
	return b.String(), nil
}

// RenderEnvFile renders a systemd EnvironmentFile with keys sorted and values
// double-quoted (only \ and " escaped).
func RenderEnvFile(env map[string]string) (string, error) {
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if !protocol.ValidEnvKey(k) {
			return "", fmt.Errorf("nome de variável inválido: %q", k)
		}
		if strings.ContainsAny(v, "\n\r\x00") {
			return "", fmt.Errorf("o valor de %s não pode conter quebra de linha", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(env[k])
		b.WriteString(k + `="` + v + "\"\n")
	}
	return b.String(), nil
}
