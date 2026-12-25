import { deferred } from './deferred'
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { mutate } from '../src/lib/api'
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

test('shows total account storage separately from host disk and removes it when stale', async () => {
  vi.useFakeTimers()
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000,
    sampledAt: new Date().toISOString(), checks: { disk: 'ready' }, usedPercent: 42,
    accountStorage: { usedBytes: 2973, quotaBytes: 2147483648 },
  } as const
  render(SystemWorkspace, { snapshot: snapshot({ mail }), failure: '' })
  expect(screen.getByText('Host disk').parentElement?.textContent).toContain('42% used')
  expect(screen.getByText('Account storage').parentElement?.textContent).toContain('Accounts use 2.9 KiB. Total quota is 2 GiB.')
  await vi.advanceTimersByTimeAsync(61000)
  expect(screen.queryByText('Account storage')).toBeNull()
  expect(screen.queryByText(/2.9 KiB/)).toBeNull()
})

test('distinguishes missing storage and missing quota from measured zero', async () => {
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000,
    sampledAt: new Date().toISOString(), checks: { disk: 'ready' }, usedPercent: 42,
  } as const
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail }), failure: '' })
  expect(screen.getByText('Account storage').parentElement?.textContent).toContain('Usage and quota are unavailable.')
  expect(screen.queryByText(/0 bytes/)).toBeNull()
  await view.rerender({ snapshot: snapshot({ mail: { ...mail, accountStorage: { usedBytes: 0 } } }), failure: '' })
  expect(screen.getByText('Accounts use 0 bytes. Total quota is unavailable.')).toBeTruthy()
})

test('keeps test delivery policy separate from the DNS answers', async () => {
  vi.useFakeTimers()
  const mail = {
    environment: 'mail-test', status: 'degraded', stale: false, expiresAt: performance.now() + 1000, sampledAt: new Date().toISOString(),
    checks: { domains: 'degraded' },
    domains: { name: 'mail.example.test', allowed: 'match', relay: 'disabled', records: { 'web.MX': 'missing', 'api.SPF': 'mismatch', 'mx1.A': 'unknown' } },
  } as const
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail }), failure: '' })
  expect(screen.getByText('mail.example.test')).toBeTruthy()
  expect(screen.getByText('External delivery off')).toBeTruthy()
  expect(screen.getByText(/MX missing/)).toBeTruthy()
  expect(screen.getByText(/api · SPF mismatch/)).toBeTruthy()
  expect(screen.getByText(/mx1 · A unverified/)).toBeTruthy()
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByText(/mail.example.test/)).toBeNull()
  expect(screen.queryByText('MX missing')).toBeNull()
  expect(screen.queryByText('External delivery off')).toBeNull()
  await view.rerender({ snapshot: snapshot({ mail: { ...mail, expiresAt: performance.now() + 1000 } }), failure: 'unauthorized' })
  expect(screen.queryByText(/mail.example.test/)).toBeNull()
  expect(screen.queryByText('MX missing')).toBeNull()
})

test('reports the allowed domain and relay independently of matching DNS', () => {
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'degraded', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { domains: 'degraded' },
    domains: { name: 'mail.example.test', allowed: 'mismatch', relay: 'unexpected', records: { 'web.MX': 'match' } },
  } }), failure: '' })
  expect(screen.getByText(/Domain list mismatch/)).toBeTruthy()
  expect(screen.getByText(/Unexpected external relay/)).toBeTruthy()
  expect(screen.queryByText(/DNS|MX/)).toBeNull()
  expect(screen.queryByText('External delivery off')).toBeNull()
})

test('keeps matching DNS quiet', () => {
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 61000, sampledAt: new Date().toISOString(),
    checks: { domains: 'ready' },
    domains: { name: 'mail.example.test', allowed: 'match', relay: 'disabled', records: { 'web.MX': 'match' } },
  } }), failure: '' })
  const row = screen.getByText('mail.example.test').closest('.system-row')!
  expect(row.querySelectorAll('small')).toHaveLength(1)
  expect(row.textContent).toContain('External delivery off')
  expect(row.textContent).toContain('Ready')
})

