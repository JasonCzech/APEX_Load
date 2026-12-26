package rca

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

const (
	symptomSeries = "transaction/checkout/p95_ms"
	cpuSeries     = "monitor/dynatrace/dt/cpu/abc"
)

// hypothesisFixture is a checkout latency onset at 10 minutes, a CPU onset
// on the service behind its dependency, and the graph that connects them
// when mapped is true.
func hypothesisFixture(cpuOnset time.Duration, uncertainty time.Duration, mapped bool) ([]Anomaly, []Series, Graph) {
	symptom := Anomaly{ID: "symptom", Series: symptomSeries, Onset: detectStart.Add(10 * time.Minute), End: detectStart.Add(20 * time.Minute), OnsetUncertainty: uncertainty,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12, Evidence: []EvidenceRef{{ID: "e-symptom", Kind: "interval"}}}
	cpu := Anomaly{ID: "cpu", Series: cpuSeries, Onset: detectStart.Add(cpuOnset), End: detectStart.Add(20 * time.Minute), OnsetUncertainty: uncertainty,
		Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 8, Evidence: []EvidenceRef{{ID: "e-cpu", Kind: "monitor_series"}}}
	series := []Series{
		{ID: symptomSeries, Kind: SeriesLatency},
		{ID: cpuSeries, Kind: SeriesProvider, Measures: signatures.KindCPU, Nodes: []string{EntityNodeID("dynatrace", "SERVICE-1")}},
	}
	input := GraphInput{
		Calls:    []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
		Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "api.shop.local", Type: "SERVICE"}},
	}
	if mapped {
		input.Mappings = []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}}
	}
	graph, _ := BuildGraph(input, nil)
	return []Anomaly{symptom, cpu}, series, graph
}

// allJudged marks every series as judged in both scopes.
func allJudged(series []Series) JudgedSeries {
	judged := JudgedSeries{}
	for _, s := range series {
		judged.markSpan(ScopeTime, s.ID, detectStart.Add(-time.Hour), detectStart.Add(24*time.Hour))
		judged.markSpan(ScopeLoad, s.ID, detectStart.Add(-time.Hour), detectStart.Add(24*time.Hour))
	}
	return judged
}

func hypothesisFor(hypotheses []Hypothesis, signature string) *Hypothesis {
	for i := range hypotheses {
		if hypotheses[i].Signature == signature {
			return &hypotheses[i]
		}
	}
	return nil
}

func TestConnectedPrecedingCauseIsSupported(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	hypotheses, outcome, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if outcome != OutcomeSupported || h == nil || h.Rank != 1 || h.Confidence != ConfidenceHigh || len(h.Symptoms) != 1 || h.Symptoms[0] != "symptom" ||
		len(h.Chain) != 1 || h.Chain[0].Relation != RelationPrecedes || h.Chain[0].From != "cpu" || len(h.Supporting) != 1 || h.Supporting[0].ID != "e-cpu" || h.Falsification == "" {
		t.Fatalf("%s %+v", outcome, hypotheses)
	}
	// The competitors that could not be judged are named.
	if len(h.Limitations) == 0 || !strings.Contains(strings.Join(h.Limitations, " "), "garbage_collection") {
		t.Fatalf("%+v", h.Limitations)
	}
}

func TestUnconnectedEvidenceGivesLowConfidence(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, false)
	hypotheses, outcome, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if outcome != OutcomeSupported || h == nil || h.Confidence != ConfidenceLow || !strings.Contains(strings.Join(h.ConfidenceReasons, " "), "approve the dependency's mapping") {
		t.Fatalf("%+v", hypotheses)
	}
}

func TestOverlappingUncertaintyStaysUnordered(t *testing.T) {
	// The CPU onset is 20 s earlier, inside both onsets' 15 s uncertainty.
	anomalies, series, graph := hypothesisFixture(10*time.Minute-20*time.Second, 15*time.Second, true)
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if h == nil || h.Chain[0].Relation != RelationUnordered || h.Confidence != ConfidenceMedium {
		t.Fatalf("%+v", h)
	}
	// Twenty seconds apart with 5 s uncertainties is ordered.
	anomalies, series, graph = hypothesisFixture(10*time.Minute-20*time.Second, 5*time.Second, true)
	hypotheses, _, _ = Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Chain[0].Relation != RelationPrecedes {
		t.Fatalf("%+v", h)
	}
}

