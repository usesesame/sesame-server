<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { SvelteURL } from 'svelte/reactivity'
  import { APIError, mutate, request } from './api'
  import ConfirmRow from './ConfirmRow.svelte'

  type Invite = { id: string; createdAt: string; expiresAt: string; bound: boolean }
  type Page = { invites: Invite[]; more: boolean }
  type Created = { id?: string; inviteUrl: string; expiresAt: string }

  export let mailTestInvites: boolean
  export let disabled: boolean
  export let date: (value: string) => string
  export let showError: (reason: unknown) => void

  const route = '/v1/admin/invites'
  let hours = 72
  let created: Created | null = null
  let page = 1
  let result: Page | null = null
  let pending = ''
  let busy = false
  let loading = false
  let notice = ''
  let failure = ''
  let refresh: HTMLButtonElement
  $: locked = disabled || busy || loading

  onMount(() => {
    if (mailTestInvites) void load(1)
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

  function validCreation(link: Created) {
    if (!validDate(link.expiresAt) || typeof link.inviteUrl !== 'string') return false
    if ((mailTestInvites || link.id !== undefined) && !validID(link.id)) return false
    const url = new SvelteURL(link.inviteUrl)
    return (url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password
      && url.pathname === '/register' && !!url.searchParams.get('invite')?.trim()
  }

  async function load(next: number) {
    pending = ''
    loading = true
    result = null
    try {
      const data = await request<Page>(route + '?page=' + next + '&size=10')
      if (!Array.isArray(data.invites) || !data.invites.every(valid) || typeof data.more !== 'boolean') return
      if (next === 1 && created?.id && !data.invites.some(link => link.id === created?.id)) created = null
      page = next
      result = data
    } catch {
      result = null
    } finally {
      loading = false
    }
  }

  async function create() {
    if (locked) return
    busy = true
    created = null
    notice = failure = ''
    try {
      const link = await mutate<Created>(route, 'POST', { expiresInHours: hours })
      if (!validCreation(link)) throw new Error()
      created = link
    } catch (reason) {
      if (reason instanceof APIError && reason.code === 'session_changed') return
      if (reason instanceof APIError && reason.status >= 400 && reason.status < 500) return showError(reason)
      failure = mailTestInvites
        ? 'We could not confirm the new link. Check unused links before creating another.'
        : 'We could not confirm the new link. It may have been created.'
    } finally {
      busy = false
    }
    if (mailTestInvites) await load(1)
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
    if (created?.id === id) created = null
    await load(result?.invites.length === 1 && page > 1 ? page - 1 : page)
    await tick()
    refresh?.focus()
  }
</script>

<section class="panel invite-user">
  <h2>Invite someone</h2>
  <div class="toolbar">
    <select aria-label="Invite link lasts" bind:value={hours} disabled={locked}>
      <option value={24}>24 hours</option>
      <option value={72}>3 days</option>
      <option value={168}>7 days</option>
    </select>
    <button onclick={create} disabled={locked || !!pending}>Create invite link</button>
  </div>
  {#if failure}<p class="message error" role="alert">{failure}</p>{/if}
  {#if created}
    <label>One-time sign-up link<input value={created.inviteUrl} readonly onfocus={(event) => event.currentTarget.select()} /></label>
    <p class="invite-note">{created.id ? 'Link ' + created.id.slice(0, 12) + ' works' : 'Works'} once, until {date(created.expiresAt)}. It is not shown again.</p>
  {/if}
  {#if mailTestInvites}
    <div class="links-heading">
      <h3>Unused links on Mail test</h3>
      <button class="quiet-button" bind:this={refresh} disabled={locked} onclick={() => { notice = failure = ''; void load(1) }}>Refresh links</button>
    </div>
    {#if notice}<p class="message" role="status">{notice}</p>{/if}
    {#if loading}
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
            <button class="danger" id={'revoke-' + link.id} aria-label={'Revoke link ' + ref} disabled={locked || !!pending} onclick={() => { notice = failure = ''; pending = link.id }}>Revoke</button>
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
