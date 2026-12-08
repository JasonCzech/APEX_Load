import { connectionSummary } from '../charts/connectionPayloadModel'
import { formatAnatomyMs } from '../timeAnatomyModel'
import { connectionReportAvailable } from './availability'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

/**
 * The Connections card (card.connection, PT2.11): connection reuse, what a
 * new connection cost and the HTTP version mix. The card draws one decorative
 * split bar beside its legend, which says the same counts, so the block is
 * facts and the counts as a table. It has no view.
 */
export type ConnectionBlockView = Record<string, never>

/** The card's percentage: "<1%" and ">99%" rather than a rounded 0 or 100. */
function pct(value: number): string {
  const rounded = Math.round(value)
  return rounded === 0 && value > 0 ? '<1%' : rounded === 100 && value < 100 ? '>99%' : `${rounded}%`
}

export function connectionAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return connectionReportAvailable(ctx.report)
}

export async function snapshotConnection(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const summary = connectionSummary(ctx.report?.time_anatomy, ctx.report?.network_phases)
  const { newCount, reusedCount, unknownCount, reusePct, setupMs, setupSharePct, versions } = summary
  const total = newCount + reusedCount + unknownCount
  if (total === 0 && versions.length === 0) throw new Error('the run recorded no connections or HTTP versions')
  const facts: SnapshotFact[] = []
  // The time anatomy is the slice's and holds only the selected items; the HTTP versions only the slice's.
  const filtered = reportScope(ctx)
  const notes: string[] = [...filtered.notes]
  const parts = [
    { label: 'New', count: newCount },
    { label: 'Reused', count: reusedCount },
    { label: 'Unknown', count: unknownCount },
  ].filter(part => part.count > 0)
  let table
  if (total > 0) {
    if (reusePct === undefined) notes.push('Connection reuse was not recorded for this run.')
    else {
      facts.push(snapshotFact('Connection reuse', `${pct(reusePct)} of requests with a known connection reused one${reusePct === 0 ? ': every one opened a new connection' : reusePct === 100 ? ': none opened a new one' : ''}`))
      table = snapshotTable(
        [{ label: 'Connection' }, { label: 'Requests', numeric: true }, { label: 'Share', numeric: true }],
        parts.map(part => [part.label, part.count.toLocaleString(), pct((part.count / total) * 100)]),
        { caption: 'Requests by connection' },
      ).table
    }
  }
  if (setupMs !== undefined) {
    facts.push(snapshotFact('Each new connection cost', `${formatAnatomyMs(setupMs)} in connect and TLS time`))
    if (setupSharePct !== undefined) facts.push(snapshotFact('Share of all request time', pct(setupSharePct)))
  }
  if (versions.length) facts.push(snapshotFact('HTTP versions', versions.map(row => `${row.short} ${pct(row.sharePct)}`).join(' · ')))
  if (versions.length && ctx.filters?.selected.length) notes.push('The HTTP versions count every request: the Filters rail\'s selection does not narrow them.')
  if (summary.truncated && total > 0) notes.push('Counts cover the transactions the time anatomy kept; it left some out.')
  return finishSnapshot({ scope: `${scopeLead(filtered.parts)} · every request the time anatomy matched`, facts, tables: [table], notes })
}

export const connectionBlock: ReportBlock<ConnectionBlockView> = {
  id: 'card.connection',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: connectionAvailable,
  snapshot: ctx => snapshotConnection(ctx),
}
