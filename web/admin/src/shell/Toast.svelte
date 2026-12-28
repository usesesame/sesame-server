<script lang="ts">
  import type { SessionState } from '../session/session.svelte'

  const { session }: { session: SessionState } = $props()
  const showFor = 6000

  function expire() {
    const text = session.notice
    const timer = setTimeout(() => { if (session.notice === text) session.notice = '' }, showFor)
    return () => clearTimeout(timer)
  }
</script>

<div class="toasts">
  {#if session.error}
    <div class="toast error">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4 3 19.500h18zM12 10v4.500M12 17v.1" /></svg>
      <p role="alert">{session.error}</p>
      <button type="button" aria-label="Close" onclick={() => { session.error = '' }}><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18" /></svg></button>
    </div>
  {:else if session.notice}
    {#key session.notice}<div class="toast" {@attach expire}><p role="status">{session.notice}</p></div>{/key}
  {/if}
</div>
