<script lang="ts">
  import type { Snippet } from 'svelte'
  import { roleLabel } from '../lib/labels'
  import type { SessionState } from '../session/session.svelte'
  import Brand from './Brand.svelte'
  import { follow } from './follow'
  import { pageGroups, pageIcons, pageNames, type Page } from './pages'
  import Toast from './Toast.svelte'

  const { session, reading, onSignOut, headAction, children }: {
    session: SessionState
    reading: boolean
    onSignOut: () => void
    headAction: Snippet
    children: Snippet
  } = $props()

  const [daily, ...rest] = $derived(pageGroups.map((group) => group.filter((id) => session.canOpen(id))))

  function closeMenu(event: KeyboardEvent) {
    if (event.key === 'Escape') session.menuOpen = false
  }
</script>

<svelte:window onkeydown={closeMenu} />

{#snippet sectionButton(id: Page)}
  <button type="button" aria-current={session.page === id ? 'page' : undefined} onclick={() => session.openPage(id)}>
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={pageIcons[id]} /></svg>
    {pageNames[id]}
  </button>
{/snippet}

<div class="app-shell">
  <aside class="sidebar" class:expanded={session.menuOpen}>
    <Brand />
    <nav aria-label="Admin sections" {@attach follow(session.page)}>
      <i class="marker" aria-hidden="true"></i>
      <div class="nav-group">{#each daily as id (id)}{@render sectionButton(id)}{/each}</div>
      <div class="nav-rest" id="more-sections">
        {#each rest as group, index (index)}
          {#if group.length}<div class="nav-group">{#each group as id (id)}{@render sectionButton(id)}{/each}</div>{/if}
        {/each}
      </div>
    </nav>
    <div class="admin-self"><strong>{session.me?.email}</strong><span>{roleLabel(session.me?.role ?? '')}</span><button type="button" disabled={session.signingOut} onclick={onSignOut}>Sign out</button></div>
    <button type="button" class="menu-toggle" aria-expanded={session.menuOpen} aria-controls="more-sections" onclick={() => { session.menuOpen = !session.menuOpen }}>
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" aria-hidden="true"><path d="M5 12h.1M12 12h.1M19 12h.1" /></svg>
      More
    </button>
  </aside>
  <main class="content" class:reading>
    {#key session.page}
      <div class="page">
        <header class="page-head">
          <h1 id="page-title" tabindex="-1">{pageNames[session.page]}</h1>
          {@render headAction()}
        </header>
        {@render children()}
      </div>
    {/key}
  </main>
  <Toast {session} />
</div>
