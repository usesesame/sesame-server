<script lang="ts">
  import { onDestroy, onMount, tick } from 'svelte'
  import { getRegistrationStatus, register, signIn, type Account, type RegistrationStatus } from '../lib/auth'
  import { LEGAL_VERSION } from '../lib/legal'
  import { parseSafeOAuthNext } from '../lib/oauth-next'
  import { conditionalPasskeysAvailable, passkeysSupported, signInWithPasskey } from '../lib/passkey'
  import PasswordField from '../lib/PasswordField.svelte'
  import { siteOrigin } from '../lib/runtime-config'
  import Notice from '../lib/Notice.svelte'
  import Icon from '../lib/Icon.svelte'

  export let mode: 'login' | 'register'
  export let sessionExpired = false
  export let unavailable = ''
  export let onAuthenticated: (account: Account) => void

  const MIN_PASSWORD_LENGTH = 12

  let email = ''
  let password = ''
  let showPassword = false
  let submitting = false
  let registrationLoading = mode === 'register'
  let registrationError = ''
  let registration: RegistrationStatus | null = null
  let registered = false
  let registeredEmail = ''
  let error = ''
  let legalAccepted = false
  let legalMissing = false
  let errorElement: HTMLElement | undefined
  let legalBox: HTMLInputElement | undefined
  let emailInput: HTMLInputElement | undefined
  let inviteInput: HTMLInputElement | undefined
  let fieldErrors: { email?: string; invite?: string; password?: string } = {}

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

  function finishSignIn(account: Account) {
    onAuthenticated(account)
    window.location.assign(oauthNext ?? '/account')
  }

  async function startQuietPasskey() {
    quietPasskey?.abort()
    const controller = new AbortController()
    quietPasskey = controller
    try {
      finishSignIn(await signInWithPasskey({ conditional: true, signal: controller.signal }))
    } catch {
      return
    }
  }

  onMount(() => {
    if (isRegistering) {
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

  async function showError(message: string) {
    error = message
    await tick()
    errorElement?.focus()
  }

  async function signInWithAPasskey() {
    quietPasskey?.abort()
    submitting = true
    error = ''
    try {
      finishSignIn(await signInWithPasskey())
    } catch (reason) {
      await showError(reason instanceof Error ? reason.message : 'Passkey sign-in is temporarily unavailable.')
      if (quietPasskeyAvailable) void startQuietPasskey()
    } finally {
      submitting = false
    }
  }

  function registrationFieldErrors() {
    const problems: typeof fieldErrors = {}
    if (emailInput?.validity.valueMissing) problems.email = 'Enter your email address.'
    else if (emailInput && !emailInput.validity.valid) problems.email = 'Enter a full email address, such as name@example.com.'
    if (inviteInput && !inviteInput.validity.valid) problems.invite = 'Enter your invitation code.'
    if (password.length < MIN_PASSWORD_LENGTH) problems.password = `Use a password of at least ${MIN_PASSWORD_LENGTH} characters.`
    return problems
  }

  async function submit() {
    error = ''
    legalMissing = false
    fieldErrors = isRegistering ? registrationFieldErrors() : {}
    if (fieldErrors.email || fieldErrors.invite || fieldErrors.password) {
      await tick()
      const first = fieldErrors.email ? emailInput : fieldErrors.invite ? inviteInput : document.getElementById('auth-password')
      first?.focus()
      return
    }
    if (isRegistering && !legalAccepted) {
      legalMissing = true
      await tick()
      legalBox?.focus()
      return
    }
    quietPasskey?.abort()
    submitting = true
    let failure = ''
    try {
      if (isRegistering) {
        await register(email, password, inviteCode.trim() || undefined, {
          termsAccepted: true,
          termsVersion: LEGAL_VERSION,
          privacyAcknowledged: true,
          privacyVersion: LEGAL_VERSION,
        }, work.signal)
        registeredEmail = email
        registered = true
        return
      }
      finishSignIn(await signIn(email, password))
    } catch (reason) {
      failure = reason instanceof Error ? reason.message : 'The account service is temporarily unavailable.'
    } finally {
      password = ''
      submitting = false
    }
    if (!failure) return
    await showError(failure)
    if (!isRegistering && quietPasskeyAvailable) void startQuietPasskey()
  }
</script>

<section class="auth-page">
  <div class="auth-column">
    {#if isRegistering && !registrationLoading && !registrationError && !registrationAllowed}
      <img class="auth-mark" src="/favicon.svg" alt="" width="48" height="48" />
      <h1>Invite only for now</h1>
      <div class="auth-form registration-closed">
        <p>Open your invitation link from its email, or ask for one.</p>
        <a class="button" href="/support/request">Ask for an invitation</a>
        <a class="button button-soft" href="/login">Back to sign in</a>
      </div>
    {:else if registered}
      <img class="auth-mark" src="/favicon.svg" alt="" width="48" height="48" />
      <h1>Check your email</h1>
      <div class="auth-form">
        <p>If <strong>{registeredEmail}</strong> can be registered, a verification link is on its way.</p>
        <p>Nothing after a few minutes? Check spam, or <a href="/support/request">ask support</a>.</p>
        <a class="button button-secondary" href={`/login${nextQuery}`}>Back to sign in</a>
      </div>
    {:else}
      <img class="auth-mark" src="/favicon.svg" alt="" width="48" height="48" />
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
          <div class="field">
            <label for="auth-email">Email</label>
            <input id="auth-email" bind:this={emailInput} type="email" bind:value={email} aria-invalid={fieldErrors.email ? 'true' : undefined} aria-describedby={fieldErrors.email ? 'auth-email-error' : undefined} autocomplete={!isRegistering && quietPasskeyAvailable ? 'username webauthn' : 'email'} autocapitalize="none" spellcheck="false" inputmode="email" required maxlength="254" disabled={submitting} />
            {#if fieldErrors.email}<p id="auth-email-error" class="inline-notice inline-danger"><Icon name="error" size={15} />{fieldErrors.email}</p>{/if}
          </div>
          {#if isRegistering && registration?.requiresInvite}
            {#if inviteFromLink}
              <div class="invite-applied">
                <p><strong>Invitation applied</strong></p>
                <button type="button" class="inline-action" on:click={() => (inviteFromLink = false)} disabled={submitting}>Use another code</button>
              </div>
            {:else}
              <div class="field">
                <label for="auth-invite">Invitation code</label>
                <input id="auth-invite" bind:this={inviteInput} type="text" bind:value={inviteCode} aria-invalid={fieldErrors.invite ? 'true' : undefined} aria-describedby={fieldErrors.invite ? 'auth-invite-error' : undefined} autocomplete="off" autocapitalize="characters" spellcheck="false" required maxlength="128" disabled={submitting} />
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
            <div class="field legal-field">
              <label class="legal-agreement" for="auth-legal">
                <input id="auth-legal" class="check-input" bind:this={legalBox} type="checkbox" bind:checked={legalAccepted} aria-describedby={legalMissing ? 'auth-legal-error' : undefined} aria-required="true" disabled={submitting} />
                <span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span>
                <span>I agree to the <a href={`${siteOrigin}/terms`} target="_blank" rel="noopener noreferrer">Terms of Use</a> and acknowledge the <a href={`${siteOrigin}/privacy`} target="_blank" rel="noopener noreferrer">Privacy Policy</a>.</span>
              </label>
              {#if legalMissing}<p id="auth-legal-error" class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />Accept the Terms of Use and acknowledge the Privacy Policy to continue.</p>{/if}
            </div>
          {/if}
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
