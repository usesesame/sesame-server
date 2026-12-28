import { APIError, mutate, request } from '../lib/api'
import type { ChromeListingState, ExtensionPublication, Release } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export type ReleaseCommand = 'publish' | 'rollout' | 'emergency-stop' | 'withdraw'
export type ExtensionPackage = { store: string; version: string; packageSha256: string; filename: string; packageBytes: number }

function has(reason: unknown, code: string): reason is APIError {
  return reason instanceof APIError && reason.code === code
}

export class ReleasesState implements PageState {
  releases = $state.raw<Release[]>([])
  publications = $state.raw<ExtensionPublication[]>([])
  chromeListing = $state.raw<ChromeListingState | null>(null)
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    try {
      this.releases = (await request<{ releases: Release[] }>('/v1/admin/releases')).releases
      const extensionData = await request<{ publications: ExtensionPublication[]; chrome?: ChromeListingState }>('/v1/admin/extension-publications')
      this.publications = extensionData.publications ?? []
      this.chromeListing = extensionData.chrome ?? null
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    }
  }

  async command(release: Release, command: ReleaseCommand) {
    const body = command === 'rollout'
      ? { expectedManifestRevision: release.manifestRevision, rolloutPercent: release.rolloutPercent }
      : { expectedManifestRevision: release.manifestRevision }
    try {
      await mutate(`/v1/admin/releases/${release.id}/${command}`, 'POST', body)
      await this.#reload('Release updated.')
    } catch (reason) {
      if (has(reason, 'release_manifest_conflict')) await this.#reload('Release state reloaded. Try the command again.')
      else this.#session.showError(reason)
    }
  }

  async transition(publication: ExtensionPublication, to: string, evidence: Record<string, string>) {
    const body = { expectedStateRevision: publication.stateRevision, to, evidence }
    try {
      await mutate(`/v1/admin/extension-publications/${publication.id}/transition`, 'POST', body)
      await this.#reload('Extension publication updated.')
    } catch (reason) {
      if (has(reason, 'extension_publication_state_conflict')) await this.#reload('Publication state reloaded. Try the command again.')
      else if (has(reason, 'extension_publication_conflict')) this.#session.showError(new APIError('That package is already recorded with different evidence. The reviewed digest is immutable.', reason.status, reason.code))
      else this.#session.showError(reason)
    }
  }

  async accept(input: ExtensionPackage) {
    try {
      await mutate('/v1/admin/extension-publications', 'POST', input)
      await this.#reload('Extension package recorded.')
    } catch (reason) {
      if (has(reason, 'extension_publication_conflict')) await this.#reload('That package is already recorded with different evidence.')
      else this.#session.showError(reason)
    }
  }

  async setExtensionVisible(visible: boolean, select: HTMLSelectElement) {
    const session = this.#session
    select.disabled = true
    try {
      await mutate('/v1/admin/flags/browser_extension_visible', 'PATCH', { value: String(visible) })
    } catch (reason) {
      select.value = String(!visible)
      select.disabled = !session.canEditFlags
      session.showError(reason)
      return
    }
    await session.openPage('releases')
    select.disabled = !session.canEditFlags
    if (session.error) return
    const linked = this.chromeListing?.public.some((entry) => entry.store === 'chrome' && entry.status === 'published') ?? false
    if (!visible) session.showNotice('The extension is now hidden on the website.')
    else if (linked) session.showNotice('The website now links to the Chrome Web Store.')
    else session.showNotice('The switch is on, but the website shows nothing until the server has the Chrome extension id.')
  }

  async #reload(notice: string) {
    await this.#session.openPage('releases')
    this.#session.showNotice(notice)
  }
}
