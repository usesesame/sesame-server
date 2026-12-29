import type { HeldBackPerson, OutgoingPause, User } from '../types'

const LONGEST_WAIT = 2 ** 31 - 1
export const RECHECK = 30_000

export function over(end: string | undefined, now: number): boolean {
  return !!end && Date.parse(end) <= now
}

export function wakeAtNextEnd(ends: (string | undefined)[], now: number, wake: (now: number) => void, afterEnd = Infinity) {
  const times = ends.map((end) => end ? Date.parse(end) : NaN).filter(Number.isFinite)
  const next = Math.min(...times.map((end) => end > now ? end : Date.now() + afterEnd))
  if (!Number.isFinite(next)) return
  const wait = Math.max(0, next - Date.now())
  const timer = setTimeout(() => wake(wait > LONGEST_WAIT ? Date.now() : Math.max(next, Date.now())), Math.min(wait, LONGEST_WAIT))
  return () => clearTimeout(timer)
}

export function runningPause(pause: OutgoingPause | null | undefined, now: number) {
  return pause && over(pause.endsAt, now) ? null : pause
}

export function limitIsOver({ mailbox }: User, now: number) {
  return over(mailbox?.sending?.endsAt, now)
}

export function withoutLimit(user: User): User {
  return user.mailbox ? { ...user, mailbox: { ...user.mailbox, sending: undefined } } : user
}

export const END_OF = {
  'mail-limit': ({ mailbox }: User) => mailbox?.sending?.endsAt,
  'mail-outbound': ({ mailbox }: User) => mailbox?.outboundEnabled ? undefined : mailbox?.outboundPausedUntil,
  suspend: ({ suspendedAt, suspendedUntil }: User) => suspendedAt ? suspendedUntil : undefined,
}

export function endsOf(user: User) {
  return Object.values(END_OF).map((endOf) => endOf(user))
}

export function heldBackNow(people: HeldBackPerson[], now: number): HeldBackPerson[] {
  return people.filter((person) => person.paused || !over(person.limitUntil, now))
}
