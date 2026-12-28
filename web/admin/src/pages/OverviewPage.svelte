<script lang="ts">
  import { plural } from '../lib/format'
  import { formatCount } from '../lib/labels'
  import { liveMailNews } from '../lib/mail/readings'
  import { watchMail } from '../lib/system/health'
  import type { SessionState } from '../session/session.svelte'
  import Growth from './Growth.svelte'
  import { accountStates, desktopLabel, services, ticketNeeds, type QueueFilter, type Service } from './overviewFigures'
  import type { OverviewState } from './overviewState.svelte'

  const { session, page, onOpenQueue }: { session: SessionState; page: OverviewState; onOpenQueue: (filter: QueueFilter) => void } = $props()

  let now = $state(performance.now())
  $effect(() => {
    if (page.health?.mail) return watchMail(page.health.mail, (time) => { now = time }, () => page.checkHealth())
  })

  const snapshot = $derived(page.health ? services(page.health, now, session.projectProfile) : [])
  const mail = $derived(page.mail.known && liveMailNews(page.mail))
  const health = $derived<Service[]>([...snapshot, ...(mail ? [{ name: 'Mail', level: mail[0].level, text: mail[0].text, page: 'mail' as const }] : [])])
  const troubles = $derived(health.filter((service) => service.level !== 'ok'))
  const tickets = $derived(page.overview && session.canViewSupport ? ticketNeeds(page.overview) : [])
  const open = $derived(session.canViewSupport ? page.overview?.openTickets : undefined)
  const known = $derived(!!page.overview && (!session.canSystem || (!!page.health && (page.mail.known || !session.canMail))))
  const states = $derived(page.overview && session.canUsers ? accountStates(page.overview, page.numbers, session.canViewAdmins) : [])
  const desktops = $derived(page.numbers ? [
    { id: 'versions', title: 'Desktop versions', kind: 'version' as const, rows: page.numbers.versions },
    { id: 'systems', title: 'Desktop systems', kind: 'platform' as const, rows: page.numbers.platforms },
  ] : [])
</script>

{#snippet need(title: string, meta: string, level: string, onclick: () => void)}
  <button type="button" {onclick}>
    <i class="state {level}" aria-hidden="true"></i>
    <span><strong>{title}</strong>{#if meta}<small>{meta}</small>{/if}</span>
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m9 5 7 7-7 7" /></svg>
  </button>
{/snippet}

<div class="overview-pair">
  {#if session.canViewSupport || session.canSystem}
    <section class="card needs" aria-labelledby="needs-title">
      <header>
        <h2 id="needs-title">{known && !tickets.length && !troubles.length ? 'Nothing needs you' : 'Needs you'}</h2>
        {#if open !== undefined}<button type="button" class="quiet-button" onclick={() => onOpenQueue({})}>{plural(open, 'open ticket', 'open tickets')}</button>{/if}
      </header>
      {#each tickets as item (item.title)}{@render need(item.title, '', item.level, () => onOpenQueue(item.filter))}{/each}
      {#each troubles as item (item.name)}{@render need(item.name, item.text, item.level, () => { void session.openPage(item.page ?? 'system') })}{/each}
      {#if page.loading && !tickets.length}<p role="status" class="empty">Loading…</p>{/if}
    </section>
  {/if}
  {#if session.canSystem}
    <section class="card services" aria-labelledby="health-title">
      <header>
        <h2 id="health-title">Health</h2>
        <button type="button" class="quiet-button" onclick={() => session.openPage('system')}>View system</button>
      </header>
      {#if page.health}
        <dl>
          {#each health as service (service.name)}
            <div>
              <dt>{service.name}</dt>
              <dd class={service.level}>
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.200" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={service.level === 'ok' ? 'm5 12.500 4.500 4.500L19 7.500' : 'M12 4 3 19.500h18zM12 10v4.500M12 17v.1'} /></svg>{service.text}
              </dd>
            </div>
          {/each}
        </dl>
      {:else if page.healthFailed}
        <div class="health-failed"><span role="alert">Health could not be checked.</span><button type="button" onclick={() => page.checkHealth()}>Try again</button></div>
      {:else}
        <p role="status" class="empty">Checking…</p>
      {/if}
    </section>
  {/if}
</div>

{#if session.canUsers && page.numbers}<Growth numbers={page.numbers} />{/if}
{#if session.canUsers && page.numbersUnavailable}<p class="message error">Charts could not be loaded.</p>{/if}

{#if states.length || desktops.length}
  <div class="overview-three">
    {#if states.length}
      <section class="card" aria-labelledby="states-title">
        <h2 id="states-title">Account details</h2>
        <dl>{#each states as [label, value] (label)}<div><dt>{label}</dt><dd>{value}</dd></div>{/each}</dl>
      </section>
    {/if}
    {#each desktops as group (group.id)}
      {@const most = Math.max(1, ...group.rows.map((row) => row.count))}
      <section class="card" aria-labelledby="{group.id}-title">
        <h2 id="{group.id}-title">{group.title}</h2>
        {#if group.rows.length}
          <ul class="share-bars">
            {#each group.rows as row (row.name)}<li><span>{desktopLabel(row.name, group.kind)}</span><i style:width="{(row.count / most) * 100}%"></i><b>{formatCount(row.count)}</b></li>{/each}
          </ul>
        {:else}<p class="empty">No linked desktops</p>{/if}
      </section>
    {/each}
  </div>
{/if}
