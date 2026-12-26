package rca

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func sigmoid(z float64) float64 { return 1 / (1 + math.Exp(-z)) }

// fitCorpus is a corpus that meets the minimums: eight classes and the controls,
// size times over. The first hypothesis has a score, and is right as often as
// probability says.
func fitCorpus(size int, seed uint64, probability func(score float64) float64) (EvalManifest, map[string]Assessment) {
	random := rand.New(rand.NewPCG(seed, 1))
	start := detectStart
	manifest, assessments := EvalManifest{Schema: EvalManifestSchema}, map[string]Assessment{}
	add := func(trial EvalTrial, n int) {
		trial.ID = fmt.Sprintf("%s-%04d", trial.Class, n)
		trial.Seed, trial.RunID, trial.Assessment, trial.FaultStart = trial.ID, "run-"+trial.ID, trial.ID+".json", &start
		trial.EvidenceDigest = strings.Repeat("a", 64)
		score := math.Round(random.Float64()*2000) / 1000
		// A control is right only when it says nothing.
		name := ""
		if right := random.Float64() < probability(score); trial.Class != HealthyClass {
			if name = trial.ExpectedSignature; !right {
				name = "dead_letters"
			}
		} else if n%4 == 0 && !right {
			name = "dead_letters"
		}
		a := evalAssessment(start, ConfidenceHigh)
		if name != "" {
			a = evalAssessment(start, ConfidenceHigh, name)
			a.Hypotheses[0].Score = score
			a.Hypotheses[0].Nodes = []string{"service:orders"}
		}
		if trial.ExpectedSignature != "" {
			trial.TargetEntity, trial.Targets = "service:orders", []EvalTarget{{Entity: "checkout", Role: RoleSymptom}}
		}
		a.Inputs = InputDigests{Engine: EngineVersion() + "+" + ArchiveAdapterVersion, Archive: trial.EvidenceDigest}
		manifest.Trials, assessments[trial.ID] = append(manifest.Trials, trial), a
	}
	classes := []string{"resource_pressure", "garbage_collection", "pool_exhaustion", "database_wait", "cold_start", "consumer_lag", "rate_limited", "retries"}
	cases := []string{CaseMisleadingCorrelation, CaseMissingEvidence, CaseGeneratorBottleneck}
	for i, class := range classes {
		for n := range MinTrialsPerClass * size {
			trial := EvalTrial{Class: class, ExpectedSignature: class}
			if n == 0 && i < len(cases) {
				trial.Case = cases[i]
			}
			add(trial, n)
		}
	}
	for n := range MinHealthyControls {
		add(EvalTrial{Class: HealthyClass}, n)
	}
	return manifest, assessments
}

// The curve that made the outcomes is found again, to 0.05 wherever scores are.
func TestFitLogisticRecoversKnownProbabilities(t *testing.T) {
	for _, truth := range [][2]float64{{-2, 3}, {0, 1}, {-6, 5}, {1, 2}} {
		random := rand.New(rand.NewPCG(7, uint64(100+truth[0])))
		var scores []float64
		var right []bool
		for range 4000 {
			s := 2 * random.Float64()
			scores, right = append(scores, s), append(right, random.Float64() < sigmoid(truth[0]+truth[1]*s))
		}
		a, b, err := fitLogistic(scores, right, ConfidenceRidge)
		if err != nil {
			t.Fatal(err)
		}
		for s := 0.0; s <= 2; s += 0.1 {
			if got, want := sigmoid(a+b*s), sigmoid(truth[0]+truth[1]*s); math.Abs(got-want) > 0.05 {
				t.Errorf("truth %v at %.1f: %.3f, want %.3f", truth, s, got, want)
			}
		}
	}
}

