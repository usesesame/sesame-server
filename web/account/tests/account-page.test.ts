import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Account, AccountBootstrap, AccountSession, DesktopDevice, SyncVaultStatus } from '../src/lib/auth'

const auth = vi.hoisted(() => ({
  beginTwoStep: vi.fn(),
  confirmTwoStep: vi.fn(),
  removePassword: vi.fn(),
  turnOffTwoStep: vi.fn(),
  cancelDesktopLink: vi.fn(),
  changePassword: vi.fn(),
  checkUsername: vi.fn(),
  chooseUsername: vi.fn(),
  confirmRecoveryEmail: vi.fn(),
  listNotices: vi.fn(),
  removeRecoveryEmail: vi.fn(),
  replaceRecoveryCode: vi.fn(),
  requestRecoveryEmail: vi.fn(),
  createDesktopLink: vi.fn(),
  deleteAccount: vi.fn(),
  deleteSyncVault: vi.fn(),
  getAccountBootstrap: vi.fn(),
  getRegistrationStatus: vi.fn(),
  getAccountActivity: vi.fn(),
  getNotificationPreferences: vi.fn(),
  updateNotificationPreferences: vi.fn(),
  getDesktopLink: vi.fn(),
  getSyncVault: vi.fn(),
  listDesktopDevices: vi.fn(),
  listSessions: vi.fn(),
  reauthenticate: vi.fn(),
  requestEmailChange: vi.fn(),
  requestEmailVerification: vi.fn(),
  revokeAllSessions: vi.fn(),
  revokeDesktopDevice: vi.fn(),
  renameDesktopDevice: vi.fn(),
  revokeSession: vi.fn(),
  setupPassword: vi.fn(),
  signOut: vi.fn(),
}))

const passkey = vi.hoisted(() => ({
  confirmWithPasskey: vi.fn(),
  deletePasskey: vi.fn(),
  listPasskeys: vi.fn(),
  passkeysSupported: vi.fn(() => false),
  registerPasskey: vi.fn(),
}))

const capabilities = vi.hoisted(() => ({
  capabilities: vi.fn(),
  capabilityEnabled: (config: { features: Record<string, boolean> }, feature: string) => config.features[feature] === true,
}))

const billing = vi.hoisted(() => ({ getBillingState: vi.fn() }))

vi.mock('../src/lib/auth', () => auth)
vi.mock('../src/lib/billing', () => billing)
vi.mock('../src/lib/passkey', () => passkey)
vi.mock('../src/lib/capabilities', () => capabilities)
vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: '' }))

import AccountPage from '../src/pages/AccountPage.svelte'
import { ApiError } from '../src/lib/api'
import { when, whenLastSeen } from '../src/lib/when'

const account: Account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: true }
const authenticated = { state: 'authenticated', account } as const

function bootstrap(overrides: Partial<AccountBootstrap> = {}): AccountBootstrap {
  return {
    account,
    deploymentProfile: 'project',
    access: { betaAccess: true, emailVerified: true, downloadsAllowed: true, licences: [] },
    licences: [],
    capabilities: { desktopLinking: true, passkeys: true, browserHelper: false, notifications: true },
    notificationCounts: { security: 0, support: 0, product: 0 },
    security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false },
    ...overrides,
  }
}

function mockAccess(data = bootstrap()) {
  auth.getAccountBootstrap.mockResolvedValue(data)
  mockCapabilities()
}

function mockCapabilities() {
  capabilities.capabilities.mockResolvedValue({
    schemaVersion: 1,
    minimumDesktopVersion: '0.1.0',
    latestDesktopVersion: '0.1.0',
    features: { desktopLinking: true, downloads: false },
    serviceStatus: {},
    expiresAt: '2099-01-01T00:00:00Z',
  })
}

beforeEach(() => {
  auth.getRegistrationStatus.mockResolvedValue({ emailDeliveryAvailable: true })
  auth.listNotices.mockResolvedValue([])
  auth.getAccountActivity.mockResolvedValue([])
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  auth.listSessions.mockResolvedValue([])
  auth.checkUsername.mockResolvedValue(true)
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    disconnect() {}
  })
})

afterEach(() => {
  cleanup()
  Object.values(auth).forEach((mock) => mock.mockReset())
  Object.values(passkey).forEach((mock) => mock.mockReset())
  passkey.passkeysSupported.mockReturnValue(false)
  capabilities.capabilities.mockReset()
  billing.getBillingState.mockReset()
  vi.unstubAllGlobals()
  window.history.replaceState({}, '', '/account')
})

const loadedOverview = () => screen.findByRole('heading', { name: 'Connect your desktop' })

test('loads and saves the optional notification preferences', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: true, supportReplies: false, productAnnouncements: false })
  auth.updateNotificationPreferences.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  const betaReleases = await screen.findByRole('checkbox', { name: 'New beta releases' }) as HTMLInputElement
  await vi.waitFor(() => expect(betaReleases.checked).toBe(true))
  expect((screen.getByRole('checkbox', { name: 'Support replies' }) as HTMLInputElement).checked).toBe(false)
  expect((screen.getByRole('checkbox', { name: 'Product announcements' }) as HTMLInputElement).checked).toBe(false)
  await fireEvent.click(screen.getByRole('checkbox', { name: 'Support replies' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('Saved.')).toBeTruthy()
  expect(auth.updateNotificationPreferences).toHaveBeenCalledWith({ betaReleases: true, supportReplies: true, productAnnouncements: false })
})

test.each(['preferences', 'verification'])('a refused %s change is shown at the bottom and leaves the open form alone', async (kind) => {
  const person = kind === 'verification' ? { ...account, ready: false } : named
  mockAccess(bootstrap({ account: person }))
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: true, supportReplies: true, productAnnouncements: false })
  auth.updateNotificationPreferences.mockRejectedValue(new Error('Try later.'))
  auth.requestEmailVerification.mockRejectedValue(new Error('Try later.'))
  auth.reauthenticate.mockRejectedValue(new Error('That password is not right.'))
  render(AccountPage, { account: person, authState: { state: 'authenticated', account: person }, onSignedOut: vi.fn(), tab: 'overview' })
  await fireEvent.click(await screen.findByRole('button', { name: kind === 'verification' ? 'Change email' : 'Add' }))
  const form = document.querySelector('form.row-form') as HTMLFormElement
  await fireEvent.input(form.querySelector('input[type="email"]')!, { target: { value: 'new@example.invalid' } })
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.submit(form)
  expect((await within(form).findByRole('alert')).textContent).toBe('That password is not right.')
  await fireEvent.click(await screen.findByRole('button', { name: kind === 'verification' ? /verification/i : 'Save' }))
  expect((await screen.findByText('Try later.')).closest('form')).toBeNull()
  expect(within(form).getByRole('alert').textContent).toBe('That password is not right.')
})

test('a slow first look at the activity cannot replace the one after a change', async () => {
  mockAccess()
  let finish!: (value: never[]) => void
  auth.getAccountActivity.mockReturnValueOnce(new Promise((resolve) => { finish = resolve })).mockResolvedValue([{ id: 'a', type: 'fictional_change', label: '', createdAt: '2026-11-01T10:00:00Z', expiresAt: '2099-01-01T00:00:00Z' }])
  auth.changePassword.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Change password' }))
  await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.input(screen.getByLabelText('New password'), { target: { value: 'fictional-new-password' } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: 'fictional-new-password' } })
  await fireEvent.submit(document.getElementById('password-form')!)
  expect(await screen.findByText('Fictional change')).toBeTruthy()
  finish([])
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByText('Fictional change')).toBeTruthy()
  expect(screen.queryByText('Nothing yet.')).toBeNull()
})

