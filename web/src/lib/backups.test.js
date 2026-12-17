import { describe, expect, test } from 'vitest'
import {
  kindLabel,
  kindIcon,
  backupState,
  downloadUrl,
  backupSummary,
  groupByDay,
  jobLabel,
  jobText,
} from './backups.js'

describe('kinds', () => {
  test('pt-BR labels and icons, with a fallback', () => {
    expect(kindLabel('auto')).toBe('Automático')
    expect(kindLabel('manual')).toBe('Manual')
    expect(kindLabel('seguranca')).toBe('Segurança')
    expect(kindLabel('x')).toBe('Backup')
    expect(kindIcon('seguranca')).toMatch(/^bi-/)
    expect(kindIcon(undefined)).toMatch(/^bi-/)
  })
})

describe('backupState', () => {
  test.each([
    [{ status: 'running' }, 'Em andamento', 'busy'],
    [{ status: 'ok', available: true }, 'Disponível', 'ok'],
    [{ status: 'ok', available: false }, 'Indisponível', 'off'],
    [{ status: 'failed' }, 'Falhou', 'bad'],
    [{ status: 'deleting' }, 'Apagando', 'idle'],
    [{ status: '???' }, 'Desconhecido', 'idle'],
  ])('%j → %s', (b, label, tone) => {
    const s = backupState(b)
    expect(s.label).toBe(label)
    expect(s.tone).toBe(tone)
    expect(s.icon).toMatch(/^bi-/)
  })
})

test('downloadUrl escapes its parts', () => {
  expect(downloadUrl('abcd1234', '0123456789abcdef')).toBe('/api/bots/abcd1234/backups/0123456789abcdef/download')
  expect(downloadUrl('a/b', '../x')).toBe('/api/bots/a%2Fb/backups/..%2Fx/download')
})

test('backupSummary counts only good copies', () => {
  const list = [
    { id: 'r', status: 'running', size: 0, createdAt: 50 },
    { id: 'a', status: 'ok', size: 100, createdAt: 40, available: true },
    { id: 'f', status: 'failed', size: 0, createdAt: 30 },
    { id: 'b', status: 'ok', size: 50, createdAt: 20, available: false },
  ]
  expect(backupSummary(list)).toEqual({ count: 2, available: 1, size: 150, latest: list[1], running: list[0] })
  expect(backupSummary([])).toEqual({ count: 0, available: 0, size: 0, latest: null, running: null })
  expect(backupSummary(null).count).toBe(0)
})

describe('groupByDay', () => {
  const now = new Date(2026, 11, 17, 15, 0).getTime()
  const at = (y, m, d, h) => new Date(y, m, d, h).getTime() / 1000
  test('newest first, Hoje / Ontem / date', () => {
    const list = [
      { id: '1', createdAt: at(2026, 11, 17, 4) },
      { id: '2', createdAt: at(2026, 11, 17, 1) },
      { id: '3', createdAt: at(2026, 11, 16, 4) },
      { id: '4', createdAt: at(2026, 11, 10, 4) },
    ]
    const g = groupByDay(list, now)
    expect(g[0].label).toBe('Hoje')
    expect(g[1].label).toBe('Ontem')
    expect(g.map((x) => x.items.map((i) => i.id))).toEqual([['1', '2'], ['3'], ['4']])
    expect(g[2].label).toMatch(/10/)
    expect(new Set(g.map((x) => x.key)).size).toBe(3)
  })
  test('empty', () => {
    expect(groupByDay([], now)).toEqual([])
    expect(groupByDay(undefined, now)).toEqual([])
  })
})

describe('jobs', () => {
  test('labels', () => {
    expect(jobLabel('backup')).toBe('Backup')
    expect(jobLabel('restore')).toBe('Restauração')
    expect(jobLabel('move')).toBe('Mudança de máquina')
    expect(jobLabel('rollback')).toBe('Volta de versão')
    expect(jobLabel('x')).toBe('Operação')
  })
  test('text with bytes', () => {
    expect(jobText({ message: 'Copiando…', bytes: 1536 })).toBe('Copiando… · 1,5 KB')
    expect(jobText({ message: 'Na fila', bytes: 0 })).toBe('Na fila')
    expect(jobText({ message: '', bytes: 2048 })).toBe('2 KB')
    expect(jobText(null)).toBe('')
  })
})
