import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import { endsOf, heldBackNow, limitIsOver, runningPause, wakeAtNextEnd } from '../src/lib/mail/ending'
import { heldBackState, isHigher, isLower, limitProblem } from '../src/lib/mail/limits'
import { liveMailNews } from '../src/lib/mail/readings'
import type { HeldBackPerson, LiveMailReport, OutgoingPause, Role, Sending, UserMailbox } from '../src/lib/types'
import { minuteValue } from '../src/lib/withheld'
import { MailState } from '../src/pages/mailState.svelte'
import type { SessionState } from '../src/session/session.svelte'
import { FakeAdminServer, account, lookUp, openSection, press, refusal } from './fakeAdminServer'
import { choose, pick } from './choices'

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

const withMail = (mailbox: Partial<UserMailbox>) => account('mira', { mailbox: { address: 'mira@mail.example.invalid', outboundEnabled: true, sending: { usual, limit: usual, sent: { hour: 12, day: 64 } }, ...mailbox } })
const soon = (milliseconds: number) => new Date(Date.now() + milliseconds).toISOString()
const stepUp = () => refusal(403, 'admin_step_up_required', 'Confirm it is you.')
const LIMIT = '/v1/admin/users/mira/mail-limit'

async function openAccount(server: FakeAdminServer, sending: Partial<Sending> = {}, outboundEnabled = true) {
  server.accounts = [withMail({ outboundEnabled, sending: { usual, limit: usual, sent: { hour: 12, day: 64 }, ...sending } })]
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
  vi.useRealTimers()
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
  expect(limitIsOver(user, now - 1)).toBe(false)
  expect(limitIsOver(user, now)).toBe(true)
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

test('a timer that fires a moment early still counts as the end', () => {
  vi.useFakeTimers({ now: Date.parse('2026-12-29T12:00:00Z') })
  const wake = vi.fn()
  wakeAtNextEnd(['2026-12-29T13:00:00Z'], Date.now(), wake)
  const clock = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-12-29T12:59:59.999Z'))
  vi.advanceTimersByTime(3_600_000)
  clock.mockRestore()
  expect(wake).toHaveBeenCalledWith(Date.parse('2026-12-29T13:00:00Z'))
})

test('the open account and the list drop a limit when it ends', async () => {
  const server = start('super', [{ accountId: 'mira', username: 'mira', paused: false, limitUntil: new Date(Date.now() + 1500).toISOString() }])
  await openSection('Mail')
  await screen.findByRole('button', { name: /^mira/ })
  await waitFor(() => expect(screen.queryByRole('button', { name: /^mira/ })).toBeNull(), { timeout: 3000 })
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: new Date(Date.now() + 1000).toISOString() })
  await screen.findByText(/^Sent to 12 of 100/)
  server.accounts = [withMail({ sending: { usual, limit: usual, sent: { hour: 12, day: 64 } } })]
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

test.each([
  ['another end', { ends: 5 }],
  ['another start', { starts: -1 }],
])('a resume waiting for the password is dropped when the pause gets %s', async (_name, { starts = -2, ends = 3 }: { starts?: number; ends?: number }) => {
  const server = start()
  const first = { startedAt: later(-2), endsAt: later(3) }
  let pause = first
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: true, current: { sampledAt: later(0), freshForMs: 900, problems: [] }, deletions: { waiting: 0 }, hours: [], outgoingPause: pause })
  server.routes[`DELETE ${PAUSE}`] = stepUp
  await openSection('Mail')
  await press('Resume now')
  await press('Resume now')
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  pause = { startedAt: starts === -2 ? first.startedAt : later(starts), endsAt: ends === 3 ? first.endsAt : later(ends) }
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull(), { timeout: 3000 })
  await screen.findByText(/^This changed while you were confirming, so nothing was done/)
  expect(outside().queryByText('Let everyone send to outside addresses again?')).toBeNull()
  expect(server.sent('DELETE', PAUSE)).toHaveLength(1)
})

test('a return to the usual limit waiting for the password does not remove the limit that replaced it', async () => {
  const server = start()
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: soon(1500) })
  server.routes[`DELETE ${LIMIT}`] = stepUp
  await press('Use usual limit')
  await userEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Use usual limit' }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  server.accounts = [withMail({ sending: { usual, limit: { hour: 80, day: 700 }, sent: { hour: 12, day: 64 }, endsAt: later(24) } })]
  await screen.findByText(/^Sent to 12 of 80/, undefined, { timeout: 4000 })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByText(/^This changed while you were confirming, so nothing was done/)).toBeTruthy()
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  expect(server.sent('DELETE', LIMIT)).toHaveLength(1)
})

