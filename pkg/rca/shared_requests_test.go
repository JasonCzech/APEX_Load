package rca

import (
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// sharedCase is checkout slowing with the server time of payments, with a cart it
// calls too when known.
func sharedCase(lead int, cart bool) (GraphInput, []Series) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	rng := rand.New(rand.NewSource(21))
	payments := onSeconds(downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, stepped(rng, callsSeconds, callsCauseAt-lead, 80, 680, 1.5)))
	series := []Series{symptomP95(rng, "checkout", 300, 900), payments}
	if cart {
		graph.Calls = append(graph.Calls, call("checkout", "GET /cart", "cart"))
		series = append(series, serverTime(rng, "http:cart", 60, 60))
	}
	return graph, series
}

// The server time of a call and the time of the transaction that made it are one
// measurement: which seems to begin first says nothing, and only that the other
// dependencies stayed flat proves where the time went.
func TestADependencysOwnRequestsLocateASymptomAndDoNotOrderIt(t *testing.T) {
	for name, tc := range map[string]struct {
		lead       int
		cart       bool
		confidence string
	}{
		"together, alone":        {0, false, ConfidenceMedium},
		"earlier, alone":         {60, false, ConfidenceMedium},
		"together, another flat": {0, true, ConfidenceHigh},
		"earlier, another flat":  {60, true, ConfidenceHigh},
	} {
		graph, series := sharedCase(tc.lead, tc.cart)
		out := analyzeCalls(graph, nil, series...)
		h := hypothesisFor(out.Hypotheses, "downstream_slowdown")
		if h == nil || h.Rank != 1 || out.Outcome != OutcomeSupported || len(h.Path) != 3 {
			t.Fatalf("%s: %s %+v", name, out.Outcome, h)
		}
		if h.Confidence != tc.confidence || !h.LocatesOnly || !slices.Contains(h.ConfidenceReasons, ReasonLocatesOnly) {
			t.Errorf("%s: %s, locates only %v: %v", name, h.Confidence, h.LocatesOnly, h.ConfidenceReasons)
		}
		if reasonWith(h.ConfidenceReasons, "began before") {
			t.Errorf("%s: ordered: %v", name, h.ConfidenceReasons)
		}
		for _, step := range h.Chain {
			if step.Relation != RelationSameRequests || step.Temporal != nil {
				t.Errorf("%s: %+v", name, step)
			}
		}
	}
}

// With nothing that says the symptom called it, a dependency's requests are not
// the symptom's: it keeps its order, and is no place of the change.
func TestAnUnconnectedDependencyIsNotTheSymptomsOwnRequests(t *testing.T) {
	_, series := sharedCase(60, false)
	h := hypothesisFor(analyzeCalls(GraphInput{}, nil, series...).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceLow || h.LocatesOnly || len(h.Path) != 0 || h.Chain[0].Relation != RelationPrecedes {
		t.Fatalf("%+v", h)
	}
	if !reasonWith(h.ConfidenceReasons, ReasonNoCallRecorded) || reasonWith(h.ConfidenceReasons, "own requests") {
		t.Fatalf("%v", h.ConfidenceReasons)
	}
}

// High confidence is for a change shown to be in the calls to one dependency: the
// others were flat, and those calls hold most of it.
func TestAChangeInSeveralPlacesIsNotLocatedInOne(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /stock", "inventory"), call("checkout", "GET /cart", "cart")}}
	for name, tc := range map[string]struct {
		symptom, payments, inventory float64
		confidence, reason           string
	}{
		"one":                    {900, 680, 40, ConfidenceHigh, "most of the change is in the symptom's own requests to http:payments: those to http:"},
		"one, and another by 1%": {900, 680, 46, ConfidenceHigh, "most of the change is in the symptom's own requests to http:payments: those to http:cart"},
		"two":                    {1500, 680, 640, ConfidenceMedium, "those to http:inventory, http:payments had all changed by then"},
		"a quarter":              {2700, 700, 40, ConfidenceMedium, "those to http:payments account for 26% of the symptom's change"},
	} {
		rng := rand.New(rand.NewSource(23))
		h := hypothesisFor(analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, tc.symptom), serverTime(rng, "http:payments", 80, tc.payments),
			serverTime(rng, "http:inventory", 40, tc.inventory), serverTime(rng, "http:cart", 60, 60)).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != tc.confidence || !h.LocatesOnly || !reasonWith(h.ConfidenceReasons, tc.reason) {
			t.Errorf("%s: %+v", name, h)
			continue
		}
		if tc.confidence != ConfidenceHigh && reasonWith(h.ConfidenceReasons, "most of the change") {
			t.Errorf("%s: %v", name, h.ConfidenceReasons)
		}
	}
}

