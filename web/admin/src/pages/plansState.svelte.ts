import { mutate, request } from '../lib/api'
import type { Plan } from '../lib/types'
import type { PageState, SessionState } from '../session/session.svelte'

export class PlansState implements PageState {
  plans = $state<Plan[]>([])
  readonly #session: SessionState

  constructor(session: SessionState) {
    this.#session = session
  }

  async enter(turn: number) {
    try {
      this.plans = (await request<{ plans: Plan[] }>('/v1/admin/plans')).plans
    } catch (reason) {
      this.#session.showLoadError(turn, reason)
    }
  }

  async save(plan: Plan) {
    try {
      await mutate(`/v1/admin/plans/${plan.id}`, 'PATCH', plan)
      this.#session.showNotice(`${plan.name} saved.`)
    } catch (reason) {
      this.#session.showError(reason)
    }
  }
}
