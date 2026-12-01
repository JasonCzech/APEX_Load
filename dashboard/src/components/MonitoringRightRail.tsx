import { type ReactNode, useEffect, useId, useMemo, useState } from 'react'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import {
  buildMonitoringConfiguredSummary,
  filterMonitoringConfiguredGroups,
  type MonitoringConfiguredEntry,
  type MonitoringConfiguredFilterMode,
  type MonitoringConfiguredSummaryInput,
} from './monitoringConfiguredSummaryModel'
import {
  getMonitorCardHelp,
  getMonitorCategoryHelp,
  type MonitoringCategoryKey,
} from './monitoringHelpCatalog'
import { settingsDestination, settingsHref } from './settingsNavigation'
import type { SelectedSettingTarget } from './settingsHelpCatalog'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'
import './MonitoringRightRail.css'

export type MonitoringRightRailTab = 'details' | 'help' | 'configured'

export const MONITORING_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.monitoring.rightRailCollapsed'
export const MONITORING_RIGHT_RAIL_TAB_KEY = 'apexload.monitoring.rightRailTab'

function canOpenRelatedSetting(
  settingId: string,
  canManageSystem?: boolean,
  canManageProjects?: boolean,
): boolean {
  const destination = settingsDestination(settingId)
  if (!destination) return false
  if (destination.scope === 'browser') return true
  if (destination.scope === 'project') return Boolean(canManageSystem || canManageProjects)
  return Boolean(canManageSystem)
}

function readStoredMonitoringRightRailTab(): MonitoringRightRailTab {
  const stored = readStoredString(MONITORING_RIGHT_RAIL_TAB_KEY)
  if (stored === 'details' || stored === 'help' || stored === 'configured') {
    return stored
  }
  return 'help'
}

export interface MonitoringRightRailProps {
  activeCategoryId: MonitoringCategoryKey
  currentHash?: string
  hasDetailsTab: boolean
  detailsSlot?: ReactNode
  detailsEmptyTitle?: string
  detailsEmptyHint?: string
  detailsFocusTrigger?: number
  helpFocusTrigger?: number
  selectedHelpTarget: SelectedSettingTarget | null
  onClearSelection: () => void
  onJumpToEntry: (entry: MonitoringConfiguredEntry) => void
  collapsed: boolean
  onToggleCollapsed: () => void
  summaryInput: MonitoringConfiguredSummaryInput
}

