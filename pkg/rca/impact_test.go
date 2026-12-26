package rca

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// impactSeries is one metric of one transaction or action, one point per
// detection bucket.
func impactSeries(id string, value func(int) float64) Series {
	s := Series{ID: id, Observation: ObservationInterval, Bucket: detectBucket}
	switch {
	case strings.HasSuffix(id, "/error_rate"):
		s.Kind, s.Unit = SeriesErrorRate, "%"
	case strings.HasSuffix(id, "/throughput"):
		s.Kind, s.Unit = SeriesThroughput, "1/s"
	default:
		s.Kind, s.Unit = SeriesLatency, "ms"
	}
	for i := range stateBuckets {
		s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: value(i), Valid: true})
	}
	return s
}

const impactOnset = 80

func impactStep(before, after float64) func(int) float64 {
	return func(i int) float64 { return step(before, after, impactOnset)(i) + before*float64(i*7%5)/1000 }
}

// impactRun is a run whose Checkout changed right after what it calls slowed,
// beside whatever else is given.
func impactRun(changed Series, targets []Target, others ...Series) AnalysisInput {
	of, name, _ := splitSeriesID(changed.ID)
	call := GraphCall{Transaction: name, Action: "GET /cart", DependencyType: "http", Target: "cart.local"}
	if of == NodeAction {
		call = GraphCall{Action: name, DependencyType: "http", Target: "cart.local"}
	}
	server := impactSeries("dependency/http:cart.local/server_ms", func(i int) float64 { return step(20, 900, impactOnset-1)(i) + float64(i*7%5)/10 })
	server.Measures = signatures.KindDownstreamLatency
	failing := impactSeries("dependency/http:cart.local/error_rate", func(i int) float64 { return step(0, 20, impactOnset-1)(i) })
	failing.Measures = signatures.KindDownstreamErrors
	return AnalysisInput{Validity: validityRun(20), Targets: targets, Graph: GraphInput{Calls: []GraphCall{call}},
		Detection: DetectionInput{Levels: oneLevel(stateBuckets), Series: append([]Series{changed, server, failing}, others...)}}
}

func impactOfFirst(t *testing.T, input AnalysisInput) (Assessment, *Impact) {
	t.Helper()
	a := Analyze(input, nil)
	if len(a.Hypotheses) == 0 || a.Hypotheses[0].Impact == nil {
		t.Fatalf("no impact: %s, %d hypotheses, %+v", a.Outcome, len(a.Hypotheses), a.Anomalies)
	}
	return a, a.Hypotheses[0].Impact
}

func near(v *float64, want, within float64) bool { return v != nil && math.Abs(*v-want) <= within }

func breachedAt(id, series, metric, unit string, threshold, observed float64, status string) Target {
	return Target{ID: id, Name: id, SeriesID: series, Metric: metric, Comparator: "lte", Threshold: threshold, Observed: &observed, Unit: unit, Status: status}
}

