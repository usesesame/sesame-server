import { request } from '../lib/api'
import { LiveMail } from '../lib/mail/liveMail.svelte'
import { loadHealth } from '../lib/system/health'
import type { OperationalSnapshot, Overview, ProjectNumbers } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class OverviewState implements PageState {
  overview = $state.raw<Overview | null>(null)
  numbers = $state.raw<ProjectNumbers | null>(null)
  numbersUnavailable = $state(false)
  loading = $state(false)
  health = $state.raw<OperationalSnapshot | null>(null)
  healthFailed = $state(false)
  readonly mail = new LiveMail()
  readonly #session: SessionState
  #healthTurn = 0

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    this.loading = true
    this.overview = null
    this.numbers = null
    this.numbersUnavailable = false
    this.health = null
    this.healthFailed = false
    if (this.#session.canSystem) void this.checkHealth()
    if (this.#session.canMail) void this.mail.check()
    try {
      const answer = await request<{ overview: Overview; numbers?: ProjectNumbers; numbersUnavailable?: boolean }>('/v1/admin/overview')
      if (turn !== this.#session.turn) return
      this.overview = answer.overview
      this.numbers = answer.numbers ?? null
      this.numbersUnavailable = answer.numbersUnavailable === true
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    } finally {
      if (turn === this.#session.turn) this.loading = false
    }
  }

  async checkHealth() {
    const turn = ++this.#healthTurn
    this.healthFailed = false
    const answer = await loadHealth().catch(() => null)
    if (turn !== this.#healthTurn) return
    this.health = answer
    this.healthFailed = !answer
  }

  leave() {
    this.#healthTurn++
    this.mail.stop()
    this.health = null
  }
}
