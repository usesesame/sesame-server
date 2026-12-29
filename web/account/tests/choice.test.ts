import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import Choice from '../src/lib/Choice.svelte'

afterEach(cleanup)

const options = [{ value: 'spam', label: 'Spam' }, { value: 'phishing', label: 'Phishing' }, { value: 'malware', label: 'Malware' }, { value: 'other', label: 'Something else' }]

function trigger() {
  return screen.getByRole('button', { name: 'What happened' })
}

test('typing a letter moves to the next option that starts with it, and Enter on it chooses', async () => {
  render(Choice, { label: 'What happened', options, value: 'spam' })
  await fireEvent.click(trigger())
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Spam' }))
  await fireEvent.keyDown(document.activeElement!, { key: 's' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Something else' }))
  await fireEvent.keyDown(document.activeElement!, { key: 'P' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Phishing' }))
  await fireEvent.keyDown(document.activeElement!, { key: 'x' })
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Phishing' }))
  await fireEvent.click(document.activeElement!)
  expect(trigger().textContent).toContain('Phishing')
  expect(document.activeElement).toBe(trigger())
})

test('a shortcut with a modifier is left to the browser', async () => {
  render(Choice, { label: 'What happened', options, value: 'spam' })
  await fireEvent.click(trigger())
  expect(await fireEvent.keyDown(document.activeElement!, { key: 'p', ctrlKey: true })).toBe(true)
  expect(document.activeElement).toBe(screen.getByRole('menuitemradio', { name: 'Spam' }))
})

test('holding Enter opens the menu and chooses nothing', async () => {
  render(Choice, { label: 'What happened', options, value: 'spam' })
  await fireEvent.keyDown(trigger(), { key: 'Enter' })
  const first = await screen.findByRole('menuitemradio', { name: 'Spam' })
  expect(await fireEvent.keyDown(first, { key: 'Enter', repeat: true })).toBe(false)
  expect(await fireEvent.keyDown(first, { key: ' ', repeat: true })).toBe(false)
  expect(screen.getByRole('menu')).toBeTruthy()
})

test('the second click of a double click on an option presses nothing under the menu', async () => {
  const pressed = vi.fn()
  const below = document.body.appendChild(document.createElement('button'))
  below.addEventListener('click', pressed)
  try {
    render(Choice, { label: 'What happened', options, value: 'spam' })
    await fireEvent.click(trigger())
    await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Phishing' }))
    await fireEvent.click(below, { detail: 2 })
    expect(pressed).not.toHaveBeenCalled()
    await fireEvent.click(below, { detail: 1 })
    expect(pressed).toHaveBeenCalledOnce()
  } finally { below.remove() }
})

test.each([[258, false], [120, true]])('with %i pixels below the field on a short screen, opening above is %s', async (below, above) => {
  vi.stubGlobal('innerHeight', 560)
  try {
    render(Choice, { label: 'What happened', options, value: 'spam' })
    trigger().getBoundingClientRect = () => ({ top: 516 - below, bottom: 560 - below }) as DOMRect
    await fireEvent.click(trigger())
    expect(screen.getByRole('menu').classList.contains('above')).toBe(above)
  } finally { vi.unstubAllGlobals() }
})

test('no page uses the browser’s own dropdown', () => {
  const root = resolve(process.cwd(), 'src')
  const pages = readdirSync(root, { recursive: true, encoding: 'utf8' }).filter((file) => file.endsWith('.svelte'))
  expect(pages.length).toBeGreaterThan(20)
  expect(pages.filter((file) => /<select\b/.test(readFileSync(join(root, file), 'utf8')))).toEqual([])
})
