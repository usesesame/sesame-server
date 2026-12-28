import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, User } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'
import { APIError } from '../src/lib/api'

function admin(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'ops',
    email: 'ops@example.invalid',
    role: 'support',
    mfaVerified: true,
    suspended: false,
    createdAt: '2026-01-01T00:00:00Z',
    permissions: ['users:read', 'users:manage'],
    ...overrides,
  }
}

function user(overrides: Partial<User> = {}): User {
  return {
    id: 'user-test',
    email: 'tester@example.invalid',
    emailVerified: true,
    ready: true,
    betaAccess: false,
    createdAt: '2026-08-01T00:00:00Z',
    sessionCount: 1,
    deviceCount: 1,
    ...overrides,
  }
}

function mockApp(routes: (path: string) => unknown, overrides: Partial<AdminAccount> = {}) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin(overrides) }
    if (path === '/v1/admin/overview') return { overview: {} }
    return routes(path)
  })
}

async function findUser(term = 'tester@example.invalid') {
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.input(await screen.findByLabelText('Find a user'), { target: { value: term } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
}

const lookupPath = '/v1/admin/users?query=tester%40example.invalid'

function lookups() {
  return api.request.mock.calls.filter(([path]) => String(path).startsWith('/v1/admin/users?'))
}

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
  vi.unstubAllGlobals()
})

test('the Users page lists nobody and a full email finds and opens that one account', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user({ betaAccess: true })], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ betaAccess: true }) }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  const lookup = await screen.findByLabelText('Find a user') as HTMLInputElement
  expect(lookups()).toHaveLength(0)
  expect(screen.queryByRole('table')).toBeNull()
  expect((screen.getByRole('button', { name: 'Find' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(lookup, { target: { value: '   ' } })
  expect((screen.getByRole('button', { name: 'Find' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(lookup, { target: { value: '  tester@example.invalid ' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  expect(await screen.findByRole('heading', { level: 2, name: 'tester@example.invalid' })).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/users/user-test')
  expect(lookups()).toEqual([[lookupPath]])
  const row = screen.getByRole('table').querySelector('tbody tr') as HTMLElement
  expect(within(row).getByText('Verified')).toBeTruthy()
  expect(within(row).getByText('Eligible')).toBeTruthy()
})

test('a lookup with no match says so and sends nothing while typing', async () => {
  mockApp((path) => path.startsWith('/v1/admin/users?') ? { users: [], total: 0 } : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.input(await screen.findByLabelText('Find a user'), { target: { value: 'tester' } })
  expect(lookups()).toHaveLength(0)
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  expect(await screen.findByText('No account has that username, email address or id.')).toBeTruthy()
  expect(lookups()).toEqual([['/v1/admin/users?query=tester']])
})

test('opens a user with sessions, devices, and a pending beta warning', async () => {
  const detail = user({
    emailVerified: false,
    ready: false,
    betaAccess: true,
    sessions: [{ id: 'session-test', label: 'Firefox on Windows', createdAt: '2026-08-30T09:00:00Z', lastSeenAt: '2026-08-31T09:00:00Z', expiresAt: '2026-09-30T09:00:00Z' }],
    devices: [{ id: 'device-test', name: 'Office PC', connectedAt: '2026-08-01T00:00:00Z', expiresAt: '2026-09-01T00:00:00Z' }],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: detail }
    return {}
  })
  render(App)
  await findUser()
  expect(await screen.findByText('Firefox on Windows')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/users/user-test')
  expect(screen.getByText('Office PC')).toBeTruthy()
  expect(screen.getByText(/Beta is granted but inactive until this email address is verified/)).toBeTruthy()
})

test('grants and revokes beta access', async () => {
  let beta = false
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user({ betaAccess: beta })], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ betaAccess: beta }) }
    return {}
  })
  api.mutate.mockImplementation(async (path: string, method: string) => {
    if (path.endsWith('/beta')) beta = method === 'POST'
    return {}
  })
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Grant beta' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/beta', 'POST', undefined)
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  expect(lookups()).toEqual([[lookupPath], [lookupPath]])
  expect(await screen.findByRole('button', { name: 'Revoke beta' })).toBeTruthy()
  await fireEvent.click(await screen.findByRole('button', { name: 'Revoke beta' }))
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/users/user-test/beta', 'DELETE', undefined)
})

test('suspends with a reason from the list after the inline confirmation and unsuspends', async () => {
  let suspended = false
  const promptMock = vi.fn(() => 'unused')
  vi.stubGlobal('prompt', promptMock)
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user({ suspendedAt: suspended ? '2026-08-31T12:00:00Z' : undefined })], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ suspendedAt: suspended ? '2026-08-31T12:00:00Z' : undefined }) }
    return {}
  })
  api.mutate.mockImplementation(async (path: string, method: string) => {
    if (path.endsWith('/suspend')) suspended = method === 'POST'
    return {}
  })
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Suspend' }))
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText(/Suspend tester@example\.invalid\? Every website session ends now, and the account stays suspended until someone unsuspends it\. A statement of reasons email with redress options will be sent to the account email\./)).toBeTruthy()
  const reason = screen.getByLabelText('Reason') as HTMLSelectElement
  expect(reason.tagName).toBe('SELECT')
  expect(Array.from(reason.options).filter((option) => !option.disabled).map((option) => option.value)).toEqual(['abuse', 'account_takeover', 'payment_fraud', 'person_asked'])
  const confirm = screen.getByRole('button', { name: 'Suspend account' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  await fireEvent.change(reason, { target: { value: 'payment_fraud' } })
  expect(confirm.disabled).toBe(false)
  await fireEvent.click(confirm)
  expect(promptMock).not.toHaveBeenCalled()
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/suspend', 'POST', { reason: 'payment_fraud' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Unsuspend' }))
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/users/user-test/suspend', 'DELETE', undefined)
})

