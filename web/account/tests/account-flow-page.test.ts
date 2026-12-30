import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

const auth = vi.hoisted(() => ({
  confirmEmailChange: vi.fn(),
  getRegistrationStatus: vi.fn(),
  confirmEmailVerification: vi.fn(),
  confirmPasswordRecovery: vi.fn(),
  requestPasswordRecovery: vi.fn(),
  setupPassword: vi.fn(),
}))

vi.mock('../src/lib/auth', () => auth)

import { ApiError } from '../src/lib/api'
import AccountFlowPage from '../src/pages/AccountFlowPage.svelte'

function apiFailure(message: string, code: string) {
  return Object.assign(new Error(message), { code })
}

const account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: true }

beforeEach(() => {
  auth.getRegistrationStatus.mockResolvedValue({ emailDeliveryAvailable: true })
  window.history.replaceState({}, '', `/verify-email#token=${'t'.repeat(40)}`)
})

afterEach(() => {
  cleanup()
  Object.values(auth).forEach((mock) => mock.mockReset())
  window.history.replaceState({}, '', '/')
})

async function verify() {
  await fireEvent.click(screen.getByRole('button', { name: 'Choose a new password instead' }))
}

async function verifyWith(password: string) {
  await fireEvent.input(screen.getByLabelText('Your password'), { target: { value: password } })
  await fireEvent.click(screen.getByRole('button', { name: 'Verify email' }))
}

async function fillPasswords(first: string, second: string) {
  await fireEvent.input(screen.getAllByLabelText(/new password/i)[0], { target: { value: first } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: second } })
}

test('asks for a password after the first verification and finishes once it is set', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: true })
  auth.setupPassword.mockResolvedValue(undefined)
  const onAuthenticated = vi.fn()
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated })
  await verify()

  expect(await screen.findByRole('heading', { name: 'Choose a password' })).toBeTruthy()
  expect(onAuthenticated).toHaveBeenCalledWith(account)
  expect(screen.queryByRole('link', { name: 'Open account' })).toBeNull()
  expect(screen.getByRole('link', { name: 'add a passkey' }).getAttribute('href')).toBe('/account/security')

  await fillPasswords('fictional-first-password', 'fictional-first-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect(auth.setupPassword).toHaveBeenCalledWith('fictional-first-password')
  expect(await screen.findByRole('heading', { name: 'Password set' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open account' }).getAttribute('href')).toBe('/account')
})

test('skips the password step when the account keeps its credentials', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: false })
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verify()

  expect(await screen.findByRole('heading', { name: 'Email verified' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Choose a password' })).toBeNull()
  expect(screen.getByRole('link', { name: 'Open account' })).toBeTruthy()
})

test('does not send mismatched passwords', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: true })
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verify()
  await screen.findByRole('heading', { name: 'Choose a password' })

  await fillPasswords('fictional-first-password', 'fictional-other-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect((await screen.findByRole('alert')).textContent).toContain('The new passwords do not match.')
  expect(auth.setupPassword).not.toHaveBeenCalled()
})

test('points to password recovery when the sign-in is too old', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: true })
  auth.setupPassword.mockRejectedValue(apiFailure('Confirm your account password before making this change.', 'recent_auth_required'))
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verify()
  await screen.findByRole('heading', { name: 'Choose a password' })

  await fillPasswords('fictional-first-password', 'fictional-first-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect((await screen.findByRole('alert')).textContent).toContain('This sign-in is too old to set a password.')
  expect(screen.getByRole('link', { name: 'send yourself a recovery link' }).getAttribute('href')).toBe('/forgot-password')
  expect(screen.getByRole('heading', { name: 'Choose a password' })).toBeTruthy()
})

test('shows the service message when setting the password fails', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: true })
  auth.setupPassword.mockRejectedValue(apiFailure('This account already has a password. Change it from the security settings.', 'password_already_set'))
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verify()
  await screen.findByRole('heading', { name: 'Choose a password' })

  await fillPasswords('fictional-first-password', 'fictional-first-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect((await screen.findByRole('alert')).textContent).toContain('This account already has a password.')
  expect(screen.queryByRole('link', { name: 'send yourself a recovery link' })).toBeNull()
})

