import { HOUR, type Point } from '../charts/points'
import { date } from '../format'
import { formatCount } from '../labels'
import type { LiveMailReport, MailHour, MailProblem, MailReading } from '../types'

export type News = { level: 'ok' | 'warn' | 'bad'; text: string }
export type Fact = { name: string; value: string; note?: string; level: News['level'] }

export const OVERDUE_LIMIT_MINUTES = 30
export const DISK_ALERT_FREE_SHARE = 0.15

export function duration(seconds: number): string {
  const minutes = Math.floor(seconds / 60)
  if (minutes < 1) return 'under 1 min'
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  if (hours < 48) return minutes % 60 && hours < 24 ? `${hours} h ${minutes % 60} min` : `${hours} h`
  return `${Math.floor(hours / 24)} days`
}

function since(value: string) {
  const then = new Date(value)
  if (then.toDateString() !== new Date().toDateString()) return date(value)
  return new Intl.DateTimeFormat(undefined, { timeStyle: 'short' }).format(then)
}

function daysLeft(days: number) {
  if (days === 0) return 'Ends today'
  return `${formatCount(days)} ${days === 1 ? 'day' : 'days'} left`
}

const freeShare = (current: MailReading) => current.diskTotalBytes && current.diskUsedBytes !== undefined ? 1 - current.diskUsedBytes / current.diskTotalBytes : undefined

const PROBLEMS: Record<MailProblem, (current: MailReading) => News> = {
  silent: (current) => ({ level: 'bad', text: `No numbers since ${since(current.sampledAt)}` }),
  overdue: (current) => ({ level: 'bad', text: `Oldest delivery is ${duration(current.overdueSeconds ?? 0)} late` }),
  disk: (current) => ({ level: 'bad', text: `Disk has ${Math.floor((freeShare(current) ?? 0) * 100)}% free` }),
  backup: (current) => ({ level: 'warn', text: `Last backup was ${duration(current.backupAgeSeconds ?? 0)} ago` }),
  certificate: (current) => ({ level: 'warn', text: `Certificate: ${daysLeft(current.certificateDaysLeft ?? 0).toLowerCase()}` }),
  incomplete: () => ({ level: 'warn', text: 'Some numbers are missing' }),
}
const ORDER = Object.keys(PROBLEMS) as MailProblem[]

export function liveMailNews({ report, failed }: { report: LiveMailReport | null; failed: boolean }): News[] | null {
  if (failed) return [{ level: 'warn', text: 'Could not be checked' }]
  if (!report?.configured) return null
  if (!report.current) return [{ level: 'warn', text: 'Waiting for the first numbers' }]
  const { current } = report
  if (!current.problems.length) return [{ level: 'ok', text: 'Working' }]
  const known = ORDER.filter((problem) => current.problems.includes(problem)).map((problem) => PROBLEMS[problem](current))
  return known.length ? known : [{ level: 'warn', text: 'Needs a look' }]
}

export function mailFacts(current: MailReading | null, deletions: { waiting: number; oldestAgeSeconds?: number }): Fact[] {
  const has = (problem: MailProblem, level: News['level']) => current?.problems.includes(problem) ? level : 'ok'
  const fact = (name: string, value: number | undefined, text: (value: number) => string, level: News['level'] = 'ok'): Fact =>
    ({ name, value: value === undefined ? 'No data' : text(value), level })
  const ago = (seconds: number) => seconds < 60 ? 'Just now' : `${duration(seconds)} ago`
  return [
    fact('Oldest late delivery', current?.overdueSeconds, (seconds) => seconds ? duration(seconds) : 'None', has('overdue', 'bad')),
    fact('Disk free', current ? freeShare(current) : undefined, (share) => `${Math.floor(share * 100)}%`, has('disk', 'bad')),
    fact('Last backup', current?.backupAgeSeconds, ago, has('backup', 'warn')),
    fact('Off-site backup', current?.offsiteBackupAgeSeconds, ago),
    fact('Certificate', current?.certificateDaysLeft, daysLeft, has('certificate', 'warn')),
    { ...fact('Mailboxes to erase', deletions.waiting, formatCount), note: deletions.oldestAgeSeconds === undefined ? undefined : `oldest ${duration(deletions.oldestAgeSeconds)}` },
  ]
}

export function hourlyPoints(hours: MailHour[], count: number, now: number, pick: (hour: MailHour) => number | undefined): Point[] {
  const recorded = new Map(hours.map((hour) => [Date.parse(hour.hour), pick(hour) ?? null]))
  const last = Math.max(Math.floor(now / HOUR) * HOUR, ...recorded.keys())
  return Array.from({ length: count }, (_, index) => {
    const t = last - (count - 1 - index) * HOUR
    return { t, values: [recorded.get(t) ?? null] }
  })
}

export function peaks(points: Point[], size: number): Point[] {
  const shift = new Date(points.at(-1)?.t ?? 0).getTimezoneOffset() * 60_000
  const buckets = new Map<number, number | null>()
  for (const { t, values: [value] } of points) {
    const start = Math.floor((t - shift) / size) * size + shift
    const most = buckets.get(start) ?? null
    buckets.set(start, value === null || most === null ? value ?? most : Math.max(value, most))
  }
  return [...buckets].map(([t, value]) => ({ t, values: [value] }))
}

export function byteScale(most: number) {
  const [size, name] = most >= 4e9 ? [1e9, 'GB'] : [1e6, 'MB']
  const text = (value: number) => `${new Intl.NumberFormat(undefined, { maximumFractionDigits: value < 10 ? 1 : 0 }).format(value)} ${name}`
  return { size, text }
}
