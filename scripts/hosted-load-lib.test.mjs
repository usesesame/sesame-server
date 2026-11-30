import assert from 'node:assert/strict'
import test from 'node:test'
import { Recorder, clientAddress, markdownReport, parseOptions, percentile, pollsPerSecond, quietPoll, schedule, unexpectedStatuses } from './hosted-load-lib.mjs'

test('client addresses stay inside the benchmarking network and never repeat', () => {
  assert.equal(clientAddress(0), '198.18.0.1')
  assert.equal(clientAddress(255), '198.18.1.0')
  assert.equal(clientAddress(65534), '198.18.255.255')
  assert.equal(clientAddress(65535), '198.19.0.0')
  assert.equal(clientAddress(2 ** 17 - 3), '198.19.255.254')
  assert.throws(() => clientAddress(2 ** 17 - 2), /outside/)
  assert.throws(() => clientAddress(-1), /outside/)
  assert.throws(() => clientAddress(1.5), /outside/)
  const seen = new Set()
  for (let index = 0; index < 70000; index += 1) seen.add(clientAddress(index))
  assert.equal(seen.size, 70000)
})

test('a quiet poll makes the five reads a desktop makes against the hosted service', () => {
  const steps = quietPoll({ deviceListIndex: 3, revision: 7 })
  assert.deepEqual(steps.map((step) => `${step.method} ${step.path}`), [
    'GET /v1/capabilities',
    'GET /v1/sync/state',
    'GET /v1/sync/device-list?after=3',
    'GET /v1/sync/headers?after=7',
    'GET /v1/sync/checkpoints',
  ])
  assert.deepEqual(steps.map((step) => step.auth), [false, true, true, true, true])
})

test('the rate follows from the accounts and the poll interval', () => {
  assert.equal(pollsPerSecond(10000, 300), 10000 / 300)
  assert.throws(() => pollsPerSecond(0, 300), /positive/)
  assert.throws(() => pollsPerSecond(100, 0), /positive/)
})

test('the schedule spreads the requests evenly over the phase', () => {
  const offsets = schedule(4, 2)
  assert.deepEqual(offsets, [0, 250, 500, 750, 1000, 1250, 1500, 1750])
  assert.equal(schedule(0.1, 1).length, 1)
  assert.equal(schedule(33.3, 30).length, 999)
  assert.throws(() => schedule(0, 10), /positive/)
})

test('percentiles use the nearest rank', () => {
  const sorted = Array.from({ length: 100 }, (_, index) => index + 1)
  assert.equal(percentile(sorted, 0.5), 50)
  assert.equal(percentile(sorted, 0.95), 95)
  assert.equal(percentile(sorted, 0.99), 99)
  assert.equal(percentile(sorted, 1), 100)
  assert.equal(percentile([7], 0.99), 7)
  assert.equal(percentile([], 0.5), null)
})

test('the recorder groups latencies and statuses and reports the achieved rate', () => {
  const recorder = new Recorder()
  for (let index = 0; index < 10; index += 1) recorder.record('sync state', 200, index + 1, 1000 + index * 100)
  recorder.record('sync state', 503, 50, 2000)
  recorder.record('upload', 'timeout', 20000, 2000)
  const summary = recorder.summary()
  assert.equal(summary.requests, 12)
  assert.deepEqual(summary.groups['sync state'].statuses, { 200: 10, 503: 1 })
  assert.equal(summary.groups['sync state'].p50, 6)
  assert.equal(summary.groups['sync state'].max, 50)
  assert.deepEqual(summary.groups.upload.statuses, { timeout: 1 })
  assert.ok(summary.seconds > 0 && summary.perSecond > 0)
  assert.deepEqual(new Recorder().summary(), { requests: 0, seconds: 0, perSecond: 0, groups: {} })
  const reversed = new Recorder()
  reversed.record('upload', 201, 100, 200)
  reversed.record('upload', 201, 1000, 1000)
  assert.equal(reversed.summary().seconds, 1)
  const spanned = new Recorder()
  spanned.record('sync state', 200, 5, 10)
  assert.equal(spanned.summary({ from: 0, to: 30000 }).seconds, 30)
  assert.equal(spanned.summary({ from: 0, to: 30000 }).perSecond, 0)
  assert.equal(new Recorder().summary({ from: 0, to: 2000 }).seconds, 2)
})

test('any status outside the allowed list is reported', () => {
  const recorder = new Recorder()
  recorder.record('sync state', 200, 3, 10)
  recorder.record('sync state', 429, 3, 11)
  recorder.record('refused', 401, 1, 12)
  recorder.record('refused', 'error', 1, 13)
  recorder.record('refused', '429:rate_limited', 1, 14)
  const problems = unexpectedStatuses(recorder.summary(), { 'sync state': [200], refused: [401, 429] })
  assert.deepEqual(problems, ['refused answered error 1 times', 'sync state answered 429 1 times'])
  assert.deepEqual(unexpectedStatuses(recorder.summary(), { '*': [200, 401, 429] }), ['refused answered error 1 times'])
})

test('options accept only known names with positive numbers', () => {
  const defaults = { seconds: 30, levels: '10000' }
  assert.deepEqual(parseOptions(['--seconds', '5', '--levels', '2000,4000'], defaults), { seconds: 5, levels: '2000,4000' })
  assert.throws(() => parseOptions(['--seconds', '0'], defaults), /positive/)
  assert.throws(() => parseOptions(['--seconds', 'many'], defaults), /positive/)
  assert.throws(() => parseOptions(['--secs', '5'], defaults), /unknown option/)
  assert.throws(() => parseOptions(['--seconds'], defaults), /needs a value/)
  assert.throws(() => parseOptions(['seconds'], defaults), /unexpected argument/)
})

test('the Markdown report lists every phase with its server figures and problems', () => {
  const recorder = new Recorder()
  recorder.record('sync state', 200, 4, 100)
  const report = markdownReport({
    startedAt: '2026-11-30T15:00:00.000Z',
    machine: 'Run on a fictional machine.',
    phases: [{
      name: 'Polling for 10000 synced accounts', description: 'Fictional.', summary: recorder.summary(), problems: ['sync state answered 500 1 times'],
      server: { peakRssMiB: 120, peakActive: 4, peakLockWaits: 0, rollbacks: 2, deadlocks: 0 },
    }],
  })
  assert.match(report, /^# Hosted load run 2026-11-30T15:00:00.000Z/)
  assert.match(report, /## Polling for 10000 synced accounts/)
  assert.match(report, /\| sync state \| 1 \| 4 \| 4 \| 4 \| 4 \| 200: 1 \|/)
  assert.match(report, /API peak resident memory 120 MiB/)
  const unmeasured = markdownReport({ startedAt: 'x', machine: 'm', phases: [{ name: 'P', description: 'D', summary: recorder.summary(), problems: [], server: { peakRssMiB: null, peakActive: null, peakLockWaits: null, rollbacks: null, deadlocks: null } }] })
  assert.match(unmeasured, /API memory was not measured\. The database was not measured\./)
  assert.match(report, /Unexpected: sync state answered 500 1 times\./)
  assert.doesNotMatch(report, /While the accounts were set up/)
  const withRetries = markdownReport({ startedAt: 'x', machine: 'm', provisioning: { vaultRetries: 3, uploadRetries: 0 }, phases: [] })
  assert.match(withRetries, /vault creation answered 503 3 times and the first upload 0 times/)
})
