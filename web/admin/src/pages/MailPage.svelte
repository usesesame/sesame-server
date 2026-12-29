<script lang="ts">
  import Chart from '../lib/charts/Chart.svelte'
  import { DAY, HOUR } from '../lib/charts/points'
  import Range from '../lib/charts/Range.svelte'
  import { formatCount } from '../lib/labels'
  import { DISK_ALERT_FREE_SHARE, OVERDUE_LIMIT_MINUTES, byteScale, duration, hourlyPoints, mailFacts, peaks } from '../lib/mail/readings'
  import type { MailHour } from '../lib/types'
  import type { SessionState } from '../session/session.svelte'
  import MailControls from './MailControls.svelte'
  import type { MailState } from './mailState.svelte'

  const { session, page, onOpenAccount }: { session: SessionState; page: MailState; onOpenAccount: (id: string) => void } = $props()
  const live = $derived(page.live)

  const periods = [{ id: 24, name: '24 hours' }, { id: 168, name: '7 days' }, { id: 720, name: '30 days' }]
  let hours = $state(24)
  let cursor = $state<number | null>(null)
  const onPoint = (at: number | null) => { cursor = at }

  const report = $derived(live.report?.configured ? live.report : null)
  const current = $derived(live.failed ? null : report?.current ?? null)
  const facts = $derived(report ? mailFacts(current, live.failed ? null : report.deletions) : [])
  const now = $derived(report && Date.now())
  const line = $derived((pick: (hour: MailHour) => number | undefined) => hourlyPoints(report?.hours ?? [], hours, now ?? 0, pick))
  const over = (pick: (hour: MailHour) => number | undefined) => Math.max(0, ...(report?.hours ?? []).map((hour) => pick(hour) ?? 0))
  const scaled = (value: number | undefined, size: number) => value === undefined ? undefined : value / size

  const late = $derived(line((hour) => scaled(hour.overdueSecondsPeak, 60)))
  const grain = $derived({ 24: HOUR, 168: 6 * HOUR }[hours] ?? DAY)
  const waiting = $derived(peaks(line((hour) => hour.queuedPeak), grain))
  const storage = $derived(byteScale(over((hour) => hour.mailboxBytes)))
  const stored = $derived(line((hour) => scaled(hour.mailboxBytes, storage.size)))
  const disk = $derived(byteScale(Math.max(current?.diskTotalBytes ?? 0, over((hour) => hour.diskFreeBytesMin))))
  const free = $derived(line((hour) => scaled(hour.diskFreeBytesMin, disk.size)))
  const total = $derived(current?.diskTotalBytes)
  const freeNow = $derived(total !== undefined && current?.diskUsedBytes !== undefined ? total - current.diskUsedBytes : undefined)
  const from = $derived(late[0].t)

  const minutes = (value: number) => value ? duration(value * 60) : 'None'
  const shown = (value: number | undefined, text: (value: number) => string) => value === undefined ? 'No data' : text(value)
</script>

{#if report}
  <dl class="mail-facts">
    {#each facts as fact (fact.name)}<div class="card"><dt>{fact.name}</dt><dd class={fact.level} class:missing={fact.value === 'No data'}>{fact.value}{#if fact.note}<small>{fact.note}</small>{/if}</dd></div>{/each}
  </dl>
  <MailControls {session} {page} {onOpenAccount} />
  <section class="overview-section" aria-labelledby="mail-activity">
    <header class="overview-head">
      <h2 id="mail-activity">Activity</h2>
      <Range options={periods} value={hours} label="Period" onPick={(id) => { hours = id }} />
    </header>
    <div class="overview-pair">
      <Chart title="Longest delay" kind="line" points={late} {from} step={HOUR} headline={shown(current?.overdueSeconds, (value) => minutes(value / 60))} note={current?.overdueSeconds === undefined ? '' : 'now'} unit={minutes} limit={{ value: OVERDUE_LIMIT_MINUTES, name: `Alert at ${OVERDUE_LIMIT_MINUTES} min` }} {cursor} {onPoint} local />
      <Chart title="Most waiting to go out" kind="columns" points={waiting} {from} step={grain} headline={shown(current?.queued, formatCount)} note={current?.queued === undefined ? '' : 'now'} {cursor} {onPoint} local />
      <Chart title="Mailbox storage" kind="line" points={stored} {from} step={HOUR} headline={shown(scaled(current?.mailboxBytes, storage.size), storage.text)} note={current?.mailboxBytes === undefined ? '' : 'used now'} unit={storage.text} {cursor} {onPoint} local />
      <Chart title="Free disk space" kind="line" points={free} {from} step={HOUR} headline={shown(scaled(freeNow, disk.size), disk.text)} note={total === undefined ? '' : `of ${disk.text(total / disk.size)}`} unit={disk.text} limit={total === undefined ? undefined : { value: (total * DISK_ALERT_FREE_SHARE) / disk.size, name: `Alert at ${disk.text((total * DISK_ALERT_FREE_SHARE) / disk.size)}` }} {cursor} {onPoint} local />
    </div>
  </section>
{:else if live.report}
  <section class="card"><p>Live Mail does not send its numbers to this server yet.</p></section>
  <MailControls {session} {page} {onOpenAccount} />
{:else if live.failed}
  <section class="card"><div class="health-failed"><span role="alert">Mail could not be checked.</span><button type="button" onclick={live.check}>Try again</button></div></section>
{:else}
  <p role="status" class="empty">Loading…</p>
{/if}