test('shows a preference loading failure', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockRejectedValue(new Error('The account service is temporarily unavailable.'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  expect((await screen.findByRole('alert')).textContent).toContain('The account service is temporarily unavailable.')
})

test('has no downloads tab because every release is public', async () => {
  mockAccess()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await loadedOverview()
  expect(screen.queryByText('Downloads')).toBeNull()
})

test('the overview leaves access, licences and signing out to other places', async () => {
  mockAccess(bootstrap({
    access: { betaAccess: true, emailVerified: true, downloadsAllowed: true, licences: [{ id: 'licence-test', product: 'Sesame Pro', status: 'active', issuedAt: '2026-08-01T00:00:00Z' }] },
    notificationCounts: { security: 0, support: 3, product: 0 },
  }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await loadedOverview()
  for (const gone of ['3 unread', 'Beta access', 'Granted', 'Licences', 'Up to date']) expect(screen.queryByText(gone)).toBeNull()
  expect(screen.getByRole('heading', { level: 1, name: 'Overview' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Sign out' })).toBeNull()
})

test('shows the signed-out state without an account', () => {
  render(AccountPage, { account: null, authState: { state: 'anonymous' }, onSignedOut: vi.fn() })
  expect(screen.getByText('You are signed out')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Sign in' })).toBeTruthy()
})

test('asks an account without credentials to set a password and then hides the prompt', async () => {
  mockAccess(bootstrap({ security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: true } }))
  auth.setupPassword.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })

  expect(await screen.findByText('Set a password')).toBeTruthy()
  await fireEvent.input(screen.getAllByLabelText(/new password/i)[0], { target: { value: 'fictional-first-password' } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: 'fictional-first-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect(auth.setupPassword).toHaveBeenCalledWith('fictional-first-password')
  expect(await screen.findByText('Password set.')).toBeTruthy()
  expect(screen.queryByText('Set a password')).toBeNull()
})

test('does not ask for a password when the account already has credentials', async () => {
  mockAccess()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  expect(await loadedOverview()).toBeTruthy()
  expect(screen.queryByText('Set a password')).toBeNull()
})

test('a new account is told to verify its email first and can send the link again', async () => {
  const unverified: Account = { ...account, emailVerified: false, ready: false }
  mockAccess(bootstrap({ account: unverified, access: { betaAccess: true, emailVerified: false, downloadsAllowed: true, licences: [] } }))
  auth.requestEmailVerification.mockResolvedValue(undefined)
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn() })
  const step = (await screen.findByRole('heading', { name: 'Verify your email' })).closest('section') as HTMLElement
  expect(within(step).getByText(/tester@example.invalid/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Send verification email' }))
  expect(auth.requestEmailVerification).toHaveBeenCalledOnce()
})

test('an unverified account sees where its link went and what happened to it', async () => {
  const unverified: Account = { ...account, emailVerified: false, ready: false }
  mockAccess(bootstrap({
    account: unverified,
    access: { betaAccess: true, emailVerified: false, downloadsAllowed: true, licences: [] },
    verificationEmail: { state: 'failed', lastAttemptAt: '2026-11-21T14:02:00Z' },
  }))
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn() })
  expect(await screen.findByText('We could not deliver the link to tester@example.invalid. Check the address is right, then send it again.')).toBeTruthy()
  const step = screen.getByRole('heading', { name: 'Verify your email' }).closest('section') as HTMLElement
  expect(within(step).getAllByRole('button')).toHaveLength(1)
})

test('sending the link again refreshes the delivery state', async () => {
  const unverified: Account = { ...account, emailVerified: false, ready: false }
  const access = { betaAccess: true, emailVerified: false, downloadsAllowed: true, licences: [] }
  auth.getAccountBootstrap
    .mockResolvedValueOnce(bootstrap({ account: unverified, access, verificationEmail: { state: 'failed' } }))
    .mockResolvedValue(bootstrap({ account: unverified, access, verificationEmail: { state: 'waiting' } }))
  mockCapabilities()
  auth.requestEmailVerification.mockResolvedValue(undefined)
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn() })
  await screen.findByText(/We could not deliver the link/)
  await fireEvent.click(screen.getByRole('button', { name: 'Send verification email' }))
  expect(await screen.findByText('We are sending the link to tester@example.invalid now. It can take a few minutes.')).toBeTruthy()
  expect(auth.getAccountBootstrap).toHaveBeenCalledTimes(2)
})

test('the Desktops page explains why linking waits and shows the delivery state', async () => {
  const unverified: Account = { ...account, emailVerified: false, ready: false }
  mockAccess(bootstrap({
    account: unverified,
    access: { betaAccess: true, emailVerified: false, downloadsAllowed: true, licences: [] },
    verificationEmail: { state: 'delayed', lastAttemptAt: '2026-11-21T14:02:00Z' },
  }))
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue(null)
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByText(/Sending the link to tester@example.invalid did not work/)).toBeTruthy()
  expect(screen.getByText('Verify your email before connecting a device.')).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Download Sesame' })).toBeNull()
})

test('a verified account with no desktop is pointed at connecting one, and the button asks for the Desktops page', async () => {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue(null)
  const onSelectTab = vi.fn()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), onSelectTab })
  expect(await screen.findByRole('heading', { name: 'Connect your desktop' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download Sesame' }).getAttribute('href')).toBe('https://website.test.invalid/releases')
  await fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect(onSelectTab).toHaveBeenCalledWith('devices')
})

test('an account that already has a desktop shows no next step', async () => {
  mockAccess(bootstrap({ mail: { url: 'https://mail.example.invalid/', hasMailbox: true }, security: { activeSessions: 2, connectedDesktops: 2, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false } }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await screen.findByText('Mailbox ready')
  expect(screen.queryByRole('heading', { name: 'Connect your desktop' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Verify your email' })).toBeNull()
})

test('an account without beta access is told how to ask, not shown the connect step', async () => {
  mockAccess(bootstrap({ access: { betaAccess: false, emailVerified: true, downloadsAllowed: true, licences: [] } }))
  render(AccountPage, { account: { ...account, betaAccess: false }, authState: { state: 'authenticated', account: { ...account, betaAccess: false } }, onSignedOut: vi.fn() })
  expect(await screen.findByRole('heading', { name: 'Ask for beta access' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Ask for access' }).getAttribute('href')).toBe('/support?category=account#new-request')
})

test('no step is shown before the account details have loaded', () => {
  auth.getAccountBootstrap.mockReturnValue(new Promise(() => {}))
  capabilities.capabilities.mockReturnValue(new Promise(() => {}))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  expect(screen.queryByRole('heading', { name: 'Connect your desktop' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Verify your email' })).toBeNull()
})

const desktop: DesktopDevice = {
  deviceId: 'device-studio',
  deviceName: 'Studio desktop',
  connectedAt: '2026-11-01T09:00:00Z',
  expiresAt: '2027-11-01T09:00:00Z',
} as DesktopDevice

async function openDesktops() {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([desktop])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  return (await screen.findByText('Studio desktop')).closest('li') as HTMLElement
}

test('removing a desktop asks first, names it and the consequence, and sends nothing on the first click', async () => {
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  expect(row.textContent).toContain('Remove Studio desktop? Its vault stays on it.')
  expect(within(row).getByRole('button', { name: 'Remove device' })).toBeTruthy()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeDesktopDevice).not.toHaveBeenCalled()
})

test('cancelling the desktop confirmation puts the row back without a request', async () => {
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  expect(within(row).getByRole('button', { name: 'Remove Studio desktop' })).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Remove device' })).toBeNull()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeDesktopDevice).not.toHaveBeenCalled()
})

test('confirming without the password explains it on the row and moves focus to the password field', async () => {
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove device' }))
  expect(within(row).getByRole('alert').textContent).toBe('Enter your account password, then remove the device again.')
  expect(document.activeElement).toBe(within(row).getByLabelText('Account password'))
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeDesktopDevice).not.toHaveBeenCalled()
})

test('confirming with the password checks it and then removes the desktop', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeDesktopDevice.mockResolvedValue(undefined)
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove device' }))
  await vi.waitFor(() => expect(screen.queryByText('Studio desktop')).toBeNull())
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.revokeDesktopDevice).toHaveBeenCalledWith('device-studio')
})

test('a wrong password is reported on the desktop row that was confirmed', async () => {
  auth.reauthenticate.mockRejectedValue(new Error('That password is not correct.'))
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-wrong-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove device' }))
  expect((await within(row).findByRole('alert')).textContent).toBe('That password is not correct.')
  expect(auth.revokeDesktopDevice).not.toHaveBeenCalled()
})

const sessions: AccountSession[] = [
  { id: 'session-here', label: 'Firefox on Linux', current: true, lastSeenAt: '2026-11-15T09:00:00Z', expiresAt: '2026-12-15T09:00:00Z' },
  { id: 'session-other', label: 'Safari on macOS', current: false, createdAt: '2026-11-08T09:00:00Z', lastSeenAt: '2026-11-10T09:00:00Z', expiresAt: '2026-12-10T09:00:00Z' },
] as AccountSession[]

async function openSessions() {
  mockAccess()
  auth.listSessions.mockResolvedValue(sessions)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await screen.findByText('Safari on macOS')
}

test('revoking another session asks first and sends nothing until it is confirmed', async () => {
  await openSessions()
  const row = screen.getByText('Safari on macOS').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ }))
  expect(row.textContent).toContain('Sign out Safari on macOS?')
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeSession).not.toHaveBeenCalled()
  await fireEvent.click(within(row).getByRole('button', { name: 'Sign out' }))
  expect(within(row).getByRole('alert').textContent).toBe('Enter your account password, then sign it out again.')
  expect(document.activeElement).toBe(within(row).getByLabelText('Account password'))
  expect(auth.revokeSession).not.toHaveBeenCalled()
})

test('revoking the current session says this browser is signed out, and confirming signs out', async () => {
  const assign = vi.fn()
  vi.stubGlobal('location', { assign, search: '', pathname: '/account', hash: '', origin: 'http://localhost', href: 'http://localhost/account' })
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeSession.mockResolvedValue(undefined)
  await openSessions()
  const row = screen.getByText('Firefox on Linux').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: 'Sign out this browser' }))
  expect(row.textContent).toContain('Sign out this browser?')
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  expect(auth.revokeSession).not.toHaveBeenCalled()
  await fireEvent.click(within(row).getByRole('button', { name: 'Sign out' }))
  await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('/login'))
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.revokeSession).toHaveBeenCalledWith('session-here')
})

test('cancelling a session confirmation keeps the session', async () => {
  await openSessions()
  const row = screen.getByText('Safari on macOS').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ }))
  await fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  expect(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ })).toBeTruthy()
  expect(auth.revokeSession).not.toHaveBeenCalled()
})

async function openPasskeys() {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.listPasskeys.mockResolvedValue([{ id: 'passkey-laptop', name: 'Work laptop', createdAt: '2026-10-01T09:00:00Z' }])
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  return (await screen.findByText('Work laptop')).closest('li') as HTMLElement
}

test('removing a passkey asks first and points at the password field when it is empty', async () => {
  const row = await openPasskeys()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove' }))
  expect(row.textContent).toContain('Remove the passkey "Work laptop"? It can no longer sign in to this account.')
  expect(passkey.deletePasskey).not.toHaveBeenCalled()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove passkey' }))
  expect(within(row).getByRole('alert').textContent).toBe('Enter your account password, then remove the passkey again.')
  expect(document.activeElement).toBe(within(row).getByLabelText('Account password'))
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(passkey.deletePasskey).not.toHaveBeenCalled()
})

test('a confirmed passkey removal checks the password first', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  passkey.deletePasskey.mockResolvedValue(undefined)
  const row = await openPasskeys()
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  const passkeyForm = screen.getByRole('button', { name: 'Add passkey' }).closest('form') as HTMLElement
  await fireEvent.input(within(passkeyForm).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove' }))
  await fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  expect(passkey.deletePasskey).not.toHaveBeenCalled()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove' }))
  const field = within(row).getByLabelText('Account password') as HTMLInputElement
  expect(field.value).toBe('')
  await fireEvent.input(field, { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove passkey' }))
  await vi.waitFor(() => expect(screen.queryByText('Work laptop')).toBeNull())
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(passkey.deletePasskey).toHaveBeenCalledWith('passkey-laptop')
})

test('Security holds sign-in, and the email address and optional emails live on Overview', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: true, productAnnouncements: false })
  const security = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  expect(screen.queryByText('Recent confirmation required')).toBeNull()
  expect(screen.getByRole('heading', { level: 2, name: 'Sign-in' })).toBeTruthy()
  expect(screen.getByRole('heading', { level: 3, name: 'Password' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Email address' })).toBeNull()
  expect(screen.queryByRole('group', { name: 'Optional email notifications' })).toBeNull()
  expect(auth.getNotificationPreferences).not.toHaveBeenCalled()
  security.unmount()

  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  expect(screen.getByRole('heading', { level: 3, name: 'Email address' })).toBeTruthy()
  expect(screen.getByRole('heading', { level: 2, name: 'Emails from us' })).toBeTruthy()
  const group = screen.getByRole('group', { name: 'Optional email notifications' })
  expect(within(group).getAllByRole('checkbox')).toHaveLength(3)
  expect(within(group).queryByRole('button')).toBeNull()
  expect(screen.getByText('Sign-in and security emails are always sent.')).toBeTruthy()
  await vi.waitFor(() => expect(auth.getNotificationPreferences).toHaveBeenCalled())
})

test('delete account opens the typed confirmation and keeps the password and DELETE gate', async () => {
  mockAccess()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await loadedOverview()
  expect(screen.getByText('Your synced vault goes with it. Vaults on your devices stay.')).toBeTruthy()
  const open = screen.getByRole('button', { name: 'Delete account' })
  expect(open.className).toContain('button-danger-text')
  await fireEvent.click(open)
  const submit = screen.getByRole('button', { name: 'Delete permanently' }) as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  const deleteForm = submit.closest('form') as HTMLFormElement
  await fireEvent.input(within(deleteForm).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  expect(submit.disabled).toBe(true)
  await fireEvent.input(screen.getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  expect(submit.disabled).toBe(false)
  expect(auth.deleteAccount).not.toHaveBeenCalled()
})

test('delete account says when the mail and its backups go, only with a mailbox', async () => {
  const promise = 'Mail is gone within a day. Backups expire later.'
  mockAccess(bootstrap({ mail: { url: 'https://mail.example.invalid/', hasMailbox: true } }))
  const withMail = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  expect(await screen.findByText(promise)).toBeTruthy()
  withMail.unmount()

  mockAccess(bootstrap({ mail: { url: 'https://mail.example.invalid/', hasMailbox: false } }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await screen.findByText('No mailbox yet')
  expect(screen.queryByText(promise)).toBeNull()
})

async function openPasskeyDelete(onSignedOut = vi.fn()) {
  mockAccess(passkeyOnlyBootstrap())
  render(AccountPage, { account, authState: authenticated, onSignedOut })
  await loadedOverview()
  await fireEvent.click(screen.getByRole('button', { name: 'Delete account' }))
  await vi.waitFor(() => expect(screen.queryByLabelText('Account password')).toBeNull())
  const submit = screen.getByRole('button', { name: 'Delete permanently' }) as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  await fireEvent.input(screen.getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  expect(submit.disabled).toBe(false)
  await fireEvent.submit(submit.closest('form') as HTMLFormElement)
}

test('an account with only a passkey deletes itself after the passkey check', async () => {
  const onSignedOut = vi.fn()
  passkey.confirmWithPasskey.mockResolvedValue(undefined)
  auth.deleteAccount.mockResolvedValue(undefined)
  await openPasskeyDelete(onSignedOut)
  await vi.waitFor(() => expect(onSignedOut).toHaveBeenCalledTimes(1))
  expect(auth.deleteAccount).toHaveBeenCalledWith('')
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(passkey.confirmWithPasskey.mock.invocationCallOrder[0]).toBeLessThan(auth.deleteAccount.mock.invocationCallOrder[0])
})

test('a cancelled passkey check deletes nothing and says why', async () => {
  passkey.confirmWithPasskey.mockRejectedValue(new Error('The passkey check was cancelled.'))
  await openPasskeyDelete()
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.deleteAccount).not.toHaveBeenCalled()
})

test('activity rows read as sentences with the time beside them', async () => {
  mockAccess()
  auth.getAccountActivity.mockResolvedValue([
    { id: 'event-1', type: 'sign_in', label: 'Passkey', metadata: { method: 'passkey' }, createdAt: '2026-11-14T09:41:00Z', expiresAt: '2027-11-14T09:41:00Z' },
    { id: 'event-2', type: 'desktop_revoked', label: 'Sesame desktop', createdAt: '2026-11-13T18:05:00Z', expiresAt: '2027-11-13T18:05:00Z' },
    { id: 'event-3', type: 'something_new', label: 'Sesame account', createdAt: '2026-11-12T08:00:00Z', expiresAt: '2027-11-12T08:00:00Z' },
  ])
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  expect(await screen.findByText('Signed in with a passkey')).toBeTruthy()
  expect(screen.getByText('Removed a device')).toBeTruthy()
  expect(screen.getByText('Something new')).toBeTruthy()
  expect(screen.queryByText('desktop revoked')).toBeNull()
  const time = (screen.getByText('Signed in with a passkey').closest('li') as HTMLElement).querySelector('time')
  expect(time?.getAttribute('datetime')).toBe('2026-11-14T09:41:00Z')
})

test('page headers hold only the title, and the account email is not repeated on the page', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  auth.listSessions.mockResolvedValue(sessions)
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.getAccountActivity.mockResolvedValue([])
  for (const [tab, title] of [['overview', 'Overview'], ['security', 'Security'], ['devices', 'Devices']] as const) {
    const view = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab })
    const header = screen.getByRole('heading', { level: 1, name: title }).closest('.page-header') as HTMLElement
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(header.textContent?.trim()).toBe(title)
    const occurrences = (document.body.textContent?.match(/tester@example\.invalid/g) ?? []).length
    expect(occurrences).toBe(tab === 'overview' ? 1 : 0)
    view.unmount()
  }
})

test('the email form opens from its row and still confirms the password before asking for the change', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.requestEmailChange.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  const open = screen.getByRole('button', { name: 'Change email' })
  expect(open.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByLabelText('New email')).toBeNull()
  await fireEvent.click(open)
  expect(open.getAttribute('aria-expanded')).toBe('true')
  await fireEvent.input(screen.getByLabelText('New email'), { target: { value: 'new@example.invalid' } })
  const form = screen.getByRole('button', { name: 'Send link' }).closest('form') as HTMLElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.submit(form)
  await vi.waitFor(() => expect(auth.requestEmailChange).toHaveBeenCalledWith('new@example.invalid'))
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.requestEmailChange.mock.invocationCallOrder[0])
})

test('the password form opens from its row and keeps the length and match checks before any request', async () => {
  mockAccess()
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fireEvent.click(screen.getByRole('button', { name: 'Change password' }))
  await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'fictional-old-password' } })
  await fireEvent.input(screen.getByLabelText('New password'), { target: { value: 'fictional-new-password' } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: 'fictional-other-password' } })
  await fireEvent.submit(screen.getByRole('button', { name: 'Save password' }).closest('form') as HTMLElement)
  expect((await screen.findByRole('alert')).textContent).toBe('The new passwords do not match.')
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.changePassword).not.toHaveBeenCalled()
})

