import type { MetricsHistoryPoint } from '../../../types'
import { transactionChartSeriesKey } from '../../transactionChartSeries'
import type { ReportViewState } from '../reportViewState'
import type { TimelineCountBasis } from '../metricVocabulary'
import { graphSupportsTransactions, TIMELINE_GRAPHS, timelineLaneCounts, timelineSeriesName, type TimelineGraph } from '../timelineGraphModel'
import { historyHasUnsplitIntervals, scopedTransactionValue, UNSPLIT_INTERVALS_NOTE } from '../timelinePopulationModel'
import { captureFigure, FigureCaptureError, figureFrameLayout, type CaptureFigureOptions, type FigureLegendItem } from './captureFigure'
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
import { clipText } from './snapshotText'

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

/** The series a lane draws for this view (as SynchronizedTimeline's LaneChart picks them and names them). */
function laneSeries(lane: TimelineGraph, view: ReportViewState, basis?: TimelineCountBasis): Array<{ key: string; name: string }> {
  const scoped = view.txOnly === true && graphSupportsTransactions(lane)
  if (!scoped) return lane.series.map(item => ({ key: item.key, name: timelineSeriesName(item, basis) }))
  return lane.series.flatMap(item => item.transactionMetric
    ? (view.tx ?? []).map(name => ({ key: transactionChartSeriesKey(name, item.transactionMetric!), name: `${name} · ${item.name}` }))
    : [])
}

function windowPoints(history: readonly MetricsHistoryPoint[], view: ReportViewState, origin: number | undefined): MetricsHistoryPoint[] {
  if (origin === undefined || (view.from === undefined && view.to === undefined)) return [...history]
  const from = origin + (view.from ?? Number.NEGATIVE_INFINITY)
  const to = origin + (view.to ?? Number.POSITIVE_INFINITY)
  return history.filter(point => typeof point.timestampMs === 'number' && point.timestampMs >= from && point.timestampMs <= to)
}

function formatStat(value: number): string {
  return Math.abs(value) >= 100 ? Math.round(value).toLocaleString('en-US') : Number(value.toFixed(2)).toLocaleString('en-US')
}

/**
 * Min, mean and max of each drawn series over the window, over the intervals
 * that measured it: an interval with no value (null: nothing measured, or a
 * lost interval) is not a 0, and Samples counts only the measured ones.
 */
export function timelineSummaryTable(lanes: readonly TimelineGraph[], view: ReportViewState, points: readonly MetricsHistoryPoint[], basis?: TimelineCountBasis): SnapshotTable | undefined {
  const rows: string[][] = []
  for (const lane of lanes) {
    // A selected transaction is read as the scoped lane draws it: 0 where an
    // observed interval had no attempts of it.
    const scoped = view.txOnly === true && graphSupportsTransactions(lane)
    for (const series of laneSeries(lane, view, basis)) {
      const values = points.map(point => scoped ? scopedTransactionValue(point, series.key) : point[series.key]).filter((value): value is number => typeof value === 'number' && Number.isFinite(value))
      if (!values.length) continue
      const mean = values.reduce((sum, value) => sum + value, 0) / values.length
      rows.push([laneHeading(lane), series.name, formatStat(Math.min(...values)), formatStat(mean), formatStat(Math.max(...values)), values.length.toLocaleString('en-US')].map(cell => clipText(cell, REPORT_LIMITS.cellBytes)))
      if (rows.length >= REPORT_LIMITS.tableRows) break
    }
    if (rows.length >= REPORT_LIMITS.tableRows) break
  }
  if (!rows.length) return undefined
  return {
    caption: 'Window summary',
    columns: [{ label: 'Graph' }, { label: 'Series' }, { label: 'Min', numeric: true }, { label: 'Mean', numeric: true }, { label: 'Max', numeric: true }, { label: 'Samples', numeric: true }],
    rows,
  }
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

export interface TimelineSnapshotOptions extends SnapshotOptions {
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
  const scoped = resolved.txOnly === true
  const selection = scoped ? (resolved.tx?.length ? `Selected transactions: ${resolved.tx.join(', ')}` : 'No transactions selected') : ''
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
    const alt = clipText(`${heading}, ${windowLabel.toLowerCase()}${selection ? `, ${selection.toLowerCase()}` : ''}${legend.length ? `. Series: ${legend.map(item => item.label).join(', ')}` : ''}.`, 1000)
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
  const table = timelineSummaryTable(drawn, resolved, points, ctx.timelineBasis)
  if (ctx.timelineBasis === 'script' && !scoped && drawn.some(timelineLaneCounts) && historyHasUnsplitIntervals(points)) notes.push(UNSPLIT_INTERVALS_NOTE)
  if (!figures.length && !table) {
    throw new Error(notes.length ? `nothing could be captured (${notes[0].replace(/\.$/, '')})` : 'the timeline had nothing to draw in this window')
  }
  return {
    // The window, then the transaction scope when the timeline is narrowed to one.
    scope: clipText(selection ? `${windowLabel} · ${selection}` : windowLabel, REPORT_LIMITS.scopeBytes),
    captured_at: new Date().toISOString(),
    figures,
    tables: table ? [table] : [],
    notes: notes.slice(0, REPORT_LIMITS.notesPerBlock).map(note => clipText(note, REPORT_LIMITS.noteBytes)),
  }
}

export const timelineBlock: ReportBlock<TimelineBlockView> = {
  id: 'card.timeline',
  defaultView: {},
  pickView: pickTimelineView,
  toDefinitionView: (view, ctx) => timelineViewToDefinition(view, ctx?.history, ctx?.startedAt),
  fromDefinitionView: timelineViewFromDefinition,
  available: ctx => ctx.history.length > 0,
  snapshot: (ctx, view, host, options) => snapshotTimeline(ctx, view, host, options),
  loadStage: () => import('./TimelineStage'),
}
