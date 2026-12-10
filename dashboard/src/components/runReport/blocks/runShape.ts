import type { GoalConfig, MetricsHistoryPoint } from '../../../types'
import { runShapeHistory, runShapePoints, runShapeStagesFromHistory, sustainedBreachWindows, type RunShapeMetric } from '../charts/runShapeModel'
import { formatElapsed, formatMetric, metricLabel } from '../metricVocabulary'
import type { TimelineBreachWindow } from '../runReportModel'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { historyScope, windowLead } from './filterScope'
import { runShapeHistoryAvailable } from './availability'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView } from './types'
import { pickWindowView, resolveWindow, windowFromDefinition, windowHistory, windowToDefinition, type ResolvedWindow, type WindowView } from './verdictPerformanceWindow'

/**
 * The run shape block (card.run_shape): VUsers and P95 (or error rate, for a
 * run judged on errors alone) as one strip, with the limit and the sustained
 * breach periods. Its view is a `window` of the run; the page's strip always
 * shows the whole run, so the page passes no view.
 */
export type RunShapeBlockView = WindowView

export interface RunShapeInputs {
  metric: RunShapeMetric
  metricId: 'p95' | 'errorRate'
  limit?: number
  window: ResolvedWindow
  history: MetricsHistoryPoint[]
  /** The sustained breach periods inside the window, epoch ms. */
  bands?: TimelineBreachWindow<number>[]
}

/** What the strip draws for this view: the metric and limit as RunShapeStrip picks them, the window's samples and bands. */
export function runShapeInputs(ctx: Pick<BlockContext, 'history' | 'startedAt' | 'goalConfig' | 'sustainedBreachWindows'>, view: RunShapeBlockView): RunShapeInputs {
  const goal: GoalConfig | undefined = ctx.goalConfig
  const slaMs = goal?.p95_latency_ms
  const errorLimitPct = goal?.max_error_pct
  const hasP95Limit = typeof slaMs === 'number' && slaMs > 0
  const hasErrorLimit = typeof errorLimitPct === 'number' && Number.isFinite(errorLimitPct)
  const errorOnly = !hasP95Limit && hasErrorLimit
  const metric: RunShapeMetric = errorOnly ? 'errorPct' : 'p95'
  const limit = errorOnly ? errorLimitPct : hasP95Limit ? slaMs : undefined
  const window = resolveWindow(view, ctx.history, ctx.startedAt)
  const history = windowHistory(ctx.history, window)
  const whole = window.from === undefined && window.to === undefined
  let bands = ctx.sustainedBreachWindows ? [...ctx.sustainedBreachWindows] : undefined
  if (bands && !whole && window.origin !== undefined) {
    // The report's periods, cut to the window.
    const from = window.origin + (window.from ?? Number.NEGATIVE_INFINITY)
    const to = window.origin + (window.to ?? Number.POSITIVE_INFINITY)
    bands = bands.filter(band => band.end >= from && band.start <= to).map(band => ({ ...band, start: Math.max(band.start, from), end: Math.min(band.end, to) }))
  }
  return { metric, metricId: errorOnly ? 'errorRate' : 'p95', limit, window, history, bands }
}

function stats(values: readonly number[]): [number, number, number] | undefined {
  if (!values.length) return undefined
  return [Math.min(...values), values.reduce((sum, value) => sum + value, 0) / values.length, Math.max(...values)]
}

