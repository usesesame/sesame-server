<script lang="ts">
  import ConfirmRow from '../lib/ConfirmRow.svelte'
  import { date } from '../lib/format'
  import { REGISTRATION_LABELS, flagCopy, registrationEffect } from '../lib/labels'
  import type { SessionState } from '../session/session.svelte'
  import type { FlagsState } from './flagsState.svelte'

  const { session, page }: { session: SessionState; page: FlagsState } = $props()
</script>

<section class="panel"><p>Changes apply immediately and appear in the audit log.</p>
  {#each page.flags as flag (flag.key)}
    {@const testRegistration = flag.key === 'registration_mode' && page.mailTestRegistration}
    {@const label = testRegistration ? 'Mail test registration' : flagCopy(flag.key).label}
    {@const effect = !testRegistration ? flagCopy(flag.key).effect : flag.value === 'invite'
      ? 'Pausing stops new sign-ups. Existing accounts keep working.'
      : 'Monitoring flags this pause until you resume. Existing accounts keep working.'}
    <div class="setting-row">
      <div><strong>{label}</strong>{#if effect}<small>{effect}</small>{/if}<small>Updated {date(flag.updatedAt)}</small></div>
      {#if flag.key === 'registration_mode'}
        {@const current = testRegistration && flag.value !== 'invite' ? 'closed' : flag.value}
        <select aria-label={`${label} setting`} value={page.staged?.key === flag.key ? page.staged.value : current} onchange={(event) => page.stage(flag, current, event.currentTarget.value)} disabled={!session.canEditFlags || session.confirmBusy}>
          {#if testRegistration}
            <option value="closed">Paused</option>
            <option value="invite">Invitation only</option>
          {:else}
            {#each Object.entries(REGISTRATION_LABELS) as [value, name] (value)}<option {value}>{name}</option>{/each}
          {/if}
        </select>
      {:else}
        <select aria-label={`${flagCopy(flag.key).label} setting`} value={flag.value} onchange={(event) => page.set(flag, event.currentTarget)} disabled={!session.canEditFlags}><option value="false">Off</option><option value="true">On</option></select>
      {/if}
    </div>
    {#if page.staged?.key === flag.key}
      {#if testRegistration}
        {@const pause = page.staged.value === 'closed'}
        <ConfirmRow tone="change" message={pause ? 'Pause registration on Mail test? All unused invitations will stop working until you resume. They will still expire on schedule.' : 'Resume registration on Mail test? Anyone with a valid invitation can sign up again.'}
          action={pause ? 'Pause registration' : 'Resume by invitation'} busy={session.confirmBusy} onConfirm={() => page.applyStaged(flag)} onCancel={() => { page.staged = null }} />
      {:else}
        <ConfirmRow tone="change" message={`Change registration from ${REGISTRATION_LABELS[flag.value] ?? flag.value} to ${REGISTRATION_LABELS[page.staged.value] ?? page.staged.value}? ${registrationEffect(page.staged.value)} The change applies at once and is written to the audit log.`} action="Apply change" busy={session.confirmBusy} onConfirm={() => page.applyStaged(flag)} onCancel={() => { page.staged = null }} />
      {/if}
    {/if}
  {/each}
</section>
