<script lang="ts">
  import { tick } from 'svelte'
  import BillingFacts from '../../lib/BillingFacts.svelte'
  import { focusField } from '../../lib/dom'
  import { requesterName, sentenceCase } from '../../lib/labels'
  import type { TicketDetail } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import AbuseDecision from './AbuseDecision.svelte'
  import StaffNotes from './StaffNotes.svelte'
  import type { SupportState } from './supportState.svelte'
  import TicketControls from './TicketControls.svelte'
  import TicketConversation from './TicketConversation.svelte'
  import TicketFacts from './TicketFacts.svelte'
  import TicketReply from './TicketReply.svelte'
  import TicketReport from './TicketReport.svelte'

  const { session, page, ticket }: { session: SessionState; page: SupportState; ticket: TicketDetail } = $props()

  async function returnToQueue() {
    const row = 'ticket-' + ticket.id
    page.closeTicket()
    await tick()
    const target = document.getElementById(row) ?? document.getElementById('ticket-search')
    target?.focus()
  }
</script>

<aside class="detail support-detail" aria-labelledby="ticket-subject">
  <div class="detail-head">
    <button aria-label="Back to queue" onclick={returnToQueue}>Back to queue</button>
    <h2 tabindex="-1" use:focusField id="ticket-subject">{ticket.subject}</h2>
  </div>
  <dl class="ticket-byline">
    <div><dt class="sr-only">Requester</dt><dd><bdi>{requesterName(ticket)}</bdi>{#if !ticket.accountId && !ticket.email}<small class="unverified">anonymous</small>{:else if !ticket.accountId}<small class="unverified">not verified</small>{:else if !ticket.email}<small class="unverified">no email</small>{/if}</dd></div>
    {#if !session.canSupport}
      <div><dt>Assigned to</dt><dd>{page.assigneeEmail(ticket.assignedAdminId) || 'Unassigned'}</dd></div>
      <div><dt>Status</dt><dd>{sentenceCase(ticket.status)}</dd></div>
      <div><dt>Priority</dt><dd>{sentenceCase(ticket.priority)}</dd></div>
    {/if}
    {#if ticket.category === 'abuse' && !ticket.abuseDecisionOutcome}
      <div><dt class="sr-only">Review</dt><dd>{ticket.status === 'closed' ? 'Closed without a decision' : 'Awaiting decision'}</dd></div>
    {/if}
  </dl>
  {#if session.canSupport}
    <TicketControls {page} {ticket} />
  {/if}
  <TicketFacts {ticket} mail={page.mail} />
  {#if session.showsBilling && session.canUsers && ticket.category === 'billing' && ticket.accountId}
    <BillingFacts accountId={ticket.accountId} heading="Billing for this account" />
  {/if}
  {#if ticket.diagnosticReportCode}
    <TicketReport {ticket} report={page.report} failed={page.reportFailed} readable={session.canReadDiagnostics} />
  {/if}
  <TicketConversation {ticket} />
  {#if session.canSupport && ticket.status !== 'closed'}
    {#if !ticket.email && !ticket.accountId}
      <p class="empty">No contact address. Use internal notes.</p>
    {:else}
      <TicketReply {page} {ticket} />
    {/if}
  {/if}
  {#if ticket.category === 'abuse' && (ticket.abuseDecisionOutcome || (session.canSupport && ticket.status !== 'closed'))}
    <AbuseDecision {session} {page} {ticket} />
  {/if}
  <StaffNotes {session} {page} {ticket} />
</aside>
