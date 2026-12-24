package api

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
)

// The payment took all of the 400 ms: the archive's rows say in which phase,
// of which call, from when, and so how much of it the hypothesis covers.
func TestRCAAttributionFromTheRows(t *testing.T) {
	assessment := rcaCheckoutAssessment(t, 460)
	if len(assessment.Attributions) != 1 {
		t.Fatalf("%+v\n%+v", assessment.Attributions, assessment.Limitations)
	}
	a := assessment.Attributions[0]
	sum := a.ResidualMs
	for _, c := range a.Components {
		sum += c.DeltaMs
	}
	if top := a.Components[0]; a.Transaction != "Checkout" || a.Basis != rca.AttributionMean || math.Abs(a.ChangeMs-400) > 20 || math.Abs(sum-a.ChangeMs) > .1 ||
		top.Action != "POST /pay" || top.Node != rca.DependencyNodeID("http:payments.shop.local") || math.Abs(top.SharePct-100) > 5 || top.Calls != 1 || top.CountMs != 0 {
		t.Fatalf("%+v", a)
	}
	if p := a.Phases[0]; p.Phase != "server" || p.Onset == nil || p.Onset.Sub(exemplarFixtureStart.Add(200*time.Second)).Abs() > 30*time.Second {
		t.Fatalf("%+v", a.Phases)
	}
	h := rcaHypothesis(assessment, "downstream_slowdown")
	if h == nil || h.ExplainsPct == nil || math.Abs(*h.ExplainsPct-100) > 5 {
		t.Fatalf("%+v", h)
	}
	for _, x := range assessment.Hypotheses {
		for _, s := range assessment.Anomalies {
			if s.Role == rca.RoleDetail && slices.Contains(x.Symptoms, s.ID) {
				t.Fatalf("a phase as a symptom: %+v", x)
			}
		}
	}
	view := reportRootCauseFromV2(assessment, nil)
	if len(view.Attributions) != 1 || !strings.Contains(view.Attributions[0].Lines[1], "Server time: ") || !strings.HasPrefix(view.Hypotheses[0].AddedTime, "All of the added mean time") || !strings.Contains(view.Hypotheses[0].AddedTime, "http:payments.shop.local") {
		t.Fatalf("%+v %q", view.Attributions, view.Hypotheses[0].AddedTime)
	}
	if healthy := rcaCheckoutAssessment(t, 60); len(healthy.Attributions) != 0 || rcaLimitation(healthy, rca.LimitationAttributionThin) {
		t.Fatalf("%+v", healthy.Limitations)
	}
}

// instanceRows is n checkouts of one VUser, each of two calls to different
// dependencies.
func instanceRows(c *instanceCollector, n int, pay func(i int) float64) {
	for i := range n {
		at := exemplarFixtureStart.Add(time.Duration(i)*time.Second + 100*time.Millisecond)
		row := func(action, target string, start time.Time, ms float64) *TransactionEvent {
			return &TransactionEvent{Timestamp: start, Group: "shop", ActionName: action, Population: "action", VUserID: 1, VUserLifetime: 1, Iteration: int64(i), DependencyType: "http", DependencyTarget: target, DurationMs: ms, TTFBMs: ms, Success: true}
		}
		c.add(row("cart", "cart", at, 40))
		c.add(row("pay", "payments", at.Add(20*time.Millisecond), pay(i)))
		whole := row("Checkout", "payments", at, 20+pay(i))
		whole.Population, whole.BusinessTransaction = "transaction", true
		c.add(whole)
		stopped := *whole
		stopped.Interrupted = true
		c.add(&stopped)
	}
}

func TestRCAInstanceCollector(t *testing.T) {
	c := newInstanceCollector(&RunArchiveManifest{}, secondWindows(300))
	instanceRows(c, 200, func(int) float64 { return 100 })
	c.finish()
	c.add(&TransactionEvent{})
	e := c.evidence()
	if len(e.Transactions) != 1 || len(e.Transactions[0].Instances) != 200 {
		t.Fatalf("%+v", e)
	}
	x := e.Transactions[0].Instances[7]
	// 120 ms of 140 ms of requests: 20 of them at once.
	if !x.Joined || x.DurationMs != 120 || x.OverlapMs != 20 || len(x.Calls) != 2 || x.Calls[1].Phases[timeAnatomyPhaseServer] != 100 || x.Calls[1].Count != 1 ||
		e.Transactions[0].Calls[x.Calls[1].Call] != (rca.AttributedCall{Action: "pay", Dependency: "http:payments"}) {
		t.Fatalf("%+v %+v", x, e.Transactions[0].Calls)
	}
	c.rename("http:payments", "http:other")
	if e.Transactions[0].Calls[1].Dependency != "http:other" || len(c.limitations()) != 0 {
		t.Fatalf("%+v %+v", e.Transactions[0].Calls, c.limitations())
	}
	if len(rca.InstancePhases) != timeAnatomyPhaseCount || rca.InstancePhases[timeAnatomyPhaseConnect] != "connect" || rca.InstancePhases[timeAnatomyPhaseTLS] != "tls" || rca.InstancePhases[timeAnatomyPhaseDownload] != "download" || rca.InstancePhases[timeAnatomyPhaseUnsplit] != rca.PhaseUnsplit {
		t.Fatal("the engine's phases are in another order")
	}
	series := seriesByID(c.phaseSeries([]rca.Series{{ID: "transaction/Checkout/p95_ms"}}))
	if s := series[rca.PhaseSeriesID("Checkout", "server")]; len(series) != 2 || s.Role != rca.RoleDetail || !slices.ContainsFunc(s.Points, func(p rca.SeriesPoint) bool { return p.Valid && p.Value == 140 }) {
		t.Fatalf("%+v", series)
	}
	if got := c.phaseSeries(nil); len(got) != 0 {
		t.Fatalf("a transaction that is not judged: %+v", got)
	}
}