func TestOnsetsAtALoadStepAreMarked(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// A level settles at 7 m 30 s, so its load step was at 7 m.
	levels := []LoadLevel{{Start: detectStart.Add(7*time.Minute + 30*time.Second), End: detectStart.Add(30 * time.Minute), VUsers: 50}}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, levels, DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Chain[0].Relation != RelationLoadCoincident {
		t.Fatalf("%+v", h)
	}
}

func TestOutcomesWithoutSupport(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// CPU measured on the path but flat: contradicted, nothing supported.
	hypotheses, outcome, _ := Hypothesize(anomalies[:1], series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if outcome != OutcomeNoSupportedHypothesis || len(hypotheses) != 0 {
		t.Fatalf("flat: %s %+v", outcome, hypotheses)
	}
	// Nothing measured for any signature.
	hypotheses, outcome, limitations := Hypothesize(anomalies[:1], series[:1], allJudged(series[:1]), graph, oneLevel(200), DefaultDetectParams)
	if outcome != OutcomeInsufficientEvidence || len(hypotheses) != 0 || !hasLimitation(limitations, LimitationSignaturesUnmeasured) {
		t.Fatalf("unmeasured: %s %+v", outcome, limitations)
	}
	// No symptom to explain.
	_, outcome, limitations = Hypothesize(anomalies[1:], series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if outcome != OutcomeNoSupportedHypothesis || !hasLimitation(limitations, LimitationNoSymptoms) {
		t.Fatalf("no symptoms: %s %+v", outcome, limitations)
	}
	// Evidence that began after the symptom does not support it.
	late, series, graph := hypothesisFixture(12*time.Minute, 10*time.Second, true)
	if hypotheses, _, _ := Hypothesize(late, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams); hypothesisFor(hypotheses, "resource_pressure") != nil {
		t.Fatalf("late cause supported: %+v", hypotheses)
	}
}

func TestLittlesLaw(t *testing.T) {
	queue := InfrastructureNodeID("queue", "orders")
	series := func(id, measure, unit string, value func(i int) float64) Series {
		s := detectSeries(id, nil)
		s.Kind, s.Measures, s.Unit, s.Nodes = SeriesProvider, measure, unit, []string{queue}
		for i := 0; i < 30; i++ {
			s.Points = append(s.Points, SeriesPoint{At: detectStart.Add(time.Duration(i) * detectBucket), Value: value(i), Valid: true})
		}
		return s
	}
	// 50 msg/s staying 200 ms in the queue keeps 10 messages queued.
	flat := []Series{
		series("depth", signatures.KindQueueDepth, "messages", func(int) float64 { return 10 }),
		series("rate", signatures.KindArrivalRate, "messages/s", func(int) float64 { return 50 }),
		series("residence", signatures.KindResidenceTime, "ms", func(int) float64 { return 200 }),
	}
	checks := LittlesLawChecks(flat, oneLevel(30))
	if len(checks) != 1 || !checks[0].Eligible || checks[0].Ratio < 0.99 || checks[0].Ratio > 1.01 || checks[0].Queue != queue {
		t.Fatalf("%+v", checks)
	}
	// One subscription's depth is comparable with its topic's rate, one of
	// several is not, and neither hides the topic's own.
	part := func(name string, value float64) Series {
		s := series("sub-"+name, signatures.KindQueueDepth, "messages", func(int) float64 { return value })
		s.Part = name
		return s
	}
	for name, c := range map[string]struct {
		series []Series
		depth  float64
	}{
		"one":              {append([]Series{part("billing", 10)}, flat[1:]...), 10},
		"several":          {append([]Series{part("audit", 5000), part("billing", 3)}, flat[1:]...), 0},
		"beside the topic": {append([]Series{part("audit", 5000), part("billing", 3)}, flat...), 10},
	} {
		if checks := LittlesLawChecks(c.series, oneLevel(30)); len(checks) != 1 || checks[0].Eligible != (c.depth > 0) || checks[0].Depth != c.depth {
			t.Errorf("%s: %+v", name, checks)
		}
	}
	// A growing queue is not in steady state.
	growing := append([]Series{series("depth", signatures.KindQueueDepth, "messages", func(i int) float64 { return float64(10 + 5*i) })}, flat[1:]...)
	if checks := LittlesLawChecks(growing, oneLevel(30)); len(checks) != 1 || checks[0].Eligible || !strings.Contains(checks[0].Reason, "steady state") {
		t.Fatalf("%+v", checks)
	}
	// Without a residence time there is nothing to check.
	if checks := LittlesLawChecks(flat[:2], oneLevel(30)); len(checks) != 1 || checks[0].Eligible || !strings.Contains(checks[0].Reason, signatures.KindResidenceTime) {
		t.Fatalf("%+v", checks)
	}
}

func TestOneCauseBehindSeveralSymptomsIsOneHypothesis(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// A second transaction on the same dependency slows too.
	second := anomalies[0]
	second.ID, second.Series = "symptom-2", "action/GET /cart/p95_ms"
	anomalies = append(anomalies, second)
	series = append(series, Series{ID: second.Series, Kind: SeriesLatency})
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	var pressure []Hypothesis
	for _, h := range hypotheses {
		if h.Signature == "resource_pressure" {
			pressure = append(pressure, h)
		}
	}
	if len(pressure) != 1 || len(pressure[0].Symptoms) != 2 || len(pressure[0].Chain) != 2 || len(pressure[0].Supporting) != 1 {
		t.Fatalf("%+v", pressure)
	}
}

func TestUnjudgedSeriesAreNotEvidence(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// Detection never judged the CPU series, so its silence says nothing.
	judged := JudgedSeries{}
	judged.mark(ScopeTime, symptomSeries)
	_, outcome, limitations := Hypothesize(anomalies[:1], series, judged, graph, oneLevel(200), DefaultDetectParams)
	if outcome != OutcomeInsufficientEvidence || !hasLimitation(limitations, LimitationSignaturesUnmeasured) {
		t.Fatalf("%s %+v", outcome, limitations)
	}
}

func TestSeriesNodesResolveThroughAliases(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// The topology knows the service by its Smartscape ID; the CPU points by
	// its classic ID.
	series[1].Nodes = []string{EntityNodeID("dynatrace", "SERVICE-CLASSIC")}
	graph, _ := BuildGraph(GraphInput{
		Calls:    []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
		Entities: []GraphEntity{{Provider: "dynatrace", ID: "smartscape-1", Name: "api.shop.local", Type: "SERVICE", Aliases: []string{"SERVICE-CLASSIC"}}},
		Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "SERVICE-CLASSIC", Decision: MappingApproved}},
	}, nil)
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if h := hypothesisFor(hypotheses, "resource_pressure"); h == nil || h.Confidence != ConfidenceHigh {
		t.Fatalf("%+v", hypotheses)
	}
}

