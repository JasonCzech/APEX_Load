import { request } from '../../hooks/apiClient'
import type { ReportAnnotations, ReportAnnotationsInput, ReportAnnotationsResponse, ReportFinding } from '../../types'
import type { RcaAssessment, RcaHypothesis, ReportRootCauseHypothesis } from '../../types/rca'
import { expectedVerdictRevision } from '../runReport/verdictRevision'
import { formatRcaEffect, formatRcaTime, RCA_THROUGHOUT_TEXT, rcaChangedThroughout, rcaHypothesisAnomalies, rcaHypothesisTargets, rcaRelationText, rcaSeriesLabel, rcaSignatureLabel, rcaStateLines, rcaStepTexts, rcaSymptomLabel, rcaTargetText, rcaTemporalText } from './rcaModel'

// rcaHypothesisSentence is a hypothesis in one sentence: its signature, its
// confidence and what it explains.
export function rcaHypothesisSentence(h: RcaHypothesis, assessment: RcaAssessment): string {
  const symptoms = [
    ...rcaHypothesisAnomalies(h, assessment.anomalies).filter(item => item.role === 'symptom').map(item => rcaSeriesLabel(assessment, item.anomaly.series)),
    ...rcaHypothesisTargets(h, assessment).map(rcaTargetText),
  ]
  return `${rcaSignatureLabel(h.signature)} (${h.confidence} confidence)${symptoms.length ? ` explains ${symptoms.join('; ')}` : ''}.`
}

// rcaFindingSeverity is a hypothesis's impact as a finding ranks it, as the
// agent brief does: a finding has no severity above major, so a critical impact
// is one, and its impact text says critical.
export function rcaFindingSeverity(impact: string | undefined): ReportFinding['severity'] {
  if (impact === 'critical' || impact === 'major') return 'major'
  return impact === 'info' ? 'info' : 'minor'
}

// rcaCaveats are what stands beside a cause that is only a place, or that explains
// what was there all along, as the server's agent findings say it (Go
// agentRCAFindings).
function rcaCaveats(told: ReportRootCauseHypothesis | undefined): string[] {
  return [
    ...(told?.place_only ? ['This is where it happened; what caused it there is not known.'] : []),
    ...(told?.changed_throughout ? [`${told.onset_symptom ? 'What it explains' : 'What it rests on'} already differed from the baseline run when first judged.`] : []),
  ]
}

// rcaHypothesisFinding turns a generated hypothesis into an analyst finding
// for the report's Findings section: generated evidence an analyst adopts,
// with where it came from and what the analysis does not claim of it, never edited
// into the generated section itself. told is the hypothesis as the server words it.
export function rcaHypothesisFinding(h: RcaHypothesis, assessment: RcaAssessment, analysisId: string, revision?: number, told?: ReportRootCauseHypothesis): ReportFinding {
  const byId = new Map(assessment.anomalies.map(a => [a.id, a]))
  const label = (id: string) => rcaSymptomLabel(assessment, id)
  const chain = h.chain.map(step => {
    const cause = byId.get(step.from)
    return `${label(step.from)}${cause ? ` (${formatRcaEffect(cause)})` : ''} ${rcaRelationText(step.relation)} ${label(step.to)}${rcaTemporalText(step.temporal)}`
  })
  const locators = h.supporting.map(ref => ref.locator).filter(Boolean)
  return {
    id: '',
    title: rcaSignatureLabel(h.signature),
    severity: rcaFindingSeverity(told?.severity || h.impact?.severity),
    observed: rcaHypothesisSentence(h, assessment),
    evidence: [...chain, ...rcaStateLines(h, assessment), ...locators].join('\n') || undefined,
    root_cause: `Generated hypothesis #${h.rank} of root-cause analysis ${analysisId}${revision ? ` (revision ${revision})` : ''}. Would disprove it: ${h.falsification || 'no check defined'}${told?.disproof ? `\nDisproof check: ${told.disproof}` : ''}${rcaCaveats(told).map(text => `\n${text}`).join('')}`,
    impact: told?.impact?.join('\n') || h.symptoms.map(label).join('; ') || undefined,
  }
}

