import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, Permission, Role, SyncLicence, User } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

const guarded = expect.objectContaining({ active: expect.any(Function), signal: expect.any(AbortSignal) })

const billingPermissions: Permission[] = ['users:read', 'plans:write', 'licences:write']

function admin(role: Role, permissions: Permission[]): AdminAccount {
  return { id: `admin-${role}`, email: `${role}@example.invalid`, role, mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', permissions }
}

const manual: SyncLicence = { id: 'licence-manual', product: 'sync', source: 'manual', status: 'active', issuedAt: '2026-11-01T00:00:00Z', expiresAt: '2026-12-31T23:59:59Z' }
const paid: SyncLicence = { id: 'licence-billing', product: 'sync', source: 'billing', status: 'active', issuedAt: '2026-11-02T00:00:00Z', expiresAt: '2026-12-03T00:00:00Z' }
const ended: SyncLicence = { id: 'licence-old', product: 'sync', source: 'manual', status: 'revoked', issuedAt: '2026-10-01T00:00:00Z' }

function user(licences: SyncLicence[]): User {
  return { id: 'user-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: false, createdAt: '2026-08-01T00:00:00Z', sessionCount: 0, deviceCount: 0, sessions: [], devices: [], licences }
}

function mockApp(me: AdminAccount, detail: () => User) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: me, deploymentProfile: 'project' }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path.startsWith('/v1/admin/users?')) return { users: [detail()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: detail() }
    return {}
  })
}

async function openUser() {
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.input(await screen.findByLabelText('Find a user'), { target: { value: 'tester@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  await screen.findByRole('heading', { level: 3, name: 'Sync licences' })
  return document.querySelector('aside.detail') as HTMLElement
}

function rowFor(detail: HTMLElement, text: string) {
  return within(detail).getAllByText(text)[0].closest('.compact-row') as HTMLElement
}

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
})

test('lists each Sync licence with its source, state and end date', async () => {
  mockApp(admin('readonly', ['users:read', 'audit:all']), () => user([manual, paid, ended, { ...paid, id: 'licence-grace', status: 'grace_period', graceEndsAt: '2026-11-24T18:00:00Z' }]))
  const detail = await openUser()
  const rows = within(detail).getAllByText(/^(Manual|Billing)$/).map((label) => label.closest('.compact-row')?.textContent ?? '')
  expect(rows).toHaveLength(4)
  expect(rows[0]).toContain('Active')
  expect(rows[0]).toContain('End date')
  expect(rows[1]).toContain('Billing')
  expect(rows[1]).toContain("This licence follows the person's Stripe subscription.")
  expect(rows[2]).toContain('Revoked')
  expect(rows[2]).toContain('No end date')
  expect(rows[3]).toContain('Payment due, Sync works until')
})

test('an account with no licence says so', async () => {
  mockApp(admin('readonly', ['users:read']), () => user([]))
  const detail = await openUser()
  expect(within(detail).getByText('No Sync licences.')).toBeTruthy()
})

test('the licence actions are hidden without licences:write', async () => {
  for (const me of [admin('support', ['users:read', 'users:manage', 'support:manage']), admin('readonly', ['users:read', 'audit:all'])]) {
    mockApp(me, () => user([manual, paid]))
    const detail = await openUser()
    expect(within(detail).queryByRole('button', { name: 'Grant Sync' })).toBeNull()
    expect(within(detail).queryByRole('button', { name: 'End Sync' })).toBeNull()
    cleanup()
    api.request.mockReset()
  }
  mockApp(admin('support', ['users:read', 'users:manage']), () => user([]))
  const detail = await openUser()
  await vi.waitFor(() => expect(within(detail).queryByRole('button', { name: 'Grant Sync' })).toBeNull())
})

test('a billing licence has no end action and only a manual live licence can be ended', async () => {
  mockApp(admin('billing', billingPermissions), () => user([paid, ended]))
  const detail = await openUser()
  expect(within(rowFor(detail, 'Billing')).queryByRole('button')).toBeNull()
  expect(within(detail).queryByRole('button', { name: 'End Sync' })).toBeNull()
  expect(within(detail).getByRole('button', { name: 'Grant Sync' })).toBeTruthy()
})

test('Grant Sync asks first, sends nothing until confirmed, and sends the optional end date', async () => {
  let licences: SyncLicence[] = []
  mockApp(admin('billing', billingPermissions), () => user(licences))
  api.mutate.mockImplementation(async (path: string, method: string) => {
    if (path === '/v1/admin/users/user-test/sync-licence' && method === 'POST') licences = [manual]
    return undefined
  })
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Grant Sync' }))
  expect(api.mutate).not.toHaveBeenCalled()
  const confirm = within(detail).getByRole('group', { name: 'Confirm the change' })
  expect(confirm.textContent).toContain('Grant Sesame Sync to tester@example.invalid by hand?')
  await fireEvent.input(within(confirm).getByLabelText('End date, optional'), { target: { value: '2026-12-31' } })
  await fireEvent.click(within(confirm).getByRole('button', { name: 'Grant Sync' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/sync-licence', 'POST', { expiresAt: new Date('2026-12-31T23:59:59').toISOString() }, guarded)
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  expect(await within(detail).findByRole('button', { name: 'End Sync' })).toBeTruthy()
  await vi.waitFor(() => expect(within(detail).queryByRole('button', { name: 'Grant Sync' })).toBeNull())
})

test('Grant Sync with no date sends an empty body for a licence with no end', async () => {
  mockApp(admin('super', ['users:read', 'licences:write']), () => user([]))
  api.mutate.mockResolvedValue(undefined)
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Grant Sync' }))
  await fireEvent.click(within(within(detail).getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Grant Sync' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/sync-licence', 'POST', {}, guarded)
})

test('End Sync asks first and then ends the manual licence', async () => {
  let licences: SyncLicence[] = [manual, paid]
  mockApp(admin('billing', billingPermissions), () => user(licences))
  api.mutate.mockImplementation(async () => { licences = [{ ...manual, status: 'revoked' }, paid]; return undefined })
  const detail = await openUser()
  await fireEvent.click(within(rowFor(detail, 'Manual')).getByRole('button', { name: 'End Sync' }))
  expect(api.mutate).not.toHaveBeenCalled()
  const confirm = within(detail).getByRole('group', { name: 'Confirm the change' })
  expect(confirm.textContent).toContain('End the Sync licences granted by hand or kept after a refund for tester@example.invalid?')
  await fireEvent.click(within(confirm).getByRole('button', { name: 'End Sync' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/sync-licence', 'DELETE', undefined, guarded)
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  expect(await within(detail).findByRole('button', { name: 'Grant Sync' })).toBeTruthy()
})

test('a refused grant shows the server message and keeps the confirmation open', async () => {
  mockApp(admin('billing', billingPermissions), () => user([]))
  api.mutate.mockRejectedValue(new Error('A licence must end in the future, or leave the end date out.'))
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Grant Sync' }))
  await fireEvent.click(within(within(detail).getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Grant Sync' }))
  expect((await screen.findByRole('alert')).textContent).toBe('A licence must end in the future, or leave the end date out.')
  expect(within(detail).getByRole('group', { name: 'Confirm the change' })).toBeTruthy()
})
