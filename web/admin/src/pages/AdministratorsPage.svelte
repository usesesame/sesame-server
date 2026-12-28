<script lang="ts">
  import ConfirmRow from '../lib/ConfirmRow.svelte'
  import { date } from '../lib/format'
  import { roleLabel } from '../lib/labels'
  import type { Role } from '../lib/types'
  import type { SessionState } from '../session/session.svelte'
  import type { AdministratorsState } from './administratorsState.svelte'

  const { session, page }: { session: SessionState; page: AdministratorsState } = $props()
  const roles: Role[] = ['super', 'support', 'ops', 'billing', 'readonly']
</script>

{#if session.canEditAdmins}<section class="panel"><h2>Invite an administrator</h2><div class="toolbar"><input type="email" aria-label="Administrator email" placeholder="name@example.com" bind:value={page.inviteEmail} /><select aria-label="Role for the new administrator" bind:value={page.inviteRole}>{#each roles as role (role)}<option value={role}>{roleLabel(role)}</option>{/each}</select><button class="primary" onclick={() => page.invite()} disabled={!page.inviteEmail}>Create setup link</button></div>{#if page.inviteURL}<label>One-time setup link<input value={page.inviteURL} readonly onfocus={(event) => event.currentTarget.select()} /></label>{/if}</section>{/if}
<section class="panel" aria-label="Administrator accounts">
  {#each page.admins as admin (admin.id)}
    {@const self = admin.id === session.me?.id}
    {@const deletion = `admin-delete:${admin.id}`}
    <div class="setting-row"><div><strong>{admin.email}</strong><small>{admin.mfaVerified ? 'MFA verified' : 'Setup pending'} · last sign-in {date(admin.lastLoginAt)}</small></div><select aria-label={`Role for ${admin.email}`} value={page.stagedRole?.id === admin.id ? page.stagedRole.role : admin.role} onchange={(event) => page.stage(admin, event.currentTarget.value as Role)} disabled={!session.canEditAdmins || session.confirmBusy}>{#each roles as role (role)}<option value={role}>{roleLabel(role)}</option>{/each}</select>{#if session.canEditAdmins}<button onclick={() => page.toggleSuspended(admin)} disabled={self || session.confirmBusy}>{admin.suspended ? 'Unsuspend' : 'Suspend'}</button><button class="danger" onclick={() => { session.pending = deletion }} disabled={self || session.confirmBusy || session.pending === deletion}>Delete</button>{/if}</div>
    {#if page.stagedRole?.id === admin.id}
      <ConfirmRow tone="change" message={`Change ${admin.email} from ${roleLabel(admin.role)} to ${roleLabel(page.stagedRole.role)}? What they can see and change follows the new role at once.`} action="Change role" busy={session.confirmBusy} onConfirm={() => page.applyStaged(admin)} onCancel={() => { page.stagedRole = null }} />
    {:else if session.pending === deletion}
      <ConfirmRow message={`Delete the administrator ${admin.email}? They lose access at once, and their audit entries remain.`} action="Delete administrator" busy={session.confirmBusy} onConfirm={() => page.remove(admin)} onCancel={() => { session.pending = '' }} />
    {/if}
  {/each}
</section>
