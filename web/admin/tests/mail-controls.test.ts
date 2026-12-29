import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import { heldBackNow, runningPause, wakeAtNextEnd, withLimitOfNow } from '../src/lib/mail/ending'
import { heldBackState, isHigher, isLower, limitProblem } from '../src/lib/mail/limits'
import { liveMailNews } from '../src/lib/mail/readings'
import type { HeldBackPerson, LiveMailReport, OutgoingPause, Role, Sending } from '../src/lib/types'
import { MailState } from '../src/pages/mailState.svelte'
import type { SessionState } from '../src/session/session.svelte'
import { FakeAdminServer, account, lookUp, openSection, press, refusal } from './fakeAdminServer'
import { choose } from './choices'

const PAUSE = '/v1/admin/mail/outgoing-pause'
const usual = { hour: 30, day: 150 }
const later = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString()

function start(role: Role = 'super', people: HeldBackPerson[] = []) {
  const server = new FakeAdminServer(role)
  let pause: OutgoingPause | null = null
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: pause })
  server.routes[`POST ${PAUSE}`] = (call) => { pause = { startedAt: later(0), endsAt: later((call.body as { hours: number }).hours) } }
  server.routes[`DELETE ${PAUSE}`] = () => { pause = null }
  server.routes['GET /v1/admin/mail/people'] = () => ({ people })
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
  await choose('Ends by itself after', '3 hours')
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
  await outside().findByText('Goes out as usual')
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

test('does not call mail as usual when the state could not be checked', async () => {
  const server = start()
  await openSection('Mail')
  await press('Pause for everyone')
  server.routes['GET /v1/admin/mail/health'] = () => refusal(503, 'x', 'Down')
  await press('Pause for everyone')
  await outside().findByText('Could not be checked.')
  expect(outside().queryByText('Goes out as usual')).toBeNull()
  expect(outside().queryByRole('button', { name: 'Pause for everyone' })).toBeNull()
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: { startedAt: later(0), endsAt: later(1) } })
  await userEvent.click(outside().getByRole('button', { name: 'Try again' }))
  await outside().findByText(/^Paused for everyone until/)
})

test('shows more people and does not repeat somebody who moved between pages', async () => {
  const server = start()
  const person = (name: string): HeldBackPerson => ({ accountId: name, username: name, paused: true, pausedReason: 'staff_abuse' })
  server.routes['GET /v1/admin/mail/people'] = (call) => call.path.endsWith('?after=0_5_second') ? { people: [person('second'), person('third')] } : { people: [person('first'), person('second')], next: '0_5_second' }
  await openSection('Mail')
  await press('Show more')
  await screen.findByRole('button', { name: /^third/ })
  expect(screen.getAllByRole('button', { name: /^second/ })).toHaveLength(1)
  expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull()
})

test('a failed next page keeps the people already shown', async () => {
  const server = start()
  server.routes['GET /v1/admin/mail/people'] = (call) => call.path.includes('?after=') ? refusal(503, 'x', 'The next people could not be loaded.') : { people: [{ accountId: 'first', username: 'first', paused: true, pausedReason: 'staff_abuse' }], next: '0_5_first' }
  await openSection('Mail')
  await press('Show more')
  await screen.findByText('The next people could not be loaded.')
  expect(screen.getByRole('button', { name: /^first/ })).toBeTruthy()
  await waitFor(() => expect((screen.getByRole('button', { name: 'Show more' }) as HTMLButtonElement).disabled).toBe(false))
})

test.each<[Role, string]>([['super', 'Nobody right now. Find a person to pause or limit their mail.'], ['readonly', 'Nobody right now.']])('%s is invited only to what they may do', async (role, text) => {
  start(role)
  await openSection('Mail')
  expect((await screen.findByText(/^Nobody right now/)).textContent).toBe(text)
})

