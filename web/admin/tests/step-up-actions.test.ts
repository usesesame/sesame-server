import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { AdminAccount, Role, User } from '../src/lib/types'
import { FakeAdminServer, account, lookUp, openSection, openTicket, press, signOutAndIn, staff, ticket, type } from './fakeAdminServer'
import { pick } from './choices'

type Action = { name: string; sends: string; body?: unknown; role?: Role; account?: Partial<User>; mailTest?: boolean; admins?: AdminAccount[]; run: () => Promise<unknown> }

async function confirmStrip(action: string) {
  await fireEvent.click(within(await screen.findByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: action }))
}

async function choose(label: string, value: string) {
  await pick(await screen.findByLabelText(label), value)
}

async function onAccount(...steps: (() => Promise<unknown>)[]) {
  await lookUp('account-one@example.invalid')
  for (const step of steps) await step()
}

const ends = new Date(Date.now() + 5 * 60 * 60 * 1000)
ends.setSeconds(0, 0)
const endsField = new Date(ends.getTime() - ends.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
const withheld: Partial<User> = { suspendedAt: '2026-12-01T00:00:00Z', suspendedReason: 'reason_withheld', suspendedUntil: new Date(Date.now() + 60 * 60 * 1000).toISOString() }
const paused = { address: 'one@mail.example.invalid', outboundEnabled: false, outboundPausedReason: 'staff_reason_withheld', outboundPausedUntil: withheld.suspendedUntil }
const manualLicence: Partial<User> = { licences: [{ id: 'licence-one', product: 'sync', source: 'manual', status: 'active', issuedAt: '2026-01-01T00:00:00Z' }] }
const user = '/v1/admin/users/account-one'

const unusedLink = { id: 'e'.repeat(64), createdAt: '2026-12-01T00:00:00Z', expiresAt: '2026-12-30T00:00:00Z', bound: false }

const actions: Action[] = [
  { name: 'granting beta', sends: `POST ${user}/beta`, run: () => onAccount(() => press('Grant beta')) },
  { name: 'revoking beta', sends: `DELETE ${user}/beta`, account: { betaAccess: true }, run: () => onAccount(() => press('Revoke beta')) },
  { name: 'revoking sessions', sends: `DELETE ${user}/sessions`, run: () => onAccount(() => press('Revoke sessions'), () => confirmStrip('Revoke all sessions')) },
  { name: 'warning a person', sends: `POST ${user}/warn`, body: { reason: 'spam' }, run: () => onAccount(() => press('Warn'), () => choose('Reason, shown in the warning', 'spam'), () => confirmStrip('Send warning')) },
  { name: 'pausing outgoing mail', sends: `POST ${user}/mail-outbound`, body: { reason: 'person_asked' }, run: () => onAccount(() => press('Pause outgoing mail'), () => choose('Reason', 'person_asked'), () => confirmStrip('Pause outgoing mail')) },
  { name: 'resuming outgoing mail', sends: `DELETE ${user}/mail-outbound`, account: { mailbox: paused }, run: () => onAccount(() => press('Resume outgoing mail'), () => confirmStrip('Resume outgoing mail')) },
  { name: 'extending a mail pause', sends: `POST ${user}/mail-outbound/extend`, body: { endsAt: ends.toISOString() }, account: { mailbox: paused }, run: () => onAccount(() => press('Extend mail pause'), () => type('Ends', endsField), () => confirmStrip('Extend mail pause')) },
  { name: 'suspending an account', sends: `POST ${user}/suspend`, body: { reason: 'abuse', details: 'Fictional facts.' }, run: () => onAccount(() => press('Suspend'), () => choose('Reason', 'abuse'), () => type('Facts for the statement, optional', 'Fictional facts.'), () => confirmStrip('Suspend account')) },
  { name: 'lifting a suspension', sends: `DELETE ${user}/suspend`, account: withheld, run: () => onAccount(() => press('Unsuspend')) },
  { name: 'extending a suspension', sends: `POST ${user}/suspend/extend`, body: { endsAt: ends.toISOString() }, account: withheld, run: () => onAccount(() => press('Extend suspension'), () => type('Ends', endsField), () => confirmStrip('Extend suspension')) },
  { name: 'deleting an account', sends: `DELETE ${user}`, run: () => onAccount(() => press('Delete account'), () => confirmStrip('Delete permanently')) },
  { name: 'revoking a device', sends: `DELETE ${user}/devices/device-account-one`, run: () => onAccount(() => press('Revoke'), () => confirmStrip('Revoke device')) },
  { name: 'granting Sync', sends: `POST ${user}/sync-licence`, body: {}, role: 'billing', run: () => onAccount(() => press('Grant Sync'), () => confirmStrip('Grant Sync')) },
  { name: 'ending Sync', sends: `DELETE ${user}/sync-licence`, role: 'billing', account: manualLicence, run: () => onAccount(() => press('End Sync'), () => confirmStrip('End Sync')) },
  { name: 'refunding a payment', sends: `POST ${user}/billing/refund`, body: { action: 'refund_end', reason: 'goodwill', invoiceId: 'in_fictional0001' }, role: 'billing', run: () => onAccount(() => press('Refund the latest payment'), async () => fireEvent.click(await screen.findByLabelText('End the plan now')), () => choose('Reason, shown only to staff', 'goodwill'), () => confirmStrip('Refund payment')) },
  { name: 'joining the owner update ring', sends: `POST ${user}/owner-release`, run: () => onAccount(() => press('Add to owner update ring')) },
  { name: 'creating a sign-up link', sends: 'POST /v1/admin/invites', body: { expiresInHours: 72 }, role: 'support', run: async () => { await openSection('Accounts'); await press('Create invite link') } },
  { name: 'changing registration', sends: 'PATCH /v1/admin/flags/registration_mode', body: { value: 'closed' }, role: 'ops', run: async () => { await openSection('Feature flags'); await choose('Registration setting', 'closed'); await confirmStrip('Apply change') } },
  { name: 'pausing Mail test registration', sends: 'PATCH /v1/admin/flags/registration_mode', body: { value: 'closed', mailTestUpdatedAt: '2026-09-01T00:00:00Z' }, role: 'ops', mailTest: true, run: async () => { await openSection('Feature flags'); await choose('Mail test registration setting', 'closed'); await confirmStrip('Pause registration') } },
  { name: 'switching a flag', sends: 'PATCH /v1/admin/flags/public_download', body: { value: 'true' }, role: 'ops', run: async () => { await openSection('Feature flags'); await choose('Public download setting', 'true') } },
  { name: 'saving a plan', sends: 'PATCH /v1/admin/plans/plan-sync', body: { id: 'plan-sync', name: 'Sesame Sync', price: '2.00 EUR', annualPrice: '10.00 EUR', billing: 'monthly', description: 'Keeps desktops in step.', available: true, includes: [] }, role: 'billing', run: async () => { await openSection('Plans'); await type('Price', '2.00 EUR'); await press('Save plan') } },
  { name: 'publishing a release', sends: 'POST /v1/admin/releases/release-draft/publish', body: { expectedManifestRevision: 4 }, role: 'ops', run: async () => { await openSection('Releases'); await press('Publish'); await confirmStrip('Publish now') } },
  { name: 'changing a rollout', sends: 'POST /v1/admin/releases/release-live/rollout', body: { expectedManifestRevision: 4, rolloutPercent: 25 }, role: 'ops', run: async () => { await openSection('Releases'); await type('Rollout percentage', '25'); await press('Set rollout') } },
  { name: 'stopping a release', sends: 'POST /v1/admin/releases/release-live/emergency-stop', body: { expectedManifestRevision: 4 }, role: 'ops', run: async () => { await openSection('Releases'); await press('Emergency stop'); await confirmStrip('Stop now') } },
  { name: 'withdrawing a release', sends: 'POST /v1/admin/releases/release-live/withdraw', body: { expectedManifestRevision: 4 }, role: 'ops', run: async () => { await openSection('Releases'); await press('Withdraw'); await confirmStrip('Withdraw release') } },
  { name: 'showing the extension', sends: 'PATCH /v1/admin/flags/browser_extension_visible', body: { value: 'true' }, role: 'ops', run: async () => { await openSection('Releases'); await choose('Show the Chrome extension on the website', 'true') } },
  { name: 'moving a store package on', sends: 'POST /v1/admin/extension-publications/publication-test/transition', body: { expectedStateRevision: 1, to: 'uploaded', evidence: {} }, role: 'ops', run: async () => { await openSection('Releases'); await fireEvent.click(await screen.findByText('Mark uploaded')); await fireEvent.click(document.querySelector('.package-records .confirm-actions button')!) } },
  { name: 'recording a store package', sends: 'POST /v1/admin/extension-publications', body: { store: 'chrome', version: '0.2.0', packageSha256: 'd'.repeat(64), filename: 'fictional.zip', packageBytes: 42 }, role: 'ops', run: async () => { await openSection('Releases'); await type('Version', '0.2.0'); await type('Package sha256', 'd'.repeat(64)); await type('Package bytes', '42'); await type('File name', 'fictional.zip'); await fireEvent.click(screen.getByText('Record built package')) } },
  { name: 'revoking a sign-up link', sends: `DELETE /v1/admin/invites/${unusedLink.id}`, role: 'support', mailTest: true, run: async () => { await openSection('Accounts'); await press('Revoke link eeeeeeeeeeee'); await confirmStrip('Revoke link') } },
  { name: 'inviting an administrator', sends: 'POST /v1/admin/admins', body: { email: 'new@example.invalid', role: 'support' }, run: async () => { await openSection('Administrators'); await type('Administrator email', 'new@example.invalid'); await press('Create setup link') } },
  { name: 'changing a role', sends: 'PATCH /v1/admin/admins/admin-ops', body: { role: 'billing', suspended: false }, run: async () => { await openSection('Administrators'); await choose('Role for ops@example.invalid', 'billing'); await confirmStrip('Change role') } },
  { name: 'suspending an administrator', sends: 'PATCH /v1/admin/admins/admin-ops', body: { role: 'ops', suspended: true }, run: async () => { await openSection('Administrators'); await fireEvent.click((await screen.findAllByRole('button', { name: 'Suspend' }))[1]) } },
  { name: 'letting a suspended administrator back in', sends: 'PATCH /v1/admin/admins/admin-ops', body: { role: 'ops', suspended: false }, admins: [staff('super'), staff('ops', { suspended: true })], run: async () => { await openSection('Administrators'); await press('Unsuspend') } },
  { name: 'deleting an administrator', sends: 'DELETE /v1/admin/admins/admin-ops', run: async () => { await openSection('Administrators'); await fireEvent.click((await screen.findAllByRole('button', { name: 'Delete' }))[1]); await confirmStrip('Delete administrator') } },
  { name: 'releasing a held report', sends: 'POST /v1/admin/support/ticket-held/release', body: {}, role: 'support', run: async () => { await openSection('Support'); await openTicket('ticket-held'); await press('Release report'); await confirmStrip('Release report') } },
]

function serve(action: Pick<Action, 'role' | 'account' | 'mailTest' | 'admins'>) {
  const server = new FakeAdminServer(action.role ?? 'super')
  server.accounts = [account('account-one', action.account)]
  server.tickets = [ticket('ticket-held', { category: 'abuse', abuseDecisionOutcome: 'referred', abuseDecidedAt: '2026-11-22T09:00:00Z' })]
  server.mailTestInvites = action.mailTest === true
  server.routes['GET /v1/admin/invites'] = () => ({ invites: [unusedLink], more: false })
  if (action.mailTest) server.routes['GET /v1/admin/flags'] = () => ({ flags: [{ key: 'registration_mode', value: 'invite', updatedAt: '2026-09-01T00:00:00Z' }], mailTestRegistration: true })
  if (action.admins) server.routes['GET /v1/admin/admins'] = () => ({ admins: action.admins })
  server.stepUpNeeded = true
  render(App)
  return server
}

const settled = () => new Promise((resolve) => setTimeout(resolve, 10))
const line = (call: { method: string; path: string }) => `${call.method} ${call.path}`

async function confirmIdentity() {
  await type('Admin password', 'fictional-admin-password-123')
  const dialog = within(screen.getByRole('dialog', { name: 'Confirm it is you' }))
  await fireEvent.input(dialog.getByLabelText('Six-digit code'), { target: { value: '123456' } })
  await fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test.each(actions)('$name is not sent again when the confirmation is cancelled', async (action) => {
  const server = serve(action)
  await action.run()
  const dialog = await screen.findByRole('dialog', { name: 'Confirm it is you' })
  expect(server.changes().map(line)).toEqual([action.sends])
  await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await settled()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(server.changes()).toHaveLength(1)
  expect(server.stepUps).toBe(0)
})

test.each(actions)('$name is sent once more, unchanged, after the confirmation', async (action) => {
  const server = serve(action)
  await action.run()
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await confirmIdentity()
  await waitFor(() => expect(server.changes()).toHaveLength(2))
  await settled()
  expect(server.changes()).toEqual([1, 2].map(() => ({ method: action.sends.split(' ')[0], path: action.sends.split(' ')[1], ...(action.body === undefined ? {} : { body: action.body }) })))
  expect(server.stepUps).toBe(1)
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('cancelling the confirmation leaves Mail test registration as it was, without reading it again or reporting an error', async () => {
  const pausing = actions.find((action) => action.name === 'pausing Mail test registration')!
  const server = serve(pausing)
  await pausing.run()
  const dialog = await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await settled()
  expect(server.sent('GET', '/v1/admin/flags')).toHaveLength(1)
  expect((screen.getByLabelText('Mail test registration setting') as HTMLButtonElement).value).toBe('invite')
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  expect(screen.queryByText(/could not confirm/)).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('Escape on a change that waits to be confirmed sends nothing', async () => {
  const server = serve({})
  await onAccount(() => press('Delete account'))
  const action = within(await screen.findByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Delete permanently' })
  action.focus()
  for (const type of ['keyDown', 'keyUp'] as const) await fireEvent[type](action, { key: 'Escape' })
  await settled()
  expect(server.changes()).toEqual([])
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('Escape cancels the confirmation, but not while it is being checked', async () => {
  const server = serve({})
  await onAccount(() => press('Grant beta'))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await fireEvent.keyDown(window, { key: 'Escape' })
  expect(screen.queryByRole('dialog')).toBeNull()
  await settled()
  expect(server.changes()).toHaveLength(1)

  await press('Grant beta')
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  server.routes['POST /v1/admin/auth/step-up'] = () => new Promise(() => {})
  await confirmIdentity()
  await fireEvent.keyDown(window, { key: 'Escape' })
  expect(screen.getByRole('dialog', { name: 'Confirm it is you' })).toBeTruthy()
})

test('signing out with a confirmation open drops it, and the next administrator confirms only their own action', async () => {
  const server = serve({})
  server.nextSignIn = { ...server.signedIn, id: 'admin-next', email: 'next@example.invalid' }
  await onAccount(() => press('Grant beta'))
  const dialog = await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await fireEvent.input(within(dialog).getByLabelText('Admin password'), { target: { value: 'previous-password' } })
  await signOutAndIn()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(server.changes()).toHaveLength(1)

  await openSection('Plans')
  await press('Save plan')
  const own = await screen.findByRole('dialog', { name: 'Confirm it is you' })
  expect((within(own).getByLabelText('Admin password') as HTMLInputElement).value).toBe('')
  await confirmIdentity()
  expect(await screen.findByText('Sesame Sync saved.')).toBeTruthy()
  expect(server.changes().map(line)).toEqual([`POST ${user}/beta`, 'PATCH /v1/admin/plans/plan-sync', 'PATCH /v1/admin/plans/plan-sync'])
})
