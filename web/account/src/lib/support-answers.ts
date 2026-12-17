import type { SupportCategory } from './support'
import type { HelpEntry } from './support-help'

export interface CategoryGuidance {
  include: string[]
  placeholder: string
}

export const CATEGORY_GUIDANCE: Record<SupportCategory, CategoryGuidance> = {
  general: {
    include: ['What you were trying to do', 'What happened instead', 'Your Sesame version and system, Windows or Linux'],
    placeholder: 'What were you trying to do, and what happened instead?',
  },
  account: {
    include: ['What you need help with', 'Which page you were on', 'The exact message shown'],
    placeholder: 'How can we help with your account?',
  },
  import: {
    include: ['Which app you exported from', 'The file type, such as CSV or JSON, and not the file itself', 'The message Sesame showed'],
    placeholder: 'Which app did you export from, and what did Sesame say when you imported it?',
  },
  sync: {
    include: ['Your Sesame version on each device', 'What the Sync panel says on each device', 'What you did just before it went wrong'],
    placeholder: 'Which devices are involved, and what does the Sync panel say on each?',
  },
  browser_helper: {
    include: ['Your browser and its version', 'The status under Settings, Browser, then Browser autofill setup', 'Whether pairing, filling or saving failed'],
    placeholder: 'Which browser are you using? What happened when you tried to pair, fill or save?',
  },
  billing: {
    include: ['What you tried to buy or activate', 'What the plan page shows'],
    placeholder: 'What did you try to buy or activate?',
  },
  bug: {
    include: ['The steps to make it happen again', 'What you expected', 'Your Sesame version and system'],
    placeholder: 'What did you do, what did you expect, and what happened?',
  },
}

export const HELP_ENTRIES: HelpEntry[] = [
  {
    id: 'reset-account-password',
    categories: ['account'],
    keywords: ['forgot password', 'forgot my password', 'reset password', 'password reset', 'cannot sign in', "can't sign in", 'locked out'],
    title: 'Choose a new account password',
    answer: 'The recovery page emails a link to the address on your account. Setting a new password signs out your other website sessions. This is your website account password, not your vault master password.',
    link: { label: 'Recover your account', path: '/forgot-password' },
  },
  {
    id: 'verification-email',
    categories: ['account'],
    keywords: ['verification email', 'verify email', 'verify my email', 'confirmation email', 'no email', 'email did not arrive', 'email has not arrived', 'email not arrived'],
    title: 'The verification email has not arrived',
    answer: 'Look in your spam folder and give it a few minutes. The link works for 24 hours. If you can sign in, the Overview page has a Send verification email button.',
    link: { label: 'Open your account', path: '/account' },
  },
  {
    id: 'desktop-link-code',
    categories: ['account', 'general'],
    keywords: ['link code', 'desktop link', 'link my desktop', 'link desktop', 'connect desktop', 'code expired', 'code does not work'],
    title: 'Linking a desktop with a code',
    answer: 'Create a one-time code on the Desktops page. In the desktop app, open Settings, then Account, and enter the code before it expires. You need beta access to link a desktop.',
    link: { label: 'Open Desktops', path: '/account/desktops' },
  },
  {
    id: 'unlock-vault',
    categories: ['general', 'account', 'bug'],
    keywords: ['forgot master password', 'forgot my master password', 'lost master password', 'lost my master password', 'lost recovery kit', 'lost my recovery kit', 'cannot unlock', "can't unlock", 'unlock my vault', 'open my vault'],
    title: 'Support cannot unlock a vault',
    answer: 'Use your recovery kit, a PIN, or Windows Hello if you set one up. Without an unlock method the vault cannot be recovered. Never send your master password or recovery kit.',
  },
  {
    id: 'sync-availability',
    categories: ['sync', 'general'],
    keywords: ['sync not working', 'sync does not work', 'sync available', 'when is sync', 'sync not available', 'turn on sync', 'enable sync'],
    title: 'Sesame Sync is not open yet',
    answer: 'Sesame Sync, which is Sync on our servers, is not open yet. Sync itself is in the latest desktop release, and you can run the Sync server yourself for free.',
    link: { label: 'Read the roadmap', path: '/roadmap#sync', site: true },
  },
  {
    id: 'import-formats',
    categories: ['import'],
    keywords: ['import failed', 'import does not work', 'cannot import', "can't import", 'import csv', 'import json', 'import from bitwarden', 'import from 1password', 'migrate from'],
    title: 'Importing from another manager',
    answer: 'Sesame imports from Bitwarden, 1Password, major browsers, other password managers and authenticator apps. The import screen lists every format, so choose the one that matches your export. If an import stops, tell us which app you exported from and what Sesame said, and never send the file.',
  },
  {
    id: 'browser-connection',
    categories: ['browser_helper'],
    keywords: ['browser extension', 'browser helper', 'autofill not working', 'autofill does not work', 'extension not working', 'chrome extension', 'browser fill'],
    title: 'Checking the browser connection',
    answer: 'Open Settings in the desktop app and choose Browser. Under Browser autofill setup, choose Repair connection if it appears. If the extension asks to pair, choose Pair browser in the desktop app.',
  },
  {
    id: 'delete-account',
    categories: ['account', 'general'],
    keywords: ['delete account', 'delete my account', 'remove my account', 'close my account'],
    title: 'Deleting your website account',
    answer: 'The bottom of the Overview page has Delete account. It deletes your sessions, eligibility, licences, desktop links and the synced vault with its linked devices. Local vaults are untouched.',
    link: { label: 'Open your account', path: '/account' },
  },
  {
    id: 'mobile-app',
    categories: ['general'],
    keywords: ['mobile app', 'android app', 'ios app', 'iphone app', 'phone app'],
    title: 'Sesame for Android',
    answer: 'The Android app is in closed testing. You can download the desktop app for Windows or Linux.',
    link: { label: 'Download Sesame', path: '/releases', site: true },
  },
]
