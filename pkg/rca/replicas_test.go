package rca

import (
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// workloadReplicas is one workload's replica count: from it until a bucket,
// then to it.
func workloadReplicas(kind, workload string, from, to float64, at int) Series {
	values := make([]float64, 200)
	for i := range values {
		if values[i] = from; i >= at {
			values[i] = to
		}
	}
	s := detectSeries("monitor/prometheus/prom/"+kind+"/"+workload, values)
	s.Kind, s.Measures, s.Unit, s.Observation = SeriesProvider, kind, "replicas", ObservationSnapshot
	s.Nodes, s.Measured = []string{InfrastructureNodeID(InfraWorkload, "shop/"+workload)}, &Measured{Source: "prom"}
	return s
}

// Latency rises at bucket 60; more replicas were wanted at 50.
func TestReplicasWantedAreHeldAgainstThoseReady(t *testing.T) {
	const wantedAt, onset = 50, 60
	judge := func(ready ...Series) (*Hypothesis, SignatureVerdict) {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		series = append(series[:1], append(ready, workloadReplicas(signatures.KindReplicasDesired, "api", 2, 6, wantedAt))...)
		anomalies = anomalies[:1]
		anomalies[0].Onset, anomalies[0].End = detectStart.Add(onset*detectBucket), detectStart.Add(200*detectBucket)
		found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series[1:]})
		hypotheses, verdicts, _, _ := hypothesize(append(anomalies, found...), series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
		i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "autoscaling_lag" })
		return hypothesisFor(hypotheses, "autoscaling_lag"), verdicts[0].Signatures[i]
	}
	ready := func(workload string, at int) Series {
		return workloadReplicas(signatures.KindReplicasReady, workload, 2, 6, at)
	}
	never, v := judge(ready("api", 200))
	if never == nil || v.Verdict != signatures.Supported || len(v.Reasons) != 0 {
		t.Fatalf("never ready: %+v", v)
	}
	if h, v := judge(ready("api", 75)); h == nil || h.Score != never.Score-0.5 || len(v.Reasons) != 1 {
		t.Errorf("ready at 75, the symptom going on: %+v", v)
	}
	if h, v := judge(ready("api", 52)); h != nil || v.Verdict != signatures.Contradicted {
		t.Errorf("ready before the symptom: %+v", v)
	}
	if h, v := judge(ready("cart", 200)); h != nil || v.Verdict != signatures.MissingEvidence {
		t.Errorf("another workload's: %+v", v)
	}
	if h, v := judge(); h != nil || !slices.Equal(v.Missing, []string{signatures.KindReplicasReady}) {
		t.Errorf("not measured: %+v", v)
	}
}

