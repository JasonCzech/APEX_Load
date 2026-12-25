import TelemetryPolicy from './TelemetryPolicy'
import { TelemetryPolicySegmentList } from './TelemetryPolicySegments'
import RunInputsSummary, { type RunInputsSnapshot } from './RunInputsSummary'
import LiveTableReportSummary from './LiveTableReportSummary'
import { rcaErrorPatternAnchor } from './rca/rcaModel'
import ElasticArchiveEvidence from './ElasticArchiveEvidence'
import MetricSlaScoreboard from './runReport/MetricSlaScoreboard'
import { metricSlaResultsForReport, normalizeMetricSlaStatus } from './metricSlaModel'
import PrometheusArchiveEvidence from './PrometheusArchiveEvidence'
import MonitorArchiveEvidence from './MonitorArchiveEvidence'
import BrowserResourceEvidence from './BrowserResourceEvidence'
import ArchiveResourceInspectorDisclosure from './ArchiveResourceInspectorDisclosure'
import AuraActionRollupTable from './AuraActionRollupTable'
import BrowserVersionSkewTable from './BrowserVersionSkewTable'
import DeviceSessionsTable from './DeviceSessionsTable'
import BrowserEvidenceWithheldTable from './BrowserEvidenceWithheldTable'
import BrowserIterationTable from './BrowserIterationTable'
import './RunReportDisclosures.css'
import SalesforceEPTTable from './SalesforceEPTTable'
import AuraParityTable from './AuraParityTable'
import BrowserDocumentEvidencePanel from './BrowserDocumentEvidencePanel'
import { grpcDiagnosticLines } from '../utils/grpcDiagnostics'
import { websocketDiagnosticLines } from '../utils/websocketDiagnostics'
import ResourceSnapshotList from './ResourceSnapshotList'
import TabList from './ux/TabList'
import CaptureArchiveSummary from './CaptureArchiveSummary'
import { handleTabKey } from './tabKeyboard'
import './TestExecution.css'
import { Fragment, useCallback, useMemo, useState } from 'react'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'

import { BrowserDeviceLiveMetrics, BrowserEngineLiveMetrics, BrowserLiveMetrics, BrowserPlatformLiveMetrics, MetricsHistoryPoint, RunArchiveAnalysisEdge, RunArchiveAnalysisNode, RunArchiveAnalysisResponse, RunArchiveAnalysisStats, RunArchiveActionStats, RunArchiveErrorPattern, RunArchiveReport, RunArchiveSOAPFaultTimelineBucket, RunArchiveSOAPPayloadTimelineBucket, RunArchiveTransactionDrilldown, TestRunManifest, TestSummary, TransactionEvent } from '../types'
import BrowserBreakdownChart from './BrowserBreakdownChart'
import BrowserUXAssessment from './BrowserUXAssessment'
import { SortIndicator as ArchiveSortIndicator } from './SortIndicator'
import LoadImpactHeatmap, { type LoadImpactCellInspection } from './LoadImpactHeatmap'
import {
  BrowserBreakdown,
  buildBrowserBreakdownData,
  buildArchiveBrowserBreakdownSeries,
  finiteBrowserMetric,
  browserMetricRecord,
  formatBrowserSampleCount,
  formatBrowserEngineLabel,
  formatDevicePlatformLabel,
  getBrowserBreakdownChartCopy,
  getBrowserBreakdownSegmentLabel,
  getBrowserBreakdownTitle,
} from './browserBreakdownModel'
import SnapshotBodyPreview from './SnapshotBodyPreview'
import SnapshotFullDialog from './SnapshotFullDialog'
import SnapshotTextPreview from './SnapshotTextPreview'
import DesktopApiResourceLink from './DesktopApiResourceLink'
import { extractSOAPFaultSummaryFromBody, formatSOAPFaultSummary } from './soapFaultUtils'
import {
  formatSnapshotRequestLineAndHeaders,
  formatSnapshotRequestSection,
  formatSnapshotResponseStatusAndHeaders,
  formatSnapshotResponseSection,
} from '../utils/snapshotFormatUtils'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import { formatBrowserRuntimeSummary } from './browserRuntimeSummary'
import { runtimeBrowserSettings } from './runtimeSettingsModel'
import { EffectiveRuntimeSettingsView } from './runtime-settings/EffectiveRuntimeSettingsView'
import { RUN_DEFAULT_LABEL } from './runtime-settings/runtimeValueProvenance'
import { effectiveRuntimeGroupSources, withManifestScriptConfigs } from './runtime-settings/effectiveRuntimeSources'
import { formatTimeCompact } from '../utils/timeUtils'
import {
  DEFAULT_ARCHIVE_TRANSACTION_FILTERS,
  type ArchiveTransactionFilterField,
  type ArchiveTransactionFilters,
  type ArchiveTransactionSort,
  type ArchiveTransactionSortKey,
} from './useExecutionArchiveModel'
import { formatFixed, formatPercentValue } from '../utils/numberFormat'
import { MISSING_VALUE } from './runReport/reportPresentation'
import { formatMsValue } from './runReport/runReportModel'
import { formatDateTime } from '../utils/dateTime'
import { hasNoResponseTime } from '../utils/responseTime'
import PercentileQualityMark from './PercentileQualityMark'

type ArchiveView =
  | 'all'
  | 'report'
  | 'report-overview'
  | 'report-completeness'
  | 'report-metadata'
  | 'report-error-patterns'
  | 'report-browser-summary'
  | 'report-browser-resources'
  | 'report-assets'
  | 'report-profiles'
  | 'report-summary-timeline'
  | 'report-analysis'
  | 'report-monitor-evidence'
  | 'report-soap-faults'
  | 'load-impact'
  | 'action-summary'
  | 'transactions'

interface Props {
  // errorPatternHypotheses names the root-cause hypotheses an error pattern
  // overlaps; onOpenHypothesis opens one.
  errorPatternHypotheses?: (pattern: RunArchiveErrorPattern) => { id: string; rank: number; title: string }[]
  onOpenHypothesis?: (id: string) => void
  archivePopulation?: 'action' | 'transaction' | 'unknown'
  hideReportExports?: boolean
  deduplicateExecutionMetadata?: boolean
  /** Omit outer card chrome and duplicate section titles when embedded inside a RunReport disclosure or section. */
  embedded?: boolean
  /** Omit the redundant primary action/transaction table when Performance already renders it above. */
  omitPrimaryActionTable?: boolean
  /** Leave the SOAP fault breakdowns out of the action summary (the run report shows them under Errors). */
  omitSoapFaults?: boolean
  /** Leave the SOAP payload trend table out of the action summary (the run report draws it as a chart). */
  omitSoapPayloadTrend?: boolean
  /** Leave the monitor evidence out of the metadata view (the run report shows it under Infrastructure). */
  omitMonitorEvidence?: boolean
  /** Optional bundle download callback included inside raw evidence exports. */
  onDownloadBundle?: () => void
  view?: ArchiveView
  hasArchive: boolean
  test: TestSummary
  archiveError: string
  archiveLoading: boolean
  archiveReport: RunArchiveReport | null
  /** The run manifest's inputs snapshot, from the host that loaded the manifest. */
  runInputs?: RunInputsSnapshot | null
  /**
   * The run's manifest, for the script layer it recorded per group (the script's own config
   * before overrides). Used only when it is this archive's run.
   */
  manifest?: TestRunManifest | null
  archiveAnalysis?: RunArchiveAnalysisResponse | null
  archiveAnalysisLoading?: boolean
  archiveAnalysisError?: string
  loadImpactData?: MetricsHistoryPoint[]
  loadImpactLoading?: boolean
  loadImpactError?: string
  /** Told which heatmap box is selected (null when none), for views that react to it. */
  onLoadImpactCellInspect?: (detail: LoadImpactCellInspection | null) => void
  onDownloadBrowserDiagnostics: () => void
  onDownloadArchiveArtifact: (artifactName: string) => void
  archiveActionEntries: Array<[string, RunArchiveActionStats]>
  archiveSOAPOperationEntries: Array<[string, RunArchiveActionStats]>
  selectedArchiveAction: string
  onSelectedArchiveActionChange: (value: string) => void
  selectedArchiveSOAPOperation: string
  onSelectedArchiveSOAPOperationChange: (value: string) => void
  archiveGroups: string[]
  selectedArchiveGroup: string
  onSelectedArchiveGroupChange: (value: string) => void
  archiveErrorsOnly: boolean
  onArchiveErrorsOnlyChange: (value: boolean) => void
  archiveTransactionSort?: ArchiveTransactionSort
  onArchiveTransactionSortChange?: (key: ArchiveTransactionSortKey) => void
  archiveTransactionFilters?: ArchiveTransactionFilters
  archiveTransactionFiltersActive?: boolean
  onArchiveTransactionFilterChange?: (field: ArchiveTransactionFilterField, value: string) => void
  onArchiveTransactionFiltersReset?: () => void
  archiveTransactionsLoading: boolean
  archiveTransactionsTotal: number
  hasMoreArchiveTransactions?: boolean
  onLoadMoreTransactions?: () => void
  archivePageStart?: number
  archivePageEnd?: number
  archiveTransactionsOffset: number
  archivePageSize?: number
  onPageSizeChange?: (size: number) => void
  onPreviousPage?: () => void
  onNextPage?: () => void
  archiveTransactions: TransactionEvent[]
  expandedArchiveEvent: string | null
  onExpandedArchiveEventChange: (value: string | null) => void
  onInspectEvent?: (event: TransactionEvent) => void
  /** Currently inspected node or edge in the right rail. */
  selectedAnalysisItem?: { kind: 'node' | 'edge'; id: string } | null
  /** Selects an execution path graph node to inspect in the right rail. */
  onSelectAnalysisNode?: (node: RunArchiveAnalysisNode) => void
  /** Selects an execution path graph link to inspect in the right rail. */
  onSelectAnalysisEdge?: (edge: RunArchiveAnalysisEdge) => void
}

function formatArchiveTimestamp(value?: string): string {
  if (!value) return MISSING_VALUE
  return formatDateTime(value, { seconds: true })
}

function formatArchiveTime(value?: string): string {
  if (!value) return MISSING_VALUE
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return MISSING_VALUE
  return date.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', fractionalSecondDigits: 3 } as Intl.DateTimeFormatOptions)
}

function formatBrowserMetric(value: number | undefined, suffix = '', digits = 1): string {
  const observed = finiteBrowserMetric(value)
  return observed === undefined ? MISSING_VALUE : `${observed.toFixed(digits)}${suffix}`
}

function formatBrowserScore(value: number | undefined): string {
  const observed = finiteBrowserMetric(value)
  return observed === undefined ? MISSING_VALUE : observed.toFixed(3)
}

function formatArchiveNumber(value: number | undefined, digits = 1): string {
  if (value === undefined || Number.isNaN(value)) return MISSING_VALUE
  return formatFixed(value, digits)
}

function formatArchivePercent(value: number | undefined, digits = 2): string {
  if (value === undefined || Number.isNaN(value)) return MISSING_VALUE
  return formatPercentValue(value, digits)
}

function formatArchiveCount(value: number | undefined): string {
  if (value === undefined || Number.isNaN(value)) return MISSING_VALUE
  return value.toLocaleString()
}

function formatBrowserWaterfall(metrics?: TransactionEvent['client_metrics']): string | null {
  if (!metrics) return null
  const hasTiming =
    metrics.dom_content_loaded_ms !== undefined ||
    metrics.dom_complete_ms !== undefined ||
    metrics.load_event_ms !== undefined ||
    metrics.total_resource_count !== undefined ||
    metrics.resource_transfer_kb !== undefined
  if (!hasTiming) return null

  const lines = [
    `DOM content loaded: ${formatBrowserMetric(metrics.dom_content_loaded_ms, ' ms')}`,
    `DOM complete: ${formatBrowserMetric(metrics.dom_complete_ms, ' ms')}`,
    `Load event: ${formatBrowserMetric(metrics.load_event_ms, ' ms')}`,
    `Resources: ${formatBrowserMetric(metrics.total_resource_count, '', 0)} total / ${formatBrowserMetric(metrics.blocking_resource_count, '', 0)} blocking`,
    `Transfer: ${formatBrowserMetric(metrics.resource_transfer_kb, ' KB', 2)}`,
  ]

  if (metrics.dom_complete_ms !== undefined && metrics.dom_content_loaded_ms !== undefined && metrics.dom_complete_ms >= metrics.dom_content_loaded_ms) {
    lines.push(`DOM completion gap: ${formatBrowserMetric(metrics.dom_complete_ms - metrics.dom_content_loaded_ms, ' ms')}`)
  }
  if (metrics.load_event_ms !== undefined && metrics.dom_complete_ms !== undefined && metrics.load_event_ms >= metrics.dom_complete_ms) {
    lines.push(`Load-event gap: ${formatBrowserMetric(metrics.load_event_ms - metrics.dom_complete_ms, ' ms')}`)
  }
  if (metrics.total_resource_count !== undefined && metrics.total_resource_count > 0 && metrics.blocking_resource_count !== undefined) {
    const blockingPct = (metrics.blocking_resource_count / metrics.total_resource_count) * 100
    lines.push(`Blocking-resource pressure: ${blockingPct.toFixed(1)}%`)
  }

  return lines.join('\n')
}

function TransactionNetworkWaterfall({ event }: { event: TransactionEvent }) {
	const dnsMs = event.dns_ms || 0
	const connectMs = event.connect_ms || 0
	const tlsMs = event.tls_ms || 0
	const ttfbMs = event.ttfb_ms || 0
	const handshakeMs = dnsMs + connectMs + tlsMs
	const serverWaitMs = handshakeMs > 0 ? Math.max(0, ttfbMs - handshakeMs) : ttfbMs
	const phases = [
		{ label: 'DNS', value: dnsMs },
		{ label: 'Connect', value: connectMs },
		{ label: 'TLS', value: tlsMs },
		{ label: handshakeMs > 0 ? 'Server wait (TTFB)' : 'TTFB', value: serverWaitMs },
		{ label: 'Transfer', value: Math.max(0, event.duration_ms - ttfbMs) },
	].filter(item => item.value > 0)
	const resources = (event.network_entries || []).slice(0, 64)
	if (phases.length === 0 && resources.length === 0) return null
	const maxDuration = Math.max(1, event.duration_ms, ...resources.map(resource => resource.duration_ms || 0))
	return (
		<div className="archive-waterfall" aria-label="Network waterfall">
			{phases.map((phase) => (
				<div className="archive-waterfall-row" key={phase.label}>
					<span className="archive-waterfall-label">{phase.label}</span>
					<span className="archive-waterfall-track"><span className="archive-waterfall-bar phase" style={{ width: `${Math.max(2, (phase.value / maxDuration) * 100)}%` }} /></span>
					<span className="archive-waterfall-value">{phase.value.toFixed(1)} ms</span>
				</div>
			))}
			{resources.map((resource, index) => {
				const duration = resource.duration_ms || 0
				return (
					<div className="archive-waterfall-row" key={`${resource.url || 'resource'}-${index}`}>
						<span className="archive-waterfall-label" title={resource.url}>{resource.resource_type || resource.method || 'Resource'}</span>
						<span className="archive-waterfall-track"><span className="archive-waterfall-bar resource" style={{ width: `${Math.max(2, (duration / maxDuration) * 100)}%` }} /></span>
						<span className="archive-waterfall-value">{duration.toFixed(1)} ms</span>
					</div>
				)
			})}
		</div>
	)
}


function formatClientMetricsBlock(metrics: NonNullable<TransactionEvent['client_metrics']>): string {
  const lines: string[] = []
  if (metrics.ttfb_ms !== undefined) lines.push(`TTFB: ${formatBrowserMetric(metrics.ttfb_ms, ' ms')}`)
  if (metrics.fcp_ms !== undefined) lines.push(`FCP: ${formatBrowserMetric(metrics.fcp_ms, ' ms')}`)
  if (metrics.lcp_ms !== undefined) lines.push(`LCP: ${formatBrowserMetric(metrics.lcp_ms, ' ms')}`)
  if (metrics.cls_score !== undefined) lines.push(`CLS: ${formatBrowserScore(metrics.cls_score)}`)
  if (metrics.inp_ms !== undefined) lines.push(`INP: ${formatBrowserMetric(metrics.inp_ms, ' ms')}`)
  if (metrics.blocking_resource_count !== undefined) lines.push(`Blocking resources: ${formatBrowserMetric(metrics.blocking_resource_count, '', 0)}`)
  if (metrics.long_task_count !== undefined) lines.push(`Long tasks: ${formatBrowserMetric(metrics.long_task_count, '', 0)}`)
  if (metrics.browser_process_cpu_pct !== undefined) lines.push(`Browser CPU: ${formatBrowserMetric(metrics.browser_process_cpu_pct, '%')}`)
  if (metrics.browser_process_mem_mb !== undefined) lines.push(`Browser memory: ${formatBrowserMetric(metrics.browser_process_mem_mb, ' MB')}`)
  return lines.length > 0 ? lines.join('\n') : 'No client metrics captured'
}

