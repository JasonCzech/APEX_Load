package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/archivecontract"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

const rcaTrialUsage = `Usage:
  apexctl rca trial plan --plan FILE
  apexctl rca trial add --corpus DIR --plan FILE --trial ID --run RUN_ID
      --journal FILE [--timeout DURATION]
  apexctl rca trial candidates --project ID --out FILE
  apexctl rca trial promote --corpus DIR --candidates FILE --promotion FILE
      [--timeout DURATION]

plan checks a trial plan (apexload.rca_trial_plan.v1) and prints its trials, in
the order they are to be run, and as gaps what a corpus of them would lack. add records one finished run as a trial: it
takes the labels from the plan and from the lab's fault journal, waits for the
run's final archive, has it analyzed, and appends the trial, with the digest of
the evidence the analysis read, to the corpus manifest. Nothing the analysis
says becomes a label. Adding a trial that is already recorded with the same run
changes nothing.

candidates writes what the project's analysts say its runs' causes were to a new
file, each with what it lacks to be a trial. They are not trials: the file is
refused in a corpus. It can name customers' systems and people, so it is
refused in a Git repository too.

promote records the run of such a candidate as a field trial. It fails, and
names what is missing, unless the promotion file (apexload.rca_trial_promotion.v1)
and the candidates give two reviewers who judged on their own, evidence of the
cause that is not from the analysis, and the fault's start and end; the run's
archive is kept; and none of the names the promotion file lists is left in the
trial or its assessment, nor a reviewer's. Both files are refused in a corpus or a
Git repository. Field trials count toward no release bar.

Common flags: --api URL --api-key KEY --bearer-token TOKEN`

const (
	rcaTrialPlanSchema     = "apexload.rca_trial_plan.v1"
	rcaFaultJournalSchema  = "apexload.rca_fault_journal.v1"
	maxRCAFaultJournalSize = 64 << 20
	maxRCATrialsPerEntry   = 999
	// rcaControlKind is the lab's fault that is none: a control's quiet stretch.
	rcaControlKind = rca.HealthyClass
)

// Why an attempt at a trial may be thrown away. None has to do with what an
// analysis said. A plan names those it allows.
var rcaDiscardReasons = []string{"fault_unverified", "fault_not_cleared", "run_failed", "interrupted"}

var rcaPlanName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// rcaTrialPlan is what is to be collected, and how each trial is labelled.
type rcaTrialPlan struct {
	Schema string `json:"schema"`
	// Seed makes the trials' seeds, and with them their splits and their order.
	Seed           string          `json:"seed"`
	Phases         rcaTrialPhases  `json:"phases_seconds"`
	Attempts       int             `json:"attempts"`
	DiscardReasons []string        `json:"discard_reasons"`
	RunRequest     string          `json:"run_request"`
	Providers      []string        `json:"providers,omitempty"`
	BaselineRunID  string          `json:"baseline_run_id,omitempty"`
	Entries        []rcaTrialEntry `json:"entries"`

	digest string
}

type rcaTrialPhases struct {
	WarmUp   int `json:"warm_up"`
	Steady   int `json:"steady"`
	Fault    int `json:"fault"`
	Recovery int `json:"recovery"`
}

// rcaTrialEntry is a number of trials that are alike.
type rcaTrialEntry struct {
	Name   string            `json:"name"`
	Class  string            `json:"class"`
	Case   string            `json:"case,omitempty"`
	Trials int               `json:"trials"`
	Faults []rcaPlannedFault `json:"faults,omitempty"`
	// Expect is what is right. Without it, that is what the journal says any
	// sound analysis may name.
	Expect        *rcaTrialExpectation `json:"expect,omitempty"`
	Targets       []rca.EvalTarget     `json:"targets,omitempty"`
	RunRequest    string               `json:"run_request,omitempty"`
	Providers     []string             `json:"providers,omitempty"`
	BaselineRunID string               `json:"baseline_run_id,omitempty"`
}

type rcaPlannedFault struct {
	Kind string         `json:"kind"`
	Set  map[string]int `json:"set,omitempty"`
	// TargetEntity is what the signatures the journal suggests have to be about.
	TargetEntity string `json:"target_entity,omitempty"`
	// Unfelt is of a fault that is to be there without any client noticing it,
	// beside the one that is the cause.
	Unfelt bool `json:"unfelt,omitempty"`
}

