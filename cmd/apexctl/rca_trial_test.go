package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/archivecontract"
	"github.com/jasonczech/apexload/pkg/rca"
)

var trialRunStart = time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)

// rcaTrialController answers as a controller does about runs that ended.
type rcaTrialController struct {
	t *testing.T
	// status of the runs, and the evidence digest of each one's archive.
	status   string
	evidence map[string]string
	earlier  []string
	tampered bool
	// refusals are answered to the first requests for an analysis.
	refusals []string
	// late is the digest the first analysis reads, before the archive changes.
	late      string
	baseline  string // what the controller compares with when nobody says
	requested []string
	analyses  int
	mapping   string // the digest of the project's mapping decisions
	finds     string // the signature every analysis names
}

func (c *rcaTrialController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/tests/"), "/")
	run := parts[0]
	digest, known := c.evidence[run]
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	rest := strings.Join(parts[1:], "/")
	switch {
	case !known:
		http.Error(w, `{"error":"test not found"}`, http.StatusNotFound)
	case rest == "":
		write(map[string]any{"status": c.status, "started_at": trialRunStart, "ended_at": trialRunStart.Add(14 * time.Minute)})
	case rest == "archive/verify":
		status := "verified"
		if c.tampered {
			status = "tampered"
		}
		write(archivecontract.RunArchiveIntegrityReport{Status: status, Verified: !c.tampered, EvidenceDigest: digest, EarlierEvidenceDigests: c.earlier})
	case r.Method == http.MethodPost:
		if len(c.refusals) > 0 {
			refusal := c.refusals[0]
			c.refusals = c.refusals[1:]
			status := http.StatusConflict
			if strings.Contains(refusal, "not found") {
				status = http.StatusNotFound
			}
			http.Error(w, `{"error":"`+refusal+`"}`, status)
			return
		}
		var request map[string]string
		_ = json.NewDecoder(r.Body).Decode(&request)
		c.requested = append(c.requested, run+" vs "+request["baseline_test_id"])
		if request["baseline_test_id"] != "" {
			c.baseline = request["baseline_test_id"]
		}
		c.analyses++
		write(map[string]any{"analysis_id": "a1", "state": "queued"})
	default:
		if c.late != "" && c.analyses == 1 {
			digest = c.late
		}
		// The engine names a wrong cause with confidence: no label may follow it.
		inputs := rca.InputDigests{Archive: digest, Baseline: c.evidence[c.baseline], Engine: "e1", Mapping: c.mapping}
		write(map[string]any{"analysis_id": "a1", "state": "completed", "request": map[string]any{"baseline_test_id": c.baseline}, "inputs": inputs,
			"assessment": rca.Assessment{SchemaVersion: rca.AssessmentSchemaVersion, Outcome: rca.OutcomeSupported, Inputs: inputs,
				Hypotheses: []rca.Hypothesis{{ID: "h", Signature: cmp.Or(c.finds, "garbage_collection"), Rank: 1, Confidence: rca.ConfidenceHigh}}}})
	}
}

func hexDigest(digit string) string { return strings.Repeat(digit, 64) }

type trialFixture struct {
	corpus, plan, journal string
	controller            *rcaTrialController
	url                   string
}

const trialPlanJSON = `{"schema":"apexload.rca_trial_plan.v1","seed":"lab-a","phases_seconds":{"warm_up":120,"steady":360,"fault":240,"recovery":120},
 "discard_reasons":["fault_unverified","run_failed"],"run_request":"run.json","providers":["prometheus"],"entries":[
 {"name":"pool","class":"pool_exhaustion","trials":2,"faults":[{"kind":"pool","set":{"pool_max":2}}],"targets":[{"entity":"checkout","role":"symptom"}]},
 {"name":"cpu","class":"cpu_stress","trials":2,"faults":[{"kind":"cpu"}]},
 {"name":"both","class":"two_faults","trials":1,"faults":[{"kind":"pool"},{"kind":"consumer_lag"}],"expect":{"match":"all","signatures":[
   {"signature":"pool_exhaustion","role":"root","fault":"pool"},{"signature":"consumer_lag","role":"root","fault":"consumer_lag"},{"signature":"retries","role":"consequence"}]}},
 {"name":"healthy","class":"healthy","trials":4}]}`

