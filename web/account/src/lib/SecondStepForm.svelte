<script lang="ts">
  import { onMount, tick } from 'svelte'
  import type { SecondStepProof } from './auth'
  import { ApiError } from './api'
  import Icon from './Icon.svelte'

  export let send: (proof: SecondStepProof) => Promise<void>
  export let onStartAgain: (message: string) => void
  export let usingRecoveryCode = false
  export let recoveryOnly = false
  export let recoveryWarning = ''
  export let submitLabel = 'Sign in'
  export let sendingLabel = 'Signing in…'
  export let startAgainCodes: string[] = []

  let value = ''
  let sending = false
  let error = ''
  let input: HTMLInputElement

  onMount(() => input.focus())

  async function submit() {
    if (sending) return
    error = ''
    sending = true
    const typed = value.trim()
    try {
      await send(usingRecoveryCode ? { recoveryCode: typed } : { code: typed })
      return
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'The account service is temporarily unavailable.'
      if (reason instanceof ApiError && (reason.status === 423 || startAgainCodes.includes(reason.code))) {
        onStartAgain(error)
        return
      }
    } finally {
      value = ''
      sending = false
    }
    await tick()
    input?.focus()
  }

  async function switchKind() {
    usingRecoveryCode = !usingRecoveryCode
    value = ''
    error = ''
    await tick()
    input?.focus()
  }
</script>

<form class="account-form" on:submit|preventDefault={submit} aria-busy={sending}>
  <div class="field" class:code-field={!usingRecoveryCode}>
    {#if usingRecoveryCode}
      <label for="second-step-recovery">Recovery code</label>
      <input id="second-step-recovery" type="text" bind:value bind:this={input} autocomplete="off" autocapitalize="characters" spellcheck="false" required maxlength="40" disabled={sending} aria-describedby={recoveryWarning ? 'second-step-recovery-note' : undefined} />
      {#if recoveryWarning}<p id="second-step-recovery-note" class="field-hint">{recoveryWarning}</p>{/if}
    {:else}
      <label for="second-step-code">Code from your authenticator app</label>
      <input id="second-step-code" type="text" inputmode="numeric" bind:value bind:this={input} autocomplete="one-time-code" required maxlength="7" disabled={sending} />
    {/if}
  </div>
  {#if error}<p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
  <button class="button auth-submit" type="submit" disabled={sending}>
    {#if sending}<span class="spin" aria-hidden="true"><Icon name="spin" /></span>{/if}
    {sending ? sendingLabel : submitLabel}
  </button>
  <slot {sending} />
  {#if !recoveryOnly}<button class="button button-soft" type="button" on:click={switchKind} disabled={sending}>{usingRecoveryCode ? 'Use an authenticator code' : 'Use your recovery code'}</button>{/if}
</form>
