import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Role } from '../src/lib/types'
import { SessionState, type PageState } from '../src/session/session.svelte'
import { pageNames, type Page } from '../src/shell/pages'
import { FakeAdminServer, account, lookUp, openSection, openTicket, staff, ticket } from './fakeAdminServer'

const requests: Record<string, string[]> = {
  Overview: ['/v1/admin/overview'],
  Support: ['/v1/admin/support?size=100&page=1', '/v1/admin/support/assignees', '/v1/admin/saved-replies'],
  Accounts: [],
  'Feature flags': ['/v1/admin/flags'],
  Releases: ['/v1/admin/releases', '/v1/admin/extension-publications'],
  Plans: ['/v1/admin/plans'],
  Administrators: ['/v1/admin/admins'],
  'Audit log': ['/v1/admin/audit/me?size=100'],
  Mail: ['/v1/admin/mail/health', '/v1/admin/mail/people'],
  System: ['/v1/admin/system/config', '/v1/admin/system/health'],
}
const projectPages = ['Releases', 'Plans', 'Mail']
const wholeAudit = ['/v1/admin/audit?size=100']
const withHealth = ['/v1/admin/overview', '/v1/admin/system/health', '/v1/admin/mail/health']

const roles: [Role, string[], Record<string, string[]>][] = [
  ['super', ['Overview', 'Support', 'Accounts', 'Mail', 'Releases', 'Feature flags', 'Plans', 'System', 'Administrators', 'Audit log'], { Overview: withHealth, 'Audit log': wholeAudit }],
  ['support', ['Overview', 'Support', 'Accounts', 'Audit log'], {}],
  ['ops', ['Overview', 'Mail', 'Releases', 'Feature flags', 'System', 'Audit log'], { Overview: withHealth, Mail: ['/v1/admin/mail/health'] }],
  ['billing', ['Overview', 'Accounts', 'Plans', 'Audit log'], {}],
  ['readonly', ['Overview', 'Support', 'Accounts', 'Mail', 'Releases', 'Feature flags', 'Plans', 'System', 'Administrators', 'Audit log'], { Overview: withHealth, 'Audit log': wholeAudit }],
]

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const settled = () => new Promise((resolve) => setTimeout(resolve, 5))

const onEveryServer = roles.flatMap(([role, pages, own]) => [
  { role, profile: 'project' as const, pages, own },
  { role, profile: 'operator' as const, pages: pages.filter((page) => !projectPages.includes(page)), own },
])

test.each(onEveryServer)('$role on the $profile profile sees only its own pages, and each page asks only for what that role may read', async ({ role, profile, pages, own }) => {
  const server = new FakeAdminServer(role)
  server.profile = profile
  render(App)
  const menu = within(await screen.findByRole('navigation', { name: 'Admin sections' }))
  expect(menu.getAllByRole('button').map((button) => button.textContent?.trim())).toEqual(pages)
  for (const page of [...pages.slice(1), 'Overview']) {
    await settled()
    server.forget()
    await openSection(page)
    const expected = (own[page] ?? requests[page]).filter((path) => profile === 'project' || path !== '/v1/admin/mail/health').sort()
    await waitFor(() => expect(server.reads().sort()).toEqual(expected))
    await settled()
    expect(server.reads().sort()).toEqual(expected)
    expect(screen.getByRole('heading', { level: 1, name: page })).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  }
})

test('on a phone More opens the rest of the menu, and Escape or choosing a page closes it', async () => {
  const server = new FakeAdminServer('super')
  render(App)
  const more = await screen.findByRole('button', { name: 'More' })
  const menu = document.querySelector('.sidebar')!
  const open = () => [more.getAttribute('aria-expanded'), menu.classList.contains('expanded')]
  expect(more.getAttribute('aria-controls')).toBe(document.querySelector('.nav-rest')?.id)
  expect(open()).toEqual(['false', false])
  await fireEvent.click(more)
  expect(open()).toEqual(['true', true])
  await fireEvent.keyDown(window, { key: 'Escape' })
  expect(open()).toEqual(['false', false])
  await fireEvent.click(more)
  await openSection('System')
  expect(open()).toEqual(['false', false])
  await fireEvent.click(more)
  await fireEvent.click(within(menu as HTMLElement).getByRole('button', { name: 'Sign out' }))
  expect(await screen.findByRole('button', { name: 'Sign in' })).toBeTruthy()
  expect(server.sent('POST', '/v1/admin/auth/logout')).toHaveLength(1)
})

const everyPage = Object.keys(pageNames) as Page[]

