import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import './CanonicalRuntimeGroupRail.css'
import { formatScriptProtocolLabel } from '../runtimeProtocolCapabilities'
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

/**
 * The provenance kinds a mode's values can carry: a scenario surface has no
 * debug session layer, and a debug session has no group or scenario row.
 */
const MODE_PROVENANCE_KINDS: Partial<Record<RuntimeSettingsEditorMode, readonly RuntimeValueProvenance[]>> = {
  scenario: ['group_override', 'scenario_default', 'script', 'engine_default'],
  debug: ['session_override', 'script', 'engine_default'],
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
  /** The mode badge text; defaults to the mode's label (a host names the layer it edits). */
  modeBadgeLabel?: string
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
  /**
   * The group whose pill counts an overridden path, when the surface lists
   * some paths in a group of its own (keep the identity stable); defaults to
   * the catalog group.
   */
  overrideGroupForPath?: (path: string) => CanonicalRuntimeGroupId | null
  /** Restricts the rail to these groups (after protocol support), e.g. to the panels a surface has. */
  availableGroupIds?: readonly CanonicalRuntimeGroupId[]
  /** The only fields a search may hit (a surface that renders a subset, such as the debugger's session overrides). */
  searchFields?: readonly CanonicalCatalogFieldRef[]
  /**
   * An entry before the numbered groups (the scenario editor's Summary of
   * effective values); while it is active no group pill is.
   */
  leadingEntry?: { label: string; active: boolean; onSelect: () => void; testId?: string }
  /** Compact Scenario Builder chrome: uses the single-row header layout and hides the redundant active-group summary. */
  compact?: boolean
  /** Optional control placed at the leading edge of the rail header (e.g., Scenario Builder's Runtime scope selector). */
  leadingControl?: ReactNode
  /** Optional control placed at the trailing edge of the rail header (e.g., Reset all to inherited). */
  trailingControl?: ReactNode
}

