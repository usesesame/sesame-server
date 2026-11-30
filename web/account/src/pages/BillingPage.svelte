<script lang="ts">
  import { onDestroy } from 'svelte'
  import { ApiError } from '../lib/api'
  import type { Account, AuthState } from '../lib/auth'
  import {
    CONFIRM_DELAYS_MS,
    billingFailure,
    formatPrice,
    getBillingState,
    getSyncPrices,
    openBillingPortal,
    startCheckout,
    type BillingInterval,
    type BillingState,
    type SyncPrices,
  } from '../lib/billing'
  import PageHeader from '../lib/PageHeader.svelte'
  import Notice from '../lib/Notice.svelte'
  import Icon from '../lib/Icon.svelte'
  import WithdrawPurchase from '../lib/WithdrawPurchase.svelte'

  export let account: Account | null
  export let authState: AuthState = { state: 'loading' }
  export let available: boolean | null = null
  export let checkFailed = false
  export let openAddress: (address: string) => void = (address) => window.location.assign(address)

  const returning = typeof window !== 'undefined' && new URLSearchParams(window.location.search).get('checkout') === 'complete'

  let started = false
  let missing = false
  let plan: BillingState | null = null
  let prices: SyncPrices | null = null
  let loadError = ''
  let actionError = ''
  let busy = false
  let verifyRequired = false
  let interval: BillingInterval = 'monthly'
  let confirming = returning
  let slow = false
  let confirmed = false
  let attempt = 0
  let timer: number | undefined

  $: notFound = available === false || missing
  $: mustVerify = Boolean(account && (!account.emailVerified || verifyRequired))
  $: intervals = prices ? (['monthly', 'yearly'] as const).filter((value) => Boolean(value === 'monthly' ? prices?.monthly : prices?.yearly)) : []
  $: if (intervals.length > 0 && !intervals.includes(interval)) interval = intervals[0]
  $: if (available === true && account && !started) { started = true; void load() }

  onDestroy(() => { if (timer) window.clearTimeout(timer) })

  async function load() {
    loadError = ''
    try {
      const [state, syncPrices] = await Promise.all([getBillingState(), getSyncPrices().catch(() => null)])
      prices = syncPrices
      applyState(state)
    } catch (reason) {
      if (reason instanceof ApiError && reason.status === 404) { missing = true; return }
      loadError = billingFailure(reason)
      if (confirming) scheduleCheck()
    }
  }

  function applyState(state: BillingState) {
    plan = state
    if (!confirming) return
    if (state.state === 'active' || state.state === 'payment_due') {
      confirming = false
      slow = false
      confirmed = state.state === 'active'
      loadError = ''
      window.history.replaceState(window.history.state, '', '/account/billing')
      return
    }
    scheduleCheck()
  }

  function scheduleCheck() {
    if (attempt >= CONFIRM_DELAYS_MS.length) {
      confirming = false
      slow = true
      return
    }
    const delay = CONFIRM_DELAYS_MS[attempt]
    attempt += 1
    timer = window.setTimeout(() => { void check() }, delay)
  }

  async function check() {
    try {
      loadError = ''
      applyState(await getBillingState())
    } catch {
      scheduleCheck()
    }
  }

  function refuse(reason: unknown) {
    if (reason instanceof ApiError && reason.code === 'email_verification_required') { verifyRequired = true; return }
    actionError = billingFailure(reason)
  }

  async function checkout() {
    if (busy) return
    busy = true; actionError = ''
    try {
      const address = await startCheckout(interval)
      openAddress(address)
    } catch (reason) {
      refuse(reason)
      busy = false
    }
  }

  async function manage() {
    if (busy) return
    busy = true; actionError = ''
    try {
      const address = await openBillingPortal()
      openAddress(address)
    } catch (reason) {
      refuse(reason)
      busy = false
    }
  }

  function retry() {
    missing = false
    void load()
  }

  function formatDate(value?: string) {
    if (!value) return ''
    const date = new Date(value)
    if (Number.isNaN(date.getTime())) return ''
    return new Intl.DateTimeFormat(undefined, { dateStyle: 'long' }).format(date)
  }

  function formatDateTime(value?: string) {
    if (!value) return ''
    const date = new Date(value)
    if (Number.isNaN(date.getTime())) return ''
    return new Intl.DateTimeFormat(undefined, { dateStyle: 'long', timeStyle: 'short' }).format(date)
  }

  function intervalName(value?: BillingInterval) {
    return value === 'yearly' ? 'Paid yearly' : value === 'monthly' ? 'Paid monthly' : 'Sesame Sync'
  }

  function paidAmount(value?: BillingInterval) {
    const amount = value === 'monthly' ? prices?.monthly : value === 'yearly' ? prices?.yearly : undefined
    return amount && prices ? formatPrice(amount, prices.currency) : ''
  }

  function changed(state: BillingState, message = '') {
    plan = state
    actionError = message
  }

  function priceFor(value: BillingInterval) {
    const amount = value === 'monthly' ? prices?.monthly : prices?.yearly
    if (!amount || !prices) return ''
    return `${formatPrice(amount, prices.currency)} ${value === 'monthly' ? 'a month' : 'a year'}`
  }
