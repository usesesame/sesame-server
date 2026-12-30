import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

const auth = vi.hoisted(() => ({
  loadAuthState: vi.fn(),
  getAccountBootstrap: vi.fn(),
  getNotificationPreferences: vi.fn(),
  listSessions: vi.fn(),
  listDesktopDevices: vi.fn(),
  getDesktopLink: vi.fn(),
  getAccountActivity: vi.fn(),
  getSyncVault: vi.fn(),
  listNotices: vi.fn(),
  signOut: vi.fn(),
  reauthenticate: vi.fn(),
  deleteAccount: vi.fn(),
  beginTwoStep: vi.fn(),
  confirmTwoStep: vi.fn(),
}))

const capabilities = vi.hoisted(() => ({
  capabilities: vi.fn(),
  capabilityEnabled: (config: { features: Record<string, boolean> }, feature: string) => config.features[feature] === true,
}))

vi.mock('../src/lib/auth', async (importOriginal) => ({ ...(await importOriginal<typeof import('../src/lib/auth')>()), ...auth }))
vi.mock('../src/lib/capabilities', () => capabilities)
vi.mock('../src/lib/passkey', () => ({ passkeysSupported: () => false, listPasskeys: vi.fn(), deletePasskey: vi.fn(), registerPasskey: vi.fn() }))
vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: 'https://api.test.invalid' }))

import App from '../src/App.svelte'
import * as support from '../src/lib/support'

const account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: true }

beforeEach(() => {
  auth.loadAuthState.mockResolvedValue({ state: 'authenticated', account })
  auth.getAccountBootstrap.mockResolvedValue({
    account,
    deploymentProfile: 'project',
    access: { betaAccess: true, emailVerified: true, downloadsAllowed: true, licences: [] },
    licences: [],
    capabilities: { desktopLinking: true, passkeys: true, browserHelper: false, notifications: true },
    notificationCounts: { security: 0, support: 2, product: 0 },
    security: { activeSessions: 1, connectedDesktops: 1, recentAuthenticationAt: '2026-11-01T10:00:00Z', credentialSetupRequired: false },
  })
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: true, productAnnouncements: false })
  auth.listSessions.mockResolvedValue([])
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.getAccountActivity.mockResolvedValue([])
  auth.getSyncVault.mockResolvedValue({ available: true, hasVault: false, approvedDevices: 0 })
  auth.listNotices.mockResolvedValue([])
  capabilities.capabilities.mockResolvedValue({ schemaVersion: 1, minimumDesktopVersion: '0.1.0', latestDesktopVersion: '0.1.0', features: { desktopLinking: true }, serviceStatus: {}, expiresAt: '2099-01-01T00:00:00Z' })
})

afterEach(() => {
  cleanup()
  sessionStorage.clear()
  vi.restoreAllMocks()
  Object.values(auth).forEach((mock) => mock.mockReset())
  capabilities.capabilities.mockReset()
  vi.unstubAllGlobals()
  window.history.replaceState({}, '', '/')
})

function openAt(path: string) {
  window.history.replaceState({}, '', path)
  return render(App, { initialPath: path.split('#')[0] })
}

async function signOutFromMenu() {
  await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
  await fireEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
}

function sidebar() {
  return within(screen.getByRole('navigation', { name: 'Portal navigation' }))
}

test('the sidebar lists every account page and Support, with the unread count on Support', async () => {
  openAt('/account/security')
  const links = sidebar().getAllByRole('link')
  expect(links.map((link) => [link.textContent?.trim(), link.getAttribute('href')])).toEqual([
    ['Overview', '/account'],
    ['Security', '/account/security'],
    ['Devices', '/account/devices'],
    [expect.stringMatching(/^Support/), '/support'],
  ])
  expect(await sidebar().findByLabelText('2 unread support replies')).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Account menu for tester@example.invalid' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'website.test.invalid' }).getAttribute('href')).toBe('https://website.test.invalid')
})

test.each([
  ['/', 'Overview'],
  ['/account', 'Overview'],
  ['/account/security', 'Security'],
  ['/account/devices', 'Devices'],
  ['/account/sessions', 'Security'],
  ['/account/desktops', 'Devices'],
  ['/account/activity', 'Security'],
  ['/account/activity/', 'Security'],
  ['/account/notifications', 'Overview'],
])('%s opens the %s page and marks it in the sidebar', async (path, name) => {
  openAt(path)
  expect(await screen.findByRole('heading', { level: 1, name })).toBeTruthy()
  expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  const current = sidebar().getAllByRole('link').filter((link) => link.getAttribute('aria-current') === 'page')
  expect(current.map((link) => link.textContent?.trim())).toEqual([name])
})

