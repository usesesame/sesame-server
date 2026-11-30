import type { DiagnosticsEvent, DiagnosticsReport, TicketDetail } from './types'

const PLATFORM_LABELS: Record<DiagnosticsReport['platform'], string> = { linux: 'Linux', windows: 'Windows', macos: 'macOS' }

export function reportPlatform(report: Pick<DiagnosticsReport, 'platform'>): string {
  return PLATFORM_LABELS[report.platform] ?? report.platform
}

export function reportTieSentence(report: Pick<DiagnosticsReport, 'tiedBy' | 'accountId' | 'accountEmail'>): string {
  const account = report.accountEmail || report.accountId || ''
  if (report.tiedBy === 'desktop') return `Sent from a linked desktop of account ${account}`
  if (report.tiedBy === 'session') return `Sent from a signed-in session of account ${account}`
  return 'Not tied to an account'
}

export function reportAccountMismatch(ticket: Pick<TicketDetail, 'accountId'>, report: Pick<DiagnosticsReport, 'tiedBy' | 'accountId' | 'accountEmail'>): string {
  if (report.tiedBy === 'none') return ''
  if (ticket.accountId) {
    return ticket.accountId === report.accountId ? '' : 'This report came from a different account than the ticket. Treat the report as unconfirmed.'
  }
  return "The ticket's sender is not confirmed to be the account that sent this report, because a typed email proves nothing."
}

export function reportCodeCounts(events: DiagnosticsEvent[]): [string, number][] {
  const counts = new Map<string, number>()
  for (const event of events) counts.set(event.code, (counts.get(event.code) ?? 0) + 1)
  return [...counts.entries()].sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]))
}

export function reportEventsNewestFirst(events: DiagnosticsEvent[]): DiagnosticsEvent[] {
  return events.map((event, index) => ({ event, index })).sort((left, right) => right.event.timestamp - left.event.timestamp || right.index - left.index).map(({ event }) => event)
}
