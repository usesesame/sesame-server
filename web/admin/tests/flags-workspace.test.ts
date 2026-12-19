import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminAccount, Flag } from '../src/lib/types'

const api = vi.hoisted(() => ({ request: vi.fn(), mutate: vi.fn() }))

vi.mock('../src/lib/api', () => {
  class APIError extends Error {
    constructor(message: string, public status: number, public code = '') { super(message) }
  }
  return { APIError, apiURL: 'https://api.test.invalid', request: api.request, mutate: api.mutate, onStepUpRequired: vi.fn() }
})

import App from '../src/App.svelte'

function admin(overrides: Partial<AdminAccount> = {}): AdminAccount {
  return {
    id: 'ops',
    email: 'ops@example.invalid',
    role: 'super',
    mfaVerified: true,
    suspended: false,
    createdAt: '2026-01-01T00:00:00Z',
    permissions: ['flags:manage'],
    ...overrides,
  }
}

function flags(): Flag[] {
  return [
    { key: 'registration_mode', value: 'invite', updatedAt: '2026-08-31T10:00:00Z' },
    { key: 'beta_downloads', value: 'false', updatedAt: '2026-08-31T10:00:00Z' },
  ]
}

function mockApp(routes: (path: string) => unknown, overrides: Partial<AdminAccount> = {}) {
  api.request.mockImplementation(async (path: string) => {
    if (path === '/v1/admin/auth/me') return { admin: admin(overrides) }
    if (path === '/v1/admin/overview') return { overview: {} }
    return routes(path)
  })
}

afterEach(() => {
  cleanup()
  api.request.mockReset()
  api.mutate.mockReset()
})

test('loads runtime feature flags with their current values', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  expect(await screen.findByText('Registration')).toBeTruthy()
  expect(screen.getByText('Decides who can create a website account.')).toBeTruthy()
  expect(api.request).toHaveBeenCalledWith('/v1/admin/flags')
  expect(screen.getByText('Beta downloads')).toBeTruthy()
  expect((screen.getByDisplayValue('Invitation only') as HTMLSelectElement).value).toBe('invite')
  expect((screen.getByDisplayValue('Off') as HTMLSelectElement).value).toBe('false')
})

test('stages a registration change and sends it only after confirmation', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {})
  api.mutate.mockResolvedValue({})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  await fireEvent.change(await screen.findByDisplayValue('Invitation only'), { target: { value: 'public' } })
  expect(api.mutate).not.toHaveBeenCalled()
  expect(screen.getByText('Change registration from Invitation only to Public? Anyone can create a website account. The change applies at once and is written to the audit log.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Apply change' }))
  expect(api.mutate).toHaveBeenCalledTimes(1)
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/flags/registration_mode', 'PATCH', { value: 'public' })
  expect(await screen.findByText('Feature flag updated live.')).toBeTruthy()
  expect(api.request).toHaveBeenCalledTimes(4)
})

test('cancelling a staged registration change sends nothing and restores the value', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  const select = await screen.findByDisplayValue('Invitation only') as HTMLSelectElement
  await fireEvent.change(select, { target: { value: 'closed' } })
  expect(screen.getByText(/No one can create a website account\./)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('button', { name: 'Apply change' })).toBeNull()
  expect(select.value).toBe('invite')
  expect(api.mutate).not.toHaveBeenCalled()
})

test('restores the registration value when the confirmed change fails', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {})
  api.mutate.mockRejectedValue(new Error('The change was refused.'))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  const select = await screen.findByDisplayValue('Invitation only') as HTMLSelectElement
  await fireEvent.change(select, { target: { value: 'public' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Apply change' }))
  expect(await screen.findByText('The change was refused.')).toBeTruthy()
  expect(select.value).toBe('invite')
  expect(screen.queryByRole('button', { name: 'Apply change' })).toBeNull()
})

test('toggles a boolean flag', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {}, { role: 'ops', permissions: [] })
  api.mutate.mockResolvedValue({})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  await fireEvent.change(await screen.findByDisplayValue('Off'), { target: { value: 'true' } })
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/flags/beta_downloads', 'PATCH', { value: 'true' })
})

test('readonly staff cannot change flags', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {}, { role: 'readonly', permissions: [] })
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  expect((await screen.findByDisplayValue('Invitation only') as HTMLSelectElement).disabled).toBe(true)
  expect((screen.getByDisplayValue('Off') as HTMLSelectElement).disabled).toBe(true)
})

