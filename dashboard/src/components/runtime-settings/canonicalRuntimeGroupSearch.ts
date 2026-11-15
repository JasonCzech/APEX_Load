import {
  getCanonicalGroupForPath,
  isOverrideProvenance,
  runtimePathHasPanel,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupDefinition,
  type CanonicalRuntimeGroupId,
  type RuntimeSettingsEditorMode,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'

// Search and override grouping behind the canonical runtime settings rail.

/**
 * Folds a search query or candidate text so on-screen labels and config
 * paths compare alike: lowercase, with hyphens, underscores, dots and slashes
 * read as spaces ("Keep-alive" and "http.keep_alive" both read "keep alive").
 */
export function normalizeRuntimeSearchText(text: string): string {
  return text.toLowerCase().replace(/[-_./]+/g, ' ').replace(/\s+/g, ' ').trim()
}

/** Whether every word of the query appears in one of the texts (word prefixes count: "max" finds "maximum"). */
export function runtimeSearchMatches(query: string, ...texts: string[]): boolean {
  const terms = normalizeRuntimeSearchText(query).split(' ').filter(Boolean)
  if (terms.length === 0) return true
  const haystack = texts.map(normalizeRuntimeSearchText).join(' ')
  return terms.every(term => haystack.includes(term))
}

/**
 * The config paths of a group that a rail search hits by path or catalog
 * label. A path counts for the group it resolves to (catalog first), so a
 * pill is never credited with a field the catalog places elsewhere; with a
 * mode, paths that mode's editor has no control for never match.
 */
export function canonicalGroupSearchFieldMatches(
  group: CanonicalRuntimeGroupDefinition,
  query: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  mode?: RuntimeSettingsEditorMode,
): string[] {
  if (!normalizeRuntimeSearchText(query)) {
    return []
  }
  const candidates: Array<{ path: string; label: string }> = group.configPaths.map(path => ({ path, label: '' }))
  for (const field of catalogFields ?? []) {
    if (field.group === group.id) {
      candidates.push({ path: field.path, label: field.label ?? '' })
    }
  }
  const matches: string[] = []
  for (const { path, label } of candidates) {
    if (!runtimePathHasPanel(path, mode)) continue
    if (!runtimeSearchMatches(query, path, label)) continue
    if (getCanonicalGroupForPath(path, catalogFields) !== group.id) continue
    if (!matches.includes(path)) matches.push(path)
  }
  return matches
}

/** Whether a canonical group matches a rail search by label, description, or field label or path. */
export function canonicalGroupMatchesSearch(
  group: CanonicalRuntimeGroupDefinition,
  query: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  mode?: RuntimeSettingsEditorMode,
): boolean {
  if (!normalizeRuntimeSearchText(query)) {
    return true
  }
  if (runtimeSearchMatches(query, group.label) || runtimeSearchMatches(query, group.description)) {
    return true
  }
  return canonicalGroupSearchFieldMatches(group, query, catalogFields, mode).length > 0
}

/** Override-provenance paths per canonical group. */
export function overridePathsByCanonicalGroup(
  provenance?: Readonly<Record<string, RuntimeValueProvenance>>,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
): Partial<Record<CanonicalRuntimeGroupId, string[]>> {
  const paths: Partial<Record<CanonicalRuntimeGroupId, string[]>> = {}
  for (const [path, source] of Object.entries(provenance ?? {})) {
    if (!isOverrideProvenance(source)) continue
    const groupId = getCanonicalGroupForPath(path, catalogFields)
    if (!groupId) continue
    ;(paths[groupId] ??= []).push(path)
  }
  return paths
}

/** Count override-provenance paths per canonical group. */
export function countOverridesByCanonicalGroup(
  provenance?: Readonly<Record<string, RuntimeValueProvenance>>,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
): Partial<Record<CanonicalRuntimeGroupId, number>> {
  const counts: Partial<Record<CanonicalRuntimeGroupId, number>> = {}
  for (const [groupId, paths] of Object.entries(overridePathsByCanonicalGroup(provenance, catalogFields))) {
    counts[groupId as CanonicalRuntimeGroupId] = paths?.length ?? 0
  }
  return counts
}

export const RUNTIME_EDITOR_MODE_LABELS: Readonly<Record<RuntimeSettingsEditorMode, string>> = {
  author: 'Author VUsers runtime settings',
  import: 'Imported VUsers runtime settings',
  debug: 'Debug VUsers session overrides',
  scenario: 'Scenario VUsers runtime overrides',
}

