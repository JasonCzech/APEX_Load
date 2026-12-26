package rca

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// AssessmentSchemaVersion is the v2 root-cause assessment contract.
const AssessmentSchemaVersion = "apexload.root_cause.v2"

// Acceptance statuses: the run's SLA verdict, kept apart from validity.
const (
	AcceptancePassed        = "passed"
	AcceptanceBreached      = "breached"
	AcceptanceNotConfigured = "not_configured"
	AcceptanceUnknown       = "unknown"
)

// Assessment outcomes.
const (
	OutcomeSupported             = "supported"
	OutcomeInsufficientEvidence  = "insufficient_evidence"
	OutcomeNoSupportedHypothesis = "no_supported_hypothesis"
)

// LimitationStageSkipped: the analysis budget ran out before a stage began.
const LimitationStageSkipped = "stage_skipped"

// LimitationAssessmentTrimmed: the stored assessment was cut to fit its size
// limit, so it may not list every change that was found.
const LimitationAssessmentTrimmed = "assessment_trimmed"

// EngineVersionBase names the engine's generation; EngineVersion appends the
// versions and a fingerprint of every value that shapes an assessment.
const EngineVersionBase = "apexload.rca.engine.v18"

// ArchiveAdapterVersion names how pkg/api reads an archive into the engine's
// inputs (rcaArchiveAdapterVersion there says what each version reads). The
// controller appends it to EngineVersion in what it stores.
const ArchiveAdapterVersion = "archive.19"

// EngineVersion identifies everything that decides an assessment from frozen
// inputs: what decides its scores, and the confidence model when there is one.
func EngineVersion() string {
	version := ScoringFingerprint()
	if digest := confidenceModelDigest(); digest != "" {
		version += "+confidence." + digest
	}
	return version
}

// ScoringFingerprint identifies everything that decides an assessment but the
// confidence model, which records the one it was fitted to: the rules' and parameters' versions, a fingerprint of every value
// the stages use (budget, detection parameters, validity rules, hypothesis,
// graph and capacity bounds, what each metric measures) and the signature set's. Changing a value
// changes it, so identical requests are not answered with an analysis
// computed under different behaviour; a change to a stage's logic bumps
// EngineVersionBase.
func ScoringFingerprint() string { return DefaultParams.ScoringFingerprint() }

