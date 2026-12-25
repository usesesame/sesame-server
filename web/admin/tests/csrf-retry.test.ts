import { deferred } from './deferred'
import { afterEach, expect, test, vi } from 'vitest'

const fetchMock = vi.fn()
vi.stubGlobal('fetch', fetchMock)

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

afterEach(() => {
  fetchMock.mockReset()
})

test('retries a mutation once with a fresh token after invalid_csrf', async () => {
  vi.resetModules()
  const responses = [
    jsonResponse({ token: 'stale-token' }),
    jsonResponse({ error: { code: 'invalid_csrf', message: 'The admin security check expired.' } }, 403),
    jsonResponse({ token: 'fresh-token' }),
    jsonResponse({ updated: true }),
  ]
  fetchMock.mockImplementation(async () => responses.shift())
  const { request } = await import('../src/lib/api')
  const result = await request('/v1/admin/flags/desktop_linking_enabled', { method: 'PATCH', body: JSON.stringify({ enabled: true }) })
  expect(result).toEqual({ updated: true })
  expect(fetchMock).toHaveBeenCalledTimes(4)
  const retry = fetchMock.mock.calls[3]?.[1] as RequestInit
  expect(new Headers(retry.headers).get('X-Sesame-CSRF')).toBe('fresh-token')
})

test('a second invalid_csrf surfaces the error instead of retrying again', async () => {
  vi.resetModules()
  const responses = [
    jsonResponse({ token: 'stale-token' }),
    jsonResponse({ error: { code: 'invalid_csrf', message: 'The admin security check expired.' } }, 403),
    jsonResponse({ token: 'still-stale' }),
    jsonResponse({ error: { code: 'invalid_csrf', message: 'The admin security check expired.' } }, 403),
  ]
  fetchMock.mockImplementation(async () => responses.shift())
  const { request } = await import('../src/lib/api')
  await expect(request('/v1/admin/flags/desktop_linking_enabled', { method: 'PATCH', body: '{}' })).rejects.toMatchObject({
    code: 'invalid_csrf',
    status: 403,
  })
  expect(fetchMock).toHaveBeenCalledTimes(4)
})

test.each(['invalid_csrf', 'admin_step_up_required'])('a delayed %s cannot retry under a different administrator', async (code) => {
  vi.resetModules()
  const { request, onStepUpRequired } = await import('../src/lib/api')
  const next = vi.fn(async () => true)
  onStepUpRequired(async () => true)
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'first' }))
    .mockImplementationOnce(async () => {
      onStepUpRequired(null)
      onStepUpRequired(next)
      return jsonResponse({ error: { code } }, 403)
    })
    .mockResolvedValue(jsonResponse({ updated: true }))
  await expect(request('/v1/admin/flags/example', { method: 'PATCH' })).rejects.toMatchObject({ code: 'session_changed' })
  expect(next).not.toHaveBeenCalled()
  expect(fetchMock).toHaveBeenCalledTimes(2)
})

test('a late security token cannot authorize a request after sign out', async () => {
  vi.resetModules()
  const { request, onStepUpRequired } = await import('../src/lib/api')
  const token = deferred<Response>()
  fetchMock.mockReturnValueOnce(token.promise)
  const pending = request('/v1/admin/flags/example', { method: 'PATCH' })
  onStepUpRequired(null)
  token.resolve(jsonResponse({ token: 'old' }))
  await expect(pending).rejects.toMatchObject({ code: 'session_changed' })
  expect(fetchMock).toHaveBeenCalledTimes(1)
})

test.each(['invalid_csrf', 'admin_step_up_required'])('retrying after %s checks the deadline before sending', async code => {
  vi.resetModules()
  vi.useFakeTimers()
  try {
    const { mutate, onStepUpRequired } = await import('../src/lib/api')
    for (const delay of [2000, 11000]) {
      fetchMock.mockReset()
      const wait = () => vi.setSystemTime(Date.now() + delay)
      onStepUpRequired(async () => { wait(); return true })
      fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'first' }))
        .mockResolvedValueOnce(jsonResponse({ error: { code } }, 403))
      if (code === 'invalid_csrf') {
        fetchMock.mockImplementationOnce(async () => { wait(); return jsonResponse({ token: 'fresh' }) })
      }
      fetchMock.mockResolvedValueOnce(jsonResponse({ result: 'scheduled' }))
      const path = '/v1/admin/system/mail-retry'
      const result = mutate(path, 'POST', { action: 'confirm' }, { deadline: Date.now() + 10000, active: () => true })
      if (delay < 10000) await expect(result).resolves.toEqual({ result: 'scheduled' })
      else await expect(result).rejects.toMatchObject({ code: 'request_expired' })
      expect(fetchMock.mock.calls.filter(([url]) => url.endsWith(path))).toHaveLength(delay < 10000 ? 2 : 1)
    }
  } finally {
    vi.useRealTimers()
  }
})

