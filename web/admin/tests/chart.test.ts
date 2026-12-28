import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import Chart from '../src/lib/charts/Chart.svelte'
import { DAY, HOUR, WEEK, type Point } from '../src/lib/charts/points'
import { peaks } from '../src/lib/mail/readings'

const monday = Date.parse('2026-11-02T00:00:00Z')
const every = (step: number, values: (number | null)[]): Point[] => values.map((value, index) => ({ t: monday + index * step, values: [value] }))
const weeks = every(WEEK, [4, 8, 0, 12])
const hours = every(HOUR, [0, 5, null, 10, 20])

function draw(props: { kind: 'line' | 'columns'; points: Point[]; from: number; step: number; cursor?: number | null; names?: string[]; today?: number[]; limit?: { value: number; name: string }; local?: boolean }) {
  const onPoint = vi.fn()
  const chart = render(Chart, { title: 'Fictional', headline: '9', note: 'now', cursor: null, onPoint, ...props })
  const texts = (selector: string) => [...chart.container.querySelectorAll(selector)].map((item) => item.textContent)
  const read = (name: string, selector: string) => [...chart.container.querySelectorAll(selector)].map((item) => item.getAttribute(name))
  return { ...chart, onPoint, texts, read, readout: () => chart.container.querySelector('.readout')?.textContent?.trim(), slider: () => screen.getByRole('slider') }
}
const week = (cursor: number | null = null) => draw({ kind: 'columns', points: weeks, from: monday + WEEK + DAY, step: WEEK, cursor })
const hour = (cursor: number | null = null) => draw({ kind: 'line', points: hours, from: monday + HOUR, step: HOUR, cursor, limit: { value: 30, name: 'Alert' }, local: true })

beforeEach(() => {
  vi.stubEnv('TZ', 'UTC')
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(546)
})

afterEach(() => {
  cleanup()
  vi.unstubAllEnvs()
  vi.restoreAllMocks()
})

test('columns stand on zero, each in the middle of its own week, and a week with nothing has none', () => {
  const { read, texts } = week()
  expect(texts('.grid text')).toEqual(['0', '4', '8', '12', '16'])
  expect(read('y1', '.grid line')).toEqual(['152.5', '116.5', '80.5', '44.5', '8.5'])
  expect(read('class', '.grid line')).toEqual(['base', null, null, null, null])
  expect(read('d', 'path.column').map((path) => path?.match(/^M([\d.]+) 152V.* ([\d.]+)H.*V152Z$/)?.slice(1).map(Number))).toEqual([[111 + 1 / 3, 80], [444 + 2 / 3, 44]].map((pair) => pair.map((value) => expect.closeTo(value, 5))))
  expect(texts('.tick')).toEqual(['Nov 23', 'Nov 16', 'Nov 9'])
  expect(read('x', '.tick').map(Number)).toEqual([456 + 2 / 3, 290, 123 + 1 / 3].map((value) => expect.closeTo(value, 5)))
})

test('a line breaks where nothing was measured and keeps its alert line inside the chart', () => {
  const { read, texts } = hour()
  expect(texts('.grid text')).toEqual(['0', '8', '16', '24', '32'])
  expect(read('d', 'path.line')).toEqual(['M-126.67 152.00h0L40.00 129.50M373.33 107.00h0L540.00 62.00'])
  expect(read('y1', '.limit line')).toEqual(['17'])
  expect(texts('.limit')).toEqual(['Alert'])
})

test('large numbers that barely change get an axis of their own', () => {
  const points = [100, 101, 104].map((value, index) => ({ t: monday + index * DAY, values: [value, value - 1] }))
  const { read, texts } = draw({ kind: 'line', points, from: monday, step: DAY, names: ['All', 'Some'] })
  expect(texts('.grid text')).toEqual(['98', '100', '102', '104', '106'])
  expect(read('class', '.grid line')).toEqual(['base', null, null, null, null])
  expect(read('d', 'path.line')).toEqual(['M40.00 116.00h0L290.00 98.00L540.00 44.00', 'M40.00 134.00h0L290.00 116.00L540.00 62.00'])
  expect(texts('.readout li')).toEqual(['All', 'Some103'])
})

