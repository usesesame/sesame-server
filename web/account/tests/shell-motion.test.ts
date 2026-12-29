import { afterEach, expect, test, vi } from 'vitest'
import { arrive, fold, grow } from '../src/lib/motion'
import { follow } from '../src/lib/follow'

afterEach(() => { vi.unstubAllGlobals(); document.body.innerHTML = '' })

function page() {
  const container = document.createElement('main')
  const child = document.createElement('div')
  const cancel = vi.fn()
  child.animate = vi.fn(() => ({ cancel }) as unknown as Animation)
  container.append(child)
  return { container, child, cancel }
}

test('a page moves in once and stops when the next page opens', () => {
  const { container, child, cancel } = page()
  const stop = arrive('security')(container)
  expect(child.animate).toHaveBeenCalledTimes(1)
  stop?.()
  expect(cancel).toHaveBeenCalledTimes(1)
})

test('a page stays still when reduced motion is asked for', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  const { container, child } = page()
  arrive('security')(container)
  expect(child.animate).not.toHaveBeenCalled()
})

test('the marker sits behind the open page and hides when no page in the menu is open', () => {
  document.body.innerHTML = '<nav><span class="marker" hidden></span><a href="/a">A</a><a href="/b" aria-current="page">B</a></nav>'
  const nav = document.querySelector('nav')!
  const [first, open] = nav.querySelectorAll('a')
  Object.defineProperties(open, { offsetTop: { value: 40 }, offsetLeft: { value: 0 }, offsetWidth: { value: 200 }, offsetHeight: { value: 38 } })
  const marker = nav.querySelector<HTMLElement>('.marker')!
  follow('b')(nav)()
  expect(marker.hidden).toBe(false)
  expect(marker.style.transform).toBe('translate(0px, 40px)')
  expect([marker.style.width, marker.style.height]).toEqual(['200px', '38px'])
  open.removeAttribute('aria-current')
  follow('none')(nav)()
  expect(marker.hidden).toBe(true)
  expect(first.textContent).toBe('A')
})

test('the marker is placed without a style attribute, which the page policy blocks', () => {
  document.body.innerHTML = '<nav><span class="marker" hidden></span><a href="/a" aria-current="page">A</a></nav>'
  const nav = document.querySelector('nav')!
  const marker = nav.querySelector<HTMLElement>('.marker')!
  const setAttribute = vi.spyOn(marker, 'setAttribute')
  const cssText = vi.spyOn(marker.style, 'cssText', 'set')
  Object.defineProperties(nav.querySelector('a')!, { offsetWidth: { value: 200 }, offsetHeight: { value: 38 } })
  follow('a')(nav)()
  expect(setAttribute.mock.calls.filter(([name]) => name === 'style')).toEqual([])
  expect(cssText).not.toHaveBeenCalled()
  expect(marker.style.width).toBe('200px')
})

function row(heights: number[]) {
  let resized = () => {}
  vi.stubGlobal('ResizeObserver', class { constructor(run: () => void) { resized = run } observe() {} disconnect() {} })
  const node = document.createElement('div')
  const sizes = [...heights]
  node.getBoundingClientRect = () => ({ width: 300, height: sizes.length > 1 ? sizes.shift()! : sizes[0] }) as DOMRect
  node.getAnimations = vi.fn(() => [])
  node.animate = vi.fn()
  const stop = grow(node)
  return { node, stop, resize: () => resized() }
}

test('a row grows from its old height to its new one', () => {
  const { node, resize } = row([60, 200])
  resize()
  const [frames] = vi.mocked(node.animate).mock.calls[0]
  expect((frames as Keyframe[]).map((frame) => frame.height)).toEqual(['60px', '200px'])
})

test('a row that is already moving is left to finish', () => {
  const { node, resize } = row([60, 200])
  vi.mocked(node.getAnimations).mockReturnValue([{} as Animation])
  resize()
  expect(node.animate).not.toHaveBeenCalled()
})

test('a row changes height at once when reduced motion is asked for', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  const { node, resize } = row([60, 200])
  resize()
  expect(node.animate).not.toHaveBeenCalled()
})

test('a folding block takes the space around it along and stays put with reduced motion', () => {
  const parent = document.createElement('div')
  parent.style.rowGap = '32px'
  const node = document.createElement('section')
  node.animate = vi.fn()
  Object.defineProperty(node, 'offsetHeight', { value: 100 })
  parent.append(node)
  document.body.append(parent)
  const { css } = fold(node)
  expect(css?.(0, 1)).toContain('height: 0px')
  expect(css?.(0, 1)).toContain('margin-bottom: -32px')
  expect(css?.(1, 0)).toContain('height: 100px')
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  expect(fold(node)).toEqual({ duration: 0 })
})

test('the marker appears in place and only then glides', () => {
  document.body.innerHTML = '<nav><span class="marker" hidden></span><a href="/a" aria-current="page">A</a></nav>'
  const nav = document.querySelector('nav')!
  const marker = nav.querySelector<HTMLElement>('.marker')!
  Object.defineProperties(nav.querySelector('a')!, { offsetWidth: { value: 200 }, offsetHeight: { value: 38 } })
  follow('a')(nav)()
  expect(marker.classList.contains('moving')).toBe(false)
  follow('a')(nav)()
  expect(marker.classList.contains('moving')).toBe(true)
})

test('the page moves in when a wrapper without a box surrounds it', () => {
  const { container, child } = page()
  const wrapper = document.createElement('fieldset')
  wrapper.animate = vi.fn()
  child.className = 'page'
  wrapper.append(child)
  container.append(wrapper)
  arrive('security')(container)
  expect(child.animate).toHaveBeenCalledTimes(1)
  expect(wrapper.animate).not.toHaveBeenCalled()
})
