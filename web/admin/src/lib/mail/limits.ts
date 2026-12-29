import { formatCount, outboundState } from '../labels'
import type { HeldBackPerson, Sending, SendingLimit } from '../types'
import { moment } from './readings'

export const LIMIT_HOUR_MAX = 250
export const LIMIT_DAY_MAX = 2000
export const LIMIT_LENGTHS = [{ days: 1, name: '1 day' }, { days: 7, name: '7 days' }, { days: 30, name: '30 days' }, { days: 90, name: '90 days' }]
export const PAUSE_LENGTHS = [{ hours: 1, name: '1 hour' }, { hours: 3, name: '3 hours' }, { hours: 12, name: '12 hours' }, { hours: 24, name: '24 hours' }]

export function sendingUse({ limit, sent }: Sending): string {
  return `Sent to ${formatCount(sent.hour)} of ${formatCount(limit.hour)} people in the last hour, ${formatCount(sent.day)} of ${formatCount(limit.day)} in the last day`
}

export function limitProblem(hour: number | null, day: number | null, usual: SendingLimit): string {
  if (!Number.isInteger(hour) || !Number.isInteger(day) || hour! < 1 || day! < 1) return 'Enter whole numbers from 1.'
  if (hour! > LIMIT_HOUR_MAX) return `The most is ${formatCount(LIMIT_HOUR_MAX)} an hour.`
  if (day! > LIMIT_DAY_MAX) return `The most is ${formatCount(LIMIT_DAY_MAX)} a day.`
  if (day! < hour!) return 'The day needs at least as many as the hour.'
  return hour === usual.hour && day === usual.day ? 'That is the usual limit.' : ''
}

export function isLower(hour: number | null, day: number | null, usual: SendingLimit): boolean {
  return (hour ?? usual.hour) < usual.hour || (day ?? usual.day) < usual.day
}

export function isHigher(hour: number | null, day: number | null, usual: SendingLimit): boolean {
  return (hour ?? usual.hour) > usual.hour || (day ?? usual.day) > usual.day
}

export function heldBackState(person: HeldBackPerson): string {
  const limit = person.limitUntil ? `Own limit until ${moment(person.limitUntil)}` : ''
  if (!person.paused) return limit
  return `${outboundState(false, person.pausedReason)}${person.pausedUntil ? `, until ${moment(person.pausedUntil)}` : ''}`
}
