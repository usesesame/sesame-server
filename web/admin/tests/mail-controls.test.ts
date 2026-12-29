import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import { heldBackState, isLower, limitProblem } from '../src/lib/mail/limits'
import { liveMailNews } from '../src/lib/mail/readings'
import type { HeldBackPerson, LiveMailReport, OutgoingPause, Role, Sending } from '../src/lib/types'
import { FakeAdminServer, account, lookUp, openSection, press, refusal } from './fakeAdminServer'

const PAUSE = '/v1/admin/mail/outgoing-pause'
const usual = { hour: 30, day: 150 }
const later = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString()

function start(role: Role = 'super', people: HeldBackPerson[] = []) {
  const server = new FakeAdminServer(role)
  let pause: OutgoingPause | null = null
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: pause })
  server.routes[`POST ${PAUSE}`] = (call) => { pause = { startedAt: later(0), endsAt: later((call.body as { hours: number }).hours) } }
  server.routes[`DELETE ${PAUSE}`] = () => { pause = null }
  server.routes['GET /v1/admin/mail/people'] = () => ({ people, more: false })
  render(App)
  return server
}

const outside = () => within(screen.getByRole('region', { name: 'Mail to outside addresses' }))

async function openAccount(server: FakeAdminServer, sending: Partial<Sending> = {}, outboundEnabled = true) {
  server.accounts = [account('mira', { mailbox: { address: 'mira@mail.example.invalid', outboundEnabled, sending: { usual, limit: usual, sent: { hour: 12, day: 64 }, ...sending } } })]
  await lookUp('mira@example.invalid')
  await screen.findByText('Laptop of mira')
}

async function enter(label: string, value: string) {
  const field = screen.getByLabelText(label)
  await userEvent.clear(field)
  if (value) await userEvent.type(field, value)
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('pauses mail for everyone, changes the end and resumes it', async () => {
  const server = start()
  await openSection('Mail')
  await screen.findByText('Goes out as usual')
  await press('Pause for everyone')
  expect(server.changes()).toEqual([])
  expect(outside().getByText(/Mail that is already on its way still goes out/)).toBeTruthy()
  await userEvent.selectOptions(outside().getByLabelText('Ends by itself after'), '3 hours')
  await press('Pause for everyone')
  await outside().findByText(/^Paused for everyone until/)
  expect(within(screen.getByRole('list', { name: 'Mail status' })).getByText(/^Sending is paused until/)).toBeTruthy()
  await press('Change end')
  await press('Change end')
  await waitFor(() => expect(server.changes().map(({ method, body }) => [method, body])).toEqual([['POST', { hours: 3 }], ['POST', { hours: 1 }]]))
  await press('Resume now')
  expect(server.sent('DELETE', PAUSE)).toEqual([])
  await press('Resume now')
  await outside().findByText('Goes out as usual')
  expect(server.sent('DELETE', PAUSE)).toHaveLength(1)
})

test('cancelling changes nothing, and a refused pause is not shown as active', async () => {
  const server = start()
  await openSection('Mail')
  await press('Pause for everyone')
  await press('Cancel')
  expect(server.changes()).toEqual([])
  server.routes[`POST ${PAUSE}`] = () => refusal(503, 'admin_action_unavailable', 'No change was committed.')
  await press('Pause for everyone')
  await press('Pause for everyone')
  await screen.findByText('No change was committed.')
  expect(outside().getByText('Goes out as usual')).toBeTruthy()
})

test('ops sees the pause without controls or names, and a server without Mail shows neither', async () => {
  const server = start('ops')
  await openSection('Mail')
  await screen.findByText('Goes out as usual')
  expect(screen.queryByRole('button', { name: 'Pause for everyone' })).toBeNull()
  expect(screen.queryByText('Paused or limited people')).toBeNull()
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false })
  await openSection('System')
  await openSection('Mail')
  await screen.findByText('Live Mail does not send its numbers to this server yet.')
  expect(screen.queryByRole('region', { name: 'Mail to outside addresses' })).toBeNull()
})

test('leads from a paused person to their account', async () => {
  const server = start('super', [{ accountId: 'account-two', username: 'jonas', paused: true, pausedReason: 'burst_rate_exceeded' }])
  await openSection('Mail')
  await press(/^jonas\s*Paused by the sending limits/)
  await screen.findByText('Laptop of account-two')
  expect(screen.getByRole('heading', { level: 1, name: 'Accounts' })).toBeTruthy()
  expect(server.sent('GET', '/v1/admin/users/account-two')).toHaveLength(1)
})

test('says when the list of people could not be loaded', async () => {
  const server = start()
  server.routes['GET /v1/admin/mail/people'] = () => refusal(503, 'x', 'Down')
  await openSection('Mail')
  await screen.findByText('The list could not be loaded.')
  server.routes['GET /v1/admin/mail/people'] = () => ({ people: [], more: false })
  await press('Try again')
  await screen.findByText(/^Nobody right now/)
})

