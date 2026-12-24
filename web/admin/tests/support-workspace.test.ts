import { deferred } from './deferred'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, EmailDeliveryReason, SavedReply, TicketDetail, TicketSummary } from '../src/lib/types'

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
    permissions: ['support:read', 'support:manage'],
    ...overrides,
  }
}

function ticketSummary(overrides: Partial<TicketSummary> = {}): TicketSummary {
  return {
    id: 'ticket-test',
    email: 'tester@example.invalid',
    subject: 'Cannot sign in',
    status: 'open',
    priority: 'normal',
    category: 'account',
    appVersion: '0.1.0-beta.3',
    diagnosticCode: 'UI-7F2A',
    browserIntegration: 'ready',
    requestId: 'req-1234',
    messageCount: 2,
    createdAt: '2026-08-30T09:00:00Z',
    updatedAt: '2026-08-31T10:00:00Z',
    slaDueAt: '2026-08-31T11:00:00Z',
    slaBreached: false,
    ...overrides,
  }
}

function ticketDetail(overrides: Partial<TicketDetail> = {}): TicketDetail {
  return {
    ...ticketSummary(),
    messages: [
      { id: 'message-test', authorRole: 'user', body: 'I cannot sign in after the update.', sentViaEmail: false, createdAt: '2026-08-30T09:00:00Z' },
      { id: 'message-staff', authorRole: 'staff', adminEmail: 'ops@example.invalid', body: 'A fix is on the way.', sentViaEmail: true, emailDeliveryStatus: 'delivered', emailDeliveryReason: 'delivered', createdAt: '2026-08-31T10:30:00Z' },
    ],
    notes: [{ id: 'note-test', adminEmail: 'ops@example.invalid', body: 'Follow up with the import logs.', createdAt: '2026-08-31T10:45:00Z' }],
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

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
  vi.unstubAllGlobals()
})

test('loads the support queue with ticket state', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  expect(await screen.findByText('Cannot sign in')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1')
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support/assignees')
  expect(screen.getByText('tester@example.invalid')).toBeTruthy()
  expect(within(screen.getByRole('table')).getByText('Account & sign-in')).toBeTruthy()
  expect(screen.getByText('2 messages')).toBeTruthy()
  expect(screen.getByText('1 ticket')).toBeTruthy()
  expect(screen.getByText(/^Due /)).toBeTruthy()
})

test('shows on-time and overdue first-response states', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) {
      return {
        tickets: [
          ticketSummary({ id: 'ticket-met', subject: 'Import fails', firstResponseAt: '2026-08-31T10:00:00Z' }),
          ticketSummary({ id: 'ticket-overdue', subject: 'Sync question', slaBreached: true }),
        ],
        total: 2,
      }
    }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  expect(await screen.findByText('On time')).toBeTruthy()
  expect(screen.getByText('Overdue', { selector: 'span' })).toBeTruthy()
  expect(screen.queryByText(/^Due /)).toBeNull()
})

test('opens a ticket and shows the conversation, metadata, and notes', async () => {
  const detail = ticketDetail({
    accountId: 'account-test',
    linkedDevices: [{ id: 'device-test', name: 'Office PC', connectedAt: '2026-08-01T00:00:00Z', expiresAt: '2026-09-01T00:00:00Z' }],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: detail }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(await screen.findByText('I cannot sign in after the update.')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support/ticket-test')
  expect(screen.getByText('Linked desktop: Office PC')).toBeTruthy()
  expect(screen.getByText('A fix is on the way.')).toBeTruthy()
  expect(screen.getByText(/email delivered/)).toBeTruthy()
  expect(screen.getByText('Follow up with the import logs.')).toBeTruthy()
})

test('labels a guest request without an account', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(await screen.findByText('Guest request')).toBeTruthy()
})

test('names a signed-in requester without email by username and still offers a portal reply', async () => {
  const named = { email: '', accountUsername: 'ada', accountId: 'account-named' }
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary(named)], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail(named) }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  expect(await screen.findByRole('button', { name: 'Open ticket Cannot sign in from ada' })).toBeTruthy()
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  const requester = (await screen.findByText('Requester')).nextElementSibling as HTMLElement
  expect(screen.getByText('Customer')).toBeTruthy()
  expect(within(requester).getByText('ada')).toBeTruthy()
  expect(within(requester).getByText('no email')).toBeTruthy()
  expect(within(requester).queryByText('anonymous')).toBeNull()
  expect(screen.getByLabelText('Reply to user')).toBeTruthy()
  expect(screen.queryByText(/No contact address/)).toBeNull()
})