type rcaTrialExpectation struct {
	Signatures []rcaExpectedSignature `json:"signatures,omitempty"`
	Match      string                 `json:"match,omitempty"`
	Outcome    string                 `json:"outcome,omitempty"`
	Validity   string                 `json:"validity,omitempty"`
}

type rcaExpectedSignature struct {
	Signature    string `json:"signature"`
	TargetEntity string `json:"target_entity,omitempty"`
	Role         string `json:"role"`
	// Fault is the kind of the planned fault it belongs to, for its start.
	Fault string `json:"fault,omitempty"`
}

// rcaPlannedTrial is one trial of a plan.
type rcaPlannedTrial struct {
	ID         string            `json:"id"`
	Seed       string            `json:"seed"`
	Split      string            `json:"split"`
	Class      string            `json:"class"`
	Faults     []rcaPlannedFault `json:"faults"`
	RunRequest string            `json:"run_request"`

	entry *rcaTrialEntry
	at    float64
}

// rcaPlannedTrials is what the collector works through.
type rcaPlannedTrials struct {
	Schema         string            `json:"schema"`
	PlanSHA256     string            `json:"plan_sha256"`
	Phases         rcaTrialPhases    `json:"phases_seconds"`
	Attempts       int               `json:"attempts"`
	DiscardReasons []string          `json:"discard_reasons"`
	Trials         []rcaPlannedTrial `json:"trials"`
	// Gaps are what the corpus would be short of with all of them recorded.
	Gaps []string `json:"gaps"`
}

// rcaFaultJournal is what scripts/rca-lab writes; its README has the fields.
type rcaFaultJournal struct {
	Schema string             `json:"schema"`
	Lab    string             `json:"lab"`
	Faults []rcaJournalledOne `json:"faults"`
}

type rcaJournalledOne struct {
	ID                 string         `json:"id"`
	Kind               string         `json:"kind"`
	Target             string         `json:"target"`
	Parameters         map[string]int `json:"parameters"`
	ExpectedSignatures []string       `json:"expected_signatures"`
	// ExpectedConsequences are what the fault may bring about besides, and where.
	ExpectedConsequences []rcaJournalledConsequence `json:"expected_consequences"`
	AppliedAt            time.Time                  `json:"applied_at"`
	ClearedAt            *time.Time                 `json:"cleared_at"`
	Verified             bool                       `json:"verified"`
	ClearVerified        bool                       `json:"clear_verified"`
}

// rcaJournalledConsequence is a signature and what it has to be about: without a
// place, a confident cause anywhere would count as right.
type rcaJournalledConsequence struct {
	Signature    string `json:"signature"`
	TargetEntity string `json:"target_entity"`
}

func executeRCATrialCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := fmt.Fprintln(out, rcaTrialUsage)
		return err
	}
	verb := args[0]
	if verb == "candidates" {
		return executeRCATrialCandidates(ctx, args[1:], out)
	}
	if verb == "promote" {
		return executeRCATrialPromote(ctx, args[1:], out)
	}
	flags := newAnalysisCLIFlags("rca trial " + verb)
	planFile := flags.set.String("plan", "", "trial plan")
	var corpus, trialID, runID, journalFile string
	timeout := 30 * time.Minute
	switch verb {
	case "plan":
	case "add":
		flags.set.StringVar(&corpus, "corpus", "", "corpus directory holding manifest.json")
		flags.set.StringVar(&trialID, "trial", "", "the trial's ID in the plan")
		flags.set.StringVar(&runID, "run", "", "the finished run")
		flags.set.StringVar(&journalFile, "journal", "", "the lab's fault journal")
		flags.set.DurationVar(&timeout, "timeout", timeout, "how long the run, its archive and its analysis may take to settle")
	default:
		return fmt.Errorf("unknown rca trial command %q (plan, add, candidates or promote)", verb)
	}
	if done, err := flags.parse(args[1:], rcaTrialUsage, out); done || err != nil {
		return err
	}
	if *planFile == "" || verb == "add" && (corpus == "" || trialID == "" || runID == "" || journalFile == "") {
		return errors.New(rcaTrialUsage)
	}
	plan, err := readRCATrialPlan(*planFile)
	if err != nil {
		return err
	}
	if verb == "plan" {
		gaps, err := plan.corpusGaps()
		if err != nil {
			return err
		}
		data, err := json.Marshal(rcaPlannedTrials{Schema: "apexload.rca_planned_trials.v1", PlanSHA256: plan.digest, Phases: plan.Phases,
			Attempts: plan.Attempts, DiscardReasons: plan.DiscardReasons, Trials: plan.trials(), Gaps: gaps})
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "plan")
	}
	client, err := flags.client()
	if err != nil {
		return err
	}
	client.Client.Timeout = rcaTrialRequestTimeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	added, trial, err := addRCATrial(ctx, client, corpus, plan, trialID, runID, journalFile)
	if err != nil {
		return fmt.Errorf("trial %s: %w", trialID, err)
	}
	return writeRCATrial(out, added, trial)
}

