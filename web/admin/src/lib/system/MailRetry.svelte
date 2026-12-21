<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import { mutate } from '../api'
  import ConfirmRow from '../ConfirmRow.svelte'

  const path = '/v1/admin/system/mail-retry'
  const environment = 'mail-test'
  let confirmation = $state('')
  let busy = $state(false)
  let message = $state('')
  const props: { sampledAt: string } = $props()
  let finishedAt = $state<number | null>(null)
  const finished = $derived(finishedAt !== null && !(Date.parse(props.sampledAt) > finishedAt))
  let group: HTMLDivElement
  let timer: number | undefined
  let closed = false

  onDestroy(() => {
    closed = true
    window.clearTimeout(timer)
  })

  async function review() {
    if (busy || confirmation || finished) return
    busy = true
    finishedAt = null
    message = ''
    try {
      const offer = await mutate<{ environment: string; count: number; confirmation: string }>(path, 'POST', { action: 'preview', environment })
      if (closed) return
      if (offer.environment !== environment || offer.count !== 1 || typeof offer.confirmation !== 'string' || !offer.confirmation) {
        message = 'No delivery is available to retry.'
        return
      }
      confirmation = offer.confirmation
      timer = window.setTimeout(() => {
        confirmation = ''
        message = 'The confirmation expired.'
      }, 45000)
    } catch {
      message = 'No delivery is available to retry.'
    } finally {
      busy = false
      await tick()
      if (confirmation) group?.querySelector<HTMLButtonElement>('.quiet-button')?.focus()
    }
  }

  async function decide(action: 'confirm' | 'cancel') {
    if (!confirmation || busy) return
    busy = true
    window.clearTimeout(timer)
    try {
      const result = await mutate<{ result: string }>(path, 'POST', { action, environment, confirmation })
      if (action === 'cancel') return
      finishedAt = Date.parse(props.sampledAt)
      if (result?.result === 'scheduled') message = 'The retry is queued.'
      else if (result?.result === 'busy' || result?.result === 'refused') message = 'The delivery changed. No retry was added.'
      else message = 'The outcome is unknown. Check the queue and audit log.'
    } catch {
      if (action === 'confirm') finishedAt = Date.parse(props.sampledAt)
      message = finished ? 'The outcome is unknown. Check the queue and audit log.' : 'The confirmation will expire.'
    } finally {
      busy = false
      confirmation = ''
      await tick()
      if (!finished) group?.querySelector('button')?.focus()
    }
  }
</script>

<div bind:this={group}>
  {#if confirmation}
    <ConfirmRow message="Retry one failed delivery on Mail test now instead of waiting for the next attempt?"
      action="Retry now" tone="change" {busy} onConfirm={() => decide('confirm')} onCancel={() => decide('cancel')} />
  {:else if !finished}
    <button class="quiet-button" disabled={busy} onclick={review}>Review retry</button>
  {/if}
  {#if message && (finishedAt === null || finished)}<small role="status">{message}</small>{/if}
</div>
