import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Sending, User } from '../src/lib/types'
import { choose, pick } from './choices'
import { FakeAdminServer, account, lookUp, openSection, press, refusal } from './fakeAdminServer'

const MIRA = '/v1/admin/users/mira'
const DONE = 'User account updated and the action was audited.'
const CHECKING = `${DONE} Checking its status…`
const NOT_REFRESHED = `${DONE} Its status could not be loaded again.`
const INCOMPLETE = 'The server sent an incomplete answer. Try again.'

const usual = { hour: 30, day: 150 }
const later = (hours: number) => new Date(Date.now() + hours * 3_600_000).toISOString()
const withLimit = (hour: number): User => {
  const sending: Sending = { usual, limit: { hour, day: 600 }, sent: { hour: 12, day: 64 }, endsAt: later(5) }
  return account('mira', { mailbox: { address: 'mira@mail.example.invalid', outboundEnabled: true, sending } })
}
const suspended = () => account('mira', { suspendedAt: later(0), suspendedReason: 'abuse' })
const down = () => refusal(503, 'x', 'Down')

let server: FakeAdminServer

beforeEach(() => {
  server = new FakeAdminServer('super')
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function hold(path: string, times = 1) {
  const [method, address] = path.split(' ')
  const waiting: ((value: unknown) => void)[] = []
  const answers = Array.from({ length: times }, () => new Promise((resolve) => waiting.push(resolve)))
  let next = 0
  server.routes[`${method} ${address}`] = () => answers[next++]
  return waiting.map((release) => async (value: unknown) => {
    release(value)
    await act(() => new Promise((resolve) => setTimeout(resolve)))
  })
}

const line = (name: string) => screen.getByRole('row', { name: new RegExp(`^${name}`) })
const status = (name: string) => within(line(name)).getAllByRole('cell').at(-1)?.textContent
const details = (name: string) => screen.queryByText(`Laptop of ${name}`)
const click = (name: string) => fireEvent.click(line(name))

async function open(user: User) {
  render(App)
  server.accounts = [user, account('jonas')]
  await lookUp('both')
  await screen.findByRole('row', { name: /^mira/ })
  await click('mira')
  await screen.findByText('Laptop of mira')
}

async function sendUsualLimit() {
  await press('Use usual limit')
  await userEvent.click(within(screen.getByRole('group', { name: 'Confirm the change' })).getByRole('button', { name: 'Use usual limit' }))
  await onItsWay('DELETE', `${MIRA}/mail-limit`)
}

async function sendSuspend() {
  await press('Suspend')
  await choose('Reason', 'Abuse of the service')
  await press('Suspend account')
  await onItsWay('POST', `${MIRA}/suspend`)
}

const onItsWay = (method: string, path: string) => waitFor(() => expect(server.sent(method, path)).toHaveLength(1))

async function sendDeletion() {
  await press('Delete account')
  await press('Delete permanently')
  await onItsWay('DELETE', MIRA)
}

const WRONG: [string, () => unknown][] = [['no account', () => ({})], ['an account without an id', () => ({ user: { ...account('mira'), id: undefined } })], ['another account', () => ({ user: account('jonas') })]]

test.each(WRONG)('an answer with %s after a change closes the account and keeps the list', async (_, wrong) => {
  await open(withLimit(100))
  server.routes[`GET ${MIRA}`] = wrong
  await sendUsualLimit()
  await screen.findByText(NOT_REFRESHED)
  expect([details('mira'), details('jonas')]).toEqual([null, null])
  expect([status('mira'), status('jonas')]).toEqual(['Not refreshed', 'Active'])
  server.routes[`GET ${MIRA}`] = () => ({ user: suspended() })
  await click('mira')
  await screen.findByText('Laptop of mira')
  expect(status('mira')).toBe('Suspended')
})

test.each(WRONG)('an answer with %s to a click says so and opens nothing', async (_, wrong) => {
  await open(withLimit(100))
  await press('Close details')
  server.routes[`GET ${MIRA}`] = wrong
  await click('mira')
  await screen.findByText(INCOMPLETE)
  expect([details('mira'), details('jonas')]).toEqual([null, null])
  expect(line('mira')).toBeTruthy()
})

test.each([['no list', {}], ['an empty person', { users: [null] }], ['a person without an id', { users: [{ ...account('mira'), id: undefined }] }]])('a search answered with %s says so', async (_, answer) => {
  render(App)
  server.routes['GET /v1/admin/users'] = () => answer
  await lookUp('both')
  await screen.findByText(INCOMPLETE)
})

const ORDERS: [string, (first: Release, second: Release) => Promise<void>][] = [
  ['the click is answered first', async (before, after) => { await before({ user: withLimit(100) }); await after({ user: withLimit(30) }) }],
  ['the click is answered last', async (before, after) => { await after({ user: withLimit(30) }); await before({ user: withLimit(100) }) }],
]
type Release = (value: unknown) => Promise<void>

test.each(ORDERS)('an account closed and opened again during its change shows what the change did when %s', async (_, answer) => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  await press('Close details')
  const [before, after] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await change({})
  await screen.findByText(DONE)
  await answer(before, after)
  expect(screen.getByText(/^Sent to 12 of 30/)).toBeTruthy()
})

test.each(['before', 'after'])('an account opened again %s its change was saved closes when it cannot be read', async (when) => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  await press('Close details')
  if (when === 'before') {
    await click('mira')
    await screen.findByText('Laptop of mira')
  }
  const reads = hold(`GET ${MIRA}`, 2)
  await change({})
  if (when === 'after') await click('mira')
  await reads[0](down())
  await reads[1](down())
  await screen.findByText(NOT_REFRESHED)
  expect(details('mira')).toBeNull()
  expect(status('mira')).toBe('Not refreshed')
})

