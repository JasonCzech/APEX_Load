import { IntervalSummaryRecord, MetricsHistoryPoint, ResourceSample, TestStatus } from '../types'
import { resourceImpactHistoryValues } from './generatorImpact'
import { routeLatencySeriesValuesForTarget } from './latencySeries'
import { transactionChartSeriesKey, transactionChartSeriesName, transactionCountKey } from './transactionChartSeries'
import { deviceHistoryValues } from './deviceHistorySeries'
import { hasNoResponseTime } from '../utils/responseTime'
import {
  executionChartMinuteRangeValue,
  type ExecutionChartTimeRange,
  type ExecutionChartZoomRange,
} from './testExecutionChartZoomModel'
import {
  finiteNumber,
  finiteOrNull,
  networkPhaseHistoryValues,
  rounded,
  roundedOptional,
} from './testExecutionMetricsModel'

export interface ExecutionChartSummary {
  avgTps: number
  /** Requests per second over the same points, when they carry a request rate. */
  avgRequestRate?: number
  /** Undefined when no point in range measured a response. */
  avgLatency?: number
  /** Undefined when no point in range had an attempt. */
  avgError?: number
  maxVusers: number
}

export function mapArchiveResourceSamples(samples: ResourceSample[] | undefined): MetricsHistoryPoint[] {
  if (!samples?.length) {
    return []
  }

  return samples
    .map((sample) => {
      const timestampMs = Date.parse(sample.timestamp)
      return {
        time: new Date(sample.timestamp).toLocaleTimeString(),
        timestampMs: Number.isNaN(timestampMs) ? undefined : timestampMs,
        vusers: sample.active_vusers ?? 0,
        // Resource samples are independently downsampled from performance
        // summaries. NaN keeps unmatched resource-only points out of Recharts
        // performance lines and KPI/breach calculations without inventing a
        // zero-throughput/zero-latency interval.
        tps: Number.NaN,
        avgMs: Number.NaN,
        errorPct: Number.NaN,
        p50: Number.NaN,
        p90: Number.NaN,
        p95: Number.NaN,
        p99: Number.NaN,
        resourceSampleOnly: 1,
        cpuProcess: sample.cpu_process_pct,
        cpuFree: sample.cpu_free_pct,
        memProcess: sample.mem_process_mb,
        memFree: sample.mem_free_mb,
        netSent: sample.net_sent_kbps,
        netRecv: sample.net_recv_kbps,
        diskRead: sample.disk_read_kbps,
        diskWrite: sample.disk_write_kbps,
        ...resourceImpactHistoryValues(sample),
      }
    })
    .filter(point => typeof point.timestampMs === 'number')
}

