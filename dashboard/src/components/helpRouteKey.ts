export const WORKSPACE_SCOPE_PARAMS = ['projectId', 'applicationId', 'releaseId'] as const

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
