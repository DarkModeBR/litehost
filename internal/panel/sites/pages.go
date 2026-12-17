package sites

// The pages a visitor of a bot's site sees when the panel can't hand the request to the
// bot. Self-contained (inline CSS, system fonts, no external asset), in the panel's palette.

const pageStyle = `<style>
:root{color-scheme:dark}
*{box-sizing:border-box;margin:0}
body{min-height:100vh;display:grid;place-items:center;padding:24px;background:#0a0a0a;color:#fafafa;
font:15px/1.6 Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;
-webkit-font-smoothing:antialiased}
main{width:100%;max-width:460px;padding:32px 28px;border:1px solid #262626;border-radius:14px;background:#141414}
.code{display:inline-block;margin-bottom:18px;padding:3px 10px;border:1px solid #262626;border-radius:999px;
color:#a3a3a3;font:600 12px/1.6 "JetBrains Mono",ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;letter-spacing:.04em}
h1{margin-bottom:10px;font-size:20px;font-weight:600;letter-spacing:-.01em}
p{color:#a3a3a3}
p+p{margin-top:10px}
.foot{margin-top:22px;padding-top:16px;border-top:1px solid #262626;color:#a3a3a3;font-size:13px}
</style>`

const pageNotFound = `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>Site não encontrado</title>
` + pageStyle + `
</head>
<body>
<main>
<span class="code">404</span>
<h1>Site não encontrado</h1>
<p>Nenhum bot publica um site neste endereço. Confira se o endereço está certo.</p>
<p>Se o site é seu, ligue-o em Configurações → Site do bot, no painel.</p>
<p class="foot">Hospedado com LiteHost</p>
</main>
</body>
</html>
`

const pageBadGateway = `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>Site fora do ar</title>
` + pageStyle + `
</head>
<body>
<main>
<span class="code">502</span>
<h1>Este site não está respondendo agora</h1>
<p>O bot pode estar desligado ou reiniciando, ou a máquina dele está offline. Tente de novo em alguns instantes.</p>
<p>Se o site é seu, confira no painel se o bot está ligado e se ele escuta na porta configurada (process.env.PORT / os.environ['PORT']).</p>
<p class="foot">Hospedado com LiteHost</p>
</main>
</body>
</html>
`

const pageGatewayTimeout = `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>Site sem resposta</title>
` + pageStyle + `
</head>
<body>
<main>
<span class="code">504</span>
<h1>Este site demorou demais para responder</h1>
<p>O bot recebeu o pedido, mas não respondeu a tempo. Tente de novo em alguns instantes.</p>
<p>Se o site é seu, confira no painel os logs do bot: ele pode estar travado ou ocupado demais.</p>
<p class="foot">Hospedado com LiteHost</p>
</main>
</body>
</html>
`

const pageBusy = `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>Site sobrecarregado</title>
` + pageStyle + `
</head>
<body>
<main>
<span class="code">503</span>
<h1>Site sobrecarregado, tente de novo.</h1>
<p>Este site está com o máximo de conexões abertas ao mesmo tempo. Aguarde alguns segundos e recarregue a página.</p>
<p class="foot">Hospedado com LiteHost</p>
</main>
</body>
</html>
`
