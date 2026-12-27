import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte'
import { afterEach, expect, test, vi } from 'vitest'
import App from '../src/App.svelte'
import type { Role } from '../src/lib/types'
import { FakeAdminServer, openSection } from './fakeAdminServer'

const requests: Record<string, string[]> = {
  Overview: ['/v1/admin/overview'],
  Support: ['/v1/admin/support?size=100&page=1', '/v1/admin/support/assignees', '/v1/admin/saved-replies'],
  Users: [],
  'Feature flags': ['/v1/admin/flags'],
  Releases: ['/v1/admin/releases', '/v1/admin/extension-publications'],
  'Product plans': ['/v1/admin/plans'],
  Administrators: ['/v1/admin/admins'],
  'Audit log': ['/v1/admin/audit/me?size=100'],
  System: ['/v1/admin/system/config', '/v1/admin/system/health'],
}
const wholeAudit = ['/v1/admin/audit?size=100']
const withHealth = ['/v1/admin/overview', '/v1/admin/system/health']

const roles: [Role, string[], Record<string, string[]>][] = [
  ['super', ['Overview', 'Support', 'Users', 'Feature flags', 'Releases', 'Product plans', 'Administrators', 'Audit log', 'System'], { Overview: withHealth, 'Audit log': wholeAudit }],
  ['support', ['Overview', 'Support', 'Users', 'Audit log'], {}],
  ['ops', ['Overview', 'Feature flags', 'Releases', 'Audit log', 'System'], { Overview: withHealth }],
  ['billing', ['Overview', 'Users', 'Product plans', 'Audit log'], {}],
  ['readonly', ['Overview', 'Support', 'Users', 'Feature flags', 'Releases', 'Product plans', 'Administrators', 'Audit log', 'System'], { Overview: withHealth, 'Audit log': wholeAudit }],
]

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const settled = () => new Promise((resolve) => setTimeout(resolve, 5))

test.each(roles)('%s sees only its own pages, and each page asks only for what that role may read', async (role, pages, own) => {
  const server = new FakeAdminServer(role)
  render(App)
  const menu = within(await screen.findByRole('navigation', { name: 'Admin sections' }))
  expect(menu.getAllByRole('button').map((button) => button.textContent?.trim())).toEqual(pages)
  for (const page of [...pages.slice(1), 'Overview']) {
    await settled()
    server.forget()
    await openSection(page)
    const expected = [...(own[page] ?? requests[page])].sort()
    await waitFor(() => expect(server.reads().sort()).toEqual(expected))
    await settled()
    expect(server.reads().sort()).toEqual(expected)
    expect(screen.getByRole('heading', { level: 1, name: page })).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  }
})

test.each(roles)('%s gets no release or plan page on a server without the project profile', async (role, pages) => {
  const server = new FakeAdminServer(role)
  server.profile = 'operator'
  render(App)
  const menu = within(await screen.findByRole('navigation', { name: 'Admin sections' }))
  expect(menu.getAllByRole('button').map((button) => button.textContent?.trim())).toEqual(pages.filter((page) => page !== 'Releases' && page !== 'Product plans'))
})
