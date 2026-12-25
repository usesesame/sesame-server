import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import { mutate } from '../src/lib/api'
import MailRetry from '../src/lib/system/MailRetry.svelte'

vi.mock('../src/lib/api', () => ({
  mutate: vi.fn(),
  bindSessionCleanup: (path: string) => (body: unknown) => mutate(path, 'POST', body),
}))
const submit = vi.mocked(mutate)
const proposal = { environment: 'mail-test', count: 1, confirmation: 'fictional-confirmation-for-one-retry' }
const path = '/v1/admin/system/mail-retry'

afterEach(() => {
  cleanup()
  submit.mockReset()
  vi.useRealTimers()
})

async function preview() {
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await screen.findByText('Retry now')
  expect(submit).toHaveBeenCalledWith(path, 'POST', { action: 'preview', environment: 'mail-test' }, expect.any(Object))
  expect(screen.getByText(/one failed delivery on Mail test/)).toBeTruthy()
  expect(screen.queryByText(proposal.confirmation)).toBeNull()
}

test('retries one reviewed delivery once, without claiming it was delivered', async () => {
  submit.mockResolvedValueOnce(proposal).mockResolvedValueOnce({ result: 'scheduled' })
  await preview()
  const button = screen.getByText('Retry now')
  await Promise.all([fireEvent.click(button), fireEvent.click(button)])
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'confirm', environment: 'mail-test', confirmation: proposal.confirmation }, expect.objectContaining({ deadline: expect.any(Number) }))
  expect(await screen.findByText('The retry is queued.')).toBeTruthy()
  expect(screen.queryByText('Retry now')).toBeNull()
})

test('cancellation discards the proposal', async () => {
  submit.mockResolvedValueOnce(proposal).mockResolvedValueOnce(undefined)
  await preview()
  await fireEvent.click(screen.getByText('Cancel'))
  await screen.findByText('Review retry')
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'cancel', environment: 'mail-test', confirmation: proposal.confirmation }, expect.any(Object))
})

test('lost acknowledgement does not send the confirmation again', async () => {
  submit.mockResolvedValueOnce(proposal).mockRejectedValueOnce(new Error('private'))
  await preview()
  await fireEvent.click(screen.getByText('Retry now'))
  await screen.findByText(/Check the queue and audit log/)
  expect(screen.queryByText('Review retry')).toBeNull()
  expect(screen.queryByText('private')).toBeNull()
  expect(submit).toHaveBeenCalledTimes(2)
})

test('refuses a preview for another environment or multiple deliveries', async () => {
  for (const invalid of [{ ...proposal, environment: 'production' }, { ...proposal, count: 2 }, {}]) {
    submit.mockResolvedValueOnce(invalid)
    render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
    await fireEvent.click(screen.getByText('Review retry'))
    await waitFor(() => expect(screen.getByText('No delivery is available to retry.')).toBeTruthy())
    expect(screen.queryByText('Retry now')).toBeNull()
    cleanup()
  }
})

function expectReleasedOnce() {
  expect(submit).toHaveBeenCalledTimes(2)
  cleanup()
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'cancel', environment: 'mail-test', confirmation: proposal.confirmation })
}

test('expires the confirmation without submitting a retry', async () => {
  vi.useFakeTimers()
  submit.mockResolvedValueOnce(proposal)
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(0)
  expect(screen.getByText('Retry now')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(45000)
  expect(screen.getByText('The confirmation expired.')).toBeTruthy()
  expect(screen.queryByText('Retry now')).toBeNull()
  expectReleasedOnce()
})

test('time spent waiting for the preview counts toward expiry', async () => {
  vi.useFakeTimers()
  submit.mockImplementationOnce(() => new Promise(resolve => setTimeout(() => resolve(proposal), 5000)))
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(5000)
  expect(screen.getByText('Retry now')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(40000)
  expect(screen.queryByText('Retry now')).toBeNull()
  expectReleasedOnce()
})

test('an expired preview cannot be confirmed before a delayed timer runs', async () => {
  vi.useFakeTimers()
  submit.mockResolvedValueOnce(proposal)
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(0)
  vi.setSystemTime(Date.now() + 46000)
  await fireEvent.click(screen.getByText('Retry now'))
  expect(screen.getByText('The confirmation expired.')).toBeTruthy()
  expectReleasedOnce()
})

test('a preview that arrives after expiry never offers confirmation', async () => {
  vi.useFakeTimers()
  submit.mockImplementationOnce(() => new Promise(resolve => setTimeout(() => resolve(proposal), 46000)))
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(46000)
  expect(screen.queryByText('Retry now')).toBeNull()
  expect(screen.getByText('The confirmation expired.')).toBeTruthy()
  expectReleasedOnce()
})

test('closing a confirmation in flight does not send another request', async () => {
  submit.mockResolvedValueOnce(proposal).mockImplementationOnce(() => new Promise(() => {}))
  vi.useFakeTimers()
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(0)
  await fireEvent.click(screen.getByText('Retry now'))
  await vi.advanceTimersByTimeAsync(46000)
  expect(submit).toHaveBeenCalledTimes(2)
  cleanup()
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'confirm', environment: 'mail-test', confirmation: proposal.confirmation }, expect.objectContaining({ deadline: expect.any(Number) }))
})

test('a late preview after navigation is released once', async () => {
  vi.useFakeTimers()
  submit.mockImplementationOnce(() => new Promise(resolve => setTimeout(() => resolve(proposal), 500)))
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  cleanup()
  await vi.advanceTimersByTimeAsync(500)
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'cancel', environment: 'mail-test', confirmation: proposal.confirmation })
})

test('confirmation keeps the original deadline right before expiry', async () => {
  vi.useFakeTimers()
  const started = Date.now()
  submit.mockResolvedValueOnce(proposal).mockResolvedValueOnce({ result: 'scheduled' })
  render(MailRetry, { available: true, sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(44000)
  await fireEvent.click(screen.getByText('Retry now'))
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', {
    action: 'confirm', environment: 'mail-test', confirmation: proposal.confirmation,
  }, expect.objectContaining({ deadline: started + 45000 }))
})
