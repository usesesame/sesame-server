<script lang="ts">
  import type { TicketDetail } from '../../lib/types'
  import type { SupportState } from './supportState.svelte'

  const { page, ticket }: { page: SupportState; ticket: TicketDetail } = $props()
  let editor: HTMLTextAreaElement

  function insertSavedReply(id: string) {
    const saved = page.savedReplies.list.find((reply) => reply.id === id)
    if (!saved || page.draft.posting) return
    const replaced = editor.selectionEnd - editor.selectionStart
    page.replyTooLong = page.draft.reply.length - replaced + saved.body.length > editor.maxLength
    if (page.replyTooLong) return
    editor.setRangeText(saved.body, editor.selectionStart, editor.selectionEnd, 'end')
    page.draft.reply = editor.value
    editor.focus()
  }
</script>

<div class="reply-composer">
  {#if page.savedReplies.list.length > 0}
    <select disabled={page.draft.posting} aria-label="Insert a saved reply" onchange={(event) => { insertSavedReply(event.currentTarget.value); event.currentTarget.value = '' }}>
      <option value="">Insert saved reply…</option>
      {#each page.savedReplies.list as saved (saved.id)}<option value={saved.id}>{saved.title}</option>{/each}
    </select>
  {/if}
  {#if page.replyTooLong}<p class="message error" role="alert">This saved reply would exceed 8,000 characters.</p>{/if}
  <textarea aria-label="Reply to user" bind:this={editor} oninput={() => { page.replyTooLong = false }} disabled={page.draft.posting} bind:value={page.draft.reply} placeholder="Leave out passwords, codes and vault data." maxlength="8000"></textarea>
  {#if !ticket.accountId}<p class="reply-boundary">Confirm account changes through sign-in or the address on file.</p>{/if}
  <div class="reply-actions">
    <span class="field-help">
      {#if ticket.accountId}
        Visible in their account.
      {:else if page.mail && !page.mail.deliveryConfigured}
        Email is off. No guest link will be sent.
      {:else}
        Guests get a link by email if delivery succeeds.
      {/if}
    </span>
    <button class="primary" onclick={() => page.post('reply')} disabled={page.draft.posting || !page.draft.reply.trim()}>Post reply</button>
  </div>
</div>
