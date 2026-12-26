package rca

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// What ships is null or a model that parses. One of other scores may ship: the
// engine then says it is stale.
func TestEmbeddedConfidenceModel(t *testing.T) {
	m, err := parseConfidenceModel(confidenceModelFile)
	if err != nil {
		t.Fatal(err)
	}
	if m == nil && EngineVersion() != ScoringFingerprint() {
		t.Fatal("the engine version names a model there is none of")
	}
	if m != nil && !strings.HasPrefix(EngineVersion(), ScoringFingerprint()+"+confidence.") {
		t.Fatal("the engine version does not name the model")
	}
}

func testConfidenceModel(edit func(*ConfidenceModel)) *ConfidenceModel {
	precision := NewRate(19, 20)
	m := &ConfidenceModel{Version: "confidence.v1", CorpusDigest: "sha256:corpus", ScoringFingerprint: DefaultParams.ConfidenceFingerprint(), CalibrationTrials: 48, HeldOutTrials: 112, Intercept: -2, Slope: 4,
		Tiers: []ConfidenceTier{{Word: ConfidenceHigh, MinimumProbability: 0.9, Precision: &precision}, {Word: ConfidenceMedium, MinimumProbability: 0.6}, {Word: ConfidenceLow}}}
	if edit != nil {
		edit(m)
	}
	return m
}