// Failures of a dependency are the transaction's failures.
func TestADependencysFailuresLocateTheSymptoms(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	rng := rand.New(rand.NewSource(22))
	symptom := onSeconds(detectSeries("transaction/checkout/error_rate", stepped(rng, callsSeconds, callsCauseAt, 1, 30, .3)))
	symptom.Kind, symptom.Unit = SeriesErrorRate, "%"
	failing := onSeconds(downstreamSeries("http:payments", "error_rate", signatures.KindDownstreamErrors, stepped(rng, callsSeconds, callsCauseAt-30, 1, 30, .3)))
	failing.Kind, failing.Unit = SeriesErrorRate, "%"
	h := hypothesisFor(analyzeCalls(graph, nil, symptom, failing).Hypotheses, "downstream_errors")
	if h == nil || h.Confidence != ConfidenceMedium || !h.LocatesOnly || h.Chain[0].Relation != RelationSameRequests {
		t.Fatalf("%+v", h)
	}
}

// What a provider measures of the dependency is measured apart: it keeps its
// order, and the high confidence that gives.
func TestAProvidersMeasureOfADependencyKeepsItsOrder(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	series[1].Measures = signatures.KindDownstreamLatency
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceHigh || h.LocatesOnly || h.Chain[0].Relation != RelationPrecedes {
		t.Fatalf("%+v", h)
	}
}

// Which of a transaction and a dependency's requests changed first is not said
// while the run goes on either.
func TestSharedRequestsMayBothBeFirst(t *testing.T) {
	at := func(series string, minute int) Anomaly {
		return Anomaly{ID: series, Series: series, Onset: detectStart.Add(time.Duration(minute) * time.Minute), OnsetUncertainty: time.Second}
	}
	if got := MayBeFirst([]Anomaly{at("dependency/http:payments/server_ms", 1), at("transaction/checkout/p95_ms", 3), at("dynatrace/cpu", 5)}); !slices.Equal(got, []bool{true, true, false}) {
		t.Fatal(got)
	}
	// One that changed once the transaction had is later.
	if got := MayBeFirst([]Anomaly{at("transaction/checkout/p95_ms", 1), at("dependency/http:payments/server_ms", 30)}); !slices.Equal(got, []bool{true, false}) {
		t.Fatal(got)
	}
	if got := MayBeFirst([]Anomaly{at("dependency/kafka:orders/broker/depth", 1), at("transaction/checkout/p95_ms", 3)}); !slices.Equal(got, []bool{true, false}) {
		t.Fatal(got)
	}
}

