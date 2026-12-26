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
		if h, v := judge(wantedAgain(2, from, onset-2)); h != nil || v.Verdict != signatures.Contradicted || !reasonWith(v.Reasons, "not wanted any more, or were replaced before the symptom began") {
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

// What became of lost replicas is told by how many were wanted as they went, not by how
// many are when latency rises: at bucket 100 here.
func TestAReplicaLossIsToldFromAScaleInAsItHappens(t *testing.T) {
	const onset = 100
	type step struct {
		at int
		to float64
	}
	count := func(kind string, steps ...step) Series {
		s := workloadReplicas(kind, "api", steps[0].to, steps[0].to, 0)
		for _, step := range steps {
			for i := step.at; i < len(s.Points); i++ {
				s.Points[i].Value = step.to
			}
		}
		return s
	}
	const nearlyAll, later, untold = "nearly all of those wanted were when the symptom began", "not wanted any more, or were replaced before the symptom began", "does not show how many replicas were wanted"
	for name, tc := range map[string]struct {
		wanted, ready []step
		silent, away  [2]int // buckets in which the wanted count, and the ready one, were not measured
		reason        string // of a refusal, or of the cap
		supported     bool
	}{
		"lost, and ready again before it":                {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {76, 2}, {88, 6}}, reason: nearlyAll},
		"a tenth lost for good":                          {wanted: []step{{0, 20}}, ready: []step{{0, 20}, {90, 18}}, reason: nearlyAll},
		"scaled in":                                      {wanted: []step{{0, 6}, {90, 2}}, ready: []step{{0, 6}, {91, 2}}, reason: nearlyAll},
		"scaled in by steps":                             {wanted: []step{{0, 6}, {80, 4}, {90, 2}}, ready: []step{{0, 6}, {81, 4}, {91, 2}}, reason: nearlyAll},
		"scaled in by steps, and more wanted":            {wanted: []step{{0, 6}, {80, 4}, {90, 2}, {97, 6}}, ready: []step{{0, 6}, {81, 4}, {91, 2}}, reason: later},
		"a tenth lost, and more wanted":                  {wanted: []step{{0, 20}, {97, 30}}, ready: []step{{0, 20}, {85, 18}}, reason: later},
		"lost":                                           {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {90, 2}}, supported: true},
		"lost one by one":                                {wanted: []step{{0, 20}}, ready: []step{{0, 20}, {85, 19}, {88, 18}, {91, 17}, {94, 12}}, supported: true},
		"lost, and then fewer wanted a while":            {wanted: []step{{0, 6}, {88, 2}, {95, 6}}, ready: []step{{0, 6}, {80, 2}}, supported: true},
		"scaled in, out and then lost":                   {wanted: []step{{0, 6}, {80, 2}, {83, 6}}, ready: []step{{0, 6}, {80, 2}, {84, 6}, {86, 2}}, supported: true},
		"scaled in for good, just before":                {wanted: []step{{0, 6}, {onset, 2}}, ready: []step{{0, 6}, {onset - 1, 2}}, reason: later},
		"lost, replaced, then scaled in and more wanted": {wanted: []step{{0, 6}, {86, 2}, {98, 6}}, ready: []step{{0, 6}, {80, 2}, {84, 6}, {86, 2}}, reason: later},
		"lost, replaced, and lost again":                 {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {80, 2}, {84, 6}, {86, 2}}, supported: true},
		"lost, and some replaced":                        {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {80, 2}, {84, 4}}, supported: true},
		"wanted silent just before they went":            {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {81, 2}}, silent: [2]int{79, 96}, supported: true, reason: untold},
		"wanted not measured as they went":               {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {85, 2}}, silent: [2]int{75, 95}, supported: true, reason: untold},
		"neither measured as they went":                  {wanted: []step{{0, 6}}, ready: []step{{0, 6}, {85, 2}}, silent: [2]int{80, 90}, away: [2]int{80, 90}, supported: true, reason: untold},
		"ready not measured, fewer wanted":               {wanted: []step{{0, 6}, {82, 2}, {86, 6}}, ready: []step{{0, 6}, {85, 2}}, away: [2]int{80, 90}, supported: true, reason: untold},
	} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		wanted, ready := count(signatures.KindReplicasDesired, tc.wanted...), count(signatures.KindReplicasReady, tc.ready...)
		for i := tc.silent[0]; i < tc.silent[1]; i++ {
			wanted.Points[i].Valid = false
		}
		for i := tc.away[0]; i < tc.away[1]; i++ {
			ready.Points[i].Valid = false
		}
		series = append(series[:1], wanted, ready)
		anomalies = anomalies[:1]
		anomalies[0].Onset, anomalies[0].End = detectStart.Add(onset*detectBucket), detectStart.Add(200*detectBucket)
		found, _, _ := detect(t, DetectionInput{Levels: oneLevel(200), Series: series[1:]})
		hypotheses, verdicts, _, _ := hypothesize(append(anomalies, found...), series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
		i := slices.IndexFunc(verdicts[0].Signatures, func(v SignatureVerdict) bool { return v.Signature == "replicas_lost" })
		h, v := hypothesisFor(hypotheses, "replicas_lost"), verdicts[0].Signatures[i]
		switch {
		case !tc.supported:
			if h != nil || v.Verdict != signatures.Contradicted || !reasonWith(v.Reasons, tc.reason) {
				t.Errorf("%s: %+v", name, v)
			}
		case h == nil || v.Verdict != signatures.Supported:
			t.Errorf("%s: %+v", name, v)
		case reasonWith(h.ConfidenceReasons, untold) != (tc.reason == untold) || tc.reason == untold && h.Confidence == ConfidenceHigh:
			t.Errorf("%s: %s %v", name, h.Confidence, h.ConfidenceReasons)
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
