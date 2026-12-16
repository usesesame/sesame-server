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
