import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'

import type { RootCauseRouteState } from '../../appRouting'
import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { useApi } from '../../hooks/useApi'
import { copyTextToClipboard } from '../../utils/clipboardUtils'
import type { RcaAnalysisResponse, RcaAssessment, RcaCoverage, RcaCritique, RcaHypothesis, RcaMappingCandidate, RcaMappingOpportunity, RcaNarrative, RcaAnalystVerdict, ReportRootCauseHypothesis, ReportRootCauseSummary } from '../../types/rca'
import { formatNumber } from '../runReport/runReportModel'
import LazyLoadBoundary from '../LazyLoadBoundary'
import LoadingState from '../ux/LoadingState'
import RootCauseInvestigation from './RootCauseInvestigation'
import RcaBrowserBaselineSection from './RcaBrowserBaseline'
import RcaBadge from './RcaBadge'
import RcaCauseTable from './RcaCauseTable'
import RcaDevices from './RcaDevices'
import RcaHistory from './RcaHistory'
import RcaTimeline from './RcaTimeline'
import RcaVerdicts, { RcaAcceptance, RcaAcceptedCauses, RcaCurrentVerdicts } from './RcaVerdicts'
import {
  formatRcaDuration,
  formatRcaClock,
  formatRcaEffect,
  formatRcaTime,
  formatRcaWindow,
  parseRcaWindow,
  rcaAnomalyCountText,
  rcaAnomalyWindow,
  rcaClaimLabel,
  rcaClaimText,
  rcaCollapseLabels,
  rcaAddedTimeText,
  rcaAttributionLines,
  rcaContributionText,
  rcaBreachedTargets,
  rcaErrorDetails,
  rcaStateLines,
  rcaSymptomLabel,
  rcaEvidenceLabel,
  rcaEvidenceLink,
  rcaConfidenceLabel,
  rcaHypothesisPath,
  rcaHypothesisWindow,
  rcaLargestChanges,
  rcaLimitationLabel,
  rcaLimitationText, rcaMappingImpactText, rcaMappingTargetText,
  rcaOriginLabel,
  rcaOutcomeLabel,
  rcaReasonText,
  rcaRankingSentence,
  rcaLimitationDetail,
  rcaSeriesInWords,
  rcaSeriesLabel,
  rcaSignatureLabel,
  rcaStatusLabel,
  rcaTone,
  rcaValidityConcerns,
  rcaValidityLabel,
  rcaAgainst,
  rcaBaselineSelectionText,
  rcaLoadResponseText,
  rcaRunChangeText,
  rcaScopeText,
  rcaValidityReasonLabel,
  sameRcaWindow,
  type RcaWindow,
  rcaRelationText,
  rcaHypothesisRelations,
  rcaFaultLines,
  rcaUnexplainedLabels,
  rcaTemporalText,
  rcaImpactLabel,
  rcaObservationText,
  rcaToldHypothesis,
  rcaWebLink,
} from './rcaModel'
import { useRcaVerdicts } from './useRcaVerdicts'
import { useRcaPhases } from './useRcaPhases'
import type { RootCauseAnalysisModel } from './useRootCauseAnalysis'
import './RootCause.css'

interface Props {
  testId: string
  model: RootCauseAnalysisModel
  report: RunArchiveReport | null
  history: MetricsHistoryPoint[]
  historyLoading?: boolean
  canAnalyze: boolean
  // baselineTestId and baselineName name the report's comparison baseline,
  // which a re-analysis is judged against.
  baselineTestId?: string
  baselineName?: string
  route: RootCauseRouteState
  onRouteChange: (next: RootCauseRouteState) => void
  // liveSummary is the run's root-cause summary, kept current while its
  // newest analysis is queued or running; it says when an automatic
  // analysis is on its way before any has completed.
  liveSummary?: ReportRootCauseSummary
  // onCopyLink copies the report's link, which names the analysis,
  // hypothesis and window shown.
  onCopyLink?: () => void
  // settingsHref opens the project's analysis settings, for those who may
  // change them.
  settingsHref?: string
  // projectId is the run's project, whose dependency mappings the panel lists
  // for those who read the run and lets those who may analyze it decide.
  projectId?: string
  // canAcceptCauses lets a project administrator accept a cause for a time.
  canAcceptCauses?: boolean
  // scenarioId is the scenario the run is of, with whose other runs its causes
  // are compared.
  scenarioId?: string
  // monitorEvidenceHref opens the report's archived monitor evidence;
  // monitorSourcesHref the project's monitor sources, for those who manage
  // them.
  monitorEvidenceHref?: string
  monitorSourcesHref?: string
  // hypothesisActions hand a hypothesis to the report's other tools; only
  // editors get them.
  hypothesisActions?: RcaHypothesisActions
}

// RcaHypothesisActions hand a hypothesis to the report's other tools. Each
// resolves to a short message for the person who asked, or rejects with an
// error to show.
export interface RcaHypothesisActions {
  recordFinding: (hypothesis: RcaHypothesis, assessment: RcaAssessment) => Promise<string>
  annotate: (hypothesis: RcaHypothesis, assessment: RcaAssessment) => Promise<string>
  addNote: (hypothesis: RcaHypothesis, assessment: RcaAssessment) => void
}

const RcaMappings = lazy(() => import('./RcaMappings'))
const RcaMetricKinds = lazy(() => import('./RcaMetricKinds'))