test('a desktop code shows its characters in groups with the time left', async () => {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.createDesktopLink.mockResolvedValue({ state: 'pending', linkId: 'link-test', code: 'SESAME-K7QF2M9XTR4BH8WN', expiresAt: new Date(Date.now() + 600_000).toISOString() })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByRole('button', { name: 'Get a code' })).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  await screen.findByText(/The code works once/)
  expect(screen.getByText(/Settings in Sesame, then Account/)).toBeTruthy()
  const groups = [...document.querySelectorAll('.code-group')].map((node) => node.textContent)
  expect(groups).toEqual(['K7QF', '2M9X', 'TR4B', 'H8WN'])
  expect(screen.getByText('SESAME-K7QF2M9XTR4BH8WN')).toBeTruthy()
  expect(screen.getByLabelText(/seconds remaining/)).toBeTruthy()
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
})

test('the Desktops page has no separate password notice, and the password sits beside Get a code', async () => {
  const row = await openDesktops()
  await fireEvent.click(screen.getByRole('button', { name: 'Connect a device' }))
  expect(screen.queryByText('Account password required')).toBeNull()
  expect(screen.getByRole('link', { name: 'Download Sesame' }).getAttribute('href')).toBe('https://website.test.invalid/releases')
  const create = screen.getByRole('button', { name: 'Get a code' })
  expect(within(create.parentElement as HTMLElement).getByLabelText('Account password')).toBeTruthy()
  expect(screen.getAllByLabelText('Account password')).toHaveLength(1)
  expect(within(row).queryByLabelText('Account password')).toBeNull()
})

test('a password typed to connect a device never answers for removing one', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeDesktopDevice.mockResolvedValue(undefined)
  const row = await openDesktops()
  await fireEvent.click(screen.getByRole('button', { name: 'Connect a device' }))
  const connect = screen.getByLabelText('Account password') as HTMLInputElement
  await fireEvent.input(connect, { target: { value: 'fictional-connect-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  const remove = within(row).getByLabelText('Account password') as HTMLInputElement
  expect(remove.value).toBe('')
  await fireEvent.input(remove, { target: { value: 'fictional-account-password' } })
  expect(connect.value).toBe('fictional-connect-password')
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove device' }))
  await vi.waitFor(() => expect(auth.revokeDesktopDevice).toHaveBeenCalledWith('device-studio'))
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith('fictional-account-password')
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.revokeDesktopDevice.mock.invocationCallOrder[0])
})

test('renaming a desktop asks for the password in the same row and checks it before the rename', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.renameDesktopDevice.mockResolvedValue(undefined)
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Rename Studio desktop' }))
  await fireEvent.input(within(row).getByLabelText('Device name'), { target: { value: 'Studio tower' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Save name' }))
  expect((await within(row).findByRole('alert')).textContent).toBe('Enter your website account password to continue.')
  expect(auth.renameDesktopDevice).not.toHaveBeenCalled()
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Save name' }))
  await vi.waitFor(() => expect(auth.renameDesktopDevice).toHaveBeenCalledWith('device-studio', 'Studio tower'))
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
})

test('a Devices page without devices goes straight to connecting one', async () => {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByRole('heading', { level: 2, name: 'Connect a device' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download Sesame' }).getAttribute('href')).toBe('https://website.test.invalid/releases')
  expect(screen.queryByRole('heading', { name: 'Connected' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull()
})


test('Sessions shows a password field only where a revoke needs it', async () => {
  await openSessions()
  const row = screen.getByText('Safari on macOS').closest('li') as HTMLElement
  expect(screen.queryAllByLabelText('Account password')).toHaveLength(0)
  await fireEvent.click(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ }))
  expect(screen.getAllByLabelText('Account password')).toHaveLength(1)
  expect(within(row).getByLabelText('Account password')).toBeTruthy()
})

function deferred<T = void>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail })
  return { promise, resolve, reject }
}

test('a password typed for one session does not skip the confirmation for revoking every session', async () => {
  const assign = vi.fn()
  vi.stubGlobal('location', { assign, search: '', pathname: '/account', hash: '', origin: 'http://localhost', href: 'http://localhost/account' })
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeAllSessions.mockResolvedValue(undefined)
  await openSessions()
  const row = screen.getByText('Safari on macOS').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out everywhere' }))
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeAllSessions).not.toHaveBeenCalled()
  expect(assign).not.toHaveBeenCalled()
  expect(within(row).getByRole('button', { name: /^Sign out Safari on macOS/ })).toBeTruthy()
  const confirm = screen.getByRole('group', { name: 'Sign out everywhere?' }).closest('li') as HTMLElement
  expect(confirm.textContent).toContain('This browser too, and your devices are disconnected.')
  expect(screen.getAllByRole('button', { name: 'Sign out everywhere' })).toHaveLength(1)
  await fireEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('group', { name: 'Sign out everywhere?' })).toBeNull()
  expect(auth.revokeAllSessions).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out everywhere' }))
  const reopened = screen.getByRole('group', { name: 'Sign out everywhere?' })
  expect((within(reopened).getByLabelText('Account password') as HTMLInputElement).value).toBe('')
  await fireEvent.input(within(reopened).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(reopened).getByRole('button', { name: 'Sign out everywhere' }))
  await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('/login'))
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.revokeAllSessions.mock.invocationCallOrder[0])
})

test('confirming every session without the password explains it and sends nothing', async () => {
  await openSessions()
  await fireEvent.click(screen.getByRole('button', { name: 'Sign out everywhere' }))
  const confirm = screen.getByRole('group', { name: 'Sign out everywhere?' }).closest('li') as HTMLElement
  await fireEvent.click(within(confirm).getByRole('button', { name: 'Sign out everywhere' }))
  expect(within(confirm).getByRole('alert').textContent).toBe('Enter your account password, then sign out everywhere again.')
  expect(document.activeElement).toBe(within(confirm).getByLabelText('Account password'))
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.revokeAllSessions).not.toHaveBeenCalled()
})

const secondDesktop: DesktopDevice = {
  deviceId: 'device-laptop',
  deviceName: 'Travel laptop',
  connectedAt: '2026-11-02T09:00:00Z',
  expiresAt: '2027-11-02T09:00:00Z',
} as DesktopDevice

async function openTwoDesktops() {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([desktop, secondDesktop])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  const first = (await screen.findByText('Studio desktop')).closest('li') as HTMLElement
  const second = screen.getByText('Travel laptop').closest('li') as HTMLElement
  return { first, second }
}

