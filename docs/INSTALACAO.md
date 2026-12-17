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

Conecte na VPS principal por SSH e rode:

```bash
curl -fsSL https://raw.githubusercontent.com/DarkModeBR/litehost/main/scripts/install-panel.sh | sudo bash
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
- **O site do bot mostra "não está respondendo":** confira se o bot está ligado e se escuta em `process.env.PORT` / `os.environ['PORT']` no endereço `127.0.0.1` ou `0.0.0.0` (veja "Site do bot" abaixo). O log do bot (aba Console) mostra se ele subiu o servidor.

## Site do bot

Se o bot tem um servidor web próprio (um painel do bot, uma página de status, webhooks, socket.io), o LiteHost publica esse servidor em `https://<nome>.<dominio>`, por exemplo `https://meu-bot.litehost.duckdns.org`. O DuckDNS já resolve os subdomínios para o mesmo IP, então não há nada a configurar fora do painel.

1. No bot, vá em **Configurações → Site do bot** e ligue a chave.
2. Escolha o **endereço** (de 1 a 32 letras minúsculas, números ou hífens; `www`, `api`, `painel`, `admin` e `mail` são reservados; cada endereço é de um bot só) e a **porta** em que o bot escuta (de 1024 a 65535, padrão 3000; não pode repetir entre bots da mesma máquina com site ligado).
3. Salve. Se o bot estiver ligado, clique em **Reiniciar bot** no aviso que aparece, para ele usar a porta nova.
4. Use **Abrir site**. Na primeira visita o painel pede o certificado HTTPS ao Let's Encrypt; isso leva alguns segundos.

**O bot precisa escutar na porta que o painel passa em `PORT`:** `process.env.PORT` no Node.js, `os.environ['PORT']` no Python. Com o site ligado, o painel define `PORT=<porta>` para o bot, no lugar de um `PORT` que você tenha posto em Variáveis (o seu valor volta a valer quando o site for desligado). Escute em `127.0.0.1` (ou `0.0.0.0`), **não** em `localhost`: em versões novas do Node.js, `localhost` pode virar só IPv6 (`::1`) e o painel não alcança o bot.

```js
app.listen(process.env.PORT, '127.0.0.1')
```

```python
app.run(host='127.0.0.1', port=int(os.environ['PORT']))
```

Como funciona e o que esperar:

- O visitante fala com o painel; o painel leva a conexão até a máquina do bot pelo próprio agente (nenhuma porta nova é aberta nas VPS). WebSocket funciona (socket.io incluído). Cada site aceita até 64 conexões ao mesmo tempo.
- O bot recebe os cabeçalhos `X-Forwarded-For` (IP do visitante), `X-Forwarded-Proto` (`https`) e `X-Forwarded-Host`, e o `Host` original.
- O site fica em outro endereço que o painel: o login do painel nunca chega ao bot, e os cookies que o site do bot criar não valem no painel.
- Bot desligado, reiniciando, sem escutar na porta, ou máquina offline: o visitante vê uma página "Este site não está respondendo agora" (erro 502). Endereço que não existe ou site desligado: página "Site não encontrado" (404).
- Ao **mover** o bot ou **restaurar em outra máquina**, o site vai junto. Se outro bot da máquina de destino já usar a mesma porta com o site ligado, o painel recusa a mudança e avisa; troque a porta de um dos dois antes.
- Ligar, desligar ou trocar a porta precisa da máquina do bot online (o painel atualiza o `PORT` dela na hora). Trocar só o endereço não mexe no bot.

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