// ScoringFingerprint is that of an analysis with these parameters.
func (p Params) ScoringFingerprint() string {
	body, _ := json.Marshal(struct {
		Budget     Budget
		Detect     DetectParams
		Validity   ValidityRules
		Hypotheses []any
		Phases     []any
		Capacity   []any
		Graph      []any
		Dependency []any
		Steps      []any
		Errors     []any
		Messaging  []any
		Protocols  []any
		Targets    []any
		Shape      []any
		Baselines  []any
		Temporal   []any
		Attributed []any
		Chains     []any
		Chance     []any
		Impact     []any
		Judging    []any
		Browser    BrowserBaselineParams
		Metrics    string
	}{
		DefaultBudget, p.Detect, p.Validity,
		[]any{p.LeadMargin, MaxGraphHops, MaxHypotheses, MaxCausesApart, MaxVerdictSymptoms, MaxVerdictAnomalies, FlatMinJudged, FlatLookback, FlatMinLead, baselineAdmitZ, incidentZ, incidentMaxShare, onsetSupport, arrivalShare, maxDeviceBursts,
			EventLead, eventHabitStretches, eventHabitMin, eventHabitSize, eventScheduleBuckets, eventScheduleBursts, maxEventCitations, maxUnconnectedEvents, bonusProviderEvent, MaxEventSeries, MaxEventRecords, EventPollUncertainty, EventMinBucket,
			generatorMetrics(p.Validity), maxFindingDevices, GeneratorPressureShare, GeneratorUseLookback, GeneratorRiseShare, GeneratorRefusedPct, MaxGenerators, maxSlightGenerators, ThreadsNearBound, QueueNearBound, ReplicasShortShare, DeviceMetrics, MaxDeviceTimeLabels, DeviceMinSpread, DeviceApartSDs},
		[]any{PhaseMinInstances, PhaseMinTailInstances, PhaseMinMedianInstances, PhaseMinJoinCoverage, PhaseMinDeltaMs, PhaseMinDeltaRatio, PhaseMinGrowthMs, PhaseMinShare, PhaseDominantShare, PhaseHandshakeShiftPct},
		[]any{p.KneeSlopeRatio, MinKneeLevels, KneeMinImprovement, KneeLevelError, KneeMinRise, KneeStrongLevels, MaxLoadResponses, MaxCapacityResources, LittlesFlatFraction, LittlesMinPoints, MaxCapacityResults},
		[]any{MaxGraphBytes, MaxValidityWindows, MaxBoundSourcePlaces, MaxMappingOpportunities, MaxCoverageGuidance, MaxCoverageSuggestions, maxNearGuidance},
		[]any{MaxDependencies, MaxDependencyCandidates, DependencyMinRequests, MaxRowWindow, RowWindowMinShare, RatePoolRequests, RatePoolBaselineShare, MaxRowSeriesPoints, MaxRowDetailPoints, RowWindowRoom, DependencyMinShare, DependencyMaterialShare, DependencyAssumedCalls},
		[]any{MaxStepPairs, MaxContributions, ContributionMinSharePct, ContributionMinDeltaMs, ContributionMinFailures, ContributionMinRestMs, ContributionMinRestPct},
		[]any{MaxErrorTransactions, ErrorClassMinFailures, SuccessMinInstances, ErrorDominantShare, SuccessShiftMinInstances, SuccessShiftMinMs, SuccessShiftMinRatio, SuccessMovedShare, SuccessStillShare, SuccessShiftFailurePct, ErrorOnsetMinFailures},
		[]any{MaxMessagingDimensions, MaxMessagingCandidates, MaxBrokerEntities, BrokerMaxAgePolls},
		[]any{MaxBrowserHosts, MaxBrowserHostCandidates, MaxBrowserRowEntries, MaxBrowserSymptomActions, browserSymptomMetrics},
		[]any{MaxAnomalyTargets, MaxTargetDevices, MaxStateSymptoms, TargetLoadChange, StateMinShare, StateMinBuckets, StateLimitAge, MaxStateEvidence},
		[]any{P50MinSamples, P95MinSamples, P99MinSamples, ThinSeriesShare, MaxPercentileTransactions, PercentileMinRowShare, ShapeWholeShare, ShapeStillRatio, ShapeModeRatio, ShapeModeShare, ShapeModeMinSamples,
			ShapeValleyShare, shapeBinRatio, shapeValleySigmas},
		[]any{BaselineSelectionVersion, MaxBaselineInventory, MaxBaselineInspections, MaxBaselineElsewhere, RollingRuns, RollingMinRuns, maxUnreadNamed, RunApartSDs, changeOrder, MaxRunChanges, MaxChangesNamed, scoreOneChange, scoreManyChange},
		[]any{LagMinPairs, LagMinCorrelation, LagMinSigmas, LagPeakWidth, LagMinSideShare, LagStretches, MaxLevelShifts, LagMaxShifts, LagMinCoverage, CoRecoveryBuckets, MaxTemporalCauses, MaxTemporalPairs},
		[]any{AttributionTailShare, AttributionMinTail, AttributionMinErrors, MaxAttributions, MaxAttributionComponents, MaxAttributedTransactions, MaxAttributedCalls},
		[]any{MaxChainHops, SecondaryFactor, ClusterOverlap, MaxChainEvidence, MaxChainComparisons, MaxUnexplainedSymptoms},
		[]any{chanceCorrelated, wanderSigmas, leastKept, outlyingSigmas, minChance, spreadFreedom, tailSuspect, maxCurveWeight, p.nullTableDigest()},
		[]any{ImpactCriticalSharePct, ImpactMaterialPct, ImpactMaterialPoints, MaxImpactNames},
		[]any{DiskBusyMaterial, ThrottleMaterial, ReplicationLagMaterial, evictionFloor, waitFloor, GeneratorPacketRate, maxJudgedSlices, minJudgedSlice, MaxMeasuredLoci,
			maxNamedDependencies, maxNamedBindings, browserBaselineUnscoredDetailLimit, MaxBrowserSelectionCandidates, OfferedLoadTolerance, MixDistanceTolerance},
		DefaultBrowserBaselineParams,
		metricsemantics.Fingerprint(),
	})
	sum := sha256.Sum256(body)
	return EngineVersionBase + "+" + ValidityRulesVersion + "+" + DetectParamsVersion + "+" + BrowserBaselineVersion + "+" + GraphSchemaVersion + "+" + signatures.Version +
		"+" + hex.EncodeToString(sum[:6]) + "." + p.Signatures.Fingerprint()
}

// Coverage statuses.
const (
	CoverageComplete = "complete"
	CoveragePartial  = "partial"
	CoverageMissing  = "missing"
	// CoverageNotUsed is evidence the run archived that the analysis does
	// not read.
	CoverageNotUsed = "not_used"
)

