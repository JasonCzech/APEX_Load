// Root-cause v2 contract (apexload.root_cause.v2), as the controller returns
// it from /tests/{id}/archive/root-cause/v2 and .../analyses/{analysis_id}.
// The controller may send null for an empty list; normalizeRcaAssessment
// (components/rca/rcaModel) makes every list present.

export type RcaOutcome = 'supported' | 'insufficient_evidence' | 'no_supported_hypothesis'
export type RcaConfidence = 'high' | 'medium' | 'low'
export type RcaValidityVerdict = 'valid' | 'suspect' | 'invalid' | 'unknown'
export type RcaAnalysisState = 'none' | 'queued' | 'running' | 'completed' | 'failed' | 'cancelled'
export type RcaOrigin = 'requested' | 'automatic'

export interface RcaInputDigests {
  browser_selection?: string
  archive: string
  evidence_revision: number
  baseline?: string
  // The automatic baseline's receipt, and the runs of its rolling baseline.
  baseline_selection?: string
  baseline_set?: string
  mapping?: string
  metric_kinds?: string
  // Set when the providers were asked again after an earlier analysis.
  enrichment?: string
  policy?: string
  browser_symptoms?: boolean
  engine: string
  signature_set?: string
}

export interface RcaEvidenceRef {
  id: string
  kind: string
  locator: string
  digest?: string
  // A provider_event also names the monitor source that recorded it, its
  // title and the provider's page about it.
  source?: string
  title?: string
  link?: string
}

export interface RcaAnomaly {
  id: string
  series: string
  onset: string
  end: string
  onset_uncertainty_ns: number
  // level (since engine v13) is against what the run's lower loads predict.
  scope: 'time' | 'load' | 'level'
  direction: 'increase' | 'decrease'
  recovered: boolean
  // superseded says that a larger change of the series took over at end.
  superseded?: boolean
  // since_previous is what is known of the series since the change like it that ended
  // before this one began; only quiet says that they are two.
  since_previous?: 'quiet' | 'not_judged' | 'not_comparable'
  // recurring says that surges of events like this one kept coming back
  // before it.
  recurring?: boolean
  // pattern says how a change that is no step differed.
  pattern?: 'bursts' | 'dispersion' | 'tail'
  // fdr_rejected says that chance explains a change like this among so many
  // series; it supports nothing.
  fdr_rejected?: boolean
  level: string
  effect: number
  unit: string
  // What the series was and became; absent for bursts of events and in analyses
  // from before the engine kept them.
  reference_median?: number | null
  observed_median?: number | null
  peak_z: number
  baseline: { test_id?: string; qualification?: string }
  evidence: RcaEvidenceRef[]
  // role says what the series is evidence of; analyses before engine v11 have
  // none (rcaAnomalyRole infers it).
  role?: 'symptom' | 'cause' | 'context' | 'detail' | string
  // nodes are the graph nodes a possible cause's series measures, where its ID
  // does not say; engines before v14 have none.
  nodes?: string[]
  // contributions divide a transaction's change between its steps, the
  // largest first and the remainder last.
  contributions?: RcaContribution[]
  // errors are the kinds of failure in a rising error rate's window, the one
  // that rose most first, and first_failure the first of that kind.
  errors?: RcaErrorClassShare[]
  first_failure?: RcaFirstFailure
  // success_shift says whether successful requests slowed with a latency
  // change of something that also failed.
  success_shift?: 'also_slowed' | 'failures_only' | 'insufficient' | 'successes_slowed' | string
  // shape says which part of the results a p95 change moved; the changes are
  // relative (0.5 is half as long again), absent with too few results.
  shape?: { kind: 'whole' | 'tail' | 'bimodal' | 'undetermined' | string; p50_change?: number; p95_change?: number; p99_change?: number; samples: number }
  // targets are the breached limits of what the series measures, failures
  // first.
  targets?: RcaTarget[]
}

// One limit the run was judged by, and how it did. node and series are absent
// when nothing the analysis read matches it.
export interface RcaTarget {
  id: string
  source: 'transaction_sla' | 'transaction_rule' | 'metric_sla' | 'monitor_rule' | string
  name: string
  node?: string
  series?: string
  metric: string
  statistic?: string
  comparator: string
  threshold: number
  observed?: number
  unit?: string
  status: 'fail' | 'warning' | string
  severity?: string
  // ambiguous: the target is of one group, the series of every group.
  ambiguous?: boolean
  // threshold_ms is the time a transaction_sla allows each sample (threshold is
  // the share that must keep it); the sources say who set each.
  threshold_ms?: number
  threshold_source?: 'authored' | 'builtin' | string
  required_met_pct_source?: 'authored' | 'builtin' | string
  // transitions_only: only steps that led to one new screen were judged.
  transitions_only?: boolean
  // device_label is the mobile device a device SLA judged.
  device_label?: string
  // devices missed a transaction_sla most; missed_elsewhere counts the misses
  // of any other, or of no known device.
  devices?: { label: string; judged: number; missed: number }[]
  missed_elsewhere?: number
}

// A breached target no change explains.
export interface RcaStateSymptom {
  target: RcaTarget
  state: 'no_onset' | 'load_dependent' | 'not_judged' | string
}

// How near its limit one series stayed at one load.
export interface RcaStateEvidence {
  id: string
  series: string
  kind: string
  level: string
  start: string
  end: string
  bound: number
  bound_source: 'declared' | 'operator' | 'measured' | string
  bound_series?: string
  polarity: string
  unit?: string
  median: number
  utilization: number
  headroom: number
  saturated_share: number
  buckets: number
  state: 'saturated' | 'near' | 'headroom' | string
  throughout?: boolean
  evidence: RcaEvidenceRef[]
}

// One kind of failure (the engine's error taxonomy) in an anomaly's window.
export interface RcaErrorClassShare {
  class: string
  failures: number
  share_pct: number
  delta_pts: number
  status_code?: number
}

