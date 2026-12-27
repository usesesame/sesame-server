import { APIError, request } from '../lib/api'
import { loadHealth } from '../lib/system/health'
import type { OperationalSnapshot, SystemMailConfig } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

function accessDenied(reason: unknown) {
  return reason instanceof APIError && (reason.status === 401 || reason.status === 403 || reason.code === 'session_changed')
}

export class SystemState implements PageState {
  snapshot = $state.raw<OperationalSnapshot | null>(null)
  mail = $state.raw<SystemMailConfig | null | undefined>()
  failure = $state<'' | 'unavailable' | 'unauthorized'>('')
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  enter(turn: number) {
    this.snapshot = null
    return this.#load(turn)
  }

  refresh() {
    return this.#load(this.#session.nextTurn())
  }

  async #load(turn: number) {
    this.failure = ''
    if (!this.snapshot) this.mail = undefined
    void this.#loadMail(turn)
    try {
      const health = await loadHealth()
      if (turn === this.#session.turn && !this.failure) this.snapshot = health
    } catch (reason) {
      if (turn !== this.#session.turn || this.failure) return
      this.snapshot = null
      this.mail = null
      this.failure = accessDenied(reason) ? 'unauthorized' : 'unavailable'
    }
  }

  async #loadMail(turn: number) {
    try {
      const mail = await request<SystemMailConfig>('/v1/admin/system/config')
      if (turn === this.#session.turn && !this.failure) this.mail = mail
    } catch (reason) {
      if (turn !== this.#session.turn) return
      this.mail = null
      if (accessDenied(reason)) {
        this.snapshot = null
        this.failure = 'unauthorized'
      }
    }
  }
}
