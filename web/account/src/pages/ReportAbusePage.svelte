<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import type { Account } from '../lib/auth'
  import { ABUSE_KINDS, sendAbuseReport, type AbuseKind } from '../lib/abuse'
  import Icon from '../lib/Icon.svelte'
  import PageHeader from '../lib/PageHeader.svelte'

  export let account: Account | null = null

  let email = account?.email ?? ''
  let reportedAddress = ''
  let kind: AbuseKind = 'spam'
  let details = ''
  let headers = ''
  let sending = false
  let error = ''
  let reference = ''
  let receiptHeading: HTMLElement | null = null
  let filledFromAccount = Boolean(account)
  const work = new AbortController()

  $: if (account && !filledFromAccount) {
    filledFromAccount = true
    if (!email) email = account.email
  }

  onDestroy(() => work.abort())

  async function submit() {
    if (sending) return
    error = ''
    sending = true
    try {
      reference = await sendAbuseReport({ email, reportedAddress, kind, details, headers }, work.signal)
      details = ''
      headers = ''
      await tick()
      receiptHeading?.focus()
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'The report could not be sent. Try again.'
    } finally {
      sending = false
    }
  }
</script>

<div class="page">
  <PageHeader title="Report abuse" />
  <p class="page-lede">Report spam, phishing or other abuse sent from a Sesame address.</p>

  <section class="group" aria-labelledby="report-form-title">
    {#if reference}
      <div class="support-receipt" role="status">
        <h2 class="section-title" id="report-form-title" tabindex="-1" bind:this={receiptHeading}>Report {reference} received</h2>
        <p class="group-note">We review every report and may email you if we need more detail.</p>
        <div class="button-row"><button class="button button-soft" type="button" on:click={() => (reference = '')}>Send another report</button></div>
      </div>
    {:else}
      <h2 class="section-title" id="report-form-title">Your report</h2>
      <form class="support-form" on:submit|preventDefault={submit}>
        <label>Your email<input type="email" bind:value={email} autocomplete="email" required maxlength="254" /></label>
        <label>Address you are reporting<input type="email" bind:value={reportedAddress} required maxlength="254" /></label>
        <label class="select-field">What happened<select bind:value={kind}>{#each ABUSE_KINDS as option (option.value)}<option value={option.value}>{option.label}</option>{/each}</select><span class="select-chevron" aria-hidden="true"><Icon name="chevron" /></span></label>
        <div aria-live="polite">
          {#if kind === 'child_abuse'}
            <p class="inline-notice">Don't paste or attach images. Report it to the police or your national hotline too.</p>
          {/if}
        </div>
        <label>Details<textarea bind:value={details} required minlength="10" maxlength="4000" rows="6"></textarea></label>
        <label>Message headers<textarea bind:value={headers} maxlength="3500" rows="4" aria-describedby="report-headers-hint"></textarea></label>
        <p id="report-headers-hint" class="field-hint">Optional. Headers let us find the message without opening anyone's mailbox.</p>
        {#if error}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
        <div class="button-row"><button class="button" type="submit" disabled={sending}>{sending ? 'Sending…' : 'Send report'}</button></div>
      </form>
    {/if}
  </section>
</div>
