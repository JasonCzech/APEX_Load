package rca

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Evaluation contracts.
const (
	EvalManifestSchema = "apexload.rca_eval_manifest.v2"
	// EvalManifestSchemaV1 is still read: its trials expect one signature.
	EvalManifestSchemaV1 = "apexload.rca_eval_manifest.v1"
	EvalScoresSchema     = "apexload.rca_eval_scores.v2"
)

// Evaluation splits. A trial's split is fixed by its seed before any
// tuning: 30% calibrate, 70% are held out.
const (
	SplitCalibration = "calibration"
	SplitHeldOut     = "held_out"
	SplitAll         = "all"
	// CalibrationPercent of trials calibrate.
	CalibrationPercent = 30
)

// HealthyClass labels a control run with no injected fault.
const HealthyClass = "healthy"

// Special cases the corpus must include.
const (
	CaseMisleadingCorrelation = "misleading_correlation"
	CaseMissingEvidence       = "missing_evidence"
	CaseGeneratorBottleneck   = "generator_bottleneck"
)

var evalCases = map[string]bool{CaseMisleadingCorrelation: true, CaseMissingEvidence: true, CaseGeneratorBottleneck: true}

// Corpus minimums and release bars from the plan.
const (
	MinFaultClasses     = 8
	MinTrialsPerClass   = 20
	MinHealthyControls  = 100
	BarTop1             = 0.80
	BarTop3             = 0.90
	BarFalseAttribution = 0.05
	// OnsetTolerance is how far a recovered cause's onset may be from the
	// injected fault's start.
	OnsetTolerance = time.Minute
)

// Roles of an expected signature: what was injected, and what that is known to
// bring about.
const (
	EvalRoleRoot        = "root"
	EvalRoleConsequence = "consequence"
)

// How many of a trial's roots must be found: every one, for faults injected
// together, or any, where several signatures are right.
const (
	EvalMatchAll = "all"
	EvalMatchAny = "any"
)

// Where a trial came from. Only controlled faults and controls count toward the
// corpus's minimums, the release bars and every measure but PerOrigin.
const (
	// OriginControlled is a fault injected on purpose, or a control beside
	// them; a trial without an origin is one.
	OriginControlled = "controlled"
	// OriginField is a run whose cause was established after the fact.
	OriginField = "field"
)

// EvalSignature is one signature a trial expects.
type EvalSignature struct {
	Signature string `json:"signature"`
	// TargetEntity is what the hypothesis must be about, when set.
	TargetEntity string `json:"target_entity,omitempty"`
	// FaultStart is when this fault began, when that is not the trial's.
	FaultStart *time.Time `json:"fault_start,omitempty"`
	Role       string     `json:"role"`
}

// EvalFault is what the lab's journal says of one fault, or of a control's quiet
// stretch, in a trial's run.
type EvalFault struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Target        string         `json:"target,omitempty"`
	Parameters    map[string]int `json:"parameters,omitempty"`
	AppliedAt     time.Time      `json:"applied_at"`
	ClearedAt     time.Time      `json:"cleared_at"`
	Verified      bool           `json:"verified"`
	ClearVerified bool           `json:"clear_verified"`
}

// EvalLab says where a trial was collected, and by which plan.
type EvalLab struct {
	RunID      string `json:"run_id"`
	PlanSHA256 string `json:"plan_sha256"`
}

// EvalField is what makes a run whose cause was established after the fact a
// trial. A field trial has all of it, or the manifest is not valid.
type EvalField struct {
	// AnalysisID is the analysis the verdicts were on.
	AnalysisID string `json:"analysis_id"`
	// ReviewedRunID and ReviewedEvidenceDigest are of the run that analysis was of,
	// where the trial's own is another: a copy without the customer's names.
	ReviewedRunID          string            `json:"reviewed_run_id,omitempty"`
	ReviewedEvidenceDigest string            `json:"reviewed_evidence_digest,omitempty"`
	Reviews                []EvalFieldReview `json:"reviews"`
	// CauseEvidence shows the cause without the analysis.
	CauseEvidence []EvalCauseEvidence `json:"cause_evidence"`
	// IdentifiersRemoved says that the names of customers, their systems and their
	// people are neither in the trial nor in its assessment and archive.
	IdentifiersRemoved bool `json:"identifiers_removed"`
}

// EvalFieldReview is one person's verdict on the cause. Reviewer stands for them
// and need not be their name. Independent says that they judged without knowing
// what another had.
type EvalFieldReview struct {
	Reviewer    string    `json:"reviewer"`
	ReviewedAt  time.Time `json:"reviewed_at"`
	Independent bool      `json:"independent"`
}

// Kinds of evidence of a cause that no analysis made.
const (
	EvidenceIncidentRecord = "incident_record"
	EvidenceChangeLog      = "change_log"
	EvidenceMetric         = "metric"
)

// EvalCauseEvidence is where one piece of such evidence is found, and what it shows.
type EvalCauseEvidence struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	Shows     string `json:"shows,omitempty"`
}

// MinFieldReviewers is how many people have to have judged a field trial's cause,
// each on their own.
const MinFieldReviewers = 2

