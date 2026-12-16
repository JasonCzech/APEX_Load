import { lazy, Suspense, useEffect, useMemo, useState } from 'react'

import { useOptionalApi } from '../hooks/useApi'
import type { DashboardDefinition } from '../hooks/api/useDashboardDefinitionsApi'
import type { LiveMetrics, MetricsHistoryPoint, TestSummary } from '../types'
import type { ResolvedMetricSLA } from '../types/metricSla'
import GRPCDiagnosticsPanel from './GRPCDiagnosticsPanel'
import JavaHTTPDiagnostics from './JavaHTTPDiagnostics'
import LazyLoadBoundary from './LazyLoadBoundary'
import MessagingDiagnostics from './MessagingDiagnostics'
import MessagingProgressDiagnostics from './MessagingProgressDiagnostics'
import { NativePanelAuthoring, NativeProjectPanels } from './NativeAnalyticsPanel'
import TestExecutionStatusPanels from './TestExecutionStatusPanels'
import TransactionResponseTimeSLATable from './TransactionResponseTimeSLATable'
import WebSocketDiagnosticsPanel from './WebSocketDiagnosticsPanel'
import { buildExecutionStatusModel, describeGoalController } from './testExecutionStatusModel'
import LoadingState from './ux/LoadingState'

const TestExecutionConnectionHealth = lazy(() => import('./TestExecutionConnectionHealth'))
const RunMonitorTimeline = lazy(() => import('./RunMonitorTimeline').then(module => ({ default: module.RunMonitorTimeline })))

const GROUP_COLORS = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--chart-6)',
]

interface CommandCenterLiveDiagnosticsProps {
  testId?: string
  test: TestSummary
  projectId?: string
  metrics?: LiveMetrics
  history: MetricsHistoryPoint[]
  runFinished: boolean
  canManageTests: boolean
  judgedMetricSlas: ResolvedMetricSLA[]
}