test('a few days are marked with dates, never with hours', () => {
  expect(draw({ kind: 'line', points: every(DAY, [1, 2, 3]), from: monday, step: DAY }).texts('.tick')).toEqual(['Nov 4', 'Nov 3', 'Nov 2'])
  cleanup()
  expect(draw({ kind: 'line', points: every(HOUR, Array(13).fill(3)), from: monday, step: HOUR, local: true }).texts('.tick')).toEqual(['12:00 PM', '09:00 AM', '06:00 AM', '03:00 AM', '12:00 AM'])
})

test('the labels of large numbers fit beside the chart', () => {
  for (const [values, edge] of [[[3, 4], 40], [[90, 500], 40], [[90, 990], 45], [[12_000, 12_240], 52], [[5, 12_240], 52], [[5, 1_224_000], 73]] as const) {
    const { texts, read } = draw({ kind: 'line', points: every(DAY, [...values]), from: monday, step: DAY })
    expect(new Set(read('x1', '.grid line'))).toEqual(new Set([String(edge)]))
    expect(Number(read('x', '.grid text')[0])).toBeGreaterThanOrEqual(7 * Math.max(...texts('.grid text').map((text) => text!.length)))
    expect(read('d', 'path.line')[0]).toMatch(new RegExp(`^M${edge}\\.00 .* ?L540\\.00`))
    cleanup()
  }
})

test('the names beside a chart read the current totals until a day is pointed at', () => {
  const props = { kind: 'line', points: [{ t: monday, values: [8, 7] }, { t: monday + DAY, values: [10, 9] }], from: monday, step: DAY, names: ['All', 'Verified'], today: [8, 6] } as const
  const names = (cursor: number | null) => { const { texts } = draw({ ...props, points: [...props.points].map((item) => ({ ...item, values: [...item.values] })), names: [...props.names], today: [...props.today], cursor }); const found = texts('.readout li'); cleanup(); return found }
  expect(names(null)).toEqual(['All', 'Verified6'])
  expect(names(monday + DAY)).toEqual(['All', 'Verified9'])
  expect(names(monday)).toEqual(['All', 'Verified7'])
})

test('local days and hours keep their names across a clock change', () => {
  vi.stubEnv('TZ', 'Europe/Vilnius')
  const days = ['2026-10-23T21:00:00Z', '2026-10-24T21:00:00Z', '2026-10-25T22:00:00Z', '2026-10-26T22:00:00Z'].map((time, index) => ({ t: Date.parse(time), values: [index + 1] }))
  const daily = (cursor: number | null) => draw({ kind: 'columns', points: days, from: days[0].t, step: DAY, local: true, cursor })
  expect(daily(null).texts('.tick')).toEqual(['Oct 27', 'Oct 26', 'Oct 25', 'Oct 24'])
  cleanup()
  expect(daily(days[2].t - 1).readout()).toBe('2Sun, Oct 25')
  cleanup()
  const quarter = [{ t: Date.parse('2026-10-24T21:00:00Z'), values: [5] }, { t: Date.parse('2026-10-25T04:00:00Z'), values: [6] }]
  expect(draw({ kind: 'columns', points: quarter, from: quarter[0].t, step: 6 * HOUR, local: true, cursor: quarter[0].t }).readout()).toBe('5Sun, Oct 25, 12:00 AM to 06:00 AM')
  cleanup()
  const hourly = Array.from({ length: 13 }, (_, index) => ({ t: Date.parse('2026-10-24T21:00:00Z') + index * HOUR, values: [3] }))
  expect(draw({ kind: 'line', points: hourly, from: hourly[0].t, step: HOUR, local: true }).texts('.tick')).toEqual(['09:00 AM', '06:00 AM', '03:00 AM', '12:00 AM'])
  cleanup()
  const spring = Array.from({ length: 12 }, (_, index) => ({ t: Date.parse('2026-03-28T22:00:00Z') + index * HOUR, values: [3] }))
  expect(draw({ kind: 'line', points: spring, from: spring[0].t, step: HOUR, local: true }).texts('.tick')).toEqual(['12:00 PM', '09:00 AM', '06:00 AM', '04:00 AM', '12:00 AM'])
})

