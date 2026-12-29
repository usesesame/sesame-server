import { APIError, mutate, request } from '../../lib/api'
import type { DiagnosticsReport, SupportMailState, TicketDetail, TicketNote, TicketSummary } from '../../lib/types'
import type { PageState, SessionState } from '../../session/session.svelte'
import type { QueueFilter } from '../overviewFigures'
import { SavedRepliesState } from './savedRepliesState.svelte'
import { TicketDraft } from './ticketDraft.svelte'

const PAGE_SIZE = 100

function noFilters() {
  return { status: '', priority: '', category: '', assigned: '', query: '' }
}

export class SupportState implements PageState {
  announcement = $state('')
  filters = $state(noFilters())
  filtersOpen = $state(false)

  tickets = $state.raw<TicketSummary[]>([])
  total = $state(0)
  pageNumber = $state(1)
  loading = $state(false)
  queueError = $state('')

  selected = $state.raw<TicketDetail | null>(null)
  mail = $state.raw<SupportMailState | null>(null)
  report = $state.raw<DiagnosticsReport | null>(null)
  reportFailed = $state(false)
  draft = $state.raw(new TicketDraft())
  replyTooLong = $state(false)
  assignees = $state.raw<{ id: string; email: string }[]>([])
  readonly savedReplies: SavedRepliesState

  readonly #session: SessionState
  #drafts: Record<string, TicketDraft> = Object.create(null)
  #requestedPage = 1
  #requestedTicketID = ''
  #listTurn = 0
  #ticketTurn = 0
  #searchTimer: ReturnType<typeof setTimeout> | undefined

  constructor(session: SessionState) {
    this.#session = session
    this.savedReplies = new SavedRepliesState(session)
  }

  get filterCount() {
    return [this.filters.priority, this.filters.category, this.filters.assigned].filter(Boolean).length
  }

  get pageCount() {
    return Math.max(1, Math.ceil(this.total / PAGE_SIZE))
  }

  announce(text: string) {
    this.announcement = text
  }

