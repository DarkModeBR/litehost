// Formatting helpers. Every number and date the user sees goes through pt-BR formatting.

const num1 = new Intl.NumberFormat('pt-BR', { maximumFractionDigits: 1 })
const dateFmt = new Intl.DateTimeFormat('pt-BR', { dateStyle: 'short', timeStyle: 'short' })

const missing = (v) => v === null || v === undefined || Number.isNaN(Number(v))

/** formatMB(128) → "128 MB"; formatMB(1536) → "1,5 GB". */
export function formatMB(mb) {
  if (missing(mb)) return '—'
  const n = Number(mb)
  if (Math.abs(n) >= 1024) return `${num1.format(n / 1024)} GB`
  return `${num1.format(n)} MB`
}

/** formatBytes(1536) → "1,5 KB" (binary units). */
export function formatBytes(bytes) {
  if (missing(bytes)) return '—'
  let n = Number(bytes)
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (Math.abs(n) >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${num1.format(n)} ${units[i]}`
}

/** formatGB(12.34) → "12,3 GB". */
export function formatGB(gb) {
  if (missing(gb)) return '—'
  return `${num1.format(Number(gb))} GB`
}

/** formatPercent(12.345) → "12,3%". */
export function formatPercent(p) {
  if (missing(p)) return '—'
  return `${num1.format(Number(p))}%`
}

export function formatNumber(n) {
  return missing(n) ? '—' : num1.format(Number(n))
}

/** formatDate("2026-12-16T10:00:00Z") → "16/12/2026, 07:00" (local time). */
export function formatDate(value) {
  if (!value) return '—'
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '—' : dateFmt.format(d)
}

const LABELS = {
  running: 'Online',
  restarting: 'Reiniciando',
  stopped: 'Desligado',
  failed: 'Falhou',
  installing: 'Instalando',
  install_failed: 'Erro na instalação',
  missing: 'Não encontrado',
  offline: 'Máquina offline',
}

export function statusLabel(status) {
  return LABELS[status] ?? status ?? '—'
}

const TONES = {
  running: 'ok',
  restarting: 'busy',
  installing: 'busy',
  stopped: 'idle',
  failed: 'bad',
  install_failed: 'bad',
  missing: 'bad',
  offline: 'off',
}

/** The colour family of a status: ok | busy | bad | idle | off. */
export function statusTone(status) {
  return TONES[status] ?? 'idle'
}

/** What to show for a bot: its own status, or "offline" when its machine is known to be offline. */
export function displayStatus(status, nodeOnline) {
  return nodeOnline === false ? 'offline' : status
}

export function languageLabel(lang) {
  return { node: 'Node.js', python: 'Python' }[lang] ?? lang ?? '—'
}

const KEY_RE =/^[A-Za-z_][A-Za-z0-9_]*$/

/**
 * Parses a .env file into {env, errors}. Values are kept byte-for-byte: an unquoted value is
 * everything after "=" (trimmed), "#" included, so URLs and tokens survive. Double quotes
 * understand only \" and \\ escapes; single quotes are literal. errors: [{line, message}].
 */
export function parseDotEnv(text) {
  const env = {}
  const errors = []
  const lines = String(text ?? '').split(/\r?\n/)
  lines.forEach((rawLine, idx) => {
    const n = idx + 1
    const fail = (msg) => errors.push({ line: n, message: `Linha ${n}: ${msg}` })
    let s = rawLine.trim()
    if (s === '' || s.startsWith('#')) return
    s = s.replace(/^export\s+/, '')
    const eq = s.indexOf('=')
    if (eq < 1) return fail('esperado NOME=valor.')
    const key = s.slice(0, eq).trim()
    if (!KEY_RE.test(key)) return fail(`nome de variável inválido "${key.slice(0, 64)}".`)
    const raw = s.slice(eq + 1).trim()
    const q = raw[0]
    if (q !== '"' && q !== "'") {
      env[key] = raw
      return
    }
    let value = ''
    let i = 1
    let closed = false
    for (; i < raw.length; i++) {
      const c = raw[i]
      if (q === '"' && c === '\\' && (raw[i + 1] === '"' || raw[i + 1] === '\\')) {
        value += raw[++i]
      } else if (c === q) {
        closed = true
        break
      } else {
        value += c
      }
    }
    if (!closed) return fail('aspas não fechadas (valores com várias linhas não são aceitos).')
    const rest = raw.slice(i + 1).trim()
    if (rest !== '' && !rest.startsWith('#')) return fail('texto inesperado depois das aspas.')
    env[key] = value
  })
  return { env, errors }
}
