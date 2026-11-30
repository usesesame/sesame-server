import type { VerificationEmail } from './auth'

export type AccountTab = 'overview' | 'security' | 'sessions' | 'devices' | 'billing' | 'activity'

export interface NextStepInput {
  email: string
  emailVerified: boolean
  betaGranted: boolean
  desktopLinkReady: boolean
  connectedDesktops: number
  verificationEmail?: VerificationEmail
}

export type NextStepAction =
  | { kind: 'verify-email'; label: string }
  | { kind: 'tab'; tab: AccountTab; label: string }
  | { kind: 'link'; path: string; label: string }

export interface NextStep {
  id: 'verify-email' | 'connect-desktop' | 'linking-unavailable' | 'request-access'
  title: string
  body: string
  action?: NextStepAction
  secondary?: { label: string; path: string }
}

export function nextStep(input: NextStepInput): NextStep | null {
  if (!input.emailVerified) {
    return {
      id: 'verify-email',
      title: 'Verify your email',
      body: verificationEmailSentence(input.email, input.verificationEmail),
      action: { kind: 'verify-email', label: 'Send verification email' },
    }
  }
  if (!input.betaGranted) {
    return {
      id: 'request-access',
      title: 'Ask for beta access',
      body: 'This account does not have beta access yet. Send a message from the support page if you expected it.',
      action: { kind: 'link', path: '/support/request', label: 'Ask for access' },
    }
  }
  if (input.connectedDesktops > 0) return null
  if (!input.desktopLinkReady) {
    return {
      id: 'linking-unavailable',
      title: 'Connecting a desktop is not available right now',
      body: 'Linking is turned off or could not be checked. Reload in a moment, or ask support if it stays this way.',
    }
  }
  return {
    id: 'connect-desktop',
    title: 'Connect Sesame on your computer',
    body: 'Install Sesame, then create a one-time code here and enter it in Sesame Settings. Your vault stays on your computer.',
    action: { kind: 'tab', tab: 'devices', label: 'Create a link code' },
    secondary: { label: 'Download Sesame', path: '/releases' },
  }
}

export function attemptTime(iso: string, now = new Date(), options: { locale?: string; timeZone?: string } = {}): string {
  const attempted = new Date(iso)
  const zone = { timeZone: options.timeZone }
  const time = new Intl.DateTimeFormat(options.locale, { ...zone, hour: '2-digit', minute: '2-digit' }).format(attempted)
  const day = new Intl.DateTimeFormat(options.locale, { ...zone, day: 'numeric', month: 'short' })
  const sameDay = new Intl.DateTimeFormat('en-CA', { ...zone, year: 'numeric', month: '2-digit', day: '2-digit' })
  if (sameDay.format(attempted) === sameDay.format(now)) return `at ${time}`
  return `on ${day.format(attempted)} at ${time}`
}

export function verificationEmailSentence(email: string, delivery: VerificationEmail | undefined, formatTime: (iso: string) => string = (iso) => attemptTime(iso)): string {
  const when = delivery?.lastAttemptAt ? ` ${formatTime(delivery.lastAttemptAt)}` : ''
  switch (delivery?.state) {
    case 'sent':
      return `We sent the link to ${email}${when}. It can take a few minutes.`
    case 'waiting':
      return `We are sending the link to ${email} now. It can take a few minutes.`
    case 'delayed':
      return `Sending the link to ${email} did not work${when}, and we will try again on our own. You can also send a new one.`
    case 'failed':
      return `We could not deliver the link to ${email}. Check the address is right, then send it again.`
    case 'none':
      return `No link has been sent to ${email} yet. Send one to verify your email.`
    default:
      return `Open the link we sent to ${email} to unlock linking a desktop. It may take a few minutes to arrive.`
  }
}
