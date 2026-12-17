// Bot site (Configurações → Site do bot): the same rules the panel applies (sites.CheckSlug,
// protocol.ValidSitePort), so the form can say what is wrong before saving.

const SLUG = /^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$/
const RESERVED = ['www', 'api', 'painel', 'admin', 'mail']

export const DEFAULT_PORT = 3000

/** The slug as the panel stores it: trimmed, lowercase. */
export function normalizeSlug(s) {
  return String(s ?? '')
    .trim()
    .toLowerCase()
}

/** '' when slug can name a site, else the pt-BR reason. */
export function slugError(s) {
  const slug = normalizeSlug(s)
  if (!slug) return 'Escolha o endereço do site.'
  if (!SLUG.test(slug)) return 'Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim.'
  if (RESERVED.includes(slug)) return 'Esse endereço é reservado; escolha outro.'
  return ''
}

/** '' when p is a port a site may use (1024–65535), else the pt-BR reason. */
export function portError(p) {
  const n = typeof p === 'string' && p.trim() !== '' ? Number(p) : p
  if (typeof n !== 'number' || !Number.isInteger(n) || n < 1024 || n > 65535) return 'A porta deve ficar entre 1024 e 65535.'
  return ''
}

/** The first problem of a site form {enabled, slug, port}; a disabled site may stay empty. */
export function siteError({ enabled, slug, port }) {
  const s = normalizeSlug(slug)
  if (enabled || s) {
    const e = slugError(s)
    if (e) return e
  }
  if (enabled || (port !== '' && port != null && Number(port) !== 0)) return portError(port)
  return ''
}

/** The address of the site for slug, from the bot view's site {prefix, suffix}. */
export function siteAddress(site, slug) {
  if (!site?.prefix || !site?.suffix) return ''
  return `${site.prefix}${normalizeSlug(slug) || '<nome>'}${site.suffix}`
}

export const PORT_HINT = "Seu bot precisa escutar em process.env.PORT / os.environ['PORT']."

/** A one-line example of listening on the site's port, in the bot's language. */
export function portHint(language) {
  if (language === 'python') return "app.run(host='127.0.0.1', port=int(os.environ['PORT']))"
  return "app.listen(process.env.PORT, '127.0.0.1')"
}
