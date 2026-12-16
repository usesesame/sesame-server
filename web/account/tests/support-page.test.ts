import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { SupportTicketDetail, SupportTicketSummary } from '../src/lib/support'

const support = vi.hoisted(() => ({
  getSupportTickets: vi.fn(),
  getSupportTicket: vi.fn(),
  closeSupportTicket: vi.fn(),
  reopenSupportTicket: vi.fn(),
  replyToSupportTicket: vi.fn(),
  submitSupportRequest: vi.fn(),
  getSupportMetadata: vi.fn(),
}))

const auth = vi.hoisted(() => ({
  getNotificationPreferences: vi.fn(),
}))

vi.mock('../src/lib/support', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../src/lib/support')>()
  return { ...actual, ...support }
})
vi.mock('../src/lib/auth', () => auth)
vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: 'https://api.test.invalid' }))

import SupportPage from '../src/pages/SupportPage.svelte'

const account = { id: 'account-test', email: 'tester@example.invalid', emailVerified: true, ready: true, betaAccess: true }

function ticketSummary(overrides: Partial<SupportTicketSummary> = {}): SupportTicketSummary {
  return {
    id: 'ticket-test',
    subject: 'Cannot sign in',
    status: 'open',
    category: 'account',
    appVersion: '0.1.0-beta.3',
    diagnosticCode: 'UI-7F2A',
    browserIntegration: 'ready',
    requestId: 'req-1234',
    messageCount: 1,
    unreadCount: 0,
    createdAt: '2026-08-30T09:00:00Z',
    updatedAt: '2026-08-31T10:00:00Z',
    autoClosed: false,
    canClose: true,
    canReopen: false,
    ...overrides,
  }
}

function ticketDetail(overrides: Partial<SupportTicketDetail> = {}): SupportTicketDetail {
  return {
    ...ticketSummary(),
    messages: [{ id: 'message-test', authorRole: 'user', body: 'I cannot sign in after the update.', createdAt: '2026-08-30T09:00:00Z' }],
    ...overrides,
  }
}

afterEach(() => {
  cleanup()
  support.getSupportTickets.mockReset()
  support.getSupportTicket.mockReset()
  support.closeSupportTicket.mockReset()
  support.reopenSupportTicket.mockReset()
  support.replyToSupportTicket.mockReset()
  support.submitSupportRequest.mockReset()
  support.getSupportMetadata.mockReset()
  auth.getNotificationPreferences.mockReset()
  window.history.replaceState({}, '', '/support')
})

function mockEmailExpectations(receiptEmail = true, supportReplies = true) {
  support.getSupportMetadata.mockResolvedValue({ status: 'private-beta', url: 'https://website.test.invalid/support', intake: '/v1/support/requests', attachmentsAccepted: false, receiptEmail })
  auth.getNotificationPreferences.mockResolvedValue({ betaReleases: true, supportReplies, productAnnouncements: false })
  support.getSupportTickets.mockResolvedValue([])
}

beforeEach(() => {
  sessionStorage.clear()
  mockEmailExpectations()
})

test('tells a guest that a receipt is emailed when mail is configured', async () => {
  mockEmailExpectations(true)
  render(SupportPage, { account: null })
  expect(await screen.findByText('We will email a receipt to this address. Guest requests do not receive reply email.')).toBeTruthy()
})

