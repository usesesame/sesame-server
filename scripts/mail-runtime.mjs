import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, lstatSync, mkdirSync, readFileSync, rmdirSync, unlinkSync } from 'node:fs'
import { lookup } from 'node:dns/promises'
import { createConnection } from 'node:net'
import { setTimeout as delay } from 'node:timers/promises'
import { request } from 'node:https'
import { writeEnvFileAtomic } from './setup-lib.mjs'

const files = ['compose.yaml', 'compose.mail.yaml', 'compose.mail-accounts.yaml']
export const composeArgs = ['compose', ...files.flatMap(file => ['-f', file])]
export const databases = [
  { service: 'mail-db', user: 'sesame', file: 'accounts.age' },
  { service: 'mail-engine-db', user: 'sesamemail', file: 'messages.age' },
]
export const settingsFiles = ['api', 'database', 'engine', 'engine-db', 'migrate', 'provision']
export const stateFile = '.env.mail/installation.json'
const lock = '.env.mail/starting'
const firstStart = '.env.mail/first-start.json'
export const digest = bytes => createHash('sha256').update(bytes).digest('hex')

export function docker(...args) {
  const result = spawnSync('docker', args, { encoding: 'utf8', timeout: 180_000, maxBuffer: 1024 * 1024 })
  if (result.status !== 0) throw new Error('Mail service unavailable')
  return result.stdout.trim()
}

export const compose = (...args) => docker(...composeArgs, ...args)
export const configuration = () => JSON.parse(compose('config', '--format', 'json'))

export function installation() {
  const dir = lstatSync('.')
  if (dir.uid !== process.getuid() || (dir.mode & 0o077)) throw new Error()
  const plan = JSON.parse(readFileSync('plan.json', 'utf8'))
  return files.map(path => {
    if (!lstatSync(path).isFile()) throw new Error()
    const hash = digest(readFileSync(path))
    if (plan.files.find(item => item.path === path)?.sha256 !== hash) throw new Error()
    return hash
  }).slice(1).join(':')
}

export function settings() {
  return Object.fromEntries(settingsFiles.map(name => {
    const path = '.env.mail/' + name
    const info = lstatSync(path)
    if (!info.isFile() || info.uid !== process.getuid() || (info.mode & 0o077) || info.size > 8192) throw new Error()
    return [name, readFileSync(path, 'utf8')]
  }))
}

export async function locked(action) {
  const dir = lstatSync('.env.mail')
  if (!dir.isDirectory() || dir.uid !== process.getuid() || (dir.mode & 0o077)) throw new Error()
  mkdirSync(lock, { mode: 0o700 })
  try {
    if (existsSync('.env.mail/restoring')) throw new Error()
    return await action(lock)
  } finally {
    rmdirSync(lock)
  }
}

export function query({ service, user }, sql) {
  return compose('exec', '-T', service, 'psql', '-XAt', '-v', 'ON_ERROR_STOP=1', '-U', user, '-d', user, '-c', sql)
}

export function clusterIds() {
  const ids = databases.map(db => query(db, 'SELECT system_identifier FROM pg_control_system()'))
  if (!ids.every(id => /^\d+$/.test(id)) || ids[0] === ids[1]) throw new Error()
  return ids
}

export function storage() {
  const ids = clusterIds()
  query(databases[0], 'SELECT 1 FROM sesame_mail_mailboxes LIMIT 1')
  query(databases[1], 'SELECT 1 FROM t LIMIT 1')
  return ids
}

function record(path) {
  const info = lstatSync(path, { throwIfNoEntry: false })
  if (!info) return null
  if (!info.isFile() || info.uid !== process.getuid() || (info.mode & 0o077) || info.size > 8192) throw new Error()
  const value = JSON.parse(readFileSync(path, 'utf8'))
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error()
  return value
}

