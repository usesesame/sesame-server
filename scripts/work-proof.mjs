import { createHash } from 'node:crypto'
import { expectStatus } from './selfhost-client.mjs'

export function solveWork(challenge, bits) {
  for (let counter = 0; counter < 2 ** 32; counter += 1) {
    const digest = createHash('sha256').update(`${challenge}.${counter}`).digest()
    let zeros = 0
    for (const value of digest) {
      if (value === 0) {
        zeros += 8
        continue
      }
      zeros += Math.clz32(value) - 24
      break
    }
    if (zeros >= bits) return String(counter)
  }
  throw new Error('no solution')
}

export async function proveWork(website, purpose = 'register') {
  const response = await website.call('POST', '/v1/auth/work-challenge', { json: { purpose } })
  if (response.status === 404) return undefined
  const issued = expectStatus(response, 200, `${purpose} work challenge`).json
  if (!issued.required) return undefined
  return { challenge: issued.challenge, counter: solveWork(issued.challenge, issued.bits) }
}
