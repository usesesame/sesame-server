import { API_ROUTES, apiRequest, responseError } from './api'
import { findCounter } from './workproof-solve'

export type WorkPurpose = 'register' | 'username-check' | 'abuse-report'
export type WorkProof = { challenge: string; counter: string }

type IssuedWork = { required: boolean; challenge?: string; bits?: number }

export async function proveWork(purpose: WorkPurpose, signal?: AbortSignal): Promise<WorkProof | undefined> {
  const response = await apiRequest(API_ROUTES.workChallenge, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ purpose }),
  })
  if (!response.ok) throw await responseError(response)
  const issued = await response.json() as IssuedWork
  if (!issued.required) return undefined
  if (typeof issued.challenge !== 'string' || typeof issued.bits !== 'number' || issued.bits < 1 || issued.bits > 32) {
    throw new Error('The check could not be started.')
  }
  const counter = await solve(issued.challenge, issued.bits, signal)
  return { challenge: issued.challenge, counter }
}

function stopped(): Error {
  return new DOMException('The check was stopped.', 'AbortError')
}

function solve(challenge: string, bits: number, signal?: AbortSignal): Promise<string> {
  if (signal?.aborted) return Promise.reject(stopped())
  const onMainThread = () => findCounter(challenge, bits, () => signal?.aborted === true)
  if (typeof Worker === 'undefined') return onMainThread()
  return new Promise((resolve, reject) => {
    let worker: Worker
    try {
      worker = new Worker(new URL('./workproof.worker.ts', import.meta.url), { type: 'module' })
    } catch {
      onMainThread().then(resolve, reject)
      return
    }
    const abort = () => {
      worker.terminate()
      reject(stopped())
    }
    const finish = () => {
      worker.terminate()
      signal?.removeEventListener('abort', abort)
    }
    signal?.addEventListener('abort', abort, { once: true })
    worker.onmessage = (event: MessageEvent<{ counter?: string; error?: boolean }>) => {
      finish()
      if (typeof event.data.counter === 'string') resolve(event.data.counter)
      else reject(new Error('The check could not finish.'))
    }
    worker.onerror = () => {
      finish()
      onMainThread().then(resolve, reject)
    }
    worker.postMessage({ challenge, bits })
  })
}
