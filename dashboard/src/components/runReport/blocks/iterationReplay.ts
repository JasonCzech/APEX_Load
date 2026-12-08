import { ITERATION_REASON_LABELS, iterationIdentityLabel, iterationIdentityNoun, iterationRefQualifier } from '../iterationReplayModel'
import { reportTime, reportTimeZone } from '../metricVocabulary'
import { formatAnatomyMs, formatCount } from '../timeAnatomyModel'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { unfilteredNote } from './filterScope'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

/**
 * Iteration replay (card.iteration_replay, IterationReplay): the run's
 * iteration index (how many iterations, from how many VUser identities, and
 * their span) and the representative iterations the card offers to replay.
 * No figure: a replayed iteration is fetched on demand and drawn as an HTML
 * waterfall, not one SVG; the block captures the index the card reads.
 */
export type IterationReplayBlockView = Record<string, never>

export function iterationReplayAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return (ctx.report?.iterations?.iterations_total ?? 0) > 0
}

export async function snapshotIterationReplay(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const index = ctx.report?.iterations
  if (!index || index.iterations_total <= 0) throw new Error('the run has no iteration index')
  const span = index.span
  const approximate = span?.percentile_quality ? ' (approximate)' : ''
  const facts: SnapshotFact[] = [
    snapshotFact('Iterations', formatCount(index.iterations_total)),
    snapshotFact(iterationIdentityNoun(index).replace(/^./, letter => letter.toUpperCase()), `${formatCount(index.identities)}${(index.identities_evicted ?? 0) > 0 ? ' (an evicted one that wrote again counts twice)' : ''}`),
  ]
  if (span && span.samples > 0) {
    facts.push(
      snapshotFact('Span P50', `${formatAnatomyMs(span.p50_ms)}${approximate}`),
      snapshotFact('Span P95', `${formatAnatomyMs(span.p95_ms)}${approximate}`),
      snapshotFact('Span max', formatAnatomyMs(span.max_ms)),
    )
  }
  if ((index.partial_iterations ?? 0) > 0) facts.push(snapshotFact('Cut short (left out of span)', formatCount(index.partial_iterations)))
  const notes = ['One VUser iteration rebuilt from the archived rows. Think time and pacing between transactions are not recorded, so they show as gaps.']
  const unfiltered = unfilteredNote(ctx, 'the iteration index')
  if (unfiltered) notes.unshift(unfiltered)
  if ((index.partial_iterations ?? 0) > 0 && span) notes.push(`The span is of ${formatCount(span.samples)} whole iterations; ${formatCount(index.partial_iterations)} cut short by the test's stop or split are left out.`)
  if ((index.late_rows ?? 0) > 0) notes.push(`${formatCount(index.late_rows)} ${index.late_rows === 1 ? 'row was' : 'rows were'} archived after ${index.late_rows === 1 ? 'its' : 'their'} VUser had moved two or more iterations on: the spans here leave ${index.late_rows === 1 ? 'it' : 'them'} out.`)
  if (index.reasons?.includes('identity_evicted')) notes.push('Some long-idle VUsers were dropped from the index to bound memory; an iteration of theirs may be split in two.')

  const representatives = index.representatives ?? []
  const { table, truncated } = snapshotTable(
    [{ label: 'Pick' }, { label: 'Iteration' }, { label: 'Span', numeric: true }, { label: 'Transactions', numeric: true }, { label: 'Requests', numeric: true }, { label: 'Failed rows', numeric: true }, { label: 'Started' }],
    representatives.map(ref => {
      const qualifier = iterationRefQualifier(ref)
      return [
        `${ITERATION_REASON_LABELS[ref.reason] ?? ref.reason}${qualifier ? ` (${qualifier})` : ''}`,
        iterationIdentityLabel(ref, true),
        formatAnatomyMs(ref.span_ms),
        formatCount(ref.transaction_rows),
        formatCount(ref.request_rows),
        formatCount(ref.failed_rows),
        reportTime(ref.started_at, 'cell', { timeZone: ctx.timeZone }),
      ]
    }),
    { caption: 'Iterations to replay', maxRows: DRILLDOWN_ROW_CAP },
  )
  if (truncated) notes.push(truncationNote(table?.rows.length ?? 0, truncated))
  // The start times are the viewer's clock: the note names the zone.
  const firstStart = representatives.find(ref => ref.started_at)?.started_at
  if (firstStart) notes.push(`Times in ${reportTimeZone(firstStart, ctx.timeZone)}.`)
  return finishSnapshot({
    scope: `Iteration index · whole run${truncated ? ` · first ${DRILLDOWN_ROW_CAP} of ${representatives.length.toLocaleString('en-US')} iterations` : ''}`,
    facts,
    tables: [table],
    notes,
  })
}

export const iterationReplayBlock: ReportBlock<IterationReplayBlockView> = {
  id: 'card.iteration_replay',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: iterationReplayAvailable,
  snapshot: ctx => snapshotIterationReplay(ctx),
}
