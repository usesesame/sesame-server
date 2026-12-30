<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { SvelteURL } from 'svelte/reactivity'
  import PasswordField from '../lib/PasswordField.svelte'
  import BrandMark from '../lib/BrandMark.svelte'
  import PasswordSetupForm from '../lib/PasswordSetupForm.svelte'
  import Icon from '../lib/Icon.svelte'
  import RecoveryCodeStep from '../lib/RecoveryCodeStep.svelte'
  import SecondStepForm from '../lib/SecondStepForm.svelte'
  import StatementNotice from '../lib/StatementNotice.svelte'
  import {
    confirmEmailChange,
    confirmEmailVerification,
    confirmPasswordRecovery,
    requestPasswordRecovery,
    type Account,
    type PasswordRecovery,
    type SecondStepProof,
  } from '../lib/auth'
  import { ApiError, type AccountStatement } from '../lib/api'
  import { emailDeliveryAvailable } from '../lib/email-delivery'
  import { signInName } from '../lib/usernames'

  export let mode: 'forgot-password' | 'reset-password' | 'verify-email' | 'confirm-email-change'
  export let onAuthenticated: (account: Account) => void

  let identity = ''
  let newPassword = ''
  let verifyPassword = ''
  let confirmPassword = ''
  let showPassword = false
  let submitting = false
  let complete = false
  let setupRequired = false
  let passwordSet = false
  let error = ''
  let statement: AccountStatement | null = null
  let errorElement: HTMLElement | undefined

  let proofNeeded: '' | 'code' | 'recovery' = ''
  let usingRecoveryCode = false
  let recovered: PasswordRecovery | null = null
  let signInRequired = false

  let canSendEmail: boolean | undefined
  let token = ''

  onMount(() => {
    if (mode === 'forgot-password') void emailDeliveryAvailable().then(available => { canSendEmail = available })
    const url = new SvelteURL(window.location.href)
    token = new URLSearchParams(url.hash.slice(1)).get('token') || ''
    const hadTokenQuery = url.searchParams.has('token')
    url.searchParams.delete('token')
    if (url.hash || hadTokenQuery) {
      url.hash = ''
      window.history.replaceState(null, '', `${url.pathname}${url.search}`)
    }
  })
  $: title = proofNeeded
    ? usingRecoveryCode ? 'Enter your recovery code' : 'Enter your code'
    : complete
    ? mode === 'forgot-password'
      ? 'Check your email'
      : mode === 'verify-email'
        ? setupRequired && !passwordSet ? 'Choose a password' : passwordSet ? 'Password set' : 'Email verified'
        : mode === 'confirm-email-change' ? 'Email updated' : 'Password updated'
    : mode === 'forgot-password'
      ? 'Reset your password'
      : mode === 'reset-password'
        ? 'Choose a new password'
        : mode === 'verify-email'
          ? 'Verify your email'
          : 'Confirm your new email'

  async function showError(message: string) {
    error = message
    await tick()
    errorElement?.focus()
  }

  function finishRecovery(result: PasswordRecovery) {
    onAuthenticated(result.account)
    recovered = result
  }

  async function proveRecovery(proof: SecondStepProof) {
    finishRecovery(await confirmPasswordRecovery(token, newPassword, proof))
    newPassword = ''
    proofNeeded = ''
    complete = true
  }

  function startRecoveryAgain(reason: ApiError) {
    newPassword = ''
    proofNeeded = ''
    if (reason.statement) statement = reason.statement
    else void showError(reason.message)
  }

  async function submit(chooseNewPassword = false) {
    error = ''
    statement = null
    if (mode === 'verify-email' && !chooseNewPassword && !verifyPassword) {
      await showError('Enter the password you chose when you signed up, or choose a new one instead.')
      return
    }
    if (mode === 'reset-password' && newPassword !== confirmPassword) {
      await showError('The new passwords do not match.')
      return
    }
    if (mode !== 'forgot-password' && !token) {
      await showError('This link is incomplete. Request a new email and use its full link.')
      return
    }
    submitting = true
    let failure: unknown = null
    try {
      if (mode === 'forgot-password') {
        await requestPasswordRecovery(signInName(identity))
      } else if (mode === 'reset-password') {
        finishRecovery(await confirmPasswordRecovery(token, newPassword))
      } else if (mode === 'verify-email') {
        const verification = await confirmEmailVerification(token, chooseNewPassword ? undefined : verifyPassword)
        setupRequired = verification.credentialSetupRequired
        onAuthenticated(verification.account)
      } else {
        const change = await confirmEmailChange(token)
        signInRequired = change.signInRequired
        if (change.account) onAuthenticated(change.account)
      }
      complete = true
    } catch (reason) {
      if (mode === 'reset-password' && reason instanceof ApiError && (reason.code === 'second_step_required' || reason.code === 'recovery_code_required')) {
        usingRecoveryCode = reason.code === 'recovery_code_required'
        proofNeeded = usingRecoveryCode ? 'recovery' : 'code'
        return
      }
      failure = reason
    } finally {
      if (!proofNeeded) newPassword = ''
      confirmPassword = ''
      verifyPassword = ''
      submitting = false
    }
    if (!failure) return
    if (failure instanceof ApiError && failure.statement) {
      statement = failure.statement
      return
    }
    await showError(failure instanceof Error ? failure.message : 'The account service is temporarily unavailable.')
  }
