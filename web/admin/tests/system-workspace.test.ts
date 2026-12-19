import { cleanup, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import SystemWorkspace from '../src/lib/system/SystemWorkspace.svelte'
import type { OperationalSnapshot } from '../src/lib/types'

function snapshot(overrides: Partial<OperationalSnapshot> = {}): OperationalSnapshot {
  return {
    api: { status: 'ready' },
    version: { version: '1.2.3', commit: 'abc123' },
    schema: { status: 'ready', version: '36' },
    database: { status: 'ready', timedOut: false },
    releasePipeline: { status: 'ready' },
    artifactDelivery: { status: 'ready' },
    emailOutbox: { status: 'ready', pending: 2, failed: 0 },
    maintenance: { status: 'ready', lastRunAt: '2026-08-31T10:00:00Z' },
    ...overrides,
  }
}

beforeEach(() => vi.setSystemTime(new Date('2026-08-31T12:00:00Z')))
afterEach(() => { cleanup(); vi.useRealTimers() })

test('shows a healthy operational snapshot', () => {
  render(SystemWorkspace, { snapshot: snapshot(), failure: '' })
  expect(screen.getByRole('status').textContent).toContain('System is operating normally.')
  expect(screen.getByText('1.2.3')).toBeTruthy()
  expect(screen.getByText('2 pending, 0 failed')).toBeTruthy()
  expect(screen.getByText('Last ran 2 hours ago')).toBeTruthy()
  expect(screen.queryAllByRole('button')).toHaveLength(0)
})

test('names degraded dependencies and next actions', () => {
  render(SystemWorkspace, { snapshot: snapshot({ database: { status: 'unavailable', timedOut: true }, emailOutbox: { status: 'degraded', pending: 7, failed: 3 } }), failure: '' })
  expect(screen.getByRole('status').textContent).toContain('System needs attention.')
  expect(screen.getByText('Readiness check timed out')).toBeTruthy()
  expect(screen.getByText('Check PostgreSQL availability from protected operations.')).toBeTruthy()
  expect(screen.getByText('7 pending, 3 failed')).toBeTruthy()
  expect(screen.getByText('Check the email worker and failed deliveries.')).toBeTruthy()
})

test('shows an unavailable snapshot', () => {
  render(SystemWorkspace, { snapshot: null, failure: 'unavailable' })
  expect(screen.getByRole('alert').textContent).toContain('System status is unavailable')
  expect(screen.getByRole('alert').textContent).toContain('Check API readiness')
})

test('shows an unauthorized snapshot', () => {
  render(SystemWorkspace, { snapshot: null, failure: 'unauthorized' })
  expect(screen.getByRole('alert').textContent).toContain('System access changed')
  expect(screen.getByRole('alert').textContent).toContain('no longer has permission')
})

test('distinguishes capped mail counts from unavailable counts', () => {
  const view = render(SystemWorkspace, { snapshot: snapshot({ emailOutbox: { status: 'degraded', pending: 100, failed: 99 } }), failure: '' })
  expect(screen.getByText('100+ pending, 99 failed')).toBeTruthy()
  view.unmount()
  render(SystemWorkspace, { snapshot: snapshot({ emailOutbox: { status: 'unavailable', pending: 0, failed: 0 } }), failure: '' })
  expect(screen.queryByText('0 pending, 0 failed')).toBeNull()
})

test('keeps test delivery separate from account email and retires a stale reading', async () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-08-31T12:00:00Z'))
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'degraded', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { mailboxDelivery: 'degraded', disk: 'ready', certificates: 'ready' },
    queued: 100, overdueSeconds: 87, usedPercent: 42, certificateDays: 17,
  } }), mail: { emailDeliveryConfigured: false, supportNotifyEmailConfigured: false }, failure: '' })
  expect(screen.getByText('Account email')).toBeTruthy()
  expect(screen.getByText(/Sender off/)).toBeTruthy()
  expect(screen.getByText('Mailbox delivery')).toBeTruthy()
  expect(screen.getByText('100+ queued, oldest 87 seconds overdue')).toBeTruthy()
  expect(screen.getByText('42% used')).toBeTruthy()
  expect(screen.getByText('17 days until the first expiry')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('needs attention')
  await vi.advanceTimersByTimeAsync(61000)
  expect(screen.getByText(/Mail status is stale/)).toBeTruthy()
  expect(screen.queryByText(/100\+ queued/)).toBeNull()
})

test('missing Mail data never appears as an empty queue', () => {
  render(SystemWorkspace, { snapshot: snapshot({ mail: { environment: 'mail-test', status: 'unavailable', stale: false } }), failure: '' })
  expect(screen.getByText('Mail status is unavailable.')).toBeTruthy()
  expect(screen.queryByText('0 queued')).toBeNull()
  expect(screen.getByRole('status').textContent).toContain('needs attention')
})

test('names a failed service and keeps only the sample time when reporting stops', async () => {
  const sampledAt = new Date().toISOString()
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'degraded', stale: false, expiresAt: performance.now() + 61000, sampledAt,
    checks: { 'mail-engine': 'ready', postgres: 'degraded', 'mail-log-retention': 'ready', mailboxDelivery: 'ready' }, queued: 4,
  } }), failure: '' })
  expect(screen.getByText('Mail database')).toBeTruthy()
  expect(screen.getByText('4 queued')).toBeTruthy()
  await view.rerender({ snapshot: snapshot({ mail: { environment: 'mail-test', status: 'unavailable', stale: false } }), failure: '' })
  expect(screen.getByText(/Mail status is stale/)).toBeTruthy()
  expect(view.container.querySelector('time')?.dateTime).toBe(sampledAt)
  expect(screen.queryByText('4 queued')).toBeNull()
})

test('attributes a worker warning to account email even before a delivery fails', () => {
  const report = snapshot({ mail: {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { mailboxDelivery: 'ready', certificates: 'degraded' }, certificateDays: 0,
    accountOutbox: { status: 'degraded', pending: 2, failed: 0 },
  } })
  render(SystemWorkspace, { snapshot: report, failure: '' })
  const panel = screen.getByText('Account email').closest('section')!
  expect(panel.textContent).toContain('Degraded')
  expect(panel.textContent).not.toContain('Ready')
  expect(screen.getByText('Expires in less than 24 hours')).toBeTruthy()
})

test('a configured staff address cannot send while delivery is off', async () => {
  vi.useFakeTimers()
  const report = snapshot({ emailOutbox: { status: 'not_configured', pending: 0, failed: 0 }, mail: {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { mailboxDelivery: 'ready' }, accountOutbox: { status: 'degraded', pending: 3, failed: 0 },
  } })
  render(SystemWorkspace, { snapshot: report, failure: '', mail: { emailDeliveryConfigured: false, supportNotifyEmailConfigured: true } })
  expect(screen.getByText('Staff notifications off.')).toBeTruthy()
  expect(screen.getByText('3 pending, 0 failed')).toBeTruthy()
  expect(screen.getByText('Sender off')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(61000)
  expect(screen.queryByText(/pending/)).toBeNull()
})

test('missing notification telemetry cannot confirm that a worker is ready', () => {
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { mailboxDelivery: 'ready' },
  } }), failure: '' })
  const panel = screen.getByText('Account email').closest('section')!
  expect(panel.textContent).toContain('Unavailable')
  expect(panel.textContent).toContain('2 pending, 0 failed')
  expect(panel.textContent).not.toContain('Ready')
})