test.each([
  ['a limit', LIMIT, 'Use usual limit', 'Use usual limit'],
  ['the deletion of an account', '/v1/admin/users/mira', 'Delete account', 'Delete permanently'],
])('closing the account drops %s that waits for the password', async (_name, path, question, action) => {
  const server = start()
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: later(5) })
  server.routes[`DELETE ${path}`] = stepUp
  await press(question)
  await userEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: action }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await press('Close details')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(server.sent('DELETE', path)).toHaveLength(1)
  expect(await screen.findByText('You left this account before confirming, so nothing was done.')).toBeTruthy()
})

const CHANGED = /^This changed while you were confirming, so nothing was done/
const withheld = (ends: string): Partial<UserMailbox> => ({ outboundEnabled: false, outboundPausedReason: 'staff_reason_withheld', outboundPausedAt: later(-1), outboundPausedUntil: ends })
const group = () => within(screen.getByRole('group', { name: 'Confirm the change' }))
const row = (name: string) => screen.getByRole('row', { name: new RegExp(`^${name}`) }).textContent?.trim()
const DONE = 'User account updated and the action was audited.'
const settled = () => act(() => new Promise((resolve) => setTimeout(resolve)))
const dialog = () => screen.queryByRole('dialog', { name: 'Confirm it is you' })

async function show(server: FakeAdminServer, user: ReturnType<typeof account>) {
  server.accounts = [user]
  await lookUp('mira@example.invalid')
  await screen.findByText('Laptop of mira')
}

async function confirmPassword() {
  await enter('Admin password', 'fictional password')
  await enter('Six-digit code', '123456')
  await press('Confirm')
}

const OUTBOUND = '/v1/admin/users/mira/mail-outbound'
const limited = (ends: string): Sending => ({ usual, limit: { hour: 100, day: 600 }, sent: { hour: 12, day: 64 }, endsAt: ends })
const ENDING = [
  ['the pause for everyone', 'DELETE', PAUSE, 'Resume now', 'Resume now', null],
  ['another end of the pause for everyone', 'POST', PAUSE, 'Change end', 'Change end', null],
  ['a limit', 'DELETE', LIMIT, 'Use usual limit', 'Use usual limit', () => withMail({ sending: limited(soon(60_000)) })],
  ['a pause of one person', 'DELETE', OUTBOUND, 'Resume outgoing mail', 'Resume outgoing mail', () => withMail(withheld(soon(60_000)))],
] as const

async function askAboutTheEnd(path: string, action: string, user: (() => ReturnType<typeof account>) | null, method = 'DELETE') {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  const pause = { startedAt: later(-1), endsAt: soon(60_000) }
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: pause })
  server.routes[`${method} ${path}`] = stepUp
  if (user) await show(server, user())
  else await openSection('Mail')
  await press(action)
  return server
}

test.each(ENDING)('after a sleep past the end, %s is not confirmed by the password', async (_name, method, path, question, action, user) => {
  const server = await askAboutTheEnd(path, question, user, method)
  await userEvent.click(group().getByRole('button', { name: action }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  vi.setSystemTime(Date.now() + 180_000)
  await confirmPassword()
  await screen.findByText(CHANGED)
  expect(server.sent(method, path)).toHaveLength(1)
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
})

test.each(ENDING)('after a sleep past the end, a question about %s sends nothing', async (_name, method, path, question, action, user) => {
  const server = await askAboutTheEnd(path, question, user, method)
  vi.setSystemTime(Date.now() + 180_000)
  await userEvent.click(group().getByRole('button', { name: action }))
  await screen.findByText(CHANGED)
  expect(server.changes()).toEqual([])
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
})

test('a pause the server has not lifted yet can still be resumed after its end', async () => {
  const server = await askAboutTheEnd(OUTBOUND, 'Resume outgoing mail', () => withMail(withheld(soon(60_000))))
  server.routes[`DELETE ${OUTBOUND}`] = () => ({})
  const before = server.sent('GET', '/v1/admin/users/mira').length
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(server.sent('GET', '/v1/admin/users/mira')).toHaveLength(before + 1))
  await vi.advanceTimersByTimeAsync(100)
  await userEvent.click(group().getByRole('button', { name: 'Resume outgoing mail' }))
  await waitFor(() => expect(server.sent('DELETE', OUTBOUND)).toHaveLength(1))
})

test('a question about a pause does not survive a server that stops reporting it', async () => {
  const server = await askAboutTheEnd(PAUSE, 'Resume now', null)
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false })
  await vi.advanceTimersByTimeAsync(31_000)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Mail to outside addresses' })).toBeNull())
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: null })
  await vi.advanceTimersByTimeAsync(31_000)
  await outside().findByText('Goes out as usual')
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  expect(outside().queryByRole('button', { name: 'Resume now' })).toBeNull()
})

