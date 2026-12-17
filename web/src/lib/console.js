// Console helpers: a capped line buffer, ANSI stripping and replay detection.

/** createLineBuffer(max) keeps the last max pushed lines, oldest first. */
export function createLineBuffer(max = 500) {
  let buf = []
  return {
    push(line) {
      buf.push(line)
      if (buf.length > max) buf.splice(0, buf.length - max)
    },
    lines() {
      return buf.slice()
    },
    clear() {
      buf = []
    },
  }
}

// CSI (ESC [ … final), OSC (ESC ] … BEL | ESC \) and the other two-byte ESC sequences.
const ANSI_RE = /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[@-Z\\-_]/g

/** stripAnsi('\x1b[32mok\x1b[0m') → 'ok'. */
export function stripAnsi(s) {
  if (s === null || s === undefined) return ''
  return String(s).replace(ANSI_RE, '')
}

/**
 * replayOverlap(history, incoming, key) → how many leading incoming lines are a replay of
 * lines already in history. After a reconnect the agent re-sends its log tail (journalctl
 * -n 500, or install.log), stamped with a new time, so only the text can tell. The replay's
 * first lines must match a run of history that either reaches history's end (the tail we
 * already had) or swallows the whole replay (a tail we already hold). The longest wins.
 */
export function replayOverlap(history, incoming, key = (l) => l) {
  const h = history.map(key)
  const r = incoming.map(key)
  let best = 0
  for (let k = 0; k < h.length; k++) {
    let len = 0
    while (len < r.length && k + len < h.length && h[k + len] === r[len]) len++
    if (len > best && (k + len === h.length || len === r.length)) best = len
  }
  return best
}