test('locks a flag while its update is pending and restores it after a failure', async () => {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: flags() } : {})
  let reject: (reason: Error) => void = () => {}
  api.mutate.mockReturnValue(new Promise((_, fail) => { reject = fail }))
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  const select = await screen.findByDisplayValue('Off') as HTMLSelectElement
  await fireEvent.change(select, { target: { value: 'true' } })
  expect(select.disabled).toBe(true)
  reject(new Error('The change was refused.'))
  expect(await screen.findByText('The change was refused.')).toBeTruthy()
  expect(select.disabled).toBe(false)
  expect(select.value).toBe('false')
})

async function openMailRegistration(read: () => Flag) {
  mockApp((path) => path === '/v1/admin/flags' ? { flags: [read()], mailTestRegistration: true } : {})
  render(App)
  await fireEvent.click(await screen.findByRole('button', { name: 'Feature flags' }))
  expect(await screen.findByText('Mail test registration')).toBeTruthy()
  expect(screen.queryByRole('option', { name: 'Public' })).toBeNull()
  return screen.getByLabelText('Mail test registration setting') as HTMLSelectElement
}

test('Mail test confirms the pause with the current revision and allows invitation-only resumption', async () => {
  const flag = flags()[0]
  const select = await openMailRegistration(() => flag)
  await fireEvent.change(select, { target: { value: 'closed' } })
  expect(screen.getByText(/Pause registration on Mail test/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(select.value).toBe('invite')
  expect(api.mutate).not.toHaveBeenCalled()
  api.mutate.mockImplementation(async () => { flag.value = 'closed' })
  await fireEvent.change(select, { target: { value: 'closed' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Pause registration' }))
  expect(api.mutate).toHaveBeenCalledWith('/v1/admin/flags/registration_mode', 'PATCH', { value: 'closed', mailTestUpdatedAt: flag.updatedAt })
  expect(await screen.findByText('Mail test registration is paused.')).toBeTruthy()
  await fireEvent.change(screen.getByLabelText('Mail test registration setting'), { target: { value: 'invite' } })
  expect(screen.getByText(/Resume registration on Mail test/)).toBeTruthy()
  api.mutate.mockImplementation(async () => { flag.value = 'invite' })
  await fireEvent.click(screen.getByRole('button', { name: 'Resume by invitation' }))
  expect(await screen.findByText('Mail test registration is by invitation only.')).toBeTruthy()
})

test('Mail test reads back the current setting after a lost response and avoids a false success', async () => {
  let flag = flags()[0]
  const select = await openMailRegistration(() => flag)
  api.mutate.mockImplementation(async () => {
    flag = { ...flag, value: 'closed' }
    throw new Error('lost response')
  })
  await fireEvent.change(select, { target: { value: 'closed' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Pause registration' }))
  expect(await screen.findByText(/could not confirm/)).toBeTruthy()
  expect((screen.getByLabelText('Mail test registration setting') as HTMLSelectElement).value).toBe('closed')
  expect(screen.queryByText('Mail test registration is paused.')).toBeNull()
})

test('Mail test does not report a changed flag if the readback disagrees', async () => {
  const select = await openMailRegistration(() => flags()[0])
  api.mutate.mockResolvedValue(undefined)
  await fireEvent.change(select, { target: { value: 'closed' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Pause registration' }))
  expect(await screen.findByText(/could not confirm/)).toBeTruthy()
  expect(screen.queryByText('Mail test registration is paused.')).toBeNull()
})

test('Mail test explains why a pause triggers a registration alert', async () => {
  const select = await openMailRegistration(() => ({ ...flags()[0], value: 'closed' }))
  expect(select.value).toBe('closed')
  expect(screen.getByText(/Monitoring flags this pause/)).toBeTruthy()
})

test('returning to Paused clears a staged change when Mail test has a legacy public setting', async () => {
  const select = await openMailRegistration(() => ({ ...flags()[0], value: 'public' }))
  expect(select.value).toBe('closed')
  await fireEvent.change(select, { target: { value: 'invite' } })
  expect(screen.getByText(/Resume registration on Mail test/)).toBeTruthy()
  await fireEvent.change(select, { target: { value: 'closed' } })
  expect(screen.queryByRole('button', { name: 'Pause registration' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Resume by invitation' })).toBeNull()
  expect(api.mutate).not.toHaveBeenCalled()
})
