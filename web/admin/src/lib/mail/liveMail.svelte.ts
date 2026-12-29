import { request } from '../api'
import type { LiveMailReport } from '../types'
import { runningPause, wakeAtNextEnd } from './ending'

const EVERY = 30_000

function silent(report: LiveMailReport): LiveMailReport {
  if (!report.configured || !report.current) return report
  return { ...report, current: { sampledAt: report.current.sampledAt, freshForMs: 0, problems: ['silent'] } }
}

export class LiveMail {
  report = $state.raw<LiveMailReport | null>(null)
  failed = $state(false)
  changing = $state(false)
  #turn = 0
  #timer: ReturnType<typeof setTimeout> | undefined
  #expiry: ReturnType<typeof setTimeout> | undefined
  #stopPauseClock: (() => void) | undefined
  readonly #onChange: () => void

  constructor(onChange = () => {}) {
    this.#onChange = onChange
  }

  get known() {
    return !!this.report || this.failed
  }

  check = async () => {
    this.#rest()
    const turn = ++this.#turn
    const asked = performance.now()
    const answer = await request<LiveMailReport>('/v1/admin/mail/health').catch(() => null)
    if (turn !== this.#turn) return
    clearTimeout(this.#expiry)
    const fresh = answer?.configured && answer.current?.freshForMs
    const left = fresh ? asked + fresh - performance.now() : EVERY
    this.failed = !answer
    this.changing = false
    if (answer) {
      const now = Date.now()
      const outgoingPause = runningPause(answer.outgoingPause, now)
      this.report = { ...(left > 0 ? answer : silent(answer)), outgoingPause }
      this.#stopPauseClock?.()
      this.#stopPauseClock = wakeAtNextEnd([outgoingPause?.endsAt], now, this.#endPause)
    }
    this.#onChange()
    if (fresh && left > 0) this.#expiry = setTimeout(this.#expire, left)
    this.#timer = setTimeout(this.#again, Math.min(EVERY, Math.max(0, left) + 250))
  }

  checkAfterChange() {
    this.changing = true
    return this.check()
  }

  stop() {
    this.#rest()
    this.#stopPauseClock?.()
    clearTimeout(this.#expiry)
    this.#turn++
    this.report = null
    this.failed = false
    this.changing = false
  }

  #expire = () => {
    if (this.report) this.report = silent(this.report)
  }

  #endPause = (now: number) => {
    if (this.report) this.report = { ...this.report, outgoingPause: runningPause(this.report.outgoingPause, now) }
    this.#onChange()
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