export interface RcaFirstFailure {
  at: string
  class: string
  status_code?: number
  signature?: string
  action?: string
  event_id?: string
}

// One step's part of a transaction's change. Shares are not normalized:
// parallel steps can pass 100% together. The remainder has no node.
export interface RcaContribution {
  action: string
  node?: string
  delta_ms?: number
  delta_errors?: number
  share_pct: number
  basis: 'earlier_intervals' | 'baseline_run' | string
}

// The time added to a transaction, divided once by phase and once by call.
// The phases add up to change_ms, and so do the components and residual_ms.
export interface RcaAttribution {
  symptom: string
  transaction: string
  basis: 'mean' | 'tail_band_mean' | string
  against: 'earlier_intervals' | 'baseline_run' | string
  reference_ms: number
  change_ms: number
  error_ms: number
  phases: { phase: string; delta_ms: number; share_pct: number; onset?: string }[]
  components: {
    action: string
    dependency?: string
    node?: string
    delta_ms: number
    share_pct: number
    calls: number
    reference_calls: number
    // What the change in how often it was called added, and in how long each took.
    count_ms: number
    time_ms: number
  }[]
  residual_ms: number
  instances: number
  reference_instances: number
}

export interface RcaChainStep {
  from: string
  to: string
  relation: 'precedes' | 'precedes_by_lag' | 'unordered' | 'load_coincident' | 'same_requests' | 'leads_to' | string
  // What else the two show of their order, when their onsets do not say.
  temporal?: RcaTemporal
}

export interface RcaTemporal {
  // lag when the symptom's changes follow the cause's through the run.
  order_basis: 'lag' | 'unknown' | string
  // How far they follow; negative when they lead.
  lag?: { seconds: number; low_seconds: number; high_seconds: number; correlation: number; pairs: number }
  // Rank correlation of the two changes' sizes while both lasted.
  dose?: number
  co_recovered?: boolean
}

export type RcaImpactSeverity = 'critical' | 'major' | 'minor' | 'info'

// RcaImpactNames is how many there are and the first of them.
export interface RcaImpactNames {
  count: number
  names?: string[]
}

// RcaImpact is what a hypothesis's symptoms amounted to, whatever its
// confidence. change_pct is absent from zero and for a rate in percent; reach
// is absent when it was not judged.
export interface RcaImpact {
  severity: RcaImpactSeverity | string
  severity_capped?: boolean
  symptom: string
  scope?: string
  unit?: string
  before?: number | null
  after?: number | null
  change?: number | null
  change_pct?: number | null
  sla?: { id: string; name: string; metric: string; comparator: string; threshold: number; observed?: number | null; unit?: string; status: string; ambiguous?: boolean; overshoot?: number | null; overshoot_pct?: number | null } | null
  start?: string | null
  end?: string | null
  ongoing?: boolean
  // A larger change of the same series, none of the symptoms, began at end.
  superseded?: boolean
  reach?: { of: 'transactions' | 'actions' | string; share_pct?: number | null; affected: RcaImpactNames; unaffected: RcaImpactNames; unjudged: RcaImpactNames; otherwise: RcaImpactNames } | null
  devices?: RcaImpactNames | null
}

export interface RcaHypothesis {
  id: string
  signature: string
  // cause_key names the same cause in every run of the scenario, and cause_locus
  // where it is; absent in older analyses.
  cause_key?: string
  cause_locus?: string
  // Anomalies, and the targets of state symptoms, it explains.
  symptoms: string[]
  // The state evidence it rests on.
  states?: string[]
  rank: number
  score: number
  confidence: RcaConfidence
  confidence_reasons: string[]
  // The one of symptoms the confidence and its reasons are for; absent in older
  // analyses.
  confidence_symptom?: string
  // All of its evidence was measured on the symptom's own requests: it says where
  // the change is and not what caused it there.
  locates_only?: boolean
  // How likely a leading cause that scored like this is right, by the
  // assessment's confidence_model; absent without one and on all but the first.
  probability?: number
  // Set when the run's validity, not the evidence, limits the confidence;
  // window is the part of the symptom's time it comes from, absent when it
  // holds for the whole run.
  confidence_cap?: { reason: string; window?: { start: string; end: string } }
  // impact is the size, the reach and the SLA consequence of what it explains.
  // The server words it (ReportRootCauseHypothesis.impact), for older analyses
  // too.
  impact?: RcaImpact | null
  // secondary_to is the hypothesis this one follows from; possible_upstream are
  // others that may come before it. variants were taken into this one.
  secondary_to?: string
  possible_upstream?: string[]
  variants?: { id: string; symptoms: string[]; confidence: RcaConfidence; score: number }[]
  chain: RcaChainStep[]
  supporting: RcaEvidenceRef[]
  contradicting: RcaEvidenceRef[]
  competing: string[]
  falsification: string
  // falsification_result is what became of that check; absent in older
  // analyses. The server words it (ReportRootCauseHypothesis.disproof).
  falsification_result?: { status: RcaDisproofStatus; reason: string; kinds?: string[]; references?: string[] } | null
  limitations: string[]
  nodes: string[]
  // path is how the graph leads from a symptom to its evidence, as node IDs;
  // absent when nothing connects them, and in older analyses.
  path?: string[]
  // explains_pct is how much of the time added to explains_symptom was spent in
  // calls to explains_where, in explains_phases or at any time. It says where
  // the time went, not why, and can pass 100; absent when that is not known.
  explains_pct?: number
  explains_basis?: 'mean' | 'tail_band_mean' | string
  explains_symptom?: string
  explains_where?: string[]
  explains_phases?: string[]
  // mapping_opportunity_ids name the undecided mappings whose approval would
  // connect this hypothesis or raise its confidence.
  mapping_opportunity_ids?: string[]
}

// RcaMappingImpact is one hypothesis's confidence before and after a mapping
// is approved; before is absent when only the approval supports it, after
// when it no longer would be.
export interface RcaMappingImpact {
  hypothesis_id: string
  signature: string
  before?: RcaConfidence
  after?: RcaConfidence
  connects?: boolean
}

