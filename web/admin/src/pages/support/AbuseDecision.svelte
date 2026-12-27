<script lang="ts">
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { date } from '../../lib/format'
  import { ABUSE_DECISION_OUTCOME_LABELS } from '../../lib/labels'
  import type { TicketDetail } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { SupportState } from './supportState.svelte'

  const { session, page, ticket }: { session: SessionState; page: SupportState; ticket: TicketDetail } = $props()
</script>

<h3>Abuse decision</h3>
{#if ticket.abuseDecisionOutcome}
  <p class="empty">Decision recorded: {ABUSE_DECISION_OUTCOME_LABELS[ticket.abuseDecisionOutcome] ?? ticket.abuseDecisionOutcome}{#if ticket.abuseDecidedAt} · {date(ticket.abuseDecidedAt)}{/if}.</p>
  {#if ticket.abuseDecisionOutcome === 'referred'}
    {#if ticket.abuseReleasedAt}
      <p class="empty">Released {date(ticket.abuseReleasedAt)}.</p>
    {:else if session.pending === `release-report:${ticket.id}`}
      <ConfirmRow message="Release this report? It's deleted 90 days after it's closed or released, whichever is later, or when its reporter deletes their account. You can't hold it again." action="Release report" busy={page.draft.posting} onConfirm={() => page.releaseReport()} onCancel={() => { session.pending = '' }} />
    {:else}
      <p class="empty">Kept until staff release it.</p>
      {#if session.canSupport}<button disabled={page.draft.posting} onclick={() => { session.pending = `release-report:${ticket.id}` }}>Release report</button>{/if}
    {/if}
  {/if}
{:else if session.canSupport && ticket.status !== 'closed'}
  <div class="reply-composer">
    <label>Outcome<select aria-label="Abuse decision outcome" disabled={page.draft.posting} bind:value={page.draft.outcome}><option value="" disabled>Choose an outcome</option>{#each Object.entries(ABUSE_DECISION_OUTCOME_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
    <textarea aria-label="Decision explanation" disabled={page.draft.posting} bind:value={page.draft.summary} placeholder="Explain why without sharing private data." minlength="10" maxlength="2000"></textarea>
    <div class="reply-actions">
      <span class="field-help">{ticket.email ? 'Includes appeal options.' : 'No email will be sent.'}</span>
      <button class:primary={!ticket.email && !ticket.accountId} onclick={() => page.post('decision')} disabled={page.draft.posting || !page.draft.outcome || page.draft.summary.trim().length < 10}>{ticket.email ? 'Send decision' : 'Record decision'}</button>
    </div>
  </div>
{/if}
