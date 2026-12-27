<script lang="ts">
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { date } from '../../lib/format'
  import { accountName, sentenceCase } from '../../lib/labels'
  import type { SyncLicence, User } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { AccountsState } from './accountsState.svelte'

  const { session, page, user }: { session: SessionState; page: AccountsState; user: User } = $props()

  const working = $derived(session.confirmBusy || session.busy)
  const live = $derived(user.licences?.filter(isLive) ?? [])
  const manual = $derived(live.some((licence) => licence.source === 'manual'))
  const endable = $derived(live.some((licence) => licence.source === 'manual' || licence.source === 'refund'))

  function isLive(licence: SyncLicence) {
    return licence.status === 'pending' || licence.status === 'active' || licence.status === 'grace_period'
  }

  function licenceState(licence: SyncLicence) {
    if (licence.status === 'grace_period') return licence.graceEndsAt ? `Payment due, Sync works until ${date(licence.graceEndsAt)}` : 'Payment due'
    return sentenceCase(licence.status)
  }
</script>

<h3>Sync licences</h3>
{#if user.licences?.length}
  {#each user.licences as licence (licence.id)}
    <div class="compact-row"><div><strong>{licence.source === 'billing' ? 'Billing' : licence.source === 'refund' ? 'Kept after a refund' : 'Manual'}</strong><small>{licenceState(licence)}</small><small>{licence.expiresAt ? `End date ${date(licence.expiresAt)}` : 'No end date'}</small>{#if licence.source === 'billing'}<small>This licence follows the person's Stripe subscription.</small>{/if}</div>{#if session.canWriteLicences && (licence.source === 'manual' || licence.source === 'refund') && isLive(licence)}<button class="danger" onclick={() => page.ask('licence-end')} disabled={session.busy || session.pending === 'licence-end'}>End Sync</button>{/if}</div>
  {/each}
{:else}<p class="empty">No Sync licences.</p>{/if}
{#if session.canWriteLicences}
  {#if session.pending === 'licence-end' && endable}
    <ConfirmRow message={`End the Sync licences granted by hand or kept after a refund for ${accountName(user)}? Unless they also pay for Sync, their devices stop uploading changes but can still download the synced vault. The change is written to the audit log.`} action="End Sync" busy={working} onConfirm={() => page.confirm('sync-licence', 'DELETE')} onCancel={() => page.cancel()} />
  {:else if session.pending === 'licence-grant'}
    <ConfirmRow tone="change" message={`Grant Sesame Sync to ${accountName(user)} by hand? It lasts until the end date, or until someone ends it if you leave the date empty. The change is written to the audit log.`} action="Grant Sync" busy={working} onConfirm={() => page.grantSync()} onCancel={() => page.cancel()}>
      <label class="confirm-field">End date, optional<input type="date" bind:value={page.form.licenceEnd} /></label>
    </ConfirmRow>
  {:else if !manual}
    <div class="action-grid"><button onclick={() => page.ask('licence-grant')} disabled={session.busy}>Grant Sync</button></div>
  {/if}
{/if}