test('a slow failure does not close an account that a newer click has shown', async () => {
  await open(withLimit(100))
  const [refresh, clicked] = hold(`GET ${MIRA}`, 2)
  await sendUsualLimit()
  await screen.findByText(DONE)
  await click('mira')
  await clicked({ user: withLimit(30) })
  await refresh(down())
  expect(screen.getByText(/^Sent to 12 of 30/)).toBeTruthy()
  expect(screen.getByText(DONE)).toBeTruthy()
  expect(status('mira')).toBe('Active')
})

test.each<[string, () => unknown]>([['fails', down], ['succeeds', () => ({ user: withLimit(30) })]])('buttons stay locked until the newest answer about a change has arrived when the older one %s', async (_, older) => {
  await open(withLimit(100))
  const [refresh, clicked] = hold(`GET ${MIRA}`, 2)
  await sendUsualLimit()
  await screen.findByText(DONE)
  await click('mira')
  await refresh(older())
  expect((screen.getByRole('button', { name: 'Use usual limit' }) as HTMLButtonElement).disabled).toBe(true)
  await clicked(down())
  await screen.findByText(NOT_REFRESHED)
  expect(details('mira')).toBeNull()
})

test('an older failed click does not remove the news that a change was saved', async () => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  const [clicked, refresh] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await change({})
  await screen.findByText(DONE)
  await clicked(down())
  expect(screen.getByText(DONE)).toBeTruthy()
  await refresh({ user: withLimit(30) })
  expect(screen.getByText(DONE)).toBeTruthy()
})

test('an older answer does not open an account that a newer one could not', async () => {
  await open(withLimit(100))
  await press('Close details')
  const [first, second] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await click('mira')
  await second(refusal(404, 'x', 'No such account.'))
  await screen.findByText('No such account.')
  await first({ user: withLimit(100) })
  expect(details('mira')).toBeNull()
})

test.each(['open', 'opening'])('a deleted account that is %s again closes', async (state) => {
  await open(withLimit(100))
  const [gone] = hold(`DELETE ${MIRA}`)
  await sendDeletion()
  await press('Close details')
  const [read] = state === 'opening' ? hold(`GET ${MIRA}`) : [null]
  await click('mira')
  if (!read) await screen.findByText('Laptop of mira')
  await gone({})
  await screen.findByText('User account deleted.')
  await read?.({ user: withLimit(100) })
  expect(details('mira')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Delete account' })).toBeNull()
  expect(screen.queryByRole('row', { name: /^mira/ })).toBeNull()
  expect(screen.getByText('User account deleted.')).toBeTruthy()
})

test('a failed answer about a deleted account does not hide that it was deleted', async () => {
  await open(withLimit(100))
  const [gone] = hold(`DELETE ${MIRA}`)
  await sendDeletion()
  const [read] = hold(`GET ${MIRA}`)
  await click('mira')
  await gone({})
  await screen.findByText('User account deleted.')
  await read(refusal(404, 'x', 'No such account.'))
  expect(screen.getByText('User account deleted.')).toBeTruthy()
})

test('a search that began before a deletion does not bring the account back', async () => {
  await open(withLimit(100))
  const [gone] = hold(`DELETE ${MIRA}`)
  await sendDeletion()
  const [found] = hold('GET /v1/admin/users')
  await lookUp('both')
  await gone({})
  await found({ users: [withLimit(100), account('jonas')] })
  expect(screen.queryByRole('row', { name: /^mira/ })).toBeNull()
  expect(line('jonas')).toBeTruthy()
})

test('an account closed before its change was saved is not called active when it cannot be read', async () => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  await press('Close details')
  server.routes[`GET ${MIRA}`] = down
  await change({})
  await screen.findByText(NOT_REFRESHED)
  expect(status('mira')).toBe('Not refreshed')
  expect(details('mira')).toBeNull()
  server.routes[`GET ${MIRA}`] = () => ({ user: suspended() })
  await click('mira')
  await waitFor(() => expect(status('mira')).toBe('Suspended'))
})