test('another desktop row cannot be opened while a removal is in flight, and the result stays on its own row', async () => {
  const removal = deferred()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeDesktopDevice.mockReturnValue(removal.promise)
  const { first, second } = await openTwoDesktops()
  await fireEvent.click(within(first).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.input(within(first).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(first).getByRole('button', { name: 'Remove device' }))
  await vi.waitFor(() => expect(auth.revokeDesktopDevice).toHaveBeenCalledWith('device-studio'))
  const otherRemove = within(second).getByRole('button', { name: 'Remove Travel laptop' }) as HTMLButtonElement
  const otherRename = within(second).getByRole('button', { name: 'Rename Travel laptop' }) as HTMLButtonElement
  expect(otherRemove.matches(':disabled')).toBe(true)
  expect(otherRename.matches(':disabled')).toBe(true)
  expect((screen.getByRole('button', { name: 'Connect a device' }) as HTMLButtonElement).matches(':disabled')).toBe(true)
  otherRemove.click()
  otherRename.click()
  expect(within(second).queryByRole('button', { name: 'Remove device' })).toBeNull()
  expect(within(second).queryByLabelText('Device name')).toBeNull()
  removal.resolve()
  await vi.waitFor(() => expect(screen.queryByText('Studio desktop')).toBeNull())
  expect(within(second).getByRole('button', { name: 'Remove Travel laptop' })).toBeTruthy()
  await vi.waitFor(() => expect((within(second).getByRole('button', { name: 'Remove Travel laptop' }) as HTMLButtonElement).matches(':disabled')).toBe(false))
  expect(within(second).queryByRole('button', { name: 'Remove device' })).toBeNull()
  expect(auth.revokeDesktopDevice).toHaveBeenCalledOnce()
})

test('a failed desktop removal is reported on its own row and leaves the other row closed', async () => {
  const removal = deferred()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeDesktopDevice.mockReturnValue(removal.promise)
  const { first, second } = await openTwoDesktops()
  await fireEvent.click(within(first).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.input(within(first).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(first).getByRole('button', { name: 'Remove device' }))
  await vi.waitFor(() => expect(auth.revokeDesktopDevice).toHaveBeenCalled())
  within(second).getByRole('button', { name: 'Remove Travel laptop' }).click()
  removal.reject(new Error('That desktop could not be reached.'))
  expect((await within(first).findByRole('alert')).textContent).toBe('That desktop could not be reached.')
  expect(within(second).queryByRole('alert')).toBeNull()
  expect(within(second).queryByRole('button', { name: 'Remove device' })).toBeNull()
  expect((within(first).getByLabelText('Account password') as HTMLInputElement).value).toBe('fictional-account-password')
})

test('another desktop row cannot be opened while a rename is in flight', async () => {
  const rename = deferred()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.renameDesktopDevice.mockReturnValue(rename.promise)
  const { first, second } = await openTwoDesktops()
  await fireEvent.click(within(first).getByRole('button', { name: 'Rename Studio desktop' }))
  await fireEvent.input(within(first).getByLabelText('Device name'), { target: { value: 'Studio tower' } })
  await fireEvent.input(within(first).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(first).getByRole('button', { name: 'Save name' }))
  await vi.waitFor(() => expect(auth.renameDesktopDevice).toHaveBeenCalledWith('device-studio', 'Studio tower'))
  expect((within(second).getByRole('button', { name: 'Rename Travel laptop' }) as HTMLButtonElement).matches(':disabled')).toBe(true)
  expect((within(second).getByRole('button', { name: 'Remove Travel laptop' }) as HTMLButtonElement).matches(':disabled')).toBe(true)
  within(second).getByRole('button', { name: 'Remove Travel laptop' }).click()
  expect(within(second).queryByRole('button', { name: 'Remove device' })).toBeNull()
  rename.resolve()
  expect(await screen.findByText('Studio tower')).toBeTruthy()
  expect(within(second).queryByLabelText('Device name')).toBeNull()
  expect(within(second).queryByRole('button', { name: 'Remove device' })).toBeNull()
})

test('another session row cannot be opened while a revocation is in flight', async () => {
  const revocation = deferred()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeSession.mockReturnValue(revocation.promise)
  await openSessions()
  const other = screen.getByText('Safari on macOS').closest('li') as HTMLElement
  const here = screen.getByText('Firefox on Linux').closest('li') as HTMLElement
  await fireEvent.click(within(other).getByRole('button', { name: /^Sign out Safari on macOS/ }))
  await fireEvent.input(within(other).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(other).getByRole('button', { name: 'Sign out' }))
  await vi.waitFor(() => expect(auth.revokeSession).toHaveBeenCalledWith('session-other'))
  expect((within(here).getByRole('button', { name: 'Sign out this browser' }) as HTMLButtonElement).matches(':disabled')).toBe(true)
  expect((screen.getByRole('button', { name: 'Sign out everywhere' }) as HTMLButtonElement).matches(':disabled')).toBe(true)
  within(here).getByRole('button', { name: 'Sign out this browser' }).click()
  screen.getByRole('button', { name: 'Sign out everywhere' }).click()
  expect(within(here).queryByRole('button', { name: 'Sign out' })).toBeNull()
  expect(screen.queryByRole('group', { name: 'Sign out everywhere?' })).toBeNull()
  revocation.reject(new Error('That session could not be revoked right now.'))
  expect((await within(other).findByRole('alert')).textContent).toBe('That session could not be revoked right now.')
  expect(within(here).queryByRole('alert')).toBeNull()
  expect(within(here).getByRole('button', { name: 'Sign out this browser' })).toBeTruthy()
  expect(auth.revokeSession).toHaveBeenCalledOnce()
  expect(auth.revokeAllSessions).not.toHaveBeenCalled()
})

const syncedVault: SyncVaultStatus = { available: true, hasVault: true, approvedDevices: 2, updatedAt: '2026-11-14T08:30:00Z' }

async function openSyncedVault(status: SyncVaultStatus = syncedVault) {
  auth.getSyncVault.mockResolvedValue(status)
  await openDesktops()
  return (await screen.findByText('Synced vault', { selector: 'strong' })).closest('.list-row') as HTMLElement
}

test('removing a desktop says it stays in the synced vault only when the account has one', async () => {
  const syncNote = 'It also stays in your synced vault until you remove it in Sync on another device.'
  await openSyncedVault()
  const row = screen.getByText('Studio desktop').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  expect(row.textContent).toContain('Its vault stays on it. ' + syncNote)
  cleanup()

  auth.getSyncVault.mockResolvedValue({ available: true, hasVault: false, approvedDevices: 0 })
  const plain = await openDesktops()
  await vi.waitFor(() => expect(auth.getSyncVault).toHaveBeenCalled())
  await fireEvent.click(within(plain).getByRole('button', { name: 'Remove Studio desktop' }))
  expect(plain.textContent).toContain('Its vault stays on it.')
  expect(plain.textContent).not.toContain(syncNote)
})

test('the Desktops page shows the synced vault only when the server has one for this account', async () => {
  for (const status of [
    { available: false, hasVault: false, approvedDevices: 0 },
    { available: true, hasVault: false, approvedDevices: 0 },
  ]) {
    auth.getSyncVault.mockResolvedValue(status)
    await openDesktops()
    await vi.waitFor(() => expect(auth.getSyncVault).toHaveBeenCalled())
    expect(screen.queryByRole('heading', { name: 'Synced vault' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Delete synced vault' })).toBeNull()
    cleanup()
    auth.getSyncVault.mockReset()
  }
  auth.getSyncVault.mockRejectedValue(new Error('Your synced vault could not be checked. Try again shortly.'))
  await openDesktops()
  await vi.waitFor(() => expect(auth.getSyncVault).toHaveBeenCalled())
  expect(screen.queryByRole('heading', { name: 'Synced vault' })).toBeNull()
})

test('the synced vault row states its devices and last change and has one delete action', async () => {
  const row = await openSyncedVault()
  expect(screen.getByRole('heading', { level: 2, name: 'Synced vault' })).toBeTruthy()
  expect(row.textContent).toContain('Encrypted copy for 2 devices')
  expect(row.textContent).toContain('Changed')
  expect(within(row).getAllByRole('button').map((button) => button.textContent)).toEqual(['Delete'])
  expect(within(row).getByRole('button', { name: 'Delete synced vault' }).className).toContain('button-danger-text')
  expect(screen.queryByLabelText('Account password')).toBeNull()
})

test('deleting the synced vault asks first, says what stays, and sends nothing on the first click', async () => {
  const row = await openSyncedVault()
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  expect(row.textContent).toContain('Delete the synced vault? The vault on each device stays.')
  await fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  expect(within(row).queryByLabelText('Account password')).toBeNull()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.deleteSyncVault).not.toHaveBeenCalled()
})

test('confirming the synced vault deletion without the password explains it and moves focus to the field', async () => {
  const row = await openSyncedVault()
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  expect(within(row).getByRole('alert').textContent).toBe('Enter your account password, then delete the synced vault again.')
  expect(document.activeElement).toBe(within(row).getByLabelText('Account password'))
  expect(auth.deleteSyncVault).not.toHaveBeenCalled()
})

test('confirming with the password checks it, deletes the synced vault and removes the row', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.deleteSyncVault.mockResolvedValue(undefined)
  const row = await openSyncedVault()
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  expect(await screen.findByText('Synced vault deleted.')).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Synced vault' })).toBeNull()
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.deleteSyncVault.mock.invocationCallOrder[0])
  expect(screen.getByText('Studio desktop')).toBeTruthy()
})

test('a failed synced vault deletion is reported on its row and keeps the row', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.deleteSyncVault.mockRejectedValue(new Error('Your synced vault could not be deleted. Try again shortly.'))
  const row = await openSyncedVault()
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  expect((await within(row).findByRole('alert')).textContent).toBe('Your synced vault could not be deleted. Try again shortly.')
  expect(screen.getByRole('heading', { name: 'Synced vault' })).toBeTruthy()
})

function billingBootstrap(billingOn: boolean, licences: AccountBootstrap['access']['licences'] = []) {
  const base = bootstrap()
  return bootstrap({
    capabilities: { ...base.capabilities, billing: billingOn },
    access: { ...base.access, licences },
    licences,
  })
}

async function openDesktopsWith(data: AccountBootstrap) {
  mockAccess(data)
  auth.getSyncVault.mockResolvedValue(syncedVault)
  auth.listDesktopDevices.mockResolvedValue([desktop])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await screen.findByText('Synced vault', { selector: 'strong' })
}

test('the synced vault section links to the plan page when billing is on and the account has no plan', async () => {
  for (const state of ['none', 'ended'] as const) {
    billing.getBillingState.mockResolvedValue({ state, cancelAtPeriodEnd: false })
    await openDesktopsWith(billingBootstrap(true))
    const link = await screen.findByRole('link', { name: 'Start one' })
    expect(link.getAttribute('href')).toBe('/account/billing')
    expect(screen.getByText(/No Sync plan yet\./)).toBeTruthy()
    cleanup()
    billing.getBillingState.mockReset()
  }
})

test('the synced vault section has no plan line when a plan exists or Sync is licensed by hand', async () => {
  for (const state of ['active', 'payment_due'] as const) {
    billing.getBillingState.mockResolvedValue({ state, cancelAtPeriodEnd: false })
    await openDesktopsWith(billingBootstrap(true))
    await vi.waitFor(() => expect(billing.getBillingState).toHaveBeenCalled())
    expect(screen.queryByText(/No Sync plan yet/)).toBeNull()
    cleanup()
    billing.getBillingState.mockReset()
  }
  billing.getBillingState.mockResolvedValue({ state: 'none', cancelAtPeriodEnd: false })
  await openDesktopsWith(billingBootstrap(true, [{ id: 'licence-test', product: 'sync', status: 'active', issuedAt: '2026-11-01T00:00:00Z' }]))
  expect(screen.queryByText(/No Sync plan yet/)).toBeNull()
  expect(billing.getBillingState).not.toHaveBeenCalled()
})

test('with billing off the Desktops and Overview pages make no billing request and say nothing about a plan', async () => {
  await openDesktopsWith(billingBootstrap(false))
  await vi.waitFor(() => expect(auth.getSyncVault).toHaveBeenCalled())
  expect(screen.queryByText(/Sync plan/)).toBeNull()
  cleanup()
  mockAccess(billingBootstrap(false))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await loadedOverview()).toBeTruthy()
  expect(screen.queryByText(/Sync plan|sales open/)).toBeNull()
  expect(billing.getBillingState).not.toHaveBeenCalled()
})

test('with billing on the Overview makes no billing request either', async () => {
  mockAccess(billingBootstrap(true))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await loadedOverview()).toBeTruthy()
  expect(screen.queryByText(/active|Payment due|No plan/i)).toBeNull()
  expect(screen.queryByText(/sales open/)).toBeNull()
  expect(billing.getBillingState).not.toHaveBeenCalled()
})

function passkeyOnlyBootstrap() {
  return bootstrap({ security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false, passwordSet: false } })
}

test('an account with only a passkey confirms an email change with the passkey and sees no password field', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  passkey.confirmWithPasskey.mockResolvedValue(undefined)
  auth.requestEmailChange.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  await vi.waitFor(() => expect(auth.getAccountBootstrap).toHaveBeenCalled())
  await fireEvent.click(screen.getByRole('button', { name: 'Change email' }))
  await fireEvent.input(screen.getByLabelText('New email'), { target: { value: 'new@example.invalid' } })
  const form = screen.getByRole('button', { name: 'Send link' }).closest('form') as HTMLElement
  await vi.waitFor(() => expect(within(form).queryByLabelText('Account password')).toBeNull())
  await fireEvent.submit(form)
  await vi.waitFor(() => expect(auth.requestEmailChange).toHaveBeenCalledWith('new@example.invalid'))
  expect(passkey.confirmWithPasskey).toHaveBeenCalledTimes(1)
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(passkey.confirmWithPasskey.mock.invocationCallOrder[0]).toBeLessThan(auth.requestEmailChange.mock.invocationCallOrder[0])
})

test('an account with only a passkey makes a desktop code after the passkey check', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  passkey.confirmWithPasskey.mockResolvedValue(undefined)
  auth.createDesktopLink.mockResolvedValue({ state: 'pending', linkId: 'link-test', code: 'SESAME-K7QF2M9XTR4BH8WN', expiresAt: new Date(Date.now() + 600_000).toISOString() })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByRole('button', { name: 'Get a code' })).toBeTruthy()
  await vi.waitFor(() => expect(screen.queryByLabelText('Account password')).toBeNull())
  await fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  await screen.findByText(/The code works once/)
  expect(passkey.confirmWithPasskey).toHaveBeenCalledTimes(1)
  expect(auth.reauthenticate).not.toHaveBeenCalled()
})

test('a cancelled passkey check makes no desktop code and says why', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  passkey.confirmWithPasskey.mockRejectedValue(new Error('The passkey check was cancelled.'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByRole('button', { name: 'Get a code' })).toBeTruthy()
  await vi.waitFor(() => expect(screen.queryByLabelText('Account password')).toBeNull())
  await fireEvent.click(screen.getByRole('button', { name: 'Get a code' }))
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.createDesktopLink).not.toHaveBeenCalled()
})