func writeRCATrial(out io.Writer, added bool, trial rca.EvalTrial) error {
	data, err := json.Marshal(map[string]any{"added": added, "trial": trial})
	if err != nil {
		return err
	}
	return writeIndentedJSON(out, data, "trial")
}

func decodeStrictly(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

func readRCATrialPlan(path string) (*rcaTrialPlan, error) {
	data, err := readBounded(path, maxRCAEvalManifestBytes)
	if err != nil {
		return nil, err
	}
	plan := &rcaTrialPlan{Attempts: 3}
	if err := decodeStrictly(data, plan); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	plan.digest = hex.EncodeToString(sum[:])
	if err := plan.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return plan, nil
}

func (p *rcaTrialPlan) validate() error {
	switch {
	case p.Schema != rcaTrialPlanSchema:
		return fmt.Errorf("schema must be %s", rcaTrialPlanSchema)
	case strings.TrimSpace(p.Seed) == "" || len(p.Entries) == 0:
		return errors.New("a plan needs a seed and entries")
	case p.Phases.WarmUp <= 0 || p.Phases.Steady <= 0 || p.Phases.Fault <= 0 || p.Phases.Recovery <= 0:
		return errors.New("phases_seconds needs warm_up, steady, fault and recovery, each over 0")
	case p.Attempts < 1:
		return errors.New("attempts must be 1 or more")
	}
	for _, reason := range p.DiscardReasons {
		if !slices.Contains(rcaDiscardReasons, reason) {
			return fmt.Errorf("unknown discard reason %q (%s)", reason, strings.Join(rcaDiscardReasons, ", "))
		}
	}
	names := map[string]bool{}
	for i := range p.Entries {
		e := &p.Entries[i]
		if names[e.Name] || !rcaPlanName.MatchString(e.Name) {
			return fmt.Errorf("entry %q: the name must be its own, of lower-case letters, digits, - and _", e.Name)
		}
		names[e.Name] = true
		if err := p.checkEntry(e); err != nil {
			return fmt.Errorf("entry %s: %w", e.Name, err)
		}
	}
	return nil
}

// checkEntry completes an entry from the plan and finds, before anything is
// run, the labels its trials could not be recorded with.
func (p *rcaTrialPlan) checkEntry(e *rcaTrialEntry) error {
	e.RunRequest = cmp.Or(e.RunRequest, p.RunRequest)
	e.BaselineRunID = cmp.Or(e.BaselineRunID, p.BaselineRunID)
	if e.Providers == nil {
		e.Providers = p.Providers
	}
	healthy := e.Class == rca.HealthyClass
	if healthy && len(e.Faults) == 0 {
		e.Faults = []rcaPlannedFault{{Kind: rcaControlKind}}
	}
	switch {
	case e.Trials < 1 || e.Trials > maxRCATrialsPerEntry:
		return fmt.Errorf("trials must be 1 to %d", maxRCATrialsPerEntry)
	case e.RunRequest == "":
		return errors.New("no run_request")
	case len(e.Faults) == 0:
		return errors.New("no faults")
	case len(e.Faults) > 1 && (e.Expect == nil || len(e.Expect.Signatures) == 0 && e.Expect.Outcome == "" && e.Expect.Validity == ""):
		return errors.New("with several faults, expect must say what is right")
	case e.Expect != nil && slices.ContainsFunc(e.Faults, func(f rcaPlannedFault) bool { return f.TargetEntity != "" }):
		return errors.New("a fault's target_entity is for an entry without expect, whose signatures have their own")
	}
	if !slices.ContainsFunc(e.Faults, func(f rcaPlannedFault) bool { return !f.Unfelt }) {
		return errors.New("unfelt is for a fault beside one that clients feel")
	}
	kinds := map[string]bool{}
	for _, f := range e.Faults {
		if f.Kind == "" || kinds[f.Kind] || healthy != (f.Kind == rcaControlKind) {
			return fmt.Errorf("fault %q: a kind once, and %s for a control alone", f.Kind, rcaControlKind)
		}
		kinds[f.Kind] = true
	}
	trial, err := p.supposed(rcaPlannedTrial{ID: "plan", Seed: "plan", entry: e})
	if err != nil {
		return err
	}
	return rca.EvalManifest{Schema: rca.EvalManifestSchema, Trials: []rca.EvalTrial{trial}}.Validate()
}

// supposed is a planned trial as it would be labelled had its faults gone as
// planned.
func (p *rcaTrialPlan) supposed(planned rcaPlannedTrial) (rca.EvalTrial, error) {
	journal := rcaFaultJournal{Schema: rcaFaultJournalSchema, Lab: "plan"}
	at := time.Unix(0, 0).UTC()
	for _, f := range planned.entry.Faults {
		cleared := at.Add(time.Minute)
		one := rcaJournalledOne{ID: f.Kind, Kind: f.Kind, Parameters: f.Set, AppliedAt: at, ClearedAt: &cleared, Verified: true, ClearVerified: true}
		if planned.entry.Class != rca.HealthyClass {
			// Any the engine has: the journal's own are not known yet.
			one.ExpectedSignatures = []string{"resource_pressure"}
		}
		journal.Faults = append(journal.Faults, one)
	}
	return p.label(planned, planned.ID, journal, at.Add(-time.Second), at.Add(time.Hour))
}

// corpusGaps are what a corpus of the plan's trials alone would be short of, were
// they all recorded.
func (p *rcaTrialPlan) corpusGaps() ([]string, error) {
	manifest := rca.EvalManifest{Schema: rca.EvalManifestSchema}
	for _, planned := range p.trials() {
		trial, err := p.supposed(planned)
		if err != nil {
			return nil, err
		}
		// Recording a trial pins its evidence.
		trial.EvidenceDigest, trial.BaselineEvidenceDigest = p.digest, p.digest
		manifest.Trials = append(manifest.Trials, trial)
	}
	return manifest.CorpusGaps(), nil
}

// trials are the plan's trials in the order to run them. Those of an entry are
// spread evenly over the whole, each at a place in its share the seed decides,
// so that what drifts in the lab falls on every class alike.
func (p *rcaTrialPlan) trials() []rcaPlannedTrial {
	var out []rcaPlannedTrial
	for i := range p.Entries {
		e := &p.Entries[i]
		for n := range e.Trials {
			id := fmt.Sprintf("%s-%03d", e.Name, n+1)
			seed := p.Seed + "/" + id
			sum := sha256.Sum256([]byte("order/" + seed))
			within := float64(binary.BigEndian.Uint64(sum[:8])>>11) / (1 << 53)
			out = append(out, rcaPlannedTrial{ID: id, Seed: seed, Split: rca.EvalSplit(seed), Class: e.Class, Faults: e.Faults, RunRequest: e.RunRequest,
				entry: e, at: (float64(n) + within) / float64(e.Trials)})
		}
	}
	slices.SortFunc(out, func(a, b rcaPlannedTrial) int { return cmp.Or(cmp.Compare(a.at, b.at), strings.Compare(a.ID, b.ID)) })
	return out
}

func readRCAFaultJournal(path string) (rcaFaultJournal, error) {
	var journal rcaFaultJournal
	data, err := readBounded(path, maxRCAFaultJournalSize)
	if err != nil {
		return journal, err
	}
	// It also holds what the probes measured, which is no label.
	if err := json.Unmarshal(data, &journal); err != nil {
		return journal, fmt.Errorf("%s: %w", path, err)
	}
	if journal.Schema != rcaFaultJournalSchema || journal.Lab == "" {
		return journal, fmt.Errorf("%s is not a %s", path, rcaFaultJournalSchema)
	}
	return journal, nil
}

// label makes a trial of a run from the plan and from what the journal says
// happened while it ran: exactly the planned faults, each verified.
func (p *rcaTrialPlan) label(planned rcaPlannedTrial, runID string, journal rcaFaultJournal, started, ended time.Time) (rca.EvalTrial, error) {
	e := planned.entry
	trial := rca.EvalTrial{ID: planned.ID, Seed: planned.Seed, Split: rca.EvalSplit(planned.Seed), Class: e.Class, Case: e.Case, RunID: runID, BaselineRunID: e.BaselineRunID,
		Targets: e.Targets, Providers: e.Providers, Origin: rca.OriginControlled, Assessment: "assessments/" + planned.ID + ".json",
		Lab: &rca.EvalLab{RunID: journal.Lab, PlanSHA256: p.digest}}
	starts := map[string]time.Time{}
	var suggested []rca.EvalSignature
	var consequences []rcaJournalledConsequence
	for _, f := range journal.Faults {
		if !f.AppliedAt.Before(ended) || f.ClearedAt != nil && !f.ClearedAt.After(started) {
			continue
		}
		at := slices.IndexFunc(e.Faults, func(want rcaPlannedFault) bool { return want.Kind == f.Kind })
		_, twice := starts[f.Kind]
		switch {
		case at < 0 || twice:
			return trial, fmt.Errorf("the journal has fault %s (%s) during the run, which the plan does not", f.ID, f.Kind)
		case !f.Verified:
			return trial, fmt.Errorf("fault %s (%s) was not verified", f.ID, f.Kind)
		case f.ClearedAt == nil || !f.ClearVerified:
			return trial, fmt.Errorf("fault %s (%s) was not seen to be gone", f.ID, f.Kind)
		case f.AppliedAt.Before(started) || f.ClearedAt.After(ended):
			return trial, fmt.Errorf("fault %s (%s) was not wholly inside the run", f.ID, f.Kind)
		}
		for name, value := range e.Faults[at].Set {
			if f.Parameters[name] != value {
				return trial, fmt.Errorf("fault %s (%s) had %s=%d, and the plan has %d", f.ID, f.Kind, name, f.Parameters[name], value)
			}
		}
		starts[f.Kind] = f.AppliedAt
		for _, name := range f.ExpectedSignatures {
			suggested = append(suggested, rca.EvalSignature{Signature: name, TargetEntity: e.Faults[at].TargetEntity, Role: rca.EvalRoleRoot})
		}
		consequences = append(consequences, f.ExpectedConsequences...)
		trial.Faults = append(trial.Faults, rca.EvalFault{ID: f.ID, Kind: f.Kind, Target: f.Target, Parameters: f.Parameters, AppliedAt: f.AppliedAt, ClearedAt: *f.ClearedAt, Verified: true, ClearVerified: true})
	}
	for _, want := range e.Faults {
		if _, ok := starts[want.Kind]; !ok {
			return trial, fmt.Errorf("the journal has no fault %s during the run", want.Kind)
		}
	}
	if e.Class != rca.HealthyClass {
		first, last := trial.Faults[0].AppliedAt, trial.Faults[0].ClearedAt
		for _, f := range trial.Faults {
			if f.AppliedAt.Before(first) {
				first = f.AppliedAt
			}
			if f.ClearedAt.After(last) {
				last = f.ClearedAt
			}
		}
		trial.FaultStart, trial.FaultEnd = &first, &last
	}
	if e.Expect == nil {
		trial.ExpectedSignatures = suggested
		if len(suggested) > 1 {
			trial.ExpectedMatch = rca.EvalMatchAny
		}
		return withRCAConsequences(trial, consequences), nil
	}
	trial.ExpectedMatch, trial.ExpectedOutcome, trial.ExpectedValidity = e.Expect.Match, e.Expect.Outcome, e.Expect.Validity
	for _, s := range e.Expect.Signatures {
		expected := rca.EvalSignature{Signature: s.Signature, TargetEntity: s.TargetEntity, Role: s.Role}
		if s.Fault != "" {
			start, ok := starts[s.Fault]
			if !ok {
				return trial, fmt.Errorf("signature %s is of fault %q, which the plan does not have", s.Signature, s.Fault)
			}
			expected.FaultStart = &start
		}
		trial.ExpectedSignatures = append(trial.ExpectedSignatures, expected)
	}
	return withRCAConsequences(trial, consequences), nil
}

// withRCAConsequences adds what the trial's faults are known to bring about,
// which is no wrong conclusion, unless the trial says something of that signature
// there, or anywhere, already. A trial that expects no signature gets none.
func withRCAConsequences(trial rca.EvalTrial, consequences []rcaJournalledConsequence) rca.EvalTrial {
	if len(trial.ExpectedSignatures) == 0 {
		return trial
	}
	for _, c := range consequences {
		if !slices.ContainsFunc(trial.ExpectedSignatures, func(s rca.EvalSignature) bool {
			return s.Signature == c.Signature && (s.TargetEntity == c.TargetEntity || s.TargetEntity == "")
		}) {
			trial.ExpectedSignatures = append(trial.ExpectedSignatures, rca.EvalSignature{Signature: c.Signature, TargetEntity: c.TargetEntity, Role: rca.EvalRoleConsequence})
		}
	}
	return trial
}

// withRCATrial is the manifest with a trial added, or with it already there.
func withRCATrial(manifest rca.EvalManifest, trial rca.EvalTrial) (rca.EvalManifest, bool, error) {
	for _, known := range manifest.Trials {
		if known.ID != trial.ID {
			continue
		}
		if known.RunID != trial.RunID || known.Seed != trial.Seed {
			return manifest, false, fmt.Errorf("already recorded with run %s and seed %q", known.RunID, known.Seed)
		}
		return manifest, false, nil
	}
	// The older schema has nothing this one does not.
	manifest.Schema = rca.EvalManifestSchema
	manifest.Trials = append(slices.Clone(manifest.Trials), trial)
	return manifest, true, manifest.Validate()
}

// addRCATrial records a finished run as a trial. What it says of the run is
// fixed before the run is analyzed.
func addRCATrial(ctx context.Context, client *ApiClient, corpus string, plan *rcaTrialPlan, trialID, runID, journalFile string) (bool, rca.EvalTrial, error) {
	trials := plan.trials()
	at := slices.IndexFunc(trials, func(t rcaPlannedTrial) bool { return t.ID == trialID })
	if at < 0 {
		return false, rca.EvalTrial{}, errors.New("the plan has no such trial")
	}
	manifest, err := readRCAEvalManifest(corpus)
	if err != nil {
		return false, rca.EvalTrial{}, err
	}
	planned := rca.EvalTrial{ID: trialID, Seed: trials[at].Seed, RunID: runID}
	if i := slices.IndexFunc(manifest.Trials, func(t rca.EvalTrial) bool { return t.ID == trialID }); i >= 0 {
		_, _, err := withRCATrial(manifest, planned)
		return false, manifest.Trials[i], err
	}
	started, ended, err := finishedRCARun(ctx, client, runID)
	if err != nil {
		return false, planned, err
	}
	journal, err := readRCAFaultJournal(journalFile)
	if err != nil {
		return false, planned, err
	}
	trial, err := plan.label(trials[at], runID, journal, started, ended)
	if err != nil {
		return false, planned, err
	}
	if _, _, err := withRCATrial(manifest, trial); err != nil {
		return false, trial, err
	}
	return recordRCATrial(ctx, client, corpus, trial, func(analysis rcaTrialAnalysis) ([]byte, error) { return analysis.body, nil })
}

// recordRCATrial has a labelled trial's run analyzed, saves what assessmentOf
// makes of the analysis and adds the trial to the manifest.
func recordRCATrial(ctx context.Context, client *ApiClient, corpus string, trial rca.EvalTrial, assessmentOf func(rcaTrialAnalysis) ([]byte, error)) (bool, rca.EvalTrial, error) {
	analysis, err := settledRCAAnalysis(ctx, client, trial.RunID, trial.BaselineRunID)
	if err != nil {
		return false, trial, err
	}
	// The run's evidence, and the baseline the controller compared it with when
	// the plan names none. A replay is held to both.
	trial.EvidenceDigest, trial.BaselineRunID, trial.BaselineEvidenceDigest = analysis.Inputs.Archive, analysis.Request.BaselineTestID, analysis.Inputs.Baseline
	beside := rca.ReadBesideOf(analysis.Inputs)
	trial.ReadBeside = &beside
	if trial.BaselineRunID != "" {
		if _, err := checkRCAEvidence(ctx, client, trial.BaselineRunID, trial.BaselineEvidenceDigest); err != nil {
			return false, trial, fmt.Errorf("baseline: %w", err)
		}
	}
	body, err := assessmentOf(analysis)
	if err != nil {
		return false, trial, err
	}
	path, err := corpusPath(corpus, trial.Assessment)
	if err != nil {
		return false, trial, err
	}
	if err := replaceFile(path, body); err != nil {
		return false, trial, err
	}
	added, err := appendRCATrial(corpus, trial)
	return added, trial, err
}

// appendRCATrial adds a trial to the manifest.
func appendRCATrial(corpus string, trial rca.EvalTrial) (bool, error) {
	return changeRCAManifest(corpus, func(manifest rca.EvalManifest) (rca.EvalManifest, bool, error) { return withRCATrial(manifest, trial) })
}

// changeRCAManifest rewrites the manifest if change says it did change it. A
// reader sees it whole, as it was or as it is.
func changeRCAManifest(corpus string, change func(rca.EvalManifest) (rca.EvalManifest, bool, error)) (bool, error) {
	path := filepath.Join(corpus, "manifest.json")
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, fmt.Errorf("another command is changing the manifest; if none is, remove %s", path+".lock")
	}
	if err != nil {
		return false, err
	}
	defer os.Remove(path + ".lock")
	defer lock.Close()
	manifest, err := readRCAEvalManifest(corpus)
	if err != nil {
		return false, err
	}
	manifest, changed, err := change(manifest)
	if err != nil || !changed {
		return false, err
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return false, err
	}
	return true, replaceFile(path, append(body, '\n'))
}

