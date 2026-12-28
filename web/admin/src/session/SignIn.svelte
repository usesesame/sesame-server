<script lang="ts">
  import { mutate } from '../lib/api'
  import type { AdminIdentity, AdminSetup, SessionState } from './session.svelte'

  const { session, setup }: { session: SessionState; setup: AdminSetup | null } = $props()

  let email = $state('')
  let password = $state('')
  let code = $state('')

  async function enter(path: string, body: Record<string, string>, onAccepted?: () => void) {
    session.busy = true
    session.error = ''
    try {
      session.applyIdentity(await mutate<AdminIdentity>(path, 'POST', body))
      onAccepted?.()
      password = ''
      code = ''
      await session.openPage('overview')
    } catch (reason) {
      session.showError(reason)
    } finally {
      session.busy = false
    }
  }

  async function login(event: SubmitEvent) {
    event.preventDefault()
    if (session.busy || !email || !password || code.length !== 6) return
    await enter('/v1/admin/auth/login', { email, password, code })
  }

  async function completeSetup(event: SubmitEvent) {
    event.preventDefault()
    if (session.busy || !setup || password.length < 12 || code.length !== 6) return
    await enter('/v1/admin/auth/setup/complete', { token: setup.token, password, code }, () => history.replaceState({}, '', '/'))
  }
</script>

<main class="auth-shell">
  <section class="auth-panel">
    <div class="brand"><img src="/favicon.svg" alt="" /><span>Sesame</span><small>Administration</small></div>
    {#if setup}
      <h1>Secure your admin account</h1><p>Use an authenticator app to add this key, then confirm a current code. MFA is required for every administrator.</p>
      <form onsubmit={completeSetup}>
        <label>Admin email<input value={setup.email} disabled /></label>
        <label>Authenticator secret<input value={setup.secret} readonly onfocus={(event) => event.currentTarget.select()} /></label>
        <details><summary>Authenticator URI</summary><code class="wrap">{setup.uri}</code></details>
        <label>New password<input type="password" bind:value={password} minlength="12" maxlength="1024" autocomplete="new-password" /></label>
        <label>Six-digit code<input bind:value={code} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
        <button type="submit" class="primary" disabled={session.busy || password.length < 12 || code.length !== 6}>Finish setup</button>
      </form>
    {:else}
      <h1>Admin sign in</h1><p>This is separate from a Sesame website account.</p>
      <form onsubmit={login}>
        <label>Email<input type="email" bind:value={email} autocomplete="username" /></label>
        <label>Password<input type="password" bind:value={password} autocomplete="current-password" /></label>
        <label>Six-digit code<input bind:value={code} inputmode="numeric" pattern={'[0-9]{6}'} maxlength="6" autocomplete="one-time-code" /></label>
        <button type="submit" class="primary" disabled={session.busy || !email || !password || code.length !== 6}>Sign in</button>
      </form>
    {/if}
    {#if session.error}<p class="message error" role="alert">{session.error}</p>{/if}
  </section>
</main>