func TestFitLogisticEdges(t *testing.T) {
	// Perfectly divided scores have a finite slope, and the better the scores
	// divide the trials the surer the curve.
	scores, right := []float64{}, []bool{}
	for i := range 40 {
		scores, right = append(scores, float64(i)), append(right, i >= 20)
	}
	a, b, err := fitLogistic(scores, right, ConfidenceRidge)
	if err != nil || math.IsInf(b, 0) || b <= 0 || math.Abs(sigmoid(a+b*19.5)-0.5) > 1e-6 || sigmoid(a+b*39) < 0.95 {
		t.Fatalf("%g %g %v", a, b, err)
	}
	// The unit of the score does not matter.
	for i := range scores {
		scores[i] = scores[i]*1000 - 7
	}
	if a2, b2, err := fitLogistic(scores, right, ConfidenceRidge); err != nil || math.Abs(b2*1000-b) > 1e-6 || math.Abs(a2+b2*(39*1000-7)-(a+b*39)) > 1e-6 {
		t.Fatalf("%g %g %v", a2, b2, err)
	}
	for name, tc := range map[string]struct {
		scores []float64
		right  []bool
		want   string
	}{
		"none":            {nil, nil, "0 of 0"},
		"all right":       {[]float64{1, 2}, []bool{true, true}, "both right and wrong"},
		"all wrong":       {[]float64{1, 2}, []bool{false, false}, "both right and wrong"},
		"one score":       {[]float64{1, 1}, []bool{true, false}, "same score"},
		"falls":           {[]float64{1, 2}, []bool{true, false}, "higher score"},
		"not a number":    {[]float64{1, math.NaN()}, []bool{true, false}, "not a number"},
		"tells no story":  {[]float64{1, 2, 1, 2}, []bool{true, true, false, false}, "higher score"},
		"infinite scores": {[]float64{1, math.Inf(1)}, []bool{true, false}, "not a number"},
	} {
		if _, _, err := fitLogistic(tc.scores, tc.right, ConfidenceRidge); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A word needs both its share and the lower end of that share's interval.
func TestFittedTiers(t *testing.T) {
	high := func() FittedTier {
		return FittedTier{Word: ConfidenceHigh, Target: TargetHighPrecision, LowTarget: TierHighLow}
	}
	for _, tc := range []struct {
		name   string
		trials []believed
		want   float64
	}{
		// 11 of 11 have a lower end of 0.741, 12 of 12 one of 0.757.
		{"too few", trialsAt(0.95, "", 11, 11), 0},
		{"enough", trialsAt(0.95, "", 12, 12), 0.95},
		// 20 of 22 are 0.909, with a lower end of 0.722; 36 of 40 are 0.9, with 0.769.
		{"wide", trialsAt(0.95, "", 20, 22), 0},
		{"at the target", trialsAt(0.95, "", 36, 40), 0.95},
		{"below it", trialsAt(0.95, "", 35, 40), 0},
		// Equal probabilities are never divided, and the lowest that will do is it.
		{"lowest", slices.Concat(trialsAt(0.95, "", 20, 20), trialsAt(0.92, "", 19, 20), trialsAt(0.91, "", 1, 20)), 0.92},
		{"no less than the target", slices.Concat(trialsAt(0.95, "", 40, 40), trialsAt(0.6, "", 9, 10)), 0.95},
	} {
		tier := high()
		tier.fit(tc.trials)
		if (tier.MinimumProbability == nil) != (tc.want == 0) || tc.want != 0 && *tier.MinimumProbability != tc.want || (tier.Precision == nil) != (tc.want == 0) {
			t.Errorf("%s: %+v", tc.name, tier)
		}
	}
}

func TestFitConfidenceModel(t *testing.T) {
	truth := func(s float64) float64 { return sigmoid(-3 + 4*s) }
	manifest, assessments := fitCorpus(20, 1, truth)
	// A field trial says nothing here.
	field := fieldTrial(manifest.Trials[0])
	field.ID, field.Seed, field.RunID, field.Assessment, field.Case = "field", "field", "run-field", "field.json", ""
	manifest.Trials, assessments["field"] = append(manifest.Trials, field), assessments[manifest.Trials[0].ID]
	// Nor does it when nobody can replay it with this engine.
	older := assessments["field"]
	older.Inputs.Engine, older.ConfidenceModel = "older", testConfidenceModel(nil)
	assessments["field"] = older
	fit, err := FitConfidenceModel("confidence.v1", manifest, assessments)
	if err != nil {
		t.Fatal(err)
	}
	m := fit.Model
	// The controls that say something are wrong whatever they score, so the truth
	// is a little lower than the curve that made the faults' outcomes.
	for s := 0.0; s <= 2; s += 0.1 {
		if got := m.probability(s); math.Abs(got-truth(s)) > 0.05 {
			t.Errorf("at %.1f: %.3f, want %.3f", s, got, truth(s))
		}
	}
	want := map[string]int{}
	for _, trial := range manifest.Trials {
		if trial.Origin != OriginField && len(assessments[trial.ID].Hypotheses) > 0 {
			want[EvalSplit(trial.Seed)]++
		}
	}
	if m.CalibrationTrials != want[SplitCalibration] || m.HeldOutTrials != want[SplitHeldOut] || len(m.Tiers) != 3 || m.ScoringFingerprint != DefaultParams.ConfidenceFingerprint() || m.inEffect(DefaultParams) == nil {
		t.Fatalf("%+v, want %v", m, want)
	}
	for i, target := range []float64{TargetHighPrecision, TargetMediumPrecision, 0} {
		tier := m.Tiers[i]
		if tier.Precision == nil || tier.Precision.Value < target || tier.Precision.Total > m.HeldOutTrials {
			t.Errorf("%+v", tier)
		}
	}
	if fit.HeldOut.Basis != ReliabilityByProbability || fit.HeldOut.BrierScore == nil || *fit.HeldOut.CalibrationError > 0.05 || len(fit.HeldOut.Bins) != ReliabilityBins || fit.HeldOut.WordsOrdered == nil || !*fit.HeldOut.WordsOrdered {
		t.Errorf("%+v", fit.HeldOut)
	}
	// Twice the same, whatever the order, and loadable.
	slices.Reverse(manifest.Trials)
	again, err := FitConfidenceModel("confidence.v1", manifest, assessments)
	if err != nil || !reflect.DeepEqual(again, fit) {
		t.Fatalf("%v %+v", err, again)
	}
	body, _ := json.Marshal(m)
	if loaded, err := parseConfidenceModel(body); err != nil || !reflect.DeepEqual(*loaded, m) {
		t.Fatalf("%v %+v", err, loaded)
	}
	// Fitted to an engine that scored otherwise, it is set aside.
	other := DefaultParams
	other.LeadMargin *= 2
	if m.inEffect(other) != nil {
		t.Fatal("a stale model stayed in effect")
	}
	// So is one fitted to scores of archives read otherwise.
	readOtherwise := m
	readOtherwise.ScoringFingerprint = ScoringFingerprint() + "+archive.0"
	if readOtherwise.inEffect(DefaultParams) != nil {
		t.Fatal("a model of another archive adapter stayed in effect")
	}
	if l, said := m.unmeasuredConfidence(other, []Hypothesis{{Confidence: ConfidenceHigh}}); !said || l.Code != LimitationConfidenceModelStale {
		t.Fatalf("%+v", l)
	}
}

// Held-out trials decide no curve and no tier, only how often a word is right.
func TestFitConfidenceModelLeavesHeldOutTrialsAside(t *testing.T) {
	manifest, assessments := fitCorpus(5, 2, func(s float64) float64 { return sigmoid(-3 + 4*s) })
	before, err := FitConfidenceModel("v", manifest, assessments)
	if err != nil {
		t.Fatal(err)
	}
	for _, trial := range manifest.TrialsIn(SplitHeldOut) {
		if a := assessments[trial.ID]; len(a.Hypotheses) > 0 {
			a.Hypotheses = slices.Clone(a.Hypotheses)
			a.Hypotheses[0].Signature = "dead_letters"
			assessments[trial.ID] = a
		}
	}
	after, err := FitConfidenceModel("v", manifest, assessments)
	if err != nil {
		t.Fatal(err)
	}
	if after.Model.Intercept != before.Model.Intercept || after.Model.Slope != before.Model.Slope || !reflect.DeepEqual(after.Tiers, before.Tiers) || !reflect.DeepEqual(after.Calibration, before.Calibration) {
		t.Fatalf("%+v\n%+v", before.Model, after.Model)
	}
	if after.Model.Tiers[0].Precision.Successes != 0 || after.Model.CorpusDigest == before.Model.CorpusDigest {
		t.Fatalf("%+v", after.Model)
	}
}

func TestFitConfidenceModelRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*EvalManifest, map[string]Assessment)
		want string
	}{
		"a small corpus": {func(m *EvalManifest, _ map[string]Assessment) { m.Trials = m.Trials[1:] }, "not ready"},
		"no corpus":      {func(m *EvalManifest, _ map[string]Assessment) { m.Trials = nil }, "not ready"},
		"another engine": {func(m *EvalManifest, as map[string]Assessment) { reengine(as, "v1+archive.1") }, "replay it"},
		"words already lowered": {func(m *EvalManifest, as map[string]Assessment) {
			a := as[m.Trials[0].ID]
			a.ConfidenceModel = testConfidenceModel(nil)
			as[m.Trials[0].ID] = a
		}, "already lowered"},
		"no assessment": {func(m *EvalManifest, as map[string]Assessment) { delete(as, m.Trials[0].ID) }, "no assessment"},
	} {
		manifest, assessments := fitCorpus(1, 3, func(s float64) float64 { return s / 2 })
		tc.edit(&manifest, assessments)
		if _, err := FitConfidenceModel("v", manifest, assessments); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	manifest, assessments := fitCorpus(1, 3, func(s float64) float64 { return s / 2 })
	if _, err := FitConfidenceModel(" ", manifest, assessments); err == nil {
		t.Error("a model without a version was fitted")
	}
	// Trials that support neither word still make a model, that gives neither.
	manifest, assessments = fitCorpus(1, 3, func(s float64) float64 { return 0.1 + s/10 })
	if fit, err := FitConfidenceModel("v", manifest, assessments); err == nil && (len(fit.Model.Tiers) != 1 || fit.Tiers[0].MinimumProbability != nil) {
		t.Errorf("%+v", fit)
	}
}

