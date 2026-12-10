import { type ReactNode, useEffect, useId, useMemo, useState } from 'react'
import type { DashboardAuthStatus, DashboardSystemSettings, Domain, Project } from '../types'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import {
  buildConfiguredAccessSummary,
  filterConfiguredSettingsGroups,
  type ConfiguredFilterMode,
  type ConfiguredSettingEntry,
} from './accessConfiguredSummaryModel'
import {
  describeAccessFieldValues,
  getAccessDestinationHelp,
  getAccessFieldHelp,
  type AccessAccountDraftValueContext,
  type AccessUserDraftValueContext,
  type DomainFeaturesSummary,
} from './accessHelpCatalog'
import type { AccessNavigationCounts } from './AccessNavigation'
import type { SelectedSettingTarget } from './settingsHelpCatalog'
import type { DraftRedactionRule } from './settingsPageFormatters'
import { DEFAULT_SETTINGS } from './settingsPageModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'
import './AccessRightRail.css'

export type AccessRightRailTab = 'details' | 'help' | 'configured'

export const ACCESS_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.access.rightRailCollapsed'
export const ACCESS_RIGHT_RAIL_TAB_KEY = 'apexload.access.rightRailTab'

function readStoredAccessRightRailTab(): AccessRightRailTab {
  const stored = readStoredString(ACCESS_RIGHT_RAIL_TAB_KEY)
  if (stored === 'help' || stored === 'configured' || stored === 'details') {
    return stored
  }
  return 'details'
}

function selectedFieldSignature(target: SelectedSettingTarget | null): string {
  if (!target) return ''
  return `${target.key}:${target.rowIndex ?? ''}`
}

export interface AccessRightRailProps {
  hasDetailsTab: boolean
  detailsSlot?: ReactNode
  detailsEmptyTitle?: string
  detailsEmptyHint?: string
  detailsFocusTrigger?: number
  destinationId: string
  scopeLabel: string
  persistenceText: string
  accessText: string
  selectedField: SelectedSettingTarget | null
  onClearSelection: () => void
  onJumpToSetting: (entry: ConfiguredSettingEntry) => void
  collapsed: boolean
  onToggleCollapsed: () => void
  authStatus?: DashboardAuthStatus
  canManageSystem?: boolean
  canReadSystemSettings?: boolean
  canAccessSecurityPolicies?: boolean
  canManageProjects?: boolean
  canUseUsers?: boolean
  canManageUserLifecycle?: boolean
  canManageServiceAccounts?: boolean
  canViewUserActivity?: boolean
  canViewAudit?: boolean
  accessCounts?: AccessNavigationCounts
  settings?: DashboardSystemSettings
  savedSettings?: DashboardSystemSettings
  loading?: boolean
  loadFailed?: boolean
  selectedDomain?: Domain | null
  selectedProject?: Project | null
  projectDraftRules?: DraftRedactionRule[]
  featureSummary?: DomainFeaturesSummary
  auditEventCount?: number
  userDraftDirty?: boolean
  accountDraftDirty?: boolean
  userFilters?: {
    query: string
    status: string
    role: string
    domainID: string
    projectID: string
  }
  showUserMetadata?: boolean
  userDraft?: AccessUserDraftValueContext
  accountFilters?: {
    query: string
    status: string
    role: string
    scope: string
    domainID: string
    projectID: string
  }
  accountDraft?: AccessAccountDraftValueContext
  activityFilters?: {
    actorSubject: string
    actorType?: string
    domainID: string
    projectID: string
    action: string
    outcome: string
    createdAfter?: string
    createdBefore?: string
  }
  usageWindowLabel?: string
  reviewSummary?: {
    totalAttention: number
    usersFlagged: number
    accountsFlagged: number
    denials: number
  }
}

