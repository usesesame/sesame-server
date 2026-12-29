import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'
import Choice from '../src/lib/Choice.svelte'

afterEach(cleanup)

const options = [{ value: 'spam', label: 'Spam' }, { value: 'phishing', label: 'Phishing' }, { value: 'malware', label: 'Malware' }, { value: 'other', label: 'Something else' }]

function trigger() {
  return screen.getByRole('button', { name: 'What happened' })
}

test('typing a letter moves to the next option that starts with it, and choosing leaves the value to the page', async () => {
  const onPick = vi.fn()
  const { rerender } = render(Choice, { label: 'What happened', options, value: 'spam', onPick })
  await fireEvent.click(trigger())
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Spam' }))
  await fireEvent.keyDown(document.activeElement!, { key: 's' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Something else' }))
  await fireEvent.keyDown(document.activeElement!, { key: 'P' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Phishing' }))
  await fireEvent.keyDown(document.activeElement!, { key: 'x' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Phishing' }))
  await fireEvent.click(document.activeElement!)
  expect(onPick).toHaveBeenCalledExactlyOnceWith('phishing')
  expect(trigger().textContent).toContain('Spam')
  await rerender({ value: 'phishing' })
  expect(trigger().textContent).toContain('Phishing')
  expect(document.activeElement).toBe(trigger())
})

test('a shortcut with a modifier is left to the browser', async () => {
  render(Choice, { label: 'What happened', options, value: 'spam', onPick: vi.fn() })
  await fireEvent.click(trigger())
  expect(await fireEvent.keyDown(document.activeElement!, { key: 'p', ctrlKey: true })).toBe(true)
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Spam' }))
})

test('shows the placeholder until something is chosen', async () => {
  render(Choice, { label: 'What happened', options, value: '', placeholder: 'Choose a reason', onPick: vi.fn() })
  expect(trigger().textContent).toContain('Choose a reason')
  await fireEvent.click(trigger())
  expect(screen.getAllByRole('menuitemradio', { checked: false })).toHaveLength(4)
})

test('Escape and a click outside close it without a choice', async () => {
  render(Choice, { label: 'What happened', options, value: 'spam', onPick: vi.fn() })
  await fireEvent.click(trigger())
  await fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(trigger())
  await fireEvent.click(trigger())
  await fireEvent.pointerDown(document.body)
  expect(screen.queryByRole('menu')).toBeNull()
  expect(trigger().textContent).toContain('Spam')
})

test('works from the keyboard and reads back the choice', async () => {
  const onPick = vi.fn()
  const { rerender } = render(Choice, { label: 'What happened', options, value: '', placeholder: 'Choose a reason', onPick })
  await userEvent.tab()
  expect(document.activeElement).toBe(trigger())
  expect(screen.getByRole('button', { name: 'What happened', description: 'Choose a reason' })).toBeTruthy()
  await userEvent.keyboard('{ArrowDown}')
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Spam' }))
  await userEvent.keyboard('{ArrowDown}{ArrowDown}{ArrowUp}')
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Phishing' }))
  await userEvent.keyboard('{Enter}')
  expect(onPick).toHaveBeenCalledExactlyOnceWith('phishing')
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(trigger())
  await rerender({ value: 'phishing' })
  expect(screen.getByRole('button', { name: 'What happened', description: 'Phishing' })).toBeTruthy()
})
