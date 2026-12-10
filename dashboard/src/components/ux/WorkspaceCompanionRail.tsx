import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { readStoredString, writeStoredString } from '../../utils/browserStorage'
import { preserveWorkspaceScopeHref } from '../helpRouteKey'
import EmptyState from './EmptyState'
import PanelToggle from './PanelToggle'
import TabList from './TabList'
import { useViewportMaxHeight } from './useSectionListKeys'
import '../SettingsRightRail.css'
import './WorkspaceCompanionRail.css'

export type WorkspaceCompanionRailTab = string

export interface WorkspaceCompanionCustomTab {
  id: string
  label: string
  badge?: string | number
  content?: ReactNode
}

export interface WorkspaceHelpLink {
  label: string
  href: string
  allowed?: boolean
}

export interface WorkspaceHelpTopic {
  id: string
  eyebrow?: string
  title: string
  summary: string
  points?: string[]
  callout?: string
  relatedLinks?: WorkspaceHelpLink[]
  docsHref?: string
  docsLabel?: string
}

export interface WorkspaceCompanionRailProps {
  storagePrefix: string
  ariaLabel: string
  testId?: string
  tabs?: WorkspaceCompanionCustomTab[]
  activeTab?: string
  defaultTab?: string
  onTabChange?: (tabId: string) => void
  detailsTabLabel?: string
  helpTabLabel?: string
  collapsedLabel?: string
  panelName?: string
  detailsSlot: ReactNode
  detailsEmptyTitle?: string
  detailsEmptyHint?: string
  detailsFocusTrigger?: number
  helpFocusTrigger?: number
  collapsed: boolean
  onToggleCollapsed: () => void
  defaultHelpTopic: WorkspaceHelpTopic
  activeHelpTopic?: WorkspaceHelpTopic | null
  onClearHelpTopic?: () => void
  currentHash?: string
  extraHelpContent?: ReactNode
}

function readStoredCompanionTab(storagePrefix: string, fallback = 'details', allowed?: readonly string[]): string {
  const stored = readStoredString(`${storagePrefix}.rightRailTab`)
  if (!stored) return fallback
  if (allowed && allowed.length > 0) return allowed.includes(stored) ? stored : fallback
  return stored === 'help' ? 'help' : fallback
}

