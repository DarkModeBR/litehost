// Small notification queue. toast.error(msg) for failures the page can't show inline.
import { writable } from 'svelte/store'

export const toasts = writable([])
let seq = 0

function push(kind, message, ms) {
  const id = ++seq
  toasts.update((list) => [...list.slice(-3), { id, kind, message }])
  setTimeout(() => dismiss(id), ms)
}

export function dismiss(id) {
  toasts.update((list) => list.filter((t) => t.id !== id))
}

export const toast = {
  error: (message) => push('error', message, 7000),
  info: (message) => push('info', message, 4000),
}
