import type {
  MetricsHistoryPoint,
  RunArchiveActionStats,
  RunArchiveErrorPattern,
  RunArchiveGroupBreakdown,
  RunArchiveMetricPopulation,
  RunArchiveReport,
  RunArchiveReportKpi,
  RunArchiveReportKpiSet,
  RunArchiveSLARollup,
  RunArchiveSLARow,
} from '../../types'
import type { ArchiveLatencyDistribution } from '../../types/latencyDistribution'
import type { RunArchiveTransactionAnatomy } from '../../types/timeAnatomy'
import { createLoadImpactBuckets, loadImpactBucketForVusers, type LoadImpactBucket } from '../loadImpactModel'
import { transactionChartSeriesKey, transactionCountKey } from '../transactionChartSeries'
import type { MetricPopulation } from './reportPresentation'
import { shortAutomaticName } from './transactionCollapseModel'
import { hasNoResponseTime, timedCount } from '../../utils/responseTime'

/** Looks up `name` in `record` using an exact key match first, then a case-insensitive trimmed fallback. */
export function lookupCaseInsensitive<T>(
  record: Record<string, T> | null | undefined,
  name: string,
): T | undefined {
  if (!record || !name) return undefined
  if (Object.prototype.hasOwnProperty.call(record, name)) return record[name]
  const lower = name.trim().toLowerCase()
  if (!lower) return undefined
  for (const [key, value] of Object.entries(record)) {
    if (key.trim().toLowerCase() === lower) return value
  }
  return undefined
}

export type FilterItemOrigin = 'script' | 'automatic_request' | 'action' | 'unknown'

export interface FilterCatalogItem {
  name: string
  displayName: string
  origin: FilterItemOrigin
  count: number
  errors: number
  errorPct: number
  avgMs: number
  p95Ms: number
  percentileQuality?: string
  slaStatus?: string
  slaLabel?: string
  groups: string[]
  hasTimelineSeries: boolean
}

export interface SelectionGroupResolution {
  /** Deduplicated sorted group names executing the selected items (`[]` = whole run). */
  groups: string[]
  totalGroups: number
  /** True when the selected items map to a strict subset of known scenario groups. */
  isSubset: boolean
  allKnownGroups: string[]
}

export interface ScopeTimelineHistoryOptions {
  selectedNames: readonly string[]
  selectedGroups: readonly string[]
  vusersMin?: number
  vusersMax?: number
}

export interface CompactVUserHeatmapBucket {
  id: string
  label: string
  minVusers: number
  maxVusers: number
  exact: boolean
  pointCount: number
  dwellSeconds: number
  dwellShare: number
  latencyMs?: number
  tps?: number
  errorPct?: number
  latencyIntensity: number
  tpsIntensity: number
  errorIntensity: number
  selected: boolean
}

export interface CompactVUserHeatmapModel {
  buckets: CompactVUserHeatmapBucket[]
  minObservedVusers: number
  maxObservedVusers: number
  totalDwellSeconds: number
  latencyRowLabel: 'P95' | 'Avg'
  hasErrorSignal: boolean
}

export interface WindowTelemetrySummary {
  spanMs: number
  minVusers: number
  maxVusers: number
  avgTps?: number
  peakTps?: number
  totalSamples?: number
  totalErrors?: number
  errorPct?: number
  pointCount: number
}

function finiteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value)
}

function pointHasGroupVUsers(point: MetricsHistoryPoint, group: string): boolean {
  return finiteNumber(point[`${group}_vusers`])
}

/**
 * Computes effective active VUsers for one interval point across a deduplicated
 * set of scenario groups (`[]` = whole-run `point.vusers`). Never double-counts
 * a group even if repeated in `selectedGroups`.
 */
export function effectivePointVUsers(point: MetricsHistoryPoint, selectedGroups: readonly string[]): number {
  if (!point || point.isGapBoundary) return 0
  if (selectedGroups.length === 0) {
    return finiteNumber(point.vusers) ? Math.max(0, Math.round(point.vusers)) : 0
  }
  const uniqueGroups = Array.from(new Set(selectedGroups.filter(Boolean)))
  if (uniqueGroups.length === 0) {
    return finiteNumber(point.vusers) ? Math.max(0, Math.round(point.vusers)) : 0
  }
  let sawGroupMetric = false
  let sum = 0
  for (const group of uniqueGroups) {
    if (pointHasGroupVUsers(point, group)) {
      sawGroupMetric = true
      sum += Math.max(0, Number(point[`${group}_vusers`]))
    }
  }
  if (!sawGroupMetric) {
    return finiteNumber(point.vusers) ? Math.max(0, Math.round(point.vusers)) : 0
  }
  return Math.round(sum)
}

/**
 * Resolves the catalog of selectable transactions/actions for the active
 * population along with their executing scenario groups and summary stats.
 */
