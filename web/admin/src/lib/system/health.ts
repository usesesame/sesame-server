import { request } from '../api'
import type { MailDomains, MailHealth, OperationalSnapshot, OperationalStatus } from '../types'

type State = { label: string; status: OperationalStatus; detail: string; action: string }

export function maintenanceAge(value?: string) {
  if (!value) return 'Never run'
  return minutesAgo(Math.max(0, Math.floor((Date.now() - new Date(value).getTime()) / 60000)))
}

function minutesAgo(elapsedMinutes: number) {
  if (elapsedMinutes < 60) return `${elapsedMinutes} minute${elapsedMinutes === 1 ? '' : 's'} ago`
  const elapsedHours = Math.floor(elapsedMinutes / 60)
  if (elapsedHours < 48) return `${elapsedHours} hour${elapsedHours === 1 ? '' : 's'} ago`
  const elapsedDays = Math.floor(elapsedHours / 24)
  return `${elapsedDays} day${elapsedDays === 1 ? '' : 's'} ago`
}

export function states(snapshot: OperationalSnapshot): State[] {
  return [
    { label: 'API', status: snapshot.api.status, detail: 'Administration API', action: 'Check API readiness and recent service logs.' },
    { label: 'Database', status: snapshot.database.status, detail: snapshot.database.timedOut ? 'Readiness check timed out' : 'PostgreSQL readiness', action: 'Check PostgreSQL availability from protected operations.' },
    { label: 'Schema', status: snapshot.schema.status, detail: snapshot.schema.version ? `Migration ${snapshot.schema.version}` : 'Schema version unavailable', action: 'Check database readiness and the migration job.' },
    { label: 'Release pipeline', status: snapshot.releasePipeline.status, detail: 'Candidate verification', action: 'Configure release verification in the protected server environment.' },
    { label: 'Artifact delivery', status: snapshot.artifactDelivery.status, detail: 'Signed download delivery', action: 'Check protected artifact storage and delivery configuration.' },
  ]
}

export function healthIssues(snapshot: OperationalSnapshot, now = performance.now()) {
  const checks = [
    ...states(snapshot),
    { label: 'Account email', status: accountEmail(snapshot, now).status },
    { label: 'Maintenance', status: snapshot.maintenance.status },
  ]
  if (snapshot.mail) checks.push({ label: 'Sesame Mail', status: staleMail(snapshot.mail, now) ? 'unavailable' : snapshot.mail.status })
  return checks.filter((check) => check.status !== 'ready')
}

export function accountEmail(snapshot: OperationalSnapshot, now: number) {
  const direct = snapshot.emailOutbox
  const report = snapshot.mail
  const fresh = report?.sampledAt && !staleMail(report, now)
  const monitor = fresh ? report.accountOutbox : undefined
  const disabled = direct.status === 'not_configured'
  const counts = disabled && monitor ? outboxCounts(monitor) : outboxCounts(direct)
  let status = direct.status
  if (monitor?.status === 'degraded' || (disabled && monitor?.pending)) status = 'degraded'
  else if (fresh && !monitor && status === 'ready') status = 'unavailable'
  return { status, counts, monitorMissing: fresh && !monitor }
}

export function outboxCounts(outbox: OperationalSnapshot['emailOutbox']) {
  if (outbox.status !== 'ready' && outbox.status !== 'degraded') return ''
  const count = (value: number) => value >= 100 ? '100+' : String(value)
  return `${count(outbox.pending)} pending, ${count(outbox.failed)} failed`
}

export async function loadHealth(): Promise<OperationalSnapshot> {
  const started = performance.now()
  const snapshot = await request<OperationalSnapshot & { mail?: { freshForMs?: number } }>('/v1/admin/system/health')
  if (!snapshot.mail) return snapshot
  const { freshForMs = 0, ...mail } = snapshot.mail
  const valid = Number.isInteger(freshForMs) && freshForMs > 0 && freshForMs <= 61000
  return { ...snapshot, mail: { ...mail, expiresAt: valid ? started + freshForMs : 0 } }
}

export function staleMail(report: MailHealth, now: number) {
  return report.stale || (!!report.sampledAt && !(report.expiresAt && report.expiresAt > now))
}

export function watchMail(report: MailHealth, tick: (time: number) => void, refresh?: () => Promise<void>) {
  const now = performance.now()
  tick(now)
  const deadline = report.expiresAt ?? 0
  const expiry = deadline > now ? window.setTimeout(() => tick(deadline), Math.ceil(deadline - now)) : undefined
  const again = () => {
    if (document.hidden) document.addEventListener('visibilitychange', again, { once: true })
    else void refresh?.()
  }
  const timer = window.setTimeout(again, 30000)
  return () => {
    document.removeEventListener('visibilitychange', again)
    window.clearTimeout(expiry)
    window.clearTimeout(timer)
  }
}

const serviceNames: Record<string, string> = {
  'mail-engine': 'Delivery engine', postgres: 'Mail database', 'mail-log-retention': 'Log retention',
  accounts: 'Account service', 'accounts-db': 'Account database', discovery: 'OpenID discovery',
  portal: 'Account portal', edge: 'Gateway', mail: 'Web client', jmapGate: 'JMAP endpoint',
}

