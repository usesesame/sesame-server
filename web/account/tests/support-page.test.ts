import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { SupportTicketDetail, SupportTicketSummary } from '../src/lib/support'

const support = vi.hoisted(() => ({
  getSupportTickets: vi.fn(),
  getSupportTicket: vi.fn(),
  markSupportRead: vi.fn(),
  closeSupportTicket: vi.fn(),
  reopenSupportTicket: vi.fn(),
  replyToSupportTicket: vi.fn(),
  submitSupportRequest: vi.fn(),
  getSupportMetadata: vi.fn(),
}))

const auth = vi.hoisted(() => ({
  getAccountDownloads: vi.fn(async (): Promise<{ version: string }[]> => []),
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
  support.markSupportRead.mockReset()
  support.closeSupportTicket.mockReset()
  support.reopenSupportTicket.mockReset()
  support.replyToSupportTicket.mockReset()
  support.submitSupportRequest.mockReset()
  support.getSupportMetadata.mockReset()
  auth.getNotificationPreferences.mockReset()
  window.history.replaceState({}, '', '/support')
})

async function openRequest(name = /Cannot sign in/) {
  await fireEvent.click(await screen.findByRole('button', { name }))
}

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
  expect(await screen.findByText('We will email a receipt to this address. Guest requests do not receive reply email.', { exact: false })).toBeTruthy()
})

