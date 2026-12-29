<script lang="ts">
  import { activateRow } from '../../lib/dom'
  import { date } from '../../lib/format'
  import { accountName } from '../../lib/labels'
  import SignUpInvites from '../../lib/SignUpInvites.svelte'
  import type { SessionState } from '../../session/session.svelte'
  import AccountDetail from './AccountDetail.svelte'
  import type { AccountsState } from './accountsState.svelte'

  const { session, page }: { session: SessionState; page: AccountsState } = $props()
</script>

<form class="toolbar" onsubmit={(event) => { event.preventDefault(); void page.find() }}><input class="search" type="search" aria-label="Find a user" placeholder="Username, full email address or account id" autocomplete="off" bind:value={page.query} /><button class="primary" type="submit" disabled={!page.query.trim()}>Find</button></form>
{#each page.unread as { id, name, done, failed } (id)}
  {#if failed}
    <div class="health-failed account-unread"><span role="alert"><strong>{name}:</strong> {done} Its status could not be loaded again.</span><button type="button" aria-label={`Open ${name}`} onclick={() => page.open(id)}>Open</button></div>
  {:else}
    <p class="account-unread" role="status"><strong>{name}:</strong> {done} Checking its status…</p>
  {/if}
{/each}
{#if page.lookup === 'failed'}<p class="message error" role="alert">{page.lookupProblem}</p>{/if}
{#if page.lookup === 'done' && page.users.length === 0}<p class="empty">No account has that username, email address or id.</p>{/if}
<div class="split-view user-results">
  {#if page.users.length}
    <section class="table-panel">
      <table>
        <thead><tr><th>Account</th><th>Beta</th><th>Sessions</th><th>Devices</th><th>Status</th></tr></thead>
        <tbody>
          {#each page.users as user (user.id)}
            <tr tabindex="0" onclick={() => page.open(user.id)} onkeydown={(event) => activateRow(event, () => page.open(user.id))}>
              <td><strong>{accountName(user)}</strong><small>{user.username ? user.email || 'No recovery email' : user.emailVerified ? 'Verified' : 'Unverified'}</small></td>
              <td><span aria-hidden="true">Beta</span>{user.betaAccess ? user.ready ? 'Eligible' : 'Pending verification' : 'Not granted'}</td>
              <td><span aria-hidden="true">Sessions</span>{user.sessionCount}</td>
              <td><span aria-hidden="true">Devices</span>{user.deviceCount}</td>
              <td>{page.outdated.includes(user.id) ? 'Not refreshed' : user.suspendedAt ? 'Suspended' : 'Active'}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </section>
  {/if}
  {#if page.selected}<AccountDetail {session} {page} user={page.selected} />{/if}
  {#if session.canEditUsers}<SignUpInvites inviteCreation={page.inviteCreation} mailTestInvites={session.mailTestInvites} {date} showError={(reason) => session.showError(reason)} disabled={session.busy} />{/if}
</div>