export default function WorkspaceCompanionRail({
  storagePrefix,
  ariaLabel,
  testId = 'workspace-companion-rail',
  tabs,
  activeTab: controlledTab,
  defaultTab,
  onTabChange,
  detailsTabLabel = 'Details',
  helpTabLabel = 'Contextual help',
  collapsedLabel = 'Details & help',
  panelName = 'companion panel',
  detailsSlot,
  detailsEmptyTitle = 'No item selected',
  detailsEmptyHint = 'Select a row in the table to inspect its metadata and actions.',
  detailsFocusTrigger = 0,
  helpFocusTrigger = 0,
  collapsed,
  onToggleCollapsed,
  defaultHelpTopic,
  activeHelpTopic,
  onClearHelpTopic,
  currentHash = '',
  extraHelpContent,
}: WorkspaceCompanionRailProps) {
  const tabKey = `${storagePrefix}.rightRailTab`
  const resolvedTabs: WorkspaceCompanionCustomTab[] = tabs && tabs.length > 0
    ? tabs
    : [
        { id: 'details', label: detailsTabLabel },
        { id: 'help', label: helpTabLabel },
      ]
  const tabIds = resolvedTabs.map(tab => tab.id)
  const fallbackTab = defaultTab && tabIds.includes(defaultTab) ? defaultTab : tabIds[0] || 'details'
  const [uncontrolledTab, setUncontrolledTab] = useState<string>(() => (
    helpFocusTrigger > 0 && tabIds.includes('help')
      ? 'help'
      : detailsFocusTrigger > 0 && tabIds.includes('details')
        ? 'details'
        : readStoredCompanionTab(storagePrefix, fallbackTab, tabIds)
  ))
  const activeTab = controlledTab ?? (tabIds.includes(uncontrolledTab) ? uncontrolledTab : fallbackTab)
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [lastHelpTrigger, setLastHelpTrigger] = useState(helpFocusTrigger)
  const syncedTabRef = useState(() => ({ value: activeTab }))[0]
  const onTabChangeRef = useRef(onTabChange)
  onTabChangeRef.current = onTabChange
  const notifiedDetailsTriggerRef = useRef(detailsFocusTrigger)
  const notifiedHelpTriggerRef = useRef(helpFocusTrigger)

  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (detailsFocusTrigger > 0 && tabIds.includes('details') && activeTab !== 'details') {
      setUncontrolledTab('details')
    }
  } else if (helpFocusTrigger !== lastHelpTrigger) {
    setLastHelpTrigger(helpFocusTrigger)
    if (helpFocusTrigger > 0 && tabIds.includes('help') && activeTab !== 'help') {
      setUncontrolledTab('help')
    }
  }

  useEffect(() => {
    const current = controlledTab ?? syncedTabRef.value
    if (detailsFocusTrigger !== notifiedDetailsTriggerRef.current) {
      notifiedDetailsTriggerRef.current = detailsFocusTrigger
      if (detailsFocusTrigger > 0 && tabIds.includes('details') && current !== 'details') {
        onTabChangeRef.current?.('details')
      }
      return
    }
    if (helpFocusTrigger !== notifiedHelpTriggerRef.current) {
      notifiedHelpTriggerRef.current = helpFocusTrigger
      if (helpFocusTrigger > 0 && tabIds.includes('help') && current !== 'help') {
        onTabChangeRef.current?.('help')
      }
    }
  }, [controlledTab, detailsFocusTrigger, helpFocusTrigger, syncedTabRef, tabIds])

  useEffect(() => {
    if (syncedTabRef.value === activeTab) return
    syncedTabRef.value = activeTab
    writeStoredString(tabKey, activeTab)
  }, [activeTab, syncedTabRef, tabKey])

  const selectTab = (tab: string) => {
    if (controlledTab === undefined) setUncontrolledTab(tab)
    onTabChange?.(tab)
    writeStoredString(tabKey, tab)
  }

  const baseId = useId()
  const railId = `${baseId}-right-rail`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  if (collapsed) {
    return (
      <PanelToggle
        side="end"
        expanded={false}
        panelName={panelName}
        controls={railId}
        collapsedLabel={collapsedLabel}
        className="settings-right-rail-restore ux-panel-rail"
        onToggle={onToggleCollapsed}
      />
    )
  }

  const displayedTopic = activeHelpTopic || defaultHelpTopic
  const visibleRelatedLinks = (displayedTopic.relatedLinks ?? []).filter(link => link.allowed !== false)
  const scoped = (href: string) => (currentHash ? preserveWorkspaceScopeHref(href, currentHash) : href)

  const renderHelpPanel = () => (
    <div className="settings-right-rail-panel-body" data-testid={`${testId}-help`}>
      <div className="settings-companion-card">
        <div className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            {displayedTopic.eyebrow && (
              <h3 className="settings-companion-eyebrow">{displayedTopic.eyebrow}</h3>
            )}
            <strong>{displayedTopic.title}</strong>
          </div>
          {activeHelpTopic && onClearHelpTopic && (
            <button type="button" className="btn btn-sm btn-ghost" onClick={onClearHelpTopic}>
              Show overview guide
            </button>
          )}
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

        {visibleRelatedLinks.length > 0 && (
          <div className="settings-help-subsection">
            <h4>Related destinations</h4>
            <div className="settings-companion-links">
              {visibleRelatedLinks.map(link => (
                <a key={`${link.label}:${link.href}`} className="related-link" href={scoped(link.href)}>
                  {link.label}
                </a>
              ))}
            </div>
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

      {extraHelpContent}

      <p className="settings-companion-hint">
        Focus or select filters and column headers to switch this guide to that topic.
      </p>
    </div>
  )

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail"
      aria-label={ariaLabel}
      data-testid={testId}
    >
      <div className="settings-right-rail-header">
        <TabList className="settings-right-rail-tabs ux-underline-tabs" aria-label={`${ariaLabel} views`}>
          {resolvedTabs.map(tab => (
            <button
              key={tab.id}
              id={`${baseId}-tab-${tab.id}`}
              type="button"
              role="tab"
              aria-selected={activeTab === tab.id}
              tabIndex={activeTab === tab.id ? 0 : -1}
              className="settings-right-rail-tab ux-underline-tab"
              onClick={() => selectTab(tab.id)}
            >
              <span>{tab.label}</span>
              {tab.badge !== undefined && tab.badge !== '' && (
                <span className="settings-right-rail-count">{tab.badge}</span>
              )}
            </button>
          ))}
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName={panelName}
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      {resolvedTabs.map(tab => {
        const selected = activeTab === tab.id
        const panelContent = tab.content !== undefined
          ? tab.content
          : tab.id === 'help'
            ? renderHelpPanel()
            : (
              <div className="settings-right-rail-panel-body" data-testid={`${testId}-details`}>
                {detailsSlot || (
                  <EmptyState compact title={detailsEmptyTitle} hint={detailsEmptyHint} />
                )}
              </div>
            )
        return (
          <section key={tab.id} role="tabpanel" aria-labelledby={`${baseId}-tab-${tab.id}`} hidden={!selected}>
            {selected && panelContent}
          </section>
        )
      })}
    </aside>
  )
}