interface RcaMappingOffer {
  id: string
  dependency: string
  target: string
  label: string
  type?: string
  provider?: string
  entity_id?: string
  node_id?: string
  ambiguous?: boolean
  // gain is the most levels of confidence approval adds to a hypothesis.
  gain: number
}

export interface RcaMappingOpportunity extends RcaMappingOffer {
  impact?: RcaMappingImpact[]
}

export interface RcaMappingCandidateRun {
  test_id: string
  test_name?: string
  analysis_id: string
  completed_at?: string
  baseline_test_id?: string
  browser_symptoms?: boolean
  enrich?: boolean
  gain: number
  impact?: RcaMappingImpact[]
  // For an outdated run, the dependencies decided about since it was analyzed.
  dependencies?: string[]
}

export interface RcaMappingCandidate extends RcaMappingOffer {
  // other_ids are what other runs' reports call it, where they wrote the
  // dependency otherwise.
  other_ids?: string[]
  run_count: number
  runs: RcaMappingCandidateRun[]
}

export interface RcaMappingCandidates {
  candidates: RcaMappingCandidate[]
  // outdated are the recent runs analyzed before a decision about one of their
  // dependencies.
  outdated?: RcaMappingCandidateRun[]
  analyses_read: number
  // analyses_unjudged counts analyses with undecided mappings that do not say
  // what approving them would do.
  analyses_unjudged?: number
  truncated?: boolean
}

export interface RcaMappingDefinition {
  dependency: string
  provider?: string
  entity_id?: string
  entity_name?: string
  node_id?: string
  decision: 'approved' | 'rejected'
}

// RcaDecision is a project's decision, as the controller stores its revisions.
export interface RcaDecision<Definition> {
  id: string
  name: string
  revision: number
  created_at: string
  // deleted marks the last revision of a decision that was deleted.
  deleted?: boolean
  definition: Definition
}

export type RcaMappingDecision = RcaDecision<RcaMappingDefinition>

// RcaMetricKindDefinition says what one source's metric measures (Go
// rcaMetricKindDefinition). kind is one of RCA_METRIC_KINDS; without a polarity
// the kind's own applies; bound is the value the metric cannot pass.
export interface RcaMetricKindDefinition {
  source_id: string
  metric: string
  kind: string
  polarity?: 'higher_is_worse' | 'lower_is_worse' | 'neutral'
  bound?: number
  unit?: string
}

export type RcaMetricKindDecision = RcaDecision<RcaMetricKindDefinition>

export type RcaVerdict = 'supported' | 'contradicted' | 'missing_evidence'

export interface RcaSignatureVerdict {
  signature: string
  verdict: RcaVerdict | string
  reasons?: string[]
  missing?: string[]
  supporting?: string[]
  contradicting?: string[]
  score?: number
  // contradiction says whether what contradicts the cause has to do with the
  // symptom ('connected') or not ('weak'); analyses before engine v17 have none.
  contradiction?: 'connected' | 'weak' | string
  hypothesis_id?: string
}

// Every signature's verdict for one symptom; older analyses have none.
export interface RcaSymptomVerdicts {
  symptom: string
  series: string
  not_applicable?: string[]
  signatures: RcaSignatureVerdict[]
}

export interface RcaCoverage {
  evidence: string
  status: 'complete' | 'partial' | 'missing' | 'not_used'
  detail?: string
  // sources name the monitor sources behind the monitor_sources row,
  // incomplete ones first.
  sources?: RcaCoverageSource[]
}

// RcaCoverageSource is one monitor source's outcome for the run: id is the
// project's monitor source, reason why its coverage is incomplete.
export interface RcaCoverageSource {
  id: string
  pack?: string
  state?: string
  reason?: string
  required?: boolean
}

// RcaCoverageGuidance is a cause no symptom could be judged for because
// nothing measured its evidence, and what would measure it. text states each
// as the engine words it.
export interface RcaCoverageGuidance {
  signature: string
  missing_kinds: string[]
  text?: string
  suggestions: RcaCoverageSuggestion[]
}

export interface RcaCoverageSuggestion {
  action: 'check_source' | 'add_metric' | 'add_pack' | 'connect_source' | 'custom_metric' | 'run_evidence'
  kind: string
  pack?: string
  preset?: string
  metric?: string
  source_id?: string
  label?: string
  text: string
}

export interface RcaLimitation {
  code: string
  detail?: string
}

export interface RcaValidityWindow {
  start: string
  end: string
  verdict: RcaValidityVerdict
  findings?: { rule: string; generator?: string; host?: string; devices?: string[]; value: number; threshold: number }[]
}

export interface RcaValidity {
  rules_version: string
  verdict: RcaValidityVerdict
  reasons: string[]
  windows: RcaValidityWindow[]
  limitations: string[]
}

export interface RcaLoadLevel {
  start: string
  end: string
  vusers?: number
  rate?: number
}

export interface RcaDetection {
  status: 'complete' | 'partial' | 'skipped' | 'unavailable'
  params_version: string
  // params.level_settle_ns is how much of each level's start was skipped.
  params?: { level_settle_ns?: number }
  series_evaluated: number
  series_excluded: number
  levels: RcaLoadLevel[]
  // buckets and end are of spikes since detect.v7.
  spikes: { series: string; at: string; value: number; z: number; scope: string; level: string; buckets?: number; end?: string }[]
  // tests count, for symptoms and for causes, the series tested for changes
  // that chance explains, those that could not be, and the changes set aside.
  tests?: { family: 'symptom' | 'cause' | string; tested: number; untested: number; skipped?: number; rejected: number; level: number }[]
  // judged_series_seconds is how long symptoms and causes were judged, for
  // evaluating detection; null once the assessment was cut to a size, absent
  // before engine v14.
  judged_series_seconds?: { kind: string; role: string; scope: string; series: number; seconds: number; from: string; slice_s: number; slices: number[] }[] | null
}

