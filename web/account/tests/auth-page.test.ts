import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { LEGAL_VERSION } from '../src/lib/legal'

const auth = vi.hoisted(() => ({
  finishSecondStep: vi.fn(),
  getRegistrationStatus: vi.fn(),
  register: vi.fn(),
  signIn: vi.fn(),
  checkUsername: vi.fn(async () => true),
  confirmRecoveryEmail: vi.fn(),
  reauthenticate: vi.fn(),
  requestRecoveryEmail: vi.fn(),
}))

const passkey = vi.hoisted(() => ({
  passkeysSupported: vi.fn(() => false),
  conditionalPasskeysAvailable: vi.fn(async () => false),
  signInWithPasskey: vi.fn(),
}))

vi.mock('../src/lib/auth', () => auth)
vi.mock('../src/lib/passkey', () => passkey)
vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: '' }))

import AuthPage from '../src/pages/AuthPage.svelte'
import { ApiError } from '../src/lib/api'

const account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: true }
const newAccount = { id: 'account-new', username: 'ada', emailVerified: false, ready: true, betaAccess: false }
const recoveryCode = 'ABCDE-FGHJK-MNPQR-STVWX-YZ012'
const open = { mode: 'invite', enabled: true, requiresInvite: true, emailDeliveryAvailable: true }

let assign: ReturnType<typeof vi.fn>

function stubLocation(search = '') {
  const mock = vi.fn()
  vi.stubGlobal('location', { assign: mock, search, pathname: '/', hash: '', origin: 'http://localhost', href: 'http://localhost/' })
  return mock
}

beforeEach(() => {
  assign = stubLocation()
})

afterEach(() => {
  cleanup()
  auth.getRegistrationStatus.mockReset()
  auth.register.mockReset()
  auth.signIn.mockReset()
  auth.finishSecondStep.mockReset()
  auth.checkUsername.mockReset().mockResolvedValue(true)
  auth.confirmRecoveryEmail.mockReset()
  auth.reauthenticate.mockReset()
  auth.requestRecoveryEmail.mockReset()
  passkey.signInWithPasskey.mockReset()
  passkey.passkeysSupported.mockReset().mockReturnValue(false)
  passkey.conditionalPasskeysAvailable.mockReset().mockResolvedValue(false)
  vi.unstubAllGlobals()
})

async function fillRegistration(user: ReturnType<typeof userEvent.setup>, code?: string, recoveryEmail = '') {
  await user.type(screen.getByLabelText('Username'), 'Ada')
  if (code) await user.type(screen.getByLabelText('Invitation code'), code)
  await user.type(screen.getByLabelText('Create a password'), 'correct horse battery staple')
  if (recoveryEmail) await user.type(screen.getByLabelText(/Recovery email/), recoveryEmail)
}

const legal = { termsAccepted: true, termsVersion: LEGAL_VERSION, privacyAcknowledged: true, privacyVersion: LEGAL_VERSION }

async function registerAda(user: ReturnType<typeof userEvent.setup>, recoveryEmail = '') {
  await screen.findByLabelText('Invitation code')
  await fillRegistration(user, 'INVITE-TEST', recoveryEmail)
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Create account' }))
}

test('signs in by username, or by email for an older account, and sends one of them', async () => {
  const onAuthenticated = vi.fn()
  auth.signIn.mockResolvedValue(account)
  render(AuthPage, { mode: 'login', onAuthenticated })
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username or email'), ' Ada ')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery staple')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await vi.waitFor(() => expect(onAuthenticated).toHaveBeenCalledWith(account))
  expect(auth.signIn).toHaveBeenCalledWith({ username: 'ada' }, 'correct horse battery staple')
  expect(assign).toHaveBeenCalledWith('/account')
  cleanup()
  render(AuthPage, { mode: 'login', onAuthenticated })
  await user.type(screen.getByLabelText('Username or email'), 'tester@example.invalid')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery staple')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await vi.waitFor(() => expect(auth.signIn).toHaveBeenCalledTimes(2))
  expect(auth.signIn).toHaveBeenLastCalledWith({ email: 'tester@example.invalid' }, 'correct horse battery staple')
}, 15_000)

test('shows the sign-in failure, clears the password and moves focus to the message', async () => {
  auth.signIn.mockRejectedValue(new Error('The username or password is incorrect.'))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await fireEvent.input(screen.getByLabelText('Username or email'), { target: { value: 'ada' } })
  await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'wrong password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('The username or password is incorrect.')
  expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('')
  await vi.waitFor(() => expect(document.activeElement).toBe(alert))
})

