import { describe, expect, test } from 'vitest'
import {
  joinPath,
  parentPath,
  baseName,
  crumbs,
  languageFor,
  languageLabel,
  fileIcon,
  isDbName,
  downloadProbeUrl,
  latest,
  isBinaryName,
  nameError,
  filesUrl,
  downloadFileUrl,
  conflictingNames,
} from './files.js'

describe('paths', () => {
  test('joinPath joins under the root and a dir', () => {
    expect(joinPath('', 'a.txt')).toBe('a.txt')
    expect(joinPath('.', 'a.txt')).toBe('a.txt')
    expect(joinPath('src', 'a.txt')).toBe('src/a.txt')
    expect(joinPath('src/', 'a.txt')).toBe('src/a.txt')
    expect(joinPath('/src/lib/', 'x')).toBe('src/lib/x')
  })

  test('parentPath and baseName', () => {
    expect(parentPath('src/lib/x.js')).toBe('src/lib')
    expect(parentPath('x.js')).toBe('')
    expect(parentPath('')).toBe('')
    expect(baseName('src/lib/x.js')).toBe('x.js')
    expect(baseName('x.js')).toBe('x.js')
    expect(baseName('')).toBe('')
  })

  test('crumbs start at app and accumulate the path', () => {
    expect(crumbs('')).toEqual([{ name: 'app', path: '' }])
    expect(crumbs('src/lib')).toEqual([
      { name: 'app', path: '' },
      { name: 'src', path: 'src' },
      { name: 'lib', path: 'src/lib' },
    ])
    expect(crumbs('/a//b/')).toEqual([
      { name: 'app', path: '' },
      { name: 'a', path: 'a' },
      { name: 'b', path: 'a/b' },
    ])
  })

  test('urls escape the path', () => {
    expect(filesUrl('ab12cd34', 'sub dir/a&b')).toBe('/api/bots/ab12cd34/files?path=sub%20dir%2Fa%26b')
    expect(filesUrl('ab12cd34', '', '/content')).toBe('/api/bots/ab12cd34/files/content?path=')
    expect(downloadFileUrl('ab12cd34', 'logs/saída.log')).toBe('/api/bots/ab12cd34/files/download?path=logs%2Fsa%C3%ADda.log')
  })
})

describe('languages', () => {
  test.each([
    ['index.js', 'javascript'],
    ['bot.mjs', 'javascript'],
    ['x.cjs', 'javascript'],
    ['App.jsx', 'javascript'],
    ['main.ts', 'typescript'],
    ['view.tsx', 'typescript'],
    ['package.json', 'json'],
    ['tsconfig.json', 'json'],
    ['main.py', 'python'],
    ['README.md', 'markdown'],
    ['docker-compose.yml', 'yaml'],
    ['config.YAML', 'yaml'],
    ['.env', 'properties'],
    ['.env.local', 'properties'],
    ['app.properties', 'properties'],
    ['setup.cfg', 'properties'],
    ['config.ini', 'properties'],
    ['requirements.txt', null],
    ['Procfile', null],
  ])('%s → %s', (name, lang) => {
    expect(languageFor(name)).toBe(lang)
  })

  test('labels', () => {
    expect(languageLabel('javascript')).toBe('JavaScript')
    expect(languageLabel('properties')).toBe('Variáveis / INI')
    expect(languageLabel(null)).toBe('Texto')
  })
})

describe('icons and binaries', () => {
  test('dirs, links and known kinds', () => {
    expect(fileIcon({ name: 'src', dir: true })).toBe('bi-folder-fill')
    expect(fileIcon({ name: 'node_modules', dir: true, link: true })).toBe('bi-folder-symlink-fill')
    expect(fileIcon({ name: 'a.js' })).toBe('bi-filetype-js')
    expect(fileIcon({ name: 'a.py' })).toBe('bi-filetype-py')
    expect(fileIcon({ name: 'data.db' })).toBe('bi-database')
    expect(fileIcon({ name: 'x.log' })).toBe('bi-journal-text')
    expect(fileIcon({ name: 'a.png' })).toBe('bi-file-earmark-image')
    expect(fileIcon({ name: 'a.zip' })).toBe('bi-file-earmark-zip')
    expect(fileIcon({ name: 'whatever' })).toBe('bi-file-earmark')
    expect(fileIcon({ name: 'l', link: true })).toBe('bi-link-45deg')
  })

  test('isBinaryName', () => {
    for (const n of ['data.db', 'x.sqlite3', 'a.PNG', 'b.zip', 'c.node', 'd.pyc']) expect(isBinaryName(n)).toBe(true)
    for (const n of ['a.js', 'config.json', '.env', 'x.log', 'Procfile']) expect(isBinaryName(n)).toBe(false)
  })
})

describe('nameError', () => {
  test.each([
    ['', 'Informe um nome.'],
    ['   ', 'Informe um nome.'],
    ['.', 'Nome inválido.'],
    ['..', 'Nome inválido.'],
    ['a/b', 'O nome não pode ter "/" nem "\\".'],
    ['a\\b', 'O nome não pode ter "/" nem "\\".'],
    ['x'.repeat(256), 'Nome longo demais.'],
    ['config.json', ''],
    ['.env', ''],
    ['minha pasta', ''],
  ])('%j → %j', (name, msg) => {
    expect(nameError(name)).toBe(msg)
  })

  test('an existing name is refused', () => {
    expect(nameError('a.txt', ['a.txt', 'b'])).toBe('Já existe um item com esse nome aqui.')
  })
})

test('conflictingNames lists uploads that would replace a file', () => {
  const entries = [{ name: 'a.txt' }, { name: 'src', dir: true }]
  expect(conflictingNames(entries, [{ name: 'a.txt' }, { name: 'b.txt' }, { name: 'src' }])).toEqual(['a.txt', 'src'])
  expect(conflictingNames([], [{ name: 'a' }])).toEqual([])
})

describe('fix round 1 helpers', () => {
  test('isDbName spots SQLite files', () => {
    for (const n of ['data.db', 'X.SQLITE', 'a.sqlite3']) expect(isDbName(n)).toBe(true)
    for (const n of ['db', 'data.db.bak', 'notes.txt', '.db']) expect(isDbName(n)).toBe(false)
  })

  test('downloadProbeUrl asks the same download as a probe', () => {
    expect(downloadProbeUrl('ab12cd34', 'logs/a b.log')).toBe(`${downloadFileUrl('ab12cd34', 'logs/a b.log')}&probe=1`)
  })

  test('other entries (FIFO, socket, device) get their own icon', () => {
    expect(fileIcon({ name: 'config.json', other: true })).toBe('bi-question-square')
  })

  test('latest() only lets the newest request through', () => {
    const l = latest()
    const a = l.next()
    const b = l.next()
    expect(l.current(a)).toBe(false)
    expect(l.current(b)).toBe(true)
  })
})
