import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { chmodSync, mkdtempSync, renameSync, rmSync } from 'node:fs'
import { CheckError, checkBeforeStart, composeArgs, disable, doctor, locked } from './mail-runtime.mjs'

const env = { ...process.env }
delete env.SESAME_MAIL_SETUP_PASSWORD

function compose(...args) {
  const result = spawnSync('docker', [...composeArgs, ...args], {
    env, stdio: ['ignore', 'ignore', 'inherit'], timeout: 600_000,
  })
  if (result.status !== 0) throw new Error()
}

let step = 'checking the installation'
async function start(smtp, limits) {
  Object.assign(env, limits)
  compose('config', '--quiet')
  step = 'starting the local account services'
  compose('up', '-d', '--wait', '--wait-timeout', '120', 'mail-router', 'mail-engine-db')
  if (smtp) compose('stop', 'mail-smtp')
  compose('stop', 'mail-engine')
  compose('up', '-d', '--force-recreate', '--no-deps', '--wait', '--wait-timeout', '120', 'mail-router')
  const staging = mkdtempSync('.env.mail/certificate-')
  try {
    const root = staging + '/root.crt'
    compose('cp', 'mail-router:/data/caddy/pki/authorities/local/root.crt', root)
    chmodSync(root, 0o644)
    renameSync(root, '.env.mail/root.crt')
  } finally {
    rmSync(staging, { recursive: true })
  }
  step = 'configuring the mail engine'
  env.SESAME_MAIL_SETUP_PASSWORD = randomBytes(32).toString('base64url')
  try {
    compose('--profile', 'setup', 'up', '-d', '--force-recreate', '--no-deps', 'mail-setup')
    compose('--profile', 'setup', 'run', '--rm', '--no-deps', '-T', 'mail-provision')
  } finally {
    delete env.SESAME_MAIL_SETUP_PASSWORD
    compose('--profile', 'setup', 'rm', '-s', '-f', '-v', 'mail-setup', 'mail-provision')
  }
  step = 'starting the mail engine'
  compose('up', '-d', '--force-recreate', '--no-deps', '--wait', '--wait-timeout', '120', 'mail-engine')
  if (smtp) {
    step = 'starting local SMTP on 127.0.0.1:2525'
    compose('up', '-d', '--force-recreate', '--no-deps', 'mail-smtp')
  }
  step = 'checking Mail after startup'
  await doctor({ enroll: true, limits })
}

try {
  await locked(async () => {
    const { smtp, initial, limits } = checkBeforeStart()
    try {
      await start(smtp, limits)
    } catch (error) {
      if (initial) {
        try {
          disable()
        } catch {
          throw new CheckError('Mail setup failed. Some services may still be running. Check the installation and disable Mail.')
        }
      }
      throw error
    }
  })
} catch (error) {
  if (error instanceof CheckError) console.error(error.message)
  else console.error(error.code === 'EEXIST' ? 'Mail setup is already in progress.' : 'Mail startup failed while ' + step + '.')
  process.exitCode = 1
}