test('a suspended account sees its statement as plain text and stays on the page', async () => {
  const statement = { id: 'n-1', kind: 'statement-of-reasons', subject: 'Account suspended for spam', body: 'Facts: <b>bulk mail</b> sent on 2026-12-01.', createdAt: '2026-12-13T10:00:00Z' }
  auth.signIn.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'login', onAuthenticated })
  await fireEvent.input(screen.getByLabelText('Username or email'), { target: { value: 'ada' } })
  await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'right password' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(await screen.findByText('This account is suspended')).toBeTruthy()
  expect(screen.getByText('Account suspended for spam')).toBeTruthy()
  const body = screen.getByText('Facts: <b>bulk mail</b> sent on 2026-12-01.')
  expect(body.querySelector('b')).toBeNull()
  expect(screen.getByRole('link', { name: 'contact support' }).getAttribute('href')).toBe('/support?category=account#new-request')
  expect(onAuthenticated).not.toHaveBeenCalled()
  expect(assign).not.toHaveBeenCalled()
})

test('the sign-in page offers recovery and sign-up where a person looks for them', () => {
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  expect(screen.getByRole('link', { name: 'Forgot password?' }).getAttribute('href')).toBe('/forgot-password')
  expect(screen.getByRole('link', { name: 'Create an account' }).getAttribute('href')).toBe('/register')
})

test('the password name does not include the show button, and the button says what it does', async () => {
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  const field = screen.getByLabelText('Password') as HTMLInputElement
  expect(field.type).toBe('password')
  await fireEvent.click(screen.getByRole('button', { name: 'Show password' }))
  expect(field.type).toBe('text')
  expect(screen.getByRole('button', { name: 'Hide password' })).toBeTruthy()
})

test('sign-up asks for a username and no email address to sign in with', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  expect(screen.getByLabelText('Username')).toBeTruthy()
  expect(screen.queryByLabelText('Email')).toBeNull()
  expect((screen.getByLabelText(/Recovery email/) as HTMLInputElement).required).toBe(false)
})

test('creates an invited account, shows the recovery code once and continues only after it is saved', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  const setItem = vi.spyOn(Storage.prototype, 'setItem')
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'register', onAuthenticated })
  const user = userEvent.setup()
  await registerAda(user)
  expect(await screen.findByRole('heading', { name: 'Save your recovery code' })).toBeTruthy()
  expect(auth.register).toHaveBeenCalledWith({ username: 'ada', password: 'correct horse battery staple', recoveryEmail: undefined, inviteCode: 'INVITE-TEST' }, legal, expect.any(AbortSignal))
  expect(onAuthenticated).toHaveBeenCalledWith(newAccount)
  expect(screen.getByText('MNPQR')).toBeTruthy()
  expect(window.location.search).not.toContain('ABCDE')
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(screen.getByRole('alert').textContent).toContain('Save the code first')
  expect(document.activeElement).toBe(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  expect(assign).not.toHaveBeenCalled()
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(assign).toHaveBeenCalledWith('/account')
  expect(setItem.mock.calls.some((call) => call.join(' ').includes('ABCDE'))).toBe(false)
  setItem.mockRestore()
})

test('the recovery code can be copied and downloaded as a text file that names the account', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  const created: Blob[] = []
  const createObjectURL = vi.fn((blob: Blob) => { created.push(blob); return 'blob:recovery' })
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() }))
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  const writeText = vi.spyOn(navigator.clipboard, 'writeText')
  await registerAda(user)
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  await user.click(screen.getByRole('button', { name: 'Copy' }))
  expect(writeText).toHaveBeenCalledWith(recoveryCode)
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Download' }))
  expect(click).toHaveBeenCalled()
  expect(await created[0].text()).toBe(`Sesame recovery code for ada\n${recoveryCode}\n`)
  click.mockRestore()
})

test('with a recovery email the next step takes the emailed code, and Later leaves without it', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: true })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user, 'ada@example.invalid')
  expect(auth.register.mock.calls[0][0].recoveryEmail).toBe('ada@example.invalid')
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(await screen.findByRole('heading', { name: 'Confirm your recovery email' })).toBeTruthy()
  expect(screen.getByText('ada@example.invalid')).toBeTruthy()
  expect(screen.queryByText('MNPQR')).toBeNull()
  expect(assign).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Later' }))
  expect(assign).toHaveBeenCalledWith('/account')
})

