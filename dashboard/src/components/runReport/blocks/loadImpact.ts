import type { MetricsHistoryPoint } from '../../../types'
import { buildLoadImpactModel, formatLoadImpactValue, type LoadImpactModel } from '../../loadImpactModel'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import { historyScope, windowLead } from './filterScope'
import { loadImpactHistoryAvailable } from './availability'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView, SnapshotFact, SnapshotTable } from './types'
import { pickWindowView, resolveWindow, windowFromDefinition, windowHistory, windowToDefinition, type ResolvedWindow, type WindowView } from './verdictPerformanceWindow'

/**
 * The load impact block (card.load_impact): performance and resource
 * metrics averaged by active VUser load, from the recorded history (every
 * transaction row, as the page's heatmap reads it). The 3D view is never
 * drawn: the figure is the card's own 2D summary, the SVG its export uses
 * (hidden on the page), and the table is the heatmap's cells.
 */
export type LoadImpactBlockView = WindowView

export const LOAD_IMPACT_TITLE = 'Load impact'
export const LOAD_IMPACT_SUBTITLE = 'Archived performance and resource response grouped by active VUser load.'
export const LOAD_IMPACT_EMPTY = 'Load impact appears when archived interval summaries or resource samples include active VUser data.'

/** The recorded history (the page's recordedTimelineHistory) cut to the view's window. */
export function loadImpactPoints(ctx: Pick<BlockContext, 'recordedHistory' | 'startedAt'>, view: LoadImpactBlockView): { points: MetricsHistoryPoint[]; window: ResolvedWindow } {
  const recorded = ctx.recordedHistory ?? []
  const window = resolveWindow(view, recorded, ctx.startedAt)
  return { points: windowHistory(recorded, window), window }
}

const intervals = (count: number) => `${count.toLocaleString('en-US')} telemetry interval${count === 1 ? '' : 's'}`

/**
 * The card's matrix for a view (one row per metric, one column per load
 * point, each cell the interval mean) and the facts beside it; the parity
 * test compares these with the load_impact section's CSV.
 */
export function loadImpactTable(ctx: Pick<BlockContext, 'recordedHistory' | 'startedAt'>, view: LoadImpactBlockView): { model: LoadImpactModel; window: ResolvedWindow; table?: SnapshotTable; facts: SnapshotFact[] } {
  const { points, window } = loadImpactPoints(ctx, view)
  const model = buildLoadImpactModel(points)
  if (!model.rows.length || !model.buckets.length) throw new Error(`nothing to draw in this window (${LOAD_IMPACT_EMPTY.replace(/\.$/, '')})`)
  const rows = model.rows.map(row => [
    `${row.metric.label}${row.metric.unit ? ` (${row.metric.unit})` : ''}`,
    ...row.cells.map(cell => cell.sampleCount === 0 ? 'No telemetry intervals' : formatLoadImpactValue(cell.average, cell.metric.unit)),
  ])
  rows.push(['Telemetry intervals', ...model.buckets.map(bucket => bucket.sampleCount.toLocaleString('en-US'))])
  const { table } = snapshotTable([{ label: 'Metric' }, ...model.buckets.map(bucket => ({ label: bucket.label, numeric: true }))], rows, { caption: `${LOAD_IMPACT_TITLE}: interval means by VUser load` })
  const facts = [
    snapshotFact('Metrics', model.rows.length.toLocaleString('en-US')),
    snapshotFact('VUser load points', model.buckets.length.toLocaleString('en-US')),
    snapshotFact('Telemetry intervals', model.pointCount.toLocaleString('en-US')),
  ]
  return { model, window, table, facts }
}

export async function snapshotLoadImpact(ctx: BlockContext, view: LoadImpactBlockView, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const { model, window, table, facts } = loadImpactTable(ctx, view)
  const notes = [...window.notes]
  notes.push('Each metric uses its own observed range; cells are means of telemetry intervals, not pooled transaction percentiles. Resource metrics describe the load generators.')
  if (model.buckets.length === 1) notes.push('One observed load level: load sensitivity cannot be assessed from this run.')

  if (!host) throw new Error('Load impact is captured from its stage.')
  // The card's 2D summary SVG (drawn hidden for its SVG export); no 3D view is mounted.
  const [svg] = await waitForStageCharts(host, '.load-impact-card svg[viewBox][width][aria-hidden="true"]', options)
  const alt = `${LOAD_IMPACT_TITLE}, ${window.label.toLowerCase()}: ${model.rows.length.toLocaleString('en-US')} metrics by ${model.buckets.length.toLocaleString('en-US')} VUser load points (${model.buckets.map(bucket => bucket.label).join(', ')}), shaded by each metric's relative value; ${intervals(model.pointCount)}.`
  const captured = svg
    ? await captureStageFigures([{ svg, id: 'load-impact', title: LOAD_IMPACT_TITLE, alt }], options)
    : { figures: [], notes: [] }
  return finishSnapshot({
    // The recorded history: every row, narrowed by the VUsers range and the selection's groups.
    scope: [windowLead(window.label, historyScope(ctx, { items: false, groups: true }).length > 0), ...historyScope(ctx, { items: false, groups: true }), intervals(model.pointCount), 'every recorded row'].filter(Boolean).join(' · '),
    facts,
    figures: captured.figures,
    tables: [table],
    notes: [...captured.notes, ...notes],
  })
}

export const loadImpactBlock: ReportBlock<LoadImpactBlockView> = {
  id: 'card.load_impact',
  defaultView: {},
  pickView: pickWindowView,
  toDefinitionView: (view, ctx) => {
    const window = windowToDefinition(view, ctx?.recordedHistory ?? ctx?.history, ctx?.startedAt)
    return window ? { window } : undefined
  },
  fromDefinitionView: (view: ReportBlockView | undefined) => windowFromDefinition(view),
  available: ctx => loadImpactHistoryAvailable(ctx.recordedHistory),
  snapshot: (ctx, view, host, options) => snapshotLoadImpact(ctx, view, host, options),
  loadStage: () => import('./LoadImpactStage'),
}