export function buildFilterCatalogItems(
  report: RunArchiveReport | null | undefined,
  population: MetricPopulation,
  history: readonly MetricsHistoryPoint[] = [],
  options: { scriptOnly?: boolean } = {},
): FilterCatalogItem[] {
  if (!report) return []

  const rawMap: Record<string, RunArchiveActionStats> =
    population === 'transaction'
      ? report.by_transaction || {}
      : population === 'action'
        ? report.by_request || {}
        : report.by_unknown || (!report.metric_populations ? report.by_action : undefined) || {}

  const breakdownByGroup =
    report.group_breakdown?.[population] ||
    (population === 'transaction' ? report.group_breakdown?.action : undefined) ||
    {}

  const itemGroups = new Map<string, Set<string>>()
  for (const [groupName, groupData] of Object.entries(breakdownByGroup)) {
    for (const [itemName, itemStats] of Object.entries(groupData?.items || {})) {
      if ((itemStats?.transactions ?? 0) <= 0) continue
      let set = itemGroups.get(itemName)
      if (!set) {
        set = new Set<string>()
        itemGroups.set(itemName, set)
      }
      set.add(groupName)
    }
  }

  const timelinePresent = new Set<string>()
  for (const point of history) {
    if (point.isGapBoundary) continue
    for (const name of Object.keys(rawMap)) {
      if (
        finiteNumber(point[transactionChartSeriesKey(name, 'tps')]) ||
        finiteNumber(point[transactionCountKey(name, 'attempts')]) ||
        finiteNumber(point[transactionChartSeriesKey(name, 'avgMs')])
      ) {
        timelinePresent.add(name)
      }
    }
  }

  const items: FilterCatalogItem[] = Object.entries(rawMap).map(([name, stats]) => {
    let origin: FilterItemOrigin = population === 'transaction' ? 'script' : population
    if (population === 'transaction') {
      const explicitAuto =
        stats.origin === 'automatic_request' ||
        stats.origin === 'auto_request' ||
        (!stats.origin && Boolean(lookupCaseInsensitive(report.by_request, name)))
      origin = explicitAuto ? 'automatic_request' : 'script'
    }
    const slaRow = lookupCaseInsensitive(report.sla_rows, name)
    const groups = Array.from(itemGroups.get(name) || []).sort((a, b) => a.localeCompare(b))
    const displayName = origin === 'automatic_request' || population === 'action' ? shortAutomaticName(name) : name
    return {
      name,
      displayName,
      origin,
      count: stats.transactions,
      errors: stats.errors,
      errorPct: stats.error_pct,
      avgMs: stats.avg_response_ms,
      p95Ms: stats.p95_ms ?? stats.avg_response_ms,
      percentileQuality: stats.percentile_quality,
      slaStatus: slaRow?.result_kind,
      slaLabel: slaRow?.result,
      groups,
      hasTimelineSeries: timelinePresent.has(name),
    }
  })

  const originRank: Record<FilterItemOrigin, number> = {
    script: 0,
    automatic_request: 1,
    action: 0,
    unknown: 0,
  }
  const sorted = items.sort((a, b) => {
    const rankDiff = originRank[a.origin] - originRank[b.origin]
    if (rankDiff !== 0) return rankDiff
    if (b.count !== a.count) return b.count - a.count
    return a.displayName.localeCompare(b.displayName)
  })
  if (options.scriptOnly && population === 'transaction') {
    const scriptRows = sorted.filter(item => item.origin === 'script')
    if (scriptRows.length > 0) return scriptRows
  }
  return sorted
}

/**
 * Computes the deduplicated union of scenario groups running the selected 1:N
 * transactions/actions. Two items in the same group count that group ONCE.
 */
export function resolveSelectionGroups(
  catalogItems: readonly FilterCatalogItem[],
  selectedNames: readonly string[],
): SelectionGroupResolution {
  const allGroupsSet = new Set<string>()
  for (const item of catalogItems) {
    for (const group of item.groups) {
      allGroupsSet.add(group)
    }
  }
  const allKnownGroups = Array.from(allGroupsSet).sort((a, b) => a.localeCompare(b))

  if (selectedNames.length === 0) {
    return {
      groups: [],
      totalGroups: allKnownGroups.length,
      isSubset: false,
      allKnownGroups,
    }
  }

  const selectedSet = new Set(selectedNames)
  const selectedLowerSet = new Set(selectedNames.map(name => name.trim().toLowerCase()).filter(Boolean))
  const resolvedSet = new Set<string>()
  for (const item of catalogItems) {
    if (!hasSelectedName(item.name, selectedSet, selectedLowerSet)) continue
    for (const group of item.groups) {
      resolvedSet.add(group)
    }
  }
  const groups = Array.from(resolvedSet).sort((a, b) => a.localeCompare(b))
  if (groups.length === 0) {
    return {
      groups: [],
      totalGroups: allKnownGroups.length,
      isSubset: false,
      allKnownGroups,
    }
  }
  return {
    groups,
    totalGroups: allKnownGroups.length,
    isSubset: allKnownGroups.length > 0 && groups.length < allKnownGroups.length,
    allKnownGroups,
  }
}

