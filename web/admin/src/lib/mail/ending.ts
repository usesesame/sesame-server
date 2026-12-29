import type { HeldBackPerson, OutgoingPause, Sending, User } from '../types'

const LONGEST_WAIT = 2 ** 31 - 1
export const RECHECK = 30_000

function over(end: string | undefined, now: number): boolean {
  return !!end && Date.parse(end) <= now
}

export function wakeAtNextEnd(ends: (string | undefined)[], now: number, wake: (now: number) => void, afterEnd = Infinity) {
  const waits = ends.map((end) => end ? Date.parse(end) : NaN).filter(Number.isFinite).map((end) => end > now ? Math.max(0, end - Date.now()) : afterEnd)
  const next = Math.min(...waits)
  if (!Number.isFinite(next)) return
  const timer = setTimeout(() => wake(Date.now()), Math.min(next, LONGEST_WAIT))
  return () => clearTimeout(timer)
}

export function runningPause(pause: OutgoingPause | null | undefined, now: number) {
  return pause && over(pause.endsAt, now) ? null : pause
}

function sendingNow(sending: Sending, now: number): Sending {
  return over(sending.endsAt, now) ? { usual: sending.usual, limit: sending.usual, sent: sending.sent } : sending
}

export function withLimitOfNow(user: User, now: number): User {
  const { mailbox } = user
  return mailbox?.sending ? { ...user, mailbox: { ...mailbox, sending: sendingNow(mailbox.sending, now) } } : user
}

export function heldBackNow(people: HeldBackPerson[], now: number): HeldBackPerson[] {
  return people.filter((person) => person.paused || !over(person.limitUntil, now))
}