test('tells a signed-in requester that reply email is on and links to the setting', async () => {
  mockEmailExpectations(true, true)
  render(SupportPage, { account })
  expect(await screen.findByText('We email a receipt and each reply.', { exact: false })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Change your reply email setting' }).getAttribute('href')).toBe('/account')
})

test('tells a signed-in requester when reply email is turned off', async () => {
  mockEmailExpectations(true, false)
  render(SupportPage, { account })
  expect(await screen.findByText('We email a receipt. Reply emails are off.', { exact: false })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Change your reply email setting' }).getAttribute('href')).toBe('/account')
})

test('tells an account with no email that a recovery email only brings replies to new requests', async () => {
  mockEmailExpectations(true, true)
  render(SupportPage, { account: { id: 'account-named', username: 'ada', emailVerified: false, ready: true, betaAccess: true } })
  expect(await screen.findByText('Replies appear here in the portal. Add a recovery email to get replies to new requests by email.', { exact: false })).toBeTruthy()
})

test('says email is unavailable when the deployment has no mail configured', async () => {
  mockEmailExpectations(false)
  render(SupportPage, { account: null })
  expect(await screen.findByText('Email is unavailable on this deployment, so no receipt will be sent. Keep the reference shown after you send.', { exact: false })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Change your reply email setting' })).toBeNull()
})

test('blocks secret-shaped intake and accepts a clean guest request', async () => {
  support.submitSupportRequest.mockResolvedValue({ requestId: 'req-test', status: 'open' })
  render(SupportPage, { account: null })
  expect(screen.getByText('Sign in to keep your requests in one place.')).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Email'), { target: { value: 'tester@example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Cannot sign in' } })
  const message = screen.getByLabelText('Message')
  await fireEvent.input(message, { target: { value: 'password: hunter2' } })
  expect(screen.getByText('This looks like a password-shaped value. Remove it before sending.')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send request' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(message, { target: { value: 'I cannot sign in after the update and need help.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  expect(await screen.findByText('Request req-test', { exact: false })).toBeTruthy()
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
  expect((await screen.findByRole('button', { name: /Cannot sign in/ })).textContent).toContain('New reply')
  expect(support.getSupportTicket).not.toHaveBeenCalled()
  await openRequest()
  expect(await screen.findByText('A fix is on the way.')).toBeTruthy()
  expect(screen.getByText('I cannot sign in after the update.')).toBeTruthy()
  expect(support.getSupportTicket).toHaveBeenCalledWith('ticket-test')
  expect(screen.getByRole('button', { name: 'Close request' })).toBeTruthy()
})

test('closes a request and restores its reply box on reopen', async () => {
  const open = ticketDetail()
  const closed = ticketDetail({ status: 'closed', canClose: false, canReopen: true })
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValueOnce(open).mockResolvedValue(closed)
  support.closeSupportTicket.mockResolvedValue(closed)
  support.reopenSupportTicket.mockResolvedValue(open)
  render(SupportPage, { account })
  await openRequest()
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  await fireEvent.click(await screen.findByRole('button', { name: 'Close request' }))
  expect(support.closeSupportTicket).toHaveBeenCalledWith('ticket-test')
  expect(await screen.findByText('This request is closed. You can reopen it within 30 days of closing.')).toBeTruthy()
  expect(screen.queryByLabelText('Reply')).toBeNull()
  await fireEvent.click(await screen.findByRole('button', { name: 'Reopen request' }))
  expect(support.reopenSupportTicket).toHaveBeenCalledWith('ticket-test')
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('One more detail')
  expect(await screen.findByRole('button', { name: 'Close request' })).toBeTruthy()
})

test('says a request closed automatically after a time without activity', async () => {
  const closed = ticketDetail({ status: 'closed', autoClosed: true, canClose: false, canReopen: true })
  support.getSupportTickets.mockResolvedValue([ticketSummary({ status: 'closed', autoClosed: true, canClose: false, canReopen: true })])
  support.getSupportTicket.mockResolvedValue(closed)
  render(SupportPage, { account })
  await fireEvent.click(await screen.findByRole('button', { name: /Cannot sign in/ }))
  expect(await screen.findByText('This request closed by itself after a period without messages. You can reopen it within 30 days of closing.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Reopen request' })).toBeTruthy()
})

test('shows the 3-business-day response expectation on the form', async () => {
  render(SupportPage, { account: null })
  expect(await screen.findByText('We aim to reply within 3 business days.', { exact: false })).toBeTruthy()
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
  await openRequest()
  const reply = await screen.findByLabelText('Reply')
  await fireEvent.input(reply, { target: { value: 'otpauth://totp/Sesame:tester?secret=JBSWY3DPEHPK3PXP' } })
  expect(screen.getByText('This looks like an authenticator setup link. Remove it before sending.')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send reply' }) as HTMLButtonElement).disabled).toBe(true)
  await fireEvent.input(reply, { target: { value: 'Thanks, the new build works now.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send reply' }))
  expect(support.replyToSupportTicket).toHaveBeenCalledWith('ticket-test', 'Thanks, the new build works now.')
  expect(await screen.findByText('A fix is on the way.')).toBeTruthy()
})

test('prefills the Sync interest request from the query string', async () => {
  window.history.replaceState({}, '', '/support?intent=sync')
  render(SupportPage, { account: null })
  expect((screen.getByLabelText('Short title') as HTMLInputElement).value).toBe('I want Sesame Sync')
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe('I would like to use Sesame Sync when it opens. Please tell me when I can pay for it.')
  expect((screen.getByLabelText('Topic') as HTMLButtonElement).value).toBe('billing')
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
  expect((screen.getByLabelText('Topic') as HTMLButtonElement).value).toBe('bug')
  expect((screen.getByLabelText('App version') as HTMLInputElement).value).toBe('0.1.0-beta.3')
  expect((screen.getByLabelText('Diagnostic code') as HTMLInputElement).value).toBe('UI-7F2A')
})

test('a person with requests sees the list first with the new reply marked, and New request opens the form', async () => {
  support.getSupportTickets.mockResolvedValue([
    ticketSummary({ id: 'ticket-older', subject: 'Import stops halfway', unreadCount: 0 }),
    ticketSummary({ id: 'ticket-unread', subject: 'Desktop code expired', unreadCount: 1 }),
  ])
  support.getSupportTicket.mockImplementation(async (id: string) => ticketDetail({ id, subject: id === 'ticket-unread' ? 'Desktop code expired' : 'Import stops halfway' }))
  render(SupportPage, { account })
  expect((await screen.findByRole('button', { name: /Desktop code expired/ })).textContent).toContain('New reply')
  expect(screen.getByRole('button', { name: /Import stops halfway/ }).textContent).toContain('Open')
  expect(support.getSupportTicket).not.toHaveBeenCalled()
  expect(document.querySelector('.support-thread')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send request' })).toBeNull()
  expect(screen.getByRole('heading', { level: 2, name: 'Your requests' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 2, name: 'New request' })))
  expect(screen.queryByRole('heading', { level: 2, name: 'Your requests' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Send request' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'New request' })).toBeNull()
})

test('a person without requests gets the form straight away', async () => {
  render(SupportPage, { account })
  expect(await screen.findByRole('button', { name: 'Send request' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'All requests' })).toBeNull()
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
  await screen.findByLabelText('Short title')
  support.getSupportTickets.mockResolvedValue([ticketSummary({ id: 'ticket-new', subject: 'Import stops halfway' })])
  support.getSupportTicket.mockResolvedValue(ticketDetail({ id: 'ticket-new', subject: 'Import stops halfway' }))
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Import stops halfway' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after the first hundred entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  const view = await screen.findByRole('button', { name: 'View request' })
  expect(support.submitSupportRequest).toHaveBeenCalledWith(expect.objectContaining({ email: account.email, subject: 'Import stops halfway' }))
  expect(screen.queryByRole('heading', { level: 3, name: 'Import stops halfway' })).toBeNull()
  expect(support.getSupportTicket).not.toHaveBeenCalled()
  await fireEvent.click(view)
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 3, name: 'Import stops halfway' })))
  expect(support.getSupportTicket).toHaveBeenLastCalledWith('ticket-new')
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect(await screen.findByRole('button', { name: /Import stops halfway/ })).toBeTruthy()
})

test('a slow answer for a request that was left does not replace the one opened after it', async () => {
  let resolveFirst!: (ticket: SupportTicketDetail) => void
  support.getSupportTickets.mockResolvedValue([ticketSummary({ id: 'slow', subject: 'Desktop code expired' }), ticketSummary({ id: 'older', subject: 'Import stops halfway' })])
  support.getSupportTicket.mockImplementation((id: string) => id === 'slow'
    ? new Promise<SupportTicketDetail>((resolve) => { resolveFirst = resolve })
    : Promise.resolve(ticketDetail({ id, subject: 'Import stops halfway' })))
  render(SupportPage, { account })
  await openRequest(/Desktop code expired/)
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  await openRequest(/Import stops halfway/)
  const reply = await screen.findByLabelText('Reply') as HTMLTextAreaElement
  await fireEvent.input(reply, { target: { value: 'The import still stops after the update.' } })
  resolveFirst(ticketDetail({ id: 'slow', subject: 'Desktop code expired' }))
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByRole('heading', { level: 3, name: 'Import stops halfway' })).toBeTruthy()
  expect(reply.value).toBe('The import still stops after the update.')
})

test.each([['a request', /Cannot sign in/, 'support-thread-title'], ['the form', 'New request', 'new-request']])('Back returns from %s to the list, and the browser keeps its earlier pages', async (_, name, title) => {
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  render(SupportPage, { account })
  await screen.findByRole('button', { name: 'New request' })
  const pages = window.history.length
  for (const leave of [() => window.history.back(), () => screen.getByRole('button', { name: 'All requests' }).click()]) {
    await fireEvent.click(screen.getByRole('button', { name }))
    await vi.waitFor(() => expect(document.activeElement?.id).toBe(title))
    leave()
    await vi.waitFor(() => expect(document.activeElement?.id).toBe('support-requests-heading'))
    expect(window.history.state?.supportView).toBeUndefined()
  }
  expect(window.history.length).toBeLessThanOrEqual(pages + 1)
})

test('Back waits while a reply is being sent, and a refusal keeps the text', async () => {
  let refuse!: (reason: Error) => void
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  support.replyToSupportTicket.mockReturnValue(new Promise((_, reject) => { refuse = reject }))
  render(SupportPage, { account })
  await openRequest()
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send reply' }))
  const moved = new Promise((done) => window.addEventListener('popstate', done, { once: true }))
  window.history.back()
  await moved
  refuse(new Error('Your reply could not be sent.'))
  expect(await screen.findByText('Your reply could not be sent.')).toBeTruthy()
  expect((screen.getByLabelText('Reply') as HTMLTextAreaElement).value).toBe('One more detail')
  window.history.back()
  expect(await screen.findByRole('heading', { name: 'Your requests' })).toBeTruthy()
})

test.each(['its receipt', 'a related request'])('Back from a request opened through %s returns to the list and keeps the reply', async (from) => {
  window.history.replaceState({}, '', '/support#new-request')
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  support.submitSupportRequest.mockResolvedValue({ requestId: 'ticket-test' })
  render(SupportPage, { account })
  await screen.findByRole('button', { name: 'All requests' })
  if (from === 'its receipt') {
    await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Cannot sign in' } })
    await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'I cannot sign in after the update.' } })
    await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
    await fireEvent.click(await screen.findByRole('button', { name: 'View request' }))
  } else {
    await fireEvent.click(screen.getByLabelText('Topic'))
    await fireEvent.click(screen.getByRole('menuitemradio', { name: /Account/ }))
    await fireEvent.click(await screen.findByRole('button', { name: 'Open request' }))
  }
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  expect(window.history.state?.supportView).toBe(true)
  window.history.back()
  expect(await screen.findByRole('heading', { name: 'Your requests' })).toBeTruthy()
  await openRequest()
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('One more detail')
})

