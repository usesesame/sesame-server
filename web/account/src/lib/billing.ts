import { ApiError, apiRequest, responseError } from './api'

export type BillingInterval = 'monthly' | 'yearly'

export type BillingState = {
  state: 'none' | 'active' | 'payment_due' | 'ended' | 'incomplete' | 'paused'
  interval?: BillingInterval
  currentPeriodEnd?: string
  cancelAtPeriodEnd: boolean
  graceEndsAt?: string
  withdrawUntil?: string
  withdrawnAt?: string
  refundPending?: boolean
  refusedAt?: string
  refusalPending?: boolean
}

export type PublicPlan = {
  id: string
  name: string
  price: string
  annualPrice?: string
  currency: string
  billing: string
  available: boolean
}

export type SyncPrices = { currency: string; monthly?: string; yearly?: string }

export const BILLING_ROUTES = {
  state: '/v1/account/billing',
  checkout: '/v1/account/billing/checkout',
  portal: '/v1/account/billing/portal',
  withdraw: '/v1/account/billing/withdraw',
  plans: '/v1/plans',
} as const

const BILLING_STATES = new Set<BillingState['state']>(['none', 'active', 'payment_due', 'ended', 'incomplete', 'paused'])

export class StripeAddressError extends Error {
  constructor() {
    super('The payment page address was not on stripe.com, so Sesame did not open it. Try again, or ask support if it keeps happening.')
    this.name = 'StripeAddressError'
  }
}

export function isStripeAddress(value: unknown): value is string {
  if (typeof value !== 'string') return false
  let parsed: URL
  try {
    parsed = new URL(value)
  } catch {
    return false
  }
  if (parsed.protocol !== 'https:' || parsed.username || parsed.password || parsed.port) return false
  const host = parsed.hostname.toLowerCase()
  return host === 'stripe.com' || (host.endsWith('.stripe.com') && !host.slice(0, -'.stripe.com'.length).split('.').includes(''))
}

async function readBillingState(response: Response): Promise<BillingState> {
  if (!response.ok) throw await responseError(response)
  const body = await response.json() as Partial<BillingState>
  if (!body.state || !BILLING_STATES.has(body.state)) {
    throw new ApiError('The billing service returned a plan state Sesame does not know.', { code: 'invalid_billing_state', status: response.status })
  }
  const state: BillingState = { ...body, state: body.state, cancelAtPeriodEnd: body.cancelAtPeriodEnd === true }
  if (body.withdrawnAt !== undefined) state.refundPending = body.refundPending === true
  return state
}

export async function getBillingState(): Promise<BillingState> {
  return readBillingState(await apiRequest(BILLING_ROUTES.state))
}

export async function withdrawPurchase(): Promise<BillingState> {
  return readBillingState(await apiRequest(BILLING_ROUTES.withdraw, { method: 'POST' }))
}

export function lastWithdrawalMinute(withdrawUntil: string): Date | null {
  const deadline = new Date(withdrawUntil).getTime()
  if (!Number.isFinite(deadline)) return null
  return new Date(deadline - 60_000)
}

export async function getSyncPrices(): Promise<SyncPrices | null> {
  const response = await apiRequest(BILLING_ROUTES.plans)
  if (!response.ok) throw await responseError(response)
  const body = await response.json() as { plans?: PublicPlan[] }
  const plan = body.plans?.find((item) => item.id === 'sync')
  if (!plan || !/^[A-Z]{3}$/.test(plan.currency ?? '')) return null
  return { currency: plan.currency, monthly: plan.price || undefined, yearly: plan.annualPrice || undefined }
}

async function stripeAddress(path: string, body?: unknown): Promise<string> {
  const response = await apiRequest(path, {
    method: 'POST',
    ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
  })
  if (!response.ok) throw await responseError(response)
  const payload = await response.json().catch(() => null) as { url?: unknown } | null
  if (!isStripeAddress(payload?.url)) throw new StripeAddressError()
  return payload.url
}

export function startCheckout(interval: BillingInterval): Promise<string> {
  return stripeAddress(BILLING_ROUTES.checkout, { interval })
}

export function openBillingPortal(): Promise<string> {
  return stripeAddress(BILLING_ROUTES.portal)
}

export function formatPrice(amount: string, currency: string): string {
  const value = Number(amount)
  if (!Number.isFinite(value)) return `${amount} ${currency}`
  return new Intl.NumberFormat(undefined, { style: 'currency', currency }).format(value)
}

export function formatWait(seconds: number): string {
  const whole = Math.max(1, Math.ceil(seconds))
  if (whole < 60) return `${whole} ${whole === 1 ? 'second' : 'seconds'}`
  const minutes = Math.ceil(whole / 60)
  if (minutes < 60) return `${minutes} ${minutes === 1 ? 'minute' : 'minutes'}`
  const hours = Math.ceil(minutes / 60)
  return `${hours} ${hours === 1 ? 'hour' : 'hours'}`
}

export function billingFailure(reason: unknown): string {
  if (reason instanceof StripeAddressError) return reason.message
  if (!(reason instanceof ApiError)) return 'Something went wrong. Reload the page and try again.'
  if (['offline', 'network_error', 'timeout'].includes(reason.code)) return 'Sesame could not reach the account service. Check your connection and try again.'
  if (reason.code === 'billing_subscription_exists') return 'This account already has a Sesame Sync plan, so a new one was not started. Reload the page to see it.'
  if (reason.code === 'billing_account_busy') return 'This account is being updated, so nothing was started. Wait a moment, then try again.'
  if (reason.status === 429) {
    return reason.retryAfter === undefined
      ? 'Too many attempts in a short time. Wait a little, then try again.'
      : `Too many attempts in a short time. Try again in ${formatWait(reason.retryAfter)}.`
  }
  if (reason.code === 'withdrawal_period_over') return 'The 14 days to withdraw from this purchase are over, so nothing was changed. You can still cancel the plan so it does not renew.'
  if (reason.code === 'withdrawal_not_available') return 'This account has no purchase that can be withdrawn, so nothing was changed. Reload the page to see your plan.'
  if (reason.code === 'billing_interval_not_offered') return 'Sesame Sync is now sold yearly only, so nothing was started. Reload the page to start a yearly plan.'
  if (reason.code === 'billing_customer_not_found') return 'There is no billing record for this account yet, so there is nothing to manage on Stripe.'
  if (reason.status >= 500 || reason.code === 'billing_unavailable') return 'Billing is not available right now. Try again in a few minutes.'
  return 'Something went wrong. Reload the page and try again.'
}

export const CONFIRM_DELAYS_MS = [2_000, 4_000, 6_000, 10_000, 15_000, 23_000] as const
