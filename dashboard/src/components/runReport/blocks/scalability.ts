import { formatMetric, metricLabel } from '../metricVocabulary'
import { reportScalability, scalabilityMarks, scalabilityNote, scalabilityPoints } from '../charts/scalabilityCurveModel'
import { reportScope } from './filterScope'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, truncationNote, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, ReportBlockView } from './types'

/**
 * The scalability curve block (card.scalability): throughput and P95 per
 * load stage. `mode` is the card's chart / table toggle: the chart is a
 * figure with the curve's points under it, the table is the points alone.
 */
export interface ScalabilityBlockView {
  mode?: 'chart' | 'table'
}

/** The card's title (ScalabilityCurve). */
export const SCALABILITY_TITLE = 'Scalability: throughput and P95 by VUsers'

export function pickScalabilityView(raw: object | undefined): ScalabilityBlockView {
  const mode = (raw as { mode?: unknown } | undefined)?.mode
  // The chart is the default view: nothing to hold.
  return mode === 'table' ? { mode: 'table' } : {}
}

export async function snapshotScalability(ctx: BlockContext, view: ScalabilityBlockView, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const scalability = reportScalability(ctx.report)
  const points = scalabilityPoints(scalability)
  if (!scalability || !points.length) throw new Error('This run has no scalability curve.')
  const limit = typeof scalability.sla_ms === 'number' && scalability.sla_ms > 0 ? scalability.sla_ms : undefined
  const marks = scalabilityMarks(scalability)
  // The card's own table: VUsers, throughput, P95 (with its group) and the stage's kind.
  const { table, truncated } = snapshotTable(
    [{ label: metricLabel('vusers', 'column'), numeric: true }, { label: metricLabel('throughput', 'column'), numeric: true }, { label: metricLabel('p95', 'column'), numeric: true }, { label: 'Stage' }],
    points.map(point => [
      formatMetric('vusers', point.vusers),
      formatMetric('throughput', point.throughput, false),
      `${formatMetric('p95', point.p95, false)}${point.p95Group ? ` (${point.p95Group})` : ''}`,
      [point.partial && 'Partial', point.rampDown && 'Ramp-down'].filter(Boolean).join(', ') || 'Full',
    ]),
    { caption: SCALABILITY_TITLE },
  )
  // The load stages are the slice's; the selected items do not narrow them.
  const filtered = reportScope(ctx, { slice: true })
  const notes: string[] = [...filtered.notes]
  const note = scalabilityNote(points, scalability.throughput_basis)
  if (note) notes.push(note)
  if (truncated) notes.push(truncationNote(points.length - truncated, truncated))
  for (const mark of marks) if (mark.detail) notes.push(`${mark.label}: ${mark.detail}`)
  const facts = [
    ...marks.map(mark => snapshotFact(mark.kind === 'knee' ? 'Knee' : 'SLA crossed', mark.kind === 'knee' ? mark.label.replace(/^Knee (at )?/, '') : `${mark.vusers.toLocaleString('en-US')} VUsers`, mark.kind === 'sla' ? 'bad' : 'warn')),
    snapshotFact('P95 limit', limit !== undefined ? formatMetric('p95', limit) : 'None'),
  ]
  const description = `${SCALABILITY_TITLE}, ${points.length.toLocaleString('en-US')} load stage${points.length === 1 ? '' : 's'}${marks.length ? `. ${marks.map(mark => [mark.label, mark.detail].filter(Boolean).join(': ')).join('. ')}` : ''}.`
  const scope = `${filtered.parts.length ? `${filtered.parts.join(' · ')} · ` : ''}${points.length.toLocaleString('en-US')} load stage${points.length === 1 ? '' : 's'}${limit !== undefined ? ` · P95 limit ${formatMetric('p95', limit)}` : ''}`
  if (view.mode === 'table') return finishSnapshot({ scope: `${scope} · table`, facts, tables: [table], notes })
  if (!host) throw new Error('The scalability curve is captured from its stage.')
  const [svg] = await waitForStageCharts(host, 'svg.rr-chart-svg', options)
  // The card's legend is HTML beside the chart: the figure carries it.
  const stroke = (selector: string) => {
    const element = svg?.querySelector(selector)
    return element ? window.getComputedStyle(element).stroke || element.getAttribute('stroke') || '' : ''
  }
  const legend = [
    { label: `${metricLabel('throughput', 'axis')}, left`, color: stroke('path.rr-scalability-throughput') },
    { label: `${metricLabel('p95', 'axis')}, right`, color: stroke('path.rr-scalability-p95'), dashed: true },
    ...(limit !== undefined ? [{ label: `Limit ${formatMetric('p95', limit)}`, color: stroke('line.rr-chart-limit'), dashed: true }] : []),
  ]
  const captured = svg
    ? await captureStageFigures([{ svg, id: 'scalability', title: SCALABILITY_TITLE, alt: svg.getAttribute('aria-label') || description, legend }], options)
    : { figures: [], notes: ['The curve did not draw; its points are in the table.'] }
  return finishSnapshot({ scope, facts, figures: captured.figures, tables: [table], notes: [...captured.notes, ...notes] })
}

export const scalabilityBlock: ReportBlock<ScalabilityBlockView> = {
  id: 'card.scalability',
  defaultView: {},
  pickView: pickScalabilityView,
  toDefinitionView: view => view.mode === 'table' ? { mode: 'table' } : undefined,
  fromDefinitionView: (view: ReportBlockView | undefined) => pickScalabilityView(view),
  available: ctx => scalabilityPoints(reportScalability(ctx.report)).length > 0,
  snapshot: (ctx, view, host, options) => snapshotScalability(ctx, view, host, options),
  loadStage: () => import('./ScalabilityStage'),
}