// replaceFile writes a file whole, or leaves what was there.
func replaceFile(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	if err := errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// rcaTrialRequestTimeout is for one request: verifying an archive reads all of it.
const rcaTrialRequestTimeout = 5 * time.Minute

func rcaTrialPause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(rcaEvalPollInterval):
		return nil
	}
}

// finishedRCARun waits for a run to end and says when it ran. One that did not
// complete is no trial of a lab.
func finishedRCARun(ctx context.Context, client *ApiClient, runID string) (started, ended time.Time, err error) {
	status, started, ended, err := endedRCARun(ctx, client, runID)
	if err == nil && !strings.EqualFold(status, "COMPLETE") {
		err = fmt.Errorf("run %s ended as %s", runID, status)
	}
	return started, ended, err
}

// endedRCARun waits for a run to end and says how it did and when it ran.
func endedRCARun(ctx context.Context, client *ApiClient, runID string) (status string, started, ended time.Time, err error) {
	last := ""
	for {
		data, err := client.workflowRequest(ctx, http.MethodGet, "/api/v1/tests/"+url.PathEscape(runID), nil, "")
		if err != nil {
			if ctx.Err() != nil && last != "" {
				err = fmt.Errorf("run %s is still %s: %w", runID, last, err)
			}
			return last, started, ended, err
		}
		var run struct {
			Status    string     `json:"status"`
			StartedAt *time.Time `json:"started_at"`
			EndedAt   *time.Time `json:"ended_at"`
		}
		if err := json.Unmarshal(data, &run); err != nil {
			return last, started, ended, err
		}
		if runcontract.IsTerminalTestStatus(run.Status) {
			if run.StartedAt == nil || run.EndedAt == nil {
				return last, started, ended, fmt.Errorf("run %s ended as %s and does not say when it ran", runID, run.Status)
			}
			return run.Status, *run.StartedAt, *run.EndedAt, nil
		}
		last = run.Status
		if err := rcaTrialPause(ctx); err != nil {
			return last, started, ended, fmt.Errorf("run %s is still %s: %w", runID, run.Status, err)
		}
	}
}

