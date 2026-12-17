// Unsaved-changes guard. The file editor marks itself dirty here; everything that could
// unmount it (its own back button, BotDetail's tabs, the hash router) asks guardLeave()
// first. While something is unsaved the step waits in leaveAsk, and the one LeaveGuard
// dialog (mounted in App) either discards and goes on, or stays.
import { writable } from 'svelte/store'

const dirty = new Map() // key → name of the unsaved file
let pending = null

/** leaveAsk: {name} while a step waits for "Descartar" / "Continuar editando", else null. */
export const leaveAsk = writable(null)

/** markDirty(key, name) marks an editor as holding unsaved edits; markDirty(key, false) clears it. */
export function markDirty(key, name) {
  if (name) dirty.set(key, String(name))
  else dirty.delete(key)
}

export function hasUnsaved() {
  return dirty.size > 0
}

/** guardLeave runs proceed now (→ true) or, with unsaved edits, once the user discards them (→ false). */
export function guardLeave(proceed) {
  if (!hasUnsaved()) {
    proceed()
    return true
  }
  pending = proceed
  leaveAsk.set({ name: dirty.values().next().value })
  return false
}

/** confirmLeave discards the unsaved edits and runs the waiting step. */
export function confirmLeave() {
  const p = pending
  pending = null
  leaveAsk.set(null)
  if (!p) return
  dirty.clear()
  p()
}

/** cancelLeave keeps editing: the waiting step is dropped. */
export function cancelLeave() {
  pending = null
  leaveAsk.set(null)
}