test('an account with only a passkey sets a password after the passkey check instead of changing one', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  passkey.confirmWithPasskey.mockResolvedValue(undefined)
  auth.setupPassword.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await vi.waitFor(() => expect(screen.queryByRole('button', { name: 'Change password' })).toBeNull())
  await fireEvent.click(screen.getByRole('button', { name: 'Set a password' }))
  await fireEvent.input(screen.getAllByLabelText(/new password/i)[0], { target: { value: 'fictional-owner-password' } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: 'fictional-owner-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  await vi.waitFor(() => expect(auth.setupPassword).toHaveBeenCalledWith('fictional-owner-password'))
  expect(passkey.confirmWithPasskey).toHaveBeenCalledTimes(1)
  expect(passkey.confirmWithPasskey.mock.invocationCallOrder[0]).toBeLessThan(auth.setupPassword.mock.invocationCallOrder[0])
  expect(await screen.findByText('Password set.')).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Change password' })).toBeTruthy()
})

test('a cancelled passkey check sets no password and says why', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  passkey.confirmWithPasskey.mockRejectedValue(new Error('The passkey check was cancelled.'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Set a password' }))
  await fireEvent.input(screen.getAllByLabelText(/new password/i)[0], { target: { value: 'fictional-owner-password' } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: 'fictional-owner-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.setupPassword).not.toHaveBeenCalled()
})

test('an account with only a passkey can create, renew and cancel a desktop code with its passkey', async () => {
  mockAccess(passkeyOnlyBootstrap())
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  passkey.confirmWithPasskey.mockResolvedValue(undefined)
  auth.createDesktopLink.mockResolvedValue({ state: 'pending', linkId: 'link-test', code: 'SESAME-K7QF2M9XTR4BH8WN', expiresAt: new Date(Date.now() + 600_000).toISOString() })
  auth.cancelDesktopLink.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  const create = await screen.findByRole('button', { name: 'Get a code' }) as HTMLButtonElement
  expect(screen.queryByLabelText('Account password')).toBeNull()
  expect(create.disabled).toBe(false)
  await fireEvent.click(create)
  await screen.findByText(/The code works once/)
  expect(passkey.confirmWithPasskey).toHaveBeenCalledOnce()
  await vi.waitFor(() => expect((screen.getByRole('button', { name: 'New code' }) as HTMLButtonElement).matches(':disabled')).toBe(false))
  const cancel = screen.getByRole('button', { name: 'Cancel code' }) as HTMLButtonElement
  expect(cancel.matches(':disabled')).toBe(false)
  passkey.confirmWithPasskey.mockRejectedValueOnce(new Error('The passkey check was cancelled.'))
  await fireEvent.click(cancel)
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.cancelDesktopLink).not.toHaveBeenCalled()
  const check = deferred()
  passkey.confirmWithPasskey.mockReturnValueOnce(check.promise)
  await vi.waitFor(() => expect(cancel.matches(':disabled')).toBe(false))
  await fireEvent.click(cancel)
  await vi.waitFor(() => expect(passkey.confirmWithPasskey).toHaveBeenCalledTimes(3))
  expect(auth.cancelDesktopLink).not.toHaveBeenCalled()
  check.resolve()
  await vi.waitFor(() => expect(auth.cancelDesktopLink).toHaveBeenCalledOnce())
  expect(auth.reauthenticate).not.toHaveBeenCalled()
})

test('an account with no credentials adds its first passkey without a passkey check', async () => {
  mockAccess(bootstrap({ security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: true, passwordSet: false } }))
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: false, productAnnouncements: false })
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.listPasskeys.mockResolvedValue([])
  passkey.registerPasskey.mockResolvedValue(undefined)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await screen.findByText('No passkeys yet.')
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  expect(document.activeElement).toBe(screen.getByLabelText('Name'))
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  await vi.waitFor(() => expect(passkey.registerPasskey).toHaveBeenCalledOnce())
  expect(passkey.confirmWithPasskey).not.toHaveBeenCalled()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
})

const named: Account = { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: true }
const namedCode = 'ABCDE-FGHJK-MNPQR-STVWX-YZ012'

test('an older verified account picks a username after a free name and a confirmation, then saves its code', async () => {
  mockAccess()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.chooseUsername.mockResolvedValue({ account: { ...account, username: 'tester' }, recoveryCode: namedCode })
  const onAccountChanged = vi.fn()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), onAccountChanged })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'Tester' } })
  await fireEvent.input(within(section).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await screen.findByRole('heading', { name: 'Save your recovery code' })).toBeTruthy()
  expect(auth.checkUsername).toHaveBeenCalledWith('tester')
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-account-password')
  expect(auth.chooseUsername).toHaveBeenCalledWith('tester')
  expect(auth.checkUsername.mock.invocationCallOrder[0]).toBeLessThan(auth.reauthenticate.mock.invocationCallOrder[0])
  expect(onAccountChanged).toHaveBeenCalledWith({ ...account, username: 'tester' })
  expect(screen.getByText('MNPQR')).toBeTruthy()
  await fireEvent.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByText('MNPQR')).toBeNull()
})

test('a taken name stops the username choice before the confirmation is spent', async () => {
  mockAccess()
  auth.checkUsername.mockResolvedValue(false)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'taken' } })
  await fireEvent.input(within(section).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await within(section).findByText('That username is taken.')).toBeTruthy()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.chooseUsername).not.toHaveBeenCalled()
})

test('a reserved name stops the username choice before the confirmation is spent', async () => {
  mockAccess()
  auth.checkUsername.mockRejectedValue(new ApiError('Some names are reserved.', { code: 'invalid_username', status: 400 }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'admin' } })
  await fireEvent.input(within(section).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await within(section).findByText("You can't use that username.")).toBeTruthy()
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  expect(auth.chooseUsername).not.toHaveBeenCalled()
})

test('a name check that fails for another reason still lets the server decide', async () => {
  mockAccess()
  auth.checkUsername.mockRejectedValue(new ApiError('The account service is temporarily unavailable.', { code: 'service_unavailable', status: 503 }))
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.chooseUsername.mockResolvedValue({ account: { ...account, username: 'tester' }, recoveryCode: namedCode })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'tester' } })
  await fireEvent.input(within(section).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await screen.findByRole('heading', { name: 'Save your recovery code' })).toBeTruthy()
  expect(auth.chooseUsername).toHaveBeenCalledWith('tester')
})

test('a name the server refuses when it is chosen is shown as refused', async () => {
  mockAccess()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.chooseUsername.mockRejectedValue(new ApiError('Some names are reserved.', { code: 'invalid_username', status: 400 }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'tester' } })
  await fireEvent.input(within(section).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await within(section).findByText("You can't use that username.")).toBeTruthy()
})

test('a name that breaks the rules is refused before any check', async () => {
  mockAccess()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  const section = (await screen.findByRole('heading', { name: 'Choose your username' })).closest('section') as HTMLElement
  await fireEvent.input(within(section).getByLabelText('Username'), { target: { value: 'a' } })
  await fireEvent.click(within(section).getByRole('button', { name: 'Choose username' }))
  expect(await within(section).findByText('Use 2 to 64 characters.')).toBeTruthy()
  expect(auth.checkUsername).not.toHaveBeenCalled()
  expect(auth.chooseUsername).not.toHaveBeenCalled()
})

test('an older unverified account sees the verify step and no username form', async () => {
  const unverified: Account = { ...account, emailVerified: false, ready: false }
  mockAccess(bootstrap({ account: unverified, access: { betaAccess: true, emailVerified: false, downloadsAllowed: true, licences: [] } }))
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn() })
  expect(await screen.findByRole('heading', { name: 'Verify your email' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Choose your username' })).toBeNull()
})

test('a username account with no email has no verify step and can link a desktop', async () => {
  mockAccess(bootstrap({ account: named, security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false, recoveryCodeSet: true } }))
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.listDesktopDevices.mockResolvedValue([])
  auth.getSyncVault.mockResolvedValue({ available: true, hasVault: false, approvedDevices: 0 })
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn() })
  expect(await screen.findByRole('heading', { name: 'Connect your desktop' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Verify your email' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Choose your username' })).toBeNull()
  expect(screen.queryByText('Not verified')).toBeNull()
  cleanup()
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'devices' })
  expect(await screen.findByRole('button', { name: 'Get a code' })).toBeTruthy()
  expect(screen.queryByText('Verify your email before connecting a device.')).toBeNull()
})

test('a username account adds a recovery email after a confirmation and confirms it with the emailed code', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.requestRecoveryEmail.mockResolvedValue(undefined)
  const withEmail = { ...named, email: 'ada@example.invalid', emailVerified: true }
  auth.confirmRecoveryEmail.mockResolvedValue(withEmail)
  const onAccountChanged = vi.fn()
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), onAccountChanged, tab: 'overview' })
  expect(await screen.findByText('ada')).toBeTruthy()
  expect(screen.queryByText('Email address')).toBeNull()
  expect(await screen.findByText('None')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  const form = document.getElementById('recovery-email-form') as HTMLFormElement
  await fireEvent.input(within(form).getByLabelText('Recovery email'), { target: { value: 'ada@example.invalid' } })
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(form).getByRole('button', { name: 'Send code' }))
  expect(await screen.findByText('ada@example.invalid')).toBeTruthy()
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.requestRecoveryEmail.mock.invocationCallOrder[0])
  expect(auth.requestRecoveryEmail).toHaveBeenCalledWith('ada@example.invalid')
  await fireEvent.input(screen.getByLabelText('Code'), { target: { value: '123 456' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Confirm email' }))
  await vi.waitFor(() => expect(onAccountChanged).toHaveBeenCalledWith(withEmail))
  expect(auth.confirmRecoveryEmail).toHaveBeenCalledWith('123456')
  expect(await screen.findByText('Recovery email confirmed.')).toBeTruthy()
})

test('a refused confirmation sends no recovery email code', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.reauthenticate.mockRejectedValue(new Error('The password is incorrect.'))
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'overview' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Add' }))
  const form = document.getElementById('recovery-email-form') as HTMLFormElement
  await fireEvent.input(within(form).getByLabelText('Recovery email'), { target: { value: 'ada@example.invalid' } })
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'wrong password' } })
  await fireEvent.click(within(form).getByRole('button', { name: 'Send code' }))
  expect((await within(form).findByRole('alert')).textContent).toContain('The password is incorrect.')
  expect(auth.requestRecoveryEmail).not.toHaveBeenCalled()
})

test('a username account removes its recovery email after a confirmation', async () => {
  const withEmail = { ...named, email: 'ada@example.invalid', emailVerified: true }
  mockAccess(bootstrap({ account: withEmail }))
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.removeRecoveryEmail.mockResolvedValue(named)
  const onAccountChanged = vi.fn()
  render(AccountPage, { account: withEmail, authState: { state: 'authenticated', account: withEmail }, onSignedOut: vi.fn(), onAccountChanged, tab: 'overview' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))
  const form = document.getElementById('recovery-email-form') as HTMLFormElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(form).getByRole('button', { name: 'Remove recovery email' }))
  await vi.waitFor(() => expect(onAccountChanged).toHaveBeenCalledWith(named))
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.removeRecoveryEmail.mock.invocationCallOrder[0])
})

for (const removal of ['removed', 'refused'] as const) {
  test(`a code sent to a new recovery email is ${removal === 'removed' ? 'dropped when' : 'kept when'} the current address is ${removal}`, async () => {
    const withEmail = { ...named, email: 'ada@example.invalid', emailVerified: true }
    mockAccess(bootstrap({ account: withEmail }))
    auth.reauthenticate.mockResolvedValue(undefined)
    auth.requestRecoveryEmail.mockResolvedValue(undefined)
    if (removal === 'removed') auth.removeRecoveryEmail.mockResolvedValue(named)
    else auth.removeRecoveryEmail.mockRejectedValue(new Error('Recovery email is temporarily unavailable.'))
    render(AccountPage, { account: withEmail, authState: { state: 'authenticated', account: withEmail }, onSignedOut: vi.fn(), onAccountChanged: vi.fn(), tab: 'overview' })
    await fireEvent.click(await screen.findByRole('button', { name: 'Change' }))
    let form = document.getElementById('recovery-email-form') as HTMLFormElement
    await fireEvent.input(within(form).getByLabelText('Recovery email'), { target: { value: 'grace@example.invalid' } })
    await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
    await fireEvent.click(within(form).getByRole('button', { name: 'Send code' }))
    expect(await screen.findByLabelText('Code')).toBeTruthy()
    await fireEvent.click(screen.getByRole('button', { name: 'Remove' }))
    form = document.getElementById('recovery-email-form') as HTMLFormElement
    await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
    await fireEvent.click(within(form).getByRole('button', { name: 'Remove recovery email' }))
    await vi.waitFor(() => expect(auth.removeRecoveryEmail).toHaveBeenCalled())
    if (removal === 'removed') {
      await vi.waitFor(() => expect(screen.queryByLabelText('Code')).toBeNull())
      expect(screen.queryByText('grace@example.invalid')).toBeNull()
    } else {
      expect((await within(form).findByRole('alert')).textContent).toContain('Recovery email is temporarily unavailable.')
      expect(screen.getByLabelText('Code')).toBeTruthy()
      expect(screen.getByText('grace@example.invalid')).toBeTruthy()
    }
  })
}

