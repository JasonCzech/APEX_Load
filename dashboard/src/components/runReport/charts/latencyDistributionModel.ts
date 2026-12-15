import type { ArchiveLatencyDistribution, LatencyDistributionItemMeta, LatencyHeatmap, LatencyHistogram, LatencyPercentilePoint } from '../../../types/latencyDistribution'
import { shortAutomaticName } from '../transactionCollapseModel'
import { round } from './chartGeometry'

/** The lowest value a log axis draws: the route's own bin floor. */
export const LATENCY_LOG_FLOOR_MS = 0.001

/** Palette slots matching SynchronizedTimeline (--chart-1..--chart-8) for histogram series. */
export const HISTOGRAM_SERIES_COLOURS = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
  'var(--chart-6)',
  'var(--chart-7)',
  'var(--chart-8)',
] as const

/** Percentiles marked on the histogram. */
export const LATENCY_MARKED_PERCENTILES = [50, 95, 99] as const

/**
 * The heatmap's count scale: viridis, which is ordered in lightness (dark to
 * light) and reads in both themes and in greyscale. Seven steps, so each
 * colour in the legend names a range of counts.
 */
export const HEAT_COLOURS = ['#440154', '#443a83', '#31688e', '#21908d', '#35b779', '#8fd744', '#fde725'] as const

/** The domain logScale draws for [min, max]: the data's own, a decade wide when it has no span. */
export function logDomain(min: number, max: number): [number, number] {
  const low = Number.isFinite(min) && min > 0 ? Math.max(LATENCY_LOG_FLOOR_MS, min) : Number.isFinite(max) && max > 0 ? max / 10 : 1
  const high = Number.isFinite(max) && max > low ? max : low * 10
  return [low, high]
}

/** Where a limit sits against a range: inside it, or off the scale on one side. */
export function limitPlacement(limit: number, min: number, max: number): 'in' | 'below' | 'above' {
  return limit < min ? 'below' : limit > max ? 'above' : 'in'
}

/**
 * A log10 scale from [min, max] onto [from, to]; values are clamped to the
 * domain. The domain is the data's own; only an empty or single-value one
 * (max ≤ min) is widened to a decade so it has a span.
 */
export function logScale(min: number, max: number, from: number, to: number): (value: number) => number {
  const [low, high] = logDomain(min, max)
  const lo = Math.log10(low)
  const hi = Math.log10(high)
  const span = hi - lo || 1
  return value => {
    const at = Math.log10(Math.min(Math.max(value, 10 ** lo), 10 ** hi))
    return from + ((at - lo) / span) * (to - from)
  }
}

/** The bin of edges that holds value (the last bin holds its upper edge); -1 outside them all. */
export function binIndexOf(edges: readonly number[], value: number): number {
  if (edges.length < 2 || !Number.isFinite(value) || value < edges[0] || value > edges[edges.length - 1]) return -1
  for (let index = 0; index < edges.length - 1; index += 1) {
    if (value < edges[index + 1]) return index
  }
  return edges.length - 2
}

/** The curve's value at a percentile it carries exactly, if any. */
export function percentileAt(curve: readonly LatencyPercentilePoint[] | null | undefined, p: number): number | undefined {
  const point = curve?.find(item => Math.abs(item.p - p) < 1e-9)
  return point && Number.isFinite(point.ms) ? point.ms : undefined
}

/**
 * A percentile curve's X position: the number of nines (P90 = 1, P99 = 2,
 * P99.9 = 3), so the tail gets as much room as the body.
 */
export function ninesOf(p: number): number {
  return -Math.log10(Math.max(1e-6, 1 - Math.min(p, 99.9999) / 100))
}

/**
 * A heatmap column's percentile, read from its counts: the row where the
 * cumulative count reaches the share, interpolated on the log scale within
 * that row. Undefined for an empty column.
 */
