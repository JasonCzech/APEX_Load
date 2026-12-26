import type { MetricsHistoryPoint, RunArchiveActionStats, RunArchiveErrorPattern, RunArchiveReport } from '../../types'
import type { TimelineOverlay } from '../runReport/timelineOverlays'
import { formatDateTime, formatTimeOfDay } from '../../utils/dateTime'
import {
  RCA_CAUSE_STATUS_TITLES,
  RCA_CLAIM_TITLES,
  RCA_CODE_TITLES,
  RCA_COMPARATOR_TEXTS,
  RCA_ERROR_CLASS_TITLES,
  RCA_IMPACT_TITLES,
  RCA_METRIC_TITLES,
  RCA_OUTCOME_TITLES,
  RCA_PATTERN_TEXTS,
  RCA_PHASE_LABELS,
  RCA_PROVIDER_TITLES,
  RCA_REASON_CAUSE_BEHIND,
  RCA_RELATION_TEXTS,
  RCA_SIGNATURE_TITLES,
  RCA_UNCONNECTED_REASONS,
  RCA_VALIDITY_REASON_TEXTS,
  RCA_VALIDITY_TITLES,
  RCA_OBSERVATION_TITLES,
} from '../../types/generated/rcaCatalog'
import type {
  ReportObservation,
  RcaAnalysisResponse,
  RcaAnomaly,
  RcaAssessment,
  RcaChainStep,
  RcaConfidence,
  RcaEvidenceRef,
  RcaHypothesis,
  RcaLoadLevel,
  RcaNarrativeClaim,
  RcaOrigin,
  RcaValidityWindow,
  ReportRootCause,
  ReportRootCauseHypothesis,
  RcaTarget,
  ReportRootCauseSummary, RcaMappingImpact } from '../../types/rca'

const list = <T,>(value: T[] | null | undefined): T[] => (Array.isArray(value) ? value : [])

// normalizeRcaAssessment makes every list in an assessment present: the
// controller sends null for an empty Go slice.
export function normalizeRcaAssessment(a: RcaAssessment): RcaAssessment {
  return {
    ...a,
    acceptance: { status: a.acceptance?.status || 'unknown', details: list(a.acceptance?.details) },
    validity: {
      rules_version: a.validity?.rules_version || '',
      verdict: a.validity?.verdict || 'unknown',
      reasons: list(a.validity?.reasons),
      windows: list(a.validity?.windows),
      limitations: list(a.validity?.limitations),
    },
    anomalies: list(a.anomalies).map(x => ({ ...x, evidence: list(x.evidence), baseline: x.baseline || {} })),
    hypotheses: list(a.hypotheses).map(h => ({
      ...h,
      symptoms: list(h.symptoms),
      confidence_reasons: list(h.confidence_reasons),
      chain: list(h.chain),
      supporting: list(h.supporting),
      contradicting: list(h.contradicting),
      competing: list(h.competing),
      limitations: list(h.limitations),
      nodes: list(h.nodes),
    })),
    faults: list(a.faults),
    unexplained_symptoms: list(a.unexplained_symptoms),
    coverage: list(a.coverage),
    coverage_guidance: list(a.coverage_guidance).map(g => ({ ...g, missing_kinds: list(g.missing_kinds), suggestions: list(g.suggestions) })),
    verdicts: list(a.verdicts).map(v => ({ ...v, not_applicable: list(v.not_applicable), signatures: list(v.signatures).map(s => ({ ...s, reasons: list(s.reasons), missing: list(s.missing) })) })),
    limitations: list(a.limitations),
    detection: a.detection ? { ...a.detection, levels: list(a.detection.levels), spikes: list(a.detection.spikes) } : undefined,
    graph: a.graph ? { ...a.graph, nodes: list(a.graph.nodes), edges: list(a.graph.edges), cycles: list(a.graph.cycles) } : undefined,
    mapping_opportunities: list(a.mapping_opportunities),
    capacity: list(a.capacity),
    load_response: list(a.load_response),
    changes: list(a.changes),
    littles_law: list(a.littles_law),
    browser_baseline: a.browser_baseline ? { ...a.browser_baseline, results: list(a.browser_baseline.results).map(r => ({ ...r, evidence: list(r.evidence), caveats: list(r.caveats) })), limitations: list(a.browser_baseline.limitations) } : undefined,
    browser_selection: a.browser_selection ? {
      ...a.browser_selection,
      reasons: list(a.browser_selection.reasons),
      rejected: list(a.browser_selection.rejected).map(r => ({ ...r, reasons: list(r.reasons) })),
    } : undefined,
  }
}

// normalizeRcaResponse readies an analysis response for the page: every list of
// its assessment present, and the series titles beside the series they name.
export function normalizeRcaResponse(response: RcaAnalysisResponse): RcaAnalysisResponse {
  return response.assessment ? { ...response, assessment: { ...normalizeRcaAssessment(response.assessment), series_titles: response.series_titles } } : response
}

// Every title and text table here is generated from Go (cmd/rcacatalog), and the
// server names each series, so the page and the exports say the same.

const humanize = (value: string) => {
  if (RCA_CODE_TITLES[value]) return RCA_CODE_TITLES[value]
  const text = value.replace(/_/g, ' ').trim()
  return text ? text[0].toUpperCase() + text.slice(1) : value
}

// rcaStatusLabel sentence-cases a status or evidence code.
export const rcaStatusLabel = (value: string) => humanize(value)

export const rcaSignatureLabel = (signature: string) => RCA_SIGNATURE_TITLES[signature] || humanize(signature)

export const rcaOutcomeLabel = (outcome: string) => RCA_OUTCOME_TITLES[outcome] || humanize(outcome)
export const rcaValidityLabel = (verdict: string) => RCA_VALIDITY_TITLES[verdict] || humanize(verdict)

// rcaImpactLabel is how much what a hypothesis explains cost the run, whatever its
// confidence.
export const rcaImpactLabel = (severity: string) => RCA_IMPACT_TITLES[severity] || humanize(severity)

// rcaToldHypothesis is a hypothesis as the server words it for every surface.
export const rcaToldHypothesis = (response: Pick<RcaAnalysisResponse, 'view'> | null | undefined, id: string): ReportRootCauseHypothesis | undefined => response?.view?.hypotheses?.find(h => h.id === id)

// rcaHypothesesInOrder are an analysis's hypotheses as the server orders them for
// every surface: the leading one first, then by rank (Go rcaLeadingFirst). Without
// the server's view they are by rank.
export function rcaHypothesesInOrder(response: Pick<RcaAnalysisResponse, 'view' | 'assessment'> | null | undefined): RcaHypothesis[] {
  const hypotheses = response?.assessment?.hypotheses || []
  const at = new Map((response?.view?.hypotheses || []).map((h, i) => [h.id, i]))
  return [...hypotheses].sort((a, b) => (at.get(a.id) ?? at.size) - (at.get(b.id) ?? at.size))
}