test('posts a staff reply and keeps the returned ticket', async () => {
  const replied = ticketDetail({
    status: 'waiting',
    messages: [
      ...ticketDetail().messages,
      { id: 'message-reply', authorRole: 'staff', adminEmail: 'ops@example.invalid', body: 'A fix is on the way.', sentViaEmail: false, createdAt: '2026-08-31T11:00:00Z' },
    ],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: replied }
    return {}
  })
  api.mutate.mockResolvedValue({ ticket: replied })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.input(await screen.findByLabelText('Reply to user'), { target: { value: 'We reset the session for this account.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Post reply' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/reply', 'POST', { body: 'We reset the session for this account.' })
  expect(await screen.findByText('Reply saved.')).toBeTruthy()
  expect(screen.getByRole('status', { name: 'Support status' }).textContent).toBe('Notice: Reply saved.')
  expect((screen.getByLabelText('Reply to user') as HTMLTextAreaElement).value).toBe('')
})

test('adds an internal note', async () => {
  const note = { id: 'note-new', adminEmail: 'ops@example.invalid', body: 'Customer confirmed the fix.', createdAt: '2026-08-31T12:00:00Z' }
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockResolvedValue({ note })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.input(await screen.findByLabelText('Internal note'), { target: { value: 'Customer confirmed the fix.' } })
  await fireEvent.click(screen.getByText(/^Internal notes/))
  await fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/notes', 'POST', { body: 'Customer confirmed the fix.' })
  expect(await screen.findByText('Internal note added.')).toBeTruthy()
  expect(screen.getByText('Customer confirmed the fix.')).toBeTruthy()
})

test('changes ticket status and priority', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockResolvedValue({})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.change(await screen.findByDisplayValue('Open'), { target: { value: 'closed' } })
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/status', 'POST', { status: 'closed' })
  expect(await screen.findByText('Status changed to closed.')).toBeTruthy()
  await fireEvent.change(screen.getByDisplayValue('Normal'), { target: { value: 'urgent' } })
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/priority', 'POST', { priority: 'urgent' })
  expect(await screen.findByText('Priority changed to urgent.')).toBeTruthy()
})

test('assigns a ticket through the assignee list', async () => {
  let assigned: string | undefined
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [{ id: 'admin-support', email: 'support@example.invalid' }] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary({ assignedAdminId: assigned })], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail({ assignedAdminId: assigned }) }
    return {}
  })
  api.mutate.mockImplementation(async (path: string) => {
    if (path.endsWith('/assign')) assigned = 'admin-support'
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  const select = await screen.findByLabelText('Assigned administrator')
  await fireEvent.change(select, { target: { value: 'admin-support' } })
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/assign', 'POST', { adminId: 'admin-support' })
  expect(await screen.findByText('Ticket assigned.')).toBeTruthy()
  expect((screen.getByLabelText('Assigned administrator') as HTMLSelectElement).selectedOptions[0].textContent).toBe('support@example.invalid')
})

test('sends the selected filters to the queue', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.change(screen.getAllByRole('combobox')[0], { target: { value: 'open' } })
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&status=open')
  expect(await screen.findByText('No tickets match these filters.')).toBeTruthy()
})

test('readonly staff can read a ticket without staff controls', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    return {}
  }, { role: 'readonly', permissions: ['support:read'] })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(await screen.findByText('I cannot sign in after the update.')).toBeTruthy()
  expect(screen.queryByLabelText('Reply to user')).toBeNull()
  expect(screen.queryByLabelText('Internal note')).toBeNull()
  expect(screen.queryByLabelText('Assigned administrator')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Post reply' })).toBeNull()
})

test('explains every staff reply delivery reason without the raw outbox status', async () => {
  const reasons: Array<[EmailDeliveryReason, string]> = [
    ['delivered', 'Reply email delivered'],
    ['pending', 'Reply email waiting to send'],
    ['failed', 'Reply email failed'],
    ['guest', 'Guest request, no reply email'],
    ['mail-off', 'Mail is not configured, so no reply email was sent'],
    ['opted-out', 'Reply email turned off by the account'],
    ['not-queued', 'Reply email not queued'],
  ]
  const detail = ticketDetail({
    messages: [
      { id: 'message-user', authorRole: 'user', body: 'I cannot sign in after the update.', sentViaEmail: false, createdAt: '2026-08-30T09:00:00Z' },
      ...reasons.map(([reason]) => ({
        id: `message-${reason}`, authorRole: 'staff' as const, adminEmail: 'ops@example.invalid',
        body: `Fictional reply for ${reason}.`, sentViaEmail: true, emailDeliveryReason: reason, createdAt: '2026-08-31T10:30:00Z',
      })),
    ],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: detail }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  for (const [, label] of reasons) {
    expect(await screen.findByText(new RegExp(label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')))).toBeTruthy()
  }
  for (const status of ['delivered', 'pending', 'processing', 'failed']) {
    expect(screen.queryByText(new RegExp(`· email ${status}\\b`))).toBeNull()
  }
})

test('shows mail and staff notification state in the ticket header', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail(), mail: { deliveryConfigured: false, staffNotifyConfigured: true } }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(await screen.findByText('Email is off. No guest link will be sent.')).toBeTruthy()
  const details = screen.getByText('Ticket details').closest('details')!
  expect(details.open).toBe(false)
  await fireEvent.click(screen.getByText('Ticket details'))
  expect(screen.getByText('Receipt emails').nextElementSibling?.textContent).toBe('Off')
  expect(screen.getByText('Staff alerts').nextElementSibling?.textContent).toBe('Off')
})

test('gives ticket rows button semantics and activates them from the keyboard', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  const row = await screen.findByRole('button', { name: 'Open ticket Cannot sign in from tester@example.invalid' })
  expect(row.getAttribute('tabindex')).toBe('0')
  const detailRequests = () => api.request.mock.calls.filter(([path]) => path === '/v1/admin/support/ticket-test').length
  await fireEvent.keyDown(row, { key: 'Enter' })
  expect(detailRequests()).toBe(1)
  expect(await screen.findByText('I cannot sign in after the update.')).toBeTruthy()
  expect(document.activeElement?.textContent).toBe('Cannot sign in')
  await fireEvent.click(screen.getByRole('button', { name: 'Back to queue' }))
  expect(document.activeElement).toBe(row)
  await fireEvent.keyDown(screen.getByRole('button', { name: 'Open ticket Cannot sign in from tester@example.invalid' }), { key: ' ' })
  expect(detailRequests()).toBe(2)
  expect(await screen.findByText('I cannot sign in after the update.')).toBeTruthy()
})

test('announces ticket loading and loaded states to assistive technology', async () => {
  let resolveDetail: (value: unknown) => void = () => undefined
  const detailPromise = new Promise((resolve) => { resolveDetail = resolve })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return detailPromise
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(screen.getByRole('status', { name: 'Support status' }).textContent).toBe('Loading ticket details.')
  resolveDetail({ ticket: ticketDetail() })
  expect(await screen.findByText('I cannot sign in after the update.')).toBeTruthy()
  expect(screen.getByRole('status', { name: 'Support status' }).textContent).toBe('Ticket details loaded.')
})

test('shows the queue failure to the operator and announces it', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) throw new APIError('The support queue is unavailable.', 503)
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  expect((await screen.findByRole('alert')).textContent).toContain('The support queue is unavailable.')
  expect(screen.getByRole('status', { name: 'Support status' }).textContent).toBe('Error: The support queue is unavailable.')
  expect(screen.queryByText('No tickets yet.')).toBeNull()
  expect(screen.queryByText('0 tickets')).toBeNull()
})

