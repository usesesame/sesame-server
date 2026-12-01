import { afterEach, expect, test, vi } from 'vitest'
import { ApiError } from '../src/lib/api'
import { StripeAddressError, billingFailure, formatPrice, formatWait, getBillingState, getSyncPrices, isStripeAddress, lastWithdrawalMinute, openBillingPortal, startCheckout, withdrawPurchase } from '../src/lib/billing'

afterEach(() => {
  vi.unstubAllGlobals()
})

function json(status: number, body: unknown, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })
}

function stubApi(routes: Record<string, () => Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input))
    const method = (init?.method ?? 'GET').toUpperCase()
    if (url.hostname !== 'api.test.invalid') throw new Error(`a request left the fake API: ${url.href}`)
    if (url.pathname === '/v1/auth/csrf') return json(200, { token: 'csrf-test' })
    const route = routes[`${method} ${url.pathname}`]
    if (!route) throw new Error(`unexpected request ${method} ${url.pathname}`)
    return route()
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

test('accepts only https addresses on stripe.com or one of its subdomains', () => {
  for (const address of [
    'https://checkout.stripe.com/c/pay/cs_test_fictional0001',
    'https://billing.stripe.com/p/session/test_fictional0001',
    'https://stripe.com/fictional',
    'https://CHECKOUT.STRIPE.COM/c/pay/cs_test_fictional0002',
  ]) expect(isStripeAddress(address), address).toBe(true)
  for (const address of [
    'http://checkout.stripe.com/c/pay/cs_test_fictional0001',
    'https://stripe.com.example.invalid/pay',
    'https://evilstripe.com/pay',
    'https://checkout.stripe.co/pay',
    'https://checkout.stripe.com:8443/pay',
    'https://user:secret@checkout.stripe.com/pay',
    'https://.stripe.com/pay',
    'javascript:alert(1)',
    'data:text/html,stripe.com',
    '//checkout.stripe.com/pay',
    '/account/billing',
    '',
  ]) expect(isStripeAddress(address), address).toBe(false)
  expect(isStripeAddress(undefined)).toBe(false)
  expect(isStripeAddress(42)).toBe(false)
  expect(isStripeAddress({ href: 'https://checkout.stripe.com' })).toBe(false)
})

test('checkout and the Stripe page refuse an address that is not on stripe.com', async () => {
  stubApi({
    'POST /v1/account/billing/checkout': () => json(200, { url: 'https://checkout.example.invalid/pay' }),
    'POST /v1/account/billing/portal': () => json(200, { url: 'http://billing.stripe.com/p/session/test_fictional' }),
  })
  await expect(startCheckout('monthly')).rejects.toBeInstanceOf(StripeAddressError)
  await expect(openBillingPortal()).rejects.toBeInstanceOf(StripeAddressError)
})

test('checkout sends the chosen interval with the CSRF token and returns the Stripe address', async () => {
  const fetchMock = stubApi({ 'POST /v1/account/billing/checkout': () => json(200, { url: 'https://checkout.stripe.com/c/pay/cs_test_fictional0003' }) })
  expect(await startCheckout('yearly')).toBe('https://checkout.stripe.com/c/pay/cs_test_fictional0003')
  const call = fetchMock.mock.calls.find(([input]) => String(input).endsWith('/v1/account/billing/checkout'))
  expect(call?.[1]?.body).toBe(JSON.stringify({ interval: 'yearly' }))
  expect(new Headers(call?.[1]?.headers).get('X-Sesame-CSRF')).toBe('csrf-test')
})

test('reads the plan state and refuses a state it does not know', async () => {
  stubApi({ 'GET /v1/account/billing': () => json(200, { state: 'active', interval: 'monthly', currentPeriodEnd: '2026-12-21T10:00:00Z', cancelAtPeriodEnd: false }) })
  expect(await getBillingState()).toEqual({ state: 'active', interval: 'monthly', currentPeriodEnd: '2026-12-21T10:00:00Z', cancelAtPeriodEnd: false })
  stubApi({ 'GET /v1/account/billing': () => json(200, { state: 'paid' }) })
  await expect(getBillingState()).rejects.toMatchObject({ code: 'invalid_billing_state' })
})

test('takes the Sync prices and currency from the plans response', async () => {
  stubApi({ 'GET /v1/plans': () => json(200, { plans: [{ id: 'free', price: '0', currency: 'SEK' }, { id: 'sync', price: '12.50', annualPrice: '125.00', currency: 'SEK' }] }) })
  expect(await getSyncPrices()).toEqual({ currency: 'SEK', monthly: '12.50', yearly: '125.00' })
  stubApi({ 'GET /v1/plans': () => json(200, { plans: [{ id: 'sync', price: '12.50' }] }) })
  expect(await getSyncPrices()).toBeNull()
  stubApi({ 'GET /v1/plans': () => json(200, { plans: [] }) })
  expect(await getSyncPrices()).toBeNull()
})

