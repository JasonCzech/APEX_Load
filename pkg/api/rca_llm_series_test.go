package api

import (
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/rca"
)

// llmRun is seconds of one-second summaries in which about rate requests a
// second finish, whose first token takes ttft ms at a second.
func llmRun(seed int64, seconds int, rate float64, ttft func(rng *rand.Rand, second float64) float64) *llmCollector {
	return llmMixedRun(seed, seconds, rate, 0, ttft)
}

// llmMixedRun is llmRun with unstreamed more requests in each second that do not
// stream, and so have no such times.
func llmMixedRun(seed int64, seconds int, rate float64, unstreamed int64, ttft func(rng *rand.Rand, second float64) float64) *llmCollector {
	rng := rand.New(rand.NewSource(seed))
	windows := secondWindows(seconds)
	took := make([][]float64, seconds)
	for at := rng.ExpFloat64() / rate; at < float64(seconds); at += rng.ExpFloat64() / rate {
		took[int(at)] = append(took[int(at)], ttft(rng, at))
	}
	for i, results := range took {
		n := int64(len(results))
		summary := &engine.LLMSummary{Requests: n + unstreamed, StreamedRequests: n}
		metrics := &LiveLLMMetrics{IntervalSummary: summary}
		if n > 0 {
			slices.Sort(results)
			summary.P95TTFTMs, summary.P95TPOTMs = results[len(results)-1], 20
			metrics.IntervalOutputTokensPerSec = float64(n) * 100
		}
		metrics.IntervalRequests = summary.Requests
		windows[i].LLM = metrics
	}
	return newLLMCollector(windows, []rca.LoadLevel{{Start: exemplarFixtureStart, End: exemplarFixtureStart.Add(time.Duration(seconds) * time.Second), VUsers: 5}})
}

func llmAnomalies(c *llmCollector) ([]rca.Anomaly, []rca.Limitation) {
	reader := newRCASeriesReader(-1, rca.MaxSeriesPoints)
	limitations := c.addTo(reader, rcaIdentityScope{project: "p", scenario: "s"})
	anomalies, _, _ := rca.Detect(rca.DetectionInput{Levels: c.rows.levels, Series: reader.list()}, rca.DefaultDetectParams, rca.NewBudgeter(rca.DefaultBudget, nil, nil))
	return anomalies, limitations
}

// A model that finishes a request every few seconds leaves most intervals with
// none, but a first token that comes later is still found, and a steady one
// raises nothing.
func TestRCALLMSeriesOfFewRequests(t *testing.T) {
	const seconds = 3600
	for _, tc := range []struct {
		rate       float64
		unstreamed int64
	}{{.3, 0}, {1, 0}, {8, 0}, {.35, 30}} {
		found, falsely := 0, 0
		for seed := range int64(6) {
			step := func(slower float64) func(rng *rand.Rand, second float64) float64 {
				return func(rng *rand.Rand, second float64) float64 {
					ms := 400 * math.Exp(rng.NormFloat64()*.2)
					if second >= seconds/2 {
						ms *= slower
					}
					return ms
				}
			}
			of := func(slower float64) bool {
				anomalies, _ := llmAnomalies(llmMixedRun(seed, seconds, tc.rate, tc.unstreamed, step(slower)))
				return slices.ContainsFunc(anomalies, func(a rca.Anomaly) bool { return !a.FDRRejected && strings.HasSuffix(a.Series, "/ttft_p95_ms") })
			}
			if of(2.5) {
				found++
			}
			if of(1) {
				falsely++
			}
		}
		if found < 6 || falsely > 0 {
			t.Errorf("%+v a second: found in %d of 6 runs, falsely in %d", tc, found, falsely)
		}
	}
}

