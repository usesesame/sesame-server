<script lang="ts">
  import { date } from '../../lib/format'
  import { TICKET_CATEGORY_LABELS, type SupportMailState, type TicketDetail } from '../../lib/types'
  import { firstReplyLabel } from './tickets'

  const { ticket, mail }: { ticket: TicketDetail; mail: SupportMailState | null } = $props()
</script>

<details class="ticket-info">
  <summary>Ticket details</summary>
  <dl>
    <div><dt>Category</dt><dd>{TICKET_CATEGORY_LABELS[ticket.category]}</dd></div>
    {#if ticket.accountId}<div><dt>Account</dt><dd>{ticket.linkedDevices?.length ? `Linked desktop: ${ticket.linkedDevices.map((device) => device.name).join(', ')}` : 'Signed in, no desktop currently linked'}</dd></div>{:else}<div><dt>Account</dt><dd>{ticket.category === 'abuse' && !ticket.email ? 'Anonymous report' : 'Guest request'}</dd></div>{/if}
    <div><dt>Created</dt><dd>{date(ticket.createdAt)}</dd></div>
    <div><dt>Updated</dt><dd>{date(ticket.updatedAt)}</dd></div>
    {#if ticket.appVersion}<div><dt>App version</dt><dd>{ticket.appVersion}</dd></div>{/if}
    {#if ticket.diagnosticCode}<div><dt>Diagnostic</dt><dd><code>{ticket.diagnosticCode}</code></dd></div>{/if}
    {#if ticket.browserIntegration}<div><dt>Browser integration</dt><dd>{ticket.browserIntegration}</dd></div>{/if}
    {#if ticket.requestId}<div><dt>Request ID</dt><dd><code>{ticket.requestId}</code></dd></div>{/if}
    {#if ticket.firstResponseAt}<div><dt>First response</dt><dd>{date(ticket.firstResponseAt)}</dd></div>{/if}
    <div><dt>First reply target</dt><dd class:overdue={ticket.slaBreached}>{firstReplyLabel(ticket)}</dd></div>
    {#if ticket.queuePosition}<div><dt>Active queue position</dt><dd>{ticket.queuePosition}</dd></div>{/if}
    {#if mail}
      <div><dt>Receipt emails</dt><dd>{mail.deliveryConfigured ? 'On' : 'Off'}</dd></div>
      <div><dt>Staff alerts</dt><dd>{mail.staffNotifyConfigured && mail.deliveryConfigured ? 'On' : 'Off'}</dd></div>
    {/if}
  </dl>
</details>
