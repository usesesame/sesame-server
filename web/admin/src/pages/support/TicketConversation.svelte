<script lang="ts">
  import { date, plural } from '../../lib/format'
  import { deliveryReasonLabel, type TicketDetail } from '../../lib/types'

  const { ticket }: { ticket: TicketDetail } = $props()

  function followConversation(node: HTMLElement, latest: string | undefined) {
    node.scrollTop = node.scrollHeight
    return {
      update(id: string | undefined) {
        if (latest !== id) node.scrollTop = node.scrollHeight
        latest = id
      },
    }
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
<div class="thread" use:followConversation={ticket.messages.at(-1)?.id} role="region" aria-label="Conversation messages" tabindex="0">
  {#each ticket.messages as message (message.id)}
    <article class="thread-message" data-role={message.authorRole}>
      <div class="message-meta">
        <div>
          <strong>{message.authorRole === 'staff' ? 'Staff' : ticket.accountId ? 'Customer' : 'Guest'}</strong>
          {#if message.authorRole === 'staff'}<bdi>{message.adminEmail}</bdi>{/if}
        </div>
        <small>
          {date(message.createdAt)}
          {#if message.authorRole === 'staff' && message.emailDeliveryReason}
            · {deliveryReasonLabel(message.emailDeliveryReason)}
            {#if message.emailAttempts && (message.emailDeliveryReason === 'pending' || message.emailDeliveryReason === 'failed')}
              · {plural(message.emailAttempts, 'attempt', 'attempts')}
            {/if}
            {#if message.emailNextAttemptAt && message.emailDeliveryReason === 'pending'}
              · retry {date(message.emailNextAttemptAt)}
            {/if}
          {/if}
        </small>
      </div>
      <p>{message.body}</p>
    </article>
  {/each}
</div>
