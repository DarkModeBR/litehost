// Client-side checks that mirror the server's rules. The server stays the authority.

export const MAX_UPLOAD_BYTES = 100 * 1024 * 1024 // panel default (--max-upload)

const KEY_RE = /^[A-Za-z_][A-Za-z0-9_]*$/ // protocol.ValidEnvKey

export function validEnvKey(k) {
  return typeof k === 'string' && KEY_RE.test(k)
}

/** envToRows({B:'2',A:'1'}) → [{key:'A',value:'1'},{key:'B',value:'2'}]. */
export function envToRows(env) {
  return Object.keys(env ?? {})
    .sort()
    .map((key) => ({ key, value: env[key] }))
}

/**
 * rowsToEnv(rows) → {env, errors:[{row, message}]}. Keys are trimmed; values are kept as typed.
 * Rows with no key and no value are ignored. Messages name the key, never the value (secrets).
 */
export function rowsToEnv(rows) {
  const env = {}
  const errors = []
  ;(rows ?? []).forEach((r, row) => {
    const key = String(r.key ?? '').trim()
    const value = String(r.value ?? '')
    if (key === '' && value === '') return
    if (key === '') return errors.push({ row, message: 'Informe o nome da variável.' })
    if (!validEnvKey(key)) {
      return errors.push({
        row,
        message: `Nome inválido "${key.slice(0, 64)}": use letras, números e _, sem começar com número.`,
      })
    }
    if (Object.hasOwn(env, key)) return errors.push({ row, message: `${key} aparece mais de uma vez.` })
    if (/[\r\n\0]/.test(value)) {
      return errors.push({ row, message: `O valor de ${key} não pode ter quebras de linha.` })
    }
    env[key] = value
  })
  return { env, errors }
}

/** checkZipFile(file) → '' when it may be sent, else a pt-BR message. */
export function checkZipFile(file, maxBytes = MAX_UPLOAD_BYTES) {
  if (!file) return 'Escolha um arquivo .zip.'
  if (!/\.zip$/i.test(file.name ?? '')) return 'Envie um arquivo .zip (compacte a pasta do bot em .zip).'
  if (!file.size) return 'O arquivo está vazio.'
  if (file.size > maxBytes) return `O zip passa de ${Math.round(maxBytes / 1048576)} MB.`
  return ''
}
