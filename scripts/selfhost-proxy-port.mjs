import { sleep } from './selfhost-client.mjs'
import { run } from './selfhost-docker.mjs'

const portInUse = /address already in use/i

export function portHolders(port) {
  const args = ['-Hantp', `sport = :${port}`]
  const named = run('sudo', ['-n', 'ss', ...args])
  const result = named.status === 0 ? named : run('ss', args)
  if (result.status !== 0) throw new Error(`ss exited ${result.status}: ${result.stderr}`)
  return result.stdout.trim()
}

export async function startOnFreePort({ port, start, remove, isRunning, logs, holders = () => portHolders(port), report = console.log, seconds = 60, interval = 500, settle = 3000 }) {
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
    while (isRunning() && Date.now() < settled) await sleep(Math.min(interval, settle))
    if (isRunning()) return
    const output = logs()
    if (!portInUse.test(output)) throw new Error(`the proxy stopped right after it started:\n${output}`)
    report(`port ${port} was taken while the proxy started:\n${holders() || 'ss shows no holder any more'}`)
    if (Date.now() >= deadline) throw new Error(`port ${port} was taken at every start for ${seconds} seconds`)
    remove()
    await sleep(interval)
  }
}