// rcaCauseStatusLabel is what became of a cause over the run's symptoms.
export const rcaCauseStatusLabel = (status: string) => RCA_CAUSE_STATUS_TITLES[status] || humanize(status)

// rcaObservationText names an observation, as the exports list it (Go
// ReportObservation.line).
export const rcaObservationText = (o: ReportObservation) => `${RCA_OBSERVATION_TITLES[o.category] || humanize(o.category)}: ${o.title} (${o.severity})`

// rcaValidityReasonLabel says a run-validity reason code in words.
export const rcaValidityReasonLabel = (reason: string) => RCA_VALIDITY_REASON_TEXTS[reason] || humanize(reason)

// rcaValidityReasonList joins the first three validity reasons into one phrase and
// counts the rest (Go rcaValidityReasonList).
export function rcaValidityReasonList(reasons: readonly string[]): string {
  const texts = reasons.filter(Boolean).map(rcaValidityReasonLabel)
  const more = texts.length - 3
  return [...texts.slice(0, 3).map((text, i) => (i && !/^[A-Z]{2}/.test(text) ? text[0].toLowerCase() + text.slice(1) : text)), ...(more > 0 ? [`${more} more`] : [])].join('; ')
}

// rcaClaimLabel is the question a claim of the narrative answers.
export const rcaClaimLabel = (kind: string) => RCA_CLAIM_TITLES[kind] || humanize(kind)

// rcaClaimText is a claim in the server's words, its moments written by
// formatTime (Go RCANarrativeClaim.textIn).
export function rcaClaimText(claim: Pick<RcaNarrativeClaim, 'text' | 'values'>, formatTime: (iso: string) => string): string {
  return rcaServerText((claim.values ?? []).reduce((text, { at, text: written }) => (at && written ? text.split(written).join(formatTime(at)) : text), claim.text), formatTime)
}

// rcaServerText writes the moments the server put in a text, which are in UTC,
// in the page's zone.
export function rcaServerText(text: string, formatTime: (iso: string) => string): string {
  return text
    .replace(/\b(\d{4}-\d\d-\d\d) (\d\d:\d\d)(:\d\d)? UTC\b/g, (_match, day: string, clock: string, seconds?: string) => formatTime(`${day}T${clock}${seconds || ':00'}Z`))
    .replace(/\b[A-Z][a-z]{2} \d{1,2}, \d{4}, \d{1,2}:\d\d:\d\d [AP]M UTC\b/g, moment => {
      const at = Date.parse(moment)
      return Number.isFinite(at) ? formatTime(new Date(at).toISOString()) : moment
    })
}

// rcaRankingSentence says how the supported hypotheses are ordered (engine
// rankDeeperFirst and rankConsequences, after the sort by confidence).
export const rcaRankingSentence = (count: number) => count === 1
  ? 'One hypothesis is supported. It says what would disprove it.'
  : `${count} hypotheses are listed, the highest confidence first, except that a cause comes before the dependency it lies behind, and what follows from a cause directly after it. Of equals, one whose disproof was observed does not lead. Each says what would disprove it.`

export type RcaTone = 'success' | 'warning' | 'danger' | 'info'

// rcaTone maps a verdict, confidence or coverage status to a badge tone.
export function rcaTone(value: string): RcaTone {
  switch (value) {
    case 'valid':
    case 'high':
    case 'complete':
    case 'completed':
    case 'passed':
    case 'pass':
    case 'finished':
      return 'success'
    case 'invalid':
    case 'missing':
    case 'breached':
    case 'critical':
    case 'major':
      return 'danger'
    case 'suspect':
    case 'minor':
    case 'medium':
    case 'partial':
      return 'warning'
    default:
      return 'info'
  }
}

export const rcaConfidenceLabel = (confidence: RcaConfidence | string) => `${humanize(confidence)} confidence`

export const rcaProviderLabel = (provider: string) => RCA_PROVIDER_TITLES[provider] || provider

// rcaSeriesLabel names a series as the server titled it (Go rcaSeriesTitle). An
// ID the server did not title is shown as it is.
export const rcaSeriesLabel = (assessment: Pick<RcaAssessment, 'series_titles'>, id: string): string => assessment.series_titles?.[id] || id

// rcaSeriesPopulation is the report population a transaction or action
// series belongs to, or null for dependency and monitor series.
export function rcaSeriesPopulation(id: string): { population: 'transaction' | 'action'; name: string } | null {
  const parts = id.split('/')
  if (parts.length < 3 || (parts[0] !== 'transaction' && parts[0] !== 'action')) return null
  // <population>/<name>/errors/<class>: one kind of its failures.
  const errors = parts.length >= 4 && parts[parts.length - 2] === 'errors' && RCA_ERROR_CLASS_TITLES[parts[parts.length - 1]]
  return { population: parts[0], name: parts.slice(1, errors ? -2 : -1).join('/') }
}

export function formatRcaEffect({ fdr_rejected, pattern, ...anomaly }: Pick<RcaAnomaly, 'effect' | 'unit' | 'recurring' | 'pattern' | 'fdr_rejected'>): string {
  if (fdr_rejected) return `${formatRcaEffect({ ...anomaly, pattern })}, within chance`
  if (pattern) return `${formatRcaEffect(anomaly)}, ${RCA_PATTERN_TEXTS[pattern] || pattern.replace(/_/g, ' ')}`
  if (anomaly.recurring) return `${formatRcaEffect({ effect: anomaly.effect, unit: anomaly.unit })}, recurring`
  const value = anomaly.effect
  if (!Number.isFinite(value)) return 'Not recorded'
  const sign = value > 0 ? '+' : value < 0 ? '−' : ''
  const magnitude = Math.abs(value)
  // Two significant digits under 1, so a small change never reads as zero
  // (Go rcaEffectText).
  const digits = magnitude >= 100 ? 0 : magnitude >= 10 ? 1 : magnitude >= 1 || magnitude === 0 ? 2 : Math.min(Math.ceil(-Math.log10(magnitude)) + 1, 6)
  const amount = magnitude.toLocaleString(undefined, { maximumFractionDigits: digits })
  switch (anomaly.unit) {
    case 'ms':
      return `${sign}${amount} ms`
    case '%':
      return `${sign}${amount} pts`
    case '1/s':
      return `${sign}${amount}/s`
    default:
      return anomaly.unit ? `${sign}${amount} ${anomaly.unit}` : `${sign}${amount}`
  }
}

