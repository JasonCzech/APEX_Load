package rca

import (
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func TestRatePeriod(t *testing.T) {
	for unit, want := range map[string]float64{"messages/s": 1, "/sec": 1, "per second": 1, "per_second": 1, "count/second": 1, "messages per 15 s": 15, "per 15s": 15, "messages/min": 60,
		"per minute": 60, "per 5 minutes": 300, "1/h": 3600, "count per bucket": 0, "per 100 requests": 0, "per 0 s": 0, "messages": 0, "": 0, "ms": 0, "%": 0} {
		if got, ok := ratePeriod(unit); ok != (want > 0) || math.Abs(got-want) > 1e-9 && ok {
			t.Errorf("%q: %v %v", unit, got, ok)
		}
	}
}

// A counter rated per 15 s gives the same Little's law as one per second.
func TestLittlesLawReadsAnyRate(t *testing.T) {
	queue := InfrastructureNodeID("queue", "orders")
	check := func(unit string, rate float64) LittlesLaw {
		series := func(id, measure, unit string, value float64) Series {
			s := detectSeries(id, nil)
			s.Kind, s.Measures, s.Unit, s.Nodes = SeriesProvider, measure, unit, []string{queue}
			for i := range 30 {
				s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: value, Valid: true})
			}
			return s
		}
		checks := LittlesLawChecks([]Series{series("depth", signatures.KindQueueDepth, "messages", 10), series("rate", signatures.KindArrivalRate, unit, rate),
			series("residence", signatures.KindResidenceTime, "ms", 200)}, oneLevel(30))
		if len(checks) != 1 {
			t.Fatalf("%+v", checks)
		}
		return checks[0]
	}
	second, quarter := check("messages/s", 50), check("messages per 15 s", 750)
	if !second.Eligible || second != quarter {
		t.Fatalf("%+v\n%+v", second, quarter)
	}
	if other := check("per 100 messages", 50); other.Eligible {
		t.Fatalf("%+v", other)
	}
}

// brokerRun is a checkout that slows at 20 minutes and a queue it uses polled
// every 10 s.
func brokerRun(depth func(i int) float64, edit func(*Series), more ...Series) []Hypothesis {
	const seconds = 1800
	rng := rand.New(rand.NewSource(7))
	at := func(i int) time.Time { return detectStart.Add(time.Duration(i) * time.Second) }
	p95 := Series{ID: "transaction/Checkout/p95_ms", Kind: SeriesLatency, Unit: "ms", Observation: ObservationInterval, Bucket: time.Second}
	for i := range seconds {
		value := 300 + rng.NormFloat64()*15
		if i >= 1200 {
			value += 400
		}
		p95.Points = append(p95.Points, SeriesPoint{At: at(i), Value: value, Valid: true})
	}
	label := DependencyLabel("jms_queue", "orders")
	broker := Series{ID: NodeDependency + "/" + label + "/broker/depth", Kind: SeriesBroker, Unit: SeriesUnitMessages, Observation: ObservationSnapshot, Bucket: 10 * time.Second,
		Measures: signatures.KindQueueDepth, Role: RoleCause, Nodes: []string{DependencyNodeID(label), InfrastructureNodeID("queue", "orders")}}
	for i := 0; i < seconds; i += 10 {
		broker.Points = append(broker.Points, SeriesPoint{At: at(i), Value: depth(i), Valid: true})
	}
	if edit != nil {
		edit(&broker)
	}
	series := append([]Series{p95, broker}, more...)
	graph := Graph{Nodes: []GraphNode{{ID: "transaction:Checkout", Kind: NodeTransaction, Label: "Checkout"}, {ID: DependencyNodeID(label), Kind: NodeDependency, Label: label}},
		Edges: []GraphEdge{{From: "transaction:Checkout", To: DependencyNodeID(label), Kind: EdgeCalls, Used: true}}}
	levels := []LoadLevel{{Start: detectStart, End: at(seconds), VUsers: 5}}
	anomalies, detection, _ := Detect(DetectionInput{Series: series, Levels: levels}, DefaultDetectParams, nil)
	hypotheses, _, _ := Hypothesize(anomalies, series, detection.Judged, graph, levels, DefaultDetectParams)
	return hypotheses
}

