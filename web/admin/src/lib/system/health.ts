import type { OperationalSnapshot, OperationalStatus } from '../types'

type State = { label: string; status: OperationalStatus; detail: string; action: string }

export function maintenanceAge(value?: string) {
  if (!value) return 'Never run'
  const elapsedMinutes = Math.max(0, Math.floor((Date.now() - new Date(value).getTime()) / 60000))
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

export function healthIssues(snapshot: OperationalSnapshot) {
  const checks = [
    ...states(snapshot),
    { label: 'Email queue', status: snapshot.emailOutbox.status },
    { label: 'Maintenance', status: snapshot.maintenance.status },
  ]
  return checks.filter((check) => check.status !== 'ready')
}

export function outboxCounts(outbox: OperationalSnapshot['emailOutbox']) {
  if (outbox.status !== 'ready' && outbox.status !== 'degraded') return ''
  const count = (value: number) => value >= 100 ? '100+' : String(value)
  return `${count(outbox.pending)} pending, ${count(outbox.failed)} failed`
}
