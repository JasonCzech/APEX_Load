package rca

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEvalSplitIsStableAndNearThirtySeventy(t *testing.T) {
	calibration := 0
	for i := 0; i < 2000; i++ {
		seed := fmt.Sprintf("trial-%04d", i)
		if first, second := EvalSplit(seed), EvalSplit(seed); first != second {
			t.Fatal("split is not a function of the seed")
		}
		if EvalSplit(seed) == SplitCalibration {
			calibration++
		}
	}
	if share := float64(calibration) / 2000; share < 0.27 || share > 0.33 {
		t.Fatalf("calibration share %.3f", share)
	}
}

func TestWilsonInterval(t *testing.T) {
	// 8 of 10: the Wilson 95% interval is about 0.490 to 0.943.
	r := NewRate(8, 10)
	if r.Value != 0.8 || math.Abs(r.Low-0.490) > 0.001 || math.Abs(r.High-0.943) > 0.001 {
		t.Fatalf("%+v", r)
	}
	if r := NewRate(0, 0); r.Value != 0 || r.Low != 0 || r.High != 0 {
		t.Fatalf("%+v", r)
	}
	if r := NewRate(5, 5); r.High != 1 || r.Low < 0.56 {
		t.Fatalf("%+v", r)
	}
}

// evalAssessment is an assessment whose ranked hypotheses name the given
// signatures, the first one's cause beginning at onset.
func evalAssessment(onset time.Time, confidence string, names ...string) Assessment {
	a := Assessment{SchemaVersion: AssessmentSchemaVersion, Outcome: OutcomeNoSupportedHypothesis, Inputs: InputDigests{Engine: "engine-1"},
		Anomalies: []Anomaly{{ID: "cause", Onset: onset}}}
	for i, name := range names {
		a.Outcome = OutcomeSupported
		a.Hypotheses = append(a.Hypotheses, Hypothesis{ID: name, Signature: name, Rank: i + 1, Confidence: confidence, Chain: []ChainStep{{From: "cause", To: "symptom"}}})
	}
	return a
}

func evalCorpus() (EvalManifest, map[string]Assessment) {
	start := detectStart
	manifest := EvalManifest{Schema: EvalManifestSchema}
	assessments := map[string]Assessment{}
	add := func(id, class, expected string, a Assessment) {
		trial := EvalTrial{ID: id, Seed: "seed-" + id, Class: class, RunID: "run-" + id, ExpectedSignature: expected, Assessment: id + ".json"}
		if class != HealthyClass {
			trial.FaultStart = &start
		}
		manifest.Trials = append(manifest.Trials, trial)
		assessments[id] = a
	}
	// CPU faults: recovered first, recovered third, missed.
	add("cpu-1", "cpu_stress", "resource_pressure", evalAssessment(start.Add(20*time.Second), ConfidenceHigh, "resource_pressure"))
	add("cpu-2", "cpu_stress", "resource_pressure", evalAssessment(start.Add(5*time.Minute), ConfidenceMedium, "garbage_collection", "retries", "resource_pressure"))
	add("cpu-3", "cpu_stress", "resource_pressure", evalAssessment(start, ConfidenceHigh, "garbage_collection"))
	// DNS fault, recovered but its cause began late.
	add("dns-1", "dns_delay", "network_phase", evalAssessment(start.Add(3*time.Minute), ConfidenceMedium, "network_phase"))
	// Controls: one quiet, one falsely attributed.
	add("ok-1", HealthyClass, "", evalAssessment(start, ""))
	add("ok-2", HealthyClass, "", evalAssessment(start, ConfidenceLow, "retries"))
	return manifest, assessments
}