func newTrialFixture(t *testing.T, faults ...rcaJournalledOne) *trialFixture {
	t.Helper()
	previous := rcaEvalPollInterval
	rcaEvalPollInterval = time.Millisecond
	t.Cleanup(func() { rcaEvalPollInterval = previous })
	dir := t.TempDir()
	f := &trialFixture{corpus: filepath.Join(dir, "corpus"), plan: filepath.Join(dir, "plan.json"), journal: filepath.Join(dir, "journal.json"),
		controller: &rcaTrialController{t: t, status: "COMPLETE", evidence: map[string]string{"run-1": hexDigest("a"), "run-base": hexDigest("b")}}}
	server := httptest.NewServer(f.controller)
	t.Cleanup(server.Close)
	f.url = server.URL
	f.write(t, filepath.Join(f.corpus, "manifest.json"), []byte(`{"schema":"apexload.rca_eval_manifest.v1","trials":[]}`))
	f.write(t, f.plan, []byte(trialPlanJSON))
	journal, _ := json.Marshal(rcaFaultJournal{Schema: rcaFaultJournalSchema, Lab: "0123456789ab", Faults: faults})
	f.write(t, f.journal, journal)
	return f
}

func (f *trialFixture) write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := replaceFile(path, data); err != nil {
		t.Fatal(err)
	}
}

func (f *trialFixture) add(trial, run string) error {
	return executeWorkflowCommand(context.Background(), "rca", []string{"trial", "add", "--corpus", f.corpus, "--plan", f.plan, "--trial", trial, "--run", run,
		"--journal", f.journal, "--api", f.url, "--timeout", "2s"}, &bytes.Buffer{})
}

func (f *trialFixture) trials(t *testing.T) []rca.EvalTrial {
	t.Helper()
	manifest, err := readRCAEvalManifest(f.corpus)
	if err != nil {
		t.Fatal(err)
	}
	return manifest.Trials
}

// journalled is a verified fault that began so many minutes into the run.
func journalled(kind string, minute int, parameters map[string]int, expected ...string) rcaJournalledOne {
	applied := trialRunStart.Add(time.Duration(minute) * time.Minute)
	cleared := applied.Add(4 * time.Minute)
	return rcaJournalledOne{ID: fmt.Sprintf("0123456789ab-%s-%d", kind, minute), Kind: kind, Target: "service", Parameters: parameters, ExpectedSignatures: expected,
		AppliedAt: applied, ClearedAt: &cleared, Verified: true, ClearVerified: true}
}

func poolFault() rcaJournalledOne {
	return journalled("pool", 8, map[string]int{"pool_max": 2, "pool_hold_ms": 200}, "pool_exhaustion")
}

func TestRCATrialAddTakesLabelsFromPlanAndJournal(t *testing.T) {
	// The fault before this run was another's.
	f := newTrialFixture(t, journalled("cpu", -30, nil, "resource_pressure"), poolFault())
	f.controller.refusals = []string{"archive not found", "the run archive is still being finalized; request the analysis once it has settled"}
	f.controller.late = hexDigest("c")
	f.controller.baseline = "run-base"
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	trials := f.trials(t)
	if len(trials) != 1 {
		t.Fatalf("%+v", trials)
	}
	got := trials[0]
	if got.Class != "pool_exhaustion" || got.Seed != "lab-a/pool-001" || got.Split != rca.EvalSplit(got.Seed) || len(got.ExpectedSignatures) != 1 || got.ExpectedSignatures[0].Signature != "pool_exhaustion" ||
		got.ExpectedMatch != "" || !got.FaultStart.Equal(trialRunStart.Add(8*time.Minute)) || !got.FaultEnd.Equal(trialRunStart.Add(12*time.Minute)) ||
		len(got.Faults) != 1 || got.Faults[0].Parameters["pool_hold_ms"] != 200 || got.Lab.RunID != "0123456789ab" || len(got.Lab.PlanSHA256) != 64 || got.Targets[0].Entity != "checkout" || got.Providers[0] != "prometheus" {
		t.Fatalf("%+v", got)
	}
	// It is of the archive as it settled, and names the baseline the controller chose.
	if got.EvidenceDigest != hexDigest("a") || got.BaselineRunID != "run-base" || got.BaselineEvidenceDigest != hexDigest("b") || f.controller.analyses != 2 {
		t.Fatalf("%+v after %d analyses", got, f.controller.analyses)
	}
	if a, err := readRCAEvalAssessment(f.corpus, got.Assessment); err != nil || a.Hypotheses[0].Signature != "garbage_collection" {
		t.Fatalf("%v %+v", err, a)
	}
	// A repeated add changes nothing, and asks for nothing.
	before, _ := os.ReadFile(filepath.Join(f.corpus, "manifest.json"))
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(f.corpus, "manifest.json")); !bytes.Equal(before, after) || f.controller.analyses != 2 {
		t.Fatal("a repeated add changed the corpus")
	}
	for trial, want := range map[string]string{"pool-001": "already recorded", "pool-002": "another trial's", "pool-003": "no such trial"} {
		run := "run-1"
		if trial == "pool-001" {
			run = "run-base"
		}
		if err := f.add(trial, run); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", trial, err)
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(f.corpus, "*.lock")); len(leftovers) != 0 {
		t.Errorf("left %v", leftovers)
	}
}

