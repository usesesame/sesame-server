import { apiURL } from './runtime-config'

export { apiURL }

const REQUEST_TIMEOUT_MS = 8_000

export class APIError extends Error {
  constructor(message: string, public status: number, public code = '') { super(message) }
}

type StepUpHandler = () => Promise<boolean>

type Session = { csrf: string; stepUp: StepUpHandler | null }
let session: Session = { csrf: '', stepUp: null }

function requireSession(owner: Session) {
  if (owner !== session) throw new APIError('The admin session changed.', 0, 'session_changed')
}

export function onStepUpRequired(handler: StepUpHandler | null) {
  session = { csrf: '', stepUp: handler }
}

async function timedFetch(path: string, init: RequestInit = {}): Promise<Response> {
  const controller = new AbortController()
  const timeout = window.setTimeout(() => controller.abort(), REQUEST_TIMEOUT_MS)

  try {
    return await fetch(`${apiURL}${path}`, {
      ...init,
      credentials: 'include',
      signal: controller.signal,
    })
  } catch (reason) {
    if (reason instanceof DOMException && reason.name === 'AbortError') {
      throw new APIError('The Sesame admin service did not respond. Please try again.', 0, 'timeout')
    }
    const offline = typeof navigator !== 'undefined' && !navigator.onLine
    throw new APIError(
      offline ? 'You appear to be offline. Please reconnect and try again.' : 'The Sesame admin service could not be reached. Please try again.',
      0,
      offline ? 'offline' : 'network_error',
    )
  } finally {
    window.clearTimeout(timeout)
  }
}

async function csrfToken(owner: Session) {
  if (owner.csrf) return owner.csrf
  const response = await timedFetch('/v1/admin/auth/csrf')
  if (!response.ok) throw new APIError('The admin service is unavailable.', response.status)
  owner.csrf = (await response.json() as { token: string }).token
  return owner.csrf
}

export async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  return perform<T>(path, init, true, session)
}

// The CSRF cookie expires after an hour while the admin session lasts eight, so
// a stale token is normal use, not an error. Clear the cached value and retry
// the same request once with a fresh token.
async function perform<T>(path: string, init: RequestInit, allowRetry: boolean, owner: Session): Promise<T> {
  requireSession(owner)
  const method = (init.method || 'GET').toUpperCase()
  const headers = new Headers(init.headers)
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method)) headers.set('X-Sesame-CSRF', await csrfToken(owner))
  requireSession(owner)
  if (init.body) headers.set('Content-Type', 'application/json')
  const response = await timedFetch(path, { ...init, headers })
  requireSession(owner)
  if (response.status === 204) return undefined as T
  const body = await response.json().catch(() => ({})) as { error?: { code?: string; message?: string } }
  requireSession(owner)
  if (!response.ok) {
    if (response.status === 403 && body.error?.code === 'invalid_csrf') {
      owner.csrf = ''
      if (allowRetry) return perform<T>(path, init, false, owner)
    }
    if (response.status === 403 && body.error?.code === 'admin_step_up_required' && allowRetry && owner.stepUp) {
      if (await owner.stepUp()) return perform<T>(path, init, false, owner)
      throw new APIError('The action was cancelled.', response.status, 'admin_step_up_cancelled')
    }
    throw new APIError(body.error?.message || 'The request could not be completed.', response.status, body.error?.code)
  }
  return body as T
}

export function mutate<T>(path: string, method: 'POST' | 'PATCH' | 'PUT' | 'DELETE', body?: unknown) {
  return request<T>(path, { method, body: body === undefined ? undefined : JSON.stringify(body) })
}
