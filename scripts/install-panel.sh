#!/usr/bin/env bash
# LiteHost: instala (ou atualiza) o painel nesta máquina (Ubuntu 22.04).
# Uso: curl -fsSL https://raw.githubusercontent.com/DarkModeBR/litehost/main/scripts/install-panel.sh | sudo bash
# Recuperar o painel numa VPS nova a partir de um backup do painel (veja docs/INSTALACAO.md):
#   curl -fsSL .../install-panel.sh | sudo LITEHOST_RESTORE=/root/painel.zip bash
set -euo pipefail

REPO="${LITEHOST_REPO:-DarkModeBR/litehost}"

# Tudo dentro de main(), chamado na última linha: um download cortado não executa nada.
main() {
  local data=/var/lib/litehost/panel
  local marker=$data/.installed
  local bin=/usr/local/bin
  local tmp="" tmp2="" newpanel="" domain="" pw1="" pw2="" token="" yn="" configured=0
  local restore="${LITEHOST_RESTORE:-}" resolved="" myip=""

  trap 'rm -f "${tmp:-}" "${tmp2:-}" "${newpanel:-}"; unset pw1 pw2 token' EXIT

  if [ "$REPO" = "__LITEHOST_REPO__" ] || ! [[ "$REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]]; then
    echo "Erro: repositório não definido. Rode com LITEHOST_REPO=<usuario>/<repo> (ex.: sudo LITEHOST_REPO=fulano/litehost bash)." >&2
    exit 1
  fi
  if [ "$(id -u)" -ne 0 ]; then
    echo "Erro: rode este script como root (use sudo)." >&2
    exit 1
  fi
  if [ ! -d /run/systemd/system ] || ! command -v systemctl >/dev/null 2>&1; then
    echo "Erro: esta máquina não usa systemd." >&2
    exit 1
  fi
  if ! grep -q '^ID=ubuntu' /etc/os-release 2>/dev/null || ! grep -q '^VERSION_ID="22.04"' /etc/os-release 2>/dev/null; then
    echo "Erro: este instalador foi feito para Ubuntu 22.04." >&2
    exit 1
  fi
  if ! command -v curl >/dev/null 2>&1; then
    echo "Erro: o curl não está instalado (apt-get install -y curl)." >&2
    exit 1
  fi

  # Baixa um asset da última release para um arquivo temporário ao lado do destino (em $tmp).
  fetch() { # $1 = nome do asset
    tmp="$(mktemp "$bin/.litehost-dl.XXXXXX")"
    curl -fsSL -o "$tmp" "https://github.com/$REPO/releases/latest/download/$1"
    if [ ! -s "$tmp" ]; then
      echo "Erro: o download de $1 veio vazio." >&2
      exit 1
    fi
    chmod 0755 "$tmp"
  }
  download() { # $1 = nome do asset, $2 = destino
    fetch "$1"
    mv -f "$tmp" "$2"
    tmp=""
  }

  if [ -f "$marker" ]; then
    configured=1
  fi

  # LITEHOST_RESTORE: o zip de um backup do painel ("Baixar agora" em Configurações, ou uma
  # cópia de /var/lib/litehost/panel-backups/ da máquina que guarda os backups do painel).
  if [ -n "$restore" ]; then
    if [ ! -f "$restore" ] || [ ! -r "$restore" ] || [ ! -s "$restore" ]; then
      echo "Erro: LITEHOST_RESTORE=$restore não é um arquivo legível." >&2
      exit 1
    fi
    restore="$(readlink -f "$restore")"
    if [ "$configured" -eq 1 ]; then
      echo "Erro: o painel já está instalado nesta máquina; LITEHOST_RESTORE só vale numa instalação nova." >&2
      echo "Para restaurar por cima do painel atual (os arquivos atuais ficam guardados):" >&2
      echo "  sudo systemctl stop litehost-panel" >&2
      echo "  sudo litehost-panel restore-backup --force --data $data $restore" >&2
      echo "  sudo chown -R litehost:litehost $data && sudo systemctl start litehost-panel" >&2
      exit 1
    fi
  fi

  # ---------------- atualização: só troca os binários e reinicia ----------------
  if [ "$configured" -eq 1 ]; then
    echo "Painel já configurado: atualizando os binários."
    # Prepara tudo em arquivos temporários; só mexe nos serviços se o download e a extração deram certo.
    fetch litehost-panel
    newpanel="$tmp"
    tmp=""
    tmp2="$bin/.litehost-agent.new"
    "$newpanel" extract-agent "$tmp2"
    if [ ! -s "$tmp2" ]; then
      echo "Erro: não consegui extrair o agente." >&2
      exit 1
    fi
    systemctl stop litehost-panel.service litehost-agent.service 2>/dev/null || true
    mv -f "$newpanel" "$bin/litehost-panel"
    mv -f "$tmp2" "$bin/litehost-agent"
    newpanel=""
    tmp2=""
    systemctl start litehost-panel.service
    systemctl start litehost-agent.service 2>/dev/null || true
    echo "Atualização concluída."
    return 0
  fi

  # ---------------- instalação nova ----------------
  # Restaurando um backup, o domínio vem do backup e a senha é a do painel antigo: nada é perguntado.
  if [ -z "$restore" ]; then
    if [ ! -r /dev/tty ]; then
      echo "Erro: não consegui abrir o terminal para perguntar o domínio e a senha. Rode por SSH em um terminal interativo." >&2
      exit 1
    fi

    printf 'Domínio do painel (ex.: meupainel.duckdns.org): ' >/dev/tty
    read -r domain </dev/tty
    domain="${domain,,}"
    if ! [[ "$domain" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$ ]]; then
      echo "Erro: domínio inválido." >&2
      exit 1
    fi
    if [[ "$domain" != *.duckdns.org ]]; then
      printf 'Esse domínio não termina em .duckdns.org. Continuar mesmo assim? [s/N] ' >/dev/tty
      read -r yn </dev/tty
      case "$yn" in s | S | sim | SIM) ;; *) echo "Cancelado." >&2; exit 1 ;; esac
    fi

    while :; do
      printf 'Senha do painel (mínimo 12 caracteres; não aparece ao digitar): ' >/dev/tty
      IFS= read -rs pw1 </dev/tty
      printf '\n' >/dev/tty
      printf 'Repita a senha: ' >/dev/tty
      IFS= read -rs pw2 </dev/tty
      printf '\n' >/dev/tty
      if [ "$pw1" != "$pw2" ]; then
        echo "As senhas não conferem. Tente de novo." >/dev/tty
      elif [ "${#pw1}" -lt 12 ]; then
        echo "A senha precisa ter pelo menos 12 caracteres." >/dev/tty
      else
        break
      fi
    done
    unset pw2

    # O Let's Encrypt só emite o certificado se o nome apontar para esta máquina e a porta 80 estiver aberta.
    resolved="$(getent ahostsv4 "$domain" | awk '{print $1; exit}' || true)"
    myip="$(curl -fsS --max-time 10 https://api.ipify.org 2>/dev/null || true)"
    if [ -z "$resolved" ] || [ -z "$myip" ] || [ "$resolved" != "$myip" ]; then
      echo "Aviso: $domain aponta para '${resolved:-nada}', mas o IP público desta máquina é '${myip:-desconhecido}'." >&2
      echo "O certificado HTTPS (Let's Encrypt) só será emitido quando o DuckDNS apontar para esta máquina e a porta 80 estiver aberta." >&2
      printf 'Continuar mesmo assim? [s/N] ' >/dev/tty
      read -r yn </dev/tty
      case "$yn" in s | S | sim | SIM) ;; *) echo "Cancelado." >&2; exit 1 ;; esac
    fi
  fi

  echo "==> Baixando o painel"
  download litehost-panel "$bin/litehost-panel"

  if [ -n "$restore" ]; then
    # Confere o zip inteiro agora (cada arquivo lido, CRC conferido), antes dos passos demorados.
    echo "==> Conferindo o backup do painel"
    if ! "$bin/litehost-panel" restore-backup --check "$restore" >/dev/null; then
      echo "Erro: $restore não é um backup do painel válido (veja a mensagem acima). Nada foi instalado." >&2
      exit 1
    fi
  fi

  echo "==> Preparando a máquina (pacotes, Node, etc.; pode demorar alguns minutos)"
  "$bin/litehost-panel" provision-script | bash

  echo "==> Abrindo as portas 80 e 443 no firewall da máquina"
  export DEBIAN_FRONTEND=noninteractive
  echo 'iptables-persistent iptables-persistent/autosave_v4 boolean false' | debconf-set-selections
  echo 'iptables-persistent iptables-persistent/autosave_v6 boolean false' | debconf-set-selections
  apt-get -o DPkg::Lock::Timeout=600 install -y iptables iptables-persistent </dev/null
  local port
  for port in 80 443; do
    # As imagens da Oracle terminam INPUT com um REJECT; -I coloca a regra acima dele.
    iptables -C INPUT -p tcp --dport "$port" -j ACCEPT 2>/dev/null ||
      iptables -I INPUT -p tcp --dport "$port" -j ACCEPT
  done
  netfilter-persistent save # as regras IPv6 não são alteradas

  echo "==> Criando o usuário e o diretório de dados"
  if ! id litehost >/dev/null 2>&1; then
    useradd --system --home-dir /var/lib/litehost --no-create-home --shell /usr/sbin/nologin litehost
  fi
  mkdir -p /var/lib/litehost "$data"
  chmod 0755 /var/lib/litehost
  chown litehost:litehost "$data"
  chmod 0700 "$data"

  if [ -n "$restore" ]; then
    echo "==> Restaurando o painel do backup (banco, chave das variáveis e certificados)"
    # Roda como root (o zip costuma ser só do root) e devolve tudo ao usuário litehost em seguida.
    # --force: sem o marcador, o que houver aqui é de uma instalação que não terminou; esses
    # arquivos ficam guardados com o sufixo .antes-restauracao-<data>.
    systemctl stop litehost-panel.service 2>/dev/null || true
    domain="$("$bin/litehost-panel" restore-backup --force --data "$data" "$restore")"
    chown -R litehost:litehost "$data"
    chmod 0700 "$data"
    if ! [[ "$domain" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$ ]]; then
      echo "Erro: o backup não trouxe um domínio válido ('$domain')." >&2
      exit 1
    fi
    echo "Domínio do painel restaurado: $domain"
    resolved="$(getent ahostsv4 "$domain" | awk '{print $1; exit}' || true)"
    myip="$(curl -fsS --max-time 10 https://api.ipify.org 2>/dev/null || true)"
    if [ -z "$resolved" ] || [ -z "$myip" ] || [ "$resolved" != "$myip" ]; then
      echo "Aviso: $domain aponta para '${resolved:-nada}', mas o IP público desta máquina é '${myip:-desconhecido}'." >&2
      echo "Atualize o IP no DuckDNS (https://www.duckdns.org) para '${myip:-o IP desta máquina}': o HTTPS e os agentes" >&2
      echo "só voltam quando o nome apontar para cá. A instalação continua." >&2
    fi
  else
    echo "==> Configurando o painel"
    # A senha vai por stdin (printf é builtin: não aparece em argv nem no ambiente).
    printf '%s\n' "$pw1" | runuser -u litehost -- "$bin/litehost-panel" setup --domain "$domain" --data "$data" --force
    unset pw1
  fi

  cat > /etc/systemd/system/litehost-panel.service <<UNIT
