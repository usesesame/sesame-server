import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, Permission, Role, User } from '../src/lib/types'
import { formatMinorAmount } from '../src/lib/labels'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

function admin(role: Role, permissions: Permission[]): AdminAccount {
  return { id: `admin-${role}`, email: `${role}@example.invalid`, role, mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', permissions }
}

const person: User = { id: 'user-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: false, createdAt: '2026-08-01T00:00:00Z', sessionCount: 0, deviceCount: 0, sessions: [], devices: [], licences: [] }

const preview = { payment: { invoiceId: 'in_fictional0001', status: 'paid', amountMinor: 1000, refundableMinor: 1000, currency: 'eur', paidAt: '2026-11-02T10:00:00Z', disputed: false, alreadyRefunded: false, refundablePayments: 1 }, periodEnd: '2027-11-02T10:00:00Z', withdrawn: false, canKeepSync: true }

function mockApp(me: AdminAccount, billing = true, payment: Record<string, unknown> = {}, extra: Record<string, unknown> = {}) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/users/user-test/billing/refund') return { ...preview, ...extra, payment: { ...preview.payment, ...payment } }
    if (path === '/v1/admin/auth/me') return { admin: me, deploymentProfile: 'project', billing }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path.startsWith('/v1/admin/users?')) return { users: [person], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: person }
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

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
})

test('a refund needs a reason from the list, offers both choices and sends the ones picked', async () => {
  mockApp(admin('billing', ['users:read', 'licences:write']))
  api.mutate.mockResolvedValue({ refund: { action: 'refund_end', amountMinor: 1000, currency: 'eur', alreadyRefunded: false, refundPending: false } })
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
  const confirm = await within(detail).findByRole('button', { name: 'Refund payment' }) as HTMLButtonElement
  expect(within(detail).getByText(/10\.00 EUR paid/)).toBeTruthy()
  expect(confirm.disabled).toBe(true)
  expect(within(detail).getAllByRole('radio').some((radio) => (radio as HTMLInputElement).checked)).toBe(false)
  const reason = within(detail).getByLabelText('Reason, shown only to staff') as HTMLSelectElement
  expect(reason.tagName).toBe('SELECT')
  expect(Array.from(reason.options).filter((option) => !option.disabled).map((option) => option.value)).toEqual(['withdrawal_by_message', 'service_problem', 'charged_in_error', 'goodwill'])
  await fireEvent.click(within(detail).getByRole('radio', { name: 'End the plan now' }))
  expect(confirm.disabled).toBe(true)
  await fireEvent.change(reason, { target: { value: 'charged_in_error' } })
  expect(confirm.disabled).toBe(false)
  await fireEvent.click(confirm)
  await waitFor(() => expect(api.mutate).toHaveBeenCalledWith('/v1/admin/users/user-test/billing/refund', 'POST', { action: 'refund_end', reason: 'charged_in_error', invoiceId: 'in_fictional0001' }))
  expect(await screen.findByText('Refunded 10.00 EUR. The plan ends when Stripe confirms the cancel.')).toBeTruthy()
})

test('a second click and a refund still waiting on Stripe each say so', async () => {
  mockApp(admin('super', ['users:read', 'licences:write']))
  const detail = await openUser()
  for (const [answer, sentence] of [
    [{ action: 'refund_end', amountMinor: 1000, currency: 'eur', alreadyRefunded: true, refundPending: false }, 'That payment was already refunded, so nothing changed.'],
    [{ action: 'refund_end', amountMinor: 1000, currency: 'eur', alreadyRefunded: false, refundPending: true }, 'The refund of 10.00 EUR is recorded, and Sesame keeps asking Stripe until it goes through. The plan ends when Stripe confirms the cancel.'],
    [{ action: 'refund_end', amountMinor: 1000, currency: 'eur', alreadyRefunded: true, refundPending: true }, 'That payment is already being refunded, so nothing changed.'],
  ] as const) {
    api.mutate.mockResolvedValueOnce({ refund: answer })
    const refund = within(detail).getByRole<HTMLButtonElement>('button', { name: 'Refund the latest payment' })
    await waitFor(() => expect(refund.disabled).toBe(false))
    await fireEvent.click(refund)
    await fireEvent.click(await within(detail).findByRole('radio', { name: 'End the plan now' }))
    await fireEvent.change(within(detail).getByLabelText('Reason, shown only to staff'), { target: { value: 'goodwill' } })
    await fireEvent.click(within(detail).getByRole('button', { name: 'Refund payment' }))
    expect(await screen.findByText(sentence)).toBeTruthy()
  }
})