// RcaUndecidedMappings lead from a hypothesis to the mappings whose approval
// would help it, where they are decided.
function RcaUndecidedMappings({ assessment, hypothesis, onReviewMapping }: { assessment: RcaAssessment; hypothesis: RcaHypothesis; onReviewMapping?: (opportunity: RcaMappingOpportunity) => void }) {
  const ids = hypothesis.mapping_opportunity_ids || []
  const opportunities = (assessment.mapping_opportunities || []).filter(o => ids.includes(o.id))
  if (opportunities.length === 0) return null
  return <div><strong>Undecided {opportunities.length === 1 ? 'mapping' : 'mappings'}:</strong>
    <ul aria-label="Undecided mappings">{opportunities.map(o => {
      const impact = o.impact?.find(i => i.hypothesis_id === hypothesis.id)
      const text = `If ${o.dependency} is ${rcaMappingTargetText(o)}, approving that would ${impact ? rcaMappingImpactText(impact) : 'help this hypothesis'}.`
      return <li key={o.id}>{text}{onReviewMapping && <> <button type="button" className="btn btn-sm btn-ghost" aria-label={`Review mapping: ${o.dependency} is ${rcaMappingTargetText(o)}`} onClick={() => onReviewMapping(o)}>Review mapping</button></>}</li>
    })}</ul>
  </div>
}

// rcaLinkedCandidate is an opportunity of this analysis as the mappings list
// has it, with this run as the one it was seen in.
function rcaLinkedCandidate({ impact, ...offer }: RcaMappingOpportunity, testId: string, response: RcaAnalysisResponse | null): RcaMappingCandidate {
  return { ...offer, run_count: 1, runs: [{ ...response?.request, test_id: testId, analysis_id: response?.analysis_id || '', gain: offer.gain, impact }] }
}

function HypothesisCard({ assessment, hypothesis, told, selected, onInvestigate, onClose, handoff, actions, verdicts, acceptance, onReviewMapping }: {
  onReviewMapping?: (opportunity: RcaMappingOpportunity) => void
  assessment: RcaAssessment
  hypothesis: RcaHypothesis
  // The hypothesis as the server words it.
  told?: ReportRootCauseHypothesis
  selected: boolean
  onInvestigate: () => void
  onClose: () => void
  // handoff reads the hypothesis as a ticket, in Markdown.
  handoff: () => Promise<string>
  actions?: RcaHypothesisActions
  // What analysts said of it.
  verdicts: RcaAnalystVerdict[]
  // acceptance says that its cause is accepted, and changes that.
  acceptance?: ReactNode
}) {
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<{ text: string; error: boolean } | null>(null)
  // Opening a hypothesis (here, from the run summary or from a link) moves
  // focus to it: its Investigate button is replaced, and the investigation
  // it opens follows it.
  const itemRef = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (selected) itemRef.current?.focus()
  }, [selected])
  const act = async (run: () => Promise<string>) => {
    setBusy(true)
    setMessage(null)
    try {
      setMessage({ text: await run(), error: false })
    } catch (err) {
      setMessage({ text: err instanceof Error ? err.message : 'The action failed', error: true })
    } finally {
      setBusy(false)
    }
  }
  const copyHandoff = async () => {
    if (await copyTextToClipboard(await handoff())) return 'Copied as a ticket, in Markdown.'
    throw new Error('The browser did not let the ticket be copied.')
  }
  const anomaly = (id: string) => assessment.anomalies.find(a => a.id === id)
  const label = (id: string) => rcaSymptomLabel(assessment, id)
  const title = rcaSignatureLabel(hypothesis.signature)
  // One line per cause and relation: a cause that preceded several changes
  // (or the same series' changes at different onsets) is read once.
  const chainGroups = new Map<string, { cause: string; relation: string; detail: string; effects: string[] }>()
  for (const step of hypothesis.chain) {
    const cause = anomaly(step.from)
    const causeText = `${label(step.from)}${cause ? ` (${formatRcaEffect(cause)})` : ''}`
    const relation = rcaRelationText(step.relation)
    const detail = rcaTemporalText(step.temporal)
    const key = `${causeText}\u0000${relation}\u0000${detail}`
    const group = chainGroups.get(key) || { cause: causeText, relation, detail, effects: [] }
    group.effects.push(label(step.to))
    chainGroups.set(key, group)
  }
  const path = rcaHypothesisPath(assessment, hypothesis)
  const events = hypothesis.supporting.filter(ref => ref.title)
  const chain = [
    ...[...chainGroups].map(([key, g]) => ({ key, text: `${g.cause} ${g.relation} ${rcaCollapseLabels(g.effects).join(', ')}${g.detail}` })),
    ...rcaStateLines(hypothesis, assessment).map(text => ({ key: text, text })),
  ]
  return (
    <li ref={itemRef} tabIndex={selected ? -1 : undefined} className={`rca-hypothesis${selected ? ' rca-hypothesis-selected' : ''}`} aria-label={`Hypothesis ${hypothesis.rank}: ${title}`}>
      <div className="rca-hypothesis-heading">
        <h4><span className="rca-rank">#{hypothesis.rank}</span> {title}</h4>
        <span title={hypothesis.confidence_reasons[0] ? rcaSeriesInWords(assessment, hypothesis.confidence_reasons[0], rcaReasonText) : undefined}><RcaBadge tone={rcaTone(hypothesis.confidence)}>{rcaConfidenceLabel(hypothesis.confidence)}</RcaBadge></span>
        {told?.severity && <span title={told.impact?.[0]}><RcaBadge tone={rcaTone(told.severity)}>{rcaImpactLabel(told.severity)}</RcaBadge></span>}
        {told?.accepted && <span title={told.accepted.text}><RcaBadge tone="info">Accepted</RcaBadge></span>}
        {selected
          ? <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Close investigation</button>
          : <button type="button" className="btn btn-sm btn-secondary" onClick={onInvestigate}>Investigate</button>}
      </div>
      {acceptance}
      <RcaCurrentVerdicts verdicts={verdicts} />
      <p><strong>Explains:</strong> {rcaCollapseLabels(hypothesis.symptoms.map(label)).join('; ') || 'No symptom recorded'}</p>
      {(told?.impact?.length ?? 0) > 0 && <div><strong>Impact:</strong><ul aria-label="Impact">{told!.impact!.map(line => <li key={line}>{line}</li>)}</ul></div>}
      {rcaHypothesisRelations(hypothesis, assessment).map(line => <p key={line}><strong>Related causes:</strong> {line}</p>)}
      {hypothesis.explains_pct != null && <p><strong>Added time:</strong> {rcaAddedTimeText(hypothesis)}</p>}
      {path && <p><strong>Path:</strong> {path}</p>}
      {chain.length > 0 && <ul className="rca-chain" aria-label="Evidence chain">{chain.map(line => <li key={line.key}>{line.text}</li>)}</ul>}
      {hypothesis.confidence_cap && <p><strong>Confidence limited:</strong> {rcaSeriesInWords(assessment, hypothesis.confidence_cap.reason, rcaReasonText)}</p>}
      <details>
        <summary>Why {rcaConfidenceLabel(hypothesis.confidence).toLowerCase()}</summary>
        <ul>{hypothesis.confidence_reasons.map((reason, i) => <li key={i}>{rcaSeriesInWords(assessment, reason, rcaReasonText)}</li>)}</ul>
      </details>
      {told?.probability_text && <p><strong>Probability:</strong> {told.probability_text}</p>}
      <RcaUndecidedMappings assessment={assessment} hypothesis={hypothesis} onReviewMapping={onReviewMapping} />
      <p><strong>Contradicting evidence:</strong> {hypothesis.contradicting.length ? hypothesis.contradicting.map((ref, i) => <code key={i} className="rca-locator">{rcaEvidenceLabel(ref)}</code>) : 'None found.'}</p>
      {events.length > 0 && <div><strong>Recorded events:</strong><ul aria-label="Recorded events">{events.map((ref, i) => {
        const link = rcaEvidenceLink(ref)
        return <li key={i}>{link ? <a href={link} target="_blank" rel="noopener noreferrer">{rcaEvidenceLabel(ref)}</a> : rcaEvidenceLabel(ref)}</li>
      })}</ul></div>}
      {hypothesis.competing.length > 0 && <p><strong>Also supported:</strong> {hypothesis.competing.map(rcaSignatureLabel).join(', ')}</p>}
      <p className="rca-falsification"><strong>Would disprove it:</strong> {hypothesis.falsification || 'No falsification check is defined for this signature.'}</p>
      {told?.disproof && <p><strong>Disproof check:</strong> {told.disproof}</p>}
      {(told?.next_steps?.length ?? 0) > 0 && <div><strong>Next steps:</strong><ol aria-label="Next steps">{told!.next_steps!.map(step => {
        const link = rcaWebLink(step.url)
        return <li key={`${step.text} ${step.connection_id || ''}`}>{link ? <a href={link} target="_blank" rel="noopener noreferrer">{step.text}</a> : step.text}</li>
      })}</ol></div>}
      {told?.owner && <p><strong>Likely owner:</strong> {told.owner}</p>}
      {hypothesis.limitations.length > 0 && <ul className="rca-limitations" aria-label="Hypothesis limitations">{hypothesis.limitations.map((item, i) => <li key={i}>{rcaSeriesInWords(assessment, item, rcaLimitationText)}</li>)}</ul>}
      <div className="rca-hypothesis-actions" role="group" aria-label={`Use hypothesis ${hypothesis.rank}`}>
        <button type="button" className="btn btn-sm btn-ghost" disabled={busy} title="What, where, when, evidence, next steps and exemplar traces, for whoever can fix it" onClick={() => void act(copyHandoff)}>Copy as ticket</button>
        {actions && <>
          <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => void act(() => actions.recordFinding(hypothesis, assessment))}>Record as finding</button>
          <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => void act(() => actions.annotate(hypothesis, assessment))}>Annotate timeline</button>
          <button type="button" className="btn btn-sm btn-ghost" disabled={busy} onClick={() => actions.addNote(hypothesis, assessment)}>Add test note</button>
        </>}
        {message && <span className={message.error ? 'run-report-error' : 'run-report-muted'} role={message.error ? 'alert' : 'status'}>{message.text}</span>}
      </div>
    </li>
  )
}

