import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { cpSync, existsSync, symlinkSync, mkdirSync, mkdtempSync, readFileSync, renameSync, writeFileSync, rmdirSync, rmSync } from 'node:fs'
import { request as httpsRequest } from 'node:https'
import { createConnection } from 'node:net'
import { createInterface } from 'node:readline'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { dockerAllowFailure, mustRun, run as runProcess, waitUntil } from './selfhost-docker.mjs'
import { repositoryRoot } from './selfhost-doc.mjs'

assert.ok(process.env.SESAME_MAIL_SOURCE, 'Set SESAME_MAIL_SOURCE to a trusted Mail checkout.')
const env = { ...process.env }
for (const key of Object.keys(env)) {
  if (key.startsWith('COMPOSE_') || key.startsWith('SESAME_')) delete env[key]
}
env.SESAME_SERVER_SOURCE = repositoryRoot
env.SESAME_MAIL_SOURCE = resolve(process.env.SESAME_MAIL_SOURCE)
env.SESAME_SERVER_COMMIT = mustRun('git', ['rev-parse', 'HEAD'], { cwd: repositoryRoot }).stdout.trim()
for (const key of ['SESAME_MAIL_ENGINE_SOURCE', 'SESAME_MAIL_ENGINE_IMAGE']) {
  assert.ok(process.env[key], 'Set ' + key)
  env[key] = process.env[key]
}
const options = process.argv.slice(2)
const smtp = options.includes('--smtp-loopback')
const restart = options.includes('--auto-restart')
assert.equal(options.length, Number(smtp) + Number(restart), 'Use --smtp-loopback or --auto-restart at most once each.')
const mailOptions = options.map(option => '--mail-' + option.slice(2))
const limits = {
  SESAME_MAIL_NEW_FREE_LIMITS: '2,5',
  SESAME_MAIL_ESTABLISHED_FREE_LIMITS: '5,10',
  SESAME_MAIL_NEW_PLUS_LIMITS: '7,15',
  SESAME_MAIL_ESTABLISHED_PLUS_LIMITS: '12,30',
}
const project = `mail-test-${randomUUID()}`
const work = mkdtempSync(join(tmpdir(), 'sesame-mail-'))
const binary = join(work, 'sesame-server')
const cwd = join(work, 'installation')
const files = ['compose.yaml', 'compose.mail.yaml', 'compose.mail-accounts.yaml']
const compose = ['compose', '--project-name', project, ...files.flatMap(file => ['--file', file])]
const issuer = 'https://api.example.org:8443'
const origin = 'https://mail.example.org:8443'
const caFile = join(work, 'root.crt')
let started = false

async function checkLoopback() {
  const socket = createConnection({ host: '127.0.0.1', port: 2525 })
  const timer = setTimeout(() => socket.destroy(), 15000)
  const lines = createInterface({ input: socket, crlfDelay: Infinity })
  const replies = lines[Symbol.asyncIterator]()
  async function expect(command, code) {
    if (command) socket.write(command + '\r\n')
    for (;;) {
      const { value, done } = await replies.next()
      assert.equal(done, false)
      assert.equal(value.slice(0, 3), code)
      assert.doesNotMatch(value, /^250[ -](AUTH|STARTTLS)\b/i)
      if (value[3] === ' ') return
    }
  }
  try {
    await expect('', '220')
    await expect('EHLO sender.example.net', '250')
    await expect('MAIL FROM:<robot@partner.test>', '250')
    await expect('RCPT TO:<missing@example.org>', '550')
    await expect('RCPT TO:<outside@partner.test>', '550')
    await expect('QUIT', '221')
  } finally {
    clearTimeout(timer)
    lines.close()
    socket.destroy()
  }
}

function run(args) {
  return dockerAllowFailure([...compose, ...args], { cwd, env, timeout: 600_000 })
}

function checked(...args) {
  const result = run(args)
  assert.equal(result.status, 0, `Compose ${args[0]} failed for the Mail fixture`)
  return result.stdout
}

function request(host, path, ca, method = 'GET', requestOrigin = origin) {
  return new Promise((resolveResponse, reject) => {
    const req = httpsRequest({
      hostname: '127.0.0.1', port: 8443, servername: host, ca, path, method, agent: false,
      headers: { Host: `${host}:8443`, Origin: requestOrigin },
    }, response => {
      let body = ''
      response.setEncoding('utf8')
      response.on('data', chunk => { body += chunk })
      response.on('end', () => resolveResponse({ status: response.statusCode, headers: response.headers, body }))
      response.on('error', reject)
    })
    req.setTimeout(5000, () => req.destroy(new Error('Mail HTTPS request timed out')))
    req.on('error', reject)
    req.end()
  })
}

