import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { createWriteStream, readdirSync, readFileSync } from 'node:fs'
import { mkdtemp, readFile, readdir, rm, stat, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { tmpdir } from 'node:os'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'
import { randomBytes } from 'node:crypto'
import { Readable, Transform } from 'node:stream'
import { pipeline } from 'node:stream/promises'
import { gunzipSync } from 'node:zlib'
import test from 'node:test'
import { fileIO } from './deploy-io.mjs'
import {
  assertUsableBackup,
  attestationArgs,
  attestationTarget,
  classifyDeployment,
  compareVersions,
  deployRelease,
  parseBackupRecipients,
  parseRelease,
  pgDumpArguments,
  readDeployedState,
  rehearsalEnvFile,
  rewriteEnvImages,
  rollbackRelease,
  writeEncryptedBackup,
} from './deploy-release-lib.mjs'

const COMMIT = 'a'.repeat(40)
const DIGEST = `sha256:${'b'.repeat(64)}`
const DIGEST2 = `sha256:${'c'.repeat(64)}`
const RELEASE_REPOSITORY = 'usesesame/sesame-server'
const IMAGE_REPOSITORIES = {
  api: `ghcr.io/${RELEASE_REPOSITORY}-api`,
  account: `ghcr.io/${RELEASE_REPOSITORY}-account`,
  admin: `ghcr.io/${RELEASE_REPOSITORY}-admin`,
}
const RECIPIENTS = ['age1fictionalrecipientone', 'age1fictionalrecipienttwo']
const FAKE_AGE_KEY = 0x5a
const ENV_TEXT = [
  'SESAME_DATABASE_PASSWORD=secret-database',
  'SESAME_API_IMAGE=registry.test.invalid/api@sha256:' + '9'.repeat(64),
  'SESAME_TRUSTED_PROXIES=10.0.0.0/8',
  'SESAME_ACCOUNT_IMAGE=registry.test.invalid/account@sha256:' + '9'.repeat(64),
  'SESAME_ADMIN_IMAGE=registry.test.invalid/admin@sha256:' + '9'.repeat(64),
  'SESAME_CAPABILITY_SIGNING_KEY=secret-capability',
].join('\n')

function backupPayload() {
  return Buffer.concat([Buffer.from('-- PostgreSQL database dump\n'), randomBytes(4096)])
}

function fakeAgeEncrypt() {
  const calls = { runs: 0 }
  const encrypt = async (source, destination) => {
    calls.runs += 1
    const digest = createHash('sha256')
    let bytes = 0
    await pipeline(
      source,
      new Transform({
        transform(chunk, encoding, callback) {
          const ciphertext = Buffer.from(chunk.map((byte) => byte ^ FAKE_AGE_KEY))
          digest.update(ciphertext)
          bytes += ciphertext.length
          callback(null, ciphertext)
        },
      }),
      createWriteStream(destination, { flags: 'wx', mode: 0o600 }),
    )
    return { sha256: digest.digest('hex'), bytes }
  }
  return { encrypt, calls }
}

function decryptFakeAge(ciphertext) {
  return Buffer.from(ciphertext.map((byte) => byte ^ FAKE_AGE_KEY))
}

function manifest(version, digest = DIGEST) {
  return JSON.stringify({
    schemaVersion: 1,
    version,
    commit: COMMIT,
    images: {
      api: `${IMAGE_REPOSITORIES.api}@${digest}`,
      account: `${IMAGE_REPOSITORIES.account}@${digest}`,
      admin: `${IMAGE_REPOSITORIES.admin}@${digest}`,
    },
  })
}

function releaseOf(version, digest) {
  return parseRelease(manifest(version, digest))
}

const PROD_ENV = '/host/deploy/compose/.env.production'

function fakeIO(overrides = {}) {
  const files = new Map()
  const calls = { pull: 0, backup: 0, rehearse: 0, migrations: 0, candidate: 0, switch: 0, up: 0, live: 0, attestation: 0, attestations: [], recipients: null }
  const io = {
    files,
    calls,
    async readText(path) {
      const value = files.get(path)
      if (value === undefined) {
        const error = new Error('missing file')
        error.code = 'ENOENT'
        throw error
      }
      return value.toString('utf8')
    },
    async writeText(path, text) { files.set(path, Buffer.from(text)) },
    async writeBinary(path, bytes) { files.set(path, bytes) },
    async writeJSONAtomic(path, value) { files.set(path, Buffer.from(JSON.stringify(value, null, 2))) },
    async renamePath(from, to) {
      const value = files.get(from)
      if (value === undefined) {
        const error = new Error('missing file')
        error.code = 'ENOENT'
        throw error
      }
      files.set(to, value)
      files.delete(from)
    },
    async exists(path) { return files.has(path) },
    async mkdirp() {},
    async unlink(path) { files.delete(path) },
    async pullImage() { calls.pull += 1 },
    async inspectImage(reference) {
      const digest = reference.split('@')[1]
      return { repoDigests: [`${reference.split('@')[0]}@${digest}`], labels: { 'org.opencontainers.image.version': '1.1.0', 'org.opencontainers.image.revision': COMMIT } }
    },
    async verifyImageAttestation(target) {
      calls.attestation += 1
      calls.attestations.push(target)
    },
    async takeBackup(path, recipients) {
      calls.backup += 1
      calls.recipients = recipients
      const compressed = gzipSync(backupPayload())
      files.set(path, compressed)
      return { sha256: createHash('sha256').update(compressed).digest('hex'), bytes: compressed.length }
    },
    async rehearse() { calls.rehearse += 1; return { ok: true } },
    async backupRecipients() { return [...RECIPIENTS] },
    async runMigrations() { calls.migrations += 1; return { ok: true } },
    async candidateHealth() { calls.candidate += 1; return { ok: true, version: '1.1.0', commit: COMMIT } },
    async switchTraffic(stagingPath) {
      calls.switch += 1
      const value = files.get(stagingPath)
      if (value === undefined) {
        const error = new Error('missing file')
        error.code = 'ENOENT'
        throw error
      }
      files.set(PROD_ENV, value)
      files.delete(stagingPath)
      return { ok: true }
    },
    async composeUp() { calls.up += 1; return { ok: true } },
    async liveHealth() {
      calls.live += 1
      return calls.live === 1 ? { ok: false, error: 'nothing is serving' } : { ok: true, version: '1.1.0', commit: COMMIT }
    },
    now: () => '2026-09-07T00:00:00.000Z',
  }
  return Object.assign(io, overrides)
}

function seedEnvironment(io, { current = null, history = [], pending = null } = {}) {
  io.files.set(PROD_ENV, Buffer.from(ENV_TEXT))
  if (current || history.length > 0) io.files.set('/state/deployed.json', Buffer.from(JSON.stringify({ schemaVersion: 1, current, history })))
  if (pending) io.files.set('/state/pending.json', Buffer.from(JSON.stringify(pending)))
}

const env = { root: '/state', prodEnvPath: PROD_ENV }

test('parses the release manifest and binds it to its exact bytes', () => {
  const release = releaseOf('1.1.0')
  assert.equal(release.version, '1.1.0')
  assert.equal(release.commit, COMMIT)
  assert.equal(release.setDigest, createHash('sha256').update(manifest('1.1.0')).digest('hex'))
  assert.equal(release.images.api.digest, DIGEST)
})

test('parses the workflow-generated manifest shape with named image objects', () => {
  const image = (name, digest) => ({ reference: `${name}@${digest}`, name, digest })
  const workflowManifest = (version, digest) => JSON.stringify({
    schemaVersion: 1,
    version,
    commit: COMMIT,
    images: {
      api: image('registry.test.invalid/api', digest),
      account: image('registry.test.invalid/account', digest),
      admin: image('registry.test.invalid/admin', digest),
    },
  })
  const release = parseRelease(workflowManifest('1.1.0', DIGEST))
  assert.equal(release.version, '1.1.0')
  assert.equal(release.commit, COMMIT)
  assert.equal(release.images.api.reference, `registry.test.invalid/api@${DIGEST}`)
  assert.equal(release.images.api.digest, DIGEST)
  assert.equal(release.images.account.digest, DIGEST)
  assert.equal(release.images.admin.digest, DIGEST)
  assert.equal(release.setDigest, createHash('sha256').update(workflowManifest('1.1.0', DIGEST)).digest('hex'))
})

test('rejects malformed manifests', () => {
  for (const broken of [
    '{"schemaVersion":2,"version":"1.0.0","commit":"' + COMMIT + '","images":{}}',
    '{"schemaVersion":1,"version":"1.0","commit":"' + COMMIT + '","images":{}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"abc","images":{}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":"registry.test.invalid/api:1.0.0","account":"registry.test.invalid/account@' + DIGEST + '","admin":"registry.test.invalid/admin@' + DIGEST + '"}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":"registry.test.invalid/api@' + DIGEST + '","account":"registry.test.invalid/account@' + DIGEST + '"}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":{"name":"registry.test.invalid/api","digest":"' + DIGEST + '"},"account":"registry.test.invalid/account@' + DIGEST + '","admin":"registry.test.invalid/admin@' + DIGEST + '"}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":{"reference":"registry.test.invalid/api@' + DIGEST + '","name":"registry.test.invalid/api"},"account":"registry.test.invalid/account@' + DIGEST + '","admin":"registry.test.invalid/admin@' + DIGEST + '"}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":{"reference":"registry.test.invalid/api@' + DIGEST + '","name":"registry.test.invalid/api","digest":"sha256:' + 'f'.repeat(64) + '"},"account":"registry.test.invalid/account@' + DIGEST + '","admin":"registry.test.invalid/admin@' + DIGEST + '"}}',
    '{"schemaVersion":1,"version":"1.0.0","commit":"' + COMMIT + '","images":{"api":{"reference":"registry.test.invalid/api@' + DIGEST + '","name":"registry.test.invalid/other","digest":"' + DIGEST + '"},"account":"registry.test.invalid/account@' + DIGEST + '","admin":"registry.test.invalid/admin@' + DIGEST + '"}}',
  ]) {
    assert.throws(() => parseRelease(broken))
  }
})

test('orders versions including prereleases', () => {
  assert.equal(compareVersions('1.2.3', '1.10.0'), -1)
  assert.equal(compareVersions('2.0.0', '2.0.0'), 0)
  assert.equal(compareVersions('2.0.0-rc.1', '2.0.0'), -1)
  assert.equal(compareVersions('1.0.0-alpha', '1.0.0-beta'), -1)
  assert.equal(compareVersions('1.0.0-1', '1.0.0-alpha'), -1)
  assert.equal(compareVersions('1.0.0-rc.2', '1.0.0-rc.10'), -1)
})

test('rewrites only the three image lines and refuses incomplete files', () => {
  const rewritten = rewriteEnvImages(ENV_TEXT, {
    api: { reference: 'registry.test.invalid/api@' + DIGEST },
    account: { reference: 'registry.test.invalid/account@' + DIGEST },
    admin: { reference: 'registry.test.invalid/admin@' + DIGEST },
  })
  assert.ok(rewritten.includes('SESAME_API_IMAGE=registry.test.invalid/api@' + DIGEST))
  assert.ok(rewritten.includes('SESAME_DATABASE_PASSWORD=secret-database'))
  assert.ok(rewritten.includes('SESAME_TRUSTED_PROXIES=10.0.0.0/8'))
  assert.ok(rewritten.includes('SESAME_CAPABILITY_SIGNING_KEY=secret-capability'))
  const missing = ENV_TEXT.replace(/SESAME_ADMIN_IMAGE=.*\n/, '')
  assert.throws(() => rewriteEnvImages(missing, { api: {}, account: {}, admin: {} }))
  const duplicated = ENV_TEXT.replace(/SESAME_TRUSTED_PROXIES=10\.0\.0\.0\/8\n/, 'SESAME_API_IMAGE=x\n')
  assert.throws(() => rewriteEnvImages(duplicated, { api: {}, account: {}, admin: {} }))
})

test('accepts only a usable gzip dump as the pre-deployment backup', async () => {
  const sha256 = await assertUsableBackup(gzipSync(backupPayload()))
  assert.match(sha256, /^[0-9a-f]{64}$/)
  await assert.rejects(() => assertUsableBackup(Buffer.from('plain text')))
  await assert.rejects(() => assertUsableBackup(gzipSync(Buffer.from('too small'))))
  await assert.rejects(() => assertUsableBackup(gzipSync(Buffer.from('deflate garbage without the dump marker'.repeat(64)))))
})

test('parses operator recipient lists separated by commas or newlines', () => {
  assert.deepEqual(parseBackupRecipients('age1one, age1two\nage1three'), ['age1one', 'age1two', 'age1three'])
  assert.deepEqual(parseBackupRecipients('ssh-ed25519 AAAA comment here'), ['ssh-ed25519 AAAA comment here'])
  assert.deepEqual(parseBackupRecipients(''), [])
  assert.deepEqual(parseBackupRecipients(undefined), [])
  assert.deepEqual(parseBackupRecipients(' , \n '), [])
})

test('streams the dump through the encryptor and publishes only ciphertext', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-stream-backup-'))
  try {
    const file = join(directory, 'backup.sql.gz.age')
    const payload = backupPayload()
    const { encrypt, calls } = fakeAgeEncrypt()
    const backup = await writeEncryptedBackup(Readable.from([payload.subarray(0, 19), payload.subarray(19)]), file, { recipients: RECIPIENTS, encrypt })
    assert.equal(calls.runs, 1)
    const published = await readFile(file)
    assert.notEqual(published[0], 0x1f)
    assert.deepEqual(gunzipSync(decryptFakeAge(published)), payload)
    assert.equal(backup.bytes, published.length)
    assert.equal(backup.sha256, createHash('sha256').update(published).digest('hex'))
    assert.equal((await stat(file)).mode & 0o777, 0o600)
    assert.deepEqual(await readdir(directory), ['backup.sql.gz.age'])
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('refuses to write a backup without recipients and without an encryption step', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-stream-backup-recipients-'))
  const file = join(directory, 'backup.sql.gz.age')
  try {
    const { encrypt, calls } = fakeAgeEncrypt()
    await assert.rejects(() => writeEncryptedBackup(Readable.from([backupPayload()]), file, { recipients: [], encrypt }), /No age recipients/)
    await assert.rejects(() => writeEncryptedBackup(Readable.from([backupPayload()]), file, { encrypt }), /No age recipients/)
    await assert.rejects(() => writeEncryptedBackup(Readable.from([backupPayload()]), file, { recipients: RECIPIENTS }), /encryption step/)
    assert.equal(calls.runs, 0)
    assert.deepEqual(await readdir(directory), [])
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('waits for a slow encryptor before it removes the staging file', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-stream-backup-slow-'))
  const file = join(directory, 'backup.sql.gz.age')
  let settled = false
  const encrypt = async (source, staging) => {
    try {
      await new Promise((resolveDelay) => setTimeout(resolveDelay, 50))
      await writeFile(staging, 'fictional partial ciphertext', { flag: 'wx', mode: 0o600 })
      throw new Error('age stopped when its input closed')
    } finally {
      settled = true
    }
  }
  async function* interrupted() {
    yield backupPayload().subarray(0, 1024)
    throw new Error('dump interrupted')
  }
  try {
    await assert.rejects(() => writeEncryptedBackup(Readable.from(interrupted()), file, { recipients: RECIPIENTS, encrypt }), /dump interrupted|age stopped/)
    assert.equal(settled, true, 'the backup writer returned while the encryptor was still running')
    await new Promise((resolveDelay) => setTimeout(resolveDelay, 100))
    assert.deepEqual(await readdir(directory), [])
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('refuses malformed and interrupted streamed backups without publishing a file', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-stream-backup-fail-'))
  const file = join(directory, 'backup.sql.gz.age')
  const { encrypt } = fakeAgeEncrypt()
  const options = { recipients: RECIPIENTS, encrypt }
  try {
    await assert.rejects(() => writeEncryptedBackup(Readable.from([randomBytes(4096)]), file, options), /does not contain a PostgreSQL dump/)
    assert.deepEqual(await readdir(directory), [])

    async function* interrupted() {
      yield backupPayload().subarray(0, 1024)
      throw new Error('dump interrupted')
    }
    await assert.rejects(() => writeEncryptedBackup(Readable.from(interrupted()), file, options), /dump interrupted/)
    assert.deepEqual(await readdir(directory), [])

    await assert.rejects(() => writeEncryptedBackup(Readable.from([backupPayload()]), file, { ...options, confirmSource: async () => { throw new Error('dump exited with an error') } }), /dump exited with an error/)
    assert.deepEqual(await readdir(directory), [])

    await writeFile(file, 'previous backup')
    await assert.rejects(() => writeEncryptedBackup(Readable.from([backupPayload()]), file, options), { code: 'EEXIST' })
    assert.equal(await readFile(file, 'utf8'), 'previous backup')
    assert.deepEqual(await readdir(directory), ['backup.sql.gz.age'])
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('classifies deployments', () => {
  const release = releaseOf('1.1.0')
  assert.deepEqual(classifyDeployment({ current: null, history: [] }, release), { action: 'bootstrap' })
  assert.deepEqual(classifyDeployment({ current: { version: '1.1.0', setDigest: release.setDigest }, history: [] }, release), { action: 'noop' })
  assert.deepEqual(classifyDeployment({ current: { version: '1.1.0', setDigest: 'other' }, history: [] }, release), { action: 'conflict' })
  assert.deepEqual(classifyDeployment({ current: { version: '2.0.0', setDigest: 'other' }, history: [] }, release), { action: 'stale' })
  assert.deepEqual(classifyDeployment({ current: { version: '1.0.0', setDigest: 'other' }, history: [] }, release), { action: 'deploy' })
})

test('bootstraps a first deployment with an encrypted backup and no env copy', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const release = releaseOf('1.1.0')
  const result = await deployRelease(io, { ...env, release })
  assert.equal(result.deployed, '1.1.0')
  assert.equal(io.calls.backup, 1)
  assert.deepEqual(io.calls.recipients, RECIPIENTS)
  assert.equal(io.calls.rehearse, 1)
  assert.equal(io.calls.migrations, 1)
  assert.equal(io.calls.candidate, 1)
  assert.equal(io.calls.switch, 1)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.1.0')
  assert.equal(state.current.setDigest, release.setDigest)
  assert.equal(state.current.backup.bytes > 1024, true)
  assert.ok(state.current.backup.file.endsWith('.sql.gz.age'))
  assert.equal(state.history.length, 1)
  assert.equal(state.history[0].action, 'bootstrap')
  assert.equal([...io.files.keys()].some((path) => path.startsWith('/state/history')), false)
  assert.ok(!io.files.has('/state/pending.json'))
  const liveEnv = (await io.readText(PROD_ENV)).split('\n').find((line) => line.startsWith('SESAME_API_IMAGE='))
  assert.equal(liveEnv, `SESAME_API_IMAGE=${release.images.api.reference}`)
})

test('refuses a deploy that has no backup recipients', async () => {
  const io = fakeIO({ backupRecipients: async () => [] })
  seedEnvironment(io)
  await assert.rejects(() => deployRelease(io, { ...env, release: releaseOf('1.1.0') }), /No age recipients/)
  assert.equal(io.calls.backup, 0)
  assert.equal([...io.files.keys()].some((path) => path.includes('backups')), false)
  const pending = JSON.parse(await io.readText('/state/pending.json'))
  assert.equal(pending.backup, undefined)
})

test('keeps production env secrets out of the deploy state', async () => {
  const io = fakeIO()
  const previous = { version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: releaseOf('1.0.0', DIGEST2).images, deployedAt: '2026-09-01T00:00:00.000Z', backup: { file: '/state/backups/old.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 }, previous: null }
  seedEnvironment(io, { current: previous, history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previous.images, from: null, at: '', backup: null }] })
  let liveCalls = 0
  io.liveHealth = async () => {
    liveCalls += 1
    return liveCalls === 1 ? { ok: true, version: '1.0.0', commit: COMMIT } : { ok: true, version: '1.1.0', commit: COMMIT }
  }
  await deployRelease(io, { ...env, release: releaseOf('1.1.0') })
  for (const [path, content] of io.files) {
    if (path === PROD_ENV) continue
    const text = content.toString('utf8')
    assert.ok(!text.includes('secret-database'), `${path} carries the database secret`)
    assert.ok(!text.includes('secret-capability'), `${path} carries the capability secret`)
  }
  assert.equal([...io.files.keys()].some((path) => path.startsWith('/state/history')), false)
})

test('deploys over a previous revision and records the rollback anchor', async () => {
  const io = fakeIO()
  const previous = { version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: releaseOf('1.0.0', DIGEST2).images, deployedAt: '2026-09-01T00:00:00.000Z', backup: { file: '/state/backups/old.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 }, previous: null }
  seedEnvironment(io, { current: previous, history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previous.images, from: null, at: '2026-09-01T00:00:00.000Z' }] })
  const release = releaseOf('1.1.0')
  let liveCalls = 0
  io.liveHealth = async () => {
    liveCalls += 1
    return liveCalls === 1 ? { ok: true, version: '1.0.0', commit: COMMIT } : { ok: true, version: '1.1.0', commit: COMMIT }
  }
  const result = await deployRelease(io, { ...env, release })
  assert.equal(result.from, '1.0.0')
  const state = await readDeployedState(io, '/state')
  assert.deepEqual(state.current.previous, { version: '1.0.0', setDigest: 'old-digest', images: previous.images })
  assert.equal(state.history.at(-1).action, 'deploy')
  assert.equal(state.history.at(-1).from, '1.0.0')
  assert.deepEqual(state.history.at(-1).images, release.images)
  assert.equal([...io.files.keys()].some((path) => path.startsWith('/state/history')), false)
})

test('a noop deploy converges a drifted pinned env to the release digests', async () => {
  const release = releaseOf('1.1.0')
  const current = { version: '1.1.0', commit: COMMIT, setDigest: release.setDigest, images: release.images, deployedAt: '', previous: null }
  const io = fakeIO()
  seedEnvironment(io, { current, history: [] })
  io.files.set(PROD_ENV, Buffer.from(ENV_TEXT))
  io.composeUp = async () => ({ ok: true })
  io.liveHealth = async () => ({ ok: true, version: '1.1.0', commit: COMMIT })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /already the deployed revision/)
  assert.equal(io.calls.attestation, 3)
  assert.ok(io.files.get(PROD_ENV).toString().includes(`SESAME_API_IMAGE=${release.images.api.reference}`))
})

test('a noop deploy refuses to converge a drifted env when attestation verification fails', async () => {
  const release = releaseOf('1.1.0')
  const current = { version: '1.1.0', commit: COMMIT, setDigest: release.setDigest, images: release.images, deployedAt: '', previous: null }
  const io = fakeIO()
  seedEnvironment(io, { current, history: [] })
  io.files.set(PROD_ENV, Buffer.from(ENV_TEXT))
  io.verifyImageAttestation = async ({ reference }) => { throw new Error(`The provenance attestation for ${reference} did not verify`) }
  await assert.rejects(() => deployRelease(io, { ...env, release }), /did not verify/)
  assert.equal(io.calls.up, 0)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
})

test('a deploy whose target already serves converges the pinned env before recording', async () => {
  const io = fakeIO()
  seedEnvironment(io, {})
  io.files.set(PROD_ENV, Buffer.from(ENV_TEXT))
  const release = releaseOf('1.1.0')
  io.composeUp = async () => ({ ok: true })
  io.liveHealth = async () => ({ ok: true, version: '1.1.0', commit: COMMIT })
  await deployRelease(io, { ...env, release })
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.1.0')
  assert.ok(io.files.get(PROD_ENV).toString().includes(`SESAME_API_IMAGE=${release.images.api.reference}`))
})

test('refuses to redeploy the same revision, an older one, or a changed manifest', async () => {
  const release = releaseOf('1.1.0')
  const current = { version: '1.1.0', commit: COMMIT, setDigest: release.setDigest, images: release.images, deployedAt: '', previous: null }
  const same = fakeIO()
  seedEnvironment(same, { current, history: [] })
  same.liveHealth = async () => ({ ok: true, version: '1.1.0', commit: COMMIT })
  await assert.rejects(() => deployRelease(same, { ...env, release }), /already the deployed revision/)
  const older = releaseOf('1.0.9')
  await assert.rejects(() => deployRelease(same, { ...env, release: older }), /older than the deployed/)
  const changed = { ...current, setDigest: 'different' }
  const conflicting = fakeIO()
  seedEnvironment(conflicting, { current: changed, history: [] })
  await assert.rejects(() => deployRelease(conflicting, { ...env, release }), /different manifest/)
})

test('refuses a concurrent pending deployment from a different manifest', async () => {
  const io = fakeIO()
  const pending = { schemaVersion: 1, phase: 'prepared', release: { ...releaseOf('2.0.0'), images: releaseOf('2.0.0').images }, startedAt: '' }
  seedEnvironment(io, { pending })
  await assert.rejects(() => deployRelease(io, { ...env, release: releaseOf('1.1.0') }), /still pending/)
})

test('refuses images whose local digest or identity does not match', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const release = releaseOf('1.1.0')
  io.inspectImage = async () => ({ repoDigests: ['registry.test.invalid/api@sha256:' + 'e'.repeat(64)], labels: {} })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /digest/)
  io.inspectImage = async (reference) => ({ repoDigests: [reference], labels: { 'org.opencontainers.image.version': '0.9.0', 'org.opencontainers.image.revision': COMMIT } })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /identity does not match/)
  assert.ok(!io.files.has('/state/pending.json'))
})

test('binds each image attestation to the release repository, workflow, and tag', () => {
  const release = releaseOf('1.2.3-rc.1')
  const target = attestationTarget(release, 'api')
  assert.deepEqual(target, {
    reference: `${IMAGE_REPOSITORIES.api}@${DIGEST}`,
    repository: RELEASE_REPOSITORY,
    signerWorkflow: `${RELEASE_REPOSITORY}/.github/workflows/release.yml`,
    sourceRef: 'refs/tags/v1.2.3-rc.1',
  })
  assert.deepEqual(attestationArgs(target), [
    'attestation',
    'verify',
    `oci://${IMAGE_REPOSITORIES.api}@${DIGEST}`,
    '--repo',
    RELEASE_REPOSITORY,
    '--signer-workflow',
    `${RELEASE_REPOSITORY}/.github/workflows/release.yml`,
    '--source-ref',
    'refs/tags/v1.2.3-rc.1',
    '--deny-self-hosted-runners',
  ])
  assert.equal(attestationTarget(release, 'account').repository, RELEASE_REPOSITORY)
  assert.equal(attestationTarget(release, 'admin').sourceRef, 'refs/tags/v1.2.3-rc.1')
})

test('refuses images that cannot carry a verifiable GitHub attestation', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const foreignRegistry = parseRelease(manifest('1.1.0').replaceAll('ghcr.io/', 'registry.test.invalid/'))
  await assert.rejects(() => deployRelease(io, { ...env, release: foreignRegistry }), /hosted on ghcr\.io/)
  const misnamed = parseRelease(manifest('1.1.0').replace(IMAGE_REPOSITORIES.api, `ghcr.io/${RELEASE_REPOSITORY}-web`))
  await assert.rejects(() => deployRelease(io, { ...env, release: misnamed }), /naming of a -api image/)
  assert.equal(io.calls.pull, 0)
  assert.equal(io.calls.backup, 0)
  assert.ok(!io.files.has('/state/pending.json'))
})

test('verifies all three image attestations before a matching release deploys', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const release = releaseOf('1.1.0')
  await deployRelease(io, { ...env, release })
  assert.equal(io.calls.attestation, 3)
  assert.deepEqual(io.calls.attestations, ['api', 'account', 'admin'].map((component) => ({
    reference: `${IMAGE_REPOSITORIES[component]}@${DIGEST}`,
    repository: RELEASE_REPOSITORY,
    signerWorkflow: `${RELEASE_REPOSITORY}/.github/workflows/release.yml`,
    sourceRef: 'refs/tags/v1.1.0',
  })))
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.1.0')
})

test('refuses a deploy when an image attestation is missing', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  io.verifyImageAttestation = async ({ reference }) => {
    throw new Error(`The provenance attestation for ${reference} did not verify: no attestations found.`)
  }
  await assert.rejects(() => deployRelease(io, { ...env, release: releaseOf('1.1.0') }), /no attestations found/)
  assert.equal(io.calls.backup, 0)
  assert.equal(io.calls.migrations, 0)
  assert.ok(!io.files.has('/state/pending.json'))
})

test('attestationTarget refuses a manifest that names a lookalike release repository', () => {
  const lookalike = parseRelease(manifest('1.1.0').replaceAll(`ghcr.io/${RELEASE_REPOSITORY}`, 'ghcr.io/usesesame-lookalike/sesame-server'))
  for (const component of ['api', 'account', 'admin']) {
    assert.throws(
      () => attestationTarget(lookalike, component),
      {
        message: `The ${component} image ghcr.io/usesesame-lookalike/sesame-server-${component} names the release repository usesesame-lookalike/sesame-server, not the pinned repository ${RELEASE_REPOSITORY}, so its provenance cannot be verified.`,
      },
    )
  }
})

test('a lookalike release repository stops the deploy before any pull or state change', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const lookalike = parseRelease(manifest('1.1.0').replaceAll(`ghcr.io/${RELEASE_REPOSITORY}`, 'ghcr.io/usesesame-lookalike/sesame-server'))
  await assert.rejects(() => deployRelease(io, { ...env, release: lookalike }), /not the pinned repository usesesame\/sesame-server/)
  assert.equal(io.calls.pull, 0)
  assert.equal(io.calls.attestation, 0)
  assert.equal(io.calls.backup, 0)
  assert.equal(io.calls.switch, 0)
  assert.ok(!io.files.has('/state/pending.json'))
})

