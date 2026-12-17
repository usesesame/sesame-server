<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { getNotificationPreferences, type Account } from '../lib/auth'
  import { siteOrigin } from '../lib/runtime-config'
  import SupportChoice from '../lib/SupportChoice.svelte'
  import { browserLabel, browserOptions, desktopVersions } from '../lib/support-details'
  import PageHeader from '../lib/PageHeader.svelte'
  import Notice from '../lib/Notice.svelte'
  import Icon from '../lib/Icon.svelte'
  import {
    findSecretShapedText,
    getSupportMetadata,
    getSupportTicket,
    markSupportRead,
    getSupportTickets,
    closeSupportTicket,
    reopenSupportTicket,
    replyToSupportTicket,
    submitSupportRequest,
    supportCategoryLabel,
    SUPPORT_CATEGORIES,
    type SupportCategory,
    type SupportMetadata,
    type SupportTicketDetail,
    type SupportTicketStatus,
    type SupportTicketSummary,
  } from '../lib/support'
  import { CATEGORY_GUIDANCE, HELP_ENTRIES } from '../lib/support-answers'
  import { clearSupportDraft, loadSupportDraft, matchHelp, relatedOpenTickets, saveSupportDraft } from '../lib/support-help'

  export let account: Account | null = null
  export let onUnreadChange: (count: number) => void = () => {}

  let email = ''
  let subject = ''
  let message = ''
  let category: SupportCategory = 'general'
  let appVersion = ''
  let diagnosticCode = ''
  let browserIntegration = ''
  let requestId = ''
  let sending = false
  let receipt = ''
  let error = ''
  let tickets: SupportTicketSummary[] = []
  let selectedTicket: SupportTicketDetail | null = null
  let ticketsLoading = false
  let ticketLoading = false
  let portalError = ''
  const replies = new Map<string, string>()
  let reply = ''
  let versions: string[] = []
  let loadingVersions = false
  let browserPrefilled = false
  let detailError = ''
  let detailsOpen = false
  let ticketListRequest = 0
  let ticketSelection = 0
  let replySending = false
  let lifecycleWorking = false
  let supportMetadata: SupportMetadata | null = null
  let supportReplyEmail: boolean | null = null
  let ticketsLoaded = false
  let formOpen = false
  let draftReady = false
  let resumedDraft = false
  let dismissedHelp: string[] = []

  $: updating = lifecycleWorking || replySending
  $: hasDraft = Boolean(category !== 'general' || subject.trim() || message.trim() || appVersion || browserIntegration || diagnosticCode || requestId)
  $: browserChoices = browserIntegration && !browserOptions.some(option => option.value === browserIntegration)
    ? [...browserOptions, { value: browserIntegration, label: browserLabel(browserIntegration) }] : browserOptions
  $: guidance = CATEGORY_GUIDANCE[category]
  $: help = matchHelp(HELP_ENTRIES, category, `${subject} ${message}`).filter((entry) => !dismissedHelp.includes(entry.id))
  $: related = relatedOpenTickets(tickets, category)
  $: if (draftReady) saveSupportDraft({ category, subject, message })
  $: secretSignal = findSecretShapedText(`${subject}\n${message}\n${appVersion}`)
  $: replySecretSignal = findSecretShapedText(reply)
  $: mailUnavailable = supportMetadata !== null && supportMetadata.receiptEmail === false
  $: showEmailSettingsLink = account !== null && supportMetadata?.receiptEmail === true
  $: showForm = !account || formOpen

  async function loadVersions(event: Event & { currentTarget: HTMLDetailsElement }) {
    if (!event.currentTarget.isConnected || !event.currentTarget.open || loadingVersions) return
    loadingVersions = true
    try {
      const current = await desktopVersions(Boolean(account))
      versions = [...new Set([...current, ...versions])].slice(0, 4)
    } finally {
      loadingVersions = false
    }
  }

  function invalidDetail(event: Event & { currentTarget: HTMLInputElement }, label: string) {
    event.preventDefault()
    const input = event.currentTarget
    const details = input.closest('details')
    if (!details || details.querySelector('input:invalid') !== input) return
    details.open = true
    detailError = label + ' must start with a letter or number. Use only letters, numbers, dots, underscores and hyphens.'
    void tick().then(() => input.focus())
  }

  function acknowledge(node: HTMLElement, ticket: SupportTicketDetail) {
    let current = ticket
    let pending = false
    async function displayed() {
      const shown = current
      await tick()
      if (pending || shown !== selectedTicket || !node.isConnected || document.hidden || !shown.unreadCount) return
      const last = shown.messages.filter(message => message.authorRole === 'staff').at(-1)
      if (!last) return
      pending = true
      try {
        await markSupportRead(shown.id, last.id)
        const row = tickets.find(item => item.id === shown.id)
        if (row && row.updatedAt === shown.updatedAt) {
          tickets = tickets.map(item => item === row ? { ...item, unreadCount: 0 } : item)
          onUnreadChange(tickets.reduce((total, item) => total + item.unreadCount, 0))
        }
      } catch {
        pending = false
      }
    }
    const check = () => void displayed()
    document.addEventListener('visibilitychange', check)
    check()
    return {
      update(next: SupportTicketDetail) {
        if (current === next) return
        current = next
        pending = false
        check()
      },
      destroy() { document.removeEventListener('visibilitychange', check) },
    }
  }

  function supportEmailNotice(metadataUnavailable: boolean, metadata: SupportMetadata | null, currentAccount: Account | null, replyEmail: boolean | null) {
    if (metadataUnavailable) {
      return currentAccount
        ? 'Email is unavailable on this deployment. Replies from support appear here in the portal.'
        : 'Email is unavailable on this deployment, so no receipt will be sent. Keep the reference shown after you send.'
    }
    if (!metadata) return 'Replies appear in this portal. Whether email is sent depends on this deployment\'s mail configuration.'
    if (!currentAccount) return 'We will email a receipt to this address. Guest requests do not receive reply email.'
    if (!currentAccount.email) return 'Replies appear here in the portal. Add a recovery email to get replies to new requests by email.'
    if (replyEmail === false) return 'We email a receipt. Reply emails are off.'
    if (replyEmail === true) return 'We email a receipt and each reply.'
    return 'We will email a receipt. Reply email follows this account\'s notification setting.'
  }

  $: emailNotice = supportEmailNotice(mailUnavailable, supportMetadata, account, supportReplyEmail)

  async function loadEmailExpectations() {
    try { supportMetadata = await getSupportMetadata() } catch { supportMetadata = null }
    if (!account) return
    try { supportReplyEmail = (await getNotificationPreferences()).supportReplies } catch { supportReplyEmail = null }
  }

  onMount(() => {
    const query = new URLSearchParams(window.location.search)
    const prefill = (name: string) => (query.get(name) || '').trim()
    const newRequest = window.location.hash === '#new-request'
    const draft = loadSupportDraft()
    if (draft && (draft.subject || draft.message)) {
      formOpen = true
      category = draft.category
      subject = draft.subject
      message = draft.message
      resumedDraft = newRequest
    }
    if (!resumedDraft) {
      const prefilledCategory = prefill('category')
      if (SUPPORT_CATEGORIES.some((option) => option.value === prefilledCategory)) category = prefilledCategory as SupportCategory
      if (prefill('intent') === 'sync') {
        category = 'billing'
        subject = 'I want Sesame Sync'
        message = 'I would like to use Sesame Sync when it opens. Please tell me when I can pay for it.'
      }
      appVersion = prefill('appVersion').slice(0, 40)
      const reference = (value: string) => /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(value) ? value : ''
      diagnosticCode = reference(prefill('diagnosticCode'))
      browserIntegration = reference(prefill('browserIntegration'))
      browserPrefilled = Boolean(browserIntegration)
      requestId = reference(prefill('requestId'))
    }
    detailsOpen = Boolean(appVersion || browserIntegration || diagnosticCode || requestId)
    if (newRequest) void openForm()
    if (query.size > 0) formOpen = true
    if (account) {
      email = account.email ?? ''
      void loadTickets()
    }
    if (query.size > 0) window.history.replaceState({}, '', window.location.pathname + window.location.hash)
    draftReady = true
    void loadEmailExpectations()
  })

  const statusLabels: Record<SupportTicketStatus, string> = {
    open: 'Open',
    in_progress: 'In review',
    waiting: 'Reply sent',
    closed: 'Closed',
  }
  const statusKinds: Record<SupportTicketStatus, 'ok' | 'warn' | 'idle'> = {
    open: 'ok',
    in_progress: 'ok',
    waiting: 'warn',
    closed: 'idle',
  }

  const shortDate = new Intl.DateTimeFormat('en', { month: 'short', day: 'numeric' })

  function formatDate(value: string) {
    return new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value))
  }

  async function loadTickets(refreshThread = true) {
    if (!account) return
    const request = ++ticketListRequest
    ticketsLoading = true
    portalError = ''
    const selectionAtStart = ticketSelection
    try {
      const list = await getSupportTickets()
      if (request !== ticketListRequest) return
      const first = ticketsLoaded || selectedTicket ? null : list.find(ticket => ticket.unreadCount > 0) ?? list[0]
      tickets = list
      ticketsLoaded = true
      if (formOpen || ticketSelection !== selectionAtStart || ticketLoading) return
      if (!tickets.length) {
        selectedTicket = null
        formOpen = true
      } else if (first) {
        void selectTicket(first.id)
      } else if (selectedTicket && !tickets.some(ticket => ticket.id === selectedTicket?.id)) {
        selectedTicket = null
      } else if (refreshThread && selectedTicket) {
        void selectTicket(selectedTicket.id)
      }
    } catch (reason) {
      if (request !== ticketListRequest) return
      if (!ticketsLoaded && !selectedTicket && ticketSelection === selectionAtStart) formOpen = true
      portalError = reason instanceof Error ? reason.message : 'Your support requests could not be loaded.'
    } finally {
      if (request === ticketListRequest) ticketsLoading = false
    }
  }

  async function selectTicket(id: string) {
    if (sending || updating) return false
    const selection = ++ticketSelection
    ticketLoading = true
    portalError = ''
    try {
      const ticket = await getSupportTicket(id)
      if (selection !== ticketSelection) return false
      selectedTicket = ticket
      formOpen = false
      receipt = ''
      reply = replies.get(ticket.id) ?? ''
      return true
    } catch (reason) {
      if (selection === ticketSelection) portalError = reason instanceof Error ? reason.message : 'That support request could not be loaded.'
      return false
    } finally {
      if (selection === ticketSelection) ticketLoading = false
    }
  }

  async function openTicket(id: string) {
    if (!(await selectTicket(id))) return
    await tick()
    document.getElementById('support-thread-title')?.focus()
  }

  async function submit() {
    if (sending || ticketLoading) return
    error = ''; receipt = ''
    if (secretSignal) { error = `Remove ${secretSignal} before sending.`; return }
    sending = true
    try {
      const result = await submitSupportRequest({
        email, subject, message, category,
        ...(appVersion.trim() ? { appVersion: appVersion.trim() } : {}),
        ...(diagnosticCode.trim() ? { diagnosticCode: diagnosticCode.trim() } : {}),
        ...(browserIntegration.trim() ? { browserIntegration: browserIntegration.trim() } : {}),
        ...(requestId.trim() ? { requestId: requestId.trim() } : {}),
      })
      receipt = result.requestId
      selectedTicket = null
      browserPrefilled = false
      detailError = ''
      resumedDraft = false
      clearSupportDraft()
      subject = ''
      message = ''
      category = 'general'
      diagnosticCode = ''
      browserIntegration = ''
      requestId = ''
      appVersion = ''
      dismissedHelp = []
      detailsOpen = false
      if (account) void loadTickets()
      await tick()
      document.getElementById('new-request')?.focus()
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Support intake is temporarily unavailable.'
    } finally { sending = false }
  }

  async function openForm() {
    ++ticketSelection
    ticketLoading = false
    receipt = ''
    formOpen = true
    await tick()
    document.getElementById('new-request')?.focus()
  }

  async function backToRequest() {
    if (!selectedTicket || sending) return
    ++ticketSelection
    ticketLoading = false
    formOpen = false
    reply = replies.get(selectedTicket.id) ?? ''
    await tick()
    document.getElementById('support-thread-title')?.focus()
  }

  function helpHref(link: { path: string; site?: boolean }) {
    return link.site ? `${siteOrigin}${link.path}` : link.path
  }

  function updateReply(value: string) {
    if (!selectedTicket) return
    reply = value
    if (value) replies.set(selectedTicket.id, value)
    else replies.delete(selectedTicket.id)
  }

  async function sendReply() {
    if (!selectedTicket || replySending || lifecycleWorking) return
    portalError = ''
    if (replySecretSignal) { portalError = `Remove ${replySecretSignal} before sending.`; return }
    replySending = true
    try {
      const updated = await replyToSupportTicket(selectedTicket.id, reply.trim())
      selectedTicket = updated
      updateReply('')
      await loadTickets(false)
    } catch (reason) {
      portalError = reason instanceof Error ? reason.message : 'Your reply could not be sent.'
    } finally {
      replySending = false
    }
  }

  async function changeTicketLifecycle(action: 'close' | 'reopen') {
    if (!selectedTicket || lifecycleWorking || replySending) return
    lifecycleWorking = true
    portalError = ''
    try {
      const updated = action === 'close'
        ? await closeSupportTicket(selectedTicket.id)
        : await reopenSupportTicket(selectedTicket.id)
      selectedTicket = updated
      await loadTickets(false)
    } catch (reason) {
      portalError = reason instanceof Error ? reason.message : 'That request could not be updated.'
    } finally {
      lifecycleWorking = false
    }
  }
