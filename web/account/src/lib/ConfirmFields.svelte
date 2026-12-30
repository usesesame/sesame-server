<script lang="ts">
  export let passwordSet: boolean
  export let codeNeeded: boolean
  export let password: string
  export let code: string
  export let inRow = false
  export let label = 'Account password'
  export let input: HTMLInputElement | undefined = undefined
  export let codeInput: HTMLInputElement | undefined = undefined
</script>

{#if passwordSet}
  <label class:row-password={inRow}>{label}<input type="password" autocomplete="current-password" bind:value={password} bind:this={input} required={!inRow} /></label>
  {#if codeNeeded}<label class:row-password={inRow}>Authenticator code<input type="text" inputmode="numeric" autocomplete="one-time-code" maxlength="7" bind:value={code} bind:this={codeInput} required={!inRow} /></label>{/if}
{/if}
