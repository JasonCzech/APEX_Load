package rca

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const checkoutP95 = "transaction/checkout/p95_ms"

func scriptChange(group string) RunChange {
	return RunChange{Kind: ChangeScript, Scope: group, Before: "aaaa", After: "bbbb"}
}

// comparedRun is a run at 260 ms against a baseline, and earlier runs, whose
// usual latencies are given.
func comparedRun(t *testing.T, changes []RunChange, usual ...float64) Assessment {
	t.Helper()
	rng := rand.New(rand.NewSource(23))
	latency := func(ms float64) []Series { return []Series{detectSeries(checkoutP95, noisy(rng, 60, ms, 5))} }
	baseline := &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(60), Series: latency(usual[0])}
	for _, ms := range usual[1:] {
		baseline.History = append(baseline.History, SummarizeRun("earlier", oneLevel(60), latency(ms), DefaultDetectParams))
	}
	return Analyze(AnalysisInput{Changes: changes, Detection: DetectionInput{Levels: oneLevel(60), Series: latency(260), Baseline: baseline}}, NewBudgeter(DefaultBudget, nil, nil))
}

func TestChangeIntroduced(t *testing.T) {
	steady := []float64{200, 201, 199, 202}
	runtime := RunChange{Kind: ChangeRuntimeSetting, Scope: "shop", Subject: "http.timeout_ms"}
	unsaid := RunChange{Kind: ChangeBuild, Scope: ChangeScopeRun, Before: ChangeUnrecorded, After: "cccc"}
	doubtful := RunChange{Kind: ChangeScript, Scope: "shop", Before: "aaaa", After: "bbbb", Uncertain: true}
	for name, tc := range map[string]struct {
		changes    []RunChange
		usual      []float64
		confidence string
	}{
		"one change, and history shows it":   {[]RunChange{scriptChange("shop")}, steady, ConfidenceMedium},
		"the same change in two groups":      {[]RunChange{scriptChange("shop"), scriptChange("search")}, steady, ConfidenceMedium},
		"one change against one run":         {[]RunChange{scriptChange("shop")}, steady[:1], ConfidenceLow},
		"one change against two runs":        {[]RunChange{scriptChange("shop")}, steady[:2], ConfidenceLow},
		"two changes":                        {[]RunChange{scriptChange("shop"), runtime}, steady, ConfidenceLow},
		"one change, another not recorded":   {[]RunChange{scriptChange("shop"), unsaid}, steady, ConfidenceLow},
		"one that may be of no consequence":  {[]RunChange{doubtful}, steady, ConfidenceLow},
		"one change, and data loaded again":  {[]RunChange{scriptChange("shop"), {Kind: ChangeData, Scope: "shop", Subject: "users", Uncertain: true}}, steady, ConfidenceMedium},
		"only data loaded again":             {[]RunChange{{Kind: ChangeData, Scope: "shop", Subject: "users", Uncertain: true}}, steady, ConfidenceLow},
		"nothing known to have changed":      {[]RunChange{unsaid}, steady, ""},
		"identical runs":                     {nil, steady, ""},
		"no slower than earlier runs varied": {[]RunChange{scriptChange("shop")}, []float64{200, 290, 230, 260}, ""},
		"no slower than one of them":         {[]RunChange{scriptChange("shop")}, []float64{200, 260, 210, 235}, ""},
		"steady at the edge of them":         {[]RunChange{scriptChange("shop")}, []float64{170, 260, 200, 230}, ""},
		"no slower than the baseline":        {[]RunChange{scriptChange("shop")}, []float64{260, 261, 259}, ""},
		"no slower than two of five":         {[]RunChange{scriptChange("shop")}, []float64{200, 200, 200, 260, 261}, ""},
		"slower than two of five":            {[]RunChange{scriptChange("shop")}, []float64{200, 200, 200, 225, 226}, ConfidenceMedium},
		"no slower than the odd one of five": {[]RunChange{scriptChange("shop")}, []float64{200, 200, 200, 201, 260}, ConfidenceMedium},
		// The change before the baseline slowed it; this one did not.
		"as slow as the baseline already was":  {[]RunChange{scriptChange("shop")}, []float64{260, 200, 201, 199, 202}, ""},
		"as slow as the last two already were": {[]RunChange{scriptChange("shop")}, []float64{260, 260, 200, 201, 199}, ""},
		"slower again than a slowed baseline":  {[]RunChange{scriptChange("shop")}, []float64{225, 200, 201, 199, 202}, ConfidenceMedium},
	} {
		t.Run(name, func(t *testing.T) {
			a := comparedRun(t, tc.changes, tc.usual...)
			h := hypothesisFor(a.Hypotheses, signatures.ChangeIntroduced.Name)
			if tc.confidence == "" {
				if h != nil || len(a.Hypotheses) != 0 {
					t.Fatalf("%+v", a.Hypotheses)
				}
				return
			}
			if h == nil || h.Confidence != tc.confidence || a.Outcome != OutcomeSupported || h.Rank != 1 || len(h.Symptoms) == 0 || len(h.Supporting) == 0 || h.Supporting[0].Kind != EvidenceRunProvenance {
				t.Fatalf("%+v\n%+v", h, a.Anomalies)
			}
			if v := a.Verdicts[0].Signatures[0]; v.Signature != h.Signature || v.HypothesisID != h.ID || slices.Contains(a.Verdicts[0].NotApplicable, h.Signature) {
				t.Fatalf("%+v", a.Verdicts[0])
			}
		})
	}
}

