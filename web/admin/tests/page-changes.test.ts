import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, describe, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Role } from '../src/lib/types'
import { deferred } from './deferred'
import { FakeAdminServer, account, lookUp, openSection, openTicket, press, refundPreview, refusal, report, signOutAndIn, staff, ticket, type } from './fakeAdminServer'

function start(role: Role = 'super') {
  const server = new FakeAdminServer(role)
  render(App)
  return server
}

function hold(server: FakeAdminServer, route: string) {
  const answer = deferred()
  server.routes[route] = async () => answer.promise
  return answer
}

const settled = () => act(() => new Promise((resolve) => setTimeout(resolve, 10)))
const field = async (label: string) => await screen.findByLabelText(label) as HTMLInputElement
const confirmation = () => screen.queryByRole('group', { name: 'Confirm the change' })

async function choose(label: string, value: string) {
  await fireEvent.change(await screen.findByLabelText(label), { target: { value } })
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the next administrator', () => {
  function handOver(server: FakeAdminServer) {
    server.nextSignIn = staff('super', { id: 'admin-next', email: 'next@example.invalid' })
    return signOutAndIn()
  }

  test('starts without the drafts, filters and saved reply form of the previous one', async () => {
    const server = start()
    await openSection('Support')
    await openTicket('ticket-one')
    await type('Reply to user', 'Unsent private reply')
    await type('Internal note', 'Unsent private note')
    await press('Saved replies')
    await type('Saved reply title', 'Half a title')
    await choose('Filter by priority', 'high')
    await openTicket('ticket-one')
    expect((await field('Reply to user')).value).toBe('Unsent private reply')
    await handOver(server)
    server.forget()
    await openSection('Support')
    await waitFor(() => expect(server.reads()).toContain('/v1/admin/support?size=100&page=1'))
    expect(screen.queryByRole('heading', { level: 2 })).toBeNull()
    expect(screen.queryByLabelText('Saved reply title')).toBeNull()
    await openTicket('ticket-one')
    expect((await field('Reply to user')).value).toBe('')
    expect((await field('Internal note')).value).toBe('')
    await press('Saved replies')
    expect((await field('Saved reply title')).value).toBe('')
  })

  test('starts without the account, links, plan edits, audit filters and pending deletion of the previous one', async () => {
    const server = start()
    await openSection('Product plans')
    await type('Name', 'Unsaved plan name')
    await openSection('Audit log')
    await type('Action', 'user.delete')
    await press('Apply filters')
    await openSection('Administrators')
    await type('Administrator email', 'new@example.invalid')
    await press('Create setup link')
    await field('One-time setup link')
    await type('Administrator email', 'half@example.invalid')
    await lookUp('account-one@example.invalid')
    await press('Create invite link')
    await field('One-time sign-up link')
    await press('Delete account')
    expect(confirmation()).toBeTruthy()
    await handOver(server)

    const waiting = hold(server, 'GET /v1/admin/plans')
    await openSection('Users')
    expect(confirmation()).toBeNull()
    expect(screen.queryByText('account-one')).toBeNull()
    expect(screen.queryByLabelText('One-time sign-up link')).toBeNull()
    expect((await field('Find a user')).value).toBe('')
    await openSection('Product plans')
    expect(screen.queryByLabelText('Name')).toBeNull()
    waiting.resolve({ plans: [] })
    await openSection('Administrators')
    await screen.findByText('super@example.invalid')
    expect(screen.queryByLabelText('One-time setup link')).toBeNull()
    expect((await field('Administrator email')).value).toBe('')
    server.forget()
    await openSection('Audit log')
    expect(server.reads()).toEqual(['/v1/admin/audit?size=100'])
    expect((await field('Action')).value).toBe('')
  })

  test('with a smaller role gets neither the pages nor a late answer of the previous one', async () => {
    const server = start()
    server.nextSignIn = staff('billing', { id: 'admin-next', email: 'next@example.invalid' })
    const saving = hold(server, 'PATCH /v1/admin/admins/admin-ops')
    await openSection('Administrators')
    await fireEvent.click((await screen.findAllByRole('button', { name: 'Suspend' }))[1])
    await signOutAndIn()
    await settled()
    server.forget()
    await act(() => saving.resolve(undefined))
    await settled()
    expect(server.calls).toEqual([])
    expect(screen.queryByText('Administrator updated.')).toBeNull()
    expect(screen.queryByText('ops@example.invalid')).toBeNull()
    const menu = within(screen.getByRole('navigation', { name: 'Admin sections' }))
    expect(menu.getAllByRole('button').map((button) => button.textContent?.trim())).toEqual(['Overview', 'Users', 'Product plans', 'Audit log'])
  })
})

