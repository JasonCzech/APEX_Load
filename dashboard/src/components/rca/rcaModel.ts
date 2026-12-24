import type { MetricsHistoryPoint, RunArchiveActionStats, RunArchiveErrorPattern, RunArchiveReport } from '../../types'
import type { TimelineOverlay } from '../runReport/timelineOverlays'
import { formatDateTime, formatTimeOfDay } from '../../utils/dateTime'
import type {
  RcaAnomaly,
  RcaAssessment,
  RcaChainStep,
  RcaAttribution,
  RcaContribution,
  RcaConfidence,
  RcaEvidenceRef,
  RcaHypothesis,
  RcaLoadLevel,
  RcaBaselineSelection,
  RcaLoadResponse,
  RcaRunChange,
  RcaOrigin,
  RcaOutcome,
  RcaValidityVerdict,
  RcaValidityWindow,
  ReportRootCause,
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

const humanize = (value: string) => {
  if (value === 'fdr_not_applied') return 'Changes not tested against chance'
  const text = value.replace(/_/g, ' ').trim()
  return text ? text[0].toUpperCase() + text.slice(1) : value
}

// Go's rcaSignatureTitles holds the same titles; a Go test compares them.
const SIGNATURE_LABELS: Record<string, string> = {
  autoscaling_lag: 'Autoscaling lag',
  cache_miss_storm: 'Cache misses',
  capacity_limit: 'Capacity limit',
  change_introduced: 'Change since the baseline',
  circuit_breaker: 'Circuit breaker open',
  cold_start: 'Cold start',
  consumer_lag: 'Consumer lag',
  cpu_throttling: 'CPU throttling',
  database_wait: 'Database wait',
  dead_letters: 'Dead letters',
  deployment_change: 'Deployment',
  device_app_crash: 'App crash on device',
  device_harness_latency: 'Slow device hub',
  device_memory_growth: 'App memory growth on device',
  device_resource_pressure: 'App CPU pressure on device',
  device_thermal: 'Hot device',
  device_ui_jank: 'Late frames on device',
  disk_io_saturation: 'Disk saturation',
  downstream_errors: 'Failing dependency',
  downstream_slowdown: 'Slow dependency',
  garbage_collection: 'Garbage collection',
  network_loss: 'Packet loss',
  gpu_compute_saturation: 'GPU compute saturation',
  inference_queueing: 'Inference queueing',
  kv_cache_saturation: 'KV cache saturation',
  network_phase: 'Network phase delay',
  node_pressure: 'Node pressure',
  pool_exhaustion: 'Pool exhaustion',
  provider_event: 'Provider event',
  load_generator: 'Load generator',
  broker_backlog: 'Broker backlog',
  rate_limited: 'Rate limiting',
  rebalance: 'Consumer rebalance',
  replication_lag: 'Replication lag',
  resource_pressure: 'Resource pressure',
  payload_growth: 'Larger responses',
  retries: 'Retries',
  slow_query: 'Slow query',
  thread_exhaustion: 'Thread exhaustion',
}

// rcaStatusLabel sentence-cases a status or evidence code.
export const rcaStatusLabel = (value: string) => humanize(value)

export const rcaSignatureLabel = (signature: string) => SIGNATURE_LABELS[signature] || humanize(signature)

export const RCA_OUTCOME_LABELS: Record<RcaOutcome, string> = {
  supported: 'Supported hypotheses',
  insufficient_evidence: 'Insufficient evidence',
  no_supported_hypothesis: 'No supported hypothesis',
}

export const RCA_VALIDITY_LABELS: Record<RcaValidityVerdict, string> = {
  valid: 'Valid run',
  suspect: 'Suspect run',
  invalid: 'Invalid run',
  unknown: 'Validity unknown',
}

export const rcaOutcomeLabel = (outcome: string) => RCA_OUTCOME_LABELS[outcome as RcaOutcome] || humanize(outcome)
export const rcaValidityLabel = (verdict: string) => RCA_VALIDITY_LABELS[verdict as RcaValidityVerdict] || humanize(verdict)

// Go's validityReasonWordings holds the same texts; a Go test compares them.
const RCA_VALIDITY_REASON_LABELS: Record<string, string> = {
  generator_cpu: 'A load generator held high CPU',
  generator_steal: 'A load generator lost CPU to steal',
  generator_throttled: "A load generator's CPU was throttled",
  generator_memory: 'A load generator was near its memory limit',
  generator_ports: 'A load generator ran low on ephemeral ports',
  generator_gc: 'A load generator was often paused for garbage collection',
  generator_shared_with_other_runs: 'A load generator was shared with other runs',
  generator_oom_kill: 'A load generator container was OOM-killed',
  dropped_results: 'Results were dropped',
  shed_arrivals: 'The open model shed arrivals',
  data_exhausted: 'Test data ran out',
  generator_stats_missing: 'Load generator statistics are missing',
  evidence_incomplete: 'Run evidence is incomplete',
  no_intervals: 'No intervals were archived',
  device_session_unopened: 'Device sessions did not open, so their VUsers sent no load',
  device_lost: 'Devices were lost during the run',
  device_samples_missing: "Many of the devices' samples are missing",
  shared_data_throttled: 'Live table capacity rejected operations',
  shared_data_outcome_unknown: 'Live table operations have unknown outcomes',
}

// rcaValidityReasonLabel says a run-validity reason code in words.
export const rcaValidityReasonLabel = (reason: string) => RCA_VALIDITY_REASON_LABELS[reason] || humanize(reason)

// rcaRankingSentence says how the supported hypotheses are ordered (engine
// rankDeeperFirst and rankConsequences, after the sort by confidence).
export const rcaRankingSentence = (count: number) => count === 1
  ? 'One hypothesis is supported. It says what would disprove it.'
  : `${count} hypotheses are listed, the highest confidence first, except that a cause comes before the dependency it lies behind, and what follows from a cause directly after it. Each says what would disprove it.`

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
      return 'danger'
    case 'suspect':
    case 'medium':
    case 'partial':
      return 'warning'
    default:
      return 'info'
  }
}

