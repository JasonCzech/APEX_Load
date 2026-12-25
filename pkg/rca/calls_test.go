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
	// Its steps say how much of the change it is: a tenth is weak, most of it is
	// not, and is sure where another dependency of the transaction stayed flat.
	both := GraphInput{Calls: append(slices.Clone(graph.Calls), call("checkout", "GET /cart", "cart"))}
	for _, test := range []struct {
		pay        float64
		graph      GraphInput
		confidence string
	}{{270, graph, ConfidenceLow}, {2400, graph, ConfidenceMedium}, {270, both, ConfidenceLow}, {2400, both, ConfidenceHigh}} {
		out := analyzeCalls(test.graph, stepSeconds("checkout", fromCause(200, 2900), map[string]func(int) float64{"POST /pay": fromCause(20, 20+test.pay)}),
			symptom, serverTime(rng, "http:payments", 20, 20+test.pay), serverTime(rng, "http:cart", 60, 60))
		h := hypothesisFor(out.Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != test.confidence || (test.confidence == ConfidenceLow) != reasonWith(h.ConfidenceReasons, "account for") {
			t.Fatalf("pay +%v of %d calls: %+v", test.pay, len(test.graph.Calls), h)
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
	// Only what admin called itself could show that the time went nowhere else.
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
	// The flat cart is what lets it be sure that the time went to payments.
	calls = append(calls, call("inner", "GET /cart", "cart"))
	series := []Series{symptomP95(rng, "inner", 300, 900), serverTime(rng, "http:payments", 80, 680), serverTime(rng, "http:cart", 60, 60)}
	for name, c := range map[string]struct {
		extra      []GraphCall
		confidence string
	}{"inside": {nil, ConfidenceHigh}, "by itself": {[]GraphCall{call("outer", "POST /refund", "payments")}, ConfidenceMedium}, "a sibling": {[]GraphCall{call("other", "POST /pay", "payments")}, ConfidenceMedium}} {
		h := hypothesisFor(analyzeCalls(GraphInput{Calls: slices.Concat(calls, c.extra), Nested: nested}, nil, series...).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != c.confidence || reasonWith(h.ConfidenceReasons, "also called outside") != (c.confidence == ConfidenceMedium) {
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
	if h == nil || h.Confidence != ConfidenceHigh || !slices.Equal(h.Path, []string{TransactionNodeID("checkout"), ActionNodeID("checkout"), DependencyNodeID("http:payments")}) {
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
	if !hasLimitation(out.Limitations, LimitationGraphTruncated) || h == nil || h.Confidence != ConfidenceHigh || len(h.Path) != 3 {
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
	graph.Calls, series = append(graph.Calls, call("browse", "GET /cart", "cart")), append(series, serverTime(rng, "http:cart", 60, 60))
	if h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != ConfidenceHigh {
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
	if h == nil || h.Confidence != ConfidenceHigh || len(h.Contradicting) != 0 || !reasonWith(h.ConfidenceReasons, "only after the symptom began") {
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
