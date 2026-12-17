// Helpers for the file manager (aba Arquivos). Paths are relative to the bot's app/ folder,
// "/"-separated, '' for app/ itself; the agent validates every path again.

const parts = (p) => String(p ?? '').split('/').filter((s) => s !== '' && s !== '.')

/** joinPath('src', 'a.js') → 'src/a.js'; joinPath('', 'a.js') → 'a.js'. */
export function joinPath(dir, name) {
  return [...parts(dir), name].join('/')
}

/** parentPath('src/lib/x.js') → 'src/lib'; '' for a top-level item or the root. */
export function parentPath(p) {
  return parts(p).slice(0, -1).join('/')
}

/** baseName('src/lib/x.js') → 'x.js'. */
export function baseName(p) {
  return parts(p).at(-1) ?? ''
}

/** crumbs('src/lib') → [{name:'app', path:''}, {name:'src', path:'src'}, {name:'lib', path:'src/lib'}]. */
export function crumbs(p) {
  const out = [{ name: 'app', path: '' }]
  const segs = parts(p)
  segs.forEach((name, i) => out.push({ name, path: segs.slice(0, i + 1).join('/') }))
  return out
}

const base = (botId) => `/api/bots/${encodeURIComponent(botId)}/files`

/** filesUrl(bot, path, '/content') → '/api/bots/<bot>/files/content?path=<path>'. */
export function filesUrl(botId, path, suffix = '') {
  return `${base(botId)}${suffix}?path=${encodeURIComponent(path ?? '')}`
}

export function downloadFileUrl(botId, path) {
  return filesUrl(botId, path, '/download')
}

/** The same download as a probe: the panel answers {} or the JSON error, without the file. */
export function downloadProbeUrl(botId, path) {
  return `${downloadFileUrl(botId, path)}&probe=1`
}

/** SQLite files: replacing one under a running bot can lose or corrupt data. */
export function isDbName(name) {
  return /^.+\.(db|sqlite3?)$/i.test(String(name ?? ''))
}

/** latest() tags requests so only the newest one's answer is used (l.current(l.next())). */
export function latest() {
  let n = 0
  return { next: () => ++n, current: (t) => t === n }
}

const ext = (name) => {
  const n = String(name ?? '').toLowerCase()
  const i = n.lastIndexOf('.')
  return i > 0 ? n.slice(i + 1) : ''
}

const LANG_BY_EXT = {
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  jsx: 'javascript',
  ts: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  tsx: 'typescript',
  json: 'json',
  py: 'python',
  pyw: 'python',
  md: 'markdown',
  markdown: 'markdown',
  yml: 'yaml',
  yaml: 'yaml',
  properties: 'properties',
  ini: 'properties',
  cfg: 'properties',
  conf: 'properties',
  toml: 'properties',
}

/** The editor's highlighting for a file name, or null for plain text. .env files read as properties. */
export function languageFor(name) {
  const n = String(name ?? '').toLowerCase()
  if (n === '.env' || n.startsWith('.env.') || n.endsWith('.env')) return 'properties'
  return LANG_BY_EXT[ext(n)] ?? null
}

const LANG_LABELS = {
  javascript: 'JavaScript',
  typescript: 'TypeScript',
  json: 'JSON',
  python: 'Python',
  markdown: 'Markdown',
  yaml: 'YAML',
  properties: 'Variáveis / INI',
}

export function languageLabel(lang) {
  return LANG_LABELS[lang] ?? 'Texto'
}

const BINARY = new Set([
  'db', 'sqlite', 'sqlite3', 'db3', 'png', 'jpg', 'jpeg', 'gif', 'webp', 'ico', 'bmp', 'mp3', 'mp4', 'ogg', 'wav',
  'webm', 'zip', 'gz', 'tgz', 'tar', 'rar', '7z', 'pdf', 'woff', 'woff2', 'ttf', 'otf', 'exe', 'so', 'dll', 'node',
  'pyc', 'bin', 'jar', 'class', 'wasm',
])

/** isBinaryName('data.db') → true: opened with Baixar, not the editor. */
export function isBinaryName(name) {
  return BINARY.has(ext(name))
}

const ICON_BY_EXT = {
  js: 'bi-filetype-js',
  mjs: 'bi-filetype-js',
  cjs: 'bi-filetype-js',
  jsx: 'bi-filetype-jsx',
  ts: 'bi-filetype-tsx',
  tsx: 'bi-filetype-tsx',
  py: 'bi-filetype-py',
  json: 'bi-filetype-json',
  md: 'bi-filetype-md',
  yml: 'bi-filetype-yml',
  yaml: 'bi-filetype-yml',
  txt: 'bi-filetype-txt',
  sh: 'bi-filetype-sh',
  html: 'bi-filetype-html',
  css: 'bi-filetype-css',
  sql: 'bi-filetype-sql',
  xml: 'bi-filetype-xml',
  log: 'bi-journal-text',
  db: 'bi-database',
  sqlite: 'bi-database',
  sqlite3: 'bi-database',
  db3: 'bi-database',
  png: 'bi-file-earmark-image',
  jpg: 'bi-file-earmark-image',
  jpeg: 'bi-file-earmark-image',
  gif: 'bi-file-earmark-image',
  webp: 'bi-file-earmark-image',
  ico: 'bi-file-earmark-image',
  zip: 'bi-file-earmark-zip',
  gz: 'bi-file-earmark-zip',
  tgz: 'bi-file-earmark-zip',
  tar: 'bi-file-earmark-zip',
  rar: 'bi-file-earmark-zip',
  '7z': 'bi-file-earmark-zip',
}

/** Bootstrap icon for a listing entry {name, dir, link}. */
export function fileIcon(e) {
  if (e.other) return 'bi-question-square'
  if (e.dir) return e.link ? 'bi-folder-symlink-fill' : 'bi-folder-fill'
  const n = String(e.name ?? '').toLowerCase()
  if (n === '.env' || n.startsWith('.env.')) return 'bi-file-earmark-lock2'
  const icon = ICON_BY_EXT[ext(n)]
  if (icon) return icon
  if (e.link) return 'bi-link-45deg'
  if (languageFor(n) === 'properties') return 'bi-gear'
  return 'bi-file-earmark'
}

/** The problem with a new name for a file or folder ('' when it is fine). taken: names already in the folder. */
export function nameError(name, taken = []) {
  const n = String(name ?? '')
  if (n.trim() === '') return 'Informe um nome.'
  if (n === '.' || n === '..') return 'Nome inválido.'
  if (n.includes('/') || n.includes('\\')) return 'O nome não pode ter "/" nem "\\".'
  if (new TextEncoder().encode(n).length > 255) return 'Nome longo demais.'
  if (taken.includes(n)) return 'Já existe um item com esse nome aqui.'
  return ''
}

/** Names of files about to be uploaded that already exist in the folder. */
export function conflictingNames(entries, files) {
  const have = new Set(entries.map((e) => e.name))
  return files.map((f) => f.name).filter((n) => have.has(n))
}