function projectPointToSelectedItems(
  point: MetricsHistoryPoint,
  selectedNames: readonly string[],
  effectiveVUsers: number,
  projectSeries: boolean,
): MetricsHistoryPoint {
  if (point.isGapBoundary) return point
  if (!projectSeries || selectedNames.length === 0) {
    return point.vusers === effectiveVUsers ? point : { ...point, vusers: effectiveVUsers }
  }

  let tpsSum = 0
  let tpsObserved = false
  let weightedAvgSum = 0
  let avgWeightSum = 0
  let exactAttempts = 0
  let exactErrors = 0
  let hasExactCounts = false
  let weightedErrPctSum = 0
  let errWeightSum = 0

  const activeLatencyOwners: string[] = []
  let activeOwnerAvg: number | null = null
  let activeOwnerP50: number | null = null
  let activeOwnerP90: number | null = null
  let activeOwnerP95: number | null = null
  let activeOwnerP99: number | null = null

  for (const name of selectedNames) {
    const tps = point[transactionChartSeriesKey(name, 'tps')]
    const avgMs = point[transactionChartSeriesKey(name, 'avgMs')]
    const errorPct = point[transactionChartSeriesKey(name, 'errorPct')]
    const attempts = point[transactionCountKey(name, 'attempts')]
    const errors = point[transactionCountKey(name, 'errors')]
    const notTimed = point[transactionCountKey(name, 'notTimed')]

    if (finiteNumber(tps)) {
      tpsSum += tps
      tpsObserved = true
    }
    const countWeight = finiteNumber(attempts) && attempts > 0 ? attempts : finiteNumber(tps) && tps > 0 ? tps : 0
    if (finiteNumber(attempts)) {
      exactAttempts += attempts
      exactErrors += finiteNumber(errors) ? errors : 0
      hasExactCounts = true
    }
    const timedWeight = finiteNumber(attempts) && finiteNumber(notTimed) ? timedCount(attempts, notTimed) : countWeight
    if (finiteNumber(avgMs) && timedWeight > 0) {
      weightedAvgSum += avgMs * timedWeight
      avgWeightSum += timedWeight
    } else if (finiteNumber(avgMs) && selectedNames.length === 1) {
      weightedAvgSum += avgMs
      avgWeightSum += 1
    }
    if (finiteNumber(errorPct) && countWeight > 0) {
      weightedErrPctSum += errorPct * countWeight
      errWeightSum += countWeight
    }

    const hadActivity =
      timedWeight > 0 ||
      (!finiteNumber(notTimed) && finiteNumber(tps) && tps > 0) ||
      finiteNumber(avgMs)
    if (hadActivity) {
      activeLatencyOwners.push(name)
      activeOwnerAvg = finiteNumber(avgMs) ? avgMs : null
      const p50 = point[transactionChartSeriesKey(name, 'p50')]
      const p90 = point[transactionChartSeriesKey(name, 'p90')]
      const p95 = point[transactionChartSeriesKey(name, 'p95')]
      const p99 = point[transactionChartSeriesKey(name, 'p99')]
      activeOwnerP50 = finiteNumber(p50) ? p50 : null
      activeOwnerP90 = finiteNumber(p90) ? p90 : null
      activeOwnerP95 = finiteNumber(p95) ? p95 : null
      activeOwnerP99 = finiteNumber(p99) ? p99 : null
    }
  }

  const singleOwner = activeLatencyOwners.length === 1
  const projectedTps = tpsObserved ? Math.round(tpsSum * 100) / 100 : point.transactionBreakdown === 1 ? 0 : null
  const projectedAvg =
    avgWeightSum > 0
      ? Math.round((weightedAvgSum / avgWeightSum) * 10) / 10
      : singleOwner
        ? activeOwnerAvg
        : null
  const projectedErrorPct = hasExactCounts
    ? exactAttempts > 0
      ? Math.round((exactErrors / exactAttempts) * 10000) / 100
      : null
    : errWeightSum > 0
      ? Math.round((weightedErrPctSum / errWeightSum) * 100) / 100
      : null

  return {
    ...point,
    vusers: effectiveVUsers,
    tps: projectedTps,
    avgMs: projectedAvg,
    errorPct: projectedErrorPct,
    p50: singleOwner ? activeOwnerP50 : null,
    p90: singleOwner ? activeOwnerP90 : null,
    p95: singleOwner ? activeOwnerP95 : null,
    p99: singleOwner ? activeOwnerP99 : null,
  }
}

/**
 * Projects timeline points onto the selected 1:N items + deduplicated scenario
 * groups and optionally filters to an active VUsers range (inserting chart gap
 * boundaries across skipped intervals).
 */
export function scopeTimelineHistory(
  history: readonly MetricsHistoryPoint[],
  options: ScopeTimelineHistoryOptions,
): MetricsHistoryPoint[] {
  if (history.length === 0) return []
  const selectedNames = Array.from(new Set(options.selectedNames.filter(Boolean)))
  const selectedGroups = Array.from(new Set(options.selectedGroups.filter(Boolean)))

  const hasSelectedSeries =
    selectedNames.length > 0 &&
    history.some(
      point =>
        !point.isGapBoundary &&
        selectedNames.some(
          name =>
            finiteNumber(point[transactionChartSeriesKey(name, 'tps')]) ||
            finiteNumber(point[transactionCountKey(name, 'attempts')]) ||
            finiteNumber(point[transactionChartSeriesKey(name, 'avgMs')]),
        ),
    )

  const runHasGroupVUsers =
    selectedGroups.length > 0 &&
    history.some(point => !point.isGapBoundary && selectedGroups.some(group => pointHasGroupVUsers(point, group)))
  let lastKnownGroupVUsers = 0
  if (runHasGroupVUsers) {
    for (const point of history) {
      if (point.isGapBoundary) continue
      if (selectedGroups.some(group => pointHasGroupVUsers(point, group))) {
        lastKnownGroupVUsers = effectivePointVUsers(point, selectedGroups)
        break
      }
    }
  }

  const projected = history.map(point => {
    if (point.isGapBoundary) return point
    let vusers: number
    if (runHasGroupVUsers) {
      const hasGroupHere = selectedGroups.some(group => pointHasGroupVUsers(point, group))
      if (hasGroupHere) {
        vusers = effectivePointVUsers(point, selectedGroups)
        lastKnownGroupVUsers = vusers
      } else {
        vusers = lastKnownGroupVUsers
      }
    } else {
      vusers = effectivePointVUsers(point, selectedGroups)
    }
    return projectPointToSelectedItems(point, selectedNames, vusers, hasSelectedSeries)
  })

  const hasVUsersBound = finiteNumber(options.vusersMin) || finiteNumber(options.vusersMax)
  if (!hasVUsersBound) return projected

  const minV = finiteNumber(options.vusersMin) ? options.vusersMin : 0
  const maxV = finiteNumber(options.vusersMax) ? options.vusersMax : Number.POSITIVE_INFINITY

  const filtered: MetricsHistoryPoint[] = []
  let skippedSinceLastKept = false

  for (const point of projected) {
    if (point.isGapBoundary) {
      skippedSinceLastKept = true
      continue
    }
    if (point.vusers < minV || point.vusers > maxV) {
      skippedSinceLastKept = true
      continue
    }
    if (skippedSinceLastKept && filtered.length > 0) {
      filtered.push({
        time: point.time,
        timestampMs: point.timestampMs,
        relativeMs: point.relativeMs,
        vusers: 0,
        tps: null,
        avgMs: null,
        errorPct: null,
        p50: null,
        p90: null,
        p95: null,
        p99: null,
        isGapBoundary: 1,
      })
    }
    filtered.push(point)
    skippedSinceLastKept = false
  }

  return filtered
}

