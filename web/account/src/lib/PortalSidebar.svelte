<script lang="ts">
  import { tick } from 'svelte'
  import AccountMenu from './AccountMenu.svelte'
  import BrandMark from './BrandMark.svelte'
  import Icon from './Icon.svelte'
  import type { MailLink } from './mail-link'
  import { loadPortalTheme, savePortalTheme, type PortalTheme } from './portal-theme'
  import NavIcon from './NavIcon.svelte'
  import { accountDestinations } from './account-routes'
  import { siteOrigin } from './runtime-config'
  import { follow } from './follow'

  export let current: string
  export let accountName = ''
  export let supportUnread = 0
  export let billingAvailable = false
  export let signingOut = false
  export let signOutError = ''
  export let signOutHeld = false
  export let mail: MailLink | null = null
  export let onNavigate: (event: MouseEvent, path: string, fromMenu: boolean) => void
  export let onSignOut: () => void

  const siteHost = new URL(siteOrigin).host
  $: destinations = [...accountDestinations(billingAvailable).map((item) => ({ id: item.id as string, label: item.label, path: item.path })), { id: 'support', label: 'Support', path: '/support' }]

  let theme: PortalTheme = loadPortalTheme()

  function changeTheme(next: PortalTheme) {
    theme = next
    savePortalTheme(next)
  }

  let menuOpen = false
  let menuButton: HTMLButtonElement | undefined

  async function closeMenu() {
    if (!menuOpen) return
    menuOpen = false
    await tick()
    menuButton?.focus()
  }

  function choose(event: MouseEvent, path: string) {
    const fromMenu = menuOpen
    menuOpen = false
    onNavigate(event, path, fromMenu)
    if (fromMenu) void tick().then(() => menuButton?.focus())
  }

  function focusLeft(event: FocusEvent) {
    const next = event.relatedTarget
    if (!menuOpen || !(next instanceof Element) || (event.currentTarget as Element).contains(next) || next.classList.contains('menu-scrim')) return
    menuOpen = false
  }

  function keydown(event: KeyboardEvent) {
    if (event.key === 'Escape' && menuOpen && !event.defaultPrevented) {
      event.preventDefault()
      void closeMenu()
    }
  }
</script>

<svelte:window on:keydown={keydown} />

<aside class="sidebar" class:open={menuOpen} on:focusout={focusLeft}>
  <div class="sidebar-inner">
    <div class="sidebar-top">
      <a class="sidebar-brand" href="/account" on:click={(event) => choose(event, '/account')}>
        <BrandMark />
        <span class="brand-words"><strong>Sesame</strong><span class="brand-portal">Account</span></span>
      </a>
      <button class="menu-button" type="button" aria-expanded={menuOpen} aria-controls="portal-menu" bind:this={menuButton} on:click={() => (menuOpen ? closeMenu() : (menuOpen = true))}>
        <Icon name={menuOpen ? 'close' : 'menu'} />Menu
      </button>
    </div>
    <div class="sidebar-menu" id="portal-menu">
      <nav class="sidebar-nav" aria-label="Portal navigation" {@attach follow([current, destinations, menuOpen])}>
        <span class="marker" hidden></span>
        {#each destinations as item (item.id)}
          <a href={item.path} aria-current={current === item.id ? 'page' : undefined} on:click={(event) => choose(event, item.path)}>
            <NavIcon name={item.id} /><span class="nav-label-text">{item.label}</span>
            {#if item.id === 'support' && supportUnread > 0}<span class="nav-count" aria-label={`${supportUnread} unread support ${supportUnread === 1 ? 'reply' : 'replies'}`}>{supportUnread}</span>{/if}
          </a>
        {/each}
      </nav>
      <div class="sidebar-foot">
        <AccountMenu {accountName} {mail} {theme} {signingOut} {signOutHeld} onThemeChange={changeTheme} {onSignOut} />
        <a class="sidebar-origin" href={siteOrigin}>{siteHost}</a>
        {#if signOutError}<p class="inline-notice inline-danger" role="alert"><Icon name="error" size={15} />{signOutError}</p>{/if}
      </div>
    </div>
  </div>
</aside>
{#if menuOpen}<button class="menu-scrim" type="button" tabindex="-1" aria-label="Close the menu" on:click={closeMenu}></button>{/if}