</script>

<section class="auth-page account-flow-page">
  <div class="auth-column">
    <BrandMark kind="auth-mark" />
    <h1>{title}</h1>
    {#if !complete && mode === 'forgot-password' && canSendEmail}
      <p class="auth-lede">We'll email you a link to choose a new one.</p>
    {/if}
    <div class="auth-form">
      {#if proofNeeded}
        <SecondStepForm send={proveRecovery} onStartAgain={startRecoveryAgain} startAgainCodes={['recovery_expired', 'invalid_recovery', 'two_step_changed']} recoveryOnly={proofNeeded === 'recovery'} recoveryWarning={proofNeeded === 'recovery' ? 'Your passkeys are removed.' : 'Your passkeys are removed and two-step sign-in is turned off.'} submitLabel="Set password" sendingLabel="Working…" bind:usingRecoveryCode />
      {:else if complete}
        {#if recovered?.recoveryCode}
          <RecoveryCodeStep code={recovered.recoveryCode} username={recovered.account.username ?? ''} reason="Your old one no longer works." continueLabel="Open account" onDone={() => { recovered = null; window.location.assign('/account') }} />
        {:else if signInRequired}
          <p>Every browser was signed out. Sign in with your new email address.</p>
          <a class="button" href="/login">Sign in</a>
        {:else if mode === 'forgot-password'}
          <p>If the account has a verified email, a reset link is on its way.</p>
          <a class="button button-secondary" href="/login">Back to sign in</a>
        {:else if mode === 'verify-email' && setupRequired && !passwordSet}
          <p>Your email is verified. Choose a password so you can sign in again, or <a href="/account/security">add a passkey</a>.</p>
          <PasswordSetupForm onComplete={() => (passwordSet = true)} />
        {:else}
          <p>{mode === 'reset-password' ? recovered?.passkeysKept ? 'Other browsers were signed out and your devices were disconnected.' : 'Other browsers were signed out, your devices were disconnected and your passkeys were removed.' : mode === 'confirm-email-change' ? 'Other browsers were signed out and your passkeys were removed.' : passwordSet ? 'You can sign in with your email address and this password.' : 'You can now use your account.'}</p>
          <a class="button" href="/account">Open account</a>
        {/if}
      {:else if mode === 'forgot-password' && canSendEmail === undefined}
        <p role="status">Checking recovery options…</p>
      {:else if mode === 'forgot-password' && !canSendEmail}
        <p role="status">Email recovery is unavailable.</p>
        <a class="button" href="/recover">Use your recovery code</a>
      {:else}
        <form class="account-form" on:submit|preventDefault={() => submit()}>
          {#if mode === 'forgot-password'}
            <div class="field">
              <label for="flow-identity">Username or email</label>
              <input id="flow-identity" type="text" bind:value={identity} autocomplete="username" autocapitalize="none" spellcheck="false" required maxlength="254" disabled={submitting} />
            </div>
          {:else if mode === 'reset-password'}
            <PasswordField id="flow-password" label="New password" bind:value={newPassword} bind:revealed={showPassword} autocomplete="new-password" minlength={12} describedby="flow-password-note" disabled={submitting} />
            <PasswordField id="flow-password-confirm" label="Confirm new password" bind:value={confirmPassword} revealed={showPassword} toggle={false} autocomplete="new-password" disabled={submitting} />
            <p id="flow-password-note" class="inline-notice inline-info"><Icon name="info" size={15} />12 characters or more. Other browsers get signed out and your devices are disconnected. Passkeys are removed unless two-step sign-in is on.</p>
          {:else if mode === 'verify-email'}
            <p>Enter your account password to finish.</p>
            <PasswordField id="flow-verify-password" label="Your password" bind:value={verifyPassword} bind:revealed={showPassword} autocomplete="current-password" required={false} disabled={submitting} />
          {:else}
            <p>Use this link to replace the email address on your account. Other browsers get signed out, and your passkeys may be removed.</p>
          {/if}
          {#if statement}<StatementNotice {statement} />{/if}
          {#if error}<p class="inline-notice inline-danger form-error" role="alert" tabindex="-1" bind:this={errorElement}><Icon name="error" size={15} />{error}</p>{/if}
          <button class="button auth-submit" type="submit" disabled={submitting}>
            {submitting ? 'Working…' : mode === 'forgot-password' ? 'Send recovery link' : mode === 'reset-password' ? 'Set password' : mode === 'verify-email' ? 'Verify email' : 'Update email'}
          </button>
          {#if mode === 'verify-email'}
            <button class="button button-soft" type="button" disabled={submitting} on:click={() => submit(true)}>Choose a new password instead</button>
          {/if}
        </form>
      {/if}
    </div>
    {#if mode === 'forgot-password' && canSendEmail}<p class="auth-switch">Have your recovery code? <a href="/recover">Use it instead</a></p>{/if}
    {#if !complete && mode === 'forgot-password'}<p class="auth-switch">Remembered it? <a href="/login">Sign in</a></p>{/if}
  </div>
</section>