// Episodes of a cause, and of the symptom, that were over.
func TestACausesEndedEpisodes(t *testing.T) {
	minute := func(m float64) time.Time { return detectStart.Add(time.Duration(m * float64(time.Minute))) }
	type episode struct{ from, to float64 }
	for name, tc := range map[string]struct {
		cause, earlier []episode // earlier are the symptom's own
		relations      []string
		confidence     string
	}{
		"a pulse over before the first symptom":       {[]episode{{7, 8}}, nil, []string{RelationPrecedes}, ConfidenceHigh},
		"two pulses, both over":                       {[]episode{{6, 6.5}, {7, 8}}, nil, []string{RelationPrecedes, RelationPrecedes}, ConfidenceHigh},
		"over, and another under way since before":    {[]episode{{6, 7}, {9, 15}}, nil, []string{RelationPrecedes}, ConfidenceHigh},
		"over with an earlier episode of the symptom": {[]episode{{6, 7}, {10, 15}}, []episode{{6.5, 7.5}}, []string{RelationUnordered}, ConfidenceMedium},
		"each symptom's own episode":                  {[]episode{{6, 7}, {9, 15}}, []episode{{6.5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh},
		"explained by the earlier episode alone":      {[]episode{{6, 7}}, []episode{{6.5, 7.5}}, nil, ""},
		"a brief early effect of a long cause":        {[]episode{{6, 9.7}}, []episode{{6.2, 6.6}}, []string{RelationPrecedes}, ConfidenceHigh},
		"most of a cause, whose end is its own":       {[]episode{{6, 9}}, []episode{{6.2, 8.5}}, nil, ""},
		"apart from the symptom's earlier episode":    {[]episode{{8, 8.5}}, []episode{{6, 7}}, []string{RelationPrecedes}, ConfidenceHigh},
		"under way since before both":                 {[]episode{{6, 15}}, []episode{{6.5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh},
	} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 5*time.Second, true)
		symptom, cpu := anomalies[0], anomalies[1]
		anomalies = []Anomaly{symptom}
		for i, e := range tc.cause {
			a := cpu
			a.ID, a.Onset, a.End, a.Recovered = "cpu-"+string(rune('a'+i)), minute(e.from), minute(e.to), true
			anomalies = append(anomalies, a)
		}
		for i, e := range tc.earlier {
			a := symptom
			a.ID, a.Onset, a.End, a.Recovered = "earlier-"+string(rune('a'+i)), minute(e.from), minute(e.to), true
			anomalies = append(anomalies, a)
		}
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		if tc.relations == nil {
			_, verdicts, _, _ := hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
			for _, v := range verdicts {
				for _, s := range v.Signatures {
					if v.Symptom == symptom.ID && s.Signature == "resource_pressure" && (s.Verdict == signatures.Supported || !reasonWith(s.Reasons, "earlier episode of the symptom")) {
						t.Errorf("%s: %+v", name, s)
					}
				}
			}
		}
		var relations []string
		confidence := ""
		if h := hypothesisFor(hypotheses, "resource_pressure"); h != nil {
			for _, step := range h.Chain {
				if step.To == symptom.ID {
					relations = append(relations, step.Relation)
				}
			}
			if relations != nil {
				confidence = h.Confidence
			}
		}
		if !slices.Equal(relations, tc.relations) || tc.earlier == nil && confidence != tc.confidence {
			t.Errorf("%s: %v %s, want %v %s", name, relations, confidence, tc.relations, tc.confidence)
		}
	}
}

// The phases of a transaction's time are of all its calls. They locate a change
// only where the share of a dependency's calls is not known, and each other
// dependency it calls was seen to be flat.
func TestPhasesLocateAChangeOnlyWithNoOtherPlaceForIt(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /stock", "inventory"), call("checkout", "GET /cart", "cart")}}
	for name, tc := range map[string]struct {
		metric, kind, signature, phase string
		symptom                        float64
		inventory                      bool
		confidence, reason             string
	}{
		"a quarter, another unmeasured": {"server_ms", signatures.KindDownstreamLatency, "downstream_slowdown", "server", 2700, false, ConfidenceMedium, "account for 26% of the symptom's change"},
		"a quarter, the others flat":    {"server_ms", signatures.KindDownstreamLatency, "downstream_slowdown", "server", 2700, true, ConfidenceMedium, "account for 26% of the symptom's change"},
		"most, another unmeasured":      {"server_ms", signatures.KindDownstreamLatency, "downstream_slowdown", "server", 1000, false, ConfidenceMedium, "how often it made them is not known, nor whether those to http:inventory had changed"},
		"most, the others flat":         {"server_ms", signatures.KindDownstreamLatency, "downstream_slowdown", "server", 1000, true, ConfidenceHigh, "most of the change"},
		"no share, another unmeasured":  {"dns_ms", signatures.KindDNS, "network_phase", "dns", 900, false, ConfidenceMedium, "whether those to http:inventory had changed is not known"},
		"no share, the others flat":     {"dns_ms", signatures.KindDNS, "network_phase", "dns", 900, true, ConfidenceHigh, "most of the change"},
		"another phase's time":          {"dns_ms", signatures.KindDNS, "network_phase", "tls", 900, true, ConfidenceMedium, ""},
	} {
		rng := rand.New(rand.NewSource(23))
		timed := func(label string, before, after float64) Series {
			return onSeconds(downstreamSeries(label, tc.metric, tc.kind, stepped(rng, callsSeconds, callsCauseAt, before, after, 1.5)))
		}
		series := []Series{symptomP95(rng, "checkout", 300, tc.symptom), timed("http:payments", 80, 700), timed("http:cart", 60, 60)}
		if tc.inventory {
			series = append(series, timed("http:inventory", 40, 40))
		}
		anatomy := tailAttribution(map[string]float64{tc.phase: 384})
		h := hypothesisFor(Analyze(AnalysisInput{Validity: validityRun(callsSeconds), Detection: DetectionInput{Series: series, Levels: secondLevels()}, Graph: graph,
			Phases: []PhaseAttribution{anatomy}}, nil).Hypotheses, tc.signature)
		if h == nil || h.Confidence != tc.confidence || !h.LocatesOnly || !reasonWith(h.ConfidenceReasons, tc.reason) || !reasonWith(h.ConfidenceReasons, "(96%) of it in") {
			t.Errorf("%s: %+v", name, h)
			continue
		}
		if tc.confidence != ConfidenceHigh && reasonWith(h.ConfidenceReasons, "most of the change") {
			t.Errorf("%s: %v", name, h.ConfidenceReasons)
		}
	}
}

// A dependency whose requests were back to usual when the symptom began does not
// hold its change, however clearly it changed before: the cause was not found.
func TestADependencyThatWasBackBeforeTheSymptomIsNoPlaceOfIt(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}}
	pulse := func(rng *rand.Rand, from, to int, before, after, noise float64) []float64 {
		values := noisy(rng, callsSeconds, before, noise)
		for i := from; i < to; i++ {
			values[i] += after - before
		}
		return values
	}
	rate := func(s Series) Series {
		s.Kind, s.Unit = SeriesErrorRate, "%"
		return onSeconds(s)
	}
	for name, tc := range map[string]struct {
		from, to int
		found    bool
	}{"long before": {100, 140, false}, "before": {200, 240, false}, "just before": {270, 300, false}, "until it began": {270, 310, true}, "under way": {270, 340, true}} {
		rng := rand.New(rand.NewSource(24))
		slow := analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:cart", 60, 60),
			onSeconds(downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, pulse(rng, tc.from, tc.to, 80, 680, 1.5))))
		failed := analyzeCalls(graph, nil,
			rate(detectSeries("transaction/checkout/error_rate", stepped(rng, callsSeconds, callsCauseAt+10, 1, 30, .3))),
			rate(downstreamSeries("http:cart", "error_rate", signatures.KindDownstreamErrors, noisy(rng, callsSeconds, 1, .3))),
			rate(downstreamSeries("http:payments", "error_rate", signatures.KindDownstreamErrors, pulse(rng, tc.from, tc.to, 1, 30, .3))))
		for signature, out := range map[string]Assessment{"downstream_slowdown": slow, "downstream_errors": failed} {
			h := hypothesisFor(out.Hypotheses, signature)
			if (h != nil) != tc.found {
				t.Errorf("%s, %s: %+v", name, signature, h)
			}
			if v := verdictOf(t, out, signature); !tc.found && tc.from > 100 && (v.Verdict != signatures.Contradicted || !reasonWith(v.Reasons, ReasonOverBefore)) {
				t.Errorf("%s, %s: %+v", name, signature, v)
			}
		}
	}
}

