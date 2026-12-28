import { act, cleanup, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import { DAY, HOUR } from '../src/lib/charts/points'
import { byteScale, duration, hourlyPoints, liveMailNews, mailFacts, peaks } from '../src/lib/mail/readings'
import type { LiveMailReport, MailHour, MailReading, Role } from '../src/lib/types'
import { deferred } from './deferred'
import { FakeAdminServer, health, openSection, press, refusal, signOutAndIn } from './fakeAdminServer'

const ROUTE = 'GET /v1/admin/mail/health'
const PATH = '/v1/admin/mail/health'
const healthy: MailReading = {
  sampledAt: '2026-12-28T12:00:00Z', freshForMs: 80_000, problems: [], queued: 3, overdueSeconds: 0, mailboxBytes: 9.2e9,
  diskUsedBytes: 31.2e9, diskTotalBytes: 80e9, backupAgeSeconds: 3 * 3600, offsiteBackupAgeSeconds: 9 * 3600, certificateDaysLeft: 61,
}
const recent: MailHour[] = [3, 2, 1, 0].map((ago) => ({ hour: new Date(Math.floor(Date.now() / HOUR) * HOUR - ago * HOUR).toISOString(), readings: 120, queuedPeak: 5 + ago, overdueSecondsPeak: 0, mailboxBytes: 9e9, diskFreeBytesMin: 48e9 }))

const answer = (current: Partial<MailReading> | null, hours = recent): LiveMailReport =>
  ({ configured: true, current: current && { ...healthy, ...current }, deletions: { waiting: 2, oldestAgeSeconds: 3 * 86400 }, hours })

function start(report: () => unknown, role: Role = 'super') {
  const server = new FakeAdminServer(role)
  server.routes[ROUTE] = report
  render(App)
  return server
}

const fact = (name: string) => screen.getAllByRole('term').find((term) => term.textContent === name)?.nextElementSibling?.textContent
const status = () => within(screen.getByRole('list', { name: 'Mail status' })).queryAllByRole('listitem').map((item) => item.textContent)
const reads = (server: FakeAdminServer) => server.sent('GET', PATH).length

async function openMail() {
  await openSection('Mail')
  await screen.findByRole('heading', { name: 'Activity' })
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

test('shows how live Mail does right now', async () => {
  start(() => answer({}))
  await openMail()
  expect(status()).toEqual(['Working'])
  expect(fact('Longest delay')).toBe('None')
  expect(fact('Disk free')).toBe('61%')
  expect(fact('Last backup')).toBe('3 h ago')
  expect(fact('Off-site backup')).toBe('9 h ago')
  expect(fact('Certificate')).toBe('61 days left')
  expect(fact('Mailboxes to erase')).toBe('2oldest 3 days')
})

test('names every problem, the worst first, and the overview leads to it', async () => {
  start(() => answer({ problems: ['backup', 'overdue'], overdueSeconds: 7560, backupAgeSeconds: 28 * 3600 }))
  const need = await screen.findByRole('button', { name: /^Mail\s*Deliveries are up to 2 h 6 min late/ })
  await act(() => need.click())
  await screen.findByRole('heading', { name: 'Activity' })
  expect(status()).toEqual(['Deliveries are up to 2 h 6 min late', 'Last backup was 28 h ago'])
})

test('a number that was not measured is never shown as zero or fine', async () => {
  start(() => ({ configured: true, current: { sampledAt: healthy.sampledAt, freshForMs: 80_000, problems: ['incomplete'], queued: 0 }, deletions: { waiting: 0 }, hours: [] }))
  await openMail()
  expect(status()).toEqual(['Some numbers are missing'])
  for (const name of ['Longest delay', 'Disk free', 'Last backup', 'Off-site backup', 'Certificate']) expect(fact(name)).toBe('No data')
  expect(fact('Mailboxes to erase')).toBe('0')
})

test('a silent collector is reported as a problem and keeps the earlier hours', async () => {
  start(() => ({ ...answer(null), current: { sampledAt: '2026-12-01T12:00:00Z', freshForMs: 0, problems: ['silent'] } }))
  await openMail()
  expect(status()).toEqual([expect.stringMatching(/^No numbers since .*2026/)])
  expect(fact('Disk free')).toBe('No data')
  expect(screen.getByRole('slider', { name: 'Mailbox storage' })).toBeTruthy()
})

test('a problem this page does not know still needs a look', async () => {
  start(() => answer({ problems: ['brand-new' as never] }))
  await openMail()
  expect(status()).toEqual(['Needs a look'])
})

test('says so before the first numbers arrive', async () => {
  start(() => answer(null, []))
  await openMail()
  expect(status()).toEqual(['Waiting for the first numbers'])
  expect(screen.getAllByText('Starts after two hours of numbers')).toHaveLength(3)
  expect(screen.getByText('Nothing recorded yet')).toBeTruthy()
})

test('a server without a collector says so and adds no row to the overview', async () => {
  start(() => ({ configured: false }))
  const health = within((await screen.findByRole('heading', { name: 'Health' })).closest('section')!)
  expect(await health.findByText('Account email')).toBeTruthy()
  expect(health.queryByText('Mail')).toBeNull()
  await openSection('Mail')
  expect(await screen.findByText('Live Mail does not send its numbers to this server yet.')).toBeTruthy()
})

test('a failed check says so and can be tried again', async () => {
  let up = false
  start(() => up ? answer({}) : refusal(503, 'unavailable', 'Down.'))
  expect(await screen.findByRole('button', { name: /^Mail\s*Could not be checked/ })).toBeTruthy()
  await openSection('Mail')
  expect(await screen.findByText('Mail could not be checked.')).toBeTruthy()
  up = true
  await press('Try again')
  await waitFor(() => expect(status()).toEqual(['Working']))
})

test('a refresh that fails takes the current numbers away and keeps the graphs', async () => {
  let up = true
  vi.useFakeTimers({ shouldAdvanceTime: true })
  start(() => up ? answer({}) : refusal(503, 'unavailable', 'Down.'))
  await openMail()
  up = false
  await act(() => vi.advanceTimersByTimeAsync(30_000))
  expect(status()).toEqual(['Could not be checked'])
  for (const name of ['Longest delay', 'Mailboxes to erase']) expect(fact(name)).toBe('No data')
  expect(screen.getByRole('slider', { name: 'Mailbox storage' })).toBeTruthy()
})

test('checks again every 30 seconds, sooner when a reading runs out, and stops after leaving', async () => {
  let freshForMs = 80_000
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start(() => answer({ freshForMs }))
  await openMail()
  server.forget()
  await act(() => vi.advanceTimersByTimeAsync(29_000))
  expect(reads(server)).toBe(0)
  freshForMs = 5_000
  await act(() => vi.advanceTimersByTimeAsync(1_500))
  expect(reads(server)).toBe(1)
  await act(() => vi.advanceTimersByTimeAsync(5_500))
  expect(reads(server)).toBe(2)
  await openSection('Audit log')
  server.forget()
  await act(() => vi.advanceTimersByTimeAsync(120_000))
  expect(reads(server)).toBe(0)
})

test.each(['Overview', 'Mail'])('a reading that runs out during the next check is no longer current on %s', async (page) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const next = deferred()
  let reply: unknown = answer({ freshForMs: 40_000 })
  const server = start(() => reply)
  const says = () => page === 'Mail' ? status() : [within(screen.getByRole('region', { name: 'Health' })).queryByText('Mail')?.nextElementSibling?.textContent?.trim()]
  await openSection(page)
  await waitFor(() => expect(says()).toEqual(['Working']))
  server.forget()
  reply = next.promise
  await act(() => vi.advanceTimersByTimeAsync(38_000))
  expect(reads(server)).toBe(1)
  expect(says()).toEqual(['Working'])
  await act(() => vi.advanceTimersByTimeAsync(3_000))
  expect(says()).toEqual([expect.stringMatching(/^No numbers since /)])
  if (page === 'Mail') for (const name of ['Disk free', 'Last backup', 'Longest delay']) expect(fact(name)).toBe('No data')
  await act(() => next.resolve(answer({})))
  await waitFor(() => expect(says()).toEqual(['Working']))
})

test('a page that stays open keeps the newest reading and never calls it old', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start(() => answer({ freshForMs: 80_000 }))
  await openMail()
  server.forget()
  for (let step = 0; step < 24; step++) {
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(status()).toEqual(['Working'])
  }
  expect(reads(server)).toBeGreaterThanOrEqual(7)
})

