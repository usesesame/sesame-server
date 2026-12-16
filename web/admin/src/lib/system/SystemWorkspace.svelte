<script lang="ts">
  import type { OperationalSnapshot, OperationalStatus, SystemMailConfig } from '../types'
  import { maintenanceAge, healthIssues, outboxCounts, states } from './health'
  import { sentenceCase } from '../labels'

  type Failure = '' | 'unavailable' | 'unauthorized'

  const props: { snapshot: OperationalSnapshot | null; mail?: SystemMailConfig | null; failure: Failure } = $props()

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
    <p>The operational snapshot could not be loaded. Check API readiness, then try again.</p>
  </section>
{:else if !props.snapshot}
  <p class="empty" role="status">Loading system status.</p>
{:else}
  {@const issues = healthIssues(props.snapshot)}
  <p class="system-summary" role="status" data-health={issues.length ? 'attention' : 'ready'}>
    {issues.length ? 'System needs attention.' : 'System is operating normally.'}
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
      <h2>Email queue</h2>
      <span class="system-status" data-health={props.snapshot.emailOutbox.status}>{statusText(props.snapshot.emailOutbox.status)}</span>
      {#if outboxCounts(props.snapshot.emailOutbox)}<p>{outboxCounts(props.snapshot.emailOutbox)}</p>{/if}
      {#if props.mail}<p>Mail sender {props.mail.emailDeliveryConfigured ? 'configured' : 'off'}. Staff notifications {props.mail.supportNotifyEmailConfigured ? 'on' : 'off'}.</p>{/if}
      {#if props.snapshot.emailOutbox.status !== 'ready'}<p class="system-action">Check the email worker and failed deliveries.</p>{/if}
    </section>

    <section class="panel system-panel">
      <h2>Maintenance</h2>
      <span class="system-status" data-health={props.snapshot.maintenance.status}>{statusText(props.snapshot.maintenance.status)}</span>
      {#if props.snapshot.maintenance.lastRunAt}<p>Last ran {maintenanceAge(props.snapshot.maintenance.lastRunAt)}</p>{/if}
      {#if props.snapshot.maintenance.status !== 'ready'}<p class="system-action">Check the latest maintenance job result.</p>{/if}
    </section>
  </div>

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
