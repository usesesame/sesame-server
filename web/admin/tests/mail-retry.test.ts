import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import { mutate } from '../src/lib/api'
import MailRetry from '../src/lib/system/MailRetry.svelte'

vi.mock('../src/lib/api', () => ({ mutate: vi.fn() }))
const submit = vi.mocked(mutate)
const proposal = { environment: 'mail-test', count: 1, confirmation: 'fictional-confirmation-for-one-retry' }
const path = '/v1/admin/system/mail-retry'

afterEach(() => {
  cleanup()
  submit.mockReset()
  vi.useRealTimers()
})

async function preview() {
  render(MailRetry, { sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await screen.findByText('Retry now')
  expect(submit).toHaveBeenCalledWith(path, 'POST', { action: 'preview', environment: 'mail-test' })
  expect(screen.getByText(/one failed delivery on Mail test/)).toBeTruthy()
  expect(screen.queryByText(proposal.confirmation)).toBeNull()
}

test('retries one reviewed delivery once, without claiming it was delivered', async () => {
  submit.mockResolvedValueOnce(proposal).mockResolvedValueOnce({ result: 'scheduled' })
  await preview()
  const button = screen.getByText('Retry now')
  await Promise.all([fireEvent.click(button), fireEvent.click(button)])
  expect(submit).toHaveBeenCalledTimes(2)
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'confirm', environment: 'mail-test', confirmation: proposal.confirmation })
  expect(await screen.findByText('The retry is queued.')).toBeTruthy()
  expect(screen.queryByText('Retry now')).toBeNull()
})

test('cancellation discards the proposal', async () => {
  submit.mockResolvedValueOnce(proposal).mockResolvedValueOnce(undefined)
  await preview()
  await fireEvent.click(screen.getByText('Cancel'))
  await screen.findByText('Review retry')
  expect(submit).toHaveBeenLastCalledWith(path, 'POST', { action: 'cancel', environment: 'mail-test', confirmation: proposal.confirmation })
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
    render(MailRetry, { sampledAt: new Date().toISOString() })
    await fireEvent.click(screen.getByText('Review retry'))
    await waitFor(() => expect(screen.getByText('No delivery is available to retry.')).toBeTruthy())
    expect(screen.queryByText('Retry now')).toBeNull()
    cleanup()
  }
})

test('expires the confirmation without submitting a retry', async () => {
  vi.useFakeTimers()
  submit.mockResolvedValueOnce(proposal)
  render(MailRetry, { sampledAt: new Date().toISOString() })
  await fireEvent.click(screen.getByText('Review retry'))
  await vi.advanceTimersByTimeAsync(0)
  expect(screen.getByText('Retry now')).toBeTruthy()
  await vi.advanceTimersByTimeAsync(45000)
  expect(screen.getByText('The confirmation expired.')).toBeTruthy()
  expect(screen.queryByText('Retry now')).toBeNull()
  expect(submit).toHaveBeenCalledTimes(1)
})
