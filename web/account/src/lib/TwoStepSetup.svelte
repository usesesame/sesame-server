<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { confirmTwoStep, type TwoStepSetup } from './auth'
  import { encodeQr, qrPath, qrViewSize } from './qr'
  import Icon from './Icon.svelte'

  export let setup: TwoStepSetup
  export let onDone: (recoveryCode: string) => void
  export let onCancel: () => void
  export let busy = ''

  let code = ''
  let error = ''
  let heading: HTMLHeadingElement
  let codeInput: HTMLInputElement

  $: sending = busy === 'two-step-confirm'
  $: matrix = encodeQr(setup.uri)
  $: size = qrViewSize(matrix)
  $: keyGroups = setup.secret.match(/.{1,4}/g) ?? []

  onMount(() => heading.focus())

  async function submit() {
    if (busy) return
    error = ''
    busy = 'two-step-confirm'
    try {
      onDone(await confirmTwoStep(code))
      return
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Two-step sign-in could not be turned on.'
    } finally {
      code = ''
      busy = ''
    }
    await tick()
    codeInput?.focus()
  }
</script>

<section class="group" aria-labelledby="two-step-setup-title">
  <h2 class="section-title" id="two-step-setup-title" tabindex="-1" bind:this={heading}>Turn on two-step sign-in</h2>
  <div class="rows">
    <form class="two-step-setup" on:submit|preventDefault={submit}>
      <svg class="qr" viewBox="0 0 {size} {size}" role="img" aria-label="Setup code for your authenticator app" shape-rendering="crispEdges"><path d={qrPath(matrix)} fill="currentColor" /></svg>
      <div class="two-step-steps">
        <p>Scan this with an authenticator app. Keep it out of your Sesame vault, so one place never holds both your password and your codes.</p>
        <details class="setup-key">
          <summary>Can't scan it?</summary>
          <p>Enter this key in the app.</p>
          <code><span class="visually-hidden">{setup.secret}</span><span class="setup-key-groups" aria-hidden="true">{#each keyGroups as group, index (index)}<span>{group}</span>{/each}</span></code>
        </details>
        <div class="field code-field">
          <label for="two-step-code">Code from the app</label>
          <input id="two-step-code" type="text" inputmode="numeric" autocomplete="one-time-code" maxlength="7" bind:value={code} bind:this={codeInput} required disabled={sending} />
        </div>
        {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
        <div class="button-row">
          <button class="button" type="submit" disabled={sending}>{sending ? 'Turning on…' : 'Turn on'}</button>
          <button class="button button-secondary" type="button" on:click={onCancel} disabled={sending}>Cancel</button>
        </div>
      </div>
    </form>
  </div>
</section>