test('the old security link with a hash opens Security and moves to its own address', async () => {
  openAt('/account#security')
  expect(await screen.findByRole('heading', { level: 1, name: 'Security' })).toBeTruthy()
  expect(window.location.pathname).toBe('/account/security')
  expect(window.location.hash).toBe('')
})

test('choosing a page in the sidebar changes the address, focuses the title, and the back button returns', async () => {
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await fireEvent.click(sidebar().getByRole('link', { name: 'Security' }))
  const title = await screen.findByRole('heading', { level: 1, name: 'Security' })
  expect(window.location.pathname).toBe('/account/security')
  await waitFor(() => expect(document.activeElement).toBe(title))
  expect(sidebar().getByRole('link', { name: 'Security' }).getAttribute('aria-current')).toBe('page')
  expect(auth.listSessions).toHaveBeenCalledOnce()

  window.history.back()
  await waitFor(() => expect(window.location.pathname).toBe('/account'))
  expect(await screen.findByRole('heading', { level: 1, name: 'Overview' })).toBeTruthy()
  expect(sidebar().getByRole('link', { name: 'Overview' }).getAttribute('aria-current')).toBe('page')
})

test('the Support link leaves the account pages with an ordinary navigation', async () => {
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  const link = sidebar().getByRole('link', { name: /Support/ })
  const event = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 })
  link.addEventListener('click', (clicked) => clicked.preventDefault(), { once: true })
  const notCancelledByApp = link.dispatchEvent(event)
  expect(notCancelledByApp).toBe(false)
  expect(window.location.pathname).toBe('/account')
})

test('the phone menu opens, closes on Escape and returns focus to the Menu button', async () => {
  openAt('/account')
  const menu = await screen.findByRole('button', { name: 'Menu' })
  expect(menu.getAttribute('aria-expanded')).toBe('false')
  expect(menu.getAttribute('aria-controls')).toBe('portal-menu')
  expect(document.getElementById('portal-menu')?.contains(screen.getByRole('navigation', { name: 'Portal navigation' }))).toBe(true)
  await fireEvent.click(menu)
  expect(menu.getAttribute('aria-expanded')).toBe('true')
  expect(document.querySelector('.sidebar')?.classList.contains('open')).toBe(true)
  expect(screen.getByRole('button', { name: 'Close the menu' })).toBeTruthy()
  sidebar().getByRole('link', { name: 'Security' }).focus()
  await fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' })
  expect(menu.getAttribute('aria-expanded')).toBe('false')
  await waitFor(() => expect(document.activeElement).toBe(menu))
  expect(screen.queryByRole('button', { name: 'Close the menu' })).toBeNull()
})

test('choosing a link in the phone menu closes it, opens the page and returns focus to the Menu button', async () => {
  openAt('/account')
  const menu = await screen.findByRole('button', { name: 'Menu' })
  await fireEvent.click(menu)
  await fireEvent.click(sidebar().getByRole('link', { name: 'Devices' }))
  expect(await screen.findByRole('heading', { level: 1, name: 'Devices' })).toBeTruthy()
  expect(window.location.pathname).toBe('/account/devices')
  expect(menu.getAttribute('aria-expanded')).toBe('false')
  await waitFor(() => expect(document.activeElement).toBe(menu))
})

test('the scrim closes the phone menu', async () => {
  openAt('/account')
  const menu = await screen.findByRole('button', { name: 'Menu' })
  await fireEvent.click(menu)
  await fireEvent.click(screen.getByRole('button', { name: 'Close the menu' }))
  expect(menu.getAttribute('aria-expanded')).toBe('false')
  await waitFor(() => expect(document.activeElement).toBe(menu))
})

test('Sign out in the account menu signs out and goes to the start page', async () => {
  const assign = vi.fn()
  openAt('/account')
  vi.stubGlobal('location', { assign, replace: vi.fn(), search: '', pathname: '/account', hash: '', origin: 'http://localhost', href: 'http://localhost/account' })
  auth.signOut.mockResolvedValue(undefined)
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await signOutFromMenu()
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/'))
  expect(auth.signOut).toHaveBeenCalledOnce()
})