// Assessment is a run's v2 root-cause assessment. The service fills the
// analysis identity, revision and input digests; Analyze fills the rest.
type Assessment struct {
	BrowserSelection *BrowserBaselineSelection `json:"browser_selection,omitempty"`
	SchemaVersion    string                    `json:"schema_version"`
	AnalysisID       string                    `json:"analysis_id"`
	Revision         int64                     `json:"revision"`
	Inputs           InputDigests              `json:"inputs"`
	Acceptance       Acceptance                `json:"acceptance"`
	Validity         Validity                  `json:"validity"`
	Anomalies        []Anomaly                 `json:"anomalies"`
	// StateSymptoms are the breached targets no anomaly has, failures first.
	StateSymptoms []StateSymptom `json:"state_symptoms,omitempty"`
	// StateEvidence is how near their limits the run's resources stayed at each
	// load, those a hypothesis rests on first, then the nearest.
	StateEvidence []StateEvidence `json:"state_evidence,omitempty"`
	// Attributions divide the time added to the transactions whose p95 rose
	// between phases and calls, in the order of the anomalies.
	Attributions []Attribution `json:"attributions,omitempty"`
	Hypotheses   []Hypothesis  `json:"hypotheses"`
	// HypothesesCut is how many of the lowest ranked were left out to fit the
	// stored assessment, or a bundle of it, to its size.
	HypothesesCut int `json:"hypotheses_cut,omitempty"`
	// Faults are the hypotheses by what each follows from, the best ranked
	// first. UnexplainedSymptoms are the anomalies, and the targets of the
	// StateSymptoms, that no hypothesis explains.
	Faults              []Fault  `json:"faults,omitempty"`
	UnexplainedSymptoms []string `json:"unexplained_symptoms,omitempty"`
	Outcome             string   `json:"outcome"`
	// ConfidenceModel is what the hypotheses' probabilities come from; absent
	// when their confidence comes from rules alone.
	ConfidenceModel *ConfidenceModel `json:"confidence_model,omitempty"`
	Coverage        []Coverage       `json:"coverage"`
	// Verdicts are every signature's verdict for the largest symptoms.
	Verdicts []SymptomVerdicts `json:"verdicts,omitempty"`
	// CoverageGuidance is what to connect for the signatures no symptom could
	// be judged for, the most relevant first.
	CoverageGuidance []CoverageGuidance `json:"coverage_guidance,omitempty"`
	Limitations      []Limitation       `json:"limitations"`
	Budget           Budget             `json:"budget"`

	Detection Detection `json:"detection"`
	Graph     Graph     `json:"graph"`
	// MappingOpportunities are the mappings awaiting a decision, those whose
	// approval would raise a hypothesis's confidence most first.
	MappingOpportunities []MappingOpportunity `json:"mapping_opportunities,omitempty"`
	Capacity             []Capacity           `json:"capacity"`
	// LoadResponse is how the run's symptoms and causes answered the load as it
	// grew: what ran out or bends first.
	LoadResponse []LoadResponse `json:"load_response,omitempty"`
	LittlesLaw   []LittlesLaw   `json:"littles_law"`
	// BrowserBaseline compares the run's browser document cohorts with the
	// baseline run's (browser_baseline.v1); absent without document series.
	BrowserBaseline *BrowserBaseline `json:"browser_baseline,omitempty"`
	// BaselineSelection is how an automatic analysis chose its baseline.
	BaselineSelection *RunBaselineSelection `json:"baseline_selection,omitempty"`
	// Changes are what differs in how the run and its baseline were set up,
	// the likeliest to explain a difference first.
	Changes []RunChange `json:"changes,omitempty"`
	// allChanges are Changes with those left out over the bound.
	allChanges []RunChange
}

// InputDigests identify the frozen inputs an assessment read.
type InputDigests struct {
	BrowserSelection string `json:"browser_selection,omitempty"`
	Archive          string `json:"archive"`
	EvidenceRevision int64  `json:"evidence_revision"`
	Baseline         string `json:"baseline,omitempty"`
	// BaselineSelection identifies the receipt of an automatic baseline, and
	// BaselineSet the runs of its rolling baseline.
	BaselineSelection string `json:"baseline_selection,omitempty"`
	BaselineSet       string `json:"baseline_set,omitempty"`
	Mapping           string `json:"mapping,omitempty"`
	// MetricKinds identifies the operator's decisions about what metrics
	// measure.
	MetricKinds string `json:"metric_kinds,omitempty"`
	// Enrichment identifies what the providers answered after an earlier
	// analysis of the run found when something changed.
	Enrichment string `json:"enrichment,omitempty"`
	Policy     string `json:"policy,omitempty"`
	// BrowserSymptoms says the analysis was asked to read page metrics as
	// symptoms.
	BrowserSymptoms bool   `json:"browser_symptoms,omitempty"`
	Engine          string `json:"engine"`
	SignatureSet    string `json:"signature_set,omitempty"`
}

// Acceptance is the run's SLA verdict.
type Acceptance struct {
	Status  string   `json:"status"`
	Details []string `json:"details"`
}