// rcaTrialAnalysis is a completed analysis as the controller answers it.
type rcaTrialAnalysis struct {
	AnalysisID string           `json:"analysis_id"`
	State      string           `json:"state"`
	Error      string           `json:"error"`
	Inputs     rca.InputDigests `json:"inputs"`
	Request    struct {
		BaselineTestID string `json:"baseline_test_id"`
	} `json:"request"`

	body []byte
}

// analyzeRCARun has the controller analyze a run's archive as it is now, and
// waits for the analysis to end.
func analyzeRCARun(ctx context.Context, client *ApiClient, runID, baselineRunID string) (rcaTrialAnalysis, error) {
	var analysis rcaTrialAnalysis
	base := "/api/v1/tests/" + url.PathEscape(runID) + "/archive/root-cause/analyses"
	request, _ := json.Marshal(map[string]string{"baseline_test_id": baselineRunID})
	created, err := client.workflowRequest(ctx, http.MethodPost, base, bytes.NewReader(request), "application/json")
	if err != nil {
		return analysis, err
	}
	if err := json.Unmarshal(created, &analysis); err != nil || analysis.AnalysisID == "" {
		return analysis, errors.New("the controller did not return an analysis")
	}
	id := analysis.AnalysisID
	for {
		body, err := client.workflowRequest(ctx, http.MethodGet, base+"/"+url.PathEscape(id), nil, "")
		if err != nil {
			return analysis, err
		}
		analysis = rcaTrialAnalysis{body: body}
		if err := json.Unmarshal(body, &analysis); err != nil {
			return analysis, err
		}
		switch analysis.State {
		case "completed":
			return analysis, nil
		case "failed", "cancelled":
			return analysis, fmt.Errorf("analysis %s %s: %s", id, analysis.State, analysis.Error)
		}
		if err := rcaTrialPause(ctx); err != nil {
			return analysis, fmt.Errorf("analysis %s did not end in time: %w", id, err)
		}
	}
}