func TestScoreEvaluation(t *testing.T) {
	manifest, assessments := evalCorpus()
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil {
		t.Fatal(err)
	}
	if scores.FaultTrials != 4 || scores.HealthyControls != 2 || scores.Top1.Successes != 2 || scores.Top3.Successes != 3 ||
		scores.FalseAttribution.Successes != 1 || scores.Abstention.Successes != 0 || scores.UnsupportedHighConfidence.Successes != 1 {
		t.Fatalf("%+v", scores)
	}
	// Of the two top-1 recoveries, one cause began within a minute.
	if scores.OnsetWithinTolerance.Successes != 1 || scores.OnsetWithinTolerance.Total != 2 || *scores.OnsetErrorMedianSeconds != 20 || *scores.OnsetErrorP90Seconds != 180 {
		t.Fatalf("onset %+v", scores.EvalMeasures)
	}
	if len(scores.PerClass) != 3 || scores.PerClass[2].Name != HealthyClass || scores.PerClass[0].Name != "cpu_stress" || scores.PerClass[0].Top1.Successes != 1 || scores.PerClass[0].Top3.Successes != 2 {
		t.Fatalf("%+v", scores.PerClass)
	}
	// A small corpus is not ready, and these scores miss the bars.
	if scores.CorpusReady || len(scores.Gaps) < 3 {
		t.Fatalf("gaps %+v", scores.Gaps)
	}
	for _, bar := range scores.Bars {
		if bar.Met {
			t.Fatalf("bar %+v met", bar)
		}
	}
	// Two runs give identical scores.
	again, _ := ScoreEvaluation(manifest, assessments, SplitAll)
	first, _ := json.Marshal(scores)
	second, _ := json.Marshal(again)
	if string(first) != string(second) {
		t.Fatal("scores differ between runs")
	}
}

