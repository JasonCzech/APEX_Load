package api

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// shippedMetricKinds is the evidence kind of every metric the platform's
// presets, packs and contracts name; "" is unclassified by design. A new
// metric must be added here, so it cannot silently read as nothing or as the
// wrong cause.
var shippedMetricKinds = map[string]string{
	// Inference packs.
	"vllm.kv_cache_usage_perc": signatures.KindKVCache, "vllm.num_requests_running": "", "vllm.num_requests_waiting": signatures.KindInferenceQueue,
	"vllm.num_preemptions_rate": signatures.KindPreemption, "vllm.time_to_first_token_p95_ms": signatures.KindTTFT, "vllm.time_per_output_token_p95_ms": signatures.KindTPOT,
	"vllm.request_queue_time_avg_ms": signatures.KindInferenceQueue, "vllm.request_prefill_time_avg_ms": "", "vllm.request_decode_time_avg_ms": "",
	"vllm.generation_tokens_per_sec": "", "vllm.prompt_tokens_per_sec": "", "vllm.prefix_cache_hit_pct": "",
	"nim.kv_cache_usage_perc": signatures.KindKVCache, "nim.num_requests_running": "", "nim.num_requests_waiting": signatures.KindInferenceQueue,
	"nim.time_to_first_token_p95_ms": signatures.KindTTFT, "nim.time_per_output_token_p95_ms": signatures.KindTPOT, "nim.generation_tokens_per_sec": "",
	"tgi.queue_size": signatures.KindInferenceQueue, "tgi.batch_current_size": "", "tgi.request_queue_duration_p95_ms": signatures.KindInferenceQueue,
	"tgi.time_per_token_p95_ms": signatures.KindTPOT, "tgi.generated_tokens_per_sec": "",
	"triton.kv_cache_block_utilization_pct": signatures.KindKVCache, "triton.pending_request_count": signatures.KindInferenceQueue,
	"triton.request_queue_duration_avg_ms": signatures.KindInferenceQueue, "triton.compute_infer_duration_avg_ms": "", "triton.inference_count_per_sec": "",
	"dcgm.gpu_utilization_pct": signatures.KindGPUCompute, "dcgm.mem_copy_utilization_pct": signatures.KindGPUCompute,
	"dcgm.fb_used_mib": "", "dcgm.fb_free_mib": "", "dcgm.power_usage_watts": "", "dcgm.gpu_temp_celsius": "",
	"dcgm.prof_sm_active_pct": signatures.KindGPUCompute, "dcgm.prof_sm_occupancy_pct": "",
	"dcgm.prof_pipe_tensor_active_pct": signatures.KindGPUCompute, "dcgm.prof_dram_active_pct": signatures.KindGPUCompute,
	"otel.gen_ai_server_ttft_p95_ms": signatures.KindTTFT, "otel.gen_ai_server_tpot_p95_ms": signatures.KindTPOT,
	"otel.gen_ai_server_request_duration_p95_ms": "", "otel.gen_ai_client_token_usage_per_sec": "",
	// Dashboard presets.
	"host_cpu_percent": signatures.KindCPU, "host_memory_percent": signatures.KindMemory, "process_cpu_cores": signatures.KindCPU,
	"process_memory_bytes": signatures.KindMemory, "http_request_rate": "", "go_heap_bytes": signatures.KindMemory,
	"go_gc_seconds_rate": signatures.KindGC, "jvm_gc_seconds_rate": signatures.KindGC, "pod_cpu_cores": signatures.KindCPU,
	"pod_memory_bytes": signatures.KindMemory, "pod_restart_count": signatures.KindScaling, "pod_oom_kills": signatures.KindScaling,
	"deployment_replicas_available": signatures.KindScaling, "hpa_desired_replicas": signatures.KindScaling, "hpa_current_replicas": signatures.KindScaling,
	// GPU inference contract.
	"llm.gpu.kv_cache_usage_pct": signatures.KindKVCache, "llm.gpu.compute_utilization_pct": signatures.KindGPUCompute,
	"llm.gpu.memory_bandwidth_pct": signatures.KindGPUCompute, "llm.gpu.requests_waiting": signatures.KindInferenceQueue,
	"llm.gpu.preemptions_per_sec": signatures.KindPreemption, "llm.gpu.queue_time_ms": signatures.KindInferenceQueue,
	"llm.gpu.prefill_time_ms": "", "llm.gpu.decode_time_ms": "",
	// Oracle contract.
	"oracle.db.cpu_pct": signatures.KindCPU, "oracle.db.session_active": "", "oracle.db.wait_time_ms": signatures.KindDBWait,
	"oracle.db.lock_waits": signatures.KindDBWait, "oracle.db.parse_rate": "", "oracle.db.physical_reads": "", "oracle.db.redo_mb_s": "",
}

func TestEveryShippedMetricClassifiesAsListed(t *testing.T) {
	// name is what a preset or pack calls the metric; id is added to it, as
	// the adapter classifies a provider point by both.
	names := map[string]string{}
	for _, pack := range prometheus.InferenceMetricPacks() {
		for _, q := range pack.Queries {
			names[q.Name] = q.ID
		}
	}
	body, err := os.ReadFile("../prometheus/testdata/dashboard-presets.json")
	if err != nil {
		t.Fatal(err)
	}
	var presets []struct{ ID, Name string }
	if err := json.Unmarshal(body, &presets); err != nil {
		t.Fatal(err)
	}
	for _, q := range presets {
		names[q.Name] = q.ID
	}
	for _, spec := range append(gpuInferenceMetricContract(), oracleDBMetricContract()...) {
		names[spec.CanonicalName] = ""
	}
	for name, id := range names {
		want, listed := shippedMetricKinds[name]
		if !listed {
			t.Errorf("%q is not listed: give its evidence kind, or \"\" if it is unclassified by design", name)
			continue
		}
		if got := signatures.Classify(name + " " + id); got != want {
			t.Errorf("%q: classified %q, listed %q", name, got, want)
		}
	}
	for name := range shippedMetricKinds {
		if _, shipped := names[name]; !shipped {
			t.Errorf("%q is listed but no preset, pack or contract names it", name)
		}
	}
}
