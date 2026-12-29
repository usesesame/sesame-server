import { writable } from 'svelte/store'
import { APIError, mutate, request } from '../../lib/api'
import { Attempt, wasStopped } from '../../lib/attempt'
import { END_OF, over } from '../../lib/mail/ending'
import type { InviteCreation, SendingLimit, User } from '../../lib/types'
import { REASON_WITHHELD, type Measure } from '../../lib/withheld'
import type { PageState, SessionState } from '../../session/session.svelte'
import { refundSentence, type RefundAction, type RefundAnswer, type RefundPreview } from './refund'

type ConfirmationForm = { reason: string; source: string; details: string; restrictionEnd: string; warnReason: string; licenceEnd: string; refundReason: string; refundAction: '' | RefundAction; limitHour: number | null; limitDay: number | null; limitDays: number }

function emptyForm(): ConfirmationForm {
  return { reason: '', source: 'own_initiative', details: '', restrictionEnd: '', warnReason: '', licenceEnd: '', refundReason: '', refundAction: '', limitHour: null, limitDay: null, limitDays: 7 }
}

type Subject = keyof typeof END_OF

const STATE_OF: Record<Subject, (user: User) => unknown> = {
  'mail-limit': ({ mailbox }) => [mailbox?.sending?.usual, mailbox?.sending?.limit, mailbox?.sending?.endsAt],
  'mail-outbound': ({ mailbox }) => [mailbox?.outboundEnabled, mailbox?.outboundPausedReason, mailbox?.outboundPausedAt, mailbox?.outboundPausedUntil],
  suspend: ({ suspendedAt, suspendedReason, suspendedUntil }) => [suspendedAt, suspendedReason, suspendedUntil],
}
const QUESTIONS_ABOUT: Record<Subject, string[]> = {
  'mail-limit': ['user-limit-mail', 'user-usual-limit'],
  'mail-outbound': ['user-pause-mail', 'user-resume-mail', 'extend-mail-outbound'],
  suspend: ['user-suspend', 'extend-suspend'],
}
const SUBJECTS = Object.keys(STATE_OF) as Subject[]
const ALSO_AFTER_THE_END = 'user-resume-mail'
const LEFT = 'You left this account before confirming, so nothing was done.'
const CHANGED = 'User account updated and the action was audited.'
const UNREAD = 'The account could not be loaded again, so it was closed. Open it to see how it is now.'

type Visit = { readonly id: string }

export class AccountsState implements PageState {
  query = $state('')
  lookup = $state<'idle' | 'loading' | 'done' | 'failed'>('idle')
  users = $state.raw<User[]>([])
  selected = $state.raw<User | null>(null)
  form = $state(emptyForm())
  refundPreview = $state.raw<RefundPreview | null>(null)
  refundPreviewError = $state('')
  billingRefresh = $state(0)
  readonly inviteCreation = writable<InviteCreation>({ pending: false })

  readonly #session: SessionState
  #turn = 0
  #attempt: Attempt | undefined
  #opening: Visit | null = null
  #onScreen: Visit | null = null
  #opens = 0
  #asked = 0
  readonly #newest = new Map<string, number>()
  #readAt = 0

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter() {
    this.#close()
    this.#turn++
    this.users = []
    this.query = ''
    this.lookup = 'idle'
  }

  leave() {
    this.#close()
  }

