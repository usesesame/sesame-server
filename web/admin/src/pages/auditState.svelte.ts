import { apiURL, request } from '../lib/api'
import type { AuditEntry } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class AuditState implements PageState {
  entries = $state.raw<AuditEntry[]>([])
  action = $state('')
  admin = $state('')
  from = $state('')
  to = $state('')
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  enter() {
    return this.load()
  }

  #query() {
    const query = new URLSearchParams({ size: '100' })
    if (this.action) query.set('action', this.action)
    if (this.admin && this.#session.canAuditAll) query.set('admin', this.admin)
    if (this.from) query.set('from', new Date(this.from).toISOString())
    if (this.to) query.set('to', new Date(this.to).toISOString())
    return query.toString()
  }

  async load() {
    try {
      const path = this.#session.canAuditAll ? '/v1/admin/audit' : '/v1/admin/audit/me'
      this.entries = (await request<{ entries: AuditEntry[] }>(`${path}?${this.#query()}`)).entries
    } catch (reason) {
      this.#session.showError(reason)
    }
  }

  async exportCSV() {
    try {
      const response = await fetch(`${apiURL}/v1/admin/audit/export?${this.#query()}`, { credentials: 'include' })
      if (!response.ok) throw new Error('The audit export could not be created.')
      const blob = await response.blob()
      if (!this.#session.canAuditAll) return
      const objectURL = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = objectURL
      link.download = 'sesame-admin-audit.csv'
      link.click()
      URL.revokeObjectURL(objectURL)
    } catch (reason) {
      this.#session.showError(reason)
    }
  }
}
