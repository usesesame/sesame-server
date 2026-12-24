import { sleep } from './selfhost-client.mjs'
import { run } from './selfhost-docker.mjs'

export const proxySettleMilliseconds = 5000

function runNamed(args, runCommand) {
  try {
    const result = runCommand('sudo', ['-n', 'ss', ...args])
    return result.status === 0 ? result : null
  } catch {
    return null
  }
}

export function portHolders(port, runCommand = run) {
  const args = ['-Hantp', 'exclude', 'time-wait', `sport = :${port}`]
  const result = runNamed(args, runCommand) ?? runCommand('ss', args)
  if (result.status !== 0) throw new Error(`ss exited ${result.status}: ${result.stderr}`)
  return result.stdout.trim()
}

export async function startOnFreePort({ port, start, remove, isRunning, logs, holders = () => portHolders(port), report = console.log, seconds = 60, interval = 500, settle = proxySettleMilliseconds }) {
  const portInUse = new RegExp(`:${port}\\b[^\\n]*address already in use`, 'i')
  const deadline = Date.now() + seconds * 1000
  let reported = ''
  for (;;) {
    const held = holders()
    if (held) {
      if (held !== reported) report(`port ${port} is taken, waiting:\n${held}`)
      reported = held
      if (Date.now() >= deadline) throw new Error(`port ${port} stayed taken for ${seconds} seconds by:\n${held}`)
      await sleep(interval)
      continue
    }
    start()
    const settled = Date.now() + settle
    let seen = ''
    while (isRunning() && Date.now() < settled) {
      seen = holders() || seen
      await sleep(interval)
    }
    if (isRunning()) return
    const output = logs()
    if (!portInUse.test(output)) throw new Error(`the proxy stopped right after it started:\n${output}`)
    report(`port ${port} was taken while the proxy started:\n${holders() || seen || 'ss shows no holder'}`)
    if (Date.now() >= deadline) throw new Error(`port ${port} was taken for ${seconds} seconds, the last time while the proxy started`)
    remove()
    await sleep(interval)
  }
}
