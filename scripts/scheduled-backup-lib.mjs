import { spawn } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { chmod, link, mkdir, open, readdir, readFile, stat, unlink } from 'node:fs/promises'
import { basename, dirname, join } from 'node:path'
import { assertBackupRecipients, parseBackupRecipients, RELEASE_VERSION } from './deploy-release-lib.mjs'

export const DEFAULT_KEEP = 14
export const MIN_FREE_BYTES = 1024 * 1024 * 1024
const MAX_KEEP = 365
const DEPLOY_BACKUPS_TO_KEEP = 3
const DEPLOY_BACKUP_MAX_AGE_MS = 90 * 24 * 60 * 60 * 1000
const DEPLOY_BACKUP_NAME = /^sesame-(.+)-(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})(\d{2})\.sql\.gz\.age$/
const BACKUP_NAME = /^sesame-(\d{8}T\d{6}Z)\.(sql\.gz|env)\.age$/
const MARKER_NAME = /^sesame-(\d{8}T\d{6}Z)\.(sql\.gz|env)\.age\.uploaded$/
const STAGING_NAME = /^sesame-(\d{8}T\d{6}Z)\.(sql\.gz|env)\.age\.part-[0-9a-f]{24}$/
const OFFSITE_FIELDS = [
  ['url', 'SESAME_BACKUP_OFFSITE_URL'],
  ['region', 'SESAME_BACKUP_OFFSITE_REGION'],
  ['accessKeyId', 'SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID'],
  ['secretAccessKey', 'SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY'],
]
const BUCKET_URL_CHARACTERS = /^[A-Za-z0-9._~:/-]+$/
const PING_URL_CHARACTERS = /^[A-Za-z0-9._~:/?&=%+-]+$/
const REGION = /^[a-z0-9-]{1,64}$/
const ACCESS_KEY_ID = /^[A-Za-z0-9]{8,128}$/
const SECRET_ACCESS_KEY = /^[A-Za-z0-9/+=_-]{16,256}$/
const SAFE_PATH = /^[^"\\\r\n\0]+$/
const SHA256_HEX = /^[0-9a-f]{64}$/
const MD5_BASE64 = /^[A-Za-z0-9+/]{22}==$/
const AGE_HEADER = 'age-encryption.org/v1\n'

export function scheduledStamp(iso) {
  const match = String(iso).match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d+)?Z$/)
  if (!match) throw new Error('The backup clock did not give a UTC time.')
  return `${match[1]}${match[2]}${match[3]}T${match[4]}${match[5]}${match[6]}Z`
}

export function backupFileNames(stamp) {
  return { dump: `sesame-${stamp}.sql.gz.age`, env: `sesame-${stamp}.env.age` }
}

export function readPingSettings(env) {
  const success = optionalValue(env, 'SESAME_BACKUP_PING_URL')
  const failure = optionalValue(env, 'SESAME_BACKUP_FAILURE_PING_URL')
  if (success !== null) assertHttpsURL(success, 'SESAME_BACKUP_PING_URL', { allowQuery: true })
  if (failure !== null) assertHttpsURL(failure, 'SESAME_BACKUP_FAILURE_PING_URL', { allowQuery: true })
  if (success === null && failure === null) return null
  return { success, failure }
}

export function readBackupSettings(env) {
  const recipients = parseBackupRecipients(env.get('SESAME_BACKUP_AGE_RECIPIENTS'))
  assertBackupRecipients(recipients)
  const keepText = optionalValue(env, 'SESAME_BACKUP_KEEP')
  const keep = keepText === null ? DEFAULT_KEEP : Number(keepText)
  if (!/^\d+$/.test(keepText ?? '14') || !Number.isInteger(keep) || keep < 1 || keep > MAX_KEEP) {
    throw new Error(`SESAME_BACKUP_KEEP must be a whole number from 1 to ${MAX_KEEP}.`)
  }
  return { recipients, settingsRecipients: readSettingsRecipients(env, recipients), keep, offsite: readOffsiteSettings(env) }
}

