import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Account, AccountBootstrap } from '../src/lib/auth'

const fetchMock = vi.fn()
vi.stubGlobal('fetch', fetchMock)

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })
}

function account(overrides: Partial<Account> = {}): Account {
  return { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, betaAccess: true, ...overrides }
}

function bootstrap(overrides: Partial<AccountBootstrap> = {}): AccountBootstrap {
  return {
    account: account(),
    access: { betaAccess: true, emailVerified: true, downloadsAllowed: true, licences: [] },
    licences: [],
    capabilities: { desktopLinking: true, passkeys: true, browserHelper: false, notifications: true },
    notificationCounts: { security: 0, support: 0, product: 0 },
    security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false },
    ...overrides,
  }
}

beforeEach(() => {
  vi.resetModules()
})

afterEach(() => {
  fetchMock.mockReset()
  delete (navigator as unknown as Record<string, unknown>).onLine
})

test('loads an authenticated account', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ user: account() }))
  const { loadAuthState } = await import('../src/lib/auth')
  await expect(loadAuthState()).resolves.toEqual({ state: 'authenticated', account: account() })
  expect(fetchMock).toHaveBeenCalledWith('https://api.test.invalid/v1/auth/me', expect.objectContaining({ credentials: 'include' }))
})

test('reports an expired anonymous session', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'session_expired', message: 'The session expired.' } }, 401))
  const { loadAuthState } = await import('../src/lib/auth')
  await expect(loadAuthState()).resolves.toEqual({ state: 'anonymous', expired: true })
})

test('reports an ordinary anonymous session', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'unauthenticated', message: 'Sign in.' } }, 401))
  const { loadAuthState } = await import('../src/lib/auth')
  await expect(loadAuthState()).resolves.toEqual({ state: 'anonymous', expired: false })
})

test('reports a service error with the response code', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'service_unavailable', message: 'Maintenance in progress.' } }, 503))
  const { loadAuthState } = await import('../src/lib/auth')
  const state = await loadAuthState()
  expect(state.state).toBe('error')
  if (state.state !== 'error') throw new Error('expected an error state')
  expect(state.error.message).toBe('Maintenance in progress.')
  expect(state.error.code).toBe('service_unavailable')
  expect(state.error.status).toBe(503)
})

test('keeps the previous account when the network is offline', async () => {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: false })
  fetchMock.mockRejectedValueOnce(new TypeError('fetch failed'))
  const previous = account()
  const { loadAuthState } = await import('../src/lib/auth')
  await expect(loadAuthState(previous)).resolves.toEqual({ state: 'offline', account: previous })
})

test('currentAccount returns null for an anonymous session', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'unauthenticated' } }, 401))
  const { currentAccount } = await import('../src/lib/auth')
  await expect(currentAccount()).resolves.toBeNull()
})

test('currentAccount rejects instead of returning null during an outage', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'service_unavailable', message: 'Down for maintenance.' } }, 503))
  const { currentAccount } = await import('../src/lib/auth')
  await expect(currentAccount()).rejects.toMatchObject({ code: 'service_unavailable', status: 503 })
})

test('signs in with the CSRF token and returns the account', async () => {
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ user: account() }))
  const { signIn } = await import('../src/lib/auth')
  await expect(signIn('tester@example.invalid', 'correct horse battery staple')).resolves.toEqual(account())
  const [url, init] = fetchMock.mock.calls[1]
  expect(url).toBe('https://api.test.invalid/v1/auth/login')
  expect(init.method).toBe('POST')
  expect(JSON.parse(init.body)).toEqual({ email: 'tester@example.invalid', password: 'correct horse battery staple' })
  expect(new Headers(init.headers).get('X-Sesame-CSRF')).toBe('csrf-test')
})

test('signIn surfaces the API error for rejected credentials', async () => {
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ error: { code: 'invalid_credentials', message: 'Email or password is incorrect.' } }, 401))
  const { signIn } = await import('../src/lib/auth')
  await expect(signIn('tester@example.invalid', 'wrong password')).rejects.toMatchObject({
    code: 'invalid_credentials',
    status: 401,
    message: 'Email or password is incorrect.',
  })
})

