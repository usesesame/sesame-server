import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkNames } from './mail-runtime.mjs'

const local = { address: '127.0.0.1', family: 4 }

test('Mail checks every browser host using all system resolver answers', async () => {
  const names = []
  await checkNames('example.org', async (name, options) => {
    assert.equal(options.all, true)
    names.push(name)
    return [local]
  })
  assert.deepEqual(names.sort(), ['account.example.org', 'api.example.org', 'mail.example.org', 'mx1.example.org'])
})

for (const [problem, answers] of [
  ['missing', []],
  ['unresolved', null],
  ['mixed', [local, { address: '192.0.2.1', family: 4 }]],
  ['outside', [{ address: '192.0.2.1', family: 4 }]],
  ['IPv6 only', [{ address: '::1', family: 6 }]],
]) {
  test('Mail rejects ' + problem + ' name resolution', async () => {
    await assert.rejects(checkNames('example.org', async name => {
      if (name !== 'account.example.org') return [local]
      if (!answers) throw new Error('private resolver details')
      return answers
    }), { message: 'Point account.example.org to 127.0.0.1.' })
  })
}

test('Mail setup requires one HTTP listener and the two local preview routes', async () => {
  const { checkDelivery } = await import('./provision-mail.mjs')
  const listener = { name: 'http', protocol: 'http', bind: { '[::]:8080': true } }
  const localRoute = { '@type': 'Local', name: 'local' }
  const relay = { '@type': 'Relay', name: 'mx', host: '127.0.0.1', port: 1 }
  const routes = [localRoute, relay]
  checkDelivery([listener], routes)
  for (const listeners of [[], [listener, { name: 'smtp' }], [{ ...listener, protocol: 'smtp' }],
    [{ ...listener, bind: { '[::]:8080': true, '[::]:25': true } }]]) {
    assert.throws(() => checkDelivery(listeners, routes))
  }
  for (const invalid of [[localRoute], [...routes, { name: 'unwanted' }], [relay, relay],
    [localRoute, { ...relay, '@type': 'Mx' }], [localRoute, { ...relay, port: 587 }],
    [localRoute, { ...relay, host: 'outside.invalid' }]]) {
    assert.throws(() => checkDelivery([listener], invalid))
  }
})

