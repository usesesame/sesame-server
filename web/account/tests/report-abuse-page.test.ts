import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

vi.mock('../src/lib/runtime-config', () => ({ siteOrigin: 'https://website.test.invalid', apiBaseURL: 'https://api.test.invalid' }))

import { ABUSE_KINDS } from '../src/lib/abuse'
import ReportAbusePage from '../src/pages/ReportAbusePage.svelte'

const fetchMock = vi.fn()

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

async function choose(kind: string) {
  const label = ABUSE_KINDS.find((option) => option.value === kind)!.label
  await fireEvent.click(screen.getByRole('button', { name: 'What happened' }))
  await fireEvent.click(screen.getByRole('menuitemradio', { name: label }))
}

async function fill(kind = 'phishing') {
  await fireEvent.input(screen.getByLabelText('Your email'), { target: { value: 'reporter@example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Address you are reporting'), { target: { value: 'sender@mail.example.invalid' } })
  await choose(kind)
  await fireEvent.input(screen.getByLabelText('Details'), { target: { value: 'It asked for my bank login on a fake page.' } })
  await fireEvent.click(screen.getByLabelText(/I confirm in good faith/))
}

test('sends a report with a proof of work and shows the reference', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: true, challenge: 'v1.abuse-report.fixture', bits: 4 })
    return jsonResponse({ reference: 'ticket-fixture' }, 202)
  })
  render(ReportAbusePage)
  await fireEvent.input(screen.getByLabelText(/^Your name/), { target: { value: 'Alex Rivera' } })
  await fill()
  await fireEvent.input(screen.getByLabelText(/^Message headers/), { target: { value: 'Received: from mail.example.invalid' } })
  await fireEvent.click(screen.getByRole('button', { name: 'Send report' }))
  await waitFor(() => expect(screen.getByRole('heading', { name: 'Report ticket-fixture received' })).toBeTruthy())
  const [, challengeInit] = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/v1/auth/work-challenge'))!
  expect(JSON.parse(String(challengeInit.body))).toEqual({ purpose: 'abuse-report' })
  const [, init] = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/v1/abuse/reports'))!
  const body = JSON.parse(String(init.body))
  expect(body).toMatchObject({
    name: 'Alex Rivera',
    email: 'reporter@example.invalid', reportedAddress: 'sender@mail.example.invalid', kind: 'phishing',
    details: 'It asked for my bank login on a fake page.', headers: 'Received: from mail.example.invalid',
    bonaFide: true,
  })
  expect(body.work.challenge).toBe('v1.abuse-report.fixture')
})

test('announces the warning against pasting images for child abuse reports', async () => {
  render(ReportAbusePage)
  expect(screen.queryByText(/Don't paste or attach images/)).toBeNull()
  await choose('child_abuse')
  const note = screen.getByText(/Don't paste or attach images/)
  expect(note.closest('[aria-live="polite"]')).not.toBeNull()
})

test('fills a signed-in email once and lets the person clear it', async () => {
  render(ReportAbusePage, { account: { id: 'acct-fixture', email: 'owner@example.invalid' } as never })
  const field = screen.getByLabelText('Your email') as HTMLInputElement
  expect(field.value).toBe('owner@example.invalid')
  await fireEvent.input(field, { target: { value: '' } })
  expect(field.value).toBe('')
})

test('fills the email when the account loads after the page and never refills it', async () => {
  const page = render(ReportAbusePage)
  const field = screen.getByLabelText('Your email') as HTMLInputElement
  expect(field.value).toBe('')
  await page.rerender({ account: { id: 'acct-fixture', email: 'owner@example.invalid' } as never })
  expect(field.value).toBe('owner@example.invalid')
  await fireEvent.input(field, { target: { value: '' } })
  await page.rerender({ account: { id: 'acct-fixture', email: 'owner@example.invalid', emailVerified: true } as never })
  expect(field.value).toBe('')
})

class FakeWorker {
  static made: FakeWorker[] = []
  onmessage: ((event: MessageEvent) => void) | null = null
  onerror: (() => void) | null = null
  posted: unknown
  terminated = false
  constructor(public url: URL, public options: WorkerOptions) {
    FakeWorker.made.push(this)
  }
  postMessage(data: unknown) {
    this.posted = data
  }
  terminate() {
    this.terminated = true
  }
}

test('leaving the page stops the check and sends nothing', async () => {
  FakeWorker.made = []
  vi.stubGlobal('Worker', FakeWorker)
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: true, challenge: 'v1.abuse-report.fixture', bits: 18 })
    return jsonResponse({ reference: 'ticket-fixture' }, 202)
  })
  const page = render(ReportAbusePage)
  await fill()
  await fireEvent.click(screen.getByRole('button', { name: 'Send report' }))
  await waitFor(() => expect(FakeWorker.made).toHaveLength(1))
  const [worker] = FakeWorker.made
  expect(worker.options.type).toBe('module')
  expect(worker.posted).toEqual({ challenge: 'v1.abuse-report.fixture', bits: 18 })
  page.unmount()
  expect(worker.terminated).toBe(true)
  worker.onmessage?.({ data: { counter: '7' } } as MessageEvent)
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(fetchMock.mock.calls.some(([url]) => String(url).endsWith('/v1/abuse/reports'))).toBe(false)
})