function estimateIntervalSeconds(points: readonly MetricsHistoryPoint[], index: number): number {
  const current = points[index]
  if (finiteNumber(current.sampleWindowSeconds) && current.sampleWindowSeconds > 0) {
    return current.sampleWindowSeconds
  }
  if (index > 0 && finiteNumber(current.timestampMs) && finiteNumber(points[index - 1]?.timestampMs)) {
    const delta = (current.timestampMs - (points[index - 1].timestampMs as number)) / 1000
    if (delta > 0 && delta <= 120) return delta
  }
  if (index + 1 < points.length && finiteNumber(current.timestampMs) && finiteNumber(points[index + 1]?.timestampMs)) {
    const delta = ((points[index + 1].timestampMs as number) - current.timestampMs) / 1000
    if (delta > 0 && delta <= 120) return delta
  }
  return 1
}

function normalizeIntensities(values: readonly (number | undefined)[], minimumWhenPositive = 0): number[] {
  const finiteValues = values.filter((value): value is number => finiteNumber(value) && value >= 0)
  if (finiteValues.length === 0) return values.map(() => 0)
  const max = Math.max(...finiteValues)
  const min = Math.min(...finiteValues)
  if (max <= 0) return values.map(() => 0)
  if (max === min) {
    return values.map(value => (finiteNumber(value) && value > 0 ? 0.65 : 0))
  }
  return values.map(value => {
    if (!finiteNumber(value) || value <= 0) return 0
    const scaled = (value - min) / (max - min)
    return Math.min(1, Math.max(minimumWhenPositive, scaled))
  })
}

/**
 * Builds up to `maxBuckets` load columns (1:1 slider-aligned) for the narrow
 * right-rail thermal micro-heatmap. Falls back to throughput-weighted average
 * response time (`ART`) when per-interval P95 is unavailable for a subset.
 */
export function buildCompactVUserHeatmapModel(
  windowedScopedHistory: readonly MetricsHistoryPoint[],
  options: { vusersMin?: number; vusersMax?: number; maxBuckets?: number } = {},
): CompactVUserHeatmapModel {
  const maxBuckets = options.maxBuckets ?? 10
  const dataPoints = windowedScopedHistory.filter(point => !point.isGapBoundary && finiteNumber(point.vusers))
  if (dataPoints.length === 0) {
    return {
      buckets: [],
      minObservedVusers: 0,
      maxObservedVusers: 0,
      totalDwellSeconds: 0,
      latencyRowLabel: 'P95',
      hasErrorSignal: false,
    }
  }

  const loadValues = dataPoints.map(point => point.vusers)
  const minObservedVusers = Math.min(...loadValues)
  const maxObservedVusers = Math.max(...loadValues)
  const rawBuckets: LoadImpactBucket[] = createLoadImpactBuckets(loadValues, maxBuckets)
  if (rawBuckets.length === 0) {
    return {
      buckets: [],
      minObservedVusers,
      maxObservedVusers,
      totalDwellSeconds: 0,
      latencyRowLabel: 'P95',
      hasErrorSignal: false,
    }
  }

  const bucketAgg = rawBuckets.map(() => ({
    pointCount: 0,
    dwellSeconds: 0,
    tpsSum: 0,
    tpsCount: 0,
    p95WeightedSum: 0,
    p95Weight: 0,
    avgWeightedSum: 0,
    avgWeight: 0,
    errWeightedSum: 0,
    errWeight: 0,
  }))

  let anyP95 = false
  let totalDwellSeconds = 0

  dataPoints.forEach((point, idx) => {
    const bucket = loadImpactBucketForVusers(point.vusers, rawBuckets)
    if (!bucket) return
    const agg = bucketAgg[rawBuckets.indexOf(bucket)]
    if (!agg) return
    const sec = estimateIntervalSeconds(dataPoints, idx)
    agg.pointCount += 1
    agg.dwellSeconds += sec
    totalDwellSeconds += sec

    if (finiteNumber(point.tps)) {
      agg.tpsSum += point.tps
      agg.tpsCount += 1
    }
    const weight = finiteNumber(point.tps) && point.tps > 0 ? point.tps : 1
    if (finiteNumber(point.p95)) {
      anyP95 = true
      agg.p95WeightedSum += point.p95 * weight
      agg.p95Weight += weight
    }
    if (finiteNumber(point.avgMs)) {
      agg.avgWeightedSum += point.avgMs * weight
      agg.avgWeight += weight
    }
    if (finiteNumber(point.errorPct)) {
      agg.errWeightedSum += point.errorPct * weight
      agg.errWeight += weight
    }
  })

  const latencyRowLabel: 'P95' | 'Avg' = anyP95 ? 'P95' : 'Avg'
  const rawLatencies = bucketAgg.map(agg =>
    anyP95
      ? agg.p95Weight > 0
        ? agg.p95WeightedSum / agg.p95Weight
        : undefined
      : agg.avgWeight > 0
        ? agg.avgWeightedSum / agg.avgWeight
        : undefined,
  )
  const rawTps = bucketAgg.map(agg => (agg.tpsCount > 0 ? agg.tpsSum / agg.tpsCount : undefined))
  const rawErrors = bucketAgg.map(agg => (agg.errWeight > 0 ? agg.errWeightedSum / agg.errWeight : undefined))

  const latIntensity = normalizeIntensities(rawLatencies, 0.14)
  const tpsIntensity = normalizeIntensities(rawTps, 0.14)
  const errIntensity = normalizeIntensities(rawErrors, 0.28)
  const hasErrorSignal = rawErrors.some(val => finiteNumber(val) && val > 0)

  const minSel = finiteNumber(options.vusersMin) ? options.vusersMin : minObservedVusers
  const maxSel = finiteNumber(options.vusersMax) ? options.vusersMax : maxObservedVusers

  const buckets: CompactVUserHeatmapBucket[] = rawBuckets.map((bucket, index) => ({
    id: bucket.id,
    label: bucket.label,
    minVusers: bucket.minVusers,
    maxVusers: bucket.maxVusers,
    exact: bucket.exact,
    pointCount: bucketAgg[index].pointCount,
    dwellSeconds: bucketAgg[index].dwellSeconds,
    dwellShare: totalDwellSeconds > 0 ? bucketAgg[index].dwellSeconds / totalDwellSeconds : 0,
    latencyMs: rawLatencies[index],
    tps: rawTps[index],
    errorPct: rawErrors[index],
    latencyIntensity: latIntensity[index],
    tpsIntensity: tpsIntensity[index],
    errorIntensity: errIntensity[index],
    selected: bucket.maxVusers >= minSel && bucket.minVusers <= maxSel,
  }))

  return {
    buckets,
    minObservedVusers,
    maxObservedVusers,
    totalDwellSeconds,
    latencyRowLabel,
    hasErrorSignal,
  }
}

