import { request } from '../api'
import type { LiveMailReport } from '../types'

const EVERY = 30_000

export class LiveMail {
  report = $state.raw<LiveMailReport | null>(null)
  failed = $state(false)
  #turn = 0
  #timer: ReturnType<typeof setTimeout> | undefined

  get known() {
    return !!this.report || this.failed
  }

  check = async () => {
    this.#rest()
    const turn = ++this.#turn
    const answer = await request<LiveMailReport>('/v1/admin/mail/health').catch(() => null)
    if (turn !== this.#turn) return
    this.failed = !answer
    if (answer) this.report = answer
    const left = answer?.configured ? answer.current?.freshForMs : undefined
    this.#timer = setTimeout(this.#again, left ? Math.min(EVERY, left + 250) : EVERY)
  }

  stop() {
    this.#rest()
    this.#turn++
    this.report = null
    this.failed = false
  }

  #again = () => {
    if (document.hidden) document.addEventListener('visibilitychange', this.#again, { once: true })
    else void this.check()
  }

  #rest() {
    clearTimeout(this.#timer)
    document.removeEventListener('visibilitychange', this.#again)
  }
}
