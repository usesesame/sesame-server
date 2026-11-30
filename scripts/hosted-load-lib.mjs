export const BENCHMARK_NETWORK = '198.18.0.0/15'
const BENCHMARK_HOSTS = 2 ** 17 - 2

export function clientAddress(index) {
  if (!Number.isInteger(index) || index < 0 || index >= BENCHMARK_HOSTS) {
    throw new Error(`client index ${index} is outside the ${BENCHMARK_HOSTS} addresses of ${BENCHMARK_NETWORK}`)
  }
  const value = index + 1
  return `198.${18 + (value >> 16)}.${(value >> 8) & 255}.${value & 255}`
}

export function quietPoll({ deviceListIndex, revision }) {
  return [
    { group: 'capabilities', method: 'GET', path: '/v1/capabilities', auth: false },
    { group: 'sync state', method: 'GET', path: '/v1/sync/state', auth: true },
    { group: 'device list', method: 'GET', path: `/v1/sync/device-list?after=${deviceListIndex}`, auth: true },
    { group: 'headers', method: 'GET', path: `/v1/sync/headers?after=${revision}`, auth: true },
    { group: 'checkpoints', method: 'GET', path: '/v1/sync/checkpoints', auth: true },
  ]
}

export function pollsPerSecond(syncedAccounts, pollIntervalSeconds) {
  if (!(syncedAccounts > 0) || !(pollIntervalSeconds > 0)) throw new Error('accounts and the poll interval must be positive')
  return syncedAccounts / pollIntervalSeconds
}

export function schedule(ratePerSecond, durationSeconds) {
  if (!(ratePerSecond > 0) || !(durationSeconds > 0)) throw new Error('the rate and the duration must be positive')
  const count = Math.max(1, Math.round(ratePerSecond * durationSeconds))
  const gap = 1000 / ratePerSecond
  return Array.from({ length: count }, (_, index) => Math.round(index * gap))
}

export function percentile(sorted, fraction) {
  if (sorted.length === 0) return null
  if (fraction <= 0) return sorted[0]
  if (fraction >= 1) return sorted[sorted.length - 1]
  return sorted[Math.min(sorted.length - 1, Math.ceil(fraction * sorted.length) - 1)]
}

export class Recorder {
  constructor() {
    this.samples = new Map()
    this.statuses = new Map()
    this.started = null
    this.ended = null
  }

  begin(now) {
    this.started = this.started === null ? now : Math.min(this.started, now)
  }

  record(group, status, milliseconds, now) {
    this.begin(now - milliseconds)
    this.ended = Math.max(this.ended ?? now, now)
    if (!this.samples.has(group)) this.samples.set(group, [])
    this.samples.get(group).push(milliseconds)
    const key = `${group} ${status}`
    this.statuses.set(key, (this.statuses.get(key) ?? 0) + 1)
  }

  summary(span = null) {
    const groups = {}
    let total = 0
    for (const [group, values] of [...this.samples].sort(([left], [right]) => left.localeCompare(right))) {
      const sorted = [...values].sort((left, right) => left - right)
      total += sorted.length
      const statuses = {}
      for (const [key, count] of this.statuses) {
        const separator = key.lastIndexOf(' ')
        if (key.slice(0, separator) === group) statuses[key.slice(separator + 1)] = count
      }
      groups[group] = {
        requests: sorted.length,
        p50: round(percentile(sorted, 0.5)),
        p95: round(percentile(sorted, 0.95)),
        p99: round(percentile(sorted, 0.99)),
        max: round(sorted[sorted.length - 1]),
        statuses,
      }
    }
    const from = span ? span.from : this.started
    const to = span ? span.to : this.ended
    const seconds = from === null || total === 0 && !span ? 0 : Math.max(0.001, (to - from) / 1000)
    return { requests: total, seconds: round(seconds), perSecond: seconds === 0 ? 0 : round(total / seconds), groups }
  }
}

function round(value) {
  return value === null || value === undefined ? null : Math.round(value * 10) / 10
}

export function unexpectedStatuses(summary, allowed) {
  const problems = []
  for (const [group, details] of Object.entries(summary.groups)) {
    const accepted = allowed[group] ?? allowed['*'] ?? []
    for (const [status, count] of Object.entries(details.statuses)) {
      if (!accepted.includes(Number(String(status).split(':')[0]))) problems.push(`${group} answered ${status} ${count} times`)
    }
  }
  return problems
}

export function parseOptions(argv, defaults) {
  const options = { ...defaults }
  for (let index = 0; index < argv.length; index += 1) {
    const argument = argv[index]
    if (!argument.startsWith('--')) throw new Error(`unexpected argument ${argument}`)
    const name = argument.slice(2)
    if (!Object.hasOwn(defaults, name)) throw new Error(`unknown option --${name}`)
    const value = argv[index + 1]
    if (value === undefined) throw new Error(`--${name} needs a value`)
    index += 1
    if (typeof defaults[name] === 'number') {
      const number = Number(value)
      if (!Number.isFinite(number) || number <= 0) throw new Error(`--${name} must be a positive number`)
      options[name] = number
    } else {
      options[name] = value
    }
  }
  return options
}

export function markdownReport(result) {
  const lines = [`# Hosted load run ${result.startedAt}`, '', result.machine, '']
  if (result.provisioning && (result.provisioning.vaultRetries > 0 || result.provisioning.uploadRetries > 0)) {
    lines.push(`While the accounts were set up, vault creation answered 503 ${result.provisioning.vaultRetries} times and the first upload ${result.provisioning.uploadRetries} times, and each was tried again.`, '')
  }
  for (const phase of result.phases) {
    lines.push(`## ${phase.name}`, '', phase.description, '')
    lines.push(`${phase.summary.requests} requests in ${phase.summary.seconds} s, ${phase.summary.perSecond} a second.`, '')
    lines.push('| Group | Requests | p50 ms | p95 ms | p99 ms | Max ms | Statuses |', '| --- | --- | --- | --- | --- | --- | --- |')
    for (const [group, details] of Object.entries(phase.summary.groups)) {
      const statuses = Object.entries(details.statuses).map(([status, count]) => `${status}: ${count}`).join(', ')
      lines.push(`| ${group} | ${details.requests} | ${details.p50} | ${details.p95} | ${details.p99} | ${details.max} | ${statuses} |`)
    }
    lines.push('')
    if (phase.server) {
      const memory = phase.server.peakRssMiB === null ? 'API memory was not measured.' : `API peak resident memory ${phase.server.peakRssMiB} MiB.`
      const database = phase.server.peakActive === null
        ? 'The database was not measured.'
        : `Database peak ${phase.server.peakActive} active connections and ${phase.server.peakLockWaits} waiting on a lock. ${phase.server.rollbacks} transactions rolled back and ${phase.server.deadlocks} deadlocks.`
      lines.push(`${memory} ${database}`, '')
    }
    lines.push(phase.problems.length === 0 ? 'No unexpected status.' : `Unexpected: ${phase.problems.join('; ')}.`, '')
  }
  return `${lines.join('\n')}\n`
}