test('shows the request age derived from the created timestamp', async () => {
  const hoursAgo = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString()
  const daysAgo = new Date(Date.now() - 5 * 24 * 60 * 60 * 1000).toISOString()
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) {
      return {
        tickets: [
          ticketSummary({ id: 'ticket-hours', subject: 'Recent request', createdAt: hoursAgo }),
          ticketSummary({ id: 'ticket-days', subject: 'Older request', createdAt: daysAgo }),
        ],
        total: 2,
      }
    }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  const rows = await screen.findAllByRole('button', { name: /^Open ticket/ })
  expect(within(rows[0]).getByText('3h')).toBeTruthy()
  expect(within(rows[1]).getByText('5d')).toBeTruthy()
})

test('inserts a saved reply into the reply composer', async () => {
  const savedReply: SavedReply = {
    id: 'saved-1',
    title: 'Password reset guidance',
    body: 'Open Security settings and use your recovery kit. Support cannot reset a vault.',
    createdAt: '2026-08-01T00:00:00Z',
    updatedAt: '2026-08-01T00:00:00Z',
  }
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail() }
    if (path === '/v1/admin/saved-replies') return { savedReplies: [savedReply] }
    return {}
  })
  api.mutate.mockResolvedValue({ ticket: ticketDetail() })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  const picker = await screen.findByLabelText('Insert a saved reply')
  await fireEvent.change(picker, { target: { value: 'saved-1' } })
  expect((screen.getByLabelText('Reply to user') as HTMLTextAreaElement).value).toBe('Open Security settings and use your recovery kit. Support cannot reset a vault.')
  await fireEvent.click(screen.getByRole('button', { name: 'Post reply' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-test/reply', 'POST', { body: 'Open Security settings and use your recovery kit. Support cannot reset a vault.' })
})

test('creates, edits, and deletes saved replies', async () => {
  let replies: SavedReply[] = []
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    if (path === '/v1/admin/saved-replies') return { savedReplies: replies }
    return {}
  })
  api.mutate.mockImplementation(async (path: string, method: string, body?: { title: string; body: string }) => {
    if (path === '/v1/admin/saved-replies' && method === 'POST') {
      replies = [{ id: 'saved-new', title: body!.title, body: body!.body, createdAt: '2026-09-01T00:00:00Z', updatedAt: '2026-09-01T00:00:00Z' }]
    }
    if (path === '/v1/admin/saved-replies/saved-new' && method === 'PATCH') {
      replies = [{ ...replies[0], title: body!.title, body: body!.body }]
    }
    if (path === '/v1/admin/saved-replies/saved-new' && method === 'DELETE') replies = []
    return {}
  })
  const confirmMock = vi.fn(() => true)
  vi.stubGlobal('confirm', confirmMock)
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  expect(screen.queryByLabelText('Saved reply title')).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Saved replies' }))
  await fireEvent.input(screen.getByLabelText('Saved reply title'), { target: { value: 'Refund policy' } })
  await fireEvent.input(screen.getByLabelText('Saved reply body'), { target: { value: 'Refunds follow the published policy.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Create saved reply' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/saved-replies', 'POST', { title: 'Refund policy', body: 'Refunds follow the published policy.' })
  expect(await screen.findByText('Saved reply created.')).toBeTruthy()
  expect(await screen.findByText('Refund policy')).toBeTruthy()

  await fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
  expect((screen.getByLabelText('Saved reply title') as HTMLInputElement).value).toBe('Refund policy')
  await fireEvent.input(screen.getByLabelText('Saved reply title'), { target: { value: 'Refund policy (updated)' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/saved-replies/saved-new', 'PATCH', { title: 'Refund policy (updated)', body: 'Refunds follow the published policy.' })
  expect(await screen.findByText('Saved reply updated.')).toBeTruthy()

  await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  expect(api.mutate).not.toHaveBeenCalledWith('/v1/admin/saved-replies/saved-new', 'DELETE')
  expect(screen.getByText('Delete the saved reply "Refund policy (updated)"? Staff can no longer insert it into a reply.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('button', { name: 'Delete saved reply' })).toBeNull()
  expect(api.mutate).not.toHaveBeenCalledWith('/v1/admin/saved-replies/saved-new', 'DELETE')
  await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Delete saved reply' }))
  expect(confirmMock).not.toHaveBeenCalled()
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/saved-replies/saved-new', 'DELETE')
  expect(await screen.findByText('Saved reply deleted.')).toBeTruthy()
  expect(await screen.findByText('No saved replies yet.')).toBeTruthy()
})

test('handles anonymous abuse reports without a reply box and records abuse decisions', async () => {
  const anonymousTicket = ticketDetail({
    id: 'ticket-anon',
    email: '',
    subject: 'Abuse report: Child sexual abuse material',
    category: 'abuse',
    priority: 'urgent',
    messages: [{ id: 'msg-1', authorRole: 'user', body: 'Reported address: bad@mail.example.invalid', sentViaEmail: false, createdAt: '2026-09-01T00:00:00Z' }],
    notes: [],
  })
  const namedTicket = ticketDetail({
    id: 'ticket-named-abuse',
    email: 'reporter@example.invalid',
    subject: 'Abuse report: Phishing',
    category: 'abuse',
    priority: 'high',
    messages: [{ id: 'msg-2', authorRole: 'user', body: 'Reported address: bad@mail.example.invalid', sentViaEmail: false, createdAt: '2026-09-01T00:00:00Z' }],
    notes: [],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [anonymousTicket, namedTicket], total: 2 }
    if (path === '/v1/admin/support/ticket-anon') return { ticket: anonymousTicket }
    if (path === '/v1/admin/support/ticket-named-abuse') return { ticket: namedTicket }
    return {}
  })
  api.mutate.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/support/ticket-anon/decision') {
      return {
        ticket: {
          ...anonymousTicket,
          abuseDecisionOutcome: 'referred',
          abuseDecidedAt: '2026-09-02T00:00:00Z',
          messages: [
            ...anonymousTicket.messages,
            { id: 'msg-dec', authorRole: 'staff', adminEmail: 'ops@example.invalid', body: 'Decision recorded', sentViaEmail: false, emailDeliveryReason: 'anonymous', createdAt: '2026-09-02T00:00:00Z' },
          ],
        },
        emailSent: false,
      }
    }
    if (path === '/v1/admin/support/ticket-named-abuse/decision') return { ticket: { ...namedTicket, abuseDecisionOutcome: 'action_taken', abuseDecidedAt: '2026-09-02T00:00:00Z' }, emailSent: true }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: /Abuse report: Child sexual abuse material from Anonymous/ }))
  expect(await screen.findByText(/No contact address/)).toBeTruthy()
  expect(screen.getByText('Anonymous report')).toBeTruthy()
  expect(screen.queryByText('Guest request')).toBeNull()
  expect(screen.queryByLabelText('Reply to user')).toBeNull()
  await fireEvent.change(screen.getByLabelText('Abuse decision outcome'), { target: { value: 'referred' } })
  await fireEvent.input(screen.getByLabelText('Decision explanation'), { target: { value: 'Referred to the Lithuanian Police under Article 18.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Record decision' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-anon/decision', 'POST', {
    outcome: 'referred',
    summary: 'Referred to the Lithuanian Police under Article 18.',
  })
  expect(await screen.findByText('Decision saved.')).toBeTruthy()
  expect(screen.getByText(/Anonymous report, no email/)).toBeTruthy()
  expect(screen.getByText(/Decision recorded: Referred to authorities/)).toBeTruthy()
  expect(screen.queryByLabelText('Abuse decision outcome')).toBeNull()

  await fireEvent.click(screen.getByRole('button', { name: /Abuse report: Phishing from reporter@example\.invalid/ }))
  await fireEvent.change(await screen.findByLabelText('Abuse decision outcome'), { target: { value: 'action_taken' } })
  await fireEvent.input(screen.getByLabelText('Decision explanation'), { target: { value: 'Paused outgoing mail on the reported account.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send decision' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-named-abuse/decision', 'POST', {
    outcome: 'action_taken',
    summary: 'Paused outgoing mail on the reported account.',
  })
  expect(await screen.findByText('Decision saved. Email queued.')).toBeTruthy()
})

test('shows a recorded abuse decision even when the ticket is closed', async () => {
  const closedAbuse = ticketDetail({
    id: 'ticket-closed-abuse',
    email: 'reporter@example.invalid',
    subject: 'Abuse report: Phishing',
    category: 'abuse',
    status: 'closed',
    abuseDecisionOutcome: 'action_taken',
    abuseDecidedAt: '2026-09-02T00:00:00Z',
    messages: [],
    notes: [],
  })
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [closedAbuse], total: 1 }
    if (path === '/v1/admin/support/ticket-closed-abuse') return { ticket: closedAbuse }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: /Abuse report: Phishing from reporter@example\.invalid/ }))
  expect(await screen.findByText(/Decision recorded: Action taken/)).toBeTruthy()
  expect(screen.queryByLabelText('Abuse decision outcome')).toBeNull()
})