func reengine(assessments map[string]Assessment, engine string) {
	for id, a := range assessments {
		a.Inputs.Engine = engine
		assessments[id] = a
	}
}

// Where the model lowers the first hypothesis below another, the other is first.
func TestBelievedFirstFollowsTheModel(t *testing.T) {
	manifest, assessments := evalCorpus()
	a := assessments["cpu-1"]
	a.Hypotheses = []Hypothesis{{ID: "a", Signature: "retries", Rank: 1, Confidence: ConfidenceHigh, Score: 0.5}, {ID: "b", Signature: "cold_start", Rank: 2, Confidence: ConfidenceHigh, Score: 1.5, SecondaryTo: "a"}, {ID: "c", Signature: "resource_pressure", Rank: 3, Confidence: ConfidenceMedium, Score: 1}}
	assessments["cpu-1"] = a
	split := ""
	for _, trial := range manifest.Trials {
		if trial.ID == "cpu-1" {
			split = EvalSplit(trial.Seed)
			manifest.Trials = []EvalTrial{trial}
		}
	}
	for want, model := range map[string]*ConfidenceModel{"a": nil, "c": testConfidenceModel(nil)} {
		firsts, unlabelled := believedFirst(manifest, assessments, split, model)
		if len(firsts) != 1 || unlabelled != 0 || firsts[0].hypothesis.ID != want || firsts[0].correct != (want == "c") {
			t.Errorf("%s: %+v", want, firsts)
		}
	}
	// A cause lifted above the dependency it is behind is first though less sure,
	// before a model lowers any word and after.
	a.Graph = downstreamGraph(t)
	near := Hypothesis{ID: "near", Signature: "downstream_slowdown", Rank: 2, Confidence: ConfidenceHigh, Score: 1.5, Symptoms: []string{"s"}, Nodes: []string{DependencyNodeID("http:payments")}}
	deep := Hypothesis{ID: "deep", Signature: "resource_pressure", Rank: 1, Confidence: ConfidenceLow, Score: 0.6, Symptoms: []string{"s"}, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}, Chain: []ChainStep{{From: "x", To: "s", Relation: RelationPrecedes}}}
	a.Hypotheses = []Hypothesis{deep, near}
	for _, model := range []*ConfidenceModel{nil, testConfidenceModel(nil)} {
		if firsts, _ := believedFirst(manifest, map[string]Assessment{"cpu-1": a}, split, model); len(firsts) != 1 || firsts[0].hypothesis.ID != "deep" {
			t.Errorf("with a model %t: %+v", model != nil, firsts)
		}
	}
	if assessments["cpu-1"].Hypotheses[0].Confidence != ConfidenceHigh {
		t.Error("the assessment itself was changed")
	}
}