function readSettingsRecipients(env, databaseRecipients) {
  const value = optionalValue(env, 'SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS')
  if (value === null) return databaseRecipients
  const recipients = parseBackupRecipients(value)
  if (recipients.length === 0) throw new Error('SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS names no key. Set a public recipient or leave it empty.')
  const keyWithoutComment = (recipient) => recipient.split(/\s+/, 2).join(' ')
  const databaseKeys = databaseRecipients.map(keyWithoutComment)
  if (recipients.some((recipient) => databaseKeys.includes(keyWithoutComment(recipient)))) {
    throw new Error('SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS must not share a key with SESAME_BACKUP_AGE_RECIPIENTS, or one key opens both the database and the settings that decrypt it.')
  }
  return recipients
}

function readOffsiteSettings(env) {
  const values = {}
  const missing = []
  for (const [field, name] of OFFSITE_FIELDS) {
    values[field] = optionalValue(env, name)
    if (values[field] === null) missing.push(name)
  }
  if (missing.length === OFFSITE_FIELDS.length) return null
  if (missing.length > 0) {
    throw new Error(`The off-site backup settings are incomplete. Set ${missing.join(', ')} as well, or remove every SESAME_BACKUP_OFFSITE_ setting.`)
  }
  assertHttpsURL(values.url, 'SESAME_BACKUP_OFFSITE_URL', { allowQuery: false })
  if (!REGION.test(values.region)) throw new Error('SESAME_BACKUP_OFFSITE_REGION must use lowercase letters, digits and hyphens.')
  if (!ACCESS_KEY_ID.test(values.accessKeyId)) throw new Error('SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID must be 8 to 128 letters and digits.')
  if (!SECRET_ACCESS_KEY.test(values.secretAccessKey)) {
    throw new Error('SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY must be 16 to 256 characters of letters, digits and / + = _ -.')
  }
  const url = values.url.endsWith('/') ? values.url : `${values.url}/`
  return { ...values, url }
}

function optionalValue(env, name) {
  const value = env.get(name)
  if (value === undefined || value === null || String(value).trim() === '') return null
  return String(value).trim()
}

function assertHttpsURL(value, name, { allowQuery }) {
  const characters = allowQuery ? PING_URL_CHARACTERS : BUCKET_URL_CHARACTERS
  let url
  try {
    url = new URL(value)
  } catch {
    throw new Error(`${name} must be an https address.`)
  }
  if (!characters.test(value) || url.protocol !== 'https:' || url.hostname === '' || url.username !== '' || url.password !== '' || url.hash !== '') {
    throw new Error(`${name} must be a plain https address with no user name, password or fragment${allowQuery ? '' : ' and no query'}.`)
  }
  if (!allowQuery) {
    const path = value.startsWith(url.origin) ? value.slice(url.origin.length) : null
    if (path === null || path.includes(':') || path.split('/').some((segment) => segment === '.' || segment === '..')) {
      throw new Error(`${name} must give the host in lowercase and a path with no dot segments or colons.`)
    }
  }
}

export function curlUploadConfig({ offsite, file, name, sha256, md5 }) {
  if (!BACKUP_NAME.test(name)) throw new Error('Only scheduled backup files are uploaded.')
  if (!SAFE_PATH.test(file)) throw new Error('The backup path cannot be passed to curl safely.')
  if (!SHA256_HEX.test(sha256)) throw new Error('The backup digest is not a SHA-256 hex digest.')
  if (!MD5_BASE64.test(md5)) throw new Error('The backup checksum is not a base64 MD5 digest.')
  return [
    `url = "${offsite.url}${name}"`,
    `upload-file = "${file}"`,
    `user = "${offsite.accessKeyId}:${offsite.secretAccessKey}"`,
    `aws-sigv4 = "aws:amz:${offsite.region}:s3"`,
    `header = "x-amz-content-sha256: ${sha256}"`,
    `header = "Content-MD5: ${md5}"`,
    'output = "/dev/null"',
    'write-out = "%{http_code}"',
    'proto = "=https"',
    'tlsv1.2',
    'fail',
    'silent',
    'show-error',
    'connect-timeout = 30',
    'max-time = 3600',
    'retry = 3',
    'retry-max-time = 3600',
    '',
  ].join('\n')
}

