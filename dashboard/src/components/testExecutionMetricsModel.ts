import { LiveMetrics, MetricsHistoryPoint } from '../types'
import { resourceImpactHistoryValues } from './generatorImpact'
import { routeLatencySeriesValuesForTarget } from './latencySeries'
import { groupTransactionTpsSeriesKey, transactionChartSeriesKey, transactionCountKey } from './transactionChartSeries'
import { deviceHistoryValues } from './deviceHistorySeries'
import { hasNoResponseTime } from '../utils/responseTime'

export type { ExecutionChartSummary } from './testExecutionArchiveChartModel'

export function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

export function finiteOrNull(value: number | null | undefined): number | null {
  return finiteNumber(value) ? value : null
}

export function rounded(value: number | undefined, precision = 10) {
  return Math.round((value ?? 0) * precision) / precision
}

// roundedOrNull rounds a present value; a value the interval did not carry is
// null, a gap on the charts and in every min/mean/max, never a measured 0.
function roundedOrNull(value: number | null | undefined, precision = 10) {
  return typeof value === 'number' && Number.isFinite(value) ? Math.round(value * precision) / precision : null
}

// roundedOptional rounds a present value but preserves `undefined`, so a metric
// the server omitted (e.g. a group's p95) stays a gap rather than becoming a
// misleading 0. This keeps the live mapper consistent with the archive mapper,
// which passes raw values through.
export function roundedOptional(value: number | undefined, precision = 10) {
  return typeof value === 'number' ? Math.round(value * precision) / precision : undefined
}

/**
 * Server time is TTFB minus connection setup. The engine measures TTFB from the
 * start of the request (pkg/protocol/http/http.go GotFirstResponseByte), so raw
 * TTFB already contains DNS, connect and TLS; stacking it on top of them
 * double-counts the setup phases.
 *
 * The controller sends `avg_server_ms` when it knows which samples got no first
 * byte (their setup is not part of any TTFB), and that exact figure wins. A
 * point from an older generator lacks it, so the averages are subtracted.
 */
export function serverPhaseMs(metric: Pick<LiveMetrics, 'avg_ttfb_ms' | 'avg_dns_ms' | 'avg_connect_ms' | 'avg_tls_ms' | 'avg_server_ms'>) {
  if (typeof metric.avg_server_ms === 'number') return Math.max(0, metric.avg_server_ms)
  if (typeof metric.avg_ttfb_ms !== 'number') return undefined
  const setup = (metric.avg_dns_ms ?? 0) + (metric.avg_connect_ms ?? 0) + (metric.avg_tls_ms ?? 0)
  return Math.max(0, metric.avg_ttfb_ms - setup)
}

type NetworkPhaseFields = Pick<LiveMetrics, 'avg_dns_ms' | 'avg_connect_ms' | 'avg_tls_ms' | 'avg_ttfb_ms' | 'avg_wait_ms' | 'avg_server_ms' | 'avg_no_response_ms' | 'phase_percentiles'>

/**
 * Network-phase breakdown from real VU traffic (kept distinct from the
 * synthetic route-latency probe), shared by live points and archived interval
 * summaries. Optional so an absent phase stays a gap.
 */
const PHASE_PERCENTILE_FIELDS = [
  ['dns', 'Dns'], ['connect', 'Connect'], ['tls', 'Tls'], ['server', 'Server'], ['download', 'Download'],
] as const

function roundPhaseMs(value: number | undefined): number | undefined {
  if (typeof value !== 'number' || !Number.isFinite(value)) return undefined
  const tenth = Math.round(value * 10) / 10
  return value > 0 && tenth === 0 ? Math.round(value * 1000) / 1000 : tenth
}

/**
 * Per-phase percentiles of an interval as history values (txDnsP95Ms …). A
 * phase with no samples, or a set the generator did not send, adds nothing:
 * unknown stays a gap, never 0.
 */
function networkPhasePercentileValues(set: NetworkPhaseFields['phase_percentiles']): Partial<MetricsHistoryPoint> {
  const out: Record<string, number> = {}
  if (!set) return out
  for (const [phase, name] of PHASE_PERCENTILE_FIELDS) {
    const stats = set[phase]
    if (!stats || !(stats.samples > 0)) continue
    for (const [suffix, value] of [['P50', stats.p50_ms], ['P90', stats.p90_ms], ['P95', stats.p95_ms], ['P99', stats.p99_ms]] as const) {
      const roundedValue = roundPhaseMs(value)
      if (roundedValue !== undefined) out[`tx${name}${suffix}Ms`] = roundedValue
    }
  }
  return out
}

