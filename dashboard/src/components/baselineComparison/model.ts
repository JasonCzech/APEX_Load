import { apiFetch, request } from '../../hooks/apiClient'
import type { MessagingSummary, TransactionResponseTimeSLAResult } from '../../types'
import { formatMetricSlaValue, metricSlaComparatorText, metricSlaStatisticLabel } from '../metricSlaModel'

export interface ComparisonPolicy {
  revision: number
  load_tolerance_pct: number
  latency_pct: number
  latency_ms: number
  throughput_pct: number
  error_points: number
  resource_pct: number
  group_mappings?: Record<string, string>
  resource_mappings?: ResourceMapping[]
}
export interface ResourceMapping {
  run_id: string; keys: string[]; identity: string; unit: string
  kind: 'gauge' | 'counter'; aggregation: 'sum' | 'mean' | 'max'
  group?: string; absolute_threshold?: number; confirmed: boolean
}
export interface RunIdentity {
  id: string; name: string; release_id: string; release_name: string; scenario_id: string
  status: string; vusers: number; peak_vusers: number; completed_at?: string; pinned: boolean; archive_available: boolean
}
export interface MeasurementWindow { start_seconds: number; end_seconds: number }
export interface LoadWindow extends MeasurementWindow { load: number; total_load: number; group: string; direction: string; mix: Record<string, number> }
export interface Measurement {
  java_http?: import('../../types/javaHttp').JavaHTTPSummary
  mean_statistic?: 'evaluation_grid_mean'
  available_statistics?: string[]
  messaging?: MessagingSummary
  samples: number; successes: number; errors: number; mean: number; min: number; max: number
  p50: number; p90: number; p95: number; p99: number; throughput: number; successful_throughput: number
  error_pct: number; coverage_pct: number; instances: number
  points?: { seconds: number; value: number; load: number }[]
  sla?: TransactionResponseTimeSLAResult[]
}
export interface ComparisonCell { measurement?: Measurement; window?: LoadWindow; qualification: string[]; approximate: boolean; delta?: number; delta_pct?: number }
export interface ComparisonRow {
  provider?: { name: 'prometheus'; backend_profile: string; query_id: string; definition_hash: string; statistic: string; evaluation_step_seconds: number; dimensions: Record<string, string>; entity_ids: Record<string, string>; display_labels?: Record<string, string> }
  id: string; name: string; group: string; protocol?: string; source: string; unit: string
  current?: Measurement; window?: LoadWindow; baselines: Record<string, ComparisonCell>
}
export interface ComparisonRequest { regression_identities?: string[]; regression_metrics?: string[]; regression_protocols?: string[]; regression_groups?: string[]; minimum_load?: number; maximum_load?: number; baseline_ids: string[]; policy?: ComparisonPolicy; windows?: Record<string, MeasurementWindow>; population: 'transaction' | 'action' | 'unknown'; allow_other_scenarios: boolean }
export interface TelemetryEvidence {
 metric_intervals: number; dropped_results?: number; max_sample_age_ms?: number
 run_id: string; retained_intervals: number; health_intervals: number; health_coverage_pct?: number; breached_interval_pct?: number
 summary?: { status: string; dropped_results?: number; max_sample_age_ms?: number }
 warnings: string[]
}
// One final-document metric tuple compared with one baseline: values only
// when algorithm, unit, lifecycle phase, frame scope, engine, device profile
// and runtime cohort all match, otherwise the first difference.
export interface BrowserDocumentComparison {
 baseline_id: string; metric: string; unit: string; group?: string; region?: string
 frame_scope: string; lifecycle_phase: string; engine: string; device_profile: string; cohort?: string
 comparable: boolean; reason?: string; current_final: number; baseline_final: number
 current_p75?: number; baseline_p75?: number; delta_p75?: number
}
// What decided how a run's telemetry was classified (C6).
export interface TelemetryRunProfile {
 run_id: string; policy_availability: 'available' | 'unavailable' | string; policy_hash?: string
 budgets?: { stage: string; enabled: boolean; limit_ms: number }[]; sustained_breach_window_ms?: number
 cadence_ms?: number; cadence_scope?: string
 policy_pin?: { kind: string; id: string; name: string; revision: number; sha256: string }
 // Segments when the run's telemetry policy changed while it ran (TEL-B).
 policy_segments?: number
 source_capabilities: string[]; workload_version?: number
 // The run's own telemetry verdict under its pinned acceptance policy (C7)
 // and its loss totals; verdicts are shown side by side, never compared.
 acceptance?: import('../../types').TelemetryAcceptanceVerdict
 // Set when the verdict was looked for; a comparison saved before verdicts has neither.
 acceptance_evaluated?: boolean
 loss?: { dropped_results?: { state: string; value: number; reason?: string } }
}
// Whether one baseline's whole-run telemetry health compares with the
// current run's, and the deltas (current minus baseline) when it does.
export interface TelemetryComparison {
 baseline_run_id: string; scope: 'whole_run' | string; comparable: boolean; reasons: string[]; notes?: string[]
 current: TelemetryRunProfile; baseline: TelemetryRunProfile
 breached_interval_pct_delta?: number; health_coverage_pct_delta?: number; breached_known_fraction_delta?: number
}
export interface ComparisonSnapshot {
 telemetry?: TelemetryEvidence[]
 telemetry_comparisons?: TelemetryComparison[]
 browser_documents?: BrowserDocumentComparison[]
 browser_soft_navigation?: 'unsupported'
 metric_slas?: MetricSlaComparison[]
  verdict?: { status: 'passed' | 'regressed' | 'not_evaluated'; evaluated: number; unavailable: number; metrics: string[]; evidence: { row_id: string; baseline_id: string; metric: string; status: string; reason?: string }[] }
  id: string; project_id: string; current: RunIdentity; baselines: RunIdentity[]; created_at: string; rule_version: string
  request: ComparisonRequest; policy: ComparisonPolicy; transactions: ComparisonRow[]; resources: ComparisonRow[]
  setup: { baseline_id: string; field: string; current: string; baseline: string; status: string }[]
  findings: { baseline_id: string; row_id: string; category: string; metric: string; message: string; status: string }[]
  warnings: string[]
}
export interface MetricSlaComparisonSide { status: string; observed?: number; unit: string; statistic: string; comparator: string; threshold: number; severity: string }
// One metric SLA across the compared runs. The server pairs the sides and key is its opaque pairing id: use it only
// as an identity, never parse it. description names the statistic and metric without a limit; each side carries the
// limit it was judged with.
export interface MetricSlaComparison { key: string; description: string; legacy?: boolean; current?: MetricSlaComparisonSide; baselines: Record<string, MetricSlaComparisonSide> }