test('an ended limit and pause disappear without a reload', () => {
  const now = Date.parse('2026-12-29T12:00:00Z')
  const end = '2026-12-29T12:00:00Z'
  const user = account('mira', { mailbox: { address: 'mira@mail.example.invalid', outboundEnabled: true, sending: { usual, limit: { hour: 100, day: 600 }, sent: { hour: 0, day: 0 }, endsAt: end } } })
  expect(withLimitOfNow(user, now - 1).mailbox?.sending?.limit).toEqual({ hour: 100, day: 600 })
  expect(withLimitOfNow(user, now).mailbox?.sending).toEqual({ usual, limit: usual, sent: { hour: 0, day: 0 } })
  const people = [{ accountId: 'a', paused: false, limitUntil: end }, { accountId: 'b', paused: true, limitUntil: end }]
  expect(heldBackNow(people, now - 1)).toHaveLength(2)
  expect(heldBackNow(people, now).map((person) => person.accountId)).toEqual(['b'])
  expect(runningPause({ startedAt: end, endsAt: end }, now - 1)).toBeTruthy()
  expect(runningPause({ startedAt: end, endsAt: end }, now)).toBeNull()
  expect(runningPause(undefined, now)).toBeUndefined()
})

test('wakes at the next end, and never sooner for an end that is months away', () => {
  vi.useFakeTimers({ now: Date.parse('2026-12-29T12:00:00Z') })
  const wake = vi.fn()
  wakeAtNextEnd([undefined, '2026-12-29T11:00:00Z', '2026-12-29T13:00:00Z', '2026-12-29T14:00:00Z'], Date.now(), wake)
  vi.advanceTimersByTime(3_599_999)
  expect(wake).not.toHaveBeenCalled()
  vi.advanceTimersByTime(1)
  expect(wake).toHaveBeenCalledWith(Date.parse('2026-12-29T13:00:00Z'))
  wake.mockClear()
  const stop = wakeAtNextEnd(['2027-03-29T12:00:00Z'], Date.now(), wake)
  vi.advanceTimersByTime(60_000)
  expect(wake).not.toHaveBeenCalled()
  stop?.()
  expect(vi.getTimerCount()).toBe(0)
  vi.useRealTimers()
})

test('the open account and the list drop a limit when it ends', async () => {
  const server = start('super', [{ accountId: 'mira', username: 'mira', paused: false, limitUntil: new Date(Date.now() + 1500).toISOString() }])
  await openSection('Mail')
  await screen.findByRole('button', { name: /^mira/ })
  await waitFor(() => expect(screen.queryByRole('button', { name: /^mira/ })).toBeNull(), { timeout: 3000 })
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: new Date(Date.now() + 1000).toISOString() })
  await screen.findByText(/^Sent to 12 of 100/)
  await screen.findByText(/^Sent to 12 of 30/, undefined, { timeout: 3000 })
  expect(screen.queryByRole('button', { name: 'Use usual limit' })).toBeNull()
})

function hold<T>() {
  let release: (value: T) => void = () => {}
  const answer = new Promise<T>((resolve) => { release = resolve })
  return { answer, release }
}

test('neither the old state nor its buttons stay while a change is being checked', async () => {
  const server = start()
  await openSection('Mail')
  await screen.findByText('Goes out as usual')
  const health = hold<unknown>()
  server.routes['GET /v1/admin/mail/health'] = () => health.answer
  await press('Pause for everyone')
  await press('Pause for everyone')
  await outside().findByText('Checking…')
  expect(outside().queryByText('Goes out as usual')).toBeNull()
  expect(outside().queryByRole('button')).toBeNull()
  health.release({ configured: false, outgoingPause: { startedAt: later(0), endsAt: later(24) } })
  await outside().findByText(/^Paused for everyone until/)
  expect(outside().getByRole('button', { name: 'Resume now' })).toBeTruthy()
  const resumed = hold<unknown>()
  server.routes['GET /v1/admin/mail/health'] = () => resumed.answer
  await press('Resume now')
  await press('Resume now')
  await outside().findByText('Checking…')
  expect(within(screen.getByRole('list', { name: 'Mail status' })).queryByText(/Sending is paused/)).toBeNull()
  resumed.release({ configured: false, outgoingPause: null })
  await outside().findByText('Goes out as usual')
})

