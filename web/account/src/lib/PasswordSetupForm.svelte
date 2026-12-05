<script lang="ts">
  import { setupPassword } from './auth'
  import PasswordField from './PasswordField.svelte'
  import Icon from './Icon.svelte'

  export let onComplete: () => void
  export let beforeSubmit: (() => Promise<void>) | undefined = undefined

  let newPassword = ''
  let confirmPassword = ''
  let showPassword = false
  let submitting = false
  let error = ''
  let sessionTooOld = false

  async function submit() {
    error = ''
    sessionTooOld = false
    if (newPassword !== confirmPassword) {
      error = 'The new passwords do not match.'
      return
    }
    submitting = true
    try {
      if (beforeSubmit) await beforeSubmit()
      await setupPassword(newPassword)
      newPassword = ''
      confirmPassword = ''
      onComplete()
    } catch (reason) {
      if (reason instanceof Error && 'code' in reason && reason.code === 'recent_auth_required') {
        sessionTooOld = true
        error = 'This sign-in is too old to set a password.'
      } else {
        error = reason instanceof Error ? reason.message : 'The account service is temporarily unavailable.'
      }
    } finally {
      submitting = false
    }
  }
</script>

<form class="account-form" on:submit|preventDefault={submit}>
  <PasswordField id="setup-password" label="New password" bind:value={newPassword} bind:revealed={showPassword} autocomplete="new-password" minlength={12} describedby="setup-password-note" disabled={submitting} />
  <PasswordField id="setup-password-confirm" label="Confirm new password" bind:value={confirmPassword} revealed={showPassword} toggle={false} autocomplete="new-password" disabled={submitting} />
  <p id="setup-password-note" class="inline-notice inline-info"><Icon name="info" size={15} />12 characters or more.</p>
  {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
  {#if sessionTooOld}<p>You can <a href="/forgot-password">send yourself a recovery link</a> to choose a password instead.</p>{/if}
  <button class="button auth-submit" type="submit" disabled={submitting}>{submitting ? 'Working…' : 'Set password'}</button>
</form>
