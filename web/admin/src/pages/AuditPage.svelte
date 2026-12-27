<script lang="ts">
  import { date, plural } from '../lib/format'
  import { auditActor } from '../lib/labels'
  import type { SessionState } from '../session/session.svelte'
  import type { AuditState } from './auditState.svelte'

  const { session, page }: { session: SessionState; page: AuditState } = $props()
</script>

<section class="panel audit-filters"><div><label>Action<input placeholder="user.suspend" bind:value={page.action} /></label>{#if session.canAuditAll}<label>Admin ID<input placeholder="Optional" bind:value={page.admin} /></label>{/if}<label>From<input type="datetime-local" bind:value={page.from} /></label><label>To<input type="datetime-local" bind:value={page.to} /></label></div><div class="toolbar"><button class="primary" onclick={() => page.load()}>Apply filters</button>{#if session.canAuditAll}<button onclick={() => page.exportCSV()}>Export CSV</button>{/if}<span>{plural(page.entries.length, 'result', 'results')} on this page</span></div></section><section class="table-panel"><table><thead><tr><th>Time</th><th>Administrator</th><th>Action</th><th>Target</th></tr></thead><tbody>{#each page.entries as entry (entry.id)}<tr><td>{date(entry.createdAt)}</td><td>{auditActor(entry)}</td><td><code>{entry.action}</code></td><td>{entry.targetType} {entry.targetId || ''}</td></tr>{/each}</tbody></table></section>
