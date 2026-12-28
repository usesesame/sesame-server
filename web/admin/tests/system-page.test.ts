import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { OperationalSnapshot } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  const bindSessionCleanup = (path: string) => (body: unknown) => api.mutate(path, 'POST', body)
  return { APIError, bindSessionCleanup, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'
import { APIError } from '../src/lib/api'

const healthy: OperationalSnapshot = {
  api: { status: 'ready' }, version: { version: '1.2.3', commit: 'abc123' }, schema: { status: 'ready', version: '36' }, database: { status: 'ready', timedOut: false }, releasePipeline: { status: 'ready' }, artifactDelivery: { status: 'ready' }, emailOutbox: { status: 'ready', pending: 0, failed: 0 }, maintenance: { status: 'ready', lastRunAt: '2026-08-31T10:00:00Z' },
}

afterEach(() => { cleanup(); api.request.mockReset(); api.mutate.mockReset() })

function service(name: string) {
  return within(screen.getByRole('region', { name: 'Health' })).getByText(name).nextElementSibling?.textContent?.trim()
}

const healthLoaded = () => screen.findByText('API and database')

function admin() {
  return { id: 'ops', email: 'ops@example.invalid', role: 'ops', mfaVerified: true, suspended: false, createdAt: '', permissions: ['system:read'] }
}

test('loads the operational snapshot and mail configuration', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin() }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path === '/v1/admin/system/health') return healthy
    if (path === '/v1/admin/system/config') return { supportNotifyEmailConfigured: false, emailDeliveryConfigured: false }
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'System' }))
  expect(await screen.findByRole('status')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/system/health')
  expect(api.request).toHaveBeenCalledWith('/v1/admin/system/config')
  expect(await screen.findByText(/Staff notifications off/)).toBeTruthy()
})

test.each([
  [new APIError('unavailable', 503), 'System status is unavailable'],
  [new APIError('forbidden', 403), 'System access changed'],
])('shows a safe failure state', async (failure, message) => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin() }
    if (path === '/v1/admin/overview') return { overview: {} }
    if (path === '/v1/admin/system/health') throw failure
    return {}
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'System' }))
  expect((await screen.findByRole('alert')).textContent).toContain(message)
})

test('hides system navigation without permission', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: { ...admin(), permissions: [] } }
    if (path === '/v1/admin/overview') return { overview: {} }
    return {}
  })
  render(App)
  await screen.findByRole('heading', { name: 'Overview' })
  expect(screen.queryByRole('button', { name: 'System' })).toBeNull()
})

test('keeps health and queue failures independent and never requests mail config on overview', async () => {
  let failed = true
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: { ...admin(), role: 'super' } }
    if (path.endsWith('/overview')) return { overview: { openTickets: 0, unassignedTickets: 0, urgentTickets: 0 } }
    if (failed) throw new APIError('Unavailable', 503)
    return { ...healthy, maintenance: { status: 'not_run' }, database: { status: 'unavailable', timedOut: true } }
  })
  render(App)
  await screen.findByText('Health could not be checked.')
  expect(screen.getByRole('button', { name: '0 open tickets' })).toBeTruthy()
  failed = false
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('button', { name: /^API and database ?Database unavailable$/ })).toBeTruthy()
  expect(screen.getByRole('button', { name: /^Maintenance ?Not run$/ })).toBeTruthy()
  expect(screen.queryByText('Nothing needs you')).toBeNull()
  expect(api.request).not.toHaveBeenCalledWith('/v1/admin/system/config')
})

test('an earlier health check cannot replace a newer snapshot after returning to Overview', async () => {
  let resolve!: (value: OperationalSnapshot) => void
  let pending = true
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) throw new APIError('No overview.', 503)
    if (pending) return new Promise<OperationalSnapshot>((done) => { resolve = done })
    return healthy
  })
  render(App)
  await screen.findByText('Checking…')
  pending = false
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  await screen.findAllByText('Working')
  resolve({ ...healthy, api: { status: 'degraded' } })
  await new Promise((done) => setTimeout(done, 0))
  expect(screen.queryByText('API degraded')).toBeNull()
  expect(screen.getAllByText('Working').length).toBeGreaterThan(1)
  expect(screen.getByText('No overview.')).toBeTruthy()
})

