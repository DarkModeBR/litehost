// JSON client for the panel API. The session is an HttpOnly cookie: JavaScript never sees a
// token. Same-origin fetch/XHR carry the Origin header the panel checks on state changes.
import { navigate } from './router.js'

export class ApiError extends Error {
  constructor(message, status, data) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.data = data
  }
}

const NETWORK_MSG = 'Não foi possível falar com o painel. Verifique sua conexão.'

const unauthorizedHandlers = new Set()

/** Registers fn to run on any 401 (except a wrong password at login). Returns an unregister fn. */
export function onUnauthorized(fn) {
  unauthorizedHandlers.add(fn)
  return () => unauthorizedHandlers.delete(fn)
}

function handleStatus(status, path) {
  if (status === 401 && path !== '/api/login') {
    for (const fn of unauthorizedHandlers) fn()
    navigate('#/login')
  }
}

function errorFrom(status, data) {
  const msg = data && typeof data.error === 'string' && data.error ? data.error : `Erro ${status} no painel.`
  return new ApiError(msg, status, data)
}

/** api('POST', '/api/bots/x/start') → parsed JSON. Throws ApiError with the server's pt-BR message. */
export async function api(method, path, body) {
  const opts = { method, credentials: 'same-origin', headers: { Accept: 'application/json' } }
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }
  let res
  try {
    res = await fetch(path, opts)
  } catch {
    throw new ApiError(NETWORK_MSG, 0, null)
  }
  const data = await res.json().catch(() => null)
  handleStatus(res.status, path)
  if (!res.ok) throw errorFrom(res.status, data)
  return data
}

/**
 * uploadZip(file, onProgress) → {uploadId, detection, fileCount}. Uses XHR multipart so the
 * caller gets upload progress: onProgress(fraction 0..1).
 */
export function uploadZip(file, onProgress) {
  return uploadForm('/api/uploads', file, onProgress).promise
}

/**
 * uploadForm(url, file, onProgress) → {promise, abort}: POSTs file as the multipart field
 * "file" with XHR (for progress), resolving to the parsed JSON reply.
 */
export function uploadForm(url, file, onProgress) {
  const xhr = new XMLHttpRequest()
  const promise = new Promise((resolve, reject) => {
    xhr.open('POST', url)
    xhr.responseType = 'json'
    xhr.setRequestHeader('Accept', 'application/json')
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && onProgress) onProgress(e.loaded / e.total)
    }
    xhr.onload = () => {
      const data = xhr.response
      handleStatus(xhr.status, url)
      if (xhr.status >= 200 && xhr.status < 300) {
        if (onProgress) onProgress(1)
        resolve(data)
      } else {
        reject(errorFrom(xhr.status, data))
      }
    }
    xhr.onerror = () => reject(new ApiError(NETWORK_MSG, 0, null))
    xhr.onabort = () => reject(new ApiError('Envio cancelado.', 0, null))
    const form = new FormData()
    form.append('file', file, file.name)
    xhr.send(form)
  })
  return { promise, abort: () => xhr.abort() }
}