function archiveIntervalAttempts(
  rows: readonly IntervalSummaryRecord[],
  index: number,
  summary: IntervalSummaryRecord,
  timestampMs: number,
  counted: boolean,
  cumulativeAttempts: number,
): number | undefined {
  if (finiteNumber(summary.interval_attempts) && summary.interval_attempts >= 0) {
    return summary.interval_attempts
  }
  if (summary.groups) {
    const groupEntries = Object.values(summary.groups).filter(g => finiteNumber(g.transactions) || finiteNumber(g.errors))
    if (groupEntries.length > 0) {
      return groupEntries.reduce((sum, g) => sum + (finiteNumber(g.transactions) ? g.transactions : 0) + (finiteNumber(g.errors) ? g.errors : 0), 0)
    }
  }
  if (summary.transactions) {
    const txEntries = Object.values(summary.transactions).filter(tx => finiteNumber(tx.count))
    if (txEntries.length > 0) {
      return txEntries.reduce((sum, tx) => sum + tx.count!, 0)
    }
  }
  if (counted) {
    if (summary.percentile_quality) {
      // Legacy distributed/filtered rows carry cumulative total_transactions + total_errors.
      // Only difference adjacent rows when sample_window_seconds confirms no intervals were skipped.
      if (index === 0) {
        return cumulativeAttempts
      }
      const prev = rows[index - 1]
      const prevCounted = finiteNumber(prev.total_transactions) || finiteNumber(prev.total_errors)
      const prevTs = Date.parse(prev.timestamp)
      const winSec = finiteNumber(summary.sample_window_seconds) && summary.sample_window_seconds > 0
        ? summary.sample_window_seconds
        : (finiteNumber(prev.sample_window_seconds) && prev.sample_window_seconds > 0 ? prev.sample_window_seconds : undefined)
      const consecutive = winSec !== undefined
        && !Number.isNaN(timestampMs)
        && !Number.isNaN(prevTs)
        && timestampMs >= prevTs
        && timestampMs - prevTs <= winSec * 1000 * 1.5
      if (prevCounted) {
        const prevAttempts = (finiteNumber(prev.total_transactions) ? prev.total_transactions : 0) + (finiteNumber(prev.total_errors) ? prev.total_errors : 0)
        if (cumulativeAttempts === prevAttempts) {
          return 0
        }
        if (consecutive && cumulativeAttempts > prevAttempts) {
          return cumulativeAttempts - prevAttempts
        }
      }
      const hasZeroActivity = !(
        (finiteNumber(summary.tps) && summary.tps > 0)
        || (finiteNumber(summary.error_pct) && summary.error_pct > 0)
        || (finiteNumber(summary.avg_response_ms) && summary.avg_response_ms > 0)
        || (finiteNumber(summary.p50_ms) && summary.p50_ms > 0)
        || (finiteNumber(summary.p90_ms) && summary.p90_ms > 0)
        || (finiteNumber(summary.p95_ms) && summary.p95_ms > 0)
        || (finiteNumber(summary.p99_ms) && summary.p99_ms > 0)
      )
      if (hasZeroActivity) {
        return 0
      }
    } else {
      // Legacy local rows carry per-window total_transactions + total_errors directly.
      return cumulativeAttempts
    }
  }
  if (finiteNumber(summary.tps) && summary.tps > 0 && finiteNumber(summary.sample_window_seconds) && summary.sample_window_seconds > 0) {
    const successes = summary.tps * summary.sample_window_seconds
    const errShare = finiteNumber(summary.error_pct) && summary.error_pct > 0 && summary.error_pct < 100 ? summary.error_pct / 100 : 0
    return successes / (1 - errShare)
  }
  return undefined
}