test('a search that began before a change was saved does not show the old status', async () => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  const [found] = hold('GET /v1/admin/users')
  await lookUp('both')
  const [refresh] = hold(`GET ${MIRA}`)
  server.forget()
  await change({})
  await found({ users: [withLimit(100), account('jonas')] })
  expect([status('mira'), status('jonas')]).toEqual(['Not refreshed', 'Active'])
  await refresh({ user: suspended() })
  expect(status('mira')).toBe('Suspended')
  expect(server.sent('GET', MIRA)).toHaveLength(1)
})

test('the only account a search finds is read once, also when its status is older than a change', async () => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  const found = await searchAgain()
  hold(`GET ${MIRA}`)
  await change({})
  server.routes[`GET ${MIRA}`] = () => ({ user: suspended() })
  server.forget()
  await found({ users: [withLimit(100)] })
  await waitFor(() => expect(status('mira')).toBe('Suspended'))
  await act(() => new Promise((resolve) => setTimeout(resolve)))
  expect(server.sent('GET', MIRA)).toHaveLength(1)
})

async function saveDuringSearch(read: () => unknown) {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  const [found] = hold('GET /v1/admin/users')
  await lookUp('both')
  server.routes[`GET ${MIRA}`] = read
  await change({})
  return found
}

test('a search older than the answer about a change shows that answer', async () => {
  const found = await saveDuringSearch(() => ({ user: suspended() }))
  server.forget()
  await found({ users: [withLimit(100), account('jonas')] })
  expect([status('mira'), status('jonas')]).toEqual(['Suspended', 'Active'])
  expect(server.sent('GET', MIRA)).toEqual([])
  expect(screen.getByText(DONE)).toBeTruthy()
})

test('an account that cannot be opened after its change was saved says both', async () => {
  const found = await saveDuringSearch(() => ({ user: suspended() }))
  server.routes[`GET ${MIRA}`] = down
  await found({ users: [withLimit(100)] })
  await screen.findByText(`${DONE} Down`)
  expect(status('mira')).toBe('Suspended')
})

test.each(['finds the account', 'fails'])('a saved change whose status is unknown stays on the page until the account is read when a slow search %s', async (end) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const found = await saveDuringSearch(down)
  await screen.findByText(NOT_REFRESHED)
  expect(screen.queryByText(DONE)).toBeNull()
  await vi.advanceTimersByTimeAsync(7_000)
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  await found(end === 'fails' ? refusal(503, 'x', 'Search is down.') : { users: [withLimit(100), account('jonas')] })
  if (end === 'fails') await screen.findByText('Search is down.')
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  server.routes[`GET ${MIRA}`] = () => ({ user: suspended() })
  await press('Open mira')
  await screen.findByText('Laptop of mira')
  expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
})

async function failedRefresh() {
  await open(withLimit(100))
  server.routes[`GET ${MIRA}`] = down
  await sendUsualLimit()
  await screen.findByText(NOT_REFRESHED)
}

async function searchAgain() {
  const [found] = hold('GET /v1/admin/users')
  await press('Find')
  return found
}

test.each(['keeps it open', 'closes it'])('a search that ends after the owner opened another account and %s opens nothing', async (then) => {
  await failedRefresh()
  const found = await searchAgain()
  server.routes[`GET ${MIRA}`] = () => ({ user: withLimit(30) })
  await press('Open mira')
  await screen.findByText('Laptop of mira')
  if (then === 'closes it') await press('Close details')
  await found({ users: [account('jonas')] })
  expect(line('jonas')).toBeTruthy()
  expect([details('mira'), details('jonas')].map(Boolean)).toEqual([then === 'keeps it open', false])
  expect(server.sent('GET', '/v1/admin/users/jonas')).toEqual([])
})

