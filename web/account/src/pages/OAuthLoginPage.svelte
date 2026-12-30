<script lang="ts">
  import { requestEmailVerification, signOut, type Account, type AuthState } from '../lib/auth'
  import {
    appAddress,
    approveOIDCRequest,
    describeOIDCScope,
    formatOIDCClientName,
    getOIDCRequest,
    isValidOIDCRequestId,
    type OIDCAuthRequest,
  } from '../lib/oidc'
  import Icon from '../lib/Icon.svelte'
  import BrandMark from '../lib/BrandMark.svelte'
  import ConfirmPersonForm from '../lib/ConfirmPersonForm.svelte'
  import Notice from '../lib/Notice.svelte'
  import { accountLabel } from '../lib/usernames'

  export let account: Account | null = null
  export let authState: AuthState = { state: 'loading' }
  export let requestId = ''
  export let onSignedOut: () => void = () => {}

  let loadingRequest = false
  let loadedForId = ''
  let oidcRequest: OIDCAuthRequest | null = null
  let error = ''
  let approving = false
  let resending = false
  let verificationSent = false
  let switching = false
  let leaving = false
  let opening = false

  $: validId = isValidOIDCRequestId(requestId)
  $: nextPath = validId ? `/oauth/login?id=${encodeURIComponent(requestId)}` : ''
  $: loginHref = nextPath ? `/login?next=${encodeURIComponent(nextPath)}` : '/login'
  $: registerHref = nextPath ? `/register?next=${encodeURIComponent(nextPath)}` : '/register'
  $: backToApp = oidcRequest ? appAddress(oidcRequest) : ''
  $: appName = oidcRequest ? formatOIDCClientName(oidcRequest.clientId) : 'Sesame'

  $: if (validId && authState.state === 'anonymous' && !account && !leaving) {
    leaving = true
    window.location.replace(loginHref)
  }

  $: if (validId && authState.state === 'authenticated' && account?.ready && loadedForId !== requestId) {
    loadedForId = requestId
    void loadRequest(requestId)
  }

  async function loadRequest(id: string) {
    loadingRequest = true
    error = ''
    try {
      oidcRequest = await getOIDCRequest(id)
      if (oidcRequest.skipConfirm) {
        opening = true
        await approve()
      }
    } catch (reason) {
      oidcRequest = null
      error = reason instanceof Error ? reason.message : 'This sign-in request is invalid or expired.'
    } finally {
      loadingRequest = false
    }
  }

  async function approve() {
    if (!oidcRequest) return
    approving = true
    error = ''
    try {
      const redirectUrl = await approveOIDCRequest(oidcRequest.requestId)
      window.location.replace(redirectUrl)
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Could not complete sign-in.'
      approving = false
      opening = false
    }
  }

  async function resendVerification() {
    resending = true
    error = ''
    try {
      await requestEmailVerification()
      verificationSent = true
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Could not send a verification email right now.'
    } finally {
      resending = false
    }
  }

  async function switchAccount() {
    switching = true
    error = ''
    try {
      await signOut()
      onSignedOut()
      window.location.assign(loginHref)
    } catch (reason) {
      error = reason instanceof Error ? reason.message : 'Sign out is temporarily unavailable.'
      switching = false
    }
  }
</script>

<section class="auth-page">
  <div class="auth-column">
    <BrandMark kind="auth-mark" />

    {#if !validId}
      <h1>Sign-in link expired</h1>
      <div class="auth-form">
        <p>This app sign-in request is missing or invalid. Start sign-in again from the Sesame app.</p>
        <a class="button" href="/account">Open account</a>
      </div>
    {:else if opening}
      <h1>Opening {appName}</h1>
      <div class="auth-form">
        <p class="auth-loading"><span class="auth-spinner" aria-hidden="true"></span>One moment…</p>
      </div>
    {:else if authState.state === 'loading' || leaving}
      <h1>Continue with Sesame</h1>
      <div class="auth-form">
        <p class="auth-loading"><span class="auth-spinner" aria-hidden="true"></span>Checking your Sesame session…</p>
      </div>
    {:else if !account}
      <h1>Continue with Sesame</h1>
      <div class="auth-form">
        <a class="button auth-submit" href={loginHref}>Sign in</a>
        <a class="button button-secondary" href={registerHref}>Create account</a>
      </div>
    {:else if !account.ready}
      <h1>Verify your email first</h1>
      <p class="auth-lede">Signed in as {accountLabel(account)}.</p>
      <div class="auth-form">
        {#if verificationSent}
          <Notice title="A fresh verification link is on its way to your email." role="status" />
        {/if}
        {#if error}
          <p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error}</p>
        {/if}
        <button class="button auth-submit" type="button" disabled={resending} on:click={() => void resendVerification()}>
          {resending ? 'Sending link…' : 'Resend verification email'}
        </button>
        <button class="button button-soft" type="button" disabled={switching} on:click={() => void switchAccount()}>
          Use a different account
        </button>
      </div>
    {:else if oidcRequest?.signInAgain}
      <h1>Confirm it's you</h1>
      <p class="auth-lede">Signed in as {accountLabel(account)}.</p>
      <ConfirmPersonForm onConfirmed={() => loadRequest(requestId)} />
      {#if error}<p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error}</p>{/if}
      <p class="auth-switch">Not you? <button class="inline-action" type="button" disabled={switching} on:click={() => void switchAccount()}>Use a different account</button></p>
      {#if backToApp}<p class="auth-switch"><a href={backToApp}>Back to {appName}</a></p>{/if}
    {:else if loadingRequest}
      <h1>Continue with Sesame</h1>
      <div class="auth-form">
        <p class="auth-loading"><span class="auth-spinner" aria-hidden="true"></span>Loading sign-in details…</p>
      </div>
    {:else if oidcRequest}
      <h1>Continue to {appName}</h1>
      <p class="auth-lede">Signed in as {accountLabel(account)}.</p>
      <div class="auth-form">
        <p>{appName} will be allowed to:</p>
        <ul class="oauth-scope-list">
          {#each oidcRequest.scopes as scope (scope)}
            <li><Icon name="check" size={14} /><span>{describeOIDCScope(scope)}</span></li>
          {/each}
        </ul>
        {#if error}
          <p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error}</p>
        {/if}
        <button class="button auth-submit" type="button" disabled={approving} aria-busy={approving} on:click={() => void approve()}>
          {#if approving}<span class="spin" aria-hidden="true"><Icon name="spin" /></span>{/if}
          {approving ? `Opening ${appName}…` : `Continue to ${appName}`}
        </button>
        <button class="button button-soft" type="button" disabled={approving || switching} on:click={() => void switchAccount()}>
          Use a different account
        </button>
      </div>
    {:else}
      <h1>Sign-in request expired</h1>
      <div class="auth-form">
        <p class="inline-notice inline-danger form-error" role="alert"><Icon name="error" size={15} />{error || 'This sign-in request is invalid or expired.'}</p>
        <a class="button button-secondary" href="/account">Open account</a>
      </div>
    {/if}
  </div>
</section>

<style>
  .oauth-scope-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .oauth-scope-list li {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 0.92rem;
    color: var(--text-2);
  }
</style>