test('the emailed code confirms the recovery email before the page moves on', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: true })
  const confirmed = { ...newAccount, email: 'ada@example.invalid', emailVerified: true }
  auth.confirmRecoveryEmail.mockRejectedValueOnce(new Error('That code is wrong or has expired.')).mockResolvedValue(confirmed)
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'register', onAuthenticated })
  const user = userEvent.setup()
  await registerAda(user, 'ada@example.invalid')
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  await screen.findByRole('heading', { name: 'Confirm your recovery email' })
  expect(screen.getByLabelText('Code').getAttribute('aria-invalid')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Confirm email' }))
  expect(screen.getByRole('alert').textContent).toContain('Enter the 6-digit code from the email.')
  expect(screen.getByLabelText('Code').getAttribute('aria-invalid')).toBe('true')
  expect(document.getElementById(screen.getByLabelText('Code').getAttribute('aria-describedby') ?? '')).toBe(screen.getByRole('alert'))
  expect(auth.confirmRecoveryEmail).not.toHaveBeenCalled()
  await user.type(screen.getByLabelText('Code'), '123456')
  await user.click(screen.getByRole('button', { name: 'Confirm email' }))
  expect((await screen.findByRole('alert')).textContent).toContain('That code is wrong or has expired.')
  expect(document.getElementById(screen.getByLabelText('Code').getAttribute('aria-describedby') ?? '')).toBe(screen.getByRole('alert'))
  expect(assign).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Confirm email' }))
  await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('/account'))
  expect(auth.confirmRecoveryEmail).toHaveBeenLastCalledWith('123456')
  expect(onAuthenticated).toHaveBeenLastCalledWith(confirmed)
})

test('after sign-up a safe sign-in request is resumed only once the code is saved, and an unsafe one is ignored', async () => {
  for (const [search, target] of [['?next=%2Foauth%2Flogin%3Fid%3Dreq-1', '/oauth/login?id=req-1'], ['?next=https%3A%2F%2Fevil.invalid%2F', '/account']]) {
    assign = stubLocation(search)
    auth.getRegistrationStatus.mockResolvedValue(open)
    auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
    render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
    const user = userEvent.setup()
    await registerAda(user)
    await screen.findByRole('heading', { name: 'Save your recovery code' })
    expect(assign).not.toHaveBeenCalled()
    await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(assign).toHaveBeenCalledWith(target)
    cleanup()
  }
})

test('a taken name at sign-up is marked on the field, which keeps focus', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockRejectedValue(new ApiError('That username is taken.', { code: 'username_taken', status: 409 }))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user)
  const field = screen.getByLabelText('Username')
  await vi.waitFor(() => expect(field.getAttribute('aria-invalid')).toBe('true'))
  expect(screen.getByText('That username is taken.')).toBeTruthy()
  expect(document.activeElement).toBe(field)
  expect(screen.queryByRole('heading', { name: 'Save your recovery code' })).toBeNull()
})

test('a common password at sign-up is marked on the field, which keeps focus', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  const message = 'That password is easy to guess. Choose a less common one.'
  auth.register.mockRejectedValue(new ApiError(message, { code: 'common_password', status: 400 }))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await registerAda(userEvent.setup())
  const field = document.getElementById('auth-password')
  await vi.waitFor(() => expect(field?.getAttribute('aria-invalid')).toBe('true'))
  expect(screen.getByText(message)).toBeTruthy()
  expect(document.activeElement).toBe(field)
})

test('the name is checked when the field loses focus, and the answer is shown', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.checkUsername.mockResolvedValueOnce(false).mockResolvedValueOnce(true)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username'), 'Taken.Name')
  await user.tab()
  expect(await screen.findByText('That username is taken.')).toBeTruthy()
  expect(auth.checkUsername).toHaveBeenCalledWith('taken.name', expect.any(AbortSignal))
  await user.clear(screen.getByLabelText('Username'))
  await user.type(screen.getByLabelText('Username'), 'free-name')
  await user.tab()
  expect(await screen.findByText('free-name is free.')).toBeTruthy()
  expect(screen.queryByText('That username is taken.')).toBeNull()
})

test('a reserved name the server refuses at the check is shown as refused', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.checkUsername.mockRejectedValueOnce(new ApiError('Some names are reserved.', { code: 'invalid_username', status: 400 }))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username'), 'admin')
  await user.tab()
  expect(await screen.findByText("You can't use that username.")).toBeTruthy()
  expect(screen.getByLabelText('Username').getAttribute('aria-invalid')).toBe('true')
  expect(screen.queryByText('admin is free.')).toBeNull()
})

test('a name that breaks the rules is refused in the field with no check and no sign-up', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const user = userEvent.setup()
  for (const [name, problem] of [['a', 'Use 2 to 64 characters.'], ['ada@home', 'Use letters, digits, dots, dashes or underscores.'], ['-ada', 'Start and end with a letter or digit.'], ['a..b', 'Use one dot at a time.']]) {
    await user.clear(screen.getByLabelText('Username'))
    await user.type(screen.getByLabelText('Username'), name)
    await user.tab()
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    expect(screen.getByText(problem)).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByLabelText('Username'))
  }
  expect(auth.checkUsername).not.toHaveBeenCalled()
  expect(auth.register).not.toHaveBeenCalled()
})

