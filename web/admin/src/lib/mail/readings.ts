import { HOUR, localStart, type Point } from '../charts/points'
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

export function moment(value: string) {
  const then = new Date(value)
  if (then.toDateString() !== new Date().toDateString()) return date(value)
  return new Intl.DateTimeFormat(undefined, { timeStyle: 'short' }).format(then)
}

function daysLeft(days: number) {
  if (days === 0) return 'Ends today'
  return `${formatCount(days)} ${days === 1 ? 'day' : 'days'} left`
}

const percentFree = ({ diskTotalBytes: total, diskUsedBytes: used }: MailReading) => total && used !== undefined ? Math.floor(((total - used) * 100) / total) : undefined

const PROBLEMS: Record<MailProblem, (current: MailReading) => News> = {
  silent: (current) => ({ level: 'bad', text: `No numbers since ${moment(current.sampledAt)}` }),
  overdue: (current) => ({ level: 'bad', text: `Deliveries are up to ${duration(current.overdueSeconds ?? 0)} late` }),
  disk: (current) => ({ level: 'bad', text: `Disk has ${percentFree(current) ?? 0}% free` }),
  backup: (current) => ({ level: 'warn', text: `Last backup was ${duration(current.backupAgeSeconds ?? 0)} ago` }),
  certificate: (current) => ({ level: 'warn', text: `Certificate: ${daysLeft(current.certificateDaysLeft ?? 0).toLowerCase()}` }),
  incomplete: () => ({ level: 'warn', text: 'Some numbers are missing' }),
}
const ORDER = Object.keys(PROBLEMS) as MailProblem[]

type LiveMailState = { report: LiveMailReport | null; failed: boolean; changing?: boolean }

export function liveMailNews(live: LiveMailState): News[] | null {
  const readings = readingNews(live)
  if (live.changing) return (readings ?? []).filter((news) => news.level !== 'ok')
  const pause = !live.failed && live.report?.outgoingPause
  if (!pause) return readings
  const others = (readings ?? []).filter((news) => news.level !== 'ok')
  const paused: News = { level: 'warn', text: `Sending is paused until ${moment(pause.endsAt)}` }
  return [...others.filter((news) => news.level === 'bad'), paused, ...others.filter((news) => news.level === 'warn')]
}

function readingNews({ report, failed }: LiveMailState): News[] | null {
  if (failed) return [{ level: 'warn', text: 'Could not be checked' }]
  if (!report?.configured) return null
  if (!report.current) return [{ level: 'warn', text: 'Waiting for the first numbers' }]
  const { current } = report
  if (!current.problems.length) return [{ level: 'ok', text: 'Working' }]
  const known = ORDER.filter((problem) => current.problems.includes(problem)).map((problem) => PROBLEMS[problem](current))
  return known.length ? known : [{ level: 'warn', text: 'Needs a look' }]
}

export function mailFacts(current: MailReading | null, deletions: { waiting: number; oldestAgeSeconds?: number } | null): Fact[] {
  const has = (problem: MailProblem, level: News['level']) => current?.problems.includes(problem) ? level : 'ok'
  const fact = (name: string, value: number | undefined, text: (value: number) => string, level: News['level'] = 'ok'): Fact =>
    ({ name, value: value === undefined ? 'No data' : text(value), level })
  const ago = (seconds: number) => seconds < 60 ? 'Just now' : `${duration(seconds)} ago`
  return [
    fact('Longest delay', current?.overdueSeconds, (seconds) => seconds ? duration(seconds) : 'None', has('overdue', 'bad')),
    fact('Disk free', current ? percentFree(current) : undefined, (percent) => `${percent}%`, has('disk', 'bad')),
    fact('Last backup', current?.backupAgeSeconds, ago, has('backup', 'warn')),
    fact('Off-site backup', current?.offsiteBackupAgeSeconds, ago),
    fact('Certificate', current?.certificateDaysLeft, daysLeft, has('certificate', 'warn')),
    { ...fact('Mailboxes to erase', deletions?.waiting, formatCount), note: deletions?.oldestAgeSeconds === undefined ? undefined : `oldest ${duration(deletions.oldestAgeSeconds)}` },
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
  if (size === HOUR) return points
  const buckets = new Map<number, number | null>()
  for (const { t, values: [value] } of points) {
    const start = localStart(t, size)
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
