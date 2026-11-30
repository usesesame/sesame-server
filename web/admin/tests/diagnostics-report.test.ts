import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, DiagnosticsReport, TicketDetail } from '../src/lib/types'
import { reportAccountMismatch, reportCodeCounts, reportEventsNewestFirst, reportTieSentence } from '../src/lib/diagnostics'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

const reportCode = 'SD-7K2MQ-X9P4T'

function admin(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'staff',
    email: 'staff@example.invalid',
    role: 'support',
    mfaVerified: true,
    suspended: false,
    createdAt: '2026-01-01T00:00:00Z',
    permissions: ['support:read', 'support:manage', 'diagnostics:read'],
    ...overrides,
  }
}

function ticket(overrides: Partial<TicketDetail> = {}): TicketDetail {
  return {
    id: 'ticket-report',
    email: 'requester@example.invalid',
    subject: 'Sync keeps stopping',
    status: 'open',
    priority: 'normal',
    category: 'sync',
    appVersion: '0.6.1',
    diagnosticCode: reportCode,
    browserIntegration: '',
    requestId: '',
    messageCount: 1,
    createdAt: '2026-11-20T09:00:00Z',
    updatedAt: '2026-11-20T09:00:00Z',
    slaDueAt: '2026-11-21T09:00:00Z',
    slaBreached: false,
    diagnosticReportCode: reportCode,
    messages: [{ id: 'message-report', authorRole: 'user', body: 'Sync stops after a few minutes.', sentViaEmail: false, createdAt: '2026-11-20T09:00:00Z' }],
    notes: [],
    ...overrides,
  }
}

function report(overrides: Partial<DiagnosticsReport> = {}): DiagnosticsReport {
  return {
    reportCode,
    tiedBy: 'desktop',
    accountId: 'account-report',
    accountEmail: 'owner@example.invalid',
    deviceId: '0123456789abcdef0123456789abcdef',
    appVersion: '0.6.1',
    platform: 'linux',
    syncState: 'set_up',
    droppedLines: 3,
    events: [
      { timestamp: 1795300000, session: 'k3J9fictional', operation: 'sync', code: 'sync_busy', level: 'warn', crashSite: '18446744073709551615' },
      { timestamp: 1795300300, session: 'k3J9fictional', operation: 'vault.unlock', code: 'unlock_ok', level: 'info' },
      { timestamp: 1795300200, session: 'k3J9fictional', operation: 'sync', code: 'sync_busy', level: 'error' },
    ],
    createdAt: '2026-11-20T08:55:00Z',
    expiresAt: '2026-12-20T08:55:00Z',
    ...overrides,
  }
}

function mockApp(detail: TicketDetail, linked: DiagnosticsReport | Error, overrides: Partial<AdminAccount> = {}) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin(overrides) }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path.startsWith('/v1/admin/support/assignees')) return { assignees: [] }
    if (path.startsWith('/v1/admin/saved-replies')) return { savedReplies: [] }
    if (path.startsWith('/v1/admin/support?')) return { tickets: [detail], total: 1 }
    if (path === `/v1/admin/support/${detail.id}`) return { ticket: detail }
    if (path === `/v1/admin/diagnostics/${reportCode}`) {
      if (linked instanceof Error) throw linked
      return { report: linked }
    }
    return {}
  })
}

async function openTicket(detail: TicketDetail) {
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Support' }))
  await fireEvent.click(await screen.findByText(detail.subject))
}

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
})

test('shows a linked report as plain rows with its own tie, counts and newest events first', async () => {
  const detail = ticket({ accountId: 'account-report', email: 'owner@example.invalid' })
  mockApp(detail, report())
  await openTicket(detail)
  const section = await screen.findByRole('region', { name: 'Diagnostics report' })
  expect(api.request).toHaveBeenCalledWith(`/v1/admin/diagnostics/${reportCode}`)
  expect(within(section).getByText('Sent from a linked desktop of account owner@example.invalid')).toBeTruthy()
  const rows = section.querySelector('dl[aria-label="Report details"]') as HTMLElement
  expect(rows).toBeTruthy()
  expect(within(rows).getByText('0.6.1')).toBeTruthy()
  expect(within(rows).getByText('Linux')).toBeTruthy()
  expect(within(rows).getByText('Set up')).toBeTruthy()
  expect(within(rows).getByText('3')).toBeTruthy()
  const counts = within(section).getByRole('list', { name: 'Events by code' })
  expect(within(counts).getAllByRole('listitem').map((item) => item.textContent?.replace(/\s+/g, ' ').trim())).toEqual(['sync_busy 2', 'unlock_ok 1'])
  const events = within(section).getByRole('list', { name: 'Events, newest first' })
  const codes = within(events).getAllByRole('listitem').map((item) => within(item).getByText(/sync_busy|unlock_ok/).textContent)
  expect(codes).toEqual(['unlock_ok', 'sync_busy', 'sync_busy'])
  expect(within(events).getByText('Crash site 18446744073709551615')).toBeTruthy()
  expect(within(section).queryByText(/different account/)).toBeNull()
})