test('a pause waiting for the password outlasts the same answer and is dropped when the server stops reporting pauses', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  const report = { configured: true, current: { sampledAt: later(0), freshForMs: 900_000, problems: [] }, deletions: { waiting: 0 }, hours: [] }
  let pause: null | undefined = null
  server.routes['GET /v1/admin/mail/health'] = () => ({ ...report, outgoingPause: pause })
  server.routes[`POST ${PAUSE}`] = stepUp
  await openSection('Mail')
  await press('Pause for everyone')
  await userEvent.click(group().getByRole('button', { name: 'Pause for everyone' }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  const checks = () => server.sent('GET', '/v1/admin/mail/health').length
  const first = checks()
  await vi.advanceTimersByTimeAsync(31_000)
  await waitFor(() => expect(checks()).toBeGreaterThan(first))
  await vi.advanceTimersByTimeAsync(100)
  expect(dialog()).toBeTruthy()
  pause = undefined
  await vi.advanceTimersByTimeAsync(31_000)
  await waitFor(() => expect(dialog()).toBeNull())
  expect(server.sent('POST', PAUSE)).toHaveLength(1)
})

test('a resume waiting for the password is dropped when Mail cannot be checked', async () => {
  const server = await askAboutTheEnd(PAUSE, 'Resume now', null)
  await userEvent.click(group().getByRole('button', { name: 'Resume now' }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  server.routes['GET /v1/admin/mail/health'] = () => refusal(503, 'x', 'Down')
  await vi.advanceTimersByTimeAsync(31_000)
  await waitFor(() => expect(dialog()).toBeNull())
  await screen.findByText('Mail could not be checked while you were confirming, so nothing was done.')
  expect(server.sent('DELETE', PAUSE)).toHaveLength(1)
})

test('a question closes when its limit is replaced while the request is on its way, and the real answer is shown', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, withMail({ ...withheld(soon(60_000)), sending: limited(later(5)) }))
  const answer = hold<unknown>()
  server.routes[`DELETE ${LIMIT}`] = () => answer.answer
  await press('Use usual limit')
  await userEvent.click(group().getByRole('button', { name: 'Use usual limit' }))
  server.accounts = [withMail({ sending: { ...limited(later(9)), limit: { hour: 80, day: 700 } } })]
  await vi.advanceTimersByTimeAsync(60_000)
  await screen.findByText(/^Sent to 12 of 80/)
  answer.release(refusal(503, 'x', 'No change was committed.'))
  await screen.findByText('No change was committed.')
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  expect(server.sent('DELETE', LIMIT)).toHaveLength(1)
})

test('an account closed while its change is on its way stays closed, and its row follows', async () => {
  const server = start()
  await openAccount(server)
  const change = hold<unknown>()
  const read = hold<unknown>()
  server.routes['POST /v1/admin/users/mira/suspend'] = () => change.answer
  server.routes['GET /v1/admin/users/mira'] = () => read.answer
  await press('Suspend')
  await choose('Reason', 'Abuse of the service')
  await press('Suspend account')
  await press('Close details')
  change.release({})
  await screen.findByText(DONE)
  read.release({ user: { ...withMail({}), suspendedAt: later(0), suspendedReason: 'abuse' } })
  await waitFor(() => expect(row('mira')).toMatch(/Suspended$/))
  expect(screen.queryByText('Laptop of mira')).toBeNull()
})

test.each(['the first read', 'the read after a change'])('an account closed during %s stays closed', async (which) => {
  const server = start()
  await openAccount(server, limited(later(5)))
  const read = hold<unknown>()
  if (which === 'the first read') await press('Close details')
  server.routes['GET /v1/admin/users/mira'] = () => read.answer
  if (which === 'the first read') {
    await fireEvent.click(screen.getByRole('row', { name: /^mira/ }))
    await lookUp('nobody@example.invalid')
    await screen.findByText('No account has that username, email address or id.')
  } else {
    await press('Use usual limit')
    await userEvent.click(group().getByRole('button', { name: 'Use usual limit' }))
    await screen.findByText(DONE)
    await press('Close details')
  }
  read.release({ user: withMail({}) })
  await settled()
  expect(screen.queryByText('Laptop of mira')).toBeNull()
})

test('a change that was saved cannot be sent again when the account cannot be read afterwards', async () => {
  const server = start()
  await openAccount(server, limited(later(5)))
  const read = hold<unknown>()
  server.routes['GET /v1/admin/users/mira'] = () => read.answer
  await press('Use usual limit')
  await userEvent.click(group().getByRole('button', { name: 'Use usual limit' }))
  await screen.findByText(DONE)
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  read.release(refusal(503, 'x', 'Down'))
  await screen.findByText(`${DONE} The account could not be loaded again, so it was closed. Open it to see how it is now.`)
  expect(screen.queryByRole('button', { name: 'Use usual limit' })).toBeNull()
  server.routes['GET /v1/admin/users/mira'] = () => ({ user: withMail({ sending: { ...limited(later(9)), limit: { hour: 80, day: 700 } } }) })
  await fireEvent.click(screen.getByRole('row', { name: /^mira/ }))
  await screen.findByText(/^Sent to 12 of 80/)
  expect(server.sent('DELETE', LIMIT)).toHaveLength(1)
})

test('a refund that went through still says so when the account cannot be read afterwards', async () => {
  const server = start()
  await openAccount(server)
  await press('Refund the latest payment')
  await fireEvent.click(await screen.findByRole('radio', { name: 'End the plan now' }))
  await pick(screen.getByLabelText('Reason, shown only to staff'), 'goodwill')
  server.routes['GET /v1/admin/users/mira'] = () => refusal(503, 'x', 'Down')
  await press('Refund payment')
  await screen.findByText(/^Refunded 10\.00 EUR\..* The account could not be loaded again, so it was closed\./)
  expect(screen.queryByText('Laptop of mira')).toBeNull()
})

test('an account opened again during its change still shows what the change did', async () => {
  const server = start()
  await openAccount(server, limited(later(5)))
  const change = hold<unknown>()
  server.routes[`DELETE ${LIMIT}`] = () => change.answer
  await press('Use usual limit')
  await userEvent.click(group().getByRole('button', { name: 'Use usual limit' }))
  const [before, after] = [hold<unknown>(), hold<unknown>()]
  const reads = [before, after]
  server.routes['GET /v1/admin/users/mira'] = () => reads.shift()!.answer
  await fireEvent.click(screen.getByRole('row', { name: /^mira/ }))
  change.release({})
  await screen.findByText(DONE)
  before.release({ user: withMail({ sending: limited(later(5)) }) })
  await settled()
  after.release({ user: withMail({}) })
  await screen.findByText(/^Sent to 12 of 30/)
})

test('only the last try to open an account reports that it failed', async () => {
  const server = start()
  await openAccount(server)
  await press('Close details')
  const [first, second] = [hold<unknown>(), hold<unknown>()]
  const reads = [first, second]
  server.routes['GET /v1/admin/users/mira'] = () => reads.shift()!.answer
  const line = screen.getByRole('row', { name: /^mira/ })
  await fireEvent.click(line)
  await fireEvent.click(line)
  first.release(refusal(503, 'x', 'The first try failed.'))
  await settled()
  expect(screen.queryByText('The first try failed.')).toBeNull()
  second.release({ user: withMail({}) })
  await screen.findByText('Laptop of mira')
})

async function openJonasAsMiraEnds() {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  const suspended = { ...withMail({}), suspendedAt: later(-1), suspendedReason: 'reason_withheld', suspendedUntil: soon(60_000) }
  server.accounts = [suspended, account('jonas')]
  await lookUp('both')
  await screen.findByRole('row', { name: /^jonas/ })
  await fireEvent.click(screen.getByRole('row', { name: /^mira/ }))
  await screen.findByText('Laptop of mira')
  const jonas = hold<unknown>()
  server.routes['GET /v1/admin/users/jonas'] = () => jonas.answer
  await fireEvent.click(screen.getByRole('row', { name: /^jonas/ }))
  server.accounts = [withMail({}), account('jonas')]
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(row('mira')).toMatch(/Active$/))
  return { server, jonas }
}