export function mapArchiveSummarySamples(summaries: IntervalSummaryRecord[] | undefined): MetricsHistoryPoint[] {
  if (!summaries?.length) {
    return []
  }

  const mapped = summaries
    .map((summary, index) => {
      const timestampMs = Date.parse(summary.timestamp)
      // The controller writes 0 ms for an interval that completed nothing: no
      // response was measured, so its response times and error rate are
      // unknown (null, a gap), while its throughput is a measured 0. A row
      // that carries no counts at all keeps whatever values it has.
      const counted = finiteNumber(summary.total_transactions) || finiteNumber(summary.total_errors)
      const attempts = (finiteNumber(summary.total_transactions) ? summary.total_transactions : 0) + (finiteNumber(summary.total_errors) ? summary.total_errors : 0)
      const intervalAttempts = archiveIntervalAttempts(summaries, index, summary, timestampMs, counted, attempts)
      const measured = finiteNumber(summary.interval_attempts)
        ? summary.interval_attempts > 0
        : intervalAttempts !== undefined
          ? intervalAttempts > 0
          : (!counted || attempts > 0)
      const responseTime = (value: number | undefined) => measured ? finiteOrNull(value) : null
      const point: MetricsHistoryPoint = {
        time: new Date(summary.timestamp).toLocaleTimeString(),
        timestampMs: Number.isNaN(timestampMs) ? undefined : timestampMs,
        vusers: summary.active_vusers,
        tps: finiteOrNull(summary.tps),
        // A goal run's target, as the live chart draws it: without it the
        // Target TPS line vanished once a finished run loaded from its archive.
        ...(finiteNumber(summary.target_tps) && summary.target_tps > 0 ? { targetTps: summary.target_tps } : {}),
        ...(finiteNumber(summary.attempted_tps) && summary.attempted_tps > 0 ? { attemptedTps: summary.attempted_tps } : {}),
        avgMs: responseTime(summary.avg_response_ms),
        errorPct: measured ? finiteOrNull(summary.error_pct ?? 0) : null,
        ...(finiteNumber(summary.sample_window_seconds) && summary.sample_window_seconds > 0 ? { sampleWindowSeconds: summary.sample_window_seconds } : {}),
        ...(intervalAttempts !== undefined && intervalAttempts > 0 ? { intervalAttempts } : {}),
        ...(typeof summary.sla_eligible === 'number'
          && Number.isFinite(summary.sla_eligible)
          && typeof summary.sla_missed === 'number'
          && Number.isFinite(summary.sla_missed)
          ? { slaEligible: summary.sla_eligible, slaMissed: summary.sla_missed }
          : {}),
        p50: responseTime(summary.p50_ms),
        p90: responseTime(summary.p90_ms),
        p95: responseTime(summary.p95_ms),
        p99: responseTime(summary.p99_ms),
        ...(hasNoResponseTime(summary) ? { responseNotTimed: 1 } : {}),
        ...networkPhaseHistoryValues(summary),
        llmTtftP50Ms: roundedOptional(summary.llm?.summary?.p50_ttft_ms),
        llmTtftP95Ms: roundedOptional(summary.llm?.summary?.p95_ttft_ms),
        llmTtftP99Ms: roundedOptional(summary.llm?.summary?.p99_ttft_ms),
        llmTpotP50Ms: roundedOptional(summary.llm?.summary?.p50_tpot_ms),
        llmTpotP95Ms: roundedOptional(summary.llm?.summary?.p95_tpot_ms),
        llmItlP99Ms: roundedOptional(summary.llm?.summary?.p99_itl_ms),
        llmOutputTokensPerSec: roundedOptional(summary.llm?.output_tokens_per_sec),
        llmInputTokensPerSec: roundedOptional(summary.llm?.input_tokens_per_sec),
        llmGoodputPct: roundedOptional(summary.llm?.goodput_pct),
        llmThrottleRatePct: roundedOptional(summary.llm?.throttle_rate_pct),
      }
      if (summary.groups) {
        // The request counters are left out when they are 0, so a group
        // without them sent none (an archive from before they were recorded
        // has none anywhere: populationTimelineHistory checks the whole run).
        const requests = { rate: 0, count: 0, errors: 0 }
        Object.entries(summary.groups).forEach(([name, groupMetric]) => {
          point[`${name}_tps`] = groupMetric.tps
          requests.rate += finiteNumber(groupMetric.request_rate) ? groupMetric.request_rate : 0
          requests.count += finiteNumber(groupMetric.requests) ? groupMetric.requests : 0
          requests.errors += finiteNumber(groupMetric.request_errors) ? groupMetric.request_errors : 0
          point[`${name}_avgMs`] = groupMetric.avg_response_ms
          point[`${name}_vusers`] = groupMetric.vusers
          point[`${name}_transactions`] = groupMetric.transactions
          point[`${name}_errors`] = groupMetric.errors
          if (groupMetric.not_timed) point[`${name}_notTimed`] = groupMetric.not_timed
          point[`${name}_targetTps`] = groupMetric.target_tps
          if (finiteNumber(groupMetric.attempted_tps) && groupMetric.attempted_tps > 0) {
            point[`${name}_attemptedTps`] = groupMetric.attempted_tps
          }
          point[`${name}_p50`] = groupMetric.p50_ms
          point[`${name}_p90`] = groupMetric.p90_ms
          point[`${name}_p95`] = groupMetric.p95_ms
          point[`${name}_p99`] = groupMetric.p99_ms
          const attempts = (groupMetric.transactions ?? 0) + (groupMetric.errors ?? 0)
          point[`${name}_errorPct`] = attempts > 0 ? (groupMetric.errors ?? 0) / attempts * 100 : 0
        })
        // The interval's requests: the groups' rates and counts summed. Kept
        // apart from requestRate, which the Test execution charts draw.
        point.archiveRequestRate = requests.rate
        point.archiveRequests = requests.count
        point.archiveRequestErrors = requests.errors
      }
      if (summary.device) Object.assign(point, deviceHistoryValues(summary.device))
      if (summary.transactions) {
        // The interval names its transactions: one missing from it completed none.
        point.transactionBreakdown = 1
        Object.entries(summary.transactions).forEach(([fallbackName, transactionMetric]) => {
          const name = transactionMetric.name?.trim() || fallbackName
          if (!name) return
          const transactionAttempts = finiteNumber(transactionMetric.count) ? transactionMetric.count : undefined
          point[transactionChartSeriesKey(name, 'tps')] = roundedOptional(transactionMetric.tps)
          // A transaction with no attempts in the interval measured no response time.
          point[transactionChartSeriesKey(name, 'avgMs')] = transactionAttempts === 0 ? undefined : roundedOptional(transactionMetric.avg_ms)
          point[transactionChartSeriesKey(name, 'errorPct')] = transactionAttempts !== undefined && transactionAttempts > 0
            ? rounded((transactionMetric.errors ?? 0) / transactionAttempts * 100, 100)
            : undefined
          // Exact counts, so a subset of transactions has its own error rate.
          if (transactionAttempts !== undefined) {
            point[transactionCountKey(name, 'attempts')] = transactionAttempts
            point[transactionCountKey(name, 'errors')] = finiteNumber(transactionMetric.errors) ? transactionMetric.errors : 0
            if (transactionMetric.not_timed) point[transactionCountKey(name, 'notTimed')] = transactionMetric.not_timed
          }
          if (
            typeof transactionMetric.sla_eligible === 'number'
            && Number.isFinite(transactionMetric.sla_eligible)
            && typeof transactionMetric.sla_missed === 'number'
            && Number.isFinite(transactionMetric.sla_missed)
          ) {
            point[transactionChartSeriesKey(name, 'slaEligible')] = transactionMetric.sla_eligible
            point[transactionChartSeriesKey(name, 'slaMissed')] = transactionMetric.sla_missed
          }
        })
      }
      summary.latency?.targets?.forEach((target) => {
        Object.assign(point, routeLatencySeriesValuesForTarget(target))
      })
      return point
    })
    .filter(point => typeof point.timestampMs === 'number')
  return withPausedTargets(mapped)
}