// A check that version 1 decided was read by version 2 as well, so without
// advisories it passed both. A critique from before the versions has neither.
function rcaPassedOnlyOlderCheck(check: RcaCritique['check']): boolean {
  if (check?.check_version === 2) return false
  return check?.check_version !== 1 || Boolean(check.advisories?.length)
}

// RcaCritiques lists the reviews stored for an analysis. Each passed the
// narration check against the analysis's bundle, and one that passed only its
// older version says so; none changes the analysis.
function RcaCritiques({ testId, analysisId }: { testId: string; analysisId: string }) {
  const api = useApi()
  const [critiques, setCritiques] = useState<RcaCritique[]>([])
  useEffect(() => {
    const controller = new AbortController()
    setCritiques([])
    api.getRootCauseCritiques(testId, analysisId, { signal: controller.signal })
      .then(r => { if (!controller.signal.aborted) setCritiques(Array.isArray(r?.critiques) ? r.critiques : []) })
      .catch(() => { if (!controller.signal.aborted) setCritiques([]) })
    return () => controller.abort()
  }, [api, analysisId, testId])
  if (critiques.length === 0) return null
  return (
    <details className="rca-critiques">
      <summary>Critiques ({critiques.length})</summary>
      <p className="run-report-muted">Reviews of this analysis by agents or analysts. The IDs, numbers and times in each were checked against the analysis's evidence. The check does not read every wording, so a cause a review states may still go further than the analysis does. None changes it.</p>
      <ul>{critiques.map(c => (
        <li key={c.id}>
          <strong>{c.author_kind === 'agent' ? `Agent${c.model ? ` (${c.model})` : ''}` : 'Analyst'}</strong>{c.created_by ? ` · ${c.created_by}` : ''} · {formatRcaTime(c.created_at)}
          <p>{c.narrative}</p>
          {rcaPassedOnlyOlderCheck(c.check) && <p className="run-report-muted">Passed only the older check, which does not compare each statement with what it cites.{c.check?.advisories?.length ? ` The current check does not accept ${c.check.advisories.length === 1 ? 'one thing' : `${c.check.advisories.length} things`} in it.` : ''}</p>}
        </li>
      ))}</ul>
    </details>
  )
}