test('the refund is hidden without licences:write or when billing is off', async () => {
  for (const [me, billing] of [[admin('support', ['users:read', 'users:manage']), true], [admin('billing', ['users:read', 'licences:write']), false]] as const) {
    mockApp(me, billing)
    const detail = await openUser()
    expect(within(detail).queryByRole('button', { name: 'Refund the latest payment' })).toBeNull()
    cleanup()
  }
})

test('minor amounts are shown without rounding', () => {
  expect(formatMinorAmount(1000, 'eur')).toBe('10.00 EUR')
  expect(formatMinorAmount(5, 'eur')).toBe('0.05 EUR')
  expect(formatMinorAmount(1000, 'jpy')).toBe('1000 JPY')
  expect(formatMinorAmount(1500, 'kwd')).toBe('1.500 KWD')
})

test('a payment that cannot be refunded says why and offers no confirmation', async () => {
  for (const [payment, sentence] of [
    [{ alreadyRefunded: true }, 'This payment was already refunded from the console.'],
    [{ disputed: true }, 'This payment is disputed, so it is returned through the dispute.'],
    [{ refundableMinor: 0 }, 'Stripe shows this payment as refunded already.'],
    [{ refundablePayments: 0 }, 'The latest invoice has no payment Stripe can refund.'],
    [{ refundablePayments: 2 }, 'This invoice was paid in more than one part, so refund it in the Stripe dashboard.'],
  ] as const) {
    mockApp(admin('billing', ['users:read', 'licences:write']), true, payment)
    const detail = await openUser()
    await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
    expect(await within(detail).findByText(sentence)).toBeTruthy()
    expect(within(detail).queryByRole('button', { name: 'Refund payment' })).toBeNull()
    cleanup()
  }
})

test('a partly refunded payment names what is left', async () => {
  mockApp(admin('billing', ['users:read', 'licences:write']), true, { refundableMinor: 600 })
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
  expect(await within(detail).findByText(/of which 6\.00 EUR is left to refund/)).toBeTruthy()
})

test('a withdrawn purchase offers no refund, and an ended period offers no keep', async () => {
  mockApp(admin('billing', ['users:read', 'licences:write']), true, {}, { withdrawn: true })
  let detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
  expect(await within(detail).findByText('The person withdrew from this purchase, and the withdrawal refunds every payment.')).toBeTruthy()
  expect(within(detail).queryByRole('button', { name: 'Refund payment' })).toBeNull()
  cleanup()
  mockApp(admin('billing', ['users:read', 'licences:write']), true, {}, { canKeepSync: false })
  detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
  const keep = await within(detail).findByRole('radio', { name: 'Keep Sync is not possible, because the paid period has no end in the future' }) as HTMLInputElement
  expect(keep.disabled).toBe(true)
})

test('a licence kept by a refund is labelled as such', async () => {
  mockApp(admin('billing', ['users:read', 'licences:write']))
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin('billing', ['users:read', 'licences:write']), deploymentProfile: 'project', billing: true }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path.startsWith('/v1/admin/users?')) return { users: [person], total: 1 }
    if (path === '/v1/admin/users/user-test') return { user: { ...person, licences: [{ id: 'licence-refund', product: 'sync', source: 'refund', status: 'active', issuedAt: '2026-11-20T00:00:00Z', expiresAt: '2027-11-02T10:00:00Z' }] } }
    return {}
  })
  const detail = await openUser()
  expect(within(detail).getByText('Kept after a refund')).toBeTruthy()
  expect(within(detail).getByRole('button', { name: 'End Sync' })).toBeTruthy()
})

test('a payment that changed while the form was open is loaded again and the error stays in view', async () => {
  const { APIError } = await import('../src/lib/api')
  mockApp(admin('billing', ['users:read', 'licences:write']))
  api.mutate.mockRejectedValue(new APIError('The latest payment is no longer the one shown, so nothing was refunded. Reload and check the payment again.', 409, 'refund_payment_changed'))
  const detail = await openUser()
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund the latest payment' }))
  await fireEvent.click(await within(detail).findByRole('radio', { name: 'End the plan now' }))
  await fireEvent.change(within(detail).getByLabelText('Reason, shown only to staff'), { target: { value: 'goodwill' } })
  await fireEvent.click(within(detail).getByRole('button', { name: 'Refund payment' }))
  expect(await screen.findByText('The latest payment is no longer the one shown, so nothing was refunded. Reload and check the payment again.')).toBeTruthy()
  await waitFor(() => expect(api.request.mock.calls.filter(([path]) => path === '/v1/admin/users/user-test/billing/refund')).toHaveLength(2))
})