test.each(['ops', 'billing'])('limits overview data for %s without system access', async (role) => {
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: { ...admin(), role, permissions: [] } }
    return { overview: { users: 100, activeAdminSessions: 3, openTickets: 2 }, numbersUnavailable: true }
  })
  render(App)
  await screen.findByRole('heading', { name: 'Overview' })
  expect(api.request).not.toHaveBeenCalledWith('/v1/admin/system/health')
  expect(screen.queryByText('Needs you')).toBeNull()
  expect(screen.queryByText(/open ticket/)).toBeNull()
  expect(screen.queryByText('Admin sessions')).toBeNull()
  if (role === 'billing') await screen.findByText('Account details')
  else expect(screen.queryByText('Account details')).toBeNull()
  expect(!!screen.queryByText('Charts could not be loaded.')).toBe(role === 'billing')
})

test('shows health during a slow overview and ignores its error after navigation', async () => {
  let reject!: (reason: Error) => void
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return new Promise((_, fail) => { reject = fail })
    if (path.endsWith('/health')) return { ...healthy, emailOutbox: { status: 'degraded', pending: 100, failed: 100 } }
    return { flags: [] }
  })
  render(App)
  await screen.findAllByText('100+ pending, 100+ failed')
  expect(screen.getByText('Loading…')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Feature flags' }))
  reject(new Error('Old totals failed'))
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.queryByRole('alert')).toBeNull()
})

test('refreshes Mail health and removes the report if access changes', async () => {
  let denied = false
  let delayed = false
  const report = () => ({
    ...healthy,
    mail: {
      environment: 'mail-test', freshForMs: 61000, sampledAt: new Date().toISOString(), stale: false,
      accountOutbox: { status: 'ready', pending: 0, failed: 0 },
      status: delayed ? 'degraded' : 'ready', checks: { mailboxDelivery: delayed ? 'degraded' : 'ready' },
      queued: delayed ? 2 : 0, overdueSeconds: delayed ? 87 : 0,
    },
  })
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (denied) throw new APIError('denied', 403)
    if (path.endsWith('/health')) return report()
    return { supportNotifyEmailConfigured: false, emailDeliveryConfigured: false }
  })
  render(App)
  await healthLoaded()
  vi.useFakeTimers()
  try {
    await fireEvent.click(screen.getByRole('button', { name: 'View system' }))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('0 queued')).toBeTruthy()
    expect(screen.getByText('Sender off')).toBeTruthy()
    delayed = true
    await vi.advanceTimersByTimeAsync(30000)
    expect(screen.getByText('2 queued, oldest 87 seconds overdue')).toBeTruthy()
    denied = true
    await vi.advanceTimersByTimeAsync(30000)
    expect(screen.getByRole('alert').textContent).toContain('System access changed')
    expect(screen.queryByText('Mailbox delivery')).toBeNull()
    expect(api.mutate).not.toHaveBeenCalled()
  } finally { vi.useRealTimers() }
})

test('a late account notification does not implicate mailbox delivery', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    return { ...healthy, mail: {
      environment: 'mail-test', status: 'ready', stale: false, freshForMs: 61000, sampledAt: new Date().toISOString(),
      checks: { mailboxDelivery: 'ready' }, accountOutbox: { status: 'degraded', pending: 1, failed: 0 },
    } }
  })
  render(App)
  await healthLoaded()
  expect(service('Account email')).toBe('Degraded')
  expect(service('Test Mail server')).toBe('Working')
  expect(screen.queryByText('Nothing needs you')).toBeNull()
})

test('a slow or failed configuration leaves both queues visible and recovers on refresh', async () => {
  let configStatus = 200
  let queued = 2
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/config')) {
      if (configStatus !== 200) {
        await new Promise(resolve => setTimeout(resolve, 1000))
        throw new APIError('Unavailable', configStatus)
      }
      return { supportNotifyEmailConfigured: false, emailDeliveryConfigured: false }
    }
    return { ...healthy, emailOutbox: { status: 'ready', pending: 4, failed: 0 }, mail: {
      environment: 'mail-test', status: 'ready', stale: false, freshForMs: 61000, sampledAt: new Date().toISOString(),
      checks: { mailboxDelivery: 'ready' }, queued, accountOutbox: { status: 'ready', pending: 4, failed: 0 },
    } }
  })
  render(App)
  await screen.findByRole('button', { name: 'System' })
  vi.useFakeTimers()
  try {
    await fireEvent.click(screen.getByRole('button', { name: 'System' }))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('Sender off')).toBeTruthy()
    configStatus = 503
    queued = 5
    await vi.advanceTimersByTimeAsync(30000)
    expect(screen.getByText('5 queued')).toBeTruthy()
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByText('Sender settings are unavailable.')).toBeTruthy()
    expect(screen.queryByText(/Sender off|Staff notifications|operating normally/)).toBeNull()
    expect(screen.getByText('5 queued')).toBeTruthy()
    expect(screen.getByText('4 pending, 0 failed')).toBeTruthy()
    configStatus = 200
    await vi.advanceTimersByTimeAsync(29000)
    expect(screen.getByText('Sender off')).toBeTruthy()
    expect(screen.queryByText('Sender settings are unavailable.')).toBeNull()
    configStatus = 403
    await vi.advanceTimersByTimeAsync(31000)
    expect(screen.getByRole('alert').textContent).toContain('System access changed')
    expect(screen.queryByText(/queued|pending|Sender off/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    const requests = api.request.mock.calls.length
    await vi.advanceTimersByTimeAsync(60000)
    expect(api.request.mock.calls).toHaveLength(requests)
  } finally { vi.useRealTimers() }
})