export const rcaConfidenceLabel = (confidence: RcaConfidence | string) => `${humanize(confidence)} confidence`

// RcaSeriesRef is a parsed series ID: transaction/<name>/<metric>,
// action/<name>/<metric>, dependency/<label>/<phase>,
// monitor/<provider>/<source>/<metric>/<digest>, event/<source>/<entity>/<kind>,
// imported/<dataset>/<metric>/<digest> or
// action_dimensions/<JSON tuple>/<metric>.
export interface RcaSeriesRef {
  dimension: string
  name: string
  metric: string
  provider?: string
}

export function parseRcaSeries(id: string): RcaSeriesRef {
  const parts = id.split('/')
  if (parts[0] === 'monitor' && parts.length >= 5) {
    return { dimension: 'monitor', provider: parts[1], name: parts.slice(3, -1).join('/'), metric: parts.slice(3, -1).join('/') }
  }
  if (parts[0] === 'imported' && parts.length >= 4) {
    return { dimension: 'imported', provider: parts[1], name: parts.slice(2, -1).join('/'), metric: parts.slice(2, -1).join('/') }
  }
  // transaction/<name>/errors/<class>: one kind of a transaction's failures.
  if ((parts[0] === 'transaction' || parts[0] === 'action') && parts.length >= 4 && parts[parts.length - 2] === 'errors' && ERROR_CLASS_LABELS[parts[parts.length - 1]]) {
    return { dimension: parts[0], name: parts.slice(1, -2).join('/'), metric: ERROR_CLASS_LABELS[parts[parts.length - 1]] }
  }
  // event/<source>/<entity>/<kind>: what a provider or the run recorded as happening.
  if (parts[0] === 'event' && parts.length >= 4) {
    return { dimension: 'event', provider: parts[1], name: parts.slice(2, -1).join('/'), metric: parts[parts.length - 1] }
  }
  // dependency/<label>/messaging/<metric> and
  // dependency/<label>/broker/<consumer group>/<metric>.
  if (parts[0] === 'dependency' && MESSAGING_METRICS.has(parts[parts.length - 1])) {
    const at = parts.findIndex((part, i) => i > 1 && i < parts.length - 1 && (part === 'messaging' || part === 'broker'))
    if (at > 0) return { dimension: 'dependency', name: [...parts.slice(1, at), ...parts.slice(at + 1, -1)].join('/'), metric: parts[parts.length - 1] }
  }
  // dependency/<protocol>:<target>/<protocol>/<metric>.
  const segment = parts[parts.length - 2]
  if (parts[0] === 'dependency' && parts.length >= 4 && PROTOCOL_SEGMENTS.has(segment) && parts[1].startsWith(`${segment}:`)) {
    return { dimension: 'dependency', name: parts.slice(1, -2).join('/'), metric: parts[parts.length - 1] }
  }
  if (parts.length >= 3) return { dimension: parts[0], name: parts.slice(1, -1).join('/'), metric: parts[parts.length - 1] }
  return { dimension: '', name: id, metric: '' }
}

// Go rcaMessagingMetrics.
const MESSAGING_METRICS = new Set(['offset_lag', 'age_ms', 'redelivery_rate', 'ack_ms', 'depth', 'lag', 'dead_letter', 'transfer_dead_letter'])

// The protocols of Go protocolMeasures.
const PROTOCOL_SEGMENTS = new Set(['database', 'grpc', 'websocket', 'java_http', 'browser'])

// Go rcaErrorClassTitles.
const ERROR_CLASS_LABELS: Record<string, string> = {
  app_crash: 'app crashes',
  app_not_responding: 'app not responding',
  assertion: 'failed assertions',
  connection: 'connection errors',
  http_4xx: 'HTTP 4xx errors',
  http_5xx: 'HTTP 5xx errors',
  other: 'other errors',
  resource_limit: 'load generator limits',
  session_lost: 'lost sessions',
  timeout: 'timeouts',
}