test('support staff get no way to delete an account or change the owner update ring', async () => {
  const server = start('support')
  await lookUp('account-one@example.invalid')
  expect(await screen.findByRole('button', { name: 'Suspend' })).toBeTruthy()
  expect(server.profile).toBe('project')
  expect(screen.queryByRole('button', { name: 'Delete account' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add to owner update ring' })).toBeNull()
})

test('a server without the project profile offers no owner update ring', async () => {
  const server = new FakeAdminServer('super')
  server.profile = 'operator'
  render(App)
  await lookUp('account-one@example.invalid')
  expect(await screen.findByRole('button', { name: 'Delete account' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add to owner update ring' })).toBeNull()
})

test('read-only staff can look at releases and store packages but change nothing', async () => {
  const server = start('readonly')
  await openSection('Releases')
  expect(await screen.findByText(/^Sesame 0.8.1/)).toBeTruthy()
  await fireEvent.click(await screen.findByText('Package records'))
  expect(await screen.findByText(/sesame-extension-0.1.0-chrome.zip/)).toBeTruthy()
  for (const name of ['Publish', 'Set rollout', 'Emergency stop', 'Withdraw']) expect(screen.queryByRole('button', { name })).toBeNull()
  for (const text of ['Mark uploaded', 'Record built package']) expect(screen.queryByText(text)).toBeNull()
  expect((await field('Show the Chrome extension on the website')).disabled).toBe(true)
  expect(server.changes()).toEqual([])
})

test('an expired session leaves no earlier totals, queue, account, flags or service state on the page', async () => {
  const server = start()
  await screen.findByText('Account activity')
  await openSection('System')
  await screen.findByText('abc123')
  await openSection('Feature flags')
  await screen.findByLabelText('Registration setting')
  await openSection('Support')
  await screen.findByText('Subject of ticket-one')
  await lookUp('account-one@example.invalid')
  await screen.findByRole('heading', { level: 2, name: 'account-one' })
  const expired = () => refusal(401, 'admin_session_required', 'Sign in again.')
  for (const path of ['overview', 'support', 'flags', 'system/health', 'system/config', 'users']) server.routes[`GET /v1/admin/${path}`] = expired
  for (const [page, earlier] of [['Overview', 'Account activity'], ['Support', 'Subject of ticket-one'], ['Users', 'account-one'], ['Feature flags', 'Registration'], ['System', 'abc123']]) {
    await openSection(page)
    await settled()
    expect(screen.queryByText(earlier)).toBeNull()
  }
  expect(screen.getByRole('heading', { name: 'System access changed' })).toBeTruthy()
})

describe('a late answer', () => {
  test('for a ticket left behind does not open it over the one asked for later', async () => {
    const server = start('support')
    const first = hold(server, 'GET /v1/admin/support/ticket-one')
    await openSection('Support')
    await fireEvent.click(await screen.findByRole('button', { name: /^Open ticket Subject of ticket-one/ }))
    await openSection('Overview')
    await openSection('Support')
    await openTicket('ticket-two')
    await type('Reply to user', 'Reply for two')
    await act(() => first.resolve({ ticket: ticket('ticket-one') }))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'Subject of ticket-two' })).toBeTruthy()
    expect((await field('Reply to user')).value).toBe('Reply for two')
    server.forget()
    await press('Post reply')
    await waitFor(() => expect(server.changes()).toEqual([{ method: 'POST', path: '/v1/admin/support/ticket-two/reply', body: { body: 'Reply for two' } }]))
  })

  test('with the details of another ticket never gives that ticket the draft of the one asked for', async () => {
    const server = start('support')
    await openSection('Support')
    await openTicket('ticket-two')
    await type('Reply to user', 'Reply for two')
    await openTicket('ticket-one')
    const wrong = hold(server, 'GET /v1/admin/support/ticket-two')
    await fireEvent.click(screen.getByRole('button', { name: /^Open ticket Subject of ticket-two from/ }))
    await act(() => wrong.resolve({ ticket: ticket('ticket-one') }))
    await settled()
    expect(screen.queryByRole('heading', { level: 2 })).toBeNull()
    expect(screen.queryByLabelText('Reply to user')).toBeNull()
    delete server.routes['GET /v1/admin/support/ticket-two']
    await openTicket('ticket-two')
    expect((await field('Reply to user')).value).toBe('Reply for two')
    server.forget()
    await press('Post reply')
    await waitFor(() => expect(server.changes()).toEqual([{ method: 'POST', path: '/v1/admin/support/ticket-two/reply', body: { body: 'Reply for two' } }]))
  })

  test('with the diagnostics of another report never shows them on the open ticket', async () => {
    const server = start('support')
    server.tickets = [ticket('ticket-one', { diagnosticReportCode: 'SD-ONE' }), ticket('ticket-two', { diagnosticReportCode: 'SD-TWO' })]
    const diagnostics = (reportCode: string, operation: string) => ({ report: { ...report, reportCode, events: [{ ...report.events[0], operation }] } })
    server.routes['GET /v1/admin/diagnostics/SD-ONE'] = () => diagnostics('SD-ONE', 'sync.first')
    const wrong = hold(server, 'GET /v1/admin/diagnostics/SD-TWO')
    await openSection('Support')
    await openTicket('ticket-one')
    await screen.findByText('SD-ONE')
    await screen.findByText(/sync\.first/)
    await openTicket('ticket-two')
    await act(() => wrong.resolve(diagnostics('SD-ONE', 'sync.first')))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'Subject of ticket-two' })).toBeTruthy()
    expect(screen.queryByText('SD-ONE')).toBeNull()
    expect(screen.queryByText(/sync\.first/)).toBeNull()
    server.routes['GET /v1/admin/diagnostics/SD-TWO'] = () => diagnostics('SD-TWO', 'sync.second')
    await openTicket('ticket-one')
    await openTicket('ticket-two')
    expect(await screen.findByText(/sync\.second/)).toBeTruthy()
  })

  test('to a search left behind does not add its account beside the one searched later', async () => {
    const server = start('support')
    const first = deferred()
    server.routes['GET /v1/admin/users'] = ({ path }) => path.includes('account-one') ? first.promise : { users: [account('account-two')] }
    await lookUp('account-one@example.invalid')
    await lookUp('account-two@example.invalid')
    await screen.findByRole('heading', { level: 2, name: 'account-two' })
    await act(() => first.resolve({ users: [account('account-one')] }))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'account-two' })).toBeTruthy()
    expect(screen.queryByText('account-one@example.invalid')).toBeNull()
    expect(screen.getAllByText('account-two@example.invalid').length).toBeGreaterThan(0)
  })

  test('to a reply keeps the next ticket and its draft in place', async () => {
    const server = start('support')
    const posting = hold(server, 'POST /v1/admin/support/ticket-one/reply')
    await openSection('Support')
    await openTicket('ticket-one')
    await type('Reply to user', 'Reply for one')
    await press('Post reply')
    await openTicket('ticket-two')
    await type('Reply to user', 'Draft for two')
    await act(() => posting.resolve({ ticket: ticket('ticket-one'), emailSent: true }))
    await settled()
    expect(screen.getByRole('heading', { level: 2, name: 'Subject of ticket-two' })).toBeTruthy()
    expect((await field('Reply to user')).value).toBe('Draft for two')
    expect(screen.queryByText('Reply saved.')).toBeNull()
    await openTicket('ticket-one')
    expect((await field('Reply to user')).value).toBe('')
  })

  test('for the account chosen next leaves no confirmation waiting for the one before', async () => {
    const server = start('support')
    await lookUp('both')
    const choose = async (id: string) => fireEvent.click(await screen.findByText(id, { selector: 'tr strong' }))
    await choose('account-one')
    await screen.findByRole('heading', { level: 2, name: 'account-one' })
    await press('Suspend')
    expect(confirmation()).toBeTruthy()
    const next = hold(server, 'GET /v1/admin/users/account-two')
    await choose('account-two')
    expect(confirmation()).toBeNull()
    await act(() => next.resolve({ user: account('account-two') }))
    await screen.findByRole('heading', { level: 2, name: 'account-two' })
    expect(confirmation()).toBeNull()
    expect(server.changes()).toEqual([])
  })

  test('about a payment never lands in the refund of another account', async () => {
    const server = start('billing')
    const first = hold(server, 'GET /v1/admin/users/account-one/billing/refund')
    hold(server, 'GET /v1/admin/users/account-two/billing/refund')
    await lookUp('account-one@example.invalid')
    await press('Refund the latest payment')
    await lookUp('account-two@example.invalid')
    await screen.findByRole('heading', { level: 2, name: 'account-two' })
    await press('Refund the latest payment')
    await act(() => first.resolve(refundPreview))
    await settled()
    expect(screen.getByText('Loading the latest payment…')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Refund payment' })).toBeNull()
  })

  test('for an account left behind does not open it on the next visit', async () => {
    const server = start('support')
    const first = hold(server, 'GET /v1/admin/users/account-one')
    await lookUp('account-one@example.invalid')
    await openSection('Overview')
    await openSection('Users')
    await act(() => first.resolve({ user: account('account-one') }))
    await settled()
    expect(screen.queryByRole('heading', { level: 2, name: 'account-one' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Suspend' })).toBeNull()
  })

  test('to a search left behind neither reports a failure nor ends the wait for the later one', async () => {
    const server = start('support')
    const first = deferred()
    const second = deferred()
    server.routes['GET /v1/admin/users'] = ({ path }) => path.includes('account-one') ? first.promise : second.promise
    await lookUp('account-one@example.invalid')
    await lookUp('nobody@example.invalid')
    await act(() => first.resolve({ users: [] }))
    await settled()
    expect(screen.queryByText('No account has that username, email address or id.')).toBeNull()
    await act(() => second.resolve({ users: [] }))
    expect(await screen.findByText('No account has that username, email address or id.')).toBeTruthy()
    const failing = deferred()
    server.routes['GET /v1/admin/users'] = ({ path }) => path.includes('account-one') ? failing.promise : { users: [account('account-two')] }
    await lookUp('account-one@example.invalid')
    await lookUp('account-two@example.invalid')
    await screen.findByRole('heading', { level: 2, name: 'account-two' })
    await act(() => failing.resolve(refusal(503, 'down', 'The search is down.')))
    await settled()
    expect(screen.queryByText('The search is down.')).toBeNull()
  })

  test('about an account that could not be opened is reported only while it is the one asked for', async () => {
    const server = start('support')
    server.routes['GET /v1/admin/users/account-one'] = () => refusal(503, 'down', 'The account is down.')
    await lookUp('account-one@example.invalid')
    expect(await screen.findByText('The account is down.')).toBeTruthy()
    const late = hold(server, 'GET /v1/admin/users/account-one')
    server.forget()
    await lookUp('account-one@example.invalid')
    await waitFor(() => expect(server.reads()).toContain('/v1/admin/users/account-one'))
    await lookUp('account-two@example.invalid')
    await screen.findByRole('heading', { level: 2, name: 'account-two' })
    await act(() => late.resolve(refusal(503, 'down', 'The account is down.')))
    await settled()
    expect(screen.queryByText('The account is down.')).toBeNull()
  })

  test('about a ticket or its report is reported only while that ticket is the one asked for', async () => {
    const server = start('support')
    server.tickets = [ticket('ticket-one', { diagnosticReportCode: 'SD-ONE' }), ticket('ticket-two', { diagnosticReportCode: 'SD-TWO' })]
    server.routes['GET /v1/admin/support/ticket-one'] = () => refusal(503, 'down', 'The ticket is down.')
    await openSection('Support')
    const open = async (id: string) => fireEvent.click(await screen.findByRole('button', { name: new RegExp(`^Open ticket Subject of ${id} from`) }))
    await open('ticket-one')
    expect(await screen.findByText('The ticket is down.')).toBeTruthy()
    const lateTicket = hold(server, 'GET /v1/admin/support/ticket-one')
    server.routes['GET /v1/admin/diagnostics/SD-TWO'] = () => refusal(503, 'down', 'Down.')
    await open('ticket-one')
    await openTicket('ticket-two')
    expect(await screen.findByText('The diagnostics report could not be loaded.')).toBeTruthy()
    await act(() => lateTicket.resolve(refusal(503, 'down', 'The ticket is down.')))
    await settled()
    expect(screen.queryByText('The ticket is down.')).toBeNull()

    delete server.routes['GET /v1/admin/support/ticket-one']
    const lateReport = hold(server, 'GET /v1/admin/diagnostics/SD-ONE')
    const waiting = hold(server, 'GET /v1/admin/diagnostics/SD-TWO')
    await openTicket('ticket-one')
    await openTicket('ticket-two')
    await act(() => lateReport.resolve(refusal(503, 'down', 'Down.')))
    await settled()
    expect(screen.queryByText('The diagnostics report could not be loaded.')).toBeNull()
    await act(() => waiting.resolve({ report: { ...report, reportCode: 'SD-TWO' } }))
    expect(await screen.findByText('SD-TWO')).toBeTruthy()

    const lateSuccess = hold(server, 'GET /v1/admin/diagnostics/SD-ONE')
    await openTicket('ticket-one')
    await openTicket('ticket-two')
    await screen.findByText('SD-TWO')
    await act(() => lateSuccess.resolve({ report: { ...report, reportCode: 'SD-ONE' } }))
    await settled()
    expect(screen.getByText('SD-TWO')).toBeTruthy()
    expect(screen.queryByText('SD-ONE')).toBeNull()
  })

  test('from an earlier visit changes neither the totals nor the flags shown now', async () => {
    const server = start()
    await screen.findByText('Account activity')
    const totals = (users: number) => ({ overview: { users, newUsersThisWeek: 2, betaUsers: 3, unverifiedUsers: 1, suspendedUsers: 0, activeAdminSessions: 1, openTickets: 2, unassignedTickets: 1, urgentTickets: 0, overdueTickets: 1 } })
    const earlier = hold(server, 'GET /v1/admin/overview')
    await openSection('Overview')
    await openSection('Audit log')
    const later = hold(server, 'GET /v1/admin/overview')
    await openSection('Overview')
    await act(() => earlier.resolve(totals(7111)))
    await settled()
    expect(screen.getByText('Loading totals…')).toBeTruthy()
    expect(screen.queryByText('7,111')).toBeNull()
    await act(() => later.resolve(totals(8222)))
    expect(await screen.findByText('8,222')).toBeTruthy()
    expect(screen.queryByText('Loading totals…')).toBeNull()

    const flags = (value: string) => ({ flags: [{ key: 'registration_mode', value, updatedAt: '2026-09-01T00:00:00Z' }] })
    const first = hold(server, 'GET /v1/admin/flags')
    await openSection('Feature flags')
    await openSection('Audit log')
    server.routes['GET /v1/admin/flags'] = () => flags('closed')
    await openSection('Feature flags')
    expect((await field('Registration setting')).value).toBe('closed')
    await act(() => first.resolve(flags('public')))
    await settled()
    expect((await field('Registration setting')).value).toBe('closed')
  })

  test('to a paused Mail registration leaves the page opened since alone', async () => {
    const server = start('ops')
    server.routes['GET /v1/admin/flags'] = () => ({ flags: [{ key: 'registration_mode', value: 'invite', updatedAt: '2026-09-01T00:00:00Z' }], mailTestRegistration: true })
    const pause = async () => {
      await openSection('Feature flags')
      await choose('Mail test registration setting', 'closed')
      await press('Pause registration')
    }
    const left = hold(server, 'PATCH /v1/admin/flags/registration_mode')
    await pause()
    await openSection('Releases')
    await act(() => left.resolve(undefined))
    await settled()
    expect(screen.getByRole('heading', { level: 1, name: 'Releases' })).toBeTruthy()
    expect(screen.queryByText(/^Mail test registration is|could not confirm the change/)).toBeNull()

    const returned = hold(server, 'PATCH /v1/admin/flags/registration_mode')
    await pause()
    await openSection('Releases')
    await openSection('Feature flags')
    await choose('Mail test registration setting', 'closed')
    await act(() => returned.resolve(undefined))
    await settled()
    expect(confirmation()).toBeTruthy()

    server.routes['PATCH /v1/admin/flags/registration_mode'] = () => undefined
    await pause()
    expect(await screen.findByText('We could not confirm the change. Check the current registration setting.')).toBeTruthy()
    const saving = hold(server, 'PATCH /v1/admin/flags/registration_mode')
    await pause()
    const reading = hold(server, 'GET /v1/admin/flags')
    await act(() => saving.resolve(undefined))
    await settled()
    await openSection('Releases')
    await act(() => reading.resolve({ flags: [], mailTestRegistration: true }))
    await settled()
    expect(screen.getByRole('heading', { level: 1, name: 'Releases' })).toBeTruthy()
    expect(screen.queryByText(/^Mail test registration is|could not confirm the change/)).toBeNull()
  })

  const lists = [
    ['Overview', '/v1/admin/overview'], ['Support', '/v1/admin/support'], ['Feature flags', '/v1/admin/flags'], ['Product plans', '/v1/admin/plans'],
    ['Releases', '/v1/admin/releases'], ['Administrators', '/v1/admin/admins'],
  ]

  test.each(lists)('about %s failing to load is reported only on that page', async (page, path) => {
    const server = start()
    const elsewhere = 'Audit log'
    await openSection(elsewhere)
    server.routes[`GET ${path}`] = () => refusal(503, 'down', 'This page is down.')
    await openSection(page)
    expect(await screen.findByText('This page is down.')).toBeTruthy()
    await openSection(elsewhere)
    const late = hold(server, `GET ${path}`)
    server.forget()
    await openSection(page)
    await waitFor(() => expect(server.reads().some((read) => read.split('?')[0] === path)).toBe(true))
    await openSection(elsewhere)
    await act(() => late.resolve(refusal(503, 'down', 'This page is down.')))
    await settled()
    expect(screen.queryByText('This page is down.')).toBeNull()
  })

  test('about System failing on an earlier visit leaves the state shown now', async () => {
    const server = start('ops')
    const earlier = hold(server, 'GET /v1/admin/system/health')
    await openSection('System')
    await openSection('Releases')
    delete server.routes['GET /v1/admin/system/health']
    await openSection('System')
    await screen.findByText('abc123')
    await act(() => earlier.resolve(refusal(503, 'down', 'The state is down.')))
    await settled()
    expect(screen.getByText('abc123')).toBeTruthy()
  })

  test('to a filter left behind neither shows its tickets nor ends the wait for the later one', async () => {
    const server = start('support')
    const urgent = deferred()
    const low = deferred()
    server.routes['GET /v1/admin/support'] = ({ path }) => path.includes('priority=urgent') ? urgent.promise : path.includes('priority=low') ? low.promise : { tickets: [], total: 0 }
    await openSection('Support')
    await screen.findByText('0 tickets')
    await choose('Filter by priority', 'urgent')
    await choose('Filter by priority', 'low')
    await act(() => urgent.resolve({ tickets: [ticket('ticket-one')], total: 1 }))
    await settled()
    expect(screen.getByText('Loading…')).toBeTruthy()
    expect(screen.queryByText('Subject of ticket-one')).toBeNull()
    await act(() => low.resolve({ tickets: [ticket('ticket-two')], total: 1 }))
    expect(await screen.findByText('Subject of ticket-two')).toBeTruthy()
    expect(screen.getByText('1 ticket')).toBeTruthy()
    expect(screen.queryByText('Loading…')).toBeNull()
  })

  test('about a filter left behind that fails is not reported beside the later one', async () => {
    const server = start('support')
    const urgent = deferred()
    server.routes['GET /v1/admin/support'] = ({ path }) => path.includes('priority=urgent') ? urgent.promise : { tickets: [], total: 0 }
    await openSection('Support')
    await screen.findByText('0 tickets')
    await choose('Filter by priority', 'urgent')
    await choose('Filter by priority', 'low')
    await screen.findByText('0 tickets')
    await act(() => urgent.resolve(refusal(503, 'down', 'The queue is down.')))
    await settled()
    expect(screen.queryByText('The queue is down.')).toBeNull()
    expect(screen.getByText('0 tickets')).toBeTruthy()
  })

  test('to a queue left behind asks for no assignees or saved replies', async () => {
    const server = start('support')
    const queue = hold(server, 'GET /v1/admin/support')
    await openSection('Support')
    await waitFor(() => expect(server.reads()).toContain('/v1/admin/support?size=100&page=1'))
    await openSection('Overview')
    await settled()
    server.forget()
    await act(() => queue.resolve({ tickets: [], total: 0 }))
    await settled()
    expect(server.reads()).toEqual([])
  })

  test('about a queue that fails to load again is reported beside the list already there', async () => {
    const server = start('support')
    await openSection('Support')
    await screen.findByRole('button', { name: /^Open ticket Subject of ticket-one from/ })
    server.routes['GET /v1/admin/support'] = () => refusal(503, 'down', 'The queue is down.')
    await openSection('Support')
    expect(await screen.findByText('The queue is down.')).toBeTruthy()
    expect(screen.getByRole('button', { name: /^Open ticket Subject of ticket-one from/ })).toBeTruthy()
  })
})

describe('leaving a page and coming back', () => {
  async function thereAndBack(page: string) {
    await openSection('Overview')
    expect(confirmation()).toBeNull()
    await openSection(page)
    await settled()
  }

  const confirmations: [string, () => Promise<unknown>][] = [
    ['Users', async () => { await lookUp('account-one@example.invalid'); await press('Delete account') }],
    ['Administrators', async () => { await openSection('Administrators'); await fireEvent.click((await screen.findAllByRole('button', { name: 'Delete' }))[1]) }],
    ['Administrators', async () => { await openSection('Administrators'); await choose('Role for ops@example.invalid', 'billing') }],
    ['Feature flags', async () => { await openSection('Feature flags'); await choose('Registration setting', 'public') }],
    ['Releases', async () => { await openSection('Releases'); await press('Withdraw') }],
    ['Support', async () => { await openSection('Support'); await press('Saved replies'); await press('Delete') }],
  ]

  test.each(confirmations)('drops a pending confirmation on %s and sends nothing', async (page, stage) => {
    const server = start()
    await stage()
    expect(confirmation()).toBeTruthy()
    await thereAndBack(page)
    if (page === 'Support') await press('Saved replies')
    expect(confirmation()).toBeNull()
    expect(server.changes()).toEqual([])
  })

  test.each(confirmations.filter(([page]) => page !== 'Releases'))('drops a pending confirmation when %s is pressed again', async (page, stage) => {
    start()
    await stage()
    expect(confirmation()).toBeTruthy()
    await openSection(page)
    await settled()
    expect(confirmation()).toBeNull()
  })

  test('starts a new suspension form instead of the abandoned one', async () => {
    start('support')
    await lookUp('account-one@example.invalid')
    await press('Suspend')
    await choose('Reason', 'abuse')
    await type('Facts for the statement, optional', 'Facts about account one')
    await openSection('Overview')
    await lookUp('account-two@example.invalid')
    await press('Suspend')
    expect((await field('Reason')).value).toBe('')
    await choose('Reason', 'abuse')
    expect((await field('Facts for the statement, optional')).value).toBe('')
  })

  test('clears the notice and the error of the page before', async () => {
    const server = start()
    await openSection('Product plans')
    await press('Save plan')
    await screen.findByText('Sesame Sync saved.')
    await openSection('Audit log')
    expect(screen.queryByText('Sesame Sync saved.')).toBeNull()
    server.routes['PATCH /v1/admin/plans/plan-sync'] = () => refusal(503, 'down', 'The plan could not be saved.')
    await openSection('Product plans')
    await press('Save plan')
    await screen.findByText('The plan could not be saved.')
    await openSection('Audit log')
    expect(screen.queryByText('The plan could not be saved.')).toBeNull()
  })

  test('still reports a change that finishes after leaving', async () => {
    const server = start()
    const saving = hold(server, 'PATCH /v1/admin/plans/plan-sync')
    await openSection('Product plans')
    await press('Save plan')
    await openSection('Audit log')
    await act(() => saving.resolve(undefined))
    expect(await screen.findByText('Sesame Sync saved.')).toBeTruthy()
    expect(screen.getByRole('heading', { level: 1, name: 'Audit log' })).toBeTruthy()
  })

  test('still reports a change that fails after leaving, until the next page opens', async () => {
    const server = start()
    const saving = hold(server, 'PATCH /v1/admin/plans/plan-sync')
    await openSection('Product plans')
    await press('Save plan')
    await openSection('Audit log')
    await act(() => saving.resolve(refusal(503, 'down', 'The plan could not be saved.')))
    expect(await screen.findByText('The plan could not be saved.')).toBeTruthy()
    expect(screen.getByRole('heading', { level: 1, name: 'Audit log' })).toBeTruthy()
    await openSection('Product plans')
    expect(screen.queryByText('The plan could not be saved.')).toBeNull()
  })

  test('pressing Releases while on it keeps the withdrawal that waits for a confirmation', async () => {
    const server = start('ops')
    await openSection('Releases')
    await press('Withdraw')
    server.forget()
    await openSection('Releases')
    await waitFor(() => expect(server.reads()).toEqual(['/v1/admin/releases', '/v1/admin/extension-publications']))
    await settled()
    expect(screen.getByRole('button', { name: 'Withdraw release' })).toBeTruthy()
    expect(server.changes()).toEqual([])
  })

  test('pressing Releases while on it keeps a store package step and its reference, and leaving drops them', async () => {
    const server = start('ops')
    await openSection('Releases')
    await fireEvent.click(await screen.findByText('Package records'))
    await press('Mark uploaded')
    const placeholder = 'Store listing or submission reference'
    await fireEvent.input(screen.getByPlaceholderText(placeholder), { target: { value: 'fictional-reference' } })
    server.forget()
    await openSection('Releases')
    await waitFor(() => expect(server.reads()).toEqual(['/v1/admin/releases', '/v1/admin/extension-publications']))
    await settled()
    expect((screen.getByPlaceholderText(placeholder) as HTMLInputElement).value).toBe('fictional-reference')
    await thereAndBack('Releases')
    expect(await screen.findByText('Package records')).toBeTruthy()
    expect(screen.queryByPlaceholderText(placeholder)).toBeNull()
    expect(server.changes()).toEqual([])
  })

  test('pressing Users while on it keeps a link that waits to be revoked, and leaving drops it', async () => {
    const server = new FakeAdminServer('support')
    server.mailTestInvites = true
    server.routes['GET /v1/admin/invites'] = () => ({ invites: [{ id: 'e'.repeat(64), createdAt: '2026-12-01T00:00:00Z', expiresAt: '2026-12-30T00:00:00Z', bound: false }], more: false })
    const lists = () => server.reads().filter((path) => path.startsWith('/v1/admin/invites'))
    render(App)
    await openSection('Users')
    await press('Revoke link eeeeeeeeeeee')
    await openSection('Users')
    await settled()
    expect(confirmation()).toBeTruthy()
    expect(lists()).toHaveLength(1)
    await thereAndBack('Users')
    expect(await screen.findByRole('button', { name: 'Revoke link eeeeeeeeeeee' })).toBeTruthy()
    expect(confirmation()).toBeNull()
    expect(lists()).toHaveLength(2)
    expect(server.changes()).toEqual([])
  })

  test('keeps the setup link, the half-written invitation and the audit filters', async () => {
    const server = start()
    await openSection('Administrators')
    await type('Administrator email', 'new@example.invalid')
    await press('Create setup link')
    const link = (await field('One-time setup link')).value
    await type('Administrator email', 'half@example.invalid')
    await openSection('Audit log')
    await type('Action', 'user.delete')
    await openSection('Administrators')
    expect((await field('One-time setup link')).value).toBe(link)
    expect((await field('Administrator email')).value).toBe('half@example.invalid')
    server.forget()
    await openSection('Audit log')
    expect((await field('Action')).value).toBe('user.delete')
    expect(server.reads()).toEqual(['/v1/admin/audit?size=100&action=user.delete'])
  })

  test('keeps the saved reply form and drops the ticket, its draft and the filters', async () => {
    const server = start('support')
    await openSection('Support')
    await press('Filters')
    await choose('Filter by priority', 'high')
    await openTicket('ticket-one')
    await type('Reply to user', 'Unsent reply')
    await press('Saved replies')
    await type('Saved reply title', 'Half a title')
    server.forget()
    await thereAndBack('Support')
    expect(server.reads()).toContain('/v1/admin/support?size=100&page=1')
    expect(screen.queryByRole('heading', { level: 2 })).toBeNull()
    expect(document.getElementById('ticket-filters')?.hidden).toBe(true)
    await press('Saved replies')
    expect((await field('Saved reply title')).value).toBe('Half a title')
    await openTicket('ticket-one')
    expect((await field('Reply to user')).value).toBe('')
  })

  test('pressing Support while on it keeps the ticket, the draft and the filters', async () => {
    const server = start('support')
    await openSection('Support')
    await choose('Filter by priority', 'high')
    await openTicket('ticket-one')
    await type('Reply to user', 'Unsent reply')
    server.forget()
    await openSection('Support')
    await settled()
    expect(server.reads()).toEqual(['/v1/admin/support?size=100&page=1&priority=high', '/v1/admin/support/assignees', '/v1/admin/saved-replies'])
    expect((await field('Reply to user')).value).toBe('Unsent reply')
  })

  test('shows no earlier service state while System loads again', async () => {
    const server = start()
    await openSection('System')
    await screen.findByText('abc123')
    await openSection('Audit log')
    hold(server, 'GET /v1/admin/system/health')
    await openSection('System')
    expect(screen.getByText('Loading system status.')).toBeTruthy()
    expect(screen.queryByText('abc123')).toBeNull()
  })

  test('shows the last known list while the page loads again', async () => {
    const server = start()
    await openSection('Product plans')
    await screen.findByLabelText('Name')
    await openSection('Overview')
    const again = hold(server, 'GET /v1/admin/plans')
    await openSection('Product plans')
    expect((await field('Name')).value).toBe('Sesame Sync')
    await act(() => again.resolve({ plans: [] }))
    await waitFor(() => expect(screen.queryByLabelText('Name')).toBeNull())
  })
})

const visits: [string, string[]][] = [
  ['Overview', ['/v1/admin/overview', '/v1/admin/system/health']],
  ['Support', ['/v1/admin/support?size=100&page=1', '/v1/admin/support/assignees', '/v1/admin/saved-replies']],
  ['Feature flags', ['/v1/admin/flags']],
  ['Releases', ['/v1/admin/releases', '/v1/admin/extension-publications']],
  ['Product plans', ['/v1/admin/plans']],
  ['Administrators', ['/v1/admin/admins']],
  ['Audit log', ['/v1/admin/audit?size=100']],
  ['System', ['/v1/admin/system/config', '/v1/admin/system/health']],
]

test.each(visits)('%s asks the server again on every visit and once per visit', async (page, paths) => {
  const server = start()
  await screen.findByRole('navigation', { name: 'Admin sections' })
  await settled()
  for (const from of ['Users', 'Users', page]) {
    if (from !== page) await openSection(from)
    await settled()
    server.forget()
    await openSection(page)
    await settled()
    expect(server.reads().sort()).toEqual([...paths].sort())
  }
})

test('a change on a page reads that page once more', async () => {
  const server = start()
  await openSection('Feature flags')
  await screen.findByLabelText('Public download setting')
  server.forget()
  await choose('Public download setting', 'true')
  await screen.findByText('Feature flag updated live.')
  expect(server.reads().filter((path) => path !== '/v1/admin/auth/csrf')).toEqual(['/v1/admin/flags'])
  await lookUp('account-one@example.invalid')
  await screen.findByRole('button', { name: 'Grant beta' })
  await settled()
  server.forget()
  await press('Grant beta')
  await screen.findByText('User account updated and the action was audited.')
  await settled()
  expect(server.reads()).toEqual(['/v1/admin/users?query=account-one%40example.invalid', '/v1/admin/users/account-one'])
})
