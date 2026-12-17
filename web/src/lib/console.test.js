import { describe, expect, test } from 'vitest'
import { createLineBuffer, stripAnsi, replayOverlap } from './console.js'

test('line buffer keeps last 500', () => {
  const b = createLineBuffer(500)
  for (let i = 1; i <= 600; i++) b.push(String(i))
  expect(b.lines()).toHaveLength(500)
  expect(b.lines()[0]).toBe('101')
})

test('stripAnsi', () => {
  expect(stripAnsi('\x1b[32mok\x1b[0m')).toBe('ok')
})

describe('createLineBuffer', () => {
  test('default max is 500 and order is kept', () => {
    const b = createLineBuffer()
    for (let i = 1; i <= 501; i++) b.push(i)
    expect(b.lines()).toHaveLength(500)
    expect(b.lines()[499]).toBe(501)
  })

  test('clear empties it; lines() is a copy', () => {
    const b = createLineBuffer(3)
    b.push('a')
    const snap = b.lines()
    snap.push('x')
    expect(b.lines()).toEqual(['a'])
    b.clear()
    expect(b.lines()).toEqual([])
  })
})

describe('stripAnsi', () => {
  test('removes bold/colour, cursor and OSC sequences', () => {
    expect(stripAnsi('\x1b[1;31mErro\x1b[22m!\x1b[K')).toBe('Erro!')
    expect(stripAnsi('\x1b]0;title\x07texto')).toBe('texto')
    expect(stripAnsi('\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\')).toBe('link')
  })

  test('keeps plain text, unicode and tabs; tolerates non-strings', () => {
    expect(stripAnsi('olá\tmundo ✓')).toBe('olá\tmundo ✓')
    expect(stripAnsi(undefined)).toBe('')
    expect(stripAnsi(42)).toBe('42')
  })
})

describe('replayOverlap', () => {
  test('replayed tail that overlaps the end of history is skipped', () => {
    // history ends with c d; the replay repeats b c d then brings e f
    expect(replayOverlap(['a', 'b', 'c', 'd'], ['b', 'c', 'd', 'e', 'f'])).toBe(3)
  })

  test('replay fully inside history (e.g. install log without the final error line)', () => {
    expect(replayOverlap(['x', 'y', 'z', 'Erro: falhou'], ['x', 'y', 'z'])).toBe(3)
  })

  test('no overlap → 0 (gap bigger than the replay window)', () => {
    expect(replayOverlap(['a', 'b'], ['c', 'd'])).toBe(0)
    expect(replayOverlap([], ['a'])).toBe(0)
    expect(replayOverlap(['a'], [])).toBe(0)
  })

  test('a match in the middle of history that does not reach its end is not a replay', () => {
    expect(replayOverlap(['a', 'b', 'c', 'd'], ['b', 'c', 'x'])).toBe(0)
  })

  test('picks the longest overlap with repeated lines', () => {
    // history: ping ping ok ping ; replay: ping ok ping new → overlap 3
    expect(replayOverlap(['ping', 'ping', 'ok', 'ping'], ['ping', 'ok', 'ping', 'new'])).toBe(3)
  })

  test('uses the key function', () => {
    const h = [{ s: 'bot', t: 'a' }, { s: 'bot', t: 'b' }]
    const r = [{ s: 'bot', t: 'b' }, { s: 'install', t: 'b' }]
    expect(replayOverlap(h, r, (l) => l.s + '\0' + l.t)).toBe(1)
  })
})