/**
 * A goal run's target between its first and last target, where an interval
 * carries none: the profile paused at 0 TPS (the archive leaves a 0 target
 * out). The Target line then drops to 0 instead of breaking or bridging.
 */
function withPausedTargets(points: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  const first = points.findIndex(point => finiteNumber(point.targetTps) && point.targetTps > 0)
  if (first < 0) return points
  let last = first
  points.forEach((point, index) => { if (finiteNumber(point.targetTps) && point.targetTps > 0) last = index })
  for (let index = first + 1; index < last; index++) {
    const point = points[index]
    if (point.targetTps === undefined && finiteNumber(point.tps)) point.targetTps = 0
  }
  return points
}

export function mergeArchiveResourceHistory(
  chartHistory: MetricsHistoryPoint[],
  archiveResourceHistory: MetricsHistoryPoint[] | undefined,
): MetricsHistoryPoint[] {
  if (!archiveResourceHistory?.length) {
    return chartHistory
  }

  if (chartHistory.length === 0) {
    return [...archiveResourceHistory]
  }

  const resourcesByTimestamp = new Map<number, MetricsHistoryPoint>()
  archiveResourceHistory.forEach((point) => {
    if (typeof point.timestampMs === 'number') {
      resourcesByTimestamp.set(point.timestampMs, point)
    }
  })

  const matchedResourceTimestamps = new Set<number>()
  const merged = chartHistory.map((point) => {
    if (typeof point.timestampMs !== 'number') {
      return point
    }
    const resourcePoint = resourcesByTimestamp.get(point.timestampMs)
    if (!resourcePoint) {
      return point
    }
    matchedResourceTimestamps.add(point.timestampMs)
    return {
      ...point,
      // Interval summaries own the load timeline. In particular, zero is an
      // authoritative stair-step level and must not be replaced by a stale
      // positive resource sample from the same timestamp.
      vusers: point.vusers ?? resourcePoint.vusers,
      cpuProcess: resourcePoint.cpuProcess,
      cpuFree: resourcePoint.cpuFree,
      memProcess: resourcePoint.memProcess,
      memFree: resourcePoint.memFree,
      netSent: resourcePoint.netSent,
      netRecv: resourcePoint.netRecv,
      diskRead: resourcePoint.diskRead,
      diskWrite: resourcePoint.diskWrite,
      cpuIOWait: resourcePoint.cpuIOWait,
      cpuSteal: resourcePoint.cpuSteal,
      gcPauseMs: resourcePoint.gcPauseMs,
      containerCPUUsagePct: resourcePoint.containerCPUUsagePct,
      containerCPUThrottledSecondsRate: resourcePoint.containerCPUThrottledSecondsRate,
      containerMemoryUsagePct: resourcePoint.containerMemoryUsagePct,
      containerOOMKillCountDelta: resourcePoint.containerOOMKillCountDelta,
      netDropsPerSec: resourcePoint.netDropsPerSec,
      netErrorsPerSec: resourcePoint.netErrorsPerSec,
      tcpRetransmitsPerSec: resourcePoint.tcpRetransmitsPerSec,
      diskIOTimePct: resourcePoint.diskIOTimePct,
    }
  })

  const resourceOnlyPoints = archiveResourceHistory.filter(point => (
    typeof point.timestampMs === 'number' && !matchedResourceTimestamps.has(point.timestampMs)
  ))

  if (resourceOnlyPoints.length === 0) {
    return merged
  }

  return [...merged, ...resourceOnlyPoints].sort((left, right) => {
    if (typeof left.timestampMs === 'number' && typeof right.timestampMs === 'number') {
      return left.timestampMs - right.timestampMs
    }
    return 0
  })
}

