// Pure presentation logic for metric SLA results. Wording, rounding and order
// mirror the controller's report formatting (pkg/api/metric_sla_report.go), so
// the Run Report, the archive view, the composer and the exported report read
// the same way.
import { METRIC_LABELS } from '../metricLabels'
import type { RunArchiveManifest, RunArchiveReport } from '../types'
import type {
  MetricSLA,
  MetricSLAResult,
  MetricSLASeriesResult,
  MetricSLAStatus,
} from '../types/metricSla'
import type { MonitorRuleResult } from '../types/runMonitoring'

export const METRIC_SLA_EMPTY_VALUE = '—'

/** Route latency metrics, one series per probed target (pkg/analysis RouteLatencyMetrics). */
export const ROUTE_LATENCY_METRICS: ReadonlyArray<{ metric: string; unit: string; displayName: string }> = [
  { metric: 'latency_ms', unit: 'ms', displayName: METRIC_LABELS.routeLatency.label },
  { metric: 'probe_total_ms', unit: 'ms', displayName: 'Route probe total time' },
  { metric: 'dns_ms', unit: 'ms', displayName: 'Route DNS time' },
  { metric: 'connect_ms', unit: 'ms', displayName: 'Route connect time' },
  { metric: 'tls_ms', unit: 'ms', displayName: 'Route TLS time' },
  { metric: 'ttfb_ms', unit: 'ms', displayName: 'Route time to first byte' },
  { metric: 'jitter_ms', unit: 'ms', displayName: METRIC_LABELS.routeJitter.label },
  { metric: 'probe_success_pct', unit: 'percent', displayName: METRIC_LABELS.probeSuccessRate.label },
]

/**
 * The message the Prometheus coverage guard leaves on a rule it could not
 * judge (pkg/api/prometheus_archive_rules.go). A warning rule keeps status
 * "warning" with it, so the legacy projection reads it as not evaluated.
 */
export const PROMETHEUS_RULE_COVERAGE_INCOMPLETE_MESSAGE = 'Prometheus query coverage is incomplete for the monitoring criterion'

export const METRIC_SLA_STATUS_ORDER: readonly MetricSLAStatus[] = ['fail', 'warning', 'not_evaluated', 'pass', 'not_applicable']

export function normalizeMetricSlaStatus(status: string | undefined): MetricSLAStatus {
  switch (status) {
    case 'pass':
    case 'fail':
    case 'warning':
    case 'not_applicable':
      return status
    default:
      return 'not_evaluated'
  }
}

/** Sort rank: fail, warning, not evaluated, pass (not applicable last). */
export function metricSlaStatusRank(status: string | undefined): number {
  return METRIC_SLA_STATUS_ORDER.indexOf(normalizeMetricSlaStatus(status))
}

export function metricSlaStatusLabel(status: string | undefined): string {
  switch (normalizeMetricSlaStatus(status)) {
    case 'pass': return 'Pass'
    case 'fail': return 'Fail'
    case 'warning': return 'Warn'
    case 'not_applicable': return 'Not applicable'
    default: return 'Not evaluated'
  }
}

export function metricSlaSeverityLabel(severity: string | undefined): string {
  return severity === 'warning' ? 'Warning only' : 'Fail the run'
}

export function metricSlaOriginLabel(result: Pick<MetricSLAResult, 'legacy' | 'sla'>): string {
  if (result.legacy) return 'Provider-pinned'
  switch (result.sla.provenance) {
    case 'system_default': return 'System default'
    case 'scenario_override': return 'Overridden in this scenario'
    default: return 'Scenario'
  }
}

export function metricSlaStatisticLabel(statistic: string | undefined): string {
  switch (statistic) {
    case 'avg': return 'Average'
    case 'min': return 'Minimum'
    case 'max': return 'Maximum'
    // Provider-pinned rules may use provider operations.
    case 'sum': return 'Total'
    case 'time_average': return 'Time-weighted average'
    case 'weighted_average': return 'Weighted average'
    default:
      // "value", empty and anything unknown (never echoed as text).
      return 'Value of'
  }
}

export function metricSlaComparatorText(comparator: string | undefined): string {
  switch (comparator) {
    case 'lt': return 'less than'
    case 'lte': return 'at most'
    case 'gt': return 'greater than'
    case 'gte': return 'at least'
    case 'eq': return 'equal to'
    case 'neq': return 'not equal to'
    default: return comparator ?? ''
  }
}

