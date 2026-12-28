<script lang="ts">
  import Chart from '../lib/charts/Chart.svelte'
  import { DAY, HOUR, WEEK, dailyPoints, periodStart, recordedSum, shortDay, sumBetween, weeklySums, type Point } from '../lib/charts/points'
  import Range from '../lib/charts/Range.svelte'
  import { plural } from '../lib/format'
  import { formatCount } from '../lib/labels'
  import type { DailyTotals, ProjectNumbers } from '../lib/types'

  const { numbers }: { numbers: ProjectNumbers } = $props()

  const periods = [{ id: 28, name: '4 weeks' }, { id: 84, name: '12 weeks' }, { id: 182, name: '6 months' }]
  let days = $state(84)
  let cursor = $state<number | null>(null)

  const onPoint = (at: number | null) => { cursor = at }
  const settled = $derived(numbers && Date.now() - 2 * HOUR)
  const points = $derived((pick: (day: DailyTotals) => (number | undefined)[]) => dailyPoints(numbers.days, pick, settled))
  const accounts = $derived(points((day) => [day.accounts, day.verifiedAccounts]))
  const joined = $derived(points((day) => [day.newAccounts]))
  const desktops = $derived(points((day) => [day.desktopsActive7d, day.desktopsLinked]))
  const web = $derived(points((day) => [day.webActive30d]))
  const sync = $derived(points((day) => [day.syncVaults, day.syncLicences]))
  const tickets = $derived(numbers.days.some((day) => day.newTickets !== undefined) ? points((day) => [day.newTickets]) : null)

  const start = $derived(periodStart(accounts, days))
  const end = $derived((accounts.at(-1)?.t ?? 0) + DAY)
  const period = $derived(start.whole ? `in ${periods.find((item) => item.id === days)!.name}` : `since ${shortDay(start.from)}`)
  const grain = $derived(days === 28 ? DAY : WEEK)
  const columns = $derived((daily: Point[]) => days === 28 ? daily : weeklySums(daily, settled))

  const signed = (value: number) => value === 0 ? 'No change' : `${value > 0 ? '+' : '−'}${formatCount(Math.abs(value))}`

  function change(line: Point[], now: number) {
    const first = line.find((point) => point.t >= start.from && point.values[0] !== null)
    return first ? `${signed(now - first.values[0]!)} ${first.t === start.from ? period : `since ${shortDay(first.t)}`}` : ''
  }

  function total(daily: Point[]) {
    const { sum, missing } = recordedSum(daily, start.from)
    if (sum === null) return { headline: 'No data', note: '' }
    return { headline: formatCount(sum), note: missing ? `${period}, ${plural(missing, 'day', 'days')} missing` : against(daily) }
  }

  function against(daily: Point[]) {
    const now = sumBetween(daily, start.from, end)
    const before = sumBetween(daily, start.from - (end - start.from), start.from)
    return start.whole && now !== null && before !== null ? `${signed(now - before)} on the period before` : period
  }
</script>

<section class="overview-section" aria-labelledby="growth-title">
  <header class="overview-head">
    <h2 id="growth-title">Growth</h2>
    <Range options={periods} value={days} label="Period" onPick={(id) => { days = id }} />
  </header>
  <div class="overview-pair">
    <Chart title="Accounts" kind="line" points={accounts} from={start.from} step={DAY} names={['All', 'Verified']} today={[numbers.accounts, numbers.verifiedAccounts]} headline={formatCount(numbers.accounts)} note={change(accounts, numbers.accounts)} {cursor} {onPoint} />
    <Chart title="New accounts" kind="columns" points={columns(joined)} from={start.from} step={grain} {...total(joined)} {cursor} {onPoint} />
    <Chart title="Desktops" kind="line" points={desktops} from={start.from} step={DAY} names={['Used in 7 days', 'Linked']} today={[numbers.desktopsActive7d, numbers.desktopsLinked]} headline={formatCount(numbers.desktopsActive7d)} note={change(desktops, numbers.desktopsActive7d)} {cursor} {onPoint} />
    <Chart title="Website users in 30 days" kind="line" points={web} from={start.from} step={DAY} headline={formatCount(numbers.webActive30d)} note={change(web, numbers.webActive30d)} {cursor} {onPoint} />
    <Chart title="Sync" kind="line" points={sync} from={start.from} step={DAY} names={['Vaults', 'Accounts with Sync']} today={[numbers.syncVaults, numbers.syncLicences]} headline={formatCount(numbers.syncVaults)} note={change(sync, numbers.syncVaults)} {cursor} {onPoint} />
    {#if tickets}<Chart title="New tickets" kind="columns" points={columns(tickets)} from={start.from} step={grain} {...total(tickets)} {cursor} {onPoint} />{/if}
  </div>
</section>