test('keeps restore evidence separate from backups and clears both on expiry', async () => {
  vi.useFakeTimers()
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 1000,
    sampledAt: new Date().toISOString(), checks: { backup: 'ready', restore: 'ready' }, backupAgeSeconds: 1200,
  } as const
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail }), failure: '' })
  const row = (name: string) => screen.getByText(name).closest('.system-row')?.textContent
  expect(row('Offsite backup')).toContain('20 minutes ago')
  expect(row('Offsite backup')).toContain('Verified')
  expect(row('Restore test')).toContain('Unavailable')
  const restore = { ageSeconds: 70, durationSeconds: 39 }
  await view.rerender({ snapshot: snapshot({ mail: { ...mail, restore } }), failure: '' })
  expect(row('Restore test')).toContain('1 minute ago')
  expect(row('Restore test')).toContain('39 seconds')
  expect(row('Restore test')).toContain('Passed')
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByText('Passed')).toBeNull()
  expect(screen.queryByText('Verified')).toBeNull()
})

test('reports late backups without claiming the last restore failed', () => {
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'degraded', stale: false, expiresAt: performance.now() + 61000,
    sampledAt: new Date().toISOString(), checks: { backup: 'degraded', restore: 'ready' },
    backupAgeSeconds: 97200, restore: { ageSeconds: 172800, durationSeconds: 1 },
  } }), failure: '' })
  expect(screen.getByText('27 hours ago')).toBeTruthy()
  expect(screen.getByText('Overdue')).toBeTruthy()
  expect(screen.getByText('Passed')).toBeTruthy()
  expect(screen.getByText('2 days ago · 1 second')).toBeTruthy()
})

test('shows retry review only for a fresh authorized single delivery', async () => {
  vi.useFakeTimers()
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 1000,
    sampledAt: new Date().toISOString(), checks: { mailboxDelivery: 'ready' }, queued: 1,
  } as const
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail }), failure: '' })
  expect(screen.queryByText('Review retry')).toBeNull()
  await view.rerender({ snapshot: snapshot({ mail: { ...mail, retryAvailable: true, queued: 2 } }), failure: '' })
  expect(screen.queryByText('Review retry')).toBeNull()
  await view.rerender({ snapshot: snapshot({ mail: { ...mail, retryAvailable: true } }), failure: '' })
  expect(screen.getByText('Review retry')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByText('Review retry')).toBeNull()
})

vi.mock('../src/lib/api', () => ({
  mutate: vi.fn(),
  bindSessionCleanup: (path: string) => (body: unknown) => mutate(path, 'POST', body),
}))

test('a later report allows a new review after a busy retry without repeating confirmation', async () => {
  const submit = vi.mocked(mutate)
  submit.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'fictional' })
    .mockResolvedValueOnce({ result: 'busy' })
  const sample = (seconds: number) => ({
    snapshot: snapshot({ mail: {
      environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 60000,
      sampledAt: new Date(Date.now() - seconds * 1000).toISOString(),
      checks: { mailboxDelivery: 'ready' }, queued: 1, retryAvailable: true,
    } }),
    failure: '' as const,
  })
  const view = render(SystemWorkspace, sample(30))
  await fireEvent.click(screen.getByText('Review retry'))
  await view.rerender(sample(20))
  await fireEvent.click(screen.getByText('Retry now'))
  await screen.findByText(/No retry was added/)
  for (const seconds of [20, 30]) {
    await view.rerender(sample(seconds))
    expect(screen.queryByText('Review retry')).toBeNull()
  }
  await view.rerender(sample(10))
  expect(screen.getByText('Review retry')).toBeTruthy()
  expect(submit).toHaveBeenCalledTimes(2)
  submit.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'new-fictional' })
  await fireEvent.click(screen.getByText('Review retry'))
  await screen.findByText('Retry now')
  expect(submit).toHaveBeenCalledTimes(3)
  expect(submit).toHaveBeenLastCalledWith('/v1/admin/system/mail-retry', 'POST', { action: 'preview', environment: 'mail-test' }, expect.any(Object))
})

