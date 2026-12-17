// The panel's own backup (Configurações → Backup do painel): GET /api/panel-backup answers
// {last, lastOk, running}; last is the latest attempt (error set when it failed), lastOk the
// latest good copy. Times are unix seconds.

export const PANEL_BACKUP_URL = '/api/panel-backup'
export const panelDownloadUrl = '/api/panel-backup/download'
/** The same download as a probe: the panel answers {} or the JSON error, without the zip. */
export const panelProbeUrl = `${panelDownloadUrl}?probe=1`
/** How many copies the machine that keeps them holds. */
export const PANEL_BACKUP_KEEP = 7

const STALE_MS = 26 * 3600 * 1000

/** isStale(copy, now) → true when there is no good copy or it is older than 26 h. */
export function isStale(copy, now = Date.now()) {
  return !copy || Number(now) - Number(copy.at) * 1000 > STALE_MS
}

/**
 * panelBackupView(res, now) → {state: 'none'|'ok'|'failed', copy, failure, running, stale}:
 * copy is the latest good copy (it may be older than a failed attempt), failure the latest
 * attempt when it failed.
 */
export function panelBackupView(res, now = Date.now()) {
  const last = res?.last ?? null
  const copy = res?.lastOk ?? null
  const failed = !!(last && last.error)
  return {
    state: !last ? 'none' : failed ? 'failed' : 'ok',
    copy,
    failure: failed ? last : null,
    running: !!res?.running,
    stale: isStale(copy, now),
  }
}

/** How often the card asks the panel again while a backup runs (in case an event is lost). */
export const PANEL_BACKUP_POLL_MS = 5000

/**
 * liveProgress(live, stale) → the live panel.backup event to show as progress, or null: only a
 * running one, and not `stale`, the live value the panel already said is over (it was there
 * when a status request was sent and the answer said running:false; its done/failed event was
 * lost, as on a reconnect or a panel restart mid-backup).
 */
export function liveProgress(live, stale) {
  return live && live.phase === 'running' && live !== stale ? live : null
}
