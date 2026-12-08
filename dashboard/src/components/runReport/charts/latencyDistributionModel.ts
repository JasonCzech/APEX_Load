import type { ArchiveLatencyDistribution, LatencyHeatmap, LatencyPercentilePoint } from '../../../types/latencyDistribution'

/** The lowest value a log axis draws: the route's own bin floor. */
export const LATENCY_LOG_FLOOR_MS = 0.001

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

/** Per-bin distribution shares, cumulative CDF progress, and SLA breach classification. */
export function histogramBinStats(
  edges: readonly number[],
  counts: readonly number[],
  slaMs?: number,
): HistogramSlaSummary {
  const safeCounts = counts.map(c => (Number.isFinite(c) && c > 0 ? c : 0))
  const totalCount = safeCounts.reduce((sum, c) => sum + c, 0)
  const hasSla = typeof slaMs === 'number' && Number.isFinite(slaMs) && slaMs > 0

  let cumulativeCount = 0
  let overSlaFloat = 0
  let straddlingBins = 0
  let exceedingBins = 0

  const bins: HistogramBinStat[] = safeCounts.map((count, bin) => {
    const lowMs = edges[bin] ?? 0
    const highMs = edges[bin + 1] ?? lowMs
    cumulativeCount += count
    const sharePct = totalCount > 0 ? (count / totalCount) * 100 : 0
    const cumulativePct = totalCount > 0 ? (cumulativeCount / totalCount) * 100 : 0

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

  const overSlaCount = hasSla ? Math.min(totalCount, Math.round(overSlaFloat)) : 0
  const overSlaPct = hasSla && totalCount > 0 ? (overSlaFloat / totalCount) * 100 : 0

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

/** "Covers 97% of the run's 19,523 samples …" when the archive lost some interval evidence. */
export function coverageText(data: Pick<ArchiveLatencyDistribution, 'count' | 'expected_count' | 'coverage_pct'>): string | null {
  const expected = data.expected_count
  if (typeof expected !== 'number' || !(expected > 0) || data.count >= expected) return null
  const pct = typeof data.coverage_pct === 'number' ? data.coverage_pct : (data.count / expected) * 100
  const shown = pct >= 99.5 ? '>99' : Math.floor(pct).toLocaleString()
  return `Covers ${shown}% of the run's ${expected.toLocaleString()} samples: the archive did not keep distribution evidence for every interval, so these percentiles can differ from the SLA scoreboard, which counts every sample.`
}