func TestLittlesLawKeysOnQueuesNotHosts(t *testing.T) {
	queue, pod := InfrastructureNodeID("queue", "orders"), InfrastructureNodeID("pod", "broker-0")
	depth := detectSeries("depth", nil)
	depth.Kind, depth.Measures, depth.Unit, depth.Nodes = SeriesProvider, signatures.KindQueueDepth, "messages", []string{pod, queue}
	if checks := LittlesLawChecks([]Series{depth}, oneLevel(30)); len(checks) != 1 || checks[0].Queue != queue {
		t.Fatalf("%+v", checks)
	}
}

func TestNoDetectionIsInsufficientEvidence(t *testing.T) {
	// A run without a steady level is never judged for onsets.
	got := Analyze(AnalysisInput{Validity: validityRun(20), Detection: DetectionInput{Series: []Series{detectSeries(symptomSeries, steady(40))}}}, nil)
	if got.Detection.Status != DetectionUnavailable || got.Outcome != OutcomeInsufficientEvidence || hasLimitation(got.Limitations, LimitationNoSymptoms) {
		t.Fatalf("%s %s %+v", got.Detection.Status, got.Outcome, got.Limitations)
	}
}

func TestValidityCapsHypothesisConfidence(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	for verdict, want := range map[string]string{ValidityValid: ConfidenceHigh, ValiditySuspect: ConfidenceMedium, ValidityUnknown: ConfidenceMedium, ValidityInvalid: ConfidenceLow} {
		hypotheses, _, _, limitations := hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, &Validity{Verdict: verdict, Reasons: []string{"generator_cpu"}}, runStates{})
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h.Confidence != want || (h.ConfidenceCap != nil) != (verdict != ValidityValid) || hasLimitation(limitations, LimitationValidityCapsConfidence) != (verdict != ValidityValid) {
			t.Errorf("%s: %s capped by %v", verdict, h.Confidence, h.ConfidenceCap)
		}
	}
}