function previous() {
  const state = record(stateFile)
  if (!state) return null
  const { clusters, project, issuer, pendingTLS } = state
  if (!Array.isArray(clusters) || clusters.length !== databases.length || new Set(clusters).size !== clusters.length ||
      !clusters.every(id => typeof id === 'string' && /^\d+$/.test(id)) ||
      typeof issuer !== 'string' || !/^[a-f0-9]{64}$/.test(issuer) ||
      (project !== undefined && (typeof project !== 'string' || !project)) ||
      (pendingTLS !== undefined && pendingTLS !== true)) throw new CheckError('Check the Mail installation record.')
  return state
}

function fingerprint() {
  return digest(JSON.stringify([installation(), settings()]))
}

function checkEmptyVolume(config, key) {
  const name = config.volumes[key].name
  const [volume] = JSON.parse(docker('volume', 'inspect', name))
  if (volume.Name !== name || volume.Driver !== 'local' || Object.keys(volume.Options ?? {}).length ||
      volume.Labels?.['com.docker.compose.project'] !== config.name ||
      volume.Labels?.['com.docker.compose.volume'] !== key ||
      docker('ps', '-aq', '--filter', 'volume=' + name)) throw new CheckError('Check the original Mail volumes.')
  docker('run', '--rm', '--pull=never', '--network=none', '--read-only', '--cap-drop=ALL',
    '--mount', 'type=volume,source=' + name + ',target=/check,readonly,volume-nocopy',
    '--entrypoint', '/bin/sh', config.services['mail-db'].image, '-c',
    'entries=$(ls -iA /check) && test -z "$entries"')
}

function checkProject(config, state, pending, stopping) {
  if (state?.project && state.project !== config.name) throw new CheckError('Check the Compose project name.')
  const directories = docker('ps', '-a', '--filter', 'label=com.docker.compose.project=' + config.name,
    '--format', '{{json (.Label "com.docker.compose.project.working_dir")}}')
  if (directories && directories.split('\n').some(line => JSON.parse(line) !== process.cwd())) {
    throw new CheckError('This Compose project belongs to another installation.')
  }
  if (pending && stopping) return
  const names = new Set(docker('volume', 'ls', '-q').split('\n'))
  const has = key => names.has(config.volumes[key].name)
  if (!state) {
    const existing = ['mail-database', 'mail-messages', 'mail-tls'].filter(has)
    if (existing.length && !compose('ps', '-a', '-q', 'mail-db', 'mail-engine-db')) {
      if (!pending) throw new CheckError('This project already has Mail data.')
      for (const key of existing) checkEmptyVolume(config, key)
    }
    return
  }
  if (!has('mail-database') || !has('mail-messages') || (!state.pendingTLS && !has('mail-tls'))) {
    throw new CheckError('Check mail storage.')
  }
}

const limitNames = [
  'SESAME_MAIL_NEW_FREE_LIMITS', 'SESAME_MAIL_ESTABLISHED_FREE_LIMITS',
  'SESAME_MAIL_NEW_PLUS_LIMITS', 'SESAME_MAIL_ESTABLISHED_PLUS_LIMITS',
]

function checkedPair(pair) {
  if (typeof pair === 'string' && /^\d+,\d+$/.test(pair)) {
    const [hour, day] = pair.split(',').map(Number)
    if (hour >= 1 && day >= hour && day <= 2147483647) return hour + ',' + day
  }
  throw new CheckError('Check the Mail recipient limits.')
}

export function recipientLimits(saved = {}, environment = {}) {
  if (!saved || typeof saved !== 'object' || Array.isArray(saved) || Object.keys(saved).some(key => !limitNames.includes(key))) {
    throw new CheckError('Check the Mail recipient limits.')
  }
  const limits = {}
  for (const key of limitNames) {
    if (Object.hasOwn(saved, key)) limits[key] = checkedPair(saved[key])
    if (Object.hasOwn(environment, key) && environment[key] !== '') limits[key] = checkedPair(environment[key])
  }
  return limits
}

function runningLimits() {
  const id = compose('ps', '-q', 'mail-api')
  if (!/^[a-f0-9]{64}$/.test(id)) throw new Error()
  const entries = JSON.parse(docker('inspect', '--type', 'container', '--format', '{{json .Config.Env}}', id))
  const environment = {}
  for (const entry of entries) {
    const name = entry.split('=', 1)[0]
    if (!limitNames.includes(name)) continue
    if (Object.hasOwn(environment, name)) throw new Error()
    environment[name] = entry.slice(name.length + 1)
  }
  return recipientLimits({}, environment)
}

