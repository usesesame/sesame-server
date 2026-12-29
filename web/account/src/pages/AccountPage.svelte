<script lang="ts">
  import { onDestroy, onMount, tick } from 'svelte'
  import {
    cancelDesktopLink,
    changePassword,
    checkUsername,
    chooseUsername,
    listNotices,
    removeRecoveryEmail,
    replaceRecoveryCode,
    requestRecoveryEmail,
    createDesktopLink,
    deleteAccount,
    deleteSyncVault,
    getAccountBootstrap,
    getAccountActivity,
    getNotificationPreferences,
    updateNotificationPreferences,
    getDesktopLink,
    getSyncVault,
    listDesktopDevices,
    listSessions,
    reauthenticate,
    requestEmailChange,
    requestEmailVerification,
    revokeAllSessions,
    revokeDesktopDevice,
    renameDesktopDevice,
    revokeSession,
    type Account,
    type AccountActivityEvent,
    type AccountNotice,
    type NotificationPreferences,
    type AuthState,
    type AccountAccess,
    type AccountSession,
    type DesktopDevice,
    type DesktopLink,
    type SyncVaultStatus,
    type VerificationEmail,
  } from '../lib/auth'
  import { getBillingState, type BillingState } from '../lib/billing'
  import { confirmWithPasskey, deletePasskey, listPasskeys, passkeysSupported, registerPasskey, type PasskeyInfo } from '../lib/passkey'
  import { siteOrigin } from '../lib/runtime-config'
  import { safeMailLink, type MailLink } from '../lib/mail-link'
  import { capabilities, capabilityEnabled, type CapabilityConfig } from '../lib/capabilities'
  import PasswordSetupForm from '../lib/PasswordSetupForm.svelte'
  import { nextStep, verificationEmailSentence } from '../lib/next-step'
  import { describeActivity } from '../lib/activity'
  import { accountPath, accountTabLabel, type AccountTab } from '../lib/account-routes'
  import { browserKind, endsSoon, kindOfDevice, newerVersion, platformName } from '../lib/devices'
  import { sentenceCase, when } from '../lib/when'
  import { fold, grow } from '../lib/motion'
  import DeviceIcon from '../lib/DeviceIcon.svelte'
  import PageHeader from '../lib/PageHeader.svelte'
  import Notice from '../lib/Notice.svelte'
  import Toast from '../lib/Toast.svelte'
  import Icon from '../lib/Icon.svelte'
  import UsernameField from '../lib/UsernameField.svelte'
  import RecoveryCodeStep from '../lib/RecoveryCodeStep.svelte'
  import ContactCodeForm from '../lib/ContactCodeForm.svelte'
  import { emailDeliveryAvailable, emailDisabled } from '../lib/email-delivery'
  import { ApiError } from '../lib/api'
  import { normalizeUsername, usernameProblem } from '../lib/usernames'

  export let account: Account | null
  export let authState: AuthState = { state: 'loading' }
  export let onSignedOut: () => void
  export let busy = ''
  export let tab: AccountTab = 'overview'
  export let onSelectTab: (next: AccountTab) => void = (next) => { tab = next }
  export let onAccountChanged: (next: Account) => void = (next) => { account = next }

  let shownTab: AccountTab | null = null
  let now = Date.now()
  let clock: number | undefined
  let poll: number | undefined

  let changes = 0
  let error = ''
  let notice = ''
  let form = ''
  let formId = ''
  let formError = ''
  let draft = ''
  let password = ''
  let passwordInput: HTMLInputElement | undefined
  let access: AccountAccess | null = null
  let capabilityConfig: CapabilityConfig | null = null
  let accessLoaded = false
  let accessLoading = false
  let accessFailed = false
  let detailsHeading: HTMLHeadingElement
  let credentialSetupRequired = false
  let passwordSet = true
  let connectedDesktops = 0
  let verificationEmail: VerificationEmail | undefined
  let billingAvailable = false
  let mail: MailLink | null = null
  let billingState: BillingState['state'] | null = null
  let billingRequested = false
  let recoveryCodeSet = false

  let usernameDraft = ''
  let usernamePassword = ''
  let usernameError = ''
  let usernameField: UsernameField | undefined
  let usernameInput: HTMLInputElement | undefined
  let newCode: { code: string; username: string } | null = null

  let canSendEmail: boolean | undefined
  let recoveryEmailPending = ''

  let notices: AccountNotice[] = []
  let noticesLoading = false
  let noticesError = ''

  let newPassword = ''
  let confirmPassword = ''
  let passkeys: PasskeyInfo[] = []
  let passkeysLoaded = false
  let passkeyError = ''
  let passkeyNameInput: HTMLInputElement | undefined
  const canUsePasskey = passkeysSupported()

  let sessions: AccountSession[] = []
  let sessionsLoaded = false
  let sessionsLoading = false
  let sessionError = ''
  let sessionsHeading: HTMLHeadingElement | undefined

  let link: DesktopLink | null = null
  let copied = false
  let connectOpen = false
  let connectPassword = ''
  let connectPasswordInput: HTMLInputElement | undefined
  let linkTotal = 0
  let linkTotalCode = ''
  let devices: DesktopDevice[] = []
  let devicesLoaded = false
  let devicesLoading = false
  let deviceError = ''

  let syncVault: SyncVaultStatus | null = null

  let activity: AccountActivityEvent[] = []
  let activityLoaded = false
  let activityLoading = false
  let allActivity = false
  let activityError = ''

  let notificationPreferences: NotificationPreferences = { betaReleases: false, supportReplies: false, productAnnouncements: false }
  let notificationPreferencesLoaded = false
  let notificationPreferencesLoading = false
  let notificationPreferencesError = ''

  $: if (sessionsHeading && (sessionsLoaded || sessionError)) void showLinkedSessions(sessionsHeading)
  $: removeDeviceNote = syncVault && !syncVault.hasVault
    ? 'Its vault stays on it.'
    : `Its vault stays on it. ${syncVault ? 'It' : 'If you use Sync, it'} also stays in your synced vault until you remove it in Sync on another device.`
  $: codeShown = link?.state === 'pending' && Boolean(link.code) && linkSeconds > 0
  $: connectShown = connectOpen || codeShown || (devices.length === 0 && (devicesLoaded || Boolean(deviceError)))
  $: linkSeconds = link?.expiresAt ? Math.max(0, Math.ceil((new Date(link.expiresAt).getTime() - now) / 1000)) : 0
  $: linkCountdown = `${Math.floor(linkSeconds / 60)}:${String(linkSeconds % 60).padStart(2, '0')}`
  $: desktopCode = link?.code ? splitDesktopCode(link.code) : { prefix: '', groups: [] as string[] }
  $: trackLinkTotal(link?.code ?? '', linkSeconds)
  $: linkFraction = linkTotal > 0 ? Math.min(1, linkSeconds / linkTotal) : 0
  $: if (tab !== shownTab) showTab(tab)
  $: betaGranted = access?.betaAccess ?? account?.betaAccess ?? false
  $: desktopCount = devicesLoaded ? devices.length : connectedDesktops
  $: liveSyncLicence = access?.licences.some((licence) => licence.product === 'sync' && (licence.status === 'grace_period' || (licence.status === 'active' && (!licence.expiresAt || Date.parse(licence.expiresAt) > now)))) ?? false
  $: if (tab === 'devices' && billingAvailable && syncVault?.hasVault && !liveSyncLicence && !billingRequested) { billingRequested = true; void loadBillingState() }
  $: showPlanLink = billingAvailable && !liveSyncLicence && (billingState === 'none' || billingState === 'ended')
  $: step = account && (accessLoaded || (accessFailed && !account.ready))
    ? nextStep({
        email: account.email ?? '',
        ready: account.ready,
        betaGranted,
        desktopLinkReady,
        connectedDesktops: desktopCount,
        verificationEmail,
      })
    : null
  $: desktopLinkReady = Boolean(account?.ready && betaGranted && capabilityConfig && capabilityEnabled(capabilityConfig, 'desktopLinking'))
  $: desktopLinkBlocker = !account?.ready
    ? 'Verify your email before connecting a device.'
    : !betaGranted
      ? 'You need beta access to connect a device.'
      : !capabilityConfig
        ? 'Sesame could not confirm which features are available. Check your connection and reload.'
        : 'Connecting a device is turned off at the moment.'

  onMount(() => {
    clock = window.setInterval(() => { now = Date.now() }, 1000)
    poll = window.setInterval(() => {
      if (link?.state === 'pending') void refreshDesktopLink()
    }, 5000)
    void loadAccess()
    void emailDeliveryAvailable().then(available => { canSendEmail = available })
  })

  onDestroy(() => {
    if (clock) window.clearInterval(clock)
    if (poll) window.clearInterval(poll)
  })

  async function loadAccess() {
    if (accessLoading) return
    accessLoading = true
    try {
      const [bootstrap, configuration] = await fresh(() => Promise.all([getAccountBootstrap(), capabilities()]))
      access = bootstrap.access
      capabilityConfig = configuration
      credentialSetupRequired = bootstrap.security?.credentialSetupRequired === true
      passwordSet = bootstrap.security?.passwordSet !== false
      recoveryCodeSet = bootstrap.security?.recoveryCodeSet === true
      connectedDesktops = bootstrap.security?.connectedDesktops ?? 0
      verificationEmail = bootstrap.verificationEmail
      billingAvailable = bootstrap.capabilities?.billing === true
      mail = safeMailLink(bootstrap.mail)
      accessLoaded = true
      accessFailed = false
    } catch { accessFailed = true }
    finally { accessLoading = false }
  }

  async function retryAccess() {
    await loadAccess()
    if (!accessLoaded) return
    await tick()
    if (document.activeElement === document.body) detailsHeading?.focus()
  }

  function splitDesktopCode(value: string) {
    const prefix = value.startsWith('SESAME-') ? 'SESAME-' : ''
    const code = prefix ? value.slice(prefix.length) : value
    return { prefix, groups: code.replace(/\s+/g, '').match(/.{1,4}/g) ?? [code] }
  }

  function trackLinkTotal(code: string, seconds: number) {
    if (code !== linkTotalCode) { linkTotalCode = code; linkTotal = seconds }
    else if (seconds > linkTotal) linkTotal = seconds
  }

  function plural(count: number, word: string) {
    if (count === 0) return `no ${word}s`
    return `${count} ${word}${count === 1 ? '' : 's'}`
  }

  function showTab(next: AccountTab) {
    const first = shownTab === null
    shownTab = next
    if (!first) { closeForm(); connectOpen = false; connectPassword = ''; usernamePassword = '' }
    if (next === 'security' && canUsePasskey) void loadPasskeys()
    if (next === 'security') { allActivity = false; void loadSessions(); void loadActivity() }
    if (next === 'overview' && !notificationPreferencesLoaded) void loadNotificationPreferences()
    if (next === 'overview') void loadNotices()
    if (next === 'devices') void loadDevicesAndLink()
    if (next === 'overview' && !first && !accessLoaded) void loadAccess()
  }

  function openForm(name: string, id = '', text = '') {
    form = name; formId = id; formError = ''
    draft = text; password = ''; newPassword = ''; confirmPassword = ''
    error = ''; notice = ''
  }

  function closeForm() {
    openForm('')
  }

  function toggleForm(name: string) {
    openForm(form === name ? '' : name)
  }

  function passwordMissing(message: string) {
    if (!passwordSet || password) return false
    formError = message
    passwordInput?.focus()
    passwordInput?.scrollIntoView?.({ block: 'center' })
    return true
  }

  async function change(name: string, fallback: string, send: () => Promise<void>, openedForm = form) {
    if (busy) return
    const focused = document.activeElement as HTMLElement | null
    busy = name; error = ''; notice = ''
    if (openedForm) formError = ''
    try { await send() }
    catch (reason) {
      if (openedForm && form === openedForm) formError = failureMessage(reason, fallback)
      else error = failureMessage(reason, fallback)
    }
    finally { changes += 1; busy = '' }
    if (tab === 'security') void loadActivity()
    await tick()
    if (document.activeElement === document.body) focused?.focus()
    if (openedForm && formError) document.querySelector('form .inline-danger, .row-error')?.scrollIntoView?.({ block: 'nearest' })
  }

  async function fresh<T>(read: () => Promise<T>): Promise<T> {
    for (;;) {
      const before = changes
      const [answer] = await Promise.allSettled([read()])
      if (before !== changes) continue
      if (answer.status === 'rejected') throw answer.reason
      return answer.value
    }
  }

  async function confirmSensitive(password: string) {
    if (!passwordSet) {
      await confirmWithPasskey()
      return
    }
    if (!password) throw new Error('Enter your website account password to continue.')
    await reauthenticate(password)
  }

  function failureMessage(reason: unknown, fallback: string) {
    return reason instanceof Error ? reason.message : fallback
  }

  async function submitUsername() {
    usernameError = usernameProblem(usernameDraft)
    if (usernameError) {
      await tick()
      usernameInput?.focus()
      return
    }
    const name = normalizeUsername(usernameDraft)
    let refused = false
    await change('username', 'Choosing a username is temporarily unavailable.', async () => {
      const verdict = mail?.hasMailbox
        ? 'free'
        : await checkUsername(name).then(
          (available) => available ? 'free' : 'taken',
          (reason) => reason instanceof ApiError && reason.code === 'invalid_username' ? 'refused' : 'free',
        )
      if (verdict !== 'free') {
        refused = true
        if (verdict === 'taken') usernameField?.markTaken()
        else usernameField?.markRefused()
        return
      }
      try {
        await confirmSensitive(usernamePassword)
        const result = await chooseUsername(name)
        usernamePassword = ''
        usernameDraft = ''
        onAccountChanged(result.account)
        newCode = { code: result.recoveryCode, username: result.account.username ?? '' }
      } catch (reason) {
        if (reason instanceof ApiError && reason.code === 'username_taken') usernameField?.markTaken()
        else if (reason instanceof ApiError && reason.code === 'invalid_username') usernameField?.markRefused()
        else usernameError = failureMessage(reason, 'Choosing a username is temporarily unavailable.')
      }
    })
    if (refused) usernameInput?.focus()
  }

  async function makeRecoveryCode() {
    await change('recovery-code', 'A new recovery code could not be made.', async () => {
      await confirmSensitive(password)
      const code = await replaceRecoveryCode()
      closeForm()
      recoveryCodeSet = true
      newCode = { code, username: account?.username ?? '' }
    })
  }

  async function sendRecoveryEmailCode() {
    const address = draft.trim()
    await change('recovery-email', 'The code could not be sent.', async () => {
      try {
        await confirmSensitive(password)
        await requestRecoveryEmail(address)
        recoveryEmailPending = address
      } catch (reason) {
        if (!emailDisabled(reason)) throw reason
        canSendEmail = false
      }
      closeForm()
    })
  }

  async function dropRecoveryEmail() {
    await change('recovery-email', 'The recovery email could not be removed.', async () => {
      await confirmSensitive(password)
      onAccountChanged(await removeRecoveryEmail())
      closeForm()
      recoveryEmailPending = ''
      notice = 'Recovery email removed.'
    })
  }

  function recoveryEmailConfirmed(next: Account) {
    recoveryEmailPending = ''
    onAccountChanged(next)
    notice = 'Recovery email confirmed.'
  }

  async function loadNotices() {
    noticesLoading = true; noticesError = ''
    try { notices = await listNotices() }
    catch (reason) { noticesError = failureMessage(reason, 'Notices could not be loaded.') }
    finally { noticesLoading = false }
  }

  async function resendVerification() {
    await change('verification', 'Verification email could not be sent.', async () => {
      await requestEmailVerification()
      notice = 'A new verification link is on its way.'
    }, '')
    await refreshVerificationEmail()
  }

  async function refreshVerificationEmail() {
    try { verificationEmail = (await getAccountBootstrap()).verificationEmail }
    catch { return }
  }

  async function startEmailChange() {
    const address = draft
    await change('email', 'Email change could not be started.', async () => {
      await confirmSensitive(password)
      await requestEmailChange(address)
      closeForm()
      notice = 'We sent a link to the new address. Your current email stays until you confirm it.'
    })
  }

  async function submitPassword() {
    formError = ''; notice = ''
    if (newPassword.length < 12) { formError = 'Use a new password of at least 12 characters.'; return }
    if (newPassword !== confirmPassword) { formError = 'The new passwords do not match.'; return }
    const current = password
    const next = newPassword
    await change('password', 'Changing your password is temporarily unavailable.', async () => {
      await confirmSensitive(current)
      await changePassword(current, next)
      closeForm()
      notice = 'Password changed. Other browsers are signed out and your devices are disconnected.'
      sessions = []; sessionsLoaded = false
      devices = []; devicesLoaded = false; connectedDesktops = 0
      link = null
    })
    if (!sessionsLoaded) void loadSessions()
    if (tab === 'devices' && !devicesLoaded && !devicesLoading) void loadDevices()
  }

  async function loadPasskeys() {
    passkeyError = ''
    try { passkeys = await fresh(listPasskeys); passkeysLoaded = true }
    catch (reason) { passkeyError = reason instanceof Error ? reason.message : 'Passkeys are temporarily unavailable.' }
  }

  async function addPasskey() {
    const name = draft.trim() || 'Passkey'
    await change('passkey', 'That passkey could not be added.', async () => {
      if (!credentialSetupRequired) await confirmSensitive(password)
      await registerPasskey(name)
      credentialSetupRequired = false
      closeForm()
    })
    if (!error && !formError) await loadPasskeys()
  }

  async function openPasskeyForm() {
    openForm('passkey')
    await tick()
    passkeyNameInput?.focus()
  }

  async function removePasskey(id: string) {
    if (passwordMissing('Enter your account password, then remove the passkey again.')) return
    await change('remove-passkey', 'That passkey could not be removed.', async () => {
      await confirmSensitive(password)
      await deletePasskey(id)
      closeForm()
      passkeys = passkeys.filter((passkey) => passkey.id !== id)
    })
  }

  async function loadSessions() {
    if (sessionsLoading) return
    sessionsLoading = true; sessionError = ''
    try { sessions = await fresh(listSessions); sessionsLoaded = true }
    catch (reason) { sessionError = reason instanceof Error ? reason.message : 'Your signed-in browsers could not be loaded.' }
    finally { sessionsLoading = false }
  }

  async function showLinkedSessions(heading: HTMLHeadingElement) {
    if (window.location.hash !== '#sessions') return
    window.history.replaceState(window.history.state, '', accountPath('security'))
    await tick()
    heading.scrollIntoView?.({ block: 'start' })
    heading.focus({ preventScroll: true })
  }

  async function loadActivity() {
    activityLoading = true; activityError = ''
    try { activity = await fresh(getAccountActivity); activityLoaded = true }
    catch (reason) { activityError = reason instanceof Error ? reason.message : 'Security activity is temporarily unavailable.' }
    finally { activityLoading = false }
  }

  async function loadNotificationPreferences() {
    if (notificationPreferencesLoading) return
    notificationPreferencesLoading = true; notificationPreferencesError = ''
    try { notificationPreferences = await fresh(getNotificationPreferences); notificationPreferencesLoaded = true }
    catch (reason) { notificationPreferencesError = reason instanceof Error ? reason.message : 'Notification preferences are temporarily unavailable.' }
    finally { notificationPreferencesLoading = false }
  }

  async function saveNotificationPreferences() {
    await change('preferences', 'Notification preferences could not be updated.', async () => {
      await updateNotificationPreferences(notificationPreferences)
      notice = 'Saved.'
    }, '')
  }

  async function renameDevice(device: DesktopDevice) {
    const name = draft.trim()
    if (!name) { formError = 'Enter a device name.'; return }
    await change('rename', 'That device could not be renamed.', async () => {
      await confirmSensitive(password)
      await renameDesktopDevice(device.deviceId, name)
      closeForm()
      devices = devices.map((item) => item.deviceId === device.deviceId ? { ...item, deviceName: name } : item)
      notice = 'Device renamed.'
    })
  }

  async function removeSession(session: AccountSession) {
    if (passwordMissing('Enter your account password, then sign it out again.')) return
    await change('session', 'That browser could not be signed out.', async () => {
      await confirmSensitive(password)
      await revokeSession(session.id)
      closeForm()
      sessions = sessions.filter((item) => item.id !== session.id)
      if (session.current) { onSignedOut(); window.location.assign('/login') }
    })
  }

  async function removeAllSessions() {
    if (passwordMissing('Enter your account password, then sign out everywhere again.')) return
    await change('all-sessions', 'Your browsers could not be signed out.', async () => {
      await confirmSensitive(password)
      await revokeAllSessions()
      onSignedOut(); window.location.assign('/login')
    })
  }

  async function refreshDesktopLink() {
    let state: DesktopLink
    try { state = await fresh(getDesktopLink) } catch { return }
    const waited = link?.state === 'pending' && state.state === 'connected'
    if (waited && codeShown) { connectOpen = false; connectPassword = '' }
    link = link?.code && state.state === 'pending' && state.linkId === link.linkId ? { ...state, code: link.code } : state
    if (!waited) return
    notice = 'Device connected.'
    await loadDevices()
  }

  async function loadDevicesAndLink() { await Promise.all([loadDevices(), refreshDesktopLink(), loadSyncVault()]) }

  async function openConnect() {
    closeForm()
    connectOpen = true
    await tick()
    connectPasswordInput?.focus()
  }

  function closeConnect() {
    connectOpen = false; connectPassword = ''; error = ''
  }

  async function loadBillingState() {
    try { billingState = (await getBillingState()).state }
    catch { billingState = null }
  }

  async function loadSyncVault() {
    syncVault = null
    try { syncVault = await fresh(getSyncVault) ?? null }
    catch { return }
  }

  async function removeSyncVault() {
    if (passwordMissing('Enter your account password, then delete the synced vault again.')) return
    await change('vault', 'The synced vault could not be deleted.', async () => {
      await confirmSensitive(password)
      await deleteSyncVault()
      closeForm()
      syncVault = syncVault ? { ...syncVault, hasVault: false, approvedDevices: 0, updatedAt: undefined } : null
      notice = 'Synced vault deleted.'
    })
  }

  async function loadDevices() {
    devicesLoading = true; deviceError = ''
    try { devices = await fresh(listDesktopDevices); devicesLoaded = true }
    catch (reason) { deviceError = reason instanceof Error ? reason.message : 'Your devices could not be loaded.' }
    finally { devicesLoading = false }
  }

  async function makeDesktopLink() {
    closeForm()
    connectOpen = true; copied = false
    await change('code', 'A code could not be made. Try again.', async () => {
      await confirmSensitive(connectPassword)
      link = await createDesktopLink()
      connectPassword = ''
    })
  }

  async function copyDesktopCode() {
    if (!link?.code) return
    try { await navigator.clipboard.writeText(link.code); copied = true; window.setTimeout(() => { copied = false }, 1800) }
    catch { error = 'Copy failed. Select the code and copy it manually.' }
  }

  async function cancelLink() {
    closeForm()
    await change('cancel-code', 'The code could not be cancelled.', async () => {
      await confirmSensitive(connectPassword)
      await cancelDesktopLink()
      connectPassword = ''; link = { state: 'none' }; connectOpen = false
    })
  }

  async function removeDevice(device: DesktopDevice) {
    if (passwordMissing('Enter your account password, then remove the device again.')) return
    await change('remove-device', 'That device could not be removed.', async () => {
      await confirmSensitive(password)
      await revokeDesktopDevice(device.deviceId)
      closeForm()
      devices = devices.filter((item) => item.deviceId !== device.deviceId)
    })
  }

  async function confirmDelete() {
    const current = password
    await change('delete', 'Deleting your account is temporarily unavailable.', async () => {
      await confirmSensitive(current)
      await deleteAccount(current)
      onSignedOut()
      window.location.assign('/')
    })
  }
