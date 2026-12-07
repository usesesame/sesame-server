export type MailLink = { url: string; hasMailbox: boolean }

export function safeMailLink(raw: unknown): MailLink | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const record = raw as Record<string, unknown>
  if (typeof record.url !== 'string' || typeof record.hasMailbox !== 'boolean') return null
  let url: URL
  try {
    url = new URL(record.url)
  } catch {
    return null
  }
  const loopback = url.protocol === 'http:' && (url.hostname === 'localhost' || url.hostname === '127.0.0.1' || url.hostname === '[::1]')
  if ((url.protocol !== 'https:' && !loopback) || url.username || url.password || url.search || url.hash || url.pathname !== '/') return null
  return { url: `${url.origin}/`, hasMailbox: record.hasMailbox }
}
