import { mutate, request } from '../lib/api'
import type { AdminAccount, Role } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class AdministratorsState implements PageState {
  admins = $state.raw<AdminAccount[]>([])
  stagedRole = $state.raw<{ id: string; role: Role } | null>(null)
  inviteEmail = $state('')
  inviteRole = $state<Role>('support')
  inviteURL = $state('')
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    this.stagedRole = null
    try {
      this.admins = (await request<{ admins: AdminAccount[] }>('/v1/admin/admins')).admins
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    }
  }

  leave() {
    this.stagedRole = null
  }

  async invite() {
    try {
      const result = await mutate<{ setupUrl: string }>('/v1/admin/admins', 'POST', { email: this.inviteEmail, role: this.inviteRole })
      this.inviteURL = result.setupUrl
      this.inviteEmail = ''
      await this.#session.openPage('admins')
      this.#session.showNotice('Administrator invited. Share the one-time link through a trusted channel.')
    } catch (reason) {
      this.#session.showError(reason)
    }
  }

  stage(admin: AdminAccount, role: Role) {
    this.stagedRole = role === admin.role ? null : { id: admin.id, role }
  }

  applyStaged(admin: AdminAccount) {
    if (this.stagedRole?.id !== admin.id) return
    const { role } = this.stagedRole
    return this.#send(admin, { role, suspended: admin.suspended }, () => { this.stagedRole = null })
  }

  toggleSuspended(admin: AdminAccount) {
    return this.#send(admin, { role: admin.role, suspended: !admin.suspended })
  }

  remove(admin: AdminAccount) {
    return this.#send(admin)
  }

  async #send(admin: AdminAccount, change?: Pick<AdminAccount, 'role' | 'suspended'>, onFailure?: () => void) {
    const session = this.#session
    if (session.confirmBusy) return
    session.confirmBusy = true
    try {
      await (change ? mutate(`/v1/admin/admins/${admin.id}`, 'PATCH', change) : mutate(`/v1/admin/admins/${admin.id}`, 'DELETE'))
      if (change) this.admins = this.admins.map((entry) => entry.id === admin.id ? { ...entry, ...change } : entry)
      await session.openPage('admins')
      session.showNotice(change ? 'Administrator updated.' : 'Administrator deleted.')
    } catch (reason) {
      onFailure?.()
      session.showError(reason)
    } finally {
      session.confirmBusy = false
    }
  }
}
