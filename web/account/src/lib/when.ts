type WhenOptions = { now?: Date; withTime?: boolean; dayOnly?: boolean; locale?: string; timeZone?: string }

const DAY = 86_400_000

export function when(iso: string | undefined, { now = new Date(), withTime = false, dayOnly = false, locale, timeZone }: WhenOptions = {}): string {
  const date = new Date(iso ?? '')
  if (Number.isNaN(date.getTime())) return 'at an unknown time'
  const day = (value: Date) => new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(value)
  const time = new Intl.DateTimeFormat(locale, { timeZone, hour: '2-digit', minute: '2-digit' }).format(date)
  const daysAgo = Math.round((Date.parse(day(now)) - Date.parse(day(date))) / DAY)
  if (daysAgo === 0) return dayOnly ? 'today' : `today at ${time}`
  if (daysAgo === 1) return dayOnly ? 'yesterday' : `yesterday at ${time}`
  const sameYear = day(date).slice(0, 4) === day(now).slice(0, 4)
  const written = new Intl.DateTimeFormat(locale, { timeZone, day: 'numeric', month: 'short', ...(sameYear ? {} : { year: 'numeric' }) }).format(date)
  return withTime ? `${written} at ${time}` : written
}

export function whenLastSeen(iso: string | undefined, options: WhenOptions = {}): string {
  return when(iso, { ...options, dayOnly: true, timeZone: 'UTC' })
}

export function sentenceCase(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1)
}
