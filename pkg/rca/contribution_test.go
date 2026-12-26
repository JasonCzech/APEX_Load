package rca

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// stepRun is a run of one transaction in 200 buckets of 20 instances each:
// steps give a step's mean duration per bucket and failures its failures.
func stepRun(transaction string, total func(i int) float64, steps map[string]func(i int) float64, failures map[string]func(i int) uint32) *StepEvidence {
	const n = 20
	e := &StepEvidence{}
	for i := 0; i < 200; i++ {
		at := detectStart.Add(time.Duration(i) * detectBucket)
		e.Windows = append(e.Windows, StepWindow{Start: at, End: at.Add(detectBucket)})
	}
	add := func(action string, ms func(int) float64, failed func(int) uint32) {
		s := StepSeries{Transaction: transaction, Action: action}
		for i := range e.Windows {
			c := StepCell{Window: int32(i), Count: n, SumMs: n * ms(i)}
			if failed != nil {
				c.Errors = failed(i)
			}
			s.Cells = append(s.Cells, c)
		}
		e.Series = append(e.Series, s)
	}
	add("", total, failures[""])
	for action, ms := range steps {
		add(action, ms, failures[action])
	}
	return e
}

func flat(ms float64) func(int) float64 { return func(int) float64 { return ms } }

func stepAt(before, after float64) func(int) float64 {
	return func(i int) float64 {
		if i >= 100 {
			return after
		}
		return before
	}
}

func checkoutAnomaly(t *testing.T, input AnalysisInput) (Assessment, Anomaly) {
	t.Helper()
	out := Analyze(input, nil)
	if len(out.Anomalies) != 1 {
		t.Fatalf("%d anomalies: %+v", len(out.Anomalies), out.Anomalies)
	}
	return out, out.Anomalies[0]
}

func TestContributionsNameTheSlowedStep(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	input := AnalysisInput{
		Detection: DetectionInput{Series: []Series{detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 200, 600, 4))}, Levels: oneLevel(200)},
		// 400 ms more in pay, 40 in cart, 10 outside requests.
		Steps: stepRun("checkout", stepAt(160, 610), map[string]func(int) float64{"cart": stepAt(40, 80), "pay": stepAt(60, 460), "order": flat(50)}, nil),
	}
	out, a := checkoutAnomaly(t, input)
	want := []Contribution{
		{Action: "pay", Node: ActionNodeID("pay"), DeltaMs: 400, SharePct: 400. / 450 * 100, Basis: ContributionEarlierIntervals},
		{Action: "cart", Node: ActionNodeID("cart"), DeltaMs: 40, SharePct: 40. / 450 * 100, Basis: ContributionEarlierIntervals},
		{Action: ContributionOther, DeltaMs: 10, SharePct: 10. / 450 * 100, Basis: ContributionEarlierIntervals},
	}
	checkContributions(t, a.Contributions, want, 1)
	if hasLimitation(out.Limitations, LimitationStepsCut) || hasLimitation(out.Limitations, LimitationStepsUnnamed) {
		t.Fatalf("%+v", out.Limitations)
	}
	// Nothing changed: nothing to account for.
	input.Detection.Series = []Series{detectSeries("transaction/checkout/p95_ms", noisy(rng, 200, 200, 4))}
	if out := Analyze(input, nil); len(out.Anomalies) != 0 || hasLimitation(out.Limitations, LimitationStepsCut) {
		t.Fatalf("steady run: %+v", out.Limitations)
	}
}

func checkContributions(t *testing.T, got, want []Contribution, tolerance float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Action != w.Action || g.Node != w.Node || g.Basis != w.Basis || math.Abs(g.DeltaMs-w.DeltaMs) > tolerance*5 || math.Abs(g.DeltaErrors-w.DeltaErrors) > tolerance*5 || math.Abs(g.SharePct-w.SharePct) > tolerance {
			t.Fatalf("%d: got %+v, want %+v", i, g, w)
		}
	}
}

// Steps that run at once each grew by the whole change: their shares pass
// 100% together and the remainder is the overlap.
func TestContributionsReportParallelOverlap(t *testing.T) {
	rng := rand.New(rand.NewSource(6))
	_, a := checkoutAnomaly(t, AnalysisInput{
		Detection: DetectionInput{Series: []Series{detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 200, 600, 4))}, Levels: oneLevel(200)},
		Steps:     stepRun("checkout", stepAt(100, 500), map[string]func(int) float64{"a": stepAt(100, 500), "b": stepAt(90, 490)}, nil),
	})
	checkContributions(t, a.Contributions, []Contribution{
		{Action: "a", Node: ActionNodeID("a"), DeltaMs: 400, SharePct: 100, Basis: ContributionEarlierIntervals},
		{Action: "b", Node: ActionNodeID("b"), DeltaMs: 400, SharePct: 100, Basis: ContributionEarlierIntervals},
		{Action: ContributionOther, DeltaMs: -400, SharePct: -100, Basis: ContributionEarlierIntervals},
	}, 1)
}

