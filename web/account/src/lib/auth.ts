import { API_ROUTES, ApiError, apiRequest, readSession, responseError, type AccountStatement } from './api'
import type { SignInName } from './usernames'
import { apiBaseURL } from './runtime-config'
import { clearSupportDraft } from './support-help'
import { proveWork } from './workproof'

export interface Account {
  id: string
  username?: string
  email?: string
  emailVerified: boolean
  ready: boolean
  betaAccess: boolean
}

export type NewRecoveryCode = { account: Account; recoveryCode: string }
export type NewAccount = NewRecoveryCode & { recoveryEmailSent: boolean }
export type AccountNotice = AccountStatement

export type RegistrationStatus = {
  mode: 'closed' | 'invite' | 'public'
  enabled: boolean
  requiresInvite: boolean
  emailDeliveryAvailable?: boolean
}

export type LegalAcceptance = {
  termsAccepted: boolean
  termsVersion: string
  privacyAcknowledged: boolean
  privacyVersion: string
}

export type DesktopLink = {
  state: 'none' | 'pending' | 'connected' | 'expired'
  linkId?: string
  code?: string
  expiresAt?: string
  deviceId?: string
}

export type DesktopDevice = {
  deviceId: string
  deviceName: string
  connectedAt: string
  expiresAt: string
  appVersion?: string
  platform?: string
  architecture?: string
  updateChannel?: string
  lastSeenAt: string
  protocolVersion: number
  browserHelperCapable: boolean
  browserHelperLastObservedAt?: string
}

export type SyncVaultStatus = {
  available: boolean
  hasVault: boolean
  approvedDevices: number
  updatedAt?: string
}

export type AccountSession = {
  id: string
  label: string
  createdAt: string
  lastSeenAt: string
  authenticatedAt: string
  expiresAt: string
  current: boolean
}

export type AccountAccess = {
  betaAccess: boolean
  emailVerified: boolean
  downloadsAllowed: boolean
  licences: Array<{ id: string; product: string; status: string; issuedAt: string; expiresAt?: string; graceEndsAt?: string }>
}

export type AccountDownload = {
	id: string
	version: string
	platform: string
  sha256: string
  updaterVerified: boolean
  distributionClass: 'lab' | 'early_access' | 'production'
  sigstoreVerified: boolean
  sigstoreIdentity?: string
  authenticodeVerified: boolean
  signature: string
  signingKeyId: string
  supportedWindows: string
  releaseNotesUrl: string
  rollbackNotice?: string
  publishedAt?: string
}

export type TwoStepState = 'off' | 'code' | 'passkey'

export type AccountBootstrap = {
  account: Account
  access: AccountAccess
  licences: AccountAccess['licences']
  deploymentProfile?: 'operator' | 'project'
  capabilities: {
    desktopLinking: boolean
    passkeys: boolean
    browserHelper: boolean
    notifications: boolean
    billing?: boolean
    twoStep?: boolean
  }
  notificationCounts: { security: number; support: number; product: number }
  security: { activeSessions: number; connectedDesktops: number; recentAuthenticationAt: string; credentialSetupRequired: boolean; passwordSet?: boolean; recoveryCodeSet?: boolean; twoStep?: TwoStepState }
  verificationEmail?: VerificationEmail
  mail?: unknown
}

export type VerificationEmailState = 'none' | 'waiting' | 'sent' | 'delayed' | 'failed'
export type VerificationEmail = { state: VerificationEmailState; lastAttemptAt?: string }

export type AccountActivityEvent = {
  id: string
  type: string
  label: string
  metadata?: Record<string, string>
  createdAt: string
  expiresAt: string
}

export type NotificationPreferences = {
  betaReleases: boolean
  supportReplies: boolean
  productAnnouncements: boolean
}

type AuthResponse = { user: Account }
let bootstrapETag = ''
let bootstrapCache: AccountBootstrap | null = null
export type AuthState =
  | { state: 'loading' }
  | { state: 'authenticated'; account: Account }
  | { state: 'anonymous'; expired?: boolean }
  | { state: 'offline'; account?: Account }
  | { state: 'error'; error: ApiError }

