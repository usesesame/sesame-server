<script lang="ts">
  import type { Snippet } from 'svelte'
  import { roleLabel } from '../lib/labels'
  import type { SessionState } from '../session/session.svelte'
  import { pageIcons, pageNames, type Page } from './pages'

  const { session, reading, onSignOut, headAction, children }: {
    session: SessionState
    reading: boolean
    onSignOut: () => void
    headAction: Snippet
    children: Snippet
  } = $props()
</script>

{#snippet sectionButton(id: Page)}
  <button type="button" aria-current={session.page === id ? 'page' : undefined} onclick={() => session.openPage(id)}>
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={pageIcons[id]} /></svg>
    {pageNames[id]}
  </button>
{/snippet}

<div class="app-shell">
  <aside class="sidebar" class:expanded={session.menuOpen}>
    <div class="brand"><img src="/favicon.svg" alt="" /><span>Sesame</span><small>Administration</small></div>
    <button class="menu-toggle" aria-expanded={session.menuOpen} aria-controls="admin-sections" onclick={() => { session.menuOpen = !session.menuOpen }}>
      <svg width="18" height="18" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="M2 5h16M2 10h16M2 15h16" /></svg>
      Menu
    </button>
    <nav id="admin-sections" aria-label="Admin sections">
      {@render sectionButton('overview')}
      {#if session.canOpen('support')}{@render sectionButton('support')}{/if}
      {#if session.canOpen('users')}{@render sectionButton('users')}{/if}
      {#if session.canOpen('flags')}{@render sectionButton('flags')}{/if}
      {#if session.canOpen('releases')}{@render sectionButton('releases')}{/if}
      {#if session.canOpen('plans')}{@render sectionButton('plans')}{/if}
      {#if session.canOpen('admins')}{@render sectionButton('admins')}{/if}
      {@render sectionButton('audit')}
      {#if session.canOpen('system')}{@render sectionButton('system')}{/if}
    </nav>
    <div class="admin-self"><strong>{session.me?.email}</strong><span>{roleLabel(session.me?.role ?? '')}</span><button disabled={session.signingOut} onclick={onSignOut}>Sign out</button></div>
  </aside>
  <main class="content" class:reading>
    <header class="page-head">
      <h1 id="page-title" tabindex="-1">{pageNames[session.page]}</h1>
      {@render headAction()}
    </header>
    {#if session.error}<p class="message error" role="alert">{session.error}</p>{/if}
    {#if session.notice}<p class="message success" role="status">{session.notice}</p>{/if}

    {@render children()}
  </main>
</div>
