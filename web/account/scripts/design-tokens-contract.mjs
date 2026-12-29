import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = dirname(dirname(fileURLToPath(import.meta.url)))
const tokens = readFileSync(join(root, 'design', 'tokens.css'), 'utf8')
const TOKENS_SHA256 = 'ce22fdf2e3845482c3dc672a29af66dabc4a1a363616ba22e62ae522a0e1f752'
const tokensDigest = createHash('sha256').update(tokens, 'utf8').digest('hex')
assert.equal(tokensDigest, TOKENS_SHA256, `design/tokens.css is not the native desktop copy: ${tokensDigest}`)

const darkPath = join(root, 'src', 'dark-tokens.css')
const darkRules = tokens.match(/:root\[data-theme="dark"\] \{\n([\s\S]*?)\n\}/)
assert.ok(darkRules, 'design/tokens.css has no dark palette')
const darkTokens = [
  '/* GENERATED FILE. Do not edit. Written from design/tokens.css by npm run design:tokens:sync. */',
  '',
  '@media (prefers-color-scheme: dark) {',
  '  :root:not([data-theme="light"]) {',
  ...darkRules[1].split('\n').map((line) => (line ? `  ${line}` : line)),
  '  }',
  '}',
  '',
].join('\n')
if (process.argv.includes('--write')) writeFileSync(darkPath, darkTokens)
assert.equal(readFileSync(darkPath, 'utf8'), darkTokens, 'src/dark-tokens.css is out of date. Run npm run design:tokens:sync.')

const files = readdirSync(join(root, 'src'), { recursive: true, withFileTypes: true })
  .filter((entry) => entry.isFile() && /\.(?:css|svelte|ts)$/.test(entry.name))
  .map((entry) => ({ path: join(entry.parentPath, entry.name), text: readFileSync(join(entry.parentPath, entry.name), 'utf8') }))
const sources = files.map((file) => file.text).join('\n')
const main = readFileSync(join(root, 'src', 'main.ts'), 'utf8')

const defined = new Set(
  [...`${tokens}\n${sources}`.matchAll(/--([a-z0-9-]+)\s*:/g)].map((match) => match[1]),
)
const usages = [...sources.matchAll(/var\(--([a-z0-9-]+)([^)]*)\)/g)]
const used = new Set(usages.map((match) => match[1]))
const required = new Set(usages.filter((match) => !match[2].includes(',')).map((match) => match[1]))
const missing = [...required].filter((name) => !defined.has(name)).sort()

assert.deepEqual(missing, [], `undefined account portal design tokens: ${missing.join(', ')}`)
assert.match(main, /import ['"]\.\.\/design\/tokens\.css['"]\nimport ['"]\.\/dark-tokens\.css['"]\nimport ['"]\.\/app\.css['"]/)
assert.doesNotMatch(main, /\.\.\/\.\.\/design/)

for (const retired of ['--border-input-focus', '--focus-glow', '--field-border-focus']) {
  assert.ok(
    !tokens.includes(`${retired}:`),
    `${retired} is declared again. Focus is --well-focus alone; hover is --input-bg-hover.`,
  )
}
assert.match(tokens, /--well-focus:/)
assert.match(tokens, /--input-bg-hover:/)

const cssChunks = (path, text) => {
  if (path.endsWith('.css')) return [text]
  if (path.endsWith('.svelte')) return [...text.matchAll(/<style[^>]*>([\s\S]*?)<\/style>/g)].map((match) => match[1])
  return []
}

const cssBlocks = (text) => {
  const blocks = []
  const open = []
  let selector = ''
  for (let index = 0; index < text.length; index += 1) {
    const char = text[index]
    if (char === '{') {
      open.push({ selector: selector.trim(), bodyStart: index + 1 })
      selector = ''
    } else if (char === '}') {
      const block = open.pop()
      if (block) blocks.push({ selector: block.selector, body: text.slice(block.bodyStart, index) })
      selector = ''
    } else {
      selector += char
    }
  }
  return blocks
}

const whiteOnTheme = []
for (const file of files) {
  for (const chunk of cssChunks(file.path, file.text)) {
    for (const block of cssBlocks(chunk)) {
      if (!/(?:^|;)\s*color\s*:\s*(#fff\b|#ffffff\b|white\b)/im.test(block.body)) continue
      if (!/(?:^|;)\s*background(?:-color)?\s*:\s*var\(--/im.test(block.body)) continue
      whiteOnTheme.push(`${file.path.slice(root.length + 1)}: ${block.selector.slice(0, 90)}`)
    }
  }
}
assert.deepEqual(whiteOnTheme, [], `hardcoded white over a themed background:\n  ${whiteOnTheme.join('\n  ')}`)

console.log(`Account portal design contract: ${used.size} used tokens resolve inside the repository. Tokens match the native desktop (${TOKENS_SHA256}).`)
