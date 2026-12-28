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

describe('a reply', () => {
  async function send(answer: Promise<unknown>) {
    const server = await open('support', [ticket('ticket-one'), ticket('ticket-two')])
    server.routes['POST /v1/admin/support/ticket-one/reply'] = async () => answer
    await type('Reply to user', 'Words for one')
    await press('Post reply')
    await waitFor(() => expect(server.changes()).toHaveLength(1))
    return server
  }
  const written = (label: string) => (screen.getByLabelText(label) as HTMLTextAreaElement).value

  test('refused after moving on is not reported on the next ticket and stays unsent on its own', async () => {
    const answer = deferred()
    await send(answer.promise)
    await openTicket('ticket-two')
    await type('Reply to user', 'Draft for two')
    await act(() => answer.resolve(refusal(503, 'down', 'The reply failed.')))
    await settled()
    expect(screen.queryByText('The reply failed.')).toBeNull()
    expect(written('Reply to user')).toBe('Draft for two')
    await openTicket('ticket-one')
    expect(written('Reply to user')).toBe('Words for one')
  })

  test('saved is not reported on the ticket opened while the queue loads again', async () => {
    const queue = deferred()
    const server = await open('support', [ticket('ticket-one'), ticket('ticket-two')])
    server.routes['GET /v1/admin/support'] = async () => queue.promise
    await type('Reply to user', 'Words for one')
    await press('Post reply')
    await waitFor(() => expect(server.reads().filter((path) => path.startsWith('/v1/admin/support?'))).toHaveLength(2))
    await openTicket('ticket-two')
    await type('Reply to user', 'Draft for two')
    await act(() => queue.resolve({ tickets: [...server.tickets, ticket('ticket-three')], total: 3 }))
    expect(await screen.findByText('Subject of ticket-three')).toBeTruthy()
    await settled()
    expect(screen.queryByText('Reply saved.')).toBeNull()
    expect(written('Reply to user')).toBe('Draft for two')
  })
})

describe('an answer about a ticket that is no longer open the same way', () => {
  const message = (id: string, body: string) => ({ id, authorRole: 'staff' as const, body, sentViaEmail: false, createdAt: '2026-11-20T12:00:00Z' })
  const abuse = (id: string, messages: ReturnType<typeof message>[] = []) => ticket(id, { category: 'abuse', messages })
  const fields = ['Reply to user', 'Internal note', 'Decision explanation']
  const values = () => [...fields, 'Abuse decision outcome'].map((label) => (screen.getByLabelText(label) as HTMLTextAreaElement).value)
  const actions = {
    reply: [() => press('Post reply'), { ticket: abuse('ticket-one', [message('older', 'The older message.')]), emailSent: true }],
    notes: [() => press('Add note'), { note: { id: 'note-old', adminEmail: 'support@example.invalid', body: 'The older note.', createdAt: '2026-11-20T11:00:00Z' } }],
    decision: [() => press('Send decision'), { ticket: abuse('ticket-one', [message('older', 'The older message.')]), emailSent: true }],
    priority: [() => fireEvent.change(detail().getByLabelText('Ticket priority'), { target: { value: 'high' } }), undefined],
  } as const

  async function fill(words: string) {
    for (const label of fields) await type(label, `${words} in ${label}`)
    await fireEvent.change(screen.getByLabelText('Abuse decision outcome'), { target: { value: 'no_action' } })
    return [...fields.map((label) => `${words} in ${label}`), 'no_action']
  }

  const cases = (Object.keys(actions) as (keyof typeof actions)[]).flatMap((action) => (['saved', 'refused'] as const).flatMap((end) => (['ticket-one', 'ticket-two'] as const).map((next) => [action, end, next] as const)))

  test.each(cases)('%s, %s, with %s open since, changes and announces nothing there', async (action, end, next) => {
    const answer = deferred()
    const server = await open('support', [abuse('ticket-one'), abuse('ticket-two')])
    server.routes[`POST /v1/admin/support/ticket-one/${action}`] = async () => answer.promise
    await fill('Earlier words')
    await actions[action][0]()
    await waitFor(() => expect(server.changes()).toHaveLength(1))
    server.tickets = [abuse('ticket-one', [message('newer', 'The newer message.')]), abuse('ticket-two', [message('newer', 'The newer message.')])]
    if (next === 'ticket-one') {
      await openSection('Overview')
      await openSection('Support')
    }
    await openTicket(next)
    const draft = await fill('New words')
    server.forget()
    await act(() => answer.resolve(end === 'saved' ? actions[action][1] : refusal(503, 'down', 'The change failed.')))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: `Subject of ${next}` })).toBeTruthy()
    expect(screen.getByText('The newer message.')).toBeTruthy()
    for (const text of ['The older message.', 'The older note.', 'The change failed.', /saved\.|added\.|changed to|queued\./]) expect(screen.queryByText(text)).toBeNull()
    expect(values()).toEqual(draft)
    if (next === 'ticket-one') expect(server.calls).toEqual([])
  })

  const refusals = (['before the refusal', 'while the held report is read again'] as const).flatMap((when) => (['ticket-one', 'ticket-two'] as const).map((next) => [next, when] as const))

  test.each(refusals)('a report that is no longer held says nothing when %s was opened %s', async (next, when) => {
    const held = ticket('ticket-one', { category: 'abuse', abuseDecisionOutcome: 'referred', abuseDecidedAt: '2026-11-22T09:00:00Z' })
    const server = await open('support', [held, ticket('ticket-two')])
    const answer = deferred()
    const again = deferred()
    server.routes['POST /v1/admin/support/ticket-one/release'] = async () => answer.promise
    await press('Release report')
    await fireEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Release report' }))
    await waitFor(() => expect(server.changes()).toHaveLength(1))
    const refuse = () => act(() => answer.resolve(refusal(409, 'report_not_held', 'This report is no longer held.')))
    const move = async () => {
      if (next === 'ticket-one') {
        await openSection('Overview')
        await openSection('Support')
      }
      await openTicket(next)
      await type('Reply to user', 'New words')
      await settled()
      server.forget()
    }
    if (when === 'before the refusal') {
      await move()
      await refuse()
    } else {
      server.routes['GET /v1/admin/support/ticket-one'] = async () => again.promise
      server.forget()
      await refuse()
      await waitFor(() => expect(server.reads()).toEqual(['/v1/admin/support/ticket-one']))
      delete server.routes['GET /v1/admin/support/ticket-one']
      await move()
      await act(() => again.resolve({ ticket: held }))
    }
    await settled()
    expect(server.calls).toEqual([])
    expect(screen.getByRole('heading', { level: 2, name: `Subject of ${next}` })).toBeTruthy()
    expect((screen.getByLabelText('Reply to user') as HTMLTextAreaElement).value).toBe('New words')
    expect(screen.queryByText('This report is no longer held.')).toBeNull()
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
