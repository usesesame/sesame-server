import { tick } from 'svelte'
import type { AdminAccount, Role } from '../lib/types'
import type { Page } from '../shell/pages'

export type AdminIdentity = { admin: AdminAccount; deploymentProfile?: 'operator' | 'project'; billing?: boolean; mailTestInvites?: boolean }
export type AdminSetup = { token: string; email: string; secret: string; uri: string }

export interface Message {
  showing(): boolean
}

export interface PageState {
  enter(turn: number): Promise<void>
  leave?(): void
  announce?(text: string): void
}

export class SessionState {
  me = $state.raw<AdminAccount | null>(null)
  projectProfile = $state(false)
  billingConfigured = $state(false)
  mailTestInvites = $state(false)
  signingOut = $state(false)

  page = $state<Page>('overview')
  turn = $state(0)
  menuOpen = $state(false)

  error = $state('')
  notice = $state('')
  pending = $state('')
  busy = $state(false)
  confirmBusy = $state(false)

  #pages: Record<Page, PageState> | undefined
  #said = $state(0)

  connect(pages: Record<Page, PageState>) {
    this.#pages = pages
  }

  applyIdentity(result: AdminIdentity) {
    this.mailTestInvites = result.mailTestInvites === true
    this.me = result.admin
    this.projectProfile = result.deploymentProfile === 'project'
    this.billingConfigured = result.billing === true
  }

  #is(...roles: Role[]) {
    return !!this.me && roles.includes(this.me.role)
  }

  get isSuper() { return this.#is('super') }
  get canUsers() { return this.#is('super', 'support', 'billing', 'readonly') }
  get canEditUsers() { return this.#is('super', 'support') }
  get canFlags() { return this.#is('super', 'ops', 'readonly') }
  get canEditFlags() { return this.#is('super', 'ops') }
  get canPlans() { return this.projectProfile && this.#is('super', 'billing', 'readonly') }
  get canEditPlans() { return this.#is('super', 'billing') }
  get canViewAdmins() { return this.#is('super', 'readonly') }
  get canEditAdmins() { return this.isSuper }
  get canAuditAll() { return this.#is('super', 'readonly') }
  get canSystem() { return this.me?.permissions.includes('system:read') ?? false }
  get canMail() { return this.projectProfile && this.canSystem }
  get canControlMail() { return this.me?.permissions.includes('mail:control') ?? false }
  get canManageReleases() { return this.projectProfile && (this.me?.permissions.includes('releases:write') ?? false) }
  get canViewReleases() { return this.projectProfile && (this.canManageReleases || this.#is('readonly')) }
  get canOwnerRelease() { return this.projectProfile && this.canEditFlags }
  get canSupport() { return this.#is('super', 'support') }
  get canViewSupport() { return this.canSupport || this.#is('readonly') }
  get canWriteLicences() { return this.me?.permissions.includes('licences:write') ?? false }
  get canReadDiagnostics() { return this.me?.permissions.includes('diagnostics:read') ?? false }
  get showsBilling() { return this.projectProfile && this.billingConfigured }

  canOpen(page: Page) {
    if (!this.me) return false
    switch (page) {
      case 'support': return this.canViewSupport
      case 'users': return this.canUsers
      case 'flags': return this.canFlags
      case 'releases': return this.canViewReleases
      case 'plans': return this.canPlans
      case 'admins': return this.canViewAdmins
      case 'mail': return this.canMail
      case 'system': return this.canSystem
      default: return true
    }
  }

  openPage(next: Page): Promise<void> {
    if (!this.canOpen(next) || !this.#pages) return Promise.resolve()
    if (this.page !== next) this.#pages[this.page].leave?.()
    if (this.menuOpen) {
      this.menuOpen = false
      void tick().then(() => document.getElementById('page-title')?.focus())
    }
    const turn = this.nextTurn()
    this.page = next
    this.clearMessages()
    this.pending = ''
    return this.#pages[next].enter(turn)
  }

  showLoadError(turn: number, reason: unknown) {
    if (turn === this.turn) this.showError(reason)
  }

  nextTurn() {
    this.turn += 1
    return this.turn
  }

  clearMessages() {
    this.error = ''
    this.notice = ''
  }

  showError(reason: unknown) {
    this.error = reason instanceof Error ? reason.message : 'The request failed.'
    this.notice = ''
    this.#pages?.[this.page].announce?.(`Error: ${this.error}`)
    return this.#latest()
  }

  showNotice(message: string) {
    this.notice = message
    this.error = ''
    this.#pages?.[this.page].announce?.(`Notice: ${message}`)
    return this.#latest()
  }

  #latest(): Message {
    const mine = ++this.#said
    return { showing: () => mine === this.#said && `${this.error}${this.notice}` !== '' }
  }

  signedOut() {
    this.me = null
    if (this.#pages) for (const page of Object.values(this.#pages)) page.leave?.()
  }
}