test('a new recovery code needs a confirmation and is shown once', async () => {
  mockAccess(bootstrap({ account: named, security: { activeSessions: 1, connectedDesktops: 0, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false, recoveryCodeSet: true } }))
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.replaceRecoveryCode.mockResolvedValue(namedCode)
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'security' })
  expect(await screen.findByText('Set')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'New code' }))
  const form = document.getElementById('recovery-code-form') as HTMLFormElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(form).getByRole('button', { name: 'Make a new code' }))
  expect(await screen.findByRole('heading', { name: 'Save your recovery code' })).toBeTruthy()
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.replaceRecoveryCode.mock.invocationCallOrder[0])
  await fireEvent.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByText('MNPQR')).toBeNull()
})

test('a username account without a confirmed email is told where email preferences go', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: true, productAnnouncements: false })
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await screen.findByText(/These go to your recovery email\./)).toBeTruthy()
  expect((await screen.findByRole('button', { name: 'Add' })).getAttribute('aria-controls')).toBe('recovery-email-form')
  expect(screen.getByText(/Add one above\./)).toBeTruthy()
  expect(screen.queryByText('Sign-in and security emails are always sent.')).toBeNull()
})

test('notices list the subject and date, and open to their body as plain text', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: false, supportReplies: true, productAnnouncements: false })
  auth.listNotices.mockResolvedValue([
    { id: 'n-1', kind: 'statement-of-reasons', subject: 'Mail paused', body: 'Facts: <img src=x onerror=alert(1)> sent 400 messages.', createdAt: '2026-12-13T10:00:00Z' },
  ])
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await screen.findByText('Mail paused')).toBeTruthy()
  const body = screen.getByText('Facts: <img src=x onerror=alert(1)> sent 400 messages.')
  expect(body.querySelector('img')).toBeNull()
  expect(body.closest('details')).toBeTruthy()
})

test('security keeps recovery codes available without offering an email it cannot send', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.getRegistrationStatus.mockResolvedValue({ emailDeliveryAvailable: false })
  const page = render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await screen.findByText('Email recovery is unavailable. Keep your recovery code.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add' })).toBeNull()
  await page.rerender({ tab: 'security' })
  expect(screen.getByText('Recovery code')).toBeTruthy()
})

test('an interrupted delivery check preserves a saved address and removal without offering a change', async () => {
  const withEmail = { ...named, email: 'ada@example.invalid', emailVerified: true }
  mockAccess(bootstrap({ account: withEmail }))
  auth.getRegistrationStatus.mockRejectedValue(new Error('offline'))
  render(AccountPage, { account: withEmail, authState: { state: 'authenticated', account: withEmail }, onSignedOut: vi.fn(), tab: 'overview' })
  await screen.findByText('Email recovery is unavailable. Keep your recovery code.')
  const row = screen.getByText('Recovery email').closest('.settings-row') as HTMLElement
  expect(within(row).getByText(withEmail.email)).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Change' })).toBeNull()
  expect(within(row).getByRole('button', { name: 'Remove' })).toBeTruthy()
})

test('Overview stops requesting a password if delivery stops while adding an address', async () => {
  mockAccess(bootstrap({ account: named }))
  auth.requestRecoveryEmail.mockRejectedValue(new ApiError('Email is not configured.', { status: 503, code: 'email_unavailable' }))
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'overview' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Add' }))
  const form = document.getElementById('recovery-email-form') as HTMLFormElement
  await fireEvent.input(within(form).getByLabelText('Recovery email'), { target: { value: 'ada@example.invalid' } })
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional account password' } })
  await fireEvent.click(within(form).getByRole('button', { name: 'Send code' }))
  expect(await screen.findByText('Email recovery is unavailable. Keep your recovery code.')).toBeTruthy()
  expect(document.getElementById('recovery-email-form')).toBeNull()
  expect(screen.queryByText(/Add one above/)).toBeNull()
})

test('details that failed to load are never shown as empty, and trying again fills them in', async () => {
  auth.getAccountBootstrap.mockRejectedValueOnce(new Error('offline'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  const details = await screen.findByRole('region', { name: 'Your details' })
  expect((await within(details).findByRole('alert')).textContent).toContain('Your account details could not be loaded.')
  for (const claim of ['None connected', 'Not active', 'No mailbox yet']) expect(within(details).queryByText(claim, { exact: false })).toBeNull()
  expect(document.querySelector('.next-step')).toBeNull()

  auth.getAccountBootstrap.mockResolvedValue(bootstrap({ mail: { url: 'https://mail.example.invalid/', hasMailbox: true }, security: { activeSessions: 1, connectedDesktops: 2, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false } }))
  await fireEvent.click(within(details).getByRole('button', { name: 'Try again' }))
  expect(await within(details).findByText('Mailbox ready')).toBeTruthy()
  expect(within(details).queryByRole('alert')).toBeNull()
  await vi.waitFor(() => expect(document.activeElement).toBe(within(details).getByRole('heading', { name: 'Your details' })))
})

test('details that are still loading are never shown as empty', async () => {
  let finish: (value: ReturnType<typeof bootstrap>) => void = () => {}
  auth.getAccountBootstrap.mockReturnValueOnce(new Promise((resolve) => { finish = resolve }))
  render(AccountPage, { account: named, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  const details = await screen.findByRole('region', { name: 'Your details' })
  expect(document.querySelector('.next-step')).toBeNull()
  for (const claim of ['None connected', 'Not active', 'No mailbox yet']) expect(within(details).queryByText(claim, { exact: false })).toBeNull()

  finish(bootstrap({ mail: { url: 'https://mail.example.invalid/', hasMailbox: false } }))
  expect(await within(details).findByText('No mailbox yet')).toBeTruthy()
})

test('an unverified email can still be verified when the details failed to load', async () => {
  auth.getAccountBootstrap.mockRejectedValueOnce(new Error('offline'))
  const unverified = { ...account, ready: false }
  render(AccountPage, { account: unverified, authState: { state: 'authenticated', account: unverified }, onSignedOut: vi.fn(), tab: 'overview' })
  expect(await screen.findByRole('button', { name: 'Send verification email' })).toBeTruthy()
})

async function openDevices(devices: Partial<DesktopDevice>[], latestDesktopVersion = '0.9.1') {
  mockAccess()
  capabilities.capabilities.mockResolvedValue({ features: { desktopLinking: true }, latestDesktopVersion })
  auth.listDesktopDevices.mockResolvedValue(devices)
  auth.getDesktopLink.mockResolvedValue({ state: 'connected' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await screen.findByRole('heading', { level: 2, name: 'Connected' })
  return screen.getAllByRole('listitem')
}

const inDays = (days: number) => new Date(Date.now() + days * 86_400_000).toISOString()

test('a device row shows what it is, when it was last active and only the facts that need attention', async () => {
  const [computer, phone, silent] = await openDevices([
    { deviceId: 'a', deviceName: 'Studio PC', platform: 'windows', appVersion: '0.9.0', connectedAt: inDays(-90), lastSeenAt: inDays(0), expiresAt: inDays(6) },
    { deviceId: 'b', deviceName: 'River', platform: 'android', appVersion: '0.3.0', connectedAt: inDays(-90), lastSeenAt: inDays(-1), expiresAt: inDays(60) },
    { deviceId: 'c', deviceName: 'Android phone', connectedAt: inDays(-1), lastSeenAt: inDays(-1), expiresAt: inDays(60) },
  ])
  await vi.waitFor(() => expect(within(computer).getByRole('link', { name: 'Update to 0.9.1' }).getAttribute('href')).toBe('https://website.test.invalid/releases'))
  expect(computer.querySelector('.row-icon')?.getAttribute('data-kind')).toBe('computer')
  expect(computer.textContent).toMatch(/Windows\s0\.9\.0/)
  expect(computer.textContent).toMatch(/Last active today(?! at)/)
  expect(computer.textContent).toContain('to keep it connected.')
  expect(phone.querySelector('.row-icon')?.getAttribute('data-kind')).toBe('phone')
  expect(phone.textContent).toMatch(/Last active yesterday(?! at)/)
  expect(phone.textContent).not.toMatch(/Update to|keep it connected|expires/)
  expect(silent.querySelector('.row-icon')?.getAttribute('data-kind')).toBe('phone')
  expect(silent.textContent).toContain('Connected yesterday at')
  expect(silent.textContent).not.toContain('Last active')
})

test('with devices in the list the connect form stays closed until it is asked for, and an old link says nothing', async () => {
  await openDevices([{ deviceId: 'a', deviceName: 'Studio PC', connectedAt: inDays(-9), lastSeenAt: inDays(-9), expiresAt: inDays(60) }])
  expect(screen.queryByText('Device connected.')).toBeNull()
  expect(screen.queryByLabelText('Account password')).toBeNull()
  await fireEvent.click(screen.getByRole('button', { name: 'Connect a device' }))
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Account password')))
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Account password')).toBeNull()
  expect(screen.getByRole('button', { name: 'Connect a device' })).toBeTruthy()
})

test('devices that could not be loaded are never shown as none, and can be tried again', async () => {
  mockAccess()
  auth.listDesktopDevices.mockRejectedValueOnce(new Error('Your devices could not be loaded.'))
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  const problem = await screen.findByRole('alert')
  expect(problem.textContent).toContain('Your devices could not be loaded.')
  auth.listDesktopDevices.mockResolvedValue([desktop])
  await fireEvent.click(within(problem).getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('Studio desktop')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('Security lists the signed-in browsers under the passkeys and loads them again on each visit', async () => {
  mockAccess()
  auth.listSessions.mockResolvedValue(sessions)
  const view = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  const list = (await screen.findByRole('heading', { level: 2, name: 'Signed-in browsers' })).closest('section') as HTMLElement
  await within(list).findByText('Firefox on Linux')
  expect(within(list).getAllByText('This browser')).toHaveLength(1)
  expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull()
  await view.rerender({ tab: 'overview' })
  await view.rerender({ tab: 'security' })
  await vi.waitFor(() => expect(auth.listSessions).toHaveBeenCalledTimes(2))
})

const pendingLink = (linkId: string, code?: string) => ({ state: 'pending' as const, linkId, ...(code ? { code } : {}), expiresAt: new Date(Date.now() + 600_000).toISOString() })

async function openCode() {
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([desktop])
  auth.getDesktopLink.mockResolvedValue(pendingLink('link-now', 'SESAME-K7QF2M9XTR4BH8WN'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await screen.findByText('SESAME-K7QF2M9XTR4BH8WN')
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
}

async function pressReady(name: string) {
  const button = screen.getByRole('button', { name }) as HTMLButtonElement
  expect(button.disabled).toBe(false)
  await fireEvent.click(button)
}

async function fillNewPassword() {
  await fireEvent.click(screen.getByRole('button', { name: 'Change password' }))
  await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'fictional-old-password' } })
  for (const label of ['New password', 'Confirm new password']) await fireEvent.input(screen.getByLabelText(label), { target: { value: 'fictional-new-password' } })
  await fireEvent.submit(screen.getByRole('button', { name: 'Save password' }).closest('form') as HTMLElement)
}

test('a password change says what it ends before it is sent, checks the password first and drops the old browsers', async () => {
  passkey.passkeysSupported.mockReturnValue(false)
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.changePassword.mockResolvedValue(undefined)
  await openSessions()
  await fireEvent.click(screen.getByRole('button', { name: /^Sign out Safari on macOS/ }))
  const title = screen.getByRole('heading', { level: 3, name: 'Password' })
  expect(title.closest('.settings-row')?.textContent).toContain('Changing it signs out other browsers and disconnects your devices.')
  await fireEvent.click(screen.getByRole('button', { name: 'Change password' }))
  await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: 'fictional-old-password' } })
  for (const label of ['New password', 'Confirm new password']) await fireEvent.input(screen.getByLabelText(label), { target: { value: 'fictional-new-password' } })
  auth.listSessions.mockRejectedValueOnce(new Error('Your signed-in browsers could not be loaded.'))
  await fireEvent.submit(screen.getByRole('button', { name: 'Save password' }).closest('form') as HTMLElement)
  expect(await screen.findByText('Password changed. Other browsers are signed out and your devices are disconnected.')).toBeTruthy()
  expect(auth.reauthenticate).toHaveBeenCalledWith('fictional-old-password')
  expect(auth.changePassword).toHaveBeenCalledWith('fictional-old-password', 'fictional-new-password')
  expect(auth.reauthenticate.mock.invocationCallOrder[0]).toBeLessThan(auth.changePassword.mock.invocationCallOrder[0])
  const problem = await screen.findByRole('alert')
  expect(screen.queryByText('Safari on macOS')).toBeNull()
  expect(screen.queryByText('Sign out Safari on macOS?')).toBeNull()
  auth.listSessions.mockResolvedValue([sessions[0]])
  await fireEvent.click(within(problem).getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('Firefox on Linux')).toBeTruthy()
})

test('two browsers with one name are told apart by when they signed in, also in the question', async () => {
  mockAccess()
  auth.listSessions.mockResolvedValue([sessions[0], { ...sessions[1], id: 'morning', createdAt: '2026-11-10T07:15:00' }, { ...sessions[1], id: 'evening', createdAt: '2026-11-10T19:45:00' }, { ...sessions[1], id: 'phone', label: 'Safari on iPhone' }])
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  const buttons = await screen.findAllByRole('button', { name: /^Sign out Safari on macOS/ })
  expect(new Set(buttons.map((button) => button.getAttribute('aria-label'))).size).toBe(2)
  const row = buttons[1].closest('li') as HTMLElement
  expect(row.querySelector('svg')?.innerHTML).toBe(screen.getByText('Firefox on Linux').closest('li')?.querySelector('svg')?.innerHTML)
  expect(row.querySelector('svg')?.innerHTML).not.toBe(screen.getByText('Safari on iPhone').closest('li')?.querySelector('svg')?.innerHTML)
  const used = `Signed in ${when('2026-11-10T19:45:00', { withTime: true })}, last used ${whenLastSeen('2026-11-10T00:00:00Z')}`
  expect(row.textContent).toContain(used)
  await fireEvent.click(buttons[1])
  expect(row.textContent).toContain(`Sign out Safari on macOS?`)
  expect(row.textContent).toContain(used)
})

test('a deletion that is being sent can no longer be cancelled, and a refused one can', async () => {
  const check = deferred()
  mockAccess()
  auth.reauthenticate.mockReturnValue(check.promise)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  const form = screen.getByRole('button', { name: 'Delete permanently' }).closest('form') as HTMLElement
  const cancel = within(form).getByRole('button', { name: 'Cancel' }) as HTMLButtonElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.input(within(form).getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  expect(cancel.matches(':disabled')).toBe(false)
  await fireEvent.submit(form)
  expect(cancel.matches(':disabled')).toBe(true)
  check.reject(new Error('The password is incorrect.'))
  await screen.findByText('The password is incorrect.')
  expect(auth.deleteAccount).not.toHaveBeenCalled()
  expect(cancel.matches(':disabled')).toBe(false)
})

test('Delete permanently is a danger button', async () => {
  mockAccess()
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'overview' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  expect(screen.getByRole('button', { name: 'Delete permanently' }).className).toBe('button button-danger')
})

test('removing a device mentions Sync when its state could not be checked', async () => {
  auth.getSyncVault.mockRejectedValue(new Error('offline'))
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  expect(row.textContent).toContain('If you use Sync, it also stays in your synced vault until you remove it in Sync on another device.')
})

test('New code checks the password beside it and shows the replacement', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.createDesktopLink.mockResolvedValue(pendingLink('link-next', 'SESAME-B3CD5EFG6HJK7MNP'))
  await openCode()
  await pressReady('New code')
  expect(await screen.findByText('SESAME-B3CD5EFG6HJK7MNP')).toBeTruthy()
  expect(screen.queryByText('SESAME-K7QF2M9XTR4BH8WN')).toBeNull()
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith('fictional-account-password')
  expect(auth.createDesktopLink).toHaveBeenCalledOnce()
})

test('a code that another page replaced is no longer shown', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    mockAccess()
    auth.listDesktopDevices.mockResolvedValue([desktop])
    auth.getDesktopLink.mockResolvedValueOnce(pendingLink('link-a', 'SESAME-K7QF2M9XTR4BH8WN')).mockResolvedValue(pendingLink('link-b'))
    render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
    await screen.findByText('SESAME-K7QF2M9XTR4BH8WN')
    await vi.advanceTimersByTimeAsync(5000)
    await vi.waitFor(() => expect(screen.queryByText('SESAME-K7QF2M9XTR4BH8WN')).toBeNull())
  } finally { vi.useRealTimers() }
})

test('an answer about an older code neither closes the connect form nor loads the devices again', async () => {
  const early = deferred<{ state: 'connected'; linkId: string }>()
  mockAccess()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.listDesktopDevices.mockResolvedValue([desktop])
  auth.getDesktopLink.mockReturnValueOnce(early.promise)
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Connect a device' }))
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account' } })
  early.resolve({ state: 'connected', linkId: 'link-old' })
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect((screen.getByLabelText('Account password') as HTMLInputElement).value).toBe('fictional-account')
  expect(screen.queryByText('Device connected.')).toBeNull()
  expect(auth.listDesktopDevices).toHaveBeenCalledOnce()
})

test('a list of devices asked for before a removal is asked for again', async () => {
  const early = deferred<DesktopDevice[]>()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.revokeDesktopDevice.mockResolvedValue(undefined)
  mockAccess()
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.listDesktopDevices.mockResolvedValueOnce([desktop, secondDesktop]).mockReturnValueOnce(early.promise).mockResolvedValue([secondDesktop])
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await screen.findByText('Studio desktop')
  await page.rerender({ tab: 'security' })
  await page.rerender({ tab: 'devices' })
  const row = screen.getByText('Studio desktop').closest('li') as HTMLElement
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove Studio desktop' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Remove device' }))
  await vi.waitFor(() => expect(screen.queryByText('Studio desktop')).toBeNull())
  early.resolve([desktop, secondDesktop])
  await vi.waitFor(() => expect(auth.listDesktopDevices).toHaveBeenCalledTimes(3))
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.queryByText('Studio desktop')).toBeNull()
  expect(screen.getByText('Travel laptop')).toBeTruthy()
})

