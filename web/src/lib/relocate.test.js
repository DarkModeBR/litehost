import { describe, expect, test } from 'vitest'
import { machineChoices, defaultChoice, freeText, restoreNotes, moveNotes } from './relocate.js'

const bot = { id: 'abcd1234', nodeId: 'n1', memoryMb: 128 }
const nodes = [
  { id: 'n1', name: 'Atual', online: true, freeMb: 50, totalMb: 1004 },
  { id: 'n2', name: 'Cheia', online: true, freeMb: 100, totalMb: 1004 },
  { id: 'n3', name: 'Beta', online: true, freeMb: 600, totalMb: 1004 },
  { id: 'n4', name: 'Alfa', online: true, freeMb: 700, totalMb: 1004 },
  { id: 'n5', name: 'Desligada', online: false, freeMb: 900, totalMb: 1004 },
]

describe('machineChoices', () => {
  test('move: other machines, usable first by most free RAM, with the reason the others are not', () => {
    const cs = machineChoices(nodes, bot)
    expect(cs.map((c) => c.id)).toEqual(['n4', 'n3', 'n5', 'n2'])
    expect(cs.find((c) => c.id === 'n2')).toMatchObject({ usable: false, reason: 'RAM livre insuficiente' })
    expect(cs.find((c) => c.id === 'n5')).toMatchObject({ usable: false, reason: 'Offline' })
    expect(cs.find((c) => c.id === 'n4')).toMatchObject({ usable: true, reason: '', current: false })
  })

  test('restore: the current machine comes first and needs no free RAM (the bot is already there)', () => {
    const cs = machineChoices(nodes, bot, { includeCurrent: true })
    expect(cs[0]).toMatchObject({ id: 'n1', current: true, usable: true })
    expect(defaultChoice(cs)).toBe('n1')
  })

  test('restore with the current machine offline defaults to the best other one', () => {
    const down = nodes.map((n) => (n.id === 'n1' ? { ...n, online: false } : n))
    const cs = machineChoices(down, bot, { includeCurrent: true })
    expect(cs.find((c) => c.id === 'n1')).toMatchObject({ usable: false, reason: 'Offline' })
    expect(defaultChoice(cs)).toBe('n4')
  })

  test('nothing usable', () => {
    expect(defaultChoice(machineChoices([nodes[1]], bot))).toBe('')
    expect(machineChoices(null, bot)).toEqual([])
  })

  test('a missing freeMb counts as none', () => {
    const cs = machineChoices([{ id: 'x', name: 'X', online: true }], bot)
    expect(cs[0]).toMatchObject({ freeMb: 0, usable: false })
  })
})

test('freeText', () => {
  expect(freeText({ online: true, freeMb: 612 })).toBe('612 MB livres')
  expect(freeText({ online: true, freeMb: -40 })).toBe('0 MB livres')
  expect(freeText({ online: false, freeMb: 600 })).toBe('offline')
})

describe('restoreNotes', () => {
  const when = '16/12/2026, 04:00'
  test('same machine: safety backup first, overwrite, env kept', () => {
    const t = restoreNotes({ same: true, currentOnline: true, targetName: 'Atual', when }).map((n) => n.text).join(' ')
    expect(t).toMatch(/backup de segurança/)
    expect(t).toContain(when)
    expect(t).toMatch(/substituído/)
    expect(t).toMatch(/variáveis/)
  })
  test('elsewhere with the current machine online: stops and removes it there', () => {
    const t = restoreNotes({ same: false, currentOnline: true, targetName: 'Nova', when }).map((n) => n.text).join(' ')
    expect(t).toMatch(/backup de segurança/)
    expect(t).toMatch(/apagado da máquina atual/)
    expect(t).toContain('Nova')
  })
  test('elsewhere with the current machine offline: the recover path', () => {
    const t = restoreNotes({ same: false, currentOnline: false, targetName: 'Nova', when }).map((n) => n.text).join(' ')
    expect(t).not.toMatch(/backup de segurança/)
    expect(t).toMatch(/offline/)
    expect(t).toMatch(/apagada sozinha/)
  })
  test('elsewhere with the machine removed from the panel: recreated there, no old copy to wait for', () => {
    const t = restoreNotes({ same: false, currentOnline: false, targetName: 'Nova', when, removed: true }).map((n) => n.text).join(' ')
    expect(t).toMatch(/removida do painel/)
    expect(t).toContain('Nova')
    expect(t).not.toMatch(/apagada sozinha/)
  })
  test('every note has an icon', () => {
    for (const n of restoreNotes({ same: true, currentOnline: true, targetName: 'A', when })) expect(n.icon).toMatch(/^bi-/)
    for (const n of moveNotes()) expect(n.icon).toMatch(/^bi-/)
  })
})

test('moveNotes says the bot is down a few minutes', () => {
  expect(moveNotes().map((n) => n.text).join(' ')).toMatch(/fora do ar alguns minutos/)
})

test('moveNotes does not promise the bot always comes back', () => {
  const text = moveNotes().map((n) => n.text).join(' ')
  expect(text).not.toMatch(/volta a rodar/)
  expect(text).toMatch(/avisa se não conseguir/)
})
