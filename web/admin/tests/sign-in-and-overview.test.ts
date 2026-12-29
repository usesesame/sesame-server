import { deferred } from './deferred'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, Overview } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'
import { APIError } from '../src/lib/api'
import {  } from './choices'

const admin: AdminAccount = {
  id: 'ops',
  email: 'ops@example.invalid',
  role: 'support',
  mfaVerified: true,
  suspended: false,
  createdAt: '2026-01-01T00:00:00Z',
  permissions: ['support:read', 'support:manage'],
}

const overview: Overview = { users: 1284, newUsersThisWeek: 37, betaUsers: 412, unverifiedUsers: 58, suspendedUsers: 3, activeAdminSessions: 2, openTickets: 14, unassignedTickets: 5, urgentTickets: 1 }

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
  history.replaceState({}, '', '/')
})

function signedOut() {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') throw new APIError('Sign in.', 401, 'not_authenticated')
    return {}
  })
}

test('submits the admin sign-in when Enter is pressed in the code field', async () => {
  signedOut()
  api.mutate.mockRejectedValue(new APIError('Email, password, or code is incorrect.', 401, 'invalid_credentials'))
  const user = userEvent.setup()
  render(App)
  await user.type(await screen.findByLabelText('Email'), 'ops@example.invalid')
  await user.type(screen.getByLabelText('Password'), 'fictional password')
  await user.type(screen.getByLabelText('Six-digit code'), '123456{Enter}')
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/auth/login', 'POST', { email: 'ops@example.invalid', password: 'fictional password', code: '123456' })
  expect((await screen.findByRole('alert')).textContent).toBe('Email, password, or code is incorrect.')
})

test('sends nothing when Enter is pressed before the code is complete', async () => {
  signedOut()
  const user = userEvent.setup()
  render(App)
  await user.type(await screen.findByLabelText('Email'), 'ops@example.invalid')
  await user.type(screen.getByLabelText('Password'), 'fictional password')
  await user.type(screen.getByLabelText('Six-digit code'), '123{Enter}')
  await fireEvent.submit(screen.getByRole('button', { name: 'Sign in' }).closest('form')!)
  expect(api.mutate).not.toHaveBeenCalled()
})

test('submits first-time setup when Enter is pressed', async () => {
  history.replaceState({}, '', '/?token=fictional-setup')
  api.mutate.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/setup/begin') return { email: 'new@example.invalid', secret: 'FICTIONALSECRET', uri: 'otpauth://totp/fictional' }
    throw new APIError('The code is incorrect.', 401, 'invalid_code')
  })
  const user = userEvent.setup()
  render(App)
  await user.type(await screen.findByLabelText('New password'), 'fictional long password')
  await user.type(screen.getByLabelText('Six-digit code'), '654321{Enter}')
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/auth/setup/complete', 'POST', { token: 'fictional-setup', password: 'fictional long password', code: '654321' })
})

test('lists what needs attention and opens the queue with that filter', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    if (path === '/v1/admin/support/assignees') return { assignees: [] }
    if (path === '/v1/admin/saved-replies') return { savedReplies: [] }
    return {}
  })
  render(App)
  expect(await screen.findByRole('heading', { name: 'Needs you' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '1 urgent ticket' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /overdue tickets/ })).toBeNull()
  expect(screen.getByRole('button', { name: '5 unassigned tickets' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '14 open tickets' })).toBeTruthy()
  expect(screen.getByText('1,284')).toBeTruthy()
  expect(screen.getByText('New in 7 days')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: '1 urgent ticket' }))
  expect(await screen.findByRole('heading', { name: 'Support' })).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&status=not_closed&priority=urgent')
  expect((screen.getByLabelText('Filter by priority') as HTMLButtonElement).value).toBe('urgent')
})

test('opens the unassigned queue from the overview', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: '5 unassigned tickets' }))
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&status=not_closed&assigned=unassigned')
})

test('shows one message when the overview cannot be loaded', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') throw new APIError('The overview is temporarily unavailable.', 503)
    return {}
  })
  render(App)
  expect((await screen.findByRole('alert')).textContent).toBe('The overview is temporarily unavailable.')
  expect(screen.getAllByRole('alert')).toHaveLength(1)
  expect(screen.queryByText('Not available')).toBeNull()
  expect(screen.queryByRole('button', { name: /open ticket/ })).toBeNull()
  expect(screen.queryByText('Nothing needs you')).toBeNull()
})

test('each line under Needs you opens the queue without closed tickets', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview: { ...overview, openTickets: 1, urgentTickets: 2, unassignedTickets: 3 } }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  })
  const cases: [string, string][] = [
    ['1 open ticket', '/v1/admin/support?size=100&page=1&status=not_closed'],
    ['2 urgent tickets', '/v1/admin/support?size=100&page=1&status=not_closed&priority=urgent'],
    ['3 unassigned tickets', '/v1/admin/support?size=100&page=1&status=not_closed&assigned=unassigned'],
  ]
  for (const [name, path] of cases) {
    const view = render(App)
    await fireEvent.click(await screen.findByRole('button', { name }))
    expect(await screen.findByRole('heading', { name: 'Support' })).toBeTruthy()
    expect(api.request).toHaveBeenCalledWith(path)
    expect((screen.getByLabelText('Filter by status') as HTMLButtonElement).value).toBe('not_closed')
    view.unmount()
  }
})