export function networkPhaseHistoryValues(metric: NetworkPhaseFields): Partial<MetricsHistoryPoint> {
  return {
    ...networkPhasePercentileValues(metric.phase_percentiles),
    txDnsMs: roundPhaseMs(metric.avg_dns_ms),
    txConnectMs: roundPhaseMs(metric.avg_connect_ms),
    txTlsMs: roundPhaseMs(metric.avg_tls_ms),
    txTtfbMs: roundPhaseMs(metric.avg_ttfb_ms),
    txServerMs: roundPhaseMs(serverPhaseMs(metric)),
    // avg_wait_ms is the download tail (duration - TTFB), not server wait; with
    // known observations it counts only samples that got a first byte.
    txDownloadMs: roundPhaseMs(metric.avg_wait_ms),
    // Time after setup of samples that never got a first byte (timeouts,
    // connection failures, protocols without TTFB), so the stack still adds
    // up to avg_response_ms. Absent from an older generator.
    txNoResponseMs: roundPhaseMs(metric.avg_no_response_ms),
  }
}

/** Whether a sample carries a TPS target, its own or a group's: a goal or traffic-profile run. */
function isGoalSample(metric: LiveMetrics): boolean {
  if (typeof metric.target_tps === 'number' && Number.isFinite(metric.target_tps)) return true
  return Object.values(metric.groups ?? {}).some(group => typeof group?.target_tps === 'number' && Number.isFinite(group.target_tps))
}

function roundedHistoryValues(values: Partial<MetricsHistoryPoint>) {
  return Object.entries(values).reduce((acc, [key, value]) => {
    if (typeof value === 'number') {
      acc[key] = rounded(value)
    }
    return acc
  }, {} as Record<string, number>)
}