  async enter(turn: number) {
    try {
      await this.loadTickets()
      if (turn !== this.#session.turn) return
      void this.#loadAssignees()
      void this.savedReplies.load()
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    }
  }

  leave() {
    this.savedReplies.open = false
    this.filtersOpen = false
    this.filters = noFilters()
    this.stopSearch()
    this.#listTurn++
    this.loading = false
    this.queueError = ''
    this.closeTicket()
    this.#drafts = Object.create(null)
    this.#emptyQueue()
  }

  stopSearch() {
    clearTimeout(this.#searchTimer)
  }

  openQueue(filter: QueueFilter) {
    this.closeTicket()
    this.filters = { ...noFilters(), status: filter.overdue ? 'overdue' : 'not_closed', priority: filter.priority ?? '', assigned: filter.assigned ?? '' }
    this.filtersOpen = !!(filter.priority || filter.assigned)
    this.#requestedPage = this.pageNumber = 1
    void this.#session.openPage('support')
  }

  search() {
    this.stopSearch()
    this.#listTurn++
    this.#requestedPage = 1
    this.#searchTimer = setTimeout(() => this.applyFilters(), 350)
  }

  applyFilters() {
    this.#session.clearMessages()
    this.stopSearch()
    this.closeTicket()
    this.#emptyQueue()
    this.#loadInBackground()
  }

  clearFilters() {
    this.filters = noFilters()
    this.applyFilters()
  }

  changePage(pageNumber: number) {
    this.closeTicket()
    this.#session.error = ''
    this.#loadInBackground(pageNumber)
  }

  #emptyQueue() {
    this.#requestedPage = this.pageNumber = 1
    this.tickets = []
    this.total = 0
  }

  #loadInBackground(pageNumber?: number) {
    this.loadTickets(pageNumber).catch((reason: unknown) => this.#session.showError(reason))
  }

  #queueQuery() {
    const params = new URLSearchParams({ size: String(PAGE_SIZE), page: String(this.#requestedPage) })
    for (const key of ['status', 'priority', 'category', 'assigned', 'query'] as const) {
      if (this.filters[key]) params.set(key, this.filters[key])
    }
    return params.toString()
  }

  async loadTickets(pageNumber = this.#requestedPage, discardOnFailure = false) {
    this.#requestedPage = pageNumber
    const turn = ++this.#listTurn
    const actor = this.#session.me
    this.loading = true
    this.announcement = 'Loading support tickets.'
    const current = () => turn === this.#listTurn && actor === this.#session.me && this.#session.page === 'support'
    let result: { tickets: TicketSummary[]; total: number }
    try {
      const fetchPage = () => request<typeof result>(`/v1/admin/support?${this.#queueQuery()}`)
      result = await fetchPage()
      while (current() && this.#requestedPage > 1 && (this.#requestedPage - 1) * PAGE_SIZE >= result.total) {
        this.#requestedPage = Math.max(1, Math.ceil(result.total / PAGE_SIZE))
        result = await fetchPage()
      }
      if (!current()) return false
      this.pageNumber = this.#requestedPage
      this.tickets = result.tickets
      this.total = result.total
      this.queueError = ''
    } catch (reason) {
      if (!current()) return false
      this.#requestedPage = this.pageNumber
      if (discardOnFailure) {
        this.tickets = []
        this.total = 0
      }
      if (this.tickets.length) throw reason
      this.queueError = reason instanceof Error && reason.message ? reason.message : 'The support queue is unavailable.'
      this.announcement = `Error: ${this.queueError}`
      return false
    } finally {
      if (current()) this.loading = false
    }
    this.announcement = result.total === 1 ? '1 support ticket loaded.' : `${result.total} support tickets loaded.`
    return true
  }

  async #loadAssignees() {
    const answer = await request<{ assignees: { id: string; email: string }[] }>('/v1/admin/support/assignees').catch(() => undefined)
    if (answer) this.assignees = answer.assignees ?? []
  }

  assigneeEmail(id?: string) {
    return id ? (this.assignees.find((assignee) => assignee.id === id)?.email || id) : ''
  }

  closeTicket() {
    this.replyTooLong = false
    this.#requestedTicketID = ''
    this.#ticketTurn++
    this.selected = null
    this.report = null
    this.reportFailed = false
    this.mail = null
    this.draft = new TicketDraft()
  }

  async openTicket(id: string) {
    if (this.selected?.id !== id) {
      this.closeTicket()
      this.#session.clearMessages()
    }
    this.#requestedTicketID = id
    const turn = ++this.#ticketTurn
    this.announcement = 'Loading ticket details.'
    try {
      const result = await request<{ ticket: TicketDetail; mail?: SupportMailState }>(`/v1/admin/support/${id}`)
      if (turn !== this.#ticketTurn || this.#session.page !== 'support' || result.ticket.id !== id) return
      this.selected = result.ticket
      this.mail = result.mail ?? null
      this.draft = this.#drafts[id] ??= new TicketDraft()
      this.announcement = 'Ticket details loaded.'
      await this.#loadReport(result.ticket, turn)
      return turn === this.#ticketTurn ? true : undefined
    } catch (reason) {
      if (turn !== this.#ticketTurn) return
      this.#session.showError(reason)
      return false
    }
  }

  async #loadReport(ticket: TicketDetail, turn: number) {
    const code = ticket.diagnosticReportCode
    if (!code || !this.#session.canReadDiagnostics) {
      this.report = null
      this.reportFailed = false
      return
    }
    if (this.report?.reportCode === code) return
    this.report = null
    this.reportFailed = false
    try {
      const { report } = await request<{ report: DiagnosticsReport }>(`/v1/admin/diagnostics/${encodeURIComponent(code)}`)
      if (turn === this.#ticketTurn && report.reportCode === code) this.report = report
    } catch {
      if (turn === this.#ticketTurn) this.reportFailed = true
    }
  }

  async update(action: 'assign' | 'status' | 'priority' | 'release', body: Record<string, string>, message: string) {
    if (!this.selected || this.draft.posting) return
    const id = this.selected.id
    const source = this.draft
    const current = () => this.#requestedTicketID === id && this.#drafts[id] === source
    source.posting = true
    try {
      await mutate(`/v1/admin/support/${id}/${action}`, 'POST', body)
      const refreshed = current() ? await this.openTicket(id) : undefined
      if (refreshed === false && current()) this.closeTicket()
      if (this.#drafts[id] !== source) return
      const loaded = await this.#refreshQueueAfterWrite()
      if (loaded && refreshed && current()) this.#session.showNotice(message)
    } catch (reason) {
      if (!current()) return
      if (reason instanceof APIError && reason.code === 'report_not_held') await this.openTicket(id)
      if (current()) this.#session.showError(reason)
    } finally {
      source.posting = false
    }
  }

  async releaseReport() {
    const confirmation = this.#session.pending
    await this.update('release', {}, 'Report released.')
    if (this.#session.pending === confirmation) this.#session.pending = ''
  }

  async post(action: 'reply' | 'notes' | 'decision') {
    if (!this.selected || this.draft.posting) return
    const id = this.selected.id
    const source = this.draft
    const decision = action === 'decision'
    const body = action === 'reply' ? source.reply : source.note
    if (decision ? !source.outcome || source.summary.trim().length < 10 : !body.trim()) return
    const input = decision ? { outcome: source.outcome, summary: source.summary.trim() } : { body }
    source.posting = true
    try {
      const result = await mutate<{ ticket: TicketDetail; note: TicketNote; emailSent: boolean }>(`/v1/admin/support/${id}/${action}`, 'POST', input)
      if (decision) {
        source.outcome = ''
        source.summary = ''
      } else if (action === 'reply') source.reply = ''
      else source.note = ''
      if (this.#drafts[id] !== source) return
      if (this.#requestedTicketID !== id || this.selected?.id !== id) {
        if (this.#requestedTicketID === id) await this.openTicket(id)
        if (action !== 'notes' && this.#drafts[id] === source) await this.#refreshQueueAfterWrite()
        return
      }
      const turn = ++this.#ticketTurn
      if (action === 'notes') {
        if (!this.selected.notes.some((note) => note.id === result.note.id)) {
          this.selected = { ...this.selected, notes: [...this.selected.notes, result.note] }
        }
        void this.#loadReport(this.selected, turn)
        this.#session.showNotice('Internal note added.')
        return
      }
      this.selected = result.ticket
      void this.#loadReport(result.ticket, turn)
      const loaded = await this.#refreshQueueAfterWrite()
      if (!loaded || this.draft !== source) return
      if (!decision) this.#session.showNotice('Reply saved.')
      else this.#session.showNotice(result.emailSent ? 'Decision saved. Email queued.' : 'Decision saved.')
    } catch (reason) {
      if (this.draft === source) this.#session.showError(reason)
    } finally {
      source.posting = false
    }
  }

  #refreshQueueAfterWrite() {
    return this.loadTickets(this.#requestedPage, true)
  }
}