test('when the pause ends, the header, the card and an open question about it change together', async () => {
  const server = start()
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: { startedAt: later(-1), endsAt: new Date(Date.now() + 1200).toISOString() } })
  await openSection('Mail')
  await press('Resume now')
  const status = within(screen.getByRole('list', { name: 'Mail status' }))
  expect(status.getByText(/^Sending is paused until/)).toBeTruthy()
  await outside().findByText('Goes out as usual', undefined, { timeout: 3000 })
  expect(status.queryByText(/^Sending is paused until/)).toBeNull()
  expect(outside().queryByRole('button', { name: 'Resume now' })).toBeNull()
  expect(outside().queryByText('Let everyone send to outside addresses again?')).toBeNull()
  expect(outside().getByRole('button', { name: 'Pause for everyone' })).toBeTruthy()
  expect(server.changes()).toEqual([])
})

test('an open account is read again when its limit ends, because the usual limit may have changed', async () => {
  const server = start()
  await openAccount(server, { usual: { hour: 15, day: 50 }, limit: { hour: 100, day: 600 }, endsAt: new Date(Date.now() + 1200).toISOString() })
  await press('Use usual limit')
  expect(screen.getByText(/to the usual limit of 15 people an hour and 50 a day/)).toBeTruthy()
  server.accounts = [account('mira', { mailbox: { address: 'mira@mail.example.invalid', outboundEnabled: true, sending: { usual, limit: usual, sent: { hour: 12, day: 64 } } } })]
  await screen.findByText(/^Sent to 12 of 30 people in the last hour, 64 of 150/, undefined, { timeout: 3000 })
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  await press('Change sending limit')
  expect((screen.getByLabelText('An hour') as HTMLInputElement).value).toBe('30')
  expect((screen.getByLabelText('A day') as HTMLInputElement).value).toBe('150')
  expect(server.changes()).toEqual([])
})

test('the list is read again when a timed pause should end, until the server has lifted it', async () => {
  vi.useFakeTimers({ now: Date.parse('2026-12-29T12:00:00Z') })
  const answers: { people: HeldBackPerson[]; next?: string }[] = []
  const paths: string[] = []
  vi.stubGlobal('fetch', async (path: string) => {
    if (path.includes('/mail/people')) {
      paths.push(path)
      return Response.json(answers.shift())
    }
    return Response.json({ configured: false, outgoingPause: null })
  })
  const timed: HeldBackPerson = { accountId: 'jonas', paused: true, pausedReason: 'staff_reason_withheld', pausedUntil: '2026-12-29T12:01:00Z' }
  const other: HeldBackPerson = { accountId: 'mira', paused: true, pausedReason: 'staff_abuse' }
  const page = new MailState({ canUsers: true, page: 'mail', showError: vi.fn() } as unknown as SessionState)
  answers.push({ people: [timed], next: '0_1_jonas' }, { people: [other] })
  await page.enter()
  await page.loadMoreHeld()
  expect(page.held?.people.map((person) => person.accountId)).toEqual(['jonas', 'mira'])
  answers.push({ people: [timed], next: '0_1_jonas' }, { people: [other] })
  await vi.advanceTimersByTimeAsync(59_999)
  expect(paths).toHaveLength(2)
  await vi.advanceTimersByTimeAsync(1)
  expect(paths).toHaveLength(4)
  expect(page.held?.people.map((person) => person.accountId)).toEqual(['jonas', 'mira'])
  answers.push({ people: [other] })
  await vi.advanceTimersByTimeAsync(30_000)
  expect(paths).toHaveLength(5)
  expect(page.held?.people.map((person) => person.accountId)).toEqual(['mira'])
  await vi.advanceTimersByTimeAsync(300_000)
  expect(paths).toHaveLength(5)
  page.leave()
  expect(vi.getTimerCount()).toBe(0)
  vi.useRealTimers()
})

