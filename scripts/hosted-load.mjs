import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { cpus, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { mustRun } from './selfhost-docker.mjs'
import { expectStatus, request, sleep } from './selfhost-client.mjs'
import { describeFailure, legalVersions, redact, reporter, repositoryRoot, startStack, webBrowser } from './hosted-stack.mjs'
import { proveWork } from './work-proof.mjs'
import { provisionAccount, turnSyncOn } from './hosted-journey.mjs'
import { headerFor, randomBase64url, signDeviceListEntry, signHeader, signedCall, syncDevice } from './sync-client.mjs'
import { deviceListDigest, headerDigest } from './sync-wire.mjs'
import { Recorder, clientAddress, markdownReport, parseOptions, pollsPerSecond, quietPoll, schedule, unexpectedStatuses } from './hosted-load-lib.mjs'

const usage = `Usage: SESAME_TEST_DATABASE_URL=... node scripts/hosted-load.mjs [options]

  --levels 10000,20000        synced accounts to simulate, one polling phase each
  --poll-interval 300         seconds between polls of one desktop
  --seconds 30                length of each phase
  --uploads 4                 concurrent uploads in the transfer phase
  --upload-mib 9              size of each upload, at most 10
  --sign-ins 120              sign-ins in the sign-in storm
  --flood-rate 400            refused requests a second in the flood
  --cpus 2                    GOMAXPROCS for the API
  --out load-results          folder for the JSON and Markdown report
`

const defaults = {
  levels: '10000,20000',
  'poll-interval': 300,
  seconds: 30,
  uploads: 4,
  'upload-mib': 9,
  'sign-ins': 120,
  'flood-rate': 400,
  cpus: 2,
  out: 'load-results',
}

const pollsPerDevicePerSecond = 0.4
const provisioning = { vaultRetries: 0, uploadRetries: 0 }

async function retryUnavailable(counter, label, run) {
  for (let attempt = 1; ; attempt += 1) {
    const response = await run()
    if (response.status !== 503 || attempt === 6) return response
    provisioning[counter] += 1
    console.log(`note - ${label} answered 503 ${response.json?.error?.code ?? ''}, trying again (${attempt})`)
    await sleep(500 * attempt)
  }
}
const accountPassword = 'correct horse battery staple load test'

function websiteFor(stack, address) {
  return webBrowser(stack.instance, stack.origins.web, '/v1/auth/csrf', { 'x-forwarded-for': address })
}

function actionToken(message) {
  const match = message.text.match(/#token=([A-Za-z0-9_%-]+)/)
  assert.ok(match, 'the email carried no action link')
  return decodeURIComponent(match[1])
}

async function provisionLoadAccount(stack, binaries, legal, index) {
  const email = `load-${String(index).padStart(5, '0')}@example.com`
  const address = clientAddress(1000 + index)
  const output = stack.adminctl(binaries, ['invite', email])
  const link = new URL(output.match(/https?:\/\/\S+/)[0])
  const website = websiteFor(stack, address)
  await website.protect()
  expectStatus(await website.call('POST', '/v1/auth/register', {
    json: { email, password: accountPassword, inviteCode: link.searchParams.get('invite'), termsAccepted: true, termsVersion: legal.terms, privacyAcknowledged: true, privacyVersion: legal.privacy, work: await proveWork(website) },
  }), 202, `register ${email}`)
  const message = await stack.mailbox.waitFor(email, 'Verify your Sesame account email', 180)
  expectStatus(await website.call('POST', '/v1/auth/email/verification/confirm', { json: { token: actionToken(message), password: accountPassword } }), 200, `verify ${email}`)
  const session = websiteFor(stack, address)
  await session.protect()
  expectStatus(await session.call('POST', '/v1/auth/login', { json: { email, password: accountPassword } }), 200, `sign in ${email}`)
  expectStatus(await session.call('POST', '/v1/account/reauthenticate', { json: { password: accountPassword } }), 204, `confirm ${email}`)
  const code = expectStatus(await session.call('POST', '/v1/account/desktop-link'), 201, `link code ${email}`).json.code
  const linked = expectStatus(await request(stack.instance, 'POST', '/v1/desktop/link', { json: { code, deviceName: `Load desktop ${index}` }, headers: { 'x-forwarded-for': address } }), 201, `link ${email}`)
  const device = syncDevice(`syncLoad${String(index).padStart(11, '0')}`, linked.json.accessToken)
  const vaultId = `vaultLoad${String(index).padStart(11, '0')}`
  const entry = signDeviceListEntry(device, {
    vaultId, index: 1, previousDigest: '', kind: 'create', signerDeviceId: device.id, subjectDeviceId: device.id,
    subjectSigningKey: device.signingKey, subjectPackageKey: randomBase64url(32), sealedLabel: randomBase64url(48), epochAfter: 1, snapshotFloor: 0,
  })
  const account = { email, address, device, vaultId, entry, revision: 0, digest: '' }
  expectStatus(await retryUnavailable('vaultRetries', `create vault ${email}`, () => request(stack.instance, 'POST', '/v1/sync/vault', { ...withAddress(signedCall(device, 'POST', '/v1/sync/vault', { entry }), address) })), 201, `create vault ${email}`)
  const uploaded = await retryUnavailable('uploadRetries', `first upload ${email}`, () => upload(stack, account, randomBytes(2048)))
  assert.equal(uploaded.status, 201, `first upload for ${email} answered ${uploaded.status} ${uploaded.text}`)
  return account
}

function withAddress(call, address) {
  return { ...call, headers: { ...call.headers, 'x-forwarded-for': address } }
}

async function upload(stack, account, ciphertext, timeout = 120000) {
  const revision = account.revision + 1
  const header = signHeader(account.device, headerFor({
    vaultId: account.vaultId, signer: account.device, revision, previousDigest: account.digest,
    deviceListIndex: 1, deviceListDigest: deviceListDigest(account.entry), ciphertext,
  }))
  const call = withAddress(signedCall(account.device, 'POST', '/v1/sync/snapshots', { header, ciphertext: ciphertext.toString('base64url') }), account.address)
  const response = await request(stack.instance, 'POST', '/v1/sync/snapshots', { ...call, timeout })
  if (response.status === 201) {
    account.revision = revision
    account.digest = headerDigest(header)
  }
  return response
}

async function provisionAll(stack, binaries, legal, count, report) {
  const accounts = []
  let next = 0
  const worker = async () => {
    while (next < count) {
      const index = next
      next += 1
      accounts[index] = await provisionLoadAccount(stack, binaries, legal, index)
    }
  }
  await report.check(`${count} fictional accounts register, verify, link a desktop and create a vault`, async () => {
    await Promise.all(Array.from({ length: Math.min(8, count) }, worker))
  })
  return accounts
}

async function timed(recorder, group, run) {
  const started = performance.now()
  let status
  try {
    const response = await run()
    status = response.status
    const code = response.json?.error?.code
    if (status >= 400 && typeof code === 'string' && /^[a-z_]{1,64}$/.test(code)) status = `${status}:${code}`
  } catch (error) {
    status = /timed out/.test(String(error?.message)) ? 'timeout' : `error-${error?.code ?? 'unknown'}`
  }
  recorder.record(group, status, performance.now() - started, performance.now())
  return status
}

async function poll(stack, account, recorder) {
  for (const step of quietPoll({ deviceListIndex: 1, revision: account.revision })) {
    const headers = { 'x-forwarded-for': account.address }
    if (step.auth) headers.authorization = `Sesame ${account.device.token}`
    await timed(recorder, step.group, () => request(stack.instance, step.method, step.path, { headers, timeout: 20000 }))
  }
}

async function paced(rate, seconds, task) {
  const offsets = schedule(rate, seconds)
  const started = performance.now()
  const running = []
  for (const [index, offset] of offsets.entries()) {
    const wait = started + offset - performance.now()
    if (wait > 0) await sleep(wait)
    running.push(task(index))
  }
  await Promise.all(running)
  const remaining = started + seconds * 1000 - performance.now()
  if (remaining > 0) await sleep(remaining)
}

function startSampler(stack, binaries) {
  const child = spawn(binaries.pgsample, [], { env: { ...process.env, DATABASE_URL: stack.databaseUrl() }, stdio: ['ignore', 'pipe', 'pipe'] })
  let buffer = ''
  let errors = ''
  const samples = []
  child.stderr.on('data', (chunk) => { errors = `${errors}${chunk}`.slice(-2000) })
  child.stdout.on('data', (chunk) => {
    buffer += chunk
    for (let end = buffer.indexOf('\n'); end >= 0; end = buffer.indexOf('\n')) {
      const line = buffer.slice(0, end)
      buffer = buffer.slice(end + 1)
      if (line.trim()) samples.push(JSON.parse(line))
    }
  })
  return {
    window() {
      const from = samples.length
      return () => samples.slice(Math.max(0, from - 1))
    },
    lastError() {
      return errors.trim().split('\n').pop() ?? ''
    },
    stop() {
      child.kill('SIGTERM')
    },
  }
}

function residentMiB(pid) {
  let status
  try {
    status = readFileSync(`/proc/${pid}/status`, 'utf8')
  } catch {
    return null
  }
  const match = status.match(/^VmRSS:\s+(\d+) kB/m)
  return match ? Math.round(Number(match[1]) / 1024) : null
}

async function measure(stack, sampler, name, description, allowed, run) {
  const recorder = new Recorder()
  const read = sampler.window()
  let peakRss = residentMiB(stack.servers[0].pid)
  const watcher = setInterval(() => {
    const current = residentMiB(stack.servers[0].pid)
    if (current !== null) peakRss = Math.max(peakRss ?? 0, current)
  }, 200)
  const from = performance.now()
  try {
    await run(recorder)
  } finally {
    clearInterval(watcher)
  }
  const to = performance.now()
  await sleep(1200)
  const samples = read()
  const first = samples[0]
  const last = samples.at(-1)
  const summary = recorder.summary({ from, to })
  const problems = unexpectedStatuses(summary, allowed)
  const measured = samples.length >= 2
  if (!measured) problems.push(`the database was not sampled during the phase${sampler.lastError() ? ` (${sampler.lastError()})` : ''}`)
  if (peakRss === null) problems.push('the API memory could not be read during the phase')
  return {
    name,
    description,
    summary,
    problems,
    server: {
      peakRssMiB: peakRss,
      peakActive: measured ? Math.max(...samples.map((sample) => sample.active)) : null,
      peakLockWaits: measured ? Math.max(...samples.map((sample) => sample.lockWaits)) : null,
      rollbacks: measured ? last.xactRollback - first.xactRollback : null,
      deadlocks: measured ? last.deadlocks - first.deadlocks : null,
    },
  }
}

const pollAllowed = { capabilities: [200], 'sync state': [200], 'device list': [200], headers: [200], checkpoints: [200] }

async function main(options, report) {
  const levels = options.levels.split(',').map((value) => Number(value.trim()))
  for (const level of levels) assert.ok(Number.isInteger(level) && level > 0, '--levels must list whole numbers of accounts')
  assert.ok(options['upload-mib'] <= 10, '--upload-mib must be at most 10, the Sync limit')
  const highestRate = Math.max(...levels.map((level) => pollsPerSecond(level, options['poll-interval'])))
  const accountCount = Math.max(options.uploads, Math.ceil(highestRate / pollsPerDevicePerSecond), 8)
  const startedAt = new Date().toISOString()
  const stack = await startStack({
    label: 'load',
    apiSettings: { SESAME_TRUSTED_PROXIES: '127.0.0.1/32', GOMAXPROCS: String(options.cpus), GOMEMLIMIT: '800MiB' },
  })
  const result = { startedAt, options, accounts: accountCount, provisioning, phases: [] }
  let sampler
  let apiLog = ''
  try {
    const binaries = await report.check('cmd/api, cmd/migrate, cmd/adminctl and the database sampler build', async () => {
      stack.buildDatabaseHelper(repositoryRoot)
      const built = stack.build(repositoryRoot, 'load')
      built.pgsample = join(stack.root, 'bin', 'load', 'pgsample')
      mustRun('go', ['build', '-trimpath', '-o', built.pgsample, './internal/testdb/pgsample'], { cwd: repositoryRoot, env: { ...process.env, CGO_ENABLED: '0' } })
      return built
    })
    stack.createDatabase()
    stack.migrate(binaries)
    await stack.startApi(binaries)
    const legal = legalVersions(repositoryRoot)
    const context = await provisionAccount(stack, { binaries, legal, report })
    await turnSyncOn(stack, context, { report })
    const accounts = await provisionAll(stack, binaries, legal, accountCount, report)
    sampler = startSampler(stack, binaries)
    result.machine = `Run on ${cpus().length} CPU threads (${cpus()[0]?.model ?? 'unknown'}) with ${Math.round(totalmem() / 2 ** 30)} GiB of memory. The API had GOMAXPROCS=${options.cpus} and GOMEMLIMIT=800MiB, and PostgreSQL ran on the same machine without limits. ${accountCount} accounts carried the load, each with its own address in 198.18.0.0/15.`

    for (const level of levels) {
      const rate = pollsPerSecond(level, options['poll-interval'])
      const phase = await measure(stack, sampler, `Polling for ${level} synced accounts`,
        `${rate.toFixed(1)} quiet polls a second, ${(rate * 5).toFixed(0)} requests a second, as if ${level} desktops polled every ${options['poll-interval']} seconds.`,
        pollAllowed, (recorder) => paced(rate, options.seconds, (index) => poll(stack, accounts[index % accounts.length], recorder)))
      result.phases.push(phase)
      console.log(`ok - polling for ${level} accounts: ${phase.summary.perSecond} requests a second, ${phase.problems.length} problems`)
    }

    const baseRate = pollsPerSecond(levels[0], options['poll-interval'])
    const transfer = await measure(stack, sampler, 'Transfers at the size limit',
      `${options.uploads} uploads of ${options['upload-mib']} MiB at once, each from the next account in turn, for ${options.seconds} seconds, while polling continues for ${levels[0]} accounts.`,
      { ...pollAllowed, upload: [201, 503] }, async (recorder) => {
        const deadline = performance.now() + options.seconds * 1000
        const bytes = Math.floor(options['upload-mib'] * 1024 * 1024)
        let nextUploader = 0
        const uploading = new Set()
        const idleAccount = () => {
          for (let step = 0; step < accounts.length; step += 1) {
            const account = accounts[(nextUploader + step) % accounts.length]
            if (!uploading.has(account)) {
              nextUploader += step + 1
              return account
            }
          }
          return null
        }
        await Promise.all([
          ...Array.from({ length: options.uploads }, async () => {
            while (performance.now() < deadline) {
              const account = idleAccount()
              if (account === null) {
                await sleep(50)
                continue
              }
              uploading.add(account)
              try {
                await timed(recorder, 'upload', () => upload(stack, account, randomBytes(bytes)))
              } finally {
                uploading.delete(account)
              }
            }
          }),
          paced(baseRate, options.seconds, (index) => poll(stack, accounts[(index + options.uploads) % accounts.length], recorder)),
        ])
      })
    result.phases.push(transfer)
    console.log(`ok - transfers: ${transfer.summary.groups.upload?.requests ?? 0} uploads, peak API memory ${transfer.server.peakRssMiB} MiB`)

    const storm = await measure(stack, sampler, 'Sign-in storm',
      `${options['sign-ins']} correct sign-ins spread over ${options.seconds} seconds from different addresses, while polling continues for ${levels[0]} accounts.`,
      { ...pollAllowed, 'sign-in': [200, 503] }, async (recorder) => {
        await Promise.all([
          paced(options['sign-ins'] / options.seconds, options.seconds, async (index) => {
            const account = accounts[index % accounts.length]
            const browser = websiteFor(stack, clientAddress(60000 + index))
            try {
              await browser.protect()
            } catch {
              recorder.record('csrf', 'error', 0, performance.now())
              return
            }
            await timed(recorder, 'sign-in', () => browser.call('POST', '/v1/auth/login', { json: { email: account.email, password: accountPassword } }))
          }),
          paced(baseRate, options.seconds, (index) => poll(stack, accounts[index % accounts.length], recorder)),
        ])
      })
    result.phases.push(storm)
    console.log(`ok - sign-in storm: ${JSON.stringify(storm.summary.groups['sign-in']?.statuses ?? {})}`)

    const flood = await measure(stack, sampler, 'Refused-client flood',
      `${options['flood-rate']} requests a second with unknown device tokens from 4 addresses, while polling continues for ${levels[0]} accounts.`,
      { ...pollAllowed, refused: [401, 429] }, async (recorder) => {
        await Promise.all([
          paced(options['flood-rate'], options.seconds, (index) => timed(recorder, 'refused', () => request(stack.instance, 'GET', '/v1/sync/state', {
            headers: { authorization: `Sesame ${randomBase64url(32)}`, 'x-forwarded-for': clientAddress(90000 + (index % 4)) }, timeout: 20000,
          }))),
          paced(baseRate, options.seconds, (index) => poll(stack, accounts[index % accounts.length], recorder)),
        ])
      })
    result.phases.push(flood)
    console.log(`ok - flood: ${JSON.stringify(flood.summary.groups.refused?.statuses ?? {})}`)
  } catch (error) {
    for (const server of stack.servers) console.error(`--- API log ---\n${redact(server.log().slice(-4000))}`)
    throw error
  } finally {
    sampler?.stop()
    apiLog = stack.servers.map((server) => redact(server.log())).join('\n')
    await stack.close()
  }
  const out = resolve(options.out)
  mkdirSync(out, { recursive: true })
  const stamp = startedAt.replaceAll(/[-:]/g, '').replace(/\..+$/, '')
  writeFileSync(join(out, `load-${stamp}.json`), `${JSON.stringify(result, null, 2)}\n`)
  writeFileSync(join(out, `load-${stamp}.md`), markdownReport(result))
  writeFileSync(join(out, `load-${stamp}-api.log`), apiLog)
  console.log(`Wrote ${join(out, `load-${stamp}.md`)}`)
  return result
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  let options
  try {
    options = parseOptions(process.argv.slice(2), defaults)
  } catch (error) {
    console.error(`${error.message}\n\n${usage}`)
    process.exit(2)
  }
  const report = reporter()
  try {
    const result = await main(options, report)
    const problems = result.phases.flatMap((phase) => phase.problems.map((problem) => `${phase.name}: ${problem}`))
    if (problems.length > 0) {
      console.error(`The load run found unexpected answers:\n${problems.join('\n')}`)
      process.exitCode = 1
    }
  } catch (error) {
    console.error(`Hosted load run failed: ${describeFailure(error)}`)
    process.exitCode = 1
  }
}
