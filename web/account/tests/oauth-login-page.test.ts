import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { Account } from '../src/lib/auth'

const oidc = vi.hoisted(() => ({
  approveOIDCRequest: vi.fn(),
  getOIDCRequest: vi.fn(),
}))

vi.mock('../src/lib/oidc', async (importOriginal) => ({ ...(await importOriginal<typeof import('../src/lib/oidc')>()), ...oidc }))
const confirming = vi.hoisted(() => ({
  bootstrap: vi.fn(),
  reauthenticate: vi.fn(),
  signOut: vi.fn(),
  confirmWithPasskey: vi.fn(),
  listPasskeys: vi.fn(async () => [] as unknown[]),
}))

vi.mock('../src/lib/auth', () => ({ requestEmailVerification: vi.fn(), signOut: confirming.signOut, getAccountBootstrap: confirming.bootstrap, reauthenticate: confirming.reauthenticate }))
vi.mock('../src/lib/passkey', () => ({ passkeysSupported: () => true, listPasskeys: confirming.listPasskeys, confirmWithPasskey: confirming.confirmWithPasskey }))

import OAuthLoginPage from '../src/pages/OAuthLoginPage.svelte'
import { ApiError } from '../src/lib/api'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  oidc.getOIDCRequest.mockReset()
  oidc.approveOIDCRequest.mockReset()
  for (const mock of Object.values(confirming)) mock.mockReset()
  confirming.listPasskeys.mockResolvedValue([])
})

const request = { requestId: 'req-1', clientId: 'other-app', skipConfirm: false, signInAgain: false, redirectUri: 'https://mail.example.invalid/callback', scopes: ['openid', 'email', 'profile'], expiresAt: '2099-01-01T00:00:00Z' }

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

const mailAsks = { ...request, clientId: 'sesame-mail', signInAgain: true }
const mailConfirmed = { ...mailAsks, signInAgain: false, skipConfirm: true }

test('Mail opens only after the person types their password', async () => {
  const replace = watchLocation()
  oidc.getOIDCRequest.mockResolvedValueOnce(mailAsks).mockResolvedValueOnce(mailConfirmed)
  oidc.approveOIDCRequest.mockResolvedValue(callback)
  confirming.bootstrap.mockResolvedValue({ security: { passwordSet: true, twoStep: 'off' } })
  render(OAuthLoginPage, signedIn)
  const password = await screen.findByLabelText('Account password')
  expect(screen.getByRole('heading', { name: "Confirm it's you" })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Back to Sesame Mail' }).getAttribute('href')).toBe('https://mail.example.invalid/')
  expect(screen.queryByRole('button', { name: 'Use a passkey' })).toBeNull()
  expect(oidc.approveOIDCRequest).not.toHaveBeenCalled()

  confirming.reauthenticate.mockRejectedValueOnce(new ApiError('Your account password is incorrect.', { code: 'invalid_credentials', status: 401 }))
  await fireEvent.input(password, { target: { value: 'fictional wrong password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Your account password is incorrect.')
  expect(oidc.approveOIDCRequest).not.toHaveBeenCalled()
  expect((screen.getByLabelText('Account password') as HTMLInputElement).value).toBe('')

  confirming.reauthenticate.mockResolvedValueOnce(undefined)
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional river stone lamp' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await waitFor(() => expect(replace).toHaveBeenCalledWith(callback))
  expect(confirming.reauthenticate).toHaveBeenLastCalledWith('fictional river stone lamp')
})

test('two-step sign-in also asks for the code', async () => {
  watchLocation()
  oidc.getOIDCRequest.mockResolvedValueOnce(mailAsks).mockResolvedValueOnce(mailConfirmed)
  oidc.approveOIDCRequest.mockResolvedValue(callback)
  confirming.bootstrap.mockResolvedValue({ security: { passwordSet: true, twoStep: 'code' } })
  render(OAuthLoginPage, signedIn)
  await fireEvent.input(await screen.findByLabelText('Account password'), { target: { value: 'fictional river stone lamp' } })
  await fireEvent.input(screen.getByLabelText('Code from your authenticator app'), { target: { value: '123 456' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await waitFor(() => expect(confirming.reauthenticate).toHaveBeenCalledWith('fictional river stone lamp', '123 456'))
})

test('the code field appears when the page did not know about two-step sign-in', async () => {
  watchLocation()
  oidc.getOIDCRequest.mockResolvedValue(mailAsks)
  confirming.bootstrap.mockRejectedValue(new Error('offline'))
  confirming.reauthenticate.mockRejectedValue(new ApiError('Enter the code.', { code: 'second_step_required', status: 403 }))
  render(OAuthLoginPage, signedIn)
  await fireEvent.input(await screen.findByLabelText('Account password'), { target: { value: 'fictional river stone lamp' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  const code = await screen.findByLabelText('Code from your authenticator app')
  await waitFor(() => expect(document.activeElement).toBe(code))
  expect((screen.getByLabelText('Account password') as HTMLInputElement).value).toBe('fictional river stone lamp')
})

test('an account without a password confirms with its passkey', async () => {
  const replace = watchLocation()
  oidc.getOIDCRequest.mockResolvedValueOnce(mailAsks).mockResolvedValueOnce(mailConfirmed)
  oidc.approveOIDCRequest.mockResolvedValue(callback)
  confirming.bootstrap.mockResolvedValue({ security: { passwordSet: false, twoStep: 'passkey' } })
  confirming.listPasskeys.mockResolvedValue([{ id: 'one' }])
  render(OAuthLoginPage, signedIn)
  await fireEvent.click(await screen.findByRole('button', { name: 'Continue with a passkey' }))
  await waitFor(() => expect(replace).toHaveBeenCalledWith(callback))
  expect(confirming.confirmWithPasskey).toHaveBeenCalledTimes(1)
  expect(screen.queryByLabelText('Account password')).toBeNull()
})

test('another app still shows what it asks for after the person confirms', async () => {
  watchLocation()
  oidc.getOIDCRequest.mockResolvedValueOnce({ ...request, signInAgain: true }).mockResolvedValueOnce(request)
  confirming.bootstrap.mockResolvedValue({ security: { passwordSet: true, twoStep: 'off' } })
  confirming.listPasskeys.mockResolvedValue([{ id: 'one' }])
  render(OAuthLoginPage, signedIn)
  await fireEvent.click(await screen.findByRole('button', { name: 'Use a passkey' }))
  expect(await screen.findByText('Read your Sesame username')).toBeTruthy()
  expect(oidc.approveOIDCRequest).not.toHaveBeenCalled()
})

test('someone signed in to the wrong account can switch and keeps the Mail request', async () => {
  watchLocation()
  oidc.getOIDCRequest.mockResolvedValue(mailAsks)
  confirming.bootstrap.mockResolvedValue({ security: { passwordSet: true, twoStep: 'off' } })
  confirming.signOut.mockRejectedValueOnce(new Error('Sign out is temporarily unavailable.')).mockResolvedValueOnce(undefined)
  render(OAuthLoginPage, signedIn)
  const change = await screen.findByRole('button', { name: 'Use a different account' })
  await fireEvent.click(change)
  expect((await screen.findByRole('alert')).textContent).toContain('Sign out is temporarily unavailable.')
  expect(window.location.assign).not.toHaveBeenCalled()
  await fireEvent.click(change)
  await waitFor(() => expect(window.location.assign).toHaveBeenCalledWith(`/login?next=${encodeURIComponent('/oauth/login?id=req-1')}`))
})