test('a failed name check does not stop the sign-up', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.checkUsername.mockRejectedValue(new Error('Too many checks.'))
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user)
  expect(await screen.findByRole('heading', { name: 'Save your recovery code' })).toBeTruthy()
  expect(screen.queryByText('Too many checks.')).toBeNull()
})

test('a missing agreement is explained next to the box and sends nothing, instead of leaving a dead button', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const user = userEvent.setup()
  await fillRegistration(user, 'INVITE-TEST')
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  expect(auth.register).not.toHaveBeenCalled()
  const box = screen.getByRole('checkbox')
  expect(screen.getByRole('alert').textContent).toContain('Accept the Terms of Use')
  expect(box.getAttribute('aria-describedby')).toBe(screen.getByRole('alert').id)
  expect(document.activeElement).toBe(box)
})

test('shows the registration failure without claiming an account was created', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockRejectedValue(new Error('This invitation is unavailable.'))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user)
  expect((await screen.findByRole('alert')).textContent).toContain('This invitation is unavailable.')
  expect(screen.queryByRole('heading', { name: 'Save your recovery code' })).toBeNull()
})

test('an invitation link fills the code in and says so, with a way to use another code', async () => {
  stubLocation('?invite=LINK-CODE&invite=SECOND&next=https%3A%2F%2Fexample.test')
  const replaceState = vi.fn()
  vi.stubGlobal('history', { state: null, replaceState })
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  expect(await screen.findByText('Invitation applied')).toBeTruthy()
  expect(replaceState).toHaveBeenCalledWith(null, '', '/register')
  expect(screen.queryByLabelText('Invitation code')).toBeNull()
  const user = userEvent.setup()
  await fillRegistration(user)
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  expect(auth.register.mock.calls[0][0].inviteCode).toBe('LINK-CODE')
})

test('with open sign-up the invitation stays visible, and a refresh leaves an optional field that says what it is for', async () => {
  const anyone = { ...open, mode: 'public', requiresInvite: false }
  stubLocation('?invite=LINK-CODE')
  vi.stubGlobal('history', { state: null, replaceState: vi.fn() })
  auth.getRegistrationStatus.mockResolvedValue(anyone)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  expect(await screen.findByText('Invitation applied')).toBeTruthy()
  cleanup()

  stubLocation('')
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const field = await screen.findByLabelText('Invitation code optional') as HTMLInputElement
  expect(field.value).toBe('')
  expect(field.required).toBe(false)
  expect(screen.getByText('You only need one for Sesame Mail.')).toBeTruthy()
  const user = userEvent.setup()
  await user.type(field, 'TYPED-AGAIN')
  await user.type(screen.getByLabelText('Username'), 'ada')
  await user.type(screen.getByLabelText('Create a password'), 'correct horse battery staple')
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  expect(auth.register.mock.calls[0][0].inviteCode).toBe('TYPED-AGAIN')
})

test('with open sign-up an account needs no invitation', async () => {
  stubLocation('')
  auth.getRegistrationStatus.mockResolvedValue({ ...open, mode: 'public', requiresInvite: false })
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code optional')
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username'), 'ada')
  await user.type(screen.getByLabelText('Create a password'), 'correct horse battery staple')
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  expect(auth.register.mock.calls[0][0].inviteCode).toBeUndefined()
})

test('using another code shows the field with the linked code in it', async () => {
  const next = '?next=%2Foauth%2Flogin%3Fid%3Dreq-1'
  stubLocation(next + '&invite=LINK-CODE')
  const replaceState = vi.fn()
  vi.stubGlobal('history', { state: null, replaceState })
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await fireEvent.click(await screen.findByRole('button', { name: 'Use another code' }))
  expect(replaceState).toHaveBeenCalledWith(null, '', '/register' + next)
  expect((screen.getByLabelText('Invitation code') as HTMLInputElement).value).toBe('LINK-CODE')
  expect(screen.queryByText('Invitation applied')).toBeNull()
})

test('says the password length before it is typed and counts toward it', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  expect(screen.getByText(/12 characters or more/)).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Create a password'), { target: { value: 'short' } })
  expect(screen.getByText('5 of 12 characters')).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Create a password'), { target: { value: 'long enough now' } })
  expect(screen.getByText('Long enough')).toBeTruthy()
})