// consequential is a fault that may bring about signatures, each "name@place".
func consequential(f rcaJournalledOne, consequences ...string) rcaJournalledOne {
	for _, c := range consequences {
		name, place, _ := strings.Cut(c, "@")
		f.ExpectedConsequences = append(f.ExpectedConsequences, rcaJournalledConsequence{name, place})
	}
	return f
}

func TestRCATrialAddLabels(t *testing.T) {
	control := journalled(rcaControlKind, 8, nil)
	for name, tc := range map[string]struct {
		trial  string
		faults []rcaJournalledOne
		check  func(rca.EvalTrial) bool
	}{
		"several right answers": {"cpu-001", []rcaJournalledOne{journalled("cpu", 8, nil, "resource_pressure", "cpu_throttling")}, func(got rca.EvalTrial) bool {
			return len(got.ExpectedSignatures) == 2 && got.ExpectedMatch == rca.EvalMatchAny
		}},
		"what a fault brings about": {"pool-001", []rcaJournalledOne{consequential(poolFault(), "retries@workload:lab/gateway", "pool_exhaustion")}, func(got rca.EvalTrial) bool {
			return len(got.ExpectedSignatures) == 2 && got.ExpectedSignatures[1] == rca.EvalSignature{Signature: "retries", TargetEntity: "workload:lab/gateway", Role: rca.EvalRoleConsequence} && got.ExpectedMatch == ""
		}},
		"what the plan says comes first": {"both-001", []rcaJournalledOne{consequential(journalled("consumer_lag", 9, nil, "consumer_lag"), "retries@workload:lab/gateway", "pool_exhaustion@workload:lab/service", "cold_start"), poolFault()}, func(got rca.EvalTrial) bool {
			return len(got.ExpectedSignatures) == 4 && got.ExpectedSignatures[0].Role == rca.EvalRoleRoot && got.ExpectedSignatures[3].Signature == "cold_start"
		}},
		"a control": {"healthy-001", []rcaJournalledOne{control}, func(got rca.EvalTrial) bool {
			return got.FaultStart == nil && len(got.ExpectedSignatures) == 0 && len(got.Faults) == 1
		}},
		"two faults": {"both-001", []rcaJournalledOne{journalled("consumer_lag", 9, nil, "consumer_lag"), poolFault()}, func(got rca.EvalTrial) bool {
			return got.FaultStart.Equal(trialRunStart.Add(8*time.Minute)) && got.FaultEnd.Equal(trialRunStart.Add(13*time.Minute)) && len(got.ExpectedSignatures) == 3 &&
				got.ExpectedSignatures[1].FaultStart.Equal(trialRunStart.Add(9*time.Minute)) && got.ExpectedSignatures[2].FaultStart == nil
		}},
	} {
		f := newTrialFixture(t, tc.faults...)
		if err := f.add(tc.trial, "run-1"); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := f.trials(t)[0]; !tc.check(got) || got.BaselineEvidenceDigest != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestRCATrialAddRefuses(t *testing.T) {
	changed := func(change func(*rcaJournalledOne)) rcaJournalledOne {
		f := poolFault()
		change(&f)
		return f
	}
	for name, tc := range map[string]struct {
		faults  []rcaJournalledOne
		arrange func(*rcaTrialController)
		want    string
	}{
		"no fault":             {nil, nil, "no fault pool"},
		"an unverified fault":  {[]rcaJournalledOne{changed(func(f *rcaJournalledOne) { f.Verified = false })}, nil, "not verified"},
		"a fault that stayed":  {[]rcaJournalledOne{changed(func(f *rcaJournalledOne) { f.ClearVerified = false })}, nil, "seen to be gone"},
		"a fault in force":     {[]rcaJournalledOne{changed(func(f *rcaJournalledOne) { f.ClearedAt = nil })}, nil, "seen to be gone"},
		"a fault too early":    {[]rcaJournalledOne{journalled("pool", -1, map[string]int{"pool_max": 2}, "pool_exhaustion")}, nil, "wholly inside"},
		"another strength":     {[]rcaJournalledOne{journalled("pool", 8, map[string]int{"pool_max": 3}, "pool_exhaustion")}, nil, "pool_max=3"},
		"a second fault":       {[]rcaJournalledOne{poolFault(), journalled("cpu", 9, nil, "resource_pressure")}, nil, "which the plan does not"},
		"a run that failed":    {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.status = "FAILED" }, "ended as FAILED"},
		"a run that goes on":   {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.status = "RUNNING" }, "still RUNNING"},
		"a missing run":        {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { delete(c.evidence, "run-1") }, "test not found"},
		"a damaged archive":    {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.tampered = true }, "tampered"},
		"an older controller":  {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.evidence["run-1"] = "" }, "older than this apexctl"},
		"analysis turned off":  {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.refusals = []string{"root-cause v2 is not enabled for this project"} }, "not enabled"},
		"an unsettled archive": {[]rcaJournalledOne{poolFault()}, func(c *rcaTrialController) { c.refusals = slices.Repeat([]string{"still being finalized"}, 1<<16) }, "did not settle"},
	} {
		f := newTrialFixture(t, tc.faults...)
		if tc.arrange != nil {
			tc.arrange(f.controller)
		}
		if err := f.add("pool-001", "run-1"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if trials := f.trials(t); len(trials) != 0 {
			t.Errorf("%s: recorded %+v", name, trials)
		}
	}
	// Without its place in the journal, a consequence is one anywhere, which is a gap.
	f := newTrialFixture(t, consequential(poolFault(), "retries"))
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	if gaps := strings.Join((rca.EvalManifest{Schema: rca.EvalManifestSchema, Trials: f.trials(t)}).CorpusGaps(), "; "); !strings.Contains(gaps, "a consequence without a target_entity") {
		t.Errorf("%q", gaps)
	}
	// Two commands do not append at once.
	f = newTrialFixture(t, poolFault())
	f.write(t, filepath.Join(f.corpus, "manifest.json.lock"), nil)
	if err := f.add("pool-001", "run-1"); err == nil || !strings.Contains(err.Error(), "another command") {
		t.Errorf("%v", err)
	}
}