test('a failed sign out says so beside the button', async () => {
  openAt('/account')
  auth.signOut.mockRejectedValue(new Error('Sign out is temporarily unavailable.'))
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await signOutFromMenu()
  expect((await screen.findByRole('alert')).textContent).toBe('Sign out is temporarily unavailable.')
})

test('the signed-in shell has a skip link to the main content and no marketing footer', async () => {
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  expect(screen.getByRole('link', { name: 'Skip to content' }).getAttribute('href')).toBe('#top')
  expect(screen.getByRole('main').id).toBe('top')
  expect(screen.queryByRole('contentinfo')).toBeNull()
  expect(screen.queryByRole('tab')).toBeNull()
})

test('the earlier Notifications address opens the email preferences on Overview', async () => {
  openAt('/account/notifications')
  const group = await screen.findByRole('group', { name: 'Optional email notifications' })
  expect(within(group).getAllByRole('checkbox')).toHaveLength(3)
  expect(window.location.pathname).toBe('/account')
  await waitFor(() => expect(auth.getNotificationPreferences).toHaveBeenCalled())
})

test('each sidebar link has its own hidden icon beside the label', () => {
  openAt('/account')
  const links = sidebar().getAllByRole('link')
  const shapes = links.map((link) => {
    const icons = link.querySelectorAll('svg.nav-icon')
    expect(icons, link.textContent ?? '').toHaveLength(1)
    expect(icons[0].getAttribute('aria-hidden')).toBe('true')
    return icons[0].innerHTML
  })
  expect(new Set(shapes).size).toBe(links.length)
})

function bootstrapWithMail(mail: unknown) {
  auth.getAccountBootstrap.mockResolvedValue({
    account,
    deploymentProfile: 'project',
    access: { betaAccess: true, emailVerified: true, downloadsAllowed: true, licences: [] },
    licences: [],
    capabilities: { desktopLinking: true, passkeys: true, browserHelper: false, notifications: true },
    notificationCounts: { security: 0, support: 0, product: 0 },
    security: { activeSessions: 1, connectedDesktops: 1, recentAuthenticationAt: '2026-11-01T10:00:00Z', credentialSetupRequired: false },
    mail,
  })
}

test('an account with a mailbox gets Open Sesame Mail in the menu and on Overview', async () => {
  bootstrapWithMail({ url: 'https://mail.test.invalid/', hasMailbox: true })
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  const row = (await screen.findByRole('heading', { name: 'Sesame Mail' })).closest('.settings-row') as HTMLElement
  expect(within(row).getByText('Mailbox ready')).toBeTruthy()
  expect(within(row).getByRole('link', { name: 'Open Sesame Mail' }).getAttribute('href')).toBe('https://mail.test.invalid/')
  await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
  expect(screen.getByRole('menuitem', { name: 'Open Sesame Mail' }).getAttribute('href')).toBe('https://mail.test.invalid/')
})

test('an account without a mailbox sees Set up on Overview and no Open Sesame Mail', async () => {
  bootstrapWithMail({ url: 'https://mail.test.invalid/', hasMailbox: false })
  openAt('/account')
  const row = (await screen.findByRole('heading', { name: 'Sesame Mail' })).closest('.settings-row') as HTMLElement
  expect(within(row).getByRole('link', { name: 'Set up Sesame Mail' }).getAttribute('href')).toBe('https://mail.test.invalid/')
  await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
  expect(screen.queryByRole('menuitem', { name: 'Open Sesame Mail' })).toBeNull()
})

test('a missing or unsafe mail link shows no Sesame Mail entry', async () => {
  for (const mail of [undefined, { url: 'http://mail.test.invalid/', hasMailbox: true }]) {
    bootstrapWithMail(mail)
    const view = openAt('/account')
    await screen.findByRole('heading', { level: 1, name: 'Overview' })
    await waitFor(() => expect(auth.getAccountBootstrap).toHaveBeenCalled())
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByRole('heading', { name: 'Sesame Mail' })).toBeNull()
    await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
    expect(screen.queryByRole('menuitem', { name: 'Open Sesame Mail' })).toBeNull()
    view.unmount()
  }
})

