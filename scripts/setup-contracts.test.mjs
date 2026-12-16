import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { chmod, copyFile, mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import test from 'node:test'
import { parseEnvText, renderEnvFile, unmanagedEnvLines } from './setup-lib.mjs'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')

test('unmanaged environment lines survive a setup rerun', () => {
  const existing = [
    '# old generated header',
    'SESAME_DATABASE_PASSWORD=managed-value',
    'SESAME_SMTP_ADDR=smtp.example.test:587',
    'CUSTOM_FLAG=kept',
    '',
  ].join('\n')
  const preserved = unmanagedEnvLines(existing, ['SESAME_DATABASE_PASSWORD'])
  assert.deepEqual(preserved, ['SESAME_SMTP_ADDR=smtp.example.test:587', 'CUSTOM_FLAG=kept'])
  const rendered = renderEnvFile({ settings: new Map([['SESAME_DATABASE_PASSWORD', 'new-value']]), preservedLines: preserved })
  assert.ok(rendered.includes('SESAME_DATABASE_PASSWORD=new-value'))
  assert.ok(!rendered.includes('managed-value'))
  assert.ok(rendered.includes('SESAME_SMTP_ADDR=smtp.example.test:587'))
  assert.ok(rendered.includes('CUSTOM_FLAG=kept'))
  assert.equal(parseEnvText(rendered).get('SESAME_DATABASE_PASSWORD'), 'new-value')
})

test('setup keeps operator variables, secrets, and file mode across reruns', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-'))
  try {
    await mkdir(join(directory, 'scripts'), { recursive: true })
    await copyFile(join(root, 'scripts', 'setup.mjs'), join(directory, 'scripts', 'setup.mjs'))
    await copyFile(join(root, 'scripts', 'setup-lib.mjs'), join(directory, 'scripts', 'setup-lib.mjs'))
    const envPath = join(directory, 'deploy', 'compose', '.env')

    const first = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    assert.equal(first.status, 0, first.stderr)
    const initial = await readFile(envPath, 'utf8')
    const secrets = parseEnvText(initial)
    assert.ok(secrets.get('SESAME_CAPABILITY_SIGNING_KEY'))
    assert.equal(secrets.get('SESAME_CAPABILITY_PUBLIC_KEY')?.length, 43)
    for (const name of [
      'SESAME_DATABASE_PASSWORD',
      'SESAME_DATABASE_OWNER_PASSWORD',
      'SESAME_DATABASE_APP_PASSWORD',
      'SESAME_DATABASE_BACKUP_PASSWORD',
    ]) {
      assert.ok(secrets.get(name), `${name} was not generated`)
    }

    await writeFile(envPath, `${initial}SESAME_SMTP_ADDR=smtp.example.test:587\n`, { mode: 0o644 })
    const second = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    assert.equal(second.status, 0, second.stderr)
    const rerun = parseEnvText(await readFile(envPath, 'utf8'))
    assert.equal(rerun.get('SESAME_SMTP_ADDR'), 'smtp.example.test:587')
    assert.equal(rerun.get('SESAME_CAPABILITY_SIGNING_KEY'), secrets.get('SESAME_CAPABILITY_SIGNING_KEY'))
    assert.equal(rerun.get('SESAME_CAPABILITY_PUBLIC_KEY'), secrets.get('SESAME_CAPABILITY_PUBLIC_KEY'))
    for (const name of [
      'SESAME_DATABASE_PASSWORD',
      'SESAME_DATABASE_OWNER_PASSWORD',
      'SESAME_DATABASE_APP_PASSWORD',
      'SESAME_DATABASE_BACKUP_PASSWORD',
    ]) {
      assert.equal(rerun.get(name), secrets.get(name), `${name} changed on the rerun`)
    }
    assert.equal((await stat(envPath)).mode & 0o777, 0o600)
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('setup names each database role and the connection it serves', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-roles-'))
  try {
    await mkdir(join(directory, 'scripts'), { recursive: true })
    await copyFile(join(root, 'scripts', 'setup.mjs'), join(directory, 'scripts', 'setup.mjs'))
    await copyFile(join(root, 'scripts', 'setup-lib.mjs'), join(directory, 'scripts', 'setup-lib.mjs'))

    const result = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    assert.equal(result.status, 0, result.stderr)
    for (const marker of ['is the bootstrap superuser', 'sesame_owner (schema changes)', 'sesame_app (data only)', 'sesame_backup (read-only)']) {
      assert.ok(result.stdout.includes(marker), `setup output is missing "${marker}"`)
    }
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

test('the dev command points at the self-hosting stack and its database override', () => {
  const source = readFileSync(join(root, 'scripts', 'dev.mjs'), 'utf8')
  assert.ok(source.includes("'deploy', 'compose', 'compose.yaml'"))
  assert.ok(source.includes("'deploy', 'compose', 'compose.dev.yaml'"))
  assert.ok(existsSync(join(root, 'deploy', 'compose', 'compose.dev.yaml')))
  assert.ok(existsSync(join(root, 'deploy', 'compose', 'compose.yaml')))
  assert.ok(!source.includes("resolve(backendRoot, '..', 'compose.yaml')"))
})

test('the first-account invite runs through the admin CLI and the setup wrapper', () => {
  const wrapper = readFileSync(join(root, 'scripts', 'admin-bootstrap.mjs'), 'utf8')
  assert.ok(wrapper.includes("'bootstrap', 'reset', 'invite'"), 'the wrapper does not accept invite')
  assert.ok(wrapper.includes('SESAME_WEB_ORIGIN'), 'the wrapper does not pass the portal origin')
  assert.ok(wrapper.includes('SESAME_DATABASE_APP_PASSWORD'), 'the wrapper does not use the application role')

  const cli = readFileSync(join(root, 'cmd', 'adminctl', 'main.go'), 'utf8')
  assert.ok(cli.includes('"invite"'), 'adminctl does not accept invite')
  assert.ok(cli.includes('CreateBetaInvite'), 'adminctl does not create an invite')
  assert.ok(cli.includes('OpenWithoutMigrate'), 'adminctl must not run schema changes as the runtime role')
  assert.ok(cli.includes('PendingMigrations'), 'adminctl does not check the schema')

  const pkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'))
  assert.equal(pkg.scripts['account:invite'], 'node ./scripts/admin-bootstrap.mjs invite')
})

test('an interrupted setup leaves the previous secrets in place', async () => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-interrupt-'))
  try {
    await mkdir(join(directory, 'scripts'), { recursive: true })
    await copyFile(join(root, 'scripts', 'setup.mjs'), join(directory, 'scripts', 'setup.mjs'))
    await copyFile(join(root, 'scripts', 'setup-lib.mjs'), join(directory, 'scripts', 'setup-lib.mjs'))
    const composeDirectory = join(directory, 'deploy', 'compose')
    const envPath = join(composeDirectory, '.env')

    const first = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    assert.equal(first.status, 0, first.stderr)
    const initial = await readFile(envPath, 'utf8')

    await chmod(composeDirectory, 0o500)
    const interrupted = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    await chmod(composeDirectory, 0o700)

    assert.notEqual(interrupted.status, 0, 'setup must fail when it cannot write the env file')
    assert.equal(await readFile(envPath, 'utf8'), initial)
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
})

async function runSetupIn(directory, existing) {
  await mkdir(join(directory, 'scripts'), { recursive: true })
  await copyFile(join(root, 'scripts', 'setup.mjs'), join(directory, 'scripts', 'setup.mjs'))
  await copyFile(join(root, 'scripts', 'setup-lib.mjs'), join(directory, 'scripts', 'setup-lib.mjs'))
  const envPath = join(directory, 'deploy', 'compose', '.env')
  if (existing !== undefined) {
    await mkdir(join(directory, 'deploy', 'compose'), { recursive: true })
    await writeFile(envPath, existing, { mode: 0o600 })
  }
  const result = spawnSync('node', [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
  assert.equal(result.status, 0, result.stderr)
  return parseEnvText(await readFile(envPath, 'utf8'))
}

test('setup writes cookie flags that match the origin scheme and keeps explicit values', async () => {
  const fresh = await mkdtemp(join(tmpdir(), 'sesame-setup-cookies-'))
  const secure = await mkdtemp(join(tmpdir(), 'sesame-setup-cookies-'))
  const explicit = await mkdtemp(join(tmpdir(), 'sesame-setup-cookies-'))
  try {
    const local = await runSetupIn(fresh)
    assert.equal(local.get('SESAME_SESSION_SECURE'), 'false')
    assert.equal(local.get('SESAME_ADMIN_SESSION_SECURE'), 'false')

    const behindTLS = await runSetupIn(secure, 'SESAME_ACCOUNT_ORIGIN=https://account.example.invalid\nSESAME_ADMIN_ORIGIN=https://admin.example.invalid\n')
    assert.equal(behindTLS.get('SESAME_SESSION_SECURE'), 'true')
    assert.equal(behindTLS.get('SESAME_ADMIN_SESSION_SECURE'), 'true')

    const kept = await runSetupIn(explicit, 'SESAME_ACCOUNT_ORIGIN=https://account.example.invalid\nSESAME_SESSION_SECURE=false\n')
    assert.equal(kept.get('SESAME_SESSION_SECURE'), 'false')
  } finally {
    await Promise.all([fresh, secure, explicit].map((directory) => rm(directory, { recursive: true, force: true })))
  }
})

test('the native dev API takes its cookie flags from the compose env file and lets the shell override them', async () => {
  const { developmentApiEnvironment } = await import('./setup-lib.mjs')
  assert.equal(typeof developmentApiEnvironment, 'function')
  const fromFile = developmentApiEnvironment({}, new Map([
    ['SESAME_SESSION_SECURE', 'true'],
    ['SESAME_ADMIN_SESSION_SECURE', 'true'],
    ['SESAME_ACCOUNT_ORIGIN', 'https://account.example.invalid'],
  ]))
  assert.equal(fromFile.SESAME_SESSION_SECURE, 'true')
  assert.equal(fromFile.SESAME_ADMIN_SESSION_SECURE, 'true')
  assert.equal(fromFile.SESAME_WEB_ORIGIN, 'https://account.example.invalid')
  const overridden = developmentApiEnvironment({ SESAME_SESSION_SECURE: 'false' }, new Map([['SESAME_SESSION_SECURE', 'true']]))
  assert.equal(overridden.SESAME_SESSION_SECURE, 'false')
  const defaults = developmentApiEnvironment({}, new Map())
  assert.equal(defaults.SESAME_SESSION_SECURE, 'false')
  assert.equal(defaults.SESAME_ADMIN_SESSION_SECURE, 'false')
  assert.equal(defaults.SESAME_API_ADDR, '127.0.0.1:8787')
})

test('every npm script and script file the stack names exists', async () => {
  const { readdirSync } = await import('node:fs')
  const scripts = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')).scripts
  const files = ['README.md', 'DEPLOYMENT.md', '.env.example']
  for (const directory of [join('deploy', 'compose'), join('deploy', 'caddy')]) {
    for (const entry of readdirSync(join(root, directory), { withFileTypes: true })) {
      if (entry.isFile()) files.push(join(directory, entry.name))
    }
  }
  for (const entry of readdirSync(join(root, 'scripts'))) {
    if (entry.endsWith('.mjs') && !entry.endsWith('.test.mjs')) files.push(join('scripts', entry))
  }
  assert.ok(files.length > 15)
  for (const file of files) {
    const text = readFileSync(join(root, file), 'utf8')
    for (const match of text.matchAll(/npm run ([A-Za-z0-9:_-]+)/g)) {
      assert.ok(scripts[match[1]], `${file} names npm run ${match[1]}, which package.json does not define`)
    }
    for (const match of text.matchAll(/scripts\/([A-Za-z0-9._-]+\.mjs)/g)) {
      assert.ok(existsSync(join(root, 'scripts', match[1])), `${file} names scripts/${match[1]}, which does not exist`)
    }
  }
})

test('setup adds the missing name key once and the native API uses it', async (t) => {
  const { developmentApiEnvironment } = await import('./setup-lib.mjs')
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-names-'))
  t.after(() => rm(directory, { recursive: true, force: true }))
  const initial = await runSetupIn(directory, 'SESAME_REGISTRATION_MODE=invite\n')
  const key = initial.get('SESAME_NAME_PEPPER')
  assert.ok(key && Buffer.from(key, 'base64url').length === 32)
  const rerun = await runSetupIn(directory)
  assert.ok(rerun.get('SESAME_NAME_PEPPER') === key)
  assert.ok(developmentApiEnvironment({}, rerun).SESAME_NAME_PEPPER === key)
  for (const literal of [key, '"' + key + '"', "'" + key + "'"]) {
    const quoted = await runSetupIn(directory, 'SESAME_NAME_PEPPER=' + literal + ' # local key\n')
    assert.ok(developmentApiEnvironment({}, quoted).SESAME_NAME_PEPPER === key)
  }
  const override = 'fictional-development-key-override'
  assert.equal(developmentApiEnvironment({ SESAME_NAME_PEPPER: override }, rerun).SESAME_NAME_PEPPER, override)
})

test('setup keeps the last Compose name key once across reruns', async (t) => {
  const { developmentApiEnvironment } = await import('./setup-lib.mjs')
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-compose-'))
  t.after(() => rm(directory, { recursive: true, force: true }))
  const key = 'fictional-local-sesame-name-key-0001'
  const other = 'export SESAME_BACKUP_AGE_RECIPIENTS=fictional-recipient'
  const entries = [
    'export SESAME_NAME_PEPPER=' + key,
    'export\tSESAME_NAME_PEPPER=' + key,
    'SESAME_NAME_PEPPER: ' + key,
    'SESAME_NAME_PEPPER:' + key,
    'export SESAME_NAME_PEPPER: ' + key,
    'SESAME_NAME_PEPPER=old\nexport SESAME_NAME_PEPPER: ' + key,
    'export SESAME_NAME_PEPPER=old\nSESAME_NAME_PEPPER=' + key,
  ]
  for (const entry of entries) {
    const input = entry + '\n' + other + '\n'
    for (const source of [input, undefined]) {
      const env = await runSetupIn(directory, source)
      assert.ok(developmentApiEnvironment({}, env).SESAME_NAME_PEPPER === key)
      assert.ok(!env.has('SESAME_BACKUP_AGE_RECIPIENTS'))
      const text = await readFile(join(directory, 'deploy', 'compose', '.env'), 'utf8')
      assert.equal(text.match(/SESAME_NAME_PEPPER/g)?.length, 1)
      assert.ok(text.includes(other + '\n'))
    }
  }
})

test('setup refuses to replace an incomplete or ambiguous name key or print its value', async (t) => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-setup-invalid-'))
  t.after(() => rm(directory, { recursive: true, force: true }))
  await runSetupIn(directory)
  const path = join(directory, 'deploy', 'compose', '.env')
  const invalidKeys = [
    '', 'fictional-short-value', 'short # generated by development setup', '"short" # generated by development setup',
    'a'.repeat(32) + '\nexport SESAME_NAME_PEPPER=fictional-short-value',
    'a'.repeat(32) + '\nSESAME_NAME_PEPPER: fictional-short-value',
    'a'.repeat(32) + '\nexport SESAME_NAME_PEPPER: ' + 'b'.repeat(32) + '\t# local key',
    'a'.repeat(32) + '$MISSING', 'a'.repeat(32) + '\t# local key', 'a'.repeat(32) + ' \t# local key',
  ]
  for (const value of invalidKeys) {
    const original = 'SESAME_NAME_PEPPER=' + value + '\n'
    await writeFile(path, original)
    const result = spawnSync(process.execPath, [join(directory, 'scripts', 'setup.mjs')], { encoding: 'utf8' })
    assert.notEqual(result.status, 0)
    assert.match(result.stderr, /SESAME_NAME_PEPPER/)
    assert.doesNotMatch(result.stdout + result.stderr, /fictional-short-value|a{32}|b{32}/)
    assert.ok(await readFile(path, 'utf8') === original)
  }
})

test('only an explicit unbound invitation omits the address in either transport', async (t) => {
  const directory = await mkdtemp(join(tmpdir(), 'sesame-invite-'))
  t.after(() => rm(directory, { recursive: true, force: true }))
  await mkdir(join(directory, 'scripts'))
  await copyFile(join(root, 'scripts', 'admin-bootstrap.mjs'), join(directory, 'scripts', 'admin-bootstrap.mjs'))
  const invoke = (...args) => spawnSync(process.execPath, [join(directory, 'scripts', 'admin-bootstrap.mjs'), ...args], {
    encoding: 'utf8', env: { PATH: directory, SESAME_ADMIN_ENCRYPTION_KEY: 'fictional-key' },
  })
  const email = 'person@example.test'
  for (const transport of ['go', 'docker']) {
    if (transport === 'docker') {
      await mkdir(join(directory, 'deploy', 'compose'), { recursive: true })
      await writeFile(join(directory, 'deploy', 'compose', 'compose.yaml'), '')
    }
    await writeFile(join(directory, transport), '#!/bin/sh\nprintf "%s\\n" "$@"\n', { mode: 0o700 })
    const prefix = transport === 'go' ? ['run', './cmd/adminctl'] :
      ['compose', '-f', 'deploy/compose/compose.yaml', 'exec', '-T', '--', 'api', '/sesame-adminctl']
    for (const args of [['invite', email], ['invite', '--unbound'], ['bootstrap', email], ['reset', email]]) {
      const result = invoke(...args)
      assert.equal(result.status, 0, result.stderr)
      const expected = args[1] === '--unbound' ? ['invite'] : args
      assert.deepEqual(result.stdout.trimEnd().split('\n'), [...prefix, ...expected])
    }
    for (const args of [['invite'], ['invite', '  '], ['invite', '--unbound', email], ['invite', email, '--unbound'],
      ['bootstrap', '--unbound'], ['reset', '--unbound']]) {
      const result = invoke(...args)
      assert.equal(result.status, 2)
      assert.equal(result.stdout, '')
    }
  }
})