export function CanonicalRuntimeGroupRail({
  mode,
  modeBadgeLabel,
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
  overrideGroupForPath,
  availableGroupIds,
  searchFields,
  leadingEntry,
  compact = false,
  leadingControl,
  trailingControl,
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
  // Every group is listed, numbered 1 to 7, so the numbers never skip; a
  // group with nothing for this protocol stays reachable and explains that.
  const railGroups = useMemo(
    () => CANONICAL_RUNTIME_GROUPS.filter(group => group.modes.includes(mode)
      && (!availableGroupIds || availableGroupIds.includes(group.id))),
    [mode, availableGroupIds],
  )
  const supportedGroupIds = useMemo(
    () => new Set(getCanonicalRuntimeGroupsForProtocol(protocol, mode).map(group => group.id)),
    [protocol, mode],
  )
  const showProvenance = PROVENANCE_MODES.includes(mode)
  const legendKinds = provenanceKinds
    ?? MODE_PROVENANCE_KINDS[mode]
    ?? (Object.keys(RUNTIME_VALUE_PROVENANCE_LABELS) as RuntimeValueProvenance[])
  const overridePaths = useMemo(
    () => (showProvenance ? overridePathsByCanonicalGroup(provenance, catalogFields, overrideGroupForPath) : {}),
    [showProvenance, provenance, catalogFields, overrideGroupForPath],
  )
  const visibleGroups = railGroups.filter(group =>
    canonicalGroupMatchesSearch(group, search, catalogFields, mode, searchFields),
  )
  const currentGroup = mode === 'scenario' ? getCanonicalRuntimeGroup(currentGroupId) : null
  // A pill standing for specific fields (search hits, else overridden paths)
  // opens the panel that renders them, not only the group's default panel.
  const focusPathsForGroup = (group: CanonicalRuntimeGroupDefinition): string[] =>
    search.trim()
      ? canonicalGroupSearchFieldMatches(group, search, catalogFields, mode, searchFields)
      : overridePaths[group.id] ?? []

  // At tablet width the pills scroll sideways in one row, so the active pill
  // can sit past the edge: scroll the row (never the page) to show it.
  const railRef = useRef<HTMLElement>(null)
  const activePillKey = leadingEntry?.active ? '' : currentGroupId
  useEffect(() => {
    const rail = railRef.current
    const pill = rail?.querySelector<HTMLElement>('.runtime-canonical-group-pill.active')
    if (!rail || !pill || rail.scrollWidth <= rail.clientWidth) return
    const railBox = rail.getBoundingClientRect()
    const pillBox = pill.getBoundingClientRect()
    if (pillBox.left < railBox.left) rail.scrollLeft -= railBox.left - pillBox.left
    else if (pillBox.right > railBox.right) rail.scrollLeft += pillBox.right - railBox.right
  }, [activePillKey])

  return (
    <div className={`runtime-canonical-header${compact ? ' runtime-canonical-header-compact' : ''}`}>
      <div className="runtime-canonical-header-meta">
        {leadingControl}
        <span
          className="repository-status-pill"
          data-testid="runtime-editor-mode-badge"
        >
          {modeBadgeLabel ?? RUNTIME_EDITOR_MODE_LABELS[mode]}
        </span>
        <span
          className="repository-status-pill"
          data-testid="runtime-editor-protocol-badge"
          data-protocol={protocol}
        >
          {protocolBadgeLabel ?? formatScriptProtocolLabel(protocol)}
        </span>
        {currentGroup && (
          <details className="runtime-canonical-group-about text-muted" data-testid="runtime-editor-active-group-summary">
            <summary>{leadingEntry?.active ? leadingEntry.label : currentGroup.label}</summary>
            {!leadingEntry?.active && <span className="runtime-canonical-group-description"> — {canonicalGroupDescription(currentGroup, searchFields)}</span>}
            {showProvenance && (
              <ul
                className="runtime-canonical-provenance-legend"
                aria-label="Where values come from"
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
          </details>
        )}
      </div>
      {(() => {
        const searchInput = (
          <input
            type="search"
            autoComplete="off"
            className="runtime-canonical-group-search"
            aria-label="Search runtime settings"
            placeholder="Search settings"
            data-testid="runtime-settings-canonical-group-search"
            value={search}
            data-escape-clears=""
            onChange={event => setSearch(event.target.value)}
            onKeyDown={event => {
              // The rail sits inside host forms (Create test): Enter searches, it never submits.
              if (event.key === 'Enter') event.preventDefault()
              // Escape clears a non-empty search before it closes the host dialog.
              if (event.key === 'Escape' && search !== '') {
                event.preventDefault()
                setSearch('')
              }
            }}
          />
        )
        return trailingControl ? (
          <div className="runtime-canonical-header-tools">
            {searchInput}
            {trailingControl}
          </div>
        ) : searchInput
      })()}
      <nav
        ref={railRef}
        className="runtime-canonical-groups-rail"
        aria-label="Runtime settings sections"
        data-testid="runtime-settings-canonical-groups"
      >
        {leadingEntry && (
          <button
            type="button"
            className={`runtime-canonical-group-pill runtime-canonical-group-leading ${leadingEntry.active ? 'active' : ''}`}
            data-testid={leadingEntry.testId}
            aria-pressed={leadingEntry.active}
            onClick={leadingEntry.onSelect}
          >
            {leadingEntry.label}
          </button>
        )}
        {CANONICAL_RUNTIME_GROUPS.filter(group => visibleGroups.some(item => item.id === group.id)).map(group => {
          // Numbered by position among all groups, so the numbers run 1 to 7
          // and stay put while a search filters the rail.
          const number = railGroups.findIndex(item => item.id === group.id) + 1
          const isActive = !leadingEntry?.active && group.id === currentGroupId
          const applies = supportedGroupIds.has(group.id)
          const groupOverridePaths = overridePaths[group.id] ?? []
          const overrides = groupOverridePaths.length
          return (
            <button
              key={group.id}
              type="button"
              className={`runtime-canonical-group-pill ${isActive ? 'active' : ''} ${applies ? '' : 'not-applicable'}`}
              data-testid={`runtime-settings-canonical-group-${group.id}`}
              data-canonical-group={group.id}
              data-applicable={applies ? undefined : 'false'}
              title={applies ? undefined : `No ${group.label.toLowerCase()} settings apply to ${protocolBadgeLabel ?? formatScriptProtocolLabel(protocol)}`}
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
            No settings match this search.
          </span>
        )}
      </nav>
    </div>
  )
}

export default CanonicalRuntimeGroupRail