function checkedInstallation({ stopping = false } = {}) {
  const state = previous()
  const hash = fingerprint()
  if (state && hash !== state.settings) throw new CheckError('Check settings or keys.')
  const config = configuration()
  const original = state ? null : record(firstStart)
  const pending = Boolean(original)
  if (original) {
    if (original.directory !== process.cwd() || original.project !== config.name || original.settings !== hash) {
      throw new CheckError('Check the original Mail directory, project and settings.')
    }
  }
  checkProject(config, state, pending, stopping)
  return { state, config, hash, pending, original }
}

export function checkBeforeStart() {
  const { state, config, hash, pending, original } = checkedInstallation()
  const limits = recipientLimits((state ?? original)?.recipientLimits, config.services['mail-api']?.environment)
  if (state) {
    compose('up', '-d', '--wait', 'mail-db', 'mail-engine-db')
    if (storage().join() !== state.clusters.join()) throw new CheckError('Check mail storage.')
  } else if (!pending) {
    writeEnvFileAtomic(firstStart, JSON.stringify({ directory: process.cwd(), project: config.name, settings: hash, recipientLimits: limits }))
  }
  return { smtp: Boolean(config.services?.['mail-smtp']), initial: !state, limits }
}

export function disable() {
  const { state, pending } = checkedInstallation({ stopping: true })
  if (!state?.project && !pending) throw new CheckError('Start Mail once to confirm its project.')
  const services = Object.keys(JSON.parse(compose('--profile', 'setup', 'config', '--format', 'json')).services)
    .filter(name => name.startsWith('mail-'))
  if (!services.length) throw new Error()
  if (pending) {
    compose('--profile', 'setup', 'stop', ...services)
    if (compose('--profile', 'setup', 'ps', '-q', ...services)) throw new Error()
    return
  }
  compose('--profile', 'setup', 'rm', '-s', '-f', ...services)
  if (compose('--profile', 'setup', 'ps', '-a', '-q', ...services)) throw new Error()
}

export async function checkNames(domain, resolve = lookup) {
  for (const prefix of ['mail', 'account', 'api', 'mx1']) {
    const host = prefix + '.' + domain
    try {
      const addresses = await resolve(host, { all: true })
      if (!addresses.length || addresses.some(item => item.address !== '127.0.0.1' || item.family !== 4)) throw new Error()
    } catch {
      throw new CheckError('Point ' + host + ' to 127.0.0.1.')
    }
  }
}

function mailDomain(config) {
  return config.services['mail-api'].environment.SESAME_MAIL_PRIMARY_DOMAIN
}

function get(host, path, ca, status = 200) {
  return new Promise((resolve, reject) => {
    const req = request({
      hostname: '127.0.0.1', port: 8443, servername: host, ca, path, agent: false,
      headers: { Host: host + ':8443' },
    }, res => {
      let body = ''
      res.setEncoding('utf8')
      res.on('data', chunk => {
        body += chunk
        if (body.length > 256 * 1024) req.destroy(new Error())
      })
      res.on('error', reject)
      res.on('end', () => res.statusCode === status ? resolve(body) : reject(new Error()))
    })
    req.setTimeout(5000, () => req.destroy(new Error()))
    req.on('error', reject)
    req.end()
  })
}

async function routes(domain) {
  const ca = readFileSync('.env.mail/root.crt')
  const api = 'api.' + domain
  const issuer = 'https://' + api + ':8443'
  const metadata = JSON.parse(await get(api, '/.well-known/openid-configuration', ca))
  if (metadata.issuer !== issuer || metadata.jwks_uri !== issuer + '/oauth/keys') throw new Error()
  const keys = JSON.parse(await get(api, '/oauth/keys', ca)).keys
  if (!keys?.length) throw new Error()
  for (const host of ['account.', 'mail.']) await get(host + domain, '/', ca)
  await get(api, '/v1/internal/mail/directory/recipient', ca, 404)
  const session = JSON.parse(await get('mx1.' + domain, '/jmap/session', ca))
  if (session.apiUrl !== 'https://mx1.' + domain + ':8443/jmap/' || Object.keys(session.accounts).length) throw new Error()
  compose('exec', '-T', 'mail-engine', 'curl', '-fsS', '--max-time', '5', 'http://127.0.0.1:8080/healthz/ready')
  return digest(JSON.stringify(keys))
}

