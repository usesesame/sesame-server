import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AdminAccount, DailyTotals, ProjectNumbers } from '../src/lib/types'
import { DAY, axisTop, dailyPoints, dayTime, periodStart, sumBetween, weekStart, weeklySums } from '../src/lib/charts/points'
import { desktopLabel } from '../src/pages/overviewFigures'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

vi.stubGlobal('ResizeObserver', class {
  observe() {}
  unobserve() {}
  disconnect() {}
})

const admin: AdminAccount = { id: 'readonly-test', email: 'readonly@example.invalid', role: 'readonly', mfaVerified: true, suspended: false, createdAt: '2026-01-01T00:00:00Z', permissions: ['users:read'] }

function day(date: string, overrides: Partial<DailyTotals> = {}): DailyTotals {
  return { day: date, accounts: 10, verifiedAccounts: 9, newAccounts: 1, webActive30d: 4, desktopsLinked: 6, desktopsActive7d: 5, syncVaults: 3, syncLicences: 2, newTickets: 0, ...overrides }
}

function numbers(days: DailyTotals[], overrides: Partial<ProjectNumbers> = {}): ProjectNumbers {
  return { accounts: 12, verifiedAccounts: 11, newAccounts30d: 3, webActive30d: 4, desktopsLinked: 6, desktopsActive7d: 5, syncVaults: 3, syncLicences: 2, platforms: [{ name: 'linux', count: 4 }, { name: '', count: 2 }, { name: 'other', count: 1 }], versions: [{ name: '0.7.0', count: 5 }, { name: '', count: 1 }], days, ...overrides }
}

function mockApp(value: ProjectNumbers) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview: { users: 12 }, numbers: value }
    return {}
  })
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-28T12:00:00Z'))
})

afterEach(() => {
  cleanup()
  api.request.mockReset()
  vi.useRealTimers()
})

const joined = (days: DailyTotals[]) => dailyPoints(days, (item) => [item.newAccounts])
const everyDay = (first: string, count: number, overrides: (index: number) => Partial<DailyTotals> = () => ({})) =>
  Array.from({ length: count }, (_, index) => day(new Date(dayTime(first) + index * DAY).toISOString().slice(0, 10), overrides(index)))

test('weeks start on Monday in UTC and add up new accounts', () => {
  expect(weekStart(dayTime('2026-12-06'))).toBe(dayTime('2026-11-30'))
  expect(weekStart(dayTime('2026-11-30'))).toBe(dayTime('2026-11-30'))
  const weeks = weeklySums(joined(everyDay('2026-11-23', 9, (index) => ({ newAccounts: index }))), Date.parse('2026-12-02T12:30:00Z'))
  expect(weeks).toEqual([
    { t: dayTime('2026-11-23'), values: [21] },
    { t: dayTime('2026-11-30'), values: [15], note: 'so far' },
  ])
})

test('a missing day stays a gap and a week with missing days says so', () => {
  const points = joined([day('2026-11-02'), day('2026-11-04'), day('2026-11-17')])
  expect(points).toHaveLength(16)
  expect(points.slice(0, 3).map((point) => point.values)).toEqual([[1], [null], [1]])
  expect(weeklySums(points, dayTime('2026-12-28')).map((week) => [week.values[0], week.note])).toEqual([
    [2, '2 of 7 days recorded'], [null, undefined], [1, '1 of 7 days recorded'],
  ])
})

test('the current week names its missing days, and days not recorded lately are missing too', () => {
  const now = Date.parse('2026-11-01T12:00:00Z')
  const week = everyDay('2026-10-26', 6)
  const last = (days: DailyTotals[]) => weeklySums(dailyPoints(days, (item) => [item.newAccounts], now), now).at(-1)
  expect(last(week)).toEqual({ t: dayTime('2026-10-26'), values: [6], note: 'so far' })
  expect(last(week.filter((item) => item.day !== '2026-10-28'))).toEqual({ t: dayTime('2026-10-26'), values: [5], note: 'so far, 1 day missing' })
  expect(last(week.slice(0, 4))).toEqual({ t: dayTime('2026-10-26'), values: [4], note: 'so far, 2 days missing' })
})