test('filters by abuse category on page one and ignores a delayed page from the previous category', async () => {
  let finish!: (value: unknown) => void
  const delayed = new Promise((resolve) => { finish = resolve })
  const report = ticketDetail({ subject: 'Abuse report: Spam', category: 'abuse' })
  mockApp((path) => {
    if (path === '/v1/admin/support/ticket-test') return { ticket: report }
    if (path.includes('page=2')) return delayed
    if (path.includes('category=abuse')) return { tickets: [report], total: 1 }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 110 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Next' }))
  await fireEvent.change(screen.getByLabelText('Filter by category'), { target: { value: 'abuse' } })
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&category=abuse')
  await screen.findByText(report.subject)
  finish({ tickets: [ticketSummary()], total: 110 })
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.queryByText('Cannot sign in')).toBeNull()
  await fireEvent.click(screen.getByText(report.subject))
  expect(await screen.findByText('Awaiting decision')).toBeTruthy()
  expect(screen.getByText(/Guests get a link/)).toBeTruthy()
  expect(screen.getByText('Guest')).toBeTruthy()
  expect(screen.getByText('Staff')).toBeTruthy()
})

function openReports(delayedPath = '', delayed?: Promise<unknown>) {
  const first = ticketDetail({ id: 'case-a', subject: 'First report', category: 'abuse', diagnosticReportCode: 'FIRST' })
  const second = ticketDetail({ id: 'case-b', subject: 'Second report', category: 'abuse', diagnosticReportCode: 'SECOND' })
  mockApp((path) => {
    if (path === delayedPath) return delayed
    if (path.startsWith('/v1/admin/support?')) return { tickets: [first, second], total: 2 }
    if (path === '/v1/admin/support/case-a') return { ticket: first }
    if (path === '/v1/admin/support/case-b') return { ticket: second }
    if (path.startsWith('/v1/admin/diagnostics/')) return { report: { reportCode: path.split('/').pop(), events: [], tiedBy: 'none' } }
    return {}
  }, { permissions: ['support:read', 'support:manage', 'diagnostics:read'] })
  render(App)
  return first
}

test('keeps unsent replies, notes and decisions with their report and clears selection when filtering', async () => {
  openReports()
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('First report'))
  const fields = ['Reply to user', 'Internal note', 'Decision explanation']
  for (const field of fields) await fireEvent.input(await screen.findByLabelText(field), { target: { value: 'Draft for the first report' } })
  await fireEvent.click(screen.getByText('Second report'))
  await screen.findByRole('heading', { name: 'Second report' })
  for (const field of fields) expect((screen.getByLabelText(field) as HTMLTextAreaElement).value).toBe('')
  await fireEvent.click(screen.getByText('First report'))
  await screen.findByRole('heading', { name: 'First report' })
  for (const field of fields) expect((screen.getByLabelText(field) as HTMLTextAreaElement).value).toBe('Draft for the first report')
  await fireEvent.change(screen.getByLabelText('Filter by category'), { target: { value: 'abuse' } })
  expect(screen.queryByLabelText('Reply to user')).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('First report'))
  expect((await screen.findByLabelText('Reply to user') as HTMLTextAreaElement).value).toBe('')
})

