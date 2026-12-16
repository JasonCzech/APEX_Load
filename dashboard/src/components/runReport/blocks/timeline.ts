import type { MetricsHistoryPoint } from '../../../types'
import { transactionChartSeriesNames } from '../../transactionChartSeries'
import type { ReportViewState } from '../reportViewState'
import { reportTimeZone, type TimelineCountBasis } from '../metricVocabulary'
import { graphSupportsTransactions, MAX_TIMELINE_TRANSACTIONS, TIMELINE_GRAPHS, timelineLaneCounts, timelineMetricKeys, type TimelineGraph } from '../timelineGraphModel'
import { resolveLaneSeries, type ResolvedLaneSeries } from '../timelineLaneSeries'
import { historyHasUnsplitIntervals, UNSPLIT_INTERVALS_NOTE } from '../timelinePopulationModel'
import { timelineTimeBounds, timelineTimeWindow } from '../timelineSampling'
import { computeLaneSummaryRows } from '../timelineSummaryModel'
import { captureFigure, FigureCaptureError, figureFrameLayout, type CaptureFigureOptions, type FigureLegendItem } from './captureFigure'
import { historyScope, scopeOrigin, selectionPhrase, timelineFilterProps, windowLead, type TimelineFilterProps } from './filterScope'
import { throwIfAborted, waitForStableStage } from './stageWait'
import {
  pickTimelineView,
  resolveTimelineView,
  timelineOrigin,
  timelineViewFromDefinition,
  timelineViewToDefinition,
  timelineWindowLabel,
  type TimelineBlockView,
} from './timelineView'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotFigure, type SnapshotOptions, type SnapshotTable } from './types'
import { clipText, orderNotes } from './snapshotText'

/** The chart surface of one lane: Recharts' surface, not a legend icon (also a surface). */
function laneChart(lane: Element): SVGSVGElement | undefined {
  return [...lane.querySelectorAll<SVGSVGElement>('.recharts-wrapper svg.recharts-surface')].find(svg => !svg.closest('.recharts-legend-wrapper'))
}

/** A lane's name with its unit ("P95 response time (ms)"), once when they are the same word ("VUsers"). */
export function laneHeading(lane: Pick<TimelineGraph, 'title' | 'unit'>): string {
  return !lane.unit || lane.unit.toLowerCase() === lane.title.toLowerCase() ? lane.title : `${lane.title} (${lane.unit})`
}

/** A lane's legend as the page draws it (series name, colour, dash), read from the stage. */
function laneLegend(lane: Element): FigureLegendItem[] {
  return [...lane.querySelectorAll<HTMLElement>('.run-report-timeline-legend > span')].map(span => {
    const swatch = span.querySelector<HTMLElement>('i')
    const style = swatch ? window.getComputedStyle(swatch) : undefined
    return {
      label: (span.textContent ?? '').trim(),
      color: style?.borderTopColor || swatch?.style.borderColor || '',
      dashed: (style?.borderTopStyle || swatch?.style.borderTopStyle) === 'dashed',
    }
  }).filter(item => item.label)
}

/** How a timeline's lanes pick their lines: the page's filter props, or the view's own transaction scope. */
export interface TimelineLaneScope {
  filter?: TimelineFilterProps
  showBaseline?: boolean
  /** The SLA-eligible transactions the SLA-miss lane draws (from the whole history, as the page). */
  slaTransactionNames?: readonly string[]
}

/** The series a lane draws for this view, as SynchronizedTimeline's LaneChart resolves and names them. */
function laneSeries(lane: TimelineGraph, view: ReportViewState, metricKeys: Set<string>, scope: TimelineLaneScope, basis?: TimelineCountBasis): ResolvedLaneSeries & { perEntity: boolean; wholeRun: boolean } {
  const filter = scope.filter
  const transactions = filter
    ? filter.filterTransactions.slice(0, MAX_TIMELINE_TRANSACTIONS)
    : view.txOnly ? (view.tx ?? []) : undefined
  const transactionScoped = !filter && transactions !== undefined && graphSupportsTransactions(lane)
  const resolved = resolveLaneSeries({
    lane,
    metricKeys,
    transactions,
    groups: filter ? filter.filterGroups.slice(0, MAX_TIMELINE_TRANSACTIONS) : undefined,
    filterMode: Boolean(filter),
    filterIsSubset: Boolean(filter?.filterIsSubset),
    transactionScoped,
    slaTransactionNames: scope.slaTransactionNames ?? [],
    showBaseline: scope.showBaseline,
    countBasis: basis,
  })
  return { ...resolved, perEntity: transactionScoped || Boolean(filter), wholeRun: filter ? !filter.filterIsSubset : !transactionScoped }
}