test('raises a limit because the person asked', async () => {
  const server = start()
  await openAccount(server)
  expect(screen.getByText('Sent to 12 of 30 people in the last hour, 64 of 150 in the last day')).toBeTruthy()
  await press('Change sending limit')
  expect((screen.getByRole('button', { name: 'Raise limit' }) as HTMLButtonElement).disabled).toBe(true)
  await enter('An hour', '100')
  await enter('A day', '600')
  expect(screen.queryByLabelText('Reason')).toBeNull()
  await press('Raise limit')
  await waitFor(() => expect(server.changes()).toEqual([{ method: 'POST', path: '/v1/admin/users/mira/mail-limit', body: { hour: 100, day: 600, days: 7, reason: 'person_asked' } }]))
})

test('lowers a limit only with a reason for the statement', async () => {
  const server = start()
  await openAccount(server)
  await press('Change sending limit')
  await enter('An hour', '5')
  await enter('A day', '20')
  const lower = screen.getByRole('button', { name: 'Lower limit' }) as HTMLButtonElement
  expect(lower.disabled).toBe(true)
  expect(screen.getByText(/A statement of reasons email/)).toBeTruthy()
  await userEvent.selectOptions(screen.getByLabelText('Reason'), 'abuse')
  await userEvent.selectOptions(screen.getByLabelText('For'), '1 day')
  await userEvent.type(screen.getByLabelText('Facts for the statement, optional'), 'Fictional facts.')
  await press('Lower limit')
  await waitFor(() => expect(server.changes().map((call) => call.body)).toEqual([{ hour: 5, day: 20, days: 1, reason: 'abuse', details: 'Fictional facts.' }]))
})

test('does not offer a higher limit while the person is paused', async () => {
  const server = start()
  await openAccount(server, {}, false)
  await press('Change sending limit')
  await enter('A day', '600')
  expect(screen.getByText(/Resume outgoing mail before you raise the limit/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Raise limit' }) as HTMLButtonElement).disabled).toBe(true)
})

test('returns a person to the usual limit', async () => {
  const server = start()
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: later(48) })
  expect(screen.getByText(/^Own limit until .*, usually 30 an hour and 150 a day$/)).toBeTruthy()
  await press('Use usual limit')
  await userEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Use usual limit' }))
  await waitFor(() => expect(server.changes()).toEqual([{ method: 'DELETE', path: '/v1/admin/users/mira/mail-limit' }]))
})

test('support sees how much a person sent but cannot change the limit', async () => {
  const server = start('support')
  await openAccount(server)
  expect(screen.getByText(/^Sent to 12 of 30/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Change sending limit' })).toBeNull()
})

test.each([
  [null, 10, 'Enter whole numbers from 1.'], [1.5, 10, 'Enter whole numbers from 1.'], [0, 10, 'Enter whole numbers from 1.'], [251, 800, 'The most is 250 an hour.'], [100, 2001, 'The most is 2,000 a day.'],
  [20, 19, 'The day needs at least as many as the hour.'], [30, 150, 'That is the usual limit.'], [250, 2000, ''], [1, 1, ''],
])('a limit of %s an hour and %s a day says "%s"', (hour, day, text) => {
  expect(limitProblem(hour, day, usual)).toBe(text)
})

test('a limit is lower when either part is lower', () => {
  expect([isLower(31, 151, usual), isLower(29, 500, usual), isLower(100, 149, usual), isLower(30, 151, usual)]).toEqual([false, true, true, false])
})

test('puts a pause after what is broken and before what can wait', () => {
  const current = { sampledAt: later(0), freshForMs: 80_000, problems: ['overdue', 'backup'], overdueSeconds: 7200, backupAgeSeconds: 100_000 }
  const report = { configured: true, current, deletions: { waiting: 0 }, hours: [], outgoingPause: { startedAt: later(0), endsAt: later(1) } } as LiveMailReport
  expect(liveMailNews({ report, failed: false })?.map((news) => news.text)).toEqual([expect.stringMatching(/late$/), expect.stringMatching(/^Sending is paused until/), expect.stringMatching(/^Last backup/)])
  expect(liveMailNews({ report: { ...report, current: { ...current, problems: [] } } as LiveMailReport, failed: false })).toHaveLength(1)
  expect(liveMailNews({ report, failed: true })?.map((news) => news.text)).toEqual(['Could not be checked'])
})

test('describes why a person is held back', () => {
  expect(heldBackState({ accountId: 'a', paused: true, pausedReason: 'staff_abuse', limitUntil: later(5) })).toBe('Paused by staff, Abuse of the service')
  expect(heldBackState({ accountId: 'a', paused: true, pausedReason: 'staff_reason_withheld', pausedUntil: later(5) })).toMatch(/^Paused by staff, Reason withheld, until /)
  expect(heldBackState({ accountId: 'a', paused: false, limitUntil: later(5) })).toMatch(/^Own limit until /)
})