test('the first and the last column of a window keep the hour that a clock change adds', async () => {
  vi.stubEnv('TZ', 'Europe/Vilnius')
  const hours = (from: string, count: number, first: number) => Array.from({ length: count }, (_, index) => ({ t: Date.parse(from) + index * HOUR, values: [index ? 3 : first] }))
  for (const [from, count, size, label] of [['2026-10-25T03:00:00Z', 168, 6 * HOUR, 'Sun, Oct 25, 12:00 AM to 06:00 AM'], ['2026-10-25T21:00:00Z', 720, DAY, 'Sun, Oct 25']] as const) {
    const points = peaks(hours(from, count, 96), size)
    const { read, readout } = draw({ kind: 'columns', points, from: Date.parse(from), step: size, local: true, cursor: points[0].t })
    expect(read('d', 'path.column')).toHaveLength(points.length)
    expect(readout()).toBe(`96${label}`)
    cleanup()
  }
  const day = peaks(hours('2026-10-23T21:00:00Z', 49, 9), DAY)
  const last = Date.parse('2026-10-25T21:30:00Z')
  expect(draw({ kind: 'columns', points: day, from: day[0].t, step: DAY, local: true, cursor: last }).readout()).toBe('3Sun, Oct 25')
  cleanup()
  const { slider, onPoint, read } = draw({ kind: 'columns', points: day, from: day[0].t, step: DAY, local: true })
  expect(slider().getAttribute('aria-valuemax')).toBe('1')
  await fireEvent.pointerMove(slider(), { clientX: 540 })
  expect(onPoint).toHaveBeenLastCalledWith(Date.parse('2026-10-25T22:00:00Z') - 1)
  const centres = read('d', 'path.column').map((path) => { const [left, right] = [/^M([\d.]+)/, /Q([\d.]+) [\d.]+ [\d.]+ [\d.]+V/].map((part) => Number(part.exec(path!)![1])); return (left + right) / 2 })
  expect(centres[0]).toBeCloseTo(40 + 500 * 12 / 49, 3)
  expect(centres[1]).toBeCloseTo(40 + 500 * 36.5 / 49, 3)
})

test('the keys land in the middle of a column that a clock change made shorter', async () => {
  vi.stubEnv('TZ', 'Europe/Vilnius')
  const hours = Array.from({ length: 24 }, (_, index) => ({ t: Date.parse('2026-03-28T22:00:00Z') + index * HOUR, values: [index] }))
  const middle = Date.parse('2026-03-29T00:30:00Z')
  const { slider, onPoint } = draw({ kind: 'columns', points: peaks(hours, 6 * HOUR), from: hours[0].t, step: 6 * HOUR, local: true, cursor: Date.parse('2026-03-29T04:00:00Z') })
  await fireEvent.keyDown(slider(), { key: 'ArrowLeft' })
  expect(onPoint.mock.calls).toEqual([[middle]])
  cleanup()
  const line = draw({ kind: 'line', points: hours, from: hours[0].t, step: HOUR, local: true, cursor: middle }).readout()
  expect(line).toBe('2Sun, Mar 29, 02:00 AM')
})

