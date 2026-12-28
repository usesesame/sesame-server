import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, describe, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Role } from '../src/lib/types'
import { deferred } from './deferred'
import { FakeAdminServer, openSection, openTicket, press, refusal, report, staff, ticket, type } from './fakeAdminServer'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 10)))
const detail = () => within(screen.getByRole('complementary', { name: /^Subject of/ }))

async function open(role: Role, tickets: ReturnType<typeof ticket>[], id = tickets[0].id) {
  const server = new FakeAdminServer(role)
  server.tickets = tickets
  render(App)
  await openSection('Support')
  await openTicket(id)
  await settled()
  return server
}

describe('a ticket', () => {
  test('shows its state as text to those who only read it and as controls to those who handle it', async () => {
    await open('readonly', [ticket('ticket-one', { status: 'waiting', priority: 'high' })])
    for (const [term, value] of [['Assigned to', 'Unassigned'], ['Status', 'Waiting'], ['Priority', 'High']]) {
      expect(detail().getByText(term, { selector: 'dt' }).nextElementSibling?.textContent).toBe(value)
    }
    cleanup()
    await open('support', [ticket('ticket-one', { status: 'waiting', priority: 'high' })])
    for (const term of ['Assigned to', 'Status', 'Priority']) expect(detail().queryByText(term, { selector: 'dt' })).toBeNull()
  })

  test('names a diagnostic code and a report only when it has one', async () => {
    const server = await open('support', [ticket('ticket-one'), ticket('ticket-two', { diagnosticCode: 'E-FICTIONAL', diagnosticReportCode: 'SD-7K2MQ-X9P4T' })])
    expect(detail().queryByText('Diagnostic', { selector: 'dt' })).toBeNull()
    expect(detail().queryByText('Diagnostics report')).toBeNull()
    expect(server.reads().filter((path) => path.includes('/diagnostics/'))).toEqual([])
    await openTicket('ticket-two')
    expect(detail().getByText('E-FICTIONAL')).toBeTruthy()
    expect(detail().getByText('Diagnostics report')).toBeTruthy()
    expect(await detail().findByText('SD-7K2MQ-X9P4T')).toBeTruthy()
  })

  test('says that it has no notes only to those who cannot add one', async () => {
    const noted = ticket('ticket-two', { notes: [{ id: 'note-one', adminEmail: 'support@example.invalid', body: 'A fictional note.', createdAt: '2026-11-20T11:00:00Z' }] })
    await open('readonly', [ticket('ticket-one'), noted])
    expect(detail().getByText('No notes yet.')).toBeTruthy()
    await openTicket('ticket-two')
    expect(detail().getByText('A fictional note.')).toBeTruthy()
    expect(detail().queryByText('No notes yet.')).toBeNull()
    cleanup()
    await open('support', [ticket('ticket-one')])
    expect(detail().queryByText('No notes yet.')).toBeNull()
  })

  test.each<[string, Role, Parameters<typeof ticket>[1], boolean, boolean]>([
    ['an open report for support', 'support', {}, true, true],
    ['an open report for read-only staff', 'readonly', {}, false, false],
    ['a report closed without a decision', 'support', { status: 'closed' }, false, false],
    ['a decided report', 'support', { status: 'closed', abuseDecisionOutcome: 'no_action' }, true, false],
    ['a decided report for read-only staff', 'readonly', { abuseDecisionOutcome: 'no_action' }, true, false],
  ])('shows the abuse decision of %s', async (_, role, overrides, section, form) => {
    await open(role, [ticket('ticket-one', { category: 'abuse', ...overrides })])
    expect(!!detail().queryByRole('heading', { name: 'Abuse decision' })).toBe(section)
    expect(!!detail().queryByLabelText('Abuse decision outcome')).toBe(form)
  })

  test('moves the requester from its own column into the row while a ticket is open', async () => {
    await open('support', [ticket('ticket-one')])
    const headings = () => screen.getAllByRole('columnheader').map((cell) => cell.textContent)
    const cells = () => screen.getByRole('button', { name: /^Open ticket/ }).querySelectorAll('td').length
    expect(headings()).not.toContain('Requester')
    expect(cells()).toBe(headings().length)
    expect(document.querySelector('.ticket-requester')?.textContent).toBe('ticket-one@example.invalid')
    await press('Back to queue')
    expect(headings()).toContain('Requester')
    expect(cells()).toBe(headings().length)
    expect(document.querySelector('.ticket-requester')).toBeNull()
  })
})