// Anomaly is a detected change in one series.
type Anomaly struct {
	ID     string `json:"id"`
	Series string `json:"series"`
	// Role is what the series is to the analysis: a symptom to explain, a
	// possible cause, or detail or context no conclusion rests on. Older
	// assessments have none.
	Role string `json:"role,omitempty"`
	// Nodes are the graph nodes a possible cause's series measures, where its ID
	// does not say.
	Nodes []string  `json:"nodes,omitempty"`
	Onset time.Time `json:"onset"`
	// End is where in-band buckets resumed when Recovered, where a larger change
	// of the series began when Superseded, otherwise the end of the level span
	// the anomaly was found in.
	End              time.Time     `json:"end"`
	OnsetUncertainty time.Duration `json:"onset_uncertainty_ns"`
	// Scope is time (against earlier intervals at the same load in this run),
	// load (against the baseline run at the same level) or level (against what
	// this run's lower loads predict, from the first load that departs from it
	// on; Effect is of the highest).
	Scope     string `json:"scope"`
	Direction string `json:"direction"`
	Recovered bool   `json:"recovered"`
	// Superseded says that a larger change of the same series, an anomaly of its
	// own, took over at End, so whether this one recovered is not known.
	Superseded bool `json:"superseded,omitempty"`
	// SincePrevious is what is known of the series between this change and the one
	// like it (SameChange) that ended last before it: quiet, not_judged or
	// not_comparable. Only after quiet, or where the earlier one had recovered, are
	// they known to be two. It is absent when no such change came before or none ended
	// first, for one against what the load predicts, and in analyses from before it was
	// recorded, where it is not known.
	SincePrevious string `json:"since_previous,omitempty"`
	// Pattern is what kind of change it is when no step: bursts (short
	// excursions that kept coming, Effect being theirs), dispersion (values
	// varied more about the same middle, Effect being how much more) or tail
	// (the slowest results slowed, by Effect, and typical ones did not).
	Pattern string `json:"pattern,omitempty"`
	// FDRRejected says as many series as were tested show a change like this by
	// chance: it is listed, and no conclusion rests on it.
	FDRRejected bool `json:"fdr_rejected,omitempty"`
	// Recurring says that surges of events like this one kept coming back
	// before it, so on its own it is weak evidence.
	Recurring bool `json:"recurring,omitempty"`
	// Level labels the load level the anomaly was found at.
	Level string `json:"level"`
	// Effect is the anomaly's median minus the baseline median, in Unit; for
	// a rate or mean of counted requests, the means over all of them.
	Effect float64 `json:"effect"`
	Unit   string  `json:"unit"`
	// ReferenceMedian and ObservedMedian are what the series was and became:
	// Effect is their difference, but for a dispersion, whose middle did not
	// move. They are means where Effect is of means, the tail's percentile for
	// a tail, and the load's prediction and the highest load for a level.
	// Absent for bursts of events, which start from none, and in assessments
	// before engine v17.
	ReferenceMedian *float64 `json:"reference_median,omitempty"`
	ObservedMedian  *float64 `json:"observed_median,omitempty"`
	// from is the baseline value Effect is measured from.
	from float64
	// asBaseline says that against the baseline run alone, not the usual of
	// several, it is less than half as large.
	asBaseline bool
	// episodes are the stretches it consists of, where it came and went
	// (episodesOf), dated how far off a time of its series may be, and resolves
	// the shortest time back that its buckets are sure to show.
	episodes []timeSpan
	// later is the whole change where this is the part of it a symptom is compared
	// with, and more of it came after (asOf).
	later           *Anomaly
	dated, resolves time.Duration
	// PeakZ is the largest robust z-score in the anomaly, signed.
	PeakZ    float64       `json:"peak_z"`
	Baseline BaselineRef   `json:"baseline"`
	Evidence []EvidenceRef `json:"evidence"`
	// Contributions are the steps that account for a transaction's change,
	// the largest first and the remainder last.
	Contributions []Contribution `json:"contributions,omitempty"`
	// Errors are the kinds of failure in a rising error rate's window, the
	// one that rose most first, and FirstFailure the first of that kind.
	Errors []ErrorClassShare `json:"errors,omitempty"`
	// onsetErrors are those it began with, where a load generator's limits
	// may be among them.
	onsetErrors  []ErrorClassShare
	FirstFailure *FirstFailure `json:"first_failure,omitempty"`
	// SuccessShift says whether successful requests slowed too, for a
	// latency change of something that also failed: also_slowed,
	// failures_only or insufficient, or successes_slowed when latency fell
	// while they slowed.
	SuccessShift string `json:"success_shift,omitempty"`
	// Shape says whether a p95 change moved everyone, only the slowest, or
	// split the results in two.
	Shape *Shape `json:"shape,omitempty"`
	// Targets are the breached limits of what the series measures that a
	// change this way breaches, failures before warnings.
	Targets []Target `json:"targets,omitempty"`
}

