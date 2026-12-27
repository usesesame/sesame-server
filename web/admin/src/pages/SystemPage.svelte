<script lang="ts">
  import SystemWorkspace from '../lib/system/SystemWorkspace.svelte'
  import type { SystemState } from './systemState.svelte'

  const { page }: { page: SystemState } = $props()
  const refresh = () => page.refresh()
</script>

<SystemWorkspace onRefresh={refresh} snapshot={page.snapshot} mail={page.mail} failure={page.failure} />
