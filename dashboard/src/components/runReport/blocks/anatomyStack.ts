import {
  ANATOMY_SEGMENT_LABELS,
  ANATOMY_SEGMENT_ORDER,
  anatomyStackRows,
  anatomyTruncationCaption,
  networkPhasesFallbackBar,
  type AnatomyStackBar,
} from '../charts/anatomyStackModel'
import { formatAnatomyMs } from '../timeAnatomyModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotTable, truncationNote } from './stageCapture'
import { pickSelectedTransactionView, selectedTransactionFromDefinition, selectedTransactionToDefinition, type SelectedTransactionView } from './timeErrorsView'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotColumn } from './types'

/**
 * The stacked time anatomy (card.anatomy_stack, PT2.9). The card is a list
 * of small HTML rows each holding a tiny bar, not one chart, so the block is
 * its table view: one row per script transaction with the phases in the
 * card's labels. The card's "Average" / "Tail vs median" switch has no
 * catalog view key, so both are captured: the averages, and the tail beside
 * the median when the anatomy split any tail. The view's transaction is the
 * one selected on the page, marked in the table.
 */
export type AnatomyStackBlockView = SelectedTransactionView

const TITLE = 'Where the time goes, per transaction'
const FALLBACK_NAME = 'All requests, to the first byte'

type Row = { name: string; band?: 'Median' | 'Tail' } & AnatomyStackBar

function tableFor(rows: readonly Row[], banded: boolean, caption: string) {
  const present = ANATOMY_SEGMENT_ORDER.filter(phase => rows.some(row => row.segments.some(segment => segment.phase === phase)))
  const columns: SnapshotColumn[] = [
    { label: 'Transaction' },
    ...(banded ? [{ label: 'Band' }] : []),
    { label: 'Total', numeric: true },
    ...present.map(phase => ({ label: ANATOMY_SEGMENT_LABELS[phase], numeric: true })),
    { label: 'In parallel', numeric: true },
  ]
  const cells = rows.map(row => [
    row.name,
    ...(banded ? [row.band ?? ''] : []),
    formatAnatomyMs(row.totalMs),
    ...present.map(phase => formatAnatomyMs(row.segments.find(segment => segment.phase === phase)?.ms ?? 0)),
    row.overlapMs > 0 ? formatAnatomyMs(row.overlapMs) : '—',
  ])
  return snapshotTable(columns, cells, { caption })
}

export function anatomyStackAvailable(ctx: Pick<BlockContext, 'report' | 'chartCollapse'>): boolean {
  return anatomyStackRows(ctx.report?.time_anatomy, ctx.chartCollapse).length > 0 || networkPhasesFallbackBar(ctx.report?.network_phases?.overall) !== null
}

export async function snapshotAnatomyStack(ctx: BlockContext, view: AnatomyStackBlockView): Promise<Omit<BlockSnapshot, 'ref'>> {
  const rows = anatomyStackRows(ctx.report?.time_anatomy, ctx.chartCollapse)
  const fallback = rows.length ? null : networkPhasesFallbackBar(ctx.report?.network_phases?.overall)
  if (!rows.length && !fallback) throw new Error('the run recorded no time anatomy or network phases')
  // The time anatomy is the slice's and holds only the selected items; the network phases only the slice's.
  const filtered = reportScope(ctx, { slice: true, items: !fallback })
  const notes: string[] = [...filtered.notes]
  const caption = anatomyTruncationCaption(ctx.report?.time_anatomy)
  if (caption) notes.push(caption)
  if (fallback) {
    notes.push('No per-transaction anatomy was recorded: one bar of every request\'s average time to the first byte, split into DNS, connect, TLS and server.')
    const { table } = tableFor([{ name: FALLBACK_NAME, ...fallback }], false, TITLE)
    return finishSnapshot({ scope: `${scopeLead(filtered.parts)} · every request`, tables: [table], notes })
  }
  // The page's selection, marked as the card marks its pressed row; the SLA mark as the card prints it.
  const label = (name: string, sla?: 'pass' | 'fail') => `${name}${sla === 'fail' ? ' · SLA failed' : ''}${name === view.selected ? ' (selected)' : ''}`
  const average = tableFor(rows.map(row => ({ ...row, name: label(row.name, row.slaStatus) })), false, `${TITLE}: average time, longest first`)
  const tailRows: Row[] = rows.flatMap(row => row.tail
    ? [{ name: label(row.name, row.slaStatus), band: 'Median' as const, ...row.tail.median }, { name: label(row.name, row.slaStatus), band: 'Tail' as const, ...row.tail.tail }]
    : [])
  const tail = tailRows.length ? tableFor(tailRows, true, `${TITLE}: the slowest 5% beside the median`) : { table: undefined, truncated: 0 }
  const truncated = average.truncated + tail.truncated
  if (truncated > 0) notes.push(truncationNote(REPORT_LIMITS.tableRows, truncated, 'in the card\'s CSV export'))
  if (view.selected && !rows.some(row => row.name === view.selected)) notes.push(`${view.selected} has no bar: the anatomy did not split it.`)
  const count = `${rows.length.toLocaleString('en-US')} transaction${rows.length === 1 ? '' : 's'}`
  return finishSnapshot({
    scope: `${scopeLead(filtered.parts)} · ${count}${view.selected ? ` · selected: ${view.selected}` : ''}`,
    tables: [average.table, tail.table],
    notes,
  })
}

export const anatomyStackBlock: ReportBlock<AnatomyStackBlockView> = {
  id: 'card.anatomy_stack',
  defaultView: {},
  pickView: pickSelectedTransactionView,
  toDefinitionView: view => selectedTransactionToDefinition(view),
  fromDefinitionView: selectedTransactionFromDefinition,
  available: anatomyStackAvailable,
  snapshot: (ctx, view) => snapshotAnatomyStack(ctx, view),
}
