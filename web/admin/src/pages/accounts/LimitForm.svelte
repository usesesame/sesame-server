<script lang="ts">
  import Choice, { asOptions } from '../../lib/Choice.svelte'
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { STATEMENT_SOURCE_LABELS, accountName, statementDelivery } from '../../lib/labels'
  import { LIMIT_DAY_MAX, LIMIT_HOUR_MAX, LIMIT_LENGTHS, isHigher, isLower, limitProblem } from '../../lib/mail/limits'
  import type { Sending, User } from '../../lib/types'
  import type { AccountsState } from './accountsState.svelte'

  const { page, user, sending, busy }: { page: AccountsState; user: User; sending: Sending; busy: boolean } = $props()

  const REASONS = [{ value: 'abuse', label: 'Abuse of the service' }, { value: 'account_takeover', label: 'Account looks taken over' }, { value: 'person_asked', label: 'The person asked' }]
  const SOURCES = asOptions(Object.entries(STATEMENT_SOURCE_LABELS))
  const LENGTHS = LIMIT_LENGTHS.map(({ days, name }) => ({ value: days, label: name }))
  const problem = $derived(limitProblem(page.form.limitHour, page.form.limitDay, sending.usual))
  const lowered = $derived(!problem && isLower(page.form.limitHour, page.form.limitDay, sending.usual))
  const raised = $derived(!problem && isHigher(page.form.limitHour, page.form.limitDay, sending.usual))
  const raisedWhilePaused = $derived(raised && !user.mailbox?.outboundEnabled)
  const message = $derived.by(() => {
    const usual = `How many people outside Sesame may ${accountName(user)} write to? Usually ${sending.usual.hour} an hour and ${sending.usual.day} a day.`
    if (problem) return usual
    if (raisedWhilePaused) return `${usual} Resume outgoing mail before you raise the limit.`
    return [usual, raised ? 'Raise it only when they asked.' : '', lowered ? `${statementDelivery(user, 'pause')} If this server sends no email, it is only posted to the account notices.` : 'They will be told.'].filter(Boolean).join(' ')
  })
</script>

<ConfirmRow tone="change" {message} action="Set limit" {busy} ready={!problem && !raisedWhilePaused && (raised || page.form.reason !== '')} onConfirm={() => page.setLimit(raised)} onCancel={() => page.cancel()}>
  <div class="limit-fields">
    <label class="confirm-field">An hour<input type="number" inputmode="numeric" min="1" max={LIMIT_HOUR_MAX} step="1" bind:value={page.form.limitHour} aria-describedby="limit-problem" /></label>
    <label class="confirm-field">A day<input type="number" inputmode="numeric" min="1" max={LIMIT_DAY_MAX} step="1" bind:value={page.form.limitDay} aria-describedby="limit-problem" /></label>
    <Choice label="For" options={LENGTHS} value={page.form.limitDays} onPick={(value) => { page.form.limitDays = value }} />
  </div>
  <small id="limit-problem" class="field-hint" aria-live="polite">{problem || 'The usual limit returns by itself.'}</small>
  {#if lowered && !raised}
    <Choice label="Reason" options={REASONS} placeholder="Choose a reason" value={page.form.reason} onPick={(value) => { page.form.reason = value }} />
    {#if page.form.reason && page.form.reason !== 'person_asked'}
      <Choice label="How this was found" options={SOURCES} value={page.form.source} onPick={(value) => { page.form.source = value }} />
      <label class="confirm-field">Facts for the statement, optional<textarea bind:value={page.form.details} maxlength="1500" rows="3"></textarea></label>
    {/if}
  {/if}
</ConfirmRow>