// BaselineRef names what an anomaly was measured against.
type BaselineRef struct {
	TestID        string `json:"test_id,omitempty"`
	Qualification string `json:"qualification,omitempty"`
	// Runs is how many runs, this one the newest, a rolling baseline is taken
	// over; 0 when TestID alone is the baseline.
	Runs int `json:"runs,omitempty"`
	// Reasons say why a partial baseline is partial, when known.
	Reasons []string `json:"reasons,omitempty"`
}

// FalsificationResult says whether what would disprove a hypothesis was
// observed. Status is holds (it was not), fails (it was) or not_checked. Reason
// names the evidence kinds in Kinds by their code and series by their ID.
type FalsificationResult struct {
	Status string   `json:"status"`
	Reason string   `json:"reason"`
	Kinds  []string `json:"kinds,omitempty"`
	// References are the anomalies and states a check that holds rests on, or
	// the series that stayed within their baselines for one that fails.
	References []string `json:"references,omitempty"`
}

// Hypothesis is one ranked explanation of one or more symptoms.
type Hypothesis struct {
	ID        string `json:"id"`
	Signature string `json:"signature"`
	// CauseKey names the cause across runs, which ID, made of this run's series,
	// does not: the signature and CauseLocus, the service, the workload or the
	// other lasting place its strongest connected evidence is of. Analyses from
	// before cross-run history have neither.
	CauseKey   string `json:"cause_key,omitempty"`
	CauseLocus string `json:"cause_locus,omitempty"`
	// Symptoms are the anomalies the hypothesis explains, and the targets of
	// the StateSymptoms it does.
	Symptoms []string `json:"symptoms"`
	// States are the StateEvidence it rests on.
	States            []string `json:"states,omitempty"`
	Rank              int      `json:"rank"`
	Score             float64  `json:"score"`
	Confidence        string   `json:"confidence"`
	ConfidenceReasons []string `json:"confidence_reasons"`
	// ConfidenceSymptom is the one of Symptoms that Confidence and its reasons
	// were judged for; the evidence may earn less for the others.
	ConfidenceSymptom string `json:"confidence_symptom,omitempty"`
	// LocatesOnly says that all of its evidence that the graph connects to the
	// symptom was measured on the symptom's own requests: at most it says where
	// they changed, and nothing of the cause there.
	LocatesOnly bool `json:"locates_only,omitempty"`
	// Probability is how likely a leading cause that scored like this is right,
	// by the ConfidenceModel. Absent without one, and on every hypothesis but
	// the first: how often the others are right was not measured.
	Probability   *float64      `json:"probability,omitempty"`
	Chain         []ChainStep   `json:"chain"`
	Supporting    []EvidenceRef `json:"supporting"`
	Contradicting []EvidenceRef `json:"contradicting"`
	Competing     []string      `json:"competing"`
	Falsification string        `json:"falsification"`
	// FalsificationResult is what became of that check for ConfidenceSymptom;
	// absent in analyses from before the engine made it. It changes neither
	// Confidence nor Rank, which weigh the same evidence.
	FalsificationResult *FalsificationResult `json:"falsification_result,omitempty"`
	Limitations         []string             `json:"limitations"`
	// Nodes are the graph nodes the supporting evidence measured.
	Nodes []string `json:"nodes"`
	// Path is how the run's graph leads from a symptom to its strongest
	// connected evidence, as node IDs: a transaction, the action it
	// contains, the dependency that action calls and what lies behind it.
	Path []string `json:"path,omitempty"`
	// MappingOpportunityIDs name the mapping opportunities whose approval
	// would connect the evidence, or raise Confidence.
	MappingOpportunityIDs []string `json:"mapping_opportunity_ids,omitempty"`
	// ConfidenceCap is set when the run's validity, not the evidence, limits
	// Confidence.
	ConfidenceCap *ConfidenceCap `json:"confidence_cap,omitempty"`
	// Impact is the size, the reach and the SLA consequence of what it explains,
	// apart from how sure it is.
	Impact *Impact `json:"impact,omitempty"`
	// ExplainsPct is how much of the time added to ExplainsSymptom, the one of
	// Symptoms that rose most, was spent in ExplainsWhere: the dependencies the
	// evidence is about, in ExplainsPhases or at any time. ExplainsBasis is
	// Attribution.Basis. It says where the time went, not why, passes 100 beside
	// time that fell, and is absent when the evidence has no one place.
	ExplainsPct     *float64 `json:"explains_pct,omitempty"`
	ExplainsBasis   string   `json:"explains_basis,omitempty"`
	ExplainsSymptom string   `json:"explains_symptom,omitempty"`
	ExplainsWhere   []string `json:"explains_where,omitempty"`
	ExplainsPhases  []string `json:"explains_phases,omitempty"`
	// SecondaryTo is the hypothesis this one follows from: a cause known to lead
	// to it, that came first. PossibleUpstream are others that may come before
	// it, where the evidence does not settle that.
	SecondaryTo      string   `json:"secondary_to,omitempty"`
	PossibleUpstream []string `json:"possible_upstream,omitempty"`
	// Variants are the hypotheses taken into this one, whose symptoms and
	// evidence it lists as its own.
	Variants []HypothesisVariant `json:"variants,omitempty"`
	// decisive are the series that decide it: the connected ones, when any is.
	decisive []string
	// connected says the graph connects those to its symptoms, and apart that it
	// connects them only to symptoms of another hypothesis.
	connected, apart bool
	// behind is the best ranked cause behind the dependency it only names.
	behind string
	// explained is the added time that is a share of, in ms.
	explained float64

	// earned is Confidence before that, and doubted says the load generators
	// were in trouble during every symptom.
	earned  string
	doubted bool
	// confidenceScore is the score of ConfidenceSymptom's own instance.
	confidenceScore float64
	// instances are what it was for each symptom, before they were merged.
	instances []Hypothesis
}

