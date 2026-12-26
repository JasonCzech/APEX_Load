import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { flushSync } from 'react-dom'

import type { RootCauseRouteState } from '../../appRouting'
import type { MetricsHistoryPoint, RunArchiveReport } from '../../types'
import { useApi } from '../../hooks/useApi'
import { copyFetchedTextToClipboard } from '../../utils/clipboardUtils'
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
  formatRcaClock,
  formatRcaEffect,
  formatRcaTime,
  formatRcaWindow,
  parseRcaWindow,
  rcaAnomalyCountText,
  rcaAnomalyWindow,
  rcaClaimLabel,
  rcaClaimText,
  rcaEvidenceLabel,
  rcaEvidenceLink,
  rcaConfidenceLabel,
  rcaHypothesisWindow,
  rcaLargestChanges,
  rcaMappingImpactText, rcaMappingTargetText,
  rcaOriginLabel,
  rcaOutcomeLabel,
  rcaDoubtTimes,
  rcaOnsetText,
  rcaReasonText,
  rcaRankingSentence,
  rcaSeriesInWords,
  rcaSentence,
  rcaSeriesLabel,
  rcaServerText,
  rcaSignatureLabel,
  rcaStatusLabel,
  rcaTone,
  rcaValidityConcerns,
  rcaValidityLabel,
  rcaScopeText,
  rcaValidityReasonLabel,
  sameRcaWindow,
  type RcaWindow,
  rcaHypothesesInOrder,
  rcaImpactLabel,
  rcaObservationText,
  rcaToldHypothesis,
  rcaToldOnset,
  rcaToldRecovery,
  rcaProviderLabel,
  rcaWebLink,
} from './rcaModel'
import { rcaFindingSeverity } from './rcaActions'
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
// has it, with this run as the one it was seen in. A baseline nobody asked for is
// not named when the run is analyzed again, so that it is chosen as before.
function rcaLinkedCandidate({ impact, ...offer }: RcaMappingOpportunity, testId: string, response: RcaAnalysisResponse | null): RcaMappingCandidate {
  const { baseline_test_id: baseline, ...request } = response?.request || {}
  const asked = baseline && !response?.baseline_automatic ? { baseline_test_id: baseline } : {}
  return { ...offer, run_count: 1, runs: [{ ...request, ...asked, test_id: testId, analysis_id: response?.analysis_id || '', gain: offer.gain, impact }] }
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
  // The ticket, for copying by hand, when the browser would not take it.
  const [ticket, setTicket] = useState('')
  const ticketRef = useRef<HTMLTextAreaElement>(null)
  // Opening a hypothesis (here, from the run summary or from a link) moves
  // focus to it: its Investigate button is replaced, and the investigation
  // it opens follows it.
  const itemRef = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (selected) itemRef.current?.focus()
  }, [selected])
  // The buttons keep the focus while one of them works, so they are not disabled.
  const act = async (run: () => Promise<string>) => {
    if (busy) return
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
    setTicket('')
    const reading = handoff()
    if (await copyFetchedTextToClipboard(reading)) return 'Copied as a ticket, in Markdown.'
    const text = await reading
    flushSync(() => setTicket(text))
    ticketRef.current?.focus()
    throw new Error('The browser did not let the ticket be copied. Select it below and copy it.')
  }
  const title = rcaSignatureLabel(hypothesis.signature)
  const events = hypothesis.supporting.filter(ref => ref.title)
  return (
    <li ref={itemRef} tabIndex={selected ? -1 : undefined} className={`rca-hypothesis${selected ? ' rca-hypothesis-selected' : ''}`} aria-label={`Hypothesis ${hypothesis.rank}: ${title}`}>
      <div className="rca-hypothesis-heading">
        <h4><span className="rca-rank">#{hypothesis.rank}</span> {title}</h4>
        <span title={told?.reasons?.[0] && rcaDoubtTimes(told.reasons[0], hypothesis.confidence_cap, formatRcaTime)}><RcaBadge tone={rcaTone(hypothesis.confidence)}>{rcaConfidenceLabel(hypothesis.confidence)}</RcaBadge></span>
        {told?.severity && <span title={told.impact?.[0]}><RcaBadge tone={rcaTone(told.severity)}>{rcaImpactLabel(told.severity)}</RcaBadge></span>}
        {told?.place_only && <RcaBadge tone="info">Where, not why</RcaBadge>}
        {told?.accepted && <span title={rcaServerText(told.accepted.text, formatRcaTime)}><RcaBadge tone="info">Accepted</RcaBadge></span>}
        {selected
          ? <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>Close investigation</button>
          : <button type="button" className="btn btn-sm btn-secondary" onClick={onInvestigate}>Investigate</button>}
      </div>
      {acceptance}
      <RcaCurrentVerdicts verdicts={verdicts} />
      <p><strong>Explains:</strong> {told?.explains?.join('; ') || 'No symptom recorded'}</p>
      {told?.onset && <p><strong>Onset:</strong> {rcaToldOnset(told, formatRcaTime)}</p>}
      {told?.recovery && <p><strong>Recovery:</strong> {rcaToldRecovery(told, formatRcaTime)}</p>}
      {(told?.impact?.length ?? 0) > 0 && <div><strong>Impact:</strong><ul aria-label="Impact">{told!.impact!.map(line => <li key={line}>{line}</li>)}</ul></div>}
      {told?.relation?.map(line => <p key={line}><strong>Related causes:</strong> {line}</p>)}
      {told?.added_time && <p><strong>Added time:</strong> {told.added_time}</p>}
      {(told?.path?.length ?? 0) > 0 && <p><strong>Path:</strong> {told!.path!.join(' → ')}</p>}
      {(told?.chain?.length ?? 0) > 0 && <ul className="rca-chain" aria-label="Evidence chain">{told!.chain!.map(line => <li key={line}>{line}</li>)}</ul>}
      {hypothesis.confidence_cap && <p><strong>Confidence limited:</strong> {rcaDoubtTimes(rcaSeriesInWords(assessment, hypothesis.confidence_cap.reason, rcaReasonText), hypothesis.confidence_cap, formatRcaTime)}</p>}
      <details>
        <summary>Why {rcaConfidenceLabel(hypothesis.confidence).toLowerCase()}</summary>
        <ul>{told?.reasons?.map((reason, i) => <li key={i}>{rcaDoubtTimes(reason, hypothesis.confidence_cap, formatRcaTime)}</li>)}</ul>
      </details>
      {told?.probability_text && <p><strong>Probability:</strong> {told.probability_text}</p>}
      <RcaUndecidedMappings assessment={assessment} hypothesis={hypothesis} onReviewMapping={onReviewMapping} />
      <p><strong>Contradicting evidence:</strong> {told?.contradicting?.length ? told.contradicting.map((text, i) => <code key={i} className="rca-locator">{text}</code>) : 'None found.'}</p>
      {events.length > 0 && <div><strong>Recorded events:</strong><ul aria-label="Recorded events">{events.map((ref, i) => {
        const link = rcaEvidenceLink(ref)
        return <li key={i}>{link ? <a href={link} target="_blank" rel="noopener noreferrer">{rcaEvidenceLabel(ref)}</a> : rcaEvidenceLabel(ref)}</li>
      })}</ul></div>}
      {(told?.competing?.length ?? 0) > 0 && <p><strong>Also supported:</strong> {told!.competing!.join(', ')}</p>}
      <p className="rca-falsification"><strong>Would disprove it:</strong> {hypothesis.falsification || 'No falsification check is defined for this signature.'}</p>
      {told?.disproof && <p><strong>Disproof check:</strong> {told.disproof}</p>}
      {(told?.next_steps?.length ?? 0) > 0 && <div><strong>Next steps:</strong><ol aria-label="Next steps">{told!.next_steps!.map(step => {
        const link = rcaWebLink(step.url)
        return <li key={`${step.text} ${step.connection_id || ''}`}>{link ? <a href={link} target="_blank" rel="noopener noreferrer">{step.text}</a> : step.text}</li>
      })}</ol></div>}
      {told?.owner && <p><strong>Likely owner:</strong> {told.owner}</p>}
      {(told?.limitations?.length ?? 0) > 0 && <ul className="rca-limitations" aria-label="Hypothesis limitations">{told!.limitations!.map((item, i) => <li key={i}>{item}</li>)}</ul>}
      <div className="rca-hypothesis-actions" role="group" aria-label={`Use hypothesis ${hypothesis.rank}`}>
        <button type="button" className="btn btn-sm btn-ghost" aria-disabled={busy || undefined} title="What, where, when, evidence, next steps and exemplar traces, for whoever can fix it" onClick={() => void act(copyHandoff)}>Copy as ticket</button>
        {actions && <>
          <button type="button" className="btn btn-sm btn-ghost" aria-disabled={busy || undefined} title={`Adds a ${rcaFindingSeverity(told?.severity || hypothesis.impact?.severity)} finding, which you can change in the report builder`} onClick={() => void act(() => actions.recordFinding(hypothesis, assessment))}>Record as finding</button>
          <button type="button" className="btn btn-sm btn-ghost" aria-disabled={busy || undefined} onClick={() => void act(() => actions.annotate(hypothesis, assessment))}>Annotate timeline</button>
          <button type="button" className="btn btn-sm btn-ghost" aria-disabled={busy || undefined} onClick={() => { if (!busy) actions.addNote(hypothesis, assessment) }}>Add test note</button>
        </>}
        {message && <span className={message.error ? 'run-report-error' : 'run-report-muted'} role={message.error ? 'alert' : 'status'}>{message.text}</span>}
      </div>
      {ticket && <textarea ref={ticketRef} className="rca-ticket" readOnly rows={8} aria-label={`Ticket for hypothesis ${hypothesis.rank}`} value={ticket} onFocus={event => event.currentTarget.select()} />}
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

// LINK_SETTINGS are the links that a connection's link setting makes.
const LINK_SETTINGS: Readonly<Record<string, string>> = { ui_url: 'Links through Kibana', trace_template: 'Trace links', window_template: 'Time window links', entity_template: 'Entity links' }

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
  // The metric decisions are read when first opened, and stay: closing them loses
  // nothing of what is typed there.
  const [metricKindsOpened, setMetricKindsOpened] = useState(false)
  const [mappings, setMappings] = useState<{ open: boolean; linked?: RcaMappingCandidate }>({ open: false })
  // What a cancel here came to; it takes the focus the removed button had.
  const [cancelNotice, setCancelNotice] = useState<{ testId: string; id: string; route?: string; text: string } | null>(null)
  const shownTestID = useRef(testId)
  shownTestID.current = testId
  const noticeRef = useRef<HTMLParagraphElement>(null)
  // The heading takes the focus of a Retry button, which goes once it is pressed.
  const headingRef = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    // Only the focus that the removed button left behind, not that of a reader who
    // moved on while it was cancelled.
    const active = document.activeElement
    if (cancelNotice && (!active || active === document.body || active.closest('[data-rca-cancel]'))) noticeRef.current?.focus()
  }, [cancelNotice])
  useEffect(() => setCancelNotice(null), [testId])
  const { response, loading, error } = model
  const verdicts = useRcaVerdicts(testId, response?.presented && response.assessment ? response.analysis_id : undefined)
  // Only a project that presents v2 shows the panel. Until a response says
  // so, it shows only for a link that names an analysis, or while the analysis
  // of a run whose summary has one is read or could not be.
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
  if (!response && !(route.analysis || route.hypothesis) && !((error || loading) && liveSummary?.presented)) return null
  const assessment = response?.assessment
  const pinned = response?.analysis_id ? { analysis: response.analysis_id, rev: response.revision ? String(response.revision) : undefined } : {}
  const selected = assessment?.hypotheses.find(h => h.id === route.hypothesis)
  // What the server's view of the analysis says is shown as it says it: only the
  // times in it are written in the page's zone.
  const view = response?.view
  const faults = view?.faults || []
  const unexplained = view?.unexplained || []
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
    // A reply that arrives after the page moved to another run is not its analysis.
    if (!next?.analysis_id || shownTestID.current !== testId) return
    if (next.analysis_id === route.analysis) model.reload()
    else onRouteChange({ analysis: next.analysis_id, rev: next.revision ? String(next.revision) : undefined, hypothesis: undefined, window: undefined })
  }
  const cancel = async (id: string) => {
    const ended = await model.cancel(id)
    // A reply that arrives after the page moved to another run is not its news.
    if (ended && shownTestID.current === testId) setCancelNotice({ testId, id, route: route.analysis, text: `Analysis revision ${ended.revision ?? ''} ${ended.state === 'cancelled' ? 'was cancelled before it completed' : ended.state === 'completed' || ended.state === 'failed' ? `had already ${ended.state}` : 'had already ended'}.` })
  }
  const cancelButton = (id: string | undefined) => canAnalyze && id
    ? <> <button type="button" className="btn btn-sm btn-ghost" data-rca-cancel="" aria-disabled={model.cancelling || undefined} onClick={() => { if (!model.cancelling) void cancel(id) }}>{model.cancelling ? 'Cancelling…' : 'Cancel analysis'}</button></>
    : null
  // What a cancel came to is news until another analysis is shown or started.
  const notice = cancelNotice && cancelNotice.testId === testId && cancelNotice.route === route.analysis
    && !(pending && response?.analysis_id !== cancelNotice.id) && !(newerPending && latest?.analysis_id !== cancelNotice.id) ? cancelNotice : null
  const detection = assessment?.detection
  // The outcome sits beside the heading. A supported outcome says how many
  // hypotheses and how confident the leading one is, so one low-confidence
  // hypothesis does not read as an established cause.
  const hypotheses = rcaHypothesesInOrder(response)
  const [leading] = hypotheses
  const outcomeText = assessment?.outcome === 'supported' && leading
    ? assessment.hypotheses.length === 1
      ? `One supported hypothesis · ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
      : `${assessment.hypotheses.length.toLocaleString()} supported hypotheses · #${leading.rank} has ${rcaConfidenceLabel(leading.confidence).toLowerCase()}`
    : rcaOutcomeLabel(assessment?.outcome || '')
  const outcomeTone = assessment?.outcome === 'supported' && leading ? rcaTone(leading.confidence) : 'warning'
  const judged = detection ? detection.series_evaluated + detection.series_excluded : 0
  const contributed = view?.contributions || []
  const attributed = view?.attributions || []
  const limitations = view?.limitations || []
  const responses = assessment?.load_response || []
  const changes = view?.changes_with_build || []
  const bends = view?.load_response || []
  const observations = view?.observations || []
  const breached = view?.targets || []
  const failed = view?.errors || []

  return (
    <section className="run-report-panel rca-panel" aria-label="Root cause" data-report-focus="root-cause">
      <div className="run-report-section-heading rca-panel-heading">
        <div>
          <div className="rca-panel-title">
            <h2 ref={headingRef} tabIndex={-1}>Root cause</h2>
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
      {model.requestError && <p className="run-report-error" role="alert">{rcaSentence(model.requestError)}</p>}
      {model.cancelError && ((pending && response?.analysis_id === model.cancelError.analysisId) || (newerPending && latest?.analysis_id === model.cancelError.analysisId)) && <p className="run-report-error" role="alert">The analysis was not cancelled: {model.cancelError.text}</p>}
      {loading && !response && <p role="status">Loading the root-cause analysis…</p>}
      {error && <p className="run-report-error" role="alert">{error} <button type="button" className="btn btn-sm btn-ghost" onClick={() => { headingRef.current?.focus(); model.reload() }}>Retry</button></p>}
      {newerPending && latest && <p><span role="status">{rcaOriginLabel(latest.origin)} analysis revision {latest.revision} is {latest.state}; {route.analysis ? 'this view stays on the analysis you opened. Choose Show latest analysis when it completes.' : 'it replaces this view when it completes.'}</span>{cancelButton(latest.analysis_id)}</p>}
      {assessment && latest?.state === 'failed' && latest.analysis_id !== response?.analysis_id && <p className="run-report-error" role="note">A newer {rcaOriginLabel(latest.origin).toLowerCase()} analysis, revision {latest.revision}, failed; this is an earlier one.{canAnalyze && analysisEnabled ? ' Re-analyze to try again.' : ''}</p>}
      {response?.state === 'none' && !newerPending && (latest?.state === 'failed'
        ? <p className="run-report-error" role="alert">The run's {rcaOriginLabel(latest.origin).toLowerCase()} analysis failed.{canAnalyze && analysisEnabled ? ' Analyze to try again.' : ''}</p>
        : <p>No root-cause analysis has completed for this run.{canAnalyze && analysisEnabled ? ' Analyze it to rank the likely causes.' : ''}</p>)}
      {pending && <p><span role="status">Analysis revision {response?.revision} is {response?.state}…</span>{cancelButton(response?.analysis_id)}</p>}
      {notice && <p ref={noticeRef} role="status" tabIndex={-1}>{notice.text}</p>}
      {response?.state === 'failed' && <p className="run-report-error" role="alert">The analysis failed: {response.error || 'no reason was recorded'}.</p>}
      {response?.state === 'cancelled' && notice?.id !== response.analysis_id && <p>This analysis was cancelled before it completed.</p>}
      {route.rev && response?.revision && String(response.revision) !== route.rev && <p className="run-report-muted" role="note">The link named revision {route.rev}; showing revision {response.revision}.</p>}
      {response?.archive_changed && <p className="run-report-muted" role="note">This analysis judged an earlier revision of the run's archive; evidence archived since is not in it.{canAnalyze && analysisEnabled ? ' Re-analyze to include it.' : ''}</p>}
      {assessment && <>
        <dl className="rca-facts">
          <div><dt>Analysis</dt><dd>{rcaOriginLabel(response?.origin)} · revision {response?.revision ?? assessment.revision}{assessment.inputs.browser_symptoms ? ' · page metrics asked for as symptoms' : ''}</dd></div>
          <div><dt>Run validity</dt><dd><RcaBadge tone={rcaTone(assessment.validity.verdict)}>{rcaValidityLabel(assessment.validity.verdict)}</RcaBadge></dd></div>
          <div><dt>Series judged</dt><dd>{detection ? `${formatNumber(detection.series_evaluated, 0)} of ${formatNumber(judged, 0)} · ${rcaStatusLabel(detection.status)}` : 'Not run'}</dd></div>
          <div><dt>Anomalies</dt><dd>{rcaAnomalyCountText(assessment)}</dd></div>
        </dl>
        {view?.decision && <p><strong>Decision needed:</strong> {view.decision}</p>}
        {view?.narrative && <RcaNarrativeText narrative={view.narrative} />}
        {assessment.validity.reasons.length > 0 && <ul className="rca-validity-reasons" aria-label="Validity reasons">{assessment.validity.reasons.map((reason, i) => <li key={i}>{rcaValidityReasonLabel(reason)}</li>)}</ul>}
        {assessment.acceptance.details.length > 0 && <details><summary>Acceptance: {rcaStatusLabel(assessment.acceptance.status)} ({assessment.acceptance.details.length} details)</summary><ul>{assessment.acceptance.details.map((detail, i) => <li key={i}>{detail}</li>)}</ul></details>}

        {response?.link_problems?.map(p => <p key={`${p.provider}/${p.connection_id}/${p.setting}`} className="run-report-muted" role="note">{LINK_SETTINGS[p.setting] || 'Some links'} to {rcaProviderLabel(p.provider)} connection {p.connection_id} are not shown, because that link setting no longer works: {p.reason}. Correct it in the connection&apos;s settings.</p>)}

        <h3>Hypotheses</h3>
        {assessment.hypotheses.length > 0 && <p className="run-report-muted rca-ranking">{rcaRankingSentence(assessment.hypotheses.length)}</p>}
        {assessment.hypotheses.length === 0
          ? <p>{assessment.outcome === 'insufficient_evidence' ? 'Too little evidence was measured to judge any cause. See coverage below for what was missing.' : 'No cause the evidence supports was found.'}</p>
          : <ol className="rca-hypotheses">{hypotheses.map(h => <HypothesisCard key={h.id} assessment={assessment} hypothesis={h} told={rcaToldHypothesis(response, h.id)} selected={h.id === selected?.id} handoff={() => api.getRootCauseHandoff(testId, response?.analysis_id || assessment.analysis_id, h.id)} actions={hypothesisActions}
              verdicts={verdicts.verdicts.filter(v => v.hypothesis_id === h.id)}
              acceptance={(told => told && response?.analysis_id && <RcaAcceptance hypothesis={told} projectId={projectId} testId={testId} analysisId={response.analysis_id} canAccept={canAcceptCauses} onChange={model.reload} />)(rcaToldHypothesis(response, h.id))}
              onReviewMapping={projectId && analysisEnabled ? opportunity => setMappings({ open: true, linked: rcaLinkedCandidate(opportunity, testId, response) }) : undefined}
              onInvestigate={() => investigate(h)} onClose={() => onRouteChange({ ...pinned, hypothesis: undefined, window: undefined })} />)}</ol>}
        {(view?.change_tests?.length ?? 0) > 0 && <details>
          <summary>Changes tested against chance</summary>
          <ul aria-label="Changes tested against chance">{view!.change_tests!.map(line => <li key={line}>{line}</li>)}</ul>
        </details>}
        {(view?.confidence_model?.length ?? 0) > 0 && <details>
          <summary>How confidence was measured</summary>
          <ul aria-label="How confidence was measured">{view!.confidence_model!.map(line => <li key={line}>{line}</li>)}</ul>
        </details>}
        {faults.length > 0 && <div><strong>Faults and what follows from them:</strong><ul aria-label="Faults">{faults.map(line => <li key={line}>{line}</li>)}</ul></div>}
        {unexplained.length > 0 && <p><strong>Not explained:</strong> {unexplained.join('; ')}</p>}
        {route.hypothesis && !selected && <p className="run-report-muted" role="note">The linked hypothesis is not in this analysis.</p>}
        {selected
          ? <RootCauseInvestigation key={selected.id} testId={testId} assessment={assessment} hypothesis={selected} changeTexts={view?.changes_with_build} window={window} report={report} history={history} historyLoading={historyLoading}
              onWindowChange={w => onRouteChange({ ...pinned, hypothesis: selected.id, window: w ? formatRcaWindow(w) : undefined })} />
          : <RcaOverview testId={testId} assessment={assessment} report={report} history={history} historyLoading={historyLoading} window={window}
              onWindowChange={w => onRouteChange({ ...pinned, hypothesis: undefined, window: w ? formatRcaWindow(w) : undefined })} />}

        {projectId && analysisEnabled && <details open={mappings.open} onToggle={event => { const open = event.currentTarget.open; setMappings(current => current.open === open ? current : { open }) }}>
          <summary>Dependency mappings{assessment.mapping_opportunities?.length ? ` (${assessment.mapping_opportunities.length} undecided in this run)` : ''}</summary>
          {mappings.open && <LazyLoadBoundary title="The dependency mappings could not be loaded.">
            <Suspense fallback={<LoadingState what="mappings" inline />}><RcaMappings key={projectId} projectId={projectId} canEdit={canAnalyze} linked={mappings.linked} /></Suspense>
          </LazyLoadBoundary>}
        </details>}
        {projectId && analysisEnabled && <details onToggle={event => { if (event.currentTarget.open) setMetricKindsOpened(true) }}>
          <summary>What metrics measure</summary>
          {metricKindsOpened && <LazyLoadBoundary title="The metric decisions could not be loaded.">
            <Suspense fallback={<LoadingState what="metric decisions" inline />}><RcaMetricKinds key={projectId} projectId={projectId} canEdit={canAnalyze} /></Suspense>
          </LazyLoadBoundary>}
        </details>}
        {breached.length > 0 && <details open>
          <summary>Breached targets ({breached.length})</summary>
          <ul>{breached.map(t => <li key={t.target}><RcaBadge tone={t.status === 'fail' ? 'danger' : 'warning'}>{t.status === 'fail' ? 'Failed' : 'Warning'}</RcaBadge> {t.target}
            <ul>{t.findings.map((finding, i) => <li key={i}>{rcaServerText(finding, formatRcaTime)}</li>)}</ul></li>)}</ul>
        </details>}
        {contributed.length > 0 && <details open>
          <summary>Steps behind each change ({contributed.length})</summary>
          <p className="run-report-muted">Each step's part of the change of its transaction's mean. Steps that run in parallel can add up to more than 100%.</p>
          {contributed.map((c, i) => <div key={i}>
            <p><strong>{rcaServerText(c.change, formatRcaTime)}</strong></p>
            <ul>{c.steps.map(step => <li key={step}>{step}</li>)}</ul>
          </div>)}
        </details>}
        {attributed.length > 0 && <details open>
          <summary>Where the added time went ({attributed.length})</summary>
          <p className="run-report-muted">By phase, and again by call: each adds up to the change. It says where the time went, not why.</p>
          {attributed.map((x, i) => <div key={i}>
            <p><strong>{rcaServerText(x.change, formatRcaTime)}</strong></p>
            <ul>{x.lines.map(line => <li key={line}>{rcaServerText(line, formatRcaTime)}</li>)}</ul>
          </div>)}
        </details>}
        {failed.length > 0 && <details open>
          <summary>Results behind each change ({failed.length})</summary>
          {failed.map((e, i) => <div key={i}>
            <p><strong>{rcaServerText(e.change, formatRcaTime)}</strong></p>
            <ul>{e.details.map(line => <li key={line}>{rcaServerText(line, formatRcaTime)}</li>)}</ul>
          </div>)}
        </details>}
        <details>
          <summary>Anomalies ({assessment.anomalies.length})</summary>
          {assessment.anomalies.length === 0 ? <p className="run-report-muted">No anomaly was detected.</p> : (
            <div className="table-viewport-wrap">
              <table className="rca-table" data-table-pagination="off">
                <thead><tr><th scope="col">Series</th><th scope="col">Change</th><th scope="col">Onset</th><th scope="col">Scope</th><th scope="col">Recovered</th></tr></thead>
                <tbody>{assessment.anomalies.map(a => <tr key={a.id}><th scope="row">{rcaSeriesLabel(assessment, a.series)}</th><td>{formatRcaEffect(a)}</td>
                  <td>{rcaOnsetText(assessment, a, formatRcaTime)}</td>
                  <td>{rcaScopeText(a)}</td><td>{a.recovered ? 'Yes' : a.superseded ? 'No, a larger change took over' : 'No'}</td></tr>)}</tbody>
              </table>
            </div>
          )}
        </details>
        {response && <RcaDevices testId={testId} response={response} assessment={assessment} />}
        <RcaBrowserBaselineSection baseline={assessment.browser_baseline} selection={assessment.browser_selection} receiptDigest={assessment.inputs.browser_selection} />
        {observations.length > 0 && <details open>
          <summary>Also observed in the run ({observations.length})</summary>
          <p className="run-report-muted">What the run's report shows beside this analysis. None of it is ranked as a cause.</p>
          <ul aria-label="Observations">{observations.map((o, i) => <li key={i}>{rcaObservationText(o)}<br />{rcaServerText(o.text, formatRcaTime)}</li>)}</ul>
        </details>}
        <RcaCauseTable assessment={assessment} view={view} monitorSourcesHref={monitorSourcesHref} />
        <details data-report-focus="rca-coverage">
          <summary>Evidence coverage ({assessment.coverage.filter(c => c.status !== 'complete' && c.status !== 'not_used').length} gaps)</summary>
          <RcaCoverageList coverage={assessment.coverage} monitorEvidenceHref={monitorEvidenceHref} monitorSourcesHref={monitorSourcesHref} />
        </details>
        {limitations.length > 0 && <details data-report-focus="rca-limitations">
          <summary>Limitations ({limitations.length})</summary>
          <ul className="rca-limitations">{limitations.map((item, i) => <li key={i}>{item}</li>)}</ul>
        </details>}
        {view?.baseline_selection && <p className="run-report-muted">{view.baseline_selection}</p>}
        {changes.length > 0 && <details>
          <summary>Changed since the baseline ({changes.length})</summary>
          <ul>{changes.map((c, i) => <li key={i}>{c}</li>)}</ul>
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
        {response?.analysis_id && <RcaVerdicts testId={testId} analysisId={response.analysis_id} hypotheses={hypotheses.map(h => ({ id: h.id, label: `#${h.rank} ${rcaSignatureLabel(h.signature)}` }))} model={verdicts} canGive={canAnalyze} />}
        {projectId && <RcaAcceptedCauses key={projectId} projectId={projectId} canAccept={canAcceptCauses} accepted={(view?.hypotheses || []).map(h => h.accepted ? `${h.cause_key} ${h.accepted.text}` : '').join('\n')} onChange={model.reload} />}
        {response?.analysis_id && <RcaCritiques testId={testId} analysisId={response.analysis_id} />}
        <p className="rca-provenance run-report-muted">Engine {assessment.inputs.engine} · evidence revision {assessment.inputs.evidence_revision}{assessment.inputs.baseline ? ' · with baseline' : ''}{assessment.inputs.browser_selection ? ` · browser selection receipt …${assessment.inputs.browser_selection.slice(-8)}` : ''}</p>
      </>}
    </section>
  )
}