function lowerFirst(text: string) {
  return text ? text.charAt(0).toLowerCase() + text.slice(1) : text
}

/**
 * The metric's name inside a sentence: route latency metrics by their
 * catalogue name, anything else by its metric name. (The controller also
 * names fixed collector-pack metrics from its pack catalogue, which the
 * report payload does not carry.)
 */
export function metricSlaMetricDisplayName(sla: Pick<MetricSLA, 'family' | 'metric'>): string {
  if (sla.family === 'network_latency') {
    const entry = ROUTE_LATENCY_METRICS.find(item => item.metric === sla.metric)
    if (entry) return lowerFirst(entry.displayName)
  }
  return sla.metric
}

/** Go's math.Round: halves away from zero (Math.round rounds them up). */
function roundHalfAway(value: number) {
  return Math.sign(value) * Math.round(Math.abs(value))
}

/** Three decimals for small values, fewer as the magnitude grows (as the controller rounds). */
function roundMetricSlaValue(value: number) {
  const abs = Math.abs(value)
  if (abs >= 1000) return roundHalfAway(value)
  if (abs >= 10) return roundHalfAway(value * 100) / 100
  return roundHalfAway(value * 1000) / 1000
}

/**
 * A number in plain notation, as Go's 'f' format with shortest digits prints it
 * (never "1e+21"): from 1e21 up JavaScript switches to exponent form, so its
 * shortest digits are padded with zeros ("1e+23" becomes 1 followed by 23 zeros).
 */
function plainNumber(value: number) {
  if (Object.is(value, -0) || value === 0) return '0'
  const text = String(value)
  const match = /^(-?)(\d)(?:\.(\d+))?e\+(\d+)$/.exec(text)
  if (!match) return text
  const [, sign, lead, fraction = '', exponent] = match
  // At 1e21 and above the exponent always exceeds the fraction's length.
  return `${sign}${lead}${fraction}${'0'.repeat(Math.max(0, Number(exponent) - fraction.length))}`
}

/** Cuts text to limit code points with an ellipsis, as the controller does (truncateMetricSLAText). */
export function truncateMetricSlaText(value: string, limit: number): string {
  const chars = Array.from(value)
  return chars.length <= limit ? value : `${chars.slice(0, limit - 1).join('')}…`
}

/** A value with its unit after it: "100 ms", "99.5%", or the bare number when the unit is unknown. */
export function formatMetricSlaValue(value: number | null | undefined, unit: string | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return METRIC_SLA_EMPTY_VALUE
  const number = plainNumber(roundMetricSlaValue(value))
  const trimmed = (unit ?? '').trim()
  if (!trimmed) return number
  if (trimmed === 'percent' || trimmed === '%') return `${number}%`
  return `${number} ${truncateMetricSlaText(trimmed, 32)}`
}

export function metricSlaLimitText(sla: Pick<MetricSLA, 'threshold' | 'unit'>): string {
  return formatMetricSlaValue(sla.threshold, sla.unit)
}

/** "Average route latency at most 100 ms". */
export function metricSlaSentence(sla: Pick<MetricSLA, 'statistic' | 'family' | 'metric' | 'comparator' | 'threshold' | 'unit'>): string {
  return `${metricSlaStatisticLabel(sla.statistic)} ${truncateMetricSlaText(metricSlaMetricDisplayName(sla), 128)} ${metricSlaComparatorText(sla.comparator)} ${metricSlaLimitText(sla)}`
}

function dimensionText(dimensions: Record<string, string> | undefined) {
  return Object.keys(dimensions ?? {})
    .sort()
    .map(key => `${truncateMetricSlaText(key, 64)}=${truncateMetricSlaText(dimensions?.[key] ?? '', 128)}`)
    .join(', ')
}

/** What narrows the SLA: a pinned source, a pack and dimension filters. Empty when it judges every series. */
export function metricSlaScopeText(sla: Pick<MetricSLA, 'source_id' | 'pack' | 'dimensions'>): string {
  const parts: string[] = []
  if (sla.source_id) parts.push(`Source ${truncateMetricSlaText(sla.source_id, 64)}`)
  if (sla.pack) parts.push(`Pack ${truncateMetricSlaText(sla.pack, 64)}`)
  if (sla.dimensions && Object.keys(sla.dimensions).length > 0) parts.push(`Filter ${dimensionText(sla.dimensions)}`)
  return parts.join(' · ')
}

