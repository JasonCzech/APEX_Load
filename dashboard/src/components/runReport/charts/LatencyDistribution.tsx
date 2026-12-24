import { useEffect, useMemo, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode } from 'react'

import { useApi } from '../../../hooks/useApi'
import type { ArchiveLatencyDistribution, LatencyDistributionItemMeta } from '../../../types/latencyDistribution'
import ExportableChart from '../../ExportableChart'
import type { ChartExportColumn } from '../../exportableChartUtils'
import LoadingState from '../../ux/LoadingState'
import { formatElapsed, formatMetric } from '../metricVocabulary'
import ChartTableToggle from './ChartTableToggle'
import { linePath, niceCeil, round, useChartWidth } from './chartGeometry'
import {
  binIndexOf, coverageText, hasMixedSlaTargets, HEAT_COLOURS, heatLegend, heatLevel, heatmapCells, heatmapColumns, histogramBinStats, histogramSigmaBands, hitHistogramSeriesAt, LATENCY_MARKED_PERCENTILES, latencyNotTimedText, latencyTimedCount, latencyViews, limitPlacement, logDomain, logScale, ninesOf, percentileAt, resolveHistogramMarks, resolveHistogramSeries, tooltipPlacement,
  type HeatmapCell, type HeatmapColumnSummary,
} from './latencyDistributionModel'
import './charts.css'
import './distributionCharts.css'

export interface LatencyDistributionProps {
  testId: string
  /** transaction, script, action or request; 'unknown' asks for the route's default (transaction). */
  population: string
  name?: string
  names?: readonly string[]
  group?: string
  /** The page's zoom window as RFC 3339 instants; either may be open. */
  from?: string
  to?: string
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
  /** The P95 limit, marked on every view. */
  slaMs?: number
  /** Epoch ms of the run start: the heatmap's time axis reads as elapsed time from it (else from its first column). */
  runStartMs?: number
  /** Controlled view (a report block's `mode`); omitted, the card keeps its own. One this scope cannot draw falls back as the card's own choice does. */
  mode?: LatencyDistributionView
  /** Called when the reader picks another view. */
  onModeChange?: (mode: LatencyDistributionView) => void
  /** Optional transaction/group catalog metadata to keep histogram colors synced with the timeline. */
  itemsMeta?: readonly LatencyDistributionItemMeta[]
  /** Notifies parent when distribution data finishes loading (used to supply exact merged percentiles for 1:N selections). */
  onLoaded?: (data: ArchiveLatencyDistribution | null) => void
  /** Narrows the report time window when the operator chooses a heatmap time slice. */
  onSelectTimeWindow?: (window: { from: number; to: number }) => void
}

export type LatencyDistributionView = 'histogram' | 'curve' | 'heatmap'
type View = LatencyDistributionView
type LoadState = { key: string; data?: ArchiveLatencyDistribution; notFound?: boolean; error?: string }

const TITLE = 'Latency distribution'
const HEIGHT = 200
const MARGIN = { left: 52, right: 16, top: 18, bottom: 24 }
const VIEW_LABELS: Record<View, string> = { histogram: 'Histogram', curve: 'Percentile curve', heatmap: 'Over time' }
const ms = (value: number | undefined) => formatMetric('p95', value)

function hitPlotPosition(
  event: Pick<MouseEvent<HTMLElement>, 'clientX' | 'clientY' | 'currentTarget'>,
  plotWidth: number,
  plotHeight: number,
) {
  const rect = event.currentTarget.getBoundingClientRect()
  if (rect.width > 0 && rect.height > 0) {
    return {
      relX: Math.max(0, Math.min(plotWidth, (event.clientX - rect.left) * (plotWidth / rect.width))),
      relY: Math.max(0, Math.min(plotHeight, (event.clientY - rect.top) * (plotHeight / rect.height))),
    }
  }
  return {
    relX: Math.max(0, Math.min(plotWidth, event.clientX)),
    relY: Math.max(0, Math.min(plotHeight, event.clientY)),
  }
}

function SlaBadge({ x, y, label }: { x: number; y: number; label: string }) {
  const width = Math.max(66, Math.round(label.length * 6.4 + 14))
  return (
    <g className="rr-latency-sla-badge" transform={`translate(${round(x)}, ${round(y)})`}>
      <rect width={width} height={16} rx={8} />
      <text x={round(width / 2)} y={11.5} textAnchor="middle">{label}</text>
    </g>
  )
}

const HISTOGRAM_COLUMNS: ChartExportColumn<{ lower: number; upper: number; count: number }>[] = [
  { key: 'lower_ms', label: 'From (ms)', value: row => row.lower },
  { key: 'upper_ms', label: 'To (ms)', value: row => row.upper },
  { key: 'count', label: 'Samples', value: row => row.count },
]
const CURVE_COLUMNS: ChartExportColumn<{ p: number; ms: number }>[] = [
  { key: 'percentile', label: 'Percentile', value: row => row.p },
  { key: 'ms', label: 'Response time (ms)', value: row => row.ms },
]
const HEATMAP_COLUMNS: ChartExportColumn<HeatmapCell>[] = [
  { key: 'time_start', label: 'From (UTC)', value: cell => cell.timeStart },
  { key: 'time_end', label: 'To (UTC)', value: cell => cell.timeEnd },
  { key: 'lower_ms', label: 'Latency from (ms)', value: cell => cell.lowerMs },
  { key: 'upper_ms', label: 'Latency to (ms)', value: cell => cell.upperMs },
  { key: 'count', label: 'Samples', value: cell => cell.count },
]

type HoveredHeatTarget =
  | { key: string; kind: 'cell'; column: number; row: number }
  | { key: string; kind: 'p95'; column: number }
  | { key: string; kind: 'sla'; column: number }

function pointToSegmentDistance(px: number, py: number, x1: number, y1: number, x2: number, y2: number): number {
  const dx = x2 - x1
  const dy = y2 - y1
  const lenSq = dx * dx + dy * dy
  if (lenSq <= 0) return Math.hypot(px - x1, py - y1)
  const t = Math.max(0, Math.min(1, ((px - x1) * dx + (py - y1) * dy) / lenSq))
  return Math.hypot(px - (x1 + t * dx), py - (y1 + t * dy))
}

/**
 * PT2.7: how latency is distributed in the page's scope and window, and how
 * that changed over the run. A histogram with P50, P95, P99 and the limit; the
 * percentile curve; and a time × latency heatmap with the P95 line. An archive
 * that kept only scalar percentiles draws the curve alone.
 */
