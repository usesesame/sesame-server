import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { Account } from '../src/lib/auth'

const oidc = vi.hoisted(() => ({
  approveOIDCRequest: vi.fn(),
  getOIDCRequest: vi.fn(),
}))

vi.mock('../src/lib/oidc', async (importOriginal) => ({ ...(await importOriginal<typeof import('../src/lib/oidc')>()), ...oidc }))
vi.mock('../src/lib/auth', () => ({ requestEmailVerification: vi.fn(), signOut: vi.fn() }))

import OAuthLoginPage from '../src/pages/OAuthLoginPage.svelte'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  oidc.getOIDCRequest.mockReset()
  oidc.approveOIDCRequest.mockReset()
})

const request = { requestId: 'req-1', clientId: 'other-app', skipConfirm: false, redirectUri: 'https://mail.example.invalid/callback', scopes: ['openid', 'email', 'profile'], expiresAt: '2099-01-01T00:00:00Z' }

test('a username account with no email can approve a Sesame app sign-in', async () => {
  oidc.getOIDCRequest.mockResolvedValue(request)
  const named: Account = { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: false }
  render(OAuthLoginPage, { account: named, authState: { state: 'authenticated', account: named }, requestId: 'req-1' })
  expect(await screen.findByRole('button', { name: /Continue|Allow|Approve/ })).toBeTruthy()
  expect(oidc.getOIDCRequest).toHaveBeenCalledWith('req-1')
  expect(screen.getByText('Read your Sesame username')).toBeTruthy()
  expect(screen.queryByText('Verify your email first')).toBeNull()
  expect(oidc.approveOIDCRequest).not.toHaveBeenCalled()
})

const ada: Account = { id: 'account-ada', username: 'ada', emailVerified: false, ready: true, betaAccess: false }
const signedIn = { account: ada, authState: { state: 'authenticated' as const, account: ada }, requestId: 'req-1' }
const callback = 'https://account.example.invalid/oauth/authorize/callback?id=req-1'

function watchLocation() {
  const replace = vi.fn()
  vi.stubGlobal('location', { replace, assign: vi.fn(), search: '?id=req-1', pathname: '/oauth/login', hash: '', origin: 'http://localhost', href: 'http://localhost/oauth/login?id=req-1' })
  return replace
}

test('our own app opens without asking a signed-in person again', async () => {
  const replace = watchLocation()
  oidc.getOIDCRequest.mockResolvedValue({ ...request, clientId: 'sesame-mail', skipConfirm: true })
  oidc.approveOIDCRequest.mockResolvedValue(callback)
  render(OAuthLoginPage, signedIn)
  await waitFor(() => expect(replace).toHaveBeenCalledWith(callback))
  expect(oidc.approveOIDCRequest).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('heading', { name: 'Opening Sesame Mail' })).toBeTruthy()
  expect(screen.queryByRole('button')).toBeNull()
})

test('our own app still waits for a press when its request asks for one', async () => {
  watchLocation()
  oidc.getOIDCRequest.mockResolvedValue({ ...request, clientId: 'sesame-mail', skipConfirm: false })
  render(OAuthLoginPage, signedIn)
  expect(await screen.findByRole('button', { name: 'Continue to Sesame Mail' })).toBeTruthy()
  expect(oidc.approveOIDCRequest).not.toHaveBeenCalled()
})

test('a failed opening shows the reason and waits for the person', async () => {
  const replace = watchLocation()
  oidc.getOIDCRequest.mockResolvedValue({ ...request, clientId: 'sesame-mail', skipConfirm: true })
  oidc.approveOIDCRequest.mockRejectedValueOnce(new Error('This sign-in request is invalid or expired.')).mockResolvedValueOnce(callback)
  render(OAuthLoginPage, signedIn)
  expect((await screen.findByRole('alert')).textContent).toContain('invalid or expired')
  expect(oidc.approveOIDCRequest).toHaveBeenCalledTimes(1)
  expect(replace).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'Continue to Sesame Mail' }))
  await waitFor(() => expect(replace).toHaveBeenCalledWith(callback))
})

test('a signed-out person goes straight to the sign-in form', async () => {
  const replace = watchLocation()
  render(OAuthLoginPage, { account: null, authState: { state: 'anonymous' }, requestId: 'req-1' })
  await waitFor(() => expect(replace).toHaveBeenCalledWith('/login?next=%2Foauth%2Flogin%3Fid%3Dreq-1'))
  expect(replace).toHaveBeenCalledTimes(1)
  expect(oidc.getOIDCRequest).not.toHaveBeenCalled()
})

test('a session that could not be checked does not leave the page', async () => {
  const replace = watchLocation()
  render(OAuthLoginPage, { account: null, authState: { state: 'offline' }, requestId: 'req-1' })
  expect(await screen.findByRole('link', { name: 'Sign in' })).toBeTruthy()
  expect(replace).not.toHaveBeenCalled()
})

test('an older account that is not ready is asked to verify and the request is not loaded', async () => {
  const unverified: Account = { id: 'account-old', email: 'old@example.invalid', emailVerified: false, ready: false, betaAccess: false }
  render(OAuthLoginPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, requestId: 'req-1' })
  expect(await screen.findByText('Verify your email first')).toBeTruthy()
  expect(screen.getByText('Signed in as old@example.invalid.')).toBeTruthy()
  expect(oidc.getOIDCRequest).not.toHaveBeenCalled()
})
