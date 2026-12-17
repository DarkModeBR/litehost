import { describe, expect, it } from 'vitest'
import { normalizeSlug, portError, siteAddress, siteError, slugError, portHint, PORT_HINT } from './sites.js'

describe('normalizeSlug', () => {
  it('trims and lowercases', () => {
    expect(normalizeSlug('  Meu-Bot ')).toBe('meu-bot')
    expect(normalizeSlug(undefined)).toBe('')
  })
})

describe('slugError', () => {
  it('accepts lowercase letters, digits and inner hyphens up to 32', () => {
    for (const s of ['a', '0', 'meu-bot', 'a1-b2', 'x'.repeat(32)]) expect(slugError(s)).toBe('')
  })
  it('explains what is wrong', () => {
    expect(slugError('')).toBe('Escolha o endereço do site.')
    for (const s of ['-a', 'a-', 'meu_bot', 'meu.bot', 'meu bot', 'ação', 'x'.repeat(33)]) {
      expect(slugError(s)).toBe('Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim.')
    }
    for (const s of ['www', 'api', 'painel', 'admin', 'mail']) expect(slugError(s)).toBe('Esse endereço é reservado; escolha outro.')
  })
  it('checks the normalized form', () => {
    expect(slugError(' Meu-Bot ')).toBe('')
  })
})

describe('portError', () => {
  it('wants 1024–65535', () => {
    expect(portError(3000)).toBe('')
    expect(portError('8080')).toBe('')
    expect(portError(1024)).toBe('')
    expect(portError(65535)).toBe('')
    for (const p of [80, 1023, 65536, '', 'abc', 3000.5, null]) expect(portError(p)).toBe('A porta deve ficar entre 1024 e 65535.')
  })
})

describe('siteError', () => {
  it('lets a disabled site stay empty', () => {
    expect(siteError({ enabled: false, slug: '', port: '' })).toBe('')
    expect(siteError({ enabled: false, slug: 'api', port: 3000 })).toBe('Esse endereço é reservado; escolha outro.')
    expect(siteError({ enabled: true, slug: 'ok', port: 80 })).toBe('A porta deve ficar entre 1024 e 65535.')
    expect(siteError({ enabled: true, slug: '', port: 3000 })).toBe('Escolha o endereço do site.')
    expect(siteError({ enabled: true, slug: 'ok', port: 3000 })).toBe('')
  })
})

describe('siteAddress', () => {
  const site = { prefix: 'https://', suffix: '.litehost.duckdns.org' }
  it('previews the address as it is typed', () => {
    expect(siteAddress(site, ' Meu-Bot')).toBe('https://meu-bot.litehost.duckdns.org')
    expect(siteAddress(site, '')).toBe('https://<nome>.litehost.duckdns.org')
    expect(siteAddress(undefined, 'x')).toBe('')
  })
})

describe('portHint', () => {
  it('shows how to listen in the bot language', () => {
    expect(PORT_HINT).toBe("Seu bot precisa escutar em process.env.PORT / os.environ['PORT'].")
    expect(portHint('node')).toContain('process.env.PORT')
    expect(portHint('python')).toContain("os.environ['PORT']")
  })
})
