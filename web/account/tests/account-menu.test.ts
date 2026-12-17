import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { tick } from 'svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import AccountMenu from '../src/lib/AccountMenu.svelte'
import { safeMailLink } from '../src/lib/mail-link'
import { PORTAL_THEME_KEY, applyPortalTheme, loadPortalTheme, savePortalTheme, type PortalTheme } from '../src/lib/portal-theme'

beforeEach(() => {
  window.localStorage.clear()
  document.documentElement.removeAttribute('data-theme')
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function props(overrides: Record<string, unknown> = {}) {
  const calls = { theme: [] as PortalTheme[], signOut: 0 }
  return {
    calls,
    props: {
      accountName: 'tester@example.invalid',
      mail: { url: 'https://mail.example.invalid/', hasMailbox: true },
      theme: 'system' as PortalTheme,
      signingOut: false,
      onThemeChange: (value: PortalTheme) => calls.theme.push(value),
      onSignOut: () => {
        calls.signOut += 1
      },
      ...overrides,
    },
  }
}

test('the mail link accepts only an HTTPS origin or loopback HTTP and a boolean', () => {
  expect(safeMailLink({ url: 'https://mail.example.invalid/', hasMailbox: true })).toEqual({ url: 'https://mail.example.invalid/', hasMailbox: true })
  expect(safeMailLink({ url: 'http://127.0.0.1:4177/', hasMailbox: false })).toEqual({ url: 'http://127.0.0.1:4177/', hasMailbox: false })
  for (const bad of [
    null,
    [],
    'https://mail.example.invalid/',
    { url: 'http://mail.example.invalid/', hasMailbox: true },
    { url: 'javascript:alert(1)', hasMailbox: true },
    { url: 'https://user:pass@mail.example.invalid/', hasMailbox: true },
    { url: 'https://mail.example.invalid/inbox', hasMailbox: true },
    { url: 'https://mail.example.invalid/?next=x', hasMailbox: true },
    { url: 'not a url', hasMailbox: true },
    { url: 'https://mail.example.invalid/', hasMailbox: 'yes' },
  ]) {
    expect(safeMailLink(bad)).toBeNull()
  }
})

test('the theme is kept in this browser and survives storage that throws', () => {
  expect(loadPortalTheme()).toBe('system')
  savePortalTheme('dark')
  expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
  expect(window.localStorage.getItem(PORTAL_THEME_KEY)).toBe('dark')
  expect(loadPortalTheme()).toBe('dark')
  savePortalTheme('system')
  expect(document.documentElement.hasAttribute('data-theme')).toBe(false)
  expect(window.localStorage.getItem(PORTAL_THEME_KEY)).toBeNull()
  window.localStorage.setItem(PORTAL_THEME_KEY, 'purple')
  expect(loadPortalTheme()).toBe('system')
  vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
    throw new Error('blocked')
  })
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('blocked')
  })
  expect(loadPortalTheme()).toBe('system')
  expect(() => savePortalTheme('light')).not.toThrow()
  expect(document.documentElement.getAttribute('data-theme')).toBe('light')
  applyPortalTheme('system')
  expect(document.documentElement.hasAttribute('data-theme')).toBe(false)
})

test('the menu shows Open Sesame Mail only for an account with a mailbox', async () => {
  const withMailbox = render(AccountMenu, props().props)
  await fireEvent.click(screen.getByRole('button', { name: 'Account menu for tester@example.invalid' }))
  expect(screen.getByRole('menuitem', { name: 'Open Sesame Mail' }).getAttribute('href')).toBe('https://mail.example.invalid/')
  withMailbox.unmount()
  for (const mail of [null, { url: 'https://mail.example.invalid/', hasMailbox: false }]) {
    const view = render(AccountMenu, props({ mail }).props)
    await fireEvent.click(screen.getByRole('button', { name: /Account menu/ }))
    expect(screen.queryByRole('menuitem', { name: 'Open Sesame Mail' })).toBeNull()
    expect(screen.getByRole('menuitem', { name: 'Sign out' })).toBeTruthy()
    view.unmount()
  }
})

