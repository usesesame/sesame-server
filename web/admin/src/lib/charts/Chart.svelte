<script lang="ts">
  import { untrack } from 'svelte'
  import { cubicOut } from 'svelte/easing'
  import { Tween, prefersReducedMotion } from 'svelte/motion'
  import { formatCount } from '../labels'
  import { DAY, HOUR, axisTop, clock, localNext, localStart, longDay, shortDay, type Point } from './points'

  type Props = {
    title: string
    kind: 'line' | 'columns'
    points: Point[]
    from: number
    step: number
    names?: string[]
    today?: number[]
    headline: string
    note: string
    unit?: (value: number) => string
    limit?: { value: number; name: string }
    cursor: number | null
    onPoint: (at: number | null) => void
    height?: number
    local?: boolean
  }
  const { title, kind, points, from, step, names = [], today, headline, note, unit = formatCount, limit, cursor, onPoint, height = 176, local = false }: Props = $props()

  const id = $props.id()
  const top = 8
  const bottom = 24
  let width = $state(480)
  let table = $state(false)
  const next = $derived((t: number) => local && step > HOUR ? localNext(t, step) : t + step)
  const shown = $derived(points.filter((point) => kind === 'columns' ? next(point.t) > from : point.t >= from))
  const recorded = $derived(shown.filter((point) => point.values[0] !== null))
  const open = $derived(table && recorded.length > 0)
  const values = $derived(recorded.flatMap((point) => point.values.filter((value) => value !== null)))
  const biggest = $derived(Math.max(0, limit?.value ?? 0, ...values))
  const smallest = $derived(values.length ? Math.min(...values) : 0)
  const start = $derived(kind === 'columns' ? shown[0]?.t ?? from : from)
  const last = $derived(points.at(-1)?.t ?? from + step)
  const end = $derived(kind === 'columns' ? next(last) : last)
  const lifted = $derived(kind === 'line' && !limit && smallest > biggest * 0.8)
  const spread = $derived(lifted ? axisTop((biggest - smallest) * 1.25) : 0)
  const target = $derived.by(() => {
    if (!lifted) return { start, end, low: 0, high: axisTop(biggest * 1.04) }
    const unitStep = spread / 4
    const low = Math.floor(smallest / unitStep) * unitStep
    return { start, end, low, high: Math.max(low + spread, Math.ceil(biggest / unitStep) * unitStep) }
  })
  const quick = () => ({ duration: prefersReducedMotion.current ? 0 : 340, easing: cubicOut })
  const view = new Tween(untrack(() => target))
  $effect(() => { void view.set(target, quick()) })
  const reveal = new Tween(untrack(() => (prefersReducedMotion.current ? 1 : 0)))
  $effect(() => { void reveal.set(1, { duration: prefersReducedMotion.current ? 0 : 620, easing: cubicOut }) })

  const grid = $derived.by(() => {
    const gap = (lifted ? spread : target.high) / 4
    return Array.from({ length: Math.round((target.high - target.low) / gap) + 1 }, (_, index) => target.low + gap * index)
  })
  const left = $derived(Math.max(40, Math.max(...grid.map((value) => formatCount(value).length)) * 7 + 10))
  const plot = $derived({ width: Math.max(1, width - left - 6), height: height - top - bottom })
  const x = $derived((t: number) => left + ((t - view.current.start) / (view.current.end - view.current.start)) * plot.width)
  const y = $derived((value: number) => top + plot.height - ((value - view.current.low) / (view.current.high - view.current.low)) * plot.height)
  const band = $derived((plot.width * step) / (view.current.end - view.current.start))
  const middle = $derived((t: number) => (x(t) + x(next(t))) / 2)
  const bar = $derived(Math.min(24, Math.max(1.5, band - Math.max(2, band * 0.24))))
  const drawn = $derived(kind === 'columns' ? points.filter((point) => next(point.t) > view.current.start) : points)

  const ticks = $derived.by(() => {
    const room = Math.max(2, Math.floor(plot.width / 84))
    const span = target.end - target.start
    const sizes = [3, 6, 12, 24, 48, 24 * 7, 24 * 14, 24 * 21, 24 * 28, 24 * 42, 24 * 56].map((hours) => hours * HOUR)
    const size = sizes.find((option) => option >= step && span / option <= room) ?? sizes.at(-1)!
    const marks: number[] = []
    const before = (t: number) => local ? localNext(t, -size) : t - size
    for (let t = local ? localStart(last, size) : last; t >= target.start; t = before(t)) marks.push(t)
    return marks.map((t) => ({ t, text: size < DAY ? clock(t) : shortDay(t, local) }))
  })

  const paths = $derived.by(() => {
    const series = points[0]?.values.length ?? 1
    return Array.from({ length: series }, (_, index) => {
      let path = ''
      let open = false
      for (const point of points) {
        const value = point.values[index]
        if (value === null) { open = false; continue }
        path += `${open ? 'L' : 'M'}${x(point.t).toFixed(2)} ${y(value).toFixed(2)}${open ? '' : 'h0'}`
        open = true
      }
      return path
    })
  })

  const pointed = $derived.by(() => {
    if (cursor === null || !shown.length) return null
    const at = cursor
    if (kind === 'columns') return at < target.end ? shown.filter((point) => at >= point.t).at(-1) ?? null : null
    return shown.reduce((best, point) => (Math.abs(point.t - at) < Math.abs(best.t - at) ? point : best))
  })
  const latest = $derived(recorded.at(-1) ?? null)
  const moment = $derived(pointed ? describe(pointed) : note)
  const figure = $derived(!pointed ? headline : pointed.values[0] === null ? 'No data' : unit(pointed.values[0]))

  function describe(point: Point): string {
    if (step < DAY) return `${longDay(point.t, local)}, ${clock(point.t)}${kind === 'columns' && step > HOUR ? ` to ${clock(next(point.t))}` : ''}`
    if (step > DAY && kind === 'columns') return `Week of ${shortDay(point.t)}${point.note ? `, ${point.note}` : ''}`
    return longDay(point.t, local)
  }
  function column(value: number, centre: number): string {
    const foot = y(0)
    const head = Math.min(foot - 1.5, y(value))
    const corner = Math.min(4, bar / 2, foot - head)
    const a = centre - bar / 2
    const b = centre + bar / 2
    return `M${a} ${foot}V${head + corner}Q${a} ${head} ${a + corner} ${head}H${b - corner}Q${b} ${head} ${b} ${head + corner}V${foot}Z`
  }
  function point(event: PointerEvent & { currentTarget: SVGElement }) {
    const box = event.currentTarget.getBoundingClientRect()
    const share = Math.min(1, Math.max(0, (event.clientX - box.left - left) / plot.width))
    onPoint(Math.min(target.end - 1, target.start + share * (target.end - target.start)))
  }
  function keys(event: KeyboardEvent) {
    if (event.key === 'Escape') { onPoint(null); return }
    const move = { ArrowLeft: -1, ArrowRight: 1, Home: -Infinity, End: Infinity }[event.key]
    if (move === undefined || !shown.length) return
    event.preventDefault()
    const now = pointed ? shown.indexOf(pointed) : shown.length
    const to = shown[Math.min(shown.length - 1, Math.max(0, now + move))]
    onPoint(kind === 'columns' ? (to.t + next(to.t)) / 2 : to.t)
  }