const METRIC_LABELS: Record<string, string> = {
  success_p95_ms: 'p95 latency of successes',
  p50_ms: 'median latency',
  p95_ms: 'p95 latency',
  p99_ms: 'p99 latency',
  phase_dns_ms: 'mean DNS time',
  phase_connect_ms: 'mean connect time',
  phase_tls_ms: 'mean TLS time',
  phase_server_ms: 'mean server time',
  phase_download_ms: 'mean download time',
  phase_unsplit_ms: 'mean request time of no known phase',
  phase_non_request_ms: 'mean time outside requests',
  phase_overlap_ms: 'mean overlap between requests',
  error_rate: 'error rate',
  throughput: 'throughput',
  dns_ms: 'DNS time',
  connect_ms: 'connect time',
  tls_ms: 'TLS time',
  server_ms: 'server time',
  total_ms: 'total time',
  retry_rate: 'retries',
  throttled_rate: 'throttled attempts',
  response_bytes: 'response size',
  fallback_rate: 'HTTP version fallbacks',
  new_connection_rate: 'new connections',
  cpu_pct: 'CPU',
  memory_pct: 'memory',
  mem_pss_mb: 'app memory',
  battery_temp_c: 'battery temperature',
  janky_frames_pct: 'janky frames',
  frame_p90_ms: 'p90 frame time',
  ui_ms: 'UI time',
  launch_cold_ms: 'cold launch time',
  launch_warm_ms: 'warm launch time',
  hub_rtt_ms: 'device hub round trip',
  command_ms: 'device command time',
  session_failures: 'device sessions not opened',
  gc_pause_pct: 'garbage collection pauses',
  ephemeral_port_pct: 'ephemeral ports in use',
  steal_pct: 'CPU steal',
  throttled_pct: 'CPU throttling',
  net_drops: 'packets dropped',
  retransmits: 'TCP retransmits',
  failover: 'controller failovers',
  vuser_restart: 'VUsers started again',
  refused_requests_pct: 'requests refused by the generator',
  offset_lag: 'consumer offset lag',
  age_ms: 'message age',
  redelivery_rate: 'redeliveries',
  ack_ms: 'acknowledgement time',
  depth: 'queue depth',
  lag: 'consumer lag at the broker',
  dead_letter: 'dead-lettered messages',
  transfer_dead_letter: 'messages dead-lettered in transfer',
  query_ms: 'query time',
  call_ms: 'call time',
  first_message_ms: 'time to first message',
  deadline_exceeded_rate: 'deadlines exceeded',
  handshake_ms: 'handshake time',
  ping_rtt_ms: 'ping round trip',
  write_wait_ms: 'wait to write',
  reconnects: 'reconnections',
  enclosing_ms: 'call time with encoding',
  encoding_ms: 'encoding time',
  console_error: 'console errors',
  problem: 'problems',
  alert: 'firing alerts',
  alert_pending: 'pending alerts',
  target_down: 'targets down',
  deployment: 'deployments',
  eviction: 'pods evicted',
  node_condition: 'node conditions',
  change_event: 'changes',
  event: 'events',
  error_log: 'error logs',
}

const PROVIDER_LABELS: Record<string, string> = {
  dynatrace: 'Dynatrace',
  prometheus: 'Prometheus',
  appdynamics: 'AppDynamics',
  elasticsearch: 'Elasticsearch',
  kubernetes: 'Kubernetes',
}

export const rcaProviderLabel = (provider: string) => PROVIDER_LABELS[provider] || provider

const DOCUMENT_METRIC_LABELS: Record<string, string> = {
  fcp: 'FCP',
  lcp: 'LCP',
  cls: 'CLS',
  inp: 'INP',
}

// jointTupleLabel reads an action-dimension tuple ([action, network
// profile, hierarchy, phase]) as its non-empty parts.
function jointTupleLabel(name: string): string {
  try {
    const tuple: unknown = JSON.parse(name)
    if (Array.isArray(tuple)) return tuple.filter(part => typeof part === 'string' && part).join(' · ') || name
  } catch { /* Not a tuple: shown as recorded. */ }
  return name
}

export function rcaSeriesLabel(id: string): string {
  const s = parseRcaSeries(id)
  if (s.dimension === 'monitor') return `${s.name} · ${rcaProviderLabel(s.provider || '')}`
  if (s.dimension === 'imported') return `${s.name} · imported dataset ${(s.provider || '').slice(0, 8)}`
  if (!s.metric) return id
  if (s.dimension === 'action_dimensions') return `${jointTupleLabel(s.name)} · ${METRIC_LABELS[s.metric] || s.metric.replace(/_/g, ' ')}`
  if (s.dimension === 'browser_document') {
    // browser_document/<metric>/<tuple digest>/<statistic>: one measurement
    // tuple (engine, device profile, cohort, phase, group) of a document metric.
    // The digest names the whole tuple, not the runtime cohort a panel's
    // cohort filter takes, so it is labelled as a tuple.
    const [metric, digest] = s.name.split('/')
    return `${DOCUMENT_METRIC_LABELS[metric] || metric} ${s.metric} · tuple ${(digest || '').slice(0, 8)}`
  }
  return `${s.name} · ${METRIC_LABELS[s.metric] || s.metric.replace(/_/g, ' ')}`
}

