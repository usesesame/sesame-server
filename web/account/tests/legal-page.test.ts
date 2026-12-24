import { cleanup, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

const config = vi.hoisted(() => ({ siteOrigin: 'https://website.test.invalid', hostedBySesame: false, apiBaseURL: 'https://api.test.invalid' }))
vi.mock('../src/lib/runtime-config', () => config)

import LegalPage from '../src/pages/LegalPage.svelte'

beforeEach(() => { config.hostedBySesame = false })
afterEach(cleanup)

const pages = [
  { document: 'terms', path: '/terms', generic: /operated by the person or organization running this instance/ },
  { document: 'privacy', path: '/privacy', generic: /The operator running this instance controls that data/ },
  { document: 'security', path: '/security', generic: /Contact the operator through/ },
] as const

test.each(pages)('links the $document page to the website on the hosted service', ({ document, path, generic }) => {
  config.hostedBySesame = true
  const { container } = render(LegalPage, { document })
  expect(screen.getByRole('link').getAttribute('href')).toBe(`https://website.test.invalid${path}`)
  expect(screen.queryByText(generic)).toBeNull()
  expect(container.textContent).not.toMatch(/instance|Version/)
})

test.each(pages)('keeps the generic $document text on a self-hosted portal with a separate website', ({ document, generic }) => {
  const { container } = render(LegalPage, { document })
  expect(screen.getByText(generic)).toBeTruthy()
  expect(container.textContent).toMatch(/Version 2026-12-06/)
  expect(container.querySelector('a[href*="website.test.invalid"]')).toBeNull()
})