function renderArchiveMetricRows(block: string, emptyText?: string) {
  if (!block || (emptyText && block === emptyText)) {
    return <p className="archive-section-copy">{block || emptyText}</p>
  }
  const entries = block.split('\n').map(line => {
    const idx = line.indexOf(': ')
    return idx >= 0 ? ([line.slice(0, idx), line.slice(idx + 2)] as const) : ([line, ''] as const)
  })
  return (
    <dl className="archive-compact-list">
      {entries.map(([label, value], idx) => (
        <div key={`${label}-${idx}`} className="archive-compact-row">
          <dt>
            {label}
            {value && <span className="sr-only">: </span>}
          </dt>
          <dd>{value || MISSING_VALUE}</dd>
        </div>
      ))}
    </dl>
  )
}

function formatServerTelemetryBlock(telemetry: NonNullable<TransactionEvent['server_telemetry']>): string {
  if (telemetry.grpc) return grpcDiagnosticLines(telemetry.grpc).join("\n")
  if (telemetry.websocket) return websocketDiagnosticLines(telemetry.websocket).join('\n')
  const lines: string[] = []
  if (telemetry.server_processing_ms !== undefined) lines.push(`Server processing: ${formatBrowserMetric(telemetry.server_processing_ms, ' ms')}`)
  if (telemetry.transfer_ms !== undefined && telemetry.transfer_ms > 0) lines.push(`Transfer: ${formatBrowserMetric(telemetry.transfer_ms, ' ms')}`)
  if (telemetry.first_event_ms !== undefined || telemetry.event_count !== undefined) {
    const streamParts: string[] = []
    if (telemetry.first_event_ms !== undefined) streamParts.push(`first event ${formatBrowserMetric(telemetry.first_event_ms, ' ms')}`)
    if (telemetry.event_count !== undefined) streamParts.push(`${telemetry.event_count} events`)
    lines.push(`Stream: ${streamParts.join(' / ')}`)
  }
  if (telemetry.serialization_ms !== undefined) lines.push(`Serialization: ${formatBrowserMetric(telemetry.serialization_ms, ' ms')}`)
  if (telemetry.deserialization_ms !== undefined) lines.push(`Deserialization: ${formatBrowserMetric(telemetry.deserialization_ms, ' ms')}`)
  if (telemetry.request_payload_kb !== undefined) lines.push(`Request payload: ${formatBrowserMetric(telemetry.request_payload_kb, ' KB', 2)}`)
  if (telemetry.request_size_class) lines.push(`Request size class: ${telemetry.request_size_class}`)
  if (telemetry.response_payload_kb !== undefined) lines.push(`Response payload: ${formatBrowserMetric(telemetry.response_payload_kb, ' KB', 2)}`)
  if (telemetry.response_size_class) lines.push(`Response size class: ${telemetry.response_size_class}`)
  if (telemetry.envelope_overhead_kb !== undefined) lines.push(`Envelope overhead: ${formatBrowserMetric(telemetry.envelope_overhead_kb, ' KB', 2)}`)
  if (telemetry.soap_fault_code) lines.push(`SOAP fault: ${telemetry.soap_fault_code} / ${telemetry.soap_fault_category || 'unknown'}`)
  if (telemetry.soap_namespace_conflict) lines.push(`SOAP namespace conflict: ${telemetry.soap_namespace_conflict}`)
  if (telemetry.redirect_count) lines.push(`Redirects: ${telemetry.redirect_count} hops / ${formatBrowserMetric(telemetry.redirect_ms, ' ms')}`)
  if (telemetry.message_latency_ms !== undefined) lines.push(`Message latency: ${formatBrowserMetric(telemetry.message_latency_ms, ' ms')}`)
  if (telemetry.messages_sent || telemetry.messages_received) lines.push(`Messages: ${telemetry.messages_sent ?? 0} sent / ${telemetry.messages_received ?? 0} received`)
  if (telemetry.messages_sent_per_sec !== undefined || telemetry.messages_received_per_sec !== undefined) lines.push(`Message throughput: ${formatBrowserMetric(telemetry.messages_sent_per_sec, ' sent/s')} / ${formatBrowserMetric(telemetry.messages_received_per_sec, ' received/s')}`)
  if (telemetry.consumer_lag_ms !== undefined) lines.push(`Consumer lag: ${formatBrowserMetric(telemetry.consumer_lag_ms, ' ms')}`)
  if (telemetry.connection_reused !== undefined) lines.push(`Connection: ${telemetry.connection_reused ? 'reused' : 'new'}`)
  return lines.length > 0 ? lines.join('\n') : 'No server telemetry captured'
}

function formatProtocolEvidenceSummary(evidence?: TransactionEvent['protocol_evidence']): string {
  if (!evidence) return 'Protocol evidence'
  const parts = [
    evidence.protocol,
    evidence.operation,
    evidence.status,
    evidence.target,
  ].filter((value): value is string => typeof value === 'string' && value.trim().length > 0)
  return parts.length > 0 ? parts.join(' / ') : 'Protocol evidence'
}

function buildArchiveStatsEntries(stats?: Record<string, RunArchiveActionStats>) {
  return Object.entries(stats || {}).sort((left, right) => right[1].transactions - left[1].transactions)
}

function buildArchiveCountEntries(counts?: Record<string, number>) {
  return Object.entries(counts || {}).sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]))
}

function formatArchiveBucketTimestamp(value?: string): string {
  if (!value) return MISSING_VALUE
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return MISSING_VALUE
  return parsed.toLocaleString(undefined, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit', second: '2-digit',
  })
}

function formatArchiveCountSummary(counts?: Record<string, number>) {
  const entries = buildArchiveCountEntries(counts)
  if (entries.length === 0) return MISSING_VALUE
  return entries.map(([name, count]) => `${name} (${count})`).join(', ')
}

function formatArchiveFlag(enabled: boolean | undefined, truthy = 'Enabled', falsy = 'Disabled') {
  return enabled ? truthy : falsy
}

function formatArchiveAnalysisKind(value?: string): string {
  const labels: Record<string, string> = {
    action: 'Action',
    dependency: 'Dependency',
    group: 'Group',
    region: 'Region',
    source_transaction: 'Source transaction',
    action_dependency: 'Action to dependency',
    group_action: 'Group to action',
    region_action: 'Region to action',
    source_transaction_action: 'Source to action',
  }
  if (!value) return 'Unknown'
  if (labels[value]) return labels[value]
  return value
    .split('_')
    .filter(Boolean)
    .map(part => part.charAt(0).toUpperCase() + part.slice(1))
    .join(' ')
}

function archiveAnalysisCurrentStats(runs: RunArchiveAnalysisStats[] = [], testID: string): RunArchiveAnalysisStats | undefined {
  return runs.find(run => run.run_id === testID) || runs[runs.length - 1]
}

function archiveAnalysisBaselineStats(runs: RunArchiveAnalysisStats[] = [], testID: string): RunArchiveAnalysisStats | undefined {
  return runs.find(run => run.run_id !== testID)
}

function renderArchiveAnalysisStatsCell(stats?: RunArchiveAnalysisStats) {
  if (!stats) return MISSING_VALUE
  return (
    <span className="archive-analysis-stats">
      <strong>{formatArchiveCount(stats.transactions)} tx</strong>
      <span> · </span>
      <span className={(stats.errors || 0) > 0 ? 'error-cell' : 'cell-muted'}>{formatArchivePercent(stats.error_pct)} err</span>
      <span> · </span>
      <span>avg {formatArchiveNumber(stats.avg_response_ms)} ms</span>
    </span>
  )
}

function renderArchiveAnalysisIdentifier(label: string) {
  const hashIdx = label.indexOf('#')
  if (hashIdx > 0 && hashIdx < label.length - 1) {
    const prefix = label.slice(0, hashIdx)
    const suffix = label.slice(hashIdx + 1)
    return (
      <span className="archive-analysis-id" title={label}>
        <strong className="archive-analysis-id-primary">{prefix}</strong>
        <span className="sr-only">#</span>
        <span className="archive-analysis-id-secondary">{suffix}</span>
      </span>
    )
  }
  return <span className="archive-analysis-id-clamp" title={label}>{label}</span>
}

function sortArchiveAnalysisNodes(nodes: RunArchiveAnalysisNode[], testID: string): RunArchiveAnalysisNode[] {
  return [...nodes].sort((left, right) => {
    const leftStats = archiveAnalysisCurrentStats(left.runs, testID)
    const rightStats = archiveAnalysisCurrentStats(right.runs, testID)
    const txDelta = (rightStats?.transactions || 0) - (leftStats?.transactions || 0)
    if (txDelta !== 0) return txDelta
    const errorDelta = (rightStats?.errors || 0) - (leftStats?.errors || 0)
    if (errorDelta !== 0) return errorDelta
    return `${left.kind}:${left.label}`.localeCompare(`${right.kind}:${right.label}`)
  })
}

function sortArchiveAnalysisEdges(edges: RunArchiveAnalysisEdge[], testID: string): RunArchiveAnalysisEdge[] {
  return [...edges].sort((left, right) => {
    const leftStats = archiveAnalysisCurrentStats(left.runs, testID)
    const rightStats = archiveAnalysisCurrentStats(right.runs, testID)
    const txDelta = (rightStats?.transactions || 0) - (leftStats?.transactions || 0)
    if (txDelta !== 0) return txDelta
    const errorDelta = (rightStats?.errors || 0) - (leftStats?.errors || 0)
    if (errorDelta !== 0) return errorDelta
    return left.id.localeCompare(right.id)
  })
}

function formatArchiveAnalysisPath(row: RunArchiveTransactionDrilldown): string {
  if (row.path && row.path.length > 0) return row.path.join(' / ')
  return [row.region, row.group, row.source_transaction, row.action_name, row.dependency_target].filter(Boolean).join(' / ') || MISSING_VALUE
}

function formatArchiveAnalysisDependency(row: RunArchiveTransactionDrilldown): string {
  if (row.dependency_type && row.dependency_target) return `${row.dependency_type}: ${row.dependency_target}`
  return row.dependency_target || row.dependency_type || MISSING_VALUE
}

function formatGeneratorInventoryLabel(target?: string) {
  return target || 'generator'
}

type ArchiveCompactTone = 'healthy' | 'warning' | 'danger' | 'neutral'

interface ArchiveCompactItem {
  label: string
  value: string
}

interface ArchiveCompactPanel {
  id: string
  title: string
  description?: string
  status?: string
  tone: ArchiveCompactTone
  items: ArchiveCompactItem[]
}

function compactValue(value?: string | number | null): string {
  if (value === undefined || value === null || value === '') return MISSING_VALUE
  return String(value)
}

function compactStatus(value?: string): string {
  return compactValue(value).replace(/_/g, ' ')
}

function compactList(values: Array<string | undefined>, limit = 3): string {
  const present = values.filter((value): value is string => Boolean(value))
  if (present.length === 0) return MISSING_VALUE
  const visible = present.slice(0, limit).join(', ')
  return present.length > limit ? `${visible}, +${present.length - limit} more` : visible
}

function compactTimestamp(value?: string): string {
  return value ? formatArchiveTimestamp(value) : MISSING_VALUE
}

function compactDurationMs(value?: number): string {
  if (value === undefined || !Number.isFinite(value)) return MISSING_VALUE
  if (value >= 1000) return `${(value / 1000).toFixed(2)}s`
  return `${value.toFixed(0)}ms`
}

function compactToneForStatus(status?: string): ArchiveCompactTone {
  const normalized = (status || '').toLowerCase()
  if (['breached', 'incomplete', 'incompatible', 'failed', 'critical', 'error'].some(term => normalized.includes(term))) {
    return 'danger'
  }
  if (['degraded', 'needs_review', 'warning', 'missing', 'unsupported'].some(term => normalized.includes(term))) {
    return 'warning'
  }
  if (['healthy', 'complete', 'compatible', 'present', 'passed'].some(term => normalized.includes(term))) {
    return 'healthy'
  }
  return 'neutral'
}

function formatCompactGroup(group: NonNullable<NonNullable<RunArchiveReport['manifest']['provenance']>['groups']>[number]) {
  return `${group.name || group.script_name || group.script_id} · ${group.vusers} VUsers${group.initialization === 'at_once' ? ' · init once' : ''}`
}

// Each archived script ID's group script name, so the panels name scripts
// rather than show their IDs. Different scripts that share a name keep their
// short IDs so they stay apart.
function archiveScriptNames(report: RunArchiveReport): Map<string, string> {
  const names = new Map<string, string>()
  for (const group of report.manifest?.provenance?.groups || []) {
    const id = group.script_id?.trim()
    const name = group.script_name?.trim()
    if (id && name && !names.has(id)) names.set(id, name)
  }
  const counts = new Map<string, number>()
  names.forEach(name => counts.set(name, (counts.get(name) || 0) + 1))
  names.forEach((name, id) => { if ((counts.get(name) || 0) > 1) names.set(id, `${name} (${id.slice(0, 8)})`) })
  return names
}

// The run's project, application, release and scenario by name. An ID the
// controller could not resolve (a deleted entity) is shown as recorded.
function archiveScopeLabel(report: RunArchiveReport): string {
  const provenance = report.manifest?.provenance
  const names = report.identity_names || {}
  const project = !provenance?.project_id || provenance.project_id === 'unassigned' ? names.project || 'Unassigned' : names.project || provenance.project_id
  return [
    project,
    names.application || provenance?.application_id,
    names.release || provenance?.release_id,
    names.scenario || provenance?.scenario_id,
  ].filter(Boolean).join(' / ')
}

// A data revision lists "<script ID>:data" per script; name each script's data.
function archiveDataLabel(revision: string | undefined, scripts: Map<string, string>, hasExternalDataInputs?: boolean): string | undefined {
  if (!revision) return undefined
  return revision.split(',').map(entry => {
    const [id, kind] = entry.trim().split(/:(?=[^:]*$)/)
    const name = scripts.get(id)
    const suffix = hasExternalDataInputs === false && (kind === 'data' || !kind)
      ? '(inline data definition)'
      : (kind || 'data')
    return name ? `${name} ${suffix}` : entry.trim()
  }).sort((a, b) => a.localeCompare(b)).join(', ')
}

function humanizeArchiveMode(mode?: string): string {
  if (!mode || mode === 'vuser_driven') return 'VUser-driven'
  if (mode === 'goal_oriented') return 'Goal-oriented'
  return mode.replace(/_/g, ' ')
}