// rcaSeriesPopulation is the report population a transaction or action
// series belongs to, or null for dependency and monitor series.
export function rcaSeriesPopulation(id: string): { population: 'transaction' | 'action'; name: string } | null {
  const s = parseRcaSeries(id)
  return s.dimension === 'transaction' || s.dimension === 'action' ? { population: s.dimension, name: s.name } : null
}

// PATTERN_TEXT says how a change that is no step differed (Go rcaPatternTexts).
const PATTERN_TEXT: Record<string, string> = { bursts: 'in short bursts', dispersion: 'more variable', tail: 'slowest results only' }

export function formatRcaEffect({ fdr_rejected, pattern, ...anomaly }: Pick<RcaAnomaly, 'effect' | 'unit' | 'recurring' | 'pattern' | 'fdr_rejected'>): string {
  if (fdr_rejected) return `${formatRcaEffect({ ...anomaly, pattern })}, within chance`
  if (pattern) return `${formatRcaEffect(anomaly)}, ${PATTERN_TEXT[pattern] || pattern.replace(/_/g, ' ')}`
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
export function rcaSymptomLabel(assessment: Pick<RcaAssessment, 'anomalies' | 'state_symptoms'>, id: string): string {
  const anomaly = assessment.anomalies.find(a => a.id === id)
  if (anomaly) return rcaSeriesLabel(anomaly.series)
  const target = (assessment.state_symptoms || []).find(s => s.target.id === id)?.target
  return target ? rcaTargetText(target) : id
}

// rcaStateLines say how near their limits the resources a hypothesis rests on
// stayed (Go rcaStateEvidenceText).
export function rcaStateLines(h: Pick<RcaHypothesis, 'states'>, assessment: Pick<RcaAssessment, 'state_evidence'>): string[] {
  return (assessment.state_evidence || []).filter(e => h.states?.includes(e.id))
    .map(e => `${rcaSeriesLabel(e.series)} stayed at ${Math.round(e.utilization * 100)}% of its limit at ${e.level}`)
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
  return ref.link && /^https?:\/\//i.test(ref.link) ? ref.link : undefined
}

// rcaLimitationLabel names a limitation code for people.
export function rcaLimitationLabel(code: string): string {
  return humanize(code)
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

// rcaContributionText states one step's part of a transaction's change (Go
// rcaContributionText).
export function rcaContributionText(anomaly: Pick<RcaAnomaly, 'series'>, c: RcaContribution): string {
  const failures = anomaly.series.endsWith('/error_rate')
  let name = c.action
  if (!c.node) {
    if (failures) name = 'Other steps, and failures no step reported'
    else name = c.share_pct < 0 ? 'Other steps and overlap between parallel steps' : 'Other steps and time outside requests'
  }
  const errors = Math.round(c.delta_errors ?? 0)
  const amount = failures
    ? `${errors < 0 ? '−' : '+'}${Math.abs(errors).toLocaleString()} failures`
    : `${formatRcaEffect({ effect: c.delta_ms ?? 0, unit: 'ms' })} mean`
  return `${name}: ${amount}, ${Math.round(c.share_pct)}% of the change`
}

const PHASE_LABELS: Record<string, string> = {
  dns: 'DNS time',
  connect: 'Connect time',
  tls: 'TLS time',
  server: 'Server time',
  download: 'Download time',
  unsplit: 'Request time of no known phase',
  non_request: 'Time outside requests',
  overlap: 'Overlap between parallel requests',
}

// rcaAttributionLines states where a transaction's added time went: how much it
// is, then each phase, each call and what is left (Go rcaAttributionLines).
export function rcaAttributionLines(x: RcaAttribution, time: (value: string) => string): string[] {
  const effect = (ms: number) => formatRcaEffect({ effect: ms, unit: 'ms' })
  const lines = [`The mean${x.basis === 'tail_band_mean' ? ' of the slowest 5%' : ''} changed by ${effect(x.change_ms)} over ${x.instances} instances against ${x.reference_instances}`]
  const add = (name: string, ms: number, more = '') => {
    const share = ms / x.change_ms * 100
    if (Math.abs(share) >= 0.5) lines.push(`${name}: ${effect(ms)}, ${Math.round(share)}% of the added time${more}`)
  }
  for (const p of x.phases) add(PHASE_LABELS[p.phase] || p.phase, p.delta_ms, p.onset ? `, rising from ${time(p.onset)}` : '')
  for (const c of x.components) {
    const calls = Math.abs(c.count_ms) >= 0.005 * Math.abs(x.change_ms) ? `; ${effect(c.count_ms)} of it from ${c.calls.toFixed(1)} calls each instead of ${c.reference_calls.toFixed(1)}` : ''
    add(c.dependency ? `${c.action} (${c.dependency})` : c.action, c.delta_ms, calls)
  }
  add('Other calls, time outside requests and overlap', x.residual_ms)
  return lines
}

// rcaAddedTimeText says how much of the time added to a hypothesis's symptom was
// spent where it says the cause is, or is empty (Go rcaAddedTimeText).
export function rcaAddedTimeText(h: Pick<RcaHypothesis, 'explains_pct' | 'explains_basis' | 'explains_where' | 'explains_phases'>): string {
  if (h.explains_pct == null) return ''
  // Beside time that fell it can be more than all.
  const share = h.explains_pct >= 99.5 ? 'All' : h.explains_pct < 0.5 ? 'None' : `${Math.round(h.explains_pct)}%`
  const added = h.explains_basis === 'tail_band_mean' ? 'the time added to the slowest 5%' : 'the added mean time'
  const names: Record<string, string> = { dns: 'DNS', tls: 'TLS' }
  const phases = (h.explains_phases || []).filter(phase => phase !== 'unsplit').map(phase => names[phase] || phase)
  return `${share} of ${added} was spent in ${phases.length ? `the ${phases.join(', ')} time of ` : ''}calls to ${(h.explains_where || []).join(', ')}`
}

const SUCCESS_SHIFT_TEXT: Record<string, string> = {
  also_slowed: 'Successful requests slowed too',
  failures_only: 'Successful requests did not move with it: the change is in the failed ones',
  successes_slowed: 'Successful requests slowed: the fall comes from the failed ones',
  insufficient: 'Too few successful requests to say whether they slowed too',
}

const seriesPatterns = new WeakMap<RcaAssessment, RegExp>()

// The series IDs an engine phrase may hold: those the assessment lists, the
// longest first, and any other provider's or imported one, which ends in its
// digest.
function seriesPattern(assessment: RcaAssessment): RegExp {
  let pattern = seriesPatterns.get(assessment)
  if (!pattern) {
    const ids = new Set([...(assessment.anomalies || []), ...(assessment.state_evidence || []), ...(assessment.load_response || [])].map(x => x.series).filter(id => id.includes('/')))
    const known = [...ids].sort((a, b) => b.length - a.length).map(id => id.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
    pattern = new RegExp([...known, '\\b(?:monitor|imported)/[^/\\s]+/.+?/[0-9a-f]{12}\\b'].join('|'), 'g')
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
  const named = trimmed.replace(pattern, id => rcaSeriesLabel(id))
  if (trimmed.search(pattern) !== 0) return say(named)
  const mark = '\u0000'
  return say(mark + named).replace(mark, '')
}

// rcaLimitationDetail states a limitation of the analysis for people (Go
// rcaLimitationText).
export function rcaLimitationDetail(assessment: RcaAssessment, { code, detail }: { code: string; detail?: string }): string {
  if (!detail) return ''
  const text = code === 'generator_metrics_missing' ? detail.replace(/\b[a-z]+(?:_[a-z]+)*_pct\b/g, name => METRIC_LABELS[name] || name) : detail
  return rcaSeriesInWords(assessment, text, rcaReasonCodesInWords)
}

// rcaReasonText states an engine reason for people, naming the signatures it
// lists by their titles (Go rcaReasonText).
export function rcaReasonText(reason: string): string {
  return rcaSentence(reason.replace(/^(a supported cause lies behind this dependency: )(.+)$/,
    (_match, lead: string, names: string) => lead + names.split(', ').map(name => rcaSignatureLabel(name).toLowerCase()).join(', ')))
}

const RELATION_LABELS: Record<string, string> = {
  precedes: 'began before',
  precedes_by_lag: 'changed ahead of',
  unordered: 'began at about the same time as',
  load_coincident: 'began with a load step, as did',
  leads_to: 'came first and can lead to',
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

// rcaFaultLines lists each fault with what follows from it, or nothing when
// nothing does (Go rcaFaultLines).
export function rcaFaultLines(assessment: RcaAssessment): string[] {
  const faults = assessment.faults ?? []
  if (!faults.some(f => f.members.length > 1)) return []
  const names = new Map(assessment.hypotheses.map(h => [h.id, rankedName(h)]))
  return faults.map(f => {
    const [root, ...others] = f.members.map(id => names.get(id) ?? id)
    return others.length ? `${root}, with ${others.join(', ')}` : root
  })
}

// rcaUnexplainedLabels names the symptoms no hypothesis explains.
export function rcaUnexplainedLabels(assessment: RcaAssessment): string[] {
  return rcaCollapseLabels((assessment.unexplained_symptoms ?? []).map(id => rcaSymptomLabel(assessment, id)))
}

// rcaRelationText says how a cause began beside its symptom (Go
// rcaRelationText).
export function rcaRelationText(relation: string): string {
  return RELATION_LABELS[relation] || relation.replace(/_/g, ' ')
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

const SHAPE_TEXT: Record<string, string> = {
  whole: 'Typical results moved with the slowest',
  tail: 'Only the slowest results moved',
  bimodal: 'Results split into a fast and a slow group',
  undetermined: 'Neither clearly all results moved nor only the slowest',
}

// rcaShapeText says which part of the results a latency change moved, or is
// empty when no percentile is known (Go rcaShapeText).
export function rcaShapeText(shape: RcaAnomaly['shape']): string {
  if (!shape) return ''
  const changes = ([['p50', shape.p50_change], ['p95', shape.p95_change], ['p99', shape.p99_change]] as const).flatMap(([name, change]) => {
    if (change === undefined) return []
    const pct = Math.round(change * 100)
    return [`${name} ${pct < 0 ? '' : '+'}${pct || 0}%`]
  })
  return changes.length ? `${SHAPE_TEXT[shape.kind] || humanize(shape.kind)}: ${changes.join(', ')} (${shape.samples} results)` : ''
}

// rcaErrorDetails states which results are behind an anomaly, and what failed,
// one line each (Go rcaErrorDetails); formatTime names the first failure's time.
export function rcaErrorDetails(anomaly: Pick<RcaAnomaly, 'errors' | 'first_failure' | 'success_shift' | 'shape'>, formatTime: (iso: string) => string): string[] {
  const label = (name: string) => {
    const text = ERROR_CLASS_LABELS[name] || humanize(name)
    return text[0].toUpperCase() + text.slice(1)
  }
  const shape = rcaShapeText(anomaly.shape)
  const lines = shape ? [shape] : []
  for (const e of anomaly.errors || []) {
    lines.push(`${label(e.class)}${e.status_code ? ` (mostly ${e.status_code})` : ''}: ${Math.round(e.share_pct)}% of the failures, ${formatRcaEffect({ effect: e.delta_pts, unit: '%' })}`)
  }
  const first = anomaly.first_failure
  if (first) {
    lines.push(`First at ${formatTime(first.at)}${first.action ? ` in ${first.action}` : ''}${first.status_code ? `, HTTP ${first.status_code}` : ''}${first.signature ? `: ${first.signature}` : ''}`)
  }
  if (anomaly.success_shift) lines.push(SUCCESS_SHIFT_TEXT[anomaly.success_shift] || humanize(anomaly.success_shift))
  return lines
}

const COMPARATOR_TEXT: Record<string, string> = { lt: '<', lte: '≤', gt: '>', gte: '≥', eq: '=', neq: '≠' }

// STATE_TEXT says why a breached target has no change (Go rcaStateTexts).
const STATE_TEXT: Record<string, string> = {
  no_onset: 'No change found at any one steady load: it held throughout, was breached only while the load changed, or drifted too slowly to detect',
  load_dependent: 'No change found at any one steady load, but it was much worse at one load than at another',
  not_judged: 'Nothing that measures it was judged over time, so when it began is not known',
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
  const measure = t.source === 'transaction_sla' ? 'met by' : `${t.statistic || ''} ${t.metric.replace(/_/g, ' ')}`.trim()
  return `${t.name}: ${measure} ${COMPARATOR_TEXT[t.comparator] || t.comparator} ${limit}${unit}${t.observed === undefined ? '' : `, observed ${observed}${unit}`}`
}

// rcaTargetDevicesText names the devices that missed a target most (Go
// rcaTargetDevicesText).
function rcaTargetDevicesText(t: RcaTarget): string {
  if (!t.devices?.length) return ''
  const elsewhere = t.missed_elsewhere ? `; ${t.missed_elsewhere} more misses on other devices, or on ones not known` : ''
  return `Missed most on ${t.devices.map(d => `${d.label} (${d.missed} of ${d.judged})`).join(', ')}${elsewhere}`
}

// rcaAgainst says what a change is measured against (Go rcaChangeText).
export function rcaAgainst(a: Pick<RcaAnomaly, 'scope'>): string {
  if (a.scope === 'load') return 'the baseline run'
  return a.scope === 'level' ? 'what the lower loads predict' : 'earlier intervals at the same load'
}

// rcaScopeText names what an anomaly was found by, for a table.
export function rcaScopeText(a: Pick<RcaAnomaly, 'scope' | 'level'>): string {
  if (a.scope === 'load') return `Against baseline${a.level ? ` (${a.level})` : ''}`
  return a.scope === 'level' ? `As the load grew${a.level ? ` (from ${a.level})` : ''}` : 'Over time'
}

// rcaRunChangeText says what changed since the baseline run. A report leaves
// out a build's commit (Go rcaRunChangeText).
export function rcaRunChangeText(c: RcaRunChange, forReport = false): string {
  const text = `${humanize(c.kind)}${c.subject ? ` ${c.subject}` : ''}${c.scope !== 'run' ? ` of ${c.scope}` : ''}`
  if (c.before === 'unrecorded' || c.after === 'unrecorded') return `${text}: not recorded for both runs, so it is not known whether it changed`
  const amounts = c.before && c.after && !(forReport && c.kind === 'build') ? ` from ${c.before} to ${c.after}` : ''
  const doubt = c.context ? ', for context: it shapes the load generators\' own traffic, not the devices\' link'
    : c.uncertain && c.kind === 'app_build' ? ', though nothing confirms that this is what the devices ran'
      : c.uncertain ? ', which may be of no consequence' : ''
  return `${text} changed${amounts}${doubt}`
}

// rcaBaselineSelectionText says which run was chosen as the baseline, or why
// none was (Go rcaBaselineSelectionText).
export function rcaBaselineSelectionText(s?: RcaBaselineSelection): string {
  if (!s) return ''
  if (s.status === 'selected') {
    const runs = s.rolling?.length ?? 0
    return `Run ${s.selected_test_id} was chosen as the baseline: the newest valid earlier run of the scenario at this load${s.acceptance === 'not_configured' ? ', none of which passed an SLA' : ' that passed its SLA'}.${runs >= 3 ? ` Its levels are judged by how ${runs} such runs differ.` : ''}`
  }
  if (s.status === 'scenario_unrecorded') return 'No baseline was chosen: the run is of no saved scenario.'
  if (s.status === 'selection_unavailable') return 'No baseline was chosen: the scenario\'s earlier runs could not be judged.'
  return `No baseline was chosen: none of the scenario's earlier runs qualified (${s.inventory_count} listed, ${s.inspected} opened).`
}

// rcaLoadResponseText says where a series ran out or bends as the load grew,
// or is empty when it did neither (Go rcaLoadResponseText).
export function rcaLoadResponseText(r: RcaLoadResponse): string {
  const unit = r.load_unit === 'rate' ? 'per second' : 'VUsers'
  if (r.class === 'reaches_bound' && r.bound_at_load !== undefined) return `${rcaSeriesLabel(r.series)} reached its limit at ${rcaTargetAmounts(r.bound_at_load)[0]} ${unit}`
  if (r.last_good_load === undefined || r.first_degraded_load === undefined) return ''
  const [good, degraded] = rcaTargetAmounts(r.last_good_load, r.first_degraded_load)
  return `${rcaSeriesLabel(r.series)} bends between ${good} and ${degraded} ${unit} (${r.quality} fit)`
}

export interface RcaBreachedTarget {
  id: string
  text: string
  status: string
  findings: string[]
}

// rcaBreachedTargets gathers a run's breached targets, failures first, each
// with the devices that missed it most and the changes that breached it, or that
// there was none (Go
// reportBreachedTargets).
export function rcaBreachedTargets(assessment: Pick<RcaAssessment, 'anomalies' | 'state_symptoms'>, formatTime: (iso: string) => string): RcaBreachedTarget[] {
  const found = new Map<string, RcaBreachedTarget>()
  const add = (t: RcaTarget, finding: string) => {
    const known = found.get(t.id)
    if (known) known.findings.push(finding)
    else found.set(t.id, { id: t.id, text: rcaTargetText(t), status: t.status, findings: [rcaTargetDevicesText(t), finding].filter(Boolean) })
  }
  for (const a of assessment.anomalies || []) {
    for (const t of a.targets || []) {
      add(t, `${rcaSeriesLabel(a.series)} (${formatRcaEffect(a)}, against ${rcaAgainst(a)}) from ${formatTime(a.onset)}${t.ambiguous ? ', counted over every group that ran it' : ''}`)
    }
  }
  for (const s of assessment.state_symptoms || []) add(s.target, STATE_TEXT[s.state] || humanize(s.state))
  return [...found.values()].sort((a, b) => Number(a.status !== 'fail') - Number(b.status !== 'fail'))
}

// rcaUnexplainedTargetCount counts the targets the run failed that neither a
// change nor a hypothesis explains.
export function rcaUnexplainedTargetCount(assessment: Pick<RcaAssessment, 'state_symptoms' | 'hypotheses'>): number {
  return (assessment.state_symptoms || []).filter(s => s.target.status === 'fail' && !assessment.hypotheses.some(h => h.symptoms.includes(s.target.id))).length
}

// rcaNothingChanged is what an analysis without a change or a hypothesis says:
// a run that failed its targets did not go well for want of one.
export function rcaNothingChanged(assessment: Pick<RcaAssessment, 'state_symptoms' | 'hypotheses' | 'acceptance'>): string {
  const failed = rcaUnexplainedTargetCount(assessment)
  if (failed > 0) return `The run failed ${failed === 1 ? 'a target' : `${failed} targets`}, but nothing changed beyond its own spread: ${failed === 1 ? 'it' : 'they'} held throughout, drifted too slowly to detect, or could not be judged over time.`
  if (assessment.acceptance?.status === 'breached') return 'The run breached its acceptance criteria, but nothing changed beyond its own spread, so no signature has a symptom to explain.'
  return 'Nothing changed beyond its own spread, and no signature explains a symptom.'
}

// rcaHypothesisPath names the nodes from a symptom to a hypothesis's
// evidence, or is empty when nothing connects them (Go reportHypothesisPath).
export function rcaHypothesisPath(assessment: RcaAssessment, hypothesis: Pick<RcaHypothesis, 'path'>): string {
  const path = hypothesis.path || []
  return path.length > 1 ? path.map(id => rcaGraphNodeLabel(assessment, id)).join(' → ') : ''
}

// The engine's reasons that say nothing connects a cause to its symptom
// (pkg/rca Reason*).
const UNCONNECTED_REASONS = [
  'no used graph path connects the evidence to the symptom',
  'the run recorded no call from the symptom to any dependency',
  'the archive does not say which transaction made every call',
]

// rcaPathText states a hypothesis's path where one must be stated: a cause
// measured on the symptom itself is connected without any step between them,
// and an analysis that stored no path does not say either way.
export function rcaPathText(assessment: RcaAssessment, hypothesis: Pick<RcaHypothesis, 'path' | 'confidence_reasons'>): string {
  const path = hypothesis.path || []
  if (path.length > 1) return rcaHypothesisPath(assessment, hypothesis)
  if (path.length === 1) return `${rcaGraphNodeLabel(assessment, path[0])} (measured on it directly)`
  return hypothesis.confidence_reasons.some(reason => UNCONNECTED_REASONS.some(known => reason.startsWith(known))) ? 'Not connected' : 'Not recorded'
}

// rootCauseSourceLabel says where a report's generated root cause came from
// (Go reportRootCauseSourceLabel).
export function rootCauseSourceLabel(view: ReportRootCause): string {
  return view.source === 'v2'
    ? `Root-cause v2, analysis revision ${view.revision ?? 0} (${view.engine || 'engine not recorded'})`
    : `Root-cause v1 summary (${view.schema_version})`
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
export const rcaReasonCodesInWords = (text: string) => text.replace(/\b([a-z0-9]+(?:_[a-z0-9]+)+) of /g, (match, code: string) => METRIC_LABELS[code] ? `${METRIC_LABELS[code]} of ` : match).replace(/(the run is [a-z]+|the run's validity is unknown|the run was [a-z]+ from [0-9:]+ to [0-9:]+) \(([a-z0-9_]+(?:, [a-z0-9_]+)*)\)/g, (_match, phrase: string, codes: string) =>
  // The engine writes the times of a doubt in UTC.
  `${phrase}${phrase.startsWith('the run was ') ? ' UTC' : ''} (${codes.split(', ').map(rcaValidityReasonLabel).map(label => label[0].toLowerCase() + label.slice(1)).join('; ')})`)

// rcaSentence capitalizes the first letter of an engine phrase, with its
// validity reason codes in words.
export function rcaSentence(text: string): string {
  const trimmed = rcaReasonCodesInWords(text).trim()
  return trimmed ? trimmed[0].toUpperCase() + trimmed.slice(1) : trimmed
}

// rcaLimitationText presents an engine limitation for people: the engine
// names competing signatures by identifier ("competing resource_pressure
// could not be judged"), which become their titles. Stored analyses keep the
// engine's wording, so this covers old ones too.
export function rcaLimitationText(text: string): string {
  return rcaSentence(text.replace(/competing ([a-z][a-z0-9_]*) could not be judged/g, (_match, name: string) => `the competing cause ${rcaSignatureLabel(name)} could not be judged`))
}

export function formatRcaDuration(ns: number): string {
  const seconds = ns / 1e9
  if (!Number.isFinite(seconds) || seconds <= 0) return '0 s'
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
  if (!summary) return null
  const line = (text: string, tone: RcaTone, action: RcaSummaryAction, pending = false): RcaSummaryLine => ({ text, tone, action, actionLabel: RCA_ACTION_LABELS[action], pending })
  if (summary.state === 'not_enabled') {
    return line(summary.analysis_enabled
      ? 'Root-cause analyses run but are not shown in this project'
      : 'Root-cause analysis is not enabled for this project', 'info', 'none')
  }
  const latest = summary.latest
  const pending = summary.state === 'queued' || summary.state === 'running'
  let verdict: RcaSummaryLine | null = null
  if (summary.outcome === 'supported' && summary.top_hypothesis) {
    const top = summary.top_hypothesis
    verdict = line(`#${top.rank || 1} ${top.title}${top.confidence ? ` (${top.confidence} confidence)` : ''}`, 'warning', 'investigate')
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
        label: `${role === 'symptom' ? 'Symptom' : 'Cause'}: ${rcaSeriesLabel(anomaly.series)} ${formatRcaEffect(anomaly)} at ${formatRcaClock(anomaly.onset)} (#${h.rank} ${rcaSignatureLabel(h.signature)})`, ref: `hypothesis:${h.id}` })
    }
  }
  const uncited = rcaLargestChanges({ ...assessment, anomalies: assessment.anomalies.filter(a => !cited.has(a.id)).map(a => ({ ...a, role: rcaAnomalyRole(assessment, a) })) }, uncitedLimit)
  for (const anomaly of uncited) {
    const w = rcaAnomalyWindow(anomaly)
    out.push({ id: `anomaly-${anomaly.id}`, kind: 'anomaly', start: Date.parse(anomaly.onset), end: w.end, tone: 'accent',
      label: `Change: ${rcaSeriesLabel(anomaly.series)} ${formatRcaEffect(anomaly)} at ${formatRcaClock(anomaly.onset)}`, ref: `window:${formatRcaWindow(w)}` })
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