test('an open table that runs out of numbers closes its button too', async () => {
  const points = every(HOUR, [3, 4, null, null, null])
  const props = { title: 'Fictional', kind: 'line' as const, points, from: monday, step: HOUR, headline: '9', note: 'now', cursor: null, onPoint: vi.fn() }
  const { rerender } = render(Chart, props)
  const button = screen.getByRole<HTMLButtonElement>('button', { name: 'Show fictional as a table' })
  const state = () => [button.getAttribute('aria-pressed'), button.title, button.disabled, !!screen.queryByRole('table')]
  const closed = button.querySelector('path')?.getAttribute('d')
  await fireEvent.click(button)
  expect(state()).toEqual(['true', 'Show the chart', false, true])
  expect(button.querySelector('path')?.getAttribute('d')).not.toBe(closed)
  await rerender({ from: monday + 2 * HOUR })
  expect(state()).toEqual(['false', 'Show as a table', true, false])
  expect(button.querySelector('path')?.getAttribute('d')).toBe(closed)
  await rerender({ from: monday })
  expect(state()).toEqual(['true', 'Show the chart', false, true])
})

test('the marked point says when it was, and the end of a week belongs to the next one', () => {
  for (const [cursor, words] of [[monday + 2 * WEEK - 1, '8Week of Nov 9'], [monday + 2 * WEEK, '0Week of Nov 16'], [monday + 4 * WEEK, '9now'], [null, '9now']] as const) {
    expect(week(cursor).readout()).toBe(words)
    cleanup()
  }
  for (const [cursor, words] of [[monday + HOUR * 1.4, '5Mon, Nov 2, 01:00 AM'], [monday + HOUR * 1.6, 'No dataMon, Nov 2, 02:00 AM'], [monday + 9 * HOUR, '20Mon, Nov 2, 04:00 AM']] as const) {
    expect(hour(cursor).readout()).toBe(words)
    cleanup()
  }
  for (const [step, words] of [[HOUR, '5Mon, Nov 2, 01:00 AM'], [6 * HOUR, '5Mon, Nov 2, 06:00 AM to 12:00 PM'], [DAY, '5Tue, Nov 3']] as const) {
    expect(draw({ kind: 'columns', points: every(step, [4, 5, 6]), from: monday, step, cursor: monday + step }).readout()).toBe(words)
    cleanup()
  }
  expect(draw({ kind: 'line', points: every(DAY, [4, 5, 6]), from: monday, step: DAY, cursor: monday + DAY }).readout()).toBe('5Tue, Nov 3')
})

test('the marked week stands out and an unfinished one looks unfinished', () => {
  const points = [...weeks.slice(0, 3), { ...weeks[3], note: 'so far' }]
  const classes = (cursor: number | null) => {
    const { read, readout } = draw({ kind: 'columns', points, from: monday, step: WEEK, cursor })
    const found = read('class', 'path.column').map((value) => value?.split(' ').slice(1).join(' ')), said = readout()
    cleanup()
    return [found, said]
  }
  expect(classes(null)).toEqual([['', '', 'partial'], '9now'])
  expect(classes(monday + 3 * WEEK)).toEqual([['dim', 'dim', 'partial'], '12Week of Nov 23, so far'])
})

test('a line marks its last number, or the pointed one with a line through it', async () => {
  const { container, rerender } = hour()
  const marks = () => [...container.querySelectorAll('circle.dot, .cursor')].map((mark) => mark.getAttribute('cx') ?? mark.getAttribute('x1')).map(Number)
  await waitFor(() => expect(marks()).toEqual([540]), { timeout: 3000 })
  await rerender({ cursor: monday + HOUR })
  expect(marks()).toEqual([40, 40])
  await rerender({ cursor: monday + 2 * HOUR })
  expect(marks()).toHaveLength(1)
})

