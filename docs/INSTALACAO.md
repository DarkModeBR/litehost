# Guia de instalação do LiteHost

Este guia leva você do zero até o painel no ar. Não precisa ser especialista em Linux: é copiar, colar e clicar.

Você vai precisar de:

- uma VPS Ubuntu 22.04 na Oracle para ser a **máquina principal** (onde o painel roda);
- acesso por SSH a ela (e às outras máquinas, se for usar mais de uma);
- uma conta gratuita no [DuckDNS](https://www.duckdns.org).

## 1. Criar o subdomínio no DuckDNS

1. Entre em https://www.duckdns.org e faça login.
2. No campo **domains**, digite um nome (ex.: `meupainel`) e clique em **add domain**. Seu endereço será `meupainel.duckdns.org`.
3. No campo **current ip** desse domínio, coloque o **IP público da VPS principal** (aparece no console da Oracle, na página da instância) e clique em **update ip**.
4. Anote o domínio completo. Você vai digitá-lo no instalador.

## 2. Liberar as portas 80 e 443 na Oracle

A Oracle bloqueia as portas por padrão. Sem isso o certificado HTTPS não é emitido.

1. No console da Oracle Cloud, abra o menu ☰ → **Networking** → **Virtual Cloud Networks**.
2. Clique na sua VCN.
3. Abra **Security Lists** e clique em **Default Security List for ...**.
4. Clique em **Add Ingress Rules** e preencha:
   - **Source CIDR:** `0.0.0.0/0`
   - **IP Protocol:** TCP
   - **Destination Port Range:** `80`
5. Clique em **Add Ingress Rules**. Repita o passo 4 com a porta `443`.

**Não apague** a regra da porta **22** (SSH) que já existe: é ela que permite você acessar a VPS.

## 3. Rodar o comando de instalação

Conecte na VPS principal por SSH e rode (troque `<seu-usuario>/<repo>` pelo repositório do LiteHost no GitHub):

```bash
curl -fsSL https://raw.githubusercontent.com/<seu-usuario>/<repo>/main/scripts/install-panel.sh | sudo LITEHOST_REPO=<seu-usuario>/<repo> bash
```

O instalador vai perguntar:

1. o domínio do DuckDNS (ex.: `meupainel.duckdns.org`);
2. a senha do painel, duas vezes (mínimo 12 caracteres; ela não aparece enquanto você digita).

Se o domínio ainda não apontar para esta máquina, ele avisa e pergunta se quer continuar. Leva alguns minutos (instala Node, Python, ffmpeg etc.). No fim aparece `Painel pronto: https://<seu-dominio>`.

## 4. Entrar no painel

Abra `https://<seu-dominio>` no navegador e entre com a senha escolhida. Na primeira visita o certificado é emitido, então pode levar alguns segundos. A máquina **principal** já aparece em **Máquinas**.

## 5. Adicionar as outras 7 máquinas

Em cada VPS extra (Ubuntu 22.04):

1. No painel, vá em **Máquinas → Adicionar máquina**, dê um nome e copie o comando exibido.
2. Conecte na VPS extra por SSH e cole o comando. Ele prepara a máquina e instala o agente.
3. Em instantes a máquina aparece como **online**.

## 6. Solução de problemas

- **Certificado não emitido / o site não abre:** confira se o DuckDNS aponta para o IP certo da VPS principal e se a porta **80** está liberada na Security List. Veja os logs: `journalctl -u litehost-panel -f`.
- **Máquina não aparece online:** na VPS dela, rode `systemctl status litehost-agent` e `journalctl -u litehost-agent -f`. Confirme que o domínio do painel abre no navegador.
- **Quero ver os logs do painel:** `journalctl -u litehost-panel -f`.

## Atualizar

Rode de novo o mesmo comando do passo 3. Em uma máquina já configurada ele não pergunta nada: só baixa a versão mais recente do painel e do agente local e reinicia os serviços. **Nas outras máquinas**, atualize só o agente, mantendo o token (troque `<dominio>` pelo seu domínio):

```bash
sudo curl -fsSL -o /usr/local/bin/litehost-agent.new https://<dominio>/install/litehost-agent && sudo chmod 0755 /usr/local/bin/litehost-agent.new && sudo mv /usr/local/bin/litehost-agent.new /usr/local/bin/litehost-agent && sudo systemctl restart litehost-agent
```

**Não** use "Adicionar máquina" para atualizar: ele serve só para máquinas novas. Rodar o comando dele de novo cria uma máquina duplicada e troca o token, deixando a antiga offline com os bots presos nela.

## Esqueci a senha

Na VPS principal:

```bash
sudo -u litehost litehost-panel reset-password --data /var/lib/litehost/panel
```

Digite a nova senha (mínimo 12 caracteres) e pressione Enter. Todas as sessões abertas são encerradas.

## Perguntas frequentes

**Meu bot precisa de uma biblioteca nativa (canvas, sharp, voz etc.).** As máquinas já vêm com compiladores, Python 3, ffmpeg, libopus, cairo, pango, jpeg, gif e rsvg. Se faltar algo, instale com `apt-get install` na máquina onde o bot roda.

**Quanta RAM cada bot pode usar?** Os bots dividem a RAM da máquina. Cada VPS tem cerca de 1 GB, e o sistema e o agente já consomem uma parte; na prática cabem poucos bots leves por máquina. Se um bot passar do limite, o sistema pode encerrá-lo; ele é reiniciado automaticamente.

**Por que 1 GB por VPS é pouco?** `npm install` e compilação de módulos nativos gastam muita memória. Prefira bots enxutos e espalhe-os entre as 8 máquinas. A máquina principal também roda o painel, então reserve mais folga nela.
