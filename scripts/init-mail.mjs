import { randomBytes } from 'node:crypto'
import { lstatSync, mkdtempSync, renameSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { writeEnvFileAtomic } from './setup-lib.mjs'

const secret = () => randomBytes(32).toString('base64url')

function initialize(directory) {
  if (!lstatSync(directory).isDirectory()) throw new Error()
  process.chdir(directory)
  const target = lstatSync('.')
  if (process.platform !== 'win32' && (target.uid !== process.getuid() || (target.mode & 0o077))) throw new Error()
  for (const file of ['plan.json', 'compose.mail.yaml', 'compose.mail-accounts.yaml']) {
    if (!lstatSync(file).isFile()) throw new Error()
  }
  if (lstatSync('.env.mail', { throwIfNoEntry: false })) throw Object.assign(new Error(), { code: 'EEXIST' })
  const staging = mkdtempSync('.env.mail-')
  try {
    writeSettings(staging)
    renameSync(staging, '.env.mail')
  } catch (error) {
    rmSync(staging, { recursive: true, force: true })
    throw error
  }
}

function writeSettings(staging) {
  const write = (name, body) => writeEnvFileAtomic(join(staging, name), body)
  const owner = secret()
  const app = secret()
  const directorySecret = secret()
  const enginePassword = secret()
  write('engine-db', `POSTGRES_PASSWORD=${enginePassword}\n`)
  write('engine', `SESAME_MAIL_DB_PASSWORD=${enginePassword}\n`)
  write('provision', `SESAME_MAIL_INTERNAL_SECRET=${directorySecret}\n`)
  write('database', [
    `POSTGRES_PASSWORD=${secret()}`,
    `SESAME_DATABASE_OWNER_PASSWORD=${owner}`,
    `SESAME_DATABASE_APP_PASSWORD=${app}`,
    `SESAME_DATABASE_BACKUP_PASSWORD=${secret()}`,
    '',
  ].join('\n'))
  write('migrate', `DATABASE_URL=postgres://sesame_owner:${owner}@mail-db:5432/sesame?sslmode=disable\n`)
  write('api', [
    `DATABASE_URL=postgres://sesame_app:${app}@mail-db:5432/sesame?sslmode=disable`,
    `SESAME_CAPABILITY_SIGNING_KEY=${secret()}`,
    `SESAME_ADMIN_IP_PEPPER=${secret()}`,
    `SESAME_NAME_PEPPER=${secret()}`,
    `SESAME_MAIL_INTERNAL_SECRET=${directorySecret}`,
    `SESAME_OIDC_SIGNING_KEY=${secret()}`,
    `SESAME_OIDC_SUBJECT_PEPPER=${secret()}`,
    `SESAME_OIDC_CRYPTO_KEY=${secret()}`,
    '',
  ].join('\n'))
}

try {
  if (process.argv.length !== 3) throw new Error()
  initialize(process.argv[2])
} catch (error) {
  console.error(error.code === 'EEXIST'
    ? 'Mail settings already exist. Keep the original .env.mail directory.'
    : 'Could not initialize Mail. Use a private installation directory created with --mail-domain.')
  process.exitCode = 1
}
