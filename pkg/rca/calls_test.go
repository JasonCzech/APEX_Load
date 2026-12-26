package rca

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Archives sample about once a second; these runs last ten minutes, with the
// cause changing at 300 s and the symptom a few seconds later.
const (
	callsSeconds = 600
	callsCauseAt = 300
)

func onSeconds(s Series) Series {
	s.Bucket = time.Second
	s.Points = slices.Clone(s.Points)
	for i := range s.Points {
		s.Points[i].At = detectStart.Add(time.Duration(i) * time.Second)
	}
	return s
}

func secondLevels() []LoadLevel {
	return []LoadLevel{{Start: detectStart, End: detectStart.Add(callsSeconds * time.Second), VUsers: 50}}
}

func symptomP95(rng *rand.Rand, name string, before, after float64) Series {
	return onSeconds(detectSeries("transaction/"+name+"/p95_ms", stepped(rng, callsSeconds, callsCauseAt+10, before, after, before/40)))
}

func serverTime(rng *rand.Rand, label string, before, after float64) Series {
	return onSeconds(downstreamSeries(label, "server_ms", signatures.KindDownstreamLatency, stepped(rng, callsSeconds, callsCauseAt, before, after, before/40)))
}

func call(transaction, action, target string) GraphCall {
	return GraphCall{Transaction: transaction, Action: action, DependencyType: "http", Target: target}
}

// stepSeconds is step evidence on one-second windows, 20 instances each.
func stepSeconds(transaction string, total func(int) float64, steps map[string]func(int) float64) *StepEvidence {
	e := &StepEvidence{}
	for i := 0; i < callsSeconds; i++ {
		at := detectStart.Add(time.Duration(i) * time.Second)
		e.Windows = append(e.Windows, StepWindow{Start: at, End: at.Add(time.Second)})
	}
	add := func(action string, ms func(int) float64) {
		s := StepSeries{Transaction: transaction, Action: action}
		for i := range e.Windows {
			s.Cells = append(s.Cells, StepCell{Window: int32(i), Count: 20, SumMs: 20 * ms(i)})
		}
		e.Series = append(e.Series, s)
	}
	add("", total)
	for action, ms := range steps {
		add(action, ms)
	}
	return e
}

func fromCause(before, after float64) func(int) float64 {
	return func(i int) float64 {
		if i >= callsCauseAt {
			return after
		}
		return before
	}
}

func analyzeCalls(graph GraphInput, steps *StepEvidence, series ...Series) Assessment {
	return Analyze(AnalysisInput{
		// A valid run, so its verdict caps no confidence.
		Validity:  validityRun(callsSeconds),
		Detection: DetectionInput{Series: series, Levels: secondLevels()}, Graph: graph, Steps: steps,
	}, nil)
}

func verdictOf(t *testing.T, a Assessment, signature string) SignatureVerdict {
	t.Helper()
	if len(a.Verdicts) == 0 {
		t.Fatalf("no symptom judged: %+v", a.Anomalies)
	}
	for _, v := range a.Verdicts[0].Signatures {
		if v.Signature == signature {
			return v
		}
	}
	t.Fatalf("%s not judged", signature)
	return SignatureVerdict{}
}

func reasonWith(reasons []string, text string) bool {
	return slices.ContainsFunc(reasons, func(r string) bool { return strings.Contains(r, text) })
}

// A dependency that slowed by 25 ms does not explain 2.7 s, however clean its
// signal and early its onset.
func TestATinyDependencyChangeIsNotACauseOfALargeOne(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	rng := rand.New(rand.NewSource(1))
	symptom, payments := symptomP95(rng, "checkout", 300, 3000), serverTime(rng, "http:payments", 20, 45)
	out := analyzeCalls(graph, nil, symptom, payments)
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); h != nil {
		t.Fatalf("%+v", h)
	}
	if v := verdictOf(t, out, "downstream_slowdown"); v.Verdict != signatures.Contradicted || !reasonWith(v.Reasons, "25 ms") || !reasonWith(v.Reasons, "against the symptom's 27") {
		t.Fatalf("%+v", v)
	}
	// Its steps say how much of the change it is: a tenth is weak, most of
	// it is not.
	for _, test := range []struct {
		pay        float64
		confidence string
	}{{270, ConfidenceLow}, {2400, ConfidenceMedium}} {
		out := analyzeCalls(graph, stepSeconds("checkout", fromCause(200, 2900), map[string]func(int) float64{"POST /pay": fromCause(20, 20+test.pay)}),
			symptom, serverTime(rng, "http:payments", 20, 20+test.pay))
		h := hypothesisFor(out.Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != test.confidence || (test.confidence == ConfidenceLow) != reasonWith(h.ConfidenceReasons, "account for") {
			t.Fatalf("pay +%v: %+v", test.pay, h)
		}
	}
}

