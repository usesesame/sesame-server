import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import { mutate } from '../src/lib/api'
import App from '../src/App.svelte'
import { deferred } from './deferred'

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const preview = { environment: 'mail-test', count: 1, confirmation: 'fictional' }

async function openReview(action: string, stay = false, retried?: Promise<Response>) {
  let healthStatus = 200
  const calls: string[] = []
  let challenged = false
  const pending = deferred<Response>()
  const authorization = deferred<Response>()
  const health = {
    api: { status: 'ready' }, version: {}, schema: { status: 'ready' }, database: { status: 'ready' },
    releasePipeline: { status: 'ready' }, artifactDelivery: { status: 'ready' },
    emailOutbox: { status: 'ready', pending: 0, failed: 0 }, maintenance: { status: 'ready' },
    mail: { environment: 'mail-test', status: 'ready', sampledAt: new Date().toISOString(), freshForMs: 60000,
      retryAvailable: true, queued: 1, checks: { mailboxDelivery: 'ready' } },
  }
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
    if (url.endsWith('/me')) return Response.json({ admin: {
      id: 'ops', email: 'ops@example.invalid', role: 'ops', mfaVerified: true, permissions: ['system:read', 'mail:retry'],
    } })
    if (url.endsWith('/another-action') && !challenged) {
      challenged = true
      return challenge()
    }
    if (url.endsWith('/health')) return Response.json(health, { status: healthStatus })
    if (url.endsWith('/step-up')) {
      calls.push('step-up')
      return authorization.promise
    }
    if (url.endsWith('/csrf')) {
      calls.push('csrf')
      return Response.json({ token: 'fictional' })
    }
    if (url.endsWith('/mail-retry')) {
      const body = JSON.parse(String(init.body))
      calls.push(body.action)
      if (action === 'cleanup' && body.action === 'cancel') return Response.json({ error: { code: 'admin_step_up_required' } }, { status: 403 })
      if (body.action === action && calls.filter(call => call === action).length === 1) return pending.promise
      if (body.action === action && retried) return retried
      return Response.json(preview)
    }
    return Response.json({ overview: {} })
  })
  render(App)
  const system = await screen.findByRole('button', { name: 'System' })
  if (stay) vi.useFakeTimers()
  await fireEvent.click(system)
  if (stay) {
    await vi.advanceTimersByTimeAsync(29000)
    await fireEvent.click(screen.getByText('Review retry'))
    await vi.advanceTimersByTimeAsync(0)
    if (action === 'confirm') await fireEvent.click(screen.getByText('Retry now'))
    await vi.advanceTimersByTimeAsync(0)
    return { calls, pending, authorization, fail: (status: number, available = true) => {
      healthStatus = status
      health.mail.retryAvailable = available
    } }
  }
  await fireEvent.click(await screen.findByText('Review retry'))
  if (action === 'cleanup') await screen.findByText('Cancel')
  else if (action !== 'preview') await fireEvent.click(await screen.findByText(action === 'confirm' ? 'Retry now' : 'Cancel'))
  if (action !== 'cleanup') await waitFor(() => expect(calls.at(-1)).toBe(action))
  await fireEvent.click(screen.getByRole('button', { name: 'Overview' }))
  return { calls, pending }
}

for (const action of ['preview', 'confirm', 'cancel']) {
  test.each(['admin_step_up_required', 'invalid_csrf'])(action + ' ignores a late %s after leaving System', async code => {
    const { calls, pending } = await openReview(action)
    const before = [...calls]
    pending.resolve(Response.json({ error: { code } }, { status: 403 }))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(calls).toEqual(before)
  })
}

test('a successful preview received on Overview triggers only session cleanup', async () => {
  const { calls, pending } = await openReview('preview')
  pending.resolve(Response.json(preview))
  await waitFor(() => expect(calls).toEqual(['csrf', 'preview', 'cancel']))
})

test('cleanup after leaving System cannot open a new sign-in prompt', async () => {
  const { calls } = await openReview('cleanup')
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(calls).toEqual(['csrf', 'preview', 'cancel'])
  expect(screen.queryByRole('dialog')).toBeNull()
})