export function computeWindowTelemetrySummary(history: readonly MetricsHistoryPoint[]): WindowTelemetrySummary {
  const points = history.filter(point => !point.isGapBoundary)
  if (points.length === 0) {
    return { spanMs: 0, minVusers: 0, maxVusers: 0, pointCount: 0 }
  }
  const timestamps = points.map(point => point.timestampMs).filter(finiteNumber)
  const spanMs = timestamps.length >= 2 ? Math.max(0, Math.max(...timestamps) - Math.min(...timestamps)) : 0
  const vusers = points.map(point => point.vusers).filter(finiteNumber)
  const minVusers = vusers.length > 0 ? Math.min(...vusers) : 0
  const maxVusers = vusers.length > 0 ? Math.max(...vusers) : 0

  let tpsSum = 0
  let tpsCount = 0
  let peakTps = 0
  let sampleSum = 0
  let errSum = 0
  let weightedErrPct = 0
  let errWeight = 0

  points.forEach((point, idx) => {
    const sec = estimateIntervalSeconds(points, idx)
    if (finiteNumber(point.tps)) {
      tpsSum += point.tps
      tpsCount += 1
      if (point.tps > peakTps) peakTps = point.tps
      const estSamples = point.tps * sec
      sampleSum += estSamples
      if (finiteNumber(point.errorPct)) {
        errSum += (estSamples * point.errorPct) / 100
        weightedErrPct += point.errorPct * Math.max(point.tps, 0.01)
        errWeight += Math.max(point.tps, 0.01)
      }
    } else if (finiteNumber(point.errorPct)) {
      weightedErrPct += point.errorPct
      errWeight += 1
    }
  })

  return {
    spanMs,
    minVusers,
    maxVusers,
    avgTps: tpsCount > 0 ? tpsSum / tpsCount : undefined,
    peakTps: tpsCount > 0 ? peakTps : undefined,
    totalSamples: tpsCount > 0 ? Math.round(sampleSum) : undefined,
    totalErrors: tpsCount > 0 ? Math.round(errSum) : undefined,
    errorPct: errWeight > 0 ? weightedErrPct / errWeight : undefined,
    pointCount: points.length,
  }
}

function hasSelectedName(
  name: string,
  selectedSet: ReadonlySet<string>,
  selectedLowerSet?: ReadonlySet<string>,
): boolean {
  if (selectedSet.has(name)) return true
  if (!selectedLowerSet) return false
  return selectedLowerSet.has(name.trim().toLowerCase())
}

function filterActionStatsMap(
  source: Record<string, RunArchiveActionStats> | undefined,
  selectedSet: ReadonlySet<string>,
  selectedLowerSet?: ReadonlySet<string>,
): Record<string, RunArchiveActionStats> | undefined {
  if (!source) return undefined
  const out: Record<string, RunArchiveActionStats> = {}
  for (const [name, stats] of Object.entries(source)) {
    if (hasSelectedName(name, selectedSet, selectedLowerSet)) out[name] = stats
  }
  return out
}

