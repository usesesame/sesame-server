import { ApiError } from './api'
import { getRegistrationStatus } from './auth'

export async function emailDeliveryAvailable(): Promise<boolean> {
  try {
    return (await getRegistrationStatus()).emailDeliveryAvailable === true
  } catch {
    return false
  }
}

export function emailDisabled(reason: unknown): boolean {
  return reason instanceof ApiError && reason.status === 503 && reason.code === 'email_unavailable'
}