test('background cleanup stays in the original session and never prompts or retries', async () => {
  vi.resetModules()
  const { bindSessionCleanup, onStepUpRequired } = await import('../src/lib/api')
  const prompt = vi.fn(async () => true)
  onStepUpRequired(prompt)
  const release = bindSessionCleanup('/v1/admin/system/mail-retry')
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'fictional' }))
    .mockResolvedValueOnce(jsonResponse({ error: { code: 'admin_step_up_required' } }, 403))
  await release({ action: 'cancel' })
  expect(prompt).not.toHaveBeenCalled()
  expect(fetchMock).toHaveBeenCalledTimes(2)
  onStepUpRequired(null)
  await release({ action: 'cancel' })
  expect(fetchMock).toHaveBeenCalledTimes(2)
})

test.each(['invalid_csrf', 'admin_step_up_required'])('leaving during %s stops the next transmission', async code => {
  vi.resetModules()
  const { mutate, onStepUpRequired } = await import('../src/lib/api')
  let active = true
  onStepUpRequired(async () => { active = false; return true })
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'first' }))
    .mockResolvedValueOnce(jsonResponse({ error: { code } }, 403))
  if (code === 'invalid_csrf') {
    fetchMock.mockImplementationOnce(async () => { active = false; return jsonResponse({ token: 'fresh' }) })
  }
  const path = '/v1/admin/system/mail-retry'
  await expect(mutate(path, 'POST', { action: 'confirm' }, { active: () => active, deadline: Date.now() + 45000 }))
    .rejects.toMatchObject({ code: 'request_cancelled' })
  expect(fetchMock.mock.calls.filter(([url]) => url.endsWith(path))).toHaveLength(1)
})

test('a late server failure after confirmation is not an expired authorization challenge', async () => {
  vi.resetModules()
  const { mutate } = await import('../src/lib/api')
  const guard = { active: () => true, deadline: Date.now() + 45000 }
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'first' })).mockImplementationOnce(async () => {
    guard.deadline = 0
    return jsonResponse({ error: { code: 'unknown_result' } }, 503)
  })
  await expect(mutate('/v1/admin/system/mail-retry', 'POST', { action: 'confirm' }, guard))
    .rejects.toMatchObject({ status: 503, code: 'unknown_result' })
  expect(fetchMock).toHaveBeenCalledTimes(2)
})

test.each([false, true])('a late rejection discards only the rejected CSRF token with concurrent renewal %s', async renewed => {
  vi.resetModules()
  const { mutate, onStepUpRequired } = await import('../src/lib/api')
  const prompt = vi.fn(async () => true)
  onStepUpRequired(prompt)
  const pending = deferred<Response>()
  const started = deferred<void>()
  const tokens: string[] = []
  let active = true
  let requests = 0
  let refreshes = 0
  const refused = () => jsonResponse({ error: { code: 'invalid_csrf' } }, 403)
  fetchMock.mockImplementation(async (url: string, init: RequestInit) => {
    if (url.endsWith('/csrf')) return jsonResponse({ token: ++refreshes === 1 ? 'old' : 'fresh' })
    const token = new Headers(init.headers).get('X-Sesame-CSRF') ?? ''
    if (url.endsWith('/other')) return token === 'old' ? refused() : jsonResponse({})
    if (requests++ === 0) {
      started.resolve()
      return pending.promise
    }
    tokens.push(token)
    if (token === 'old') return refused()
    if (!prompt.mock.calls.length) return jsonResponse({ error: { code: 'admin_step_up_required' } }, 403)
    return jsonResponse({ count: 1 })
  })
  const path = '/v1/admin/system/mail-retry'
  const first = mutate(path, 'POST', { action: 'confirm' }, { active: () => active, deadline: Date.now() + 45000 })
  await started.promise
  if (renewed) await mutate('/other', 'POST')
  active = false
  pending.resolve(refused())
  await expect(first).rejects.toMatchObject({ code: 'request_cancelled' })
  expect(requests).toBe(1)
  expect(refreshes).toBe(renewed ? 2 : 1)
  await expect(mutate(path, 'POST', { action: 'preview' })).resolves.toEqual({ count: 1 })
  expect(prompt).toHaveBeenCalledTimes(1)
  expect(tokens).toEqual(['fresh', 'fresh'])
  expect(refreshes).toBe(2)
})