test('says when the list of people could not be loaded', async () => {
  const server = start()
  server.routes['GET /v1/admin/mail/people'] = () => refusal(503, 'x', 'Down')
  await openSection('Mail')
  await screen.findByText('The list could not be loaded.')
  server.routes['GET /v1/admin/mail/people'] = () => ({ people: [] })
  await press('Try again')
  await screen.findByText(/^Nobody right now/)
})

test('raises a limit because the person asked', async () => {
  const server = start()
  await openAccount(server)
  expect(screen.getByText('Sent to 12 of 30 people in the last hour, 64 of 150 in the last day')).toBeTruthy()
  await press('Change sending limit')
  expect((screen.getByRole('button', { name: 'Set limit' }) as HTMLButtonElement).disabled).toBe(true)
  await enter('An hour', '100')
  await enter('A day', '600')
  expect(screen.queryByRole('button', { name: 'Reason' })).toBeNull()
  await press('Set limit')
  await waitFor(() => expect(server.changes()).toEqual([{ method: 'POST', path: '/v1/admin/users/mira/mail-limit', body: { hour: 100, day: 600, days: 7, reason: 'person_asked' } }]))
})

test('lowers a limit only with a reason for the statement', async () => {
  const server = start()
  await openAccount(server)
  await press('Change sending limit')
  await enter('An hour', '5')
  await enter('A day', '20')
  const lower = screen.getByRole('button', { name: 'Set limit' }) as HTMLButtonElement
  expect(lower.disabled).toBe(true)
  expect(screen.getByText(/A statement of reasons email.*If this server sends no email, it is only posted to the account notices\./)).toBeTruthy()
  await choose('Reason', 'Abuse of the service')
  await choose('For', '1 day')
  await userEvent.type(screen.getByLabelText('Facts for the statement, optional'), 'Fictional facts.')
  await press('Set limit')
  await waitFor(() => expect(server.changes().map((call) => call.body)).toEqual([{ hour: 5, day: 20, days: 1, reason: 'abuse', details: 'Fictional facts.' }]))
})

test('does not offer a higher limit while the person is paused', async () => {
  const server = start()
  await openAccount(server, {}, false)
  await press('Change sending limit')
  await enter('A day', '600')
  expect(screen.getByText(/Resume outgoing mail before you raise the limit/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Set limit' }) as HTMLButtonElement).disabled).toBe(true)
  await enter('An hour', '14')
  expect(screen.getByText(/Resume outgoing mail before you raise the limit/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Set limit' }) as HTMLButtonElement).disabled).toBe(true)
  await enter('A day', '100')
  await choose('Reason', 'Abuse of the service')
  expect((screen.getByRole('button', { name: 'Set limit' }) as HTMLButtonElement).disabled).toBe(false)
})

test('a limit with one higher number is only for a person who asked, even after another reason was chosen', async () => {
  const server = start()
  await openAccount(server)
  await press('Change sending limit')
  await enter('An hour', '5')
  await choose('Reason', 'Abuse of the service')
  await enter('A day', '600')
  expect(screen.queryByRole('button', { name: 'Reason' })).toBeNull()
  expect(screen.getByText(/Raise it only when they asked\. A statement of reasons/)).toBeTruthy()
  await press('Set limit')
  await waitFor(() => expect(server.changes().map((call) => call.body)).toEqual([{ hour: 5, day: 600, days: 7, reason: 'person_asked' }]))
})

test('returns a person to the usual limit', async () => {
  const server = start()
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: later(48) })
  expect(screen.getByText('Sent to 12 of 100 people in the last hour, 64 of 600 in the last day')).toBeTruthy()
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

test('a limit is higher when either part is higher', () => {
  expect([isHigher(30, 150, usual), isHigher(31, 150, usual), isHigher(5, 600, usual), isHigher(5, 20, usual)]).toEqual([false, true, true, false])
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
