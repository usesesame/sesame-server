<script lang="ts">
  import Choice, { asOptions } from '../../lib/Choice.svelte'
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { date } from '../../lib/format'
  import { REFUND_REASON_LABELS, accountName } from '../../lib/labels'
  import type { User } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { AccountsState } from './accountsState.svelte'
  import { refundBlocked, refundPaymentLine } from './refund'

  const { session, page, user }: { session: SessionState; page: AccountsState; user: User } = $props()
</script>

<h3>Refund</h3>
{#if session.pending === 'refund' && page.refundPreviewError}
  <p class="message error">{page.refundPreviewError}</p>
  <div class="action-grid"><button onclick={() => page.cancel()}>Close</button></div>
{:else if session.pending === 'refund' && !page.refundPreview}
  <p class="empty">Loading the latest payment…</p>
{:else if session.pending === 'refund' && page.refundPreview && refundBlocked(page.refundPreview)}
  <p class="empty">{refundBlocked(page.refundPreview)}</p>
  <div class="action-grid"><button onclick={() => page.cancel()}>Close</button></div>
{:else if session.pending === 'refund' && page.refundPreview}
  <ConfirmRow message={`Refund the latest payment of ${accountName(user)}, ${refundPaymentLine(page.refundPreview)}? The subscription is cancelled so it never charges again, the person gets an email that names the amount, and the refund is written to the audit log.`} action="Refund payment" busy={session.confirmBusy || session.busy} ready={page.form.refundReason !== '' && page.form.refundAction !== ''} onConfirm={() => page.refund()} onCancel={() => page.cancel()}>
    <fieldset class="confirm-field refund-choice">
      <legend>Sync after the refund</legend>
      <label class="check"><input type="radio" name="refund-action" value="refund_keep" bind:group={page.form.refundAction} disabled={!page.refundPreview.canKeepSync} /> {page.refundPreview.canKeepSync ? `Keep Sync until the paid period ends, ${date(page.refundPreview.periodEnd)}` : 'Keep Sync is not possible, because the paid period has no end in the future'}</label>
      <label class="check"><input type="radio" name="refund-action" value="refund_end" bind:group={page.form.refundAction} /> End the plan now</label>
    </fieldset>
    <Choice label="Reason, shown only to staff" placeholder="Choose a reason" options={asOptions(Object.entries(REFUND_REASON_LABELS))} value={page.form.refundReason} onPick={(value) => { page.form.refundReason = value }} />
  </ConfirmRow>
{:else}
  <div class="action-grid"><button onclick={() => page.openRefund()} disabled={session.busy}>Refund the latest payment</button></div>
{/if}
