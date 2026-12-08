import { constantPayloadSentence, formatKb, payloadSummary, type PayloadPoint } from '../charts/connectionPayloadModel'
import type { FigureLegendItem } from './captureFigure'
import { reportScope, scopeLead } from './filterScope'
import { captureStageFigures, finishSnapshot, snapshotFact, snapshotTable, waitForStageCharts, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFigure } from './types'

/**
 * The Message size card (card.payload, PT2.11): SOAP request and response
 * size over the run, with the envelope overhead. A varying payload is the
 * card's chart, captured from the stage, with each series' average, least and
 * most as a table under it; a payload that never changed is the card's one
 * sentence, as a fact. It has no view.
 */
export type PayloadBlockView = Record<string, never>

const TITLE = 'Message size'
const SERIES = [
  { key: 'request', label: 'Request', className: 'rr-payload-request' },
  { key: 'response', label: 'Response', className: 'rr-payload-response' },
  { key: 'overhead', label: 'Envelope overhead', className: 'rr-payload-overhead' },
] as const

/** The chart's legend as the stage draws it (swatch colours from the light palette). */
function stageLegend(host: HTMLElement, present: ReadonlySet<string>): FigureLegendItem[] {
  return SERIES.filter(item => present.has(item.key)).map(item => {
    const swatch = host.querySelector<HTMLElement>(`.rr-chart-legend .rr-chart-swatch.${item.className}`)
    const style = swatch ? window.getComputedStyle(swatch) : undefined
    return { label: item.label, color: style?.backgroundColor || '', dashed: item.key === 'overhead' }
  })
}

function summaryRows(points: readonly PayloadPoint[], averages: Record<'request' | 'response' | 'overhead', number | undefined>): string[][] {
  return SERIES.flatMap(item => {
    const values = points.map(point => point[item.key]).filter((value): value is number => value !== null)
    if (!values.length) return []
    return [[item.label, formatKb(averages[item.key]), formatKb(Math.min(...values)), formatKb(Math.max(...values)), values.length.toLocaleString('en-US')]]
  })
}

export function payloadAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return payloadSummary(ctx.report?.soap_payload_timeline).points.length > 0
}

export async function snapshotPayload(ctx: BlockContext, host: HTMLElement | null, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const summary = payloadSummary(ctx.report?.soap_payload_timeline)
  if (!summary.points.length) throw new Error('the run recorded no SOAP payload sizes')
  // The payload trend is the slice's; the selected items do not narrow it.
  const filtered = reportScope(ctx, { slice: true })
  const scope = `${scopeLead(filtered.parts)} · SOAP messages`
  if (summary.constant) return finishSnapshot({ scope, notes: filtered.notes, facts: [snapshotFact(TITLE, constantPayloadSentence(summary))] })
  const table = snapshotTable(
    [{ label: 'Series' }, { label: 'Average', numeric: true }, { label: 'Least', numeric: true }, { label: 'Most', numeric: true }, { label: 'Intervals', numeric: true }],
    summaryRows(summary.points, { request: summary.requestKb, response: summary.responseKb, overhead: summary.overheadKb }),
    { caption: `${TITLE} over the run` },
  ).table
  let figures: SnapshotFigure[] = []
  const notes: string[] = [...filtered.notes]
  if (host) {
    const [svg] = await waitForStageCharts(host, 'svg.rr-chart-svg', { ...options, empty: '.rr-payload-constant' })
    if (svg) {
      const present = new Set<string>(SERIES.filter(item => summary.points.some(point => point[item.key] !== null)).map(item => item.key))
      const captured = await captureStageFigures([{
        svg,
        id: 'payload-size',
        title: TITLE,
        // The chart's own description, as the page gives it to a screen reader.
        alt: svg.getAttribute('aria-label') || `${TITLE} over the run.`,
        legend: stageLegend(host, present),
      }], options)
      figures = captured.figures
      notes.push(...captured.notes)
    }
  }
  return finishSnapshot({ scope, figures, tables: [table], notes })
}

export const payloadBlock: ReportBlock<PayloadBlockView> = {
  id: 'card.payload',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: payloadAvailable,
  snapshot: (ctx, _view, host, options) => snapshotPayload(ctx, host, options),
  loadStage: () => import('./PayloadStage'),
}