// What the run itself explains needs no change since the baseline, on
// whichever scope it was found.
func TestChangeIntroducedOnlyWithoutAnInRunCause(t *testing.T) {
	series := []Series{detectSeries(checkoutP95, nil)}
	at := func(from, to int) Anomaly {
		return Anomaly{Series: checkoutP95, Direction: DirectionIncrease, Onset: detectStart.Add(time.Duration(from) * detectBucket), End: detectStart.Add(time.Duration(to) * detectBucket)}
	}
	load, inRun := at(10, 40), at(20, 40)
	load.ID, load.Scope, load.PeakZ = "load", ScopeLoad, 9
	inRun.ID, inRun.Scope = "time", ScopeTime
	for name, tc := range map[string]struct {
		explains string
		edit     func(*Anomaly)
		want     bool
	}{
		"explained itself":             {"load", nil, false},
		"explained as a change in run": {"time", nil, false},
		"another change explained":     {"time", func(a *Anomaly) { a.Onset, a.End = detectStart, detectStart.Add(detectBucket) }, true},
		"the other way":                {"time", func(a *Anomaly) { a.Direction = DirectionDecrease }, true},
		"nothing explained":            {"", nil, true},
	} {
		other := inRun
		if tc.edit != nil {
			tc.edit(&other)
		}
		a := Assessment{Anomalies: []Anomaly{load, other}, Validity: Validity{Verdict: ValidityValid}}
		if tc.explains != "" {
			a.Hypotheses = []Hypothesis{{ID: "cpu", Signature: "resource_pressure", Symptoms: []string{tc.explains}, Confidence: ConfidenceLow}}
		}
		a.listChanges([]RunChange{scriptChange("shop")})
		a.introduce(series, nil)
		if got := hypothesisFor(a.Hypotheses, signatures.ChangeIntroduced.Name) != nil; got != tc.want || len(a.Changes) != 1 {
			t.Errorf("%s: %+v", name, a.Hypotheses)
		}
	}
}