// rcaMovedVerb says what a measurement did. Only a step is a rise or a fall of
// its values as a whole.
export function rcaMovedVerb(direction: string, pattern?: string): string {
  const verb = direction === 'increase' ? 'rose' : direction === 'decrease' ? 'fell' : 'changed'
  switch (pattern) {
    case undefined:
    case '':
      return verb
    case 'dispersion':
      return 'became more variable'
    case 'tail':
      return `${verb} for its slowest results only`
    case 'bursts':
      return `${verb} in short bursts`
    default:
      return 'changed'
  }
}

// rcaMovedText is rcaMovedVerb with how much an anomaly's measurement moved.
export function rcaMovedText({ direction, pattern, ...anomaly }: Pick<RcaAnomaly, 'direction' | 'effect' | 'unit' | 'recurring' | 'pattern' | 'fdr_rejected'>): string {
  const verb = rcaMovedVerb(direction, pattern)
  if (!pattern) return `${verb} ${formatRcaEffect(anomaly)}`
  // The sign of a change of spread is the side it strayed to more.
  if (pattern === 'dispersion') return `${verb} (${formatRcaEffect({ ...anomaly, effect: Math.abs(anomaly.effect) })} spread)`
  return `${verb} (${formatRcaEffect(anomaly)})`
}

// RcaWindow is a time window in epoch milliseconds.
export interface RcaWindow {
  start: number
  end: number
}

export function parseRcaWindow(value?: string): RcaWindow | null {
  if (!value) return null
  const [from, to] = value.split('~')
  const start = Date.parse(from)
  const end = Date.parse(to)
  return Number.isFinite(start) && Number.isFinite(end) && end > start ? { start, end } : null
}

export const formatRcaWindow = (w: RcaWindow) => `${new Date(w.start).toISOString()}~${new Date(w.end).toISOString()}`

export const sameRcaWindow = (a: RcaWindow | null, b: RcaWindow | null) => Boolean(a && b && a.start === b.start && a.end === b.end)

// rcaAnomalyWindow spans an anomaly from the earliest its onset may have been
// to its end.
export function rcaAnomalyWindow(a: RcaAnomaly): RcaWindow {
  const onset = Date.parse(a.onset)
  const uncertainty = (a.onset_uncertainty_ns || 0) / 1e6
  const end = Date.parse(a.end)
  return { start: onset - uncertainty, end: Math.max(Number.isFinite(end) ? end : onset, onset + uncertainty) }
}

// rcaChangedThroughout reports whether a change against the baseline run was there
// when its load level was first judged, so that nothing happened at its onset (Go
// rcaChangedThroughout).
export function rcaChangedThroughout(assessment: Pick<RcaAssessment, 'detection'>, a: RcaAnomaly): boolean {
  if (a.scope !== 'load') return false
  const onset = Date.parse(a.onset)
  const settle = ((assessment.detection?.params?.level_settle_ns || 0) + 2 * (a.onset_uncertainty_ns || 0)) / 1e6
  return (assessment.detection?.levels || []).some(level => onset >= Date.parse(level.start) && onset < Date.parse(level.end) && onset - Date.parse(level.start) <= settle)
}

// RCA_THROUGHOUT_TEXT says so in place of when a change began.
export const RCA_THROUGHOUT_TEXT = 'already differed from the baseline run when first judged, at'

// rcaOnsetText is when a change began and how exactly that is known, or that it was
// there from the first judged moment on.
export function rcaOnsetText(assessment: Pick<RcaAssessment, 'detection'>, a: RcaAnomaly, formatTime: (iso: string) => string): string {
  return `${rcaChangedThroughout(assessment, a) ? `${rcaSentence(RCA_THROUGHOUT_TEXT)} ` : ''}${formatTime(a.onset)}${a.onset_uncertainty_ns > 0 ? ` ± ${formatRcaDuration(a.onset_uncertainty_ns)}` : ''}`
}

// rcaToldOnset is when what a hypothesis explains began, as the server says it (Go
// onsetText); '' when it gives no onset.
export function rcaToldOnset(told: ReportRootCauseHypothesis | undefined, formatTime: (iso: string) => string): string {
  if (!told?.onset) return ''
  const uncertainty = told.onset_uncertainty_ms ? ` ± ${formatRcaDuration(told.onset_uncertainty_ms * 1e6)}` : ''
  return `${told.changed_throughout ? `${rcaSentence(RCA_THROUGHOUT_TEXT)} ` : ''}${formatTime(told.onset)}${uncertainty}${told.onset_symptom ? ` (${told.onset_symptom})` : ''}${(told.episodes ?? 0) > 1 ? `, in ${told.duration_note ? 'at least ' : ''}${told.episodes} episodes` : ''}`
}

// rcaToldRecovery says whether it had recovered in the end, and by when (Go
// recoveryText).
export function rcaToldRecovery(told: ReportRootCauseHypothesis | undefined, formatTime: (iso: string) => string): string {
  if (!told?.recovery) return ''
  return `${rcaSentence(told.recovery)}${told.ended_at ? `${told.recovery.startsWith('not ') ? ', at' : ' by'} ${formatTime(told.ended_at)}` : ''}`
}

// rcaChangeAt is a change's size and its time of day, for a mark on a chart.
const rcaChangeAt = (assessment: RcaAssessment, a: RcaAnomaly) => `${rcaSeriesLabel(assessment, a.series)} ${formatRcaEffect(a)}${rcaChangedThroughout(assessment, a) ? `, ${RCA_THROUGHOUT_TEXT}` : ' at'} ${formatRcaClock(a.onset)}`

// An anomaly's role on a timeline: a hypothesis's symptom or cause, or one
// of the run's changes that no selected hypothesis cites.
export type RcaAnomalyRole = 'symptom' | 'cause' | 'anomaly'

export interface RcaHypothesisAnomaly {
  anomaly: RcaAnomaly
  role: RcaAnomalyRole
}

// rcaHypothesisAnomalies lists a hypothesis's symptoms and then the causes its
// chain cites, each once, skipping any the assessment no longer carries.
export function rcaHypothesisAnomalies(h: RcaHypothesis, anomalies: RcaAnomaly[]): RcaHypothesisAnomaly[] {
  const byId = new Map(anomalies.map(a => [a.id, a]))
  const out: RcaHypothesisAnomaly[] = []
  const seen = new Set<string>()
  const add = (id: string, role: 'symptom' | 'cause') => {
    const anomaly = byId.get(id)
    if (!anomaly || seen.has(id)) return
    seen.add(id)
    out.push({ anomaly, role })
  }
  h.symptoms.forEach(id => add(id, 'symptom'))
  h.chain.forEach(step => add(step.from, 'cause'))
  return out
}

// rcaHypothesisTargets are the breached targets without a change that a
// hypothesis explains.
export function rcaHypothesisTargets(h: Pick<RcaHypothesis, 'symptoms'>, assessment: Pick<RcaAssessment, 'state_symptoms'>): RcaTarget[] {
  return (assessment.state_symptoms || []).filter(s => h.symptoms.includes(s.target.id)).map(s => s.target)
}

