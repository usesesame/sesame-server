import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { LEGAL_UPDATED, LEGAL_VERSION } from '../src/lib/legal'

function serverVersion(name: string) {
  const source = readFileSync(resolve(process.cwd(), '../../internal/httpapi/auth_routes.go'), 'utf8')
  return source.match(new RegExp(`${name}\\s*=\\s*"([^"]+)"`))?.[1]
}

test('the portal sends the policy version the server records', () => {
  expect(serverVersion('termsVersion')).toBe(LEGAL_VERSION)
  expect(serverVersion('privacyVersion')).toBe(LEGAL_VERSION)
})

test('the updated date matches the policy version', () => {
  const published = new Date(`${LEGAL_VERSION}T00:00:00Z`)
  expect(LEGAL_UPDATED).toBe(published.toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' }))
})
