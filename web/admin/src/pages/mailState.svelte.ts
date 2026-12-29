import { mutate, request } from '../lib/api'
import { RECHECK, heldBackNow, wakeAtNextEnd } from '../lib/mail/ending'
import { LiveMail } from '../lib/mail/liveMail.svelte'
import type { HeldBackPerson } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

type HeldBack = { people: HeldBackPerson[]; next?: string }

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
  readonly live = new LiveMail()
  held = $state.raw<HeldBack | null>(null)
  heldFailed = $state(false)
  heldLoading = $state(false)
  hours = $state(1)

  readonly #session: SessionState
  #turn = 0
  #stopClock: (() => void) | undefined

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter() {
    await Promise.all([this.live.check(), this.loadHeld()])
  }

  leave() {
    this.live.stop()
    this.#stopClock?.()
    this.#turn++
    this.held = null
    this.heldLoading = false
    this.heldFailed = false
  }

  loadHeld = async () => {
    if (!this.#session.canUsers) return
    const turn = ++this.#turn
    const answer = await readPeople(0).catch(() => null)
    if (turn !== this.#turn) return
    this.heldFailed = !answer
    this.#show(answer)
  }

  loadMoreHeld = async () => {
    if (!this.held?.next || this.heldLoading) return
    const turn = this.#turn
    this.heldLoading = true
    const answer = await nextPeople(this.held.next).catch((reason) => {
      if (turn === this.#turn) this.#session.showError(reason)
      return null
    })
    if (turn !== this.#turn) return
    this.#show(answer ? joined(this.held, answer) : this.held)
  }

  #show(held: HeldBack | null) {
    this.held = held
    this.heldLoading = false
    this.#stopClock?.()
    this.#stopClock = held ? wakeAtNextEnd(held.people.map((person) => person.paused ? person.pausedUntil : person.limitUntil), Date.now(), (now) => void this.#dropEnded(now), RECHECK) : undefined
  }

  async #dropEnded(now: number) {
    if (!this.held) return
    const wanted = this.held.people.length + (this.heldLoading ? 1 : 0)
    const kept = { ...this.held, people: heldBackNow(this.held.people, now) }
    this.held = kept
    const turn = ++this.#turn
    const answer = await readPeople(wanted).catch(() => null)
    if (turn === this.#turn) this.#show(answer ?? kept)
  }

  ask(confirmation: 'mail-pause' | 'mail-resume') {
    this.hours = 1
    this.#session.pending = confirmation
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
    try {
      await mutate('/v1/admin/mail/outgoing-pause', method, body)
      session.pending = ''
      session.showNotice(done)
    } catch (reason) {
      session.showError(reason)
    } finally {
      session.confirmBusy = false
      if (session.page === 'mail') await this.live.checkAfterChange()
    }
  }
}
