import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { createHash, createHmac, randomBytes } from 'node:crypto'
import { createWriteStream } from 'node:fs'
import { chmod, mkdir, mkdtemp, readFile, readdir, rm, stat, symlink, writeFile } from 'node:fs/promises'
import { createServer } from 'node:https'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { Readable } from 'node:stream'
import { pipeline } from 'node:stream/promises'
import test from 'node:test'
import { fileIO } from './deploy-io.mjs'
import { writeEncryptedBackup } from './deploy-release-lib.mjs'
import {
  acquireLock,
  MIN_FREE_BYTES,
  curlPingConfig,
  fileDigests,
  listFilesWithContent,
  makePrivateDirectory,
  readHead,
  curlUploadConfig,
  deployBackupsToPrune,
  namesToPrune,
  pendingUploads,
  readBackupSettings,
  readPingSettings,
  runCurl,
  runScheduledBackup,
  scheduledStamp,
  sendPing,
  writeEncryptedCopy,
} from './scheduled-backup-lib.mjs'

const RECIPIENT = 'age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq'
const KEY_ID = 'TESTKEY0000000000001'
const SECRET = 'fictionalSecret/for+tests=only0000000000'
const REGION = 'eu-test-1'
const NOW = '2026-11-30T03:30:00.000Z'
const MD5 = createHash('md5').update('fictional').digest('base64')

const env = (values = {}) => new Map(Object.entries({ SESAME_BACKUP_AGE_RECIPIENTS: RECIPIENT, ...values }))

const offsiteEnv = (url = 'https://bucket.example.test/sesame-backups/prod') => ({
  SESAME_BACKUP_OFFSITE_URL: url,
  SESAME_BACKUP_OFFSITE_REGION: REGION,
  SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID: KEY_ID,
  SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY: SECRET,
})

const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex')

function dumpPayload() {
  return Buffer.from(`-- PostgreSQL database dump\nINSERT INTO fictional VALUES ('${randomBytes(4096).toString('hex')}');\n-- PostgreSQL database dump complete\n`)
}

async function fakeAgeEncrypt(source, destination) {
  const chunks = []
  for await (const chunk of source) chunks.push(chunk)
  const bytes = Buffer.concat([Buffer.from('age-encryption.org/v1\n'), ...chunks])
  await writeFile(destination, bytes, { flag: 'wx', mode: 0o600 })
  return { sha256: sha256(bytes), bytes: bytes.length }
}

async function withDirectory(run) {
  const root = await mkdtemp(join(tmpdir(), 'sesame-scheduled-backup-'))
  const dir = join(root, 'backups', 'scheduled')
  await mkdir(dir, { recursive: true })
  try {
    return await run(dir)
  } finally {
    await rm(root, { recursive: true, force: true })
  }
}

function backupIO(dir, overrides = {}) {
  const calls = { uploads: [], pings: [], takeBackup: 0, locked: false, uploadsWhileLocked: 0 }
  const io = {
    now: () => NOW,
    makePrivateDirectory: (path) => makePrivateDirectory(path),
    readHead: (path, length) => readHead(path, length),
    fileSize: async (path) => (await stat(path)).size,
    freeBytes: async () => 64 * MIN_FREE_BYTES,
    withDumpLock: async (run) => { calls.locked = true; try { return await run() } finally { calls.locked = false } },
    listDir: (path) => readdir(path),
    listFiles: (path) => listFilesWithContent(path),
    readText: (path) => fileIO.readText(path),
    unlink: (path) => fileIO.unlink(path),
    takeBackup: async (destination) => {
      calls.takeBackup += 1
      return writeEncryptedBackup(Readable.from([dumpPayload()]), destination, { recipients: [RECIPIENT], encrypt: fakeAgeEncrypt })
    },
    encryptEnvFile: (staging) => fakeAgeEncrypt(Readable.from([Buffer.from('SESAME_FICTIONAL=1\n')]), staging),
    fileDigests: (path) => fileDigests(path),
    upload: async (config) => { calls.uploads.push(config); if (calls.locked) calls.uploadsWhileLocked += 1; return '200' },
    writeMarker: (path, text) => writeFile(path, text, { flag: 'wx', mode: 0o600 }),
    ping: async (config) => { calls.pings.push(config); return '200' },
    ...overrides,
  }
  return { io, calls }
}

const ping = { success: 'https://ping.example.test/ok-check', failure: 'https://ping.example.test/ok-check/fail' }
const pingedURL = (config) => config.match(/^url = "(.*)"$/m)[1]
const uploadedName = (config) => config.match(/^url = "https:\/\/bucket\.example\.test\/sesame-backups\/prod\/(.*)"$/m)[1]

test('the stamp is a UTC second', () => {
  assert.equal(scheduledStamp(NOW), '20261130T033000Z')
  assert.equal(scheduledStamp('2026-11-30T03:30:00Z'), '20261130T033000Z')
  assert.throws(() => scheduledStamp('2026-11-30T03:30:00+02:00'), /UTC/)
})

