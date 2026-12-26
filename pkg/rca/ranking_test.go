package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// splitFixture is a checkout latency onset with two CPU series: one on the
// service the graph connects, one on a host it does not.
func splitFixture(connectedOnset, looseOnset time.Duration) ([]Anomaly, []Series, Graph) {
	anomalies, series, graph := hypothesisFixture(connectedOnset, 10*time.Second, true)
	loose := anomalies[1]
	loose.ID, loose.Series, loose.Onset = "loose", "monitor/prometheus/p/cpu/def", detectStart.Add(looseOnset)
	series = append(series, Series{ID: loose.Series, Kind: SeriesProvider, Measures: signatures.KindCPU})
	return append(anomalies, loose), series, graph
}

func TestHighConfidenceNeedsOneSeriesThatIsConnectedAndEarlier(t *testing.T) {
	// The connected series began with the symptom; only an unconnected one
	// came first.
	anomalies, series, graph := splitFixture(10*time.Minute, 7*time.Minute)
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceMedium || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), "no single series") {
		t.Fatalf("%+v", h)
	}
	// One series with both properties is high, and is named.
	anomalies, series, graph = splitFixture(7*time.Minute, 10*time.Minute)
	hypotheses, _, _ = Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h = hypothesisFor(hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceHigh || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), cpuSeries+" is connected") {
		t.Fatalf("%+v", h)
	}
}

func TestRanksByConfidenceBeforeScore(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// Unconnected garbage-collection evidence on many hosts outscores one
	// connected CPU series, but stays low confidence.
	for _, host := range []string{"a", "b", "c", "d"} {
		gc := anomalies[1]
		gc.ID, gc.Series, gc.PeakZ = "gc-"+host, "monitor/prometheus/p/gc/"+host, 20
		anomalies = append(anomalies, gc)
		series = append(series, Series{ID: gc.Series, Kind: SeriesProvider, Measures: signatures.KindGC, Nodes: []string{InfrastructureNodeID("host", host)}})
	}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	pressure, gc := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(hypotheses, "garbage_collection")
	if pressure == nil || gc == nil || pressure.Confidence != ConfidenceHigh || gc.Confidence != ConfidenceLow || pressure.Rank >= gc.Rank {
		t.Fatalf("pressure %+v gc %+v", pressure, gc)
	}
	// Shuffled input gives the same ranking.
	shuffled := slices.Clone(anomalies)
	slices.Reverse(shuffled)
	again, _, _ := Hypothesize(shuffled, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	for i := range again {
		if again[i].ID != hypotheses[i].ID || again[i].Score != hypotheses[i].Score {
			t.Fatalf("order changed: %+v", again)
		}
	}
}

func TestReplicasDoNotInflateAScore(t *testing.T) {
	judge := func(replicas int, order, entity string) signatures.Result {
		ctx := signatures.Context{Symptom: signatures.Observation{Kind: signatures.KindLatency, Direction: signatures.Increase}, Available: map[string]signatures.Availability{signatures.KindCPU: {Any: true, Connected: true}}}
		for i := range replicas {
			name := entity
			if name == "" {
				name = "pod-" + string(rune('a'+i))
			}
			ctx.Observations = append(ctx.Observations, signatures.Observation{AnomalyID: "a" + string(rune('a'+i)), Kind: signatures.KindCPU, Direction: signatures.Increase, PeakZ: 10, Order: order, Connected: true, Entity: name})
		}
		return signatures.ResourcePressure.Judge(ctx)
	}
	one, ten := judge(1, signatures.Precedes, ""), judge(10, signatures.Precedes, "")
	if ten.Score <= one.Score || ten.Score >= 2*one.Score || len(ten.Supporting) != 10 {
		t.Fatalf("one %v ten %v (%d cited)", one.Score, ten.Score, len(ten.Supporting))
	}
	if same := judge(10, signatures.Precedes, "service"); same.Score != one.Score {
		t.Fatalf("one entity's series: %v, want %v", same.Score, one.Score)
	}
	// Many following replicas cost under twice what one does.
	if late, lates := judge(1, signatures.Follows, ""), judge(10, signatures.Follows, ""); lates.Score <= 2*late.Score {
		t.Fatalf("following: one %v ten %v", late.Score, lates.Score)
	}
}

func TestEntitiesRollUpToTheirParent(t *testing.T) {
	graph, _ := BuildGraph(GraphInput{
		Entities:  []GraphEntity{{Provider: "dynatrace", ID: "GROUP", Name: "api", Type: "PROCESS_GROUP"}, {Provider: "dynatrace", ID: "ONE", Name: "api-1", Type: "PROCESS_GROUP_INSTANCE"}},
		Relations: []GraphRelation{{Provider: "dynatrace", From: "GROUP", To: "ONE", Kind: RelationContains}},
	}, nil)
	named := newEntities(graph)
	instance := named.of(Series{ID: "monitor/dynatrace/dt/cpu/x", Nodes: []string{EntityNodeID("dynatrace", "ONE")}})
	group := named.of(Series{ID: "monitor/dynatrace/dt/cpu/y", Nodes: []string{EntityNodeID("dynatrace", "GROUP")}})
	if instance != group {
		t.Fatalf("instance %q group %q", instance, group)
	}
	if bare := named.of(Series{ID: "monitor/prometheus/p/cpu/abc"}); bare != "monitor/prometheus/p/cpu" {
		t.Fatalf("bare %q", bare)
	}
}
