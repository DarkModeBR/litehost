import { describe, expect, test } from 'vitest'
import { validEnvKey, rowsToEnv, envToRows, checkZipFile, MAX_UPLOAD_BYTES } from './checks.js'

describe('validEnvKey (same rule as protocol.ValidEnvKey)', () => {
  test.each([
    ['DISCORD_TOKEN', true],
    ['_x1', true],
    ['a', true],
    ['1ABC', false],
    ['', false],
    ['MY-VAR', false],
    ['A B', false],
    ['ÇÃO', false],
  ])('%j → %s', (k, ok) => expect(validEnvKey(k)).toBe(ok))
})

describe('rowsToEnv', () => {
  test('builds the map, trims keys, keeps values byte-for-byte and skips empty rows', () => {
    const { env, errors } = rowsToEnv([
      { key: ' TOKEN ', value: ' a$b#c "q" \\ ' },
      { key: '', value: '' },
    ])
    expect(errors).toEqual([])
    expect(env).toEqual({ TOKEN: ' a$b#c "q" \\ ' })
  })

  test('reports invalid, missing and duplicated keys and newline values (never echoing values)', () => {
    const { errors } = rowsToEnv([
      { key: '1X', value: 'segredo' },
      { key: '', value: 'sem-nome' },
      { key: 'A', value: '1' },
      { key: 'A', value: '2' },
      { key: 'B', value: 'linha1\nlinha2' },
    ])
    expect(errors.map((e) => e.row)).toEqual([0, 1, 3, 4])
    for (const e of errors) {
      expect(e.message).not.toContain('segredo')
      expect(e.message).not.toContain('linha1')
    }
  })

  test('envToRows sorts by key', () => {
    expect(envToRows({ B: '2', A: '1' })).toEqual([
      { key: 'A', value: '1' },
      { key: 'B', value: '2' },
    ])
    expect(envToRows(null)).toEqual([])
  })
})

describe('checkZipFile', () => {
  test('accepts a .zip within the limit (any case)', () => {
    expect(checkZipFile({ name: 'Bot.ZIP', size: 10 })).toBe('')
  })
  test('rejects other extensions, empty and too-large files in pt-BR', () => {
    expect(checkZipFile({ name: 'bot.rar', size: 10 })).toMatch(/\.zip/)
    expect(checkZipFile({ name: 'bot.zip', size: 0 })).toMatch(/vazio/)
    expect(checkZipFile({ name: 'bot.zip', size: MAX_UPLOAD_BYTES + 1 })).toMatch(/100 MB/)
    expect(checkZipFile(null)).not.toBe('')
  })
})
