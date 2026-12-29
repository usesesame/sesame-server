import { quintOut } from 'svelte/easing'
import type { TransitionConfig } from 'svelte/transition'

const glide = 'cubic-bezier(.22, 1, .36, 1)'

/**
 * Scroll motion for the public site.
 *
 * The pages are prerendered, so nothing here may decide whether content is
 * visible. Without JavaScript, without IntersectionObserver, or with reduced
 * motion requested, the page simply renders.
 */

export function prefersReducedMotion(): boolean {
  return typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
}

type QueuedReveal = { node: HTMLElement; delay: number }
const revealQueue = new Map<HTMLElement, number>()
let revealFrame = 0

function flushRevealQueue() {
  revealFrame = 0
  const items: QueuedReveal[] = [...revealQueue].map(([node, delay]) => ({ node, delay }))
  revealQueue.clear()
  items.sort((a, b) => {
    const first = a.node.getBoundingClientRect()
    const second = b.node.getBoundingClientRect()
    return first.top - second.top || first.left - second.left
  })
  items.forEach(({ node, delay }, index) => {
    node.style.setProperty('--reveal-delay', `${delay + index * 70}ms`)
    node.classList.add('is-revealed')
  })
}

function queueReveal(node: HTMLElement, delay: number) {
  revealQueue.set(node, delay)
  if (!revealFrame) revealFrame = requestAnimationFrame(flushRevealQueue)
}

/**
 * Fades and lifts an element into place the first time it scrolls into view.
 * `delay` staggers siblings so a grid arrives as a wave rather than a jump.
 */
export function reveal(node: HTMLElement, delay = 0) {
  if (typeof IntersectionObserver === 'undefined' || prefersReducedMotion()) return
  node.classList.add('reveal')
  let revealed = false
  let fallback = 0

  const show = () => {
    if (revealed) return
    revealed = true
    window.clearInterval(fallback)
    queueReveal(node, delay)
    observer.disconnect()
  }

  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        show()
      }
    },
    { rootMargin: '0px 0px -10% 0px', threshold: 0.05 },
  )
  observer.observe(node)

  fallback = window.setInterval(() => {
    const bounds = node.getBoundingClientRect()
    if (bounds.top <= window.innerHeight * 0.94) show()
  }, 250)

  return {
    destroy: () => {
      window.clearInterval(fallback)
      revealQueue.delete(node)
      observer.disconnect()
    },
  }
}

/**
 * Reports whether the page has scrolled past the header's resting state, so the
 * header can settle onto the content instead of floating over it unchanged.
 */
export function watchScroll(onChange: (scrolled: boolean) => void) {
  if (typeof window === 'undefined') return () => {}

  let scrolled: boolean | null = null
  let queued = false
  const measure = () => {
    queued = false
    const next = window.scrollY > 12
    if (next === scrolled) return
    scrolled = next
    onChange(scrolled)
  }
  const onScroll = () => {
    if (queued) return
    queued = true
    requestAnimationFrame(measure)
  }

  measure()
  window.addEventListener('scroll', onScroll, { passive: true })
  return () => window.removeEventListener('scroll', onScroll)
}

export function arrive(key: unknown) {
  return (container: HTMLElement) => {
    void key
    const page = container.querySelector('.page') ?? container.firstElementChild
    if (!page?.animate || prefersReducedMotion()) return
    const motion = page.animate(
      [{ opacity: 0.3, transform: 'translateY(1.5rem)' }, { opacity: 1, offset: 0.2 }, { opacity: 1, transform: 'none' }],
      { duration: 540, easing: glide },
    )
    return () => motion.cancel()
  }
}

export function grow(row: HTMLElement) {
  if (typeof ResizeObserver === 'undefined') return
  let { width, height } = row.getBoundingClientRect()
  const watch = new ResizeObserver(() => {
    const before = { width, height }
    ;({ width, height } = row.getBoundingClientRect())
    const settled = Math.abs(height - before.height) < 3 || width !== before.width
    if (settled || prefersReducedMotion() || row.getAnimations().length > 0) return
    const held = { overflowY: 'clip', alignContent: 'start' }
    row.animate([{ ...held, height: `${before.height}px` }, { ...held, height: `${height}px` }], { duration: 360, easing: glide })
  })
  watch.observe(row)
  return () => watch.disconnect()
}

export function fold(node: HTMLElement): TransitionConfig {
  if (!node.animate || prefersReducedMotion()) return { duration: 0 }
  const { paddingTop, paddingBottom } = getComputedStyle(node)
  const gap = parseFloat(getComputedStyle(node.parentElement ?? node).rowGap) || 0
  const [height, top, bottom] = [node.offsetHeight, parseFloat(paddingTop), parseFloat(paddingBottom)]
  return {
    duration: 420,
    easing: quintOut,
    css: (t) => `overflow-y: clip; opacity: ${t}; height: ${t * height}px; padding-top: ${t * top}px; padding-bottom: ${t * bottom}px; margin-bottom: ${(t - 1) * gap}px`,
  }
}

export function slip(node: HTMLElement, { duration, easing }: { duration: number; easing: (t: number) => number }): TransitionConfig {
  if (!node.animate || prefersReducedMotion()) return { duration: 0 }
  return { duration, easing, css: (t) => `transform: translateY(calc(${1 - t} * (100% + 2rem)))` }
}

export function rise(node: HTMLElement): TransitionConfig {
  if (!node.animate || prefersReducedMotion()) return { duration: 0 }
  return { duration: 540, easing: quintOut, css: (t) => `opacity: ${Math.min(1, 0.3 + t * 3)}; transform: translateY(${(1 - t) * 1.5}rem)` }
}