test('yesterday is not missing before the server had time to record it', async () => {
  mockApp(numbers(everyDay('2026-07-06', 174)))
  for (const [time, missing] of [['2026-12-28T01:59:00Z', false], ['2026-12-28T02:01:00Z', true]] as const) {
    vi.setSystemTime(new Date(time))
    render(App)
    expect(!!(await chart('New accounts')).queryByText('in 12 weeks, 1 day missing')).toBe(missing)
    await fireEvent.keyDown((await chart('New accounts')).getByRole('slider'), { key: 'End' })
    expect((await chart('New accounts')).getByText(missing ? 'Week of Dec 21, 6 of 7 days recorded' : 'Week of Dec 21, so far')).toBeTruthy()
    cleanup()
  }
})

test('changing the period does not move the moment the numbers were read', async () => {
  vi.setSystemTime(new Date('2026-12-28T01:59:00Z'))
  mockApp(numbers(everyDay('2026-07-06', 174)))
  render(App)
  const joined = await chart('New accounts')
  await fireEvent.click(joined.getByRole('button', { name: 'Show new accounts as a table' }))
  const said = () => [joined.getByText(/on the period before|in 12 weeks/).textContent, within(joined.getByRole('table')).getAllByRole('row')[1].textContent]
  const before = said()
  expect(before[1]).toBe('Week of Dec 21, so far6')
  vi.setSystemTime(new Date('2026-12-28T02:01:00Z'))
  await fireEvent.click(screen.getByRole('button', { name: '6 months' }))
  await fireEvent.click(screen.getByRole('button', { name: '12 weeks' }))
  expect(said()).toEqual(before)
})

test('a period covers whole weeks and never claims more history than there is', () => {
  const long = joined(everyDay('2026-08-03', 146))
  expect(new Date(long.at(-1)!.t).toISOString().slice(0, 10)).toBe('2026-12-26')
  expect(periodStart(long, 84)).toEqual({ from: dayTime('2026-10-05'), whole: true })
  expect(periodStart(long, 28)).toEqual({ from: dayTime('2026-11-29'), whole: true })
  expect(periodStart(long, 182)).toEqual({ from: dayTime('2026-08-03'), whole: false })
})

test('a comparison needs every day of the period', () => {
  const days = everyDay('2026-11-02', 14)
  expect(sumBetween(joined(days), dayTime('2026-11-02'), dayTime('2026-11-16'))).toBe(14)
  expect(sumBetween(joined(days.filter((item) => item.day !== '2026-11-05')), dayTime('2026-11-02'), dayTime('2026-11-16'))).toBeNull()
  expect(sumBetween(joined(days), dayTime('2026-10-26'), dayTime('2026-11-09'))).toBeNull()
})

test('axis steps are whole numbers above the largest value and empty desktop names read Unknown', () => {
  expect([0, 3, 5, 13, 99, 460, 1001].map(axisTop)).toEqual([4, 4, 8, 16, 100, 600, 1200])
  for (let value = 0; value < 3000; value += 7) {
    expect(axisTop(value)).toBeGreaterThanOrEqual(value)
    expect(Number.isInteger(axisTop(value) / 4)).toBe(true)
  }
  expect(desktopLabel('', 'platform')).toBe('Unknown')
  expect(desktopLabel('other', 'version')).toBe('Other')
  expect(desktopLabel('macos', 'platform')).toBe('macOS')
  expect(desktopLabel('0.7.0', 'version')).toBe('0.7.0')
})

const chart = async (name: string) => within(await screen.findByRole('region', { name }))