export async function loadAuthState(previousAccount?: Account): Promise<Exclude<AuthState, { state: 'loading' }>> {
  try {
    return await readSession(async response => {
      if (response.status === 401) {
        const error = await responseError(response)
        return { state: 'anonymous', expired: error.code === 'session_expired' }
      }
      if (!response.ok) return { state: 'error', error: await responseError(response) }
      return { state: 'authenticated', account: (await response.json() as AuthResponse).user }
    })
  } catch (reason) {
    if (reason instanceof ApiError && ['offline', 'timeout', 'network_error'].includes(reason.code)) {
      return previousAccount ? { state: 'offline', account: previousAccount } : { state: 'offline' }
    }
    const error = reason instanceof ApiError
      ? reason
      : new ApiError('The account service is temporarily unavailable.', { code: 'service_unavailable', status: 0 })
    return { state: 'error', error }
  }
}

// Retained for callers that only need the account. Unlike the previous version,
// an API outage rejects instead of being mistaken for an anonymous session.
export async function currentAccount(): Promise<Account | null> {
  const state = await loadAuthState()
  if (state.state === 'authenticated') return state.account
  if (state.state === 'anonymous') return null
  if (state.state === 'error') throw state.error
  throw new ApiError('The account service could not be reached.', { code: state.state, status: 0 })
}

export async function getRegistrationStatus(): Promise<RegistrationStatus> {
  const response = await apiRequest(API_ROUTES.registration)
  if (!response.ok) throw await requestError(response)
  return await response.json() as RegistrationStatus
}

export type UsernameRegistration = { username: string; password: string; recoveryEmail?: string; inviteCode?: string }

export async function register(input: UsernameRegistration, legal: LegalAcceptance, signal?: AbortSignal): Promise<NewAccount> {
  const work = await proveWork('register', signal)
  const response = await apiRequest(API_ROUTES.register, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      username: input.username,
      password: input.password,
      ...legal,
      ...(input.recoveryEmail ? { recoveryEmail: input.recoveryEmail } : {}),
      ...(input.inviteCode ? { inviteCode: input.inviteCode } : {}),
      ...(work ? { work } : {}),
    }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as { user: Account; recoveryCode: string; recoveryEmailSent?: boolean }
  return { account: body.user, recoveryCode: body.recoveryCode, recoveryEmailSent: body.recoveryEmailSent === true }
}

export async function checkUsername(username: string, signal?: AbortSignal): Promise<boolean> {
  const work = await proveWork('username-check', signal)
  const response = await apiRequest(API_ROUTES.usernameCheck, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, ...(work ? { work } : {}) }),
  })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { available?: boolean }).available === true
}

export async function recoverWithCode(username: string, code: string, newPassword: string): Promise<NewRecoveryCode> {
  const response = await apiRequest(API_ROUTES.recoveryCodeConfirm, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username, code, newPassword }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as { user: Account; recoveryCode: string }
  return { account: body.user, recoveryCode: body.recoveryCode }
}

export async function chooseUsername(username: string): Promise<NewRecoveryCode> {
  const response = await apiRequest(API_ROUTES.username, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as { user: Account; recoveryCode: string }
  return { account: body.user, recoveryCode: body.recoveryCode }
}

export async function replaceRecoveryCode(): Promise<string> {
  const response = await apiRequest(API_ROUTES.recoveryCode, { method: 'POST' })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { recoveryCode: string }).recoveryCode
}

export async function requestRecoveryEmail(email: string): Promise<void> {
  const response = await apiRequest(API_ROUTES.recoveryEmail, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ email }),
  })
  if (!response.ok) throw await requestError(response)
}

export async function confirmRecoveryEmail(code: string): Promise<Account> {
  const response = await apiRequest(API_ROUTES.recoveryEmailConfirm, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ code }),
  })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as AuthResponse).user
}

export async function removeRecoveryEmail(): Promise<Account> {
  const response = await apiRequest(API_ROUTES.recoveryEmail, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as AuthResponse).user
}

export async function listNotices(): Promise<AccountNotice[]> {
  const response = await apiRequest(API_ROUTES.notices)
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as { notices?: AccountNotice[] }
  return Array.isArray(body.notices) ? body.notices : []
}

export async function signIn(name: SignInName, password: string): Promise<Account> {
  const response = await apiRequest(API_ROUTES.login, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...name, password }),
  })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as AuthResponse).user
}

export type SecondStepProof = { code: string } | { recoveryCode: string }
export type SecondStepResult = { account: Account; twoStepTurnedOff: boolean; recoveryCode: string }

