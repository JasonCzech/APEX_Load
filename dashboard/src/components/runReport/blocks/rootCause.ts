import type { RcaAssessment, RcaHypothesis } from '../../../types/rca'
import {
  formatRcaDuration,
  formatRcaEffect,
  rcaCollapseLabels,
  rcaConfidenceLabel,
  rcaOriginLabel,
  rcaHypothesisAnomalies,
  rcaOutcomeLabel,
  rcaRankingSentence,
  rcaSentence,
  rcaSeriesLabel,
  rcaSignatureLabel,
  rcaStatusLabel,
  rcaTone,
  rcaValidityLabel,
  rcaValidityReasonLabel,
  type RcaTone,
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

/** The panel's line under the outcome: how to read it. */
function explanation(assessment: RcaAssessment): string {
  const changes = assessment.anomalies.length
  switch (assessment.outcome) {
    case 'supported':
      return rcaRankingSentence(assessment.hypotheses.length)
    case 'no_supported_hypothesis':
      return changes > 0
        ? `${changes === 1 ? 'One series' : `${changes.toLocaleString('en-US')} series`} changed, but no signature explains the symptoms.`
        : 'Nothing changed beyond its own spread, and no signature explains a symptom.'
    default:
      return 'Too few series were measured to judge a cause.'
  }
}

/** The hypothesis's earliest symptom onset (its earliest cause's when it names no symptom), with its uncertainty. */
function hypothesisOnset(assessment: RcaAssessment, hypothesis: RcaHypothesis, time: (value: string) => string): string {
  const involved = rcaHypothesisAnomalies(hypothesis, assessment.anomalies).filter(item => Number.isFinite(Date.parse(item.anomaly.onset)))
  const symptoms = involved.filter(item => item.role === 'symptom')
  const [first] = (symptoms.length ? symptoms : involved).map(item => item.anomaly).sort((a, b) => Date.parse(a.onset) - Date.parse(b.onset))
  if (!first) return 'Not recorded'
  return `${time(first.onset)}${first.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(first.onset_uncertainty_ns)}` : ''}`
}

function hypothesisCells(assessment: RcaAssessment, hypothesis: RcaHypothesis, time: (value: string) => string): string[] {
  const label = (id: string) => {
    const anomaly = assessment.anomalies.find(item => item.id === id)
    return anomaly ? rcaSeriesLabel(anomaly.series) : id
  }
  return [
    `#${hypothesis.rank}`,
    rcaSignatureLabel(hypothesis.signature),
    rcaConfidenceLabel(hypothesis.confidence),
    rcaCollapseLabels(hypothesis.symptoms.map(label)).join('; ') || 'No symptom recorded',
    hypothesis.falsification || 'No falsification check is defined for this signature.',
    hypothesis.contradicting.length ? hypothesis.contradicting.map(ref => ref.locator).join(', ') : 'None found.',
    hypothesisOnset(assessment, hypothesis, time),
    hypothesis.confidence_reasons.map(rcaSentence).join('; ') || 'No reason recorded',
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
    snapshotFact('Anomalies', formatNumber(assessment.anomalies.length, 0)),
  ]
  const notes = [explanation(assessment), ...assessment.validity.reasons.map(rcaValidityReasonLabel)]
  const unfiltered = unfilteredNote(ctx, 'the root-cause analysis')
  if (unfiltered) notes.unshift(unfiltered)
  if (response?.archive_changed) notes.push('This analysis judged an earlier revision of the run\'s archive; evidence archived since is not in it.')
  const hypotheses = snapshotTable(
    [{ label: 'Rank' }, { label: 'Hypothesis' }, { label: 'Confidence' }, { label: 'Explains' }, { label: 'Would disprove it' }, { label: 'Contradicting evidence' }, { label: 'Onset' }, { label: 'Confidence reasons' }],
    assessment.hypotheses.map(hypothesis => hypothesisCells(assessment, hypothesis, rcaTime)),
    { caption: 'Hypotheses' },
  )
  if (!assessment.hypotheses.length) {
    facts.push(snapshotFact('Hypotheses', assessment.outcome === 'insufficient_evidence' ? 'Too little evidence was measured to judge any cause.' : 'No cause the evidence supports was found.'))
  }
  const anomalies = snapshotTable(
    [{ label: 'Series' }, { label: 'Change' }, { label: 'Onset' }, { label: 'Scope' }, { label: 'Recovered' }],
    assessment.anomalies.map(a => [
      rcaSeriesLabel(a.series),
      formatRcaEffect(a),
      `${rcaTime(a.onset)}${a.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(a.onset_uncertainty_ns)}` : ''}`,
      a.scope === 'load' ? `Against baseline${a.level ? ` (${a.level})` : ''}` : 'Over time',
      a.recovered ? 'Yes' : 'No',
    ]),
    { caption: 'Anomalies' },
  )
  // Onsets and the completion time are the viewer's clock: the note names the zone.
  const firstTime = assessment.anomalies.find(a => Number.isFinite(Date.parse(a.onset)))?.onset ?? response?.completed_at
  if (firstTime) notes.push(`Times in ${reportTimeZone(firstTime, ctx.timeZone)}.`)
  const truncated = hypotheses.truncated + anomalies.truncated
  if (truncated > 0) notes.push(truncationNote(REPORT_LIMITS.tableRows, truncated))
  const gaps = assessment.coverage.filter(item => item.status !== 'complete')
  if (gaps.length) notes.push(`Evidence coverage gaps: ${gaps.map(item => `${rcaStatusLabel(item.evidence)} (${rcaStatusLabel(item.status)})`).join(', ')}.`)
  return finishSnapshot({
    scope: `Whole run · ${rcaOriginLabel(response?.origin).toLowerCase()} analysis, revision ${response?.revision ?? assessment.revision}${response?.completed_at ? ` · ${rcaTime(response.completed_at)}` : ''}`,
    facts,
    tables: [hypotheses.table, anomalies.table],
    notes,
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
