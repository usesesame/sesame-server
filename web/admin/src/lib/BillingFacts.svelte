<script lang="ts">
  import { APIError, request } from './api'
  import { formatMinorAmount } from './labels'

  type Plan = {
    state: 'none' | 'active' | 'payment_due' | 'ended' | 'incomplete' | 'paused'
    status?: string
    interval?: 'monthly' | 'yearly'
    currentPeriodEnd?: string
    cancelAtPeriodEnd: boolean
    startedAt?: string
    firstFailureAt?: string
    graceEndsAt?: string
    withdrawUntil?: string
    withdrawnAt?: string
    refundPending?: boolean
  }
  type Facts = {
    plan: Plan
    subscriptions: { status: string; interval?: string; currentPeriodEnd?: string; startedAt?: string; withdrawnAt?: string; refundPending: boolean }[]
    refusals: { refusedAt: string; refundPending: boolean }[]
    refunds: { action: 'refund_keep' | 'refund_end'; amountMinor: number; currency: string; createdAt: string; refundPending: boolean }[]
    invoices: { id: string; number: string; status: string; amountDueMinor: number; amountPaidMinor: number; currency: string; createdAt: string; paidAt?: string }[]
    invoicesUnavailable: boolean
    invoicesProblem?: 'unreachable' | 'key_refused' | 'refused' | 'other_mode' | 'invalid'
  }

  const props: { accountId: string; heading?: string; refresh?: number } = $props()
  const accountId = $derived(props.accountId)
  const refresh = $derived(props.refresh ?? 0)
  let facts: Facts | null = $state(null)
  let failure = $state('')
  let retries = $state(0)

  $effect(() => {
    const id = accountId
    void refresh
    void retries
    let current = true
    facts = null
    failure = ''
    request<{ billing: Facts }>(`/v1/admin/users/${id}/billing`)
      .then((answer) => { if (current) facts = answer.billing })
      .catch((reason) => {
        if (!current) return
        failure = reason instanceof APIError && reason.status === 429 ? 'Billing facts were opened too often. Try again in a minute.' : reason instanceof Error ? reason.message : 'The billing facts could not be loaded.'
      })
    return () => { current = false }
  })

  const stateNames: Record<Plan['state'], string> = { none: 'No plan', active: 'Active', payment_due: 'Payment due', ended: 'Ended', incomplete: 'Payment not finished', paused: 'Paused' }
  const invoiceStates: Record<string, string> = { draft: 'Draft', open: 'Open', paid: 'Paid', uncollectible: 'Uncollectible', void: 'Void' }
  const problems: Record<NonNullable<Facts['invoicesProblem']>, string> = {
    unreachable: 'Stripe could not be reached, so the invoices are not shown.',
    key_refused: 'Stripe did not accept the key or its permission to read invoices, so the invoices are not shown.',
    refused: 'Stripe refused to list the invoices, for example because it does not know one of the subscriptions, so the invoices are not shown.',
    other_mode: 'Stripe returned an invoice of the other mode, so the invoices are not shown. Check that the server uses the right Stripe key.',
    invalid: 'Stripe returned an invoice Sesame could not read, so the invoices are not shown.',
  }

  function day(value?: string) {
    return value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(new Date(value)) : ''
  }

  function moment(value?: string) {
    return value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value)) : ''
  }

  function past(value?: string) {
    return Boolean(value) && new Date(value as string).getTime() <= Date.now()
  }

  function planLine(plan: Plan) {
    const interval = plan.interval === 'yearly' ? ', paid yearly' : plan.interval === 'monthly' ? ', paid monthly' : ''
    return `${stateNames[plan.state]}${interval}`
  }

  const subscriptionStates: Record<string, string> = { active: 'Active', trialing: 'Trial', past_due: 'Payment due', unpaid: 'Unpaid', canceled: 'Cancelled', incomplete: 'Payment not finished', incomplete_expired: 'Expired before payment', paused: 'Paused' }

  function periodLabel(plan: Plan) {
    if (plan.state === 'active' && !plan.cancelAtPeriodEnd && !plan.withdrawnAt) return 'Renews'
    if (plan.state === 'ended') return past(plan.currentPeriodEnd) ? 'Paid period ended' : 'Paid period ends'
    return past(plan.currentPeriodEnd) ? 'Period ended' : 'Period ends'
  }

  function subscriptionLine(item: Facts['subscriptions'][number]) {
    const interval = item.interval === 'yearly' ? ', paid yearly' : item.interval === 'monthly' ? ', paid monthly' : ''
    return `${subscriptionStates[item.status] ?? item.status}${interval}`
  }

  function refundLine(refund: Facts['refunds'][number]) {
    const sync = refund.action === 'refund_keep' ? 'Sync kept until the end of the paid period' : 'Sync ended'
    return `${formatMinorAmount(refund.amountMinor, refund.currency)} ${refund.refundPending ? 'refund still queued' : 'refunded'}, ${sync}`
  }

  function invoiceLine(invoice: Facts['invoices'][number]) {
    const amount = formatMinorAmount(invoice.status === 'paid' ? invoice.amountPaidMinor : invoice.amountDueMinor, invoice.currency)
    return invoice.paidAt ? `${amount}, paid ${moment(invoice.paidAt)}` : `${amount}, issued ${day(invoice.createdAt)}`
  }
