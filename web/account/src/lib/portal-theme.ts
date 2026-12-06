export type PortalTheme = 'system' | 'light' | 'dark'

export const PORTAL_THEME_KEY = 'sesame-account.theme'
const THEMES: readonly PortalTheme[] = ['system', 'light', 'dark']

export function loadPortalTheme(): PortalTheme {
  try {
    const stored = window.localStorage.getItem(PORTAL_THEME_KEY)
    return THEMES.includes(stored as PortalTheme) ? (stored as PortalTheme) : 'system'
  } catch {
    return 'system'
  }
}

export function applyPortalTheme(theme: PortalTheme): void {
  if (theme === 'system') document.documentElement.removeAttribute('data-theme')
  else document.documentElement.setAttribute('data-theme', theme)
}

export function savePortalTheme(theme: PortalTheme): void {
  applyPortalTheme(theme)
  try {
    if (theme === 'system') window.localStorage.removeItem(PORTAL_THEME_KEY)
    else window.localStorage.setItem(PORTAL_THEME_KEY, theme)
  } catch {
    return
  }
}
