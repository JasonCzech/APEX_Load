import { type ReactNode, useEffect, useId, useState } from 'react'
import { readStoredString, writeStoredString } from '../../utils/browserStorage'
import { preserveWorkspaceScopeHref } from '../helpRouteKey'
import EmptyState from './EmptyState'
import PanelToggle from './PanelToggle'
import TabList from './TabList'
import { useViewportMaxHeight } from './useSectionListKeys'
import '../SettingsRightRail.css'
import './WorkspaceCompanionRail.css'

export type WorkspaceCompanionRailTab = 'details' | 'help'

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

function readStoredCompanionTab(storagePrefix: string): WorkspaceCompanionRailTab {
  return readStoredString(`${storagePrefix}.rightRailTab`) === 'help' ? 'help' : 'details'
}

export default function WorkspaceCompanionRail({
  storagePrefix,
  ariaLabel,
  testId = 'workspace-companion-rail',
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
  const [activeTab, setActiveTab] = useState<WorkspaceCompanionRailTab>(() => (
    helpFocusTrigger > 0
      ? 'help'
      : detailsFocusTrigger > 0
        ? 'details'
        : readStoredCompanionTab(storagePrefix)
  ))
  const [lastDetailsTrigger, setLastDetailsTrigger] = useState(detailsFocusTrigger)
  const [lastHelpTrigger, setLastHelpTrigger] = useState(helpFocusTrigger)
  const syncedTabRef = useState(() => ({ value: activeTab }))[0]

  if (detailsFocusTrigger !== lastDetailsTrigger) {
    setLastDetailsTrigger(detailsFocusTrigger)
    if (detailsFocusTrigger > 0 && activeTab !== 'details') {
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
    writeStoredString(tabKey, activeTab)
  }, [activeTab, syncedTabRef, tabKey])

  const selectTab = (tab: WorkspaceCompanionRailTab) => {
    setActiveTab(tab)
    writeStoredString(tabKey, tab)
  }

  const baseId = useId()
  const railId = `${baseId}-right-rail`
  const detailsTabId = `${baseId}-tab-details`
  const helpTabId = `${baseId}-tab-help`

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

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail"
      aria-label={ariaLabel}
      data-testid={testId}
    >
      <div className="settings-right-rail-header">
        <TabList className="settings-right-rail-tabs" aria-label={`${ariaLabel} views`}>
          <button
            id={detailsTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'details'}
            tabIndex={activeTab === 'details' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => selectTab('details')}
          >
            {detailsTabLabel}
          </button>
          <button
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'help'}
            tabIndex={activeTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => selectTab('help')}
          >
            {helpTabLabel}
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName={panelName}
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      <section role="tabpanel" aria-labelledby={detailsTabId} hidden={activeTab !== 'details'}>
        {activeTab === 'details' && (
          <div className="settings-right-rail-panel-body" data-testid={`${testId}-details`}>
            {detailsSlot || (
              <EmptyState compact title={detailsEmptyTitle} hint={detailsEmptyHint} />
            )}
          </div>
        )}
      </section>

      <section role="tabpanel" aria-labelledby={helpTabId} hidden={activeTab !== 'help'}>
        {activeTab === 'help' && (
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
        )}
      </section>
    </aside>
  )
}