test('an earlier configuration response cannot override a new System visit', async () => {
  let reject!: (reason: Error) => void
  let first = true
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/health')) return healthy
    if (first) return new Promise((_, fail) => { reject = fail })
    return { emailDeliveryConfigured: false, supportNotifyEmailConfigured: false }
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'System' }))
  await screen.findByText('Service identity')
  first = false
  await fireEvent.click(screen.getByRole('button', { name: 'System' }))
  await screen.findByText('Sender off')
  reject(new APIError('Denied', 403))
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(screen.getByText('Sender off')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a late health response cannot undo a configuration access denial', async () => {
  let resolve!: (value: OperationalSnapshot) => void
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/health')) return new Promise<OperationalSnapshot>(done => { resolve = done })
    throw new APIError('Denied', 401)
  })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'System' }))
  await screen.findByText('System access changed')
  resolve(healthy)
  await new Promise(done => setTimeout(done, 0))
  expect(screen.getByText('System access changed')).toBeTruthy()
  expect(screen.queryByText('Service identity')).toBeNull()
})

test('a failed refresh clears monitored counts and Retry resumes polling in place', async () => {
  let interrupted = false
  let pending = 3
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/config')) return { supportNotifyEmailConfigured: true, emailDeliveryConfigured: false }
    if (interrupted) throw new APIError('Unavailable', 503)
    return {
      ...healthy, emailOutbox: { status: 'not_configured', pending: 0, failed: 0 },
      mail: {
        environment: 'mail-test', status: 'ready', stale: false, freshForMs: 61000, sampledAt: new Date().toISOString(),
        checks: { mailboxDelivery: 'ready' }, accountOutbox: { status: 'degraded', pending, failed: 0 },
      },
    }
  })
  render(App)
  await healthLoaded()
  expect(service('Account email')).toBe('3 pending, 0 failed')
  vi.useFakeTimers()
  try {
    await fireEvent.click(screen.getByRole('button', { name: 'View system' }))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('3 pending, 0 failed')).toBeTruthy()
    interrupted = true
    await vi.advanceTimersByTimeAsync(30000)
    expect(screen.getByRole('alert').textContent).toContain('System status is unavailable')
    expect(screen.queryByText(/pending/)).toBeNull()
    interrupted = false
    pending = 1
    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByText('1 pending, 0 failed')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
    pending = 2
    await vi.advanceTimersByTimeAsync(30000)
    expect(screen.getByText('2 pending, 0 failed')).toBeTruthy()
  } finally { vi.useRealTimers() }
})

test.each([-120000, 120000])('Mail expires by elapsed time with a browser offset of %i ms', async (offset) => {
  const sampledAt = new Date().toISOString()
  vi.useFakeTimers()
  try {
    vi.setSystemTime(Date.parse(sampledAt) + offset)
    api.request.mockImplementation(async (path: string) => {
      if (path.endsWith('/me')) return { admin: admin() }
      if (path.endsWith('/overview')) return { overview: {} }
      if (path.endsWith('/config')) return { supportNotifyEmailConfigured: false, emailDeliveryConfigured: false }
      return {
        ...healthy, emailOutbox: { status: 'not_configured', pending: 0, failed: 0 },
        mail: {
          environment: 'mail-test', status: 'ready', sampledAt, stale: false, freshForMs: 1250,
          queued: 5, checks: { mailboxDelivery: 'ready' },
          accountOutbox: { status: 'degraded', pending: 3, failed: 0 },
        },
      }
    })
    render(App)
    await vi.advanceTimersByTimeAsync(0)
    expect(service('Account email')).toBe('3 pending, 0 failed')
    await vi.advanceTimersByTimeAsync(1250)
    expect(service('Test Mail server')).toBe('Unavailable')
    expect(screen.queryByText(/3 pending/)).toBeNull()
    await fireEvent.click(screen.getByRole('button', { name: 'View system' }))
    await vi.advanceTimersByTimeAsync(0)
    vi.setSystemTime(Date.parse(sampledAt) - offset)
    await vi.advanceTimersByTimeAsync(1249)
    expect(screen.getByText('5 queued')).toBeTruthy()
    await vi.advanceTimersByTimeAsync(1)
    expect(screen.getByText(/Mail status is stale/)).toBeTruthy()
    expect(screen.queryByText(/5 queued|3 pending/)).toBeNull()
  } finally { vi.useRealTimers() }
})