test('shows the invite-only notice when registration is closed, with a way to ask for an invitation', async () => {
  auth.getRegistrationStatus.mockResolvedValue({ mode: 'closed', enabled: false, requiresInvite: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  expect(await screen.findByText('Invite only for now')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Create account' })).toBeNull()
  expect(screen.getByRole('link', { name: 'Ask for an invitation' }).getAttribute('href')).toBe('/support?category=account#new-request')
  expect(screen.getByRole('link', { name: 'Back to sign in' })).toBeTruthy()
})

test('a failed registration check says so and offers a retry instead of claiming the beta is closed', async () => {
  auth.getRegistrationStatus.mockRejectedValueOnce(new Error('The account service could not be reached.'))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  expect((await screen.findByRole('alert')).textContent).toContain('The account service could not be reached.')
  expect(screen.queryByText('Invite only for now')).toBeNull()
  auth.getRegistrationStatus.mockResolvedValue(open)
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByLabelText('Invitation code')).toBeTruthy()
  expect(auth.getRegistrationStatus).toHaveBeenCalledTimes(2)
})

test('where the browser supports it the sign-in field offers passkeys in autofill and starts a quiet request', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockReturnValue(new Promise(() => {}))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1))
  expect(passkey.signInWithPasskey.mock.calls[0][0]).toMatchObject({ conditional: true })
  expect(screen.getByLabelText('Username or email').getAttribute('autocomplete')).toBe('username webauthn')
})

test('choosing a passkey from autofill signs in', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockResolvedValue(account)
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'login', onAuthenticated })
  await vi.waitFor(() => expect(onAuthenticated).toHaveBeenCalledWith(account))
  expect(assign).toHaveBeenCalledWith('/account')
})

test('a quiet passkey request that fails or is dismissed shows no error', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockRejectedValue(new Error('Passkey sign-in was cancelled.'))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalled())
  await Promise.resolve()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a suspended person who picks a passkey from autofill sees the notice', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  const statement = { id: 'n-2', kind: 'statement-of-reasons', subject: 'Your Sesame account is suspended until 26 December 2026 at 09:00 UTC', body: 'It ends by itself on 26 December 2026 at 09:00 UTC.', createdAt: '2026-12-24T10:00:00Z' }
  passkey.signInWithPasskey.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'login', onAuthenticated })
  expect(await screen.findByText(statement.subject)).toBeTruthy()
  expect(screen.getByText(statement.body)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'contact support' })).toBeTruthy()
  expect(onAuthenticated).not.toHaveBeenCalled()
  expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1)
})

test('a suspended person whose notice is missing still learns of the suspension from autofill', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423 }))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  expect((await screen.findByRole('alert')).textContent).toContain('This Sesame account is suspended.')
})

test('a quiet passkey request refused for another reason shows no error', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockRejectedValue(new ApiError('Too many tries.', { code: 'rate_limited', status: 429 }))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalled())
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByRole('alert')).toBeNull()
})

test('pressing the passkey button stops the quiet request and asks openly', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockReturnValueOnce(new Promise(() => {})).mockResolvedValue(account)
  const onAuthenticated = vi.fn()
  render(AuthPage, { mode: 'login', onAuthenticated })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1))
  const quiet = passkey.signInWithPasskey.mock.calls[0][0] as { signal: AbortSignal }
  await fireEvent.click(screen.getByRole('button', { name: 'Sign in with a passkey' }))
  expect(quiet.signal.aborted).toBe(true)
  await vi.waitFor(() => expect(onAuthenticated).toHaveBeenCalledWith(account))
  expect(passkey.signInWithPasskey.mock.calls[1][0]?.conditional).toBeFalsy()
})

test('without conditional support the sign-in field keeps a plain username autofill and the button still works', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await Promise.resolve()
  expect(screen.getByLabelText('Username or email').getAttribute('autocomplete')).toBe('username')
  expect(passkey.signInWithPasskey).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'Sign in with a passkey' })).toBeTruthy()
})

test('a successful password sign-in does not start another quiet passkey request while the page leaves', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockReturnValue(new Promise(() => {}))
  auth.signIn.mockResolvedValue(account)
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1))
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username or email'), 'ada')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery staple')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await vi.waitFor(() => expect(assign).toHaveBeenCalledWith('/account'))
  expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1)
})

test('a failed password sign-in starts the quiet passkey request again', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockReturnValue(new Promise(() => {}))
  auth.signIn.mockRejectedValue(new Error('The username or password is incorrect.'))
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(1))
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username or email'), 'ada')
  await user.type(screen.getByLabelText('Password'), 'wrong password here')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await vi.waitFor(() => expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(2))
})

