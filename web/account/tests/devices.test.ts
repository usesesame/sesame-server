import { expect, test } from 'vitest'
import { browserKind, deviceKind, endsSoon, kindOfDevice, newerVersion, platformName } from '../src/lib/devices'
import { sentenceCase, when, whenLastSeen } from '../src/lib/when'

const options = { now: new Date('2026-12-29T12:00:00Z'), locale: 'en-GB', timeZone: 'UTC' }

test('dates read as today, yesterday or a short date, and keep the year only when it differs', () => {
  expect(when('2026-12-29T09:05:00Z', options)).toBe('today at 09:05')
  expect(when('2026-12-28T23:59:00Z', options)).toBe('yesterday at 23:59')
  expect(when('2026-12-27T10:00:00Z', options)).toBe('27 Dec')
  expect(when('2026-12-27T10:00:00Z', { ...options, withTime: true })).toBe('27 Dec at 10:00')
  expect(when('2027-01-04T10:00:00Z', options)).toBe('4 Jan 2027')
  expect(when('2025-12-29T10:00:00Z', options)).toBe('29 Dec 2025')
})

test('a day is the reader’s day, not the server’s', () => {
  expect(when('2026-12-28T22:30:00Z', { ...options, timeZone: 'Europe/Vilnius' })).toBe('today at 00:30')
})

test('a last use shows the day the server kept, in every time zone and without a time', () => {
  for (const timeZone of ['America/Los_Angeles', 'UTC', 'Pacific/Auckland']) {
    expect(whenLastSeen('2026-12-29T00:00:00Z', { ...options, timeZone })).toBe('today')
    expect(whenLastSeen('2026-12-28T00:00:00Z', { ...options, timeZone })).toBe('yesterday')
    expect(whenLastSeen('2026-12-27T00:00:00Z', { ...options, timeZone })).toBe('27 Dec')
  }
  expect(whenLastSeen('', options)).toBe('at an unknown time')
})

test('a date that cannot be read never shows as a real one', () => {
  for (const value of [undefined, '', 'soon']) expect(when(value, options)).toBe('at an unknown time')
  expect(sentenceCase('today at 09:05')).toBe('Today at 09:05')
})

test('phones and computers are told apart by platform first and by name when the device has not reported', () => {
  expect(kindOfDevice({ platform: 'android', deviceName: 'River' })).toBe('phone')
  expect(kindOfDevice({ platform: 'linux', deviceName: 'Phone booth' })).toBe('computer')
  expect(kindOfDevice({ platform: '', deviceName: 'Android phone' })).toBe('phone')
  expect(deviceKind('Safari on iPhone')).toBe('phone')
  expect(deviceKind('Firefox on Linux')).toBe('computer')
  expect(platformName('darwin')).toBe('macOS')
  expect(platformName('haiku')).toBe('haiku')
})

test('an update is offered only to a computer that reports an older release', () => {
  const computer = { platform: 'windows' }
  expect(newerVersion({ ...computer, appVersion: '0.9.0' }, '0.9.1')).toBe('0.9.1')
  expect(newerVersion({ ...computer, appVersion: '0.10.0' }, '0.9.1')).toBeNull()
  expect(newerVersion({ ...computer, appVersion: '0.9.1' }, '0.9.1')).toBeNull()
  for (const appVersion of [undefined, '', '0.9.0-beta.1', 'dev']) expect(newerVersion({ ...computer, appVersion }, '0.9.1')).toBeNull()
  for (const latest of [undefined, '', 'latest']) expect(newerVersion({ ...computer, appVersion: '0.9.0' }, latest)).toBeNull()
  expect(newerVersion({ platform: 'android', appVersion: '0.3.0' }, '0.9.1')).toBeNull()
  for (const platform of ['darwin', 'macos', 'haiku', '', undefined]) expect(newerVersion({ platform, appVersion: '0.9.0' }, '0.9.1')).toBeNull()
  expect(newerVersion({ platform: 'Linux', appVersion: '0.9.0' }, '0.9.1')).toBe('0.9.1')
})

test('a browser is a phone only when its name says so', () => {
  for (const label of ['Safari on iPhone', 'Safari on iPad', 'Chrome on Android']) expect(browserKind(label)).toBe('phone')
  for (const label of ['Chrome on Linux', 'Safari on macOS', 'Firefox on Windows', 'Browser', undefined]) expect(browserKind(label)).toBe('browser')
})

test('a connection counts as ending within its last 14 days, not once they are over', () => {
  const now = Date.parse('2026-12-29T12:00:00Z')
  expect(endsSoon({ expiresAt: '2027-01-12T11:59:00Z' }, now)).toBe(true)
  expect(endsSoon({ expiresAt: '2027-01-12T12:01:00Z' }, now)).toBe(false)
  for (const expiresAt of ['2026-12-29T12:00:00Z', '2026-12-27T12:00:00Z', 'never']) expect(endsSoon({ expiresAt }, now)).toBe(false)
})