// Checkout slowed and breached its limit; of the others Login kept level, Browse
// changed for another reason and Search was not seen for long enough.
func TestImpactSizeSLAAndReach(t *testing.T) {
	short := impactSeries("transaction/Search/p95_ms", impactStep(200, 200))
	for i := impactOnset + 5; i < stateBuckets; i++ {
		short.Points[i].Valid = false
	}
	run := func(checkoutRate float64) AnalysisInput {
		return impactRun(impactSeries("transaction/Checkout/p95_ms", impactStep(600, 900)),
			[]Target{breachedAt("warned", "transaction/Checkout/p95_ms", "p95_duration_ms", "ms", 200, 900, TargetWarning), breachedAt("limit", "transaction/Checkout/p95_ms", "p95_duration_ms", "ms", 750, 900, TargetFail)},
			impactSeries("transaction/Checkout/throughput", impactStep(checkoutRate, checkoutRate)),
			impactSeries("transaction/Login/p95_ms", impactStep(300, 300)), impactSeries("transaction/Login/throughput", impactStep(2, 2)),
			impactSeries("transaction/Browse/error_rate", impactStep(1, 9)), impactSeries("transaction/Browse/p95_ms", impactStep(300, 300)), impactSeries("transaction/Browse/throughput", impactStep(2, 2)),
			short, impactSeries("transaction/Search/throughput", impactStep(2, 2)))
	}
	a, impact := impactOfFirst(t, run(6.1))
	first := a.Anomalies[slices.IndexFunc(a.Anomalies, func(x Anomaly) bool { return x.ID == impact.Symptom })]
	if !near(impact.Before, 600, 3) || !near(impact.After, 900, 3) || !near(impact.ChangePct, 50, 1) || *impact.Before != *first.ReferenceMedian || math.Abs(*impact.After-*impact.Before-first.Effect) > 1e-9 {
		t.Errorf("size: %+v of %+v", impact, first)
	}
	if s := impact.SLA; s == nil || s.ID != "limit" || !near(s.Overshoot, 150, 1e-9) || !near(s.OvershootPct, 20, 1e-9) {
		t.Errorf("SLA: %+v", s)
	}
	if !impact.Ongoing || !impact.Start.Equal(first.Onset) || !impact.End.Equal(first.End) {
		t.Errorf("span: %v to %v, ongoing %v", impact.Start, impact.End, impact.Ongoing)
	}
	want := func(r *ImpactReach, affected, unaffected, unjudged, otherwise string) {
		t.Helper()
		if got := []string{strings.Join(r.Affected.Names, ","), strings.Join(r.Unaffected.Names, ","), strings.Join(r.Unjudged.Names, ","), strings.Join(r.Otherwise.Names, ",")}; !slices.Equal(got, []string{affected, unaffected, unjudged, otherwise}) {
			t.Errorf("reach: %q", got)
		}
	}
	if r := impact.Reach; r == nil || r.Of != ImpactOfTransactions || !near(r.SharePct, 50, 0.5) {
		t.Fatalf("reach: %+v", r)
	}
	want(impact.Reach, "Checkout", "Login", "Search", "Browse")
	if impact.Severity != ImpactCritical {
		t.Errorf("half of the run breached: %s", impact.Severity)
	}
	if _, impact = impactOfFirst(t, run(2)); impact.Severity != ImpactMajor || !near(impact.Reach.SharePct, 25, 0.5) {
		t.Errorf("a quarter of the run breached: %+v", impact)
	}
	// Without every throughput the share is not known, and nothing says critical.
	input := run(6)
	input.Detection.Series = slices.DeleteFunc(input.Detection.Series, func(s Series) bool { return s.ID == "transaction/Login/throughput" })
	if _, impact = impactOfFirst(t, input); impact.Severity != ImpactMajor || impact.Reach.SharePct != nil || impact.Reach.Affected.Count != 1 {
		t.Errorf("an unknown share: %+v", impact)
	}
}

// An error rate that rose from nothing has points and no percentage.
func TestImpactFromZeroHasNoPercentage(t *testing.T) {
	a, impact := impactOfFirst(t, impactRun(impactSeries("transaction/Checkout/error_rate", func(i int) float64 { return step(0, 12, impactOnset)(i) }), nil))
	if impact.ChangePct != nil || !near(impact.Before, 0, 0) || !near(impact.Change, 12, 0.5) || impact.Unit != "%" || impact.Severity != ImpactMinor {
		t.Errorf("%+v of %+v", impact, a.Anomalies)
	}
	zero := 0.0
	for _, unit := range []string{"ms", "%", "ratio"} {
		x := Anomaly{ID: "x", Series: "transaction/A/p95_ms", Effect: 40, Unit: unit, ReferenceMedian: &zero}
		if got := ImpactOf(&Assessment{Anomalies: []Anomaly{x}}, Hypothesis{Symptoms: []string{"x"}}); got.ChangePct != nil || got.Severity != ImpactMinor {
			t.Errorf("%s: %+v", unit, got)
		}
	}
}

// Throughput that fell counts as what it was, or a transaction that stopped
// would have affected nothing.
func TestImpactOfFallingThroughput(t *testing.T) {
	met := func(id string) Target { return Target{ID: id, SeriesID: id, Status: TargetPass} }
	fell := impactSeries("transaction/Checkout/throughput", impactStep(10, 1))
	low := breachedAt("rate", fell.ID, "throughput", "1/s", 8, 1, TargetFail)
	low.Comparator = "gte"
	_, impact := impactOfFirst(t, impactRun(fell, []Target{low, met("transaction/Login/p95_ms")}, impactSeries("transaction/Checkout/p95_ms", impactStep(500, 1500)),
		impactSeries("transaction/Login/throughput", impactStep(5, 5)), impactSeries("transaction/Login/p95_ms", impactStep(200, 200))))
	if impact.Reach == nil || !near(impact.Reach.SharePct, 200.0/3, 1) || impact.Severity != ImpactCritical || !near(impact.SLA.Overshoot, 7, 1e-9) {
		t.Errorf("%+v %+v", impact, impact.Reach)
	}
}

