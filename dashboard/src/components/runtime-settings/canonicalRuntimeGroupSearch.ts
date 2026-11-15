import {
  getCanonicalGroupForPath,
  isOverrideProvenance,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupDefinition,
  type CanonicalRuntimeGroupId,
  type RuntimeSettingsEditorMode,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'

// Search and override grouping behind the canonical runtime settings rail.

/**
 * The config paths of a group that a rail search hits by path or catalog
 * label. A path counts for the group it resolves to (catalog first), so a
 * pill is never credited with a field the catalog places elsewhere.
 */
export function canonicalGroupSearchFieldMatches(
  group: CanonicalRuntimeGroupDefinition,
  query: string,
  catalogFields?: readonly CanonicalCatalogFieldRef[],
  searchFields?: readonly CanonicalCatalogFieldRef[],
): string[] {
  const needle = query.trim().toLowerCase()
  if (!needle) {
    return []
  }
  // A surface that renders only some fields (the debugger's session
  // overrides) searches those alone, so a pill never stands for a field its
  // panel cannot show.
  if (searchFields) {
    return searchFields
      .filter(field => field.group === group.id)
      .filter(field => field.path.toLowerCase().includes(needle) || (field.label ?? '').toLowerCase().includes(needle))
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
    if (!path.toLowerCase().includes(needle) && !label.toLowerCase().includes(needle)) continue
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
  searchFields?: readonly CanonicalCatalogFieldRef[],
): boolean {
  const needle = query.trim().toLowerCase()
  if (!needle) {
    return true
  }
  // A surface limited to searchFields matches the description it shows
  // (its own fields), never the full one naming fields it cannot offer.
  const description = canonicalGroupDescription(group, searchFields)
  const texts = description === NO_SURFACE_FIELDS_DESCRIPTION && searchFields ? [group.label] : [group.label, description]
  if (texts.some(text => text.toLowerCase().includes(needle))) {
    return true
  }
  return canonicalGroupSearchFieldMatches(group, needle, catalogFields, searchFields).length > 0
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