test('a partial certificate copy keeps the prior root and allows another start', async t => {
  const { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } = await import('node:fs')
  const { tmpdir } = await import('node:os')
  const { join } = await import('node:path')
  const { spawnSync } = await import('node:child_process')
  const { digest, settingsFiles } = await import('./mail-runtime.mjs')
  const cwd = mkdtempSync(join(tmpdir(), 'mail-start-'))
  t.after(() => rmSync(cwd, { recursive: true }))
  const dir = join(cwd, '.env.mail')
  mkdirSync(dir, { mode: 0o700 })
  for (const file of settingsFiles) writeFileSync(join(dir, file), 'fixture', { mode: 0o600 })
  writeFileSync(join(dir, 'root.crt'), 'prior')
  const files = ['compose.yaml', 'compose.mail.yaml', 'compose.mail-accounts.yaml'].map(path => {
    writeFileSync(join(cwd, path), path)
    return { path, sha256: digest(path) }
  })
  writeFileSync(join(cwd, 'plan.json'), JSON.stringify({ files }))
  writeFileSync(join(cwd, 'docker'), `#!/bin/sh
case "$*" in
  *"--profile setup config --format json") echo '{"services":{"sesame":{},"mail-api":{},"mail-db":{},"mail-engine-db":{}}}' ;;
  *"config --format json") printf '{"name":"example","services":{"mail-api":{"environment":{"SESAME_MAIL_NEW_FREE_LIMITS":"%s"}},"mail-db":{"image":"postgres"}},"volumes":{"mail-database":{"name":"accounts"},"mail-messages":{"name":"messages"},"mail-tls":{"name":"tls"}}}' "$SESAME_MAIL_NEW_FREE_LIMITS" ;;
  "volume ls -q")
    if [ -e orphan ]; then echo accounts; fi
    if [ -e installed ]; then echo messages; fi
    if [ -e tls ]; then echo tls; fi
    ;;
  "volume inspect accounts") read -r volume < metadata; echo "$volume" ;;
  *" exec -T mail-db "*"system_identifier"*) echo 101 ;;
  *" exec -T mail-engine-db "*"system_identifier"*) echo 102 ;;
  *" up "*) echo "$*" >> starts ;;
  *"--profile setup rm "*) echo "$*" >> removals ;;
  "ps -aq --filter volume=accounts") if [ -e busy ]; then echo container; fi ;;
  "run --rm --pull=never --network=none --read-only --cap-drop=ALL --mount type=volume,source=accounts,target=/check,readonly,volume-nocopy --entrypoint /bin/sh postgres -c "*)
    [ ! -e occupied ] || exit 1 ;;
  "run "*) exit 1 ;;
  *"--profile setup stop "*) echo "$*" >> stops ;;
  *" cp "*) for dest do :; done; echo partial > "$dest"; echo "$SESAME_MAIL_NEW_FREE_LIMITS" > selected; echo attempted >> attempts; exit 1 ;;
esac
`, { mode: 0o700 })
  const operation = name => spawnSync(process.execPath, [import.meta.dirname + '/mail-ops.mjs', name], {
    cwd, env: { PATH: cwd }, encoding: 'utf8',
  })
  const stops = join(cwd, 'stops')
  assert.equal(operation('disable').status, 1)
  assert.equal(existsSync(stops), false)
  const launch = (limits = '') => spawnSync(process.execPath, [import.meta.dirname + '/start-mail.mjs'], {
    cwd, env: { PATH: cwd, SESAME_MAIL_NEW_FREE_LIMITS: limits }, encoding: 'utf8',
  })
  const { pathToFileURL } = await import('node:url')
  const runtime = pathToFileURL(join(import.meta.dirname, 'mail-runtime.mjs'))
  const check = () => spawnSync(process.execPath, ['--input-type=module', '-e',
    `import { checkBeforeStart, locked } from ${JSON.stringify(runtime.href)}; await locked(checkBeforeStart)`], {
    cwd, env: { PATH: cwd }, encoding: 'utf8',
  })
  const labels = { 'com.docker.compose.project': 'example', 'com.docker.compose.volume': 'mail-database' }
  const metadata = change => writeFileSync(join(cwd, 'metadata'),
    JSON.stringify([{ Name: 'accounts', Driver: 'local', Labels: labels, ...change }]) + '\n')
  const orphan = join(cwd, 'orphan')
  const state = join(dir, 'installation.json')
  const starts = join(cwd, 'starts')
  metadata()
  writeFileSync(orphan, '')
  assert.match(launch().stderr, /already has Mail data/)
  assert.equal(existsSync(starts), false)
  assert.equal(existsSync(join(dir, 'first-start.json')), false)
  rmSync(orphan)
  for (let count = 1; count <= 2; count++) {
    const run = launch(count === 1 ? '3,7' : '')
    assert.equal(run.status, 1)
    assert.match(run.stderr, /starting the local account services/)
    assert.equal(readFileSync(join(cwd, 'attempts'), 'utf8'), 'attempted\n'.repeat(count))
    const recreated = readFileSync(starts, 'utf8').split('\n').filter(command => / up .*--force-recreate.* mail-router$/.test(command))
    assert.equal(recreated.length, count, 'every start must load the current proxy rules')
    assert.equal(readFileSync(join(cwd, 'selected'), 'utf8').trim(), '3,7')
    assert.equal(readFileSync(join(dir, 'root.crt'), 'utf8'), 'prior')
    assert.equal(existsSync(join(dir, 'starting')), false)
    assert.deepEqual(readdirSync(dir).sort(), [...settingsFiles, 'root.crt', 'first-start.json'].sort())
    assert.equal(operation('doctor').status, 1)
    assert.equal(readFileSync(stops, 'utf8').trim().split('\n').length, count * 2 - 1)
    assert.equal(operation('disable').status, 0)
    const calls = readFileSync(stops, 'utf8').trim().split('\n')
    assert.equal(calls.length, count * 2)
    assert.ok(calls.every(command => command.endsWith(' stop mail-api mail-db mail-engine-db')))
    const marker = join(dir, 'first-start.json')
    const original = JSON.parse(readFileSync(marker))
    for (const change of [{ settings: 'different' }, { project: 'other' }, { directory: '/other' }]) {
      writeFileSync(marker, JSON.stringify({ ...original, ...change }))
      assert.equal(operation('disable').status, 1)
    }
    writeFileSync(marker, JSON.stringify(original))
    if (count === 1) writeFileSync(orphan, '')
    assert.equal(readFileSync(stops, 'utf8').trim().split('\n').length, calls.length)
  }

  const original = JSON.parse(readFileSync(join(dir, 'first-start.json')))
  const calls = readFileSync(stops, 'utf8')
  const started = readFileSync(starts, 'utf8')
  for (const change of [
    { Name: 'other' }, { Driver: 'other' }, { Options: { type: 'nfs' } }, { Labels: null },
    { Labels: { ...labels, 'com.docker.compose.project': 'other' } },
    { Labels: { ...labels, 'com.docker.compose.volume': 'mail-messages' } },
  ]) {
    metadata(change)
    assert.equal(check().status, 1)
  }
  metadata()
  for (const blocked of ['occupied', 'busy']) {
    writeFileSync(join(cwd, blocked), '')
    assert.equal(check().status, 1)
    rmSync(join(cwd, blocked))
  }
  assert.equal(check().status, 0)
  assert.equal(readFileSync(join(cwd, 'attempts'), 'utf8'), 'attempted\n'.repeat(2))
  writeFileSync(join(cwd, 'installed'), '')
  writeFileSync(join(cwd, 'tls'), '')
  const reject = () => {
    assert.equal(operation('disable').status, 1)
    assert.equal(check().status, 1)
    assert.equal(readFileSync(starts, 'utf8'), started)
    assert.equal(readFileSync(stops, 'utf8'), calls)
    assert.equal(existsSync(join(cwd, 'removals')), false)
    rmSync(state)
  }
  symlinkSync('missing.json', state)
  reject()
  const legacy = { settings: original.settings, clusters: ['101', '102'], issuer: digest('issuer') }
  const enrolled = { ...legacy, project: original.project }
  const save = value => writeFileSync(state, JSON.stringify(value), { mode: 0o600 })
  for (const invalid of [null, 0, false, '', [], {}, { project: original.project, settings: original.settings },
    ...[{ clusters: ['101'] }, { clusters: ['101', '101'] }, { clusters: ['a', '102'] }, { issuer: 'invalid' },
      { project: '' }, { pendingTLS: 'yes' }].map(change => ({ ...enrolled, ...change }))]) {
    save(invalid)
    reject()
  }
  writeFileSync(state, '{', { mode: 0o600 })
  reject()
  save(legacy)
  assert.equal(check().status, 0)
  assert.equal(operation('disable').status, 1)
  save({ ...enrolled, recipientLimits: { SESAME_MAIL_NEW_FREE_LIMITS: '1,4' } })
  const working = readFileSync(state, 'utf8')
  for (const [requested, expected] of [['3,7', '3,7'], ['', '1,4']]) {
    rmSync(join(cwd, 'selected'))
    const run = launch(requested)
    assert.equal(run.status, 1)
    assert.match(run.stderr, /starting the local account services/)
    assert.equal(readFileSync(join(cwd, 'selected'), 'utf8').trim(), expected)
    assert.equal(readFileSync(state, 'utf8'), working)
    assert.equal(readFileSync(join(dir, 'root.crt'), 'utf8'), 'prior')
  }
  rmSync(join(cwd, 'tls'))
  save(enrolled)
  assert.equal(check().status, 1)
  save({ ...enrolled, pendingTLS: true })
  assert.equal(check().status, 0)
})