// longCheckout is a transaction of about a minute that pays and reads a cart. For 40 s
// from 200 s its payments change, and it itself for as long, some seconds later.
func longCheckout(later int, failed bool, pauses time.Duration, known, cart bool) (GraphInput, []Series) {
	rng := rand.New(rand.NewSource(26))
	pulse := func(from int, before, by, noise float64) []float64 {
		values := noisy(rng, callsSeconds, before, noise)
		for i := from; i < from+40; i++ {
			values[i] += by
		}
		return values
	}
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments")}}
	usual := 60_000.0
	if pauses > 0 {
		usual -= float64(pauses.Milliseconds())
	}
	slower, metric, kind := 9_000.0, "server_ms", signatures.KindDownstreamLatency
	var series []Series
	if failed {
		metric, kind = "error_rate", signatures.KindDownstreamErrors
		rate := onSeconds(detectSeries("transaction/checkout/error_rate", pulse(200+later, 1, 30, .3)))
		rate.Kind, rate.Unit = SeriesErrorRate, "%"
		series, slower = append(series, rate), 0
	}
	p95 := onSeconds(detectSeries("transaction/checkout/p95_ms", pulse(200+later, usual, slower, 100)))
	p95.Pauses, p95.PausesKnown = pauses, known
	series = append(series, p95)
	of := func(label string, by float64) Series {
		s := onSeconds(downstreamSeries(label, metric, kind, pulse(200, 80, by, 1.5)))
		if failed {
			s = onSeconds(downstreamSeries(label, metric, kind, pulse(200, 1, by/300, .3)))
			s.Kind, s.Unit = SeriesErrorRate, "%"
		}
		return s
	}
	series = append(series, of("http:payments", 9_000))
	if cart {
		graph.Calls = append(graph.Calls, call("checkout", "GET /cart", "cart"))
		series = append(series, of("http:cart", 0))
	}
	return graph, series
}