test('tells a signed-in requester that reply email is on and links to the setting', async () => {
  mockEmailExpectations(true, true)
  render(SupportPage, { account })
  expect(await screen.findByText('We email a receipt and each reply.', { exact: false })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Change your reply email setting' }).getAttribute('href')).toBe('/account/notifications')
})

test('tells a signed-in requester when reply email is turned off', async () => {
  mockEmailExpectations(true, false)
  render(SupportPage, { account })
  expect(await screen.findByText('We email a receipt. Reply emails are off.', { exact: false })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Change your reply email setting' }).getAttribute('href')).toBe('/account/notifications')
})

test('tells an account with no email that a recovery email only brings replies to new requests', async () => {
  mockEmailExpectations(true, true)
  render(SupportPage, { account: { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: true } })
  expect(await screen.findByText('Replies appear here in the portal. Add a recovery email to get replies to new requests by email.', { exact: false })).toBeTruthy()
})

test('says email is unavailable when the deployment has no mail configured', async () => {
  mockEmailExpectations(false)
  render(SupportPage, { account: null })
  expect(await screen.findByText('Email is unavailable on this deployment, so no receipt will be sent. Keep the reference shown after you send.')).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Change your reply email setting' })).toBeNull()
})

test('blocks secret-shaped intake and accepts a clean guest request', async () => {
  support.submitSupportRequest.mockResolvedValue({ requestId: 'req-test', status: 'open' })
  render(SupportPage, { account: null })
  expect(screen.getByText('Want a request history?')).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Email'), { target: { value: 'tester@example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Cannot sign in' } })
  const message = screen.getByLabelText('Message')
  await fireEvent.input(message, { target: { value: 'password: hunter2' } })
  expect(screen.getByText('This looks like a password-shaped value. Remove it before sending.')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send request' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(message, { target: { value: 'I cannot sign in after the update and need help.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  expect(await screen.findByText('Request req-test')).toBeTruthy()
  expect(support.submitSupportRequest).toHaveBeenCalledWith(expect.objectContaining({
    email: 'tester@example.invalid',
    subject: 'Cannot sign in',
    message: 'I cannot sign in after the update and need help.',
    category: 'general',
  }))
})

test('loads the account history and opens a conversation', async () => {
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 2 })])
  support.getSupportTicket.mockResolvedValue(ticketDetail({
    messages: [
      { id: 'message-test', authorRole: 'user', body: 'I cannot sign in after the update.', createdAt: '2026-08-30T09:00:00Z' },
      { id: 'message-staff', authorRole: 'staff', body: 'A fix is on the way.', createdAt: '2026-08-31T11:00:00Z' },
    ],
  }))
  render(SupportPage, { account })
  expect(await screen.findByLabelText('2 unread support replies')).toBeTruthy()
  expect(await screen.findByText('A fix is on the way.')).toBeTruthy()
  expect(screen.getByText('I cannot sign in after the update.')).toBeTruthy()
  expect(support.getSupportTicket).toHaveBeenCalledWith('ticket-test')
  expect(screen.getByRole('button', { name: 'Close request' })).toBeTruthy()
})

test('closes a request and offers the reopen path', async () => {
  const open = ticketDetail()
  const closed = ticketDetail({ status: 'closed', canClose: false, canReopen: true })
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValueOnce(open).mockResolvedValue(closed)
  support.closeSupportTicket.mockResolvedValue(closed)
  render(SupportPage, { account })
  await fireEvent.click(await screen.findByRole('button', { name: 'Close request' }))
  expect(support.closeSupportTicket).toHaveBeenCalledWith('ticket-test')
  expect(await screen.findByText('This request is closed. You can reopen it for 30 days, then start a new request if the problem returned.')).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Reopen request' })).toBeTruthy()
})

test('says a request closed automatically after a time without activity', async () => {
  const closed = ticketDetail({ status: 'closed', autoClosed: true, canClose: false, canReopen: true })
  support.getSupportTickets.mockResolvedValue([ticketSummary({ status: 'closed', autoClosed: true, canClose: false, canReopen: true })])
  support.getSupportTicket.mockResolvedValue(closed)
  render(SupportPage, { account })
  await fireEvent.click(await screen.findByRole('button', { name: /Cannot sign in/ }))
  expect(await screen.findByText('This request closed automatically after it had no activity for a while. You can reopen it for 30 days, then start a new request if the problem returned.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Reopen request' })).toBeTruthy()
})