// What the run timed by itself is not counted beside what it is around.
func TestImpactCountsWorkOnce(t *testing.T) {
	names := func(r *ImpactReach) string {
		return r.Of + " " + strings.Join(r.Affected.Names, ",") + " | " + strings.Join(r.Unaffected.Names, ",")
	}
	metrics := func(node string, p95 func(int) float64, rate float64) []Series {
		return []Series{impactSeries(node+"/p95_ms", p95), impactSeries(node+"/throughput", impactStep(rate, rate))}
	}
	// Automatic transactions around iterations, beside the actions in them.
	slow := metrics("action/GET /cart", impactStep(100, 700), 1)
	others := slices.Concat(slow[1:], metrics("action/GET /home", impactStep(80, 80), 3), metrics("transaction/script_iteration", impactStep(200, 800), 1))
	if _, impact := impactOfFirst(t, impactRun(slow[0], nil, others...)); names(impact.Reach) != "actions GET /cart | GET /home" || !near(impact.Reach.SharePct, 25, 0.5) {
		t.Errorf("iterations: %s %+v", names(impact.Reach), impact.Reach)
	}
	// Automatic transactions around requests, beside the script's own.
	slow = metrics("transaction/Checkout", impactStep(300, 900), 1)
	request := metrics("transaction/POST /pay", impactStep(200, 800), 1)
	detail := impactSeries("action/POST /pay/p95_ms", impactStep(200, 800))
	detail.Role = RoleDetail
	others = slices.Concat(slow[1:], request, []Series{detail}, metrics("transaction/Login", impactStep(80, 80), 1))
	if _, impact := impactOfFirst(t, impactRun(slow[0], nil, others...)); names(impact.Reach) != "transactions Checkout | Login" || !near(impact.Reach.SharePct, 50, 0.5) {
		t.Errorf("requests: %s %+v", names(impact.Reach), impact.Reach)
	}
}

func TestImpactSeverity(t *testing.T) {
	share := func(pct float64) *ImpactReach { return &ImpactReach{SharePct: &pct} }
	sla := func(status string, ambiguous bool) *ImpactSLA {
		return &ImpactSLA{Target: Target{Status: status, Ambiguous: ambiguous}}
	}
	for name, tc := range map[string]struct {
		impact   Impact
		material bool
		validity string
		want     string
		capped   bool
	}{
		"half of the run breached":          {Impact{SLA: sla(TargetFail, false), Reach: share(50)}, true, ValidityValid, ImpactCritical, false},
		"less than half breached":           {Impact{SLA: sla(TargetFail, false), Reach: share(49.9)}, true, ValidityValid, ImpactMajor, false},
		"breached, share not known":         {Impact{SLA: sla(TargetFail, false), Reach: &ImpactReach{}}, true, ValidityValid, ImpactMajor, false},
		"breached, reach not judged":        {Impact{SLA: sla(TargetFail, false)}, false, ValidityUnknown, ImpactMajor, false},
		"another group's limit":             {Impact{SLA: sla(TargetFail, true), Reach: share(90)}, true, ValidityValid, ImpactMinor, false},
		"a limit that warns":                {Impact{SLA: sla(TargetWarning, false), Reach: share(90)}, false, ValidityValid, ImpactMinor, false},
		"material without a breach":         {Impact{Reach: share(90)}, true, ValiditySuspect, ImpactMinor, false},
		"slight without a breach":           {Impact{Reach: share(90)}, false, ValidityValid, ImpactInfo, false},
		"breached in an invalid run":        {Impact{SLA: sla(TargetFail, false), Reach: share(90)}, true, ValidityInvalid, ImpactMinor, true},
		"slight in an invalid run":          {Impact{}, false, ValidityInvalid, ImpactInfo, false},
		"material change in an invalid run": {Impact{}, true, ValidityInvalid, ImpactMinor, false},
	} {
		if tc.impact.judge(tc.material, tc.validity); tc.impact.Severity != tc.want || tc.impact.SeverityCapped != tc.capped {
			t.Errorf("%s: %s, capped %v", name, tc.impact.Severity, tc.impact.SeverityCapped)
		}
	}
	reference := 1000.0
	for effect, want := range map[float64]string{99: ImpactInfo, 100: ImpactMinor, -100: ImpactMinor} {
		x := Anomaly{ID: "x", Effect: effect, Unit: "ms", ReferenceMedian: &reference}
		if got := ImpactOf(&Assessment{Anomalies: []Anomaly{x}}, Hypothesis{Symptoms: []string{"x"}}); got.Severity != want {
			t.Errorf("%v ms of a second: %s", effect, got.Severity)
		}
	}
	for effect, want := range map[float64]string{0.9: ImpactInfo, 1: ImpactMinor} {
		x := Anomaly{ID: "x", Effect: effect, Unit: "%", ReferenceMedian: &reference}
		if got := ImpactOf(&Assessment{Anomalies: []Anomaly{x}}, Hypothesis{Symptoms: []string{"x"}}); got.Severity != want {
			t.Errorf("%v points: %s", effect, got.Severity)
		}
	}
}