function summarizeActionStatsSubset(
  entries: readonly RunArchiveActionStats[],
  fallbackWindowSeconds: number,
  mergedDist?: ArchiveLatencyDistribution | null,
): RunArchiveActionStats {
  if (entries.length === 0) {
    return {
      transactions: 0,
      errors: 0,
      error_pct: 0,
      avg_response_ms: 0,
      min_response_ms: 0,
      max_response_ms: 0,
      p50_ms: 0,
      p90_ms: 0,
      p95_ms: 0,
      p99_ms: 0,
      peak_tps: 0,
    }
  }
  if (entries.length === 1) {
    return { ...entries[0] }
  }
  let transactions = 0
  let errors = 0
  let notTimed = 0
  let weightedAvg = 0
  let weightedP50 = 0
  let weightedP90 = 0
  let weightedP95 = 0
  let weightedP99 = 0
  let peakTps = 0
  let minMs = Number.POSITIVE_INFINITY
  let maxMs = 0

  for (const item of entries) {
    const count = Math.max(0, item.transactions)
    transactions += count
    errors += Math.max(0, item.errors)
    notTimed += item.not_timed ?? 0
    peakTps += item.peak_tps ?? 0
    // The times are over the timed attempts; an item without one has none.
    if (hasNoResponseTime(item)) continue
    const timed = timedCount(count, item.not_timed)
    weightedAvg += item.avg_response_ms * timed
    weightedP50 += (item.p50_ms ?? item.avg_response_ms) * timed
    weightedP90 += (item.p90_ms ?? item.p95_ms ?? item.avg_response_ms) * timed
    weightedP95 += (item.p95_ms ?? item.avg_response_ms) * timed
    weightedP99 += (item.p99_ms ?? item.p95_ms ?? item.avg_response_ms) * timed
    if (count > 0 && item.min_response_ms < minMs) minMs = item.min_response_ms
    if (item.max_response_ms > maxMs) maxMs = item.max_response_ms
  }

  const timed = timedCount(transactions, notTimed)
  if (transactions > 0 && timed === 0) {
    return {
      transactions, errors, error_pct: (errors / transactions) * 100, peak_tps: peakTps, not_timed: notTimed, percentile_quality: 'unavailable',
      avg_response_ms: Number.NaN, min_response_ms: Number.NaN, max_response_ms: Number.NaN,
      p50_ms: Number.NaN, p90_ms: Number.NaN, p95_ms: Number.NaN, p99_ms: Number.NaN,
    }
  }
  let p50 = timed > 0 ? weightedP50 / timed : 0
  let p90 = timed > 0 ? weightedP90 / timed : 0
  let p95 = timed > 0 ? weightedP95 / timed : 0
  let p99 = timed > 0 ? weightedP99 / timed : 0
  let quality: string | undefined = transactions > 0 ? 'averaged' : undefined

  const curve = mergedDist?.percentile_curve
  if (curve && curve.length > 0 && mergedDist.count > 0) {
    const atP = (target: number) => curve.find(pt => Math.abs(pt.p - target) < 0.01)?.ms
    p50 = atP(50) ?? p50
    p90 = atP(90) ?? p90
    p95 = atP(95) ?? p95
    p99 = atP(99) ?? p99
    if (mergedDist.quality === 'sketch') quality = 'approximate'
    else if (mergedDist.quality === 'digest') quality = 'approximate_tdigest'
    else if (mergedDist.quality === 'rows') quality = undefined
  }

  void fallbackWindowSeconds
  return {
    transactions,
    errors,
    error_pct: transactions > 0 ? (errors / transactions) * 100 : 0,
    avg_response_ms: timed > 0 ? weightedAvg / timed : 0,
    min_response_ms: Number.isFinite(minMs) ? minMs : 0,
    max_response_ms: maxMs,
    p50_ms: p50,
    p90_ms: p90,
    p95_ms: p95,
    p99_ms: p99,
    peak_tps: peakTps,
    percentile_quality: quality,
    ...(notTimed > 0 ? { not_timed: notTimed } : {}),
  }
}

function buildScopedKpiSet(
  population: string,
  label: string,
  stats: RunArchiveActionStats,
  averageRate: number | undefined,
  basePeakVUsers: number,
  goalTargetTps?: number,
  existingSet?: RunArchiveReportKpiSet,
): RunArchiveReportKpiSet {
  const measured = stats.transactions > 0 && !hasNoResponseTime(stats)
  const percentileSource = stats.percentile_quality || (stats.transactions > 0 ? 'exact' : undefined)
  const approximate = Boolean(stats.percentile_quality && stats.percentile_quality !== 'exact')
  const valueForId = (id: string, fallbackValue: number | null): number | null => {
    switch (id) {
      case 'avgResponseTime':
        return measured ? stats.avg_response_ms : null
      case 'p95':
        return measured ? (stats.p95_ms ?? null) : null
      case 'p99':
        return measured ? (stats.p99_ms ?? null) : null
      case 'errorRate':
        return stats.transactions > 0 ? stats.error_pct : null
      case 'throughputPeak':
        return stats.transactions > 0 ? (stats.peak_tps ?? null) : null
      case 'throughput':
        return stats.transactions > 0 && averageRate !== undefined ? averageRate : null
      case 'vusersPeak':
        return basePeakVUsers
      default:
        return fallbackValue
    }
  }
  const kpis: RunArchiveReportKpi[] = existingSet?.kpis?.length
    ? existingSet.kpis.map(template => {
        const nextValue = valueForId(template.id, template.value)
        if (template.id === 'p95' || template.id === 'p99') {
          return {
            ...template,
            value: nextValue,
            percentile_source: percentileSource,
            approximate,
          }
        }
        return {
          ...template,
          value: nextValue,
          ...(template.id === 'throughput' && goalTargetTps !== undefined ? { target: goalTargetTps } : {}),
        }
      })
    : [
        {
          id: 'avgResponseTime',
          label: 'Avg response time',
          unit: 'ms',
          value: valueForId('avgResponseTime', null),
        },
        {
          id: 'p95',
          label: 'P95 response time',
          unit: 'ms',
          value: valueForId('p95', null),
          percentile_source: percentileSource,
          approximate,
        },
        {
          id: 'p99',
          label: 'P99 response time',
          unit: 'ms',
          value: valueForId('p99', null),
          percentile_source: percentileSource,
          approximate,
        },
        {
          id: 'errorRate',
          label: 'Error rate',
          unit: '%',
          value: valueForId('errorRate', null),
        },
        {
          id: 'throughputPeak',
          label: 'Peak throughput',
          unit: '/s',
          value: valueForId('throughputPeak', null),
        },
        ...(goalTargetTps !== undefined
          ? [{
              id: 'throughput',
              label: 'Throughput / target',
              unit: '/s',
              value: valueForId('throughput', null),
              target: goalTargetTps,
            }]
          : []),
        {
          id: 'vusersPeak',
          label: 'Peak VUsers',
          unit: '',
          value: basePeakVUsers,
        },
      ]
  return {
    population,
    label,
    count: stats.transactions,
    errors: stats.errors,
    kpis,
  }
}