export interface RcaGraphNode {
  id: string
  kind: string
  label: string
  provider?: string
  type?: string
}

export interface RcaGraphEdge {
  id: string
  kind: string
  from: string
  to: string
  confidence: 'explicit' | 'provider' | 'inferred'
  provenance: string
  used: boolean
  ambiguous?: boolean
}

export interface RcaGraph {
  schema: string
  nodes: RcaGraphNode[]
  edges: RcaGraphEdge[]
  cycles: string[][]
}

export interface RcaBudgetUse {
  limit: string
  allowed: number
  offered: number
}

export interface RcaLittlesLaw {
  queue: string
  start?: string
  end?: string
  eligible: boolean
  reason?: string
  depth?: number
  arrival_rate_per_s?: number
  residence_s?: number
  predicted_depth?: number
  ratio?: number
}

export interface RcaCapacity {
  series: string
  load_unit: string
  levels: { load: number; p95_ms: number }[]
  // knee is the last good load; engines before v13 have only it.
  knee?: number
  last_good_load?: number
  first_degraded_load?: number
  slope_before: number
  slope_after: number
  quality?: 'adequate' | 'strong' | string
  reason?: string
}

// RcaLoadResponse is how one series answered the load as it grew.
export interface RcaLoadResponse {
  series: string
  role: string
  kind: string
  unit?: string
  class: 'flat' | 'expected_with_load' | 'bends' | 'reaches_bound' | string
  load_unit: string
  levels: { load: number; value: number; samples?: number; scale?: number }[]
  last_good_load?: number
  first_degraded_load?: number
  slope_before: number
  slope_after: number
  quality?: 'adequate' | 'strong' | string
  reason?: string
  bound_at_load?: number
  // state is the state evidence that says it was at its limit there.
  state?: string
}

// How a score becomes a probability, and what each confidence word needs and
// was measured to be worth on held-out trials. A tier without precision had too
// few to measure.
export interface RcaConfidenceModel {
  version: string
  corpus_digest: string
  scoring_fingerprint: string
  calibration_trials: number
  held_out_trials: number
  intercept: number
  slope: number
  tiers: {
    word: RcaConfidence
    minimum_probability: number
    precision?: { successes: number; total: number; value: number; low: number; high: number }
  }[]
}

export interface RcaAssessment {
  schema_version: string
  analysis_id: string
  revision: number
  inputs: RcaInputDigests
  // The response's titles, kept here by normalizeRcaResponse.
  series_titles?: Record<string, string>
  acceptance: { status: string; details: string[] }
  validity: RcaValidity
  anomalies: RcaAnomaly[]
  state_symptoms?: RcaStateSymptom[]
  // How near their limits the run's resources stayed, those a hypothesis
  // rests on first; older analyses have none.
  state_evidence?: RcaStateEvidence[]
  // attributions divide the time added to the transactions whose p95 rose;
  // engines before v13 have none.
  attributions?: RcaAttribution[]
  hypotheses: RcaHypothesis[]
  // faults group the hypotheses by what each follows from, and
  // unexplained_symptoms are what none explains; engines before v13 have none.
  faults?: { root: string; members: string[]; symptoms: string[] }[]
  unexplained_symptoms?: string[]
  // hypotheses_cut is how many of the lowest ranked were left out to fit a size.
  hypotheses_cut?: number
  outcome: RcaOutcome
  // What the probabilities come from; absent when confidence comes from rules
  // alone.
  confidence_model?: RcaConfidenceModel
  coverage: RcaCoverage[]
  verdicts?: RcaSymptomVerdicts[]
  // coverage_guidance is what to connect for the causes that could not be
  // judged, the most relevant first; older analyses have none.
  coverage_guidance?: RcaCoverageGuidance[]
  limitations: RcaLimitation[]
  detection?: RcaDetection
  graph?: RcaGraph
  mapping_opportunities?: RcaMappingOpportunity[]
  capacity?: RcaCapacity[]
  // What ran out or bends as the load grew first; engines before v13 have none.
  load_response?: RcaLoadResponse[]
  // How an automatic analysis chose its baseline (baseline_selection.v1).
  baseline_selection?: RcaBaselineSelection
  // What differs in how the run and its baseline were set up, the likeliest
  // cause first.
  changes?: RcaRunChange[]
  littles_law?: RcaLittlesLaw[]
  // Browser document cohorts against the baseline run (browser_baseline.v1).
  browser_baseline?: RcaBrowserBaseline
  // Browser baseline admission receipt (browser_selection.v1), present even
  // when no baseline comparison ran.
  browser_selection?: RcaBrowserBaselineSelection
}

export interface RcaBaselineSelection {
  version: string
  status: 'selected' | 'no_qualified_baseline' | 'scenario_unrecorded' | 'selection_unavailable' | string
  inventory_count: number
  inventory_incomplete?: boolean
  inspected: number
  selected_test_id?: string
  selected_digest?: string
  acceptance?: string
  // rolling is the runs whose own differences a change is judged by.
  rolling?: { test_id: string; digest: string }[]
  reasons?: string[]
  rejected?: RcaBrowserCandidateRejection[]
  // unread are the runs that could not be read and may have been chosen instead, the
  // newest first; gone says that one will not be read later either. rolling_unread is
  // how many may belong to rolling.
  unread?: { test_id: string; acceptance?: string; gone?: boolean }[]
  rolling_unread?: number
}

// RcaRunChange names a setting, never its values. 'unrecorded' in before or
// after says a run did not record it.
export interface RcaRunChange {
  kind: string
  scope: string
  subject?: string
  before?: string
  after?: string
  uncertain?: boolean
  // unlisted says that not all the apps of both runs may be listed, so one only one of
  // them lists may have been in both.
  unlisted?: boolean
  // context says it cannot be behind a difference, and is listed only.
  context?: boolean
  evidence: RcaEvidenceRef[]
}