export default function AccessRightRail({
  hasDetailsTab,
  detailsSlot,
  detailsEmptyTitle = 'No item selected',
  detailsEmptyHint = 'Select a row in the table to inspect details and actions.',
  detailsFocusTrigger = 0,
  destinationId,
  scopeLabel,
  persistenceText,
  accessText,
  selectedField,
  onClearSelection,
  onJumpToSetting,
  collapsed,
  onToggleCollapsed,
  authStatus,
  canManageSystem = false,
  canReadSystemSettings,
  canAccessSecurityPolicies,
  canManageProjects = false,
  canUseUsers = false,
  canManageUserLifecycle = false,
  canManageServiceAccounts = false,
  canViewUserActivity = false,
  canViewAudit = false,
  accessCounts,
  settings,
  savedSettings,
  loading = false,
  loadFailed = false,
  selectedDomain,
  selectedProject,
  projectDraftRules,
  featureSummary,
  auditEventCount,
  userDraftDirty = false,
  accountDraftDirty = false,
  userFilters,
  showUserMetadata,
  userDraft,
  accountFilters,
  accountDraft,
  activityFilters,
  usageWindowLabel,
  reviewSummary,
}: AccessRightRailProps) {
  const [activeTab, setActiveTab] = useState<AccessRightRailTab>(readStoredAccessRightRailTab)
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [lastFieldSig, setLastFieldSig] = useState(() => selectedFieldSignature(selectedField))
  const [configuredQuery, setConfiguredQuery] = useState('')
  const [configuredFilter, setConfiguredFilter] = useState<ConfiguredFilterMode>('all')
  const syncedTabRef = useState(() => ({ value: activeTab }))[0]

  const fieldSig = selectedFieldSignature(selectedField)
  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (fieldSig !== lastFieldSig) {
      setLastFieldSig(fieldSig)
    }
    if (detailsFocusTrigger > 0 && hasDetailsTab && activeTab !== 'details') {
      setActiveTab('details')
    }
  } else if (fieldSig !== lastFieldSig) {
    setLastFieldSig(fieldSig)
    if (fieldSig && hasDetailsTab && activeTab === 'details') {
      setActiveTab('help')
    }
  }

  useEffect(() => {
    if (syncedTabRef.value === activeTab) return
    syncedTabRef.value = activeTab
    writeStoredString(ACCESS_RIGHT_RAIL_TAB_KEY, activeTab)
  }, [activeTab, syncedTabRef])

  const effectiveTab: AccessRightRailTab = !hasDetailsTab && activeTab === 'details' ? 'help' : activeTab

  const baseId = useId()
  const railId = `${baseId}-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const helpTabId = `${baseId}-tab-help`
  const configuredTabId = `${baseId}-tab-configured`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const selectTab = (tab: AccessRightRailTab) => {
    setActiveTab(tab)
    writeStoredString(ACCESS_RIGHT_RAIL_TAB_KEY, tab)
  }

  const effectiveSettings = settings ?? DEFAULT_SETTINGS
  const effectiveSavedSettings = savedSettings ?? effectiveSettings

  const summary = useMemo(
    () => buildConfiguredAccessSummary({
      canManageSystem,
      canReadSystemSettings,
      canAccessSecurityPolicies,
      canManageProjects,
      canUseUsers,
      canManageUserLifecycle,
      canManageServiceAccounts,
      canViewUserActivity,
      canViewAudit,
      authStatus,
      accessCounts,
      settings: settings ? effectiveSettings : undefined,
      savedSettings: settings ? effectiveSavedSettings : undefined,
      loading,
      loadFailed,
      selectedDomain,
      selectedProject,
      projectDraftRules,
      featureSummary,
      auditEventCount,
      userDraftDirty,
      accountDraftDirty,
    }),
    [
      accessCounts,
      accountDraftDirty,
      auditEventCount,
      authStatus,
      canAccessSecurityPolicies,
      canManageProjects,
      canManageServiceAccounts,
      canManageSystem,
      canReadSystemSettings,
      canManageUserLifecycle,
      canUseUsers,
      canViewAudit,
      canViewUserActivity,
      effectiveSavedSettings,
      effectiveSettings,
      featureSummary,
      loadFailed,
      loading,
      projectDraftRules,
      selectedDomain,
      selectedProject,
      settings,
      userDraftDirty,
    ],
  )

  useEffect(() => {
    if (configuredFilter === 'unsaved' && summary.unsavedCount === 0) {
      setConfiguredFilter('all')
    }
  }, [configuredFilter, summary.unsavedCount])

  const effectiveFilterMode: ConfiguredFilterMode =
    configuredFilter === 'unsaved' && summary.unsavedCount === 0
      ? 'all'
      : configuredFilter

  const filteredGroups = useMemo(
    () => filterConfiguredSettingsGroups(summary.groups, configuredQuery, effectiveFilterMode),
    [configuredQuery, effectiveFilterMode, summary.groups],
  )

  const destinationHelp = useMemo(
    () => getAccessDestinationHelp(destinationId),
    [destinationId],
  )

  const selectedFieldHelp = selectedField ? getAccessFieldHelp(selectedField.key) : undefined
  const deploymentRestricted = !loading && (
    canReadSystemSettings !== undefined
      ? (!canManageSystem && !canReadSystemSettings)
      : (!canManageSystem && (!settings || loadFailed))
  )
  const selectedFieldValues = useMemo(() => {
    if (!selectedField || !selectedFieldHelp) return null
    return describeAccessFieldValues(selectedField, {
      deploymentState: deploymentRestricted ? undefined : loading ? 'loading' : loadFailed ? 'unavailable' : undefined,
      deploymentRestricted,
      authStatus,
      settings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSettings,
      savedSettings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSavedSettings,
      selectedDomain,
      selectedProject,
      projectDraftRules,
      featureSummary,
      accessCounts,
      auditEventCount,
      userFilters,
      showUserMetadata,
      userDraft,
      accountFilters,
      accountDraft,
      activityFilters,
      usageWindowLabel,
      reviewSummary,
    })
  }, [
    accessCounts,
    accountDraft,
    accountFilters,
    activityFilters,
    auditEventCount,
    authStatus,
    deploymentRestricted,
    effectiveSavedSettings,
    effectiveSettings,
    featureSummary,
    loadFailed,
    loading,
    projectDraftRules,
    reviewSummary,
    selectedDomain,
    selectedField,
    selectedFieldHelp,
    selectedProject,
    settings,
    showUserMetadata,
    usageWindowLabel,
    userDraft,
    userFilters,
  ])

  if (collapsed) {
    return (
      <PanelToggle
        className="settings-right-rail-restore ux-panel-rail"
        side="end"
        expanded={false}
        panelName="right sidebar"
        collapsedLabel={hasDetailsTab ? 'Details, help & configured' : 'Help & configured'}
        controls={railId}
        onToggle={onToggleCollapsed}
      />
    )
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail"
      aria-label="Access companion"
      data-testid="access-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs"
          aria-label="Access companion views"
        >
          {hasDetailsTab && (
            <button
              id={detailsTabId}
              type="button"
              role="tab"
              aria-selected={effectiveTab === 'details'}
              tabIndex={effectiveTab === 'details' ? 0 : -1}
              className="settings-right-rail-tab"
              onClick={() => selectTab('details')}
            >
              Details
            </button>
          )}
          <button
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={effectiveTab === 'help'}
            tabIndex={effectiveTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => selectTab('help')}
          >
            Help
          </button>
          <button
            id={configuredTabId}
            type="button"
            role="tab"
            aria-selected={effectiveTab === 'configured'}
            tabIndex={effectiveTab === 'configured' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => selectTab('configured')}
          >
            <span>Configured</span>
            <span className="settings-right-rail-count">{summary.totalCount}</span>
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName="right sidebar"
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      {hasDetailsTab && (
        <section
          role="tabpanel"
          aria-labelledby={detailsTabId}
          hidden={effectiveTab !== 'details'}
        >
          <div className="settings-right-rail-panel-body" data-testid="settings-panel-details">
            {detailsSlot || (
              <EmptyState
                compact
                title={detailsEmptyTitle}
                hint={detailsEmptyHint}
              />
            )}
          </div>
        </section>
      )}

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={effectiveTab !== 'help'}
      >
        <div className="settings-right-rail-panel-body">
          {selectedField && selectedFieldHelp && selectedFieldValues ? (
            <div className="settings-companion-card" data-testid="settings-field-help">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3>{selectedFieldHelp.label}</h3>
                  <div className="settings-help-path">
                    <code>
                      {selectedField.rowIndex !== undefined
                        ? `${selectedFieldHelp.key} #${selectedField.rowIndex + 1}`
                        : selectedFieldHelp.key}
                    </code>
                  </div>
                </div>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={onClearSelection}
                >
                  Panel overview
                </button>
              </div>

              <div className="settings-companion-badges">
                {selectedFieldValues.unsaved && (
                  <span className="settings-companion-chip unsaved">Unsaved</span>
                )}
                {selectedFieldHelp.restartRequired && (
                  <span className="settings-companion-chip unsaved">Restart required</span>
                )}
                {selectedFieldValues.nonDefault && !selectedFieldValues.unsaved && (
                  <span className="settings-companion-chip changed">Changed</span>
                )}
                {!selectedFieldValues.nonDefault && !selectedFieldValues.unsaved && (
                  <span className="settings-companion-chip">Default</span>
                )}
              </div>

              <dl className="settings-help-kv">
                <div>
                  <dt>Current value</dt>
                  <dd data-testid="settings-help-current-value">
                    {selectedFieldValues.currentValueText}
                  </dd>
                </div>
                {selectedFieldValues.savedValueText !== undefined && (
                  <div>
                    <dt>Saved value</dt>
                    <dd data-testid="settings-help-saved-value">
                      {selectedFieldValues.savedValueText}
                    </dd>
                  </div>
                )}
                {selectedFieldValues.defaultValueText !== undefined && (
                  <div>
                    <dt>Default</dt>
                    <dd data-testid="settings-help-default-value">
                      {selectedFieldValues.defaultValueText}
                    </dd>
                  </div>
                )}
                {selectedFieldHelp.bounds && (
                  <div>
                    <dt>Bounds</dt>
                    <dd>{selectedFieldHelp.bounds}</dd>
                  </div>
                )}
                <div>
                  <dt>Applies to</dt>
                  <dd>{selectedFieldHelp.scopeLabel}</dd>
                </div>
              </dl>

              <div className="settings-help-subsection">
                <h4>What it does</h4>
                <p className="settings-help-copy">{selectedFieldHelp.whatItDoes}</p>
              </div>

              {selectedFieldHelp.implications && (
                <div className="settings-help-subsection">
                  <h4>Implications</h4>
                  <p className="settings-help-copy">{selectedFieldHelp.implications}</p>
                </div>
              )}

              {selectedFieldHelp.options && selectedFieldHelp.options.length > 0 && (
                <div className="settings-help-subsection">
                  <h4>Options</h4>
                  <ul className="settings-help-options">
                    {selectedFieldHelp.options.map(option => {
                      const isCurrent = selectedFieldValues.activeOptionValue === option.value
                      return (
                        <li
                          key={option.value}
                          className={`settings-help-option${isCurrent ? ' current' : ''}`}
                        >
                          <div className="settings-help-option-head">
                            <strong>{option.label}</strong>
                            {isCurrent && (
                              <span className="settings-companion-chip changed">Active</span>
                            )}
                          </div>
                          <p className="settings-help-copy">{option.description}</p>
                        </li>
                      )
                    })}
                  </ul>
                </div>
              )}
            </div>
          ) : (
            <div className="settings-companion-card" data-testid="settings-panel-help">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Panel guide</h3>
                  <strong>{destinationHelp.title}</strong>
                </div>
                <span className="settings-companion-chip">{scopeLabel}</span>
              </div>

              <dl className="settings-help-kv">
                <div>
                  <dt>Applies to</dt>
                  <dd>{scopeLabel}</dd>
                </div>
                <div>
                  <dt>Persistence</dt>
                  <dd>{persistenceText}</dd>
                </div>
                <div>
                  <dt>Access</dt>
                  <dd>{accessText}</dd>
                </div>
              </dl>

              <div className="settings-help-subsection">
                <h4>What this panel controls</h4>
                <p className="settings-help-copy">{destinationHelp.summary}</p>
              </div>

              <div className="settings-help-subsection">
                <h4>Key considerations</h4>
                <p className="settings-help-copy">{destinationHelp.implications}</p>
              </div>

              {destinationHelp.docsHref && (
                <div>
                  <a className="related-link" href={preserveWorkspaceScopeHref(destinationHelp.docsHref, typeof window !== 'undefined' ? window.location.hash : '')}>
                    Open documentation
                  </a>
                </div>
              )}

              {destinationHelp.selectableFieldsHint && (
                <p className="settings-companion-hint">
                  Focus or select any setting or control in the center panel to view field-level guidance, defaults, and current values here.
                </p>
              )}
            </div>
          )}
        </div>
      </section>

      <section
        role="tabpanel"
        aria-labelledby={configuredTabId}
        hidden={effectiveTab !== 'configured'}
      >
        <div className="settings-right-rail-panel-body" data-testid="settings-configured-panel">
          <div className="settings-configured-search" role="search" aria-label="Filter configured access settings">
            <input
              type="search"
              className="settings-input"
              aria-label="Filter configured access settings"
              placeholder="Filter configured settings…"
              autoComplete="off"
              value={configuredQuery}
              onChange={event => setConfiguredQuery(event.target.value)}
            />
            <div className="settings-configured-filters" role="group" aria-label="Filter by change status">
              <button
                type="button"
                className="settings-configured-filter-btn"
                aria-pressed={effectiveFilterMode === 'all'}
                onClick={() => setConfiguredFilter('all')}
              >
                All settings ({summary.totalCount})
              </button>
              <button
                type="button"
                className="settings-configured-filter-btn"
                aria-pressed={effectiveFilterMode === 'changed'}
                onClick={() => setConfiguredFilter('changed')}
              >
                Changed ({summary.nonDefaultCount})
              </button>
              {summary.unsavedCount > 0 && (
                <button
                  type="button"
                  className="settings-configured-filter-btn"
                  aria-pressed={effectiveFilterMode === 'unsaved'}
                  onClick={() => setConfiguredFilter('unsaved')}
                >
                  Unsaved ({summary.unsavedCount})
                </button>
              )}
            </div>
          </div>

          {summary.deploymentState === 'loading' && (
            <LoadingState what="deployment settings" inline className="settings-companion-hint" />
          )}

          {summary.deploymentState === 'unavailable' && (
            <p className="settings-companion-hint" role="status">
              Deployment settings could not be loaded for this session. Workspace access counts remain visible below.
            </p>
          )}

          {filteredGroups.length > 0 ? (
            filteredGroups.map(group => (
              <details key={group.id} open className="settings-configured-group">
                <summary>
                  <span>{group.title}</span>
                  <span className="settings-right-rail-count">{group.entries.length}</span>
                </summary>
                <dl className="settings-configured-list">
                  {group.entries.map(entry => {
                    const isSelected = Boolean(
                      selectedField
                      && selectedField.key === entry.key
                      && entry.rowIndex === selectedField.rowIndex,
                    )
                    return (
                      <div
                        key={entry.id}
                        className={`settings-configured-entry${isSelected ? ' selected' : ''}`}
                        data-setting-entry={entry.key}
                      >
                        <dt>
                          {entry.canJump ? (
                            <button
                              type="button"
                              className="settings-configured-jump"
                              onClick={() => onJumpToSetting(entry)}
                            >
                              {entry.label}
                            </button>
                          ) : (
                            <span>{entry.label}</span>
                          )}
                        </dt>
                        <dd>
                          <span className="settings-configured-value">{entry.valueText}</span>
                          <span className="settings-companion-badges">
                            {entry.unsaved && (
                              <span className="settings-companion-chip unsaved">Unsaved</span>
                            )}
                            {entry.nonDefault && !entry.unsaved && (
                              <span className="settings-companion-chip changed">Changed</span>
                            )}
                          </span>
                        </dd>
                      </div>
                    )
                  })}
                </dl>
              </details>
            ))
          ) : (
            <EmptyState
              compact
              title="No configured settings match."
              hint="Adjust the filter or clear your search query."
              action={(configuredQuery || effectiveFilterMode !== 'all') ? (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={() => {
                    setConfiguredQuery('')
                    setConfiguredFilter('all')
                  }}
                >
                  {configuredQuery ? 'Clear search' : 'Show all settings'}
                </button>
              ) : undefined}
            />
          )}
        </div>
      </section>
    </aside>
  )
}
