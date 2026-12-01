import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, DailyTotals, ProjectNumbers } from '../src/lib/types'
import { desktopLabel, niceCeiling, weekNote, weekStart, weeklyTotals, weeksBetween } from '../src/lib/projectNumbers'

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

afterEach(() => {
  cleanup()
  api.request.mockReset()
  vi.useRealTimers()
})

test('weeks start on Monday in UTC, keep the last total and add up new accounts', () => {
  expect(weekStart('2026-11-30')).toBe('2026-11-30')
  expect(weekStart('2026-12-06')).toBe('2026-11-30')
  expect(weekStart('2026-11-29')).toBe('2026-11-23')
  const weeks = weeklyTotals([day('2026-12-02', { accounts: 12, newAccounts: 2 }), day('2026-11-30', { accounts: 10, newAccounts: 1 }), day('2026-11-24', { accounts: 9, newAccounts: 4 })])
  expect(weeks).toEqual([
    { start: '2026-11-23', accounts: 9, newAccounts: 4, desktopsActive7d: 5, days: 1 },
    { start: '2026-11-30', accounts: 12, newAccounts: 3, desktopsActive7d: 5, days: 2 },
  ])
})

test('a week with no rows is left out rather than filled in, and keeps its place by date', () => {
  const weeks = weeklyTotals([day('2026-11-02'), day('2026-11-23')])
  expect(weeks.map((week) => week.start)).toEqual(['2026-11-02', '2026-11-23'])
  expect(weeksBetween(weeks[0].start, weeks[1].start)).toBe(3)
})

test('a week with fewer than seven days says so, and only the current week says so far', () => {
  const full = weeklyTotals(['2026-11-02', '2026-11-03', '2026-11-04', '2026-11-05', '2026-11-06', '2026-11-07', '2026-11-08'].map((date) => day(date)))[0]
  expect(weekNote(full, '2026-12-01')).toBe('')
  const partial = weeklyTotals([day('2026-11-02'), day('2026-11-03')])[0]
  expect(weekNote(partial, '2026-12-01')).toBe(', 2 of 7 days recorded')
  const current = weeklyTotals([day('2026-11-30')])[0]
  expect(weekNote(current, '2026-12-01')).toBe(' so far')
  expect(weekNote(current, '2026-12-08')).toBe(', 1 of 7 days recorded')
})

test('axis tops are round numbers and empty desktop names read Unknown', () => {
  expect([0, 3, 5, 7, 13, 23, 240, 1001].map(niceCeiling)).toEqual([4, 4, 6, 8, 20, 30, 300, 2000])
  for (const value of [5, 7, 13, 23, 99, 240, 1001, 45000]) expect(Number.isInteger(niceCeiling(value) / 2)).toBe(true)
  expect(desktopLabel('', 'platform')).toBe('Unknown')
  expect(desktopLabel('other', 'version')).toBe('Other')
  expect(desktopLabel('macos', 'platform')).toBe('macOS')
  expect(desktopLabel('0.7.0', 'version')).toBe('0.7.0')
})

test('the overview shows the totals, three weekly charts with a table view, and the desktop breakdown', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-01T12:00:00Z'))
  mockApp(numbers([day('2026-11-17', { accounts: 8 }), day('2026-11-24', { accounts: 10 }), day('2026-12-01', { accounts: 12, newAccounts: 2 })]))
  render(App)
  const section = await screen.findByRole('region', { name: 'Project' })
  expect(within(section).getByText('Signed in on the website in the last 30 days')).toBeTruthy()
  expect(within(section).getByText('Sync vaults')).toBeTruthy()
  for (const title of ['Accounts', 'New accounts each week', 'Desktops seen in the last 7 days']) {
    expect(within(section).getAllByText(title).length).toBeGreaterThan(0)
  }
  expect(within(section).getAllByText('Show as a table')).toHaveLength(3)
  const lastWeek = section.querySelectorAll('.project-chart')[0].querySelectorAll('rect.hit')[2]
  await fireEvent.pointerEnter(lastWeek)
  expect(within(section).getByText('12 accounts')).toBeTruthy()
  expect(within(section).getByText(/^Week of .* so far$/)).toBeTruthy()
  const table = section.querySelectorAll('.project-chart')[0].querySelector('table') as HTMLElement
  expect(within(table).getByText(/ so far$/)).toBeTruthy()
  expect(within(section).getByText('Accounts with Sync')).toBeTruthy()
  await fireEvent.pointerLeave(lastWeek)
  expect(within(section).queryByText('12 accounts')).toBeNull()
  expect(within(section).getAllByRole('img', { name: /^Accounts, / })).toHaveLength(1)
  expect(within(section).getByText('Linux')).toBeTruthy()
  expect(within(section).getAllByText('Unknown')).toHaveLength(2)
  expect(within(section).getByText('Other')).toBeTruthy()
  expect(section.textContent).not.toMatch(/@|acct_|device/)
})

test('a fresh install with too little history says when the charts start', async () => {
  mockApp(numbers([day('2026-12-01')]))
  render(App)
  const section = await screen.findByRole('region', { name: 'Project' })
  expect(within(section).getByText('The charts appear once daily totals cover two calendar weeks.')).toBeTruthy()
  expect(within(section).queryByText('Show as a table')).toBeNull()
})

test('weeks keep their place by date when weeks are missing between them', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-01T12:00:00Z'))
  mockApp(numbers([day('2026-11-02', { accounts: 8 }), day('2026-11-09', { accounts: 9 }), day('2026-11-30', { accounts: 12 })]))
  render(App)
  const section = await screen.findByRole('region', { name: 'Project' })
  const line = section.querySelector('.project-chart path.mark-line')?.getAttribute('d') ?? ''
  const xs = [...line.matchAll(/[ML]([0-9.]+),/g)].map((match) => Number(match[1]))
  expect(xs).toHaveLength(3)
  expect((xs[2] - xs[1]) / (xs[1] - xs[0])).toBeCloseTo(3, 1)
  expect([...line.matchAll(/[ML]/g)].map((match) => match[0]).join('')).toBe('MLM')
})

test('an admin is told when the project numbers could not be loaded', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin }
    if (path === '/v1/admin/overview') return { overview: { users: 12 }, numbersUnavailable: true }
    return {}
  })
  render(App)
  expect(await screen.findByText('The project numbers could not be loaded. Open the Overview again in a moment.')).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'Project' })).toBeNull()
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
  expect(screen.queryByRole('region', { name: 'Project' })).toBeNull()
  expect(screen.queryByText(/could not be loaded/)).toBeNull()
})

test('a week alone between gaps still shows as a point on the line', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-01T12:00:00Z'))
  mockApp(numbers([day('2026-11-02', { accounts: 8 }), day('2026-11-23', { accounts: 9 }), day('2026-11-30', { accounts: 12 })]))
  render(App)
  const section = await screen.findByRole('region', { name: 'Project' })
  const chart = section.querySelectorAll('.project-chart')[0]
  expect(chart.querySelectorAll('circle.lone')).toHaveLength(1)
})
