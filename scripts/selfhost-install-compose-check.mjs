import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { docker, dockerAllowFailure, mustRun } from './selfhost-docker.mjs'
import { repositoryRoot } from './selfhost-doc.mjs'
import { fixtureInstallationFiles } from './selfhost-volume-check.mjs'
import { connect, expectStatus, request } from './selfhost-client.mjs'
import { redactSensitiveLog } from './selfhost-recovery.mjs'

const args = process.argv.slice(2)
assert.equal(args.length, 2, 'Use --image <candidate image>.')
assert.equal(args[0], '--image', 'Use --image <candidate image>.')
assert.ok(args[1] && !args[1].startsWith('-'), 'A candidate image is required.')
const image = args[1]
const suffix = randomUUID()
const work = mkdtempSync(join(tmpdir(), 'sesame-install-compose-'))
const ownedContainers = new Set()
const ownedVolumes = new Set()
const ownedProjects = new Map()
const profiles = [
  { name: 'local', host: null, origin: 'http://localhost:8787', proxies: [] },
  { name: 'caddy', host: 'vault.example.com', origin: 'https://vault.example.com', proxies: ['172.31.88.0/24'] },
  { name: 'tailscale', host: 'sesame.example-tailnet.ts.net', origin: 'https://sesame.example-tailnet.ts.net', proxies: ['172.31.88.0/24'] },
]
const candidateTag = 'ghcr.io/usesesame/sesame-server-selfhost:0.0.0-ci'
let ownedTag = false
let passed = 0
let failure

try {
  ownedTag = dockerAllowFailure(['image', 'inspect', '--format', '{{.Id}}', candidateTag]).status !== 0
  docker(['tag', image, candidateTag])
  for (const profile of profiles) await checkProfile(profile)
  await checkProfile(profiles.find((profile) => profile.name === 'caddy'), 'example.org')
} catch (error) {
  failure = error
} finally {
  for (const [project, settings] of ownedProjects) {
    const result = dockerAllowFailure([...settings.args, 'down', '--volumes', '--remove-orphans'], settings.options)
    if (result.status !== 0) failure = new Error(`Compose cleanup failed for ${project}. ${failure?.message ?? ''}`)
  }
  for (const name of ownedContainers) {
    const result = dockerAllowFailure(['rm', '--force', name])
    if (result.status !== 0) failure = new Error(`Container cleanup failed for ${name}. ${failure?.message ?? ''}`)
  }
  for (const name of ownedVolumes) {
    const result = dockerAllowFailure(['volume', 'rm', name])
    if (result.status !== 0) failure = new Error(`Volume cleanup failed for ${name}. ${failure?.message ?? ''}`)
  }
  if (ownedTag) {
    const result = dockerAllowFailure(['image', 'rm', candidateTag])
    if (result.status !== 0) failure = new Error(`Image tag cleanup failed for ${candidateTag}. ${failure?.message ?? ''}`)
  }
  try {
    rmSync(work, { recursive: true, force: true })
  } catch (error) {
    failure = new Error(`Workspace cleanup failed. ${failure?.message ?? ''} ${error.message}`)
  }
}

if (failure) {
  console.error(`Installation Compose check failed: ${redactSensitiveLog(failure.stack ?? failure)}`)
  process.exitCode = 1
} else {
  console.log(`Installation Compose check passed: ${passed} checks.`)
}