// ChainStep is one link in a hypothesis's causal chain: from a change behind it
// to a symptom, or, where Relation is leads_to, from one behind the hypothesis it
// follows from to one of its own.
type ChainStep struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
	// Temporal is what else the two show of their order, when their onsets
	// alone do not say.
	Temporal *Temporal `json:"temporal,omitempty"`

	// follows says From began after To, whatever Relation says of the load.
	follows bool
}

// EvidenceRef points at the evidence a claim rests on. Kind is archive_row,
// interval, monitor_series, imported_series, browser_document,
// provider_diagnostic, provider_event, run_event, run_provenance, exemplar or phase_event.
type EvidenceRef struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Locator string `json:"locator"`
	Digest  string `json:"digest,omitempty"`
	// Source, Title and Link describe a provider_event or run_event: the
	// monitor source that recorded it, its scrubbed title and the provider's
	// page about it.
	Source string `json:"source,omitempty"`
	Title  string `json:"title,omitempty"`
	Link   string `json:"link,omitempty"`
}

// Coverage says how much of one kind of evidence the assessment had.
type Coverage struct {
	Evidence string `json:"evidence"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	// Sources name the monitor sources behind a monitor_sources row,
	// incomplete ones first, so a reader can open the source that left a gap.
	Sources []CoverageSource `json:"sources,omitempty"`
}

// CoverageSource is one monitor source's outcome for the run: its ID (the
// project's monitor source), pack, job state, why its coverage is incomplete
// (empty when complete) and whether the run required it.
type CoverageSource struct {
	ID       string `json:"id"`
	Pack     string `json:"pack,omitempty"`
	State    string `json:"state,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Required bool   `json:"required,omitempty"`
}

// Limitation is something the assessment could not do, and why.
type Limitation struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// AnalysisInput is the frozen evidence one assessment reads.
type AnalysisInput struct {
	Acceptance Acceptance
	Validity   ValidityInput
	Coverage   []Coverage
	Detection  DetectionInput
	Graph      GraphInput
	// Phases are the run's business-transaction phase attributions: its
	// slow tail against its median and, with a qualified baseline, its
	// mean against the baseline's.
	Phases []PhaseAttribution
	// Steps are the run's authored transactions and their requests, and
	// BaselineSteps the baseline run's; nil when there are none.
	Steps, BaselineSteps *StepEvidence
	// Instances are what the run's transactions spent their time on, and
	// BaselineInstances the baseline run's.
	Instances, BaselineInstances *InstanceEvidence
	// Errors are the kinds of failure of the run's transactions (its actions
	// when it authored none), and BaselineErrors the baseline run's.
	Errors, BaselineErrors *ErrorEvidence
	// Percentiles are the latencies of the same transactions, and
	// BaselinePercentiles the baseline run's.
	Percentiles, BaselinePercentiles *PercentileEvidence
	// BrowserSymptoms asks for the run's LCP and INP to be read as latency
	// symptoms when no transaction can be judged.
	BrowserSymptoms bool
	// Targets are the limits the run was judged by, whatever came of them.
	Targets []Target
	// Changes are the differences in how the run and its baseline were set up,
	// in any order.
	Changes []RunChange
	// LoadGroups are the load groups that ran each transaction and action, by the
	// start of its series' IDs (transaction/checkout); without one where that is
	// not known.
	LoadGroups map[string][]string
}

// Analyze builds an assessment within budget (its coverage guidance names what
// was not measured, for the caller to suggest sources for and bound): acceptance, validity, the
// anomalies onset detection finds, the run's typed graph, the hypotheses
// that explain the anomalies, capacity (where anything bends as the load grew,
// and Little's law at broker hops), what approving each mapping would do, and
// what changed since the baseline where nothing else explains a difference. Each stage starts only within the wall-time and heap
// budget; a skipped stage is listed.
func Analyze(input AnalysisInput, budgeter *Budgeter) Assessment {
	return AnalyzeWith(input, DefaultParams, budgeter)
}