test.each(['Overview', 'Mail'])('a reading that ran out on the way never looks current on %s', async (page) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const slow = deferred()
  start(() => slow.promise)
  await openSection(page)
  const seen = new Set<string>()
  const watcher = new MutationObserver(() => {
    const text = page === 'Mail' ? status() : [within(screen.getByRole('region', { name: 'Health' })).queryByText('Mail')?.nextElementSibling?.textContent?.trim()]
    for (const item of text) if (item) seen.add(item)
  })
  watcher.observe(document.body, { subtree: true, childList: true, characterData: true })
  await act(() => vi.advanceTimersByTimeAsync(3_000))
  await act(() => slow.resolve(answer({ freshForMs: 2_000 })))
  await waitFor(() => expect(seen.size).toBeGreaterThan(0))
  await act(() => vi.advanceTimersByTimeAsync(100))
  watcher.disconnect()
  expect([...seen]).toEqual([expect.stringMatching(/^No numbers since /)])
})

test('the time an answer took counts against how long its reading is current', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const slow = deferred()
  start(() => slow.promise)
  await openSection('Mail')
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  await act(() => slow.resolve(answer({ freshForMs: 12_000 })))
  await waitFor(() => expect(status()).toEqual(['Working']))
  await act(() => vi.advanceTimersByTimeAsync(2_100))
  expect(status()).toEqual([expect.stringMatching(/^No numbers since /)])
})