export function mapExecutionMetricToHistoryPoint(metric: LiveMetrics): MetricsHistoryPoint {
  const goalRun = isGoalSample(metric)
  const point: MetricsHistoryPoint = {
    time: new Date(metric.timestamp).toLocaleTimeString(),
    timestampMs: Date.parse(metric.timestamp),
    vusers: metric.active_vusers,
    tps: roundedOrNull(metric.tps),
    requestRate: rounded(metric.request_rate),
    targetTps: metric.target_tps,
    ...(typeof metric.attempted_tps === 'number' && metric.attempted_tps > 0 ? { attemptedTps: metric.attempted_tps } : {}),
    // A goal run is judged on the TPS as measured: tps is rounded to 0.1 for
    // display, which reads 0.54 against a 0.54 target as 7 % under.
    ...(goalRun && typeof metric.tps === 'number' && Number.isFinite(metric.tps) ? { exactTps: metric.tps } : {}),
    // A response time the point did not carry is unknown, not 0 ms. A present
    // 0 is kept: the Test execution charts carry it forward as before.
    avgMs: roundedOrNull(metric.avg_response_ms),
    errorPct: rounded(metric.error_pct || 0, 100),
    ...(typeof metric.sla_eligible === 'number'
      && Number.isFinite(metric.sla_eligible)
      && typeof metric.sla_missed === 'number'
      && Number.isFinite(metric.sla_missed)
      ? { slaEligible: metric.sla_eligible, slaMissed: metric.sla_missed }
      : {}),
    p50: roundedOrNull(metric.p50_ms),
    p90: roundedOrNull(metric.p90_ms),
    p95: roundedOrNull(metric.p95_ms),
    p99: roundedOrNull(metric.p99_ms),
    ...(hasNoResponseTime(metric) ? { responseNotTimed: 1 } : {}),
    cpuProcess: rounded(metric.resources?.cpu_process_pct),
    cpuFree: rounded(metric.resources?.cpu_free_pct),
    memProcess: rounded(metric.resources?.mem_process_mb),
    memFree: rounded(metric.resources?.mem_free_mb),
    netSent: rounded(metric.resources?.net_sent_kbps),
    netRecv: rounded(metric.resources?.net_recv_kbps),
    diskRead: rounded(metric.resources?.disk_read_kbps),
    diskWrite: rounded(metric.resources?.disk_write_kbps),
    cpuProcessMax: roundedOptional(metric.resources?.cpu_process_pct_max),
    ...networkPhaseHistoryValues(metric),
    // Error taxonomy counts (0 is meaningful for a class, so use rounded()).
    errTimeout: rounded(metric.error_breakdown?.timeout),
    errConnection: rounded(metric.error_breakdown?.connection),
    errHttp4xx: rounded(metric.error_breakdown?.http_4xx),
    errHttp5xx: rounded(metric.error_breakdown?.http_5xx),
    errAssertion: rounded(metric.error_breakdown?.assertion),
    errResourceLimit: rounded(metric.error_breakdown?.resource_limit),
    errSessionLost: rounded(metric.error_breakdown?.session_lost),
    errAppCrash: rounded(metric.error_breakdown?.app_crash),
    errAppNotResponding: rounded(metric.error_breakdown?.app_not_responding),
    errOther: rounded(metric.error_breakdown?.other),
    llmTtftP50Ms: roundedOptional(metric.llm?.summary?.p50_ttft_ms),
    llmTtftP95Ms: roundedOptional(metric.llm?.summary?.p95_ttft_ms),
    llmTtftP99Ms: roundedOptional(metric.llm?.summary?.p99_ttft_ms),
    llmTpotP50Ms: roundedOptional(metric.llm?.summary?.p50_tpot_ms),
    llmTpotP95Ms: roundedOptional(metric.llm?.summary?.p95_tpot_ms),
    llmItlP99Ms: roundedOptional(metric.llm?.summary?.p99_itl_ms),
    llmOutputTokensPerSec: roundedOptional(metric.llm?.output_tokens_per_sec),
    llmInputTokensPerSec: roundedOptional(metric.llm?.input_tokens_per_sec),
    llmGoodputPct: roundedOptional(metric.llm?.goodput_pct),
    llmThrottleRatePct: roundedOptional(metric.llm?.throttle_rate_pct),
    ...roundedHistoryValues(resourceImpactHistoryValues(metric.resources)),
  }

  const jmsTransactions = Object.values(metric.transactions ?? {}).filter((tx) => tx.dependency_type?.startsWith('jms_') && tx.server_telemetry)
  if (jmsTransactions.length > 0) {
    let lagSamples = 0
    let lagSum = 0
    let lagPeak = 0

    jmsTransactions.forEach((tx) => {
      const samples = tx.server_telemetry?.consumer_lag_samples ?? ((tx.server_telemetry?.avg_consumer_lag_ms ?? 0) > 0 ? tx.server_telemetry?.samples ?? 0 : 0)
      const avgLag = tx.server_telemetry?.avg_consumer_lag_ms ?? 0
      if (samples > 0 && Number.isFinite(avgLag)) {
        lagSamples += samples
        lagSum += avgLag * samples
      }
      const maxLag = tx.server_telemetry?.max_consumer_lag_ms ?? 0
      if (maxLag > lagPeak) {
        lagPeak = maxLag
      }
    })

    if (lagSamples > 0) {
      point.jmsConsumerLagMs = lagSum / lagSamples
    }
    if (lagSamples > 0) {
      point.jmsPeakConsumerLagMs = lagPeak
    }
  }

  if (metric.groups) {
    Object.entries(metric.groups).forEach(([name, groupMetric]) => {
      point[`${name}_tps`] = rounded(groupMetric.tps)
      if (goalRun && typeof groupMetric.tps === 'number' && Number.isFinite(groupMetric.tps)) point[`${name}_exactTps`] = groupMetric.tps
      point[`${name}_requestRate`] = rounded(groupMetric.request_rate)
      // A running total, kept exact: journeys per minute come from its change.
      if (typeof groupMetric.completed_iterations === 'number') point[`${name}_iterations`] = groupMetric.completed_iterations
      point[`${name}_avgMs`] = rounded(groupMetric.avg_response_ms)
      point[`${name}_vusers`] = groupMetric.vusers
      point[`${name}_transactions`] = groupMetric.transactions
      point[`${name}_errors`] = groupMetric.errors
      if (groupMetric.not_timed) point[`${name}_notTimed`] = groupMetric.not_timed
      point[`${name}_targetTps`] = groupMetric.target_tps
      if (typeof groupMetric.attempted_tps === 'number' && groupMetric.attempted_tps > 0) point[`${name}_attemptedTps`] = groupMetric.attempted_tps
      point[`${name}_p50`] = roundedOptional(groupMetric.p50_ms)
      point[`${name}_p90`] = roundedOptional(groupMetric.p90_ms)
      point[`${name}_p95`] = roundedOptional(groupMetric.p95_ms)
      point[`${name}_p99`] = roundedOptional(groupMetric.p99_ms)
      const attempts = (groupMetric.transactions ?? 0) + (groupMetric.errors ?? 0)
      point[`${name}_errorPct`] = attempts > 0 ? rounded((groupMetric.errors ?? 0) / attempts * 100, 100) : 0
    })
  }

  if (metric.transactions) {
    Object.entries(metric.transactions).forEach(([fallbackName, transactionMetric]) => {
      const name = transactionMetric.name?.trim() || fallbackName
      if (!name) return
      point[transactionChartSeriesKey(name, 'tps')] = roundedOptional(transactionMetric.tps)
      point[transactionChartSeriesKey(name, 'avgMs')] = rounded(transactionMetric.avg_ms)
      if (transactionMetric.not_timed) point[transactionCountKey(name, 'notTimed')] = transactionMetric.not_timed
      point[transactionChartSeriesKey(name, 'errorPct')] = transactionMetric.count > 0
        ? rounded(transactionMetric.errors / transactionMetric.count * 100, 100)
        : 0
      // Percentiles stay optional: a transaction that reported none must leave a
      // gap on the P-value graphs rather than a misleading 0 ms line.
      point[transactionChartSeriesKey(name, 'p50')] = roundedOptional(transactionMetric.p50_ms)
      point[transactionChartSeriesKey(name, 'p90')] = roundedOptional(transactionMetric.p90_ms)
      point[transactionChartSeriesKey(name, 'p95')] = roundedOptional(transactionMetric.p95_ms)
      point[transactionChartSeriesKey(name, 'p99')] = roundedOptional(transactionMetric.p99_ms)
      if (
        typeof transactionMetric.sla_eligible === 'number'
        && Number.isFinite(transactionMetric.sla_eligible)
        && typeof transactionMetric.sla_missed === 'number'
        && Number.isFinite(transactionMetric.sla_missed)
      ) {
        point[transactionChartSeriesKey(name, 'slaEligible')] = transactionMetric.sla_eligible
        point[transactionChartSeriesKey(name, 'slaMissed')] = transactionMetric.sla_missed
      }
      // Each group's own rate: its share, or the whole when one group ran it.
      const shares = Object.entries(transactionMetric.by_group ?? {})
      if (shares.length > 1) shares.forEach(([group, share]) => { point[groupTransactionTpsSeriesKey(group, name)] = roundedOptional(share?.tps) })
      else if (transactionMetric.groups?.length === 1) point[groupTransactionTpsSeriesKey(transactionMetric.groups[0], name)] = roundedOptional(transactionMetric.tps)
    })
  }

  if (metric.latency?.targets) {
    metric.latency.targets.forEach((target) => {
      Object.assign(point, routeLatencySeriesValuesForTarget(target))
    })
  }
  if (metric.device) Object.assign(point, deviceHistoryValues(metric.device))

  return point
}

