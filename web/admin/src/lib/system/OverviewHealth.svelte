<script lang="ts">
  import { onMount } from 'svelte'
  import { request } from '../api'
  import { sentenceCase } from '../labels'
  import type { OperationalSnapshot } from '../types'
  import { maintenanceAge, healthIssues, accountEmail, watchMail } from './health'

  const { onOpen }: { onOpen: () => void } = $props()
  let snapshot = $state<OperationalSnapshot | null>(null)
  let loading = $state(true)
  let now = $state(Date.now())
  const issues = $derived(snapshot ? healthIssues(snapshot, now).map(check => check.label + ' · ' + sentenceCase(check.status)) : [])

  $effect(() => {
    if (snapshot?.mail) return watchMail(time => { now = time }, load)
  })

  async function load() {
    loading = !snapshot
    try {
      const result = await request<OperationalSnapshot>('/v1/admin/system/health')
      snapshot = result
    } catch {
      snapshot = null
    } finally {
      loading = false
    }
  }

  onMount(() => { void load() })
</script>

<section class="panel health" aria-labelledby="health-title">
  <div class="section-head">
    <h2 id="health-title">Service health</h2>
    <button class="quiet-button" onclick={onOpen}>View system</button>
  </div>
  {#if loading}
    <p role="status">Checking services…</p>
  {:else if snapshot}
    {#if issues.length}
      <ul class="health-issues" role="status">
        {#each issues as issue (issue)}<li>{issue}</li>{/each}
      </ul>
    {:else}
      <p class="healthy" role="status">All systems ready</p>
    {/if}
    {@const outbox = accountEmail(snapshot, now)}
    <div class="health-meta">
      {#if outbox.counts}<span>Account email · {outbox.counts}</span>{/if}
      {#if snapshot.maintenance.lastRunAt}<span>Maintenance {maintenanceAge(snapshot.maintenance.lastRunAt)}</span>{/if}
    </div>
  {:else}
    <div class="section-head">
      <span role="alert">Health check unavailable.</span>
      <button onclick={load}>Retry</button>
    </div>
  {/if}
</section>