interface BuildExecutionChartDataOptions {
  mappedBackendHistory: MetricsHistoryPoint[]
  localMetricsHistory: MetricsHistoryPoint[]
  fallbackHistory: MetricsHistoryPoint[]
  archiveResourceHistory?: MetricsHistoryPoint[]
  status?: TestStatus
}

export function buildExecutionChartData({
  mappedBackendHistory,
  localMetricsHistory,
  fallbackHistory,
  archiveResourceHistory,
  status,
}: BuildExecutionChartDataOptions): MetricsHistoryPoint[] {
  let combined: MetricsHistoryPoint[] = []

  if (localMetricsHistory.length > 0) {
    combined = mappedBackendHistory.length > 0
      ? [...mappedBackendHistory, ...localMetricsHistory]
      : [...localMetricsHistory]
  } else if (fallbackHistory.length > 0) {
    combined = mappedBackendHistory.length > 0
      ? [...mappedBackendHistory, ...fallbackHistory]
      : [...fallbackHistory]
  } else {
    combined = mappedBackendHistory
  }

  const seen = new Set<string>()
  const deduped: MetricsHistoryPoint[] = []
  for (let index = combined.length - 1; index >= 0; index -= 1) {
    const identity = typeof combined[index].timestampMs === 'number'
      ? `ts:${combined[index].timestampMs}`
      : `time:${combined[index].time}`
    if (!seen.has(identity)) {
      seen.add(identity)
      deduped.unshift(combined[index])
    }
  }

  const resourceEnrichedPoints = mergeArchiveResourceHistory(deduped, archiveResourceHistory)
  const responseTimeFilledPoints = carryForwardPositiveResponseTimes(resourceEnrichedPoints)
  const pointsWithRelativeRunTime = addRelativeRunTime(responseTimeFilledPoints)

  if (status === 'PAUSED' && pointsWithRelativeRunTime.length > 0) {
    const lastPoint = pointsWithRelativeRunTime[pointsWithRelativeRunTime.length - 1]
    if ((lastPoint.tps ?? 0) < 0.1) {
      let lastNonZeroIndex = -1
      for (let index = pointsWithRelativeRunTime.length - 1; index >= 0; index -= 1) {
        if ((pointsWithRelativeRunTime[index].tps ?? 0) > 0.1) {
          lastNonZeroIndex = index
          break
        }
      }

      if (lastNonZeroIndex !== -1) {
        return markDataGaps(pointsWithRelativeRunTime.slice(0, lastNonZeroIndex + 6))
      }
    }
  }

  return markDataGaps(pointsWithRelativeRunTime)
}