test('signing out stops the checks, also for an answer that is still under way', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const late = deferred()
  const server = start(() => late.promise)
  await openSection('Mail')
  await waitFor(() => expect(reads(server)).toBeGreaterThan(0))
  await signOutAndIn()
  server.forget()
  await act(() => late.resolve(answer({})))
  await act(() => vi.advanceTimersByTimeAsync(61_000))
  expect(reads(server)).toBe(0)
  expect(screen.queryByText('Mail')).toBeNull()
})

test.each(['Overview', 'System'])('a hidden %s asks for nothing until it is seen again', async (page) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start(() => answer({}))
  const paths = ['/v1/admin/system/health', ...(page === 'Overview' ? [PATH] : [])]
  server.routes[`GET ${paths[0]}`] = () => ({ ...health, mail: { status: 'ready', sampledAt: new Date().toISOString(), freshForMs: 60_000, checks: {} } })
  const asked = () => paths.map((path) => server.sent('GET', path).length)
  await openSection(page)
  await act(() => vi.advanceTimersByTimeAsync(1_000))
  server.forget()
  await act(() => vi.advanceTimersByTimeAsync(31_000))
  expect(asked()).toEqual(paths.map(() => 1))
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  await act(() => vi.advanceTimersByTimeAsync(1_000))
  server.forget()
  await act(() => vi.advanceTimersByTimeAsync(300_000))
  expect(asked()).toEqual(paths.map(() => 0))
  hidden.mockReturnValue(false)
  await act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(asked()).toEqual(paths.map(() => 1))
  hidden.mockReturnValue(true)
  await act(() => vi.advanceTimersByTimeAsync(61_000))
  await openSection('Audit log')
  await waitFor(() => expect(server.reads()).toContain('/v1/admin/audit?size=100'))
  server.forget()
  hidden.mockReturnValue(false)
  await act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  await act(() => vi.advanceTimersByTimeAsync(61_000))
  expect(server.reads()).toEqual([])
})

test('each period shows its own number of hours', async () => {
  start(() => answer({}))
  await openMail()
  const last = (name: string) => Number(screen.getByRole('slider', { name }).getAttribute('aria-valuemax'))
  for (const [name, hours, columns] of [['7 days', 168, 28], ['30 days', 720, 30], ['24 hours', 24, 24]] as const) {
    await press(name)
    for (const title of ['Longest delay', 'Mailbox storage', 'Free disk space']) expect(last(title) + 1).toBe(hours)
    expect(last('Most waiting to go out') + 1 - columns).toBeGreaterThanOrEqual(0)
    expect(last('Most waiting to go out') + 1 - columns).toBeLessThanOrEqual(1)
  }
})

test('free disk space is counted exactly', () => {
  const free = (diskUsedBytes: number, diskTotalBytes: number) => mailFacts({ ...healthy, diskUsedBytes, diskTotalBytes }, null).find((item) => item.name === 'Disk free')?.value
  for (let percent = 0; percent <= 100; percent++) expect(free((100 - percent) * 8e8, 80e9)).toBe(`${percent}%`)
  expect(free(80e9 * 0.85 + 1, 80e9)).toBe('14%')
  expect(free(80e9 - 1, 80e9)).toBe('0%')
  const full = { ...healthy, diskUsedBytes: 74.4e9, diskTotalBytes: 80e9, problems: ['disk' as const] }
  expect(mailFacts(full, null).find((item) => item.name === 'Disk free')).toMatchObject({ value: '7%', level: 'bad' })
  expect(liveMailNews({ report: { configured: true, current: full, deletions: { waiting: 0 }, hours: [] }, failed: false })).toEqual([{ level: 'bad', text: 'Disk has 7% free' }])
})