test.each(['detail', 'diagnostics', 'note', 'reply', 'decision'])('ignores a late %s from a different report', async (action) => {
  let finish!: (value: unknown) => void
  const delayed = new Promise((resolve) => { finish = resolve })
  const first = openReports(action === 'detail' ? '/v1/admin/support/case-a' : action === 'diagnostics' ? '/v1/admin/diagnostics/FIRST' : '', delayed)
  api.mutate.mockReturnValue(delayed)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('First report'))
  if (action !== 'detail') await screen.findByRole('heading', { name: 'First report' })
  if (action === 'note' || action === 'reply' || action === 'decision') {
    if (action === 'decision') await fireEvent.change(screen.getByLabelText('Abuse decision outcome'), { target: { value: 'no_action' } })
    const label = { note: 'Internal note', reply: 'Reply to user', decision: 'Decision explanation' }[action]
    await fireEvent.input(screen.getByLabelText(label), { target: { value: 'Text for the first report' } })
    if (action === 'note') await fireEvent.click(screen.getByText(/^Internal notes/))
    await fireEvent.click(screen.getByRole('button', { name: { note: 'Add note', reply: 'Post reply', decision: 'Send decision' }[action] }))
    expect(api.mutate).toHaveBeenCalledTimes(1)
  }
  await fireEvent.click(screen.getByText('Second report'))
  await screen.findByText('SECOND')
  finish({ ticket: first, note: { id: 'late', body: 'Note for the first report' }, report: { reportCode: 'FIRST', events: [], tiedBy: 'none' } })
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByRole('heading', { name: 'Second report' })).toBeTruthy()
  expect(screen.getByText('SECOND')).toBeTruthy()
  expect(screen.queryByText('Note for the first report')).toBeNull()
})

test.each(['notes', 'decision', 'reply'])('a slow refresh cannot undo a successful %s request on the same report', async (action) => {
  const report = ticketDetail({ category: 'abuse' })
  const note = { id: 'new-note', body: 'Saved note' }
  const reply = { ...report.messages[1], id: 'new-reply', body: 'Saved reply' }
  let finish!: (value: unknown) => void
  const delayed = new Promise((resolve) => { finish = resolve })
  let reads = 0
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [report], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return ++reads === 1 ? { ticket: report } : delayed
    return {}
  })
  api.mutate.mockResolvedValue({
    ticket: { ...report, messages: [...report.messages, reply], abuseDecisionOutcome: action === 'decision' ? 'no_action' : undefined },
    note, emailSent: true,
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  const row = await screen.findByRole('button', { name: /Open ticket Cannot sign in/ })
  await fireEvent.click(row)
  await screen.findByText('Awaiting decision')
  await fireEvent.click(row)
  expect(reads).toBe(2)
  const decision = action === 'decision'
  if (decision) await fireEvent.change(screen.getByLabelText('Abuse decision outcome'), { target: { value: 'no_action' } })
  await fireEvent.input(screen.getByLabelText(decision ? 'Decision explanation' : action === 'reply' ? 'Reply to user' : 'Internal note'), { target: { value: 'Fictional report response' } })
  if (action === 'notes') await fireEvent.click(screen.getByText(/^Internal notes/))
  await fireEvent.click(screen.getByRole('button', { name: decision ? 'Send decision' : action === 'reply' ? 'Post reply' : 'Add note' }))
  const text = decision ? /Decision recorded: No action/ : action === 'reply' ? 'Saved reply' : 'Saved note'
  await screen.findByText(text)
  finish({ ticket: report })
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByText(text)).toBeTruthy()
})

test.each([true, false])('keeps one copy of a note on reopening, with detail returned before the note response: %s', async (detailFirst) => {
  const report = ticketDetail()
  const note = { id: 'new-note', body: 'Saved exactly once' }
  const updated = { ticket: { ...report, notes: [note] } }
  let finishNote!: (value: unknown) => void
  let finishRead!: (value: unknown) => void
  const delayed = new Promise((resolve) => { finishRead = resolve })
  let reads = 0
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [report], total: 1 }
    if (path === '/v1/admin/support/ticket-test') {
      reads++
      if (reads === 1) return { ticket: report }
      if (reads === 2 && !detailFirst) return delayed
      return updated
    }
    return {}
  })
  api.mutate.mockReturnValue(new Promise((resolve) => { finishNote = resolve }))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.input(await screen.findByLabelText('Internal note'), { target: { value: note.body } })
  await fireEvent.click(screen.getByText(/^Internal notes/))
  await fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Back to queue' }))
  await fireEvent.click(screen.getByText('Cannot sign in'))
  if (detailFirst) await screen.findByText(note.body)
  finishNote({ note })
  await new Promise((resolve) => setTimeout(resolve, 0))
  finishRead({ ticket: report })
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getAllByText(note.body)).toHaveLength(1)
})

