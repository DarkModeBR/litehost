import { test, expect } from 'vitest'
import { nextDelay, applyEvent } from './live.js'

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