/** The metric SLA rows a comparison shows: those judged by the current run or by one of its compared baselines. */
export function metricSlaComparisonRows(snapshot: Pick<ComparisonSnapshot, 'metric_slas' | 'baselines'> | null | undefined): MetricSlaComparison[] {
  if (!snapshot?.metric_slas?.length) return []
  return snapshot.metric_slas.filter(row => row.current !== undefined || snapshot.baselines.some(run => row.baselines?.[run.id] !== undefined))
}

/** The limit one side was judged with, such as "average at most 100 ms" (sides of one SLA may differ). */
export function metricSlaComparisonLimit(side: MetricSlaComparisonSide): string {
  return `${metricSlaStatisticLabel(side.statistic).toLowerCase()} ${metricSlaComparatorText(side.comparator)} ${formatMetricSlaValue(side.threshold, side.unit)}`
}

export const defaultPolicy: ComparisonPolicy = { revision: 0, load_tolerance_pct: 5, latency_pct: 10, latency_ms: 10, throughput_pct: 10, error_points: 1, resource_pct: 20 }
const runPath = (id: string) => `/tests/${encodeURIComponent(id)}`
/** A saved comparison for a run, listed so the report can reopen it. */
export interface SavedComparisonSummary {
  id: string
  created_at: string
  baselines: RunIdentity[]
  verdict?: string
}
export function comparisonVerdictLabel(status?: string): string {
  if (!status) return 'Not evaluated'
  const text = status.replace(/_/g, ' ')
  return text.charAt(0).toUpperCase() + text.slice(1)
}
export const comparisonApi = {
  candidates: (id: string, other: boolean, q: string, offset: number, signal?: AbortSignal) => request<{ runs: RunIdentity[]; total: number; suggested_baseline?: RunIdentity | null }>(`${runPath(id)}/baseline-candidates?${new URLSearchParams({ other_scenarios: String(other), q, offset: String(offset), limit: '50' })}`, { signal }),
  evaluate: (id: string, body: ComparisonRequest, signal?: AbortSignal) => request<ComparisonSnapshot>(`${runPath(id)}/baseline-comparisons`, { method: 'POST', body: JSON.stringify(body), signal, timeoutMs: 120000 }),
  saved: (id: string, signal?: AbortSignal) => request<{ comparisons: SavedComparisonSummary[] }>(`${runPath(id)}/baseline-comparisons`, { signal }),
  snapshot: (id: string, comparison: string, signal?: AbortSignal) => request<ComparisonSnapshot>(`${runPath(id)}/baseline-comparisons/${encodeURIComponent(comparison)}`, { signal }),
  policy: (scenario: string, signal?: AbortSignal) => request<ComparisonPolicy>(`/scenarios/${encodeURIComponent(scenario)}/comparison-policy`, { signal }),
  savePolicy: (scenario: string, policy: ComparisonPolicy) => request<ComparisonPolicy>(`/scenarios/${encodeURIComponent(scenario)}/comparison-policy`, { method: 'PUT', body: JSON.stringify(policy) }),
  download: async (id: string, comparison: string, format: string, profile = 'engineer') => {
    const params = new URLSearchParams({ comparison_id: comparison, profile })
    let path: string
    if (format === 'json' || format === 'evidence_csv') path = `${runPath(id)}/baseline-comparisons/${encodeURIComponent(comparison)}?format=${format === 'json' ? 'json' : 'csv'}`
    else if (format === 'html') path = `${runPath(id)}/report?${params}`
    else { params.set('format', format); path = `${runPath(id)}/archive/report?${params}` }
    const response = await apiFetch(path)
    if (!response.ok) throw new Error((await response.json()).error || 'Export failed')
    return response.blob()
  },
}
// number states a comparison value with the precision the exports and the
// findings use (Go comparisonNumber): whole numbers from 100, one decimal
// from 10, up to three below, three significant digits under 1.
export function number(value?: number): string {
  if (value === undefined || !Number.isFinite(value)) return 'Unavailable'
  const abs = Math.abs(value)
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : abs > 0 && abs < 1 ? Math.min(Math.ceil(-Math.log10(abs)) + 2, 12) : 3
  return (value === 0 ? 0 : value).toLocaleString(undefined, { maximumFractionDigits: digits })
}
// withUnit appends a unit the way the findings write it: "%" and rates
// ("/s") attach, other units follow a space.
export function withUnit(text: string, unit?: string): string {
  if (!unit || text === 'Unavailable') return text
  return unit === '%' || unit.startsWith('/') ? `${text}${unit}` : `${text} ${unit}`
}
export function difference(current?: number, baseline?: number, unit?: string): string {
  if (current === undefined || baseline === undefined) return 'Unavailable'
  const delta = current - baseline
  const sign = delta > 0 ? '+' : ''
  const pct = delta / Math.abs(baseline) * 100
  return `${sign}${withUnit(number(delta), unit === '%' ? 'pts' : unit)}${baseline === 0 ? ' · baseline zero' : ` (${sign}${pct.toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}%)`}`
}
// verdictBlockers say why a comparison evaluated no acceptance metric: the
// runs that did not complete, the setup that differs or could not be
// verified, and the comparability caveats most rows carry (Go
// evaluateBaselineRegression treats each of these as unavailable).
export function verdictBlockers(snapshot: ComparisonSnapshot): string[] {
  const out: string[] = []
  const incomplete = [snapshot.current, ...snapshot.baselines].filter(run => run.status !== 'COMPLETE').map(run => run.name || run.id)
  if (incomplete.length) out.push(`Not completed: ${incomplete.join(', ')}. Only completed runs are evaluated.`)
  const setup = [...new Set(snapshot.setup.filter(diff => diff.status !== 'match').map(diff => diff.field))]
  if (setup.length) out.push(`Setup differs or could not be verified: ${setup.join(', ')}. See Setup differences.`)
  const caveats = new Map<string, number>()
  for (const row of snapshot.transactions) {
    for (const cell of Object.values(row.baselines)) {
      for (const reason of cell?.qualification || []) {
        if (reason !== 'Fewer than 100 successful transaction samples') caveats.set(reason, (caveats.get(reason) || 0) + 1)
      }
    }
  }
  const top = [...caveats].sort((a, b) => b[1] - a[1]).slice(0, 3)
  if (top.length) out.push(`Comparability caveats: ${top.map(([reason, count]) => `${reason} (${count.toLocaleString()} ${count === 1 ? 'row' : 'rows'})`).join('; ')}.`)
  return out
}