func TestRCATrialPlan(t *testing.T) {
	f := newTrialFixture(t)
	show := func() (rcaPlannedTrials, string) {
		t.Helper()
		var out bytes.Buffer
		var planned rcaPlannedTrials
		if err := executeWorkflowCommand(context.Background(), "rca", []string{"trial", "plan", "--plan", f.plan}, &out); err != nil || json.Unmarshal(out.Bytes(), &planned) != nil {
			t.Fatalf("%v %s", err, out.String())
		}
		return planned, out.String()
	}
	planned, first := show()
	if _, second := show(); first != second {
		t.Fatal("the order changed")
	}
	if len(planned.Trials) != 9 || planned.Attempts != 3 || len(planned.PlanSHA256) != 64 || planned.Trials[0].RunRequest != "run.json" {
		t.Fatalf("%+v", planned)
	}
	// Each entry's trials are spread: half the controls are in the first half.
	place := map[string]int{}
	for i, trial := range planned.Trials {
		place[trial.ID] = i
		if trial.Class == rca.HealthyClass && (len(trial.Faults) != 1 || trial.Faults[0].Kind != rcaControlKind) {
			t.Errorf("%+v", trial)
		}
	}
	for _, name := range []string{"pool", "cpu"} {
		if place[name+"-001"] > place[name+"-002"] || place["healthy-002"] > place[name+"-002"] || place["healthy-003"] < place[name+"-001"] {
			t.Errorf("not interleaved: %v", place)
		}
	}
	for name, change := range map[string][2]string{
		"an unknown field":            {`"seed":"lab-a"`, `"seed":"lab-a","label":"x"`},
		"an unknown signature":        {`"signature":"retries"`, `"signature":"astrology"`},
		"an unknown reason":           {`"run_failed"`, `"engine_was_wrong"`},
		"a fault it does not have":    {`"role":"root","fault":"pool"`, `"role":"root","fault":"lock"`},
		"several faults, no labels":   {`[{"kind":"cpu"}]`, `[{"kind":"cpu"},{"kind":"gc"}]`},
		"a control with a fault":      {`"class":"healthy"`, `"class":"healthy","faults":[{"kind":"pool"}]`},
		"a name that leaves the tree": {`"name":"cpu"`, `"name":"../cpu"`},
		"a name twice":                {`"name":"cpu"`, `"name":"pool"`},
		"a place given twice":         {`[{"kind":"pool"},`, `[{"kind":"pool","target_entity":"x"},`},
		"nothing a client feels":      {`[{"kind":"cpu"}]`, `[{"kind":"cpu","unfelt":true}]`},
		"no trials":                   {`"trials":4`, `"trials":0`},
	} {
		if !strings.Contains(trialPlanJSON, change[0]) {
			t.Fatalf("%s: the plan does not have it", name)
		}
		f.write(t, f.plan, []byte(strings.Replace(trialPlanJSON, change[0], change[1], 1)))
		if err := executeWorkflowCommand(context.Background(), "rca", []string{"trial", "plan", "--plan", f.plan}, &bytes.Buffer{}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// The committed example is a plan, whose trials make a corpus that is ready. This
	// small one's do not, and it says so before anything is run.
	if out := f.planned(t, filepath.Join("..", "..", "scripts", "rca-lab", "plan.example.json")); out.Gaps == nil || len(out.Gaps) != 0 {
		t.Errorf("the example leaves gaps: %q", out.Gaps)
	}
	f.write(t, f.plan, []byte(trialPlanJSON))
	gaps := strings.Join(f.planned(t, f.plan).Gaps, "; ")
	for _, want := range []string{"5 fault trials expect a root without a target_entity", "3 fault trials without a symptom", "class two_faults has 1", "no missing_evidence"} {
		if !strings.Contains(gaps, want) {
			t.Errorf("no %q in %q", want, gaps)
		}
	}
}

func (f *trialFixture) planned(t *testing.T, plan string) (planned rcaPlannedTrials) {
	t.Helper()
	var out bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"trial", "plan", "--plan", plan}, &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	return planned
}

// Where a planned fault is becomes part of its label, so that the right signature in
// another place is not right.
func TestRCATrialAddKeepsWhereTheFaultWas(t *testing.T) {
	f := newTrialFixture(t, poolFault())
	f.write(t, f.plan, []byte(strings.Replace(trialPlanJSON, `"set":{"pool_max":2}}]`, `"set":{"pool_max":2},"target_entity":"workload:shop/orders"}]`, 1)))
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	if got := f.trials(t)[0].ExpectedSignatures; len(got) != 1 || got[0].TargetEntity != "workload:shop/orders" {
		t.Fatalf("%+v", got)
	}
}

// A replay is of the evidence the trial pins, or it fails and leaves the saved
// assessment alone.
func TestRCAEvalReplayIsHeldToThePinnedEvidence(t *testing.T) {
	for name, tc := range map[string]struct {
		arrange func(*rcaTrialController)
		want    string
	}{
		"the same evidence":          {func(*rcaTrialController) {}, ""},
		"pinned by an earlier read":  {func(c *rcaTrialController) { c.evidence["run-1"], c.earlier = hexDigest("d"), []string{hexDigest("a")} }, ""},
		"other evidence":             {func(c *rcaTrialController) { c.evidence["run-1"] = hexDigest("d") }, "evidence digest mismatch"},
		"another baseline":           {func(c *rcaTrialController) { c.evidence["run-base"] = hexDigest("d") }, "baseline: evidence digest mismatch"},
		"a missing run":              {func(c *rcaTrialController) { delete(c.evidence, "run-1") }, "test not found"},
		"a missing baseline":         {func(c *rcaTrialController) { delete(c.evidence, "run-base") }, "test not found"},
		"an archive that was edited": {func(c *rcaTrialController) { c.tampered = true }, "tampered"},
		"rewritten in between":       {func(c *rcaTrialController) { c.analyses, c.late = 0, hexDigest("e") }, "read other evidence"},
	} {
		f := newTrialFixture(t, poolFault())
		f.controller.baseline = "run-base"
		if err := f.add("pool-001", "run-1"); err != nil {
			t.Fatal(err)
		}
		saved := filepath.Join(f.corpus, "assessments", "pool-001.json")
		f.write(t, saved, []byte(`{"assessment":{"schema_version":"`+rca.AssessmentSchemaVersion+`"}}`))
		before, _ := os.ReadFile(saved)
		tc.arrange(f.controller)
		requests := len(f.controller.requested)
		err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--split", "all", "--unfinished", "--replay", "--api", f.url}, &bytes.Buffer{})
		after, _ := os.ReadFile(saved)
		if tc.want == "" {
			if err != nil || bytes.Equal(before, after) || f.controller.requested[requests] != "run-1 vs run-base" {
				t.Errorf("%s: %v %v", name, err, f.controller.requested)
			}
			// What was saved is still known as the trial's, without a replay.
			if _, err := rcaEval(f.corpus, "--split", "all", "--unfinished"); err != nil {
				t.Errorf("%s: the replayed assessment is not scored: %v", name, err)
			}
			if got := f.trials(t)[0].ReplayedDigests[hexDigest("a")]; got != strings.TrimSuffix(f.controller.evidence["run-1"], hexDigest("a")) {
				t.Errorf("%s: noted %q", name, got)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || !bytes.Equal(before, after) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// swapStderr catches what a command warns of.
func swapStderr(t *testing.T, run func()) string {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = previous }()
	run()
	write.Close()
	text, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// A replay beside other decisions than the trial was recorded with warns, and the
// scores say so ever after, whatever was saved since.
func TestRCAEvalReplayBesideOtherDecisions(t *testing.T) {
	f := newTrialFixture(t, poolFault())
	f.controller.mapping = "m1"
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	if got := f.trials(t)[0].ReadBeside; got == nil || got.Mapping != "m1" {
		t.Fatalf("%+v", got)
	}
	for _, tc := range []struct {
		mapping string
		other   int
	}{{"m1", 0}, {"m2", 1}, {"m2", 1}, {"m1", 0}} {
		f.controller.mapping = tc.mapping
		var out bytes.Buffer
		warned := swapStderr(t, func() {
			if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--split", "all", "--unfinished", "--replay", "--api", f.url}, &out); err != nil {
				t.Error(err)
			}
		})
		var scores rca.EvalScores
		if err := json.Unmarshal(out.Bytes(), &scores); err != nil {
			t.Fatal(err)
		}
		if scores.OtherEvidence != tc.other || strings.Contains(warned, "the mapping decisions differ") != (tc.other > 0) {
			t.Errorf("with %s: %d, %q", tc.mapping, scores.OtherEvidence, warned)
		}
	}
}

// Field trials may be of runs on another controller: they neither stop a replay of the
// controlled ones nor are touched by it, and are replayed by themselves.
func TestRCAEvalReplaysFieldTrialsByThemselves(t *testing.T) {
	f := newTrialFixture(t, poolFault())
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	at := trialRunStart.Add(8 * time.Minute)
	end := at.Add(4 * time.Minute)
	field := rca.EvalTrial{ID: "a-field", Seed: "field/a-field", Class: "pool_exhaustion", RunID: "run-customer", EvidenceDigest: hexDigest("c"), FaultStart: &at, FaultEnd: &end,
		ExpectedSignature: "pool_exhaustion", Origin: rca.OriginField, Assessment: "assessments/a-field.json",
		Field: &rca.EvalField{AnalysisID: "rca-1", IdentifiersRemoved: true, Reviews: []rca.EvalFieldReview{{Reviewer: "a", ReviewedAt: end, Independent: true}, {Reviewer: "b", ReviewedAt: end, Independent: true}},
			CauseEvidence: []rca.EvalCauseEvidence{{Kind: rca.EvidenceIncidentRecord, Reference: "INC-1"}}}}
	editRCACorpus(t, f.corpus, func(m *rca.EvalManifest) { m.Trials = append(m.Trials, field) })
	saved := filepath.Join(f.corpus, field.Assessment)
	f.write(t, saved, []byte(`{"assessment":{"schema_version":"`+rca.AssessmentSchemaVersion+`","inputs":{"archive":"`+hexDigest("c")+`"}}}`))
	before, _ := os.ReadFile(saved)
	replay := func(args ...string) error {
		return executeWorkflowCommand(context.Background(), "rca", append([]string{"eval", "--corpus", f.corpus, "--split", "all", "--replay", "--api", f.url}, args...), &bytes.Buffer{})
	}
	if err := replay("--unfinished"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(saved); !bytes.Equal(before, after) {
		t.Fatal("the field trial was replayed")
	}
	logged, _ := os.ReadFile(filepath.Join(f.corpus, "ledger.json"))
	if err := replay("--field"); err == nil || !strings.Contains(err.Error(), "a-field") {
		t.Fatalf("its run is not on this controller: %v", err)
	}
	f.controller.evidence["run-customer"] = hexDigest("c")
	requested := len(f.controller.requested)
	if err := replay("--field"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(saved); bytes.Equal(before, after) || len(f.controller.requested) != requested+1 || len(f.trials(t)) != 2 {
		t.Fatalf("not replayed alone: %v", f.controller.requested)
	}
	if after, _ := os.ReadFile(filepath.Join(f.corpus, "ledger.json")); !bytes.Equal(logged, after) {
		t.Fatal("field trials are no part of an evaluation")
	}
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--field"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--replay") {
		t.Fatalf("%v", err)
	}
}

// Replaying an engine version that was judged already, with another result, is refused
// and leaves the assessments that were logged.
func TestRCAEvalReplayKeepsWhatWasLogged(t *testing.T) {
	f := newTrialFixture(t, poolFault())
	if err := f.add("pool-001", "run-1"); err != nil {
		t.Fatal(err)
	}
	editRCACorpus(t, f.corpus, func(m *rca.EvalManifest) {
		for i := 0; rca.EvalSplit(m.Trials[0].Seed) != rca.SplitHeldOut; i++ {
			m.Trials[0].Seed, m.Trials[0].Split = fmt.Sprint("held-", i), ""
		}
	})
	replay := func() error {
		return executeWorkflowCommand(context.Background(), "rca", []string{"eval", "--corpus", f.corpus, "--split", "held_out", "--unfinished", "--replay", "--api", f.url}, &bytes.Buffer{})
	}
	// One whose assessments cannot be saved spends nothing.
	lock := filepath.Join(f.corpus, "manifest.json.lock")
	f.write(t, lock, nil)
	if err := replay(); err == nil || !strings.Contains(err.Error(), "changing the manifest") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(f.corpus, "ledger.json")); !os.IsNotExist(err) {
		t.Fatalf("logged what the corpus does not have: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := replay(); err != nil {
		t.Fatal(err)
	}
	files := func() string {
		var all []string
		for _, name := range []string{"manifest.json", "ledger.json", "assessments/pool-001.json"} {
			data, err := os.ReadFile(filepath.Join(f.corpus, name))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, string(data))
		}
		return strings.Join(all, "\x00")
	}
	before := files()
	f.controller.finds = "retries"
	if err := replay(); err == nil || !strings.Contains(err.Error(), "once") {
		t.Fatalf("%v", err)
	}
	if files() != before {
		t.Fatal("the refused replay changed the corpus")
	}
	if left, _ := filepath.Glob(filepath.Join(f.corpus, "*", ".*")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	// The same answer again is no other result.
	f.controller.finds = ""
	if err := replay(); err != nil {
		t.Fatal(err)
	}
}
