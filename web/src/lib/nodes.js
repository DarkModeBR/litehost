// Machine look (icon + colour) and the client-side mirror of PATCH /api/nodes/{id}'s rules.
// The server stays the authority. icon and color end up in a class and a style attribute,
// so anything that fails these patterns falls back to the defaults before it is rendered.

export const DEFAULT_NODE_ICON = 'bi-hdd-rack'
export const DEFAULT_NODE_COLOR = '#a3a3a3'
export const NODE_NAME_MAX = 40
export const NODE_DESC_MAX = 120
export const NODE_ACCOUNT_MAX = 40

export const NODE_ICONS = [
  'bi-hdd-rack',
  'bi-hdd-network',
  'bi-server',
  'bi-cpu',
  'bi-memory',
  'bi-cloud',
  'bi-cloud-fill',
  'bi-broadcast-pin',
  'bi-router',
  'bi-pc-display',
  'bi-terminal',
  'bi-lightning-charge',
  'bi-rocket-takeoff',
  'bi-shield-check',
  'bi-globe2',
  'bi-database',
  'bi-box-seam',
  'bi-gear-wide-connected',
  'bi-stars',
  'bi-fire',
  'bi-gem',
  'bi-heart-pulse',
  'bi-diagram-3',
  'bi-motherboard',
]

export const NODE_COLORS = [
  { value: '#a3a3a3', label: 'Cinza' },
  { value: '#fafafa', label: 'Branco' },
  { value: '#3b82f6', label: 'Azul' },
  { value: '#22c55e', label: 'Verde' },
  { value: '#f59e0b', label: 'Âmbar' },
  { value: '#ef4444', label: 'Vermelho' },
  { value: '#8b5cf6', label: 'Violeta' },
  { value: '#ec4899', label: 'Rosa' },
  { value: '#14b8a6', label: 'Turquesa' },
  { value: '#f97316', label: 'Laranja' },
]

// pt-BR names for the picker's titles and screen readers.
export const NODE_ICON_LABELS = {
  'bi-hdd-rack': 'Rack de servidores',
  'bi-hdd-network': 'Disco em rede',
  'bi-server': 'Servidor',
  'bi-cpu': 'Processador',
  'bi-memory': 'Memória',
  'bi-cloud': 'Nuvem',
  'bi-cloud-fill': 'Nuvem preenchida',
  'bi-broadcast-pin': 'Antena',
  'bi-router': 'Roteador',
  'bi-pc-display': 'Computador',
  'bi-terminal': 'Terminal',
  'bi-lightning-charge': 'Raio',
  'bi-rocket-takeoff': 'Foguete',
  'bi-shield-check': 'Escudo',
  'bi-globe2': 'Globo',
  'bi-database': 'Banco de dados',
  'bi-box-seam': 'Caixa',
  'bi-gear-wide-connected': 'Engrenagem',
  'bi-stars': 'Estrelas',
  'bi-fire': 'Fogo',
  'bi-gem': 'Diamante',
  'bi-heart-pulse': 'Coração',
  'bi-diagram-3': 'Diagrama',
  'bi-motherboard': 'Placa-mãe',
}

/** iconLabel('bi-cpu') → 'Processador'; an icon outside the list is the machine's own. */
export function iconLabel(cls) {
  return NODE_ICON_LABELS[cls] ?? 'Ícone atual da máquina'
}

/**
 * iconOptions(original) → the picker's icons: the curated list, plus the machine's own icon
 * first when the API holds one outside it, so it stays selectable after trying others.
 */
export function iconOptions(original) {
  return validIcon(original) && !NODE_ICONS.includes(original) ? [original, ...NODE_ICONS] : NODE_ICONS
}

const ICON_RE = /^bi-[a-z0-9-]{1,40}$/ // api.iconRe
const COLOR_RE = /^#[0-9a-fA-F]{6}$/ // api.colorRe
const CONTROL_RE = /\p{Cc}/u // Go's unicode.IsControl

export const validIcon = (v) => typeof v === 'string' && ICON_RE.test(v)
export const validColor = (v) => typeof v === 'string' && COLOR_RE.test(v)

