import { useMemo, useState } from 'react'
import './CanonicalRuntimeGroupRail.css'
import { formatScriptProtocolLabel } from '../scriptEditorRuntimeSettingsModel'
import {
  CANONICAL_RUNTIME_GROUPS,
  catalogFieldsForProtocol,
  getCanonicalRuntimeGroup,
  getCanonicalRuntimeGroupsForProtocol,
  RUNTIME_VALUE_PROVENANCE_LABELS,
  type CanonicalCatalogFieldRef,
  type CanonicalRuntimeGroupDefinition,
  type CanonicalRuntimeGroupId,
  type RuntimeSettingsEditorMode,
  type RuntimeSettingsSurfaceMode,
  type RuntimeValueProvenance,
} from './canonicalRuntimeTaxonomy'
import {
  canonicalGroupDescription,
  canonicalGroupMatchesSearch,
  canonicalGroupSearchFieldMatches,
  overridePathsByCanonicalGroup,
  RUNTIME_EDITOR_MODE_LABELS,
} from './canonicalRuntimeGroupSearch'

// The canonical 7-group header (mode and protocol badges, search, provenance
// legend and group rail) shared by every runtime settings surface. It lives
// apart from RuntimeSettingsEditor so the scenario and group override editors
// can mount it without loading the Author view.

const PROVENANCE_MODES: readonly RuntimeSettingsEditorMode[] = ['debug', 'scenario']

/** The provenance kinds a mode's values can carry: a scenario surface has no debug session layer. */
const MODE_PROVENANCE_KINDS: Partial<Record<RuntimeSettingsEditorMode, readonly RuntimeValueProvenance[]>> = {
  scenario: ['group_override', 'scenario_default', 'script', 'engine_default'],
}

/** A stable identity key for provenance content, so a host that rebuilds an equal map each render still hits the memo. */
function provenanceContentKey(provenance?: Readonly<Record<string, RuntimeValueProvenance>>): string {
  if (!provenance) return ''
  return Object.keys(provenance).sort().map(path => `${path}=${provenance[path]}`).join('\n')
}

function catalogContentKey(fields?: readonly CanonicalCatalogFieldRef[]): string {
  return fields ? fields.map(field => `${field.path}=${field.group}=${field.label ?? ''}`).join('\n') : ''
}

export interface CanonicalRuntimeGroupRailProps {
  mode: RuntimeSettingsSurfaceMode
  /** Normalized protocol; decides which groups the rail offers. */
  protocol: string
  currentGroupId: CanonicalRuntimeGroupId
  /**
   * The rail search, controlled when given (a host that also filters its own
   * sections by it); otherwise the rail keeps it, so typing re-renders only
   * the rail.
   */
  search?: string
  onSearchChange?: (search: string) => void
  /** The protocol badge text; defaults to the protocol's label (a mount spanning several protocols says so). */
  protocolBadgeLabel?: string
  /** The provenance kinds the legend lists; defaults to the kinds the mode's values can carry. */
  provenanceKinds?: readonly RuntimeValueProvenance[]
  /** The mount's own wording for a provenance kind (its layer badge labels). */
  provenanceLabels?: Readonly<Partial<Record<RuntimeValueProvenance, string>>>
  /** Called with the pill clicked and the paths it stands for (search hits, else overridden paths). */
  onSelectGroup: (groupId: CanonicalRuntimeGroupId, focusPaths: string[]) => void
  /**
   * Catalog rows behind search (on-screen labels) and override counts
   * (native protocol paths); defaults to the generated catalog rows the
   * protocol offers in this mode.
   */
  catalogFields?: readonly CanonicalCatalogFieldRef[]
  provenance?: Readonly<Record<string, RuntimeValueProvenance>>
  /** Restricts the rail to these groups (after protocol support), e.g. to the panels a surface has. */
  availableGroupIds?: readonly CanonicalRuntimeGroupId[]
  /** The only fields a search may hit (a surface that renders a subset, such as the debugger's session overrides). */
  searchFields?: readonly CanonicalCatalogFieldRef[]
}

