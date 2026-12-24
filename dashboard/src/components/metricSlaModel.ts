// Pure presentation logic for metric SLA results. Wording, rounding and order
// mirror the controller's report formatting (pkg/api/metric_sla_report.go), so
// the Run Report, the archive view, the composer and the exported report read
// the same way.
import { METRIC_LABELS } from '../metricLabels'
import type { RunArchiveManifest, RunArchiveReport } from '../types'
import type {
  MetricSLA,
  MetricSLAConfig,
  MetricSLAOverride,
  MetricSLAResult,
  MetricSLASeriesResult,
  MetricSLAStatus,
  ResolvedMetricSLA,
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
 * Device observer metrics, one series per device label (pkg/analysis
 * DeviceMetrics). Crashes and not-responding events are running totals.
 * Memory growth is each reporting interval's memory minus the device label's
 * lowest known level in its first interval in the window (that interval's
 * average or last sample, whichever is lower); battery drop is the label's
 * highest level in its first interval in the window minus each later level.
 * Both are per label, not per session. The stored series keep no minimum, so
 * they judge avg or max.
 */
export const DEVICE_METRICS: ReadonlyArray<{ metric: string; unit: string; displayName: string }> = [
  { metric: 'app_crashes', unit: 'count', displayName: 'Device app crashes' },
  { metric: 'app_not_responding', unit: 'count', displayName: 'Device app not-responding events' },
  { metric: 'mem_pss_mb', unit: 'MiB', displayName: 'Device app memory (PSS)' },
  { metric: 'mem_pss_growth_mb', unit: 'MiB', displayName: 'Device app memory growth' },
  { metric: 'cpu_pct', unit: 'percent', displayName: 'Device app CPU' },
  { metric: 'battery_drop_pct', unit: 'percent', displayName: 'Device battery drop' },
  { metric: 'janky_frames_pct', unit: 'percent', displayName: 'Device janky frames' },
]

/** The dimension a device SLA filters on. */
export const DEVICE_METRIC_SLA_DIMENSION = 'device_label'

const MAX_METRIC_SLA_DIMENSION_BYTES = 128
/** A device_label filter can name every label a device summary keeps (pkg/analysis MaxDeviceMetricSLALabelBytes). */
const MAX_DEVICE_METRIC_SLA_LABEL_BYTES = 384

/** The longest value, in bytes, a filter of an SLA of this family may have. */
export function metricSlaFilterValueLimit(family: MetricSLA['family'], key: string): number {
  return family === 'device' && key.trim() === DEVICE_METRIC_SLA_DIMENSION ? MAX_DEVICE_METRIC_SLA_LABEL_BYTES : MAX_METRIC_SLA_DIMENSION_BYTES
}

/** A device SLA's default minimum coverage (pkg/analysis DefaultDeviceMetricSLAMinCoveragePct). */
export const DEFAULT_DEVICE_METRIC_SLA_MIN_COVERAGE_PCT = 60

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
  if (sla.family === 'device') {
    const entry = DEVICE_METRICS.find(item => item.metric === sla.metric)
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
export function metricSlaResultsForReport(report: Pick<RunArchiveReport, 'interval_scope' | 'metric_sla_results' | 'manifest'> | null | undefined): MetricSLAResult[] {
  if (!report) return []
  if (report.metric_sla_results) return report.metric_sla_results
  if (report.interval_scope) return []
  return metricSlaResultsFromManifest(report.manifest)
}

/** The SLAs that judged a finished run: every result's SLA except the ones that did not apply. */
export function judgedMetricSlasForReport(report: Pick<RunArchiveReport, 'interval_scope' | 'metric_sla_results' | 'manifest'> | null | undefined): ResolvedMetricSLA[] {
  return metricSlaResultsForReport(report)
    .filter(result => normalizeMetricSlaStatus(result.status) !== 'not_applicable')
    .map(result => result.sla)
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

// ---------------------------------------------------------------------------
// Live preview: results judged on the data collected so far.
// ---------------------------------------------------------------------------

export const METRIC_SLA_LIVE_FOOTNOTE = 'Provisional: judged on the data collected so far. The verdict in the run report is final. Metric SLAs never stop a run.'

export function metricSlaLiveStatusLabel(status: string | undefined): string {
  switch (normalizeMetricSlaStatus(status)) {
    case 'pass': return 'Within limit so far'
    case 'fail': return 'Breaching so far'
    case 'warning': return 'Warning so far'
    case 'not_applicable': return 'Not applicable'
    default: return 'Not enough data yet'
  }
}

/** "2 within limit · 1 breaching · 1 not enough data": only the statuses that occurred. */
export function metricSlaLiveCountsText(counts: MetricSlaCounts): string {
  const parts: string[] = []
  if (counts.failed) parts.push(`${counts.failed} breaching`)
  if (counts.warned) parts.push(`${counts.warned} ${counts.warned === 1 ? 'warning' : 'warnings'}`)
  if (counts.notEvaluated) parts.push(`${counts.notEvaluated} not enough data`)
  if (counts.passed) parts.push(`${counts.passed} within limit`)
  if (parts.length === 0 && counts.notApplicable) parts.push(`${counts.notApplicable} not applicable`)
  return parts.join(' · ')
}

/**
 * One row per SLA of a running run, worst first: its provisional result, or a
 * "not enough data yet" placeholder until the controller has judged it.
 */
export function metricSlaLiveRows(slas: readonly ResolvedMetricSLA[], results: readonly MetricSLAResult[]): MetricSLAResult[] {
  const judged = new Set(results.map(result => result.sla.id))
  const waiting = slas.filter(sla => !judged.has(sla.id)).map<MetricSLAResult>(sla => ({
    sla,
    status: 'not_evaluated',
    unit: sla.unit,
    series_evaluated: 0,
    series_breached: 0,
    series_not_evaluated: 0,
    coverage_pct: 0,
    message: '',
  }))
  return sortMetricSlaResults([...results, ...waiting])
}

// ---------------------------------------------------------------------------
// Authoring (Settings defaults and the scenario layer). The limits and rules
// mirror pkg/analysis/metric_sla.go; the server validates again on save.
// ---------------------------------------------------------------------------

export const MAX_METRIC_SLA_DEFAULTS = 64
export const MAX_METRIC_SLA_ADDITIONAL = 64
export const MAX_METRIC_SLA_DIMENSIONS = 16
export const DEFAULT_METRIC_SLA_MIN_COVERAGE_PCT = 95

export const METRIC_SLA_STATISTIC_OPTIONS: ReadonlyArray<{ value: 'avg' | 'min' | 'max'; label: string }> = [
  { value: 'avg', label: 'Average' },
  { value: 'min', label: 'Minimum' },
  { value: 'max', label: 'Maximum' },
]

export const METRIC_SLA_COMPARATOR_OPTIONS: ReadonlyArray<{ value: MetricSLA['comparator']; label: string }> = [
  { value: 'lt', label: 'Less than' },
  { value: 'lte', label: 'At most' },
  { value: 'gt', label: 'Greater than' },
  { value: 'gte', label: 'At least' },
  { value: 'eq', label: 'Equal to' },
  { value: 'neq', label: 'Not equal to' },
]

export const METRIC_SLA_SEVERITY_OPTIONS: ReadonlyArray<{ value: MetricSLA['severity']; label: string }> = [
  { value: 'fail', label: 'Fail the run' },
  { value: 'warning', label: 'Warning only' },
]

/** A new route latency SLA: the one family every project can use. A blank id is minted by the server on save. */
export function newMetricSla(id = ''): MetricSLA {
  return { id, family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true }
}

/** The row's one-line summary; an SLA still missing its metric or limit says so instead of printing a broken sentence. */
export function describeMetricSla(sla: MetricSLA): string {
  if (!sla.metric.trim()) return 'Choose a metric'
  if (!Number.isFinite(sla.threshold)) return `${metricSlaStatisticLabel(sla.statistic)} ${truncateMetricSlaText(metricSlaMetricDisplayName(sla), 128)}: enter a limit`
  return metricSlaSentence(sla)
}

/** The unit as shown beside a limit input: "%" for percent, the unit itself otherwise. */
export function metricSlaUnitSuffix(unit: string | undefined): string {
  const trimmed = (unit ?? '').trim()
  return trimmed === 'percent' ? '%' : trimmed
}

export interface MetricSlaIssue { field: string; message: string }

const METRIC_SLA_ID_PATTERN = /^[a-z0-9_-]{1,64}$/
/** The server bounds text in bytes and window offsets at seven days. */
const byteLength = (value: string) => new TextEncoder().encode(value).length
export const MAX_METRIC_SLA_OFFSET_SECONDS = 7 * 24 * 60 * 60

/** Two SLAs that would judge the same series the same way. */
function metricSlaDuplicateKey(sla: MetricSLA): string {
  const dimensions = Object.keys(sla.dimensions ?? {}).sort().map(key => [key, sla.dimensions?.[key]])
  return JSON.stringify([sla.family, sla.metric.trim(), (sla.unit ?? '').trim(), sla.source_id ?? '', sla.pack ?? '', dimensions, sla.statistic, sla.comparator, sla.threshold, sla.severity, sla.start_offset_seconds ?? 0, sla.end_offset_seconds ?? null])
}

/**
 * Validates a list of authored metric SLAs. `prefix` is the field path of the
 * list ("metric_slas.defaults"); `label` names a row in messages ("Metric SLA 2").
 * System defaults cannot pin a source; scenario SLAs can.
 */
export function validateMetricSlas(slas: readonly MetricSLA[], options: { prefix: string; limit: number; scope: 'default' | 'scenario'; label?: (index: number) => string }): MetricSlaIssue[] {
  const issues: MetricSlaIssue[] = []
  const label = options.label ?? ((index: number) => `Metric SLA ${index + 1}`)
  if (slas.length > options.limit) issues.push({ field: options.prefix, message: `Metric SLAs are limited to ${options.limit}.` })
  const seenIds = new Map<string, number>()
  const seenKeys = new Map<string, number>()
  slas.forEach((sla, index) => {
    const field = `${options.prefix}.${index}`
    const name = label(index)
    const push = (prop: string, message: string) => issues.push({ field: `${field}.${prop}`, message: `${name}: ${message}` })
    const metric = sla.metric.trim()
    if (sla.family !== 'network_latency' && sla.family !== 'monitor' && sla.family !== 'device') push('family', 'choose route latency, a monitored metric or a device metric.')
    if (!metric) push('metric', 'choose a metric.')
    else if (byteLength(metric) > 256) push('metric', 'the metric name is too long (256 bytes at most).')
    if (sla.family === 'network_latency') {
      const entry = ROUTE_LATENCY_METRICS.find(item => item.metric === metric)
      if (metric && !entry) push('metric', 'choose a route latency metric from the list.')
      else if (entry && (sla.unit ?? '') !== entry.unit) push('unit', `this metric is measured in ${entry.unit}.`)
      if (sla.source_id || sla.pack) push('metric', 'route latency SLAs cannot name a monitor source or pack.')
    } else if (sla.family === 'device') {
      const entry = DEVICE_METRICS.find(item => item.metric === metric)
      if (metric && !entry) push('metric', 'choose a device metric from the list.')
      else if (entry && (sla.unit ?? '') !== entry.unit) push('unit', `this metric is measured in ${entry.unit}.`)
      if (sla.source_id || sla.pack) push('metric', 'device SLAs cannot name a monitor source or pack.')
      if (sla.statistic === 'min') push('statistic', 'device SLAs judge the average or the maximum: the stored device series keep no minimum.')
      if (Object.keys(sla.dimensions ?? {}).some(key => key !== DEVICE_METRIC_SLA_DIMENSION)) push('dimensions', `device SLAs filter only on ${DEVICE_METRIC_SLA_DIMENSION}.`)
    } else if (byteLength(sla.unit ?? '') > 64) {
      push('unit', 'the unit is too long (64 bytes at most).')
    }
    if (options.scope === 'default' && sla.source_id) push('source_id', 'a system default cannot pin a monitor source.')
    if (!METRIC_SLA_STATISTIC_OPTIONS.some(option => option.value === sla.statistic)) push('statistic', 'choose average, minimum or maximum.')
    if (!METRIC_SLA_COMPARATOR_OPTIONS.some(option => option.value === sla.comparator)) push('comparator', 'choose a comparison.')
    if (!METRIC_SLA_SEVERITY_OPTIONS.some(option => option.value === sla.severity)) push('severity', 'choose what a breach does.')
    if (!Number.isFinite(sla.threshold)) push('threshold', 'enter a limit.')
    const coverage = sla.min_coverage_pct
    if (coverage !== undefined && coverage !== 0 && !(Number.isFinite(coverage) && coverage >= 1 && coverage <= 100)) push('min_coverage_pct', 'minimum coverage must be between 1 and 100%.')
    const start = sla.start_offset_seconds ?? 0
    if (!Number.isFinite(start) || start < 0 || !Number.isInteger(start)) push('start_offset_seconds', 'start offset must be a whole number of seconds, 0 or more.')
    else if (start > MAX_METRIC_SLA_OFFSET_SECONDS) push('start_offset_seconds', 'start offset cannot exceed 7 days.')
    const end = sla.end_offset_seconds
    if (end !== undefined && end !== null) {
      if (!Number.isFinite(end) || !Number.isInteger(end) || end < 0) push('end_offset_seconds', 'end offset must be a whole number of seconds.')
      else if (Number.isFinite(start) && end <= start) push('end_offset_seconds', 'end offset must be after the start offset.')
      else if (end > MAX_METRIC_SLA_OFFSET_SECONDS) push('end_offset_seconds', 'end offset cannot exceed 7 days.')
    }
    if (byteLength(sla.name ?? '') > 128) push('name', 'the name is too long (128 bytes at most).')
    const dimensionKeys = Object.keys(sla.dimensions ?? {})
    if (dimensionKeys.length > MAX_METRIC_SLA_DIMENSIONS) push('dimensions', `filters are limited to ${MAX_METRIC_SLA_DIMENSIONS}.`)
    else if (dimensionKeys.some(key => !key.trim() || byteLength(key) > MAX_METRIC_SLA_DIMENSION_BYTES || byteLength(sla.dimensions?.[key] ?? '') > metricSlaFilterValueLimit(sla.family, key))) push('dimensions', sla.family === 'device' ? `a filter needs a name, and a ${DEVICE_METRIC_SLA_DIMENSION} of at most ${MAX_DEVICE_METRIC_SLA_LABEL_BYTES} bytes.` : `each filter needs a name, and names and values of at most ${MAX_METRIC_SLA_DIMENSION_BYTES} bytes.`)
    const id = sla.id ?? ''
    if (id !== '') {
      if (!METRIC_SLA_ID_PATTERN.test(id)) push('id', 'the id may use lower-case letters, digits, "-" and "_" (at most 64).')
      const first = seenIds.get(id)
      if (first !== undefined) push('id', `uses the same id as ${label(first).toLowerCase()}.`)
      else seenIds.set(id, index)
    }
    const key = metricSlaDuplicateKey(sla)
    const duplicateOf = seenKeys.get(key)
    // Reported on the list itself, which is always shown (a row's own fields show issues only once touched).
    if (duplicateOf !== undefined && metric) issues.push({ field: options.prefix, message: `${name}: another metric SLA already judges this metric the same way.` })
    else seenKeys.set(key, index)
  })
  return issues
}

export function validateMetricSlaDefaults(defaults: readonly MetricSLA[] | undefined): MetricSlaIssue[] {
  return validateMetricSlas(defaults ?? [], { prefix: 'metric_slas.defaults', limit: MAX_METRIC_SLA_DEFAULTS, scope: 'default' })
}

/** "3 defaults, 1 off" for the Settings summary; empty when there are none. */
export function metricSlaDefaultsSummary(defaults: readonly MetricSLA[] | undefined): string {
  const list = defaults ?? []
  if (list.length === 0) return ''
  const off = list.filter(sla => !sla.enabled).length
  const count = `${list.length} ${list.length === 1 ? 'default' : 'defaults'}`
  return off > 0 ? `${count}, ${off} off` : count
}

// ---------------------------------------------------------------------------
// The scenario layer: overrides of system defaults, and SLAs a scenario adds.
// ---------------------------------------------------------------------------

/** A random id for an SLA a scenario adds (defaults get theirs from the server). */
export function newMetricSlaId(): string {
  const bytes = new Uint8Array(6)
  globalThis.crypto.getRandomValues(bytes)
  return `sla-${Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')}`
}

/**
 * The layer as it is saved: empty containers are dropped, so a scenario that
 * was never touched saves exactly what it saved before metric SLAs existed.
 */
export function normalizeMetricSlaConfig(config: MetricSLAConfig | undefined): MetricSLAConfig | undefined {
  if (!config) return undefined
  const overrides = Object.fromEntries(Object.entries(config.overrides ?? {}).filter(([, override]) => override && Object.values(override).some(value => value !== undefined)))
  // The metric, unit and name are saved trimmed: " cpu" would save and then never match a reported metric.
  // Filters are left exactly as stored: the server matches their names and values exactly.
  const additional = (config.additional ?? []).map(sla => ({
    ...sla,
    metric: sla.metric.trim(),
    unit: (sla.unit ?? '').trim(),
    ...(sla.name !== undefined ? { name: sla.name.trim() || undefined } : {}),
  }))
  const out: MetricSLAConfig = {
    ...(Object.keys(overrides).length ? { overrides: structuredClone(overrides) } : {}),
    ...(additional.length ? { additional: structuredClone(additional) } : {}),
  }
  return Object.keys(out).length ? out : undefined
}

const sortedJson = (value: unknown): string => JSON.stringify(value, (_key, item: unknown) => (item && typeof item === 'object' && !Array.isArray(item)
  ? Object.fromEntries(Object.entries(item as Record<string, unknown>).sort(([a], [b]) => a.localeCompare(b)))
  : item))

/** Whether two layers save the same thing: empty containers and key order do not count. */
export function sameMetricSlaConfig(a: MetricSLAConfig | undefined, b: MetricSLAConfig | undefined): boolean {
  return sortedJson(normalizeMetricSlaConfig(a) ?? null) === sortedJson(normalizeMetricSlaConfig(b) ?? null)
}

/** Whether two values are equal apart from key order. */
export function sameMetricSlaValue(a: unknown, b: unknown): boolean {
  return sortedJson(a ?? null) === sortedJson(b ?? null)
}

export type MetricSlaOverrideChoice = 'default' | 'override' | 'off'

export function metricSlaOverrideChoice(override: MetricSLAOverride | undefined): MetricSlaOverrideChoice {
  if (!override) return 'default'
  if (override.disabled) return 'off'
  return override.threshold !== undefined || override.comparator !== undefined || override.severity !== undefined ? 'override' : 'default'
}

/** The override a choice writes: none, the default's own limit as a starting point, or "off". */
export function metricSlaOverrideForChoice(choice: MetricSlaOverrideChoice, base: MetricSLA, current?: MetricSLAOverride): MetricSLAOverride | undefined {
  if (choice === 'default') return undefined
  if (choice === 'off') return { disabled: true }
  return {
    comparator: current?.comparator ?? base.comparator,
    threshold: current?.threshold ?? base.threshold,
    severity: current?.severity ?? base.severity,
  }
}

/** A default with a scenario's override applied (what the run would be judged by). */
export function applyMetricSlaOverride(base: MetricSLA, override: MetricSLAOverride | undefined): MetricSLA {
  if (!override || override.disabled) return base
  return {
    ...base,
    ...(override.comparator !== undefined ? { comparator: override.comparator } : {}),
    ...(override.threshold !== undefined ? { threshold: override.threshold } : {}),
    ...(override.severity !== undefined ? { severity: override.severity } : {}),
  }
}

/** "At most 100 ms, fail the run": a default's own limit, shown beside an override. */
export function metricSlaDefaultLimitText(sla: MetricSLA): string {
  const comparison = METRIC_SLA_COMPARATOR_OPTIONS.find(option => option.value === sla.comparator)?.label.toLowerCase() ?? sla.comparator
  return `${comparison} ${metricSlaLimitText(sla)}, ${metricSlaSeverityLabel(sla.severity).toLowerCase()}`
}

/** First problem in a scenario's metric SLA layer as one sentence, or null. */
export function validateMetricSlaConfig(config: MetricSLAConfig | undefined): string | null {
  if (!config) return null
  const overrides = Object.entries(config.overrides ?? {})
  if (overrides.length > 64) return 'Metric SLA overrides are limited to 64.'
  for (const [, override] of overrides) {
    if (override.threshold !== undefined && !Number.isFinite(override.threshold)) return 'Metric SLA override: enter a limit, or choose Use default.'
  }
  const issues = validateMetricSlas(config.additional ?? [], { prefix: 'metric_slas.additional', limit: MAX_METRIC_SLA_ADDITIONAL, scope: 'scenario' })
  if (issues.length > 0) return issues[0].message
  if ((config.additional ?? []).some(sla => !sla.id)) return 'Metric SLA: an id is missing; remove the SLA and add it again.'
  return null
}

export interface MetricSlaSourceLike { id: string; name: string; pack: string; dynamic: boolean; enabled?: boolean; metrics: ReadonlyArray<{ metric: string; unit: string }> }

export interface MetricSlaApplicability { state: 'applies' | 'not_applicable' | 'unit_mismatch' | 'not_evaluated' | 'blocks_start' | 'unknown'; text: string }

/**
 * An advisory hint on whether an SLA would find evidence, from the monitors a
 * scenario or run attaches. It never blocks a save: the run decides. A system
 * default that nothing reports simply does not apply; an SLA the scenario
 * authored expects evidence, so the same gap leaves it unjudged, and a
 * monitor SLA that cannot run at all stops the run from starting.
 */
export function metricSlaApplicability(sla: MetricSLA, context: { sources: readonly MetricSlaSourceLike[]; sourcesLoaded?: boolean; attachedSourceIds?: readonly string[]; monitoringEnabled?: boolean; subject: string; owner?: 'default' | 'scenario' }): MetricSlaApplicability {
  const owned = context.owner === 'scenario'
  // An SLA that is switched off is not part of a run at all: nothing to judge and nothing to block.
  if (owned && !sla.enabled) return { state: 'unknown', text: 'Off: not judged' }
  if (sla.family === 'network_latency') return { state: 'applies', text: 'Applies to every endpoint the controller probes. Distributed runs are not probed yet.' }
  // Device SLAs need no monitor: they read the device observer's own series.
  if (sla.family === 'device') return { state: 'unknown', text: 'Judged for each device a run\'s device observer (Appium) groups report; a run without one does not judge it.' }
  const unknown: MetricSlaApplicability = { state: 'unknown', text: 'Applicability is checked when the run starts' }
  if (!sla.metric.trim()) return unknown
  if (context.monitoringEnabled === false) return owned ? { state: 'blocks_start', text: 'A run cannot start with this SLA: run monitoring is off for this project' } : { state: 'not_applicable', text: 'Not applicable: run monitoring is off for this project' }
  // Without the project's monitors (still loading, or the load failed) nothing can be said yet.
  if (context.attachedSourceIds === undefined || context.sourcesLoaded === false) return unknown
  const sources = Array.isArray(context.sources) ? context.sources : []
  const metricsOf = (source: MetricSlaSourceLike) => (Array.isArray(source.metrics) ? source.metrics : [])
  if (owned && sla.source_id && !context.attachedSourceIds.includes(sla.source_id)) {
    const pinned = sources.find(source => source.id === sla.source_id)
    return { state: 'blocks_start', text: `A run cannot start with this SLA: ${pinned?.name || sla.source_id} is not attached to ${context.subject}` }
  }
  const attached = sources.filter(source => source.enabled !== false && context.attachedSourceIds?.includes(source.id) && (!sla.source_id || source.id === sla.source_id) && (!sla.pack || source.pack === sla.pack))
  const unit = sla.unit ?? ''
  const reporting = attached.filter(source => metricsOf(source).some(entry => entry.metric === sla.metric && entry.unit === unit))
  if (reporting.length > 0) return { state: 'applies', text: `Reported by ${reporting.map(source => source.name || source.id).join(', ')}` }
  // A dynamic pack (JMX, a text scrape) names its metrics only when it runs, so it may still report this one.
  if (attached.some(source => source.dynamic)) return unknown
  const unjudged = ' It would not be evaluated, which makes the run inconclusive when a breach is set to fail the run.'
  const otherUnits = [...new Set(attached.flatMap(source => metricsOf(source).filter(entry => entry.metric === sla.metric).map(entry => metricSlaUnitSuffix(entry.unit) || 'no unit')))]
  if (otherUnits.length > 0) {
    const mismatch = `attached monitors report this metric in ${otherUnits.join(', ')}, not ${metricSlaUnitSuffix(unit) || 'no unit'}`
    return owned ? { state: 'not_evaluated', text: `No evidence expected: ${mismatch}.${unjudged}` } : { state: 'unit_mismatch', text: `Not applicable: ${mismatch}` }
  }
  const missing = `no attached monitor reports ${sla.metric}${unit ? ` (${metricSlaUnitSuffix(unit)})` : ''}`
  return owned ? { state: 'not_evaluated', text: `No evidence expected: ${missing}.${unjudged}` } : { state: 'not_applicable', text: `Not applicable to ${context.subject}: ${missing}` }
}

/** "3 defaults (1 overridden, 1 off) · 2 scenario SLAs" for a scenario summary. */
export function metricSlaScenarioSummary(defaults: readonly MetricSLA[] | undefined, config: MetricSLAConfig | undefined, pinnedCount = 0): string {
  const enabled = (defaults ?? []).filter(sla => sla.enabled)
  const parts: string[] = []
  if (enabled.length > 0) {
    const choices = enabled.map(sla => metricSlaOverrideChoice(config?.overrides?.[sla.id]))
    const overridden = choices.filter(choice => choice === 'override').length
    const off = choices.filter(choice => choice === 'off').length
    const detail = [overridden ? `${overridden} overridden` : '', off ? `${off} off` : ''].filter(Boolean).join(', ')
    parts.push(`${enabled.length} ${enabled.length === 1 ? 'default' : 'defaults'}${detail ? ` (${detail})` : ''}`)
  }
  const added = (config?.additional ?? []).length
  if (added > 0) parts.push(`${added} scenario ${added === 1 ? 'SLA' : 'SLAs'}`)
  if (pinnedCount > 0) parts.push(`${pinnedCount} provider-pinned`)
  return parts.join(' · ')
}
