import { fireEvent, screen, within } from '@testing-library/svelte'
import { vi } from 'vitest'
import type { AdminAccount, DiagnosticsReport, ExtensionPublication, Flag, LiveMailReport, OperationalSnapshot, Permission, Plan, ProjectNumbers, Release, Role, SavedReply, TicketDetail, User } from '../src/lib/types'

export type Call = { method: string; path: string; body?: unknown }
export type Route = (call: Call) => unknown

const permissions: Record<Role, Permission[]> = {
  super: ['users:read', 'users:manage', 'users:delete', 'flags:manage', 'releases:write', 'plans:write', 'licences:write', 'admins:manage', 'audit:all', 'mail:retry', 'mail:control', 'system:read', 'support:manage', 'support:read', 'diagnostics:read'],
  support: ['users:read', 'users:manage', 'support:manage', 'support:read', 'diagnostics:read'],
  ops: ['flags:manage', 'releases:write', 'system:read'],
  billing: ['users:read', 'plans:write', 'licences:write'],
  readonly: ['users:read', 'audit:all', 'system:read', 'support:read'],
}

export function staff(role: Role, overrides: Partial<AdminAccount> = {}): AdminAccount {
  return { id: `admin-${role}`, email: `${role}@example.invalid`, role, mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', lastLoginAt: '2026-12-01T08:00:00Z', permissions: permissions[role], ...overrides }
}

export function ticket(id: string, overrides: Partial<TicketDetail> = {}): TicketDetail {
  return {
    id, email: `${id}@example.invalid`, subject: `Subject of ${id}`, status: 'open', priority: 'normal', category: 'account', appVersion: '0.8.0', diagnosticCode: '', browserIntegration: '', requestId: '', messageCount: 1,
    createdAt: '2026-11-20T09:00:00Z', updatedAt: '2026-11-20T10:00:00Z', slaDueAt: '2026-11-21T09:00:00Z', slaBreached: false,
    accountId: `account-of-${id}`, messages: [{ id: `message-${id}`, authorRole: 'user', body: `Message in ${id}.`, sentViaEmail: false, createdAt: '2026-11-20T09:00:00Z' }], notes: [],
    ...overrides,
  }
}

export function account(id: string, overrides: Partial<User> = {}): User {
  return {
    id, username: id, email: `${id}@example.invalid`, emailVerified: true, ready: true, betaAccess: false, createdAt: '2026-08-01T00:00:00Z', sessionCount: 1, deviceCount: 1,
    sessions: [{ id: `session-${id}`, label: `Browser of ${id}`, createdAt: '2026-08-02T00:00:00Z', lastSeenAt: '2026-08-03T00:00:00Z', expiresAt: '2026-09-03T00:00:00Z' }],
    devices: [{ id: `device-${id}`, name: `Laptop of ${id}`, connectedAt: '2026-08-04T00:00:00Z', expiresAt: '2027-08-04T00:00:00Z' }],
    licences: [], mailbox: { address: `${id}@mail.example.invalid`, outboundEnabled: true, sending: { usual: { hour: 30, day: 150 }, limit: { hour: 30, day: 150 }, sent: { hour: 12, day: 64 } } },
    ...overrides,
  }
}

export const report: DiagnosticsReport = {
  reportCode: 'SD-7K2MQ-X9P4T', tiedBy: 'desktop', accountId: 'account-of-ticket-report', appVersion: '0.8.0', platform: 'linux', syncState: 'paused', droppedLines: 3,
  events: [{ timestamp: 1700000000, session: 'aa11', operation: 'sync.push', code: 'SYNC-1', level: 'error' }, { timestamp: 1700000100, session: 'aa11', operation: 'sync.pull', code: 'SYNC-2', level: 'info', crashSite: 'sync.rs:10' }],
  createdAt: '2026-11-20T09:00:00Z', expiresAt: '2026-12-20T09:00:00Z',
}

export function release(id: string, overrides: Partial<Release> = {}): Release {
  return {
    id, channel: 'beta', platform: 'windows', architecture: 'x86_64', version: '0.8.1', url: 'https://downloads.example.invalid/Sesame.exe', sha256: 'a'.repeat(64), signature: 's'.repeat(64), signingKeyId: 'test-key', supportedWindows: 'Windows 10', releaseNotesUrl: 'https://example.invalid/releases', rollbackNotice: '', status: 'draft', rolloutPercent: 100, updateEnabled: true, killSwitch: false, manifestRevision: 4, releaseSetDigest: 'b'.repeat(64), artifacts: [], publicationBlockers: [],
    audit: [{ id: 5, adminEmail: 'ops@example.invalid', action: 'release.publish', targetType: 'release', detail: {}, createdAt: '2026-11-01T00:00:00Z' }],
    ...overrides,
  }
}

const publication: ExtensionPublication = { id: 'publication-test', store: 'chrome', version: '0.1.0', packageSha256: 'c'.repeat(64), packageBytes: 48213, filename: 'sesame-extension-0.1.0-chrome.zip', status: 'built', evidence: {}, stateRevision: 1, createdAt: '2026-09-07T00:00:00Z', updatedAt: '2026-09-07T00:00:00Z', audit: [] }

export const health: OperationalSnapshot = {
  api: { status: 'ready' }, version: { version: '0.7.11', commit: 'abc123' }, schema: { status: 'ready', version: '36' }, database: { status: 'ready', timedOut: false }, releasePipeline: { status: 'ready' }, artifactDelivery: { status: 'not_configured' }, emailOutbox: { status: 'ready', pending: 2, failed: 0 }, maintenance: { status: 'ready', lastRunAt: '2026-12-01T10:00:00Z' },
}

const numbers: ProjectNumbers = {
  accounts: 12, verifiedAccounts: 11, newAccounts30d: 3, webActive30d: 4, desktopsLinked: 6, desktopsActive7d: 5, syncVaults: 3, syncLicences: 2, platforms: [{ name: 'linux', count: 4 }, { name: 'windows', count: 2 }], versions: [{ name: '0.8.0', count: 6 }],
  days: [15, 8, 1].map((ago, index) => ({ day: new Date(Date.now() - ago * 86_400_000).toISOString().slice(0, 10), accounts: 10 + index, verifiedAccounts: 9, newAccounts: 1, webActive30d: 4, desktopsLinked: 6, desktopsActive7d: 5, syncVaults: 3, syncLicences: 2, newTickets: 0 })),
}

const plan: Plan = { id: 'plan-sync', name: 'Sesame Sync', price: '1.00 EUR', annualPrice: '10.00 EUR', billing: 'monthly', description: 'Keeps desktops in step.', available: true, includes: [] }

export const savedReply: SavedReply = { id: 'saved-test', title: 'Ask for a version', body: 'Which version do you use?', createdAt: '2026-08-01T00:00:00Z', updatedAt: '2026-08-01T00:00:00Z' }

export const refundPreview = { payment: { invoiceId: 'in_fictional0001', status: 'paid', amountMinor: 1000, refundableMinor: 1000, currency: 'eur', paidAt: '2026-11-02T10:00:00Z', disputed: false, alreadyRefunded: false, refundablePayments: 1 }, periodEnd: '2027-11-02T10:00:00Z', withdrawn: false, canKeepSync: true }

const billing = { plan: { state: 'active', status: 'active', interval: 'yearly', currentPeriodEnd: '2027-11-02T10:00:00Z', cancelAtPeriodEnd: false, startedAt: '2026-11-02T10:00:00Z' }, subscriptions: [], refusals: [], refunds: [], invoices: [], invoicesUnavailable: false }

export class FakeAdminServer {
  calls: Call[] = []
  signedIn: AdminAccount
  nextSignIn: AdminAccount = staff('support', { id: 'admin-next', email: 'next@example.invalid' })
  profile: 'operator' | 'project' = 'project'
  billing = true
  mailTestInvites = false
  stepUpNeeded = false
  stepUps = 0
  tickets = [ticket('ticket-one'), ticket('ticket-two')]
  accounts = [account('account-one'), account('account-two')]
  routes: Record<string, Route> = {}

  constructor(role: Role) {
    this.signedIn = staff(role)
    vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => this.answer(String(input), init))
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  }

  sent(method: string, path?: string) {
    return this.calls.filter((call) => call.method === method && (!path || call.path === path))
  }

  reads() {
    return this.sent('GET').map((call) => call.path)
  }

  changes() {
    return this.calls.filter((call) => call.method !== 'GET' && !call.path.startsWith('/v1/admin/auth/'))
  }

  forget() {
    this.calls = []
  }

  private async answer(input: string, init?: RequestInit) {
    const url = new URL(input, 'https://admin.example.invalid')
    const method = (init?.method ?? 'GET').toUpperCase()
    const call: Call = { method, path: url.pathname + url.search }
    if (typeof init?.body === 'string') call.body = JSON.parse(init.body)
    this.calls.push(call)
    const guarded = method !== 'GET' && !url.pathname.startsWith('/v1/admin/auth/')
    if (guarded && this.stepUpNeeded) return this.respond(refusal(403, 'admin_step_up_required', 'Confirm it is you to continue.'))
    const own = this.routes[`${method} ${url.pathname}`]
    return this.respond(await (own ? own(call) : this.usual(method, url)))
  }

  private respond(body: unknown) {
    if (body instanceof Response) return body
    return body === undefined ? new Response(null, { status: 204 }) : Response.json(body)
  }

  private usual(method: string, url: URL): unknown {
    const path = url.pathname.replace('/v1/admin/', '')
    if (path === 'auth/csrf') return { token: 'csrf-test' }
    if (path === 'auth/me') return this.identity()
    if (path === 'auth/login') {
      this.signedIn = this.nextSignIn
      return this.identity()
    }
    if (path === 'auth/step-up') {
      this.stepUps += 1
      this.stepUpNeeded = false
      return {}
    }
    if (method !== 'GET') return this.change(path)
    if (path === 'overview') return this.overview()
    if (path === 'support') return { tickets: this.tickets, total: this.tickets.length }
    if (path === 'support/assignees') return { assignees: [{ id: 'admin-support', email: 'support@example.invalid' }] }
    if (path.startsWith('support/')) return { ticket: this.tickets.find((item) => item.id === path.slice(8)), mail: { deliveryConfigured: true, staffNotifyConfigured: true } }
    if (path === 'saved-replies') return { savedReplies: [savedReply] }
    if (path.startsWith('diagnostics/')) return { report }
    if (path === 'users') return { users: this.accounts.filter((item) => item.email === url.searchParams.get('query') || url.searchParams.get('query') === 'both') }
    if (path.endsWith('/billing/refund')) return refundPreview
    if (path.endsWith('/billing')) return { billing }
    if (path.startsWith('users/')) return { user: this.accounts.find((item) => item.id === path.slice(6)) }
    if (path === 'flags') return { flags: [{ key: 'registration_mode', value: 'invite', updatedAt: '2026-09-01T00:00:00Z' }, { key: 'public_download', value: 'false', updatedAt: '2026-09-01T00:00:00Z' }] satisfies Flag[] }
    if (path === 'plans') return { plans: [plan] }
    if (path === 'releases') return { releases: [release('release-draft'), release('release-live', { status: 'published', platform: 'linux', version: '0.8.0' })] }
    if (path === 'extension-publications') return { publications: [publication], chrome: { listingUrl: '', visible: false, public: [] } }
    if (path === 'admins') return { admins: [staff('super'), staff('ops', { mfaVerified: false, lastLoginAt: undefined })] }
    if (path === 'audit' || path === 'audit/me') return { entries: [{ id: 1, adminEmail: this.signedIn.email, action: 'user.suspend', targetType: 'account', targetId: 'account-one', detail: {}, createdAt: '2026-11-01T00:00:00Z' }] }
    if (path === 'system/health') return health
    if (path === 'mail/health') return { configured: false } satisfies LiveMailReport
    if (path === 'mail/people') return { people: [], more: false }
    if (path === 'system/config') return { supportNotifyEmailConfigured: true, emailDeliveryConfigured: true }
    return refusal(404, 'not_found', 'Not found.')
  }

  private overview() {
    const { role, permissions } = this.signedIn
    const support = permissions.includes('support:read')
    return {
      overview: {
        ...(permissions.includes('users:read') && { users: 12, newUsersThisWeek: 2, betaUsers: 3, unverifiedUsers: 1, suspendedUsers: 0 }),
        ...(support && { openTickets: 2, unassignedTickets: 1, urgentTickets: 0, overdueTickets: 1 }),
        ...(['super', 'readonly'].includes(role) && { activeAdminSessions: 1 }),
      },
      ...(permissions.includes('users:read') && { numbers: support ? numbers : { ...numbers, days: numbers.days.map((day) => ({ ...day, newTickets: undefined })) } }),
    }
  }

  private identity() {
    return { admin: this.signedIn, deploymentProfile: this.profile, billing: this.billing, mailTestInvites: this.mailTestInvites }
  }

  private change(path: string): unknown {
    const [group, id, action] = path.split('/')
    if (group === 'support') {
      const found = this.tickets.find((item) => item.id === id)
      if (action === 'reply' || action === 'decision') return { ticket: found, emailSent: true }
      if (action === 'notes') return { note: { id: 'note-new', adminEmail: this.signedIn.email, body: 'Note.', createdAt: '2026-12-01T00:00:00Z' } }
    }
    if (path === 'invites') return { inviteUrl: 'https://account.example.invalid/register?invite=fictional', expiresAt: '2026-12-30T00:00:00Z' }
    if (path === 'admins') return { setupUrl: 'https://admin.example.invalid/?token=fictional' }
    if (action === 'billing') return { refund: { action: 'refund_end', amountMinor: 1000, currency: 'eur', alreadyRefunded: false, refundPending: false } }
    return undefined
  }
}

export function refusal(status: number, code: string, message: string) {
  return Response.json({ error: { code, message } }, { status })
}

export async function openSection(name: string) {
  const menu = within(await screen.findByRole('navigation', { name: 'Admin sections' }))
  await fireEvent.click(menu.getByRole('button', { name }))
}

export async function type(label: string, value: string) {
  await fireEvent.input(await screen.findByLabelText(label), { target: { value } })
}

export async function press(name: string | RegExp) {
  await fireEvent.click(await screen.findByRole('button', { name }))
}

export async function lookUp(query: string) {
  await openSection('Accounts')
  await type('Find a user', query)
  await press('Find')
}

export async function openTicket(id: string) {
  await fireEvent.click(await screen.findByRole('button', { name: new RegExp(`^Open ticket Subject of ${id} from`) }))
  await screen.findByRole('heading', { level: 2, name: `Subject of ${id}` })
}

export async function signOutAndIn() {
  await press('Sign out')
  await type('Email', 'next@example.invalid')
  await type('Password', 'fictional password')
  await type('Six-digit code', '123456')
  await press('Sign in')
  await screen.findByRole('navigation', { name: 'Admin sections' })
}
