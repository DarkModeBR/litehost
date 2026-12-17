import { describe, expect, test } from 'vitest'
import { panelBackupView, isStale, liveProgress, panelDownloadUrl, panelProbeUrl, PANEL_BACKUP_KEEP } from './panelbackup.js'

const HOUR = 3600 * 1000
const now = Date.UTC(2026, 11, 17, 12, 0, 0)
const at = (hoursAgo) => Math.floor((now - hoursAgo * HOUR) / 1000)

describe('panelBackupView', () => {
  test('no backup yet', () => {
    expect(panelBackupView(null, now)).toEqual({ state: 'none', copy: null, failure: null, running: false, stale: true })
    expect(panelBackupView({ last: null, lastOk: null, running: true }, now).running).toBe(true)
  })

  test('the latest attempt worked', () => {
    const ok = { at: at(3), nodeId: 'n1', nodeName: 'guarda', size: 2048, error: '', available: true }
    const v = panelBackupView({ last: ok, lastOk: ok, running: false }, now)
    expect(v.state).toBe('ok')
    expect(v.copy).toBe(ok)
    expect(v.failure).toBe(null)
    expect(v.stale).toBe(false)
  })

  test('a failed attempt keeps showing the last good copy', () => {
    const ok = { at: at(30), nodeId: 'n1', nodeName: 'guarda', size: 2048, error: '' }
    const bad = { at: at(2), nodeId: 'n1', nodeName: 'guarda', size: 0, error: 'Sem espaço em disco.' }
    const v = panelBackupView({ last: bad, lastOk: ok }, now)
    expect(v.state).toBe('failed')
    expect(v.copy).toBe(ok)
    expect(v.failure).toBe(bad)
    expect(v.stale).toBe(true)
  })

  test('failed with no copy ever', () => {
    const bad = { at: at(1), nodeId: '', nodeName: '', size: 0, error: 'Nenhuma outra máquina online.' }
    const v = panelBackupView({ last: bad, lastOk: null }, now)
    expect(v.state).toBe('failed')
    expect(v.copy).toBe(null)
  })
})

test('isStale: older than 26 h or missing', () => {
  expect(isStale(null, now)).toBe(true)
  expect(isStale({ at: at(25) }, now)).toBe(false)
  expect(isStale({ at: at(27) }, now)).toBe(true)
})

test('download urls', () => {
  expect(panelDownloadUrl).toBe('/api/panel-backup/download')
  expect(panelProbeUrl).toBe('/api/panel-backup/download?probe=1')
  expect(PANEL_BACKUP_KEEP).toBe(7)
})

describe('liveProgress', () => {
  test('only a running event is progress', () => {
    const run = { phase: 'running', message: 'Copiando o painel…', bytes: 10 }
    expect(liveProgress(run, null)).toBe(run)
    expect(liveProgress({ phase: 'done', message: '', bytes: 0 }, null)).toBe(null)
    expect(liveProgress({}, null)).toBe(null)
    expect(liveProgress(null, null)).toBe(null)
  })

  test('a running event the panel already said is over is ignored; a newer one is shown', () => {
    const lost = { phase: 'running', message: 'Copiando o painel…', bytes: 10 }
    expect(liveProgress(lost, lost)).toBe(null)
    const next = { phase: 'running', message: 'Preparando o backup do painel…', bytes: 0 }
    expect(liveProgress(next, lost)).toBe(next)
  })
})
