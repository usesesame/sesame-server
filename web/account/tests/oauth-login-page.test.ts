import { cleanup, render, screen } from '@testing-library/svelte'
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
  oidc.getOIDCRequest.mockReset()
  oidc.approveOIDCRequest.mockReset()
})

const request = { requestId: 'req-1', clientId: 'sesame-mail', redirectUri: 'https://mail.example.invalid/callback', scopes: ['openid', 'email', 'profile'], expiresAt: '2099-01-01T00:00:00Z' }

test('a username account with no email can approve a Sesame app sign-in', async () => {
  oidc.getOIDCRequest.mockResolvedValue(request)
  const named: Account = { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: false }
  render(OAuthLoginPage, { account: named, authState: { state: 'authenticated', account: named }, requestId: 'req-1' })
  expect(await screen.findByRole('button', { name: /Continue|Allow|Approve/ })).toBeTruthy()
  expect(oidc.getOIDCRequest).toHaveBeenCalledWith('req-1')
  expect(screen.getByText('Read your Sesame username')).toBeTruthy()
  expect(screen.queryByText('Verify your email first')).toBeNull()
})

test('an older account that is not ready is asked to verify and the request is not loaded', async () => {
  const unverified: Account = { id: 'account-old', email: 'old@example.invalid', emailVerified: false, ready: false, betaAccess: false }
  render(OAuthLoginPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, requestId: 'req-1' })
  expect(await screen.findByText('Verify your email first')).toBeTruthy()
  expect(screen.getByText('Signed in as old@example.invalid.')).toBeTruthy()
  expect(oidc.getOIDCRequest).not.toHaveBeenCalled()
})
