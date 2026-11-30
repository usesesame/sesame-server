<script lang="ts">
  import { ApiError } from './api'
  import { billingFailure, getBillingState, lastWithdrawalMinute, withdrawPurchase, type BillingState } from './billing'
  import Icon from './Icon.svelte'

  export let withdrawUntil: string
  export let amount = ''
  export let onChange: (state: BillingState, message?: string) => void

  let confirming = false
  let working = false
  let error = ''

  $: lastMinute = lastWithdrawalMinute(withdrawUntil)
  $: until = lastMinute ? new Intl.DateTimeFormat(undefined, { dateStyle: 'long', timeStyle: 'short' }).format(lastMinute) : ''

  function ask() {
    confirming = true
    error = ''
  }

  function keep() {
    confirming = false
    error = ''
  }

  async function withdraw() {
    if (working) return
    working = true
    error = ''
    try {
      onChange(await withdrawPurchase())
    } catch (reason) {
      error = billingFailure(reason)
      if (reason instanceof ApiError && (reason.code === 'withdrawal_period_over' || reason.code === 'withdrawal_not_available')) {
        confirming = false
        try { onChange(await getBillingState(), error) } catch { /* the message above already says what happened */ }
      }
    } finally {
      working = false
    }
  }
</script>

{#if until}
  <div class="withdraw" role="group" aria-labelledby="withdraw-title">
    {#if confirming}
      <p class="row-title" id="withdraw-title">{amount ? `Withdraw and get ${amount} back?` : 'Withdraw and get everything you paid back?'}</p>
      <p class="group-note">Sesame Sync stops now, and your synced vault stays available to download.</p>
      <div class="button-row">
        <button class="button button-danger" type="button" on:click={withdraw} disabled={working}>{working ? 'Withdrawing…' : 'Withdraw'}</button>
        <button class="button button-secondary" type="button" on:click={keep} disabled={working}>Keep the plan</button>
      </div>
    {:else}
      <p class="row-title" id="withdraw-title">Withdraw within 14 days</p>
      <p class="group-note">You can withdraw from this purchase until {until} and get back everything you paid.</p>
      <div class="button-row"><button class="button button-secondary" type="button" on:click={ask}>Withdraw from this purchase</button></div>
    {/if}
    {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
  </div>
{/if}

<style>
  .withdraw {
    display: grid;
    gap: var(--space-2);
    margin-top: var(--space-5);
    padding-top: var(--space-5);
    border-top: 1px solid var(--border);
  }
  .withdraw .group-note,
  .withdraw .row-title {
    margin: 0;
  }
  .withdraw .button-row {
    margin-top: var(--space-2);
  }
</style>
