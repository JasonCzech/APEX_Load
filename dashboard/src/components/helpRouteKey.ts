import { API_GUIDE_TOGGLE_OPTIONS, type HelpAreaID } from '../apiGuideNavigation'

export const WORKSPACE_SCOPE_PARAMS = ['projectId', 'applicationId', 'releaseId'] as const

/** Copies active workspace scope query params onto a target app hash link. */
export function preserveWorkspaceScopeHref(baseHash: string, currentHash: string): string {
  const queryIndex = currentHash.indexOf('?')
  if (queryIndex < 0) return baseHash
  const currentParams = new URLSearchParams(currentHash.slice(queryIndex + 1))
  const scopeEntries: [string, string][] = []
  for (const key of WORKSPACE_SCOPE_PARAMS) {
    const value = currentParams.get(key)
    if (value) scopeEntries.push([key, value])
  }
  if (scopeEntries.length === 0) return baseHash
  const [path, existingQuery = ''] = baseHash.split('?')
  const params = new URLSearchParams(existingQuery)
  for (const [key, value] of scopeEntries) params.set(key, value)
  return `${path}?${params}`
}

/** Maps a Help area identifier to its human-readable label (lazy-chunk-only). */
export function helpAreaLabel(area: HelpAreaID): string {
  if (area === 'admin-guide') return 'Administration'
  return API_GUIDE_TOGGLE_OPTIONS.find(option => option.value === area)?.label || area
}

/** Strips workspace scope parameters so in-page Help and API Reference state survives project/app/release updates. */
export function helpRouteKey(rawHash: string): string {
  const queryIndex = rawHash.indexOf('?')
  if (queryIndex < 0) return rawHash
  const base = rawHash.slice(0, queryIndex)
  const params = new URLSearchParams(rawHash.slice(queryIndex + 1))
  for (const key of WORKSPACE_SCOPE_PARAMS) params.delete(key)
  const query = params.toString()
  return query ? `${base}?${query}` : base
}

/** Formats the build timestamp injected by Vite, replacing epoch placeholders cleanly. */
export function formatHelpBuildTime(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed || trimmed === 'dev' || trimmed === 'unknown' || trimmed === '0') {
    return 'Local development build'
  }
  if (/^\d+$/.test(trimmed)) return trimmed
  const parsed = Date.parse(trimmed)
  if (Number.isNaN(parsed)) return trimmed
  if (parsed < 86_400_000) {
    return 'Local development build'
  }
  const iso = new Date(parsed).toISOString()
  return `Built ${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC`
}
