import { REPORT_SECTIONS, type ReportSection } from '../../appRouting'
import type { ReportAnnotations, ReportFinding, RunArchiveReport } from '../../types'
import type { JsonSuccessResponseBody } from '../../types/generated/openapi'
import { countMetricSlaResults, metricSlaFindingSentence, metricSlaResultsForReport } from '../metricSlaModel'
import { confidenceSummary } from './confidenceModel'
import { headlineTransaction } from './timeAnatomyModel'

export type FindingSeverity = ReportFinding['severity']

type ArchiveReportBody = NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>
/** A rule-based finding the server computed from the run's data (PT2.15). */
export type ReportInsight = NonNullable<ArchiveReportBody['insights']>[number]
/** A rule the server could not evaluate for want of an input, and why. */
export type ReportInsightNotEvaluated = NonNullable<ArchiveReportBody['insights_not_evaluated']>[number]

/** The server's insights; none for an archive from before PT2.15. */
export function reportInsights(report: RunArchiveReport | null | undefined): ReportInsight[] {
  const insights = (report as (RunArchiveReport & { insights?: ReportInsight[] | null }) | null | undefined)?.insights
  return Array.isArray(insights) ? insights.filter(insight => Boolean(insight?.id && insight.sentence?.trim())) : []
}

/** The insight rules that were not evaluated, each with its reason. */
export function insightsNotEvaluated(report: RunArchiveReport | null | undefined): ReportInsightNotEvaluated[] {
  const rules = (report as (RunArchiveReport & { insights_not_evaluated?: ReportInsightNotEvaluated[] | null }) | null | undefined)?.insights_not_evaluated
  return Array.isArray(rules) ? rules.filter(rule => Boolean(rule?.id)) : []
}

/** What each insight rule checks, for the "not evaluated" list. */
export const INSIGHT_RULE_LABELS: Record<string, string> = {
  connection_reuse_low: 'Connection reuse',
  time_outside_requests: 'Time spent outside requests',
  generator_memory_growth: 'Load generator memory growth',
  scalability_knee: 'Scalability knee',
  sla_crossed_at_load: 'SLA crossing by load',
  server_share_high: 'Server share of request time',
  sut_unobserved: 'System under test monitoring',
}

// The link each insight focus opens, worded like the other findings' links.
const INSIGHT_JUMP_LABELS: Record<string, string> = {
  'connection-reuse': 'Open connections',
  'time-anatomy': 'Open time anatomy',
  'load-generators': 'Open load generators',
  scalability: 'Open scalability curve',
  'monitor-evidence': 'Review monitoring',
}

const SEVERITIES: readonly FindingSeverity[] = ['major', 'minor', 'info']

/** Where a finding's one link goes: a section, the content to focus there, and a transaction to select. */
export interface FindingJump {
  section: ReportSection
  focus?: string
  transaction?: string
  label: string
}

export interface RankedFinding {
  /** Stable across loads of the same run, so the report builder can reference it. */
  id: string
  severity: FindingSeverity
  sentence: string
  /** Absent only on an analyst's own finding that replaces no generated one. */
  jump?: FindingJump
  /** Written by an analyst rather than derived from the run. */
  curated?: boolean
}

/** What the report itself does not hold: the run manifest's continue-on-error conflicts. */
export interface FindingsContext {
  continueOnErrorConflicts?: number
}

/** The list shows this many; the rest fold under "Show all". */
export const FINDINGS_VISIBLE = 7

interface Candidate extends RankedFinding {
  /** Generated finding ids (F-01…) an analyst's copy of this finding may carry. */
  aliases: string[]
}

type GeneratedKind = 'sla-breach' | 'error-patterns' | 'throughput' | 'evidence' | 'device' | 'config'

// The titles of the server's findings about the devices of a run: its
// deviceFindingTitles and deviceConditionsTitle (pkg/api/device_conditions.go).
// A Go test keeps this list in step with them.
const DEVICE_FINDING_TITLES: ReadonlySet<string> = new Set([
  "Device step times may include the driver's idle wait",
  'Device results are from a simulator',
  'Device not confirmed to be a real one',
  'Device was hot during the run',
  'Device temperature not known',
  'Device conditions limit the results',
])

// The server's generated findings (report.generated_findings) by kind, from
// their titles: their ids are positional (F-01…), so the title says what each is.
function generatedKind(finding: ReportFinding): GeneratedKind {
  const title = finding.title.trim()
  if (title === 'SLA target breached') return 'sla-breach'
  if (title === 'Recurring error pattern') return 'error-patterns'
  if (title.startsWith('Throughput ')) return 'throughput'
  if (title.startsWith('Evidence coverage')) return 'evidence'
  if (DEVICE_FINDING_TITLES.has(title)) return 'device'
  return 'config'
}