</script>

<div class="page">
  {#if authState.state === 'offline' || authState.state === 'error'}
    <Notice kind="danger" title="Account service unavailable" body={authState.state === 'offline' ? 'Reconnect and try again. Your session has not been signed out.' : authState.error.message} role="status">
      <button slot="action" class="button button-secondary button-sm" type="button" on:click={() => window.location.reload()}>Try again</button>
    </Notice>
  {:else if checkFailed && available === null}
    <Notice kind="danger" title="Your account details could not be loaded." body="Reload the page to try again." role="alert">
      <button slot="action" class="button button-secondary button-sm" type="button" on:click={() => window.location.reload()}>Reload page</button>
    </Notice>
  {:else if notFound}
    <PageHeader title="Page not found" />
    <p class="page-lede">That address is not part of the account portal. <a href="/account">Go to your account</a>.</p>
  {:else if account && available === true}
    <PageHeader title="Sync plan" />

    {#if confirmed}<Notice kind="ok" title="Your Sesame Sync plan is active." role="status" />{/if}

    {#if confirming}
      <section class="group" aria-labelledby="billing-confirming-title">
        <h2 class="section-title" id="billing-confirming-title">Your payment</h2>
        <div class="page-loading" role="status"><span class="session-spinner" aria-hidden="true"></span><p>We are confirming your payment with Stripe.</p></div>
      </section>
    {:else if slow}
      <section class="group" aria-labelledby="billing-slow-title">
        <h2 class="section-title" id="billing-slow-title">Your payment</h2>
        <p class="group-note" role="status">Stripe has not confirmed a payment yet. If you paid, you do not need to pay again, and your plan will show here once Stripe confirms it. Reload this page in a minute to check.</p>
        <div class="button-row"><button class="button button-secondary" type="button" on:click={() => window.location.reload()}>Reload page</button></div>
      </section>
    {:else if loadError && !plan}
      <Notice kind="danger" title={loadError} role="alert">
        <button slot="action" class="button button-secondary button-sm" type="button" on:click={retry}>Try again</button>
      </Notice>
    {:else if !plan}
      <div class="page-loading" role="status"><span class="session-spinner" aria-hidden="true"></span><p>Loading your plan</p></div>
    {:else if plan.withdrawnAt && (plan.state === 'active' || plan.state === 'payment_due')}
      <section class="group" aria-labelledby="billing-withdrawn-title">
        <h2 class="section-title" id="billing-withdrawn-title">Withdrawal received</h2>
        <p class="group-note">You withdrew from this purchase on {formatDate(plan.withdrawnAt)}. Sesame Sync stops for this account, and a confirmation was sent to {account.email}.</p>
        <p class="group-note">{plan.refundPending ? 'The refund to the card you paid with is on its way. Sesame keeps sending it until Stripe confirms it, so you do not need to do anything.' : 'The refund was sent to the card you paid with. Your bank can take up to 10 days to show it.'}</p>
      </section>
    {:else if plan.state === 'active'}
      <section class="group" aria-labelledby="billing-plan-title">
        <h2 class="section-title" id="billing-plan-title">Your plan</h2>
        <dl class="spec-rows">
          <div><dt>Plan</dt><dd><span class="spec-value">Sesame Sync</span><span class="spec-note">{intervalName(plan.interval)}</span></dd></div>
          {#if plan.currentPeriodEnd}
            <div><dt>{plan.cancelAtPeriodEnd ? 'Ends on' : 'Next payment'}</dt><dd>{formatDate(plan.currentPeriodEnd)}</dd></div>
          {/if}
        </dl>
        {#if plan.cancelAtPeriodEnd}<p class="group-note">This plan does not renew. The vault on your devices is not affected when it ends.</p>{/if}
        {#if mustVerify}
          <p class="group-note">Verify your email address before you manage this plan. <a href="/account">Send the verification email from Overview</a>.</p>
        {:else}
          <div class="button-row"><button class="button" type="button" on:click={manage} disabled={busy}>{busy ? 'Opening Stripe…' : 'Manage plan and invoices'}</button></div>
          <p class="field-hint">This opens Stripe, where you can change the plan or the card, cancel, and read invoices.</p>
        {/if}
        {#if actionError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{actionError}</p>{/if}
        {#if plan.withdrawUntil}<WithdrawPurchase withdrawUntil={plan.withdrawUntil} amount={paidAmount(plan.interval)} onChange={changed} />{/if}
      </section>
    {:else if plan.state === 'payment_due'}
      <section class="group" aria-labelledby="billing-due-title">
        <h2 class="section-title" id="billing-due-title">Payment due</h2>
        <Notice kind="warn" title="Your last payment did not go through." body={plan.graceEndsAt ? `Sync keeps working until ${formatDateTime(plan.graceEndsAt)}. After that, your devices can still download the synced vault, but new changes are not uploaded.` : 'Your devices can still download the synced vault, but new changes are not uploaded until the payment goes through.'} />
        {#if mustVerify}
          <p class="group-note">Verify your email address before you update the payment method. <a href="/account">Send the verification email from Overview</a>.</p>
        {:else}
          <div class="button-row"><button class="button" type="button" on:click={manage} disabled={busy}>{busy ? 'Opening Stripe…' : 'Update payment method'}</button></div>
        {/if}
        {#if actionError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{actionError}</p>{/if}
        {#if plan.withdrawUntil}<WithdrawPurchase withdrawUntil={plan.withdrawUntil} amount={paidAmount(plan.interval)} onChange={changed} />{/if}
      </section>
    {:else if plan.state === 'incomplete'}
      <section class="group" aria-labelledby="billing-incomplete-title">
        <h2 class="section-title" id="billing-incomplete-title">Payment not finished</h2>
        <p class="group-note">Stripe has a payment for this plan that is not finished. Finish it on the Stripe page you opened. If you leave it, Stripe drops the unfinished payment after about a day, and you can then start again here.</p>
        {#if mustVerify}
          <p class="group-note">Verify your email address before you manage this plan. <a href="/account">Send the verification email from Overview</a>.</p>
        {:else}
          <div class="button-row"><button class="button button-secondary" type="button" on:click={manage} disabled={busy}>{busy ? 'Opening Stripe…' : 'Manage plan and invoices'}</button></div>
        {/if}
        {#if actionError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{actionError}</p>{/if}
      </section>
    {:else if plan.state === 'paused'}
      <section class="group" aria-labelledby="billing-paused-title">
        <h2 class="section-title" id="billing-paused-title">Your plan is paused</h2>
        <p class="group-note">Sync does not upload changes while the plan is paused, and your devices can still download the synced vault. To resume the plan, ask support. You can also cancel it in Stripe and then start Sync again here.</p>
        {#if mustVerify}
          <p class="group-note">Verify your email address before you manage this plan. <a href="/account">Send the verification email from Overview</a>.</p>
        {:else}
          <div class="button-row"><a class="button" href="/support/request">Ask support</a><button class="button button-secondary" type="button" on:click={manage} disabled={busy}>{busy ? 'Opening Stripe…' : 'Manage plan and invoices'}</button></div>
        {/if}
        {#if actionError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{actionError}</p>{/if}
      </section>
    {:else}
      <section class="group" aria-labelledby="billing-start-title">
        <h2 class="section-title" id="billing-start-title">{plan.state === 'ended' ? 'Your plan has ended' : 'Sesame Sync'}</h2>
        {#if plan.state === 'ended' && plan.withdrawnAt}
          <p class="group-note">You withdrew from this purchase on {formatDate(plan.withdrawnAt)}. {plan.refundPending ? 'The refund to the card you paid with is on its way, and Sesame keeps sending it until Stripe confirms it.' : 'The refund was sent to the card you paid with. Your bank can take up to 10 days to show it.'}</p>
          <p class="group-note">The vault on your devices is not affected, and you can start Sync again below.</p>
        {:else if plan.state === 'ended'}
          <p class="group-note">The vault on your devices is not affected, and you can start Sync again below.</p>
        {:else}
          <p class="group-note">Sesame Sync keeps your encrypted vault the same on every device you approve.</p>
        {/if}
        {#if mustVerify}
          <p class="group-note">Verify your email address before you start a plan. <a href="/account">Send the verification email from Overview</a>.</p>
        {:else if intervals.length === 0}
          <p class="group-note">The prices could not be loaded, so a plan cannot be started right now. Reload the page to try again.</p>
        {:else}
          <fieldset class="choice-rows">
            <legend class="choice-legend">How often to pay</legend>
            {#each intervals as option (option)}
              <label class="check-row choice-row">
                <input class="check-input" type="radio" name="billing-interval" value={option} bind:group={interval} disabled={busy} />
                <span class="check-box check-round" aria-hidden="true"></span>
                <span class="choice-name">{option === 'monthly' ? 'Monthly' : 'Yearly'}</span>
                <span class="choice-price">{priceFor(option)}</span>
              </label>
            {/each}
          </fieldset>
          <p class="group-note">Stripe takes the payment and is the seller. Sesame never sees your card details.</p>
          <div class="button-row"><button class="button" type="button" on:click={checkout} disabled={busy}>{busy ? 'Opening Stripe…' : plan.state === 'ended' ? 'Start Sync again' : 'Continue to payment'}</button></div>
        {/if}
        {#if actionError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{actionError}</p>{/if}
        {#if plan.withdrawUntil}<WithdrawPurchase withdrawUntil={plan.withdrawUntil} amount={paidAmount(plan.interval)} onChange={changed} />{/if}
      </section>
    {/if}
  {:else}
    <div class="page-loading" role="status"><span class="session-spinner" aria-hidden="true"></span><p>Loading your plan</p></div>
  {/if}
</div>