func TestContributionsOfAddedFailures(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	symptom := detectSeries("transaction/checkout/error_rate", stepped(rng, 200, 100, 1, 30, .3))
	symptom.Kind, symptom.Unit = SeriesErrorRate, "%"
	fails := func(before, after uint32) func(int) uint32 {
		return func(i int) uint32 { return uint32(stepAt(float64(before), float64(after))(i)) }
	}
	input := AnalysisInput{
		Detection: DetectionInput{Series: []Series{symptom}, Levels: oneLevel(200)},
		Steps: stepRun("checkout", flat(100), map[string]func(int) float64{"pay": flat(50), "cart": flat(50)},
			map[string]func(int) uint32{"": fails(1, 7), "pay": fails(0, 6), "cart": fails(1, 1)}),
	}
	_, a := checkoutAnomaly(t, input)
	if len(a.Contributions) != 1 || a.Contributions[0].Action != "pay" || a.Contributions[0].SharePct != 100 || math.Abs(a.Contributions[0].DeltaErrors-600) > 30 {
		t.Fatalf("%+v", a.Contributions)
	}
	// The transaction fails for a reason its requests do not report; one
	// stray failure of a step accounts for none of it.
	input.Steps = stepRun("checkout", flat(100), map[string]func(int) float64{"pay": flat(50)}, map[string]func(int) uint32{
		"": fails(0, 6), "pay": func(i int) uint32 { return uint32(min(max(i-149, 0), 1) * min(max(151-i, 0), 1)) }})
	out, a := checkoutAnomaly(t, input)
	if len(a.Contributions) != 0 || !hasLimitation(out.Limitations, LimitationStepsCut) {
		t.Fatalf("%+v %+v", a.Contributions, out.Limitations)
	}
	// A step that reports some of them leaves the rest in the remainder.
	input.Steps = stepRun("checkout", flat(100), map[string]func(int) float64{"pay": flat(50)}, map[string]func(int) uint32{"": fails(0, 8), "pay": fails(0, 2)})
	if _, a := checkoutAnomaly(t, input); len(a.Contributions) != 2 || math.Abs(a.Contributions[0].SharePct-25) > 1 || a.Contributions[1].Action != ContributionOther {
		t.Fatalf("%+v", a.Contributions)
	}
}

func TestContributionsAgainstTheBaselineRun(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	series := func(mean float64) []Series {
		return []Series{detectSeries("transaction/checkout/p95_ms", noisy(rng, 200, mean, 4))}
	}
	_, a := checkoutAnomaly(t, AnalysisInput{
		Detection: DetectionInput{Series: series(500), Levels: oneLevel(200),
			Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: series(200)}},
		Steps:         stepRun("checkout", flat(460), map[string]func(int) float64{"pay": flat(360), "new": flat(60)}, nil),
		BaselineSteps: stepRun("checkout", flat(160), map[string]func(int) float64{"pay": flat(100), "gone": flat(30)}, nil),
	})
	checkContributions(t, a.Contributions, []Contribution{
		{Action: "pay", Node: ActionNodeID("pay"), DeltaMs: 260, SharePct: 260. / 3, Basis: ContributionBaselineRun},
		{Action: "new", Node: ActionNodeID("new"), DeltaMs: 60, SharePct: 20, Basis: ContributionBaselineRun},
		{Action: "gone", Node: ActionNodeID("gone"), DeltaMs: -30, SharePct: -10, Basis: ContributionBaselineRun},
		{Action: ContributionOther, DeltaMs: 10, SharePct: 10. / 3, Basis: ContributionBaselineRun},
	}, 1)
}

