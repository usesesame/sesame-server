import { mutate, request } from '../lib/api'
import { LiveMail } from '../lib/mail/liveMail.svelte'
import type { HeldBackPerson } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

type HeldBack = { people: HeldBackPerson[]; more: boolean }

export class MailState implements PageState {
  readonly live = new LiveMail()
  held = $state.raw<HeldBack | null>(null)
  heldFailed = $state(false)
  heldLoading = $state(false)
  hours = $state(1)

  readonly #session: SessionState
  #turn = 0
  #page = 1

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter() {
    await Promise.all([this.live.check(), this.loadHeld()])
  }

  leave() {
    this.live.stop()
    this.#turn++
    this.held = null
    this.heldLoading = false
    this.heldFailed = false
  }

  loadHeld = async () => {
    if (!this.#session.canUsers) return
    const turn = ++this.#turn
    const answer = await request<HeldBack>('/v1/admin/mail/people').catch(() => null)
    if (turn !== this.#turn) return
    this.held = answer
    this.heldFailed = !answer
    this.heldLoading = false
    this.#page = 1
  }

  loadMoreHeld = async () => {
    if (!this.held?.more || this.heldLoading) return
    const turn = this.#turn
    this.heldLoading = true
    const answer = await request<HeldBack>(`/v1/admin/mail/people?page=${this.#page + 1}`).catch((reason) => {
      if (turn === this.#turn) this.#session.showError(reason)
      return null
    })
    if (turn !== this.#turn) return
    this.heldLoading = false
    if (!answer) return
    this.#page++
    const known = new Set(this.held.people.map((person) => person.accountId))
    this.held = { people: [...this.held.people, ...answer.people.filter((person) => !known.has(person.accountId))], more: answer.more }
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
      if (session.page === 'mail') await this.live.check()
    }
  }
}