test('opens only overdue tickets and clears the previous priority', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview: { ...overview, overdueTickets: 4 } }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: '1 urgent ticket' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  await fireEvent.click(await screen.findByRole('button', { name: '4 overdue tickets' }))
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&status=overdue')
  expect((screen.getByLabelText('Filter by status') as HTMLButtonElement).value).toBe('overdue')
  expect((screen.getByLabelText('Filter by priority') as HTMLButtonElement).value).toBe('')
})

test('discards a delayed overview error after sign out', async () => {
  let rejectOverview!: (reason: Error) => void
  const pending = new Promise((_, reject) => { rejectOverview = reject })
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return pending
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }))
  expect(await screen.findByRole('heading', { name: 'Admin sign in' })).toBeTruthy()
  await act(async () => {
    rejectOverview(new Error('Previous overview failed'))
    await pending.catch(() => {})
  })
  expect(screen.queryByText('Previous overview failed')).toBeNull()
})

async function switchAdmin() {
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
  await fireEvent.input(await screen.findByLabelText('Email'), { target: { value: 'next@example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'fictional password' } })
  await fireEvent.input(screen.getByLabelText('Six-digit code'), { target: { value: '123456' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

function startSession(routes: (path: string) => unknown, loginFails = false) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: { ...admin, role: 'super' } }
    if (path === '/v1/admin/overview') return { overview: {} }
    return routes(path)
  })
  api.mutate.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/login') {
      if (loginFails) throw new Error('Sign in failed.')
      return { admin: { ...admin, id: 'next', email: 'next@example.invalid' } }
    }
    return routes(path)
  })
  render(App)
}

test('a late administrator audit response cannot replace the next personal log', async () => {
  const prior = deferred()
  const entry = { id: 1, action: 'user.warn', createdAt: '2026-08-31T10:00:00Z' }
  startSession((path) => {
    if (path.startsWith('/v1/admin/audit?')) return prior.promise
    if (path.startsWith('/v1/admin/audit/me?')) return { entries: [entry] }
    return {}
  })
  await fireEvent.click(await screen.findByRole('button', { name: 'Audit log' }))
  await switchAdmin()
  await fireEvent.click(await screen.findByRole('button', { name: 'Audit log' }))
  await screen.findByText('user.warn')
  await act(() => prior.resolve({ entries: [{ ...entry, action: 'admin.invite' }] }))
  expect(screen.queryByText('admin.invite')).toBeNull()
  expect(screen.getByText('user.warn')).toBeTruthy()
})

test('a delayed invitation cannot reopen Administrators after sign out', async () => {
  const prior = deferred()
  let reads = 0
  startSession((path) => {
    if (path !== '/v1/admin/admins') return {}
    if (++reads === 1) return { admins: [admin] }
    if (reads === 2) return prior.promise
    throw new APIError('Not allowed.', 403)
  })
  await fireEvent.click(await screen.findByRole('button', { name: 'Administrators' }))
  await fireEvent.input(await screen.findByLabelText('Administrator email'), { target: { value: 'test@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Create setup link' }))
  expect(reads).toBe(2)
  await switchAdmin()
  await screen.findByText('next@example.invalid')
  await act(() => prior.resolve({ setupUrl: 'https://admin.example.invalid/setup' }))
  expect(reads).toBe(2)
  expect(screen.queryByText('Administrators')).toBeNull()
  expect(screen.queryByText(admin.email)).toBeNull()
})

test('sign out clears the saved reply editor for the next administrator', async () => {
  startSession((path) => path.startsWith('/v1/admin/support?') ? { tickets: [], total: 0 } : {})
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Saved replies' }))
  await fireEvent.input(screen.getByLabelText('Saved reply body'), { target: { value: 'Previous draft' } })
  await switchAdmin()
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Saved replies' }))
  expect((screen.getByLabelText('Saved reply body') as HTMLTextAreaElement).value).toBe('')
})

test('an old saved reply error cannot overwrite a failed login', async () => {
  const prior = deferred()
  startSession((path) => {
    if (path === '/v1/admin/saved-replies') return prior.promise
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  }, true)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await screen.findByText('0 tickets')
  expect(api.request).toHaveBeenCalledWith('/v1/admin/saved-replies')
  await switchAdmin()
  await screen.findByText('Sign in failed.')
  await act(() => prior.reject(new Error('Previous saved replies failed.')))
  expect(screen.getByRole('alert').textContent).toBe('Sign in failed.')
})

test('a failed sign out keeps the session open and allows a retry', async () => {
  startSession(() => ({}))
  api.mutate.mockRejectedValueOnce(new Error('Sign out failed.'))
  await fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }))
  await screen.findByText('Sign out failed.')
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
  expect(await screen.findByLabelText('Email')).toBeTruthy()
})
