<script lang="ts">
  import { emailDeliveryAvailable } from '../lib/email-delivery'
  import { onMount, tick } from 'svelte'
  import PasswordField from '../lib/PasswordField.svelte'
  import BrandMark from '../lib/BrandMark.svelte'
  import Icon from '../lib/Icon.svelte'
  import RecoveryCodeStep from '../lib/RecoveryCodeStep.svelte'
  import StatementNotice from '../lib/StatementNotice.svelte'
  import { recoverWithCode, type Account } from '../lib/auth'
  import { ApiError, type AccountStatement } from '../lib/api'
  import { normalizeUsername, usernameProblem } from '../lib/usernames'

  export let onAuthenticated: (account: Account) => void

  let canSendEmail = false

  onMount(() => {
    void emailDeliveryAvailable().then(available => { canSendEmail = available })
  })

  let username = ''
  let code = ''
  let newPassword = ''
  let confirmPassword = ''
  let showPassword = false
  let submitting = false
  let error = ''
  let statement: AccountStatement | null = null
  let errorElement: HTMLElement | undefined
  let replacement: { code: string; username: string } | null = null

  async function showError(message: string) {
    error = message
    await tick()
    errorElement?.focus()
  }

  async function submit() {
    error = ''
    statement = null
    if (usernameProblem(username)) return showError('Enter the username of your account.')
    if (!code.trim()) return showError('Enter your recovery code.')
    if (newPassword.length < 12) return showError('Use a new password of at least 12 characters.')
    if (newPassword !== confirmPassword) return showError('The new passwords do not match.')
    submitting = true
    let failure: unknown = null
    try {
      const result = await recoverWithCode(normalizeUsername(username), code.trim(), newPassword)
      onAuthenticated(result.account)
      replacement = { code: result.recoveryCode, username: result.account.username ?? '' }
    } catch (reason) {
      failure = reason
    } finally {
      if (!(failure instanceof ApiError && failure.code === 'common_password')) code = ''
      newPassword = ''
      confirmPassword = ''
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
    {#if replacement}
      <h1>Your new recovery code</h1>
      <p class="auth-lede">Your old code no longer works.</p>
      <div class="auth-form">
        <RecoveryCodeStep code={replacement.code} username={replacement.username} continueLabel="Open account" onDone={() => { replacement = null; window.location.assign('/account') }} />
      </div>
    {:else}
      <h1>Use your recovery code</h1>
      <p class="auth-lede">Other browsers get signed out and your devices are disconnected. Passkeys and two-step sign-in are removed.</p>
      <div class="auth-form">
      <form class="account-form" on:submit|preventDefault={submit} novalidate>
        <div class="field">
          <label for="recover-username">Username</label>
          <input id="recover-username" type="text" bind:value={username} autocomplete="username" autocapitalize="none" spellcheck="false" required maxlength="64" disabled={submitting} />
        </div>
        <div class="field">
          <label for="recover-code">Recovery code</label>
          <input id="recover-code" type="text" bind:value={code} autocomplete="off" autocapitalize="characters" spellcheck="false" required maxlength="40" disabled={submitting} />
        </div>
        <PasswordField id="recover-password" label="New password" bind:value={newPassword} bind:revealed={showPassword} autocomplete="new-password" minlength={12} disabled={submitting} />
        <PasswordField id="recover-password-confirm" label="Confirm new password" bind:value={confirmPassword} revealed={showPassword} toggle={false} autocomplete="new-password" disabled={submitting} />
        {#if statement}<StatementNotice {statement} />{/if}
        {#if error}<p class="inline-notice inline-danger form-error" role="alert" tabindex="-1" bind:this={errorElement}><Icon name="error" size={15} />{error}</p>{/if}
        <button class="button auth-submit" type="submit" disabled={submitting}>{submitting ? 'Working…' : 'Set password'}</button>
      </form>
      </div>
      {#if canSendEmail}<p class="auth-switch">No code? <a href="/forgot-password">Reset by email</a></p>{/if}
    {/if}
  </div>
</section>
