import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'

import {
  ADVANCED_RUN_DETAILS_TABS,
  type AdvancedRunDetailsTabID,
  isArchiveTestWorkspaceTab,
  normalizeAdvancedRunDetailsTab,
  type TestWorkspaceTabID,
} from '../appRouting'
import { topbarRunStatusLabel } from '../appTopbar'
import { ProjectContext } from '../hooks/projectContext'
import { useTopbarContribution, type TopbarContribution, type TopbarMetaTone } from '../hooks/TopbarContributionProvider'
import { useOptionalApi } from '../hooks/useApi'
import type { MetricsHistoryPoint } from '../types'
import { downloadBlob } from '../utils/fileUtils'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { getCommandCenterDefaultHelpTopic } from './commandCenterHelpCatalog'
import ErrorDiagnostic from './ErrorDiagnostic'
import ExecutionPlanRunLink from './ExecutionPlanRunLink'
import ObjectHistory from './ObjectHistory'
import { OrchestrationReturn } from './OrchestrationReturn'
import RunAnnotations from './RunAnnotations'
import RunSetupControllersTab from './RunSetupControllersTab'
import RunSetupDataSourcesTab from './RunSetupDataSourcesTab'
import RunSetupInputsTab from './RunSetupInputsTab'
import RunSetupScenarioTab from './RunSetupScenarioTab'
import RunSetupScriptsTab from './RunSetupScriptsTab'
import TestNotesDialog from './TestNotesDialog'
import { useExecutionScenarioPreviewModel } from './useExecutionScenarioPreviewModel'
import { useExecutionTestManifest } from './useExecutionTestManifest'
import { useExecutionTestPolling } from './useExecutionTestPolling'
import { useRunSetupConnectivity } from './useRunSetupConnectivity'
import TabList from './ux/TabList'
import WorkspaceCompanionRail from './ux/WorkspaceCompanionRail'
import { useWorkspaceCompanionRailState } from './ux/workspaceCompanionRailState'
import './TestExecution.css'
import './RunSetupDetails.css'

const GROUP_COLORS = [
  'var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)',
  'var(--chart-4)', 'var(--chart-5)', 'var(--chart-6)',
]

const ADVANCED_TAB_LABELS: Record<AdvancedRunDetailsTabID, string> = {
  scenario: 'Scenario & schedule',
  scripts: 'Groups & scripts',
  inputs: 'Data & inputs',
  infrastructure: 'Controllers & generators',
  datasources: 'External data sources',
}

interface Props {
  canManageTests?: boolean
  runReportEnabled?: boolean
  testId: string
  currentHash?: string
  history: MetricsHistoryPoint[]
  initialWorkspaceTabId?: string
  fromCommandCenter?: boolean
  focusTarget?: 'live-tables' | null
  onFocusTargetHandled?: () => void
  onBack: () => void
  onEditScript: (scriptId: string, projectId?: string, returnTo?: string) => void
  onOpenScenario?: (scenarioId: string, projectId?: string) => void
  onWorkspaceTabChange?: (tabId: TestWorkspaceTabID | undefined, options: { replace: boolean }) => void
  onSelectTest: (testId: string) => void
  onOpenCommandCenter?: (testId: string) => void
}