</script>

<section class="card chart-card" aria-labelledby="{id}-title">
  <header>
    <h2 id="{id}-title">{title}</h2>
    <button class="icon-button" type="button" aria-pressed={open} disabled={!recorded.length} aria-label="Show {title.toLowerCase()} as a table" title={open ? 'Show the chart' : 'Show as a table'} onclick={() => (table = !table)}>
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d={open ? 'M4 19V5M4 19h16M8 15l4-5 3 3 5-6' : 'M4 5h16v14H4zM4 10h16M4 14.5h16M10 10v9'} /></svg>
    </button>
  </header>
  <div class="readout">
    <strong>{figure}</strong><span>{moment}</span>
    {#if names.length > 1}
      <ul>
        {#each names as name, index (name)}
          {@const value = (pointed?.values ?? today ?? latest?.values)?.[index]}
          <li><i class="key-{index + 1}"></i>{name}{#if index > 0 && value !== null && value !== undefined}<b>{unit(value)}</b>{/if}</li>
        {/each}
      </ul>
    {/if}
  </div>
  {#if open}
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="chart-table" style:height="{height}px" tabindex="0" role="region" aria-label="{title} table">
      <table>
        <thead><tr><th>Date</th>{#each names.length > 1 ? names : [title] as name (name)}<th>{name}</th>{/each}</tr></thead>
        <tbody>
          {#each [...shown].reverse() as row (row.t)}<tr><td>{describe(row)}</td>{#each row.values as value, index (index)}<td>{value === null ? 'No data' : unit(value)}</td>{/each}</tr>{/each}
        </tbody>
      </table>
    </div>
  {:else if recorded.length < (kind === 'line' ? 2 : 1)}
    <p class="blank" style:height="{height}px">{kind === 'line' ? `Starts after two ${step < DAY ? 'hours' : 'days'} of numbers` : 'Nothing recorded yet'}</p>
  {:else}
    <div class="plot" bind:clientWidth={width} style:height="{height}px">
      <svg {width} {height} role="slider" tabindex="0" aria-label={title} aria-valuemin="0" aria-valuemax={shown.length - 1} aria-valuenow={pointed ? shown.indexOf(pointed) : shown.length - 1} aria-valuetext="{figure}, {moment}"
        onpointermove={point} onpointerdown={point} onpointerleave={() => onPoint(null)} onkeydown={keys} onblur={() => onPoint(null)}>
        <defs><clipPath id="{id}-clip"><rect x={left} y="0" width={(plot.width + 6) * (kind === 'line' ? reveal.current : 1)} height={height} /></clipPath></defs>
        {#each grid as value (value)}
          <g class="grid"><line x1={left} x2={width - 6} y1={Math.round(y(value)) + 0.5} y2={Math.round(y(value)) + 0.5} class:base={value === target.low} /><text x={left - 8} y={y(value) + 4} text-anchor="end">{formatCount(value)}</text></g>
        {/each}
        {#each ticks as tick (tick.t)}
          {@const at = kind === 'columns' ? middle(tick.t) : x(tick.t)}
          {#if at > left - 2}<text class="tick" x={Math.min(width - Math.max(20, tick.text.length * 3.250), Math.max(left + 14, at))} y={height - 5} text-anchor="middle">{tick.text}</text>{/if}
        {/each}
        <g clip-path="url(#{id}-clip)">
          {#if kind === 'columns'}
            {#key step}
              {#each drawn as item, index (item.t)}
                {#if item.values[0]}<path class="column" class:partial={!!item.note} class:dim={pointed !== null && pointed.t !== item.t} style:animation-delay="{(index - drawn.length + shown.length) * (260 / shown.length)}ms" d={column(item.values[0], middle(item.t))} />{/if}
              {/each}
            {/key}
          {:else}
            {#each paths as path, index (index)}<path class="line key-{index + 1}" d={path} />{/each}
          {/if}
        </g>
        {#if limit}<g class="limit"><line x1={left} x2={width - 6} y1={y(limit.value)} y2={y(limit.value)} /><text x={left + 6} y={y(limit.value) - 6}>{limit.name}</text></g>{/if}
        {#if kind === 'line'}
          {@const marked = pointed ?? latest}
          {#if pointed}<line class="cursor" x1={x(pointed.t)} x2={x(pointed.t)} y1={top} y2={height - bottom} />{/if}
          {#if marked && reveal.current > 0.98}
            {#each marked.values as value, index (index)}{#if value !== null}<circle class="dot key-{index + 1}" cx={x(marked.t)} cy={y(value)} r="4.5" />{/if}{/each}
          {/if}
        {/if}
      </svg>
    </div>
  {/if}
</section>
