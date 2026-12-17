// Hash router: #/login, #/bots, #/bots/new, #/bots/:id, #/machines, #/settings.
import { writable } from 'svelte/store'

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

if (hasWindow) {
  window.addEventListener('hashchange', () => route.set(parseRoute(window.location.hash)))
}

/** navigate('#/bots') changes the hash (or re-emits the route when it is already current). */
export function navigate(hash) {
  if (!hasWindow) return
  if (window.location.hash === hash) route.set(parseRoute(hash))
  else window.location.hash = hash
}
