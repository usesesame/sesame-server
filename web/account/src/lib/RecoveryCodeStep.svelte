<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import Icon from './Icon.svelte'

  export let code: string
  export let username = ''
  export let continueLabel = 'Continue'
  export let reason = 'You need it if you forget your password.'
  export let onDone: () => void

  let saved = false
  let missing = false
  let copied = false
  let copyFailed = false
  let savedBox: HTMLInputElement | undefined
  let copiedTimer: number | undefined

  $: groups = code.split('-').filter(Boolean)

  onDestroy(() => {
    if (copiedTimer) window.clearTimeout(copiedTimer)
    code = ''
  })

  async function copy() {
    copyFailed = false
    try {
      await navigator.clipboard.writeText(code)
      copied = true
      if (copiedTimer) window.clearTimeout(copiedTimer)
      copiedTimer = window.setTimeout(() => { copied = false }, 2000)
    } catch {
      copyFailed = true
    }
  }

  function download() {
    const lines = username ? [`Sesame recovery code for ${username}`, code, ''] : ['Sesame recovery code', code, '']
    const file = new Blob([lines.join('\n')], { type: 'text/plain' })
    const link = document.createElement('a')
    link.href = URL.createObjectURL(file)
    link.download = 'sesame-recovery-code.txt'
    link.click()
    URL.revokeObjectURL(link.href)
  }

  async function finish() {
    if (!saved) {
      missing = true
      await tick()
      savedBox?.focus()
      return
    }
    onDone()
  }
</script>

<div class="recovery-code-step">
  <p>Save this code somewhere safe. {reason}</p>
  <code class="code-groups recovery-code"><span class="visually-hidden">{code}</span><span class="code-group-row" aria-hidden="true">{#each groups as group, index (index)}<span class="code-group">{group}</span>{/each}</span></code>
  <div class="button-row recovery-code-actions">
    <button class="button button-secondary" type="button" on:click={copy}>{copied ? 'Copied' : 'Copy'}</button>
    <button class="button button-secondary" type="button" on:click={download}>Download</button>
  </div>
  {#if copyFailed}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />Copying is blocked here. Download the code or write it down.</p>{/if}
  <div class="field legal-field">
    <label class="legal-agreement" for="recovery-code-saved">
      <input id="recovery-code-saved" class="check-input" bind:this={savedBox} type="checkbox" bind:checked={saved} on:change={() => { if (saved) missing = false }} aria-describedby={missing ? 'recovery-code-saved-error' : undefined} />
      <span class="check-box" aria-hidden="true"><Icon name="check" size={12} /></span>
      <span>I saved my recovery code</span>
    </label>
    {#if missing}<p id="recovery-code-saved-error" class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />Save the code first. It is not shown again.</p>{/if}
  </div>
  <button class="button" type="button" on:click={finish}>{continueLabel}</button>
</div>