test.each([1, 2])('a search with %d result that is older than a failed try to open an account does not answer for it', async (results) => {
  await failedRefresh()
  const found = await searchAgain()
  server.routes[`GET ${MIRA}`] = () => refusal(404, 'x', 'That record does not exist.')
  await press('Open mira')
  await screen.findByText('That record does not exist.')
  server.forget()
  await found({ users: [withLimit(100), account('jonas')].slice(0, results) })
  expect(status('mira')).toBe('Not refreshed')
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  expect(screen.getByText('That record does not exist.')).toBeTruthy()
  expect(server.sent('GET', MIRA)).toEqual([])
})

test.each([1, 2])('a search with %d result that ends during a newer try to open an account does not answer for it', async (results) => {
  await failedRefresh()
  const found = await searchAgain()
  const [opened] = hold(`GET ${MIRA}`)
  await press('Open mira')
  server.forget()
  await found({ users: [withLimit(100), account('jonas')].slice(0, results) })
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  expect(status('mira')).toBe('Not refreshed')
  expect(server.sent('GET', MIRA)).toEqual([])
  await opened(refusal(404, 'x', 'That record does not exist.'))
  expect(status('mira')).toBe('Not refreshed')
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  expect(screen.getByText('That record does not exist.')).toBeTruthy()
})

test('a search for someone else does not take over an account that is still opening', async () => {
  await failedRefresh()
  const found = await searchAgain()
  const [opened] = hold(`GET ${MIRA}`)
  await press('Open mira')
  await found({ users: [account('jonas')] })
  expect(server.sent('GET', '/v1/admin/users/jonas')).toEqual([])
  await opened({ user: withLimit(30) })
  expect([details('mira'), details('jonas')].map(Boolean)).toEqual([true, false])
})

test('a check that fails after its notice has gone closes the account and offers to open it', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  await open(withLimit(100))
  const [refresh] = hold(`GET ${MIRA}`)
  await sendUsualLimit()
  await screen.findByText(DONE)
  await vi.advanceTimersByTimeAsync(6_800)
  expect(screen.getByText(CHECKING)).toBeTruthy()
  await refresh(down())
  expect([details('mira'), screen.queryByText(CHECKING)]).toEqual([null, null])
  expect(status('mira')).toBe('Not refreshed')
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Open mira' })).toBeTruthy()
})

test('an account read again in the background leaves a newer error alone', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const user = withLimit(100)
  user.mailbox!.sending!.endsAt = new Date(Date.now() + 60_000).toISOString()
  await open(user)
  server.routes[`GET ${MIRA}`] = down
  await click('mira')
  await screen.findByText('Down')
  server.routes[`POST ${MIRA}/suspend`] = () => refusal(409, 'x', 'That was refused.')
  await sendSuspend()
  await screen.findByText('That was refused.')
  server.routes[`GET ${MIRA}`] = () => ({ user: withLimit(30) })
  await vi.advanceTimersByTimeAsync(61_000)
  await screen.findByText(/^Sent to 12 of 30/)
  expect(screen.getByText('That was refused.')).toBeTruthy()
})

test('a saved change stays on the page while its status is still being checked', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  await open(withLimit(100))
  const [refresh] = hold(`GET ${MIRA}`)
  await sendUsualLimit()
  await screen.findByText(DONE)
  expect(screen.queryByText(CHECKING)).toBeNull()
  await searchAgain()
  await vi.advanceTimersByTimeAsync(6_800)
  expect(screen.getByText(CHECKING).textContent).toMatch(/^mira: /)
  expect(screen.queryByText(DONE)).toBeNull()
  await refresh({ user: withLimit(30) })
  expect(screen.queryByText(CHECKING)).toBeNull()
})

test('a failed try to open another account does not hide that a change is still being checked', async () => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  const [clicked] = hold(`GET ${MIRA}`, 3)
  await click('mira')
  await change({})
  await screen.findByText(DONE)
  await clicked(down())
  await click('jonas')
  server.routes['GET /v1/admin/users/jonas'] = down
  await click('jonas')
  await screen.findByText('Down')
  expect(screen.getByText(CHECKING)).toBeTruthy()
})