func TestOneCauseAtBothScopesIsOneHypothesis(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
	// The same CPU series also differs from the baseline, and so does the
	// symptom's series.
	for _, a := range anomalies[:2] {
		load := a
		load.ID, load.Scope = a.ID+"-load", ScopeLoad
		anomalies = append(anomalies, load)
	}
	hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	var pressure []Hypothesis
	for _, h := range hypotheses {
		if h.Signature == "resource_pressure" {
			pressure = append(pressure, h)
		}
	}
	if len(pressure) != 1 || len(pressure[0].Symptoms) != 2 || len(pressure[0].Supporting) != 1 {
		t.Fatalf("%+v", pressure)
	}
}

func TestEngineVersionFollowsItsParameters(t *testing.T) {
	before := EngineVersion()
	previous := DefaultParams
	DefaultParams.Detect.MaxBaselineBuckets++
	after := EngineVersion()
	DefaultParams = previous
	if before == after || EngineVersion() != before || !strings.HasPrefix(before, EngineVersionBase+"+") {
		t.Fatalf("%s -> %s", before, after)
	}
}

func TestInferenceSignaturesOnTTFTAndTPOTSymptoms(t *testing.T) {
	ttftSeries := "transaction/chat/ttft_p95_ms"
	tpotSeries := "transaction/chat/tpot_p95_ms"
	kvSeries := "monitor/prometheus/vllm/vllm:kv_cache_usage_perc/abc"
	throttleSeries := "transaction/chat/throttle_rate"

	ttftSymptom := Anomaly{
		ID: "symptom-ttft", Series: ttftSeries, Onset: detectStart.Add(10 * time.Minute), End: detectStart.Add(20 * time.Minute),
		OnsetUncertainty: 5 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 11,
		Evidence: []EvidenceRef{{ID: "e-ttft", Kind: "interval"}},
	}
	tpotSymptom := Anomaly{
		ID: "symptom-tpot", Series: tpotSeries, Onset: detectStart.Add(10 * time.Minute), End: detectStart.Add(20 * time.Minute),
		OnsetUncertainty: 5 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 9,
		Evidence: []EvidenceRef{{ID: "e-tpot", Kind: "interval"}},
	}
	kvAnomaly := Anomaly{
		ID: "cause-kv", Series: kvSeries, Onset: detectStart.Add(7 * time.Minute), End: detectStart.Add(20 * time.Minute),
		OnsetUncertainty: 5 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 14,
		Evidence: []EvidenceRef{{ID: "e-kv", Kind: "monitor_series"}},
	}
	throttleAnomaly := Anomaly{
		ID: "cause-throttle", Series: throttleSeries, Onset: detectStart.Add(8 * time.Minute), End: detectStart.Add(20 * time.Minute),
		OnsetUncertainty: 5 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10,
		Evidence: []EvidenceRef{{ID: "e-throttle", Kind: "interval"}},
	}
	series := []Series{
		{ID: ttftSeries, Kind: SeriesLatency, Measures: signatures.KindTTFT},
		{ID: tpotSeries, Kind: SeriesLatency, Measures: signatures.KindTPOT},
		{ID: kvSeries, Kind: SeriesProvider, Measures: signatures.KindKVCache, Nodes: []string{EntityNodeID("prometheus", "VLLM-1")}},
		{ID: throttleSeries, Kind: SeriesErrorRate, Measures: signatures.KindRateLimit},
	}
	graph, _ := BuildGraph(GraphInput{
		Calls:    []GraphCall{{Transaction: "chat", Action: "POST /v1/chat/completions", DependencyType: "http", Target: "vllm.local"}},
		Entities: []GraphEntity{{Provider: "prometheus", ID: "VLLM-1", Name: "vllm.local", Type: "SERVICE"}},
		Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:vllm.local", Provider: "prometheus", EntityID: "VLLM-1", Decision: MappingApproved}},
	}, nil)

	hypotheses, outcome, _ := Hypothesize([]Anomaly{ttftSymptom, tpotSymptom, kvAnomaly, throttleAnomaly}, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	if outcome != OutcomeSupported {
		t.Fatalf("outcome = %s, hypotheses = %+v", outcome, hypotheses)
	}
	kvHyp := hypothesisFor(hypotheses, "kv_cache_saturation")
	if kvHyp == nil || kvHyp.Confidence != ConfidenceHigh || len(kvHyp.Symptoms) != 2 {
		t.Fatalf("expected high-confidence kv_cache_saturation explaining both TTFT and TPOT symptoms, got %+v", kvHyp)
	}
	rlHyp := hypothesisFor(hypotheses, "rate_limited")
	if rlHyp == nil || rlHyp.Confidence != ConfidenceMedium {
		t.Fatalf("expected medium-confidence rate_limited from throttle_rate series, got %+v", rlHyp)
	}
}

func TestLLMInferenceEvaluationCorpusAndFaultTrials(t *testing.T) {
	ttftSeries := "transaction/chat/ttft_p95_ms"
	tpotSeries := "transaction/chat/tpot_p95_ms"
	kvSeries := "monitor/prometheus/vllm/vllm:kv_cache_usage_perc/abc"
	gpuSeries := "monitor/prometheus/dcgm/DCGM_FI_DEV_GPU_UTIL/abc"
	queueSeries := "monitor/prometheus/vllm/vllm:num_requests_waiting/abc"
	throttleSeries := "transaction/chat/throttle_rate"

	nodeID := EntityNodeID("prometheus", "VLLM-1")
	const nBuckets = 90
	const faultBucket = 42 // 7 minutes at 10s bucket width
	faultStart := detectStart.Add(time.Duration(faultBucket) * detectBucket)
	levels := oneLevel(nBuckets)

	buildTrialSeries := func(seed int64, causeID, symptomID string) []Series {
		specs := []struct {
			id       string
			kind     string
			unit     string
			measures string
			nodes    []string
			evKind   string
			baseMean float64
			baseSD   float64
			faultVal float64
		}{
			{id: ttftSeries, kind: SeriesLatency, unit: "ms", measures: signatures.KindTTFT, evKind: "interval", baseMean: 80, baseSD: 2.5, faultVal: 460},
			{id: tpotSeries, kind: SeriesLatency, unit: "ms", measures: signatures.KindTPOT, evKind: "interval", baseMean: 12, baseSD: 0.4, faultVal: 58},
			{id: kvSeries, kind: SeriesProvider, unit: "ratio", measures: signatures.KindKVCache, nodes: []string{nodeID}, evKind: "monitor_series", baseMean: 0.35, baseSD: 0.015, faultVal: 0.96},
			{id: gpuSeries, kind: SeriesProvider, unit: "%", measures: signatures.KindGPUCompute, nodes: []string{nodeID}, evKind: "monitor_series", baseMean: 42, baseSD: 1.5, faultVal: 98},
			{id: queueSeries, kind: SeriesProvider, unit: "requests", measures: signatures.KindInferenceQueue, nodes: []string{nodeID}, evKind: "monitor_series", baseMean: 0.2, baseSD: 0.05, faultVal: 18},
			{id: throttleSeries, kind: SeriesErrorRate, unit: "ratio", measures: signatures.KindRateLimit, evKind: "interval", baseMean: 0.002, baseSD: 0.0005, faultVal: 0.32},
		}
		out := make([]Series, 0, len(specs))
		for _, sp := range specs {
			s := Series{
				ID:          sp.id,
				Kind:        sp.kind,
				Unit:        sp.unit,
				Measures:    sp.measures,
				Nodes:       sp.nodes,
				Observation: ObservationInterval,
				Bucket:      detectBucket,
				Evidence:    EvidenceRef{ID: "ev-" + sp.id, Kind: sp.evKind, Locator: sp.id},
				Points:      make([]SeriesPoint, nBuckets),
			}
			for b := 0; b < nBuckets; b++ {
				jitter := float64(((b+int(seed)*3)%5)-2) * 0.25 * sp.baseSD
				val := sp.baseMean + jitter
				if sp.id == causeID && b >= faultBucket {
					val = sp.faultVal + jitter
				} else if sp.id == symptomID && b >= faultBucket+2 {
					val = sp.faultVal + jitter
				}
				if val < 0 {
					val = 0
				}
				s.Points[b] = SeriesPoint{
					At:    detectStart.Add(time.Duration(b) * detectBucket),
					Value: val,
					Valid: true,
				}
			}
			out = append(out, s)
		}
		return out
	}

	graph, _ := BuildGraph(GraphInput{
		Calls:    []GraphCall{{Transaction: "chat", Action: "POST /v1/chat/completions", DependencyType: "http", Target: "vllm.local"}},
		Entities: []GraphEntity{{Provider: "prometheus", ID: "VLLM-1", Name: "vllm.local", Type: "SERVICE"}},
		Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:vllm.local", Provider: "prometheus", EntityID: "VLLM-1", Decision: MappingApproved}},
	}, nil)

	faultDefs := []struct {
		class       string
		expectedSig string
		causeSeries string
		symptomSer  string
	}{
		{class: "llm_kv_saturation", expectedSig: "kv_cache_saturation", causeSeries: kvSeries, symptomSer: tpotSeries},
		{class: "llm_gpu_saturation", expectedSig: "gpu_compute_saturation", causeSeries: gpuSeries, symptomSer: tpotSeries},
		{class: "llm_queue_buildup", expectedSig: "inference_queueing", causeSeries: queueSeries, symptomSer: ttftSeries},
		{class: "llm_rate_limit_429", expectedSig: "rate_limited", causeSeries: throttleSeries, symptomSer: ttftSeries},
	}

	manifest := EvalManifest{Schema: EvalManifestSchema}
	assessments := make(map[string]Assessment)

	seedSeq := int64(100)
	for _, fd := range faultDefs {
		for i := 0; i < 5; i++ {
			seedSeq++
			id := fd.class + "-" + string(rune('a'+i))
			trialSeries := buildTrialSeries(seedSeq, fd.causeSeries, fd.symptomSer)
			anomalies, detection, _ := Detect(DetectionInput{Levels: levels, Series: trialSeries}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
			if len(anomalies) < 2 {
				t.Fatalf("trial %s: expected >=2 detected anomalies from simulated series, got %d", id, len(anomalies))
			}
			hyps, outcome, _ := Hypothesize(anomalies, trialSeries, detection.Judged, graph, levels, DefaultDetectParams)
			if outcome != OutcomeSupported || len(hyps) == 0 || hyps[0].Signature != fd.expectedSig {
				t.Fatalf("trial %s: expected top-1 %q, got outcome=%s hyps=%+v", id, fd.expectedSig, outcome, hyps)
			}
			manifest.Trials = append(manifest.Trials, EvalTrial{
				ID:                id,
				Seed:              "seed-" + id,
				Class:             fd.class,
				RunID:             "run-" + id,
				FaultStart:        &faultStart,
				ExpectedSignature: fd.expectedSig,
				Assessment:        id + ".json",
			})
			assessments[id] = Assessment{
				SchemaVersion: AssessmentSchemaVersion,
				Outcome:       outcome,
				Inputs:        InputDigests{Engine: "engine-llm-eval"},
				Anomalies:     anomalies,
				Hypotheses:    hyps,
			}
		}
	}

	// Quiet controls: simulated noise with no injected fault -> Detect + Hypothesize produce no false attribution.
	for i := 0; i < 4; i++ {
		seedSeq++
		id := "llm-quiet-" + string(rune('a'+i))
		trialSeries := buildTrialSeries(seedSeq, "", "")
		anomalies, detection, _ := Detect(DetectionInput{Levels: levels, Series: trialSeries}, DefaultDetectParams, NewBudgeter(DefaultBudget, nil, nil))
		hyps, outcome, _ := Hypothesize(anomalies, trialSeries, detection.Judged, graph, levels, DefaultDetectParams)
		manifest.Trials = append(manifest.Trials, EvalTrial{
			ID:         id,
			Seed:       "seed-" + id,
			Class:      HealthyClass,
			RunID:      "run-" + id,
			Assessment: id + ".json",
		})
		assessments[id] = Assessment{
			SchemaVersion: AssessmentSchemaVersion,
			Outcome:       outcome,
			Inputs:        InputDigests{Engine: "engine-llm-eval"},
			Anomalies:     anomalies,
			Hypotheses:    hyps,
		}
	}

	scores, err := ScoreEvaluation(manifest, assessments, SplitAll)
	if err != nil {
		t.Fatalf("ScoreEvaluation: %v", err)
	}
	if scores.FaultTrials != 20 || scores.HealthyControls != 4 {
		t.Fatalf("unexpected trial counts: fault=%d controls=%d", scores.FaultTrials, scores.HealthyControls)
	}
	if scores.Top1.Value != 1.0 || scores.FalseAttribution.Value != 0.0 || scores.OnsetWithinTolerance.Value != 1.0 {
		t.Fatalf("expected Top1=1.0 FalseAttribution=0.0 OnsetWithinTolerance=1.0, got %+v", scores)
	}
}

// TestContradictionSaysWhetherItIsConnected: a flat CPU rules pressure out on
// the service the graph puts behind the symptom, and not on one nothing connects.
func TestContradictionSaysWhetherItIsConnected(t *testing.T) {
	for mapped, want := range map[bool]string{true: ContradictionConnected, false: ContradictionWeak} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, mapped)
		memory := series[1]
		memory.ID, memory.Measures = memory.ID+"/memory", signatures.KindMemory
		series = append(series, memory)
		_, verdicts, _, _ := hypothesize(anomalies[:1], series, allJudged(series), graph, oneLevel(200), DefaultParams, nil, nil, nil, runStates{})
		found := false
		for _, v := range verdicts[0].Signatures {
			if v.Signature == "resource_pressure" {
				found = true
				if v.Verdict != signatures.Contradicted || v.Contradiction != want {
					t.Errorf("mapped %t: %+v", mapped, v)
				}
			} else if (v.Verdict == signatures.Contradicted) != (v.Contradiction != "") {
				t.Errorf("%+v", v)
			}
		}
		if !found {
			t.Errorf("mapped %t: no verdict", mapped)
		}
	}
}