// What a slow dependency must explain of lost throughput is the time that the
// transaction itself took longer, when that is known.
func TestASlowDependencyIsSizedAgainstTheTimeBehindLostThroughput(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	rng := rand.New(rand.NewSource(1))
	rate := onSeconds(detectSeries("transaction/checkout/throughput", stepped(rng, callsSeconds, callsCauseAt+10, 50, 8, 1)))
	rate.Kind, rate.Unit = SeriesThroughput, "1/s"
	explains := func(h *Hypothesis, out Assessment) bool {
		return h != nil && slices.ContainsFunc(out.Anomalies, func(a Anomaly) bool { return a.Series == rate.ID && slices.Contains(h.Symptoms, a.ID) })
	}
	out := analyzeCalls(graph, nil, rate, symptomP95(rng, "checkout", 300, 3000), serverTime(rng, "http:payments", 20, 45))
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); h != nil {
		t.Fatalf("25 ms: %+v", h)
	}
	out = analyzeCalls(graph, nil, rate, symptomP95(rng, "checkout", 300, 3000), serverTime(rng, "http:payments", 20, 2600))
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); !explains(h, out) || h.Confidence != ConfidenceMedium {
		t.Fatalf("2.6 s: %+v", h)
	}
	// Without that time nothing says how much it explains.
	out = analyzeCalls(graph, nil, rate, serverTime(rng, "http:payments", 20, 45))
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); !explains(h, out) || h.Confidence != ConfidenceMedium || !reasonWith(h.ConfidenceReasons, "was not seen to take longer") {
		t.Fatalf("no latency: %+v", h)
	}
}

// Failures of a dependency are sized in points where the steps do not say which
// were its, and by the time of the symptom's own calls for a slowdown.
func TestFailuresOfADependencyAreSized(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	rng := rand.New(rand.NewSource(3))
	failing := func(before, after float64) Series {
		s := onSeconds(downstreamSeries("http:payments", "error_rate", signatures.KindDownstreamErrors, stepped(rng, callsSeconds, callsCauseAt, before, after, 0.05)))
		s.Kind, s.Unit = SeriesErrorRate, "%"
		return s
	}
	failures := onSeconds(detectSeries("transaction/checkout/error_rate", stepped(rng, callsSeconds, callsCauseAt+10, 1, 81, 0.5)))
	failures.Kind, failures.Unit = SeriesErrorRate, "%"
	for _, test := range []struct {
		name       string
		symptom    Series
		steps      *StepEvidence
		rate       float64
		confidence string
		reason     string
	}{
		{"2 points of 80", failures, nil, 3, ConfidenceLow, "points against the symptom's 80"},
		{"30 points of 80", failures, nil, 31, ConfidenceMedium, ""},
		{"a slowdown", symptomP95(rng, "checkout", 300, 3300), nil, 3, ConfidenceMedium, "nothing measured shows how much time"},
		{"a slowdown elsewhere", symptomP95(rng, "checkout", 300, 3300), stepSeconds("checkout", fromCause(200, 2900), map[string]func(int) float64{"POST /pay": fromCause(20, 50)}), 3, ConfidenceLow, "account for 30 ms of the 2700 ms"},
	} {
		h := hypothesisFor(analyzeCalls(graph, test.steps, test.symptom, failing(1, test.rate)).Hypotheses, "downstream_errors")
		if h == nil || h.Confidence != test.confidence || !reasonWith(h.ConfidenceReasons, test.reason) {
			t.Errorf("%s: %+v", test.name, h)
		}
	}
}

// Two transactions name a step alike; each still calls only its own
// dependency.
func TestSameNamedStepsKeepTheirOwnDependencies(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "Login", "shop"), call("admin", "Login", "erp")}}
	rng := rand.New(rand.NewSource(2))
	out := analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:shop", 60, 60), serverTime(rng, "http:erp", 80, 700))
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); h != nil {
		t.Fatalf("a dependency checkout never called: %+v", h)
	}
	out = analyzeCalls(graph, nil, symptomP95(rng, "admin", 300, 900), serverTime(rng, "http:shop", 60, 60), serverTime(rng, "http:erp", 80, 700))
	if h := hypothesisFor(out.Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != ConfidenceMedium || !slices.Equal(h.Path, []string{TransactionNodeID("admin"), ActionNodeID("Login"), DependencyNodeID("http:erp")}) {
		t.Fatalf("%+v", h)
	}
}