test.each(['Send reply', 'Close request'])('an older copy of the conversation cannot replace the one after %s', async (action) => {
  const updated = ticketDetail({ messages: [{ id: 'm9', authorRole: 'user', body: 'One more detail', createdAt: '2026-09-02T10:00:00Z' }] })
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  support.replyToSupportTicket.mockResolvedValue(updated)
  support.closeSupportTicket.mockResolvedValue(updated)
  render(SupportPage, { account })
  await openRequest()
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  let finish!: (value: SupportTicketDetail) => void
  support.getSupportTicket.mockReturnValueOnce(new Promise((resolve) => { finish = resolve }))
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.waitFor(() => expect(support.getSupportTicket).toHaveBeenCalledTimes(2))
  await fireEvent.click(screen.getByRole('button', { name: action }))
  await screen.findByText('One more detail', { selector: 'p' })
  finish(ticketDetail())
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.getByText('One more detail', { selector: 'p' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect((await screen.findByRole('button', { name: /Cannot sign in/ }) as HTMLButtonElement).disabled).toBe(false)
})

test.each(['/support?category=billing#new-request', '/support#new-request'])('a new request at %s keeps focus when ticket history arrives', async (path) => {
  window.history.replaceState({}, '', path)
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 1 })])
  support.getSupportTicket.mockResolvedValue(ticketDetail())
  render(SupportPage, { account })
  await screen.findByRole('button', { name: 'All requests' })
  expect(support.getSupportTicket).not.toHaveBeenCalled()
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'New request' }))
  expect(document.activeElement?.id).toBe(window.location.hash.slice(1))
  expect((screen.getByLabelText('Topic') as HTMLButtonElement).value).toBe(path.includes('billing') ? 'billing' : 'general')
  expect(window.location.search).toBe('')
  expect(support.submitSupportRequest).not.toHaveBeenCalled()
})

