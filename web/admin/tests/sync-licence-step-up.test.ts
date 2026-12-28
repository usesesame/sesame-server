import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount } from '../src/lib/types'
import App from '../src/App.svelte'

const fetchMock = vi.fn()
vi.stubGlobal('fetch', fetchMock)

const admin: AdminAccount = { id: 'admin-billing', email: 'billing@example.invalid', role: 'billing', mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', permissions: ['users:read', 'plans:write', 'licences:write'] }
const account = { id: 'user-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: false, createdAt: '2026-08-01T00:00:00Z', sessionCount: 0, deviceCount: 0, sessions: [], devices: [], licences: [] }

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

afterEach(() => {
  cleanup()
  fetchMock.mockReset()
})

test('Grant Sync goes through the step-up dialog and retries the grant once after it', async () => {
  const grants: string[] = []
  let stepUps = 0
  fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input))
    const method = (init?.method || 'GET').toUpperCase()
    if (url.pathname === '/v1/admin/auth/me') return json({ admin, deploymentProfile: 'project' })
    if (url.pathname === '/v1/admin/overview') return json({ overview: {} })
    if (url.pathname === '/v1/admin/auth/csrf') return json({ token: 'csrf-test' })
    if (url.pathname === '/v1/admin/users' && method === 'GET') return json({ users: [account], total: 1 })
    if (url.pathname === '/v1/admin/users/user-test' && method === 'GET') return json({ user: account })
    if (url.pathname === '/v1/admin/auth/step-up' && method === 'POST') { stepUps += 1; return json({ stepUpExpiresAt: '2026-11-21T12:05:00Z', windowSeconds: 300 }) }
    if (url.pathname === '/v1/admin/users/user-test/sync-licence' && method === 'POST') {
      grants.push(String(init?.body ?? ''))
      if (stepUps === 0) return json({ error: { code: 'admin_step_up_required', message: 'Re-enter your admin password and MFA code to continue.' } }, 403)
      return new Response(null, { status: 204 })
    }
    return json({ error: { code: 'not_found', message: 'not found' } }, 404)
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.input(await screen.findByLabelText('Find a user'), { target: { value: 'tester@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Grant Sync' }))
  expect(grants).toHaveLength(0)
  await fireEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Grant Sync' }))
  const dialog = await screen.findByRole('dialog', { name: 'Confirm it is you' })
  expect(grants).toHaveLength(1)
  await fireEvent.input(within(dialog).getByLabelText('Admin password'), { target: { value: 'fictional-admin-password-123' } })
  await fireEvent.input(within(dialog).getByLabelText('Six-digit code'), { target: { value: '123456' } })
  await fireEvent.click(within(dialog).getByRole('button', { name: 'Confirm' }))
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  expect(stepUps).toBe(1)
  expect(grants).toEqual(['{}', '{}'])
})