test('shows the 3-business-day response expectation on the form', async () => {
  render(SupportPage, { account: null })
  expect(await screen.findByText('We aim to reply within 3 business days.')).toBeTruthy()
})

test('blocks secret-shaped replies and sends a clean follow-up', async () => {
  const replied = ticketDetail({
    status: 'waiting',
    messages: [
      { id: 'message-test', authorRole: 'user', body: 'I cannot sign in after the update.', createdAt: '2026-08-30T09:00:00Z' },
      { id: 'message-reply', authorRole: 'staff', body: 'A fix is on the way.', createdAt: '2026-08-31T11:00:00Z' },
    ],
  })
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValueOnce(ticketDetail()).mockResolvedValue(replied)
  support.replyToSupportTicket.mockResolvedValue(replied)
  render(SupportPage, { account })
  const reply = await screen.findByLabelText('Add a follow-up')
  await fireEvent.input(reply, { target: { value: 'otpauth://totp/Sesame:tester?secret=JBSWY3DPEHPK3PXP' } })
  expect(screen.getByText('This looks like an authenticator setup link. Remove it before sending.')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send follow-up' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(reply, { target: { value: 'Thanks, the new build works now.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send follow-up' }))
  expect(support.replyToSupportTicket).toHaveBeenCalledWith('ticket-test', 'Thanks, the new build works now.')
  expect(await screen.findByText('A fix is on the way.')).toBeTruthy()
})

test('prefills the Sync interest request from the query string', async () => {
  window.history.replaceState({}, '', '/support?intent=sync')
  render(SupportPage, { account: null })
  expect((screen.getByLabelText('Short title') as HTMLInputElement).value).toBe('I want Sesame Sync')
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe('I would like to use Sesame Sync when it opens. Please tell me when I can pay for it.')
  expect((screen.getByLabelText('Topic') as HTMLSelectElement).value).toBe('billing')
})

test('the Sync prefill fits the form length limits', async () => {
  window.history.replaceState({}, '', '/support?intent=sync')
  render(SupportPage, { account: null })
  const title = screen.getByLabelText('Short title') as HTMLInputElement
  const message = screen.getByLabelText('Message') as HTMLTextAreaElement
  expect(title.value.length).toBeGreaterThanOrEqual(Number(title.minLength))
  expect(title.value.length).toBeLessThanOrEqual(Number(title.maxLength))
  expect(message.value.length).toBeGreaterThanOrEqual(Number(message.minLength))
  expect(message.value.length).toBeLessThanOrEqual(Number(message.maxLength))
  expect(title.validity.valid).toBe(true)
  expect(message.validity.valid).toBe(true)
})

test('the common questions say Sync works on a server you run and that Sesame Sync is not open yet', async () => {
  render(SupportPage, { account: null })
  const question = screen.getByText('Does Sync work yet?')
  const answer = question.closest('details')?.querySelector('p')
  expect(answer?.textContent).toBe('Yes, on a server you run. Sync is in the latest desktop release and is off until you turn it on. Sesame Sync, which is Sync on our servers, is not open yet, and the roadmap has the details.')
  expect(answer?.querySelector('a')?.getAttribute('href')).toBe('https://website.test.invalid/roadmap#sync')
  const extension = screen.getByText('Is there a mobile app or browser extension?').closest('details')?.querySelector('p')
  expect(extension?.querySelector('a')?.getAttribute('href')).toBe('https://website.test.invalid/support#pair-browser')
})

test('prefills category and technical details from the query string', async () => {
  window.history.replaceState({}, '', '/support?category=bug&appVersion=0.1.0-beta.3&diagnosticCode=UI-7F2A')
  render(SupportPage, { account: null })
  expect((screen.getByLabelText('Topic') as HTMLSelectElement).value).toBe('bug')
  expect((screen.getByLabelText('App version') as HTMLInputElement).value).toBe('0.1.0-beta.3')
  expect((screen.getByLabelText('Diagnostic code') as HTMLInputElement).value).toBe('UI-7F2A')
})

test('a person with requests sees them first with the unread one open, and New request opens the form', async () => {
  support.getSupportTickets.mockResolvedValue([
    ticketSummary({ id: 'ticket-older', subject: 'Import stops halfway', unreadCount: 0 }),
    ticketSummary({ id: 'ticket-unread', subject: 'Desktop code expired', unreadCount: 1 }),
  ])
  support.getSupportTicket.mockImplementation(async (id: string) => ticketDetail({ id, subject: id === 'ticket-unread' ? 'Desktop code expired' : 'Import stops halfway' }))
  render(SupportPage, { account })
  expect(await screen.findByRole('heading', { level: 3, name: 'Desktop code expired' })).toBeTruthy()
  expect(support.getSupportTicket).toHaveBeenCalledTimes(1)
  expect(support.getSupportTicket).toHaveBeenCalledWith('ticket-unread')
  expect(screen.getByRole('button', { name: /Desktop code expired/ }).getAttribute('aria-current')).toBe('true')
  expect(screen.queryByRole('button', { name: 'Send request' })).toBeNull()
  const requests = screen.getByRole('heading', { level: 2, name: 'Your requests' })
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  const form = await screen.findByRole('heading', { level: 2, name: 'New request' })
  expect(requests.compareDocumentPosition(form) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Send request' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'New request' })).toBeNull()
})

test('a person without requests gets the form straight away', async () => {
  render(SupportPage, { account })
  expect(await screen.findByText('No requests yet.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Send request' })).toBeTruthy()
  expect(screen.queryByLabelText('Email')).toBeNull()
  expect(document.querySelector('input[type="email"]')).toBeNull()
  expect(screen.queryByRole('button', { name: 'New request' })).toBeNull()
  expect(support.getSupportTicket).not.toHaveBeenCalled()
})

test('the support page header holds only the title', async () => {
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 1 })])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  render(SupportPage, { account })
  const header = screen.getByRole('heading', { level: 1, name: 'Support' }).closest('.page-header') as HTMLElement
  await vi.waitFor(() => expect(support.getSupportTickets).toHaveBeenCalled())
  expect(header.textContent?.trim()).toBe('Support')
  expect(document.body.textContent).not.toContain(account.email)
})

