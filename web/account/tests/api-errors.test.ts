import { expect, test } from 'vitest'
import { responseError, retryWaitWording } from '../src/lib/api'

function limited(retryAfter: string | null, status = 429) {
  const headers = new Headers({ 'Content-Type': 'application/json' })
  if (retryAfter !== null) headers.set('Retry-After', retryAfter)
  return new Response(JSON.stringify({ error: { code: 'too_many_attempts', message: 'Try again later.' } }), { status, headers })
}

test('the wait reads in seconds, minutes or hours and never rounds down', () => {
  expect(retryWaitWording(1)).toBe('Try again in 1 second.')
  expect(retryWaitWording(40)).toBe('Try again in 40 seconds.')
  expect(retryWaitWording(60)).toBe('Try again in 1 minute.')
  expect(retryWaitWording(61)).toBe('Try again in 2 minutes.')
  expect(retryWaitWording(720)).toBe('Try again in 12 minutes.')
  expect(retryWaitWording(3599)).toBe('Try again in 1 hour.')
  expect(retryWaitWording(7200)).toBe('Try again in 2 hours.')
  expect(retryWaitWording(0)).toBe('Try again in 1 second.')
})

test('every 429 with Retry-After says how long to wait', async () => {
  const seconds = await responseError(limited('40'))
  expect(seconds.code).toBe('too_many_attempts')
  expect(seconds.retryAfter).toBe(40)
  expect(seconds.message).toBe('Too many attempts. Try again in 40 seconds.')
  expect((await responseError(limited('720'))).message).toBe('Too many attempts. Try again in 12 minutes.')
})

test('a Retry-After date is turned into a wait', async () => {
  const later = new Date(Date.now() + 5 * 60_000).toUTCString()
  expect((await responseError(limited(later))).message).toMatch(/^Too many attempts\. Try again in [56] minutes\.$/)
})

test('a 429 without a usable Retry-After keeps the server message', async () => {
  expect((await responseError(limited(null))).message).toBe('Try again later.')
  expect((await responseError(limited('soon'))).message).toBe('Try again later.')
})

test('other statuses keep their message even with Retry-After', async () => {
  expect((await responseError(limited('2', 503))).message).toBe('Try again later.')
})

test('a wait longer than a day keeps the server message instead of a huge number', async () => {
  expect((await responseError(limited('86400'))).message).toBe('Too many attempts. Try again in 24 hours.')
  expect((await responseError(limited('86401'))).message).toBe('Try again later.')
  expect((await responseError(limited('100000000000'))).message).toBe('Try again later.')
})
