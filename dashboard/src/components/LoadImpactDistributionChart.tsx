import { useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'

import ExportableChart from './ExportableChart'
import type { ChartExportColumn } from './exportableChartUtils'
import { formatLoadImpactValue } from './loadImpactModel'
import type { LoadImpactCell, LoadImpactRow } from './loadImpactModel'
import {
  buildLoadImpactDistribution,
  buildMonotoneCubicPath,
  type DistributionBin,
  type DistributionRugPoint,
  type DistributionYAxisMode,
} from './loadImpactDistributionModel'
import type { LoadImpactPoint } from './loadImpactModel'
import SegmentedControl, { type SegmentedOption } from './ux/SegmentedControl'
import './LoadImpactDistributionChart.css'

export interface LoadImpactActiveBinSelection {
  index: number
  x0: number
  x1: number
  isLast: boolean
  points: LoadImpactPoint[]
}

export interface LoadImpactDistributionChartProps {
  cell: LoadImpactCell
  row: LoadImpactRow
  runId?: string
  activeBinIndex: number | null
  onActiveBinChange: (selection: LoadImpactActiveBinSelection | null) => void
}

interface DistributionPalette {
  barFill: string
  accent: string
  accentText: string
  comparison: string
  gaussian: string
  warning: string
  warningText: string
  textPrimary: string
  textSecondary: string
  textMuted: string
  border: string
  surface: string
}

interface DistributionExportRow {
  runId: string
  metricId: string
  metricLabel: string
  unit: string
  bucketId: string
  bucketLabel: string
  binIndex: number
  binMin: number
  binMax: number
  midpoint: number
  intervals: number
  sharePct: number
  density: number
  zScore: number | undefined
}

const VIEW_WIDTH = 760
const VIEW_HEIGHT = 248
const PLOT_LEFT = 64
const PLOT_RIGHT = 736
const PLOT_TOP = 24
const PLOT_BOTTOM = 196
const PLOT_WIDTH = PLOT_RIGHT - PLOT_LEFT
const PLOT_HEIGHT = PLOT_BOTTOM - PLOT_TOP
const RUG_TOP = 202
const RUG_BOTTOM = 214
const AXIS_Y = 230
const MAX_RUG_TICKS = 420

const Y_AXIS_OPTIONS: readonly SegmentedOption<DistributionYAxisMode>[] = [
  { value: 'intervals', label: 'Intervals' },
  { value: 'density', label: 'Density' },
]

function resolveDistributionPalette(): DistributionPalette {
  if (typeof document === 'undefined' || typeof window === 'undefined' || typeof window.getComputedStyle !== 'function') {
    return {
      barFill: '#895af4',
      accent: '#8b5cf6',
      accentText: '#a78bfa',
      comparison: '#17ac78',
      gaussian: '#c8800d',
      warning: '#f59e0b',
      warningText: '#fbbf24',
      textPrimary: '#f8fafc',
      textSecondary: '#94a3b8',
      textMuted: '#94a3b8',
      border: '#334155',
      surface: '#0b0c10',
    }
  }

  const style = window.getComputedStyle(document.documentElement)
  const readVar = (name: string, fallback: string) => style.getPropertyValue(name).trim() || fallback
  return {
    barFill: readVar('--chart-1', '#895af4'),
    accent: readVar('--accent', '#8b5cf6'),
    accentText: readVar('--accent-text', '#a78bfa'),
    comparison: readVar('--chart-2', '#17ac78'),
    gaussian: readVar('--chart-3', '#c8800d'),
    warning: readVar('--warning', '#f59e0b'),
    warningText: readVar('--warning-text', '#fbbf24'),
    textPrimary: readVar('--text-primary', '#f8fafc'),
    textSecondary: readVar('--text-secondary', '#94a3b8'),
    textMuted: readVar('--text-muted', '#94a3b8'),
    border: readVar('--border', '#334155'),
    surface: readVar('--bg-secondary', '#0b0c10'),
  }
}

function formatYAxisTick(value: number, mode: DistributionYAxisMode): string {
  if (!Number.isFinite(value)) return '0'
  if (value === 0) return '0'
  if (value >= 1e4) return value.toExponential(1)
  if (mode === 'intervals') {
    return value >= 10 ? String(Math.round(value)) : value.toFixed(1).replace(/\.0$/, '')
  }
  if (value >= 1) return value.toFixed(2).replace(/\.?0+$/, '')
  if (value >= 0.01) return value.toFixed(3).replace(/\.?0+$/, '')
  if (value >= 0.001) return value.toFixed(4).replace(/\.?0+$/, '')
  return value.toExponential(1)
}

function formatZScore(zScore?: number): string {
  if (zScore === undefined || !Number.isFinite(zScore)) return '—'
  const sign = zScore > 0 ? '+' : ''
  return `${sign}${zScore.toFixed(2)}σ`
}

function sampleRugPoints(rug: readonly DistributionRugPoint[]): readonly DistributionRugPoint[] {
  if (rug.length <= MAX_RUG_TICKS) return rug
  const selected = new Set<number>()
  let minIdx = 0
  let maxIdx = 0
  for (let i = 0; i < rug.length; i += 1) {
    if (rug[i].value < rug[minIdx].value) minIdx = i
    if (rug[i].value > rug[maxIdx].value) maxIdx = i
    if (rug[i].isOutlier) selected.add(i)
  }
  selected.add(minIdx)
  selected.add(maxIdx)
  const remainingBudget = Math.max(1, MAX_RUG_TICKS - selected.size)
  const stride = Math.max(1, Math.ceil(rug.length / remainingBudget))
  for (let i = 0; i < rug.length; i += stride) {
    selected.add(i)
  }
  return Array.from(selected)
    .sort((left, right) => left - right)
    .map(index => rug[index])
}

function interpolateCurveValueAtX(
  x: number,
  curve: ReturnType<typeof buildLoadImpactDistribution>['curve'],
  accessor: (point: ReturnType<typeof buildLoadImpactDistribution>['curve'][number]) => number | undefined,
): number | undefined {
  if (curve.length === 0) return undefined
  if (x <= curve[0].x) return accessor(curve[0])
  const last = curve[curve.length - 1]
  if (x >= last.x) return accessor(last)

  let low = 0
  let high = curve.length - 1
  while (high - low > 1) {
    const mid = (low + high) >> 1
    if (curve[mid].x <= x) low = mid
    else high = mid
  }
  const p0 = curve[low]
  const p1 = curve[high]
  const v0 = accessor(p0)
  const v1 = accessor(p1)
  if (v0 === undefined || v1 === undefined) return undefined
  const rawSpan = p1.x - p0.x
  if (Number.isFinite(rawSpan)) {
    if (rawSpan <= 1e-12) return v0
    const t = (x - p0.x) / rawSpan
    return v0 + (v1 - v0) * t
  }
  const halfSpan = p1.x / 2 - p0.x / 2
  if (halfSpan <= 1e-12) return v0
  const t = (x / 2 - p0.x / 2) / halfSpan
  return v0 + (v1 - v0) * t
}

export default function LoadImpactDistributionChart({
  cell,
  row,
  runId,
  activeBinIndex,
  onActiveBinChange,
}: LoadImpactDistributionChartProps) {
  const chartId = useId().replace(/:/g, '')
  const compareSelectId = useId()
  const tooltipId = useId()
  const [showKde, setShowKde] = useState(true)
  const [showGaussian, setShowGaussian] = useState(true)
  const [showSigmaBands, setShowSigmaBands] = useState(true)
  const [yAxisMode, setYAxisMode] = useState<DistributionYAxisMode>('intervals')
  const [compareBucketId, setCompareBucketId] = useState('')
  const [hoveredBinIndex, setHoveredBinIndex] = useState<number | null>(null)
  const [focusedBinIndex, setFocusedBinIndex] = useState<number | null>(null)
  const [themeTick, setThemeTick] = useState(0)
  const binButtonRefs = useRef<Array<HTMLButtonElement | null>>([])
  const stageRef = useRef<HTMLDivElement | null>(null)
  const [stageSize, setStageSize] = useState({ width: VIEW_WIDTH, height: VIEW_HEIGHT })
  const lastEmittedBinRef = useRef<{
    index: number
    count: number
    x0: number
    x1: number
    firstPoint: LoadImpactPoint | undefined
    lastPoint: LoadImpactPoint | undefined
  } | null>(null)

  useEffect(() => {
    if (typeof document === 'undefined' || typeof MutationObserver === 'undefined') return
    const observer = new MutationObserver(() => {
      setThemeTick(tick => tick + 1)
    })
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'class', 'style'],
    })
    return () => observer.disconnect()
  }, [])

  const primaryHasVariation = Boolean(
    cell.sampleCount >= 3
    && cell.min !== undefined
    && cell.max !== undefined
    && cell.max > cell.min,
  )

  const comparableCells = useMemo(
    () => (primaryHasVariation
      ? row.cells.filter(candidate => (
          candidate.bucket.id !== cell.bucket.id
          && candidate.sampleCount >= 3
          && candidate.min !== undefined
          && candidate.max !== undefined
          && candidate.max > candidate.min
        ))
      : []),
    [primaryHasVariation, row.cells, cell.bucket.id],
  )

  const effectiveCompareBucketId = useMemo(
    () => (comparableCells.some(candidate => candidate.bucket.id === compareBucketId) ? compareBucketId : ''),
    [comparableCells, compareBucketId],
  )

  const comparisonCell = useMemo(
    () => comparableCells.find(candidate => candidate.bucket.id === effectiveCompareBucketId) ?? null,
    [comparableCells, effectiveCompareBucketId],
  )

  useEffect(() => {
    setHoveredBinIndex(null)
    setFocusedBinIndex(null)
  }, [cell.metric.id, cell.bucket.id])

  useEffect(() => {
    if (compareBucketId && !effectiveCompareBucketId) {
      setCompareBucketId('')
    }
  }, [compareBucketId, effectiveCompareBucketId])

  useEffect(() => {
    setCompareBucketId('')
  }, [cell.metric.id])

  const model = useMemo(
    () => buildLoadImpactDistribution(cell, comparisonCell),
    [cell, comparisonCell],
  )

  const palette = useMemo(() => {
    void themeTick
    return resolveDistributionPalette()
  }, [themeTick])
  const unit = cell.metric.unit
  const stats = model.stats
  const hasStats = Boolean(stats)

  useEffect(() => {
    if (!hasStats) return
    const node = stageRef.current
    if (!node) return
    const measure = () => {
      const rect = node.getBoundingClientRect()
      if (rect.width > 0 && rect.height > 0) {
        setStageSize(prev => (prev.width === rect.width && prev.height === rect.height ? prev : { width: rect.width, height: rect.height }))
      }
    }
    measure()
    if (typeof ResizeObserver !== 'function') return
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => observer.disconnect()
  }, [hasStats])

  const validActiveBinIndex =
    model.status === 'distribution'
    && activeBinIndex !== null
    && activeBinIndex >= 0
    && activeBinIndex < model.bins.length
      ? activeBinIndex
      : null

  useEffect(() => {
    if (activeBinIndex === null) {
      lastEmittedBinRef.current = null
      return
    }
    if (validActiveBinIndex === null) {
      lastEmittedBinRef.current = null
      onActiveBinChange(null)
      return
    }
    const bin = model.bins[validActiveBinIndex]
    const firstPoint = bin.points[0]
    const lastPoint = bin.points[bin.points.length - 1]
    const prev = lastEmittedBinRef.current
    if (
      prev
      && prev.index === bin.index
      && prev.count === bin.points.length
      && prev.x0 === bin.x0
      && prev.x1 === bin.x1
      && prev.firstPoint === firstPoint
      && prev.lastPoint === lastPoint
    ) {
      return
    }
    lastEmittedBinRef.current = {
      index: bin.index,
      count: bin.points.length,
      x0: bin.x0,
      x1: bin.x1,
      firstPoint,
      lastPoint,
    }
    onActiveBinChange({
      index: bin.index,
      x0: bin.x0,
      x1: bin.x1,
      isLast: bin.index === model.bins.length - 1,
      points: bin.points,
    })
  }, [activeBinIndex, validActiveBinIndex, model.bins, onActiveBinChange])

  const inspectedBinIndex = useMemo(() => {
    const candidate = hoveredBinIndex ?? focusedBinIndex ?? validActiveBinIndex
    if (candidate === null || candidate < 0 || candidate >= model.bins.length) return null
    return candidate
  }, [hoveredBinIndex, focusedBinIndex, validActiveBinIndex, model.bins.length])

  const inspectedBin: DistributionBin | null =
    inspectedBinIndex !== null ? model.bins[inspectedBinIndex] ?? null : null

  useEffect(() => {
    if (inspectedBinIndex === null && validActiveBinIndex === null) return
    const handleKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      event.preventDefault()
      setHoveredBinIndex(null)
      setFocusedBinIndex(null)
      if (validActiveBinIndex !== null) {
        lastEmittedBinRef.current = null
        onActiveBinChange(null)
      }
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [inspectedBinIndex, validActiveBinIndex, onActiveBinChange])

  const rawDomainSpan = model.domainMax - model.domainMin
  const domainSpanFinite = Number.isFinite(rawDomainSpan)
  const domainSpan = Math.max(
    domainSpanFinite ? rawDomainSpan : model.domainMax / 2 - model.domainMin / 2,
    1e-9,
  )
  const xToPx = useCallback(
    (value: number) => {
      const ratio = domainSpanFinite
        ? (value - model.domainMin) / domainSpan
        : (value / 2 - model.domainMin / 2) / domainSpan
      return PLOT_LEFT + ratio * PLOT_WIDTH
    },
    [model.domainMin, domainSpan, domainSpanFinite],
  )

  const yMax = useMemo(() => {
    let peak = 0
    if (model.status === 'distribution') {
      for (const bin of model.bins) {
        const val = yAxisMode === 'intervals' ? bin.count : bin.density
        if (val > peak) peak = val
      }
      for (const point of model.curve) {
        if (showKde) {
          const kdeVal = yAxisMode === 'intervals' ? point.kdeCount : point.kdeDensity
          if (kdeVal > peak) peak = kdeVal
        }
        if (showGaussian) {
          const gaussVal = yAxisMode === 'intervals' ? point.gaussianCount : point.gaussianDensity
          if (gaussVal > peak) peak = gaussVal
        }
        if (comparisonCell && point.comparisonKdeCount !== undefined && point.comparisonKdeDensity !== undefined) {
          const compVal = yAxisMode === 'intervals' ? point.comparisonKdeCount : point.comparisonKdeDensity
          if (compVal > peak) peak = compVal
        }
      }
    } else if (model.bins.length > 0) {
      peak = yAxisMode === 'intervals' ? model.bins[0].count : model.bins[0].density
    }
    if (peak <= 0 || !Number.isFinite(peak)) return 1
    const padded = peak * 1.14
    return Number.isFinite(padded) ? padded : peak
  }, [model, yAxisMode, showKde, showGaussian, comparisonCell])

  const yToPx = useCallback(
    (value: number) => PLOT_BOTTOM - (Math.max(0, value) / yMax) * PLOT_HEIGHT,
    [yMax],
  )

  const kdePaths = useMemo(() => {
    if (model.status !== 'distribution' || !showKde) return { linePath: '', areaPath: '' }
    const pts = model.curve.map(point => ({
      x: xToPx(point.x),
      y: yToPx(yAxisMode === 'intervals' ? point.kdeCount : point.kdeDensity),
    }))
    return buildMonotoneCubicPath(pts, PLOT_BOTTOM)
  }, [model, showKde, yAxisMode, xToPx, yToPx])

  const gaussianPaths = useMemo(() => {
    if (model.status !== 'distribution' || !showGaussian) return { linePath: '', areaPath: '' }
    const pts = model.curve.map(point => ({
      x: xToPx(point.x),
      y: yToPx(yAxisMode === 'intervals' ? point.gaussianCount : point.gaussianDensity),
    }))
    return buildMonotoneCubicPath(pts)
  }, [model, showGaussian, yAxisMode, xToPx, yToPx])

  const comparisonPaths = useMemo(() => {
    if (model.status !== 'distribution' || !model.comparisonSummary?.hasCurve) return { linePath: '', areaPath: '' }
    const pts = model.curve
      .filter(point => point.comparisonKdeCount !== undefined && point.comparisonKdeDensity !== undefined)
      .map(point => ({
        x: xToPx(point.x),
        y: yToPx(yAxisMode === 'intervals' ? point.comparisonKdeCount! : point.comparisonKdeDensity!),
      }))
    return buildMonotoneCubicPath(pts, PLOT_BOTTOM)
  }, [model, yAxisMode, xToPx, yToPx])

  const visibleRugPoints = useMemo(() => sampleRugPoints(model.rug), [model.rug])

  const xTicks = useMemo(() => {
    const tickCount = 5
    return Array.from({ length: tickCount }, (_, index) => {
      const value = index === 0
        ? model.domainMin
        : index === tickCount - 1
          ? model.domainMax
          : domainSpanFinite
            ? model.domainMin + (domainSpan * index) / (tickCount - 1)
            : Math.min(
              model.domainMax,
              Math.max(model.domainMin, (model.domainMin / 2 + (domainSpan * index) / (tickCount - 1)) * 2),
            )
      return { value, x: xToPx(value) }
    })
  }, [model.domainMin, model.domainMax, domainSpan, domainSpanFinite, xToPx])

  const yTicks = useMemo(() => {
    return [0, 0.333, 0.667, 1].map(ratio => ({
      value: yMax * ratio,
      y: yToPx(yMax * ratio),
    }))
  }, [yMax, yToPx])

  const referenceMarkers = useMemo(() => {
    if (!stats || model.status !== 'distribution') return []
    const candidates = [
      { id: 'mean', label: 'μ', value: stats.mean, color: palette.accentText, dash: '3 2' },
      { id: 'median', label: 'P50', value: stats.median, color: palette.textSecondary, dash: '3 2' },
      { id: 'p95', label: 'P95', value: stats.p95, color: palette.warningText, dash: '3 2' },
    ]
    const placed: Array<{ id: string; label: string; value: number; x: number; labelX: number; color: string; dash?: string; showLabel: boolean }> = []
    for (const marker of candidates) {
      const x = xToPx(marker.value)
      let labelX = Math.max(PLOT_LEFT + 14, Math.min(PLOT_RIGHT - 14, x))
      let showLabel = true
      for (const prev of placed) {
        if (!prev.showLabel) continue
        const dist = Math.abs(labelX - prev.labelX)
        if (dist < 28) {
          if (marker.id === 'median' && Math.abs(x - prev.x) >= 6) {
            labelX = x >= prev.labelX ? prev.labelX + 30 : prev.labelX - 30
            if (labelX < PLOT_LEFT + 14 || labelX > PLOT_RIGHT - 14) showLabel = false
          } else {
            showLabel = false
          }
        }
      }
      placed.push({ ...marker, x, labelX, showLabel })
    }
    return placed
  }, [stats, model.status, palette.accentText, palette.textSecondary, palette.warningText, xToPx])

  const sigmaLabels = useMemo(() => {
    if (!showSigmaBands || !model.sigmaBands || !stats?.stdDev || stats.stdDev <= 0) return []
    const candidates = [
      { label: '-1σ', raw: stats.mean - stats.stdDev },
      { label: '+1σ', raw: stats.mean + stats.stdDev },
      { label: '-2σ', raw: stats.mean - 2 * stats.stdDev },
      { label: '+2σ', raw: stats.mean + 2 * stats.stdDev },
    ]
    const placed: Array<{ label: string; px: number }> = []
    for (const item of candidates) {
      if (!(item.raw > model.domainMin && item.raw < model.domainMax)) continue
      const px = xToPx(item.raw)
      if (px <= PLOT_LEFT + 14 || px >= PLOT_RIGHT - 14) continue
      if (placed.some(prev => Math.abs(prev.px - px) < 26)) continue
      placed.push({ label: item.label, px })
    }
    return placed
  }, [showSigmaBands, model.sigmaBands, model.domainMin, model.domainMax, stats, xToPx])

  const exportRows = useMemo<DistributionExportRow[]>(() => {
    const resolvedUnit = unit ?? (cell.metric.id === 'tps' ? '/s' : '')
    return model.bins.map(bin => ({
      runId: runId ?? '',
      metricId: cell.metric.id,
      metricLabel: cell.metric.label,
      unit: resolvedUnit,
      bucketId: cell.bucket.id,
      bucketLabel: cell.bucket.label,
      binIndex: bin.index + 1,
      binMin: bin.x0,
      binMax: bin.x1,
      midpoint: bin.midpoint,
      intervals: bin.count,
      sharePct: Number(bin.sharePct.toFixed(2)),
      density: bin.density,
      zScore: bin.zScore !== undefined ? Number(bin.zScore.toFixed(3)) : undefined,
    }))
  }, [model.bins, runId, cell.metric, cell.bucket, unit])

  const exportColumns = useMemo<ChartExportColumn<DistributionExportRow>[]>(() => [
    { key: 'run_id', label: 'Run ID (when associated)', value: rowItem => rowItem.runId || undefined },
    { key: 'metric', label: 'Metric identity', value: rowItem => rowItem.metricId },
    { key: 'name', label: 'Metric name', value: rowItem => rowItem.metricLabel },
    { key: 'unit', label: 'Unit', value: rowItem => rowItem.unit },
    { key: 'bucket', label: 'Load bucket', value: rowItem => rowItem.bucketId },
    { key: 'bin', label: 'Bin', value: rowItem => rowItem.binIndex },
    { key: 'bin_min', label: 'Bin minimum', value: rowItem => rowItem.binMin },
    { key: 'bin_max', label: 'Bin maximum', value: rowItem => rowItem.binMax },
    { key: 'midpoint', label: 'Bin midpoint', value: rowItem => rowItem.midpoint },
    { key: 'intervals', label: 'Telemetry intervals', value: rowItem => rowItem.intervals },
    { key: 'share_pct', label: 'Interval share (%)', value: rowItem => rowItem.sharePct },
    { key: 'density', label: 'Empirical density', value: rowItem => rowItem.density },
    { key: 'z_score', label: 'Midpoint Z-score', value: rowItem => rowItem.zScore },
  ], [])

  if (!stats) {
    return null
  }

  const accessibleSummary = model.status === 'distribution'
    ? `Telemetry interval distribution for ${cell.metric.label} at ${cell.bucket.label}. ${stats.count} intervals: mean ${formatLoadImpactValue(stats.mean, unit)}, standard deviation ${formatLoadImpactValue(stats.stdDev, unit)}, median ${formatLoadImpactValue(stats.median, unit)}, P95 ${formatLoadImpactValue(stats.p95, unit)}, range ${formatLoadImpactValue(stats.min, unit)} to ${formatLoadImpactValue(stats.max, unit)}. Shape: ${stats.shapeLabel}.`
    : model.status === 'constant'
      ? `Constant telemetry interval distribution for ${cell.metric.label} at ${cell.bucket.label}. All ${stats.count} intervals measured ${formatLoadImpactValue(stats.mean, unit)}.`
      : `Low-sample telemetry interval distribution for ${cell.metric.label} at ${cell.bucket.label} with ${stats.count} interval${stats.count === 1 ? '' : 's'}.`

  const handleBinKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const count = model.bins.length
    if (count === 0) return
    let nextIndex: number | null = null
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
      nextIndex = (index + 1) % count
    } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
      nextIndex = (index - 1 + count) % count
    } else if (event.key === 'Home') {
      nextIndex = 0
    } else if (event.key === 'End') {
      nextIndex = count - 1
    } else if (event.key === 'Escape' && (inspectedBinIndex !== null || validActiveBinIndex !== null)) {
      event.preventDefault()
      setHoveredBinIndex(null)
      setFocusedBinIndex(null)
      if (validActiveBinIndex !== null) {
        lastEmittedBinRef.current = null
        onActiveBinChange(null)
      }
      return
    }

    if (nextIndex !== null) {
      event.preventDefault()
      setFocusedBinIndex(nextIndex)
      binButtonRefs.current[nextIndex]?.focus()
    }
  }

  const inspectedCurveKde = inspectedBin && model.status === 'distribution' && showKde
    ? interpolateCurveValueAtX(
      inspectedBin.midpoint,
      model.curve,
      pt => (yAxisMode === 'intervals' ? pt.kdeCount : pt.kdeDensity),
    )
    : undefined
  const inspectedCurveGaussian = inspectedBin && model.status === 'distribution' && showGaussian
    ? interpolateCurveValueAtX(
      inspectedBin.midpoint,
      model.curve,
      pt => (yAxisMode === 'intervals' ? pt.gaussianCount : pt.gaussianDensity),
    )
    : undefined

  const shapeToneClass =
    stats.shapeLabel === 'Symmetric'
      ? 'is-symmetric'
      : stats.shapeLabel === 'Right-skewed' || stats.shapeLabel === 'Left-skewed'
        ? 'is-skewed'
        : 'is-muted'

  return (
    <div className="load-impact-dist" data-distribution-status={model.status}>
      <div className="load-impact-dist-stats" aria-label="Cell distribution summary statistics">
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">Mean (μ)</span>
          <strong className="load-impact-dist-stat-value">{formatLoadImpactValue(stats.mean, unit)}</strong>
          <small className="load-impact-dist-stat-sub">Telemetry interval mean</small>
        </div>
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">Std dev (σ)</span>
          <strong className="load-impact-dist-stat-value">
            {stats.stdDev !== undefined ? formatLoadImpactValue(stats.stdDev, unit) : '—'}
          </strong>
          <small className="load-impact-dist-stat-sub">
            {stats.cvPct !== undefined && Number.isFinite(stats.cvPct)
              ? `CV ${stats.cvPct.toFixed(1)}%`
              : stats.count <= 1
                ? 'Single sample'
                : stats.stdDev === 0
                  ? 'Zero spread'
                  : stats.stdDev !== undefined && Math.abs(stats.mean) > 1e-9
                    ? 'High dispersion'
                    : 'Zero mean'}
          </small>
        </div>
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">Median (P50)</span>
          <strong className="load-impact-dist-stat-value">{formatLoadImpactValue(stats.median, unit)}</strong>
          <small className="load-impact-dist-stat-sub">IQR {formatLoadImpactValue(stats.iqr, unit)}</small>
        </div>
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">P95 (intervals)</span>
          <strong className="load-impact-dist-stat-value">{formatLoadImpactValue(stats.p95, unit)}</strong>
          <small className="load-impact-dist-stat-sub">Max {formatLoadImpactValue(stats.max, unit)}</small>
        </div>
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">Observed range</span>
          <strong className="load-impact-dist-stat-value">
            {formatLoadImpactValue(stats.min, unit)} – {formatLoadImpactValue(stats.max, unit)}
          </strong>
          <small className="load-impact-dist-stat-sub">
            {stats.outlierCount > 0
              ? `${stats.outlierCount} Tukey outlier${stats.outlierCount === 1 ? '' : 's'}`
              : 'No Tukey outliers'}
          </small>
        </div>
        <div className="load-impact-dist-stat">
          <span className="load-impact-dist-stat-label">Distribution shape</span>
          <strong className="load-impact-dist-stat-value">
            <span className={`load-impact-dist-shape-badge ${shapeToneClass}`}>{stats.shapeLabel}</span>
          </strong>
          <small className="load-impact-dist-stat-sub">
            {stats.withinOneSigmaPct !== undefined
              ? `${Math.round(stats.withinOneSigmaPct)}% within ±1σ (68% normal)`
              : `${stats.count} interval${stats.count === 1 ? '' : 's'}`}
          </small>
        </div>
      </div>

      {model.status === 'distribution' && (
        <div className="load-impact-dist-toolbar">
          <div className="load-impact-dist-toggles" role="group" aria-label="Distribution curve overlays">
            <button
              type="button"
              className={`load-impact-dist-toggle${showKde ? ' active' : ''}`}
              aria-pressed={showKde}
              onClick={() => setShowKde(value => !value)}
            >
              <span className="load-impact-dist-swatch is-kde" aria-hidden="true" />
              <span>Smoothed curve</span>
            </button>
            <button
              type="button"
              className={`load-impact-dist-toggle${showGaussian ? ' active' : ''}`}
              aria-pressed={showGaussian}
              onClick={() => setShowGaussian(value => !value)}
            >
              <span className="load-impact-dist-swatch is-gaussian" aria-hidden="true" />
              <span>Gaussian fit</span>
            </button>
            <button
              type="button"
              className={`load-impact-dist-toggle${showSigmaBands ? ' active' : ''}`}
              aria-pressed={showSigmaBands}
              onClick={() => setShowSigmaBands(value => !value)}
            >
              <span className="load-impact-dist-swatch is-sigma" aria-hidden="true" />
              <span>Sigma bands</span>
            </button>
          </div>

          <div className="load-impact-dist-right-controls">
            {comparableCells.length > 0 && (
              <div className="load-impact-dist-compare">
                <label htmlFor={compareSelectId}>Compare load</label>
                <select
                  id={compareSelectId}
                  value={effectiveCompareBucketId}
                  onChange={event => setCompareBucketId(event.target.value)}
                >
                  <option value="">None</option>
                  {comparableCells.map(candidate => (
                    <option key={candidate.bucket.id} value={candidate.bucket.id}>
                      {candidate.bucket.label} ({candidate.sampleCount} intervals)
                    </option>
                  ))}
                </select>
              </div>
            )}
            <SegmentedControl
              ariaLabel="Distribution vertical axis"
              className="load-impact-dist-axis-toggle"
              value={yAxisMode}
              options={Y_AXIS_OPTIONS}
              onChange={setYAxisMode}
            />
          </div>
        </div>
      )}

      <ExportableChart
        definitionId="load-impact-cell-distribution"
        title={`${cell.metric.label} distribution at ${cell.bucket.label}`}
        description={accessibleSummary}
        exportDescription={`${accessibleSummary} Run ID: ${runId ?? 'unavailable'}.`}
        note={
          model.status === 'distribution' && model.comparisonSummary?.hasCurve && comparisonCell
            ? `Overlays ${comparisonCell.bucket.label} smoothed density normalized to the primary vertical scale.`
            : undefined
        }
        rows={exportRows}
        columns={exportColumns}
      >
        <div ref={stageRef} className="load-impact-dist-stage">
          <svg
            className="load-impact-dist-svg"
            width={VIEW_WIDTH}
            height={VIEW_HEIGHT}
            viewBox={`0 0 ${VIEW_WIDTH} ${VIEW_HEIGHT}`}
            role="img"
            aria-label={accessibleSummary}
          >
            <defs>
              <clipPath id={`plot-clip-${chartId}`}>
                <rect x={PLOT_LEFT} y={PLOT_TOP} width={PLOT_WIDTH} height={PLOT_HEIGHT} />
              </clipPath>
            </defs>
            <rect
              x={0}
              y={0}
              width={VIEW_WIDTH}
              height={VIEW_HEIGHT}
              fill="transparent"
            />

            {model.status === 'distribution' ? (
              <>
                {/* Layer 1: Gridlines and Y-axis ticks */}
                <g className="load-impact-dist-grid">
                  {yTicks.map((tick, index) => (
                    <g key={index}>
                      <line
                        x1={PLOT_LEFT}
                        y1={tick.y}
                        x2={PLOT_RIGHT}
                        y2={tick.y}
                        stroke={palette.border}
                        strokeOpacity={index === 0 ? 1 : 0.22}
                        strokeDasharray={index === 0 ? undefined : '2 4'}
                      />
                      <text
                        x={PLOT_LEFT - 6}
                        y={tick.y + 4}
                        textAnchor="end"
                        fontSize="11"
                        style={{ fontVariantNumeric: 'tabular-nums' }}
                        fill={palette.textMuted}
                      >
                        {formatYAxisTick(tick.value, yAxisMode)}
                      </text>
                    </g>
                  ))}
                  <text
                    x={12}
                    y={(PLOT_TOP + PLOT_BOTTOM) / 2}
                    transform={`rotate(-90 12 ${(PLOT_TOP + PLOT_BOTTOM) / 2})`}
                    textAnchor="middle"
                    fontSize="10"
                    fontWeight="600"
                    fill={palette.textMuted}
                  >
                    {yAxisMode === 'intervals' ? 'Intervals' : 'Density'}
                  </text>
                </g>

                {/* Layer 2: Gaussian sigma bands */}
                {showSigmaBands && model.sigmaBands && (
                  <g clipPath={`url(#plot-clip-${chartId})`} className="load-impact-dist-sigma-bands">
                    <rect
                      x={xToPx(model.sigmaBands.twoSigma[0])}
                      y={PLOT_TOP}
                      width={Math.max(0, xToPx(model.sigmaBands.twoSigma[1]) - xToPx(model.sigmaBands.twoSigma[0]))}
                      height={PLOT_HEIGHT}
                      fill={palette.accent}
                      fillOpacity={0.06}
                    />
                    <rect
                      x={xToPx(model.sigmaBands.oneSigma[0])}
                      y={PLOT_TOP}
                      width={Math.max(0, xToPx(model.sigmaBands.oneSigma[1]) - xToPx(model.sigmaBands.oneSigma[0]))}
                      height={PLOT_HEIGHT}
                      fill={palette.accent}
                      fillOpacity={0.11}
                    />
                    {sigmaLabels.map(({ label, px }) => (
                      <text
                        key={label}
                        x={px}
                        y={PLOT_TOP + 12}
                        textAnchor="middle"
                        fontSize="10"
                        fontWeight="600"
                        style={{ fontVariantNumeric: 'tabular-nums' }}
                        fill={palette.textMuted}
                      >
                        {label}
                      </text>
                    ))}
                  </g>
                )}

                {/* Layer 3: Histogram bars */}
                <g className="load-impact-dist-bars">
                  {model.bins.map((bin) => {
                    const x0Px = xToPx(bin.x0)
                    const x1Px = xToPx(bin.x1)
                    const rawWidth = Math.max(2, x1Px - x0Px)
                    const gap = Math.min(1.5, Math.max(0.5, rawWidth * 0.04))
                    const barX = x0Px + gap / 2
                    const barW = Math.max(1, rawWidth - gap)
                    const val = yAxisMode === 'intervals' ? bin.count : bin.density
                    const barTop = bin.count > 0 ? Math.min(PLOT_BOTTOM - 1, yToPx(val)) : PLOT_BOTTOM
                    const barHeight = Math.max(0, PLOT_BOTTOM - barTop)
                    const isSelected = validActiveBinIndex === bin.index
                    const isInspected = inspectedBinIndex === bin.index
                    const isDimmed = validActiveBinIndex !== null && !isSelected

                    return (
                      <rect
                        key={bin.index}
                        data-bin-index={bin.index}
                        className={`load-impact-dist-bar${isSelected ? ' is-selected' : ''}${isInspected ? ' is-inspected' : ''}`}
                        x={barX}
                        y={barTop}
                        width={barW}
                        height={barHeight}
                        rx={0}
                        fill={palette.barFill}
                        fillOpacity={isDimmed ? (isInspected ? 0.24 : 0.14) : isSelected ? 0.98 : isInspected ? 1 : 0.78}
                        stroke={isSelected ? palette.accent : isInspected && !isDimmed ? palette.textPrimary : 'none'}
                        strokeWidth={isSelected ? 2 : isInspected && !isDimmed ? 1.5 : 0}
                      />
                    )
                  })}
                </g>

                {/* Layer 4: Comparison load KDE overlay */}
                {comparisonPaths.linePath && (
                  <g clipPath={`url(#plot-clip-${chartId})`} className="load-impact-dist-comparison-curve">
                    <path
                      d={comparisonPaths.linePath}
                      fill="none"
                      stroke={palette.comparison}
                      strokeWidth={1.75}
                      strokeDasharray="8 4 2 4"
                      strokeLinecap="round"
                    />
                  </g>
                )}

                {/* Layer 5: Theoretical Gaussian reference curve */}
                {gaussianPaths.linePath && (
                  <g clipPath={`url(#plot-clip-${chartId})`} className="load-impact-dist-gaussian-curve">
                    <path
                      d={gaussianPaths.linePath}
                      fill="none"
                      stroke={palette.gaussian}
                      strokeWidth={1.75}
                      strokeDasharray="5 4"
                      strokeLinecap="round"
                    />
                  </g>
                )}

                {/* Layer 6: Empirical smoothed KDE curve */}
                {kdePaths.linePath && (
                  <g clipPath={`url(#plot-clip-${chartId})`} className="load-impact-dist-kde-curve">
                    <path
                      d={kdePaths.linePath}
                      fill="none"
                      stroke={palette.accent}
                      strokeWidth={1.75}
                      strokeLinecap="round"
                      strokeLinejoin="round"
                    />
                  </g>
                )}

                {/* Layer 7: Mean / Median / P95 reference lines */}
                <g className="load-impact-dist-markers">
                  {referenceMarkers.map(marker => (
                    <g key={marker.id}>
                      <line
                        x1={marker.x}
                        y1={PLOT_TOP - 2}
                        x2={marker.x}
                        y2={PLOT_BOTTOM}
                        stroke={marker.color}
                        strokeWidth={1.5}
                        strokeDasharray={marker.dash}
                        strokeOpacity={0.9}
                      />
                      {marker.showLabel && (
                        <text
                          x={marker.labelX}
                          y={PLOT_TOP - 6}
                          textAnchor="middle"
                          fontSize="11"
                          fontWeight="600"
                          style={{ fontVariantNumeric: 'tabular-nums' }}
                          fill={marker.color}
                        >
                          {marker.label}
                        </text>
                      )}
                    </g>
                  ))}
                </g>

                {/* Layer 8: Rug plot track */}
                <g className="load-impact-dist-rug">
                  <line
                    x1={PLOT_LEFT}
                    y1={RUG_TOP - 2}
                    x2={PLOT_RIGHT}
                    y2={RUG_TOP - 2}
                    stroke={palette.border}
                    strokeOpacity={0.35}
                  />
                  {visibleRugPoints.map((rugPoint, index) => {
                    const rx = xToPx(rugPoint.value)
                    const inInspected = inspectedBinIndex === rugPoint.binIndex
                    const offset = (rugPoint.jitterRank - 0.5) * 3
                    const y1 = (rugPoint.isOutlier ? RUG_TOP : RUG_TOP + 2) + offset * 0.4
                    const y2 = (rugPoint.isOutlier ? RUG_BOTTOM : RUG_BOTTOM - 2) + offset * 0.4
                    return (
                      <line
                        key={index}
                        className={rugPoint.isOutlier ? 'load-impact-dist-rug-outlier' : 'load-impact-dist-rug-tick'}
                        x1={rx}
                        y1={y1}
                        x2={rx}
                        y2={y2}
                        stroke={rugPoint.isOutlier ? palette.warning : palette.accent}
                        strokeWidth={rugPoint.isOutlier ? 1.8 : inInspected ? 1.6 : 1.15}
                        strokeOpacity={rugPoint.isOutlier ? 0.95 : inInspected ? 0.95 : 0.48}
                        strokeLinecap="round"
                      />
                    )
                  })}
                </g>

                {/* Layer 9: Interactive crosshair & snapped curve markers */}
                {inspectedBin && (
                  <g className="load-impact-dist-crosshair" pointerEvents="none">
                    <line
                      x1={xToPx(inspectedBin.midpoint)}
                      y1={PLOT_TOP}
                      x2={xToPx(inspectedBin.midpoint)}
                      y2={PLOT_BOTTOM}
                      stroke={palette.accentText}
                      strokeWidth={1.2}
                      strokeDasharray="3 3"
                    />
                    {inspectedCurveGaussian !== undefined && (
                      <circle
                        cx={xToPx(inspectedBin.midpoint)}
                        cy={yToPx(inspectedCurveGaussian)}
                        r={4}
                        fill={palette.gaussian}
                        stroke={palette.surface}
                        strokeWidth={1.5}
                      />
                    )}
                    {inspectedCurveKde !== undefined && (
                      <circle
                        cx={xToPx(inspectedBin.midpoint)}
                        cy={yToPx(inspectedCurveKde)}
                        r={4.5}
                        fill={palette.accent}
                        stroke={palette.surface}
                        strokeWidth={1.5}
                      />
                    )}
                  </g>
                )}

                {/* X-axis ticks */}
                <g className="load-impact-dist-x-axis">
                  {xTicks.map((tick, index) => (
                    <g key={index}>
                      <line
                        x1={tick.x}
                        y1={PLOT_BOTTOM}
                        x2={tick.x}
                        y2={PLOT_BOTTOM + 4}
                        stroke={palette.border}
                      />
                      <text
                        x={tick.x}
                        y={AXIS_Y + 12}
                        textAnchor={index === 0 ? 'start' : index === xTicks.length - 1 ? 'end' : 'middle'}
                        fontSize="11"
                        fill={palette.textMuted}
                      >
                        {formatLoadImpactValue(tick.value, unit)}
                      </text>
                    </g>
                  ))}
                </g>
              </>
            ) : model.status === 'constant' ? (() => {
              const barX = Math.max(PLOT_LEFT, Math.min(PLOT_RIGHT - 28, xToPx(stats.mean) - 14))
              const barCenterX = barX + 14
              const labelX = Math.max(PLOT_LEFT + 115, Math.min(PLOT_RIGHT - 115, barCenterX))
              return (
                <g className="load-impact-dist-degenerate">
                  <line x1={PLOT_LEFT} y1={PLOT_BOTTOM} x2={PLOT_RIGHT} y2={PLOT_BOTTOM} stroke={palette.border} />
                  <rect
                    x={barX}
                    y={PLOT_TOP + 26}
                    width={28}
                    height={PLOT_BOTTOM - (PLOT_TOP + 26)}
                    rx={0}
                    fill={palette.barFill}
                    fillOpacity={0.82}
                  />
                  <circle
                    cx={barCenterX}
                    cy={PLOT_TOP + 26}
                    r={5}
                    fill={palette.accent}
                    stroke={palette.surface}
                    strokeWidth={2}
                  />
                  <text
                    x={labelX}
                    y={PLOT_TOP + 12}
                    textAnchor="middle"
                    fontSize="12"
                    fontWeight="700"
                    fill={palette.textPrimary}
                  >
                    {formatLoadImpactValue(stats.mean, unit)} · 100% ({stats.count} intervals)
                  </text>
                  <text
                    x={(PLOT_LEFT + PLOT_RIGHT) / 2}
                    y={AXIS_Y + 10}
                    textAnchor="middle"
                    fontSize="12"
                    fill={palette.textMuted}
                  >
                    Zero variation across all {stats.count} telemetry intervals (σ = 0).
                  </text>
                </g>
              )
            })() : (() => {
              const identicalSparse = stats.count === 2 && stats.min === stats.max
              const sparseStems = identicalSparse
                ? [{ value: stats.mean, label: `${formatLoadImpactValue(stats.mean, unit)} (×2)` }]
                : model.rug.map(pt => ({ value: pt.value, label: formatLoadImpactValue(pt.value, unit) }))
              return (
                <g className="load-impact-dist-degenerate">
                  <line x1={PLOT_LEFT} y1={PLOT_BOTTOM} x2={PLOT_RIGHT} y2={PLOT_BOTTOM} stroke={palette.border} />
                  {stats.count === 2 && !identicalSparse && (
                    <line
                      x1={xToPx(stats.mean)}
                      y1={PLOT_TOP + 28}
                      x2={xToPx(stats.mean)}
                      y2={PLOT_BOTTOM}
                      stroke={palette.accentText}
                      strokeDasharray="3 3"
                    />
                  )}
                  {sparseStems.map((stem, index) => {
                    const px = Math.max(PLOT_LEFT + 6, Math.min(PLOT_RIGHT - 6, xToPx(stem.value)))
                    const labelX = Math.max(PLOT_LEFT + 44, Math.min(PLOT_RIGHT - 44, px))
                    return (
                      <g key={index}>
                        <line
                          x1={px}
                          y1={PLOT_TOP + 54}
                          x2={px}
                          y2={PLOT_BOTTOM}
                          stroke={palette.accent}
                          strokeWidth={3}
                          strokeLinecap="round"
                        />
                        <circle
                          cx={px}
                          cy={PLOT_TOP + 54}
                          r={5}
                          fill={palette.accent}
                          stroke={palette.surface}
                          strokeWidth={2}
                        />
                        <text
                          x={labelX}
                          y={PLOT_TOP + 40}
                          textAnchor="middle"
                          fontSize="11"
                          fontWeight="700"
                          fill={palette.textPrimary}
                        >
                          {stem.label}
                        </text>
                      </g>
                    )
                  })}
                  <text
                    x={(PLOT_LEFT + PLOT_RIGHT) / 2}
                    y={AXIS_Y + 10}
                    textAnchor="middle"
                    fontSize="12"
                    fill={palette.textMuted}
                  >
                    {stats.count} telemetry interval{stats.count === 1 ? '' : 's'} — at least 3 intervals with variation are needed for a distribution curve.
                  </text>
                </g>
              )
            })()}
          </svg>

          {model.status === 'distribution' && (() => {
            const firstBinPx = xToPx(model.bins[0].x0)
            const lastBinPx = xToPx(model.bins[model.bins.length - 1].x1)
            const naturalSpanPx = lastBinPx - firstBinPx
            const minClusterSpanPx = Math.min(PLOT_WIDTH, model.bins.length * 8)
            const hasNarrowBin = model.bins.some(bin => xToPx(bin.x1) - xToPx(bin.x0) < 8)
            const useExpandedHitCluster = naturalSpanPx < minClusterSpanPx || hasNarrowBin
            const targetSpanPx = Math.min(PLOT_WIDTH, Math.max(naturalSpanPx, minClusterSpanPx))
            const clusterCenter = (firstBinPx + lastBinPx) / 2
            const expandedLeft = Math.max(PLOT_LEFT, Math.min(PLOT_RIGHT - targetSpanPx, clusterCenter - targetSpanPx / 2))
            const expandedStep = targetSpanPx / model.bins.length

            return (
              <div
                className="load-impact-dist-bin-overlay"
                role="group"
                aria-label="Histogram bins"
                style={{
                  left: `${(PLOT_LEFT / VIEW_WIDTH) * 100}%`,
                  width: `${(PLOT_WIDTH / VIEW_WIDTH) * 100}%`,
                  top: `${(PLOT_TOP / VIEW_HEIGHT) * 100}%`,
                  height: `${(PLOT_HEIGHT / VIEW_HEIGHT) * 100}%`,
                }}
                onMouseLeave={() => setHoveredBinIndex(null)}
              >
                {model.bins.map((bin, index) => {
                  const hitLeftPx = useExpandedHitCluster ? expandedLeft + index * expandedStep : xToPx(bin.x0)
                  const hitWidthPx = useExpandedHitCluster ? expandedStep : xToPx(bin.x1) - hitLeftPx
                  const leftPct = ((hitLeftPx - PLOT_LEFT) / PLOT_WIDTH) * 100
                  const widthPct = (hitWidthPx / PLOT_WIDTH) * 100
                  const selected = validActiveBinIndex === bin.index
                  const isInspectedThisBin = inspectedBinIndex === bin.index
                  return (
                    <button
                      key={bin.index}
                      ref={element => {
                        binButtonRefs.current[index] = element
                      }}
                      type="button"
                      className={`load-impact-dist-bin-hit${selected ? ' active' : ''}`}
                      style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                      aria-pressed={selected}
                      aria-describedby={isInspectedThisBin ? tooltipId : undefined}
                      aria-label={`${formatLoadImpactValue(bin.x0, unit)} to ${formatLoadImpactValue(bin.x1, unit)}: ${bin.count} telemetry interval${bin.count === 1 ? '' : 's'} (${bin.sharePct.toFixed(1)}%)`}
                      onMouseEnter={() => setHoveredBinIndex(bin.index)}
                      onFocus={() => setFocusedBinIndex(bin.index)}
                      onBlur={() => setFocusedBinIndex(current => (current === bin.index ? null : current))}
                      onKeyDown={event => handleBinKeyDown(event, index)}
                      onClick={() => {
                        if (selected) {
                          lastEmittedBinRef.current = null
                          onActiveBinChange(null)
                          return
                        }
                        const firstPoint = bin.points[0]
                        const lastPoint = bin.points[bin.points.length - 1]
                        lastEmittedBinRef.current = {
                          index: bin.index,
                          count: bin.points.length,
                          x0: bin.x0,
                          x1: bin.x1,
                          firstPoint,
                          lastPoint,
                        }
                        onActiveBinChange({
                          index: bin.index,
                          x0: bin.x0,
                          x1: bin.x1,
                          isLast: bin.index === model.bins.length - 1,
                          points: bin.points,
                        })
                      }}
                    />
                  )
                })}
              </div>
            )
          })()}
          {inspectedBin && model.status === 'distribution' && (() => {
            const stageW = stageSize.width > 0 ? stageSize.width : VIEW_WIDTH
            const stageH = stageSize.height > 0 ? stageSize.height : VIEW_HEIGHT
            const pxX = (xToPx(inspectedBin.midpoint) / VIEW_WIDTH) * stageW
            const val = yAxisMode === 'intervals' ? inspectedBin.count : inspectedBin.density
            const pxY = (yToPx(val) / VIEW_HEIGHT) * stageH
            const extraRows = (inspectedCurveKde !== undefined ? 1 : 0) + (inspectedCurveGaussian !== undefined ? 1 : 0)
            const estHeight = 78 + extraRows * 20
            const top = Math.max(4, Math.min(Math.max(4, stageH - estHeight), Math.round(pxY - 10)))
            const flipLeft = pxX > stageW * 0.56
            const sideRoom = flipLeft ? pxX - 18 : stageW - pxX - 18
            const useInset = stageW < 372 || sideRoom < 176
            const maxWidth = useInset
              ? Math.max(96, Math.min(280, Math.round(stageW - 12)))
              : Math.max(96, Math.min(280, Math.round(sideRoom)))
            const placementStyle: CSSProperties = useInset
              ? {
                  top,
                  minWidth: 0,
                  maxWidth,
                  ...(flipLeft ? { left: 6 } : { right: 6 }),
                }
              : {
                  top,
                  minWidth: 0,
                  maxWidth,
                  ...(flipLeft
                    ? { right: Math.max(6, Math.round(stageW - pxX + 12)) }
                    : { left: Math.max(6, Math.round(pxX + 12)) }),
                }

            return (
              <div
                id={tooltipId}
                className="load-impact-dist-tooltip"
                data-testid="load-impact-dist-tooltip"
                role="tooltip"
                style={placementStyle}
              >
                <div className="load-impact-dist-tooltip-row">
                  <strong>
                    {formatLoadImpactValue(inspectedBin.x0, unit)} – {formatLoadImpactValue(inspectedBin.x1, unit)}
                  </strong>
                  <span className="load-impact-dist-tooltip-value">{inspectedBin.sharePct.toFixed(1)}%</span>
                </div>
                <div className="load-impact-dist-tooltip-row">
                  <span className="load-impact-dist-tooltip-meta">Intervals</span>
                  <span className="load-impact-dist-tooltip-value">{inspectedBin.count.toLocaleString()}</span>
                </div>
                <div className="load-impact-dist-tooltip-row">
                  <span className="load-impact-dist-tooltip-meta">Z-score</span>
                  <span className="load-impact-dist-tooltip-value">{formatZScore(inspectedBin.zScore)}</span>
                </div>
                {inspectedCurveKde !== undefined && (
                  <div className="load-impact-dist-tooltip-row">
                    <span className="load-impact-dist-tooltip-meta">Smoothed</span>
                    <span className="load-impact-dist-tooltip-value">
                      {yAxisMode === 'intervals' ? inspectedCurveKde.toFixed(1) : formatYAxisTick(inspectedCurveKde, 'density')}
                    </span>
                  </div>
                )}
                {inspectedCurveGaussian !== undefined && (
                  <div className="load-impact-dist-tooltip-row">
                    <span className="load-impact-dist-tooltip-meta">Gaussian</span>
                    <span className="load-impact-dist-tooltip-value">
                      {yAxisMode === 'intervals' ? inspectedCurveGaussian.toFixed(1) : formatYAxisTick(inspectedCurveGaussian, 'density')}
                    </span>
                  </div>
                )}
              </div>
            )
          })()}
        </div>
      </ExportableChart>

      <div role="status" aria-live="polite" className="sr-only">
        {inspectedBin && model.status === 'distribution'
          ? `${formatLoadImpactValue(inspectedBin.x0, unit)} to ${formatLoadImpactValue(inspectedBin.x1, unit)}: ${inspectedBin.count} intervals (${inspectedBin.sharePct.toFixed(1)}%), Z-score ${formatZScore(inspectedBin.zScore)}`
          : null}
      </div>

      <div className="load-impact-dist-footer">
        <div className="load-impact-dist-legend-row">
            {model.status === 'distribution' ? (
              <>
                <ul className="load-impact-dist-legend" aria-label="Distribution chart legend">
                  <li>
                    <span className="load-impact-dist-swatch is-hist" aria-hidden="true" />
                    <span>Histogram bins</span>
                  </li>
                  {showKde && (
                    <li>
                      <span className="load-impact-dist-swatch is-kde" aria-hidden="true" />
                      <span>Smoothed curve (KDE)</span>
                    </li>
                  )}
                  {showGaussian && (
                    <li>
                      <span className="load-impact-dist-swatch is-gaussian" aria-hidden="true" />
                      <span>Gaussian fit N(μ, σ²)</span>
                    </li>
                  )}
                  {showSigmaBands && model.sigmaBands && (
                    <li>
                      <span className="load-impact-dist-swatch is-sigma" aria-hidden="true" />
                      <span>±1σ / ±2σ bands</span>
                    </li>
                  )}
                  {stats.outlierCount > 0 && (
                    <li>
                      <span className="load-impact-dist-swatch is-outlier" aria-hidden="true" />
                      <span>Tukey outliers</span>
                    </li>
                  )}
                  {model.comparisonSummary && (
                    <li>
                      <span className="load-impact-dist-swatch is-compare" aria-hidden="true" />
                      <span>
                        {model.comparisonSummary.label} (μ {formatLoadImpactValue(model.comparisonSummary.mean, unit)})
                      </span>
                    </li>
                  )}
                </ul>
                <span className="load-impact-dist-tip">
                  Hover or use arrow keys on bins to inspect · Click a bar to filter intervals below
                </span>
              </>
            ) : (
              <span className="load-impact-dist-tip">
                {model.status === 'constant'
                  ? 'All retained intervals in this cell share an identical value.'
                  : 'Collect at least 3 telemetry intervals with variation to plot a histogram and smoothed bell curve.'}
              </span>
            )}
        </div>
      </div>
    </div>
  )
}
