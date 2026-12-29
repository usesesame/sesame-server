<script lang="ts">
  import Choice, { asOptions } from '../../lib/Choice.svelte'
  import type { TicketDetail } from '../../lib/types'
  import type { SupportState } from './supportState.svelte'

  const { page, ticket }: { page: SupportState; ticket: TicketDetail } = $props()

  const STATUSES = asOptions([['open', 'Open'], ['in_progress', 'In progress'], ['waiting', 'Waiting'], ['closed', 'Closed']])
  const PRIORITIES = asOptions([['low', 'Low'], ['normal', 'Normal'], ['high', 'High'], ['urgent', 'Urgent']])
  const people = $derived.by(() => {
    const known = page.assignees.map((person): [string, string] => [person.id, person.email])
    const assigned = ticket.assignedAdminId
    if (assigned && !known.some(([id]) => id === assigned)) known.unshift([assigned, assigned])
    return asOptions([['', 'Unassigned'], ...known])
  })
</script>

<div class="action-grid">
  <Choice label="Ticket status" hideLabel options={STATUSES} value={ticket.status} disabled={page.draft.posting}
    onPick={(status) => page.update('status', { status }, `Status changed to ${status}.`)} />
  <Choice label="Ticket priority" hideLabel options={PRIORITIES} value={ticket.priority} disabled={page.draft.posting}
    onPick={(priority) => page.update('priority', { priority }, `Priority changed to ${priority}.`)} />
  <div class="assign-select">
    <Choice label="Assigned administrator" hideLabel options={people} value={ticket.assignedAdminId ?? ''} disabled={page.draft.posting}
      onPick={(adminId) => page.update('assign', { adminId }, adminId ? 'Ticket assigned.' : 'Ticket unassigned.')} />
  </div>
</div>
