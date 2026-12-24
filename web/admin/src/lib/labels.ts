import type { AuditEntry, Release, Role } from './types'

export const ROLE_LABELS: Record<Role, string> = {
  super: 'Super admin',
  support: 'Support',
  ops: 'Operations',
  billing: 'Billing',
  readonly: 'Read only',
}

export function roleLabel(role: string): string {
  return Object.hasOwn(ROLE_LABELS, role) ? ROLE_LABELS[role as Role] : sentenceCase(role)
}

export function sentenceCase(value: string): string {
  const words = value.replaceAll('_', ' ').replaceAll('-', ' ').trim()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : ''
}

export const REGISTRATION_LABELS: Record<string, string> = {
  closed: 'Closed',
  invite: 'Invitation only',
  public: 'Public',
}

const REGISTRATION_EFFECTS: Record<string, string> = {
  closed: 'No one can create a website account.',
  invite: 'Only people with an invitation can create a website account.',
  public: 'Anyone can create a website account.',
}

export function registrationEffect(value: string): string {
  return REGISTRATION_EFFECTS[value] ?? ''
}

type FlagCopy = { label: string; effect: string }

const FLAG_COPY: Record<string, FlagCopy> = {
  registration_mode: { label: 'Registration', effect: 'Decides who can create a website account.' },
  cloud_sync_available: { label: 'Sesame Sync', effect: 'Lets accounts use Sync when the server has Sync configured.' },
  public_download: { label: 'Public download', effect: 'Offers the latest published build on the website without a beta account.' },
  desktop_linking_enabled: { label: 'Desktop linking', effect: 'Lets people link a desktop app to their website account.' },
  downloads_enabled: { label: 'Beta downloads', effect: 'Lets beta accounts download verified builds from their account.' },
  updater_enabled: { label: 'Desktop updates', effect: 'Lets desktop apps ask this server for updates.' },
  browser_extension_visible: { label: 'Browser extension on the website', effect: 'Shows the Chrome Web Store link on the website.' },
}

export function flagCopy(key: string): FlagCopy {
  return Object.hasOwn(FLAG_COPY, key) ? FLAG_COPY[key] : { label: sentenceCase(key), effect: '' }
}

export function auditActor(entry: Pick<AuditEntry, 'adminEmail' | 'action'>): string {
  if (entry.adminEmail) return entry.adminEmail
  return entry.action.startsWith('release.') ? 'Release pipeline' : 'System'
}

const PLATFORM_LABELS: Record<string, string> = { linux: 'Linux', windows: 'Windows' }

export function releaseAudience(release: Pick<Release, 'platform' | 'channel'>): string {
  return `${PLATFORM_LABELS[release.platform] ?? sentenceCase(release.platform)} devices on the ${release.channel} channel`
}

export function formatCount(value: number): string {
  return new Intl.NumberFormat().format(value)
}

export const OWNER_RESTRICTION = 'owner_restriction'

export const SUSPEND_REASON_LABELS: Record<string, string> = {
  abuse: 'Abuse of the service',
  account_takeover: 'Account looks taken over',
  payment_fraud: 'Payment fraud',
  [OWNER_RESTRICTION]: 'Restricted by the owner',
  person_asked: 'The person asked',
}

export const OUTBOUND_PAUSE_REASON_LABELS: Record<string, string> = {
  abuse: 'Abuse of the service',
  account_takeover: 'Account looks taken over',
  [OWNER_RESTRICTION]: 'Restricted by the owner',
  person_asked: 'The person asked',
}

export function choosableReasons(labels: Record<string, string>, role: string): [string, string][] {
  return Object.entries(labels).filter(([value]) => value !== OWNER_RESTRICTION || role === 'super')
}

export const WARNING_REASON_LABELS: Record<string, string> = {
  spam: 'Spam',
  phishing: 'Phishing',
  malware: 'Malware',
  harassment: 'Harassment',
  terms: 'Broke the Terms of Use',
}

export const ABUSE_DECISION_OUTCOME_LABELS: Record<string, string> = {
  action_taken: 'Action taken',
  no_action: 'No action taken',
  referred: 'Referred to authorities',
}

export const STATEMENT_SOURCE_LABELS: Record<string, string> = {
  own_initiative: 'Sesame review',
  notice: 'User abuse report',
}

export function outboundState(enabled: boolean, reason = ''): string {
  if (enabled) return 'Sending'
  if (reason === `staff_${OWNER_RESTRICTION}`) return OUTBOUND_PAUSE_REASON_LABELS[OWNER_RESTRICTION]
  if (reason.startsWith('staff_')) return `Paused by staff, ${OUTBOUND_PAUSE_REASON_LABELS[reason.slice(6)] ?? 'other reason'}`
  if (reason) return 'Paused by the sending limits'
  return 'Paused'
}

const zeroDecimalCurrencies = new Set(['bif', 'clp', 'djf', 'gnf', 'jpy', 'kmf', 'krw', 'mga', 'pyg', 'rwf', 'ugx', 'vnd', 'vuv', 'xaf', 'xof', 'xpf'])
const threeDecimalCurrencies = new Set(['bhd', 'jod', 'kwd', 'omr', 'tnd'])

export function formatMinorAmount(amount: number, currency: string): string {
  const code = currency.toUpperCase()
  const digits = zeroDecimalCurrencies.has(currency) ? 0 : threeDecimalCurrencies.has(currency) ? 3 : 2
  const whole = String(Math.trunc(amount)).padStart(digits + 1, '0')
  return digits === 0 ? `${whole} ${code}` : `${whole.slice(0, -digits)}.${whole.slice(-digits)} ${code}`
}

export const REFUND_REASON_LABELS: Record<string, string> = {
  withdrawal_by_message: 'Asked to withdraw by message',
  service_problem: 'Sync did not work for them',
  charged_in_error: 'Charged by mistake',
  goodwill: 'Goodwill',
}

type NamedAccount = { id: string; username?: string; email: string; emailVerified: boolean; mailbox?: { address: string } }

export function accountName(account: NamedAccount): string {
  return account.username || account.email || account.id
}

function mailsTheEmail(account: NamedAccount): boolean {
  return account.email !== '' && (!account.username || account.emailVerified)
}

export function accountHasMail(account: NamedAccount): boolean {
  return mailsTheEmail(account) || Boolean(account.mailbox)
}

export function statementDelivery(account: NamedAccount, restriction: 'suspend' | 'pause'): string {
  const mailbox = restriction === 'pause' && Boolean(account.mailbox)
  if (mailsTheEmail(account)) return `A statement of reasons email with redress options will be sent to the account email${mailbox ? ' and mailbox' : ''}.`
  if (mailbox) return 'A statement of reasons email with redress options will be sent to the account mailbox.'
  return 'A statement of reasons with redress options is posted to the account notices.'
}

export function requesterName(ticket: { email: string; accountUsername?: string }): string {
  return ticket.accountUsername || ticket.email || 'Anonymous'
}