test.each(onEveryServer)('$role on the $profile profile cannot be moved to a page that its menu leaves out', async ({ role, profile, pages }) => {
  const steps: string[] = []
  const session = new SessionState()
  const watch = (page: Page): PageState => ({ enter: async () => { steps.push(`enter ${page}`) }, leave: () => { steps.push(`leave ${page}`) } })
  session.connect(Object.fromEntries(everyPage.map((page) => [page, watch(page)])) as Record<Page, PageState>)
  session.applyIdentity({ admin: staff(role), deploymentProfile: profile })
  await session.openPage('audit')
  expect(steps).toEqual(['leave overview', 'enter audit'])
  const turn = session.turn
  const refused = everyPage.filter((page) => !pages.includes(pageNames[page]))
  expect(refused).toHaveLength(everyPage.length - pages.length)
  for (const page of refused) await session.openPage(page)
  expect(session.page).toBe('audit')
  expect(session.turn).toBe(turn)
  expect(steps).toEqual(['leave overview', 'enter audit'])
})

function controls() {
  return [...document.querySelectorAll<HTMLButtonElement | HTMLInputElement>('main :is(button, select, input, textarea, summary)')].map((control) => {
    const label = control.labels?.[0]?.firstChild?.textContent?.trim() || control.labels?.[0]?.textContent
    const name = (control.getAttribute('aria-label') || label || control.textContent || control.getAttribute('placeholder') || '').replace(/\s+/g, ' ').trim()
    return control.disabled ? `${name}, off` : name
  })
}

const off = (names: string[]) => names.map((name) => `${name}, off`)

const filters = ['Search tickets', 'Filter by status', 'Filters', 'Filter by priority', 'Filter by category', 'Filter by assignment', 'Clear filters']
const queue = ['Saved replies', ...filters]
const handling = ['Back to queue', 'Ticket status', 'Ticket priority', 'Assigned administrator', 'Ticket details']
const replying = ['Insert a saved reply', 'Reply to user', ...off(['Post reply'])]
const notes = ['Internal notes', 'Internal note', ...off(['Add note'])]
const tickets = {
  Support: queue,
  'ticket-billing': [...queue, ...handling, ...replying, ...notes],
  'ticket-abuse': [...queue, ...handling, ...replying, 'Abuse decision outcome', 'Decision explanation', ...off(['Send decision']), ...notes],
  'ticket-held': [...queue, ...handling, ...replying, 'Release report', ...notes],
  'ticket-closed': [...queue, ...handling, ...notes],
}
const readTicket = [...filters, 'Back to queue', 'Ticket details', 'Internal notes']
const readTickets = { Support: filters, 'ticket-billing': readTicket, 'ticket-abuse': readTicket, 'ticket-held': readTicket, 'ticket-closed': readTicket }
const ticketTotals = ['2 open tickets', '1 overdue ticket', '1 unassigned ticket']
const table = (name: string) => `Show ${name} as a table`
const graph = ['4 weeks', '12 weeks', '6 months', ...['accounts', 'new accounts', 'desktops', 'website users in 30 days', 'sync', 'new tickets'].map(table)]
const health = ['DownloadsDelivery not configured', 'View system']
const mail = ['24 hours', '7 days', '30 days', ...['longest delay', 'most waiting to go out', 'mailbox storage', 'free disk space'].map(table)]
const noSearch = ['Find a user', ...off(['Find'])]
const opened = ['Find a user', 'Find', 'Close details']
const moderation = ['Grant beta', 'Revoke sessions', 'Warn', 'Pause outgoing mail', 'Suspend']
const links = ['Invite link lasts', 'Create invite link', 'Refresh links', 'Revoke link eeeeeeeeeeee']
const money = ['Grant Sync', 'Refund the latest payment']
const flags = ['Registration setting', 'Public download setting']
const extension = 'Show the Chrome extension on the website'
const releases = ['Publish', 'Rollout percentage', 'Set rollout', 'Emergency stop', 'Withdraw', extension, 'Package records', 'Mark uploaded', 'Store', 'Version', 'Package sha256', 'Package bytes', 'File name', ...off(['Record built package'])]
const plan = ['Name', 'Price', 'Annual price', 'Billing', 'Description', 'Available']
const ownAudit = ['Action', 'From', 'To', 'Apply filters']
const allAudit = ['Action', 'Admin ID', 'From', 'To', 'Apply filters', 'Export CSV']

const allowed: Record<string, Record<string, string[]>> = {
  super: {
    Overview: [...ticketTotals, ...health, ...graph], ...tickets,
    Accounts: [...noSearch, ...links], 'an account': [...opened, ...moderation.slice(0, -1), 'Change sending limit', 'Suspend', 'Delete account', 'Add to owner update ring', ...money, 'Revoke', ...links],
    'Feature flags': flags, Releases: releases, Plans: [...plan, 'Save plan'],
    Administrators: ['Administrator email', 'Role for the new administrator', ...off(['Create setup link']), 'Role for super@example.invalid', ...off(['Suspend', 'Delete']), 'Role for ops@example.invalid', 'Suspend', 'Delete'],
    'Audit log': allAudit, System: [], Mail: ['Pause for everyone', 'Find a person', ...mail],
  },
  support: { Overview: [...ticketTotals, ...graph], ...tickets, Accounts: [...noSearch, ...links], 'an account': [...opened, ...moderation, 'Revoke', ...links], 'Audit log': ownAudit },
  ops: { Overview: health, 'Feature flags': flags, Releases: releases, 'Audit log': ownAudit, System: [], Mail: mail },
  billing: { Overview: graph.filter((name) => name !== table('new tickets')), Accounts: noSearch, 'an account': [...opened, ...money], Plans: [...plan, 'Save plan'], 'Audit log': ownAudit },
  readonly: {
    Overview: [...ticketTotals, ...health, ...graph], ...readTickets, Accounts: noSearch, 'an account': opened,
    'Feature flags': off(flags), Releases: [...off([extension]), 'Package records'], Plans: off(plan),
    Administrators: off(['Role for super@example.invalid', 'Role for ops@example.invalid']), 'Audit log': allAudit, System: [], Mail: ['Find a person', ...mail],
  },
}