test('the local SMTP option accepts only the receive listener with no outbound route', async () => {
  const { checkDelivery } = await import('./provision-mail.mjs')
  const http = { name: 'http', protocol: 'http', bind: { '[::]:8080': true } }
  const smtp = { name: 'smtp', protocol: 'smtp', bind: { '[::]:25': true }, useTls: false, implicitTls: false }
  const routes = [{ '@type': 'Local', name: 'local' }, { '@type': 'Relay', name: 'mx', host: '127.0.0.1', port: 1 }]
  checkDelivery([smtp, http], routes, true)
  assert.throws(() => checkDelivery([http, smtp], routes))
  assert.throws(() => checkDelivery([http], routes, true))
  assert.throws(() => checkDelivery([http, smtp, smtp], routes, true))
  for (const patch of [{ name: 'submission' }, { protocol: 'http' }, { bind: { '[::]:587': true } },
    { bind: { '[::]:25': true, '[::]:465': true } }, { implicitTls: true }, { useTls: true }]) {
    assert.throws(() => checkDelivery([http, { ...smtp, ...patch }], routes, true))
  }
  assert.throws(() => checkDelivery([http, smtp], [routes[0], { ...routes[1], port: 25 }], true))
})

test('the SMTP bridge relays only to its fixed upstream and closes failed or idle connections', async t => {
  const { createServer, createConnection } = await import('node:net')
  const { once } = await import('node:events')
  const { smtpBridge } = await import('./mail-smtp.mjs')
  async function listen(server) {
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
    t.after(() => server.close())
    return { port: server.address().port, host: '127.0.0.1' }
  }
  const fixture = createServer(socket => {
    socket.write('220 fixture\r\n')
    socket.once('data', data => socket.end('250 ' + data))
  })
  const address = await listen(smtpBridge(await listen(fixture), 300))
  const send = async (command = '') => {
    const client = createConnection(address)
    if (command) client.write(command)
    let reply = ''
    for await (const bytes of client) reply += bytes
    return reply
  }
  assert.equal(await send('Hello\r\n'), '220 fixture\r\n250 Hello\r\n')
  assert.equal(await send(), '220 fixture\r\n')
  await new Promise(resolve => fixture.close(resolve))
  assert.equal(await send(), '')
})