export function columnPercentile(counts: readonly number[], edges: readonly number[], share: number): number | undefined {
  const total = counts.reduce((sum, count) => sum + Math.max(0, count), 0)
  if (!(total > 0) || edges.length !== counts.length + 1) return undefined
  const target = total * share
  let seen = 0
  for (let row = 0; row < counts.length; row += 1) {
    const count = Math.max(0, counts[row])
    if (count > 0 && seen + count >= target) {
      const within = (target - seen) / count
      const lo = Math.log10(Math.max(LATENCY_LOG_FLOOR_MS, edges[row]))
      const hi = Math.log10(Math.max(LATENCY_LOG_FLOOR_MS, edges[row + 1]))
      return 10 ** (lo + within * (hi - lo))
    }
    seen += count
  }
  return edges[edges.length - 1]
}

/** The colour step of a count on a log scale up to max; -1 for none. */
export function heatLevel(count: number, max: number): number {
  if (!(count > 0) || !(max > 0)) return -1
  if (max <= 1) return HEAT_COLOURS.length - 1
  const share = Math.log(count) / Math.log(max)
  return Math.min(HEAT_COLOURS.length - 1, Math.max(0, Math.floor(share * HEAT_COLOURS.length)))
}

/**
 * The legend: each colour the cells can take, with the lowest count drawn in
 * it. Colours come from heatLevel itself, so legend and cells always agree;
 * a step no whole count reaches is left out.
 */
export function heatLegend(max: number): { colour: string; from: number }[] {
  if (!(max > 0)) return []
  const out: { colour: string; from: number }[] = []
  let previous = -1
  // Walk the whole counts at which the level changes (at most seven steps).
  for (let level = 0; level < HEAT_COLOURS.length; level += 1) {
    const threshold = max <= 1 ? 1 : Math.max(1, Math.ceil(Math.exp((level / HEAT_COLOURS.length) * Math.log(max)) - 1e-9))
    const from = Math.min(Math.max(1, Math.floor(max)), threshold)
    const actual = heatLevel(from, max)
    if (actual <= previous) continue
    previous = actual
    out.push({ colour: HEAT_COLOURS[actual], from })
  }
  return out
}

export interface HeatmapCell {
  column: number
  row: number
  timeStart: string
  timeEnd: string
  lowerMs: number
  upperMs: number
  count: number
}

/** Every cell of a heatmap, column by column: the CSV's rows. */
export function heatmapCells(heatmap: LatencyHeatmap | null | undefined): HeatmapCell[] {
  if (!heatmap) return []
  const cells: HeatmapCell[] = []
  heatmap.counts.forEach((column, columnIndex) => {
    column.forEach((count, row) => {
      cells.push({
        column: columnIndex,
        row,
        timeStart: heatmap.time_edges[columnIndex],
        timeEnd: heatmap.time_edges[columnIndex + 1],
        lowerMs: heatmap.latency_edges_ms[row],
        upperMs: heatmap.latency_edges_ms[row + 1],
        count,
      })
    })
  })
  return cells
}

export interface HeatmapColumnSummary {
  column: number
  timeStart: string
  timeEnd: string
  count: number
  p50Ms?: number
  p95Ms?: number
}

/** One row per time column: its sample count, P50, and P95, for the table, tooltips, and the P95 line. */
export function heatmapColumns(heatmap: LatencyHeatmap | null | undefined): HeatmapColumnSummary[] {
  if (!heatmap) return []
  return heatmap.counts.map((counts, column) => ({
    column,
    timeStart: heatmap.time_edges[column],
    timeEnd: heatmap.time_edges[column + 1],
    count: counts.reduce((sum, count) => sum + Math.max(0, count), 0),
    p50Ms: columnPercentile(counts, heatmap.latency_edges_ms, 0.5),
    p95Ms: columnPercentile(counts, heatmap.latency_edges_ms, 0.95),
  }))
}

export type HistogramBinSlaStatus = 'within' | 'straddles' | 'exceeds' | 'none'

export interface HistogramBinStat {
  bin: number
  lowMs: number
  highMs: number
  count: number
  sharePct: number
  cumulativeCount: number
  cumulativePct: number
  slaStatus: HistogramBinSlaStatus
}

export interface HistogramSlaSummary {
  totalCount: number
  overSlaCount: number
  overSlaPct: number
  straddlingBins: number
  exceedingBins: number
  bins: HistogramBinStat[]
}