// RcaOverview is the run's timeline when no hypothesis is open: its
// largest changes, its suspect and invalid spans and its load steps, with a
// focus control for each change. It reads the same whether or not a cause
// is supported.
function RcaOverview({ testId, assessment, report, history, historyLoading, window, onWindowChange }: {
  testId: string
  assessment: RcaAssessment
  report: RunArchiveReport | null
  history: MetricsHistoryPoint[]
  historyLoading?: boolean
  window: RcaWindow | null
  onWindowChange: (window: RcaWindow | null) => void
}) {
  const changes = useMemo(() => rcaLargestChanges(assessment, 5), [assessment])
  const involved = useMemo(() => changes.map(anomaly => ({ anomaly, role: 'anomaly' as const })), [changes])
  const timeline = useRcaPhases(testId, report, assessment.detection)
  const concerns = useMemo(() => rcaValidityConcerns(assessment.validity.windows), [assessment.validity.windows])
  return (
    <section className="rca-overview" aria-label="Largest changes" data-report-focus="rca-changes">
      <div className="rca-investigation-heading">
        <h3>Largest changes</h3>
        {changes.length > 0 && <div className="rca-window-controls" role="group" aria-label="Time window">
          <span className="run-report-muted">Window: {window ? `${formatRcaTime(window.start)} to ${formatRcaTime(window.end)}` : 'Whole run'}</span>
          {changes.map(anomaly => {
            const w = rcaAnomalyWindow(anomaly)
            return <button key={anomaly.id} type="button" className="btn btn-sm btn-ghost" aria-pressed={sameRcaWindow(window, w)} onClick={() => onWindowChange(w)}>Focus {rcaSeriesLabel(assessment, anomaly.series)} at {formatRcaClock(anomaly.onset)}</button>
          })}
          <button type="button" className="btn btn-sm btn-ghost" aria-pressed={!window} onClick={() => onWindowChange(null)}>Whole run</button>
        </div>}
      </div>
      {changes.length === 0
        ? <p className="run-report-muted">No series changed beyond its own spread. Coverage below lists what could not be judged.</p>
        : <p className="run-report-muted">The {changes.length === 1 ? 'change' : `${changes.length} changes`} that moved furthest from their own spread, whether or not a hypothesis explains them.</p>}
      <RcaTimeline assessment={assessment} history={history} anomalies={involved} phases={timeline.phases} phasesInferred={timeline.inferred} validity={concerns} window={window} loading={historyLoading} />
    </section>
  )
}

// RcaCoverageList lists evidence coverage, naming the monitor sources that
// left a gap with links to their archived evidence and, for those who manage
// them, the project's monitor sources.
function RcaCoverageList({ coverage, monitorEvidenceHref, monitorSourcesHref }: { coverage: RcaCoverage[]; monitorEvidenceHref?: string; monitorSourcesHref?: string }) {
  return (
    <ul className="rca-coverage">{coverage.map((c, i) => {
      const gaps = (c.sources || []).filter(source => source.reason)
      return (
        <li key={i}><RcaBadge tone={rcaTone(c.status)}>{rcaStatusLabel(c.status)}</RcaBadge> {rcaStatusLabel(c.evidence)}{c.detail ? `: ${c.detail}` : ''}
          {gaps.length > 0 && <ul className="rca-coverage-sources" aria-label="Monitor sources with gaps">{gaps.map(source => (
            <li key={source.id}>{source.pack || 'Monitor'} source <code>{source.id}</code>{source.required ? ' (required)' : ''}: {rcaStatusLabel(source.reason || '')}
              {monitorEvidenceHref && <> · <a href={monitorEvidenceHref}>Archived monitor evidence</a></>}
              {monitorSourcesHref && <> · <a href={monitorSourcesHref}>Monitor sources</a></>}
            </li>
          ))}</ul>}
        </li>
      )
    })}</ul>
  )
}

// RcaNarrativeText is the analysis told in the server's words, the ones every
// export and notification uses; only its times are written in the page's zone.
function RcaNarrativeText({ narrative }: { narrative: RcaNarrative }) {
  return <>
    <p className="rca-explanation">{narrative.headline}</p>
    <dl className="rca-narrative" aria-label="What the analysis found">{narrative.claims.map((claim, i) => (
      <div key={i}><dt>{rcaClaimLabel(claim.kind)}</dt><dd>{rcaClaimText(claim, formatRcaTime)}</dd></div>
    ))}</dl>
  </>
}

