// One-command setup for a self-hosted Sesame server.
//
//   npm run setup
//
// Generates this deployment's own signing and encryption keys, resolves the
// repository build context, and writes them to
// deploy/compose/.env. Nothing here reaches a Sesame-owned key, domain, or
// account: every secret is created locally and stays in an ignored file.
//
// Re-running is safe. A value that already exists is kept, because rotating
// the admin encryption key silently locks out every administrator whose MFA
// secret was written under the old one. Variables this script does not manage
// are preserved, so an operator can add SMTP or proxy settings without losing
// them on the next run.

import { createPrivateKey, createPublicKey, randomBytes } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync } from 'node:fs'
import { dirname, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { localNamePepper, parseEnvText, renderEnvFile, unmanagedEnvLines, writeEnvFileAtomic } from './setup-lib.mjs'

const serverRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const composeDirectory = resolve(serverRoot, 'deploy', 'compose')
const envPath = resolve(composeDirectory, '.env')

function toComposePath(absolute) {
  return relative(composeDirectory, absolute).replaceAll('\\', '/')
}

/** Ed25519 public half of the capability signing seed, for the portal build. */
function capabilityPublicKey(seed) {
  const bytes = Buffer.from(seed, 'base64url')
  if (bytes.length !== 32 && bytes.length !== 64) return ''
  const der = Buffer.concat([
    Buffer.from('302e020100300506032b657004220420', 'hex'),
    bytes.subarray(0, 32),
  ])
  const key = createPrivateKey({ key: der, format: 'der', type: 'pkcs8' })
  const spki = createPublicKey(key).export({ format: 'der', type: 'spki' })
  return spki.subarray(spki.length - 32).toString('base64url')
}

const existingText = existsSync(envPath) ? readFileSync(envPath, 'utf8') : ''
const existing = parseEnvText(existingText)
const created = []
const value = (name, make) => {
  const current = existing.get(name)
  if (current) return current
  created.push(name)
  return make()
}

const secret = () => randomBytes(32).toString('base64url')
const accountOrigin = value('SESAME_ACCOUNT_ORIGIN', () => 'http://localhost:4175')
const adminOrigin = value('SESAME_ADMIN_ORIGIN', () => 'http://localhost:4174')
const secureCookiesFor = (origin) => (origin.startsWith('https://') ? 'true' : 'false')
const capabilitySigningKey = value('SESAME_CAPABILITY_SIGNING_KEY', secret)
if (existing.has('SESAME_NAME_PEPPER') && localNamePepper(existing).length < 32) {
  console.error('SESAME_NAME_PEPPER must be a literal value of at least 32 characters. Restore the original value in deploy/compose/.env before running setup.')
  process.exit(1)
}
const settings = new Map([
  ['SESAME_DATABASE_PASSWORD', value('SESAME_DATABASE_PASSWORD', secret)],
  ['SESAME_DATABASE_OWNER_PASSWORD', value('SESAME_DATABASE_OWNER_PASSWORD', secret)],
  ['SESAME_DATABASE_APP_PASSWORD', value('SESAME_DATABASE_APP_PASSWORD', secret)],
  ['SESAME_DATABASE_BACKUP_PASSWORD', value('SESAME_DATABASE_BACKUP_PASSWORD', secret)],
  ['SESAME_CAPABILITY_SIGNING_KEY', capabilitySigningKey],
  ['SESAME_ADMIN_ENCRYPTION_KEY', value('SESAME_ADMIN_ENCRYPTION_KEY', secret)],
  ['SESAME_ADMIN_IP_PEPPER', value('SESAME_ADMIN_IP_PEPPER', secret)],
  ['SESAME_NAME_PEPPER', value('SESAME_NAME_PEPPER', secret)],
  ['SESAME_ACCOUNT_ORIGIN', accountOrigin],
  ['SESAME_ADMIN_ORIGIN', adminOrigin],
  ['SESAME_SESSION_SECURE', value('SESAME_SESSION_SECURE', () => secureCookiesFor(accountOrigin))],
  ['SESAME_ADMIN_SESSION_SECURE', value('SESAME_ADMIN_SESSION_SECURE', () => secureCookiesFor(adminOrigin))],
  ['SESAME_PUBLIC_SITE_ORIGIN', value('SESAME_PUBLIC_SITE_ORIGIN', () => '')],
  ['SESAME_API_ORIGIN', value('SESAME_API_ORIGIN', () => 'http://localhost:8787')],
  // The portal links back to a public site. Without one it points at itself,
  // because its runtime configuration requires an absolute origin.
  ['SESAME_SITE_ORIGIN', value('SESAME_SITE_ORIGIN', () => existing.get('SESAME_PUBLIC_SITE_ORIGIN') || 'http://localhost:4175')],
  // Only used by a deployment with no administration portal. With one, the
  // API reads the `registration_mode` feature flag from the database, which
  // is what the administration portal changes.
  ['SESAME_REGISTRATION_MODE', value('SESAME_REGISTRATION_MODE', () => 'invite')],
])

settings.set('SESAME_SERVER_CONTEXT', toComposePath(serverRoot))

settings.set('SESAME_CAPABILITY_PUBLIC_KEY', capabilityPublicKey(capabilitySigningKey))

mkdirSync(composeDirectory, { recursive: true })
const preserved = unmanagedEnvLines(existingText, settings.keys())
writeEnvFileAtomic(envPath, renderEnvFile({ settings, preservedLines: preserved }), 0o600)

console.log(`Wrote ${toComposePath(envPath)}`)
console.log(created.length > 0
  ? `Generated ${created.length} new local secret(s): ${created.join(', ')}`
  : 'Kept every existing secret. Rotating the admin key would lock out existing administrators.')
console.log('')
console.log('Database connections:')
console.log('  SESAME_DATABASE_PASSWORD is the bootstrap superuser, used only to create the roles.')
console.log('  migrate service connects as sesame_owner (schema changes) through DATABASE_URL.')
console.log('  api service connects as sesame_app (data only) through DATABASE_URL.')
console.log('  pg_dump connects as sesame_backup (read-only).')
console.log('')
console.log('Next:')
console.log('  1. docker compose -f deploy/compose/compose.yaml up --build')
console.log('  2. npm run admin:bootstrap -- bootstrap you@example.com')
console.log('  3. Open http://localhost:4175 for the account portal, 4174 for administration.')
console.log('     Local mail is at http://localhost:8025.')
