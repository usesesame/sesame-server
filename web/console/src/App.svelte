<script lang="ts">
  import { onMount } from 'svelte'
  import Brand from './components/Brand.svelte'
  import StepUpDialog from './components/StepUpDialog.svelte'
  import UpdateBanner from './components/UpdateBanner.svelte'
  import { onSessionEnded, onStepUpRequired, setAPIBase } from './lib/api'
  import { loadConfig } from './lib/owner'
  import { endSession, establishSession, session, signOutOwner } from './lib/session.svelte'
  import { requestStepUp } from './lib/stepup.svelte'
  import { refreshUpdateNotice, resetUpdateNotice } from './lib/updates.svelte'
  import type { Config } from './lib/types'
  import Audit from './views/Audit.svelte'
  import Devices from './views/Devices.svelte'
  import Members from './views/Members.svelte'
  import Owners from './views/Owners.svelte'
  import PairLanding from './views/PairLanding.svelte'
  import Pairing from './views/Pairing.svelte'
  import Settings from './views/Settings.svelte'
  import Setup from './views/Setup.svelte'
  import SignIn from './views/SignIn.svelte'
  import Sync from './views/Sync.svelte'
  import System from './views/System.svelte'
  import Updates from './views/Updates.svelte'

  type Phase = 'loading' | 'unavailable' | 'setup' | 'pair' | 'signin' | 'app'
  type ViewId = 'devices' | 'members' | 'pairing' | 'audit' | 'owners' | 'sync' | 'settings' | 'updates' | 'system'

  const nav: { id: ViewId; label: string; icon: string }[] = [
    { id: 'devices', label: 'Devices', icon: 'M3 4h18v13H3zM8 21h8M12 17v4' },
    { id: 'members', label: 'Members', icon: 'M14 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0ZM3 20a7 5 0 0 1 14 0M17 5a3 3 0 0 1 0 6M18 15q3 1 3 5' },
    { id: 'pairing', label: 'Pairing', icon: 'M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2' },
    { id: 'audit', label: 'Audit log', icon: 'M5 3h14v18H5zM9 8h6M9 12h6M9 16h3' },
    { id: 'owners', label: 'Owners', icon: 'M12 2 4 5v6q0 7 8 11 8-4 8-11V5zM9 12l2 2 4-5' },
    { id: 'sync', label: 'Sync', icon: 'M3 4v6h6M21 20v-6h-6M3 10a9 9 0 0 1 17-2M21 14a9 9 0 0 1-17 2' },
    { id: 'settings', label: 'Settings', icon: 'M3 7h3m5 0h10M3 17h10m5 0h3M11 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0ZM18 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0Z' },
    { id: 'updates', label: 'Updates', icon: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5' },
    { id: 'system', label: 'System', icon: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h1M7 17h1' },
  ]

  let phase = $state<Phase>('loading')
  let config = $state<Config | null>(null)
  let setupToken = $state('')
  let view = $state<ViewId>('devices')
  let pairingTarget = $state('self')
  let heading = $state<HTMLElement>()
  let unavailableMessage = $state('')
  let navMore = $state<'none' | 'start' | 'end' | 'both'>('none')
  let navNode = $state<HTMLElement>()
  let navResizes = $state(0)

  $effect(() => {
    void navResizes
    if (phase !== 'app' || !navNode) return
    const link = navNode.querySelector<HTMLElement>(`a[href="#/${view}"]`)
    if (!link || navNode.scrollWidth <= navNode.clientWidth) return
    const bounds = navNode.getBoundingClientRect()
    const place = link.getBoundingClientRect()
    if (place.left < bounds.left || place.right > bounds.right) navNode.scrollLeft += place.left - bounds.left - 16
  })

  function navEdges(node: HTMLElement) {
    const update = () => {
      const max = node.scrollWidth - node.clientWidth
      const before = node.scrollLeft > 4
      const after = node.scrollLeft < max - 4
      navMore = max <= 4 ? 'none' : before && after ? 'both' : before ? 'start' : 'end'
    }
    const resized = () => {
      update()
      navResizes += 1
    }
    update()
    node.addEventListener('scroll', update, { passive: true })
    window.addEventListener('resize', resized)
    const observer = typeof ResizeObserver === 'function' ? new ResizeObserver(resized) : null
    observer?.observe(node)
    return { destroy: () => { node.removeEventListener('scroll', update); window.removeEventListener('resize', resized); observer?.disconnect() } }
  }

  function readView(): ViewId {
    const id = window.location.hash.replace(/^#\/?/, '')
    return nav.some((item) => item.id === id) ? (id as ViewId) : 'devices'
  }

  function takeSetupToken(): string {
    const params = new URLSearchParams(window.location.hash.replace(/^#/, ''))
    const token = params.get('token') ?? ''
    window.history.replaceState(null, '', window.location.pathname + window.location.search)
    return token
  }

  function pathName(): string {
    return window.location.pathname.replace(/\/+$/, '')
  }

  async function start() {
    const path = pathName()
    if (path === '/pair') {
      window.history.replaceState(null, '', window.location.pathname)
      phase = 'pair'
      return
    }
    try {
      config = await loadConfig()
      setAPIBase(config.apiBase)
    } catch {
      phase = 'unavailable'
      return
    }
    if (path === '/setup') {
      setupToken = takeSetupToken()
      phase = 'setup'
      return
    }
    const result = await establishSession()
    if (result.status === 'signed-in') {
      enterApp()
    } else if (result.status === 'signed-out') {
      phase = 'signin'
    } else {
      unavailableMessage = result.message
      phase = 'unavailable'
    }
  }

  function enterApp() {
    if (pathName() !== '') window.history.replaceState(null, '', '/')
    view = readView()
    phase = 'app'
    resetUpdateNotice()
    void refreshUpdateNotice()
  }

  function afterSetup() {
    setupToken = ''
    void establishSession().then((result) => {
      if (result.status === 'signed-in') {
        window.location.hash = ''
        enterApp()
      } else {
        window.history.replaceState(null, '', '/')
        phase = 'signin'
      }
    })
  }

  async function afterSignIn() {
    session.notice = ''
    const result = await establishSession()
    if (result.status === 'signed-in') enterApp()
  }

  function pairFor(memberId: string) {
    pairingTarget = memberId
    window.location.hash = '/pairing'
  }

  async function leave() {
    await signOutOwner()
    window.location.hash = ''
    phase = 'signin'
  }

  $effect(() => {
    if (phase === 'app' && session.owner === null) phase = 'signin'
  })

  onMount(() => {
    onStepUpRequired(requestStepUp)
    onSessionEnded(() => {
      if (phase !== 'app') return
      endSession('Your session ended.')
      phase = 'signin'
    })
    const onHash = () => {
      if (phase === 'setup') {
        const token = takeSetupToken()
        if (token) setupToken = token
        return
      }
      if (phase !== 'app') return
      view = readView()
      heading?.focus()
    }
    window.addEventListener('hashchange', onHash)
    void start()
    return () => {
      window.removeEventListener('hashchange', onHash)
      onStepUpRequired(null)
      onSessionEnded(null)
    }
  })
</script>

{#if phase === 'loading'}
  <div class="center"><div class="spinner" role="status" aria-label="Loading"></div></div>
{:else if phase === 'unavailable'}
  <main class="auth-shell">
    <div class="auth-panel">
      <Brand />
      <h1>The console cannot reach the server</h1>
      <p>{unavailableMessage || 'Check that the server is running, then reload.'}</p>
    </div>
  </main>
{:else if phase === 'pair'}
  <PairLanding />
{:else if phase === 'setup'}
  {#key setupToken}<Setup token={setupToken} onDone={afterSetup} />{/key}
{:else if phase === 'signin'}
  <SignIn notice={session.notice} setupRequired={config?.setupRequired ?? false} onDone={afterSignIn} />
{:else}
  <div class="app-shell">
    <aside class="sidebar">
      <Brand />
      <nav aria-label="Console" use:navEdges bind:this={navNode} data-more={navMore}>
        {#each nav as item (item.id)}
          <a href="#/{item.id}" aria-current={view === item.id ? 'page' : undefined} onclick={() => { pairingTarget = 'self' }}>
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={item.icon} /></svg><span>{item.label}</span>
          </a>
        {/each}
      </nav>
      <div class="signed-in">
        <strong>{session.owner?.name}</strong>
        <span>{session.instanceName}{config ? ` · ${config.version}` : ''}</span>
        <button type="button" onclick={leave}>Sign out</button>
      </div>
    </aside>
    <div class="workspace">
      {#if view !== 'updates'}<UpdateBanner />{/if}
      <main class="content" tabindex="-1" bind:this={heading}>
        {#key view}
          {#if view === 'devices'}<Devices />
          {:else if view === 'members'}<Members onPair={pairFor} />
          {:else if view === 'pairing'}<Pairing initialTarget={pairingTarget} />
          {:else if view === 'audit'}<Audit />
          {:else if view === 'owners'}<Owners />
          {:else if view === 'sync'}<Sync />
          {:else if view === 'settings'}<Settings />
          {:else if view === 'updates'}<Updates />
          {:else}<System />
          {/if}
        {/key}
      </main>
    </div>
  </div>
  <StepUpDialog />
{/if}
