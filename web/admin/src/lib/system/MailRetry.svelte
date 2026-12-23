<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import { bindSessionCleanup, mutate } from '../api'
  import ConfirmRow from '../ConfirmRow.svelte'

  const path = '/v1/admin/system/mail-retry'
  const environment = 'mail-test'
  let confirmation = $state('')
  let busy = $state(false)
  let message = $state('')
  const props: { sampledAt: string; available: boolean; validUntil?: number } = $props()
  let finishedAt = $state<number | null>(null)
  const finished = $derived(finishedAt !== null && !(Date.parse(props.sampledAt) > finishedAt))
  let group = $state<HTMLDivElement>()
  let timer: number | undefined
  let deadline = 0
  let closed = false
  let release: (() => void) | undefined

  let authorization: AbortController | undefined
  let authorizationTimer: number | undefined
  let healthDeadline: number | undefined

  function stopAuthorization() {
    window.clearTimeout(authorizationTimer)
    authorization?.abort()
    authorization = undefined
    healthDeadline = undefined
  }

  $effect(() => {
    const next = props.validUntil ?? Infinity
    const available = props.available
    if (healthDeadline === undefined) return
    if (!available || !(performance.now() < Math.min(healthDeadline, next))) stopAuthorization()
    else healthDeadline = next
  })

  function guard(cancel = false) {
    const controller = new AbortController()
    authorization = controller
    healthDeadline = cancel ? undefined : props.validUntil ?? Infinity
    authorizationTimer = window.setTimeout(stopAuthorization, Math.max(0, deadline - Date.now()))
    const active = () => !closed && !controller.signal.aborted
      && (cancel || (props.available && performance.now() < Math.min(healthDeadline ?? 0, props.validUntil ?? Infinity)))
    return { deadline, active, signal: controller.signal }
  }

  function expire() {
    window.clearTimeout(timer)
    confirmation = ''
    release?.()
    release = undefined
    message = 'The confirmation expired.'
  }

  onDestroy(() => {
    closed = true
    stopAuthorization()
    release?.()
    window.clearTimeout(timer)
  })

  async function review() {
    if (!props.available || busy || confirmation || finished) return
    busy = true
    deadline = Date.now() + 45000
    finishedAt = null
    message = ''
    try {
      const cancel = bindSessionCleanup(path)
      const offer = await mutate<{ environment: string; count: number; confirmation: string }>(path, 'POST', { action: 'preview', environment }, guard())
      if (offer.environment !== environment || offer.count !== 1 || typeof offer.confirmation !== 'string' || !offer.confirmation) {
        message = 'No delivery is available to retry.'
        return
      }
      release = () => { void cancel({ action: 'cancel', environment, confirmation: offer.confirmation }) }
      if (closed) return release()
      const remaining = deadline - Date.now()
      if (remaining <= 0) return expire()
      confirmation = offer.confirmation
      timer = window.setTimeout(expire, remaining)
    } catch {
      message = 'No delivery is available to retry.'
    } finally {
      stopAuthorization()
      busy = false
      await tick()
      if (confirmation) group?.querySelector<HTMLButtonElement>('.quiet-button')?.focus()
    }
  }

  async function decide(action: 'confirm' | 'cancel') {
    if (!confirmation || busy || (action === 'confirm' && !props.available)) return
    if (Date.now() >= deadline) return expire()
    busy = true
    release = undefined
    window.clearTimeout(timer)
    try {
      if (action === 'cancel') {
        await mutate(path, 'POST', { action, environment, confirmation }, guard(true))
        return
      }
      const result = await mutate<{ result: string }>(path, 'POST', { action, environment, confirmation }, guard())
      if (closed) return
      finishedAt = Date.parse(props.sampledAt)
      if (result?.result === 'scheduled') message = 'The retry is queued.'
      else if (result?.result === 'busy' || result?.result === 'refused') message = 'The delivery changed. No retry was added.'
      else message = 'The outcome is unknown. Check the queue and audit log.'
    } catch (error) {
      if (closed) return
      const failure = error instanceof Error && 'code' in error && 'status' in error ? error : undefined
      if (failure?.status === 0 && failure.code === 'request_expired') return expire()
      if (action === 'cancel') {
        message = 'The confirmation will expire.'
        return
      }
      finishedAt = Date.parse(props.sampledAt)
      const refused = (failure?.status === 0 && failure.code === 'request_cancelled')
        || (failure?.status === 403 && ['admin_step_up_cancelled', 'invalid_csrf', 'admin_step_up_required'].includes(String(failure.code)))
      message = refused ? 'No retry was added.' : 'The outcome is unknown. Check the queue and audit log.'
    } finally {
      stopAuthorization()
      busy = false
      confirmation = ''
      await tick()
      if (!closed && !finished) group?.querySelector('button')?.focus()
    }
  }
</script>

{#if props.available || confirmation || (message && (finishedAt === null || finished))}
  <div bind:this={group}>
    {#if confirmation}
      <ConfirmRow message="Retry one failed delivery on Mail test now instead of waiting for the next attempt?"
        action="Retry now" tone="change" ready={props.available} {busy} onConfirm={() => decide('confirm')} onCancel={() => decide('cancel')} />
    {:else if props.available && !finished}
      <button class="quiet-button" disabled={busy} onclick={review}>Review retry</button>
    {/if}
    {#if message && (finishedAt === null || finished)}<small role="status">{message}</small>{/if}
  </div>
{/if}
