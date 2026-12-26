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
// measurement: which seems to begin first says nothing, and that the other
// dependencies stayed flat is no proof of where the time went.
func TestADependencysOwnRequestsLocateASymptomAndDoNotOrderIt(t *testing.T) {
	for name, tc := range map[string]struct {
		lead  int
		cart  bool
		steps *StepEvidence
	}{
		"together, alone":        {0, false, nil},
		"earlier, alone":         {60, false, nil},
		"together, another flat": {0, true, nil},
		"earlier, another flat":  {60, true, nil},
		"as its steps measured":  {60, true, stepSeconds("checkout", fromCause(200, 800), map[string]func(int) float64{"POST /pay": fromCause(20, 620)})},
	} {
		graph, series := sharedCase(tc.lead, tc.cart)
		out := analyzeCalls(graph, tc.steps, series...)
		h := hypothesisFor(out.Hypotheses, "downstream_slowdown")
		if h == nil || h.Rank != 1 || out.Outcome != OutcomeSupported || len(h.Path) != 3 {
			t.Fatalf("%s: %s %+v", name, out.Outcome, h)
		}
		if h.Confidence != ConfidenceMedium || !h.LocatesOnly || !slices.Contains(h.ConfidenceReasons, ReasonSameRequests) {
			t.Errorf("%s: %s, locates only %v: %v", name, h.Confidence, h.LocatesOnly, h.ConfidenceReasons)
		}
		if reasonWith(h.ConfidenceReasons, "began before") || reasonWith(h.ConfidenceReasons, "most of the change") {
			t.Errorf("%s: %v", name, h.ConfidenceReasons)
		}
		for _, step := range h.Chain {
			if step.Relation != RelationSameRequests || step.Temporal != nil {
				t.Errorf("%s: %+v", name, step)
			}
		}
	}
}

