#!/usr/bin/env bash
# Builds the web UI, the linux/amd64 agent (embedded into the panel) and the panel.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0
FLAGS=(-trimpath -ldflags "-s -w -X main.version=${VERSION}")

(cd web && npm ci && npm run build)

DIST=internal/panel/webdist/dist
find "$DIST" -mindepth 1 ! -name .gitkeep -delete
cp -r web/dist/. "$DIST/"

mkdir -p dist internal/panel/assets/agentbin
go build "${FLAGS[@]}" -o internal/panel/assets/agentbin/litehost-agent ./cmd/litehost-agent
cp internal/panel/assets/agentbin/litehost-agent dist/litehost-agent
go build "${FLAGS[@]}" -o dist/litehost-panel ./cmd/litehost-panel
echo "Pronto: dist/litehost-panel (${VERSION})"
