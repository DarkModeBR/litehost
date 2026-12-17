# LiteHost

Painel privado para hospedar bots do Discord em várias VPS pequenas (Ubuntu 22.04). Um painel web central (uma VPS, com HTTPS via Let's Encrypt e DuckDNS) controla agentes instalados nas outras máquinas.

## Recursos

- Criação, início, parada e reinício de bots (Node.js e Python), com envio de arquivos.
- Console e logs em tempo real.
- Variáveis de ambiente criptografadas.
- Várias máquinas (agentes) gerenciadas em um só lugar.
- Instalação com um comando e atualização pelo mesmo comando.

## Instalação

Veja o guia passo a passo em [docs/INSTALACAO.md](docs/INSTALACAO.md).

## Desenvolvimento

Requisitos: Go (ver `go.mod`) e Node 24.

```bash
# build completo (web + agente + painel) em dist/
bash scripts/build.sh          # Windows: scripts/build.ps1

# testes
go test ./...
cd web && npx vitest run

# modo dev: painel sem TLS, dados em .devdata/ (ignorado pelo git)
# 1) configura uma vez; a senha (mínimo 12 caracteres) vai pelo stdin
printf '%s\n' 'senha-de-dev-1234' | go run ./cmd/litehost-panel setup --domain localhost --data .devdata
# 2) sobe o painel em http://127.0.0.1:8080
go run ./cmd/litehost-panel serve --dev --data .devdata
cd web && npm run dev          # interface com recarregamento
```

Os releases são gerados pelo GitHub Actions ao criar uma tag `v*`.
