// Backups tab helpers: labels, states and grouping of GET /api/bots/{id}/backups entries
// ({id, kind, status, size, createdAt (unix s), nodeId, nodeName, available, sameAccount, error}).
import { formatBytes } from './format.js'

const KINDS = {
  auto: { label: 'Automático', icon: 'bi-clock-history' },
  manual: { label: 'Manual', icon: 'bi-hand-index-thumb' },
  seguranca: { label: 'Segurança', icon: 'bi-shield-lock' },
}

/** kindLabel('auto') → 'Automático'. */
export function kindLabel(kind) {
  return KINDS[kind]?.label ?? 'Backup'
}

export function kindIcon(kind) {
  return KINDS[kind]?.icon ?? 'bi-archive'
}

/** backupState(b) → {label, tone (StatusBadge tones), icon} for the list. */
export function backupState(b) {
  switch (b?.status) {
    case 'running':
      return { label: 'Em andamento', tone: 'busy', icon: 'bi-arrow-repeat' }
    case 'ok':
      return b.available
        ? { label: 'Disponível', tone: 'ok', icon: 'bi-check-circle' }
        : { label: 'Indisponível', tone: 'off', icon: 'bi-cloud-slash' }
    case 'failed':
      return { label: 'Falhou', tone: 'bad', icon: 'bi-x-circle' }
    case 'deleting':
      return { label: 'Apagando', tone: 'idle', icon: 'bi-trash3' }
    default:
      return { label: 'Desconhecido', tone: 'idle', icon: 'bi-question-circle' }
  }
}

export function downloadUrl(botId, backupId) {
  return `/api/bots/${encodeURIComponent(botId)}/backups/${encodeURIComponent(backupId)}/download`
}

/** backupSummary(list) → {count, available, size, latest, running} over the good copies. */
export function backupSummary(list) {
  const out = { count: 0, available: 0, size: 0, latest: null, running: null }
  for (const b of list ?? []) {
    if (b.status === 'running' && !out.running) out.running = b
    if (b.status !== 'ok') continue
    out.count++
    out.size += Number(b.size) || 0
    if (b.available) out.available++
    if (!out.latest) out.latest = b
  }
  return out
}

const dayFmt = new Intl.DateTimeFormat('pt-BR', { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' })

function dayKey(d) {
  return `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`
}

/**
 * groupByDay(list, now) → [{key, label, items}] in list order (newest first): 'Hoje', 'Ontem'
 * or the date, in local time.
 */
export function groupByDay(list, now = Date.now()) {
  const today = new Date(now)
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1)
  const groups = []
  let cur = null
  for (const b of list ?? []) {
    const d = new Date(b.createdAt * 1000)
    const key = dayKey(d)
    if (!cur || cur.key !== key) {
      let label = dayFmt.format(d)
      if (key === dayKey(today)) label = 'Hoje'
      else if (key === dayKey(yesterday)) label = 'Ontem'
      cur = { key, label, items: [] }
      groups.push(cur)
    }
    cur.items.push(b)
  }
  return groups
}

const JOBS = { backup: 'Backup', restore: 'Restauração', move: 'Mudança de máquina', rollback: 'Volta de versão' }

/** jobLabel('backup') → 'Backup' (the bot.job kinds). */
export function jobLabel(job) {
  return JOBS[job] ?? 'Operação'
}

/** jobText({message, bytes}) → 'Copiando… · 1,5 KB'. */
export function jobText(j) {
  if (!j) return ''
  const parts = []
  if (j.message) parts.push(j.message)
  if (j.bytes > 0) parts.push(formatBytes(j.bytes))
  return parts.join(' · ')
}