test.each(['before', 'after'])('a search that fails %s a change was saved hides neither', async (when) => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  const found = await searchAgain()
  const steps = [() => found(refusal(503, 'x', 'Search is down.')), () => change({})]
  for (const step of when === 'before' ? steps : steps.reverse()) await step()
  expect(await screen.findByText('Search is down.')).toBeTruthy()
  expect(screen.getByText(DONE)).toBeTruthy()
  await searchAgain()
  expect(screen.queryByText('Search is down.')).toBeNull()
})

test('a saved change whose status is unknown stays when Accounts is pressed again or something else is searched', async () => {
  await failedRefresh()
  server.accounts = [account('jonas')]
  await press('Find')
  await screen.findByText('Laptop of jonas')
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  await openSection('Accounts')
  expect(screen.queryByRole('row')).toBeNull()
  expect(screen.getByText(NOT_REFRESHED)).toBeTruthy()
  await openSection('Audit log')
  await openSection('Accounts')
  expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
})

test.each([['mira', false], ['jonas', true]])('a failed try to open %s is forgotten only when that account is read', async (name, stays) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const user = withLimit(100)
  user.mailbox!.sending!.endsAt = new Date(Date.now() + 60_000).toISOString()
  await open(user)
  server.routes[`GET /v1/admin/users/${name}`] = down
  await click(name)
  await screen.findByText('Down')
  server.routes[`GET ${MIRA}`] = () => ({ user: withLimit(30) })
  await vi.advanceTimersByTimeAsync(61_000)
  await screen.findByText(/^Sent to 12 of 30/)
  expect(Boolean(screen.queryByText('Down'))).toBe(stays)
})

test('an account that opens at last takes the message about the failed try away', async () => {
  await open(withLimit(100))
  server.routes[`GET ${MIRA}`] = down
  await sendUsualLimit()
  await screen.findByText(NOT_REFRESHED)
  await click('mira')
  await screen.findByText('Down')
  expect(screen.getAllByText(NOT_REFRESHED)).toHaveLength(1)
  server.routes[`GET ${MIRA}`] = () => ({ user: withLimit(30) })
  await click('mira')
  await screen.findByText('Laptop of mira')
  expect([screen.queryByText('Down'), screen.queryByText(NOT_REFRESHED)]).toEqual([null, null])
})

test('reading one account again leaves what is known about another', async () => {
  await open(withLimit(100))
  server.routes[`GET ${MIRA}`] = down
  await sendUsualLimit()
  expect((await screen.findByText(NOT_REFRESHED)).textContent).toMatch(/^mira: User account updated/)
  await click('jonas')
  await screen.findByText('Laptop of jonas')
  server.routes['GET /v1/admin/users/jonas'] = down
  await press('Suspend')
  await choose('Reason', 'Abuse of the service')
  await press('Suspend account')
  await screen.findByRole('button', { name: 'Open jonas' })
  server.routes[`GET ${MIRA}`] = () => ({ user: withLimit(30) })
  await press('Open mira')
  await screen.findByText('Laptop of mira')
  expect(screen.queryByRole('button', { name: 'Open mira' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Open jonas' })).toBeTruthy()
  expect([status('mira'), status('jonas')]).toEqual(['Active', 'Not refreshed'])
})

test('opening an account keeps the message about a change that failed', async () => {
  await open(withLimit(100))
  server.routes['GET /v1/admin/users/jonas'] = down
  await click('jonas')
  await screen.findByText('Down')
  await click('mira')
  await screen.findByText('Laptop of mira')
  expect(screen.queryByText('Down')).toBeNull()
  server.routes[`DELETE ${MIRA}/mail-limit`] = down
  await sendUsualLimit()
  await screen.findByText('Down')
  await click('mira')
  expect(screen.getByText('Down')).toBeTruthy()
})

test.each(['deletion', 'failed refresh'])('the %s of one account leaves another that is already open', async (end) => {
  await open(withLimit(100))
  const [change] = hold(end === 'deletion' ? `DELETE ${MIRA}` : `DELETE ${MIRA}/mail-limit`)
  await (end === 'deletion' ? sendDeletion() : sendUsualLimit())
  await click('jonas')
  await screen.findByText('Laptop of jonas')
  server.routes[`GET ${MIRA}`] = down
  await change({})
  await screen.findByText(end === 'deletion' ? 'User account deleted.' : NOT_REFRESHED)
  expect(details('jonas')).toBeTruthy()
})

test('a search answered after Accounts was left keeps the question asked since', async () => {
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: null })
  server.routes['GET /v1/admin/mail/people'] = () => ({ people: [] })
  render(App)
  server.accounts = [withLimit(100)]
  const [found] = hold('GET /v1/admin/users')
  await lookUp('mira')
  await openSection('Mail')
  await press('Pause for everyone')
  await found({ users: [withLimit(100)] })
  expect(screen.getByRole('group', { name: 'Confirm the change' })).toBeTruthy()
  expect(server.sent('GET', MIRA)).toEqual([])
})

test('a refund whose payment changed leaves an account opened since alone', async () => {
  await open(withLimit(100))
  await press('Refund the latest payment')
  await fireEvent.click(await screen.findByRole('radio', { name: 'End the plan now' }))
  await pick(screen.getByLabelText('Reason, shown only to staff'), 'goodwill')
  const [refund] = hold(`POST ${MIRA}/billing/refund`)
  await press('Refund payment')
  await onItsWay('POST', `${MIRA}/billing/refund`)
  await click('jonas')
  await screen.findByText('Laptop of jonas')
  server.forget()
  await refund(refusal(409, 'refund_payment_changed', 'The payment changed.'))
  await screen.findByText('The payment changed.')
  expect(server.reads().filter((path) => path.endsWith('/billing/refund'))).toEqual([])
})

test('an old answer does not count as the answer about a change', async () => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  const [clicked, refresh] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await change({})
  await screen.findByText(DONE)
  await clicked({ user: withLimit(100) })
  await refresh(down())
  await screen.findByText(NOT_REFRESHED)
  expect(details('mira')).toBeNull()
})

