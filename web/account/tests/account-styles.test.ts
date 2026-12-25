import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(process.cwd(), 'src/app.css'), 'utf8')

function rule(selector: string) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const bodies = [...css.matchAll(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`, 'g'))].map((match) => match[1])
  expect(bodies.length, selector).toBeGreaterThan(0)
  return bodies.join(';')
}

test('the six button kinds each have a rest, hover and pressed rule, and disabled buttons look disabled', () => {
  expect(rule('.button:disabled')).toMatch(/opacity:\s*var\(--control-disabled\)/)
  for (const kind of ['.button', '.button-secondary', '.button-soft', '.button-text', '.button-danger', '.button-danger-text']) {
    rule(kind)
    rule(`${kind}:hover:not(:disabled)`)
    rule(`${kind}:active:not(:disabled)`)
  }
  expect(rule('.button-secondary')).toMatch(/background:\s*var\(--button-secondary-bg\)/)
  expect(rule(':focus-visible')).toMatch(/outline:\s*var\(--focus-outline\)/)
})

test('text buttons have their own padding so hover, press and the focus ring share one shape', () => {
  expect(rule('.button-text')).toMatch(/padding:\s*0 var\(--portal-text-px\)/)
  expect(rule('.button-danger-text')).toMatch(/padding:\s*0 var\(--portal-text-px\)/)
  expect(rule('.button-text:hover:not(:disabled)')).toMatch(/background:/)
})

test('fields are filled shapes with no visible edge, and show hover, focus, error and disabled states', () => {
  const field = rule('input:not([type="checkbox"]):not([type="radio"]),\nselect,\ntextarea')
  expect(field).toMatch(/border:\s*1px solid var\(--field-border\)/)
  expect(field).toMatch(/background:\s*var\(--field-bg\)/)
  expect(field).toMatch(/font-weight:\s*var\(--weight-regular\)/)
  expect(css).toMatch(/:hover:not\(:focus\):not\(:disabled\):not\(\[readonly\]\)\s*\{\s*background-color:\s*var\(--field-bg-hover\)/)
  expect(css).toMatch(/\):focus\s*\{[^}]*background-color:\s*var\(--field-bg-focus\)[^}]*box-shadow:\s*var\(--field-ring\)/)
  expect(css).toMatch(/\):focus\s*\{[^}]*border-color:\s*var\(--focus-ring\)/)
  expect(css).toMatch(/\[aria-invalid="true"\]\s*\{\s*border-color:\s*var\(--danger\)/)
  expect(css).toMatch(/\[aria-invalid="true"\]:focus\s*\{[^}]*box-shadow:\s*var\(--field-ring-danger\)/)
  expect(css).toMatch(/:is\(:disabled, \[readonly\]\)\s*\{[^}]*background:\s*var\(--field-bg\)/)
})

test('notices, tags, code cells and the question toggle are filled shapes without an outline', () => {
  for (const selector of ['.notice', '.tag', '.code-card', '.code-group', '.skip-link']) {
    expect(rule(selector), selector).toMatch(/border:\s*0;/)
  }
  expect(rule('.code-card')).toMatch(/box-shadow:\s*var\(--shadow-raised\)/)
  expect(css).toMatch(/\.faq-block summary::after\s*\{[^}]*border:\s*0;[^}]*background:\s*var\(--field-bg\)/)
  expect(css).toMatch(/\.faq-block details\[open\] summary::after\s*\{[^}]*background:\s*var\(--tint\)/)
  expect(css).not.toMatch(/border:\s*1px dashed/)
})

test('corner radii come from the design tokens', () => {
  expect(css).not.toMatch(/--portal-radius-/)
  const radii = [...css.matchAll(/border-radius:\s*([^;}]+)[;}]/g)].map((match) => match[1].trim())
  for (const radius of radii) expect(radius, radius).toMatch(/^(?:var\(--[a-z0-9-]+\)(?: var\(--[a-z0-9-]+\))*|50%|0 var\(--control-radius\) var\(--control-radius\) 0)$/)
})

test('errors use the danger colour, codes the code font, and the password toggle the page font', () => {
  expect(rule('.inline-danger')).toMatch(/color:\s*var\(--danger\)/)
  expect(rule('.code-group')).toMatch(/font-family:\s*var\(--font-code\)/)
  expect(rule('.password-toggle')).toMatch(/font-family:\s*inherit/)
})

test('the gold bar is kept for the warning notice only', () => {
  const gold = [...css.matchAll(/([^{}]+)\{[^}]*inset 4px 0 0 var\(--gold\)/g)].map((match) => match[1].trim())
  expect(gold).toEqual(['.notice-warn'])
})

test('the unread count is a gold tag, and section titles are small muted labels above their card, as in the desktop app', () => {
  expect(rule('.nav-count')).toMatch(/color:\s*var\(--gold-text\)/)
  const title = rule('.section-title')
  expect(title).toMatch(/font-family:\s*var\(--font-ui\)/)
  expect(title).toMatch(/font-size:\s*var\(--type-2\)/)
  expect(title).toMatch(/color:\s*var\(--text-muted\)/)
  expect(title).toMatch(/padding-left:\s*var\(--space-3\)/)
})

test('the stylesheet loads no data URLs, which the img-src policy would block, and uses only the token weights', () => {
  expect(css).not.toMatch(/url\(\s*["']?data:/)
  expect(css).not.toMatch(/font-weight:\s*\d/)
  expect(css).not.toMatch(/text-transform:\s*uppercase/)
  expect(css).not.toMatch(/gradient\(/)
})

test('portal-local values are defined once at the top of the stylesheet', () => {
  const top = css.slice(0, css.indexOf('}'))
  const local = [...css.matchAll(/--(portal-[a-z0-9-]+)\s*:/g)].map((match) => match[1])
  for (const name of new Set(local)) expect(top, name).toContain(`--${name}:`)
  const definedOutsideTop = [...css.slice(css.indexOf('}')).matchAll(/--(portal-[a-z0-9-]+)\s*:/g)].map((match) => match[1])
  expect(definedOutsideTop.every((name) => name === 'portal-shadow-secondary')).toBe(true)
})

test('the sidebar reaches the full height of the window', () => {
  expect(rule('.sidebar-inner')).toMatch(/position:\s*sticky[^;]*;[^}]*height:\s*100dvh/)
  expect(rule('.layout.portal')).toMatch(/min-height:\s*100dvh/)
})

test('the mono face is kept for what a person types, copies or compares', () => {
  const mono = [...css.matchAll(/([^{}]+)\{[^}]*font-family:\s*var\(--font-code\)/g)].map((match) => match[1].trim())
  expect(mono.sort()).toEqual(['.code-group', '.code-groups', '.version'])
  expect(css).not.toMatch(/\.page-fact/)
})

test('the page title has no rule under it, and row groups sit on one raised card like the desktop settings list', () => {
  expect(rule('.page-header')).not.toMatch(/border/)
  for (const selector of ['.rows', '.spec-rows', '.check-rows', '.rows-empty']) {
    const body = rule(selector)
    expect(body, selector).toMatch(/background:\s*var\(--portal-item\)/)
    expect(body, selector).toMatch(/border-radius:\s*var\(--radius-xl\)/)
    expect(body, selector).toMatch(/box-shadow:\s*var\(--shadow-raised\)/)
    expect(body, selector).not.toMatch(/border-top/)
  }
  expect(rule('.rows > *')).toMatch(/border-bottom:\s*1px solid var\(--border-soft\)/)
  expect(css).toMatch(/:is\(\.rows, \.spec-rows, \.check-rows\) > :last-child\s*\{\s*border-bottom:\s*0;/)
})

test('the sidebar uses the desktop palette, full selection and keyboard focus in both themes', () => {
  expect(rule('.sidebar')).toMatch(/background:\s*var\(--portal-sidebar-bg\)/)
  const palette = rule(':root')
  expect(palette).toContain('--portal-sidebar-bg: light-dark(#f0f1ec, #101813)')
  expect(palette).toContain('--portal-nav-active: light-dark(#dbe9dc, #354f40)')
  expect(palette).toContain('--portal-item: light-dark(#fff, #29372f)')
  expect(palette).toContain('--portal-nav-h: var(--portal-tap)')
  const row = rule('.sidebar-nav a')
  expect(row).toContain('min-height: var(--portal-nav-h)')
  expect(row).toContain('border-radius: var(--radius-lg)')
  expect(row).toContain('font-size: var(--type-3)')
  expect(rule('.sidebar-nav a[aria-current="page"]')).toMatch(/background:\s*var\(--portal-nav-active\)[^}]*color:\s*var\(--portal-ink\)/)
  expect(rule('.sidebar-nav a:focus-visible')).toContain('outline: var(--focus-outline)')
  expect(rule('.nav-icon')).toContain('color: currentColor')
})

test('sign-in pages are one centred column with the mark above the title and the form on a raised card', () => {
  expect(css).not.toMatch(/\.auth-aside/)
  expect(rule('.auth-column')).toMatch(/text-align:\s*center/)
  expect(rule('.auth-mark')).toMatch(/margin:\s*0 auto/)
  const form = rule('.auth-form')
  expect(form).toMatch(/background:\s*var\(--surface\)/)
  expect(form).toMatch(/box-shadow:\s*var\(--shadow-raised\)/)
  expect(form).toMatch(/text-align:\s*left/)
  expect(rule('.focused .public-brand .brand-mark')).toMatch(/display:\s*none/)
})

test('checkbox rows inside support forms stay inline flex rows with regular weight', () => {
  const row = rule('.support-form label.check-row')
  expect(row).toMatch(/display:\s*flex/)
  expect(row).toMatch(/font-weight:\s*var\(--weight-regular\)/)
  expect(rule('.support-form label.check-row .check-input')).toMatch(/top:\s*var\(--space-2\)/)
})

test('the account and public forms use the portal palette in system and explicit themes', () => {
  const palette = rule(':root:not([data-theme]),\n:root[data-theme]')
  expect(palette).toContain('--bg: var(--portal-sidebar-bg)')
  expect(palette).toContain('--surface: var(--portal-item)')
  expect(palette).toContain('--text-muted: var(--portal-muted)')
  expect(palette).toContain('--text: var(--portal-ink)')
  expect(palette).toContain('--text-heading: var(--portal-ink)')
})

test('the closed account menu leaves layout when motion is reduced so the first item can take focus immediately', () => {
  const menu = readFileSync(resolve(process.cwd(), 'src/lib/AccountMenu.svelte'), 'utf8')
  expect(menu).toMatch(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{\s*\.account-popover:not\(\.open\)\s*\{\s*display:\s*none;?\s*\}/)
})
