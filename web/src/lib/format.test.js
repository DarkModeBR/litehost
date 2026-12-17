import { test, expect } from 'vitest'
import { formatMB, formatBytes, formatPercent, statusLabel, statusTone, displayStatus, parseDotEnv } from './format.js'

test('formatMB', () => { expect(formatMB(128)).toBe('128 MB'); expect(formatMB(1536)).toBe('1,5 GB') })
test('statusLabel', () => { expect(statusLabel('install_failed')).toBe('Erro na instalação') })
test('parseDotEnv', () => {
  const { env, errors } = parseDotEnv('# c\nTOKEN="abc def"\nexport ID=123\nURL=https://x?a=1#frag\nBAD LINE\n')
  expect(env).toEqual({ TOKEN: 'abc def', ID: '123', URL: 'https://x?a=1#frag' })
  expect(errors).toHaveLength(1)
})

test('formatMB edge cases', () => {
  expect(formatMB(1024)).toBe('1 GB')
  expect(formatMB(900)).toBe('900 MB')
  expect(formatMB(0)).toBe('0 MB')
  expect(formatMB(null)).toBe('—')
})

test('formatBytes', () => {
  expect(formatBytes(512)).toBe('512 B')
  expect(formatBytes(1536)).toBe('1,5 KB')
  expect(formatBytes(50 * 1024 * 1024)).toBe('50 MB')
  expect(formatBytes(3 * 1024 ** 3 + 1024 ** 3 / 4)).toBe('3,3 GB')
  expect(formatBytes(undefined)).toBe('—')
})

test('formatPercent', () => {
  expect(formatPercent(12.345)).toBe('12,3%')
  expect(formatPercent(0)).toBe('0%')
})

test('statusLabel covers every status', () => {
  expect(statusLabel('running')).toBe('Online')
  expect(statusLabel('restarting')).toBe('Reiniciando')
  expect(statusLabel('stopped')).toBe('Desligado')
  expect(statusLabel('failed')).toBe('Falhou')
  expect(statusLabel('installing')).toBe('Instalando')
  expect(statusLabel('missing')).toBe('Não encontrado')
  expect(statusLabel('offline')).toBe('Máquina offline')
})

test('statusTone and displayStatus', () => {
  expect(statusTone('running')).toBe('ok')
  expect(statusTone('installing')).toBe('busy')
  expect(statusTone('failed')).toBe('bad')
  expect(statusTone('stopped')).toBe('idle')
  expect(statusTone('offline')).toBe('off')
  expect(displayStatus('running', false)).toBe('offline')
  expect(displayStatus('running', true)).toBe('running')
  expect(displayStatus('stopped', undefined)).toBe('stopped')
})

test('parseDotEnv quoting, comments and errors', () => {
  const src = [
    "SINGLE='a \"b\" $c'",
    'DQ="say \\"hi\\" \\\\ ok" # comment',
    '  SPACED = value with spaces  ',
    'EMPTY=',
    'DOLLAR=p$ss#word',
    'export  LAST=1',
    'LAST=2',
    '1BAD=x',
    'OPEN="never closed',
    'TRAIL="x" junk',
    '',
    '   # indented comment',
  ].join('\r\n')
  const { env, errors } = parseDotEnv(src)
  expect(env).toEqual({
    SINGLE: 'a "b" $c',
    DQ: 'say "hi" \\ ok',
    SPACED: 'value with spaces',
    EMPTY: '',
    DOLLAR: 'p$ss#word',
    LAST: '2',
  })
  expect(errors.map((e) => e.line)).toEqual([8, 9, 10])
  expect(errors[0].message).toMatch(/^Linha 8:/)
})

test('languageLabel', async () => {
  const { languageLabel } = await import('./format.js')
  expect(languageLabel('node')).toBe('Node.js')
  expect(languageLabel('python')).toBe('Python')
  expect(languageLabel('ruby')).toBe('ruby')
})

test('since: relative time in pt-BR', async () => {
  const { since } = await import('./format.js')
  const now = Date.parse('2026-12-17T12:00:00Z')
  expect(since('2026-12-17T11:59:30Z', now)).toBe('há instantes')
  expect(since('2026-12-17T12:00:30Z', now)).toBe('há instantes') // clock skew
  expect(since('2026-12-17T11:55:00Z', now)).toBe('há 5 min')
  expect(since('2026-12-17T11:00:01Z', now)).toBe('há 59 min')
  expect(since('2026-12-17T09:00:00Z', now)).toBe('há 3 h')
  expect(since('2026-12-16T11:00:00Z', now)).toBe('há 1 dia')
  expect(since('2026-12-10T12:00:00Z', now)).toBe('há 7 dias')
  expect(since('2026-10-01T12:00:00Z', now)).toMatch(/^em \d{2}\/10\/2026/)
  expect(since(null, now)).toBe('')
  expect(since('nope', now)).toBe('')
})

test('meterLevel: amber above 75 %, red above 90 %', async () => {
  const { meterLevel } = await import('./format.js')
  expect(meterLevel(0)).toBe('normal')
  expect(meterLevel(0.75)).toBe('normal')
  expect(meterLevel(0.76)).toBe('warn')
  expect(meterLevel(0.9)).toBe('warn')
  expect(meterLevel(0.91)).toBe('hot')
  expect(meterLevel(NaN)).toBe('normal')
})

test('restarting is amber; languageIcon', async () => {
  const { statusTone, languageIcon } = await import('./format.js')
  expect(statusTone('restarting')).toBe('warn')
  expect(languageIcon('node')).toBe('bi-filetype-js')
  expect(languageIcon('python')).toBe('bi-filetype-py')
  expect(languageIcon('ruby')).toBe('bi-file-earmark-code')
})
