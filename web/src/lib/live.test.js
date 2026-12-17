import { test, expect } from 'vitest'
import { nextDelay, applyEvent, delayAfterClose, bumpedNodes, onNodeUpdated, nodeRev, botJobs, onBotJob, panelBackup, onPanelBackup, clearRunning, seedJob } from './live.js'

test('reconnect backoff doubles from 1 s up to a 15 s cap', () => {
  const seq = [1000]
  for (let i = 0; i < 6; i++) seq.push(nextDelay(seq[seq.length - 1]))
  expect(seq).toEqual([1000, 2000, 4000, 8000, 15000, 15000, 15000])
})

test('applyEvent updates the matching state', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {} }
  applyEvent(s, { type: 'bot.status', nodeId: 'n0000001', botId: 'b0000001', status: 'running' })
  applyEvent(s, { type: 'node.status', nodeId: 'n0000001', online: false })
  const m = { node: { memTotalMb: 1000 }, bots: [] }
  applyEvent(s, { type: 'metrics', nodeId: 'n0000001', metrics: m })
  applyEvent(s, { type: 'weird' })
  expect(s).toEqual({
    botStatus: { b0000001: 'running' },
    nodeOnline: { n0000001: false },
    metrics: { n0000001: m },
  })
})

test('backoff resets only after the socket stayed up for more than 5 s', () => {
  // A socket the hub drops right after it opens must keep backing off, not loop at 1 s.
  expect(delayAfterClose(8000, 300)).toBe(8000)
  expect(delayAfterClose(8000, 5000)).toBe(8000)
  expect(delayAfterClose(8000, 5001)).toBe(1000)
  expect(delayAfterClose(15000, 60000)).toBe(1000)
})

test('node.updated bumps a per-node counter', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {} }
  expect(applyEvent(s, { type: 'node.updated', nodeId: 'n0000001' })).toBe('nodeRev')
  expect(applyEvent(s, { type: 'node.updated', nodeId: 'n0000001' })).toBe('nodeRev')
  expect(applyEvent(s, { type: 'node.updated', nodeId: 'n0000002' })).toBe('nodeRev')
  expect(s.nodeRev).toEqual({ n0000001: 2, n0000002: 1 })
})

test('unknown and malformed events are ignored without touching state', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {} }
  const before = JSON.stringify(s)
  for (const ev of [
    null,
    undefined,
    'node.updated',
    42,
    [],
    {},
    { type: 'something.new', nodeId: 'n0000001' },
    { type: 'node.updated' },
    { type: 'node.updated', nodeId: '' },
    { type: 'node.updated', nodeId: { evil: true } },
    { type: 'node.status', nodeId: 'n0000001', online: 'yes' },
    { type: 'bot.status', botId: 'b0000001' },
    { type: 'metrics', nodeId: 'n0000001' },
  ]) {
    expect(applyEvent(s, ev)).toBe(null)
  }
  expect(JSON.stringify(s)).toBe(before)
})

test('bumpedNodes lists only the machines whose counter went up', () => {
  expect(bumpedNodes({}, { a: 1 })).toEqual(['a'])
  expect(bumpedNodes({ a: 1, b: 2 }, { a: 1, b: 3 })).toEqual(['b'])
  expect(bumpedNodes({ a: 1 }, {})).toEqual([]) // live state cleared on logout
  expect(bumpedNodes(null, null)).toEqual([])
})

test('onNodeUpdated fires on new node.updated counts only, not on subscribe or reset', () => {
  const calls = []
  const off = onNodeUpdated((ids) => calls.push(ids))
  nodeRev.set({ a: 1 })
  nodeRev.set({ a: 1 })
  nodeRev.set({ a: 2, b: 1 })
  nodeRev.set({})
  off()
  nodeRev.set({ a: 9 })
  expect(calls).toEqual([['a'], ['a', 'b']])
})

test('bot.job keeps the latest job event per bot', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {}, botJobs: {} }
  expect(applyEvent(s, { type: 'bot.job', botId: 'b0000001', job: 'rollback', phase: 'running', message: 'Voltando…' })).toBe('botJobs')
  expect(s.botJobs.b0000001).toEqual({ job: 'rollback', phase: 'running', message: 'Voltando…', bytes: 0 })
  applyEvent(s, { type: 'bot.job', botId: 'b0000001', job: 'rollback', phase: 'done', bytes: 2048 })
  expect(s.botJobs.b0000001).toEqual({ job: 'rollback', phase: 'done', message: '', bytes: 2048 })
  applyEvent(s, { type: 'bot.job', botId: 'b0000002', job: 'backup', phase: 'failed', message: 'Disco cheio.' })
  expect(Object.keys(s.botJobs)).toEqual(['b0000001', 'b0000002'])
})

