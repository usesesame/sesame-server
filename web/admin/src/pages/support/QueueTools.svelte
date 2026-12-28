<script lang="ts">
  import { plural } from '../../lib/format'
  import { TICKET_CATEGORY_LABELS } from '../../lib/types'
  import type { SessionState } from '../../session/session.svelte'
  import type { SupportState } from './supportState.svelte'

  const { session, page }: { session: SessionState; page: SupportState } = $props()
</script>

<div class="queue-tools">
  <div class="queue-search">
    <input id="ticket-search" type="search" aria-label="Search tickets" placeholder="Search tickets" bind:value={page.filters.query} oninput={() => page.search()} />
    <select aria-label="Filter by status" bind:value={page.filters.status} onchange={() => page.applyFilters()}><option value="">All statuses</option><option value="not_closed">Not closed</option>{#if session.canViewSupport}<option value="overdue">Overdue</option>{/if}<option value="open">Open</option><option value="in_progress">In progress</option><option value="waiting">Waiting</option><option value="closed">Closed</option></select>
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
    <select aria-label="Filter by priority" bind:value={page.filters.priority} onchange={() => page.applyFilters()}><option value="">All priorities</option><option value="urgent">Urgent</option><option value="high">High</option><option value="normal">Normal</option><option value="low">Low</option></select>
    <select aria-label="Filter by category" bind:value={page.filters.category} onchange={() => page.applyFilters()}><option value="">All categories</option>{#each Object.entries(TICKET_CATEGORY_LABELS) as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
    <select aria-label="Filter by assignment" bind:value={page.filters.assigned} onchange={() => page.applyFilters()}><option value="">All assignments</option><option value="unassigned">Unassigned</option><option value={session.me?.id}>Assigned to me</option></select>
    <button class="quiet-button" onclick={() => page.clearFilters()}>Clear filters</button>
  </div>
</div>
