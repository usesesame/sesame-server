<script lang="ts">
  import { plural } from '../lib/format'
  import { formatCount } from '../lib/labels'
  import { desktopLabel } from '../lib/projectNumbers'
  import ProjectNumbersPanel from '../lib/ProjectNumbers.svelte'
  import OverviewHealth from '../lib/system/OverviewHealth.svelte'
  import type { SessionState } from '../session/session.svelte'
  import { accountFigures, extraFigures, queueLinks, type QueueFilter } from './overviewFigures'
  import type { OverviewState } from './overviewState.svelte'

  const { session, page, onOpenQueue }: { session: SessionState; page: OverviewState; onOpenQueue: (filter: QueueFilter) => void } = $props()

  const queue = $derived(page.overview && session.canViewSupport ? queueLinks(page.overview) : [])
  const figures = $derived(page.overview && session.canUsers ? accountFigures(page.overview, page.numbers) : [])
  const secondary = $derived(page.overview && session.canUsers ? extraFigures(page.overview, page.numbers, session.canViewAdmins) : [])
</script>

{#if queue.length || session.canSystem}
  <div class="operations">
    {#if queue.length}
      <section class="panel queue-summary" aria-labelledby="queue-title">
        <h2 id="queue-title">Support queue</h2>
        <div class="queue-counts">
          {#each queue as link (link.label)}
            <button class:urgent={(link.filter.priority || link.filter.overdue) && link.count > 0}
              aria-label={plural(link.count, link.label.toLowerCase() + ' ticket', link.label.toLowerCase() + ' tickets')}
              onclick={() => onOpenQueue(link.filter)}>
              <strong>{formatCount(link.count)}</strong>{link.label}
            </button>
          {/each}
        </div>
      </section>
    {/if}
    {#if session.canSystem}
      {#key session.turn}
        <OverviewHealth onOpen={() => session.openPage('system')} />
      {/key}
    {/if}
  </div>
{/if}
{#if page.loading}<p role="status" class="empty">Loading totals…</p>{/if}
{#if figures.length || (session.canUsers && page.numbers)}
  <section class="panel activity" aria-labelledby="activity-title">
    <h2 id="activity-title">Account activity</h2>
    <dl class="figures">
      {#each figures as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{figure[1]}</dd></div>{/each}
    </dl>
    {#if page.numbers}<ProjectNumbersPanel numbers={page.numbers} />{/if}
    {#if secondary.length || page.numbers}
      <details class="breakdown">
        <summary>More details</summary>
        <dl>
          {#each secondary as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{figure[1]}</dd></div>{/each}
        </dl>
        {#if page.numbers}
          <div class="project-breakdown">
            {#each [['Desktops by platform', page.numbers.platforms, 'platform'], ['Desktops by app version', page.numbers.versions, 'version']] as const as [title, rows, kind] (title)}
              <div>
                <h3>{title}</h3>
                {#if rows.length === 0}<p class="empty">No linked desktops.</p>{/if}
                {#each rows as row (row.name)}<div class="compact-row"><span>{desktopLabel(row.name, kind)}</span><span>{formatCount(row.count)}</span></div>{/each}
              </div>
            {/each}
          </div>
        {/if}
      </details>
    {/if}
  </section>
{/if}
{#if session.canUsers && page.numbersUnavailable}<p class="message error">Activity history is unavailable.</p>{/if}
