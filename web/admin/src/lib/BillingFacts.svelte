<script lang="ts">
  import { request } from './api'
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
    refusedAt?: string
    refusalPending?: boolean
  }
  type Facts = {
    plan: Plan
    refunds: { action: 'refund_keep' | 'refund_end'; amountMinor: number; currency: string; createdAt: string }[]
    invoices: { id: string; number: string; status: string; amountDueMinor: number; amountPaidMinor: number; currency: string; createdAt: string; paidAt?: string }[]
    invoicesUnavailable: boolean
  }

  const props: { accountId: string; heading?: string } = $props()
  let facts: Facts | null = $state(null)
  let failure = $state('')

  $effect(() => {
    const id = props.accountId
    facts = null
    failure = ''
    request<{ billing: Facts }>(`/v1/admin/users/${id}/billing`)
      .then((answer) => { if (props.accountId === id) facts = answer.billing })
      .catch((reason) => { if (props.accountId === id) failure = reason instanceof Error ? reason.message : 'The billing facts could not be loaded.' })
  })

  const stateNames: Record<Plan['state'], string> = { none: 'No plan', active: 'Active', payment_due: 'Payment due', ended: 'Ended', incomplete: 'Payment not finished', paused: 'Paused' }
  const invoiceStates: Record<string, string> = { draft: 'Draft', open: 'Open', paid: 'Paid', uncollectible: 'Uncollectible', void: 'Void' }

  function day(value?: string) {
    return value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(new Date(value)) : ''
  }

  function moment(value?: string) {
    return value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value)) : ''
  }

  function planLine(plan: Plan) {
    const interval = plan.interval === 'yearly' ? ', paid yearly' : plan.interval === 'monthly' ? ', paid monthly' : ''
    return `${stateNames[plan.state]}${interval}`
  }

  function refundLine(refund: Facts['refunds'][number]) {
    const sync = refund.action === 'refund_keep' ? 'Sync kept until the paid period ended' : 'Sync ended'
    return `${formatMinorAmount(refund.amountMinor, refund.currency)} refunded, ${sync}`
  }
</script>

<h3>{props.heading ?? 'Billing'}</h3>
{#if failure}
  <p class="message error">{failure}</p>
{:else if !facts}
  <p class="empty">Loading billing…</p>
{:else}
  <dl>
    <div><dt>Plan</dt><dd>{planLine(facts.plan)}</dd></div>
    {#if facts.plan.currentPeriodEnd && facts.plan.state !== 'none'}
      <div><dt>{facts.plan.cancelAtPeriodEnd || facts.plan.state === 'ended' ? 'Ends' : 'Renews'}</dt><dd>{day(facts.plan.currentPeriodEnd)}</dd></div>
    {/if}
    {#if facts.plan.startedAt}<div><dt>Bought</dt><dd>{moment(facts.plan.startedAt)}</dd></div>{/if}
    {#if facts.plan.firstFailureAt}<div><dt>Payment failed</dt><dd>{moment(facts.plan.firstFailureAt)}</dd></div>{/if}
    {#if facts.plan.graceEndsAt}<div><dt>Sync works until</dt><dd>{moment(facts.plan.graceEndsAt)}</dd></div>{/if}
    {#if facts.plan.withdrawnAt}
      <div><dt>Withdrawn</dt><dd>{moment(facts.plan.withdrawnAt)}, {facts.plan.refundPending ? 'refund still queued' : 'refund sent'}</dd></div>
    {:else if facts.plan.withdrawUntil}
      <div><dt>Can withdraw until</dt><dd>{moment(facts.plan.withdrawUntil)}</dd></div>
    {/if}
    {#if facts.plan.refusedAt}
      <div><dt>Refused outside the EU</dt><dd>{moment(facts.plan.refusedAt)}, {facts.plan.refusalPending ? 'refund still queued' : 'refund sent'}</dd></div>
    {/if}
  </dl>
  {#if facts.refunds.length}
    <h4>Refunds from the console</h4>
    {#each facts.refunds as refund (refund.createdAt)}
      <div class="compact-row"><div><strong>{refundLine(refund)}</strong><small>{moment(refund.createdAt)}</small></div></div>
    {/each}
  {/if}
  <h4>Invoices</h4>
  {#if facts.invoicesUnavailable}
    <p class="empty">Stripe could not be reached, so the invoices are not shown.</p>
  {:else if facts.invoices.length === 0}
    <p class="empty">No invoices.</p>
  {:else}
    {#each facts.invoices as invoice (invoice.id)}
      <div class="compact-row"><div><strong>{invoice.number || invoice.id}</strong><small>{day(invoice.createdAt)}, {formatMinorAmount(invoice.status === 'paid' ? invoice.amountPaidMinor : invoice.amountDueMinor, invoice.currency)}</small></div><span>{invoiceStates[invoice.status] ?? invoice.status}</span></div>
    {/each}
  {/if}
{/if}