async function checkIssuer(ca, connected = false) {
  const api = path => request('api.example.org', path, ca)
  const discovery = await waitUntil('local OIDC discovery', async () => {
    const response = await api('/.well-known/openid-configuration')
    return response.status === 200 && response
  }, { seconds: 15 })
  assert.equal(discovery.headers['access-control-allow-origin'], origin)
  const metadata = JSON.parse(discovery.body)
  assert.equal(metadata.issuer, issuer)
  assert.equal(metadata.jwks_uri, issuer + '/oauth/keys')
  const keys = JSON.parse((await api('/oauth/keys')).body).keys
  assert.ok(keys.length > 0)
  const status = JSON.parse((await api('/v1/product/status')).body)
  assert.equal(status.registrationMode, 'invite')
  assert.equal(status.cloudSyncAvailable, false)
  assert.equal((await api('/v1/mail/mailbox')).status, 403)
  const accountOrigin = 'https://account.example.org:8443'
  const bootstrap = '/v1/account/bootstrap'
  const account = (path, method) => request('api.example.org', path, ca, method, accountOrigin)
  const anonymous = await account(bootstrap, 'GET')
  assert.equal(anonymous.status, 401)
  assert.equal(anonymous.headers['access-control-allow-origin'], accountOrigin)
  const preflight = await account(bootstrap, 'OPTIONS')
  assert.equal(preflight.status, 204)
  assert.equal(preflight.headers['access-control-allow-origin'], accountOrigin)
  for (const route of ['reauthenticate', 'reauthenticate/passkey/begin', 'reauthenticate/passkey/finish', 'password', 'password/setup', 'recovery-code']) {
    const path = '/v1/account/' + route
    const options = await account(path, 'OPTIONS')
    assert.equal(options.status, 204, path)
    assert.equal(options.headers['access-control-allow-origin'], accountOrigin)
    assert.equal((await account(path, 'POST')).status, 403, path)
    assert.equal((await account(path, 'GET')).status, 404, path)
    assert.equal((await account(path + '/extra', 'POST')).status, 404, path)
  }
  const denied = await api(bootstrap)
  assert.equal(denied.status, 403)
  assert.equal(denied.headers['access-control-allow-origin'], undefined)
  assert.equal((await account(bootstrap, 'POST')).status, 404)
  const extra = await account(bootstrap + '/extra', 'GET')
  assert.equal(extra.status, 404)
  assert.equal(extra.headers['x-request-id'], undefined)
  assert.equal((await account('/v1/account/sessions', 'GET')).status, 404)
  for (const path of ['/v1/internal/mail/directory/recipient', '/v1/admin/system/config', '/v1/sync/state', '/metrics', '/oauth/introspect']) {
    assert.equal((await api(path)).status, 404, path)
  }
  const activation = await request('api.example.org', '/v1/mail/mailbox', ca, 'POST')
  assert.equal(activation.status, connected ? 403 : 503)
  assert.equal(activation.headers['access-control-allow-origin'], origin)
  if (!connected) assert.equal(JSON.parse(activation.body).error.code, 'mail_engine_unavailable')
  const mail = await request('mail.example.org', '/', ca)
  assert.equal(mail.status, 200)
  assert.ok(mail.headers['content-security-policy'].includes('https://mx1.example.org:8443'))
  assert.equal((await request('account.example.org', '/', ca)).status, 200)
  return keys
}

function mailCommand(dir, name, ...args) {
  return runProcess(process.execPath, [join(repositoryRoot, 'scripts', 'mail-ops.mjs'), ...args], {
    cwd: dir, env: { ...env, COMPOSE_PROJECT_NAME: name }, timeout: 180_000,
  })
}