test('a late response cannot extend Mail freshness or replace the next reading', async () => {
  vi.useFakeTimers()
  try {
    let calls = 0
    api.request.mockImplementation(async (path: string) => {
      if (path.endsWith('/me')) return { admin: admin() }
      if (path.endsWith('/overview')) return { overview: {} }
      if (path.endsWith('/mail/health')) return { configured: false }
      const first = ++calls === 1
      if (first) await new Promise(resolve => setTimeout(resolve, 2000))
      return { ...healthy, mail: {
        environment: 'mail-test', status: 'ready', sampledAt: new Date().toISOString(),
        stale: false, freshForMs: first ? 1000 : 61000,
        accountOutbox: { status: 'ready', pending: 0, failed: 0 },
      } }
    })
    render(App)
    await vi.advanceTimersByTimeAsync(2000)
    expect(service('Test Mail server')).toBe('Unavailable')
    await vi.advanceTimersByTimeAsync(30000)
    expect(service('Test Mail server')).toBe('Working')
    expect(screen.getByText('Nothing needs you')).toBeTruthy()
    await vi.advanceTimersByTimeAsync(61000)
    expect(calls).toBe(4)
    expect(service('Test Mail server')).toBe('Working')
    expect(screen.getByText('Nothing needs you')).toBeTruthy()
  } finally { vi.useRealTimers() }
})

test.each([undefined, null, -1, 0, 61001, '60000', 0.5])('rejects a Mail lifetime of %s', async freshForMs => {
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    return { ...healthy, mail: {
      environment: 'mail-test', status: 'ready', sampledAt: new Date().toISOString(),
      stale: false, freshForMs, accountOutbox: { status: 'ready', pending: 0, failed: 0 },
    } }
  })
  render(App)
  await healthLoaded()
  expect(service('Test Mail server')).toBe('Unavailable')
  expect(screen.queryByText('Nothing needs you')).toBeNull()
})

test('leaving System releases the outstanding preview without retrying delivery', async () => {
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/health')) return { ...healthy, mail: {
      environment: 'mail-test', status: 'ready', sampledAt: new Date().toISOString(), freshForMs: 60000,
      retryAvailable: true, queued: 1, checks: { mailboxDelivery: 'ready' },
    } }
    return {}
  })
  api.mutate.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'fictional' })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'System' }))
  await fireEvent.click(await screen.findByText('Review retry'))
  await screen.findByText('Cancel')
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  expect(api.mutate).toHaveBeenCalledTimes(2)
  expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/system/mail-retry', 'POST', {
    action: 'cancel', environment: 'mail-test', confirmation: 'fictional',
  })
})

test('a failed automatic poll preserves Cancel when the same health sample returns', async () => {
  const sample = { ...healthy, mail: {
    environment: 'mail-test', status: 'ready', sampledAt: new Date().toISOString(), freshForMs: 60000,
    retryAvailable: true, queued: 1, checks: { mailboxDelivery: 'ready' },
  } }
  let unavailable = false
  api.request.mockImplementation(async (path: string) => {
    if (path.endsWith('/me')) return { admin: admin() }
    if (path.endsWith('/overview')) return { overview: {} }
    if (path.endsWith('/health')) {
      if (unavailable) throw new APIError('Unavailable', 503)
      return sample
    }
    return {}
  })
  api.mutate.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'fictional' })
  render(App)
  const system = await screen.findByRole('button', { name: 'System' })
  vi.useFakeTimers()
  try {
    await fireEvent.click(system)
    await vi.advanceTimersByTimeAsync(29000)
    await fireEvent.click(screen.getByText('Review retry'))
    unavailable = true
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByText('System status is unavailable')).toBeTruthy()
    expect((screen.getByText('Retry now') as HTMLButtonElement).disabled).toBe(true)
    unavailable = false
    await fireEvent.click(screen.getByText('Retry'))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.queryByText('System status is unavailable')).toBeNull()
    await fireEvent.click(screen.getByText('Cancel'))
    expect(api.mutate).toHaveBeenCalledTimes(2)
    expect(api.mutate).toHaveBeenLastCalledWith('/v1/admin/system/mail-retry', 'POST', {
      action: 'cancel', environment: 'mail-test', confirmation: 'fictional',
    }, expect.any(Object))
  } finally {
    vi.useRealTimers()
  }
})
