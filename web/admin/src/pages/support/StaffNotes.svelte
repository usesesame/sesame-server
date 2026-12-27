<script lang="ts">
  import { date } from '../../lib/format'
  import type { TicketDetail } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { SupportState } from './supportState.svelte'

  const { session, page, ticket }: { session: SessionState; page: SupportState; ticket: TicketDetail } = $props()
</script>

<details class="staff-notes">
  <summary>Internal notes{#if ticket.notes.length} · {ticket.notes.length}{/if}</summary>
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="thread" role="region" aria-label="Internal notes list" tabindex="0">
    {#each ticket.notes as note (note.id)}
      <article class="thread-message note">
        <div class="message-meta"><strong>{note.adminEmail}</strong><small>{date(note.createdAt)}</small></div>
        <p>{note.body}</p>
      </article>
    {/each}
    {#if ticket.notes.length === 0 && !session.canSupport}<p class="empty">No notes yet.</p>{/if}
  </div>
  {#if session.canSupport}
    <div class="reply-composer">
      <textarea aria-label="Internal note" disabled={page.draft.posting} bind:value={page.draft.note} placeholder="Staff only." maxlength="4000"></textarea>
      <div class="reply-actions"><button onclick={() => page.post('notes')} disabled={page.draft.posting || !page.draft.note.trim()}>Add note</button></div>
    </div>
  {/if}
</details>