func backlog(hypotheses []Hypothesis) *Hypothesis {
	i := slices.IndexFunc(hypotheses, func(h Hypothesis) bool { return h.Signature == signatures.BrokerBacklog.Name })
	if i < 0 {
		return nil
	}
	return &hypotheses[i]
}

func TestBrokerBacklogNeedsAGrowingDepth(t *testing.T) {
	growing := func(i int) float64 { return 3 + math.Max(0, float64(i-1170))*4 }
	h := backlog(brokerRun(growing, nil))
	if h == nil || h.Confidence != ConfidenceHigh && h.Confidence != ConfidenceMedium || !slices.Contains(h.Nodes, DependencyNodeID("jms_queue:orders")) || slices.ContainsFunc(h.Nodes, func(n string) bool { return strings.HasPrefix(n, NodeInfrastructure) }) {
		t.Fatalf("%+v", h)
	}
	jitter := func(i int) float64 { return float64(i / 10 % 4) }
	lag := Series{ID: "dependency/jms_queue:orders/broker/lag", Kind: SeriesBroker, Unit: SeriesUnitMessages, Observation: ObservationSnapshot, Bucket: 10 * time.Second,
		Measures: signatures.KindConsumerLag, Role: RoleCause, Nodes: []string{DependencyNodeID("jms_queue:orders")}}
	for i := 0; i < 1800; i += 10 {
		lag.Points = append(lag.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * time.Second), Value: growing(i), Valid: true})
	}
	for name, hypotheses := range map[string][]Hypothesis{
		"a flat depth":      brokerRun(jitter, nil),
		"a few messages":    brokerRun(func(i int) float64 { return float64(i / 10 % 2 * 4) }, nil),
		"lag alone":         brokerRun(jitter, nil, lag),
		"drained before it": brokerRun(func(i int) float64 { return jitter(i) + map[bool]float64{true: 800}[i >= 950 && i < 1060] }, nil),
		"after the symptom": brokerRun(func(i int) float64 { return jitter(i) + math.Max(0, float64(i-1400))*5 }, nil),
		// A disk's queue is no broker's.
		"a disk queue": brokerRun(growing, func(s *Series) {
			s.ID, s.Kind, s.Nodes = "monitor/prometheus/prom/disk_queue_length/abc", SeriesProvider, []string{InfrastructureNodeID("host", "db-1")}
		}),
	} {
		if h := backlog(hypotheses); h != nil {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// A queue near the most it can hold refuses its senders, which is said; one
// far from it, or without a known bound, says nothing.
func TestBrokerBacklogSaysAFullQueue(t *testing.T) {
	growing := func(i int) float64 { return min(3+math.Max(0, float64(i-1170))*20, 500) }
	for bound, want := range map[float64]bool{0: false, 500: true, 5000: false} {
		h := backlog(brokerRun(growing, func(s *Series) {
			if bound > 0 {
				s.Semantics.Bound = signatures.Bound{Value: bound, Source: signatures.BoundDeclared}
			}
		}))
		if h == nil || strings.Contains(strings.Join(h.ConfidenceReasons, "|"), "a full queue refuses more") != want {
			t.Errorf("at most %g: %+v", bound, h)
		}
	}
}

func TestCauseDependencyFromNestedSeries(t *testing.T) {
	if got := causeDependency("dependency/jms_queue:a/b/messaging/ack_ms", nil); got != "jms_queue:a/b" {
		t.Fatal(got)
	}
	if got := causeDependency("dependency/kafka_topic:orders/broker/billing/lag", []string{"dependency:kafka_topic:orders"}); got != "kafka_topic:orders" {
		t.Fatal(got)
	}
	if got := causeDependency("dependency/http:api/server_ms", nil); got != "http:api" {
		t.Fatal(got)
	}
}