/**
 * Dynamically scopes an entire `RunArchiveReport` snapshot to the selected 1:N
 * transactions/actions so KPI cards, SLA scoreboards, group breakdown, time
 * anatomy, error patterns, and comparison views all update together.
 */
export function scopeReportToSelectedItems(
  report: RunArchiveReport | null,
  selectedNames: readonly string[],
  population: MetricPopulation,
  options: {
    peakActiveVUsersOverride?: number
    mergedDistribution?: ArchiveLatencyDistribution | null
    windowSeconds?: number
  } = {},
): RunArchiveReport | null {
  if (!report) return null
  const uniqueSelected = Array.from(new Set(selectedNames.filter(Boolean)))
  if (uniqueSelected.length === 0) {
    const overridePeak = options.peakActiveVUsersOverride
    if (overridePeak === undefined || overridePeak === report.overview?.peak_active_vusers) {
      return report
    }
    const overriddenKpis = report.kpis
      ? Object.fromEntries(
          Object.entries(report.kpis).map(([popKey, kpiSet]) => [
            popKey,
            {
              ...kpiSet,
              kpis: (kpiSet.kpis || []).map(k => (k.id === 'vusersPeak' ? { ...k, value: overridePeak } : k)),
            },
          ]),
        )
      : undefined
    return {
      ...report,
      overview: {
        ...(report.overview || {}),
        peak_active_vusers: overridePeak,
      },
      kpis: overriddenKpis,
    }
  }

  const selectedSet = new Set(uniqueSelected)
  const selectedLowerSet = new Set(uniqueSelected.map(name => name.trim().toLowerCase()).filter(Boolean))

  const nextByTx = filterActionStatsMap(report.by_transaction, selectedSet, selectedLowerSet) || {}
  const nextByReq = filterActionStatsMap(report.by_request, selectedSet, selectedLowerSet) || {}
  const nextByUnknown = filterActionStatsMap(report.by_unknown, selectedSet, selectedLowerSet) || {}
  const nextByAction = filterActionStatsMap(report.by_action, selectedSet, selectedLowerSet) || {}

  const selectedStatsList: RunArchiveActionStats[] =
    population === 'transaction'
      ? Object.values(nextByTx)
      : population === 'action'
        ? Object.values(nextByReq)
        : Object.values(nextByUnknown).length > 0
          ? Object.values(nextByUnknown)
          : Object.values(nextByAction)

  const durationSec =
    options.windowSeconds && options.windowSeconds > 0
      ? options.windowSeconds
      : (() => {
          const basePop = report.metric_populations?.[population]
          if (basePop && basePop.transactions > 0 && finiteNumber(basePop.average_rate_per_second) && basePop.average_rate_per_second > 0) {
            return basePop.transactions / basePop.average_rate_per_second
          }
          return 0
        })()

  const summary = summarizeActionStatsSubset(selectedStatsList, durationSec, options.mergedDistribution)
  const averageRate = durationSec > 0 ? summary.transactions / durationSec : undefined
  const peakVUsers = options.peakActiveVUsersOverride ?? report.overview.peak_active_vusers

  const scriptOnlyStatsList = Object.values(nextByTx).filter(
    stats => stats.origin !== 'auto_request' && stats.origin !== 'automatic_request',
  )
  const scriptSummary = summarizeActionStatsSubset(
    scriptOnlyStatsList.length > 0 ? scriptOnlyStatsList : selectedStatsList,
    durationSec,
    scriptOnlyStatsList.length === selectedStatsList.length ? options.mergedDistribution : undefined,
  )
  const scriptAvgRate = durationSec > 0 ? scriptSummary.transactions / durationSec : undefined

  const nextMetricPopulations: Record<string, RunArchiveMetricPopulation> = {
    ...(report.metric_populations || {}),
  }
  const existingPop = nextMetricPopulations[population]
  const nextPop: RunArchiveMetricPopulation = {
    ...summary,
    ...(averageRate !== undefined ? { average_rate_per_second: averageRate } : {}),
  }
  if (population === 'transaction' && existingPop?.script_only !== undefined) {
    nextPop.script_only = {
      ...scriptSummary,
      ...(scriptAvgRate !== undefined ? { average_rate_per_second: scriptAvgRate } : {}),
    }
  }
  nextMetricPopulations[population] = nextPop

  let nextSlaRows: Record<string, RunArchiveSLARow> | undefined = report.sla_rows
  let nextSlaRollup: RunArchiveSLARollup | undefined = report.sla_rollup
  if (report.sla_rows) {
    const filteredRows: Record<string, RunArchiveSLARow> = {}
    const rollup: RunArchiveSLARollup = { evaluated: 0, passed: 0, warned: 0, failed: 0, na: 0, worst_kind: 'na' }
    for (const [key, row] of Object.entries(report.sla_rows)) {
      if (
        !selectedSet.has(key)
        && !selectedSet.has(row.name)
        && !selectedLowerSet.has(key.trim().toLowerCase())
        && !selectedLowerSet.has(row.name.trim().toLowerCase())
      ) continue
      filteredRows[key] = row
      switch (row.result_kind) {
        case 'pass':
          rollup.evaluated += 1
          rollup.passed += 1
          break
        case 'warn':
          rollup.evaluated += 1
          rollup.warned += 1
          break
        case 'fail':
          rollup.evaluated += 1
          rollup.failed += 1
          break
        case 'not_timed':
          rollup.na += 1
          rollup.not_timed = (rollup.not_timed ?? 0) + 1
          break
        default:
          rollup.na += 1
      }
    }
    rollup.worst_kind = rollup.failed > 0 ? 'fail' : rollup.warned > 0 ? 'warn' : rollup.passed > 0 ? 'pass' : 'na'
    nextSlaRows = filteredRows
    nextSlaRollup = rollup
  }

  let nextGroupBreakdown = report.group_breakdown
  if (report.group_breakdown) {
    const scopedBreakdown: Record<string, Record<string, RunArchiveGroupBreakdown>> = {}
    for (const [popKey, groupMap] of Object.entries(report.group_breakdown)) {
      const nextGroupMap: Record<string, RunArchiveGroupBreakdown> = {}
      for (const [gName, gVal] of Object.entries(groupMap)) {
        const keptItems: Record<string, RunArchiveMetricPopulation> = {}
        const entries: RunArchiveActionStats[] = []
        for (const [itemName, itemStats] of Object.entries(gVal.items || {})) {
          if (!hasSelectedName(itemName, selectedSet, selectedLowerSet)) continue
          keptItems[itemName] = itemStats
          entries.push(itemStats)
        }
        if (entries.length === 0) continue
        const totalsStats = summarizeActionStatsSubset(entries, durationSec)
        nextGroupMap[gName] = {
          items: keptItems,
          totals: {
            ...totalsStats,
            ...(durationSec > 0 ? { average_rate_per_second: totalsStats.transactions / durationSec } : {}),
          },
        }
      }
      scopedBreakdown[popKey] = nextGroupMap
    }
    nextGroupBreakdown = scopedBreakdown
  }

  const nextTimeAnatomy = report.time_anatomy
    ? {
        ...report.time_anatomy,
        transactions: (report.time_anatomy.transactions || []).filter((tx: RunArchiveTransactionAnatomy) =>
          hasSelectedName(tx.name, selectedSet, selectedLowerSet),
        ),
      }
    : undefined

  const nextErrorPatterns: RunArchiveErrorPattern[] | undefined = report.error_patterns
    ? report.error_patterns.filter(
        pattern => !pattern.actions || pattern.actions.length === 0 || pattern.actions.some(a => hasSelectedName(a, selectedSet, selectedLowerSet)),
      )
    : undefined

  const nextRtResults = report.transaction_response_time_sla_results
    ? report.transaction_response_time_sla_results.filter(
        res => selectedSet.has(res.transaction) || selectedLowerSet.has(res.transaction.trim().toLowerCase()),
      )
    : undefined

  const nextKpis: Record<string, RunArchiveReportKpiSet> | undefined = report.kpis
    ? {
        ...report.kpis,
        [population]: buildScopedKpiSet(
          population,
          report.kpis[population]?.label || population,
          summary,
          averageRate,
          peakVUsers,
          report.kpis[population]?.kpis.find(k => k.id === 'throughput')?.target,
          report.kpis[population],
        ),
        ...(population === 'transaction' && report.kpis.script
          ? {
              script: buildScopedKpiSet(
                'script',
                report.kpis.script.label || 'Script transactions',
                scriptSummary,
                scriptAvgRate,
                peakVUsers,
                report.kpis.script.kpis.find(k => k.id === 'throughput')?.target,
                report.kpis.script,
              ),
            }
          : {}),
      }
    : undefined

  return {
    ...report,
    overview: {
      ...report.overview,
      transactions: summary.transactions,
      errors: summary.errors,
      error_pct: summary.error_pct,
      avg_response_ms: summary.avg_response_ms,
      min_response_ms: summary.min_response_ms,
      max_response_ms: summary.max_response_ms,
      p50_ms: summary.p50_ms,
      p90_ms: summary.p90_ms,
      p95_ms: summary.p95_ms,
      p99_ms: summary.p99_ms,
      percentile_quality: summary.percentile_quality,
      not_timed: summary.not_timed,
      peak_tps: summary.peak_tps || 0,
      peak_active_vusers: peakVUsers,
    },
    metric_populations: nextMetricPopulations,
    by_transaction: nextByTx,
    by_request: nextByReq,
    by_unknown: nextByUnknown,
    by_action: Object.keys(nextByAction).length > 0 ? nextByAction : selectedStatsList.length > 0 ? (population === 'action' ? nextByReq : nextByTx) : {},
    sla_rows: nextSlaRows,
    sla_rollup: nextSlaRollup,
    transaction_response_time_sla_results: nextRtResults,
    group_breakdown: nextGroupBreakdown,
    time_anatomy: nextTimeAnatomy,
    error_patterns: nextErrorPatterns,
    kpis: nextKpis,
  }
}