/** The icon class to render for a node (default when missing or invalid). */
export function nodeIcon(node) {
  return validIcon(node?.icon) ? node.icon : DEFAULT_NODE_ICON
}

/** The #rrggbb colour to render for a node (lower case; default when missing or invalid). */
export function nodeColor(node) {
  return validColor(node?.color) ? node.color.toLowerCase() : DEFAULT_NODE_COLOR
}

const runes = (s) => [...s].length

/**
 * checkNodeMeta({name, description, icon, color, account}) → {body, error}. body is what PATCH
 * sends (every field, trimmed, colour lower-cased); error is '' or the same pt-BR message the
 * server would give.
 */
export function checkNodeMeta({ name, description, icon, color, account } = {}) {
  const body = {
    name: String(name ?? '').trim(),
    description: String(description ?? '').trim(),
    icon: String(icon ?? ''),
    color: String(color ?? '').toLowerCase(),
    account: String(account ?? '').trim(),
  }
  let error = ''
  if (!body.name) error = 'Informe um nome.'
  else if (runes(body.name) > NODE_NAME_MAX) error = `O nome pode ter no máximo ${NODE_NAME_MAX} caracteres.`
  else if (CONTROL_RE.test(body.name)) error = 'O nome não pode ter caracteres de controle.'
  else if (runes(body.description) > NODE_DESC_MAX || CONTROL_RE.test(body.description)) {
    error = `Descrição inválida (até ${NODE_DESC_MAX} caracteres).`
  } else if (!validIcon(body.icon)) error = 'Ícone inválido.'
  else if (!validColor(body.color)) error = 'Cor inválida.'
  else if (runes(body.account) > NODE_ACCOUNT_MAX || CONTROL_RE.test(body.account)) {
    error = `Conta inválida (até ${NODE_ACCOUNT_MAX} caracteres).`
  }
  return { body, error }
}

/** accountOptions(nodes) → the distinct accounts filled in on the machines, sorted (pt-BR). */
export function accountOptions(nodes) {
  const set = new Set()
  for (const n of nodes ?? []) {
    const a = String(n?.account ?? '').trim()
    if (a) set.add(a)
  }
  return [...set].sort((a, b) => a.localeCompare(b, 'pt-BR', { sensitivity: 'base' }))
}

/**
 * removalText({name, botCount, backedUpBots}, dropBackups) → the paragraphs of the confirmation
 * for removing an offline machine together with its bots (DELETE /api/nodes/{id}?withBots=1),
 * saying exactly what is deleted. By default the bots with a backup kept on another machine
 * stay (without a machine, restorable elsewhere); with dropBackups they go too, backups and all.
 */
export function removalText(node, dropBackups) {
  const n = Number(node?.botCount) || 0
  const k = Math.min(n, Number(node?.backedUpBots) || 0)
  const out = [
    `Remover ${node?.name ?? ''} do painel? A chave desta máquina deixa de valer e os backups guardados nela saem da lista (eles somem com a VPS).`,
  ]
  if (dropBackups || k === 0) {
    out.push(
      `${n === 1 ? 'O bot dela é apagado' : `Os ${n} bots dela são apagados`} do painel, com as variáveis, os zips e todos os backups guardados em outras máquinas (os de máquinas offline são apagados quando elas voltarem).`,
    )
  } else {
    const d = n - k
    if (d > 0) {
      out.push(
        `${d === 1 ? 'O bot sem backup em outra máquina é apagado' : `Os ${d} bots sem backup em outra máquina são apagados`} do painel, com as variáveis e os zips.`,
      )
    }
    out.push(
      `${k === 1 ? 'O bot que tem backup em outra máquina continua' : `Os ${k} bots que têm backup em outra máquina continuam`} no painel, sem máquina, com as variáveis e os backups: abra o bot e use Backups → Restaurar em outra máquina. Nenhum backup guardado em outra máquina é apagado.`,
    )
  }
  out.push(
    'Como a máquina está offline, nada é apagado nela: se a VPS voltar, os arquivos dos bots (e os bots que estavam ligados) podem continuar lá. Não dá para desfazer.',
  )
  return out
}