test('asks for the password chosen at sign-up and finishes without asking for another when it is right', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: false })
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  expect(screen.getByText(/Enter your account password to finish/)).toBeTruthy()
  await verifyWith('fictional-signup-password')
  expect(auth.confirmEmailVerification).toHaveBeenCalledWith('t'.repeat(40), 'fictional-signup-password')
  expect(await screen.findByRole('heading', { name: 'Email verified' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Choose a password' })).toBeNull()
})

test('does not send a verification without a password unless a new one is chosen on purpose', async () => {
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await fireEvent.click(screen.getByRole('button', { name: 'Verify email' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Enter the password you chose')
  expect(auth.confirmEmailVerification).not.toHaveBeenCalled()
})

test('choosing a new password instead verifies with no password', async () => {
  auth.confirmEmailVerification.mockResolvedValue({ account, credentialSetupRequired: true })
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verify()
  expect(auth.confirmEmailVerification).toHaveBeenCalledWith('t'.repeat(40), undefined)
  expect(await screen.findByRole('heading', { name: 'Choose a password' })).toBeTruthy()
})

test('a wrong password says so, clears the field and leaves both ways forward open', async () => {
  auth.confirmEmailVerification.mockRejectedValue(apiFailure('That is not the password chosen when this account was created.', 'incorrect_password'))
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated: vi.fn() })
  await verifyWith('fictional-wrong-password')
  expect((await screen.findByRole('alert')).textContent).toContain('That is not the password chosen')
  expect((screen.getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect(screen.getByRole('button', { name: 'Verify email' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Choose a new password instead' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Email verified' })).toBeNull()
})

test('says before and after a reset that it removes every passkey', async () => {
  window.history.replaceState({}, '', `/reset-password#token=${'t'.repeat(40)}`)
  auth.confirmPasswordRecovery.mockResolvedValue({ account, passkeysKept: false, twoStepTurnedOff: false, recoveryCode: '' })
  render(AccountFlowPage, { mode: 'reset-password', onAuthenticated: vi.fn() })
  expect(screen.getByText(/Other browsers get signed out and your devices are disconnected\. Passkeys are removed unless two-step sign-in is on\./)).toBeTruthy()
  await fillPasswords('fictional-reset-password', 'fictional-reset-password')
  expect(auth.confirmPasswordRecovery).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect(await screen.findByText('Other browsers were signed out, your devices were disconnected and your passkeys were removed.')).toBeTruthy()
  expect(auth.confirmPasswordRecovery).toHaveBeenCalledExactlyOnceWith('t'.repeat(40), 'fictional-reset-password')
})

test('says before an email change that passkeys may be removed', () => {
  window.history.replaceState({}, '', `/confirm-email-change#token=${'t'.repeat(40)}`)
  render(AccountFlowPage, { mode: 'confirm-email-change', onAuthenticated: vi.fn() })
  expect(screen.getByText(/Other browsers get signed out, and your passkeys may be removed/)).toBeTruthy()
})

test('a forgotten password is reset by username or by email, and the code route is offered', async () => {
  auth.requestPasswordRecovery.mockResolvedValue(undefined)
  render(AccountFlowPage, { mode: 'forgot-password', onAuthenticated: vi.fn() })
  expect((await screen.findByRole('link', { name: 'Use it instead' })).getAttribute('href')).toBe('/recover')
  await fireEvent.input(await screen.findByLabelText('Username or email'), { target: { value: ' Ada ' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send recovery link' }))
  expect(await screen.findByText('If the account has a verified email, a reset link is on its way.')).toBeTruthy()
  expect(auth.requestPasswordRecovery).toHaveBeenLastCalledWith({ username: 'ada' })
  cleanup()
  render(AccountFlowPage, { mode: 'forgot-password', onAuthenticated: vi.fn() })
  await fireEvent.input(await screen.findByLabelText('Username or email'), { target: { value: 'old@example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send recovery link' }))
  await screen.findByText('If the account has a verified email, a reset link is on its way.')
  expect(auth.requestPasswordRecovery).toHaveBeenLastCalledWith({ email: 'old@example.invalid' })
})

test('forgot password offers the saved code when email is disabled', async () => {
  auth.getRegistrationStatus.mockResolvedValue({ emailDeliveryAvailable: false })
  render(AccountFlowPage, { mode: 'forgot-password', onAuthenticated: vi.fn() })
  expect((await screen.findByRole('link', { name: 'Use your recovery code' })).getAttribute('href')).toBe('/recover')
  expect(screen.queryByRole('button', { name: 'Send recovery link' })).toBeNull()
  expect(auth.requestPasswordRecovery).not.toHaveBeenCalled()
})

const statement = { id: 'n-1', kind: 'statement-of-reasons', subject: 'Your Sesame account is suspended', body: 'Facts: <b>bulk mail</b> sent on 2026-12-01.', createdAt: '2026-12-13T10:00:00Z' }

test('a reset link of a suspended account shows the statement as plain text and stays on the form', async () => {
  window.history.replaceState({}, '', `/reset-password#token=${'t'.repeat(40)}`)
  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  const onAuthenticated = vi.fn()
  render(AccountFlowPage, { mode: 'reset-password', onAuthenticated })
  await fillPasswords('fictional-reset-password', 'fictional-reset-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))

  expect((await screen.findByRole('alert')).textContent).toContain(statement.subject)
  expect(screen.getByText(statement.body)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'contact support' })).toBeTruthy()
  expect(screen.queryByText('This Sesame account is suspended.')).toBeNull()
  expect(screen.getByRole('heading', { name: 'Choose a new password' })).toBeTruthy()
  expect(onAuthenticated).not.toHaveBeenCalled()

  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('That recovery link is invalid or expired.', { code: 'recovery_expired', status: 400 }))
  await fillPasswords('fictional-reset-password', 'fictional-reset-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('That recovery link is invalid or expired.')
  expect(screen.queryByText(statement.subject)).toBeNull()
})

test('a suspended account without a statement still says so', async () => {
  window.history.replaceState({}, '', `/reset-password#token=${'t'.repeat(40)}`)
  auth.confirmPasswordRecovery.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423 }))
  render(AccountFlowPage, { mode: 'reset-password', onAuthenticated: vi.fn() })
  await fillPasswords('fictional-reset-password', 'fictional-reset-password')
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('This Sesame account is suspended.')
})

test('a verification link of a suspended account shows the statement', async () => {
  auth.confirmEmailVerification.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  const onAuthenticated = vi.fn()
  render(AccountFlowPage, { mode: 'verify-email', onAuthenticated })
  await verify()
  expect(await screen.findByText(statement.subject)).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Email verified' })).toBeNull()
  expect(onAuthenticated).not.toHaveBeenCalled()
})

const resetPassword = 'fictional-reset-password'
const resetToken = 't'.repeat(40)

async function askForReset(code: string) {
  window.history.replaceState({}, '', `/reset-password#token=${resetToken}`)
  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('Needs one more step.', { code, status: 403 }))
  const onAuthenticated = vi.fn()
  render(AccountFlowPage, { mode: 'reset-password', onAuthenticated })
  await fillPasswords(resetPassword, resetPassword)
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  return onAuthenticated
}

test('a reset on an account with two-step sign-in asks for the code and keeps the typed password through a wrong one', async () => {
  const onAuthenticated = await askForReset('second_step_required')
  const field = await screen.findByLabelText('Code from your authenticator app')
  expect(onAuthenticated).not.toHaveBeenCalled()

  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('That code is wrong or was already used. Wait for the next one.', { code: 'wrong_code', status: 401 }))
  await fireEvent.input(field, { target: { value: '111111' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('That code is wrong')

  auth.confirmPasswordRecovery.mockResolvedValueOnce({ account, passkeysKept: true, twoStepTurnedOff: false, recoveryCode: '' })
  await fireEvent.input(screen.getByLabelText('Code from your authenticator app'), { target: { value: '222222' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect(await screen.findByText('Other browsers were signed out and your devices were disconnected.')).toBeTruthy()
  expect(auth.confirmPasswordRecovery).toHaveBeenLastCalledWith(resetToken, resetPassword, { code: '222222' })
  expect(onAuthenticated).toHaveBeenCalledExactlyOnceWith(account)
})

test('a reset on a passkey only account takes only the recovery code and shows the new one', async () => {
  await askForReset('recovery_code_required')
  const field = await screen.findByLabelText('Recovery code')
  expect(screen.queryByRole('button', { name: 'Use an authenticator code' })).toBeNull()
  expect(screen.getByText('Your passkeys are removed.')).toBeTruthy()
  auth.confirmPasswordRecovery.mockResolvedValueOnce({ account: { ...account, username: 'ada' }, passkeysKept: false, twoStepTurnedOff: true, recoveryCode: 'NEWAA-BBBBB-CCCCC-DDDDD-EEEEE' })
  await fireEvent.input(field, { target: { value: ' OLDAA-BBBBB-CCCCC-DDDDD-EEEEE ' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect(await screen.findByText('NEWAA-BBBBB-CCCCC-DDDDD-EEEEE')).toBeTruthy()
  expect(auth.confirmPasswordRecovery).toHaveBeenLastCalledWith(resetToken, resetPassword, { recoveryCode: 'OLDAA-BBBBB-CCCCC-DDDDD-EEEEE' })
})

test('a reset link that ends while the code is typed goes back and forgets the password', async () => {
  await askForReset('second_step_required')
  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('That recovery link is invalid or expired.', { code: 'recovery_expired', status: 400 }))
  await fireEvent.input(await screen.findByLabelText('Code from your authenticator app'), { target: { value: '333333' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect((await screen.findByLabelText('Confirm new password') as HTMLInputElement).value).toBe('')
  expect((screen.getAllByLabelText(/new password/i)[0] as HTMLInputElement).value).toBe('')
  expect((await screen.findByRole('alert')).textContent).toContain('That recovery link is invalid or expired.')
})

test('an email change on a protected account leads to a new sign-in instead of the account', async () => {
  window.history.replaceState({}, '', `/confirm-email-change#token=${resetToken}`)
  auth.confirmEmailChange.mockResolvedValue({ account: null, signInRequired: true })
  const onAuthenticated = vi.fn()
  render(AccountFlowPage, { mode: 'confirm-email-change', onAuthenticated })
  await fireEvent.click(screen.getByRole('button', { name: 'Update email' }))
  expect((await screen.findByRole('link', { name: 'Sign in' })).getAttribute('href')).toBe('/login')
  expect(screen.queryByRole('link', { name: 'Open account' })).toBeNull()
  expect(onAuthenticated).not.toHaveBeenCalled()
})

test('an account suspended before the reset code is sent shows the notice and how to appeal', async () => {
  await askForReset('second_step_required')
  auth.confirmPasswordRecovery.mockRejectedValueOnce(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  await fireEvent.input(await screen.findByLabelText('Code from your authenticator app'), { target: { value: '333333' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
  expect(await screen.findByText(statement.body)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'contact support' })).toBeTruthy()
  expect((screen.getByLabelText('Confirm new password') as HTMLInputElement).value).toBe('')
})