test('a half written request opens the form even when the person has requests', async () => {
  sessionStorage.setItem('sesame-support-draft-v1', JSON.stringify({ category: 'bug', subject: 'Draft title', message: 'Draft text' }))
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  render(SupportPage, { account })
  expect((await screen.findByLabelText('Short title') as HTMLInputElement).value).toBe('Draft title')
})

test('View request on the receipt selects the request and moves focus to its conversation heading', async () => {
  support.getSupportTickets.mockResolvedValue([])
  support.submitSupportRequest.mockResolvedValue({ requestId: 'ticket-new' })
  render(SupportPage, { account })
  await screen.findByText('No requests yet.')
  support.getSupportTickets.mockResolvedValue([ticketSummary({ id: 'ticket-new', subject: 'Import stops halfway' })])
  support.getSupportTicket.mockResolvedValue(ticketDetail({ id: 'ticket-new', subject: 'Import stops halfway' }))
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Import stops halfway' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after the first hundred entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  const view = await screen.findByRole('button', { name: 'View request' })
  expect(support.submitSupportRequest).toHaveBeenCalledWith(expect.objectContaining({ email: account.email, subject: 'Import stops halfway' }))
  await screen.findByRole('heading', { level: 3, name: 'Import stops halfway' })
  expect(document.activeElement).not.toBe(screen.getByRole('heading', { level: 3, name: 'Import stops halfway' }))
  await fireEvent.click(view)
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 3, name: 'Import stops halfway' })))
  expect(support.getSupportTicket).toHaveBeenLastCalledWith('ticket-new')
  expect(screen.getByRole('button', { name: /Import stops halfway/ }).getAttribute('aria-current')).toBe('true')
})

