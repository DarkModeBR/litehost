import { describe, expect, test } from 'vitest'
import {
  NODE_ICONS,
  NODE_COLORS,
  DEFAULT_NODE_ICON,
  DEFAULT_NODE_COLOR,
  validIcon,
  validColor,
  nodeIcon,
  nodeColor,
  checkNodeMeta,
  removalText,
} from './nodes.js'

describe('icon and colour lists', () => {
  test('24 icons and 10 colours, all valid and unique', () => {
    expect(NODE_ICONS).toHaveLength(24)
    expect(new Set(NODE_ICONS).size).toBe(24)
    expect(NODE_ICONS.every(validIcon)).toBe(true)
    expect(NODE_COLORS).toHaveLength(10)
    expect(NODE_COLORS.every((c) => validColor(c.value) && c.label)).toBe(true)
    expect(NODE_ICONS).toContain(DEFAULT_NODE_ICON)
    expect(NODE_COLORS.map((c) => c.value)).toContain(DEFAULT_NODE_COLOR)
  })
})

describe('validIcon / validColor (same patterns as the API)', () => {
  test.each([
    ['bi-hdd-rack', true],
    ['bi-x', true],
    ['bi-', false],
    ['hdd-rack', false],
    ['bi-HDD', false],
    ['bi-a b', false],
    ['bi-x" onclick="y', false],
    ['bi-' + 'a'.repeat(41), false],
    [null, false],
  ])('icon %j → %s', (v, ok) => expect(validIcon(v)).toBe(ok))
  test.each([
    ['#a3a3a3', true],
    ['#ABCDEF', true],
    ['#abc', false],
    ['a3a3a3', false],
    ['#a3a3a3;background:url(x)', false],
    ['red', false],
    [undefined, false],
  ])('color %j → %s', (v, ok) => expect(validColor(v)).toBe(ok))
})

test('nodeIcon / nodeColor fall back to the defaults', () => {
  expect(nodeIcon({ icon: 'bi-cloud' })).toBe('bi-cloud')
  expect(nodeIcon({ icon: 'x' })).toBe(DEFAULT_NODE_ICON)
  expect(nodeIcon(null)).toBe(DEFAULT_NODE_ICON)
  expect(nodeColor({ color: '#3B82F6' })).toBe('#3b82f6')
  expect(nodeColor({ color: 'expression(1)' })).toBe(DEFAULT_NODE_COLOR)
  expect(nodeColor(undefined)).toBe(DEFAULT_NODE_COLOR)
})

describe('checkNodeMeta', () => {
  const ok = { name: ' vps-sp-1 ', description: '  Principal  ', icon: 'bi-cloud', color: '#3B82F6' }
  test('trims and lower-cases what it sends', () => {
    expect(checkNodeMeta(ok)).toEqual({
      body: { name: 'vps-sp-1', description: 'Principal', icon: 'bi-cloud', color: '#3b82f6', account: '' },
      error: '',
    })
    expect(checkNodeMeta({ ...ok, account: '  Oracle 1 ' }).body.account).toBe('Oracle 1')
  })
  test('account: optional, up to 40 runes, no control characters', () => {
    expect(checkNodeMeta({ ...ok, account: 'ç'.repeat(40) }).error).toBe('')
    expect(checkNodeMeta({ ...ok, account: 'ç'.repeat(41) }).error).toBe('Conta inválida (até 40 caracteres).')
    expect(checkNodeMeta({ ...ok, account: 'a\tb' }).error).toBe('Conta inválida (até 40 caracteres).')
  })
  test('accountOptions lists the distinct accounts in use, sorted', async () => {
    const { accountOptions } = await import('./nodes.js')
    expect(accountOptions([{ account: 'B' }, { account: ' a ' }, { account: '' }, {}, { account: 'B' }])).toEqual(['a', 'B'])
    expect(accountOptions(null)).toEqual([])
  })
  test('empty description is fine', () => {
    expect(checkNodeMeta({ ...ok, description: '' }).error).toBe('')
  })
  test('rejects like the server, in pt-BR', () => {
    expect(checkNodeMeta({ ...ok, name: '  ' }).error).toBe('Informe um nome.')
    expect(checkNodeMeta({ ...ok, name: 'a'.repeat(41) }).error).toMatch(/40 caracteres/)
    expect(checkNodeMeta({ ...ok, name: 'ç'.repeat(40) }).error).toBe('') // runes, not bytes
    expect(checkNodeMeta({ ...ok, name: 'a\u0007b' }).error).toMatch(/controle/)
    expect(checkNodeMeta({ ...ok, description: 'é'.repeat(121) }).error).toMatch(/120/)
    expect(checkNodeMeta({ ...ok, description: 'é'.repeat(120) }).error).toBe('')
    expect(checkNodeMeta({ ...ok, description: 'a\nb' }).error).toMatch(/Descrição/)
    expect(checkNodeMeta({ ...ok, icon: 'cloud' }).error).toBe('Ícone inválido.')
    expect(checkNodeMeta({ ...ok, color: '#fff' }).error).toBe('Cor inválida.')
    expect(checkNodeMeta().error).toBe('Informe um nome.')
  })
})

