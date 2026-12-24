import { API_ROUTES, apiRequest, responseError } from './api'
import { proveWork } from './workproof'

export type AbuseKind = 'danger' | 'spam' | 'phishing' | 'malware' | 'harassment' | 'child_abuse' | 'other'

export const ABUSE_KINDS: Array<{ value: AbuseKind; label: string }> = [
  { value: 'danger', label: 'Someone is in danger' },
  { value: 'spam', label: 'Spam' },
  { value: 'phishing', label: 'Phishing' },
  { value: 'malware', label: 'Malware' },
  { value: 'harassment', label: 'Harassment' },
  { value: 'child_abuse', label: 'Child sexual abuse material' },
  { value: 'other', label: 'Something else' },
]

export type AbuseReport = {
  name?: string
  email: string
  reportedAddress: string
  kind: AbuseKind
  details: string
  headers: string
  bonaFide: boolean
}

export async function sendAbuseReport(report: AbuseReport, signal?: AbortSignal): Promise<string> {
  const work = await proveWork('abuse-report', signal)
  const name = report.name?.trim() ?? ''
  const email = report.email.trim()
  const headers = report.headers.trim()
  const response = await apiRequest(API_ROUTES.abuseReports, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      ...(name ? { name } : {}),
      ...(email ? { email } : {}),
      reportedAddress: report.reportedAddress.trim(),
      kind: report.kind,
      details: report.details.trim(),
      bonaFide: report.bonaFide,
      ...(headers ? { headers } : {}),
      ...(work ? { work } : {}),
    }),
  })
  if (!response.ok) throw await responseError(response)
  const body = await response.json() as { reference?: unknown }
  return typeof body.reference === 'string' ? body.reference : ''
}
