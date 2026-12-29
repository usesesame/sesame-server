import assert from 'node:assert/strict'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const backendRoot = dirname(dirname(fileURLToPath(import.meta.url)))
const httpRoot = join(backendRoot, 'internal', 'httpapi')
const outputPaths = {
  project: join(backendRoot, 'openapi', 'openapi.json'),
  operator: join(backendRoot, 'openapi', 'openapi.operator.json'),
}
const registrationFiles = ['server.go', 'admin_auth.go', 'sync_routes.go', 'billing_routes.go', 'oidc_routes.go', 'maildir_routes.go']

// Query and header parameters the handlers read from the request rather than
// from the registration string, keyed by "METHOD /path".
const queryParameters = {
  'GET /v1/releases/latest': [
    { name: 'platform', schema: { type: 'string', enum: ['windows', 'linux'] }, description: 'Release channel to report. Defaults to windows.' },
  ],
  'GET /v1/desktop/updates': [
    { name: 'format', schema: { type: 'string', enum: ['tauri'] }, description: 'Selects the Tauri dynamic-updater response shape.' },
    { name: 'currentVersion', schema: { type: 'string' }, description: 'Installed desktop version used to decide whether an update is available.' },
  ],
  'GET /v1/admin/users': [
    { name: 'query', required: true, schema: { type: 'string', minLength: 1, maxLength: 254 }, description: 'The username, full email address or account id of one account.' },
  ],
  'GET /v1/admin/mail/people': [
    { name: 'after', schema: { type: 'string', maxLength: 147 }, description: 'The `next` value of the answer before.' },
  ],
  'GET /v1/admin/audit': [
    { name: 'page', schema: { type: 'integer', minimum: 1, default: 1 } },
    { name: 'size', schema: { type: 'integer', minimum: 1, maximum: 100, default: 25 } },
    { name: 'admin', schema: { type: 'string', maxLength: 128 } },
    { name: 'action', schema: { type: 'string', maxLength: 128 } },
    { name: 'from', schema: { type: 'string', format: 'date-time' } },
    { name: 'to', schema: { type: 'string', format: 'date-time' } },
  ],
  'GET /v1/admin/audit/me': [
    { name: 'page', schema: { type: 'integer', minimum: 1, default: 1 } },
    { name: 'size', schema: { type: 'integer', minimum: 1, maximum: 100, default: 25 } },
  ],
  'GET /v1/admin/audit/export': [
    { name: 'admin', schema: { type: 'string', maxLength: 128 } },
    { name: 'action', schema: { type: 'string', maxLength: 128 } },
    { name: 'from', schema: { type: 'string', format: 'date-time' } },
    { name: 'to', schema: { type: 'string', format: 'date-time' } },
  ],
  'GET /v1/admin/support': [
    { name: 'page', schema: { type: 'integer', minimum: 1, default: 1 } },
    { name: 'size', schema: { type: 'integer', minimum: 1, maximum: 100, default: 25 } },
    { name: 'status', schema: { type: 'string', enum: ['open', 'in_progress', 'waiting', 'closed', 'not_closed', 'overdue'] } },
    { name: 'priority', schema: { type: 'string' } },
    { name: 'category', schema: { type: 'string' } },
    { name: 'assigned', schema: { type: 'string' } },
    { name: 'query', schema: { type: 'string', maxLength: 254 } },
  ],
  'POST /v1/account/passkey/register/finish': [
    { name: 'name', schema: { type: 'string' }, description: 'Passkey label. Defaults to Passkey.' },
  ],
  'DELETE /v1/account/passkeys': [
    { name: 'id', required: true, schema: { type: 'string' }, description: 'Hex-encoded credential id to remove.' },
  ],
  'GET /v1/internal/mail/directory/recipient': [
    { name: 'address', required: true, schema: { type: 'string', maxLength: 320 }, description: 'Recipient email address to resolve.' },
  ],
  'GET /v1/internal/mail/deletions': [
    { name: 'after', schema: { type: 'string', pattern: '^[A-Za-z0-9_-]{16,128}$' }, description: 'Id of the last deletion on the page before. Leave it out for the first page.' },
  ],
}

const headerParameters = {
  'POST /v1/account/download-tickets': [
    {
      name: 'Idempotency-Key',
      required: true,
      schema: { type: 'string', minLength: 24 },
      description: 'Random key that makes a retry reuse the unredeemed ticket.',
    },
  ],
}

