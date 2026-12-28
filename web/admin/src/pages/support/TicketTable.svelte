<script lang="ts">
  import { activateRow } from '../../lib/dom'
  import { age, date, plural } from '../../lib/format'
  import { requesterName, sentenceCase } from '../../lib/labels'
  import { TICKET_CATEGORY_LABELS } from '../../lib/types'
  import type { SupportState } from './supportState.svelte'
  import { firstReplyLabel } from './tickets'

  const { page }: { page: SupportState } = $props()
</script>

<section class="table-panel">
  <table>
    <thead><tr><th>Subject</th>{#if !page.selected}<th>Requester</th>{/if}<th>Status</th><th class="ticket-priority">Priority</th><th>First reply</th><th>Age</th><th>Updated</th></tr></thead>
    <tbody>
      {#each page.tickets as ticket (ticket.id)}
        <tr id={'ticket-' + ticket.id} role="button" aria-current={page.selected?.id === ticket.id ? 'true' : undefined} tabindex="0" class:active={page.selected?.id === ticket.id} aria-label={`Open ticket ${ticket.subject} from ${requesterName(ticket)}`} onclick={() => page.openTicket(ticket.id)} onkeydown={(event) => activateRow(event, () => page.openTicket(ticket.id))}>
          <td>
            <strong>{ticket.subject}</strong>
            {#if page.selected}
              <small class="ticket-requester">{requesterName(ticket)}</small>
            {:else}
              <small class="ticket-meta"><span>{TICKET_CATEGORY_LABELS[ticket.category]}</span> · <span>{plural(ticket.messageCount, 'message', 'messages')}</span></small>
            {/if}
          </td>
          {#if !page.selected}<td class="ticket-contact">{requesterName(ticket)}</td>{/if}
          <td class="ticket-status"><span class="badge" data-status={ticket.status}>{sentenceCase(ticket.status)}</span></td>
          <td class="ticket-priority"><span class="badge" data-priority={ticket.priority}>{sentenceCase(ticket.priority)}</span></td>
          <td class="first-reply" class:late={ticket.slaBreached && !ticket.firstResponseAt}><span class:overdue={ticket.slaBreached && !ticket.firstResponseAt}>{firstReplyLabel(ticket)}</span></td>
          <td class="ticket-age">{age(ticket.createdAt)}</td>
          <td><time datetime={ticket.updatedAt}>{date(ticket.updatedAt)}</time></td>
        </tr>
      {/each}
    </tbody>
  </table>
  {#if page.tickets.length === 0 && !page.loading && !page.queueError}<p class="empty">{page.filters.query || page.filterCount || page.filters.status ? 'No tickets match these filters.' : 'No tickets yet.'}</p>{/if}
</section>