// A run nothing was asked of says nothing of what explains it, though what
// changed is still listed.
func TestChangeIntroducedOnlyOnceCausesWereJudged(t *testing.T) {
	rng := rand.New(rand.NewSource(23))
	latency := func(ms float64) []Series { return []Series{detectSeries(checkoutP95, noisy(rng, 60, ms, 5))} }
	input := AnalysisInput{Changes: []RunChange{scriptChange("shop")}, Detection: DetectionInput{Levels: oneLevel(60), Series: latency(260),
		Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(60), Series: latency(200)}}}
	skipped, judged := false, false
	for reads := 1; reads < 400; reads++ {
		// The wall time runs out at each reading of the clock in turn.
		left, now := reads, detectStart
		a := Analyze(input, NewBudgeter(Budget{MaxWallTime: time.Hour, MaxSeries: DefaultBudget.MaxSeries, MaxSeriesPoints: DefaultBudget.MaxSeriesPoints}, func() time.Time {
			if left--; left < 0 {
				return now.Add(2 * time.Hour)
			}
			return now
		}, nil))
		h := hypothesisFor(a.Hypotheses, signatures.ChangeIntroduced.Name)
		if slices.ContainsFunc(a.Limitations, func(l Limitation) bool { return strings.HasPrefix(l.Detail, "hypotheses: ") }) {
			skipped = skipped || len(a.Anomalies) > 0
			if h != nil || a.Outcome != OutcomeInsufficientEvidence || len(a.Changes) != 1 {
				t.Fatalf("after %d readings: %s %+v", reads, a.Outcome, a.Hypotheses)
			}
		} else if h != nil {
			judged = true
			break
		}
	}
	if !skipped || !judged {
		t.Fatalf("skipped %v, judged %v", skipped, judged)
	}
}

func TestOrderRunChanges(t *testing.T) {
	var many []RunChange
	for _, kind := range []string{ChangeGenerators, ChangeData, ChangePacing, ChangeRuntimeSetting, ChangeRelease, ChangeBuild} {
		many = append(many, RunChange{Kind: kind, Scope: ChangeScopeRun, Before: "1", After: "2"})
	}
	many = append(many, RunChange{Kind: ChangeScript, Scope: "b", Before: ChangeUnrecorded, After: ChangeUnrecorded}, scriptChange("b"), scriptChange("a"), scriptChange("a"))
	var got []string
	for _, c := range OrderRunChanges(many) {
		got = append(got, c.Kind+"@"+c.Scope)
		if len(c.Evidence) != 1 || c.Evidence[0].ID == "" || !strings.HasPrefix(c.Evidence[0].Locator, "manifest.json#provenance/"+c.Kind) {
			t.Errorf("%+v", c.Evidence)
		}
	}
	if want := "script@a, b build@run release@run runtime_setting@run pacing@run data@run generators@run script@b"; strings.Join(got, " ") != want {
		t.Fatalf("%q", got)
	}
}

func TestRollingReference(t *testing.T) {
	o := &detectOutput{params: DefaultDetectParams}
	ref := func(median, scale float64) reference { return reference{median: median, scale: scale} }
	for name, tc := range map[string]struct {
		refs   []reference
		median float64
		runs   int
		scale  float64
		apart  func(float64) bool
	}{
		"two are too few":        {[]reference{ref(100, 5), ref(200, 9)}, 100, 0, 5, func(s float64) bool { return s == 0 }},
		"runs alike":             {[]reference{ref(100, 5), ref(100, 5), ref(100, 5)}, 100, 3, 5, func(s float64) bool { return s == 0 }},
		"runs apart say nothing": {[]reference{ref(100, 5), ref(140, 5), ref(120, 5)}, 120, 3, 5, func(s float64) bool { return s > 50 && s < 70 }},
		"one odd run is one run": {[]reference{ref(400, 90), ref(100, 5), ref(101, 5), ref(99, 5), ref(100, 5)}, 100, 5, 5, func(s float64) bool { return s > 0 && s < 6 }},
	} {
		if got, runs := o.rolling(tc.refs); got.median != tc.median || runs != tc.runs || got.scale != tc.scale || !tc.apart(got.apart) {
			t.Errorf("%s: %+v over %d", name, got, runs)
		}
	}
	// What changed in an earlier run's last buckets is left out of its spread, as it
	// is of the baseline run's own.
	short := detectSeries(checkoutP95, stepped(rand.New(rand.NewSource(1)), 12, 8, 200, 900, 5))
	if got, ok := SummarizeRun("earlier", oneLevel(12), []Series{short}, DefaultDetectParams).at(short, oneLevel(12)[0], .05); !ok || got.scale > 20 || math.Abs(got.median-200) > 20 {
		t.Errorf("%+v %v", got, ok)
	}
	// A run measured on other buckets, or never at that load, is not one more.
	s := detectSeries(checkoutP95, noisy(rand.New(rand.NewSource(1)), 60, 200, 5))
	run := SummarizeRun("earlier", oneLevel(60), []Series{s}, DefaultDetectParams)
	coarse := s
	coarse.Bucket *= 6
	if _, ok := run.at(s, oneLevel(60)[0], .05); !ok {
		t.Error("not found")
	}
	if _, ok := run.at(coarse, oneLevel(60)[0], .05); ok {
		t.Error("other buckets")
	}
	if _, ok := run.at(s, LoadLevel{VUsers: 500}, .05); ok {
		t.Error("another load")
	}
}