// EvalTrial is one labelled run of the corpus.
type EvalTrial struct {
	ID string `json:"id"`
	// Seed fixes the trial's split.
	Seed  string `json:"seed"`
	Class string `json:"class"`
	// Case marks the special cases: misleading_correlation, missing_evidence
	// or generator_bottleneck.
	Case         string     `json:"case,omitempty"`
	RunID        string     `json:"run_id"`
	TargetEntity string     `json:"target_entity,omitempty"`
	FaultStart   *time.Time `json:"fault_start,omitempty"`
	FaultEnd     *time.Time `json:"fault_end,omitempty"`
	// ExpectedSignature is the signature that should rank first; healthy
	// controls have none. A trial whose right answer is not a signature
	// expects an outcome (a missing-evidence trial: insufficient_evidence)
	// or a validity verdict (a generator bottleneck: suspect or invalid)
	// instead. It stands for one root about TargetEntity in ExpectedSignatures.
	ExpectedSignature string `json:"expected_signature,omitempty"`
	// ExpectedSignatures are the roots that should be found and the consequences
	// that may be, and ExpectedMatch whether all of the roots must be (the
	// default) or any.
	ExpectedSignatures []EvalSignature `json:"expected_signatures,omitempty"`
	ExpectedMatch      string          `json:"expected_match,omitempty"`
	ExpectedOutcome    string          `json:"expected_outcome,omitempty"`
	ExpectedValidity   string          `json:"expected_validity,omitempty"`
	// Targets are what the fault is known to change, for detection to be judged
	// by; what a root is about is one already.
	Targets []EvalTarget `json:"targets,omitempty"`
	// Providers are those whose evidence the run has.
	Providers []string `json:"providers,omitempty"`
	// Origin is controlled (the default) or field.
	Origin string `json:"origin,omitempty"`
	// BaselineRunID is the run a replay compares the trial's levels with.
	BaselineRunID string `json:"baseline_run_id,omitempty"`
	// EvidenceDigest pins the archive evidence the trial's analysis read, and
	// BaselineEvidenceDigest its baseline's: a replay of any other fails.
	EvidenceDigest         string `json:"evidence_digest,omitempty"`
	BaselineEvidenceDigest string `json:"baseline_evidence_digest,omitempty"`
	// ReplayedDigests are, by the pin, what the engine of the last replay takes a
	// pinned digest to be, where that is not what the pinning one did.
	ReplayedDigests map[string]string `json:"replayed_digests,omitempty"`
	// ReadBeside is what the analysis the trial was recorded with read beside the
	// archives. A replay reads today's, so it may differ, and the scores say so.
	ReadBeside *EvalReadBeside `json:"read_beside,omitempty"`
	// Faults are the journal's entries the labels were taken from.
	Faults []EvalFault `json:"faults,omitempty"`
	Lab    *EvalLab    `json:"lab,omitempty"`
	// Field is what a field trial's label rests on.
	Field *EvalField `json:"field,omitempty"`
	// Assessment is the trial's assessment file, relative to the corpus.
	Assessment string `json:"assessment"`
	// Split, when recorded, must be the one the seed fixes.
	Split string `json:"split,omitempty"`
}

// EvalReadBeside are the digests of what an analysis reads beside the archives: the
// providers' answers after the run, and the project's decisions.
type EvalReadBeside struct {
	Enrichment  string `json:"enrichment,omitempty"`
	Mapping     string `json:"mapping,omitempty"`
	MetricKinds string `json:"metric_kinds,omitempty"`
}

// ReadBesideOf is what an analysis read beside the archives.
func ReadBesideOf(in InputDigests) EvalReadBeside {
	return EvalReadBeside{Enrichment: in.Enrichment, Mapping: in.Mapping, MetricKinds: in.MetricKinds}
}

// Differing names what two analyses read differently.
func (r EvalReadBeside) Differing(now EvalReadBeside) []string {
	var differ []string
	for _, of := range []struct{ name, was, is string }{
		{"the providers' answers (enrichment)", r.Enrichment, now.Enrichment},
		{"the mapping decisions", r.Mapping, now.Mapping},
		{"the metric-kind decisions", r.MetricKinds, now.MetricKinds},
	} {
		if of.was != of.is {
			differ = append(differ, of.name)
		}
	}
	return differ
}

// EvalManifest lists a corpus's trials.
type EvalManifest struct {
	Schema string      `json:"schema"`
	Trials []EvalTrial `json:"trials"`
}

// expected are the signatures a trial expects of one role.
func (t EvalTrial) expected(role string) []EvalSignature {
	if t.ExpectedSignature != "" {
		if role != EvalRoleRoot {
			return nil
		}
		return []EvalSignature{{Signature: t.ExpectedSignature, TargetEntity: t.TargetEntity, FaultStart: t.FaultStart, Role: role}}
	}
	var out []EvalSignature
	for _, s := range t.ExpectedSignatures {
		if s.Role == role {
			if s.FaultStart == nil {
				s.FaultStart = t.FaultStart
			}
			out = append(out, s)
		}
	}
	return out
}

// checkExpected checks what a trial says of the signatures it expects.
func (t EvalTrial) checkExpected(schema string, known map[string]bool) error {
	switch several := len(t.ExpectedSignatures) > 0; {
	case several && t.ExpectedSignature != "":
		return errors.New("expected_signature and expected_signatures are both set")
	case (several || t.ExpectedMatch != "") && schema == EvalManifestSchemaV1:
		return fmt.Errorf("expected_signatures and expected_match need %s", EvalManifestSchema)
	case several && t.TargetEntity != "":
		return errors.New("target_entity goes with expected_signature; each of expected_signatures has its own")
	case t.ExpectedMatch != "" && !several:
		return errors.New("expected_match needs expected_signatures")
	case t.ExpectedMatch != "" && t.ExpectedMatch != EvalMatchAll && t.ExpectedMatch != EvalMatchAny:
		return fmt.Errorf("unknown expected match %q", t.ExpectedMatch)
	case t.ExpectedSignature != "" && !known[t.ExpectedSignature]:
		return fmt.Errorf("unknown expected signature %q", t.ExpectedSignature)
	case several && len(t.expected(EvalRoleRoot)) == 0:
		return errors.New("no expected signature is a root")
	}
	seen := map[[2]string]bool{}
	for _, s := range t.ExpectedSignatures {
		key := [2]string{s.Signature, s.TargetEntity}
		switch {
		case !known[s.Signature]:
			return fmt.Errorf("unknown expected signature %q", s.Signature)
		case s.Role != EvalRoleRoot && s.Role != EvalRoleConsequence:
			return fmt.Errorf("expected signature %s: role must be %s or %s", s.Signature, EvalRoleRoot, EvalRoleConsequence)
		case seen[key]:
			return fmt.Errorf("signature %s is expected twice", s.Signature)
		}
		seen[key] = true
	}
	return nil
}

// origin is where a trial came from.
func (t EvalTrial) origin() string { return cmp.Or(t.Origin, OriginControlled) }

// checkContext checks what a trial says of its targets, providers and origin.
func (t EvalTrial) checkContext(schema string) error {
	if schema == EvalManifestSchemaV1 && (len(t.Targets) > 0 || len(t.Providers) > 0 || t.Origin != "") {
		return fmt.Errorf("targets, providers and origin need %s", EvalManifestSchema)
	}
	if o := t.origin(); o != OriginControlled && o != OriginField {
		return fmt.Errorf("unknown origin %q", t.Origin)
	}
	if t.Class == HealthyClass && len(t.Targets) > 0 {
		return errors.New("a healthy control has no targets")
	}
	for i, target := range t.Targets {
		switch {
		case target.Entity == "":
			return errors.New("a target needs an entity")
		case target.Role != RoleSymptom && target.Role != RoleCause:
			return fmt.Errorf("target %s: role must be %s or %s", target.Entity, RoleSymptom, RoleCause)
		case slices.Contains(t.Targets[:i], target):
			return fmt.Errorf("target %s is listed twice", target.Entity)
		}
	}
	for i, name := range t.Providers {
		switch {
		case name == "" || name != strings.ToLower(strings.TrimSpace(name)):
			return fmt.Errorf("provider %q must be a lower-case name", name)
		case slices.Contains(t.Providers[:i], name):
			return fmt.Errorf("provider %s is listed twice", name)
		}
	}
	return nil
}