export interface RcaBrowserCandidateRejection {
  test_id: string
  digest?: string
  reasons: string[]
}

export interface RcaBrowserBaselineSelection {
  version: string
  policy?: string
  status: string
  inventory_count: number
  selected_test_id?: string
  selected_digest?: string
  reasons: string[]
  rejected: RcaBrowserCandidateRejection[]
}

export interface RcaBrowserBaselineResult {
  id: string
  series: string
  metric: string
  unit: string
  level: string
  // Tells apart two steady levels at one load.
  level_start?: string
  state: 'anomaly' | 'within_range' | 'unscored' | string
  reason?: string
  detail?: string
  direction?: 'increase' | 'decrease' | string
  current: number
  current_buckets: number
  current_samples: number
  baseline_mean?: number
  baseline_stddev?: number
  baseline_buckets: number
  baseline_samples: number
  expected_low?: number
  expected_high?: number
  z?: number
  effect?: number
  effect_floor?: number
  caveats?: string[]
  baseline: { test_id?: string; qualification?: string }
  evidence: { id?: string; kind: string; locator: string }[]
}

export interface RcaBrowserBaseline {
  version: string
  status: string
  params: { min_baseline_buckets: number; sigma: number; timing_floor_ms: number; timing_floor_fraction: number; cls_floor: number; level_tolerance: number; max_results: number }
  // The run's pinned browser policy (id@revision), when its floors and
  // baseline mode applied.
  policy?: string
  baseline: { test_id?: string; qualification?: string; reasons?: string[] }
  results: RcaBrowserBaselineResult[]
  excluded?: Record<string, number>
  limitations: RcaLimitation[]
}

// RcaAnalysisRequest is what an analysis is asked with. browser_symptoms reads
// the pages' LCP and INP as latency symptoms when nothing else can be judged.
export interface RcaAnalysisRequest {
  enrich?: boolean
  baseline_test_id?: string
  browser_symptoms?: boolean
}

export interface RcaAnalysisResponse {
  analysis_id?: string
  revision?: number
  state: RcaAnalysisState
  created_at?: string
  completed_at?: string
  inputs?: RcaInputDigests
  assessment?: RcaAssessment
  // series_titles name the assessment's series for people, by ID; the page
  // reads them from the assessment (normalizeRcaResponse).
  series_titles?: Record<string, string>
  // view is the completed assessment as every report presents it, made for the
  // response; the page takes the narrative's words from it.
  view?: ReportRootCause
  // request is what the analysis was asked, for asking it again.
  request?: RcaAnalysisRequest
  // baseline_automatic says the baseline in request was chosen from earlier
  // runs, so asking again leaves it out.
  baseline_automatic?: boolean
  error?: string
  // presented says whether the project presents v2 in Summary and
  // Diagnostics.
  presented: boolean
  // analysis_enabled says whether the project computes new analyses; saved
  // ones stay readable when it does not.
  analysis_enabled?: boolean
  // auto_analyze says whether the project analyzes every archived run.
  auto_analyze?: boolean
  // origin is requested (asked for) or automatic (queued when the run's
  // archive was finalized).
  origin?: RcaOrigin
  // archive_changed says the run's archive changed after the analysis read
  // it; evidence archived since is not in the analysis.
  archive_changed?: boolean
  // device_excerpts are what mobile devices logged around the onsets (editors
  // only), and device_media the video and screenshots of that time, whose
  // files expire before the analysis.
  device_excerpts?: RcaDeviceExcerpt[]
  device_media?: RcaDeviceMedia[]
  device_media_expired?: boolean
  device_media_expires_at?: string
  device_evidence_restricted?: boolean
  // Connections whose saved link template no longer works, so they give no links.
  link_problems?: { provider: string; connection_id: string; setting: 'ui_url' | 'trace_template' | 'window_template' | 'entity_template'; reason: string }[]
}

// RcaDeviceMoment is a device session and the anomaly it is shown for.
export interface RcaDeviceMoment {
  device: string
  group?: string
  vuser_id: number
  session_key: string
  recording: string
  anomaly_id: string
}

export interface RcaDeviceExcerpt extends RcaDeviceMoment {
  log: string
  from: string
  to: string
  clock_error_ms: number
  lines: Array<{ line: number; at?: string; level?: string; text: string; app?: boolean; crash?: boolean; marker?: boolean }>
  omitted_lines?: number
  // incomplete says that the log does not hold every line of this time.
  incomplete?: boolean
  digest: string
}

export interface RcaDeviceMedia extends RcaDeviceMoment {
  kind: string
  artifact: string
  at: string
  offset_ms?: number
  step?: number
  action?: string
  approximate?: boolean
  offset_error_ms?: number
}

// RcaCritique is a review of an analysis that passed the narration check,
// stored apart from it.
export interface RcaCritique {
  id: string
  analysis_id: string
  revision: number
  created_at: string
  created_by?: string
  author_kind: 'agent' | 'analyst'
  model?: string
  narrative: string
  // check is the check it passed (Go RCANarrationCheck). With
  // check_version 1 the older version decided and advisories are what version 2
  // rejects in it, none when it passes both; without one only the older read it.
  check?: { check_version?: number; advisories?: Array<{ kind: string; text: string; offset: number; detail: string }> }
}

// RcaNarrative tells an assessment in order (Go RCANarrative). Every surface
// shows these words and adds none of its own.
export interface RcaNarrative {
  version: string
  template: 'supported' | 'no_supported_hypothesis' | 'no_symptom' | 'insufficient_evidence'
  headline: string
  claims: RcaNarrativeClaim[]
}

export interface RcaNarrativeClaim {
  kind: 'what' | 'when' | 'magnitude' | 'affected' | 'certainty' | 'ruled_out' | 'next_check' | 'missing'
  text: string
  // references are IDs of the assessment the claim rests on; only a missing
  // claim may have none.
  references?: string[]
  values?: RcaNarrativeValue[]
  hypothesis_id?: string
}