test.each(['category=account', 'category=billing&intent=sync'])('a link with %s preserves the unfinished request', (query) => {
  const draft = { category: 'bug', subject: 'Import stops', message: 'The import stops after three entries.' }
  sessionStorage.setItem('sesame-support-draft-v1', JSON.stringify(draft))
  window.history.replaceState({}, '', '/support?' + query + '#new-request')
  render(SupportPage, { account: null })
  expect(screen.getByText(/We kept your unfinished request/)).toBeTruthy()
  expect((screen.getByLabelText('Topic') as HTMLButtonElement).value).toBe(draft.category)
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

test('replies and an unfinished request are kept while moving between them', async () => {
  support.getSupportTickets.mockResolvedValue([ticketSummary(), ticketSummary({ id: 'other', subject: 'Tablet setup' })])
  support.getSupportTicket.mockImplementation(async (id: string) => ticketDetail({ id }))
  render(SupportPage, { account })
  const toList = async () => {
    await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
    await screen.findByRole('heading', { name: 'Your requests' })
  }
  await openRequest()
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'My first reply' } })
  await toList()
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  expect(screen.queryByLabelText('Reply')).toBeNull()
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Another question' } })
  await toList()
  await openRequest(/Tablet setup/)
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('')
  await toList()
  await openRequest()
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('My first reply')
  await toList()
  await fireEvent.click(screen.getByRole('button', { name: 'Continue draft' }))
  expect((screen.getByLabelText('Short title') as HTMLInputElement).value).toBe('Another question')
})

