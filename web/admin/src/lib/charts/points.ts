import { plural } from '../format'
import type { DailyTotals } from '../types'

export type Point = { t: number; values: (number | null)[]; note?: string }

export const HOUR = 3_600_000
export const DAY = 24 * HOUR
export const WEEK = 7 * DAY

export const dayTime = (day: string) => Date.parse(`${day}T00:00:00Z`)
export const weekStart = (t: number) => Math.floor(t / DAY) * DAY - ((new Date(t).getUTCDay() + 6) % 7) * DAY

export function localStart(t: number, size: number): number {
  const hours = size / HOUR
  const day = new Date(t)
  return day.setHours(size < DAY ? Math.floor(day.getHours() / hours) * hours : 0, 0, 0, 0)
}

export function localNext(t: number, size: number): number {
  const day = new Date(t)
  const moved = Math.abs(size) < DAY ? day.setHours(day.getHours() + size / HOUR) : day.setDate(day.getDate() + size / DAY)
  return localStart(moved, Math.abs(size))
}

export function dailyPoints(days: DailyTotals[], pick: (day: DailyTotals) => (number | undefined)[], now = 0): Point[] {
  const recorded = new Map(days.map((day) => [dayTime(day.day), pick(day).map((value) => value ?? null)]))
  const times = [...recorded.keys()]
  if (!times.length) return []
  const missing = recorded.get(times[0])!.map(() => null)
  const first = Math.min(...times)
  return Array.from({ length: Math.round((Math.max(...times, Math.floor(now / DAY) * DAY - DAY) - first) / DAY) + 1 }, (_, index) => {
    const t = first + index * DAY
    return { t, values: recorded.get(t) ?? missing }
  })
}

export function weeklySums(points: Point[], now: number): Point[] {
  const weeks = new Map<number, { sum: number; days: number; missing: number }>()
  for (const point of points) {
    const start = weekStart(point.t)
    const week = weeks.get(start) ?? { sum: 0, days: 0, missing: 0 }
    if (point.values[0] !== null) weeks.set(start, { ...week, sum: week.sum + point.values[0], days: week.days + 1 })
    else weeks.set(start, { ...week, missing: week.missing + 1 })
  }
  return [...weeks].map(([t, { sum, days, missing }]) => {
    if (days === 0) return { t, values: [null] }
    if (days === 7) return { t, values: [sum] }
    return { t, values: [sum], note: t === weekStart(now) ? `so far${missing ? `, ${plural(missing, 'day', 'days')} missing` : ''}` : `${days} of 7 days recorded` }
  })
}

export function periodStart(points: Point[], days: number): { from: number; whole: boolean } {
  const first = points[0]?.t ?? 0
  const last = points.at(-1)?.t ?? 0
  const wanted = days < 60 ? last - (days - 1) * DAY : weekStart(last) - (days / 7 - 1) * WEEK
  return { from: Math.max(first, wanted), whole: first <= wanted }
}

export function sumBetween(points: Point[], start: number, end: number): number | null {
  const inside = points.filter((point) => point.t >= start && point.t < end)
  if (inside.length < Math.round((end - start) / DAY) || inside.some((point) => point.values[0] === null)) return null
  return inside.reduce((sum, point) => sum + point.values[0]!, 0)
}

export function recordedSum(points: Point[], start: number): { sum: number | null; missing: number } {
  const inside = points.filter((point) => point.t >= start)
  const values = inside.flatMap((point) => point.values[0] ?? [])
  return { sum: values.length ? values.reduce((sum, value) => sum + value, 0) : null, missing: inside.length - values.length }
}

const zone = (local: boolean) => ({ timeZone: local ? undefined : 'UTC' })
export const shortDay = (t: number, local = false) => new Intl.DateTimeFormat(undefined, { ...zone(local), day: 'numeric', month: 'short' }).format(t)
export const longDay = (t: number, local = false) => new Intl.DateTimeFormat(undefined, { ...zone(local), weekday: 'short', day: 'numeric', month: 'short' }).format(t)
export const clock = (t: number) => new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' }).format(t)

export function axisTop(value: number): number {
  const part = Math.max(1, value / 4)
  const size = 10 ** Math.floor(Math.log10(part))
  return ([1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find((step) => step * size >= part && Number.isInteger(step * size)) ?? 10) * size * 4
}