// A transaction is counted when it completes, after the rest of its steps and its
// pauses: a dependency that was back by then may still hold its change, for as long
// as a transaction takes.
func TestATransactionCompletesLongAfterTheCallThatChangedIt(t *testing.T) {
	const minute = time.Minute
	for name, tc := range map[string]struct {
		later              int
		pauses             time.Duration
		known, cart, found bool
		reason             string
	}{
		"45 s later":                  {45, 0, true, true, true, ""},
		"60 s later":                  {60, 0, true, true, true, ""},
		"90 s later":                  {90, 0, true, true, true, ""},
		"60 s later, payments alone":  {60, 0, true, false, true, ""},
		"half a minute of it paused":  {90, 30 * time.Second, true, true, true, ""},
		"pauses not known":            {90, -1, false, true, true, ""},
		"after any could complete":    {150, 0, true, true, false, "so the change is not shown to be in them"},
		"after any, pauses not known": {150, 0, false, true, false, "whose length is not known"},
		"after most of a minute more": {150, minute - time.Second, true, true, false, "longer than those transactions took"},
	} {
		for signature, failed := range map[string]bool{"downstream_slowdown": false, "downstream_errors": true} {
			graph, series := longCheckout(tc.later, failed, max(tc.pauses, 0), tc.known, tc.cart)
			out := analyzeCalls(graph, nil, series...)
			h := hypothesisFor(out.Hypotheses, signature)
			if (h != nil) != tc.found {
				t.Errorf("%s, %s: %+v", name, signature, h)
				continue
			}
			if h == nil {
				if v := verdictOf(t, out, signature); !reasonWith(v.Reasons, ReasonOverBefore) || !reasonWith(v.Reasons, tc.reason) {
					t.Errorf("%s, %s: %+v", name, signature, v)
				}
				continue
			}
			// 90 s after, the last of them ended later than any could complete.
			want := ConfidenceMedium
			if tc.cart && tc.later < 90 {
				want = ConfidenceHigh
			}
			if tc.later >= 90 && !reasonWith(h.ConfidenceReasons, "was back to usual 1m30s before the symptom was over, longer than those transactions took") {
				t.Errorf("%s, %s: %v", name, signature, h.ConfidenceReasons)
			}
			if h.Confidence != want || !h.LocatesOnly || !reasonWith(h.ConfidenceReasons, "can take to complete") {
				t.Errorf("%s, %s: %s %v", name, signature, h.Confidence, h.ConfidenceReasons)
			}
		}
	}
}

