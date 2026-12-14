import { cleanup, render, screen, within } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AccountBootstrap } from '../src/lib/auth'

const auth = vi.hoisted(() => ({
  loadAuthState: vi.fn(),
  getAccountBootstrap: vi.fn(),
}))

vi.mock('../src/lib/auth', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../src/lib/auth')>()
  return { ...actual, ...auth }
})

import App from '../src/App.svelte'

const account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: false }
let requested: string[] = []

function bootstrap(billing: boolean | undefined): AccountBootstrap {
  return {
    account,
    deploymentProfile: 'project',
    access: { betaAccess: false, emailVerified: true, downloadsAllowed: false, licences: [] },
    licences: [],
    capabilities: { desktopLinking: true, passkeys: false, browserHelper: false, notifications: true, ...(billing === undefined ? {} : { billing }) },
    notificationCounts: { security: 0, support: 0, product: 0 },
    security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-11-20T10:00:00Z', credentialSetupRequired: false },
  }
}

beforeEach(() => {
  requested = []
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(String(input))
    requested.push(url.pathname)
    if (url.hostname !== 'api.test.invalid') throw new Error(`a request left the fake API: ${url.href}`)
    if (url.pathname === '/v1/account/billing') return new Response(JSON.stringify({ state: 'none', cancelAtPeriodEnd: false }), { status: 200 })
    if (url.pathname === '/v1/plans') return new Response(JSON.stringify({ plans: [{ id: 'sync', price: '12.50', annualPrice: '125.00', currency: 'SEK' }] }), { status: 200 })
    return new Response(JSON.stringify({ error: { code: 'not_found', message: 'Not found.' } }), { status: 404 })
  }))
  auth.loadAuthState.mockResolvedValue({ state: 'authenticated', account })
})

afterEach(() => {
  cleanup()
  Object.values(auth).forEach((mock) => mock.mockReset())
  vi.unstubAllGlobals()
  window.history.replaceState({}, '', '/')
})

async function navigation() {
  return within(await screen.findByRole('navigation', { name: 'Portal navigation' }))
}

test('the navigation shows Sync plan when the server says billing is on', async () => {
  auth.getAccountBootstrap.mockResolvedValue(bootstrap(true))
  window.history.replaceState({}, '', '/account')
  render(App, { initialPath: '/account' })
  const nav = await navigation()
  const link = await nav.findByRole('link', { name: 'Sync plan' })
  expect(link.getAttribute('href')).toBe('/account/billing')
  expect(nav.getAllByRole('link').map((item) => item.textContent?.trim())).toEqual(['Overview', 'Security', 'Sessions', 'Desktops', 'Sync plan', 'Notifications', 'Activity', 'Support'])
})

test('with billing off or unknown the navigation has no Sync plan entry and the Overview makes no billing request', async () => {
  for (const billing of [false, undefined]) {
    auth.getAccountBootstrap.mockResolvedValue(bootstrap(billing))
    window.history.replaceState({}, '', '/account')
    render(App, { initialPath: '/account' })
    const nav = await navigation()
    await vi.waitFor(() => expect(auth.getAccountBootstrap).toHaveBeenCalled())
    await screen.findByText('Not granted')
    expect(nav.queryByRole('link', { name: 'Sync plan' })).toBeNull()
    expect(requested.filter((path) => path.startsWith('/v1/account/billing') || path === '/v1/plans')).toEqual([])
    cleanup()
    auth.getAccountBootstrap.mockReset()
  }
})

test('with billing off the plan address shows page not found and asks nothing about billing', async () => {
  auth.getAccountBootstrap.mockResolvedValue(bootstrap(false))
  window.history.replaceState({}, '', '/account/billing')
  render(App, { initialPath: '/account/billing' })
  expect(await screen.findByRole('heading', { level: 1, name: 'Page not found' })).toBeTruthy()
  expect((await navigation()).queryByRole('link', { name: 'Sync plan' })).toBeNull()
  expect(requested.filter((path) => path.startsWith('/v1/account/billing') || path === '/v1/plans')).toEqual([])
  expect(document.title).toBe('Page not found, Sesame account')
})

test('with billing on the plan address opens the plan page', async () => {
  auth.getAccountBootstrap.mockResolvedValue(bootstrap(true))
  window.history.replaceState({}, '', '/account/billing')
  render(App, { initialPath: '/account/billing' })
  expect(await screen.findByRole('heading', { level: 1, name: 'Sync plan' })).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Continue to payment' })).toBeTruthy()
  expect((await navigation()).getByRole('link', { name: 'Sync plan' }).getAttribute('aria-current')).toBe('page')
})

test('when the account details cannot be loaded the plan address says so instead of page not found', async () => {
  auth.getAccountBootstrap.mockRejectedValue(new Error('Account details are temporarily unavailable.'))
  window.history.replaceState({}, '', '/account/billing')
  render(App, { initialPath: '/account/billing' })
  expect(await screen.findByText('Your account details could not be loaded.')).toBeTruthy()
  expect(screen.queryByRole('heading', { level: 1, name: 'Page not found' })).toBeNull()
  expect(requested.filter((path) => path.startsWith('/v1/account/billing'))).toEqual([])
})
