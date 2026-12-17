// Machine choices and explanations for the Restore and Move dialogs. Machines come from
// GET /api/nodes ({id, name, online, freeMb, totalMb, account, icon, color}); freeMb is the
// server's own rule (the one used to place a new bot): RAM left after the bots' reservations
// and the system reserve.
import { formatMB } from './format.js'

/**
 * machineChoices(nodes, bot, {includeCurrent}) → [{id, node, current, online, freeMb, fits,
 * usable, reason}]: the bot's own machine first (only with includeCurrent; it needs no free RAM,
 * the bot is already there), then the usable machines by most free RAM, then the others with
 * the reason ('Offline' | 'RAM livre insuficiente').
 */
export function machineChoices(nodes, bot, { includeCurrent = false } = {}) {
  const need = Number(bot?.memoryMb) || 0
  const out = []
  for (const n of nodes ?? []) {
    const current = n.id === bot?.nodeId
    if (current && !includeCurrent) continue
    const online = !!n.online
    const freeMb = Number.isFinite(n.freeMb) ? n.freeMb : 0
    const fits = current || freeMb >= need
    let reason = ''
    if (!online) reason = 'Offline'
    else if (!fits) reason = 'RAM livre insuficiente'
    out.push({ id: n.id, node: n, current, online, freeMb, fits, usable: online && fits, reason })
  }
  const rank = (c) => (c.current ? 0 : c.usable ? 1 : 2)
  out.sort((a, b) => rank(a) - rank(b) || b.freeMb - a.freeMb || String(a.node.name).localeCompare(String(b.node.name), 'pt-BR'))
  return out
}

/** defaultChoice(choices) → the first usable machine's id ('' when there is none). */
export function defaultChoice(choices) {
  return choices.find((c) => c.usable)?.id ?? ''
}

/** freeText(choice) → '612 MB livres' | 'offline'. */
export function freeText(c) {
  if (!c.online) return 'offline'
  return `${formatMB(Math.max(0, c.freeMb))} livres`
}

/**
 * restoreNotes({same, currentOnline, targetName, when, removed}) → [{icon, text}]: what a
 * restore of the backup made at `when` does, on the bot's machine (same) or on targetName.
 * removed: the bot's machine was removed from the panel.
 */
export function restoreNotes({ same, currentOnline, targetName, when, removed = false }) {
  const notes = []
  const safety = {
    icon: 'bi-shield-lock',
    text: 'Antes, o painel faz um backup de segurança do estado atual. Ele aparece na lista como “Segurança”.',
  }
  if (same) {
    notes.push(safety)
  } else if (currentOnline) {
    notes.push(safety, {
      icon: 'bi-box-arrow-right',
      text: `O bot é desligado e apagado da máquina atual e recriado em ${targetName} com os arquivos deste backup.`,
    })
  } else if (removed) {
    notes.push({
      icon: 'bi-life-preserver',
      text: `A máquina do bot foi removida do painel: o bot é recriado em ${targetName} com os arquivos deste backup.`,
    })
  } else {
    notes.push({
      icon: 'bi-life-preserver',
      text: `A máquina atual está offline: o bot é recriado em ${targetName} com os arquivos deste backup. Quando ela voltar, a cópia antiga é apagada sozinha.`,
    })
  }
  notes.push(
    {
      icon: 'bi-arrow-counterclockwise',
      text: `Código e dados voltam a ser como estavam em ${when}. O que mudou depois disso é substituído.`,
    },
    { icon: 'bi-key', text: 'As variáveis de ambiente atuais do painel continuam valendo.' },
    { icon: 'bi-hourglass-split', text: 'O bot fica fora do ar alguns minutos enquanto as dependências são reinstaladas.' },
  )
  return notes
}

/** moveNotes() → [{icon, text}]: what moving a bot to another machine does. */
export function moveNotes() {
  return [
    {
      icon: 'bi-hourglass-split',
      text: 'O bot fica fora do ar alguns minutos: ele é desligado aqui, copiado com os dados e as dependências são reinstaladas na nova máquina.',
    },
    { icon: 'bi-database-check', text: 'Código, dados e variáveis vão junto. Os backups continuam valendo.' },
    { icon: 'bi-arrow-repeat', text: 'Se algo falhar no caminho, o painel religa o bot nesta máquina (e avisa se não conseguir).' },
  ]
}