test('a late response for the automatically opened request does not replace a newer selection or clear its draft reply', async () => {
  let resolveFirst!: (ticket: SupportTicketDetail) => void
  support.getSupportTickets.mockResolvedValue([
    ticketSummary({ id: 'ticket-unread', subject: 'Desktop code expired', unreadCount: 1 }),
    ticketSummary({ id: 'ticket-older', subject: 'Import stops halfway', unreadCount: 0 }),
  ])
  support.getSupportTicket.mockImplementation((id: string) => id === 'ticket-unread'
    ? new Promise<SupportTicketDetail>((resolve) => { resolveFirst = resolve })
    : Promise.resolve(ticketDetail({ id, subject: 'Import stops halfway' })))
  render(SupportPage, { account })
  await vi.waitFor(() => expect(support.getSupportTicket).toHaveBeenCalledWith('ticket-unread'))
  await fireEvent.click(screen.getByRole('button', { name: /Import stops halfway/ }))
  const reply = await screen.findByLabelText('Add a follow-up') as HTMLTextAreaElement
  await fireEvent.input(reply, { target: { value: 'The import still stops after the update.' } })
  resolveFirst(ticketDetail({ id: 'ticket-unread', subject: 'Desktop code expired' }))
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByRole('heading', { level: 3, name: 'Import stops halfway' })).toBeTruthy()
  expect(screen.queryByRole('heading', { level: 3, name: 'Desktop code expired' })).toBeNull()
  expect((screen.getByLabelText('Add a follow-up') as HTMLTextAreaElement).value).toBe('The import still stops after the update.')
  expect(screen.getByRole('button', { name: /Import stops halfway/ }).getAttribute('aria-current')).toBe('true')
  expect(screen.queryByText('Loading request…')).toBeNull()
})

test.each(['/support?category=billing#new-request', '/support#new-request'])('a new request at %s keeps focus when ticket history arrives', async (path) => {
  window.history.replaceState({}, '', path)
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 1 })])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  render(SupportPage, { account })
  await screen.findByRole('button', { name: /Cannot sign in/ })
  expect(support.getSupportTicket).not.toHaveBeenCalled()
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'New request' }))
  expect(document.activeElement?.id).toBe(window.location.hash.slice(1))
  expect((screen.getByLabelText('Topic') as HTMLSelectElement).value).toBe(path.includes('billing') ? 'billing' : 'general')
  expect(window.location.search).toBe('')
  expect(support.submitSupportRequest).not.toHaveBeenCalled()
})

test.each(['category=account', 'category=billing&intent=sync'])('a link with %s preserves the unfinished request', (query) => {
  const draft = { category: 'bug', subject: 'Import stops', message: 'The import stops after three entries.' }
  sessionStorage.setItem('sesame-support-draft-v1', JSON.stringify(draft))
  window.history.replaceState({}, '', '/support?' + query + '#new-request')
  render(SupportPage, { account: null })
  expect(screen.getByText(/We kept your unfinished request/)).toBeTruthy()
  expect((screen.getByLabelText('Topic') as HTMLSelectElement).value).toBe(draft.category)
  expect((screen.getByLabelText('Short title') as HTMLInputElement).value).toBe(draft.subject)
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe(draft.message)
  expect(JSON.parse(sessionStorage.getItem('sesame-support-draft-v1')!)).toEqual(draft)
})

test('the mobile suggestion and common question agree on Android availability', async () => {
  render(SupportPage, { account: null })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Is there an Android app?' } })
  expect(screen.getByText('Is there a mobile app or browser extension?').closest('details')?.textContent).toContain('The Android app is in closed testing.')
  expect(screen.getByRole('heading', { name: 'Sesame for Android' }).closest('article')?.textContent).toContain('The Android app is in closed testing.')
})
