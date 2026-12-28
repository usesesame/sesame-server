import { APIError, mutate, request } from '../lib/api'
import type { Flag } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class FlagsState implements PageState {
  flags = $state.raw<Flag[]>([])
  mailTestRegistration = $state(false)
  staged = $state.raw<{ key: string; value: string } | null>(null)
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    this.staged = null
    this.flags = []
    try {
      const answer = await request<{ flags: Flag[]; mailTestRegistration?: boolean }>('/v1/admin/flags')
      if (turn !== this.#session.turn) return
      this.mailTestRegistration = answer.mailTestRegistration === true
      this.flags = answer.flags
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    }
  }

  leave() {
    this.staged = null
  }

  stage(flag: Flag, current: string, value: string) {
    this.staged = value === current ? null : { key: flag.key, value }
  }

  async applyStaged(flag: Flag) {
    const session = this.#session
    if (session.confirmBusy || !this.staged || this.staged.key !== flag.key) return
    const value = this.staged.value
    session.confirmBusy = true
    try {
      if (this.mailTestRegistration && flag.key === 'registration_mode') {
        await this.#changeMailRegistration(flag, value)
        return
      }
      await this.#save(flag, value)
      session.showNotice('Feature flag updated live.')
    } catch (reason) {
      this.staged = null
      session.showError(reason)
    } finally {
      session.confirmBusy = false
    }
  }

  async set(flag: Flag, select: HTMLSelectElement) {
    const value = select.value
    select.disabled = true
    try {
      await this.#save(flag, value)
      this.#session.showNotice('Feature flag updated live.')
    } catch (reason) {
      select.value = flag.value
      this.#session.showError(reason)
    } finally {
      select.disabled = !this.#session.canEditFlags
    }
  }

  async #save(flag: Flag, value: string) {
    await mutate(`/v1/admin/flags/${flag.key}`, 'PATCH', { value })
    await this.#session.openPage('flags')
  }

  async #changeMailRegistration(flag: Flag, value: string) {
    const session = this.#session
    const turn = session.turn
    let acknowledged = false
    try {
      const result = await mutate<void>('/v1/admin/flags/registration_mode', 'PATCH', { value, mailTestUpdatedAt: flag.updatedAt })
      acknowledged = result === undefined
    } catch (reason) {
      if (reason instanceof APIError && reason.code === 'admin_step_up_cancelled') return
    } finally {
      if (turn === session.turn) this.staged = null
    }
    if (turn !== session.turn) return
    await session.openPage('flags')
    if (session.turn !== turn + 1 || session.error) return
    if (!acknowledged || !this.mailTestRegistration || !this.flags.some(item => item.key === flag.key && item.value === value)) {
      session.showError(new Error('We could not confirm the change. Check the current registration setting.'))
      return
    }
    session.showNotice(value === 'closed' ? 'Mail test registration is paused.' : 'Mail test registration is by invitation only.')
  }
}
