import { findCounter } from './workproof-solve'

self.onmessage = async (event: MessageEvent<{ challenge: string; bits: number }>) => {
  try {
    self.postMessage({ counter: await findCounter(event.data.challenge, event.data.bits) })
  } catch {
    self.postMessage({ error: true })
  }
}