export default function TestExecution({
  canManageTests = false,
  runReportEnabled = true,
  testId,
  currentHash,
  initialWorkspaceTabId,
  fromCommandCenter = false,
  focusTarget = null,
  onFocusTargetHandled,
  onBack,
  onEditScript,
  onOpenScenario,
  onWorkspaceTabChange,
  onOpenCommandCenter,
}: Props) {
  const api = useOptionalApi()
  const projectContext = useContext(ProjectContext)
  const { test, error } = useExecutionTestPolling(testId)
  const [showTestNotes, setShowTestNotes] = useState(false)
  const [focusLiveTablesPending, setFocusLiveTablesPending] = useState(false)
  const [archiveDownloadBusy, setArchiveDownloadBusy] = useState(false)
  const [archiveDownloadError, setArchiveDownloadError] = useState('')
  const railState = useWorkspaceCompanionRailState('apexload.testExecution')
  const [activeTab, setActiveTab] = useState<AdvancedRunDetailsTabID>(() =>
    normalizeAdvancedRunDetailsTab(initialWorkspaceTabId),
  )

  useEffect(() => {
    setActiveTab(normalizeAdvancedRunDetailsTab(initialWorkspaceTabId))
  }, [initialWorkspaceTabId, testId])

  useEffect(() => {
    setFocusLiveTablesPending(false)
    setArchiveDownloadError('')
  }, [testId])

  useEffect(() => {
    if (focusTarget !== 'live-tables' || !test) return
    setActiveTab('inputs')
    setFocusLiveTablesPending(true)
    onWorkspaceTabChange?.('inputs', { replace: true })
    onFocusTargetHandled?.()
  }, [focusTarget, onFocusTargetHandled, onWorkspaceTabChange, test])

  const handleSelectTab = useCallback((nextTab: AdvancedRunDetailsTabID) => {
    setFocusLiveTablesPending(false)
    setActiveTab(nextTab)
    onWorkspaceTabChange?.(nextTab, { replace: false })
  }, [onWorkspaceTabChange])

  const {
    manifest,
    manifestError,
    manifestLoading,
    reloadManifest,
  } = useExecutionTestManifest(test)

  const {
    scenarioSnapshot,
    queuedScenarioRows,
    queuedScenarioPreview,
    snapshotSource,
    snapshotLoading,
    snapshotError,
  } = useExecutionScenarioPreviewModel(
    test,
    manifest,
    manifestLoading,
    manifestError,
    api?.getScript,
    api?.getTestGroupRuntimeSettings,
    { includeAllStatuses: true },
  )

  const connectivity = useRunSetupConnectivity(test, manifest)

  const clientRenderEvidenceOptIn = Boolean(
    projectContext?.projects.find(project => project.id === test?.project_id)?.settings?.telemetry?.client_render_evidence,
  )

  const navigationHandlersRef = useRef({
    onBack: onOpenCommandCenter && fromCommandCenter ? () => onOpenCommandCenter(testId) : onBack,
  })
  navigationHandlersRef.current = {
    onBack: onOpenCommandCenter && fromCommandCenter ? () => onOpenCommandCenter(testId) : onBack,
  }

  const groupCount = test?.groups?.length ?? 0
  const isMultiGroup = groupCount > 1
  const statusTone: TopbarMetaTone = test
    ? (test.status === 'FAILED' || test.status === 'ABORTED' || test.status === 'STOPPING'
      ? 'danger'
      : test.status === 'RUNNING'
        ? 'info'
        : test.status === 'COMPLETE'
          ? 'success'
          : test.status === 'PAUSED'
            ? 'warning'
            : 'default')
    : 'default'

  const testTopbarContribution = useMemo<TopbarContribution | null>(() => (test ? {
    id: 'execution',
    title: test.name,
    documentTitle: `${test.name} · Advanced run details · APEX Load`,
    meta: [
      { id: 'ref-key', label: test.ref_key || test.id, tone: 'default' },
      { id: 'status', label: topbarRunStatusLabel(test.status) || test.status, tone: statusTone },
      { id: 'mode', label: test.scenario_mode === 'goal_oriented' ? 'Goal-oriented' : (isMultiGroup ? 'Multi-group' : 'Standard'), tone: 'default' },
      ...(groupCount > 0 ? [{ id: 'groups', label: `${groupCount} ${groupCount === 1 ? 'group' : 'groups'}`, tone: 'default' as const }] : []),
      { id: 'vusers', label: `${test.total_vusers} planned VUsers`, tone: 'default' },
      { id: 'duration', label: test.termination_mode === 'iterations' ? 'Iterations' : (test.duration || 'No duration'), tone: 'default' },
      { id: 'setup-scope', label: 'Setup & connectivity view', tone: 'default' },
    ],
    secondaryActions: [
      ...(fromCommandCenter && onOpenCommandCenter ? [{
        id: 'back',
        label: 'Back to Command Center',
        compactLabel: 'Back to Command Center',
        tone: 'secondary' as const,
        onClick: () => navigationHandlersRef.current.onBack(),
      }] : [
        {
          id: 'back',
          label: 'Back',
          compactLabel: 'Back',
          tone: 'secondary' as const,
          onClick: () => onBack(),
        },
        ...(onOpenCommandCenter ? [{
          id: 'open-command-center',
          label: 'Open Command Center',
          compactLabel: 'Command Center',
          tone: 'secondary' as const,
          onClick: () => onOpenCommandCenter(test.id),
        }] : []),
      ]),
      {
        id: 'test-notes',
        label: 'Run notes',
        compactLabel: 'Notes',
        tone: 'secondary',
        onClick: () => setShowTestNotes(true),
      },
    ],
    primaryActions: [],
  } : null), [fromCommandCenter, groupCount, isMultiGroup, onBack, onOpenCommandCenter, statusTone, test])

  useTopbarContribution(testTopbarContribution)

  if (error) {
    return (
      <div className="execution">
        <OrchestrationReturn testId={testId} />
        <ObjectHistory key={testId} projectId={test?.project_id} resourceType="test" resourceId={testId} activity={test?.activity} />
        <div className="advanced-section-actions">
          {fromCommandCenter && onOpenCommandCenter ? (
            <button type="button" className="btn btn-secondary" onClick={() => onOpenCommandCenter(testId)}>Back to Command Center</button>
          ) : (
            <>
              <button type="button" className="btn btn-secondary" onClick={() => onBack()}>Back</button>
              {onOpenCommandCenter && (
                <button type="button" className="btn btn-secondary" onClick={() => onOpenCommandCenter(testId)}>Open Command Center</button>
              )}
            </>
          )}
        </div>
        <ErrorDiagnostic error={error} fallback="Unable to load test setup details" className="execution-error-diagnostic" />
      </div>
    )
  }

  if (!test) {
    return (
      <div className="execution">
        <OrchestrationReturn testId={testId} />
        <p className="loading">Loading…</p>
      </div>
    )
  }

  return (
    <div className="execution">
      <OrchestrationReturn testId={testId} />
      <ExecutionPlanRunLink link={test.execution_plan} projectId={test.project_id} />

      {showTestNotes && (
        <TestNotesDialog
          testId={testId}
          testName={test.name ?? testId}
          onClose={() => setShowTestNotes(false)}
        />
      )}

      {test.evacuation_quarantine && (
        <section className="execution-archive-retry" aria-label="Evacuation quarantine status" role="status">
          <div>
            <strong>{test.evacuation_quarantine.retries_exhausted ? 'Load generator quarantine requires administrator intervention' : 'Run held in stopping quarantine awaiting load generator fence proof'}</strong>
            <p>{test.evacuation_quarantine.original_cause || test.error || 'Load generator stop proof is still pending.'}</p>
            <p>
              Quarantined load generators: {test.evacuation_quarantine.quarantined_owners?.length ? test.evacuation_quarantine.quarantined_owners.join(', ') : 'Unresolved participant set'}
              {' · '}
              Cleanup retries: {test.evacuation_quarantine.retry_count} / {test.evacuation_quarantine.max_retries}
              {test.evacuation_quarantine.next_retry_at && Number.isFinite(new Date(test.evacuation_quarantine.next_retry_at).getTime())
                ? ` · Next retry at ${new Date(test.evacuation_quarantine.next_retry_at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', second: '2-digit' })}`
                : ''}
              {test.evacuation_quarantine.required_intervention_action ? ` · Intervention: ${test.evacuation_quarantine.required_intervention_action}` : ''}
            </p>
          </div>
        </section>
      )}

      <div className={`workspace-companion-layout${railState.collapsed ? ' right-rail-collapsed' : ''}`}>
        <div className="workspace-companion-main">
          <div className="run-setup-workspace-header">
            <div>
              <h2>Scenario setup &amp; connectivity</h2>
              <p>Complete static inventory of scenario schedule, scripts, data bindings, controllers, load generators, and external data sources. Live telemetry stays in Command Center.</p>
            </div>
            {onOpenCommandCenter && (
              <a
                className="btn btn-secondary btn-sm"
                href={preserveWorkspaceScopeHref(`#/command-center/${encodeURIComponent(test.id)}`, currentHash || '')}
                onClick={event => {
                  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                  event.preventDefault()
                  onOpenCommandCenter(test.id)
                }}
              >
                Open Command Center
              </a>
            )}
          </div>

          {isArchiveTestWorkspaceTab(initialWorkspaceTabId) && (
            <section className="run-setup-card" aria-label="Archived run results">
              <header className="run-setup-card-header">
                <div>
                  <h3>Archived run results</h3>
                  <p>
                    {runReportEnabled
                      ? 'Advanced run details displays scenario setup and connectivity only. Full performance analysis and archive exploration now live in the Run Report.'
                      : 'Run reports are disabled in this browser profile, and Advanced run details displays scenario setup and connectivity only.'}
                  </p>
                </div>
                <div className="run-setup-card-actions">
                  {runReportEnabled && (
                    <a
                      className="btn btn-primary btn-sm"
                      href={preserveWorkspaceScopeHref(`#/report/${encodeURIComponent(test.id)}`, currentHash || '')}
                    >
                      Open Run Report
                    </a>
                  )}
                  {test.archive && api?.downloadTestArchive && (
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      disabled={archiveDownloadBusy}
                      onClick={() => {
                        setArchiveDownloadBusy(true)
                        setArchiveDownloadError('')
                        void api.downloadTestArchive(test.id)
                          .then(blob => downloadBlob(blob, `apexload-archive-${test.ref_key || test.id}.zip`))
                          .catch((cause: unknown) => {
                            const detail = cause instanceof Error && cause.message ? `: ${cause.message}` : ''
                            setArchiveDownloadError(`Unable to download run archive${detail}`)
                          })
                          .finally(() => setArchiveDownloadBusy(false))
                      }}
                    >
                      {archiveDownloadBusy ? 'Downloading archive…' : 'Download run archive'}
                    </button>
                  )}
                  <a
                    className="btn btn-secondary btn-sm"
                    href={preserveWorkspaceScopeHref('#/results', currentHash || '')}
                  >
                    Browse results
                  </a>
                </div>
              </header>
              {archiveDownloadError && <p className="advanced-inline-warning" role="alert">{archiveDownloadError}</p>}
            </section>
          )}

          <TabList className="run-setup-tablist" aria-label="Advanced run details sections">
            {ADVANCED_RUN_DETAILS_TABS.map(tabId => {
              const selected = activeTab === tabId
              return (
                <button
                  key={tabId}
                  id={`advanced-run-details-tab-${tabId}`}
                  type="button"
                  role="tab"
                  className="run-setup-tab"
                  aria-selected={selected}
                  aria-controls={`advanced-run-details-panel-${tabId}`}
                  tabIndex={selected ? 0 : -1}
                  onClick={() => handleSelectTab(tabId)}
                >
                  {ADVANCED_TAB_LABELS[tabId]}
                </button>
              )
            })}
          </TabList>

          <div
            role="tabpanel"
            id={`advanced-run-details-panel-${activeTab}`}
            aria-labelledby={`advanced-run-details-tab-${activeTab}`}
          >
            {activeTab === 'scenario' && (
              <RunSetupScenarioTab
                test={test}
                scenarioSnapshot={scenarioSnapshot}
                manifest={manifest}
                manifestError={manifestError}
                manifestLoading={manifestLoading}
                onReloadManifest={reloadManifest}
                canManageTests={canManageTests}
                queuedScenarioPreview={queuedScenarioPreview}
                snapshotSource={snapshotSource}
                groupColors={GROUP_COLORS}
                currentHash={currentHash}
                onOpenScenario={onOpenScenario}
              />
            )}
            {activeTab === 'scripts' && (
              <RunSetupScriptsTab
                test={test}
                manifest={manifest}
                queuedScenarioRows={queuedScenarioRows}
                snapshotLoading={snapshotLoading}
                snapshotError={snapshotError}
                currentHash={currentHash}
                onEditScript={onEditScript}
              />
            )}
            {activeTab === 'inputs' && (
              <RunSetupInputsTab
                test={test}
                manifest={manifest}
                canManageTests={canManageTests}
                currentHash={currentHash}
                focusLiveTables={focusLiveTablesPending}
                onFocusLiveTablesHandled={() => setFocusLiveTablesPending(false)}
                onOpenCommandCenter={onOpenCommandCenter}
              />
            )}
            {activeTab === 'infrastructure' && (
              <RunSetupControllersTab
                test={test}
                manifest={manifest}
                manifestError={manifestError}
                manifestLoading={manifestLoading}
                connectivity={connectivity.data}
                connectivityLoading={connectivity.loading}
                connectivityError={[
                  connectivity.errors.controllers && `Controllers: ${connectivity.errors.controllers}`,
                  connectivity.errors.fleetPools && `Fleet pools: ${connectivity.errors.fleetPools}`,
                  connectivity.errors.clusters && `Clusters: ${connectivity.errors.clusters}`,
                  connectivity.errors.systemInventory && `Generator inventory: ${connectivity.errors.systemInventory}`,
                ].filter(Boolean).join(' · ') || undefined}
                onReloadConnectivity={connectivity.reload}
              />
            )}
            {activeTab === 'datasources' && (
              <RunSetupDataSourcesTab
                test={test}
                manifest={manifest}
                connectivity={connectivity.data}
                connectivityLoading={connectivity.loading}
                connectivityErrors={connectivity.errors}
                onReloadConnectivity={connectivity.reload}
                clientRenderEvidenceOptIn={clientRenderEvidenceOptIn}
                currentHash={currentHash}
              />
            )}
          </div>

          <RunAnnotations key={`annotations-${testId}`} testId={testId} startedAt={test.started_at} canEdit={canManageTests} />
        </div>

        <WorkspaceCompanionRail
          storagePrefix="apexload.testExecution"
          ariaLabel="Run setup summary and help"
          collapsed={railState.collapsed}
          onToggleCollapsed={railState.toggleCollapsed}
          detailsFocusTrigger={railState.detailsFocusTrigger}
          helpFocusTrigger={railState.helpFocusTrigger}
          currentHash={currentHash}
          defaultHelpTopic={getCommandCenterDefaultHelpTopic({
            variant: 'ops',
            activeTableTab: activeTab === 'infrastructure' ? 'infrastructure' : 'groups',
            targetMode: 'vusers',
          })}
          detailsSlot={
            <div className="settings-companion-card">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Run summary</h3>
              </div>
              <dl className="settings-help-kv">
                <div><dt>Run</dt><dd>{test.name}</dd></div>
                <div><dt>Reference</dt><dd><code>{test.ref_key || test.id}</code></dd></div>
                <div><dt>Status</dt><dd>{topbarRunStatusLabel(test.status) || test.status}</dd></div>
                <div><dt>Planned VUsers</dt><dd>{test.total_vusers}</dd></div>
                <div><dt>Configured duration</dt><dd>{test.duration || '—'}</dd></div>
              </dl>
              <div className="workspace-details-actions">
                {onOpenCommandCenter && (
                  <a
                    className="btn btn-sm btn-primary"
                    href={preserveWorkspaceScopeHref(`#/command-center/${encodeURIComponent(test.id)}`, currentHash || '')}
                    onClick={event => {
                      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return
                      event.preventDefault()
                      onOpenCommandCenter(test.id)
                    }}
                  >
                    Open Command Center
                  </a>
                )}
                {test.scenario_id && (
                  <a
                    className="btn btn-sm btn-secondary"
                    href={preserveWorkspaceScopeHref(`#/tests?view=inspect&scenarioId=${encodeURIComponent(test.scenario_id)}`, currentHash || '')}
                  >
                    Inspect scenario
                  </a>
                )}
              </div>
            </div>
          }
        />
      </div>
    </div>
  )
}
