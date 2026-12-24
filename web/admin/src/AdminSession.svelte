<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { writable } from 'svelte/store'
  import { SvelteURLSearchParams } from 'svelte/reactivity'
  import { type MutationGuard, APIError, apiURL, mutate, onStepUpRequired, request } from './lib/api'
  import ExtensionStoresWorkspace from './lib/releases/ExtensionStoresWorkspace.svelte'
  import ReleaseWorkspace from './lib/releases/ReleaseWorkspace.svelte'
  import { loadHealth } from './lib/system/health'
  import OverviewHealth from './lib/system/OverviewHealth.svelte'
  import SystemWorkspace from './lib/system/SystemWorkspace.svelte'
  import BillingFacts from './lib/BillingFacts.svelte'
  import SignUpInvites from './lib/SignUpInvites.svelte'
  import ConfirmRow from './lib/ConfirmRow.svelte'
  import EndField from './lib/EndField.svelte'
  import { EXTEND_LIMIT, FIRST_LIMIT, REASON_WITHHELD, choosableReasons, endInRange, extensionCount, withheldEnd, type Measure } from './lib/withheld'
  import { desktopLabel } from './lib/projectNumbers'
  import ProjectNumbersPanel from './lib/ProjectNumbers.svelte'
  import { ABUSE_DECISION_OUTCOME_LABELS, OUTBOUND_PAUSE_REASON_LABELS, REFUND_REASON_LABELS, REGISTRATION_LABELS, STATEMENT_SOURCE_LABELS, SUSPEND_REASON_LABELS, WARNING_REASON_LABELS, accountHasMail, accountName, auditActor, outboundState, requesterName, statementDelivery, flagCopy, formatCount, formatMinorAmount, registrationEffect, roleLabel, sentenceCase } from './lib/labels'
  import { reportAccountMismatch, reportCodeCounts, reportEventsNewestFirst, reportPlatform, reportTieSentence } from './lib/diagnostics'
  import { TICKET_CATEGORY_LABELS, deliveryReasonLabel } from './lib/types'
  import type { AdminAccount, InviteCreation, ProjectNumbers, AuditEntry, ChromeListingState, DiagnosticsReport, ExtensionPublication, Flag, OperationalSnapshot, Overview, Plan, Release, Role, SavedReply, SupportMailState, SyncLicence, SystemMailConfig, TicketDetail, TicketNote, TicketSummary, TicketStatus, TicketPriority, User } from './lib/types'

  export let restore: boolean
  export let onSignedOut: () => void

  type Page = 'overview' | 'support' | 'users' | 'flags' | 'releases' | 'plans' | 'admins' | 'audit' | 'system'
  type AdminIdentity = { admin: AdminAccount; deploymentProfile?: 'operator' | 'project'; billing?: boolean; mailTestInvites?: boolean }
  type RefundPreview = { payment: { invoiceId: string; status: string; amountMinor: number; refundableMinor: number; currency: string; paidAt?: string; disputed: boolean; alreadyRefunded: boolean; refundablePayments: number }; periodEnd?: string; withdrawn: boolean; canKeepSync: boolean }
  type RefundAnswer = { refund: { action: 'refund_keep' | 'refund_end'; amountMinor: number; currency: string; alreadyRefunded: boolean; refundPending: boolean; keepUntil?: string } }
  const pageNames: Record<Page, string> = { overview: 'Overview', support: 'Support', users: 'Users', flags: 'Feature flags', releases: 'Releases', plans: 'Product plans', admins: 'Administrators', audit: 'Audit log', system: 'System' }
  const pageIcons: Record<Page, string> = {
    overview: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',
    support: 'M4 13V11a8 8 0 0 1 16 0v7q0 3-4 3h-3M4 12H3v5h4v-5zM20 12h1v5h-4v-5z',
    users: 'M14 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM3 20a7 5 0 0 1 14 0M17 5a3 3 0 0 1 0 6M18 15q3 1 3 5',
    flags: 'M5 21V4c6-4 8 4 15 0v10c-7 4-9-4-15 0',
    releases: 'M12 16V3m-5 5 5-5 5 5M4 14v6h16v-6',
    plans: 'M3 5h18v14H3zM3 10h18M7 15h4',
    admins: 'M12 2 4 5v6q0 7 8 11 8-4 8-11V5zM9 12l2 2 4-5',
    audit: 'M5 3h14v18H5zM9 8h6M9 12h6M9 16h3',
    system: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h1M7 17h1',
  }
  const roles: Role[] = ['super', 'support', 'ops', 'billing', 'readonly']
  let me: AdminAccount | null = null
  let deploymentProfile: 'operator' | 'project' = 'operator'
  let billingConfigured = false
  let refundAction: '' | 'refund_keep' | 'refund_end' = ''
  let refundReason = ''
  let refundPreview: RefundPreview | null = null
  let refundPreviewError = ''
  let billingRefresh = 0
  let loading = restore
  let signingOut = false
  let page: Page = 'overview'
  let menuOpen = false
  let filtersOpen = false
  let repliesOpen = false
  $: filterCount = [ticketPriorityFilter, ticketCategoryFilter, ticketAssignedFilter].filter(Boolean).length
  let error = ''
  let notice = ''
  let email = ''
  let password = ''
  let code = ''
  let setupToken = ''
  let setupSecret = ''
  let setupURI = ''
  let setupEmail = ''
  let stepUpOpen = false
  let stepUpPassword = ''
  let stepUpCode = ''
  let stepUpError = ''
  let stepUpBusy = false
  type StepUpWaiter = { active: () => boolean; finish: (renewed: boolean) => void }
  let stepUpWaiters = new Set<StepUpWaiter>()
  let overview: Overview | null = null
  let projectNumbers: ProjectNumbers | null = null
  let projectNumbersUnavailable = false
  let users: User[] = []
  let userQuery = ''
  let userLookup = ''
  let lookupState: 'idle' | 'loading' | 'done' | 'failed' = 'idle'
  let lookupTurn = 0
  let selectedUser: User | null = null
  let flags: Flag[] = []
  let mailTestRegistration = false
  let plans: Plan[] = []
  let releases: Release[] = []
  let publications: ExtensionPublication[] = []
  let chromeListing: ChromeListingState | null = null
  let admins: AdminAccount[] = []
  let audit: AuditEntry[] = []
  let auditAction = ''
  let auditAdmin = ''
  let auditFrom = ''
  let auditTo = ''
  let system: OperationalSnapshot | null = null
  let systemMail: SystemMailConfig | null | undefined
  let systemFailure: '' | 'unavailable' | 'unauthorized' = ''
  let inviteEmail = ''
  let inviteRole: Role = 'support'
  let inviteURL = ''
  let mailTestInvites = false
  const inviteCreation = writable<InviteCreation>({ pending: false })
  let busy = false
  let tickets: TicketSummary[] = []
  let ticketTotal = 0
  let ticketListTurn = 0
  let ticketStatusFilter = ''
  let ticketPriorityFilter = ''
  let ticketCategoryFilter = ''
  let ticketAssignedFilter = ''
  let ticketQuery = ''
  let selectedTicket: TicketDetail | null = null
  let ticketMail: SupportMailState | null = null
  let ticketReport: DiagnosticsReport | null = null
  let ticketReportFailed = false
  let supportAnnouncement = ''
  let ticketReadTurn = 0
  let requestedTicketId = ''
  function newTicketDraft() {
    return { reply: '', note: '', outcome: '', summary: '', posting: false }
  }
  let ticketDrafts: Record<string, ReturnType<typeof newTicketDraft>> = Object.create(null)
  let draft = newTicketDraft()
  let replyEditor: HTMLTextAreaElement
  let replyTooLong = false
  let savedReplies: SavedReply[] = []
  let savedReplyTitle = ''
  let savedReplyBody = ''
  let editingSavedReplyID = ''
  let savedReplyBusy = false
  const PAGE_SIZE = 100
  let ticketsPage = 1
  let requestedPage = 1
  let assignees: { id: string; email: string }[] = []
  let pending = ''
  let suspendReason = ''
  let suspendSource = 'own_initiative'
  let suspendDetails = ''
  let pauseReason = ''
  let pauseSource = 'own_initiative'
  let pauseDetails = ''
  let restrictionEnd = ''
  let warnReason = ''
  let stagedFlag: { key: string; value: string } | null = null
  let stagedRole: { id: string; role: Role } | null = null
  let confirmBusy = false
  let licenceEnd = ''
  let ticketSearchTimer: ReturnType<typeof setTimeout> | undefined

  $: isSetup = setupToken.length > 0
  $: stepUpReady = stepUpPassword !== '' && /^\d{6}$/.test(stepUpCode)
  $: projectProfile = deploymentProfile === 'project'
  $: if (!projectProfile && (page === 'releases' || page === 'plans')) page = 'overview'
  $: canUsers = me?.role === 'super' || me?.role === 'support' || me?.role === 'billing' || me?.role === 'readonly'
  $: canFlags = me?.role === 'super' || me?.role === 'ops' || me?.role === 'readonly'
  $: canPlans = projectProfile && (me?.role === 'super' || me?.role === 'billing' || me?.role === 'readonly')
  $: canViewAdmins = me?.role === 'super' || me?.role === 'readonly'
  $: canEditAdmins = me?.role === 'super'
  $: canAuditAll = me?.role === 'super' || me?.role === 'readonly'
  $: canSystem = me?.permissions.includes('system:read') ?? false
  $: canEditUsers = me?.role === 'super' || me?.role === 'support'
  $: canEditFlags = me?.role === 'super' || me?.role === 'ops'
  $: canManageReleases = projectProfile && (me?.permissions.includes('releases:write') ?? false)
  $: canViewReleases = projectProfile && (canManageReleases || me?.role === 'readonly')
  $: canOwnerRelease = projectProfile && canEditFlags
  $: canEditPlans = me?.role === 'super' || me?.role === 'billing'
  $: canSupport = me?.role === 'super' || me?.role === 'support'
  $: canWriteLicences = me?.permissions.includes('licences:write') ?? false
  $: liveManualLicence = selectedUser?.licences?.find((licence) => licence.source === 'manual' && isLiveLicence(licence)) ?? null
  $: liveEndableLicence = selectedUser?.licences?.find((licence) => (licence.source === 'manual' || licence.source === 'refund') && isLiveLicence(licence)) ?? null
  $: canViewSupport = canSupport || me?.role === 'readonly'
  $: canReadDiagnostics = me?.permissions.includes('diagnostics:read') ?? false
  let pageTurn = 0
  let overviewLoading = false
  let queueLoading = false
  let queueError = ''
  $: queue = overview && canViewSupport ? queueLinks(overview) : []
  $: figures = overview && canUsers ? accountFigures(overview, projectNumbers) : []
  $: secondary = overview && canUsers ? extraFigures(overview, projectNumbers, canViewAdmins) : []

  onMount(() => {
    onStepUpRequired(requestStepUp)
    return () => {
      clearTimeout(ticketSearchTimer)
      finishStepUp(false)
      onStepUpRequired(null)
    }
  })

  onMount(async () => {
    if (!restore) return
    setupToken = new SvelteURLSearchParams(location.search).get('token') || ''
    if (setupToken) {
      try {
        const result = await mutate<{ email: string; secret: string; uri: string }>('/v1/admin/auth/setup/begin', 'POST', { token: setupToken })
        setupEmail = result.email; setupSecret = result.secret; setupURI = result.uri
      } catch (reason) { showError(reason) }
      loading = false
      return
    }
    try {
      applyIdentity(await request<AdminIdentity>('/v1/admin/auth/me'))
      void openPage('overview')
    } catch { me = null }
    loading = false
  })

  function applyIdentity(result: AdminIdentity) {
    mailTestInvites = result.mailTestInvites === true
    me = result.admin
    deploymentProfile = result.deploymentProfile === 'project' ? 'project' : 'operator'
    billingConfigured = result.billing === true
  }

  function showError(reason: unknown) { error = reason instanceof Error ? reason.message : 'The request failed.'; notice = ''; if (page === 'support') supportAnnouncement = `Error: ${error}` }
  function showNotice(message: string) { notice = message; error = ''; if (page === 'support') supportAnnouncement = `Notice: ${message}` }

  async function login(event?: SubmitEvent) {
    event?.preventDefault()
    if (busy || !email || !password || code.length !== 6) return
    busy = true; error = ''
    try {
      applyIdentity(await mutate<AdminIdentity>('/v1/admin/auth/login', 'POST', { email, password, code }))
      password = ''; code = ''; await openPage('overview')
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  async function completeSetup(event?: SubmitEvent) {
    event?.preventDefault()
    if (busy || password.length < 12 || code.length !== 6) return
    busy = true; error = ''
    try {
      applyIdentity(await mutate<AdminIdentity>('/v1/admin/auth/setup/complete', 'POST', { token: setupToken, password, code }))
      history.replaceState({}, '', '/'); setupToken = ''; password = ''; code = ''; await openPage('overview')
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  function clearOverview() {
    overview = null
    projectNumbers = null
    projectNumbersUnavailable = false
  }

  async function logout() {
    if (signingOut) return
    signingOut = true
    try {
      await mutate('/v1/admin/auth/logout', 'POST')
      me = null
      leaveSupport()
      onSignedOut()
    } catch (reason) {
      signingOut = false
      showError(reason)
    }
  }

  function requestStepUp(guard?: MutationGuard): Promise<boolean> {
    if (stepUpWaiters.size === 0) {
      stepUpPassword = ''
      stepUpCode = ''
      stepUpError = ''
      stepUpBusy = false
      stepUpOpen = true
    }
    return new Promise((resolve) => {
      const waiter = {
        active: () => !guard || (guard.active() && Date.now() < guard.deadline),
        finish(renewed: boolean) {
          guard?.signal?.removeEventListener('abort', cancel)
          resolve(renewed)
        },
      }
      function cancel() {
        stepUpWaiters.delete(waiter)
        waiter.finish(false)
        if (!stepUpWaiters.size) finishStepUp(false)
      }
      stepUpWaiters.add(waiter)
      guard?.signal?.addEventListener('abort', cancel, { once: true })
    })
  }

  function finishStepUp(renewed: boolean) {
    stepUpOpen = false
    stepUpPassword = ''
    stepUpCode = ''
    const waiters = stepUpWaiters
    stepUpWaiters = new Set()
    for (const waiter of waiters) waiter.finish(renewed)
  }

  function focusField(node: HTMLElement) {
    node.focus()
  }

  async function submitStepUp(event?: SubmitEvent) {
    event?.preventDefault()
    if (!stepUpOpen || stepUpBusy || !stepUpReady) return
    const waiters = stepUpWaiters
    const active = () => waiters === stepUpWaiters && Array.from(waiters).some(waiter => waiter.active())
    if (!active()) return finishStepUp(false)
    const body = { password: stepUpPassword, code: stepUpCode }
    stepUpBusy = true
    stepUpError = ''
    try {
      await mutate('/v1/admin/auth/step-up', 'POST', body, { active, deadline: Infinity })
      if (waiters === stepUpWaiters) finishStepUp(true)
    } catch (reason) {
      if (waiters !== stepUpWaiters) return
      if (!active()) return finishStepUp(false)
      stepUpError = reason instanceof Error ? reason.message : 'The request failed.'
    } finally {
      if (waiters === stepUpWaiters) stepUpBusy = false
    }
  }

  async function openPage(next: Page) {
    if (!me || (next === 'admins' && !canViewAdmins)) return
    if (page === 'support' && next !== 'support') leaveSupport()
    if (menuOpen) {
      menuOpen = false
      void tick().then(() => document.getElementById('page-title')?.focus())
    }
    const turn = ++pageTurn
    page = next; selectedUser = null; error = ''; notice = ''; cancelPending(); stagedFlag = null; stagedRole = null
    if (next === 'users') { lookupTurn++; users = []; userQuery = ''; userLookup = ''; lookupState = 'idle' }
    try {
      if (next === 'overview') {
        overviewLoading = true
        clearOverview()
        const answer = await request<{ overview: Overview; numbers?: ProjectNumbers; numbersUnavailable?: boolean }>('/v1/admin/overview')
        if (turn !== pageTurn) return
        overview = answer.overview
        projectNumbers = answer.numbers ?? null
        projectNumbersUnavailable = answer.numbersUnavailable === true
      }
      if (next === 'support') {
        await loadTickets()
        if (turn !== pageTurn) return
        void loadAssignees()
        void loadSavedReplies()
      }
      if (next === 'flags') {
        flags = []
        const answer = await request<{ flags: Flag[]; mailTestRegistration?: boolean }>('/v1/admin/flags')
        if (turn !== pageTurn) return
        mailTestRegistration = answer.mailTestRegistration === true
        flags = answer.flags
      }
      if (next === 'plans') plans = (await request<{ plans: Plan[] }>('/v1/admin/plans')).plans
      if (next === 'releases') {
        releases = (await request<{ releases: Release[] }>('/v1/admin/releases')).releases
        const extensionData = await request<{ publications: ExtensionPublication[]; chrome?: ChromeListingState }>('/v1/admin/extension-publications')
        publications = extensionData.publications ?? []
        chromeListing = extensionData.chrome ?? null
      }
      if (next === 'admins') admins = (await request<{ admins: AdminAccount[] }>('/v1/admin/admins')).admins
      if (next === 'audit') await loadAudit()
      if (next === 'system') {
        system = null
        await loadSystem(turn)
      }
    } catch (reason) { if (turn === pageTurn) showError(reason) } finally {
      if (turn === pageTurn) overviewLoading = false
    }
  }

  function systemAccessDenied(reason: unknown) {
    return reason instanceof APIError && (reason.status === 401 || reason.status === 403 || reason.code === 'session_changed')
  }

  async function loadSystemMail(turn: number) {
    try {
      const mail = await request<SystemMailConfig>('/v1/admin/system/config')
      if (turn === pageTurn && !systemFailure) systemMail = mail
    } catch (reason) {
      if (turn !== pageTurn) return
      systemMail = null
      if (systemAccessDenied(reason)) {
        system = null
        systemFailure = 'unauthorized'
      }
    }
  }

  async function loadSystem(turn: number) {
    systemFailure = ''
    if (!system) systemMail = undefined
    void loadSystemMail(turn)
    try {
      const health = await loadHealth()
      if (turn === pageTurn && !systemFailure) system = health
    } catch (reason) {
      if (turn !== pageTurn || systemFailure) return
      system = null
      systemMail = null
      systemFailure = systemAccessDenied(reason) ? 'unauthorized' : 'unavailable'
    }
  }

  async function loadUsers(turn = lookupTurn) {
    if (!userLookup) { users = []; return }
    const found = (await request<{ users: User[] }>(`/v1/admin/users?query=${encodeURIComponent(userLookup)}`)).users
    if (turn === lookupTurn) users = found
  }

  async function findUser(event: SubmitEvent) {
    event.preventDefault()
    const term = userQuery.trim()
    if (!term) return
    const turn = ++lookupTurn
    userLookup = term; users = []; selectedUser = null; cancelPending(); error = ''; lookupState = 'loading'
    try {
      await loadUsers(turn)
      if (turn !== lookupTurn) return
      lookupState = 'done'
      if (users.length === 1) await inspectUser(users[0].id)
    } catch (reason) {
      if (turn !== lookupTurn) return
      lookupState = 'failed'
      showError(reason)
    }
  }

  function ticketQueryParams() {
    const params = new SvelteURLSearchParams({ size: String(PAGE_SIZE), page: String(requestedPage) })
    if (ticketStatusFilter) params.set('status', ticketStatusFilter)
    if (ticketPriorityFilter) params.set('priority', ticketPriorityFilter)
    if (ticketCategoryFilter) params.set('category', ticketCategoryFilter)
    if (ticketAssignedFilter) params.set('assigned', ticketAssignedFilter)
    if (ticketQuery) params.set('query', ticketQuery)
    return params.toString()
  }

  async function loadTickets(pageNumber = requestedPage, discardOnFailure = false) {
    requestedPage = pageNumber
    const turn = ++ticketListTurn
    const actor = me
    queueLoading = true
    supportAnnouncement = 'Loading support tickets.'
    const current = () => turn === ticketListTurn && actor === me && page === 'support'
    let result: { tickets: TicketSummary[]; total: number }
    try {
      const fetchPage = () => request<typeof result>(`/v1/admin/support?${ticketQueryParams()}`)
      result = await fetchPage()
      while (current() && requestedPage > 1 && (requestedPage - 1) * PAGE_SIZE >= result.total) {
        requestedPage = Math.max(1, Math.ceil(result.total / PAGE_SIZE))
        result = await fetchPage()
      }
      if (!current()) return false
      ticketsPage = requestedPage
      tickets = result.tickets
      ticketTotal = result.total
      queueError = ''
    } catch (reason) {
      if (!current()) return false
      requestedPage = ticketsPage
      if (discardOnFailure) {
        tickets = []
        ticketTotal = 0
      }
      if (tickets.length) throw reason
      queueError = reason instanceof Error && reason.message ? reason.message : 'The support queue is unavailable.'
      supportAnnouncement = `Error: ${queueError}`
      return false
    } finally {
      if (current()) queueLoading = false
    }
    supportAnnouncement = result.total === 1 ? '1 support ticket loaded.' : `${result.total} support tickets loaded.`
    return true
  }

  function closeTicket() {
    replyTooLong = false
    requestedTicketId = ''
    ticketReadTurn++
    selectedTicket = null
    ticketReport = null
    ticketReportFailed = false
    ticketMail = null
    draft = newTicketDraft()
  }

  async function returnToQueue() {
    const id = selectedTicket?.id
    closeTicket()
    await tick()
    const target = document.getElementById('ticket-' + id) ?? document.getElementById('ticket-search')
    target?.focus()
  }

  function resetFilters() {
    ticketPriorityFilter = ''
    ticketAssignedFilter = ''
    ticketCategoryFilter = ''
    ticketStatusFilter = ''
    ticketQuery = ''
  }

  function clearFilters() {
    resetFilters()
    filterTickets()
  }

  function leaveSupport() {
    repliesOpen = false
    filtersOpen = false
    resetFilters()
    clearTimeout(ticketSearchTimer)
    ticketListTurn++
    queueLoading = false
    queueError = ''
    closeTicket()
    ticketDrafts = Object.create(null)
    tickets = []
    ticketTotal = 0
    requestedPage = ticketsPage = 1
  }

  function filterTickets() {
    error = ''
    notice = ''
    clearTimeout(ticketSearchTimer)
    closeTicket()
    requestedPage = ticketsPage = 1
    tickets = []
    ticketTotal = 0
    void loadTickets().catch(showError)
  }

  $: ticketsPages = Math.max(1, Math.ceil(ticketTotal / PAGE_SIZE))
  function changeTicketsPage(pageNumber: number) {
    closeTicket()
    error = ''
    void loadTickets(pageNumber).catch(showError)
  }

  function onTicketSearch() {
    clearTimeout(ticketSearchTimer)
    ticketListTurn++
    requestedPage = 1
    ticketSearchTimer = setTimeout(filterTickets, 350)
  }

  async function loadAssignees() {
    try { assignees = (await request<{ assignees: { id: string; email: string }[] }>('/v1/admin/support/assignees')).assignees } catch { /* the readout falls back to raw ids if the list is unavailable */ }
  }

  function assigneeEmail(id?: string) { return id ? (assignees.find((assignee) => assignee.id === id)?.email || id) : '' }

  function refreshQueueAfterWrite() {
    return loadTickets(requestedPage, true)
  }

  async function updateTicket(action: string, body: Record<string, string>, message: string) {
    if (!selectedTicket || draft.posting) return
    const id = selectedTicket.id
    const source = draft
    const current = () => requestedTicketId === id && ticketDrafts[id] === source
    draft.posting = true
    try {
      await mutate(`/v1/admin/support/${id}/${action}`, 'POST', body)
      const refreshed = current() ? await inspectTicket(id) : undefined
      if (refreshed === false && current()) closeTicket()
      if (ticketDrafts[id] !== source) return
      const loaded = await refreshQueueAfterWrite()
      if (loaded && refreshed && current()) showNotice(message)
    } catch (reason) {
      if (!current()) return
      if (reason instanceof APIError && reason.code === 'report_not_held') await inspectTicket(id)
      if (current()) showError(reason)
    } finally { finishTicketWrite(source) }
  }

  function finishTicketWrite(source: typeof draft) {
    source.posting = false
    if (draft === source) draft = source
  }

  function setTicketAssignment(select: HTMLSelectElement) {
    const adminId = select.value
    select.value = selectedTicket?.assignedAdminId ?? ''
    return updateTicket('assign', { adminId }, adminId ? 'Ticket assigned.' : 'Ticket unassigned.')
  }

  async function inspectTicket(id: string) {
    if (selectedTicket?.id !== id) {
      closeTicket()
      error = ''
      notice = ''
    }
    requestedTicketId = id
    const turn = ++ticketReadTurn
    supportAnnouncement = 'Loading ticket details.'
    try {
      const result = await request<{ ticket: TicketDetail; mail?: SupportMailState }>(`/v1/admin/support/${id}`)
      if (turn !== ticketReadTurn || page !== 'support' || result.ticket.id !== id) return
      selectedTicket = result.ticket
      ticketMail = result.mail ?? null
      draft = ticketDrafts[id] ??= newTicketDraft()
      supportAnnouncement = 'Ticket details loaded.'
      await loadTicketReport(result.ticket, turn)
      return turn === ticketReadTurn ? true : undefined
    } catch (reason) {
      if (turn !== ticketReadTurn) return
      showError(reason)
      return false
    }
  }

  async function loadTicketReport(ticket: TicketDetail, turn: number) {
    const code = ticket.diagnosticReportCode
    if (!code || !canReadDiagnostics) { ticketReport = null; ticketReportFailed = false; return }
    if (ticketReport?.reportCode === code) return
    ticketReport = null
    ticketReportFailed = false
    try {
      const { report } = await request<{ report: DiagnosticsReport }>(`/v1/admin/diagnostics/${encodeURIComponent(code)}`)
      if (turn === ticketReadTurn && report.reportCode === code) ticketReport = report
    } catch { if (turn === ticketReadTurn) ticketReportFailed = true }
  }

  function eventTime(seconds: number) { return date(new Date(seconds * 1000).toISOString()) }

  function activateRow(event: KeyboardEvent, open: () => void) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    event.preventDefault()
    open()
  }

  async function postToTicket(action: 'reply' | 'notes' | 'decision') {
    if (!selectedTicket || draft.posting) return
    const id = selectedTicket.id
    const source = draft
    const decision = action === 'decision'
    const body = action === 'reply' ? source.reply : source.note
    if (decision ? !source.outcome || source.summary.trim().length < 10 : !body.trim()) return
    const input = decision ? { outcome: source.outcome, summary: source.summary.trim() } : { body }
    draft.posting = true
    try {
      const result = await mutate<{ ticket: TicketDetail; note: TicketNote; emailSent: boolean }>(`/v1/admin/support/${id}/${action}`, 'POST', input)
      if (decision) { source.outcome = ''; source.summary = '' }
      else if (action === 'reply') source.reply = ''
      else source.note = ''
      if (ticketDrafts[id] !== source) return
      if (requestedTicketId !== id || selectedTicket?.id !== id) {
        if (requestedTicketId === id) await inspectTicket(id)
        if (action !== 'notes' && ticketDrafts[id] === source) await refreshQueueAfterWrite()
        return
      }
      const turn = ++ticketReadTurn
      if (action === 'notes') {
        if (!selectedTicket.notes.some((note) => note.id === result.note.id)) {
          selectedTicket = { ...selectedTicket, notes: [...selectedTicket.notes, result.note] }
        }
        void loadTicketReport(selectedTicket, turn)
        showNotice('Internal note added.')
        return
      }
      selectedTicket = result.ticket
      void loadTicketReport(result.ticket, turn)
      const loaded = await refreshQueueAfterWrite()
      if (!loaded || draft !== source) return
      if (!decision) showNotice('Reply saved.')
      else showNotice(result.emailSent ? 'Decision saved. Email queued.' : 'Decision saved.')
    } catch (reason) { if (draft === source) showError(reason) } finally { finishTicketWrite(source) }
  }

  function restrictionPayload(reason: string, source: string, details: string) {
    const payload: Record<string, string> = { reason }
    if (reason === REASON_WITHHELD) return { reason, endsAt: new Date(restrictionEnd).toISOString() }
    if (reason !== 'person_asked') {
      if (source && source !== 'own_initiative') payload.source = source
      if (details.trim()) payload.details = details.trim()
    }
    return payload
  }

  async function releaseReport() {
    const confirmation = pending
    await updateTicket('release', {}, 'Report released.')
    if (pending === confirmation) cancelPending()
  }

  function setTicketStatus(select: HTMLSelectElement) {
    if (!selectedTicket) return
    const status = select.value as TicketStatus
    select.value = selectedTicket.status
    return updateTicket('status', { status }, `Status changed to ${status}.`)
  }

  function setTicketPriority(select: HTMLSelectElement) {
    if (!selectedTicket) return
    const priority = select.value as TicketPriority
    select.value = selectedTicket.priority
    return updateTicket('priority', { priority }, `Priority changed to ${priority}.`)
  }

  async function loadSavedReplies() {
    try { savedReplies = (await request<{ savedReplies: SavedReply[] }>('/v1/admin/saved-replies')).savedReplies ?? [] } catch (reason) { showError(reason) }
  }

  function useSavedReply(id: string) {
    const saved = savedReplies.find((reply) => reply.id === id)
    if (!saved || draft.posting) return
    const replaced = replyEditor.selectionEnd - replyEditor.selectionStart
    replyTooLong = draft.reply.length - replaced + saved.body.length > replyEditor.maxLength
    if (replyTooLong) return
    replyEditor.setRangeText(saved.body, replyEditor.selectionStart, replyEditor.selectionEnd, 'end')
    draft.reply = replyEditor.value
    replyEditor.focus()
  }

  function followConversation(node: HTMLElement, latest: string | undefined) {
    node.scrollTop = node.scrollHeight
    return {
      update(id: string | undefined) {
        if (latest !== id) node.scrollTop = node.scrollHeight
        latest = id
      },
    }
  }

  function editSavedReply(reply: SavedReply) {
    editingSavedReplyID = reply.id
    savedReplyTitle = reply.title
    savedReplyBody = reply.body
  }

  function clearSavedReplyForm() {
    editingSavedReplyID = ''
    savedReplyTitle = ''
    savedReplyBody = ''
  }

  async function saveSavedReply() {
    if (!savedReplyTitle.trim() || !savedReplyBody.trim()) return
    savedReplyBusy = true
    try {
      if (editingSavedReplyID) {
        await mutate(`/v1/admin/saved-replies/${editingSavedReplyID}`, 'PATCH', { title: savedReplyTitle, body: savedReplyBody })
        showNotice('Saved reply updated.')
      } else {
        await mutate('/v1/admin/saved-replies', 'POST', { title: savedReplyTitle, body: savedReplyBody })
        showNotice('Saved reply created.')
      }
      clearSavedReplyForm()
      await loadSavedReplies()
    } catch (reason) { showError(reason) } finally { savedReplyBusy = false }
  }

  async function deleteSavedReply(reply: SavedReply) {
    confirmBusy = true
    try {
      await mutate(`/v1/admin/saved-replies/${reply.id}`, 'DELETE')
      if (editingSavedReplyID === reply.id) clearSavedReplyForm()
      cancelPending()
      await loadSavedReplies()
      showNotice('Saved reply deleted.')
    } catch (reason) { showError(reason) } finally { confirmBusy = false }
  }

  async function inspectUser(id: string) {
    if (selectedUser?.id !== id) cancelPending()
    const turn = ++lookupTurn
    try {
      const found = (await request<{ user: User }>(`/v1/admin/users/${id}`)).user
      if (turn !== lookupTurn) return
      if (selectedUser?.id !== found.id) cancelPending()
      selectedUser = found
    } catch (reason) { if (turn === lookupTurn) showError(reason) }
  }

  async function userAction(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    if (!selectedUser || busy) return
    const id = selectedUser.id
    busy = true
    try {
      await mutate(`/v1/admin/users/${id}/${action}`, method, body)
      showNotice('User account updated and the action was audited.')
      await loadUsers(); await inspectUser(id)
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  function cancelPending() { pending = ''; suspendReason = ''; suspendSource = 'own_initiative'; suspendDetails = ''; pauseReason = ''; pauseSource = 'own_initiative'; pauseDetails = ''; restrictionEnd = ''; warnReason = ''; licenceEnd = ''; refundReason = ''; refundAction = ''; refundPreview = null; refundPreviewError = '' }

  async function openRefund() {
    if (!selectedUser || busy) return
    const id = selectedUser.id
    cancelPending()
    pending = 'refund'
    try {
      const preview = await request<RefundPreview>(`/v1/admin/users/${id}/billing/refund`)
      if (pending === 'refund' && selectedUser?.id === id) refundPreview = preview
    } catch (reason) {
      if (pending === 'refund') refundPreviewError = reason instanceof Error ? reason.message : 'The payment could not be loaded.'
    }
  }

  function refundBlocked(preview: RefundPreview) {
    const payment = preview.payment
    if (preview.withdrawn) return 'The person withdrew from this purchase, and the withdrawal refunds every payment.'
    if (payment.alreadyRefunded) return 'This payment was already refunded from the console.'
    if (payment.status !== 'paid' || payment.amountMinor <= 0) return 'The latest invoice has no payment to refund.'
    if (payment.refundablePayments === 0) return 'The latest invoice has no payment Stripe can refund.'
    if (payment.refundablePayments > 1) return 'This invoice was paid in more than one part, so refund it in the Stripe dashboard.'
    if (payment.disputed) return 'This payment is disputed, so it is returned through the dispute.'
    if (payment.refundableMinor <= 0) return 'Stripe shows this payment as refunded already.'
    return ''
  }

  function refundPaymentLine(preview: RefundPreview) {
    const payment = preview.payment
    const paid = `${formatMinorAmount(payment.amountMinor, payment.currency)} paid ${date(payment.paidAt)}`
    return payment.refundableMinor < payment.amountMinor ? `${paid}, of which ${formatMinorAmount(payment.refundableMinor, payment.currency)} is left to refund` : paid
  }

  function refundSentence(answer: RefundAnswer['refund']) {
    if (answer.alreadyRefunded && answer.refundPending) return 'That payment is already being refunded, so nothing changed.'
    if (answer.alreadyRefunded) return 'That payment was already refunded, so nothing changed.'
    const amount = formatMinorAmount(answer.amountMinor, answer.currency)
    const sync = answer.action !== 'refund_keep' ? 'The plan ends when Stripe confirms the cancel.' : `Sync keeps working until ${date(answer.keepUntil)}.`
    return answer.refundPending
      ? `The refund of ${amount} is recorded, and Sesame keeps asking Stripe until it goes through. ${sync}`
      : `Refunded ${amount}. ${sync}`
  }

  async function refundLatest() {
    if (!selectedUser || busy || confirmBusy || !refundReason || !refundAction || !refundPreview) return
    const id = selectedUser.id
    confirmBusy = true
    busy = true
    try {
      const answer = await mutate<RefundAnswer>(`/v1/admin/users/${id}/billing/refund`, 'POST', { action: refundAction, reason: refundReason, invoiceId: refundPreview.payment.invoiceId })
      cancelPending()
      showNotice(refundSentence(answer.refund))
      billingRefresh += 1
      await inspectUser(id)
    } catch (reason) {
      showError(reason)
      if (reason instanceof APIError && reason.code === 'refund_payment_changed') {
        busy = false
        await openRefund()
        showError(reason)
      }
    } finally { busy = false; confirmBusy = false }
  }

  async function confirmUserAction(action: string, method: 'POST' | 'DELETE', body?: unknown) {
    if (busy || confirmBusy) return
    confirmBusy = true
    try { await userAction(action, method, body) } finally { confirmBusy = false; if (!error) cancelPending() }
  }

  function isLiveLicence(licence: SyncLicence) {
    return licence.status === 'pending' || licence.status === 'active' || licence.status === 'grace_period'
  }

  function licenceState(licence: SyncLicence) {
    if (licence.status === 'grace_period') return licence.graceEndsAt ? `Payment due, Sync works until ${date(licence.graceEndsAt)}` : 'Payment due'
    return sentenceCase(licence.status)
  }

  function grantSync() {
    const body = licenceEnd ? { expiresAt: new Date(`${licenceEnd}T23:59:59`).toISOString() } : {}
    return confirmUserAction('sync-licence', 'POST', body)
  }

  async function deleteUser() {
    if (!selectedUser || busy || confirmBusy) return
    const id = selectedUser.id
    busy = true
    confirmBusy = true
    try { await mutate(`/v1/admin/users/${id}`, 'DELETE'); selectedUser = null; cancelPending(); users = users.filter((user) => user.id !== id); showNotice('User account deleted.') } catch (reason) { showError(reason) } finally { busy = false; confirmBusy = false }
  }

  async function toggleUserSuspension() {
    if (!selectedUser || busy) return
    if (selectedUser.suspendedAt) {
      await userAction('suspend', 'DELETE')
      return
    }
    cancelPending()
    pending = 'user-suspend'
  }

  function mayLift(user: User, measure: Measure) {
    return me?.role === 'super' || !withheldEnd(user, measure)
  }

  function openExtend(measure: Measure) {
    cancelPending()
    pending = `extend-${measure}`
  }

  function extendRestriction(measure: Measure) {
    return confirmUserAction(`${measure}/extend`, 'POST', { endsAt: new Date(restrictionEnd).toISOString() })
  }

  function openPauseMail() {
    cancelPending()
    pending = 'user-pause-mail'
  }

  function stageFlag(flag: Flag, current: string, select: HTMLSelectElement) {
    if (select.value === current) { stagedFlag = null; return }
    stagedFlag = { key: flag.key, value: select.value }
  }

  async function changeMailRegistration(flag: Flag, value: string) {
    const turn = pageTurn
    let acknowledged = false
    try {
      const result = await mutate<void>('/v1/admin/flags/registration_mode', 'PATCH', { value, mailTestUpdatedAt: flag.updatedAt })
      acknowledged = result === undefined
    } catch (reason) {
      if (reason instanceof APIError && reason.code === 'admin_step_up_cancelled') return
    } finally {
      if (turn === pageTurn) stagedFlag = null
    }
    if (turn !== pageTurn) return
    await openPage('flags')
    if (pageTurn !== turn + 1 || error) return
    if (!acknowledged || !mailTestRegistration || !flags.some(item => item.key === flag.key && item.value === value)) {
      showError(new Error('We could not confirm the change. Check the current registration setting.'))
      return
    }
    showNotice(value === 'closed' ? 'Mail test registration is paused.' : 'Mail test registration is by invitation only.')
  }

  async function applyStagedFlag(flag: Flag) {
    if (confirmBusy || !stagedFlag || stagedFlag.key !== flag.key) return
    const value = stagedFlag.value
    confirmBusy = true
    try {
      if (mailTestRegistration && flag.key === 'registration_mode') {
        await changeMailRegistration(flag, value)
        return
      }
      await mutate(`/v1/admin/flags/${flag.key}`, 'PATCH', { value })
      await openPage('flags')
      showNotice('Feature flag updated live.')
    } catch (reason) {
      stagedFlag = null
      showError(reason)
    } finally {
      confirmBusy = false
    }
  }

  async function setFlag(flag: Flag, select: HTMLSelectElement) {
    const value = select.value
    select.disabled = true
    try { await mutate(`/v1/admin/flags/${flag.key}`, 'PATCH', { value }); await openPage('flags'); showNotice('Feature flag updated live.') } catch (reason) { select.value = flag.value; showError(reason) } finally { select.disabled = !canEditFlags }
  }

  async function savePlan(plan: Plan) {
    try { await mutate(`/v1/admin/plans/${plan.id}`, 'PATCH', plan); showNotice(`${plan.name} saved.`) } catch (reason) { showError(reason) }
  }

  async function releaseCommand(release: Release, command: 'publish' | 'rollout' | 'emergency-stop' | 'withdraw') {
    const body = command === 'rollout'
      ? { expectedManifestRevision: release.manifestRevision, rolloutPercent: release.rolloutPercent }
      : { expectedManifestRevision: release.manifestRevision }
    try { await mutate(`/v1/admin/releases/${release.id}/${command}`, 'POST', body); await openPage('releases'); showNotice('Release updated.') } catch (reason) { if (reason instanceof APIError && reason.code === 'release_manifest_conflict') { await openPage('releases'); showNotice('Release state reloaded. Try the command again.') } else showError(reason) }
  }

  async function extensionTransition(publication: ExtensionPublication, to: string, evidence: Record<string, string>) {
    const body = { expectedStateRevision: publication.stateRevision, to, evidence }
    try { await mutate(`/v1/admin/extension-publications/${publication.id}/transition`, 'POST', body); await openPage('releases'); showNotice('Extension publication updated.') } catch (reason) {
      if (reason instanceof APIError && reason.code === 'extension_publication_state_conflict') { await openPage('releases'); showNotice('Publication state reloaded. Try the command again.') }
      else if (reason instanceof APIError && reason.code === 'extension_publication_conflict') showError(new APIError('That package is already recorded with different evidence. The reviewed digest is immutable.', reason.status, reason.code))
      else showError(reason)
    }
  }

  async function setExtensionVisible(visible: boolean, select: HTMLSelectElement) {
    select.disabled = true
    try {
      await mutate(`/v1/admin/flags/browser_extension_visible`, 'PATCH', { value: String(visible) })
    } catch (reason) {
      select.value = String(!visible)
      select.disabled = !canEditFlags
      showError(reason)
      return
    }
    await openPage('releases')
    select.disabled = !canEditFlags
    if (error) return
    const linked = chromeListing?.public.some((entry) => entry.store === 'chrome' && entry.status === 'published') ?? false
    if (!visible) showNotice('The extension is now hidden on the website.')
    else if (linked) showNotice('The website now links to the Chrome Web Store.')
    else showNotice('The switch is on, but the website shows nothing until the server has the Chrome extension id.')
  }

  async function extensionAccept(input: { store: string; version: string; packageSha256: string; filename: string; packageBytes: number }) {
    try { await mutate('/v1/admin/extension-publications', 'POST', input); await openPage('releases'); showNotice('Extension package recorded.') } catch (reason) {
      if (reason instanceof APIError && reason.code === 'extension_publication_conflict') { await openPage('releases'); showNotice('That package is already recorded with different evidence.') }
      else showError(reason)
    }
  }

  async function publishToOwnerDevices() {
    if (!selectedUser) return
    try {
      await mutate(`/v1/admin/users/${selectedUser.id}/owner-release`, 'POST')
      showNotice('This verified beta account is now in the owner update ring.')
    } catch (reason) { showError(reason) }
  }

  async function inviteAdmin() {
    try {
      const result = await mutate<{ setupUrl: string }>('/v1/admin/admins', 'POST', { email: inviteEmail, role: inviteRole })
      inviteURL = result.setupUrl; inviteEmail = ''; await openPage('admins'); showNotice('Administrator invited. Share the one-time link through a trusted channel.')
    } catch (reason) { showError(reason) }
  }

  function recordAdmin(id: string, role: Role, suspended: boolean) {
    admins = admins.map((entry) => entry.id === id ? { ...entry, role, suspended } : entry)
  }

  async function updateAdmin(admin: AdminAccount, role = admin.role, suspended = admin.suspended) {
    if (confirmBusy) return
    confirmBusy = true
    try { await mutate(`/v1/admin/admins/${admin.id}`, 'PATCH', { role, suspended }); recordAdmin(admin.id, role, suspended); await openPage('admins'); showNotice('Administrator updated.') } catch (reason) { showError(reason) } finally { confirmBusy = false }
  }

  function stageRole(admin: AdminAccount, role: Role) {
    stagedRole = role === admin.role ? null : { id: admin.id, role }
  }

  async function applyStagedRole(admin: AdminAccount) {
    if (!stagedRole || stagedRole.id !== admin.id || confirmBusy) return
    const role = stagedRole.role
    confirmBusy = true
    try { await mutate(`/v1/admin/admins/${admin.id}`, 'PATCH', { role, suspended: admin.suspended }); recordAdmin(admin.id, role, admin.suspended); await openPage('admins'); showNotice('Administrator updated.') } catch (reason) { stagedRole = null; showError(reason) } finally { confirmBusy = false }
  }

  function auditQuery() {
    const query = new SvelteURLSearchParams({ size: '100' })
    if (auditAction) query.set('action', auditAction)
    if (auditAdmin && canAuditAll) query.set('admin', auditAdmin)
    if (auditFrom) query.set('from', new Date(auditFrom).toISOString())
    if (auditTo) query.set('to', new Date(auditTo).toISOString())
    return query.toString()
  }

  async function loadAudit() {
    try { audit = (await request<{ entries: AuditEntry[] }>(`${canAuditAll ? '/v1/admin/audit' : '/v1/admin/audit/me'}?${auditQuery()}`)).entries } catch (reason) { showError(reason) }
  }

  async function deleteAdmin(admin: AdminAccount) {
    if (confirmBusy) return
    confirmBusy = true
    try { await mutate(`/v1/admin/admins/${admin.id}`, 'DELETE'); await openPage('admins'); showNotice('Administrator deleted.') } catch (reason) { showError(reason) } finally { confirmBusy = false }
  }

  function firstReplyLabel(ticket: TicketSummary) {
    if (ticket.firstResponseAt) {
      const late = ticket.firstResponseLate ?? (Date.parse(ticket.firstResponseAt) > Date.parse(ticket.slaDueAt))
      return late ? 'Replied late' : 'On time'
    }
    if (ticket.status === 'closed') return 'Closed without reply'
    return ticket.slaBreached ? 'Overdue' : `Due ${date(ticket.slaDueAt)}`
  }

  type QueueLink = { label: string; count?: number; filter: { priority?: string; assigned?: string; overdue?: boolean } }

  function plural(count: number, one: string, many: string) { return `${formatCount(count)} ${count === 1 ? one : many}` }

  function queueLinks(value: Overview) {
    const links: QueueLink[] = [
      { label: 'Active', count: value.openTickets, filter: {} },
      { label: 'Unassigned', count: value.unassignedTickets, filter: { assigned: 'unassigned' } },
      { label: 'Urgent', count: value.urgentTickets, filter: { priority: 'urgent' } },
      { label: 'Overdue', count: value.overdueTickets, filter: { overdue: true } },
    ]
    return links.filter((link): link is QueueLink & { count: number } => typeof link.count === 'number')
  }

  function availableCounts(entries: [string, number | undefined][]) {
    return entries.filter((entry): entry is [string, number] => typeof entry[1] === 'number').map(([label, count]) => [label, formatCount(count)])
  }

  function accountFigures(value: Overview, numbers: ProjectNumbers | null) {
    return availableCounts([
      ['Accounts', value.users], ['New · 7 days', value.newUsersThisWeek],
      ['Web users · 30 days', numbers?.webActive30d], ['Active desktops · 7 days', numbers?.desktopsActive7d],
    ])
  }

  function extraFigures(value: Overview, numbers: ProjectNumbers | null, includeAdmins: boolean) {
    return availableCounts([
      ['Beta grants', value.betaUsers], ['Setup incomplete', value.unverifiedUsers], ['Suspended', value.suspendedUsers],
      ['Admin sessions', includeAdmins ? value.activeAdminSessions : undefined], ['New in 30 days', numbers?.newAccounts30d],
      ['Sync vaults', numbers?.syncVaults], ['Accounts with Sync', numbers?.syncLicences],
    ])
  }

  function openQueue(filter: QueueLink['filter']) {
    closeTicket()
    ticketStatusFilter = filter.overdue ? 'overdue' : 'not_closed'
    filtersOpen = !!(filter.priority || filter.assigned)
    ticketPriorityFilter = filter.priority ?? ''
    ticketCategoryFilter = ''
    ticketAssignedFilter = filter.assigned ?? ''
    ticketQuery = ''
    requestedPage = ticketsPage = 1
    void openPage('support')
  }

  async function exportAudit() {
    try {
      const response = await fetch(`${apiURL}/v1/admin/audit/export?${auditQuery()}`, { credentials: 'include' })
      if (!response.ok) throw new Error('The audit export could not be created.')
      const blob = await response.blob()
      if (!me || !canAuditAll) return
      const objectURL = URL.createObjectURL(blob)
      const link = document.createElement('a'); link.href = objectURL; link.download = 'sesame-admin-audit.csv'; link.click()
      URL.revokeObjectURL(objectURL)
    } catch (reason) { showError(reason) }
  }

  function date(value?: string) { return value ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value)) : 'Never' }

  function age(value: string) {
    const minutes = Math.floor((Date.now() - new Date(value).getTime()) / 60000)
    if (!Number.isFinite(minutes) || minutes < 1) return 'just now'
    if (minutes < 60) return `${minutes}m`
    const hours = Math.floor(minutes / 60)
    if (hours < 24) return `${hours}h`
    return `${Math.floor(hours / 24)}d`
  }
</script>

{#snippet sectionButton(id: Page)}
  <button type="button" aria-current={page === id ? 'page' : undefined} onclick={() => openPage(id)}>
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={pageIcons[id]} /></svg>
    {pageNames[id]}
  </button>
{/snippet}

{#if loading}
  <main class="center"><span class="spinner" aria-label="Loading"></span></main>
{:else if !me}
  <main class="auth-shell">
    <section class="auth-panel">
      <div class="brand"><img src="/favicon.svg" alt="" /><span>Sesame</span><small>Administration</small></div>
      {#if isSetup}
        <h1>Secure your admin account</h1><p>Use an authenticator app to add this key, then confirm a current code. MFA is required for every administrator.</p>
        <form onsubmit={completeSetup}>
          <label>Admin email<input value={setupEmail} disabled /></label>
          <label>Authenticator secret<input value={setupSecret} readonly onfocus={(event) => event.currentTarget.select()} /></label>
          <details><summary>Authenticator URI</summary><code class="wrap">{setupURI}</code></details>
          <label>New password<input type="password" bind:value={password} minlength="12" maxlength="1024" autocomplete="new-password" /></label>
          <label>Six-digit code<input bind:value={code} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
          <button type="submit" class="primary" disabled={busy || password.length < 12 || code.length !== 6}>Finish setup</button>
        </form>
      {:else}
        <h1>Admin sign in</h1><p>This is separate from a Sesame website account.</p>
        <form onsubmit={login}>
          <label>Email<input type="email" bind:value={email} autocomplete="username" /></label>
          <label>Password<input type="password" bind:value={password} autocomplete="current-password" /></label>
          <label>Six-digit code<input bind:value={code} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
          <button type="submit" class="primary" disabled={busy || !email || !password || code.length !== 6}>Sign in</button>
        </form>
      {/if}
      {#if error}<p class="message error" role="alert">{error}</p>{/if}
    </section>
  </main>
{:else}
  <div class="app-shell">
    <aside class="sidebar" class:expanded={menuOpen}>
      <div class="brand"><img src="/favicon.svg" alt="" /><span>Sesame</span><small>Administration</small></div>
      <button class="menu-toggle" aria-expanded={menuOpen} aria-controls="admin-sections" onclick={() => { menuOpen = !menuOpen }}>
        <svg width="18" height="18" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="M2 5h16M2 10h16M2 15h16" /></svg>
        Menu
      </button>
      <nav id="admin-sections" aria-label="Admin sections">
        {@render sectionButton('overview')}
        {#if canViewSupport}{@render sectionButton('support')}{/if}
        {#if canUsers}{@render sectionButton('users')}{/if}
        {#if canFlags}{@render sectionButton('flags')}{/if}
        {#if canViewReleases}{@render sectionButton('releases')}{/if}
        {#if canPlans}{@render sectionButton('plans')}{/if}
        {#if canViewAdmins}{@render sectionButton('admins')}{/if}
        {@render sectionButton('audit')}
        {#if canSystem}{@render sectionButton('system')}{/if}
      </nav>
      <div class="admin-self"><strong>{me.email}</strong><span>{roleLabel(me.role)}</span><button disabled={signingOut} onclick={logout}>Sign out</button></div>
    </aside>
    <main class="content" class:reading={page === 'support' && !!selectedTicket}>
      <header class="page-head">
        <h1 id="page-title" tabindex="-1">{pageNames[page]}</h1>
        {#if page === 'support' && canSupport}
          <button class="manage-replies" aria-expanded={repliesOpen} onclick={() => { repliesOpen = !repliesOpen }}>Saved replies</button>
        {/if}
      </header>
      {#if error}<p class="message error" role="alert">{error}</p>{/if}
      {#if notice}<p class="message success" role="status">{notice}</p>{/if}

      {#if page === 'overview'}
        {#if queue.length || canSystem}
          <div class="operations">
            {#if queue.length}
              <section class="panel queue-summary" aria-labelledby="queue-title">
                <h2 id="queue-title">Support queue</h2>
                <div class="queue-counts">
                  {#each queue as link (link.label)}
                    <button class:urgent={(link.filter.priority || link.filter.overdue) && link.count > 0}
                      aria-label={plural(link.count, link.label.toLowerCase() + ' ticket', link.label.toLowerCase() + ' tickets')}
                      onclick={() => openQueue(link.filter)}>
                      <strong>{formatCount(link.count)}</strong>{link.label}
                    </button>
                  {/each}
                </div>
              </section>
            {/if}
            {#if canSystem}
              {#key pageTurn}
                <OverviewHealth onOpen={() => openPage('system')} />
              {/key}
            {/if}
          </div>
        {/if}
        {#if overviewLoading}<p role="status" class="empty">Loading totals…</p>{/if}
        {#if figures.length || (canUsers && projectNumbers)}
          <section class="panel activity" aria-labelledby="activity-title">
            <h2 id="activity-title">Account activity</h2>
            <dl class="figures">
              {#each figures as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{figure[1]}</dd></div>{/each}
            </dl>
            {#if projectNumbers}<ProjectNumbersPanel numbers={projectNumbers} />{/if}
            {#if secondary.length || projectNumbers}
              <details class="breakdown">
                <summary>More details</summary>
                <dl>
                  {#each secondary as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{figure[1]}</dd></div>{/each}
                </dl>
                {#if projectNumbers}
                  <div class="project-breakdown">
                    {#each [['Desktops by platform', projectNumbers.platforms, 'platform'], ['Desktops by app version', projectNumbers.versions, 'version']] as const as [title, rows, kind] (title)}
                      <div>
                        <h3>{title}</h3>
                        {#if rows.length === 0}<p class="empty">No linked desktops.</p>{/if}
                        {#each rows as row (row.name)}<div class="compact-row"><span>{desktopLabel(row.name, kind)}</span><span>{formatCount(row.count)}</span></div>{/each}
                      </div>
                    {/each}
                  </div>
                {/if}
              </details>
            {/if}
          </section>
        {/if}
        {#if canUsers && projectNumbersUnavailable}<p class="message error">Activity history is unavailable.</p>{/if}
      {:else if page === 'support'}
        <p class="sr-only" role="status" aria-live="polite" aria-atomic="true" aria-label="Support status">{supportAnnouncement}</p>
        {#if queueError}
          <div class="section-head">
            <p class="message error" role="alert">{queueError}</p>
            <button onclick={() => loadTickets()} disabled={queueLoading}>Retry queue</button>
          </div>
        {/if}
        <div class="queue-tools">
          <div class="queue-search">
            <input id="ticket-search" type="search" aria-label="Search tickets" placeholder="Search tickets" bind:value={ticketQuery} oninput={onTicketSearch} />
            <select aria-label="Filter by status" bind:value={ticketStatusFilter} onchange={filterTickets}><option value="">All statuses</option><option value="not_closed">Not closed</option>{#if canViewSupport}<option value="overdue">Overdue</option>{/if}<option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option></select>
            <button aria-expanded={filtersOpen} aria-controls="ticket-filters" onclick={() => { filtersOpen = !filtersOpen }}>
              <svg width="17" height="17" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="M2 6h4m4 0h8M2 14h8m4 0h4"/><circle cx="8" cy="6" r="2"/><circle cx="12" cy="14" r="2"/></svg>
              Filters{#if filterCount} · {filterCount}{/if}
            </button>
            {#if queueLoading}
              <span>Loading…</span>
            {:else if !queueError}
              <span>{plural(ticketTotal, 'ticket', 'tickets')}{#if ticketsPages > 1} · page {ticketsPage} of {ticketsPages}{/if}</span>
            {/if}
            {#if ticketsPages > 1}<button onclick={() => changeTicketsPage(ticketsPage - 1)} disabled={queueLoading || ticketsPage <= 1}>Prev</button><button onclick={() => changeTicketsPage(ticketsPage + 1)} disabled={queueLoading || ticketsPage >= ticketsPages}>Next</button>{/if}
          </div>
          <div id="ticket-filters" hidden={!filtersOpen}>
            <select aria-label="Filter by priority" bind:value={ticketPriorityFilter} onchange={filterTickets}><option value="">All priorities</option><option value="urgent">Urgent</option><option value="high">High</option><option value="normal">Normal</option><option value="low">Low</option></select>
            <select aria-label="Filter by category" bind:value={ticketCategoryFilter} onchange={filterTickets}><option value="">All categories</option>{#each Object.entries(TICKET_CATEGORY_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
            <select aria-label="Filter by assignment" bind:value={ticketAssignedFilter} onchange={filterTickets}><option value="">All assignments</option><option value="unassigned">Unassigned</option><option value={me?.id}>Assigned to me</option></select>
            <button class="quiet-button" onclick={clearFilters}>Clear filters</button>
          </div>
        </div>
        {#if canSupport && repliesOpen}
          <section class="panel saved-replies" aria-label="Saved replies">
            <div class="saved-reply-list">
              {#each savedReplies as saved (saved.id)}
                <div class="saved-reply-row">
                  <div><strong>{saved.title}</strong><small>{saved.body}</small></div>
                  <button onclick={() => editSavedReply(saved)}>Edit</button>
                  <button class="danger" onclick={() => { pending = `saved-reply:${saved.id}` }} disabled={pending === `saved-reply:${saved.id}`}>Delete</button>
                </div>
                {#if pending === `saved-reply:${saved.id}`}
                  <ConfirmRow message={`Delete the saved reply "${saved.title}"? Staff can no longer insert it into a reply.`} action="Delete saved reply" busy={confirmBusy} onConfirm={() => deleteSavedReply(saved)} onCancel={cancelPending} />
                {/if}
              {/each}
              {#if savedReplies.length === 0}<p class="empty">No saved replies yet.</p>{/if}
            </div>
            <label>Saved reply title<input bind:value={savedReplyTitle} maxlength="120" /></label>
            <label>Saved reply body<textarea bind:value={savedReplyBody} maxlength="8000"></textarea></label>
            <div class="reply-actions">
              <button class:primary={!selectedTicket} onclick={saveSavedReply} disabled={savedReplyBusy || !savedReplyTitle.trim() || !savedReplyBody.trim()}>{editingSavedReplyID ? 'Save changes' : 'Create saved reply'}</button>
              {#if editingSavedReplyID}<button onclick={clearSavedReplyForm}>Cancel</button>{/if}
            </div>
          </section>
        {/if}
        <div class="split-view support-split" class:has-detail={selectedTicket}>
          <section class="table-panel">
            <table>
              <thead><tr><th>Subject</th>{#if !selectedTicket}<th>Requester</th>{/if}<th>Status</th><th class="ticket-priority">Priority</th><th>First reply</th><th>Age</th><th>Updated</th></tr></thead>
              <tbody>
                {#each tickets as ticket (ticket.id)}
                  <tr id={'ticket-' + ticket.id} role="button" aria-current={selectedTicket?.id === ticket.id ? 'true' : undefined} tabindex="0" class:active={selectedTicket?.id === ticket.id} aria-label={`Open ticket ${ticket.subject} from ${requesterName(ticket)}`} onclick={() => inspectTicket(ticket.id)} onkeydown={(event) => activateRow(event, () => inspectTicket(ticket.id))}>
                    <td>
                      <strong>{ticket.subject}</strong>
                      {#if selectedTicket}
                        <small class="ticket-requester">{requesterName(ticket)}</small>
                      {:else}
                        <small class="ticket-meta"><span>{TICKET_CATEGORY_LABELS[ticket.category]}</span> · <span>{plural(ticket.messageCount, 'message', 'messages')}</span></small>
                      {/if}
                    </td>
                    {#if !selectedTicket}<td class="ticket-contact">{requesterName(ticket)}</td>{/if}
                    <td class="ticket-status"><span class="badge" data-status={ticket.status}>{sentenceCase(ticket.status)}</span></td>
                    <td class="ticket-priority"><span class="badge" data-priority={ticket.priority}>{sentenceCase(ticket.priority)}</span></td>
                    <td class="first-reply" class:late={ticket.slaBreached && !ticket.firstResponseAt}><span class:overdue={ticket.slaBreached && !ticket.firstResponseAt}>{firstReplyLabel(ticket)}</span></td>
                    <td class="ticket-age">{age(ticket.createdAt)}</td>
                    <td><time datetime={ticket.updatedAt}>{date(ticket.updatedAt)}</time></td>
                  </tr>
                {/each}
              </tbody>
            </table>
            {#if tickets.length === 0 && !queueLoading && !queueError}<p class="empty">{ticketQuery || filterCount || ticketStatusFilter ? 'No tickets match these filters.' : 'No tickets yet.'}</p>{/if}
          </section>
          {#if selectedTicket}
            {#key selectedTicket.id}
              <aside class="detail support-detail" aria-labelledby="ticket-subject">
                <div class="detail-head">
                  <button aria-label="Back to queue" onclick={returnToQueue}>Back to queue</button>
                  <h2 tabindex="-1" use:focusField id="ticket-subject">{selectedTicket.subject}</h2>
                </div>
                <dl class="ticket-byline">
                  <div><dt class="sr-only">Requester</dt><dd><bdi>{requesterName(selectedTicket)}</bdi>{#if !selectedTicket.accountId && !selectedTicket.email}<small class="unverified">anonymous</small>{:else if !selectedTicket.accountId}<small class="unverified">not verified</small>{:else if !selectedTicket.email}<small class="unverified">no email</small>{/if}</dd></div>
                  {#if !canSupport}
                    <div><dt>Assigned to</dt><dd>{assigneeEmail(selectedTicket.assignedAdminId) || 'Unassigned'}</dd></div>
                    <div><dt>Status</dt><dd>{sentenceCase(selectedTicket.status)}</dd></div>
                    <div><dt>Priority</dt><dd>{sentenceCase(selectedTicket.priority)}</dd></div>
                  {/if}
                  {#if selectedTicket.category === 'abuse' && !selectedTicket.abuseDecisionOutcome}
                    <div><dt class="sr-only">Review</dt><dd>{selectedTicket.status === 'closed' ? 'Closed without a decision' : 'Awaiting decision'}</dd></div>
                  {/if}
                </dl>
                {#if canSupport}
                  <div class="action-grid">
                    <select disabled={draft.posting} aria-label="Ticket status" value={selectedTicket.status} onchange={(event) => setTicketStatus(event.currentTarget)}>
                      <option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option>
                    </select>
                    <select disabled={draft.posting} aria-label="Ticket priority" value={selectedTicket.priority} onchange={(event) => setTicketPriority(event.currentTarget)}>
                      <option value="low">Low</option><option value="normal">Normal</option><option value="high">High</option><option value="urgent">Urgent</option>
                    </select>
                    <select class="assign-select" value={selectedTicket.assignedAdminId || ''} onchange={(event) => setTicketAssignment(event.currentTarget)} disabled={draft.posting} aria-label="Assigned administrator">
                      <option value="">Unassigned</option>
                      {#if selectedTicket.assignedAdminId && !assignees.some((person) => person.id === selectedTicket?.assignedAdminId)}
                        <option value={selectedTicket.assignedAdminId}>{selectedTicket.assignedAdminId}</option>
                      {/if}
                      {#each assignees as assignee (assignee.id)}
                        <option value={assignee.id}>{assignee.email}</option>
                      {/each}
                    </select>
                  </div>
                {/if}
                <details class="ticket-info">
                  <summary>Ticket details</summary>
                  <dl>
                    <div><dt>Category</dt><dd>{TICKET_CATEGORY_LABELS[selectedTicket.category]}</dd></div>
                    {#if selectedTicket.accountId}<div><dt>Account</dt><dd>{selectedTicket.linkedDevices?.length ? `Linked desktop: ${selectedTicket.linkedDevices.map((device) => device.name).join(', ')}` : 'Signed in, no desktop currently linked'}</dd></div>{:else}<div><dt>Account</dt><dd>{selectedTicket.category === 'abuse' && !selectedTicket.email ? 'Anonymous report' : 'Guest request'}</dd></div>{/if}
                    <div><dt>Created</dt><dd>{date(selectedTicket.createdAt)}</dd></div>
                    <div><dt>Updated</dt><dd>{date(selectedTicket.updatedAt)}</dd></div>
                    {#if selectedTicket.appVersion}<div><dt>App version</dt><dd>{selectedTicket.appVersion}</dd></div>{/if}
                    {#if selectedTicket.diagnosticCode}<div><dt>Diagnostic</dt><dd><code>{selectedTicket.diagnosticCode}</code></dd></div>{/if}
                    {#if selectedTicket.browserIntegration}<div><dt>Browser integration</dt><dd>{selectedTicket.browserIntegration}</dd></div>{/if}
                    {#if selectedTicket.requestId}<div><dt>Request ID</dt><dd><code>{selectedTicket.requestId}</code></dd></div>{/if}
                    {#if selectedTicket.firstResponseAt}<div><dt>First response</dt><dd>{date(selectedTicket.firstResponseAt)}</dd></div>{/if}
                    <div><dt>First reply target</dt><dd class:overdue={selectedTicket.slaBreached}>{firstReplyLabel(selectedTicket)}</dd></div>
                    {#if selectedTicket.queuePosition}<div><dt>Active queue position</dt><dd>{selectedTicket.queuePosition}</dd></div>{/if}
                    {#if ticketMail}
                      <div><dt>Receipt emails</dt><dd>{ticketMail.deliveryConfigured ? 'On' : 'Off'}</dd></div>
                      <div><dt>Staff alerts</dt><dd>{ticketMail.staffNotifyConfigured && ticketMail.deliveryConfigured ? 'On' : 'Off'}</dd></div>
                    {/if}
                  </dl>
                </details>
                {#if projectProfile && billingConfigured && canUsers && selectedTicket.category === 'billing' && selectedTicket.accountId}
                  <BillingFacts accountId={selectedTicket.accountId} heading="Billing for this account" />
                {/if}
                {#if selectedTicket.diagnosticReportCode}
                  <section class="ticket-report" aria-labelledby="ticket-report-title">
                    <h3 id="ticket-report-title">Diagnostics report</h3>
                    {#if !canReadDiagnostics}
                      <p class="empty">A diagnostics report is linked, and your role cannot open it.</p>
                    {:else if ticketReportFailed}
                      <p class="empty">The diagnostics report could not be loaded.</p>
                    {:else if ticketReport}
                      <p class="report-tie">{reportTieSentence(ticketReport)}</p>
                      {#if reportAccountMismatch(selectedTicket, ticketReport)}<p class="message error">{reportAccountMismatch(selectedTicket, ticketReport)}</p>{/if}
                      <details>
                        <summary>Report details</summary>
                        <dl aria-label="Report details">
                          <div><dt>Report code</dt><dd><code>{ticketReport.reportCode}</code></dd></div>
                          <div><dt>App version</dt><dd>{ticketReport.appVersion}</dd></div>
                          <div><dt>Platform</dt><dd>{reportPlatform(ticketReport)}</dd></div>
                          {#if ticketReport.syncState}<div><dt>Sync state</dt><dd>{sentenceCase(ticketReport.syncState)}</dd></div>{/if}
                          {#if ticketReport.droppedLines > 0}<div><dt>Log lines left out</dt><dd>{formatCount(ticketReport.droppedLines)}</dd></div>{/if}
                          <div><dt>Sent</dt><dd>{date(ticketReport.createdAt)}</dd></div>
                          <div><dt>Deleted after</dt><dd>{date(ticketReport.expiresAt)}</dd></div>
                        </dl>
                        {#if ticketReport.events.length === 0}
                          <p class="empty">The report holds no events.</p>
                        {:else}
                          <h4 id="ticket-report-counts">Events by code</h4>
                          <ul class="report-counts" aria-labelledby="ticket-report-counts">
                            {#each reportCodeCounts(ticketReport.events) as [code, count] (code)}<li><code>{code}</code> <span>{formatCount(count)}</span></li>{/each}
                          </ul>
                          <h4 id="ticket-report-events">Events, newest first</h4>
                          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
                          <ol class="report-events" aria-labelledby="ticket-report-events" tabindex="0">
                            {#each reportEventsNewestFirst(ticketReport.events) as event, index (index)}
                              <li data-level={event.level}><strong>{event.code}</strong><small><span>{event.operation}</span> · <span>{sentenceCase(event.level)}</span> · <span>{eventTime(event.timestamp)}</span> · <span>Session {event.session}</span>{#if event.crashSite}<span class="crash-site">Crash site {event.crashSite}</span>{/if}</small></li>
                            {/each}
                          </ol>
                        {/if}
                      </details>
                    {/if}
                  </section>
                {/if}
                <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
                <div class="thread" use:followConversation={selectedTicket.messages.at(-1)?.id} role="region" aria-label="Conversation messages" tabindex="0">
                  {#each selectedTicket.messages as message (message.id)}
                    <article class="thread-message" data-role={message.authorRole}>
                      <div class="message-meta">
                        <div>
                          <strong>{message.authorRole === 'staff' ? 'Staff' : selectedTicket.accountId ? 'Customer' : 'Guest'}</strong>
                          {#if message.authorRole === 'staff'}<bdi>{message.adminEmail}</bdi>{/if}
                        </div>
                        <small>
                          {date(message.createdAt)}
                          {#if message.authorRole === 'staff' && message.emailDeliveryReason}
                            · {deliveryReasonLabel(message.emailDeliveryReason)}
                            {#if message.emailAttempts && (message.emailDeliveryReason === 'pending' || message.emailDeliveryReason === 'failed')}
                              · {plural(message.emailAttempts, 'attempt', 'attempts')}
                            {/if}
                            {#if message.emailNextAttemptAt && message.emailDeliveryReason === 'pending'}
                              · retry {date(message.emailNextAttemptAt)}
                            {/if}
                          {/if}
                        </small>
                      </div>
                      <p>{message.body}</p>
                    </article>
                  {/each}
                </div>
                {#if canSupport && selectedTicket.status !== 'closed'}
                  {#if !selectedTicket.email && !selectedTicket.accountId}
                    <p class="empty">No contact address. Use internal notes.</p>
                  {:else}
                    <div class="reply-composer">
                      {#if savedReplies.length > 0}
                        <select disabled={draft.posting} aria-label="Insert a saved reply" onchange={(event) => { useSavedReply(event.currentTarget.value); event.currentTarget.value = '' }}>
                          <option value="">Insert saved reply…</option>
                          {#each savedReplies as saved (saved.id)}<option value={saved.id}>{saved.title}</option>{/each}
                        </select>
                      {/if}
                      {#if replyTooLong}<p class="message error" role="alert">This saved reply would exceed 8,000 characters.</p>{/if}
                      <textarea aria-label="Reply to user" bind:this={replyEditor} oninput={() => { replyTooLong = false }} disabled={draft.posting} bind:value={draft.reply} placeholder="Leave out passwords, codes and vault data." maxlength="8000"></textarea>
                      {#if !selectedTicket.accountId}<p class="reply-boundary">Confirm account changes through sign-in or the address on file.</p>{/if}
                      <div class="reply-actions">
                        <span class="field-help">
                          {#if selectedTicket.accountId}
                            Visible in their account.
                          {:else if ticketMail && !ticketMail.deliveryConfigured}
                            Email is off. No guest link will be sent.
                          {:else}
                            Guests get a link by email if delivery succeeds.
                          {/if}
                        </span>
                        <button class="primary" onclick={() => postToTicket('reply')} disabled={draft.posting || !draft.reply.trim()}>Post reply</button>
                      </div>
                    </div>
                  {/if}
                {/if}
                {#if selectedTicket.category === 'abuse' && (selectedTicket.abuseDecisionOutcome || (canSupport && selectedTicket.status !== 'closed'))}
                  <h3>Abuse decision</h3>
                  {#if selectedTicket.abuseDecisionOutcome}
                    <p class="empty">Decision recorded: {ABUSE_DECISION_OUTCOME_LABELS[selectedTicket.abuseDecisionOutcome] ?? selectedTicket.abuseDecisionOutcome}{#if selectedTicket.abuseDecidedAt} · {date(selectedTicket.abuseDecidedAt)}{/if}.</p>
                    {#if selectedTicket.abuseDecisionOutcome === 'referred'}
                      {#if selectedTicket.abuseReleasedAt}
                        <p class="empty">Released {date(selectedTicket.abuseReleasedAt)}.</p>
                      {:else if pending === `release-report:${selectedTicket.id}`}
                        <ConfirmRow message="Release this report? It's deleted 90 days after it's closed or released, whichever is later, or when its reporter deletes their account. You can't hold it again." action="Release report" busy={draft.posting} onConfirm={releaseReport} onCancel={cancelPending} />
                      {:else}
                        <p class="empty">Kept until staff release it.</p>
                        {#if canSupport}<button disabled={draft.posting} onclick={() => { cancelPending(); pending = `release-report:${selectedTicket!.id}` }}>Release report</button>{/if}
                      {/if}
                    {/if}
                  {:else if canSupport && selectedTicket.status !== 'closed'}
                    <div class="reply-composer">
                      <label>Outcome<select aria-label="Abuse decision outcome" disabled={draft.posting} bind:value={draft.outcome}><option value="" disabled>Choose an outcome</option>{#each Object.entries(ABUSE_DECISION_OUTCOME_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                      <textarea aria-label="Decision explanation" disabled={draft.posting} bind:value={draft.summary} placeholder="Explain why without sharing private data." minlength="10" maxlength="2000"></textarea>
                      <div class="reply-actions">
                        <span class="field-help">{selectedTicket.email ? 'Includes appeal options.' : 'No email will be sent.'}</span>
                        <button class:primary={!selectedTicket.email && !selectedTicket.accountId} onclick={() => postToTicket('decision')} disabled={draft.posting || !draft.outcome || draft.summary.trim().length < 10}>{selectedTicket.email ? 'Send decision' : 'Record decision'}</button>
                      </div>
                    </div>
                  {/if}
                {/if}
                <details class="staff-notes">
                  <summary>Internal notes{#if selectedTicket.notes.length} · {selectedTicket.notes.length}{/if}</summary>
                  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
                  <div class="thread" role="region" aria-label="Internal notes list" tabindex="0">
                    {#each selectedTicket.notes as note (note.id)}
                      <article class="thread-message note">
                        <div class="message-meta"><strong>{note.adminEmail}</strong><small>{date(note.createdAt)}</small></div>
                        <p>{note.body}</p>
                      </article>
                    {/each}
                    {#if selectedTicket.notes.length === 0 && !canSupport}<p class="empty">No notes yet.</p>{/if}
                  </div>
                  {#if canSupport}
                    <div class="reply-composer">
                      <textarea aria-label="Internal note" disabled={draft.posting} bind:value={draft.note} placeholder="Staff only." maxlength="4000"></textarea>
                      <div class="reply-actions"><button onclick={() => postToTicket('notes')} disabled={draft.posting || !draft.note.trim()}>Add note</button></div>
                    </div>
                  {/if}
                </details>
              </aside>
            {/key}
          {/if}
        </div>
      {:else if page === 'users'}
        <form class="toolbar" onsubmit={findUser}><input class="search" type="search" aria-label="Find a user" placeholder="Username, full email address or account id" autocomplete="off" bind:value={userQuery} /><button class="primary" type="submit" disabled={!userQuery.trim()}>Find</button></form>
        {#if lookupState === 'done' && users.length === 0}<p class="empty">No account has that username, email address or id.</p>{/if}
        <div class="split-view user-results">
          {#if users.length}
            <section class="table-panel">
              <table>
                <thead><tr><th>Account</th><th>Beta</th><th>Sessions</th><th>Devices</th><th>Status</th></tr></thead>
                <tbody>
                  {#each users as user (user.id)}
                    <tr tabindex="0" onclick={() => inspectUser(user.id)} onkeydown={(event) => activateRow(event, () => inspectUser(user.id))}>
                      <td><strong>{accountName(user)}</strong><small>{user.username ? user.email || 'No recovery email' : user.emailVerified ? 'Verified' : 'Unverified'}</small></td>
                      <td><span aria-hidden="true">Beta</span>{user.betaAccess ? user.ready ? 'Eligible' : 'Pending verification' : 'Not granted'}</td>
                      <td><span aria-hidden="true">Sessions</span>{user.sessionCount}</td>
                      <td><span aria-hidden="true">Devices</span>{user.deviceCount}</td>
                      <td>{user.suspendedAt ? 'Suspended' : 'Active'}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </section>
          {/if}
          {#if selectedUser}<aside class="detail"><div class="detail-head"><h2>{accountName(selectedUser)}</h2><button aria-label="Close details" onclick={() => { selectedUser = null; cancelPending() }}>×</button></div><dl><div><dt>Created</dt><dd>{date(selectedUser.createdAt)}</dd></div>{#if selectedUser.username}<div><dt>Username</dt><dd>{selectedUser.username}</dd></div><div><dt>Recovery email</dt><dd>{selectedUser.email ? `${selectedUser.email}${selectedUser.emailVerified ? '' : ', not confirmed'}` : 'None'}</dd></div>{:else}<div><dt>Email</dt><dd>{selectedUser.emailVerified ? 'Verified' : 'Not verified'}</dd></div>{/if}</dl>
            {#if selectedUser.betaAccess && !selectedUser.ready}<p class="message error">Beta is granted but inactive until this email address is verified. Downloads and desktop linking remain blocked.</p>{/if}
            {#if canEditUsers}<div class="action-grid"><button onclick={() => userAction('beta', selectedUser!.betaAccess ? 'DELETE' : 'POST')} disabled={busy}>{selectedUser.betaAccess ? 'Revoke beta' : 'Grant beta'}</button><button onclick={() => { cancelPending(); pending = 'user-sessions' }} disabled={busy || pending === 'user-sessions'}>Revoke sessions</button><button onclick={() => { cancelPending(); pending = 'user-warn' }} disabled={busy || pending === 'user-warn'}>Warn</button>{#if selectedUser.mailbox}{#if selectedUser.mailbox.outboundEnabled}<button onclick={openPauseMail} disabled={busy || pending === 'user-pause-mail'}>Pause outgoing mail</button>{:else if mayLift(selectedUser, 'mail-outbound')}<button onclick={() => { cancelPending(); pending = 'user-resume-mail' }} disabled={busy || pending === 'user-resume-mail'}>Resume outgoing mail</button>{#if withheldEnd(selectedUser, 'mail-outbound')}<button onclick={() => openExtend('mail-outbound')} disabled={busy || pending === 'extend-mail-outbound'}>Extend mail pause</button>{/if}{/if}{/if}{#if mayLift(selectedUser, 'suspend')}<button onclick={toggleUserSuspension} disabled={busy || pending === 'user-suspend'}>{selectedUser.suspendedAt ? 'Unsuspend' : 'Suspend'}</button>{#if withheldEnd(selectedUser, 'suspend')}<button onclick={() => openExtend('suspend')} disabled={busy || pending === 'extend-suspend'}>Extend suspension</button>{/if}{/if}{#if me.role === 'super'}<button class="danger" onclick={() => { cancelPending(); pending = 'user-delete' }} disabled={busy || pending === 'user-delete'}>Delete account</button>{/if}</div>
              {#if pending === 'user-sessions'}
                <ConfirmRow message={`Sign ${accountName(selectedUser)} out of every website session? They can sign in again.`} action="Revoke all sessions" busy={confirmBusy || busy} onConfirm={() => confirmUserAction('sessions', 'DELETE')} onCancel={cancelPending} />
              {:else if pending === 'user-suspend'}
                <ConfirmRow message={`Suspend ${accountName(selectedUser)}? ${suspendReason === REASON_WITHHELD ? 'Every website session ends now. The person will be told, and it ends by itself.' : `Every website session ends now, and the account stays suspended until someone unsuspends it. ${statementDelivery(selectedUser, 'suspend')}`}`} action="Suspend account" busy={confirmBusy || busy} ready={suspendReason !== '' && (suspendReason !== REASON_WITHHELD || endInRange(restrictionEnd, FIRST_LIMIT))} onConfirm={() => confirmUserAction('suspend', 'POST', restrictionPayload(suspendReason, suspendSource, suspendDetails))} onCancel={cancelPending}>
                  <label class="confirm-field">Reason<select bind:value={suspendReason}><option value="" disabled>Choose a reason</option>{#each choosableReasons(SUSPEND_REASON_LABELS, me.role) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                  {#if suspendReason === REASON_WITHHELD}
                    <EndField bind:value={restrictionEnd} limit={FIRST_LIMIT} hint="At most 48 hours from now." />
                  {:else if suspendReason && suspendReason !== 'person_asked'}
                    <label class="confirm-field">How this was found<select bind:value={suspendSource}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                    <label class="confirm-field">Facts for the email, optional<textarea bind:value={suspendDetails} maxlength="1500" rows="3" placeholder="Optional facts included in the statement of reasons email."></textarea></label>
                  {/if}
                </ConfirmRow>
              {:else if pending === 'user-warn'}
                <ConfirmRow message={`${accountHasMail(selectedUser) ? 'Email' : 'Send'} ${accountName(selectedUser)} a warning${accountHasMail(selectedUser) ? '' : ' in the portal'}? It names the reason and says outgoing mail or the account can be stopped next.`} action="Send warning" busy={confirmBusy || busy} ready={warnReason !== ''} onConfirm={() => confirmUserAction('warn', 'POST', { reason: warnReason })} onCancel={cancelPending}>
                  <label class="confirm-field">Reason, shown in the warning<select bind:value={warnReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(WARNING_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                </ConfirmRow>
              {:else if pending === 'user-pause-mail'}
                <ConfirmRow message={`Pause outgoing mail for ${selectedUser.mailbox?.address ?? accountName(selectedUser)}? Mail to them still arrives. ${pauseReason === REASON_WITHHELD ? 'The person will be told, and it ends by itself.' : statementDelivery(selectedUser, 'pause')}`} action="Pause outgoing mail" busy={confirmBusy || busy} ready={pauseReason !== '' && (pauseReason !== REASON_WITHHELD || endInRange(restrictionEnd, FIRST_LIMIT))} onConfirm={() => confirmUserAction('mail-outbound', 'POST', restrictionPayload(pauseReason, pauseSource, pauseDetails))} onCancel={cancelPending}>
                  <label class="confirm-field">Reason<select bind:value={pauseReason}><option value="" disabled>Choose a reason</option>{#each choosableReasons(OUTBOUND_PAUSE_REASON_LABELS, me.role) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                  {#if pauseReason === REASON_WITHHELD}
                    <EndField bind:value={restrictionEnd} limit={FIRST_LIMIT} hint="At most 48 hours from now." />
                  {:else if pauseReason && pauseReason !== 'person_asked'}
                    <label class="confirm-field">How this was found<select bind:value={pauseSource}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                    <label class="confirm-field">Facts for the email, optional<textarea bind:value={pauseDetails} maxlength="1500" rows="3" placeholder="Optional facts included in the statement of reasons email."></textarea></label>
                  {/if}
                </ConfirmRow>
              {:else if pending === 'user-resume-mail'}
                <ConfirmRow tone="change" message={`${outboundState(false, selectedUser.mailbox?.outboundPausedReason ?? '')}. Resume outgoing mail for ${selectedUser.mailbox?.address ?? accountName(selectedUser)}?`} action="Resume outgoing mail" busy={confirmBusy || busy} onConfirm={() => confirmUserAction('mail-outbound', 'DELETE')} onCancel={cancelPending} />
              {:else if pending === 'extend-suspend' || pending === 'extend-mail-outbound'}
                {@const measure = pending === 'extend-suspend' ? 'suspend' : 'mail-outbound'}
                {@const end = withheldEnd(selectedUser, measure)}
                <ConfirmRow message={`Extend the ${measure === 'suspend' ? 'suspension of' : 'mail pause for'} ${accountName(selectedUser)}? It now ends ${date(end)}. The person will be told the new end.`} action={measure === 'suspend' ? 'Extend suspension' : 'Extend mail pause'} busy={confirmBusy || busy} ready={endInRange(restrictionEnd, EXTEND_LIMIT, end)} onConfirm={() => extendRestriction(measure)} onCancel={cancelPending}>
                  <EndField bind:value={restrictionEnd} limit={EXTEND_LIMIT} hint="Later than the current end, at most 30 days from now." />
                </ConfirmRow>
              {:else if pending === 'user-delete'}
                <ConfirmRow message={`Delete ${accountName(selectedUser)} permanently? This removes the account and cannot be undone.`} action="Delete permanently" busy={confirmBusy || busy} onConfirm={deleteUser} onCancel={cancelPending} />
              {/if}
            {/if}
            {#if withheldEnd(selectedUser, 'suspend')}<div class="compact-row"><div><strong>Suspended</strong><small>{SUSPEND_REASON_LABELS[REASON_WITHHELD]}</small><small>Started {date(selectedUser.suspendedAt ?? '')}</small><small>Ends {date(withheldEnd(selectedUser, 'suspend'))}</small><small>{extensionCount(selectedUser.suspensionExtensions)}</small></div></div>{/if}
            {#if selectedUser.mailbox}<div class="compact-row"><div><strong>Mail</strong><small>{selectedUser.mailbox.address}</small><small>{outboundState(selectedUser.mailbox.outboundEnabled, selectedUser.mailbox.outboundPausedReason)}</small>{#if withheldEnd(selectedUser, 'mail-outbound')}<small>Started {date(selectedUser.mailbox.outboundPausedAt ?? '')}</small><small>Ends {date(withheldEnd(selectedUser, 'mail-outbound'))}</small><small>{extensionCount(selectedUser.mailbox.outboundPauseExtensions)}</small>{/if}</div></div>{/if}
            {#if canOwnerRelease}<div class="compact-row owner-release"><div><strong>Owner update ring</strong><small>Grants this verified beta account owner-channel updates as well as beta updates. It does not publish a release.</small></div><button onclick={publishToOwnerDevices}>Add to owner update ring</button></div>{/if}
            <h3>Sync licences</h3>
            {#if selectedUser.licences?.length}
              {#each selectedUser.licences as licence (licence.id)}
                <div class="compact-row"><div><strong>{licence.source === 'billing' ? 'Billing' : licence.source === 'refund' ? 'Kept after a refund' : 'Manual'}</strong><small>{licenceState(licence)}</small><small>{licence.expiresAt ? `End date ${date(licence.expiresAt)}` : 'No end date'}</small>{#if licence.source === 'billing'}<small>This licence follows the person's Stripe subscription.</small>{/if}</div>{#if canWriteLicences && (licence.source === 'manual' || licence.source === 'refund') && isLiveLicence(licence)}<button class="danger" onclick={() => { cancelPending(); pending = 'licence-end' }} disabled={busy || pending === 'licence-end'}>End Sync</button>{/if}</div>
              {/each}
            {:else}<p class="empty">No Sync licences.</p>{/if}
            {#if canWriteLicences}
              {#if pending === 'licence-end' && liveEndableLicence}
                <ConfirmRow message={`End the Sync licences granted by hand or kept after a refund for ${accountName(selectedUser)}? Unless they also pay for Sync, their devices stop uploading changes but can still download the synced vault. The change is written to the audit log.`} action="End Sync" busy={confirmBusy || busy} onConfirm={() => confirmUserAction('sync-licence', 'DELETE')} onCancel={cancelPending} />
              {:else if pending === 'licence-grant'}
                <ConfirmRow tone="change" message={`Grant Sesame Sync to ${accountName(selectedUser)} by hand? It lasts until the end date, or until someone ends it if you leave the date empty. The change is written to the audit log.`} action="Grant Sync" busy={confirmBusy || busy} onConfirm={grantSync} onCancel={cancelPending}>
                  <label class="confirm-field">End date, optional<input type="date" bind:value={licenceEnd} /></label>
                </ConfirmRow>
              {:else if !liveManualLicence}
                <div class="action-grid"><button onclick={() => { cancelPending(); pending = 'licence-grant' }} disabled={busy}>Grant Sync</button></div>
              {/if}
            {/if}
            {#if projectProfile && billingConfigured}<BillingFacts accountId={selectedUser.id} refresh={billingRefresh} />{/if}
            {#if canWriteLicences && projectProfile && billingConfigured}
              <h3>Refund</h3>
              {#if pending === 'refund' && refundPreviewError}
                <p class="message error">{refundPreviewError}</p>
                <div class="action-grid"><button onclick={cancelPending}>Close</button></div>
              {:else if pending === 'refund' && !refundPreview}
                <p class="empty">Loading the latest payment…</p>
              {:else if pending === 'refund' && refundPreview && refundBlocked(refundPreview)}
                <p class="empty">{refundBlocked(refundPreview)}</p>
                <div class="action-grid"><button onclick={cancelPending}>Close</button></div>
              {:else if pending === 'refund' && refundPreview}
                <ConfirmRow message={`Refund the latest payment of ${accountName(selectedUser)}, ${refundPaymentLine(refundPreview)}? The subscription is cancelled so it never charges again, the person gets an email that names the amount, and the refund is written to the audit log.`} action="Refund payment" busy={confirmBusy || busy} ready={refundReason !== '' && refundAction !== ''} onConfirm={refundLatest} onCancel={cancelPending}>
                  <fieldset class="confirm-field refund-choice">
                    <legend>Sync after the refund</legend>
                    <label class="check"><input type="radio" name="refund-action" value="refund_keep" bind:group={refundAction} disabled={!refundPreview.canKeepSync} /> {refundPreview.canKeepSync ? `Keep Sync until the paid period ends, ${date(refundPreview.periodEnd)}` : 'Keep Sync is not possible, because the paid period has no end in the future'}</label>
                    <label class="check"><input type="radio" name="refund-action" value="refund_end" bind:group={refundAction} /> End the plan now</label>
                  </fieldset>
                  <label class="confirm-field">Reason, shown only to staff<select bind:value={refundReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(REFUND_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                </ConfirmRow>
              {:else}
                <div class="action-grid"><button onclick={openRefund} disabled={busy}>Refund the latest payment</button></div>
              {/if}
            {/if}
            <h3>Website sessions</h3>{#if selectedUser.sessions?.length}{#each selectedUser.sessions as session (session.id)}<div class="compact-row"><div><strong>{session.label}</strong><small>{date(session.lastSeenAt)}</small></div></div>{/each}{:else}<p class="empty">No active sessions.</p>{/if}
            <h3>Connected devices</h3>{#if selectedUser.devices?.length}{#each selectedUser.devices as device (device.id)}<div class="compact-row"><div><strong>{device.name}</strong><small>{date(device.connectedAt)}</small></div>{#if canEditUsers}<button class="danger" onclick={() => { cancelPending(); pending = `user-device:${device.id}` }} disabled={busy || pending === `user-device:${device.id}`}>Revoke</button>{/if}</div>
              {#if pending === `user-device:${device.id}`}
                <ConfirmRow message={`Revoke ${device.name}? The desktop is disconnected from this account and has to be linked again.`} action="Revoke device" busy={confirmBusy || busy} onConfirm={() => confirmUserAction(`devices/${device.id}`, 'DELETE')} onCancel={cancelPending} />
              {/if}
            {/each}{:else}<p class="empty">No connected devices.</p>{/if}
          </aside>{/if}
          {#if canEditUsers}<SignUpInvites {inviteCreation} {mailTestInvites} {date} {showError} disabled={busy} />{/if}
        </div>
      {:else if page === 'flags'}
        <section class="panel"><p>Changes apply immediately and appear in the audit log.</p>
          {#each flags as flag (flag.key)}
            {@const testRegistration = flag.key === 'registration_mode' && mailTestRegistration}
            {@const label = testRegistration ? 'Mail test registration' : flagCopy(flag.key).label}
            {@const effect = !testRegistration ? flagCopy(flag.key).effect : flag.value === 'invite'
              ? 'Pausing stops new sign-ups. Existing accounts keep working.'
              : 'Monitoring flags this pause until you resume. Existing accounts keep working.'}
            <div class="setting-row">
              <div><strong>{label}</strong>{#if effect}<small>{effect}</small>{/if}<small>Updated {date(flag.updatedAt)}</small></div>
              {#if flag.key === 'registration_mode'}
                {@const current = testRegistration && flag.value !== 'invite' ? 'closed' : flag.value}
                <select aria-label={`${label} setting`} value={stagedFlag?.key === flag.key ? stagedFlag.value : current} onchange={(event) => stageFlag(flag, current, event.currentTarget)} disabled={!canEditFlags || confirmBusy}>
                  {#if testRegistration}
                    <option value="closed">Paused</option>
                    <option value="invite">Invitation only</option>
                  {:else}
                    {#each Object.entries(REGISTRATION_LABELS) as [value, name] (value)}<option {value}>{name}</option>{/each}
                  {/if}
                </select>
              {:else}
                <select aria-label={`${flagCopy(flag.key).label} setting`} value={flag.value} onchange={(event) => setFlag(flag, event.currentTarget)} disabled={!canEditFlags}><option value="false">Off</option><option value="true">On</option></select>
              {/if}
            </div>
            {#if stagedFlag?.key === flag.key}
              {#if testRegistration}
                {@const pause = stagedFlag.value === 'closed'}
                <ConfirmRow tone="change" message={pause ? 'Pause registration on Mail test? All unused invitations will stop working until you resume. They will still expire on schedule.' : 'Resume registration on Mail test? Anyone with a valid invitation can sign up again.'}
                  action={pause ? 'Pause registration' : 'Resume by invitation'} busy={confirmBusy} onConfirm={() => applyStagedFlag(flag)} onCancel={() => { stagedFlag = null }} />
              {:else}
                <ConfirmRow tone="change" message={`Change registration from ${REGISTRATION_LABELS[flag.value] ?? flag.value} to ${REGISTRATION_LABELS[stagedFlag.value] ?? stagedFlag.value}? ${registrationEffect(stagedFlag.value)} The change applies at once and is written to the audit log.`} action="Apply change" busy={confirmBusy} onConfirm={() => applyStagedFlag(flag)} onCancel={() => { stagedFlag = null }} />
              {/if}
            {/if}
          {/each}
        </section>
      {:else if page === 'plans'}
        <div class="form-grid">{#each plans as plan (plan.id)}<section class="panel form-card"><h2>{plan.name}</h2><label>Name<input bind:value={plan.name} disabled={!canEditPlans} /></label><div class="two"><label>Price<input bind:value={plan.price} disabled={!canEditPlans} /></label><label>Annual price<input bind:value={plan.annualPrice} placeholder="Optional" disabled={!canEditPlans} /></label></div><label>Billing<select bind:value={plan.billing} disabled={!canEditPlans}><option value="none">None</option><option value="one_time">One time</option><option value="monthly">Monthly</option><option value="yearly">Yearly</option></select></label><label>Description<textarea bind:value={plan.description} disabled={!canEditPlans}></textarea></label><label class="check"><input type="checkbox" bind:checked={plan.available} disabled={!canEditPlans} /> Available</label>{#if canEditPlans}<button onclick={() => savePlan(plan)}>Save plan</button>{/if}</section>{/each}</div>
      {:else if page === 'releases'}
        <ReleaseWorkspace {releases} canManage={canManageReleases} onCommand={releaseCommand} />
        <ExtensionStoresWorkspace {publications} canManage={canManageReleases} onTransition={extensionTransition} onAccept={extensionAccept} chrome={chromeListing} canShow={canEditFlags} onSetVisible={setExtensionVisible} />
      {:else if page === 'admins'}
        {#if canEditAdmins}<section class="panel"><h2>Invite an administrator</h2><div class="toolbar"><input type="email" aria-label="Administrator email" placeholder="name@example.com" bind:value={inviteEmail} /><select aria-label="Role for the new administrator" bind:value={inviteRole}>{#each roles as role (role)}<option value={role}>{roleLabel(role)}</option>{/each}</select><button class="primary" onclick={inviteAdmin} disabled={!inviteEmail}>Create setup link</button></div>{#if inviteURL}<label>One-time setup link<input value={inviteURL} readonly onfocus={(event) => event.currentTarget.select()} /></label>{/if}</section>{/if}
        <section class="panel" aria-label="Administrator accounts">
          {#each admins as admin (admin.id)}
            <div class="setting-row"><div><strong>{admin.email}</strong><small>{admin.mfaVerified ? 'MFA verified' : 'Setup pending'} · last sign-in {date(admin.lastLoginAt)}</small></div><select aria-label={`Role for ${admin.email}`} value={stagedRole?.id === admin.id ? stagedRole.role : admin.role} onchange={(event) => stageRole(admin, event.currentTarget.value as Role)} disabled={!canEditAdmins || confirmBusy}>{#each roles as role (role)}<option value={role}>{roleLabel(role)}</option>{/each}</select>{#if canEditAdmins}<button onclick={() => updateAdmin(admin, admin.role, !admin.suspended)} disabled={admin.id === me.id || confirmBusy}>{admin.suspended ? 'Unsuspend' : 'Suspend'}</button><button class="danger" onclick={() => { pending = `admin-delete:${admin.id}` }} disabled={admin.id === me.id || confirmBusy || pending === `admin-delete:${admin.id}`}>Delete</button>{/if}</div>
            {#if stagedRole?.id === admin.id}
              <ConfirmRow tone="change" message={`Change ${admin.email} from ${roleLabel(admin.role)} to ${roleLabel(stagedRole.role)}? What they can see and change follows the new role at once.`} action="Change role" busy={confirmBusy} onConfirm={() => applyStagedRole(admin)} onCancel={() => { stagedRole = null }} />
            {:else if pending === `admin-delete:${admin.id}`}
              <ConfirmRow message={`Delete the administrator ${admin.email}? They lose access at once, and their audit entries remain.`} action="Delete administrator" busy={confirmBusy} onConfirm={() => deleteAdmin(admin)} onCancel={cancelPending} />
            {/if}
          {/each}
        </section>
      {:else if page === 'audit'}
        <section class="panel audit-filters"><div><label>Action<input placeholder="user.suspend" bind:value={auditAction} /></label>{#if canAuditAll}<label>Admin ID<input placeholder="Optional" bind:value={auditAdmin} /></label>{/if}<label>From<input type="datetime-local" bind:value={auditFrom} /></label><label>To<input type="datetime-local" bind:value={auditTo} /></label></div><div class="toolbar"><button class="primary" onclick={loadAudit}>Apply filters</button>{#if canAuditAll}<button onclick={exportAudit}>Export CSV</button>{/if}<span>{plural(audit.length, 'result', 'results')} on this page</span></div></section><section class="table-panel"><table><thead><tr><th>Time</th><th>Administrator</th><th>Action</th><th>Target</th></tr></thead><tbody>{#each audit as entry (entry.id)}<tr><td>{date(entry.createdAt)}</td><td>{auditActor(entry)}</td><td><code>{entry.action}</code></td><td>{entry.targetType} {entry.targetId || ''}</td></tr>{/each}</tbody></table></section>
      {:else if page === 'system'}
        <SystemWorkspace onRefresh={() => loadSystem(++pageTurn)} snapshot={system} mail={systemMail} failure={systemFailure} />
      {/if}
    </main>
  </div>
  {#if stepUpOpen}
    <div class="stepup-backdrop">
      <div class="stepup-panel" role="dialog" aria-modal="true" aria-label="Confirm it is you">
      <form onsubmit={submitStepUp}>
        <h2>Confirm it is you</h2>
        <p>Enter your admin password and the current code from your authenticator app.</p>
        <label>Admin password<input use:focusField type="password" bind:value={stepUpPassword} autocomplete="current-password" /></label>
        <label>Six-digit code<input bind:value={stepUpCode} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
        {#if stepUpError}<p class="message error" role="alert">{stepUpError}</p>{/if}
        <div class="stepup-actions">
          <button type="button" onclick={() => finishStepUp(false)} disabled={stepUpBusy}>Cancel</button>
          <button type="submit" class="primary" disabled={stepUpBusy || !stepUpReady}>Confirm</button>
        </div>
      </form>
      </div>
    </div>
  {/if}
{/if}
