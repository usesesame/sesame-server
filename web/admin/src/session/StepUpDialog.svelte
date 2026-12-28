<script lang="ts">
  import { onMount } from 'svelte'
  import { SvelteSet } from 'svelte/reactivity'
  import { type MutationGuard, mutate, onStepUpRequired } from '../lib/api'
  import { focusField } from '../lib/dom'

  const { visible }: { visible: boolean } = $props()

  type Waiter = { active: () => boolean; finish: (renewed: boolean) => void }
  let waiters = new SvelteSet<Waiter>()
  let open = $state(false)
  let password = $state('')
  let code = $state('')
  let failure = $state('')
  let busy = $state(false)
  const ready = $derived(password !== '' && /^\d{6}$/.test(code))

  onMount(() => {
    onStepUpRequired(ask)
    return () => {
      finish(false)
      onStepUpRequired(null)
    }
  })

  function ask(guard?: MutationGuard): Promise<boolean> {
    if (waiters.size === 0) {
      password = ''
      code = ''
      failure = ''
      busy = false
      open = true
    }
    return new Promise((resolve) => {
      const waiter = {
        active: () => !guard || (guard.active() && Date.now() < guard.deadline),
        finish(renewed: boolean) {
          guard?.signal?.removeEventListener('abort', cancel)
          resolve(renewed)
        },
      }
      function cancel() {
        waiters.delete(waiter)
        waiter.finish(false)
        if (!waiters.size) finish(false)
      }
      waiters.add(waiter)
      guard?.signal?.addEventListener('abort', cancel, { once: true })
    })
  }

  function finish(renewed: boolean) {
    open = false
    password = ''
    code = ''
    const finished = waiters
    waiters = new SvelteSet()
    for (const waiter of finished) waiter.finish(renewed)
  }

  function closeOnEscape(event: KeyboardEvent) {
    if (event.key === 'Escape' && open && !busy) finish(false)
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault()
    if (!open || busy || !ready) return
    const asking = waiters
    const active = () => asking === waiters && Array.from(asking).some(waiter => waiter.active())
    if (!active()) return finish(false)
    const body = { password, code }
    busy = true
    failure = ''
    try {
      await mutate('/v1/admin/auth/step-up', 'POST', body, { active, deadline: Infinity })
      if (asking === waiters) finish(true)
    } catch (reason) {
      if (asking !== waiters) return
      if (!active()) return finish(false)
      failure = reason instanceof Error ? reason.message : 'The request failed.'
    } finally {
      if (asking === waiters) busy = false
    }
  }
</script>

<svelte:window onkeydown={closeOnEscape} />

{#if visible && open}
  <div class="stepup-backdrop">
    <div class="stepup-panel" role="dialog" aria-modal="true" aria-label="Confirm it is you">
    <form onsubmit={submit}>
      <h2>Confirm it is you</h2>
      <p>Enter your admin password and the current code from your authenticator app.</p>
      <label>Admin password<input use:focusField type="password" bind:value={password} autocomplete="current-password" /></label>
      <label>Six-digit code<input bind:value={code} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
      {#if failure}<p class="message error" role="alert">{failure}</p>{/if}
      <div class="stepup-actions">
        <button type="button" onclick={() => finish(false)} disabled={busy}>Cancel</button>
        <button type="submit" class="primary" disabled={busy || !ready}>Confirm</button>
      </div>
    </form>
    </div>
  </div>
{/if}
