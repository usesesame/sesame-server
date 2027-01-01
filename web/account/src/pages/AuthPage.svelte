<script lang="ts">
  import { newRequestPath } from '../lib/support'
  import { onDestroy, onMount, tick } from 'svelte'
  import { finishSecondStep, getRegistrationStatus, reauthenticate, register, requestRecoveryEmail, signIn, type Account, type RegistrationStatus, type SecondStepProof } from '../lib/auth'
  import { ApiError, type AccountStatement } from '../lib/api'
  import { emailDisabled } from '../lib/email-delivery'
  import { LEGAL_VERSION } from '../lib/legal'
  import { parseSafeOAuthNext } from '../lib/oauth-next'
  import { conditionalPasskeysAvailable, passkeysSupported, signInWithPasskey } from '../lib/passkey'
  import PasswordField from '../lib/PasswordField.svelte'
  import BrandMark from '../lib/BrandMark.svelte'
  import { siteOrigin } from '../lib/runtime-config'
  import Notice from '../lib/Notice.svelte'
  import Icon from '../lib/Icon.svelte'
  import UsernameField from '../lib/UsernameField.svelte'
  import RecoveryCodeStep from '../lib/RecoveryCodeStep.svelte'
  import SecondStepForm from '../lib/SecondStepForm.svelte'
  import ContactCodeForm from '../lib/ContactCodeForm.svelte'
  import StatementNotice from '../lib/StatementNotice.svelte'
  import { normalizeUsername, signInName, usernameProblem } from '../lib/usernames'

  export let mode: 'login' | 'register'
  export let sessionExpired = false
  export let unavailable = ''
  export let onAuthenticated: (account: Account) => void

  const MIN_PASSWORD_LENGTH = 12

  let identity = ''
  let username = ''
  let recoveryEmail = ''
  let password = ''
  let showPassword = false
  let submitting = false
  let registrationLoading = mode === 'register'
  let registrationError = ''
  let registration: RegistrationStatus | null = null
  let step: 'form' | 'code' | 'email' | 'second' | 'unprotected' = 'form'
  let usingRecoveryCode = false
  let provingSecondStep = false
  let unprotected: { account: Account; recoveryCode: string } | null = null
  let created: { account: Account; recoveryCode: string; recoveryEmail: string; recoveryEmailSent: boolean } | null = null
  let resendPassword = ''
  let resending = false
  let deliveryStopped = false
  let resendError = ''
  let resendErrorElement: HTMLElement | undefined
  let error = ''
  let statement: AccountStatement | null = null
  let legalAccepted = false
  let legalMissing = false
  let errorElement: HTMLElement | undefined
  let legalBox: HTMLInputElement | undefined
  let usernameInput: HTMLInputElement | undefined
  let usernameField: UsernameField | undefined
  let recoveryEmailInput: HTMLInputElement | undefined
  let inviteInput: HTMLInputElement | undefined
  let fieldErrors: { username?: string; recoveryEmail?: string; invite?: string; password?: string } = {}

  const linkedInvite = mode === 'register' && typeof window !== 'undefined'
    ? (new URLSearchParams(window.location.search).get('invite') ?? '').trim()
    : ''
  const oauthNext = typeof window !== 'undefined'
    ? parseSafeOAuthNext(new URLSearchParams(window.location.search).get('next'))
    : null
  const nextQuery = oauthNext ? `?next=${encodeURIComponent(oauthNext)}` : ''
  let inviteCode = linkedInvite
  let inviteFromLink = linkedInvite !== ''

  $: isRegistering = mode === 'register'
  $: registrationAllowed = registration?.enabled === true
  $: passwordNote = password.length === 0
    ? `${MIN_PASSWORD_LENGTH} characters or more. A few unrelated words works well.`
    : password.length < MIN_PASSWORD_LENGTH
      ? `${password.length} of ${MIN_PASSWORD_LENGTH} characters`
      : 'Long enough'

  const canUsePasskey = passkeysSupported()
  let quietPasskeyAvailable = false
  let quietPasskey: AbortController | undefined

  async function loadRegistration() {
    registrationLoading = true
    registrationError = ''
    try {
      registration = await getRegistrationStatus()
    } catch (reason) {
      registration = null
      registrationError = reason instanceof Error ? reason.message : 'Registration status is temporarily unavailable.'
    } finally {
      registrationLoading = false
    }
  }

  function goOn() {
    window.location.assign(oauthNext ?? '/account')
  }

  function finishSignIn(account: Account) {
    onAuthenticated(account)
    goOn()
  }

  async function startQuietPasskey() {
    quietPasskey?.abort()
    const controller = new AbortController()
    quietPasskey = controller
    try {
      finishSignIn(await signInWithPasskey({ conditional: true, signal: controller.signal }))
    } catch (reason) {
      if (controller.signal.aborted || !(reason instanceof ApiError) || reason.status !== 423) return
      await showError(reason, reason.message)
    }
  }

  onMount(() => {
    if (isRegistering) {
      if (new URLSearchParams(window.location.search).has('invite')) window.history.replaceState(window.history.state, '', `/register${nextQuery}`)
      void loadRegistration()
      return
    }
    if (!canUsePasskey) return
    void conditionalPasskeysAvailable().then((available) => {
      quietPasskeyAvailable = available
      if (available) void startQuietPasskey()
    })
  })

  const work = new AbortController()
  onDestroy(() => {
    quietPasskey?.abort()
    work.abort()
  })

  async function showError(reason: unknown, fallback: string) {
    statement = reason instanceof ApiError && reason.statement ? reason.statement : null
    error = statement ? '' : reason instanceof Error ? reason.message : fallback
    await tick()
    errorElement?.focus()
  }

  async function signInWithAPasskey() {
    quietPasskey?.abort()
    submitting = true
    error = ''
    statement = null
    try {
      finishSignIn(await signInWithPasskey())
    } catch (reason) {
      await showError(reason, 'Passkey sign-in is temporarily unavailable.')
      if (quietPasskeyAvailable && step === 'form') void startQuietPasskey()
    } finally {
      submitting = false
    }
  }

  async function passSecondStep(proof: SecondStepProof) {
    const result = await finishSecondStep(proof)
    if (!result.twoStepTurnedOff) {
      finishSignIn(result.account)
      return
    }
    onAuthenticated(result.account)
    unprotected = { account: result.account, recoveryCode: result.recoveryCode }
    step = 'unprotected'
  }

  function backToSignIn(reason?: ApiError) {
    step = 'form'
    usingRecoveryCode = false
    error = ''
    statement = null
    if (reason) void showError(reason, reason.message)
    if (quietPasskeyAvailable) void startQuietPasskey()
  }

  function registrationFieldErrors() {
    const problems: typeof fieldErrors = {}
    const nameProblem = usernameProblem(username)
    if (nameProblem) problems.username = nameProblem
    if (recoveryEmailInput && recoveryEmail.trim() && !recoveryEmailInput.validity.valid) problems.recoveryEmail = 'Enter a full email address, such as name@example.com.'
    if (inviteInput && !inviteInput.validity.valid) problems.invite = 'Enter your invitation code.'
    if (password.length < MIN_PASSWORD_LENGTH) problems.password = `Use a password of at least ${MIN_PASSWORD_LENGTH} characters.`
    return problems
  }

  async function focusFirstProblem() {
    await tick()
    const first = fieldErrors.username ? usernameInput : fieldErrors.recoveryEmail ? recoveryEmailInput : fieldErrors.invite ? inviteInput : fieldErrors.password ? document.getElementById('auth-password') : null
    first?.focus()
    return Boolean(first)
  }

  async function submitRegistration() {
    fieldErrors = registrationFieldErrors()
    if (await focusFirstProblem()) return
    if (!legalAccepted) {
      legalMissing = true
      await tick()
      legalBox?.focus()
      return
    }
    submitting = true
    const chosenEmail = registration?.emailDeliveryAvailable === true ? recoveryEmail.trim() : ''
    let failure: unknown = null
    try {
      const result = await register({
        username: normalizeUsername(username),
        password,
        recoveryEmail: chosenEmail || undefined,
        inviteCode: inviteCode.trim() || undefined,
      }, {
        termsAccepted: true,
        termsVersion: LEGAL_VERSION,
        privacyAcknowledged: true,
        privacyVersion: LEGAL_VERSION,
      }, work.signal)
      onAuthenticated(result.account)
      created = { account: result.account, recoveryCode: result.recoveryCode, recoveryEmail: chosenEmail, recoveryEmailSent: result.recoveryEmailSent }
      step = 'code'
    } catch (reason) {
      failure = reason
    } finally {
      password = ''
      submitting = false
    }
    if (!failure) return
    if (failure instanceof ApiError && failure.code === 'username_taken') {
      usernameField?.markTaken()
      await tick()
      usernameInput?.focus()
    } else if (failure instanceof ApiError && failure.code === 'invalid_username') {
      fieldErrors = { username: failure.message }
      await focusFirstProblem()
    } else if (failure instanceof ApiError && failure.code === 'invalid_email') {
      fieldErrors = { recoveryEmail: failure.message }
      await focusFirstProblem()
    } else if (failure instanceof ApiError && failure.code === 'common_password') {
      fieldErrors = { password: failure.message }
      await focusFirstProblem()
    } else {
      await showError(failure, 'The account service is temporarily unavailable.')
    }
  }

  function afterCode() {
    if (created?.recoveryEmail) {
      created = { ...created, recoveryCode: '' }
      step = 'email'
      return
    }
    created = null
    goOn()
  }

  async function resendRecoveryEmail() {
    if (!created || resending) return
    resendError = ''
    resending = true
    const address = created.recoveryEmail
    try {
      await reauthenticate(resendPassword)
      await requestRecoveryEmail(address)
      created = { ...created, recoveryEmailSent: true }
    } catch (reason) {
      if (emailDisabled(reason)) {
        deliveryStopped = true
        await tick()
        resendErrorElement?.focus()
        return
      }
      resendError = reason instanceof Error ? reason.message : 'The code could not be sent.'
    } finally {
      resendPassword = ''
      resending = false
    }
    if (!resendError) return
    await tick()
    resendErrorElement?.focus()
  }

  async function submit() {
    error = ''
    statement = null
    legalMissing = false
    fieldErrors = {}
    if (isRegistering) {
      await submitRegistration()
      return
    }
    quietPasskey?.abort()
    submitting = true
    let failure: unknown = null
    try {
      finishSignIn(await signIn(signInName(identity), password))
    } catch (reason) {
      failure = reason
    } finally {
      password = ''
      submitting = false
    }
    if (!failure) return
    if (failure instanceof ApiError && failure.code === 'second_step_required') {
      step = 'second'
      return
    }
    await showError(failure, 'The account service is temporarily unavailable.')
    if (quietPasskeyAvailable) void startQuietPasskey()
  }
