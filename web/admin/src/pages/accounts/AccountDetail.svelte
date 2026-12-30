<script lang="ts">
  import BillingFacts from '../../lib/BillingFacts.svelte'
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import { date, lastSeen } from '../../lib/format'
  import { SUSPEND_REASON_LABELS, accountName, outboundState } from '../../lib/labels'
  import { RECHECK, endsOf, limitIsOver, wakeAtNextEnd, withoutLimit } from '../../lib/mail/ending'
  import { sendingUse } from '../../lib/mail/limits'
  import type { User } from '../../lib/types'
  import { REASON_WITHHELD, extensionCount, withheldEnd } from '../../lib/withheld'
  import type { SessionState } from '../../session/session.svelte'
  import AccountActions from './AccountActions.svelte'
  import type { AccountsState } from './accountsState.svelte'
  import Refund from './Refund.svelte'
  import SyncLicences from './SyncLicences.svelte'

  const { session, page, user: loaded }: { session: SessionState; page: AccountsState; user: User } = $props()

  let now = $state(Date.now())
  const checkingLimit = $derived(limitIsOver(loaded, Math.max(now, Date.now())))
  const user = $derived(checkingLimit ? withoutLimit(loaded) : loaded)
  $effect(() => wakeAtNextEnd(endsOf(loaded), now, (time) => {
    now = time
    void page.recheck(time)
  }, RECHECK))
</script>

<aside class="detail"><div class="detail-head"><h2>{accountName(user)}</h2><button aria-label="Close details" onclick={() => page.closeDetails()}><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18" /></svg></button></div><dl><div><dt>Created</dt><dd>{date(user.createdAt)}</dd></div>{#if user.username}<div><dt>Username</dt><dd>{user.username}</dd></div><div><dt>Recovery email</dt><dd>{user.email ? `${user.email}${user.emailVerified ? '' : ', not confirmed'}` : 'None'}</dd></div>{:else}<div><dt>Email</dt><dd>{user.emailVerified ? 'Verified' : 'Not verified'}</dd></div>{/if}</dl>
  {#if user.betaAccess && !user.ready}<p class="message error">Beta is granted but inactive until this email address is verified. Downloads and desktop linking remain blocked.</p>{/if}
  {#if session.canEditUsers}<AccountActions {session} {page} {user} now={Math.max(now, Date.now())} />{/if}
  {#if withheldEnd(user, 'suspend')}<div class="compact-row"><div><strong>Suspended</strong><small>{SUSPEND_REASON_LABELS[REASON_WITHHELD]}</small><small>Started {date(user.suspendedAt ?? '')}</small><small>Ends {date(withheldEnd(user, 'suspend'))}</small><small>{extensionCount(user.suspensionExtensions)}</small></div></div>{/if}
  {#if user.mailbox}<div class="compact-row"><div><strong>Mail</strong><small>{user.mailbox.address}</small><small>{outboundState(user.mailbox.outboundEnabled, user.mailbox.outboundPausedReason)}</small>{#if checkingLimit}<small role="status">Checking the sending limit…</small>{:else if user.mailbox.sending}{@const sending = user.mailbox.sending}<small>{sendingUse(sending)}</small>{#if sending.endsAt}<small>Own limit until {date(sending.endsAt)}, usually {sending.usual.hour} an hour and {sending.usual.day} a day</small>{/if}{/if}{#if withheldEnd(user, 'mail-outbound')}<small>Started {date(user.mailbox.outboundPausedAt ?? '')}</small><small>Ends {date(withheldEnd(user, 'mail-outbound'))}</small><small>{extensionCount(user.mailbox.outboundPauseExtensions)}</small>{/if}</div></div>{/if}
  {#if session.canOwnerRelease}<div class="compact-row owner-release"><div><strong>Owner update ring</strong><small>Grants this verified beta account owner-channel updates as well as beta updates. It does not publish a release.</small></div><button onclick={() => page.publishToOwnerDevices()}>Add to owner update ring</button></div>{/if}
  <SyncLicences {session} {page} {user} />
  {#if session.showsBilling}<BillingFacts accountId={user.id} refresh={page.billingRefresh} />{/if}
  {#if session.canWriteLicences && session.showsBilling}
    <Refund {session} {page} {user} />
  {/if}
  <h3>Website sessions</h3>{#if user.sessions?.length}{#each user.sessions as visit (visit.id)}<div class="compact-row"><div><strong>{visit.label}</strong><small>{lastSeen(visit.lastSeenAt)}</small></div></div>{/each}{:else}<p class="empty">No active sessions.</p>{/if}
  <h3>Connected devices</h3>{#if user.devices?.length}{#each user.devices as device (device.id)}<div class="compact-row"><div><strong>{device.name}</strong><small>{date(device.connectedAt)}</small></div>{#if session.canEditUsers}<button class="danger" onclick={() => page.ask(`user-device:${device.id}`)} disabled={session.busy || session.pending === `user-device:${device.id}`}>Revoke</button>{/if}</div>
    {#if session.pending === `user-device:${device.id}`}
      <ConfirmRow message={`Revoke ${device.name}? The desktop is disconnected from this account and has to be linked again.`} action="Revoke device" busy={session.confirmBusy || session.busy} onConfirm={() => page.confirm(`devices/${device.id}`, 'DELETE')} onCancel={() => page.cancel()} />
    {/if}
  {/each}{:else}<p class="empty">No connected devices.</p>{/if}
</aside>
