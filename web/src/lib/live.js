// One shared WebSocket to /api/ws with auto-reconnect (1 s doubling to a 15 s cap; the delay
// resets only after a connection stayed up for more than 5 s).
// Events: bot.status, node.status, node.updated, bot.job, panel.backup, metrics, log. Log subscriptions survive
// reconnects. Unknown or malformed events are ignored.
import { writable } from 'svelte/store'
import { api } from './api.js'

export const botStatus = writable({}) // {[botId]: status}
export const nodeOnline = writable({}) // {[nodeId]: bool}
export const metrics = writable({}) // {[nodeId]: {node: NodeMetrics, bots: BotMetrics[]}}
export const nodeRev = writable({}) // {[nodeId]: count of node.updated events seen}
export const botJobs = writable({}) // {[botId]: {job, phase, message, bytes}} the latest bot.job event
export const panelBackup = writable({}) // {phase, message, bytes} the latest panel.backup event ({} = none)
export const connected = writable(false)

const MIN_DELAY = 1000
const MAX_DELAY = 15000
const STABLE_MS = 5000

export function nextDelay(prev) {
  return Math.min(Math.max(prev, MIN_DELAY / 2) * 2, MAX_DELAY)
}

/** delayAfterClose(delay, upMs): back to 1 s only if the socket had been up for more than 5 s. */
export function delayAfterClose(delay, upMs) {
  return upMs > STABLE_MS ? MIN_DELAY : delay
}

/**
 * Applies a hub event to plain state; returns the changed key (botStatus|nodeOnline|metrics|nodeRev|botJobs|panelBackup)
 * or null for anything unknown or malformed (the state is then left untouched).
 */
export function applyEvent(state, ev) {
  if (!ev || typeof ev !== 'object') return null
  switch (ev.type) {
    case 'bot.status':
      if (!ev.botId || !ev.status) return null
      state.botStatus[ev.botId] = ev.status
      return 'botStatus'
    case 'node.status':
      if (!ev.nodeId || typeof ev.online !== 'boolean') return null
      state.nodeOnline[ev.nodeId] = ev.online
      return 'nodeOnline'
    case 'metrics':
      if (!ev.nodeId || !ev.metrics) return null
      state.metrics[ev.nodeId] = ev.metrics
      return 'metrics'
    case 'node.updated':
      // A machine's name, description, icon, colour or IP changed: pages refetch GET /api/nodes.
      if (typeof ev.nodeId !== 'string' || !ev.nodeId) return null
      state.nodeRev[ev.nodeId] = (state.nodeRev[ev.nodeId] ?? 0) + 1
      return 'nodeRev'
    case 'bot.job':
      // Progress of a long operation on a bot (backup, restore, move, rollback).
      if (typeof ev.botId !== 'string' || !ev.botId || typeof ev.job !== 'string' || !ev.job) return null
      if (!JOB_PHASES.includes(ev.phase)) return null
      state.botJobs[ev.botId] = {
        job: ev.job,
        phase: ev.phase,
        message: typeof ev.message === 'string' ? ev.message : '',
        bytes: Number.isFinite(ev.bytes) ? ev.bytes : 0,
      }
      return 'botJobs'
    case 'panel.backup':
      // Progress of the panel's own backup (Configurações → Backup do painel).
      if (!JOB_PHASES.includes(ev.phase)) return null
      state.panelBackup = {
        phase: ev.phase,
        message: typeof ev.message === 'string' ? ev.message : '',
        bytes: Number.isFinite(ev.bytes) ? ev.bytes : 0,
      }
      return 'panelBackup'
    default:
      return null
  }
}

const JOB_PHASES = ['running', 'done', 'failed']
// The jobs that report through bot.job events (the API's job lock has others: deploy, delete…).
const EVENT_JOBS = ['backup', 'restore', 'move', 'rollback']

/**
 * clearRunning(state) drops the jobs still shown as running (botJobs entries, panelBackup):
 * after a reconnect their end may have been missed (or the panel restarted mid-job). Pages
 * then re-seed what still runs from the API (seedBotJob). Returns the changed keys.
 */
export function clearRunning(state) {
  const changed = []
  for (const [id, j] of Object.entries(state.botJobs)) {
    if (j?.phase === 'running') {
      delete state.botJobs[id]
      if (!changed.includes('botJobs')) changed.push('botJobs')
    }
  }
  if (state.panelBackup?.phase === 'running') {
    state.panelBackup = {}
    changed.push('panelBackup')
  }
  return changed
}

/**
 * seedJob(state, botId, job) applies GET /api/bots/{id}'s job: a job running there that no
 * event announced yet is shown as running; a running entry for a bot with no job any more is
 * dropped. Returns true when botJobs changed.
 */
export function seedJob(state, botId, job) {
  const cur = state.botJobs[botId]
  if (EVENT_JOBS.includes(job)) {
    if (cur?.phase === 'running' && cur.job === job) return false
    state.botJobs[botId] = { job, phase: 'running', message: '', bytes: 0 }
    return true
  }
  if (!job && cur?.phase === 'running') {
    delete state.botJobs[botId]
    return true
  }
  return false
}

