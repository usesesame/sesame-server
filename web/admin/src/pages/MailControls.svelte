<script lang="ts">
  import { untrack } from 'svelte'
  import Choice from '../lib/Choice.svelte'
  import ConfirmRow from '../lib/ConfirmRow.svelte'
  import { PAUSE_LENGTHS, heldBackState } from '../lib/mail/limits'
  import { moment } from '../lib/mail/readings'
  import type { SessionState } from '../session/session.svelte'
  import type { MailState } from './mailState.svelte'

  const { session, page, onOpenAccount }: { session: SessionState; page: MailState; onOpenAccount: (id: string) => void } = $props()

  const LENGTHS = PAUSE_LENGTHS.map(({ hours, name }) => ({ value: hours, label: name }))
  const pause = $derived(page.live.report?.outgoingPause)
  const people = $derived(page.held?.people)
  const invitation = $derived(session.canControlMail ? ' Find a person to pause or limit their mail.' : '')
  const asking = $derived(session.pending === 'mail-pause' || session.pending === 'mail-resume')
  const started = $derived(pause?.startedAt)
  let askedAbout: string | undefined
  $effect(() => {
    if (started === askedAbout) return
    askedAbout = started
    if (untrack(() => asking)) session.pending = ''
  })
</script>

{#if pause !== undefined}
  <section class="overview-section" aria-labelledby="mail-sending">
    <header class="overview-head"><h2 id="mail-sending">Sending</h2></header>
    <div class="overview-pair mail-controls">
      <section class="card" aria-labelledby="mail-outside">
        <h3 id="mail-outside">Mail to outside addresses</h3>
        {#if page.live.failed}
          <div class="health-failed"><span role="alert">Could not be checked.</span><button type="button" onclick={page.live.check}>Try again</button></div>
        {:else if page.live.changing}
          <p class="mail-outside-state" role="status">Checking…</p>
        {:else}
          <p class="mail-outside-state"><i class="state {pause ? 'warn' : ''}" aria-hidden="true"></i>{pause ? `Paused for everyone until ${moment(pause.endsAt)}` : 'Goes out as usual'}</p>
          {#if session.canControlMail}
            {#if session.pending === 'mail-pause'}
              <ConfirmRow message="New mail to outside addresses is refused, and people are told to try later. Mail between Sesame addresses and incoming mail still work. Mail that is already on its way still goes out." action={pause ? 'Change end' : 'Pause for everyone'} busy={session.confirmBusy} onConfirm={() => page.pause()} onCancel={() => { session.pending = '' }}>
                <Choice label="Ends by itself after" options={LENGTHS} value={page.hours} onPick={(value) => { page.hours = value }} />
              </ConfirmRow>
            {:else if session.pending === 'mail-resume'}
              <ConfirmRow tone="change" message="Let everyone send to outside addresses again?" action="Resume now" busy={session.confirmBusy} onConfirm={() => page.resume()} onCancel={() => { session.pending = '' }} />
            {/if}
            {#if !asking}
              <div class="confirm-actions">
                {#if pause}<button type="button" onclick={() => page.ask('mail-resume')}>Resume now</button><button type="button" class="quiet-button" onclick={() => page.ask('mail-pause')}>Change end</button>
                {:else}<button type="button" onclick={() => page.ask('mail-pause')}>Pause for everyone</button>{/if}
              </div>
            {/if}
          {/if}
        {/if}
      </section>
      {#if session.canUsers}
        <section class="card needs" aria-labelledby="mail-held">
          <header>
            <h3 id="mail-held">Paused or limited people</h3>
            <button type="button" class="quiet-button" onclick={() => session.openPage('users')}>Find a person</button>
          </header>
          {#if people}
            {#each people as person (person.accountId)}
              <button type="button" onclick={() => onOpenAccount(person.accountId)}>
                <i class="state {person.paused ? 'warn' : ''}" aria-hidden="true"></i>
                <span><strong>{person.username || person.email || person.accountId}</strong><small>{heldBackState(person)}</small></span>
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m9 5 7 7-7 7" /></svg>
              </button>
            {:else}
              <p class="empty">Nobody right now.{invitation}</p>
            {/each}
            {#if page.held?.next}<div class="confirm-actions"><button type="button" class="quiet-button" onclick={page.loadMoreHeld} disabled={page.heldLoading}>Show more</button></div>{/if}
          {:else if page.heldFailed}
            <div class="health-failed"><span role="alert">The list could not be loaded.</span><button type="button" onclick={page.loadHeld}>Try again</button></div>
          {:else}
            <p role="status" class="empty">Loading…</p>
          {/if}
        </section>
      {/if}
    </div>
  </section>
{/if}