test('arrow keys, Home, End and Escape walk through the chart and stop at its ends', async () => {
  const middle = (index: number) => monday + (index + 0.5) * WEEK
  for (const [cursor, key, to] of [
    [null, 'ArrowLeft', middle(3)], [middle(3), 'ArrowLeft', middle(2)], [middle(1), 'ArrowLeft', middle(1)], [middle(1), 'ArrowRight', middle(2)],
    [middle(3), 'ArrowRight', middle(3)], [middle(3), 'Home', middle(1)], [middle(1), 'End', middle(3)], [middle(2), 'Escape', null],
  ] as const) {
    const { onPoint, slider } = week(cursor)
    await fireEvent.keyDown(slider(), { key })
    expect(onPoint.mock.calls).toEqual([[to]])
    cleanup()
  }
  const line = hour(monday + HOUR)
  expect(await fireEvent.keyDown(line.slider(), { key: 'ArrowRight' })).toBe(false)
  expect(line.onPoint.mock.calls).toEqual([[monday + 2 * HOUR]])
  expect(await fireEvent.keyDown(line.slider(), { key: 'Tab' })).toBe(true)
  expect(line.onPoint).toHaveBeenCalledTimes(1)
})

test('a screen reader hears where it is, what it reads and how far the chart goes', () => {
  const heard = (slider: HTMLElement) => ['aria-valuemin', 'aria-valuemax', 'aria-valuenow', 'aria-valuetext'].map((name) => slider.getAttribute(name))
  expect(heard(week().slider())).toEqual(['0', '2', '2', '9, now'])
  cleanup()
  expect(heard(week(monday + WEEK).slider())).toEqual(['0', '2', '0', '8, Week of Nov 9'])
})

test('the pointer reads the time under it and never beyond the chart', async () => {
  const { onPoint, slider } = hour()
  for (const clientX of [40, 290, 540, 0, 900]) await fireEvent.pointerMove(slider(), { clientX })
  expect(onPoint.mock.calls.flat()).toEqual([monday + HOUR, monday + 2.5 * HOUR, monday + 4 * HOUR - 1, monday + HOUR, monday + 4 * HOUR - 1])
  await fireEvent.pointerLeave(slider())
  await fireEvent.blur(slider())
  expect(onPoint.mock.calls.slice(-2)).toEqual([[null], [null]])
})

test('the table lists the newest first, with one column for each name', async () => {
  const { getByRole } = draw({ kind: 'line', points: [{ t: monday, values: [3, 2] }, { t: monday + DAY, values: [4, null] }], from: monday, step: DAY, names: ['All', 'Some'] })
  await fireEvent.click(getByRole('button', { name: 'Show fictional as a table' }))
  expect(getByRole('button', { name: 'Show fictional as a table' }).getAttribute('aria-pressed')).toBe('true')
  expect(within(getByRole('table')).getAllByRole('row').map((row) => [...row.children].map((cell) => cell.textContent))).toEqual([['Date', 'All', 'Some'], ['Tue, Nov 3', '4', 'No data'], ['Mon, Nov 2', '3', '2']])
  await fireEvent.click(getByRole('button', { name: 'Show fictional as a table' }))
  expect(screen.queryByRole('table')).toBeNull()
})

test('a line needs two numbers, columns and tables need one', async () => {
  for (const [kind, step, values, words] of [
    ['line', DAY, [3, null], 'Starts after two days of numbers'], ['line', HOUR, [3, null], 'Starts after two hours of numbers'], ['line', DAY, [3, 4], null],
    ['columns', DAY, [null, null], 'Nothing recorded yet'], ['columns', DAY, [3, null], null],
  ] as const) {
    draw({ kind, points: every(step, [...values]), from: monday, step })
    expect(!!screen.queryByRole('slider')).toBe(!words)
    if (words) expect(screen.getByText(words)).toBeTruthy()
    const toggle = screen.getByRole<HTMLButtonElement>('button', { name: 'Show fictional as a table' })
    const recorded = values.filter((value) => value !== null).length
    expect(toggle.disabled).toBe(!recorded)
    if (recorded) {
      await fireEvent.click(toggle)
      expect(within(screen.getByRole('table')).getAllByRole('row')).toHaveLength(3)
      expect(screen.queryByText(words ?? 'Nothing recorded yet')).toBeNull()
    }
    cleanup()
  }
})
