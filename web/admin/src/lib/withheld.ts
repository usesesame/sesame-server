import type { User } from './types'

export const REASON_WITHHELD = 'reason_withheld'

const HOUR = 60 * 60 * 1000
export const FIRST_LIMIT = 48 * HOUR
export const EXTEND_LIMIT = 30 * 24 * HOUR

export type Measure = 'suspend' | 'mail-outbound'

export function choosableReasons(labels: Record<string, string>, role: string): [string, string][] {
  return Object.entries(labels).filter(([value]) => value !== REASON_WITHHELD || role === 'super')
}

export function withheldEnd(user: User, measure: Measure): string {
  if (measure === 'suspend') return user.suspendedAt && user.suspendedReason === REASON_WITHHELD ? user.suspendedUntil ?? '' : ''
  const mailbox = user.mailbox
  return mailbox && !mailbox.outboundEnabled && mailbox.outboundPausedReason === `staff_${REASON_WITHHELD}` ? mailbox.outboundPausedUntil ?? '' : ''
}

export function extensionCount(count = 0): string {
  if (count === 0) return 'Not extended'
  if (count === 1) return 'Extended once'
  return count === 2 ? 'Extended twice' : `Extended ${count} times`
}

export function minuteValue(time: number): string {
  const date = new Date(time)
  return new Date(time - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

export function endInRange(value: string, limit: number, after = ''): boolean {
  const end = new Date(value).getTime()
  const now = Date.now()
  return Number.isFinite(end) && end > now && end <= now + limit && (after === '' || end > new Date(after).getTime())
}
