import { afterEach, beforeEach, expect, test, vi } from 'vitest'

beforeEach(() => vi.resetModules())
afterEach(() => vi.unstubAllEnvs())

test.each([
  { value: undefined, hosted: false },
  { value: '', hosted: false },
  { value: 'false', hosted: false },
  { value: 'TRUE', hosted: false },
  { value: 'true', hosted: true },
])('treats VITE_SESAME_HOSTED=$value as hosted: $hosted', async ({ value, hosted }) => {
  vi.stubEnv('VITE_SESAME_HOSTED', value)
  const { hostedBySesame } = await import('../src/lib/runtime-config')
  expect(hostedBySesame).toBe(hosted)
})