test('the Mail doctor requires a complete SMTP greeting', async t => {
  const { createServer } = await import('node:net')
  const { once } = await import('node:events')
  const { smtpGreeting } = await import('./mail-runtime.mjs')
  for (const [parts, valid] of [
    [['22', '0 mx.example.org ready\r\n'], true],
    [['421 Service unavailable\r\n'], false],
    [['220 partial'], false],
    [['220 ' + 'x'.repeat(512) + '\r\n'], false],
  ]) {
    const server = createServer(socket => {
      socket.write(parts[0])
      socket.end(parts[1])
    })
    server.listen(0, '127.0.0.1')
    await once(server, 'listening')
    t.after(() => server.close())
    const probe = smtpGreeting(server.address().port)
    if (valid) await probe
    else await assert.rejects(probe)
  }
})

test('Mail checks the restart policy on the running services it enrolled', async () => {
  const { checkRestartPolicies } = await import('./mail-runtime.mjs')
  const services = {
    'mail-api': { restart: 'unless-stopped' },
    'mail-engine': { restart: 'unless-stopped' },
    'mail-migrate': {},
    sesame: { restart: 'unless-stopped' },
  }
  const api = 'mail-api unless-stopped true'
  const engine = 'mail-engine unless-stopped true'
  checkRestartPolicies(services, names => {
    assert.deepEqual(names.sort(), ['mail-api', 'mail-engine'])
    return [engine, api]
  })
  checkRestartPolicies({ 'mail-api': {}, sesame: services.sesame }, () => assert.fail('no opt-in'))
  for (const result of [[], [api], [api, api], [engine, api, api], [api, 'mail-engine no true'],
    [api, 'mail-engine unless-stopped false'], [api, 'mail-other unless-stopped true']]) {
    assert.throws(() => checkRestartPolicies(services, () => result))
  }
})

test('SMTP shutdown finishes active mail, refuses new senders and drops stalled connections', { timeout: 14_000 }, async t => {
  const { createServer, createConnection } = await import('node:net')
  const { once } = await import('node:events')
  const { smtpBridge } = await import('./mail-smtp.mjs')
  const fixture = createServer(socket => {
    socket.write('220 fixture\r\n')
    socket.once('data', () => socket.end('250 accepted\r\n'))
  })
  fixture.listen(0, '127.0.0.1')
  await once(fixture, 'listening')
  t.after(() => fixture.close())
  const bridge = smtpBridge({ host: '127.0.0.1', port: fixture.address().port }, 120_000)
  bridge.listen(0, '127.0.0.1')
  await once(bridge, 'listening')
  t.after(() => bridge.close())
  const bridgePort = bridge.address().port
  const connect = () => createConnection(bridgePort, '127.0.0.1')
  const active = connect()
  const idle = connect()
  t.after(() => { active.destroy(); idle.destroy() })
  const greetings = await Promise.all([once(active, 'data'), once(idle, 'data')])
  for (const [greeting] of greetings) assert.equal(greeting.toString(), '220 fixture\r\n')
  assert.equal(typeof bridge.drain, 'function')
  const started = performance.now()
  const closed = once(bridge, 'close')
  const stalled = once(idle, 'close')
  const replies = []
  idle.on('data', data => replies.push(data))
  bridge.drain()
  const repeated = setTimeout(() => bridge.drain(), 3000)
  t.after(() => clearTimeout(repeated))
  const refused = connect()
  await assert.rejects(once(refused, 'connect'), { code: 'ECONNREFUSED' })
  const reply = once(active, 'data')
  active.write('done\r\n')
  assert.equal((await reply)[0].toString(), '250 accepted\r\n')
  await closed
  const elapsed = performance.now() - started
  assert.ok(elapsed >= 7500 && elapsed < 10_000, 'the default drain must finish inside the Docker stop window')
  await stalled
  assert.deepEqual(replies, [])
})