test('deletes an account only after the inline confirmation', async () => {
  const confirmMock = vi.fn(() => true)
  vi.stubGlobal('confirm', confirmMock)
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText('Delete tester@example.invalid permanently? This removes the account and cannot be undone.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  expect(confirmMock).not.toHaveBeenCalled()
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test', 'DELETE')
  expect(await screen.findByText('User account deleted.')).toBeTruthy()
  expect(lookups()).toEqual([[lookupPath]])
  expect(screen.getByText('No account has that username, email address or id.')).toBeTruthy()
})

test('keeps the account when deletion is cancelled', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('button', { name: 'Delete permanently' })).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})

test('cancelling a suspension sends nothing', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  })
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Suspend' }))
  await fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'abuse' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Reason')).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})

test('revokes all website sessions only after the inline confirmation', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Revoke sessions' }))
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText('Sign tester@example.invalid out of every website session? They can sign in again.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(api.mutate).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke sessions' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke all sessions' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/sessions', 'DELETE', undefined)
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  await vi.waitFor(() => expect(screen.queryByRole('button', { name: 'Revoke all sessions' })).toBeNull())
})

test('revokes a connected device only after the inline confirmation', async () => {
  const detail = user({ devices: [{ id: 'device-test', name: 'Office PC', connectedAt: '2026-08-01T00:00:00Z', expiresAt: '2026-09-01T00:00:00Z' }] })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: detail }
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Revoke' }))
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText('Revoke Office PC? The desktop is disconnected from this account and has to be linked again.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(api.mutate).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke device' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/devices/device-test', 'DELETE', undefined)
})

test('readonly staff read users without edit controls', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  }, { role: 'readonly', permissions: ['users:read'] })
  render(App)
  await findUser()
  expect(await screen.findByText('Created')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Grant beta' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Revoke sessions' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Suspend' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Delete account' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add to owner update ring' })).toBeNull()
})

test('locks every user action while an unsuspend request is in flight', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user({ suspendedAt: '2026-08-31T12:00:00Z' })], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ suspendedAt: '2026-08-31T12:00:00Z' }) }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  let release: (value: unknown) => void = () => {}
  api.mutate.mockImplementation(() => new Promise((done) => { release = done }))
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Unsuspend' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/suspend', 'DELETE', undefined)
  for (const name of ['Unsuspend', 'Grant beta', 'Revoke sessions', 'Delete account', 'Delete permanently']) {
    expect((screen.getByRole('button', { name }) as HTMLButtonElement).disabled).toBe(true)
  }
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Unsuspend' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  release({})
  expect(await screen.findByText('User account updated and the action was audited.')).toBeTruthy()
  await waitFor(() => expect((screen.getByRole('button', { name: 'Delete permanently' }) as HTMLButtonElement).disabled).toBe(false))
})

