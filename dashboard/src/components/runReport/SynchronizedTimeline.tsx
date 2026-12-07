import SeriesChartExport from "../SeriesChartExport"
import FieldHelpTip from '../ux/FieldHelpTip'
import LoadingState from '../ux/LoadingState'
import SegmentedControl from '../ux/SegmentedControl'
import { countBasisLabel, formatMetric, reportTime, reportTimeZone, type TimelineCountBasis } from './metricVocabulary'
import { MISSING_VALUE } from './reportPresentation'
import { linkedTransactionCount, type ReportViewState } from './reportViewState'
import { memo, useCallback, useEffect, useId, useMemo, useReducer, useRef, useState, useDeferredValue, type CSSProperties } from 'react'
import {
  Area,
  CartesianGrid,
  ComposedChart,
  Line,
  ReferenceArea,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'

import type { GoalConfig, MetricsHistoryPoint, RunArchiveBreachWindow, TransactionResponseTimeSLAResult } from '../../types'
import { chartTooltipContentStyle, chartTooltipLabelStyle } from '../chartTooltipTheme'
import {
  resolveSharedSlaBreachBudgetPct,
  resolveTransactionSlaTooltipSummary,
  type TransactionSlaPolicyMap,
} from '../testExecutionChartModel'
import { formatFixed } from '../../utils/numberFormat'
import {
  isTransactionChartSeriesKey,
  transactionChartSeriesKey,
  transactionChartSeriesNames,
  transactionChartSeriesPresentation,
} from '../transactionChartSeries'
import { buildBreachWindows, clipBreachWindows, type TimelineBreachWindow } from './runReportModel'
import { historyHasUnsplitIntervals, scopedTransactionValue, UNSPLIT_INTERVALS_NOTE } from './timelinePopulationModel'
import { shortAutomaticName } from './transactionCollapseModel'
import { timelineOverlayBands, type TimelineOverlay, type TimelineOverlayBand } from './timelineOverlays'
import { initialTimelineZoomState, timelineZoomReducer } from './timelineZoomModel'
import {
  DEFAULT_TIMELINE_GRAPHS,
  graphHasData,
  graphSupportsTransactions,
  groupTimelineSeriesKey,
  MAX_TIMELINE_GRAPHS,
  MAX_TIMELINE_TRANSACTIONS,
  TIMELINE_GRAPHS,
  timelineLaneCounts,
  timelineMetricKeys,
  timelineSeriesName,
  transactionToGroupTimelineMetric,
  type TimelineGraph,
} from './timelineGraphModel'

import { nearestTimelineTick, sampleTimeline, timelineTimeBounds, timelineTimeWindow } from './timelineSampling'
import TimelineTimeRange from './TimelineTimeRange'

/** An operator note placed on the run timeline. */
export interface TimelineAnnotation { id: string; label: string; timestamp: string }

// Notes attach to their nearest retained observation.
function annotationMarkers(annotations: TimelineAnnotation[] | undefined, data: MetricsHistoryPoint[], timed: boolean) {
  const sampled = data.filter(point => Number.isFinite(point.timestampMs))
  if (!annotations?.length || !sampled.length) return []
  return annotations.flatMap(annotation => {
    const at = Date.parse(annotation.timestamp)
    if (!Number.isFinite(at)) return []
    const first = sampled[0].timestampMs!
    const last = sampled[sampled.length - 1].timestampMs!
    // Notes outside the visible window are not pinned to its edge.
    if (at < first - 5_000 || at > last + 5_000) return []
    const nearest = sampled.reduce((best, point) => Math.abs(point.timestampMs! - at) < Math.abs(best.timestampMs! - at) ? point : best)
    return [{ id: annotation.id, label: annotation.label, x: timed ? nearest.timestampMs! : nearest.time }]
  })
}

interface Props {
  data: MetricsHistoryPoint[]
  annotations?: TimelineAnnotation[]
  // overlays are another analysis's spans and instants (root cause) drawn on
  // every lane; onOverlaySelect opens one.
  overlays?: TimelineOverlay[]
  onOverlaySelect?: (overlay: TimelineOverlay) => void
  goalConfig?: GoalConfig
  loading?: boolean
  error?: string
  showBaseline?: boolean
  runId?: string
  baselineId?: string
  startedAt?: string
  slaPoliciesByGroup?: TransactionSlaPolicyMap
  slaResults?: ReadonlyArray<TransactionResponseTimeSLAResult>
  /**
   * The report's shareable view state. The timeline shows its graphs and
   * transaction scope (`graphs`, `tx`, `txOnly`) and opens on its zoom window
   * (`from`, `to`). Without it those choices are local to the component.
   */
  viewState?: ReportViewState
  /**
   * Reports the keys a change touched; a key that is undefined returns to its
   * default. A zoom drag reports every step, and the timeline shows each one
   * itself, so the owner need not render for them.
   */
  onViewStateChange?: (change: ReportViewState) => void
  /**
   * The graphs shown until a choice is made (and on "Restore defaults"). Without
   * it the timeline opens on DEFAULT_TIMELINE_GRAPHS, plus SLA Misses when the
   * run recorded them.
   */
  defaultGraphs?: readonly string[]
  /** Hover is shared between charts with the same id; every timeline shares 'metrics' unless told otherwise. */
  syncId?: string
  /**
   * What the data's `tps` and `errorPct` count (the page's population, applied
   * by populationTimelineHistory); the throughput and error lanes say so.
   * Without it they are named as recorded.
   */
  countBasis?: TimelineCountBasis
  /**
   * The report's raw breach windows (EX5.3, serverBreachWindows), epoch ms.
   * When given, the lanes shade them, clipped to the zoom window, instead of
   * finding windows among the samples.
   */
  breachWindows?: readonly RunArchiveBreachWindow[]
  /** When true, time-window slider, exact range inputs, and duplicate transaction picker are delegated to the Filters rail. */
  hideWindowControls?: boolean
  /**
   * Transactions/actions currently contained in the right-rail filter (either
   * all items in the active population or the 1..N selected subset). When
   * provided (alongside `filterGroups`), each performance lane draws a separate
   * series line per transaction or group in the filter.
   */
  filterTransactions?: readonly string[]
  /** Deduplicated scenario groups currently contained in the right-rail filter. */
  filterGroups?: readonly string[]
  /** True when the right-rail filter has narrowed items to a 1..N subset. */
  filterIsSubset?: boolean
  /** Shared report time axis format when controlled by the page. */
  timeAxis?: 'elapsed' | 'clock'
  onTimeAxisChange?: (axis: 'elapsed' | 'clock') => void
}

/** What elapsed time on the axis counts from. */
type TimelineOriginLabel = 'run start' | 'first sample'

const zoomKey = (from?: number, to?: number) => `${from ?? ''}:${to ?? ''}`

const seriesColor = (index: number) => `var(--chart-${(index % 6) + 1})`

const OVERLAY_COLORS: Record<TimelineOverlay['tone'], string> = { danger: 'var(--danger)', warning: 'var(--warning)', accent: 'var(--accent)', muted: 'var(--text-muted)' }

interface ResolvedLaneSeriesItem {
  key: string
  name: string
  color: string
  dash?: string
}

interface ResolvedLaneSeries {
  series: ResolvedLaneSeriesItem[]
  hasPerTxSeries: boolean
  hasPerGroupSeries: boolean
}

function resolveLaneSeries({
  lane,
  metricKeys,
  transactions,
  groups,
  filterMode,
  filterIsSubset,
  transactionScoped,
  slaTransactionNames,
  showBaseline,
  countBasis,
}: {
  lane: TimelineGraph
  metricKeys: Set<string>
  transactions?: readonly string[]
  groups?: readonly string[]
  filterMode: boolean
  filterIsSubset: boolean
  transactionScoped: boolean
  slaTransactionNames: readonly string[]
  showBaseline?: boolean
  countBasis?: TimelineCountBasis
}): ResolvedLaneSeries {
  if (!filterMode) {
    const series = lane.series.flatMap((item, index) => {
      if (transactionScoped) {
        if (!item.transactionMetric) return []
        return (transactions ?? []).flatMap((name) => {
          const key = transactionChartSeriesKey(name, item.transactionMetric!)
          if (!metricKeys.has(key)) return []
          const presentation = transactionChartSeriesPresentation(name)
          return [
            {
              key,
              name: `${name} · ${item.name}`,
              color: presentation.color,
              dash: index > 0 ? '5 3' : presentation.strokeDasharray,
            },
          ]
        })
      }
      const name = timelineSeriesName(item, countBasis)
      const result: ResolvedLaneSeriesItem[] = metricKeys.has(item.key)
        ? [
            {
              key: item.key,
              name,
              color: lane.id === 'slaMisses' ? 'var(--text-muted)' : seriesColor(index),
              dash: item.key === 'targetTps' ? '4 4' : undefined,
            },
          ]
        : []
      if (lane.id === 'slaMisses' && item.transactionMetric === 'slaMissPct') {
        for (const txName of slaTransactionNames) {
          const key = transactionChartSeriesKey(txName, 'slaMissPct')
          if (!metricKeys.has(key)) continue
          const presentation = transactionChartSeriesPresentation(txName)
          result.push({
            key,
            name: txName,
            color: presentation.color,
            dash: presentation.strokeDasharray,
          })
        }
      }
      if (showBaseline && item.baselineKey && metricKeys.has(item.baselineKey)) {
        result.push({
          key: item.baselineKey,
          name: `Baseline · ${timelineSeriesName({ key: item.baselineKey, name: item.name }, countBasis)}`,
          color: seriesColor(index),
          dash: '5 4',
        })
      }
      return result
    })
    return { series, hasPerTxSeries: transactionScoped, hasPerGroupSeries: false }
  }

  const entityDash = (entityIdx: number, metricIndex: number) =>
    metricIndex > 0 ? '5 3' : entityIdx >= 6 ? '8 3' : undefined

  if (lane.id === 'vusers') {
    const matchedGroups = (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, 'vusers')))
    if (matchedGroups.length > 0) {
      const series: ResolvedLaneSeriesItem[] = matchedGroups.map((group, groupIdx) => ({
        key: groupTimelineSeriesKey(group, 'vusers'),
        name: `${group} · ${lane.series[0].name}`,
        color: seriesColor(groupIdx),
        dash: entityDash(groupIdx, 0),
      }))
      if (showBaseline && !filterIsSubset && metricKeys.has('baselineVusers')) {
        series.push({
          key: 'baselineVusers',
          name: `Baseline · ${lane.series[0].name}`,
          color: 'var(--text-muted)',
          dash: '5 4',
        })
      }
      return { series, hasPerTxSeries: false, hasPerGroupSeries: true }
    }
  }

  if (graphSupportsTransactions(lane)) {
    let hasPerTxSeries = false
    let hasPerGroupSeries = false
    const series = lane.series.flatMap((item, metricIndex) => {
      const result: ResolvedLaneSeriesItem[] = []
      if (!item.transactionMetric) {
        const groupTargets = item.key === 'targetTps'
          ? (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, 'targetTps')))
          : []
        if (groupTargets.length > 0) {
          hasPerGroupSeries = true
          groupTargets.forEach((group, groupIdx) => {
            result.push({
              key: groupTimelineSeriesKey(group, 'targetTps'),
              name: `${group} · ${item.name}`,
              color: seriesColor(groupIdx),
              dash: '4 4',
            })
          })
        } else if (!filterIsSubset && metricKeys.has(item.key)) {
          result.push({
            key: item.key,
            name: item.name,
            color: seriesColor(metricIndex),
            dash: '4 4',
          })
        }
        return result
      }

      const matchedTx = (transactions ?? []).filter(name => metricKeys.has(transactionChartSeriesKey(name, item.transactionMetric!)))
      if (matchedTx.length > 0) {
        hasPerTxSeries = true
        matchedTx.forEach((name, txIdx) => {
          result.push({
            key: transactionChartSeriesKey(name, item.transactionMetric!),
            name: `${shortAutomaticName(name)} · ${item.name}`,
            color: seriesColor(txIdx),
            dash: entityDash(txIdx, metricIndex),
          })
        })
      } else {
        const groupMetric = transactionToGroupTimelineMetric(item.transactionMetric)
        const matchedGroups = groupMetric
          ? (groups ?? []).filter(group => metricKeys.has(groupTimelineSeriesKey(group, groupMetric)))
          : []
        if (matchedGroups.length > 0) {
          hasPerGroupSeries = true
          matchedGroups.forEach((group, groupIdx) => {
            result.push({
              key: groupTimelineSeriesKey(group, groupMetric!),
              name: `${group} · ${item.name}`,
              color: seriesColor(groupIdx),
              dash: entityDash(groupIdx, metricIndex),
            })
          })
        } else if (metricKeys.has(item.key)) {
          result.push({
            key: item.key,
            name: timelineSeriesName(item, countBasis),
            color: lane.id === 'slaMisses' ? 'var(--text-muted)' : seriesColor(metricIndex),
          })
        }
      }

      if (showBaseline && !filterIsSubset && item.baselineKey && metricKeys.has(item.baselineKey)) {
        result.push({
          key: item.baselineKey,
          name: `Baseline · ${timelineSeriesName({ key: item.baselineKey, name: item.name }, countBasis)}`,
          color: 'var(--text-muted)',
          dash: '5 4',
        })
      }
      return result
    })
    return { series, hasPerTxSeries, hasPerGroupSeries }
  }

  const series: ResolvedLaneSeriesItem[] = lane.series.flatMap((item, index) =>
    metricKeys.has(item.key)
      ? [
          {
            key: item.key,
            name: timelineSeriesName(item, countBasis),
            color: seriesColor(index),
            dash: undefined,
          },
        ]
      : [],
  )
  return { series, hasPerTxSeries: false, hasPerGroupSeries: false }
}

