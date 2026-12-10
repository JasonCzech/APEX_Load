import type { RunArchiveAnatomyRequest, RunArchiveTimeAnatomy, RunArchiveTransactionAnatomy } from '../../../types/timeAnatomy'
import type { WaterfallNode } from '../../waterfall/types'
import { ANATOMY_STAT_STORAGE_KEY } from '../TransactionTimeAnatomy'
import {
  AGGREGATE_STATISTICS,
  ANATOMY_PHASE_LABELS,
  ANATOMY_PHASE_ORDER,
  EMPTY_TRANSACTIONS_COPY,
  STATISTIC_LABELS,
  UNSPLIT_ONLY_COPY,
  aggregateRoots,
  bandEstimateCopy,
  clampedNotice,
  compositionSentence,
  coverageNotices,
  defaultStatistic,
  formatAnatomyMs,
  formatCount,
  formatSignedMs,
  honestyNote,
  notJoinedCopy,
  othersRoot,
  pickAnatomyTransaction,
  rowsHaveOnlyUnsplit,
  selectionNote,
  tailBars,
  tailStatusCopy,
  truncationNotices,
  type AggregateStatistic,
  type AnatomyPhaseKey,
} from '../timeAnatomyModel'
import { reportScope, scopeLead } from './filterScope'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable } from './stageCapture'
import { pickSelectedTransactionView, selectedTransactionFromDefinition, selectedTransactionToDefinition, type SelectedTransactionView } from './timeErrorsView'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact, SnapshotTable } from './types'

/**
 * Where the time goes for one transaction (card.time_anatomy, R1-R3): the
 * duration, what the slowest 5% spend extra time on, and the aggregate
 * request breakdown. The breakdown is a waterfall of HTML rows and the tail a
 * list of HTML bars, so the block is tables and facts in the card's words.
 * Its view is the transaction: the page's selection when the card was added,
 * else the one the page has selected at capture, else the card's first.
 */
export type TimeAnatomyBlockView = SelectedTransactionView

/** The statistic the card's breakdown shows: the reader's stored choice, else the lens's default. */
export function anatomyStatistic(ctx: Pick<BlockContext, 'reportLens'>): AggregateStatistic {
  try {
    const stored = window.localStorage.getItem(ANATOMY_STAT_STORAGE_KEY)
    if (AGGREGATE_STATISTICS.includes(stored as AggregateStatistic)) return stored as AggregateStatistic
  } catch {
    // Storage is a convenience; the lens decides without it.
  }
  return defaultStatistic(ctx.reportLens ?? 'engineer')
}

/** Each phase's time in an aggregate row, from the same spans the card's waterfall draws. */
function phaseMs(node: WaterfallNode<RunArchiveAnatomyRequest>): Map<string, number> {
  const out = new Map<string, number>()
  for (const span of node.phases) out.set(span.key, (out.get(span.key) ?? 0) + Math.max(0, span.endMs - span.startMs))
  return out
}

/** The request breakdown at the statistic, as the card's waterfall lists it (backend order, Other requests last). */
export function requestBreakdownTable(entry: RunArchiveTransactionAnatomy, statistic: AggregateStatistic): { table?: SnapshotTable; total: number; truncated: number } {
  const others = othersRoot(entry, statistic)
  const roots = [...aggregateRoots(entry, statistic), ...(others ? [others] : [])]
  const spans = roots.map(phaseMs)
  const present: AnatomyPhaseKey[] = ANATOMY_PHASE_ORDER.filter(key => spans.some(span => (span.get(key) ?? 0) > 0))
  const columns = [
    { label: 'Request' },
    { label: 'Start (median offset)', numeric: true },
    ...present.map(key => ({ label: ANATOMY_PHASE_LABELS[key], numeric: true })),
    { label: `${STATISTIC_LABELS[statistic]} duration`, numeric: true },
    { label: 'Status' },
  ]
  const rows = roots.map((node, index) => [
    node.label,
    node.derived ? '—' : formatAnatomyMs(node.startMs ?? undefined),
    ...present.map(key => formatAnatomyMs(spans[index].get(key) ?? 0)),
    formatAnatomyMs(node.durationMs ?? undefined),
    node.statusLabel ?? '',
  ])
  const { table, truncated } = snapshotTable(columns, rows, { caption: `Requests inside ${entry.name}`, maxRows: DRILLDOWN_ROW_CAP })
  return { table, total: rows.length, truncated }
}

/** The tail card's table: each component's tail minus median, as its "View as table" lists it. */
function tailTable(entry: RunArchiveTransactionAnatomy, lens: BlockContext['reportLens']): SnapshotTable | undefined {
  const tail = entry.tail
  if (!tail || tail.status === 'insufficient_samples' || tail.status === 'no_tail') return undefined
  const all = tailBars(tail)
  const bars = lens === 'executive' ? all.slice(0, 3) : all
  return snapshotTable(
    [{ label: 'Component' }, { label: 'Tail − median', numeric: true }, { label: 'Share of difference', numeric: true }],
    bars.map(bar => [bar.label, formatSignedMs(bar.deltaMs), bar.sharePct === null ? '—' : `${Math.round(bar.sharePct)}%`]),
    { caption: 'Tail vs median, per component' },
  ).table
}