test('locks the user actions while a deletion is in flight', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  let release: (value: unknown) => void = () => {}
  api.mutate.mockImplementation(() => new Promise((done) => { release = done }))
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  const suspend = screen.getByRole('button', { name: 'Suspend' }) as HTMLButtonElement
  expect(suspend.disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Grant beta' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.click(suspend)
  await fireEvent.click(screen.getByRole('button', { name: 'Grant beta' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  release({})
  expect(await screen.findByText('User account deleted.')).toBeTruthy()
})

test('a late answer for an earlier lookup never replaces the account a staged deletion names', async () => {
  const first = user({ id: 'user-first', email: 'first@example.invalid' })
  const second = user({ id: 'user-second', email: 'second@example.invalid' })
  let releaseFirst: (value: unknown) => void = () => {}
  mockApp((path) => {
    if (path === '/v1/admin/users?query=first%40example.invalid') return { users: [first], total: 1 }
    if (path === '/v1/admin/users?query=second%40example.invalid') return { users: [second], total: 1 }
    if (path === '/v1/admin/users/user-first') return new Promise((done) => { releaseFirst = done })
    if (path === '/v1/admin/users/user-second') return { user: second }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser('first@example.invalid')
  await waitFor(() => expect(api.request).toHaveBeenCalledWith('/v1/admin/users/user-first'))
  await fireEvent.input(screen.getByLabelText('Find a user'), { target: { value: 'second@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  expect(await screen.findByRole('heading', { level: 2, name: 'second@example.invalid' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete account' }))
  releaseFirst({ user: first })
  await new Promise((done) => setTimeout(done, 0))
  expect(screen.getByRole('heading', { level: 2, name: 'second@example.invalid' })).toBeTruthy()
  expect(screen.queryByRole('heading', { level: 2, name: 'first@example.invalid' })).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-second', 'DELETE')
})

test('a late answer for an earlier account click never replaces the account opened after it', async () => {
  const first = user({ id: 'user-first', email: 'first@example.invalid' })
  const second = user({ id: 'user-second', email: 'second@example.invalid' })
  let releaseFirst: (value: unknown) => void = () => {}
  let firstDetails = 0
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [first, second], total: 2 }
    if (path === '/v1/admin/users/user-first') {
      firstDetails++
      return new Promise((done) => { releaseFirst = done })
    }
    if (path === '/v1/admin/users/user-second') return { user: second }
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  const rows = await screen.findAllByRole('row')
  await fireEvent.click(rows.find((row) => row.textContent?.includes('first@example.invalid')) as HTMLElement)
  await waitFor(() => expect(firstDetails).toBe(1))
  await fireEvent.click(rows.find((row) => row.textContent?.includes('second@example.invalid')) as HTMLElement)
  expect(await screen.findByRole('heading', { level: 2, name: 'second@example.invalid' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete account' }))
  releaseFirst({ user: first })
  await new Promise((done) => setTimeout(done, 0))
  expect(screen.getByRole('heading', { level: 2, name: 'second@example.invalid' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-second', 'DELETE')
})

test('says no account matched only after a lookup answers with none', async () => {
  let answer: (value: unknown) => void = () => {}
  let refuse: (reason: unknown) => void = () => {}
  let calls = 0
  mockApp((path) => {
    if (path === lookupPath) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    if (path.startsWith('/v1/admin/users?')) {
      calls++
      return new Promise((done, fail) => { answer = done; refuse = fail })
    }
    return {}
  })
  render(App)
  await findUser()
  expect(await screen.findByRole('heading', { level: 2, name: 'tester@example.invalid' })).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Find a user'), { target: { value: 'nobody@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  await waitFor(() => expect(calls).toBe(1))
  expect(screen.queryByText('No account has that username, email address or id.')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  refuse(new Error('The lookup could not be finished.'))
  expect(await screen.findByText('The lookup could not be finished.')).toBeTruthy()
  expect(screen.queryByText('No account has that username, email address or id.')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.queryByRole('heading', { level: 2, name: 'tester@example.invalid' })).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Find' }))
  await waitFor(() => expect(calls).toBe(2))
  answer({ users: [], total: 0 })
  expect(await screen.findByText('No account has that username, email address or id.')).toBeTruthy()
})

test('a deletion staged while another account loads is dropped when that account opens', async () => {
  const first = user({ id: 'user-first', email: 'first@example.invalid' })
  const second = user({ id: 'user-second', email: 'second@example.invalid' })
  let releaseSecond: (value: unknown) => void = () => {}
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [first, second], total: 2 }
    if (path === '/v1/admin/users/user-first') return { user: first }
    if (path === '/v1/admin/users/user-second') return new Promise((done) => { releaseSecond = done })
    return {}
  }, { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  const rows = await screen.findAllByRole('row')
  await fireEvent.click(rows.find((row) => row.textContent?.includes('first@example.invalid')) as HTMLElement)
  expect(await screen.findByRole('heading', { level: 2, name: 'first@example.invalid' })).toBeTruthy()
  await fireEvent.click(rows.find((row) => row.textContent?.includes('second@example.invalid')) as HTMLElement)
  await fireEvent.click(screen.getByRole('button', { name: 'Delete account' }))
  expect(screen.getByRole('button', { name: 'Delete permanently' })).toBeTruthy()
  releaseSecond({ user: second })
  expect(await screen.findByRole('heading', { level: 2, name: 'second@example.invalid' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Delete permanently' })).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})

test('warns a user with a reason from the list after the inline confirmation', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Warn' }))
  expect(api.mutate).not.toHaveBeenCalled()
  const reason = screen.getByLabelText('Reason, shown in the warning') as HTMLSelectElement
  expect(Array.from(reason.options).filter((option) => !option.disabled).map((option) => option.value)).toEqual(['spam', 'phishing', 'malware', 'harassment', 'terms'])
  const confirm = screen.getByRole('button', { name: 'Send warning' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  await fireEvent.change(reason, { target: { value: 'phishing' } })
  await fireEvent.click(confirm)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/warn', 'POST', { reason: 'phishing' })
  expect(screen.queryByRole('button', { name: 'Pause outgoing mail' })).toBeNull()
})

test('pauses and resumes outgoing mail for a user with a mailbox', async () => {
  let enabled = true
  const mailbox = () => ({ address: 'tester@mail.example.invalid', outboundEnabled: enabled, outboundPausedReason: enabled ? undefined : 'staff_abuse' })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ mailbox: mailbox() }) }
    return {}
  })
  api.mutate.mockImplementation(async (path: string, method: string) => {
    if (path.endsWith('/mail-outbound')) enabled = method === 'DELETE'
    return {}
  })
  render(App)
  await findUser()
  expect(await screen.findByText('tester@mail.example.invalid')).toBeTruthy()
  expect(screen.getByText('Sending')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Pause outgoing mail' }))
  const reason = screen.getByLabelText('Reason') as HTMLSelectElement
  expect(Array.from(reason.options).filter((option) => !option.disabled).map((option) => option.value)).toEqual(['abuse', 'account_takeover', 'person_asked'])
  await fireEvent.change(reason, { target: { value: 'abuse' } })
  await fireEvent.click(screen.getAllByRole('button', { name: 'Pause outgoing mail' }).at(-1)!)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/mail-outbound', 'POST', { reason: 'abuse' })
  expect(await screen.findByText('Paused by staff, Abuse of the service')).toBeTruthy()
  await waitFor(() => expect(screen.queryByLabelText('Reason')).toBeNull())
  const calls = api.mutate.mock.calls.length
  await fireEvent.click(screen.getByRole('button', { name: 'Resume outgoing mail' }))
  expect(api.mutate.mock.calls.length).toBe(calls)
  expect(screen.getByText('Paused by staff, Abuse of the service. Resume outgoing mail for tester@mail.example.invalid?')).toBeTruthy()
  await fireEvent.click(screen.getAllByRole('button', { name: 'Resume outgoing mail' }).at(-1)!)
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/users/user-test/mail-outbound', 'DELETE', undefined)
})

test('lets staff set statement of reasons source and facts', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user({ mailbox: { address: 'tester@mail.example.invalid', outboundEnabled: true } }) }
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: 'Pause outgoing mail' }))
  const reason = screen.getByLabelText('Reason') as HTMLSelectElement
  await fireEvent.change(reason, { target: { value: 'abuse' } })
  expect(screen.getByText(/A statement of reasons email with redress options will be sent/)).toBeTruthy()
  await fireEvent.change(screen.getByLabelText('How this was found'), { target: { value: 'notice' } })
  await fireEvent.input(screen.getByLabelText('Facts for the statement, optional'), { target: { value: 'Sent phishing links to external recipients.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Suspend' }))
  const suspendReason = screen.getByLabelText('Reason') as HTMLSelectElement
  await fireEvent.change(suspendReason, { target: { value: 'abuse' } })
  expect((screen.getByLabelText('How this was found') as HTMLSelectElement).value).toBe('own_initiative')
  expect((screen.getByLabelText('Facts for the statement, optional') as HTMLTextAreaElement).value).toBe('')
  await fireEvent.click(screen.getByRole('button', { name: 'Pause outgoing mail' }))
  const pauseReasonAgain = screen.getByLabelText('Reason') as HTMLSelectElement
  await fireEvent.change(pauseReasonAgain, { target: { value: 'abuse' } })
  expect((screen.getByLabelText('How this was found') as HTMLSelectElement).value).toBe('own_initiative')
  expect((screen.getByLabelText('Facts for the statement, optional') as HTMLTextAreaElement).value).toBe('')
  await fireEvent.change(screen.getByLabelText('How this was found'), { target: { value: 'notice' } })
  await fireEvent.input(screen.getByLabelText('Facts for the statement, optional'), { target: { value: 'Sent phishing links to external recipients.' } })
  await fireEvent.click(screen.getAllByRole('button', { name: 'Pause outgoing mail' }).at(-1)!)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/mail-outbound', 'POST', {
    reason: 'abuse',
    source: 'notice',
    details: 'Sent phishing links to external recipients.',
  })
})

const owner: Partial<AdminAccount> = { role: 'super', permissions: ['users:read', 'users:manage', 'users:delete'] }

function localMinute(hours: number) {
  const at = new Date(Math.floor(Date.now() / 60000) * 60000 + hours * 3600000)
  return { iso: at.toISOString(), field: new Date(at.getTime() - at.getTimezoneOffset() * 60000).toISOString().slice(0, 16) }
}

test.each([
  ['Suspend', 'Suspend account', 'suspend', /Suspend tester@example\.invalid\? Every website session ends now\. The person will be told, and it ends by itself\.$/],
  ['Pause outgoing mail', 'Pause outgoing mail', 'mail-outbound', /Mail to them still arrives\. The person will be told, and it ends by itself\.$/],
])('the owner withholds a reason only with an end within 48 hours: %s', async (open, confirm, path, warning) => {
  mockApp((route) => {
    if (route.startsWith('/v1/admin/users?')) return { users: [user()], total: 1 }
    if (route === '/v1/admin/users/user-test') return { user: user({ mailbox: { address: 'tester@mail.example.invalid', outboundEnabled: true } }) }
    return {}
  }, owner)
  api.mutate.mockResolvedValue({})
  render(App)
  await findUser()
  await fireEvent.click(await screen.findByRole('button', { name: open }))
  await fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'reason_withheld' } })
  expect(screen.getByText(warning)).toBeTruthy()
  expect(screen.getByText('At most 48 hours from now.')).toBeTruthy()
  expect(screen.queryByLabelText('How this was found')).toBeNull()
  const button = () => screen.getAllByRole('button', { name: confirm }).at(-1) as HTMLButtonElement
  const end = screen.getByLabelText('Ends') as HTMLInputElement
  expect(button().disabled).toBe(true)
  for (const hours of [-1, 49]) {
    await fireEvent.input(end, { target: { value: localMinute(hours).field } })
    expect(button().disabled).toBe(true)
  }
  const chosen = localMinute(24)
  await fireEvent.input(end, { target: { value: chosen.field } })
  expect(button().disabled).toBe(false)
  await fireEvent.click(button())
  expect(api.mutate).toHaveBeenCalledWith(`/v1/admin/users/user-test/${path}`, 'POST', { reason: 'reason_withheld', endsAt: chosen.iso })
})

function withheldUser() {
  return user({
    suspendedAt: '2026-08-02T00:00:00Z', suspendedReason: 'reason_withheld', suspendedUntil: localMinute(24).iso, suspensionExtensions: 2,
    mailbox: { address: 'tester@mail.example.invalid', outboundEnabled: false, outboundPausedReason: 'staff_reason_withheld', outboundPausedAt: '2026-08-03T00:00:00Z', outboundPausedUntil: localMinute(30).iso },
  })
}

function mockWithheld(overrides: Partial<AdminAccount> = {}) {
  const held = withheldUser()
  mockApp((route) => {
    if (route.startsWith('/v1/admin/users?')) return { users: [held], total: 1 }
    if (route === '/v1/admin/users/user-test') return { user: held }
    return {}
  }, overrides)
  api.mutate.mockResolvedValue({})
}

test('the owner sees when a withheld restriction ends, extends it and lifts it', async () => {
  mockWithheld(owner)
  render(App)
  await findUser()
  expect(await screen.findByText('Reason withheld')).toBeTruthy()
  expect(screen.getByText('Paused by staff, Reason withheld')).toBeTruthy()
  expect(screen.getAllByText(/^Ends .+\d/)).toHaveLength(2)
  expect(screen.getAllByText(/^Started Aug \d, 2026/)).toHaveLength(2)
  expect(screen.getByText('Extended twice')).toBeTruthy()
  expect(screen.getByText('Not extended')).toBeTruthy()
  for (const [name, path, tooEarly] of [['Extend suspension', 'suspend', 23], ['Extend mail pause', 'mail-outbound', 29]] as const) {
    await fireEvent.click(screen.getByRole('button', { name }))
    expect(screen.getByText(/It now ends .+\. The person will be told the new end\./)).toBeTruthy()
    const confirm = () => screen.getAllByRole('button', { name }).at(-1) as HTMLButtonElement
    const end = screen.getByLabelText('Ends')
    for (const hours of [tooEarly, 30 * 24 + 1]) {
      await fireEvent.input(end, { target: { value: localMinute(hours).field } })
      expect(confirm().disabled).toBe(true)
    }
    const chosen = localMinute(29 * 24)
    await fireEvent.input(end, { target: { value: chosen.field } })
    await fireEvent.click(confirm())
    expect(api.mutate).toHaveBeenLastCalledWith(`/v1/admin/users/user-test/${path}/extend`, 'POST', { endsAt: chosen.iso })
    await waitFor(() => expect(screen.queryByLabelText('Ends')).toBeNull())
  }
  await fireEvent.click(screen.getByRole('button', { name: 'Unsuspend' }))
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/users/user-test/suspend', 'DELETE', undefined)
})

test('other staff see the end of a withheld restriction and no way to change it', async () => {
  mockWithheld()
  render(App)
  await findUser()
  expect(await screen.findByText('Reason withheld')).toBeTruthy()
  expect(screen.getAllByText(/^Ends .+\d/)).toHaveLength(2)
  expect(screen.getAllByText(/^Started Aug \d, 2026/)).toHaveLength(2)
  expect(screen.getByText('Extended twice')).toBeTruthy()
  expect(screen.getByText('Not extended')).toBeTruthy()
  for (const name of ['Unsuspend', 'Extend suspension', 'Resume outgoing mail', 'Extend mail pause']) {
    expect(screen.queryByRole('button', { name })).toBeNull()
  }
})

test('a username account shows its name, its recovery email state and portal notices', async () => {
  const named = user({ id: 'user-named', username: 'ada', email: '', emailVerified: false, ready: true, betaAccess: true })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [named], total: 1 }
    if (path === '/v1/admin/users/user-named') return { user: named }
    return {}
  })
  render(App)
  await findUser('ada')
  expect(await screen.findByRole('heading', { level: 2, name: 'ada' })).toBeTruthy()
  expect(lookups()).toEqual([['/v1/admin/users?query=ada']])
  const row = screen.getByRole('table').querySelector('tbody tr') as HTMLElement
  expect(within(row).getByText('No recovery email')).toBeTruthy()
  expect(within(row).getByText('Eligible')).toBeTruthy()
  expect(screen.getByText('Username').nextElementSibling?.textContent).toBe('ada')
  expect(screen.getByText('Recovery email').nextElementSibling?.textContent).toBe('None')
  expect(screen.queryByText(/Beta is granted but inactive/)).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Warn' }))
  expect(await screen.findByText(/^Send ada a warning in the portal\?/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Suspend' }))
  await fireEvent.change(await screen.findByLabelText('Reason'), { target: { value: 'spam' } })
  expect(await screen.findByText(/Suspend ada\? .*posted to the account notices\./)).toBeTruthy()
})

test('a username account with a confirmed recovery email is emailed its warning', async () => {
  const named = user({ id: 'user-mailed', username: 'grace', email: 'grace@example.invalid', emailVerified: true, ready: true })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [named], total: 1 }
    if (path === '/v1/admin/users/user-mailed') return { user: named }
    return {}
  })
  render(App)
  await findUser('grace')
  expect(await screen.findByRole('heading', { level: 2, name: 'grace' })).toBeTruthy()
  expect(screen.getByText('Recovery email').nextElementSibling?.textContent).toBe('grace@example.invalid')
  await fireEvent.click(screen.getByRole('button', { name: 'Warn' }))
  expect(await screen.findByText(/^Email grace a warning\?/)).toBeTruthy()
})