test('serializes a pending note and a close on the same ticket through the refresh', async () => {
  let closed = false
  let finishNote!: (value: unknown) => void
  let finishRead!: (value: unknown) => void
  const note = { id: 'one', body: 'Ready to close', adminEmail: 'ops@example.invalid', createdAt: '2026-08-31T10:45:00Z' }
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary({ status: closed ? 'closed' : 'open' })], total: 1 }
    if (path.endsWith('/ticket-test')) return closed ? new Promise((resolve) => { finishRead = resolve }) : { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockImplementation(async (path: string) => {
    if (path.endsWith('/notes')) return new Promise((resolve) => { finishNote = resolve })
    closed = true
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.click(await screen.findByText(/^Internal notes/))
  await fireEvent.input(await screen.findByLabelText('Internal note'), { target: { value: note.body } })
  await fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  for (const label of ['Ticket status', 'Ticket priority', 'Assigned administrator']) expect((screen.getByLabelText(label) as HTMLSelectElement).disabled).toBe(true)
  await fireEvent.change(screen.getByLabelText('Ticket status'), { target: { value: 'closed' } })
  expect(api.mutate).toHaveBeenCalledTimes(1)
  finishNote({ note })
  await screen.findByText('Internal note added.')
  await fireEvent.change(screen.getByLabelText('Ticket status'), { target: { value: 'closed' } })
  expect(api.mutate).toHaveBeenCalledTimes(2)
  expect((screen.getByLabelText('Internal note') as HTMLTextAreaElement).disabled).toBe(true)
  finishRead({ ticket: ticketDetail({ status: 'closed', notes: [note] }) })
  await screen.findByText('Status changed to closed.')
  expect(screen.queryByLabelText('Reply to user')).toBeNull()
  expect(screen.getAllByText(note.body)).toHaveLength(1)
  expect((screen.getByLabelText('Internal note') as HTMLTextAreaElement).disabled).toBe(false)
})

test('keeps a failed refresh visible after a successful close and discards stale actions', async () => {
  let closed = false
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary({ status: closed ? 'closed' : 'open' })], total: 1 }
    if (path.endsWith('/ticket-test')) {
      if (closed) throw new APIError('Ticket refresh failed.', 503)
      return { ticket: ticketDetail() }
    }
    return {}
  })
  api.mutate.mockImplementation(async () => { closed = true; return {} })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.change(await screen.findByLabelText('Ticket status'), { target: { value: 'closed' } })
  await screen.findByText('Closed', { selector: 'span' })
  expect(screen.getByRole('alert').textContent).toBe('Ticket refresh failed.')
  expect(screen.queryByLabelText('Reply to user')).toBeNull()
  expect(screen.queryByText('Status changed to closed.')).toBeNull()
})

test('reveals secondary filters and clears every filter in one request', async () => {
  mockApp((path) => path.startsWith('/v1/admin/support?') ? { tickets: [], total: 0 } : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  const filters = screen.getByRole('button', { name: 'Filters' })
  expect(filters.getAttribute('aria-expanded')).toBe('false')
  await fireEvent.click(filters)
  await fireEvent.change(screen.getByLabelText('Filter by category'), { target: { value: 'abuse' } })
  expect(filters.textContent).toContain('1')
  await fireEvent.input(screen.getByLabelText('Search tickets'), { target: { value: 'ada' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
  expect(api.request).toHaveBeenLastCalledWith('/v1/admin/support?size=100&page=1')
  expect((screen.getByLabelText('Search tickets') as HTMLInputElement).value).toBe('')
  expect((screen.getByLabelText('Filter by category') as HTMLSelectElement).value).toBe('')
})

test('inserts saved text at the cursor and keeps a draft that would exceed the limit', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail() }
    if (path.endsWith('/saved-replies')) return { savedReplies: [{ id: 'help', title: 'Help', body: 'See Settings.' }] }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  const editor = await screen.findByLabelText('Reply to user') as HTMLTextAreaElement
  const picker = screen.getByLabelText('Insert a saved reply')
  await fireEvent.input(editor, { target: { value: 'Hi.  Thanks.' } })
  editor.setSelectionRange(4, 4)
  await fireEvent.change(picker, { target: { value: 'help' } })
  expect(editor.value).toBe('Hi. See Settings. Thanks.')
  expect(document.activeElement).toBe(editor)
  expect(editor.selectionStart).toBe(17)
  const long = 'a'.repeat(7999)
  await fireEvent.input(editor, { target: { value: long } })
  await fireEvent.change(picker, { target: { value: 'help' } })
  expect(editor.value).toBe(long)
  expect(screen.getByRole('alert').textContent).toContain('8,000')
  await fireEvent.input(editor, { target: { value: 'Changed' } })
  expect(screen.queryByRole('alert')).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})

test('keeps the assigned administrator visible when the assignee list is unavailable', async () => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail({ assignedAdminId: 'team-one' }) }
    if (path.endsWith('/assignees')) throw new Error('Offline')
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect((await screen.findByLabelText('Assigned administrator') as HTMLSelectElement).value).toBe('team-one')
})

test.each([
  ['Replied late', { firstResponseAt: '2026-08-31T11:00:00.000001Z', firstResponseLate: true }],
  ['Replied late', { firstResponseAt: '2026-08-31T11:00:01Z' }],
  ['On time', { firstResponseAt: '2026-08-31T11:00:00Z' }],
  ['Closed without reply', { status: 'closed' as const }],
] as const)('shows %s in the queue and conversation', async (label, fields) => {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary(fields)], total: 1 }
    if (path === '/v1/admin/support/ticket-test') return { ticket: ticketDetail(fields) }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  expect(await screen.findByText('Ticket details')).toBeTruthy()
  expect(screen.getAllByText(label)).toHaveLength(2)
})

