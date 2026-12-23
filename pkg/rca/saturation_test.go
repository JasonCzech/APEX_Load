package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// presetSeries is what one preset said of a node: from until a bucket, then to.
func presetSeries(kind, unit, node string, bound, from, to float64, at int) Series {
	s := workloadReplicas(kind, node, from, to, at)
	s.Unit, s.Nodes = unit, []string{InfrastructureNodeID(InfraHost, node)}
	s.ID = "monitor/prometheus/prom/" + kind + "-" + strings.ReplaceAll(unit, "/", "_per_") + "/" + node
	s.Semantics = signatures.Semantics{Kind: kind, Polarity: signatures.HigherIsWorse, Unit: unit}
	if bound > 0 {
		s.Semantics.Bound = signatures.Bound{Value: bound, Source: signatures.BoundDeclared}
	}
	if kind == signatures.KindCacheHit {
		s.Semantics.Polarity = signatures.LowerIsWorse
	}
	return s
}

// judgePresets finds the changes of what a source bound to the checkout's
// dependency measured, whose latency rises at bucket 60, and judges them.
func judgePresets(t *testing.T, signature string, series ...Series) (*Hypothesis, SignatureVerdict) {
	t.Helper()
	const onset = 60
	anomalies, base, _ := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	anomalies = anomalies[:1]
	anomalies[0].Onset, anomalies[0].End = detectStart.Add(onset*detectBucket), detectStart.Add(200*detectBucket)
	found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series})
	for i := range series {
		series[i].Nodes = append(series[i].Nodes, SourceNodeID("prom"))
	}
	graph, _ := BuildGraph(GraphInput{
		Calls:   []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
		Sources: []GraphSource{{ID: "prom", Provider: "prometheus", Label: "metrics", Service: "http:api.shop.local"}},
	}, nil)
	all := append(base[:1:1], series...)
	hypotheses, verdicts, _, _ := hypothesize(append(anomalies, found...), all, allJudged(all), graph, oneLevel(200), DefaultDetectParams, nil, nil, nil)
	i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == signature })
	return hypothesisFor(hypotheses, signature), verdicts[0].Signatures[i]
}

func TestSaturationNeedsAResourceRunningOut(t *testing.T) {
	const before = 45
	for name, c := range map[string]struct {
		signature  string
		series     Series
		confidence string
	}{
		"a busy disk":               {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 100, 12, 97, before), ConfidenceHigh},
		"an idle disk":              {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 100, 2, 6, before), ConfidenceLow},
		"a disk with no bound":      {"disk_io_saturation", presetSeries(signatures.KindDiskBusy, "%", "db", 0, 2, 6, before), ConfidenceMedium},
		"held back":                 {"cpu_throttling", presetSeries(signatures.KindCPUThrottle, "%", "api", 100, 0, 60, before), ConfidenceHigh},
		"hardly held back":          {"cpu_throttling", presetSeries(signatures.KindCPUThrottle, "%", "api", 100, 0, 3, before), ConfidenceLow},
		"replicas behind":           {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "seconds", "db", 0, 0.02, 30, before), ConfidenceHigh},
		"replicas hardly behind":    {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "seconds", "db", 0, 0.02, 0.1, before), ConfidenceLow},
		"hardly behind, in ms":      {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "ms", "db", 0, 20, 300, before), ConfidenceLow},
		"behind by bytes":           {"replication_lag", presetSeries(signatures.KindDBReplicationLag, "bytes", "db", 0, 20, 3000, before), ConfidenceMedium},
		"one evicted pod":           {"node_pressure", presetSeries(signatures.KindEviction, "pods", "shop", 0, 0, 1, before), ConfidenceHigh},
		"a cache's misses trebled":  {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "%", "cache", 0, 99, 97, before), ConfidenceHigh},
		"the same as a ratio":       {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "ratio", "cache", 0, 0.99, 0.97, before), ConfidenceHigh},
		"a cache that hardly moved": {"cache_miss_storm", presetSeries(signatures.KindCacheHit, "%", "cache", 0, 99, 98.8, before), ""},
	} {
		h, v := judgePresets(t, c.signature, c.series)
		if got := confidenceOf(h); got != c.confidence {
			t.Errorf("%s: %q, want %q: %+v %+v", name, got, c.confidence, h, v)
		}
	}
}

func confidenceOf(h *Hypothesis) string {
	if h == nil {
		return ""
	}
	return h.Confidence
}

// A slow query is told from a waiting one by its own database's waits, timed.
func TestSlowQueryNeedsItsDatabasesTimedWaits(t *testing.T) {
	statements := func() Series {
		return presetSeries(signatures.KindDBQueryTime, "ms", "mysql", 0, 4, 50, 45)
	}
	wait := func(unit, node string, to float64) Series {
		return presetSeries(signatures.KindDBWait, unit, node, 0, 0, to, 45)
	}
	for name, c := range map[string]struct {
		waits        []Series
		slow, waited string
	}{
		"not measured":           {nil, ConfidenceMedium, signatures.MissingEvidence},
		"timed, none":            {[]Series{wait("seconds/s", "mysql", 0)}, ConfidenceHigh, signatures.Contradicted},
		"timed, one session":     {[]Series{wait("seconds/s", "mysql", 0.9)}, ConfidenceMedium, signatures.Supported},
		"counted, few long":      {[]Series{wait("waits/s", "mysql", 0.2)}, ConfidenceMedium, signatures.MissingEvidence},
		"counted, no deadlock":   {[]Series{wait("count", "mysql", 0)}, ConfidenceMedium, signatures.MissingEvidence},
		"another database's":     {[]Series{wait("seconds/s", "oracle", 0)}, ConfidenceMedium, signatures.Contradicted},
		"counted and timed":      {[]Series{wait("waits/s", "mysql", 0), wait("seconds/s", "mysql", 0)}, ConfidenceHigh, signatures.Contradicted},
		"counted, and very many": {[]Series{wait("waits/s", "mysql", 90)}, ConfidenceMedium, signatures.Supported},
	} {
		if h, v := judgePresets(t, "slow_query", append([]Series{statements()}, c.waits...)...); confidenceOf(h) != c.slow {
			t.Errorf("%s: %+v %+v", name, h, v)
		}
		if _, v := judgePresets(t, "database_wait", append([]Series{statements()}, c.waits...)...); v.Verdict != c.waited {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

// The CPU of a host that idles because of the throttling says nothing of the
// throttled container.
func TestThrottlingReadsItsOwnContainersCPU(t *testing.T) {
	throttled := func() Series {
		return presetSeries(signatures.KindCPUThrottle, "%", "payments", 100, 1, 60, 45)
	}
	if h, v := judgePresets(t, "cpu_throttling", throttled(), presetSeries(signatures.KindCPU, "%", "database", 100, 50, 10, 65)); confidenceOf(h) != ConfidenceHigh || len(v.Reasons) != 0 {
		t.Errorf("another's CPU fell: %+v %+v", h, v)
	}
	if h, v := judgePresets(t, "cpu_throttling", throttled(), presetSeries(signatures.KindCPU, "%", "payments", 100, 50, 10, 65)); confidenceOf(h) != ConfidenceMedium || len(v.Reasons) != 1 {
		t.Errorf("its own CPU fell: %+v %+v", h, v)
	}
}