</script>

<div class="page support-page" class:has-requests={tickets.length > 0}>
  <PageHeader title="Support" />

  {#if account}
    <section class="group request-tools" aria-labelledby="support-requests-heading">
      <div class="group-head">
        <h2 class="section-title" id="support-requests-heading" tabindex="-1">Your requests</h2>
        <div class="button-row button-row-end">
          <button class="button button-text button-sm" type="button" on:click={() => loadTickets()} disabled={ticketsLoading || sending || updating}>{ticketsLoading ? 'Refreshing…' : 'Refresh'}</button>
          {#if showForm && selectedTicket && !tickets.some(item => item.id === selectedTicket?.id)}
            <button type="button" class="button button-secondary button-sm" disabled={sending} on:click={backToRequest}>Back to request</button>
          {/if}
          {#if !showForm}<button class="button button-secondary button-sm" type="button" on:click={openForm} disabled={updating}>{hasDraft ? 'Continue draft' : 'New request'}</button>{/if}
        </div>
      </div>
      {#if portalError}<p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />{portalError}</p>{/if}
    </section>
  {:else}
    <Notice title="Want a request history?">
      <p class="notice-body"><a href="/login">Sign in</a> before sending. Guest requests still enter the same staff queue, but a reference number alone never grants access to their contents.</p>
    </Notice>
  {/if}

  <div class="support-workspace" class:with-history={tickets.length > 0}>
    {#if account}
      {#if ticketsLoading && tickets.length === 0 && !showForm && !selectedTicket}
        <p class="rows-empty" role="status">Loading your requests…</p>
      {:else if tickets.length === 0 && ticketsLoaded && !selectedTicket && !receipt}
        <p class="visually-hidden">No requests yet.</p>
      {:else if tickets.length > 0}
        <div class="support-ticket-list" role="group" aria-label="Your support requests">
          {#each tickets as ticket (ticket.id)}
            <button
              type="button"
              aria-current={!showForm && selectedTicket?.id === ticket.id ? 'true' : undefined}
              disabled={sending || updating}
              on:click={() => openTicket(ticket.id)}
            >
              <span class="ticket-main">
                <strong>{ticket.subject}</strong>
                <small>{supportCategoryLabel(ticket.category)}</small>
              </span>
              <span class="ticket-end">
                <time datetime={ticket.updatedAt} title={formatDate(ticket.updatedAt)}>{shortDate.format(new Date(ticket.updatedAt))}</time>
                <span class={`status status-${statusKinds[ticket.status]}`}>{statusLabels[ticket.status]}</span>
                {#if ticket.unreadCount > 0}
                  <span class="tag tag-warn ticket-unread" aria-label={`${ticket.unreadCount} unread support ${ticket.unreadCount === 1 ? 'reply' : 'replies'}`}>{ticket.unreadCount}</span>
                {/if}
              </span>
            </button>
          {/each}
        </div>
      {/if}
    {/if}
    {#if showForm}
      <div class="support-intake">
        {#if receipt}
          <div class="support-receipt" role="status">
            <h2 class="support-title" id="new-request" tabindex="-1">Request {receipt}</h2>
            <p class="group-note">{account ? 'Your request was sent. Follow replies here.' : 'Keep this reference for any follow-up.'}</p>
            <div class="button-row">
              {#if account}
                <button class="button" type="button" disabled={ticketLoading} on:click={() => openTicket(receipt)}>View request</button>
              {/if}
              <button class="button button-secondary" type="button" on:click={openForm}>Send another request</button>
            </div>
          </div>
        {:else}
          <h2 class="support-title" id="new-request" tabindex="-1">New request</h2>
          {#if resumedDraft}<p class="group-note" role="status">We kept your unfinished request. Check the topic and message before sending.</p>{/if}
          <p class="support-response-expectation">We aim to reply within 3 business days.</p>
          {#if related.length > 0}
            <Notice title="Open request on this topic" role="status" label="Existing request">
              <p class="notice-body">{related[0].subject}</p>
              <button slot="action" class="button button-secondary button-sm" type="button" disabled={sending || ticketLoading} on:click={() => openTicket(related[0].id)}>Open request</button>
            </Notice>
          {/if}
          <form on:submit|preventDefault={submit}>
            <fieldset class="support-form" disabled={sending}>
              {#if !account}<label>Email<input type="email" bind:value={email} autocomplete="email" required maxlength="254" /></label>{/if}
              <SupportChoice label="Topic" options={SUPPORT_CATEGORIES} bind:value={category} />
              <label>Short title<input type="text" bind:value={subject} required minlength="3" maxlength="120" /></label>
              <label>Message<textarea bind:value={message} required minlength="20" maxlength="4000" rows="5" placeholder={guidance.placeholder} aria-describedby="support-safety" aria-invalid={secretSignal ? 'true' : undefined}></textarea></label>
              <p id="support-safety" class={secretSignal ? 'inline-notice inline-danger' : 'field-hint'}>{#if secretSignal}<Icon name="error" size={15} />{/if}{secretSignal ? `This looks like ${secretSignal}. Remove it before sending.` : 'Leave out passwords, sign-in codes and recovery keys.'}</p>
              <details class="support-info">
                <summary><Icon name="chevron" />What to include</summary>
                <aside class="support-guide" aria-label="What to include">
                  <div><h3>Helpful</h3><ul>{#each guidance.include as item (item)}<li>{item}</li>{/each}</ul></div>
                  <div><h3>Never send</h3><ul><li>Passwords or codes</li><li>Vault or export files</li><li>Recovery kits or keys</li></ul></div>
                </aside>
              </details>
              {#if help.length > 0}
                <section class="support-help" aria-label="Answers that may help">
                  <h3>Suggested answers</h3>
                  {#each help as entry (entry.id)}
                    <article>
                      <h4>{entry.title}</h4>
                      <p>{entry.answer}</p>
                      <div class="button-row">
                        {#if entry.link}<a class="button button-text button-sm button-flush" href={helpHref(entry.link)}>{entry.link.label}</a>{/if}
                        <button class="button button-text button-sm" type="button" on:click={() => (dismissedHelp = [...dismissedHelp, entry.id])}>Not what I need</button>
                      </div>
                    </article>
                  {/each}
                </section>
              {/if}
              <details class="support-advanced" bind:open={detailsOpen} on:toggle={loadVersions}>
                <summary><Icon name="chevron" />Technical details <span>Optional</span></summary>
                <div class="support-advanced-fields">
                  <div class="version-field">
                    <label>App version<input type="text" bind:value={appVersion} maxlength="40" placeholder="Version number" /></label>
                    {#if versions?.length}
                      <div class="version-options" role="group" aria-label="Released desktop versions">
                        {#each versions as version (version)}
                          <button type="button" aria-pressed={version === appVersion} on:click={() => appVersion = version}>{version}</button>
                        {/each}
                      </div>
                    {/if}
                  </div>
                  <label>Diagnostic code<input type="text" bind:value={diagnosticCode} on:invalid={(event) => invalidDetail(event, 'Diagnostic code')} on:input={() => detailError = ''} maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9._\-]*" placeholder="UI-7F2A" /></label>
                  {#if category === 'browser_helper' || browserPrefilled || browserIntegration}
                    <SupportChoice label="Browser autofill setup" options={browserChoices} bind:value={browserIntegration} />
                  {/if}
                  <label>Request ID<input type="text" bind:value={requestId} on:invalid={(event) => invalidDetail(event, 'Request ID')} on:input={() => detailError = ''} maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9._\-]*" placeholder="req-1234" /></label>
                </div>
                {#if detailError}<p class="inline-notice inline-danger" role="alert">{detailError}</p>{/if}
              </details>
              <p class="support-email-note">{emailNotice}{#if showEmailSettingsLink}&nbsp;<a href="/account/notifications">Change your reply email setting</a>.{/if}</p>
              {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
              <div class="button-row"><button class="button" type="submit" disabled={sending || ticketLoading || !!secretSignal}>{sending ? 'Sending…' : 'Send request'}</button></div>
            </fieldset>
          </form>
        {/if}
      </div>
    {:else if selectedTicket || tickets.length > 0}
      <div class="support-thread" aria-live="polite">
        {#if ticketLoading}
          <p class="rows-empty">Loading request…</p>
        {:else if selectedTicket}
          <header class="support-thread-head">
            <div>
              <h3 use:acknowledge={selectedTicket} id="support-thread-title" tabindex="-1">{selectedTicket.subject}</h3>
              <p class="row-meta row-facts">
                <span>{supportCategoryLabel(selectedTicket.category)}</span>
                <span>Opened {formatDate(selectedTicket.createdAt)}</span>
              </p>
            </div>
            <span class={`status status-${statusKinds[selectedTicket.status]}`}>{statusLabels[selectedTicket.status]}</span>
          </header>
          <details class="support-info">
            <summary><Icon name="chevron" />Request details</summary>
            <p class="row-meta">Request {selectedTicket.id}</p>
            <div class="row-meta row-facts support-ticket-meta">
              {#if selectedTicket.appVersion}<span>Sesame <span class="version">{selectedTicket.appVersion}</span></span>{/if}
              {#if selectedTicket.diagnosticCode}<span>Diagnostic code {selectedTicket.diagnosticCode}</span>{/if}
              {#if selectedTicket.browserIntegration}<span>Browser autofill: {browserLabel(selectedTicket.browserIntegration)}</span>{/if}
              {#if selectedTicket.requestId}<span>Request ID {selectedTicket.requestId}</span>{/if}
            </div>
          </details>
          <div class="support-messages">
            {#each selectedTicket.messages as item (item.id)}
              <article class:staff={item.authorRole === 'staff'}>
                <div><strong>{item.authorRole === 'staff' ? 'Sesame support' : 'You'}</strong><time datetime={item.createdAt}>{formatDate(item.createdAt)}</time></div>
                <p>{item.body}</p>
              </article>
            {/each}
          </div>
          {#if selectedTicket.status === 'closed'}
            <p class="support-closed-note">{selectedTicket.autoClosed ? 'This request closed automatically after a period of inactivity.' : 'This request is closed.'} {selectedTicket.canReopen ? 'You can reopen it within 30 days of closing.' : 'Start a new request if you still need help.'}</p>
          {:else}
            <form class="support-reply" on:submit|preventDefault={sendReply}>
              <label>Add a follow-up<textarea value={reply} on:input={event => updateReply(event.currentTarget.value)} disabled={updating} required minlength="2" maxlength="4000" rows="4" aria-describedby="support-reply-safety" aria-invalid={replySecretSignal ? 'true' : undefined}></textarea></label>
              <p id="support-reply-safety" class={replySecretSignal ? 'inline-notice inline-danger' : 'field-hint'}>{#if replySecretSignal}<Icon name="error" size={15} />{/if}{replySecretSignal ? `This looks like ${replySecretSignal}. Remove it before sending.` : 'Do not include credentials, codes, vault exports, or screenshots.'}</p>
              <div class="button-row"><button class="button button-sm" type="submit" disabled={updating || reply.trim().length < 2 || !!replySecretSignal}>{replySending ? 'Sending…' : 'Send follow-up'}</button></div>
            </form>
          {/if}
          <div class="support-lifecycle-actions">
            {#if selectedTicket.canClose}<button class="button button-text button-sm button-flush" type="button" disabled={updating} on:click={() => changeTicketLifecycle('close')}>{lifecycleWorking ? 'Updating...' : 'Close request'}</button>
            {:else if selectedTicket.canReopen}<button class="button button-secondary button-sm" type="button" disabled={updating} on:click={() => changeTicketLifecycle('reopen')}>{lifecycleWorking ? 'Updating...' : 'Reopen request'}</button>{/if}
          </div>
        {:else}
          <p class="rows-empty">Choose a request to read its conversation.</p>
        {/if}
      </div>
    {/if}
  </div>

  <section class="group support-faq" aria-labelledby="faq-title">
    <h2 class="section-title" id="faq-title">Common questions</h2>
    <div class="faq-block">
      <details><summary>Can I download Sesame now?</summary><p>Yes. Sesame is a free download for Windows and Linux.</p></details>
      <details><summary>Can support unlock my vault?</summary><p>No. Use your recovery kit, PIN, or Windows Hello. Without an unlock method, the vault cannot be recovered.</p></details>
      <details><summary>What can I import?</summary><p>Bitwarden, 1Password, major browsers, other password managers and authenticator apps. The import screen lists every format.</p></details>
      <details><summary>Does Sync work yet?</summary><p>Yes, on a server you run. Sync is in the latest desktop release and is off until you turn it on. Sesame Sync, which is Sync on our servers, is not open yet, and the <a href={`${siteOrigin}/roadmap#sync`}>roadmap</a> has the details.</p></details>
      <details><summary>Is there a mobile app or browser extension?</summary><p>The Android app is in closed testing. The <a href={`${siteOrigin}/support#pair-browser`}>browser pairing guide</a> lists which extension and desktop versions work together.</p></details>
      <details><summary>Where is my vault stored?</summary><p>On your computer.</p></details>
      <details><summary>Has Sesame been independently reviewed?</summary><p>Not yet. The <a href={`${siteOrigin}/security`}>security page</a> shows what that means for the current release.</p></details>
    </div>
  </section>
</div>
