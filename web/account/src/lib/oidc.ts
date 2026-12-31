import { ApiError, apiRequest, responseError } from './api'
import { isValidOIDCRequestId, parseSafeOAuthNext } from './oauth-next'
import { apiBaseURL } from './runtime-config'

export { isValidOIDCRequestId, parseSafeOAuthNext }

export interface OIDCAuthRequest {
  requestId: string
  clientId: string
  skipConfirm: boolean
  signInAgain: boolean
  redirectUri: string
  scopes: string[]
  expiresAt: string
}

export function formatOIDCClientName(clientId: string): string {
  if (clientId === 'sesame-mail') return 'Sesame Mail'
  return clientId
}

export function describeOIDCScope(scope: string): string {
  switch (scope) {
    case 'openid':
      return 'Verify your Sesame account identity'
    case 'email':
      return 'Read your verified Sesame account email address'
    case 'profile':
      return 'Read your Sesame username'
    case 'products':
      return 'Check your active Sesame plans'
    case 'offline_access':
      return 'Keep you signed in across sessions'
    default:
      return scope
  }
}

export function appAddress(request: OIDCAuthRequest): string {
  try {
    const { origin, protocol } = new URL(request.redirectUri)
    return protocol === 'https:' || protocol === 'http:' ? `${origin}/` : ''
  } catch {
    return ''
  }
}

export async function getOIDCRequest(requestId: string): Promise<OIDCAuthRequest> {
  if (!isValidOIDCRequestId(requestId)) {
    throw new ApiError('This sign-in request is invalid or expired.', { code: 'invalid_oidc_request', status: 400 })
  }
  const response = await apiRequest(`/v1/account/oidc/requests/${encodeURIComponent(requestId)}`, { method: 'GET' })
  if (!response.ok) throw await responseError(response)
  const body = (await response.json()) as Partial<OIDCAuthRequest>
  if (!isValidOIDCRequestId(body.requestId) || typeof body.clientId !== 'string' || !Array.isArray(body.scopes)) {
    throw new ApiError('The Sesame account service returned an invalid sign-in request.', { code: 'invalid_response', status: response.status })
  }
  return {
    requestId: body.requestId,
    clientId: body.clientId,
    skipConfirm: body.skipConfirm === true,
    signInAgain: body.signInAgain === true,
    redirectUri: typeof body.redirectUri === 'string' ? body.redirectUri : '',
    scopes: body.scopes.filter((item): item is string => typeof item === 'string'),
    expiresAt: typeof body.expiresAt === 'string' ? body.expiresAt : '',
  }
}

export async function approveOIDCRequest(requestId: string): Promise<string> {
  if (!isValidOIDCRequestId(requestId)) {
    throw new ApiError('This sign-in request is invalid or expired.', { code: 'invalid_oidc_request', status: 400 })
  }
  const response = await apiRequest('/v1/account/oidc/approve', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ requestId }),
  })
  if (!response.ok) throw await responseError(response)
  const body = (await response.json()) as { redirectUrl?: unknown }
  if (typeof body.redirectUrl !== 'string') {
    throw new ApiError('The Sesame account service returned an invalid redirect.', { code: 'invalid_response', status: response.status })
  }
  const expectedOrigin = new URL(apiBaseURL).origin
  let parsed: URL
  try {
    parsed = new URL(body.redirectUrl, expectedOrigin)
  } catch {
    throw new ApiError('The sign-in callback destination is not trusted.', { code: 'untrusted_redirect', status: 400 })
  }
  if (
    parsed.origin !== expectedOrigin ||
    parsed.pathname !== '/oauth/authorize/callback' ||
    parsed.username ||
    parsed.password ||
    parsed.hash
  ) {
    throw new ApiError('The sign-in callback destination is not trusted.', { code: 'untrusted_redirect', status: 400 })
  }
  return parsed.toString()
}