test('browsers and devices asked for before a password change are asked for again after it', async () => {
  const browsers = deferred<AccountSession[]>()
  const details = deferred<AccountBootstrap>()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.changePassword.mockResolvedValue(undefined)
  mockCapabilities()
  auth.getAccountBootstrap.mockReturnValueOnce(details.promise).mockResolvedValue(bootstrap())
  auth.listSessions.mockReturnValueOnce(browsers.promise).mockResolvedValue([sessions[0]])
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fillNewPassword()
  await screen.findByText('Password changed. Other browsers are signed out and your devices are disconnected.')
  browsers.resolve(sessions)
  details.resolve(bootstrap({ security: { activeSessions: 2, connectedDesktops: 3, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false } }))
  expect(await screen.findByText('Firefox on Linux')).toBeTruthy()
  expect(screen.queryByText('Safari on macOS')).toBeNull()
  await page.rerender({ tab: 'overview' })
  expect(await loadedOverview()).toBeTruthy()
})

test('a status asked for before a code was cancelled does not bring the code back', async () => {
  const early = deferred<unknown>()
  await openCode()
  auth.cancelDesktopLink.mockResolvedValue(undefined)
  auth.reauthenticate.mockResolvedValue(undefined)
  const asked = auth.getDesktopLink.mock.calls.length
  auth.getDesktopLink.mockReturnValueOnce(early.promise).mockResolvedValue({ state: 'none' })
  await vi.waitFor(() => expect(auth.getDesktopLink.mock.calls.length).toBe(asked + 1), { timeout: 7000 })
  await pressReady('Cancel code')
  await vi.waitFor(() => expect(screen.queryByText('SESAME-K7QF2M9XTR4BH8WN')).toBeNull())
  early.resolve(pendingLink('link-now', 'SESAME-K7QF2M9XTR4BH8WN'))
  await vi.waitFor(() => expect(auth.getDesktopLink.mock.calls.length).toBe(asked + 2))
  expect(screen.queryByText('SESAME-K7QF2M9XTR4BH8WN')).toBeNull()
}, 10_000)

test('leaving Security while the old password is checked still sends the new one, and a refusal is shown where the person is', async () => {
  const check = deferred()
  auth.reauthenticate.mockReturnValueOnce(check.promise)
  auth.changePassword.mockRejectedValue(new Error('That password was used before.'))
  mockAccess()
  auth.listSessions.mockResolvedValue(sessions)
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fillNewPassword()
  await page.rerender({ tab: 'overview' })
  expect(auth.changePassword).not.toHaveBeenCalled()
  check.resolve()
  expect((await screen.findByRole('alert')).textContent).toContain('That password was used before.')
  expect(auth.changePassword).toHaveBeenCalledExactlyOnceWith('fictional-old-password', 'fictional-new-password')
})

test('a refused form keeps what was typed and gives the focus back', async () => {
  const check = deferred()
  auth.reauthenticate.mockReturnValue(check.promise)
  const row = await openDesktops()
  await fireEvent.click(within(row).getByRole('button', { name: 'Rename Studio desktop' }))
  const name = within(row).getByLabelText('Device name') as HTMLInputElement
  await fireEvent.input(name, { target: { value: 'Studio tower' } })
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-wrong-password' } })
  const save = within(row).getByRole('button', { name: 'Save name' })
  save.focus()
  await fireEvent.click(save)
  save.blur()
  check.reject(new Error('The password is incorrect.'))
  expect((await within(row).findByRole('alert')).textContent).toBe('The password is incorrect.')
  expect(name.value).toBe('Studio tower')
  await vi.waitFor(() => expect(document.activeElement).toBe(save))
  expect(auth.renameDesktopDevice).not.toHaveBeenCalled()
})

test('devices from before a password change are gone at once, and leaving forgets a password typed to connect one', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.changePassword.mockResolvedValue(undefined)
  mockAccess()
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.listDesktopDevices.mockResolvedValue([desktop])
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Connect a device' }))
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await page.rerender({ tab: 'security' })
  await page.rerender({ tab: 'devices' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Connect a device' }))
  expect((screen.getByLabelText('Account password') as HTMLInputElement).value).toBe('')
  await page.rerender({ tab: 'security' })
  await fillNewPassword()
  await screen.findByText('Password changed. Other browsers are signed out and your devices are disconnected.')
  auth.listDesktopDevices.mockReturnValue(new Promise(() => {}))
  await page.rerender({ tab: 'devices' })
  expect(screen.getByText('Loading your devices')).toBeTruthy()
  expect(screen.queryByText('Studio desktop')).toBeNull()
})

test('a passkey is added under its name only after the password was accepted', async () => {
  const check = deferred()
  auth.reauthenticate.mockReturnValue(check.promise)
  passkey.registerPasskey.mockResolvedValue(undefined)
  await openPasskeys()
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  await fireEvent.input(screen.getByLabelText('Name'), { target: { value: ' Travel key ' } })
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith('fictional-account-password')
  expect(passkey.registerPasskey).not.toHaveBeenCalled()
  check.resolve()
  await vi.waitFor(() => expect(passkey.registerPasskey).toHaveBeenCalledExactlyOnceWith('Travel key'))
})

test('a refused password adds no passkey and cancels no code', async () => {
  auth.reauthenticate.mockRejectedValue(new Error('The password is incorrect.'))
  await openPasskeys()
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  await fireEvent.input(screen.getByLabelText('Account password'), { target: { value: 'fictional-wrong-password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Add passkey' }))
  await screen.findByText('The password is incorrect.')
  expect(passkey.registerPasskey).not.toHaveBeenCalled()
  cleanup()
  await openCode()
  await pressReady('Cancel code')
  await screen.findByText('The password is incorrect.')
  expect(auth.cancelDesktopLink).not.toHaveBeenCalled()
  expect(screen.getByText('SESAME-K7QF2M9XTR4BH8WN')).toBeTruthy()
})

test('a deletion sends the password that was submitted, after it was checked', async () => {
  const check = deferred()
  auth.reauthenticate.mockReturnValue(check.promise)
  auth.deleteAccount.mockRejectedValue(new Error('Try again later.'))
  mockAccess()
  auth.getAccountActivity.mockResolvedValue([])
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn() })
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete account' }))
  const form = screen.getByRole('button', { name: 'Delete permanently' }).closest('form') as HTMLElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.input(screen.getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  await page.rerender({ tab: 'security' })
  expect(auth.deleteAccount).not.toHaveBeenCalled()
  check.resolve()
  await vi.waitFor(() => expect(auth.deleteAccount).toHaveBeenCalledExactlyOnceWith('fictional-account-password'))
  expect((await screen.findByRole('alert')).textContent).toContain('Try again later.')
})