function slug(value: string): string {
  return value.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'finding'
}

function plural(count: number, one: string, many: string): string {
  return `${count.toLocaleString()} ${count === 1 ? one : many}`
}

// Where the verdict explanation's sentences begin: each reason's sentence
// (a transaction reason, "Metric SLA breached: …"), then the end-of-run
// details no reason states and any dashboard-threshold breaches. Matched,
// not split on: a scan consumes "Metric SLA breached: " whole, so the
// "SLA breached: " inside it never starts a sentence of its own (no
// lookbehind, which older Safari and WebKit cannot parse).
const EXPLANATION_SENTENCE = /Metric SLA breached: |End-of-run check: |SLA breached: |\d[\d,]* of [\d,]+ transactions? exceeded /g

function explanationSentences(explanation: string): string[] {
  const starts = [0, ...Array.from(explanation.matchAll(EXPLANATION_SENTENCE), match => match.index ?? 0)]
  return starts.map((start, index) => explanation.slice(start, starts[index + 1])).map(part => part.trim()).filter(Boolean)
}

/**
 * The server's explanation without its metric SLA reasons' sentences: those
 * are the metric SLA item's. Nothing else is reworded, so the SLA breach item
 * says what the verdict says. Undefined when the sentences cannot be told
 * apart (the count of metric sentences does not match the reasons).
 */
function explanationWithoutMetricSlas(explanation: string, metricReasons: number): string | undefined {
  const sentences = explanationSentences(explanation)
  const kept = sentences.filter(sentence => !sentence.startsWith('Metric SLA breached: '))
  if (sentences.length - kept.length !== metricReasons) return undefined
  return kept.join(' ')
}

function throughputSentence(report: RunArchiveReport, generated?: ReportFinding): string | undefined {
  const overview = report.overview
  const goal = overview?.goal_attainment
  if (goal) {
    const off = goal.over_windows + goal.under_windows
    if (off <= 0) return undefined
    return generated?.observed || `Throughput was off its goal in ${off.toLocaleString()} of ${plural(goal.windows, 'window', 'windows')}.`
  }
  // Stage-aware throughput: a stage misses only against the pace it could deliver.
  const stages = overview?.throughput_attainment
  if (stages) {
    if (stages.missed_stages <= 0) return undefined
    if (generated?.observed) return generated.observed
    const missed = stages.stages.filter(stage => stage.missed).slice(0, 3)
      .map(stage => `${stage.group} ${stage.name || `stage ${stage.stage_index + 1}`}`)
    return `Throughput was below its stage-scaled pace in ${stages.missed_stages.toLocaleString()} of ${plural(stages.stages.length, 'stage', 'stages')}${missed.length ? ` (${missed.join(', ')})` : ''}.`
  }
  // An archive from before stage-aware throughput: the interval tally.
  const intervals = overview?.throughput_missed_intervals ?? 0
  if (intervals <= 0) return undefined
  return `Throughput fell short of target in ${plural(intervals, 'interval', 'intervals')}.`
}

/**
 * rankFindings is the run's one findings list, each item once, in a fixed
 * order: the SLA breach (in the verdict's own words), metric SLAs, error
 * patterns, the server's major insights, stage throughput misses, the
 * time-anatomy headline, the other insights, evidence, telemetry and what the
 * devices were, then configuration conflicts. Evidence coverage is an item only
 * when Confidence is low; the header's chip carries it otherwise. When an
 * analyst saved curated findings, each replaces the generated item it was
 * copied from (same id) and keeps that item's rank and link; the rest follow.
 */