// rcaArchiveFinalizing reports whether the controller refused an analysis only
// because the run's archive is not written, or not final, yet.
func rcaArchiveFinalizing(err error) bool {
	var refused *workflowStatusError
	return errors.As(err, &refused) && (refused.status == http.StatusNotFound && strings.Contains(refused.text, "archive not found") ||
		refused.status == http.StatusConflict && strings.Contains(refused.text, "still being finalized"))
}

// settledRCAAnalysis waits for a run's final archive and returns an analysis of
// it. Evidence that comes late changes the archive, and it is analyzed again.
func settledRCAAnalysis(ctx context.Context, client *ApiClient, runID, baselineRunID string) (rcaTrialAnalysis, error) {
	unsettled := false
	for {
		analysis, err := analyzeRCARun(ctx, client, runID, baselineRunID)
		if err == nil {
			var evidence *archivecontract.RunArchiveIntegrityReport
			if evidence, err = verifiedRCAArchive(ctx, client, runID); err != nil {
				return analysis, err
			}
			if evidence.EvidenceDigest == analysis.Inputs.Archive {
				return analysis, nil
			}
			err = errors.New("the archive changed after it was analyzed")
		} else if !rcaArchiveFinalizing(err) {
			if unsettled && ctx.Err() != nil {
				err = fmt.Errorf("the archive did not settle in time: %w", err)
			}
			return analysis, err
		}
		unsettled = true
		if stopped := rcaTrialPause(ctx); stopped != nil {
			return analysis, fmt.Errorf("the archive did not settle in time: %w", err)
		}
	}
}

