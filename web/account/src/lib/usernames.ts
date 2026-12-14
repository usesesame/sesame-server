export const USERNAME_MIN = 2
export const USERNAME_MAX = 64

export type SignInName = { username: string } | { email: string }

export function normalizeUsername(value: string): string {
  return value.trim().toLowerCase()
}

export function usernameProblem(value: string): string {
  const name = normalizeUsername(value)
  if (!name) return 'Enter a username.'
  if (name.length < USERNAME_MIN || name.length > USERNAME_MAX) return `Use ${USERNAME_MIN} to ${USERNAME_MAX} characters.`
  if (!/^[a-z0-9._-]+$/.test(name)) return 'Use letters, digits, dots, dashes or underscores.'
  if (!/^[a-z0-9]/.test(name) || !/[a-z0-9]$/.test(name)) return 'Start and end with a letter or digit.'
  if (name.includes('..')) return 'Use one dot at a time.'
  return ''
}

export function signInName(value: string): SignInName {
  const trimmed = value.trim()
  return trimmed.includes('@') ? { email: trimmed } : { username: normalizeUsername(trimmed) }
}

export function accountLabel(account: { username?: string; email?: string } | null | undefined): string {
  return account?.username || account?.email || ''
}
