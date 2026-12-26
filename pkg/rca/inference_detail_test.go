package rca

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// gpuSeries is a monitor series of the inference server behind checkout.
func gpuSeries(metric, kind, unit string, values []float64) Series {
	s := downstreamSeries("http:payments", metric, kind, values)
	s.ID, s.Nodes = "monitor/prometheus/gpu/"+metric, []string{"dependency/http:payments"}
	s.Kind, s.Unit = SeriesProvider, unit
	if kind == signatures.KindInferencePhaseTime || kind == signatures.KindGPUThermal {
		s.Role = RoleDetail
	}
	return s
}

func TestInferenceDetailSaysWhichHalfGrew(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	slow := detectSeries("transaction/checkout/p95_ms", stepped(rng, 200, 100, 300, 800, 8))
	gpu := gpuSeries("gpu_util", signatures.KindGPUCompute, "%", stepped(rng, 200, 100, 40, 98, 1))
	prefill := gpuSeries("vllm_prefill_time_avg_ms", signatures.KindInferencePhaseTime, "ms", stepped(rng, 200, 100, 100, 500, 3))
	decode := gpuSeries("vllm_decode_time_avg_ms", signatures.KindInferencePhaseTime, "ms", noisy(rng, 200, 100, 3))
	hot := gpuSeries("dcgm_gpu_temp_c", signatures.KindGPUThermal, "C", stepped(rng, 200, 100, 55, 82, 1))
	other := gpuSeries("other_prefill_ms", signatures.KindInferencePhaseTime, "ms", stepped(rng, 200, 100, 100, 500, 3))
	other.Nodes = []string{"dependency/http:unrelated"}

	bare := hypothesisFor(judge(t, []Series{slow, gpu}, downstreamGraph(t)), "gpu_compute_saturation")
	h := hypothesisFor(judge(t, []Series{slow, gpu, prefill, decode, hot, other}, downstreamGraph(t)), "gpu_compute_saturation")
	if bare == nil || h == nil {
		t.Fatalf("no hypothesis: %+v %+v", bare, h)
	}
	if h.Confidence != bare.Confidence || h.Score != bare.Score {
		t.Errorf("detail moved the confidence: %s %v, was %s %v", h.Confidence, h.Score, bare.Confidence, bare.Score)
	}
	reasons := strings.Join(h.ConfidenceReasons, "\n")
	for _, want := range []string{
		"vllm_prefill_time_avg_ms rose from ", "the prefill half of the slow requests grew, and the decode half did not",
		"dcgm_gpu_temp_c rose from 5", "is no cause by itself",
	} {
		if !strings.Contains(reasons, want) {
			t.Errorf("%q is not in\n%s", want, reasons)
		}
	}
	if strings.Contains(reasons, "other_prefill_ms") {
		t.Errorf("cites a server nothing connects to the symptom:\n%s", reasons)
	}
	if len(h.Supporting) != len(bare.Supporting)+2 {
		t.Errorf("%d evidence, want %d", len(h.Supporting), len(bare.Supporting)+2)
	}

	// Without the decode half, nothing is said of it.
	h = hypothesisFor(judge(t, []Series{slow, gpu, prefill}, downstreamGraph(t)), "gpu_compute_saturation")
	if h == nil || !slices.ContainsFunc(h.ConfidenceReasons, func(r string) bool { return strings.HasSuffix(r, "the prefill half of the slow requests grew") }) {
		t.Errorf("%+v", h)
	}
	// Nor does what another server the symptom calls did describe this one.
	second := gpuSeries("second_prefill_ms", signatures.KindInferencePhaseTime, "ms", stepped(rng, 200, 100, 100, 500, 3))
	second.Nodes = []string{TransactionNodeID("checkout")}
	h = hypothesisFor(judge(t, []Series{slow, gpu, decode, second}, downstreamGraph(t)), "gpu_compute_saturation")
	if h == nil || reasonWith(h.ConfidenceReasons, "second_prefill_ms") {
		t.Errorf("%+v", h)
	}
	// They support nothing alone.
	if got := judge(t, []Series{slow, prefill, hot}, downstreamGraph(t)); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	// Heat says something of GPU compute only.
	queue := gpuSeries("waiting", signatures.KindInferenceQueue, "requests", stepped(rng, 200, 100, 5, 80, 1))
	h = hypothesisFor(judge(t, []Series{slow, queue, prefill, hot}, downstreamGraph(t)), "inference_queueing")
	if h == nil {
		t.Fatal("no inference_queueing")
	}
	if reasons = strings.Join(h.ConfidenceReasons, "\n"); !strings.Contains(reasons, "prefill half") || strings.Contains(reasons, "temp_c") {
		t.Error(reasons)
	}
}
