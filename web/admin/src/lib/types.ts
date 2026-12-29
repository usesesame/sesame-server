export type Role = 'super' | 'support' | 'ops' | 'billing' | 'readonly'
export type Permission = 'users:read' | 'users:manage' | 'users:delete' | 'flags:manage' | 'releases:write' | 'plans:write' | 'licences:write' | 'admins:manage' | 'audit:all' | 'system:read' | 'mail:retry' | 'mail:control' | 'support:manage' | 'support:read' | 'diagnostics:read'
export type AdminAccount = { id: string; email: string; role: Role; mfaVerified: boolean; suspended: boolean; createdAt: string; lastLoginAt?: string; permissions: Permission[] }
export type User = { id: string; username?: string; email: string; emailVerified: boolean; ready: boolean; betaAccess: boolean; suspendedAt?: string; suspendedReason?: string; suspendedUntil?: string; suspensionExtensions?: number; createdAt: string; sessionCount: number; deviceCount: number; sessions?: Session[]; devices?: Device[]; licences?: SyncLicence[]; mailbox?: UserMailbox }
export type UserMailbox = { address: string; outboundEnabled: boolean; outboundPausedReason?: string; outboundPausedAt?: string; outboundPausedUntil?: string; outboundPauseExtensions?: number; sending?: Sending }
export type SendingLimit = { hour: number; day: number }
export type Sending = { usual: SendingLimit; limit: SendingLimit; sent: SendingLimit; endsAt?: string }
export type HeldBackPerson = { accountId: string; username?: string; email?: string; paused: boolean; pausedReason?: string; pausedUntil?: string; limitUntil?: string }
export type SyncLicence = { id: string; product: string; source: 'manual' | 'billing' | 'refund'; status: 'pending' | 'active' | 'grace_period' | 'expired' | 'revoked'; issuedAt: string; expiresAt?: string; graceEndsAt?: string }
export type Session = { id: string; label: string; createdAt: string; lastSeenAt: string; expiresAt: string }
export type Device = { id: string; name: string; connectedAt: string; expiresAt: string }
export type SignUpLink = { id?: string; inviteUrl: string; expiresAt: string }
export type InviteCreation = { pending: boolean; link?: SignUpLink; failure?: string }
export type Flag = { key: string; value: string; updatedAt: string }
export type Plan = { id: string; name: string; price: string; annualPrice?: string; billing: 'none' | 'one_time' | 'monthly' | 'yearly'; description: string; available: boolean; includes: string[] }
export type ReleaseArtifact = { id: string; format: 'nsis' | 'appimage' | 'deb' | 'rpm'; architecture: 'x86_64' | 'aarch64'; url: string; sha256: string; bytes: number; updaterCapable: boolean; updaterSignature: string; updaterSigningKeyId: string; distributionClass: 'lab' | 'early_access' | 'production'; sigstoreVerified: boolean; sigstoreIssuer?: string; sigstoreIdentity?: string; sigstoreBundleSha256?: string; authenticodeVerified: boolean; authenticodeSubject?: string; authenticodeThumbprint?: string; verifiedAt: string }
export type Release = { id: string; channel: string; platform: string; architecture: string; version: string; url: string; sha256: string; signature: string; signingKeyId: string; supportedWindows: string; releaseNotesUrl: string; rollbackNotice: string; status: 'draft' | 'published' | 'withdrawn'; rolloutPercent: number; updateEnabled: boolean; killSwitch: boolean; manifestRevision: number; releaseSetDigest: string; releaseSetVerifiedAt?: string; artifacts: ReleaseArtifact[]; publicationBlockers: string[]; audit: AuditEntry[]; publishedAt?: string; artifact?: ReleaseArtifact }
export type AuditEntry = { id: number; adminEmail: string; action: string; targetType: string; targetId?: string; detail: Record<string, unknown>; createdAt: string }
export type Overview = { users?: number; newUsersThisWeek?: number; betaUsers?: number; unverifiedUsers?: number; suspendedUsers?: number; activeAdminSessions?: number; openTickets?: number; unassignedTickets?: number; urgentTickets?: number; overdueTickets?: number }
export type NamedCount = { name: string; count: number }
export type DailyTotals = { day: string; accounts: number; verifiedAccounts: number; newAccounts: number; webActive30d: number; desktopsLinked: number; desktopsActive7d: number; syncVaults: number; syncLicences: number; newTickets?: number }
export type ProjectNumbers = { accounts: number; verifiedAccounts: number; newAccounts30d: number; webActive30d: number; desktopsLinked: number; desktopsActive7d: number; syncVaults: number; syncLicences: number; platforms: NamedCount[]; versions: NamedCount[]; days: DailyTotals[] }
export type OperationalStatus = 'ready' | 'degraded' | 'unavailable' | 'not_configured' | 'not_run'
type AccountOutbox = { status: OperationalStatus; pending: number; failed: number }
export type MailDomains = {
  name: string
  allowed: 'match' | 'mismatch' | 'unknown'
  relay: 'disabled' | 'unexpected' | 'unknown'
  records?: Record<string, 'match' | 'missing' | 'mismatch' | 'unknown'>
}

export type MailHealth = {
  retryAvailable?: boolean
  backupAgeSeconds?: number
  restore?: { ageSeconds: number; durationSeconds: number }
  domains?: MailDomains
  accountStorage?: { usedBytes: number; quotaBytes?: number }
  accountOutbox?: AccountOutbox
  environment: 'mail-test'
  status: OperationalStatus
  sampledAt?: string
  expiresAt?: number
  stale: boolean
  checks?: Partial<Record<string, OperationalStatus>>
  queued?: number
  overdueSeconds?: number
  usedPercent?: number
  certificateDays?: number
}
export type OperationalSnapshot = {
  mail?: MailHealth
  api: { status: OperationalStatus }
  version: { version: string; commit: string }
  schema: { status: OperationalStatus; version: string }
  database: { status: OperationalStatus; timedOut: boolean }
  releasePipeline: { status: OperationalStatus }
  artifactDelivery: { status: OperationalStatus }
  emailOutbox: AccountOutbox
  maintenance: { status: OperationalStatus; lastRunAt?: string }
}

