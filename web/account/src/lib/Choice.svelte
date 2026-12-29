<script lang="ts" generics="Value extends string">
  import { tick } from 'svelte'
  import Icon from './Icon.svelte'
  import { handleMenuItemKeydown, handleMenuTriggerKeydown, menuItemsIn } from './menu-keys'

  export let label: string
  export let options: readonly { value: Value; label: string }[]
  export let value: Value

  const id = label.toLowerCase().replaceAll(' ', '-')
  let container: HTMLDivElement
  let trigger: HTMLButtonElement
  let open = false
  let above = false
  $: selected = options.findIndex(option => option.value === value)

  function close(focus: boolean) {
    open = false
    if (focus) trigger.focus({ preventScroll: true })
  }

  async function show(index: number) {
    const rect = trigger.getBoundingClientRect()
    const below = window.innerHeight - rect.bottom
    above = below < Math.min(320, window.innerHeight * 0.4) + 8 && rect.top > below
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
    value = next
  }
</script>

<svelte:window on:pointerdown={outside} on:focusin={outside} />

<div class="field choice" bind:this={container}>
  <span class="choice-label">{label}</span>
  <div class="choice-field">
    <button type="button" class="choice-trigger" bind:this={trigger} {value}
      aria-label={label} aria-describedby={id} aria-haspopup="menu" aria-expanded={open}
      on:keydown={(event) => handleMenuTriggerKeydown(event, show)}
      on:click={() => open ? close(true) : show(Math.max(0, selected))}>
      <span {id}>{options[selected]?.label ?? value}</span>
      <Icon name="chevron" />
    </button>
    {#if open}
      <div class="choice-menu" class:above role="menu" aria-label={label}>
        {#each options as option (option.value)}
          <button type="button" role="menuitemradio" aria-checked={option.value === value} tabindex="-1"
            on:keydown={(event) => handleMenuItemKeydown(event, container, close)}
            on:click={() => pick(option.value)}>
            {option.label}
            {#if option.value === value}<Icon name="check" />{/if}
          </button>
        {/each}
      </div>
    {/if}
  </div>
</div>
