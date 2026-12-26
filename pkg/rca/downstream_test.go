package rca

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// downstreamSeries is one dependency's server time or error rate.
func downstreamSeries(label, suffix, kind string, values []float64) Series {
	s := detectSeries("dependency/"+label+"/"+suffix, values)
	s.Measures, s.Role, s.Nodes = kind, RoleCause, []string{DependencyNodeID(label)}
	return s
}

func stepped(rng *rand.Rand, n, at int, before, after, sd float64) []float64 {
	return append(noisy(rng, at, before, sd), noisy(rng, n-at, after, sd)...)
}

func downstreamGraph(t *testing.T) Graph {
	t.Helper()
	graph, _ := BuildGraph(GraphInput{
		Calls: []GraphCall{
			{Transaction: "checkout", Action: "POST /pay", DependencyType: "http", Target: "payments"},
			{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "cart"},
			{Transaction: "browse", Action: "GET /search", DependencyType: "http", Target: "search"},
		},
		Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "payments", Type: "SERVICE"}},
		Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:payments", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}},
	}, nil)
	return graph
}

func judge(t *testing.T, series []Series, graph Graph) []Hypothesis {
	t.Helper()
	levels := oneLevel(200)
	anomalies, detection, _ := detect(t, DetectionInput{Series: series, Levels: levels})
	hypotheses, _, _ := Hypothesize(anomalies, series, detection.Judged, graph, levels, DefaultDetectParams)
	return hypotheses
}

func TestDownstreamSlowdownNamesThePath(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	series := []Series{
		detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
		downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, stepped(rng, 200, 100, 80, 580, 4)),
		downstreamSeries("http:cart", "server_ms", signatures.KindDownstreamLatency, noisy(rng, 200, 60, 3)),
		// Another transaction's dependency slowed at the same time.
		downstreamSeries("http:search", "server_ms", signatures.KindDownstreamLatency, stepped(rng, 200, 100, 50, 900, 3)),
	}
	h := hypothesisFor(judge(t, series, downstreamGraph(t)), "downstream_slowdown")
	want := []string{TransactionNodeID("checkout"), ActionNodeID("POST /pay"), DependencyNodeID("http:payments")}
	if h == nil || h.Rank != 1 || !slices.Equal(h.Path, want) || !slices.Equal(h.Nodes, want[2:]) {
		t.Fatalf("want path %v, got %+v", want, h)
	}
	// Steady dependencies explain nothing.
	series[1] = downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, noisy(rng, 200, 80, 4))
	if h := hypothesisFor(judge(t, series, downstreamGraph(t)), "downstream_slowdown"); h != nil {
		t.Fatalf("a dependency checkout does not call was blamed: %+v", h)
	}
}

func TestDownstreamErrorsExplainErrors(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	symptom := detectSeries("transaction/checkout/error_rate", stepped(rng, 200, 100, 1, 30, .3))
	symptom.Kind, symptom.Unit = SeriesErrorRate, "%"
	cause := downstreamSeries("http:payments", "error_rate", signatures.KindDownstreamErrors, stepped(rng, 200, 100, 1, 60, .3))
	cause.Kind, cause.Unit = SeriesErrorRate, "%"
	h := hypothesisFor(judge(t, []Series{symptom, cause}, downstreamGraph(t)), "downstream_errors")
	if h == nil || len(h.Path) != 3 || h.Path[2] != DependencyNodeID("http:payments") {
		t.Fatalf("%+v", h)
	}
}

// Without a recorded call nothing says the dependency is another
// transaction's: it stays as weak evidence, and names no path.
func TestDownstreamWithoutCallsIsUnconnected(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	series := []Series{
		detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
		downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, stepped(rng, 200, 100, 80, 580, 4)),
	}
	graph, _ := BuildGraph(GraphInput{}, nil)
	if h := hypothesisFor(judge(t, series, graph), "downstream_slowdown"); h != nil && (len(h.Path) != 0 || h.Confidence == ConfidenceHigh) {
		t.Fatalf("%+v", h)
	}
}

// A supported cause on what the dependency runs on says why it slowed.
func TestDeeperCauseRanksAboveItsDependency(t *testing.T) {
	rng := rand.New(rand.NewSource(10))
	cpu := detectSeries("prom/cpu", stepped(rng, 200, 100, 30, 38, 2))
	cpu.Kind, cpu.Measures, cpu.Nodes = SeriesProvider, signatures.KindCPU, []string{EntityNodeID("dynatrace", "SERVICE-1")}
	hypotheses := judge(t, []Series{
		detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8)),
		downstreamSeries("http:payments", "server_ms", signatures.KindDownstreamLatency, stepped(rng, 200, 100, 80, 580, 4)),
		cpu,
	}, downstreamGraph(t))
	deep, near := hypothesisFor(hypotheses, "resource_pressure"), hypothesisFor(hypotheses, "downstream_slowdown")
	if deep == nil || near == nil || deep.Rank+1 != near.Rank {
		t.Fatalf("deep %+v\nnear %+v", deep, near)
	}
	if path := strings.Join(deep.Path, " "); !strings.HasSuffix(path, EntityNodeID("dynatrace", "SERVICE-1")) || !strings.Contains(path, DependencyNodeID("http:payments")) {
		t.Fatalf("path %s", path)
	}
}

func TestDetailAnomaliesYieldToSymptomsAndCauses(t *testing.T) {
	at := func(id string, z float64) Anomaly {
		return Anomaly{ID: id, Series: id, Onset: detectStart.Add(time.Minute), PeakZ: z}
	}
	isDetail := func(a Anomaly) bool { return a.Series == "detail" }
	kept, _, _ := keepAnomalies([]Anomaly{at("detail", 90), at("symptom", 5), at("cause", 6)}, 2, nil, isDetail, LeadMargin)
	if len(kept) != 2 || slices.ContainsFunc(kept, isDetail) {
		t.Fatalf("%+v", kept)
	}
}