test('Mail setup identifies the failed step without exposing registry errors', async t => {
  const { copyFileSync, mkdtempSync, rmSync, writeFileSync } = await import('node:fs')
  const { tmpdir } = await import('node:os')
  const { join } = await import('node:path')
  const { spawnSync } = await import('node:child_process')
  const cwd = mkdtempSync(join(tmpdir(), 'mail-provision-'))
  t.after(() => rmSync(cwd, { recursive: true }))
  copyFileSync(new URL('./provision-mail.mjs', import.meta.url), join(cwd, 'provision-mail.mjs'))
  function run(failure, step, expected = []) {
    const result = spawnSync(process.execPath, ['provision-mail.mjs'], {
      cwd, env: { FAILURE: failure }, encoding: 'utf8', timeout: 5000,
    })
    assert.equal(result.status, step ? 1 : 0, failure)
    assert.equal(result.stderr, step ? 'Mail setup failed while ' + step + '.\n' : '', failure)
    assert.equal(result.stdout, expected.map(name => name + '\n').join(''), failure)
  }
  await t.test('missing', () => run('missing', 'reading the settings'))
  writeFileSync(join(cwd, 'provision.mjs'), `
    const failure = process.env.FAILURE
    const http = { name: 'http', protocol: 'http', bind: { '[::]:8080': true } }
    const routes = [{ name: 'local', '@type': 'Local' },
      { name: 'mx', '@type': 'Relay', host: '127.0.0.1', port: 1 }]
    export function readSettings() {
      return { settings: {}, problems: failure === 'invalid' ? ['private input'] : [] }
    }
    export function desiredObjects() {
      return { domains: [{}], hook: {}, listeners: [http], routes }
    }
    let calls = 0
    function call(name) {
      console.log(name)
      if (++calls === Number(failure)) throw new Error('private response', { cause: { code: 'private code' } })
    }
    export class RegistryClient {
      async connect() { call('session') }
      async updateSingleton(type) { call(type) }
      async upsert(type) { call(type) }
      async set(type) { call('set ' + type) }
      async all(type) {
        call('get ' + type)
        if (type === 'NetworkListener') return [http]
        if (type === 'MtaRoute') return failure === 'unsafe' ? [] : routes
        if (type === 'Application') return [{ id: 'example', enable: true }]
        return []
      }
    }
  `)
  await t.test('invalid', () => run('invalid', 'reading the settings'))
  const operations = [
    ['session', 'connecting to the engine'],
    ['SpamSettings', 'setting the spam filter'],
    ['Domain', 'setting the mail domain'],
    ['SystemSettings', 'setting the mail domain'],
    ['Directory', 'configuring sign-in'],
    ['Authentication', 'configuring sign-in'],
    ['MtaHook', 'setting up delivery checks'],
    ['get MtaHook', 'setting up delivery checks'],
    ['Http', 'configuring HTTP'],
    ['Tracer', 'configuring logs'],
    ['NetworkListener', 'configuring the listeners'],
    ['get NetworkListener', 'configuring the listeners'],
    ['get MtaRoute', 'configuring the routes'],
    ['MtaRoute', 'configuring the routes'],
    ['get MtaRoute', 'configuring the routes'],
    ['MtaRoute', 'configuring the routes'],
    ['get NetworkListener', 'checking the listeners and routes'],
    ['get MtaRoute', 'checking the listeners and routes'],
    ['Asn', 'configuring network lookups'],
    ['Asn', 'configuring network lookups'],
    ['get Application', 'disabling engine applications'],
    ['set Application', 'disabling engine applications'],
  ]
  const calls = operations.map(([name]) => name)
  for (const [index, [name, step]] of operations.entries()) {
    const number = index + 1
    await t.test(number + ' ' + name, () => run(String(number), step, calls.slice(0, number)))
  }
  await t.test('unsafe', () => run('unsafe', 'checking the listeners and routes', calls.slice(0, calls.indexOf('Asn'))))
  await t.test('success', () => run('success', '', calls))
})

