import { INSIGHT_RULE_LABELS, type FindingSeverity } from '../findingsModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The Findings block (card.findings): the Summary's ranked list, in the
 * card's order and wording, as a table. The card has no filter, so its view
 * is {} (the catalog's `filter` key is unused). Rules the server could not
 * evaluate are a note, as the card keeps them out of the list.
 */
export type FindingsBlockView = Record<string, never>

/** The card's severity words (RunReportFindings). */
export const FINDING_SEVERITY_LABELS: Record<FindingSeverity, string> = { major: 'Major', minor: 'Minor', info: 'Info' }

const COLUMNS = [{ label: '#', numeric: true }, { label: 'Severity' }, { label: 'Finding' }, { label: 'Source' }]

export async function snapshotFindings(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const findings = ctx.findings
  if (!findings) throw new Error('The findings have not loaded yet.')
  const notEvaluated = ctx.findingsNotEvaluated ?? []
  const notEvaluatedNote = notEvaluated.length
    ? `${notEvaluated.length === 1 ? '1 check was not evaluated' : `${notEvaluated.length.toLocaleString('en-US')} checks were not evaluated`}: ${notEvaluated.map(rule => `${INSIGHT_RULE_LABELS[rule.id] ?? rule.id}: ${rule.reason}`).join('; ')}.`
    : ''
  // Ranked from the page's filtered report.
  const filtered = reportScope(ctx)
  const lead = scopeLead(filtered.parts)
  if (findings.length === 0) {
    return finishSnapshot({ scope: `${lead} · no findings`, notes: [...filtered.notes, 'No findings', notEvaluatedNote] })
  }
  const { table, truncated } = snapshotTable(COLUMNS, findings.map((finding, index) => [
    (index + 1).toLocaleString('en-US'),
    FINDING_SEVERITY_LABELS[finding.severity] ?? FINDING_SEVERITY_LABELS.major,
    finding.sentence,
    finding.curated ? 'Analyst' : 'Run data',
  ]), { caption: 'Findings, ranked' })
  const count = (severity: FindingSeverity) => findings.filter(finding => (finding.severity ?? 'major') === severity).length
  return finishSnapshot({
    scope: `${lead} · ${findings.length.toLocaleString('en-US')} finding${findings.length === 1 ? '' : 's'}, ranked`,
    facts: [
      snapshotFact('Major', count('major').toLocaleString('en-US'), count('major') ? 'bad' : 'neutral'),
      snapshotFact('Minor', count('minor').toLocaleString('en-US'), count('minor') ? 'warn' : 'neutral'),
      snapshotFact('Info', count('info').toLocaleString('en-US'), 'neutral'),
    ],
    tables: [table],
    notes: [...filtered.notes, ...(truncated ? [truncationNote(findings.length - truncated, truncated)] : []), notEvaluatedNote],
  })
}

export const findingsBlock: ReportBlock<FindingsBlockView> = {
  id: 'card.findings',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  // While the report loads the card has nothing yet; "No findings" is a statement worth reporting.
  available: ctx => Array.isArray(ctx.findings),
  snapshot: ctx => snapshotFindings(ctx),
}
