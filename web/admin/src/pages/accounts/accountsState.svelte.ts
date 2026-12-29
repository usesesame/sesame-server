import { writable } from 'svelte/store'
import { APIError, mutate, request } from '../../lib/api'
import { Attempt, wasStopped } from '../../lib/attempt'
import { END_OF, over } from '../../lib/mail/ending'
import { accountName } from '../../lib/labels'
import type { InviteCreation, SendingLimit, User } from '../../lib/types'
import { REASON_WITHHELD, type Measure } from '../../lib/withheld'
import type { Message, PageState, SessionState } from '../../session/session.svelte'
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
const INCOMPLETE = 'The server sent an incomplete answer. Try again.'

export type Saved = { id: string; name: string; done: string; said: Message; failed: boolean }
type Answers = { asked: number; settled: number; failed: number; written: number; said: Message | null; known: User | null; newest: Promise<void> }

export class AccountsState implements PageState {
  query = $state('')
  lookup = $state<'idle' | 'loading' | 'done' | 'failed'>('idle')
  users = $state.raw<User[]>([])
  outdated = $state.raw<readonly string[]>([])
  lookupProblem = $state('')
  selected = $state.raw<User | null>(null)
  form = $state(emptyForm())
  refundPreview = $state.raw<RefundPreview | null>(null)
  refundPreviewError = $state('')
  billingRefresh = $state(0)
  readonly inviteCreation = writable<InviteCreation>({ pending: false })

  readonly #session: SessionState
  #saved = $state.raw<readonly Saved[]>([])
  #turn = 0
  #attempt: Attempt | undefined
  #opening = ''
  #refusal: { id: string; said: Message } | null = null
  #choices = 0
  #moment = 0
  readonly #answers = new Map<string, Answers>()
  readonly #deleted = new Set<string>()
  #readAt = 0

  constructor(session: SessionState) {
    this.#session = session
  }

  get unread() {
    return this.#saved.filter(({ failed, said }) => failed || !said.showing())
  }

  async enter() {
    this.#reset()
  }

  leave() {
    this.#reset()
    this.#saved = []
    for (const answers of this.#answers.values()) answers.known = null
  }

  #reset() {
    this.#attempt?.stop(LEFT)
    this.#clearForm()
    this.#turn++
    this.selected = null
    this.#opening = ''
    this.users = []
    this.outdated = []
    this.query = ''
    this.lookup = 'idle'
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
    this.#opening = ''
    this.#drop()
  }

  #closeAccount(id: string) {
    if (this.selected?.id !== id) return false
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