test('the account chosen last opens, also when the one before it is read again meanwhile', async () => {
  const { jonas } = await openJonasAsMiraEnds()
  jonas.release({ user: account('jonas') })
  await screen.findByText('Laptop of jonas')
  expect(screen.queryByText('Laptop of mira')).toBeNull()
})

test('an account that cannot be opened leaves the one before it up to date', async () => {
  const { server, jonas } = await openJonasAsMiraEnds()
  jonas.release(refusal(503, 'x', 'Jonas could not be read.'))
  await screen.findByText('Jonas could not be read.')
  expect(screen.getByRole('button', { name: 'Suspend' })).toBeTruthy()
  server.accounts = [withMail({ sending: limited(later(5)) }), account('jonas')]
  await press('Grant beta')
  await screen.findByText(/^Sent to 12 of 100/)
})

test('deleting an account leaves the one that is being opened alone', async () => {
  const server = start()
  server.accounts = [withMail({}), account('jonas')]
  await lookUp('both')
  await screen.findByRole('row', { name: /^jonas/ })
  await fireEvent.click(screen.getByRole('row', { name: /^mira/ }))
  await screen.findByText('Laptop of mira')
  const gone = hold<unknown>()
  const jonas = hold<unknown>()
  server.routes['DELETE /v1/admin/users/mira'] = () => gone.answer
  server.routes['GET /v1/admin/users/jonas'] = () => jonas.answer
  await press('Delete account')
  await press('Delete permanently')
  await waitFor(() => expect(server.sent('DELETE', '/v1/admin/users/mira')).toHaveLength(1))
  await fireEvent.click(screen.getByRole('row', { name: /^jonas/ }))
  gone.release({})
  await waitFor(() => expect(screen.queryByRole('row', { name: /^mira/ })).toBeNull())
  expect(screen.queryByText('Laptop of mira')).toBeNull()
  jonas.release({ user: account('jonas') })
  await screen.findByText('Laptop of jonas')
})