// rcaSymptomLabel names what a hypothesis explains: a changed series or a
// breached target without a change.
export function rcaSymptomLabel(assessment: Pick<RcaAssessment, 'anomalies' | 'state_symptoms' | 'series_titles'>, id: string): string {
  const anomaly = assessment.anomalies.find(a => a.id === id)
  if (anomaly) return rcaSeriesLabel(assessment, anomaly.series)
  const target = (assessment.state_symptoms || []).find(s => s.target.id === id)?.target
  return target ? rcaTargetText(target) : id
}

// rcaStateLines say how near their limits the resources a hypothesis rests on
// stayed (Go rcaStateEvidenceText).
export function rcaStateLines(h: Pick<RcaHypothesis, 'states'>, assessment: Pick<RcaAssessment, 'state_evidence' | 'series_titles'>): string[] {
  return (assessment.state_evidence || []).filter(e => h.states?.includes(e.id))
    .map(e => `${rcaSeriesLabel(assessment, e.series)} stayed at ${Math.round(e.utilization * 100)}% of its limit at ${e.level}`)
}

// rcaHypothesisWindow spans a hypothesis's anomalies with a quarter of the
// span (at least 30 s) of context on each side.
export function rcaHypothesisWindow(h: RcaHypothesis, anomalies: RcaAnomaly[]): RcaWindow | null {
  const windows = rcaHypothesisAnomalies(h, anomalies).map(({ anomaly }) => rcaAnomalyWindow(anomaly)).filter(w => Number.isFinite(w.start) && Number.isFinite(w.end))
  if (!windows.length) return null
  const start = Math.min(...windows.map(w => w.start))
  const end = Math.max(...windows.map(w => w.end))
  const pad = Math.max(30_000, (end - start) / 4)
  return { start: Math.round(start - pad), end: Math.round(end + pad) }
}

// RcaPhaseMarker is a load-phase transition on the timeline. kind is the
// archived event's kind; inferred steps have none.
export interface RcaPhaseMarker {
  at: number
  label: string
  kind?: string
}

// Archived kinds that mark a load level, as opposed to pause, resume and stop.
const LEVEL_PHASE_KINDS = new Set(['ramp_start', 'level_reached', 'level_change'])

// rcaTimelinePhases chooses the timeline's load steps: the archived events
// when they mark the run's levels, otherwise the steps inferred from its
// steady levels together with any archived pause, resume or stop. A run that
// held one level archives only its stop. inferred says the steps were
// inferred.
export function rcaTimelinePhases(archived: RcaPhaseMarker[] | null, inferredSteps: RcaPhaseMarker[]): { phases: RcaPhaseMarker[]; inferred: boolean } {
  if (archived?.some(p => p.kind && LEVEL_PHASE_KINDS.has(p.kind))) return { phases: archived, inferred: false }
  const phases = [...inferredSteps, ...(archived || [])].sort((a, b) => a.at - b.at)
  return { phases, inferred: inferredSteps.length > 0 }
}

const MAX_PHASE_EVENTS = 1000

// rcaPhaseMarkers reads an archived phase_events.jsonl
// (apexload.phase_event.v1), skipping lines it cannot read.
export function rcaPhaseMarkers(jsonl: string): RcaPhaseMarker[] {
  const out: RcaPhaseMarker[] = []
  for (const line of jsonl.split('\n').slice(0, MAX_PHASE_EVENTS)) {
    if (!line.trim()) continue
    let event: { kind?: unknown; level?: unknown; target?: unknown; at?: unknown }
    try {
      event = JSON.parse(line)
    } catch {
      continue
    }
    const at = typeof event.at === 'string' ? Date.parse(event.at) : Number.NaN
    if (!Number.isFinite(at) || typeof event.kind !== 'string') continue
    const who = typeof event.target === 'string' && event.target ? event.target : 'The run'
    const level = typeof event.level === 'number' ? `${formatLoad(event.level)} VUsers` : 'its target'
    const labels: Record<string, string> = {
      ramp_start: `${who} began ramping to ${level}`,
      level_reached: `${who} reached ${level}`,
      level_change: `${who} stepped to ${level}`,
      pause: 'The run paused',
      resume: 'The run resumed',
      stop: 'The run stopped',
    }
    out.push({ at, label: labels[event.kind] || humanize(event.kind), kind: event.kind })
  }
  return out.sort((a, b) => a.at - b.at)
}

// rcaLoadSteps infers where each load level began, for runs that archived no
// phase events. A level's span starts after its settle period, so the step
// itself came that much earlier.
export function rcaLoadSteps(levels: RcaLoadLevel[], settleNs = 30e9): RcaPhaseMarker[] {
  return levels.flatMap(level => {
    const start = Date.parse(level.start)
    if (!Number.isFinite(start)) return []
    const load = [level.vusers ? `${formatLoad(level.vusers)} VUsers` : '', level.rate ? `${formatLoad(level.rate)}/s` : ''].filter(Boolean).join(', ')
    return [{ at: start - settleNs / 1e6, label: load ? `Load step to ${load}` : 'Load step' }]
  })
}

const formatLoad = (value: number) => value.toLocaleString(undefined, { maximumFractionDigits: 1 })

export interface RcaTimelineRow {
  t: number
  tps?: number
  p95?: number
  vusers?: number
  errorPct?: number
}

// rcaTimelineRows keeps the run's interval history inside a window. History
// points carry their interval's end; onsets carry its start, so each point
// moves back by the run's typical interval to line up with the onsets.
export function rcaTimelineRows(history: MetricsHistoryPoint[], window: RcaWindow | null): RcaTimelineRow[] {
  const ends = history.flatMap(point => (typeof point.timestampMs === 'number' && Number.isFinite(point.timestampMs) ? [point.timestampMs] : [])).sort((a, b) => a - b)
  const gaps = ends.slice(1).map((end, i) => end - ends[i]).filter(gap => gap > 0).sort((a, b) => a - b)
  const interval = gaps.length ? gaps[Math.floor(gaps.length / 2)] : 0
  return history
    .filter(point => typeof point.timestampMs === 'number' && Number.isFinite(point.timestampMs))
    // A value the interval did not measure (null) is left out, not drawn as 0.
    .map(point => ({ t: (point.timestampMs as number) - interval, tps: point.tps ?? undefined, p95: point.p95 ?? point.p90 ?? undefined, vusers: point.vusers, errorPct: point.errorPct ?? undefined }))
    .filter(row => !window || (row.t >= window.start && row.t <= window.end))
    .sort((a, b) => a.t - b.t)
}

// rcaValidityConcerns are the judged spans that were not valid.
export const rcaValidityConcerns = (windows: RcaValidityWindow[]) => windows.filter(w => w.verdict === 'suspect' || w.verdict === 'invalid')