// sameFinding checks whether an existing finding already records the exact
// finding being appended: generated RCA findings match by title and their
// analysis-pinned root_cause; analyst findings without a root_cause match all
// content fields so two distinct observations from the same card never collide.
const sameFinding = (a: ReportFinding, b: ReportFinding): boolean => {
  if (a.id && b.id) return a.id === b.id
  const aRoot = (a.root_cause || '').trim()
  const bRoot = (b.root_cause || '').trim()
  if (aRoot !== '' || bRoot !== '') {
    return a.title.trim() === b.title.trim() && aRoot === bRoot
  }
  return (
    a.title.trim() === b.title.trim()
    && (a.severity || '') === (b.severity || '')
    && (a.observed || '').trim() === (b.observed || '').trim()
    && (a.evidence || '').trim() === (b.evidence || '').trim()
    && (a.impact || '').trim() === (b.impact || '').trim()
  )
}

/** What a finding save refused with 503 says when the server gave no reason of its own. */
export const REPORT_ARCHIVE_UNAVAILABLE_MESSAGE = 'The finding was not added: the run\'s archived report could not be read just now. Try again shortly.'

/** The code of a save refused, with nothing saved, because the run's archive could not be read just now. */
export const REPORT_ARCHIVE_UNAVAILABLE_CODE = 'report_archive_unavailable'

// reportArchiveUnavailableMessage is what a finding save refused with 503
// says: the server's own reason for a report_archive_unavailable refusal
// (which also says when refusals stop if the archive keeps failing),
// otherwise the fixed message.
function reportArchiveUnavailableMessage(error: unknown): string {
  const { code, message } = (error ?? {}) as { code?: unknown; message?: unknown }
  const reason = typeof message === 'string' ? message.trim().replace(/\.$/, '') : ''
  return code === REPORT_ARCHIVE_UNAVAILABLE_CODE && reason ? `The finding was not added: ${reason}.` : REPORT_ARCHIVE_UNAVAILABLE_MESSAGE
}

// appendReportFinding adds a finding to a report audience's annotations,
// keeping every other annotation as it stands; a concurrent save is read
// again and retried, at most three times. A save the server kept before it
// refused (the verdict changed meanwhile) is not added twice.
// population is the page's metric population, so the narrative read (and
// resent) is the one the page shows, with the population it was written for.
// The verdict is resent as read (a combined save that omits it clears it)
// with the revision it was read at, the zero revision when there was none, so
// a verdict saved since conflicts and is read again instead of reverted.
// With checkExisting (a retry after a save whose answer was lost), a finding
// the server already holds is returned as it stands instead of added again.
export async function appendReportFinding(testId: string, lens: string, finding: ReportFinding, population?: string, options: { checkExisting?: boolean } = {}): Promise<ReportAnnotations> {
  const path = `/tests/${encodeURIComponent(testId)}/report/annotations?profile=${encodeURIComponent(lens)}${population ? `&population=${encodeURIComponent(population)}` : ''}`
  let read = await request<ReportAnnotationsResponse>(path)
  let latest = read.annotations
  for (let attempt = 0; ; attempt += 1) {
    if ((attempt > 0 || options.checkExisting) && (latest.findings || []).some(existing => sameFinding(existing, finding))) return latest
    const body: ReportAnnotationsInput = {
      expected_updated_at: latest.updated_at,
      title: latest.title,
      prepared_by: latest.prepared_by,
      executive_narrative: latest.executive_narrative,
      section_comments: latest.section_comments || {},
      verdict_override: latest.verdict_override || '',
      verdict_explanation: latest.verdict_explanation || '',
      expected_verdict_updated_at: expectedVerdictRevision(latest.verdict_updated_at),
      findings: [...(latest.findings || []), finding],
      narrative_population: latest.narrative_population,
    }
    // The read's generated basis: the generated text resent unedited is
    // recognised without the run's archive. The section the finding changes
    // is not touched here; a finding never matches.
    if (read.generated_basis) body.generated_basis = read.generated_basis
    try {
      return (await request<ReportAnnotationsResponse>(path, { method: 'PUT', body: JSON.stringify(body) })).annotations
    } catch (error: unknown) {
      const status = (error as { status?: number })?.status
      // The run's archive could not be read just now to tell the report's
      // generated text from the analyst's: nothing was saved.
      // Nothing was saved, and a caller must be able to tell (not an ambiguous failure).
      if (status === 503) throw Object.assign(new Error(reportArchiveUnavailableMessage(error)), { status: 503, code: REPORT_ARCHIVE_UNAVAILABLE_CODE })
      if (status !== 409 || attempt >= 2) throw error
      read = await request<ReportAnnotationsResponse>(path)
      latest = read.annotations
    }
  }
}

