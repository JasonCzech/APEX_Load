import { getErrorMessage } from '../../../utils/errorUtils'
import { formatJourneyFraction, journeyIncompleteText, journeyUnavailableText, journeyUnscoredText, type JourneyRiskReport } from '../journeyRiskModel'
import { abortable } from './browserBlockData'
import { DRILLDOWN_ROW_CAP, finishSnapshot, snapshotFact, snapshotTable, truncationNote, type StageSnapshotOptions } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact, SnapshotTable } from './types'

// Journey risk (card.journey_risk): a finalized run's journey accounting under
// its pinned journey policy, as JourneyRiskPanel shows it, read through the
// panel's own call (getTestArchiveJourneys). A policy the viewer names on the
// page is the panel's own state; the report accounts the pinned policy.

export type JourneyRiskBlockView = Record<string, never>

/** A load failure as the panel says it (journeyLoadFailure), for the pinned policy. */
function journeyFailure(error: unknown): Error {
  const detail = getErrorMessage(error, 'Unable to load journey accounting')
  const status = (error as { status?: unknown } | null)?.status
  if (status === 404 && /archive not found/i.test(detail)) return new Error("this run's saved archive is not available yet, so its journeys cannot be accounted")
  if (status === 409 && /not finalized/i.test(detail)) return new Error("journeys are accounted once the run's archive is finalized")
  if (status === 404 && /journey policy not found/i.test(detail)) return new Error("the run's pinned journey policy no longer exists in this project")
  if (status === 409 && /no longer matches its pin/i.test(detail)) return new Error("the run's pinned journey policy revision changed after the run pinned it, so it cannot be accounted")
  if (status === 409 && /revision is invalid/i.test(detail)) return new Error("the run's pinned journey policy revision is not a valid journey policy")
  return new Error(`journey accounting could not be loaded (${detail.replace(/\.$/, '')})`)
}

export function journeyRiskSnapshot(report: JourneyRiskReport): Omit<BlockSnapshot, 'ref'> {
  const notes: string[] = []
  if (report.provisional) notes.push(`Provisional live journey accounting (non-verdict) — updated from active and completed VUser iterations and replaced when the archive is finalized.${report.live_truncated ? ' Live journey event buffer reached its in-memory bound (live_truncated).' : ''}`)
  if (report.availability !== 'available') {
    return finishSnapshot({ scope: 'Journey risk · not accounted', notes: [...notes, journeyUnavailableText(report.reason)] })
  }
  const facts: SnapshotFact[] = [
    snapshotFact('Policy', `${report.policy.name || report.policy.id} revision ${report.policy.revision} (${report.policy.source === 'pinned' ? "the run's pinned policy" : 'requested'})`),
    snapshotFact('Weighted failure index', report.weighted_failure_index !== undefined ? formatJourneyFraction(report.weighted_failure_index) : journeyUnscoredText(report.index_unscored)),
    ...(report.step_risk_enabled ? [snapshotFact('Step risk index', report.step_risk_index !== undefined ? formatJourneyFraction(report.step_risk_index) : journeyUnscoredText(report.step_risk_unscored))] : []),
    snapshotFact('Journeys', String(report.journeys.length)),
  ]
  if (report.incomplete) notes.push(journeyIncompleteText(report.incomplete_reasons))
  const tables: SnapshotTable[] = []
  const journeys = snapshotTable([
    { label: 'Journey' }, { label: 'Weight', numeric: true }, { label: 'Completed', numeric: true }, { label: 'Failed', numeric: true }, { label: 'Aborted', numeric: true },
    { label: 'Skipped', numeric: true }, { label: 'Censored', numeric: true }, { label: 'Failure rate', numeric: true }, { label: 'Step failures' },
  ], report.journeys.map(journey => [
    journey.name, String(journey.weight), String(journey.completed), String(journey.failed), String(journey.aborted),
    String(journey.skipped), String(journey.censored), formatJourneyFraction(journey.failure_rate), `${journey.step_failures} of ${journey.steps}`,
  ]), { caption: 'Journeys' })
  if (journeys.table) tables.push(journeys.table)
  if (journeys.truncated) notes.push(`Journeys: ${truncationNote(journeys.table?.rows.length ?? 0, journeys.truncated)}`)
  const examples = report.journeys.flatMap(journey => (journey.examples || []).map(example => [
    journey.name, example.outcome, example.group, String(example.vuser_id), String(example.iteration), example.failed_step || '—',
  ]))
  const exampleTable = snapshotTable([{ label: 'Journey' }, { label: 'Outcome' }, { label: 'Group' }, { label: 'VUser', numeric: true }, { label: 'Iteration', numeric: true }, { label: 'First failed step' }],
    examples, { caption: 'Example attempts', maxRows: DRILLDOWN_ROW_CAP })
  if (exampleTable.table) tables.push(exampleTable.table)
  if (exampleTable.truncated) notes.push(`Example attempts: the first ${DRILLDOWN_ROW_CAP} of ${examples.length.toLocaleString('en-US')} are shown; the rest are on the page.`)
  const count = `${report.journeys.length} ${report.journeys.length === 1 ? 'journey' : 'journeys'}`
  const scope = exampleTable.truncated
    ? `Journey risk · ${count} · first ${DRILLDOWN_ROW_CAP} of ${examples.length.toLocaleString('en-US')} example attempts`
    : `Journey risk · ${count}`
  return finishSnapshot({ scope, facts, tables, notes: [...notes, ...report.notes] })
}

export async function snapshotJourneyRisk(ctx: BlockContext, options: StageSnapshotOptions = {}): Promise<Omit<BlockSnapshot, 'ref'>> {
  const get = ctx.api?.getTestArchiveJourneys
  if (!get) throw new Error('journey accounting cannot be read here')
  let report: JourneyRiskReport
  try {
    report = await abortable(get(ctx.testId, {}, { signal: options.signal }), options.signal)
  } catch (error) {
    if ((error as { name?: string } | null)?.name === 'AbortError') throw error
    throw journeyFailure(error)
  }
  return journeyRiskSnapshot(report)
}

/** Journey risk (card.journey_risk) has no view: it accounts the run's pinned policy. */
export const journeyRiskBlock: ReportBlock<JourneyRiskBlockView> = {
  id: 'card.journey_risk',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report),
  snapshot: (ctx, _view, _host, options) => snapshotJourneyRisk(ctx, options),
}