test('Mail recipient limits survive a clean shell and accept changes to one tier', async () => {
  const { recipientLimits } = await import('./mail-runtime.mjs')
  const saved = {
    SESAME_MAIL_NEW_FREE_LIMITS: '2,5',
    SESAME_MAIL_ESTABLISHED_FREE_LIMITS: '5,10',
    SESAME_MAIL_NEW_PLUS_LIMITS: '7,15',
    SESAME_MAIL_ESTABLISHED_PLUS_LIMITS: '12,30',
  }
  assert.deepEqual(recipientLimits(undefined, { SESAME_MAIL_NEW_FREE_LIMITS: '' }), {})
  assert.deepEqual(recipientLimits(undefined, { ...saved, UNRELATED: 'other' }), saved)
  assert.deepEqual(recipientLimits(saved, { SESAME_MAIL_NEW_FREE_LIMITS: '' }), saved)
  const changed = { SESAME_MAIL_NEW_PLUS_LIMITS: '8,16' }
  assert.deepEqual(recipientLimits(saved, changed), { ...saved, ...changed })
  assert.equal(saved.SESAME_MAIL_NEW_PLUS_LIMITS, '7,15')
})

test('Mail accepts only named recipient limits from an installation record', async () => {
  const { recipientLimits } = await import('./mail-runtime.mjs')
  const error = { message: 'Check the Mail recipient limits.' }
  for (const bad of [null, [], false, '', { PATH: '1,2' }, { SESAME_MAIL_BAD_LIMITS: '3,9' },
    JSON.parse('{"__proto__":"1,2"}')]) {
    assert.throws(() => recipientLimits(bad, {}), error)
  }
  for (const pair of ['', null, 2, ['1,3'], '3,2', '1,2147483648', '0,5', '2,4\nOTHER=1', '1,2,3']) {
    const bad = { SESAME_MAIL_NEW_FREE_LIMITS: pair }
    assert.throws(() => recipientLimits(bad, {}), error)
    if (pair !== '') assert.throws(() => recipientLimits({}, bad), error)
  }
})

test('a failed settings write leaves Mail ready for another initialization', async t => {
  const { mkdtempSync, readdirSync, rmSync, writeFileSync } = await import('node:fs')
  const { tmpdir } = await import('node:os')
  const { join } = await import('node:path')
  const { spawnSync } = await import('node:child_process')
  const dir = mkdtempSync(join(tmpdir(), 'mail-init-'))
  t.after(() => rmSync(dir, { recursive: true }))
  for (const file of ['plan.json', 'compose.mail.yaml', 'compose.mail-accounts.yaml']) writeFileSync(join(dir, file), 'fixture')
  const fault = join(dir, 'fault.mjs')
  writeFileSync(fault, `import fs from 'node:fs'
import { syncBuiltinESMExports } from 'node:module'
import { basename } from 'node:path'
const rename = fs.renameSync
fs.renameSync = (src, dst) => {
  if (basename(dst) === 'database') throw new Error('simulated interruption')
  return rename(src, dst)
}
syncBuiltinESMExports()`)
  const before = readdirSync(dir)
  const init = ['scripts/init-mail.mjs', dir]
  assert.equal(spawnSync(process.execPath, ['--import', fault, ...init]).status, 1)
  assert.deepEqual(readdirSync(dir), before)
  assert.equal(spawnSync(process.execPath, init).status, 0)
  assert.equal(spawnSync(process.execPath, init).status, 1)
})