export async function finishSecondStep(proof: SecondStepProof): Promise<SecondStepResult> {
  const response = await apiRequest(API_ROUTES.secondStep, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(proof),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as AuthResponse & { twoStepTurnedOff?: boolean; recoveryCode?: string }
  return { account: body.user, twoStepTurnedOff: body.twoStepTurnedOff === true, recoveryCode: body.recoveryCode ?? '' }
}

export type TwoStepSetup = { secret: string; uri: string }

export async function beginTwoStep(): Promise<TwoStepSetup> {
  const response = await apiRequest(API_ROUTES.twoStepBegin, { method: 'POST' })
  if (!response.ok) throw await requestError(response)
  return await response.json() as TwoStepSetup
}

export async function confirmTwoStep(code: string): Promise<string> {
  const response = await apiRequest(API_ROUTES.twoStepConfirm, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ code }),
  })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { recoveryCode: string }).recoveryCode
}

export async function turnOffTwoStep(): Promise<void> {
  const response = await apiRequest(API_ROUTES.twoStep, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
}

export async function removePassword(): Promise<string> {
  const response = await apiRequest(API_ROUTES.passwordRemove, { method: 'POST' })
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { recoveryCode: string }).recoveryCode
}

export async function signOut(): Promise<void> {
  clearSupportDraft()
  const response = await apiRequest(API_ROUTES.logout, { method: 'POST' })
  if (!response.ok && response.status !== 401) throw await requestError(response)
}

export async function requestEmailVerification(): Promise<void> {
  const response = await apiRequest(API_ROUTES.requestEmailVerification, { method: 'POST' })
  if (!response.ok) throw await requestError(response)
}

export type EmailVerification = { account: Account; credentialSetupRequired: boolean }

export async function confirmEmailVerification(token: string, password?: string): Promise<EmailVerification> {
  const response = await apiRequest(API_ROUTES.confirmEmailVerification, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(password ? { token, password } : { token }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as AuthResponse & { credentialSetupRequired?: boolean }
  return { account: body.user, credentialSetupRequired: body.credentialSetupRequired === true }
}

export async function setupPassword(newPassword: string): Promise<void> {
  const response = await apiRequest(API_ROUTES.passwordSetup, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ newPassword }),
  })
  if (!response.ok) throw await requestError(response)
}

export async function requestPasswordRecovery(name: SignInName): Promise<void> {
  const response = await apiRequest(API_ROUTES.requestPasswordRecovery, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(name),
  })
  if (!response.ok) throw await requestError(response)
}

export type PasswordRecovery = SecondStepResult & { passkeysKept: boolean }

export async function confirmPasswordRecovery(token: string, newPassword: string, proof?: SecondStepProof): Promise<PasswordRecovery> {
  const response = await apiRequest(API_ROUTES.confirmPasswordRecovery, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token, newPassword, ...proof }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as AuthResponse & { passkeysKept?: boolean; twoStepTurnedOff?: boolean; recoveryCode?: string }
  return { account: body.user, passkeysKept: body.passkeysKept === true, twoStepTurnedOff: body.twoStepTurnedOff === true, recoveryCode: body.recoveryCode ?? '' }
}

export async function reauthenticate(password: string, code?: string): Promise<void> {
  const response = await apiRequest(API_ROUTES.reauthenticate, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(code ? { password, code } : { password }),
  })
  if (!response.ok) throw await requestError(response)
}

export async function requestEmailChange(newEmail: string): Promise<void> {
  const response = await apiRequest(API_ROUTES.emailChangeRequest, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ newEmail }),
  })
  if (!response.ok) throw await requestError(response)
}

export type EmailChange = { account: Account | null; signInRequired: boolean }

export async function confirmEmailChange(token: string): Promise<EmailChange> {
  const response = await apiRequest(API_ROUTES.emailChangeConfirm, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token }),
  })
  if (!response.ok) throw await requestError(response)
  const body = await response.json() as { user?: Account; signInRequired?: boolean }
  return { account: body.user ?? null, signInRequired: body.signInRequired === true }
}

export async function listSessions(): Promise<AccountSession[]> {
  const response = await apiRequest(API_ROUTES.sessions)
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { sessions?: AccountSession[] }).sessions ?? []
}