export class CheckError extends Error {}

export function smtpGreeting(port) {
  return new Promise((resolve, reject) => {
    const socket = createConnection({ host: '127.0.0.1', port })
    const timer = setTimeout(() => socket.destroy(), 3000)
    let line = ''
    socket.setEncoding('latin1')
    socket.on('data', chunk => {
      line += chunk
      if (line.length > 512 || line.includes('\n')) {
        if (line.length <= 512 && /^220 [^\r\n]+\r\n$/.test(line)) resolve()
        socket.destroy()
      }
    })
    socket.once('error', reject)
    socket.once('close', () => {
      clearTimeout(timer)
      reject(new Error('SMTP listener unavailable'))
    })
  })
}

async function checkSMTP(starting) {
  if (compose('port', 'mail-smtp', '2525') !== '127.0.0.1:2525') throw new Error()
  for (let attempt = 0; ; attempt++) {
    try {
      await smtpGreeting(2525)
      return
    } catch (error) {
      if (!starting || attempt >= 5) throw error
      await delay(250)
    }
  }
}

function runningPolicies(names) {
  const ids = compose('ps', '-q', ...names).split('\n')
  if (ids.length !== names.length || ids.some(id => !/^[a-f0-9]{64}$/.test(id))) throw new Error()
  const format = '{{index .Config.Labels "com.docker.compose.service"}} {{.HostConfig.RestartPolicy.Name}} {{.State.Running}}'
  return docker('inspect', '--type', 'container', '--format', format, ...ids).split('\n')
}

export function checkRestartPolicies(services, inspect = runningPolicies) {
  const names = Object.keys(services).filter(name => name.startsWith('mail-') && services[name].restart === 'unless-stopped')
  if (!names.length) return
  const expected = new Set(names.map(name => name + ' unless-stopped true'))
  for (const line of inspect(names)) {
    if (!expected.delete(line)) throw new Error()
  }
  if (expected.size) throw new Error()
}

export async function doctor({ enroll = false, limits, names = false, starting = false } = {}) {
  let step = 'settings or keys'
  try {
    const { state: expected, config, hash, pending } = checkedInstallation()
    if (!expected && !enroll) throw new Error()
    const state = { settings: hash, project: config.name }
    step = 'mail storage'
    state.clusters = storage()
    if (expected && state.clusters.join() !== expected.clusters.join()) throw new Error()
    step = 'HTTPS routes or engine'
    if (names) await checkNames(mailDomain(config))
    state.issuer = await routes(mailDomain(config))
    if (config.services['mail-smtp']) {
      step = 'local SMTP on 127.0.0.1:2525'
      await checkSMTP(enroll || starting)
    }
    step = 'Mail restart policies'
    checkRestartPolicies(config.services)
    step = 'Mail recipient limits'
    state.recipientLimits = runningLimits()
    const policy = enroll ? limits : expected?.recipientLimits
    if (policy !== undefined && JSON.stringify(recipientLimits(policy)) !== JSON.stringify(state.recipientLimits)) throw new Error()
    step = 'issuer keys'
    if (expected && state.issuer !== expected.issuer) throw new Error()
    if (enroll && (!expected?.project || expected.pendingTLS ||
        JSON.stringify(expected.recipientLimits) !== JSON.stringify(state.recipientLimits))) {
      writeEnvFileAtomic(stateFile, JSON.stringify(state))
    }
    if (enroll && pending) unlinkSync(firstStart)
    return state
  } catch (error) {
    if (error instanceof CheckError) throw error
    throw new CheckError('Check ' + step + '.')
  }
}