func TestEvalManifestValidation(t *testing.T) {
	manifest, _ := evalCorpus()
	for name, mutate := range map[string]func(*EvalManifest){
		"duplicate id":         func(m *EvalManifest) { m.Trials[1].ID = m.Trials[0].ID },
		"duplicate seed":       func(m *EvalManifest) { m.Trials[1].Seed = m.Trials[0].Seed },
		"wrong split":          func(m *EvalManifest) { m.Trials[0].Split = otherSplit(EvalSplit(m.Trials[0].Seed)) },
		"unknown signature":    func(m *EvalManifest) { m.Trials[0].ExpectedSignature = "astrology" },
		"no fault start":       func(m *EvalManifest) { m.Trials[0].FaultStart = nil },
		"control expectation":  func(m *EvalManifest) { m.Trials[4].ExpectedSignature = "retries" },
		"unknown case":         func(m *EvalManifest) { m.Trials[0].Case = "misleading_corelation" },
		"nothing expected":     func(m *EvalManifest) { m.Trials[0].ExpectedSignature = "" },
		"unknown outcome":      func(m *EvalManifest) { m.Trials[0].ExpectedOutcome = "maybe" },
		"unknown validity":     func(m *EvalManifest) { m.Trials[0].ExpectedValidity = "fine" },
		"schema":               func(m *EvalManifest) { m.Schema = "other" },
		"one run twice":        func(m *EvalManifest) { m.Trials[1].RunID = m.Trials[0].RunID },
		"no digest":            func(m *EvalManifest) { m.Trials[0].EvidenceDigest = "abc" },
		"digest of no run":     func(m *EvalManifest) { m.Trials[0].BaselineEvidenceDigest = strings.Repeat("ab", 32) },
		"one assessment twice": func(m *EvalManifest) { m.Trials[1].Assessment = "./" + m.Trials[0].Assessment },
		"a note on no pin": func(m *EvalManifest) {
			m.Trials[0].ReplayedDigests = map[string]string{strings.Repeat("ab", 32): strings.Repeat("cd", 32)}
		},
		"a note that is no digest": func(m *EvalManifest) {
			m.Trials[0].EvidenceDigest, m.Trials[0].ReplayedDigests = strings.Repeat("ab", 32), map[string]string{strings.Repeat("ab", 32): "x"}
		},
		"calibration against a held-out run": func(m *EvalManifest) {
			at := func(split string) int {
				return slices.IndexFunc(m.Trials, func(t EvalTrial) bool { return EvalSplit(t.Seed) == split })
			}
			for EvalSplit(m.Trials[0].Seed) != SplitCalibration {
				m.Trials[0].Seed += "+"
			}
			m.Trials[at(SplitCalibration)].BaselineRunID = m.Trials[at(SplitHeldOut)].RunID
		},
		"digest in v1": func(m *EvalManifest) {
			m.Schema, m.Trials[0].EvidenceDigest = EvalManifestSchemaV1, strings.Repeat("ab", 32)
		},
		"unverified fault": func(m *EvalManifest) {
			m.Trials[0].Faults = []EvalFault{{ID: "f", Kind: "cpu", AppliedAt: detectStart, ClearedAt: detectStart.Add(time.Minute), ClearVerified: true}}
		},
		"fault without end": func(m *EvalManifest) {
			m.Trials[0].Faults = []EvalFault{{ID: "f", Kind: "cpu", AppliedAt: detectStart, Verified: true, ClearVerified: true}}
		},
	} {
		copy := manifest
		copy.Trials = append([]EvalTrial(nil), manifest.Trials...)
		mutate(&copy)
		if err := copy.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Scoring one split never reads the other's assessments.
	_, assessments := evalCorpus()
	for _, trial := range manifest.TrialsIn(SplitHeldOut) {
		delete(assessments, trial.ID)
	}
	if _, err := ScoreEvaluation(manifest, assessments, SplitCalibration); err != nil {
		t.Fatalf("calibration scoring needed a held-out assessment: %v", err)
	}
}

func otherSplit(split string) string {
	if split == SplitCalibration {
		return SplitHeldOut
	}
	return SplitCalibration
}

// readyCorpus meets every minimum: 8 classes of 20 recovered trials, 100
// quiet controls and one trial of each special case.
func readyCorpus() (EvalManifest, map[string]Assessment) {
	start := detectStart
	manifest := EvalManifest{Schema: EvalManifestSchema}
	assessments := map[string]Assessment{}
	add := func(t EvalTrial, a Assessment) {
		t.Seed, t.RunID, t.Assessment = "seed-"+t.ID, "run-"+t.ID, t.ID+".json"
		t.EvidenceDigest = strings.Repeat("ab", 32)
		if t.Class != HealthyClass {
			t.FaultStart = &start
		}
		if t.ExpectedSignature != "" {
			t.TargetEntity, t.Targets = "service:orders", []EvalTarget{{Entity: "checkout", Role: RoleSymptom}}
			a.Hypotheses = slices.Clone(a.Hypotheses)
			for i := range a.Hypotheses {
				a.Hypotheses[i].Nodes = []string{t.TargetEntity}
			}
		}
		manifest.Trials = append(manifest.Trials, t)
		assessments[t.ID] = a
	}
	for c := 0; c < MinFaultClasses; c++ {
		for i := 0; i < MinTrialsPerClass; i++ {
			add(EvalTrial{ID: fmt.Sprintf("c%d-%02d", c, i), Class: fmt.Sprintf("class-%d", c), ExpectedSignature: "retries"}, evalAssessment(start, ConfidenceMedium, "retries"))
		}
	}
	for i := 0; i < MinHealthyControls; i++ {
		add(EvalTrial{ID: fmt.Sprintf("ok-%03d", i), Class: HealthyClass}, evalAssessment(start, ""))
	}
	missing := evalAssessment(start, "")
	missing.Outcome = OutcomeInsufficientEvidence
	add(EvalTrial{ID: "missing", Class: "dns_delay", Case: CaseMissingEvidence, ExpectedOutcome: OutcomeInsufficientEvidence}, missing)
	bottleneck := evalAssessment(start, "")
	bottleneck.Validity.Verdict = ValiditySuspect
	add(EvalTrial{ID: "bottleneck", Class: "generator_cpu", Case: CaseGeneratorBottleneck, ExpectedValidity: ValidityInvalid}, bottleneck)
	add(EvalTrial{ID: "misleading", Class: "class-0", Case: CaseMisleadingCorrelation, ExpectedSignature: "retries"}, evalAssessment(start, ConfidenceMedium, "garbage_collection", "retries"))
	return manifest, assessments
}

func TestCorpusReadinessCountsTheWholeCorpus(t *testing.T) {
	manifest, assessments := readyCorpus()
	scores, err := ScoreEvaluation(manifest, assessments, SplitHeldOut)
	if err != nil {
		t.Fatal(err)
	}
	// What the corpus has no labels for is listed, and leaves it ready.
	if !scores.CorpusReady || slices.ContainsFunc(scores.Gaps, func(gap string) bool {
		return !strings.HasPrefix(gap, "not measured: ") && !strings.HasPrefix(gap, "detection was not scored")
	}) || scores.Trials >= len(manifest.Trials) {
		t.Fatalf("ready %v gaps %v, %d of %d trials", scores.CorpusReady, scores.Gaps, scores.Trials, len(manifest.Trials))
	}
	// A replay could not tell whether a trial that pins nothing is still itself.
	manifest.Trials[0].EvidenceDigest = ""
	if scores, _ := ScoreEvaluation(manifest, assessments, SplitHeldOut); scores.CorpusReady || !slices.Contains(scores.Gaps, "1 trials without a pinned evidence digest") {
		t.Fatalf("ready %v gaps %v", scores.CorpusReady, scores.Gaps)
	}
	all, _ := ScoreEvaluation(manifest, assessments, SplitAll)
	cases := map[string]Rate{}
	for _, c := range all.PerCase {
		cases[c.Case] = c.Correct
	}
	// The missing-evidence trial abstained as it should; the bottleneck was
	// judged suspect, not invalid; the misleading trial ranked its cause
	// second.
	if cases[CaseMissingEvidence].Successes != 1 || cases[CaseGeneratorBottleneck].Successes != 0 || cases[CaseMisleadingCorrelation].Successes != 0 ||
		all.OutcomeAgreement.Successes != 1 || all.ValidityAgreement.Total != 1 || all.ValidityAgreement.Successes != 0 {
		t.Fatalf("%+v %+v %+v", all.PerCase, all.OutcomeAgreement, all.ValidityAgreement)
	}
}

func TestRecoveryNeedsTheTargetEntity(t *testing.T) {
	trial := EvalSignature{Signature: "resource_pressure", TargetEntity: "SERVICE-ORDERS"}
	on := Hypothesis{Signature: "resource_pressure", Nodes: []string{EntityNodeID("dynatrace", "SERVICE-ORDERS")}}
	off := Hypothesis{Signature: "resource_pressure", Nodes: []string{EntityNodeID("dynatrace", "SERVICE-CART")}}
	full := EvalSignature{Signature: "resource_pressure", TargetEntity: EntityNodeID("dynatrace", "SERVICE-ORDERS")}
	if !recovers(trial, on) || recovers(trial, off) || !recovers(full, on) || recovers(EvalSignature{Signature: "retries"}, on) {
		t.Fatal("target matching")
	}
}

func TestSeveralExpectedSignatures(t *testing.T) {
	start := detectStart
	label := func(signature, role string) EvalSignature { return EvalSignature{Signature: signature, Role: role} }
	wait, pool, gc := label("database_wait", EvalRoleRoot), label("pool_exhaustion", EvalRoleConsequence), label("garbage_collection", EvalRoleRoot)
	for name, tc := range map[string]struct {
		expected         []EvalSignature
		match            string
		found            []string
		top1, top3, high int
	}{
		"the root first":                        {[]EvalSignature{wait, pool}, "", []string{"database_wait", "pool_exhaustion"}, 1, 1, 0},
		"the consequence first":                 {[]EvalSignature{wait, pool}, "", []string{"pool_exhaustion", "database_wait"}, 0, 1, 0},
		"only the consequence":                  {[]EvalSignature{wait, pool}, "", []string{"pool_exhaustion"}, 0, 0, 0},
		"one not expected":                      {[]EvalSignature{wait, pool}, "", []string{"database_wait", "retries"}, 1, 1, 1},
		"both roots":                            {[]EvalSignature{wait, pool, gc}, "", []string{"database_wait", "pool_exhaustion", "retries", "garbage_collection"}, 1, 1, 1},
		"one of two roots":                      {[]EvalSignature{wait, gc}, EvalMatchAll, []string{"database_wait"}, 1, 0, 0},
		"one of two right answers":              {[]EvalSignature{wait, gc}, EvalMatchAny, []string{"garbage_collection"}, 1, 1, 0},
		"a right answer, too far down the list": {[]EvalSignature{wait, gc}, EvalMatchAny, []string{"retries", "rebalance", "consumer_lag", "database_wait"}, 0, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{{ID: "t", Seed: "s", Class: "lock", FaultStart: &start, Assessment: "t.json", ExpectedSignatures: tc.expected, ExpectedMatch: tc.match}}}
			scores, err := ScoreEvaluation(manifest, map[string]Assessment{"t": evalAssessment(start, ConfidenceHigh, tc.found...)}, SplitAll)
			if err != nil || scores.Top1.Successes != tc.top1 || scores.Top3.Successes != tc.top3 || scores.UnsupportedHighConfidence.Successes != tc.high || scores.Top1.Total != 1 {
				t.Fatalf("%v %+v", err, scores)
			}
		})
	}
	// Each root's own start is what its onset is judged by.
	late := start.Add(10 * time.Minute)
	delayed := gc
	delayed.FaultStart = &late
	manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{{ID: "t", Seed: "s", Class: "two", FaultStart: &start, Assessment: "t.json", ExpectedSignatures: []EvalSignature{wait, delayed}}}}
	scores, err := ScoreEvaluation(manifest, map[string]Assessment{"t": evalAssessment(late, ConfidenceHigh, "garbage_collection", "database_wait")}, SplitAll)
	if err != nil || scores.OnsetWithinTolerance.Successes != 1 || *scores.OnsetErrorMedianSeconds != 0 {
		t.Fatalf("%v %+v", err, scores)
	}
}