export function mapExecutionHistory(history: LiveMetrics[] | undefined): MetricsHistoryPoint[] {
  if (!history?.length) {
    return []
  }

  return history.map(mapExecutionMetricToHistoryPoint)
}

// Trailing window for the Ops View top-line TPS/ART averages.
export const HERO_METRIC_AVERAGE_WINDOW_MS = 10_000
/** The trailing average window, e.g. "10 s". */
export const RECENT_AVERAGE_WINDOW = `${HERO_METRIC_AVERAGE_WINDOW_MS / 1000} s`
/** Names the trailing average in labels, e.g. "TPS (10 s avg)". */
export const RECENT_AVERAGE_LABEL = `${RECENT_AVERAGE_WINDOW} avg`

export interface RecentMetricAverages {
  tps?: number
  art?: number
  /** Requests per second, over the same samples as tps. */
  requestRate?: number
  /** Each named group's TPS and requests per second, over the same samples; a group no sample carries is left out. */
  groups?: Record<string, { tps: number; requestRate: number }>
  /** Each named transaction's TPS, over the same samples; a transaction no sample carries is left out. */
  transactions?: Record<string, number>
  /** Each named group's rate of a transaction, keyed by groupTransactionKey, over the same samples; one no sample carries is left out. */
  groupTransactions?: Record<string, number>
}

/** The groups and transactions to average beside the run. */
export interface RecentMetricAverageNames {
  groups?: readonly string[]
  transactions?: readonly string[]
  /** Group and transaction pairs. */
  groupTransactions?: ReadonlyArray<readonly [group: string, transaction: string]>
}

/** Names one group's rate of a transaction in RecentMetricAverages.groupTransactions. */
export function groupTransactionKey(group: string, transaction: string) {
  return `${group}\u0000${transaction}`
}