describe('icon picker options and pt-BR labels', () => {
  test('every curated icon has a pt-BR label', async () => {
    const { NODE_ICON_LABELS, iconLabel } = await import('./nodes.js')
    expect(Object.keys(NODE_ICON_LABELS).sort()).toEqual([...NODE_ICONS].sort())
    expect(iconLabel('bi-motherboard')).toBe('Placa-mãe')
    expect(iconLabel('bi-cpu-fill')).toBe('Ícone atual da máquina')
  })
  test("the machine's own non-curated icon stays first, whatever is selected", async () => {
    const { iconOptions } = await import('./nodes.js')
    expect(iconOptions('bi-cpu-fill')).toEqual(['bi-cpu-fill', ...NODE_ICONS])
    expect(iconOptions('bi-cloud')).toBe(NODE_ICONS)
    expect(iconOptions(undefined)).toBe(NODE_ICONS)
    expect(iconOptions('x" onclick="y')).toBe(NODE_ICONS)
  })
})

describe('removalText (remove an offline machine with its bots)', () => {
  const node = { name: 'vps1', botCount: 3, backedUpBots: 2 }
  test('default: bots with backups elsewhere stay, the others go, no backup elsewhere is deleted', () => {
    const t = removalText(node, false).join(' ')
    expect(t).toContain('vps1')
    expect(t).toMatch(/O bot sem backup em outra máquina é apagado/)
    expect(t).toMatch(/Os 2 bots que têm backup em outra máquina continuam/)
    expect(t).toMatch(/Restaurar em outra máquina/)
    expect(t).toMatch(/Nenhum backup guardado em outra máquina é apagado/)
    expect(t).not.toMatch(/todos os backups/)
  })
  test('with dropBackups: every bot and every backup of them goes', () => {
    const t = removalText(node, true).join(' ')
    expect(t).toMatch(/Os 3 bots dela são apagados/)
    expect(t).toMatch(/todos os backups guardados em outras máquinas/)
    expect(t).not.toMatch(/continuam/)
  })
  test('no bot has a backup elsewhere: they all go (the option changes nothing)', () => {
    const one = { name: 'x', botCount: 1, backedUpBots: 0 }
    expect(removalText(one, false)).toEqual(removalText(one, true))
    expect(removalText(one, false).join(' ')).toMatch(/O bot dela é apagado/)
  })
  test('every bot has a backup: none is deleted by default', () => {
    const t = removalText({ name: 'x', botCount: 1, backedUpBots: 1 }, false).join(' ')
    expect(t).toMatch(/O bot que tem backup em outra máquina continua/)
    expect(t).not.toMatch(/apagado do painel/)
  })
})
