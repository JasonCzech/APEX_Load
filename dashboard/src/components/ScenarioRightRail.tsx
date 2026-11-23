import { useEffect, useId, useRef, type ReactNode } from 'react'
import {
  getScenarioStepHelp,
  type ConfiguredScenarioItem,
  type ScenarioRightRailTab,
  type ScenarioRunHelpSection,
} from './scenarioContextualHelp'
import type { ScenarioSourceMode, ScenarioWizardStep } from './scenarioWizardUtils'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'

export interface ScenarioRightRailProps {
  open: boolean
  activeTab: ScenarioRightRailTab
  onToggleOpen: () => void
  onSelectTab: (tab: ScenarioRightRailTab) => void
  step: ScenarioWizardStep
  runSection?: ScenarioRunHelpSection
  sourceMode: ScenarioSourceMode
  isGoalDriven: boolean
  showModelPreview: boolean
  sourcePending: boolean
  previewNode?: ReactNode
  configuredItems: readonly ConfiguredScenarioItem[]
  onJumpToStep: (step: ScenarioWizardStep, runSection?: ScenarioRunHelpSection) => void
}

function tabStatusLabel(status: ConfiguredScenarioItem['status']): string {
  switch (status) {
    case 'attention':
      return 'Needs attention'
    case 'configured':
      return 'Set'
    case 'default':
    default:
      return 'Default'
  }
}

export default function ScenarioRightRail({
  open,
  activeTab,
  onToggleOpen,
  onSelectTab,
  step,
  runSection,
  sourceMode,
  isGoalDriven,
  showModelPreview,
  sourcePending,
  previewNode,
  configuredItems,
  onJumpToStep,
}: ScenarioRightRailProps) {
  const railId = useId()
  const previewTabId = useId()
  const helpTabId = useId()
  const configuredTabId = useId()
  const previewTabRef = useRef<HTMLButtonElement>(null)
  const helpTabRef = useRef<HTMLButtonElement>(null)
  const configuredTabRef = useRef<HTMLButtonElement>(null)
  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  useEffect(() => {
    if (!open) return
    const ref = activeTab === 'preview'
      ? previewTabRef.current
      : activeTab === 'help'
        ? helpTabRef.current
        : configuredTabRef.current
    ref?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [activeTab, open])

  const helpTopic = getScenarioStepHelp(step, { runSection, sourceMode, isGoalDriven })
  const configuredCount = configuredItems.filter(item => item.status === 'configured').length
  const attentionCount = configuredItems.filter(item => item.status === 'attention').length

  if (!open) {
    return (
      <PanelToggle
        side="end"
        expanded={false}
        panelName="scenario companion panel"
        collapsedLabel="Preview, help & configured"
        controls={railId}
        className="settings-right-rail-restore ux-panel-rail"
        onToggle={onToggleOpen}
      />
    )
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail scenario-right-rail"
      aria-label="Scenario companion"
      data-testid="scenario-right-rail"
    >
      <div className="settings-right-rail-header">
        <TabList className="settings-right-rail-tabs" aria-label="Scenario companion views">
          <button
            ref={previewTabRef}
            id={previewTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'preview'}
            tabIndex={activeTab === 'preview' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => onSelectTab('preview')}
          >
            Preview
          </button>
          <button
            ref={helpTabRef}
            id={helpTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'help'}
            tabIndex={activeTab === 'help' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => onSelectTab('help')}
          >
            Contextual help
          </button>
          <button
            ref={configuredTabRef}
            id={configuredTabId}
            type="button"
            role="tab"
            aria-selected={activeTab === 'configured'}
            tabIndex={activeTab === 'configured' ? 0 : -1}
            className="settings-right-rail-tab"
            onClick={() => onSelectTab('configured')}
          >
            <span>Configured</span>
            <span className="settings-right-rail-count">{configuredCount}</span>
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded={true}
          panelName="scenario companion panel"
          controls={railId}
          onToggle={onToggleOpen}
        />
      </div>

      <section
        role="tabpanel"
        aria-labelledby={previewTabId}
        hidden={activeTab !== 'preview'}
      >
        {activeTab === 'preview' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-preview-panel">
            {showModelPreview && previewNode ? (
              <div className="scenario-builder-preview">
                {previewNode}
              </div>
            ) : (
              <EmptyState
                title={sourcePending ? 'Apply a workload source to preview' : 'Preview waiting on scripts and load shape'}
                hint={sourcePending
                  ? sourceMode === 'existing'
                    ? 'Select a scenario to copy so its load curve and run settings can be previewed here.'
                    : 'Previous load settings stay active until you apply a replacement workload source.'
                  : 'Choose at least one script in Start and pick a load shape in Model & shape to plot the demand curve.'}
              />
            )}
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={helpTabId}
        hidden={activeTab !== 'help'}
      >
        {activeTab === 'help' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-help-panel">
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">{helpTopic.eyebrow}</h3>
                  <strong>{helpTopic.title}</strong>
                </div>
              </div>
              <p className="scenario-rail-copy">{helpTopic.summary}</p>
              <ul className="scenario-rail-points">
                {helpTopic.points.map(point => (
                  <li key={point}>{point}</li>
                ))}
              </ul>
              <a className="scenario-rail-doc-link" href={helpTopic.docsHash}>
                {helpTopic.docsLabel}
              </a>
            </div>
          </div>
        )}
      </section>

      <section
        role="tabpanel"
        aria-labelledby={configuredTabId}
        hidden={activeTab !== 'configured'}
      >
        {activeTab === 'configured' && (
          <div className="settings-right-rail-panel-body" data-testid="scenario-rail-configured-panel">
            <div className="settings-companion-card">
              <div className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Scenario summary</h3>
                  <strong>{configuredCount} configured section{configuredCount === 1 ? '' : 's'}</strong>
                </div>
                {attentionCount > 0 && (
                  <span className="settings-companion-chip unsaved">{attentionCount} to check</span>
                )}
              </div>
              <ul className="scenario-rail-configured-list">
                {configuredItems.map(item => (
                  <li key={item.id} className="scenario-rail-configured-item">
                    <div className="scenario-rail-configured-meta">
                      <span className="scenario-rail-configured-label">{item.label}</span>
                      <span className={`settings-companion-chip ${item.status === 'attention' ? 'unsaved' : item.status === 'configured' ? 'changed' : ''}`}>
                        {tabStatusLabel(item.status)}
                      </span>
                    </div>
                    <p className="scenario-rail-configured-value">{item.value}</p>
                    <button
                      type="button"
                      className="link-button scenario-rail-jump"
                      onClick={() => onJumpToStep(item.step, item.runSection)}
                    >
                      {item.jumpLabel}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        )}
      </section>
    </aside>
  )
}
