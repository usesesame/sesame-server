import { request } from '../lib/api'
import type { Overview, ProjectNumbers } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class OverviewState implements PageState {
  overview = $state.raw<Overview | null>(null)
  numbers = $state.raw<ProjectNumbers | null>(null)
  numbersUnavailable = $state(false)
  loading = $state(false)
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    this.loading = true
    this.overview = null
    this.numbers = null
    this.numbersUnavailable = false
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
}