// The reasons say of the order alone what the evidence cannot, so they hold when
// the run's validity then lowers the confidence and it is called a place no longer.
func TestTheReasonsOfALowPlaceDoNotCallItOne(t *testing.T) {
	graph, series := sharedCase(0, false)
	validity, exhausted := validityRun(callsSeconds), true
	validity.DataExhausted = &exhausted
	h := hypothesisFor(Analyze(AnalysisInput{Validity: validity, Detection: DetectionInput{Series: series, Levels: secondLevels()}, Graph: graph}, nil).Hypotheses, "downstream_slowdown")
	if h == nil || h.Confidence != ConfidenceLow || h.ConfidenceCap == nil || !slices.Contains(h.ConfidenceReasons, ReasonSameRequests) || reasonWith(h.ConfidenceReasons, "where they changed") {
		t.Fatalf("%+v", h)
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

// The age of a message is measured on the messages the symptom waits for, and a
// transaction's throttling on its own requests. A broker's lag is measured apart.
func TestMessagesAndThrottlingOfTheSymptomDoNotOrderIt(t *testing.T) {
	graph := GraphInput{Calls: []GraphCall{call("checkout", "Receive", "orders")}}
	rng := rand.New(rand.NewSource(25))
	earlier := func(id, kind, measures, unit string, before, after float64) Series {
		s := onSeconds(detectSeries(id, stepped(rng, callsSeconds, callsCauseAt-60, before, after, before/40)))
		s.Kind, s.Measures, s.Unit = kind, measures, unit
		return s
	}
	of := func(s Series) Series {
		s.Role, s.Nodes = RoleCause, []string{DependencyNodeID("http:orders")}
		return s
	}
	joint := earlier(SeriesJointPrefix+`["Receive","","",""]/throttle_rate`, SeriesErrorRate, signatures.KindRateLimit, "%", .5, 30)
	joint.Nodes = []string{ActionNodeID("Receive")}
	errors := onSeconds(detectSeries("transaction/checkout/error_rate", stepped(rng, callsSeconds, callsCauseAt, 1, 30, .3)))
	errors.Kind, errors.Unit = SeriesErrorRate, "%"
	for name, tc := range map[string]struct {
		symptom, cause Series
		signature      string
		confidence     string
	}{
		"message age":                {symptomP95(rng, "checkout", 300, 900), of(earlier("dependency/http:orders/messaging/age_ms", SeriesClient, signatures.KindConsumerLag, "ms", 80, 680)), "consumer_lag", ConfidenceMedium},
		"offset lag":                 {symptomP95(rng, "checkout", 300, 900), of(earlier("dependency/http:orders/messaging/offset_lag", SeriesClient, signatures.KindConsumerLag, SeriesUnitMessages, 80, 680)), "consumer_lag", ConfidenceMedium},
		"a broker's lag":             {symptomP95(rng, "checkout", 300, 900), of(earlier("dependency/http:orders/broker/lag", SeriesBroker, signatures.KindConsumerLag, SeriesUnitMessages, 80, 680)), "consumer_lag", ConfidenceHigh},
		"a transaction's throttling": {errors, earlier("transaction/checkout/throttle_rate", SeriesErrorRate, signatures.KindRateLimit, "%", .5, 30), "rate_limited", ConfidenceMedium},
		"its action's throttling":    {errors, earlier("action/Receive/throttle_rate", SeriesErrorRate, signatures.KindRateLimit, "%", .5, 30), "rate_limited", ConfidenceMedium},
		"its action's, by network":   {errors, joint, "rate_limited", ConfidenceMedium},
	} {
		h := hypothesisFor(analyzeCalls(graph, nil, tc.symptom, tc.cause).Hypotheses, tc.signature)
		if h == nil || h.Confidence != tc.confidence || h.LocatesOnly {
			t.Errorf("%s: %+v", name, h)
			continue
		}
		relation := RelationSameRequests
		if tc.confidence == ConfidenceHigh {
			relation = RelationPrecedes
		}
		if h.Chain[0].Relation != relation || slices.Contains(h.ConfidenceReasons, ReasonSameRequests) != (relation == RelationSameRequests) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// What a device ran made the requests its user waited for: they do not order a time
// of the device, nor make the step's own evidence surer when the two are told as one.
func TestADevicesOwnRequestsDoNotOrderItsTimes(t *testing.T) {
	graph, _ := BuildGraph(GraphInput{Calls: []GraphCall{{Transaction: "Search", Action: "Open search", DependencyType: "http", Target: "api"}},
		Runs: []GraphRun{onPixel("Open search")}}, nil)
	earlier := func(id, kind, measures, unit string) Series {
		s := deviceSamples("Pixel 8", DeviceUITime, 20, 300, deviceSlowAt-5)
		s.ID, s.Kind, s.Measures, s.Unit, s.Role, s.Nodes = id, kind, measures, unit, RoleCause, []string{DependencyNodeID("http:api")}
		return s
	}
	dns := earlier("dependency/http:api/dns_ms", SeriesLatency, signatures.KindDNS, "ms")
	age := earlier("dependency/http:api/messaging/age_ms", SeriesClient, signatures.KindConsumerLag, "ms")
	screen := deviceSamples("Pixel 8", DeviceUITime, 400, 900, deviceSlowAt)
	for name, tc := range map[string]struct {
		series    []Series
		signature string
		symptoms  int
		place     bool
	}{
		"a network phase":               {[]Series{screen, dns}, "network_phase", 1, true},
		"a message age":                 {[]Series{screen, age}, "consumer_lag", 1, false},
		"a network phase, and the step": {[]Series{screen, slowStep(deviceSlowAt), dns}, "network_phase", 2, true},
	} {
		hypotheses, _ := explainAll(t, graph, tc.series...)
		h := hypothesisFor(hypotheses, tc.signature)
		if h == nil || h.Confidence != ConfidenceMedium || h.LocatesOnly != tc.place || len(h.Symptoms) != tc.symptoms || !slices.Contains(h.ConfidenceReasons, ReasonSameRequests) {
			t.Errorf("%s: %+v", name, h)
			continue
		}
		for _, step := range h.Chain {
			if step.Relation != RelationSameRequests {
				t.Errorf("%s: %+v", name, step)
			}
		}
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
	for _, requests := range []string{"dependency/kafka:orders/messaging/ack_ms", "dependency/kafka:orders/messaging/age_ms", "transaction/checkout/throttle_rate", "action/pay/throttle_rate"} {
		if got := MayBeFirst([]Anomaly{at(requests, 1), at("transaction/checkout/p95_ms", 3)}); !slices.Equal(got, []bool{true, true}) {
			t.Errorf("%s: %v", requests, got)
		}
	}
	// Those of another transaction or action are not its requests.
	for _, pair := range [][2]string{{"transaction/search/throttle_rate", "transaction/checkout/p95_ms"}, {"action/search/throttle_rate", "action/pay/p95_ms"}} {
		if got := MayBeFirst([]Anomaly{at(pair[0], 1), at(pair[1], 3)}); !slices.Equal(got, []bool{true, false}) {
			t.Errorf("%s: %v", pair, got)
		}
	}
	// The results of an action by network or place are of the same requests.
	joint := SeriesJointPrefix + `["pay","","",""]/`
	for _, results := range []string{joint + "p95_ms", joint + "error_rate"} {
		if got := MayBeFirst([]Anomaly{at("dependency/http:payments/server_ms", 1), at(results, 3), at("dynatrace/cpu", 5)}); !slices.Equal(got, []bool{true, true, false}) {
			t.Errorf("%s: %v", results, got)
		}
	}
	if got := MayBeFirst([]Anomaly{at("dependency/http:api/dns_ms", 1), at("device/Pixel 8/ui_ms", 3), at("device/Pixel 8/cpu_pct", 5)}); !slices.Equal(got, []bool{true, true, false}) {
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
	const (
		recovered = iota
		lost      // its values stopped while it was still changed
		tookOver  // a larger change, the next episode, took over
	)
	for name, tc := range map[string]struct {
		cause, earlier []episode // earlier are the symptom's own
		relations      []string
		confidence     string // of the hypothesis, whose surest symptom may be the earlier one
		ends           []int  // how each of the cause's ended, recovered without
	}{
		"a pulse over before the first symptom":       {[]episode{{7, 8}}, nil, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"two pulses, both over":                       {[]episode{{6, 6.5}, {7, 8}}, nil, []string{RelationPrecedes, RelationPrecedes}, ConfidenceHigh, nil},
		"over, and another under way since before":    {[]episode{{6, 7}, {9, 15}}, nil, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"over with an earlier episode of the symptom": {[]episode{{6, 7}, {10, 15}}, []episode{{6.5, 7.5}}, []string{RelationUnordered}, ConfidenceHigh, nil},
		"each symptom's own episode":                  {[]episode{{6, 7}, {9, 15}}, []episode{{6.5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"explained by the earlier episode alone":      {[]episode{{6, 7}}, []episode{{6.5, 7.5}}, nil, "", nil},
		"a brief early effect of a long cause":        {[]episode{{6, 9.7}}, []episode{{6.2, 6.6}}, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"most of a cause, whose end is its own":       {[]episode{{6, 9}}, []episode{{6.2, 8.5}}, nil, "", nil},
		"apart from the symptom's earlier episode":    {[]episode{{8, 8.5}}, []episode{{6, 7}}, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"began after the symptom's earlier episode":   {[]episode{{7, 7.9}}, []episode{{5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh, nil},
		"began within the uncertainty of it":          {[]episode{{7, 7.9}}, []episode{{6.9, 7.8}}, nil, "", nil},
		"not seen to recover":                         {[]episode{{6, 7}}, []episode{{6.5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh, []int{lost}},
		"not seen to recover, and again later":        {[]episode{{6, 7}, {10, 15}}, []episode{{6.5, 7.5}}, []string{RelationUnordered}, ConfidenceHigh, []int{lost, recovered}},
		"grew, and recovered":                         {[]episode{{6, 7}, {7, 8}}, []episode{{6.3, 8}}, nil, "", []int{tookOver, recovered}},
		"grew, and was not seen to recover":           {[]episode{{6, 7}, {7, 8}}, []episode{{6.3, 8}}, []string{RelationPrecedes, RelationPrecedes}, ConfidenceHigh, []int{tookOver, lost}},
		"under way since before both":                 {[]episode{{6, 15}}, []episode{{6.5, 7.5}}, []string{RelationPrecedes}, ConfidenceHigh, nil},
	} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 5*time.Second, true)
		symptom, cpu := anomalies[0], anomalies[1]
		anomalies = []Anomaly{symptom}
		for i, e := range tc.cause {
			a := cpu
			a.ID, a.Onset, a.End, a.Recovered = "cpu-"+string(rune('a'+i)), minute(e.from), minute(e.to), true
			if tc.ends != nil {
				a.Recovered, a.Superseded = tc.ends[i] == recovered, tc.ends[i] == tookOver
			}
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
				// An order that is not known earns none: it is the earlier episode's.
				if relations[0] == RelationUnordered && h.ConfidenceSymptom == symptom.ID {
					t.Errorf("%s: %s is of the later symptom", name, h.Confidence)
				}
			}
		}
		if !slices.Equal(relations, tc.relations) || confidence != tc.confidence {
			t.Errorf("%s: %v %s, want %v %s", name, relations, confidence, tc.relations, tc.confidence)
		}
	}
}

// A dependency whose requests were back to usual when the symptom began is not
// shown to hold its change, however clearly it changed before: it is weak, and no
// place of it. One that changed longer before than the lead margin is no evidence.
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
		from, to   int
		confidence string
	}{"long before": {100, 140, ConfidenceLow}, "just before": {270, 300, ConfidenceLow}, "until it began": {270, 312, ConfidenceMedium}, "under way": {270, 340, ConfidenceMedium}} {
		rng := rand.New(rand.NewSource(24))
		slow := analyzeCalls(graph, nil, symptomP95(rng, "checkout", 300, 900), serverTime(rng, "http:cart", 60, 60),
			onSeconds(downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, pulse(rng, tc.from, tc.to, 80, 680, 1.5))))
		failed := analyzeCalls(graph, nil,
			rate(detectSeries("transaction/checkout/error_rate", stepped(rng, callsSeconds, callsCauseAt+10, 1, 30, .3))),
			rate(downstreamSeries("http:cart", "error_rate", signatures.KindDownstreamErrors, noisy(rng, callsSeconds, 1, .3))),
			rate(downstreamSeries("http:payments", "error_rate", signatures.KindDownstreamErrors, pulse(rng, tc.from, tc.to, 1, 30, .3))))
		for signature, out := range map[string]Assessment{"downstream_slowdown": slow, "downstream_errors": failed} {
			h := hypothesisFor(out.Hypotheses, signature)
			if h == nil || h.Confidence != tc.confidence || h.Chain[0].Relation != RelationSameRequests {
				t.Errorf("%s, %s: %+v", name, signature, h)
				continue
			}
			if over := tc.confidence == ConfidenceLow; over != reasonWith(h.ConfidenceReasons, ReasonOverBefore) || !slices.Contains(h.ConfidenceReasons, ReasonSameRequests) {
				t.Errorf("%s, %s: %v", name, signature, h.ConfidenceReasons)
			}
		}
	}
}