// verifiedRCAArchive has the controller compare a run's archive with the hashes
// its manifest records, on which the evidence digest rests.
func verifiedRCAArchive(ctx context.Context, client *ApiClient, runID string) (*archivecontract.RunArchiveIntegrityReport, error) {
	data, err := client.workflowRequest(ctx, http.MethodGet, "/api/v1/tests/"+url.PathEscape(runID)+"/archive/verify", nil, "")
	if err != nil {
		return nil, fmt.Errorf("run %s: %w", runID, err)
	}
	var report archivecontract.RunArchiveIntegrityReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("decode integrity report: %w", err)
	}
	switch {
	case !report.Verified:
		return nil, fmt.Errorf("the archive of run %s is %s: %s", runID, report.Status, report.Summary)
	case report.EvidenceDigest == "":
		return nil, errors.New("the controller does not state evidence digests; it is older than this apexctl")
	}
	return &report, nil
}

// checkRCAEvidence fails unless a run's archive still holds the evidence that
// was pinned, and returns what the current engine takes its digest to be: one
// pinned under an earlier engine may differ from it.
func checkRCAEvidence(ctx context.Context, client *ApiClient, runID, pinned string) (string, error) {
	report, err := verifiedRCAArchive(ctx, client, runID)
	if err != nil {
		return "", err
	}
	if pinned != report.EvidenceDigest && !slices.Contains(report.EarlierEvidenceDigests, pinned) {
		return "", fmt.Errorf("evidence digest mismatch: run %s has %s, and the trial pins %s", runID, report.EvidenceDigest, pinned)
	}
	return report.EvidenceDigest, nil
}
