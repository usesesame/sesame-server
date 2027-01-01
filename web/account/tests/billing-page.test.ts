import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Account } from '../src/lib/auth'
import type { BillingState } from '../src/lib/billing'
import BillingPage from '../src/pages/BillingPage.svelte'

const verified: Account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: false }
const unverified: Account = { ...verified, emailVerified: false, ready: false }
const authenticated = (account: Account) => ({ state: 'authenticated', account }) as const

type Reply = { status: number; body: unknown; headers?: Record<string, string> } | 'network'

let routes: Record<string, () => Reply> = {}
let requests: { method: string; path: string; body?: string }[] = []

function json(status: number, body: unknown, headers: Record<string, string> = {}): Reply {
  return { status, body, headers }
}

const plans = () => json(200, { plans: [{ id: 'free', price: '0', currency: 'SEK' }, { id: 'sync', price: '12.50', annualPrice: '125.00', currency: 'SEK' }] })
const sek = (amount: number) => new Intl.NumberFormat(undefined, { style: 'currency', currency: 'SEK' }).format(amount).replace(/\s/g, ' ')
const longDate = (value: string) => new Intl.DateTimeFormat(undefined, { dateStyle: 'long' }).format(new Date(value))
const longDateTime = (value: string) => new Intl.DateTimeFormat(undefined, { dateStyle: 'long', timeStyle: 'short' }).format(new Date(value))

function serve(state: BillingState | (() => Reply), extra: Record<string, () => Reply> = {}) {
  routes = {
    'GET /v1/account/billing': typeof state === 'function' ? state : () => json(200, state),
    'GET /v1/plans': plans,
    ...extra,
  }
}

beforeEach(() => {
  requests = []
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input))
    const method = (init?.method ?? 'GET').toUpperCase()
    if (url.hostname !== 'api.test.invalid') throw new Error(`a request left the fake API: ${url.href}`)
    if (url.pathname === '/v1/auth/csrf') return new Response(JSON.stringify({ token: 'csrf-test' }), { status: 200 })
    requests.push({ method, path: url.pathname, body: typeof init?.body === 'string' ? init.body : undefined })
    const route = routes[`${method} ${url.pathname}`]
    if (!route) throw new Error(`unexpected request ${method} ${url.pathname}`)
    const reply = route()
    if (reply === 'network') throw new TypeError('Failed to fetch')
    return new Response(JSON.stringify(reply.body), { status: reply.status, headers: { 'Content-Type': 'application/json', ...reply.headers } })
  }))
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  window.history.replaceState({}, '', '/')
})

function open(options: { account?: Account; available?: boolean | null; path?: string } = {}) {
  window.history.replaceState({}, '', options.path ?? '/account/billing')
  const openAddress = vi.fn()
  const account = options.account ?? verified
  render(BillingPage, { account, authState: authenticated(account), available: options.available === undefined ? true : options.available, openAddress })
  return openAddress
}

const none: BillingState = { state: 'none', cancelAtPeriodEnd: false }
const active: BillingState = { state: 'active', interval: 'yearly', currentPeriodEnd: '2027-01-15T09:00:00Z', cancelAtPeriodEnd: false }

test('with no plan it explains Sync, shows only the yearly price from the server, says who it is sold to and has one primary action', async () => {
  serve(none)
  open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Sesame Sync' })).toBeTruthy()
  expect(screen.getByText('Sesame Sync keeps your encrypted vault the same on every device you approve.')).toBeTruthy()
  expect(screen.getByText(`${sek(125)} a year`)).toBeTruthy()
  expect(screen.queryByText(`${sek(12.5)} a month`)).toBeNull()
  expect(screen.getByText('Sesame Sync is sold to people whose billing address is in an EU country. Stripe takes the payment, and Sesame never sees your card details.')).toBeTruthy()
  expect(screen.queryByRole('radio')).toBeNull()
  const buttons = screen.getAllByRole('button')
  expect(buttons.map((button) => button.textContent)).toEqual(['Continue to payment'])
  expect(buttons[0].className).toBe('button')
  expect(screen.queryByRole('alert')).toBeNull()
})

