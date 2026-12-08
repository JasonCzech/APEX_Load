import type { RunArchiveErrorPattern } from '../../../types'
import { formatDateTime } from '../../../utils/dateTime'
import { rcaPatternHypotheses, rcaSignatureLabel } from '../../rca/rcaModel'
import { MISSING_VALUE } from '../reportPresentation'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotTable, truncationNote } from './stageCapture'
import { presentedAssessment } from './rootCause'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock } from './types'

/**
 * Error patterns (card.error_patterns): the archive's grouped failures, as
 * the Errors section's table lists them (drawn inside TestExecutionArchive,
 * whose labels this mirrors). Each pattern names the root-cause hypotheses
 * that explain it, as the page does when an analysis is presented. The
 * table has no sort or filter of its own, so the block has no view although
 * the catalog allows both.
 */
export type ErrorPatternsBlockView = Record<string, never>

/** The archive table's time format (formatArchiveTimestamp). */
function timestamp(value: string | undefined, timeZone?: string): string {
  return value ? formatDateTime(value, { seconds: true, timeZone }) : MISSING_VALUE
}

export function errorPatternRows(ctx: Pick<BlockContext, 'report' | 'rootCause' | 'timeZone'>): string[][] {
  const assessment = presentedAssessment(ctx)
  return (ctx.report?.error_patterns ?? []).map((pattern: RunArchiveErrorPattern) => {
    const explained = assessment ? rcaPatternHypotheses(assessment, pattern).map(h => `Explained by #${h.rank} ${rcaSignatureLabel(h.signature)}`) : []
    return [
      [pattern.sample, ...explained].join(' · '),
      String(pattern.count),
      timestamp(pattern.first_seen, ctx.timeZone),
      timestamp(pattern.latest_seen, ctx.timeZone),
      pattern.actions && pattern.actions.length > 0 ? pattern.actions.join(', ') : MISSING_VALUE,
      pattern.snapshot ? 'retained' : MISSING_VALUE,
    ]
  })
}

export function errorPatternsAvailable(ctx: Pick<BlockContext, 'report'>): boolean {
  return (ctx.report?.error_patterns?.length ?? 0) > 0
}

export async function snapshotErrorPatterns(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const rows = errorPatternRows(ctx)
  if (!rows.length) throw new Error('no grouped error patterns were captured for this archive')
  const { table, truncated } = snapshotTable(
    [{ label: 'Pattern' }, { label: 'Occurrences', numeric: true }, { label: 'First seen' }, { label: 'Latest seen' }, { label: 'Actions' }, { label: 'Snapshot' }],
    rows,
  )
  // The slice's patterns, and only those touching a selected item (or naming none).
  const filtered = reportScope(ctx)
  const notes = [...filtered.notes, `${filtered.parts.length ? 'Failures' : 'Whole-run failures'} across all populations, independent of the selected metric population. The first retained snapshot is preserved for each cluster.`]
  if (truncated > 0) notes.push(truncationNote(REPORT_LIMITS.tableRows, truncated))
  return finishSnapshot({ scope: `${scopeLead(filtered.parts)} · ${rows.length.toLocaleString('en-US')} pattern${rows.length === 1 ? '' : 's'} · every population`, tables: [table], notes })
}

export const errorPatternsBlock: ReportBlock<ErrorPatternsBlockView> = {
  id: 'card.error_patterns',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: errorPatternsAvailable,
  snapshot: ctx => snapshotErrorPatterns(ctx),
}
