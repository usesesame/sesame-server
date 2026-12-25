<script lang="ts">
  import { tick } from 'svelte'
  import type { MailLink } from './mail-link'
  import { handleMenuItemKeydown, handleMenuTriggerKeydown, menuItemsIn } from './menu-keys'
  import type { PortalTheme } from './portal-theme'

  interface Props {
    accountName: string
    mail: MailLink | null
    theme: PortalTheme
    signingOut: boolean
    onThemeChange: (theme: PortalTheme) => void
    onSignOut: () => void
  }

  const { accountName, mail, theme, signingOut, onThemeChange, onSignOut }: Props = $props()

  const themes: Array<{ id: PortalTheme; label: string; icon: string }> = [
    { id: 'system', label: 'System', icon: 'M4 5h16v11H4zM8 20h8M12 16v4' },
    {
      id: 'light',
      label: 'Light',
      icon: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8ZM12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41',
    },
    { id: 'dark', label: 'Dark', icon: 'M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z' },
  ]

  let open = $state(false)
  let container = $state<HTMLDivElement | null>(null)
  let trigger = $state<HTMLButtonElement | null>(null)
  const domainStart = $derived(accountName.lastIndexOf('@'))
  const initial = $derived((accountName.trim()[0] ?? '?').toUpperCase())

  $effect(() => {
    if (!open || !container) return
    const anchor = container
    function positionMenu() {
      const { top } = anchor.getBoundingClientRect()
      anchor.style.setProperty('--trigger-top', top + 'px')
    }
    positionMenu()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(positionMenu)
    if (anchor.parentElement) observer?.observe(anchor.parentElement)
    window.addEventListener('scroll', positionMenu, true)
    window.addEventListener('resize', positionMenu)
    return () => {
      observer?.disconnect()
      window.removeEventListener('scroll', positionMenu, true)
      window.removeEventListener('resize', positionMenu)
    }
  })

  function close(returnFocus: boolean): void {
    if (!open) return
    open = false
    if (returnFocus) trigger?.focus()
  }

  async function openWithFocus(index: number): Promise<void> {
    open = true
    await tick()
    if (open) menuItemsIn(container).at(index)?.focus()
  }

  function triggerKeydown(event: KeyboardEvent): void {
    if (open && (event.key === 'Escape' || event.key === 'Enter' || event.key === ' ')) {
      event.preventDefault()
      close(true)
      return
    }
    if (open && event.key === 'Tab') {
      close(false)
      return
    }
    handleMenuTriggerKeydown(event, (index) => void openWithFocus(index))
  }

  function itemKeydown(event: KeyboardEvent): void {
    handleMenuItemKeydown(event, container, close)
  }

  function themeKeydown(event: KeyboardEvent, index: number): void {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return itemKeydown(event)
    event.preventDefault()
    const step = event.key === 'ArrowLeft' ? -1 : 1
    const next = (index + step + themes.length) % themes.length
    container?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')[next]?.focus()
  }

  function outside(event: Event): void {
    if (open && container && !container.contains(event.target as Node)) close(false)
  }

  function chooseSignOut(): void {
    close(true)
    onSignOut()
  }
</script>

<svelte:window onpointerdown={outside} onfocusin={outside} />