// Over the windows a long transaction was slow in, its calls had long been usual
// again: its steps then say nothing of what these added.
func TestStepsOfALongTransactionDoNotRuleOutItsCall(t *testing.T) {
	for later, want := range map[int]string{38: ConfidenceHigh, 45: ConfidenceHigh, 90: ConfidenceMedium} {
		graph, series := longCheckout(later, false, 0, true, true)
		during := func(from int, before, after float64) func(int) float64 {
			return func(i int) float64 {
				if i >= from && i < from+40 {
					return after
				}
				return before
			}
		}
		steps := stepSeconds("checkout", during(200+later, 50_000, 59_000), map[string]func(int) float64{"POST /pay": during(200, 70, 9_070), "GET /cart": during(200, 60, 60)})
		if h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != want {
			t.Errorf("%d s later: %+v", later, h)
		}
		// They still say what other steps added, and so how much is left for it.
		for left, want := range map[float64]string{0: "", 1_500: ConfidenceLow, 3_500: ConfidenceMedium} {
			steps := stepSeconds("checkout", during(200+later, 50_000, 59_000), map[string]func(int) float64{"POST /pay": during(200, 70, 9_070), "GET /stock": during(200+later, 60, 9_060-left)})
			h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown")
			if (h == nil) != (want == "") || h != nil && (h.Confidence != want || !reasonWith(h.ConfidenceReasons, "account for at most") && later < 90) {
				t.Errorf("%d s later, %g ms not in another step: %+v", later, left, h)
			}
		}
	}
}

// slowedOnce is a checkout that slows by 6 s at 200 s and goes on so for 290 s. Its
// payments slowed by as much for only some seconds of it, and its cart did not.
func slowedOnce(seed int64, usual float64, payments func(second int) float64) (GraphInput, []Series) {
	rng := rand.New(rand.NewSource(seed))
	at := func(before, noise float64, by func(int) float64) []float64 {
		values := noisy(rng, callsSeconds, before, noise)
		for i := range values {
			values[i] += by(i)
		}
		return values
	}
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /stock", "inventory"), call("checkout", "GET /cart", "cart")}}
	of := func(label string, by func(int) float64) Series {
		return onSeconds(downstreamSeries(label, "server_ms", signatures.KindDownstreamLatency, at(80, 1.5, by)))
	}
	flat := func(int) float64 { return 0 }
	return graph, []Series{onSeconds(detectSeries("transaction/checkout/p95_ms", at(usual, 20, func(i int) float64 {
		if i >= 200 && i < 490 {
			return 6_000
		}
		return 0
	}))), of("http:payments", payments), of("http:inventory", flat), of("http:cart", flat)}
}

// A dependency that was slow for a while cannot hold a slowdown that goes on for
// minutes after any transaction it slowed was over. Where the symptom's steps show the
// time in another call, it is no place of it at all.
func TestABriefChangeDoesNotLocateALastingOne(t *testing.T) {
	between := func(from, to int, by float64) func(int) float64 {
		return func(i int) float64 {
			if i >= from && i < to {
				return by
			}
			return 0
		}
	}
	for _, usual := range []float64{2_000, 12_000} {
		for _, long := range []int{8, 15, 30, 60} {
			graph, series := slowedOnce(31, usual, between(200, 200+long, 6_000))
			h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown")
			if h == nil || h.Confidence != ConfidenceMedium || !reasonWith(h.ConfidenceReasons, "before the symptom was over, longer than those transactions took") || reasonWith(h.ConfidenceReasons, "most of the change is in") {
				t.Errorf("%g ms, slow for %d s: %+v", usual, long, h)
			}
			// Its stock takes all of the time, and nothing else measures that.
			graph, series = slowedOnce(31, usual, between(200, 200+long, 6_000))
			series = append(series[:2], series[3])
			during := func(before float64, by func(int) float64) func(int) float64 {
				return func(i int) float64 { return before + by(i) }
			}
			steps := stepSeconds("checkout", during(usual, between(200, 490, 6_000)), map[string]func(int) float64{"POST /pay": during(80, between(200, 200+long, 6_000)), "GET /stock": during(80, between(200, 490, 6_000)), "GET /cart": during(80, between(0, 0, 0))})
			if h := hypothesisFor(analyzeCalls(graph, steps, series...).Hypotheses, "downstream_slowdown"); h != nil && h.Confidence != ConfidenceLow {
				t.Errorf("%g ms, slow for %d s, with steps: %s %v", usual, long, h.Confidence, h.ConfidenceReasons)
			}
		}
	}
	// It lasted as long, or came back before the transactions of the first were over.
	for name, payments := range map[string]func(int) float64{
		"as long": between(200, 490, 6_000),
		"twice":   func(i int) float64 { return between(200, 300, 6_000)(i) + between(304, 490, 6_000)(i) },
	} {
		for seed := range int64(20) {
			graph, series := slowedOnce(seed, 2_000, payments)
			if h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence != ConfidenceHigh {
				t.Errorf("%s, seed %d: %+v", name, seed, h)
			}
		}
	}
	// Noise that puts the end of either off does not make one outlast the other.
	for seed := range int64(20) {
		rng := rand.New(rand.NewSource(seed))
		pulse := func(before, noise, by float64) []float64 {
			values := noisy(rng, callsSeconds, before, noise)
			for i := 300; i < 320; i++ {
				values[i] += by
			}
			return values
		}
		graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}}
		h := hypothesisFor(analyzeCalls(graph, nil, onSeconds(detectSeries("transaction/checkout/p95_ms", pulse(300, 30, 300))),
			onSeconds(downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, pulse(80, 15, 280))), serverTime(rng, "http:cart", 60, 60)).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != ConfidenceHigh {
			t.Errorf("20 s of both, seed %d: %+v", seed, h)
		}
	}
	// What it came back as was far less.
	graph, series := slowedOnce(31, 2_000, func(i int) float64 { return between(200, 208, 6_000)(i) + between(208, 490, 200)(i) })
	if h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown"); h == nil || h.Confidence == ConfidenceHigh {
		t.Errorf("far less after: %+v", h)
	}
}

