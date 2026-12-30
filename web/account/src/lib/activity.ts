import type { AccountActivityEvent } from './auth'

export type ActivityDescription = {
  title: string
  detail: string
}

const titles: Record<string, string> = {
  sign_in: 'Signed in with your password',
  oidc_sign_in: 'Signed in to a Sesame app',
  password_changed: 'Changed the account password',
  password_set: 'Set an account password',
  password_recovered: 'Reset the password from an email link',
  password_removed: 'Removed the account password',
  two_step_on: 'Turned on two-step sign-in',
  two_step_off: 'Turned off two-step sign-in',
  account_created: 'Created the account',
  username_chosen: 'Chose a username',
  recovery_code_replaced: 'Made a new recovery code',
  recovery_email_set: 'Set a recovery email',
  recovery_email_removed: 'Removed the recovery email',
  email_changed: 'Changed the account email',
  desktop_linked: 'Connected a device',
  desktop_renamed: 'Renamed a device',
  desktop_revoked: 'Removed a device',
  sync_vault_deleted: 'Deleted the synced vault',
  passkey_added: 'Added a passkey',
  passkey_removed: 'Removed a passkey',
  passkey_clone_warning: 'Refused a passkey that may have been copied',
  download_ticket_issued: 'Created a download link',
  download_redeemed: 'Downloaded Sesame',
  billing_withdrawn: 'Withdrew from the Sesame Sync purchase',
  billing_refunded: 'Sesame refunded a Sync payment',
}

const signInTitles: Record<string, string> = {
  passkey: 'Signed in with a passkey',
  authenticator: 'Signed in with your password and a code',
  recovery_code: 'Signed in with your recovery code',
}

const genericLabels = new Set(['', 'Sesame account', 'Sesame desktop', 'Passkey', 'Browser', 'Verified private-beta download', 'Sesame Sync'])

export const knownActivityTypes = Object.keys(titles)

function fallbackTitle(type: string) {
  const words = type.replace(/[_-]+/g, ' ').trim()
  if (!words) return 'Account change'
  return `${words.charAt(0).toUpperCase()}${words.slice(1)}`
}

export function describeActivity(event: Pick<AccountActivityEvent, 'type' | 'label' | 'metadata'>): ActivityDescription {
  const title = event.type === 'sign_in' && signInTitles[event.metadata?.method ?? '']
    ? signInTitles[event.metadata?.method ?? '']
    : event.type === 'password_recovered' && event.metadata?.method === 'recovery_code'
      ? 'Reset the password with the recovery code'
      : titles[event.type] ?? fallbackTitle(event.type)
  const label = event.label?.trim() ?? ''
  const release = event.metadata?.release?.trim()
  const detail = event.type.startsWith('download_') && release
    ? `Release ${release}`
    : genericLabels.has(label) ? '' : label
  return { title, detail }
}
