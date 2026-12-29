<script lang="ts">
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { STATEMENT_SOURCE_LABELS, accountName, statementDelivery } from '../../lib/labels'
  import { LIMIT_DAY_MAX, LIMIT_HOUR_MAX, LIMIT_LENGTHS, isLower, limitProblem } from '../../lib/mail/limits'
  import type { Sending, User } from '../../lib/types'
  import type { AccountsState } from './accountsState.svelte'

  const { page, user, sending, busy }: { page: AccountsState; user: User; sending: Sending; busy: boolean } = $props()

  const REASONS = { abuse: 'Abuse of the service', account_takeover: 'Account looks taken over', person_asked: 'The person asked' }
  const problem = $derived(limitProblem(page.form.limitHour, page.form.limitDay, sending.usual))
  const lowered = $derived(!problem && isLower(page.form.limitHour, page.form.limitDay, sending.usual))
  const raisedWhilePaused = $derived(!problem && !lowered && !user.mailbox?.outboundEnabled)
  const message = $derived.by(() => {
    const usual = `How many people outside Sesame may ${accountName(user)} write to? Usually ${sending.usual.hour} an hour and ${sending.usual.day} a day.`
    if (problem) return usual
    if (raisedWhilePaused) return `${usual} Resume outgoing mail before you raise the limit.`
    return `${usual} ${lowered ? statementDelivery(user, 'pause') : 'Raise it only when they asked. They will be told.'}`
  })
</script>

<ConfirmRow tone="change" {message} action={lowered ? 'Lower limit' : 'Raise limit'} {busy} ready={!problem && !raisedWhilePaused && (!lowered || page.form.reason !== '')} onConfirm={() => page.setLimit(lowered)} onCancel={() => page.cancel()}>
  <div class="limit-fields">
    <label class="confirm-field">An hour<input type="number" inputmode="numeric" min="1" max={LIMIT_HOUR_MAX} step="1" bind:value={page.form.limitHour} aria-describedby="limit-problem" /></label>
    <label class="confirm-field">A day<input type="number" inputmode="numeric" min="1" max={LIMIT_DAY_MAX} step="1" bind:value={page.form.limitDay} aria-describedby="limit-problem" /></label>
    <label class="confirm-field">For<select bind:value={page.form.limitDays}>{#each LIMIT_LENGTHS as length (length.days)}<option value={length.days}>{length.name}</option>{/each}</select></label>
  </div>
  <small id="limit-problem" class="field-hint" aria-live="polite">{problem || 'The usual limit returns by itself.'}</small>
  {#if lowered}
    <label class="confirm-field">Reason<select bind:value={page.form.reason}><option value="" disabled>Choose a reason</option>{#each Object.entries(REASONS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
    {#if page.form.reason && page.form.reason !== 'person_asked'}
      <label class="confirm-field">How this was found<select bind:value={page.form.source}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
      <label class="confirm-field">Facts for the statement, optional<textarea bind:value={page.form.details} maxlength="1500" rows="3"></textarea></label>
    {/if}
  {/if}
</ConfirmRow>
