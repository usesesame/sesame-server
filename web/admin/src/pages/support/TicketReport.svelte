<script lang="ts">
  import { reportAccountMismatch, reportCodeCounts, reportEventsNewestFirst, reportPlatform, reportTieSentence } from '../../lib/diagnostics'
  import { date } from '../../lib/format'
  import { formatCount, sentenceCase } from '../../lib/labels'
  import type { DiagnosticsReport, TicketDetail } from '../../lib/types'

  const { ticket, report, failed, readable }: { ticket: TicketDetail; report: DiagnosticsReport | null; failed: boolean; readable: boolean } = $props()

  function eventTime(seconds: number) {
    return date(new Date(seconds * 1000).toISOString())
  }
</script>

<section class="ticket-report" aria-labelledby="ticket-report-title">
  <h3 id="ticket-report-title">Diagnostics report</h3>
  {#if !readable}
    <p class="empty">A diagnostics report is linked, and your role cannot open it.</p>
  {:else if failed}
    <p class="empty">The diagnostics report could not be loaded.</p>
  {:else if report}
    <p class="report-tie">{reportTieSentence(report)}</p>
    {#if reportAccountMismatch(ticket, report)}<p class="message error">{reportAccountMismatch(ticket, report)}</p>{/if}
    <details>
      <summary>Report details</summary>
      <dl aria-label="Report details">
        <div><dt>Report code</dt><dd><code>{report.reportCode}</code></dd></div>
        <div><dt>App version</dt><dd>{report.appVersion}</dd></div>
        <div><dt>Platform</dt><dd>{reportPlatform(report)}</dd></div>
        {#if report.syncState}<div><dt>Sync state</dt><dd>{sentenceCase(report.syncState)}</dd></div>{/if}
        {#if report.droppedLines > 0}<div><dt>Log lines left out</dt><dd>{formatCount(report.droppedLines)}</dd></div>{/if}
        <div><dt>Sent</dt><dd>{date(report.createdAt)}</dd></div>
        <div><dt>Deleted after</dt><dd>{date(report.expiresAt)}</dd></div>
      </dl>
      {#if report.events.length === 0}
        <p class="empty">The report holds no events.</p>
      {:else}
        <h4 id="ticket-report-counts">Events by code</h4>
        <ul class="report-counts" aria-labelledby="ticket-report-counts">
          {#each reportCodeCounts(report.events) as [code, count] (code)}<li><code>{code}</code> <span>{formatCount(count)}</span></li>{/each}
        </ul>
        <h4 id="ticket-report-events">Events, newest first</h4>
        <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
        <ol class="report-events" aria-labelledby="ticket-report-events" tabindex="0">
          {#each reportEventsNewestFirst(report.events) as event, index (index)}
            <li data-level={event.level}><strong>{event.code}</strong><small><span>{event.operation}</span> · <span>{sentenceCase(event.level)}</span> · <span>{eventTime(event.timestamp)}</span> · <span>Session {event.session}</span>{#if event.crashSite}<span class="crash-site">Crash site {event.crashSite}</span>{/if}</small></li>
          {/each}
        </ol>
      {/if}
    </details>
  {/if}
</section>