const RESPONSE_TIME_METRICS = ['avgMs', 'p50', 'p90', 'p95', 'p99'] as const

function responseTimeMetricSuffix(key: string) {
  return RESPONSE_TIME_METRICS.find(metric => (
    key === metric
    || key.endsWith(`_${metric}`)
    || (key.startsWith('transaction:') && key.endsWith(`:${metric}`))
  ))
}

// Whether the line at key had attempts at the point and none of them was timed.
function responseNotTimedAt(point: MetricsHistoryPoint, key: string, metric: string) {
  if (key === metric) return point.responseNotTimed === 1
  if (!Number.isNaN(point[key])) return false
  const transaction = transactionChartSeriesName(key)
  const notTimed = point[transaction === undefined ? `${key.slice(0, -metric.length)}notTimed` : transactionCountKey(transaction, 'notTimed')]
  return typeof notTimed === 'number' && notTimed > 0
}

// Empty engine intervals carry 0 ms (and resource-only archive rows carry NaN)
// because no response-time samples were observed. Those are absence sentinels,
// not measured zero-duration responses. Keep each response-time line at its last
// positive observation until a new positive sample arrives. This runs before
// markDataGaps, so an actual missing sampling window still receives a value-less
// gap-boundary row. Runtime graphs may connect across it without adding samples.
// An interval whose attempts were not timed had responses of unknown time: it
// stays a gap.
export function carryForwardPositiveResponseTimes(points: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  if (points.length === 0) return points

  const responseTimeKeys = Array.from(new Set(points.flatMap(point => Object.keys(point).filter(key => responseTimeMetricSuffix(key) !== undefined))))
  if (responseTimeKeys.length === 0) return points

  const previousPositive = new Map<string, number>()
  let changed = false
  const filled = points.map(point => {
    let next = point
    responseTimeKeys.forEach(key => {
      const value = point[key]
      if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
        previousPositive.set(key, value)
        return
      }
      const metric = responseTimeMetricSuffix(key)
      if (!metric) return
      if (responseNotTimedAt(point, key, metric)) return
      const previous = previousPositive.get(key)
      if (previous === undefined) return
      if (next === point) {
        next = { ...point }
        changed = true
      }
      next[key] = previous
    })
    return next
  })
  return changed ? filled : points
}

const GAP_DETECTION_MIN_POINTS = 6
// A gap is only flagged when the inter-sample delta exceeds this multiple of the
// measured median interval — high enough that normal jitter never trips it.
const GAP_DETECTION_FACTOR = 3

