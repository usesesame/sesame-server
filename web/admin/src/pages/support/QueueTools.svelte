<script lang="ts">
  import Choice, { asOptions } from '../../lib/Choice.svelte'
  import { plural } from '../../lib/format'
  import { TICKET_CATEGORY_LABELS } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { SupportState } from './supportState.svelte'

  const { session, page }: { session: SessionState; page: SupportState } = $props()
  const PRIORITIES = asOptions([['', 'All priorities'], ['urgent', 'Urgent'], ['high', 'High'], ['normal', 'Normal'], ['low', 'Low']])
  const CATEGORIES = asOptions([['', 'All categories'], ...Object.entries(TICKET_CATEGORY_LABELS)])
  const statuses = $derived(asOptions([['', 'All statuses'], ['not_closed', 'Not closed'], ...(session.canViewSupport ? [['overdue', 'Overdue'] as [string, string]] : []), ['open', 'Open'], ['in_progress', 'In progress'], ['waiting', 'Waiting'], ['closed', 'Closed']]))
  const assignments = $derived(asOptions([['', 'All assignments'], ['unassigned', 'Unassigned'], ...(session.me ? [[session.me.id, 'Assigned to me'] as [string, string]] : [])]))

  function filter(name: 'status' | 'priority' | 'category' | 'assigned', value: string) {
    page.filters[name] = value
    void page.applyFilters()
  }
</script>

<div class="queue-tools">
  <div class="queue-search">
    <input id="ticket-search" type="search" aria-label="Search tickets" placeholder="Search tickets" bind:value={page.filters.query} oninput={() => page.search()} />
    <Choice label="Filter by status" hideLabel options={statuses} value={page.filters.status} onPick={(value) => filter('status', value)} />
    <button aria-expanded={page.filtersOpen} aria-controls="ticket-filters" onclick={() => { page.filtersOpen = !page.filtersOpen }}>
      <svg width="17" height="17" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="M2 6h4m4 0h8M2 14h8m4 0h4"/><circle cx="8" cy="6" r="2"/><circle cx="12" cy="14" r="2"/></svg>
      Filters{#if page.filterCount} · {page.filterCount}{/if}
    </button>
    {#if page.loading}
      <span>Loading…</span>
    {:else if !page.queueError}
      <span>{plural(page.total, 'ticket', 'tickets')}{#if page.pageCount > 1} · page {page.pageNumber} of {page.pageCount}{/if}</span>
    {/if}
    {#if page.pageCount > 1}<button onclick={() => page.changePage(page.pageNumber - 1)} disabled={page.loading || page.pageNumber <= 1}>Prev</button><button onclick={() => page.changePage(page.pageNumber + 1)} disabled={page.loading || page.pageNumber >= page.pageCount}>Next</button>{/if}
  </div>
  <div id="ticket-filters" hidden={!page.filtersOpen}>
    <Choice label="Filter by priority" hideLabel options={PRIORITIES} value={page.filters.priority} onPick={(value) => filter('priority', value)} />
    <Choice label="Filter by category" hideLabel options={CATEGORIES} value={page.filters.category} onPick={(value) => filter('category', value)} />
    <Choice label="Filter by assignment" hideLabel options={assignments} value={page.filters.assigned} onPick={(value) => filter('assigned', value)} />
    <button class="quiet-button" onclick={() => page.clearFilters()}>Clear filters</button>
  </div>
</div>
