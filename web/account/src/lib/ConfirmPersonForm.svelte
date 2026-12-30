<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { ApiError } from './api'
  import { getAccountBootstrap, reauthenticate } from './auth'
  import Icon from './Icon.svelte'
  import { confirmWithPasskey, listPasskeys, passkeysSupported } from './passkey'
  import PasswordField from './PasswordField.svelte'

  export let onConfirmed: () => Promise<void>

  const canUsePasskey = passkeysSupported()
  let ready = false
  let passwordSet = true
  let codeNeeded = false
  let hasPasskey = false
  let password = ''
  let code = ''
  let error = ''
  let confirming: '' | 'password' | 'passkey' = ''
  let form: HTMLFormElement | undefined

  onMount(async () => {
    const [bootstrap, passkeys] = await Promise.allSettled([getAccountBootstrap(), canUsePasskey ? listPasskeys() : Promise.resolve([])])
    if (bootstrap.status === 'fulfilled') {
      passwordSet = bootstrap.value.security?.passwordSet !== false
      codeNeeded = bootstrap.value.security?.twoStep === 'code'
    }
    hasPasskey = passkeys.status === 'fulfilled' ? passkeys.value.length > 0 : canUsePasskey
    ready = true
    await focusFirst()
  })

  async function focusFirst() {
    await tick()
    const empty = [...form?.querySelectorAll('input') ?? []].find((input) => !input.value)
    ;(empty ?? form?.querySelector('button'))?.focus()
  }

  async function confirm(way: 'password' | 'passkey', send: () => Promise<void>) {
    if (confirming) return
    confirming = way
    error = ''
    try {
      await send()
      await onConfirmed()
      return
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Confirming it\'s you is temporarily unavailable.'
      if (reason instanceof ApiError && reason.code === 'second_step_required') {
        codeNeeded = true
        error = ''
      } else if (reason instanceof ApiError && reason.code === 'invalid_credentials') password = ''
      code = ''
    } finally {
      confirming = ''
    }
    await focusFirst()
  }

  const withPassword = () => confirm('password', () => codeNeeded ? reauthenticate(password, code.trim()) : reauthenticate(password))
  const withPasskey = () => confirm('passkey', confirmWithPasskey)
</script>

{#if !ready}
  <div class="auth-form"><p class="auth-loading" role="status"><span class="auth-spinner" aria-hidden="true"></span>One moment…</p></div>
{:else}
  <form class="auth-form" bind:this={form} on:submit|preventDefault={passwordSet ? withPassword : withPasskey} aria-busy={Boolean(confirming)}>
    {#if passwordSet}
      <PasswordField id="confirm-password" label="Account password" autocomplete="current-password" bind:value={password} disabled={Boolean(confirming)} />
      {#if codeNeeded}
        <div class="field code-field">
          <label for="confirm-code">Code from your authenticator app</label>
          <input id="confirm-code" type="text" inputmode="numeric" autocomplete="one-time-code" bind:value={code} required maxlength="7" disabled={Boolean(confirming)} />
        </div>
      {/if}
    {/if}
    {#if error}<p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
    <button class="button auth-submit" type="submit" disabled={Boolean(confirming)}>
      {#if confirming && (confirming === 'password' || !passwordSet)}<span class="spin" aria-hidden="true"><Icon name="spin" /></span>{/if}
      {passwordSet ? confirming === 'password' ? 'Checking…' : 'Continue' : confirming ? 'Checking…' : 'Continue with a passkey'}
    </button>
    {#if passwordSet && hasPasskey}
      <p class="auth-or" aria-hidden="true"><span>or</span></p>
      <button class="button button-secondary auth-passkey" type="button" disabled={Boolean(confirming)} on:click={withPasskey}>{confirming === 'passkey' ? 'Checking…' : 'Use a passkey'}</button>
    {/if}
  </form>
{/if}