export interface HistogramSigmaBands {
  meanMs: number
  stdDevMs: number
  oneSigmaRaw: [number, number]
  twoSigmaRaw: [number, number]
  oneSigma: [number, number]
  twoSigma: [number, number]
}

/**
 * Estimates weighted mean, sample standard deviation, and +/-1 and +/-2 sigma intervals
 * from binned histogram counts over log-spaced latency bin edges.
 */
export function histogramSigmaBands(
  edges: readonly number[],
  counts: readonly number[],
): HistogramSigmaBands | null {
  if (edges.length < 2 || counts.length !== edges.length - 1) return null
  const [domainMin, domainMax] = logDomain(edges[0], edges[edges.length - 1])
  const weightedBins: Array<{ count: number; mid: number }> = []
  let totalCount = 0

  for (let i = 0; i < counts.length; i += 1) {
    const rawCount = counts[i]
    const count = typeof rawCount === 'number' && Number.isFinite(rawCount) && rawCount > 0 ? rawCount : 0
    if (count <= 0) continue
    const low = edges[i]
    const high = edges[i + 1]
    if (!Number.isFinite(low) || !Number.isFinite(high)) continue
    const mid = low > 0 && high > low ? Math.sqrt(low) * Math.sqrt(high) : (low + high) / 2
    if (!Number.isFinite(mid)) continue
    weightedBins.push({ count, mid })
    totalCount += count
  }

  if (totalCount < 2 || weightedBins.length < 2) return null

  let meanMs = 0
  for (const bin of weightedBins) {
    meanMs += (bin.count / totalCount) * bin.mid
  }
  if (!Number.isFinite(meanMs)) return null

  let maxAbsDev = 0
  for (const bin of weightedBins) {
    maxAbsDev = Math.max(maxAbsDev, Math.abs(bin.mid - meanMs))
  }
  if (!(maxAbsDev > 0) || !Number.isFinite(maxAbsDev)) return null

  let scaledSumSq = 0
  for (const bin of weightedBins) {
    const scaled = (bin.mid - meanMs) / maxAbsDev
    scaledSumSq += bin.count * scaled * scaled
  }
  const stdDevMs = maxAbsDev * Math.sqrt(Math.max(0, scaledSumSq / (totalCount - 1)))
  if (!(stdDevMs > 0) || !Number.isFinite(stdDevMs)) return null

  const clampDomain = (value: number) => Math.min(domainMax, Math.max(domainMin, value))
  const oneSigmaRaw: [number, number] = [meanMs - stdDevMs, meanMs + stdDevMs]
  const twoSigmaRaw: [number, number] = [meanMs - 2 * stdDevMs, meanMs + 2 * stdDevMs]

  return {
    meanMs,
    stdDevMs,
    oneSigmaRaw,
    twoSigmaRaw,
    oneSigma: [clampDomain(oneSigmaRaw[0]), clampDomain(oneSigmaRaw[1])],
    twoSigma: [clampDomain(twoSigmaRaw[0]), clampDomain(twoSigmaRaw[1])],
  }
}

