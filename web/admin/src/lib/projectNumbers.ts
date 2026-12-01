import type { DailyTotals } from './types'

export type WeekTotal = { start: string; accounts: number; newAccounts: number; desktopsActive7d: number; days: number }

export function weekStart(day: string): string {
  const date = new Date(`${day}T00:00:00Z`)
  const back = (date.getUTCDay() + 6) % 7
  date.setUTCDate(date.getUTCDate() - back)
  return date.toISOString().slice(0, 10)
}

export function weeklyTotals(days: DailyTotals[]): WeekTotal[] {
  const weeks = new Map<string, WeekTotal>()
  for (const day of [...days].sort((left, right) => left.day.localeCompare(right.day))) {
    const start = weekStart(day.day)
    const week = weeks.get(start) ?? { start, accounts: 0, newAccounts: 0, desktopsActive7d: 0, days: 0 }
    week.accounts = day.accounts
    week.desktopsActive7d = day.desktopsActive7d
    week.newAccounts += day.newAccounts
    week.days += 1
    weeks.set(start, week)
  }
  return [...weeks.values()]
}

export function niceCeiling(value: number): number {
  if (value <= 4) return 4
  const magnitude = 10 ** Math.floor(Math.log10(value))
  for (const step of [1, 2, 3, 4, 6, 8, 10]) {
    if (step * magnitude >= value) return step * magnitude
  }
  return 10 * magnitude
}

const PLATFORM_NAMES: Record<string, string> = { linux: 'Linux', windows: 'Windows', macos: 'macOS' }

export function desktopLabel(name: string, kind: 'platform' | 'version'): string {
  if (!name) return 'Unknown'
  if (name === 'other') return 'Other'
  return kind === 'platform' ? PLATFORM_NAMES[name] ?? name : name
}

export function weeksBetween(from: string, to: string): number {
  return Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / (7 * 86400000))
}

export function weekNote(week: WeekTotal, today: string): string {
  if (week.days >= 7) return ''
  if (week.start === weekStart(today)) return ' so far'
  return week.days === 1 ? ', 1 of 7 days recorded' : `, ${week.days} of 7 days recorded`
}