function registeredHandlers() {
  const routes = []
  const pattern = /(?:service|a)[.](route|projectRoute|billingRoute|oidcRoute|mailRoute)\(mux, [^,]+, "([^"]+)", (?:service|a)[.]([A-Za-z0-9_]+)(?:[(][^)]*[)])?\)/g
  for (const name of registrationFiles) {
    const source = readFileSync(join(httpRoot, name), 'utf8')
    for (const match of source.matchAll(pattern)) {
      const [method, registration] = match[2].split(/\s+/, 2)
      if (!/^[A-Z]+$/.test(method) || !registration) {
        throw new Error(`${name} registers "${match[2]}" without an HTTP method.`)
      }
      routes.push({ registration, handler: match[3], method, projectOnly: match[1] === 'projectRoute' || match[1] === 'billingRoute' })
    }
  }
  return routes
}

function tagFor(path) {
  if (path === '/.well-known/openid-configuration' || path.startsWith('/oauth/')) return 'oidc'
  if (path.startsWith('/.well-known/openpgpkey/')) return 'wkd'
  if (!path.startsWith('/v1/')) return 'health'
  if (path.startsWith('/v1/admin/')) return 'admin'
  if (path.startsWith('/v1/sync/')) return 'sync'
  if (path.startsWith('/v1/internal/mail/')) return 'mail-internal'
  if (path.startsWith('/v1/mail/')) return 'mail'
  if (path.startsWith('/v1/account/') || path.startsWith('/v1/auth/') || path.startsWith('/v1/downloads/')) return 'account'
  if (path.startsWith('/v1/desktop/')) return 'desktop'
  if (path === '/v1/release-candidates') return 'release-pipeline'
  if (path.startsWith('/v1/billing/')) return 'billing-provider'
  return 'public'
}

function isMutation(method) {
  return !['GET', 'HEAD', 'OPTIONS'].includes(method)
}

function authFor(path, method) {
  if (path.startsWith('/v1/admin/')) {
    // Every admin route is origin-gated, including the CSRF bootstrap that
    // carries no session.
    const origin = { adminOrigin: [] }
    if (path === '/v1/admin/auth/csrf') return ['admin-origin', [origin]]
    if (path === '/v1/admin/auth/login' || path.startsWith('/v1/admin/auth/setup/')) {
      return ['admin-csrf', [{ ...origin, adminCsrfCookie: [], adminCsrfHeader: [] }]]
    }
    if (path === '/v1/admin/auth/me') return ['admin-session', [{ ...origin, adminSession: [] }]]
    return isMutation(method)
      ? ['admin-session-csrf', [{ ...origin, adminSession: [], adminCsrfCookie: [], adminCsrfHeader: [] }]]
      : ['admin-session', [{ ...origin, adminSession: [] }]]
  }
  if (path.startsWith('/v1/sync/')) return ['desktop-token-signed-requests', [{ desktopToken: [] }]]
  if (path.startsWith('/v1/billing/')) return ['provider-signature', [{ stripeSignature: [] }]]
  if (path === '/v1/release-candidates') return ['release-pipeline-token', [{ releasePipelineToken: [] }]]
  if (path.startsWith('/v1/desktop/')) {
    if (path === '/v1/desktop/link') return ['single-use-link-code', []]
    return ['desktop-token', [{ desktopToken: [] }]]
  }
  if (path.startsWith('/v1/account/') || path.startsWith('/v1/downloads/')) {
    return isMutation(method)
      ? ['browser-session-csrf', [{ browserSession: [], browserCsrfCookie: [], browserCsrfHeader: [] }]]
      : ['browser-session', [{ browserSession: [] }]]
  }
  if (path.startsWith('/v1/auth/')) {
    if (path === '/v1/auth/csrf' || path === '/v1/auth/registration') return ['public', []]
    if (path === '/v1/auth/me') return ['browser-session', [{ browserSession: [] }]]
    if (path === '/v1/auth/logout' || path === '/v1/auth/email/verification/request') {
      return ['browser-session-csrf', [{ browserSession: [], browserCsrfCookie: [], browserCsrfHeader: [] }]]
    }
    return ['browser-csrf', [{ browserCsrfCookie: [], browserCsrfHeader: [] }]]
  }
  if (path === '/v1/support/diagnostics') {
    return ['desktop-token-or-browser-session-csrf-or-anonymous', [
      { desktopToken: [] },
      { browserSession: [], browserCsrfCookie: [], browserCsrfHeader: [] },
      {},
    ]]
  }
  if (path === '/v1/internal/mail/health') return ['mail-health-secret', [{ mailHealthSecret: [] }]]
  if (path.startsWith('/v1/internal/mail/')) return ['mail-internal-secret', [{ mailInternalSecret: [] }]]
  if (path.startsWith('/v1/mail/')) {
    return isMutation(method)
      ? ['oidc-bearer-or-browser-session-csrf', [{ oidcBearer: [] }, { browserSession: [], browserCsrfCookie: [], browserCsrfHeader: [] }]]
      : ['oidc-bearer-or-browser-session', [{ oidcBearer: [] }, { browserSession: [] }]]
  }
  if (path.startsWith('/.well-known/openpgpkey/')) return ['public', []]
  if (path === '/.well-known/openid-configuration' || path === '/oauth/keys' || path === '/oauth/authorize') return ['public', []]
  if (path === '/oauth/authorize/callback') return ['browser-session', [{ browserSession: [] }]]
  if (path === '/oauth/token' || path === '/oauth/userinfo' || path === '/oauth/introspect' || path === '/oauth/revoke') return ['oidc-client-or-bearer', []]
  if (path === '/v1/support/requests' || path.startsWith('/v1/support/access')) {
    return ['browser-csrf', [{ browserCsrfCookie: [], browserCsrfHeader: [] }]]
  }
  return ['public', []]
}