// RcaNarrativeValue is one number or moment a claim states. text is how the
// claim writes a moment (at), in UTC, for the page to write in its own zone.
export interface RcaNarrativeValue {
  reference: string
  field: string
  value?: number
  unit?: string
  at?: string
  text?: string
}

// ReportRootCause is the generated root cause as every report format
// presents it (Go ReportRootCause): from v2 where the project presents it,
// else from the run summary (v1), which has observations and no hypothesis.
// Analyst findings are never part of it.
// ReportRootCauseCause is what became of one cause over all the run's symptoms
// (Go ReportRootCauseCause).
export interface ReportRootCauseCause {
  signature: string
  title: string
  status: 'supported' | 'ruled_out' | 'not_supported' | 'not_measured'
  reason: string
  // symptom_count symptoms gave the status, of those the cause could explain.
  symptom_count: number
  applicable_symptom_count: number
  references?: string[]
  // measure_with says what would measure a cause that was not.
  measure_with?: string[]
}

// ReportObservation is something the run showed that is neither a cause nor
// ranked among them (Go ReportObservation).
export interface ReportObservation {
  category: string
  severity: 'critical' | 'warning' | string
  title: string
  text: string
  evidence?: string[]
}

export interface ReportRootCause {
  source: 'v1' | 'v2'
  schema_version: string
  analysis_id?: string
  revision?: number
  completed_at?: string
  engine?: string
  outcome: string
  // summary is the run summary's (v1) or v2's narrative headline.
  summary: string
  // decision is what a v2 analysis leaves to be decided about the release.
  decision?: string
  // attention_hypothesis_id leads the hypotheses whose cause the project does not
  // accept, given only when it accepts the leading one's.
  attention_hypothesis_id?: string
  // narrative tells a v2 assessment claim by claim.
  narrative?: RcaNarrative
  confidence?: string
  validity?: string
  validity_reasons?: string[]
  acceptance?: string
  // confidence_model says how often each confidence word was right on labelled
  // trials; absent while that is not measured.
  confidence_model?: string[]
  // change_tests say how many series were tested for changes chance explains,
  // and how many changes were set aside for it.
  change_tests?: string[]
  hypotheses: ReportRootCauseHypothesis[]
  // faults say which hypotheses follow from which, when any does; unexplained
  // are the symptoms no hypothesis explains.
  faults?: string[]
  unexplained?: string[]
  // observations are what else the run showed; none is a cause.
  observations?: ReportObservation[]
  coverage?: RcaCoverage[]
  // coverage_guidance is what to connect for the causes that could not be
  // judged.
  coverage_guidance?: { title: string; text: string; suggestions: string[] }[]
  // causes_summary counts what became of every known cause, or says why the
  // analysis does not tell; causes lists those that could explain a symptom.
  causes_summary?: string
  causes?: ReportRootCauseCause[]
  // load_response says what ran out or bends as the load grew, and where.
  load_response?: string[]
  // baseline_selection says which run was chosen as the baseline, or why none was.
  baseline_selection?: string
  // changes say what differs in how the run and its baseline were set up.
  changes?: string[]
  // changes_with_build are changes with the commit a changed build came from.
  // Only the page may show a commit; reports use changes.
  changes_with_build?: string[]
  // considered is what each cause that could explain a symptom came to, one
  // entry per symptom.
  considered?: { symptom: string; not_applicable?: number; causes: { title: string; verdict: string; status: ReportRootCauseCause['status']; reasons?: string[] }[] }[]
  // targets are the limits the run breached, failures first, each with the
  // changes that breached it or that there was none.
  targets?: { target: string; status: string; findings: string[] }[]
  // contributions say which steps account for each transaction's change.
  contributions?: { change: string; steps: string[]; hypotheses?: number[] }[]
  // attributions say which phases and calls the added time was spent in.
  attributions?: { change: string; lines: string[]; hypotheses?: number[] }[]
  // errors say what failed behind each change.
  errors?: { change: string; details: string[]; hypotheses?: number[] }[]
  limitations?: string[]
  next_actions?: string[]
  notes?: string[]
  // v2's comparison of the run's browser document cohorts with the baseline
  // run's (browser_baseline.v1), when the run had document series.
  browser_baseline?: ReportBrowserBaseline
  // v2's browser baseline admission receipt (browser_selection.v1).
  browser_selection?: ReportBrowserSelection
}

export interface ReportBrowserSelection {
  version: string
  policy?: string
  status: string
  inventory_count: number
  selected_test_id?: string
  selected_digest?: string
  receipt_digest?: string
  reasons?: string[]
  rejected?: RcaBrowserCandidateRejection[]
  summary: string
}

// ReportBrowserBaseline presents the assessment's browser baseline (Go
// ReportBrowserBaseline): cohorts scored, anomalies and the ones that moved.
export interface ReportBrowserBaseline {
  version: string
  status: string
  baseline?: string
  compared: number
  anomalies: number
  unscored: number
  // summary is the one-line account every report format prints.
  summary: string
  findings?: string[]
  limitations?: string[]
  // qualification: the baseline run's qualification when not fully
  // qualified, the browser policy, excluded buckets and unscored reasons.
  qualification?: string[]
}

// RcaDisproofStatus says whether what would disprove a hypothesis was not
// observed (holds), was (fails) or could not be told.
export type RcaDisproofStatus = 'holds' | 'fails' | 'not_checked'

// ReportNextStep is one thing to do about a hypothesis, all of it in text. A
// link opens url; only an analysis's own response has links.
export interface ReportNextStep {
  kind: 'check' | 'link' | 'fix'
  text: string
  provider?: string
  connection_id?: string
  url?: string
}

// ReportAcceptedCause says that the project accepts a cause until expires_at (Go
// ReportAcceptedCause); text says until when, by whom and why.
export interface ReportAcceptedCause {
  reason: string
  accepted_by: string
  expires_at: string
  text: string
}