<div class="account-menu" bind:this={container}>
  <button
    bind:this={trigger}
    type="button"
    class="account-trigger"
    aria-haspopup="menu"
    aria-expanded={open}
    aria-controls="portal-account-menu"
    aria-label={accountName ? `Account menu for ${accountName}` : 'Account menu'}
    onclick={() => (open ? close(false) : (open = true))}
    onkeydown={triggerKeydown}
  >
    <span class="account-initial" aria-hidden="true">{initial}</span>
    <span class="account-label">{accountName}</span>
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m7 15 5-5 5 5" /></svg>
  </button>
  <div class="account-popover" class:open inert={!open} aria-hidden={!open}>
    <p class="account-name">
      {#if domainStart > 0}
        {accountName.slice(0, domainStart)}<wbr />{accountName.slice(domainStart)}
      {:else}
        {accountName}
      {/if}
    </p>
    <div class="account-separator"></div>
    <div id="portal-account-menu" class="account-items" role="menu" aria-label="Account">
      {#if mail?.hasMailbox}
        <a role="menuitem" tabindex="-1" href={mail.url} onclick={() => close(false)} onkeydown={itemKeydown}>Open Sesame Mail</a>
      {/if}
      <div class="account-theme" role="group" aria-label="Theme">
        <span aria-hidden="true">Theme</span>
        <div class="account-theme-options" data-theme-choice={theme}>
          {#each themes as option, index (option.id)}
            <button
              type="button"
              role="menuitemradio"
              tabindex="-1"
              aria-checked={theme === option.id}
              aria-label={option.label}
              title={option.label}
              onclick={() => onThemeChange(option.id)}
              onkeydown={(event) => themeKeydown(event, index)}
            >
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d={option.icon} />
              </svg>
            </button>
          {/each}
        </div>
      </div>
      <div class="account-separator" role="separator"></div>
      <button type="button" role="menuitem" tabindex="-1" disabled={signingOut} onclick={chooseSignOut} onkeydown={itemKeydown}>
        {signingOut ? 'Signing out…' : 'Sign out'}
      </button>
    </div>
  </div>
</div>

<style>
  .account-menu {
    width: 100%;
    font-size: var(--type-2);
  }

  button, a {
    display: flex;
    align-items: center;
    border: 0;
    border-radius: var(--control-radius);
    color: var(--text);
    background: transparent;
    font: inherit;
    text-align: left;
    text-decoration: none;
    cursor: pointer;
    transition: background-color var(--t-fast) ease, color var(--t-fast) ease;
  }

  button:disabled { cursor: default; opacity: var(--control-disabled); }
  .account-trigger {
    width: 100%;
    min-height: var(--portal-tap);
    gap: var(--space-2);
    padding: 0 var(--space-2);
  }

  .account-trigger:hover, .account-trigger[aria-expanded='true'] { background: var(--portal-nav-hover); }
  .account-trigger svg {
    width: 15px;
    height: 15px;
    flex: none;
    color: var(--text-muted);
    transition: transform var(--t-fast) var(--ease-out);
  }
  .account-trigger[aria-expanded='true'] svg { transform: rotate(180deg); }
  .account-initial {
    display: grid;
    width: 28px;
    height: 28px;
    flex: none;
    place-items: center;
    border-radius: 50%;
    color: var(--gold-text);
    background: var(--gold-soft-bg);
    font-weight: var(--weight-bold);
  }
  .account-label { min-width: 0; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

  .account-popover {
    position: fixed;
    z-index: 40;
    bottom: calc(100% - var(--trigger-top, 0px) + var(--space-2));
    display: grid;
    width: max-content;
    min-width: 15.5rem;
    max-width: 20rem;
    max-height: calc(var(--trigger-top, 0px) - var(--space-5));
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--space-1);
    border-radius: var(--radius-lg);
    background: var(--popover-bg);
    box-shadow: var(--shadow-pop);
    visibility: hidden;
    opacity: 0;
    transform: translateY(var(--space-1));
    transition: opacity var(--t-fast) ease, transform var(--t-fast) var(--ease-out), visibility 0s var(--t-fast);
  }
  .account-popover.open { visibility: visible; opacity: 1; transform: none; transition-delay: 0s; }
  .account-name {
    min-width: 0;
    margin: 0;
    padding: var(--space-2) var(--space-3);
    color: var(--text-muted);
    overflow-wrap: anywhere;
  }
  .account-separator { height: 1px; margin: var(--space-1) var(--space-2); background: var(--border-soft); }
  .account-items { display: grid; }
  .account-items > a, .account-items > button {
    min-height: 34px;
    padding: var(--space-2) var(--space-3);
  }
  .account-items > :is(a, button:enabled):is(:hover, :focus-visible) { background: var(--control-hover); }

  .account-theme {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--space-2);
    padding: var(--space-1) var(--space-1) var(--space-1) var(--space-3);
  }
  .account-theme-options {
    --option-width: 2.25rem;
    position: relative;
    display: flex;
    padding: 2px;
    border-radius: var(--radius-md);
    background: var(--field-bg);
  }
  .account-theme-options::before {
    content: '';
    position: absolute;
    inset-block: 2px;
    width: var(--option-width);
    border-radius: var(--radius-sm);
    background: var(--control-active-bg);
    box-shadow: var(--control-active-edge), var(--control-active-lift);
    transition: transform var(--t-mid) var(--ease-out);
  }
  .account-theme-options[data-theme-choice='light']::before { transform: translateX(100%); }
  .account-theme-options[data-theme-choice='dark']::before { transform: translateX(200%); }
  .account-theme-options button {
    position: relative;
    justify-content: center;
    width: var(--option-width);
    height: var(--control-h-sm);
    border-radius: var(--radius-sm);
    padding: 0;
    color: var(--text-muted);
  }
  .account-theme-options button:hover { color: var(--text-heading); }
  .account-theme-options button[aria-checked='true'] { color: var(--accent-link); }
  .account-theme-options button:focus-visible { box-shadow: inset 0 0 0 2px var(--focus-ring); }

  @media (max-width: 860px) {
    .account-menu { font-size: var(--type-3); }
    .account-popover {
      inset-inline: var(--space-4);
      width: auto;
      min-width: 0;
      max-width: none;
      max-height: calc(var(--trigger-top, 0px) - var(--portal-bar-h) - var(--space-4));
    }
    .account-theme-options { --option-width: var(--portal-tap); }
    .account-items button, .account-items a { min-height: var(--portal-tap); }
  }

  @media (max-width: 860px) and (max-height: 400px) {
    .account-name { padding-block: var(--space-1); }
    .account-separator { margin-block: 0; }
    .account-theme { padding-block: 0; }
  }

  @media (prefers-reduced-motion: reduce) {
    .account-popover:not(.open) { display: none; }
    .account-popover, .account-trigger svg, .account-theme-options::before { transition: none; }
  }
</style>