export default function MonitoringRightRail({
  activeCategoryId,
  currentHash,
  hasDetailsTab,
  detailsSlot,
  detailsEmptyTitle = 'No event selected',
  detailsEmptyHint = 'Select any run or reservation in the calendar to inspect its topology, workload, and actions.',
  detailsFocusTrigger = 0,
  helpFocusTrigger = 0,
  selectedHelpTarget,
  onClearSelection,
  onJumpToEntry,
  collapsed,
  onToggleCollapsed,
  summaryInput,
}: MonitoringRightRailProps) {
  const [activeTab, setActiveTab] = useState<MonitoringRightRailTab>(() => (
    detailsFocusTrigger > 0 && hasDetailsTab
      ? 'details'
      : helpFocusTrigger > 0
        ? 'help'
        : readStoredMonitoringRightRailTab()
  ))
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [lastHelpTrigger, setLastHelpTrigger] = useState(helpFocusTrigger)
  const [configuredQuery, setConfiguredQuery] = useState('')
  const [configuredFilter, setConfiguredFilter] = useState<MonitoringConfiguredFilterMode>('all')
  const syncedTabRef = useState(() => ({ value: activeTab }))[0]

  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (detailsFocusTrigger > 0 && hasDetailsTab && activeTab !== 'details') {
      setActiveTab('details')
    }
  } else if (helpFocusTrigger !== lastHelpTrigger) {
    setLastHelpTrigger(helpFocusTrigger)
    if (helpFocusTrigger > 0 && activeTab !== 'help') {
      setActiveTab('help')
    }
  }

  useEffect(() => {
    if (syncedTabRef.value === activeTab) return
    syncedTabRef.value = activeTab
    writeStoredString(MONITORING_RIGHT_RAIL_TAB_KEY, activeTab)
  }, [activeTab, syncedTabRef])

  const effectiveTab: MonitoringRightRailTab = !hasDetailsTab && activeTab === 'details' ? 'help' : activeTab

  const baseId = useId()
  const railId = `${baseId}-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const helpTabId = `${baseId}-tab-help`
  const configuredTabId = `${baseId}-tab-configured`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const selectTab = (tab: MonitoringRightRailTab) => {
    setActiveTab(tab)
    writeStoredString(MONITORING_RIGHT_RAIL_TAB_KEY, tab)
  }

  const summary = useMemo(
    () => buildMonitoringConfiguredSummary(summaryInput),
    [summaryInput],
  )

  useEffect(() => {
    if (configuredFilter === 'attention' && summary.attentionCount === 0) {
      setConfiguredFilter('all')
    }
  }, [configuredFilter, summary.attentionCount])

  const effectiveFilterMode: MonitoringConfiguredFilterMode =
    configuredFilter === 'attention' && summary.attentionCount === 0
      ? 'all'
      : configuredFilter

  const filteredGroups = useMemo(
    () => filterMonitoringConfiguredGroups(summary.groups, configuredQuery, effectiveFilterMode),
    [configuredQuery, effectiveFilterMode, summary.groups],
  )

  const categoryHelp = useMemo(
    () => getMonitorCategoryHelp(activeCategoryId),
    [activeCategoryId],
  )

  const selectedCardHelp = selectedHelpTarget ? getMonitorCardHelp(selectedHelpTarget.key) : undefined
  const visibleCardRelatedSettings = useMemo(
    () => (selectedCardHelp?.relatedSettings ?? []).filter(setting =>
      canOpenRelatedSetting(setting.id, summaryInput.canManageSystem, summaryInput.canManageProjects),
    ),
    [selectedCardHelp, summaryInput.canManageProjects, summaryInput.canManageSystem],
  )
  const visibleCategoryRelatedSettings = useMemo(
    () => categoryHelp.relatedSettings.filter(setting =>
      canOpenRelatedSetting(setting.id, summaryInput.canManageSystem, summaryInput.canManageProjects),
    ),
    [categoryHelp.relatedSettings, summaryInput.canManageProjects, summaryInput.canManageSystem],
  )
  const liveStatusEntry = useMemo(() => {
    if (!selectedCardHelp) return undefined
    const entries = summary.groups.flatMap(g => g.entries)
    const exactMatch = (
      entries.find(e => e.key === selectedCardHelp.key && e.attention)
      ?? entries.find(e => e.key === selectedCardHelp.key)
    )
    if (exactMatch || selectedCardHelp.cardId !== selectedCardHelp.key) return exactMatch
    return (
      entries.find(e => e.cardId === selectedCardHelp.cardId && e.attention)
      ?? entries.find(e => e.cardId === selectedCardHelp.cardId)
    )
  }, [selectedCardHelp, summary.groups])

  if (collapsed) {
    return (
      <PanelToggle
        side="end"
        expanded={false}
        panelName="monitoring companion panel"
        controls={railId}
        collapsedLabel={hasDetailsTab ? 'Details, help & configured' : 'Help & configured'}
        className="settings-right-rail-restore ux-panel-rail"
        onToggle={onToggleCollapsed}
      />
    )
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail"
      aria-label="Monitoring companion"
      data-testid="monitoring-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs"
          aria-label="Monitoring companion views"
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
          panelName="monitoring companion panel"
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
          {effectiveTab === 'details' && (
            <div className="settings-right-rail-panel-body" data-testid="monitoring-panel-details">
              {detailsSlot || (
                <EmptyState
                  compact
                  title={detailsEmptyTitle}
                  hint={detailsEmptyHint}
                />
              )}
            </div>
          )}
        </section>
      )}

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={effectiveTab !== 'help'}
      >
        {effectiveTab === 'help' && (
          <div className="settings-right-rail-panel-body">
          {selectedCardHelp ? (
            <div className="settings-companion-card" data-testid="monitoring-card-help">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3>{selectedCardHelp.title}</h3>
                  <div className="settings-help-path">
                    <code>{selectedCardHelp.key}</code>
                  </div>
                </div>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={onClearSelection}
                >
                  Show category guide
                </button>
              </div>

              <div className="settings-companion-badges">
                <span className="settings-companion-chip">{selectedCardHelp.scope}</span>
                {liveStatusEntry && (
                  <span className={`settings-companion-chip${liveStatusEntry.attention ? ' unsaved' : ''}`}>
                    {liveStatusEntry.valueText}
                  </span>
                )}
              </div>

              <div className="settings-help-subsection">
                <h4>What it monitors</h4>
                <p className="settings-help-copy">{selectedCardHelp.whatItMonitors}</p>
              </div>

              <div className="settings-help-subsection">
                <h4>Summary</h4>
                <p className="settings-help-copy">{selectedCardHelp.summary}</p>
              </div>

              <div className="settings-help-subsection">
                <h4>Operational note</h4>
                <p className="settings-help-copy">{selectedCardHelp.operationalNote}</p>
              </div>

              {visibleCardRelatedSettings.length > 0 && (
                <div className="settings-help-subsection">
                  <h4>Related settings</h4>
                  <div className="settings-companion-links">
                    {visibleCardRelatedSettings.map(setting => (
                      <a key={setting.id} className="related-link" href={settingsHref(setting.id, currentHash)}>
                        {setting.label}
                      </a>
                    ))}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="settings-companion-card" data-testid="monitoring-category-help">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">View guide</h3>
                  <strong>{categoryHelp.title}</strong>
                </div>
                <span className="settings-companion-chip">{categoryHelp.scope}</span>
              </div>

              <dl className="settings-help-kv">
                <div>
                  <dt>Applies to</dt>
                  <dd>{categoryHelp.scope}</dd>
                </div>
                <div>
                  <dt>Refresh cadence</dt>
                  <dd>{categoryHelp.pollingText}</dd>
                </div>
                <div>
                  <dt>Access</dt>
                  <dd>{categoryHelp.accessText}</dd>
                </div>
              </dl>

              <div className="settings-help-subsection">
                <h4>What this view covers</h4>
                <p className="settings-help-copy">{categoryHelp.summary}</p>
              </div>

              <div className="settings-help-subsection">
                <h4>Key considerations</h4>
                <p className="settings-help-copy">{categoryHelp.implications}</p>
              </div>

              {visibleCategoryRelatedSettings.length > 0 && (
                <div className="settings-help-subsection">
                  <h4>Related settings</h4>
                  <div className="settings-companion-links">
                    {visibleCategoryRelatedSettings.map(setting => (
                      <a key={setting.id} className="related-link" href={settingsHref(setting.id, currentHash)}>
                        {setting.label}
                      </a>
                    ))}
                  </div>
                </div>
              )}

              {categoryHelp.docsHref && (
                <div>
                  <a className="related-link" href={preserveWorkspaceScopeHref(categoryHelp.docsHref, currentHash || (typeof window !== 'undefined' ? window.location.hash : ''))}>
                    Open documentation
                  </a>
                </div>
              )}

              <p className="settings-companion-hint">
                Click any card’s ? icon or focus a filter control to inspect card-specific details and related settings here.
              </p>
            </div>
          )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={configuredTabId}
        hidden={effectiveTab !== 'configured'}
      >
        {effectiveTab === 'configured' && (
          <div className="settings-right-rail-panel-body" data-testid="monitoring-configured-panel">
          <div className="settings-configured-search" role="search" aria-label="Filter monitoring configuration">
            <input
              type="search"
              className="settings-input"
              aria-label="Filter monitoring configuration"
              placeholder="Filter live configuration…"
              autoComplete="off"
              value={configuredQuery}
              onChange={event => setConfiguredQuery(event.target.value)}
            />
            <div className="settings-configured-filters" role="group" aria-label="Filter by health state">
              <button
                type="button"
                className="settings-configured-filter-btn"
                aria-pressed={effectiveFilterMode === 'all'}
                onClick={() => setConfiguredFilter('all')}
              >
                All items ({summary.totalCount})
              </button>
              {summary.attentionCount > 0 && (
                <button
                  type="button"
                  className="settings-configured-filter-btn"
                  aria-pressed={effectiveFilterMode === 'attention'}
                  onClick={() => setConfiguredFilter('attention')}
                >
                  Attention ({summary.attentionCount})
                </button>
              )}
            </div>
          </div>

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
                      selectedHelpTarget
                      && (selectedHelpTarget.key === entry.key || selectedHelpTarget.key === entry.cardId),
                    )
                    return (
                      <div
                        key={entry.id}
                        className={`settings-configured-entry${isSelected ? ' selected' : ''}`}
                        data-monitoring-entry={entry.id}
                      >
                        <dt>
                          <button
                            type="button"
                            className="settings-configured-jump"
                            onClick={() => onJumpToEntry(entry)}
                          >
                            {entry.label}
                          </button>
                        </dt>
                        <dd>
                          <span className="settings-configured-value">{entry.valueText}</span>
                          {entry.attention && (
                            <span className="settings-companion-badges">
                              <span className="settings-companion-chip unsaved">Attention</span>
                            </span>
                          )}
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
              title="No matching configuration items."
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
                  {configuredQuery ? 'Clear search' : 'Show all items'}
                </button>
              ) : undefined}
            />
          )}
          </div>
        )}
      </section>
    </aside>
  )
}