function windowPoints(history: readonly MetricsHistoryPoint[], view: ReportViewState, origin: number | undefined): MetricsHistoryPoint[] {
  if (origin === undefined || (view.from === undefined && view.to === undefined)) return [...history]
  const bounds = timelineTimeBounds(history)
  if (!bounds) return []
  const from = view.from !== undefined ? origin + view.from : bounds[0]
  const to = view.to !== undefined ? origin + view.to : bounds[1]
  const slice = timelineTimeWindow(history, from, to, origin)
  if (slice) return history.slice(slice[0], slice[1] + 1)
  return history.filter(point => typeof point.timestampMs === 'number' && point.timestampMs >= from && point.timestampMs <= to)
}

/**
 * Min, mean and max of each drawn series over the window, over the intervals
 * that measured it: an interval with no value (null: nothing measured, or a
 * lost interval) is not a 0, and Data points counts only the measured ones. The
 * series are the lines the lane draws: one per item or group in the page's
 * filter, the view's selected transactions, or the whole run's.
 */
export function timelineSummaryTable(lanes: readonly TimelineGraph[], view: ReportViewState, points: readonly MetricsHistoryPoint[], basis?: TimelineCountBasis, scope: TimelineLaneScope = {}): SnapshotTable | undefined {
  const rows: string[][] = []
  const metricKeys = timelineMetricKeys([...points])
  for (const lane of lanes) {
    const { series, perEntity } = laneSeries(lane, view, metricKeys, scope, basis)
    for (const row of computeLaneSummaryRows(series, perEntity, points)) {
      rows.push([laneHeading(lane), row.name, row.minText, row.meanText, row.maxText, row.samplesText].map(cell => clipText(cell, REPORT_LIMITS.cellBytes)))
      if (rows.length >= REPORT_LIMITS.tableRows) break
    }
    if (rows.length >= REPORT_LIMITS.tableRows) break
  }
  if (!rows.length) return undefined
  return {
    caption: 'Window summary',
    columns: [{ label: 'Graph' }, { label: 'Series' }, { label: 'Min', numeric: true }, { label: 'Mean', numeric: true }, { label: 'Max', numeric: true }, { label: 'Data points', numeric: true }],
    rows,
  }
}

/**
 * Builds one summary table per drawn lane, linked by `figure_id` so reports
 * render each chart's data table directly beneath its figure.
 */
export function timelineLaneTables(lanes: readonly TimelineGraph[], view: ReportViewState, points: readonly MetricsHistoryPoint[], basis?: TimelineCountBasis, scope: TimelineLaneScope = {}): SnapshotTable[] {
  const tables: SnapshotTable[] = []
  const metricKeys = timelineMetricKeys([...points])
  for (const lane of lanes) {
    if (tables.length >= REPORT_LIMITS.tablesPerBlock) break
    const { series, perEntity } = laneSeries(lane, view, metricKeys, scope, basis)
    const rows = computeLaneSummaryRows(series, perEntity, points)
      .slice(0, REPORT_LIMITS.tableRows)
      .map(row => [row.name, row.minText, row.meanText, row.maxText, row.samplesText].map(cell => clipText(cell, REPORT_LIMITS.cellBytes)))
    if (!rows.length) continue
    tables.push({
      figure_id: lane.id,
      caption: clipText(`${laneHeading(lane)} — Window summary`, REPORT_LIMITS.cellBytes),
      columns: [
        { label: 'Series' },
        { label: lane.unit ? `Min (${lane.unit})` : 'Min', numeric: true },
        { label: lane.unit ? `Mean (${lane.unit})` : 'Mean', numeric: true },
        { label: lane.unit ? `Max (${lane.unit})` : 'Max', numeric: true },
        { label: 'Data points', numeric: true },
      ],
      rows,
    })
  }
  return tables
}

