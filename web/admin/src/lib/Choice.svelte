<script lang="ts" module>
  export function asOptions(entries: [string, string][]) {
    return entries.map(([value, label]) => ({ value, label }))
  }
</script>

<script lang="ts" generics="Value extends string | number">
  import { tick } from 'svelte'
  import { handleMenuItemKeydown, handleMenuTriggerKeydown, menuItemsIn } from './menuKeys'

  const { label, options, value, onPick, placeholder = '', disabled = false, hideLabel = false }: {
    label: string
    options: readonly { value: Value; label: string }[]
    value: Value | ''
    onPick: (value: Value) => void
    placeholder?: string
    disabled?: boolean
    hideLabel?: boolean
  } = $props()

  const id = $props.id()
  let container: HTMLDivElement
  let trigger: HTMLButtonElement
  let open = $state(false)
  let above = $state(false)
  const selected = $derived(options.findIndex((option) => option.value === value))

  function close(focus: boolean) {
    open = false
    if (focus) trigger.focus({ preventScroll: true })
  }

  async function show(index: number) {
    const rect = trigger.getBoundingClientRect()
    above = window.innerHeight - rect.bottom < 400 && rect.top > window.innerHeight - rect.bottom
    open = true
    await tick()
    menuItemsIn(container).at(index)?.focus()
  }

  function outside(event: Event) {
    if (open && !container.contains(event.target as Node)) close(false)
  }

  function dropSecondClick(event: MouseEvent) {
    if (event.detail < 2) return
    event.preventDefault()
    event.stopImmediatePropagation()
  }

  function pick(next: Value) {
    window.addEventListener('click', dropSecondClick, { capture: true, once: true })
    close(true)
    if (next !== value) onPick(next)
  }
</script>

<svelte:window onpointerdown={outside} onfocusin={outside} />

<div class="confirm-field choice" bind:this={container}>
  {#if !hideLabel}<span class="choice-label">{label}</span>{/if}
  <div class="choice-field">
    <button type="button" class="choice-trigger" bind:this={trigger} {value} {disabled}
      aria-label={label} aria-describedby={id} aria-haspopup="menu" aria-expanded={open}
      onkeydown={(event) => handleMenuTriggerKeydown(event, show)}
      onclick={() => open ? close(true) : show(Math.max(0, selected))}>
      <span {id}>{options[selected]?.label ?? placeholder}</span>
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6" /></svg>
    </button>
    {#if open}
      <div class="choice-menu" class:above role="menu" aria-label={label}>
        {#each options as option (option.value)}
          <button type="button" role="menuitemradio" aria-checked={option.value === value} tabindex="-1" value={option.value}
            onkeydown={(event) => handleMenuItemKeydown(event, container, close)}
            onclick={() => pick(option.value)}>
            {option.label}
            {#if option.value === value}<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m5 12.500 4.500 4.500L19 7.500" /></svg>{/if}
          </button>
        {/each}
      </div>
    {/if}
  </div>
</div>
