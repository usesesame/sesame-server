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
  *"config --format json") echo '{"name":"example","services":{"mail-db":{"image":"postgres"}},"volumes":{"mail-database":{"name":"accounts"},"mail-messages":{"name":"messages"},"mail-tls":{"name":"tls"}}}' ;;
  "volume ls -q")
    if [ -e orphan ]; then echo accounts; fi
    if [ -e installed ]; then echo messages; fi
    if [ -e tls ]; then echo tls; fi
    ;;
  "volume inspect accounts") read -r volume < metadata; echo "$volume" ;;
  *" exec -T mail-db "*"system_identifier"*) echo 101 ;;
  *" exec -T mail-engine-db "*"system_identifier"*) echo 102 ;;
  *" up "*) echo started >> starts ;;
  *"--profile setup rm "*) echo "$*" >> removals ;;
  "ps -aq --filter volume=accounts") if [ -e busy ]; then echo container; fi ;;
  "run --rm --pull=never --network=none --read-only --cap-drop=ALL --mount type=volume,source=accounts,target=/check,readonly,volume-nocopy --entrypoint /bin/sh postgres -c "*)
    [ ! -e occupied ] || exit 1 ;;
  "run "*) exit 1 ;;
  *"--profile setup stop "*) echo "$*" >> stops ;;
  *" cp "*) for dest do :; done; echo partial > "$dest"; echo attempted >> attempts; exit 1 ;;
esac
`, { mode: 0o700 })
  const operation = name => spawnSync(process.execPath, [import.meta.dirname + '/mail-ops.mjs', name], {
    cwd, env: { PATH: cwd }, encoding: 'utf8',
  })
  const stops = join(cwd, 'stops')
  assert.equal(operation('disable').status, 1)
  assert.equal(existsSync(stops), false)
  const launch = () => spawnSync(process.execPath, [import.meta.dirname + '/start-mail.mjs'], {
    cwd, env: { PATH: cwd }, encoding: 'utf8',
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
    const run = launch()
    assert.equal(run.status, 1)
    assert.match(run.stderr, /starting the local account services/)
    assert.equal(readFileSync(join(cwd, 'attempts'), 'utf8'), 'attempted\n'.repeat(count))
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
