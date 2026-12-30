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
  expect(rule('.button:disabled')).toMatch(/color:\s*var\(--off-ink\);\s*background:\s*var\(--off\)/)
  for (const kind of ['.button', '.button-text', '.button-danger', '.button-danger-text']) {
    rule(kind)
    rule(`${kind}:hover:not(:disabled)`)
    rule(`${kind}:active:not(:disabled)`)
  }
  expect(rule('.button')).toMatch(/background:\s*var\(--gold\)/)
  expect(rule('.button-secondary, .button-soft')).toMatch(/background:\s*var\(--soft\)/)
  rule('.button-secondary:hover:not(:disabled), .button-soft:hover:not(:disabled)')
  rule('.button-secondary:active:not(:disabled), .button-soft:active:not(:disabled)')
  expect(rule(':focus-visible')).toMatch(/outline:\s*var\(--portal-ring\)/)
})

test('text buttons have their own padding so hover, press and the focus ring share one shape', () => {
  expect(rule('.button-text')).toMatch(/padding:\s*0 var\(--portal-text-px\)/)
  expect(rule('.button-danger-text')).toMatch(/padding:\s*0 var\(--portal-text-px\)/)
  expect(rule('.button-text:hover:not(:disabled)')).toMatch(/background:/)
})

test('fields are filled shapes with no visible edge, and show hover, focus, error and disabled states', () => {
  const field = rule('input:not([type="checkbox"]):not([type="radio"]),\ntextarea')
  expect(field).toMatch(/border:\s*0/)
  expect(field).toMatch(/background:\s*var\(--input-bg\)/)
  expect(field).toMatch(/font-weight:\s*var\(--weight-regular\)/)
  expect(css).toMatch(/:hover:not\(:focus\):not\(:disabled\):not\(\[readonly\]\)\s*\{\s*background-color:\s*var\(--input-bg-hover\)/)
  expect(css).toMatch(/\):focus\s*\{[^}]*background-color:\s*var\(--field-focus\)[^}]*box-shadow:\s*var\(--well-focus\)/)
  expect(css).toMatch(/\[aria-invalid="true"\],[^{]*\[aria-invalid="true"\]:focus\s*\{\s*box-shadow:\s*var\(--portal-ring-danger\)/)
  expect(css).toMatch(/:is\(:disabled, \[readonly\]\)\s*\{[^}]*background:\s*var\(--surface-inset\)/)
})

test('fields on the open sheet are darker than fields on a white card', () => {
  expect(css).toMatch(/:is\(\.auth-form, \.public-page, [^{]*\{ background-color: var\(--portal-sheet-field\); \}/)
})

test('notices, tags, code cells and the question toggle are filled shapes without an outline', () => {
  for (const selector of ['.notice', '.tag', '.code-card', '.code-group', '.skip-link']) {
    expect(rule(selector), selector).toMatch(/border:\s*0;/)
  }
  expect(rule('.code-card')).toMatch(/box-shadow:\s*var\(--shadow-card\)/)
  expect(css).toMatch(/\.faq-block summary::after\s*\{[^}]*border:\s*0;[^}]*background:\s*var\(--surface-inset\)/)
  expect(css).toMatch(/\.faq-block details\[open\] summary::after\s*\{[^}]*background:\s*var\(--accent-soft\)/)
  expect(css).not.toMatch(/border:\s*1px dashed/)
})

test('corner radii come from the design tokens', () => {
  expect(css).not.toMatch(/--portal-radius-/)
  const radii = [...css.matchAll(/border-radius:\s*([^;}]+)[;}]/g)].map((match) => match[1].trim())
  for (const radius of radii) expect(radius, radius).toMatch(/^(?:var\(--[a-z0-9-]+\)(?: var\(--[a-z0-9-]+\))*|50%|0 var\(--radius-key\) var\(--radius-key\) 0|0 0 var\(--portal-sheet-radius\) var\(--portal-sheet-radius\))$/)
})

test('errors use the danger colour, codes the code font, and the password toggle the page font', () => {
  expect(rule('.inline-danger')).toMatch(/color:\s*var\(--danger\)/)
  expect(rule('.code-group')).toMatch(/font-family:\s*var\(--font-code\)/)
  expect(rule('.password-toggle')).toMatch(/font-family:\s*inherit/)
})

test('a notice shows its state with a fill and never with a coloured bar at its edge', () => {
  expect(css).not.toMatch(/inset [1-9]\d*px 0 0/)
  expect(rule('.notice-warn')).toMatch(/background:\s*var\(--warn-bg\)/)
  expect(rule('.notice-danger')).toMatch(/background:\s*var\(--danger-bg\)/)
})

test('an error in a sign-in form keeps the danger colour', () => {
  expect(rule('.auth-form > p')).not.toMatch(/color/)
  expect(rule('.auth-form > p:not([class])')).toMatch(/color:\s*var\(--text-muted\)/)
})