[Unit]
Description=LiteHost panel
After=network-online.target
Wants=network-online.target

[Service]
User=litehost
ExecStart=$bin/litehost-panel serve --data $data
Environment=GOMEMLIMIT=48MiB
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=$data
ProtectHome=true
PrivateTmp=true
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable litehost-panel.service
  systemctl restart litehost-panel.service

  echo "==> Registrando esta máquina como agente local"
  # Restaurando, a máquina do painel já existe no banco: ela ganha um token novo (o agente da VPS
  # antiga não entra mais) e mantém nome, conta e bots.
  local reuse=""
  if [ -n "$restore" ]; then
    reuse="--reuse-local"
  fi
  token="$(runuser -u litehost -- "$bin/litehost-panel" add-node --name principal --local ${reuse:+"$reuse"} --data "$data")"
  if ! [[ "$token" =~ ^[A-Za-z0-9_-]{43}$ ]]; then
    echo "Erro: o painel não devolveu um token válido." >&2
    exit 1
  fi
  mkdir -p /etc/litehost
  (
    umask 077
    printf '{"panelUrl":"https://%s","token":"%s"}\n' "$domain" "$token" >/etc/litehost/agent.json
  )
  chmod 0600 /etc/litehost/agent.json
  unset token

  "$bin/litehost-panel" extract-agent "$bin/litehost-agent.new"
  mv -f "$bin/litehost-agent.new" "$bin/litehost-agent"

  # Mesma unit que o /install/agent.sh do painel instala nas outras máquinas.
  cat > /etc/systemd/system/litehost-agent.service <<'UNIT'
