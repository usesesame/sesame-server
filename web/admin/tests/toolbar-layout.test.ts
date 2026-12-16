import { readFileSync } from 'node:fs'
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
    .filter((rule) => rule.selectorText.split(',').map((part) => part.trim()).includes(selector))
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

test('uses the current portal title, action and keyboard focus styles', () => {
  const rules = sheet().cssRules
  const value = (selector: string, property: string) => declarations(rules, selector)
    .map((style) => style.getPropertyValue(property)).filter(Boolean).at(-1)
  expect(value('.page-head h1', 'font-family')).toBe('var(--font-ui)')
  expect(value(':root', '--portal-panel')).toBe('light-dark(#fffefb, #1e2922)')
  expect(value(':root', '--portal-primary')).toBe('#f6cb5d')
  expect(value('.primary', 'background')).toBe('var(--portal-primary)')
  expect(value('.sidebar nav button[aria-current="page"]', 'background')).toBe('var(--portal-nav-active)')
  expect(value(':focus-visible', 'outline')).toBe('var(--focus-outline)')
  expect(value('textarea:focus', 'box-shadow')).toBe('var(--field-ring)')
})

test('account details use the same heading and touch size as the workspace', () => {
  const rules = sheet().cssRules
  const values = (selector: string, property: string) => declarations(rules, selector)
    .map((style) => style.getPropertyValue(property)).filter(Boolean)
  expect(values('.detail-head h2', 'font-family')).toContain('var(--font-ui)')
  expect(values('.detail-head button', 'min-width')).toContain('var(--portal-tap)')
  expect(values('.detail-head button', 'min-height')).toContain('var(--portal-tap)')
})
