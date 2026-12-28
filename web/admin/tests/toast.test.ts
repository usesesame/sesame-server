import { act, cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { SessionState } from '../src/session/session.svelte'
import Toast from '../src/shell/Toast.svelte'

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

function open() {
  const session = new SessionState()
  render(Toast, { session })
  return session
}
const wait = (time: number) => act(() => vi.advanceTimersByTimeAsync(time))

test('a notice goes away after six seconds and a newer one gets its own six', async () => {
  const session = open()
  await act(() => session.showNotice('Reply saved.'))
  await wait(5_900)
  expect(screen.getByRole('status').textContent).toBe('Reply saved.')
  await act(() => session.showNotice('Priority changed.'))
  await wait(5_900)
  expect(screen.getByRole('status').textContent).toBe('Priority changed.')
  await wait(200)
  expect(screen.queryByRole('status')).toBeNull()
  expect(session.notice).toBe('')
})

test('an error replaces the notice and stays until it is closed', async () => {
  const session = open()
  await act(() => session.showNotice('Reply saved.'))
  await act(() => session.showError(new Error('The reply failed.')))
  await wait(60_000)
  expect(screen.getByRole('alert').textContent).toBe('The reply failed.')
  expect(screen.queryByRole('status')).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(session.error).toBe('')
})
