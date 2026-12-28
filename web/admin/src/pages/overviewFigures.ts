import { plural } from '../lib/format'
import { formatCount, sentenceCase } from '../lib/labels'
import { accountEmail, maintenanceAge, staleMail } from '../lib/system/health'
import type { OperationalSnapshot, OperationalStatus, Overview, ProjectNumbers } from '../lib/types'

export type QueueFilter = { priority?: string; assigned?: string; overdue?: boolean }
export type Need = { title: string; level: 'bad' | 'warn'; filter: QueueFilter }
export type Service = { name: string; level: 'ok' | 'warn' | 'bad'; text: string; page?: 'mail' }

export function ticketNeeds(value: Overview): Need[] {
  const needs: [number | undefined, string, Need['level'], QueueFilter][] = [
    [value.urgentTickets, 'urgent', 'bad', { priority: 'urgent' }],
    [value.overdueTickets, 'overdue', 'bad', { overdue: true }],
    [value.unassignedTickets, 'unassigned', 'warn', { assigned: 'unassigned' }],
  ]
  return needs.flatMap(([count, word, level, filter]) => count ? [{ title: plural(count, `${word} ticket`, `${word} tickets`), level, filter }] : [])
}

function level(status: OperationalStatus): Service['level'] {
  if (status === 'ready') return 'ok'
  return status === 'unavailable' ? 'bad' : 'warn'
}

function worst(name: string, parts: [string, OperationalStatus][]): Service {
  const failing = parts.filter(([, status]) => status !== 'ready')
  if (!failing.length) return { name, level: 'ok', text: 'Working' }
  return {
    name,
    level: failing.some(([, status]) => status === 'unavailable') ? 'bad' : 'warn',
    text: failing.map(([part, status]) => `${part} ${sentenceCase(status).toLowerCase()}`).join(', '),
  }
}

function emailText({ status, counts }: ReturnType<typeof accountEmail>) {
  if (counts && !counts.startsWith('0 pending, 0 failed') && (status === 'ready' || status === 'degraded')) return counts
  return status === 'ready' ? 'Working' : sentenceCase(status)
}

export function services(snapshot: OperationalSnapshot, now: number, downloads: boolean): Service[] {
  const email = accountEmail(snapshot, now)
  const maintenance = snapshot.maintenance
  const rows: Service[] = [
    worst('API and database', [['API', snapshot.api.status], ['Database', snapshot.database.status], ['Schema', snapshot.schema.status]]),
    { name: 'Account email', level: level(email.status), text: emailText(email) },
    ...(downloads ? [worst('Downloads', [['Release checks', snapshot.releasePipeline.status], ['Delivery', snapshot.artifactDelivery.status]])] : []),
    { name: 'Maintenance', level: level(maintenance.status), text: maintenance.status === 'ready' ? maintenanceAge(maintenance.lastRunAt) : sentenceCase(maintenance.status) },
  ]
  if (snapshot.mail) {
    const status = staleMail(snapshot.mail, now) ? 'unavailable' : snapshot.mail.status
    rows.push({ name: 'Test Mail server', level: level(status), text: status === 'ready' ? 'Working' : sentenceCase(status) })
  }
  return rows
}

export function accountStates(value: Overview, numbers: ProjectNumbers | null, includeAdmins: boolean): [string, string][] {
  const states: [string, number | undefined][] = [
    ['Accounts', numbers ? undefined : value.users], ['New in 7 days', value.newUsersThisWeek], ['New in 30 days', numbers?.newAccounts30d],
    ['Setup incomplete', value.unverifiedUsers], ['Beta access', value.betaUsers], ['Suspended', value.suspendedUsers],
    ['Admin sessions', includeAdmins ? value.activeAdminSessions : undefined],
  ]
  return states.flatMap(([label, count]) => typeof count === 'number' ? [[label, formatCount(count)] as [string, string]] : [])
}

const PLATFORM_NAMES: Record<string, string> = { linux: 'Linux', windows: 'Windows', macos: 'macOS' }

export function desktopLabel(name: string, kind: 'platform' | 'version'): string {
  if (!name) return 'Unknown'
  if (name === 'other') return 'Other'
  return kind === 'platform' ? PLATFORM_NAMES[name] ?? name : name
}