// metricUnit is the unit of a transaction comparison metric.
export function metricUnit(metric: string): string {
  if (metric === 'samples') return ''
  if (metric === 'throughput' || metric === 'successful_throughput') return '/s'
  if (metric === 'error_pct') return '%'
  return 'ms'
}
export const metricOptions = [ ['p95', 'Successful P95'], ['mean', 'Successful mean'], ['p50', 'Successful P50'], ['p90', 'Successful P90'], ['p99', 'Successful P99'], ['min', 'Successful minimum'], ['max', 'Successful maximum'], ['throughput', 'Attempts/s'], ['successful_throughput', 'Successful TPS'], ['error_pct', 'Error rate'], ['samples', 'Sample count'] ] as const
export type Metric = typeof metricOptions[number][0]

export const comparisonColors = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)', 'var(--chart-4)', 'var(--chart-5, var(--accent))', 'var(--chart-6, var(--info))']

export function parseBaselineIds(initialBaseline: string | undefined, currentTestId: string): string[] {
  if (!initialBaseline) return []
  const seen = new Set<string>()
  for (const part of initialBaseline.split(',')) {
    const trimmed = part.trim()
    if (!trimmed || trimmed === currentTestId || seen.has(trimmed)) continue
    seen.add(trimmed)
    if (seen.size >= 5) break
  }
  return [...seen]
}

