<script lang="ts">
  import ConfirmRow from '../../lib/ConfirmRow.svelte'
  import EndField from '../../lib/EndField.svelte'
  import { date } from '../../lib/format'
  import { OUTBOUND_PAUSE_REASON_LABELS, STATEMENT_SOURCE_LABELS, SUSPEND_REASON_LABELS, WARNING_REASON_LABELS, accountHasMail, accountName, outboundState, statementDelivery } from '../../lib/labels'
  import type { User } from '../../lib/types'
  import { EXTEND_LIMIT, FIRST_LIMIT, REASON_WITHHELD, choosableReasons, endInRange, withheldEnd, type Measure } from '../../lib/withheld'
  import type { SessionState } from '../../session/session.svelte'
  import type { AccountsState } from './accountsState.svelte'
  import LimitForm from './LimitForm.svelte'

  const { session, page, user }: { session: SessionState; page: AccountsState; user: User } = $props()

  const working = $derived(session.confirmBusy || session.busy)
  const restrictionReady = $derived(page.form.reason !== '' && (page.form.reason !== REASON_WITHHELD || endInRange(page.form.restrictionEnd, FIRST_LIMIT)))

  function mayLift(measure: Measure) {
    return session.isSuper || !withheldEnd(user, measure)
  }
</script>