test.each([
  ['Ticket status', 'closed', 'open'],
  ['Ticket priority', 'urgent', 'normal'],
  ['Assigned administrator', 'staff', ''],
])('rejected edits keep the confirmed %s value', async (label, attempted, original) => {
  mockApp((path) => {
    if (path.endsWith('/assignees')) return { assignees: [{ id: 'staff', email: 'staff@example.invalid' }] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 1 }
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockRejectedValue(new Error('Update declined.'))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.change(await screen.findByLabelText(label), { target: { value: attempted } })
  await screen.findByText('Update declined.')
  expect((screen.getByLabelText(label) as HTMLSelectElement).value).toBe(original)
})

test.each(['status', 'reply'])('refreshes the queue when a delayed %s succeeds after leaving detail', async (action) => {
  let saved = false
  const pending = deferred()
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) return saved ? { tickets: [], total: 0 } : { tickets: [ticketSummary()], total: 1 }
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockReturnValue(pending.promise)
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.change(await screen.findByLabelText('Filter by status'), { target: { value: 'open' } })
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  if (action === 'status') await fireEvent.change(await screen.findByLabelText('Ticket status'), { target: { value: 'closed' } })
  else {
    await fireEvent.input(await screen.findByLabelText('Reply to user'), { target: { value: 'Example' } })
    await fireEvent.click(screen.getByRole('button', { name: 'Post reply' }))
  }
  await fireEvent.click(screen.getByRole('button', { name: 'Back to queue' }))
  saved = true
  pending.resolve({ ticket: ticketDetail({ status: 'waiting' }) })
  await screen.findByText('0 tickets')
  expect(screen.queryByText('Cannot sign in')).toBeNull()
  expect(screen.queryByLabelText('Ticket status')).toBeNull()
})

test('failed pagination keeps the rows with their original page', async () => {
  mockApp((path) => {
    if (path.includes('page=2')) throw new Error('Page unavailable.')
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary()], total: 101 }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Next' }))
  await screen.findByText('Page unavailable.')
  expect(screen.getByText(/page 1 of 2/)).toBeTruthy()
  expect(screen.getByText('Cannot sign in')).toBeTruthy()
})

test('closing the last active ticket on page two reloads the remaining page', async () => {
  let closed = false
  mockApp((path) => {
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail({ status: closed ? 'closed' : 'open' }) }
    if (path.includes('page=2')) return { tickets: closed ? [] : [ticketSummary()], total: closed ? 100 : 101 }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [ticketSummary({ id: 'first', subject: 'First page' })], total: closed ? 100 : 101 }
    return {}
  })
  api.mutate.mockImplementation(async () => { closed = true; return {} })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.change(await screen.findByLabelText('Filter by status'), { target: { value: 'not_closed' } })
  await fireEvent.click(await screen.findByRole('button', { name: 'Next' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.change(await screen.findByLabelText('Ticket status'), { target: { value: 'closed' } })
  await screen.findByText('100 tickets')
  expect(screen.getByText('First page')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Next' })).toBeNull()
})

test('a failed queue refresh after returning from a close cannot leave the old row visible', async () => {
  const pending = deferred()
  let closed = false
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) {
      if (closed) throw new Error('Queue refresh failed.')
      return { tickets: [ticketSummary()], total: 1 }
    }
    if (path.endsWith('/ticket-test')) return { ticket: ticketDetail() }
    return {}
  })
  api.mutate.mockReturnValue(pending.promise)
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText('Cannot sign in'))
  await fireEvent.change(await screen.findByLabelText('Ticket status'), { target: { value: 'closed' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Back to queue' }))
  closed = true
  pending.resolve({})
  await screen.findByText('Queue refresh failed.')
  expect(screen.queryByText('Cannot sign in')).toBeNull()
})

test('a superseded queue refresh cannot clear a newer failure after two ticket writes', async () => {
  const first = ticketDetail({ id: 'first', subject: 'First ticket' })
  const second = ticketDetail({ id: 'second', subject: 'Second ticket' })
  const list = { tickets: [first, second], total: 2 }
  const firstWrite = deferred()
  const secondRefresh = deferred()
  let reads = 0
  mockApp((path) => {
    if (path.endsWith('/first')) return { ticket: first }
    if (path.endsWith('/second')) return { ticket: second }
    if (path.startsWith('/v1/admin/support?')) {
      if (++reads === 1) return list
      if (reads === 2) return secondRefresh.promise
      throw new Error('Latest refresh failed.')
    }
    return {}
  })
  api.mutate.mockImplementation(async (path: string) => path.includes('/first/') ? firstWrite.promise : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  for (const subject of ['First ticket', 'Second ticket']) {
    await fireEvent.click(await screen.findByText(subject))
    await fireEvent.change(await screen.findByLabelText('Ticket priority'), { target: { value: 'urgent' } })
  }
  await vi.waitFor(() => expect(reads).toBe(2))
  firstWrite.resolve({})
  await screen.findByText('Latest refresh failed.')
  secondRefresh.resolve(list)
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByRole('alert').textContent).toBe('Latest refresh failed.')
  expect(screen.getByRole('heading', { name: 'Second ticket' })).toBeTruthy()
})

test('a saved note cannot turn a failed queue refresh into an empty queue', async () => {
  const ticket = ticketDetail()
  const other = ticketSummary({ id: 'other', subject: 'Another open ticket' })
  let unavailable = false
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support?')) {
      if (unavailable) throw new Error('Queue refresh failed.')
      return { tickets: [ticket, other], total: 2 }
    }
    if (path.endsWith('/ticket-test')) return { ticket }
    return {}
  })
  api.mutate.mockImplementation(async (path: string) => {
    if (path.endsWith('/priority')) {
      ticket.priority = 'urgent'
      unavailable = true
      return {}
    }
    return { note: { ...ticket.notes[0], id: 'another-note', body: 'Keep open' } }
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText(ticket.subject))
  await fireEvent.change(await screen.findByLabelText('Ticket priority'), { target: { value: 'urgent' } })
  await screen.findByText('Queue refresh failed.')
  await fireEvent.click(screen.getByText(/^Internal notes/))
  await fireEvent.input(screen.getByLabelText('Internal note'), { target: { value: 'Keep open' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  await screen.findByText('Internal note added.')
  await fireEvent.click(screen.getByRole('button', { name: 'Back to queue' }))
  function expectUnavailable() {
    expect(screen.queryByText('0 tickets')).toBeNull()
    expect(screen.queryByText('No tickets yet.')).toBeNull()
    expect(screen.getByText('Queue refresh failed.')).toBeTruthy()
  }
  expectUnavailable()
  await fireEvent.click(screen.getByRole('button', { name: 'Retry queue' }))
  await vi.waitFor(() => expect((screen.getByRole('button', { name: 'Retry queue' }) as HTMLButtonElement).disabled).toBe(false))
  expectUnavailable()
  unavailable = false
  await fireEvent.click(screen.getByRole('button', { name: 'Retry queue' }))
  await screen.findByText('2 tickets')
  expect(screen.getByText(other.subject)).toBeTruthy()
  expect(screen.queryByText('Queue refresh failed.')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Retry queue' })).toBeNull()
})

test.each(['pending', 'failed'])('Support can filter overdue tickets with a %s overview', async (state) => {
  const overview = deferred()
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin() }
    if (path === '/v1/admin/overview') return overview.promise
    if (path.startsWith('/v1/admin/support?')) return { tickets: [], total: 0 }
    return {}
  })
  render(App)
  const support = await screen.findByRole('button', { name: 'Support' })
  if (state === 'failed') {
    overview.reject(new Error('Totals unavailable.'))
    await screen.findByText('Totals unavailable.')
  }
  await fireEvent.click(support)
  const status = await screen.findByLabelText('Filter by status') as HTMLSelectElement
  expect(within(status).getByRole('option', { name: 'Overdue' })).toBeTruthy()
  await fireEvent.change(status, { target: { value: 'overdue' } })
  expect(api.request).toHaveBeenCalledWith('/v1/admin/support?size=100&page=1&status=overdue')
  if (state === 'pending') {
    overview.resolve({ overview: {} })
    await new Promise((resolve) => setTimeout(resolve, 0))
  }
  expect(status.value).toBe('overdue')
  expect(screen.queryByRole('alert')).toBeNull()
})

function referredReport(overrides: Partial<TicketDetail> = {}): TicketDetail {
  return ticketDetail({
    id: 'ticket-held', email: 'reporter@example.invalid', subject: 'Abuse report: Someone is in danger', category: 'abuse', status: 'closed', priority: 'urgent',
    abuseDecisionOutcome: 'referred', abuseDecidedAt: '2026-09-02T00:00:00Z', messages: [], notes: [], ...overrides,
  })
}

async function openHeldReport(report: () => TicketDetail, me: Partial<AdminAccount> = {}) {
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [report()], total: 1 }
    if (path === '/v1/admin/support/ticket-held') return { ticket: report() }
    return {}
  }, admin(me))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: /Someone is in danger from reporter@example\.invalid/ }))
  await screen.findByText(/Decision recorded: Referred to authorities/)
}