export default function LatencyDistribution({ testId, population, name, names, group, from, to, vusersMin, vusersMax, vuserGroups, slaMs, runStartMs, itemsMeta, mode, onModeChange, onLoaded, onSelectTimeWindow }: LatencyDistributionProps) {
  const { getTestArchiveLatencyDistribution } = useApi()
  const namesKey = names?.join('\u0001') ?? ''
  const vuserGroupsKey = vuserGroups?.join('\u0001') ?? ''
  const validQuerySlaMs = typeof slaMs === 'number' && Number.isFinite(slaMs) && slaMs > 0 ? slaMs : undefined
  const key = [testId, population, name ?? '', namesKey, group ?? '', from ?? '', to ?? '', vusersMin ?? '', vusersMax ?? '', vuserGroupsKey, validQuerySlaMs ?? ''].join('\u0000')
  const [state, setState] = useState<LoadState>({ key: '' })
  const [localChosen, setLocalChosen] = useState<View>('histogram')
  const chosen = mode ?? localChosen
  const setChosen = (next: View) => {
    if (!mode) setLocalChosen(next)
    else onModeChange?.(next)
  }
  // The card's own choice is reported as it stands, on mount too, so a page
  // adding the card to a report never holds a choice from an earlier mount.
  const onModeChangeRef = useRef(onModeChange)
  onModeChangeRef.current = onModeChange
  useEffect(() => {
    if (!mode) onModeChangeRef.current?.(localChosen)
  }, [localChosen, mode, testId])
  const [asTable, setAsTable] = useState(false)
  const [showCumulative, setShowCumulative] = useState(true)
  const [showSigmaBands, setShowSigmaBands] = useState(false)
  const [hoveredBin, setHoveredBin] = useState<{ key: string; bin: number; seriesKey: string | null } | null>(null)
  const [selectedBins, setSelectedBins] = useState<{ key: string; range: [number, number] } | null>(null)
  const [dragBins, setDragBins] = useState<{ key: string; startBin: number; currentBin: number; moved: boolean } | null>(null)
  const dragBinsRef = useRef<{ key: string; startBin: number; currentBin: number; moved: boolean } | null>(null)
  const [hoveredPercentile, setHoveredPercentile] = useState<{ key: string; p: number } | null>(null)
  const [selectedPercentile, setSelectedPercentile] = useState<{ key: string; p: number } | null>(null)
  const [selectedHistSeries, setSelectedHistSeries] = useState<{ key: string; items: string[] } | null>(null)
  const [hoveredHeat, setHoveredHeat] = useState<HoveredHeatTarget | null>(null)
  const [selectedHeatSeries, setSelectedHeatSeries] = useState<{ key: string; items: string[] } | null>(null)
  const [pinnedHeatCol, setPinnedHeatCol] = useState<{ key: string; column: number } | null>(null)
  const [hoveredCurveIdx, setHoveredCurveIdx] = useState<{ key: string; idx: number } | null>(null)
  const suppressHistogramClickRef = useRef(false)
  const clearHistogramDrag = () => {
    dragBinsRef.current = null
    suppressHistogramClickRef.current = false
    setDragBins(null)
    setHoveredBin(null)
  }
  const [wrapRef, width] = useChartWidth()
  const onLoadedRef = useRef(onLoaded)
  onLoadedRef.current = onLoaded
  const namesRef = useRef(names)
  namesRef.current = names
  const vuserGroupsRef = useRef(vuserGroups)
  vuserGroupsRef.current = vuserGroups

  useEffect(() => {
    // A newer scope aborts the request in flight, so a slow answer never replaces a newer one.
    const controller = new AbortController()
    const currentNames = namesRef.current
    const currentGroups = vuserGroupsRef.current
    const query = {
      population: population === 'unknown' ? undefined : population,
      name: currentNames && currentNames.length > 0 ? undefined : name || undefined,
      names: currentNames && currentNames.length > 0 ? currentNames : undefined,
      group: group || undefined,
      from: from || undefined,
      to: to || undefined,
      vusers_min: vusersMin,
      vusers_max: vusersMax,
      vuser_group: currentGroups && currentGroups.length > 0 ? currentGroups : undefined,
      ...(validQuerySlaMs !== undefined ? { sla_ms: validQuerySlaMs } : {}),
    }
    getTestArchiveLatencyDistribution(testId, query, { signal: controller.signal })
      .then(data => {
        if (controller.signal.aborted) return
        setState({ key, data })
        onLoadedRef.current?.(data)
      })
      .catch((reason: unknown) => {
        if (controller.signal.aborted) return
        const status = (reason as { status?: number } | null)?.status
        setState(status === 404 ? { key, notFound: true } : { key, error: reason instanceof Error ? reason.message : 'The latency distribution could not be loaded.' })
        onLoadedRef.current?.(null)
      })
    return () => controller.abort()
  }, [getTestArchiveLatencyDistribution, key, testId, population, name, namesKey, group, from, to, vusersMin, vusersMax, vuserGroupsKey, validQuerySlaMs])

  const current = state.key === key ? state : undefined
  const data = current?.data
  const views = useMemo(() => latencyViews(data), [data])
  const view: View | undefined = views.includes(chosen) ? chosen : views[0]
  const curve = useMemo(() => (data?.percentile_curve ?? []).filter(point => Number.isFinite(point.ms) && point.ms >= 0), [data])
  const cells = useMemo(() => heatmapCells(data?.heatmap), [data])
  const columns = useMemo(() => heatmapColumns(data?.heatmap), [data])
  const resolvedSeries = useMemo(
    () => resolveHistogramSeries(data?.histogram, itemsMeta),
    [data?.histogram, itemsMeta],
  )
  const isMultiSeries = resolvedSeries.length > 1
  const validHistSeriesKeys = useMemo(() => new Set(resolvedSeries.map(s => s.key)), [resolvedSeries])
  const selectedHistSet = useMemo(() => {
    const activeItems = (selectedHistSeries?.key === key ? selectedHistSeries.items : []).filter(item => validHistSeriesKeys.has(item))
    return new Set(activeItems)
  }, [key, selectedHistSeries, validHistSeriesKeys])
  const hasSeriesSelection = isMultiSeries && selectedHistSet.size > 0
  const selectedSeriesList = useMemo(
    () => (hasSeriesSelection ? resolvedSeries.filter(s => selectedHistSet.has(s.key)) : []),
    [hasSeriesSelection, resolvedSeries, selectedHistSet],
  )
  const namedSeriesNames = useMemo(
    () => new Set(resolvedSeries.filter(s => !s.isOther).map(s => s.name)),
    [resolvedSeries],
  )
  const tailMetaItems = useMemo(
    () => (itemsMeta ?? []).filter(item => !namedSeriesNames.has(item.name)),
    [itemsMeta, namedSeriesNames],
  )
  const selectedSeriesSlaMs = useMemo(() => {
    if (selectedSeriesList.length === 0) return validQuerySlaMs
    const explicitValues: Array<number | undefined> = []
    for (const series of selectedSeriesList) {
      if (series.isOther && tailMetaItems.length > 0) {
        for (const item of tailMetaItems) explicitValues.push(item.slaMs)
      } else {
        explicitValues.push(series.slaMs)
      }
    }
    if (explicitValues.every(v => v === undefined)) return validQuerySlaMs
    if (explicitValues.some(v => v === undefined)) return undefined
    const first = explicitValues[0]!
    return explicitValues.every(v => Math.abs(v! - first) < 1e-6) ? first : undefined
  }, [selectedSeriesList, tailMetaItems, validQuerySlaMs])
  const isHistogramChart = view === 'histogram' && !asTable
  const effectiveSlaMs = isHistogramChart && hasSeriesSelection ? selectedSeriesSlaMs : validQuerySlaMs
  const hasLimit = typeof effectiveSlaMs === 'number' && effectiveSlaMs > 0
  const limitSlaMs = validQuerySlaMs
  const hasMixedSeriesSlas = useMemo(() => {
    if (isHistogramChart && hasSeriesSelection) {
      const selectedSlas: Array<number | undefined> = []
      for (const series of selectedSeriesList) {
        if (series.isOther && tailMetaItems.length > 0) {
          for (const item of tailMetaItems) selectedSlas.push(item.slaMs)
        } else {
          selectedSlas.push(series.slaMs)
        }
      }
      return hasMixedSlaTargets(selectedSlas)
    }
    const candidates = resolvedSeries.filter(s => !s.isOther)
    if (candidates.length > 0) {
      const hasOtherSeries = resolvedSeries.some(s => s.isOther)
      const combinedSlas = [
        ...candidates.map(s => s.slaMs),
        ...(tailMetaItems.length > 0 && (hasOtherSeries || validQuerySlaMs === undefined)
          ? tailMetaItems.map(item => item.slaMs)
          : []),
      ]
      return hasMixedSlaTargets(combinedSlas)
    }
    return itemsMeta ? hasMixedSlaTargets(itemsMeta.map(m => m.slaMs)) : false
  }, [hasSeriesSelection, isHistogramChart, itemsMeta, resolvedSeries, selectedSeriesList, tailMetaItems, validQuerySlaMs])
  const showMixedSlaNote = !asTable && !(isHistogramChart ? hasLimit : limitSlaMs !== undefined) && hasMixedSeriesSlas
  const totalHistogramSummary = useMemo(
    () => (data?.histogram
      ? histogramBinStats(
          data.histogram.edges_ms,
          data.histogram.counts,
          hasLimit ? effectiveSlaMs : undefined,
          effectiveSlaMs === validQuerySlaMs ? data.over_sla_count : undefined,
          latencyTimedCount(data),
        )
      : null),
    [data, effectiveSlaMs, hasLimit, validQuerySlaMs],
  )
  const activeHistogramSummary = useMemo(() => {
    if (!data?.histogram || !totalHistogramSummary) return null
    if (!hasSeriesSelection || selectedHistSet.size >= resolvedSeries.length) return totalHistogramSummary
    const binCount = data.histogram.counts.length
    const selectedCounts = new Array<number>(binCount).fill(0)
    let selectedTotalCount = 0
    let exactSelectedOver: number | undefined = effectiveSlaMs === validQuerySlaMs ? 0 : undefined
    for (const s of resolvedSeries) {
      if (!selectedHistSet.has(s.key)) continue
      selectedTotalCount += s.count
      for (let b = 0; b < binCount; b += 1) {
        selectedCounts[b] += Math.max(0, s.counts[b] ?? 0)
      }
      if (exactSelectedOver !== undefined) {
        if (s.overSlaCount === undefined) exactSelectedOver = undefined
        else exactSelectedOver += s.overSlaCount
      }
    }
    return histogramBinStats(data.histogram.edges_ms, selectedCounts, hasLimit ? effectiveSlaMs : undefined, exactSelectedOver, selectedTotalCount)
  }, [data?.histogram, effectiveSlaMs, hasLimit, hasSeriesSelection, resolvedSeries, selectedHistSet, totalHistogramSummary, validQuerySlaMs])
  const histogramSummary = activeHistogramSummary
  const histogramSigma = useMemo(
    () => (data?.histogram && histogramSummary
      ? histogramSigmaBands(data.histogram.edges_ms, histogramSummary.bins.map(bin => bin.count))
      : null),
    [data?.histogram, histogramSummary],
  )
  const marks = useMemo(
    () => LATENCY_MARKED_PERCENTILES.flatMap(p => { const value = percentileAt(curve, p); return value === undefined ? [] : [{ p, value }] }),
    [curve],
  )
  const histogramMarks = useMemo(
    () => resolveHistogramMarks(marks, data?.histogram?.edges_ms, resolvedSeries, selectedHistSet),
    [data?.histogram?.edges_ms, marks, resolvedSeries, selectedHistSet],
  )
  const displayedMarks = isHistogramChart ? histogramMarks : marks

  const activeHoveredBin = hoveredBin?.key === key ? hoveredBin.bin : null
  const activeHoveredSeries = hoveredBin?.key === key ? hoveredBin.seriesKey : null
  const activeSelectedRange = selectedBins?.key === key ? selectedBins.range : null
  const activeDragBins = dragBins?.key === key ? dragBins : null
  const activeSelectedPercentile = selectedPercentile?.key === key ? selectedPercentile.p : null
  const currentPercentile = (hoveredPercentile?.key === key ? hoveredPercentile.p : null) ?? activeSelectedPercentile
  const activeHoveredHeat = hoveredHeat?.key === key ? hoveredHeat : null
  const activePinnedHeatCol = pinnedHeatCol?.key === key ? pinnedHeatCol.column : null
  const activeHoveredCurveIdx = hoveredCurveIdx?.key === key ? hoveredCurveIdx.idx : null

  const shell = (body: ReactNode) => <section className="rr-chart-card" aria-label={TITLE} aria-busy={!current}>
    <h3 className="rr-chart-title">{TITLE}</h3>{body}
  </section>
  if (!current) return shell(<LoadingState what="latency distribution" inline className="rr-chart-empty" />)
  if (current.notFound) return shell(<p className="rr-chart-empty">Latency distributions were not captured for this run.</p>)
  if (current.error) return shell(<p className="rr-chart-empty" role="alert">The latency distribution could not be loaded: {current.error}</p>)
  if (data?.unavailable_reason) return shell(<p className="rr-chart-empty" data-unavailable="true">The distribution of script transactions is not available for this run: {data.unavailable_reason}.</p>)
  const notTimedText = data ? latencyNotTimedText(data) : null
  if (data && notTimedText && latencyTimedCount(data) === 0) return shell(<p className="rr-chart-empty">{notTimedText}</p>)
  if (!data || !view || data.count === 0) return shell(<p className="rr-chart-empty">No samples were recorded in this scope and window.</p>)

  const rightMargin = view === 'histogram' && showCumulative && !asTable ? 40 : MARGIN.right
  const plotWidth = Math.max(1, width - MARGIN.left - rightMargin)
  const plotHeight = HEIGHT - MARGIN.top - MARGIN.bottom
  const base = MARGIN.top + plotHeight
  const scalar = data.quality === 'scalar'
  const viewSlaMs = isHistogramChart ? effectiveSlaMs : limitSlaMs
  const viewHasLimit = typeof viewSlaMs === 'number' && viewSlaMs > 0
  const displayedCount = isHistogramChart && activeHistogramSummary ? activeHistogramSummary.totalCount : latencyTimedCount(data)
  const markText = displayedMarks.map(mark => `P${mark.p} ${ms(mark.value)}`).join(', ')
  const limitText = viewHasLimit ? `; limit ${ms(viewSlaMs)}` : ''
  const sampleText = `${displayedCount.toLocaleString()} sample${displayedCount === 1 ? '' : 's'}`
  const captions = [
    notTimedText,
    scalar && 'Only the P50, P90, P95 and P99 were recorded for this scope, so the curve is drawn through them and there is no histogram or heatmap.',
    coverageText(data) ?? (data.incomplete && 'Some intervals were incomplete or kept only scalar percentiles; the distribution leaves them out.'),
  ].filter(Boolean) as string[]

  let chart: ReactNode = null
  let selectionFooter: ReactNode = null
  let table: ReactNode = null
  let exportRows: readonly unknown[] = []
  let exportColumns: readonly ChartExportColumn<never>[] = []
  let description = ''

  const firstBreachBin = (bins: readonly { count: number; slaStatus: string }[]) =>
    bins.findIndex(b => (b.slaStatus === 'straddles' || b.slaStatus === 'exceeds') && b.count > 0)
  const activeFirstBreach = activeHistogramSummary && activeHistogramSummary.overSlaCount > 0
    ? firstBreachBin(activeHistogramSummary.bins)
    : -1
  const isOverSlaSelected = Boolean(
    activeHistogramSummary
      && activeHistogramSummary.overSlaCount > 0
      && activeFirstBreach >= 0
      && activeSelectedRange
      && activeSelectedRange[0] === activeFirstBreach
      && activeSelectedRange[1] === activeHistogramSummary.bins.length - 1,
  )

  if (view === 'histogram' && data.histogram && histogramSummary && totalHistogramSummary) {
    const { edges_ms: edges, counts } = data.histogram
    const rows = counts.map((count, index) => ({ lower: edges[index], upper: edges[index + 1], count }))
    const [domainMin, domainMax] = logDomain(edges[0], edges[edges.length - 1])
    const x = logScale(edges[0], edges[edges.length - 1], MARGIN.left, MARGIN.left + plotWidth)
    const maxSeriesCount = isMultiSeries
      ? Math.max(1, ...resolvedSeries.flatMap(s => s.counts.map(c => Math.max(0, c))))
      : Math.max(1, ...counts)
    const countMax = niceCeil(maxSeriesCount)
    const y = (count: number) => MARGIN.top + (1 - count / countMax) * plotHeight
    const yPct = (pct: number) => MARGIN.top + (1 - pct / 100) * plotHeight
    const placement = hasLimit && effectiveSlaMs !== undefined ? limitPlacement(effectiveSlaMs, edges[0], edges[edges.length - 1]) : undefined
    const slaX = hasLimit && effectiveSlaMs !== undefined && placement === 'in' ? round(x(effectiveSlaMs)) : undefined
    const slaLabel = hasLimit && effectiveSlaMs !== undefined ? `SLA ${ms(effectiveSlaMs)}` : ''
    const badgeWidth = Math.max(66, Math.round(slaLabel.length * 6.4 + 14))
    const slaBadgeX = slaX !== undefined ? Math.max(MARGIN.left, Math.min(MARGIN.left + plotWidth - badgeWidth, round(slaX - badgeWidth / 2))) : undefined
    const offScaleLimitRange: [number, number] | null = hasLimit && effectiveSlaMs !== undefined && placement !== 'in'
      ? (placement === 'above'
          ? [MARGIN.left + plotWidth - 110, MARGIN.left + plotWidth]
          : [MARGIN.left, MARGIN.left + 110])
      : null
    const sigmaLabels = (() => {
      if (!showSigmaBands || !histogramSigma) return []
      const candidates = [
        { label: '-1σ', raw: histogramSigma.oneSigmaRaw[0] },
        { label: '+1σ', raw: histogramSigma.oneSigmaRaw[1] },
        { label: '-2σ', raw: histogramSigma.twoSigmaRaw[0] },
        { label: '+2σ', raw: histogramSigma.twoSigmaRaw[1] },
      ]
      const placed: Array<{ label: string; px: number }> = []
      for (const item of candidates) {
        if (!(item.raw > domainMin && item.raw < domainMax)) continue
        const px = round(x(item.raw))
        if (px <= MARGIN.left + 14 || px >= MARGIN.left + plotWidth - 14) continue
        if (slaBadgeX !== undefined && px >= slaBadgeX - 16 && px <= slaBadgeX + badgeWidth + 16) continue
        if (offScaleLimitRange && px >= offScaleLimitRange[0] - 12 && px <= offScaleLimitRange[1] + 12) continue
        if (placed.some(prev => Math.abs(prev.px - px) < 26)) continue
        placed.push({ label: item.label, px })
      }
      return placed
    })()
    const cdfPoints: [number, number][] = showCumulative
      ? [
          [x(edges[0]), yPct(0)],
          ...histogramSummary.bins.map((bin): [number, number] => [x(bin.highMs), yPct(bin.cumulativePct)]),
        ]
      : []

    const binFromRelX = (relX: number) => {
      const ratio = Math.max(0, Math.min(1, relX / plotWidth))
      if (ratio <= 0) return 0
      if (ratio >= 1) return Math.max(0, edges.length - 2)
      const loEdge = edges[0]
      const hiEdge = edges[edges.length - 1]
      const value = loEdge > 0 && hiEdge > loEdge
        ? loEdge * (hiEdge / loEdge) ** ratio
        : loEdge + ratio * (hiEdge - loEdge)
      return binIndexOf(edges, Math.max(loEdge, Math.min(hiEdge, value)))
    }

    const activeDragRange: [number, number] | null = activeDragBins && activeDragBins.moved
      ? [Math.min(activeDragBins.startBin, activeDragBins.currentBin), Math.max(activeDragBins.startBin, activeDragBins.currentBin)]
      : null
    const highlightedRange = activeDragRange ?? activeSelectedRange
    const hoveredStat = activeHoveredBin !== null ? histogramSummary.bins[activeHoveredBin] : undefined

    const toggleHistSeries = (seriesKey: string) => {
      const baseItems = (selectedHistSeries?.key === key ? selectedHistSeries.items : []).filter(item => validHistSeriesKeys.has(item))
      const nextItems = baseItems.includes(seriesKey)
        ? baseItems.filter(item => item !== seriesKey)
        : [...baseItems, seriesKey]
      const hasSamplesInBand = activeSelectedRange !== null && (
        nextItems.length > 0
          ? resolvedSeries.some(
              s => nextItems.includes(s.key) && s.counts.slice(activeSelectedRange[0], activeSelectedRange[1] + 1).some(c => Math.max(0, c) > 0),
            )
          : counts.slice(activeSelectedRange[0], activeSelectedRange[1] + 1).some(c => Math.max(0, c) > 0)
      )
      if (activeSelectedPercentile !== null || isOverSlaSelected || (activeSelectedRange !== null && !hasSamplesInBand)) {
        setSelectedPercentile(null)
        setSelectedBins(null)
      }
      setSelectedHistSeries(nextItems.length > 0 ? { key, items: nextItems } : null)
    }

    const activeSeriesSet = hasSeriesSelection ? selectedHistSet : undefined
    const hitSeriesForBin = (bin: number, relY: number) => {
      if (!isMultiSeries) return null
      const inBin = highlightedRange === null || (bin >= highlightedRange[0] && bin <= highlightedRange[1])
      return hitHistogramSeriesAt(bin, relY, plotHeight, countMax, resolvedSeries, inBin ? activeSeriesSet : undefined)
    }

    const handleHistogramPointerDown = (event: PointerEvent<HTMLButtonElement>) => {
      if (event.button !== 0 && event.button !== undefined) return
      suppressHistogramClickRef.current = false
      const { relX, relY } = hitPlotPosition(event, plotWidth, plotHeight)
      const bin = binFromRelX(relX)
      const seriesKey = hitSeriesForBin(bin, relY)
      if (typeof event.pointerId === 'number') {
        event.currentTarget.setPointerCapture?.(event.pointerId)
      }
      const next = { key, startBin: bin, currentBin: bin, moved: false }
      dragBinsRef.current = next
      setDragBins(next)
      setHoveredBin({ key, bin, seriesKey })
    }

    const handleHistogramPointerMove = (event: PointerEvent<HTMLButtonElement>) => {
      const { relX, relY } = hitPlotPosition(event, plotWidth, plotHeight)
      const bin = binFromRelX(relX)
      const seriesKey = hitSeriesForBin(bin, relY)
      setHoveredBin({ key, bin, seriesKey })
      const prev = dragBinsRef.current
      if (prev && prev.key === key) {
        const next = { ...prev, currentBin: bin, moved: prev.moved || bin !== prev.startBin }
        dragBinsRef.current = next
        setDragBins(next)
      }
    }

    const handleHistogramPointerUp = (event: PointerEvent<HTMLButtonElement>) => {
      if (typeof event.pointerId === 'number') {
        event.currentTarget.releasePointerCapture?.(event.pointerId)
      }
      const active = dragBinsRef.current
      if (active && active.key === key && active.moved) {
        const range: [number, number] = [
          Math.min(active.startBin, active.currentBin),
          Math.max(active.startBin, active.currentBin),
        ]
        setSelectedBins({ key, range })
        setSelectedPercentile(null)
        suppressHistogramClickRef.current = true
      }
      dragBinsRef.current = null
      setDragBins(null)
    }

    const handleHistogramClick = (event: MouseEvent<HTMLButtonElement>) => {
      if (event.detail === 0) {
        clearHistogramDrag()
        setAsTable(true)
        return
      }
      if (suppressHistogramClickRef.current) {
        suppressHistogramClickRef.current = false
        return
      }
      const { relX, relY } = hitPlotPosition(event, plotWidth, plotHeight)
      const bin = binFromRelX(relX)
      if (isMultiSeries) {
        const hitSeries = hitSeriesForBin(bin, relY)
        if (hitSeries !== null) {
          const clearedOutOfBand = activeSelectedRange !== null && (bin < activeSelectedRange[0] || bin > activeSelectedRange[1])
          if (activeSelectedPercentile !== null || isOverSlaSelected || clearedOutOfBand) {
            setSelectedPercentile(null)
            setSelectedBins(null)
          }
          if (event.shiftKey || event.metaKey || event.ctrlKey) {
            toggleHistSeries(hitSeries)
          } else {
            setSelectedHistSeries(prev => {
              const prevItems = (prev?.key === key ? prev.items : []).filter(item => validHistSeriesKeys.has(item))
              if (!clearedOutOfBand && prevItems.length === 1 && prevItems[0] === hitSeries) return null
              return { key, items: [hitSeries] }
            })
          }
          return
        }
        setSelectedHistSeries(null)
        setSelectedBins(null)
        setSelectedPercentile(null)
        return
      }
      setSelectedPercentile(null)
      setSelectedBins(prev => {
        const sameSingle = prev && prev.key === key && prev.range[0] === bin && prev.range[1] === bin
        if (sameSingle) return null
        if (counts[bin] === 0) return null
        return { key, range: [bin, bin] }
      })
    }

    if (activeSelectedRange || hasSeriesSelection) {
      const selStart = activeSelectedRange ? activeSelectedRange[0] : 0
      const selEnd = activeSelectedRange ? activeSelectedRange[1] : counts.length - 1
      let selCount = 0
      if (hasSeriesSelection && !activeSelectedRange) {
        selCount = histogramSummary.totalCount
      } else if (hasSeriesSelection) {
        for (const s of resolvedSeries) {
          if (!selectedHistSet.has(s.key)) continue
          for (let i = selStart; i <= selEnd; i += 1) selCount += Math.max(0, s.counts[i] ?? 0)
        }
      } else {
        for (let i = selStart; i <= selEnd; i += 1) selCount += counts[i] ?? 0
      }
      const activeBinTotal = histogramSummary.bins.reduce((sum, b) => sum + b.count, 0)
      const overallBinTotal = totalHistogramSummary.bins.reduce((sum, b) => sum + b.count, 0)
      const denomCount = activeSelectedRange
        ? (hasSeriesSelection ? activeBinTotal : overallBinTotal)
        : totalHistogramSummary.totalCount
      const selPct = denomCount > 0 ? Math.min(100, (selCount / denomCount) * 100) : 0
      const selectedSeriesList = resolvedSeries.filter(s => selectedHistSet.has(s.key))
      const seriesLabel = selectedSeriesList.length === 1
        ? selectedSeriesList[0].fullLabel
        : `${selectedSeriesList.length} selected (${selectedSeriesList.map(s => s.displayName).join(', ')})`
      selectionFooter = (
        <div className="rr-latency-selection-bar" data-testid="latency-histogram-selection">
          <span>
            {hasSeriesSelection && activeSelectedRange ? (
              <>Selected: <strong>{seriesLabel}</strong> in <strong>{ms(edges[selStart])}–{ms(edges[selEnd + 1])}</strong></>
            ) : hasSeriesSelection ? (
              <>Selected: <strong>{seriesLabel}</strong></>
            ) : (
              <>Selected band: <strong>{ms(edges[selStart])}–{ms(edges[selEnd + 1])}</strong></>
            )}{' '}
            · {selCount.toLocaleString()} sample{selCount === 1 ? '' : 's'} ({selPct.toFixed(1)}%)
            {isOverSlaSelected && effectiveSlaMs !== undefined && selCount !== histogramSummary.overSlaCount && (
              <> · {histogramSummary.overSlaCount.toLocaleString()} ({histogramSummary.overSlaPct.toFixed(1)}%) &gt; {ms(effectiveSlaMs)}</>
            )}
          </span>
          <div className="rr-latency-selection-actions">
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => { setSelectedBins(null); setSelectedPercentile(null); setSelectedHistSeries(null) }}>Clear selection</button>
          </div>
        </div>
      )
    }

    description = `${TITLE}: ${sampleText} in ${counts.length} log-spaced bins from ${ms(edges[0])} to ${ms(edges[edges.length - 1])}. ${markText}${limitText}.`
    exportRows = isHistogramChart && hasSeriesSelection
      ? histogramSummary.bins.map(b => ({ lower: b.lowMs, upper: b.highMs, count: b.count }))
      : rows
    exportColumns = HISTOGRAM_COLUMNS as ChartExportColumn<never>[]
    const histogramBarNodes = (() => {
      const bars: { key: string; layer: number; segCount: number; seriesIdx: number; node: ReactNode }[] = []
      const layerOf = (isDimmed: boolean, isSelected: boolean, isHovered: boolean) => {
        if (isDimmed) return isHovered ? 1 : 0
        if (isHovered) return 4
        if (isSelected) return 3
        return 2
      }
      rows.forEach((row, index) => {
        if (row.count <= 0) return
        const stat = totalHistogramSummary.bins[index]
        const barX = round(x(row.lower))
        const barW = Math.max(1, round(x(row.upper) - x(row.lower) - 1))
        if (!isMultiSeries) {
          const inSelection = highlightedRange !== null && index >= highlightedRange[0] && index <= highlightedRange[1]
          const isDimmed = highlightedRange !== null && !inSelection
          const isHovered = activeHoveredBin === index
          const classes = ['rr-latency-bar']
          if (stat?.slaStatus === 'exceeds') classes.push('rr-latency-bar--exceeds')
          else if (stat?.slaStatus === 'straddles') classes.push('rr-latency-bar--straddles')
          if (isDimmed) classes.push('rr-latency-bar--dimmed')
          if (inSelection) classes.push('rr-latency-bar--selected')
          if (isHovered) classes.push('rr-latency-bar--hovered')
          bars.push({
            key: `bin-${index}`,
            layer: layerOf(isDimmed, inSelection, isHovered),
            segCount: row.count,
            seriesIdx: 0,
            node: (
              <rect key={index} className={classes.join(' ')} data-bin={index} data-sla-status={stat?.slaStatus ?? 'none'}
                data-selected={inSelection ? 'true' : undefined}
                data-dimmed={isDimmed ? 'true' : undefined}
                x={barX} y={round(y(row.count))} width={barW} height={round(base - y(row.count))}>
                <title>{`${ms(row.lower)}–${ms(row.upper)}: ${row.count.toLocaleString()}`}</title>
              </rect>
            ),
          })
          return
        }
        const hasAnyFilter = highlightedRange !== null || hasSeriesSelection
        const inBinSelection = highlightedRange === null || (index >= highlightedRange[0] && index <= highlightedRange[1])
        resolvedSeries.forEach((s, seriesIdx) => {
          const segCount = Math.max(0, s.counts[index] ?? 0)
          if (segCount <= 0) return
          const yTop = round(y(segCount))
          const inSeriesSelection = !hasSeriesSelection || selectedHistSet.has(s.key)
          const isSelected = hasAnyFilter && inBinSelection && inSeriesSelection
          const isDimmed = hasAnyFilter && !(inBinSelection && inSeriesSelection)
          const isHoveredSeg = activeHoveredBin === index && (activeHoveredSeries !== null ? activeHoveredSeries === s.key : !isDimmed)
          const minSegHeight = isSelected ? 2 : 1
          const segHeight = Math.max(minSegHeight, round(base - yTop))
          const segY = Math.max(MARGIN.top, round(base - segHeight))
          const classes = ['rr-latency-bar', 'rr-latency-bar--series']
          if (isDimmed) classes.push('rr-latency-bar--dimmed')
          if (isSelected) classes.push('rr-latency-bar--selected')
          if (isHoveredSeg) classes.push('rr-latency-bar--hovered')
          bars.push({
            key: `${index}:${s.key}`,
            layer: layerOf(isDimmed, isSelected, isHoveredSeg),
            segCount,
            seriesIdx,
            node: (
              <rect
                key={`${index}:${s.key}`}
                className={classes.join(' ')}
                style={{ fill: s.color }}
                data-bin={index}
                data-series={s.key}
                data-sla-status={stat?.slaStatus ?? 'none'}
                data-selected={isSelected ? 'true' : undefined}
                data-dimmed={isDimmed ? 'true' : undefined}
                x={barX}
                y={segY}
                width={barW}
                height={segHeight}
              >
                <title>{`${s.fullLabel} · ${ms(row.lower)}–${ms(row.upper)}: ${segCount.toLocaleString()} / ${row.count.toLocaleString()}`}</title>
              </rect>
            ),
          })
        })
      })
      bars.sort((a, b) => {
        if (a.layer !== b.layer) return a.layer - b.layer
        if (a.segCount !== b.segCount) return b.segCount - a.segCount
        return a.seriesIdx - b.seriesIdx
      })
      return bars.map(bar => bar.node)
    })()

    const stageNode = <div className="rr-latency-stage">
      <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
        {showSigmaBands && histogramSigma && (
          <g className="rr-latency-sigma-bands" data-testid="latency-histogram-sigma-bands">
            <rect
              className="rr-latency-sigma-band rr-latency-sigma-band--two"
              x={round(x(histogramSigma.twoSigma[0]))}
              y={MARGIN.top}
              width={Math.max(0, round(x(histogramSigma.twoSigma[1]) - x(histogramSigma.twoSigma[0])))}
              height={plotHeight}
              fillOpacity={0.06}
            />
            <rect
              className="rr-latency-sigma-band rr-latency-sigma-band--one"
              x={round(x(histogramSigma.oneSigma[0]))}
              y={MARGIN.top}
              width={Math.max(0, round(x(histogramSigma.oneSigma[1]) - x(histogramSigma.oneSigma[0])))}
              height={plotHeight}
              fillOpacity={0.11}
            />
            {sigmaLabels.map(({ label, px }) => (
              <text
                key={label}
                className="rr-latency-sigma-label"
                x={px}
                y={MARGIN.top - 5}
                textAnchor="middle"
              >
                {label}
              </text>
            ))}
          </g>
        )}
        {slaX !== undefined && (
          <rect
            className="rr-latency-sla-zone"
            x={slaX}
            y={MARGIN.top}
            width={Math.max(0, MARGIN.left + plotWidth - slaX)}
            height={plotHeight}
          />
        )}
        <g className="rr-latency-bars">{histogramBarNodes}</g>
        {activeDragRange && (
          <rect
            className="rr-latency-brush"
            x={round(x(edges[activeDragRange[0]]))}
            y={MARGIN.top}
            width={Math.max(2, round(x(edges[activeDragRange[1] + 1]) - x(edges[activeDragRange[0]])))}
            height={plotHeight}
          />
        )}
        {showCumulative && cdfPoints.length > 1 && (
          <>
            <path className="rr-latency-cdf" d={linePath(cdfPoints)} fill="none" strokeWidth={1.75} />
            <g className="rr-latency-cdf-axis">
              <text x={MARGIN.left + plotWidth + 5} y={MARGIN.top + 8}>100%</text>
              <text x={MARGIN.left + plotWidth + 5} y={round(yPct(50)) + 3}>50%</text>
              <text x={MARGIN.left + plotWidth + 5} y={base}>0%</text>
            </g>
          </>
        )}
        {histogramMarks.map((mark, index) => {
          const markBin = binIndexOf(edges, mark.value)
          const isMarkActive = currentPercentile === mark.p
          return <g key={mark.p} className={isMarkActive ? 'rr-latency-mark rr-latency-mark--active' : 'rr-latency-mark'} data-percentile={mark.p} data-bin={markBin}>
            <line x1={round(x(mark.value))} x2={round(x(mark.value))} y1={MARGIN.top} y2={base} strokeWidth="1.5" strokeDasharray="3 2" />
            <text x={round(x(mark.value)) + 3} y={MARGIN.top + 10 + index * 12}>P{mark.p}</text>
          </g>
        })}
        {hasLimit && effectiveSlaMs !== undefined && (placement === 'in' && slaX !== undefined
          ? <g className="rr-latency-limit" data-bin={binIndexOf(edges, effectiveSlaMs)}>
            <line className="rr-latency-sla-halo" x1={slaX} x2={slaX} y1={MARGIN.top - 2} y2={base} fill="none" strokeWidth={5} />
            <line className="rr-chart-limit rr-latency-sla-line" x1={slaX} x2={slaX} y1={MARGIN.top - 2} y2={base} strokeWidth={2.5} strokeDasharray="6 3" />
            <SlaBadge x={slaBadgeX ?? Math.max(MARGIN.left, Math.min(MARGIN.left + plotWidth - badgeWidth, round(slaX - badgeWidth / 2)))} y={1} label={slaLabel} />
          </g>
          // Off the scale: named at the edge it lies beyond, never drawn as if reached.
          : <text className="rr-chart-tick rr-latency-limit" data-off-scale={placement}
            x={placement === 'above' ? MARGIN.left + plotWidth : MARGIN.left} y={MARGIN.top - 6}
            textAnchor={placement === 'above' ? 'end' : 'start'}>
            {placement === 'above' ? `Limit ${ms(effectiveSlaMs)} →` : `← Limit ${ms(effectiveSlaMs)}`}
          </text>)}
        <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{countMax.toLocaleString()}</text>
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">0</text>
        <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{ms(edges[0])}</text>
        <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{ms(edges[edges.length - 1])} (log)</text>
      </svg>
      <button
        type="button"
        className="rr-latency-hit"
        data-testid="latency-histogram-hit"
        style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight }}
        aria-label={isMultiSeries
          ? 'Inspect or click bars by transaction or group, or drag across bins; press Enter or Space to switch to table view'
          : 'Inspect or drag across histogram response time bins to select a band; press Enter or Space to switch to table view'}
        onPointerDown={handleHistogramPointerDown}
        onPointerMove={handleHistogramPointerMove}
        onPointerUp={handleHistogramPointerUp}
        onPointerCancel={clearHistogramDrag}
        onPointerLeave={() => setHoveredBin(null)}
        onMouseLeave={() => setHoveredBin(null)}
        onClick={handleHistogramClick}
      />
      {hoveredStat && (() => {
        const contributors = isMultiSeries && activeHoveredBin !== null
          ? resolvedSeries
            .map(s => ({
              series: s,
              binCount: Math.max(0, s.counts[activeHoveredBin] ?? 0),
              active: activeHoveredSeries === s.key || selectedHistSet.has(s.key),
            }))
            .filter(entry => entry.binCount > 0)
            .sort((a, b) => {
              if (a.active !== b.active) return a.active ? -1 : 1
              return b.binCount - a.binCount
            })
            .slice(0, 6)
          : []
        const hoveredAnchorCount = isMultiSeries && activeHoveredBin !== null
          ? Math.min(
              countMax,
              Math.max(
                0,
                ...(hasSeriesSelection ? resolvedSeries.filter(s => selectedHistSet.has(s.key)) : resolvedSeries)
                  .map(s => Math.max(0, s.counts[activeHoveredBin] ?? 0)),
              ),
            )
          : hoveredStat.count
        return (
          <div
            className="rr-latency-tooltip"
            data-testid="latency-histogram-tooltip"
            role="tooltip"
            style={tooltipPlacement((x(hoveredStat.lowMs) + x(hoveredStat.highMs)) / 2, y(hoveredAnchorCount), width, contributors.length)}
          >
            <div className="rr-latency-tooltip-row">
              <strong>{ms(hoveredStat.lowMs)}–{ms(hoveredStat.highMs)}</strong>
              <span className="rr-latency-tooltip-value">{hoveredStat.sharePct.toFixed(1)}%</span>
            </div>
            <div className="rr-latency-tooltip-row">
              <span className="rr-latency-tooltip-meta">Count</span>
              <span className="rr-latency-tooltip-value">{hoveredStat.count.toLocaleString()}</span>
            </div>
            <div className="rr-latency-tooltip-row">
              <span className="rr-latency-tooltip-meta">Cumulative</span>
              <span className="rr-latency-tooltip-value">{hoveredStat.cumulativePct.toFixed(1)}%</span>
            </div>
            {hasLimit && effectiveSlaMs !== undefined && (
              <div className="rr-latency-tooltip-row">
                <span className="rr-latency-tooltip-meta">SLA ({ms(effectiveSlaMs)})</span>
                <span className={`rr-latency-tooltip-value${hoveredStat.slaStatus === 'within' ? '' : ' rr-latency-tooltip-sla'}`}>
                  {hoveredStat.slaStatus === 'exceeds' ? 'Exceeds SLA' : hoveredStat.slaStatus === 'straddles' ? 'Straddles SLA' : 'Within SLA'}
                </span>
              </div>
            )}
            {contributors.length > 0 && (
              <div className="rr-latency-tooltip-series">
                {contributors.map(({ series, binCount }) => {
                  const active = activeHoveredSeries === series.key || selectedHistSet.has(series.key)
                  return (
                    <div key={series.key} className="rr-latency-tooltip-row">
                      <span className={`rr-latency-tooltip-series-label${active ? ' is-active' : ''}`}>
                        <span className="rr-latency-tooltip-swatch" style={{ background: series.color }} aria-hidden="true" />
                        <span className="rr-latency-tooltip-series-text">{series.fullLabel}</span>
                      </span>
                      <span className="rr-latency-tooltip-value">{binCount.toLocaleString()}</span>
                    </div>
                  )
                })}
              </div>
            )}
          </div>
        )
      })()}
    </div>
    chart = isMultiSeries ? (
      <>
        {stageNode}
        <ul className="rr-chart-legend rr-heat-legend" aria-label="Transactions and groups">
          {resolvedSeries.map(series => {
            const pressed = selectedHistSet.has(series.key)
            return (
              <li key={series.key}>
                <button
                  type="button"
                  className={`rr-heat-legend-btn${hasSeriesSelection && !pressed ? ' is-dimmed' : ''}`}
                  aria-pressed={pressed}
                  data-hist-series={series.key}
                  onClick={() => toggleHistSeries(series.key)}
                >
                  <span className="rr-chart-swatch" style={{ background: series.color }} aria-hidden="true" />
                  {series.displayName}
                  {series.groupLabel && series.groupLabel !== series.displayName ? ` · ${series.groupLabel}` : ''}
                </button>
              </li>
            )
          })}
          {hasSeriesSelection && (
            <li>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => {
                  if (activeSelectedPercentile !== null || isOverSlaSelected) {
                    setSelectedPercentile(null)
                    setSelectedBins(null)
                  }
                  setSelectedHistSeries(null)
                }}
              >
                Clear
              </button>
            </li>
          )}
        </ul>
      </>
    ) : stageNode
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE}: histogram</caption>
      <thead><tr><th scope="col">Response time</th><th scope="col">Samples</th></tr></thead>
      <tbody>{rows.map((row, index) => <tr key={index}><th scope="row">{ms(row.lower)}–{ms(row.upper)}</th><td>{row.count.toLocaleString()}</td></tr>)}</tbody>
    </table>
  } else if (view === 'curve') {
    const values = [...curve.map(point => point.ms).filter(value => value > 0), ...(limitSlaMs !== undefined ? [limitSlaMs] : [])]
    // An all-zero curve with no limit still has a scale to draw its axis on.
    const [lo, hi] = logDomain(values.length ? Math.min(...values) : 1, values.length ? Math.max(...values) : 10)
    const y = logScale(lo, hi, base, MARGIN.top)
    const xMax = Math.max(3, ...curve.map(point => ninesOf(point.p)))
    const x = (p: number) => MARGIN.left + (ninesOf(p) / xMax) * plotWidth
    const slaY = limitSlaMs !== undefined ? round(y(limitSlaMs)) : undefined
    const slaLabel = limitSlaMs !== undefined ? `SLA ${ms(limitSlaMs)}` : ''
    const badgeWidth = Math.max(66, Math.round(slaLabel.length * 6.4 + 14))
    const hoveredPoint = activeHoveredCurveIdx !== null ? curve[activeHoveredCurveIdx] : undefined

    const handleCurvePointerMove = (event: PointerEvent<HTMLButtonElement>) => {
      if (curve.length === 0) return
      const { relX } = hitPlotPosition(event, plotWidth, plotHeight)
      const svgX = MARGIN.left + relX
      let bestIdx = 0
      let bestDist = Infinity
      for (let i = 0; i < curve.length; i += 1) {
        const dist = Math.abs(x(curve[i].p) - svgX)
        if (dist < bestDist) {
          bestDist = dist
          bestIdx = i
        }
      }
      setHoveredCurveIdx({ key, idx: bestIdx })
    }

    description = `${TITLE}: percentile curve from P${curve[0]?.p} to P${curve[curve.length - 1]?.p}. ${markText}${limitText}.`
    exportRows = curve
    exportColumns = CURVE_COLUMNS as ChartExportColumn<never>[]
    chart = <div className="rr-latency-stage">
      <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
        <path className="rr-latency-curve" d={linePath(curve.map(point => [x(point.p), point.ms > 0 ? y(point.ms) : null]))} fill="none" strokeWidth="2" />
        {curve.map(point => point.ms > 0 && <circle key={point.p} className="rr-latency-curve-point" data-percentile={point.p} cx={round(x(point.p))} cy={round(y(point.ms))} r="3">
          <title>{`P${point.p}: ${ms(point.ms)}`}</title>
        </circle>)}
        {slaY !== undefined && (
          <g className="rr-latency-limit">
            <line className="rr-latency-sla-halo" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={slaY} y2={slaY} fill="none" strokeWidth={5} />
            <line className="rr-chart-limit rr-latency-sla-line" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={slaY} y2={slaY} strokeWidth={2.5} strokeDasharray="6 3" />
            <SlaBadge x={MARGIN.left + plotWidth - badgeWidth - 4} y={Math.max(MARGIN.top, Math.min(base - 17, round(slaY - 8)))} label={slaLabel} />
          </g>
        )}
        {hoveredPoint && (
          <>
            <line className="rr-latency-guide" x1={round(x(hoveredPoint.p))} x2={round(x(hoveredPoint.p))} y1={MARGIN.top} y2={base} />
            {hoveredPoint.ms > 0 && <circle className="rr-latency-curve-hover" cx={round(x(hoveredPoint.p))} cy={round(y(hoveredPoint.ms))} r="5.5" />}
          </>
        )}
        {[50, 90, 99, 99.9].filter(p => ninesOf(p) <= xMax).map(p => <text key={p} className="rr-chart-tick" x={round(x(p))} y={HEIGHT - 6} textAnchor="middle">P{p}</text>)}
        <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(hi)}</text>
        <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(lo)}</text>
      </svg>
      <button
        type="button"
        className="rr-latency-hit"
        data-testid="latency-curve-hit"
        style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight }}
        aria-label="Inspect percentile curve values under the pointer; press Enter or Space to switch to table view"
        onPointerMove={handleCurvePointerMove}
        onPointerLeave={() => setHoveredCurveIdx(null)}
        onMouseLeave={() => setHoveredCurveIdx(null)}
        onClick={event => {
          if (event.detail === 0) setAsTable(true)
        }}
      />
      {hoveredPoint && (
        <div
          className="rr-latency-tooltip"
          data-testid="latency-curve-tooltip"
          role="tooltip"
          style={tooltipPlacement(x(hoveredPoint.p), hoveredPoint.ms > 0 ? y(hoveredPoint.ms) : MARGIN.top + plotHeight / 2, width)}
        >
          <div className="rr-latency-tooltip-row">
            <strong>P{hoveredPoint.p}</strong>
            <span>{ms(hoveredPoint.ms)}</span>
          </div>
          {hoveredPoint.p < 100 && (
            <div className="rr-latency-tooltip-row">
              <span className="rr-latency-tooltip-meta">Tail share</span>
              <span>Top {(100 - hoveredPoint.p).toFixed(hoveredPoint.p >= 99 ? 2 : 1)}%</span>
            </div>
          )}
          {limitSlaMs !== undefined && (
            <div className="rr-latency-tooltip-row">
              <span className="rr-latency-tooltip-meta">SLA ({ms(limitSlaMs)})</span>
              <span className={hoveredPoint.ms > limitSlaMs ? 'rr-latency-tooltip-sla' : ''}>
                {hoveredPoint.ms > limitSlaMs ? 'Exceeds SLA' : 'Within SLA'}
              </span>
            </div>
          )}
        </div>
      )}
    </div>
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE}: percentile curve</caption>
      <thead><tr><th scope="col">Percentile</th><th scope="col">Response time</th></tr></thead>
      <tbody>{curve.map(point => <tr key={point.p}><th scope="row">P{point.p}</th><td>{ms(point.ms)}</td></tr>)}</tbody>
    </table>
  } else if (view === 'heatmap' && data.heatmap) {
    const heatmap = data.heatmap
    const edges = heatmap.latency_edges_ms
    const times = heatmap.time_edges.map(at => Date.parse(at))
    const t0 = times[0]
    const t1 = times[times.length - 1]
    const origin = typeof runStartMs === 'number' && Number.isFinite(runStartMs) ? runStartMs : t0
    const x = (t: number) => MARGIN.left + (t1 > t0 ? (t - t0) / (t1 - t0) : 0) * plotWidth
    const y = logScale(edges[0], edges[edges.length - 1], base, MARGIN.top)
    const max = Math.max(0, ...cells.map(cell => cell.count))
    const legend = heatLegend(max)
    const p95Points = columns.flatMap((column: HeatmapColumnSummary) => {
      if (column.p95Ms === undefined) return []
      const midX = x((Date.parse(column.timeStart) + Date.parse(column.timeEnd)) / 2)
      return [{ column: column.column, x: midX, y: y(column.p95Ms), p95Ms: column.p95Ms }]
    })
    const p95Line = linePath(columns.map((column: HeatmapColumnSummary) => [x((Date.parse(column.timeStart) + Date.parse(column.timeEnd)) / 2), column.p95Ms === undefined ? null : y(column.p95Ms)]))
    const placement = limitSlaMs !== undefined ? limitPlacement(limitSlaMs, edges[0], edges[edges.length - 1]) : undefined
    const slaY = limitSlaMs !== undefined && placement === 'in' ? round(y(limitSlaMs)) : undefined
    const slaLabel = limitSlaMs !== undefined ? `SLA ${ms(limitSlaMs)}` : ''
    const badgeWidth = Math.max(66, Math.round(slaLabel.length * 6.4 + 14))

    const validSeriesKeys = new Set([
      ...legend.map(step => `colour:${step.colour}`),
      'p95',
      ...(limitSlaMs !== undefined ? ['sla'] : []),
    ])
    const activeHeatItems = (selectedHeatSeries?.key === key ? selectedHeatSeries.items : []).filter(item => validSeriesKeys.has(item))
    const selectedHeatSet = new Set(activeHeatItems)
    const hasHeatSelection = selectedHeatSet.size > 0
    const isP95Highlighted = hasHeatSelection && selectedHeatSet.has('p95')
    const isP95Dimmed = hasHeatSelection && !isP95Highlighted
    const isSlaHighlighted = hasHeatSelection && selectedHeatSet.has('sla')
    const isSlaDimmed = hasHeatSelection && !isSlaHighlighted

    const toggleHeatSeries = (seriesKey: string) => {
      setSelectedHeatSeries(prev => {
        const baseItems = (prev?.key === key ? prev.items : []).filter(item => validSeriesKeys.has(item))
        const nextItems = baseItems.includes(seriesKey)
          ? baseItems.filter(item => item !== seriesKey)
          : [...baseItems, seriesKey]
        return nextItems.length > 0 ? { key, items: nextItems } : null
      })
      setHoveredHeat(null)
    }

    const heatTargetAt = (relX: number, relY: number): HoveredHeatTarget | null => {
      const colCount = heatmap.counts.length
      const rowCount = Math.max(0, edges.length - 1)
      if (colCount === 0 || rowCount === 0) return null
      if (relX < 0 || relX > plotWidth || relY < 0 || relY > plotHeight) return null

      const ratioX = Math.max(0, Math.min(1, relX / plotWidth))
      const targetTime = t0 + ratioX * (t1 - t0)
      let colIdx = 0
      if (t1 > t0) {
        colIdx = colCount - 1
        for (let c = 0; c < colCount; c += 1) {
          if (targetTime <= times[c + 1] || c === colCount - 1) {
            colIdx = c
            break
          }
        }
      } else {
        colIdx = Math.min(colCount - 1, Math.floor(ratioX * colCount))
      }

      const ratioY = Math.max(0, Math.min(1, 1 - relY / plotHeight))
      const msVal = edges[0] > 0 && edges[rowCount] > edges[0]
        ? edges[0] * (edges[rowCount] / edges[0]) ** ratioY
        : edges[0] + ratioY * (edges[rowCount] - edges[0])
      const rowIdx = Math.min(rowCount - 1, Math.max(0, binIndexOf(edges, msVal)))

      const svgX = MARGIN.left + relX
      const svgY = MARGIN.top + relY

      let nearP95Col: number | null = null
      if ((!hasHeatSelection || isP95Highlighted) && p95Points.length > 0) {
        let minDist = Infinity
        if (p95Points.length === 1) {
          minDist = Math.hypot(svgX - p95Points[0].x, svgY - p95Points[0].y)
        } else {
          for (let i = 0; i < p95Points.length - 1; i += 1) {
            const d = pointToSegmentDistance(
              svgX,
              svgY,
              p95Points[i].x,
              p95Points[i].y,
              p95Points[i + 1].x,
              p95Points[i + 1].y,
            )
            if (d < minDist) minDist = d
          }
        }
        if (minDist <= 6) {
          let bestCol = p95Points[0].column
          let bestXDist = Infinity
          for (const pt of p95Points) {
            const xDist = Math.abs(svgX - pt.x)
            if (xDist < bestXDist) {
              bestXDist = xDist
              bestCol = pt.column
            }
          }
          nearP95Col = bestCol
        }
      }

      const nearSla = slaY !== undefined && (!hasHeatSelection || isSlaHighlighted) && Math.abs(svgY - slaY) <= 5
      const cellCount = Math.max(0, heatmap.counts[colIdx]?.[rowIdx] ?? 0)
      const cellLevel = heatLevel(cellCount, max)
      const cellColour = cellLevel >= 0 ? HEAT_COLOURS[cellLevel] : null
      const overActiveCell = cellCount > 0 && cellColour !== null && (!hasHeatSelection || selectedHeatSet.has(`colour:${cellColour}`))

      if (hasHeatSelection) {
        if (isP95Highlighted && nearP95Col !== null) return { key, kind: 'p95', column: nearP95Col }
        if (isSlaHighlighted && nearSla) return { key, kind: 'sla', column: colIdx }
        if (overActiveCell) return { key, kind: 'cell', column: colIdx, row: rowIdx }
        return null
      }

      if (overActiveCell) return { key, kind: 'cell', column: colIdx, row: rowIdx }
      if (nearP95Col !== null) return { key, kind: 'p95', column: nearP95Col }
      if (nearSla) return { key, kind: 'sla', column: colIdx }
      return null
    }

    const handleHeatPointerMove = (event: PointerEvent<HTMLButtonElement>) => {
      const { relX, relY } = hitPlotPosition(event, plotWidth, plotHeight)
      setHoveredHeat(heatTargetAt(relX, relY))
    }

    const handleHeatClick = (event: MouseEvent<HTMLButtonElement>) => {
      if (event.detail === 0) {
        setAsTable(true)
        return
      }
      const { relX, relY } = hitPlotPosition(event, plotWidth, plotHeight)
      const hit = heatTargetAt(relX, relY)
      if (!hit) {
        setPinnedHeatCol(null)
        return
      }
      setPinnedHeatCol(prev => (prev && prev.key === key && prev.column === hit.column ? null : { key, column: hit.column }))
    }

    const hoveredColSummary = activeHoveredHeat ? columns[activeHoveredHeat.column] : undefined
    const hoveredCellTarget = activeHoveredHeat?.kind === 'cell' ? activeHoveredHeat : null
    const hoveredCount = hoveredCellTarget ? Math.max(0, heatmap.counts[hoveredCellTarget.column]?.[hoveredCellTarget.row] ?? 0) : 0
    const hoveredRowLo = hoveredCellTarget ? edges[hoveredCellTarget.row] : undefined
    const hoveredRowHi = hoveredCellTarget ? edges[hoveredCellTarget.row + 1] : undefined
    const hoveredSharePct = hoveredColSummary && hoveredColSummary.count > 0 ? (hoveredCount / hoveredColSummary.count) * 100 : 0

    const pinnedSummary = activePinnedHeatCol !== null ? columns[activePinnedHeatCol] : undefined
    if (pinnedSummary && activePinnedHeatCol !== null) {
      const pStart = times[activePinnedHeatCol]
      const pEnd = times[activePinnedHeatCol + 1]
      const windowFromMs = Math.max(0, Math.round(pStart - origin))
      const windowToMs = Math.max(windowFromMs + 1, Math.round(pEnd - origin))
      const rangeText = `${formatElapsed(pStart - origin)}–${formatElapsed(pEnd - origin)}`
      selectionFooter = (
        <div className="rr-latency-selection-bar" data-testid="latency-heatmap-selection">
          <span>
            Time slice <strong>{rangeText}</strong> · {pinnedSummary.count.toLocaleString()} sample{pinnedSummary.count === 1 ? '' : 's'}
            {pinnedSummary.p50Ms !== undefined ? ` · P50 ${ms(pinnedSummary.p50Ms)}` : ''}
            {pinnedSummary.p95Ms !== undefined ? ` · P95 ${ms(pinnedSummary.p95Ms)}` : ''}
          </span>
          <div className="rr-latency-selection-actions">
            {onSelectTimeWindow && Number.isFinite(pStart) && Number.isFinite(pEnd) && pEnd > pStart && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => onSelectTimeWindow({ from: windowFromMs, to: windowToMs })}
              >
                {`Filter report to ${rangeText}`}
              </button>
            )}
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setPinnedHeatCol(null)}>Clear selection</button>
          </div>
        </div>
      )
    }

    description = `${TITLE} over time: ${sampleText} in ${heatmap.counts.length} time columns and ${edges.length - 1} log-spaced latency rows; colour is the sample count, up to ${max.toLocaleString()} in one cell. The line is the P95 of each column${limitText}.`
    exportRows = cells
    exportColumns = HEATMAP_COLUMNS as ChartExportColumn<never>[]
    chart = <>
      <div className="rr-latency-stage">
        <svg width={width} height={HEIGHT} role="img" aria-label={description} className="rr-chart-svg">
          {cells.map(cell => {
            const level = heatLevel(cell.count, max)
            if (level < 0) return null
            const colour = HEAT_COLOURS[level]
            const cellSelected = hasHeatSelection && selectedHeatSet.has(`colour:${colour}`)
            const cellDimmed = hasHeatSelection && !cellSelected
            const cellClasses = ['rr-latency-heat-cell']
            if (cellSelected) cellClasses.push('rr-latency-heat-cell--highlighted')
            if (cellDimmed) cellClasses.push('rr-latency-heat-cell--dimmed')
            const left = x(times[cell.column])
            const top = y(cell.upperMs)
            return <rect key={`${cell.column}:${cell.row}`} className={cellClasses.join(' ')} data-count={cell.count}
              data-highlighted={cellSelected ? 'true' : undefined} data-dimmed={cellDimmed ? 'true' : undefined} fill={colour}
              x={round(left)} y={round(top)} width={Math.max(1, round(x(times[cell.column + 1]) - left))} height={Math.max(1, round(y(cell.lowerMs) - top))}>
              <title>{`${formatElapsed(times[cell.column] - origin)}–${formatElapsed(times[cell.column + 1] - origin)} · ${ms(cell.lowerMs)}–${ms(cell.upperMs)}: ${cell.count.toLocaleString()} samples`}</title>
            </rect>
          })}
          {activePinnedHeatCol !== null && (
            <rect
              className="rr-latency-heat-col-pin"
              x={round(x(times[activePinnedHeatCol]))}
              y={MARGIN.top}
              width={Math.max(2, round(x(times[activePinnedHeatCol + 1]) - x(times[activePinnedHeatCol])))}
              height={plotHeight}
            />
          )}
          <g
            className={[
              'rr-latency-p95-layer',
              isP95Highlighted ? 'rr-latency-p95-layer--highlighted' : '',
              isP95Dimmed ? 'rr-latency-p95-layer--dimmed' : '',
            ].filter(Boolean).join(' ')}
            data-series="p95"
            data-highlighted={isP95Highlighted ? 'true' : undefined}
            data-dimmed={isP95Dimmed ? 'true' : undefined}
          >
            <path className="rr-latency-p95-halo" d={p95Line} fill="none" strokeWidth={4} />
            <path className="rr-latency-p95" d={p95Line} fill="none" strokeWidth={1.75} />
            {isP95Highlighted && p95Points.map(pt => (
              <circle key={pt.column} className="rr-latency-p95-point" cx={round(pt.x)} cy={round(pt.y)} r="3" />
            ))}
          </g>
          {limitSlaMs !== undefined && (placement === 'in' && slaY !== undefined
            ? <g
              className={[
                'rr-latency-limit',
                isSlaHighlighted ? 'rr-latency-limit--highlighted' : '',
                isSlaDimmed ? 'rr-latency-limit--dimmed' : '',
              ].filter(Boolean).join(' ')}
              data-highlighted={isSlaHighlighted ? 'true' : undefined}
              data-dimmed={isSlaDimmed ? 'true' : undefined}
            >
              <line className="rr-latency-sla-halo" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={slaY} y2={slaY} fill="none" strokeWidth={5} />
              <line className="rr-chart-limit rr-latency-sla-line" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={slaY} y2={slaY} strokeWidth={2.5} strokeDasharray="6 3" />
              <SlaBadge x={MARGIN.left + plotWidth - badgeWidth - 4} y={Math.max(MARGIN.top, Math.min(base - 17, round(slaY - 8)))} label={slaLabel} />
            </g>
            : <text
              className={[
                'rr-chart-tick',
                'rr-latency-limit',
                isSlaHighlighted ? 'rr-latency-limit--highlighted' : '',
                isSlaDimmed ? 'rr-latency-limit--dimmed' : '',
              ].filter(Boolean).join(' ')}
              data-off-scale={placement}
              data-highlighted={isSlaHighlighted ? 'true' : undefined}
              data-dimmed={isSlaDimmed ? 'true' : undefined}
              x={MARGIN.left + plotWidth}
              textAnchor="end"
              y={placement === 'above' ? MARGIN.top - 2 : base - 4}
            >
              {placement === 'above' ? `Limit ${ms(limitSlaMs)} ↑` : `Limit ${ms(limitSlaMs)} ↓`}
            </text>)}
          {hoveredCellTarget && hoveredRowLo !== undefined && hoveredRowHi !== undefined && (
            <>
              <rect
                className="rr-latency-heat-focus-outer"
                x={round(x(times[hoveredCellTarget.column]))}
                y={round(y(hoveredRowHi))}
                width={Math.max(2, round(x(times[hoveredCellTarget.column + 1]) - x(times[hoveredCellTarget.column])))}
                height={Math.max(2, round(y(hoveredRowLo) - y(hoveredRowHi)))}
              />
              <rect
                className="rr-latency-heat-focus"
                x={round(x(times[hoveredCellTarget.column]))}
                y={round(y(hoveredRowHi))}
                width={Math.max(2, round(x(times[hoveredCellTarget.column + 1]) - x(times[hoveredCellTarget.column])))}
                height={Math.max(2, round(y(hoveredRowLo) - y(hoveredRowHi)))}
              />
            </>
          )}
          {activeHoveredHeat?.kind === 'p95' && hoveredColSummary?.p95Ms !== undefined && (
            <circle
              className="rr-latency-curve-hover"
              cx={round((x(times[activeHoveredHeat.column]) + x(times[activeHoveredHeat.column + 1])) / 2)}
              cy={round(y(hoveredColSummary.p95Ms))}
              r="5"
            />
          )}
          {activeHoveredHeat?.kind === 'sla' && slaY !== undefined && (
            <circle
              className="rr-latency-curve-hover"
              cx={round((x(times[activeHoveredHeat.column]) + x(times[activeHoveredHeat.column + 1])) / 2)}
              cy={slaY}
              r="4.5"
            />
          )}
          <line className="rr-chart-axis" x1={MARGIN.left} x2={MARGIN.left + plotWidth} y1={base} y2={base} />
          <text className="rr-chart-tick" x={MARGIN.left - 4} y={MARGIN.top + 8} textAnchor="end">{ms(edges[edges.length - 1])}</text>
          <text className="rr-chart-tick" x={MARGIN.left - 4} y={base} textAnchor="end">{ms(edges[0])}</text>
          <text className="rr-chart-tick" x={MARGIN.left} y={HEIGHT - 6}>{formatElapsed(t0 - origin)}</text>
          <text className="rr-chart-tick" x={MARGIN.left + plotWidth} y={HEIGHT - 6} textAnchor="end">{formatElapsed(t1 - origin)}</text>
        </svg>
        <button
          type="button"
          className="rr-latency-hit"
          data-testid="latency-heatmap-hit"
          style={{ left: MARGIN.left, top: MARGIN.top, width: plotWidth, height: plotHeight, cursor: activeHoveredHeat ? 'pointer' : 'default' }}
          aria-label="Inspect heatmap slices or click a datapoint to pin and filter by time window; press Enter or Space to switch to table view"
          onPointerMove={handleHeatPointerMove}
          onPointerLeave={() => setHoveredHeat(null)}
          onMouseLeave={() => setHoveredHeat(null)}
          onClick={handleHeatClick}
        />
        {activeHoveredHeat && hoveredColSummary && (() => {
          const colCenterX = (x(times[activeHoveredHeat.column]) + x(times[activeHoveredHeat.column + 1])) / 2
          const sliceLabel = `${formatElapsed(times[activeHoveredHeat.column] - origin)}–${formatElapsed(times[activeHoveredHeat.column + 1] - origin)}`
          if (activeHoveredHeat.kind === 'cell' && hoveredRowLo !== undefined && hoveredRowHi !== undefined) {
            return (
              <div
                className="rr-latency-tooltip"
                data-testid="latency-heatmap-tooltip"
                role="tooltip"
                style={tooltipPlacement(colCenterX, y(hoveredRowHi), width)}
              >
                <div className="rr-latency-tooltip-row">
                  <strong>{sliceLabel}</strong>
                  <span>{ms(hoveredRowLo)}–{ms(hoveredRowHi)}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Cell count</span>
                  <span>{hoveredCount.toLocaleString()} ({hoveredSharePct.toFixed(1)}%)</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice total</span>
                  <span>{hoveredColSummary.count.toLocaleString()}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice P50 / P95</span>
                  <span>{ms(hoveredColSummary.p50Ms)} / {ms(hoveredColSummary.p95Ms)}</span>
                </div>
                {limitSlaMs !== undefined && hoveredColSummary.p95Ms !== undefined && (
                  <div className="rr-latency-tooltip-row">
                    <span className="rr-latency-tooltip-meta">SLA ({ms(limitSlaMs)})</span>
                    <span className={hoveredColSummary.p95Ms > limitSlaMs ? 'rr-latency-tooltip-sla' : ''}>
                      {hoveredColSummary.p95Ms > limitSlaMs ? 'Above SLA' : 'Within SLA'}
                    </span>
                  </div>
                )}
              </div>
            )
          }
          if (activeHoveredHeat.kind === 'p95' && hoveredColSummary.p95Ms !== undefined) {
            return (
              <div
                className="rr-latency-tooltip"
                data-testid="latency-heatmap-tooltip"
                role="tooltip"
                style={tooltipPlacement(colCenterX, y(hoveredColSummary.p95Ms), width)}
              >
                <div className="rr-latency-tooltip-row">
                  <strong>{sliceLabel}</strong>
                  <span>P95 {ms(hoveredColSummary.p95Ms)}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice P50</span>
                  <span>{ms(hoveredColSummary.p50Ms)}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice count</span>
                  <span>{hoveredColSummary.count.toLocaleString()}</span>
                </div>
                {limitSlaMs !== undefined && (
                  <div className="rr-latency-tooltip-row">
                    <span className="rr-latency-tooltip-meta">SLA ({ms(limitSlaMs)})</span>
                    <span className={hoveredColSummary.p95Ms > limitSlaMs ? 'rr-latency-tooltip-sla' : ''}>
                      {hoveredColSummary.p95Ms > limitSlaMs ? 'Above SLA' : 'Within SLA'}
                    </span>
                  </div>
                )}
              </div>
            )
          }
          if (activeHoveredHeat.kind === 'sla' && slaY !== undefined && limitSlaMs !== undefined) {
            return (
              <div
                className="rr-latency-tooltip"
                data-testid="latency-heatmap-tooltip"
                role="tooltip"
                style={tooltipPlacement(colCenterX, slaY, width)}
              >
                <div className="rr-latency-tooltip-row">
                  <strong>{sliceLabel}</strong>
                  <span className="rr-latency-tooltip-sla">SLA {ms(limitSlaMs)}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice P95</span>
                  <span>{ms(hoveredColSummary.p95Ms)}</span>
                </div>
                <div className="rr-latency-tooltip-row">
                  <span className="rr-latency-tooltip-meta">Slice count</span>
                  <span>{hoveredColSummary.count.toLocaleString()}</span>
                </div>
                {hoveredColSummary.p95Ms !== undefined && (
                  <div className="rr-latency-tooltip-row">
                    <span className="rr-latency-tooltip-meta">Status</span>
                    <span className={hoveredColSummary.p95Ms > limitSlaMs ? 'rr-latency-tooltip-sla' : ''}>
                      {hoveredColSummary.p95Ms > limitSlaMs ? 'Above SLA' : 'Within SLA'}
                    </span>
                  </div>
                )}
              </div>
            )
          }
          return null
        })()}
      </div>
      <ul className="rr-chart-legend rr-heat-legend" aria-label="Samples per cell">
        {legend.map(step => {
          const seriesKey = `colour:${step.colour}`
          const pressed = selectedHeatSet.has(seriesKey)
          return (
            <li key={step.colour}>
              <button
                type="button"
                className={`rr-heat-legend-btn${hasHeatSelection && !pressed ? ' is-dimmed' : ''}`}
                aria-pressed={pressed}
                data-heat-series={seriesKey}
                onClick={() => toggleHeatSeries(seriesKey)}
              >
                <span className="rr-chart-swatch" style={{ background: step.colour }} aria-hidden="true" />
                {step.from.toLocaleString()}+
              </button>
            </li>
          )
        })}
        <li>
          <button
            type="button"
            className={`rr-heat-legend-btn${isP95Dimmed ? ' is-dimmed' : ''}`}
            aria-pressed={isP95Highlighted}
            data-heat-series="p95"
            onClick={() => toggleHeatSeries('p95')}
          >
            <span className="rr-latency-p95-swatch" aria-hidden="true" />
            P95 of each column
          </button>
        </li>
        {limitSlaMs !== undefined && (
          <li>
            <button
              type="button"
              className={`rr-heat-legend-btn${isSlaDimmed ? ' is-dimmed' : ''}`}
              aria-pressed={isSlaHighlighted}
              data-heat-series="sla"
              onClick={() => toggleHeatSeries('sla')}
            >
              <span className="rr-latency-limit-swatch" aria-hidden="true" />
              SLA limit {ms(limitSlaMs)}
            </button>
          </li>
        )}
        {limitSlaMs === undefined && showMixedSlaNote && (
          <li className="rr-chart-muted" data-testid="latency-mixed-sla-note">
            SLAs vary by transaction — filter to one to view its limit
          </li>
        )}
        {hasHeatSelection && (
          <li>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => { setSelectedHeatSeries(null); setHoveredHeat(null) }}
            >
              Clear
            </button>
          </li>
        )}
      </ul>
    </>
    table = <table className="tx-table" data-table-pagination="off">
      <caption className="sr-only">{TITLE} over time, one row per time column (the CSV has every cell)</caption>
      <thead><tr><th scope="col">From</th><th scope="col">To</th><th scope="col">Samples</th><th scope="col">P95</th></tr></thead>
      <tbody>{columns.map(column => <tr key={column.column}>
        <th scope="row">{formatElapsed(Date.parse(column.timeStart) - origin)}</th><td>{formatElapsed(Date.parse(column.timeEnd) - origin)}</td>
        <td>{column.count.toLocaleString()}</td><td>{ms(column.p95Ms)}</td>
      </tr>)}</tbody>
    </table>
  }

  const togglePercentilePill = (p: number, value: number) => {
    if (!data?.histogram) return
    const bin = binIndexOf(data.histogram.edges_ms, value)
    if (bin < 0) return
    if (activeSelectedPercentile === p && activeSelectedRange && activeSelectedRange[0] === bin && activeSelectedRange[1] === bin) {
      setSelectedPercentile(null)
      setSelectedBins(null)
      return
    }
    setSelectedPercentile({ key, p })
    setSelectedBins({ key, range: [bin, bin] })
  }

  const toggleOverSlaPill = () => {
    if (!activeHistogramSummary || activeHistogramSummary.bins.length === 0 || activeHistogramSummary.overSlaCount <= 0) return
    const firstBreach = activeFirstBreach
    if (firstBreach < 0) return
    const lastBin = activeHistogramSummary.bins.length - 1
    if (isOverSlaSelected) {
      setSelectedBins(null)
      setSelectedPercentile(null)
      return
    }
    setSelectedPercentile(null)
    setSelectedBins({ key, range: [firstBreach, lastBin] })
  }

  return (
    <ExportableChart definitionId={`latency-${view}`} title={view === 'heatmap' ? `${TITLE} over time` : TITLE} description={description}
      rows={exportRows as never[]} columns={exportColumns} allowSVG={!asTable}>
      <div className="rr-chart-toolbar">
        {views.length > 1 && <div className="rr-chart-switch" role="group" aria-label="Latency view">
          {views.map(item => <button key={item} type="button" className="btn btn-ghost btn-sm" aria-pressed={item === view} onClick={() => { clearHistogramDrag(); setChosen(item) }}>{VIEW_LABELS[item]}</button>)}
        </div>}
        {view === 'histogram' && !asTable && (
          <>
            <button type="button" className="btn btn-ghost btn-sm" aria-pressed={showCumulative} onClick={() => setShowCumulative(value => !value)}>
              Cumulative %
            </button>
            {histogramSigma && (
              <button type="button" className="btn btn-ghost btn-sm" aria-pressed={showSigmaBands} onClick={() => setShowSigmaBands(value => !value)}>
                Sigma bands
              </button>
            )}
          </>
        )}
        <ChartTableToggle asTable={asTable} onToggle={() => { clearHistogramDrag(); setAsTable(value => !value) }} />
      </div>
      <div className="rr-chart-muted rr-latency-summary">
        <span>{sampleText}</span>
        {isHistogramChart && histogramMarks.map(mark => {
          const bin = data.histogram ? binIndexOf(data.histogram.edges_ms, mark.value) : -1
          const pressed = bin >= 0 && activeSelectedPercentile === mark.p && activeSelectedRange?.[0] === bin && activeSelectedRange?.[1] === bin
          return (
            <button
              key={mark.p}
              type="button"
              className="rr-latency-stat-pill"
              aria-pressed={pressed}
              onMouseEnter={() => setHoveredPercentile({ key, p: mark.p })}
              onMouseLeave={() => setHoveredPercentile(null)}
              onClick={() => togglePercentilePill(mark.p, mark.value)}
            >
              P{mark.p} {ms(mark.value)}
            </button>
          )
        })}
        {!isHistogramChart && markText && <span>· {markText}</span>}
        {isHistogramChart && hasLimit && activeHistogramSummary && (
          <button
            type="button"
            className={`rr-latency-stat-pill${activeHistogramSummary.overSlaCount > 0 ? ' rr-latency-stat-pill--breach' : ''}`}
            aria-pressed={isOverSlaSelected}
            disabled={activeFirstBreach < 0 || activeHistogramSummary.overSlaCount <= 0}
            onClick={toggleOverSlaPill}
          >
            Over SLA {activeHistogramSummary.overSlaCount.toLocaleString()} ({activeHistogramSummary.overSlaPct.toFixed(1)}%)
          </button>
        )}
        {!isHistogramChart && viewHasLimit && <span>· Limit {ms(viewSlaMs)}</span>}
      </div>
      {asTable ? <div className="table-viewport-wrap">{table}</div> : <div ref={wrapRef}>{chart}</div>}
      {!asTable && selectionFooter}
      {view !== 'heatmap' && !asTable && (view === 'histogram' || viewHasLimit || showMixedSlaNote) && <ul className="rr-chart-legend" aria-label="Marks">
        {view === 'histogram' && <li><span className="rr-latency-mark-swatch" aria-hidden="true" />P50, P95, P99</li>}
        {view === 'histogram' && showCumulative && <li><span className="rr-latency-cdf-swatch" aria-hidden="true" />Cumulative %</li>}
        {view === 'histogram' && showSigmaBands && histogramSigma && (
          <li>
            <span className="rr-latency-sigma-swatch" aria-hidden="true" />
            ±1σ / ±2σ bands (μ {ms(histogramSigma.meanMs)}, σ {ms(histogramSigma.stdDevMs)})
          </li>
        )}
        {viewHasLimit && <li><span className="rr-latency-limit-swatch" aria-hidden="true" />SLA limit {ms(viewSlaMs)}</li>}
        {showMixedSlaNote && (
          <li className="rr-chart-muted" data-testid="latency-mixed-sla-note">
            {view === 'histogram'
              ? 'SLAs vary by transaction — select one to view its limit'
              : 'SLAs vary by transaction — filter to one to view its limit'}
          </li>
        )}
      </ul>}
      {captions.map(caption => <p key={caption} className="rr-chart-muted rr-latency-caption">{caption}</p>)}
    </ExportableChart>
  )
}