test('support staff create a one-time invite link and choose how long it lasts', async () => {
  mockApp(() => ({}))
  api.mutate.mockResolvedValue({ inviteUrl: 'https://account.example.invalid/register?invite=fictional-invite', expiresAt: '2026-08-08T00:00:00Z' })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  expect(screen.queryByText('Unused links on Mail test')).toBeNull()
  await fireEvent.change(screen.getByLabelText('Invite link lasts'), { target: { value: '168' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/invites', 'POST', { expiresInHours: 168 })
  const link = await screen.findByLabelText('One-time sign-up link') as HTMLInputElement
  expect(link.value).toBe('https://account.example.invalid/register?invite=fictional-invite')
  expect(link.readOnly).toBe(true)
  expect(screen.getByText(/Works once, until .*Copy it before signing out or reloading\./)).toBeTruthy()
})

test('an invite defaults to three days', async () => {
  mockApp(() => ({}))
  api.mutate.mockResolvedValue({ inviteUrl: 'https://account.example.invalid/register?invite=fictional-invite', expiresAt: '2026-08-04T00:00:00Z' })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Create invite link' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/invites', 'POST', { expiresInHours: 72 })
})

test('a read only admin sees no invite panel', async () => {
  mockApp(() => ({}), { role: 'readonly', permissions: ['users:read'] })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await screen.findByLabelText('Find a user')
  expect(screen.queryByRole('button', { name: 'Create invite link' })).toBeNull()
})

test('a username account with a mailbox and no recovery email is emailed at its mailbox unless it is suspended', async () => {
  const boxed = user({ id: 'user-boxed', username: 'lin', email: '', emailVerified: false, ready: true, mailbox: { address: 'lin@example.invalid', outboundEnabled: true } })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [boxed], total: 1 }
    if (path === '/v1/admin/users/user-boxed') return { user: boxed }
    return {}
  })
  render(App)
  await findUser('lin')
  expect(await screen.findByRole('heading', { level: 2, name: 'lin' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Warn' }))
  expect(await screen.findByText(/^Email lin a warning\?/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Suspend' }))
  await fireEvent.change(await screen.findByLabelText('Reason'), { target: { value: 'spam' } })
  expect(await screen.findByText(/Suspend lin\? .*posted to the account notices\./)).toBeTruthy()
  expect(screen.queryByText(/Suspend lin\? .*mailbox/)).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Pause outgoing mail' }))
  await fireEvent.change(await screen.findByLabelText('Reason'), { target: { value: 'abuse' } })
  expect(await screen.findByText(/Pause outgoing mail for lin@example\.invalid\? .*sent to the account mailbox\./)).toBeTruthy()
})

test('an account with an email and a mailbox names both for a pause and only the email for a suspension', async () => {
  const both = user({ id: 'user-both', mailbox: { address: 'tester@mail.example.invalid', outboundEnabled: true } })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [both], total: 1 }
    if (path === '/v1/admin/users/user-both') return { user: both }
    return {}
  })
  render(App)
  await findUser()
  expect(await screen.findByRole('heading', { level: 2, name: 'tester@example.invalid' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Suspend' }))
  await fireEvent.change(await screen.findByLabelText('Reason'), { target: { value: 'spam' } })
  expect(await screen.findByText(/sent to the account email\.$/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Pause outgoing mail' }))
  await fireEvent.change(await screen.findByLabelText('Reason'), { target: { value: 'abuse' } })
  expect(await screen.findByText(/sent to the account email and mailbox\.$/)).toBeTruthy()
})

const fictionalInvite = { inviteUrl: 'https://account.example.invalid/register?invite=fictional-invite', expiresAt: '2026-08-04T00:00:00Z' }

async function signOutAndInAsAnotherAdmin() {
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
  await signIn()
}

async function signIn() {
  await fireEvent.input(await screen.findByLabelText('Email'), { target: { value: 'other@example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'fictional password' } })
  await fireEvent.input(screen.getByLabelText('Six-digit code'), { target: { value: '123456' } })
  await waitFor(() => expect((screen.getByRole('button', { name: 'Sign in' }) as HTMLButtonElement).disabled).toBe(false))
  await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByText('other@example.invalid')
}

function inviteRoutes(invite: () => Promise<unknown>) {
  api.mutate.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/invites') return invite()
    if (path === '/v1/admin/auth/login') return { admin: admin({ id: 'other', email: 'other@example.invalid' }) }
    return {}
  })
}

test('the next admin to sign in on the page does not see the last invite link', async () => {
  mockApp(() => ({}))
  inviteRoutes(async () => fictionalInvite)
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  await screen.findByLabelText('One-time sign-up link')
  await signOutAndInAsAnotherAdmin()
  await fireEvent.click(screen.getByRole('button', { name: 'Accounts' }))
  await screen.findByRole('button', { name: 'Create invite link' })
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  expect(document.body.textContent).not.toContain('fictional-invite')
})

test('an invite link that arrives after its admin signed out is not shown to the next admin', async () => {
  mockApp(() => ({}))
  let deliver: (value: unknown) => void = () => {}
  inviteRoutes(() => new Promise((resolve) => { deliver = resolve }))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  await waitFor(() => expect(api.mutate).toHaveBeenCalledWith('/v1/admin/invites', 'POST', { expiresInHours: 72 }))
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
  await screen.findByLabelText('Email')
  deliver(fictionalInvite)
  await signIn()
  await fireEvent.click(screen.getByRole('button', { name: 'Accounts' }))
  await screen.findByRole('button', { name: 'Create invite link' })
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  expect(document.body.textContent).not.toContain('fictional-invite')
})

test('the account row reopens details with Space or Enter and ignores unrelated keys', async () => {
  mockApp((path) => {
    if (path === lookupPath) return { users: [user()], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: user() }
    return {}
  })
  render(App)
  await findUser()
  const row = await screen.findByRole('row', { name: /tester@example.invalid/ })
  for (const key of [' ', 'Enter']) {
    await fireEvent.click(await screen.findByRole('button', { name: 'Close details' }))
    expect(await fireEvent.keyDown(row, { key: 'ArrowDown' })).toBe(true)
    expect(screen.queryByRole('button', { name: 'Close details' })).toBeNull()
    expect(await fireEvent.keyDown(row, { key })).toBe(false)
    expect(await screen.findByRole('heading', { name: 'tester@example.invalid' })).toBeTruthy()
  }
})

const pendingLink = { id: 'a'.repeat(64), createdAt: '2026-08-03T00:00:00Z', expiresAt: fictionalInvite.expiresAt, bound: false }
const secondLink = { ...pendingLink, id: 'b'.repeat(64), bound: true }

async function openMailInvites(list: (path: string) => unknown) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin(), mailTestInvites: true }
    if (path.startsWith('/v1/admin/invites')) return list(path)
    return { overview: {} }
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await screen.findByText('Unused links on Mail test')
}

test('Mail test identifies the new link, confirms a single revocation and clears the displayed link', async () => {
  let items = [secondLink]
  await openMailInvites(() => ({ invites: items, more: false }))
  api.mutate.mockImplementationOnce(async () => {
    items = [pendingLink, secondLink]
    return { ...fictionalInvite, id: pendingLink.id }
  })
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  expect(await screen.findByText(/Link aaaaaaaaaaaa works once/)).toBeTruthy()
  const revoke = () => screen.getByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })
  await fireEvent.click(revoke())
  expect(screen.getByText(/Revoke link aaaaaaaaaaaa on Mail test/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  await fireEvent.click(revoke())
  let finish = () => {}
  api.mutate.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve }))
  const confirm = screen.getByRole('button', { name: 'Revoke link' })
  await fireEvent.click(confirm)
  await fireEvent.click(confirm)
  expect(api.mutate).toHaveBeenCalledTimes(2)
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/invites/' + pendingLink.id, 'DELETE')
  items = [secondLink]
  finish()
  expect(await screen.findByText('Link aaaaaaaaaaaa was revoked.')).toBeTruthy()
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  expect(await screen.findByText(/Link bbbbbbbbbbbb/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })).toBeNull()
})

test('Mail test recovers a failed list and does not claim success after losing a revocation response', async () => {
  let attempts = 0
  await openMailInvites(() => {
    if (++attempts === 1) throw new Error('offline')
    return { invites: attempts === 2 ? [pendingLink] : [], more: false }
  })
  expect(await screen.findByRole('alert')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Refresh links' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' }))
  api.mutate.mockRejectedValueOnce(new Error('interrupted'))
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke link' }))
  expect(await screen.findByText(/could not confirm/)).toBeTruthy()
  expect(screen.queryByText(/was revoked/)).toBeNull()
  expect(await screen.findByText('No unused links.')).toBeTruthy()
})

