import { API_GUIDE_TOGGLE_OPTIONS, type HelpAreaID } from '../apiGuideNavigation'

export const WORKSPACE_SCOPE_PARAMS = ['projectId', 'applicationId', 'releaseId'] as const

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