export default function CommandCenterLiveDiagnostics({
  testId,
  test,
  projectId,
  metrics,
  history,
  runFinished,
  canManageTests,
  judgedMetricSlas,
}: CommandCenterLiveDiagnosticsProps) {
  const api = useOptionalApi()
  const [projectDashboardDefinitions, setProjectDashboardDefinitions] = useState<DashboardDefinition[]>([])
  const resolvedProjectId = projectId || test.project_id
  const resolvedTestId = testId || test.id

  useEffect(() => {
    if (!resolvedProjectId || !api) {
      setProjectDashboardDefinitions([])
      return
    }
    let cancelled = false
    void api.listDashboardDefinitions(resolvedProjectId).then(response => {
      if (!cancelled) setProjectDashboardDefinitions(Array.isArray(response?.dashboards) ? response.dashboards : [])
    }).catch(() => {
      if (!cancelled) setProjectDashboardDefinitions([])
    })
    return () => { cancelled = true }
  }, [api, resolvedProjectId])

  const effectiveMetrics = metrics ?? test.live_metrics
  const {
    goalStatus,
    transactions,
    groupMetrics,
    isMultiGroup,
    isGoalOriented,
  } = useMemo(() => buildExecutionStatusModel({
    ...test,
    live_metrics: effectiveMetrics,
  }), [effectiveMetrics, test])

  const livePolicySegments = effectiveMetrics?.telemetry?.policy_segments ?? test.telemetry_policy_segments
  const liveStageBudgets = effectiveMetrics?.telemetry?.stage_budgets
  const liveConditionLabels = effectiveMetrics?.telemetry?.interval_condition_labels
  const hasLiveTelemetrySegmentSummary = (Array.isArray(livePolicySegments) && livePolicySegments.length >= 2)
    || Boolean(liveStageBudgets?.length)
    || Boolean(liveConditionLabels?.length)

  return (
    <div className="command-live-diagnostics">
      <LazyLoadBoundary title="Connection health could not be loaded.">
        <Suspense fallback={<LoadingState what="connection health" inline />}>
          <TestExecutionConnectionHealth metrics={effectiveMetrics} runFinished={runFinished} />
        </Suspense>
      </LazyLoadBoundary>

      <TestExecutionStatusPanels
        isGoalOriented={isGoalOriented}
        goalDescription={describeGoalController(goalStatus)}
        goalStatus={goalStatus}
        test={test}
        metrics={effectiveMetrics}
        isMultiGroup={isMultiGroup}
        groupMetrics={groupMetrics}
        groupColors={GROUP_COLORS}
        canChangeTelemetryPolicy={canManageTests}
      />

      <TransactionResponseTimeSLATable rows={effectiveMetrics?.transaction_response_time_sla ?? []} />

      {hasLiveTelemetrySegmentSummary && (
        <div className="goal-status-card" data-testid="live-telemetry-segment-view" aria-label="Telemetry segment conditions">
          <div className="goal-status-header">
            <div>
              <h3 className="goal-status-title">Telemetry segment conditions</h3>
              <p className="goal-status-subtitle">Active in-run policy segments, current stage budgets, and interval condition labels.</p>
            </div>
          </div>
          <div className="goal-status-grid">
            {Array.isArray(livePolicySegments) && livePolicySegments.length > 0 && (
              <div className="goal-status-metric" data-testid="live-telemetry-policy-segments">
                <span className="goal-status-label">Active policy segments</span>
                <span className="goal-status-value">
                  {livePolicySegments
                    .map(seg => `Segment ${seg.sequence} (${seg.policy_id || seg.policy?.policy_id || seg.source})`)
                    .join(' · ')}
                </span>
              </div>
            )}
            {Array.isArray(liveStageBudgets) && liveStageBudgets.length > 0 && (
              <div className="goal-status-metric" data-testid="live-telemetry-stage-budgets">
                <span className="goal-status-label">Current stage budgets</span>
                <span className="goal-status-value">
                  {liveStageBudgets
                    .map(budget => `${budget.stage}: ${budget.enabled ? `<= ${budget.limit_ms} ms` : 'disabled'}`)
                    .join(' · ')}
                </span>
              </div>
            )}
            {Array.isArray(liveConditionLabels) && liveConditionLabels.length > 0 && (
              <div className="goal-status-metric" data-testid="live-telemetry-condition-labels">
                <span className="goal-status-label">Interval condition labels</span>
                <span className="goal-status-value">
                  {liveConditionLabels.map(label => (
                    <span key={label} data-condition-label={label} style={{ marginRight: 6 }}>
                      {label}
                    </span>
                  ))}
                </span>
              </div>
            )}
          </div>
        </div>
      )}

      <GRPCDiagnosticsPanel transactions={transactions} />
      <WebSocketDiagnosticsPanel transactions={transactions} />

      <LazyLoadBoundary title="Run monitor evidence could not be loaded.">
        <Suspense fallback={<LoadingState what="run monitor evidence" inline />}>
          <RunMonitorTimeline
            key={`monitor-${resolvedTestId}`}
            projectId={resolvedProjectId}
            testId={resolvedTestId}
            history={history}
            metricSlas={judgedMetricSlas}
          />
        </Suspense>
      </LazyLoadBoundary>

      <JavaHTTPDiagnostics evidence={effectiveMetrics?.java_http} archived={false} />
      <MessagingProgressDiagnostics snapshot={effectiveMetrics?.messaging_progress} />
      <MessagingDiagnostics
        series={Object.entries(effectiveMetrics?.messaging || {}).map(([name, messaging]) => ({ name, messaging }))}
      />

      {resolvedTestId && projectDashboardDefinitions.length > 0 && (
        <NativeProjectPanels
          testId={resolvedTestId}
          key={`project-panels-${resolvedTestId}`}
          definitions={projectDashboardDefinitions}
          history={history}
        />
      )}

      {canManageTests && api && resolvedProjectId && resolvedTestId && (
        <NativePanelAuthoring
          runId={resolvedTestId}
          properties={Object.keys(effectiveMetrics?.properties || {}).sort()}
          key={`panels-${resolvedTestId}`}
          onSave={async definition => {
            const created = await api.createDashboardDefinition({
              ...definition,
              project_id: resolvedProjectId,
              visibility: 'project',
            })
            setProjectDashboardDefinitions(current => [...current, created])
          }}
        />
      )}
    </div>
  )
}