// Runs of another length may have a series on wider buckets, which are not
// compared: that the baseline run stood alone is said.
func TestEarlierRunsOnOtherBucketsAreMissed(t *testing.T) {
	rng := rand.New(rand.NewSource(23))
	latency := func() []Series { return []Series{detectSeries(checkoutP95, noisy(rng, 60, 200, 5))} }
	for wide, said := range map[int]bool{0: false, 1: false, 2: true, 3: true} {
		baseline := &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(60), Series: latency()}
		for i := range 3 {
			of := latency()
			if i < wide {
				of[0] = coarsenTo(of[0], 2*of[0].Bucket)
			}
			baseline.History = append(baseline.History, SummarizeRun("earlier", oneLevel(60), of, DefaultDetectParams))
		}
		_, _, limitations := detect(t, DetectionInput{Levels: oneLevel(60), Series: latency(), Baseline: baseline})
		if hasLimitation(limitations, LimitationRollingInsufficient) != said {
			t.Errorf("%d of 3 on wider buckets: %+v", wide, limitations)
		}
	}
}

// A script that only another load group runs is a weaker lead than one of the
// group that slowed.
func TestAChangeOfAnotherLoadGroupIsLow(t *testing.T) {
	symptom := Anomaly{ID: "load", Series: checkoutP95, Scope: ScopeLoad, Direction: DirectionIncrease, Onset: detectStart, End: detectStart.Add(time.Hour), PeakZ: 9, Baseline: BaselineRef{Runs: RollingMinRuns}}
	reloaded := func(group string) RunChange {
		return RunChange{Kind: ChangeData, Scope: group, Subject: "users", Uncertain: true}
	}
	for name, tc := range map[string]struct {
		changes    []RunChange
		ran        []string
		confidence string
		says       string
	}{
		"its own":        {[]RunChange{scriptChange("shop")}, []string{"shop"}, ConfidenceMedium, ""},
		"one of its own": {[]RunChange{scriptChange("shop"), scriptChange("search")}, []string{"api", "search"}, ConfidenceMedium, ""},
		"another's":      {[]RunChange{scriptChange("shop")}, []string{"api", "search"}, ConfidenceLow, "nothing changed in the load groups that ran checkout"},
		"another's, and its own rows loaded again": {[]RunChange{scriptChange("shop"), reloaded("api")}, []string{"api"}, ConfidenceLow, "nothing but data that was loaded again changed in the load groups that ran checkout"},
		"its own, and another's rows loaded again": {[]RunChange{scriptChange("shop"), reloaded("api")}, []string{"shop"}, ConfidenceMedium, ""},
		"only its own rows loaded again":           {[]RunChange{reloaded("api")}, []string{"api"}, ConfidenceLow, ""},
		"the run's":                                {[]RunChange{scriptChange(ChangeScopeRun)}, []string{"api"}, ConfidenceMedium, ""},
		"no group recorded":                        {[]RunChange{scriptChange("shop")}, nil, ConfidenceMedium, ""},
	} {
		a := Assessment{Anomalies: []Anomaly{symptom}, Validity: Validity{Verdict: ValidityValid}}
		a.listChanges(tc.changes)
		a.introduce([]Series{detectSeries(checkoutP95, nil)}, map[string][]string{"transaction/checkout": tc.ran})
		if h := hypothesisFor(a.Hypotheses, signatures.ChangeIntroduced.Name); h == nil || h.Confidence != tc.confidence || reasonWith(h.ConfidenceReasons, "changed in the load groups that ran") != (tc.says != "") || !reasonWith(h.ConfidenceReasons, tc.says) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// With no room left for it, that what changed may be behind a difference is said.
func TestAFullListSaysThatChangesWereLeftOut(t *testing.T) {
	a := Assessment{Anomalies: []Anomaly{{ID: "load", Series: checkoutP95, Scope: ScopeLoad, Direction: DirectionIncrease, Onset: detectStart, End: detectStart.Add(time.Hour)}}, Hypotheses: make([]Hypothesis, MaxHypotheses)}
	a.listChanges([]RunChange{scriptChange("shop")})
	a.introduce([]Series{detectSeries(checkoutP95, nil)}, nil)
	if len(a.Hypotheses) != MaxHypotheses || !hasLimitation(a.Limitations, LimitationHypothesesTruncated) {
		t.Fatalf("%d %+v", len(a.Hypotheses), a.Limitations)
	}
}

// It is placed below all that is more certain, also below a dependency that a less
// certain cause is put before.
func TestChangeIntroducedRanksByItsConfidence(t *testing.T) {
	for name, tc := range map[string]struct {
		confidences []string
		at          int
	}{
		"a less certain cause put first": {[]string{ConfidenceLow, ConfidenceHigh, ConfidenceMedium, ConfidenceLow}, 3},
		"in order":                       {[]string{ConfidenceHigh, ConfidenceMedium, ConfidenceLow}, 2},
		"all less certain":               {[]string{ConfidenceLow, ConfidenceLow}, 0},
		"nothing else":                   {nil, 0},
	} {
		a := comparedRun(t, []RunChange{scriptChange("shop")}, 200, 201, 199, 202)
		added := a.Hypotheses[0]
		if added.Confidence != ConfidenceMedium {
			t.Fatalf("%+v", added)
		}
		a.Hypotheses = nil
		for i, c := range tc.confidences {
			a.Hypotheses = append(a.Hypotheses, Hypothesis{ID: fmt.Sprint(i), Confidence: c, Rank: i + 1})
		}
		a.introduce([]Series{detectSeries(checkoutP95, nil)}, nil)
		if len(a.Hypotheses) != len(tc.confidences)+1 || a.Hypotheses[tc.at].Signature != signatures.ChangeIntroduced.Name || a.Hypotheses[tc.at].Rank != tc.at+1 {
			t.Errorf("%s: %+v", name, a.Hypotheses)
		}
	}
}

// One hypothesis covers both groups' symptoms, and says for which it is not as sure.
func TestAChangeInOneGroupSaysItIsUnsureOfTheOthers(t *testing.T) {
	rng := rand.New(rand.NewSource(29))
	both := func(ms float64) []Series {
		return []Series{detectSeries(checkoutP95, noisy(rng, 60, ms, 5)), detectSeries("transaction/search/p95_ms", noisy(rng, 60, ms, 5))}
	}
	baseline := &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(60), Series: both(200)}
	for _, ms := range []float64{201, 199, 202} {
		baseline.History = append(baseline.History, SummarizeRun("earlier", oneLevel(60), both(ms), DefaultDetectParams))
	}
	a := Analyze(AnalysisInput{Changes: []RunChange{scriptChange("shop")}, Detection: DetectionInput{Levels: oneLevel(60), Series: both(260), Baseline: baseline}}, NewBudgeter(DefaultBudget, nil, nil))
	if len(a.Hypotheses) != 1 || len(a.Hypotheses[0].Symptoms) != 2 || a.Hypotheses[0].Confidence != ConfidenceMedium || len(a.Hypotheses[0].Limitations) != 0 {
		t.Fatalf("%+v", a.Hypotheses)
	}
	a.Hypotheses = nil
	a.introduce(both(260), map[string][]string{"transaction/checkout": {"shop"}, "transaction/search": {"other"}})
	if len(a.Hypotheses) != 1 || a.Hypotheses[0].Confidence != ConfidenceMedium || !slices.Equal(a.Hypotheses[0].Limitations, []string{"for search the confidence is low: nothing changed in the load groups that ran it"}) {
		t.Fatalf("%+v", a.Hypotheses)
	}
}