test('refuses a deploy when the published attestation names another repository', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  io.verifyImageAttestation = async (target) => {
    io.calls.attestation += 1
    io.calls.attestations.push(target)
    throw new Error(`The provenance attestation names usesesame-lookalike/sesame-server, not ${RELEASE_REPOSITORY}.`)
  }
  await assert.rejects(() => deployRelease(io, { ...env, release: releaseOf('1.1.0') }), /usesesame-lookalike\/sesame-server, not usesesame\/sesame-server/)
  assert.deepEqual(io.calls.attestations.map((target) => target.repository), [RELEASE_REPOSITORY])
  assert.equal(io.calls.switch, 0)
})

test('refuses a deploy when the attestation source ref does not match the release tag', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  io.verifyImageAttestation = async (target) => {
    io.calls.attestation += 1
    io.calls.attestations.push(target)
    throw new Error(`The published attestation is for refs/tags/v1.2.0, not ${target.sourceRef}.`)
  }
  await assert.rejects(() => deployRelease(io, { ...env, release: releaseOf('1.1.0') }), /refs\/tags\/v1\.2\.0, not refs\/tags\/v1\.1\.0/)
  assert.deepEqual(io.calls.attestations.map((target) => target.sourceRef), ['refs/tags/v1.1.0'])
  assert.equal(io.calls.switch, 0)
})