</script>

<fieldset class="page-controls" disabled={Boolean(busy)}>
<div class="page">
  <PageHeader title={accountTabLabel(tab)} />

  {#if account}
    {#if newCode}
      <section class="group" aria-labelledby="new-code-title">
        <h2 class="section-title" id="new-code-title">Save your recovery code</h2>
        <RecoveryCodeStep code={newCode.code} username={newCode.username} continueLabel="Done" onDone={() => { newCode = null; recoveryCodeSet = true }} />
      </section>
    {:else if tab === 'overview'}
      {#if account.ready && !account.username}
        <section class="group" aria-labelledby="username-title" transition:fold>
          <h2 class="section-title" id="username-title">Choose your username</h2>
          <p class="group-note">{mail?.hasMailbox ? 'Your mailbox name becomes your username.' : 'You will sign in with it. Your email stays for recovery.'}</p>
          <div class="rows">
            <form class="account-form username-choice" on:submit|preventDefault={submitUsername} novalidate>
              <UsernameField id="choose-username" bind:this={usernameField} bind:value={usernameDraft} bind:input={usernameInput} error={usernameError} />
              {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={usernamePassword} required /></label>{/if}
              <div class="button-row"><button class="button" type="submit">{busy === 'username' ? 'Saving…' : 'Choose username'}</button></div>
            </form>
          </div>
        </section>
      {/if}
      {#if credentialSetupRequired}
        <section class="group" aria-labelledby="setup-title">
          <h2 class="section-title" id="setup-title">Set a password</h2>
          <p class="group-note">You need one to sign in again after this session.</p>
          <PasswordSetupForm onComplete={() => { credentialSetupRequired = false; notice = 'Password set.' }} />
        </section>
      {/if}
      {#if step}
        <section class="group next-step" aria-labelledby="next-step-title">
          <h2 class="section-title" id="next-step-title">{step.title}</h2>
          <p class="group-note">{step.body}</p>
          {#if step.action || step.secondary}
            <div class="button-row">
              {#if step.action?.kind === 'verify-email'}
                <button class="button" type="button" on:click={resendVerification}>{busy === 'verification' ? 'Sending…' : step.action.label}</button>
              {:else if step.action?.kind === 'tab'}
                <button class="button" type="button" on:click={() => step.action?.kind === 'tab' && onSelectTab(step.action.tab)}>{step.action.label}</button>
              {:else if step.action?.kind === 'link'}
                <a class="button" href={step.action.path}>{step.action.label}</a>
              {/if}
              {#if step.secondary}<a class="button button-soft" href={`${siteOrigin}${step.secondary.path}`}>{step.secondary.label}</a>{/if}
            </div>
          {/if}
        </section>
      {/if}
      {#if notices.length > 0 || noticesError}
      <section class="group" aria-labelledby="notices-title" transition:fold>
        <h2 class="section-title" id="notices-title">Notices</h2>
        {#if noticesError}<p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />{noticesError}<button class="button button-text button-sm" type="button" on:click={loadNotices} disabled={noticesLoading}>Try again</button></p>{/if}
        {#if notices.length > 0}
          <ul class="rows notice-list">
            {#each notices as item (item.id)}
              <li class="list-row">
                <details class="notice-item">
                  <summary><span class="row-title">{item.subject}</span><span class="row-meta">{sentenceCase(when(item.createdAt))}</span></summary>
                  <p class="notice-item-body">{item.body}</p>
                </details>
              </li>
            {/each}
          </ul>
        {/if}
      </section>
      {/if}
      <section class="group" aria-labelledby="details-title">
        <h2 class="section-title" id="details-title" tabindex="-1" bind:this={detailsHeading}>Your details</h2>
        {#if accessFailed}
          <p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />Your account details could not be loaded.<button class="button button-text button-sm" type="button" on:click={retryAccess} disabled={accessLoading}>{accessLoading ? 'Loading…' : 'Try again'}</button></p>
        {/if}
        <div class="rows">
          {#if account.username}
          <div class="settings-row" {@attach grow}>
            <div class="row-text"><h3 class="row-title">Username</h3><p class="row-meta">{account.username}</p></div>
          </div>
          <div class="settings-row" {@attach grow}>
            <div class="row-text"><h3 class="row-title" id="recovery-email-title">Recovery email</h3>
              {#if account.email || canSendEmail}<p class="row-meta">{account.email ?? 'None'}</p>{/if}
              {#if canSendEmail === false}<p class="row-meta" role="status">Email recovery is unavailable. Keep your recovery code.</p>{/if}
            </div>
            <div class="row-actions">
              {#if canSendEmail}
                <button class="button button-secondary button-sm" type="button" aria-expanded={form === 'recovery-email'} aria-controls="recovery-email-form" on:click={() => toggleForm('recovery-email')}>{account.email ? 'Change' : 'Add'}</button>
              {/if}
              {#if account.email}<button class="button button-danger-text button-sm" type="button" aria-expanded={form === 'remove-recovery-email'} aria-controls="recovery-email-form" on:click={() => toggleForm('remove-recovery-email')}>Remove</button>{/if}
            </div>
            {#if form === 'recovery-email' || form === 'remove-recovery-email'}
              <form id="recovery-email-form" class="account-form row-form" aria-labelledby="recovery-email-title" on:submit|preventDefault={form === 'recovery-email' ? sendRecoveryEmailCode : dropRecoveryEmail}>
                {#if form === 'recovery-email'}<label>Recovery email<input type="email" autocomplete="email" bind:value={draft} required maxlength="254" /></label>{/if}
                {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={password} required /></label>{/if}
                {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                <div class="button-row">
                  {#if form === 'recovery-email'}<button class="button button-secondary" type="submit">{busy === 'recovery-email' ? 'Sending…' : 'Send code'}</button>
                  {:else}<button class="button button-danger" type="submit">{busy === 'recovery-email' ? 'Removing…' : 'Remove recovery email'}</button>{/if}
                </div>
              </form>
            {/if}
            {#if recoveryEmailPending}
              <div class="row-form"><ContactCodeForm email={recoveryEmailPending} onConfirmed={recoveryEmailConfirmed} skipLabel="Cancel" onSkip={() => (recoveryEmailPending = '')} /></div>
            {/if}
          </div>
          {:else}
          <div class="settings-row" {@attach grow}>
            <div class="row-text"><h3 class="row-title" id="email-title">Email address</h3><p class="row-meta">{account.email}</p></div>
            <button class="button button-secondary button-sm" type="button" aria-expanded={form === 'email'} aria-controls="email-form" aria-label="Change email" on:click={() => toggleForm('email')}>Change</button>
            {#if form === 'email'}
              <form id="email-form" class="account-form row-form" aria-labelledby="email-title" on:submit|preventDefault={startEmailChange}>
                <label>New email<input type="email" autocomplete="email" bind:value={draft} required maxlength="254" /></label>
                {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={password} required /></label>{/if}
                {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                <div class="button-row"><button class="button button-secondary" type="submit">Send link</button></div>
              </form>
            {/if}
          </div>
          {/if}
          {#if mail}
            <div class="settings-row" transition:fold>
              <div class="row-text"><h3 class="row-title">Sesame Mail</h3><p class="row-meta">{mail.hasMailbox ? 'Mailbox ready' : 'No mailbox yet'}</p></div>
              <a class="button button-secondary button-sm" href={mail.url} aria-label={mail.hasMailbox ? 'Open Sesame Mail' : 'Set up Sesame Mail'}>{mail.hasMailbox ? 'Open' : 'Set up'}</a>
            </div>
          {/if}
        </div>
      </section>
      <section class="group" aria-labelledby="notifications-title">
        <h2 class="section-title" id="notifications-title">Emails from us</h2>
        {#if notificationPreferencesError}<p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />{notificationPreferencesError}</p>{/if}
        <div class="check-rows" role="group" aria-label="Optional email notifications">
          <label class="check-row"><input class="check-input" type="checkbox" bind:checked={notificationPreferences.betaReleases} disabled={!notificationPreferencesLoaded} /><span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span><span>New beta releases</span></label>
          <label class="check-row"><input class="check-input" type="checkbox" bind:checked={notificationPreferences.supportReplies} disabled={!notificationPreferencesLoaded} /><span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span><span>Support replies</span></label>
          <label class="check-row"><input class="check-input" type="checkbox" bind:checked={notificationPreferences.productAnnouncements} disabled={!notificationPreferencesLoaded} /><span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span><span>Product announcements</span></label>
        </div>
        {#if account.username && !(account.email && account.emailVerified)}
          <p class="field-hint">These go to your recovery email.{canSendEmail ? ' Add one above.' : ''}</p>
        {:else}
          <p class="field-hint">Sign-in and security emails are always sent.</p>
        {/if}
        <div class="button-row"><button class="button button-sm" type="button" on:click={saveNotificationPreferences} disabled={!notificationPreferencesLoaded}>{busy === 'preferences' ? 'Saving…' : 'Save'}</button></div>
      </section>
      <section class="group danger-zone" aria-labelledby="delete-title">
        <div class="rows">
          <div class="settings-row" {@attach grow}>
            <div class="row-text"><h2 class="row-title" id="delete-title">Delete account</h2><p class="row-meta">Your synced vault goes with it. Vaults on your devices stay.</p>{#if mail?.hasMailbox}<p class="row-meta">Mail is gone within a day. Backups expire later.</p>{/if}</div>
            {#if form !== 'delete'}<button class="button button-danger-text button-sm" type="button" aria-label="Delete account" on:click={() => openForm('delete')}>Delete</button>{/if}
            {#if form === 'delete'}
              <form class="account-form row-form" on:submit|preventDefault={confirmDelete}>
                {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={password} required /></label>{/if}
                <label>Type DELETE<input type="text" autocomplete="off" bind:value={draft} /></label>
                {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                <div class="button-row"><button class="button button-danger" type="submit" disabled={draft !== 'DELETE' || (passwordSet && !password)}>{busy === 'delete' ? 'Deleting…' : 'Delete permanently'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
              </form>
            {/if}
          </div>
        </div>
      </section>

    {:else if tab === 'security'}
      <section class="group" aria-labelledby="signin-title">
        <h2 class="section-title" id="signin-title">Sign-in</h2>
        <div class="rows">
          {#if passwordSet}
            <div class="settings-row" {@attach grow}>
              <div class="row-text"><h3 class="row-title" id="password-title">Password</h3><p class="row-meta">Changing it signs out other browsers and disconnects your devices.</p></div>
              <button class="button button-secondary button-sm" type="button" aria-expanded={form === 'password'} aria-controls="password-form" aria-label="Change password" on:click={() => toggleForm('password')}>Change</button>
              {#if form === 'password'}
                <form id="password-form" class="account-form row-form" aria-labelledby="password-title" on:submit|preventDefault={submitPassword}>
                  <label>Current password<input type="password" autocomplete="current-password" bind:value={password} required /></label>
                  <label>New password<input type="password" autocomplete="new-password" bind:value={newPassword} minlength="12" required /></label>
                  <label>Confirm new password<input type="password" autocomplete="new-password" bind:value={confirmPassword} required /></label>
                  {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                  <div class="button-row"><button class="button" type="submit">{busy === 'password' ? 'Saving…' : 'Save password'}</button></div>
                </form>
              {/if}
            </div>
          {:else}
            <div class="settings-row" {@attach grow}>
              <div class="row-text"><h3 class="row-title" id="password-title">Password</h3><p class="row-meta">Not set. Add one to sign in without a passkey.</p></div>
              <button class="button button-secondary button-sm" type="button" aria-expanded={form === 'set-password'} aria-controls="password-setup" on:click={() => toggleForm('set-password')}>Set a password</button>
              {#if form === 'set-password'}
                <div id="password-setup" class="row-form"><PasswordSetupForm beforeSubmit={credentialSetupRequired ? undefined : confirmWithPasskey} onComplete={() => { passwordSet = true; credentialSetupRequired = false; closeForm(); notice = 'Password set.' }} /></div>
              {/if}
            </div>
          {/if}
          {#if account.username}
          <div class="settings-row" {@attach grow}>
            <div class="row-text"><h3 class="row-title" id="recovery-code-title">Recovery code</h3>{#if recoveryCodeSet || accessLoaded}<p class="row-meta">{recoveryCodeSet ? 'Set' : 'Not set'}</p>{/if}</div>
            <button class="button button-secondary button-sm" type="button" aria-expanded={form === 'recovery-code'} aria-controls="recovery-code-form" on:click={() => toggleForm('recovery-code')}>New code</button>
            {#if form === 'recovery-code'}
              <form id="recovery-code-form" class="account-form row-form" aria-labelledby="recovery-code-title" on:submit|preventDefault={makeRecoveryCode}>
                <p class="field-hint">Any earlier code stops working.</p>
                {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={password} required /></label>{/if}
                {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                <div class="button-row"><button class="button button-secondary" type="submit">{busy === 'recovery-code' ? 'Making…' : 'Make a new code'}</button></div>
              </form>
            {/if}
          </div>
          {/if}
        </div>
      </section>
      {#if canUsePasskey}
        <section class="group" aria-labelledby="passkeys-title">
          <div class="group-head"><h2 class="section-title" id="passkeys-title">Passkeys</h2>{#if form !== 'passkey'}<button class="button button-secondary button-sm" type="button" on:click={openPasskeyForm}>Add passkey</button>{/if}</div>
          {#if passkeyError}<p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />{passkeyError}</p>{/if}
          <ul class="rows">
              {#each passkeys as passkey (passkey.id)}
                <li class="list-row" class:confirming={form === 'remove-passkey' && formId === passkey.id} transition:fold {@attach grow}>
                  {#if form === 'remove-passkey' && formId === passkey.id}
                    <div class="row-text"><p class="row-title">Remove the passkey "{passkey.name}"?</p> <p class="row-meta">It can no longer sign in to this account.</p></div>
                    <div class="row-actions">{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} bind:this={passwordInput} /></label>{/if}<button class="button button-danger" type="button" on:click={() => removePasskey(passkey.id)}>{busy === 'remove-passkey' ? 'Removing…' : 'Remove passkey'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
                    {#if formError}<p class="inline-notice inline-danger row-error" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                  {:else}
                    <div class="row-text"><p class="row-name"><strong>{passkey.name}</strong></p><p class="row-meta">Added {when(passkey.createdAt)}</p></div>
                    <div class="row-actions"><button class="button button-danger-text" type="button" on:click={() => openForm('remove-passkey', passkey.id)}>Remove</button></div>
                  {/if}
                </li>
              {/each}
            {#if passkeysLoaded && passkeys.length === 0 && form !== 'passkey'}<li class="list-row"><p class="row-meta">No passkeys yet.</p></li>{/if}
            {#if form === 'passkey'}
              <li class="settings-row" transition:fold {@attach grow}>
                <form class="account-form inline-form" on:submit|preventDefault={addPasskey}>
                  <label>Name<input type="text" bind:value={draft} bind:this={passkeyNameInput} maxlength="64" placeholder="This laptop" /></label>
                  {#if passwordSet}<label>Account password<input type="password" autocomplete="current-password" bind:value={password} required /></label>{/if}
                  <button class="button" type="submit">Add passkey</button>
                  <button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button>
                  {#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                </form>
              </li>
            {/if}
          </ul>
        </section>
      {/if}
      <section class="group" aria-labelledby="sessions-title">
        <h2 class="section-title" id="sessions-title" tabindex="-1" bind:this={sessionsHeading}>Signed-in browsers</h2>
        {#if sessionError}<p class="inline-notice inline-danger group-alert" role="alert"><Icon name="error" size={15} />{sessionError}{#if !sessionsLoaded}<button class="button button-text button-sm" type="button" on:click={loadSessions}>Try again</button>{/if}</p>{/if}
        {#if sessions.length > 0}
          <ul class="rows">
            {#each sessions as session (session.id)}
              {@const used = `last used ${when(session.lastSeenAt, { withTime: true })}`}
              <li class="list-row" class:confirming={form === 'session' && formId === session.id} transition:fold {@attach grow}>
                {#if form === 'session' && formId === session.id}
                  <div class="row-text"><p class="row-title">{session.current ? 'Sign out this browser?' : `Sign out ${session.label || 'this browser'}?`}</p>{#if !session.current}<p class="row-meta">{sentenceCase(used)}</p>{/if}</div>
                  <div class="row-actions">{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} bind:this={passwordInput} /></label>{/if}<button class="button button-danger" type="button" on:click={() => removeSession(session)}>{busy === 'session' ? 'Signing out…' : 'Sign out'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
                  {#if formError}<p class="inline-notice inline-danger row-error" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                {:else}
                  <DeviceIcon kind={browserKind(session.label)} />
                  <div class="row-text"><p class="row-name"><strong>{session.label || 'Browser'}</strong>{#if session.current}<span class="tag">This browser</span>{/if}</p><p class="row-meta">{session.current ? `Signed in ${when(session.createdAt)}` : sentenceCase(used)}</p></div>
                  <div class="row-actions"><button class="button button-danger-text" type="button" aria-label={session.current ? 'Sign out this browser' : `Sign out ${session.label || 'browser'}, ${used}`} on:click={() => openForm('session', session.id)}>Sign out</button></div>
                {/if}
              </li>
            {/each}
            {#if sessions.length > 1}
              <li class="list-row" class:confirming={form === 'all-sessions'} transition:fold {@attach grow}>
                {#if form === 'all-sessions'}
                  <div class="row-text"><p class="row-title" id="revoke-all-title">Sign out everywhere?</p> <p class="row-meta">This browser too, and your devices are disconnected.</p></div>
                  <div class="row-actions" role="group" aria-labelledby="revoke-all-title">{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} bind:this={passwordInput} /></label>{/if}<button class="button button-danger" type="button" on:click={removeAllSessions}>{busy === 'all-sessions' ? 'Signing out…' : 'Sign out everywhere'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
                  {#if formError}<p class="inline-notice inline-danger row-error" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                {:else}
                  <button class="button button-danger-text button-flush" type="button" on:click={() => openForm('all-sessions')}>Sign out everywhere</button>
                {/if}
              </li>
            {/if}
          </ul>
        {/if}
      </section>
      <section class="group" aria-labelledby="activity-title">
        <h2 class="section-title" id="activity-title">Recent activity</h2>
        {#if activityError}<Notice kind="danger" title={activityError} role="alert"><button slot="action" class="button button-secondary button-sm" type="button" on:click={loadActivity} disabled={activityLoading}>Try again</button></Notice>{/if}
        {#if activity.length > 0}
          <ul class="rows">
            {#each allActivity ? activity : activity.slice(0, 5) as event (event.id)}
              {@const described = describeActivity(event)}
              <li class="list-row activity-row" transition:fold><div class="row-text"><p class="row-name"><strong>{described.title}</strong></p>{#if described.detail}<p class="row-meta">{described.detail}</p>{/if}</div><time class="row-time" datetime={event.createdAt}>{sentenceCase(when(event.createdAt, { withTime: true }))}</time></li>
            {/each}
            {#if activity.length > 5}<li class="list-row"><button class="button button-text button-flush" type="button" on:click={() => { allActivity = !allActivity }}>{allActivity ? 'Show less' : 'Show all'}</button></li>{/if}
          </ul>
        {:else if activityLoaded}<p class="rows-empty">Nothing yet.</p>{/if}
      </section>

    {:else if tab === 'devices'}
      {#if deviceError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{deviceError}{#if !devicesLoaded}<button class="button button-text button-sm" type="button" on:click={loadDevicesAndLink} disabled={devicesLoading}>Try again</button>{/if}</p>{/if}
      {#if connectShown}
        <section class="group" aria-labelledby="connect-title" transition:fold {@attach grow}>
          <h2 class="section-title" id="connect-title">Connect a device</h2>
          {#if !desktopLinkReady}
            <Notice title={desktopLinkBlocker} body={account.ready ? '' : verificationEmailSentence(account.email ?? '', verificationEmail)} role="status">
              <svelte:fragment slot="action">{#if !account.ready}<button class="button button-secondary button-sm" type="button" on:click={resendVerification}>{busy === 'verification' ? 'Sending…' : 'Send verification email'}</button>{/if}</svelte:fragment>
            </Notice>
          {:else if codeShown}
            <div class="code-card">
              <div class="code-card-head">
                <p class="code-card-hint">On a computer, open Settings in Sesame, then Account. On a phone, open Settings, then Sync. The code works once.</p>
                <p class="code-time" aria-label={`${linkSeconds} seconds remaining`}><span class="code-time-value">{linkCountdown}</span><span class="code-time-label">left</span></p>
              </div>
              <svg class="code-time-bar" viewBox="0 0 100 3" preserveAspectRatio="none" aria-hidden="true" focusable="false"><rect class="code-time-track" width="100" height="3" /><rect class="code-time-fill" width={linkFraction * 100} height="3" /></svg>
              <code class="code-groups"><span class="visually-hidden">{link?.code}</span><span class="code-group-row" aria-hidden="true">{#if desktopCode.prefix}<span class="code-prefix">{desktopCode.prefix}</span>{/if}{#each desktopCode.groups as group, index (index)}<span class="code-group">{group}</span>{/each}</span></code>
              <div class="code-card-foot">
                <button class="button button-secondary button-sm" type="button" on:click={copyDesktopCode}>{#if copied}<span class="tick"><Icon name="check" size={14} /></span>Copied{:else}<Icon name="copy" size={14} />Copy code{/if}</button>
              </div>
              <div class="code-card-manage">
                {#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={connectPassword} /></label>{/if}
                <div class="code-card-actions"><button class="button button-text button-sm" type="button" on:click={makeDesktopLink} disabled={passwordSet && !connectPassword}>New code</button><button class="button button-danger-text button-sm" type="button" on:click={cancelLink} disabled={passwordSet && !connectPassword}>Cancel code</button></div>
              </div>
            </div>
          {:else}
            <p class="group-note">Get a code here and enter it in Sesame on that device. Your vault is not uploaded. <a href={`${siteOrigin}/releases`}>Download Sesame</a></p>
            <div class="password-action">
              {#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={connectPassword} bind:this={connectPasswordInput} /></label>{/if}
              <button class="button" type="button" on:click={makeDesktopLink} disabled={passwordSet && !connectPassword}>{busy === 'code' ? 'Creating…' : link?.state === 'expired' ? 'Get a new code' : 'Get a code'}</button>
              {#if devices.length > 0}<button class="button button-secondary" type="button" on:click={closeConnect}>Cancel</button>{/if}
            </div>
          {/if}
        </section>
      {/if}
      {#if devices.length > 0}
        <section class="group" aria-labelledby="devices-title" transition:fold>
          <div class="group-head"><h2 class="section-title" id="devices-title">Connected</h2>{#if !connectShown}<button class="button button-secondary button-sm" type="button" on:click={openConnect}>Connect a device</button>{/if}</div>
          <ul class="rows">
            {#each devices as device (device.deviceId)}
              {@const update = newerVersion(device, capabilityConfig?.latestDesktopVersion)}
              <li class="list-row" class:confirming={form === 'remove-device' && formId === device.deviceId} class:renaming={form === 'rename' && formId === device.deviceId} transition:fold {@attach grow}>
                {#if form === 'remove-device' && formId === device.deviceId}
                  <div class="row-text"><p class="row-title">Remove {device.deviceName || 'this device'}?</p> <p class="row-meta">{removeDeviceNote}</p></div>
                  <div class="row-actions">{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} bind:this={passwordInput} /></label>{/if}<button class="button button-danger" type="button" on:click={() => removeDevice(device)}>{busy === 'remove-device' ? 'Removing…' : 'Remove device'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
                  {#if formError}<p class="inline-notice inline-danger row-error" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
                {:else}
                  <DeviceIcon kind={kindOfDevice(device)} />
                  <div class="row-text">
                    {#if form === 'rename' && formId === device.deviceId}<div class="row-fields"><label class="row-rename-label" for="device-rename-{device.deviceId}">Device name</label><input id="device-rename-{device.deviceId}" class="row-rename-input" type="text" bind:value={draft} maxlength="64" />{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} /></label>{/if}{#if formError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}</div>{:else}<p class="row-name"><strong>{device.deviceName || 'Sesame'}</strong></p>
                    <p class="row-meta row-facts">{#if device.platform}<span>{platformName(device.platform)}{#if device.appVersion}&nbsp;<span class="version">{device.appVersion}</span>{/if}</span><span>Last active {when(device.lastSeenAt)}</span>{:else}<span>Connected {when(device.connectedAt)}</span>{/if}{#if update}<a class="row-link" href={`${siteOrigin}/releases`}>Update to {update}</a>{/if}</p>
                    {#if endsSoon(device, now)}<p class="row-meta row-warn">Open Sesame on it before {when(device.expiresAt)} to keep it connected.</p>{/if}{/if}
                  </div>
                  <div class="row-actions">{#if form === 'rename' && formId === device.deviceId}<button class="button button-text" type="button" on:click={() => renameDevice(device)}>{busy === 'rename' ? 'Saving…' : 'Save name'}</button><button class="button button-text" type="button" on:click={closeForm}>Cancel</button>{:else}<button class="button button-text" type="button" aria-label={`Rename ${device.deviceName || 'this device'}`} on:click={() => openForm('rename', device.deviceId, device.deviceName)}>Rename</button><button class="button button-danger-text" type="button" aria-label={`Remove ${device.deviceName || 'this device'}`} on:click={() => openForm('remove-device', device.deviceId)}>Remove</button>{/if}</div>
                {/if}
              </li>
            {/each}
          </ul>
        </section>
      {:else if !devicesLoaded && !deviceError}
        <div class="page-loading" role="status" transition:fold><span class="session-spinner" aria-hidden="true"></span><p>Loading your devices</p></div>
      {/if}
      {#if form === 'vault' || (syncVault?.available && syncVault.hasVault)}
        <section class="group" aria-labelledby="sync-vault-title" transition:fold>
          <h2 class="visually-hidden" id="sync-vault-title">Synced vault</h2>
          <div class="rows">
            <div class="list-row" class:confirming={form === 'vault'} {@attach grow} role="group" aria-labelledby="sync-vault-row-title">
              {#if form === 'vault'}
                <div class="row-text"><p class="row-title" id="sync-vault-row-title">Delete the synced vault?</p> <p class="row-meta">The vault on each device stays.</p></div>
                <div class="row-actions">{#if passwordSet}<label class="row-password">Account password<input type="password" autocomplete="current-password" bind:value={password} bind:this={passwordInput} /></label>{/if}<button class="button button-danger" type="button" on:click={removeSyncVault}>{busy === 'vault' ? 'Deleting…' : 'Delete synced vault'}</button><button class="button button-secondary" type="button" on:click={closeForm}>Cancel</button></div>
                {#if formError}<p class="inline-notice inline-danger row-error" role="alert"><Icon name="error" size={15} />{formError}</p>{/if}
              {:else if syncVault}
                <DeviceIcon kind="vault" />
                <div class="row-text"><p class="row-name" id="sync-vault-row-title"><strong>Synced vault</strong></p><p class="row-meta row-facts"><span>Encrypted copy for {plural(syncVault.approvedDevices, 'device')}</span>{#if syncVault.updatedAt}<span>Changed {when(syncVault.updatedAt)}</span>{/if}</p></div>
                <div class="row-actions"><button class="button button-danger-text" type="button" aria-label="Delete synced vault" on:click={() => openForm('vault')}>Delete</button></div>
              {/if}
            </div>
          </div>
          {#if showPlanLink}<p class="group-note">No Sync plan yet. <a href="/account/billing">Start one</a>.</p>{/if}
        </section>
      {/if}

    {/if}
  {:else if authState.state === 'loading'}
    <div class="page-loading" role="status"><span class="session-spinner" aria-hidden="true"></span><p>Loading your account</p></div>
  {:else if authState.state === 'offline' || authState.state === 'error'}
    <Notice kind="danger" title="Account service unavailable" body={authState.state === 'offline' ? 'Reconnect and try again. Your session has not been signed out.' : authState.error.message} role="status">
      <button slot="action" class="button button-secondary button-sm" type="button" on:click={() => window.location.reload()}>Try again</button>
    </Notice>
  {:else}
    <section class="group"><h2 class="section-title">You are signed out</h2><div class="button-row"><a class="button" href="/login">Sign in</a></div></section>
  {/if}
</div>
</fieldset>
<Toast bind:notice bind:error />