function contributorsTable(entry: RunArchiveTransactionAnatomy): SnapshotTable | undefined {
  const tail = entry.tail
  if (!tail || tail.status === 'insufficient_samples') return undefined
  return snapshotTable(
    [{ label: 'Request' }, { label: 'In the tail', numeric: true }, { label: 'Mostly' }],
    (tail.requests ?? []).slice(0, 3).map(request => [request.action_name, formatSignedMs(request.delta_ms), request.dominant_phase]),
    { caption: 'Biggest contributors' },
  ).table
}

function durationFacts(entry: RunArchiveTransactionAnatomy): SnapshotFact[] {
  const mark = entry.duration.percentile_quality === 'approximate' ? '≈ ' : ''
  const facts = [
    snapshotFact('Transaction', entry.name),
    snapshotFact('Duration P50', `${mark}${formatAnatomyMs(entry.duration.p50_ms)}`),
    snapshotFact('Duration P95', `${mark}${formatAnatomyMs(entry.duration.p95_ms)}`),
    snapshotFact('Instances', formatCount(entry.instances)),
  ]
  if (entry.sla_status === 'failed') facts.push(snapshotFact('SLA', 'Failed', 'bad'))
  else if (entry.sla_status === 'passed') facts.push(snapshotFact('SLA', 'Passed', 'good'))
  return facts
}

export function timeAnatomyAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return Boolean(ctx.report?.time_anatomy)
}

export async function snapshotTimeAnatomy(ctx: BlockContext, view: TimeAnatomyBlockView): Promise<Omit<BlockSnapshot, 'ref'>> {
  const anatomy: RunArchiveTimeAnatomy | null | undefined = ctx.report?.time_anatomy
  if (!anatomy) throw new Error('the run recorded no time anatomy')
  const wanted = view.selected ?? ctx.selectedTransaction ?? undefined
  const { entry, matchedSelection } = pickAnatomyTransaction(anatomy, wanted)
  // One transaction's anatomy: the slice narrows it; the selected items only choose which.
  const filtered = reportScope(ctx, { slice: true })
  const lead = scopeLead(filtered.parts)
  if (!entry) return finishSnapshot({ scope: lead, notes: filtered.notes, facts: [snapshotFact('Where the time goes', EMPTY_TRANSACTIONS_COPY)] })

  const lens = ctx.reportLens
  const statistic = anatomyStatistic(ctx)
  const notes: string[] = [...filtered.notes]
  if (wanted && !matchedSelection) notes.push(selectionNote(entry.name))
  notes.push(...truncationNotices(anatomy, entry))
  const joined = entry.joined_instances > 0
  const facts = durationFacts(entry)
  const tables: Array<SnapshotTable | undefined> = []
  let scope = `${lead} · ${entry.name}`
  if (!joined) notes.push(notJoinedCopy(entry))
  else {
    if (entry.tail) {
      // The tail card's headline, or why there is none.
      const headline = entry.tail.status === 'ok' ? entry.tail.headline : tailStatusCopy(entry.tail)
      if (headline) facts.push(snapshotFact('Tail', headline))
      tables.push(tailTable(entry, lens), contributorsTable(entry))
      if (entry.tail.status !== 'insufficient_samples' && entry.tail.status !== 'no_tail') notes.push(`Tail bands: ${bandEstimateCopy(entry.tail)}; tail above P95 ${formatAnatomyMs(entry.tail.threshold_p95_ms)}, median at or below P50 ${formatAnatomyMs(entry.tail.threshold_p50_ms)}.`)
    }
    const composition = compositionSentence(entry.name, entry.decomposition)
    if (composition) notes.push(composition)
    const breakdown = requestBreakdownTable(entry, statistic)
    tables.unshift(breakdown.table)
    notes.push(honestyNote(entry, statistic))
    if (rowsHaveOnlyUnsplit(entry)) notes.push(UNSPLIT_ONLY_COPY)
    if (breakdown.total > 0) {
      const rows = breakdown.truncated > 0
        ? `first ${DRILLDOWN_ROW_CAP} of ${breakdown.total.toLocaleString('en-US')} request rows`
        : `${breakdown.total.toLocaleString('en-US')} request row${breakdown.total === 1 ? '' : 's'}`
      scope += ` · ${rows} at ${STATISTIC_LABELS[statistic]}`
    }
  }
  const clamped = lens !== 'executive' ? clampedNotice(anatomy) : null
  notes.push(...coverageNotices(anatomy, lens ?? 'engineer'), ...(clamped ? [clamped] : []))
  return finishSnapshot({ scope, facts, tables, notes })
}

export const timeAnatomyBlock: ReportBlock<TimeAnatomyBlockView> = {
  id: 'card.time_anatomy',
  defaultView: {},
  pickView: pickSelectedTransactionView,
  toDefinitionView: view => selectedTransactionToDefinition(view),
  fromDefinitionView: selectedTransactionFromDefinition,
  available: timeAnatomyAvailable,
  snapshot: (ctx, view) => snapshotTimeAnatomy(ctx, view),
}
