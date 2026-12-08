import { errorsState, noErrorsSentence } from '../errorsModel'
import { reportScope, scopeLead } from './filterScope'
import { finishSnapshot, snapshotFact } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock, SnapshotFact } from './types'

/**
 * The Errors section's state (card.errors_state, PT2.13): with no errors it
 * is the page's one line ("No errors in 31,972 requests and 31,963
 * transactions."); with errors, one fact per population that counted some,
 * the grouped patterns and the SOAP faults, as errorsModel decides them. The
 * catalog accepts facts only. It has no view.
 */
export type ErrorsStateBlockView = Record<string, never>

const POPULATIONS = [
  { key: 'action', label: 'Request errors', noun: 'requests' },
  { key: 'transaction', label: 'Transaction errors', noun: 'transactions' },
  { key: 'unknown', label: 'Record errors', noun: 'records' },
] as const

const count = (value: number) => value.toLocaleString('en-US')

/** The facts for a run with errors: what errorsModel counted to call the section 'present'. */
export function errorFacts(report: NonNullable<BlockContext['report']>): SnapshotFact[] {
  const facts: SnapshotFact[] = []
  const populations = report.metric_populations
  for (const population of POPULATIONS) {
    const stats = populations?.[population.key]
    if (!stats || !((stats.errors ?? 0) > 0)) continue
    facts.push(snapshotFact(population.label, `${count(stats.errors)} of ${count(stats.transactions ?? 0)} ${population.noun}`, 'bad'))
  }
  if (!populations && (report.overview?.errors ?? 0) > 0) facts.push(snapshotFact('Errors', `${count(report.overview.errors)} of ${count(report.overview.transactions ?? 0)} records`, 'bad'))
  const patterns = report.error_patterns?.length ?? 0
  if (patterns > 0) facts.push(snapshotFact('Error patterns', count(patterns), 'bad'))
  const faults = Object.values(report.by_soap_fault_code ?? {}).reduce((sum, value) => sum + (value > 0 ? value : 0), 0)
  if (faults > 0) facts.push(snapshotFact('SOAP faults', count(faults), 'bad'))
  return facts
}

export async function snapshotErrorsState(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const report = ctx.report
  if (!report) throw new Error('the run report has not loaded')
  // The page's filtered report, as the card reads it.
  const filtered = reportScope(ctx)
  const scope = `${scopeLead(filtered.parts)} · every population`
  // The page narrows only the current population's counts (and the patterns)
  // to the selection (scopeReportToSelectedItems): the rest stay every item's.
  const notes = ctx.filters?.selected.length
    ? [...filtered.notes, `The selection narrows only the ${ctx.populationLabel} population's counts and the error patterns; the other populations' counts and the SOAP faults cover every item.`]
    : filtered.notes
  if (errorsState(report) === 'none') {
    return finishSnapshot({ scope, notes, facts: [snapshotFact('Errors', noErrorsSentence(report), 'good')] })
  }
  const facts = errorFacts(report)
  return finishSnapshot({ scope, notes, facts: facts.length ? facts : [snapshotFact('Errors', 'Errors were recorded.', 'bad')] })
}

export const errorsStateBlock: ReportBlock<ErrorsStateBlockView> = {
  id: 'card.errors_state',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: ctx => Boolean(ctx.report),
  snapshot: ctx => snapshotErrorsState(ctx),
}