test('Mail test pages through unused links and rejects a malformed list', async () => {
  let malformed = false
  await openMailInvites((path) => {
    if (malformed) return { invites: [{ ...pendingLink, id: '../users' }], more: false }
    if (path.includes('page=2')) return { invites: [secondLink], more: false }
    return { invites: [pendingLink], more: true }
  })
  await fireEvent.click(await screen.findByRole('button', { name: 'Next links' }))
  expect(await screen.findByText(/Link bbbbbbbbbbbb/)).toBeTruthy()
  malformed = true
  await fireEvent.click(screen.getByRole('button', { name: 'Previous links' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Revoke link/ })).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})

test('Mail test distinguishes a cancelled step-up from a link another operator already revoked', async () => {
  let items = [pendingLink]
  await openMailInvites(() => ({ invites: items, more: false }))
  const attempt = async (reason: Error) => {
    api.mutate.mockRejectedValueOnce(reason)
    await fireEvent.click(await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' }))
    await fireEvent.click(screen.getByRole('button', { name: 'Revoke link' }))
  }
  await attempt(new APIError('Cancelled', 403, 'admin_step_up_cancelled'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText(/was revoked/)).toBeNull()
  items = []
  await attempt(new APIError('Unavailable', 404, 'admin_record_not_found'))
  expect(await screen.findByText('This link is no longer available.')).toBeTruthy()
  expect(await screen.findByText('No unused links.')).toBeTruthy()
})

test('Mail test rejects an unexpected success body when revoking a link', async () => {
  await openMailInvites(() => ({ invites: [pendingLink], more: false }))
  api.mutate.mockResolvedValueOnce({})
  await fireEvent.click(await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Revoke link' }))
  expect(await screen.findByText(/could not confirm/)).toBeTruthy()
  expect(screen.queryByText(/was revoked/)).toBeNull()
})

test('Mail test removes an issued link from the screen when a refresh finds it gone', async () => {
  let items = [pendingLink]
  await openMailInvites(() => ({ invites: items, more: false }))
  api.mutate.mockResolvedValueOnce({ ...fictionalInvite, id: pendingLink.id })
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  await screen.findByLabelText('One-time sign-up link')
  items = []
  await fireEvent.click(screen.getByRole('button', { name: 'Refresh links' }))
  expect(await screen.findByText('No unused links.')).toBeTruthy()
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
})

test('incomplete creation replies never show a usable link and refresh unused invitations without retrying', async () => {
  const link = { ...fictionalInvite, id: pendingLink.id }
  const replies = [
    {}, fictionalInvite, { ...link, id: [link.id] }, { ...link, expiresAt: 'unknown' },
    { ...link, inviteUrl: 'invalid' }, { ...link, inviteUrl: 'https://account.example.invalid/register?invite=' },
    { ...link, inviteUrl: 'javascript:void(0)' }, new APIError('Interrupted', 0, 'timeout'),
  ]
  const list = vi.fn(() => ({ invites: [pendingLink], more: false }))
  await openMailInvites(list)
  await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })
  for (const [index, response] of replies.entries()) {
    if (response instanceof APIError) api.mutate.mockRejectedValueOnce(response)
    else api.mutate.mockResolvedValueOnce(response)
    await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
    expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
    expect(screen.getByRole('alert').textContent).toContain('We could not confirm the new link')
    expect(list).toHaveBeenCalledTimes(index + 2)
    expect(api.mutate).toHaveBeenCalledTimes(index + 1)
  }
})

test('an interrupted creation reply outside Mail test shows no empty link', async () => {
  mockApp(() => ({}))
  api.mutate.mockResolvedValueOnce({})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Accounts' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Create invite link' }))
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  expect(screen.getByRole('alert').textContent).toContain('We could not confirm the new link')
  expect(api.mutate).toHaveBeenCalledTimes(1)
})