test('the topic menu supports keyboard selection and Escape', async () => {
  render(SupportPage)
  const topic = screen.getByLabelText('Topic')
  await fireEvent.keyDown(topic, { key: 'ArrowDown' })
  const first = screen.getByRole('menuitemradio', { name: 'General' })
  expect(document.activeElement).toBe(first)
  await fireEvent.keyDown(first, { key: 'End' })
  const bug = screen.getByRole('menuitemradio', { name: 'Bug report' })
  expect(document.activeElement).toBe(bug)
  await fireEvent.keyDown(bug, { key: 'Escape' })
  expect(document.activeElement).toBe(topic)
  expect(screen.queryByRole('menu')).toBeNull()
  await fireEvent.click(topic)
  await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Browser extension' }))
  expect(topic.textContent).toContain('Browser extension')
  expect(document.activeElement).toBe(topic)
})

test('a late conversation cannot take over a new request', async () => {
  let finish!: (value: SupportTicketDetail) => void
  support.getSupportTickets.mockResolvedValue([ticketSummary()])
  support.getSupportTicket.mockReturnValue(new Promise<SupportTicketDetail>(resolve => { finish = resolve }))
  render(SupportPage, { account })
  await openRequest()
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  finish(ticketDetail())
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(screen.queryByLabelText('Reply')).toBeNull()
  expect(screen.getByLabelText('Short title')).toBeTruthy()
})

test('an expired request points to a new request without promising a reopen', async () => {
  support.getSupportTickets.mockResolvedValue([ticketSummary({ status: 'closed' })])
  support.getSupportTicket.mockResolvedValue(ticketDetail({ status: 'closed', canClose: false, canReopen: false }))
  render(SupportPage, { account })
  await openRequest()
  expect(await screen.findByText(/Start a new request if you still need help/)).toBeTruthy()
  expect(screen.queryByText(/reopen/i)).toBeNull()
})