function words(value) {
  return value.replace(/([a-z0-9])([A-Z])/g, '$1 $2').replaceAll('-', ' ').toLowerCase()
}

function operationId(method, path) {
  const pieces = path.match(/[A-Za-z0-9]+/g) ?? []
  return method.toLowerCase() + pieces.map((piece) => piece[0].toUpperCase() + piece.slice(1)).join('')
}

function availability(path) {
  if (path === '/.well-known/openid-configuration' || path.startsWith('/oauth/') || path.startsWith('/v1/account/oidc/')) return 'configured-oidc-only'
  if (path.startsWith('/v1/mail/') || path.startsWith('/v1/internal/mail/') || path.startsWith('/.well-known/openpgpkey/')) return 'configured-mail-only'
  if (path.startsWith('/v1/sync/')) return 'operator-enabled'
  if (path.startsWith('/v1/billing/') || path.startsWith('/v1/account/billing') || /^\/v1\/admin\/users\/[^/]+\/billing\//.test(path)) return 'configured-billing-only'
  if (path.startsWith('/v1/admin/')) return 'configured-admin-only'
  if (path.includes('/passkey/')) return 'configured-webauthn-only'
  return 'shipped'
}

function parameterName(segment) {
  if (segment === 'ticket') return 'Opaque ticket value. Never log or persist it in plaintext.'
  return `Opaque ${words(segment)}.`
}

function build(profile) {
  const registrations = registeredHandlers().filter((route) => route.registration !== '/' && (profile === 'project' || !route.projectOnly))
  const paths = {}
  const operationIds = new Set()

  for (const route of registrations) {
    const { registration: path, method } = route
    paths[path] ??= {}
    const id = operationId(method, path)
    assert.ok(!operationIds.has(id), `duplicate OpenAPI operationId ${id}`)
    assert.ok(!paths[path][method.toLowerCase()], `duplicate OpenAPI operation ${method} ${path}`)
    operationIds.add(id)
    const [authClass, security] = authFor(path, method)
    const key = `${method} ${path}`
    const parameters = [
      ...[...path.matchAll(/{([A-Za-z0-9]+)}/g)].map((match) => ({
        name: match[1],
        in: 'path',
        required: true,
        description: parameterName(match[1]),
        schema: { type: 'string', minLength: 1 },
      })),
      ...(queryParameters[key] ?? []).map((parameter) => ({ in: 'query', required: false, ...parameter })),
      ...(headerParameters[key] ?? []).map((parameter) => ({ in: 'header', required: false, ...parameter })),
    ]
    paths[path][method.toLowerCase()] = {
      operationId: id,
      summary: `${method} ${words(route.handler)}`,
      tags: [tagFor(path)],
      security,
      parameters,
      responses: {
        '2XX': { description: 'Successful response. Exact status and body are defined in API.md and handler tests.' },
        default: {
          description: 'Error response.',
          content: { 'application/json': { schema: { $ref: '#/components/schemas/ErrorEnvelope' } } },
        },
      },
      'x-sesame-auth': authClass,
      'x-sesame-availability': availability(path),
      'x-sesame-handler': route.handler,
      'x-sesame-registration-pattern': route.registration,
    }
  }

  return {
    openapi: '3.1.1',
    jsonSchemaDialect: 'https://json-schema.org/draft/2020-12/schema',
    info: {
      title: 'Sesame vault-blind service API',
      version: '0.1.0',
      description: 'Generated endpoint, method, authentication, availability, and ownership contract. API.md remains the detailed closed request and response schema reference.',
      license: { name: 'AGPL-3.0-or-later', identifier: 'AGPL-3.0-or-later' },
    },
    servers: [{ url: 'https://api.example.invalid', description: 'Deployment-owned API origin placeholder.' }],
    tags: [
      ['health', 'Process and database health.'],
      ['public', 'Vault-blind public metadata.'],
      ['account', 'Optional browser account and support portal.'],
      ['desktop', 'Linked desktop account connection.'],
      ['release-pipeline', 'Protected release pipeline ingestion.'],
      ['billing-provider', 'Signed payment provider webhooks. Registered only when billing is configured.'],
      ['admin', 'Separate-origin administrator control plane.'],
      ['sync', 'Ciphertext-only Sync. Off until the operator turns it on. Changing requests carry a device signature.'],
      ['oidc', 'Optional OpenID Connect provider for Sesame apps. Off until configured.'],
      ['mail', 'Unified Sesame Mail directory, alias, custom domain, OpenPGP key, and app password management. Off until configured.'],
      ['mail-internal', 'Internal Sesame Mail directory, app-password verification, MTA hook, delivery feedback, and mail deletion endpoints for the mail engine. Off until configured.'],
      ['wkd', 'Public OpenPGP Web Key Directory endpoints for Sesame Mail domains. Off until configured.'],
    ].map(([name, description]) => ({ name, description })),
    paths: Object.fromEntries(Object.entries(paths).sort(([left], [right]) => left.localeCompare(right))),
    components: {
      securitySchemes: {
        browserSession: { type: 'apiKey', in: 'cookie', name: 'sesame_session' },
        browserCsrfCookie: { type: 'apiKey', in: 'cookie', name: 'sesame_csrf' },
        browserCsrfHeader: { type: 'apiKey', in: 'header', name: 'X-Sesame-CSRF' },
        adminSession: { type: 'apiKey', in: 'cookie', name: 'sesame_admin_session' },
        adminCsrfCookie: { type: 'apiKey', in: 'cookie', name: 'sesame_admin_csrf' },
        adminCsrfHeader: { type: 'apiKey', in: 'header', name: 'X-Sesame-CSRF' },
        adminOrigin: {
          type: 'apiKey',
          in: 'header',
          name: 'Origin',
          description: 'Must equal the configured admin origin. Admin routes refuse every request without one.',
        },
        desktopToken: { type: 'apiKey', in: 'header', name: 'Authorization', description: 'Exact form: Sesame <opaque device token>.' },
        releasePipelineToken: { type: 'apiKey', in: 'header', name: 'Authorization', description: 'Protected release-pipeline bearer credential.' },
        stripeSignature: { type: 'apiKey', in: 'header', name: 'Stripe-Signature', description: 'HMAC SHA-256 over the timestamp and the raw body with the endpoint secret, checked before the body is parsed.' },
        oidcBearer: { type: 'http', scheme: 'bearer', bearerFormat: 'JWT', description: 'Audience-scoped Sesame OIDC access token.' },
        mailInternalSecret: { type: 'apiKey', in: 'header', name: 'X-Sesame-Mail-Secret', description: 'Shared secret authenticating the Sesame Mail engine to internal directory and MTA hook endpoints.' },
        mailHealthSecret: { type: 'apiKey', in: 'header', name: 'X-Sesame-Mail-Health-Secret', description: 'Secret of the collector on the Mail host. It opens the health endpoint only.' },
      },
      schemas: {
        ErrorEnvelope: {
          type: 'object',
          additionalProperties: false,
          required: ['error'],
          properties: {
            error: {
              type: 'object',
              additionalProperties: false,
              required: ['code', 'message'],
              properties: {
                code: { type: 'string' },
                message: { type: 'string' },
              },
            },
          },
        },
      },
    },
    'x-sesame-generated-from': registrationFiles.map((name) => `internal/httpapi/${name}`),
    'x-sesame-deployment-profile': profile,
    'x-sesame-operation-count': operationIds.size,
  }
}

const rendered = Object.fromEntries(
  Object.keys(outputPaths).map((profile) => [profile, `${JSON.stringify(build(profile), null, 2)}\n`]),
)
const mode = process.argv[2]
if (mode === 'generate') {
  for (const [profile, outputPath] of Object.entries(outputPaths)) {
    mkdirSync(dirname(outputPath), { recursive: true })
    writeFileSync(outputPath, rendered[profile], 'utf8')
  }
  console.log(`OpenAPI generated: ${counts(rendered)}.`)
} else if (mode === 'check') {
  for (const [profile, outputPath] of Object.entries(outputPaths)) {
    const current = readFileSync(outputPath, 'utf8')
    assert.equal(current, rendered[profile], `${outputPath} is stale; run npm run openapi:generate`)
  }
  console.log(`OpenAPI checked: ${counts(rendered)}.`)
} else {
  console.error('Usage: node scripts/openapi.mjs generate|check')
  process.exitCode = 2
}

function counts(documents) {
  return Object.entries(documents).map(([profile, text]) => `${JSON.parse(text)['x-sesame-operation-count']} ${profile} operations`).join(', ')
}