test('shows the server error and keeps the details', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: false })
    return jsonResponse({ error: { code: 'invalid_abuse_report', message: 'Add your email, the address you are reporting, what happened and details under 4,000 characters.' } }, 400)
  })
  render(ReportAbusePage)
  await fill('spam')
  await fireEvent.click(screen.getByRole('button', { name: 'Send report' }))
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('Add your email'))
  expect((screen.getByLabelText('Details') as HTMLTextAreaElement).value).toBe('It asked for my bank login on a fake page.')
  const [, init] = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/v1/abuse/reports'))!
  expect(JSON.parse(String(init.body)).work).toBeUndefined()
})

test('allows an anonymous child abuse report without an email and resets the bona fide tick', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: false })
    return jsonResponse({ reference: 'ticket-anon' }, 202)
  })
  render(ReportAbusePage)
  const emailField = screen.getByLabelText('Your email') as HTMLInputElement
  const bonaFideField = screen.getByLabelText(/I confirm in good faith/) as HTMLInputElement
  expect(emailField.required).toBe(true)
  expect(bonaFideField.required).toBe(true)
  await choose('child_abuse')
  expect(emailField.required).toBe(false)
  expect(screen.getByText(/Optional for child sexual abuse reports/)).toBeTruthy()
  await fireEvent.input(screen.getByLabelText('Address you are reporting'), { target: { value: 'sender@mail.example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Details'), { target: { value: 'Anonymous report of illegal material.' } })
  await fireEvent.click(bonaFideField)
  await fireEvent.click(screen.getByRole('button', { name: 'Send report' }))
  await waitFor(() => expect(screen.getByRole('heading', { name: 'Report ticket-anon received' })).toBeTruthy())
  expect(screen.getByText(/You gave no email address/)).toBeTruthy()
  const [, init] = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/v1/abuse/reports'))!
  const body = JSON.parse(String(init.body))
  expect(body.email).toBeUndefined()
  expect(body.bonaFide).toBe(true)
  await fireEvent.click(screen.getByRole('button', { name: 'Send another report' }))
  expect((screen.getByLabelText(/I confirm in good faith/) as HTMLInputElement).checked).toBe(false)
})

test('tells someone in danger to call 112 before sending an urgent report', async () => {
  fetchMock.mockImplementation(async (url: string) => {
    if (url.endsWith('/v1/auth/csrf')) return jsonResponse({ token: 'csrf-test' })
    if (url.endsWith('/v1/auth/work-challenge')) return jsonResponse({ required: false })
    return jsonResponse({ reference: 'ticket-danger' }, 202)
  })
  render(ReportAbusePage)
  const emailField = screen.getByLabelText('Your email') as HTMLInputElement
  expect(screen.queryByText(/112/)).toBeNull()
  expect(emailField.required).toBe(true)
  await choose('danger')
  const notice = screen.getByText(/Call 112 first/)
  expect(notice.closest('[aria-live="polite"]')).not.toBeNull()
  expect(notice.compareDocumentPosition(screen.getByLabelText('Details')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(emailField.required).toBe(false)
  expect(fetchMock).not.toHaveBeenCalled()
  await fireEvent.input(screen.getByLabelText('Address you are reporting'), { target: { value: 'sender@mail.example.invalid' } })
  await fireEvent.input(screen.getByLabelText('Details'), { target: { value: 'This person wrote that they will hurt someone.' } })
  await fireEvent.click(screen.getByLabelText(/I confirm in good faith/))
  await fireEvent.click(screen.getByRole('button', { name: 'Send report' }))
  await waitFor(() => expect(screen.getByRole('heading', { name: 'Report ticket-danger received' })).toBeTruthy())
  expect(screen.getByText('If someone is still in danger, call 112.')).toBeTruthy()
  const [, init] = fetchMock.mock.calls.find(([url]) => String(url).endsWith('/v1/abuse/reports'))!
  const body = JSON.parse(String(init.body))
  expect(body.kind).toBe('danger')
  expect(body.email).toBeUndefined()
})