test('sending twice creates one request and a failed refresh keeps its receipt', async () => {
  support.getSupportTickets.mockResolvedValueOnce([]).mockRejectedValue(new Error('History unavailable'))
  let finish!: () => void
  support.submitSupportRequest.mockReturnValue(new Promise(resolve => { finish = () => resolve({ requestId: 'ref-test' }) }))
  render(SupportPage, { account })
  await fireEvent.input(await screen.findByLabelText('Short title'), { target: { value: 'Import fails' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after three entries.' } })
  const form = screen.getByLabelText('Short title').closest('form')!
  await fireEvent.submit(form)
  await fireEvent.submit(form)
  expect(support.submitSupportRequest).toHaveBeenCalledTimes(1)
  finish()
  await screen.findByText('History unavailable')
  expect(screen.getByText('Request ref-test', { exact: false })).toBeTruthy()
  expect(screen.queryByLabelText('Short title')).toBeNull()
  support.getSupportTicket.mockResolvedValue(ticketDetail({ id: 'ref-test', subject: 'Import fails' }))
  await fireEvent.click(screen.getByRole('button', { name: 'View request' }))
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Import fails' })))
  expect(screen.getByLabelText('Reply')).toBeTruthy()
})

test('a late history failure and retry keep the conversation opened from a receipt', async () => {
  let rejectHistory!: (reason: Error) => void
  support.getSupportTickets.mockRejectedValueOnce(new Error('Initial history unavailable'))
    .mockImplementationOnce(() => new Promise((_, reject) => { rejectHistory = reject }))
    .mockResolvedValue([ticketSummary({ unreadCount: 1 }), ticketSummary({ id: 'new', subject: 'Import fails' })])
  support.submitSupportRequest.mockResolvedValue({ requestId: 'new' })
  support.getSupportTicket.mockImplementation(async (id: string) => id === 'new'
    ? ticketDetail({ id, subject: 'Import fails' }) : ticketDetail())
  render(SupportPage, { account })
  await fireEvent.input(await screen.findByLabelText('Short title'), { target: { value: 'Import fails' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after three entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'View request' }))
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'A new detail' } })
  rejectHistory(new Error('History still unavailable'))
  await screen.findByText('History still unavailable')
  expect(screen.getByRole('heading', { name: 'Import fails' })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await vi.waitFor(() => expect(screen.queryByText('History still unavailable')).toBeNull())
  expect(support.getSupportTicket).not.toHaveBeenCalledWith('ticket-test')
  expect((screen.getByLabelText('Reply') as HTMLTextAreaElement).value).toBe('A new detail')
})

test('browser status and a manually entered version survive a failed send and clear on success', async () => {
  window.history.replaceState({}, '', '/support?category=browser_helper&browserIntegration=ready#new-request')
  support.submitSupportRequest.mockRejectedValueOnce(new Error('Please try again.')).mockResolvedValueOnce({ requestId: 'ref-new' })
  render(SupportPage, { account })
  await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'New request' })))
  const setup = screen.getByLabelText('Browser autofill setup')
  expect(setup.textContent).toContain('No repair needed')
  await fireEvent.click(setup)
  await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Needs repair' }))
  await fireEvent.input(screen.getByLabelText('App version'), { target: { value: '1.1.2' } })
  await fireEvent.input(screen.getByLabelText('Diagnostic code'), { target: { value: 'UI-EXAMPLE' } })
  await fireEvent.input(screen.getByLabelText('Request ID'), { target: { value: 'req-example' } })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Pairing trouble' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'My browser cannot find the app.' } })
  expect(JSON.parse(sessionStorage.getItem('sesame-support-draft-v1')!)).toEqual({
    category: 'browser_helper', subject: 'Pairing trouble', message: 'My browser cannot find the app.',
  })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await screen.findByText('Please try again.')
  expect((screen.getByLabelText('App version') as HTMLInputElement).value).toBe('1.1.2')
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  expect(support.submitSupportRequest).toHaveBeenLastCalledWith(expect.objectContaining({
    browserIntegration: 'needsRepair', category: 'browser_helper', appVersion: '1.1.2',
  }))
  await fireEvent.click(await screen.findByRole('button', { name: 'Send another request' }))
  expect((screen.getByLabelText('App version') as HTMLInputElement).value).toBe('')
  expect(screen.queryByLabelText('Browser autofill setup')).toBeNull()
})

test('version choices only load on demand and never overwrite a typed version', async () => {
  const fetch = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(null, { status: 503 }))
  try {
    auth.getAccountDownloads.mockClear()
    let finish!: () => void
    auth.getAccountDownloads.mockReturnValueOnce(new Promise(resolve => {
      finish = () => resolve([{ version: '2.1.0' }])
    }))
    render(SupportPage, { account })
    await screen.findByLabelText('Short title')
    expect(auth.getAccountDownloads).not.toHaveBeenCalled()
    const field = screen.getByLabelText('App version') as HTMLInputElement
    const details = field.closest('details')!
    await fireEvent.click(details.querySelector('summary')!)
    await vi.waitFor(() => expect(auth.getAccountDownloads).toHaveBeenCalledTimes(1))
    await fireEvent.input(field, { target: { value: '1.0.2' } })
    finish()
    const suggestion = await screen.findByRole('button', { name: '2.1.0' })
    expect(field.value).toBe('1.0.2')
    await fireEvent.click(suggestion)
    expect(field.value).toBe('2.1.0')
    expect(auth.getAccountDownloads).toHaveBeenCalledTimes(1)
  } finally {
    fetch.mockRestore()
  }
})

