<script lang="ts">
  import { follow } from '../../shell/follow'

  const { options, value, label, onPick }: { options: { id: number; name: string }[]; value: number; label: string; onPick: (id: number) => void } = $props()
</script>

<div class="segments" role="group" aria-label={label} {@attach follow(value)}>
  <i class="marker" aria-hidden="true"></i>
  {#each options as option (option.id)}<button type="button" aria-pressed={value === option.id} onclick={() => onPick(option.id)}>{option.name}</button>{/each}
</div>