func TestParseConfidenceModel(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*ConfidenceModel)
		bad  bool
	}{
		"whole":               {},
		"no tier for high":    {edit: func(m *ConfidenceModel) { m.Tiers = m.Tiers[1:] }},
		"no fingerprint":      {func(m *ConfidenceModel) { m.ScoringFingerprint = "" }, true},
		"no trials":           {func(m *ConfidenceModel) { m.CalibrationTrials = 0 }, true},
		"falls with score":    {func(m *ConfidenceModel) { m.Slope = -1 }, true},
		"unknown word":        {func(m *ConfidenceModel) { m.Tiers[0].Word = "certain" }, true},
		"word twice":          {func(m *ConfidenceModel) { m.Tiers[1].Word = ConfidenceHigh }, true},
		"high under medium":   {func(m *ConfidenceModel) { m.Tiers[0].MinimumProbability = 0.5 }, true},
		"no probability":      {func(m *ConfidenceModel) { m.Tiers[0].MinimumProbability = 1.5 }, true},
		"low needs something": {func(m *ConfidenceModel) { m.Tiers[2].MinimumProbability = 0.1 }, true},
		"too few to measure":  {func(m *ConfidenceModel) { r := NewRate(9, 9); m.Tiers[0].Precision = &r }, true},
		"interval edited":     {func(m *ConfidenceModel) { m.Tiers[0].Precision.Low = 0.9 }, true},
	} {
		body, _ := json.Marshal(testConfidenceModel(tc.edit))
		if m, err := parseConfidenceModel(body); (err != nil) != tc.bad || (m == nil) != tc.bad {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
	for _, body := range []string{"", "null null", `{"unknown":1}`} {
		if m, err := parseConfidenceModel([]byte(body)); err == nil || m != nil {
			t.Errorf("%q: %+v", body, m)
		}
	}
	if m, err := parseConfidenceModel([]byte("null\n")); m != nil || err != nil {
		t.Fatalf("%+v %v", m, err)
	}
}

// The model lowers a word, never raises one, and gives none the trials do not
// support. Scores 0.5, 0.75, 1.25 are 50%, 73% and 95% probable.
func TestConfidenceModelOnlyLowers(t *testing.T) {
	noHigh := func(m *ConfidenceModel) { m.Tiers = m.Tiers[1:] }
	for _, tc := range []struct {
		word  string
		score float64
		edit  func(*ConfidenceModel)
		want  string
		p     float64
	}{
		{ConfidenceHigh, 1.25, nil, ConfidenceHigh, 0.953},
		{ConfidenceHigh, 0.75, nil, ConfidenceMedium, 0.731},
		{ConfidenceHigh, 0.5, nil, ConfidenceLow, 0.5},
		{ConfidenceMedium, 1.25, nil, ConfidenceMedium, 0.953},
		{ConfidenceLow, 1.25, nil, ConfidenceLow, 0.953},
		{ConfidenceHigh, 1.25, noHigh, ConfidenceMedium, 0.953},
	} {
		h := Hypothesis{Confidence: tc.word, Score: tc.score, ConfidenceCap: &ConfidenceCap{}}
		testConfidenceModel(tc.edit).judge(&h)
		lowered := tc.want != tc.word
		if h.Confidence != tc.want || h.Probability == nil || *h.Probability != tc.p || (len(h.ConfidenceReasons) == 1) != lowered || (h.ConfidenceCap == nil) != lowered {
			t.Errorf("%s at %g: %+v", tc.word, tc.score, h)
		}
	}
	h := Hypothesis{Confidence: ConfidenceHigh}
	(*ConfidenceModel)(nil).judge(&h)
	if h.Confidence != ConfidenceHigh || h.Probability != nil {
		t.Fatalf("%+v", h)
	}
}

// Without a model, or with one of other scores, the rules' words stand and one
// limitation says so; a model in effect is stated and its order holds.
func TestAnalyzeWithAConfidenceModel(t *testing.T) {
	r := newGeneratorRun(1, 1200, "gen-1")
	r.use("gen-1", "ephemeral_port_pct", step(40, 95, 1140), setPorts)
	r.cpu(step(30, 90, 1130))
	rules := r.analyze()
	words := func(a Assessment) (out []string) {
		for _, h := range a.Hypotheses {
			out = append(out, h.Signature+" "+h.Confidence)
		}
		return out
	}
	stale := testConfidenceModel(func(m *ConfidenceModel) { m.ScoringFingerprint = "another" })
	strict := testConfidenceModel(func(m *ConfidenceModel) { m.Intercept = -50 })
	for _, tc := range []struct {
		name  string
		model *ConfidenceModel
		code  string
	}{{"none", nil, LimitationConfidenceUncalibrated}, {"stale", stale, LimitationConfidenceModelStale}} {
		a := analyze(r.input(), DefaultParams, nil, tc.model)
		if !slices.Equal(words(a), words(rules)) || a.ConfidenceModel != nil || a.Hypotheses[0].Probability != nil || !hasLimitation(a.Limitations, tc.code) {
			t.Errorf("%s: %v %+v", tc.name, words(a), a.Limitations)
		}
	}
	a := analyze(r.input(), DefaultParams, nil, strict)
	if a.ConfidenceModel != strict || len(a.Hypotheses) != len(rules.Hypotheses) || hasLimitation(a.Limitations, LimitationConfidenceUncalibrated) || hasLimitation(a.Limitations, LimitationConfidenceModelStale) || hasLimitation(a.Limitations, LimitationValidityCapsConfidence) {
		t.Fatalf("%v %+v", words(a), a.Limitations)
	}
	if len(a.Hypotheses) < 2 {
		t.Fatal("no second hypothesis to tell apart from the first")
	}
	lowered := false
	for i, h := range a.Hypotheses {
		// The model was measured on first hypotheses only.
		if h.Confidence != ConfidenceLow || (h.Probability != nil) != (i == 0) {
			t.Fatalf("%+v", h)
		}
		for _, reason := range h.ConfidenceReasons {
			lowered = lowered || i > 0 && strings.Contains(reason, "labelled trials")
			if strings.Contains(reason, "labelled trials") && strings.Contains(reason, "%") {
				t.Errorf("hypothesis %d: %q", i+1, reason)
			}
		}
	}
	if !lowered {
		t.Fatal("no second hypothesis had its word lowered")
	}
	// A word that claims nothing needs no caveat.
	if _, said := (*ConfidenceModel)(nil).unmeasuredConfidence(DefaultParams, a.Hypotheses); said {
		t.Fatal("low confidence was said to be uncalibrated")
	}
}

// trialsAt are n trials of a probability, right of them right.
func trialsAt(probability float64, word string, right, n int) []believed {
	var out []believed
	for i := range n {
		out = append(out, believed{Hypothesis{Confidence: word, Score: 2 * probability, Probability: &probability}, i < right})
	}
	return out
}

func TestReliability(t *testing.T) {
	// Ten trials each at 0.1, 0.3, 0.5, 0.7 and 0.9, of which 1, 3, 5, 7 and 4
	// were right: only the last is off, by half.
	trials := slices.Concat(trialsAt(0.9, ConfidenceHigh, 4, 10), trialsAt(0.1, ConfidenceLow, 1, 10), trialsAt(0.3, ConfidenceLow, 3, 10), trialsAt(0.5, ConfidenceMedium, 5, 9), trialsAt(0.5, ConfidenceLow, 0, 1), trialsAt(0.7, ConfidenceLow, 7, 10))
	r := reliabilityOf(trials, nil, 2)
	// The Brier score is the mean of p(1-p) where p holds (.09, .21, .25, .21)
	// and .4*.01+.6*.81 = .49 in the last.
	if r.Trials != 50 || r.Unlabelled != 2 || r.Basis != ReliabilityByProbability || r.BrierScore == nil || math.Abs(*r.BrierScore-0.25) > 1e-9 || math.Abs(*r.CalibrationError-0.1) > 1e-9 {
		t.Fatalf("%+v", r)
	}
	if len(r.Bins) != ReliabilityBins || r.Bins[4].Mean != 0.9 || r.Bins[4].Correct != NewRate(4, 10) || r.Bins[0].Correct != NewRate(1, 10) {
		t.Fatalf("%+v", r.Bins)
	}
	high, medium, low := r.Words[0], r.Words[1], r.Words[2]
	if high.Word != ConfidenceHigh || high.Status != PrecisionMeasured || *high.Precision != NewRate(4, 10) || medium.Status != PrecisionNotMeasured || medium.Precision != nil || medium.Trials != 9 || medium.Correct != 5 || *low.Precision != NewRate(11, 31) {
		t.Fatalf("%+v", r.Words)
	}

	// A score is no probability: the bins stay, what is measured of one goes.
	trials[7].hypothesis.Probability = nil
	r = reliabilityOf(trials, nil, 0)
	if r.Basis != ReliabilityByScore || r.BrierScore != nil || r.CalibrationError != nil || len(r.Bins) != ReliabilityBins || r.Bins[4].Mean != 1.8 {
		t.Fatalf("%+v", r)
	}

	// Equal values stay together, whatever their order; few trials make few bins.
	for _, tc := range []struct {
		trials []believed
		sizes  []int
	}{
		{nil, []int{}},
		{trialsAt(0.4, ConfidenceLow, 1, 3), []int{3}},
		{slices.Concat(trialsAt(0.8, ConfidenceLow, 1, 1), trialsAt(0.4, ConfidenceLow, 1, 1)), []int{1, 1}},
		{slices.Concat(trialsAt(0.2, ConfidenceLow, 0, 7), trialsAt(0.4, ConfidenceLow, 1, 1), trialsAt(0.6, ConfidenceLow, 1, 1), trialsAt(0.8, ConfidenceLow, 1, 1)), []int{7, 1, 2}},
	} {
		sizes := []int{}
		for _, b := range reliabilityOf(tc.trials, nil, 0).Bins {
			sizes = append(sizes, b.Correct.Total)
		}
		if !slices.Equal(sizes, tc.sizes) {
			t.Errorf("bins of %v, want %v", sizes, tc.sizes)
		}
	}
}

// Which trials count, and which first hypotheses are right.
func TestEvaluationReliabilityCountsFirstHypotheses(t *testing.T) {
	start := detectStart
	manifest, assessments := evalCorpus() // right: cpu-1, dns-1; wrong: cpu-2, cpu-3, ok-2; none: ok-1
	add := func(trial EvalTrial, names ...string) {
		trial.ID = fmt.Sprintf("more-%d", len(manifest.Trials))
		trial.Seed, trial.RunID, trial.Assessment, trial.FaultStart = "seed-"+trial.ID, "run-"+trial.ID, trial.ID+".json", &start
		manifest.Trials = append(manifest.Trials, trial)
		assessments[trial.ID] = evalAssessment(start, ConfidenceMedium, names...)
	}
	// A consequence is right, as it is no wrong conclusion.
	add(EvalTrial{Class: "pool", ExpectedSignatures: []EvalSignature{{Signature: "pool_exhaustion", Role: EvalRoleRoot}, {Signature: "retries", Role: EvalRoleConsequence}}}, "retries", "pool_exhaustion")
	// One that should have found nothing is wrong whatever it says; one that
	// expects only a verdict does not say.
	add(EvalTrial{Class: "cut", ExpectedOutcome: OutcomeInsufficientEvidence}, "retries")
	add(EvalTrial{Class: "generator", ExpectedValidity: ValiditySuspect}, "load_generator")
	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil {
		t.Fatal(err)
	}
	r := scores.Reliability
	got := [][2]int{}
	for _, w := range r.Words {
		got = append(got, [2]int{w.Correct, w.Trials})
	}
	if r.Trials != 7 || r.Unlabelled != 1 || r.Basis != ReliabilityByScore || !slices.Equal(got, [][2]int{{1, 2}, {2, 4}, {0, 1}}) {
		t.Fatalf("%+v", r)
	}
}