export async function revokeSession(id: string): Promise<void> {
  const response = await apiRequest(`${API_ROUTES.sessions}/${encodeURIComponent(id)}`, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
}

export async function revokeAllSessions(): Promise<void> {
  const response = await apiRequest(API_ROUTES.sessions, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
}

export async function getDesktopLink(): Promise<DesktopLink> {
  const response = await apiRequest(API_ROUTES.desktopLink)
  if (!response.ok) throw await requestError(response)
  return await response.json() as DesktopLink
}

export async function createDesktopLink(): Promise<DesktopLink> {
  const response = await apiRequest(API_ROUTES.desktopLink, { method: 'POST' })
  if (!response.ok) throw await requestError(response)
  return await response.json() as DesktopLink
}

export async function cancelDesktopLink(): Promise<void> {
  const response = await apiRequest(API_ROUTES.desktopLink, { method: 'DELETE' })
  if (!response.ok && response.status !== 404) throw await requestError(response)
}

export async function listDesktopDevices(): Promise<DesktopDevice[]> {
  const response = await apiRequest(API_ROUTES.devices)
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { devices?: DesktopDevice[] }).devices ?? []
}

export async function revokeDesktopDevice(deviceId: string): Promise<void> {
  const response = await apiRequest(`${API_ROUTES.devices}/${encodeURIComponent(deviceId)}`, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
}

export async function renameDesktopDevice(deviceId: string, deviceName: string): Promise<void> {
  const response = await apiRequest(`${API_ROUTES.devices}/${encodeURIComponent(deviceId)}`, {
    method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ deviceName }),
  })
  if (!response.ok) throw await requestError(response)
}

export async function getSyncVault(): Promise<SyncVaultStatus> {
  const response = await apiRequest(API_ROUTES.syncVault)
  if (!response.ok) throw await requestError(response)
  return await response.json() as SyncVaultStatus
}

export async function deleteSyncVault(): Promise<void> {
  const response = await apiRequest(API_ROUTES.syncVault, { method: 'DELETE' })
  if (!response.ok) throw await requestError(response)
}

export async function getAccountAccess(): Promise<AccountAccess> {
  const response = await apiRequest(API_ROUTES.access)
  if (!response.ok) throw await requestError(response)
  return await response.json() as AccountAccess
}

export async function getAccountBootstrap(): Promise<AccountBootstrap> {
  const headers = new Headers()
  if (bootstrapETag) headers.set('If-None-Match', bootstrapETag)
  const response = await apiRequest(API_ROUTES.bootstrap, { headers })
  if (response.status === 304 && bootstrapCache) return bootstrapCache
  if (!response.ok) throw await requestError(response)
  bootstrapETag = response.headers.get('ETag') || ''
  bootstrapCache = await response.json() as AccountBootstrap
  return bootstrapCache
}

export async function getAccountActivity(): Promise<AccountActivityEvent[]> {
  const response = await apiRequest(API_ROUTES.activity)
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { events?: AccountActivityEvent[] }).events ?? []
}

export async function getNotificationPreferences(): Promise<NotificationPreferences> {
  const response = await apiRequest(API_ROUTES.notifications)
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { preferences: NotificationPreferences }).preferences
}

export async function updateNotificationPreferences(preferences: NotificationPreferences): Promise<void> {
  const response = await apiRequest(API_ROUTES.notifications, {
    method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(preferences),
  })
  if (!response.ok) throw await requestError(response)
}

export async function getAccountDownloads(): Promise<AccountDownload[]> {
  const response = await apiRequest(API_ROUTES.downloads)
  if (!response.ok) throw await requestError(response)
  return (await response.json() as { releases?: AccountDownload[] }).releases ?? []
}

export async function createDownloadTicket(release: Pick<AccountDownload, 'id' | 'platform'>): Promise<string> {
  const idempotencyKey = newIdempotencyKey()
  const response = await apiRequest(API_ROUTES.downloadTickets, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify({ releaseId: release.id, platform: release.platform }),
  })
  if (!response.ok) throw await requestError(response)
  const payload = await response.json() as { downloadUrl?: string }
  if (!payload.downloadUrl || !payload.downloadUrl.startsWith('/v1/downloads/')) {
    throw new ApiError('The download service returned an invalid ticket.', { code: 'invalid_download_ticket', status: response.status })
  }
  return new URL(payload.downloadUrl, apiBaseURL).toString()
}

function newIdempotencyKey() {
  const bytes = new Uint8Array(24)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('')
}

export async function changePassword(currentPassword: string, newPassword: string): Promise<void> {
  const response = await apiRequest(API_ROUTES.password, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ currentPassword, newPassword }),
  })
  if (!response.ok) throw await requestError(response)
}

export async function deleteAccount(password: string): Promise<void> {
  const response = await apiRequest('/v1/account/delete', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ password }),
  })
  if (!response.ok) throw await requestError(response)
}

export const requestError = responseError