test('refuses without recipients', async () => {
  assert.throws(() => readBackupSettings(new Map()), /No age recipients/)
  await withDirectory(async (dir) => {
    const { io, calls } = backupIO(dir)
    const result = await runScheduledBackup(io, { dir, env: new Map(), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /No age recipients/)
    assert.equal(calls.takeBackup, 0)
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
    assert.deepEqual(await readdir(dir), [])
  })
})

test('the number of kept backups is a whole number from 1 to 365', () => {
  assert.equal(readBackupSettings(env()).keep, 14)
  assert.equal(readBackupSettings(env({ SESAME_BACKUP_KEEP: '30' })).keep, 30)
  for (const value of ['0', '366', '1.5', '-1', 'ten', '1e2']) {
    assert.throws(() => readBackupSettings(env({ SESAME_BACKUP_KEEP: value })), /SESAME_BACKUP_KEEP/, value)
  }
})

test('partial off-site settings are refused', async () => {
  assert.equal(readBackupSettings(env()).offsite, null)
  const partial = { ...offsiteEnv() }
  delete partial.SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY
  assert.throws(() => readBackupSettings(env(partial)), /incomplete\. Set SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY as well/)
  for (const [name] of Object.entries(offsiteEnv())) {
    const one = { [name]: offsiteEnv()[name] }
    assert.throws(() => readBackupSettings(env(one)), /off-site backup settings are incomplete/, name)
  }
  await withDirectory(async (dir) => {
    const { io, calls } = backupIO(dir)
    const result = await runScheduledBackup(io, { dir, env: env(partial), ping })
    assert.equal(result.ok, false)
    assert.equal(calls.takeBackup, 0)
    assert.match(result.error, /incomplete/)
    assert.ok(!result.error.includes(KEY_ID))
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
  })
})

test('the bucket address must be plain https', () => {
  assert.equal(readBackupSettings(env(offsiteEnv())).offsite.url, 'https://bucket.example.test/sesame-backups/prod/')
  assert.equal(readBackupSettings(env(offsiteEnv('https://bucket.example.test/p/'))).offsite.url, 'https://bucket.example.test/p/')
  for (const url of [
    'http://bucket.example.test/prod',
    'https://user:pass@bucket.example.test/prod',
    'https://bucket.example.test/prod?x-id=1',
    'https://bucket.example.test/prod#part',
    'ftp://bucket.example.test/prod',
    'not a url',
    'https://bucket.example.test/a/../prod',
    'https://bucket.example.test/a/./prod',
    'https://bucket.example.test/prod:x',
    'https://BUCKET.example.test/prod',
  ]) {
    assert.throws(() => readBackupSettings(env(offsiteEnv(url))), /SESAME_BACKUP_OFFSITE_URL/, url)
  }
})

test('curl config refuses injected values', () => {
  const injections = ['"\nupload-file = "/etc/shadow', 'value\\', 'line\nbreak', 'quote"']
  for (const value of injections) {
    assert.throws(() => readBackupSettings(env({ ...offsiteEnv(), SESAME_BACKUP_OFFSITE_URL: `https://bucket.example.test/${value}` })), /SESAME_BACKUP_OFFSITE_URL/)
    assert.throws(() => readBackupSettings(env({ ...offsiteEnv(), SESAME_BACKUP_OFFSITE_REGION: value })), /SESAME_BACKUP_OFFSITE_REGION/)
    assert.throws(() => readBackupSettings(env({ ...offsiteEnv(), SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID: `KEY${value}000000` })), /SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID/)
    assert.throws(() => readBackupSettings(env({ ...offsiteEnv(), SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY: `secret0000000000${value}` })), /SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY/)
    assert.throws(() => readPingSettings(new Map([['SESAME_BACKUP_PING_URL', `https://ping.example.test/${value}`]])), /SESAME_BACKUP_PING_URL/)
    assert.throws(() => readPingSettings(new Map([['SESAME_BACKUP_FAILURE_PING_URL', `https://ping.example.test/${value}`]])), /SESAME_BACKUP_FAILURE_PING_URL/)
    assert.throws(() => curlPingConfig(`https://ping.example.test/${value}`), /heartbeat/)
  }
  const offsite = readBackupSettings(env(offsiteEnv())).offsite
  assert.throws(() => curlUploadConfig({ offsite, file: '/tmp/a"b', name: 'sesame-20261130T033000Z.env.age', sha256: 'a'.repeat(64), md5: MD5 }), /safely/)
  assert.throws(() => curlUploadConfig({ offsite, file: '/tmp/x', name: '../sesame-20261130T033000Z.env.age', sha256: 'a'.repeat(64), md5: MD5 }), /scheduled backup files/)
  assert.throws(() => curlUploadConfig({ offsite, file: '/tmp/x', name: 'sesame-20261130T033000Z.env.age', sha256: 'A'.repeat(64), md5: MD5 }), /SHA-256/)
  assert.throws(() => curlUploadConfig({ offsite, file: '/tmp/x', name: 'sesame-20261130T033000Z.env.age', sha256: 'a'.repeat(64), md5: 'x"' }), /MD5/)
  assert.equal(readPingSettings(new Map()), null)
  assert.deepEqual(readPingSettings(new Map([['SESAME_BACKUP_PING_URL', 'https://ping.example.test/api/push/abc?status=up&msg=OK']])), { success: 'https://ping.example.test/api/push/abc?status=up&msg=OK', failure: null })
})

test('a good run writes both files, uploads them, prunes and pings success', async () => {
  await withDirectory(async (dir) => {
    const old = ['20261101T033000Z', '20261102T033000Z', '20261103T033000Z']
    for (const stamp of old) {
      for (const name of [`sesame-${stamp}.sql.gz.age`, `sesame-${stamp}.env.age`]) {
        await writeFile(join(dir, name), 'old')
        await writeFile(join(dir, `${name}.uploaded`), '{}')
      }
    }
    const { io, calls } = backupIO(dir)
    const result = await runScheduledBackup(io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '2' }), ping })
    assert.equal(result.ok, true, result.error)
    assert.equal(result.offsite, 'ok')
    assert.deepEqual(result.files, ['sesame-20261130T033000Z.sql.gz.age', 'sesame-20261130T033000Z.env.age'])
    assert.deepEqual(calls.uploads.map(uploadedName), ['sesame-20261130T033000Z.env.age', 'sesame-20261130T033000Z.sql.gz.age'])
    for (const config of calls.uploads) {
      const file = config.match(/^upload-file = "(.*)"$/m)[1]
      assert.match(config, new RegExp(`^header = "x-amz-content-sha256: ${sha256(await readFile(file))}"$`, 'm'))
      assert.match(config, new RegExp(`^header = "Content-MD5: ${createHash('md5').update(await readFile(file)).digest('base64').replaceAll('+', '\\+')}"$`, 'm'))
      assert.match(config, /^aws-sigv4 = "aws:amz:eu-test-1:s3"$/m)
      assert.match(config, /^proto = "=https"$/m)
    }
    assert.deepEqual(calls.pings.map(pingedURL), [ping.success])
    assert.deepEqual((await readdir(dir)).sort(), [
      'sesame-20261103T033000Z.env.age',
      'sesame-20261103T033000Z.env.age.uploaded',
      'sesame-20261103T033000Z.sql.gz.age',
      'sesame-20261103T033000Z.sql.gz.age.uploaded',
      'sesame-20261130T033000Z.env.age',
      'sesame-20261130T033000Z.env.age.uploaded',
      'sesame-20261130T033000Z.sql.gz.age',
      'sesame-20261130T033000Z.sql.gz.age.uploaded',
    ])
    const marker = JSON.parse(await readFile(join(dir, 'sesame-20261130T033000Z.env.age.uploaded'), 'utf8'))
    assert.equal(marker.sha256, sha256(await readFile(join(dir, 'sesame-20261130T033000Z.env.age'))))
  })
})

