<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { getNotificationPreferences, type Account } from '../lib/auth'
  import { siteOrigin } from '../lib/runtime-config'
  import { sentenceCase, when } from '../lib/when'
  import Choice from '../lib/Choice.svelte'
  import { SAFE_TO_SEND, browserLabel, browserOptions, desktopVersions } from '../lib/support-details'
  import PageHeader from '../lib/PageHeader.svelte'
  import Notice from '../lib/Notice.svelte'
  import Toast from '../lib/Toast.svelte'
  import Icon from '../lib/Icon.svelte'
  import { fold, grow, rise } from '../lib/motion'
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
  let actionError = ''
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
  $: sentDetails = selectedTicket ? [
    selectedTicket.appVersion && `Sesame ${selectedTicket.appVersion}`,
    selectedTicket.diagnosticCode && `Diagnostic code ${selectedTicket.diagnosticCode}`,
    selectedTicket.browserIntegration && `Browser autofill: ${browserLabel(selectedTicket.browserIntegration)}`,
    selectedTicket.requestId && `Request ID ${selectedTicket.requestId}`,
  ].filter(Boolean) : []
  $: hasDraft = Boolean(category !== 'general' || subject.trim() || message.trim() || appVersion || browserIntegration || diagnosticCode || requestId)
  $: browserChoices = browserIntegration && !browserOptions.some(option => option.value === browserIntegration)
    ? [...browserOptions, { value: browserIntegration, label: browserLabel(browserIntegration) }] : browserOptions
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
    waiting: 'Waiting',
    closed: 'Closed',
  }
  const statusKinds: Record<SupportTicketStatus, 'ok' | 'warn' | 'idle'> = {
    open: 'ok',
    in_progress: 'ok',
    waiting: 'warn',
    closed: 'idle',
  }

  function formatDate(value: string) {
    return sentenceCase(when(value, { withTime: true }))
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
      tickets = list
      ticketsLoaded = true
      if (formOpen || ticketSelection !== selectionAtStart || ticketLoading) return
      if (!tickets.length) {
        selectedTicket = null
        formOpen = true
      } else if (selectedTicket && !tickets.some(ticket => ticket.id === selectedTicket?.id)) {
        selectedTicket = null
      } else if (refreshThread && selectedTicket) {
        void selectTicket(selectedTicket.id)
      }
    } catch (reason) {
      if (request !== ticketListRequest) return
      if (!tickets.length && !selectedTicket && ticketSelection === selectionAtStart) formOpen = true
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
      if (!tickets.some(item => item.id === ticket.id)) tickets = [ticket, ...tickets]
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

  function enterView() {
    if (account && !window.history.state?.supportView) window.history.pushState({ supportView: true }, '')
  }

  function returnToList() {
    if (window.history.state?.supportView) window.history.back()
    else void showList()
  }

  function historyMoved(event: PopStateEvent) {
    if (event.state?.supportView || window.location.hash === '#top' || (!formOpen && !selectedTicket)) return
    if (sending || updating) window.history.pushState({ supportView: true }, '')
    else if (tickets.length) void showList()
  }

  export function openList() {
    if ((formOpen || selectedTicket) && !sending && !updating) returnToList()
  }

  async function openTicket(id: string) {
    if (!(await selectTicket(id))) return
    enterView()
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
    if (draftReady && !formOpen && !selectedTicket) enterView()
    dropLateReads()
    selectedTicket = null
    receipt = ''
    formOpen = true
    await tick()
    document.getElementById('new-request')?.focus()
  }

  async function showList() {
    dropLateReads()
    selectedTicket = null
    receipt = ''
    formOpen = tickets.length === 0
    if (!ticketsLoaded) void loadTickets()
    await tick()
    document.getElementById(formOpen ? 'new-request' : 'support-requests-heading')?.focus()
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

  function dropLateReads() {
    ++ticketSelection
    ticketLoading = false
  }

  async function sendReply() {
    if (!selectedTicket || replySending || lifecycleWorking) return
    actionError = ''
    if (replySecretSignal) { actionError = `Remove ${replySecretSignal} before sending.`; return }
    dropLateReads()
    replySending = true
    try {
      const updated = await replyToSupportTicket(selectedTicket.id, reply.trim())
      selectedTicket = updated
      updateReply('')
      await loadTickets(false)
    } catch (reason) {
      actionError = reason instanceof Error ? reason.message : 'Your reply could not be sent.'
    } finally {
      replySending = false
    }
  }

  async function changeTicketLifecycle(action: 'close' | 'reopen') {
    if (!selectedTicket || lifecycleWorking || replySending) return
    dropLateReads()
    lifecycleWorking = true
    actionError = ''
    try {
      const updated = action === 'close'
        ? await closeSupportTicket(selectedTicket.id)
        : await reopenSupportTicket(selectedTicket.id)
      selectedTicket = updated
      await loadTickets(false)
    } catch (reason) {
      actionError = reason instanceof Error ? reason.message : 'That request could not be updated.'
    } finally {
      lifecycleWorking = false
    }
  }
</script>

<svelte:window on:popstate={historyMoved} />
<svelte:document on:visibilitychange={() => { if (!document.hidden && ticketsLoaded && !formOpen && !updating && !ticketLoading) void loadTickets() }} />

{#snippet back()}
  <button class="button button-text button-sm support-back" type="button" on:click={returnToList} disabled={sending || updating}><Icon name="chevron" />All requests</button>
{/snippet}

<div class="page support-page">
  <PageHeader title="Support" />

  {#if !account}
    <Notice title="Sign in to keep your requests in one place.">
      <a slot="action" class="button button-secondary button-sm" href="/login">Sign in</a>
    </Notice>
  {/if}
  {#if portalError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{portalError}<button class="button button-text button-sm" type="button" on:click={() => loadTickets()} disabled={ticketsLoading}>Try again</button></p>{/if}

  {#if showForm}
    <section class="group" aria-labelledby="new-request" in:rise>
      {#if tickets.length > 0}<div class="group-head">{@render back()}</div>{/if}
      <div class="support-card">
        <h2 class="support-title" id="new-request" tabindex="-1">{receipt ? 'Request sent' : 'New request'}</h2>
        {#if receipt}
          <div class="support-receipt" role="status">
            <p class="row-meta">Request {receipt}. {account ? 'Replies appear here.' : 'Keep this reference for any follow-up.'}</p>
            <div class="button-row">
              {#if account}<button class="button" type="button" disabled={ticketLoading} on:click={() => openTicket(receipt)}>View request</button>{/if}
              <button class="button button-secondary" type="button" on:click={openForm}>Send another request</button>
            </div>
          </div>
        {:else}
          {#if resumedDraft}<p class="row-meta" role="status">We kept your unfinished request. Check the topic and message before sending.</p>{/if}
          {#if related.length > 0}
            <div transition:fold>
              <Notice title="Open request on this topic" role="status" label="Existing request">
                <p class="notice-body">{related[0].subject}</p>
                <button slot="action" class="button button-secondary button-sm" type="button" disabled={sending || ticketLoading} on:click={() => openTicket(related[0].id)}>Open request</button>
              </Notice>
            </div>
          {/if}
        <form on:submit|preventDefault={submit}>
          <fieldset class="support-form" disabled={sending}>
            {#if !account}<label>Email<input type="email" bind:value={email} autocomplete="email" required maxlength="254" /></label>{/if}
            <Choice label="Topic" options={SUPPORT_CATEGORIES} bind:value={category} />
            <label>Short title<input type="text" bind:value={subject} required minlength="3" maxlength="120" /></label>
            <label>Message<textarea bind:value={message} required minlength="20" maxlength="4000" rows="5" placeholder={CATEGORY_GUIDANCE[category].placeholder} aria-describedby="support-safety" aria-invalid={secretSignal ? 'true' : undefined}></textarea></label>
            <p id="support-safety" class={secretSignal ? 'inline-notice inline-danger' : 'field-hint'}>{#if secretSignal}<Icon name="error" size={15} />{/if}{secretSignal ? `This looks like ${secretSignal}. Remove it before sending.` : SAFE_TO_SEND}</p>
            {#if help.length > 0}
              <section class="support-help" aria-label="Answers that may help" transition:fold>
                <h3>Suggested answers</h3>
                {#each help as entry (entry.id)}
                  <article transition:fold>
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
                  <Choice label="Browser autofill setup" options={browserChoices} bind:value={browserIntegration} />
                {/if}
                <label>Request ID<input type="text" bind:value={requestId} on:invalid={(event) => invalidDetail(event, 'Request ID')} on:input={() => detailError = ''} maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9._\-]*" placeholder="req-1234" /></label>
              </div>
              {#if detailError}<p class="inline-notice inline-danger" role="alert">{detailError}</p>{/if}
            </details>
            <p class="support-email-note">We aim to reply within 3 business days. {emailNotice}{#if showEmailSettingsLink}&nbsp;<a href="/account">Change your reply email setting</a>.{/if}</p>
            {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
            <div class="button-row"><button class="button" type="submit" disabled={sending || ticketLoading || !!secretSignal}>{sending ? 'Sending…' : 'Send request'}</button></div>
          </fieldset>
        </form>
        {/if}
      </div>
    </section>
  {:else if selectedTicket}
    <section class="group" aria-labelledby="support-thread-title" in:rise>
      <div class="group-head">
        {@render back()}
        {#if selectedTicket.canClose}<button class="button button-text button-sm" type="button" disabled={updating} on:click={() => changeTicketLifecycle('close')}>{lifecycleWorking ? 'Closing…' : 'Close request'}</button>
        {:else if selectedTicket.canReopen}<button class="button button-secondary button-sm" type="button" disabled={updating} on:click={() => changeTicketLifecycle('reopen')}>{lifecycleWorking ? 'Reopening…' : 'Reopen request'}</button>{/if}
      </div>
      <div class="support-card support-thread" aria-live="polite" {@attach grow}>
        <header class="support-thread-head">
          <div>
            <h3 use:acknowledge={selectedTicket} id="support-thread-title" tabindex="-1">{selectedTicket.subject}</h3>
            <p class="row-meta row-facts"><span>{supportCategoryLabel(selectedTicket.category)}</span><span>Opened {when(selectedTicket.createdAt)}</span><span>Request {selectedTicket.id}</span></p>
          </div>
          <span class={`status status-${statusKinds[selectedTicket.status]}`}>{statusLabels[selectedTicket.status]}</span>
        </header>
        <div class="support-messages">
          {#each selectedTicket.messages as item, index (item.id)}
            <article class:staff={item.authorRole === 'staff'}>
              <div><strong>{item.authorRole === 'staff' ? 'Sesame support' : 'You'}</strong><time datetime={item.createdAt}>{formatDate(item.createdAt)}</time></div>
              <p>{item.body}</p>
              {#if index === 0 && sentDetails.length > 0}<small class="row-facts">{#each sentDetails as detail (detail)}<span>{detail}</span>{/each}</small>{/if}
            </article>
          {/each}
        </div>
        {#if selectedTicket.status === 'closed'}
          <p class="support-closed-note">{selectedTicket.autoClosed ? 'This request closed by itself after a period without messages.' : 'This request is closed.'} {selectedTicket.canReopen ? 'You can reopen it within 30 days of closing.' : 'Start a new request if you still need help.'}</p>
        {:else}
          <form class="support-reply" on:submit|preventDefault={sendReply}>
            <label>Reply<textarea value={reply} on:input={event => updateReply(event.currentTarget.value)} disabled={updating} required minlength="2" maxlength="4000" rows="3" aria-describedby="support-reply-safety" aria-invalid={replySecretSignal ? 'true' : undefined}></textarea></label>
            <div class="support-send">
              <p id="support-reply-safety" class={replySecretSignal ? 'inline-notice inline-danger' : 'field-hint'}>{#if replySecretSignal}<Icon name="error" size={15} />{/if}{replySecretSignal ? `This looks like ${replySecretSignal}. Remove it before sending.` : SAFE_TO_SEND}</p>
              <button class="button" type="submit" disabled={updating || reply.trim().length < 2 || !!replySecretSignal}>{replySending ? 'Sending…' : 'Send reply'}</button>
            </div>
          </form>
        {/if}
      </div>
    </section>
  {:else if tickets.length > 0}
    <section class="group" aria-labelledby="support-requests-heading" in:rise>
      <div class="group-head">
        <h2 class="section-title" id="support-requests-heading" tabindex="-1">Your requests</h2>
        <button class="button button-secondary button-sm" type="button" on:click={openForm}>{hasDraft ? 'Continue draft' : 'New request'}</button>
      </div>
      <ul class="rows support-tickets">
        {#each tickets as ticket (ticket.id)}
          <li>
            <button type="button" disabled={ticketLoading} on:click={() => openTicket(ticket.id)}>
              <span class="row-text">
                <span class="row-name"><strong>{ticket.subject}</strong></span>
                <span class="row-meta row-facts"><span>{supportCategoryLabel(ticket.category)}</span><time datetime={ticket.updatedAt} title={formatDate(ticket.updatedAt)}>Updated {when(ticket.updatedAt)}</time></span>
              </span>
              <span class={`status status-${ticket.unreadCount > 0 ? 'new' : statusKinds[ticket.status]}`}>{ticket.unreadCount > 0 ? 'New reply' : statusLabels[ticket.status]}</span>
              <Icon name="chevron" />
            </button>
          </li>
        {/each}
      </ul>
    </section>
  {:else if ticketsLoading}
    <div class="page-loading" role="status"><span class="session-spinner" aria-hidden="true"></span><p>Loading your requests</p></div>
  {/if}

  {#if !selectedTicket}
    <section class="group" aria-labelledby="faq-title">
      <h2 class="section-title" id="faq-title">Common questions</h2>
      <div class="faq-block">
        <details><summary>Can support unlock my vault?</summary><p>No. Use your recovery kit, PIN, or Windows Hello. Without an unlock method, the vault cannot be recovered.</p></details>
        <details><summary>Does Sync work yet?</summary><p>Yes, on a server you run. Sync is in the latest desktop release and is off until you turn it on. Sesame Sync, which is Sync on our servers, is not open yet, and the <a href={`${siteOrigin}/roadmap#sync`}>roadmap</a> has the details.</p></details>
        <details><summary>Is there a mobile app or browser extension?</summary><p>The Android app is in closed testing. The <a href={`${siteOrigin}/support#pair-browser`}>browser pairing guide</a> lists which extension and desktop versions work together.</p></details>
        <details><summary>Has Sesame been independently reviewed?</summary><p>Not yet. The <a href={`${siteOrigin}/security`}>security page</a> shows what that means for the current release.</p></details>
      </div>
    </section>
  {/if}
</div>
<Toast bind:error={actionError} />
