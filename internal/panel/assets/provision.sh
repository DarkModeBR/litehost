#!/usr/bin/env bash
# LiteHost: prepara uma máquina Ubuntu 22.04 vazia para rodar bots. Idempotente.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y ca-certificates curl gnupg build-essential pkg-config \
  python3 python3-venv python3-dev python3-pip ffmpeg libopus-dev \
  libcairo2-dev libpango1.0-dev libjpeg-dev libgif-dev librsvg2-dev

if ! command -v node >/dev/null 2>&1 || [ "$(node -v | cut -d. -f1)" != "v24" ]; then
  curl -fsSL https://deb.nodesource.com/setup_24.x | bash -
  apt-get install -y nodejs
fi

mkdir -p /etc/systemd/journald.conf.d
printf '[Journal]\nSystemMaxUse=300M\n' > /etc/systemd/journald.conf.d/litehost.conf
systemctl restart systemd-journald

mkdir -p /var/lib/litehost/bots /var/lib/litehost/agent /etc/litehost/env
chmod 0700 /etc/litehost/env