export function rankFindings(report: RunArchiveReport | null | undefined, annotations: Pick<ReportAnnotations, 'findings'> | null | undefined, context: FindingsContext = {}): RankedFinding[] {
  if (!report) return []
  const generated = report.generated_findings || []
  const ofKind = (kind: GeneratedKind) => generated.filter(finding => generatedKind(finding) === kind)
  const aliases = (kind: GeneratedKind) => ofKind(kind).map(finding => finding.id).filter(Boolean)
  const candidates: Candidate[] = []

  // The SLA breach in the verdict's own sentences, less its metric SLA
  // reasons: a failed metric SLA is the metric SLA item's, so it is stated
  // once and links to its own scoreboard. Explanations whose sentences cannot
  // be told apart are shown whole rather than lose a breach.
  const slaGenerated = ofKind('sla-breach')[0]
  const reasons = report.verdict?.reasons || []
  const metricReasons = reasons.filter(reason => reason.kind === 'metric_sla').length
  const explanation = report.verdict?.failed ? report.verdict.explanation?.trim() || '' : ''
  // An archive from before verdict reasons: the server's generated finding as written.
  const slaSentence = reasons.length === 0
    ? (slaGenerated ? (slaGenerated.observed || slaGenerated.title) : '')
    : explanation ? (explanationWithoutMetricSlas(explanation, metricReasons) ?? explanation) : ''
  if (slaSentence) {
    candidates.push({
      id: 'sla-breach', severity: 'major', aliases: aliases('sla-breach'),
      sentence: slaSentence,
      jump: { section: 'performance', focus: 'action-summary', label: 'Review SLA scoreboard' },
    })
  }

  const metricCounts = countMetricSlaResults(metricSlaResultsForReport(report))
  const metricSentence = metricSlaFindingSentence(metricCounts)
  if (metricSentence) {
    candidates.push({
      // On a metric-only failure an analyst's copy of the SLA finding belongs here.
      id: 'metric-slas', severity: metricCounts.failed > 0 ? 'major' : 'minor', aliases: slaSentence ? [] : aliases('sla-breach'),
      sentence: metricSentence,
      jump: { section: 'performance', focus: 'metric-slas', label: 'Review metric SLAs' },
    })
  }

  const patterns = report.error_patterns || []
  if (patterns.length > 0) {
    const top = [...patterns].sort((a, b) => b.count - a.count)[0]
    const patternFindings = ofKind('error-patterns')
    candidates.push({
      id: 'error-patterns',
      severity: patternFindings.some(finding => finding.severity === 'major') ? 'major' : 'minor',
      aliases: patternFindings.map(finding => finding.id).filter(Boolean),
      sentence: `${patterns.length === 1 ? 'One error pattern was' : `${patterns.length.toLocaleString()} error patterns were`} captured across all populations; the most frequent, "${top.sample || top.signature}", occurred ${plural(top.count, 'time', 'times')}.`,
      jump: { section: 'errors', focus: 'error-patterns', label: 'Investigate errors' },
    })
  }

  // The server's insights (PT2.15): major ones after the error patterns, the
  // rest after the time anatomy. Each is listed once per rule and subject.
  const insights = insightCandidates(report)
  candidates.push(...insights.filter(candidate => candidate.severity === 'major'))

  const throughputGenerated = ofKind('throughput')[0]
  const throughput = throughputSentence(report, throughputGenerated)
  if (throughput) {
    candidates.push({
      id: 'throughput', severity: 'minor', aliases: aliases('throughput'),
      sentence: throughput,
      jump: { section: 'performance', label: 'Inspect timeline' },
    })
  }

  const anatomy = headlineTransaction(report.time_anatomy)
  // An insight about the same transaction's time anatomy says it with numbers
  // and links to the same place: the tail headline is not repeated beside it.
  const anatomyCovered = Boolean(anatomy?.name) && insights.some(candidate => candidate.jump?.focus === 'time-anatomy' && candidate.jump.transaction === anatomy?.name)
  if (anatomy?.tail?.headline && !anatomyCovered) {
    candidates.push({
      id: 'time-anatomy', severity: 'info', aliases: [],
      sentence: `${anatomy.name}: ${anatomy.tail.headline}`,
      jump: { section: 'time', focus: 'time-anatomy', transaction: anatomy.name, label: 'Open time anatomy' },
    })
  }

  candidates.push(...insights.filter(candidate => candidate.severity !== 'major'))

  const confidence = confidenceSummary(report)
  if (confidence.level === 'low') {
    candidates.push({
      id: 'evidence', severity: 'major', aliases: aliases('evidence'),
      sentence: confidence.scorePct === undefined
        ? 'Confidence is low: review the evidence gaps before accepting these results.'
        : `Confidence is low: ${confidence.scorePct}% of the expected evidence was captured. Review the gaps before accepting these results.`,
      jump: { section: 'setup', focus: 'telemetry', label: 'Review evidence' },
    })
  }
  if (report.telemetry_acceptance?.outcome === 'fail' || report.overview?.telemetry?.status === 'breached') {
    candidates.push({
      id: 'telemetry', severity: 'minor', aliases: [],
      sentence: 'Telemetry stage health reported budget breaches during capture.',
      jump: { section: 'setup', focus: 'telemetry', label: 'Review telemetry health' },
    })
  }

  for (const finding of ofKind('device')) {
    candidates.push({
      id: slug(finding.title), severity: finding.severity, aliases: finding.id ? [finding.id] : [],
      sentence: finding.observed ? `${finding.title}: ${finding.observed}` : finding.title,
      jump: { section: 'device', label: 'Review device results' },
    })
  }

  const conflicts = context.continueOnErrorConflicts ?? 0
  if (conflicts > 0) {
    candidates.push({
      id: 'continue-on-error', severity: 'minor', aliases: [],
      sentence: `${plural(conflicts, 'group overrides', 'groups override')} the scenario policy for continue on error.`,
      jump: { section: 'setup', label: 'Review runtime conflicts' },
    })
  }
  const seen = new Set(candidates.map(candidate => candidate.id))
  for (const finding of ofKind('config')) {
    let id = `config-${slug(finding.title)}`
    for (let n = 2; seen.has(id); n += 1) id = `config-${slug(finding.title)}-${n}`
    seen.add(id)
    candidates.push({
      id, severity: finding.severity, aliases: finding.id ? [finding.id] : [],
      sentence: finding.observed ? `${finding.title}: ${finding.observed}` : finding.title,
      jump: { section: 'time', focus: 'network-diagnostics', label: 'Review network diagnostics' },
    })
  }

  const llm = report.llm ?? report.llm_inference
  if ((llm?.summary?.requests ?? llm?.total_requests ?? 0) > 0) {
    candidates.push({
      id: 'llm-diagnostics', severity: 'info', aliases: [],
      sentence: 'LLM inference diagnostics were captured for this run.',
      jump: { section: 'performance', label: 'View LLM diagnostics' },
    })
  }

  return mergeCurated(candidates, annotations?.findings || [])
}