test('a resumed deploy verifies image attestations again', async () => {
  const release = releaseOf('1.1.0')
  const pending = {
    schemaVersion: 1,
    phase: 'prepared',
    release: { version: release.version, commit: release.commit, setDigest: release.setDigest, images: release.images },
    startedAt: '2026-09-07T00:00:00.000Z',
    backup: { file: '/state/backups/sesame-1.1.0-20260907-000000.sql.gz', sha256: 'f'.repeat(64), bytes: 4096 },
    rehearsal: { ok: true, at: '2026-09-07T00:00:00.000Z' },
  }
  const io = fakeIO()
  seedEnvironment(io, { pending })
  io.files.set(pending.backup.file, Buffer.from('gzip-bytes'))
  io.verifyImageAttestation = async () => { throw new Error('no attestations found for the resumed release') }
  await assert.rejects(() => deployRelease(io, { ...env, release }), /no attestations found/)
  assert.equal(io.calls.switch, 0)
  assert.ok(io.files.has('/state/pending.json'))
})

test('the deploy tool verifies image provenance through the GitHub CLI', () => {
  const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'deploy-release.mjs'), 'utf8')
  assert.ok(source.includes("spawnSync('gh'"))
  assert.ok(source.includes('attestationArgs'))
})

test('a failed rehearsal aborts before promotion and retries only the rehearsal', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  let attempt = 0
  io.rehearse = async () => {
    attempt += 1
    io.calls.rehearse += 1
    return attempt === 1 ? { ok: false, error: 'candidate migration failed on restored data' } : { ok: true }
  }
  const release = releaseOf('1.1.0')
  await assert.rejects(() => deployRelease(io, { ...env, release }), /Migration rehearsal failed/)
  assert.equal(io.calls.backup, 1)
  assert.equal(io.calls.migrations, 0)
  const pending = JSON.parse(await io.readText('/state/pending.json'))
  assert.equal(pending.rehearsal.ok, false)
  await deployRelease(io, { ...env, release })
  assert.equal(io.calls.backup, 1)
  assert.equal(io.calls.rehearse, 2)
  assert.equal(io.calls.migrations, 1)
})