test('the settings copy is encrypted to its own key, so the database key does not open it', async () => {
  const settingsRecipient = 'age1fictionalsettingsrecipient'
  const usedFor = async (values) => withDirectory(async (dir) => {
    const used = {}
    const { io } = backupIO(dir)
    const { takeBackup, encryptEnvFile } = io
    io.takeBackup = (destination, recipients) => { used.database = recipients; return takeBackup(destination, recipients) }
    io.encryptEnvFile = (staging, recipients) => { used.settings = recipients; return encryptEnvFile(staging, recipients) }
    const result = await runScheduledBackup(io, { dir, env: env(values), ping })
    return { ...used, ok: result.ok, error: result.error }
  })
  assert.deepEqual(await usedFor({ SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: settingsRecipient }), { database: [RECIPIENT], settings: [settingsRecipient], ok: true, error: null })
  assert.deepEqual(await usedFor({ SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: ' ' }), { database: [RECIPIENT], settings: [RECIPIENT], ok: true, error: null })
  assert.deepEqual(await usedFor({}), { database: [RECIPIENT], settings: [RECIPIENT], ok: true, error: null })
  const noKey = await usedFor({ SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: ',' })
  assert.match(noKey.error, /names no key/)
  assert.equal(noKey.database, undefined)
  const sharedKeys = [
    { SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: `${settingsRecipient},${RECIPIENT}` },
    { SESAME_BACKUP_AGE_RECIPIENTS: 'ssh-ed25519 AAAAfictional laptop', SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: 'ssh-ed25519  AAAAfictional safe copy' },
  ]
  for (const values of sharedKeys) {
    const shared = await usedFor(values)
    assert.equal(shared.ok, false)
    assert.match(shared.error, /must not share a key/)
    assert.equal(shared.database, undefined)
  }
  const sshKeys = { SESAME_BACKUP_AGE_RECIPIENTS: 'ssh-ed25519 AAAAone laptop', SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS: 'ssh-ed25519 AAAAtwo laptop' }
  assert.deepEqual(await usedFor(sshKeys), { database: ['ssh-ed25519 AAAAone laptop'], settings: ['ssh-ed25519 AAAAtwo laptop'], ok: true, error: null })
})

test('a run without off-site settings keeps the local backups and still pings', async () => {
  await withDirectory(async (dir) => {
    const { io, calls } = backupIO(dir)
    const result = await runScheduledBackup(io, { dir, env: env(), ping })
    assert.equal(result.ok, true, result.error)
    assert.equal(result.offsite, 'not configured')
    assert.equal(calls.uploads.length, 0)
    assert.deepEqual(calls.pings.map(pingedURL), [ping.success])
  })
})

test('a failed dump leaves no file and prunes nothing', async () => {
  await withDirectory(async (dir) => {
    for (const stamp of ['20261101T033000Z', '20261102T033000Z']) await writeFile(join(dir, `sesame-${stamp}.sql.gz.age`), 'old')
    async function* interrupted() {
      yield dumpPayload().subarray(0, 64)
      throw new Error('dump interrupted')
    }
    const { io, calls } = backupIO(dir, {
      takeBackup: (destination) => writeEncryptedBackup(Readable.from(interrupted()), destination, { recipients: [RECIPIENT], encrypt: fakeAgeEncrypt }),
    })
    const result = await runScheduledBackup(io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '1' }), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /dump interrupted/)
    assert.equal(calls.uploads.length, 0)
    assert.deepEqual(result.pruned, [])
    assert.deepEqual((await readdir(dir)).sort(), ['sesame-20261101T033000Z.sql.gz.age', 'sesame-20261102T033000Z.sql.gz.age'])
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
  })
})

test('a failed env encryption leaves no file', async () => {
  await withDirectory(async (dir) => {
    const destination = join(dir, 'sesame-20261130T033000Z.env.age')
    await assert.rejects(() => writeEncryptedCopy(destination, {
      encrypt: async (staging) => {
        await writeFile(staging, 'partial')
        throw new Error('age exited with status 1')
      },
    }), /age exited/)
    assert.deepEqual(await readdir(dir), [])
    await assert.rejects(() => writeEncryptedCopy(destination, { encrypt: async (staging) => { await writeFile(staging, 'x'); return { bytes: 1 } } }), /digest and size/)
    assert.deepEqual(await readdir(dir), [])
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age'), 'old')
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age.uploaded'), '{}')
    const { io, calls } = backupIO(dir, { encryptEnvFile: async () => { throw new Error('age exited with status 1') } })
    const result = await runScheduledBackup(io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '1' }), ping })
    assert.equal(result.ok, false)
    assert.deepEqual(result.pruned, [])
    assert.deepEqual((await readdir(dir)).sort(), ['sesame-20261101T033000Z.sql.gz.age', 'sesame-20261101T033000Z.sql.gz.age.uploaded', 'sesame-20261130T033000Z.sql.gz.age'])
    assert.equal(calls.uploads.length, 0)
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
  })
})

test('a second run in the same second fails', async () => {
  await withDirectory(async (dir) => {
    const first = backupIO(dir)
    assert.equal((await runScheduledBackup(first.io, { dir, env: env(), ping })).ok, true)
    const before = await readFile(join(dir, 'sesame-20261130T033000Z.sql.gz.age'))
    const second = backupIO(dir)
    const result = await runScheduledBackup(second.io, { dir, env: env(), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /EEXIST|exists/)
    assert.deepEqual(await readFile(join(dir, 'sesame-20261130T033000Z.sql.gz.age')), before)
    assert.deepEqual(second.calls.pings.map(pingedURL), [ping.failure])
  })
})

test('a failed upload is retried next run', async () => {
  await withDirectory(async (dir) => {
    const failing = backupIO(dir, { upload: async () => { throw new Error('curl exited with status 22: The requested URL returned error: 503') } })
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age'), 'old and uploaded')
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age.uploaded'), '{}')
    const failed = await runScheduledBackup(failing.io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '1' }), ping })
    assert.equal(failed.ok, false)
    assert.equal(failed.offsite, 'failed')
    assert.deepEqual(failed.pruned, ['sesame-20261101T033000Z.sql.gz.age', 'sesame-20261101T033000Z.sql.gz.age.uploaded'])
    assert.deepEqual(failing.calls.pings.map(pingedURL), [ping.failure])
    assert.deepEqual((await readdir(dir)).sort(), ['sesame-20261130T033000Z.env.age', 'sesame-20261130T033000Z.sql.gz.age'])

    const working = backupIO(dir, { now: () => '2026-12-01T03:30:00.000Z' })
    const next = await runScheduledBackup(working.io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '1' }), ping })
    assert.equal(next.ok, true, next.error)
    assert.deepEqual(working.calls.uploads.map(uploadedName), [
      'sesame-20261130T033000Z.env.age',
      'sesame-20261130T033000Z.sql.gz.age',
      'sesame-20261201T033000Z.env.age',
      'sesame-20261201T033000Z.sql.gz.age',
    ])
    assert.deepEqual(next.pruned, [
      'sesame-20261130T033000Z.env.age',
      'sesame-20261130T033000Z.env.age.uploaded',
      'sesame-20261130T033000Z.sql.gz.age',
      'sesame-20261130T033000Z.sql.gz.age.uploaded',
    ])
  })
})