/** Names one judged series by its source and dimensions. */
export function metricSlaSeriesLabel(series: MetricSLASeriesResult): string {
  const parts: string[] = []
  // As firstNonEmptyReportText: a blank source name falls back to the id; the chosen text is kept as is.
  const name = series.source_name?.trim() ? series.source_name : series.source_id?.trim() ? series.source_id : ''
  if (name) parts.push(truncateMetricSlaText(name, 128))
  if (series.pack) parts.push(truncateMetricSlaText(series.pack, 64))
  if (series.dimensions && Object.keys(series.dimensions).length > 0) parts.push(dimensionText(series.dimensions))
  return parts.length > 0 ? parts.join(' · ') : 'All samples'
}

/** Coverage as the report prints it: two decimals, "<0.01%" for a sliver. */
export function formatMetricSlaCoverage(value: number | undefined): string {
  const pct = value ?? 0
  if (pct > 0 && pct < 0.01) return '<0.01%'
  return `${pct.toFixed(2)}%`
}

/** "1 of 4 breached", "None evaluated" or "No series", with any not-evaluated series noted. */
export function metricSlaSeriesSummary(result: MetricSLAResult): string {
  const judged = result.series_evaluated + result.series_not_evaluated
  let summary: string
  if (result.series_evaluated > 0) summary = `${result.series_breached} of ${result.series_evaluated} breached`
  else if (judged > 0) summary = 'None evaluated'
  else summary = 'No series'
  if (result.series_not_evaluated > 0 && result.series_evaluated > 0) summary += ` (${result.series_not_evaluated} not evaluated)`
  return summary
}

/** "Showing the 20 worst of 143 series." when the controller kept only the worst series. */
export function metricSlaSeriesNote(result: MetricSLAResult): string {
  const judged = result.series_evaluated + result.series_not_evaluated
  const kept = result.series?.length ?? 0
  if (!result.series_truncated || judged <= kept) return ''
  return `Showing the ${kept} worst of ${judged} series.`
}

/** Worst first (fail, warning, not evaluated, pass), keeping the controller's order within a status. */
export function sortMetricSlaResults(results: readonly MetricSLAResult[]): MetricSLAResult[] {
  return results
    .map((result, index) => ({ result, index }))
    .sort((a, b) => metricSlaStatusRank(a.result.status) - metricSlaStatusRank(b.result.status) || a.index - b.index)
    .map(item => item.result)
}

const LEGACY_OPERATIONS = new Set(['avg', 'min', 'max', 'sum', 'value', 'time_average', 'weighted_average'])

/** The operation a provider-pinned rule was judged with (evaluation_operation wins), limited to known ones, as the controller does. */
function legacyMetricSlaStatistic(rule: MonitorRuleResult['rule']): MetricSLA['statistic'] {
  const operation = (rule as { evaluation_operation?: string }).evaluation_operation || rule.statistic || ''
  return (LEGACY_OPERATIONS.has(operation) ? operation : '') as MetricSLA['statistic']
}

/**
 * Projects one provider-pinned monitor rule result the way the controller does (legacyMetricSLAResult).
 * legacy_key is left out: the controller computes it for baseline pairing and finding ids, and nothing here reads it.
 */
export function legacyMetricSlaResult(index: number, legacy: MonitorRuleResult): MetricSLAResult {
  const rule = legacy.rule
  let status = normalizeMetricSlaStatus(legacy.message === PROMETHEUS_RULE_COVERAGE_INCOMPLETE_MESSAGE ? 'not_evaluated' : legacy.status)
  if (status === 'not_applicable') status = 'not_evaluated'
  const observed = typeof legacy.observed === 'number' ? legacy.observed : undefined
  const series: MetricSLASeriesResult = {
    source_id: rule.source_id || undefined,
    dimensions: rule.dimensions ? { ...rule.dimensions } : undefined,
    status,
    observed,
    coverage_pct: legacy.coverage_pct ?? 0,
    samples: legacy.eligible_buckets ?? 0,
    message: legacy.message || undefined,
  }
  const breached = status === 'fail' || status === 'warning'
  return {
    sla: {
      id: `provider-pinned:${index + 1}`,
      family: 'monitor',
      metric: rule.metric,
      unit: rule.unit,
      source_id: rule.source_id || undefined,
      dimensions: rule.dimensions ? { ...rule.dimensions } : undefined,
      statistic: legacyMetricSlaStatistic(rule),
      comparator: rule.comparator,
      threshold: rule.threshold,
      severity: rule.severity || 'fail',
      min_coverage_pct: rule.min_coverage_pct,
      start_offset_seconds: rule.start_offset_seconds,
      end_offset_seconds: rule.end_offset_seconds,
      enabled: true,
      provenance: 'scenario',
    },
    status,
    observed,
    unit: rule.unit,
    series_evaluated: breached || status === 'pass' ? 1 : 0,
    series_breached: breached ? 1 : 0,
    series_not_evaluated: breached || status === 'pass' ? 0 : 1,
    series: [series],
    coverage_pct: legacy.coverage_pct ?? 0,
    message: legacy.message ?? '',
    legacy: true,
  }
}