test('a failed candidate check leaves the traffic and env untouched', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  io.candidateHealth = async () => ({ ok: false, error: 'readiness returned 503' })
  const release = releaseOf('1.1.0')
  await assert.rejects(() => deployRelease(io, { ...env, release }), /Candidate health check failed/)
  assert.equal(io.calls.switch, 0)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
  const pending = JSON.parse(await io.readText('/state/pending.json'))
  assert.equal(pending.phase, 'prepared')
  assert.equal(pending.rehearsal.ok, true)
})

test('a healthy candidate that reports the wrong revision aborts before the switch', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const release = releaseOf('1.1.0')
  io.candidateHealth = async () => ({ ok: true, version: '1.0.0', commit: COMMIT })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /reports 1\.0\.0 at /)
  assert.equal(io.calls.switch, 0)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
  const pending = JSON.parse(await io.readText('/state/pending.json'))
  assert.equal(pending.phase, 'prepared')
})

test('the rehearsal env file carries the API environment and only the scratch database URL', () => {
  const scratchURL = 'postgres://sesame:scratch@127.0.0.1:5432/sesame?sslmode=disable'
  const text = rehearsalEnvFile({
    DATABASE_URL: 'postgres://production',
    SESAME_ADMIN_ENCRYPTION_KEY: 'secret-value',
    SESAME_SMTP_FROM: 'Sesame <accounts@example.test>',
    SESAME_SMTP_ADDR: 'smtp.example.test:587',
    SESAME_SMTP_PASSWORD: 'fictional-smtp-password',
    SESAME_STRIPE_SECRET_KEY: 'sk_live_fictional',
    SESAME_STRIPE_WEBHOOK_SECRET: 'whsec_fictional',
    SESAME_BILLING_LIVE: 'fictional live phrase',
    SESAME_BACKGROUND_JOBS: 'on',
    SESAME_EMPTY: null,
  }, scratchURL)
  assert.ok(text.includes('SESAME_ADMIN_ENCRYPTION_KEY=secret-value'))
  assert.ok(!/SESAME_SMTP_|SESAME_STRIPE_|SESAME_BILLING_|fictional-smtp-password|sk_live_fictional|whsec_fictional|fictional live phrase/.test(text), 'the rehearsal passes payment or email settings to the previous release')
  assert.equal(text.match(/SESAME_BACKGROUND_JOBS=/g).length, 1)
  assert.ok(text.includes('SESAME_BACKGROUND_JOBS=off\n'))
  assert.ok(!text.includes('SESAME_EMPTY'))
  assert.equal(text.match(/DATABASE_URL=/g).length, 1)
  assert.ok(text.endsWith(`DATABASE_URL=${scratchURL}\n`))
  assert.throws(() => rehearsalEnvFile({ SESAME_BROKEN: 'line one\nline two' }, scratchURL), /spans multiple lines/)
})

test('the rehearsal passes the API environment through an env file, never argv', () => {
  const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'deploy-release.mjs'), 'utf8')
  assert.ok(source.includes('rehearsalEnvFile(apiEnvironment'))
  assert.ok(!/flatMap\(\(\[name, value\]\) => \['-e'/.test(source))
})

test('the rehearsal never starts the previous release with the raw production env file', () => {
  const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'deploy-release.mjs'), 'utf8')
  const rehearsal = source.slice(source.indexOf('async function rehearseMigrations'), source.indexOf('async function waitFor'))
  assert.ok(rehearsal.length > 0, 'the rehearsal function was not found')
  assert.ok(!rehearsal.includes('prodEnvPath'), 'the rehearsal reads the production env file directly')
  assert.match(rehearsal, /if \(!apiEnvironment\) return \{ ok: false/)
})

test('the candidate check runs no background job and gets no payment or email settings', () => {
  const candidate = stackFile('deploy', 'compose', 'compose.candidate-check.yaml')
  assert.match(candidate, /^\s+SESAME_BACKGROUND_JOBS: "off"$/m)
  assert.ok(!/SESAME_SMTP_|SESAME_STRIPE_|SESAME_BILLING_/.test(candidate), 'the candidate check passes payment or email settings')
})

test('the deploy tool encrypts backups with age and reads the operator recipients', () => {
  const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'deploy-release.mjs'), 'utf8')
  assert.match(source, /spawn\('age'/)
  assert.match(source, /recipients\.flatMap\(\(recipient\) => \['-r', recipient\]\)/)
  assert.match(source, /SESAME_BACKUP_AGE_RECIPIENTS/)
  assert.ok(source.includes('writeEncryptedBackup(child.stdout, destination'))
  assert.ok(!source.includes('writeCompressedBackup'))
  assert.ok(!source.includes('gunzip -c'))
})

