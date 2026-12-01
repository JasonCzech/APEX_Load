import { type ReactNode, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ImportReviewTabList } from './ImportReviewTabs'
import './recordingSharedControls.css'
import './RecordingStudio.css'

export interface RecordingReviewTabItem<T extends string = string> {
  readonly id: T
  readonly label: string
  readonly count?: number
  readonly checking?: boolean
  readonly hidden?: boolean
  readonly panel: ReactNode
}

export interface RecordingReviewBlockingNotice<T extends string = string> {
  readonly count: number
  readonly targetTabId: T
  readonly label?: string
}

export interface RecordingReviewWorkspaceProps<T extends string = string> {
  header: ReactNode
  optionsStrip?: ReactNode
  blockingNotice?: RecordingReviewBlockingNotice<T> | null
  tabs: readonly RecordingReviewTabItem<T>[]
  activeTab: T
  onTabChange: (tabId: T) => void
  ariaLabel: string
  idPrefix?: string
  className?: string
  countSingularLabel?: string
  countPluralLabel?: string
}

/**
 * Shared container-responsive review shell for Browser, HTTP Proxy, and Device
 * recordings. Keeps all visible tab panels mounted with plain `hidden` so
 * live child form state and refs (credentials, parameterization) persist across
 * tab switches.
 */
export default function RecordingReviewWorkspace<T extends string = string>({
  header,
  optionsStrip,
  blockingNotice,
  tabs,
  activeTab,
  onTabChange,
  ariaLabel,
  idPrefix,
  className,
  countSingularLabel = 'review item',
  countPluralLabel = 'review items',
}: RecordingReviewWorkspaceProps<T>) {
  const generatedId = useId()
  const prefix = idPrefix || generatedId
  const tabId = useCallback((tab: T) => `${prefix}-tab-${tab}`, [prefix])
  const panelId = useCallback((tab: T) => `${prefix}-panel-${tab}`, [prefix])

  const visibleTabs = useMemo(
    () => tabs.filter(tab => !tab.hidden),
    [tabs],
  )
  const resolvedActive = (
    visibleTabs.some(tab => tab.id === activeTab) ? activeTab : visibleTabs[0]?.id
  ) ?? activeTab

  useEffect(() => {
    const firstVisible = visibleTabs[0]?.id
    if (firstVisible && !visibleTabs.some(tab => tab.id === activeTab)) {
      onTabChange(firstVisible)
    }
  }, [activeTab, onTabChange, visibleTabs])

  const counts = useMemo(() => {
    const map: Partial<Record<T, number>> = {}
    for (const tab of visibleTabs) {
      if (typeof tab.count === 'number' && tab.count > 0) {
        map[tab.id] = tab.count
      }
    }
    return map
  }, [visibleTabs])

  const checkingTabs = useMemo(() => {
    const map: Partial<Record<T, boolean>> = {}
    let anyChecking = false
    for (const tab of visibleTabs) {
      if (tab.checking) {
        map[tab.id] = true
        anyChecking = true
      }
    }
    return anyChecking ? map : undefined
  }, [visibleTabs])

  const pendingFocusTabRef = useRef<T | null>(null)
  const [jumpFocusSeq, setJumpFocusSeq] = useState(0)

  const handleJumpToTab = (targetTabId: T) => {
    pendingFocusTabRef.current = targetTabId
    onTabChange(targetTabId)
    setJumpFocusSeq(current => current + 1)
  }

  useLayoutEffect(() => {
    const pending = pendingFocusTabRef.current
    if (!pending) return
    if (!visibleTabs.some(tab => tab.id === pending)) {
      pendingFocusTabRef.current = null
      return
    }
    if (pending !== resolvedActive) return
    pendingFocusTabRef.current = null
    document.getElementById(tabId(pending))?.focus()
    document.getElementById(panelId(pending))?.scrollIntoView?.({ block: 'nearest' })
  }, [jumpFocusSeq, panelId, resolvedActive, tabId, visibleTabs])

  const blockingTargetTab = blockingNotice
    ? visibleTabs.find(tab => tab.id === blockingNotice.targetTabId)
    : undefined

  return (
    <div className={className ? `rec-review-workspace ${className}` : 'rec-review-workspace'}>
      <div className="rec-review-header">
        {header}
        {blockingNotice && (blockingNotice.count > 0 || Boolean(blockingNotice.label)) && (
          <div className="rec-review-blocking-notice" role="status">
            <span className="rec-review-blocking-text">
              {blockingNotice.label
                ?? `${blockingNotice.count} ${blockingNotice.count === 1 ? 'credential needs' : 'credentials need'} attention before saving.`}
            </span>
            <button
              type="button"
              className="rec-review-blocking-jump"
              onClick={() => handleJumpToTab(blockingTargetTab ? blockingTargetTab.id : blockingNotice.targetTabId)}
            >
              Review {blockingTargetTab?.label ?? blockingNotice.targetTabId}
            </button>
          </div>
        )}
      </div>
      {optionsStrip && (
        <div className="rec-review-options-strip">
          {optionsStrip}
        </div>
      )}
      <ImportReviewTabList
        tabs={visibleTabs}
        active={resolvedActive}
        onChange={onTabChange}
        counts={counts}
        checkingTabs={checkingTabs}
        tabId={tabId}
        panelId={panelId}
        ariaLabel={ariaLabel}
        countSingularLabel={countSingularLabel}
        countPluralLabel={countPluralLabel}
      />
      <div className="import-review-panel rec-review-panels">
        {visibleTabs.map(tab => (
          <div
            key={tab.id}
            role="tabpanel"
            id={panelId(tab.id)}
            aria-labelledby={tabId(tab.id)}
            hidden={tab.id !== resolvedActive}
          >
            {tab.panel}
          </div>
        ))}
      </div>
    </div>
  )
}
