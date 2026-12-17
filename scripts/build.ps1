# Builds the web UI, the linux/amd64 agent (embedded into the panel) and the panel.
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

$version = if ($env:VERSION) { $env:VERSION } else { (git describe --tags --always --dirty 2>$null) }
if (-not $version) { $version = 'dev' }
$env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
$flags = @('-trimpath', '-ldflags', "-s -w -X main.version=$version")

Push-Location web
try {
    npm ci; if ($LASTEXITCODE) { throw 'npm ci falhou' }
    npm run build; if ($LASTEXITCODE) { throw 'npm run build falhou' }
} finally { Pop-Location }

$dist = 'internal/panel/webdist/dist'
Get-ChildItem $dist -Force | Where-Object Name -ne '.gitkeep' | Remove-Item -Recurse -Force
Copy-Item 'web/dist/*' $dist -Recurse

New-Item -ItemType Directory -Force dist, 'internal/panel/assets/agentbin' | Out-Null
go build @flags -o internal/panel/assets/agentbin/litehost-agent ./cmd/litehost-agent
if ($LASTEXITCODE) { throw 'build do agente falhou' }
Copy-Item internal/panel/assets/agentbin/litehost-agent dist/litehost-agent -Force
go build @flags -o dist/litehost-panel ./cmd/litehost-panel
if ($LASTEXITCODE) { throw 'build do painel falhou' }
Write-Host "Pronto: dist/litehost-panel ($version)"