test('the backup dump carries ownership and the rehearsal copy strips it', () => {
  assert.deepEqual(pgDumpArguments(), ['pg_dump', '-U', 'sesame_backup', 'sesame'])
  assert.deepEqual(pgDumpArguments({ stripOwnership: true }), ['pg_dump', '-U', 'sesame_backup', '--no-owner', '--no-acl', 'sesame'])
  const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'deploy-release.mjs'), 'utf8')
  const takeBackupAt = source.indexOf('async function takeStreamingBackup')
  const restoreAt = source.indexOf('async function restoreFreshDump')
  const dockerAt = source.indexOf('function docker(')
  assert.ok(takeBackupAt >= 0 && restoreAt > takeBackupAt && dockerAt > restoreAt, 'the backup or rehearsal functions moved')
  assert.ok(source.slice(takeBackupAt, restoreAt).includes('spawnDump()'), 'the encrypted backup must keep the complete dump')
  assert.ok(source.slice(restoreAt, dockerAt).includes('spawnDump({ stripOwnership: true })'), 'the rehearsal copy must strip ownership')
  assert.ok(source.includes('ON_ERROR_STOP=1'), 'the rehearsal restore must stop on the first error')
})

const livePostgresImage = 'postgres:18-alpine@sha256:d3e1620b530c944afa6e887d22eb899824da68e19c52024bf98f5220c88a65b2'
const livePostgresSkip = spawnSync('docker', ['version', '--format', '{{.Server.Version}}'], { stdio: 'ignore' }).status !== 0
  ? 'docker is not available'
  : spawnSync('docker', ['image', 'inspect', livePostgresImage], { stdio: 'ignore' }).status !== 0
    ? 'the pinned rehearsal database image is not present'
    : false

test('the stripped rehearsal dump restores into a scratch database with no application roles', { skip: livePostgresSkip, timeout: 180000 }, async () => {
  const suffix = `${process.pid}-${randomBytes(4).toString('hex')}`
  const production = `sesame-contract-production-${suffix}`
  const scratch = `sesame-contract-scratch-${suffix}`
  const password = randomBytes(12).toString('hex')
  const docker = (args, options = {}) => spawnSync('docker', args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, ...options })
  const psql = (container, input, database = 'sesame') => docker(['exec', '-i', container, 'psql', '-q', '-v', 'ON_ERROR_STOP=1', '-U', 'sesame', '-d', database], { input })
  const roleSql = [
    'CREATE ROLE sesame_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;',
    'CREATE ROLE sesame_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;',
    'CREATE ROLE sesame_backup LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;',
    'GRANT pg_read_all_data TO sesame_backup;',
    '',
  ].join('\n')
  try {
    for (const name of [production, scratch]) {
      const started = docker(['run', '-d', '--name', name, '-e', 'POSTGRES_USER=sesame', '-e', `POSTGRES_PASSWORD=${password}`, '-e', 'POSTGRES_DB=sesame', '--tmpfs', '/var/lib/postgresql', livePostgresImage])
      assert.equal(started.status, 0, `could not start ${name}: ${started.stderr}`)
    }
    for (const name of [production, scratch]) {
      let ready = false
      for (let attempt = 0; attempt < 90 && !ready; attempt += 1) {
        if (docker(['exec', name, 'pg_isready', '-q', '-U', 'sesame', '-d', 'sesame']).status === 0) {
          await new Promise((resolveDelay) => setTimeout(resolveDelay, 1000))
          ready = docker(['exec', name, 'pg_isready', '-q', '-U', 'sesame', '-d', 'sesame']).status === 0
        } else {
          await new Promise((resolveDelay) => setTimeout(resolveDelay, 500))
        }
      }
      assert.ok(ready, `${name} never became ready`)
    }
    assert.equal(psql(production, roleSql).status, 0)
    assert.equal(psql(production, [
      'CREATE TABLE sesame_restore_fixture (id integer);',
      'ALTER TABLE sesame_restore_fixture OWNER TO sesame_owner;',
      'GRANT SELECT ON sesame_restore_fixture TO sesame_app;',
      '',
    ].join('\n')).status, 0)
    const complete = docker(['exec', production, ...pgDumpArguments()])
    assert.equal(complete.status, 0, `pg_dump failed: ${complete.stderr}`)
    assert.match(complete.stdout, /OWNER TO sesame_owner/)
    assert.match(complete.stdout, /TO sesame_app/)
    const stripped = docker(['exec', production, ...pgDumpArguments({ stripOwnership: true })])
    assert.equal(stripped.status, 0, `pg_dump failed: ${stripped.stderr}`)
    assert.doesNotMatch(stripped.stdout, /OWNER TO /)
    assert.doesNotMatch(stripped.stdout, /GRANT .* TO sesame_app/)

    const completeRestore = psql(scratch, complete.stdout)
    assert.notEqual(completeRestore.status, 0, 'the complete dump must not restore before the roles exist')
    assert.match(completeRestore.stderr, /role "sesame_owner" does not exist/)

    assert.equal(docker(['exec', scratch, 'psql', '-q', '-v', 'ON_ERROR_STOP=1', '-U', 'sesame', '-d', 'postgres', '-c', 'DROP DATABASE sesame', '-c', 'CREATE DATABASE sesame']).status, 0)
    const restored = psql(scratch, stripped.stdout)
    assert.equal(restored.status, 0, `the stripped dump failed to restore: ${restored.stderr}`)
    const owner = docker(['exec', scratch, 'psql', '-tAc', `SELECT tableowner FROM pg_tables WHERE tablename = 'sesame_restore_fixture'`, '-U', 'sesame', '-d', 'sesame'])
    assert.equal(owner.stdout.trim(), 'sesame')
  } finally {
    docker(['rm', '-f', production, scratch])
  }
})

test('deploy files and their backup directory are written with restrictive permissions', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-deploy-io-'))
  try {
    const backup = join(directory, 'backups', 'sesame.sql.gz.age')
    await fileIO.writeBinary(backup, Buffer.from('bytes'))
    assert.equal((await stat(backup)).mode & 0o777, 0o600)
    assert.equal((await stat(dirname(backup))).mode & 0o777, 0o700)
    const env = join(directory, 'state', 'rehearsal-api.env')
    await fileIO.writeText(env, 'SECRET=value\n')
    assert.equal((await stat(env)).mode & 0o777, 0o600)
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('a failed traffic switch rewrites the pinned env to the recorded images', async () => {
  const io = fakeIO()
  const previousImages = releaseOf('1.0.0', DIGEST2).images
  const current = { version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, deployedAt: '', backup: { file: '/state/backups/old.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 }, previous: null }
  seedEnvironment(io, { current, history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, from: null, at: '', backup: current.backup }] })
  const release = releaseOf('1.1.0')
  io.switchTraffic = async (stagingPath) => {
    io.files.set(PROD_ENV, io.files.get(stagingPath))
    io.files.delete(stagingPath)
    return { ok: false, error: 'compose up failed' }
  }
  io.liveHealth = async () => ({ ok: true, version: '1.0.0', commit: COMMIT })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /1\.0\.0 is serving again/)
  assert.equal(await io.readText(PROD_ENV), rewriteEnvImages(ENV_TEXT, previousImages))
  assert.equal(io.calls.up, 1)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.0.0')
  assert.equal(state.history.at(-1).action, 'rollback')
  assert.equal(state.history.at(-1).version, '1.0.0')
  assert.ok(!io.files.has('/state/pending.json'))
})

test('a failed first switch returns the pinned env to the recorded pre-deploy images', async () => {
  const io = fakeIO()
  seedEnvironment(io)
  const release = releaseOf('1.1.0')
  io.switchTraffic = async (stagingPath) => {
    io.files.set(PROD_ENV, io.files.get(stagingPath))
    io.files.delete(stagingPath)
    return { ok: false, error: 'compose up failed' }
  }
  io.liveHealth = async () => ({ ok: true, version: '1.0.0', commit: COMMIT })
  await assert.rejects(() => deployRelease(io, { ...env, release }), /pre-bootstrap is serving again/)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current, null)
  assert.equal(state.history.at(-1).action, 'rollback')
  assert.ok(!io.files.has('/state/pending.json'))
})

test('a live version mismatch after the switch triggers the same rollback', async () => {
  const io = fakeIO()
  const previousImages = releaseOf('1.0.0', DIGEST2).images
  const current = { version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, deployedAt: '', backup: { file: '/state/backups/old.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 }, previous: null }
  seedEnvironment(io, { current, history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, from: null, at: '', backup: current.backup }] })
  const release = releaseOf('1.1.0')
  const live = [{ ok: true, version: '1.0.0', commit: COMMIT }, { ok: true, version: '1.1.0', commit: 'wrong' }, { ok: true, version: '1.0.0', commit: COMMIT }]
  io.liveHealth = async () => live.shift()
  await assert.rejects(() => deployRelease(io, { ...env, release }), /instead of 1\.1\.0 at /)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.0.0')
  assert.equal(state.history.at(-1).action, 'rollback')
})

