import { existsSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(path.join(process.cwd(), 'src', 'app.css'), 'utf8')

function sheet() {
  const style = document.createElement('style')
  style.textContent = css
  document.head.append(style)
  const result = style.sheet as CSSStyleSheet
  style.remove()
  return result
}

function declarations(rules: CSSRuleList, selector: string) {
  return [...rules]
    .filter((rule): rule is CSSStyleRule => rule instanceof CSSStyleRule)
    .filter((rule) => rule.selectorText === selector || rule.selectorText.split(',').map((part) => part.trim()).includes(selector))
    .map((rule) => rule.style)
}

const phone = () => [...sheet().cssRules].filter((rule): rule is CSSMediaRule => rule instanceof CSSMediaRule && rule.conditionText === '(max-width: 500px)')

test('keeps the desktop flex bases on toolbar inputs', () => {
  const rules = sheet().cssRules
  expect(declarations(rules, '.toolbar .search').map((style) => style.getPropertyValue('flex-basis'))).toContain('220px')
  expect(declarations(rules, '.toolbar > input:not(.search)').map((style) => style.getPropertyValue('flex-basis'))).toContain('240px')
})

test('resets the toolbar input flex basis when the toolbar becomes a column on phones', () => {
  const media = phone()
  expect(media).toHaveLength(1)
  const rules = media[0].cssRules
  expect(declarations(rules, '.toolbar').map((style) => style.getPropertyValue('flex-direction'))).toContain('column')
  for (const selector of ['.toolbar .search', '.toolbar > input:not(.search)']) {
    const styles = declarations(rules, selector)
    expect(styles.length).toBeGreaterThan(0)
    const last = styles[styles.length - 1]
    expect(last.getPropertyValue('flex-basis')).toBe('auto')
    expect(last.getPropertyValue('flex-grow')).toBe('0')
  }
})

test('keeps the page title, workspaces and resting fields free of bars and outlines', () => {
  const style = document.createElement('style')
  style.textContent = css
  const content = document.createElement('main')
  content.className = 'content'
  content.innerHTML = `
    <header class="page-head"><h1>Overview</h1></header>
    <section class="panel"><input><select></select><textarea></textarea></section>
    <div class="table-panel"></div><section class="detail"></section>
    <p class="system-summary"></p><p class="message error"></p>
    <div class="confirm-strip"></div><article class="thread-message note"></article>
  `
  document.head.append(style)
  document.body.append(content)
  try {
    for (const element of [content, ...content.querySelectorAll('*')]) {
      const computed = getComputedStyle(element)
      const name = element.className || element.tagName
      for (const side of ['top', 'right', 'bottom', 'left']) {
        expect(computed.getPropertyValue(`border-${side}-width`), name).toMatch(/^(0px)?$/)
      }
      expect(computed.outlineStyle, name).toMatch(/^(none)?$/)
      expect(computed.boxShadow, name).not.toContain('inset')
    }
  } finally {
    content.remove()
    style.remove()
  }
})

test('uses the display title, gold action and thin field ring', () => {
  const rules = sheet().cssRules
  const value = (selector: string, property: string) => declarations(rules, selector)
    .map((style) => style.getPropertyValue(property)).filter(Boolean).at(-1)
  expect(css).toContain('var(--type-6)/1.2 var(--font-display)')
  expect(value('.primary', 'background')).toBe('var(--gold)')
  expect(value('.marker', 'background')).toBe('var(--frame-key)')
  expect(value(':is(input, select, textarea):focus', 'box-shadow')).toBe('var(--well-focus)')
  expect(value(':focus-visible', 'outline')).toBe('.125rem solid var(--focus-ring)')
})

test('the close button of an opened account is large enough to touch', () => {
  const style = declarations(sheet().cssRules, '.detail-head button').at(-1)!
  expect(style.getPropertyValue('min-width')).toBe('var(--control-lg)')
  expect(style.getPropertyValue('min-height')).toBe('var(--control-lg)')
})

test('every image in the styles is a file of our own, because the page refuses inline ones', () => {
  const images = [...css.matchAll(/url\("?([^")]+)"?\)/g)].map((match) => match[1])
  expect(images.length).toBeGreaterThan(0)
  for (const image of images) expect(existsSync(path.join(process.cwd(), 'public', image)), image).toBe(true)
})