func TestExpectedSignaturesAreChecked(t *testing.T) {
	start := detectStart
	root := EvalSignature{Signature: "database_wait", Role: EvalRoleRoot}
	check := func(schema string, change func(*EvalTrial)) error {
		trial := EvalTrial{ID: "t", Seed: "s", Class: "lock", FaultStart: &start, Assessment: "t.json"}
		change(&trial)
		return EvalManifest{Schema: schema, Trials: []EvalTrial{trial}}.Validate()
	}
	for _, schema := range []string{EvalManifestSchemaV1, EvalManifestSchema} {
		if err := check(schema, func(t *EvalTrial) { t.ExpectedSignature, t.TargetEntity = "database_wait", "ORDERS-DB" }); err != nil {
			t.Errorf("one signature under %s: %v", schema, err)
		}
	}
	for name, change := range map[string]func(*EvalTrial){
		"both forms": func(t *EvalTrial) { t.ExpectedSignature, t.ExpectedSignatures = "retries", []EvalSignature{root} },
		"no root": func(t *EvalTrial) {
			t.ExpectedSignatures = []EvalSignature{{Signature: "retries", Role: EvalRoleConsequence}}
		},
		"no role": func(t *EvalTrial) { t.ExpectedSignatures = []EvalSignature{root, {Signature: "retries"}} },
		"unknown signature": func(t *EvalTrial) {
			t.ExpectedSignatures = []EvalSignature{{Signature: "astrology", Role: EvalRoleRoot}}
		},
		"twice":              func(t *EvalTrial) { t.ExpectedSignatures = []EvalSignature{root, root} },
		"unknown match":      func(t *EvalTrial) { t.ExpectedSignatures, t.ExpectedMatch = []EvalSignature{root}, "some" },
		"match without any":  func(t *EvalTrial) { t.ExpectedSignature, t.ExpectedMatch = "retries", EvalMatchAny },
		"the trial's target": func(t *EvalTrial) { t.ExpectedSignatures, t.TargetEntity = []EvalSignature{root}, "ORDERS-DB" },
		"a healthy control":  func(t *EvalTrial) { t.ExpectedSignatures, t.Class = []EvalSignature{root}, HealthyClass },
	} {
		if check(EvalManifestSchema, change) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if check(EvalManifestSchemaV1, func(t *EvalTrial) { t.ExpectedSignatures = []EvalSignature{root} }) == nil {
		t.Error("v1 accepted several signatures")
	}
}

// fieldTrial is a trial with all that a field trial's label rests on.
func fieldTrial(trial EvalTrial) EvalTrial {
	end := trial.FaultStart.Add(5 * time.Minute)
	trial.Origin, trial.FaultEnd, trial.EvidenceDigest = OriginField, &end, strings.Repeat("a", 64)
	trial.Field = &EvalField{AnalysisID: "rca-1", IdentifiersRemoved: true,
		Reviews:       []EvalFieldReview{{Reviewer: "a", ReviewedAt: end, Independent: true}, {Reviewer: "b", ReviewedAt: end, Independent: true}},
		CauseEvidence: []EvalCauseEvidence{{Kind: EvidenceIncidentRecord, Reference: "INC-1"}}}
	return trial
}

func TestFieldTrialNeedsEverythingItsLabelRestsOn(t *testing.T) {
	check := func(change func(*EvalTrial)) error {
		manifest, _ := evalCorpus()
		trial := fieldTrial(manifest.Trials[0])
		change(&trial)
		manifest.Trials[0] = trial
		return manifest.Validate()
	}
	if err := check(func(*EvalTrial) {}); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*EvalTrial)
		want   string
	}{
		"nothing but the origin":     {func(t *EvalTrial) { t.Field = nil }, "2 reviewers who each judged on their own; evidence of the cause"},
		"one reviewer":               {func(t *EvalTrial) { t.Field.Reviews = t.Field.Reviews[:1] }, "2 reviewers"},
		"one who followed the other": {func(t *EvalTrial) { t.Field.Reviews[1].Independent = false }, "2 reviewers"},
		"one person twice":           {func(t *EvalTrial) { t.Field.Reviews[1].Reviewer = " A" }, "reviewer of its own"},
		"no evidence":                {func(t *EvalTrial) { t.Field.CauseEvidence = nil }, "evidence of the cause"},
		"the analysis as evidence":   {func(t *EvalTrial) { t.Field.CauseEvidence[0].Reference = "analyses/rca-1" }, "no evidence of the cause it found"},
		"evidence of no known kind":  {func(t *EvalTrial) { t.Field.CauseEvidence[0].Kind = "rca" }, "kind must be"},
		"evidence found nowhere":     {func(t *EvalTrial) { t.Field.CauseEvidence[0].Reference = " " }, "needs a reference"},
		"no fault end":               {func(t *EvalTrial) { t.FaultEnd = nil }, "fault end"},
		"a fault of no length":       {func(t *EvalTrial) { t.FaultEnd = t.FaultStart }, "fault end"},
		"no pinned archive":          {func(t *EvalTrial) { t.EvidenceDigest = "" }, "retained archive"},
		"identifiers":                {func(t *EvalTrial) { t.Field.IdentifiersRemoved = false }, "identifiers removed"},
		"no analysis":                {func(t *EvalTrial) { t.Field.AnalysisID = "" }, "the analysis"},
		"a control":                  {func(t *EvalTrial) { t.Class, t.ExpectedSignature = HealthyClass, "" }, "no healthy control"},
		"another origin":             {func(t *EvalTrial) { t.Origin = "" }, "origin field"},
	} {
		if err := check(tc.change); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// A run and its copy are one incident, which is one trial.
func TestAnIncidentIsOneTrial(t *testing.T) {
	copyOf := func(reviewed ...string) EvalManifest {
		manifest, _ := evalCorpus()
		for i, run := range reviewed {
			manifest.Trials[i] = fieldTrial(manifest.Trials[i])
			manifest.Trials[i].Field.ReviewedRunID = run
		}
		return manifest
	}
	if err := copyOf("run-a", "run-b").Validate(); err != nil {
		t.Fatal(err)
	}
	for name, manifest := range map[string]EvalManifest{"a copy and its run": copyOf("run-cpu-2"), "a run and its copy": copyOf("", "run-cpu-1"), "two copies": copyOf("run-a", "run-a")} {
		if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "is another trial's") {
			t.Errorf("%s: %v", name, err)
		}
	}
	manifest := copyOf("run-a")
	for i := 0; EvalSplit(manifest.Trials[0].Seed) != SplitHeldOut; i++ {
		manifest.Trials[0].Seed = fmt.Sprint("copy-", i)
	}
	if manifest.HeldOutRuns()["run-a"] != manifest.Trials[0].ID {
		t.Error("the run a held-out trial is a copy of may be calibrated with")
	}
}

