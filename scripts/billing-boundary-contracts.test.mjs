import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import test from 'node:test'

const root = dirname(dirname(fileURLToPath(import.meta.url)))
const read = (...parts) => readFileSync(join(root, ...parts), 'utf8')
const billingPackage = 'usesesame.app/backend/internal/billing'

function goFiles(dir) {
  return readdirSync(join(root, dir)).flatMap((name) => {
    const relative = join(dir, name)
    if (statSync(join(root, relative)).isDirectory()) return goFiles(relative)
    return name.endsWith('.go') ? [relative] : []
  })
}

function dependencies(pattern) {
  const result = spawnSync('go', ['list', '-deps', '-test', pattern], { cwd: root, encoding: 'utf8', env: { ...process.env, GOFLAGS: '-mod=mod' } })
  assert.equal(result.status, 0, `go list ${pattern} failed: ${result.stderr}`)
  return result.stdout.split('\n').filter(Boolean)
}

test('the self-hosted server and its packages never import billing', () => {
  for (const pattern of ['./cmd/sesame-server/...', './internal/selfhost/...']) {
    const reached = dependencies(pattern).filter((name) => name === billingPackage || name.startsWith(`${billingPackage}/`))
    assert.deepEqual(reached, [], `${pattern} reaches ${reached.join(', ')}`)
  }
  for (const file of [...goFiles(join('cmd', 'sesame-server')), ...goFiles(join('internal', 'selfhost'))]) {
    assert.doesNotMatch(read(file), /internal\/billing/, `${file} names the billing package`)
  }
})

test('billing uses no Stripe library and no dependency of its own', () => {
  assert.doesNotMatch(read('go.mod'), /stripe/i, 'go.mod names a Stripe module')
  for (const file of goFiles(join('internal', 'billing'))) {
    const imports = [...read(file).matchAll(/^\s*(?:[A-Za-z_]+\s+)?"([^"]+)"$/gm)].map((match) => match[1])
    for (const name of imports) {
      assert.ok(!name.includes('.') || name.startsWith('usesesame.app/backend/internal/'), `${file} imports ${name}`)
    }
  }
})

test('billing routes register only through the project and Stripe gate', () => {
  const routes = read('internal', 'httpapi', 'billing_routes.go')
  const gate = routes.match(/func \(a \*api\) billingRoute\([^{]*\{([\s\S]*?)\n\}/)
  assert.ok(gate, 'billingRoute is no longer a single function this test can read')
  assert.match(gate[1], /!a\.projectProfile\(\) \|\| a\.config\.Stripe == nil \|\| a\.config\.Billing == nil/, 'billing routes must need the project profile and a configured Stripe client')
  assert.doesNotMatch(routes.replace(gate[0], ''), /a\.(?:route|projectRoute)\(\s*mux\s*,/, 'a billing route bypasses billingRoute')
  const operator = JSON.parse(read('openapi', 'openapi.operator.json'))
  assert.deepEqual(Object.keys(operator.paths).filter((path) => path.includes('billing')), [], 'the operator inventory lists a billing route')
})

test('the webhook checks the signature before it parses the event', () => {
  const routes = read('internal', 'httpapi', 'billing_routes.go')
  const handler = routes.match(/func \(a \*api\) stripeWebhook\([^{]*\{([\s\S]*?)\n\}/)
  assert.ok(handler, 'stripeWebhook is no longer a single function this test can read')
  const verify = handler[1].indexOf('stripe.VerifySignature(')
  const parse = handler[1].indexOf('stripe.ParseEvent(')
  assert.ok(verify > 0 && parse > verify, 'the signature must be verified before the body is parsed')
  assert.match(handler[1], /MaxBytesReader\(response, request\.Body, maxWebhookBodyBytes\)/)
  assert.match(routes, /maxWebhookBodyBytes\s*= 256 \* 1024/)
  const stripe = read('internal', 'billing', 'stripe', 'config.go')
  assert.match(stripe, /DefaultAPIBase = "https:\/\/api\.stripe\.com"/)
  assert.match(stripe, /APIBase:\s+DefaultAPIBase/, 'the environment must not choose the Stripe address')
})