test('the unread count is a gold tag, and section titles are small muted labels above their card, as in the desktop app', () => {
  expect(rule('.nav-count')).toMatch(/color:\s*var\(--gold-ink\);\s*background:\s*var\(--gold\)/)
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

test('the frame fills the window and the page scrolls inside its sheet', () => {
  expect(rule('.layout.portal')).toMatch(/height:\s*100dvh/)
  expect(rule('.sidebar-inner')).toMatch(/height:\s*100%[^}]*overflow:\s*hidden auto/)
  expect(rule('.portal-main')).toMatch(/overflow:\s*hidden auto/)
})

test('the mono face is kept for what a person types, copies or compares', () => {
  const mono = [...css.matchAll(/([^{}]+)\{[^}]*font-family:\s*var\(--font-code\)/g)].map((match) => match[1].trim())
  expect(mono.sort()).toEqual(['.code-group', '.code-groups', '.setup-key-groups', '.version'])
  expect(css).not.toMatch(/\.page-fact/)
})

test('the page title has no rule under it, and row groups sit on one raised card like the desktop settings list', () => {
  expect(rule('.page-header')).not.toMatch(/border/)
  for (const selector of ['.rows', '.spec-rows', '.check-rows', '.rows-empty']) {
    const body = rule(selector)
    expect(body, selector).toMatch(/background:\s*var\(--surface\)/)
    expect(body, selector).toMatch(/border-radius:\s*var\(--radius-xl\)/)
    expect(body, selector).toMatch(/box-shadow:\s*var\(--shadow-card\)/)
    expect(body, selector).not.toMatch(/border-top/)
  }
  expect(rule('.rows > *')).toMatch(/border-bottom:\s*1px solid var\(--border-soft\)/)
  expect(css).toMatch(/:is\(\.rows, \.spec-rows, \.check-rows\) > :last-child\s*\{\s*border-bottom:\s*0;/)
})

test('the sidebar uses the frame colours, a gold icon for the open page and a gold focus ring', () => {
  expect(rule('.sidebar')).toMatch(/color:\s*var\(--frame-ink-2\);\s*background:\s*var\(--frame\)/)
  expect(rule('.marker')).toMatch(/background:\s*var\(--frame-key\)/)
  expect(rule('.sidebar-nav a[aria-current="page"]')).toMatch(/color:\s*var\(--frame-ink\)/)
  expect(rule('.sidebar-nav a[aria-current="page"] .nav-icon')).toMatch(/color:\s*var\(--gold\)/)
  expect(rule('.sidebar :is(a, button):focus-visible')).toMatch(/outline-color:\s*var\(--gold\)/)
  expect(rule('.nav-icon')).toContain('color: currentColor')
})

test('sign-in pages are one centred sheet on the frame, with the mark above the title and the form inside', () => {
  const sheet = rule('.auth-column')
  expect(sheet).toMatch(/background:\s*var\(--sheet\)/)
  expect(sheet).toMatch(/box-shadow:\s*var\(--shadow-modal\)/)
  expect(sheet).toMatch(/text-align:\s*center/)
  expect(rule('.auth-mark')).toMatch(/margin:\s*0 auto/)
  expect(rule('.auth-form')).toMatch(/text-align:\s*left/)
  expect(rule('.auth-form')).not.toMatch(/background|box-shadow/)
  expect(rule('.focused .public-brand .brand-mark')).toMatch(/display:\s*none/)
})

test('checkbox rows inside support forms stay inline flex rows with regular weight', () => {
  const row = rule('.support-form label.check-row')
  expect(row).toMatch(/display:\s*flex/)
  expect(row).toMatch(/font-weight:\s*var\(--weight-regular\)/)
  expect(rule('.support-form label.check-row .check-input')).toMatch(/top:\s*var\(--space-2\)/)
})

test('no shared colour is declared again, so light, dark and system themes come from the tokens alone', () => {
  const tokens = readFileSync(resolve(process.cwd(), 'design/tokens.css'), 'utf8')
  const shared = new Set([...tokens.matchAll(/--([a-z0-9-]+)\s*:/g)].map((match) => match[1]))
  const declared = [...css.matchAll(/--([a-z0-9-]+)\s*:/g)].map((match) => match[1])
  expect(declared.filter((name) => shared.has(name))).toEqual([])
  expect(css).not.toMatch(/#[0-9a-f]{3,8}\b(?![^{}]*\{)/i)
})

test('the closed account menu leaves layout when motion is reduced so the first item can take focus immediately', () => {
  const menu = readFileSync(resolve(process.cwd(), 'src/lib/AccountMenu.svelte'), 'utf8')
  expect(menu).toMatch(/@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{\s*\.account-popover:not\(\.open\)\s*\{\s*display:\s*none;?\s*\}/)
})

const tokens = readFileSync(resolve(process.cwd(), 'design/tokens.css'), 'utf8')
const themes = { light: tokens.slice(0, tokens.indexOf('--sheet:', tokens.indexOf('--sheet:') + 1)), dark: tokens.slice(tokens.indexOf('--sheet:', tokens.indexOf('--sheet:') + 1)) }

function colour(theme: keyof typeof themes, name: string): number[] {
  const written = (source: string) => new RegExp(`--${name}:\\s*#([0-9a-f]{6}|[0-9a-f]{3});`).exec(source)?.[1].replace(/^(.)(.)(.)$/, '$1$1$2$2$3$3')
  const value = written(themes[theme]) ?? written(themes.light)
  expect(value, `${theme} ${name}`).toBeTruthy()
  return [0, 2, 4].map((at) => parseInt(value!.slice(at, at + 2), 16))
}

function contrast(first: number[], second: number[]) {
  const light = (rgb: number[]) => rgb.map((part) => part / 255).map((part) => part <= 0.03928 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4).reduce((sum, part, index) => sum + part * [0.2126, 0.7152, 0.0722][index], 0)
  const [high, low] = [light(first), light(second)].sort((a, b) => b - a)
  return (high + 0.05) / (low + 0.05)
}

test('text that matters keeps at least 4.5 to 1 in both themes, also while a delete button is hovered', () => {
  const share = Number(/\.button-danger:hover:not\(:disabled\) \{ background: color-mix\(in srgb, var\(--danger-fill\) (\d+)%, var\(--tone-ink\)\); \}/.exec(css)?.[1]) / 100
  for (const theme of ['light', 'dark'] as const) {
    const fill = colour(theme, 'danger-fill')
    const ink = colour(theme, 'tone-ink')
    const hovered = fill.map((part, index) => part * share + ink[index] * (1 - share))
    expect(contrast(ink, hovered), `${theme} hovered delete`).toBeGreaterThanOrEqual(4.5)
    expect(contrast(colour(theme, 'danger'), colour(theme, 'danger-bg')), `${theme} error`).toBeGreaterThanOrEqual(4.5)
    for (const surface of ['sheet', 'surface']) expect(contrast(colour(theme, 'text-muted'), colour(theme, surface)), `${theme} muted on ${surface}`).toBeGreaterThanOrEqual(4.5)
  }
  expect(rule('.row-meta')).toMatch(/color:\s*var\(--text-muted\)/)
  const faded = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(([, selector, body]) => /\.(row-|rows|list-row|settings-row|group|field-hint)/.test(selector) && /(?:^|[;\s])(?:opacity|filter):/.test(body))
  expect(faded.map(([, selector]) => selector.trim())).toEqual([])
})

test('a long name without spaces wraps in a title, so the warning beside it stays on a narrow screen', () => {
  expect(rule('.row-title,\n.row-name')).toMatch(/overflow-wrap:\s*anywhere/)
  expect(rule('.row-text')).toMatch(/min-width:\s*0/)
})

test('a button that deletes or signs out has the danger colour', () => {
  expect(rule('.button-danger')).toMatch(/color:\s*var\(--tone-ink\);\s*background:\s*var\(--danger-fill\)/)
  expect(rule('.button-danger-text')).toMatch(/color:\s*var\(--danger\)/)
})

test('a sign-out error in the sidebar is red on its own background', () => {
  expect(rule('.sidebar-foot .inline-notice')).toMatch(/color:\s*var\(--danger\);\s*background:\s*var\(--danger-bg\)/)
})

test('the focused field looks different from another field with an error', () => {
  expect(css).toMatch(/\[aria-invalid="true"\]:focus \{ outline:\s*var\(--portal-ring\)/)
  expect(css).toMatch(/:is\(\.auth-form, [^{]*\):not\(:focus\):not\(:disabled\):not\(\[readonly\]\) \{ background-color: var\(--portal-sheet-field\); \}/)
})

test('fields, buttons and the open page keep an edge when the system replaces every colour', () => {
  const forced = css.slice(css.indexOf('@media (forced-colors: active)'))
  expect(css.indexOf('@media (forced-colors: active)')).toBeGreaterThan(0)
  expect(forced).toMatch(/\.button, \.choice-trigger,[^{]*input:not\(\[type="checkbox"\]\):not\(\[type="radio"\]\) \{ border: 1px solid ButtonBorder; \}/)
  expect(forced).toMatch(/:focus-visible \{ outline: 2px solid Highlight;/)
  expect(forced).toMatch(/\[aria-current="page"\] \{ border: 1px solid Highlight; \}/)
})

test('nothing keeps moving when reduced motion is asked for', () => {
  const start = css.indexOf('@media (prefers-reduced-motion: reduce)')
  const reduced = css.slice(start, css.indexOf('\n}', start))
  expect(reduced).toMatch(/\*, \*::before, \*::after \{[^}]*animation-duration: \.01ms !important;[^}]*animation-iteration-count: 1 !important;[^}]*transition-duration: \.01ms !important;/)
  expect(reduced).toMatch(/\.button:active:not\(:disabled\), \.sidebar-nav a:active \{ transform: none; \}/)
  expect(reduced).toMatch(/details::details-content, details\[open\]::details-content \{ transition: none; \}/)
  expect(reduced).toMatch(/\.marker\.moving \{ transition: none; \}/)
})
