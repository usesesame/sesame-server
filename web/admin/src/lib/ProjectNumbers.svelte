<script lang="ts">
  import type { ProjectNumbers } from './types'
  import { desktopLabel, weekNote, weeklyTotals, weeksBetween, niceCeiling, type WeekTotal } from './projectNumbers'

  const props: { numbers: ProjectNumbers } = $props()
  const numbers = $derived(props.numbers)
  const weeks = $derived(weeklyTotals(numbers.days))

  type Series = { title: string; kind: 'line' | 'bars'; value: (week: WeekTotal) => number; unit: (count: number) => string }
  const series: Series[] = [
    { title: 'Accounts', kind: 'line', value: (week) => week.accounts, unit: (count) => count === 1 ? '1 account' : `${count} accounts` },
    { title: 'New accounts each week', kind: 'bars', value: (week) => week.newAccounts, unit: (count) => count === 1 ? '1 new account' : `${count} new accounts` },
    { title: 'Desktops seen in the last 7 days', kind: 'line', value: (week) => week.desktopsActive7d, unit: (count) => count === 1 ? '1 desktop' : `${count} desktops` },
  ]

  const figures = $derived([
    ['New accounts in the last 30 days', numbers.newAccounts30d],
    ['Signed in on the website in the last 30 days', numbers.webActive30d],
    ['Desktops seen in the last 7 days', numbers.desktopsActive7d],
    ['Sync vaults', numbers.syncVaults],
    ['Accounts with Sync', numbers.syncLicences],
  ] as const)

  const height = 140
  const pad = { top: 12, right: 12, bottom: 24, left: 36 }
  const widths: number[] = $state([320, 320, 320])
  let hovered: { chart: number; index: number } | null = $state(null)

  function count(value: number) {
    return new Intl.NumberFormat().format(value)
  }

  function weekLabel(start: string) {
    return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' }).format(new Date(`${start}T00:00:00Z`))
  }

  function weekName(index: number) {
    return `${weekLabel(weeks[index].start)}${weekNote(weeks[index], new Date().toISOString().slice(0, 10))}`
  }

  function geometry(chart: number, item: Series) {
    const width = Math.max(widths[chart], 200)
    const top = niceCeiling(Math.max(...weeks.map(item.value), 1))
    const left = Math.max(pad.left, count(top).length * 7 + 12)
    const plotWidth = width - left - pad.right
    const plotHeight = height - pad.top - pad.bottom
    const span = Math.max(weeksBetween(weeks[0].start, weeks[weeks.length - 1].start), 1)
    const slots = span + 1
    const band = plotWidth / slots
    const position = (index: number) => weeksBetween(weeks[0].start, weeks[index].start)
    const x = (index: number) => item.kind === 'bars' ? left + band * position(index) + band / 2 : left + (plotWidth / span) * position(index)
    const y = (value: number) => pad.top + plotHeight - (value / top) * plotHeight
    const barWidth = Math.min(24, Math.max(band - 2, 2))
    const hitWidth = item.kind === 'bars' ? band : plotWidth / span
    return { width, top, left, x, y, band, hitWidth, barWidth, baseline: pad.top + plotHeight }
  }

  function linePath(chart: number, item: Series) {
    const shape = geometry(chart, item)
    return weeks.map((week, index) => `${index === 0 || weeksBetween(weeks[index - 1].start, week.start) > 1 ? 'M' : 'L'}${shape.x(index).toFixed(1)},${shape.y(item.value(week)).toFixed(1)}`).join(' ')
  }

  function alone(index: number) {
    const before = index === 0 || weeksBetween(weeks[index - 1].start, weeks[index].start) > 1
    const after = index === weeks.length - 1 || weeksBetween(weeks[index].start, weeks[index + 1].start) > 1
    return before && after
  }

  function barPath(x: number, top: number, baseline: number, width: number) {
    const radius = Math.min(4, (baseline - top) / 2, width / 2)
    const left = x - width / 2
    const right = x + width / 2
    if (baseline - top < 0.5) return ''
    return `M${left},${baseline} L${left},${top + radius} Q${left},${top} ${left + radius},${top} L${right - radius},${top} Q${right},${top} ${right},${top + radius} L${right},${baseline} Z`
  }
</script>

