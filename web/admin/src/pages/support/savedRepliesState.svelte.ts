import { mutate, request } from '../../lib/api'
import type { SavedReply } from '../../lib/types'
import type { SessionState } from '../../session/session.svelte'

export class SavedRepliesState {
  open = $state(false)
  list = $state.raw<SavedReply[]>([])
  title = $state('')
  body = $state('')
  editingID = $state('')
  busy = $state(false)
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  get incomplete() {
    return !this.title.trim() || !this.body.trim()
  }

  async load() {
    try {
      this.list = (await request<{ savedReplies: SavedReply[] }>('/v1/admin/saved-replies')).savedReplies ?? []
    } catch (reason) {
      this.#session.showError(reason)
    }
  }

  edit(reply: SavedReply) {
    this.editingID = reply.id
    this.title = reply.title
    this.body = reply.body
  }

  clearForm() {
    this.editingID = ''
    this.title = ''
    this.body = ''
  }

  async save() {
    if (this.incomplete) return
    const input = { title: this.title, body: this.body }
    this.busy = true
    try {
      if (this.editingID) {
        await mutate(`/v1/admin/saved-replies/${this.editingID}`, 'PATCH', input)
        this.#session.showNotice('Saved reply updated.')
      } else {
        await mutate('/v1/admin/saved-replies', 'POST', input)
        this.#session.showNotice('Saved reply created.')
      }
      this.clearForm()
      await this.load()
    } catch (reason) {
      this.#session.showError(reason)
    } finally {
      this.busy = false
    }
  }

  async remove(reply: SavedReply) {
    this.#session.confirmBusy = true
    try {
      await mutate(`/v1/admin/saved-replies/${reply.id}`, 'DELETE')
      if (this.editingID === reply.id) this.clearForm()
      this.#session.pending = ''
      await this.load()
      this.#session.showNotice('Saved reply deleted.')
    } catch (reason) {
      this.#session.showError(reason)
    } finally {
      this.#session.confirmBusy = false
    }
  }
}
