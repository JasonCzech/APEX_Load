import { type ReactNode, useEffect, useId, useMemo, useState } from 'react'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { type DashboardThemePreference } from '../hooks/useDashboardTheme'
import {
  DESKTOP_NOTIFICATIONS_PREF_KEY,
  isDesktopNotificationsEnabled,
} from '../hooks/useDesktopNotifications'
import { usePersonalPreferences } from '../hooks/usePersonalPreferences'
import type {
  DashboardAuthStatus,
  DashboardSystemSettings,
  Domain,
  Project,
} from '../types'
import type { FleetPool } from '../types/fleet'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import { useCodeLineWrapPreference } from './codeLineWrapPreference'
import {
  buildConfiguredSettingsSummary,
  filterConfiguredSettingsGroups,
  type ConfiguredFilterMode,
  type ConfiguredSettingEntry,
} from './settingsConfiguredSummaryModel'
import {
  describeSelectedSettingValues,
  getDestinationHelp,
  SETTINGS_FIELD_HELP,
  type SelectedSettingTarget,
} from './settingsHelpCatalog'
import type { DraftRedactionRule } from './settingsPageFormatters'
import { DEFAULT_SETTINGS } from './settingsPageModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'

export type SettingsRightRailTab = 'details' | 'help' | 'configured'

const RIGHT_RAIL_TAB_STORAGE_KEY = 'apexload.settings.rightRailTab'

function readStoredRightRailTab(): SettingsRightRailTab {
  return readStoredString(RIGHT_RAIL_TAB_STORAGE_KEY) === 'configured' ? 'configured' : 'help'
}

export interface SettingsRightRailProps {
  hasDetailsTab?: boolean
  detailsSlot?: ReactNode
  detailsEmptyTitle?: string
  detailsEmptyHint?: string
  detailsFocusTrigger?: number
  mode: 'workspace' | 'personal'
  destinationId: string
  scopeLabel: string
  persistenceText: string
  accessText: string
  selectedField: SelectedSettingTarget | null
  onClearSelection: () => void
  onJumpToSetting: (entry: ConfiguredSettingEntry) => void
  collapsed: boolean
  onToggleCollapsed: () => void
  theme: DashboardThemePreference
  authStatus?: DashboardAuthStatus
  canManageSystem?: boolean
  settings?: DashboardSystemSettings
  savedSettings?: DashboardSystemSettings
  capacityFieldDrafts?: Record<string, string>
  loading?: boolean
  loadFailed?: boolean
  selectedDomain?: Domain | null
  domainDraftName?: string
  domainDraftDescription?: string
  selectedProject?: Project | null
  projects?: Project[]
  fleetPools?: FleetPool[] | null
  projectDraftName?: string
  projectDraftMaxConcurrentTests?: string
  projectDraftMaxVUsers?: string
  projectDraftMaxVUsersPerTest?: string
  projectDraftMaxTestDurationMinutes?: string
  projectDraftRules?: DraftRedactionRule[]
  poolQuotaDraftDirty?: boolean
  projectDraftGitHubEnabled?: boolean
  projectDraftGitHubAllowedRepos?: string
  projectDraftGitHubAllowedBranches?: string
  projectDraftGitHubPathTemplate?: string
  projectDraftGitHubDefaultRepo?: string
  projectDraftGitHubDefaultBranch?: string
  projectDraftGitHubSyncDirectory?: string
  projectDraftGitHubAutomationIdentity?: string
  projectDraftGitHubAppInstallation?: string
  projectDraftGitHubRequirePR?: boolean
  projectDraftGitHubAllowDirect?: boolean
  projectDraftGitHubAllowImport?: boolean
  projectDraftGitHubAllowPush?: boolean
  projectDraftGitHubBulkSync?: boolean
  projectDraftGitHubAutoSync?: boolean
  projectDraftGitHubChecks?: boolean
}