// rcaErrorPatterns are the run's error patterns that touched the window and,
// when a pattern names its actions, one of the given names.
export function rcaErrorPatterns(report: RunArchiveReport | null, names: string[], window: RcaWindow | null): RunArchiveErrorPattern[] {
  return (report?.error_patterns || []).filter(p => {
    if (p.actions?.length && names.length && !p.actions.some(a => names.includes(a))) return false
    if (!window) return true
    const first = Date.parse(p.first_seen)
    const latest = Date.parse(p.latest_seen)
    return !(Number.isFinite(first) && first > window.end) && !(Number.isFinite(latest) && latest < window.start)
  })
}

export function rcaPopulationStats(report: RunArchiveReport | null, population: 'transaction' | 'action', name: string): RunArchiveActionStats | undefined {
  return population === 'transaction'
    ? report?.by_transaction?.[name]
    : (report?.metric_populations ? report?.by_request?.[name] : report?.by_action?.[name])
}

// rcaEvidenceLabel names a piece of evidence: a provider's or the run's own event by its title,
// anything else by where it is archived (Go rcaEvidenceText).
export function rcaEvidenceLabel(ref: RcaEvidenceRef): string {
  return ref.title ? `${ref.title} (event of ${ref.source || 'a monitor source'})` : ref.locator
}

// rcaEvidenceLink is the provider's page about an event, when it is a web
// address.
export function rcaEvidenceLink(ref: RcaEvidenceRef): string | undefined {
  return rcaWebLink(ref.link)
}

export function rcaWebLink(url: string | undefined): string | undefined {
  return url && /^https?:\/\//i.test(url) ? url : undefined
}

// rcaStepTexts are a hypothesis's next steps where no link can be followed.
export function rcaStepTexts(told: ReportRootCauseHypothesis | undefined): string[] {
  return (told?.next_steps || []).filter(step => step.kind !== 'link').map(step => step.text)
}

// rcaMappingTargetText names what a dependency may be: its name, and what
// kind of thing it is where.
export function rcaMappingTargetText(m: { label?: string; entity_name?: string; entity_id?: string; node_id?: string; provider?: string; type?: string }): string {
  const name = m.label || m.entity_name || m.entity_id || m.node_id?.replace(/^(infrastructure:)?[^:]+:/, '') || ''
  const kind = m.type || (m.node_id ? m.node_id.replace(/^infrastructure:/, '').split(':')[0] : '')
  const where = [kind && humanize(kind).toLowerCase(), m.provider && rcaProviderLabel(m.provider)].filter(Boolean).join(', ')
  return where ? `${name} (${where})` : name
}

// rcaMappingImpactText says what approving a mapping would do to a
// hypothesis.
export function rcaMappingImpactText(impact: RcaMappingImpact): string {
  const name = rcaSignatureLabel(impact.signature)
  if (!impact.before) return `add ${name} at ${impact.after} confidence`
  if (!impact.after) return `leave ${name} unsupported`
  if (impact.before === impact.after) return `connect ${name} to its symptom, still at ${impact.after} confidence`
  const levels = ['low', 'medium', 'high']
  return `${levels.indexOf(impact.after) > levels.indexOf(impact.before) ? 'raise' : 'lower'} ${name} from ${impact.before} to ${impact.after} confidence`
}

export function rcaGraphNodeLabel(assessment: RcaAssessment, id: string): string {
  return assessment.graph?.nodes.find(node => node.id === id)?.label || id
}

// rcaAddedTimeText says how much of the time added to a hypothesis's symptom was
// spent where it says the cause is, or is empty (Go rcaAddedTimeText).
export function rcaAddedTimeText(h: Pick<RcaHypothesis, 'explains_pct' | 'explains_basis' | 'explains_where' | 'explains_phases'>): string {
  if (h.explains_pct == null) return ''
  // Beside time that fell it can be more than all.
  const share = h.explains_pct >= 99.5 ? 'All' : h.explains_pct < 0.5 ? 'None' : `${Math.round(h.explains_pct)}%`
  const added = h.explains_basis === 'tail_band_mean' ? 'the time added to the slowest 5%' : 'the added mean time'
  const phases = (h.explains_phases || []).filter(phase => phase !== 'unsplit').map(phase => RCA_PHASE_LABELS[phase] || phase)
  return `${share} of ${added} was spent in ${phases.length ? `the ${phases.join(', ')} time of ` : ''}calls to ${(h.explains_where || []).join(', ')}`
}

const seriesPatterns = new WeakMap<RcaAssessment, RegExp | null>()