// The calls of a transaction inside another are the outer one's too, and when
// the archive cannot place every call, none is ruled out.
func TestNestedTransactionsKeepTheirCalls(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("outer", "cart", "cart"), call("inner", "pay", "payments")}, Nested: []GraphNesting{{Outer: "outer", Inner: "inner"}}}
	rng := rand.New(rand.NewSource(3))
	series := []Series{symptomP95(rng, "outer", 300, 900), serverTime(rng, "http:cart", 60, 60), serverTime(rng, "http:payments", 80, 680)}
	h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown")
	want := []string{TransactionNodeID("outer"), TransactionNodeID("inner"), ActionNodeID("pay"), DependencyNodeID("http:payments")}
	if h == nil || !slices.Equal(h.Path, want) {
		t.Fatalf("%+v", h)
	}
	graph.Nested, graph.CallsIncomplete = nil, true
	h = hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceLow || len(h.Path) != 0 || !slices.Contains(h.ConfidenceReasons, ReasonCallsUnplaced) {
		t.Fatalf("%+v", h)
	}
}

// A call placed by time is recorded under the inner transaction and the one
// around it: the outer is no other caller, unless it calls for itself.
func TestTheTransactionAroundASymptomIsNoOtherCaller(t *testing.T) {
	nested := []GraphNesting{{Outer: "outer", Inner: "middle"}, {Outer: "middle", Inner: "inner"}}
	calls := []GraphCall{call("inner", "POST /pay", "payments"), call("middle", "POST /pay", "payments"), call("outer", "POST /pay", "payments")}
	rng := rand.New(rand.NewSource(11))
	series := []Series{symptomP95(rng, "inner", 300, 900), serverTime(rng, "http:payments", 80, 680)}
	for name, c := range map[string]struct {
		extra  []GraphCall
		others bool
	}{"inside": {nil, false}, "by itself": {[]GraphCall{call("outer", "POST /refund", "payments")}, true}, "a sibling": {[]GraphCall{call("other", "POST /pay", "payments")}, true}} {
		h := hypothesisFor(analyzeCalls(GraphInput{Calls: slices.Concat(calls, c.extra), Nested: nested}, nil, series...).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != ConfidenceMedium || reasonWith(h.ConfidenceReasons, "also called outside") != c.others {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// An action that recorded no dependency does not borrow its namesake's.
func TestAnActionWithoutADependencyReachesNone(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "Login", ""), call("checkout", "GET /cart", "cart"), call("admin", "Login", "erp")}}
	rng := rand.New(rand.NewSource(12))
	series := []Series{symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:cart", 60, 60), serverTime(rng, "http:erp", 80, 700)}
	if h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown"); h != nil {
		t.Fatalf("%+v", h)
	}
	// With no dependency recorded at all, nothing connects one.
	graph.Calls = slices.Delete(graph.Calls, 1, 2)
	if h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != ConfidenceLow || len(h.Path) != 0 {
		t.Fatalf("%+v", h)
	}
}

// A request named like its transaction is still its step.
func TestATransactionReachesItsNamesakeRequest(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "checkout", "payments"), call("checkout", "cart", "cart")}}
	rng := rand.New(rand.NewSource(4))
	h := hypothesisFor(analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 80, 680), serverTime(rng, "http:cart", 60, 60)).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceMedium || !slices.Equal(h.Path, []string{TransactionNodeID("checkout"), ActionNodeID("checkout"), DependencyNodeID("http:payments")}) {
		t.Fatalf("%+v", h)
	}
}

// Cutting the stored graph does not cut what the run is known to have called.
func TestATruncatedGraphKeepsItsCalls(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}}
	for i := 0; i < 2500; i++ {
		graph.Calls = append(graph.Calls, call("checkout", fmt.Sprintf("GET /catalog/items/%05d/details-and-availability", i), "cart"))
	}
	rng := rand.New(rand.NewSource(5))
	out := analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 80, 680), serverTime(rng, "http:cart", 60, 60))
	h := hypothesisFor(out.Hypotheses, "downstream_slowdown")
	if !hasLimitation(out.Limitations, LimitationGraphTruncated) || h == nil || h.Confidence != ConfidenceMedium || len(h.Path) != 3 {
		t.Fatalf("%+v %+v", h, out.Limitations)
	}
}

