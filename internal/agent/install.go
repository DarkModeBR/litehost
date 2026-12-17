package agent

import (
	"fmt"
	"path/filepath"

	"litehost/internal/protocol"
)

const (
	nodeInstallScript   = `if [ -f package-lock.json ]; then npm ci --omit=dev; else npm install --omit=dev; fi`
	pythonInstallScript = `python3 -m venv .venv && if [ -f requirements.txt ]; then .venv/bin/pip install --no-cache-dir -r requirements.txt; elif [ -f pyproject.toml ]; then .venv/bin/pip install --no-cache-dir .; fi`
)

// InstallArgv builds the systemd-run command that installs a bot's
// dependencies as its own user, with memory and time limits.
func InstallArgv(spec protocol.BotSpec, lay Layout) ([]string, error) {
	if !protocol.ValidBotID(spec.ID) {
		return nil, fmt.Errorf("id de bot inválido: %q", spec.ID)
	}
	var script string
	switch spec.Language {
	case protocol.LangNode:
		script = nodeInstallScript
	case protocol.LangPython:
		script = pythonInstallScript
	default:
		return nil, fmt.Errorf("linguagem não suportada: %q", spec.Language)
	}
	u := UserName(spec.ID)
	app, home := filepath.ToSlash(lay.AppDir(spec.ID)), filepath.ToSlash(lay.HomeDir(spec.ID))
	return []string{
		"systemd-run", "--wait", "--pipe", "--quiet", "--collect",
		"--uid=" + u, "--gid=" + u,
		"--working-directory=" + app,
		"-p", "MemoryMax=768M", "-p", "MemorySwapMax=1536M", "-p", "RuntimeMaxSec=1200",
		// Same sandbox as the bot's own unit (M12): lifecycle scripts can write only app/ and
		// home/, get a private /tmp, and cannot gain privileges (setuid/setgid helpers such
		// as crontab) to start processes outside the bot's cgroup.
		"-p", "NoNewPrivileges=yes", "-p", "PrivateTmp=yes",
		"-p", "ProtectSystem=strict", "-p", "ProtectHome=yes",
		"-p", "ReadWritePaths=" + app + " " + home,
		"--setenv=HOME=" + home,
		"--", "/bin/sh", "-c", script,
	}, nil
}