// checkField fails unless a field trial has all that a label established after the
// fact rests on, and names everything it lacks. Any other trial has none of it.
func (t EvalTrial) checkField() error {
	if t.origin() != OriginField {
		if t.Field != nil {
			return fmt.Errorf("field goes with the origin %s", OriginField)
		}
		return nil
	}
	if t.Class == HealthyClass || len(t.Faults) > 0 || t.Lab != nil {
		return errors.New("a field trial is of a fault nobody injected: it is no healthy control and has no faults or lab")
	}
	field := EvalField{}
	if t.Field != nil {
		field = *t.Field
	}
	var missing []string
	reviewers, independent := map[string]bool{}, 0
	for _, r := range field.Reviews {
		name := strings.ToLower(strings.TrimSpace(r.Reviewer))
		if name == "" || r.ReviewedAt.IsZero() || reviewers[name] {
			return errors.New("a review needs a reviewer of its own and a time")
		}
		reviewers[name] = true
		if r.Independent {
			independent++
		}
	}
	if independent < MinFieldReviewers {
		missing = append(missing, fmt.Sprintf("%d reviewers who each judged on their own", MinFieldReviewers))
	}
	for _, e := range field.CauseEvidence {
		switch {
		case e.Kind != EvidenceIncidentRecord && e.Kind != EvidenceChangeLog && e.Kind != EvidenceMetric:
			return fmt.Errorf("cause evidence %q: kind must be %s, %s or %s", e.Kind, EvidenceIncidentRecord, EvidenceChangeLog, EvidenceMetric)
		case strings.TrimSpace(e.Reference) == "":
			return fmt.Errorf("the %s that shows the cause needs a reference", e.Kind)
		case field.AnalysisID != "" && strings.Contains(e.Reference, field.AnalysisID):
			return errors.New("the analysis is no evidence of the cause it found")
		}
	}
	if len(field.CauseEvidence) == 0 {
		missing = append(missing, "evidence of the cause that is not from the analysis")
	}
	if t.FaultStart == nil || t.FaultEnd == nil || !t.FaultEnd.After(*t.FaultStart) {
		missing = append(missing, "a fault start and a later fault end")
	}
	if t.RunID == "" || t.EvidenceDigest == "" {
		missing = append(missing, "a run with a retained archive, pinned by evidence_digest")
	}
	if !field.IdentifiersRemoved {
		missing = append(missing, "customers' identifiers removed")
	}
	if field.AnalysisID == "" {
		missing = append(missing, "the analysis the verdicts were on")
	}
	if len(missing) > 0 {
		return fmt.Errorf("a field trial needs %s", strings.Join(missing, "; "))
	}
	return nil
}

// checkEvidence checks what a trial says of its run, evidence and faults.
func (t EvalTrial) checkEvidence(schema string) error {
	if schema == EvalManifestSchemaV1 && (t.EvidenceDigest != "" || t.BaselineEvidenceDigest != "" || len(t.Faults) > 0 || t.Lab != nil) {
		return fmt.Errorf("evidence digests, faults and lab need %s", EvalManifestSchema)
	}
	if schema == EvalManifestSchemaV1 && (len(t.ReplayedDigests) > 0 || t.ReadBeside != nil) {
		return fmt.Errorf("replayed_digests and read_beside need %s", EvalManifestSchema)
	}
	for pin, now := range t.ReplayedDigests {
		if pin == "" || pin != t.EvidenceDigest && pin != t.BaselineEvidenceDigest {
			return fmt.Errorf("replayed_digests has %q, which the trial does not pin", pin)
		}
		if raw, err := hex.DecodeString(now); err != nil || len(raw) != sha256.Size || now != strings.ToLower(now) {
			return errors.New("replayed_digests has a value that is not a SHA-256")
		}
	}
	for _, digest := range []struct{ name, value, run string }{{"evidence_digest", t.EvidenceDigest, t.RunID}, {"baseline_evidence_digest", t.BaselineEvidenceDigest, t.BaselineRunID}} {
		if digest.value == "" {
			continue
		}
		if raw, err := hex.DecodeString(digest.value); err != nil || len(raw) != sha256.Size || digest.value != strings.ToLower(digest.value) {
			return fmt.Errorf("%s is not a SHA-256", digest.name)
		}
		if digest.run == "" {
			return fmt.Errorf("%s needs the run it is of", digest.name)
		}
	}
	for _, f := range t.Faults {
		switch {
		case f.ID == "" || f.Kind == "":
			return errors.New("a fault needs an ID and a kind")
		case !f.Verified || !f.ClearVerified:
			return fmt.Errorf("fault %s was not verified", f.ID)
		case f.AppliedAt.IsZero() || !f.ClearedAt.After(f.AppliedAt):
			return fmt.Errorf("fault %s was not cleared after it was applied", f.ID)
		}
	}
	return nil
}

// CheckAssessment fails unless an assessment is the trial's: it read exactly the
// evidence the trial pins, and no baseline where the trial has none. What is not
// pinned cannot be told, and is a gap of the corpus.
func (t EvalTrial) CheckAssessment(a Assessment) error {
	if t.EvidenceDigest == "" {
		return nil
	}
	for _, of := range []struct{ name, read, pinned string }{{"evidence", a.Inputs.Archive, t.EvidenceDigest}, {"baseline evidence", a.Inputs.Baseline, t.BaselineEvidenceDigest}} {
		switch {
		case of.pinned == "" && t.BaselineRunID != "", of.read == of.pinned, of.read != "" && of.read == t.ReplayedDigests[of.pinned]:
		default:
			return fmt.Errorf("evidence digest mismatch: the assessment read %s %s, and the trial pins %s", of.name, cmp.Or(of.read, "none"), cmp.Or(of.pinned, "none"))
		}
	}
	return nil
}