function buildArchiveCompactPanels(
  report: RunArchiveReport,
  test: TestSummary,
  runtimeBrowserSummary: string | null,
  hasExternalDataInputs?: boolean,
): ArchiveCompactPanel[] {
  const telemetry = report.overview?.telemetry
  const provenance = report.manifest?.provenance
  const scriptNames = archiveScriptNames(report)
  const telemetryStatus = telemetry?.status || 'not captured'
  const compatibilityStatus = report.compatibility?.status || 'not captured'
  const evidenceTiers = report.evidence_tiers || []
  const evidenceMissing = evidenceTiers.filter(tier => tier.status !== 'present').length
  const evidenceStatus = evidenceTiers.length === 0
    ? 'not captured'
    : evidenceMissing > 0
      ? `${evidenceMissing} missing`
      : 'present'
  const runtimeOverrides = report.change_attribution?.runtime_overrides
    ? compactList(report.change_attribution.runtime_override_fields || ['Yes'])
    : 'No'

  return [
    {
      id: 'telemetry',
      title: 'Legacy telemetry classification',
      description: 'Retained legacy mixed diagnostic classifications. These interval labels do not establish synchronized source clocks, complete wall-time coverage, exact run loss totals, or a telemetry CI verdict.',
      status: `Legacy: ${compactStatus(telemetryStatus)}`,
      tone: compactToneForStatus(telemetryStatus),
      items: [
        { label: 'Samples', value: compactValue(telemetry?.samples) },
        {
          label: 'Intervals',
          value: telemetry
            ? `${compactValue(telemetry.healthy_intervals)} healthy · ${compactValue(telemetry.degraded_intervals)} degraded · ${compactValue(telemetry.breached_intervals)} breached${telemetry.unscored_intervals ? ` · ${compactValue(telemetry.unscored_intervals)} unscored` : ''}`
            : MISSING_VALUE,
        },
        { label: 'Max sample age', value: compactDurationMs(telemetry?.max_sample_age_ms) },
        { label: 'Generator lag', value: compactDurationMs(telemetry?.max_generator_processing_lag_ms) },
        { label: 'Transport lag', value: compactDurationMs(telemetry?.max_transport_lag_ms) },
        { label: 'Breach window', value: telemetry?.first_breach_at || telemetry?.last_breach_at ? `${compactTimestamp(telemetry?.first_breach_at)} - ${compactTimestamp(telemetry?.last_breach_at)}` : MISSING_VALUE },
      ],
    },
    {
      id: 'schema',
      title: 'Schema compatibility',
      status: compactStatus(compatibilityStatus),
      tone: compactToneForStatus(compatibilityStatus),
      items: [
        { label: 'Report schema', value: compactValue(report.compatibility?.report_schema_version) },
        { label: 'Manifest', value: compactValue(report.compatibility?.manifest_schema_version) },
        {
          label: 'Outputs',
          value: compactList((report.compatibility?.outputs || []).map(output => `${output.format.replace(/_/g, ' ')}: ${output.status}`), 4),
        },
        {
          label: 'Issues',
          value: report.compatibility?.issues?.length
            ? compactList(report.compatibility.issues.map(issue => `${issue.severity}: ${issue.code}`), 3)
            : 'None',
        },
      ],
    },
    {
      id: 'evidence',
      title: 'Evidence tiers',
      status: evidenceStatus,
      tone: compactToneForStatus(evidenceStatus),
      items: [
        { label: 'Tiers', value: compactList(evidenceTiers.map(tier => `${tier.label}: ${tier.status} · ${tier.count || 0}`), 5) },
        { label: 'Present', value: compactValue(evidenceTiers.filter(tier => tier.status === 'present').length) },
        { label: 'Missing', value: compactValue(evidenceMissing) },
      ],
    },
    {
      id: 'provenance',
      title: 'Run provenance',
      status: provenance ? 'captured' : 'not captured',
      tone: provenance ? 'healthy' : 'warning',
      items: [
        { label: 'Execution profile', value: provenance ? `${humanizeArchiveMode(provenance.scenario_mode)} · ${provenance.total_vusers || test.total_vusers} VUsers · ${provenance.duration || test.duration}` : MISSING_VALUE },
        { label: 'Scope', value: provenance ? archiveScopeLabel(report) : MISSING_VALUE },
        { label: 'Runtime flags', value: provenance ? `Shakeout ${formatArchiveFlag(provenance.script_shakeout)} · Baseline ${formatArchiveFlag(provenance.resource_baseline)}` : MISSING_VALUE },
        { label: 'Browser runtime', value: compactValue(runtimeBrowserSummary) },
        { label: 'Metrics interval', value: provenance?.execution_settings?.general?.metrics_interval_seconds !== undefined ? `${provenance.execution_settings.general.metrics_interval_seconds}s` : MISSING_VALUE },
        { label: 'Pinned baseline', value: provenance?.baseline_pinned ? 'Pinned' : 'Not pinned' },
        { label: 'Scenario groups', value: compactList((provenance?.groups || []).map(formatCompactGroup), 3) },
        { label: 'Controller environment', value: compactList(Object.entries(provenance?.controller_env || {}).map(([key, value]) => `${key}=${value}`), 2) },
        { label: 'Generator inventory', value: compactList((provenance?.generator_inventory || []).map(entry => `${formatGeneratorInventoryLabel(entry.target)} · ${entry.status} · ${entry.available_capacity} available`), 3) },
      ],
    },
    {
      id: 'change',
      title: 'Change attribution',
      status: report.change_attribution ? 'captured' : 'not captured',
      tone: report.change_attribution ? 'healthy' : 'warning',
      items: [
        { label: 'Scripts', value: compactList((report.change_attribution?.script_revisions || []).map(id => scriptNames.get(id) || id).sort((a, b) => a.localeCompare(b))) },
        { label: 'Scenario', value: compactValue(report.change_attribution?.scenario_revision ? report.identity_names?.scenario || report.change_attribution.scenario_revision : undefined) },
        { label: 'Environment', value: compactValue(report.change_attribution?.environment) },
        { label: 'Generators', value: compactList(report.change_attribution?.generator_versions || []) },
        { label: 'Data', value: compactValue(archiveDataLabel(report.change_attribution?.data_revision, scriptNames, hasExternalDataInputs)) },
        { label: 'Runtime overrides', value: runtimeOverrides },
      ],
    },
  ]
}

function buildArchiveFaultTimelineEntries(buckets?: RunArchiveSOAPFaultTimelineBucket[]) {
  return [...(buckets || [])].sort((left, right) => left.timestamp.localeCompare(right.timestamp))
}

function buildArchivePayloadTimelineEntries(buckets?: RunArchiveSOAPPayloadTimelineBucket[]) {
  return [...(buckets || [])].sort((left, right) => left.timestamp.localeCompare(right.timestamp))
}

function buildArchiveSummaryTimelineEntries(points?: RunArchiveReport['summary_timeline']) {
  return [...(points || [])].sort((left, right) => left.timestamp.localeCompare(right.timestamp))
}

function buildReportHref(testId: string, profile?: string) {
  const base = `/api/v1/tests/${encodeURIComponent(testId)}/report`
  return profile ? `${base}?profile=${encodeURIComponent(profile)}` : base
}

function buildArchiveReportHref(testId: string, format?: string, profile?: string, download = false) {
  const params = new URLSearchParams()
  if (format) params.set('format', format)
  if (profile) params.set('profile', profile)
  if (download) params.set('download', 'true')
  const query = params.toString()
  return `/api/v1/tests/${encodeURIComponent(testId)}/archive/report${query ? `?${query}` : ''}`
}

function reportProfileIcon(profileId: string): string {
  switch (profileId) {
    case 'executive':
      return 'Decision'
    case 'audit':
      return 'Evidence'
    default:
      return 'Engineering'
  }
}

function formatReportSectionLabel(section: string): string {
  const labels: Record<string, string> = {
    verdict: 'Verdict',
    executive_overview: 'Executive overview',
    technical_overview: 'Technical overview',
    sla_rollup: 'SLA rollup',
    sla_detail: 'SLA detail',
    release_trend: 'Release trend',
    risk_summary: 'Risk summary',
    network_phases: 'Network phases',
    audit_identity: 'Run identity',
    authorization: 'Authorization',
    governance: 'Governance',
    schema_compatibility: 'Schema compatibility',
    evidence_tiers: 'Evidence tiers',
    artifact_integrity: 'Artifact integrity',
    report_authorship: 'Report authorship',
    official_outcome: 'Official outcome',
    telemetry_acceptance: 'Telemetry acceptance',
    browser_findings: 'Browser findings',
    interaction_map: 'Interaction patterns and heatmaps',
    journey_risk: 'Journey risk',
  }
  return labels[section] || section.replace(/_/g, ' ')
}

function formatManualCopyTitle(key: string): string {
  if (key.endsWith(':request')) return 'Full request'
  if (key.endsWith(':response')) return 'Full response'
  if (key.endsWith(':soap-fault')) return 'Full SOAP fault'
  return 'Full text'
}