// A breach that held throughout has no size or span, and reaches those of the
// transactions with limits that did not keep them.
func TestImpactOfABreachWithoutAChange(t *testing.T) {
	a := &Assessment{Detection: Detection{Levels: oneLevel(stateBuckets)}, StateSymptoms: []StateSymptom{{Target: breachedAt("slow", stateLatency, "p95_duration_ms", "ms", 500, 900, TargetFail), State: StateNoOnset}},
		Hypotheses: []Hypothesis{{ID: "h", Symptoms: []string{"slow"}}}}
	kept := breachedAt("kept", "transaction/Login/p95_ms", "p95_duration_ms", "ms", 500, 100, TargetPass)
	var series []Series
	for _, name := range []string{"checkout", "Login", "Search"} {
		series = append(series, impactSeries("transaction/"+name+"/p95_ms", always(100)), impactSeries("transaction/"+name+"/throughput", always(2)))
	}
	targets := []Target{a.StateSymptoms[0].Target, kept}
	if got := a.assessImpact(series, targets, NewBudgeter(DefaultBudget, nil, nil)); len(got) != 0 {
		t.Error(got)
	}
	i := a.Hypotheses[0].Impact
	if i.Start != nil || i.End != nil || i.Ongoing || i.Change != nil || i.Severity != ImpactMajor || !near(i.Reach.SharePct, 100.0/3, 0.01) || !slices.Equal(i.Reach.Unaffected.Names, []string{"Login"}) || !slices.Equal(i.Reach.Unjudged.Names, []string{"Search"}) {
		t.Errorf("%+v %+v", i, i.Reach)
	}
	// Without budget the size and the SLA are still told, and the gap is said.
	now := detectStart
	spent := NewBudgeter(Budget{MaxWallTime: 1}, func() time.Time { now = now.Add(time.Hour); return now }, nil)
	a.Hypotheses[0].Impact = nil
	limitations := a.assessImpact(series, targets, spent)
	if len(limitations) != 1 || limitations[0].Code != LimitationStageSkipped || a.Hypotheses[0].Impact.Reach != nil || a.Hypotheses[0].Impact.Severity != ImpactMajor {
		t.Errorf("%+v %+v", limitations, a.Hypotheses[0].Impact)
	}
}

func TestImpactNamesDevicesAndIsBounded(t *testing.T) {
	missed := breachedAt("sla", "action/Open/p95_ms", "p95_duration_ms", "ms", 500, 900, TargetFail)
	missed.Devices = []TargetDevice{{Label: "Pixel 8", Judged: 40, Missed: 9}, {Label: "Galaxy S24", Judged: 40, Missed: 30}}
	a := &Assessment{Anomalies: []Anomaly{{ID: "a", Series: "action/Open/p95_ms", Targets: []Target{missed}}, {ID: "d", Series: "device/iPad/ui_ms"}}}
	got := ImpactOf(a, Hypothesis{Symptoms: []string{"a", "d"}})
	if got.Devices == nil || !slices.Equal(got.Devices.Names, []string{"Galaxy S24", "Pixel 8", "iPad"}) || got.SLA.Devices != nil {
		t.Errorf("%+v", got)
	}
	var many []string
	for i := range 25 {
		many = append(many, fmt.Sprint(i))
	}
	if n := impactNames(many); n.Count != 25 || len(n.Names) != MaxImpactNames {
		t.Errorf("%+v", n)
	}
	if ImpactOf(a, Hypothesis{Symptoms: []string{"trimmed"}}) != nil {
		t.Error("an impact of symptoms the assessment no longer has")
	}
}

