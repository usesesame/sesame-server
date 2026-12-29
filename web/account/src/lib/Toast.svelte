<script lang="ts">
  import { cubicIn, quintOut } from 'svelte/easing'
  import Icon from './Icon.svelte'
  import { slip } from './motion'

  interface Props {
    notice?: string
    error?: string
  }

  let { notice = $bindable(''), error = $bindable('') }: Props = $props()
  const showFor = 6000
  const text = $derived(error || notice)

  function expire() {
    if (error) return
    const timer = setTimeout(() => { notice = '' }, showFor)
    return () => clearTimeout(timer)
  }
</script>

<div class="toasts">
  {#if text}
    {#key text}
      <div class="toast" class:trouble={error} {@attach expire} in:slip={{ duration: 540, easing: quintOut }} out:slip={{ duration: 240, easing: cubicIn }}>
        <Icon name={error ? 'error' : 'ok'} size={18} />
        <p role={error ? 'alert' : 'status'}>{text}</p>
        {#if error}<button type="button" aria-label="Close message" onclick={() => { error = '' }}><Icon name="close" size={14} /></button>{/if}
      </div>
    {/key}
  {/if}
</div>
