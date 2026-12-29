import { API_ROUTES, apiRequest } from './api'
import { getAccountDownloads } from './auth'

export const SAFE_TO_SEND = 'Leave out passwords, codes, recovery keys, vault files and screenshots.'

export const browserOptions = [
  { value: '', label: 'Not checked' },
  { value: 'ready', label: 'No repair needed' },
  { value: 'needsRepair', label: 'Needs repair' },
  { value: 'hostMissing', label: 'Installation incomplete' },
  { value: 'servedElsewhere', label: 'Used by another Sesame' },
  { value: 'unsupported', label: 'Not on this system' },
]

export function browserLabel(value: string) {
  if (value === 'registrationMissing' || value === 'manifestMissing') return 'Needs repair'
  return browserOptions.find(option => option.value === value)?.label ?? value
}

async function latest(platform: string): Promise<string[]> {
  const response = await apiRequest(API_ROUTES.latestRelease + '?platform=' + platform)
  if (!response.ok) return []
  const release = await response.json()
  return release.available === true && release.platform === platform ? [release.version] : []
}

export async function desktopVersions(signedIn: boolean): Promise<string[]> {
  const sources = [latest('windows'), latest('linux')]
  if (signedIn) sources.push(getAccountDownloads().then(items => items.map(item => item.version)))
  const results = await Promise.allSettled(sources)
  const versions = results.flatMap(result => result.status === 'fulfilled' ? result.value : [])
  return [...new Set(versions.filter(version => typeof version === 'string' && version.length <= 40 &&
    /^\d+\.\d+\.\d+(?:-[\w.-]+)?$/.test(version)))].slice(0, 4)
}