function renderBrowserSummary(
  summary: BrowserLiveMetrics,
  devices?: Record<string, BrowserDeviceLiveMetrics>,
  platforms?: Record<string, BrowserPlatformLiveMetrics>,
  engines?: Record<string, BrowserEngineLiveMetrics>,
  breakdown: BrowserBreakdown = 'device',
  onBreakdownChange?: (value: BrowserBreakdown) => void,
) {
  const engineEntries = Object.entries(engines ?? {}).map(([sourceKey, value]) => ({ ...browserMetricRecord(value), sourceKey, malformed: !browserMetricRecord(value) }))
    .sort((left, right) => formatBrowserEngineLabel(left.browser_engine ?? left.sourceKey).localeCompare(formatBrowserEngineLabel(right.browser_engine ?? right.sourceKey)))
  const platformEntries = Object.entries(platforms ?? {}).map(([sourceKey, value]) => ({ ...browserMetricRecord(value), sourceKey, malformed: !browserMetricRecord(value) }))
    .sort((left, right) => formatDevicePlatformLabel(left.device_platform ?? left.sourceKey).localeCompare(formatDevicePlatformLabel(right.device_platform ?? right.sourceKey)))
  const deviceEntries = Object.entries(devices ?? {}).map(([profile, value]) => [profile, { ...browserMetricRecord(value), malformed: !browserMetricRecord(value) }] as const)
  const breakdownChartData = buildBrowserBreakdownData(breakdown, { summary, devices, platforms, engines })
  const breakdownSeries = buildArchiveBrowserBreakdownSeries()
  const chartTitle = getBrowserBreakdownTitle(breakdown, 'Breakdown', 'LCP / INP / CLS')
  const chartCopy = getBrowserBreakdownChartCopy(breakdownSeries)
  const segmentLabel = getBrowserBreakdownSegmentLabel(breakdown)

  return (
    <div className="archive-browser-section">
      <div className="archive-section-header archive-section-header-stack">
        <div>
          <h3 className="chart-title">Browser metrics</h3>
          <p className="archive-section-copy">Legacy action summaries: client-side rendering and interaction timings averaged over browser actions. They are not qualified final document measurements; compare document metrics through browser document lifecycle evidence and Baseline comparison.</p>
        </div>
        <span className="archive-chip">{formatBrowserSampleCount(summary?.samples)}</span>
      </div>

      <div className="archive-overview-grid">
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg FCP</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_fcp_ms, ' ms')}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg TTFB</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_ttfb_ms, ' ms')}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg LCP</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_lcp_ms, ' ms')}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg CLS</span>
          <span className="scenario-script-detail-value">{formatBrowserScore(summary.avg_cls_score)}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg INP</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_inp_ms, ' ms')}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg long tasks</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_long_task_count, '', 1)}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg blocking resources</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_blocking_resources, '', 1)}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg browser CPU</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_browser_process_cpu_pct, '%')}</span>
        </div>
        <div className="scenario-script-detail-card">
          <span className="scenario-script-detail-label">Avg browser memory</span>
          <span className="scenario-script-detail-value">{formatBrowserMetric(summary.avg_browser_process_mem_mb, ' MB')}</span>
        </div>
      </div>

      <BrowserUXAssessment summary={summary} devices={devices} />

      {onBreakdownChange && breakdownChartData.length > 0 && (
        <>
          <TabList className="ux-underline-tabs" role="tablist" aria-label="Archive browser breakdown mode" onKeyDown={handleTabKey}>
            {(['overall', 'platform', 'engine', 'device'] as BrowserBreakdown[]).map(mode => (
              <button
                key={mode}
                type="button"
                role="tab"
                aria-selected={breakdown === mode}
                className={`ux-underline-tab${breakdown === mode ? ' active' : ''}`}
                onClick={() => onBreakdownChange(mode)} tabIndex={(breakdown === mode) ? 0 : -1}
              >
                {mode === 'overall' ? 'Overall' : mode === 'platform' ? 'Platform' : mode === 'engine' ? 'Engine' : 'Device'}
              </button>
            ))}
          </TabList>
          <BrowserBreakdownChart title={chartTitle} copy={chartCopy} data={breakdownChartData} series={breakdownSeries} segmentLabel={segmentLabel} />
        </>
      )}

      {engineEntries.length > 0 && (
        <>
          <span className="results-compare-label">Engine rollup</span>
          <div className="browser-device-grid archive-browser-device-grid">
            {engineEntries.map(metrics => (
              <div key={metrics.sourceKey} className="browser-device-card">
                <div className="browser-device-header">
                  <span className="browser-device-name">{formatBrowserEngineLabel(metrics.browser_engine ?? metrics.sourceKey)}</span>
                  <span className="browser-device-tier">{formatBrowserSampleCount(metrics.samples)}</span>
                </div>
                {metrics.malformed && <p className="archive-section-copy">Malformed summary: expected an object.</p>}
                <div className="browser-device-stats">
                  <span>TTFB {formatBrowserMetric(metrics.avg_ttfb_ms, ' ms')}</span>
                  <span>FCP {formatBrowserMetric(metrics.avg_fcp_ms, ' ms')}</span>
                  <span>LCP {formatBrowserMetric(metrics.avg_lcp_ms, ' ms')}</span>
                  <span>CLS {formatBrowserScore(metrics.avg_cls_score)}</span>
                  <span>INP {formatBrowserMetric(metrics.avg_inp_ms, ' ms')}</span>
                </div>
              </div>
            ))}
          </div>
        </>
      )}

      {platformEntries.length > 0 && (
        <>
          <span className="results-compare-label">Platform rollup</span>
          <div className="browser-device-grid archive-browser-device-grid">
            {platformEntries.map(metrics => (
              <div key={metrics.sourceKey} className="browser-device-card">
                <div className="browser-device-header">
                  <span className="browser-device-name">{formatDevicePlatformLabel(metrics.device_platform ?? metrics.sourceKey)}</span>
                  <span className="browser-device-tier">{formatBrowserEngineLabel(metrics.browser_engine)} · {formatBrowserSampleCount(metrics.samples)}</span>
                </div>
                {metrics.malformed && <p className="archive-section-copy">Malformed summary: expected an object.</p>}
                <div className="browser-device-stats">
                  <span>TTFB {formatBrowserMetric(metrics.avg_ttfb_ms, ' ms')}</span>
                  <span>FCP {formatBrowserMetric(metrics.avg_fcp_ms, ' ms')}</span>
                  <span>LCP {formatBrowserMetric(metrics.avg_lcp_ms, ' ms')}</span>
                  <span>CLS {formatBrowserScore(metrics.avg_cls_score)}</span>
                  <span>INP {formatBrowserMetric(metrics.avg_inp_ms, ' ms')}</span>
                </div>
              </div>
            ))}
          </div>
        </>
      )}

      {deviceEntries.length > 0 && (
        <>
          <span className="results-compare-label">Devices</span>
          <div className="browser-device-grid archive-browser-device-grid">
            {deviceEntries.map(([profile, metrics]) => (
              <div key={profile} className="browser-device-card">
                <div className="browser-device-header">
                  <span className="browser-device-name">{profile}</span>
                  <span className="browser-device-tier">{formatDevicePlatformLabel(metrics.device_platform)} · {formatBrowserEngineLabel(metrics.browser_engine)} · {typeof metrics.device_tier === 'string' && metrics.device_tier ? metrics.device_tier : 'unknown'} tier</span>
                </div>
                {metrics.malformed && <p className="archive-section-copy">Malformed summary: expected an object.</p>}
                <div className="browser-device-stats">
                  <span>TTFB {formatBrowserMetric(metrics.avg_ttfb_ms, ' ms')}</span>
                  <span>FCP {formatBrowserMetric(metrics.avg_fcp_ms, ' ms')}</span>
                  <span>LCP {formatBrowserMetric(metrics.avg_lcp_ms, ' ms')}</span>
                  <span>CLS {formatBrowserScore(metrics.avg_cls_score)}</span>
                  <span>INP {formatBrowserMetric(metrics.avg_inp_ms, ' ms')}</span>
                </div>
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  )
}

export default function TestExecutionArchive({
  errorPatternHypotheses,
  onOpenHypothesis,
  archivePopulation,
  view = 'all',
  hideReportExports = false,
  deduplicateExecutionMetadata = false,
  embedded = false,
  omitPrimaryActionTable = false,
  omitSoapFaults = false,
  omitSoapPayloadTrend = false,
  omitMonitorEvidence = false,
  onDownloadBundle,
  hasArchive,
  test,
  archiveError,
  archiveLoading,
  archiveReport,
  runInputs,
  manifest,
  archiveAnalysis = null,
  archiveAnalysisLoading = false,
  archiveAnalysisError = '',
  loadImpactData = [],
  loadImpactLoading = false,
  loadImpactError = '',
  onLoadImpactCellInspect,
  onDownloadBrowserDiagnostics,
  onDownloadArchiveArtifact,
  archiveActionEntries,
  archiveSOAPOperationEntries,
  selectedArchiveAction,
  onSelectedArchiveActionChange,
  selectedArchiveSOAPOperation,
  onSelectedArchiveSOAPOperationChange,
  archiveGroups,
  selectedArchiveGroup,
  onSelectedArchiveGroupChange,
  archiveErrorsOnly,
  onArchiveErrorsOnlyChange,
  archiveTransactionSort = null,
  onArchiveTransactionSortChange = () => {},
  archiveTransactionFilters = DEFAULT_ARCHIVE_TRANSACTION_FILTERS,
  archiveTransactionFiltersActive = false,
  onArchiveTransactionFilterChange = () => {},
  onArchiveTransactionFiltersReset = () => {},
  archiveTransactionsLoading,
  archiveTransactionsTotal,
  hasMoreArchiveTransactions = false,
  onLoadMoreTransactions,
  archiveTransactions,
  expandedArchiveEvent,
  onExpandedArchiveEventChange,
  onInspectEvent,
  selectedAnalysisItem = null,
  onSelectAnalysisNode,
  onSelectAnalysisEdge,
}: Props) {
  const [copiedSection, setCopiedSection] = useState<string | null>(null)
  const [copyFailedSection, setCopyFailedSection] = useState<string | null>(null)
  const [manualCopySection, setManualCopySection] = useState<{ key: string; title: string; value: string } | null>(null)
  const [expandedSnapshotSections, setExpandedSnapshotSections] = useState<Record<string, boolean>>({})
  const [browserBreakdown, setBrowserBreakdown] = useState<BrowserBreakdown>('device')
  const [dimensionFiltersOpen, setDimensionFiltersOpen] = useState(false)
  // Runs with hundreds of transactions need a search in front of the picker.
  const [archiveActionQuery, setArchiveActionQuery] = useState('')
  const [summaryTimelineErrorsOnly, setSummaryTimelineErrorsOnly] = useState(false)
  const [analysisSearch, setAnalysisSearch] = useState('')
  const [analysisKindFilter, setAnalysisKindFilter] = useState('all')
  const [analysisErrorsOnly, setAnalysisErrorsOnly] = useState(false)
  const [analysisSubView, setAnalysisSubView] = useState<'both' | 'nodes' | 'links'>('both')
  const handleLoadMoreTransactions = useCallback(() => {
    onLoadMoreTransactions?.()
  }, [onLoadMoreTransactions])
  const { scrollRef: eventsScrollRef, handleScroll: handleEventsScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: hasMoreArchiveTransactions,
    loading: archiveTransactionsLoading,
    onLoadMore: handleLoadMoreTransactions,
    contentCount: archiveTransactions.length,
  })
  const archiveDerived = useMemo(() => ({
    soapOperationEntries: buildArchiveStatsEntries(archiveReport?.by_soap_operation),
    regionEntries: buildArchiveStatsEntries(archiveReport?.by_region),
    networkProfileEntries: buildArchiveStatsEntries(archiveReport?.by_network_profile),
    soapFaultCodeEntries: buildArchiveCountEntries(archiveReport?.by_soap_fault_code),
    soapFaultCategoryEntries: buildArchiveCountEntries(archiveReport?.by_soap_fault_category),
    soapFaultTimelineEntries: buildArchiveFaultTimelineEntries(archiveReport?.soap_fault_timeline),
    soapPayloadTimelineEntries: buildArchivePayloadTimelineEntries(archiveReport?.soap_payload_timeline),
    summaryTimelineEntries: buildArchiveSummaryTimelineEntries(archiveReport?.summary_timeline),
    runtimeBrowserSummary: formatBrowserRuntimeSummary(runtimeBrowserSettings(archiveReport?.manifest?.provenance?.runtime_settings)),
  }), [archiveReport])
  const soapOperationEntries = archiveSOAPOperationEntries.length > 0
    ? archiveSOAPOperationEntries
    : archiveDerived.soapOperationEntries
  const {
    regionEntries,
    networkProfileEntries,
    soapFaultCodeEntries,
    soapFaultCategoryEntries,
    soapFaultTimelineEntries,
    soapPayloadTimelineEntries,
    runtimeBrowserSummary,
  } = archiveDerived
  const summaryTimelineEntriesAll = archiveDerived.summaryTimelineEntries
  const summaryTimelineErrorCount = useMemo(
    () => summaryTimelineEntriesAll.filter(p => p.total_errors > 0).length,
    [summaryTimelineEntriesAll],
  )
  const summaryTimelineFiltered = useMemo(
    () => summaryTimelineErrorsOnly ? summaryTimelineEntriesAll.filter(p => p.total_errors > 0) : summaryTimelineEntriesAll,
    [summaryTimelineEntriesAll, summaryTimelineErrorsOnly],
  )
  const hasActiveDimensionFilters = Boolean(
    archiveTransactionFilters.region ||
    archiveTransactionFilters.networkProfile ||
    archiveTransactionFilters.sourceTransaction ||
    archiveTransactionFilters.hierarchy ||
    archiveTransactionFilters.phase ||
    archiveTransactionFilters.detail,
  )
  const showDimensionFilters = dimensionFiltersOpen || hasActiveDimensionFilters
  const hasExternalDataInputs = runInputs === undefined
    ? undefined
    : Boolean(runInputs?.groups?.some(group => group.data?.some(item => item.source === 'data_pool' || item.source === 'live_table' || item.source === 'project_table')))
  const compactMetadataPanels = useMemo(
    () => archiveReport ? buildArchiveCompactPanels(archiveReport, test, runtimeBrowserSummary, hasExternalDataInputs) : [],
    [archiveReport, hasExternalDataInputs, runtimeBrowserSummary, test],
  )
  const selectedActionStats = archiveActionEntries.find(([name]) => name === selectedArchiveAction)?.[1]
  const { archiveAnalysisNodes, archiveAnalysisEdges, archiveAnalysisNodeByID } = useMemo(() => ({
    archiveAnalysisNodes: sortArchiveAnalysisNodes(archiveAnalysis?.graph.nodes || [], test.id),
    archiveAnalysisEdges: sortArchiveAnalysisEdges(archiveAnalysis?.graph.edges || [], test.id),
    archiveAnalysisNodeByID: new Map((archiveAnalysis?.graph.nodes || []).map(node => [node.id, node])),
  }), [archiveAnalysis, test.id])
  const showArchiveAnalysis = archiveAnalysisLoading || Boolean(archiveAnalysis) || Boolean(archiveAnalysisError)
  const archiveAnalysisHasBaseline = Boolean(archiveAnalysis?.baseline_id)
  const { analysisKinds, analysisHasErrors, filteredAnalysisNodes, filteredAnalysisEdges } = useMemo(() => {
    const kinds = Array.from(new Set(archiveAnalysisNodes.map(node => node.kind))).sort()
    const hasErrors = archiveAnalysisNodes.some(node => (archiveAnalysisCurrentStats(node.runs, test.id)?.errors || 0) > 0)
      || archiveAnalysisEdges.some(edge => (archiveAnalysisCurrentStats(edge.runs, test.id)?.errors || 0) > 0)
    const needle = analysisSearch.trim().toLowerCase()
    const nodes = archiveAnalysisNodes.filter(node => {
      if (analysisKindFilter !== 'all' && node.kind !== analysisKindFilter) return false
      if (analysisErrorsOnly && (archiveAnalysisCurrentStats(node.runs, test.id)?.errors || 0) === 0) return false
      if (!needle) return true
      return node.label.toLowerCase().includes(needle) || formatArchiveAnalysisKind(node.kind).toLowerCase().includes(needle)
    })
    const edges = archiveAnalysisEdges.filter(edge => {
      const fromNode = archiveAnalysisNodeByID.get(edge.from)
      const toNode = archiveAnalysisNodeByID.get(edge.to)
      if (analysisKindFilter !== 'all' && fromNode?.kind !== analysisKindFilter && toNode?.kind !== analysisKindFilter && edge.kind !== analysisKindFilter) {
        return false
      }
      if (analysisErrorsOnly && (archiveAnalysisCurrentStats(edge.runs, test.id)?.errors || 0) === 0) return false
      if (!needle) return true
      return (
        (fromNode?.label || edge.from).toLowerCase().includes(needle)
        || (toNode?.label || edge.to).toLowerCase().includes(needle)
        || formatArchiveAnalysisKind(edge.kind).toLowerCase().includes(needle)
      )
    })
    return { analysisKinds: kinds, analysisHasErrors: hasErrors, filteredAnalysisNodes: nodes, filteredAnalysisEdges: edges }
  }, [analysisErrorsOnly, analysisKindFilter, analysisSearch, archiveAnalysisEdges, archiveAnalysisNodeByID, archiveAnalysisNodes, test.id])
  const showAllViews = view === 'all'
  const showFullReportView = showAllViews || view === 'report'
  const showStandaloneReportSection = !showFullReportView
  const showReportOverviewView = showFullReportView || view === 'report-overview'
  const showReportCompletenessView = showFullReportView || view === 'report-completeness'
  const showReportMetadataView = showFullReportView || view === 'report-metadata'
  const showReportErrorPatternsView = showFullReportView || view === 'report-error-patterns'
  const showReportBrowserSummaryView = showFullReportView || view === 'report-browser-summary'
  const showReportBrowserResourcesView = showFullReportView || view === 'report-browser-resources'
  const showReportAssetsView = showFullReportView || view === 'report-assets'
  const showReportProfilesView = !hideReportExports && (showFullReportView || view === 'report-profiles')
  const showReportSummaryTimelineView = showFullReportView || view === 'report-summary-timeline'
  const showReportAnalysisView = showFullReportView || view === 'report-analysis'
  const showLoadImpactView = showAllViews || view === 'load-impact'
  const showActionSummaryView = showAllViews || view === 'action-summary'
  const showTransactionsView = showAllViews || view === 'transactions'
  // The archive's monitor and observability evidence. Standalone, it is the
  // Infrastructure section's system-under-test band: open, without the compact
  // metric SLA table (Performance shows metric SLAs) and without the focus anchor
  // (the section around it carries that).
  const renderMonitorEvidence = (report: RunArchiveReport, standalone: boolean) => {
                const metricSlaResults = metricSlaResultsForReport(report)
                // Not-applicable results are not evidence: a run judged only by defaults that did not apply has none.
                const metricSlaCount = metricSlaResults.filter(result => normalizeMetricSlaStatus(result.status) !== 'not_applicable').length
                const monitorCoverageCount = report.manifest?.monitor_coverage?.length || 0
                const monitorDiagCount = report.monitor_diagnostics?.length || 0
                const elkCount = report.elk_samples?.length || 0
                const dynatraceCount = report.dynatrace_evidence?.length || 0
                const hasMonitorEvidence = metricSlaCount > 0 || elkCount > 0 || dynatraceCount > 0 || monitorDiagCount > 0 || monitorCoverageCount > 0
                const monitorSourceCount = monitorCoverageCount + metricSlaCount + elkCount + dynatraceCount
    return (
                  <details
                    className="run-report-subdisclosure run-execution-records"
                    data-report-focus={standalone ? undefined : 'monitor-evidence'}
                    open={standalone || hasMonitorEvidence}
                  >
                    <summary>
                      <span className="rr-disclosure-title">Monitor and observability evidence</span>
                      <span className="rr-disclosure-meta">
                        <span className={`rr-disclosure-pill ${hasMonitorEvidence ? 'success' : 'muted'}`}>
                          {hasMonitorEvidence ? `${Math.max(1, monitorSourceCount)} items` : 'None captured'}
                        </span>
                      </span>
                    </summary>
                    <div className="rr-disclosure-body">
                      {!hasMonitorEvidence && (
                        <p className="archive-section-copy">No metric SLAs, Prometheus, Elastic, Dynatrace, or packet-capture evidence was captured for this run.</p>
                      )}
                      {!standalone && <MetricSlaScoreboard results={metricSlaResults} compact reportFocus="archive-metric-slas" />}
                      <PrometheusArchiveEvidence report={report} testId={test.id} history={loadImpactData} />
                      <ElasticArchiveEvidence report={report} testId={test.id} history={loadImpactData} hideDuplicateFileDownloads={Boolean(report.manifest?.monitor_coverage?.some(source => source.appdynamics || source.dynatrace) || (report.monitor_diagnostics || []).length > 0)} />
                      <MonitorArchiveEvidence report={report} testId={test.id} history={loadImpactData} />
                      <CaptureArchiveSummary report={report} />
                      {(report.elk_samples?.length || 0) > 0 && (
                        <div className="advanced-group-table-wrap">
                          <h3>Elastic evidence</h3>
                          <p className="scenario-script-status">Bounded, deduplicated, redacted log samples captured during the run.</p>
                          <table className="advanced-group-table">
                            <thead><tr><th>Time</th><th>Level</th><th>Message</th><th>Trace</th></tr></thead>
                            <tbody>{report.elk_samples?.map((sample, index) => (
                              <tr key={sample.id || `${sample.timestamp}-${index}`}>
                                <td>{sample.timestamp ? formatDateTime(sample.timestamp, { seconds: true }) : '—'}</td>
                                <td>{sample.level || '—'}</td>
                                <td>{sample.message || '—'}</td>
                                <td>{sample.trace_id || '—'}</td>
                              </tr>
                            ))}</tbody>
                          </table>
                        </div>
                      )}
                      {(report.dynatrace_evidence?.length || 0) > 0 && (
                        <div className="advanced-group-table-wrap">
                          <h3>Dynatrace evidence</h3>
                          <p className="scenario-script-status">Bounded, deduplicated, redacted problem summaries and Grail log samples captured during the run.</p>
                          <table className="advanced-group-table">
                            <thead><tr><th>Type</th><th>Time</th><th>Status</th><th>Summary</th><th>Correlation</th></tr></thead>
                            <tbody>{report.dynatrace_evidence?.map((record, index) => <tr key={`${record.type}-${record.problem?.id || record.log?.trace_id || index}`}><td>{record.log ? 'Log sample' : record.problem ? 'Problem summary' : record.type}</td><td>{record.log?.timestamp ? formatDateTime(record.log.timestamp, { seconds: true }) : record.problem?.start_time ? formatDateTime(record.problem.start_time, { seconds: true }) : '—'}</td><td>{record.log?.status || record.problem?.severity || record.problem?.status || '—'}</td><td>{record.log?.message || record.problem?.title || '—'}</td><td>{record.log?.trace_id || record.problem?.affected_entity || '—'}</td></tr>)}</tbody>
                          </table>
                        </div>
                      )}
                    </div>
                  </details>
    )
  }
  // SOAP fault breakdowns by code and category, and their trend: the Errors section's.
  const renderSoapFaults = () => (
    <>
              {(soapFaultCodeEntries.length > 0 || soapFaultCategoryEntries.length > 0) && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">SOAP fault summary</h3>
                      <p className="archive-section-copy">Archived SOAP fault distribution grouped by reported code and category.</p>
                    </div>
                  </div>
                  <div className="archive-overview-grid">
                    {soapFaultCodeEntries.length > 0 && (
                      <div>
                        <span className="results-compare-label">Fault codes</span>
                        <div className="table-viewport-wrap">
                          <table className="tx-table" data-table-pagination="off">
                            <thead>
                              <tr>
                                <th scope="col">Code</th>
                                <th scope="col">Count</th>
                              </tr>
                            </thead>
                            <tbody>
                              {soapFaultCodeEntries.map(([name, count]) => (
                                <tr key={name}>
                                  <td className="tx-name">{name}</td>
                                  <td>{count}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      </div>
                    )}
                    {soapFaultCategoryEntries.length > 0 && (
                      <div>
                        <span className="results-compare-label">Fault categories</span>
                        <div className="table-viewport-wrap">
                          <table className="tx-table" data-table-pagination="off">
                            <thead>
                              <tr>
                                <th scope="col">Category</th>
                                <th scope="col">Count</th>
                              </tr>
                            </thead>
                            <tbody>
                              {soapFaultCategoryEntries.map(([name, count]) => (
                                <tr key={name}>
                                  <td className="tx-name">{name}</td>
                                  <td>{count}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      </div>
                    )}
                  </div>
                </>
              )}

              {soapFaultTimelineEntries.length > 0 && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">SOAP fault trend</h3>
                      <p className="archive-section-copy">Minute buckets of archived SOAP faults, including the fault-code and category mix seen in each bucket.</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th>Bucket</th>
                          <th>Total faults</th>
                          <th>Codes</th>
                          <th>Categories</th>
                        </tr>
                      </thead>
                      <tbody>
                        {soapFaultTimelineEntries.map((bucket) => (
                          <tr key={bucket.timestamp}>
                            <td className="tx-name">{formatArchiveBucketTimestamp(bucket.timestamp)}</td>
                            <td>{bucket.total}</td>
                            <td>{formatArchiveCountSummary(bucket.by_code)}</td>
                            <td>{formatArchiveCountSummary(bucket.by_category)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
    </>
  )
  const renderArchiveSortButton = (key: ArchiveTransactionSortKey, label: string) => {
    const active = archiveTransactionSort?.key === key
    return (
      <button
        type="button"
        className={`archive-sort-button${active ? ' active' : ''}`}
        onClick={() => onArchiveTransactionSortChange(key)}
      >
        <span>{label}</span>
        <ArchiveSortIndicator active={active} direction={archiveTransactionSort?.direction} />
      </button>
    )
  }
  const archiveAriaSort = (key: ArchiveTransactionSortKey): 'ascending' | 'descending' | undefined => {
    if (archiveTransactionSort?.key !== key) return undefined
    return archiveTransactionSort.direction === 'asc' ? 'ascending' : 'descending'
  }

  const handleCopySection = async (key: string, value: string) => {
    const copied = await copyTextToClipboard(value)
    setCopiedSection(copied ? key : null)
    setCopyFailedSection(copied ? null : key)
    setManualCopySection(copied ? null : { key, title: formatManualCopyTitle(key), value })
  }

  const toggleSnapshotSection = (key: string, expanded: boolean) => {
    setExpandedSnapshotSections(prev => ({
      ...prev,
      [key]: expanded,
    }))
  }

  if (!hasArchive) {
    return null
  }

  return (
    <div className={embedded ? 'archive-report-embedded' : 'archive-report-card'}>
      <SnapshotFullDialog
        title={manualCopySection?.title ?? 'Full text'}
        open={manualCopySection !== null}
        copied={copiedSection === manualCopySection?.key}
        copyFailed={copyFailedSection === manualCopySection?.key}
        copyDisabled={manualCopySection === null}
        manualCopyText={manualCopySection?.value}
        onCopy={() => {
          if (manualCopySection) {
            void handleCopySection(manualCopySection.key, manualCopySection.value)
          }
        }}
        onClose={() => setManualCopySection(null)}
      >
        <pre>{manualCopySection?.value ?? ''}</pre>
      </SnapshotFullDialog>
      {showFullReportView && (
        <div className="archive-report-header">
          <div>
            <h3 className="archive-report-title">Archive report</h3>
            <p className="archive-report-subtitle">
              Post-run summary derived from the saved JSONL bundle. Completed {formatArchiveTimestamp(test.archive?.completed_at)}.
            </p>
          </div>
          <div className="archive-report-badges">
            <span className="archive-chip">{test.archive?.transaction_count || 0} archive records</span>
            <span className="archive-chip">{test.archive?.resource_sample_count || 0} resource samples</span>
            <span className="archive-chip">{test.archive?.interval_summary_count || 0} summaries</span>
          </div>
        </div>
      )}

      {archiveError && <p className="scenario-script-status error">{archiveError}</p>}
      {archiveLoading && <p className="scenario-script-status">Loading archive report…</p>}

      {archiveReport && (
        <>
          {showReportProfilesView && (
            archiveReport.report_profiles?.length ? (
              <details className="run-report-subdisclosure">
                <summary>
                  <span className="rr-disclosure-title">Export report — audience and format</span>
                  <span className="rr-disclosure-meta">
                    <span className="rr-disclosure-pill muted">{archiveReport.report_profiles.length} profiles</span>
                  </span>
                </summary>
                <div className="rr-disclosure-body">
                  <div className="archive-profile-grid">
                {archiveReport.report_profiles.map(profile => (
                  <div key={profile.id} className="archive-profile-card">
                    <div className="archive-profile-heading">
                      <strong>{reportProfileIcon(profile.id)} {profile.label}</strong>
                      <span>{profile.export_formats.join(', ')}</span>
                    </div>
                    <p>{profile.description}</p>
                    {(profile.best_for || profile.audience) && (
                      <p className="archive-section-copy">{profile.best_for || profile.audience}</p>
                    )}
                    <div className="archive-report-badges">
                      {(profile.section_order?.length ? profile.section_order : profile.included_sections).slice(0, 8).map(section => (
                        <span key={section} className="archive-chip">{formatReportSectionLabel(section)}</span>
                      ))}
                    </div>
                    <div className="inline-create-row">
                      {profile.export_formats.includes('html') && (
                        <DesktopApiResourceLink className="btn btn-secondary btn-sm" href={buildReportHref(test.id, profile.id)} target="_blank" rel="noreferrer" mode="open" filename={`${test.id}-${profile.id}-report.html`}>{profile.label} HTML</DesktopApiResourceLink>
                      )}
                      {profile.export_formats.includes('csv') && (
                        <DesktopApiResourceLink className="btn btn-secondary btn-sm" href={buildArchiveReportHref(test.id, 'csv', profile.id)} target="_blank" rel="noreferrer" filename={`${test.id}-${profile.id}-report.csv`}>{profile.label} CSV</DesktopApiResourceLink>
                      )}
                      {profile.export_formats.includes('pdf') && (
                        <DesktopApiResourceLink className="btn btn-secondary btn-sm" href={buildArchiveReportHref(test.id, 'pdf', profile.id)} target="_blank" rel="noreferrer" filename={`${test.id}-${profile.id}-report.pdf`}>{profile.label} PDF</DesktopApiResourceLink>
                      )}
                      {profile.export_formats.includes('docx') && (
                        <DesktopApiResourceLink className="btn btn-secondary btn-sm" href={buildArchiveReportHref(test.id, 'docx', profile.id)} target="_blank" rel="noreferrer" filename={`${test.id}-${profile.id}-report.docx`}>{profile.label} DOCX</DesktopApiResourceLink>
                      )}
                      {profile.export_formats.includes('jsonl') && (
                        <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.transactions_file || 'transactions.jsonl')}>{profile.label} JSONL</button>
                      )}
                      {profile.export_formats.includes('parquet') && (
                        <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.transactions_parquet_file || 'transactions.parquet')}>{profile.label} Parquet</button>
                      )}
                    </div>
                  </div>
                ))}
                  </div>
                </div>
              </details>
            ) : showStandaloneReportSection ? (
              <p className="scenario-script-status">No report profiles are configured for this archive.</p>
            ) : null
          )}

          {(showReportOverviewView || showReportCompletenessView || showReportMetadataView) && (
            <>
              {showReportOverviewView && (
				<>
				<div className="archive-overview-grid">
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">Peak successful transaction TPS</span>
                    <span className="scenario-script-detail-value">{archiveReport.overview.peak_tps.toFixed(1)}</span>
                    {archiveReport.overview.peak_target_tps ? (
                      <span className="capacity-advisory-detail">Target {archiveReport.overview.peak_target_tps.toFixed(1)} TPS</span>
                    ) : null}
                  </div>
                  {archiveReport.overview.max_throughput_gap_pct !== undefined && (
                    <div className="scenario-script-detail-card">
                      <span className="scenario-script-detail-label">Throughput gap</span>
                      <span className="scenario-script-detail-value">{formatFixed(archiveReport.overview.max_throughput_gap_pct, 1)}%</span>
                      <span className="capacity-advisory-detail">{archiveReport.overview.throughput_missed_intervals || 0} missed target interval{archiveReport.overview.throughput_missed_intervals === 1 ? '' : 's'}</span>
                    </div>
                  )}
                  {archiveReport.overview.goal_completion && (
                    <div className="scenario-script-detail-card">
                      <span className="scenario-script-detail-label">Named transaction volume</span>
                      <span className="scenario-script-detail-value">{archiveReport.overview.goal_completion.transaction_completion_pct !== undefined ? `${formatFixed(archiveReport.overview.goal_completion.transaction_completion_pct, 1)}%` : archiveReport.metric_populations?.transaction?.transactions.toLocaleString() ?? 'Unknown'}</span>
                      <span className="capacity-advisory-detail">
                        {archiveReport.overview.goal_completion.configured_max_transactions
                          ? `${archiveReport.overview.goal_completion.achieved_transactions.toLocaleString()} / ${archiveReport.overview.goal_completion.configured_max_transactions.toLocaleString()} transactions`
                          : archiveReport.overview.goal_completion.configured_global_iterations
                            ? `${archiveReport.overview.goal_completion.configured_global_iterations.toLocaleString()} configured global iterations`
                            : `${archiveReport.overview.goal_completion.throughput_missed_intervals || 0} missed throughput intervals`}
                      </span>
                    </div>
                  )}
                  {archiveReport.overview.load_model_goals?.stage_count ? (
                    <div className="scenario-script-detail-card">
                      <span className="scenario-script-detail-label">Staged load</span>
                      <span className="scenario-script-detail-value">{archiveReport.overview.load_model_goals.stage_count}</span>
                      <span className="capacity-advisory-detail">{archiveReport.overview.load_model_goals.staged_groups || 0} group{archiveReport.overview.load_model_goals.staged_groups === 1 ? '' : 's'} · {archiveReport.overview.load_model_goals.once_only_groups || 0} once-only</span>
                    </div>
                  ) : null}
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">Peak active VUsers</span>
                    <span className="scenario-script-detail-value">{archiveReport.overview.peak_active_vusers}</span>
                  </div>
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">Response range</span>
                    <span className="scenario-script-detail-value">{archiveReport.overview.min_response_ms.toFixed(1)} - {archiveReport.overview.max_response_ms.toFixed(1)} ms</span>
                  </div>
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">CPU peak</span>
                    <span className="scenario-script-detail-value">{formatFixed(archiveReport.resource_peaks.cpu_process_pct, 1)}%</span>
                  </div>
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">Memory peak</span>
                    <span className="scenario-script-detail-value">{archiveReport.resource_peaks.mem_process_mb.toFixed(1)} MB</span>
                  </div>
                  <div className="scenario-script-detail-card">
                    <span className="scenario-script-detail-label">Network peak</span>
                    <span className="scenario-script-detail-value">{archiveReport.resource_peaks.net_sent_kbps.toFixed(1)} / {archiveReport.resource_peaks.net_recv_kbps.toFixed(1)} KB/s</span>
                  </div>
				</div>
				{archiveReport.load_level_summaries && archiveReport.load_level_summaries.length > 0 && (
					<div className="tx-section archive-summary-section">
						<div className="archive-section-header archive-section-header-stack">
							<div><h3 className="chart-title">Performance by load level</h3><p className="archive-section-copy">Retained interval evidence for each stepped-ramp group and aggregate load level.</p></div>
						</div>
						<div className="scenario-table-scroll"><table className="tx-table"><thead><tr><th>Group</th><th>Level</th><th>VUsers</th><th>Observed</th><th>Requests</th><th>Errors</th><th>Error rate</th><th>TPS</th><th>P50</th><th>P90</th><th>P95</th><th>P99</th></tr></thead><tbody>
							{archiveReport.load_level_summaries.map(level => <tr key={`${level.group}-${level.stage_index}-${level.target_vusers}`}><td>{level.group === '__total__' ? 'Total' : level.group}</td><td>{level.name}{level.partial ? ' (partial)' : ''}</td><td>{level.target_vusers}</td><td>{formatTimeCompact(level.observed_duration_seconds)}</td><td>{level.requests.toLocaleString()}</td><td>{level.errors.toLocaleString()}</td><td>{formatFixed(level.error_rate_pct, 2)}%</td><td>{formatFixed(level.throughput, 1)}</td><td><PercentileQualityMark quality={level.percentile_quality} />{formatArchiveNumber(level.p50_ms)}</td><td><PercentileQualityMark quality={level.percentile_quality} />{formatArchiveNumber(level.p90_ms)}</td><td><PercentileQualityMark quality={level.percentile_quality} />{formatArchiveNumber(level.p95_ms)}</td><td><PercentileQualityMark quality={level.percentile_quality} />{formatArchiveNumber(level.p99_ms)}</td></tr>)}
						</tbody></table></div>
					</div>
				)}
				</>
              )}

              {showReportCompletenessView && (
                archiveReport.completeness ? (
                  <div className="tx-section archive-summary-section">
                    <div className="archive-section-header archive-section-header-stack">
                      <div>
                        <h3 className="chart-title">Completeness score</h3>
                        <p className="archive-section-copy">Archive coverage score for intervals, telemetry, writer health, and artifact availability.</p>
                      </div>
                      <span className={`archive-chip ${archiveReport.completeness.status === 'incomplete' ? 'danger' : ''}`}>
                        {archiveReport.completeness.score_pct.toFixed(0)}% · {archiveReport.completeness.status.replace(/_/g, ' ')}
                      </span>
                    </div>
                    {archiveReport.completeness.findings && archiveReport.completeness.findings.length > 0 && (
                      <div className="archive-overview-grid">
                        {archiveReport.completeness.findings.map((finding, index) => (
                          <div key={`${finding.dimension}-${index}`} className="scenario-script-detail-card">
                            <span className="scenario-script-detail-label">{finding.dimension.replace(/_/g, ' ')}</span>
                            <span className="scenario-script-detail-value"><span className={`archive-finding-severity ${finding.severity}`}>{finding.severity}</span> · -{finding.penalty.toFixed(0)}</span>
                            <span className="capacity-advisory-detail">{finding.message}</span>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                ) : showStandaloneReportSection ? (
                  <p className="scenario-script-status">Completeness scoring is not available for this archive.</p>
                ) : null
              )}

              {showReportMetadataView && <TelemetryPolicy evidence={archiveReport.telemetry_policy} compact={!deduplicateExecutionMetadata} />}
              {showReportMetadataView && <TelemetryPolicySegmentList segments={archiveReport.telemetry_policy_segments ?? test.telemetry_policy_segments} />}
              {showReportMetadataView && !deduplicateExecutionMetadata && <RunInputsSummary inputs={runInputs} headingLevel={3} className="archive-metadata-summary" />}
              {showReportMetadataView && <LiveTableReportSummary tables={archiveReport.manifest?.provenance?.live_tables} projectTables={archiveReport.manifest?.provenance?.project_live_tables} projectId={archiveReport.manifest?.provenance?.project_id} />}
              {showReportMetadataView && (() => {
                return (
                <section className="archive-metadata-summary" aria-label="Archive metadata summary">
                  <div className="archive-metadata-grid">
                    {compactMetadataPanels.map(panel => (
                      <div key={panel.id} className="archive-metadata-box">
                        <div className="archive-metadata-box-header">
                          <h3>{panel.title}</h3>
                          {panel.status && <span className={`archive-compact-status ${panel.tone}`}>{panel.status}</span>}
                        </div>
                        {panel.description && <p>{panel.description}</p>}
                        <dl className="archive-compact-list">
                          {panel.items.map(item => (
                            <div key={`${panel.id}-${item.label}`} className="archive-compact-row">
                              <dt>{item.label}</dt>
                              <dd>{item.value}</dd>
                            </div>
                          ))}
                        </dl>
                      </div>
                    ))}
                  </div>
                  {/* The archived run's own group and run-level rows (masked), resolved the way it ran, over the script layer its manifest recorded. */}
                  {!deduplicateExecutionMetadata && (
                    <div className="advanced-group-table-wrap archive-effective-runtime">
                      <EffectiveRuntimeSettingsView
                        groups={withManifestScriptConfigs(effectiveRuntimeGroupSources(archiveReport.manifest?.provenance?.groups), manifest?.test_id === archiveReport.manifest?.test_id ? manifest : null)}
                        scenarioRow={archiveReport.manifest?.provenance?.runtime_settings}
                        scenarioRowLabel={RUN_DEFAULT_LABEL}
                        headingLevel={3}
                        showAllToggle
                      />
                    </div>
                  )}
                  {!omitMonitorEvidence && renderMonitorEvidence(archiveReport, false)}
                </section>
                )
              })()}
            </>
          )}

          {view === 'report-monitor-evidence' && renderMonitorEvidence(archiveReport, true)}
          {view === 'report-soap-faults' && (soapFaultCodeEntries.length > 0 || soapFaultCategoryEntries.length > 0 || soapFaultTimelineEntries.length > 0) && (
            <div className="tx-section archive-summary-section">{renderSoapFaults()}</div>
          )}

          {showLoadImpactView && (
              <LoadImpactHeatmap
                runId={test.id}
                points={loadImpactData}
                loading={loadImpactLoading}
                error={loadImpactError}
                onCellInspect={onLoadImpactCellInspect}
                title="Load impact"
                subtitle="Archived performance and resource response grouped by active VUser load."
                emptyMessage="Load impact appears when archived interval summaries or resource samples include active VUser data."
              />
          )}

          {(showReportErrorPatternsView || showReportBrowserSummaryView || showReportBrowserResourcesView || showReportAssetsView || showReportProfilesView || showReportSummaryTimelineView || showReportAnalysisView) && (
            <>
              {showReportErrorPatternsView && (
                archiveReport.error_patterns && archiveReport.error_patterns.length > 0 ? (
                  <div className="tx-section archive-summary-section">
                    <div className="archive-section-header">
                      <div>
                        <h3 className="chart-title">Error patterns</h3>
                        <p className="archive-section-copy">Whole-run failures across all populations, independent of the selected metric population. The first retained snapshot is preserved for each cluster.</p>
                      </div>
                    </div>
                    <div className="table-viewport-wrap">
                      <table className="tx-table" data-table-pagination="off">
                        <thead>
                          <tr>
                            <th>Pattern</th>
                            <th>Occurrences</th>
                            <th>First seen</th>
                            <th>Latest seen</th>
                            <th>Actions</th>
                            <th>Snapshot</th>
                          </tr>
                        </thead>
                        <tbody>
                          {archiveReport.error_patterns.map(pattern => {
                            const explained = errorPatternHypotheses?.(pattern) || []
                            return (
                            <tr key={`${pattern.signature}-${pattern.first_seen}`} id={rcaErrorPatternAnchor(pattern.signature)}>
                              <td className="tx-name">{pattern.sample}{explained.length > 0 && <span className="rca-pattern-explained">{explained.map(h => onOpenHypothesis
                                ? <button key={h.id} type="button" className="btn btn-sm btn-ghost" onClick={() => onOpenHypothesis(h.id)}>Explained by #{h.rank} {h.title}</button>
                                : <span key={h.id}>Explained by #{h.rank} {h.title}</span>)}</span>}</td>
                              <td>{pattern.count}</td>
                              <td>{formatArchiveTimestamp(pattern.first_seen)}</td>
                              <td>{formatArchiveTimestamp(pattern.latest_seen)}</td>
                              <td>{pattern.actions && pattern.actions.length > 0 ? pattern.actions.join(', ') : MISSING_VALUE}</td>
                              <td>{pattern.snapshot ? 'retained' : MISSING_VALUE}</td>
                            </tr>
                            )
                          })}
                        </tbody>
                      </table>
                    </div>
                  </div>
                ) : showStandaloneReportSection ? (
                  <p className="scenario-script-status">No grouped error patterns were captured for this archive.</p>
                ) : null
              )}

          {showReportBrowserSummaryView && (
            <>
            {archiveReport.overview.browser ? renderBrowserSummary(
              archiveReport.overview.browser,
              archiveReport.browser_by_device,
              archiveReport.browser_by_platform,
              archiveReport.browser_by_engine,
              browserBreakdown,
              setBrowserBreakdown,
            ) : showStandaloneReportSection ? (
              <p className="scenario-script-status">Browser metrics were not captured for this archive.</p>
            ) : null}
            {(archiveReport.browser_documents != null || archiveReport.browser_document_evidence !== undefined || archiveReport.overview.browser || showStandaloneReportSection) &&
              <BrowserDocumentEvidencePanel authoredPages={archiveReport.browser_authored_pages} summary={archiveReport.browser_documents} observations={archiveReport.browser_document_evidence}
                summaryMode="archive-latest" observationsTruncated={archiveReport.browser_document_evidence_truncated} softNavigation={archiveReport.browser_soft_navigation} />}
            {archiveReport.browser_iterations && archiveReport.browser_iterations.length > 0 && <BrowserIterationTable rows={archiveReport.browser_iterations} />}
            {archiveReport.salesforce_ept && archiveReport.salesforce_ept.length > 0 && <SalesforceEPTTable rows={archiveReport.salesforce_ept} />}
            {archiveReport.aura_parity && archiveReport.aura_parity.length > 0 && <AuraParityTable rows={archiveReport.aura_parity} />}
            {archiveReport.browser_evidence_withheld && archiveReport.browser_evidence_withheld.length > 0 && <BrowserEvidenceWithheldTable rows={archiveReport.browser_evidence_withheld} />}
            {archiveReport.browser_version_skews && archiveReport.browser_version_skews.length > 0 && <BrowserVersionSkewTable rows={archiveReport.browser_version_skews} />}
            {archiveReport.device_sessions && archiveReport.device_sessions.length > 0 && <DeviceSessionsTable rows={archiveReport.device_sessions} omitted={archiveReport.device_sessions_omitted} stale={archiveReport.device_sessions_stale} />}
            {archiveReport.aura_actions && archiveReport.aura_actions.length > 0 && <AuraActionRollupTable rows={archiveReport.aura_actions} />}
            </>
          )}

          {showReportBrowserResourcesView && (
            <>
              {archiveReport.browser_resources && archiveReport.browser_resources.length > 0 ? (
                <BrowserResourceEvidence resources={archiveReport.browser_resources} />
              ) : showStandaloneReportSection && !embedded ? (
                <p className="scenario-script-status">No resource preview was retained in this report.</p>
              ) : null}
              <ArchiveResourceInspectorDisclosure hasArchive={hasArchive} test={test} report={archiveReport} />
            </>
          )}

          {showReportAssetsView && (
            <div className="archive-artifact-row">
              {(onDownloadBundle || hideReportExports) && (
                <div className="archive-artifact-group">
                  <span className="archive-artifact-label">Bundle &amp; report JSON</span>
                  {onDownloadBundle && (
                    <button className="btn btn-secondary btn-sm" type="button" onClick={onDownloadBundle}>
                      Download evidence bundle
                    </button>
                  )}
                  {hideReportExports && (
                    <DesktopApiResourceLink className="btn btn-secondary btn-sm" href={buildArchiveReportHref(test.id, undefined, undefined, true)} filename={`${test.id}-report.json`}>
                      Download report data JSON
                    </DesktopApiResourceLink>
                  )}
                </div>
              )}
              {archiveReport.manifest?.csv_exports?.map(exported => <div className="archive-artifact-group" key={`${exported.group}:${exported.id}`}><span className="archive-artifact-label">{exported.group} · {exported.rows} rows</span>{exported.status === 'complete' ? <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(exported.file_name)}>Download {exported.file_name}</button> : <p role="status">{exported.file_name}: incomplete — {exported.error}</p>}</div>)}
              {archiveReport.overview.browser && (
                <div className="archive-artifact-group">
                  <span className="archive-artifact-label">Browser</span>
                  <button className="btn btn-secondary btn-sm" onClick={onDownloadBrowserDiagnostics}>
                    Download browser diagnostics ZIP
                  </button>
                </div>
              )}
              {!hideReportExports && <div className="archive-artifact-group">
                <span className="archive-artifact-label">Report</span>
                <DesktopApiResourceLink
                  className="btn btn-secondary btn-sm"
                  href={buildReportHref(test.id)}
                  target="_blank"
                  rel="noreferrer"
                  mode="open"
                  filename={`${test.id}-report.html`}>
                  Download report
                </DesktopApiResourceLink>
                <DesktopApiResourceLink
                  className="btn btn-secondary btn-sm"
                  href={buildArchiveReportHref(test.id, undefined, undefined, true)}
                  target="_blank"
                  rel="noreferrer"
                  filename={`${test.id}-report.json`}
                >
                  Download report JSON
                </DesktopApiResourceLink>
                {archiveReport.report_profiles?.map(profile => (
                  <DesktopApiResourceLink
                    key={profile.id}
                    className="btn btn-secondary btn-sm"
                    href={buildReportHref(test.id, profile.id)}
                    target="_blank"
                    rel="noreferrer"
                    title={profile.description}
                    mode="open"
                    filename={`${test.id}-${profile.id}-report.html`}
                  >
                    {profile.label}
                  </DesktopApiResourceLink>
                ))}
              </div>}
              <div className="archive-artifact-group">
                <span className="archive-artifact-label">JSONL</span>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.transactions_file || 'transactions.jsonl')}>
                  Download transactions JSONL
                </button>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.resource_samples_file || 'resources.jsonl')}>
                  Download resources JSONL
                </button>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.interval_summaries_file || 'interval_summaries.jsonl')}>
                  Download summaries JSONL
                </button>
              </div>
              <div className="archive-artifact-group">
                <span className="archive-artifact-label">Parquet</span>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.transactions_parquet_file || 'transactions.parquet')}>
                  Download transactions Parquet
                </button>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.resource_samples_parquet_file || 'resources.parquet')}>
                  Download resources Parquet
                </button>
                <button className="btn btn-secondary btn-sm" onClick={() => onDownloadArchiveArtifact(archiveReport.manifest?.interval_summaries_parquet_file || 'interval_summaries.parquet')}>
                  Download summaries Parquet
                </button>
              </div>
            </div>
          )}

          {view === 'report-summary-timeline' && !hideReportExports && archiveReport && <><PrometheusArchiveEvidence report={archiveReport} testId={test.id} history={loadImpactData} /><ElasticArchiveEvidence report={archiveReport} testId={test.id} history={loadImpactData} hideDuplicateFileDownloads={Boolean(archiveReport.manifest?.monitor_coverage?.some(source => source.appdynamics || source.dynatrace) || (archiveReport.monitor_diagnostics || []).length > 0)} /><MonitorArchiveEvidence report={archiveReport} testId={test.id} history={loadImpactData} /></>}
          {showReportSummaryTimelineView && (
            summaryTimelineEntriesAll.length > 0 ? (
              <div className="tx-section archive-summary-section">
                <div className="archive-section-header archive-section-header-stack">
                  <div>
                    {!embedded && <h3 className="chart-title">Summary timeline</h3>}
                    <p className="archive-section-copy">Archived interval snapshots for throughput, latency, and error progression across the run.</p>
                  </div>
                  <div className="archive-filter-bar">
                    <span className="archive-chip">{summaryTimelineEntriesAll.length} intervals</span>
                    {summaryTimelineErrorCount > 0 && (
                      <label className="archive-checkbox">
                        <input
                          type="checkbox"
                          checked={summaryTimelineErrorsOnly}
                          onChange={(event) => { setSummaryTimelineErrorsOnly(event.target.checked) }}
                        />
                        Errors only ({summaryTimelineErrorCount})
                      </label>
                    )}
                  </div>
                </div>
                {summaryTimelineFiltered.length === 0 ? (
                  <p className="scenario-script-status">No intervals with errors.</p>
                ) : (
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th scope="col">Bucket</th>
                          <th scope="col">Active VUsers</th>
                          <th scope="col">TPS</th>
                          <th scope="col">P95 (ms)</th>
                          <th scope="col">Error rate</th>
                          <th scope="col">Total tx</th>
                          <th scope="col">Total errors</th>
                        </tr>
                      </thead>
                      <tbody>
                        {summaryTimelineFiltered.map((point) => (
                          <tr key={point.timestamp} className={point.total_errors > 0 ? 'archive-error-row' : ''}>
                            <td className="tx-name">{formatArchiveBucketTimestamp(point.timestamp)}</td>
                            <td>{point.active_vusers}</td>
                            <td>{point.tps.toFixed(1)}</td>
                            <td>{hasNoResponseTime(point) ? 'Not timed' : `${point.p95_ms.toFixed(1)} ms`}</td>
                            <td className={point.error_pct > 0 ? 'error-cell' : ''}>{formatFixed(point.error_pct, 2)}%</td>
                            <td>{point.total_transactions}</td>
                            <td className={point.total_errors > 0 ? 'error-cell' : ''}>{point.total_errors}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            ) : showStandaloneReportSection ? (
              <p className="scenario-script-status">No summary timeline intervals were archived for this run.</p>
            ) : null
          )}

              {showReportAnalysisView && showArchiveAnalysis && (
                <div className="tx-section archive-summary-section archive-analysis-section" data-testid="archive-analysis-section">
                  <div className="archive-section-header archive-section-header-stack">
                    <div>
                      {!embedded && <h3 className="chart-title">Archive analysis</h3>}
                      <p className="archive-section-copy">
                        Merged graph and filtered transaction path evidence from the archived run.
                        {onSelectAnalysisNode ? ' Select any node or link to inspect full identifiers and latency percentiles in Details.' : ''}
                      </p>
                    </div>
                    <div className="archive-filter-bar">
                      {archiveAnalysis && (
                        <>
                          <span className="archive-chip">{archiveAnalysis.graph.nodes.length} nodes</span>
                          <span className="archive-chip">{archiveAnalysis.graph.edges.length} link{archiveAnalysis.graph.edges.length === 1 ? '' : 's'}</span>
                          {archiveAnalysis.baseline_id && <span className="archive-chip">Baseline {archiveAnalysis.baseline_id}</span>}
                        </>
                      )}
                      {(archiveAnalysisNodes.length > 0 || archiveAnalysisEdges.length > 0) && (
                        <>
                          <input
                            className="archive-column-filter-input archive-analysis-search"
                            type="search"
                            autoComplete="off"
                            placeholder="Filter nodes or links…"
                            aria-label="Filter execution path nodes and links"
                            value={analysisSearch}
                            onChange={event => setAnalysisSearch(event.target.value)}
                          />
                          <select
                            className="archive-filter-select"
                            aria-label="Filter execution path by type"
                            value={analysisKindFilter}
                            onChange={event => setAnalysisKindFilter(event.target.value)}
                          >
                            <option value="all">All types</option>
                            {analysisKinds.map(kind => (
                              <option key={kind} value={kind}>{formatArchiveAnalysisKind(kind)}</option>
                            ))}
                          </select>
                          {analysisHasErrors && (
                            <label className="archive-checkbox">
                              <input
                                type="checkbox"
                                checked={analysisErrorsOnly}
                                onChange={event => setAnalysisErrorsOnly(event.target.checked)}
                              />
                              Errors only
                            </label>
                          )}
                          <div className="archive-analysis-view-toggle" role="group" aria-label="Execution path tables">
                            {(['both', 'nodes', 'links'] as const).map(mode => (
                              <button
                                key={mode}
                                type="button"
                                className={`btn btn-sm ${analysisSubView === mode ? 'btn-secondary' : 'btn-ghost'}`}
                                aria-pressed={analysisSubView === mode}
                                onClick={() => setAnalysisSubView(mode)}
                              >
                                {mode === 'both' ? 'Both' : mode === 'nodes' ? `Nodes (${filteredAnalysisNodes.length})` : `Links (${filteredAnalysisEdges.length})`}
                              </button>
                            ))}
                          </div>
                        </>
                      )}
                    </div>
                  </div>

                  {archiveAnalysisError && <p className="scenario-script-status error">{archiveAnalysisError}</p>}
                  {archiveAnalysisLoading && <p className="scenario-script-status">Loading archive analysis…</p>}

                  {!archiveAnalysisLoading && archiveAnalysis && archiveAnalysisNodes.length === 0 && archiveAnalysisEdges.length === 0 ? (
                    <p className="scenario-script-status">No archive analysis graph loaded for current filters.</p>
                  ) : null}

                  {archiveAnalysis && (archiveAnalysisNodes.length > 0 || archiveAnalysisEdges.length > 0) && (
                    <div className="archive-analysis-grid">
                      {analysisSubView !== 'links' && (
                        <div className="archive-analysis-panel">
                          <div className="archive-section-header archive-subsection-header">
                            <div>
                              <h3 className="chart-title">Graph nodes</h3>
                            </div>
                          </div>
                          {filteredAnalysisNodes.length === 0 ? (
                            <p className="scenario-script-status">No graph nodes match the current filters.</p>
                          ) : (
                            <div className="table-viewport-wrap">
                              <table className={`tx-table archive-analysis-table${archiveAnalysisHasBaseline ? ' has-baseline' : ''}`} data-testid="archive-analysis-nodes" data-table-pagination="off">
                                <colgroup>
                                  <col className="archive-analysis-col-kind" />
                                  <col className="archive-analysis-col-label" />
                                  <col className="archive-analysis-col-stats" />
                                  {archiveAnalysisHasBaseline && <col className="archive-analysis-col-stats" />}
                                </colgroup>
                                <thead>
                                  <tr>
                                    <th scope="col">Type</th>
                                    <th scope="col">Node</th>
                                    <th scope="col" className="archive-analysis-stats-cell">Current</th>
                                    {archiveAnalysisHasBaseline && <th scope="col" className="archive-analysis-stats-cell">Baseline</th>}
                                  </tr>
                                </thead>
                                <tbody>
                                  {filteredAnalysisNodes.map(node => {
                                    const currentStats = archiveAnalysisCurrentStats(node.runs, test.id)
                                    const baselineStats = archiveAnalysisBaselineStats(node.runs, test.id)
                                    const isSelected = selectedAnalysisItem?.kind === 'node' && selectedAnalysisItem.id === node.id
                                    const selectable = Boolean(onSelectAnalysisNode)
                                    return (
                                      <tr
                                        key={node.id}
                                        className={[selectable && 'archive-analysis-row-interactive', isSelected && 'is-selected'].filter(Boolean).join(' ')}
                                        onClick={selectable ? event => {
                                          if ((event.target as HTMLElement).closest('button, a')) return
                                          onSelectAnalysisNode?.(node)
                                        } : undefined}
                                      >
                                        <td><span className="archive-analysis-kind">{formatArchiveAnalysisKind(node.kind)}</span></td>
                                        <td className="tx-name">
                                          {selectable ? (
                                            <button
                                              type="button"
                                              className="archive-analysis-row-select-btn"
                                              aria-pressed={isSelected}
                                              onClick={() => onSelectAnalysisNode?.(node)}
                                            >
                                              {renderArchiveAnalysisIdentifier(node.label)}
                                            </button>
                                          ) : renderArchiveAnalysisIdentifier(node.label)}
                                        </td>
                                        <td className="archive-analysis-stats-cell">{renderArchiveAnalysisStatsCell(currentStats)}</td>
                                        {archiveAnalysisHasBaseline && <td className="archive-analysis-stats-cell">{renderArchiveAnalysisStatsCell(baselineStats)}</td>}
                                      </tr>
                                    )
                                  })}
                                </tbody>
                              </table>
                            </div>
                          )}
                        </div>
                      )}

                      {analysisSubView !== 'nodes' && (
                        <div className="archive-analysis-panel">
                          <div className="archive-section-header archive-subsection-header">
                            <div>
                              <h3 className="chart-title">Graph links</h3>
                            </div>
                          </div>
                          {filteredAnalysisEdges.length === 0 ? (
                            <p className="scenario-script-status">No graph links match the current filters.</p>
                          ) : (
                            <div className="table-viewport-wrap">
                              <table className={`tx-table archive-analysis-table${archiveAnalysisHasBaseline ? ' has-baseline' : ''}`} data-testid="archive-analysis-edges" data-table-pagination="off">
                                <colgroup>
                                  <col className="archive-analysis-col-edge-kind" />
                                  <col className="archive-analysis-col-endpoint" />
                                  <col className="archive-analysis-col-endpoint" />
                                  <col className="archive-analysis-col-stats" />
                                  {archiveAnalysisHasBaseline && <col className="archive-analysis-col-stats" />}
                                </colgroup>
                                <thead>
                                  <tr>
                                    <th scope="col">Link</th>
                                    <th scope="col">From</th>
                                    <th scope="col">To</th>
                                    <th scope="col" className="archive-analysis-stats-cell">Current</th>
                                    {archiveAnalysisHasBaseline && <th scope="col" className="archive-analysis-stats-cell">Baseline</th>}
                                  </tr>
                                </thead>
                                <tbody>
                                  {filteredAnalysisEdges.map(edge => {
                                    const currentStats = archiveAnalysisCurrentStats(edge.runs, test.id)
                                    const baselineStats = archiveAnalysisBaselineStats(edge.runs, test.id)
                                    const fromNode = archiveAnalysisNodeByID.get(edge.from)
                                    const toNode = archiveAnalysisNodeByID.get(edge.to)
                                    const isSelected = selectedAnalysisItem?.kind === 'edge' && selectedAnalysisItem.id === edge.id
                                    const selectable = Boolean(onSelectAnalysisEdge)
                                    return (
                                      <tr
                                        key={edge.id}
                                        className={[selectable && 'archive-analysis-row-interactive', isSelected && 'is-selected'].filter(Boolean).join(' ')}
                                        onClick={selectable ? event => {
                                          if ((event.target as HTMLElement).closest('button, a')) return
                                          onSelectAnalysisEdge?.(edge)
                                        } : undefined}
                                      >
                                        <td><span className="archive-analysis-kind">{formatArchiveAnalysisKind(edge.kind)}</span></td>
                                        <td className="tx-name">
                                          {selectable ? (
                                            <button
                                              type="button"
                                              className="archive-analysis-row-select-btn"
                                              aria-pressed={isSelected}
                                              aria-label={`${formatArchiveAnalysisKind(edge.kind)}: ${fromNode?.label || edge.from} to ${toNode?.label || edge.to}`}
                                              onClick={() => onSelectAnalysisEdge?.(edge)}
                                            >
                                              {renderArchiveAnalysisIdentifier(fromNode?.label || edge.from)}
                                            </button>
                                          ) : renderArchiveAnalysisIdentifier(fromNode?.label || edge.from)}
                                        </td>
                                        <td className="tx-name">{renderArchiveAnalysisIdentifier(toNode?.label || edge.to)}</td>
                                        <td className="archive-analysis-stats-cell">{renderArchiveAnalysisStatsCell(currentStats)}</td>
                                        {archiveAnalysisHasBaseline && <td className="archive-analysis-stats-cell">{renderArchiveAnalysisStatsCell(baselineStats)}</td>}
                                      </tr>
                                    )
                                  })}
                                </tbody>
                              </table>
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  )}

                  {!hideReportExports && archiveAnalysis && archiveAnalysis.transactions.length > 0 && (
                    <div className="archive-analysis-drilldown">
                      <div className="archive-section-header archive-subsection-header">
                        <div>
                          <h3 className="chart-title">Analysis drill-down</h3>
                        </div>
                        <span className="archive-chip">
                          {archiveAnalysis.total > 0 ? `${archiveAnalysis.offset + 1}-${archiveAnalysis.offset + archiveAnalysis.transactions.length} of ${archiveAnalysis.total}` : '0 events'}
                        </span>
                      </div>
                      <div className="archive-events-table-wrap">
                        <table className="tx-table archive-analysis-table" data-testid="archive-analysis-drilldown" data-table-pagination="off">
                          <thead>
                            <tr>
                              <th>Time</th>
                              <th>Action</th>
                              <th>Dependency</th>
                              <th>Path</th>
                              <th>Status</th>
                              <th>Duration</th>
                            </tr>
                          </thead>
                          <tbody>
                            {archiveAnalysis.transactions.map(row => (
                              <tr key={`${row.run_id}-${row.index}-${row.timestamp}`} className={!row.success ? 'archive-error-row' : ''}>
                                <td className="archive-time-cell">{formatArchiveTime(row.timestamp)}</td>
                                <td className="tx-name">{row.action_name || row.source_action || MISSING_VALUE}</td>
                                <td>{formatArchiveAnalysisDependency(row)}</td>
                                <td className="archive-analysis-path">{formatArchiveAnalysisPath(row)}</td>
                                <td className={row.success ? '' : 'error-cell'}>{row.status_code || (row.success ? 'OK' : 'ERR')}</td>
                                <td>{row.duration_ms.toFixed(1)} ms</td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    </div>
                  )}
                </div>
              )}
              {showReportAnalysisView && !showArchiveAnalysis && showStandaloneReportSection && (
                <p className="scenario-script-status">Archive analysis is not available for this run.</p>
              )}
            </>
          )}

          {(showActionSummaryView || showTransactionsView) && (
            <div className={`archive-report-layout ${showActionSummaryView && showTransactionsView ? '' : 'single-view'}`}>
              {showActionSummaryView && (
                <div className="tx-section archive-action-section">
              {!omitPrimaryActionTable && (
                <>
                  <div className="archive-section-header">
                    <div>
                      <h3 className="chart-title">{archivePopulation === 'transaction' ? 'Named transaction summary' : archivePopulation === 'unknown' ? 'Unclassified record summary' : 'Action summary'}</h3>
                      <p className="archive-section-copy">Archived {archivePopulation === 'transaction' ? 'named transaction' : archivePopulation === 'unknown' ? 'unclassified record' : 'request / action'} totals · {archiveActionEntries.length.toLocaleString()} {archivePopulation === 'transaction' ? (archiveActionEntries.length === 1 ? 'transaction' : 'transactions') : archivePopulation === 'unknown' ? (archiveActionEntries.length === 1 ? 'record name' : 'record names') : (archiveActionEntries.length === 1 ? 'action' : 'actions')}.</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th>Action</th>
                          <th>Count</th>
                          <th>Error count</th>
                          <th>Error rate</th>
                          <th>Avg (ms)</th>
                          <th>P50 (ms)</th>
                          <th>P90 (ms)</th>
                          <th>P95 (ms)</th>
                          <th>P99 (ms)</th>
                          <th>Max (ms)</th>
                        </tr>
                      </thead>
                      <tbody>
                        {archiveActionEntries.map(([name, stats]) => (
                          <tr key={name}>
                            <td className="tx-name">{name}</td>
                            <td>{formatArchiveCount(stats.transactions)}</td>
                            <td className={(stats.errors || 0) > 0 ? 'error-cell' : ''}>{formatArchiveCount(stats.errors)}</td>
                            <td>{formatArchivePercent(stats.error_pct)}</td>
                            <td>{formatMsValue(stats.avg_response_ms)}</td>
                            <td><PercentileQualityMark quality={stats.percentile_quality} value={stats.p50_ms} />{formatMsValue(stats.p50_ms)}</td>
                            <td><PercentileQualityMark quality={stats.percentile_quality} value={stats.p90_ms} />{formatMsValue(stats.p90_ms)}</td>
                            <td><PercentileQualityMark quality={stats.percentile_quality} value={stats.p95_ms} />{formatMsValue(stats.p95_ms)}</td>
                            <td><PercentileQualityMark quality={stats.percentile_quality} value={stats.p99_ms} />{formatMsValue(stats.p99_ms)}</td>
                            <td>{formatMsValue(stats.max_response_ms)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}

              {archivePopulation !== 'transaction' && soapOperationEntries.length > 0 && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">SOAP operation summary</h3>
                      <p className="archive-section-copy">Archived totals grouped by extracted SOAP operation tags.</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th scope="col">Operation</th>
                          <th scope="col">Count</th>
                          <th scope="col">Errors</th>
                          <th scope="col">Error rate</th>
                          <th scope="col">Avg (ms)</th>
                          <th scope="col">Max (ms)</th>
                        </tr>
                      </thead>
                      <tbody>
                        {soapOperationEntries.map(([name, stats]) => (
                          <tr key={name}>
                            <td className="tx-name">{name}</td>
                            <td>{formatArchiveCount(stats.transactions)}</td>
                            <td className={(stats.errors || 0) > 0 ? 'error-cell' : ''}>{formatArchiveCount(stats.errors)}</td>
                            <td>{formatArchivePercent(stats.error_pct)}</td>
                            <td>{formatArchiveNumber(stats.avg_response_ms)}</td>
                            <td>{formatArchiveNumber(stats.max_response_ms)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}

              {regionEntries.length > 0 && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">Region summary</h3>
                      <p className="archive-section-copy">Archived response time and errors grouped by the generator region that produced each transaction.</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-testid="archive-by-region" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th scope="col">Region</th>
                          <th scope="col">Count</th>
                          <th scope="col">Errors</th>
                          <th scope="col">Error rate</th>
                          <th scope="col">Avg (ms)</th>
                          <th scope="col">Max (ms)</th>
                        </tr>
                      </thead>
                      <tbody>
                        {regionEntries.map(([name, stats]) => (
                          <tr key={name}>
                            <td className="tx-name">{name}</td>
                            <td>{formatArchiveCount(stats.transactions)}</td>
                            <td className={(stats.errors || 0) > 0 ? 'error-cell' : ''}>{formatArchiveCount(stats.errors)}</td>
                            <td>{formatArchivePercent(stats.error_pct)}</td>
                            <td>{formatArchiveNumber(stats.avg_response_ms)}</td>
                            <td>{formatArchiveNumber(stats.max_response_ms)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}

              {networkProfileEntries.length > 0 && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">Network profile summary</h3>
                      <p className="archive-section-copy">Archived response time and errors grouped by the assigned network condition (population mix).</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-testid="archive-by-network-profile" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th scope="col">Profile</th>
                          <th scope="col">Count</th>
                          <th scope="col">Errors</th>
                          <th scope="col">Error rate</th>
                          <th scope="col">Avg (ms)</th>
                          <th scope="col">Max (ms)</th>
                        </tr>
                      </thead>
                      <tbody>
                        {networkProfileEntries.map(([name, stats]) => (
                          <tr key={name}>
                            <td className="tx-name">{name}</td>
                            <td>{formatArchiveCount(stats.transactions)}</td>
                            <td className={(stats.errors || 0) > 0 ? 'error-cell' : ''}>{formatArchiveCount(stats.errors)}</td>
                            <td>{formatArchivePercent(stats.error_pct)}</td>
                            <td>{formatArchiveNumber(stats.avg_response_ms)}</td>
                            <td>{formatArchiveNumber(stats.max_response_ms)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}

              {!omitSoapFaults && renderSoapFaults()}

              {!omitSoapPayloadTrend && (soapOperationEntries.length > 0 || soapPayloadTimelineEntries.some(bucket => (bucket.avg_envelope_overhead_kb || 0) > 0)) && soapPayloadTimelineEntries.length > 0 && (
                <>
                  <div className="archive-section-header archive-subsection-header">
                    <div>
                      <h3 className="chart-title">SOAP payload trend</h3>
                      <p className="archive-section-copy">Minute buckets of archived SOAP payload sizes, highlighting average wire sizes and XML envelope overhead to spot bloat.</p>
                    </div>
                  </div>
                  <div className="table-viewport-wrap">
                    <table className="tx-table" data-table-pagination="off">
                      <thead>
                        <tr>
                          <th>Bucket</th>
                          <th>Samples</th>
                          <th>Avg request</th>
                          <th>Avg response</th>
                          <th>Avg XML overhead</th>
                          <th>Max XML overhead</th>
                        </tr>
                      </thead>
                      <tbody>
                        {soapPayloadTimelineEntries.map((bucket) => (
                          <tr key={bucket.timestamp}>
                            <td className="tx-name">{formatArchiveBucketTimestamp(bucket.timestamp)}</td>
                            <td>{bucket.samples}</td>
                            <td>{formatBrowserMetric(bucket.avg_request_payload_kb, ' KB', 2)}</td>
                            <td>{formatBrowserMetric(bucket.avg_response_payload_kb, ' KB', 2)}</td>
                            <td>{formatBrowserMetric(bucket.avg_envelope_overhead_kb, ' KB', 2)}</td>
                            <td>{formatBrowserMetric(bucket.max_envelope_overhead_kb, ' KB', 2)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
                </div>
              )}

              {showTransactionsView && (
                <div className="tx-section archive-drilldown-section">
              <div className="archive-section-header archive-section-header-stack">
                <div>
                  {/* Embedded in the Run Results Events card, which carries the title. */}
                  {!embedded && <h3 className="chart-title">Transaction drill-down</h3>}
                  <p className="archive-section-copy">Sample archived events for the selected {archivePopulation === 'transaction' ? 'named transaction' : archivePopulation === 'unknown' ? 'unclassified legacy record' : 'request / action'}.</p>
                </div>
                <div className="archive-filter-bar">
                  {archiveActionEntries.length > 20 && (
                    <input
                      className="archive-column-filter-input"
                      type="search" autoComplete="off"
                      placeholder={`Find among ${archiveActionEntries.length}`}
                      aria-label={archivePopulation === 'transaction' ? 'Find a named transaction' : 'Find an action'}
                      value={archiveActionQuery}
                      onChange={(event) => setArchiveActionQuery(event.target.value)}
                      onKeyDown={(event) => {
                        // Typing narrows the list; Enter opens the first match. Selecting per
                        // keystroke would load a different drill-down on every letter.
                        if (event.key !== 'Enter') return
                        event.preventDefault()
                        const query = archiveActionQuery.trim().toLowerCase()
                        const first = archiveActionEntries.find(([name]) => name.toLowerCase().includes(query))
                        if (query && first && first[0] !== selectedArchiveAction) onSelectedArchiveActionChange(first[0])
                      }}
                    />
                  )}
                  <select
                    className="archive-action-select"
                    aria-label={archivePopulation === 'transaction' ? 'Archived named transaction' : 'Archived action'}
                    value={selectedArchiveAction}
                    onChange={(event) => onSelectedArchiveActionChange(event.target.value)}
                  >
                    {archiveActionEntries.length > 0 && (
                      <option value="">All {archivePopulation === 'transaction' ? 'named transactions' : 'actions'}</option>
                    )}
                    {archiveActionEntries
                      .filter(([name]) => name === selectedArchiveAction || !archiveActionQuery.trim() || name.toLowerCase().includes(archiveActionQuery.trim().toLowerCase()))
                      .map(([name]) => (
                        <option key={name} value={name}>{name}</option>
                      ))}
                  </select>
                  {archivePopulation !== 'transaction' && soapOperationEntries.length > 0 && (
                    <select
                      className="archive-action-select archive-filter-select"
                      aria-label="Archived SOAP operation"
                    value={selectedArchiveSOAPOperation}
                      onChange={(event) => onSelectedArchiveSOAPOperationChange(event.target.value)}
                    >
                      <option value="">All SOAP operations</option>
                      {soapOperationEntries.map(([name]) => (
                        <option key={name} value={name}>{name}</option>
                      ))}
                    </select>
                  )}
                  <select
                    className="archive-action-select archive-filter-select"
                    aria-label="Archived group"
                    value={selectedArchiveGroup}
                    onChange={(event) => onSelectedArchiveGroupChange(event.target.value)}
                  >
                    <option value="">All groups</option>
                    {archiveGroups.map((group) => (
                      <option key={group} value={group}>{group}</option>
                    ))}
                  </select>
                  <label className="archive-checkbox">
                    <input
                      type="checkbox"
                      checked={archiveErrorsOnly}
                      onChange={(event) => onArchiveErrorsOnlyChange(event.target.checked)}
                    />
                    Errors only
                  </label>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    aria-expanded={showDimensionFilters}
                    onClick={() => setDimensionFiltersOpen(prev => !prev)}
                  >
                    {showDimensionFilters ? 'Hide dimensions' : 'More dimensions'}
                  </button>
                </div>
                {showDimensionFilters && (
				<div className="archive-filter-bar archive-dimension-filter-bar" aria-label="Transaction dimensions">
					<input className="archive-column-filter-input" type="search" autoComplete="off" placeholder="Region" aria-label="Filter transactions by region" value={archiveTransactionFilters.region} onChange={(event) => onArchiveTransactionFilterChange('region', event.target.value)} />
					<input className="archive-column-filter-input" type="search" autoComplete="off" placeholder="Network profile" aria-label="Filter transactions by network profile" value={archiveTransactionFilters.networkProfile} onChange={(event) => onArchiveTransactionFilterChange('networkProfile', event.target.value)} />
					<input className="archive-column-filter-input" type="search" autoComplete="off" placeholder="Source transaction" aria-label="Filter transactions by source transaction" value={archiveTransactionFilters.sourceTransaction} onChange={(event) => onArchiveTransactionFilterChange('sourceTransaction', event.target.value)} />
					<input className="archive-column-filter-input" type="search" autoComplete="off" placeholder="Hierarchy" aria-label="Filter transactions by hierarchy" value={archiveTransactionFilters.hierarchy} onChange={(event) => onArchiveTransactionFilterChange('hierarchy', event.target.value)} />
					<select className="archive-action-select archive-filter-select" aria-label="Filter transactions by phase" value={archiveTransactionFilters.phase} onChange={(event) => onArchiveTransactionFilterChange('phase', event.target.value)}>
						<option value="">All phases</option><option value="init">Init</option><option value="action">Action</option><option value="teardown">Teardown</option>
					</select>
					<select className="archive-action-select archive-filter-select" aria-label="Filter transactions by retained detail" value={archiveTransactionFilters.detail} onChange={(event) => onArchiveTransactionFilterChange('detail', event.target.value)}>
						<option value="">All detail states</option><option value="true">Has detail</option><option value="false">No detail</option>
					</select>
				</div>
                )}
              </div>

              {selectedActionStats && (
                <div className="archive-drilldown-stats">
                  <span className="archive-drilldown-stat">{formatArchiveCount(selectedActionStats.transactions)} total</span>
                  <span className="archive-drilldown-stat-sep" />
                  <span className={`archive-drilldown-stat${(selectedActionStats.errors || 0) > 0 ? ' danger' : ''}`}>{formatArchivePercent(selectedActionStats.error_pct)} errors</span>
                  <span className="archive-drilldown-stat-sep" />
                  <span className="archive-drilldown-stat">avg {formatArchiveNumber(selectedActionStats.avg_response_ms)} ms</span>
                  <span className="archive-drilldown-stat-sep" />
                  <span className="archive-drilldown-stat">max {formatArchiveNumber(selectedActionStats.max_response_ms)} ms</span>
                </div>
              )}

              <div className="archive-pagination-bar">
                <span className="archive-pagination-copy">
                  {archiveTransactionsLoading && archiveTransactions.length === 0
                    ? 'Loading events…'
                    : archiveTransactionsTotal > 0
                      ? `${archiveTransactions.length.toLocaleString()} of ${archiveTransactionsTotal.toLocaleString()} archived events${archiveTransactionsLoading ? ' · Loading more…' : ''}`
                      : 'No archived events'}
                </span>
              </div>
              {!archiveTransactionsLoading && archiveTransactions.length === 0 ? (
                <p className="scenario-script-status">No archived transactions loaded for this action.</p>
              ) : (
                <div ref={eventsScrollRef} onScroll={handleEventsScroll} className="archive-events-table-wrap">
                  <table className="tx-table archive-events-table" data-table-pagination="off">
                    <thead>
                      <tr>
                        <th scope="col" aria-sort={archiveAriaSort('time')}>{renderArchiveSortButton('time', 'Time')}</th>
                        <th scope="col" aria-sort={archiveAriaSort('status')}>{renderArchiveSortButton('status', 'Status')}</th>
                        <th scope="col" aria-sort={archiveAriaSort('duration')}>{renderArchiveSortButton('duration', 'Duration')}</th>
                        <th scope="col" aria-sort={archiveAriaSort('bytes')}>{renderArchiveSortButton('bytes', 'Bytes')}</th>
                        <th scope="col" aria-sort={archiveAriaSort('error')}>{renderArchiveSortButton('error', 'Error')}</th>
                    <th scope="col"><span className="sr-only">Actions</span></th>
                      </tr>
                      <tr className="archive-column-filter-row">
                        <th>
                          <div className="archive-filter-stack archive-filter-stack-wide">
                            <input
                              className="archive-column-filter-input"
                              type="datetime-local"
                              step="1"
                              aria-label="Filter transactions from time"
                              value={archiveTransactionFilters.timeFrom}
                              onChange={(event) => onArchiveTransactionFilterChange('timeFrom', event.target.value)}
                            />
                            <input
                              className="archive-column-filter-input"
                              type="datetime-local"
                              step="1"
                              aria-label="Filter transactions to time"
                              value={archiveTransactionFilters.timeTo}
                              onChange={(event) => onArchiveTransactionFilterChange('timeTo', event.target.value)}
                            />
                          </div>
                        </th>
                        <th>
                          <input
                            className="archive-column-filter-input"
                            type="search" autoComplete="off"
                            placeholder="Status"
                            aria-label="Filter transactions by status"
                            value={archiveTransactionFilters.status}
                            onChange={(event) => onArchiveTransactionFilterChange('status', event.target.value)}
                          />
                        </th>
                        <th>
                          <div className="archive-filter-stack">
                            <input
                              className="archive-column-filter-input"
                              type="number"
                              min="0"
                              placeholder="Min ms"
                              aria-label="Minimum transaction duration"
                              value={archiveTransactionFilters.minDurationMs}
                              onChange={(event) => onArchiveTransactionFilterChange('minDurationMs', event.target.value)}
                            />
                            <input
                              className="archive-column-filter-input"
                              type="number"
                              min="0"
                              placeholder="Max ms"
                              aria-label="Maximum transaction duration"
                              value={archiveTransactionFilters.maxDurationMs}
                              onChange={(event) => onArchiveTransactionFilterChange('maxDurationMs', event.target.value)}
                            />
                          </div>
                        </th>
                        <th>
                          <div className="archive-filter-stack">
                            <input
                              className="archive-column-filter-input"
                              type="number"
                              min="0"
                              placeholder="Min"
                              aria-label="Minimum received bytes"
                              value={archiveTransactionFilters.minBytes}
                              onChange={(event) => onArchiveTransactionFilterChange('minBytes', event.target.value)}
                            />
                            <input
                              className="archive-column-filter-input"
                              type="number"
                              min="0"
                              placeholder="Max"
                              aria-label="Maximum received bytes"
                              value={archiveTransactionFilters.maxBytes}
                              onChange={(event) => onArchiveTransactionFilterChange('maxBytes', event.target.value)}
                            />
                          </div>
                        </th>
                        <th>
                          <input
                            className="archive-column-filter-input archive-error-filter-input"
                            type="search" autoComplete="off"
                            placeholder="Contains"
                            aria-label="Filter transactions by error text"
                            value={archiveTransactionFilters.errorContains}
                            onChange={(event) => onArchiveTransactionFilterChange('errorContains', event.target.value)}
                          />
                        </th>
                        <th>
                          <button
                            type="button"
                            className="btn btn-sm btn-secondary archive-clear-filters-button"
                            disabled={!archiveTransactionFiltersActive}
                            onClick={onArchiveTransactionFiltersReset}
                          >
                            Clear
                          </button>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {archiveTransactions.map((event, index) => {
						const rowKey = event.event_id || `${event.timestamp}-${index}`
                        const hasSnapshot = Boolean(event.snapshot)
                        const hasProtocolEvidence = Boolean(event.protocol_evidence)
						const hasInspectDetails = event.has_detail || hasSnapshot || Boolean(event.client_metrics) || Boolean(event.server_telemetry) || hasProtocolEvidence || Boolean(event.network_entries?.length)
                        const browserWaterfall = formatBrowserWaterfall(event.client_metrics)
                        const isExpanded = expandedArchiveEvent === rowKey
                        const soapFault = extractSOAPFaultSummaryFromBody(event.snapshot?.response_body)
                        const snapshotSections = [
                          event.snapshot?.request_headers && Object.keys(event.snapshot.request_headers).length > 0 ? 'request-headers' : null,
                          event.snapshot?.request_body ? 'request-body' : null,
                          event.snapshot?.response_headers && Object.keys(event.snapshot.response_headers).length > 0 ? 'response-headers' : null,
                          event.snapshot?.response_body ? 'response-body' : null,
                        ].filter((section): section is 'request-headers' | 'request-body' | 'response-headers' | 'response-body' => Boolean(section))
                        const snapshotSectionKey = (section: 'request-headers' | 'request-body' | 'response-headers' | 'response-body') => `${rowKey}:${section}`
                        const allSnapshotSectionsExpanded = snapshotSections.length > 0 && snapshotSections.every(section => expandedSnapshotSections[snapshotSectionKey(section)])

                        return (
                          <Fragment key={rowKey}>
                            <tr className={!event.success ? 'archive-error-row' : ''}>
                              <td className="archive-time-cell">{formatArchiveTime(event.timestamp)}</td>
                              <td className={event.success ? '' : 'error-cell'}>{event.status_code || (event.success ? 'OK' : 'ERR')}</td>
                              <td>{event.duration_ms.toFixed(1)} ms</td>
                              <td>{event.bytes_received || 0}</td>
                              <td className={!event.success ? 'error-cell' : 'cell-muted'}>{event.error_message || '—'}</td>
                              <td>
                                {hasInspectDetails ? (
                                  <button
                                    type="button"
                                    className="btn btn-sm btn-secondary archive-detail-toggle"
                                    aria-expanded={isExpanded}
                                    onClick={() => {
                                      onInspectEvent?.(event)
                                      onExpandedArchiveEventChange(isExpanded ? null : rowKey)
                                    }}
                                  >
                                    {isExpanded ? 'Hide' : 'Inspect'}
                                  </button>
                                ) : null}
                              </td>
                            </tr>
                            {isExpanded && hasInspectDetails && (
                              <tr className="archive-event-detail-row" data-table-detail="true">
                                <td colSpan={6}>
                                  <div className="archive-event-detail-grid">
                                  {hasSnapshot && snapshotSections.length > 0 && (
                                    <div className="archive-event-detail-grid-header">
                                      <span className="scenario-script-detail-label">Captured snapshot</span>
                                      <button
                                        type="button"
                                        className="btn btn-sm btn-ghost"
                                        onClick={() => {
                                          snapshotSections.forEach(section => {
                                            toggleSnapshotSection(snapshotSectionKey(section), !allSnapshotSectionsExpanded)
                                          })
                                        }}
                                      >
                                        {allSnapshotSectionsExpanded ? 'Collapse snapshots' : 'Expand snapshots'}
                                      </button>
                                    </div>
                                  )}
                                  {soapFault && (
                                    <div className="archive-event-detail-card">
                                      <div className="archive-event-detail-header">
                                        <span className="scenario-script-detail-label">SOAP fault</span>
                                        <button
                                          type="button"
                                          className="btn btn-sm btn-ghost"
                                          onClick={() => void handleCopySection(`${rowKey}:soap-fault`, formatSOAPFaultSummary(soapFault))}
                                        >
                                          {copyFailedSection === `${rowKey}:soap-fault` ? 'Copy failed' : copiedSection === `${rowKey}:soap-fault` ? 'Copied' : 'Copy fault'}
                                        </button>
                                      </div>
                                      <span className="scenario-script-detail-value">SOAP {soapFault.version}</span>
                                      <pre className="archive-event-detail-pre">Code: {soapFault.code}{'\n'}Reason: {soapFault.reason}</pre>
                                    </div>
                                  )}
									{(event.network_entries?.length || event.dns_ms || event.connect_ms || event.tls_ms || event.ttfb_ms) ? (
										<div className="archive-event-detail-card archive-waterfall-card">
											<div className="archive-event-detail-header"><span className="scenario-script-detail-label">Network waterfall</span></div>
											<TransactionNetworkWaterfall event={event} />
										</div>
									) : null}
                                  {event.client_metrics && (
                                    <div className="archive-event-detail-card">
                                      <div className="archive-event-detail-header">
                                        <span className="scenario-script-detail-label">Client metrics</span>
                                      </div>
                                      <span className="scenario-script-detail-value">{event.client_metrics.device_profile || 'browser'} · {formatDevicePlatformLabel(event.client_metrics.device_platform)} · {formatBrowserEngineLabel(event.client_metrics.browser_engine)} · {event.client_metrics.device_tier || 'unknown'} tier</span>
                                      {renderArchiveMetricRows(formatClientMetricsBlock(event.client_metrics), 'No client metrics captured')}
                                      {browserWaterfall && (
                                        <>
                                          <span className="scenario-script-detail-label">Navigation waterfall</span>
                                          {renderArchiveMetricRows(browserWaterfall)}
                                        </>
                                      )}
                                    </div>
                                  )}
                                  {event.server_telemetry && (
                                    <div className="archive-event-detail-card">
                                      <div className="archive-event-detail-header">
                                        <span className="scenario-script-detail-label">Server telemetry</span>
                                      </div>
                                      <SnapshotTextPreview
                                        text={formatServerTelemetryBlock(event.server_telemetry)}
                                        preClassName="archive-event-detail-pre"
                                      />
                                    </div>
                                  )}
                                  {event.protocol_evidence && (
                                    <div className="archive-event-detail-card">
                                      <div className="archive-event-detail-header">
                                        <span className="scenario-script-detail-label">Protocol evidence</span>
                                      </div>
                                      <span className="scenario-script-detail-value">{formatProtocolEvidenceSummary(event.protocol_evidence)}</span>
                                      <SnapshotBodyPreview
                                        body={JSON.stringify(event.protocol_evidence, null, 2)}
                                        headers={{ 'Content-Type': 'application/json' }}
                                        emptyMessage="No protocol evidence captured"
                                        preClassName="archive-event-detail-pre"
                                      />
                                    </div>
                                  )}
                                  {hasSnapshot && (
                                    <>
                                      <div className="archive-event-detail-card">
                                        <div className="archive-event-detail-header">
                                          <span className="scenario-script-detail-label">Request</span>
                                          <button
                                            type="button"
                                            className="btn btn-sm btn-ghost"
                                            onClick={() => void handleCopySection(`${rowKey}:request`, formatSnapshotRequestSection(event.snapshot))}
                                          >
                                            {copyFailedSection === `${rowKey}:request` ? 'Copy failed' : copiedSection === `${rowKey}:request` ? 'Copied' : 'Copy full request'}
                                          </button>
                                        </div>
                                        <span className="scenario-script-detail-label">Request line and headers</span>
                                        <SnapshotTextPreview
                                          text={formatSnapshotRequestLineAndHeaders(event.snapshot)}
                                          preClassName="archive-event-detail-pre"
                                          expanded={expandedSnapshotSections[snapshotSectionKey('request-headers')]}
                                          onExpandedChange={(expanded) => toggleSnapshotSection(snapshotSectionKey('request-headers'), expanded)}
                                        />
                                        <span className="scenario-script-detail-label">Request body</span>
                                        <SnapshotBodyPreview
                                          body={event.snapshot?.request_body}
                                          headers={event.snapshot?.request_headers}
                                          emptyMessage="No request body captured"
                                          preClassName="archive-event-detail-pre"
                                          expanded={expandedSnapshotSections[snapshotSectionKey('request-body')]}
                                          onExpandedChange={(expanded) => toggleSnapshotSection(snapshotSectionKey('request-body'), expanded)}
                                        />
                                      </div>
                                      <div className="archive-event-detail-card">
                                        <div className="archive-event-detail-header">
                                          <span className="scenario-script-detail-label">Response</span>
                                          <button
                                            type="button"
                                            className="btn btn-sm btn-ghost"
                                            onClick={() => void handleCopySection(`${rowKey}:response`, formatSnapshotResponseSection(event.snapshot, event.status_code))}
                                          >
                                            {copyFailedSection === `${rowKey}:response` ? 'Copy failed' : copiedSection === `${rowKey}:response` ? 'Copied' : 'Copy full response'}
                                          </button>
                                        </div>
                                        <span className="scenario-script-detail-label">Response status and headers</span>
                                        <SnapshotTextPreview
                                          text={formatSnapshotResponseStatusAndHeaders(event.snapshot, event.status_code)}
                                          preClassName="archive-event-detail-pre"
                                          expanded={expandedSnapshotSections[snapshotSectionKey('response-headers')]}
                                          onExpandedChange={(expanded) => toggleSnapshotSection(snapshotSectionKey('response-headers'), expanded)}
                                        />
                                        <ResourceSnapshotList snapshot={event.snapshot} />
                                        <span className="scenario-script-detail-label">Response body</span>
                                        <SnapshotBodyPreview
                                          body={event.snapshot?.response_body}
                                          headers={event.snapshot?.response_headers}
                                          emptyMessage="No response body captured"
                                          preClassName="archive-event-detail-pre"
                                          expanded={expandedSnapshotSections[snapshotSectionKey('response-body')]}
                                          onExpandedChange={(expanded) => toggleSnapshotSection(snapshotSectionKey('response-body'), expanded)}
                                        />
                                      </div>
                                    </>
                                  )}
                                  </div>
                                </td>
                              </tr>
                            )}
                          </Fragment>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              )}
                </div>
              )}
            </div>
          )}
        </>
      )}
    </div>
  )
}