// A label that says only what the run is worth does not say which hypothesis is
// right, so a confident one is not counted as wrong.
func TestAValidityLabelCallsNoHypothesisWrong(t *testing.T) {
	start := detectStart
	manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{
		{ID: "gen", Seed: "g", Class: "generator", FaultStart: &start, Assessment: "g.json", ExpectedValidity: ValiditySuspect},
		{ID: "lock", Seed: "l", Class: "lock", FaultStart: &start, Assessment: "l.json", ExpectedSignature: "database_wait"},
	}}
	assessments := map[string]Assessment{"gen": evalAssessment(start, ConfidenceHigh, "load_generator"), "lock": evalAssessment(start, ConfidenceHigh, "retries")}
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil || scores.UnsupportedHighConfidence.Successes != 1 || scores.UnsupportedHighConfidence.Total != 1 {
		t.Fatalf("%v %+v", err, scores.UnsupportedHighConfidence)
	}
}

func TestCorpusGapsNameWhatLabelsLack(t *testing.T) {
	ready, _ := readyCorpus()
	for name, tc := range map[string]struct {
		change func(*EvalTrial)
		want   string
	}{
		"no place": {func(t *EvalTrial) { t.TargetEntity = "" }, "without a target_entity"},
		"no place of what follows": {func(t *EvalTrial) {
			t.ExpectedSignatures = []EvalSignature{{Signature: t.ExpectedSignature, TargetEntity: t.TargetEntity, Role: EvalRoleRoot}, {Signature: "pool_exhaustion", Role: EvalRoleConsequence}}
			t.ExpectedSignature, t.TargetEntity = "", ""
		}, "expect a consequence without a target_entity"},
		"no symptom":            {func(t *EvalTrial) { t.Targets = nil }, "without a symptom in targets"},
		"a case on a control":   {func(t *EvalTrial) { t.Class, t.ExpectedSignature = HealthyClass, "" }, "no misleading_correlation trials"},
		"a field trial is free": {func(t *EvalTrial) { t.Origin, t.TargetEntity, t.Case = OriginField, "", "" }, "no misleading_correlation trials"},
	} {
		m := EvalManifest{Schema: ready.Schema, Trials: slices.Clone(ready.Trials)}
		if gaps := m.CorpusGaps(); len(gaps) != 0 {
			t.Fatal(gaps)
		}
		tc.change(&m.Trials[slices.IndexFunc(m.Trials, func(t EvalTrial) bool { return t.Case == CaseMisleadingCorrelation })])
		if gaps := m.CorpusGaps(); len(gaps) != 1 || !strings.Contains(gaps[0], tc.want) {
			t.Errorf("%s: %v", name, gaps)
		}
	}
}

