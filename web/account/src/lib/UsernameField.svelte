<script lang="ts">
  import { onDestroy } from 'svelte'
  import Icon from './Icon.svelte'
  import { ApiError } from './api'
  import { checkUsername } from './auth'
  import { normalizeUsername, usernameProblem } from './usernames'

  export let id: string
  export let value = ''
  export let label = 'Username'
  export let disabled = false
  export let error = ''
  export let input: HTMLInputElement | undefined = undefined

  type Status = 'idle' | 'checking' | 'available' | 'taken' | 'refused'
  let status: Status = 'idle'
  let checkedName = ''
  let checking: AbortController | undefined

  $: name = normalizeUsername(value)
  $: if (name !== checkedName && status !== 'checking') status = 'idle'
  $: message = error || (status === 'taken' ? 'That username is taken.' : status === 'refused' ? "You can't use that username." : '')
  $: describedBy = [`${id}-hint`, message ? `${id}-error` : ''].filter(Boolean).join(' ')

  onDestroy(() => checking?.abort())

  function settle(verdict: Exclude<Status, 'checking'>) {
    checking?.abort()
    checking = undefined
    checkedName = name
    status = verdict
  }

  export function markTaken() {
    settle('taken')
  }

  export function markRefused() {
    settle('refused')
  }

  async function check() {
    if (!name || usernameProblem(name) || name === checkedName) return
    checking?.abort()
    const controller = new AbortController()
    const requested = name
    checking = controller
    status = 'checking'
    let verdict: Exclude<Status, 'checking'>
    try {
      verdict = await checkUsername(requested, controller.signal) ? 'available' : 'taken'
    } catch (reason) {
      verdict = reason instanceof ApiError && reason.code === 'invalid_username' ? 'refused' : 'idle'
    }
    if (controller.signal.aborted) return
    checking = undefined
    if (requested !== name || verdict === 'idle') {
      status = 'idle'
      return
    }
    checkedName = requested
    status = verdict
  }

</script>

<div class="field">
  <label for={id}>{label}</label>
  <input
    {id}
    bind:this={input}
    type="text"
    bind:value
    on:blur={() => void check()}
    aria-invalid={message ? 'true' : undefined}
    aria-describedby={describedBy}
    autocomplete="username"
    autocapitalize="none"
    spellcheck="false"
    required
    maxlength="64"
    {disabled}
  />
  <p id={`${id}-hint`} class="field-hint" aria-live="polite">{status === 'checking' ? 'Checking…' : status === 'available' ? `${name} is free.` : 'It is also your Sesame address.'}</p>
  {#if message}<p id={`${id}-error`} class="inline-notice inline-danger"><Icon name="error" size={15} />{message}</p>{/if}
</div>