test('starting checkout asks for the yearly price and sends the browser to the Stripe address the server returned', async () => {
  serve(none, { 'POST /v1/account/billing/checkout': () => json(200, { url: 'https://checkout.stripe.com/c/pay/cs_test_fictional0004' }) })
  const openAddress = open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Continue to payment' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://checkout.stripe.com/c/pay/cs_test_fictional0004'))
  expect(requests.find((request) => request.path === '/v1/account/billing/checkout')?.body).toBe(JSON.stringify({ interval: 'yearly' }))
})

test('a checkout address that is not https on stripe.com is never opened', async () => {
  for (const address of ['https://checkout.stripe.com.example.invalid/pay', 'http://checkout.stripe.com/c/pay/cs_test_fictional0005']) {
    serve(none, { 'POST /v1/account/billing/checkout': () => json(200, { url: address }) })
    const openAddress = open()
    await fireEvent.click(await screen.findByRole('button', { name: 'Continue to payment' }))
    expect((await screen.findByRole('alert')).textContent).toContain('The payment page address was not on stripe.com, so Sesame did not open it.')
    expect(openAddress).not.toHaveBeenCalled()
    cleanup()
  }
})

test('the price comes only from the plans response, so a missing yearly price offers no checkout', async () => {
  for (const reply of [() => json(200, { plans: [{ id: 'sync', price: '12.50', currency: 'SEK' }] }), () => json(503, { error: { code: 'unavailable', message: 'x' } })]) {
    serve(none, { 'GET /v1/plans': reply })
    open()
    expect(await screen.findByText('The price could not be loaded, so a plan cannot be started right now. Reload the page to try again.')).toBeTruthy()
    expect(screen.queryByText(`${sek(12.5)} a month`)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Continue to payment' })).toBeNull()
    cleanup()
  }
})

test('while Sync is free there is nothing to start or pay', async () => {
  for (const state of [none, { ...none, state: 'ended' as const }]) {
    serve(state, { 'GET /v1/plans': () => json(200, { plans: [{ id: 'sync', price: '0', currency: 'EUR' }] }) })
    open()
    expect(await screen.findByText('It is free now, so you do not need a plan.')).toBeTruthy()
    expect(screen.queryByText(/start Sync again|could not be loaded/)).toBeNull()
    expect(screen.queryByRole('button')).toBeNull()
    cleanup()
  }
})

test.each([
  ['payment_due', 'Sync is free now and keeps working.', 'Update payment method'],
  ['paused', 'Sync is free now and keeps working. You can cancel this plan in Stripe.', 'Manage plan and invoices'],
] as const)('while Sync is free a %s plan does not say uploads stopped', async (state, text, button) => {
  serve({ state, interval: 'yearly', cancelAtPeriodEnd: false }, { 'GET /v1/plans': () => json(200, { plans: [{ id: 'sync', price: '0', currency: 'EUR' }] }) })
  open()
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText(/not upload/)).toBeNull()
  expect(screen.getByRole('button', { name: button })).toBeTruthy()
})

test('a refusal of an interval no longer sold asks for a reload', async () => {
  serve(none, { 'POST /v1/account/billing/checkout': () => json(400, { error: { code: 'billing_interval_not_offered', message: 'Sesame Sync is sold yearly.' } }) })
  open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Continue to payment' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Sesame Sync is now sold yearly only, so nothing was started. Reload the page to start a yearly plan.')
})