/** Per-bin distribution shares, cumulative CDF progress, and SLA breach classification. */
export function histogramBinStats(
  edges: readonly number[],
  counts: readonly number[],
  slaMs?: number,
  exactOverSlaCount?: number,
  exactTotalCount?: number,
): HistogramSlaSummary {
  const safeCounts = counts.map(c => (Number.isFinite(c) && c > 0 ? c : 0))
  const binTotalCount = safeCounts.reduce((sum, c) => sum + c, 0)
  const totalCount = typeof exactTotalCount === 'number' && Number.isFinite(exactTotalCount) && exactTotalCount > 0
    ? Math.round(exactTotalCount)
    : binTotalCount
  const hasSla = typeof slaMs === 'number' && Number.isFinite(slaMs) && slaMs > 0

  let cumulativeCount = 0
  let overSlaFloat = 0
  let straddlingBins = 0
  let exceedingBins = 0

  const bins: HistogramBinStat[] = safeCounts.map((count, bin) => {
    const lowMs = edges[bin] ?? 0
    const highMs = edges[bin + 1] ?? lowMs
    cumulativeCount += count
    const sharePct = binTotalCount > 0 ? (count / binTotalCount) * 100 : 0
    const cumulativePct = binTotalCount > 0 ? (cumulativeCount / binTotalCount) * 100 : 0

    let slaStatus: HistogramBinSlaStatus = 'none'
    if (hasSla) {
      if (lowMs >= slaMs) {
        slaStatus = 'exceeds'
        if (count > 0) exceedingBins += 1
        overSlaFloat += count
      } else if (highMs > slaMs) {
        slaStatus = 'straddles'
        if (count > 0) straddlingBins += 1
        const span = highMs - lowMs
        if (span > 0 && count > 0) {
          overSlaFloat += count * ((highMs - slaMs) / span)
        }
      } else {
        slaStatus = 'within'
      }
    }

    return {
      bin,
      lowMs,
      highMs,
      count,
      sharePct,
      cumulativeCount,
      cumulativePct,
      slaStatus,
    }
  })

  const scaledOverSla = binTotalCount > 0 && totalCount !== binTotalCount
    ? overSlaFloat * (totalCount / binTotalCount)
    : overSlaFloat
  const overSlaCount = hasSla
    ? typeof exactOverSlaCount === 'number' && Number.isFinite(exactOverSlaCount) && exactOverSlaCount >= 0
      ? Math.min(totalCount, Math.round(exactOverSlaCount))
      : Math.min(totalCount, Math.round(scaledOverSla))
    : 0
  const overSlaPct = hasSla && totalCount > 0 ? (overSlaCount / totalCount) * 100 : 0

  return {
    totalCount,
    overSlaCount,
    overSlaPct,
    straddlingBins,
    exceedingBins,
    bins,
  }
}

/** The views a response can draw: scalar-only archives have the curve alone. */
export function latencyViews(distribution: ArchiveLatencyDistribution | null | undefined): ('histogram' | 'curve' | 'heatmap')[] {
  if (!distribution) return []
  const views: ('histogram' | 'curve' | 'heatmap')[] = []
  if (distribution.quality !== 'scalar' && distribution.histogram && distribution.histogram.counts.length > 0) views.push('histogram')
  if ((distribution.percentile_curve ?? []).length > 0) views.push('curve')
  if (distribution.quality !== 'scalar' && distribution.heatmap && distribution.heatmap.counts.length > 0) views.push('heatmap')
  return views
}

export interface ResolvedHistogramSeries {
  key: string
  name: string
  displayName: string
  groups: readonly string[]
  groupLabel?: string
  fullLabel: string
  isOther: boolean
  color: string
  count: number
  errors: number
  overSlaCount?: number
  slaMs?: number
  p50Ms?: number
  p95Ms?: number
  p99Ms?: number
  counts: readonly number[]
}

/**
 * Resolves valid histogram series into display labels, owning group summaries,
 * and theme colours aligned with SynchronizedTimeline.
 */