test.each([200, 503])('a poll returning %i controls whether confirmation can repeat after CSRF renewal', async status => {
  const { calls, pending, fail } = await openReview('confirm', true)
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  fail?.(status)
  await vi.advanceTimersByTimeAsync(1000)
  expect(Boolean(screen.queryByText('System status is unavailable'))).toBe(status === 503)
  pending.resolve(Response.json({ error: { code: 'invalid_csrf' } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls.filter(action => action === 'confirm')).toHaveLength(status === 503 ? 1 : 2)
})

test('permission loss cancels a preview without prompting for access', async () => {
  const { calls, fail } = await openReview('cleanup', true)
  expect(screen.getByText('Cancel')).toBeTruthy()
  fail?.(403)
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.getByText('System access changed')).toBeTruthy()
  expect(screen.queryByText('Cancel')).toBeNull()
  expect(calls).toEqual(['csrf', 'preview', 'cancel'])
  expect(screen.queryByRole('dialog')).toBeNull()
})

function challenge() {
  return Response.json({ error: { code: 'admin_step_up_required' } }, { status: 403 })
}

async function submitDialog() {
  const dialog = within(screen.getByRole('dialog'))
  await fireEvent.input(dialog.getByLabelText('Admin password'), { target: { value: 'fictional' } })
  await fireEvent.input(dialog.getByLabelText('Six-digit code'), { target: { value: '123456' } })
  await fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
  await vi.advanceTimersByTimeAsync(0)
}

test.each([403, 503, 200])('a lost retry permission or unavailable report closes an open prompt on %i', async status => {
  const { calls, fail, pending } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  expect(screen.getByRole('dialog')).toBeTruthy()
  fail?.(status, false)
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
})

test.each([true, false])('step-up retries only with continuous availability %s', async continuous => {
  const { calls, fail, pending, authorization } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  await submitDialog()
  fail?.(200, continuous)
  await vi.advanceTimersByTimeAsync(1000)
  fail?.(200, true)
  await vi.advanceTimersByTimeAsync(30000)
  authorization?.resolve(Response.json({}))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls.filter(action => action === 'confirm')).toHaveLength(continuous ? 2 : 1)
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('expiry dismisses the pending sign-in without another request', async () => {
  const { calls, pending } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(44999)
  expect(screen.getByRole('dialog')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(1)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByText('The confirmation expired.')).toBeTruthy()
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
})

test('authorization checks the report deadline even when its expiry timer runs late', async () => {
  const { calls, pending } = await openReview('confirm', true)
  const clock = vi.spyOn(performance, 'now').mockReturnValue(performance.now() + 32000)
  try {
    pending.resolve(Response.json({ error: { code: 'invalid_csrf' } }, { status: 403 }))
    await vi.advanceTimersByTimeAsync(0)
    expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  } finally {
    clock.mockRestore()
  }
})

test('losing Mail availability leaves another active step-up caller alone', async () => {
  const { calls, pending, fail, authorization } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  const other = mutate('/another-action', 'POST')
  await vi.advanceTimersByTimeAsync(0)
  fail?.(503)
  await vi.advanceTimersByTimeAsync(1000)
  await submitDialog()
  authorization?.resolve(Response.json({}))
  await vi.advanceTimersByTimeAsync(0)
  await expect(other).resolves.toEqual({ overview: {} })
  expect(calls).toEqual(['csrf', 'preview', 'confirm', 'step-up'])
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('an old authorization cannot finish a later dialog', async () => {
  const { calls, pending, fail, authorization } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  await submitDialog()
  fail?.(503)
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByRole('dialog')).toBeNull()
  const other = mutate('/another-action', 'POST').catch(error => error.code)
  await vi.advanceTimersByTimeAsync(0)
  const dialog = within(screen.getByRole('dialog'))
  expect((dialog.getByLabelText('Admin password') as HTMLInputElement).value).toBe('')
  authorization?.resolve(Response.json({}))
  await vi.advanceTimersByTimeAsync(0)
  expect(screen.getByRole('dialog')).toBeTruthy()
  await fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
  await expect(other).resolves.toBe('admin_step_up_cancelled')
  expect(calls).toEqual(['csrf', 'preview', 'confirm', 'step-up'])
})

test.each([59999, 60000, 60001])('a poll processed at %i ms respects the previous health deadline', async received => {
  const { calls, pending, authorization } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  await submitDialog()
  const clock = vi.spyOn(performance, 'now').mockReturnValue(received)
  try {
    await vi.advanceTimersByTimeAsync(1000)
    clock.mockReturnValue(received + 2)
    authorization?.resolve(Response.json({}))
    await vi.advanceTimersByTimeAsync(0)
    expect(calls.filter(action => action === 'confirm')).toHaveLength(received < 60000 ? 2 : 1)
  } finally {
    clock.mockRestore()
  }
})

test('an eligible poll after expiry closes the old prompt before its timer runs', async () => {
  const { calls, pending } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  expect(screen.getByRole('dialog')).toBeTruthy()
  const clock = vi.spyOn(performance, 'now').mockReturnValue(60001)
  try {
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  } finally {
    clock.mockRestore()
  }
})

test('a late CSRF rejection cannot resubmit credentials after Mail becomes unavailable', async () => {
  const { calls, pending, fail, authorization } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  await submitDialog()
  fail?.(503)
  await vi.advanceTimersByTimeAsync(1000)
  expect(screen.queryByRole('dialog')).toBeNull()
  authorization?.resolve(Response.json({ error: { code: 'invalid_csrf' } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm', 'step-up'])
})

test.each(['invalid_csrf', 'admin_step_up_required', 'unknown_result'])('a late %s preserves the correct outcome', async code => {
  const { calls, pending } = await openReview('confirm', true)
  await vi.advanceTimersByTimeAsync(45001)
  pending.resolve(Response.json({ error: { code } }, { status: code === 'unknown_result' ? 503 : 403 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  expect(screen.queryByRole('dialog')).toBeNull()
  if (code === 'unknown_result') expect(screen.getByText(/outcome is unknown/)).toBeTruthy()
  else expect(screen.getByText('The confirmation expired.')).toBeTruthy()
})

test.each([
  ['invalid_csrf', 403, 'The confirmation expired.'],
  ['admin_step_up_required', 403, 'The confirmation expired.'],
  ['unknown_result', 503, 'The outcome is unknown. Check the queue and audit log.'],
  ['scheduled', 200, 'The retry is queued.'],
] as const)('a late %s on the last allowed attempt keeps the correct result', async (code, status, message) => {
  const retried = deferred<Response>()
  const { calls, pending } = await openReview('confirm', true, retried.promise)
  pending.resolve(Response.json({ error: { code: 'invalid_csrf' } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(45001)
  retried.resolve(Response.json(status === 200 ? { result: code } : { error: { code } }, { status }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm', 'csrf', 'confirm'])
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByText(message)).toBeTruthy()
})

test.each(['invalid_csrf', 'admin_step_up_required'])('a response with %s after lost health reports a known refusal', async code => {
  const { calls, pending, fail } = await openReview('confirm', true)
  fail?.(503)
  await vi.advanceTimersByTimeAsync(1000)
  pending.resolve(Response.json({ error: { code } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  expect(screen.getByText('No retry was added.')).toBeTruthy()
})

test('cancelling the sign-in prompt reports a known refusal', async () => {
  const { calls, pending } = await openReview('confirm', true)
  pending.resolve(challenge())
  await vi.advanceTimersByTimeAsync(0)
  await fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm'])
  expect(screen.getByText('No retry was added.')).toBeTruthy()
})

test.each(['invalid_csrf', 'admin_step_up_required'])('authorization refused with %s twice never repeats again', async code => {
  const retried = deferred<Response>()
  const { calls, pending } = await openReview('confirm', true, retried.promise)
  pending.resolve(Response.json({ error: { code: 'invalid_csrf' } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(0)
  retried.resolve(Response.json({ error: { code } }, { status: 403 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(calls).toEqual(['csrf', 'preview', 'confirm', 'csrf', 'confirm'])
  expect(screen.getByText('No retry was added.')).toBeTruthy()
})