export function curlPingConfig(url) {
  assertHttpsURL(url, 'The heartbeat address', { allowQuery: true })
  return [
    `url = "${url}"`,
    'output = "/dev/null"',
    'write-out = "%{http_code}"',
    'proto = "=https"',
    'tlsv1.2',
    'fail',
    'silent',
    'show-error',
    'connect-timeout = 10',
    'max-time = 30',
    'retry = 3',
    'retry-max-time = 120',
    '',
  ].join('\n')
}

export function runCurl(config, extraArguments = []) {
  return new Promise((resolveRun, rejectRun) => {
    const child = spawn('curl', ['--disable', ...extraArguments, '--config', '-'], { stdio: ['pipe', 'pipe', 'pipe'] })
    let stdout = ''
    let stderr = ''
    child.on('error', (error) => rejectRun(new Error(`curl could not start: ${error.message}`)))
    child.stdout.on('data', (chunk) => { stdout = `${stdout}${chunk}`.slice(-1024) })
    child.stderr.on('data', (chunk) => { stderr = `${stderr}${chunk}`.slice(-4096) })
    child.on('close', (code) => {
      if (code === 0) return resolveRun(stdout.trim())
      const line = stderr.trim().split('\n').pop() || 'no diagnostics'
      rejectRun(new Error(`curl exited with status ${code}: ${line}`))
    })
    child.stdin.on('error', () => {})
    child.stdin.end(config)
  })
}

function assertStatus(status, accepted, what) {
  if (!accepted.test(String(status ?? ''))) {
    throw new Error(`${what} answered HTTP ${String(status ?? '').slice(0, 3) || 'nothing'}, so it is not counted as done.`)
  }
}

export async function fileDigests(path) {
  const sha256 = createHash('sha256')
  const md5 = createHash('md5')
  for await (const chunk of createReadStream(path)) {
    sha256.update(chunk)
    md5.update(chunk)
  }
  return { sha256: sha256.digest('hex'), md5: md5.digest('base64') }
}

export async function listFilesWithContent(path) {
  const names = []
  for (const entry of await readdir(path, { withFileTypes: true })) {
    if (entry.isFile() && (await stat(join(path, entry.name))).size > 0) names.push(entry.name)
  }
  return names
}

export async function readHead(path, length) {
  const handle = await open(path, 'r')
  try {
    const buffer = Buffer.alloc(length)
    const { bytesRead } = await handle.read(buffer, 0, length, 0)
    return buffer.subarray(0, bytesRead).toString('latin1')
  } finally {
    await handle.close()
  }
}

export async function makePrivateDirectory(path) {
  await mkdir(path, { recursive: true, mode: 0o700 })
  await chmod(path, 0o700)
}

export async function acquireLock(path, { holder }) {
  const handle = await open(path, 'a+', 0o600)
  try {
    const locked = await new Promise((resolveLock, rejectLock) => {
      const child = spawn('flock', ['--nonblock', '--exclusive', '3'], { stdio: ['ignore', 'ignore', 'pipe', handle.fd] })
      let stderr = ''
      child.stderr.on('data', (chunk) => { stderr = `${stderr}${chunk}`.slice(-1024) })
      child.on('error', (error) => rejectLock(new Error(`flock could not start: ${error.message}`)))
      child.on('close', (code) => {
        if (code === 0) return resolveLock(true)
        if (code === 1) return resolveLock(false)
        rejectLock(new Error(`flock exited with status ${code}: ${stderr.trim() || 'no diagnostics'}`))
      })
    })
    if (!locked) {
      const current = (await readFile(path, 'utf8').catch(() => '')).trim().slice(0, 200) || 'unknown'
      throw Object.assign(new Error(`Another Sesame backup, deploy or rollback holds ${path} (${current}). Wait for it to finish. If it is the nightly backup, systemctl stop sesame-backup.service ends it.`), { code: 'ELOCKED' })
    }
    await handle.truncate(0)
    await handle.write(`${holder}, process ${process.pid}\n`, 0)
  } catch (error) {
    await handle.close()
    throw error
  }
  return () => handle.close()
}