// estimateSampleIntervalMs returns the median delta between consecutive
// timestamps, a jitter-robust estimate of the sampling cadence.
export function estimateSampleIntervalMs(points: MetricsHistoryPoint[]): number {
  const deltas: number[] = []
  for (let index = 1; index < points.length; index += 1) {
    const prev = points[index - 1].timestampMs
    const curr = points[index].timestampMs
    if (typeof prev === 'number' && typeof curr === 'number') {
      const delta = curr - prev
      if (delta > 0) deltas.push(delta)
    }
  }
  if (deltas.length === 0) return 1000
  deltas.sort((left, right) => left - right)
  const mid = Math.floor(deltas.length / 2)
  return deltas.length % 2 === 0 ? (deltas[mid - 1] + deltas[mid]) / 2 : deltas[mid]
}

// markDataGaps inserts a synthetic value-less spacer row wherever a sampling gap
// is detected, preserving the unobserved interval in the data even when a runtime
// graph connects its surrounding samples. The spacer carries the real midpoint
// timestamp, so its axis tick reads as a normal — but empty — time slot.
export function markDataGaps(points: MetricsHistoryPoint[], factor = GAP_DETECTION_FACTOR): MetricsHistoryPoint[] {
  if (points.length < GAP_DETECTION_MIN_POINTS) return points
  const intervalMs = estimateSampleIntervalMs(points)
  if (!Number.isFinite(intervalMs) || intervalMs <= 0) return points
  const threshold = intervalMs * factor

  const result: MetricsHistoryPoint[] = []
  for (let index = 0; index < points.length; index += 1) {
    const point = points[index]
    if (index > 0) {
      const prev = points[index - 1]
      if (typeof prev.timestampMs === 'number' && typeof point.timestampMs === 'number') {
        const delta = point.timestampMs - prev.timestampMs
        if (delta > threshold) {
          const midTs = prev.timestampMs + delta / 2
          const spacer = {
            time: new Date(midTs).toLocaleTimeString(),
            timestampMs: midTs,
            relativeMs: typeof prev.relativeMs === 'number' && typeof point.relativeMs === 'number'
              ? prev.relativeMs + (point.relativeMs - prev.relativeMs) / 2
              : undefined,
            isGapBoundary: 1,
          } as unknown as MetricsHistoryPoint
          result.push(spacer)
        }
      }
    }
    result.push(point)
  }
  return result
}

function addRelativeRunTime(points: MetricsHistoryPoint[]): MetricsHistoryPoint[] {
  if (points.length === 0) {
    return points
  }
  const firstTimestamp = points.find(point => typeof point.timestampMs === 'number')?.timestampMs
  return points.map((point, index) => ({
    ...point,
    relativeMs: typeof firstTimestamp === 'number' && typeof point.timestampMs === 'number'
      ? Math.max(0, point.timestampMs - firstTimestamp)
      : index * 1000,
  }))
}

