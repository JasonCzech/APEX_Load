// Shared assets: what a project's scripts and scenarios share, on one page
// with a section per kind. The order is the order of use: data first, then
// secrets, then what authoring reuses.

export type SharedAssetsSection = 'test-data' | 'secrets' | 'correlation-rules' | 'object-repositories' | 'saved-blocks' | 'recording-profiles'

/** Valid hash origins allowed for `returnTo` handoff links across Settings, Access, Shared assets, and operational workspaces. */
export const RETURN_TO_ORIGIN_PATTERN =
  /^#\/(access|settings|repository|shared-assets|scripts|results|activity|monitoring|fleet|dashboard|schedules|command-center(?:\/[^?#]+)?|new-test|tests|test\/[^?#]+|report\/[^?#]+|docs|swagger)(\?|$)/

/** Validates a `returnTo` hash origin and prevents self-referential loops back into `excludedOwner`. */
export function sanitizeReturnToOrigin(
  target: string | null | undefined,
  excludedOwner?: string,
): string {
  if (!target || !RETURN_TO_ORIGIN_PATTERN.test(target)) return ''
  if (excludedOwner && (target === `#/${excludedOwner}` || target.startsWith(`#/${excludedOwner}?`))) return ''
  return target
}

/**
 * What Test data lists on arrival: data pools runs copy (snapshot), or project
 * live tables. Absent means both. Only Test data reads it.
 */
export type TestDataKind = 'snapshot' | 'live'

export function isTestDataKind(value: string | null | undefined): value is TestDataKind {
  return value === 'snapshot' || value === 'live'
}

/**
 * The section older addresses name for project live tables, before Test data
 * listed both kinds. The router reads it as Test data with kind=live.
 */
export const LEGACY_LIVE_TABLES_SECTION = 'live-tables'

/**
 * Each section's panel says what it holds; `usage` adds how a script reads
 * it, where a script names it in a value.
 */
export const SHARED_ASSET_SECTIONS: ReadonlyArray<{ id: SharedAssetsSection; title: string; usage?: string }> = [
  { id: 'test-data', title: 'Test data', usage: 'Scenarios bind a data pool or a project live table by alias, and scripts read its rows as {{data.alias.column}}.' },
  { id: 'secrets', title: 'Secrets', usage: 'Scripts read a secret as {{secret.NAME}}. Its value is never shown once it is saved.' },
  { id: 'correlation-rules', title: 'Correlation rules' },
  { id: 'object-repositories', title: 'Object repositories' },
  { id: 'saved-blocks', title: 'Saved blocks' },
  { id: 'recording-profiles', title: 'Recording profiles', usage: 'Manage reusable host filters, correlation rules, and HTTP capture defaults applied by Recording Studio.' },
]

export const DEFAULT_SHARED_ASSETS_SECTION: SharedAssetsSection = 'test-data'

export function isSharedAssetsSection(value: string | null | undefined): value is SharedAssetsSection {
  return SHARED_ASSET_SECTIONS.some(section => section.id === value)
}

export interface SharedAssetsHrefOptions {
  section: SharedAssetsSection
  currentHash?: string
  resourceId?: string
  kind?: TestDataKind
  includeReturnTo?: boolean
}

export function buildSharedAssetsHref({
  section,
  currentHash = typeof window === 'undefined' ? '' : window.location.hash,
  resourceId,
  kind,
  includeReturnTo = false,
}: SharedAssetsHrefOptions): string {
  return buildSharedAssetsHrefInternal(section, currentHash, resourceId, kind, includeReturnTo)
}

function buildSharedAssetsHrefInternal(
  section: SharedAssetsSection,
  currentHash: string,
  resourceId: string | undefined,
  kind: TestDataKind | undefined,
  includeReturnTo: boolean,
): string {
  const current = new URLSearchParams(currentHash.split('?')[1] || '')
  const params = new URLSearchParams({ section })
  if (kind && section === 'test-data') params.set('kind', kind)
  if (resourceId) params.set('resourceId', resourceId)
  if (includeReturnTo) {
    const existingReturnTo = current.get('returnTo') || ''
    const origin = sanitizeReturnToOrigin(currentHash, 'shared-assets')
      || sanitizeReturnToOrigin(existingReturnTo, 'shared-assets')
    if (origin) {
      params.set('returnTo', origin)
    }
  }
  for (const key of ['projectId', 'applicationId', 'releaseId']) {
    const value = current.get(key)
    if (value) params.set(key, value)
  }
  return `#/shared-assets?${params}`
}

/**
 * A link to a Shared assets section (and a row in it), in the workspace the
 * current address names. kind is Test data's filter on arrival; a pool or
 * table id alone already says which list it is in. The parameter order is
 * the router's (viewToLocationHash), so a link and the address it becomes
 * are the same string.
 */
export function sharedAssetsHref(section: SharedAssetsSection, resourceId?: string, currentHash = typeof window === 'undefined' ? '' : window.location.hash, kind?: TestDataKind): string {
  return buildSharedAssetsHrefInternal(section, currentHash, resourceId, kind, false)
}

/**
 * Like `sharedAssetsHref`, while preserving a valid non-Shared-assets `returnTo`
 * origin so operators jumping from Access or Settings can return in one click.
 */
export function sharedAssetsHrefWithReturn(
  section: SharedAssetsSection,
  currentHash = typeof window === 'undefined' ? '' : window.location.hash,
  resourceId?: string,
  kind?: TestDataKind,
): string {
  return buildSharedAssetsHrefInternal(section, currentHash, resourceId, kind, true)
}
