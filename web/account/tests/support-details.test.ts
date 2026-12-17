import { afterEach, expect, test, vi } from 'vitest'
import { desktopVersions } from '../src/lib/support-details'

afterEach(() => vi.unstubAllGlobals())

test('desktop version choices use available releases and remove duplicates across platforms', async () => {
  const fetch = vi.fn(async (url: string) => {
    if (url.endsWith('platform=windows')) return Response.json({ available: true, platform: 'windows', version: '2.1.0' })
    if (url.endsWith('platform=linux')) return Response.json({ available: false, platform: 'linux', version: '2.2.0' })
    if (url.endsWith('/v1/account/downloads')) return Response.json({ releases: [
      { version: '2.1.0' }, { version: '2.0.0-beta.3' }, { version: 'invalid' }, { version: 1 }, { version: '1.0.0' },
    ] })
    throw new Error('Unexpected request')
  })
  vi.stubGlobal('fetch', fetch)
  expect(await desktopVersions(true)).toEqual(['2.1.0', '2.0.0-beta.3', '1.0.0'])
  expect(fetch).toHaveBeenCalledTimes(3)
})

test('guests use only public releases and a broken feed does not hide a working one', async () => {
  const fetch = vi.fn(async (url: string) => {
    if (url.endsWith('platform=linux')) return Response.json({ available: true, platform: 'linux', version: '1.2.3' })
    return new Response('unavailable')
  })
  vi.stubGlobal('fetch', fetch)
  expect(await desktopVersions(false)).toEqual(['1.2.3'])
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(fetch.mock.calls.every(([url]) => url.includes('/v1/releases/latest?platform='))).toBe(true)
})

test('unavailable and mismatched releases offer no invented version', async () => {
  vi.stubGlobal('fetch', async (url: string) => {
    if (url.endsWith('platform=windows')) return Response.json({ available: true, platform: 'linux', version: '1.0.0' })
    throw new Error('Offline')
  })
  expect(await desktopVersions(true)).toEqual([])
})
