import {
  getCanonicalGroupForPath,
  isOverrideProvenance,
  runtimePathHasPanel,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupDefinition,
  type CanonicalRuntimeGroupId,
  type RuntimeSettingsEditorMode,
  type RuntimeSettingsSurfaceMode,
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
 * mode, paths that mode's editor has no control for never match; with
 * searchFields, only those fields can match.
 */
export function canonicalGroupSearchFieldMatches(
  group: CanonicalRuntimeGroupDefinition,
  query: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  mode?: RuntimeSettingsEditorMode,
  searchFields?: readonly CanonicalCatalogFieldRef[],
): string[] {
  if (!normalizeRuntimeSearchText(query)) {
    return []
  }
  // A surface that renders only some fields (the debugger's session
  // overrides) searches those alone, so a pill never stands for a field its
  // panel cannot show.
  if (searchFields) {
    return searchFields
      .filter(field => field.group === group.id)
      .filter(field => runtimeSearchMatches(query, field.path, field.label ?? ''))
      .map(field => field.path)
      .filter((path, index, all) => all.indexOf(path) === index)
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

/**
 * The group description a surface shows. A surface limited to searchFields
 * describes a group by the settings it renders there, so the summary never
 * names a field (such as QUIC in the debugger) the panel does not offer.
 */
export function canonicalGroupDescription(
  group: CanonicalRuntimeGroupDefinition,
  searchFields?: readonly CanonicalCatalogFieldRef[],
): string {
  if (!searchFields) {
    return group.description
  }
  const labels = searchFields
    .filter(field => field.group === group.id)
    .map(field => (field.label ?? '').trim() || field.path)
    .filter((label, index, all) => all.indexOf(label) === index)
  return labels.length > 0 ? `${labels.join(', ')}.` : NO_SURFACE_FIELDS_DESCRIPTION
}

/** The summary of a group with nothing a limited surface can set; not a search target. */
export const NO_SURFACE_FIELDS_DESCRIPTION = 'No settings in this group can be set here.'

/** Whether a canonical group matches a rail search by label, description, or field label or path. */
export function canonicalGroupMatchesSearch(
  group: CanonicalRuntimeGroupDefinition,
  query: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  mode?: RuntimeSettingsEditorMode,
  searchFields?: readonly CanonicalCatalogFieldRef[],
): boolean {
  if (!normalizeRuntimeSearchText(query)) {
    return true
  }
  // A surface limited to searchFields matches the description it shows
  // (its own fields), never the full one naming fields it cannot offer.
  const description = canonicalGroupDescription(group, searchFields)
  const texts = description === NO_SURFACE_FIELDS_DESCRIPTION && searchFields ? [group.label] : [group.label, description]
  if (texts.some(text => runtimeSearchMatches(query, text))) {
    return true
  }
  return canonicalGroupSearchFieldMatches(group, query, catalogFields, mode, searchFields).length > 0
}

/**
 * Override-provenance paths per canonical group. A surface that lists some
 * paths in a group of its own choosing (a whole v1 browser section) passes
 * groupForPath, so the pill counts each path where the surface shows it.
 */
export function overridePathsByCanonicalGroup(
  provenance?: Readonly<Record<string, RuntimeValueProvenance>>,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  groupForPath?: (path: string) => CanonicalRuntimeGroupId | null,
): Partial<Record<CanonicalRuntimeGroupId, string[]>> {
  const paths: Partial<Record<CanonicalRuntimeGroupId, string[]>> = {}
  for (const [path, source] of Object.entries(provenance ?? {})) {
    if (!isOverrideProvenance(source)) continue
    const groupId = groupForPath ? groupForPath(path) : getCanonicalGroupForPath(path, catalogFields)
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

export const RUNTIME_EDITOR_MODE_LABELS: Readonly<Record<RuntimeSettingsSurfaceMode, string>> = {
  author: 'Author VUsers runtime settings',
  debug: 'Debug VUsers session overrides',
  scenario: 'Scenario VUsers runtime overrides',
}