test('releases a referred report only after confirming', async () => {
  let report = referredReport()
  await openHeldReport(() => report)
  api.mutate.mockImplementation(async () => { report = referredReport({ abuseReleasedAt: '2026-09-10T00:00:00Z' }); return undefined })
  expect(screen.getByText('Kept until staff release it.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Release report' }))
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText(/deleted 90 days after it's closed or released, whichever is later, or when its reporter deletes their account/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Release report' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/support/ticket-held/release', 'POST', {})
  expect(await screen.findByText(/^Released /)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Release report' })).toBeNull()
})

test('shows the release when someone else released the report first', async () => {
  let report = referredReport()
  await openHeldReport(() => report)
  api.mutate.mockImplementation(async () => {
    report = referredReport({ abuseReleasedAt: '2026-09-10T00:00:00Z' })
    throw new APIError("This report isn't being held.", 409, 'report_not_held')
  })
  await fireEvent.click(screen.getByRole('button', { name: 'Release report' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Release report' }))
  expect(await screen.findByText(/^Released /)).toBeTruthy()
  expect(await screen.findByText("This report isn't being held.")).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Release report' })).toBeNull()
})

test('keeps another confirmation open while a report is being released', async () => {
  const reports = [referredReport(), referredReport({ id: 'ticket-other', email: 'other@example.invalid' })]
  mockApp((path) => {
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: reports, total: 2 }
    const report = reports.find((entry) => path === `/v1/admin/support/${entry.id}`)
    return report ? { ticket: report } : {}
  }, admin())
  let finish = () => {}
  api.mutate.mockImplementation(() => new Promise<void>((resolve) => { finish = resolve }))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByRole('button', { name: /from reporter@example\.invalid/ }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Release report' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Release report' }))
  await fireEvent.click(screen.getByRole('button', { name: /from other@example\.invalid/ }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Release report' }))
  finish()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(screen.getByText(/deleted 90 days after it's closed or released, whichever is later/)).toBeTruthy()
})

test('shows staff without support rights a held report but no release', async () => {
  await openHeldReport(() => referredReport(), { role: 'readonly', permissions: ['support:read'] })
  expect(screen.getByText('Kept until staff release it.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Release report' })).toBeNull()
})