test('the overview charts all nine series, reads one day on every chart and opens a table', async () => {
  mockApp(numbers(everyDay('2026-07-06', 175, (index) => ({ accounts: 100 + index, verifiedAccounts: 90 + index, desktopsActive7d: 40, desktopsLinked: 61, syncLicences: 7, newTickets: 2 }))))
  render(App)
  await chart('Growth')
  expect(screen.queryByText('Charts could not be loaded.')).toBeNull()
  for (const name of ['Accounts', 'New accounts', 'Desktops', 'Website users in 30 days', 'Sync', 'New tickets']) await chart(name)
  const accounts = await chart('Accounts')
  expect(accounts.getByText('12')).toBeTruthy()
  await fireEvent.keyDown(accounts.getByRole('slider'), { key: 'Home' })
  expect(accounts.getByText('191')).toBeTruthy()
  expect(accounts.getByText('181')).toBeTruthy()
  expect((await chart('Desktops')).getByText('40', { selector: 'strong' })).toBeTruthy()
  expect((await chart('Desktops')).getByText('61')).toBeTruthy()
  expect((await chart('New tickets')).getByText('14')).toBeTruthy()
  expect((await chart('New tickets')).getByText(/^Week of /)).toBeTruthy()
  await fireEvent.keyDown(accounts.getByRole('slider'), { key: 'Escape' })
  expect(accounts.queryByText('191')).toBeNull()
  await fireEvent.click(accounts.getByRole('button', { name: 'Show accounts as a table' }))
  const rows = within(accounts.getByRole('table')).getAllByRole('row')
  expect(rows[1].textContent).toContain('274')
  expect(rows).toHaveLength(85)
  await fireEvent.click(screen.getByRole('button', { name: '4 weeks' }))
  expect(within(accounts.getByRole('table')).getAllByRole('row')).toHaveLength(29)
})

test('each chart says how much changed since the period began', async () => {
  vi.setSystemTime(new Date('2026-12-27T12:00:00Z'))
  mockApp(numbers(everyDay('2026-07-06', 175, (index) => ({ accounts: 100 + index, desktopsActive7d: 5, webActive30d: 6, newAccounts: index < 91 ? 1 : 2, newTickets: index < 91 ? 2 : 1 })), { accounts: 300 }))
  render(App)
  await chart('Growth')
  const readouts = () => ['Accounts', 'New accounts', 'Desktops', 'Website users in 30 days', 'New tickets'].map((name) => {
    const [figure, note] = screen.getByRole('region', { name }).querySelectorAll('.readout strong, .readout > span')
    return `${figure.textContent}, ${note.textContent}`
  })
  expect(readouts()).toEqual(['300, +109 in 12 weeks', '168, +84 on the period before', '5, No change in 12 weeks', '4, −2 in 12 weeks', '84, −84 on the period before'])
  await fireEvent.click(screen.getByRole('button', { name: '4 weeks' }))
  expect(readouts()).toEqual(['300, +53 in 4 weeks', '56, No change on the period before', '5, No change in 4 weeks', '4, −2 in 4 weeks', '28, No change on the period before'])
  expect(screen.getByRole('region', { name: 'New accounts' }).querySelector('[role=slider]')?.getAttribute('aria-valuemax')).toBe('27')
  await fireEvent.click(screen.getByRole('button', { name: '6 months' }))
  expect(readouts()).toEqual(['300, +200 since Jul 6', '259, since Jul 6', '5, No change since Jul 6', '4, −2 since Jul 6', '266, since Jul 6'])
  expect(screen.getByRole('region', { name: 'New accounts' }).querySelector('[role=slider]')?.getAttribute('aria-valuemax')).toBe('24')
})

