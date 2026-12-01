import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, DailyTotals, ProjectNumbers } from '../src/lib/types'
import { desktopLabel, niceCeiling, weekStart, weeklyTotals } from '../src/lib/projectNumbers'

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
  return { accounts: 12, verifiedAccounts: 11, newAccounts30d: 3, webActive30d: 4, desktopsLinked: 6, desktopsActive7d: 5, syncVaults: 3, syncLicences: 2, platforms: [{ name: 'linux', count: 4 }, { name: '', count: 2 }], versions: [{ name: '0.7.0', count: 5 }, { name: '', count: 1 }], days, ...overrides }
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

test('a week with no rows is left out rather than filled in', () => {
  const weeks = weeklyTotals([day('2026-11-02'), day('2026-11-23')])
  expect(weeks.map((week) => week.start)).toEqual(['2026-11-02', '2026-11-23'])
})

test('axis tops are round numbers and empty desktop names read Unknown', () => {
  expect([niceCeiling(0), niceCeiling(3), niceCeiling(7), niceCeiling(13), niceCeiling(240), niceCeiling(1001)]).toEqual([4, 4, 10, 20, 250, 2000])
  expect(desktopLabel('', 'platform')).toBe('Unknown')
  expect(desktopLabel('macos', 'platform')).toBe('macOS')
  expect(desktopLabel('0.7.0', 'version')).toBe('0.7.0')
})

test('the overview shows the totals, three weekly charts with a table view, and the desktop breakdown', async () => {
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
  await fireEvent.pointerLeave(lastWeek)
  expect(within(section).queryByText('12 accounts')).toBeNull()
  expect(within(section).getAllByRole('img', { name: /^Accounts, / })).toHaveLength(1)
  expect(within(section).getByText('Linux')).toBeTruthy()
  expect(within(section).getAllByText('Unknown')).toHaveLength(2)
  expect(section.textContent).not.toMatch(/@|acct_|device/)
})

test('a fresh install with too little history says when the charts start', async () => {
  mockApp(numbers([day('2026-12-01')]))
  render(App)
  const section = await screen.findByRole('region', { name: 'Project' })
  expect(within(section).getByText('The history starts after the first full day and needs two weeks to draw a chart.')).toBeTruthy()
  expect(within(section).queryByText('Show as a table')).toBeNull()
})