test('an interrupted retry reuses the backup and rehearsal without duplicating them', async () => {
  const release = releaseOf('1.1.0')
  const pending = {
    schemaVersion: 1,
    phase: 'prepared',
    release: { version: release.version, commit: release.commit, setDigest: release.setDigest, images: release.images },
    startedAt: '2026-09-07T00:00:00.000Z',
    backup: { file: '/state/backups/sesame-1.1.0-20260907-000000.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 },
    rehearsal: { ok: true, at: '2026-09-07T00:00:00.000Z' },
  }
  const io = fakeIO()
  seedEnvironment(io, { pending })
  io.files.set(pending.backup.file, Buffer.from('gzip-bytes'))
  const live = [{ ok: false, error: 'nothing is serving' }, { ok: true, version: '1.1.0', commit: COMMIT }]
  io.liveHealth = async () => live.shift()
  await deployRelease(io, { ...env, release })
  assert.equal(io.calls.backup, 0)
  assert.equal(io.calls.rehearse, 0)
  assert.equal(io.calls.switch, 1)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.history.filter((entry) => entry.action === 'deploy' || entry.action === 'bootstrap').length, 1)
})

test('a crash after the traffic switch converges without a second switch', async () => {
  const release = releaseOf('1.1.0')
  const candidateEnv = ENV_TEXT
    .replace(/SESAME_API_IMAGE=.*/, `SESAME_API_IMAGE=${release.images.api.reference}`)
    .replace(/SESAME_ACCOUNT_IMAGE=.*/, `SESAME_ACCOUNT_IMAGE=${release.images.account.reference}`)
    .replace(/SESAME_ADMIN_IMAGE=.*/, `SESAME_ADMIN_IMAGE=${release.images.admin.reference}`)
  const pending = {
    schemaVersion: 1,
    phase: 'switching',
    release: { version: release.version, commit: release.commit, setDigest: release.setDigest, images: release.images },
    startedAt: '',
    backup: { file: '/state/backups/sesame-1.1.0.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 },
    rehearsal: { ok: true, at: '' },
  }
  const io = fakeIO()
  seedEnvironment(io, { pending })
  io.files.set(PROD_ENV, Buffer.from(candidateEnv))
  io.liveHealth = async () => ({ ok: true, version: '1.1.0', commit: COMMIT })
  const result = await deployRelease(io, { ...env, release })
  assert.equal(result.deployed, '1.1.0')
  assert.equal(io.calls.switch, 0)
  assert.equal(io.calls.up, 0)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.1.0')
  assert.equal(state.history.at(-1).action, 'bootstrap')
})

test('rollback rewrites the pinned env to the recorded images and records it', async () => {
  const previousImages = releaseOf('1.0.0', DIGEST2).images
  const currentImages = releaseOf('1.1.0').images
  const current = { version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: currentImages, deployedAt: '', backup: { file: '/state/backups/new.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 }, previous: { version: '1.0.0', setDigest: 'old-digest', images: previousImages } }
  const history = [
    { action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, from: null, at: '', backup: { file: '/state/backups/old.sql.gz.age', sha256: 'f'.repeat(64), bytes: 4096 } },
    { action: 'deploy', version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: currentImages, from: '1.0.0', at: '', backup: current.backup },
  ]
  const io = fakeIO()
  seedEnvironment(io, { current, history })
  io.inspectImage = async (reference) => ({ repoDigests: [reference], labels: { 'org.opencontainers.image.version': '1.0.0', 'org.opencontainers.image.revision': COMMIT } })
  io.liveHealth = async () => ({ ok: true, version: '1.0.0', commit: COMMIT })
  const result = await rollbackRelease(io, { root: '/state', prodEnvPath: PROD_ENV })
  assert.deepEqual({ rolledBack: result.rolledBack, from: result.from }, { rolledBack: '1.0.0', from: '1.1.0' })
  assert.equal(io.calls.attestation, 3)
  assert.deepEqual(io.calls.attestations.map((target) => [target.repository, target.sourceRef]), [
    [RELEASE_REPOSITORY, 'refs/tags/v1.0.0'],
    [RELEASE_REPOSITORY, 'refs/tags/v1.0.0'],
    [RELEASE_REPOSITORY, 'refs/tags/v1.0.0'],
  ])
  assert.equal(await io.readText(PROD_ENV), rewriteEnvImages(ENV_TEXT, previousImages))
  assert.equal([...io.files.keys()].some((path) => path.startsWith('/state/history')), false)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.0.0')
  assert.deepEqual(state.current.previous, { version: '1.1.0', setDigest: 'new-digest', images: currentImages })
  assert.equal(state.history.at(-1).action, 'rollback')
})

test('rollback refuses unknown versions, unrecorded images, and an already-serving target', async () => {
  const previousImages = releaseOf('1.0.0', DIGEST2).images
  const current = { version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: releaseOf('1.1.0').images, deployedAt: '', backup: null, previous: { version: '1.0.0', setDigest: 'old-digest', images: previousImages } }
  const io = fakeIO()
  seedEnvironment(io, { current, history: [{ action: 'bootstrap', version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: current.images, from: null, at: '', backup: null }, { action: 'deploy', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, from: null, at: '', backup: null }] })
  const inputs = { root: '/state', prodEnvPath: PROD_ENV }
  await assert.rejects(() => rollbackRelease(io, { ...inputs, targetVersion: '9.9.9' }), /never deployed by this tool/)
  await assert.rejects(() => rollbackRelease(io, { ...inputs, targetVersion: '1.1.0' }), /already serving/)
  const unrecorded = fakeIO()
  seedEnvironment(unrecorded, { current, history: [{ action: 'rollback', version: '1.0.0', from: '1.1.0', at: '' }] })
  await assert.rejects(() => rollbackRelease(unrecorded, { ...inputs, targetVersion: '1.0.0' }), /predates image attestations/)
  const nothing = fakeIO()
  seedEnvironment(nothing)
  await assert.rejects(() => rollbackRelease(nothing, inputs), /Nothing is recorded as deployed/)
})

test('the production stack connects each service through its own database role', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const read = (file) => readFileSync(join(root, 'deploy', 'compose', file), 'utf8')
  const production = read('compose.prod.yaml')
  assert.ok(production.includes('DATABASE_URL: postgres://sesame_owner:${SESAME_DATABASE_OWNER_PASSWORD'), 'production migrations do not use the owner role')
  assert.ok(production.includes('DATABASE_URL: postgres://sesame_app:${SESAME_DATABASE_APP_PASSWORD'), 'the production API does not use the application role')
  assert.ok(production.includes('POSTGRES_PASSWORD: ${SESAME_DATABASE_PASSWORD}'), 'production dropped the bootstrap superuser password')
  assert.ok(production.includes('./initdb:/docker-entrypoint-initdb.d:ro'), 'production does not mount the role init script')
  const development = read('compose.yaml')
  assert.ok(development.includes('DATABASE_URL: postgres://sesame_owner:${SESAME_DATABASE_OWNER_PASSWORD'), 'development migrations do not use the owner role')
  assert.ok(development.includes('DATABASE_URL: postgres://sesame_app:${SESAME_DATABASE_APP_PASSWORD'), 'the development API does not use the application role')
  const candidate = read('compose.candidate-check.yaml')
  assert.ok(candidate.includes('postgres://sesame_app:${SESAME_DATABASE_APP_PASSWORD'), 'the candidate check does not use the application role')
  const smoke = read('compose.release-smoke.yaml')
  assert.ok(smoke.includes('postgres://sesame_owner:sesame-smoke-owner'), 'the smoke migration does not use the owner role')
  assert.ok(smoke.includes('postgres://sesame_app:sesame-smoke-app'), 'the smoke API does not use the application role')
  assert.ok(smoke.includes('./initdb:/docker-entrypoint-initdb.d:ro'), 'the smoke database does not mount the role init script')
})

test('the role init script is idempotent and least privileged', async () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const path = join(root, 'deploy', 'compose', 'initdb', '10-roles.sh')
  const script = readFileSync(path, 'utf8')
  assert.ok((await stat(path)).mode & 0o111, 'the role init script must be executable')
  for (const marker of [
    'IF NOT EXISTS (SELECT 1 FROM pg_roles',
    'NOSUPERUSER',
    'NOCREATEDB',
    'NOCREATEROLE',
    'GRANT CREATE, USAGE ON SCHEMA public TO sesame_owner',
    'GRANT pg_read_all_data TO sesame_backup',
    'ALTER FUNCTION %s OWNER TO sesame_owner',
  ]) {
    assert.ok(script.includes(marker), `the role init script is missing "${marker}"`)
  }
  assert.ok(!/PASSWORD\s*'/.test(script), 'the role init script must not hardcode a password')
})

test('the migration entrypoint reconciles the application role', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const source = readFileSync(join(root, 'cmd', 'migrate', 'main.go'), 'utf8')
  assert.ok(source.includes('ReconcileRuntimeRole'), 'the migrate job does not apply the application role privileges')
})

test('rollback verifies the recorded attestations before it restores the target', async () => {
  const previousImages = releaseOf('1.0.0', DIGEST2).images
  const current = { version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: releaseOf('1.1.0').images, deployedAt: '', backup: null, previous: { version: '1.0.0', setDigest: 'old-digest', images: previousImages } }
  const io = fakeIO()
  seedEnvironment(io, {
    current,
    history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', images: previousImages, from: null, at: '', backup: null }],
  })
  io.files.set('/state/history/1.0.0/env.production', Buffer.from('SESAME_API_IMAGE=registry.test.invalid/old-api@' + DIGEST2))
  io.inspectImage = async (reference) => ({ repoDigests: [reference], labels: { 'org.opencontainers.image.version': '1.0.0', 'org.opencontainers.image.revision': COMMIT } })
  io.verifyImageAttestation = async ({ reference }) => { throw new Error(`The provenance attestation for ${reference} did not verify`) }
  await assert.rejects(() => rollbackRelease(io, { root: '/state', prodEnvPath: PROD_ENV }), /did not verify/)
  assert.equal(io.calls.up, 0)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
  const state = await readDeployedState(io, '/state')
  assert.equal(state.current.version, '1.1.0')
})

test('rollback refuses a record that predates image attestations', async () => {
  const current = { version: '1.1.0', commit: COMMIT, setDigest: 'new-digest', images: releaseOf('1.1.0').images, deployedAt: '', backup: null, previous: { version: '1.0.0', setDigest: 'old-digest' } }
  const io = fakeIO()
  seedEnvironment(io, {
    current,
    history: [{ action: 'bootstrap', version: '1.0.0', commit: COMMIT, setDigest: 'old-digest', from: null, at: '', backup: null }],
  })
  await assert.rejects(() => rollbackRelease(io, { root: '/state', prodEnvPath: PROD_ENV }), /predates image attestations/)
  assert.equal(io.calls.pull, 0)
  assert.equal(io.calls.up, 0)
  assert.equal(await io.readText(PROD_ENV), ENV_TEXT)
})

test('the compose stack creates its own secrets before it starts', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const scripts = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')).scripts ?? {}
  const starters = Object.entries(scripts).filter(([, body]) => /docker\s+compose[^&|]*\bup\b/.test(body))
  assert.equal(
    starters.length,
    1,
    `expected exactly one script that starts the Compose stack, found: ${starters.map(([name]) => name).join(', ')}`,
  )
  const [name, body] = starters[0]
  assert.match(body, /deploy\/compose\/compose\.yaml/, `${name} does not start the deployment stack`)
  assert.match(scripts.setup ?? '', /scripts\/setup\.mjs/, 'the setup script no longer generates deployment secrets')
  assert.match(readFileSync(join(root, 'README.md'), 'utf8'), /npm run setup/, 'the README no longer tells a self-hoster to create the secrets first')
})

