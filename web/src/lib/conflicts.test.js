import { test, expect } from 'vitest'
import { pluralize, normalizePreview, summarize, applyBody } from './conflicts.js'

test('pluralize', () => {
  expect(pluralize(1, 'arquivo', 'arquivos')).toBe('1 arquivo')
  expect(pluralize(0, 'arquivo', 'arquivos')).toBe('0 arquivos')
  expect(pluralize(3, 'arquivo', 'arquivos')).toBe('3 arquivos')
})

test('normalizePreview takes counts from the lists when the agent sends none', () => {
  expect(normalizePreview({ conflicts: ['a', 'b'], dataFileCount: 5 })).toEqual({
    conflicts: ['a', 'b'],
    conflictCount: 2,
    dataFileCount: 5,
    detection: undefined,
  })
  expect(normalizePreview({ conflicts: ['a'], conflictCount: 40 }).conflictCount).toBe(40)
  expect(normalizePreview(null).conflicts).toEqual([])
})

test('summarize counts chosen and kept files', () => {
  const p = normalizePreview({ conflicts: ['a.db', 'b.json'], dataFileCount: 4 })
  expect(summarize(p, {}, false)).toEqual({ chosen: [], kept: 4, allChecked: false })
  expect(summarize(p, { 'a.db': true, 'zzz': true }, false)).toEqual({ chosen: ['a.db'], kept: 3, allChecked: false })
  expect(summarize(p, { 'a.db': true, 'b.json': true }, false).allChecked).toBe(true)
  expect(summarize(p, { 'a.db': true }, true).kept).toBe(0)
  expect(summarize(null, {}, false)).toEqual({ chosen: [], kept: 0, allChecked: false })
})

test('applyBody sends the ticked files, or nothing when replacing everything', () => {
  const p = normalizePreview({ conflicts: ['a.db', 'b.json'], dataFileCount: 4 })
  expect(applyBody(p, { 'b.json': true }, false)).toEqual({ overwrite: ['b.json'], replaceAll: false })
  expect(applyBody(p, { 'b.json': true }, true)).toEqual({ overwrite: [], replaceAll: true })
})