// incidentRuns are the runs that hold what a trial is of: its own, and the one it is
// a copy of.
func (t EvalTrial) incidentRuns() []string {
	var runs []string
	if t.RunID != "" {
		runs = append(runs, t.RunID)
	}
	if t.Field != nil && t.Field.ReviewedRunID != "" && t.Field.ReviewedRunID != t.RunID {
		runs = append(runs, t.Field.ReviewedRunID)
	}
	return runs
}

// HeldOutRuns are the runs of the held-out trials, with whose each is, and those they
// are copies of.
func (m EvalManifest) HeldOutRuns() map[string]string {
	runs := map[string]string{}
	for _, t := range m.TrialsIn(SplitHeldOut) {
		for _, run := range t.incidentRuns() {
			runs[run] = t.ID
		}
	}
	return runs
}

// EvalSplit is the split a seed fixes: the first eight bytes of its SHA-256,
// modulo 100, below CalibrationPercent calibrate.
func EvalSplit(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	if binary.BigEndian.Uint64(sum[:8])%100 < CalibrationPercent {
		return SplitCalibration
	}
	return SplitHeldOut
}

// Validate checks a manifest: unique trial IDs, seeds, runs (what a run is a copy of
// included) and assessments, a
// recorded split that matches its seed, labels a fault trial needs, what a field
// trial's label rests on, and that no
// calibration trial is compared with a held-out one's run.
func (m EvalManifest) Validate() error {
	if m.Schema != EvalManifestSchema && m.Schema != EvalManifestSchemaV1 {
		return fmt.Errorf("manifest schema must be %s or %s", EvalManifestSchema, EvalManifestSchemaV1)
	}
	known := map[string]bool{}
	for _, s := range signatures.All() {
		known[s.Name] = true
	}
	ids, seeds, runs, files := map[string]bool{}, map[string]bool{}, map[string]string{}, map[string]string{}
	heldOut := m.HeldOutRuns()
	for _, t := range m.Trials {
		signaturesExpected := t.ExpectedSignature != "" || len(t.ExpectedSignatures) > 0
		if err := t.checkExpected(m.Schema, known); err != nil {
			return fmt.Errorf("trial %s: %w", t.ID, err)
		}
		if err := errors.Join(t.checkContext(m.Schema), t.checkEvidence(m.Schema), t.checkField()); err != nil {
			return fmt.Errorf("trial %s: %w", t.ID, err)
		}
		for _, run := range t.incidentRuns() {
			if other, taken := runs[run]; taken {
				return fmt.Errorf("trial %s: run %s is another trial's, or what it is a copy of: %s's", t.ID, run, other)
			}
			runs[run] = t.ID
		}
		switch {
		case t.ID == "" || ids[t.ID]:
			return fmt.Errorf("trial %q: missing or duplicate ID", t.ID)
		case t.Seed == "" || seeds[t.Seed]:
			return fmt.Errorf("trial %s: missing or duplicate seed", t.ID)
		case t.Split != "" && t.Split != EvalSplit(t.Seed):
			return fmt.Errorf("trial %s: recorded split %s differs from its seed's %s", t.ID, t.Split, EvalSplit(t.Seed))
		case t.Class == "" || t.Assessment == "":
			return fmt.Errorf("trial %s: class and assessment are required", t.ID)
		case files[path.Clean(t.Assessment)] != "":
			return fmt.Errorf("trial %s: assessment %s is trial %s's", t.ID, t.Assessment, files[path.Clean(t.Assessment)])
		case EvalSplit(t.Seed) == SplitCalibration && heldOut[t.BaselineRunID] != "":
			return fmt.Errorf("trial %s calibrates, and its baseline %s is the run of held-out trial %s", t.ID, t.BaselineRunID, heldOut[t.BaselineRunID])
		case t.Class == HealthyClass && signaturesExpected:
			return fmt.Errorf("trial %s: a healthy control expects no signature", t.ID)
		case t.Case != "" && !evalCases[t.Case]:
			return fmt.Errorf("trial %s: unknown case %q", t.ID, t.Case)
		case t.ExpectedOutcome != "" && t.ExpectedOutcome != OutcomeSupported && t.ExpectedOutcome != OutcomeInsufficientEvidence && t.ExpectedOutcome != OutcomeNoSupportedHypothesis:
			return fmt.Errorf("trial %s: unknown expected outcome %q", t.ID, t.ExpectedOutcome)
		case t.ExpectedValidity != "" && t.ExpectedValidity != ValidityValid && t.ExpectedValidity != ValidityUnknown && t.ExpectedValidity != ValiditySuspect && t.ExpectedValidity != ValidityInvalid:
			return fmt.Errorf("trial %s: unknown expected validity %q", t.ID, t.ExpectedValidity)
		case t.Class != HealthyClass && (t.FaultStart == nil || !signaturesExpected && t.ExpectedOutcome == "" && t.ExpectedValidity == ""):
			return fmt.Errorf("trial %s: a fault trial needs a fault start and an expected signature, outcome or validity", t.ID)
		}
		ids[t.ID], seeds[t.Seed], files[path.Clean(t.Assessment)] = true, true, t.ID
	}
	return nil
}

