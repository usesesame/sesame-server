<script lang="ts">
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import type { SessionState } from '../../session/session.svelte'
  import type { SavedRepliesState } from './savedRepliesState.svelte'

  const { session, replies, primary }: { session: SessionState; replies: SavedRepliesState; primary: boolean } = $props()
</script>

<section class="panel saved-replies" aria-label="Saved replies">
  <div class="saved-reply-list">
    {#each replies.list as saved (saved.id)}
      <div class="saved-reply-row">
        <div><strong>{saved.title}</strong><small>{saved.body}</small></div>
        <button onclick={() => replies.edit(saved)}>Edit</button>
        <button class="danger" onclick={() => { session.pending = `saved-reply:${saved.id}` }} disabled={session.pending === `saved-reply:${saved.id}`}>Delete</button>
      </div>
      {#if session.pending === `saved-reply:${saved.id}`}
        <ConfirmRow message={`Delete the saved reply "${saved.title}"? Staff can no longer insert it into a reply.`} action="Delete saved reply" busy={session.confirmBusy} onConfirm={() => replies.remove(saved)} onCancel={() => { session.pending = '' }} />
      {/if}
    {/each}
    {#if replies.list.length === 0}<p class="empty">No saved replies yet.</p>{/if}
  </div>
  <label>Saved reply title<input bind:value={replies.title} maxlength="120" /></label>
  <label>Saved reply body<textarea bind:value={replies.body} maxlength="8000"></textarea></label>
  <div class="reply-actions">
    <button class:primary onclick={() => replies.save()} disabled={replies.busy || replies.incomplete}>{replies.editingID ? 'Save changes' : 'Create saved reply'}</button>
    {#if replies.editingID}<button onclick={() => replies.clearForm()}>Cancel</button>{/if}
  </div>
</section>