function checkRecovery() {
  const identity = join(work, 'identity')
  const recipients = join(work, 'recipients')
  const bundle = join(work, 'backup')
  const target = join(work, 'restored')
  const recovered = project + '-restored'
  const rejected = result => {
    assert.equal(result.status, 1)
    assert.equal(result.stdout, '')
    assert.equal(result.stderr.trim(), 'Mail operation failed.')
  }
  const exportMail = () => mailCommand(cwd, project, 'backup', bundle, recipients)
  assert.equal(runProcess('age-keygen', ['-o', identity]).status, 0)
  const publicKey = runProcess('age-keygen', ['-y', identity])
  assert.equal(publicKey.status, 0)
  writeFileSync(recipients, publicKey.stdout, { mode: 0o600 })
  const lock = join(cwd, '.env.mail', 'starting')
  mkdirSync(lock)
  rejected(exportMail())
  rmdirSync(lock)
  writeFileSync(join(work, 'invalid'), 'invalid', { mode: 0o600 })
  rejected(mailCommand(cwd, project, 'backup', join(work, 'partial'), join(work, 'invalid')))
  assert.ok(!existsSync(join(work, 'partial', 'settings.age')))
  assert.equal(mailCommand(cwd, project, 'doctor').status, 0)
  const result = exportMail()
  assert.equal(result.status, 0)
  const receipt = result.stdout.trim()
  assert.match(receipt, /^[a-f0-9]{64}$/)
  rejected(exportMail())
  const install = (dir, domain) => mustRun(binary, ['install', '--profile', 'caddy', '--host', 'vault.example.org',
    '--mail-domain', domain, ...mailOptions, '--version', '0.0.0-ci', '--dir', dir])
  const restore = (dir = target, name = recovered, hash = receipt, key = identity) =>
    mailCommand(dir, name, 'restore', bundle, hash, key)
  rejected(restore(cwd, project))
  const other = join(work, 'other')
  install(other, 'other.example.org')
  rejected(restore(other))
  assert.ok(!existsSync(join(other, '.env.mail')))
  install(target, 'example.org')
  rejected(restore(target, recovered, '0'.repeat(64)))
  const wrongKey = join(work, 'wrong')
  assert.equal(runProcess('age-keygen', ['-o', wrongKey]).status, 0)
  rejected(restore(target, recovered, receipt, wrongKey))
  for (const file of ['settings.age', 'accounts.age', 'messages.age']) {
    const path = join(bundle, file)
    renameSync(path, path + '.original')
    symlinkSync(path + '.original', path)
    rejected(restore())
    rmSync(path)
    writeFileSync(path, readFileSync(join(bundle, file === 'accounts.age' ? 'messages.age' : 'accounts.age')))
    rejected(restore())
    renameSync(path + '.original', path)
    assert.ok(!existsSync(join(target, '.env.mail')))
  }
  const used = join(work, 'used')
  install(used, 'example.org')
  rejected(restore(used, project))
  assert.ok(existsSync(join(used, '.env.mail', 'restoring')))
  const startup = runProcess(process.execPath, [join(repositoryRoot, 'scripts/start-mail.mjs')], {
    cwd: used, env: { ...env, COMPOSE_PROJECT_NAME: project },
  })
  assert.equal(startup.status, 1)
  assert.equal(mailCommand(cwd, project, 'doctor').status, 0)
  const clean = (...args) => dockerAllowFailure(['compose', '--project-name', recovered, ...compose.slice(3), ...args], {
    cwd: target, env, timeout: 120_000,
  })
  try {
    assert.equal(restore().status, 0)
    rejected(restore())
    const running = clean('ps', '--services', '--filter', 'status=running')
    assert.equal(running.status, 0)
    assert.deepEqual(running.stdout.trim().split('\n').sort(), ['mail-db', 'mail-engine-db'])
    const original = JSON.parse(readFileSync(join(cwd, '.env.mail', 'installation.json')))
    const restored = JSON.parse(readFileSync(join(target, '.env.mail', 'installation.json')))
    assert.equal(original.issuer, restored.issuer)
    assert.deepEqual(restored.recipientLimits, limits)
    const runtime = pathToFileURL(join(repositoryRoot, 'scripts', 'mail-runtime.mjs'))
    const resume = runProcess(process.execPath, ['--input-type=module', '-e',
      `import { locked, checkBeforeStart } from ${JSON.stringify(runtime.href)};
       const { limits } = await locked(checkBeforeStart); console.log(JSON.stringify(limits))`],
      { cwd: target, env: { ...env, COMPOSE_PROJECT_NAME: recovered } })
    assert.equal(resume.status, 0)
    assert.deepEqual(JSON.parse(resume.stdout), limits)
    assert.ok(restored.clusters.every(id => !original.clusters.includes(id)))
    const pending = clean('exec', '-T', 'mail-db', 'psql', '-XAt', '-U', 'sesame', '-d', 'sesame',
      '-c', 'SELECT count(*) FROM sesame_beta_invites WHERE revoked_at IS NULL AND uses < max_uses')
    assert.equal(pending.status, 0)
    assert.equal(pending.stdout.trim(), '0')
  } finally {
    if (existsSync(join(target, '.env.mail', 'api'))) assert.equal(clean('down', '--volumes').status, 0)
  }
}