async function checkProfile(profile, mailDomain) {
  const name = mailDomain ? 'caddy-mail' : profile.name
  const container = `sesame-install-${name}-${suffix}`
  const volume = `${container}-data`
  ownedVolumes.add(volume)
  docker(['volume', 'create', volume])
  ownedContainers.add(container)
  const command = ['install', '--profile', profile.name, '--version', '0.0.0-ci', '--dir', '/data/plan', '--json']
  if (profile.host) command.push('--host', profile.host)
  if (mailDomain) command.push('--mail-domain', mailDomain)
  const generated = docker([
    'run', '--name', container, '--network', 'none', '--read-only',
    '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges:true',
    '--memory', '256m', '--cpus', '1', '--pids-limit', '64',
    '--volume', `${volume}:/data`, image, ...command,
  ])
  const plan = JSON.parse(generated.stdout)
  const inspected = fixtureInstallationFiles(container)
  const directory = join(work, name)
  mkdirSync(directory, { mode: 0o700 })
  for (const file of inspected.files) writeFileSync(join(directory, file.name), file.content, { mode: 0o600, flag: 'wx' })
  assert.deepEqual(JSON.parse(readFileSync(join(directory, 'plan.json'), 'utf8')), plan)
  assert.equal(plan.schemaVersion, 1)
  assert.equal(plan.profile, profile.name)
  assert.equal(plan.publicUrl, profile.origin)
  assert.deepEqual(plan.trustedProxies, profile.proxies)
  assert.ok(plan.prerequisites.every((item) => item.state === 'unknown'))
  const expectedFiles = profile.name === 'caddy' ? ['.env', 'Caddyfile', 'caddy.env', 'compose.yaml', 'plan.json'] : ['.env', 'compose.yaml', 'plan.json']
  if (mailDomain) expectedFiles.push('compose.mail.yaml', 'compose.mail-accounts.yaml')
  assert.deepEqual(inspected.files.map((file) => file.name).sort(), expectedFiles.sort())
  assert.deepEqual(plan.files.map((file) => file.path).sort(), expectedFiles.filter((name) => name !== 'plan.json').sort())
  assert.equal(inspected.mode, 0o700)
  for (const file of inspected.files) assert.equal(file.mode, 0o600)
  for (const file of plan.files) {
    assert.ok(expectedFiles.includes(file.path) && file.path !== 'plan.json')
    assert.equal(file.sha256, createHash('sha256').update(readFileSync(join(directory, file.path))).digest('hex'))
    assert.equal(file.mode, '0600')
  }
  for (const name of profile.name === 'caddy' ? ['compose.yaml', 'Caddyfile'] : ['compose.yaml']) {
    assert.deepEqual(readFileSync(join(directory, name)), readFileSync(join(repositoryRoot, 'deploy/selfhost', name)))
  }
  passed += 1
  console.log(`ok - the image generates a private ${name} plan without live data`)

  const environment = { ...process.env }
  for (const key of Object.keys(environment)) {
    if (key.startsWith('SESAME_') || key.startsWith('COMPOSE_')) delete environment[key]
  }
  const project = container
  const composeArgs = ['compose', '--project-name', project, '--file', join(directory, 'compose.yaml')]
  const composeOptions = { cwd: directory, env: environment }
  const config = JSON.parse(docker([...composeArgs, 'config', '--format', 'json'], composeOptions).stdout)
  const service = config.services.sesame
  assert.equal(service.image, 'ghcr.io/usesesame/sesame-server-selfhost:0.0.0-ci')
  assert.equal(service.environment.SESAME_PUBLIC_URL, profile.origin)
  assert.equal(service.environment.SESAME_TRUSTED_PROXIES, profile.proxies.join(','))
  assert.equal(service.read_only, true)
  assert.deepEqual(service.cap_drop, ['ALL'])
  assert.ok(service.security_opt.includes('no-new-privileges:true'))
  assert.equal(service.ports.length, 1)
  assert.equal(service.ports[0].host_ip, '127.0.0.1')
  assert.equal(service.ports[0].target, 8787)
  assert.equal(String(service.ports[0].published), '8787')
  assert.equal(config.networks.default.ipam.config[0].subnet, '172.31.88.0/24')
  passed += 1
  console.log(`ok - Compose renders the ${profile.name} plan with its exact origin and container restrictions`)

  if (mailDomain) {
    checkMailOverlay(composeArgs, composeOptions, config, mailDomain)
    return
  }

  ownedProjects.set(project, { args: composeArgs, options: composeOptions })
  docker([...composeArgs, 'up', '--detach', '--wait', '--wait-timeout', '90'], composeOptions)
  const instance = connect('http://localhost:8787')
  const requestOptions = { host: new URL(profile.origin).host }
  const live = expectStatus(await request(instance, 'GET', '/livez', requestOptions), 200, 'the generated service')
  assert.equal(live.json.status, 'ok')
  const configuration = expectStatus(await request(instance, 'GET', '/config.json', requestOptions), 200, 'the generated console configuration')
  assert.equal(configuration.json.setupRequired, true)
  const diagnosis = dockerAllowFailure([...composeArgs, 'exec', '-T', 'sesame', '/sesame-server', 'doctor', '--json'], composeOptions)
  const report = JSON.parse(diagnosis.stdout)
  const actions = report.checks.filter((finding) => finding.state === 'action').map(({ id, code }) => ({ id, code }))
  assert.equal(diagnosis.status, 3, `the offline doctor reported an unexpected action: ${JSON.stringify(actions)}`)
  assert.equal(report.schemaVersion, 1)
  assert.equal(report.mode, 'offline')
  assert.equal(report.overall, 'unknown')
  assert.equal(report.config.publicUrl, profile.origin)
  assert.deepEqual(report.config.trustedProxies, profile.proxies)
  docker([...composeArgs, 'down', '--volumes', '--remove-orphans'], composeOptions)
  ownedProjects.delete(project)
  passed += 1
  console.log(`ok - the ${profile.name} plan starts a healthy server and reports its container settings through the offline doctor`)
}

