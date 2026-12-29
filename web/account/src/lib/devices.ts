import type { DesktopDevice } from './auth'

export type DeviceKind = 'computer' | 'phone'

const names: Record<string, string> = { linux: 'Linux', windows: 'Windows', macos: 'macOS', darwin: 'macOS', android: 'Android', ios: 'iOS' }
const updatable = ['linux', 'windows']
const endsSoonDays = 14

export function platformName(value?: string): string {
  return value ? names[value.toLowerCase()] ?? value : ''
}

export function deviceKind(description: string | undefined): DeviceKind {
  return /android|iphone|ipad|ios\b|phone/i.test(description ?? '') ? 'phone' : 'computer'
}

export function browserKind(label: string | undefined): 'phone' | 'browser' {
  return deviceKind(label) === 'phone' ? 'phone' : 'browser'
}

export function kindOfDevice(device: Pick<DesktopDevice, 'platform' | 'deviceName'>): DeviceKind {
  return deviceKind(device.platform || device.deviceName)
}

function parts(version: string | undefined): number[] | null {
  const match = /^(\d+)\.(\d+)\.(\d+)$/.exec(version ?? '')
  return match ? match.slice(1).map(Number) : null
}

export function newerVersion(device: Pick<DesktopDevice, 'platform' | 'appVersion'>, latest: string | undefined): string | null {
  if (!updatable.includes(device.platform?.toLowerCase() ?? '')) return null
  const installed = parts(device.appVersion)
  const newest = parts(latest)
  if (!installed || !newest) return null
  const differs = newest.findIndex((part, index) => part !== installed[index])
  return differs >= 0 && newest[differs] > installed[differs] ? latest! : null
}

export function endsSoon(device: Pick<DesktopDevice, 'expiresAt'>, now: number): boolean {
  const left = Date.parse(device.expiresAt) - now
  return left > 0 && left < endsSoonDays * 86_400_000
}
