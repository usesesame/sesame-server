import { request } from '../api'
import type { LiveMailReport } from '../types'

const EVERY = 30_000

export class LiveMail {
  report = $state.raw<LiveMailReport | null>(null)
  failed = $state(false)
  #turn = 0
  #timer: ReturnType<typeof setTimeout> | undefined
  #expiry: ReturnType<typeof setTimeout> | undefined

  get known() {
    return !!this.report || this.failed
  }

  check = async () => {
    this.#rest()
    const turn = ++this.#turn
    const asked = performance.now()
    const answer = await request<LiveMailReport>('/v1/admin/mail/health').catch(() => null)
    if (turn !== this.#turn) return
    this.failed = !answer
    if (answer) this.report = answer
    clearTimeout(this.#expiry)
    const fresh = answer?.configured && answer.current?.freshForMs
    const left = fresh ? asked + fresh - performance.now() : EVERY
    if (fresh) this.#expiry = setTimeout(this.#expire, Math.max(0, left))
    this.#timer = setTimeout(this.#again, Math.min(EVERY, Math.max(0, left) + 250))
  }

  stop() {
    this.#rest()
    clearTimeout(this.#expiry)
    this.#turn++
    this.report = null
    this.failed = false
  }

  #expire = () => {
    if (!this.report?.configured || !this.report.current) return
    this.report = { ...this.report, current: { sampledAt: this.report.current.sampledAt, freshForMs: 0, problems: ['silent'] } }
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