  #close() {
    this.#attempt?.stop(LEFT)
    this.#forget()
    this.#clearForm()
  }

  #forget() {
    this.selected = null
    this.#opening = null
    this.#onScreen = null
  }

  #clearForm() {
    this.form = emptyForm()
    this.refundPreview = null
    this.refundPreviewError = ''
  }

  cancel() {
    this.#session.pending = ''
    this.#clearForm()
  }

  ask(confirmation: string) {
    this.cancel()
    this.#session.pending = confirmation
  }

  closeDetails() {
    this.#forget()
    this.#drop()
  }

  #closeVisit(visit: Visit) {
    if (this.#opening === visit) this.#opening = null
    if (this.#onScreen !== visit) return false
    this.#onScreen = null
    this.selected = null
    this.#drop()
    return true
  }

  #drop(subject?: Subject) {
    if (!subject) this.#attempt?.stop(LEFT)
    else if (this.#attempt?.subject === subject) this.#attempt.stop()
    if (!subject || QUESTIONS_ABOUT[subject].includes(this.#session.pending)) this.cancel()
  }

  #show(user: User) {
    const before = this.selected
    if (before?.id !== user.id) this.#drop()
    else for (const subject of SUBJECTS) if (JSON.stringify(STATE_OF[subject](before)) !== JSON.stringify(STATE_OF[subject](user))) this.#drop(subject)
    this.selected = user
  }

  async #read(visit: Visit, readAt = Date.now()) {
    const turn = this.#turn
    const asked = ++this.#asked
    const { user } = await request<{ user: User }>(`/v1/admin/users/${visit.id}`)
    if (asked < (this.#newest.get(visit.id) ?? 0)) return
    this.#newest.set(visit.id, asked)
    if (turn === this.#turn) this.users = this.users.map((row) => row.id === visit.id ? user : row)
    if (visit !== this.#opening && visit !== this.#onScreen) return
    this.#show(user)
    this.#onScreen = visit
    this.#readAt = readAt
  }

  async #readAfter(visit: Visit, done: string) {
    this.#session.showNotice(done)
    try {
      await this.#read(visit)
    } catch {
      if (this.#closeVisit(visit)) this.#session.showError(new Error(`${done} ${UNREAD}`))
    }
  }

  #deadline(user: User, action: string) {
    const end = Date.parse(END_OF[action.split('/')[0] as Subject]?.(user) ?? '')
    return end > this.#readAt ? end : Infinity
  }

  async find() {
    const term = this.query.trim()
    if (!term) return
    const turn = ++this.#turn
    this.users = []
    this.closeDetails()
    this.#session.error = ''
    this.lookup = 'loading'
    try {
      const { users } = await request<{ users: User[] }>(`/v1/admin/users?query=${encodeURIComponent(term)}`)
      if (turn !== this.#turn) return
      this.users = users
      this.lookup = 'done'
      if (this.users.length === 1) await this.open(this.users[0].id)
    } catch (reason) {
      if (turn !== this.#turn) return
      this.lookup = 'failed'
      this.#session.showError(reason)
    }
  }

  async show(id: string) {
    await this.#session.openPage('users')
    if (this.#session.page === 'users') await this.open(id)
  }

  async open(id: string) {
    if (this.selected?.id !== id) this.#drop()
    const visit = [this.#opening, this.#onScreen].find((known) => known?.id === id) ?? { id }
    this.#opening = visit
    const open = ++this.#opens
    try {
      await this.#read(visit)
    } catch (reason) {
      if (open === this.#opens && visit === this.#opening) this.#session.showError(reason)
    }
  }

  async recheck(now: number) {
    if (!this.selected || !this.#onScreen) return
    if (this.#attempt && this.#attempt.guard.deadline <= now) this.#attempt.stop()
    for (const subject of SUBJECTS) {
      if (over(END_OF[subject](this.selected), now) && QUESTIONS_ABOUT[subject].includes(this.#session.pending) && this.#session.pending !== ALSO_AFTER_THE_END) this.cancel()
    }
    await this.#read(this.#onScreen, now).catch(() => undefined)
  }

  async change(action: string, method: 'POST' | 'DELETE', body?: unknown, settle = () => {}) {
    const session = this.#session
    const visit = this.#onScreen
    if (!this.selected || !visit || session.busy) return
    session.busy = true
    const attempt = new Attempt(this.#deadline(this.selected, action), action.split('/')[0])
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${visit.id}/${action}`, method, body, attempt.guard)
      settle()
      await this.#readAfter(visit, CHANGED)
    } catch (reason) {
      if (this.#refused(reason, attempt)) settle()
    } finally {
      session.busy = false
    }
  }

  #refused(reason: unknown, attempt: Attempt) {
    const stopped = wasStopped(reason)
    if (!stopped) this.#session.showError(reason)
    else if (this.#session.page === 'users') this.#session.showError(new Error(attempt.why))
    return stopped
  }

  async confirm(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    const session = this.#session
    if (session.busy || session.confirmBusy) return
    const question = session.pending
    session.confirmBusy = true
    await this.change(action, method, body, () => {
      if (session.pending === question) this.cancel()
    })
    session.confirmBusy = false
  }

  restrict(measure: Measure) {
    return this.confirm(measure, 'POST', this.#restriction())
  }

  askLimit(current: SendingLimit) {
    this.ask('user-limit-mail')
    this.form.limitHour = current.hour
    this.form.limitDay = current.day
  }

  setLimit(raised: boolean) {
    const { limitHour: hour, limitDay: day, limitDays: days } = this.form
    return this.confirm('mail-limit', 'POST', { hour, day, days, ...(raised ? { reason: 'person_asked' } : this.#restriction()) })
  }

  extend(measure: Measure) {
    return this.confirm(`${measure}/extend`, 'POST', { endsAt: new Date(this.form.restrictionEnd).toISOString() })
  }

  #restriction() {
    const { reason, source, details, restrictionEnd } = this.form
    if (reason === REASON_WITHHELD) return { reason, endsAt: new Date(restrictionEnd).toISOString() }
    const payload: Record<string, string> = { reason }
    if (reason !== 'person_asked') {
      if (source && source !== 'own_initiative') payload.source = source
      if (details.trim()) payload.details = details.trim()
    }
    return payload
  }

  grantSync() {
    const end = this.form.licenceEnd
    return this.confirm('sync-licence', 'POST', end ? { expiresAt: new Date(`${end}T23:59:59`).toISOString() } : {})
  }

  async remove() {
    const session = this.#session
    const visit = this.#onScreen
    if (!visit || session.busy || session.confirmBusy) return
    session.busy = true
    session.confirmBusy = true
    const attempt = new Attempt()
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${visit.id}`, 'DELETE', undefined, attempt.guard)
      this.#closeVisit(visit)
      this.users = this.users.filter((user) => user.id !== visit.id)
      session.showNotice('User account deleted.')
    } catch (reason) {
      this.#refused(reason, attempt)
    } finally {
      session.busy = false
      session.confirmBusy = false
    }
  }

  async publishToOwnerDevices() {
    if (!this.selected) return
    try {
      await mutate(`/v1/admin/users/${this.selected.id}/owner-release`, 'POST')
      this.#session.showNotice('This verified beta account is now in the owner update ring.')
    } catch (reason) {
      this.#session.showError(reason)
    }
  }

  async openRefund() {
    const session = this.#session
    if (!this.selected || session.busy) return
    const id = this.selected.id
    this.ask('refund')
    try {
      const preview = await request<RefundPreview>(`/v1/admin/users/${id}/billing/refund`)
      if (session.pending === 'refund' && this.selected?.id === id) this.refundPreview = preview
    } catch (reason) {
      if (session.pending === 'refund') this.refundPreviewError = reason instanceof Error ? reason.message : 'The payment could not be loaded.'
    }
  }

  async refund() {
    const session = this.#session
    const { refundReason: reason, refundAction: action } = this.form
    const visit = this.#onScreen
    if (!visit || session.busy || session.confirmBusy || !reason || !action || !this.refundPreview) return
    session.confirmBusy = true
    session.busy = true
    try {
      const answer = await mutate<RefundAnswer>(`/v1/admin/users/${visit.id}/billing/refund`, 'POST', { action, reason, invoiceId: this.refundPreview.payment.invoiceId })
      this.cancel()
      this.billingRefresh += 1
      await this.#readAfter(visit, refundSentence(answer.refund))
    } catch (failure) {
      session.showError(failure)
      if (failure instanceof APIError && failure.code === 'refund_payment_changed') {
        session.busy = false
        await this.openRefund()
        session.showError(failure)
      }
    } finally {
      session.busy = false
      session.confirmBusy = false
    }
  }
}
