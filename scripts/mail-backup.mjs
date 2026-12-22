import { spawnSync } from 'node:child_process'
import { createWriteStream, existsSync, mkdirSync, mkdtempSync, rmSync, unlinkSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { pipeline } from 'node:stream/promises'
import {
  ageEnvironment, assertPrivateIdentityFile, assertRecipientsFile, ChildSupervisor, childFailed,
  Meter, openRegularFile, syncDirectory,
} from './encrypted-file.mjs'
import {
  clusterIds, compose, composeArgs, configuration, databases, digest, docker, doctor, installation,
  locked, query, recipientLimits, settings, settingsFiles, stateFile, storage,
} from './mail-runtime.mjs'
import { writeEnvFileAtomic } from './setup-lib.mjs'

const manifestName = 'settings.age'
const limit = 128 * 1024
const marker = '.env.mail/restoring'

function transformSettings(args, input) {
  const result = spawnSync('age', args, { input, env: ageEnvironment(), maxBuffer: limit, timeout: 30_000 })
  if (result.status !== 0 || !result.stdout.length) throw new Error()
  return result.stdout
}

async function transfer(db, ageArgs, output) {
  const supervisor = new ChildSupervisor()
  const operation = output ? ['pg_dump', '-Fc'] : ['pg_restore', '--exit-on-error', '--single-transaction']
  const sql = ['docker', [...composeArgs, 'exec', '-T', db.service, ...operation, '-U', db.user, '-d', db.user], process.env]
  const age = ['age', ageArgs, ageEnvironment()]
  const [reader, writer] = output ? [sql, age] : [age, sql]
  const meter = new Meter()
  try {
    const source = supervisor.spawn(reader[0], reader[1], { env: reader[2], stdio: ['ignore', 'pipe', 'ignore'] })
    const sink = supervisor.spawn(writer[0], writer[1], { env: writer[2], stdio: ['pipe', output ? 'pipe' : 'ignore', 'ignore'] })
    const [a, b] = await Promise.all([
      source.exit, sink.exit, pipeline(source.child.stdout, sink.child.stdin),
      output && pipeline(sink.child.stdout, meter, createWriteStream(output, { flags: 'wx', mode: 0o600, flush: true })),
    ])
    if (childFailed(a) || childFailed(b)) throw new Error()
    if (output) return meter.digest().sha256
  } finally {
    await supervisor.terminateAll()
  }
}

export async function backup(directory, recipients) {
  await assertRecipientsFile(recipients)
  const args = ['-R', resolve(recipients)]
  const state = await doctor()
  const smtp = Boolean(configuration().services['mail-smtp'])
  const manifest = { version: 1, installation: installation(), state, files: settings(), checksums: {} }
  mkdirSync(directory, { mode: 0o700 })
  try {
    if (smtp) compose('stop', 'mail-smtp')
    compose('stop', 'mail-router', 'mail-engine', 'mail-api')
    for (const db of databases) {
      manifest.checksums[db.file] = await transfer(db, args, join(directory, db.file))
    }
  } finally {
    compose('up', '-d', '--no-deps', '--no-recreate', '--wait', 'mail-api', 'mail-router', 'mail-engine')
    if (smtp) compose('up', '-d', '--no-deps', '--no-recreate', 'mail-smtp')
  }
  await doctor({ starting: true })
  const encrypted = transformSettings(args, JSON.stringify(manifest))
  writeEnvFileAtomic(join(directory, manifestName), encrypted)
  await syncDirectory(directory)
  await syncDirectory(dirname(resolve(directory)))
  return digest(encrypted)
}

async function readManifest(directory, receipt, args) {
  if (!/^[a-f0-9]{64}$/.test(receipt)) throw new Error()
  const { handle, info } = await openRegularFile(join(directory, manifestName))
  try {
    if (info.size > limit) throw new Error()
    const bytes = Buffer.alloc(info.size)
    const { bytesRead } = await handle.read(bytes)
    if (bytesRead !== info.size || digest(bytes) !== receipt) throw new Error()
    const manifest = JSON.parse(transformSettings(args, bytes))
    if (manifest.version !== 1 || manifest.installation !== installation()) throw new Error()
    if (Object.keys(manifest.files).sort().join() !== settingsFiles.join()) throw new Error()
    if (digest(JSON.stringify([manifest.installation, manifest.files])) !== manifest.state.settings) throw new Error()
    recipientLimits(manifest.state.recipientLimits)
    return manifest
  } finally {
    await handle.close()
  }
}

async function stageDump(source, destination, expected) {
  const { handle } = await openRegularFile(source)
  try {
    const meter = new Meter()
    await pipeline(handle.createReadStream(), meter, createWriteStream(destination, { flags: 'wx', mode: 0o600 }))
    if (meter.digest().sha256 !== expected) throw new Error()
  } finally {
    await handle.close()
  }
}

function requireUnusedProject() {
  const { name, volumes } = configuration()
  const existing = new Set(docker('volume', 'ls', '-q').split('\n'))
  for (const [key, volume] of Object.entries(volumes)) {
    if (key.startsWith('mail-') && existing.has(volume.name)) throw new Error()
  }
  const services = docker('ps', '-a', '--filter', 'label=com.docker.compose.project=' + name,
    '--format', '{{.Label "com.docker.compose.service"}}')
  if (services.split('\n').some(service => service.startsWith('mail-'))) throw new Error()
  return name
}

function invalidateAccess() {
  query(databases[0], `
    BEGIN;
    DELETE FROM sesame_oidc_access_tokens;
    DELETE FROM sesame_oidc_refresh_tokens;
    DELETE FROM sesame_oidc_auth_requests;
    DELETE FROM sesame_webauthn_sessions;
    DELETE FROM sesame_account_tokens;
    DELETE FROM sesame_sessions;
    UPDATE sesame_accounts SET security_generation = security_generation + 1;
    UPDATE sesame_beta_invites SET revoked_at = NOW() WHERE revoked_at IS NULL AND uses < max_uses;
    COMMIT;
  `)
}

export async function restore(directory, receipt, identity) {
  if (existsSync('.env.mail')) throw new Error()
  await assertPrivateIdentityFile(identity)
  const args = ['-d', '-i', resolve(identity)]
  const manifest = await readManifest(directory, receipt, args)
  const staging = mkdtempSync(join(tmpdir(), 'sesame-mail-restore-'))
  try {
    for (const { file } of databases) {
      await stageDump(join(directory, file), join(staging, file), manifest.checksums[file])
    }
    mkdirSync('.env.mail', { mode: 0o700 })
    await locked(async () => {
      writeEnvFileAtomic(marker, 'incomplete\n')
      for (const name of settingsFiles) writeEnvFileAtomic('.env.mail/' + name, manifest.files[name])
      await syncDirectory('.env.mail')
      const project = requireUnusedProject()
      compose('up', '-d', '--wait', 'mail-db', 'mail-engine-db')
      if (clusterIds().some(id => manifest.state.clusters.includes(id))) throw new Error()
      for (const db of databases) {
        if (query(db, "SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace") !== '0') throw new Error()
      }
      for (const db of databases) await transfer(db, [...args, join(staging, db.file)])
      invalidateAccess()
      writeEnvFileAtomic(stateFile, JSON.stringify({ ...manifest.state, project, clusters: storage(), pendingTLS: true }))
      await syncDirectory('.env.mail')
      unlinkSync(marker)
      await syncDirectory('.env.mail')
    })
  } finally {
    rmSync(staging, { recursive: true, force: true })
  }
}