function enginePasses(caddyfile) {
  const site = caddyfile.split(/^(?=\S.*\{$)/m).find(block => /^https:\/\/api\.\S+:9443 \{$/m.test(block))
  assert.ok(site, 'Caddyfile.mail has no listener for the engine')
  assert.match(site, /\n {2}respond 404\n\}\s*$/, 'the listener must answer everything else with 404')
  const matchers = new Map()
  for (const [, name, line] of site.matchAll(/^ {2}@(\w+) (path .+)$/gm)) matchers.set(name, [line])
  for (const [, name, body] of site.matchAll(/^ {2}@(\w+) \{\n([\s\S]*?)^ {2}\}$/gm)) {
    matchers.set(name, body.trim().split('\n').map(line => line.trim()))
  }
  const proxied = [...site.matchAll(/^ {2}handle @(\w+) \{\n {4}reverse_proxy mail-api:8787\n {2}\}$/gm)].map(match => match[1])
  assert.deepEqual(proxied, [...matchers.keys()], 'every rule must reach the API')
  assert.equal(site.match(/reverse_proxy/g).length, proxied.length, 'only the named rules may reach the API')
  const holds = (line, method, path) => {
    const [kind, ...values] = line.split(' ')
    if (kind === 'method') return values.includes(method)
    if (kind === 'path') return values.some(value => value.endsWith('/*') ? path.startsWith(value.slice(0, -1)) : value === path)
    if (kind === 'path_regexp') return new RegExp(values[0]).test(path)
    throw new Error('Unknown rule ' + kind)
  }
  return (method, path) => proxied.some(name => matchers.get(name).every(line => holds(line, method, path)))
}

test('the engine listener passes every route the engine calls and nothing else', async () => {
  const { readFileSync } = await import('node:fs')
  const { join } = await import('node:path')
  const { repositoryRoot } = await import('./selfhost-doc.mjs')
  const read = (...parts) => readFileSync(join(repositoryRoot, ...parts), 'utf8')
  const notCalledByEngine = ['POST /v1/internal/mail/feedback', 'POST /v1/internal/mail/health']
  const routes = [...read('internal', 'httpapi', 'maildir_routes.go').matchAll(/mailInternal, "([A-Z]+ \/v1\/internal\/mail\/[^"]+)"/g)].map(match => match[1])
  assert.deepEqual(routes.filter(route => !notCalledByEngine.includes(route)).sort(), [
    'DELETE /v1/internal/mail/deletions/{deletionID}',
    'GET /v1/internal/mail/deletions',
    'GET /v1/internal/mail/directory/recipient',
    'GET /v1/internal/mail/directory/subject/{subject}',
    'POST /v1/internal/mail/deletions/leftovers',
    'POST /v1/internal/mail/directory/app-password/verify',
    'POST /v1/internal/mail/mta-hook',
  ])
  const passes = enginePasses(read('deploy', 'selfhost', 'Caddyfile.mail'))
  for (const route of routes) {
    const [method, path] = route.replace(/\{\w+\}/, 'mdel_0123456789abcdef').split(' ')
    assert.equal(passes(method, path), !notCalledByEngine.includes(route), route)
  }
  for (const [method, path] of [
    ['DELETE', '/v1/internal/mail/deletions'],
    ['POST', '/v1/internal/mail/deletions'],
    ['GET', '/v1/internal/mail/deletions/mdel_0123456789abcdef'],
    ['DELETE', '/v1/internal/mail/deletions/mdel_0123456789abcdef/more'],
    ['GET', '/v1/internal/mail/deletions/leftovers'],
    ['GET', '/v1/internal/mail/deletionsother'],
    ['GET', '/v1/internal/mail'],
    ['GET', '/v1/admin/system/config'],
    ['GET', '/'],
  ]) assert.equal(passes(method, path), false, `${method} ${path}`)
})

test('the API description names the header that each Mail secret arrives in', async () => {
  const { readFileSync } = await import('node:fs')
  const spec = JSON.parse(readFileSync(new URL('../openapi/openapi.json', import.meta.url), 'utf8'))
  const header = (path) => spec.components.securitySchemes[Object.keys(spec.paths[path].post.security[0])[0]].name
  const source = ['admin_mail_health.go', 'maildir_routes.go'].map((file) => readFileSync(new URL(`../internal/httpapi/${file}`, import.meta.url), 'utf8')).join('')
  assert.equal(header('/v1/internal/mail/health'), source.match(/mailHealthAuthHeader\s*= "([^"]+)"/)[1])
  assert.equal(header('/v1/internal/mail/feedback'), source.match(/mailInternalAuthHeader\s*= "([^"]+)"/)[1])
})
