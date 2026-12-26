import type { RcaAssessment, RcaHypothesis, ReportRootCauseHypothesis } from '../../../types/rca'
import {
  formatRcaDuration,
  formatRcaEffect,
  rcaAnomalyCountText,
  rcaEvidenceLabel,
  RCA_THROUGHOUT_TEXT,
  rcaClaimLabel,
  rcaClaimText,
  rcaCauseStatusLabel,
  rcaChangedThroughout,
  rcaCollapseLabels,
  rcaConfidenceLabel,
  rcaAddedTimeText,
  rcaAttributionLines,
  rcaContributionText,
  rcaBreachedTargets,
  rcaFaultLines,
  rcaHypothesisRelations,
  rcaUnexplainedLabels,
  rcaErrorDetails,
  rcaSymptomLabel,
  rcaPathText,
  rcaOriginLabel,
  rcaHypothesisAnomalies,
  rcaHypothesisTargets,
  rcaOutcomeLabel,
  rcaRankingSentence,
  rcaReasonText,
  rcaSeriesInWords,
  rcaSeriesLabel,
  rcaSignatureLabel,
  rcaStatusLabel,
  rcaTone,
  rcaValidityLabel,
  rcaValidityReasonList,
  type RcaTone,
  rcaAgainst,
  rcaBaselineSelectionText,
  rcaLoadResponseText,
  rcaObservationText,
  rcaScopeText,
  rcaSentence,
  rcaServerText,
  rcaStepTexts,
  rcaToldHypothesis,
} from '../../rca/rcaModel'
import { reportTime, reportTimeZone } from '../metricVocabulary'
import { formatNumber } from '../runReportModel'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import { unfilteredNote } from './filterScope'
import { REPORT_LIMITS, type BlockContext, type BlockSnapshot, type ReportBlock, type SnapshotFact } from './types'

/**
 * The Root cause panel (card.root_cause): the presented assessment's
 * outcome, the run's validity, the ranked hypotheses with what would
 * disprove each, and the anomalies, in the panel's words. The panel's
 * timeline and investigation drill-down are interactive views of the same
 * anomalies, so the block is facts and tables. It has no view; it is
 * unavailable until an analysis is presented.
 */
export type RootCauseBlockView = Record<string, never>

const SNAPSHOT_TONE: Record<RcaTone, SnapshotFact['tone']> = { success: 'good', warning: 'warn', danger: 'bad', info: 'neutral' }

/** The assessment the panel presents, if any. */
export function presentedAssessment(ctx: Pick<BlockContext, 'rootCause'>): RcaAssessment | undefined {
  const response = ctx.rootCause?.response
  return response?.presented ? response.assessment : undefined
}

/** The hypothesis's earliest symptom onset (its earliest cause's when no symptom is left in the assessment), with its uncertainty. A breached target without a change has none (Go setSpan). */
function hypothesisOnset(assessment: RcaAssessment, hypothesis: RcaHypothesis, time: (value: string) => string): string {
  const involved = rcaHypothesisAnomalies(hypothesis, assessment.anomalies).filter(item => Number.isFinite(Date.parse(item.anomaly.onset)))
  const symptoms = involved.filter(item => item.role === 'symptom')
  if (!symptoms.length && rcaHypothesisTargets(hypothesis, assessment).length) return 'No onset: the target was breached without a detected change'
  const [first] = (symptoms.length ? symptoms : involved).map(item => item.anomaly).sort((a, b) => Date.parse(a.onset) - Date.parse(b.onset))
  if (!first) return 'Not recorded'
  return `${rcaChangedThroughout(assessment, first) ? `${rcaSentence(RCA_THROUGHOUT_TEXT)} ` : ''}${time(first.onset)}${first.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(first.onset_uncertainty_ns)}` : ''}`
}

function hypothesisCells(assessment: RcaAssessment, hypothesis: RcaHypothesis, told: ReportRootCauseHypothesis | undefined, time: (value: string) => string): string[] {
  // A cell is cut when it is too long, so what limits the confidence comes first.
  const words = (reason: string) => rcaSeriesInWords(assessment, reason, rcaReasonText)
  const limit = hypothesis.confidence_cap ? words(hypothesis.confidence_cap.reason) : ''
  const reasons = (told?.reasons ?? hypothesis.confidence_reasons.map(words)).filter(reason => reason !== limit)
  return [
    `#${hypothesis.rank}`,
    rcaSignatureLabel(hypothesis.signature),
    rcaConfidenceLabel(hypothesis.confidence),
    [(told?.explains ?? rcaCollapseLabels(hypothesis.symptoms.map(id => rcaSymptomLabel(assessment, id)))).join('; ') || 'No symptom recorded', ...(told ? told.relation ?? [] : rcaHypothesisRelations(hypothesis, assessment))].join('. '),
    told?.impact?.join(' ') || 'Not recorded',
    told?.added_time || rcaAddedTimeText(hypothesis) || 'Not known',
    told?.path?.join(' → ') || rcaPathText(assessment, hypothesis),
    hypothesis.falsification || 'No falsification check is defined for this signature.',
    (told?.contradicting ?? hypothesis.contradicting.map(rcaEvidenceLabel)).join(', ') || 'None found.',
    hypothesisOnset(assessment, hypothesis, time),
    [...(limit ? [`Limited: ${limit}`] : []), ...reasons, ...(told?.probability_text ? [told.probability_text] : [])].join('; ') || 'No reason recorded',
    told?.disproof || 'Not recorded',
    rcaStepTexts(told).join(' ') || 'None',
    told?.owner || 'Not known',
  ]
}