test.each([true, false])('an invitation survives navigation when returning before the reply is %s', async (early) => {
  let deliver!: (value: unknown) => void
  const created = new Promise((resolve) => { deliver = resolve })
  let items: typeof pendingLink[] = []
  await openMailInvites(() => ({ invites: items, more: false }))
  await screen.findByText('No unused links.')
  api.mutate.mockReturnValueOnce(created)
  const button = () => screen.getByRole('button', { name: 'Create invite link' }) as HTMLButtonElement
  const visit = async (name: string) => fireEvent.click(screen.getByRole('button', { name }))
  await fireEvent.click(button())
  await visit('Overview')
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  if (early) {
    await visit('Accounts')
    expect(button().disabled).toBe(true)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByText('Creating invite link...')).toBeTruthy()
    await fireEvent.click(button())
  }
  items = [pendingLink]
  deliver({ ...fictionalInvite, id: pendingLink.id })
  await created
  if (!early) await visit('Accounts')
  expect((await screen.findByLabelText('One-time sign-up link') as HTMLInputElement).value).toBe(fictionalInvite.inviteUrl)
  await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })
  await visit('Overview')
  expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
  await visit('Accounts')
  expect((await screen.findByLabelText('One-time sign-up link') as HTMLInputElement).value).toBe(fictionalInvite.inviteUrl)
  expect(api.mutate).toHaveBeenCalledTimes(1)
})

