import { APIError, type MutationGuard } from './api'

export class Attempt {
  readonly #control = new AbortController()
  readonly guard: MutationGuard = { active: () => !this.#control.signal.aborted, deadline: Infinity, signal: this.#control.signal }
  readonly subject: string

  constructor(subject = '') {
    this.subject = subject
  }

  stop() {
    this.#control.abort()
  }
}

export function wasStopped(reason: unknown) {
  return reason instanceof APIError && reason.code === 'request_cancelled'
}

export const CHANGED_MEANWHILE = new Error('This changed while you were confirming, so nothing was done. Check it and try again.')
