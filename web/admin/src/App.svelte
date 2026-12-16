<script lang="ts">
  import AdminSession from './AdminSession.svelte'

  let session = $state(0)
</script>

{#key session}
  <AdminSession restore={session === 0} onSignedOut={() => session++} />
{/key}