</script>

<section class="auth-page">
  <div class="auth-column">
    {#if isRegistering && !registrationLoading && !registrationError && !registrationAllowed}
      <BrandMark kind="auth-mark" />
      <h1>Invite only for now</h1>
      <div class="auth-form registration-closed">
        <p>Open your invitation link, or ask for one.</p>
        <a class="button" href={newRequestPath('account')}>Ask for an invitation</a>
        <a class="button button-soft" href="/login">Back to sign in</a>
      </div>
    {:else if step === 'code' && created}
      <BrandMark kind="auth-mark" />
      <h1>Save your recovery code</h1>
      <div class="auth-form">
        <RecoveryCodeStep code={created.recoveryCode} username={created.account.username ?? ''} onDone={afterCode} />
      </div>
    {:else if step === 'second'}
      <BrandMark kind="auth-mark" />
      <h1>{usingRecoveryCode ? 'Use your recovery code' : 'Enter your code'}</h1>
      <div class="auth-form">
        <SecondStepForm send={passSecondStep} onStartAgain={backToSignIn} startAgainCodes={['second_step_expired', 'two_step_changed']} recoveryWarning="This turns two-step sign-in off." bind:usingRecoveryCode bind:sending={provingSecondStep}>
          {#if statement}<StatementNotice {statement} />{/if}
          {#if error}<p class="inline-notice inline-danger form-error" role="alert" tabindex="-1" bind:this={errorElement}><Icon name="error" size={15} />{error}</p>{/if}
          {#if canUsePasskey && !usingRecoveryCode}<button class="button button-secondary" type="button" on:click={signInWithAPasskey} disabled={submitting || provingSecondStep}>Sign in with a passkey</button>{/if}
        </SecondStepForm>
      </div>
      <p class="auth-switch"><button class="inline-action" type="button" on:click={() => backToSignIn()} disabled={submitting || provingSecondStep}>Back to sign in</button></p>
    {:else if step === 'unprotected' && unprotected}
      <BrandMark kind="auth-mark" />
      <h1>Two-step sign-in is off</h1>
      <div class="auth-form">
        {#if unprotected.recoveryCode}
          <RecoveryCodeStep code={unprotected.recoveryCode} username={unprotected.account.username ?? ''} reason="Your old one no longer works." onDone={() => { unprotected = null; goOn() }} />
        {:else}
          <p>Your recovery code no longer works. Turn two-step sign-in on again in Security to get a new one.</p>
          <button class="button" type="button" on:click={() => { unprotected = null; goOn() }}>Continue</button>
        {/if}
      </div>
    {:else if step === 'email' && created}
      <BrandMark kind="auth-mark" />
      <h1>{deliveryStopped ? 'Your account is ready' : 'Confirm your recovery email'}</h1>
      <div class="auth-form">
        {#if deliveryStopped}
          <p role="status" tabindex="-1" bind:this={resendErrorElement}>Email recovery is unavailable. Keep your recovery code.</p>
          <button class="button" type="button" on:click={() => { created = null; goOn() }}>Continue</button>
        {:else if created.recoveryEmailSent}
          <ContactCodeForm email={created.recoveryEmail} onConfirmed={(account) => { onAuthenticated(account); created = null; goOn() }} skipLabel="Later" onSkip={() => { created = null; goOn() }} />
        {:else}
          <form class="account-form contact-code-form" on:submit|preventDefault={resendRecoveryEmail}>
            <Notice kind="danger" title={`We couldn't send a code to ${created.recoveryEmail}.`} body="Enter your password to try again." role="alert" />
            <PasswordField id="auth-resend-password" label="Password" autocomplete="current-password" bind:value={resendPassword} disabled={resending} />
            {#if resendError}<p class="inline-notice inline-danger" role="alert" tabindex="-1" bind:this={resendErrorElement}><Icon name="error" size={15} />{resendError}</p>{/if}
            <div class="button-row">
              <button class="button" type="submit" disabled={resending}>{resending ? 'Sending…' : 'Send code'}</button>
              <button class="button button-soft" type="button" on:click={() => { created = null; goOn() }} disabled={resending}>Later</button>
            </div>
          </form>
        {/if}
      </div>
    {:else}
      <BrandMark kind="auth-mark" />
      <h1>{isRegistering ? 'Create your account' : 'Sign in'}</h1>
      <p class="auth-lede">Not your vault's master password.</p>
      <form class="auth-form" on:submit|preventDefault={submit} novalidate={isRegistering} aria-busy={registrationLoading || submitting}>
        {#if sessionExpired}<Notice title="Your session expired. Sign in again to continue." role="status" />{/if}
        {#if unavailable}<Notice kind="danger" title={unavailable} role="alert"><button slot="action" type="button" class="button button-secondary button-sm" on:click={() => window.location.reload()}>Try again</button></Notice>{/if}
        {#if registrationLoading}
          <p class="auth-loading"><span class="auth-spinner" aria-hidden="true"></span>Checking invitation access…</p>
        {:else if registrationError}
          <p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{registrationError}</p>
          <button class="button button-secondary" type="button" on:click={() => void loadRegistration()}>Try again</button>
        {:else}
          {#if isRegistering}
            <UsernameField id="auth-username" bind:this={usernameField} bind:value={username} bind:input={usernameInput} error={fieldErrors.username ?? ''} disabled={submitting} />
          {:else}
            <div class="field">
              <label for="auth-identity">Username or email</label>
              <input id="auth-identity" type="text" bind:value={identity} autocomplete={quietPasskeyAvailable ? 'username webauthn' : 'username'} autocapitalize="none" spellcheck="false" required maxlength="254" disabled={submitting} />
            </div>
          {/if}
          {#if isRegistering && registration}
            {#if inviteFromLink}
              <div class="invite-applied">
                <p><strong>Invitation applied</strong></p>
                <button type="button" class="inline-action" on:click={() => (inviteFromLink = false)} disabled={submitting}>Use another code</button>
              </div>
            {:else}
              <div class="field">
                <label for="auth-invite">Invitation code {#if !registration.requiresInvite}<span class="field-optional">optional</span>{/if}</label>
                <input id="auth-invite" bind:this={inviteInput} type="text" bind:value={inviteCode} aria-invalid={fieldErrors.invite ? 'true' : undefined} aria-describedby={fieldErrors.invite ? 'auth-invite-error' : registration.requiresInvite ? undefined : 'auth-invite-hint'} autocomplete="off" autocapitalize="characters" spellcheck="false" required={registration.requiresInvite} maxlength="128" disabled={submitting} />
                {#if !registration.requiresInvite}<p id="auth-invite-hint" class="field-hint">You only need one for Sesame Mail.</p>{/if}
                {#if fieldErrors.invite}<p id="auth-invite-error" class="inline-notice inline-danger"><Icon name="error" size={15} />{fieldErrors.invite}</p>{/if}
              </div>
            {/if}
          {/if}
          <PasswordField
            id="auth-password"
            label={isRegistering ? 'Create a password' : 'Password'}
            bind:value={password}
            bind:revealed={showPassword}
            autocomplete={isRegistering ? 'new-password' : 'current-password'}
            describedby={isRegistering ? fieldErrors.password ? 'auth-password-note auth-password-error' : 'auth-password-note' : undefined}
            invalid={Boolean(fieldErrors.password)}
            minlength={isRegistering ? MIN_PASSWORD_LENGTH : undefined}
            disabled={submitting}
          >
            <svelte:fragment slot="aside">{#if !isRegistering}<a href="/forgot-password">Forgot password?</a>{/if}</svelte:fragment>
            <svelte:fragment slot="note">{#if isRegistering}<p id="auth-password-note" class="inline-notice inline-info" aria-live="polite"><Icon name="info" size={15} />{passwordNote}</p>{#if fieldErrors.password}<p id="auth-password-error" class="inline-notice inline-danger"><Icon name="error" size={15} />{fieldErrors.password}</p>{/if}{/if}</svelte:fragment>
          </PasswordField>
          {#if isRegistering}
            {#if registration?.emailDeliveryAvailable === true}
              <div class="field">
                <label for="auth-recovery-email">Recovery email <span class="field-optional">optional</span></label>
                <input id="auth-recovery-email" bind:this={recoveryEmailInput} type="email" bind:value={recoveryEmail} aria-invalid={fieldErrors.recoveryEmail ? 'true' : undefined} aria-describedby={fieldErrors.recoveryEmail ? 'auth-recovery-email-hint auth-recovery-email-error' : 'auth-recovery-email-hint'} autocomplete="email" autocapitalize="none" spellcheck="false" inputmode="email" maxlength="254" disabled={submitting} />
                <p id="auth-recovery-email-hint" class="field-hint">Only for password resets and account notices.</p>
                {#if fieldErrors.recoveryEmail}<p id="auth-recovery-email-error" class="inline-notice inline-danger"><Icon name="error" size={15} />{fieldErrors.recoveryEmail}</p>{/if}
              </div>
            {/if}
            <div class="field legal-field">
              <label class="legal-agreement" for="auth-legal">
                <input id="auth-legal" class="check-input" bind:this={legalBox} type="checkbox" bind:checked={legalAccepted} aria-describedby={legalMissing ? 'auth-legal-error' : undefined} aria-required="true" disabled={submitting} />
                <span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span>
                <span>I agree to the <a href={`${siteOrigin}/terms`} target="_blank" rel="noopener noreferrer">Terms of Use</a> and acknowledge the <a href={`${siteOrigin}/privacy`} target="_blank" rel="noopener noreferrer">Privacy Policy</a>.</span>
              </label>
              {#if legalMissing}<p id="auth-legal-error" class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />Accept the Terms of Use and acknowledge the Privacy Policy to continue.</p>{/if}
            </div>
          {/if}
          {#if statement}<StatementNotice {statement} />{/if}
          {#if error}<p class="inline-notice inline-danger form-error" role="alert" tabindex="-1" bind:this={errorElement}><Icon name="error" size={15} />{error}</p>{/if}
          <button class="button auth-submit" type="submit" disabled={submitting} aria-busy={submitting}>
            {#if submitting}<span class="spin" aria-hidden="true"><Icon name="spin" /></span>{/if}
            {submitting ? isRegistering ? 'Creating account…' : 'Signing in…' : isRegistering ? 'Create account' : 'Sign in'}
          </button>
          {#if !isRegistering && canUsePasskey}
            <p class="auth-or" aria-hidden="true"><span>or</span></p>
            <button class="button button-secondary auth-passkey" type="button" on:click={signInWithAPasskey} disabled={submitting}>Sign in with a passkey</button>
          {/if}
        {/if}
      </form>
      {#if !registrationLoading}
        <p class="auth-switch">
          {#if isRegistering}
            Already have an account? <a href={`/login${nextQuery}`}>Sign in</a>
          {:else}
            New to Sesame? <a href={`/register${nextQuery}`}>Create an account</a>
          {/if}
        </p>
      {/if}
    {/if}
  </div>
</section>