test.each(['success', 'failure'])('an older history %s cannot replace the list refreshed after sending', async (result) => {
  window.history.replaceState({}, '', '/support#new-request')
  let finish!: () => void
  support.getSupportTickets.mockImplementationOnce(() => new Promise((resolve, reject) => {
    finish = () => result === 'success' ? resolve([]) : reject(new Error('Old history error'))
  })).mockResolvedValue([ticketSummary({ id: 'new', subject: 'Import fails' })])
  support.submitSupportRequest.mockResolvedValue({ requestId: 'new' })
  render(SupportPage, { account })
  await fireEvent.input(screen.getByLabelText('Short title'), { target: { value: 'Import fails' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after three entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await screen.findByRole('button', { name: 'All requests' })
  finish()
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(screen.queryByText('Old history error')).toBeNull()
  expect(screen.getByText('Request new', { exact: false })).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect(await screen.findByRole('button', { name: /Import fails/ })).toBeTruthy()
})

test('only a displayed conversation acknowledges its latest staff reply', async () => {
  const staff = { id: 'm1', authorRole: 'staff' as const, body: 'Try the update.', createdAt: '2026-09-01T10:00:00Z' }
  const detail = ticketDetail({ unreadCount: 2, messages: [staff, { ...staff, id: 'm2', body: 'Please retry.' }] })
  let finish!: (value: SupportTicketDetail) => void
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 2 })])
  support.getSupportTicket.mockImplementationOnce(() => new Promise(resolve => { finish = resolve })).mockResolvedValue(detail)
  support.markSupportRead.mockImplementation(async () => {
    expect(screen.getByText('Please retry.')).toBeTruthy()
  })
  render(SupportPage, { account })
  await openRequest()
  await fireEvent.click(screen.getByRole('button', { name: 'New request' }))
  finish(detail)
  await new Promise(resolve => setTimeout(resolve, 0))
  expect(support.markSupportRead).not.toHaveBeenCalled()
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  await openRequest()
  await vi.waitFor(() => expect(support.markSupportRead).toHaveBeenCalledWith('ticket-test', 'm2'))
  expect(support.markSupportRead).toHaveBeenCalledTimes(1)
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect((await screen.findByRole('button', { name: /Cannot sign in/ })).textContent).not.toContain('New reply')
})

test('a background tab waits for the conversation to become visible', async () => {
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  try {
    support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 1 })])
    support.getSupportTicket.mockResolvedValue(ticketDetail({ unreadCount: 1, messages: [
      { id: 'm1', authorRole: 'staff', body: 'Try the update.', createdAt: '2026-09-01T10:00:00Z' },
    ] }))
    render(SupportPage, { account })
    await openRequest()
    await screen.findByText('Try the update.')
    expect(support.markSupportRead).not.toHaveBeenCalled()
    hidden.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.waitFor(() => expect(support.markSupportRead).toHaveBeenCalledWith('ticket-test', 'm1'))
  } finally {
    hidden.mockRestore()
  }
})