test('the example production env pins proxy trust to the compose network and leaves mail to the operator', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const composeDirectory = join(root, 'deploy', 'compose')
  const example = readFileSync(join(composeDirectory, '.env.production.example'), 'utf8')
  const proxies = example.match(/^SESAME_TRUSTED_PROXIES=(.+)$/m)?.[1]?.trim()
  assert.equal(proxies, '172.30.0.0/24')
  const subnet = example.match(/^SESAME_COMPOSE_SUBNET=(.+)$/m)?.[1]?.trim()
  assert.equal(subnet, proxies)
  const compose = readFileSync(join(composeDirectory, 'compose.prod.yaml'), 'utf8')
  assert.ok(compose.includes(`subnet: \${SESAME_COMPOSE_SUBNET:-${subnet}}`))
  assert.ok(!compose.includes('mail.usesesame.app'))
  assert.match(compose, /SESAME_SMTP_HOST_GATEWAY/)
  const smtp = example.match(/^SESAME_SMTP_ADDR=(.*)$/m)?.[1]?.trim()
  assert.equal(smtp, '')
})

function composeServices(text) {
  const services = {}
  let inServices = false
  let name = null
  let key = null
  for (const rawLine of text.split('\n')) {
    if (rawLine.trim() === '' || rawLine.trimStart().startsWith('#')) continue
    const indent = rawLine.length - rawLine.trimStart().length
    const line = rawLine.trimEnd()
    if (indent === 0) {
      inServices = line.trim() === 'services:'
      name = null
      key = null
      continue
    }
    if (!inServices) continue
    if (indent === 2 && line.trim().endsWith(':')) {
      name = line.trim().slice(0, -1)
      services[name] = {}
      key = null
      continue
    }
    if (name === null) continue
    if (indent === 4) {
      const match = line.trim().match(/^([A-Za-z0-9_-]+):(?: (.*))?$/)
      if (!match) continue
      key = match[1]
      services[name][key] = match[2] === undefined ? [] : unquote(match[2])
      continue
    }
    if (indent === 6 && key !== null && Array.isArray(services[name][key]) && line.trim().startsWith('- ')) {
      services[name][key].push(unquote(line.trim().slice(2).trim()))
    }
  }
  return services
}

function unquote(value) {
  return value.replace(/^"(.*)"$/, '$1')
}

test('production keeps the container hardening baseline for every application service', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const services = composeServices(readFileSync(join(root, 'deploy', 'compose', 'compose.prod.yaml'), 'utf8'))
  const baseline = {
    migrate: { pids: '128', memory: '128m' },
    api: { pids: '256', memory: '1g', ports: ['127.0.0.1:8787:8787', '127.0.0.1:9101:9101'] },
    account: { pids: '128', memory: '64m', ports: ['127.0.0.1:4175:8080'] },
    admin: { pids: '128', memory: '64m', ports: ['127.0.0.1:4174:8080'] },
    gateway: { pids: '128', memory: '128m', ports: ['127.0.0.1:8791:8791'] },
  }
  for (const [name, expected] of Object.entries(baseline)) {
    const service = services[name]
    assert.ok(service, `compose.prod.yaml must define ${name}`)
    assert.equal(service.read_only, 'true', `${name} must keep read_only: true`)
    assert.deepEqual(service.cap_drop, ['ALL'], `${name} must keep cap_drop: [ALL]`)
    assert.deepEqual(service.security_opt, ['no-new-privileges:true'], `${name} must keep no-new-privileges:true`)
    assert.equal(service.pids_limit, expected.pids, `${name} must keep its pids limit`)
    assert.equal(service.mem_limit, expected.memory, `${name} must keep its memory limit`)
    assert.ok(
      service.tmpfs.some((entry) => entry === '/tmp' || entry.startsWith('/tmp:')),
      `${name} must keep a writable tmpfs at /tmp`,
    )
    if (expected.ports) assert.deepEqual(service.ports, expected.ports, `${name} must keep its loopback port bindings`)
  }
  assert.match(serviceBlocks(readFileSync(join(root, 'deploy', 'compose', 'compose.prod.yaml'), 'utf8')).api, /\n {6}SESAME_METRICS_ADDR: 0\.0\.0\.0:9101\n/, 'the API must serve its metrics on the port published to loopback')
  for (const name of ['account', 'admin']) {
    for (const mount of ['/var/cache/nginx', '/run']) {
      assert.ok(
        services[name].tmpfs.some((entry) => entry === mount || entry.startsWith(`${mount}:`)),
        `${name} must keep a writable tmpfs at ${mount}`,
      )
    }
  }
  for (const name of ['api', 'account', 'admin']) {
    assert.ok(services[name].healthcheck !== undefined, `${name} must keep its health check`)
  }
  const db = services.db
  assert.equal(db.read_only, undefined, 'PostgreSQL must keep a writable root filesystem')
  assert.equal(db.cap_drop, undefined, 'PostgreSQL must keep the capabilities its entrypoint needs')
  assert.deepEqual(db.security_opt, ['no-new-privileges:true'], 'PostgreSQL must keep no-new-privileges:true')
  assert.equal(db.pids_limit, '256', 'PostgreSQL must keep its pids limit')
  assert.equal(db.mem_limit, '1g', 'PostgreSQL must keep its memory limit')
  assert.equal(db.volumes.includes('database:/var/lib/postgresql'), true, 'PostgreSQL must keep its data volume')
  assert.match(db.image, /^postgres:[^@]+@sha256:[0-9a-f]{64}$/, 'PostgreSQL must stay digest pinned')
})

test('production rotates container logs, bounds the API heap and sizes PostgreSQL for its memory limit', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const source = readFileSync(join(root, 'deploy', 'compose', 'compose.prod.yaml'), 'utf8')
  const services = composeServices(source)
  const blocks = serviceBlocks(source)
  for (const name of ['migrate', 'api', 'account', 'admin', 'db', 'gateway']) {
    assert.ok(services[name], `compose.prod.yaml must define ${name}`)
    assert.match(
      blocks[name],
      /\n {4}logging:\n {6}driver: json-file\n {6}options:\n {8}max-size: "50m"\n {8}max-file: "5"\n/,
      `${name} must rotate its json-file logs at 50m with 5 files`,
    )
  }
  assert.match(blocks.api, /\n {6}GOMEMLIMIT: 800MiB\n/, 'the API must set GOMEMLIMIT to about 80 percent of its memory limit')
  assert.equal(services.api.mem_limit, '1g', 'the API memory limit must match the GOMEMLIMIT it was sized for')
  assert.deepEqual(
    services.db.command,
    ['postgres', '-c', 'shared_buffers=256MB', '-c', 'effective_cache_size=768MB'],
    'PostgreSQL must receive only its shared_buffers and effective_cache_size settings',
  )
})

function serviceBlocks(source) {
  const blocks = {}
  let name = null
  let inServices = false
  for (const rawLine of source.split('\n')) {
    const indent = rawLine.length - rawLine.trimStart().length
    if (rawLine.trim() !== '' && indent === 0) {
      inServices = rawLine.trim() === 'services:'
      name = null
      continue
    }
    if (!inServices) continue
    if (indent === 2 && rawLine.trim().endsWith(':') && !rawLine.trim().startsWith('#')) {
      name = rawLine.trim().slice(0, -1)
      blocks[name] = '\n'
      continue
    }
    if (name !== null) blocks[name] += rawLine + '\n'
  }
  return blocks
}

function stackFile(...parts) {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  return readFileSync(join(root, ...parts), 'utf8')
}