function formatBytes(bytes: number) {
  if (bytes < 1024) return bytes + (bytes === 1 ? ' byte' : ' bytes')
  const units = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let value = bytes / 1024
  let index = 0
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024
    index++
  }
  return Number(value.toFixed(1)) + ' ' + units[index]
}

export function storageSummary(storage: MailHealth['accountStorage']) {
  if (!storage || !Number.isSafeInteger(storage.usedBytes) || storage.usedBytes < 0) return 'Usage and quota are unavailable.'
  const limit = storage.quotaBytes
  const quota = limit !== undefined && Number.isSafeInteger(limit) && limit > 0 ? formatBytes(limit) : 'unavailable'
  return `Accounts use ${formatBytes(storage.usedBytes)}. Total quota is ${quota}.`
}

export function domainIssues(domains: MailDomains) {
  const issues = []
  if (domains.allowed === 'mismatch') issues.push('Domain list mismatch')
  if (domains.allowed === 'unknown') issues.push('Domain list unavailable')

  const records = Object.entries(domains.records ?? {})
  if (records.every(([, state]) => state === 'unknown')) return [...issues, 'DNS unavailable']

  const labels = { missing: 'missing', mismatch: 'mismatch', unknown: 'unverified' }
  for (const [key, state] of records) {
    if (state === 'match') continue
    const [host, kind] = key === 'DMARC' ? ['web', 'DMARC'] : key.split('.')
    const prefix = host === 'web' ? '' : host + ' · '
    issues.push(`${prefix}${kind} ${labels[state]}`)
  }
  return issues
}

function validSeconds(value?: number): value is number {
  return value !== undefined && Number.isSafeInteger(value) && value >= 0
}

function age(seconds: number) {
  return seconds < 60 ? 'Just now' : minutesAgo(Math.floor(seconds / 60))
}

export function recoveryRows(report: MailHealth) {
  const backup = report.backupAgeSeconds
  const restore = report.restore
  const rows: { label: string; detail: string; result: string; status: OperationalStatus }[] = [
    { label: 'Offsite backup', detail: '', result: 'Unavailable', status: 'unavailable' },
    { label: 'Restore test', detail: '', result: 'Unavailable', status: 'unavailable' },
  ]
  if (validSeconds(backup) && (report.checks?.backup === 'ready' || report.checks?.backup === 'degraded')) {
    const overdue = backup > 26 * 3600
    rows[0].detail = age(backup)
    rows[0].status = overdue ? 'degraded' : report.checks.backup
    rows[0].result = overdue ? 'Overdue' : rows[0].status === 'ready' ? 'Verified' : 'Failed'
  }
  if (report.checks?.restore === 'ready' && restore && validSeconds(restore.ageSeconds)
    && validSeconds(restore.durationSeconds) && restore.ageSeconds + restore.durationSeconds < 90 * 86400) {
    const seconds = restore.durationSeconds
    const duration = seconds === 0 ? 'Under a second' : seconds === 1 ? '1 second' : seconds + ' seconds'
    rows[1].detail = age(restore.ageSeconds) + ' · ' + duration
    rows[1].status = 'ready'
    rows[1].result = 'Passed'
  }
  return rows
}

export function mailRows(report: MailHealth): State[] {
  const row = (label: string, keys: string[], detail: string, action: string): State => {
    const values = keys.map(key => report.checks?.[key] ?? 'unavailable')
    const status = values.includes('degraded') ? 'degraded' : values.every(value => value === 'ready') ? 'ready' : 'unavailable'
    if (keys.length > 1 && status !== 'ready') {
      detail = keys.filter(key => report.checks?.[key] !== 'ready').map(key => serviceNames[key]).join(', ')
    }
    return { label, status, detail, action }
  }
  let delivery = report.queued === undefined ? '' : (report.queued >= 100 ? '100+' : report.queued) + ' queued'
  if (delivery && report.overdueSeconds) delivery += ', oldest ' + report.overdueSeconds + (report.overdueSeconds === 1 ? ' second' : ' seconds') + ' overdue'
  const days = report.certificateDays
  const expiry = days === undefined ? '' : days < 0 ? 'Expired' : days === 0 ? 'Expires in less than 24 hours' : days + (days === 1 ? ' day' : ' days') + ' until the first expiry'
  return [
    row('Mailbox delivery', ['mailboxDelivery'], delivery, 'Check the delivery queue and the next retry.'),
    row('Mail engine', ['mail-engine', 'postgres', 'mail-log-retention'], 'Engine, database and log retention', 'Check the Mail services on the test host.'),
    row('Sign-in services', ['accounts', 'accounts-db', 'discovery', 'portal'], 'Account portal and OpenID discovery', 'Check the account service and sign-in configuration.'),
    row('Mailbox gateway', ['edge', 'mail', 'jmapGate'], 'Web client and JMAP gateway', 'Check the gateway and JMAP session endpoint.'),
    row('Registration', ['inviteOnly'], report.checks?.inviteOnly === 'ready' ? 'Invite only' : '', 'Check the invitation requirement before inviting testers.'),
    row('Host disk', ['disk'], report.usedPercent === undefined ? '' : report.usedPercent + '% used', 'Check free space on the test host.'),
    row('Certificates', ['certificates'], expiry, 'Check certificate renewal on the gateway and engine.'),
  ]
}