test('registration checks the fields itself and shows the length problem next to the hint instead of a browser bubble', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const form = screen.getByRole('button', { name: 'Create account' }).closest('form') as HTMLFormElement
  expect(form.noValidate).toBe(true)
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username'), 'ada')
  await user.type(screen.getByLabelText('Invitation code'), 'INVITE-TEST')
  await user.type(screen.getByLabelText('Create a password'), 'short')
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  expect(auth.register).not.toHaveBeenCalled()
  const passwordInput = screen.getByLabelText('Create a password')
  expect(screen.getByText('5 of 12 characters')).toBeTruthy()
  expect(screen.getByText('Use a password of at least 12 characters.')).toBeTruthy()
  expect(passwordInput.getAttribute('aria-invalid')).toBe('true')
  expect(passwordInput.getAttribute('aria-describedby')).toBe('auth-password-note auth-password-error')
  expect(document.activeElement).toBe(passwordInput)
})

test('registration names a missing username, a malformed recovery email and a missing invitation code on their own fields', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  const user = userEvent.setup()
  await user.type(screen.getByLabelText(/Recovery email/), 'not-an-address')
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  expect(screen.getByText('Enter a username.')).toBeTruthy()
  expect(screen.getByText('Enter a full email address, such as name@example.com.')).toBeTruthy()
  expect(screen.getByText('Enter your invitation code.')).toBeTruthy()
  expect(document.activeElement).toBe(screen.getByLabelText('Username'))
  expect(screen.getByLabelText(/Recovery email/).getAttribute('aria-describedby')).toBe('auth-recovery-email-hint auth-recovery-email-error')
  expect(auth.register).not.toHaveBeenCalled()
})

test('the sign-in form keeps the browser checks', async () => {
  render(AuthPage, { mode: 'login', onAuthenticated: vi.fn() })
  const form = screen.getByRole('button', { name: 'Sign in' }).closest('form') as HTMLFormElement
  expect(form.noValidate).toBe(false)
})

async function settled() {
  await new Promise((resolve) => setTimeout(resolve, 0))
  await tick()
}

function pendingCheck() {
  let settle: { resolve: (available: boolean) => void; reject: (reason: unknown) => void } = { resolve: () => {}, reject: () => {} }
  auth.checkUsername.mockImplementationOnce(() => new Promise<boolean>((resolve, reject) => { settle = { resolve, reject } }))
  return (outcome: { available: boolean } | { failure: unknown }) => 'available' in outcome ? settle.resolve(outcome.available) : settle.reject(outcome.failure)
}

async function checkThenRename(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByLabelText('Invitation code')
  await user.type(screen.getByLabelText('Username'), 'alice')
  await user.tab()
  await vi.waitFor(() => expect(auth.checkUsername).toHaveBeenCalledWith('alice', expect.any(AbortSignal)))
  await user.clear(screen.getByLabelText('Username'))
  await user.type(screen.getByLabelText('Username'), 'bob')
}

for (const [answer, outcome, shown] of [
  ['free', { available: true }, 'bob is free.'],
  ['refused', { failure: new ApiError('Some names are reserved.', { code: 'invalid_username', status: 400 }) }, "You can't use that username."],
] as const) {
  test(`a ${answer} answer for a name that was since changed is not shown for the new name, which is checked next`, async () => {
    auth.getRegistrationStatus.mockResolvedValue(open)
    const answerAlice = pendingCheck()
    auth.checkUsername.mockResolvedValueOnce(false)
    render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
    const user = userEvent.setup()
    await checkThenRename(user)
    answerAlice(outcome)
    await settled()
    expect(screen.queryByText(shown)).toBeNull()
    expect(screen.getByLabelText('Username').getAttribute('aria-invalid')).toBeNull()
    await user.tab()
    expect(auth.checkUsername).toHaveBeenLastCalledWith('bob', expect.any(AbortSignal))
    expect(await screen.findByText('That username is taken.')).toBeTruthy()
  })
}

test('a slow name check does not replace the taken answer from sign-up', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  const answerAda = pendingCheck()
  auth.register.mockRejectedValue(new ApiError('That username is taken.', { code: 'username_taken', status: 409 }))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user)
  expect(await screen.findByText('That username is taken.')).toBeTruthy()
  answerAda({ available: true })
  await settled()
  expect(screen.getByText('That username is taken.')).toBeTruthy()
  expect(screen.queryByText('ada is free.')).toBeNull()
  expect(screen.getByLabelText('Username').getAttribute('aria-invalid')).toBe('true')
})