// Over the bound a transaction keeps an even sample: instances from the whole
// run, whatever they took.
func TestRCAInstanceCollectorSamplesEvenly(t *testing.T) {
	before := maxInstanceBytes
	maxInstanceBytes = 64 << 10
	defer func() { maxInstanceBytes = before }()
	c := newInstanceCollector(&RunArchiveManifest{}, secondWindows(4000))
	instanceRows(c, 4000, func(i int) float64 { return 100 + float64(i%2)*200 })
	kept := c.evidence().Transactions[0].Instances
	early, slow := 0, 0
	for _, x := range kept {
		if x.Window < 2000 {
			early++
		}
		if x.DurationMs > 200 {
			slow++
		}
	}
	n := float64(len(kept))
	if c.bytes > maxInstanceBytes || n < 100 || math.Abs(float64(early)/n-.5) > .12 || math.Abs(float64(slow)/n-.5) > .12 {
		t.Fatalf("%d bytes, %d kept, %d early, %d slow", c.bytes, len(kept), early, slow)
	}
	if limitationCodes(c.limitations()) != rca.LimitationAttributionTruncated {
		t.Fatalf("%+v", c.limitations())
	}
}

func TestRCAAttributionsAreTrimmedBeforeTheGraph(t *testing.T) {
	a := rca.Assessment{Hypotheses: []rca.Hypothesis{}}
	for i := range 4 {
		x := rca.Attribution{Symptom: fmt.Sprint(i), ChangeMs: float64(100 * (i + 1))}
		for j := range 8 {
			x.Components = append(x.Components, rca.AttributionComponent{Action: fmt.Sprint(j), DeltaMs: 10})
		}
		a.Attributions = append(a.Attributions, x)
	}
	a.Graph.Nodes, a.Graph.Edges = []rca.GraphNode{{ID: "n"}}, []rca.GraphEdge{{Used: true}}
	stored := a.Attributions
	trimRCAAssessment(&a, func() bool { return len(a.Attributions) <= 2 })
	if len(a.Attributions) != 2 || a.Attributions[0].ChangeMs != 400 || a.Attributions[0].ResidualMs != 400 || len(a.Graph.Edges) != 1 || len(a.Graph.Nodes) != 1 || len(stored[0].Components) != 8 {
		t.Fatalf("%+v", a)
	}
}

// The dashboard states the same lines (rcaModel.test.ts).
func TestReportAttributionTexts(t *testing.T) {
	onset := time.Date(2026, 10, 5, 12, 3, 20, 0, time.UTC)
	got := rcaAttributionLines(rca.Attribution{Basis: rca.AttributionTailMean, ChangeMs: 200, Instances: 100, ReferenceInstances: 90, ResidualMs: 50,
		Phases:     []rca.AttributionPhase{{Phase: "server", DeltaMs: 210, Onset: &onset}, {Phase: rca.PhaseOverlap, DeltaMs: -10}, {Phase: "dns", DeltaMs: .2}},
		Components: []rca.AttributionComponent{{Action: "POST /pay", Dependency: "http:payments", DeltaMs: 150, Calls: 4, ReferenceCalls: 2, CountMs: 150}}})
	want := []string{
		"The mean of the slowest 5% changed by +200 ms over 100 instances against 90",
		"Server time: +210 ms, 105% of the added time, rising from 2026-10-05 12:03:20 UTC",
		"Overlap between parallel requests: " + rcaEffectText(rca.Anomaly{Effect: -10, Unit: "ms"}) + ", -5% of the added time",
		"POST /pay (http:payments): +150 ms, 75% of the added time; +150 ms of it from 4.0 calls each instead of 2.0",
		"Other calls, time outside requests and overlap: +50 ms, 25% of the added time",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	for _, c := range []struct {
		pct    float64
		basis  string
		phases []string
		want   string
	}{
		{75, rca.AttributionMean, nil, "75% of the added mean time was spent in calls to http:payments"},
		{130, rca.AttributionMean, []string{"dns", "connect", rca.PhaseUnsplit}, "All of the added mean time was spent in the DNS, connect time of calls to http:payments"},
		{-3, rca.AttributionTailMean, nil, "None of the time added to the slowest 5% was spent in calls to http:payments"},
	} {
		if got := rcaAddedTimeText(rca.Hypothesis{ExplainsPct: &c.pct, ExplainsBasis: c.basis, ExplainsWhere: []string{"http:payments"}, ExplainsPhases: c.phases}); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	if got := rcaAddedTimeText(rca.Hypothesis{}); got != "" {
		t.Error(got)
	}
}