// Requests too rare for any window to hold enough are told of.
func TestRCALLMSeriesTooThin(t *testing.T) {
	_, limitations := llmAnomalies(llmRun(1, 1800, .05, func(*rand.Rand, float64) float64 { return 400 }))
	if limitationCodes(limitations) != rca.LimitationThinBuckets {
		t.Fatalf("%+v", limitations)
	}
	// However many more do not stream: those say nothing of a first token, and
	// keep their own windows.
	mixed := newRCASeriesReader(-1, rca.MaxSeriesPoints)
	limitations = llmMixedRun(1, 1800, .05, 30, func(*rand.Rand, float64) float64 { return 400 }).addTo(mixed, rcaIdentityScope{})
	ttft, throttle := mixed.series["transaction/llm/ttft_p95_ms"], mixed.series["transaction/llm/throttle_rate"]
	if limitationCodes(limitations) != rca.LimitationThinBuckets || ttft == nil || !ttft.Thin || throttle == nil || throttle.Thin || len(throttle.Points) != 1800 || throttle.Points[9].Count < 30 || throttle.Bucket != time.Second {
		t.Fatalf("%+v %+v %+v", limitations, ttft, throttle)
	}
	// A run in which nothing streams has no first token to be told of.
	if limitations = llmMixedRun(1, 60, 1e-9, 1, nil).addTo(newRCASeriesReader(-1, 100), rcaIdentityScope{}); len(limitations) != 0 {
		t.Fatalf("%+v", limitations)
	}
	reader := newRCASeriesReader(-1, 100)
	if newLLMCollector(secondWindows(60), nil).addTo(reader, rcaIdentityScope{}); len(reader.series) != 0 {
		t.Fatalf("%d series of a run without language model requests", len(reader.series))
	}
}

// The series are filed under a transaction's or action's whole name.
func TestRCALLMSeriesOfANameWithSlashes(t *testing.T) {
	for id, want := range map[string]string{
		"action/POST /v1/chat/completions/error_rate": "action/POST /v1/chat/completions/ttft_p95_ms",
		"transaction/Ask/p95_ms":                      "transaction/Ask/ttft_p95_ms",
		"generator/all/cpu":                           "transaction/llm/ttft_p95_ms",
	} {
		reader := newRCASeriesReader(-1, 100)
		reader.series[id] = &rca.Series{ID: id}
		llmRun(1, 60, 5, func(*rand.Rand, float64) float64 { return 400 }).addTo(reader, rcaIdentityScope{})
		if reader.series[want] == nil {
			t.Errorf("%s: %d series, none is %s", id, len(reader.series), want)
		}
	}
	// A run that has them of a transaction has no need of these.
	reader := newRCASeriesReader(-1, 100)
	reader.series["transaction/Ask/ttft_p95_ms"] = &rca.Series{ID: "transaction/Ask/ttft_p95_ms"}
	if llmRun(1, 60, 5, func(*rand.Rand, float64) float64 { return 400 }).addTo(reader, rcaIdentityScope{}); len(reader.series) != 1 {
		t.Fatalf("%d series", len(reader.series))
	}
}

// A streamed protocol's series belong to the action or transaction their rows
// name, which is what the graph connects.
func TestRCAStreamedSeriesHaveTheirRowsNode(t *testing.T) {
	joint := `["child:Chat","","",""]`
	for _, tc := range []struct{ dimension, name, node string }{
		{rca.NodeAction, "child:Chat", rca.ActionNodeID("Chat")},
		{rca.NodeAction, "aggregate:Chat", rca.ActionNodeID("Chat")},
		{rca.NodeTransaction, "aggregate:Chat", rca.TransactionNodeID("Chat")},
		{rcaJointDimension, joint, rca.ActionNodeID("Chat")},
	} {
		templates, _ := newTransactionSeries(tc.dimension, rcaIdentityScope{}, -1, 100).templatesFor(tc.name, time.Second)
		if s := templates.ttft; !slices.Equal(s.Nodes, []string{tc.node}) {
			t.Errorf("%s: %v, want %s", fmt.Sprint(tc.dimension, " ", tc.name), s.Nodes, tc.node)
		}
	}
}
