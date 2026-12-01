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