{#snippet restrictionFields(reasons: Record<string, string>)}
  <label class="confirm-field">Reason<select bind:value={page.form.reason}><option value="" disabled>Choose a reason</option>{#each choosableReasons(reasons, session.me?.role ?? '') as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
  {#if page.form.reason === REASON_WITHHELD}
    <EndField bind:value={page.form.restrictionEnd} limit={FIRST_LIMIT} hint="At most 48 hours from now." />
  {:else if page.form.reason && page.form.reason !== 'person_asked'}
    <label class="confirm-field">How this was found<select bind:value={page.form.source}>{#each Object.entries(STATEMENT_SOURCE_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
    <label class="confirm-field">Facts for the statement, optional<textarea bind:value={page.form.details} maxlength="1500" rows="3" placeholder="Optional facts included in the statement of reasons."></textarea></label>
  {/if}
{/snippet}

<div class="action-grid"><button onclick={() => page.change('beta', user.betaAccess ? 'DELETE' : 'POST')} disabled={session.busy}>{user.betaAccess ? 'Revoke beta' : 'Grant beta'}</button><button onclick={() => page.ask('user-sessions')} disabled={session.busy || session.pending === 'user-sessions'}>Revoke sessions</button><button onclick={() => page.ask('user-warn')} disabled={session.busy || session.pending === 'user-warn'}>Warn</button>{#if user.mailbox}{#if user.mailbox.outboundEnabled}<button onclick={() => page.ask('user-pause-mail')} disabled={session.busy || session.pending === 'user-pause-mail'}>Pause outgoing mail</button>{:else if mayLift('mail-outbound')}<button onclick={() => page.ask('user-resume-mail')} disabled={session.busy || session.pending === 'user-resume-mail'}>Resume outgoing mail</button>{#if withheldEnd(user, 'mail-outbound')}<button onclick={() => page.ask('extend-mail-outbound')} disabled={session.busy || session.pending === 'extend-mail-outbound'}>Extend mail pause</button>{/if}{/if}{#if session.canControlMail && user.mailbox.sending}{@const sending = user.mailbox.sending}<button onclick={() => page.askLimit(sending.limit)} disabled={session.busy || session.pending === 'user-limit-mail'}>Change sending limit</button>{#if sending.endsAt}<button onclick={() => page.ask('user-usual-limit')} disabled={session.busy || session.pending === 'user-usual-limit'}>Use usual limit</button>{/if}{/if}{/if}{#if mayLift('suspend')}<button onclick={() => user.suspendedAt ? page.change('suspend', 'DELETE') : page.ask('user-suspend')} disabled={session.busy || session.pending === 'user-suspend'}>{user.suspendedAt ? 'Unsuspend' : 'Suspend'}</button>{#if withheldEnd(user, 'suspend')}<button onclick={() => page.ask('extend-suspend')} disabled={session.busy || session.pending === 'extend-suspend'}>Extend suspension</button>{/if}{/if}{#if session.isSuper}<button class="danger" onclick={() => page.ask('user-delete')} disabled={session.busy || session.pending === 'user-delete'}>Delete account</button>{/if}</div>
{#if session.pending === 'user-sessions'}
  <ConfirmRow message={`Sign ${accountName(user)} out of every website session? They can sign in again.`} action="Revoke all sessions" busy={working} onConfirm={() => page.confirm('sessions', 'DELETE')} onCancel={() => page.cancel()} />
{:else if session.pending === 'user-suspend'}
  <ConfirmRow message={`Suspend ${accountName(user)}? ${page.form.reason === REASON_WITHHELD ? 'Every website session ends now. The person will be told, and it ends by itself.' : `Every website session ends now, and the account stays suspended until someone unsuspends it. ${statementDelivery(user, 'suspend')}`}`} action="Suspend account" busy={working} ready={restrictionReady} onConfirm={() => page.restrict('suspend')} onCancel={() => page.cancel()}>
    {@render restrictionFields(SUSPEND_REASON_LABELS)}
  </ConfirmRow>
{:else if session.pending === 'user-warn'}
  <ConfirmRow message={`${accountHasMail(user) ? 'Email' : 'Send'} ${accountName(user)} a warning${accountHasMail(user) ? '' : ' in the portal'}? It names the reason and says outgoing mail or the account can be stopped next.`} action="Send warning" busy={working} ready={page.form.warnReason !== ''} onConfirm={() => page.confirm('warn', 'POST', { reason: page.form.warnReason })} onCancel={() => page.cancel()}>
    <label class="confirm-field">Reason, shown in the warning<select bind:value={page.form.warnReason}><option value="" disabled>Choose a reason</option>{#each Object.entries(WARNING_REASON_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select></label>
  </ConfirmRow>
{:else if session.pending === 'user-pause-mail'}
  <ConfirmRow message={`Pause outgoing mail for ${user.mailbox?.address ?? accountName(user)}? Mail to them still arrives. ${page.form.reason === REASON_WITHHELD ? 'The person will be told, and it ends by itself.' : statementDelivery(user, 'pause')}`} action="Pause outgoing mail" busy={working} ready={restrictionReady} onConfirm={() => page.restrict('mail-outbound')} onCancel={() => page.cancel()}>
    {@render restrictionFields(OUTBOUND_PAUSE_REASON_LABELS)}
  </ConfirmRow>
{:else if session.pending === 'user-limit-mail' && user.mailbox?.sending}
  <LimitForm {page} {user} sending={user.mailbox.sending} busy={working} />
{:else if session.pending === 'user-usual-limit' && user.mailbox?.sending}
  <ConfirmRow tone="change" message={`Return ${accountName(user)} to the usual limit of ${user.mailbox.sending.usual.hour} people an hour and ${user.mailbox.sending.usual.day} a day? They will be told.`} action="Use usual limit" busy={working} onConfirm={() => page.confirm('mail-limit', 'DELETE')} onCancel={() => page.cancel()} />
{:else if session.pending === 'user-resume-mail'}
  <ConfirmRow tone="change" message={`${outboundState(false, user.mailbox?.outboundPausedReason ?? '')}. Resume outgoing mail for ${user.mailbox?.address ?? accountName(user)}?`} action="Resume outgoing mail" busy={working} onConfirm={() => page.confirm('mail-outbound', 'DELETE')} onCancel={() => page.cancel()} />
{:else if session.pending === 'extend-suspend' || session.pending === 'extend-mail-outbound'}
  {@const measure = session.pending === 'extend-suspend' ? 'suspend' : 'mail-outbound'}
  {@const end = withheldEnd(user, measure)}
  <ConfirmRow message={`Extend the ${measure === 'suspend' ? 'suspension of' : 'mail pause for'} ${accountName(user)}? It now ends ${date(end)}. The person will be told the new end.`} action={measure === 'suspend' ? 'Extend suspension' : 'Extend mail pause'} busy={working} ready={endInRange(page.form.restrictionEnd, EXTEND_LIMIT, end)} onConfirm={() => page.extend(measure)} onCancel={() => page.cancel()}>
    <EndField bind:value={page.form.restrictionEnd} limit={EXTEND_LIMIT} hint="Later than the current end, at most 30 days from now." />
  </ConfirmRow>
{:else if session.pending === 'user-delete'}
  <ConfirmRow message={`Delete ${accountName(user)} permanently? This removes the account and cannot be undone.`} action="Delete permanently" busy={working} onConfirm={() => page.remove()} onCancel={() => page.cancel()} />
{/if}