function insightCandidates(report: RunArchiveReport): Candidate[] {
  // Once per rule and subject as written: subjects that differ only in case or
  // punctuation ("Login A", "login-a") are different transactions.
  const seen = new Set<string>()
  const usedIds = new Set<string>()
  return reportInsights(report).flatMap(insight => {
    const subject = insight.subject?.trim() || ''
    const key = `${insight.id}\n${subject}`
    if (seen.has(key)) return []
    seen.add(key)
    const base = subject ? `insight-${slug(insight.id)}-${slug(subject)}` : `insight-${slug(insight.id)}`
    let id = base
    for (let n = 2; usedIds.has(id); n += 1) id = `${base}-${n}`
    usedIds.add(id)
    const section = REPORT_SECTIONS.find(known => known === insight.jump?.section)
    const focus = insight.jump?.focus || undefined
    // A transaction's insight selects it there, so the anatomy opens on it.
    const transaction = subject && section === 'time' ? subject : undefined
    const jump: FindingJump | undefined = section ? {
      section,
      ...(focus ? { focus } : {}),
      ...(transaction ? { transaction } : {}),
      label: (focus && INSIGHT_JUMP_LABELS[focus]) || 'Open section',
    } : undefined
    return [{
      id,
      severity: SEVERITIES.includes(insight.severity as FindingSeverity) ? insight.severity as FindingSeverity : 'info',
      sentence: insight.sentence.trim(),
      // An analyst's copy carries the finding id, or the rule id (with its subject for a per-transaction rule).
      aliases: subject ? [`${insight.id}:${subject}`] : [insight.id, `insight-${slug(insight.id)}`],
      ...(jump ? { jump } : {}),
    }]
  })
}

function curatedSentence(finding: ReportFinding): string {
  const title = finding.title.trim()
  const observed = finding.observed?.trim()
  return observed ? `${title} — ${observed}` : title
}

function mergeCurated(candidates: Candidate[], curated: ReportFinding[]): RankedFinding[] {
  const strip = ({ id, severity, sentence, jump }: Candidate): RankedFinding => ({ id, severity, sentence, ...(jump ? { jump } : {}) })
  const written = curated.filter(finding => finding.title?.trim())
  if (written.length === 0) return candidates.map(strip)
  const placed = new Set<ReportFinding>()
  const ranked: RankedFinding[] = []
  const usedIds = new Set<string>()
  const add = (finding: RankedFinding) => {
    let id = finding.id
    for (let n = 2; usedIds.has(id); n += 1) id = `${finding.id}-${n}`
    usedIds.add(id)
    ranked.push({ ...finding, id })
  }
  for (const candidate of candidates) {
    const replacing = written.filter(finding => !placed.has(finding) && (finding.id === candidate.id || candidate.aliases.includes(finding.id)))
    if (replacing.length === 0) {
      add(strip(candidate))
      continue
    }
    // The analyst's copies take the generated item's place, rank and link.
    for (const finding of replacing) {
      placed.add(finding)
      add({ id: candidate.id, severity: finding.severity, sentence: curatedSentence(finding), jump: candidate.jump, curated: true })
    }
  }
  for (const finding of written) {
    if (placed.has(finding)) continue
    add({ id: finding.id || `analyst-${slug(finding.title)}`, severity: finding.severity, sentence: curatedSentence(finding), curated: true })
  }
  return ranked
}
