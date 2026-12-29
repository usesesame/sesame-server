import type { AccountTab } from './next-step'

export type { AccountTab }

export type AccountDestination = { id: AccountTab; label: string; path: string }

export const ACCOUNT_TABS: readonly AccountDestination[] = [
  { id: 'overview', label: 'Overview', path: '/account' },
  { id: 'security', label: 'Security', path: '/account/security' },
  { id: 'devices', label: 'Devices', path: '/account/devices' },
  { id: 'billing', label: 'Sync plan', path: '/account/billing' },
]

const EARLIER_PATHS: Readonly<Record<string, AccountTab>> = {
  '/account/sessions': 'security',
  '/account/desktops': 'devices',
  '/account/notifications': 'overview',
  '/account/activity': 'security',
}

export function currentAddress(path: string, hash = ''): string | null {
  const route = normalizePath(path)
  if (route === '/account/sessions') return `${accountPath('security')}#sessions`
  if (EARLIER_PATHS[route]) return accountPath(EARLIER_PATHS[route])
  if ((route === '/' || route === '/account') && hash === '#security') return accountPath('security')
  return null
}

export function accountDestinations(billingAvailable: boolean): readonly AccountDestination[] {
  return billingAvailable ? ACCOUNT_TABS : ACCOUNT_TABS.filter((item) => item.id !== 'billing')
}

export function normalizePath(path: string): string {
  return path.replace(/\/+$/, '') || '/'
}

export function accountTabFromPath(path: string, hash = ''): AccountTab | null {
  const route = normalizePath(path)
  if (route === '/' || route === '/account') return hash === '#security' ? 'security' : 'overview'
  return ACCOUNT_TABS.find((item) => item.path === route)?.id ?? EARLIER_PATHS[route] ?? null
}

export function accountPath(tab: AccountTab): string {
  return ACCOUNT_TABS.find((item) => item.id === tab)?.path ?? '/account'
}

export function accountTabLabel(tab: AccountTab): string {
  return ACCOUNT_TABS.find((item) => item.id === tab)?.label ?? 'Overview'
}