// A shared host's pooled p95 may move for others only.
func TestASharedDependencyNeedsTheSymptomsOwnCalls(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("browse", "GET /search", "api"), call("report", "GET /report", "api")}}
	rng := rand.New(rand.NewSource(6))
	series := []Series{symptomP95(rng, "browse", 300, 900), serverTime(rng, "http:api", 80, 2000)}
	h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceMedium || !reasonWith(h.ConfidenceReasons, "also called outside the symptom") {
		t.Fatalf("%+v", h)
	}
	// browse's own search never slowed: something else in it did.
	steps := stepSeconds("browse", fromCause(200, 800), map[string]func(int) float64{"GET /search": fromCause(90, 91)})
	if h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown"); h != nil {
		t.Fatalf("%+v", h)
	}
	steps = stepSeconds("browse", fromCause(200, 800), map[string]func(int) float64{"GET /search": fromCause(90, 680)})
	if h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != ConfidenceMedium || reasonWith(h.ConfidenceReasons, "also called outside") {
		t.Fatalf("%+v", h)
	}
}

// A steady dependency does not clear the ones nothing measured.
func TestAnUnmeasuredDependencyIsNotRuledOut(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{{Transaction: "checkout", Action: "orders", DependencyType: "jdbc", Target: "orders-db"}, call("checkout", "GET /cart", "cart")}}
	rng := rand.New(rand.NewSource(7))
	series := []Series{symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:cart", 60, 60)}
	v := verdictOf(t, analyzeCalls(graph, nil, series...), "downstream_slowdown")
	if v.Verdict != signatures.MissingEvidence || !reasonWith(v.Reasons, "not measured for jdbc:orders-db") {
		t.Fatalf("%+v", v)
	}
	graph.Calls = graph.Calls[1:]
	if v := verdictOf(t, analyzeCalls(graph, nil, series...), "downstream_slowdown"); v.Verdict != signatures.Contradicted {
		t.Fatalf("%+v", v)
	}
}

// A second dependency that slowed later is no evidence against the first.
func TestALaterDependencyDoesNotContradictTheFirst(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}}
	rng := rand.New(rand.NewSource(8))
	cart := onSeconds(downstreamSeries("http:cart", "server_ms", signatures.KindDownstreamLatency, stepped(rng, callsSeconds, callsCauseAt+60, 60, 560, 1.5)))
	h := hypothesisFor(analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 80, 680), cart).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceMedium || len(h.Contradicting) != 0 || !reasonWith(h.ConfidenceReasons, "only after the symptom began") {
		t.Fatalf("%+v", h)
	}
}

func TestAnomaliesCarryTheirRole(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	detail := symptomP95(rng, "checkout", 60, 500)
	detail.ID, detail.Role = "action/pay/p95_ms", RoleDetail
	out := analyzeCalls(GraphInput{}, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 80, 680), detail)
	roles := map[string]string{}
	for _, a := range out.Anomalies {
		roles[a.Series] = a.Role
	}
	if roles["transaction/checkout/p95_ms"] != RoleSymptom || roles["dependency/http:payments/server_ms"] != RoleCause || roles[detail.ID] != RoleDetail {
		t.Fatalf("%v", roles)
	}
}

// Detail that matches a baseline does not stand for the transactions that do
// not, and its spikes give way to theirs.
func TestDetailDoesNotMaskTheTransactions(t *testing.T) {
	rng := rand.New(rand.NewSource(10))
	detail := func() Series {
		s := detectSeries("action/pay/p95_ms", noisy(rng, 200, 100, 2))
		s.Role = RoleDetail
		return s
	}
	_, _, limitations := detect(t, DetectionInput{Levels: oneLevel(200), Series: []Series{detectSeries("transaction/checkout/p95_ms", noisy(rng, 200, 200, 4)), detail()},
		Baseline: &DetectionBaseline{TestID: "base", Qualification: BaselineQualified, Levels: oneLevel(200), Series: []Series{detectSeries("transaction/renamed/p95_ms", noisy(rng, 200, 200, 4)), detail()}}})
	if !hasLimitation(limitations, LimitationBaselineUnmatched) {
		t.Fatalf("%+v", limitations)
	}
	spiky := func(id, role string, mean, size float64) Series {
		s := detectSeries(id, noisy(rng, 200, mean, mean/50))
		s.Role = role
		for i := 30; i < 200; i += 20 {
			s.Points[i].Value += size
		}
		return s
	}
	series := []Series{spiky("transaction/checkout/p95_ms", "", 200, 100)}
	for i := 0; i < 40; i++ {
		series = append(series, spiky(fmt.Sprintf("action/a%02d/p95_ms", i), RoleDetail, 100, 400))
	}
	_, detection, limitations := detect(t, DetectionInput{Levels: oneLevel(200), Series: series})
	if !hasLimitation(limitations, LimitationSpikesTruncated) || !slices.ContainsFunc(detection.Spikes, func(s Spike) bool { return s.Series == "transaction/checkout/p95_ms" }) {
		t.Fatalf("%d spikes, %+v", len(detection.Spikes), limitations)
	}
}
