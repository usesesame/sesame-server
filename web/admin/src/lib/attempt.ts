import { APIError, type MutationGuard } from './api'

const CHANGED = 'This changed while you were confirming, so nothing was done. Check it and try again.'

export class Attempt {
  readonly #control = new AbortController()
  readonly guard: MutationGuard
  readonly subject: string
  why = CHANGED

  constructor(deadline = Infinity, subject = '') {
    this.guard = { active: () => !this.#control.signal.aborted, deadline, signal: this.#control.signal }
    this.subject = subject
  }

  stop(why = CHANGED) {
    if (this.#control.signal.aborted) return
    this.why = why
    this.#control.abort()
  }
}

export function wasStopped(reason: unknown) {
  return reason instanceof APIError && (reason.code === 'request_cancelled' || reason.code === 'request_expired')
}