test('a synced vault that could not be read again after an interrupted account deletion is not offered', async () => {
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.deleteAccount.mockRejectedValue(new Error('Your synced vault may already be deleted. Try again.'))
  mockAccess()
  auth.listDesktopDevices.mockResolvedValue([desktop])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.getSyncVault.mockResolvedValueOnce(syncedVault).mockRejectedValueOnce(new Error('offline')).mockResolvedValue(syncedVault)
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await screen.findByRole('button', { name: 'Delete synced vault' })
  await page.rerender({ tab: 'overview' })
  await fireEvent.click(screen.getByRole('button', { name: 'Delete account' }))
  const form = screen.getByRole('button', { name: 'Delete permanently' }).closest('form') as HTMLElement
  await fireEvent.input(within(form).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.input(screen.getByLabelText('Type DELETE'), { target: { value: 'DELETE' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Delete permanently' }))
  await screen.findByText('Your synced vault may already be deleted. Try again.')
  await page.rerender({ tab: 'devices' })
  await vi.waitFor(() => expect(auth.getSyncVault).toHaveBeenCalledTimes(2))
  await screen.findByText('Studio desktop')
  expect(screen.queryByRole('button', { name: 'Delete synced vault' })).toBeNull()
  expect(screen.queryByText(/Encrypted copy for/)).toBeNull()
  await page.rerender({ tab: 'overview' })
  await page.rerender({ tab: 'devices' })
  expect(await screen.findByRole('button', { name: 'Delete synced vault' })).toBeTruthy()
})

test('a vault deletion that was sent keeps its question and its error when the vault cannot be read again', async () => {
  const again = deferred<SyncVaultStatus>()
  const removal = deferred()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.deleteSyncVault.mockReturnValue(removal.promise)
  mockAccess()
  auth.listDesktopDevices.mockRejectedValueOnce(new Error('Your devices could not be loaded.')).mockResolvedValue([desktop])
  auth.getDesktopLink.mockResolvedValue({ state: 'none' })
  auth.getSyncVault.mockResolvedValueOnce(syncedVault).mockReturnValueOnce(again.promise).mockRejectedValue(new Error('offline'))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'devices' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Delete synced vault' }))
  const row = screen.getByText('Delete the synced vault?').closest('.list-row') as HTMLElement
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await fireEvent.input(within(row).getByLabelText('Account password'), { target: { value: 'fictional-account-password' } })
  await fireEvent.click(within(row).getByRole('button', { name: 'Delete synced vault' }))
  await vi.waitFor(() => expect(auth.deleteSyncVault).toHaveBeenCalledOnce())
  again.reject(new Error('offline'))
  removal.reject(new Error('The synced vault could not be deleted right now.'))
  expect((await within(row).findByRole('alert')).textContent).toBe('The synced vault could not be deleted right now.')
})

test('devices counted before a password change are counted again, also when the features answer last', async () => {
  const features = deferred<unknown>()
  auth.reauthenticate.mockResolvedValue(undefined)
  auth.changePassword.mockResolvedValue(undefined)
  auth.listSessions.mockResolvedValue([sessions[0]])
  mockAccess(bootstrap({ security: { activeSessions: 1, connectedDesktops: 4, recentAuthenticationAt: '2026-08-31T10:00:00Z', credentialSetupRequired: false } }))
  const answer = await capabilities.capabilities()
  capabilities.capabilities.mockReturnValueOnce(features.promise)
  const page = render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fillNewPassword()
  await screen.findByText('Password changed. Other browsers are signed out and your devices are disconnected.')
  auth.getAccountBootstrap.mockResolvedValue(bootstrap())
  features.resolve(answer)
  await page.rerender({ tab: 'overview' })
  expect(await loadedOverview()).toBeTruthy()
})

test('without the account details the recovery code has no state, and a new one still warns about an earlier one', async () => {
  mockCapabilities()
  auth.getAccountBootstrap.mockRejectedValue(new Error('offline'))
  render(AccountPage, { account: named, authState: { state: 'authenticated', account: named }, onSignedOut: vi.fn(), tab: 'security' })
  await vi.waitFor(() => expect(auth.getAccountBootstrap).toHaveBeenCalled())
  await new Promise((resolve) => setTimeout(resolve, 0))
  const row = screen.getByRole('heading', { name: 'Recovery code' }).closest('.settings-row') as HTMLElement
  expect(row.textContent).not.toMatch(/Set|Not set/)
  await fireEvent.click(within(row).getByRole('button', { name: 'New code' }))
  expect(row.textContent).toContain('Any earlier code stops working.')
})

const accountPassword = 'fictional-account-password'
const setupDetails = { secret: 'JBSWY3DPEHPK3PXP', uri: 'otpauth://totp/Sesame:ada?secret=JBSWY3DPEHPK3PXP&issuer=Sesame' }
const freshCode = 'ABCDE-FGHJK-MNPQR-STVWX-YZ012'

async function openSecurity(twoStep: 'off' | 'code' | 'passkey', { passkeys = 0, offered = true, who = account, passwordSet = twoStep !== 'passkey' } = {}) {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.listPasskeys.mockResolvedValue(Array.from({ length: passkeys }, (_, index) => ({ id: `passkey-${index}`, name: `Key ${index}`, createdAt: '2026-08-01T10:00:00Z' })))
  mockAccess(bootstrap({
    capabilities: { ...bootstrap().capabilities, twoStep: offered },
    security: { ...bootstrap().security, passwordSet, twoStep, recoveryCodeSet: twoStep !== 'off' },
  }))
  render(AccountPage, { account: who, authState: { state: 'authenticated', account: who }, onSignedOut: vi.fn(), tab: 'security' })
  await vi.waitFor(() => expect(auth.getAccountBootstrap).toHaveBeenCalled())
}

const type = (label: string, value: string) => fireEvent.input(screen.getByLabelText(label), { target: { value } })

test('two-step sign-in turns on after the password, a scanned key and a right code, and then shows the recovery code', async () => {
  auth.beginTwoStep.mockResolvedValue(setupDetails)
  auth.confirmTwoStep.mockRejectedValueOnce(new ApiError('That code is not right.', { code: 'wrong_code', status: 401 })).mockResolvedValueOnce(freshCode)
  await openSecurity('off')
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn on two-step sign-in' }))
  expect(screen.getByText('Turning it on signs out other browsers.')).toBeTruthy()
  await type('Account password', accountPassword)
  await fireEvent.submit(document.getElementById('two-step-form')!)

  expect(await screen.findByRole('img', { name: 'Setup code for your authenticator app' })).toBeTruthy()
  expect(screen.getByText(setupDetails.secret)).toBeTruthy()
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith(accountPassword)
  await type('Code from the app', '111111')
  await fireEvent.click(screen.getByRole('button', { name: 'Turn on' }))
  expect((await screen.findByRole('alert')).textContent).toContain('That code is not right.')
  await type('Code from the app', '222222')
  await fireEvent.click(screen.getByRole('button', { name: 'Turn on' }))

  expect(await screen.findByText(freshCode)).toBeTruthy()
  expect(screen.getByText(/only this code or a passkey gets you back in/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(await screen.findByRole('button', { name: 'Turn off two-step sign-in' })).toBeTruthy()
  expect(screen.queryByText(freshCode)).toBeNull()
})

test('turning two-step sign-in on says that Mail is signed out too when there is a mailbox', async () => {
  passkey.listPasskeys.mockResolvedValue([])
  mockAccess(bootstrap({ capabilities: { ...bootstrap().capabilities, twoStep: true }, mail: { url: 'https://mail.example.com', hasMailbox: true } }))
  render(AccountPage, { account, authState: authenticated, onSignedOut: vi.fn(), tab: 'security' })
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn on two-step sign-in' }))
  expect(await screen.findByText('Turning it on signs out other browsers, Sesame Mail and your mail apps.')).toBeTruthy()
})

test('neither sign-in option is offered by a server that cannot keep the secret', async () => {
  await openSecurity('off', { offered: false, passkeys: 1 })
  expect(await screen.findByText('Key 0')).toBeTruthy()
  expect(screen.queryByText('Two-step sign-in')).toBeNull()
  expect(screen.queryByText('Passkey only')).toBeNull()
})

test('with two-step sign-in on, a sensitive change asks for a code and sends nothing without one', async () => {
  await openSecurity('code', { passkeys: 1 })
  await fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))
  await type('Account password', accountPassword)
  await fireEvent.click(screen.getByRole('button', { name: 'Remove passkey' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Enter the code from your authenticator app.')
  expect(document.activeElement).toBe(screen.getByLabelText('Authenticator code'))
  expect(auth.reauthenticate).not.toHaveBeenCalled()
  await type('Authenticator code', '123456')
  await fireEvent.click(screen.getByRole('button', { name: 'Remove passkey' }))
  await vi.waitFor(() => expect(passkey.deletePasskey).toHaveBeenCalledExactlyOnceWith('passkey-0'))
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith(accountPassword, '123456')
})

test('a page that was open before two-step sign-in was turned on elsewhere starts asking for the code', async () => {
  await openSecurity('off', { passkeys: 1 })
  auth.reauthenticate.mockRejectedValueOnce(new ApiError('Enter the code from your authenticator app.', { code: 'second_step_required', status: 403 }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))
  expect(screen.queryByLabelText('Authenticator code')).toBeNull()
  await type('Account password', accountPassword)
  await fireEvent.click(screen.getByRole('button', { name: 'Remove passkey' }))
  expect(await screen.findByLabelText('Authenticator code')).toBeTruthy()
  expect(passkey.deletePasskey).not.toHaveBeenCalled()
})

test('two-step sign-in turns off with the password and a code, or with a passkey when the app is gone', async () => {
  auth.turnOffTwoStep.mockResolvedValue(undefined)
  await openSecurity('code', { passkeys: 1 })
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn off two-step sign-in' }))
  passkey.confirmWithPasskey.mockRejectedValueOnce(new Error('The passkey check was cancelled.'))
  await fireEvent.click(await screen.findByRole('button', { name: 'Use a passkey instead' }))
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.turnOffTwoStep).not.toHaveBeenCalled()
  await type('Account password', accountPassword)
  await type('Authenticator code', '123456')
  await fireEvent.submit(document.getElementById('two-step-form')!)
  expect(await screen.findByText('Two-step sign-in is off. Your recovery code no longer works.')).toBeTruthy()
  expect(auth.reauthenticate).toHaveBeenCalledExactlyOnceWith(accountPassword, '123456')
  expect(auth.turnOffTwoStep).toHaveBeenCalledTimes(1)
  expect(await screen.findByRole('button', { name: 'Turn on two-step sign-in' })).toBeTruthy()
})

test('the password is removed only after a passkey check, with a warning when there is one passkey', async () => {
  auth.removePassword.mockResolvedValue(freshCode)
  await openSecurity('off', { passkeys: 1 })
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn on passkey only' }))
  expect(screen.getByText(/Add a second passkey first if you can/)).toBeTruthy()
  passkey.confirmWithPasskey.mockRejectedValueOnce(new Error('The passkey check was cancelled.'))
  await fireEvent.click(screen.getByRole('button', { name: 'Remove password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('The passkey check was cancelled.')
  expect(auth.removePassword).not.toHaveBeenCalled()

  passkey.confirmWithPasskey.mockResolvedValueOnce(undefined)
  await fireEvent.click(screen.getByRole('button', { name: 'Remove password' }))
  expect(await screen.findByText(freshCode)).toBeTruthy()
  expect(screen.getByText(/If you lose your passkeys, only this code gets you back in/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(await screen.findByText('Removed. You sign in only with a passkey.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Turn on two-step sign-in' })).toBeNull()
})

test('two passkeys need no warning, and an account without one is not offered passkey only', async () => {
  await openSecurity('off', { passkeys: 2 })
  await fireEvent.click(await screen.findByRole('button', { name: 'Turn on passkey only' }))
  expect(screen.queryByText(/Add a second passkey first/)).toBeNull()
  cleanup()
  await openSecurity('off')
  expect(await screen.findByText('No passkeys yet.')).toBeTruthy()
  expect(screen.queryByText('Passkey only')).toBeNull()
})
