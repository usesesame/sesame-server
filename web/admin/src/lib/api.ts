import { apiURL } from './runtime-config'

export { apiURL }

const REQUEST_TIMEOUT_MS = 8_000

export class APIError extends Error {
  constructor(message: string, public status: number, public code = '') { super(message) }
}

export type MutationGuard = { active: () => boolean; deadline: number; signal?: AbortSignal }

function requireActive(guard?: MutationGuard) {
  if (!guard) return
  if (!(Date.now() < guard.deadline)) throw new APIError('The confirmation expired.', 0, 'request_expired')
  if (!guard.active()) throw new APIError('The action was cancelled.', 0, 'request_cancelled')
}

type StepUpHandler = (guard?: MutationGuard) => Promise<boolean>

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
async function perform<T>(path: string, init: RequestInit, allowRetry: boolean, owner: Session, guard?: MutationGuard): Promise<T> {
  requireSession(owner)
  requireActive(guard)
  const method = (init.method || 'GET').toUpperCase()
  const headers = new Headers(init.headers)
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method)) headers.set('X-Sesame-CSRF', await csrfToken(owner))
  requireSession(owner)
  if (init.body) headers.set('Content-Type', 'application/json')
  requireActive(guard)
  const response = await timedFetch(path, { ...init, headers })
  requireSession(owner)
  if (response.status === 204) return undefined as T
  const body = await response.json().catch(() => ({})) as { error?: { code?: string; message?: string } }
  requireSession(owner)
  if (!response.ok) {
    const refusal = response.status === 403 ? body.error?.code : undefined
    if (refusal === 'invalid_csrf' && owner.csrf === headers.get('X-Sesame-CSRF')) owner.csrf = ''
    if (refusal === 'invalid_csrf' || refusal === 'admin_step_up_required') requireActive(guard)
    if (refusal === 'invalid_csrf' && allowRetry) return perform<T>(path, init, false, owner, guard)
    if (refusal === 'admin_step_up_required' && allowRetry && owner.stepUp) {
      if (await owner.stepUp(guard)) return perform<T>(path, init, false, owner, guard)
      requireActive(guard)
      throw new APIError('The action was cancelled.', response.status, 'admin_step_up_cancelled')
    }
    throw new APIError(body.error?.message || 'The request could not be completed.', response.status, body.error?.code)
  }
  return body as T
}

export function mutate<T>(path: string, method: 'POST' | 'PATCH' | 'PUT' | 'DELETE', body?: unknown, guard?: MutationGuard) {
  return perform<T>(path, { method, body: body === undefined ? undefined : JSON.stringify(body) }, true, session, guard)
}

export function bindSessionCleanup(path: string) {
  const owner = session
  return (body: unknown) => perform(path, { method: 'POST', body: JSON.stringify(body) }, false, owner).catch(() => undefined)
}