test('an unverified email gets a link to verify it first and no checkout', async () => {
  serve(none)
  open({ account: unverified })
  expect(await screen.findByText(/Verify your email address before you start a plan\./)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Send the verification email from Overview' }).getAttribute('href')).toBe('/account')
  expect(screen.queryByRole('button', { name: 'Continue to payment' })).toBeNull()
})

test('a server refusal for an unverified email switches to the verify message', async () => {
  serve(none, { 'POST /v1/account/billing/checkout': () => json(403, { error: { code: 'email_verification_required', message: 'Verify your email address before you manage Sesame Sync.' } }) })
  const openAddress = open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Continue to payment' }))
  expect(await screen.findByText(/Verify your email address before you start a plan\./)).toBeTruthy()
  expect(openAddress).not.toHaveBeenCalled()
})

test('an active plan shows the interval and next payment and opens the Stripe page', async () => {
  serve(active, { 'POST /v1/account/billing/portal': () => json(200, { url: 'https://billing.stripe.com/p/session/test_fictional0006' }) })
  const openAddress = open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Your plan' })).toBeTruthy()
  expect(screen.getByText('Paid yearly')).toBeTruthy()
  expect(screen.getByText('Next payment')).toBeTruthy()
  expect(screen.getByText(longDate('2027-01-15T09:00:00Z'))).toBeTruthy()
  expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Manage plan and invoices'])
  await fireEvent.click(screen.getByRole('button', { name: 'Manage plan and invoices' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://billing.stripe.com/p/session/test_fictional0006'))
})

test('a plan that cancels at period end shows the end date instead of a next payment', async () => {
  serve({ ...active, interval: 'monthly', cancelAtPeriodEnd: true })
  open()
  expect(await screen.findByText('Ends on')).toBeTruthy()
  expect(screen.queryByText('Next payment')).toBeNull()
  expect(screen.getByText('Paid monthly')).toBeTruthy()
  expect(screen.getByText('This plan does not renew. The vault on your devices is not affected when it ends.')).toBeTruthy()
})

test('a Stripe page address that is not on stripe.com is never opened', async () => {
  serve(active, { 'POST /v1/account/billing/portal': () => json(200, { url: 'https://billing.example.invalid/session' }) })
  const openAddress = open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Manage plan and invoices' }))
  expect((await screen.findByRole('alert')).textContent).toContain('was not on stripe.com')
  expect(openAddress).not.toHaveBeenCalled()
})

test('payment due says what still works until the grace end and offers to update the payment method', async () => {
  serve({ state: 'payment_due', interval: 'monthly', currentPeriodEnd: '2026-12-01T00:00:00Z', cancelAtPeriodEnd: false, graceEndsAt: '2026-11-24T18:30:00Z' }, {
    'POST /v1/account/billing/portal': () => json(200, { url: 'https://billing.stripe.com/p/session/test_fictional0007' }),
  })
  const openAddress = open()
  expect(await screen.findByText('Your last payment did not go through.')).toBeTruthy()
  expect(screen.getByText(`Sync keeps working until ${longDateTime('2026-11-24T18:30:00Z')}. After that, your devices can still download the synced vault, but new changes are not uploaded.`)).toBeTruthy()
  expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Update payment method'])
  await fireEvent.click(screen.getByRole('button', { name: 'Update payment method' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://billing.stripe.com/p/session/test_fictional0007'))
})

test('an ended plan says the vault is not affected and offers to start again', async () => {
  serve({ state: 'ended', interval: 'monthly', currentPeriodEnd: '2026-10-01T00:00:00Z', cancelAtPeriodEnd: false }, {
    'POST /v1/account/billing/checkout': () => json(200, { url: 'https://checkout.stripe.com/c/pay/cs_test_fictional0008' }),
  })
  const openAddress = open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Your plan has ended' })).toBeTruthy()
  expect(screen.getByText('The vault on your devices is not affected, and you can start Sync again below.')).toBeTruthy()
  expect(screen.getByText(`${sek(125)} a year`)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Start Sync again' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://checkout.stripe.com/c/pay/cs_test_fictional0008'))
})

test('a cancelled checkout comes back to the no-plan state with no error', async () => {
  serve(none)
  open({ path: '/account/billing' })
  expect(await screen.findByRole('button', { name: 'Continue to payment' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText(/confirming your payment/)).toBeNull()
})

test('returning from checkout confirms with the server and shows success only once the server says the plan is active', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  let state: BillingState = none
  serve(() => json(200, state))
  open({ path: '/account/billing?checkout=complete' })
  expect(await screen.findByText('We are confirming your payment with Stripe.')).toBeTruthy()
  expect(screen.queryByText('Your Sesame Sync plan is active.')).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
  await vi.advanceTimersByTimeAsync(2_000)
  expect(screen.getByText('We are confirming your payment with Stripe.')).toBeTruthy()
  expect(screen.queryByText('Your Sesame Sync plan is active.')).toBeNull()
  state = active
  await vi.advanceTimersByTimeAsync(4_000)
  expect(await screen.findByText('Your Sesame Sync plan is active.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Manage plan and invoices' })).toBeTruthy()
  expect(window.location.search).toBe('')
  expect(requests.filter((request) => request.path === '/v1/account/billing')).toHaveLength(3)
})

test('returning from checkout never shows success from the address alone and says plainly when it takes too long', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  serve(none)
  open({ path: '/account/billing?checkout=complete' })
  expect(await screen.findByText('We are confirming your payment with Stripe.')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(59_000)
  expect(screen.getByText('We are confirming your payment with Stripe.')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(2_000)
  expect(await screen.findByText('Stripe has not confirmed a payment yet. If you paid, do not pay again. Check here again in a minute.')).toBeTruthy()
  expect(screen.queryByText(/^Confirming the payment with Stripe is taking longer than usual\. You do not need to pay again\./)).toBeNull()
  expect(screen.queryByText('Your Sesame Sync plan is active.')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Continue to payment' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Reload page' })).toBeTruthy()
  const checks = requests.filter((request) => request.path === '/v1/account/billing').length
  expect(checks).toBe(7)
  await vi.advanceTimersByTimeAsync(120_000)
  expect(requests.filter((request) => request.path === '/v1/account/billing')).toHaveLength(checks)
  expect(window.location.search).toBe('?checkout=complete')
})

test('returning from checkout keeps checking through a failed check', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  let reply: Reply = 'network'
  serve(() => reply)
  open({ path: '/account/billing?checkout=complete' })
  expect(await screen.findByText('We are confirming your payment with Stripe.')).toBeTruthy()
  reply = json(200, active)
  await vi.advanceTimersByTimeAsync(2_000)
  expect(await screen.findByText('Your Sesame Sync plan is active.')).toBeTruthy()
})

test('each checkout failure gets its own sentence', async () => {
  const cases: [() => Reply, string][] = [
    [() => json(409, { error: { code: 'billing_subscription_exists', message: 'x' } }), 'This account already has a Sesame Sync plan, so a new one was not started. Reload the page to see it.'],
    [() => json(429, { error: { code: 'too_many_attempts', message: 'Try again later.' } }, { 'Retry-After': '120' }), 'Too many attempts in a short time. Try again in 2 minutes.'],
    [() => json(503, { error: { code: 'billing_unavailable', message: 'x' } }, { 'Retry-After': '5' }), 'Billing is not available right now. Try again in a few minutes.'],
    [() => 'network', 'Sesame could not reach the account service. Check your connection and try again.'],
  ]
  for (const [reply, message] of cases) {
    serve(none, { 'POST /v1/account/billing/checkout': reply })
    const openAddress = open()
    await fireEvent.click(await screen.findByRole('button', { name: 'Continue to payment' }))
    expect((await screen.findByRole('alert')).textContent).toBe(message)
    expect(openAddress).not.toHaveBeenCalled()
    expect((screen.getByRole('button', { name: 'Continue to payment' }) as HTMLButtonElement).disabled).toBe(false)
    cleanup()
  }
})

test('a failure to load the plan state says why and offers to try again', async () => {
  let reply: Reply = json(503, { error: { code: 'billing_unavailable', message: 'x' } }, { 'Retry-After': '5' })
  serve(() => reply)
  open()
  expect((await screen.findByRole('alert')).textContent).toContain('Billing is not available right now. Try again in a few minutes.')
  reply = json(200, none)
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('button', { name: 'Continue to payment' })).toBeTruthy()
})

test('with billing off the page is not found and makes no request', async () => {
  serve(none)
  open({ available: false })
  expect(screen.getByRole('heading', { level: 1, name: 'Page not found' })).toBeTruthy()
  expect(screen.queryByText(/Sync/)).toBeNull()
  await Promise.resolve()
  expect(requests).toHaveLength(0)
})

test('the page makes no request until the server says billing is on', async () => {
  serve(none)
  open({ available: null })
  expect(screen.getByText('Loading your plan')).toBeTruthy()
  expect(screen.queryByRole('heading', { level: 1 })).toBeNull()
  await Promise.resolve()
  expect(requests).toHaveLength(0)
})

test('a 404 from the billing state means billing is off and the page is not found', async () => {
  serve(() => json(404, { error: { code: 'not_found', message: 'x' } }))
  open()
  expect(await screen.findByRole('heading', { level: 1, name: 'Page not found' })).toBeTruthy()
})

test('an unfinished payment says what to do and does not offer a second checkout', async () => {
  serve({ state: 'incomplete', interval: 'monthly', cancelAtPeriodEnd: false }, {
    'POST /v1/account/billing/portal': () => json(200, { url: 'https://billing.stripe.com/p/session/test_fictional0011' }),
  })
  const openAddress = open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Payment not finished' })).toBeTruthy()
  expect(screen.getByText('Finish it on the Stripe page you opened. If you leave it, Stripe drops it after about a day and you can start again here.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Continue to payment' })).toBeNull()
  expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Manage plan and invoices'])
  await fireEvent.click(screen.getByRole('button', { name: 'Manage plan and invoices' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://billing.stripe.com/p/session/test_fictional0011'))
})

test('a paused plan says Sync is off and points to support instead of offering to resume it', async () => {
  serve({ state: 'paused', interval: 'yearly', currentPeriodEnd: '2026-12-01T00:00:00Z', cancelAtPeriodEnd: false }, {
    'POST /v1/account/billing/portal': () => json(200, { url: 'https://billing.stripe.com/p/session/test_fictional0012' }),
  })
  const openAddress = open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Your plan is paused' })).toBeTruthy()
  expect(screen.getByText('Sync does not upload changes while the plan is paused, and your devices can still download the synced vault. To resume, ask support, or cancel it in Stripe and start again here.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Resume plan' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Continue to payment' })).toBeNull()
  expect(screen.getByRole('link', { name: 'Ask support' }).getAttribute('href')).toBe('/support?category=billing#new-request')
  await fireEvent.click(screen.getByRole('button', { name: 'Manage plan and invoices' }))
  await waitFor(() => expect(openAddress).toHaveBeenCalledWith('https://billing.stripe.com/p/session/test_fictional0012'))
})

const withdrawable: BillingState = { ...active, withdrawUntil: '2026-12-15T22:00:00Z' }
const lastMinute = new Intl.DateTimeFormat(undefined, { dateStyle: 'long', timeStyle: 'short' }).format(new Date('2026-12-15T21:59:00Z'))

test('a purchase inside the 14 days offers a withdrawal under the one primary action and names the last minute', async () => {
  serve(withdrawable)
  open()
  expect(await screen.findByText('Withdraw within 14 days')).toBeTruthy()
  expect(screen.getByText(`You can withdraw from this purchase until ${lastMinute} and get back everything you paid.`)).toBeTruthy()
  const buttons = screen.getAllByRole('button')
  expect(buttons.map((button) => button.textContent)).toEqual(['Manage plan and invoices', 'Withdraw from this purchase'])
  expect(buttons.filter((button) => button.className === 'button')).toHaveLength(1)
})

test('withdrawing asks once, can be kept, and then shows the withdrawal and its refund', async () => {
  let state: BillingState = withdrawable
  serve(() => json(200, state), {
    'POST /v1/account/billing/withdraw': () => {
      state = { ...active, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: false }
      return json(202, state)
    },
  })
  open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Withdraw from this purchase' }))
  expect(screen.getByText('Withdraw and get everything you paid back?')).toBeTruthy()
  expect(screen.getByText('Your Sesame Sync plan ends now, and your synced vault stays available to download.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Keep the plan' }))
  expect(requests.some((request) => request.path === '/v1/account/billing/withdraw')).toBe(false)
  await fireEvent.click(screen.getByRole('button', { name: 'Withdraw from this purchase' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  expect(await screen.findByRole('heading', { level: 2, name: 'Withdrawal received' })).toBeTruthy()
  expect(screen.getByText(`You withdrew from this purchase on ${longDate('2026-12-03T10:00:00Z')}, and your Sesame Sync plan ends.`)).toBeTruthy()
  expect(screen.getByText('The refund was sent to the card you paid with. Your bank can take up to 10 days to show it.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Manage plan and invoices' })).toBeNull()
  expect(requests.filter((request) => request.method === 'POST' && request.path === '/v1/account/billing/withdraw')).toHaveLength(1)
})

test('a refund still waiting on Stripe says it is on its way', async () => {
  serve({ ...active, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: true })
  open()
  expect(await screen.findByText('The refund to the card you paid with is on its way. Sesame keeps sending it until Stripe confirms it, so you do not need to do anything.')).toBeTruthy()
})

test('a withdrawal refused because the 14 days ended explains it and shows the plan without the offer', async () => {
  let state: BillingState = withdrawable
  serve(() => json(200, state), {
    'POST /v1/account/billing/withdraw': () => {
      state = active
      return json(409, { error: { code: 'withdrawal_period_over', message: 'The 14 days to withdraw from this purchase are over.' } })
    },
  })
  open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Withdraw from this purchase' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => {
    expect(screen.queryByText('Withdraw within 14 days')).toBeNull()
    expect(screen.queryByText(/^Withdraw and get/)).toBeNull()
  })
  expect(screen.getByRole('alert').textContent).toContain('The 14 days to withdraw from this purchase are over, so nothing was changed.')
  expect(screen.getByRole('button', { name: 'Manage plan and invoices' })).toBeTruthy()
})

test('a withdrawal that fails for another reason keeps the question open and says why', async () => {
  serve(withdrawable, { 'POST /v1/account/billing/withdraw': () => json(503, { error: { code: 'billing_unavailable', message: 'x' } }) })
  open()
  await fireEvent.click(await screen.findByRole('button', { name: 'Withdraw from this purchase' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Billing is not available right now. Try again in a few minutes.')
  expect(screen.getByRole('button', { name: 'Withdraw' })).toBeTruthy()
})

test('no offer appears without a deadline from the server, and an unverified email can still withdraw', async () => {
  serve(active)
  open()
  expect(await screen.findByRole('button', { name: 'Manage plan and invoices' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Withdraw from this purchase' })).toBeNull()
  cleanup()
  serve(withdrawable)
  open({ account: unverified })
  expect(await screen.findByRole('button', { name: 'Withdraw from this purchase' })).toBeTruthy()
})

test('a purchase cancelled at once can still be withdrawn, and an ended withdrawal says so', async () => {
  serve({ state: 'ended', interval: 'yearly', cancelAtPeriodEnd: false, withdrawUntil: '2026-12-15T22:00:00Z' })
  open()
  expect(await screen.findByRole('button', { name: 'Withdraw from this purchase' })).toBeTruthy()
  cleanup()
  serve({ state: 'ended', interval: 'yearly', cancelAtPeriodEnd: false, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: false })
  open()
  expect(await screen.findByText(`You withdrew from this purchase on ${longDate('2026-12-03T10:00:00Z')}. The refund was sent to the card you paid with. Your bank can take up to 10 days to show it.`)).toBeTruthy()
})

test('a paused purchase inside the 14 days can be withdrawn, and a withdrawn paused plan says so', async () => {
  serve({ state: 'paused', interval: 'yearly', cancelAtPeriodEnd: false, withdrawUntil: '2026-12-15T22:00:00Z' })
  open()
  expect(await screen.findByRole('button', { name: 'Withdraw from this purchase' })).toBeTruthy()
  cleanup()
  serve({ state: 'paused', interval: 'yearly', cancelAtPeriodEnd: false, withdrawnAt: '2026-12-03T10:00:00Z', refundPending: true })
  open()
  expect(await screen.findByRole('heading', { level: 2, name: 'Withdrawal received' })).toBeTruthy()
})

test('a purchase refused for a billing address outside the EU says it was refunded and stops waiting for Stripe', async () => {
  serve({ state: 'none', cancelAtPeriodEnd: false, refusedAt: '2026-12-03T10:00:00Z' })
  open({ path: '/account/billing?checkout=complete' })
  expect(await screen.findByText('Your payment was refunded.')).toBeTruthy()
  expect(screen.getByText('Sesame Sync is sold only to people whose billing address is in an EU country, so your recent payment was refunded to your card. It can take up to 10 days to show.')).toBeTruthy()
  expect(screen.queryByText('We are confirming your payment with Stripe.')).toBeNull()
  expect(screen.queryByText('Your Sesame Sync plan is active.')).toBeNull()
})

test('a refused purchase whose refund still waits says it is being refunded', async () => {
  serve({ state: 'ended', interval: 'yearly', cancelAtPeriodEnd: false, refusedAt: '2026-12-03T10:00:00Z', refusalPending: true })
  open()
  expect(await screen.findByText('Your payment is being refunded.')).toBeTruthy()
  expect(screen.getByText('Sesame Sync is sold only to people whose billing address is in an EU country, so your recent payment is being refunded to your card. Sesame keeps sending the refund until Stripe confirms it.')).toBeTruthy()
})
