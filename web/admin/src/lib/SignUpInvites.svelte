<script lang="ts">
  import { onMount, tick } from 'svelte'
  import type { Writable } from 'svelte/store'
  import type { InviteCreation, SignUpLink } from './types'
  import { SvelteURL } from 'svelte/reactivity'
  import { APIError, mutate, request } from './api'
  import Choice from './Choice.svelte'
  import ConfirmRow from './ConfirmRow.svelte'

  type Invite = { id: string; createdAt: string; expiresAt: string; bound: boolean }
  type Page = { invites: Invite[]; more: boolean }

  export let inviteCreation: Writable<InviteCreation>
  export let mailTestInvites: boolean
  export let disabled: boolean
  export let date: (value: string) => string
  export let showError: (reason: unknown) => void

  const route = '/v1/admin/invites'
  const LENGTHS = [{ value: 24, label: '24 hours' }, { value: 72, label: '3 days' }, { value: 168, label: '7 days' }]
  let hours = 72
  let mounted = false
  let page = 1
  let result: Page | null = null
  let pending = ''
  let busy = false
  let loading = false
  let notice = ''
  let failure = ''
  let refresh: HTMLButtonElement
  $: created = $inviteCreation.link
  $: creating = $inviteCreation.pending
  $: locked = disabled || busy || loading || creating
  $: if (mounted && mailTestInvites && !creating) void load(1)

  onMount(() => {
    mounted = true
    return () => { mounted = false }
  })

  function validID(id: unknown) {
    return typeof id === 'string' && /^[a-f0-9]{64}$/.test(id)
  }

  function validDate(value: unknown) {
    return typeof value === 'string' && Number.isFinite(Date.parse(value))
  }

  function valid(invite: Invite) {
    return validID(invite.id) && typeof invite.bound === 'boolean'
      && validDate(invite.createdAt) && validDate(invite.expiresAt)
  }

  function validCreation(link: SignUpLink) {
    if (!validDate(link.expiresAt) || typeof link.inviteUrl !== 'string') return false
    if ((mailTestInvites || link.id !== undefined) && !validID(link.id)) return false
    const url = new SvelteURL(link.inviteUrl)
    return (url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password
      && url.pathname === '/register' && !!url.searchParams.get('invite')?.trim()
  }

  function forgetLink(id: string) {
    inviteCreation.update(value => value.link?.id === id ? { pending: false } : value)
  }

  async function load(next: number) {
    if (!mounted) return
    const displayed = created?.id
    pending = ''
    loading = true
    result = null
    try {
      const data = await request<Page>(route + '?page=' + next + '&size=10')
      if (!mounted || !Array.isArray(data.invites) || !data.invites.every(valid) || typeof data.more !== 'boolean') return
      if (next === 1 && !data.more && displayed && !data.invites.some(link => link.id === displayed)) forgetLink(displayed)
      page = next
      result = data
    } catch {
      result = null
    } finally {
      loading = false
    }
  }

  function clearFeedback() {
    notice = failure = ''
    $inviteCreation.failure = ''
  }

  async function create() {
    if (locked) return
    inviteCreation.set({ pending: true })
    notice = failure = ''
    try {
      const link = await mutate<SignUpLink>(route, 'POST', { expiresInHours: hours })
      if (!validCreation(link)) throw new Error()
      inviteCreation.set({ pending: false, link })
    } catch (reason) {
      if (reason instanceof APIError && (reason.code === 'session_changed' || (reason.status >= 400 && reason.status < 500))) {
        inviteCreation.set({ pending: false })
        if (reason.code !== 'session_changed') showError(reason)
        return
      }
      inviteCreation.set({
        pending: false,
        failure: mailTestInvites
          ? 'We could not confirm the new link. Check unused links before creating another.'
          : 'We could not confirm the new link. It may have been created.',
      })
    }
  }

  function focusConfirmation(node: HTMLElement) {
    node.focus()
  }

  async function cancel(id: string) {
    pending = ''
    await tick()
    document.getElementById('revoke-' + id)?.focus()
  }

  async function revoke(id: string) {
    if (locked || pending !== id) return
    busy = true
    try {
      const response = await mutate<void>(route + '/' + id, 'DELETE')
      if (response !== undefined) throw new Error()
      notice = 'Link ' + id.slice(0, 12) + ' was revoked.'
    } catch (reason) {
      if (reason instanceof APIError && reason.code === 'admin_step_up_cancelled') return cancel(id)
      failure = reason instanceof APIError && reason.code === 'admin_record_not_found'
        ? 'This link is no longer available.'
        : 'We could not confirm the change. Check the list before trying again.'
    } finally {
      busy = false
      pending = ''
    }
    forgetLink(id)
    if (!mounted) return
    await load(result?.invites.length === 1 && page > 1 ? page - 1 : page)
    await tick()
    refresh?.focus()
  }
</script>

<section class="panel invite-user">
  <h2>Invite someone</h2>
  <div class="toolbar">
    <Choice label="Invite link lasts" hideLabel options={LENGTHS} value={hours} onPick={(value) => { hours = value }} disabled={locked} />
    <button onclick={create} disabled={locked || !!pending}>Create invite link</button>
  </div>
  {#if failure || $inviteCreation.failure}<p class="message error" role="alert">{failure || $inviteCreation.failure}</p>{/if}
  {#if created}
    <label>One-time sign-up link<input value={created.inviteUrl} readonly onfocus={(event) => event.currentTarget.select()} /></label>
    <p class="invite-note">{created.id ? 'Link ' + created.id.slice(0, 12) + ' works' : 'Works'} once, until {date(created.expiresAt)}. Copy it before signing out or reloading.</p>
  {/if}
  {#if mailTestInvites}
    <div class="links-heading">
      <h3>Unused links on Mail test</h3>
      <button class="quiet-button" bind:this={refresh} disabled={locked} onclick={() => { clearFeedback(); void load(1) }}>Refresh links</button>
    </div>
    {#if notice}<p class="message" role="status">{notice}</p>{/if}
    {#if creating && !result}
      <p role="status">Creating invite link...</p>
    {:else if loading}
      <p role="status">Loading links...</p>
    {:else if !result}
      <p class="message error" role="alert">The list could not load. Refresh links to try again.</p>
    {:else}
      {#each result.invites as link (link.id)}
        {@const ref = link.id.slice(0, 12)}
        <div class="compact-row">
          <div>
            <strong>Link {ref}</strong>
            {#if link.bound}<small>Address required</small>{/if}
            <small>Created {date(link.createdAt)}</small>
            <small>Expires {date(link.expiresAt)}</small>
          </div>
          {#if pending !== link.id}
            <button class="danger" id={'revoke-' + link.id} aria-label={'Revoke link ' + ref} disabled={locked || !!pending} onclick={() => { clearFeedback(); pending = link.id }}>Revoke</button>
          {/if}
        </div>
        {#if pending === link.id}
          <div use:focusConfirmation tabindex="-1">
            <ConfirmRow message={'Revoke link ' + ref + ' on Mail test? Nobody will be able to sign up with this link.'}
              action="Revoke link" busy={locked} onConfirm={() => revoke(link.id)} onCancel={() => cancel(link.id)} />
          </div>
        {/if}
      {:else}
        <p role="status">{page === 1 ? 'No unused links.' : 'No more links.'}</p>
      {/each}
      {#if result.more || page > 1}
        <div class="toolbar">
          <button disabled={locked || page === 1} onclick={() => load(page - 1)}>Previous links</button>
          <button disabled={locked || !result.more} onclick={() => load(page + 1)}>Next links</button>
        </div>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .compact-row { flex-wrap: nowrap; gap: var(--space-2); }
  .compact-row button { flex-shrink: 0; }
  .links-heading {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    align-items: center;
    gap: var(--space-2);
    margin-block: var(--space-4) var(--space-2);
  }
  .links-heading h3 {
    margin: 0;
    font: var(--weight-bold) var(--type-3) var(--font-ui);
  }
  .links-heading button { font-size: var(--type-2); padding-inline: var(--space-2); }
</style>
