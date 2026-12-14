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

  const themes: Array<{ id: PortalTheme; label: string }> = [
    { id: 'system', label: 'System' },
    { id: 'light', label: 'Light' },
    { id: 'dark', label: 'Dark' },
  ]

  let open = $state(false)
  let container = $state<HTMLDivElement | null>(null)
  let trigger = $state<HTMLButtonElement | null>(null)
  const initial = $derived((accountName.trim()[0] ?? '?').toUpperCase())

  function close(returnFocus: boolean): void {
    if (!open) return
    open = false
    if (returnFocus) trigger?.focus()
  }

  async function openWithFocus(index: number): Promise<void> {
    open = true
    await tick()
    menuItemsIn(container).at(index)?.focus()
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

  function outside(event: PointerEvent): void {
    if (open && container && !container.contains(event.target as Node)) close(false)
  }

  function chooseSignOut(): void {
    close(true)
    onSignOut()
  }
</script>

<svelte:window onpointerdown={outside} />

<div class="account-menu" bind:this={container}>
  {#if open}
    <div class="account-popover">
      <p class="account-name">{accountName}</p>
      <div class="account-separator"></div>
      <div id="portal-account-menu" class="account-items" role="menu" aria-label="Account">
        {#if mail?.hasMailbox}
          <a role="menuitem" tabindex="-1" href={mail.url} onclick={() => close(false)} onkeydown={itemKeydown}>Open Sesame Mail</a>
        {/if}
        <div class="account-theme" role="group" aria-label="Theme">
          <span aria-hidden="true">Theme</span>
          <div class="account-theme-options">
            {#each themes as option (option.id)}
              <button
                type="button"
                role="menuitemradio"
                tabindex="-1"
                aria-checked={theme === option.id}
                class:selected={theme === option.id}
                onclick={() => onThemeChange(option.id)}
                onkeydown={itemKeydown}
              >
                {option.label}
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
  {/if}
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
</div>

<style>
  .account-menu { position: relative; width: 100%; }
  .account-trigger { display: flex; width: 100%; min-height: var(--portal-tap, 44px); align-items: center; gap: var(--space-2); border: 0; border-radius: var(--control-radius); padding: 0 var(--space-2); color: var(--text); background: transparent; font: inherit; font-size: var(--type-2); text-align: left; cursor: pointer; }
  .account-trigger:hover, .account-trigger[aria-expanded='true'] { color: var(--text-heading); background: var(--control-hover); }
  .account-trigger svg { width: 15px; height: 15px; flex: none; color: var(--text-muted); }
  .account-initial { display: grid; width: 28px; height: 28px; flex: none; place-items: center; border-radius: 50%; color: var(--gold-text); background: var(--gold-soft-bg); font-weight: var(--weight-bold); }
  .account-label { min-width: 0; flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .account-popover { position: absolute; z-index: 40; bottom: calc(100% + 6px); left: 0; display: grid; width: 100%; gap: 2px; padding: 5px; border-radius: var(--control-radius); background: var(--popover-bg); box-shadow: var(--shadow-pop); }
  .account-name { margin: 0; padding: var(--space-2) var(--space-3); color: var(--text-2); font-size: var(--type-2); overflow-wrap: anywhere; }
  .account-separator { height: 1px; margin: 3px var(--space-2); background: var(--border); }
  .account-items { display: grid; gap: 2px; }
  .account-items > a, .account-items > button { display: flex; min-height: 34px; align-items: center; border: 0; border-radius: var(--control-radius); padding: var(--space-2) var(--space-3); color: var(--text); background: transparent; font: inherit; font-size: var(--type-2); text-align: left; text-decoration: none; cursor: pointer; }
  .account-items > a:hover, .account-items > a:focus-visible, .account-items > button:hover, .account-items > button:focus-visible { color: var(--text-heading); background: var(--control-hover); outline: none; }
  .account-theme { display: grid; gap: var(--space-1); padding: var(--space-1) var(--space-1) var(--space-1) var(--space-3); font-size: var(--type-2); }
  .account-theme-options { display: inline-flex; justify-self: start; gap: 2px; padding: 2px; border-radius: var(--control-radius); background: var(--field-bg); }
  .account-theme-options button { height: 26px; border: 0; border-radius: var(--control-radius); padding: 0 8px; color: var(--text-muted); background: transparent; font: inherit; font-size: var(--type-2); font-weight: var(--weight-bold); cursor: pointer; }
  .account-theme-options button:hover, .account-theme-options button:focus-visible { color: var(--text-heading); outline: 2px solid var(--focus-ring); outline-offset: -2px; }
  .account-theme-options button.selected { color: var(--accent-link); background: var(--surface); }
</style>
