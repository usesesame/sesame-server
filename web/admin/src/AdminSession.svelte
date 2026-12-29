<script lang="ts">
  import { onMount, untrack } from 'svelte'
  import { mutate, request } from './lib/api'
  import AccountsPage from './pages/accounts/AccountsPage.svelte'
  import { AccountsState } from './pages/accounts/accountsState.svelte'
  import AdministratorsPage from './pages/AdministratorsPage.svelte'
  import { AdministratorsState } from './pages/administratorsState.svelte'
  import AuditPage from './pages/AuditPage.svelte'
  import { AuditState } from './pages/auditState.svelte'
  import FlagsPage from './pages/FlagsPage.svelte'
  import { FlagsState } from './pages/flagsState.svelte'
  import MailPage from './pages/MailPage.svelte'
  import { MailState } from './pages/mailState.svelte'
  import MailStatus from './pages/MailStatus.svelte'
  import OverviewPage from './pages/OverviewPage.svelte'
  import { OverviewState } from './pages/overviewState.svelte'
  import PlansPage from './pages/PlansPage.svelte'
  import { PlansState } from './pages/plansState.svelte'
  import ReleasesPage from './pages/ReleasesPage.svelte'
  import { ReleasesState } from './pages/releasesState.svelte'
  import SupportPage from './pages/support/SupportPage.svelte'
  import { SupportState } from './pages/support/supportState.svelte'
  import SystemPage from './pages/SystemPage.svelte'
  import { SystemState } from './pages/systemState.svelte'
  import { SessionState, type AdminIdentity, type AdminSetup } from './session/session.svelte'
  import SignIn from './session/SignIn.svelte'
  import StepUpDialog from './session/StepUpDialog.svelte'
  import Shell from './shell/Shell.svelte'

  const { restore, onSignedOut }: { restore: boolean; onSignedOut: () => void } = $props()

  const session = new SessionState()
  const pages = {
    overview: new OverviewState(session),
    support: new SupportState(session),
    users: new AccountsState(session),
    mail: new MailState(session),
    flags: new FlagsState(session),
    releases: new ReleasesState(session),
    plans: new PlansState(session),
    admins: new AdministratorsState(session),
    audit: new AuditState(session),
    system: new SystemState(session),
  }
  session.connect(pages)

  let loading = $state(untrack(() => restore))
  let setup = $state.raw<AdminSetup | null>(null)

  onMount(() => () => pages.support.stopSearch())

  onMount(async () => {
    if (!restore) return
    const token = new URL(location.href).searchParams.get('token')
    if (token) await beginSetup(token)
    else await resume()
    loading = false
  })

  async function beginSetup(token: string) {
    setup = { token, email: '', secret: '', uri: '' }
    try {
      const { email, secret, uri } = await mutate<Omit<AdminSetup, 'token'>>('/v1/admin/auth/setup/begin', 'POST', { token })
      setup = { token, email, secret, uri }
    } catch (reason) {
      session.showError(reason)
    }
  }

  async function resume() {
    try {
      session.applyIdentity(await request<AdminIdentity>('/v1/admin/auth/me'))
      void session.openPage('overview')
    } catch {
      session.me = null
    }
  }

  async function signOut() {
    if (session.signingOut) return
    session.signingOut = true
    try {
      await mutate('/v1/admin/auth/logout', 'POST')
      session.signedOut()
      onSignedOut()
    } catch (reason) {
      session.signingOut = false
      session.showError(reason)
    }
  }
</script>

{#if loading}
  <main class="center"><span class="spinner" aria-label="Loading"></span></main>
{:else if !session.me}
  <SignIn {session} {setup} />
{:else}
  <Shell {session} reading={session.page === 'support' && !!pages.support.selected} onSignOut={signOut}>
    {#snippet headAction()}
      {#if session.page === 'support' && session.canSupport}
        <button class="manage-replies" aria-expanded={pages.support.savedReplies.open} onclick={() => { pages.support.savedReplies.open = !pages.support.savedReplies.open }}>Saved replies</button>
      {:else if session.page === 'mail'}
        <MailStatus live={pages.mail.live} />
      {/if}
    {/snippet}
    {#if session.page === 'overview'}
      <OverviewPage {session} page={pages.overview} onOpenQueue={(filter) => pages.support.openQueue(filter)} />
    {:else if session.page === 'support'}
      <SupportPage {session} page={pages.support} />
    {:else if session.page === 'users'}
      <AccountsPage {session} page={pages.users} />
    {:else if session.page === 'mail'}
      <MailPage {session} page={pages.mail} onOpenAccount={(id) => pages.users.show(id)} />
    {:else if session.page === 'flags'}
      <FlagsPage {session} page={pages.flags} />
    {:else if session.page === 'plans'}
      <PlansPage {session} page={pages.plans} />
    {:else if session.page === 'releases'}
      <ReleasesPage {session} page={pages.releases} />
    {:else if session.page === 'admins'}
      <AdministratorsPage {session} page={pages.admins} />
    {:else if session.page === 'audit'}
      <AuditPage {session} page={pages.audit} />
    {:else if session.page === 'system'}
      <SystemPage page={pages.system} />
    {/if}
  </Shell>
{/if}
<StepUpDialog visible={!loading && !!session.me} />
