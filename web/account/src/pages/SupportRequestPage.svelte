<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { ApiError } from '../lib/api'
  import type { Account } from '../lib/auth'
  import Icon from '../lib/Icon.svelte'
  import { grow } from '../lib/motion'
  import { sentenceCase, when } from '../lib/when'
  import { SAFE_TO_SEND } from '../lib/support-details'
  import {
    attachSupportTicket,
    findSecretShapedText,
    openSupportAccess,
    replyToSupportAccess,
    supportCategoryLabel,
    type SupportTicketDetail,
    type SupportTicketStatus,
  } from '../lib/support'

  export let account: Account | null = null
  export let authLoading = false

  const PENDING_ATTACH_KEY = 'sesame-support-pending-attach'
  const statusLabels: Record<SupportTicketStatus, string> = {
    open: 'Open',
    in_progress: 'In review',
    waiting: 'Waiting',
    closed: 'Closed',
  }
  const statusKinds: Record<SupportTicketStatus, 'ok' | 'warn' | 'idle'> = {
    open: 'ok',
    in_progress: 'ok',
    waiting: 'warn',
    closed: 'idle',
  }

  let state: 'loading' | 'invalid' | 'unavailable' = 'loading'
  let token = ''
  let ticket: SupportTicketDetail | null = null
  let pendingAttachID = ''
  let attachState: 'idle' | 'working' | 'attached' | 'failed' = 'idle'
  let attachStarted = false
  let attachError = ''
  let reply = ''
  let replySending = false
  let replyError = ''
  let headingElement: HTMLElement | null = null
  let replyErrorElement: HTMLElement | null = null

  $: replySecretSignal = findSecretShapedText(reply)
  $: if (pendingAttachID && account && !authLoading && !attachStarted) {
    attachStarted = true
    void attachByID(pendingAttachID)
  }

  onMount(() => {
    const fragment = new URLSearchParams(window.location.hash.replace(/^#/, ''))
    const fragmentToken = (fragment.get('token') || '').trim()
    if (fragmentToken) {
      token = fragmentToken
      window.history.replaceState({}, '', window.location.pathname + window.location.search)
      void loadTicket()
      return
    }
    pendingAttachID = sessionStorage.getItem(PENDING_ATTACH_KEY) || ''
    if (!pendingAttachID) state = 'invalid'
  })

  async function focusHeading() {
    await tick()
    headingElement?.focus()
  }

  async function focusReplyError() {
    await tick()
    replyErrorElement?.focus()
  }

  function formatDate(value: string) {
    return sentenceCase(when(value, { withTime: true }))
  }

  async function loadTicket() {
    state = 'loading'
    try {
      ticket = await openSupportAccess(token)
    } catch (reason) {
      if (reason instanceof ApiError && (reason.status === 400 || reason.status === 403)) {
        state = 'invalid'
        void focusHeading()
        return
      }
      state = 'unavailable'
      void focusHeading()
    }
  }

  async function sendReply() {
    if (!ticket || replySending) return
    replyError = ''
    if (replySecretSignal) {
      replyError = `Remove ${replySecretSignal} before sending.`
      void focusReplyError()
      return
    }
    replySending = true
    try {
      ticket = await replyToSupportAccess(token, reply.trim())
      reply = ''
    } catch (reason) {
      replyError = reason instanceof Error ? reason.message : 'Your reply could not be sent.'
      void focusReplyError()
    } finally {
      replySending = false
    }
  }

  async function attach() {
    if (!ticket || attachState === 'working') return
    if (!account) {
      sessionStorage.setItem(PENDING_ATTACH_KEY, ticket.id)
      window.location.assign('/login?next=' + encodeURIComponent('/support/request'))
      return
    }
    await attachByID(ticket.id)
  }

  async function attachByID(id: string) {
    attachState = 'working'
    attachError = ''
    try {
      ticket = await attachSupportTicket(id)
      attachState = 'attached'
      sessionStorage.removeItem(PENDING_ATTACH_KEY)
    } catch (reason) {
      attachError = reason instanceof Error ? reason.message : 'This request could not be attached to your account.'
      attachState = 'failed'
      void focusHeading()
    }
  }
</script>

{#if ticket}
  <section class="support-request-section">
    <article class="support-request-thread" aria-labelledby="support-request-heading">
      <div class="support-card support-thread" aria-live="polite" {@attach grow}>
        <header class="support-thread-head">
          <div>
            <h1 id="support-request-heading" tabindex="-1" bind:this={headingElement}>{ticket.subject}</h1>
            <p class="row-meta row-facts"><span>{supportCategoryLabel(ticket.category)}</span><span>Request {ticket.id}</span><span>Opened {when(ticket.createdAt)}</span></p>
          </div>
          <span class={`status status-${statusKinds[ticket.status]}`}>{statusLabels[ticket.status]}</span>
        </header>
        <div class="support-messages">
          {#each ticket.messages as item (item.id)}
            <article class:staff={item.authorRole === 'staff'} aria-label={item.authorRole === 'staff' ? 'Sesame support' : 'You'}>
              <div><strong>{item.authorRole === 'staff' ? 'Sesame support' : 'You'}</strong><time datetime={item.createdAt}>{formatDate(item.createdAt)}</time></div>
              <p>{item.body}</p>
            </article>
          {/each}
        </div>
        {#if ticket.status !== 'closed'}
          <form class="support-reply" on:submit|preventDefault={sendReply}>
            <label>Reply<textarea bind:value={reply} required minlength="2" maxlength="4000" rows="3" aria-describedby="support-request-reply-hint" aria-invalid={replySecretSignal ? 'true' : undefined}></textarea></label>
            {#if replyError}<p class="inline-notice inline-danger form-error" role="alert" tabindex="-1" bind:this={replyErrorElement}><Icon name="error" size={15} />{replyError}</p>{/if}
            <div class="support-send">
              <p id="support-request-reply-hint" class={replySecretSignal ? 'inline-notice inline-danger' : 'field-hint'}>{#if replySecretSignal}<Icon name="error" size={15} />{/if}{replySecretSignal ? `This looks like ${replySecretSignal}. Remove it before sending.` : SAFE_TO_SEND}</p>
              <button class="button" type="submit" disabled={replySending || reply.trim().length < 2 || !!replySecretSignal}>{replySending ? 'Sending…' : 'Send reply'}</button>
            </div>
          </form>
        {/if}
      </div>
    </article>

    <aside class="support-request-attach" aria-labelledby="support-request-attach-heading">
      <h2 id="support-request-attach-heading">Keep this request</h2>
      {#if attachState === 'attached'}
        <p role="status">This request is now in your account history. <a href="/support">Open your support requests</a>.</p>
      {:else}
        <p>Add it to the account with the address you sent it from. This link then stops working.</p>
        {#if attachError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{attachError}</p>{/if}
        <button class="button button-secondary button-sm" type="button" on:click={attach} disabled={attachState === 'working'}>{attachState === 'working' ? 'Adding…' : 'Add to my account'}</button>
        {#if !account && !authLoading}
          <p class="support-request-note">Already have an account? <a href={`/login?next=${encodeURIComponent('/support/request')}`}>Sign in</a> first.</p>
        {/if}
      {/if}
    </aside>
  </section>
{:else if pendingAttachID && attachState === 'failed'}
  <section class="support-request-section">
    <div class="support-request-message">
      <h1 tabindex="-1" bind:this={headingElement}>This request could not be attached</h1>
      <p>{attachError}</p>
      <p><a href="/support">Send a new request</a> or <a href="/login">sign in</a> with the address that sent this request.</p>
    </div>
  </section>
{:else if pendingAttachID && !authLoading && !account}
  <section class="support-request-section">
    <div class="support-request-message">
      <h1 tabindex="-1" bind:this={headingElement}>Sign in to keep this request on your account</h1>
      <p>Use the account with the address you sent it from.</p>
      <p><a class="button button-sm" href={`/login?next=${encodeURIComponent('/support/request')}`}>Sign in</a></p>
    </div>
  </section>
{:else if state === 'invalid'}
  <section class="support-request-section">
    <div class="support-request-message">
      <h1 tabindex="-1" bind:this={headingElement}>This link is no longer active</h1>
      <p>Support links expire after 7 days and stop working when a request is closed, moved to an account, or replaced by a newer reply. <a href="/support">Send a new request</a> or <a href="/login">sign in</a> if you still need help.</p>
    </div>
  </section>
{:else if state === 'unavailable'}
  <section class="support-request-section">
    <div class="support-request-message">
      <h1 tabindex="-1" bind:this={headingElement}>Support is temporarily unavailable</h1>
      <p role="alert">This support link could not be opened right now. Try again in a moment.</p>
    </div>
  </section>
{:else}
  <section class="support-request-section">
    <div class="support-request-message">
      <p role="status">Checking this support link…</p>
    </div>
  </section>
{/if}