test.each(roles)('%s gets exactly these controls on every page', async (role, pages) => {
  const server = new FakeAdminServer(role)
  server.mailTestInvites = true
  server.tickets = [
    ticket('ticket-billing', { category: 'billing' }),
    ticket('ticket-abuse', { category: 'abuse' }),
    ticket('ticket-held', { category: 'abuse', abuseDecisionOutcome: 'referred', abuseDecidedAt: '2026-11-22T09:00:00Z' }),
    ticket('ticket-closed', { status: 'closed' }),
  ]
  server.routes['GET /v1/admin/mail/health'] = () => ({
    configured: true, outgoingPause: null, deletions: { waiting: 0 }, hours: [{ hour: new Date().toISOString(), readings: 1, queuedPeak: 0, overdueSecondsPeak: 0, mailboxBytes: 4096, diskFreeBytesMin: 140 }],
    current: { sampledAt: new Date().toISOString(), freshForMs: 80_000, problems: [], queued: 0, overdueSeconds: 0, mailboxBytes: 4096, diskUsedBytes: 60, diskTotalBytes: 200, backupAgeSeconds: 600, certificateDaysLeft: 40 },
  })
  server.routes['GET /v1/admin/invites'] = () => ({ invites: [{ id: 'e'.repeat(64), createdAt: '2026-12-01T00:00:00Z', expiresAt: '2026-12-30T00:00:00Z', bound: false }], more: false })
  render(App)
  await screen.findByRole('navigation', { name: 'Admin sections' })
  const seen: Record<string, string[]> = {}
  const look = async (name: string) => {
    await waitFor(() => expect(controls()).toEqual(allowed[role][name]))
    await settled()
    seen[name] = controls()
  }
  for (const page of pages) {
    await openSection(page)
    await look(page)
    if (page === 'Accounts') {
      await lookUp('account-one@example.invalid')
      await screen.findByText('Laptop of account-one')
      await look('an account')
    }
    if (page === 'Support') for (const id of ['ticket-billing', 'ticket-abuse', 'ticket-held', 'ticket-closed']) {
      await openTicket(id)
      await look(id)
    }
  }
  expect(seen).toEqual(allowed[role])
})

test('a billing ticket asks for no billing facts while billing is off', async () => {
  const server = new FakeAdminServer('support')
  server.tickets = [ticket('ticket-billing', { category: 'billing' })]
  const open = async () => {
    render(App)
    await openSection('Support')
    await waitFor(() => expect(server.reads()).toEqual(expect.arrayContaining(requests.Support)))
    server.forget()
    await openTicket('ticket-billing')
    await settled()
  }
  const facts = '/v1/admin/users/account-of-ticket-billing/billing'
  await open()
  await waitFor(() => expect(server.reads()).toContain(facts))
  expect(await screen.findByText('Billing for this account')).toBeTruthy()
  cleanup()
  server.billing = false
  await open()
  expect(screen.queryByText('Billing for this account')).toBeNull()
  expect(server.reads()).toEqual(['/v1/admin/support/ticket-billing'])
})

test('an account without sessions or devices says so', async () => {
  const server = new FakeAdminServer('super')
  server.accounts = [account('account-one', { sessions: [], devices: [] })]
  render(App)
  await lookUp('account-one@example.invalid')
  expect(await screen.findByText('No active sessions.')).toBeTruthy()
  expect(screen.getByText('No connected devices.')).toBeTruthy()
})

test('a server without the project profile neither asks for live Mail nor counts missing downloads as a problem', async () => {
  const server = new FakeAdminServer('super')
  server.profile = 'operator'
  render(App)
  const health = within(await screen.findByRole('region', { name: 'Health' }))
  expect(await health.findByText('Maintenance')).toBeTruthy()
  await settled()
  for (const name of ['Mail', 'Downloads']) expect(screen.queryByText(name)).toBeNull()
  expect(server.reads()).not.toContain('/v1/admin/mail/health')
  expect(screen.queryByText('Mail could not be checked.')).toBeNull()
  server.tickets = []
  server.routes['GET /v1/admin/overview'] = () => ({ overview: { users: 1, openTickets: 0, urgentTickets: 0, overdueTickets: 0, unassignedTickets: 0 } })
  await openSection('Overview')
  expect(await screen.findByRole('heading', { name: 'Nothing needs you' })).toBeTruthy()
})
