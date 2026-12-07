const SAFE_OIDC_REQUEST_ID = /^[A-Za-z0-9_-]{1,256}$/

export function isValidOIDCRequestId(value: string | null | undefined): value is string {
  return typeof value === 'string' && SAFE_OIDC_REQUEST_ID.test(value)
}

export function parseSafeOAuthNext(raw: string | null | undefined): string | null {
  if (!raw) return null
  if (!raw.startsWith('/oauth/login?')) return null
  try {
    const parsed = new URL(raw, 'https://account.invalid')
    if (parsed.origin !== 'https://account.invalid' || parsed.pathname !== '/oauth/login' || parsed.hash) {
      return null
    }
    const entries = [...parsed.searchParams.entries()]
    if (entries.length !== 1 || entries[0][0] !== 'id' || !isValidOIDCRequestId(entries[0][1])) {
      return null
    }
    return `/oauth/login?id=${encodeURIComponent(entries[0][1])}`
  } catch {
    return null
  }
}