export function resolveHistogramSeries(
  histogram: LatencyHistogram | null | undefined,
  itemsMeta?: readonly LatencyDistributionItemMeta[],
): ResolvedHistogramSeries[] {
  if (!histogram?.series?.length) return []
  const binCount = histogram.counts.length
  const metaByName = new Map((itemsMeta ?? []).map(item => [item.name, item]))
  const byKeyIndex = new Map<string, number>()
  const out: ResolvedHistogramSeries[] = []
  histogram.series.forEach(raw => {
    if (!raw || raw.count <= 0 || !Array.isArray(raw.counts) || raw.counts.length !== binCount) return
    const isOther = Boolean(raw.is_other) || raw.name === '__other__'
    const key = isOther ? '__other__' : raw.name
    const rawOverSla = typeof raw.over_sla_count === 'number' && Number.isFinite(raw.over_sla_count) && raw.over_sla_count >= 0
      ? raw.over_sla_count
      : undefined
    const existingIdx = byKeyIndex.get(key)
    if (existingIdx !== undefined) {
      const prev = out[existingIdx]
      out[existingIdx] = {
        ...prev,
        count: prev.count + raw.count,
        errors: prev.errors + (raw.errors ?? 0),
        overSlaCount: prev.overSlaCount !== undefined && rawOverSla !== undefined ? prev.overSlaCount + rawOverSla : undefined,
        p50Ms: undefined,
        p95Ms: undefined,
        p99Ms: undefined,
        counts: prev.counts.map((c, b) => c + Math.max(0, raw.counts[b] ?? 0)),
      }
      return
    }
    const index = out.length
    const meta = isOther ? undefined : metaByName.get(raw.name)
    const displayName = isOther ? (raw.is_other && raw.name && raw.name !== '__other__' ? raw.name : 'Other') : (meta?.displayName || shortAutomaticName(raw.name))
    const groups = isOther
      ? []
      : (meta?.groups && meta.groups.length > 0 ? [...meta.groups] : raw.group ? [raw.group] : [])
    const groupLabel = groups.length === 1 ? groups[0] : groups.length > 1 ? `${groups.length} groups` : undefined
    const fullLabel = groupLabel && groupLabel !== displayName ? `${displayName} (${groupLabel})` : displayName
    const color = isOther ? 'var(--text-muted)' : (meta?.color || HISTOGRAM_SERIES_COLOURS[index % HISTOGRAM_SERIES_COLOURS.length])
    byKeyIndex.set(key, index)
    out.push({
      key,
      name: raw.name,
      displayName,
      groups,
      groupLabel,
      fullLabel,
      isOther,
      color,
      count: raw.count,
      errors: raw.errors ?? 0,
      overSlaCount: rawOverSla,
      slaMs: typeof meta?.slaMs === 'number' && Number.isFinite(meta.slaMs) && meta.slaMs > 0 ? meta.slaMs : undefined,
      p50Ms: typeof raw.p50_ms === 'number' && Number.isFinite(raw.p50_ms) && raw.p50_ms >= 0 ? raw.p50_ms : undefined,
      p95Ms: typeof raw.p95_ms === 'number' && Number.isFinite(raw.p95_ms) && raw.p95_ms >= 0 ? raw.p95_ms : undefined,
      p99Ms: typeof raw.p99_ms === 'number' && Number.isFinite(raw.p99_ms) && raw.p99_ms >= 0 ? raw.p99_ms : undefined,
      counts: raw.counts,
    })
  })
  return out
}

export type MarkedPercentile = { p: (typeof LATENCY_MARKED_PERCENTILES)[number]; value: number }

/**
 * Resolves the P50, P95, and P99 marks shown above and across the histogram:
 * shows exact per-series quantiles when one series is selected, interpolated
 * combined quantiles for a multi-series subset, and overall marks otherwise.
 */
export function resolveHistogramMarks(
  overallMarks: readonly MarkedPercentile[],
  edges: readonly number[] | undefined,
  resolvedSeries: readonly ResolvedHistogramSeries[],
  selectedSeriesKeys: ReadonlySet<string>,
): MarkedPercentile[] {
  if (resolvedSeries.length <= 1 || selectedSeriesKeys.size === 0 || selectedSeriesKeys.size >= resolvedSeries.length) {
    return [...overallMarks]
  }
  const hasEdges = Array.isArray(edges) && edges.length > 1
  if (selectedSeriesKeys.size === 1) {
    const selected = resolvedSeries.find(s => selectedSeriesKeys.has(s.key))
    if (!selected) return [...overallMarks]
    const marks: MarkedPercentile[] = []
    for (const p of LATENCY_MARKED_PERCENTILES) {
      const exact = p === 50 ? selected.p50Ms : p === 95 ? selected.p95Ms : selected.p99Ms
      const value = typeof exact === 'number' && Number.isFinite(exact)
        ? exact
        : hasEdges
          ? columnPercentile(selected.counts, edges, p / 100)
          : undefined
      if (value !== undefined && Number.isFinite(value)) marks.push({ p, value })
    }
    return marks.length > 0 ? marks : [...overallMarks]
  }
  if (!hasEdges) return [...overallMarks]
  const binCount = edges.length - 1
  const combinedCounts = new Array<number>(binCount).fill(0)
  for (const s of resolvedSeries) {
    if (!selectedSeriesKeys.has(s.key)) continue
    for (let b = 0; b < binCount; b += 1) {
      combinedCounts[b] += Math.max(0, s.counts[b] ?? 0)
    }
  }
  const marks: MarkedPercentile[] = []
  for (const p of LATENCY_MARKED_PERCENTILES) {
    const value = columnPercentile(combinedCounts, edges, p / 100)
    if (value !== undefined && Number.isFinite(value)) marks.push({ p, value })
  }
  return marks.length > 0 ? marks : [...overallMarks]
}