func TestContributionGapsAreDisclosed(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	input := AnalysisInput{Detection: DetectionInput{Series: []Series{detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 200, 600, 4))}, Levels: oneLevel(200)}}
	// No request names the transaction.
	input.Steps = stepRun("checkout", stepAt(160, 560), nil, nil)
	if out, a := checkoutAnomaly(t, input); len(a.Contributions) != 0 || !hasLimitation(out.Limitations, LimitationStepsUnnamed) {
		t.Fatalf("%+v %+v", a.Contributions, out.Limitations)
	}
	// Its mean did not move, only its tail.
	input.Steps = stepRun("checkout", flat(160), map[string]func(int) float64{"pay": flat(100)}, nil)
	if out, a := checkoutAnomaly(t, input); len(a.Contributions) != 0 || !hasLimitation(out.Limitations, LimitationStepsCut) {
		t.Fatalf("%+v %+v", a.Contributions, out.Limitations)
	}
	// Steps were left out over a bound.
	input.Steps = stepRun("checkout", stepAt(160, 560), map[string]func(int) float64{"pay": stepAt(100, 500)}, nil)
	input.Steps.Dropped = []StepPair{{Transaction: "checkout", Action: "cart"}, {Transaction: "browse", Action: "search"}, {Transaction: "browse"}}
	if out, a := checkoutAnomaly(t, input); len(a.Contributions) != 1 || !hasLimitation(out.Limitations, LimitationStepsCut) {
		t.Fatalf("%+v %+v", a.Contributions, out.Limitations)
	}
}

func TestContributionsPublishTheLargestTen(t *testing.T) {
	steps := map[string]func(int) float64{}
	total := 0.0
	for i := 0; i < 14; i++ {
		grown := 60 + float64(i)
		steps[string(rune('a'+i))] = stepAt(10, 10+grown)
		total += grown
	}
	rng := rand.New(rand.NewSource(10))
	_, a := checkoutAnomaly(t, AnalysisInput{
		Detection: DetectionInput{Series: []Series{detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 200, 1200, 4))}, Levels: oneLevel(200)},
		Steps:     stepRun("checkout", stepAt(140, 140+total), steps, nil),
	})
	if n := len(a.Contributions); n != MaxContributions+1 || a.Contributions[0].Action != "n" || a.Contributions[n-1].Action != ContributionOther || math.Abs(a.Contributions[n-1].DeltaMs-(60+61+62+63)) > 5 {
		t.Fatalf("%+v", a.Contributions)
	}
}

func TestKeepContributionsFoldsTheSmallest(t *testing.T) {
	anomalies := []Anomaly{
		{ID: "a", Contributions: []Contribution{{Action: "x", Node: "action:x", DeltaMs: 80, SharePct: 80}, {Action: "y", Node: "action:y", DeltaMs: 15, SharePct: 15}, {Action: ContributionOther, DeltaMs: 5, SharePct: 5}}},
		{ID: "b", Contributions: []Contribution{{Action: "z", Node: "action:z", DeltaMs: 6, SharePct: 60}, {Action: ContributionOther, DeltaMs: 4, SharePct: 40}}},
	}
	kept := KeepContributions(anomalies, 1)
	if c := kept[0].Contributions; len(c) != 2 || c[0].Action != "x" || c[1].Action != ContributionOther || c[1].DeltaMs != 20 || c[1].SharePct != 20 {
		t.Fatalf("%+v", c)
	}
	if len(kept[1].Contributions) != 0 || len(anomalies[1].Contributions) != 2 || len(anomalies[0].Contributions) != 3 {
		t.Fatalf("%+v / %+v", kept[1], anomalies)
	}
	if c := KeepContributions(anomalies, 0); len(c[0].Contributions) != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestCapacityIgnoresDetailSeries(t *testing.T) {
	s := detectSeries("action/pay/p95_ms", noisy(rand.New(rand.NewSource(1)), 120, 100, 1))
	levels := []LoadLevel{}
	for i := 0; i < 4; i++ {
		levels = append(levels, LoadLevel{Start: detectStart.Add(time.Duration(i*30) * detectBucket), End: detectStart.Add(time.Duration(i*30+30) * detectBucket), VUsers: float64(10 * (i + 1))})
	}
	if len(capacitiesOf(levels, s)) != 1 {
		t.Fatal("no fit")
	}
	s.Role = RoleDetail
	if len(capacitiesOf(levels, s)) != 0 {
		t.Fatal("a detail series was fitted")
	}
}

// loadRun compares a run whose checkout slowed by 100 ms with its baseline.
func loadRun(t *testing.T, run, baseline *StepEvidence) (Assessment, Anomaly) {
	rng := rand.New(rand.NewSource(18))
	series := func(mean float64) []Series {
		return []Series{detectSeries("transaction/checkout/p95_ms", noisy(rng, 200, mean, 4))}
	}
	return checkoutAnomaly(t, AnalysisInput{
		Detection: DetectionInput{Series: series(500), Levels: oneLevel(200),
			Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: series(200)}},
		Steps: run, BaselineSteps: baseline,
	})
}