const state = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {}, botJobs: {}, panelBackup: {} }
const stores = { botStatus, nodeOnline, metrics, nodeRev, botJobs, panelBackup }

function publish(key) {
  stores[key].set({ ...state[key] })
}

/** bumpedNodes(prev, next) → ids whose node.updated count went up (a reset to {} bumps nothing). */
export function bumpedNodes(prev, next) {
  return Object.keys(next ?? {}).filter((id) => (next[id] ?? 0) > ((prev ?? {})[id] ?? 0))
}

/**
 * onNodeUpdated(fn) calls fn(ids) whenever the hub reports that machines were edited (or their
 * IP changed). Not called on subscribe nor when the live state is cleared. Returns the unsubscribe fn.
 */
export function onNodeUpdated(fn) {
  let prev = null
  return nodeRev.subscribe((next) => {
    const ids = prev === null ? [] : bumpedNodes(prev, next)
    prev = next
    if (ids.length) fn(ids)
  })
}

/** Seeds live state from GET /api/nodes (metrics only arrive every 5 s). */
export function primeNodes(nodes) {
  for (const n of nodes ?? []) {
    state.nodeOnline[n.id] = !!n.online
    if (n.metrics) state.metrics[n.id] = n.metrics
  }
  publish('nodeOnline')
  publish('metrics')
}

/** Seeds the bot's running job from GET /api/bots/{id} (its job field). */
export function seedBotJob(botId, job) {
  if (seedJob(state, botId, job)) publish('botJobs')
}

/** Seeds bot statuses from GET /api/bots. */
export function primeBots(bots) {
  for (const b of bots ?? []) state.botStatus[b.id] = b.status
  publish('botStatus')
}

let ws = null
let active = false
let delay = MIN_DELAY
let openedAt = 0
let timer = null
const logSubs = new Map() // botId → Set<onLine>

function send(msg) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(msg))
}

function connect() {
  timer = null
  if (!active || ws) return
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const sock = new WebSocket(`${proto}//${window.location.host}/api/ws`)
  ws = sock
  sock.onopen = () => {
    openedAt = Date.now()
    for (const key of clearRunning(state)) publish(key)
    connected.set(true)
    for (const botId of logSubs.keys()) send({ type: 'logs.subscribe', botId })
  }
  sock.onmessage = (e) => {
    let ev
    try {
      ev = JSON.parse(e.data)
    } catch {
      return
    }
    if (!ev || typeof ev !== 'object') return // e.g. "null" or a bare number
    if (ev.type === 'log') {
      const fns = logSubs.get(ev.botId)
      if (fns && ev.log) for (const fn of fns) fn(ev.log)
      return
    }
    const key = applyEvent(state, ev)
    if (key) publish(key)
  }
  sock.onclose = () => {
    if (ws !== sock) return
    ws = null
    if (openedAt) delay = delayAfterClose(delay, Date.now() - openedAt)
    openedAt = 0
    connected.set(false)
    if (active) scheduleReconnect()
  }
}

async function scheduleReconnect() {
  // The upgrade can't report a 401; ask /api/me. A 401 there runs the app's handler,
  // which calls stopLive(), so no reconnect is scheduled.
  try {
    await api('GET', '/api/me')
  } catch (e) {
    if (e.status === 401) return
  }
  if (!active || timer || ws) return
  timer = setTimeout(connect, delay)
  delay = nextDelay(delay)
}

/** Opens the shared socket (idempotent). Call after login. */
export function startLive() {
  if (active) return
  active = true
  delay = MIN_DELAY
  connect()
}

/** Closes the socket and stops reconnecting (logout, 401). Clears live state. */
export function stopLive() {
  active = false
  clearTimeout(timer)
  timer = null
  if (ws) {
    const sock = ws
    ws = null
    sock.close()
  }
  connected.set(false)
  for (const key of Object.keys(state)) {
    state[key] = {}
    publish(key)
  }
}

/** subscribeLogs(botId, onLine) follows a bot's live log; returns the unsubscribe fn. */
export function subscribeLogs(botId, onLine) {
  let fns = logSubs.get(botId)
  if (!fns) {
    fns = new Set()
    logSubs.set(botId, fns)
    send({ type: 'logs.subscribe', botId })
  }
  fns.add(onLine)
  return () => {
    const cur = logSubs.get(botId)
    if (!cur || !cur.delete(onLine) || cur.size > 0) return
    logSubs.delete(botId)
    send({ type: 'logs.unsubscribe', botId })
  }
}

/**
 * onBotJob(botId, fn) calls fn(job) for every bot.job event of that bot (not for the state
 * present at subscribe time). Returns the unsubscribe fn.
 */
export function onBotJob(botId, fn) {
  let prev = null
  return botJobs.subscribe((all) => {
    const cur = all?.[botId]
    if (prev !== null && cur && cur !== prev) fn(cur)
    prev = cur ?? undefined
  })
}

/**
 * onPanelBackup(fn) calls fn(event) for every panel.backup event (not for the state present at
 * subscribe time, nor when the live state is cleared). Returns the unsubscribe fn.
 */
export function onPanelBackup(fn) {
  let first = true
  return panelBackup.subscribe((cur) => {
    if (first) {
      first = false
      return
    }
    if (cur && cur.phase) fn(cur)
  })
}