export function rootCauseAvailable(ctx: Pick<BlockContext, 'rootCause'>): boolean {
  return Boolean(presentedAssessment(ctx))
}

/** A moment as the report's tables print it, in the viewer's zone. */
function rcaTimeIn(timeZone: string | undefined) {
  return (value: string | number) => reportTime(value, 'cell', { timeZone, fallback: 'Not recorded' })
}

export async function snapshotRootCause(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  const assessment = presentedAssessment(ctx)
  if (!assessment) throw new Error('no root-cause analysis is presented for this run')
  const response = ctx.rootCause?.response
  const rcaTime = rcaTimeIn(ctx.timeZone)
  const leading = assessment.hypotheses[0]
  const outcome = assessment.outcome === 'supported' && leading
    ? assessment.hypotheses.length === 1
      ? `One supported hypothesis · ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
      : `${assessment.hypotheses.length.toLocaleString('en-US')} supported hypotheses · #1 has ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
    : rcaOutcomeLabel(assessment.outcome || '')
  const detection = assessment.detection
  const judged = detection ? detection.series_evaluated + detection.series_excluded : 0
  const facts = [
    snapshotFact('Outcome', outcome, assessment.outcome === 'supported' && leading ? SNAPSHOT_TONE[rcaTone(leading.confidence)] : 'warn'),
    snapshotFact('Analysis', `${rcaOriginLabel(response?.origin)} · revision ${response?.revision ?? assessment.revision}`),
    snapshotFact('Run validity', rcaValidityLabel(assessment.validity.verdict), SNAPSHOT_TONE[rcaTone(assessment.validity.verdict)]),
    snapshotFact('Series judged', detection ? `${formatNumber(detection.series_evaluated, 0)} of ${formatNumber(judged, 0)} · ${rcaStatusLabel(detection.status)}` : 'Not run'),
    snapshotFact('Anomalies', rcaAnomalyCountText(assessment)),
  ]
  // The analysis in the server's words, as the panel and the exports have it.
  const narrative = response?.view?.narrative
  const told = snapshotTable(
    [{ label: 'Question' }, { label: 'Answer' }],
    (narrative?.claims ?? []).map(claim => [rcaClaimLabel(claim.kind), rcaClaimText(claim, rcaTime)]),
    { caption: 'What the analysis found' },
  )
  const causes = snapshotTable(
    [{ label: 'Cause' }, { label: 'Result' }, { label: 'Why' }, { label: 'What would measure it' }],
    (response?.view?.causes ?? []).map(c => [c.title, rcaCauseStatusLabel(c.status), c.reason, c.measure_with?.join(' ') || '']),
    { caption: 'Causes considered' },
  )
  // A block keeps its first few notes. What the reader must know of the conclusion
  // comes first; about names each of the rest, for the ones there is no room for.
  const notes = [...(narrative ? [narrative.headline] : []), ...(response?.view?.decision ? [`Decision needed: ${response.view.decision}`] : [])]
  const about: { name: string; text: string }[] = []
  const unfiltered = unfilteredNote(ctx, 'the root-cause analysis')
  const measured = response?.view?.confidence_model || []
  if (measured.length) about.push({ name: 'how confidence was measured', text: `How confidence was measured: ${measured.join(' ')}` })
  const tested = response?.view?.change_tests || []
  if (tested.length) about.push({ name: 'changes tested against chance', text: `Changes tested against chance: ${tested.join(' ')}` })
  if (response?.view?.causes_summary) about.unshift({ name: 'the count of causes considered', text: `Causes considered: ${response.view.causes_summary}` })
  if (response?.archive_changed) notes.push('This analysis judged an earlier revision of the run\'s archive; evidence archived since is not in it.')
  if (assessment.validity.reasons.length) notes.push(`${rcaValidityReasonList(assessment.validity.reasons)}.`)
  const gaps = assessment.coverage.filter(item => item.status !== 'complete' && item.status !== 'not_used')
  if (gaps.length) notes.push(`Evidence coverage gaps: ${gaps.map(item => `${rcaStatusLabel(item.evidence)} (${rcaStatusLabel(item.status)})`).join(', ')}.`)
  const unexplained = rcaUnexplainedLabels(assessment)
  if (unexplained.length) notes.push(`Not explained: ${unexplained.join('; ')}.`)
  const hypotheses = snapshotTable(
    [{ label: 'Rank' }, { label: 'Hypothesis' }, { label: 'Confidence' }, { label: 'Explains' }, { label: 'Impact' }, { label: 'Added time' }, { label: 'Path' }, { label: 'Would disprove it' }, { label: 'Contradicting evidence' }, { label: 'Onset' }, { label: 'Confidence reasons' }, { label: 'Disproof check' }, { label: 'Next steps' }, { label: 'Likely owner' }],
    assessment.hypotheses.map(hypothesis => hypothesisCells(assessment, hypothesis, rcaToldHypothesis(response, hypothesis.id), rcaTime)),
    { caption: 'Hypotheses' },
  )
  if (!assessment.hypotheses.length) {
    facts.push(snapshotFact('Hypotheses', assessment.outcome === 'insufficient_evidence' ? 'Too little evidence was measured to judge any cause.' : 'No cause the evidence supports was found.'))
  }
  const anomalies = snapshotTable(
    [{ label: 'Series' }, { label: 'Change' }, { label: 'Onset' }, { label: 'Scope' }, { label: 'Recovered' }],
    assessment.anomalies.map(a => [
      rcaSeriesLabel(assessment, a.series),
      formatRcaEffect(a),
      `${rcaChangedThroughout(assessment, a) ? `${rcaSentence(RCA_THROUGHOUT_TEXT)} ` : ''}${rcaTime(a.onset)}${a.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(a.onset_uncertainty_ns)}` : ''}`,
      rcaScopeText(a),
      a.recovered ? 'Yes' : a.superseded ? 'No, a larger change took over' : 'No',
    ]),
    { caption: 'Anomalies' },
  )
  const targets = snapshotTable(
    [{ label: 'Target' }, { label: 'Result' }, { label: 'Change' }],
    rcaBreachedTargets(assessment, rcaTime).flatMap(t => t.findings.map(finding => [t.text, t.status === 'fail' ? 'Failed' : 'Warning', finding])),
    { caption: 'Breached targets' },
  )
  const loads = snapshotTable(
    [{ label: 'What happened' }],
    (assessment.load_response || []).map(r => rcaLoadResponseText(assessment, r)).filter(Boolean).map(text => [text]),
    { caption: 'As the load grew' },
  )
  const changes = snapshotTable(
    [{ label: 'What changed' }],
    (response?.view?.changes || []).map(change => [change]),
    { caption: 'Changed since the baseline' },
  )
  const observed = response?.view?.observations || []
  const faults = rcaFaultLines(assessment)
  const chosen = rcaBaselineSelectionText(assessment.baseline_selection)
  about.unshift(
    ...(observed.length ? [{ name: 'what else was observed', text: `Also observed in the run, not ranked as causes: ${observed.map(o => `${rcaObservationText(o)}. ${rcaServerText(o.text, rcaTime)}`).join(' ')}` }] : []),
    ...(faults.length ? [{ name: 'faults and what follows from them', text: `Faults and what follows from them: ${faults.join('; ')}.` }] : []),
    ...(chosen ? [{ name: 'how the baseline was chosen', text: chosen }] : []),
    ...(assessment.hypotheses.length ? [{ name: 'how hypotheses are ranked', text: rcaRankingSentence(assessment.hypotheses.length) }] : []),
  )
  // When each change began tells two alike changes of one series apart.
  const contributions = snapshotTable(
    [{ label: 'Series' }, { label: 'Against' }, { label: 'From' }, { label: 'Step' }],
    assessment.anomalies.flatMap(a => (a.contributions || []).map(c => [
      rcaSeriesLabel(assessment, a.series),
      rcaSentence(rcaAgainst(a)),
      rcaTime(a.onset),
      rcaContributionText(a, c),
    ])),
    { caption: 'Steps behind each change' },
  )
  const attributions = snapshotTable(
    [{ label: 'Series' }, { label: 'Against' }, { label: 'From' }, { label: 'Part' }],
    (assessment.attributions || []).flatMap(x => rcaAttributionLines(x, rcaTime).map(line => [
      rcaSymptomLabel(assessment, x.symptom),
      x.against === 'baseline_run' ? 'The baseline run' : 'Earlier intervals at the same load',
      rcaTime(assessment.anomalies.find(a => a.id === x.symptom)?.onset || ''),
      line,
    ])),
    { caption: 'Where the added time went' },
  )
  const failures = snapshotTable(
    [{ label: 'Series' }, { label: 'Against' }, { label: 'From' }, { label: 'Results' }],
    assessment.anomalies.flatMap(a => rcaErrorDetails(a, rcaTime).map(line => [
      rcaSeriesLabel(assessment, a.series),
      rcaSentence(rcaAgainst(a)),
      rcaTime(a.onset),
      line,
    ])),
    { caption: 'Results behind each change' },
  )
  // Onsets and the completion time are the viewer's clock: the note names the zone.
  const firstTime = assessment.anomalies.find(a => Number.isFinite(Date.parse(a.onset)))?.onset ?? response?.completed_at
  const scoped = unfiltered ? [unfiltered] : []
  if (firstTime) scoped.push(`Times in ${reportTimeZone(firstTime, ctx.timeZone)}.`)
  const truncated = hypotheses.truncated + causes.truncated + targets.truncated + loads.truncated + changes.truncated + contributions.truncated + attributions.truncated + failures.truncated + anomalies.truncated
  if (truncated > 0) scoped.push(truncationNote(REPORT_LIMITS.tableRows, truncated))
  // What was found comes before what explains it: a rich analysis has more tables than a block holds.
  const tables = [hypotheses.table, told.table, causes.table, anomalies.table, targets.table, loads.table, changes.table, contributions.table, attributions.table, failures.table].filter(table => table !== undefined)
  const dropped = tables.slice(REPORT_LIMITS.tablesPerBlock).map(table => (table.caption || '').toLowerCase())
  // With every caveat there is, the last of them share a note.
  while (scoped.length + notes.length >= REPORT_LIMITS.notesPerBlock) notes.splice(-2, 2, notes.slice(-2).map(rcaSentence).join('. ').replace(/\.\. /g, '. '))
  let room = REPORT_LIMITS.notesPerBlock - scoped.length - notes.length
  if (dropped.length || about.length > room) room -= 1 // for what is left out
  notes.push(...about.slice(0, Math.max(0, room)).map(item => item.text))
  dropped.push(...about.slice(Math.max(0, room)).map(item => item.name))
  if (dropped.length) scoped.push(`On the page only: ${dropped.join('; ')}, left out.`)
  return finishSnapshot({
    scope: `Whole run · ${rcaOriginLabel(response?.origin).toLowerCase()} analysis, revision ${response?.revision ?? assessment.revision}${response?.completed_at ? ` · ${rcaTime(response.completed_at)}` : ''}`,
    facts,
    tables,
    notes: [...scoped, ...notes],
  })
}

export const rootCauseBlock: ReportBlock<RootCauseBlockView> = {
  id: 'card.root_cause',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  available: rootCauseAvailable,
  snapshot: ctx => snapshotRootCause(ctx),
}