test('an older answer about the open account does not replace a newer one', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  const old = withMail({ ...withheld(soon(60_000)), sending: limited(soon(62_000)) })
  await show(server, old)
  const slow = hold<unknown>()
  let reads = 0
  server.routes['GET /v1/admin/users/mira'] = () => ++reads === 1 ? slow.answer : { user: withMail({}) }
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(reads).toBe(1))
  await vi.advanceTimersByTimeAsync(2000)
  await screen.findByRole('button', { name: 'Pause outgoing mail' })
  slow.release({ user: old })
  await vi.advanceTimersByTimeAsync(100)
  expect(screen.getByRole('button', { name: 'Pause outgoing mail' })).toBeTruthy()
  expect(screen.getByText(/^Sent to 12 of 30/)).toBeTruthy()
})

test('an overdue pause cannot be extended, also while the password is asked', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, withMail(withheld(soon(60_000))))
  server.routes[`POST ${OUTBOUND}/extend`] = stepUp
  await press('Extend mail pause')
  const field = group().getByLabelText('Ends') as HTMLInputElement
  await fireEvent.input(field, { target: { value: minuteValue(Date.now() + 7_200_000) } })
  await userEvent.click(group().getByRole('button', { name: 'Extend mail pause' }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(dialog()).toBeNull())
  await screen.findByText(CHANGED)
  expect(screen.queryByRole('button', { name: 'Extend mail pause' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Resume outgoing mail' })).toBeTruthy()
  expect(server.sent('POST', `${OUTBOUND}/extend`)).toHaveLength(1)
})

test('an overdue suspension cannot be extended and can still be lifted', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, { ...withMail({}), suspendedAt: later(-1), suspendedReason: 'reason_withheld', suspendedUntil: soon(60_000) })
  expect(screen.getByRole('button', { name: 'Extend suspension' })).toBeTruthy()
  const reads = () => server.sent('GET', '/v1/admin/users/mira').length
  const before = reads()
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(reads()).toBe(before + 1))
  await vi.advanceTimersByTimeAsync(100)
  expect(screen.queryByRole('button', { name: 'Extend suspension' })).toBeNull()
  server.routes['DELETE /v1/admin/users/mira/suspend'] = () => {
    server.accounts = [withMail({})]
    return {}
  }
  await press('Unsuspend')
  await screen.findByRole('button', { name: 'Suspend' })
  expect(server.sent('DELETE', '/v1/admin/users/mira/suspend')).toHaveLength(1)
})

