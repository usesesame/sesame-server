import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, describe, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Role } from '../src/lib/types'
import { deferred } from './deferred'
import { FakeAdminServer, account, lookUp, openSection, openTicket, press, refundPreview, refusal, signOutAndIn, staff, ticket, type } from './fakeAdminServer'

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