async function assertAgeFile(io, path) {
  if (await io.readHead(path, AGE_HEADER.length) !== AGE_HEADER) {
    await io.unlink(path)
    throw new Error('The encryption step did not write an age file, so the file was removed.')
  }
}

export async function writeEncryptedCopy(destination, { encrypt, readHead: readStart = readHead }) {
  const staging = `${destination}.part-${randomBytes(12).toString('hex')}`
  try {
    const result = await encrypt(staging)
    if (!result || !SHA256_HEX.test(result.sha256 ?? '') || !Number.isFinite(result.bytes) || result.bytes < 1) {
      throw new Error('The env file encryption step did not report the encrypted digest and size.')
    }
    if (await readStart(staging, AGE_HEADER.length) !== AGE_HEADER) {
      throw new Error('The env file encryption step did not write an age file.')
    }
    await link(staging, destination)
    return result
  } finally {
    try {
      await unlink(staging)
    } catch (error) {
      if (error.code !== 'ENOENT') throw error
    }
  }
}

export function namesToPrune(names, keep, protectedStamp, { requireUploaded = false } = {}) {
  const present = new Set(names)
  const stamps = new Set()
  for (const name of names) {
    const match = name.match(BACKUP_NAME)
    if (match) stamps.add(match[1])
  }
  const kept = new Set([...stamps].sort().reverse().slice(0, keep))
  if (protectedStamp) kept.add(protectedStamp)
  const held = new Set()
  if (requireUploaded) {
    for (const name of names) {
      if (BACKUP_NAME.test(name) && !present.has(`${name}.uploaded`)) held.add(name)
    }
  }
  return names.filter((name) => {
    if (held.has(name)) return false
    const match = name.match(BACKUP_NAME) ?? name.match(MARKER_NAME) ?? name.match(STAGING_NAME)
    return match !== null && !kept.has(match[1])
  }).sort()
}

function deployBackupTime(name) {
  const match = name.match(DEPLOY_BACKUP_NAME)
  if (!match || !RELEASE_VERSION.test(match[1])) return null
  const [, , year, month, day, hour, minute, second] = match
  const iso = `${year}-${month}-${day}T${hour}:${minute}:${second}.000Z`
  const time = Date.parse(iso)
  return Number.isFinite(time) && new Date(time).toISOString() === iso ? time : null
}

export function deployBackupsToPrune(files, protectedNames, now) {
  const backups = files
    .map((name) => ({ name, time: deployBackupTime(name) }))
    .filter(({ time }) => time !== null && time <= now)
    .sort((left, right) => right.time - left.time)
  return backups
    .slice(DEPLOY_BACKUPS_TO_KEEP)
    .filter(({ name, time }) => now - time > DEPLOY_BACKUP_MAX_AGE_MS && !protectedNames.includes(name))
    .map(({ name }) => name)
    .sort()
}

export function pendingUploads(names) {
  const present = new Set(names)
  return names.filter((name) => BACKUP_NAME.test(name) && !present.has(`${name}.uploaded`)).sort()
}

