import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import Toast from '../src/lib/Toast.svelte'

afterEach(() => { cleanup(); vi.useRealTimers() })

test('a result leaves by itself', async () => {
  vi.useFakeTimers()
  render(Toast, { notice: 'Device renamed.' })
  await vi.advanceTimersByTimeAsync(5900)
  expect(screen.getByRole('status').textContent).toBe('Device renamed.')
  await vi.advanceTimersByTimeAsync(200)
  expect(screen.queryByRole('status')).toBeNull()
})

test('an error stays until it is closed', async () => {
  vi.useFakeTimers()
  render(Toast, { error: 'That device could not be removed.' })
  await vi.advanceTimersByTimeAsync(60_000)
  expect(screen.getByRole('alert').textContent).toBe('That device could not be removed.')
  await fireEvent.click(screen.getByRole('button', { name: 'Close message' }))
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a new result gets its own full time', async () => {
  vi.useFakeTimers()
  const { rerender } = render(Toast, { notice: 'Saved.' })
  await vi.advanceTimersByTimeAsync(4000)
  await rerender({ notice: 'Device renamed.' })
  await vi.advanceTimersByTimeAsync(4000)
  expect(screen.getByRole('status').textContent).toBe('Device renamed.')
})