// The medians say what Effect is the difference of, whatever the pattern, and a
// healthy run has none.
func TestAnomalyMedians(t *testing.T) {
	inputs := goldenInputs(t)
	seen := 0
	for name, input := range inputs {
		for _, x := range Analyze(input, nil).Anomalies {
			if x.ReferenceMedian == nil {
				if !strings.HasPrefix(x.Series, "event/") {
					t.Errorf("%s: %s has no medians", name, x.Series)
				}
				continue
			}
			seen++
			if x.Pattern != PatternDispersion && math.Abs(*x.ObservedMedian-*x.ReferenceMedian-x.Effect) > 1e-6*math.Max(1, math.Abs(x.Effect)) {
				t.Errorf("%s: %s went from %v to %v by %v", name, x.Series, *x.ReferenceMedian, *x.ObservedMedian, x.Effect)
			}
		}
	}
	if seen < 5 {
		t.Errorf("only %d changes", seen)
	}
	healthy := impactRun(impactSeries("transaction/Checkout/p95_ms", impactStep(300, 300)), nil)
	healthy.Detection.Series = healthy.Detection.Series[:1]
	if a := Analyze(healthy, nil); len(a.Hypotheses)+len(a.Anomalies) > 0 {
		t.Errorf("%+v", a.Anomalies)
	}
}

func TestForTheWorseKnowsWhatShouldBeHigh(t *testing.T) {
	for series, worse := range map[string]string{
		"transaction/chat/throughput": DirectionDecrease, "transaction/chat/output_tokens_per_s": DirectionDecrease,
		"transaction/chat/p95_ms": DirectionIncrease, "transaction/chat/ttft_p95_ms": DirectionIncrease,
	} {
		for _, direction := range []string{DirectionIncrease, DirectionDecrease} {
			if got := (Anomaly{Series: series, Direction: direction}).ForTheWorse(); got != (direction == worse) {
				t.Errorf("%s %s: %v", series, direction, got)
			}
		}
	}
}

// A drop counts what was missing while it lasted, at the load it was at.
func TestImpactCountsADropWhileItLasted(t *testing.T) {
	member := func(value func(int) float64) impactMember {
		s := impactSeries("transaction/Checkout/throughput", value)
		return impactMember{name: "Checkout", series: map[string]*Series{impactThroughput: &s}}
	}
	at := func(i int) time.Time { return detectStart.Add(time.Duration(i) * detectBucket) }
	was, whole, seconds := 100.0, timeSpan{at(0), at(120)}, detectBucket.Seconds()
	levels := []LoadLevel{{Start: at(0), End: at(100), VUsers: 10}, {Start: at(100), End: at(120), VUsers: 100}}
	drop := Anomaly{Series: "transaction/Checkout/throughput", Direction: DirectionDecrease, Scope: ScopeTime, Onset: at(110), End: at(120), ReferenceMedian: &was}
	bend := drop
	bend.Scope, bend.Onset = ScopeLevel, at(60)
	rise := drop
	rise.Direction, rise.Onset = DirectionIncrease, at(0)
	fell := func(i int) float64 {
		switch {
		case i < 100:
			return 10
		case i < 110:
			return 100
		}
		return 50
	}
	for name, tc := range map[string]struct {
		changes []Anomaly
		want    float64
	}{
		"nothing fell":                 {nil, 1000 + 1000 + 500},
		"at the end of the high load":  {[]Anomaly{drop}, 1000 + 1000 + 1000},
		"from a lower load on":         {[]Anomaly{bend}, 1000 + 1000 + 1000},
		"a rise is none that was lost": {[]Anomaly{rise}, 1000 + 1000 + 500},
	} {
		if got, known := member(fell).completed(whole, tc.changes, levels); !known || math.Abs(got-tc.want*seconds) > 1e-6 {
			t.Errorf("%s: %v, want %v", name, got/seconds, tc.want)
		}
	}
}
