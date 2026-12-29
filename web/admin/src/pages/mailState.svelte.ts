import { mutate, request } from '../lib/api'
import { Attempt, wasStopped } from '../lib/attempt'
import { RECHECK, heldBackNow, wakeAtNextEnd } from '../lib/mail/ending'
import { LiveMail } from '../lib/mail/liveMail.svelte'
import type { HeldBackPerson } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

type HeldBack = { people: HeldBackPerson[]; next?: string }

const UNKNOWN = 'Mail could not be checked while you were confirming, so nothing was done.'
const PEOPLE = '/v1/admin/mail/people'

function nextPeople(next: string) {
  return request<HeldBack>(`${PEOPLE}?after=${encodeURIComponent(next)}`)
}

function joined(held: HeldBack, more: HeldBack): HeldBack {
  const known = new Set(held.people.map((person) => person.accountId))
  return { people: [...held.people, ...more.people.filter((person) => !known.has(person.accountId))], next: more.next }
}

async function readPeople(atLeast: number) {
  let held = await request<HeldBack>(PEOPLE)
  while (held.next && held.people.length < atLeast) held = joined(held, await nextPeople(held.next))
  return held
}

export class MailState implements PageState {
  readonly live = new LiveMail(() => this.#comparePause())
  held = $state.raw<HeldBack | null>(null)
  heldFailed = $state(false)
  heldLoading = $state(false)
  hours = $state(1)

  readonly #session: SessionState
  #turn = 0
  #reading: Promise<void> = Promise.resolve()
  #stopClock: (() => void) | undefined
  #attempt: Attempt | undefined
  #seenPause = ''

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter() {
    await Promise.all([this.live.check(), this.loadHeld()])
  }

  leave() {
    this.live.stop()
    this.#attempt?.stop()
    this.#stopClock?.()
    this.#turn++
    this.#reading = Promise.resolve()
    this.held = null
    this.heldLoading = false
    this.heldFailed = false
  }

  loadHeld = () => this.#inTurn(async (current) => {
    if (!this.#session.canUsers) return
    const answer = await readPeople(0).catch(() => null)
    if (!current()) return
    this.heldFailed = !answer
    this.#show(answer)
  })

  loadMoreHeld = async () => {
    if (!this.held?.next || this.heldLoading) return
    this.heldLoading = true
    await this.#inTurn(async (current) => {
      const answer = this.held?.next ? await nextPeople(this.held.next).catch((reason) => {
        if (current()) this.#session.showError(reason)
        return null
      }) : null
      if (!current()) return
      this.heldLoading = false
      if (answer && this.held) this.#show(joined(this.held, answer))
    })
  }

  #inTurn(read: (current: () => boolean) => Promise<void>) {
    const turn = this.#turn
    const current = () => turn === this.#turn
    this.#reading = this.#reading.then(() => current() ? read(current) : undefined)
    return this.#reading
  }

  #show(held: HeldBack | null, now = Date.now()) {
    this.held = held && { ...held, people: heldBackNow(held.people, now) }
    this.#stopClock?.()
    this.#stopClock = this.held ? wakeAtNextEnd(this.held.people.map((person) => person.paused ? person.pausedUntil : person.limitUntil), now, (time) => void this.#dropEnded(time), RECHECK) : undefined
  }

  #dropEnded(now: number) {
    const count = () => this.held?.people.length ?? 0
    const before = count()
    this.#show(this.held, now)
    const ended = before - count()
    return this.#inTurn(async (current) => {
      const answer = await readPeople(count() + ended).catch(() => null)
      if (current()) this.#show(answer ?? this.held)
    })
  }

  ask(confirmation: 'mail-pause' | 'mail-resume') {
    this.hours = 1
    this.#session.pending = confirmation
  }

  #comparePause() {
    const pause = this.live.report?.outgoingPause
    const seen = this.live.failed ? 'failed' : pause ? `${pause.startedAt} ${pause.endsAt}` : String(pause)
    if (seen === this.#seenPause) return
    this.#seenPause = seen
    this.#attempt?.stop(this.live.failed ? UNKNOWN : undefined)
    if (this.#session.pending === 'mail-pause' || this.#session.pending === 'mail-resume') this.#session.pending = ''
  }

  pause() {
    return this.#change('POST', { hours: this.hours }, 'Mail to outside addresses is paused for everyone.')
  }

  resume() {
    return this.#change('DELETE', undefined, 'Mail to outside addresses goes out again.')
  }

  async #change(method: 'POST' | 'DELETE', body: unknown, done: string) {
    const session = this.#session
    if (session.confirmBusy) return
    session.confirmBusy = true
    const end = this.live.report?.outgoingPause?.endsAt
    const attempt = new Attempt(end ? Date.parse(end) : Infinity)
    this.#attempt = attempt
    try {
      await mutate('/v1/admin/mail/outgoing-pause', method, body, attempt.guard)
      session.pending = ''
      session.showNotice(done)
    } catch (reason) {
      if (!wasStopped(reason)) session.showError(reason)
      else if (session.page === 'mail') session.showError(new Error(attempt.why))
    } finally {
      session.confirmBusy = false
      if (session.page === 'mail') await this.live.checkAfterChange()
    }
  }
}