const LaneChart = memo(function LaneChart({
  lane,
  data,
  timed,
  origin,
  originLabel,
  clockAxis,
  metricKeys,
  goalConfig,
  breachWindows,
  showBaseline,
  transactions,
  groups,
  filterMode = false,
  filterIsSubset = false,
  onRemove,
  runId,
  baselineId,
  annotations,
  overlayBands = [],
  slaTransactionNames = [],
  slaPoliciesByGroup,
  slaResults,
  syncId,
  countBasis,
}: {
  syncId: string
  countBasis?: TimelineCountBasis
  lane: TimelineGraph
  annotations?: TimelineAnnotation[]
  overlayBands?: TimelineOverlayBand<string | number>[]
  data: MetricsHistoryPoint[]
  timed: boolean
  /** The zero of elapsed time, in epoch milliseconds. */
  origin?: number
  originLabel: TimelineOriginLabel
  /** The axis shows the viewer's clock time rather than elapsed time. */
  clockAxis: boolean
  metricKeys: Set<string>
  goalConfig?: GoalConfig
  breachWindows: TimelineBreachWindow<string | number>[]
  showBaseline?: boolean
  transactions?: readonly string[]
  groups?: readonly string[]
  filterMode?: boolean
  filterIsSubset?: boolean
  onRemove: (id: string) => void
  runId?: string
  baselineId?: string
  slaTransactionNames?: string[]
  slaPoliciesByGroup?: TransactionSlaPolicyMap
  slaResults?: ReadonlyArray<TransactionResponseTimeSLAResult>
}) {
  const transactionScoped = !filterMode && transactions !== undefined && graphSupportsTransactions(lane)
  const { series, hasPerTxSeries, hasPerGroupSeries } = resolveLaneSeries({
    lane,
    metricKeys,
    transactions,
    groups,
    filterMode,
    filterIsSubset,
    transactionScoped,
    slaTransactionNames,
    showBaseline,
    countBasis,
  })
  const chartRef = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(600)
  useEffect(() => {
    if (!chartRef.current || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(entries => {
      const measured = entries[0]?.contentRect.width
      if (measured > 0) setWidth(Math.round(measured))
    })
    observer.observe(chartRef.current)
    return () => observer.disconnect()
  }, [])
  const keySignature = JSON.stringify(series.map(item => item.key))
  const stacked = Boolean(lane.stacked) && !transactionScoped
  // Interval lines break where the run measured nothing: an interval with no
  // response (null), or a lost interval (a gap marker). Samples that do not
  // carry this lane's values at all (another stream's) are left out of it,
  // so they neither break nor bridge anything. VUsers and the generators'
  // resource lanes keep connecting the samples they have.
  const breaksAtGaps = !lane.fromResources && lane.id !== 'vusers'
  const perEntityScoped = transactionScoped || filterMode
  const chartRows = useMemo(() => {
    const keys: string[] = JSON.parse(keySignature)
    const laneData = !breaksAtGaps ? data : data.flatMap(point => {
      if (point.isGapBoundary === 1) {
        const marker = { ...point }
        for (const key of keys) if (typeof marker[key] !== 'number' || !Number.isFinite(marker[key])) marker[key] = null
        return [marker]
      }
      if (stacked && point.resourceSampleOnly !== 1) return [point]
      // A selected transaction missing from an interval that names its
      // transactions had no attempts there: a rate of 0 and no response time
      // or error rate. Unless the interval folded names into an overflow row,
      // when it may have run after all: unknown.
      if (perEntityScoped && point.transactionBreakdown === 1 && point.resourceSampleOnly !== 1 && keys.some(key => isTransactionChartSeriesKey(key) && point[key] === undefined)) {
        const filled = { ...point }
        for (const key of keys) if (isTransactionChartSeriesKey(key) && filled[key] === undefined) filled[key] = scopedTransactionValue(point, key)
        return [filled]
      }
      return keys.some(key => point[key] === null || (typeof point[key] === 'number' && Number.isFinite(point[key]))) ? [point] : []
    })
    return sampleTimeline(laneData, keys, Math.max(1, width - 76)).map(point => {
      const row = { ...point }
      let any = false
      for (const key of keys) {
        if (typeof row[key] !== 'number' || !Number.isFinite(row[key])) row[key] = breaksAtGaps ? null : undefined
        else any = true
      }
      // A stack needs every layer: within a measured interval a missing phase
      // is zero. An interval with no phase at all stays a gap.
      if (stacked && any) for (const key of keys) if (row[key] === undefined || row[key] === null) row[key] = 0
      return row
    })
  }, [data, keySignature, width, stacked, breaksAtGaps, perEntityScoped])
  // A stacked lane's legend carries each series' mean of interval values over
  // the window (unweighted: not the run's per-request average).
  const averages = useMemo(() => {
    if (!stacked) return null
    const keys: string[] = JSON.parse(keySignature)
    return new Map(keys.map(key => {
      const values = data.map(point => point[key]).filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
      return [key, values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : undefined] as const
    }))
  }, [data, keySignature, stacked])
  const wholeRunScope = filterMode ? !filterIsSubset : !transactionScoped
  const unsplitNote = wholeRunScope && !hasPerTxSeries && countBasis === 'script' && timelineLaneCounts(lane) && historyHasUnsplitIntervals(data)
  const singlePoints = new Set(series.filter(item => chartRows.filter(point => Number.isFinite(point[item.key])).length === 1).map(item => item.key))
  // Recharts formats ticks in order; the one before tells a clock axis when midnight has passed.
  const ticks = useRef<number[]>([])
  const tickLabel = (value: unknown, index: number) => {
    const time = Number(value)
    const previous = index > 0 ? ticks.current[index - 1] : undefined
    ticks.current[index] = time
    return reportTime(time, 'axis', { origin, clock: clockAxis, previous })
  }
  // CSV rows carry elapsed time and the UTC instant, whichever the axis shows.
  const utcAxis = { key: 'utc', label: timed ? 'UTC timestamp' : 'UTC timestamp (when retained)', value: (point: MetricsHistoryPoint) => point.timestampMs === undefined ? undefined : new Date(point.timestampMs).toISOString() }
  const exportAxes = timed && origin !== undefined
    ? [{ key: 'elapsed', label: `Elapsed seconds from ${originLabel}`, value: (point: MetricsHistoryPoint) => (point.timestampMs! - origin) / 1000 }, utcAxis]
    : [{ key: 'time', label: 'Run time', value: (point: MetricsHistoryPoint) => point.time }, utcAxis]
  const timeAxisContext = !timed || origin === undefined
    ? undefined
    : clockAxis ? `clock time in the viewer's zone (${reportTimeZone(origin)})` : `elapsed time from ${originLabel}`
  // Whole-run thresholds and bands are not transaction-specific evidence; a
  // single selected transaction shows its own SLA target when active groups agree.
  const isLatencyLane = lane.id === 'latency' || lane.id === 'p50' || lane.id === 'p90' || lane.id === 'p95' || lane.id === 'p99'
  const showSubsetSla = transactionScoped || (filterMode && filterIsSubset)
  const singleTxTarget = showSubsetSla && isLatencyLane && transactions?.length === 1
    ? resolveTransactionSlaTooltipSummary(transactions[0], slaPoliciesByGroup, slaResults)
    : undefined
  const slaBreachBudget = lane.id === 'slaMisses'
    ? resolveSharedSlaBreachBudgetPct(
        showSubsetSla ? (transactions ?? []) : slaTransactionNames,
        slaPoliciesByGroup,
        slaResults,
      )
    : undefined
  const sla = !wholeRunScope
    ? undefined
    : lane.id === 'latency' || lane.id === 'p95'
      ? goalConfig?.p95_latency_ms
      : lane.id === 'errors'
        ? goalConfig?.max_error_pct
        : undefined
  const scopeLabel = !filterMode
    ? transactionScoped
      ? 'Selected transactions'
      : 'Whole run'
    : hasPerTxSeries
      ? filterIsSubset
        ? 'Selected items'
        : countBasis === 'requests'
          ? 'By request'
          : 'By transaction'
      : hasPerGroupSeries
        ? filterIsSubset
          ? 'Selected groups'
          : 'By group'
        : 'Whole run'
  return (
    <div className="run-report-timeline-lane" data-lane={lane.id}>
      <div className="run-report-lane-label">
        <strong>{lane.title}</strong>
        <span>
          {lane.unit} · {wholeRunScope && !hasPerTxSeries && countBasis && timelineLaneCounts(lane) ? `${countBasisLabel(countBasis)} · ` : ''}{scopeLabel}
        </span>
        <button
          className="btn btn-sm btn-ghost"
          type="button"
          aria-label={`Remove ${lane.title} graph`}
          onClick={() => onRemove(lane.id)}
        >
          Remove
        </button>
      </div>
      <div className="run-report-lane-chart" ref={chartRef}>
        {series.length === 0 ? (
          <p className="run-report-timeline-empty">
            {showSubsetSla
              ? 'No recorded values for the selected transactions in this window.'
              : 'No recorded values in this window.'}
          </p>
        ) : (
          <>
            <SeriesChartExport id={`timeline-${lane.id}`} title={lane.title} rows={chartRows} axes={exportAxes} series={series.map(item => ({ key: item.key, label: item.name, unit: lane.unit }))} context={{ time_axis: timeAxisContext, elapsed_from_utc: timeAxisContext ? new Date(origin!).toISOString() : undefined, run_id: runId, baseline_id: showBaseline && wholeRunScope ? baselineId : undefined, scope: showSubsetSla ? transactions : "Whole run", baseline_visible: showBaseline && wholeRunScope, sla, breach_windows: wholeRunScope ? breachWindows : undefined }}><ResponsiveContainer width="100%" height={138}>
               <ComposedChart data={chartRows} syncId={syncId} syncMethod={nearestTimelineTick} margin={{ top: 14, right: 24, bottom: 8, left: 4 }}>
                <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
                <XAxis dataKey={timed ? 'timestampMs' : 'time'} type={timed ? 'number' : 'category'} domain={timed ? [data[0].timestampMs!, data[data.length - 1].timestampMs!] : undefined} tickFormatter={timed ? tickLabel : undefined} stroke="var(--text-muted)" fontSize={11} minTickGap={28} />
                <YAxis stroke="var(--text-muted)" fontSize={11} width={48} domain={lane.id === 'slaMisses' ? [0, 100] : [0, 'auto']} />
                <Tooltip
                  labelFormatter={value => timed ? reportTime(Number(value), 'hover', { origin }) : String(value)}
                  formatter={(value, name) => [
                    typeof value === 'number' && Number.isFinite(value)
                      // A rate is rounded as the tables round it: a small one is not zero on hover.
                      ? lane.unit === '/s' ? formatMetric('throughput', value) : `${value.toFixed(lane.unit === '%' ? 2 : 1)} ${lane.unit}`
                      : MISSING_VALUE,
                    String(name),
                  ]}
                  contentStyle={chartTooltipContentStyle}
                  labelStyle={chartTooltipLabelStyle}
                />
                {(!filterMode ? transactions === undefined : !filterIsSubset) &&
                  breachWindows.map((window) => (
                    <ReferenceArea
                      key={`${window.start}-${window.end}`}
                      x1={window.start}
                      x2={window.end}
                      fill="var(--danger)"
                      fillOpacity={0.08}
                      strokeOpacity={0}
                    />
                  ))}
                {overlayBands.map(({ overlay, x1, x2 }) => x2 !== undefined && x2 !== x1 ? (
                  <ReferenceArea
                    key={`overlay-${overlay.id}`}
                    x1={x1}
                    x2={x2}
                    fill={OVERLAY_COLORS[overlay.tone]}
                    fillOpacity={overlay.kind === 'validity' ? 0.12 : 0.1}
                    stroke={OVERLAY_COLORS[overlay.tone]}
                    strokeOpacity={0.35}
                    strokeDasharray={overlay.kind === 'validity' ? '1 3' : undefined}
                  />
                ) : (
                  <ReferenceLine key={`overlay-${overlay.id}`} x={x1} stroke={OVERLAY_COLORS[overlay.tone]} strokeDasharray={overlay.kind === 'phase' ? '5 4' : undefined} />
                ))}
                {annotationMarkers(annotations, data, timed).map((marker) => (
                  <ReferenceLine
                    key={`annotation-${marker.id}`}
                    x={marker.x}
                    stroke="var(--accent-text)"
                    strokeDasharray="2 3"
                    label={{ value: marker.label, position: 'insideTopLeft', fill: 'var(--text-secondary)', fontSize: 10 }}
                  />
                ))}
                {typeof sla === 'number' && (
                  <ReferenceLine
                    y={sla}
                    stroke="var(--danger)"
                    strokeDasharray="4 3"
                    label={{
                      value: lane.id === 'errors' ? 'Error SLA' : 'P95 SLA',
                      fill: 'var(--danger)',
                      fontSize: 11,
                    }}
                  />
                )}
                {slaBreachBudget && (
                  <ReferenceLine
                    y={slaBreachBudget.maxMissPct}
                    stroke="var(--warning)"
                    strokeDasharray="4 3"
                    ifOverflow="extendDomain"
                    label={{
                      value: `Budget (${formatFixed(slaBreachBudget.maxMissPct, slaBreachBudget.maxMissPct % 1 === 0 ? 0 : 2)}%)`,
                      fill: 'var(--text-secondary)',
                      fontSize: 11,
                    }}
                  />
                )}
                {singleTxTarget && (
                  <ReferenceLine
                    y={singleTxTarget.thresholdMs}
                    stroke="var(--warning)"
                    strokeDasharray="4 3"
                    ifOverflow="extendDomain"
                    label={{
                      value: `SLA ≤ ${singleTxTarget.thresholdMs.toLocaleString()} ms`,
                      fill: 'var(--text-secondary)',
                      fontSize: 11,
                    }}
                  />
                )}
                {series.map((item) =>
                  stacked ? (
                    <Area
                      key={item.key}
                      type="linear"
                      dataKey={item.key}
                      name={item.name}
                      stackId={`${lane.id}-stack`}
                      stroke={item.color}
                      fill={item.color}
                      fillOpacity={0.55}
                      connectNulls={false}
                      isAnimationActive={false}
                    />
                  ) : item.key === 'vusers' ? (
                    <Area
                      key={item.key}
                      type="linear"
                      dataKey={item.key}
                      name={item.name}
                      stroke={item.color}
                      fill={item.color}
                      fillOpacity={0.18}
                      dot={singlePoints.has(item.key) ? { r: 2.5, fill: item.color, strokeWidth: 0 } : false}
                      connectNulls
                      isAnimationActive={false}
                    />
                  ) : (
                    <Line
                      key={item.key}
                      type="linear"
                      dataKey={item.key}
                      name={item.name}
                      stroke={item.color}
                      strokeDasharray={item.dash}
                      strokeWidth={2}
                      dot={singlePoints.has(item.key) ? { r: 2.5, fill: item.color, strokeWidth: 0 } : false}
                      connectNulls={!breaksAtGaps}
                      isAnimationActive={false}
                    />
                  ),
                )}
              </ComposedChart>
            </ResponsiveContainer></SeriesChartExport>
            <div className="run-report-timeline-legend" aria-label={`${lane.title} series`}>
              {series.map((item) => (
                <span key={item.key}>
                  <i style={{ borderColor: item.color, borderTopStyle: item.dash ? 'dashed' : 'solid' }} />
                  {item.name}
                  {averages && <> · interval mean {averages.get(item.key) === undefined ? MISSING_VALUE : `${averages.get(item.key)!.toFixed(1)} ${lane.unit}`}</>}
                </span>
              ))}
            </div>
            {unsplitNote && <p className="run-report-muted run-report-timeline-note" data-testid="timeline-unsplit-note">{UNSPLIT_INTERVALS_NOTE}</p>}
          </>
        )}
      </div>
    </div>
  )
})

// One track with a thumb for each end of the window. Each thumb is its own
// range input, so either end keeps keyboard and screen-reader control; a
// thumb stops at the other rather than passing it.
function TimelineWindowSlider({ data, startIndex, endIndex, label, onChange }: {
  data: MetricsHistoryPoint[]
  startIndex: number
  endIndex: number
  /** A sample's time as the axis shows it. */
  label: (point: MetricsHistoryPoint | undefined) => string | undefined
  onChange: (startIndex: number, endIndex: number) => void
}) {
  const max = data.length - 1
  const percent = (index: number) => (max > 0 ? (index / max) * 100 : 0)
  return (
    <div className="run-report-timeline-window" role="group" aria-label="Timeline window">
      <div className="run-report-timeline-window-labels">
        <span>Window start: {label(data[startIndex])}</span>
        <span>Window end: {label(data[endIndex])}</span>
      </div>
      <div
        className="run-report-timeline-window-range"
        style={{ '--window-start': `${percent(startIndex)}%`, '--window-end': `${percent(endIndex)}%` } as CSSProperties}
      >
        <div className="run-report-timeline-window-track" aria-hidden="true" />
        <input
          type="range"
          aria-label="Timeline window start"
          min={0}
          max={max}
          value={startIndex}
          aria-valuetext={label(data[startIndex])}
          // Where the thumbs meet, the start thumb sits on top in the right half
          // (more room to widen leftward) and the end thumb in the left half.
          data-raised={startIndex === endIndex && startIndex > max / 2 ? 'true' : undefined}
          onChange={(event) => onChange(Math.min(Number(event.target.value), endIndex), endIndex)}
        />
        <input
          type="range"
          aria-label="Timeline window end"
          min={0}
          max={max}
          value={endIndex}
          aria-valuetext={label(data[endIndex])}
          onChange={(event) => onChange(startIndex, Math.max(Number(event.target.value), startIndex))}
        />
      </div>
    </div>
  )
}

export default function SynchronizedTimeline({
  data,
  annotations,
  overlays,
  onOverlaySelect,
  goalConfig,
  loading,
  error,
  showBaseline,
  runId,
  baselineId,
  startedAt,
  slaPoliciesByGroup,
  slaResults,
  viewState,
  onViewStateChange,
  defaultGraphs: defaultGraphsProp,
  syncId = 'metrics',
  countBasis,
  breachWindows: serverWindows,
  hideWindowControls = false,
  filterTransactions,
  filterGroups,
  filterIsSubset = false,
  timeAxis: controlledTimeAxis,
  onTimeAxisChange,
}: Props) {
  const filterMode = filterTransactions !== undefined || filterGroups !== undefined
  const cappedFilterTransactions = useMemo(
    () => (filterTransactions ? filterTransactions.slice(0, MAX_TIMELINE_TRANSACTIONS) : undefined),
    [filterTransactions],
  )
  const cappedFilterGroups = useMemo(
    () => (filterGroups ? filterGroups.slice(0, MAX_TIMELINE_TRANSACTIONS) : undefined),
    [filterGroups],
  )
  const filterTruncatedCount =
    (filterTransactions?.length ?? 0) > MAX_TIMELINE_TRANSACTIONS ? filterTransactions!.length : 0
  const controlsId = useId()
  const [zoomState, dispatchZoom] = useReducer(timelineZoomReducer, initialTimelineZoomState)
  // Graphs and transaction scope live in the report's view state when the
  // page supplies it, and in this component otherwise.
  const controlled = viewState !== undefined
  const [localView, setLocalView] = useState<ReportViewState>({})
  const view = viewState ?? localView
  const latest = useRef({ view, controlled, onViewStateChange })
  latest.current = { view, controlled, onViewStateChange }
  const changeView = useCallback((change: ReportViewState) => {
    const next: ReportViewState = { ...latest.current.view, ...change }
    for (const key of Object.keys(next) as (keyof ReportViewState)[]) if (next[key] === undefined) delete next[key]
    // Two changes in one event build on each other.
    latest.current.view = next
    if (!latest.current.controlled) setLocalView(next)
    latest.current.onViewStateChange?.(change)
  }, [])
  const [userRemovedSlaLane, setUserRemovedSlaLane] = useState(false)
  const [localTimeAxis, setLocalTimeAxis] = useState<'elapsed' | 'clock'>('elapsed')
  const timeAxis = controlledTimeAxis ?? localTimeAxis
  const handleTimeAxisChange = (nextAxis: 'elapsed' | 'clock') => {
    setLocalTimeAxis(nextAxis)
    onTimeAxisChange?.(nextAxis)
  }
  const [panel, setPanel] = useState<'graphs' | 'transactions' | null>(null)
  const [graphSearch, setGraphSearch] = useState('')
  const [transactionSearch, setTransactionSearch] = useState('')
  const startIndex = Math.min(zoomState.window?.startIndex ?? 0, Math.max(0, data.length - 1))
  const endIndex = Math.min(zoomState.window?.endIndex ?? Math.max(0, data.length - 1), Math.max(0, data.length - 1))
  const windowData = useMemo(() => data.slice(startIndex, endIndex + 1), [data, startIndex, endIndex])
  const visibleData = useDeferredValue(windowData)
  const metricKeys = useMemo(() => timelineMetricKeys(data), [data])
  const visibleMetricKeys = useMemo(() => timelineMetricKeys(visibleData), [visibleData])
  const timed = useMemo(() => timelineTimeBounds(visibleData) !== null, [visibleData])
  // Elapsed time counts from the run start, or from the first sample when the start is unknown.
  const bounds = useMemo(() => timelineTimeBounds(data), [data])
  const startedTimestamp = startedAt ? Date.parse(startedAt) : Number.NaN
  const hasRunStart = Number.isFinite(startedTimestamp)
  const firstSample = useMemo(() => data.find(point => Number.isFinite(point.timestampMs))?.timestampMs, [data])
  const origin = hasRunStart ? startedTimestamp : firstSample
  const originLabel: TimelineOriginLabel = hasRunStart ? 'run start' : 'first sample'
  const clockAxis = timeAxis === 'clock'
  const sampleLabel = (point: MetricsHistoryPoint | undefined) =>
    bounds && point ? reportTime(point.timestampMs, 'axis', { origin, clock: clockAxis }) : point?.time
  // The server's windows (EX5.3) clipped to the zoom window; the samples'
  // own only for a report without them, or an untimed history.
  const breachWindows = useMemo<TimelineBreachWindow<string | number>[]>(() => {
    if (serverWindows && timed) {
      const summaries = visibleData.filter(point => point.resourceSampleOnly !== 1 && point.isGapBoundary !== 1 && Number.isFinite(point.timestampMs))
      return summaries.length ? clipBreachWindows(serverWindows, summaries[0].timestampMs!, summaries[summaries.length - 1].timestampMs!) : []
    }
    return buildBreachWindows(visibleData, goalConfig?.p95_latency_ms, goalConfig?.max_error_pct, point => timed ? point.timestampMs! : point.time)
  }, [goalConfig?.max_error_pct, goalConfig?.p95_latency_ms, serverWindows, visibleData, timed])
  const overlayBands = useMemo(() => timelineOverlayBands(overlays, visibleData, point => timed ? point.timestampMs! : point.time), [overlays, visibleData, timed])
  const transactionNames = useMemo(() => transactionChartSeriesNames(data), [data])
  const slaTransactionNames = useMemo(() => transactionChartSeriesNames(data, 'slaEligible'), [data])
  const hasSlaMissData = useMemo(() => {
    const slaGraph = TIMELINE_GRAPHS.find(graph => graph.id === 'slaMisses')
    return Boolean(slaGraph && graphHasData(slaGraph, metricKeys))
  }, [metricKeys])
  // With no graph choice made, a run with SLA misses shows them beside the defaults.
  // A caller's own defaults are taken as given.
  const defaultGraphSignature = defaultGraphsProp ? defaultGraphsProp.join('\n') : null
  const defaultGraphs = useMemo(
    () => defaultGraphSignature !== null ? (defaultGraphSignature ? defaultGraphSignature.split('\n') : []) : hasSlaMissData ? [...DEFAULT_TIMELINE_GRAPHS, 'slaMisses'] : DEFAULT_TIMELINE_GRAPHS,
    [defaultGraphSignature, hasSlaMissData],
  )
  // An id the catalog does not have (a link from another version) is not a graph.
  const visibleLanes = useMemo(() => new Set((view.graphs ?? defaultGraphs).filter(id => TIMELINE_GRAPHS.some(graph => graph.id === id))), [view.graphs, defaultGraphs])
  const visibleTransactions = useMemo(() => new Set(view.tx ?? []), [view.tx])
  const selectedOnly = Boolean(view.txOnly)
  // An address holds only so many characters of transaction names. When the
  // selection is shared and is longer, say how much of it a link carries.
  const linkedTransactions = linkedTransactionCount(view.tx)
  const linkCarriesFewer = (controlled || onViewStateChange !== undefined) && linkedTransactions < (view.tx?.length ?? 0)
  useEffect(() => {
    setUserRemovedSlaLane(false)
  }, [runId])
  // A local graph choice made before SLA misses were recorded still gains the
  // lane. A choice from the report's view state is taken as given, so a link
  // shows the graphs its sender saw.
  useEffect(() => {
    if (controlled || !hasSlaMissData || userRemovedSlaLane || defaultGraphSignature !== null) return
    setLocalView(current => {
      if (!current.graphs || current.graphs.includes('slaMisses') || current.graphs.length >= MAX_TIMELINE_GRAPHS) return current
      return { ...current, graphs: [...current.graphs, 'slaMisses'] }
    })
  }, [controlled, hasSlaMissData, userRemovedSlaLane, defaultGraphSignature])
  const selectedTransactions = useMemo(
    () => transactionNames.filter((name) => visibleTransactions.has(name)),
    [transactionNames, visibleTransactions],
  )
  const filteredTransactions = transactionNames.filter((name) =>
    name.toLocaleLowerCase().includes(transactionSearch.trim().toLocaleLowerCase()),
  )
  const filteredGraphs = TIMELINE_GRAPHS.filter((graph) =>
    `${graph.title} ${graph.group} ${graph.series.map((series) => series.name).join(' ')}`
      .toLocaleLowerCase()
      .includes(graphSearch.trim().toLocaleLowerCase()),
  )
  const toggleGraph = useCallback((id: string) => {
    const next = new Set((latest.current.view.graphs ?? defaultGraphs).filter(graph => TIMELINE_GRAPHS.some(known => known.id === graph)))
    if (next.has(id)) {
      next.delete(id)
      if (id === 'slaMisses') setUserRemovedSlaLane(true)
    } else if (next.size < MAX_TIMELINE_GRAPHS) {
      next.add(id)
      if (id === 'slaMisses') setUserRemovedSlaLane(false)
    } else return
    changeView({ graphs: TIMELINE_GRAPHS.filter(graph => next.has(graph.id)).map(graph => graph.id) })
  }, [changeView, defaultGraphs])
  const toggleTransaction = (name: string) => {
    const current = new Set(latest.current.view.tx ?? [])
    const next = new Set(transactionNames.filter((transaction) => current.has(transaction)))
    if (next.has(name)) next.delete(name)
    else if (next.size < MAX_TIMELINE_TRANSACTIONS) next.add(name)
    // In the order they are listed, so the first a link carries are the first shown.
    changeView({ tx: next.size ? transactionNames.filter((transaction) => next.has(transaction)) : undefined })
  }

  // The zoom window is this component's own, held as sample indices, so a drag
  // redraws the timeline and nothing else. It is shared, and remembered here,
  // as milliseconds from the run start, which only a fully timestamped history
  // can express.
  const zoomSync = useRef({
    /** The view state's window when last looked at. */
    seen: null as string | null,
    /** The window last placed or reported here, and its bounds. */
    current: null as string | null,
    from: undefined as number | undefined,
    to: undefined as number | undefined,
    /** Windows reported since the view state last agreed with this component. */
    reported: new Set<string>(),
    /** The history the sample indices were last placed on. */
    history: null as MetricsHistoryPoint[] | null,
  })
  const setZoomWindow = (nextStart: number, nextEnd: number) => {
    dispatchZoom({ type: 'set-window', startIndex: nextStart, endIndex: nextEnd, pointCount: data.length })
    if (!bounds || origin === undefined) return
    const last = data.length - 1
    const first = Math.max(0, Math.min(nextStart, nextEnd, last))
    const final = Math.min(last, Math.max(nextStart, nextEnd, 0))
    const whole = first === 0 && final === last
    const from = whole ? undefined : Math.round(data[first].timestampMs! - origin)
    const to = whole ? undefined : Math.round(data[final].timestampMs! - origin)
    const sync = zoomSync.current
    sync.current = zoomKey(from, to)
    sync.from = from
    sync.to = to
    sync.history = data
    // Back on the view state's own window, nothing reported is still on its way.
    if (sync.current === sync.seen) sync.reported.clear()
    else sync.reported.add(sync.current)
    changeView({ from, to })
  }
  const routeFrom = viewState?.from
  const routeTo = viewState?.to
  useEffect(() => {
    // A window is placed on the whole history, never on the part that has
    // arrived: summary and resource samples load separately and interleave,
    // so a sample index means a different moment once both are in.
    if (!controlled || loading || !bounds || origin === undefined) return
    const sync = zoomSync.current
    const key = zoomKey(routeFrom, routeTo)
    const newHistory = sync.history !== data
    sync.history = data
    let place = newHistory
    if (sync.seen !== key) {
      sync.seen = key
      if (sync.current === key) {
        sync.reported.clear()
      } else if (!sync.reported.has(key)) {
        // The view state names another window: an opened link. This
        // component's own report coming back is not one, and can be a step
        // behind while a drag goes on.
        sync.current = key
        sync.from = routeFrom
        sync.to = routeTo
        sync.reported.clear()
        place = true
      }
    }
    // The window is kept in milliseconds: a history that gained rows since it
    // was placed moves its sample indices, not the moments it shows.
    if (!place) return
    // A window that overlaps the recorded range is clamped to it; one that
    // misses it altogether (a link to another run's window) is the whole run.
    const from = sync.from === undefined ? bounds[0] : origin + sync.from
    const to = sync.to === undefined ? bounds[1] : origin + sync.to
    const placeable = (sync.from !== undefined || sync.to !== undefined) && from <= bounds[1] && to >= bounds[0]
    const window = placeable ? timelineTimeWindow(data, Math.max(Math.min(origin, bounds[0]), from), Math.min(bounds[1], to), origin) : null
    dispatchZoom(window ? { type: 'set-window', startIndex: window[0], endIndex: window[1], pointCount: data.length } : { type: 'reset' })
  }, [bounds, controlled, data, loading, origin, routeFrom, routeTo])

  const toolbarWrapRef = useRef<HTMLDivElement | null>(null)
  const graphsBtnRef = useRef<HTMLButtonElement | null>(null)
  const transactionsBtnRef = useRef<HTMLButtonElement | null>(null)
  useEffect(() => {
    if (!panel) return undefined
    const activePanel = panel
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setPanel(null)
        const trigger = activePanel === 'graphs' ? graphsBtnRef.current : transactionsBtnRef.current
        trigger?.focus()
      }
    }
    const handlePointerDown = (event: MouseEvent) => {
      if (toolbarWrapRef.current && event.target instanceof Node && !toolbarWrapRef.current.contains(event.target)) {
        setPanel(null)
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    document.addEventListener('mousedown', handlePointerDown)
    return () => {
      document.removeEventListener('keydown', handleKeyDown)
      document.removeEventListener('mousedown', handlePointerDown)
    }
  }, [panel])

  if (loading)
    return (
      <section className="run-report-panel run-report-timeline">
        <LoadingState what="timeline" inline />
      </section>
    )
  if (error)
    return (
      <section className="run-report-panel run-report-timeline">
        <p className="run-report-error">{error}</p>
      </section>
    )
  if (data.length === 0)
    return (
      <section className="run-report-panel run-report-timeline">
        <p>No interval summary history is available for this run.</p>
      </section>
    )

  return (
    <section className="run-report-panel run-report-timeline" aria-label="Synchronized run timeline" data-help-topic="timeline">
      <div className="run-report-section-heading run-report-timeline-header-compact">
        <div className="field-label-with-help">
          <h2>Synchronized timeline</h2>
          <FieldHelpTip label="About synchronized timeline sampling">
            Compare performance and resource signals on a shared hover and zoom window. Detail adapts to graph width and preserves observed peaks and troughs. Performance lines break where the run measured nothing: an interval with no completed response has no response time or error rate, and an interval telemetry lost is a gap, not a zero. Resource lines connect the samples the generators reported.{countBasis ? ` Throughput and error rate count ${countBasisLabel(countBasis, 'sentence')}, as the population above.` : ''}
          </FieldHelpTip>
        </div>
        <div ref={toolbarWrapRef} className="run-report-timeline-toolbar-wrap">
          <div className="run-report-timeline-toolbar" aria-label="Timeline display controls">
            <button
              ref={graphsBtnRef}
              className="btn btn-sm btn-secondary"
              type="button"
              aria-expanded={panel === 'graphs'}
              aria-controls={`${controlsId}-graphs`}
              onClick={() => setPanel(panel === 'graphs' ? null : 'graphs')}
            >
              Graphs{' '}
              <span className="run-report-timeline-count">
                {visibleLanes.size} / {MAX_TIMELINE_GRAPHS}
              </span>{' '}
              <span aria-hidden="true">⌄</span>
            </button>
            {!hideWindowControls && (
              <button
                ref={transactionsBtnRef}
                className="btn btn-sm btn-secondary"
                type="button"
                aria-expanded={panel === 'transactions'}
                aria-controls={`${controlsId}-transactions`}
                onClick={() => setPanel(panel === 'transactions' ? null : 'transactions')}
              >
                Transactions{' '}
                <span className="run-report-timeline-count">
                  {selectedOnly ? `${selectedTransactions.length} selected` : 'Whole run'}
                </span>{' '}
                <span aria-hidden="true">⌄</span>
              </button>
            )}
            {zoomState.window && (
              <button className="btn btn-sm btn-secondary" type="button" onClick={() => setZoomWindow(0, data.length - 1)}>
                Reset zoom
              </button>
            )}
            {timed && origin !== undefined && (
              <SegmentedControl<'elapsed' | 'clock'>
                ariaLabel="Time axis"
                value={timeAxis}
                onChange={handleTimeAxisChange}
                options={[
                  { value: 'elapsed', label: 'Elapsed time', title: `Time since ${originLabel}` },
                  { value: 'clock', label: `Clock time (${reportTimeZone(origin)})`, title: 'Your local time' },
                ]}
              />
            )}
          </div>
          {panel === 'graphs' && (
        <div
          id={`${controlsId}-graphs`}
          className="run-report-timeline-picker"
          role="region"
          aria-label="Graph catalog"
        >
          <div className="run-report-timeline-picker-heading">
            <div>
              <h3>Choose graphs</h3>
              <p className="run-report-muted" role="status">
                {visibleLanes.size} of {MAX_TIMELINE_GRAPHS} displayed.{' '}
                {visibleLanes.size === MAX_TIMELINE_GRAPHS
                  ? 'Remove a graph to add another.'
                  : 'Choose up to six to keep the timeline readable.'}
              </p>
            </div>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => {
                setUserRemovedSlaLane(false)
                changeView({ graphs: undefined })
              }}
            >
              Restore defaults
            </button>
          </div>
          <label className="run-report-timeline-search">
            Search graphs
            <input
              type="search" autoComplete="off"
              value={graphSearch}
              onChange={(event) => setGraphSearch(event.target.value)}
              placeholder="Search by name or metric"
            />
          </label>
          <div className="run-report-timeline-catalog">
            {(['Performance', 'Resources', 'Diagnostics'] as const).map((group) => {
              const graphs = filteredGraphs.filter((graph) => graph.group === group)
              return (
                graphs.length > 0 && (
                  <fieldset key={group}>
                    <legend>{group}</legend>
                    {graphs.map((graph) => {
                      const checked = visibleLanes.has(graph.id)
                      const available = graphHasData(
                        graph,
                        metricKeys,
                        filterMode
                          ? (cappedFilterTransactions ?? [])
                          : selectedOnly && selectedTransactions.length > 0
                            ? selectedTransactions
                            : undefined,
                        filterMode ? (cappedFilterGroups ?? []) : undefined,
                      )
                      return (
                        <label key={graph.id} className="run-report-timeline-option">
                          <input
                            type="checkbox"
                            aria-label={graph.title}
                            checked={checked}
                            disabled={!checked && (!available || visibleLanes.size >= MAX_TIMELINE_GRAPHS)}
                            onChange={() => toggleGraph(graph.id)}
                          />
                          <span>
                            {graph.title}
                            <small>
                              {!available
                                ? 'No recorded data for this scope'
                                : graphSupportsTransactions(graph)
                                  ? `${graph.unit} · Transaction filter supported`
                                  : `${graph.unit} · Whole run`}
                            </small>
                          </span>
                        </label>
                      )
                    })}
                  </fieldset>
                )
              )
            })}
            {filteredGraphs.length === 0 && <p className="run-report-muted">No graphs match your search.</p>}
          </div>
        </div>
      )}
      {!hideWindowControls && panel === 'transactions' && (
        <div
          id={`${controlsId}-transactions`}
          className="run-report-timeline-picker"
          role="region"
          aria-label="Transaction filter"
        >
          <div className="run-report-timeline-picker-heading">
            <div>
              <h3>Transaction scope</h3>
              <p className="run-report-muted">
                Filter throughput, response times, and error rate. VUsers, resources, and diagnostics remain whole-run
                context.
              </p>
            </div>
          </div>
          <label className="run-report-timeline-search">
            Display
            <select
              value={selectedOnly ? 'selected' : 'all'}
              onChange={(event) => changeView({ txOnly: event.target.value === 'selected' ? true : undefined })}
            >
              <option value="all">Whole run</option>
              <option value="selected" disabled={transactionNames.length === 0}>
                Selected transactions only
              </option>
            </select>
          </label>
          {transactionNames.length === 0 ? (
            <p className="run-report-muted">
              This run has no recorded transaction-level timeline data. Whole-run graphs are still available.
            </p>
          ) : (
            selectedOnly && (
              <>
                <label className="run-report-timeline-search">
                  Search transactions
                  <input
                    type="search" autoComplete="off"
                    value={transactionSearch}
                    onChange={(event) => setTransactionSearch(event.target.value)}
                    placeholder="Find a transaction"
                  />
                </label>
                <div className="run-report-timeline-picker-heading">
                  <span className="run-report-muted" role="status">
                    {selectedTransactions.length} / {MAX_TIMELINE_TRANSACTIONS} selected. Whole-run performance lines,
                    baselines, and SLA bands are hidden.
                  </span>
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => changeView({ tx: undefined })}
                  >
                    Clear selection
                  </button>
                </div>
                <div className="run-report-transaction-options" aria-label="Transaction selection">
                  {filteredTransactions.map((name) => (
                    <label key={name} className="run-report-timeline-option">
                      <input
                        type="checkbox"
                        checked={visibleTransactions.has(name)}
                        disabled={
                          !visibleTransactions.has(name) && selectedTransactions.length >= MAX_TIMELINE_TRANSACTIONS
                        }
                        onChange={() => toggleTransaction(name)}
                      />
                      <span>{name}</span>
                    </label>
                  ))}
                  {filteredTransactions.length === 0 && (
                    <p className="run-report-muted">No transactions match your search.</p>
                  )}
                </div>
              </>
            )
          )}
        </div>
      )}
      </div>
      </div>
      {selectedOnly && (
        <p className="run-report-timeline-scope" role="status">
          {selectedTransactions.length
            ? `Showing only: ${selectedTransactions.join(', ')}. VUsers, resources, and diagnostics show the whole run.${linkCarriesFewer ? ` A link to this view carries the first ${linkedTransactions} of them: the names are longer than an address can hold.` : ''}`
            : 'No transactions selected. Choose transactions in the filter to display their performance.'}
        </p>
      )}
      {filterMode && filterTruncatedCount > 0 && (
        <p className="run-report-timeline-scope" role="status">
          Showing top {MAX_TIMELINE_TRANSACTIONS} of {filterTruncatedCount} items in filter on timeline.
        </p>
      )}
      {!hideWindowControls && data.length > 1 && (
        <div className="run-report-timeline-window-bar">
          <TimelineWindowSlider
            data={data}
            startIndex={startIndex}
            endIndex={endIndex}
            label={sampleLabel}
            onChange={setZoomWindow}
          />
          <details className="run-report-timeline-range-details">
            <summary>Exact time range</summary>
            <TimelineTimeRange data={data} startIndex={startIndex} endIndex={endIndex} startedAt={startedAt} onChange={setZoomWindow} />
          </details>
        </div>
      )}
      <div className="run-report-timeline-stack">
        {TIMELINE_GRAPHS.filter((lane) => visibleLanes.has(lane.id)).map((lane) => (
          <LaneChart
            key={lane.id}
            lane={lane}
            data={visibleData}
            timed={timed}
            origin={origin}
            originLabel={originLabel}
            clockAxis={clockAxis}
            metricKeys={visibleMetricKeys}
            goalConfig={goalConfig}
            breachWindows={breachWindows}
            showBaseline={showBaseline}
            transactions={filterMode ? (cappedFilterTransactions ?? []) : (selectedOnly ? selectedTransactions : undefined)}
            groups={filterMode ? (cappedFilterGroups ?? []) : undefined}
            filterMode={filterMode}
            filterIsSubset={filterIsSubset}
            onRemove={toggleGraph}
            runId={runId}
            baselineId={baselineId}
            annotations={annotations}
            overlayBands={overlayBands}
            slaTransactionNames={slaTransactionNames}
            slaPoliciesByGroup={slaPoliciesByGroup}
            slaResults={slaResults}
            syncId={syncId}
            countBasis={countBasis}
          />
        ))}
        {visibleLanes.size === 0 && (
          <p className="run-report-muted">No graphs selected. Open Graphs to choose what to display.</p>
        )}
      </div>
      {overlayBands.length > 0 && (
        <ul className="run-report-timeline-overlays" aria-label="Root-cause markers">
          {overlayBands.map(({ overlay }) => (
            <li key={overlay.id} data-kind={overlay.kind}>
              <i style={{ borderColor: OVERLAY_COLORS[overlay.tone], borderTopStyle: overlay.kind === 'phase' ? 'dashed' : 'solid' }} aria-hidden="true" />
              {onOverlaySelect && overlay.ref
                ? <button type="button" className="btn btn-sm btn-ghost" onClick={() => onOverlaySelect(overlay)}>{overlay.label}</button>
                : <span>{overlay.label}</span>}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