try {
  mustRun(process.execPath, [join(repositoryRoot, 'scripts/run-go.mjs'), 'build', '-o', binary, './cmd/sesame-server'])
  mustRun(binary, ['install', '--profile', 'caddy', '--host', 'vault.example.org', '--mail-domain', 'example.org', ...mailOptions, '--version', '0.0.0-ci', '--dir', cwd])
  assert.notEqual(run(['config', '--quiet']).status, 0)
  mustRun(process.execPath, [join(repositoryRoot, 'scripts/init-mail.mjs'), cwd])
  checked('config', '--quiet')
  const { services, networks } = JSON.parse(checked('config', '--format', 'json'))
  assert.equal(services['mail-engine'].ports, undefined)
  const all = JSON.parse(checked('--profile', 'setup', 'config', '--format', 'json')).services
  const persistent = ['mail-api', 'mail-db', 'mail-engine', 'mail-engine-db', 'mail-account', 'mail-web', 'mail-router']
  if (smtp) persistent.push('mail-smtp')
  for (const name of [...persistent, 'mail-setup', 'mail-provision', 'mail-migrate']) {
    assert.equal(all[name].restart, restart && persistent.includes(name) ? 'unless-stopped' : undefined, name)
  }
  const bridge = services['mail-smtp']
  if (smtp) {
    assert.equal(bridge.ports.length, 1)
    assert.equal(bridge.ports[0].host_ip, '127.0.0.1')
    assert.equal(String(bridge.ports[0].published), '2525')
    assert.equal(bridge.ports[0].target, 2525)
    assert.equal(bridge.environment, undefined)
    assert.equal(bridge.read_only, true)
    assert.equal(bridge.user, 'node')
    assert.deepEqual(bridge.cap_drop, ['ALL'])
    assert.deepEqual(Object.keys(bridge.networks).sort(), ['mail-ingress', 'mail-transit'])
    assert.equal(networks['mail-transit'].internal, true)
    assert.equal(bridge.volumes.length, 1)
    assert.equal(bridge.volumes[0].read_only, true)
    assert.equal(bridge.volumes[0].target, '/smtp.mjs')
  } else {
    assert.equal(bridge, undefined)
    assert.equal(networks['mail-ingress'], undefined)
  }
  started = true
  if (restart) {
    const runtime = pathToFileURL(join(repositoryRoot, 'scripts', 'mail-runtime.mjs'))
    const check = () => runProcess(process.execPath, ['--input-type=module', '-e',
      `import { locked, checkBeforeStart } from ${JSON.stringify(runtime.href)}; await locked(checkBeforeStart)`],
      { cwd, env: { ...env, COMPOSE_PROJECT_NAME: project } })
    assert.equal(check().status, 0)
    checked('create', '--no-build', 'mail-db')
    checked('rm', '-f', 'mail-db')
    assert.equal(checked('ps', '-a', '-q', 'mail-db').trim(), '')
    assert.equal(check().status, 0)
    const name = JSON.parse(checked('config', '--format', 'json')).volumes['mail-database'].name
    const mark = command => mustRun('docker', ['run', '--rm', '--network=none', '--mount',
      'type=volume,source=' + name + ',target=/check,volume-nocopy', '--entrypoint', command,
      services['mail-db'].image, '/check/.occupied'], { cwd, env })
    mark('/bin/touch')
    try {
      assert.equal(check().status, 1)
    } finally {
      mark('/bin/rm')
    }
    assert.equal(check().status, 0)
  }
  const up = ['up', '--detach', '--wait', '--wait-timeout', '90', 'mail-router']
  checked(...up)
  checked('cp', 'mail-router:/data/caddy/pki/authorities/local/root.crt', caFile)
  const ca = readFileSync(caFile)
  const keys = await checkIssuer(ca)
  const operator = ['exec', '-T', 'mail-api', '/sesame-mailctl']
  const issued = checked(...operator, 'invite').trim().split('\n')
  assert.equal(issued.length, 2)
  const [reference, link] = issued
  assert.ok(/^[a-f0-9]{64}$/.test(reference))
  assert.ok(link.startsWith('https://account.example.org:8443/register?invite='))
  assert.ok(checked(...operator, 'pending').startsWith(reference + '\t'))
  const missing = run(['run', '--rm', '--no-deps', '-T', '-e', 'SESAME_OIDC_SIGNING_KEY=', 'mail-api'])
  assert.equal(missing.status, 1)
  assert.ok(missing.stderr.includes('SESAME_OIDC_SIGNING_KEY'))
  const setup = join(repositoryRoot, 'scripts', 'start-mail.mjs')
  const launch = (overrides = {}) => {
    const result = runProcess(process.execPath, [setup], { cwd, env: { ...env, ...overrides, COMPOSE_PROJECT_NAME: project }, timeout: 600_000 })
    return result.status
  }
  const lock = join(cwd, '.env.mail', 'starting')
  mkdirSync(lock)
  assert.equal(launch(), 1)
  rmdirSync(lock)
  const secretFile = join(cwd, '.env.mail', 'provision')
  renameSync(secretFile, secretFile + '.away')
  try {
    assert.equal(launch(), 1)
  } finally {
    renameSync(secretFile + '.away', secretFile)
  }
  assert.equal(checked('ps', '-q', 'mail-engine').trim(), '')
  if (restart) {
    const target = join(cwd, '.env.mail', 'root.crt')
    mkdirSync(target)
    try {
      assert.equal(launch(), 1)
      assert.equal(checked('--profile', 'setup', 'ps', '-q').trim(), '')
      assert.equal(mailCommand(cwd, project + '-other', 'disable').status, 1)
      assert.equal(mailCommand(cwd, project, 'disable').status, 0)
      assert.equal(mailCommand(cwd, project, 'doctor').status, 1)
    } finally {
      rmdirSync(target)
    }
  }
  assert.equal(launch(limits), 0)
  const checkLimits = () => {
    const id = checked('ps', '-q', 'mail-api').trim()
    const result = runProcess('docker', ['inspect', '--format', '{{json .Config.Env}}', id])
    assert.equal(result.status, 0)
    const variables = JSON.parse(result.stdout)
    for (const [key, pair] of Object.entries(limits)) assert.ok(variables.includes(key + '=' + pair), key)
  }
  checkLimits()
  assert.ok(!existsSync(join(cwd, '.env.mail', 'first-start.json')))
  const checkEngine = async () => {
    if (smtp) await checkLoopback()
    const routes = checked('exec', '-T', 'mail-engine', 'cat', '/proc/net/route').trim().split('\n').slice(1)
    assert.ok(routes.length > 0 && routes.every(line => line.split(/\s+/)[1] !== '00000000'))
    const mx = path => request('mx1.example.org', path, ca)
    const session = await mx('/jmap/session')
    assert.equal(session.status, 200)
    assert.deepEqual(JSON.parse(session.body).accounts, {})
    assert.equal(JSON.parse(session.body).apiUrl, 'https://mx1.example.org:8443/jmap/')
    assert.equal((await request('mx1.example.org', '/jmap/', ca, 'POST')).status, 401)
    for (const path of ['/', '/healthz/ready', '/api', '/v1/internal/mail/mta-hook', '/metrics', '/admin']) {
      assert.equal((await mx(path)).status, 404)
    }
    assert.equal(checked('--profile', 'setup', 'ps', '--all', '-q', 'mail-setup', 'mail-provision').trim(), '')
    assert.deepEqual(await checkIssuer(ca, true), keys)
  }
  const doctor = () => mailCommand(cwd, project, 'doctor')
  const disable = () => mailCommand(cwd, project, 'disable')
  mkdirSync(lock)
  assert.equal(disable().status, 1)
  rmdirSync(lock)
  assert.match(mailCommand(cwd, project + '-other', 'disable').stderr, /Compose project name/)
  const duplicate = join(work, 'duplicate')
  cpSync(cwd, duplicate, { recursive: true })
  assert.match(mailCommand(duplicate, project, 'disable').stderr, /another installation/)
  assert.equal(doctor().status, 0)
  if (smtp) {
    await checkLoopback()
    const id = checked('ps', '-q', 'mail-smtp').trim()
    checked('stop', 'mail-smtp')
    assert.equal(mustRun('docker', ['inspect', '--format', '{{.State.ExitCode}}', id]).stdout.trim(), '0')
    assert.match(doctor().stderr, /Check local SMTP/)
    assert.equal(launch(), 0)
  }
  if (restart) {
    const id = checked('ps', '-q', 'mail-engine').trim()
    const inspect = () => mustRun('docker', ['inspect', '--format', '{{.RestartCount}}', id]).stdout.trim()
    const before = Number(inspect())
    mustRun('docker', ['update', '--restart=no', id])
    assert.match(doctor().stderr, /Check Mail restart policies/)
    mustRun('docker', ['update', '--restart=unless-stopped', id])
    assert.equal(doctor().status, 0)
    checked('exec', '-T', 'mail-engine', 'sh', '-c', 'kill -TERM 1')
    await waitUntil('automatic Mail engine restart', () => Number(inspect()) > before && doctor().status === 0)
    assert.equal(checked('ps', '-q', 'mail-engine').trim(), id)
    await checkEngine()
    console.log('The engine recovered on its own and the doctor detected a missing restart policy.')
  }
  checkLimits()
  const statePath = join(cwd, '.env.mail', 'installation.json')
  const working = readFileSync(statePath, 'utf8')
  assert.equal(launch({ SESAME_MAIL_NEW_FREE_LIMITS: '9,2' }), 1)
  assert.equal(readFileSync(statePath, 'utf8'), working)
  assert.equal(doctor().status, 0)
  checkLimits()
  const changed = { ...limits, SESAME_MAIL_NEW_FREE_LIMITS: '1,4' }
  writeFileSync(statePath, JSON.stringify({ ...JSON.parse(working), recipientLimits: changed }))
  try {
    assert.match(doctor().stderr, /Check Mail recipient limits/)
  } finally {
    writeFileSync(statePath, working)
  }
  checkRecovery()
  await checkEngine()
  assert.equal(doctor().status, 0)
  const base = join(cwd, 'compose.yaml')
  const template = readFileSync(base)
  writeFileSync(base, Buffer.concat([template, Buffer.from('\n')]))
  try {
    assert.equal(doctor().status, 1)
    assert.equal(disable().status, 1)
    assert.equal(launch(), 1)
  } finally {
    writeFileSync(base, template)
  }
  const settings = join(cwd, '.env.mail', 'api')
  const original = readFileSync(settings, 'utf8')
  writeFileSync(settings, original.replace(/SESAME_OIDC_SIGNING_KEY=.+/, 'SESAME_OIDC_SIGNING_KEY=stale'))
  try {
    assert.equal(doctor().status, 1)
    assert.equal(disable().status, 1)
    assert.equal(launch(), 1)
  } finally {
    writeFileSync(settings, original)
  }
  checked('stop', 'mail-router')
  assert.equal(doctor().status, 1)
  const volumes = () => mustRun('docker', ['volume', 'ls', '-q', '--filter', 'label=com.docker.compose.project=' + project],
    { cwd, env }).stdout.trim().split('\n').sort()
  const before = volumes()
  assert.ok(before.length >= 5)
  assert.equal(disable().status, 0)
  assert.equal(checked('--profile', 'setup', 'ps', '-a', '-q').trim(), '')
  assert.equal(disable().status, 0)
  assert.deepEqual(volumes(), before)
  assert.equal(doctor().status, 1)
  assert.equal(launch(), 0)
  checkLimits()
  assert.deepEqual(volumes(), before)
  await checkEngine()
  checked('stop', 'mail-engine')
  await checkIssuer(ca)
  assert.ok(checked(...operator, 'pending').startsWith(reference + '\t'))
  checked(...operator, 'revoke', reference)
  assert.equal(run([...operator, 'revoke', reference]).status, 1)
  assert.ok(!checked(...operator, 'pending').trim())
  assert.equal(run([...operator, 'sign-out', 'unknown']).status, 1)
  assert.equal(checked('ps', '-q', 'sesame').trim(), '')
  const engineQuery = sql => checked('exec', '-T', 'mail-engine-db', 'psql', '-XAt', '-U', 'sesamemail', '-d', 'sesamemail', '-c', sql)
  engineQuery('ALTER TABLE t RENAME TO missing_blobs')
  try {
    assert.equal(launch(), 1)
    assert.match(doctor().stderr, /Check mail storage/)
  } finally {
    engineQuery('ALTER TABLE missing_blobs RENAME TO t')
  }
  checked('stop', 'mail-engine-db')
  assert.equal(doctor().status, 1)
  console.log('Mail HTTPS, disable, restart, private routes, key checks, encrypted recovery and local invitations passed.')
} finally {
  if (started) checked('--profile', 'setup', 'down', '--volumes', '--rmi', 'local')
  rmSync(work, { recursive: true, force: true })
}
