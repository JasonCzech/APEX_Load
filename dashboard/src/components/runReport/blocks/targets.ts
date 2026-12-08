import { OTHER_TARGETS, reportTargets, targetLabel } from '../reportTargetsModel'
import { formatNumber, formatPct } from '../runReportModel'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { targetsReportAvailable } from './availability'
import { unfilteredNote } from './filterScope'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The Setup section's Targets card (card.targets, ReportTargetsCard): each
 * host and port the run called, busiest first as the server sent them, in the
 * card's columns. No figure: the card is a table.
 */
export type TargetsBlockView = Record<string, never>

export async function snapshotTargets(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const targets = reportTargets(ctx.report)
  const { table, truncated } = snapshotTable(
    [{ label: 'Target' }, { label: 'Protocol' }, { label: 'Requests', numeric: true }, { label: 'Share', numeric: true }],
    targets.map(target => [
      target.host === OTHER_TARGETS ? 'All other targets' : targetLabel(target),
      target.protocol || 'Not recorded',
      formatNumber(target.requests),
      formatPct(target.share_pct, 1),
    ]),
  )
  const named = targets.filter(target => target.host !== OTHER_TARGETS).length
  return finishSnapshot({
    scope: 'Recorded request targets · whole run',
    facts: [snapshotFact('Targets', `${named.toLocaleString('en-US')}${targets.some(target => target.host === OTHER_TARGETS) ? ' and others' : ''}`)],
    tables: [table],
    notes: [
      unfilteredNote(ctx, 'the recorded request targets') ?? '',
      'The hosts and ports this run sent requests to, busiest first, from the recorded request targets.',
      truncated ? truncationNote(table?.rows.length ?? 0, truncated) : '',
    ],
  })
}

export const targetsBlock: ReportBlock<TargetsBlockView> = {
  id: 'card.targets',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  // The card is omitted for an archive without targets (before PT2.16).
  available: ctx => targetsReportAvailable(ctx.report),
  snapshot: ctx => snapshotTargets(ctx),
}