test('register posts the legal acceptance without expecting an account back', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: false })
    return new Response(null, { status: 202 })
  })
  const { register } = await import('../src/lib/auth')
  await expect(register('tester@example.invalid', 'correct horse battery staple', undefined, {
    termsAccepted: true,
    termsVersion: '2026-12-06',
    privacyAcknowledged: true,
    privacyVersion: '2026-12-06',
  })).resolves.toBeUndefined()
  const [url, init] = fetchMock.mock.calls[2]
  expect(url).toBe('https://api.test.invalid/v1/auth/register')
  expect(init.method).toBe('POST')
  expect(JSON.parse(init.body)).toEqual({
    email: 'tester@example.invalid',
    password: 'correct horse battery staple',
    termsAccepted: true,
    termsVersion: '2026-12-06',
    privacyAcknowledged: true,
    privacyVersion: '2026-12-06',
  })
  expect(new Headers(init.headers).get('X-Sesame-CSRF')).toBe('csrf-test')
})

test('signOut tolerates an already ended session', async () => {
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ error: { code: 'unauthenticated' } }, 401))
  const { signOut } = await import('../src/lib/auth')
  await expect(signOut()).resolves.toBeUndefined()
})

test('signOut removes a half written support request so the next person on this browser does not see it', async () => {
  sessionStorage.setItem('sesame-support-draft-v1', JSON.stringify({ category: 'bug', subject: 'Fictional subject', message: 'Fictional message' }))
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ ok: true }))
  const { signOut } = await import('../src/lib/auth')
  await signOut()
  expect(sessionStorage.getItem('sesame-support-draft-v1')).toBeNull()
})

test('signOut removes the support draft even when the server fails', async () => {
  sessionStorage.setItem('sesame-support-draft-v1', JSON.stringify({ category: 'bug', subject: 'Fictional subject', message: 'Fictional message' }))
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ error: { code: 'service_unavailable', message: 'Down for maintenance.' } }, 503))
  const { signOut } = await import('../src/lib/auth')
  await expect(signOut()).rejects.toMatchObject({ status: 503 })
  expect(sessionStorage.getItem('sesame-support-draft-v1')).toBeNull()
})

test('signOut rejects when the server fails', async () => {
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : jsonResponse({ error: { code: 'service_unavailable', message: 'Down for maintenance.' } }, 503))
  const { signOut } = await import('../src/lib/auth')
  await expect(signOut()).rejects.toMatchObject({ code: 'service_unavailable', status: 503 })
})

test('reuses the cached bootstrap while its ETag is current', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse(bootstrap(), 200, { ETag: '"revision-1"' }))
  fetchMock.mockResolvedValueOnce(new Response(null, { status: 304 }))
  const { getAccountBootstrap } = await import('../src/lib/auth')
  await expect(getAccountBootstrap()).resolves.toEqual(bootstrap())
  await expect(getAccountBootstrap()).resolves.toEqual(bootstrap())
  expect(fetchMock).toHaveBeenCalledTimes(2)
  const init = fetchMock.mock.calls[1][1]
  expect(new Headers(init.headers).get('If-None-Match')).toBe('"revision-1"')
})

test('saves notification preferences with a PATCH', async () => {
  fetchMock.mockImplementation(async (url: string) => url.endsWith('/v1/auth/csrf')
    ? jsonResponse({ token: 'csrf-test' })
    : new Response(null, { status: 204 }))
  const { updateNotificationPreferences } = await import('../src/lib/auth')
  const preferences = { betaReleases: true, supportReplies: false, productAnnouncements: true }
  await expect(updateNotificationPreferences(preferences)).resolves.toBeUndefined()
  const [url, init] = fetchMock.mock.calls[1]
  expect(url).toBe('https://api.test.invalid/v1/account/notifications')
  expect(init.method).toBe('PATCH')
  expect(JSON.parse(init.body)).toEqual(preferences)
})