export async function runScheduledBackup(io, { dir, env, ping }) {
  const result = { stamp: null, files: [], uploaded: [], pruned: [], offsite: 'not configured', ok: false, error: null, pingError: null }
  try {
    const settings = readBackupSettings(env)
    if (settings.offsite) result.offsite = 'pending'
    await io.makePrivateDirectory(dir)
    const startedAt = io.now()
    result.stamp = scheduledStamp(startedAt)
    const names = backupFileNames(result.stamp)
    const dumpPath = join(dir, names.dump)
    const envPath = join(dir, names.env)
    await assertFreeSpace(io, dir)
    await io.withDumpLock(async () => {
      await io.takeBackup(dumpPath, settings.recipients)
      await assertAgeFile(io, dumpPath)
      result.files.push(names.dump)
      await writeEncryptedCopy(envPath, { encrypt: (staging) => io.encryptEnvFile(staging, settings.settingsRecipients), readHead: io.readHead })
      result.files.push(names.env)
    })
    let uploadError = null
    if (settings.offsite) {
      uploadError = await uploadPending(io, dir, settings.offsite, result)
      result.offsite = uploadError ? 'failed' : 'ok'
    }
    const prune = namesToPrune(await io.listDir(dir), settings.keep, result.stamp, { requireUploaded: Boolean(settings.offsite) })
    for (const name of prune) {
      await io.unlink(join(dir, name))
      result.pruned.push(name)
    }
    if (uploadError) throw uploadError
    await pruneDeployBackups(io, dirname(dir), startedAt, result)
    result.ok = true
  } catch (error) {
    result.error = error instanceof Error ? error.message : String(error)
  }
  result.pingError = await sendPing(io, ping, result.ok)
  return result
}

async function pruneDeployBackups(io, dir, startedAt, result) {
  try {
    await io.withDumpLock(async () => {
      const now = Math.min(Date.parse(startedAt), Date.parse(io.now()))
      const stateDir = dirname(dir)
      const deployed = await readRecord(io, join(stateDir, 'deployed.json'))
      const pending = await readRecord(io, join(stateDir, 'pending.json'))
      const protectedNames = [deployed?.current?.backup?.file, pending?.backup?.file].filter(Boolean).map((file) => basename(file))
      for (const name of deployBackupsToPrune(await io.listFiles(dir), protectedNames, now)) {
        await io.unlink(join(dir, name))
        result.pruned.push(name)
      }
    })
  } catch (error) {
    if (error.code !== 'ELOCKED') throw error
  }
}

async function readRecord(io, path) {
  try {
    return JSON.parse(await io.readText(path))
  } catch (error) {
    if (error.code === 'ENOENT') return null
    throw error
  }
}

async function assertFreeSpace(io, dir) {
  let largest = 0
  for (const name of await io.listDir(dir)) {
    if (/\.sql\.gz\.age$/.test(name) && BACKUP_NAME.test(name)) largest = Math.max(largest, await io.fileSize(join(dir, name)))
  }
  const needed = Math.max(MIN_FREE_BYTES, largest * 3)
  const free = await io.freeBytes(dir)
  if (free < needed) {
    throw new Error(`Only ${Math.floor(free / 1048576)} MiB are free next to the backups and the run needs ${Math.ceil(needed / 1048576)} MiB, so no backup was taken. Free space or fix the off-site copy so old backups can be pruned.`)
  }
}

export async function sendPing(io, ping, ok) {
  const pingURL = ping ? (ok ? ping.success : ping.failure) : null
  if (!pingURL) return null
  try {
    assertStatus(await io.ping(curlPingConfig(pingURL)), /^2\d\d$/, 'The heartbeat address')
    return null
  } catch (error) {
    return error instanceof Error ? error.message : String(error)
  }
}

async function uploadPending(io, dir, offsite, result) {
  let firstError = null
  for (const name of pendingUploads(await io.listDir(dir))) {
    try {
      const file = join(dir, name)
      const digests = await io.fileDigests(file)
      assertStatus(await io.upload(curlUploadConfig({ offsite, file, name, ...digests })), /^200$/, `The bucket upload of ${name}`)
      try {
        await io.writeMarker(join(dir, `${name}.uploaded`), `${JSON.stringify({ sha256: digests.sha256, uploadedAt: io.now() })}\n`)
      } catch (error) {
        if (error.code !== 'EEXIST') throw error
      }
      result.uploaded.push(name)
    } catch (error) {
      firstError ??= error
    }
  }
  return firstError
}