test('Escape in the account menu closes the menu and leaves the phone menu open', async () => {
  openAt('/account')
  const phoneMenu = await screen.findByRole('button', { name: 'Menu' })
  await fireEvent.click(phoneMenu)
  await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
  const signOutItem = screen.getByRole('menuitem', { name: 'Sign out' })
  await fireEvent.keyDown(signOutItem, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(phoneMenu.getAttribute('aria-expanded')).toBe('true')
})

test('the theme chosen in the account menu applies at once and is remembered', async () => {
  window.localStorage.removeItem('sesame-account.theme')
  openAt('/account')
  await fireEvent.click(await screen.findByRole('button', { name: /^Account menu for / }))
  await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Dark' }))
  expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
  expect(window.localStorage.getItem('sesame-account.theme')).toBe('dark')
  expect(screen.getByRole('menuitemradio', { name: 'Dark' }).getAttribute('aria-checked')).toBe('true')
  window.localStorage.removeItem('sesame-account.theme')
  document.documentElement.removeAttribute('data-theme')
})

test('the account menu names a username account by its username', async () => {
  auth.loadAuthState.mockResolvedValue({ state: 'authenticated', account: { id: 'account-named', username: 'ada', email: 'ada@example.invalid', emailVerified: true, ready: true, betaAccess: true } })
  openAt('/account')
  expect(await screen.findByRole('button', { name: 'Account menu for ada' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Account menu for ada@example.invalid' })).toBeNull()
})

test('the recovery code page has its own address', async () => {
  auth.loadAuthState.mockResolvedValue({ state: 'anonymous' })
  openAt('/recover')
  expect(await screen.findByRole('heading', { name: 'Use your recovery code' })).toBeTruthy()
})

test('the earlier Sessions address opens Security at the signed-in browsers', async () => {
  auth.listSessions.mockResolvedValue([{ id: 's', label: 'Firefox on Linux', current: true, createdAt: '2026-11-01T10:00:00Z', lastSeenAt: '2026-11-01T10:00:00Z', authenticatedAt: '2026-11-01T10:00:00Z', expiresAt: '2099-01-01T00:00:00Z' }])
  auth.loadAuthState.mockReturnValue(new Promise((resolve) => setTimeout(() => resolve({ state: 'authenticated', account }), 30)))
  openAt('/account/sessions')
  const heading = await screen.findByRole('heading', { level: 2, name: 'Signed-in browsers' })
  await waitFor(() => expect(document.activeElement).toBe(heading))
  expect(window.location.pathname).toBe('/account/security')
  expect(window.location.hash).toBe('')
})

test('the earlier Desktops address moves to Devices', async () => {
  openAt('/account/desktops')
  expect(await screen.findByRole('heading', { level: 1, name: 'Devices' })).toBeTruthy()
  expect(window.location.pathname).toBe('/account/devices')
})

test('a page opened from the sidebar or with the back button starts at its top', async () => {
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  const sheet = document.getElementById('top') as HTMLElement
  sheet.scrollTop = 229
  await fireEvent.click(sidebar().getByRole('link', { name: 'Security' }))
  await screen.findByRole('heading', { level: 1, name: 'Security' })
  await waitFor(() => expect(sheet.scrollTop).toBe(0))
  sheet.scrollTop = 370
  window.history.back()
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await waitFor(() => expect(sheet.scrollTop).toBe(0))
})

test('while a deletion is being sent no link or Back leaves or moves the page, and a refusal is shown', async () => {
  let refuse!: (reason: unknown) => void
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.deleteAccount.mockReturnValue(new Promise((_, reject) => { refuse = reject }))
  const bootstrap = await auth.getAccountBootstrap()
  auth.getAccountBootstrap.mockResolvedValue({ ...bootstrap, capabilities: { ...bootstrap.capabilities, billing: true }, mail: { url: 'https://mail.test.invalid/', hasMailbox: true } })
  openAt('/account/security')
  await screen.findByRole('heading', { level: 1, name: 'Security' })
  await fireEvent.click(sidebar().getByRole('link', { name: 'Overview' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  const form = screen.getByRole('button', { name: 'Delete permanently' }).closest('form') as HTMLElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.input(screen.getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  await waitFor(() => expect(auth.deleteAccount).toHaveBeenCalledOnce())
  const sheet = document.getElementById('top') as HTMLElement
  sheet.scrollTop = 370
  ;(document.activeElement as HTMLElement | null)?.blur()
  for (const link of [screen.getByRole('link', { name: 'Open Sesame Mail' }), sidebar().getByRole('link', { name: 'Sync plan' }), sidebar().getByRole('link', { name: /Support/ })]) expect(await fireEvent.click(link)).toBe(false)
  await fireEvent.click(screen.getByRole('button', { name: /^Account menu for / }))
  const signOut = screen.getByRole('menuitem', { name: 'Sign out' })
  expect(signOut.matches(':disabled')).toBe(true)
  signOut.click()
  expect(auth.signOut).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/account')
  const wentBack = new Promise((done) => window.addEventListener('popstate', done, { once: true }))
  window.history.back()
  await wentBack
  expect(window.location.pathname).toBe('/account')
  expect(screen.getByRole('heading', { level: 1, name: 'Overview' })).toBeTruthy()
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(sheet.scrollTop).toBe(370)
  expect(document.activeElement?.id).not.toBe('page-title')
  expect(screen.getByRole('button', { name: 'Deleting…' }).matches(':disabled')).toBe(true)
  refuse(new Error('Your synced vault may already be deleted. Try again.'))
  const warning = await screen.findByText('Your synced vault may already be deleted. Try again.')
  expect(warning.getAttribute('role')).toBe('alert')
  expect(warning.closest('.toasts')).toBeTruthy()
  await fireEvent.click(sidebar().getByRole('link', { name: 'Security' }))
  expect(await screen.findByRole('heading', { level: 1, name: 'Security' })).toBeTruthy()
})

test('no link leaves the page while two-step sign-in is being turned on, so the recovery code is always seen', async () => {
  let turnedOn!: (recoveryCode: string) => void
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.beginTwoStep.mockResolvedValue({ secret: 'JBSWY3DPEHPK3PXP', uri: 'otpauth://totp/Sesame:ada?secret=JBSWY3DPEHPK3PXP&issuer=Sesame' })
  auth.confirmTwoStep.mockReturnValue(new Promise((resolve) => { turnedOn = resolve }))
  const bootstrap = await auth.getAccountBootstrap()
  auth.getAccountBootstrap.mockResolvedValue({ ...bootstrap, capabilities: { ...bootstrap.capabilities, billing: true, twoStep: true }, security: { ...bootstrap.security, passwordSet: true, twoStep: 'off', recoveryCodeSet: false } })
  openAt('/account/security')
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn on two-step sign-in' }))
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.submit(document.getElementById('two-step-form') as HTMLElement)
  await fireEvent.input(await screen.findByLabelText('Code from the app'), { target: { value: '111111' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Turn on' }))
  await waitFor(() => expect(auth.confirmTwoStep).toHaveBeenCalledOnce())
  await fireEvent.click(sidebar().getByRole('link', { name: 'Sync plan' }))
  expect(window.location.pathname).toBe('/account/security')
  turnedOn('ABCDE-FGHJK-MNPQR-STVWX-YZ012')
  expect(await screen.findByText('ABCDE-FGHJK-MNPQR-STVWX-YZ012')).toBeTruthy()
})

function mockSupport() {
  const request = { id: 'r', subject: 'Cannot sign in', status: 'open', category: 'account', messageCount: 1, unreadCount: 0, createdAt: '2026-11-01T10:00:00Z', updatedAt: '2026-11-01T10:00:00Z', autoClosed: false, canClose: true, canReopen: false, appVersion: '', diagnosticCode: '', browserIntegration: '', requestId: '' } as const
  vi.spyOn(support, 'getSupportTickets').mockResolvedValue([request])
  vi.spyOn(support, 'getSupportTicket').mockResolvedValue({ ...request, messages: [] })
  vi.spyOn(support, 'getSupportMetadata').mockRejectedValue(new Error('offline'))
}

test('Support in the sidebar waits while a new request is being sent', async () => {
  let refuse!: (reason: Error) => void
  mockSupport()
  vi.spyOn(support, 'submitSupportRequest').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
  openAt('/support#new-request')
  await screen.findByRole('button', { name: 'All requests' })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Import fails' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after three entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  expect(await fireEvent.click(sidebar().getByRole('link', { name: /Support/ }))).toBe(false)
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect((screen.getByLabelText('Short title') as HTMLInputElement).value).toBe('Import fails')
  refuse(new Error('Try later.'))
  expect((await screen.findByRole('alert')).textContent).toContain('Try later.')
})

test('Support in the sidebar returns to the list and keeps the reply, and waits while one is being sent', async () => {
  let refuse!: (reason: Error) => void
  mockSupport()
  vi.spyOn(support, 'replyToSupportTicket').mockReturnValue(new Promise((_, reject) => { refuse = reject }))
  openAt('/support')
  await fireEvent.click(await screen.findByRole('button', { name: /Cannot sign in/ }))
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  const link = sidebar().getByRole('link', { name: /Support/ })
  expect(await fireEvent.click(link, { ctrlKey: true })).toBe(true)
  await fireEvent.click(screen.getByRole('button', { name: 'Send reply' }))
  expect(await fireEvent.click(link)).toBe(false)
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.getByLabelText('Reply')).toBeTruthy()
  refuse(new Error('Your reply could not be sent.'))
  await screen.findByText('Your reply could not be sent.')
  expect(await fireEvent.click(link)).toBe(false)
  await fireEvent.click(await screen.findByRole('button', { name: /Cannot sign in/ }))
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('One more detail')
})

test('the back button moves focus to the new title when the focused control is gone', async () => {
  auth.listSessions.mockResolvedValue([{ id: 's', label: 'Firefox on Linux', current: true, createdAt: '2026-11-01T10:00:00Z', lastSeenAt: '2026-11-01T10:00:00Z', authenticatedAt: '2026-11-01T10:00:00Z', expiresAt: '2099-01-01T00:00:00Z' }])
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await fireEvent.click(sidebar().getByRole('link', { name: 'Security' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Sign out this browser' }))
  screen.getByLabelText('Account password').focus()
  window.history.back()
  const title = await screen.findByRole('heading', { level: 1, name: 'Overview' })
  await waitFor(() => expect(document.activeElement).toBe(title))
})

test('Page Down scrolls the open page before anything in it has focus', async () => {
  openAt('/account')
  await screen.findByRole('heading', { level: 1, name: 'Overview' })
  const sheet = document.getElementById('top') as HTMLElement
  sheet.style.overflowY = 'auto'
  Object.defineProperties(sheet, { clientHeight: { value: 400 }, scrollHeight: { value: 1200 } })
  ;(document.activeElement as HTMLElement | null)?.blur()
  await fireEvent.keyDown(document.body, { key: 'PageDown' })
  expect(sheet.scrollTop).toBe(350)
})

test('the marker follows the open page in the sidebar', async () => {
  const spots = ['offsetTop', 'offsetLeft', 'offsetWidth', 'offsetHeight'] as const
  const before = spots.map((name) => Object.getOwnPropertyDescriptor(HTMLElement.prototype, name)!)
  Object.defineProperty(HTMLElement.prototype, 'offsetTop', { configurable: true, get(this: HTMLElement) { return this.textContent?.includes('Security') ? 40 : 0 } })
  for (const [name, value] of [['offsetLeft', 0], ['offsetWidth', 200], ['offsetHeight', 38]] as const) Object.defineProperty(HTMLElement.prototype, name, { configurable: true, get: () => value })
  try {
    openAt('/account')
    await screen.findByRole('heading', { level: 1, name: 'Overview' })
    const marker = document.querySelector('.sidebar-nav .marker') as HTMLElement
    await waitFor(() => expect(marker.hidden).toBe(false))
    await fireEvent.click(sidebar().getByRole('link', { name: 'Security' }))
    await waitFor(() => expect(marker.style.transform).toBe('translate(0px, 40px)'))
    expect(marker.style.width).toBe('200px')
  } finally { spots.forEach((name, index) => Object.defineProperty(HTMLElement.prototype, name, before[index])) }
})

test('the earlier Sessions address leads to the browsers also when they could not be loaded', async () => {
  auth.listSessions.mockRejectedValue(new Error('Your signed-in browsers could not be loaded.'))
  openAt('/account/sessions')
  const heading = await screen.findByRole('heading', { level: 2, name: 'Signed-in browsers' })
  await waitFor(() => expect(document.activeElement).toBe(heading))
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
})

test('the phone menu closes when focus moves to the page behind it', async () => {
  openAt('/account')
  const menu = await screen.findByRole('button', { name: 'Menu' })
  await fireEvent.click(menu)
  const link = sidebar().getByRole('link', { name: 'Security' })
  await fireEvent.focusOut(link, { relatedTarget: sidebar().getByRole('link', { name: 'Devices' }) })
  expect(menu.getAttribute('aria-expanded')).toBe('true')
  await fireEvent.focusOut(link, { relatedTarget: document.getElementById('top') })
  expect(menu.getAttribute('aria-expanded')).toBe('false')
})
