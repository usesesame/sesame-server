import { date } from '../../lib/format'
import type { TicketSummary } from '../../lib/types'

export function firstReplyLabel(ticket: TicketSummary) {
  if (ticket.firstResponseAt) {
    const late = ticket.firstResponseLate ?? (Date.parse(ticket.firstResponseAt) > Date.parse(ticket.slaDueAt))
    return late ? 'Replied late' : 'On time'
  }
  if (ticket.status === 'closed') return 'Closed without reply'
  return ticket.slaBreached ? 'Overdue' : `Due ${date(ticket.slaDueAt)}`
}
