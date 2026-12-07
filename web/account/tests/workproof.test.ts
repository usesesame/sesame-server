import { afterEach, beforeEach, expect, test, vi } from 'vitest'

vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: 'https://api.test.invalid' }))

import { proveWork } from '../src/lib/workproof'

class FakeWorker {
  static made: FakeWorker[] = []
  onmessage: ((event: MessageEvent) => void) | null = null
  onerror: (() => void) | null = null
  posted: unknown
  terminated = false
  constructor(public url: URL, public options: WorkerOptions) {
    FakeWorker.made.push(this)
  }
  postMessage(data: unknown) {
    this.posted = data
  }
  terminate() {
    this.terminated = true
  }
}

const fetchMock = vi.fn()

beforeEach(() => {
  FakeWorker.made = []
  fetchMock.mockReset()
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return new Response(JSON.stringify({ token: 'csrf-test' }), { status: 200 })
    return new Response(JSON.stringify({ required: true, challenge: 'v1.register.fixture', bits: 4 }), { status: 200 })
  })
  vi.stubGlobal('fetch', fetchMock)
  vi.stubGlobal('Worker', FakeWorker)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

async function madeWorker(): Promise<FakeWorker> {
  await vi.waitFor(() => expect(FakeWorker.made).toHaveLength(1))
  return FakeWorker.made[0]
}

test('solves in a module worker and stops it after the answer', async () => {
  const proof = proveWork('register')
  const worker = await madeWorker()
  expect(worker.options.type).toBe('module')
  expect(worker.posted).toEqual({ challenge: 'v1.register.fixture', bits: 4 })
  worker.onmessage?.({ data: { counter: '42' } } as MessageEvent)
  await expect(proof).resolves.toEqual({ challenge: 'v1.register.fixture', counter: '42' })
  expect(worker.terminated).toBe(true)
})

test('an abort stops the worker and rejects', async () => {
  const controller = new AbortController()
  const proof = proveWork('register', controller.signal)
  const worker = await madeWorker()
  controller.abort()
  await expect(proof).rejects.toMatchObject({ name: 'AbortError' })
  expect(worker.terminated).toBe(true)
})

test('a broken worker falls back to the main thread', async () => {
  const proof = proveWork('register')
  const worker = await madeWorker()
  worker.onerror?.()
  const result = await proof
  expect(worker.terminated).toBe(true)
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(`v1.register.fixture.${result!.counter}`)))
  expect(digest[0] >> 4).toBe(0)
})

test('an abort before solving starts makes no worker', async () => {
  const controller = new AbortController()
  controller.abort()
  await expect(proveWork('register', controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
  expect(FakeWorker.made).toHaveLength(0)
})
