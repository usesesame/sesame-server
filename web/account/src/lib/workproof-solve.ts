const encoder = new TextEncoder()
const BATCH = 256
export const MAX_ATTEMPTS = 1 << 28

function leadingZeroBits(bytes: Uint8Array): number {
  let count = 0
  for (const value of bytes) {
    if (value === 0) {
      count += 8
      continue
    }
    return count + Math.clz32(value) - 24
  }
  return count
}

export async function findCounter(challenge: string, bits: number, shouldStop: () => boolean = () => false): Promise<string> {
  for (let start = 0; start < MAX_ATTEMPTS; start += BATCH) {
    if (shouldStop()) throw new DOMException('The check was stopped.', 'AbortError')
    const sums = await Promise.all(
      Array.from({ length: BATCH }, (_, offset) => crypto.subtle.digest('SHA-256', encoder.encode(`${challenge}.${start + offset}`))),
    )
    for (let offset = 0; offset < BATCH; offset++) {
      if (leadingZeroBits(new Uint8Array(sums[offset])) >= bits) return String(start + offset)
    }
  }
  throw new Error('no solution')
}
