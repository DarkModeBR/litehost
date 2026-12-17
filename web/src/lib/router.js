// Hash router: #/login, #/bots, #/bots/new, #/bots/:id, #/machines, #/settings.
import { writable } from 'svelte/store'
import { guardLeave, hasUnsaved } from './unsaved.js'

const ID_RE = /^[a-z0-9]{8}$/

/** parseRoute('#/bots/ab12cd34') → {name: 'bot', params: {id: 'ab12cd34'}}. */
export function parseRoute(hash) {
  let path = String(hash ?? '').replace(/^#/, '')
  if (path.length > 1) path = path.replace(/\/+$/, '')
  const r = (name, params = {}) => ({ name, params })
  if (path === '' || path === '/' || path === '/bots') return r('bots')
  if (path === '/login') return r('login')
  if (path === '/bots/new') return r('newBot')
  if (path === '/machines') return r('machines')
  if (path === '/settings') return r('settings')
  const m = path.match(/^\/bots\/([^/]+)$/)
  if (m && ID_RE.test(m[1])) return r('bot', { id: m[1] })
  return r('notFound')
}

const hasWindow = typeof window !== 'undefined'

export const route = writable(parseRoute(hasWindow ? window.location.hash : ''))

// The hash of the page on screen. A hashchange can't be cancelled, so leaving a page with
// unsaved edits puts this hash back (no new history entry) and asks before going on.
let shown = hasWindow ? window.location.hash : ''

/** resetShown sets the hash the router considers on screen (tests). */
export function resetShown(hash) {
  shown = hash
}

const browserHash = {
  replace: (h) => window.history.replaceState(window.history.state, '', h || window.location.pathname + window.location.search),
  go: (h) => {
    window.location.hash = h
  },
}

/** followHash handles a hash change to next: the new route, or (with unsaved edits) a question first. */
export function followHash(next, env = browserHash) {
  if (next === shown) return
  if (!hasUnsaved()) {
    shown = next
    route.set(parseRoute(next))
    return
  }
  env.replace(shown)
  guardLeave(() => env.go(next))
}

if (hasWindow) {
  window.addEventListener('hashchange', () => followHash(window.location.hash))
}

/** navigate('#/bots') changes the hash (or re-emits the route when it is already current). */
export function navigate(hash) {
  if (!hasWindow) return
  if (window.location.hash === hash) route.set(parseRoute(hash))
  else window.location.hash = hash
}