test('a hidden tab waits and checks once when it is seen again', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const server = start(() => answer({}))
  await openMail()
  server.forget()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  await act(() => vi.advanceTimersByTimeAsync(300_000))
  expect(reads(server)).toBe(0)
  hidden.mockReturnValue(false)
  await act(() => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(reads(server)).toBe(1)
})

test('an answer that arrives after leaving is not shown on the next visit', async () => {
  const late = deferred()
  let answers = 0
  const server = start(() => ++answers === 2 ? late.promise : answers === 1 ? answer({}) : new Promise(() => {}))
  await waitFor(() => expect(reads(server)).toBe(1))
  await openSection('Mail')
  await waitFor(() => expect(reads(server)).toBe(2))
  await openSection('Audit log')
  await openSection('Mail')
  await act(() => late.resolve(answer({ problems: ['overdue'], overdueSeconds: 9000 })))
  expect(status()).toEqual([])
  expect(screen.getByText('Loading…')).toBeTruthy()
})

test('an hour without readings stays a gap', () => {
  const now = Date.parse('2026-12-28T12:40:00Z')
  const hour = (at: string, queuedPeak?: number): MailHour => ({ hour: at, readings: 1, queuedPeak })
  const points = hourlyPoints([hour('2026-12-28T09:00:00Z', 4), hour('2026-12-28T11:00:00Z'), hour('2026-12-28T12:00:00Z', 0)], 5, now, (item) => item.queuedPeak)
  expect(points.map((point) => point.values[0])).toEqual([null, 4, null, null, 0])
  expect(points.at(-1)?.t).toBe(Date.parse('2026-12-28T12:00:00Z'))
})

test('an hour ahead of this computer is not cut off', () => {
  const points = hourlyPoints([{ hour: '2026-12-28T13:00:00Z', readings: 1, queuedPeak: 7 }], 2, Date.parse('2026-12-28T12:59:58Z'), (item) => item.queuedPeak)
  expect(points.map((point) => point.values[0])).toEqual([null, 7])
})

test('daily peaks follow the local day and keep days without readings empty', () => {
  vi.stubEnv('TZ', 'Europe/Vilnius')
  const at = (time: string, value: number | null) => ({ t: Date.parse(time), values: [value] })
  expect(peaks([at('2026-12-26T21:00:00Z', 9), at('2026-12-26T22:00:00Z', null), at('2026-12-27T21:00:00Z', null), at('2026-12-27T22:00:00Z', 2), at('2026-12-28T01:00:00Z', 6), at('2026-12-28T02:00:00Z', null)], DAY)).toEqual([
    at('2026-12-25T22:00:00Z', 9), at('2026-12-26T22:00:00Z', null), at('2026-12-27T22:00:00Z', 6),
  ])
})

test('daily and quarterly peaks follow local time across both clock changes', () => {
  vi.stubEnv('TZ', 'Europe/Vilnius')
  const starts = (first: string, hours: number, size: number) => peaks(Array.from({ length: hours }, (_, index) => ({ t: Date.parse(first) + index * HOUR, values: [index] })), size).map(({ t, values }) => [new Date(t).toISOString().slice(0, 16), values[0]])
  expect(starts('2026-10-23T21:00:00Z', 73, DAY)).toEqual([['2026-10-23T21:00', 23], ['2026-10-24T21:00', 48], ['2026-10-25T22:00', 72]])
  expect(starts('2026-03-27T22:00:00Z', 71, DAY)).toEqual([['2026-03-27T22:00', 23], ['2026-03-28T22:00', 46], ['2026-03-29T21:00', 70]])
  expect(starts('2026-10-24T21:00:00Z', 13, 6 * HOUR)).toEqual([['2026-10-24T21:00', 6], ['2026-10-25T04:00', 12]])
})

test('hours stay as they are where the clock is half an hour off', () => {
  vi.stubEnv('TZ', 'Asia/Kolkata')
  const points = [{ t: Date.parse('2026-12-28T12:00:00Z'), values: [4] }]
  expect(peaks(points, HOUR)).toEqual(points)
})

test('times and sizes read naturally', () => {
  expect([20, 60, 3600, 7560, 28.5 * 3600, 3 * 86400].map(duration)).toEqual(['under 1 min', '1 min', '1 h', '2 h 6 min', '28 h', '3 days'])
  expect(byteScale(9.2e9).text(9.2)).toBe('9.2 GB')
  expect(byteScale(80e9).text(48.8)).toBe('49 GB')
  expect(byteScale(35e6).text(35)).toBe('35 MB')
})
