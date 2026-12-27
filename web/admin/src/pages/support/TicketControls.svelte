<script lang="ts">
  import type { TicketDetail } from '../../lib/types'
  import type { SupportState } from './supportState.svelte'

  const { page, ticket }: { page: SupportState; ticket: TicketDetail } = $props()

  function setStatus(select: HTMLSelectElement) {
    const status = select.value
    select.value = ticket.status
    return page.update('status', { status }, `Status changed to ${status}.`)
  }

  function setPriority(select: HTMLSelectElement) {
    const priority = select.value
    select.value = ticket.priority
    return page.update('priority', { priority }, `Priority changed to ${priority}.`)
  }

  function assign(select: HTMLSelectElement) {
    const adminId = select.value
    select.value = ticket.assignedAdminId ?? ''
    return page.update('assign', { adminId }, adminId ? 'Ticket assigned.' : 'Ticket unassigned.')
  }
</script>

<div class="action-grid">
  <select disabled={page.draft.posting} aria-label="Ticket status" value={ticket.status} onchange={(event) => setStatus(event.currentTarget)}>
    <option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option>
  </select>
  <select disabled={page.draft.posting} aria-label="Ticket priority" value={ticket.priority} onchange={(event) => setPriority(event.currentTarget)}>
    <option value="low">Low</option><option value="normal">Normal</option><option value="high">High</option><option value="urgent">Urgent</option>
  </select>
  <select class="assign-select" value={ticket.assignedAdminId || ''} onchange={(event) => assign(event.currentTarget)} disabled={page.draft.posting} aria-label="Assigned administrator">
    <option value="">Unassigned</option>
    {#if ticket.assignedAdminId && !page.assignees.some((person) => person.id === ticket.assignedAdminId)}
      <option value={ticket.assignedAdminId}>{ticket.assignedAdminId}</option>
    {/if}
    {#each page.assignees as assignee (assignee.id)}
      <option value={assignee.id}>{assignee.email}</option>
    {/each}
  </select>
</div>