/** A manifest's metric SLA list: provider-pinned rules first (projected), then metric SLAs. */
export function metricSlaResultsFromManifest(manifest: Pick<RunArchiveManifest, 'monitor_rule_results' | 'metric_sla_results'> | null | undefined): MetricSLAResult[] {
  if (!manifest) return []
  return [
    ...(manifest.monitor_rule_results ?? []).map((legacy, index) => legacyMetricSlaResult(index, legacy)),
    ...(manifest.metric_sla_results ?? []),
  ]
}

/** The report's list when the controller attached one, otherwise the manifest projection. */
export function metricSlaResultsForReport(report: Pick<RunArchiveReport, 'metric_sla_results' | 'manifest'> | null | undefined): MetricSLAResult[] {
  if (!report) return []
  if (report.metric_sla_results) return report.metric_sla_results
  return metricSlaResultsFromManifest(report.manifest)
}

export interface MetricSlaCounts {
  total: number
  failed: number
  warned: number
  notEvaluated: number
  passed: number
  notApplicable: number
}

export function countMetricSlaResults(results: readonly MetricSLAResult[]): MetricSlaCounts {
  const counts: MetricSlaCounts = { total: results.length, failed: 0, warned: 0, notEvaluated: 0, passed: 0, notApplicable: 0 }
  for (const result of results) {
    switch (normalizeMetricSlaStatus(result.status)) {
      case 'fail': counts.failed++; break
      case 'warning': counts.warned++; break
      case 'pass': counts.passed++; break
      case 'not_applicable': counts.notApplicable++; break
      default: counts.notEvaluated++
    }
  }
  return counts
}

/** "1 failed · 1 warning · 4 passed": only the statuses that occurred, not-applicable left out. */
export function metricSlaCountsText(counts: MetricSlaCounts): string {
  const parts: string[] = []
  if (counts.failed) parts.push(`${counts.failed} failed`)
  if (counts.warned) parts.push(`${counts.warned} ${counts.warned === 1 ? 'warning' : 'warnings'}`)
  if (counts.notEvaluated) parts.push(`${counts.notEvaluated} not evaluated`)
  if (counts.passed) parts.push(`${counts.passed} passed`)
  if (parts.length === 0 && counts.notApplicable) parts.push(`${counts.notApplicable} not applicable`)
  return parts.join(' · ')
}

/** One findings sentence when any metric SLA failed, warned or was not evaluated; empty otherwise. */
export function metricSlaFindingSentence(counts: MetricSlaCounts): string {
  const parts: string[] = []
  if (counts.failed) parts.push(`${counts.failed} failed`)
  if (counts.warned) parts.push(`${counts.warned} breached a warning limit`)
  // Every SLA that was not evaluated is named, whatever its severity; only fail-severity
  // ones affect the verdict, which the server computes.
  if (counts.notEvaluated) parts.push(`${counts.notEvaluated} could not be evaluated`)
  if (parts.length === 0) return ''
  const list = parts.length === 1 ? parts[0] : `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
  return `Metric SLAs: ${list}.`
}

/** The footer line for results that did not apply, worded for their origin. */
export function metricSlaNotApplicableText(results: readonly MetricSLAResult[]): string {
  const notApplicable = results.filter(result => normalizeMetricSlaStatus(result.status) === 'not_applicable')
  const count = notApplicable.length
  if (count === 0) return ''
  const allDefaults = notApplicable.every(result => !result.legacy && result.sla.provenance === 'system_default')
  const noun = allDefaults
    ? (count === 1 ? 'system default' : 'system defaults')
    : (count === 1 ? 'metric SLA' : 'metric SLAs')
  return `${count} ${noun} did not apply to this run`
}