</script>

<h3>{props.heading ?? 'Billing'}</h3>
{#if failure}
  <p class="message error">{failure}</p>
  <div class="action-grid"><button onclick={() => { retries += 1 }}>Try again</button></div>
{:else if !facts}
  <p class="empty">Loading billing…</p>
{:else}
  <dl>
    <div><dt>Plan</dt><dd>{planLine(facts.plan)}</dd></div>
    {#if facts.plan.currentPeriodEnd && facts.plan.state !== 'none'}
      <div><dt>{periodLabel(facts.plan)}</dt><dd>{day(facts.plan.currentPeriodEnd)}</dd></div>
    {/if}
    {#if facts.plan.startedAt}<div><dt>{facts.plan.state === 'incomplete' ? 'Started' : 'Bought'}</dt><dd>{moment(facts.plan.startedAt)}</dd></div>{/if}
    {#if facts.plan.firstFailureAt}<div><dt>Payment failed</dt><dd>{moment(facts.plan.firstFailureAt)}</dd></div>{/if}
    {#if facts.plan.graceEndsAt}<div><dt>{past(facts.plan.graceEndsAt) ? 'Grace ended' : 'Sync works until'}</dt><dd>{moment(facts.plan.graceEndsAt)}</dd></div>{/if}
    {#if facts.plan.withdrawUntil && !facts.plan.withdrawnAt}<div><dt>Can withdraw until</dt><dd>{moment(facts.plan.withdrawUntil)}</dd></div>{/if}
  </dl>
  {#if facts.subscriptions.some((item) => item.withdrawnAt) || facts.refusals.length || facts.refunds.length}
    <h4>Refunds</h4>
    {#each facts.subscriptions.filter((item) => item.withdrawnAt) as item, index (index)}
      <div class="compact-row"><div><strong>Withdrawn, {item.refundPending ? 'refund still queued' : 'refund sent'}</strong><small>{moment(item.withdrawnAt)}</small></div></div>
    {/each}
    {#each facts.refusals as refusal, index (index)}
      <div class="compact-row"><div><strong>Refused outside the EU, {refusal.refundPending ? 'refund still queued' : 'refund sent'}</strong><small>{moment(refusal.refusedAt)}</small></div></div>
    {/each}
    {#each facts.refunds as refund, index (index)}
      <div class="compact-row"><div><strong>{refundLine(refund)}</strong><small>{moment(refund.createdAt)}</small></div></div>
    {/each}
  {/if}
  {#if facts.subscriptions.length > 1}
    <h4>Subscriptions</h4>
    {#each facts.subscriptions as item, index (index)}
      <div class="compact-row"><div><strong>{subscriptionLine(item)}</strong><small>{item.startedAt ? `Bought ${moment(item.startedAt)}` : 'Purchase time not known'}</small></div></div>
    {/each}
  {/if}
  <h4>Invoices</h4>
  {#if facts.invoicesUnavailable}
    <p class="empty">{problems[facts.invoicesProblem ?? 'unreachable']}</p>
  {:else if facts.invoices.length === 0}
    <p class="empty">No invoices.</p>
  {:else}
    {#each facts.invoices as invoice (invoice.id)}
      <div class="compact-row"><div><strong>{invoice.number || invoice.id}</strong><small>{invoiceLine(invoice)}</small></div><span>{invoiceStates[invoice.status] ?? invoice.status}</span></div>
    {/each}
  {/if}
{/if}
