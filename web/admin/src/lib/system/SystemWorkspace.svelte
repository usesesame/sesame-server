<script lang="ts">
  import type { OperationalSnapshot, OperationalStatus, SystemMailConfig } from '../types'
  import { maintenanceAge, healthIssues, accountEmail, states, mailRows, recoveryRows, domainIssues, storageSummary, staleMail, watchMail } from './health'
  import MailRetry from './MailRetry.svelte'
  import { sentenceCase } from '../labels'

  type Failure = '' | 'unavailable' | 'unauthorized'

  const props: { snapshot: OperationalSnapshot | null; mail?: SystemMailConfig | null; failure: Failure; onRefresh?: () => Promise<void> } = $props()

  let now = $state(performance.now())
  let lastSample = $state<string>()
  const report = $derived(props.failure ? undefined : props.snapshot?.mail)
  const checked = $derived(report?.sampledAt ?? lastSample)

  $effect(() => {
    if (props.failure === 'unauthorized') lastSample = undefined
    if (!report) return
    if (report.sampledAt) lastSample = report.sampledAt
    return watchMail(report, time => { now = time }, props.onRefresh)
  })

  function statusText(status: OperationalStatus) {
    return sentenceCase(status)
  }
</script>

{#if props.failure === 'unauthorized'}
  <section class="panel system-message" role="alert">
    <h2>System access changed</h2>
    <p>Your session no longer has permission to view operational status. Sign in again or ask an administrator to review your role.</p>
  </section>
{:else if props.failure === 'unavailable'}
  <section class="panel system-message" role="alert">
    <h2>System status is unavailable</h2>
    <p>Check API readiness, then try again.</p>
    {#if props.onRefresh}<button onclick={props.onRefresh}>Retry</button>{/if}
  </section>
{:else if !props.snapshot}
  <p class="empty" role="status">Loading system status.</p>
{:else}
  {@const outbox = accountEmail(props.snapshot, now)}
  {@const disabled = props.mail?.emailDeliveryConfigured === false}
  {@const needsAttention = props.mail === null || healthIssues(props.snapshot, now).length > 0}
  <p class="system-summary" role="status" data-health={needsAttention ? 'attention' : 'ready'}>
    {needsAttention ? 'System needs attention.' : 'System is operating normally.'}
  </p>

  <div class="system-grid">
    <section class="panel system-panel">
      <h2>Service identity</h2>
      <dl>
        <div><dt>Version</dt><dd>{props.snapshot.version.version || 'Unavailable'}</dd></div>
        <div><dt>Commit</dt><dd><code>{props.snapshot.version.commit || 'Unavailable'}</code></dd></div>
      </dl>
    </section>

    <section class="panel system-panel">
      <h2>Account email</h2>
      {#if disabled}
        <span class="system-status">Sender off</span>
      {:else}
        <span class="system-status" data-health={outbox.status}>{statusText(outbox.status)}</span>
      {/if}
      {#if outbox.counts}<p>{outbox.counts}</p>{/if}
      {#if props.mail}
        <p>Staff notifications {!disabled && props.mail.supportNotifyEmailConfigured ? 'on' : 'off'}.</p>
      {:else if props.mail === null}
        <p class="system-action">Sender settings are unavailable.</p>
      {/if}
      {#if outbox.status === 'degraded'}
        <p class="system-action">Check the email worker and failed deliveries.</p>
      {:else if outbox.monitorMissing}
        <p class="system-action">The account email monitor is unavailable.</p>
      {/if}
      {#if props.snapshot.emailOutbox.status === 'unavailable'}
        <p class="system-action">Account email counts are unavailable.</p>
      {/if}
    </section>

    <section class="panel system-panel">
      <h2>Maintenance</h2>
      <span class="system-status" data-health={props.snapshot.maintenance.status}>{statusText(props.snapshot.maintenance.status)}</span>
      {#if props.snapshot.maintenance.lastRunAt}<p>Last ran {maintenanceAge(props.snapshot.maintenance.lastRunAt)}</p>{/if}
      {#if props.snapshot.maintenance.status !== 'ready'}<p class="system-action">Check the latest maintenance job result.</p>{/if}
    </section>
  </div>
{/if}

{#if props.failure !== 'unauthorized' && (report || lastSample)}
  <section class="panel system-panel mail-health" aria-labelledby="mail-title">
    <div class="section-head">
      <h2 id="mail-title">Sesame Mail · Test</h2>
      {#if checked}
        <time datetime={checked}>Checked {new Date(checked).toLocaleString()}</time>
      {/if}
    </div>
    <MailRetry sampledAt={checked ?? ''} validUntil={report?.expiresAt ?? 0} available={!!report?.sampledAt && !staleMail(report, now)
      && report.retryAvailable === true && report.queued === 1 && report.checks?.mailboxDelivery === 'ready'} />
    {#if !report || staleMail(report, now) || (!report.sampledAt && lastSample)}
      <p class="system-action">Mail status is stale. Check the monitor on the test host.</p>
    {:else if !report.checks || !report.sampledAt}
      <p class="system-action">Mail status is unavailable.</p>
    {:else}
      {#each mailRows(report) as row (row.label)}
        <div class="system-row" data-health={row.status}>
          <div><strong>{row.label}</strong>{#if row.detail}<small>{row.detail}</small>{/if}</div>
          <span class="system-status">{statusText(row.status)}</span>
          {#if row.status !== 'ready'}<p>{row.action}</p>{/if}
        </div>
      {/each}
      {#each recoveryRows(report) as row (row.label)}
        <div class="system-row" data-health={row.status}>
          <div><strong>{row.label}</strong>{#if row.detail}<small>{row.detail}</small>{/if}</div>
          <span class="system-status">{row.result}</span>
        </div>
      {/each}
      {#if report.domains}
        {@const status = report.checks.domains ?? 'unavailable'}
        <div class="system-row" data-health={status}>
          <div>
            <strong>{report.domains.name}</strong>
            <small>{report.domains.relay === 'disabled' ? 'External delivery off' : report.domains.relay === 'unexpected' ? 'Unexpected external relay' : 'External delivery unknown'}</small>
          </div>
          <span class="system-status">{statusText(status)}</span>
          {#each domainIssues(report.domains) as issue (issue)}
            <small class="domain-issue">{issue}</small>
          {/each}
        </div>
      {/if}
      <div class="system-row">
        <div><strong>Account storage</strong><small>{storageSummary(report.accountStorage)}</small></div>
      </div>
      <p class="mail-unmeasured">The directory hook is unmeasured.</p>
    {/if}
  </section>
{/if}

{#if !props.failure && props.snapshot}
  <section class="panel system-panel">
    <h2>Dependencies</h2>
    {#each states(props.snapshot) as state (state.label)}
      <div class="system-row" data-health={state.status}>
        <div><strong>{state.label}</strong><small>{state.detail}</small></div>
        <span class="system-status">{statusText(state.status)}</span>
        {#if state.status !== 'ready'}<p>{state.action}</p>{/if}
      </div>
    {/each}
  </section>
{/if}
