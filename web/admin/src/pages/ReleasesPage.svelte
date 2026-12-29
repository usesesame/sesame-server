<script lang="ts">
  import ExtensionStoresWorkspace from '../lib/releases/ExtensionStoresWorkspace.svelte'
  import ReleaseWorkspace from '../lib/releases/ReleaseWorkspace.svelte'
  import type { SessionState } from '../session/session.svelte'
  import type { ReleasesState } from './releasesState.svelte'

  const { session, page }: { session: SessionState; page: ReleasesState } = $props()
</script>

<ReleaseWorkspace releases={page.releases} canManage={session.canManageReleases} onCommand={(release, command) => page.command(release, command)} />
<ExtensionStoresWorkspace publications={page.publications} canManage={session.canManageReleases} onTransition={(publication, to, evidence) => page.transition(publication, to, evidence)} onAccept={(input) => page.accept(input)} chrome={page.chromeListing} canShow={session.canEditFlags && !session.confirmBusy} onSetVisible={(visible) => page.setExtensionVisible(visible)} />