test('when the recovery email could not be sent, sign-up keeps the address and sends it again after the password', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  auth.reauthenticate.mockRejectedValueOnce(new Error('The password is incorrect.')).mockResolvedValue(undefined)
  auth.requestRecoveryEmail.mockResolvedValue(undefined)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user, 'ada@example.invalid')
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(await screen.findByRole('heading', { name: 'Confirm your recovery email' })).toBeTruthy()
  expect(screen.getByText("We couldn't send a code to ada@example.invalid.")).toBeTruthy()
  expect(assign).not.toHaveBeenCalled()
  await user.type(screen.getByLabelText('Password'), 'wrong password')
  await user.click(screen.getByRole('button', { name: 'Send code' }))
  expect((await screen.findByText('The password is incorrect.')).closest('[role="alert"]')).toBeTruthy()
  expect(auth.requestRecoveryEmail).not.toHaveBeenCalled()
  expect((screen.getByLabelText('Password') as HTMLInputElement).value).toBe('')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery staple')
  await user.click(screen.getByRole('button', { name: 'Send code' }))
  expect(await screen.findByLabelText('Code')).toBeTruthy()
  expect(auth.reauthenticate).toHaveBeenLastCalledWith('correct horse battery staple')
  expect(auth.requestRecoveryEmail).toHaveBeenCalledWith('ada@example.invalid')
  expect(screen.getByText('ada@example.invalid')).toBeTruthy()
  expect(assign).not.toHaveBeenCalled()
})

test('when the recovery email could not be sent, Later leaves without it', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user, 'ada@example.invalid')
  await screen.findByRole('heading', { name: 'Save your recovery code' })
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  await screen.findByText("We couldn't send a code to ada@example.invalid.")
  await user.click(screen.getByRole('button', { name: 'Later' }))
  expect(assign).toHaveBeenCalledWith('/account')
  expect(auth.requestRecoveryEmail).not.toHaveBeenCalled()
})

test('a blank first invitation still removes every invitation from history', async () => {
  stubLocation('?invite=&invite=EXAMPLE')
  const replaceState = vi.fn()
  vi.stubGlobal('history', { state: null, replaceState })
  auth.getRegistrationStatus.mockResolvedValue(open)
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  await screen.findByLabelText('Invitation code')
  expect(replaceState).toHaveBeenCalledWith(null, '', '/register')
  expect(screen.queryByText('Invitation applied')).toBeNull()
})