describe('a change to a ticket', () => {
  async function assign(answer: Promise<unknown>) {
    const server = await open('support', [ticket('ticket-one'), ticket('ticket-two')])
    server.routes['POST /v1/admin/support/ticket-one/priority'] = async () => answer
    await fireEvent.change(detail().getByLabelText('Ticket priority'), { target: { value: 'high' } })
    await waitFor(() => expect(server.changes()).toHaveLength(1))
    return server
  }

  test('reloads the ticket and the queue and says so', async () => {
    const server = await assign(Promise.resolve(undefined))
    expect(await screen.findByText('Priority changed to high.')).toBeTruthy()
    expect(server.reads().filter((path) => path === '/v1/admin/support/ticket-one')).toHaveLength(2)
    expect(server.reads().filter((path) => path.startsWith('/v1/admin/support?'))).toHaveLength(2)
  })

  test.each([['saved', undefined], ['refused', refusal]])('that is %s after moving on is not reported on the next ticket', async (_, refused) => {
    const answer = deferred()
    const server = await assign(answer.promise)
    await openTicket('ticket-two')
    await type('Reply to user', 'Draft for two')
    await act(() => answer.resolve(refused?.(503, 'down', 'The change failed.')))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'Subject of ticket-two' })).toBeTruthy()
    expect((screen.getByLabelText('Reply to user') as HTMLInputElement).value).toBe('Draft for two')
    for (const text of ['Priority changed to high.', 'The change failed.']) expect(screen.queryByText(text)).toBeNull()
    expect(server.reads().filter((path) => path === '/v1/admin/support/ticket-one')).toHaveLength(1)
  })

  test('that cannot be loaded again closes the ticket and reports only that', async () => {
    const answer = deferred()
    const server = await assign(answer.promise)
    server.routes['GET /v1/admin/support/ticket-one'] = () => refusal(503, 'down', 'The ticket is down.')
    await act(() => answer.resolve(undefined))
    expect(await screen.findByText('The ticket is down.')).toBeTruthy()
    await settled()
    expect(screen.queryByRole('heading', { level: 2, name: 'Subject of ticket-one' })).toBeNull()
    expect(screen.queryByText('Priority changed to high.')).toBeNull()
  })

  test('is not called saved when the queue could not be loaded again', async () => {
    const answer = deferred()
    const server = await assign(answer.promise)
    server.routes['GET /v1/admin/support'] = () => refusal(503, 'down', 'The queue is down.')
    await act(() => answer.resolve(undefined))
    expect(await screen.findByText('The queue is down.')).toBeTruthy()
    await settled()
    expect(screen.queryByText('Priority changed to high.')).toBeNull()
  })

  test('is not reported after moving on while the queue loads again', async () => {
    const answer = deferred()
    const queue = deferred()
    const server = await assign(answer.promise)
    server.routes['GET /v1/admin/support'] = async () => queue.promise
    await act(() => answer.resolve(undefined))
    await waitFor(() => expect(server.reads().filter((path) => path.startsWith('/v1/admin/support?'))).toHaveLength(2))
    await openTicket('ticket-two')
    await act(() => queue.resolve({ tickets: server.tickets, total: 2 }))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'Subject of ticket-two' })).toBeTruthy()
    expect(screen.queryByText('Priority changed to high.')).toBeNull()
  })

  test('to one who signed out is not reported to the next administrator', async () => {
    const answer = deferred()
    const server = await assign(answer.promise)
    server.nextSignIn = staff('support', { id: 'admin-next', email: 'next@example.invalid' })
    await press('Sign out')
    await type('Email', 'next@example.invalid')
    await type('Password', 'fictional password')
    await type('Six-digit code', '123456')
    await press('Sign in')
    await openSection('Support')
    await openTicket('ticket-one')
    await settled()
    server.forget()
    await act(() => answer.resolve(undefined))
    await settled()
    expect(server.calls).toEqual([])
    expect(screen.queryByText('Priority changed to high.')).toBeNull()
  })
})

test('a ticket opened again keeps its report instead of asking for it twice', async () => {
  const server = await open('support', [ticket('ticket-one', { diagnosticReportCode: report.reportCode })])
  await screen.findByText(report.reportCode)
  await openTicket('ticket-one')
  await settled()
  expect(server.reads().filter((path) => path.includes('/diagnostics/'))).toHaveLength(1)
  expect(screen.getByText(report.reportCode)).toBeTruthy()
})
