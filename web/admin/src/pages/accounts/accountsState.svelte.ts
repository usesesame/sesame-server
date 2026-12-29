import { writable } from 'svelte/store'
import { APIError, mutate, request } from '../../lib/api'
import { Attempt, CHANGED_MEANWHILE, wasStopped } from '../../lib/attempt'
import { limitIsOver } from '../../lib/mail/ending'
import type { InviteCreation, SendingLimit, User } from '../../lib/types'
import { REASON_WITHHELD, type Measure } from '../../lib/withheld'
import type { PageState, SessionState } from '../../session/session.svelte'
import { refundSentence, type RefundAction, type RefundAnswer, type RefundPreview } from './refund'

type ConfirmationForm = { reason: string; source: string; details: string; restrictionEnd: string; warnReason: string; licenceEnd: string; refundReason: string; refundAction: '' | RefundAction; limitHour: number | null; limitDay: number | null; limitDays: number }

function emptyForm(): ConfirmationForm {
  return { reason: '', source: 'own_initiative', details: '', restrictionEnd: '', warnReason: '', licenceEnd: '', refundReason: '', refundAction: '', limitHour: null, limitDay: null, limitDays: 7 }
}

type Subject = 'mail-limit' | Measure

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
  #term = ''
  #turn = 0
  #attempt: Attempt | undefined

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter() {
    this.#close()
    this.#turn++
    this.users = []
    this.query = ''
    this.#term = ''
    this.lookup = 'idle'
  }

  leave() {
    this.#close()
  }

  #close() {
    this.#attempt?.stop()
    this.selected = null
    this.#clearForm()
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
    this.selected = null
    this.#drop()
  }

  #drop(subject?: Subject) {
    if (!subject || this.#attempt?.subject === subject) this.#attempt?.stop()
    if (!subject || (!this.#session.confirmBusy && QUESTIONS_ABOUT[subject].includes(this.#session.pending))) this.cancel()
  }

  #show(user: User) {
    const before = this.selected
    if (before?.id !== user.id) this.#drop()
    else for (const subject of SUBJECTS) if (JSON.stringify(STATE_OF[subject](before)) !== JSON.stringify(STATE_OF[subject](user))) this.#drop(subject)
    this.selected = user
  }

  async find() {
    const term = this.query.trim()
    if (!term) return
    const turn = ++this.#turn
    this.#term = term
    this.users = []
    this.closeDetails()
    this.#session.error = ''
    this.lookup = 'loading'
    try {
      await this.#loadUsers(turn)
      if (turn !== this.#turn) return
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

  async #loadUsers(turn = this.#turn) {
    if (!this.#term) {
      this.users = []
      return
    }
    const found = (await request<{ users: User[] }>(`/v1/admin/users?query=${encodeURIComponent(this.#term)}`)).users
    if (turn === this.#turn) this.users = found
  }

  async open(id: string) {
    if (this.selected?.id !== id) this.#drop()
    const turn = ++this.#turn
    try {
      const found = (await request<{ user: User }>(`/v1/admin/users/${id}`)).user
      if (turn !== this.#turn) return
      this.#show(found)
    } catch (reason) {
      if (turn === this.#turn) this.#session.showError(reason)
    }
  }

  async recheck(now: number) {
    if (!this.selected) return
    const { id } = this.selected
    if (limitIsOver(this.selected, now)) this.#drop('mail-limit')
    const turn = this.#turn
    const answer = await request<{ user: User }>(`/v1/admin/users/${id}`).catch(() => null)
    if (answer && turn === this.#turn && this.selected?.id === id) this.#show(answer.user)
  }

  async change(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    const session = this.#session
    if (!this.selected || session.busy) return
    const id = this.selected.id
    session.busy = true
    const attempt = new Attempt(action.split('/')[0])
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${id}/${action}`, method, body, attempt.guard)
      session.showNotice('User account updated and the action was audited.')
      await this.#loadUsers()
      await this.open(id)
    } catch (reason) {
      if (!wasStopped(reason)) session.showError(reason)
      else if (this.selected?.id === id) {
        this.cancel()
        session.showError(CHANGED_MEANWHILE)
      }
    } finally {
      session.busy = false
    }
  }

  async confirm(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    const session = this.#session
    if (session.busy || session.confirmBusy) return
    session.confirmBusy = true
    try {
      await this.change(action, method, body)
    } finally {
      session.confirmBusy = false
      if (!session.error) this.cancel()
    }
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
    if (!this.selected || session.busy || session.confirmBusy) return
    const id = this.selected.id
    session.busy = true
    session.confirmBusy = true
    const attempt = new Attempt()
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${id}`, 'DELETE', undefined, attempt.guard)
      this.closeDetails()
      this.users = this.users.filter((user) => user.id !== id)
      session.showNotice('User account deleted.')
    } catch (reason) {
      if (!wasStopped(reason)) session.showError(reason)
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
    if (!this.selected || session.busy || session.confirmBusy || !reason || !action || !this.refundPreview) return
    const id = this.selected.id
    session.confirmBusy = true
    session.busy = true
    try {
      const answer = await mutate<RefundAnswer>(`/v1/admin/users/${id}/billing/refund`, 'POST', { action, reason, invoiceId: this.refundPreview.payment.invoiceId })
      this.cancel()
      session.showNotice(refundSentence(answer.refund))
      this.billingRefresh += 1
      await this.open(id)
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