// RootCausePanel presents a run's generated root-cause assessment in
// Diagnostics: the analysis and the run's validity, the ranked hypotheses
// with what would disprove each, the run's largest changes on its timeline,
// coverage and limitations, and the drill-down for the hypothesis the route
// names. Analyst findings stay in the report annotations, apart from this.
export default function RootCausePanel({ testId, model, report, history, historyLoading, canAnalyze, baselineTestId, baselineName, route, onRouteChange, liveSummary, onCopyLink, settingsHref, projectId, canAcceptCauses = false, scenarioId, monitorEvidenceHref, monitorSourcesHref, hypothesisActions }: Props) {
  const api = useApi()
  const [enrich, setEnrich] = useState(false)
  const [browserSymptoms, setBrowserSymptoms] = useState(false)
  const [metricKindsOpen, setMetricKindsOpen] = useState(false)
  const [mappings, setMappings] = useState<{ open: boolean; linked?: RcaMappingCandidate }>({ open: false })
  // What a cancel here came to; it takes the focus the removed button had.
  const [cancelNotice, setCancelNotice] = useState<{ testId: string; id: string; text: string } | null>(null)
  const shownTestID = useRef(testId)
  shownTestID.current = testId
  const noticeRef = useRef<HTMLParagraphElement>(null)
  useEffect(() => {
    if (cancelNotice) noticeRef.current?.focus()
  }, [cancelNotice])
  useEffect(() => setCancelNotice(null), [testId])
  const { response, loading, error } = model
  const verdicts = useRcaVerdicts(testId, response?.presented && response.assessment ? response.analysis_id : undefined)
  // Only a project that presents v2 shows the panel. Until a response says
  // so, it shows only for a link that names an analysis.
  if (response && !response.presented) {
    // An analyst learns the capability exists and who turns it on; others
    // see nothing.
    if (!canAnalyze) return null
    return <p className="run-report-muted" role="note">{response.analysis_enabled === true
      ? 'Root-cause analyses run for this project, but their results are not shown. '
      : 'Root-cause analysis is not enabled for this project. '}{settingsHref
      ? <>{response.analysis_enabled === true ? 'Show them' : 'Turn it on'} in <a href={settingsHref}>Settings › Workspaces › Project analysis</a>.</>
      : `A project administrator ${response.analysis_enabled === true ? 'shows them' : 'turns it on'} in Settings › Workspaces › Project analysis.`}</p>
  }
  if (!response && !(route.analysis || route.hypothesis)) return null
  const assessment = response?.assessment
  const pinned = response?.analysis_id ? { analysis: response.analysis_id, rev: response.revision ? String(response.revision) : undefined } : {}
  const selected = assessment?.hypotheses.find(h => h.id === route.hypothesis)
  const faults = assessment ? rcaFaultLines(assessment) : []
  const unexplained = assessment ? rcaUnexplainedLabels(assessment) : []
  const window = parseRcaWindow(route.window)
  const pending = response?.state === 'queued' || response?.state === 'running'
  // The newest analysis may be queued or running (an automatic one, say)
  // while the panel shows the newest completed one, or none.
  const latest = liveSummary?.latest
  const newerPending = Boolean(latest && (latest.state === 'queued' || latest.state === 'running') && latest.analysis_id !== response?.analysis_id)
  // A project can present saved analyses without computing new ones; the
  // controls then say so instead of offering a request that is refused.
  const analysisEnabled = response?.analysis_enabled !== false

  const investigate = (h: RcaHypothesis) => {
    const span = assessment ? rcaHypothesisWindow(h, assessment.anomalies) : null
    onRouteChange({ ...pinned, hypothesis: h.id, window: span ? formatRcaWindow(span) : undefined })
  }
  const reanalyze = async () => {
    setCancelNotice(null)
    const next = await model.request({ enrich, ...(browserSymptoms ? { browser_symptoms: true } : {}), ...(baselineTestId ? { baseline_test_id: baselineTestId } : {}) })
    if (!next?.analysis_id) return
    if (next.analysis_id === route.analysis) model.reload()
    else onRouteChange({ analysis: next.analysis_id, rev: next.revision ? String(next.revision) : undefined, hypothesis: undefined, window: undefined })
  }
  const cancel = async (id: string) => {
    const ended = await model.cancel(id)
    // A reply that arrives after the page moved to another run is not its news.
    if (ended && shownTestID.current === testId) setCancelNotice({ testId, id, text: `Analysis revision ${ended.revision ?? ''} ${ended.state === 'cancelled' ? 'was cancelled before it completed' : 'had already ended'}.` })
  }
  const cancelButton = (id: string | undefined) => canAnalyze && id
    ? <> <button type="button" className="btn btn-sm btn-ghost" disabled={model.cancelling} onClick={() => void cancel(id)}>{model.cancelling ? 'Cancelling…' : 'Cancel analysis'}</button></>
    : null
  const detection = assessment?.detection
  // The outcome sits beside the heading. A supported outcome says how many
  // hypotheses and how confident the leading one is, so one low-confidence
  // hypothesis does not read as an established cause.
  const leading = assessment?.hypotheses[0]
  const outcomeText = assessment?.outcome === 'supported' && leading
    ? assessment.hypotheses.length === 1
      ? `One supported hypothesis · ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
      : `${assessment.hypotheses.length.toLocaleString()} supported hypotheses · #1 has ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
    : rcaOutcomeLabel(assessment?.outcome || '')
  const outcomeTone = assessment?.outcome === 'supported' && leading ? rcaTone(leading.confidence) : 'warning'
  const judged = detection ? detection.series_evaluated + detection.series_excluded : 0
  const contributed = (assessment?.anomalies || []).filter(a => a.contributions?.length)
  const responses = assessment?.load_response || []
  const changes = assessment?.changes || []
  const chosen = rcaBaselineSelectionText(assessment?.baseline_selection)
  const bends = responses.map(r => rcaLoadResponseText(assessment!, r)).filter(Boolean)
  const observations = response?.view?.observations || []
  const breached = assessment ? rcaBreachedTargets(assessment, formatRcaTime) : []
  const failed = (assessment?.anomalies || []).filter(a => rcaErrorDetails(a, formatRcaTime).length > 0)

  return (
    <section className="run-report-panel rca-panel" aria-label="Root cause" data-report-focus="root-cause">
      <div className="run-report-section-heading rca-panel-heading">
        <div>
          <div className="rca-panel-title">
            <h2>Root cause</h2>
            {assessment && <RcaBadge tone={outcomeTone}>{outcomeText}</RcaBadge>}
          </div>
          <p className="run-report-muted">Generated from the run's archived evidence{response?.revision ? ` · ${rcaOriginLabel(response.origin).toLowerCase()} analysis, revision ${response.revision}` : ''}{response?.completed_at ? ` · ${formatRcaTime(response.completed_at)}` : ''}.</p>
        </div>
        <div className="rca-panel-actions">
          {route.analysis && <button type="button" className="btn btn-sm btn-ghost" onClick={() => onRouteChange({ analysis: undefined, rev: undefined, hypothesis: undefined, window: undefined })}>Show latest analysis</button>}
          {onCopyLink && response?.analysis_id && <button type="button" className="btn btn-sm btn-ghost" onClick={onCopyLink}>Copy analysis link</button>}
          {canAnalyze && !analysisEnabled && <span className="run-report-muted" role="note">New analyses are not enabled for this project; saved ones stay readable.</span>}
          {canAnalyze && analysisEnabled && <>
            <label className="rca-enrich" title="Freeze the archive, monitor sources and datasets as they are now, then analyze that copy. Use it after late monitoring evidence arrived."><input type="checkbox" checked={enrich} onChange={e => setEnrich(e.target.checked)} /> Capture evidence afresh</label>
            <label className="rca-enrich" title="For a run of browser pages: judge how fast they showed their content (LCP) and answered input (INP) as latency. Used only when no transaction or action has enough results at one load to be judged itself."><input type="checkbox" checked={browserSymptoms} onChange={e => setBrowserSymptoms(e.target.checked)} /> Page metrics as symptoms</label>
            {baselineTestId && <span className="rca-enrich">Against baseline {baselineName || baselineTestId}</span>}
            <button type="button" className="btn btn-sm btn-secondary" disabled={model.requesting || pending || newerPending} onClick={() => void reanalyze()}>{model.requesting ? 'Starting…' : response?.state === 'none' ? 'Analyze' : 'Re-analyze'}</button>
          </>}
        </div>
      </div>
      {model.requestError && <p className="run-report-error" role="alert">{model.requestError}</p>}
      {loading && !response && <p role="status">Loading the root-cause analysis…</p>}
      {error && <p className="run-report-error" role="alert">{error} <button type="button" className="btn btn-sm btn-ghost" onClick={model.reload}>Retry</button></p>}
      {newerPending && latest && <p><span role="status">{rcaOriginLabel(latest.origin)} analysis revision {latest.revision} is {latest.state}; it replaces this view when it completes.</span>{cancelButton(latest.analysis_id)}</p>}
      {response?.state === 'none' && !newerPending && (latest?.state === 'failed'
        ? <p className="run-report-error" role="alert">The run's {rcaOriginLabel(latest.origin).toLowerCase()} analysis failed.{canAnalyze && analysisEnabled ? ' Analyze to try again.' : ''}</p>
        : <p>No root-cause analysis has completed for this run.{canAnalyze && analysisEnabled ? ' Analyze it to rank the likely causes.' : ''}</p>)}
      {pending && <p><span role="status">Analysis revision {response?.revision} is {response?.state}…</span>{cancelButton(response?.analysis_id)}</p>}
      {cancelNotice?.testId === testId && <p ref={noticeRef} role="status" tabIndex={-1}>{cancelNotice.text}</p>}
      {response?.state === 'failed' && <p className="run-report-error" role="alert">The analysis failed: {response.error || 'no reason was recorded'}.</p>}
      {response?.state === 'cancelled' && cancelNotice?.id !== response.analysis_id && <p>This analysis was cancelled before it completed.</p>}
      {route.rev && response?.revision && String(response.revision) !== route.rev && <p className="run-report-muted" role="note">The link named revision {route.rev}; showing revision {response.revision}.</p>}
      {response?.archive_changed && <p className="run-report-muted" role="note">This analysis judged an earlier revision of the run's archive; evidence archived since is not in it.{canAnalyze && analysisEnabled ? ' Re-analyze to include it.' : ''}</p>}
      {assessment && <>
        <dl className="rca-facts">
          <div><dt>Analysis</dt><dd>{rcaOriginLabel(response?.origin)} · revision {response?.revision ?? assessment.revision}{assessment.inputs.browser_symptoms ? ' · page metrics asked for as symptoms' : ''}</dd></div>
          <div><dt>Run validity</dt><dd><RcaBadge tone={rcaTone(assessment.validity.verdict)}>{rcaValidityLabel(assessment.validity.verdict)}</RcaBadge></dd></div>
          <div><dt>Series judged</dt><dd>{detection ? `${formatNumber(detection.series_evaluated, 0)} of ${formatNumber(judged, 0)} · ${rcaStatusLabel(detection.status)}` : 'Not run'}</dd></div>
          <div><dt>Anomalies</dt><dd>{rcaAnomalyCountText(assessment)}</dd></div>
        </dl>
        {response?.view?.decision && <p><strong>Decision needed:</strong> {response.view.decision}</p>}
        {response?.view?.narrative && <RcaNarrativeText narrative={response.view.narrative} />}
        {assessment.validity.reasons.length > 0 && <ul className="rca-validity-reasons" aria-label="Validity reasons">{assessment.validity.reasons.map((reason, i) => <li key={i}>{rcaValidityReasonLabel(reason)}</li>)}</ul>}
        {assessment.acceptance.details.length > 0 && <details><summary>Acceptance: {rcaStatusLabel(assessment.acceptance.status)} ({assessment.acceptance.details.length} details)</summary><ul>{assessment.acceptance.details.map((detail, i) => <li key={i}>{detail}</li>)}</ul></details>}

        <h3>Hypotheses</h3>
        {assessment.hypotheses.length > 0 && <p className="run-report-muted rca-ranking">{rcaRankingSentence(assessment.hypotheses.length)}</p>}
        {assessment.hypotheses.length === 0
          ? <p>{assessment.outcome === 'insufficient_evidence' ? 'Too little evidence was measured to judge any cause. See coverage below for what was missing.' : 'No cause the evidence supports was found.'}</p>
          : <ol className="rca-hypotheses">{assessment.hypotheses.map(h => <HypothesisCard key={h.id} assessment={assessment} hypothesis={h} told={rcaToldHypothesis(response, h.id)} selected={h.id === selected?.id} handoff={() => api.getRootCauseHandoff(testId, response?.analysis_id || assessment.analysis_id, h.id)} actions={hypothesisActions}
              verdicts={verdicts.verdicts.filter(v => v.hypothesis_id === h.id)}
              acceptance={(told => told && response?.analysis_id && <RcaAcceptance hypothesis={told} projectId={projectId} testId={testId} analysisId={response.analysis_id} canAccept={canAcceptCauses} onChange={model.reload} />)(rcaToldHypothesis(response, h.id))}
              onReviewMapping={projectId && analysisEnabled ? opportunity => setMappings({ open: true, linked: rcaLinkedCandidate(opportunity, testId, response) }) : undefined}
              onInvestigate={() => investigate(h)} onClose={() => onRouteChange({ ...pinned, hypothesis: undefined, window: undefined })} />)}</ol>}
        {(response?.view?.change_tests?.length ?? 0) > 0 && <details>
          <summary>Changes tested against chance</summary>
          <ul aria-label="Changes tested against chance">{response!.view!.change_tests!.map(line => <li key={line}>{line}</li>)}</ul>
        </details>}
        {(response?.view?.confidence_model?.length ?? 0) > 0 && <details>
          <summary>How confidence was measured</summary>
          <ul aria-label="How confidence was measured">{response!.view!.confidence_model!.map(line => <li key={line}>{line}</li>)}</ul>
        </details>}
        {faults.length > 0 && <div><strong>Faults and what follows from them:</strong><ul aria-label="Faults">{faults.map(line => <li key={line}>{line}</li>)}</ul></div>}
        {unexplained.length > 0 && <p><strong>Not explained:</strong> {unexplained.join('; ')}</p>}
        {route.hypothesis && !selected && <p className="run-report-muted" role="note">The linked hypothesis is not in this analysis.</p>}
        {selected
          ? <RootCauseInvestigation key={selected.id} testId={testId} assessment={assessment} hypothesis={selected} window={window} report={report} history={history} historyLoading={historyLoading}
              onWindowChange={w => onRouteChange({ ...pinned, hypothesis: selected.id, window: w ? formatRcaWindow(w) : undefined })} />
          : <RcaOverview testId={testId} assessment={assessment} report={report} history={history} historyLoading={historyLoading} window={window}
              onWindowChange={w => onRouteChange({ ...pinned, hypothesis: undefined, window: w ? formatRcaWindow(w) : undefined })} />}

        {projectId && analysisEnabled && <details open={mappings.open} onToggle={event => { const open = event.currentTarget.open; setMappings(current => current.open === open ? current : { open }) }}>
          <summary>Dependency mappings{assessment.mapping_opportunities?.length ? ` (${assessment.mapping_opportunities.length} undecided in this run)` : ''}</summary>
          {mappings.open && <LazyLoadBoundary title="The dependency mappings could not be loaded.">
            <Suspense fallback={<LoadingState what="mappings" inline />}><RcaMappings key={projectId} projectId={projectId} canEdit={canAnalyze} linked={mappings.linked} /></Suspense>
          </LazyLoadBoundary>}
        </details>}
        {projectId && analysisEnabled && <details open={metricKindsOpen} onToggle={event => setMetricKindsOpen(event.currentTarget.open)}>
          <summary>What metrics measure</summary>
          {metricKindsOpen && <LazyLoadBoundary title="The metric decisions could not be loaded.">
            <Suspense fallback={<LoadingState what="metric decisions" inline />}><RcaMetricKinds key={projectId} projectId={projectId} canEdit={canAnalyze} /></Suspense>
          </LazyLoadBoundary>}
        </details>}
        {breached.length > 0 && <details open>
          <summary>Breached targets ({breached.length})</summary>
          <ul>{breached.map(t => <li key={t.id}><RcaBadge tone={t.status === 'fail' ? 'danger' : 'warning'}>{t.status === 'fail' ? 'Failed' : 'Warning'}</RcaBadge> {t.text}
            <ul>{t.findings.map((finding, i) => <li key={i}>{finding}</li>)}</ul></li>)}</ul>
        </details>}
        {contributed.length > 0 && <details open>
          <summary>Steps behind each change ({contributed.length})</summary>
          <p className="run-report-muted">Each step's part of the change of its transaction's mean. Steps that run in parallel can add up to more than 100%.</p>
          {contributed.map(a => <div key={a.id}>
            <p><strong>{rcaSeriesLabel(assessment, a.series)}</strong> {formatRcaEffect(a)} from {formatRcaTime(a.onset)}, against {rcaAgainst(a)}</p>
            <ul>{a.contributions!.map((c, i) => <li key={i}>{rcaContributionText(a, c)}</li>)}</ul>
          </div>)}
        </details>}
        {(assessment.attributions || []).length > 0 && <details open>
          <summary>Where the added time went ({assessment.attributions!.length})</summary>
          <p className="run-report-muted">By phase, and again by call: each adds up to the change. It says where the time went, not why.</p>
          {assessment.attributions!.map(x => <div key={x.symptom}>
            <p><strong>{rcaSymptomLabel(assessment, x.symptom)}</strong>, against {x.against === 'baseline_run' ? 'the baseline run' : 'earlier intervals at the same load'}</p>
            <ul>{rcaAttributionLines(x, formatRcaTime).map((line, i) => <li key={i}>{line}</li>)}</ul>
          </div>)}
        </details>}
        {failed.length > 0 && <details open>
          <summary>Results behind each change ({failed.length})</summary>
          {failed.map(a => <div key={a.id}>
            <p><strong>{rcaSeriesLabel(assessment, a.series)}</strong> {formatRcaEffect(a)} from {formatRcaTime(a.onset)}, against {rcaAgainst(a)}</p>
            <ul>{rcaErrorDetails(a, formatRcaTime).map((line, i) => <li key={i}>{line}</li>)}</ul>
          </div>)}
        </details>}
        <details>
          <summary>Anomalies ({assessment.anomalies.length})</summary>
          {assessment.anomalies.length === 0 ? <p className="run-report-muted">No anomaly was detected.</p> : (
            <div className="table-viewport-wrap">
              <table className="rca-table" data-table-pagination="off">
                <thead><tr><th scope="col">Series</th><th scope="col">Change</th><th scope="col">Onset</th><th scope="col">Scope</th><th scope="col">Recovered</th></tr></thead>
                <tbody>{assessment.anomalies.map(a => <tr key={a.id}><th scope="row">{rcaSeriesLabel(assessment, a.series)}</th><td>{formatRcaEffect(a)}</td>
                  <td>{formatRcaTime(a.onset)}{a.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(a.onset_uncertainty_ns)}` : ''}</td>
                  <td>{rcaScopeText(a)}</td><td>{a.recovered ? 'Yes' : 'No'}</td></tr>)}</tbody>
              </table>
            </div>
          )}
        </details>
        {response && <RcaDevices testId={testId} response={response} assessment={assessment} />}
        <RcaBrowserBaselineSection baseline={assessment.browser_baseline} selection={assessment.browser_selection} receiptDigest={assessment.inputs.browser_selection} />
        {observations.length > 0 && <details open>
          <summary>Also observed in the run ({observations.length})</summary>
          <p className="run-report-muted">What the run's report shows beside this analysis. None of it is ranked as a cause.</p>
          <ul aria-label="Observations">{observations.map((o, i) => <li key={i}>{rcaObservationText(o)}<br />{o.text}</li>)}</ul>
        </details>}
        <RcaCauseTable assessment={assessment} view={response?.view} monitorSourcesHref={monitorSourcesHref} />
        <details data-report-focus="rca-coverage">
          <summary>Evidence coverage ({assessment.coverage.filter(c => c.status !== 'complete' && c.status !== 'not_used').length} gaps)</summary>
          <RcaCoverageList coverage={assessment.coverage} monitorEvidenceHref={monitorEvidenceHref} monitorSourcesHref={monitorSourcesHref} />
        </details>
        {(assessment.limitations.length > 0 || assessment.validity.limitations.length > 0) && <details data-report-focus="rca-limitations">
          <summary>Limitations ({assessment.limitations.length + assessment.validity.limitations.length})</summary>
          <ul className="rca-limitations">
            {assessment.limitations.map((l, i) => <li key={`${l.code}-${i}`}><strong>{rcaLimitationLabel(l.code)}</strong>{l.detail ? `: ${rcaLimitationDetail(assessment, l)}` : ''}</li>)}
            {assessment.validity.limitations.map((item, i) => <li key={`validity-${i}`}>{rcaLimitationLabel(item)}</li>)}
          </ul>
        </details>}
        {chosen && <p className="run-report-muted">{chosen}</p>}
        {changes.length > 0 && <details>
          <summary>Changed since the baseline ({changes.length})</summary>
          <ul>{changes.map((c, i) => <li key={i}>{rcaRunChangeText(c)}</li>)}</ul>
        </details>}
        {responses.length > 0 && <details open={bends.length > 0}>
          <summary>As the load grew ({bends.length})</summary>
          {bends.length > 0 && <ul>{bends.map((text, i) => <li key={i}>{text}</li>)}</ul>}
          {responses.length > bends.length && <p className="run-report-muted">{responses.length - bends.length} {bends.length > 0 ? 'other ' : ''}series stayed flat or grew only in step with the load, which explains nothing.</p>}
        </details>}
        {responses.length === 0 && (assessment.capacity?.length ?? 0) > 0 && <details>
          <summary>Capacity ({assessment.capacity!.length})</summary>
          <ul>{assessment.capacity!.map((c, i) => <li key={i}>{rcaSeriesLabel(assessment, c.series)}: {c.knee !== undefined ? `latency bends at about ${formatNumber(c.knee, 1)} ${c.load_unit}` : c.reason || 'no knee found'}</li>)}</ul>
        </details>}
        {response?.analysis_id && <RcaHistory testId={testId} analysisId={response.analysis_id} projectId={projectId} scenarioId={scenarioId} />}
        {response?.analysis_id && <RcaVerdicts key={response.analysis_id} testId={testId} analysisId={response.analysis_id} hypotheses={assessment.hypotheses.map(h => ({ id: h.id, label: `#${h.rank} ${rcaSignatureLabel(h.signature)}` }))} model={verdicts} canGive={canAnalyze} />}
        {projectId && <RcaAcceptedCauses key={projectId} projectId={projectId} canAccept={canAcceptCauses} onChange={model.reload} />}
        {response?.analysis_id && <RcaCritiques testId={testId} analysisId={response.analysis_id} />}
        <p className="rca-provenance run-report-muted">Engine {assessment.inputs.engine} · evidence revision {assessment.inputs.evidence_revision}{assessment.inputs.baseline ? ' · with baseline' : ''}{assessment.inputs.browser_selection ? ` · browser selection receipt …${assessment.inputs.browser_selection.slice(-8)}` : ''}</p>
      </>}
    </section>
  )
}
