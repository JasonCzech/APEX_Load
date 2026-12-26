import { deviceKindText } from '../deviceConditions'
import { apiFetch, request } from '../../hooks/apiClient'
import type { MessagingSummary, TransactionResponseTimeSLAResult } from '../../types'
import { appBuildText } from '../deviceAppText'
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
  /** The app build the run's devices measured (MP1.2); several builds are listed in app_version. */
  app_version?: string; app_build?: string
  status: string; vusers: number; peak_vusers: number; completed_at?: string; pinned: boolean; archive_available: boolean
  /** Why a run with a device observer has no device rows here (its run report could not be read). */
  devices_unavailable?: string
}
/** " · app 4.2.0 (120)" after a run's name; nothing when no app build is known. */
export function runAppSuffix(run: Pick<RunIdentity, 'app_version' | 'app_build'> | undefined): string {
  const build = appBuildText(run?.app_version, run?.app_build)
  return build ? ` · app ${build}` : ''
}
export interface MeasurementWindow { start_seconds: number; end_seconds: number }
export interface LoadWindow extends MeasurementWindow { load: number; total_load: number; group: string; direction: string; mix: Record<string, number> }
export interface Measurement {
  java_http?: import('../../types/javaHttp').JavaHTTPSummary
  mean_statistic?: 'evaluation_grid_mean'
  available_statistics?: string[]
  messaging?: MessagingSummary
  /** Every attempt, timed or not: set when some were not timed, which samples and successes leave out. Throughput and error rate cover them all. */
  attempts?: number
  /** Samples whose time may include the mobile driver's wait for a still app. */
  idle_wait_samples?: number
  samples: number; successes: number; errors: number; mean: number; min: number; max: number
  p50: number; p90: number; p95: number; p99: number; throughput: number; successful_throughput: number
  error_pct: number; coverage_pct: number; instances: number
  points?: { seconds: number; value: number; load: number }[]
  sla?: TransactionResponseTimeSLAResult[]
  /** A device observer row's measures (snapshot `devices` rows only). */
  device?: DeviceMeasurement
}
// One device and step of a run (no step: the device's whole run), from its run report's device experience (MP7.2).
export interface DeviceMeasurement {
  device: string; device_label?: string; device_kind?: string; group?: string; vuser_id?: number; step?: string; runs?: number; failed?: number
  /** Successful runs with no UI time because the screen was already there before the command. */
  ready_before_tap?: number
  /** UI times (launch times on a launch step) behind the P90; a regression verdict needs 100 on each side. */
  ui_samples?: number; idle_wait_samples?: number; launch?: boolean; ui_p90_ms?: number; launch_p90_ms?: number
  /** The launches behind the P90, by the mode that happened. */
  launch_cold?: number; launch_warm?: number
  /** memory_label_shared: several device observer VUsers used the label, so the maximum is over all of them. */
  memory_max_mb?: number; memory_label_shared?: boolean; crashes?: number; not_responding?: number; not_responding_unavailable?: string; unavailable?: string
}
export interface ComparisonCell { measurement?: Measurement; window?: LoadWindow; qualification: string[]; approximate: boolean; delta?: number; delta_pct?: number }
export interface ComparisonRow {
  provider?: { name: 'prometheus'; backend_profile: string; query_id: string; definition_hash: string; statistic: string; evaluation_step_seconds: number; dimensions: Record<string, string>; entity_ids: Record<string, string>; display_labels?: Record<string, string> }
  id: string; name: string; group: string; protocol?: string; source: string; unit: string
  current?: Measurement; window?: LoadWindow; baselines: Record<string, ComparisonCell>
  /** Device rows only: the device (its label, with group and VUser when a compared run shares it); `group` is then the device observer group. */
  device?: string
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
 /** Device observer rows: per device and step, plus one whole-run row per device. Not windowed; paired by device and step name. */
 devices?: ComparisonRow[]
 /** Which iOS devices were simulators, not confirmed or hot, and how their conditions differ from a baseline's. */
 device_notes?: string[]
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
// evaluateBaselineRegression treats each of these as unavailable). Transaction
// rows and device step rows each count only when one of their metrics was
// asked for, and a device row only where the verdict held it back; a baseline
// no device step could be compared with is named too.
export function verdictBlockers(snapshot: ComparisonSnapshot): string[] {
  const out: string[] = []
  const incomplete = [snapshot.current, ...snapshot.baselines].filter(run => run.status !== 'COMPLETE').map(run => run.name || run.id)
  if (incomplete.length) out.push(`Not completed: ${incomplete.join(', ')}. Only completed runs are evaluated.`)
  const setup = [...new Set(snapshot.setup.filter(diff => diff.status !== 'match').map(diff => diff.field))]
  if (setup.length) out.push(`Setup differs or could not be verified: ${setup.join(', ')}. See Setup differences.`)
  const requested = requestedMetricKinds(snapshot)
  const caveats = (rows: ComparisonRow[], counted: (row: ComparisonRow, baselineId: string) => boolean = () => true) => {
    const counts = new Map<string, number>()
    for (const row of rows) {
      for (const [baselineId, cell] of Object.entries(row.baselines)) {
        if (!counted(row, baselineId)) continue
        for (const reason of cell?.qualification || []) {
          if (reason !== 'Fewer than 100 successful transaction samples') counts.set(reason, (counts.get(reason) || 0) + 1)
        }
      }
    }
    const top = [...counts].sort((a, b) => b[1] - a[1]).slice(0, 3)
    return top.map(([reason, count]) => `${reason} (${count.toLocaleString()} ${count === 1 ? 'row' : 'rows'})`).join('; ')
  }
  const transactions = requested.transaction ? caveats(snapshot.transactions) : ''
  if (transactions) out.push(`Comparability caveats: ${transactions}.`)
  const missing = heldEvidenceWithoutRow(snapshot)
  if (requested.device || missing.length) {
    // The evidence holds only the rows the metrics and the acceptance filters selected.
    const held = heldDevicePairs(snapshot)
    const devices = caveats(snapshot.devices ?? [], (row, baselineId) => held.has(devicePair(row.id, baselineId)))
    if (devices) out.push(`Device steps: ${devices}.`)
    for (const text of new Set(missing.map(entry => {
      const run = snapshot.baselines.find(item => item.id === entry.baseline_id)
      return `${entry.metric.replace(/_/g, ' ')}${run ? ` against ${run.name || run.id}` : ''}: ${entry.reason}.`
    }))) out.push(text)
  }
  return out
}

/** Which rows the requested acceptance metrics judge; none requested means the transaction defaults. */
function requestedMetricKinds(snapshot: ComparisonSnapshot): { transaction: boolean; device: boolean } {
  const metrics = snapshot.request.regression_metrics?.length ? snapshot.request.regression_metrics : snapshot.verdict?.metrics ?? []
  return { transaction: !metrics.length || metrics.some(metric => !isDeviceRegressionMetric(metric)), device: metrics.some(isDeviceRegressionMetric) }
}

/** The device checks that gave no verdict. */
function heldDeviceEvidence(snapshot: ComparisonSnapshot) {
  return (snapshot.verdict?.evidence ?? []).filter(entry => isDeviceRegressionMetric(entry.metric) && entry.status === 'not_evaluated')
}

/** The checks against a baseline that no row stands for: a device metric no step compared, and a metric held back because a device group lost runs or measured nothing, over all its devices. */
function heldEvidenceWithoutRow(snapshot: ComparisonSnapshot) {
  return (snapshot.verdict?.evidence ?? []).filter(entry => !entry.row_id && entry.baseline_id && entry.reason && entry.status === 'not_evaluated')
}

const devicePair = (rowId: string, baselineId: string) => `${rowId}\n${baselineId}`

/** The device rows and baselines those checks were about. */
function heldDevicePairs(snapshot: ComparisonSnapshot): Set<string> {
  return new Set(heldDeviceEvidence(snapshot).map(entry => devicePair(entry.row_id, entry.baseline_id)))
}

/** What to change when no acceptance metric could be evaluated, for the kinds of metric that were asked for. */
export function verdictAdvice(snapshot: ComparisonSnapshot): string {
  const requested = requestedMetricKinds(snapshot)
  const out = ['Choose a baseline whose run completed with the same setup, or confirm the setup differences, then apply the comparison again.']
  if (requested.transaction) out.push('Latency checks also need 100 successful samples with a response time (1,000 for P99) in both runs; throughput and error-rate checks need 100 attempts.')
  if (requested.device) out.push('Device UI and launch P90 need the same device and step in both runs, with 100 UI times (launch times) of the step in each: a short device observer run has too few, so run it for longer or for more iterations.')
  // The evidence names one reason per row (too few samples first), so the mix is read from the held rows themselves.
  const held = heldDevicePairs(snapshot)
  const heldFor = (start: string) => (snapshot.devices ?? []).some(row => Object.entries(row.baselines).some(([baselineId, cell]) => held.has(devicePair(row.id, baselineId)) && cell?.qualification?.some(reason => reason.startsWith(start))))
  if (heldFor('More runs failed than')) out.push('A device step with more failed runs than in the baseline gets no pass, because its times leave the failed runs out. Open the failed runs to see why they failed.')
  if (heldFor('More runs failed or were not timed')) out.push('A device step with more failed or untimed runs than in the baseline gets no pass, because its times leave those runs out. Open the run to see why they failed or were not timed.')
  if (heldFor('The baseline had more runs')) out.push('A slower device step is not judged when the runs its baseline lost could explain it, because the baseline\u2019s times leave those runs out. Compare with a baseline that lost fewer.')
  if (heldEvidenceWithoutRow(snapshot).some(entry => entry.reason?.startsWith('More runs failed'))) out.push('The response times get no pass when a device step has clearly more failed or untimed runs than in the baseline, counted over all devices of its group, because they leave those runs out. Open the run to see why they failed or were not timed.')
  if (heldEvidenceWithoutRow(snapshot).some(entry => entry.reason?.startsWith('Runs failed or were not timed in a step that the baseline does not have'))) out.push('The response times get no pass when a device step that is new or was renamed has clearly lost runs, because the baseline has no step of that name to compare them with. Compare with a baseline that has the step under the same name, or open the run to see why its runs failed or were not timed.')
  const heldForMissing = (start: string) => heldEvidenceWithoutRow(snapshot).some(entry => entry.reason?.startsWith(start))
  if (heldForMissing('Nothing was measured on the devices of a group')) out.push('A comparison gets no pass when a selected device group measured nothing in the current run, whatever its baseline measured. Init and teardown steps do not count as measured. Open the run to see why no device was measured, then run the test again. To judge only the other groups, choose them for acceptance.')
  if (heldForMissing('More devices never opened a session')) out.push('The response times and the error rate get no pass when more devices than in the baseline never opened a session, because nothing was measured on them. Open the run to see why, then run the test again.')
  if (heldForMissing('Fewer runs were measured than in the baseline')) out.push('The response times and the error rate get no pass when a device group measured clearly fewer runs than in the baseline because a device session or an init step failed, or its data ran out. Open the run to see why, then run the test again.')
  if (heldFor('Launch times mix')) {
    out.push('A launch step that mixes cold and warm launches needs at least 95% of them in one mode, the same one in both runs. Set the same params.mode in both: cold when the system often ends the app in the background, warm for an app the system keeps alive.')
  }
  return out.join(' ')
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

/** The device regression metrics the comparison accepts (pkg/api baselineRegressionMetrics). */
export const DEVICE_REGRESSION_METRICS = ['device_ui_p90', 'device_launch_p90'] as const

function isDeviceRegressionMetric(metric: string): boolean {
  return (DEVICE_REGRESSION_METRICS as readonly string[]).includes(metric)
}

/** The element id of a device row in the Devices table, which a device finding's "View evidence" scrolls to. */
export function deviceRowElementId(rowId: string): string {
  return `bc-device-row-${rowId.replace(/[^A-Za-z0-9_-]/g, '-')}`
}

/** Device rows grouped by device, whole-run row first, as the server sorts them. */
export function deviceComparisonRows(snapshot: Pick<ComparisonSnapshot, 'devices'> | null | undefined): ComparisonRow[] {
  return snapshot?.devices ?? []
}

/** A device row's headline figure: launch or UI P90 on a step row, memory and crashes (or why there are none) on the whole-run row. */
export function deviceMeasurementText(measurement: Measurement | undefined, run?: RunIdentity): string {
  const device = measurement?.device
  if (!device) return run?.devices_unavailable ? 'Not available' : 'Not in this run'
  const kind = deviceKindText(device.device_kind)
  return `${deviceFiguresText(device, measurementValue(measurement, 'p50'))}${kind ? ` · ${kind}` : ''}`
}

/** A step row's figures apart, for the Devices table's columns. p90 is the launch P90 on a launch step; detail is what qualifies it. */
export interface DeviceStepFigures { p90?: number; unavailable?: string; detail: string; failed: string; notTimed: string; alreadyThere?: number }

export function deviceStepFigures(measurement: Measurement | undefined): DeviceStepFigures | undefined {
  const device = measurement?.device
  if (!device?.step) return undefined
  const p90 = device.launch ? device.launch_p90_ms : device.ui_p90_ms
  const runs = device.runs ?? 0
  const median = measurementValue(measurement, 'p50')
  const cold = device.launch_cold ?? 0
  const warm = device.launch_warm ?? 0
  const detail = [
    p90 !== undefined && median ? `median ${Math.round(median)} ms` : '',
    p90 !== undefined ? `${device.ui_samples ?? 0} samples` : '',
    device.launch ? `launch time${cold + warm > 0 ? ` (${cold} cold, ${warm} warm)` : ''}` : '',
    p90 !== undefined && device.idle_wait_samples ? `${device.idle_wait_samples} may include the driver's idle wait` : '',
    deviceKindText(device.device_kind),
  ].filter(Boolean).join(' · ')
  return {
    p90, detail,
    unavailable: p90 === undefined ? device.unavailable || 'No UI time' : undefined,
    failed: runs ? `${device.failed ?? 0} of ${runs}` : '—',
    alreadyThere: device.ready_before_tap || undefined,
    notTimed: runs ? String(Math.max(0, runs - (device.failed ?? 0) - (device.ui_samples ?? 0))) : '—',
  }
}

/** The P90's change from a baseline, with its sign and percent; '—' when one side has none. */
export function deviceChangeText(delta: number | undefined, pct: number | undefined, baseline: number | undefined): string {
  if (delta === undefined) return '—'
  const share = pct ?? (baseline ? delta / baseline * 100 : undefined)
  const sign = (value: number) => value > 0 ? '+' : ''
  return `${sign(delta)}${Math.round(delta)} ms${share === undefined ? '' : ` (${sign(share)}${share.toFixed(1)}%)`}`
}

/** How far the baselines' own P90s of a step are apart: with two runs of the same kind, the run-to-run noise. */
export function deviceBaselineSpreadText(values: ReadonlyArray<number | undefined>): string {
  const known = values.filter((value): value is number => value !== undefined)
  if (known.length < 2) return '—'
  const low = Math.min(...known)
  const spread = Math.max(...known) - low
  return `${Math.round(spread)} ms${low ? ` (${(spread / low * 100).toFixed(1)}%)` : ''}`
}

// A step's times cover its successful, timed runs only, so the failed and untimed runs are always named beside them.
function deviceFiguresText(device: DeviceMeasurement, median: number | undefined): string {
  if (!device.step) {
    const parts: string[] = []
    if (device.memory_max_mb !== undefined) parts.push(`memory max ${device.memory_max_mb.toFixed(1)} MiB${device.memory_label_shared ? ' (over every VUser on this device label)' : ''}`)
    if (device.crashes !== undefined) parts.push(`${device.crashes} crash${device.crashes === 1 ? '' : 'es'}`)
    if (device.not_responding !== undefined) parts.push(`${device.not_responding} not responding`)
    else if (device.not_responding_unavailable) parts.push(`not responding ${device.not_responding_unavailable}`)
    if (!parts.length) return device.unavailable || 'No figures'
    if (device.crashes === undefined && device.unavailable) parts.push(`crashes not available: ${device.unavailable}`)
    return parts.join(' · ')
  }
  const p90 = device.launch ? device.launch_p90_ms : device.ui_p90_ms
  const runs = device.runs ?? 0
  const failed = `${device.failed ?? 0} of ${runs} runs failed`
  if (p90 === undefined) return `${device.unavailable || 'No UI time'}${runs ? ` · ${failed}` : ''}`
  const notTimed = Math.max(0, runs - (device.failed ?? 0) - (device.ui_samples ?? 0))
  const cold = device.launch_cold ?? 0
  const warm = device.launch_warm ?? 0
  const modes = device.launch && cold + warm > 0 ? ` (${cold} cold, ${warm} warm)` : ''
  return `${device.launch ? 'launch' : 'UI'} P90 ${Math.round(p90)} ms${median ? ` · median ${Math.round(median)} ms` : ''} · ${device.ui_samples ?? 0} samples${modes}${runs ? ` · ${failed} · ${notTimed} not timed` : ''}${device.idle_wait_samples ? ` · ${device.idle_wait_samples} may include the driver's idle wait` : ''}`
}