test('a failed acknowledgment leaves the reply visible and unread', async () => {
  support.getSupportTickets.mockResolvedValue([ticketSummary({ unreadCount: 1 })])
  support.getSupportTicket.mockResolvedValue(ticketDetail({ unreadCount: 1, messages: [
    { id: 'm1', authorRole: 'staff', body: 'Try the update.', createdAt: '2026-09-01T10:00:00Z' },
  ] }))
  support.markSupportRead.mockRejectedValue(new Error('Offline'))
  render(SupportPage, { account })
  await openRequest()
  await vi.waitFor(() => expect(support.markSupportRead).toHaveBeenCalledTimes(1))
  expect(screen.getByText('Try the update.')).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect((await screen.findByRole('button', { name: /Cannot sign in/ })).textContent).toContain('New reply')
})

test('without a list, a sent request and its reply can still be reached, and the failure is shown', async () => {
  support.getSupportTickets.mockRejectedValue(new Error('History unavailable'))
  support.submitSupportRequest.mockResolvedValue({ requestId: 'new' })
  support.getSupportTicket.mockResolvedValue(ticketDetail({ id: 'new', subject: 'Import fails' }))
  render(SupportPage, { account })
  await fireEvent.input(await screen.findByLabelText('Short title'), { target: { value: 'Import fails' } })
  await fireEvent.input(screen.getByLabelText('Message'), { target: { value: 'The import stops after three entries.' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await fireEvent.click(await screen.findByRole('button', { name: 'View request' }))
  await fireEvent.input(await screen.findByLabelText('Reply'), { target: { value: 'One more detail' } })
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  await openRequest(/Import fails/)
  expect((await screen.findByLabelText('Reply') as HTMLTextAreaElement).value).toBe('One more detail')
  await fireEvent.click(screen.getByRole('button', { name: 'All requests' }))
  expect((await screen.findByRole('alert')).textContent).toContain('History unavailable')
  expect(screen.getByRole('button', { name: /Import fails/ })).toBeTruthy()
})

test('clearing a prefilled browser status keeps focus on its trigger', async () => {
  window.history.replaceState({}, '', '/support?browserIntegration=ready')
  render(SupportPage)
  const trigger = screen.getByLabelText('Browser autofill setup')
  await fireEvent.click(trigger)
  await fireEvent.click(screen.getByRole('menuitemradio', { name: 'Not checked' }))
  expect(document.activeElement).toBe(trigger)
  expect(trigger.textContent).toContain('Not checked')
})

test('reopening technical details retries unavailable feeds and retains previous suggestions', async () => {
  let round = 0
  const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async url => {
    const platform = String(url).endsWith('windows') ? 'windows' : 'linux'
    if (round === 1 && platform === 'windows') return Response.json({ available: true, platform, version: '1.0.0' })
    if (round === 2 && platform === 'linux') return Response.json({ available: true, platform, version: '1.0.1' })
    return new Response(null, { status: 503 })
  })
  try {
    render(SupportPage)
    const field = screen.getByLabelText('App version') as HTMLInputElement
    const details = field.closest('details')!
    const toggle = details.querySelector('summary')!
    await fireEvent.click(toggle)
    await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
    await fireEvent.input(field, { target: { value: '0.9.0' } })
    for (const version of ['1.0.0', '1.0.1']) {
      round++
      await fireEvent.click(toggle)
      await fireEvent.click(toggle)
      await screen.findByRole('button', { name: version })
    }
    expect(screen.getByRole('button', { name: '1.0.0' })).toBeTruthy()
    expect(field.value).toBe('0.9.0')
  } finally {
    fetch.mockRestore()
  }
})

test.each(['Diagnostic code', 'Request ID'])('invalid %s links are ignored and edits reopen technical details', async label => {
  window.history.replaceState({}, '', '/support?diagnosticCode=_abc&requestId=-abc')
  render(SupportPage)
  const input = screen.getByLabelText(label) as HTMLInputElement
  expect(input.value).toBe('')
  const details = input.closest('details')!
  await fireEvent.input(input, { target: { value: '-bad' } })
  await fireEvent.invalid(input)
  expect(details.open).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain(label)
  await fireEvent.click(details.querySelector('summary')!)
  expect(details.open).toBe(false)
  await fireEvent.invalid(input)
  expect(details.open).toBe(true)
  expect(document.activeElement).toBe(input)
})