function seriesValue(point: MetricsHistoryPoint, key: string): number | undefined {
  const value = point[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined
}

// recentMetricAverages computes trailing-window (default 10s) averages of TPS and
// ART from the live metrics history, so the Ops View top-line cards read as a
// smoothed 10-second average instead of a single jittery 1-second sample.
//
// The window is anchored on the most recent real sample's timestamp (data-
// relative, not wall-clock, so it works for replayed/paused streams too). TPS is
// the mean of per-second throughput across the window. ART is throughput-weighted
// — each window's average response time is weighted by its TPS, a proxy for the
// number of completed transactions — so busy seconds count more than quiet ones;
// it falls back to a plain mean when the window had no throughput. Gap-spacer and
// value-less rows are ignored. Returns undefined fields when the window has no
// usable samples so callers can fall back to the instantaneous value.
//
// Requests per second and each named group's and transaction's rate are
// averaged over the same samples as TPS, so every rate on a page covers one
// window and the groups' rates add up to the run's. A sample without a group
// or transaction counts as zero for it: the sample had none of its traffic.
// One that no sample in the window carries (history recorded without group
// detail) is left out, so callers fall back to the latest value instead of 0.
export function recentMetricAverages(
  history: ReadonlyArray<MetricsHistoryPoint>,
  windowMs: number = HERO_METRIC_AVERAGE_WINDOW_MS,
  names: RecentMetricAverageNames = {},
): RecentMetricAverages {
  let anchorTs: number | undefined
  for (let index = history.length - 1; index >= 0; index -= 1) {
    const point = history[index]
    if (typeof point.timestampMs === 'number' && typeof point.tps === 'number') {
      anchorTs = point.timestampMs
      break
    }
  }
  if (anchorTs === undefined) return {}
  const cutoff = anchorTs - windowMs

  let tpsSum = 0
  let tpsCount = 0
  let requestRateSum = 0
  let artWeightedSum = 0
  let artWeight = 0
  let artSimpleSum = 0
  let artSimpleCount = 0
  const groupNames = names.groups ?? []
  const transactionNames = names.transactions ?? []
  const groupSums = groupNames.map(() => ({ tps: 0, requestRate: 0, seen: false }))
  const transactionKeys = transactionNames.map(name => transactionChartSeriesKey(name, 'tps'))
  const transactionSums = transactionNames.map(() => ({ tps: 0, seen: false }))
  const groupTransactionPairs = names.groupTransactions ?? []
  const groupTransactionKeys = groupTransactionPairs.map(([group, transaction]) => groupTransactionTpsSeriesKey(group, transaction))
  const groupTransactionSums = groupTransactionPairs.map(() => ({ tps: 0, seen: false }))
  for (const point of history) {
    if (typeof point.timestampMs !== 'number' || point.timestampMs < cutoff) continue
    if (typeof point.tps === 'number') {
      tpsSum += point.tps
      tpsCount += 1
      requestRateSum += point.requestRate ?? 0
      groupNames.forEach((name, index) => {
        const tps = seriesValue(point, `${name}_tps`)
        const requestRate = seriesValue(point, `${name}_requestRate`)
        groupSums[index].tps += tps ?? 0
        groupSums[index].requestRate += requestRate ?? 0
        groupSums[index].seen ||= tps !== undefined || requestRate !== undefined
      })
      transactionKeys.forEach((key, index) => {
        const tps = seriesValue(point, key)
        transactionSums[index].tps += tps ?? 0
        transactionSums[index].seen ||= tps !== undefined
      })
      groupTransactionKeys.forEach((key, index) => {
        const tps = seriesValue(point, key)
        groupTransactionSums[index].tps += tps ?? 0
        groupTransactionSums[index].seen ||= tps !== undefined
      })
    }
    if (typeof point.avgMs === 'number') {
      artSimpleSum += point.avgMs
      artSimpleCount += 1
      if (typeof point.tps === 'number' && point.tps > 0) {
        artWeightedSum += point.avgMs * point.tps
        artWeight += point.tps
      }
    }
  }

  const result: RecentMetricAverages = {}
  if (tpsCount > 0) {
    result.tps = tpsSum / tpsCount
    result.requestRate = requestRateSum / tpsCount
    if (groupNames.length > 0) {
      result.groups = Object.fromEntries(groupNames.flatMap((name, index) => groupSums[index].seen ? [[name, { tps: groupSums[index].tps / tpsCount, requestRate: groupSums[index].requestRate / tpsCount }]] : []))
    }
    if (transactionNames.length > 0) {
      result.transactions = Object.fromEntries(transactionNames.flatMap((name, index) => transactionSums[index].seen ? [[name, transactionSums[index].tps / tpsCount]] : []))
    }
    if (groupTransactionPairs.length > 0) {
      result.groupTransactions = Object.fromEntries(groupTransactionPairs.flatMap(([group, transaction], index) => groupTransactionSums[index].seen ? [[groupTransactionKey(group, transaction), groupTransactionSums[index].tps / tpsCount]] : []))
    }
  }
  if (artWeight > 0) result.art = artWeightedSum / artWeight
  else if (artSimpleCount > 0) result.art = artSimpleSum / artSimpleCount
  return result
}

/** The window journeys per minute are counted over, and its label. */
const JOURNEY_RATE_WINDOW_MS = 60_000
export const JOURNEY_RATE_WINDOW = '1 min avg'
const MIN_JOURNEY_RATE_SPAN_MS = 15_000

/**
 * Each named group's iterations (journeys) per minute over the trailing
 * window, anchored on the latest sample as recentMetricAverages is: the
 * change in the group's running total between the oldest and newest samples
 * in the window that carry it. A total that falls (a restarted execution, a
 * generator gone) starts the count again after the fall. A group whose
 * samples span under 15 s, or carry no total, is left out. The history is
 * read back from its newest sample and stops at the window's start.
 */
export function recentGroupJourneyRates(
  history: ReadonlyArray<MetricsHistoryPoint>,
  groups: readonly string[],
  windowMs: number = JOURNEY_RATE_WINDOW_MS,
): Record<string, number> {
  let anchorTs: number | undefined
  for (let index = history.length - 1; index >= 0; index -= 1) {
    const timestamp = history[index].timestampMs
    if (typeof timestamp === 'number') {
      anchorTs = timestamp
      break
    }
  }
  if (anchorTs === undefined || groups.length === 0) return {}
  const cutoff = anchorTs - windowMs
  const rates: Record<string, number> = {}
  for (const name of groups) {
    const key = `${name}_iterations`
    let newest: { t: number; v: number } | undefined
    let oldest: { t: number; v: number } | undefined
    for (let index = history.length - 1; index >= 0; index -= 1) {
      const point = history[index]
      const t = point.timestampMs
      if (typeof t !== 'number') continue
      if (t < cutoff) break
      const v = seriesValue(point, key)
      if (v === undefined) continue
      // An older total above the oldest counted one means the total fell
      // after it: the count restarted there.
      if (oldest && v > oldest.v) break
      newest ??= { t, v }
      oldest = { t, v }
    }
    if (newest && oldest && newest.t - oldest.t >= MIN_JOURNEY_RATE_SPAN_MS) rates[name] = (newest.v - oldest.v) / (newest.t - oldest.t) * 60_000
  }
  return rates
}

// historyPointKey identifies a sample by timestamp (falling back to its display
// time), matching the de-duplication identity used when histories are combined
// for charting.
function historyPointKey(point: MetricsHistoryPoint): string {
  return typeof point.timestampMs === 'number' ? `ts:${point.timestampMs}` : `time:${point.time}`
}

// mergeMetricsHistory folds server-supplied history points into an existing
// (live-streamed) series, filling any window the client missed while the
// WebSocket was disconnected — e.g. while the dashboard tab was backgrounded or
// the machine slept. Existing points win on conflict (they carry client-side
// enrichments such as latency targets and telemetry timing), so a reconnect
// backfill only adds the genuinely-missing samples. The result is returned in
// ascending timestamp order.
export function mergeMetricsHistory(
  existing: MetricsHistoryPoint[],
  incoming: MetricsHistoryPoint[],
): MetricsHistoryPoint[] {
  if (incoming.length === 0) return existing

  const byKey = new Map<string, MetricsHistoryPoint>()
  for (const point of existing) {
    byKey.set(historyPointKey(point), point)
  }
  let added = false
  for (const point of incoming) {
    const key = historyPointKey(point)
    if (!byKey.has(key)) {
      byKey.set(key, point)
      added = true
    }
  }
  if (!added) return existing

  return Array.from(byKey.values()).sort((left, right) => {
    const leftTs = typeof left.timestampMs === 'number' ? left.timestampMs : 0
    const rightTs = typeof right.timestampMs === 'number' ? right.timestampMs : 0
    return leftTs - rightTs
  })
}