test('production and the candidate check take the deployment profile from the env file and default to operator', () => {
  for (const file of ['compose.prod.yaml', 'compose.candidate-check.yaml']) {
    const compose = stackFile('deploy', 'compose', file)
    assert.ok(
      compose.includes('SESAME_DEPLOYMENT_PROFILE: ${SESAME_DEPLOYMENT_PROFILE:-operator}'),
      `${file} must read SESAME_DEPLOYMENT_PROFILE and default to operator`,
    )
    assert.ok(!/SESAME_DEPLOYMENT_PROFILE: project/.test(compose), `${file} must not hardcode the project profile`)
  }
  const example = stackFile('deploy', 'compose', '.env.production.example')
  assert.match(example, /^SESAME_DEPLOYMENT_PROFILE=operator$/m, 'the production env example must default to operator')
})

test('production and the candidate check take the desktop version bounds from the env file', () => {
  for (const file of ['compose.prod.yaml', 'compose.candidate-check.yaml']) {
    const compose = stackFile('deploy', 'compose', file)
    for (const name of ['SESAME_MINIMUM_DESKTOP_VERSION', 'SESAME_LATEST_DESKTOP_VERSION']) {
      assert.ok(compose.includes(`${name}: \${${name}:-}`), `${file} must pass ${name} from the env file`)
    }
  }
})

test('production and the candidate check take the address encryption setting from the env file', () => {
  for (const file of ['compose.prod.yaml', 'compose.candidate-check.yaml']) {
    assert.ok(stackFile('deploy', 'compose', file).includes('SESAME_ENCRYPT_ADDRESSES: ${SESAME_ENCRYPT_ADDRESSES:-}'), `${file} must pass SESAME_ENCRYPT_ADDRESSES`)
  }
  assert.match(stackFile('deploy', 'compose', '.env.production.example'), /^SESAME_ENCRYPT_ADDRESSES=$/m)
})

test('the development stack reads its cookie flags from the env file and production keeps them on', () => {
  const development = stackFile('deploy', 'compose', 'compose.yaml')
  assert.ok(development.includes('SESAME_SESSION_SECURE: ${SESAME_SESSION_SECURE:-false}'))
  assert.ok(development.includes('SESAME_ADMIN_SESSION_SECURE: ${SESAME_ADMIN_SESSION_SECURE:-false}'))
  assert.ok(!/SESSION_SECURE: "false"/.test(development), 'compose.yaml must not hardcode insecure cookies')
  const production = stackFile('deploy', 'compose', 'compose.prod.yaml')
  assert.ok(production.includes('SESAME_SESSION_SECURE: "true"'))
  assert.ok(production.includes('SESAME_ADMIN_SESSION_SECURE: "true"'))
})

test('the Caddyfile example takes the ACME contact from the operator', () => {
  const caddyfile = stackFile('deploy', 'caddy', 'Caddyfile.example')
  assert.match(caddyfile, /^\s*email \{\$SESAME_ACME_EMAIL\}\s*$/m, 'the global ACME email must come from SESAME_ACME_EMAIL')
  assert.ok(!/[A-Za-z0-9._-]+@usesesame\.app/.test(caddyfile), 'the Caddyfile must not name a Sesame mailbox')
  assert.ok(stackFile('DEPLOYMENT.md').includes('SESAME_ACME_EMAIL'), 'DEPLOYMENT.md must tell the operator to set SESAME_ACME_EMAIL')
})

test('every variable the production stack passes is in the env example and every optional one is in the guide', () => {
  const compose = stackFile('deploy', 'compose', 'compose.prod.yaml')
  const example = stackFile('deploy', 'compose', '.env.production.example')
  const guide = stackFile('DEPLOYMENT.md')
  const passed = [...new Set([...compose.matchAll(/\$\{([A-Z][A-Z0-9_]*)/g)].map((match) => match[1]))]
  assert.ok(passed.length > 20)
  for (const name of passed) {
    assert.match(example, new RegExp(`^#? ?${name}=`, 'm'), `.env.production.example is missing ${name}`)
  }
  const optional = [...new Set([...compose.matchAll(/\$\{([A-Z][A-Z0-9_]*):-/g)].map((match) => match[1]))]
  assert.ok(optional.length > 10)
  for (const name of optional) {
    assert.ok(guide.includes(name), `DEPLOYMENT.md does not describe ${name}`)
  }
})

function apiSources() {
  const directory = join(dirname(fileURLToPath(import.meta.url)), '..', 'cmd', 'api')
  return readdirSync(directory)
    .filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
    .map((name) => readFileSync(join(directory, name), 'utf8'))
    .join('\n')
}

test('the API template lists every variable cmd/api reads', () => {
  const source = apiSources()
  const template = stackFile('.env.example')
  const names = [...new Set([...source.matchAll(/"(SESAME_[A-Z0-9_]+|DATABASE_URL)"/g)].map((match) => match[1]))]
  assert.ok(names.length > 25)
  for (const name of names) {
    assert.match(template, new RegExp(`^#? ?${name}=`, 'm'), `.env.example is missing ${name}`)
  }
  assert.ok(!/^SESAME_API_VERSION=/m.test(template), 'SESAME_API_VERSION is read by nothing')
  assert.match(template, /^SESAME_WEB_ORIGIN=http:\/\/localhost:4175$/m, 'the account portal listens on 4175')
})

test('production passes every Mail and OIDC setting with an empty default, so Mail stays off until the operator sets them', () => {
  const fallbackOnly = new Set(['SESAME_MAIL_SUBJECT_PEPPER'])
  const names = [...new Set([...apiSources().matchAll(/"(SESAME_(?:OIDC|MAIL)_[A-Z0-9_]+)"/g)].map((match) => match[1]))]
    .filter((name) => !fallbackOnly.has(name))
  assert.ok(names.length >= 12, `found only ${names.join(', ')}`)
  const compose = stackFile('deploy', 'compose', 'compose.prod.yaml')
  const example = stackFile('deploy', 'compose', '.env.production.example')
  const guide = stackFile('DEPLOYMENT.md')
  for (const name of names) {
    assert.ok(compose.includes(`${name}: \${${name}:-}`), `compose.prod.yaml must pass ${name} with an empty default`)
    assert.match(example, new RegExp(`^${name}=$`, 'm'), `.env.production.example must leave ${name} empty`)
    assert.ok(guide.includes(name), `DEPLOYMENT.md does not describe ${name}`)
  }
})

test('the Caddyfile example keeps the internal mail routes away from the internet', () => {
  const caddyfile = stackFile('deploy', 'caddy', 'Caddyfile.example')
  const api = caddyfile.match(/^api\.usesesame\.app \{\n([\s\S]*?)^\}/m)?.[1]
  assert.ok(api, 'the Caddyfile has no api.usesesame.app block')
  assert.match(api, /@mailInternal \{\s*path \/v1\/internal\/\*\s*not remote_ip \{\$SESAME_MAIL_ENGINE_ADDRESSES:192\.0\.2\.1\/32\}\s*\}/)
  assert.match(api, /handle @mailInternal \{\s*respond 404\s*\}/)
  assert.match(api, /handle \{\s*reverse_proxy 127\.0\.0\.1:8787\s*\}/)
  assert.doesNotMatch(api.replace(/handle \{\s*reverse_proxy 127\.0\.0\.1:8787\s*\}/, ''), /reverse_proxy/, 'the proxy must sit in the fallback handle, or it answers internal routes first')
  assert.ok(stackFile('DEPLOYMENT.md').includes('SESAME_MAIL_ENGINE_ADDRESSES'), 'DEPLOYMENT.md must tell the operator to set SESAME_MAIL_ENGINE_ADDRESSES')
})

test('the Caddyfile example keeps the Mail secrets out of its access and error logs', () => {
  const caddyfile = stackFile('deploy', 'caddy', 'Caddyfile.example')
  const routes = join(dirname(fileURLToPath(import.meta.url)), '..', 'internal', 'httpapi')
  const headers = readdirSync(routes)
    .filter((name) => name.endsWith('.go') && !name.endsWith('_test.go'))
    .flatMap((name) => [...readFileSync(join(routes, name), 'utf8').matchAll(/"(X-Sesame-[A-Za-z-]*Secret)"/g)])
    .map((match) => match[1])
  assert.deepEqual([...new Set(headers)].sort(), ['X-Sesame-Mail-Health-Secret', 'X-Sesame-Mail-Secret'])
  const logs = caddyfile.match(/^\tlog\b.*(?:\n\t\t.*)*/gm) ?? []
  const options = caddyfile.match(/^\{\n([\s\S]*?)^\}/m)?.[1] ?? ''
  assert.match(options, /^\tlog \{$/m, 'without a log in the options, a failed request to the API is logged with its headers')
  assert.ok(logs.length > 1)
  for (const log of logs) {
    for (const header of headers) assert.match(log, new RegExp(`^\\t\\t\\trequest>headers>${header} delete$`, 'm'))
  }
})

test('both compose stacks pass the proof of work settings to the API', () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), '..')
  const read = (file) => readFileSync(join(root, 'deploy', 'compose', file), 'utf8')
  for (const file of ['compose.prod.yaml', 'compose.yaml']) {
    const compose = read(file)
    for (const name of ['SESAME_SIGNUP_WORK_BITS', 'SESAME_ABUSE_REPORT_WORK_BITS']) {
      assert.ok(compose.includes(`${name}: \${${name}:-}`), `${file} does not pass ${name} to the API`)
    }
  }
  const example = read('.env.production.example')
  assert.match(example, /^SESAME_SIGNUP_WORK_BITS=$/m)
  assert.match(example, /^SESAME_ABUSE_REPORT_WORK_BITS=$/m)
})