export interface ReportRootCauseHypothesis {
  id?: string
  cause_key?: string
  accepted?: ReportAcceptedCause
  rank: number
  title: string
  confidence?: string
  // probability is how likely a leading cause that scored like this one is right;
  // probability_text says it. Absent without a confidence model, and on all but
  // the first.
  probability?: number
  probability_text?: string
  // severity is how much what a v2 hypothesis explains cost the run (an
  // RcaImpactSeverity); impact says why and how large,
  // how wide and past which limit it was.
  severity?: string
  impact?: string[]
  detail?: string
  explains?: string[]
  // relation says what it follows from, or may, and what was taken into it;
  // added_time how much of the added time was spent where the cause is.
  relation?: string[]
  added_time?: string
  reasons?: string[]
  // path names the nodes between the symptom and its evidence, in order.
  path?: string[]
  chain?: string[]
  contradicting?: string[]
  competing?: string[]
  falsification?: string
  // disproof says what became of the falsification check, to follow "Disproof
  // check:"; absent for analyses from before the engine made it.
  disproof_status?: RcaDisproofStatus
  disproof?: string
  // next_steps are checks, then links, then likely fixes; owner is who can
  // usually do them.
  next_steps?: ReportNextStep[]
  owner?: string
  limitations?: string[]
  evidence?: string[]
  // onset is when onset_symptom, the symptom the confidence is for, first began;
  // window_end when the last of all its symptoms and causes ended.
  onset?: string
  onset_uncertainty_ms?: number
  onset_symptom?: string
  window_end?: string
  // episodes is how often onset_symptom came, absent for once; recovery says
  // whether it had recovered in the end, and ended_at when that was.
  episodes?: number
  recovery?: string
  ended_at?: string
  // duration_note says how long it was seen changed, where it is not known whether it
  // lasted in between: onset to ended_at is then no duration, and episodes the fewest
  // there were.
  duration_note?: string
  // It is where the symptom's own requests changed; what caused it is not known.
  place_only?: boolean
  // Nothing began at onset: it already differed from the baseline run when its
  // load level was first judged.
  changed_throughout?: boolean
  // Which of reasons is the doubt about the run that caps the confidence, and its
  // moments with how the reason writes each.
  confidence_limit?: { reason: number; times?: RcaNarrativeClaim['values'] }
}

// ArchivePhaseEvent is one archived load-phase transition
// (apexload.phase_event.v1).
export interface ArchivePhaseEvent {
  schema?: string
  kind: string
  level?: number
  target?: string
  at: string
}

export interface ExemplarLink {
  provider: string
  connection_id: string
  url: string
}

export interface LinkedExemplar {
  population: string
  group?: string
  name: string
  interval_start: string
  interval_end: string
  reason: string
  trace_id: string
  span_id?: string
  duration_ms: number
  success: boolean
  status_code?: number
  error_class?: string
  timestamp: string
  links: ExemplarLink[]
}

/**
 * The most trace ids one POST /tests/{id}/live/trace-links request may name:
 * the server's maxLiveTraceLinkIDs (pkg/api/live_trace_links.go), which
 * TestLiveTraceLinksClientCapMatchesServer pins to this value.
 */
export const LIVE_TRACE_LINKS_MAX_IDS = 600

/** Request for POST /tests/{id}/live/trace-links (Go LiveTraceLinksRequest). */
export interface LiveTraceLinksRequest {
  /** 1 to LIVE_TRACE_LINKS_MAX_IDS (600) W3C trace ids (32 lowercase hex). */
  trace_ids: string[]
  /** RFC 3339 window the links open, from before to. */
  from: string
  to: string
}

/** Go LiveTraceLinksResponse: configured is false when the run has no trace provider with a trace link. */
export interface LiveTraceLinksResponse {
  traces: Array<{ trace_id: string; links: ExemplarLink[] }>
  configured: boolean
  links_unavailable?: boolean
}

export interface ExemplarPage {
  exemplars: LinkedExemplar[]
  total: number
  capture_truncated?: boolean
  links_unavailable?: boolean
  /** The order applied: duration_desc (errors first, then slowest, across the run) or time. */
  sort?: 'duration_desc' | 'time' | string
}

// ReportRootCauseSummary is a run's root cause in brief (Go
// ReportRootCauseSummary), carried by every archive report response, single
// or batch: whether the project presents root cause, the state of the run's
// newest analysis and the verdict of its newest completed one.
export interface ReportRootCauseSummary {
  // not_enabled, none, or the newest analysis's state.
  state: 'not_enabled' | RcaAnalysisState
  presented: boolean
  analysis_enabled: boolean
  auto_analyze?: boolean
  // The verdict fields describe the newest completed analysis.
  analysis_id?: string
  revision?: number
  origin?: RcaOrigin
  outcome?: RcaOutcome
  validity?: RcaValidityVerdict
  // headline is the completed analysis's narrative headline.
  headline?: string
  top_hypothesis?: ReportRootCauseHypothesis
  // The best ranked hypothesis whose cause is not accepted, given only when the
  // top one's is.
  attention_hypothesis?: ReportRootCauseHypothesis
  hypothesis_count: number
  anomaly_count: number
  // How many targets the run failed without a change that says when.
  unexplained_target_count?: number
  completed_at?: string
  archive_changed?: boolean
  // latest is the newest analysis when it is not the completed one.
  latest?: { analysis_id: string; revision: number; state: RcaAnalysisState; origin?: RcaOrigin; created_at: string }
}

// RcaWindowLink opens a time window of the run in one of its providers.
export interface RcaWindowLink {
  provider: string
  connection_id: string
  url: string
}

export interface RcaWindowLinks {
  links: RcaWindowLink[]
  links_unavailable?: boolean
}

// RcaHypothesisCharts are the charts of an analysis's leading hypotheses (Go
// RCAHypothesisCharts).
export type RcaChartRole = 'symptom' | 'cause' | 'contradicting' | 'load'