export default function SettingsRightRail({
  hasDetailsTab = false,
  detailsSlot,
  detailsEmptyTitle = 'No item selected',
  detailsEmptyHint = 'Select an item to inspect its details here.',
  detailsFocusTrigger = 0,
  mode,
  destinationId,
  scopeLabel,
  persistenceText,
  accessText,
  selectedField,
  onClearSelection,
  onJumpToSetting,
  collapsed,
  onToggleCollapsed,
  theme,
  authStatus,
  canManageSystem = true,
  settings,
  savedSettings,
  capacityFieldDrafts,
  loading = false,
  loadFailed = false,
  selectedDomain,
  domainDraftName,
  domainDraftDescription,
  selectedProject,
  projects,
  fleetPools,
  projectDraftName,
  projectDraftMaxConcurrentTests,
  projectDraftMaxVUsers,
  projectDraftMaxVUsersPerTest,
  projectDraftMaxTestDurationMinutes,
  projectDraftRules,
  poolQuotaDraftDirty,
  projectDraftGitHubEnabled,
  projectDraftGitHubAllowedRepos,
  projectDraftGitHubAllowedBranches,
  projectDraftGitHubPathTemplate,
  projectDraftGitHubDefaultRepo,
  projectDraftGitHubDefaultBranch,
  projectDraftGitHubSyncDirectory,
  projectDraftGitHubAutomationIdentity,
  projectDraftGitHubAppInstallation,
  projectDraftGitHubRequirePR,
  projectDraftGitHubAllowDirect,
  projectDraftGitHubAllowImport,
  projectDraftGitHubAllowPush,
  projectDraftGitHubBulkSync,
  projectDraftGitHubAutoSync,
  projectDraftGitHubChecks,
}: SettingsRightRailProps) {
  const [activeTab, setActiveTab] = useState<SettingsRightRailTab>(readStoredRightRailTab)
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [configuredQuery, setConfiguredQuery] = useState('')
  const [configuredFilter, setConfiguredFilter] = useState<ConfiguredFilterMode>('all')
  const [personalPreferences] = usePersonalPreferences()
  const [wordWrap] = useCodeLineWrapPreference()
  const desktopSurface = isDesktopSurface()
  const [, setDesktopNotificationsVersion] = useState(0)
  useEffect(() => {
    if (!desktopSurface) return
    const handleChange = () => setDesktopNotificationsVersion(v => v + 1)
    const handleStorage = (event: StorageEvent) => {
      if (event.key === null || event.key === DESKTOP_NOTIFICATIONS_PREF_KEY) {
        handleChange()
      }
    }
    window.addEventListener(DESKTOP_NOTIFICATIONS_PREF_KEY, handleChange)
    window.addEventListener('storage', handleStorage)
    return () => {
      window.removeEventListener(DESKTOP_NOTIFICATIONS_PREF_KEY, handleChange)
      window.removeEventListener('storage', handleStorage)
    }
  }, [desktopSurface])
  const desktopNotificationsEnabled = desktopSurface ? isDesktopNotificationsEnabled() : false

  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (detailsFocusTrigger > 0 && hasDetailsTab && activeTab !== 'details') {
      setActiveTab('details')
    }
  }

  const effectiveTab: SettingsRightRailTab = !hasDetailsTab && activeTab === 'details' ? 'help' : activeTab

  const baseId = useId()
  const railId = `${baseId}-settings-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const helpTabId = `${baseId}-tab-help`
  const configuredTabId = `${baseId}-tab-configured`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const selectTab = (tab: SettingsRightRailTab) => {
    setActiveTab(tab)
    if (tab !== 'details') writeStoredString(RIGHT_RAIL_TAB_STORAGE_KEY, tab)
  }

  const deploymentRestricted = !canManageSystem && !loading && !loadFailed && !settings
  const effectiveSettings = settings ?? DEFAULT_SETTINGS
  const effectiveSavedSettings = savedSettings ?? effectiveSettings

  const summary = useMemo(
    () => buildConfiguredSettingsSummary({
      mode,
      canManageSystem,
      deploymentRestricted,
      settings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSettings,
      savedSettings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSavedSettings,
      capacityFieldDrafts,
      loading,
      loadFailed,
      selectedDomain,
      domainDraftName,
      domainDraftDescription,
      selectedProject,
      projects,
      fleetPools,
      projectDraftName,
      projectDraftMaxConcurrentTests,
      projectDraftMaxVUsers,
      projectDraftMaxVUsersPerTest,
      projectDraftMaxTestDurationMinutes,
      projectDraftRules,
      poolQuotaDraftDirty,
      projectDraftGitHubEnabled,
      projectDraftGitHubAllowedRepos,
      projectDraftGitHubAllowedBranches,
      projectDraftGitHubPathTemplate,
      projectDraftGitHubDefaultRepo,
      projectDraftGitHubDefaultBranch,
      projectDraftGitHubSyncDirectory,
      projectDraftGitHubAutomationIdentity,
      projectDraftGitHubAppInstallation,
      projectDraftGitHubRequirePR,
      projectDraftGitHubAllowDirect,
      projectDraftGitHubAllowImport,
      projectDraftGitHubAllowPush,
      projectDraftGitHubBulkSync,
      projectDraftGitHubAutoSync,
      projectDraftGitHubChecks,
      theme,
      personalPreferences,
      wordWrap,
      desktopSurface,
      desktopNotificationsEnabled,
      authStatus,
    }),
    [
      authStatus,
      canManageSystem,
      capacityFieldDrafts,
      deploymentRestricted,
      desktopNotificationsEnabled,
      desktopSurface,
      domainDraftDescription,
      domainDraftName,
      effectiveSavedSettings,
      effectiveSettings,
      fleetPools,
      loadFailed,
      loading,
      mode,
      personalPreferences,
      poolQuotaDraftDirty,
      projectDraftGitHubAllowDirect,
      projectDraftGitHubAllowImport,
      projectDraftGitHubAllowPush,
      projectDraftGitHubAllowedBranches,
      projectDraftGitHubAllowedRepos,
      projectDraftGitHubAppInstallation,
      projectDraftGitHubAutoSync,
      projectDraftGitHubAutomationIdentity,
      projectDraftGitHubBulkSync,
      projectDraftGitHubChecks,
      projectDraftGitHubDefaultBranch,
      projectDraftGitHubDefaultRepo,
      projectDraftGitHubEnabled,
      projectDraftGitHubPathTemplate,
      projectDraftGitHubRequirePR,
      projectDraftGitHubSyncDirectory,
      projectDraftMaxConcurrentTests,
      projectDraftMaxTestDurationMinutes,
      projectDraftMaxVUsers,
      projectDraftMaxVUsersPerTest,
      projectDraftName,
      projectDraftRules,
      projects,
      selectedDomain,
      selectedProject,
      settings,
      theme,
      wordWrap,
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
    () => (mode === 'workspace'
      ? filterConfiguredSettingsGroups(summary.groups, configuredQuery, effectiveFilterMode)
      : summary.groups),
    [configuredQuery, effectiveFilterMode, mode, summary.groups],
  )

  const destinationHelp = useMemo(
    () => getDestinationHelp(destinationId),
    [destinationId],
  )

  const selectedFieldHelp = selectedField ? SETTINGS_FIELD_HELP[selectedField.key] : undefined
  const selectedFieldValues = useMemo(() => {
    if (!selectedField || !selectedFieldHelp) return null
    return describeSelectedSettingValues(selectedField, {
      deploymentState: loading ? 'loading' : loadFailed ? 'unavailable' : deploymentRestricted ? 'restricted' : undefined,
      deploymentRestricted,
      settings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSettings,
      savedSettings: deploymentRestricted || loading || loadFailed || !settings ? undefined : effectiveSavedSettings,
      capacityFieldDrafts,
      selectedDomain,
      domainDraftName,
      domainDraftDescription,
      selectedProject,
      projectDraftName,
      projectDraftMaxConcurrentTests,
      projectDraftMaxVUsers,
      projectDraftMaxVUsersPerTest,
      projectDraftMaxTestDurationMinutes,
      projectDraftRules,
      poolQuotaDraftDirty,
      projectDraftGitHubEnabled,
      projectDraftGitHubAllowedRepos,
      projectDraftGitHubAllowedBranches,
      projectDraftGitHubPathTemplate,
      projectDraftGitHubDefaultRepo,
      projectDraftGitHubDefaultBranch,
      projectDraftGitHubSyncDirectory,
      projectDraftGitHubAutomationIdentity,
      projectDraftGitHubAppInstallation,
      projectDraftGitHubRequirePR,
      projectDraftGitHubAllowDirect,
      projectDraftGitHubAllowImport,
      projectDraftGitHubAllowPush,
      projectDraftGitHubBulkSync,
      projectDraftGitHubAutoSync,
      projectDraftGitHubChecks,
      theme,
      personalPreferences,
      wordWrap,
      desktopNotificationsEnabled,
    })
  }, [
    capacityFieldDrafts,
    deploymentRestricted,
    desktopNotificationsEnabled,
    domainDraftDescription,
    domainDraftName,
    effectiveSavedSettings,
    effectiveSettings,
    loadFailed,
    loading,
    personalPreferences,
    poolQuotaDraftDirty,
    projectDraftGitHubAllowDirect,
    projectDraftGitHubAllowImport,
    projectDraftGitHubAllowPush,
    projectDraftGitHubAllowedBranches,
    projectDraftGitHubAllowedRepos,
    projectDraftGitHubAppInstallation,
    projectDraftGitHubAutoSync,
    projectDraftGitHubAutomationIdentity,
    projectDraftGitHubBulkSync,
    projectDraftGitHubChecks,
    projectDraftGitHubDefaultBranch,
    projectDraftGitHubDefaultRepo,
    projectDraftGitHubEnabled,
    projectDraftGitHubPathTemplate,
    projectDraftGitHubRequirePR,
    projectDraftGitHubSyncDirectory,
    projectDraftMaxConcurrentTests,
    projectDraftMaxTestDurationMinutes,
    projectDraftMaxVUsers,
    projectDraftMaxVUsersPerTest,
    projectDraftName,
    projectDraftRules,
    selectedDomain,
    selectedField,
    selectedFieldHelp,
    selectedProject,
    settings,
    theme,
    wordWrap,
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
      aria-label="Settings companion"
      data-testid="settings-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs"
          aria-label="Settings companion views"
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
                  Focus or select any setting in the center panel to view field-level guidance, defaults, and current values here.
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
          {mode === 'workspace' && (
            <div className="settings-configured-search" role="search" aria-label="Filter configured settings">
              <input
                type="search"
                className="settings-input"
                aria-label="Filter configured settings"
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
          )}

          {summary.deploymentState === 'loading' && (
            <LoadingState what="deployment settings" inline className="settings-companion-hint" />
          )}

          {summary.deploymentState === 'unavailable' && (
            <p className="settings-companion-hint" role="status">
              Deployment settings could not be loaded for this session. Local and workspace values remain visible below.
            </p>
          )}

          {mode === 'workspace' && deploymentRestricted && (
            <p className="settings-companion-hint" role="status">
              Deployment settings require global read access. Local and workspace values remain visible below.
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
                      && (entry.rowIndex === selectedField.rowIndex
                        || (entry.rowIndex === undefined && selectedField.key === 'thresholds.phase_latency')),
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