// The series IDs an engine phrase may hold, the longest first as one may begin
// with another: the server titles every one, those only its phrases name too.
function seriesPattern(assessment: RcaAssessment): RegExp | null {
  let pattern = seriesPatterns.get(assessment)
  if (pattern === undefined) {
    const ids = Object.keys(assessment.series_titles || {}).sort((a, b) => b.length - a.length).map(id => id.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
    pattern = ids.length ? new RegExp(ids.join('|'), 'g') : null
    seriesPatterns.set(assessment, pattern)
  }
  return pattern
}

// rcaSeriesInWords presents an engine phrase with say, its series in words. A
// phrase that begins with a series keeps that name's own first letter (Go
// rcaSeriesWords).
export function rcaSeriesInWords(assessment: RcaAssessment, text: string, say: (text: string) => string): string {
  const pattern = seriesPattern(assessment)
  const trimmed = text.trim()
  if (!pattern) return say(trimmed)
  const named = trimmed.replace(pattern, id => rcaSeriesLabel(assessment, id))
  if (trimmed.search(pattern) !== 0) return say(named)
  const mark = '\u0000'
  return say(mark + named).replace(mark, '')
}

// rcaReasonText states an engine reason for people, naming the signatures it
// lists by their titles (Go rcaReasonText).
export function rcaReasonText(reason: string): string {
  if (!reason.startsWith(RCA_REASON_CAUSE_BEHIND)) return rcaSentence(reason)
  return rcaSentence(RCA_REASON_CAUSE_BEHIND + reason.slice(RCA_REASON_CAUSE_BEHIND.length).split(', ').map(name => rcaSignatureLabel(name).toLowerCase()).join(', '))
}

const rankedName = (h: RcaHypothesis) => `#${h.rank} ${rcaSignatureLabel(h.signature)}`

// rcaHypothesisRelations says what a hypothesis follows from (Go
// rcaHypothesisRelations).
export function rcaHypothesisRelations(h: RcaHypothesis, assessment: RcaAssessment): string[] {
  const upstream = assessment.hypotheses.find(other => other.id === h.secondary_to)
  const maybe = assessment.hypotheses.filter(other => h.possible_upstream?.includes(other.id)).map(rankedName)
  const variants = h.variants?.length ?? 0
  return [
    ...(upstream ? [`Follows from ${rankedName(upstream)}`] : []),
    ...(maybe.length ? [`May follow from ${maybe.join(', ')}, which the evidence does not settle`] : []),
    ...(variants ? [`Includes ${variants} other finding${variants === 1 ? '' : 's'} of this cause on mostly the same evidence`] : []),
  ]
}

// rcaRelationText says how a cause began beside its symptom (Go
// rcaRelationText).
export function rcaRelationText(relation: string): string {
  return RCA_RELATION_TEXTS[relation] || relation.replace(/_/g, ' ')
}

// rcaTemporalText is what else a cause and its symptom show of their order, in
// parentheses, or empty (Go rcaTemporalText).
export function rcaTemporalText(t: RcaChainStep['temporal']): string {
  const parts = !t ? [] : [
    ...(t.order_basis === 'lag' && t.lag ? [`by ${t.lag.low_seconds.toFixed(0)} to ${t.lag.high_seconds.toFixed(0)} s`] : []),
    ...((t.dose ?? 0) > 0 ? ['larger at the same times'] : []),
    ...(t.co_recovered ? ['ended together'] : []),
  ]
  return parts.length ? ` (${parts.join('; ')})` : ''
}

// rcaTargetAmounts writes a limit and what was observed to six digits, or as
// many as their whole part has or it takes to tell them apart, and never with
// an exponent (Go rcaTargetAmounts).
export function rcaTargetAmounts(...values: number[]): string[] {
  for (let digits = 6; ; digits++) {
    const out = values.map(value => {
      const whole = value ? Math.floor(Math.log10(Math.abs(value))) + 1 : 0
      return value.toLocaleString('en-US', { maximumSignificantDigits: Math.min(Math.max(digits, whole), 21), useGrouping: false })
    })
    if (digits >= 17 || values.length < 2 || values[0] === values[1] || out[0] !== out[1]) return out
  }
}

// rcaTargetText states a target's limit and what was observed (Go
// rcaTargetText).
export function rcaTargetText(t: RcaTarget): string {
  const unit = !t.unit || t.unit === '%' ? t.unit || '' : t.unit === '1/s' ? '/s' : ` ${t.unit}`
  const [limit, observed] = rcaTargetAmounts(...(t.observed === undefined ? [t.threshold] : [t.threshold, t.observed]))
  // The amounts say the unit.
  const suffix = t.unit === 'ms' ? /_ms$/ : t.unit === '%' ? /_pct$/ : /$^/
  const measure = t.source === 'transaction_sla' ? 'met by' : `${t.statistic || ''} ${t.metric.replace(suffix, '').replace(/_/g, ' ')}`.trim()
  return `${t.name}: ${measure} ${RCA_COMPARATOR_TEXTS[t.comparator] || t.comparator} ${limit}${unit}${t.observed === undefined ? '' : `, observed ${observed}${unit}`}`
}

// rcaScopeText names what an anomaly was found by, for a table.
export function rcaScopeText(a: Pick<RcaAnomaly, 'scope' | 'level'>): string {
  if (a.scope === 'load') return `Against baseline${a.level ? ` (${a.level})` : ''}`
  return a.scope === 'level' ? `As the load grew${a.level ? ` (from ${a.level})` : ''}` : 'Over time'
}

// rcaUnexplainedTargetCount counts the targets the run failed that neither a
// change nor a hypothesis explains.
export function rcaUnexplainedTargetCount(assessment: Pick<RcaAssessment, 'state_symptoms' | 'hypotheses'>): number {
  return (assessment.state_symptoms || []).filter(s => s.target.status === 'fail' && !assessment.hypotheses.some(h => h.symptoms.includes(s.target.id))).length
}

// rcaPathText states a hypothesis's path where one must be stated: a cause
// measured on the symptom itself is connected without any step between them,
// and an analysis that stored no path does not say either way.
export function rcaPathText(assessment: RcaAssessment, hypothesis: Pick<RcaHypothesis, 'path' | 'confidence_reasons'>): string {
  const path = hypothesis.path || []
  if (path.length > 1) return path.map(id => rcaGraphNodeLabel(assessment, id)).join(' → ')
  if (path.length === 1) return `${rcaGraphNodeLabel(assessment, path[0])} (measured on it directly)`
  return hypothesis.confidence_reasons.some(reason => RCA_UNCONNECTED_REASONS.some(known => reason.startsWith(known))) ? 'Not connected' : 'Not recorded'
}

// rootCauseSourceLabel says where a report's generated root cause came from
// (Go reportRootCauseSourceLabel).
export function rootCauseSourceLabel(view: ReportRootCause): string {
  return view.source === 'v2'
    ? `Root-cause v2, analysis revision ${view.revision ?? 0} (${view.engine || 'engine not recorded'})`
    : 'Run summary: how healthy the run was, not what caused it'
}

// formatRcaTime states a moment the way the rest of the app does, to the
// second (onsets are judged to the second).
export function formatRcaTime(value: string | number): string {
  const at = typeof value === 'number' ? value : Date.parse(value)
  return Number.isFinite(at) ? formatDateTime(at, { seconds: true }) : 'Not recorded'
}

// formatRcaClock is a time of day within the run, for labels that sit beside
// a chart whose axis shows times of day.
export function formatRcaClock(value: string | number): string {
  return formatTimeOfDay(value, { fallback: 'Not recorded' })
}

// rcaCollapseLabels keeps each label once, in first-seen order; a series that
// changed more than once is one entry with its count ("Login · error rate
// (2 changes)"), not the same label repeated. The exports do the same.
export function rcaCollapseLabels(labels: string[]): string[] {
  const counts = new Map<string, number>()
  for (const label of labels) counts.set(label, (counts.get(label) || 0) + 1)
  return [...counts].map(([label, count]) => count > 1 ? `${label} (${count} changes)` : label)
}

// rcaReasonCodesInWords says the validity reason codes in an engine phrase
// ("the run is invalid (dropped_results) throughout, so …", "the run was
// suspect from 10:00:00 to 10:01:00 (generator_cpu), during …") in words.
// It says the metric codes of a device or load generator ("cpu_pct of Pixel 8
// held at least 70%") in words too. Stored analyses keep the engine's wording, so
// this covers old ones too. Go's rcaValidityPhrasePattern and
// rcaMetricPhrasePattern match the same phrases.
export const rcaReasonCodesInWords = (text: string) => text.replace(/\b([a-z0-9]+(?:_[a-z0-9]+)+) of /g, (match, code: string) => RCA_METRIC_TITLES[code] ? `${RCA_METRIC_TITLES[code]} of ` : match).replace(/(the run is [a-z]+|the run's validity is unknown|the run was [a-z]+ (?:at [0-9]+ separate times )?from [0-9:]+ to [0-9:]+) \(([a-z0-9_]+(?:, [a-z0-9_]+)*)\)/g, (_match, phrase: string, codes: string) =>
  // The engine writes the times of a doubt in UTC.
  `${phrase}${phrase.startsWith('the run was ') ? ' UTC' : ''} (${codes.split(', ').map(rcaValidityReasonLabel).map(label => label[0].toLowerCase() + label.slice(1)).join('; ')})`)

// rcaConfidenceReasons are why a hypothesis has its confidence, in the page's zone,
// and which of them is the doubt about the run that limits it. The server says which
// and gives its moments as fields, so nothing is looked for in its words. Without the
// server's hypothesis they are the engine's own, which give a doubt's times of day only.
export function rcaConfidenceReasons(assessment: RcaAssessment, hypothesis: Pick<RcaHypothesis, 'confidence_reasons' | 'confidence_cap'>, told: ReportRootCauseHypothesis | undefined, formatTime: (iso: string) => string): { reasons: string[]; limit?: number } {
  if (told) {
    const limit = told.confidence_limit
    return {
      reasons: (told.reasons ?? []).map((text, i) => rcaClaimText({ text, values: i === limit?.reason ? limit.times : undefined }, formatTime)),
      limit: limit?.reason,
    }
  }
  const limit = hypothesis.confidence_reasons.indexOf(hypothesis.confidence_cap?.reason ?? '')
  const { start, end } = hypothesis.confidence_cap?.window ?? {}
  const moments = new Map([start, end].flatMap(at => (at ? [[at.slice(11, 19), formatTime(at)]] : [])))
  const words = hypothesis.confidence_reasons.map(reason => rcaSeriesInWords(assessment, reason, rcaReasonText))
  return {
    reasons: words.map((text, i) => (i === limit ? text.replace(/(\d{2}:\d{2}:\d{2})(?: UTC)?/g, (written, time: string) => moments.get(time) ?? written) : text)),
    limit: limit < 0 ? undefined : limit,
  }
}

// rcaSentence capitalizes the first letter of an engine phrase, with its
// validity reason codes in words.
export function rcaSentence(text: string): string {
  const trimmed = rcaReasonCodesInWords(text).trim()
  return trimmed ? trimmed[0].toUpperCase() + trimmed.slice(1) : trimmed
}

export function formatRcaDuration(ns: number): string {
  const seconds = ns / 1e9
  if (!Number.isFinite(seconds) || seconds <= 0) return '0 s'
  if (seconds < 1) return `${Math.max(1, Math.round(ns / 1e6))} ms`
  return seconds >= 120 ? `${Math.round(seconds / 60)} min` : `${Math.round(seconds)} s`
}

export const rcaOriginLabel = (origin?: RcaOrigin | string) => (origin === 'automatic' ? 'Automatic' : 'Requested')

// What the root-cause line on a summary surface invites: investigating the
// leading hypothesis, reviewing the changes when none is supported, or
// opening the analysis; none when there is nothing to open.
export type RcaSummaryAction = 'investigate' | 'review' | 'open' | 'none'

export interface RcaSummaryLine {
  text: string
  tone: RcaTone
  action: RcaSummaryAction
  actionLabel: string
  // pending says an analysis is queued or running.
  pending: boolean
}

const RCA_ACTION_LABELS: Record<RcaSummaryAction, string> = {
  investigate: 'Investigate root cause',
  review: 'Review changes',
  open: 'Open root cause',
  none: '',
}

const plural = (count: number, one: string, many: string) => `${count.toLocaleString()} ${count === 1 ? one : many}`

// rcaSummaryLine is the one line every surface that lists or headlines runs
// shows for a run's root cause: the leading hypothesis, that no cause is
// supported, that evidence was too thin, or the state of the analysis.
// Validity is shown beside it, from the report's own verdict.
export function rcaSummaryLine(summary?: ReportRootCauseSummary | null): RcaSummaryLine | null {
  if (!summary || summary.state === 'not_enabled') return null
  const line = (text: string, tone: RcaTone, action: RcaSummaryAction, pending = false): RcaSummaryLine => ({ text, tone, action, actionLabel: RCA_ACTION_LABELS[action], pending })
  const latest = summary.latest
  const pending = summary.state === 'queued' || summary.state === 'running'
  let verdict: RcaSummaryLine | null = null
  if (summary.outcome === 'supported' && summary.top_hypothesis) {
    const top = summary.top_hypothesis
    verdict = line(`#${top.rank || 1} ${top.title}${top.confidence ? ` (${top.confidence} confidence${top.accepted ? ', accepted' : ''})` : ''}`, top.accepted ? 'info' : 'warning', 'investigate')
  } else if (summary.outcome === 'no_supported_hypothesis') {
    verdict = line(`No cause supported · ${plural(summary.anomaly_count || 0, 'change', 'changes')} detected${summary.unexplained_target_count ? ` · ${plural(summary.unexplained_target_count, 'failed target', 'failed targets')} without one` : ''}`, 'info', 'review')
  } else if (summary.outcome === 'insufficient_evidence') {
    verdict = line('Too little evidence to judge a cause', 'warning', 'open')
  }
  if (verdict) {
    const notes: string[] = []
    if (latest && (latest.state === 'queued' || latest.state === 'running')) notes.push(`re-analysis ${latest.state}`)
    else if (latest?.state === 'failed') notes.push('latest analysis failed')
    if (summary.archive_changed) notes.push('archive changed since')
    return { ...verdict, text: [verdict.text, ...notes].join(' · '), pending }
  }
  switch (summary.state) {
    case 'queued':
      return line('Analysis queued', 'info', 'open', true)
    case 'running':
      return line('Analysis running', 'info', 'open', true)
    case 'failed':
      return line('Analysis failed', 'danger', 'open')
    case 'cancelled':
      return line('Analysis cancelled', 'info', 'open')
    default:
      return line('No analysis yet', 'info', 'open')
  }
}

// rcaAnomalyRole is what an anomaly's series is evidence of. For analyses
// that did not record it, it follows from what the series measures: actions
// are detail of transactions wherever a run defined those.
export function rcaAnomalyRole(assessment: Pick<RcaAssessment, 'anomalies'>, anomaly: Pick<RcaAnomaly, 'role' | 'series'>): string {
  if (anomaly.role) return anomaly.role
  if (anomaly.series.startsWith('transaction/')) return 'symptom'
  if (anomaly.series.startsWith('action/')) return assessment.anomalies.some(a => a.series.startsWith('transaction/')) ? 'detail' : 'symptom'
  if (anomaly.series.startsWith('dependency/') && /\/(total_ms|throughput)$/.test(anomaly.series)) return 'detail'
  return 'cause'
}

const isDetail = (role: string) => role === 'detail' || role === 'context'

// rcaChangeCount counts the anomalies a conclusion can rest on, without the
// detail that only describes them and the changes that chance explains.
export const rcaChangeCount = (assessment: Pick<RcaAssessment, 'anomalies'>): number =>
  assessment.anomalies.filter(a => !a.fdr_rejected && !isDetail(rcaAnomalyRole(assessment, a))).length

// rcaAnomalyCountText states the anomaly count, the detail and what chance
// explains apart.
export function rcaAnomalyCountText(assessment: Pick<RcaAssessment, 'anomalies'>): string {
  const changes = rcaChangeCount(assessment)
  const chance = assessment.anomalies.filter(a => a.fdr_rejected).length
  const detail = assessment.anomalies.length - changes - chance
  return `${changes.toLocaleString('en-US')}${detail ? ` and ${detail.toLocaleString('en-US')} of detail` : ''}${chance ? `, ${chance.toLocaleString('en-US')} within chance` : ''}`
}

// rcaLargestChanges are an assessment's strongest anomalies: the symptoms,
// then the causes, then the detail, then bursts that keep coming back, which
// are no news however large, each series once. Changes that chance explains are
// none. Within each they rank
// by peak z, the effect measured against each series' own spread, so changes
// in different units compare; earlier onsets first among equals.
export function rcaLargestChanges(assessment: RcaAssessment, limit = 5): RcaAnomaly[] {
  const order = (a: RcaAnomaly) => {
    if (a.recurring) return 3
    const role = rcaAnomalyRole(assessment, a)
    return role === 'symptom' ? 0 : isDetail(role) ? 2 : 1
  }
  const seen = new Set<string>()
  return assessment.anomalies.filter(a => !a.fdr_rejected)
    .sort((a, b) => order(a) - order(b) || Math.abs(b.peak_z || 0) - Math.abs(a.peak_z || 0) || Date.parse(a.onset) - Date.parse(b.onset))
    .filter(a => !seen.has(a.series) && Boolean(seen.add(a.series)))
    .slice(0, Math.max(0, limit))
}

// rcaPatternHypotheses are the hypotheses an error pattern overlaps: a
// symptom of the hypothesis is a transaction or action the pattern names,
// and the hypothesis's span touches the pattern's first to latest sighting.
// A pattern that names no action is not attributed to any hypothesis.
export function rcaPatternHypotheses(assessment: RcaAssessment, pattern: RunArchiveErrorPattern): RcaHypothesis[] {
  if (!pattern.actions?.length) return []
  const first = Date.parse(pattern.first_seen)
  const latest = Date.parse(pattern.latest_seen)
  const byId = new Map(assessment.anomalies.map(a => [a.id, a]))
  return assessment.hypotheses.filter(h => {
    const names = h.symptoms.flatMap(id => {
      const anomaly = byId.get(id)
      const population = anomaly ? rcaSeriesPopulation(anomaly.series) : null
      return population ? [population.name] : []
    })
    if (!names.some(name => pattern.actions?.includes(name))) return false
    const span = rcaHypothesisWindow(h, assessment.anomalies)
    if (!span) return false
    return !(Number.isFinite(first) && first > span.end) && !(Number.isFinite(latest) && latest < span.start)
  })
}

// rcaTimelineOverlays are an assessment's marks for the run timeline: every
// anomaly a hypothesis cites (its symptoms and causes, under the
// highest-ranked hypothesis citing it), the largest anomalies no hypothesis
// cites, the spans the run was not valid and its load steps. Each anomaly's
// ref opens its hypothesis ("hypothesis:<id>") or its window
// ("window:<start>~<end>").
export function rcaTimelineOverlays(assessment: RcaAssessment, phases: RcaPhaseMarker[] = [], uncitedLimit = 5): TimelineOverlay[] {
  const out: TimelineOverlay[] = []
  const cited = new Set<string>()
  for (const h of [...assessment.hypotheses].sort((a, b) => a.rank - b.rank)) {
    for (const { anomaly, role } of rcaHypothesisAnomalies(h, assessment.anomalies)) {
      if (cited.has(anomaly.id)) continue
      cited.add(anomaly.id)
      const w = rcaAnomalyWindow(anomaly)
      out.push({ id: `anomaly-${anomaly.id}`, kind: 'anomaly', start: Date.parse(anomaly.onset), end: w.end, tone: role === 'symptom' ? 'danger' : 'warning',
        label: `${role === 'symptom' ? 'Symptom' : 'Cause'}: ${rcaChangeAt(assessment, anomaly)} (#${h.rank} ${rcaSignatureLabel(h.signature)})`, ref: `hypothesis:${h.id}` })
    }
  }
  const uncited = rcaLargestChanges({ ...assessment, anomalies: assessment.anomalies.filter(a => !cited.has(a.id)).map(a => ({ ...a, role: rcaAnomalyRole(assessment, a) })) }, uncitedLimit)
  for (const anomaly of uncited) {
    const w = rcaAnomalyWindow(anomaly)
    out.push({ id: `anomaly-${anomaly.id}`, kind: 'anomaly', start: Date.parse(anomaly.onset), end: w.end, tone: 'accent',
      label: `Change: ${rcaChangeAt(assessment, anomaly)}`, ref: `window:${formatRcaWindow(w)}` })
  }
  for (const concern of rcaValidityConcerns(assessment.validity.windows)) {
    const start = Date.parse(concern.start)
    const end = Date.parse(concern.end)
    if (!Number.isFinite(start) || !Number.isFinite(end)) continue
    out.push({ id: `validity-${concern.start}`, kind: 'validity', start, end, tone: 'muted', label: `${rcaValidityLabel(concern.verdict)} ${formatRcaTime(start)} to ${formatRcaTime(end)}` })
  }
  phases.forEach((phase, i) => out.push({ id: `phase-${i}-${phase.at}`, kind: 'phase', start: phase.at, tone: 'muted', label: phase.label }))
  return out.filter(overlay => Number.isFinite(overlay.start))
}

// rcaErrorPatternAnchor is the element ID of an error pattern's row in the
// report's error-pattern table: a short stable hash of its signature
// (FNV-1a), so the root-cause panel can scroll to it.
export function rcaErrorPatternAnchor(signature: string): string {
  let hash = 0x811c9dc5
  for (let i = 0; i < signature.length; i += 1) {
    hash ^= signature.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193) >>> 0
  }
  return `error-pattern-${hash.toString(16).padStart(8, '0')}`
}

// rcaRevealElement scrolls an element of the page into view and marks it
// for a moment, for links within one report section.
export function rcaRevealElement(id: string): boolean {
  const element = typeof document === 'undefined' ? null : document.getElementById(id)
  if (!element) return false
  element.scrollIntoView?.({ block: 'center' })
  element.classList.add('rca-revealed')
  window.setTimeout(() => element.classList.remove('rca-revealed'), 2000)
  return true
}