/** The stage's lanes once every one has drawn its chart (or said it has no data); null while drawing. */
function readLanes(host: HTMLElement): string | null {
  const lanes = [...host.querySelectorAll<HTMLElement>('[data-lane]')]
  if (!lanes.length) {
    // A timeline with no lanes selected, or no history at all, has nothing to draw.
    const panel = host.querySelector('.run-report-timeline')
    return panel ? `none:${panel.textContent?.length ?? 0}` : null
  }
  const parts: string[] = []
  for (const lane of lanes) {
    const svg = laneChart(lane)
    if (svg) parts.push(`${lane.dataset.lane}:${svg.getAttribute('width')}:${svg.innerHTML.length}`)
    else if (lane.querySelector('.run-report-timeline-empty')) parts.push(`${lane.dataset.lane}:empty`)
    else return null
  }
  return parts.join('|')
}

/** Whose selection a timeline's lines follow, as the page draws that timeline. */
export type TimelineFilterSource = 'view' | 'page' | 'none'

/**
 * The page's filter props for a timeline block's view: card.timeline follows
 * its view's tx (the rail's selection when captured); the Errors timeline the
 * rail's own selection (its view holds none); the phases and generator
 * timelines draw no per-item lines on the page.
 */
export function timelineBlockFilter(ctx: Pick<BlockContext, 'filters'>, view: ReportViewState, source: TimelineFilterSource): { selected: readonly string[]; filter?: TimelineFilterProps } {
  const selected = source === 'page' ? (ctx.filters?.selected ?? []) : (view.tx ?? [])
  return { selected, filter: source === 'none' ? undefined : timelineFilterProps(ctx.filters, selected) }
}

export interface TimelineSnapshotOptions extends SnapshotOptions {
  /** Whose selection the lines follow (timelineBlockFilter); default 'view'. */
  filterFrom?: TimelineFilterSource
  /**
   * The stage draws the page's time axis (the Run Results timeline's Elapsed /
   * Clock time control); the section timelines keep their own elapsed axis.
   */
  pageTimeAxis?: boolean
  /** Test seam: how figures are captured. */
  capture?: typeof captureFigure
  rasterize?: CaptureFigureOptions['rasterize']
}