test('malformed bot.job events are ignored', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {}, botJobs: {} }
  for (const ev of [
    { type: 'bot.job' },
    { type: 'bot.job', botId: 'b0000001' },
    { type: 'bot.job', botId: 'b0000001', job: 'backup' },
    { type: 'bot.job', botId: 'b0000001', job: 'backup', phase: 'exploded' },
    { type: 'bot.job', botId: { x: 1 }, job: 'backup', phase: 'done' },
    { type: 'bot.job', botId: 'b0000001', job: 42, phase: 'done' },
  ]) {
    expect(applyEvent(s, ev)).toBe(null)
  }
  expect(s.botJobs).toEqual({})
})

test('onBotJob fires for new events of that bot only', () => {
  const seen = []
  const off = onBotJob('b0000001', (j) => seen.push(j.phase))
  botJobs.set({ b0000001: { job: 'rollback', phase: 'running', message: '', bytes: 0 } })
  botJobs.set({ b0000001: { job: 'rollback', phase: 'running', message: '', bytes: 0 }, b0000002: { job: 'backup', phase: 'done', message: '', bytes: 0 } })
  botJobs.set({ b0000001: { job: 'rollback', phase: 'done', message: '', bytes: 0 } })
  off()
  expect(seen).toEqual(['running', 'running', 'done'])
})

test('panel.backup keeps the latest progress of the panel backup', () => {
  const s = { botStatus: {}, nodeOnline: {}, metrics: {}, nodeRev: {}, botJobs: {}, panelBackup: {} }
  expect(applyEvent(s, { type: 'panel.backup', phase: 'running', message: 'Copiando o painel…', bytes: 10 })).toBe('panelBackup')
  expect(s.panelBackup).toEqual({ phase: 'running', message: 'Copiando o painel…', bytes: 10 })
  applyEvent(s, { type: 'panel.backup', phase: 'done' })
  expect(s.panelBackup).toEqual({ phase: 'done', message: '', bytes: 0 })
  for (const ev of [{ type: 'panel.backup' }, { type: 'panel.backup', phase: 'boom' }, { type: 'panel.backup', phase: 7 }]) {
    expect(applyEvent(s, ev)).toBe(null)
  }
  expect(s.panelBackup.phase).toBe('done')
})

test('onPanelBackup fires for new events only', () => {
  const seen = []
  panelBackup.set({ phase: 'done', message: '', bytes: 0 })
  const off = onPanelBackup((j) => seen.push(j.phase))
  panelBackup.set({ phase: 'running', message: '', bytes: 0 })
  panelBackup.set({ phase: 'failed', message: 'x', bytes: 0 })
  panelBackup.set({}) // cleared on logout: not an event
  off()
  expect(seen).toEqual(['running', 'failed'])
})

test('clearRunning drops jobs shown as running (their end may have been missed), keeps finished ones', () => {
  const s = {
    botJobs: {
      a: { job: 'move', phase: 'running', message: 'Copiando…', bytes: 10 },
      b: { job: 'backup', phase: 'done', message: 'Backup concluído.', bytes: 5 },
    },
    panelBackup: { phase: 'running', message: 'x', bytes: 1 },
  }
  expect(clearRunning(s).sort()).toEqual(['botJobs', 'panelBackup'])
  expect(s.botJobs).toEqual({ b: { job: 'backup', phase: 'done', message: 'Backup concluído.', bytes: 5 } })
  expect(s.panelBackup).toEqual({})
  expect(clearRunning(s)).toEqual([])
})

test('seedJob shows a job the API reports running and drops one that ended', () => {
  const s = { botJobs: {} }
  expect(seedJob(s, 'a', 'restore')).toBe(true)
  expect(s.botJobs.a).toEqual({ job: 'restore', phase: 'running', message: '', bytes: 0 })
  s.botJobs.a.message = 'Copiando…'
  expect(seedJob(s, 'a', 'restore')).toBe(false) // a live entry keeps its message
  expect(s.botJobs.a.message).toBe('Copiando…')
  expect(seedJob(s, 'a', '')).toBe(true)
  expect(s.botJobs.a).toBeUndefined()
  expect(seedJob(s, 'b', 'deploy')).toBe(false) // not a bot.job kind
  s.botJobs.c = { job: 'backup', phase: 'failed', message: 'x', bytes: 0 }
  expect(seedJob(s, 'c', '')).toBe(false) // a finished entry stays (its toast already ran)
})
