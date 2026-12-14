<script lang="ts">
  import { tick } from 'svelte'
  import Icon from './Icon.svelte'
  import { confirmRecoveryEmail, type Account } from './auth'

  export let id = 'contact-code'
  export let email: string
  export let onConfirmed: (account: Account) => void
  export let skipLabel = ''
  export let onSkip: () => void = () => {}

  let code = ''
  let working = false
  let error = ''
  let errorElement: HTMLElement | undefined

  async function submit() {
    error = ''
    const digits = code.replace(/\s+/g, '')
    if (!/^\d{6}$/.test(digits)) {
      error = 'Enter the 6-digit code from the email.'
      await tick()
      errorElement?.focus()
      return
    }
    working = true
    try {
      onConfirmed(await confirmRecoveryEmail(digits))
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'The code could not be checked.'
      await tick()
      errorElement?.focus()
    } finally {
      working = false
    }
  }
</script>

<form class="account-form contact-code-form" on:submit|preventDefault={submit}>
  <p>We sent a 6-digit code to <strong>{email}</strong>. It works for 30 minutes.</p>
  <label>Code<input type="text" bind:value={code} inputmode="numeric" autocomplete="one-time-code" maxlength="7" aria-invalid={error ? 'true' : undefined} aria-describedby={error ? `${id}-error` : undefined} disabled={working} /></label>
  {#if error}<p id={`${id}-error`} class="inline-notice inline-danger" role="alert" tabindex="-1" bind:this={errorElement}><Icon name="error" size={15} />{error}</p>{/if}
  <div class="button-row">
    <button class="button" type="submit" disabled={working}>{working ? 'Checking…' : 'Confirm email'}</button>
    {#if skipLabel}<button class="button button-soft" type="button" on:click={onSkip} disabled={working}>{skipLabel}</button>{/if}
  </div>
</form>