// A consequence is no wrong conclusion only where the fault brings it about.
func TestAConsequenceInTheWrongPlaceIsWrong(t *testing.T) {
	start := detectStart
	manifest := EvalManifest{Schema: EvalManifestSchema, Trials: []EvalTrial{{ID: "gc", Seed: "g", Class: "gc", FaultStart: &start, Assessment: "g.json", ExpectedSignatures: []EvalSignature{
		{Signature: "garbage_collection", TargetEntity: "workload:lab/service", Role: EvalRoleRoot},
		{Signature: "resource_pressure", TargetEntity: "workload:lab/service", Role: EvalRoleConsequence}}}}}
	for node, wrong := range map[string]int{"workload:lab/service": 0, "workload:lab/postgres": 1} {
		a := evalAssessment(start, ConfidenceHigh, "resource_pressure", "garbage_collection")
		a.Hypotheses[0].Nodes, a.Hypotheses[1].Nodes = []string{node}, []string{"workload:lab/service"}
		scores, err := ScoreEvaluation(manifest, map[string]Assessment{"gc": a}, SplitAll)
		if err != nil || scores.UnsupportedHighConfidence.Successes != wrong {
			t.Errorf("%s: %v %+v", node, err, scores.UnsupportedHighConfidence)
		}
	}
}