// Latency rises at bucket 60; the ready replicas fell at 50.
func TestReplicasLostAreHeldAgainstThoseWanted(t *testing.T) {
	const lostAt, onset = 50, 60
	judge := func(wanted ...Series) (*Hypothesis, SignatureVerdict) {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		series = append(series[:1], append(wanted, workloadReplicas(signatures.KindReplicasReady, "api", 6, 2, lostAt))...)
		anomalies = anomalies[:1]
		anomalies[0].Onset, anomalies[0].End = detectStart.Add(onset*detectBucket), detectStart.Add(200*detectBucket)
		found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series[1:]})
		hypotheses, verdicts, _, _ := hypothesize(append(anomalies, found...), series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
		i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "replicas_lost" })
		return hypothesisFor(hypotheses, "replicas_lost"), verdicts[0].Signatures[i]
	}
	wanted := func(workload string, to float64) Series {
		return workloadReplicas(signatures.KindReplicasDesired, workload, 6, to, lostAt)
	}
	h, v := judge(wanted("api", 6))
	if h == nil || v.Verdict != signatures.Supported || len(v.Reasons) != 0 {
		t.Fatalf("still wanted: %+v %+v", h, v)
	}
	if reasonWith(h.ConfidenceReasons, "how many replicas were wanted was not measured") {
		t.Errorf("measured: %v", h.ConfidenceReasons)
	}
	if h, v := judge(wanted("api", 2)); h != nil || v.Verdict != signatures.Contradicted {
		t.Errorf("scaled in: %+v", v)
	}
	// Six were wanted again, and not there yet, when latency rose: it lacked replicas,
	// but had lost none.
	wantedAgain := func(low float64, from, to int) Series {
		s := wanted("api", 6)
		for i := from; i < to; i++ {
			s.Points[i].Value = low
		}
		return s
	}
	for name, from := range map[string]int{"with them": lostAt, "a little before them": lostAt - 1} {
		if h, v := judge(wantedAgain(2, from, onset-2)); h != nil || v.Verdict != signatures.Contradicted || !reasonWith(v.Reasons, "no more were wanted then") {
			t.Errorf("scaled in %s, and out again before the symptom: %+v", name, v)
		}
	}
	if h, v := judge(wantedAgain(4, lostAt, 200)); h == nil || v.Verdict != signatures.Supported {
		t.Errorf("scaled in to four, of which two were lost: %+v", v)
	}
	for name, h := range map[string]*Hypothesis{"not measured": first(judge()), "another workload's": first(judge(wanted("cart", 6)))} {
		if h == nil || h.Confidence == ConfidenceHigh || !reasonWith(h.ConfidenceReasons, "how many replicas were wanted was not measured") {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

func first(h *Hypothesis, _ SignatureVerdict) *Hypothesis { return h }

// A deployment a provider recorded names a cause of its own, on what the
// symptom depends on alone; one after the onset is weak.
func TestDeploymentEventHypothesis(t *testing.T) {
	deployment := func(node string, at ...int) Series {
		s := rareEvents(node, 200, at...)
		s.ID, s.Measures = "event/observability/"+node+"/deployment", signatures.KindDeployEvent
		return s
	}
	hypotheses, _, outcome, _ := eventHypotheses(t, false, deployment("SERVICE-1", 48))
	if h := hypothesisFor(hypotheses, "deployment_change"); outcome != OutcomeSupported || h == nil || h.Confidence != ConfidenceHigh || hypothesisFor(hypotheses, "provider_event") != nil {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
	hypotheses, _, _, _ = eventHypotheses(t, false, deployment("SERVICE-1", 70))
	if h := hypothesisFor(hypotheses, "deployment_change"); h == nil || h.Confidence != ConfidenceLow {
		t.Fatalf("while under way: %+v", hypotheses)
	}
	hypotheses, _, outcome, limitations := eventHypotheses(t, false, deployment("SERVICE-9", 48))
	if len(hypotheses) != 0 || outcome != OutcomeInsufficientEvidence || !hasLimitation(limitations, LimitationProviderEventsUnconnected) {
		t.Fatalf("elsewhere: %s %+v %+v", outcome, hypotheses, limitations)
	}
	if hypotheses, _, outcome, _ = eventHypotheses(t, false, deployment("SERVICE-1")); len(hypotheses) != 0 || outcome != OutcomeInsufficientEvidence {
		t.Fatalf("none: %s %+v", outcome, hypotheses)
	}
}

// An event of a node or an eviction names node pressure by itself, and like
// any provider event only on what the symptom depends on.
func TestNodeEventHypothesis(t *testing.T) {
	for _, kind := range []string{signatures.KindNodeCondition, signatures.KindEviction} {
		event := func(node string) Series {
			s := rareEvents(node, 200, 48)
			s.ID, s.Measures = "event/cluster/"+node+"/"+kind, kind
			return s
		}
		hypotheses, _, outcome, _ := eventHypotheses(t, false, event("SERVICE-1"))
		if h := hypothesisFor(hypotheses, "node_pressure"); outcome != OutcomeSupported || h == nil {
			t.Fatalf("%s: %s %+v", kind, outcome, hypotheses)
		}
		hypotheses, _, outcome, limitations := eventHypotheses(t, false, event("SERVICE-9"))
		if len(hypotheses) != 0 || outcome != OutcomeInsufficientEvidence || !hasLimitation(limitations, LimitationProviderEventsUnconnected) {
			t.Fatalf("%s elsewhere: %s %+v", kind, outcome, hypotheses)
		}
	}
}
