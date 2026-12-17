import { test, expect } from 'vitest'
import { nextDelay, applyEvent, delayAfterClose, bumpedNodes, onNodeUpdated, nodeRev } from './live.js'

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