<section class="project" aria-labelledby="project-title">
  <h2 id="project-title">Project</h2>
  <dl class="figures" aria-label="Project totals">
    {#each figures as figure (figure[0])}<div><dt>{figure[0]}</dt><dd>{count(figure[1])}</dd></div>{/each}
  </dl>
  {#if weeks.length < 2}
    <p class="empty">The charts appear once daily totals cover two calendar weeks.</p>
  {:else}
    <div class="project-charts">
      {#each series as item, chart (item.title)}
        {@const shape = geometry(chart, item)}
        <figure class="project-chart">
          <figcaption>{item.title}</figcaption>
          <div class="chart-frame" bind:clientWidth={widths[chart]}>
            <svg width={shape.width} height={height} role="img" aria-label={`${item.title}, ${weekLabel(weeks[0].start)} to ${weekLabel(weeks[weeks.length - 1].start)}`}>
              {#each [0, shape.top / 2, shape.top] as tick (tick)}
                <line class="grid" x1={shape.left} x2={shape.width - pad.right} y1={shape.y(tick)} y2={shape.y(tick)} />
                <text class="tick" x={shape.left - 6} y={shape.y(tick) + 4} text-anchor="end">{count(tick)}</text>
              {/each}
              {#if item.kind === 'bars'}
                {#each weeks as week, index (week.start)}
                  <path class="mark-fill" d={barPath(shape.x(index), shape.y(item.value(week)), shape.baseline, shape.barWidth)} />
                {/each}
              {:else}
                <path class="mark-line" d={linePath(chart, item)} />
                {#each weeks as week, index (week.start)}
                  {#if alone(index) && index !== weeks.length - 1}<circle class="mark-dot lone" cx={shape.x(index)} cy={shape.y(item.value(week))} r="4" />{/if}
                {/each}
                <circle class="mark-dot" cx={shape.x(weeks.length - 1)} cy={shape.y(item.value(weeks[weeks.length - 1]))} r="4" />
              {/if}
              <text class="tick" x={shape.x(0)} y={height - 6} text-anchor={item.kind === 'bars' ? 'middle' : 'start'}>{weekLabel(weeks[0].start)}</text>
              <text class="tick" x={shape.x(weeks.length - 1)} y={height - 6} text-anchor={item.kind === 'bars' ? 'middle' : 'end'}>{weekLabel(weeks[weeks.length - 1].start)}</text>
              {#if hovered?.chart === chart}
                {@const week = weeks[hovered.index]}
                <line class="crosshair" x1={shape.x(hovered.index)} x2={shape.x(hovered.index)} y1={pad.top} y2={shape.baseline} />
                {#if item.kind === 'line'}<circle class="mark-dot" cx={shape.x(hovered.index)} cy={shape.y(item.value(week))} r="4" />{/if}
              {/if}
              {#each weeks as week, index (week.start)}
                <rect class="hit" x={shape.x(index) - shape.hitWidth / 2} y={pad.top} width={shape.hitWidth} height={shape.baseline - pad.top} aria-hidden="true" onpointerenter={() => { hovered = { chart, index } }} onpointerleave={() => { hovered = null }} />
              {/each}
            </svg>
            {#if hovered?.chart === chart}
              {@const week = weeks[hovered.index]}
              <p class="chart-tip" style={`left: ${Math.min(Math.max(shape.x(hovered.index), 70), shape.width - 70)}px`}>Week of {weekName(hovered.index)}<strong>{item.unit(item.value(week))}</strong></p>
            {/if}
          </div>
          <details>
            <summary>Show as a table</summary>
            <table>
              <thead><tr><th>Week of</th><th>{item.title}</th></tr></thead>
              <tbody>{#each weeks as week, index (week.start)}<tr><td>{weekName(index)}</td><td>{count(item.value(week))}</td></tr>{/each}</tbody>
            </table>
          </details>
        </figure>
      {/each}
    </div>
  {/if}
  <div class="project-breakdown">
    {#each [['Desktops by platform', numbers.platforms, 'platform'], ['Desktops by app version', numbers.versions, 'version']] as const as [title, rows, kind] (title)}
      <div>
        <h3>{title}</h3>
        {#if rows.length === 0}
          <p class="empty">No linked desktops.</p>
        {:else}
          {#each rows as row (row.name)}<div class="compact-row"><span>{desktopLabel(row.name, kind)}</span><span>{count(row.count)}</span></div>{/each}
        {/if}
      </div>
    {/each}
  </div>
</section>
