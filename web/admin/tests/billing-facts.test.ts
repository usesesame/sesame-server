import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, TicketDetail, User } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

const support: AdminAccount = { id: 'admin-support', email: 'support@example.invalid', role: 'support', mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', permissions: ['users:read', 'support:read', 'support:manage'] }

function person(id: string, email: string): User {
  return { id, email, emailVerified: true, betaAccess: false, createdAt: '2026-08-01T00:00:00Z', sessionCount: 0, deviceCount: 0, sessions: [], devices: [], licences: [] }
}

const facts = {
  plan: { state: 'active', status: 'active', interval: 'yearly', currentPeriodEnd: '2027-11-02T10:00:00Z', cancelAtPeriodEnd: true, startedAt: '2026-11-02T10:00:00Z' },
  refunds: [{ action: 'refund_keep', amountMinor: 1000, currency: 'eur', createdAt: '2026-11-20T10:00:00Z' }],
  invoices: [{ id: 'in_fictional0001', number: 'FIC-0001', status: 'paid', amountDueMinor: 1000, amountPaidMinor: 1000, currency: 'eur', createdAt: '2026-11-02T10:00:00Z', paidAt: '2026-11-02T10:00:05Z' }],
  invoicesUnavailable: false,
}

function ticket(overrides: Partial<TicketDetail>): TicketDetail {
  return {
    id: 'ticket-test', email: 'tester@example.invalid', subject: 'Charged twice', status: 'open', priority: 'normal', category: 'billing', appVersion: '', diagnosticCode: '', browserIntegration: '', requestId: '', messageCount: 1,
    createdAt: '2026-11-20T09:00:00Z', updatedAt: '2026-11-20T09:00:00Z', slaDueAt: '2026-11-21T09:00:00Z', slaBreached: false,
    messages: [{ id: 'message-test', authorRole: 'user', body: 'I was charged twice.', sentViaEmail: false, createdAt: '2026-11-20T09:00:00Z' }], notes: [],
    ...overrides,
  } as TicketDetail
}

function mockApp(routes: (path: string) => unknown, billing = true) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: support, deploymentProfile: 'project', billing }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    return routes(path)
  })
}

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
})

test('the user page shows the plan, the refunds and the last invoices', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [person('user-test', 'tester@example.invalid')], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: person('user-test', 'tester@example.invalid') }
    if (path === '/v1/admin/users/user-test/billing') return { billing: facts }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Users' }))
  await fireEvent.click(await screen.findByText('tester@example.invalid'))
  const detail = document.querySelector('aside.detail') as HTMLElement
  expect(await within(detail).findByText('Active, paid yearly')).toBeTruthy()
  expect(within(detail).getByText('Ends')).toBeTruthy()
  expect(within(detail).getByText('10.00 EUR refunded, Sync kept until the paid period ended')).toBeTruthy()
  expect(within(detail).getByText('FIC-0001')).toBeTruthy()
  expect(within(detail).getByText('Paid')).toBeTruthy()
})

test('the panel says when Stripe could not list the invoices and hides when billing is off', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [person('user-test', 'tester@example.invalid')], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: person('user-test', 'tester@example.invalid') }
    if (path === '/v1/admin/users/user-test/billing') return { billing: { ...facts, invoices: [], invoicesUnavailable: true } }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Users' }))
  await fireEvent.click(await screen.findByText('tester@example.invalid'))
  expect(await screen.findByText('Stripe could not be reached, so the invoices are not shown.')).toBeTruthy()
  cleanup()
  api.request.mockReset()
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [person('user-test', 'tester@example.invalid')], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: person('user-test', 'tester@example.invalid') }
    return {}
  }, false)
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Users' }))
  await fireEvent.click(await screen.findByText('tester@example.invalid'))
  await screen.findByRole('heading', { level: 3, name: 'Sync licences' })
  expect(screen.queryByRole('heading', { level: 3, name: 'Billing' })).toBeNull()
  expect(api.request).not.toHaveBeenCalledWith('/v1/admin/users/user-test/billing')
})

test('a billing ticket from a known account shows the panel, and guest or other tickets do not', async () => {
  for (const [detail, shown] of [
    [ticket({ accountId: 'account-test' }), true],
    [ticket({}), false],
    [ticket({ accountId: 'account-test', category: 'sync' }), false],
  ] as const) {
    mockApp((path) => {
      if (path.startsWith('/v1/admin/support?')) return { tickets: [detail], total: 1 }
      if (path === '/v1/admin/support/ticket-test') return { ticket: detail }
      if (path === '/v1/admin/users/account-test/billing') return { billing: facts }
      return {}
    })
    render(App)
    await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
    await fireEvent.click(await screen.findByText('Charged twice'))
    await screen.findByText('I was charged twice.')
    if (shown) {
      expect(await screen.findByRole('heading', { level: 3, name: 'Billing for this account' })).toBeTruthy()
      expect(await screen.findByText('FIC-0001')).toBeTruthy()
    } else {
      expect(screen.queryByRole('heading', { level: 3, name: 'Billing for this account' })).toBeNull()
    }
    cleanup()
    api.request.mockReset()
  }
})

test('a late answer for the previous user never shows under the next one', async () => {
  let releaseFirst: (value: unknown) => void = () => {}
  mockApp((path) => {
    if (path.startsWith('/v1/admin/users?')) return { users: [person('user-one', 'one@example.invalid'), person('user-two', 'two@example.invalid')], total: 2 }
    if (path === '/v1/admin/users/user-one') return { user: person('user-one', 'one@example.invalid') }
    if (path === '/v1/admin/users/user-two') return { user: person('user-two', 'two@example.invalid') }
    if (path === '/v1/admin/users/user-one/billing') return new Promise((resolve) => { releaseFirst = resolve })
    if (path === '/v1/admin/users/user-two/billing') return { billing: { ...facts, invoices: [], plan: { state: 'none', cancelAtPeriodEnd: false } } }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Users' }))
  await fireEvent.click(await screen.findByText('one@example.invalid'))
  await screen.findByText('Loading billing…')
  await fireEvent.click(screen.getByText('two@example.invalid'))
  expect(await screen.findByText('No plan')).toBeTruthy()
  releaseFirst({ billing: facts })
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByText('FIC-0001')).toBeNull()
  expect(screen.getByText('No plan')).toBeTruthy()
})