  #answersFor(id: string) {
    let answers = this.#answers.get(id)
    if (!answers) this.#answers.set(id, answers = { asked: 0, settled: 0, failed: 0, written: 0, said: null, known: null, newest: Promise.resolve() })
    return answers
  }

  #accept(id: string, asked: number, user: User) {
    const answers = this.#answersFor(id)
    if (asked < answers.settled || asked < answers.failed) return false
    answers.settled = asked
    if (asked < answers.written) return true
    answers.known = user
    this.#saved = this.#saved.filter((saved) => saved.id !== id)
    this.outdated = this.outdated.filter((known) => known !== id)
    return true
  }

  #read(id: string, readAt = Date.now()) {
    const answers = this.#answersFor(id)
    answers.asked = ++this.#moment
    return answers.newest = this.#ask(id, answers, answers.asked, readAt)
  }

  async #ask(id: string, answers: Answers, asked: number, readAt: number) {
    try {
      const { user } = await request<{ user?: User }>(`/v1/admin/users/${id}`)
      if (user?.id !== id) throw new Error(INCOMPLETE)
      if (asked < answers.asked) return answers.newest
      if (!this.#accept(id, asked, user)) return
      if (this.#refusal?.id === id) this.#withdrawRefusal()
      this.users = this.users.map((row) => row.id === id ? user : row)
      if (this.#opening !== id && this.selected?.id !== id) return
      this.#show(user)
      if (this.#opening === id) this.#opening = ''
      this.#readAt = readAt
    } catch (reason) {
      if (asked < answers.settled) return
      if (asked < answers.asked) return answers.newest
      answers.failed = asked
      this.#unread(id, answers.said, reason)
    }
  }

  #withdrawRefusal() {
    if (this.#refusal?.said.showing()) this.#session.clearMessages()
    this.#refusal = null
  }

  #unread(id: string, said: Message | null, reason: unknown) {
    const session = this.#session
    const saved = this.#saved.find((entry) => entry.id === id)
    const wanted = this.#opening === id
    if (wanted) this.#opening = ''
    if (saved && !saved.failed) {
      this.#closeAccount(id)
      if (said?.showing()) session.clearMessages()
      this.#saved = this.#saved.map((entry) => entry === saved ? { ...saved, failed: true } : entry)
      if (this.users.some((row) => row.id === id)) this.outdated = [...this.outdated, id]
    } else if (wanted) {
      const text = reason instanceof Error ? reason.message : 'The account could not be loaded.'
      this.#refusal = { id, said: session.showError(new Error(said?.showing() ? `${session.notice} ${text}` : text)) }
    }
  }

  #readAfter(user: User, done: string) {
    const answers = this.#answersFor(user.id)
    const said = this.#session.showNotice(done)
    answers.said = said
    answers.written = ++this.#moment
    if (this.#session.page === 'users') this.#saved = [...this.#saved.filter(({ id }) => id !== user.id), { id: user.id, name: accountName(user), done, said, failed: false }]
    return this.#read(user.id)
  }

  #deadline(user: User, action: string) {
    const end = Date.parse(END_OF[action.split('/')[0] as Subject]?.(user) ?? '')
    return end > this.#readAt ? end : Infinity
  }

  async find() {
    const term = this.query.trim()
    if (!term) return
    const turn = ++this.#turn
    const asked = ++this.#moment
    this.users = []
    this.outdated = []
    this.closeDetails()
    this.#session.error = ''
    this.lookupProblem = ''
    this.lookup = 'loading'
    const choices = this.#choices
    try {
      const { users } = await request<{ users?: User[] }>(`/v1/admin/users?query=${encodeURIComponent(term)}`)
      if (turn !== this.#turn) return
      if (!Array.isArray(users) || users.some((user) => !user?.id)) throw new Error(INCOMPLETE)
      this.users = users.filter((user) => !this.#deleted.has(user.id)).map((user) => this.#accept(user.id, asked, user) ? user : this.#answersFor(user.id).known ?? user)
      this.lookup = 'done'
      const unknown = this.users.map(({ id }) => ({ id, answers: this.#answersFor(id) })).filter(({ answers }) => answers.settled < answers.written)
      this.outdated = unknown.map(({ id }) => id)
      if (this.users.length === 1 && choices === this.#choices) await this.open(this.users[0].id)
      else for (const { id, answers } of unknown) if (answers.failed < asked) void this.#read(id)
    } catch (reason) {
      if (turn !== this.#turn) return
      this.lookup = 'failed'
      this.lookupProblem = reason instanceof Error ? reason.message : 'The search failed.'
    }
  }

  async show(id: string) {
    await this.#session.openPage('users')
    if (this.#session.page === 'users') await this.open(id)
  }

  async open(id: string) {
    if (this.selected?.id !== id) this.#drop()
    this.#withdrawRefusal()
    this.#choices++
    this.#opening = id
    await this.#read(id)
  }

  async recheck(now: number) {
    if (!this.selected) return
    if (this.#attempt && this.#attempt.guard.deadline <= now) this.#attempt.stop()
    for (const subject of SUBJECTS) {
      if (over(END_OF[subject](this.selected), now) && QUESTIONS_ABOUT[subject].includes(this.#session.pending) && this.#session.pending !== ALSO_AFTER_THE_END) this.cancel()
    }
    await this.#read(this.selected.id, now)
  }

  async change(action: string, method: 'POST' | 'DELETE', body?: unknown, settle = () => {}) {
    const session = this.#session
    if (!this.selected || session.busy) return
    const user = this.selected
    session.busy = true
    const attempt = new Attempt(this.#deadline(user, action), action.split('/')[0])
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${user.id}/${action}`, method, body, attempt.guard)
      settle()
      await this.#readAfter(user, CHANGED)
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

  #settleQuestion() {
    const { form } = this
    return () => {
      if (this.form === form) this.cancel()
    }
  }

  async confirm(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    const session = this.#session
    if (session.busy || session.confirmBusy) return
    const settle = this.#settleQuestion()
    session.confirmBusy = true
    await this.change(action, method, body, settle)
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
    if (!this.selected || session.busy || session.confirmBusy) return
    const { id } = this.selected
    session.busy = true
    session.confirmBusy = true
    const attempt = new Attempt()
    this.#attempt = attempt
    try {
      await mutate(`/v1/admin/users/${id}`, 'DELETE', undefined, attempt.guard)
      this.#answersFor(id).settled = ++this.#moment
      this.#deleted.add(id)
      this.#closeAccount(id)
      this.users = this.users.filter((user) => user.id !== id)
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
    if (!this.selected || session.busy || session.confirmBusy || !reason || !action || !this.refundPreview) return
    const user = this.selected
    const { id } = user
    const settle = this.#settleQuestion()
    session.confirmBusy = true
    session.busy = true
    try {
      const answer = await mutate<RefundAnswer>(`/v1/admin/users/${id}/billing/refund`, 'POST', { action, reason, invoiceId: this.refundPreview.payment.invoiceId })
      settle()
      this.billingRefresh += 1
      await this.#readAfter(user, refundSentence(answer.refund))
    } catch (failure) {
      session.showError(failure)
      if (failure instanceof APIError && failure.code === 'refund_payment_changed' && this.selected?.id === id) {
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