export interface RcaChartSeries {
  role: RcaChartRole
  series?: string
  title: string
  role_title: string
  unit?: string
  // Set when it was judged and stayed as it was.
  flat?: boolean
  // One value per step; null is a gap.
  values: Array<number | null>
  onset?: string
  onset_uncertainty_ms?: number
  // As a hypothesis's changed_throughout.
  changed_throughout?: boolean
  // As a hypothesis's.
  duration_note?: string
  // Each value is the highest or lowest of its step, where a median would hide
  // the change.
  extreme?: 'highest' | 'lowest'
}

export interface RcaHypothesisChart {
  hypothesis_id: string
  start: string
  step_ms: number
  series: RcaChartSeries[]
  // When the load changed.
  load_steps?: string[]
  // Drawn from the points an older analysis kept as evidence.
  sampled?: boolean
}

export interface RcaHypothesisCharts {
  analysis_id: string
  charts: RcaHypothesisChart[]
}

// What became of a cause since the run before; unknown where either run could
// not have found it.
export type RcaCauseStatus = 'new' | 'recurring' | 'resolved' | 'unknown'

export interface RcaHistoryRunRef {
  test_id: string
  test_name?: string
  analysis_id: string
  started_at: string
}

export interface RcaHistoryFinding {
  cause_key: string
  hypothesis_id: string
  rank: number
  signature: string
  title: string
  place?: string
  confidence: RcaConfidence
  severity?: string
  accepted?: ReportAcceptedCause
  status: RcaCauseStatus
  status_text: string
}

export interface RcaHistoryRun extends RcaHistoryRunRef {
  revision: number
  completed_at: string
  engine: string
  outcome: string
  validity: string
  acceptance: string
  summary: string
  // The newest earlier run that offered a comparable load.
  previous?: RcaHistoryRunRef
  comparison: string
  engine_changed?: boolean
  found: RcaHistoryFinding[]
  // What previous had and this run does not.
  gone: RcaHistoryFinding[]
}

export interface RcaHistoryCause {
  cause_key: string
  title: string
  place?: string
  accepted?: ReportAcceptedCause
  tests: string[]
  first_found: string
  last_found: string
  text: string
}

// RcaHistory is what the analyses of a scenario's runs found (Go RCAHistory),
// the newest run first.
export interface RcaHistory {
  schema: 'apexload.rca_history.v1'
  project_id: string
  scenario_id: string
  runs: RcaHistoryRun[]
  // truncated says the scenario has older analyzed runs than these.
  truncated?: boolean
  causes: RcaHistoryCause[]
  last_good?: RcaHistoryRunRef
  last_good_text: string
  notes: string[]
}

export interface RcaDiffRevision {
  analysis_id: string
  revision: number
  completed_at?: string
  engine: string
  outcome: RcaOutcome
}

// RcaRevisionDiff is what differs between two analyses of one run (Go
// RCARevisionDiff); against is absent for the first.
export interface RcaRevisionDiff {
  schema: 'apexload.rca_revision_diff.v1'
  test_id: string
  analysis: RcaDiffRevision
  against?: RcaDiffRevision
  // revisions are the run's other completed analyses, the newest first.
  revisions?: Array<{ analysis_id: string; revision: number; completed_at?: string }>
  summary: string
  hypotheses: Array<{
    cause_key: string
    title: string
    place?: string
    change: 'added' | 'removed' | 'changed'
    rank_before?: number
    rank_after?: number
    confidence_before?: RcaConfidence
    confidence_after?: RcaConfidence
    text: string
  }>
  inputs: Array<{ input: string; text: string }>
  notes: string[]
}

// RcaVerdictKind is what an analyst says of a hypothesis; rejected without one
// says that none was right.
export type RcaVerdictKind = 'confirmed' | 'rejected' | 'actual_cause'

// RcaAnalystVerdict is what an analyst said of a hypothesis, or of an analysis as a whole
// (Go RCAVerdict). It changes nothing of the analysis.
export interface RcaAnalystVerdict {
  id: string
  analysis_id: string
  revision: number
  hypothesis_id?: string
  cause_key?: string
  signature?: string
  title?: string
  place?: string
  verdict: RcaVerdictKind
  actual_signature?: string
  actual_cause?: string
  fault_start?: string
  fault_end?: string
  note?: string
  created_at: string
  author: string
  author_kind?: string
  // When the author's next verdict took this one's place.
  superseded_at?: string
  text: string
}

export interface RcaVerdictRequest {
  hypothesis_id?: string
  verdict: RcaVerdictKind
  actual_signature?: string
  actual_cause?: string
  fault_start?: string
  fault_end?: string
  note?: string
}

// RcaAcceptedCause is a cause a project accepts until expires_at (Go
// RCAAcceptedCause); active is false once it has expired.
export interface RcaAcceptedCause extends ReportAcceptedCause {
  cause_key: string
  signature?: string
  title: string
  place?: string
  accepted_at: string
  active: boolean
}

export interface RcaAcceptCauseRequest {
  cause_key: string
  reason: string
  expires_at: string
  // An analysis that found it.
  test_id?: string
  analysis_id?: string
}

// ProjectAnalysisGates are a project's analysis gates (Go AnalysisGates).
export interface ProjectAnalysisGates {
  root_cause: { enabled: boolean; present: boolean; auto_analyze: boolean; auto_enrich: boolean }
  business_keys: { enabled: boolean }
}

// ProjectAnalysisSettings are what a project set, stamped per save.
export interface ProjectAnalysisSettings extends ProjectAnalysisGates {
  revision: number
  updated_at?: string
  updated_by?: string
}

// ProjectAnalysisSettingsResponse is GET/PUT
// /projects/{id}/analysis-settings: the project's own settings, the flags the
// deployment forces on, and the gates in effect.
export interface ProjectAnalysisSettingsResponse {
  project_id: string
  settings: ProjectAnalysisSettings
  forced_by_env: ProjectAnalysisGates
  effective: ProjectAnalysisGates
}