export function filterExecutionChartData(
  chartData: MetricsHistoryPoint[],
  timeRange: ExecutionChartTimeRange,
  zoomRange: ExecutionChartZoomRange | null,
): MetricsHistoryPoint[] {
  if (timeRange === 'custom') {
    if (!zoomRange || chartData.length === 0) return chartData

    // Timestamp bounds are unique across repeated display labels (multi-day
    // runs and DST folds) and are already normalized chronologically by the
    // zoom reducer. Retention naturally clamps an evicted edge to the oldest
    // or newest surviving point.
    const firstTimestampIndex = chartData.findIndex(point => typeof point.timestampMs === 'number')
    let lastTimestampIndex = -1
    for (let index = chartData.length - 1; index >= 0; index -= 1) {
      if (typeof chartData[index].timestampMs === 'number') {
        lastTimestampIndex = index
        break
      }
    }
    if (firstTimestampIndex === -1 || lastTimestampIndex === -1) return chartData
    const oldestTimestampMs = chartData[firstTimestampIndex].timestampMs!
    const newestTimestampMs = chartData[lastTimestampIndex].timestampMs!
    if (zoomRange.endTimestampMs < oldestTimestampMs) {
      return chartData.slice(firstTimestampIndex, firstTimestampIndex + 1)
    }
    if (zoomRange.startTimestampMs > newestTimestampMs) {
      return chartData.slice(lastTimestampIndex, lastTimestampIndex + 1)
    }

    const start = chartData.findIndex(point => (
      typeof point.timestampMs === 'number' && point.timestampMs >= zoomRange.startTimestampMs
    ))
    let end = -1
    for (let index = chartData.length - 1; index >= 0; index -= 1) {
      const timestampMs = chartData[index].timestampMs
      if (typeof timestampMs === 'number' && timestampMs <= zoomRange.endTimestampMs) {
        end = index
        break
      }
    }
    if (start === -1 || end === -1) return chartData
    if (start > end) {
      const midpoint = zoomRange.startTimestampMs + (zoomRange.endTimestampMs - zoomRange.startTimestampMs) / 2
      let nearest = firstTimestampIndex
      for (let index = firstTimestampIndex + 1; index <= lastTimestampIndex; index += 1) {
        const timestampMs = chartData[index].timestampMs
        if (typeof timestampMs === 'number'
          && Math.abs(timestampMs - midpoint) < Math.abs(chartData[nearest].timestampMs! - midpoint)) {
          nearest = index
        }
      }
      return chartData.slice(nearest, nearest + 1)
    }
    return chartData.slice(start, end + 1)
  }

  if (timeRange === 'all') {
    return chartData
  }

  const minutes = executionChartMinuteRangeValue(timeRange) ?? 10
  const windowMs = minutes * 60_000
  const newestTimestamp = [...chartData].reverse().find(point => typeof point.timestampMs === 'number')?.timestampMs
  if (newestTimestamp === undefined) {
    const approximatePoints = minutes * 60
    return chartData.slice(-approximatePoints)
  }

  const cutoff = newestTimestamp - windowMs
  return chartData.filter(point => {
    if (typeof point.timestampMs !== 'number') {
      return true
    }
    return point.timestampMs >= cutoff
  })
}

export function summarizeExecutionChartData(filteredData: MetricsHistoryPoint[]): ExecutionChartSummary | null {
  if (filteredData.length === 0) {
    return null
  }

  // Exclude gap-boundary spacers and independently sampled resource-only rows.
  // Resource rows intentionally use NaN for performance values so chart lines
  // break instead of inventing zero-throughput intervals; NaN still has the
  // JavaScript type "number", so every averaged field must be finite. An
  // interval that measured no response (null response time or error rate)
  // still counts toward throughput; each average is over the points that
  // carry its own value.
  const realPoints = filteredData.filter(
    point => !point.isGapBoundary
      && point.resourceSampleOnly !== 1
      && Number.isFinite(point.tps),
  )
  if (realPoints.length === 0) {
    return null
  }

  const mean = (values: number[]) => values.reduce((total, value) => total + value, 0) / values.length
  const finiteValues = (pick: (point: MetricsHistoryPoint) => number | null | undefined) =>
    realPoints.flatMap(point => {
      const value = pick(point)
      return typeof value === 'number' && Number.isFinite(value) ? [value] : []
    })
  const latencies = finiteValues(point => point.avgMs)
  const errors = finiteValues(point => point.errorPct)
  if (latencies.length === 0 && errors.length === 0) {
    return null
  }
  const requestRates = finiteValues(point => point.requestRate)
  return {
    avgTps: mean(finiteValues(point => point.tps)),
    ...(requestRates.length > 0 ? { avgRequestRate: mean(requestRates) } : {}),
    ...(latencies.length > 0 ? { avgLatency: mean(latencies) } : {}),
    ...(errors.length > 0 ? { avgError: mean(errors) } : {}),
    maxVusers: realPoints.reduce((peak, point) => Math.max(peak, point.vusers), 0),
  }
}