export type MailProblem = 'silent' | 'incomplete' | 'overdue' | 'disk' | 'backup' | 'certificate'
export type MailReading = {
  sampledAt: string
  freshForMs: number
  problems: MailProblem[]
  queued?: number
  overdueSeconds?: number
  mailboxBytes?: number
  diskUsedBytes?: number
  diskTotalBytes?: number
  backupAgeSeconds?: number
  offsiteBackupAgeSeconds?: number
  certificateDaysLeft?: number
}
export type MailHour = { hour: string; readings: number; queuedPeak?: number; overdueSecondsPeak?: number; mailboxBytes?: number; diskFreeBytesMin?: number }
export type OutgoingPause = { startedAt: string; endsAt: string }
export type LiveMailReport = { outgoingPause?: OutgoingPause | null } & ({ configured: false } | { configured: true; current: MailReading | null; deletions: { waiting: number; oldestAgeSeconds?: number }; hours: MailHour[] })

export type SystemMailConfig = { supportNotifyEmailConfigured: boolean; emailDeliveryConfigured: boolean }

export type ExtensionPublication = { id: string; store: 'chrome' | 'edge' | 'firefox'; version: string; packageSha256: string; packageBytes: number; filename: string; status: 'built' | 'uploaded' | 'submitted' | 'approved' | 'published' | 'withdrawn'; evidence: Record<string, Record<string, unknown>>; stateRevision: number; createdAt: string; updatedAt: string; audit: AuditEntry[] }
export type PublicExtension = { store: 'chrome' | 'edge' | 'firefox'; version?: string; status: 'approved' | 'published'; listingUrl?: string }
export type ChromeListingState = { listingUrl: string; visible: boolean; public: PublicExtension[] }
export type TicketStatus = 'open' | 'in_progress' | 'waiting' | 'closed'
export type TicketPriority = 'low' | 'normal' | 'high' | 'urgent'
export type TicketCategory = 'general' | 'account' | 'import' | 'sync' | 'browser_helper' | 'billing' | 'bug' | 'abuse'
export type EmailDeliveryReason = 'delivered' | 'pending' | 'failed' | 'guest' | 'anonymous' | 'mail-off' | 'opted-out' | 'not-queued'

export const TICKET_CATEGORY_LABELS: Record<TicketCategory, string> = {
  general: 'General',
  account: 'Account & sign-in',
  import: 'Import & migration',
  sync: 'Sesame Sync',
  browser_helper: 'Browser helper',
  billing: 'Billing & licences',
  bug: 'Bug report',
  abuse: 'Abuse report',
}

export const TICKET_DELIVERY_REASON_LABELS: Record<EmailDeliveryReason, string> = {
  delivered: 'Reply email delivered',
  pending: 'Reply email waiting to send',
  failed: 'Reply email failed',
  guest: 'Guest request, no reply email',
  anonymous: 'Anonymous report, no email',
  'mail-off': 'Mail is not configured, so no reply email was sent',
  'opted-out': 'Reply email turned off by the account',
  'not-queued': 'Reply email not queued',
}

export function deliveryReasonLabel(reason?: string): string {
  return reason ? TICKET_DELIVERY_REASON_LABELS[reason as EmailDeliveryReason] ?? 'Reply email state unknown' : ''
}

export type TicketSummary = {
  id: string; email: string; accountUsername?: string; subject: string; status: TicketStatus
  priority: TicketPriority; category: TicketCategory; appVersion: string; diagnosticCode: string; browserIntegration: string; requestId: string
  assignedAdminId?: string; messageCount: number
  createdAt: string; updatedAt: string; firstResponseAt?: string; firstResponseLate?: boolean; closedAt?: string; slaDueAt: string; slaBreached: boolean; queuePosition?: number
}

export type TicketMessage = {
  id: string; authorRole: 'user' | 'staff'; adminEmail?: string
  body: string; sentViaEmail: boolean; emailDeliveryStatus?: string; emailDeliveryReason?: EmailDeliveryReason; emailAttempts?: number; emailNextAttemptAt?: string; createdAt: string
}

export type SupportMailState = { deliveryConfigured: boolean; staffNotifyConfigured: boolean }

export type TicketNote = {
  id: string; adminEmail: string; body: string; createdAt: string
}

export type SavedReply = {
  id: string; title: string; body: string; createdByAdminId?: string; createdAt: string; updatedAt: string
}

export type TicketDetail = TicketSummary & {
  accountId?: string; diagnosticReportCode?: string; abuseDecisionOutcome?: string; abuseDecidedAt?: string; abuseReleasedAt?: string; linkedDevices?: Device[]; messages: TicketMessage[]; notes: TicketNote[]
}

export type DiagnosticsEvent = { timestamp: number; session: string; operation: string; code: string; level: 'error' | 'warn' | 'info'; crashSite?: string }

export type DiagnosticsReport = {
  reportCode: string; tiedBy: 'desktop' | 'session' | 'none'; accountId?: string; deviceId?: string
  appVersion: string; platform: 'linux' | 'windows' | 'macos'; syncState?: string; droppedLines: number
  events: DiagnosticsEvent[]; createdAt: string; expiresAt: string
}