[Unit]
Description=LiteHost agent
After=network-online.target
Wants=network-online.target

[Service]
User=root
ExecStart=/usr/local/bin/litehost-agent -config /etc/litehost/agent.json
Environment=GOMEMLIMIT=24MiB
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT

  # O agente local conecta em https://$domain. Antes do certificado existir, cada tentativa dele
  # faria o painel pedir uma nova validação ao Let's Encrypt, que bloqueia o nome por até uma
  # hora depois de 5 falhas. Por isso só ligamos o agente quando o HTTPS responde (401 = painel
  # no ar, sem sessão), esperando até ~2 min.
  echo "==> Esperando o HTTPS do painel responder (até ~2 min)"
  local code="" try
  for try in 1 2 3 4 5 6 7 8 9 10 11 12; do
    code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 "https://$domain/api/me" 2>/dev/null || true)"
    if [ "$code" = "401" ]; then
      break
    fi
    sleep 10
  done
  if [ "$code" != "401" ]; then
    echo "Aviso: https://$domain ainda não respondeu (o certificado HTTPS não foi emitido)." >&2
    echo "Confira se o DuckDNS aponta para o IP desta máquina e se as portas 80 e 443 estão abertas" >&2
    echo "na Security List da VCN (console da Oracle) e no firewall. O agente local será ligado mesmo assim." >&2
    echo "Atenção: depois de 5 falhas o Let's Encrypt bloqueia novas tentativas para este nome por até uma hora;" >&2
    echo "se isso acontecer, corrija o DNS/portas e espere: o painel emite o certificado sozinho depois." >&2
  fi
  systemctl daemon-reload
  systemctl enable litehost-agent.service
  systemctl restart litehost-agent.service

  # Marcador: só existe depois que tudo acima deu certo. Reexecutar passa a apenas atualizar.
  : >"$marker"
  chown litehost:litehost "$marker"

  # O zip do backup tem a chave que abre as variáveis dos bots: com o painel restaurado, ele
  # não fica nesta máquina (as cópias continuam na máquina que guarda os backups do painel).
  local removed=0
  if [ -n "$restore" ] && [ -f "$restore" ]; then
    if command -v shred >/dev/null 2>&1; then
      shred -u "$restore" && removed=1
    else
      rm -f "$restore" && removed=1
    fi
  fi

  echo
  echo "Painel pronto: https://$domain"
  if [ -n "$restore" ]; then
    echo "Painel restaurado do backup: a senha é a mesma do painel antigo (esqueceu? veja “Esqueci a senha” em docs/INSTALACAO.md)."
    echo "As outras máquinas reconectam sozinhas assim que o DuckDNS apontar para esta VPS."
    if [ "$removed" -eq 1 ]; then
      echo "O zip do backup ($restore) foi apagado desta máquina: ele tem a chave das variáveis dos bots."
    else
      echo "Apague o zip do backup desta máquina: sudo shred -u $restore"
    fi
  fi
  echo "Lembrete: abra as portas 80 e 443 (TCP, origem 0.0.0.0/0) na Security List da VCN no console da Oracle,"
  echo "senão o certificado não será emitido e o painel não abrirá. Veja docs/INSTALACAO.md."
  echo "O agente local conecta sozinho assim que o certificado HTTPS estiver ativo."
}

main "$@"