test('formats a price in the currency the server names', () => {
  expect(formatPrice('12.50', 'SEK')).toBe(new Intl.NumberFormat(undefined, { style: 'currency', currency: 'SEK' }).format(12.5))
  expect(formatPrice('3.00', 'EUR')).toBe(new Intl.NumberFormat(undefined, { style: 'currency', currency: 'EUR' }).format(3))
})

test('formats a Retry-After wait in plain words', () => {
  expect(formatWait(0)).toBe('1 second')
  expect(formatWait(1)).toBe('1 second')
  expect(formatWait(45)).toBe('45 seconds')
  expect(formatWait(60)).toBe('1 minute')
  expect(formatWait(61)).toBe('2 minutes')
  expect(formatWait(3600)).toBe('1 hour')
  expect(formatWait(7201)).toBe('3 hours')
})

test('gives each failure its own sentence', () => {
  const failure = (code: string, status: number, retryAfter?: number) => billingFailure(new ApiError('server text', { code, status, retryAfter }))
  expect(failure('billing_account_busy', 409)).toBe('This account is being updated, so nothing was started. Wait a moment, then try again.')
  expect(failure('billing_subscription_exists', 409)).toBe('This account already has a Sesame Sync plan, so a new one was not started. Reload the page to see it.')
  expect(failure('too_many_attempts', 429, 90)).toBe('Too many attempts in a short time. Try again in 2 minutes.')
  expect(failure('too_many_attempts', 429)).toBe('Too many attempts in a short time. Wait a little, then try again.')
  expect(failure('billing_unavailable', 503, 5)).toBe('Billing is not available right now. Try again in a few minutes.')
  expect(failure('network_error', 0)).toBe('Sesame could not reach the account service. Check your connection and try again.')
  expect(failure('offline', 0)).toBe('Sesame could not reach the account service. Check your connection and try again.')
  expect(failure('timeout', 0)).toBe('Sesame could not reach the account service. Check your connection and try again.')
  expect(failure('billing_customer_not_found', 404)).toBe('There is no billing record for this account yet, so there is nothing to manage on Stripe.')
  expect(billingFailure(new StripeAddressError())).toBe('The payment page address was not on stripe.com, so Sesame did not open it. Try again, or ask support if it keeps happening.')
})

test('reads the Retry-After wait from a rate-limited checkout', async () => {
  stubApi({ 'POST /v1/account/billing/checkout': () => json(429, { error: { code: 'too_many_attempts', message: 'Try again later.' } }, { 'Retry-After': '30' }) })
  const reason = await startCheckout('monthly').catch((error: unknown) => error)
  expect(billingFailure(reason)).toBe('Too many attempts in a short time. Try again in 30 seconds.')
})

test('the billing state reader accepts the unfinished and paused states', async () => {
  for (const state of ['incomplete', 'paused'] as const) {
    stubApi({ 'GET /v1/account/billing': () => json(200, { state, cancelAtPeriodEnd: false }) })
    expect((await getBillingState()).state).toBe(state)
  }
})

test('a withdrawal posts with the CSRF token and returns the new state', async () => {
  const fetchMock = stubApi({ 'POST /v1/account/billing/withdraw': () => json(202, { state: 'active', cancelAtPeriodEnd: false, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: true }) })
  expect(await withdrawPurchase()).toEqual({ state: 'active', cancelAtPeriodEnd: false, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: true })
  const call = fetchMock.mock.calls.find(([input]) => String(input).endsWith('/v1/account/billing/withdraw'))
  expect(call?.[1]?.method).toBe('POST')
  expect(new Headers(call?.[1]?.headers).get('X-Sesame-CSRF')).toBe('csrf-test')
  stubApi({ 'POST /v1/account/billing/withdraw': () => json(409, { error: { code: 'withdrawal_period_over', message: 'x' } }) })
  await expect(withdrawPurchase()).rejects.toMatchObject({ code: 'withdrawal_period_over' })
})

test('the last minute to withdraw is one minute before the deadline, and a bad deadline gives none', () => {
  expect(lastWithdrawalMinute('2026-12-15T22:00:00Z')?.toISOString()).toBe('2026-12-15T21:59:00.000Z')
  expect(lastWithdrawalMinute('not a date')).toBeNull()
})

test('the withdrawal refusals each have their own sentence', () => {
  expect(billingFailure(new ApiError('x', { code: 'withdrawal_period_over', status: 409 }))).toBe('The 14 days to withdraw from this purchase are over, so nothing was changed. You can still cancel the plan so it does not renew.')
  expect(billingFailure(new ApiError('x', { code: 'withdrawal_not_available', status: 409 }))).toBe('This account has no purchase that can be withdrawn, so nothing was changed. Reload the page to see your plan.')
})