export async function snapshotTimeline(ctx: BlockContext, view: TimelineBlockView, host: HTMLElement | null, options: TimelineSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  if (!host) throw new Error('The timeline is captured from its stage.')
  const { view: resolved, notes } = resolveTimelineView(view, ctx.history, ctx.startedAt)
  // A window a definition cannot hold (one that ends at or before the run start) is drawn here but not saved.
  if (!view.steady && (view.from !== undefined || view.to !== undefined) && !timelineViewToDefinition(view, ctx.history, ctx.startedAt)?.window) {
    notes.push('This window cannot be saved with the report definition; a later render of it shows the whole run.')
  }
  await waitForStableStage(() => readLanes(host), { signal: options.signal })
  throwIfAborted(options.signal)
  const windowLabel = timelineWindowLabel(resolved, Boolean(view.steady))
  const filterFrom = options.filterFrom ?? 'view'
  const { selected, filter } = timelineBlockFilter(ctx, resolved, filterFrom)
  const laneScope: TimelineLaneScope = { filter, showBaseline: ctx.showBaseline, slaTransactionNames: transactionChartSeriesNames(ctx.history, 'slaEligible') }
  const selection = selected.length ? selectionPhrase(ctx, selected) : resolved.txOnly ? 'No transactions selected' : ''
  const railSelection = ctx.filters?.selected ?? []
  if (filterFrom === 'view' && ctx.filters && (selected.length !== railSelection.length || selected.some(name => !railSelection.includes(name)))) {
    notes.push('This block\'s transactions differ from the Filters rail\'s selection; its values come from the page\'s filtered history, so an item outside the rail\'s selection may have no line.')
  }
  if (filter && filter.filterTransactions.length > MAX_TIMELINE_TRANSACTIONS) {
    notes.push(`The timeline draws the first ${MAX_TIMELINE_TRANSACTIONS} of the ${filter.filterTransactions.length.toLocaleString('en-US')} items in the filter, as the page does.`)
  }
  // The VUsers range always narrows the page's history.
  const filterParts = historyScope(ctx, { items: false })
  // A clock axis is the viewer's zone: the scope says which, named at the
  // instant the page's control names it (the run start, else the first sample).
  const axis = options.pageTimeAxis && ctx.timeAxis === 'clock' ? `Clock time (${reportTimeZone(scopeOrigin(ctx) ?? Date.now(), ctx.timeZone)})` : ''
  const lanes = [...host.querySelectorAll<HTMLElement>('[data-lane]')]
  const capture = options.capture ?? captureFigure
  const figures: SnapshotFigure[] = []
  const drawn: TimelineGraph[] = []
  let budget = options.pixelBudget ?? REPORT_LIMITS.figurePixelsPerRequest
  for (const [index, element] of lanes.entries()) {
    throwIfAborted(options.signal)
    const lane = TIMELINE_GRAPHS.find(graph => graph.id === element.dataset.lane)
    if (!lane) continue
    const svg = laneChart(element)
    if (!svg) {
      notes.push(`${lane.title}: no recorded values in this window; left out.`)
      continue
    }
    if (figures.length >= REPORT_LIMITS.figuresPerBlock) {
      notes.push(`${lane.title}: a block holds at most ${REPORT_LIMITS.figuresPerBlock} figures; left out.`)
      continue
    }
    const heading = laneHeading(lane)
    const legend = laneLegend(element)
    const width = Number(svg.getAttribute('width')) || svg.getBoundingClientRect().width || 1
    // The framed figure's height: the heading and the legend as it will wrap (a long transaction legend can take several rows).
    const frame = figureFrameLayout(width, { heading, legend })
    const height = (Number(svg.getAttribute('height')) || svg.getBoundingClientRect().height || 1) + frame.headingHeight + frame.legendHeight
    // Share what is left of the request's pixel budget among the lanes still to draw.
    const scale = Math.min(2, Math.sqrt(Math.max(0, budget) / Math.max(1, lanes.length - index) / (width * height)))
    if (scale < 0.5) {
      notes.push(`${lane.title}: the report has no room for another figure; left out.`)
      continue
    }
    const scopeText = [windowLead(windowLabel, Boolean(filterParts.length || selection)), ...filterParts, selection].filter(Boolean).join(', ').toLowerCase()
    const alt = clipText(`${heading}, ${scopeText}${axis ? `, on ${axis.replace(/^Clock/, 'clock')}` : ''}${legend.length ? `. Series: ${legend.map(item => item.label).join(', ')}` : ''}.`, 1000)
    try {
      const figure = await capture(svg, { title: lane.title, alt, heading, legend }, { scale, rasterize: options.rasterize })
      budget -= figure.pngWidth * figure.pngHeight
      figures.push({ id: lane.id, title: heading, alt, width: figure.width, height: figure.height, png_b64: figure.png_b64 })
      drawn.push(lane)
    } catch (error) {
      // One lane the report cannot take (too detailed, too large) leaves the others.
      if (!(error instanceof FigureCaptureError)) throw error
      notes.push(`${lane.title}: ${error.message.replace(/\.$/, '')}; left out.`)
    }
  }
  const points = windowPoints(ctx.history, resolved, timelineOrigin(ctx.history, ctx.startedAt))
  const tables = timelineLaneTables(drawn, resolved, points, ctx.timelineBasis, laneScope)
  // As each lane says it: a whole-run count line over intervals that did not split their rows.
  if (ctx.timelineBasis === 'script' && historyHasUnsplitIntervals(points)) {
    const keys = timelineMetricKeys(points)
    if (drawn.some(lane => {
      const series = laneSeries(lane, resolved, keys, laneScope, ctx.timelineBasis)
      return series.wholeRun && !series.hasPerTxSeries && timelineLaneCounts(lane)
    })) notes.push(UNSPLIT_INTERVALS_NOTE)
  }
  if (!figures.length && !tables.length) {
    throw new Error(notes.length ? `nothing could be captured (${notes[0].replace(/\.$/, '')})` : 'the timeline had nothing to draw in this window')
  }
  return {
    // The window, then the VUsers range and the selection the lines follow.
    scope: clipText([windowLead(windowLabel, Boolean(filterParts.length || selection)), ...filterParts, selection, axis].filter(Boolean).join(' · '), REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    figures,
    tables,
    notes: orderNotes(notes).slice(0, REPORT_LIMITS.notesPerBlock).map(note => clipText(note, REPORT_LIMITS.noteBytes)),
  }
}

export const timelineBlock: ReportBlock<TimelineBlockView> = {
  id: 'card.timeline',
  defaultView: {},
  pickView: pickTimelineView,
  toDefinitionView: (view, ctx) => timelineViewToDefinition(view, ctx?.history, ctx?.startedAt),
  fromDefinitionView: timelineViewFromDefinition,
  available: ctx => ctx.history.length > 0,
  snapshot: (ctx, view, host, options) => snapshotTimeline(ctx, view, host, { ...options, pageTimeAxis: true }),
  loadStage: () => import('./TimelineStage'),
}