// AnalyzeWith is Analyze with other parameters, for calibration to compare.
func AnalyzeWith(input AnalysisInput, params Params, budgeter *Budgeter) Assessment {
	return analyze(input, params, budgeter, embeddedConfidence())
}

func analyze(input AnalysisInput, params Params, budgeter *Budgeter, confidence *ConfidenceModel) Assessment {
	if budgeter == nil {
		budgeter = NewBudgeter(DefaultBudget, nil, nil)
	}
	out := Assessment{
		SchemaVersion: AssessmentSchemaVersion, Acceptance: input.Acceptance,
		Anomalies: []Anomaly{}, Hypotheses: []Hypothesis{}, Outcome: OutcomeInsufficientEvidence,
		Coverage: append([]Coverage{}, input.Coverage...), Limitations: []Limitation{}, Budget: budgeter.budget,
	}
	if out.Acceptance.Status == "" {
		out.Acceptance.Status = AcceptanceUnknown
	}
	if out.Acceptance.Details == nil {
		out.Acceptance.Details = []string{}
	}
	if budgeter.Exhausted() {
		out.Validity = Validity{RulesVersion: ValidityRulesVersion, Rules: params.Validity, Verdict: ValidityUnknown, Reasons: []string{}, Windows: []ValidityWindow{}, Anomalies: []ValidityAnomaly{}, Limitations: []string{LimitationBudgetTruncated}}
	} else {
		out.Validity = AssessValidity(input.Validity, params.Validity)
	}
	var changes map[string]*stepChange
	var chance []Anomaly
	if budgeter.Exhausted() {
		out.Detection = Detection{Status: DetectionSkipped, ParamsVersion: DetectParamsVersion, Params: params.Detect, Levels: []LoadLevel{}, Spikes: []Spike{}, JudgedSeriesSeconds: []JudgedSeconds{}}
		out.Limitations = append(out.Limitations, input.Detection.Limitations...)
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationStageSkipped, Detail: "detection: the analysis budget ran out first"})
	} else {
		var limitations []Limitation
		if input.BrowserSymptoms {
			input.Detection.Series, limitations = browserSymptoms(input.Detection, params.Detect)
			out.Limitations = append(out.Limitations, limitations...)
		}
		input.Detection.percentiles, input.Detection.baselinePercentiles, input.Detection.targets = input.Percentiles, input.BaselinePercentiles, input.Targets
		input.Detection.lead, input.Detection.null = params.LeadMargin, params.nullTable()
		out.Anomalies, out.Detection, limitations = Detect(input.Detection, params.Detect, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
		// No later stage reads what chance explains.
		out.Anomalies, chance = splitChance(out.Anomalies)
		// Which steps account for each transaction's change.
		changes, limitations = contribute(out.Anomalies, out.Detection.references, input.Steps, input.BaselineSteps, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
		// Which phases and calls the added time was spent in.
		out.Attributions, limitations = attribute(out.Anomalies, out.Detection.references, input.Instances, input.BaselineInstances, params.LeadMargin, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
		// What kind of failures rose, and whether successes slowed too.
		out.Limitations = append(out.Limitations, describeErrors(out.Anomalies, out.Detection.references, input.Errors, input.BaselineErrors, budgeter)...)
		// Whether everyone slowed, or only the slowest.
		out.Limitations = append(out.Limitations, describeShapes(out.Anomalies, out.Detection.references, input.Percentiles, input.BaselinePercentiles, params.Detect, budgeter)...)
		// Browser document cohorts against the baseline run's: advisory,
		// apart from onsets and hypotheses.
		out.BrowserBaseline = DetectBrowserBaseline(input.Detection, BrowserBaselineParamsFor(input.Detection.BrowserPolicy))
	}
	// How near its limit each resource stayed, and what bends as the load grew.
	var states runStates
	if budgeter.Exhausted() {
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationStageSkipped, Detail: "state evidence and load response: the analysis budget ran out first"})
	} else {
		var limitations []Limitation
		var bends []Anomaly
		states.series = judgeStates(input.Detection.Series, out.Detection.Levels, params.Detect)
		states.load, bends, limitations = respond(input.Detection.Series, out.Detection.Levels, states.series, &out.Detection.Judged, params, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
		if len(bends) > 0 {
			out.Anomalies = append(out.Anomalies, bends...)
			sortByOnset(out.Anomalies)
		}
	}
	// Which limits each change breached, and which were breached without one.
	{
		var limitations []Limitation
		out.StateSymptoms, limitations = linkTargets(out.Anomalies, input.Targets, out.Detection.Judged, input.Detection.Series, input.Detection.Levels, params.Detect)
		out.Limitations = append(out.Limitations, limitations...)
	}
	if budgeter.Exhausted() {
		out.Graph = Graph{Schema: GraphSchemaVersion, Nodes: []GraphNode{}, Edges: []GraphEdge{}, Cycles: [][]string{}}
		out.Limitations = append(out.Limitations, input.Graph.Limitations...)
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationStageSkipped, Detail: "graph: the analysis budget ran out first"})
	} else {
		var limitations []Limitation
		out.Graph, limitations = BuildGraph(input.Graph, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
	}
	states.symptoms, states.attributions = out.StateSymptoms, attributionsBySymptom(out.Attributions)
	states.confidence = confidence.inEffect(params)
	out.ConfidenceModel = states.confidence
	hypothesized := false
	switch {
	case out.Detection.Status == DetectionUnavailable || out.Detection.Status == DetectionSkipped:
		// Without detection there is no saying whether anything changed.
		out.Outcome = OutcomeInsufficientEvidence
	case budgeter.Exhausted():
		out.Outcome = OutcomeInsufficientEvidence
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationStageSkipped, Detail: "hypotheses: the analysis budget ran out first"})
	default:
		hypothesized = true
		var limitations []Limitation
		states.temporal = newTemporalJudge(out.Anomalies, input.Detection.Series, out.Graph, out.Detection.Levels, params.LeadMargin, budgeter)
		out.Hypotheses, out.Verdicts, out.Outcome, limitations = hypothesize(out.Anomalies, input.Detection.Series, out.Detection.Judged, out.Graph, out.Detection.Levels, params, input.Phases, changes, &out.Validity, states)
		out.Limitations = append(out.Limitations, limitations...)
		if len(out.Verdicts) > 0 {
			if limitation, ok := unknownLimits(states.series); ok {
				out.Limitations = append(out.Limitations, limitation)
			}
		}
		out.CoverageGuidance = unmeasuredSignatures(out.Verdicts, out.Hypotheses, input.Detection.Series)
	}
	var cutResponses []Limitation
	out.LoadResponse, cutResponses = states.load.list()
	out.Limitations = append(out.Limitations, cutResponses...)
	out.Capacity, cutResponses = boundedResults(states.load.capacities(input.Detection.Series), "latencies against the load")
	out.Limitations = append(out.Limitations, cutResponses...)
	out.LittlesLaw = []LittlesLaw{}
	if budgeter.Exhausted() {
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationStageSkipped, Detail: "Little's law: the analysis budget ran out first"})
	} else {
		out.LittlesLaw, cutResponses = boundedResults(LittlesLawChecks(input.Detection.Series, out.Detection.Levels), "checks of Little's law")
		out.Limitations = append(out.Limitations, cutResponses...)
	}
	// Last, for it judges the hypotheses again for each mapping awaiting a
	// decision: what else the budget allows comes first.
	if out.Detection.Status != DetectionUnavailable && out.Detection.Status != DetectionSkipped {
		var limitations []Limitation
		out.MappingOpportunities, limitations = mappingImpact(&out, input, params, changes, states, budgeter)
		out.Limitations = append(out.Limitations, limitations...)
	}
	// What else changed is asked only once nothing in the run explains it.
	if input.Detection.Baseline != nil && out.Detection.Status != DetectionUnavailable && out.Detection.Status != DetectionSkipped {
		out.listChanges(input.Changes)
		if hypothesized {
			out.introduce(input.Detection.Series, input.LoadGroups)
		}
	}
	keepLeadingProbability(out.Hypotheses)
	if limitation, unmeasured := confidence.unmeasuredConfidence(params, out.Hypotheses); unmeasured {
		out.Limitations = append(out.Limitations, limitation)
	}
	if hypothesized {
		out.describeFaults(input.Detection.Series)
		// How large, how wide and how costly what each explains is.
		out.Limitations = append(out.Limitations, out.assessImpact(input.Detection.Series, input.Targets, budgeter)...)
	}
	if len(chance) > 0 {
		out.Anomalies = append(out.Anomalies, chance...)
		sortByOnset(out.Anomalies)
	}
	nameNodes(out.Anomalies, input.Detection.Series)
	var limitations []Limitation
	out.StateEvidence, limitations = boundStates(states.series, out.Hypotheses)
	out.Limitations = append(out.Limitations, limitations...)
	out.keyCauses(causeNodes(input.Detection.Series), input.Graph.DeviceCohorts)
	// Only limits that cut evidence or skipped a stage are reported; a stage
	// that finished over time still used everything it was given.
	for _, t := range budgeter.Truncations() {
		out.Limitations = append(out.Limitations, Limitation{Code: LimitationBudgetTruncated, Detail: t.Detail()})
	}
	sort.SliceStable(out.Coverage, func(i, j int) bool { return out.Coverage[i].Evidence < out.Coverage[j].Evidence })
	return out
}
