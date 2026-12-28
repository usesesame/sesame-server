<script lang="ts">
  import type { SessionState } from '../../session/session.svelte'
  import QueueTools from './QueueTools.svelte'
  import SavedReplies from './SavedReplies.svelte'
  import type { SupportState } from './supportState.svelte'
  import TicketDetail from './TicketDetail.svelte'
  import TicketTable from './TicketTable.svelte'

  const { session, page }: { session: SessionState; page: SupportState } = $props()
</script>

<p class="sr-only" role="status" aria-live="polite" aria-atomic="true" aria-label="Support status">{page.announcement}</p>
{#if page.queueError}
  <div class="section-head">
    <p class="message error" role="alert">{page.queueError}</p>
    <button onclick={() => page.loadTickets()} disabled={page.loading}>Retry queue</button>
  </div>
{/if}
<QueueTools {session} {page} />
{#if session.canSupport && page.savedReplies.open}
  <SavedReplies {session} replies={page.savedReplies} primary={!page.selected} />
{/if}
<div class="split-view support-split" class:has-detail={page.selected}>
  <TicketTable {page} />
  {#if page.selected}
    {#key page.selected.id}
      <TicketDetail {session} {page} ticket={page.selected} />
    {/key}
  {/if}
</div>
