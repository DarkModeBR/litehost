# agentbin

`scripts/build.sh` (or `build.ps1`) writes the linux/amd64 agent here as `litehost-agent`.
That file is gitignored and embedded into the panel binary with `//go:embed agentbin`;
the panel serves it at `/install/litehost-agent`. Only this README is committed.