/**
 * Hit-tests which overlaid (baseline-anchored) histogram series bar lies under pointer Y within a bin.
 * Returns null in single-series mode or when no bar is within reach of the pointer.
 */
export function hitHistogramSeriesAt(
  bin: number,
  relY: number,
  plotHeight: number,
  countMax: number,
  series: readonly ResolvedHistogramSeries[],
  selectedSeriesKeys?: ReadonlySet<string>,
): string | null {
  if (series.length <= 1 || bin < 0 || plotHeight <= 0 || countMax <= 0) return null
  type Candidate = { key: string; selected: number; count: number; idx: number; topRelY: number }
  const items: Candidate[] = []
  series.forEach((s, idx) => {
    const count = Math.max(0, s.counts[bin] ?? 0)
    if (count <= 0) return
    const selected = selectedSeriesKeys?.has(s.key) ? 1 : 0
    const minPx = selected ? 2 : 1
    const segPx = Math.max(minPx, (count / countMax) * plotHeight)
    const topRelY = Math.max(0, plotHeight - segPx)
    items.push({ key: s.key, selected, count, idx, topRelY })
  })
  if (items.length === 0) return null
  let matches = items.filter(item => relY >= item.topRelY && relY <= plotHeight)
  if (matches.length === 0) {
    matches = items.filter(item => relY >= item.topRelY - 4 && relY <= plotHeight)
  }
  if (matches.length === 0) return null
  matches.sort((a, b) => {
    if (a.selected !== b.selected) return b.selected - a.selected
    if (a.count !== b.count) return a.count - b.count
    return b.idx - a.idx
  })
  return matches[0].key
}

/** Positions the hover tooltip safely inside container bounds, switching to full-width inset anchoring below 372 px. */
export function tooltipPlacement(anchorX: number, anchorY: number, containerWidth: number, extraRows = 0, containerHeight = 200) {
  const estHeight = 86 + extraRows * 22
  const top = Math.max(4, Math.min(Math.max(4, containerHeight - estHeight), round(anchorY - 10)))
  const flipLeft = anchorX > containerWidth * 0.5
  if (containerWidth < 372) {
    return {
      top,
      maxWidth: Math.max(96, round(containerWidth - 12)),
      ...(flipLeft ? { left: 6 } : { right: 6 }),
    }
  }
  const sideRoom = flipLeft ? anchorX - 18 : containerWidth - anchorX - 18
  const maxWidth = Math.max(96, Math.min(320, round(sideRoom)))
  return {
    top,
    maxWidth,
    ...(flipLeft
      ? { right: Math.max(6, round(containerWidth - anchorX + 12)) }
      : { left: Math.max(6, round(anchorX + 12)) }),
  }
}

/** "Covers 97% of the run's 19,523 samples …" when the archive lost some interval evidence. */
export function coverageText(data: Pick<ArchiveLatencyDistribution, 'count' | 'expected_count' | 'coverage_pct'>): string | null {
  const expected = data.expected_count
  if (typeof expected !== 'number' || !(expected > 0) || data.count >= expected) return null
  const pct = typeof data.coverage_pct === 'number' ? data.coverage_pct : (data.count / expected) * 100
  const shown = pct >= 99.5 ? '>99' : Math.floor(pct).toLocaleString()
  return `Covers ${shown}% of the run's ${expected.toLocaleString()} samples: the archive did not keep distribution evidence for every interval, so these percentiles can differ from the SLA scoreboard, which counts every sample.`
}