// How long a symptom outlasted its cause reaches the check of the hypothesis.
func TestACauseLongOverSettlesNoCheck(t *testing.T) {
	for recovered, want := range map[bool]string{false: signatures.FalsificationHolds, true: signatures.FalsificationNotChecked} {
		anomalies, series, graph := hypothesisFixture(7*time.Minute, 10*time.Second, true)
		anomalies[1].End, anomalies[1].Recovered = detectStart.Add(11*time.Minute), recovered
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h == nil || h.FalsificationResult == nil || h.FalsificationResult.Status != want {
			t.Errorf("recovered %t: %+v", recovered, h)
		}
	}
}

// A fault that comes back: the episode that ended before the symptom does not
// say that the one which began with it came first.
func TestAnEarlierEpisodeDoesNotOrderTheOneThatBeganWithTheSymptom(t *testing.T) {
	for name, tc := range map[string]struct {
		lead, end  time.Duration // of the earlier episode
		later      time.Duration
		direction  string
		relations  []string
		confidence string
	}{
		"ended, and came back with the symptom": {7 * time.Minute, 8 * time.Minute, 10 * time.Minute, DirectionIncrease, []string{RelationUnordered}, ConfidenceMedium},
		"ended, and came back before it":        {7 * time.Minute, 8 * time.Minute, 9 * time.Minute, DirectionIncrease, []string{RelationPrecedes}, ConfidenceHigh},
		"still under way":                       {7 * time.Minute, 15 * time.Minute, 10 * time.Minute, DirectionIncrease, []string{RelationPrecedes, RelationUnordered}, ConfidenceHigh},
		"ended, and fell with the symptom":      {7 * time.Minute, 8 * time.Minute, 10 * time.Minute, DirectionDecrease, []string{RelationPrecedes}, ConfidenceHigh},
	} {
		anomalies, series, graph := hypothesisFixture(tc.lead, 10*time.Second, true)
		again := anomalies[1]
		anomalies[1].End, anomalies[1].Recovered = detectStart.Add(tc.end), true
		again.ID, again.Onset, again.Direction = "cpu-again", detectStart.Add(tc.later), tc.direction
		anomalies = append(anomalies, again)
		hypotheses, _, _ := Hypothesize(anomalies, series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
		h := hypothesisFor(hypotheses, "resource_pressure")
		if h == nil {
			t.Errorf("%s: no hypothesis", name)
			continue
		}
		var relations []string
		for _, step := range h.Chain {
			relations = append(relations, step.Relation)
		}
		if !slices.Equal(relations, tc.relations) || h.Confidence != tc.confidence {
			t.Errorf("%s: %v %s, want %v %s: %v", name, relations, h.Confidence, tc.relations, tc.confidence, h.ConfidenceReasons)
		}
	}
}

// evictions are pods evicted at the service the fixture's cause is of, or at
// another connected to the symptom, each at its time.
func evictions(series []Series, graph GraphInput, at ...time.Duration) ([]Anomaly, []Series, Graph) {
	node := series[1].Nodes
	series = series[:1:1]
	var out []Anomaly
	for i, onset := range at {
		id := "event/k8s/api-" + string(rune('a'+i)) + "/eviction"
		series = append(series, Series{ID: id, Kind: SeriesEvent, Events: EventsRare, Measures: signatures.KindEviction, Role: RoleCause, Nodes: node})
		out = append(out, Anomaly{ID: id, Series: id, Onset: detectStart.Add(onset), End: detectStart.Add(onset + time.Minute), OnsetUncertainty: 10 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 10})
	}
	built, _ := BuildGraph(graph, nil)
	return out, series, built
}

func fixtureGraph() GraphInput {
	return GraphInput{
		Calls:    []GraphCall{{Transaction: "checkout", Action: "GET /cart", DependencyType: "http", Target: "api.shop.local"}},
		Entities: []GraphEntity{{Provider: "dynatrace", ID: "SERVICE-1", Name: "api.shop.local", Type: "SERVICE"}},
		Mappings: []GraphMapping{{ID: "m", Revision: 1, Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "SERVICE-1", Decision: MappingApproved}},
	}
}

// What keeps coming back is low, and so is what only came after the symptom: the
// two together are no more. One that came first alone is what it was.
func TestWeakEvidenceDoesNotAddUpToMedium(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(0, 10*time.Second, true)
	for name, tc := range map[string]struct {
		at         []time.Duration
		recurring  bool
		confidence string
	}{
		"one that keeps coming back":    {[]time.Duration{8 * time.Minute}, true, ConfidenceLow},
		"one after the symptom":         {[]time.Duration{13 * time.Minute}, false, ConfidenceLow},
		"both":                          {[]time.Duration{8 * time.Minute, 13 * time.Minute}, true, ConfidenceLow},
		"one before, and another after": {[]time.Duration{8 * time.Minute, 13 * time.Minute}, false, ConfidenceHigh},
	} {
		evicted, of, graph := evictions(series, fixtureGraph(), tc.at...)
		evicted[0].Recurring = tc.recurring
		hypotheses, _, _ := Hypothesize(append([]Anomaly{anomalies[0]}, evicted...), of, allJudged(of), graph, oneLevel(200), DefaultDetectParams)
		if h := hypothesisFor(hypotheses, "node_pressure"); h == nil || h.Confidence != tc.confidence || len(h.Chain) != len(tc.at) {
			t.Errorf("%s: %+v", name, h)
		}
	}
}

// A cause behind a dependency that only began after the symptom is no reason to
// doubt the dependency, which stays first.
func TestALaterCauseIsNotLiftedAboveItsDependency(t *testing.T) {
	anomalies, series, _ := hypothesisFixture(0, 10*time.Second, true)
	server := downstreamSeries("http:api.shop.local", "server_ms", signatures.KindDownstreamLatency, nil)
	slowed := Anomaly{ID: "server", Series: server.ID, Onset: detectStart.Add(8 * time.Minute), End: detectStart.Add(20 * time.Minute), OnsetUncertainty: 10 * time.Second, Scope: ScopeTime, Direction: DirectionIncrease, PeakZ: 12}
	for at, first := range map[time.Duration]string{8 * time.Minute: "node_pressure", 13 * time.Minute: "downstream_slowdown"} {
		evicted, of, graph := evictions(series, fixtureGraph(), at)
		of = append(of, server)
		hypotheses, _, _ := Hypothesize(append([]Anomaly{anomalies[0], slowed}, evicted...), of, allJudged(of), graph, oneLevel(200), DefaultDetectParams)
		near, deep := hypothesisFor(hypotheses, "downstream_slowdown"), hypothesisFor(hypotheses, "node_pressure")
		if near == nil || deep == nil || hypotheses[0].Signature != first || confidenceOrder(near.Confidence) > confidenceOrder(ConfidenceMedium) {
			t.Fatalf("evicted at %s: %+v", at, hypotheses)
		}
		if behind := reasonWith(near.ConfidenceReasons, ReasonCauseBehind); behind != (first == "node_pressure") {
			t.Errorf("evicted at %s: %v", at, near.ConfidenceReasons)
		}
	}
}

// That the connected series is not the earlier one is said whatever limits it.
func TestALimitDoesNotHideThatNoSeriesIsBothConnectedAndEarlier(t *testing.T) {
	anomalies, series, graph := hypothesisFixture(10*time.Minute, 10*time.Second, true)
	anomalies[1].Pattern = PatternBursts
	other := Series{ID: "monitor/other", Kind: SeriesProvider, Measures: signatures.KindCPU}
	earlier := anomalies[1]
	earlier.ID, earlier.Series, earlier.Pattern, earlier.Onset = "earlier", other.ID, "", detectStart.Add(7*time.Minute)
	series = append(series, other)
	hypotheses, _, _ := Hypothesize(append(anomalies, earlier), series, allJudged(series), graph, oneLevel(200), DefaultDetectParams)
	h := hypothesisFor(hypotheses, "resource_pressure")
	if h == nil || h.Confidence != ConfidenceMedium || !reasonWith(h.ConfidenceReasons, "no single series is both connected and earlier") || reasonWith(h.ConfidenceReasons, "the evidence began before") {
		t.Fatalf("%+v", h)
	}
}
