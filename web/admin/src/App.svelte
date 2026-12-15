<script lang="ts">
  import { onMount } from 'svelte'
  import { SvelteURLSearchParams } from 'svelte/reactivity'
  import { APIError, apiURL, mutate, onStepUpRequired, request } from './lib/api'
  import ExtensionStoresWorkspace from './lib/releases/ExtensionStoresWorkspace.svelte'
  import ReleaseWorkspace from './lib/releases/ReleaseWorkspace.svelte'
  import SystemWorkspace from './lib/system/SystemWorkspace.svelte'
  import BillingFacts from './lib/BillingFacts.svelte'
  import ConfirmRow from './lib/ConfirmRow.svelte'
  import ProjectNumbersPanel from './lib/ProjectNumbers.svelte'
  import { ABUSE_DECISION_OUTCOME_LABELS, OUTBOUND_PAUSE_REASON_LABELS, REFUND_REASON_LABELS, REGISTRATION_LABELS, STATEMENT_SOURCE_LABELS, SUSPEND_REASON_LABELS, WARNING_REASON_LABELS, accountHasMail, accountName, auditActor, outboundState, requesterName, statementDelivery, flagCopy, formatCount, formatMinorAmount, registrationEffect, roleLabel, sentenceCase } from './lib/labels'
  import { reportAccountMismatch, reportCodeCounts, reportEventsNewestFirst, reportPlatform, reportTieSentence } from './lib/diagnostics'
  import { TICKET_CATEGORY_LABELS, deliveryReasonLabel } from './lib/types'
  import type { AdminAccount, ProjectNumbers, AuditEntry, ChromeListingState, DiagnosticsReport, ExtensionPublication, Flag, OperationalSnapshot, Overview, Plan, Release, Role, SavedReply, SupportMailState, SyncLicence, SystemMailConfig, TicketDetail, TicketNote, TicketSummary, TicketStatus, TicketPriority, User } from './lib/types'

  type Page = 'overview' | 'support' | 'users' | 'flags' | 'releases' | 'plans' | 'admins' | 'audit' | 'system'
  type AdminIdentity = { admin: AdminAccount; deploymentProfile?: 'operator' | 'project'; billing?: boolean }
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
  let loading = true
  let page: Page = 'overview'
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
  let stepUpResolvers: ((renewed: boolean) => void)[] = []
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
  let systemMail: SystemMailConfig | null = null
  let systemFailure: '' | 'unavailable' | 'unauthorized' = ''
  let inviteEmail = ''
  let inviteRole: Role = 'support'
  let inviteURL = ''
  let signUpInviteHours = 72
  let signUpInvite: { inviteUrl: string; expiresAt: string } | null = null
  let busy = false
  let tickets: TicketSummary[] = []
  let ticketTotal = 0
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
  let replyBody = ''
  let noteBody = ''
  let decisionOutcome = ''
  let decisionSummary = ''
  let savedReplies: SavedReply[] = []
  let savedReplyTitle = ''
  let savedReplyBody = ''
  let editingSavedReplyID = ''
  let savedReplyBusy = false
  const PAGE_SIZE = 100
  let ticketsPage = 1
  let assignees: { id: string; email: string }[] = []
  let assignWorking = false
  let pending = ''
  let suspendReason = ''
  let suspendSource = 'own_initiative'
  let suspendDetails = ''
  let pauseReason = ''
  let pauseSource = 'own_initiative'
  let pauseDetails = ''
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
  $: needs = overviewNeeds(overview, canViewSupport)
  $: figures = overviewFigures(overview)

  onMount(() => {
    onStepUpRequired(requestStepUp)
    return () => onStepUpRequired(null)
  })

  onMount(async () => {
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
      await openPage('overview')
    } catch { me = null }
    loading = false
  })

  function applyIdentity(result: AdminIdentity) {
    signUpInvite = null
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

  async function logout() { await mutate('/v1/admin/auth/logout', 'POST'); signUpInvite = null; me = null; page = 'overview' }

  function requestStepUp(): Promise<boolean> {
    if (stepUpResolvers.length === 0) {
      stepUpPassword = ''
      stepUpCode = ''
      stepUpError = ''
      stepUpBusy = false
      stepUpOpen = true
    }
    return new Promise((resolve) => { stepUpResolvers.push(resolve) })
  }

  function finishStepUp(renewed: boolean) {
    stepUpOpen = false
    const resolvers = stepUpResolvers
    stepUpResolvers = []
    for (const resolve of resolvers) resolve(renewed)
  }

  function focusField(node: HTMLInputElement) {
    node.focus()
  }

  async function submitStepUp(event?: SubmitEvent) {
    event?.preventDefault()
    if (stepUpBusy || !stepUpReady) return
    const body = { password: stepUpPassword, code: stepUpCode }
    stepUpBusy = true
    stepUpError = ''
    try {
      await mutate('/v1/admin/auth/step-up', 'POST', body)
      finishStepUp(true)
    } catch (reason) {
      stepUpError = reason instanceof Error ? reason.message : 'The request failed.'
    } finally {
      stepUpBusy = false
    }
  }

  async function openPage(next: Page) {
    page = next; selectedUser = null; error = ''; notice = ''; cancelPending(); stagedFlag = null; stagedRole = null
    if (next === 'users') { lookupTurn++; users = []; userQuery = ''; userLookup = ''; lookupState = 'idle' }
    try {
      if (next === 'overview') { overview = null; projectNumbers = null; projectNumbersUnavailable = false; const answer = await request<{ overview: Overview; numbers?: ProjectNumbers; numbersUnavailable?: boolean }>('/v1/admin/overview'); overview = answer.overview; projectNumbers = answer.numbers ?? null; projectNumbersUnavailable = answer.numbersUnavailable === true }
      if (next === 'support') { await loadTickets(); void loadAssignees(); void loadSavedReplies() }
      if (next === 'flags') flags = (await request<{ flags: Flag[] }>('/v1/admin/flags')).flags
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
        systemMail = null
        systemFailure = ''
        try {
          const [health, mail] = await Promise.all([
            request<OperationalSnapshot>('/v1/admin/system/health'),
            request<SystemMailConfig>('/v1/admin/system/config'),
          ])
          system = health
          systemMail = mail
        } catch (reason) {
          systemFailure = reason instanceof APIError && reason.status === 403 ? 'unauthorized' : 'unavailable'
        }
      }
    } catch (reason) { showError(reason) }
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
    const params = new SvelteURLSearchParams({ size: String(PAGE_SIZE), page: String(ticketsPage) })
    if (ticketStatusFilter) params.set('status', ticketStatusFilter)
    if (ticketPriorityFilter) params.set('priority', ticketPriorityFilter)
    if (ticketCategoryFilter) params.set('category', ticketCategoryFilter)
    if (ticketAssignedFilter) params.set('assigned', ticketAssignedFilter)
    if (ticketQuery) params.set('query', ticketQuery)
    return params.toString()
  }

  async function loadTickets() {
    supportAnnouncement = 'Loading support tickets.'
    const result = await request<{ tickets: TicketSummary[]; total: number }>(`/v1/admin/support?${ticketQueryParams()}`)
    tickets = result.tickets; ticketTotal = result.total
    supportAnnouncement = result.total === 1 ? '1 support ticket loaded.' : `${result.total} support tickets loaded.`
  }

  function ticketsPages() { return Math.max(1, Math.ceil(ticketTotal / PAGE_SIZE)) }
  function prevTicketsPage() { if (ticketsPage > 1) { ticketsPage -= 1; void loadTickets() } }
  function nextTicketsPage() { if (ticketsPage < ticketsPages()) { ticketsPage += 1; void loadTickets() } }

  function onTicketSearch() {
    clearTimeout(ticketSearchTimer)
    ticketSearchTimer = setTimeout(() => {
      if (ticketsPage !== 1) ticketsPage = 1
      void loadTickets()
    }, 350)
  }

  async function loadAssignees() {
    try { assignees = (await request<{ assignees: { id: string; email: string }[] }>('/v1/admin/support/assignees')).assignees } catch { /* the readout falls back to raw ids if the list is unavailable */ }
  }

  function assigneeEmail(id?: string) { return id ? (assignees.find((assignee) => assignee.id === id)?.email || id) : '' }

  async function setTicketAssignment(adminId: string) {
    if (!selectedTicket) return
    assignWorking = true
    try {
      await mutate(`/v1/admin/support/${selectedTicket.id}/assign`, 'POST', { adminId })
      await loadTickets(); await inspectTicket(selectedTicket.id)
      showNotice(adminId ? 'Ticket assigned.' : 'Ticket unassigned.')
    } catch (reason) { showError(reason) } finally { assignWorking = false }
  }

  async function inspectTicket(id: string) {
    supportAnnouncement = 'Loading ticket details.'
    try {
      const result = await request<{ ticket: TicketDetail; mail?: SupportMailState }>(`/v1/admin/support/${id}`)
      selectedTicket = result.ticket
      ticketMail = result.mail ?? null
      decisionOutcome = ''
      decisionSummary = ''
      supportAnnouncement = 'Ticket details loaded.'
      await loadTicketReport(result.ticket)
    } catch (reason) { showError(reason) }
  }

  async function loadTicketReport(ticket: TicketDetail) {
    const code = ticket.diagnosticReportCode
    if (!code || !canReadDiagnostics) { ticketReport = null; ticketReportFailed = false; return }
    if (ticketReport?.reportCode === code) return
    ticketReport = null
    ticketReportFailed = false
    try { ticketReport = (await request<{ report: DiagnosticsReport }>(`/v1/admin/diagnostics/${encodeURIComponent(code)}`)).report } catch { ticketReportFailed = true }
  }

  function eventTime(seconds: number) { return date(new Date(seconds * 1000).toISOString()) }

  function activateTicketRow(event: KeyboardEvent, id: string) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    event.preventDefault()
    void inspectTicket(id)
  }

  async function sendReply() {
    if (!selectedTicket || !replyBody.trim()) return
    busy = true
    try {
      const result = await mutate<{ ticket: TicketDetail }>(`/v1/admin/support/${selectedTicket.id}/reply`, 'POST', { body: replyBody })
      selectedTicket = result.ticket; replyBody = ''
      await loadTickets(); showNotice('Reply added to the user\'s support portal.')
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  async function sendAbuseDecision() {
    if (!selectedTicket || !decisionOutcome || decisionSummary.trim().length < 10) return
    busy = true
    try {
      const result = await mutate<{ ticket: TicketDetail; emailSent: boolean }>(`/v1/admin/support/${selectedTicket.id}/decision`, 'POST', { outcome: decisionOutcome, summary: decisionSummary.trim() })
      selectedTicket = result.ticket
      decisionOutcome = ''
      decisionSummary = ''
      await loadTickets()
      showNotice(result.emailSent ? 'Abuse decision recorded and emailed to the reporter.' : 'Abuse decision recorded on this anonymous report.')
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  function restrictionPayload(reason: string, source: string, details: string) {
    const payload: Record<string, string> = { reason }
    if (reason !== 'legal_order' && reason !== 'person_asked') {
      if (source && source !== 'own_initiative') payload.source = source
      if (details.trim()) payload.details = details.trim()
    }
    return payload
  }

  async function saveNote() {
    if (!selectedTicket || !noteBody.trim()) return
    busy = true
    try {
      const result = await mutate<{ note: TicketNote }>(`/v1/admin/support/${selectedTicket.id}/notes`, 'POST', { body: noteBody })
      if (selectedTicket) selectedTicket = { ...selectedTicket, notes: [...selectedTicket.notes, result.note] }
      noteBody = ''; showNotice('Internal note added.')
    } catch (reason) { showError(reason) } finally { busy = false }
  }

  async function setTicketStatus(status: TicketStatus) {
    if (!selectedTicket) return
    try { await mutate(`/v1/admin/support/${selectedTicket.id}/status`, 'POST', { status }); await loadTickets(); await inspectTicket(selectedTicket.id); showNotice(`Status changed to ${status}.`) } catch (reason) { showError(reason) }
  }

  async function setTicketPriority(priority: TicketPriority) {
    if (!selectedTicket) return
    try { await mutate(`/v1/admin/support/${selectedTicket.id}/priority`, 'POST', { priority }); await loadTickets(); await inspectTicket(selectedTicket.id); showNotice(`Priority changed to ${priority}.`) } catch (reason) { showError(reason) }
  }

  async function loadSavedReplies() {
    try { savedReplies = (await request<{ savedReplies: SavedReply[] }>('/v1/admin/saved-replies')).savedReplies ?? [] } catch (reason) { showError(reason) }
  }

  function useSavedReply(id: string) {
    const saved = savedReplies.find((reply) => reply.id === id)
    if (saved) replyBody = saved.body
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

  function cancelPending() { pending = ''; suspendReason = ''; suspendSource = 'own_initiative'; suspendDetails = ''; pauseReason = ''; pauseSource = 'own_initiative'; pauseDetails = ''; warnReason = ''; licenceEnd = ''; refundReason = ''; refundAction = ''; refundPreview = null; refundPreviewError = '' }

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

  function openPauseMail() {
    cancelPending()
    pending = 'user-pause-mail'
  }

  function stageFlag(flag: Flag, select: HTMLSelectElement) {
    if (select.value === flag.value) { stagedFlag = null; return }
    stagedFlag = { key: flag.key, value: select.value }
  }

  async function applyStagedFlag(flag: Flag) {
    if (!stagedFlag || stagedFlag.key !== flag.key) return
    const value = stagedFlag.value
    confirmBusy = true
    try { await mutate(`/v1/admin/flags/${flag.key}`, 'PATCH', { value }); await openPage('flags'); showNotice('Feature flag updated live.') } catch (reason) { stagedFlag = null; showError(reason) } finally { confirmBusy = false }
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


  async function createSignUpInvite() {
    busy = true
    try {
      signUpInvite = await mutate<{ inviteUrl: string; expiresAt: string }>('/v1/admin/invites', 'POST', { expiresInHours: signUpInviteHours })
    } catch (reason) { showError(reason) } finally { busy = false }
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

  type Need = { text: string; filter: { priority?: string; assigned?: string } }

  function plural(count: number, one: string, many: string) { return `${formatCount(count)} ${count === 1 ? one : many}` }

  function overviewNeeds(value: Overview | null, canOpenSupport: boolean): Need[] | null {
    if (!value || !canOpenSupport) return null
    const counts = [value.urgentTickets, value.unassignedTickets, value.openTickets]
    if (counts.every((count) => typeof count !== 'number')) return null
    const list: Need[] = []
    if (value.urgentTickets > 0) list.push({ text: plural(value.urgentTickets, 'urgent ticket', 'urgent tickets'), filter: { priority: 'urgent' } })
    if (value.unassignedTickets > 0) list.push({ text: plural(value.unassignedTickets, 'unassigned ticket', 'unassigned tickets'), filter: { assigned: 'unassigned' } })
    if (value.openTickets > 0) list.push({ text: `${plural(value.openTickets, 'ticket', 'tickets')} not closed yet`, filter: {} })
    return list
  }

  function overviewFigures(value: Overview | null): [string, string][] {
    if (!value) return []
    const entries: [string, number | undefined][] = [['Users', value.users], ['New this week', value.newUsersThisWeek], ['Beta grants', value.betaUsers], ['Unverified', value.unverifiedUsers], ['Suspended', value.suspendedUsers], ['Admin sessions', value.activeAdminSessions]]
    return entries.filter((entry): entry is [string, number] => typeof entry[1] === 'number').map(([label, count]) => [label, formatCount(count)])
  }

  function openQueue(filter: Need['filter']) {
    ticketStatusFilter = 'not_closed'
    ticketPriorityFilter = filter.priority ?? ''
    ticketCategoryFilter = ''
    ticketAssignedFilter = filter.assigned ?? ''
    ticketQuery = ''
    ticketsPage = 1
    void openPage('support')
  }

  async function exportAudit() {
    try {
      const response = await fetch(`${apiURL}/v1/admin/audit/export?${auditQuery()}`, { credentials: 'include' })
      if (!response.ok) throw new Error('The audit export could not be created.')
      const objectURL = URL.createObjectURL(await response.blob())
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
    <aside class="sidebar">
      <div class="brand"><img src="/favicon.svg" alt="" /><span>Sesame</span><small>Administration</small></div>
      <nav aria-label="Admin sections">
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
      <div class="admin-self"><strong>{me.email}</strong><span>{roleLabel(me.role)}</span><button onclick={logout}>Sign out</button></div>
    </aside>
    <main class="content">
      <header class="page-head"><h1>{pageNames[page]}</h1></header>
      {#if error}<p class="message error" role="alert">{error}</p>{/if}
      {#if notice}<p class="message success" role="status">{notice}</p>{/if}

      {#if page === 'overview'}
        {#if overview}
          {#if needs}
            <section class="needs" aria-labelledby="needs-title">
              <h2 id="needs-title">Needs you</h2>
              {#if needs.length > 0}
                <ul>
                  {#each needs as need (need.text)}
                    <li><button type="button" class="need-link" class:urgent={need.filter.priority === 'urgent'} onclick={() => openQueue(need.filter)}>{need.text}</button></li>
                  {/each}
                </ul>
              {:else}
                <p class="empty">Nothing in the support queue needs you right now.</p>
              {/if}
            </section>
          {/if}
          {#if figures.length > 0}
            <dl class="figures" aria-label="Accounts">
              {#each figures as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{figure[1]}</dd></div>{/each}
            </dl>
          {/if}
          {#if projectNumbers}<ProjectNumbersPanel numbers={projectNumbers} />{:else if projectNumbersUnavailable}<p class="message error">The project numbers could not be loaded. Open the Overview again in a moment.</p>{/if}
        {/if}
      {:else if page === 'support'}
        <p class="sr-only" role="status" aria-live="polite" aria-atomic="true" aria-label="Support status">{supportAnnouncement}</p>
        <div class="toolbar">
          <input class="search" aria-label="Search tickets" placeholder="Search username, email or subject" bind:value={ticketQuery} oninput={onTicketSearch} />
          <select aria-label="Filter by status" bind:value={ticketStatusFilter} onchange={loadTickets}><option value="">All statuses</option><option value="not_closed">Not closed</option><option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option></select>
          <select aria-label="Filter by priority" bind:value={ticketPriorityFilter} onchange={loadTickets}><option value="">All priorities</option><option value="urgent">Urgent</option><option value="high">High</option><option value="normal">Normal</option><option value="low">Low</option></select>
          <select aria-label="Filter by category" bind:value={ticketCategoryFilter} onchange={loadTickets}><option value="">All categories</option>{#each Object.entries(TICKET_CATEGORY_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
          <select aria-label="Filter by assignment" bind:value={ticketAssignedFilter} onchange={loadTickets}><option value="">All assignments</option><option value="unassigned">Unassigned</option><option value={me?.id}>Assigned to me</option></select>
          <span>{ticketTotal} tickets{#if ticketsPages() > 1} · page {ticketsPage} of {ticketsPages()}{/if}</span>
          {#if ticketsPages() > 1}<button class="page-button" onclick={prevTicketsPage} disabled={ticketsPage <= 1}>Prev</button><button class="page-button" onclick={nextTicketsPage} disabled={ticketsPage >= ticketsPages()}>Next</button>{/if}
        </div>
        {#if canSupport}
          <details class="panel saved-replies">
            <summary>Saved replies ({savedReplies.length})</summary>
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
              <button class="primary" onclick={saveSavedReply} disabled={savedReplyBusy || !savedReplyTitle.trim() || !savedReplyBody.trim()}>{editingSavedReplyID ? 'Save changes' : 'Create saved reply'}</button>
              {#if editingSavedReplyID}<button onclick={clearSavedReplyForm}>Cancel</button>{/if}
            </div>
          </details>
        {/if}
        <div class="split-view support-split" class:has-detail={selectedTicket}>
          <section class="table-panel">
            <table>
              <thead><tr><th>Subject</th>{#if !selectedTicket}<th>Requester</th>{/if}<th>Category</th><th>Status</th><th>Priority</th><th>SLA</th><th>Age</th><th>Updated</th></tr></thead>
              <tbody>
                {#each tickets as ticket (ticket.id)}
                  <tr role="button" tabindex="0" class:active={selectedTicket?.id === ticket.id} aria-label={`Open ticket ${ticket.subject} from ${requesterName(ticket)}`} onclick={() => inspectTicket(ticket.id)} onkeydown={(event) => activateTicketRow(event, ticket.id)}>
                    <td><strong>{ticket.subject}</strong>{#if selectedTicket}<small class="ticket-requester">{requesterName(ticket)}</small>{/if}<small>{ticket.messageCount} message{ticket.messageCount === 1 ? '' : 's'}</small></td>
                    {#if !selectedTicket}<td>{requesterName(ticket)}</td>{/if}
                    <td><span class="badge badge-neutral">{TICKET_CATEGORY_LABELS[ticket.category]}</span></td>
                    <td><span class="badge" data-status={ticket.status}>{sentenceCase(ticket.status)}</span></td>
                    <td><span class="badge" data-priority={ticket.priority}>{sentenceCase(ticket.priority)}</span></td>
                    <td><span class:overdue={ticket.slaBreached}>{ticket.firstResponseAt ? 'Met' : ticket.slaBreached ? 'Overdue' : `Due ${date(ticket.slaDueAt)}`}</span></td>
                    <td>{age(ticket.createdAt)}</td>
                    <td>{date(ticket.updatedAt)}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
            {#if tickets.length === 0}<p class="empty">No tickets match these filters.</p>{/if}
          </section>
          {#if selectedTicket}
            <aside class="detail support-detail">
              <div class="detail-head"><h2>{selectedTicket.subject}</h2><button aria-label="Close details" onclick={() => selectedTicket = null}>×</button></div>
              {#if ticketMail}
                <p class="support-mail-state"><span>Requester receipt email: {ticketMail.deliveryConfigured ? 'on' : 'off, mail is not configured'}</span><span>Staff notification email: {ticketMail.staffNotifyConfigured ? 'on' : 'off'}</span></p>
              {/if}
              <dl>
                <div><dt>Requester</dt><dd><span>{requesterName(selectedTicket)}</span>{#if !selectedTicket.accountId && !selectedTicket.email}<small class="unverified">anonymous</small>{:else if !selectedTicket.accountId}<small class="unverified">not verified</small>{:else if !selectedTicket.email}<small class="unverified">no email</small>{/if}</dd></div>
                <div><dt>Assigned to</dt><dd>{assigneeEmail(selectedTicket.assignedAdminId) || 'Unassigned'}</dd></div>
                <div><dt>Category</dt><dd>{TICKET_CATEGORY_LABELS[selectedTicket.category]}</dd></div>
                {#if selectedTicket.accountId}<div><dt>Account</dt><dd>{selectedTicket.linkedDevices?.length ? `Linked desktop: ${selectedTicket.linkedDevices.map((device) => device.name).join(', ')}` : 'Signed in, no desktop currently linked'}</dd></div>{:else}<div><dt>Account</dt><dd>{selectedTicket.category === 'abuse' && !selectedTicket.email ? 'Anonymous report' : 'Guest request'}</dd></div>{/if}
                <div><dt>Created</dt><dd>{date(selectedTicket.createdAt)}</dd></div>
                <div><dt>Updated</dt><dd>{date(selectedTicket.updatedAt)}</dd></div>
                {#if selectedTicket.appVersion}<div><dt>App version</dt><dd>{selectedTicket.appVersion}</dd></div>{/if}
                {#if selectedTicket.diagnosticCode}<div><dt>Diagnostic</dt><dd><code>{selectedTicket.diagnosticCode}</code></dd></div>{/if}
                {#if selectedTicket.browserIntegration}<div><dt>Browser integration</dt><dd>{selectedTicket.browserIntegration}</dd></div>{/if}
                {#if selectedTicket.requestId}<div><dt>Request ID</dt><dd><code>{selectedTicket.requestId}</code></dd></div>{/if}
                {#if selectedTicket.firstResponseAt}<div><dt>First response</dt><dd>{date(selectedTicket.firstResponseAt)}</dd></div>{/if}
                <div><dt>First response SLA</dt><dd class:overdue={selectedTicket.slaBreached}>{selectedTicket.firstResponseAt ? 'Met' : selectedTicket.slaBreached ? 'Overdue' : `Due ${date(selectedTicket.slaDueAt)}`}</dd></div>
                {#if selectedTicket.queuePosition}<div><dt>Queue position</dt><dd>{selectedTicket.queuePosition}</dd></div>{/if}
              </dl>
              {#if projectProfile && billingConfigured && canUsers && selectedTicket.category === 'billing' && selectedTicket.accountId}
                <BillingFacts accountId={selectedTicket.accountId} heading="Billing for this account" />
              {/if}
              {#if canSupport}
                <div class="action-grid">
                  <select aria-label="Ticket status" value={selectedTicket.status} onchange={(event) => setTicketStatus(event.currentTarget.value as TicketStatus)}>
                    <option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option>
                  </select>
                  <select aria-label="Ticket priority" value={selectedTicket.priority} onchange={(event) => setTicketPriority(event.currentTarget.value as TicketPriority)}>
                    <option value="low">Low</option><option value="normal">Normal</option><option value="high">High</option><option value="urgent">Urgent</option>
                  </select>
                  <select class="assign-select" value={selectedTicket.assignedAdminId || ''} onchange={(event) => setTicketAssignment(event.currentTarget.value)} disabled={assignWorking} aria-label="Assigned administrator">
                    <option value="">Unassigned</option>
                    {#each assignees as assignee (assignee.id)}
                      <option value={assignee.id}>{assignee.email}</option>
                    {/each}
                  </select>
                </div>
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
                  {/if}
                </section>
              {/if}
              <h3>Conversation</h3>
              <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
              <div class="thread" role="region" aria-label="Conversation messages" tabindex="0">
                {#each selectedTicket.messages as message (message.id)}
                  <article class="thread-message" data-role={message.authorRole}>
                    <div class="message-meta"><strong>{message.authorRole === 'staff' ? message.adminEmail : requesterName(selectedTicket)}</strong><small>{date(message.createdAt)}{#if message.authorRole === 'staff' && message.emailDeliveryReason} · {deliveryReasonLabel(message.emailDeliveryReason)}{#if message.emailAttempts && (message.emailDeliveryReason === 'pending' || message.emailDeliveryReason === 'failed')} · {message.emailAttempts} attempt{message.emailAttempts === 1 ? '' : 's'}{/if}{#if message.emailNextAttemptAt && message.emailDeliveryReason === 'pending'} · retry {date(message.emailNextAttemptAt)}{/if}{/if}</small></div>
                    <p>{message.body}</p>
                  </article>
                {/each}
              </div>
              {#if canSupport && selectedTicket.status !== 'closed'}
                {#if !selectedTicket.email && !selectedTicket.accountId}
                  <p class="empty">Anonymous report. No reporter email is on file, so no reply email can be sent. Use internal notes to record follow-up.</p>
                {:else}
                  <div class="reply-composer">
                    {#if savedReplies.length > 0}
                      <select aria-label="Insert a saved reply" onchange={(event) => { useSavedReply(event.currentTarget.value); event.currentTarget.value = '' }}>
                        <option value="">Insert saved reply…</option>
                        {#each savedReplies as saved (saved.id)}<option value={saved.id}>{saved.title}</option>{/each}
                      </select>
                    {/if}
                    <textarea aria-label="Reply to user" bind:value={replyBody} placeholder="Reply to the user. Do not include passwords, codes, or vault data." maxlength="8000"></textarea>
                    {#if !selectedTicket.accountId}<p class="reply-boundary">Account changes are made only through the person's own signed-in account or a confirmation sent to the address on file.</p>{/if}
                    <div class="reply-actions">
                      <span class="field-help">Visible in the signed-in support portal. An email is queued only when the account opted in to support replies.</span>
                      <button class="primary" onclick={sendReply} disabled={busy || !replyBody.trim()}>Post reply</button>
                    </div>
                  </div>
                {/if}
              {/if}
              {#if selectedTicket.category === 'abuse' && (selectedTicket.abuseDecisionOutcome || (canSupport && selectedTicket.status !== 'closed'))}
                <h3>Abuse decision</h3>
                {#if selectedTicket.abuseDecisionOutcome}
                  <p class="empty">Decision recorded: {ABUSE_DECISION_OUTCOME_LABELS[selectedTicket.abuseDecisionOutcome] ?? selectedTicket.abuseDecisionOutcome}{#if selectedTicket.abuseDecidedAt} · {date(selectedTicket.abuseDecidedAt)}{/if}.</p>
                {:else if canSupport && selectedTicket.status !== 'closed'}
                  <div class="reply-composer">
                    <label>Outcome<select aria-label="Abuse decision outcome" bind:value={decisionOutcome}><option value="" disabled>Choose an outcome</option>{#each Object.entries(ABUSE_DECISION_OUTCOME_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                    <textarea aria-label="Decision explanation" bind:value={decisionSummary} placeholder="Explain the decision in 10 to 2,000 characters. Do not include another user's private data." maxlength="2000"></textarea>
                    <div class="reply-actions">
                      <span class="field-help">{selectedTicket.email ? 'Emails the reporter this decision with redress options under DSA Article 16(5).' : selectedTicket.accountId ? 'No email is on file. Records the decision on the ticket without sending an email.' : 'Anonymous report. Records the decision on the ticket without sending an email.'}</span>
                      <button class="primary" onclick={sendAbuseDecision} disabled={busy || !decisionOutcome || decisionSummary.trim().length < 10}>{selectedTicket.email ? 'Send decision' : 'Record decision'}</button>
                    </div>
                  </div>
                {/if}
              {/if}
              <h3>Internal notes</h3>
              <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
              <div class="thread" role="region" aria-label="Internal notes list" tabindex="0">
                {#each selectedTicket.notes as note (note.id)}
                  <article class="thread-message note">
                    <div class="message-meta"><strong>{note.adminEmail}</strong><small>{date(note.createdAt)}</small></div>
                    <p>{note.body}</p>
                  </article>
                {/each}
                {#if selectedTicket.notes.length === 0}<p class="empty">No internal notes.</p>{/if}
              </div>
              {#if canSupport}
                <div class="reply-composer">
                  <textarea aria-label="Internal note" bind:value={noteBody} placeholder="Internal note, visible only to staff." maxlength="4000"></textarea>
                  <div class="reply-actions"><button class="primary" onclick={saveNote} disabled={busy || !noteBody.trim()}>Add note</button></div>
                </div>
              {/if}
            </aside>
          {/if}
        </div>
      {:else if page === 'users'}
        <form class="toolbar" onsubmit={findUser}><input class="search" type="search" aria-label="Find a user" placeholder="Username, full email address or account id" autocomplete="off" bind:value={userQuery} /><button class="primary" type="submit" disabled={!userQuery.trim()}>Find</button></form>
        {#if lookupState === 'done' && users.length === 0}<p class="empty">No account has that username, email address or id.</p>{/if}
        <div class="split-view">{#if users.length}<section class="table-panel"><table><thead><tr><th>Account</th><th>Beta</th><th>Sessions</th><th>Devices</th><th>Status</th></tr></thead><tbody>{#each users as user (user.id)}<tr tabindex="0" onclick={() => inspectUser(user.id)} onkeydown={(event) => event.key === 'Enter' && inspectUser(user.id)}><td><strong>{accountName(user)}</strong><small>{user.username ? user.email || 'No recovery email' : user.emailVerified ? 'Verified' : 'Unverified'}</small></td><td>{user.betaAccess ? user.ready ? 'Eligible' : 'Pending verification' : 'Not granted'}</td><td>{user.sessionCount}</td><td>{user.deviceCount}</td><td>{user.suspendedAt ? 'Suspended' : 'Active'}</td></tr>{/each}</tbody></table></section>{/if}
          {#if selectedUser}<aside class="detail"><div class="detail-head"><h2>{accountName(selectedUser)}</h2><button aria-label="Close details" onclick={() => { selectedUser = null; cancelPending() }}>×</button></div><dl><div><dt>Created</dt><dd>{date(selectedUser.createdAt)}</dd></div>{#if selectedUser.username}<div><dt>Username</dt><dd>{selectedUser.username}</dd></div><div><dt>Recovery email</dt><dd>{selectedUser.email ? `${selectedUser.email}${selectedUser.emailVerified ? '' : ', not confirmed'}` : 'None'}</dd></div>{:else}<div><dt>Email</dt><dd>{selectedUser.emailVerified ? 'Verified' : 'Not verified'}</dd></div>{/if}</dl>
            {#if selectedUser.betaAccess && !selectedUser.ready}<p class="message error">Beta is granted but inactive until this email address is verified. Downloads and desktop linking remain blocked.</p>{/if}
            {#if canEditUsers}<div class="action-grid"><button onclick={() => userAction('beta', selectedUser!.betaAccess ? 'DELETE' : 'POST')} disabled={busy}>{selectedUser.betaAccess ? 'Revoke beta' : 'Grant beta'}</button><button onclick={() => { cancelPending(); pending = 'user-sessions' }} disabled={busy || pending === 'user-sessions'}>Revoke sessions</button><button onclick={() => { cancelPending(); pending = 'user-warn' }} disabled={busy || pending === 'user-warn'}>Warn</button>{#if selectedUser.mailbox}{#if selectedUser.mailbox.outboundEnabled}<button onclick={openPauseMail} disabled={busy || pending === 'user-pause-mail'}>Pause outgoing mail</button>{:else}<button onclick={() => { cancelPending(); pending = 'user-resume-mail' }} disabled={busy || pending === 'user-resume-mail'}>Resume outgoing mail</button>{/if}{/if}<button onclick={toggleUserSuspension} disabled={busy || pending === 'user-suspend'}>{selectedUser.suspendedAt ? 'Unsuspend' : 'Suspend'}</button>{#if me.role === 'super'}<button class="danger" onclick={() => { cancelPending(); pending = 'user-delete' }} disabled={busy || pending === 'user-delete'}>Delete account</button>{/if}</div>
              {#if pending === 'user-sessions'}
                <ConfirmRow message={`Sign ${accountName(selectedUser)} out of every website session? They can sign in again.`} action="Revoke all sessions" busy={confirmBusy || busy} onConfirm={() => confirmUserAction('sessions', 'DELETE')} onCancel={cancelPending} />
              {:else if pending === 'user-suspend'}
                <ConfirmRow message={`Suspend ${accountName(selectedUser)}? Every website session ends now, and the account stays suspended until someone unsuspends it. ${suspendReason === 'legal_order' ? 'No email is sent for a legal order.' : statementDelivery(selectedUser, 'suspend')}`} action="Suspend account" busy={confirmBusy || busy} ready={suspendReason !== ''} onConfirm={() => confirmUserAction('suspend', 'POST', restrictionPayload(suspendReason, suspendSource, suspendDetails))} onCancel={cancelPending}>
                  <label class="confirm-field">Reason<select bind:value={suspendReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(SUSPEND_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                  {#if suspendReason && suspendReason !== 'legal_order' && suspendReason !== 'person_asked'}
                    <label class="confirm-field">How this was found<select bind:value={suspendSource}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                    <label class="confirm-field">Facts for the email, optional<textarea bind:value={suspendDetails} maxlength="1500" rows="3" placeholder="Optional facts included in the statement of reasons email."></textarea></label>
                  {/if}
                </ConfirmRow>
              {:else if pending === 'user-warn'}
                <ConfirmRow message={`${accountHasMail(selectedUser) ? 'Email' : 'Send'} ${accountName(selectedUser)} a warning${accountHasMail(selectedUser) ? '' : ' in the portal'}? It names the reason and says outgoing mail or the account can be stopped next.`} action="Send warning" busy={confirmBusy || busy} ready={warnReason !== ''} onConfirm={() => confirmUserAction('warn', 'POST', { reason: warnReason })} onCancel={cancelPending}>
                  <label class="confirm-field">Reason, shown in the warning<select bind:value={warnReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(WARNING_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                </ConfirmRow>
              {:else if pending === 'user-pause-mail'}
                <ConfirmRow message={`Pause outgoing mail for ${selectedUser.mailbox?.address ?? accountName(selectedUser)}? Mail to them still arrives. ${pauseReason === 'legal_order' ? 'No email is sent for a legal order.' : statementDelivery(selectedUser, 'pause')}`} action="Pause outgoing mail" busy={confirmBusy || busy} ready={pauseReason !== ''} onConfirm={() => confirmUserAction('mail-outbound', 'POST', restrictionPayload(pauseReason, pauseSource, pauseDetails))} onCancel={cancelPending}>
                  <label class="confirm-field">Reason<select bind:value={pauseReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(OUTBOUND_PAUSE_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                  {#if pauseReason && pauseReason !== 'legal_order' && pauseReason !== 'person_asked'}
                    <label class="confirm-field">How this was found<select bind:value={pauseSource}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
                    <label class="confirm-field">Facts for the email, optional<textarea bind:value={pauseDetails} maxlength="1500" rows="3" placeholder="Optional facts included in the statement of reasons email."></textarea></label>
                  {/if}
                </ConfirmRow>
              {:else if pending === 'user-resume-mail'}
                <ConfirmRow tone="change" message={`${outboundState(false, selectedUser.mailbox?.outboundPausedReason ?? '')}. Resume outgoing mail for ${selectedUser.mailbox?.address ?? accountName(selectedUser)}?`} action="Resume outgoing mail" busy={confirmBusy || busy} onConfirm={() => confirmUserAction('mail-outbound', 'DELETE')} onCancel={cancelPending} />
              {:else if pending === 'user-delete'}
                <ConfirmRow message={`Delete ${accountName(selectedUser)} permanently? This removes the account and cannot be undone.`} action="Delete permanently" busy={confirmBusy || busy} onConfirm={deleteUser} onCancel={cancelPending} />
              {/if}
            {/if}
            {#if selectedUser.mailbox}<div class="compact-row"><div><strong>Mail</strong><small>{selectedUser.mailbox.address}</small><small>{outboundState(selectedUser.mailbox.outboundEnabled, selectedUser.mailbox.outboundPausedReason)}</small></div></div>{/if}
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
        </div>
        {#if canEditUsers}<section class="panel"><h2>Invite someone</h2><div class="toolbar"><select aria-label="Invite link lasts" bind:value={signUpInviteHours}><option value={24}>24 hours</option><option value={72}>3 days</option><option value={168}>7 days</option></select><button onclick={createSignUpInvite} disabled={busy}>Create invite link</button></div>{#if signUpInvite}<label>One-time sign-up link<input value={signUpInvite.inviteUrl} readonly onfocus={(event) => event.currentTarget.select()} /></label><p class="invite-note">Works once, until {date(signUpInvite.expiresAt)}. It is not shown again.</p>{/if}</section>{/if}
      {:else if page === 'flags'}
        <section class="panel"><h2>Runtime feature flags</h2><p>Changes take effect without a deployment and are written to the audit log.</p>
          {#each flags as flag (flag.key)}
            <div class="setting-row">
              <div><strong>{flagCopy(flag.key).label}</strong>{#if flagCopy(flag.key).effect}<small>{flagCopy(flag.key).effect}</small>{/if}<small>Updated {date(flag.updatedAt)}</small></div>
              {#if flag.key === 'registration_mode'}
                <select aria-label={`${flagCopy(flag.key).label} setting`} value={stagedFlag?.key === flag.key ? stagedFlag.value : flag.value} onchange={(event) => stageFlag(flag, event.currentTarget)} disabled={!canEditFlags || confirmBusy}>{#each Object.entries(REGISTRATION_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
              {:else}
                <select aria-label={`${flagCopy(flag.key).label} setting`} value={flag.value} onchange={(event) => setFlag(flag, event.currentTarget)} disabled={!canEditFlags}><option value="false">Off</option><option value="true">On</option></select>
              {/if}
            </div>
            {#if stagedFlag?.key === flag.key}
              <ConfirmRow tone="change" message={`Change registration from ${REGISTRATION_LABELS[flag.value] ?? flag.value} to ${REGISTRATION_LABELS[stagedFlag.value] ?? stagedFlag.value}? ${registrationEffect(stagedFlag.value)} The change applies at once and is written to the audit log.`} action="Apply change" busy={confirmBusy} onConfirm={() => applyStagedFlag(flag)} onCancel={() => { stagedFlag = null }} />
            {/if}
          {/each}
        </section>
      {:else if page === 'plans'}
        <div class="form-grid">{#each plans as plan (plan.id)}<section class="panel form-card"><h2>{plan.name}</h2><label>Name<input bind:value={plan.name} disabled={!canEditPlans} /></label><div class="two"><label>Price<input bind:value={plan.price} disabled={!canEditPlans} /></label><label>Annual price<input bind:value={plan.annualPrice} placeholder="Optional" disabled={!canEditPlans} /></label></div><label>Billing<select bind:value={plan.billing} disabled={!canEditPlans}><option value="none">None</option><option value="one_time">One time</option><option value="monthly">Monthly</option><option value="yearly">Yearly</option></select></label><label>Description<textarea bind:value={plan.description} disabled={!canEditPlans}></textarea></label><label class="check"><input type="checkbox" bind:checked={plan.available} disabled={!canEditPlans} /> Available</label>{#if canEditPlans}<button class="primary" onclick={() => savePlan(plan)}>Save plan</button>{/if}</section>{/each}</div>
      {:else if page === 'releases'}
        <ReleaseWorkspace {releases} canManage={canManageReleases} onCommand={releaseCommand} />
        <ExtensionStoresWorkspace {publications} canManage={canManageReleases} onTransition={extensionTransition} onAccept={extensionAccept} chrome={chromeListing} canShow={canEditFlags} onSetVisible={setExtensionVisible} />
      {:else if page === 'admins'}
        {#if canEditAdmins}<section class="panel"><h2>Invite an administrator</h2><div class="toolbar"><input type="email" placeholder="name@example.com" bind:value={inviteEmail} /><select aria-label="Role for the new administrator" bind:value={inviteRole}>{#each roles as role (role)}<option value={role}>{roleLabel(role)}</option>{/each}</select><button class="primary" onclick={inviteAdmin} disabled={!inviteEmail}>Create setup link</button></div>{#if inviteURL}<label>One-time setup link<input value={inviteURL} readonly onfocus={(event) => event.currentTarget.select()} /></label>{/if}</section>{/if}
        <section class="panel"><h2>Administrators</h2>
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
        <section class="panel audit-filters"><div><label>Action<input placeholder="user.suspend" bind:value={auditAction} /></label>{#if canAuditAll}<label>Admin ID<input placeholder="Optional" bind:value={auditAdmin} /></label>{/if}<label>From<input type="datetime-local" bind:value={auditFrom} /></label><label>To<input type="datetime-local" bind:value={auditTo} /></label></div><div class="toolbar"><button onclick={loadAudit}>Apply filters</button>{#if canAuditAll}<button onclick={exportAudit}>Export CSV</button>{/if}<span>{audit.length} results on this page</span></div></section><section class="table-panel"><table><thead><tr><th>Time</th><th>Administrator</th><th>Action</th><th>Target</th></tr></thead><tbody>{#each audit as entry (entry.id)}<tr><td>{date(entry.createdAt)}</td><td>{auditActor(entry)}</td><td><code>{entry.action}</code></td><td>{entry.targetType} {entry.targetId || ''}</td></tr>{/each}</tbody></table></section>
      {:else if page === 'system'}
        <SystemWorkspace snapshot={system} mail={systemMail} failure={systemFailure} />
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
