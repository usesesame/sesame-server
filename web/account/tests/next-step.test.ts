import { expect, test } from 'vitest'
import { attemptTime, nextStep, verificationEmailSentence, type NextStepInput } from '../src/lib/next-step'

const ready: NextStepInput = {
  email: 'tester@example.invalid',
  emailVerified: true,
  betaGranted: true,
  desktopLinkReady: true,
  connectedDesktops: 0,
}

test('an address that is not verified comes first and names where the link went', () => {
  const step = nextStep({ ...ready, emailVerified: false, connectedDesktops: 0 })
  expect(step?.id).toBe('verify-email')
  expect(step?.body).toContain('tester@example.invalid')
  expect(step?.action).toEqual({ kind: 'verify-email', label: 'Send verification email' })
})

test('a verified account with beta access and no desktop is pointed at connecting one', () => {
  const step = nextStep(ready)
  expect(step?.id).toBe('connect-desktop')
  expect(step?.action).toEqual({ kind: 'tab', tab: 'devices', label: 'Create a link code' })
  expect(step?.secondary).toEqual({ label: 'Download Sesame', path: '/releases' })
})

test('connecting is not offered while linking is turned off, and the reason is given instead', () => {
  const step = nextStep({ ...ready, desktopLinkReady: false })
  expect(step?.id).toBe('linking-unavailable')
  expect(step?.action).toBeUndefined()
  expect(step?.title).toMatch(/unavailable/i)
  expect(step?.body).toMatch(/ask support/i)
})

test('an account without beta access is told how to ask, not to connect', () => {
  const step = nextStep({ ...ready, betaGranted: false })
  expect(step?.id).toBe('request-access')
  expect(step?.action).toEqual({ kind: 'link', path: '/support/request', label: 'Ask for access' })
})

test('an account that already has a desktop has nothing left to do', () => {
  expect(nextStep({ ...ready, connectedDesktops: 1 })).toBeNull()
  expect(nextStep({ ...ready, connectedDesktops: 3 })).toBeNull()
})

test('an unverified address wins over every other step', () => {
  expect(nextStep({ ...ready, emailVerified: false, betaGranted: false, desktopLinkReady: false })?.id).toBe('verify-email')
})

const at = (iso: string) => `at ${iso.slice(11, 16)}`

test('each verification mail state reads as a plain sentence with the address', () => {
  const email = 'ada@example.test'
  expect(verificationEmailSentence(email, { state: 'sent', lastAttemptAt: '2026-11-21T14:02:00Z' }, at))
    .toBe('We sent the link to ada@example.test at 14:02. It can take a few minutes.')
  expect(verificationEmailSentence(email, { state: 'waiting' }, at))
    .toBe('We are sending the link to ada@example.test now. It can take a few minutes.')
  expect(verificationEmailSentence(email, { state: 'delayed', lastAttemptAt: '2026-11-21T14:05:00Z' }, at))
    .toBe('Sending the link to ada@example.test did not work at 14:05, and we will try again on our own. You can also send a new one.')
  expect(verificationEmailSentence(email, { state: 'failed', lastAttemptAt: '2026-11-21T14:05:00Z' }, at))
    .toBe('We could not deliver the link to ada@example.test. Check the address is right, then send it again.')
  expect(verificationEmailSentence(email, { state: 'none' }, at))
    .toBe('No link has been sent to ada@example.test yet. Send one to verify your email.')
})

test('a state the portal could not read falls back to the general instruction', () => {
  expect(verificationEmailSentence('ada@example.test', undefined))
    .toBe('Open the link we sent to ada@example.test to unlock linking a desktop. It may take a few minutes to arrive.')
})

test('the verify step uses the state sentence and keeps one action', () => {
  const step = nextStep({ ...ready, email: 'ada@example.test', emailVerified: false, verificationEmail: { state: 'failed' } })
  expect(step?.body).toBe('We could not deliver the link to ada@example.test. Check the address is right, then send it again.')
  expect(step?.action).toEqual({ kind: 'verify-email', label: 'Send verification email' })
  expect(step?.secondary).toBeUndefined()
})

test('the attempt time names the day only when it was not today', () => {
  const now = new Date('2026-11-21T18:00:00Z')
  const options = { locale: 'en-GB', timeZone: 'UTC' }
  expect(attemptTime('2026-11-21T14:02:00Z', now, options)).toBe('at 14:02')
  expect(attemptTime('2026-11-20T09:30:00Z', now, options)).toBe('on 20 Nov at 09:30')
})