test('days that are missing or were never recorded are not counted as nothing', async () => {
  vi.setSystemTime(new Date('2026-12-27T12:00:00Z'))
  const said = (name: string) => [...screen.getByRole('region', { name }).querySelectorAll('.readout strong, .readout > span')].map((item) => item.textContent)
  const show = async (days: DailyTotals[]) => {
    cleanup()
    mockApp(numbers(days))
    render(App)
    await chart('Growth')
  }
  await show([])
  expect([said('Accounts'), said('New accounts')]).toEqual([['12', ''], ['No data', '']])
  expect(document.body.textContent).not.toMatch(/Jan 1|1970/)
  const days = everyDay('2026-07-06', 174)
  await show(days.filter((item) => item.day !== '2026-11-05'))
  expect([said('New accounts'), said('New tickets')]).toEqual([['82', 'in 12 weeks, 1 day missing'], ['0', 'in 12 weeks, 1 day missing']])
  await show(days.filter((item) => !['2026-10-05', '2026-10-06'].includes(item.day)))
  expect([said('Accounts'), said('New accounts')]).toEqual([['12', '+2 since Oct 7'], ['81', 'in 12 weeks, 2 days missing']])
})

test('the names beside the charts read the same totals as the headlines', async () => {
  mockApp(numbers(everyDay('2026-12-01', 5), { accounts: 8, verifiedAccounts: 7, desktopsLinked: 21, syncLicences: 13 }))
  render(App)
  await chart('Growth')
  const names = (name: string) => [...screen.getByRole('region', { name }).querySelectorAll('.readout li')].map((item) => item.textContent)
  expect([names('Accounts'), names('Desktops'), names('Sync')]).toEqual([['All', 'Verified7'], ['Used in 7 days', 'Linked21'], ['Vaults', 'Accounts with Sync13']])
})

test('without an earlier period there is nothing to compare with', async () => {
  vi.setSystemTime(new Date('2026-12-27T12:00:00Z'))
  mockApp(numbers(everyDay('2026-10-05', 84)))
  render(App)
  expect((await chart('New accounts')).getByText('in 12 weeks')).toBeTruthy()
  expect((await chart('Accounts')).getByText('+2 in 12 weeks')).toBeTruthy()
})

test('a role without support access gets no ticket chart', async () => {
  mockApp(numbers(everyDay('2026-12-01', 20).map((item) => ({ ...item, newTickets: undefined }))))
  render(App)
  await chart('New accounts')
  expect(screen.queryByRole('region', { name: 'New tickets' })).toBeNull()
})

test('a fresh install says when the lines start and shows the desktops it has', async () => {
  mockApp(numbers([day('2026-12-01')]))
  render(App)
  expect((await chart('Accounts')).getByText('Starts after two days of numbers')).toBeTruthy()
  expect(screen.getByText('Linux')).toBeTruthy()
  expect(screen.getAllByText('Unknown').length).toBeGreaterThan(0)
  expect(document.body.textContent).not.toMatch(/acct_/)
})

test('missing days leave a gap in the line', async () => {
  mockApp(numbers([...everyDay('2026-12-01', 3), ...everyDay('2026-12-08', 3)]))
  render(App)
  await chart('Website users in 30 days')
  const line = document.querySelector('[aria-label="Website users in 30 days"] path.line')?.getAttribute('d') ?? ''
  expect(line.replace(/[^ML]/g, '')).toBe('MLLMLL')
})

test('an admin is told when the project numbers could not be loaded', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview: { users: 12 }, numbersUnavailable: true }
    return {}
  })
  render(App)
  expect(await screen.findByText('Charts could not be loaded.')).toBeTruthy()
  expect(screen.getByText('12')).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'Growth' })).toBeNull()
})

test('an admin whose role cannot read users sees no project section and no error', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: { ...admin, role: 'ops', permissions: [] } }
    if (path === '/v1/admin/overview') return { overview: { users: 12 } }
    return {}
  })
  render(App)
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByRole('region', { name: 'Growth' })).toBeNull()
  expect(screen.queryByText(/could not be loaded/)).toBeNull()
})