export function CanonicalRuntimeGroupRail({
  mode,
  protocol,
  currentGroupId,
  search: searchProp,
  onSearchChange,
  protocolBadgeLabel,
  provenanceKinds,
  provenanceLabels,
  onSelectGroup,
  catalogFields: catalogFieldsProp,
  provenance: provenanceProp,
  availableGroupIds,
  searchFields,
}: CanonicalRuntimeGroupRailProps) {
  const [ownSearch, setOwnSearch] = useState('')
  const search = searchProp ?? ownSearch
  const setSearch = (next: string) => {
    if (searchProp === undefined) setOwnSearch(next)
    onSearchChange?.(next)
  }
  // Hosts may rebuild equal catalog rows and provenance maps on every render;
  // the memos below follow their content, not their identity.
  const catalogKey = catalogContentKey(catalogFieldsProp)
  const stableCatalogProp = useMemo(() => catalogFieldsProp, [catalogKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const provenanceKey = provenanceContentKey(provenanceProp)
  const provenance = useMemo(() => provenanceProp, [provenanceKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const catalogFields = useMemo(
    () => stableCatalogProp ?? catalogFieldsForProtocol(protocol, mode),
    [stableCatalogProp, protocol, mode],
  )
  const supportedGroups = useMemo(
    () => getCanonicalRuntimeGroupsForProtocol(protocol, mode)
      .filter(group => !availableGroupIds || availableGroupIds.includes(group.id)),
    [protocol, mode, availableGroupIds],
  )
  const showProvenance = PROVENANCE_MODES.includes(mode)
  const legendKinds = provenanceKinds
    ?? MODE_PROVENANCE_KINDS[mode]
    ?? (Object.keys(RUNTIME_VALUE_PROVENANCE_LABELS) as RuntimeValueProvenance[])
  const overridePaths = useMemo(
    () => (showProvenance ? overridePathsByCanonicalGroup(provenance, catalogFields) : {}),
    [showProvenance, provenance, catalogFields],
  )
  const visibleGroups = supportedGroups.filter(group =>
    canonicalGroupMatchesSearch(group, search, catalogFields, mode, searchFields),
  )
  const currentGroup = getCanonicalRuntimeGroup(currentGroupId)
  // A pill standing for specific fields (search hits, else overridden paths)
  // opens the panel that renders them, not only the group's default panel.
  const focusPathsForGroup = (group: CanonicalRuntimeGroupDefinition): string[] =>
    search.trim()
      ? canonicalGroupSearchFieldMatches(group, search, catalogFields, mode, searchFields)
      : overridePaths[group.id] ?? []

  return (
    <div className="runtime-canonical-header">
      <div className="runtime-canonical-header-meta">
        <span
          className="repository-status-pill"
          data-testid="runtime-editor-mode-badge"
        >
          {RUNTIME_EDITOR_MODE_LABELS[mode]}
        </span>
        <span
          className="repository-status-pill"
          data-testid="runtime-editor-protocol-badge"
          data-protocol={protocol}
        >
          {protocolBadgeLabel ?? formatScriptProtocolLabel(protocol)}
        </span>
        <span
          className="text-muted"
          data-testid="runtime-editor-active-group-summary"
        >
          {currentGroup.label} — {canonicalGroupDescription(currentGroup, searchFields)}
        </span>
      </div>
      <input
        type="search"
        autoComplete="off"
        className="runtime-canonical-group-search"
        aria-label="Search runtime settings groups"
        placeholder="Search groups and settings"
        data-testid="runtime-settings-canonical-group-search"
        value={search}
        onChange={event => setSearch(event.target.value)}
      />
      {showProvenance && (
        <ul
          className="runtime-canonical-provenance-legend"
          aria-label="Value provenance"
          data-testid="runtime-settings-provenance-legend"
        >
          {legendKinds.map(source => (
            <li key={source} data-provenance={source}>
              <span className={`repository-status-pill provenance-${source}`}>
                {provenanceLabels?.[source] ?? RUNTIME_VALUE_PROVENANCE_LABELS[source]}
              </span>
            </li>
          ))}
        </ul>
      )}
      <nav
        className="runtime-canonical-groups-rail"
        aria-label="Canonical runtime settings groups"
        data-testid="runtime-settings-canonical-groups"
      >
        {CANONICAL_RUNTIME_GROUPS.filter(group => visibleGroups.some(item => item.id === group.id)).map(group => {
          // Numbered by position among the groups this protocol offers, so the
          // numbers run 1, 2, 3... and stay put while a search filters the rail.
          const number = supportedGroups.findIndex(item => item.id === group.id) + 1
          const isActive = group.id === currentGroupId
          const groupOverridePaths = overridePaths[group.id] ?? []
          const overrides = groupOverridePaths.length
          return (
            <button
              key={group.id}
              type="button"
              className={`runtime-canonical-group-pill ${isActive ? 'active' : ''}`}
              data-testid={`runtime-settings-canonical-group-${group.id}`}
              data-canonical-group={group.id}
              aria-pressed={isActive}
              onClick={() => onSelectGroup(group.id, focusPathsForGroup(group))}
            >
              <span className="runtime-canonical-group-index">{number}.</span>
              <span>{group.label}</span>
              {overrides > 0 && (
                <span
                  className="repository-status-pill"
                  data-testid={`runtime-settings-canonical-group-overrides-${group.id}`}
                  title={groupOverridePaths.join(', ')}
                >
                  {overrides === 1 ? '1 override' : `${overrides} overrides`}
                </span>
              )}
            </button>
          )
        })}
        {visibleGroups.length === 0 && (
          <span className="text-muted" role="status" data-testid="runtime-settings-canonical-group-search-empty">
            No runtime settings groups match this search.
          </span>
        )}
      </nav>
    </div>
  )
}

export default CanonicalRuntimeGroupRail
