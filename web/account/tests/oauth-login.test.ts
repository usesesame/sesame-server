import { afterEach, describe, expect, it, vi } from 'vitest'
import { describeOIDCScope, formatOIDCClientName, getOIDCRequest, isValidOIDCRequestId, parseSafeOAuthNext } from '../src/lib/oidc'

describe('OIDC account login helpers', () => {
  it('accepts only exact /oauth/login?id=<safe> next targets', () => {
    expect(parseSafeOAuthNext('/oauth/login?id=req_123-abc')).toBe('/oauth/login?id=req_123-abc')
    expect(parseSafeOAuthNext('https://evil.example/oauth/login?id=req_123')).toBeNull()
    expect(parseSafeOAuthNext('//evil.example/oauth/login?id=req_123')).toBeNull()
    expect(parseSafeOAuthNext('/oauth/login?id=req_123&extra=1')).toBeNull()
    expect(parseSafeOAuthNext('/oauth/login?id=../../admin')).toBeNull()
    expect(parseSafeOAuthNext('/oauth/login?id=req_123#frag')).toBeNull()
    expect(parseSafeOAuthNext('/account')).toBeNull()
    expect(parseSafeOAuthNext(null)).toBeNull()
  })

  it('validates request ids and formats Sesame Mail display names', () => {
    expect(isValidOIDCRequestId('abc_123-XYZ')).toBe(true)
    expect(isValidOIDCRequestId('')).toBe(false)
    expect(isValidOIDCRequestId('bad/id')).toBe(false)
    expect(formatOIDCClientName('sesame-mail')).toBe('Sesame Mail')
    expect(describeOIDCScope('openid')).toContain('identity')
    expect(describeOIDCScope('profile')).toBe('Read your Sesame username')
  })

  afterEach(() => { vi.unstubAllGlobals() })

  it.each([
    [true, true],
    [false, false],
    [undefined, false],
    ['true', false],
  ])('skips the confirm press only when the server says so: %s', async (skipConfirm, expected) => {
    const body = { requestId: 'req-1', clientId: 'sesame-mail', scopes: ['openid'], ...(skipConfirm === undefined ? {} : { skipConfirm }) }
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })))
    expect((await getOIDCRequest('req-1')).skipConfirm).toBe(expected)
  })
})
