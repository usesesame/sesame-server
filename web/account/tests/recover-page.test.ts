import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

const auth = vi.hoisted(() => ({ getRegistrationStatus: vi.fn(), recoverWithCode: vi.fn() }))
vi.mock('../src/lib/auth', () => auth)
vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: '' }))

import RecoverPage from '../src/pages/RecoverPage.svelte'
import { ApiError } from '../src/lib/api'

const replacement = 'ZZZZZ-YYYYY-XXXXX-WWWWW-VVVVV'
const recovered = { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: false }
let assign: ReturnType<typeof vi.fn>

beforeEach(() => {
  auth.getRegistrationStatus.mockReset().mockResolvedValue({ emailDeliveryAvailable: false })
  assign = vi.fn()
  vi.stubGlobal('location', { assign, search: '', pathname: '/recover', hash: '', origin: 'http://localhost', href: 'http://localhost/recover' })
})

afterEach(() => {
  cleanup()
  auth.recoverWithCode.mockReset()
  vi.unstubAllGlobals()
})

async function fill(username: string, code: string, password: string, confirm = password) {
  await fireEvent.input(screen.getByLabelText('Username'), { target: { value: username } })
  await fireEvent.input(screen.getByLabelText('Recovery code'), { target: { value: code } })
  await fireEvent.input(screen.getAllByLabelText(/new password/i)[0], { target: { value: password } })
  await fireEvent.input(screen.getByLabelText('Confirm new password'), { target: { value: confirm } })
  await fireEvent.click(screen.getByRole('button', { name: 'Set password' }))
}

test('a recovery code sets a new password and shows the replacement code once', async () => {
  auth.recoverWithCode.mockResolvedValue({ account: recovered, recoveryCode: replacement })
  const onAuthenticated = vi.fn()
  render(RecoverPage, { onAuthenticated })
  expect(screen.getByText('Other browsers get signed out and your devices are disconnected. Passkeys and two-step sign-in are removed.')).toBeTruthy()
  expect(auth.recoverWithCode).not.toHaveBeenCalled()
  await fill(' Ada ', ' abcde-fghjk-mnpqr-stvwx-yz012 ', 'a long new password')
  expect(await screen.findByRole('heading', { name: 'Your new recovery code' })).toBeTruthy()
  expect(auth.recoverWithCode).toHaveBeenCalledWith('ada', 'abcde-fghjk-mnpqr-stvwx-yz012', 'a long new password')
  expect(onAuthenticated).toHaveBeenCalledWith(recovered)
  expect(screen.getByText('Your old code no longer works.')).toBeTruthy()
  expect(screen.getByText('XXXXX')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Open account' }))
  expect(assign).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('checkbox', { name: 'I saved my recovery code' }))
  await fireEvent.click(screen.getByRole('button', { name: 'Open account' }))
  expect(assign).toHaveBeenCalledWith('/account')
})

test('a common password keeps the recovery code, so only the password has to be typed again', async () => {
  auth.recoverWithCode.mockRejectedValue(new ApiError('That password is easy to guess.', { code: 'common_password', status: 400 }))
  render(RecoverPage, { onAuthenticated: vi.fn() })
  await fill('ada', 'abcde-fghjk-mnpqr-stvwx-yz012', 'password1234')
  expect((await screen.findByRole('alert')).textContent).toContain('That password is easy to guess.')
  expect((screen.getByLabelText('Recovery code') as HTMLInputElement).value).toBe('abcde-fghjk-mnpqr-stvwx-yz012')
  expect((screen.getAllByLabelText(/new password/i)[0] as HTMLInputElement).value).toBe('')
})

test('a wrong code shows the server message and clears the code and passwords', async () => {
  auth.recoverWithCode.mockRejectedValue(new ApiError('The username or recovery code is incorrect.', { code: 'invalid_recovery_code', status: 401 }))
  render(RecoverPage, { onAuthenticated: vi.fn() })
  await fill('ada', 'WRONG-WRONG-WRONG-WRONG-WRONG', 'a long new password')
  expect((await screen.findByRole('alert')).textContent).toContain('The username or recovery code is incorrect.')
  expect((screen.getByLabelText('Recovery code') as HTMLInputElement).value).toBe('')
  expect((screen.getAllByLabelText(/new password/i)[0] as HTMLInputElement).value).toBe('')
})

test('a suspended account sees its statement and no new code', async () => {
  const statement = { id: 'n-1', kind: 'statement-of-reasons', subject: 'Account suspended', body: 'The reason.', createdAt: '2026-12-13T10:00:00Z' }
  auth.recoverWithCode.mockRejectedValue(new ApiError('This Sesame account is suspended.', { code: 'account_suspended', status: 423, statement }))
  const onAuthenticated = vi.fn()
  render(RecoverPage, { onAuthenticated })
  await fill('ada', 'ABCDE-FGHJK-MNPQR-STVWX-YZ012', 'a long new password')
  expect(await screen.findByText('This account is suspended')).toBeTruthy()
  expect(screen.getByText('Account suspended')).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Your new recovery code' })).toBeNull()
  expect(onAuthenticated).not.toHaveBeenCalled()
})

test('the form checks its own fields before anything is sent', async () => {
  render(RecoverPage, { onAuthenticated: vi.fn() })
  await fill('a', 'ABCDE-FGHJK-MNPQR-STVWX-YZ012', 'a long new password')
  expect(screen.getByRole('alert').textContent).toContain('Enter the username of your account.')
  await fill('ada', '', 'a long new password')
  expect(screen.getByRole('alert').textContent).toContain('Enter your recovery code.')
  await fill('ada', 'ABCDE-FGHJK-MNPQR-STVWX-YZ012', 'short')
  expect(screen.getByRole('alert').textContent).toContain('at least 12 characters')
  await fill('ada', 'ABCDE-FGHJK-MNPQR-STVWX-YZ012', 'a long new password', 'a different password')
  expect(screen.getByRole('alert').textContent).toContain('do not match')
  expect(auth.recoverWithCode).not.toHaveBeenCalled()
})

test.each([true, false])('the email reset link follows delivery availability %s', async (emailDeliveryAvailable) => {
  auth.getRegistrationStatus.mockResolvedValue({ emailDeliveryAvailable })
  render(RecoverPage, { onAuthenticated: vi.fn() })
  await vi.waitFor(() => {
    expect(auth.getRegistrationStatus).toHaveBeenCalled()
    expect(Boolean(screen.queryByRole('link', { name: 'Reset by email' }))).toBe(emailDeliveryAvailable)
  })
})