test('a lost marker uploads again', async () => {
  await withDirectory(async (dir) => {
    const broken = backupIO(dir, {
      writeMarker: async () => { const error = new Error('no space left on device'); error.code = 'ENOSPC'; throw error },
    })
    const failed = await runScheduledBackup(broken.io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(failed.ok, false)
    assert.match(failed.error, /no space/)
    assert.equal(broken.calls.uploads.length, 2)
    const working = backupIO(dir, { now: () => '2026-12-01T03:30:00.000Z' })
    const next = await runScheduledBackup(working.io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(next.ok, true, next.error)
    assert.ok(working.calls.uploads.map(uploadedName).includes(uploadedName(broken.calls.uploads[0])))
  })
})

test('a marker written by another run is accepted', async () => {
  await withDirectory(async (dir) => {
    const { io } = backupIO(dir, {
      writeMarker: async (path, text) => {
        await writeFile(path, text, { flag: 'wx' })
        const error = new Error('file already exists')
        error.code = 'EEXIST'
        throw error
      },
    })
    const result = await runScheduledBackup(io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(result.ok, true, result.error)
    assert.equal(result.uploaded.length, 2)
  })
})

test('a failed ping does not change the result', async () => {
  await withDirectory(async (dir) => {
    const { io } = backupIO(dir, { ping: async () => { throw new Error('curl exited with status 6: Could not resolve host') } })
    const result = await runScheduledBackup(io, { dir, env: env(), ping })
    assert.equal(result.ok, true)
    assert.match(result.pingError, /Could not resolve host/)
  })
  await withDirectory(async (dir) => {
    const { io, calls } = backupIO(dir)
    const result = await runScheduledBackup(io, { dir, env: env(), ping: null })
    assert.equal(result.ok, true)
    assert.equal(calls.pings.length, 0)
  })
})

test('pruning keeps the newest and ignores other files', () => {
  const names = [
    'sesame-0.6.0-20261121-104327.sql.gz.age',
    'sesame-20261101T033000Z.sql.gz.age',
    'sesame-20261101T033000Z.sql.gz.age.uploaded',
    'sesame-20261101T033000Z.env.age',
    'sesame-20261101T033000Z.env.age.part-0123456789abcdef01234567',
    'sesame-20261102T033000Z.sql.gz.age',
    'sesame-20261103T033000Z.sql.gz.age',
    'sesame-20261103T033000Z.sql.gz.age.part-0123456789abcdef01234567',
    'sesame-20261103T033000Z.env.age',
    'notes.txt',
    'sesame-20261101T033000Z.sql.gz.age.bak',
  ]
  assert.deepEqual(namesToPrune(names, 2), [
    'sesame-20261101T033000Z.env.age',
    'sesame-20261101T033000Z.env.age.part-0123456789abcdef01234567',
    'sesame-20261101T033000Z.sql.gz.age',
    'sesame-20261101T033000Z.sql.gz.age.uploaded',
  ])
  assert.deepEqual(namesToPrune(names, 1, '20261101T033000Z'), ['sesame-20261102T033000Z.sql.gz.age'])
  assert.deepEqual(namesToPrune(names, 14), [])
  assert.deepEqual(pendingUploads(names), [
    'sesame-20261101T033000Z.env.age',
    'sesame-20261102T033000Z.sql.gz.age',
    'sesame-20261103T033000Z.env.age',
    'sesame-20261103T033000Z.sql.gz.age',
  ])
})

test('curl gets the secret on stdin and never on its command line', async () => {
  await withDirectory(async (dir) => {
    const bin = join(dir, 'bin')
    await fileIO.mkdirp(bin)
    await writeFile(join(bin, 'curl'), `#!/bin/sh\nprintf '%s\\n' "$@" > "${dir}/argv"\ncat > "${dir}/stdin"\n`)
    await chmod(join(bin, 'curl'), 0o755)
    const offsite = readBackupSettings(env(offsiteEnv())).offsite
    const config = curlUploadConfig({ offsite, file: join(dir, 'x'), name: 'sesame-20261130T033000Z.env.age', sha256: 'a'.repeat(64), md5: MD5 })
    const path = process.env.PATH
    process.env.PATH = `${bin}:${path}`
    try {
      await runCurl(config)
    } finally {
      process.env.PATH = path
    }
    const argv = await readFile(join(dir, 'argv'), 'utf8')
    assert.equal(argv, '--disable\n--config\n-\n')
    assert.ok(!argv.includes(SECRET))
    assert.equal(await readFile(join(dir, 'stdin'), 'utf8'), config)
  })
})

function hmac(key, text) {
  return createHmac('sha256', key).update(text).digest()
}

function verifySignatureV4(request, body, { keyId, secret, region }) {
  const match = String(request.headers.authorization ?? '').match(/^AWS4-HMAC-SHA256 Credential=([^/]+)\/(\d{8})\/([^/]+)\/s3\/aws4_request, ?SignedHeaders=([a-z0-9;-]+), ?Signature=([0-9a-f]{64})$/)
  if (!match) return 'no signature'
  const [, credentialKey, date, credentialRegion, signedHeaders, signature] = match
  if (credentialKey !== keyId || credentialRegion !== region) return 'wrong credential scope'
  const signed = signedHeaders.split(';')
  if (!signed.includes('host') || !signed.includes('x-amz-content-sha256') || !signed.includes('x-amz-date')) return 'missing signed headers'
  const payloadHash = request.headers['x-amz-content-sha256']
  if (payloadHash !== sha256(body)) return 'body does not match the signed hash'
  if (request.headers['content-md5'] !== createHash('md5').update(body).digest('base64')) return 'body does not match Content-MD5'
  const [path, query = ''] = request.url.split('?')
  const canonicalQuery = query === '' ? '' : query.split('&').sort().join('&')
  const canonicalHeaders = signed.map((name) => `${name}:${String(request.headers[name]).trim().replace(/\s+/g, ' ')}\n`).join('')
  const canonicalRequest = [request.method, path, canonicalQuery, canonicalHeaders, signedHeaders, payloadHash].join('\n')
  const scope = `${date}/${region}/s3/aws4_request`
  const stringToSign = ['AWS4-HMAC-SHA256', request.headers['x-amz-date'], scope, sha256(canonicalRequest)].join('\n')
  const key = hmac(hmac(hmac(hmac(`AWS4${secret}`, date), region), 's3'), 'aws4_request')
  return hmac(key, stringToSign).toString('hex') === signature ? null : 'signature mismatch'
}

const openssl = spawnSync('openssl', ['version'], { stdio: 'ignore' }).status === 0
const curl = spawnSync('curl', ['--version'], { stdio: 'ignore' }).status === 0

async function withBucketServer(run) {
  assert.ok(openssl, 'openssl is required for this test')
  assert.ok(curl, 'curl is required for this test')
  await withDirectory(async (dir) => {
    const certificate = join(dir, 'cert.pem')
    const privateKey = join(dir, 'key.pem')
    const made = spawnSync('openssl', ['req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:prime256v1', '-nodes', '-days', '1', '-subj', '/CN=127.0.0.1', '-addext', 'subjectAltName=IP:127.0.0.1', '-keyout', privateKey, '-out', certificate], { encoding: 'utf8' })
    assert.equal(made.status, 0, made.stderr)
    const bucket = { received: [], secret: SECRET, region: REGION, status: null }
    const server = createServer({ cert: await readFile(certificate), key: await readFile(privateKey) }, async (request, response) => {
      const chunks = []
      for await (const chunk of request) chunks.push(chunk)
      const body = Buffer.concat(chunks)
      const problem = request.method === 'PUT' ? verifySignatureV4(request, body, { keyId: KEY_ID, secret: bucket.secret, region: bucket.region }) : null
      bucket.received.push({ method: request.method, url: request.url, body, problem })
      response.statusCode = problem ? 403 : (bucket.status ?? 200)
      if (response.statusCode >= 300 && response.statusCode < 400) response.setHeader('location', `https://127.0.0.1:${server.address().port}/elsewhere${request.url}`)
      response.end()
    })
    await new Promise((resolveListen) => server.listen(0, '127.0.0.1', resolveListen))
    try {
      bucket.base = `https://127.0.0.1:${server.address().port}`
      bucket.curlArguments = ['--cacert', certificate]
      await run(dir, bucket)
    } finally {
      await new Promise((resolveClose) => server.close(resolveClose))
    }
  })
}

test('curl request verifies as SigV4 and signs the payload hash', { timeout: 60000 }, async () => {
  await withBucketServer(async (dir, bucket) => {
    const offsite = readBackupSettings(env(offsiteEnv(`${bucket.base}/sesame-backups/prod`))).offsite
    const name = 'sesame-20261130T033000Z.sql.gz.age'
    const file = join(dir, name)
    await pipeline(Readable.from([randomBytes(256 * 1024)]), createWriteStream(file))
    const digests = await fileDigests(file)
    const upload = (extra = {}) => runCurl(curlUploadConfig({ offsite, file, name, ...digests, ...extra }), bucket.curlArguments)

    assert.equal(await upload(), '200')
    assert.equal(bucket.received.length, 1)
    assert.equal(bucket.received[0].problem, null)
    assert.equal(bucket.received[0].url, `/sesame-backups/prod/${name}`)
    assert.deepEqual(bucket.received[0].body, await readFile(file))

    await assert.rejects(() => upload({ sha256: sha256(Buffer.from('other bytes')) }), /status 22/)
    assert.equal(bucket.received.at(-1).problem, 'body does not match the signed hash')

    await assert.rejects(() => upload({ md5: MD5 }), /status 22/)
    assert.equal(bucket.received.at(-1).problem, 'body does not match Content-MD5')

    bucket.region = 'eu-other-2'
    await assert.rejects(() => upload(), /status 22/)
    assert.equal(bucket.received.at(-1).problem, 'wrong credential scope')
    bucket.region = REGION

    bucket.secret = 'aDifferentFictionalSecret0000000'
    await assert.rejects(() => upload(), /status 22/)
    assert.equal(bucket.received.at(-1).problem, 'signature mismatch')
    bucket.secret = SECRET

    assert.equal(await runCurl(curlPingConfig(`${bucket.base}/ping/fictional-check`), bucket.curlArguments), '200')
    assert.equal(bucket.received.at(-1).method, 'GET')
    assert.equal(bucket.received.at(-1).url, '/ping/fictional-check')

    await assert.rejects(() => runCurl(curlUploadConfig({ offsite, file, name, ...digests }).replace('https://', 'http://'), bucket.curlArguments), /status 1:/)
  })
})

test('an upload counts only when the bucket answers 200', { timeout: 60000 }, async () => {
  for (const status of [301, 307, 204, 202]) {
    await withBucketServer(async (dir, bucket) => {
      bucket.status = status
      const backups = join(dir, 'backups')
      const { io } = backupIO(backups, {
        upload: (config) => runCurl(config, bucket.curlArguments),
        ping: async () => '200',
      })
      const result = await runScheduledBackup(io, { dir: backups, env: env(offsiteEnv(`${bucket.base}/sesame-backups/prod`)), ping })
      assert.equal(result.ok, false, String(status))
      assert.equal(result.offsite, 'failed')
      assert.match(result.error, new RegExp(`HTTP ${status}`))
      assert.deepEqual(result.uploaded, [])
      assert.ok(!(await readdir(backups)).some((name) => name.endsWith('.uploaded')))
      assert.ok(bucket.received.every((entry) => !entry.url.startsWith('/elsewhere')), 'curl followed a redirect')
    })
  }
  await withDirectory(async (dir) => {
    for (const status of ['204', '200']) {
      assert.equal(await sendPing({ ping: async () => status }, ping, true), null)
    }
    assert.match(await sendPing({ ping: async () => '301' }, ping, true), /HTTP 301/)
    assert.equal(await sendPing({ ping: async () => '200' }, null, true), null)
    assert.ok(dir)
  })
})

test('uploads continue past a file the bucket refuses', async () => {
  await withDirectory(async (dir) => {
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age'), 'age-encryption.org/v1\nold')
    const { io, calls } = backupIO(dir, {
      upload: async (config) => {
        calls.uploads.push(config)
        return uploadedName(config).startsWith('sesame-20261101') ? '403' : '200'
      },
    })
    const result = await runScheduledBackup(io, { dir, env: env({ ...offsiteEnv(), SESAME_BACKUP_KEEP: '1' }), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /sesame-20261101T033000Z\.sql\.gz\.age answered HTTP 403/)
    assert.deepEqual(result.uploaded, ['sesame-20261130T033000Z.env.age', 'sesame-20261130T033000Z.sql.gz.age'])
    assert.deepEqual(result.pruned, [])
    assert.ok((await readdir(dir)).includes('sesame-20261101T033000Z.sql.gz.age'))
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
  })
})

test('a file that is not age output is removed and fails the run', async () => {
  await withDirectory(async (dir) => {
    const plain = async (source, destination) => {
      const chunks = []
      for await (const chunk of source) chunks.push(chunk)
      const bytes = Buffer.concat(chunks)
      await writeFile(destination, bytes, { flag: 'wx' })
      return { sha256: sha256(bytes), bytes: bytes.length }
    }
    const { io } = backupIO(dir, {
      takeBackup: (destination) => writeEncryptedBackup(Readable.from([dumpPayload()]), destination, { recipients: [RECIPIENT], encrypt: plain }),
    })
    const result = await runScheduledBackup(io, { dir, env: env(), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /did not write an age file/)
    assert.deepEqual(await readdir(dir), [])
  })
  await withDirectory(async (dir) => {
    const { io } = backupIO(dir, { encryptEnvFile: async (staging) => { await writeFile(staging, 'SESAME_FICTIONAL=1\n'); return { sha256: 'a'.repeat(64), bytes: 19 } } })
    const result = await runScheduledBackup(io, { dir, env: env(), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /env file encryption step did not write an age file/)
    assert.deepEqual(await readdir(dir), ['sesame-20261130T033000Z.sql.gz.age'])
  })
})

const updateBackup = (version, date) => `sesame-${version}-${date}-104327.sql.gz.age`
const threeRecent = [updateBackup('0.8.0', '20261118'), updateBackup('0.8.1', '20261120'), updateBackup('0.8.2', '20261125')]

test('backups from before an update go after 90 days but the three newest and the named ones stay', () => {
  const now = Date.parse('2026-11-30T03:30:00.000Z')
  const old = [updateBackup('0.6.0', '20260801'), updateBackup('0.7.0-rc.1', '20260802'), updateBackup('0.7.0-rc1', '20260803'), 'sesame-0.7.1-20260901-032959.sql.gz.age']
  const limit = 'sesame-0.7.2-20260901-033000.sql.gz.age'
  const unrelated = [
    'sesame-20260101T033000Z.sql.gz.age',
    'sesame-2026-01-01.sql.gz.age',
    'sesame-manual-20260101-033000.sql.gz.age',
    'sesame-00.6.0-20260101-033000.sql.gz.age',
    'sesame-0.6.0-20260801-104327-copy.sql.gz.age',
    'sesame-0.6.0-20260801-104327.sql.gz',
    'sesame-0.6.0-20260801-104327.sql.gz.age.uploaded',
    'sesame-0.9.0-20261126-104327.sql.gz.age.part-0123456789abcdef01234567',
    'sesame-0.9.0-20260101-104327.sql.gz.age.part-0123456789abcdef01234567',
    'sesame-0.9.0-20261301-104327.sql.gz.age',
    'sesame-0.9.0-20260230-104327.sql.gz.age',
    'sesame-0.9.0-20270101-104327.sql.gz.age',
  ]
  assert.deepEqual(deployBackupsToPrune([...old, ...unrelated, limit, ...threeRecent], [], now), old)
  assert.deepEqual(deployBackupsToPrune([...old, ...unrelated, limit, ...threeRecent], [old[1]], now), [old[0], old[2], old[3]])
  assert.deepEqual(deployBackupsToPrune([...old, ...unrelated], [], now), [old[0]])
  assert.deepEqual(deployBackupsToPrune([...old.slice(1), ...unrelated], [], now), [])
})

async function withUpdateBackups(names, run) {
  await withDirectory(async (dir) => {
    const updates = dirname(dir)
    for (const name of names) await writeFile(join(updates, name), 'fictional')
    const left = async () => (await readdir(updates)).filter((name) => name !== 'scheduled').sort()
    await run({ dir, updates, state: dirname(updates), left })
  })
}

test('the nightly run keeps the update backups that the deploy records name', async () => {
  const [unused, deployed, pending] = [updateBackup('0.5.0', '20260601'), updateBackup('0.6.0', '20260701'), updateBackup('0.7.0', '20260801')]
  await withUpdateBackups([unused, deployed, pending, ...threeRecent], async ({ dir, state, left }) => {
    await writeFile(join(state, 'deployed.json'), JSON.stringify({ current: { backup: { file: `/fictional/backups/${deployed}` } }, history: [{ backup: { file: `/fictional/backups/${unused}` } }] }))
    await writeFile(join(state, 'pending.json'), JSON.stringify({ backup: { file: `/fictional/backups/${pending}` } }))
    const result = await runScheduledBackup(backupIO(dir).io, { dir, env: env(), ping })
    assert.equal(result.ok, true, result.error)
    assert.deepEqual(result.pruned, [unused])
    assert.deepEqual(await left(), [deployed, pending, ...threeRecent])
  })
})

test('after a rollback the backup from before the newer version stays', async () => {
  const [oldest, serving, undone] = [updateBackup('0.5.0', '20260601'), updateBackup('0.6.0', '20260701'), updateBackup('0.7.0', '20260801')]
  await withUpdateBackups([oldest, serving, undone], async ({ dir, state, left }) => {
    await writeFile(join(state, 'deployed.json'), JSON.stringify({ current: { backup: { file: `/fictional/backups/${serving}` } }, history: [] }))
    const result = await runScheduledBackup(backupIO(dir).io, { dir, env: env(), ping })
    assert.equal(result.ok, true, result.error)
    assert.deepEqual(await left(), [oldest, serving, undone])
  })
})

test('an unreadable deploy record stops the deletion and fails the run', async () => {
  const names = [updateBackup('0.6.0', '20260801'), ...threeRecent]
  await withUpdateBackups(names, async ({ dir, state, left }) => {
    await writeFile(join(state, 'deployed.json'), '{')
    assert.equal((await runScheduledBackup(backupIO(dir).io, { dir, env: env(), ping })).ok, false)
    assert.deepEqual(await left(), names)
  })
})

test('update backups are deleted under the lock and wait a night while it is held', async () => {
  const old = updateBackup('0.6.0', '20260801')
  await withUpdateBackups([old, ...threeRecent], async ({ dir, state, left }) => {
    const lock = join(state, 'operation.lock')
    const withDumpLock = async (run) => {
      const release = await acquireLock(lock, { holder: 'backup dump' })
      try { return await run() } finally { await release() }
    }
    let release
    const upload = async () => { release ??= await acquireLock(lock, { holder: 'deploy' }); return '200' }
    const busy = await runScheduledBackup(backupIO(dir, { withDumpLock, upload }).io, { dir, env: env(offsiteEnv()), ping })
    await release()
    assert.equal(busy.ok, true, busy.error)
    assert.deepEqual(await left(), [old, ...threeRecent])

    const { io, calls } = backupIO(dir, { now: () => '2026-12-01T03:30:00.000Z' })
    const unlocked = []
    for (const name of ['readText', 'listFiles', 'unlink']) {
      const call = io[name]
      io[name] = (path) => { if (!calls.locked) unlocked.push(`${name} ${path}`); return call(path) }
    }
    const free = await runScheduledBackup(io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(free.ok, true, free.error)
    assert.deepEqual(unlocked, [])
    assert.deepEqual(await left(), threeRecent)
  })
})

test('a run without its own finished backup and upload deletes no update backup', async () => {
  const names = [updateBackup('0.6.0', '20260801'), ...threeRecent]
  await withUpdateBackups(names, async ({ dir, left }) => {
    for (const broken of [{ takeBackup: async () => { throw new Error('dump interrupted') } }, { upload: async () => '503' }]) {
      const result = await runScheduledBackup(backupIO(dir, broken).io, { dir, env: env(offsiteEnv()), ping })
      assert.equal(result.ok, false)
      assert.deepEqual(await left(), names)
    }
  })
})

test('links, folders and empty files are never deleted and never count as one of the three newest', async () => {
  const [older, ...real] = [updateBackup('0.5.0', '20260601'), updateBackup('0.5.1', '20260602'), updateBackup('0.5.2', '20260603'), updateBackup('0.6.0', '20260701')]
  const [oldLink, folder, brokenLink, empty] = [updateBackup('0.4.0', '20260501'), updateBackup('0.7.0', '20260801'), updateBackup('0.8.0', '20260815'), updateBackup('0.9.0', '20260816')]
  await withUpdateBackups([older, ...real], async ({ dir, updates, left }) => {
    await symlink(join(updates, real[0]), join(updates, oldLink))
    await mkdir(join(updates, folder))
    await symlink(join(updates, 'missing'), join(updates, brokenLink))
    await writeFile(join(updates, empty), '')
    const result = await runScheduledBackup(backupIO(dir).io, { dir, env: env(), ping })
    assert.equal(result.ok, true, result.error)
    assert.deepEqual(await left(), [oldLink, ...real, folder, brokenLink, empty])
  })
})

test('a clock that is wrong at the start or jumps during the run deletes no recent update backup', async () => {
  const names = [updateBackup('0.7.9', '20261110'), ...threeRecent]
  for (const [before, after] of [[NOW, '2027-11-30T03:30:00.000Z'], ['2027-11-30T03:30:00.000Z', NOW]]) {
    await withUpdateBackups(names, async ({ dir, left }) => {
      let now = before
      const { io } = backupIO(dir, { now: () => now, upload: async () => { now = after; return '200' } })
      const result = await runScheduledBackup(io, { dir, env: env(offsiteEnv()), ping })
      assert.equal(result.ok, true, result.error)
      assert.deepEqual(await left(), names)
    })
  }
})

test('an update backup that cannot be deleted fails the run and keeps the new backup', async () => {
  const names = [updateBackup('0.6.0', '20260801'), ...threeRecent]
  await withUpdateBackups(names, async ({ dir, left }) => {
    const { io, calls } = backupIO(dir, { unlink: async () => { throw new Error('permission denied') } })
    const result = await runScheduledBackup(io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /permission denied/)
    assert.deepEqual(result.files, ['sesame-20261130T033000Z.sql.gz.age', 'sesame-20261130T033000Z.env.age'])
    assert.deepEqual(result.pruned, [])
    assert.deepEqual(calls.pings.map(pingedURL), [ping.failure])
    assert.deepEqual(await left(), names)
    assert.deepEqual((await readdir(dir)).sort(), ['env', 'sql.gz'].flatMap((kind) => [`sesame-20261130T033000Z.${kind}.age`, `sesame-20261130T033000Z.${kind}.age.uploaded`]))
  })
})

test('with off-site on, pruning never deletes a file that was not uploaded', () => {
  const names = [
    'sesame-20261101T033000Z.sql.gz.age',
    'sesame-20261101T033000Z.env.age',
    'sesame-20261101T033000Z.env.age.uploaded',
    'sesame-20261102T033000Z.sql.gz.age',
    'sesame-20261102T033000Z.sql.gz.age.uploaded',
  ]
  assert.deepEqual(namesToPrune(names, 1, null, { requireUploaded: true }), ['sesame-20261101T033000Z.env.age', 'sesame-20261101T033000Z.env.age.uploaded'])
  assert.deepEqual(namesToPrune(names, 1), ['sesame-20261101T033000Z.env.age', 'sesame-20261101T033000Z.env.age.uploaded', 'sesame-20261101T033000Z.sql.gz.age'])
})

const lockHolder = `
import { acquireLock } from ${JSON.stringify(new URL('./scheduled-backup-lib.mjs', import.meta.url).href)}
import { appendFileSync } from 'node:fs'
const [path, log, holdMs, crash] = process.argv.slice(1)
try {
  const release = await acquireLock(path, { holder: 'test' })
  appendFileSync(log, 'start ' + process.pid + ' ' + Date.now() + '\\n')
  await new Promise((done) => setTimeout(done, Number(holdMs)))
  appendFileSync(log, 'end ' + process.pid + ' ' + Date.now() + '\\n')
  if (crash === 'crash') process.kill(process.pid, 'SIGKILL')
  await release()
} catch (error) {
  appendFileSync(log, 'refused ' + process.pid + ' ' + error.message.replaceAll('\\n', ' ') + '\\n')
}
`

function runHolder(args) {
  return new Promise((resolveRun) => {
    const child = spawn(process.execPath, ['--input-type=module', '-e', lockHolder, ...args], { stdio: 'ignore' })
    child.on('close', resolveRun)
  })
}

test('one backup, deploy or rollback runs at a time', { timeout: 60000 }, async () => {
  await withDirectory(async (dir) => {
    const lock = join(dir, 'operation.lock')
    const log = join(dir, 'log')
    await writeFile(log, '')
    await Promise.all(Array.from({ length: 6 }, () => runHolder([lock, log, '300', 'release'])))
    let lines = (await readFile(log, 'utf8')).trim().split('\n')
    const started = lines.filter((line) => line.startsWith('start '))
    const refused = lines.filter((line) => line.startsWith('refused '))
    assert.equal(started.length + refused.length, 6)
    assert.ok(started.length >= 1)
    let holding = 0
    for (const line of lines.filter((entry) => !entry.startsWith('refused '))) {
      holding += line.startsWith('start ') ? 1 : -1
      assert.ok(holding <= 1, `two processes held the lock: ${lines.join(' | ')}`)
    }
    for (const line of refused) assert.match(line, /holds .*operation\.lock \((test, process \d+|unknown)\).*systemctl stop sesame-backup\.service/)

    await writeFile(log, '')
    await runHolder([lock, log, '10', 'crash'])
    await runHolder([lock, log, '10', 'release'])
    lines = (await readFile(log, 'utf8')).trim().split('\n')
    assert.equal(lines.filter((line) => line.startsWith('start ')).length, 2, lines.join(' | '))

    const release = await acquireLock(lock, { holder: 'deploy' })
    assert.match(await readFile(lock, 'utf8'), new RegExp(`^deploy, process ${process.pid}\n$`))
    await writeFile(log, '')
    await runHolder([lock, log, '10', 'release'])
    assert.match(await readFile(log, 'utf8'), /^refused .*deploy, process/)
    await release()
    await writeFile(log, '')
    await runHolder([lock, log, '10', 'release'])
    assert.match(await readFile(log, 'utf8'), /^start /)
  })
})

test('the deploy tool refuses a rollback or a second backup while the lock is held', { timeout: 60000 }, async () => {
  const state = new URL('../deploy/state/', import.meta.url).pathname
  await makePrivateDirectory(state)
  for (const [lockName, mode] of [['operation.lock', 'rollback'], ['backup.lock', 'backup']]) {
    const release = await acquireLock(join(state, lockName), { holder: 'test holder' })
    try {
      const result = spawnSync(process.execPath, [new URL('./deploy-release.mjs', import.meta.url).pathname, mode], { encoding: 'utf8', timeout: 20000, killSignal: 'SIGKILL' })
      assert.equal(result.status, 1, mode)
      assert.match(result.stderr, new RegExp(`holds .*${lockName.replace('.', '\\.')} \\(test holder, process`), mode)
    } finally {
      await release()
    }
  }
})

test('the dump lock covers the dump and env copy but not the upload', async () => {
  await withDirectory(async (dir) => {
    const { io, calls } = backupIO(dir)
    let lockedDuringDump = false
    const takeBackup = io.takeBackup
    io.takeBackup = async (...args) => { lockedDuringDump = calls.locked; return takeBackup(...args) }
    const result = await runScheduledBackup(io, { dir, env: env(offsiteEnv()), ping })
    assert.equal(result.ok, true, result.error)
    assert.equal(lockedDuringDump, true)
    assert.equal(calls.uploads.length, 2)
    assert.equal(calls.uploadsWhileLocked, 0)
  })
})

test('a run stops before the dump when the disk is nearly full', async () => {
  await withDirectory(async (dir) => {
    await writeFile(join(dir, 'sesame-20261101T033000Z.sql.gz.age'), Buffer.alloc(4096))
    const tight = backupIO(dir, { freeBytes: async () => MIN_FREE_BYTES - 1 })
    const result = await runScheduledBackup(tight.io, { dir, env: env(), ping })
    assert.equal(result.ok, false)
    assert.match(result.error, /MiB are free/)
    assert.equal(tight.calls.takeBackup, 0)
    assert.deepEqual(tight.calls.pings.map(pingedURL), [ping.failure])
    const big = backupIO(dir, { fileSize: async () => MIN_FREE_BYTES, freeBytes: async () => 3 * MIN_FREE_BYTES - 1 })
    assert.equal((await runScheduledBackup(big.io, { dir, env: env(), ping })).ok, false)
    assert.equal(big.calls.takeBackup, 0)
    const roomy = backupIO(dir, { fileSize: async () => MIN_FREE_BYTES, freeBytes: async () => 3 * MIN_FREE_BYTES })
    assert.equal((await runScheduledBackup(roomy.io, { dir, env: env(), ping })).ok, true)
  })
})

test('the backup directory is private even when it already existed', async () => {
  await withDirectory(async (dir) => {
    const target = join(dir, 'state', 'backups', 'scheduled')
    await mkdir(target, { recursive: true, mode: 0o755 })
    await chmod(target, 0o755)
    await makePrivateDirectory(target)
    assert.equal((await stat(target)).mode & 0o777, 0o700)
  })
})

test('the backup timer runs the backup mode nightly with private files', async () => {
  const unit = await readFile(new URL('../deploy/compose/systemd/sesame-backup.service', import.meta.url), 'utf8')
  const timer = await readFile(new URL('../deploy/compose/systemd/sesame-backup.timer', import.meta.url), 'utf8')
  assert.match(unit, /^Type=oneshot$/m)
  assert.match(unit, /^ExecStart=\/usr\/bin\/node scripts\/deploy-release\.mjs backup$/m)
  assert.match(unit, /^WorkingDirectory=\/opt\/sesame\/sesame-server$/m)
  assert.match(unit, /^UMask=0077$/m)
  assert.match(timer, /^OnCalendar=\*-\*-\* 03:30:00 UTC$/m)
  assert.match(timer, /^Persistent=true$/m)
  assert.match(unit, /^OnFailure=sesame-backup-failed\.service$/m)
  const failed = await readFile(new URL('../deploy/compose/systemd/sesame-backup-failed.service', import.meta.url), 'utf8')
  assert.match(failed, /^ExecStart=\/usr\/bin\/node scripts\/deploy-release\.mjs backup-failed$/m)
  const source = await readFile(new URL('./deploy-release.mjs', import.meta.url), 'utf8')
  assert.match(unit, /^TimeoutStartSec=6h$/m)
  assert.match(unit, /^Environment=PATH=\/usr\/local\/sbin:\/usr\/local\/bin:\/usr\/sbin:\/usr\/bin$/m)
  assert.match(unit, /^Wants=network-online\.target docker\.service$/m)
  assert.doesNotMatch(unit, /^Requires=/m)
  assert.match(failed, /^Environment=PATH=\/usr\/local\/sbin:\/usr\/local\/bin:\/usr\/sbin:\/usr\/bin$/m)
  assert.match(failed, /^UMask=0077$/m)
  assert.match(failed, /^TimeoutStartSec=5min$/m)
  const offsite = readBackupSettings(env(offsiteEnv())).offsite
  assert.match(curlUploadConfig({ offsite, file: '/tmp/x', name: 'sesame-20261130T033000Z.env.age', sha256: 'a'.repeat(64), md5: MD5 }), /^retry-max-time = 3600$/m)
  assert.match(curlPingConfig('https://ping.example.test/x'), /^retry-max-time = 120$/m)
})