export function measurementValue(measurement: Measurement | undefined, key: keyof Measurement, resource = false): number | undefined {
  if (!measurement || (!resource && measurement.successes === 0 && ['mean', 'min', 'max', 'p50', 'p90', 'p95', 'p99'].includes(key))) return undefined
  if (measurement.available_statistics && !measurement.available_statistics.includes(key)) return undefined
  const value = measurement[key]
  return typeof value === 'number' ? value : undefined
}

export function resourceMeanLabel(row: ComparisonRow): string {
  return row.provider?.name === 'prometheus' ? row.provider.statistic === 'quantile' ? 'Mean of grid quantile estimates' : 'Mean of evaluation grid' : 'Time-weighted mean'
}

export function resourceProviderLabel(row: ComparisonRow): string {
  const provider = row.provider
  if (!provider) return ''
  const labels = Object.entries(provider.display_labels || provider.dimensions).map(([key, value]) => `${key}: ${value}`).join(', ')
  return `Prometheus · ${provider.query_id} · ${provider.evaluation_step_seconds}s grid${labels ? ` · ${labels}` : ''}`
}

// JSON objects returned by Go may have different key ordering from browser drafts.
// Compare semantic settings, preserving array order but sorting object keys.
export function comparisonRequestSignature(request: ComparisonRequest): string {
  const canonical = (value: unknown): unknown => {
    if (Array.isArray(value)) return value.map(canonical)
    if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).filter(([, child]) => child !== undefined).sort(([a], [b]) => a.localeCompare(b)).map(([key, child]) => [key, canonical(child)]))
    return value
  }
  const policy = request.policy && {
    ...request.policy,
    group_mappings: Object.keys(request.policy.group_mappings || {}).length ? request.policy.group_mappings : undefined,
    resource_mappings: request.policy.resource_mappings?.length ? request.policy.resource_mappings.map(mapping => ({ ...mapping, group: mapping.group || undefined, absolute_threshold: mapping.absolute_threshold || undefined })) : undefined,
  }
  return JSON.stringify(canonical([request.baseline_ids, policy, request.windows || {}, request.population, request.allow_other_scenarios, request.minimum_load || 0, request.maximum_load || 0, request.regression_metrics || [], request.regression_protocols || [], request.regression_groups || [], request.regression_identities || []]))
}

// Missing successful samples and incompatible resource units are not numeric changes.
export function comparisonMagnitude(row: ComparisonRow, metric: Metric, resource = false): number {
  const current = measurementValue(row.current, metric, resource)
  if (current === undefined || !Number.isFinite(current)) return 0
  return Math.max(0, ...Object.values(row.baselines).map(cell => {
    const baseline = measurementValue(cell.measurement, metric, resource)
    if (baseline === undefined || !Number.isFinite(baseline) || (resource && cell.delta === undefined)) return 0
    return Math.abs(current - baseline) / (Math.abs(baseline) || 1)
  }))
}