test.each([false, undefined, 'true'])('registration skips recovery email when delivery is %s', async (emailDeliveryAvailable) => {
  auth.getRegistrationStatus.mockResolvedValue({ ...open, emailDeliveryAvailable })
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await screen.findByLabelText('Invitation code')
  expect(screen.queryByLabelText(/Recovery email/)).toBeNull()
  await registerAda(user)
  expect(auth.register.mock.calls[0][0].recoveryEmail).toBeUndefined()
  await user.click(await screen.findByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(assign).toHaveBeenCalledWith('/account')
  expect(auth.reauthenticate).not.toHaveBeenCalled()
})

test('a sender switched off during signup ends password retries but allows continuing', async () => {
  auth.getRegistrationStatus.mockResolvedValue(open)
  auth.register.mockResolvedValue({ account: newAccount, recoveryCode, recoveryEmailSent: false })
  auth.requestRecoveryEmail.mockRejectedValue(new ApiError('Email is not configured.', { status: 503, code: 'email_unavailable' }))
  render(AuthPage, { mode: 'register', onAuthenticated: vi.fn() })
  const user = userEvent.setup()
  await registerAda(user, 'ada@example.invalid')
  await user.click(await screen.findByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  await user.type(screen.getByLabelText('Password'), 'fictional account password')
  await user.click(screen.getByRole('button', { name: 'Send code' }))
  expect(await screen.findByText('Email recovery is unavailable. Keep your recovery code.')).toBeTruthy()
  expect(screen.queryByLabelText('Password')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(assign).toHaveBeenCalledWith('/account')
})

async function reachSecondStep(onAuthenticated = vi.fn()) {
  auth.signIn.mockRejectedValue(new ApiError('Enter the code from your authenticator app.', { code: 'second_step_required', status: 403 }))
  render(AuthPage, { mode: 'login', onAuthenticated })
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username or email'), 'ada')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery staple')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByRole('heading', { name: 'Enter your code' })
  return { user, onAuthenticated }
}

test('the right password on an account with two-step sign-in asks for a code before anyone is signed in', async () => {
  assign = stubLocation(`?next=${encodeURIComponent('/oauth/login?id=request-test')}`)
  const { user, onAuthenticated } = await reachSecondStep()
  expect(onAuthenticated).not.toHaveBeenCalled()
  expect(assign).not.toHaveBeenCalled()
  const field = screen.getByLabelText('Code from your authenticator app')
  expect(document.activeElement).toBe(field)

  auth.finishSecondStep.mockRejectedValueOnce(new ApiError('That code is wrong or was already used. Wait for the next one.', { code: 'wrong_code', status: 401 }))
  await user.type(field, '111111')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  expect((await screen.findByRole('alert')).textContent).toContain('That code is wrong')
  expect(onAuthenticated).not.toHaveBeenCalled()

  auth.finishSecondStep.mockResolvedValueOnce({ account, twoStepTurnedOff: false, recoveryCode: '' })
  await user.type(screen.getByLabelText('Code from your authenticator app'), '222222')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await vi.waitFor(() => expect(onAuthenticated).toHaveBeenCalledExactlyOnceWith(account))
  expect(auth.finishSecondStep).toHaveBeenLastCalledWith({ code: '222222' })
  expect(assign).toHaveBeenCalledExactlyOnceWith('/oauth/login?id=request-test')
})

test('a second step that took too long goes back to the password with the reason', async () => {
  const { user } = await reachSecondStep()
  auth.finishSecondStep.mockRejectedValue(new ApiError('That took too long. Sign in again.', { code: 'second_step_expired', status: 401 }))
  await user.type(screen.getByLabelText('Code from your authenticator app'), '111111')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(await screen.findByLabelText('Username or email')).toBeTruthy()
  expect((await screen.findByRole('alert')).textContent).toContain('That took too long. Sign in again.')
})

test('a recovery code signs in, says two-step sign-in is off, and shows the new code before moving on', async () => {
  const { user, onAuthenticated } = await reachSecondStep()
  await user.click(screen.getByRole('button', { name: 'Use your recovery code' }))
  expect(screen.getByText('This turns two-step sign-in off.')).toBeTruthy()
  auth.finishSecondStep.mockResolvedValue({ account: newAccount, twoStepTurnedOff: true, recoveryCode })
  await user.type(screen.getByLabelText('Recovery code'), 'OLDAA-BBBBB-CCCCC-DDDDD-EEEEE')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(await screen.findByRole('heading', { name: 'Two-step sign-in is off' })).toBeTruthy()
  expect(auth.finishSecondStep).toHaveBeenCalledExactlyOnceWith({ recoveryCode: 'OLDAA-BBBBB-CCCCC-DDDDD-EEEEE' })
  expect(onAuthenticated).toHaveBeenCalledExactlyOnceWith(newAccount)
  expect(screen.getByText(recoveryCode)).toBeTruthy()
  expect(assign).not.toHaveBeenCalled()
  await user.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await user.click(screen.getByRole('button', { name: 'Continue' }))
  expect(assign).toHaveBeenCalledExactlyOnceWith('/account')
})

test('a passkey can stand in for the code', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  const { user, onAuthenticated } = await reachSecondStep()
  passkey.signInWithPasskey.mockResolvedValue(account)
  await user.click(screen.getByRole('button', { name: 'Sign in with a passkey' }))
  await vi.waitFor(() => expect(onAuthenticated).toHaveBeenCalledExactlyOnceWith(account))
  expect(auth.finishSecondStep).not.toHaveBeenCalled()
})

test('nothing can restart a passkey request while a recovery code is being checked', async () => {
  passkey.passkeysSupported.mockReturnValue(true)
  passkey.conditionalPasskeysAvailable.mockResolvedValue(true)
  passkey.signInWithPasskey.mockReturnValue(new Promise(() => {}))
  const { user } = await reachSecondStep()
  await user.click(screen.getByRole('button', { name: 'Use your recovery code' }))
  let answer!: (result: unknown) => void
  auth.finishSecondStep.mockReturnValue(new Promise((resolve) => { answer = resolve }))
  await user.type(screen.getByLabelText('Recovery code'), 'OLDAA-BBBBB-CCCCC-DDDDD-EEEEE')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  const requests = passkey.signInWithPasskey.mock.calls.length
  await user.click(screen.getByRole('button', { name: 'Back to sign in' }))
  expect(passkey.signInWithPasskey).toHaveBeenCalledTimes(requests)
  answer({ account: newAccount, twoStepTurnedOff: true, recoveryCode })
  expect(await screen.findByText(recoveryCode)).toBeTruthy()
})

test('an account suspended before the code is sent shows the notice on the sign-in form', async () => {
  const statement = { id: 'n-3', kind: 'statement-of-reasons', subject: 'Your Sesame account is suspended', body: 'Facts: bulk mail sent on 2026-12-01.', createdAt: '2026-12-13T10:00:00Z' }
  const { user } = await reachSecondStep()
  auth.finishSecondStep.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  await user.type(screen.getByLabelText('Code from your authenticator app'), '111111')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(await screen.findByText(statement.body)).toBeTruthy()
  expect(screen.getByLabelText('Username or email')).toBeTruthy()
})