test('says plainly when the report and the ticket point at different accounts', async () => {
  const signedIn = ticket({ accountId: 'account-other', email: 'someone@example.invalid' })
  mockApp(signedIn, report())
  await openTicket(signedIn)
  expect(await screen.findByText('This report came from a different account than the ticket. Treat the report as unconfirmed.')).toBeTruthy()
  cleanup()

  const guest = ticket({ email: 'someone@example.invalid' })
  mockApp(guest, report({ tiedBy: 'session', deviceId: undefined }))
  await openTicket(guest)
  expect(await screen.findByText('Sent from a signed-in session of account owner@example.invalid')).toBeTruthy()
  expect(screen.getByText("The ticket's sender is not confirmed to be the account that sent this report, because a typed email proves nothing.")).toBeTruthy()
  cleanup()

  const sameEmail = ticket({ email: 'owner@example.invalid' })
  mockApp(sameEmail, report())
  await openTicket(sameEmail)
  expect(await screen.findByText('Sent from a linked desktop of account owner@example.invalid')).toBeTruthy()
  expect(screen.getByText("The ticket's sender is not confirmed to be the account that sent this report, because a typed email proves nothing.")).toBeTruthy()
})

test('describes an anonymous report without a mismatch line', async () => {
  const detail = ticket()
  mockApp(detail, report({ tiedBy: 'none', accountId: undefined, accountEmail: undefined, deviceId: undefined, syncState: undefined, droppedLines: 0 }))
  await openTicket(detail)
  const section = await screen.findByRole('region', { name: 'Diagnostics report' })
  expect(within(section).getByText('Not tied to an account')).toBeTruthy()
  expect(within(section).queryByText(/unconfirmed/)).toBeNull()
})

test('renders report values as text and never as markup', async () => {
  const detail = ticket({ accountId: 'account-report', email: 'owner@example.invalid' })
  mockApp(detail, report({ events: [{ timestamp: 1795300000, session: '<b>tag</b>', operation: '<img src=x>', code: '<i>code</i>', level: 'warn' }] }))
  await openTicket(detail)
  const section = await screen.findByRole('region', { name: 'Diagnostics report' })
  expect(within(section).getAllByText('<i>code</i>').length).toBeGreaterThan(0)
  expect(section.querySelector('b, i, img')).toBeNull()
})

test('marks an email that no session confirmed and adds the account change line to the reply area', async () => {
  const guest = ticket({ diagnosticReportCode: undefined })
  mockApp(guest, report())
  await openTicket(guest)
  const requester = (await screen.findByText('Requester')).closest('div') as HTMLElement
  expect(within(requester).getByText('requester@example.invalid')).toBeTruthy()
  expect(within(requester).getByText('not verified')).toBeTruthy()
  expect(screen.getByText('Account changes are made only through the person\'s own signed-in account or a confirmation sent to the address on file.')).toBeTruthy()
  expect(api.request).not.toHaveBeenCalledWith(`/v1/admin/diagnostics/${reportCode}`)
  cleanup()

  const signedIn = ticket({ accountId: 'account-report', diagnosticReportCode: undefined })
  mockApp(signedIn, report())
  await openTicket(signedIn)
  const owner = (await screen.findByText('Requester')).closest('div') as HTMLElement
  expect(within(owner).queryByText('not verified')).toBeNull()
  expect(screen.queryByText(/Account changes are made only/)).toBeNull()
})

test('a role without diagnostics access sees that a report is linked but does not open it', async () => {
  const detail = ticket()
  mockApp(detail, report(), { role: 'readonly', permissions: ['support:read'] })
  await openTicket(detail)
  expect(await screen.findByText('A diagnostics report is linked, and your role cannot open it.')).toBeTruthy()
  expect(api.request).not.toHaveBeenCalledWith(`/v1/admin/diagnostics/${reportCode}`)
})

test('says when the linked report cannot be loaded', async () => {
  const detail = ticket()
  mockApp(detail, new Error('The record could not be read and audited, so nothing was shown. Try again shortly.'))
  await openTicket(detail)
  expect(await screen.findByText('The diagnostics report could not be loaded.')).toBeTruthy()
})

test('report helpers', () => {
  const linked = report()
  expect(reportTieSentence(linked)).toBe('Sent from a linked desktop of account owner@example.invalid')
  expect(reportTieSentence(report({ tiedBy: 'session' }))).toBe('Sent from a signed-in session of account owner@example.invalid')
  expect(reportTieSentence(report({ tiedBy: 'session', accountEmail: undefined }))).toBe('Sent from a signed-in session of account account-report')
  expect(reportTieSentence(report({ tiedBy: 'none' }))).toBe('Not tied to an account')
  expect(reportAccountMismatch(ticket({ accountId: 'account-report' }), linked)).toBe('')
  expect(reportAccountMismatch(ticket({ email: 'OWNER@example.invalid' }), linked)).toBe("The ticket's sender is not confirmed to be the account that sent this report, because a typed email proves nothing.")
  expect(reportAccountMismatch(ticket({ email: 'someone@example.invalid' }), linked)).toBe("The ticket's sender is not confirmed to be the account that sent this report, because a typed email proves nothing.")
  expect(reportAccountMismatch(ticket({ accountId: 'account-other' }), linked)).toMatch(/different account/)
  expect(reportAccountMismatch(ticket(), report({ tiedBy: 'none', accountId: undefined }))).toBe('')
  expect(reportCodeCounts(linked.events)).toEqual([['sync_busy', 2], ['unlock_ok', 1]])
  expect(reportEventsNewestFirst(linked.events).map((event) => event.timestamp)).toEqual([1795300300, 1795300200, 1795300000])
  expect(linked.events[0].timestamp).toBe(1795300000)
})