test('an open question about extending closes at the end', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, withMail(withheld(soon(60_000))))
  await press('Extend mail pause')
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull())
  expect(server.changes()).toEqual([])
})

test('the search result follows the open account when a suspension ends', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, { ...withMail({}), suspendedAt: later(-1), suspendedReason: 'reason_withheld', suspendedUntil: soon(60_000) })
  expect(row('mira')).toMatch(/Suspended$/)
  server.accounts = [withMail({})]
  await vi.advanceTimersByTimeAsync(60_000)
  await screen.findByRole('button', { name: 'Suspend' })
  expect(row('mira')).toMatch(/Active$/)
})

test.each([
  ['a limit', LIMIT, 'Use usual limit', (ends: string) => ({ ...withMail({ sending: limited(ends) }), suspendedAt: later(-1), suspendedUntil: soon(60_000) })],
  ['a pause of one person', OUTBOUND, 'Resume outgoing mail', (ends: string) => withMail({ ...withheld(ends), sending: limited(soon(60_000)) })],
])('%s with only another end is not lifted by the password for the old one', async (_name, path, action, user) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await show(server, user(later(5)))
  server.routes[`DELETE ${path}`] = stepUp
  await press(action)
  await userEvent.click(group().getByRole('button', { name: action }))
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  const changed = user(later(9))
  server.accounts = [{ ...server.accounts[0], mailbox: { ...server.accounts[0].mailbox!, ...(path === LIMIT ? { sending: changed.mailbox!.sending } : { outboundPausedUntil: changed.mailbox!.outboundPausedUntil }) } }]
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(dialog()).toBeNull())
  await screen.findByText(CHANGED)
  expect(server.sent('DELETE', path)).toHaveLength(1)
})

test('a change about something else keeps waiting for the password when a limit ends', async () => {
  const server = start()
  await openAccount(server, { limit: { hour: 100, day: 600 }, endsAt: soon(1500) })
  let asked = 0
  server.routes['POST /v1/admin/users/mira/warn'] = () => asked++ ? {} : stepUp()
  await press('Warn')
  await choose('Reason, shown in the warning', 'Spam')
  await press('Send warning')
  await screen.findByRole('dialog', { name: 'Confirm it is you' })
  server.accounts = [withMail({})]
  await screen.findByText(/^Sent to 12 of 30/, undefined, { timeout: 4000 })
  await enter('Admin password', 'fictional password')
  await enter('Six-digit code', '123456')
  await press('Confirm')
  await waitFor(() => expect(server.sent('POST', '/v1/admin/users/mira/warn')).toHaveLength(2))
})

test('an ended limit cannot be edited until the server has answered, also after a failure', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  await openAccount(server, { usual: { hour: 15, day: 50 }, limit: { hour: 100, day: 600 }, endsAt: soon(60_000) })
  await press('Change sending limit')
  const answer = hold<unknown>()
  server.routes['GET /v1/admin/users/mira'] = () => answer.answer
  await vi.advanceTimersByTimeAsync(60_000)
  const locked = async () => {
    await screen.findByText('Checking the sending limit…')
    expect(screen.queryByText(/^Sent to/)).toBeNull()
    expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Change sending limit' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Use usual limit' })).toBeNull()
  }
  await locked()
  answer.release(refusal(503, 'x', 'Down'))
  await vi.advanceTimersByTimeAsync(1000)
  await locked()
  server.routes['GET /v1/admin/users/mira'] = () => ({ user: withMail({}) })
  await vi.advanceTimersByTimeAsync(30_000)
  await screen.findByText(/^Sent to 12 of 30/)
  await press('Change sending limit')
  expect((screen.getByLabelText('An hour') as HTMLInputElement).value).toBe('30')
})