// TrialsIn returns the trials of a split, in ID order. Calibration tooling
// asks for SplitCalibration only, so held-out labels never reach it.
func (m EvalManifest) TrialsIn(split string) []EvalTrial {
	var out []EvalTrial
	for _, t := range m.Trials {
		if split == SplitAll || EvalSplit(t.Seed) == split {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Rate is a proportion with its Wilson 95% interval.
type Rate struct {
	Successes int     `json:"successes"`
	Total     int     `json:"total"`
	Value     float64 `json:"value"`
	Low       float64 `json:"low"`
	High      float64 `json:"high"`
}

// NewRate computes a proportion's Wilson score interval at 95%.
func NewRate(successes, total int) Rate {
	r := Rate{Successes: successes, Total: total}
	if total == 0 {
		return r
	}
	const z = 1.959963984540054
	n, p := float64(total), float64(successes)/float64(total)
	denominator := 1 + z*z/n
	center := (p + z*z/(2*n)) / denominator
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / denominator
	r.Value, r.Low, r.High = round6(p), round6(math.Max(0, center-half)), round6(math.Min(1, center+half))
	return r
}

// optionalRate is NewRate, or nil without anything to take a share of.
func optionalRate(successes, total int) *Rate {
	if total == 0 {
		return nil
	}
	r := NewRate(successes, total)
	return &r
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// CaseScore is how often the trials of one special case got the right
// answer: the expected signature first, outcome or validity verdict.
type CaseScore struct {
	Case    string `json:"case"`
	Correct Rate   `json:"correct"`
}

// BarResult is one release bar against its measured value, absent when there was
// nothing to measure.
type BarResult struct {
	Name  string   `json:"name"`
	Bar   string   `json:"bar"`
	Value *float64 `json:"value,omitempty"`
	// Rate is what was counted, with its 95% interval: none wrong in 70 trials
	// still allows a true rate of 5%.
	Rate *Rate `json:"rate,omitempty"`
	Met  bool  `json:"met"`
}

// EvalMeasures are what is measured of a set of trials. A rate is absent when
// there was nothing to take it of.
type EvalMeasures struct {
	Trials          int `json:"trials"`
	FaultTrials     int `json:"fault_trials"`
	HealthyControls int `json:"healthy_controls"`
	// Top1 counts fault trials whose first hypothesis is an expected root, and
	// Top3 those with one within the first three. Where all of n roots must be
	// found, Top3 needs every one within the first n+2.
	Top1 *Rate `json:"top1,omitempty"`
	Top3 *Rate `json:"top3,omitempty"`
	// Precision is how often a supported outcome's first hypothesis is an
	// expected root, controls and trials that expect no hypothesis included.
	// Trials whose label does not say what is right (Reliability.Unlabelled)
	// are left out.
	Precision *Rate `json:"precision,omitempty"`
	// UnsupportedHighConfidence counts trials with a high-confidence
	// hypothesis that is wrong: any on a healthy control, or on a fault trial a
	// signature it does not expect, as a root or a consequence. A trial that lists
	// none but lost hypotheses to a size limit is left out: it may have had one.
	// So is one whose label does not say what is right, as for Precision.
	UnsupportedHighConfidence *Rate `json:"unsupported_high_confidence,omitempty"`
	// FalseAttribution counts healthy controls with any supported hypothesis.
	FalseAttribution *Rate `json:"false_attribution,omitempty"`
	// Abstention counts fault trials expecting a signature that got no
	// supported hypothesis.
	Abstention *Rate `json:"abstention,omitempty"`
	// OutcomeAgreement and ValidityAgreement count trials whose assessment
	// reached the outcome or validity verdict they expected.
	OutcomeAgreement  *Rate `json:"outcome_agreement,omitempty"`
	ValidityAgreement *Rate `json:"validity_agreement,omitempty"`
	// OnsetWithinTolerance counts top-1 recoveries whose earliest cause
	// began within OnsetTolerance of the fault.
	OnsetWithinTolerance    *Rate    `json:"onset_within_tolerance,omitempty"`
	OnsetErrorMedianSeconds *float64 `json:"onset_error_median_s,omitempty"`
	OnsetErrorP90Seconds    *float64 `json:"onset_error_p90_s,omitempty"`
	// FalseOnsets and MissedOnsets judge detection alone, whatever was made of
	// what it found. DetectionUnscorable are the trials left out of them.
	FalseOnsets         FalseOnsets  `json:"false_onsets"`
	MissedOnsets        MissedOnsets `json:"missed_onsets"`
	DetectionUnscorable int          `json:"detection_unscorable"`
	// HypothesesCut are the trials whose assessment lost hypotheses to a size
	// limit. What it does not list cannot be told from what was never concluded.
	HypothesesCut int `json:"hypotheses_cut"`
}

// GroupScore is what is measured of the trials of one class, provider or origin.
type GroupScore struct {
	Name string `json:"name"`
	EvalMeasures
}

// MultiFault is how well several faults at once are told apart, and what follows
// from a fault from the fault. Trials where any root will do, and those with
// hypotheses cut, are left out.
type MultiFault struct {
	// Trials have two roots or more, all to be found. FaultRecall and RootPrecision
	// are of these: one fault with its consequences has nothing to be told apart.
	Trials int `json:"trials"`
	// FaultRecall is the share of their n roots found within the first n+2.
	FaultRecall *Rate `json:"fault_recall,omitempty"`
	// RootPrecision is the share of the hypotheses that follow from no other
	// that are an expected root.
	RootPrecision *Rate `json:"root_precision,omitempty"`
	// SecondaryTrials expect two signatures or more, consequences included, and
	// SecondaryAccuracy is of these.
	SecondaryTrials int `json:"secondary_trials"`
	// SecondaryAccuracy is, of the hypotheses said to follow from another or
	// expected to, the share that are both: an expected consequence that leads
	// back to an expected root.
	SecondaryAccuracy *Rate `json:"secondary_accuracy,omitempty"`
}

// EvalScores is a harness run's result. Identical manifests and
// assessments always give identical scores.
type EvalScores struct {
	Schema string `json:"schema"`
	Split  string `json:"split"`
	// Engines are the versions the controlled trials' assessments came from.
	Engines []string `json:"engines"`
	// The measures, and all that follows but PerOrigin, are of the controlled
	// trials.
	EvalMeasures
	MultiFault MultiFault `json:"multi_fault"`
	// OtherEvidence are the trials whose assessment read other things beside the
	// archives than the one they were recorded with (EvalReadBeside): a difference of
	// their scores need not be the engine's.
	OtherEvidence int `json:"other_evidence"`
	// PerClass has the healthy controls as a class. A trial with several
	// providers counts in each of theirs, so those rows do not add up.
	PerClass    []GroupScore `json:"per_class"`
	PerProvider []GroupScore `json:"per_provider"`
	PerOrigin   []GroupScore `json:"per_origin"`
	PerCase     []CaseScore  `json:"per_case"`
	// Reliability is how far a trial's first hypothesis can be believed.
	Reliability Reliability `json:"reliability"`
	Bars        []BarResult `json:"bars"`
	// CorpusReady says whether the whole corpus, not only the scored split,
	// meets the plan's minimums. Gaps say what is short of them, and then what
	// the scored split had nothing to measure by, which does not count against
	// it.
	CorpusReady bool     `json:"corpus_ready"`
	Gaps        []string `json:"gaps"`
}

// evalTally adds up EvalMeasures.
type evalTally struct {
	EvalMeasures
	signatureTrials, top1, top3, wrongHigh, attributed, abstained, onsetOK int
	outcomeTrials, outcomeAgreed, validityTrials, validityAgreed           int
	supported, right, highUnknown, highUnlabelled                          int
	onsetErrors                                                            []float64
	detection                                                              detectionTally
}

func (c *evalTally) measures() EvalMeasures {
	m := c.EvalMeasures
	m.Top1, m.Top3 = optionalRate(c.top1, c.signatureTrials), optionalRate(c.top3, c.signatureTrials)
	m.Precision = optionalRate(c.right, c.supported)
	m.UnsupportedHighConfidence = optionalRate(c.wrongHigh, m.Trials-c.highUnknown-c.highUnlabelled)
	m.FalseAttribution = optionalRate(c.attributed, m.HealthyControls)
	m.Abstention = optionalRate(c.abstained, c.signatureTrials)
	m.OutcomeAgreement, m.ValidityAgreement = optionalRate(c.outcomeAgreed, c.outcomeTrials), optionalRate(c.validityAgreed, c.validityTrials)
	m.OnsetWithinTolerance = optionalRate(c.onsetOK, c.top1)
	if len(c.onsetErrors) > 0 {
		median, p90 := quantile(c.onsetErrors, 0.5), quantile(c.onsetErrors, 0.9)
		m.OnsetErrorMedianSeconds, m.OnsetErrorP90Seconds = &median, &p90
	}
	m.FalseOnsets, m.MissedOnsets, m.DetectionUnscorable = c.detection.falseOnsets(), c.detection.missedOnsets(), c.detection.unscorable
	return m
}

// judgedTrial is a trial with its assessment's hypotheses against its label.
type judgedTrial struct {
	EvalTrial
	a      Assessment
	ranked []Hypothesis
	roots  []EvalSignature
	labels []EvalSignature
	// found is how many of the roots came early enough, and first the one the
	// first hypothesis names, or nil.
	found int
	first *EvalSignature
}

func judgeTrial(t EvalTrial, a Assessment) judgedTrial {
	j := judgedTrial{EvalTrial: t, a: a, ranked: slices.Clone(a.Hypotheses), roots: t.expected(EvalRoleRoot)}
	sort.SliceStable(j.ranked, func(x, y int) bool { return j.ranked[x].Rank < j.ranked[y].Rank })
	j.labels = slices.Concat(j.roots, t.expected(EvalRoleConsequence))
	j.found, j.first = rootsWithin(j.ranked, j.roots, t.ExpectedMatch)
	return j
}

// expects reports whether the trial expects a hypothesis, as a root or a
// consequence.
func (j judgedTrial) expects(h Hypothesis) bool { return recoversAny(j.labels, h) }

// within reports whether as many roots as must be were found.
func (j judgedTrial) within() bool {
	if j.ExpectedMatch == EvalMatchAny {
		return j.found > 0
	}
	return j.found == len(j.roots)
}

// correct reports whether the trial got its right answer: the expected root
// first, outcome and validity verdict.
func (j judgedTrial) correct() bool {
	return (len(j.roots) == 0 || j.first != nil) &&
		(j.ExpectedOutcome == "" || j.a.Outcome == j.ExpectedOutcome) &&
		(j.ExpectedValidity == "" || j.a.Validity.Verdict == j.ExpectedValidity)
}

func (c *evalTally) add(j judgedTrial) {
	c.Trials++
	c.detection.add(j.EvalTrial, j.a)
	if j.a.HypothesesCut > 0 {
		c.HypothesesCut++
	}
	switch {
	case !j.saysWhatIsRight():
		c.highUnlabelled++
	case slices.ContainsFunc(j.ranked, func(h Hypothesis) bool { return h.Confidence == ConfidenceHigh && !j.expects(h) }):
		c.wrongHigh++
	case j.a.HypothesesCut > 0:
		c.highUnknown++
	}
	if j.a.Outcome == OutcomeSupported && j.saysWhatIsRight() {
		c.supported++
		if j.first != nil {
			c.right++
		}
	}
	if j.ExpectedOutcome != "" {
		c.outcomeTrials++
		if j.a.Outcome == j.ExpectedOutcome {
			c.outcomeAgreed++
		}
	}
	if j.ExpectedValidity != "" {
		c.validityTrials++
		if j.a.Validity.Verdict == j.ExpectedValidity {
			c.validityAgreed++
		}
	}
	if j.Class == HealthyClass {
		c.HealthyControls++
		if j.a.Outcome == OutcomeSupported {
			c.attributed++
		}
		return
	}
	c.FaultTrials++
	if len(j.roots) == 0 {
		return
	}
	c.signatureTrials++
	if j.a.Outcome != OutcomeSupported {
		c.abstained++
	}
	if j.within() {
		c.top3++
	}
	if j.first == nil {
		return
	}
	c.top1++
	if onset, ok := earliestCause(j.a, j.ranked[0]); ok {
		err := math.Abs(onset.Sub(*j.first.FaultStart).Seconds())
		c.onsetErrors = append(c.onsetErrors, err)
		if err <= OnsetTolerance.Seconds() {
			c.onsetOK++
		}
	}
}

// multiFaultTally adds up a MultiFault.
type multiFaultTally struct {
	trials, roots, found, listedRoots, rightRoots, secondaryTrials, secondary, rightSecondary int
}

func (m *multiFaultTally) add(j judgedTrial) {
	if len(j.labels) < 2 || j.ExpectedMatch == EvalMatchAny || j.a.HypothesesCut > 0 {
		return
	}
	m.secondaryTrials++
	several := len(j.roots) >= 2
	if several {
		m.trials++
		m.roots, m.found = m.roots+len(j.roots), m.found+j.found
	}
	byID := map[string]Hypothesis{}
	for _, h := range j.ranked {
		byID[h.ID] = h
	}
	for _, h := range j.ranked {
		root := recoversAny(j.roots, h)
		if several && h.SecondaryTo == "" {
			m.listedRoots++
			if root {
				m.rightRoots++
			}
		}
		consequence := recoversAny(j.expected(EvalRoleConsequence), h)
		if h.SecondaryTo == "" && (root || !consequence) {
			continue
		}
		m.secondary++
		if consequence && leadsBack(h, byID, j.roots) {
			m.rightSecondary++
		}
	}
}

// leadsBack reports whether one of the hypotheses that one follows from, however
// far back, is an expected root.
func leadsBack(h Hypothesis, byID map[string]Hypothesis, roots []EvalSignature) bool {
	for range byID {
		up, ok := byID[h.SecondaryTo]
		if !ok {
			return false
		}
		if recoversAny(roots, up) {
			return true
		}
		h = up
	}
	return false
}

func (m multiFaultTally) measures() MultiFault {
	return MultiFault{Trials: m.trials, FaultRecall: optionalRate(m.found, m.roots), RootPrecision: optionalRate(m.rightRoots, m.listedRoots), SecondaryTrials: m.secondaryTrials, SecondaryAccuracy: optionalRate(m.rightSecondary, m.secondary)}
}

// ScoreEvaluation scores a split's assessments against their labels.
func ScoreEvaluation(manifest EvalManifest, assessments map[string]Assessment, split string) (EvalScores, error) {
	if split != SplitCalibration && split != SplitHeldOut && split != SplitAll {
		return EvalScores{}, errors.New("split must be calibration, held_out or all")
	}
	if err := manifest.Validate(); err != nil {
		return EvalScores{}, err
	}
	scores := EvalScores{Schema: EvalScoresSchema, Split: split, PerCase: []CaseScore{}, Gaps: manifest.CorpusGaps()}
	classes, providers, origins := map[string]*evalTally{}, map[string]*evalTally{}, map[string]*evalTally{}
	cases := map[string]*struct{ correct, total int }{}
	var all evalTally
	var several multiFaultTally
	var firsts, listed []believed
	unlabelled := 0
	engines := map[string]bool{}
	for _, t := range manifest.TrialsIn(split) {
		a, ok := assessments[t.ID]
		if !ok {
			return EvalScores{}, fmt.Errorf("trial %s has no assessment", t.ID)
		}
		j := judgeTrial(t, a)
		tallyOf(origins, t.origin()).add(j)
		if t.origin() != OriginControlled {
			continue
		}
		engines[a.Inputs.Engine] = true
		all.add(j)
		several.add(j)
		if t.ReadBeside != nil && *t.ReadBeside != ReadBesideOf(a.Inputs) {
			scores.OtherEvidence++
		}
		tallyOf(classes, t.Class).add(j)
		for _, name := range t.Providers {
			tallyOf(providers, name).add(j)
		}
		switch {
		case len(j.ranked) == 0:
		case t.saysWhatIsRight():
			for _, h := range j.ranked {
				if a.HypothesesCut == 0 {
					listed = append(listed, believed{h, j.expects(h)})
				}
			}
			firsts = append(firsts, believed{j.ranked[0], j.expects(j.ranked[0])})
		default:
			unlabelled++
		}
		if t.Case != "" && t.Class != HealthyClass {
			c := tallyOf(cases, t.Case)
			c.total++
			if j.correct() {
				c.correct++
			}
		}
	}
	scores.EvalMeasures, scores.MultiFault = all.measures(), several.measures()
	scores.PerClass, scores.PerProvider, scores.PerOrigin = groupScores(classes), groupScores(providers), groupScores(origins)
	for _, name := range sortedKeys(cases) {
		scores.PerCase = append(scores.PerCase, CaseScore{Case: name, Correct: NewRate(cases[name].correct, cases[name].total)})
	}
	scores.Reliability = reliabilityOf(firsts, listed, unlabelled)
	scores.Engines = sortedKeys(engines)
	bar := func(name, bar string, rate *Rate, met func(float64) bool) BarResult {
		if rate == nil {
			return BarResult{Name: name, Bar: bar}
		}
		return BarResult{Name: name, Bar: bar, Value: &rate.Value, Rate: rate, Met: met(rate.Value)}
	}
	wrongHigh := float64(all.wrongHigh)
	scores.Bars = []BarResult{
		bar("top1_recovery", ">= 0.80", scores.Top1, func(v float64) bool { return v >= BarTop1 }),
		bar("top3_recovery", ">= 0.90", scores.Top3, func(v float64) bool { return v >= BarTop3 }),
		{Name: "unsupported_high_confidence", Bar: "0", Value: &wrongHigh, Rate: scores.UnsupportedHighConfidence, Met: scores.UnsupportedHighConfidence != nil && all.wrongHigh == 0 && all.highUnknown == 0},
		bar("false_attribution", "<= 0.05", scores.FalseAttribution, func(v float64) bool { return v <= BarFalseAttribution }),
	}
	if len(scores.Engines) > 1 {
		scores.Gaps = append(scores.Gaps, "assessments came from more than one engine version")
	}
	if all.HypothesesCut > 0 {
		scores.Gaps = append(scores.Gaps, fmt.Sprintf("the assessments of %d of %d trials lost hypotheses to a size limit, and a wrong one may be among them: save the whole analysis, not a bundle", all.HypothesesCut, scores.Trials))
	}
	scores.CorpusReady = len(scores.Gaps) == 0
	scores.Gaps = append(scores.Gaps, scores.unmeasured()...)
	return scores, nil
}

// tallyOf is the tally of a name, begun when it is new.
func tallyOf[T any](of map[string]*T, name string) *T {
	if of[name] == nil {
		of[name] = new(T)
	}
	return of[name]
}

func groupScores(of map[string]*evalTally) []GroupScore {
	out := []GroupScore{}
	for _, name := range sortedKeys(of) {
		out = append(out, GroupScore{Name: name, EvalMeasures: of[name].measures()})
	}
	return out
}

// unmeasured says which measures had nothing to be taken of.
func (s EvalScores) unmeasured() []string {
	var out []string
	for _, m := range []struct {
		name    string
		missing bool
		lacks   string
	}{
		{"top1, top3 and abstention", s.Top1 == nil, "no trial expects a signature"},
		{"precision", s.Precision == nil, "no outcome was supported"},
		{"unsupported_high_confidence", s.UnsupportedHighConfidence == nil, "no trials"},
		{"false_attribution", s.FalseAttribution == nil, "no healthy controls"},
		{"outcome_agreement", s.OutcomeAgreement == nil, "no trial expects an outcome"},
		{"validity_agreement", s.ValidityAgreement == nil, "no trial expects a validity verdict"},
		{"onset_within_tolerance", s.OnsetWithinTolerance == nil, "no root was ranked first"},
		{"false_onsets on symptoms", s.FalseOnsets.Symptom == nil, "no time without a fault was judged"},
		{"false_onsets on causes", s.FalseOnsets.Cause == nil, "no time without a fault was judged"},
		{"false_onsets on healthy_controls", s.FalseOnsets.HealthyControls == nil, "no time was judged"},
		{"false_onsets before_fault", s.FalseOnsets.BeforeFault == nil, "no time was judged"},
		{"missed_onsets of symptoms", s.MissedOnsets.Symptom == nil, "no scorable trial names a target"},
		{"missed_onsets of causes", s.MissedOnsets.Cause == nil, "no scorable trial names a target"},
		{"multi_fault fault_recall", s.MultiFault.FaultRecall == nil, "no trial has several roots that all have to be found"},
		{"multi_fault root_precision", s.MultiFault.RootPrecision == nil, "no such trial got a hypothesis"},
		{"multi_fault secondary_accuracy", s.MultiFault.SecondaryAccuracy == nil, "no hypothesis followed from another or should have"},
		{"per_provider", len(s.PerProvider) == 0, "no trial names a provider"},
	} {
		if m.missing {
			out = append(out, "not measured: "+m.name+" ("+m.lacks+")")
		}
	}
	if s.OtherEvidence > 0 {
		out = append(out, fmt.Sprintf("%d of %d trials were replayed with other providers' answers or decisions than they were recorded with: a difference of their scores need not be the engine's", s.OtherEvidence, s.Trials))
	}
	if s.DetectionUnscorable > 0 {
		out = append(out, fmt.Sprintf("detection was not scored on %d of %d trials, whose assessments were cut or do not say how long they judged", s.DetectionUnscorable, s.Trials))
	}
	return out
}

// CorpusGaps compares the whole corpus, both splits, with the plan's
// minimums.
func (m EvalManifest) CorpusGaps() []string {
	gaps := []string{}
	perClass := map[string]int{}
	controls, unpinned, unplaced, unplacedConsequence, untargeted := 0, 0, 0, 0, 0
	cases := map[string]bool{}
	for _, t := range m.Trials {
		if t.origin() != OriginControlled {
			continue
		}
		switch {
		case t.Class == HealthyClass:
			controls++
		case len(t.expected(EvalRoleRoot)) > 0:
			perClass[t.Class]++
			if slices.ContainsFunc(t.expected(EvalRoleRoot), func(s EvalSignature) bool { return s.TargetEntity == "" }) {
				unplaced++
			}
			if slices.ContainsFunc(t.expected(EvalRoleConsequence), func(s EvalSignature) bool { return s.TargetEntity == "" }) {
				unplacedConsequence++
			}
			if len(t.targetsOf(RoleSymptom)) == 0 {
				untargeted++
			}
		}
		// A control's case is not scored.
		if t.Case != "" && t.Class != HealthyClass {
			cases[t.Case] = true
		}
		if t.EvidenceDigest == "" || t.BaselineRunID != "" && t.BaselineEvidenceDigest == "" {
			unpinned++
		}
	}
	if unpinned > 0 {
		gaps = append(gaps, fmt.Sprintf("%d trials without a pinned evidence digest", unpinned))
	}
	if unplaced > 0 {
		gaps = append(gaps, fmt.Sprintf("%d fault trials expect a root without a target_entity: a cause put in the wrong place would count as right", unplaced))
	}
	if unplacedConsequence > 0 {
		gaps = append(gaps, fmt.Sprintf("%d fault trials expect a consequence without a target_entity: a confident cause in the wrong place would count as no wrong one", unplacedConsequence))
	}
	if untargeted > 0 {
		gaps = append(gaps, fmt.Sprintf("%d fault trials without a symptom in targets: a change that was missed cannot be told, and nothing can be calibrated", untargeted))
	}
	for _, name := range sortedKeys(perClass) {
		if perClass[name] < MinTrialsPerClass {
			gaps = append(gaps, fmt.Sprintf("class %s has %d trials, fewer than %d", name, perClass[name], MinTrialsPerClass))
		}
	}
	if len(perClass) < MinFaultClasses {
		gaps = append(gaps, fmt.Sprintf("%d fault classes, fewer than %d", len(perClass), MinFaultClasses))
	}
	if controls < MinHealthyControls {
		gaps = append(gaps, fmt.Sprintf("%d healthy controls, fewer than %d", controls, MinHealthyControls))
	}
	for _, name := range sortedKeys(evalCases) {
		if !cases[name] {
			gaps = append(gaps, "no "+name+" trials")
		}
	}
	return gaps
}

// rootsWithin counts the roots the ranked hypotheses find early enough: within
// the first three where any will do, else within the first n+2 for n. first is
// the root the first hypothesis names, or nil.
func rootsWithin(ranked []Hypothesis, roots []EvalSignature, match string) (found int, first *EvalSignature) {
	depth := len(roots) + 2
	if match == EvalMatchAny {
		depth = 3
	}
	for i := range roots {
		at := slices.IndexFunc(ranked, func(h Hypothesis) bool { return recovers(roots[i], h) })
		if at >= 0 && at < depth {
			found++
		}
		if at == 0 && first == nil {
			first = &roots[i]
		}
	}
	return found, first
}

func recoversAny(expected []EvalSignature, h Hypothesis) bool {
	return slices.ContainsFunc(expected, func(s EvalSignature) bool { return recovers(s, h) })
}

// recovers reports whether a hypothesis names an expected signature, about the
// target entity when there is one. A target matches a node ID exactly or the
// entity ID that ends it.
func recovers(s EvalSignature, h Hypothesis) bool {
	if h.Signature != s.Signature {
		return false
	}
	return s.TargetEntity == "" || slices.ContainsFunc(h.Nodes, func(node string) bool { return IsEntity(node, s.TargetEntity) })
}

// earliestCause is the earliest onset among the anomalies a hypothesis's
// chain starts from, those of the hypothesis it follows from left out.
func earliestCause(a Assessment, h Hypothesis) (time.Time, bool) {
	onsets := make(map[string]time.Time, len(a.Anomalies))
	for _, anomaly := range a.Anomalies {
		onsets[anomaly.ID] = anomaly.Onset
	}
	var earliest time.Time
	for _, step := range h.Chain {
		if onset, ok := onsets[step.From]; ok && step.Relation != RelationLeadsTo && (earliest.IsZero() || onset.Before(earliest)) {
			earliest = onset
		}
	}
	return earliest, !earliest.IsZero()
}

// quantile is the nearest-rank quantile, or 0 without values.
func quantile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	sort.Float64s(sorted)
	index := int(math.Ceil(q*float64(len(sorted)))) - 1
	return sorted[max(0, min(index, len(sorted)-1))]
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