// rcaHypothesisStart is when a hypothesis began, what that is of and whether that
// was there all along: as the server states it on every surface (told). Only an
// answer without the server's view has the client's own rule, its earliest symptom's
// onset, or its earliest anomaly's when no symptom is recorded.
function rcaHypothesisStart(h: RcaHypothesis, assessment: RcaAssessment, told?: ReportRootCauseHypothesis): { onset: string; of?: string; throughout?: boolean } | null {
  if (told) return told.onset ? { onset: told.onset, of: told.onset_symptom, throughout: told.changed_throughout } : null
  const involved = rcaHypothesisAnomalies(h, assessment.anomalies)
  const symptoms = involved.filter(item => item.role === 'symptom')
  // A breached target without a change has no onset, and its cause's does not
  // stand in for it (Go setSpan).
  if (!symptoms.length && rcaHypothesisTargets(h, assessment).length) return null
  const [first] = (symptoms.length ? symptoms : involved).map(item => item.anomaly).filter(a => Number.isFinite(Date.parse(a.onset))).sort((a, b) => Date.parse(a.onset) - Date.parse(b.onset))
  return first ? { onset: first.onset, of: rcaSeriesLabel(assessment, first.series), throughout: rcaChangedThroughout(assessment, first) } : null
}

// rcaHypothesisAnnotation is the run-timeline note for a hypothesis, placed at its
// onset, or null when that is not known.
export function rcaHypothesisAnnotation(h: RcaHypothesis, assessment: RcaAssessment, told?: ReportRootCauseHypothesis): { timestamp: string; label: string; text: string } | null {
  const start = rcaHypothesisStart(h, assessment, told)
  if (!start || !Number.isFinite(Date.parse(start.onset))) return null
  return {
    timestamp: new Date(start.onset).toISOString(),
    label: `Root cause #${h.rank}: ${rcaSignatureLabel(h.signature)}`.slice(0, 256),
    // The note stands at one moment, at which nothing need have happened.
    text: `${rcaHypothesisSentence(h, assessment)}${start.throughout ? ` It did not begin here: ${start.of || 'what it rests on'} already differed from the baseline run when first judged.` : ''}`.slice(0, 2048),
  }
}

// createRunAnnotation adds a note to a run's timeline at the revision the
// notes stand at now.
export async function createRunAnnotation(testId: string, note: { timestamp: string; label: string; text: string }): Promise<void> {
  const path = `/tests/${encodeURIComponent(testId)}/analysis/annotations`
  const current = await request<{ revision: number }>(path)
  await request(path, { method: 'POST', body: JSON.stringify({ expected_revision: current.revision, ...note }) })
}

// rcaHypothesisNoteDraft is a test note's opening text for a hypothesis,
// with the link that reopens it. told is the hypothesis as the server words it.
export function rcaHypothesisNoteDraft(h: RcaHypothesis, assessment: RcaAssessment, link: string, told?: ReportRootCauseHypothesis): string {
  const involved = rcaHypothesisAnomalies(h, assessment.anomalies)
  const lines = involved.map(({ anomaly, role }) => `- ${role === 'symptom' ? 'Symptom' : 'Cause'}: ${rcaSeriesLabel(assessment, anomaly.series)} ${formatRcaEffect(anomaly)}${rcaChangedThroughout(assessment, anomaly) ? `, ${RCA_THROUGHOUT_TEXT}` : ' from'} ${formatRcaTime(anomaly.onset)}`)
  lines.push(...rcaHypothesisTargets(h, assessment).map(t => `- Symptom: ${rcaTargetText(t)}`), ...rcaStateLines(h, assessment).map(text => `- Cause: ${text}`))
  const steps = rcaStepTexts(told)
  return [
    `Root cause #${h.rank}: ${rcaHypothesisSentence(h, assessment)}`, '', ...lines, '',
    `Would disprove it: ${h.falsification || 'no check defined'}`, ...(told?.disproof ? [`Disproof check: ${told.disproof}`] : []), '',
    ...(steps.length ? ['Next steps:', ...steps.map(text => `- ${text}`), ''] : []),
    link,
  ].join('\n')
}