// Of an unmeasured dependency it is not known whether it changed. That most of the
// change is in another's requests is then only shown by the symptom's steps.
func TestAnUnmeasuredDependencyLeavesTheChangeUnlocated(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /stock", "inventory"), call("checkout", "GET /cart", "cart")}}
	steps := stepSeconds("checkout", fromCause(200, 800), map[string]func(int) float64{"POST /pay": fromCause(20, 420)})
	for name, tc := range map[string]struct {
		steps              *StepEvidence
		confidence, reason string
	}{
		"one call each":   {nil, ConfidenceMedium, "nor whether those to http:inventory had changed"},
		"as steps showed": {steps, ConfidenceHigh, "most of the change"},
	} {
		rng := rand.New(rand.NewSource(32))
		h := hypothesisFor(analyzeCalls(graph, tc.steps, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:payments", 80, 400), serverTime(rng, "http:cart", 60, 60)).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != tc.confidence || !reasonWith(h.ConfidenceReasons, tc.reason) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// Results counted where they started show a change no later than its call.
func TestResultsCountedAtTheirStartDoNotTrailTheirCalls(t *testing.T) {
	graph, series := longCheckout(90, false, 0, true, true)
	series[0].CountedAtStart = true
	if h := hypothesisFor(analyzeCalls(graph, nil, series...).Hypotheses, "downstream_slowdown"); h != nil {
		t.Errorf("%+v", h)
	}
}

// One call each cannot make a transaction slower by a tenth of what the calls are:
// then few transactions make them, and most of the change is not shown to be there
// unless the symptom's own steps say so.
func TestADependencyThatChangedByFarMoreDoesNotLocateTheSymptom(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "POST /pay", "payments"), call("checkout", "GET /cart", "cart")}}
	for name, tc := range map[string]struct {
		payments           float64
		steps              *StepEvidence
		confidence, reason string
	}{
		"as much":                    {280, nil, ConfidenceHigh, "most of the change"},
		"a little more":              {360, nil, ConfidenceHigh, "most of the change"},
		"twice":                      {480, nil, ConfidenceMedium, "times as much as it did"},
		"thirty times":               {6080, nil, ConfidenceMedium, "changed the symptom by 30."},
		"thirty times, by its steps": {6080, stepSeconds("checkout", fromCause(200, 400), map[string]func(int) float64{"POST /pay": fromCause(20, 210)}), ConfidenceHigh, "most of the change"},
	} {
		rng := rand.New(rand.NewSource(25))
		h := hypothesisFor(analyzeCalls(graph, tc.steps, symptomP95(rng, "checkout", 300, 500), serverTime(rng, "http:payments", 80, tc.payments), serverTime(rng, "http:cart", 60, 60)).Hypotheses, "downstream_slowdown")
		if h == nil || h.Confidence != tc.confidence || !h.LocatesOnly || !reasonWith(h.ConfidenceReasons, tc.reason) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}