// The scores say when a trial was replayed beside other answers or decisions.
func TestScoresCountTrialsReadBesideOtherEvidence(t *testing.T) {
	manifest, assessments := evalCorpus()
	for i, beside := range []EvalReadBeside{{Mapping: "m"}, {Mapping: "m", Enrichment: "e"}} {
		manifest.Trials[i].ReadBeside = &beside
		a := assessments[manifest.Trials[i].ID]
		a.Inputs.Mapping = "m"
		assessments[manifest.Trials[i].ID] = a
	}
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil || scores.OtherEvidence != 1 || !slices.ContainsFunc(scores.Gaps, func(gap string) bool { return strings.Contains(gap, "1 of 6 trials were replayed with other") }) {
		t.Fatalf("%v %d %q", err, scores.OtherEvidence, scores.Gaps)
	}
	manifest.Schema = EvalManifestSchemaV1
	if err := manifest.Validate(); err == nil {
		t.Error("v1 has no read_beside")
	}
}

func TestAWorkloadStandsForItsPods(t *testing.T) {
	for node, want := range map[string]bool{
		"workload:rca-lab/service":               true,
		"pod:rca-lab/service-dff8ff64d-q96fn":    true,
		"pod:rca-lab/service-q96fn":              true,
		"pod:rca-lab/service-0":                  true,
		"pod:rca-lab/service":                    false,
		"pod:other/service-0":                    false,
		"pod:rca-lab/service-api-7d9f8b6c-x2x4z": false,
		"pod:rca-lab/service-cache-0":            false,
		"service:rca-lab/service-0":              false,
	} {
		if IsEntity(node, "workload:rca-lab/service") != want {
			t.Errorf("%s: want %v", node, want)
		}
	}
	if IsEntity("pod:rca-lab/service-0", "rca-lab/service") {
		t.Error("a name that is not said to be a workload's matched a pod")
	}
}