test('a later page can still contain the issued link after refreshing page one', async () => {
  let displaced = false
  await openMailInvites(path => displaced && !path.includes('page=2')
    ? { invites: [secondLink], more: true }
    : { invites: [pendingLink], more: false })
  api.mutate.mockResolvedValueOnce({ ...fictionalInvite, id: pendingLink.id })
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  await screen.findByLabelText('One-time sign-up link')
  displaced = true
  await fireEvent.click(screen.getByRole('button', { name: 'Refresh links' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Next links' }))
  await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })
  expect((screen.getByLabelText('One-time sign-up link') as HTMLInputElement).value).toBe(fictionalInvite.inviteUrl)
})

test('a late empty list from a previous visit cannot clear the current link', async () => {
  let finish!: (value: unknown) => void
  const earlier = new Promise((resolve) => { finish = resolve })
  let delay = false
  await openMailInvites(() => delay ? earlier : { invites: [pendingLink], more: false })
  api.mutate.mockResolvedValueOnce({ ...fictionalInvite, id: pendingLink.id })
  await fireEvent.click(screen.getByRole('button', { name: 'Create invite link' }))
  await screen.findByLabelText('One-time sign-up link')
  delay = true
  await fireEvent.click(screen.getByRole('button', { name: 'Refresh links' }))
  await screen.findByText('Loading links...')
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  delay = false
  await fireEvent.click(screen.getByRole('button', { name: 'Accounts' }))
  await screen.findByRole('button', { name: 'Revoke link aaaaaaaaaaaa' })
  finish({ invites: [], more: false })
  await earlier
  await waitFor(() => expect((screen.getByLabelText('One-time sign-up link') as HTMLInputElement).value).toBe(fictionalInvite.inviteUrl))
})