test('a search answered after a change was saved replaces the answer that is still missing', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  await open(withLimit(100))
  const [refresh] = hold(`GET ${MIRA}`)
  await sendSuspend()
  await screen.findByText(DONE)
  server.accounts = [suspended(), account('jonas')]
  await lookUp('both')
  await screen.findByRole('row', { name: /^mira/ })
  await refresh(down())
  expect(status('mira')).toBe('Suspended')
  await vi.advanceTimersByTimeAsync(7_000)
  expect([screen.queryByText(DONE), screen.queryByText(CHECKING), screen.queryByText(NOT_REFRESHED)]).toEqual([null, null, null])
})

test('an account answer from before a search does not replace what the search found', async () => {
  await open(withLimit(100))
  const [refresh] = hold(`GET ${MIRA}`)
  await sendUsualLimit()
  await screen.findByText(DONE)
  server.accounts = [suspended(), account('jonas')]
  await lookUp('both')
  await screen.findByRole('row', { name: /^mira/ })
  expect([status('mira'), details('mira')]).toEqual(['Suspended', null])
  await refresh({ user: account('mira') })
  expect([status('mira'), details('mira')]).toEqual(['Suspended', null])
})

test('an account that could not be opened does not take over the page later', async () => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  await click('jonas')
  await screen.findByText('Laptop of jonas')
  const [clicked, refresh] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await clicked(down())
  await screen.findByText('Down')
  await change({})
  await refresh({ user: suspended() })
  expect(status('mira')).toBe('Suspended')
  expect([details('mira'), details('jonas')].map(Boolean)).toEqual([false, true])
})

test('an open account that is read again in the background fails without a message', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const user = withLimit(100)
  user.mailbox!.sending!.endsAt = new Date(Date.now() + 60_000).toISOString()
  await open(user)
  server.routes[`GET ${MIRA}`] = down
  server.forget()
  await vi.advanceTimersByTimeAsync(60_000)
  await waitFor(() => expect(server.sent('GET', MIRA).length).toBeGreaterThan(0))
  await vi.advanceTimersByTimeAsync(100)
  expect(screen.queryByText('Down')).toBeNull()
  expect(details('mira')).toBeTruthy()
})

test('a change saved after Accounts was left keeps the question asked on Mail since', async () => {
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: null })
  server.routes['GET /v1/admin/mail/people'] = () => ({ people: [] })
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  await openSection('Mail')
  await press('Pause for everyone')
  await change({})
  await screen.findByText(DONE)
  expect(screen.getByRole('group', { name: 'Confirm the change' })).toBeTruthy()
})