test.each([0, 6000])('stale health allows only cancellation with %i ms response time', async delay => {
  vi.useFakeTimers()
  const submit = vi.mocked(mutate)
  submit.mockReset()
  submit.mockImplementationOnce(() => new Promise(resolve => setTimeout(() => resolve({
    environment: 'mail-test', count: 1, confirmation: 'fictional',
  }), delay))).mockResolvedValueOnce(undefined)
  render(SystemWorkspace, { snapshot: snapshot({ mail: {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 5000,
    sampledAt: new Date().toISOString(), checks: { mailboxDelivery: 'ready' }, queued: 1, retryAvailable: true,
  } }), failure: '' })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(0)
  expect(Boolean(screen.queryByText('Cancel'))).toBe(delay === 0)
  await vi.advanceTimersByTimeAsync(6000)
  expect((screen.getByText('Retry now') as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.click(screen.getByText('Cancel'))
  expect(screen.queryByText('Review retry')).toBeNull()
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith('/v1/admin/system/mail-retry', 'POST', {
    action: 'cancel', environment: 'mail-test', confirmation: 'fictional',
  }, expect.any(Object))
})

test('a refresh during confirmation keeps the unknown result visible', async () => {
  const submit = vi.mocked(mutate)
  submit.mockReset()
  const pending = deferred<{ result: string }>()
  submit.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'fictional' })
    .mockReturnValueOnce(pending.promise)
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 60000,
    sampledAt: new Date().toISOString(), checks: { mailboxDelivery: 'ready' }, queued: 1,
  } as const
  const view = render(SystemWorkspace, { snapshot: snapshot({ mail: { ...mail, retryAvailable: true } }), failure: '' })
  await fireEvent.click(screen.getByText('Review retry'))
  await fireEvent.click(await screen.findByText('Retry now'))
  await view.rerender({ snapshot: snapshot({ mail }), failure: '' })
  pending.resolve({ result: 'unknown' })
  await screen.findByText(/outcome is unknown/)
  expect(screen.queryByText('Review retry')).toBeNull()
  expect(submit).toHaveBeenCalledTimes(2)
})

test.each(['preview', 'confirm'])('a failed refresh during %s keeps the review bound to the original sample', async phase => {
  const submit = vi.mocked(mutate)
  submit.mockReset()
  const pending = deferred<{ result: string }>()
  submit.mockResolvedValueOnce({ environment: 'mail-test', count: 1, confirmation: 'fictional' })
    .mockReturnValueOnce(pending.promise)
  const mail = {
    environment: 'mail-test', status: 'ready', stale: false, expiresAt: performance.now() + 60000,
    sampledAt: new Date().toISOString(), checks: { mailboxDelivery: 'ready' }, queued: 1, retryAvailable: true,
  } as const
  const original = { snapshot: snapshot({ mail }), failure: '' as const }
  const view = render(SystemWorkspace, original)
  await fireEvent.click(screen.getByText('Review retry'))
  const confirm = await screen.findByText('Retry now')
  if (phase === 'confirm') await fireEvent.click(confirm)
  await view.rerender({ snapshot: null, failure: 'unavailable' })
  expect(screen.getByRole('alert').textContent).toContain('System status is unavailable')
  if (phase === 'preview') {
    expect((screen.getByText('Retry now') as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByText('Cancel') as HTMLButtonElement).disabled).toBe(false)
  }
  pending.resolve({ result: 'unknown' })
  await view.rerender({ snapshot: null, failure: '' })
  await view.rerender({ snapshot: snapshot(), failure: '' })
  await view.rerender(original)
  expect(screen.queryByText('Review retry')).toBeNull()
  if (phase === 'confirm') {
    expect(screen.getByText(/outcome is unknown/)).toBeTruthy()
    await view.rerender({ snapshot: snapshot({ mail: { ...mail, sampledAt: new Date(Date.now() + 1000).toISOString() } }), failure: '' })
    expect(screen.getByText('Review retry')).toBeTruthy()
  } else {
    await fireEvent.click(screen.getByText('Cancel'))
    expect(submit).toHaveBeenLastCalledWith('/v1/admin/system/mail-retry', 'POST', {
      action: 'cancel', environment: 'mail-test', confirmation: 'fictional',
    }, expect.any(Object))
  }
  expect(submit).toHaveBeenCalledTimes(2)
})
