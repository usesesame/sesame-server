<script lang="ts">
  import type { SessionState } from '../session/session.svelte'
  import type { PlansState } from './plansState.svelte'

  const { session, page }: { session: SessionState; page: PlansState } = $props()
  const locked = $derived(!session.canEditPlans)
</script>

<div class="form-grid">{#each page.plans as plan (plan.id)}<section class="panel form-card"><h2>{plan.name}</h2><label>Name<input bind:value={plan.name} disabled={locked} /></label><div class="two"><label>Price<input bind:value={plan.price} disabled={locked} /></label><label>Annual price<input bind:value={plan.annualPrice} placeholder="Optional" disabled={locked} /></label></div><label>Billing<select bind:value={plan.billing} disabled={locked}><option value="none">None</option><option value="one_time">One time</option><option value="monthly">Monthly</option><option value="yearly">Yearly</option></select></label><label>Description<textarea bind:value={plan.description} disabled={locked}></textarea></label><label class="check"><input type="checkbox" bind:checked={plan.available} disabled={locked} /> Available</label>{#if session.canEditPlans}<button onclick={() => page.save(plan)}>Save plan</button>{/if}</section>{/each}</div>