test.each(['fails', 'succeeds'])('controls stay gone when the click made during a change is answered after a retry that %s', async (retry) => {
  await open(withLimit(100))
  const [change] = hold(`DELETE ${MIRA}/mail-limit`)
  await sendUsualLimit()
  const [clicked, refresh, again] = hold(`GET ${MIRA}`, 3)
  await click('mira')
  await change({})
  await refresh(down())
  await screen.findByText(NOT_REFRESHED)
  await click('mira')
  await clicked({ user: withLimit(100) })
  expect(details('mira')).toBeNull()
  await again(retry === 'fails' ? down() : { user: withLimit(30) })
  if (retry === 'fails') {
    expect(details('mira')).toBeNull()
    expect(status('mira')).toBe('Not refreshed')
  } else {
    expect(await screen.findByText('Laptop of mira')).toBeTruthy()
    expect(status('mira')).toBe('Active')
    expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
  }
  expect(server.sent('DELETE', `${MIRA}/mail-limit`)).toHaveLength(1)
})

test.each(['first', 'last'])('of two clicks the last one counts when its refusal comes %s', async (order) => {
  await open(withLimit(100))
  await press('Close details')
  const [older, newer] = hold(`GET ${MIRA}`, 2)
  await click('mira')
  await click('mira')
  const steps = [() => newer(refusal(404, 'x', 'No such account.')), () => older({ user: withLimit(100) })]
  for (const step of order === 'first' ? steps : steps.reverse()) await step()
  await screen.findByText('No such account.')
  expect(details('mira')).toBeNull()
})

test.each([1, 2])('a change saved while a search with %d result is on its way says when its status stays unknown', async (results) => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  const [found] = hold('GET /v1/admin/users')
  await lookUp('both')
  server.routes[`GET ${MIRA}`] = down
  await change({})
  await screen.findByText(NOT_REFRESHED)
  server.forget()
  await found({ users: [withLimit(100), account('jonas')].slice(0, results) })
  await waitFor(() => expect(server.sent('GET', MIRA)).toHaveLength(results === 1 ? 1 : 0))
  expect(screen.getAllByText(NOT_REFRESHED)).toHaveLength(1)
  expect(status('mira')).toBe('Not refreshed')
})

const WITH_MIRA = { people: [{ accountId: 'mira', username: 'mira', paused: true, pausedReason: 'burst_rate_exceeded' }] }

test('what a change said before Accounts was left is not repeated later', async () => {
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: null })
  server.routes['GET /v1/admin/mail/people'] = () => WITH_MIRA
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  hold('GET /v1/admin/users')
  await lookUp('both')
  server.routes[`GET ${MIRA}`] = down
  await change({})
  await screen.findByText(NOT_REFRESHED)
  await openSection('Mail')
  await press(/^mira\s*Paused by the sending limits/)
  await screen.findByText('Down')
  expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
})

test('a change saved after Accounts was left shows no warning on the next page', async () => {
  await open(withLimit(100))
  const [change] = hold(`POST ${MIRA}/suspend`)
  await sendSuspend()
  await openSection('Audit log')
  server.routes[`GET ${MIRA}`] = down
  await change({})
  await waitFor(() => expect(server.sent('GET', MIRA).length).toBeGreaterThan(1))
  await act(() => new Promise((resolve) => setTimeout(resolve)))
  expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
  expect(screen.getByText(DONE)).toBeTruthy()
  await openSection('Accounts')
  expect(screen.queryByText(NOT_REFRESHED)).toBeNull()
})

test('a refund that went through leaves a question asked on another page', async () => {
  server.routes['GET /v1/admin/mail/health'] = () => ({ configured: false, outgoingPause: null })
  server.routes['GET /v1/admin/mail/people'] = () => ({ people: [] })
  await open(withLimit(100))
  await press('Refund the latest payment')
  await fireEvent.click(await screen.findByRole('radio', { name: 'End the plan now' }))
  await pick(screen.getByLabelText('Reason, shown only to staff'), 'goodwill')
  const [refund] = hold(`POST ${MIRA}/billing/refund`)
  await press('Refund payment')
  await onItsWay('POST', `${MIRA}/billing/refund`)
  await openSection('Mail')
  await press('Pause for everyone')
  await refund({ refund: { action: 'refund_end', amountMinor: 2400, currency: 'eur', alreadyRefunded: false, refundPending: false } })
  expect(screen.getByRole('group', { name: 'Confirm the change' })).toBeTruthy()
})