export async function snapshotRunShape(ctx: BlockContext, view: RunShapeBlockView, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const inputs = runShapeInputs(ctx, view)
  const { metric, metricId, limit, window } = inputs
  const notes = [...window.notes]
  if (!runShapePoints(inputs.history, metric).length) throw new Error('the run shape has nothing to draw in this window')
  const bands = limit === undefined ? [] : inputs.bands ?? sustainedBreachWindows(inputs.history, metric, limit)
  const origin = typeof ctx.runStartMs === 'number' && Number.isFinite(ctx.runStartMs) ? ctx.runStartMs : runShapeHistory(inputs.history)[0]?.timestampMs ?? 0
  const metricName = metricLabel(metricId, 'sentence')
  const title = `Run shape: VUsers and ${metricName}`
  const limitText = limit === undefined ? `No ${metricName} limit` : `${metricLabel(metricId, 'tile')} limit ${formatMetric(metricId, limit)}`

  // Min, mean and max over the window's samples that measured each series (RunShapeStrip's points before sampling).
  const samples = runShapeHistory(inputs.history)
  const vusers = stats(samples.map(point => point.vusers).filter((value): value is number => typeof value === 'number' && Number.isFinite(value)))
  const measured = stats(samples.filter(point => point.isGapBoundary !== 1).map(point => point[metric]).filter((value): value is number => typeof value === 'number' && Number.isFinite(value)))
  const summaryRows: string[][] = []
  if (vusers) summaryRows.push([metricLabel('vusers', 'column'), ...vusers.map(value => formatMetric('vusers', value, false))])
  if (measured) summaryRows.push([metricLabel(metricId, 'column'), ...measured.map(value => formatMetric(metricId, value, false))])
  const summary = snapshotTable([{ label: 'Series' }, { label: 'Min', numeric: true }, { label: 'Mean', numeric: true }, { label: 'Max', numeric: true }], summaryRows, { caption: 'Window summary' }).table
  const breach = snapshotTable(
    [{ label: 'From' }, { label: 'To' }, { label: 'Duration' }],
    bands.map(band => [formatElapsed(band.start - origin), formatElapsed(band.end - origin), formatElapsed(band.end - band.start)]),
    { caption: `Sustained breaches: periods where ${metricName} stayed over the ${limit !== undefined ? formatMetric(metricId, limit) : ''} limit` },
  )
  if (breach.truncated) notes.push(truncationNote(bands.length - breach.truncated, breach.truncated))
  // The strip's line under the chart: the load levels its ticks mark.
  const first = samples[0]?.timestampMs ?? 0
  const last = samples[samples.length - 1]?.timestampMs ?? 0
  const levels = runShapeStagesFromHistory(inputs.history, ctx.runStartMs).filter(stage => stage.atMs > first && stage.atMs <= last)
  if (levels.length) notes.push(`Load levels: ${levels.slice(0, 12).map(stage => stage.label).join(' · ')}${levels.length > 12 ? ` · and ${(levels.length - 12).toLocaleString('en-US')} more` : ''}`)

  if (!host) throw new Error('The run shape is captured from its stage.')
  const [svg] = await waitForStageCharts(host, '.rr-run-shape svg.rr-chart-svg', options)
  const description = `${title}${limit === undefined ? '' : `, with the ${metricName} limit of ${formatMetric(metricId, limit)}. Bands mark sustained breaches: ${bands.length.toLocaleString('en-US')} period${bands.length === 1 ? '' : 's'} where ${metricName} stayed over the ${formatMetric(metricId, limit)} limit`}.`
  const fill = (selector: string, property: 'fill' | 'stroke') => {
    const element = svg?.querySelector(selector)
    return element ? globalThis.getComputedStyle(element)[property] || element.getAttribute(property) || '' : ''
  }
  const legend = [
    { label: metricLabel('vusers', 'tile'), color: fill('.rr-run-shape-vusers', 'fill') },
    { label: metricLabel(metricId, 'tile'), color: fill('.rr-run-shape-line', 'stroke') },
    ...(limit !== undefined ? [{ label: `Limit ${formatMetric(metricId, limit)}`, color: fill('.rr-chart-limit', 'stroke'), dashed: true }] : []),
    ...(bands.length ? [{ label: 'Sustained breach', color: fill('.rr-run-shape-band', 'fill') }] : []),
  ]
  const captured = svg
    ? await captureStageFigures([{ svg, id: 'run-shape', title, alt: `${description} ${window.label}.`, legend }], options)
    : { figures: [], notes: [] }
  return finishSnapshot({
    // The page's history: the VUsers range and the selected items narrow it.
    scope: [windowLead(window.label, historyScope(ctx).length > 0), ...historyScope(ctx), limitText].filter(Boolean).join(' · '),
    facts: [
      snapshotFact('Limit', limit !== undefined ? `${metricLabel(metricId, 'tile')} ${formatMetric(metricId, limit)}` : 'None'),
      ...(limit !== undefined ? [snapshotFact('Sustained breaches', bands.length.toLocaleString('en-US'), bands.length ? 'bad' : 'good')] : []),
      ...(vusers ? [snapshotFact('Peak VUsers', formatMetric('vusers', vusers[2]))] : []),
    ],
    figures: captured.figures,
    tables: [summary, breach.table],
    notes: [...captured.notes, ...notes],
  })
}

export const runShapeBlock: ReportBlock<RunShapeBlockView> = {
  id: 'card.run_shape',
  defaultView: {},
  pickView: pickWindowView,
  toDefinitionView: (view, ctx) => {
    const window = windowToDefinition(view, ctx?.history, ctx?.startedAt)
    return window ? { window } : undefined
  },
  fromDefinitionView: (view: ReportBlockView | undefined) => windowFromDefinition(view),
  available: ctx => runShapeHistoryAvailable(ctx.history),
  snapshot: (ctx, view, host, options) => snapshotRunShape(ctx, view, host, options),
  loadStage: () => import('./RunShapeStage'),
}