test('reads whether email verification leaves credential setup to do', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'csrf-test' }))
  fetchMock.mockResolvedValueOnce(jsonResponse({ user: account(), credentialSetupRequired: true }))
  fetchMock.mockResolvedValueOnce(jsonResponse({ user: account() }))
  const { confirmEmailVerification } = await import('../src/lib/auth')
  await expect(confirmEmailVerification('t'.repeat(40))).resolves.toEqual({ account: account(), credentialSetupRequired: true })
  await expect(confirmEmailVerification('t'.repeat(40))).resolves.toEqual({ account: account(), credentialSetupRequired: false })
})

test('sets the first password and reports a refusal', async () => {
  fetchMock.mockResolvedValueOnce(jsonResponse({ token: 'csrf-test' }))
  fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }))
  fetchMock.mockResolvedValueOnce(jsonResponse({ error: { code: 'password_already_set', message: 'This account already has a password.' } }, 409))
  const { setupPassword } = await import('../src/lib/auth')
  await expect(setupPassword('fictional-first-password')).resolves.toBeUndefined()
  expect(fetchMock).toHaveBeenLastCalledWith('https://api.test.invalid/v1/account/password/setup', expect.objectContaining({ method: 'POST', body: JSON.stringify({ newPassword: 'fictional-first-password' }) }))
  await expect(setupPassword('fictional-second-password')).rejects.toMatchObject({ code: 'password_already_set', status: 409 })
})

async function zeroBits(text: string): Promise<number> {
  const bytes = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text)))
  let count = 0
  for (const value of bytes) {
    if (value === 0) { count += 8; continue }
    return count + Math.clz32(value) - 24
  }
  return count
}

test('register solves a fresh proof of work for every attempt', async () => {
  let issued = 0
  fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) {
      expect(JSON.parse(String(init?.body))).toEqual({ purpose: 'register' })
      issued++
      return jsonResponse({ required: true, challenge: `v1.register.fixture-${issued}`, bits: 6 })
    }
    return issued === 1
      ? jsonResponse({ error: { code: 'work_required', message: 'Refresh the page and try again.' } }, 400)
      : new Response(null, { status: 202 })
  })
  const { register } = await import('../src/lib/auth')
  const legal = { termsAccepted: true, termsVersion: '2026-08-18', privacyAcknowledged: true, privacyVersion: '2026-08-18' }
  await expect(register('tester@example.invalid', 'correct horse battery staple', undefined, legal)).rejects.toMatchObject({ code: 'work_required' })
  await expect(register('tester@example.invalid', 'correct horse battery staple', undefined, legal)).resolves.toBeUndefined()
  const bodies = fetchMock.mock.calls
    .filter(([url]) => String(url).endsWith('/v1/auth/register'))
    .map(([, init]) => JSON.parse(String(init.body)).work as { challenge: string; counter: string })
  expect(bodies.map((work) => work.challenge)).toEqual(['v1.register.fixture-1', 'v1.register.fixture-2'])
  for (const work of bodies) {
    expect(work.counter).toMatch(/^(0|[1-9][0-9]*)$/)
    expect(await zeroBits(`${work.challenge}.${work.counter}`)).toBeGreaterThanOrEqual(6)
  }
})

test('register stops before posting when the check cannot start', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: true, challenge: 'v1.register.fixture', bits: 99 })
    return new Response(null, { status: 202 })
  })
  const { register } = await import('../src/lib/auth')
  await expect(register('tester@example.invalid', 'correct horse battery staple', undefined, {
    termsAccepted: true, termsVersion: '2026-08-18', privacyAcknowledged: true, privacyVersion: '2026-08-18',
  })).rejects.toThrow()
  expect(fetchMock.mock.calls.some(([url]) => String(url).endsWith('/v1/auth/register'))).toBe(false)
})
