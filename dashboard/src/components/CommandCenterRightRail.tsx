import { type KeyboardEvent, type ReactNode, useCallback, useEffect, useId, useRef, useState } from 'react'
import type { CommandCenterRightRailTab } from './commandCenterRightRailState'
import { preserveWorkspaceScopeHref } from './helpRouteKey'
import {
  getCommandCenterDefaultHelpTopic,
  type CommandCenterHelpContext,
} from './commandCenterHelpCatalog'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './ux/ux.css'
import './SettingsRightRail.css'

export type { CommandCenterRightRailTab }

export interface CommandCenterRightRailProps {
  variant: 'ops' | 'grafana'
  activeTab: CommandCenterRightRailTab
  onSelectTab: (tab: CommandCenterRightRailTab) => void
  collapsed: boolean
  onToggleCollapsed: () => void
  visibleGroupCount?: number
  totalGroupCount?: number
  errorCount?: number
  detailsSlot?: ReactNode
  onGraphDetailsTargetChange?: (node: HTMLElement | null) => void
  groupsSlot?: ReactNode
  onGraphOptionsTargetChange?: (node: HTMLElement | null) => void
  helpContext: CommandCenterHelpContext
  currentHash?: string
}

export default function CommandCenterRightRail({
  variant,
  activeTab,
  onSelectTab,
  collapsed,
  onToggleCollapsed,
  visibleGroupCount = 0,
  totalGroupCount = 0,
  errorCount = 0,
  detailsSlot,
  onGraphDetailsTargetChange,
  groupsSlot,
  onGraphOptionsTargetChange,
  helpContext,
  currentHash = '',
}: CommandCenterRightRailProps) {
  const isGrafana = variant === 'grafana'
  const effectiveTab: CommandCenterRightRailTab = !isGrafana && (activeTab === 'groups' || activeTab === 'options')
    ? 'details'
    : activeTab

  const baseId = useId()
  const railId = `${baseId}-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const groupsTabId = `${baseId}-tab-groups`
  const optionsTabId = `${baseId}-tab-options`
  const helpTabId = `${baseId}-tab-help`

  const detailsTabRef = useRef<HTMLButtonElement>(null)
  const groupsTabRef = useRef<HTMLButtonElement>(null)
  const optionsTabRef = useRef<HTMLButtonElement>(null)
  const helpTabRef = useRef<HTMLButtonElement>(null)

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--command-right-rail-max-height',
    minWidthPx: 821,
  })
  const railNodeRef = useRef<HTMLDivElement | null>(null)
  const setRailRef = useCallback((node: HTMLDivElement | null) => {
    railNodeRef.current = node
    viewportRef(node)
  }, [viewportRef])
  const [shelfHeightSync, setShelfHeightSync] = useState(false)

  useEffect(() => {
    const el = railNodeRef.current
    const page = el?.closest<HTMLElement>('.command-center-page')
    if (collapsed || !el || !page || typeof MutationObserver === 'undefined') return
    const readOffsets = () => `${page.style.getPropertyValue('--command-header-offset')}|${page.style.getPropertyValue('--command-shelf-height')}`
    let lastOffsets = readOffsets()
    const observer = new MutationObserver(() => {
      const nextOffsets = readOffsets()
      if (nextOffsets !== lastOffsets) {
        lastOffsets = nextOffsets
        // Toggle a harmless marker class on `el` so `useViewportMaxHeight`'s attribute
        // observer recomputes `--command-right-rail-max-height` after header/shelf size changes.
        setShelfHeightSync(prev => !prev)
      }
    })
    observer.observe(page, { attributes: true, attributeFilter: ['style'] })
    return () => observer.disconnect()
  }, [collapsed])

  useEffect(() => {
    if (collapsed) return
    const activeRef = effectiveTab === 'details'
      ? detailsTabRef.current
      : effectiveTab === 'groups'
        ? groupsTabRef.current
        : effectiveTab === 'options'
          ? optionsTabRef.current
          : helpTabRef.current
    const tabList = activeRef?.parentElement
    if (!activeRef || !tabList || tabList.scrollWidth <= tabList.clientWidth) return
    // Adjust horizontal tab-strip scroll using bounding-box deltas relative to `tabList`
    // rather than `offsetLeft` (which includes header padding) or `scrollIntoView` (which jumps vertically).
    const tabRect = activeRef.getBoundingClientRect()
    const listRect = tabList.getBoundingClientRect()
    if (tabRect.width <= 0 || listRect.width <= 0) return
    if (tabRect.left < listRect.left) {
      tabList.scrollLeft += tabRect.left - listRect.left
    } else if (tabRect.right > listRect.right) {
      tabList.scrollLeft += tabRect.right - listRect.right
    }
  }, [collapsed, effectiveTab])

  const handleRailTabKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return
    const direction = event.key === 'ArrowRight' || event.key === 'ArrowDown'
      ? 1
      : event.key === 'ArrowLeft' || event.key === 'ArrowUp'
        ? -1
        : 0
    if (!direction && event.key !== 'Home' && event.key !== 'End') return
    const tabs = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .filter(tab => !tab.disabled && tab.closest('[role="tablist"]') === event.currentTarget && !tab.closest('[hidden], [inert]'))
    const index = tabs.indexOf(event.target as HTMLButtonElement)
    if (index < 0 || tabs.length === 0) return
    event.preventDefault()
    const next = event.key === 'Home'
      ? 0
      : event.key === 'End'
        ? tabs.length - 1
        : (index + direction + tabs.length) % tabs.length
    tabs[next].focus({ preventScroll: true })
    tabs[next].click()
  }

  const displayedTopic = getCommandCenterDefaultHelpTopic(helpContext)
  const scoped = (href: string) => (currentHash ? preserveWorkspaceScopeHref(href, currentHash) : href)

  if (collapsed) {
    return (
      <>
        <PanelToggle
          side="end"
          expanded={false}
          panelName="live run sidebar"
          controls={railId}
          collapsedLabel={isGrafana ? 'Details, groups & options' : 'Details & help'}
          className="settings-right-rail-restore ux-panel-rail"
          onToggle={onToggleCollapsed}
        />
        {/* Keep the Graph Options portal host mounted while collapsed so
            TestExecutionCharts continues to target the sidebar rather than
            duplicating display controls inside the Configure Graphs drawer. */}
        {isGrafana && (
          <div ref={onGraphOptionsTargetChange} className="command-graph-options-slot" hidden />
        )}
      </>
    )
  }

  const hasUnderLoadSwitch = isGrafana && helpContext.activeGraphGroupTab === 'under_load'

  return (
    <div
      ref={setRailRef}
      id={railId}
      className={`settings-right-rail command-center-right-rail${hasUnderLoadSwitch ? ' with-under-load-switch' : ''}${shelfHeightSync ? ' shelf-sync' : ''}`}
      data-testid="command-center-right-rail"
    >
      <div className="settings-right-rail-header">
        <div
          tabIndex={-1}
          role="tablist"
          className="ux-tablist settings-right-rail-tabs"
          aria-label={isGrafana ? 'Graph wall sidebar tabs' : 'Command center sidebar tabs'}
          onKeyDown={handleRailTabKeyDown}
        >
          <button
            ref={detailsTabRef}
            id={detailsTabId}
            type="button"
            role="tab"
            aria-selected={effectiveTab === 'details'}
            tabIndex={effectiveTab === 'details' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => onSelectTab('details')}
          >
            <span>Details</span>
            {errorCount > 0 && (
              <span
                className="settings-right-rail-count"
                aria-label={`${errorCount} active error signature${errorCount === 1 ? '' : 's'}`}
              >
                {errorCount}
              </span>
            )}
          </button>
          {isGrafana && (
            <button
              ref={groupsTabRef}
              id={groupsTabId}
              type="button"
              role="tab"
              aria-selected={effectiveTab === 'groups'}
              tabIndex={effectiveTab === 'groups' ? 0 : -1}
              className="settings-right-rail-tab"
              onClick={() => onSelectTab('groups')}
            >
              <span>Groups</span>
              <span
                className="settings-right-rail-count"
                aria-label={`${visibleGroupCount} of ${totalGroupCount} groups visible`}
              >
                {visibleGroupCount}/{totalGroupCount}
              </span>
            </button>
          )}
          {isGrafana && (
            <button
              ref={optionsTabRef}
              id={optionsTabId}
              type="button"
              role="tab"
              aria-selected={effectiveTab === 'options'}
              tabIndex={effectiveTab === 'options' ? 0 : -1}
              className="settings-right-rail-tab"
              onClick={() => onSelectTab('options')}
            >
              Options
            </button>
          )}
          <button
            ref={helpTabRef}
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={effectiveTab === 'help'}
            tabIndex={effectiveTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => onSelectTab('help')}
          >
            Help
          </button>
        </div>
        <PanelToggle
          side="end"
          expanded={true}
          panelName="live run sidebar"
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      <section
        role="tabpanel"
        aria-labelledby={detailsTabId}
        hidden={effectiveTab !== 'details'}
      >
        {effectiveTab === 'details' && (
          <div className="settings-right-rail-panel-body" data-testid="command-center-panel-details">
            {isGrafana && (
              <div ref={onGraphDetailsTargetChange} className="command-graph-details-slot" />
            )}
            {detailsSlot || (!isGrafana && (
              <EmptyState
                compact
                title="No run details yet"
                hint="Error signatures and capacity status will appear here once execution produces samples."
              />
            ))}
          </div>
        )}
      </section>

      {isGrafana && (
        <section
          role="tabpanel"
          aria-labelledby={groupsTabId}
          hidden={effectiveTab !== 'groups'}
        >
          {effectiveTab === 'groups' && (
            <div className="settings-right-rail-panel-body" data-testid="command-center-panel-groups">
              {groupsSlot || (
                <EmptyState
                  compact
                  title="No groups configured"
                  hint="Load groups for the selected run will appear here."
                />
              )}
            </div>
          )}
        </section>
      )}

      {isGrafana && (
        <section
          role="tabpanel"
          aria-labelledby={optionsTabId}
          hidden={effectiveTab !== 'options'}
        >
          <div className="settings-right-rail-panel-body" data-testid="command-center-panel-options">
            <div ref={onGraphOptionsTargetChange} className="command-graph-options-slot" />
          </div>
        </section>
      )}

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={effectiveTab !== 'help'}
      >
        {effectiveTab === 'help' && (
          <div className="settings-right-rail-panel-body" data-testid="command-center-panel-help">
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  {displayedTopic.eyebrow && (
                    <p className="settings-companion-eyebrow">{displayedTopic.eyebrow}</p>
                  )}
                  <h3 className="settings-companion-title">{displayedTopic.title}</h3>
                </div>
              </div>

              <p className="settings-help-copy">{displayedTopic.summary}</p>

              {displayedTopic.points && displayedTopic.points.length > 0 && (
                <div className="settings-help-subsection">
                  <h4>Key details</h4>
                  <ul className="workspace-help-points">
                    {displayedTopic.points.map(point => (
                      <li key={point}>{point}</li>
                    ))}
                  </ul>
                </div>
              )}

              {displayedTopic.callout && (
                <div className="settings-help-subsection">
                  <h4>Operational note</h4>
                  <p className="settings-help-copy">{displayedTopic.callout}</p>
                </div>
              )}

              {displayedTopic.docsHref && (
                <div>
                  <a className="related-link" href={scoped(displayedTopic.docsHref)}>
                    {displayedTopic.docsLabel || 'Open documentation'}
                  </a>
                </div>
              )}
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