function checkMailOverlay(args, options, base, domain) {
  const command = [...args, '--file', join(options.cwd, 'compose.mail.yaml'), 'config', '--format', 'json']
  assert.notEqual(dockerAllowFailure(command, options).status, 0)
  const source = join(work, 'mail-source')
  mkdirSync(source)
  const env = { ...options.env, SESAME_MAIL_SOURCE: source }
  const combined = JSON.parse(docker(command, { ...options, env }).stdout)
  assert.deepEqual(Object.keys(base.services), ['sesame'])
  assert.deepEqual(combined.services.sesame, base.services.sesame)
  assert.deepEqual(Object.keys(combined.services).sort(), ['mail-web', 'sesame'])
  const web = combined.services['mail-web']
  assert.equal(web.build.context, source)
  assert.deepEqual(web.build.args, {
    VITE_SESAME_OIDC_ISSUER: `https://api.${domain}`,
    VITE_SESAME_OIDC_CLIENT_ID: 'sesame-mail',
    VITE_SESAME_JMAP_URL: `https://mx1.${domain}`,
    VITE_SESAME_ACCOUNT_API_URL: `https://api.${domain}`,
    VITE_SESAME_ACCOUNT_ORIGIN: `https://account.${domain}`,
    VITE_SESAME_MAIL_DOMAIN: domain,
    VITE_SESAME_MAIL_HOSTNAME: `mx1.${domain}`,
  })
  assert.equal(web.ports.length, 1)
  assert.equal(web.ports[0].host_ip, '127.0.0.1')
  assert.equal(String(web.ports[0].published), '8788')
  assert.equal(web.ports[0].target, 8080)
  assert.deepEqual(Object.keys(web.networks), ['mail'])
  assert.equal(web.volumes, undefined)
  assert.equal(web.environment, undefined)
  assert.equal(web.read_only, true)
  assert.deepEqual(web.cap_drop, ['ALL'])
  assert.ok(web.security_opt.includes('no-new-privileges:true'))
  passed += 1
  console.log('ok - Mail uses the selected domain and has no access to the server volume or network')

  const full = [...args, '--file', 'compose.mail.yaml', '--file', 'compose.mail-accounts.yaml', 'config', '--format', 'json']
  env.SESAME_SERVER_SOURCE = repositoryRoot
  env.SESAME_SERVER_COMMIT = '0123456789abcdef0123456789abcdef01234567'
  assert.notEqual(dockerAllowFailure(full, { ...options, env }).status, 0)
  mustRun(process.execPath, [join(repositoryRoot, 'scripts', 'init-mail.mjs'), options.cwd])
  env.SESAME_MAIL_ENGINE_SOURCE = source
  env.SESAME_MAIL_ENGINE_IMAGE = 'sesame-mail-engine:local'
  const { services: setup } = JSON.parse(docker(['compose', '--profile', 'setup', ...full.slice(1)], { ...options, env }).stdout)
  const recovery = setup['mail-setup']
  assert.deepEqual(Object.keys(recovery.networks), ['mail-engine-store'])
  assert.equal(recovery.environment.STALWART_RECOVERY_MODE_BIND, '127.0.0.1')
  assert.ok(!recovery.environment.SESAME_MAIL_INTERNAL_SECRET)
  assert.equal(recovery.ports, undefined)
  assert.equal(setup['mail-provision'].network_mode, 'service:mail-setup')
  assert.ok(!setup['mail-provision'].environment.SESAME_MAIL_DB_PASSWORD)
  const { services, networks } = JSON.parse(docker(full, { ...options, env }).stdout)
  assert.deepEqual(services.sesame, base.services.sesame)
  const engine = services['mail-engine']
  assert.ok(engine)
  assert.equal(engine.ports, undefined)
  assert.equal(engine.pull_policy, 'never')
  assert.deepEqual(Object.keys(engine.networks).sort(), ['mail-engine-store', 'mail-transit'])
  for (const name of Object.keys(engine.networks)) {
    assert.ok(networks[name].internal)
    assert.equal(networks[name].driver_opts['com.docker.network.bridge.gateway_mode_ipv4'], 'isolated')
  }
  assert.equal(engine.environment.STALWART_PUBLIC_URL, 'https://mx1.example.org:8443')
  assert.equal(engine.environment.SSL_CERT_FILE, '/run/mail-root.crt')
  assert.ok(engine.volumes.every(item => !['mail-tls', 'mail-database'].some(key => item.source.includes(key))))
  assert.equal(services['mail-web'].build.args.VITE_SESAME_JMAP_URL, engine.environment.STALWART_PUBLIC_URL)
  assert.equal(services['mail-setup'], undefined)
  assert.equal(services['mail-provision'], undefined)
  assert.ok(!engine.environment.STALWART_RECOVERY_ADMIN)
  assert.ok(!engine.environment.SESAME_OIDC_SIGNING_KEY)
  assert.ok(!engine.environment.DATABASE_URL)
  const api = services['mail-api']
  assert.ok(engine.environment.SESAME_MAIL_INTERNAL_SECRET && engine.environment.SESAME_MAIL_INTERNAL_SECRET === api.environment.SESAME_MAIL_INTERNAL_SECRET)
  assert.ok(engine.environment.SESAME_MAIL_DB_PASSWORD !== services['mail-db'].environment.POSTGRES_PASSWORD)
  const portal = services['mail-account']
  const client = services['mail-web']
  const issuer = `https://api.${domain}:8443`
  assert.equal(api.environment.SESAME_OIDC_ISSUER, issuer)
  assert.equal(client.build.args.VITE_SESAME_OIDC_ISSUER, issuer)
  assert.equal(portal.build.args.VITE_SESAME_API_URL, issuer)
  assert.equal(api.environment.SESAME_WEB_ORIGIN, client.build.args.VITE_SESAME_ACCOUNT_ORIGIN)
  assert.equal(api.build.args.SESAME_LOCAL_MAIL_OPERATOR, 'true')
  assert.equal(services['mail-migrate'].build.args.SESAME_LOCAL_MAIL_OPERATOR, undefined)
  assert.equal(api.environment.SESAME_REGISTRATION_MODE, 'invite')
  assert.equal(api.environment.SESAME_DEPLOYMENT_PROFILE, 'operator')
  assert.deepEqual(JSON.parse(api.environment.SESAME_OIDC_CLIENTS_JSON), [{
    id: 'sesame-mail', redirectUris: [`https://mail.${domain}:8443/callback`], postLogoutRedirectUris: [`https://mail.${domain}:8443/`],
  }])
  for (const name of ['mail-account', 'mail-api', 'mail-db', 'mail-migrate']) {
    assert.equal(services[name].ports, undefined)
    assert.ok(!Object.hasOwn(services[name].networks, 'default'))
  }
  assert.ok(networks['mail-store'].internal)
  assert.ok(networks['mail-auth'].internal)
  assert.equal(api.depends_on['mail-migrate'].condition, 'service_completed_successfully')
  const router = services['mail-router']
  assert.equal(router.ports.length, 1)
  assert.equal(router.ports[0].host_ip, '127.0.0.1')
  assert.equal(String(router.ports[0].published), '8443')
  for (const service of [portal, client, router]) {
    assert.ok(!Object.hasOwn(service.networks, 'mail-store'))
    assert.ok(!service.environment?.DATABASE_URL)
    assert.ok(!service.environment?.SESAME_OIDC_SIGNING_KEY)
  }
  assert.ok(new URL(api.environment.DATABASE_URL).username === 'sesame_app')
  assert.ok(new URL(services['mail-migrate'].environment.DATABASE_URL).username === 'sesame_owner')
  passed += 1
  console.log('ok - the local issuer uses private services and registers only the Mail origin')
}
