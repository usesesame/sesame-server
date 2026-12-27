import { formatCount } from '../lib/labels'
import type { Overview, ProjectNumbers } from '../lib/types'

export type QueueFilter = { priority?: string; assigned?: string; overdue?: boolean }
type QueueLink = { label: string; count: number; filter: QueueFilter }

export function queueLinks(value: Overview): QueueLink[] {
  const links: (Omit<QueueLink, 'count'> & { count?: number })[] = [
    { label: 'Active', count: value.openTickets, filter: {} },
    { label: 'Unassigned', count: value.unassignedTickets, filter: { assigned: 'unassigned' } },
    { label: 'Urgent', count: value.urgentTickets, filter: { priority: 'urgent' } },
    { label: 'Overdue', count: value.overdueTickets, filter: { overdue: true } },
  ]
  return links.filter((link): link is QueueLink => typeof link.count === 'number')
}

function availableCounts(entries: [string, number | undefined][]) {
  return entries.filter((entry): entry is [string, number] => typeof entry[1] === 'number').map(([label, count]) => [label, formatCount(count)])
}

export function accountFigures(value: Overview, numbers: ProjectNumbers | null) {
  return availableCounts([
    ['Accounts', value.users], ['New · 7 days', value.newUsersThisWeek],
    ['Web users · 30 days', numbers?.webActive30d], ['Active desktops · 7 days', numbers?.desktopsActive7d],
  ])
}

export function extraFigures(value: Overview, numbers: ProjectNumbers | null, includeAdmins: boolean) {
  return availableCounts([
    ['Beta grants', value.betaUsers], ['Setup incomplete', value.unverifiedUsers], ['Suspended', value.suspendedUsers],
    ['Admin sessions', includeAdmins ? value.activeAdminSessions : undefined], ['New in 30 days', numbers?.newAccounts30d],
    ['Sync vaults', numbers?.syncVaults], ['Accounts with Sync', numbers?.syncLicences],
  ])
}