test('an open account is read until the server has lifted a timed pause, and the question about it closes', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start()
  const paused = withMail({ outboundEnabled: false, outboundPausedReason: 'staff_reason_withheld', outboundPausedAt: later(-1), outboundPausedUntil: soon(60_000) })
  server.accounts = [paused]
  await lookUp('mira@example.invalid')
  await screen.findByText('Laptop of mira')
  await press('Resume outgoing mail')
  const reads = () => server.sent('GET', '/v1/admin/users/mira').length
  const before = reads()
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(reads()).toBe(before + 1))
  expect(screen.getByRole('group', { name: 'Confirm the change' })).toBeTruthy()
  server.accounts = [withMail({})]
  await vi.advanceTimersByTimeAsync(30_000)
  await screen.findByRole('button', { name: 'Pause outgoing mail' })
  expect(screen.queryByRole('group', { name: 'Confirm the change' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Extend mail pause' })).toBeNull()
  const lifted = reads()
  await vi.advanceTimersByTimeAsync(300_000)
  expect(reads()).toBe(lifted)
})

test('only ends that still apply are waited for', () => {
  const ended = later(1)
  expect(endsOf({ ...withMail({ outboundPausedUntil: ended }), suspendedUntil: ended }).filter(Boolean)).toEqual([])
  expect(endsOf({ ...withMail({ outboundEnabled: false, outboundPausedUntil: ended }), suspendedAt: ended, suspendedUntil: ended }).filter(Boolean)).toHaveLength(2)
})

const mailPage = () => new MailState({ canUsers: true, page: 'mail', pending: '', showError: vi.fn() } as unknown as SessionState)

test('an answer that arrives after an end does not bring the ended pause or limit back', async () => {
  vi.useFakeTimers({ now: Date.parse('2026-12-29T12:00:00Z') })
  const end = '2026-12-29T12:00:01Z'
  vi.stubGlobal('fetch', async (path: string) => {
    await new Promise((resolve) => setTimeout(resolve, 1200))
    return Response.json(path.includes('/mail/people') ? { people: [{ accountId: 'mira', paused: false, limitUntil: end }, { accountId: 'jonas', paused: true }] } : { configured: false, outgoingPause: { startedAt: '2026-12-29T11:00:00Z', endsAt: end } })
  })
  const page = mailPage()
  void page.enter()
  await vi.advanceTimersByTimeAsync(1200)
  expect(page.live.known).toBe(true)
  expect(page.live.report?.outgoingPause).toBeNull()
  expect(page.held?.people.map((person) => person.accountId)).toEqual(['jonas'])
  page.leave()
  expect(vi.getTimerCount()).toBe(0)
})

test.each(['the refresh', 'the next page'])('nobody disappears when %s was asked first', async (first) => {
  vi.useFakeTimers({ now: Date.parse('2026-12-29T12:00:00Z') })
  const person = (accountId: string, limitUntil = '2026-12-30T12:00:00Z'): HeldBackPerson => ({ accountId, paused: false, limitUntil })
  let ended = false
  const paths: string[] = []
  vi.stubGlobal('fetch', async (path: string) => {
    if (!path.includes('/mail/people')) return Response.json({ configured: false, outgoingPause: null })
    paths.push(path)
    const body = path.includes('?after=') ? { people: [person('third')] } : { people: ended ? [person('second'), person('new')] : [person('first', '2026-12-29T12:01:00Z'), person('second')], next: '1_1_second' }
    if (paths.length > 1) await new Promise((resolve) => setTimeout(resolve, path.includes('?after=') ? 1500 : 2000))
    return Response.json(body)
  })
  const page = mailPage()
  await page.enter()
  if (first === 'the next page') {
    await vi.advanceTimersByTimeAsync(59_000)
    void page.loadMoreHeld()
  }
  ended = true
  await vi.advanceTimersByTimeAsync(first === 'the next page' ? 1000 : 60_000)
  if (first === 'the refresh') void page.loadMoreHeld()
  expect(page.held?.people.map((entry) => entry.accountId)).toEqual(['second'])
  await vi.advanceTimersByTimeAsync(20_000)
  expect(page.held?.people.map((entry) => entry.accountId)).toEqual(['second', 'new', 'third'])
  expect(page.heldLoading).toBe(false)
  page.leave()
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