test('the menu keeps the email outside the menu role and runs theme and sign out', async () => {
  const { props: p, calls } = props()
  render(AccountMenu, p)
  await fireEvent.click(screen.getByRole('button', { name: /Account menu/ }))
  expect(screen.getByRole('menu').textContent).not.toContain('tester@example.invalid')
  expect(screen.getByRole('menuitemradio', { name: 'System' }).getAttribute('aria-checked')).toBe('true')
  await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Dark' }))
  expect(calls.theme).toEqual(['dark'])
  expect(screen.getByRole('menu')).toBeTruthy()
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
  expect(calls.signOut).toBe(1)
  expect(screen.queryByRole('menu')).toBeNull()
})

test('the menu moves with arrow keys and closes on Escape, Tab, Enter and an outside press', async () => {
  render(AccountMenu, props().props)
  const trigger = screen.getByRole('button', { name: /Account menu/ })
  trigger.focus()
  await fireEvent.keyDown(trigger, { key: 'ArrowDown' })
  await tick()
  const open = screen.getByRole('menuitem', { name: 'Open Sesame Mail' })
  expect(document.activeElement).toBe(open)
  await fireEvent.keyDown(open, { key: 'End' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'Sign out' }))
  await fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(open)
  await fireEvent.keyDown(open, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(trigger)

  await fireEvent.click(trigger)
  await fireEvent.keyDown(trigger, { key: 'Enter' })
  expect(screen.queryByRole('menu')).toBeNull()
  await fireEvent.click(trigger)
  await fireEvent.keyDown(trigger, { key: 'Tab' })
  expect(screen.queryByRole('menu')).toBeNull()
  await fireEvent.click(trigger)
  await fireEvent.pointerDown(document.body)
  expect(screen.queryByRole('menu')).toBeNull()
})

test('the menu waits while signing out', async () => {
  render(AccountMenu, props({ signingOut: true }).props)
  await fireEvent.click(screen.getByRole('button', { name: /Account menu/ }))
  expect((screen.getByRole('menuitem', { name: 'Signing out…' }) as HTMLButtonElement).disabled).toBe(true)
})

test('the theme icons have names and left and right move focus within the choices', async () => {
  const { props: p, calls } = props({ mail: null })
  render(AccountMenu, p)
  await fireEvent.keyDown(screen.getByRole('button', { name: /Account menu/ }), { key: 'Enter' })
  const choices = screen.getAllByRole('menuitemradio')
  expect(choices.map(choice => choice.title)).toEqual(['System', 'Light', 'Dark'])
  expect(document.activeElement).toBe(choices[0])
  await fireEvent.keyDown(choices[0], { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(choices[2])
  await fireEvent.keyDown(choices[2], { key: 'ArrowRight' })
  expect(document.activeElement).toBe(choices[0])
  await fireEvent.keyDown(choices[0], { key: 'ArrowRight' })
  expect(document.activeElement).toBe(choices[1])
  expect(calls.theme).toEqual([])
  await fireEvent.click(choices[1])
  expect(calls.theme).toEqual(['light'])
})

test('moving focus outside dismisses the menu and it can immediately reopen', async () => {
  render(AccountMenu, props().props)
  const trigger = screen.getByRole('button', { name: /Account menu/ })
  await fireEvent.click(trigger)
  await fireEvent.focusIn(document.body)
  expect(trigger.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByRole('menu')).toBeNull()
  await fireEvent.keyDown(trigger, { key: 'ArrowUp' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'Sign out' }))
})

test('the open menu follows the footer when a sign-out error moves its trigger', async () => {
  let resize!: () => void
  const observe = vi.fn()
  const disconnect = vi.fn()
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback }
    observe = observe
    disconnect = disconnect
  })
  try {
    render(AccountMenu, props({ signingOut: true }).props)
    const trigger = screen.getByRole('button', { name: /Account menu/ })
    const anchor = trigger.parentElement!
    let top = 480
    vi.spyOn(anchor, 'getBoundingClientRect').mockImplementation(() => ({ top }) as DOMRect)
    await fireEvent.click(trigger)
    expect(observe).toHaveBeenCalledWith(anchor.parentElement)
    top = 420
    resize()
    expect(anchor.style.getPropertyValue('--trigger-top')).toBe('420px')
    await fireEvent.click(trigger)
    expect(disconnect).toHaveBeenCalled()
  } finally {
    vi.unstubAllGlobals()
  }
})