// A baseline whose requests name no transaction says nothing of its steps.
func TestContributionsNeedTheBaselinesStepsNamed(t *testing.T) {
	out, a := loadRun(t, stepRun("checkout", flat(460), map[string]func(int) float64{"pay": flat(400), "cart": flat(50)}, nil), stepRun("checkout", flat(160), nil, nil))
	if len(a.Contributions) != 0 || !slices.ContainsFunc(out.Limitations, func(l Limitation) bool {
		return l.Code == LimitationStepsUnnamed && strings.Contains(l.Detail, "baseline")
	}) {
		t.Fatalf("%+v %+v", a.Contributions, out.Limitations)
	}
}

// A step one side left out over a bound was not absent there.
func TestStepsDroppedOnOneSideStayInTheRemainder(t *testing.T) {
	baseline := stepRun("checkout", flat(1000), map[string]func(int) float64{"cart": flat(50)}, nil)
	baseline.Dropped = []StepPair{{Transaction: "checkout", Action: "slow"}}
	_, a := loadRun(t, stepRun("checkout", flat(1100), map[string]func(int) float64{"cart": flat(60), "slow": flat(800)}, nil), baseline)
	if len(a.Contributions) != 2 || a.Contributions[0].Action != "cart" || a.Contributions[1].Action != ContributionOther || math.Abs(a.Contributions[1].DeltaMs-90) > 1 {
		t.Fatalf("%+v", a.Contributions)
	}
	// All its steps, or the transaction itself, were left out: say that, not
	// that its requests name no transaction.
	for _, dropped := range [][]StepPair{{{Transaction: "checkout", Action: "slow"}}, {{Transaction: "checkout"}}} {
		run := stepRun("checkout", flat(1100), nil, nil)
		if dropped[0].Action == "" {
			run = stepRun("browse", flat(10), map[string]func(int) float64{"search": flat(10)}, nil)
		}
		run.Dropped = dropped
		out, a := loadRun(t, run, nil)
		if len(a.Contributions) != 0 || !hasLimitation(out.Limitations, LimitationStepsCut) || hasLimitation(out.Limitations, LimitationStepsUnnamed) {
			t.Fatalf("%v: %+v %+v", dropped, a.Contributions, out.Limitations)
		}
	}
	// A transaction missing from the step evidence is said to be.
	if out, _ := loadRun(t, stepRun("browse", flat(10), map[string]func(int) float64{"search": flat(10)}, nil), nil); !hasLimitation(out.Limitations, LimitationStepsUnnamed) {
		t.Fatalf("%+v", out.Limitations)
	}
}

func TestContributionsOmitARoundingRemainder(t *testing.T) {
	_, a := loadRun(t, stepRun("checkout", flat(300.1), map[string]func(int) float64{"a": flat(100.1), "b": flat(200)}, nil), stepRun("checkout", flat(200), map[string]func(int) float64{"a": flat(80), "b": flat(120)}, nil))
	if len(a.Contributions) != 2 || a.Contributions[1].Action == ContributionOther {
		t.Fatalf("%+v", a.Contributions)
	}
}

// A change shorter than the windows its steps were counted on is said to be.
func TestStepWindowsWiderThanTheChangeAreSaid(t *testing.T) {
	evidence := &StepEvidence{Windows: []StepWindow{{detectStart, detectStart.Add(32 * time.Second)}, {detectStart.Add(32 * time.Second), detectStart.Add(64 * time.Second)}},
		Series: []StepSeries{{Transaction: "checkout", Cells: []StepCell{{0, 640, 0, 64_000}, {1, 640, 0, 90_000}}}, {Transaction: "checkout", Action: "pay", Cells: []StepCell{{0, 640, 0, 6_400}, {1, 640, 0, 32_000}}}}}
	a := Anomaly{ID: "a", Series: "transaction/checkout/p95_ms", Scope: ScopeTime, Direction: DirectionIncrease, Onset: detectStart.Add(33 * time.Second), End: detectStart.Add(43 * time.Second), Effect: 200}
	_, limitations := contribute([]Anomaly{a}, map[string][]timeSpan{"a": {{detectStart, detectStart.Add(30 * time.Second)}}}, evidence, nil, NewBudgeter(DefaultBudget, nil, nil))
	if len(limitations) != 1 || !strings.Contains(limitations[0].Detail, "shorter than the windows") {
		t.Fatalf("%+v", limitations)
	}
}

// A step that failed less, for what fails before it stops the transaction, leaves
// no failures for others to account for.
func TestAStepThatFailsLessAddsNoOtherFailures(t *testing.T) {
	change := &stepChange{totalErrors: 5, errors: map[string]float64{"pay": 100, "ship": -95}}
	got := contributions(change, false, ContributionEarlierIntervals, 1)
	if len(got) != 2 || got[0].Action != "pay" || got[0].SharePct != 100 || got[1].Action != "ship" || got[1].DeltaErrors != -95 {
		t.Fatalf("%+v", got)
	}
}
