#!/usr/bin/env bash
# LiteHost: prepara uma máquina Ubuntu 22.04 vazia para rodar bots. Idempotente.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

# Máquinas novas seguram o lock do dpkg nos primeiros minutos (apt-daily, unattended-upgrades):
# espera até 10 min em vez de falhar. O drop-in vale também para o apt-get do NodeSource.
APT_CONF=/etc/apt/apt.conf.d/99litehost-lock
printf 'DPkg::Lock::Timeout "600";\n' > "$APT_CONF"
trap 'rm -f "$APT_CONF"' EXIT

apt-get -o DPkg::Lock::Timeout=600 update </dev/null
apt-get -o DPkg::Lock::Timeout=600 install -y ca-certificates curl gnupg build-essential pkg-config \
  python3 python3-venv python3-dev python3-pip ffmpeg libopus-dev \
  libcairo2-dev libpango1.0-dev libjpeg-dev libgif-dev librsvg2-dev </dev/null

if ! command -v node >/dev/null 2>&1 || [ "$(node -v | cut -d. -f1)" != "v24" ]; then
  curl -fsSL https://deb.nodesource.com/setup_24.x </dev/null | bash -
  apt-get -o DPkg::Lock::Timeout=600 install -y nodejs </dev/null
fi
case "$(node -v 2>/dev/null || true)" in
  v24.*) ;;
  *)
    echo "Erro: o Node.js 24 não foi instalado (node -v: $(node -v 2>/dev/null || echo ausente))." >&2
    echo "Remova o Node.js antigo (apt-get remove nodejs) e rode o instalador de novo." >&2
    exit 1
    ;;
esac

mkdir -p /etc/systemd/journald.conf.d
printf '[Journal]\nSystemMaxUse=300M\n' > /etc/systemd/journald.conf.d/litehost.conf
systemctl restart systemd-journald

mkdir -p /var/lib/litehost/bots /var/lib/litehost/agent /etc/litehost/env
chmod 0755 /var/lib/litehost /var/lib/litehost/bots
chmod 0700 /etc/litehost/env
