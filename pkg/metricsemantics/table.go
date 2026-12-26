package metricsemantics

import (
	"slices"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// entry begins a row: its kind's usual polarity and role, and no bound.
func entry(key, kind, unit, label string) Entry {
	polarity := signatures.Neutral
	if kind != "" {
		k, _ := KindNamed(kind)
		polarity = k.Polarity
	}
	return Entry{Key: key, Kind: kind, Polarity: polarity, Unit: unit, Role: RoleOf(kind), Label: label}
}

// falling marks a measure of what is left: it worsens as it falls, to zero.
func (e Entry) falling() Entry {
	e.Polarity = signatures.LowerIsWorse
	return e.of(0)
}

// left marks a measure of what is left of something that itself varies, so that
// having none left says nothing: a pool may still grow.
func (e Entry) left() Entry {
	e.Polarity = signatures.LowerIsWorse
	return e
}

// of sets the bound.
func (e Entry) of(bound float64) Entry {
	e.Bound = &bound
	return e
}

// within names the metric that measures its limit.
func (e Entry) within(limit string) Entry {
	e.LimitedBy = limit
	return e
}

// detail marks a measure that only describes another entry's.
func (e Entry) detail() Entry {
	e.Role = RoleDetail
	return e
}

// reads names the metrics a shipped query reads.
func (e Entry) reads(metrics ...string) Entry {
	e.Metrics = metrics
	return e
}

// in puts entries in a namespace and names the packs that emit them.
func in(namespace string, packs []string, entries ...Entry) []Entry {
	for i := range entries {
		entries[i].Namespace, entries[i].Packs = namespace, packs
	}
	return entries
}

// inverse marks a shipped query that falls as the metric it reads rises.
func (e Entry) inverse() Entry {
	e.Inverse = true
	return e
}

// pageCacheParts are the Prometheus metrics of memory that files fill, or that the
// kernel gives back when asked. They grow in health.
var pageCacheParts = []Entry{
	entry("node_memory_Cached_bytes", "", "bytes", "Host page cache"),
	entry("node_memory_Buffers_bytes", "", "bytes", "Host buffers"),
	entry("node_memory_Active_bytes", "", "bytes", "Host memory used lately, page cache included"),
	entry("node_memory_Active_file_bytes", "", "bytes", "Host page cache used lately"),
	entry("node_memory_Inactive_bytes", "", "bytes", "Host memory not used lately, page cache included"),
	entry("node_memory_Inactive_file_bytes", "", "bytes", "Host page cache not used lately"),
	entry("node_memory_Mapped_bytes", "", "bytes", "Host memory of mapped files"),
	entry("node_memory_SReclaimable_bytes", "", "bytes", "Host reclaimable kernel memory"),
	entry("node_memory_KReclaimable_bytes", "", "bytes", "Host reclaimable kernel memory, all of it"),
	entry("node_memory_Slab_bytes", "", "bytes", "Host kernel memory, reclaimable included"),
	entry("container_memory_cache", "", "bytes", "Container page cache"),
	entry("container_memory_mapped_file", "", "bytes", "Container memory of mapped files"),
	entry("container_memory_total_active_file_bytes", "", "bytes", "Container page cache used lately"),
	entry("container_memory_total_inactive_file_bytes", "", "bytes", "Container page cache not used lately"),
}

var pageCache = func() map[string]bool {
	out := map[string]bool{}
	for _, e := range pageCacheParts {
		out[e.Key] = true
	}
	return out
}()

// cacheWithin are those that are the page cache of another, which less them is memory
// that programs hold. All of the cache is taken from what was used lately too.
var cacheWithin = map[string]string{
	"node_memory_Cached_bytes":        "node_memory_Active_bytes",
	"node_memory_Active_file_bytes":   "node_memory_Active_bytes",
	"node_memory_Inactive_file_bytes": "node_memory_Inactive_bytes",
	"node_memory_SReclaimable_bytes":  "node_memory_Slab_bytes",
	"node_memory_KReclaimable_bytes":  "node_memory_Slab_bytes",
}

// memoryStates are the parts of an OpenTelemetry host memory metric that are
// not memory in use, under the attribute's name now and before: what is left,
// and what the kernel gives back when asked. Memory that is free falls as the page
// cache fills it, so only what is available says how much is left.
func memoryStates(metric, unit string) []Entry {
	var out []Entry
	for _, attribute := range []string{"system.memory.state", "state"} {
		part := func(state, kind, label string) Entry {
			return entry(metric+"{"+attribute+"=\""+state+"\"}", kind, unit, label)
		}
		out = append(out,
			part("free", signatures.KindMemory, "Host memory free").falling().detail(),
			part("available", signatures.KindMemory, "Host memory available").falling(),
			part("cached", "", "Host page cache"),
			part("buffers", "", "Host buffers"),
			part("buffered", "", "Host buffers"),
			part("inactive", "", "Host inactive memory"),
			part("slab_reclaimable", "", "Host reclaimable kernel memory"))
	}
	return out
}

// processorStates are the parts of an OpenTelemetry CPU metric under each name
// its attribute has had. A state other than idle is only part of the CPU in
// use, so it has no limit of its own.
func processorStates(metric, label string) []Entry {
	var out []Entry
	for _, attribute := range []string{"state", "cpu.mode", "system.cpu.state"} {
		out = append(out,
			entry(metric+"{"+attribute+"=\"idle\"}", signatures.KindCPU, "ratio", label+" idle").falling(),
			entry(metric+"{"+attribute+"!=\"idle\"}", signatures.KindCPU, "ratio", label+" in use, by state"))
	}
	return out
}

// clusterHealth are the measures of an Elasticsearch or OpenSearch cluster's own
// health.
func clusterHealth(product, title string) []Entry {
	return []Entry{
		entry(product+".node.heap_percent", signatures.KindMemory, "percent", title+" node heap in use").of(100),
		entry(product+".node.heap_bytes", signatures.KindMemory, "bytes", title+" node heap in use").detail(),
		entry(product+".node.cpu_percent", signatures.KindCPU, "percent", title+" node process CPU in use").of(100),
		entry(product+".node.index_total", signatures.KindThroughput, "count", title+" node documents indexed"),
		entry(product+".node.query_total", signatures.KindThroughput, "count", title+" node searches"),
		entry(product+".index.index_total", signatures.KindThroughput, "count", title+" index documents indexed"),
		entry(product+".index.query_total", signatures.KindThroughput, "count", title+" index searches"),
		entry(product+".index.documents", "", "count", title+" index documents"),
		entry(product+".index.store_bytes", "", "bytes", title+" index size"),
		entry(product+".cluster.status", "", "ratio", title+" cluster status"),
		entry(product+".cluster.nodes", "", "count", title+" cluster nodes"),
		entry(product+".cluster.active_shards", "", "count", title+" active shards"),
		entry(product+".cluster.unassigned_shards", "", "count", title+" unassigned shards"),
		entry(product+".cluster.pending_tasks", "", "count", title+" cluster state changes waiting"),
		entry(product+".cluster.active_shards_percent", "", "percent", title+" active shards"),
	}
}

// table is every metric's meaning. A metric whose words mislead the keywords
// (a limit, a total, a heap's next collection) is here to say so.
var table = slices.Concat(
	in(PrometheusQuery, []string{PackPrometheusPresets},
		entry("host_cpu_percent", signatures.KindCPU, "percent", "Host CPU in use").of(100).reads("node_cpu_seconds_total"),
		entry("host_memory_percent", signatures.KindMemory, "percent", "Host memory in use").of(100).reads("node_memory_MemAvailable_bytes"),
		entry("process_cpu_cores", signatures.KindCPU, "cores", "Process CPU").reads("process_cpu_seconds_total"),
		entry("process_memory_bytes", signatures.KindMemory, "bytes", "Process resident memory").reads("process_resident_memory_bytes"),
		entry("http_request_rate", signatures.KindThroughput, "requests/s", "HTTP requests").reads("http_requests_total"),
		entry("go_heap_bytes", signatures.KindMemory, "bytes", "Go heap in use").reads("go_memstats_heap_alloc_bytes"),
		entry("go_gc_seconds_rate", signatures.KindGC, "seconds/s", "Go garbage collection time").reads("go_gc_duration_seconds_sum"),
		entry("jvm_gc_seconds_rate", signatures.KindGC, "seconds/s", "JVM garbage collection time").reads("jvm_gc_collection_seconds_sum"),
		entry("pod_cpu_cores", signatures.KindCPU, "cores", "Pod CPU").reads("container_cpu_usage_seconds_total"),
		entry("pod_memory_bytes", signatures.KindMemory, "bytes", "Pod working-set memory").reads("container_memory_working_set_bytes"),
		entry("pod_restart_count", signatures.KindScaling, "count", "Container restarts").reads("kube_pod_container_status_restarts_total"),
		entry("pod_oom_kills", signatures.KindScaling, "count", "Out-of-memory kills").reads("container_oom_events_total"),
		entry("redis_cache_hit_percent", signatures.KindCacheHit, "percent", "Redis lookups answered").falling().reads("redis_keyspace_hits_total"),
		entry("postgres_statement_time_ms", signatures.KindDBQueryTime, "ms", "PostgreSQL mean statement time").reads("pg_stat_statements_seconds_total"),
		entry("mysql_statement_time_ms", signatures.KindDBQueryTime, "ms", "MySQL mean statement time").reads("mysql_perf_schema_events_statements_seconds_total"),
		entry("mysql_row_lock_waits", signatures.KindDBWait, "waits/s", "MySQL row lock waits").reads("mysql_global_status_innodb_row_lock_waits"),
		entry("mysql_row_lock_time", signatures.KindDBWait, "seconds/s", "MySQL time waiting for row locks").reads("mysql_global_status_innodb_row_lock_time"),
		entry("postgres_replication_lag_seconds", signatures.KindDBReplicationLag, "seconds", "PostgreSQL replication lag").reads("pg_replication_lag_seconds"),
		entry("mysql_replication_lag_seconds", signatures.KindDBReplicationLag, "seconds", "MySQL replication lag").reads("mysql_slave_status_seconds_behind_master"),
		entry("circuit_breaker_open_percent", signatures.KindBreakerOpen, "percent", "Circuit breaker open").of(100).reads("resilience4j_circuitbreaker_state"),
		entry("pod_cpu_throttled_percent", signatures.KindCPUThrottle, "percent", "Pod CPU periods throttled").of(100).reads("container_cpu_cfs_throttled_periods_total"),
		entry("host_disk_busy_percent", signatures.KindDiskBusy, "percent", "Busiest disk's time in use").of(100).reads("node_disk_io_time_seconds_total"),
		entry("host_disk_queue", signatures.KindDiskQueue, "requests", "Requests at the busiest disk").reads("node_disk_io_time_weighted_seconds_total"),
		entry("host_tcp_retransmits", signatures.KindNetLoss, "segments/s", "TCP segments sent again").reads("node_netstat_Tcp_RetransSegs"),
		entry("host_network_receive_drops", signatures.KindNetLoss, "packets/s", "Received packets the host dropped").reads("node_network_receive_drop_total"),
		entry("pod_network_receive_drops", signatures.KindNetLoss, "packets/s", "Received packets the pod dropped").reads("container_network_receive_packets_dropped_total"),
		entry("tomcat_threads_busy_percent", signatures.KindThreads, "percent", "Tomcat worker threads busy").of(100).reads("tomcat_threads_busy_threads"),
		entry("executor_queued_tasks", signatures.KindThreadQueue, "tasks", "Tasks waiting for an executor thread").reads("executor_queued_tasks"),
		entry("deployment_replicas_desired", signatures.KindReplicasDesired, "replicas", "Replicas wanted").reads("kube_deployment_spec_replicas"),
		entry("deployment_rollout_percent", signatures.KindDeployEvent, "percent", "Replicas not yet on the new version").of(100).reads("kube_deployment_status_replicas_updated").inverse(),
		entry("node_condition_pressure", signatures.KindNodeCondition, "percent", "Node under memory, disk or process ID pressure").of(100).reads("kube_node_status_condition"),
		entry("node_condition_not_ready", signatures.KindNodeCondition, "percent", "Node not ready").of(100).reads("kube_node_status_condition"),
		entry("pods_evicted", signatures.KindEviction, "pods", "Evicted pods").reads("kube_pod_status_reason"),
		entry("deployment_replicas_available", signatures.KindReplicasReady, "replicas", "Available replicas").reads("kube_deployment_status_replicas_available"),
		entry("hpa_desired_replicas", signatures.KindReplicasDesired, "replicas", "Replicas the autoscaler wants").reads("kube_horizontalpodautoscaler_status_desired_replicas"),
		entry("hpa_current_replicas", signatures.KindScaling, "replicas", "Replicas the autoscaler has").reads("kube_horizontalpodautoscaler_status_current_replicas"),
	),
	in(PrometheusQuery, []string{"vllm"},
		entry("vllm_kv_cache_usage", signatures.KindKVCache, "percent", "vLLM KV cache in use").of(100).reads("vllm:kv_cache_usage_perc", "vllm:gpu_cache_usage_perc"),
		entry("vllm_requests_running", "", "requests", "vLLM requests running").reads("vllm:num_requests_running"),
		entry("vllm_requests_waiting", signatures.KindInferenceQueue, "requests", "vLLM requests waiting").reads("vllm:num_requests_waiting"),
		entry("vllm_preemptions_rate", signatures.KindPreemption, "preemptions/s", "vLLM preemptions").reads("vllm:num_preemptions_total"),
		entry("vllm_ttft_p95_ms", signatures.KindTTFT, "ms", "vLLM time to first token").reads("vllm:time_to_first_token_seconds_bucket"),
		entry("vllm_tpot_p95_ms", signatures.KindTPOT, "ms", "vLLM time per output token").reads("vllm:time_per_output_token_seconds_bucket"),
		entry("vllm_queue_time_avg_ms", signatures.KindInferenceQueue, "ms", "vLLM queue time").reads("vllm:request_queue_time_seconds_sum"),
		entry("vllm_prefill_time_avg_ms", signatures.KindInferencePhaseTime, "ms", "vLLM prefill time").reads("vllm:request_prefill_time_seconds_sum"),
		entry("vllm_decode_time_avg_ms", signatures.KindInferencePhaseTime, "ms", "vLLM decode time").reads("vllm:request_decode_time_seconds_sum"),
		entry("vllm_generation_tokens_rate", signatures.KindThroughput, "tokens/s", "vLLM tokens generated").reads("vllm:generation_tokens_total"),
		entry("vllm_prompt_tokens_rate", signatures.KindThroughput, "tokens/s", "vLLM prompt tokens").reads("vllm:prompt_tokens_total"),
		entry("vllm_prefix_cache_hit_rate", "", "percent", "vLLM prefix cache hits").of(100).reads("vllm:prefix_cache_hits_total", "vllm:gpu_prefix_cache_hits_total"),
	),
	in(PrometheusQuery, []string{"nim"},
		entry("nim_kv_cache_usage", signatures.KindKVCache, "percent", "NIM KV cache in use").of(100).reads("gpu_cache_usage_perc", "vllm:kv_cache_usage_perc"),
		entry("nim_requests_running", "", "requests", "NIM requests running").reads("num_requests_running"),
		entry("nim_requests_waiting", signatures.KindInferenceQueue, "requests", "NIM requests waiting").reads("num_requests_waiting"),
		entry("nim_ttft_p95_ms", signatures.KindTTFT, "ms", "NIM time to first token").reads("time_to_first_token_seconds_bucket"),
		entry("nim_tpot_p95_ms", signatures.KindTPOT, "ms", "NIM time per output token").reads("time_per_output_token_seconds_bucket"),
		entry("nim_generation_tokens_rate", signatures.KindThroughput, "tokens/s", "NIM tokens generated").reads("generation_tokens_total"),
	),
	in(PrometheusQuery, []string{"tgi"},
		entry("tgi_queue_size", signatures.KindInferenceQueue, "requests", "TGI requests queued").reads("tgi_queue_size"),
		entry("tgi_batch_current_size", "", "requests", "TGI batch size").reads("tgi_batch_current_size"),
		entry("tgi_queue_duration_p95_ms", signatures.KindInferenceQueue, "ms", "TGI queue time").reads("tgi_request_queue_duration_bucket"),
		entry("tgi_time_per_token_p95_ms", signatures.KindTPOT, "ms", "TGI time per token").reads("tgi_request_mean_time_per_token_duration_bucket"),
		entry("tgi_generated_tokens_rate", signatures.KindThroughput, "tokens/s", "TGI tokens generated").reads("tgi_request_generated_tokens_sum"),
	),
	in(PrometheusQuery, []string{"triton_trtllm"},
		entry("trtllm_kv_cache_usage", signatures.KindKVCache, "percent", "TensorRT-LLM KV cache in use").of(100).reads("nv_trt_llm_kv_cache_block_metrics"),
		entry("triton_pending_requests", signatures.KindInferenceQueue, "requests", "Triton requests pending").reads("nv_inference_pending_request_count"),
		entry("triton_queue_duration_ms", signatures.KindInferenceQueue, "ms", "Triton queue time").reads("nv_inference_queue_duration_us"),
		entry("triton_compute_infer_ms", signatures.KindLatency, "ms", "Triton inference time").reads("nv_inference_compute_infer_duration_us"),
		entry("triton_inference_rate", signatures.KindThroughput, "inferences/s", "Triton inferences").reads("nv_inference_count"),
	),
	in(PrometheusQuery, []string{"dcgm_basic"},
		entry("dcgm_gpu_util", signatures.KindGPUCompute, "percent", "GPU busy").of(100).reads("DCGM_FI_DEV_GPU_UTIL"),
		entry("dcgm_mem_copy_util", signatures.KindGPUCompute, "percent", "GPU memory bandwidth in use").of(100).reads("DCGM_FI_DEV_MEM_COPY_UTIL"),
		entry("dcgm_fb_used_mib", "", "MiB", "GPU memory used").reads("DCGM_FI_DEV_FB_USED"),
		entry("dcgm_fb_free_mib", "", "MiB", "GPU memory free").reads("DCGM_FI_DEV_FB_FREE"),
		entry("dcgm_power_usage_watts", signatures.KindGPUThermal, "W", "GPU power").reads("DCGM_FI_DEV_POWER_USAGE"),
		entry("dcgm_gpu_temp_c", signatures.KindGPUThermal, "C", "GPU temperature").reads("DCGM_FI_DEV_GPU_TEMP"),
	),
	in(PrometheusQuery, []string{"dcgm_profiling"},
		entry("dcgm_sm_active", signatures.KindGPUCompute, "percent", "GPU streaming multiprocessors active").of(100).reads("DCGM_FI_PROF_SM_ACTIVE"),
		entry("dcgm_sm_occupancy", "", "percent", "GPU streaming multiprocessor occupancy").of(100).reads("DCGM_FI_PROF_SM_OCCUPANCY"),
		entry("dcgm_tensor_active", signatures.KindGPUCompute, "percent", "GPU tensor pipe active").of(100).reads("DCGM_FI_PROF_PIPE_TENSOR_ACTIVE"),
		entry("dcgm_dram_active", signatures.KindGPUCompute, "percent", "GPU memory interface active").of(100).reads("DCGM_FI_PROF_DRAM_ACTIVE"),
	),
	in(PrometheusQuery, []string{"otel_genai"},
		entry("otel_genai_ttft_p95_ms", signatures.KindTTFT, "ms", "Model server time to first token").reads("gen_ai_server_time_to_first_token_seconds_bucket"),
		entry("otel_genai_tpot_p95_ms", signatures.KindTPOT, "ms", "Model server time per output token").reads("gen_ai_server_time_per_output_token_seconds_bucket"),
		entry("otel_genai_duration_p95_ms", signatures.KindLatency, "ms", "Model server request time").reads("gen_ai_server_request_duration_seconds_bucket"),
		entry("otel_genai_token_usage_rate", signatures.KindThroughput, "tokens/s", "Tokens used").reads("gen_ai_client_token_usage_sum"),
	),

	in(PrometheusMetric, nil, pageCacheParts...),
	in(PrometheusMetric, nil,
		// Node exporter.
		entry("node_cpu_seconds_total", signatures.KindCPU, "seconds", "Host CPU time"),
		entry(`node_cpu_seconds_total{mode="idle"}`, signatures.KindCPU, "seconds", "Host CPU time idle").falling(),
		entry("node_load1", signatures.KindCPU, "", "Load average (1 min)"),
		entry("node_load5", signatures.KindCPU, "", "Load average (5 min)").detail(),
		entry("node_load15", signatures.KindCPU, "", "Load average (15 min)").detail(),
		entry("node_memory_MemAvailable_bytes", signatures.KindMemory, "bytes", "Host memory available").falling().within("node_memory_MemTotal_bytes"),
		// The page cache fills free memory and gives it back.
		entry("node_memory_MemFree_bytes", signatures.KindMemory, "bytes", "Host memory free").falling().within("node_memory_MemTotal_bytes").detail(),
		entry("node_memory_MemTotal_bytes", "", "bytes", "Host memory installed"),
		entry("node_disk_io_time_seconds_total", signatures.KindDiskBusy, "seconds", "Disk time in use"),
		entry("node_disk_io_time_weighted_seconds_total", signatures.KindDiskQueue, "seconds", "Disk time in use, weighted by the requests waiting"),
		entry("node_netstat_Tcp_RetransSegs", signatures.KindNetLoss, "segments", "TCP segments sent again"),
		entry("node_network_receive_drop_total", signatures.KindNetLoss, "packets", "Received packets the host dropped"),
		entry("node_network_transmit_drop_total", signatures.KindNetLoss, "packets", "Sent packets the host dropped"),
		// Containers and Kubernetes.
		entry("container_network_receive_packets_dropped_total", signatures.KindNetLoss, "packets", "Received packets the pod dropped"),
		entry("container_network_transmit_packets_dropped_total", signatures.KindNetLoss, "packets", "Sent packets the pod dropped"),
		entry("container_cpu_usage_seconds_total", signatures.KindCPU, "seconds", "Container CPU time"),
		entry("container_cpu_cfs_throttled_seconds_total", signatures.KindCPUThrottle, "seconds", "Container CPU time throttled"),
		entry("container_cpu_cfs_throttled_periods_total", signatures.KindCPUThrottle, "count", "Container CPU periods throttled"),
		entry("container_cpu_cfs_periods_total", "", "count", "Container CPU periods"),
		entry("container_spec_cpu_quota", "", "", "Container CPU quota"),
		entry("container_spec_memory_limit_bytes", "", "bytes", "Container memory limit"),
		entry("container_memory_working_set_bytes", signatures.KindMemory, "bytes", "Container working-set memory").within("container_spec_memory_limit_bytes"),
		// It counts the page cache in, which the working set leaves out.
		entry("container_memory_usage_bytes", signatures.KindMemory, "bytes", "Container memory with its page cache").within("container_spec_memory_limit_bytes").detail(),
		entry("container_memory_rss", signatures.KindMemory, "bytes", "Container resident memory").within("container_spec_memory_limit_bytes"),
		entry("container_oom_events_total", signatures.KindScaling, "count", "Out-of-memory kills"),
		entry("machine_cpu_cores", "", "cores", "Machine CPU cores"),
		entry("machine_memory_bytes", "", "bytes", "Machine memory installed"),
		entry("kube_pod_container_status_restarts_total", signatures.KindScaling, "count", "Container restarts"),
		entry("kube_deployment_spec_replicas", signatures.KindReplicasDesired, "replicas", "Replicas wanted"),
		// How many are not there yet says neither that some were lost nor that some were
		// started; those ready, held against those wanted, do.
		entry("kube_deployment_status_replicas_unavailable", "", "replicas", "Unavailable replicas"),
		entry("kube_deployment_status_replicas_ready", signatures.KindReplicasReady, "replicas", "Ready replicas"),
		// A condition holds one series for each status it may have.
		entry(`kube_node_status_condition{condition="Ready",status="true"}`, signatures.KindNodeCondition, "ratio", "Node ready").falling(),
		entry(`kube_node_status_condition{condition="Ready",status!="true"}`, signatures.KindNodeCondition, "ratio", "Node not ready").of(1),
		entry(`kube_node_status_condition{condition="Ready"}`, signatures.KindNodeCondition, "ratio", "Node ready").falling(),
		entry(`kube_node_status_condition{status="unknown"}`, signatures.KindNodeCondition, "ratio", "Node condition not known").of(1),
		entry(`kube_node_status_condition{status!="true"}`, "", "", "Node condition that does not hold"),
		entry("kube_node_status_condition", signatures.KindNodeCondition, "ratio", "Node condition").of(1),
		entry(`kube_pod_status_reason{reason="Evicted"}`, signatures.KindEviction, "ratio", "Pod evicted").of(1),
		entry("kube_deployment_status_replicas_available", signatures.KindReplicasReady, "replicas", "Available replicas"),
		entry("kube_horizontalpodautoscaler_status_desired_replicas", signatures.KindReplicasDesired, "replicas", "Replicas the autoscaler wants"),
		entry("kube_horizontalpodautoscaler_status_current_replicas", signatures.KindScaling, "replicas", "Replicas the autoscaler has"),
		entry("kube_horizontalpodautoscaler_spec_max_replicas", "", "replicas", "Most replicas the autoscaler allows"),
		entry("kube_horizontalpodautoscaler_spec_min_replicas", "", "replicas", "Fewest replicas the autoscaler allows"),
		// Processes and runtimes.
		entry("process_cpu_seconds_total", signatures.KindCPU, "seconds", "Process CPU time"),
		entry("process_resident_memory_bytes", signatures.KindMemory, "bytes", "Process resident memory"),
		entry("process_virtual_memory_bytes", "", "bytes", "Process address space"),
		entry("process_virtual_memory_max_bytes", "", "bytes", "Process address space limit"),
		entry("go_memstats_heap_alloc_bytes", signatures.KindMemory, "bytes", "Go heap in use"),
		entry("go_memstats_heap_inuse_bytes", signatures.KindMemory, "bytes", "Go heap spans in use"),
		entry("go_memstats_heap_idle_bytes", "", "bytes", "Go heap spans idle"),
		entry("go_memstats_heap_released_bytes", "", "bytes", "Go heap returned to the system"),
		entry("go_memstats_next_gc_bytes", "", "bytes", "Go heap size of the next collection"),
		entry("go_memstats_last_gc_time_seconds", "", "seconds", "Time of the last Go collection"),
		entry("go_gc_gogc_percent", "", "percent", "Go collection target"),
		entry("go_gc_gomemlimit_bytes", "", "bytes", "Go memory limit"),
		entry("go_gc_duration_seconds_sum", signatures.KindGC, "seconds", "Go garbage collection time"),
		entry("jvm_gc_collection_seconds_sum", signatures.KindGC, "seconds", "JVM garbage collection time"),
		entry("jvm_gc_collection_seconds_count", signatures.KindGC, "count", "JVM garbage collections"),
		entry("jvm_gc_pause_seconds_sum", signatures.KindGC, "seconds", "JVM garbage collection pauses"),
		entry("jvm_gc_pause_seconds_count", signatures.KindGC, "count", "JVM garbage collection pauses counted"),
		entry("jvm_gc_live_data_size_bytes", "", "bytes", "JVM long-lived heap after a collection"),
		entry("jvm_gc_max_data_size_bytes", "", "bytes", "JVM long-lived heap limit"),
		entry("jvm_gc_memory_allocated_bytes_total", "", "bytes", "JVM memory allocated"),
		entry("jvm_gc_memory_promoted_bytes_total", "", "bytes", "JVM memory promoted"),
		entry("jvm_memory_used_bytes", signatures.KindMemory, "bytes", "JVM memory in use").within("jvm_memory_max_bytes"),
		entry("jvm_memory_bytes_used", signatures.KindMemory, "bytes", "JVM memory in use").within("jvm_memory_bytes_max"),
		entry("jvm_memory_committed_bytes", "", "bytes", "JVM memory committed"),
		entry("jvm_memory_max_bytes", "", "bytes", "JVM memory limit"),
		entry("jvm_memory_bytes_max", "", "bytes", "JVM memory limit"),
		// Pools.
		entry("hikaricp_connections_active", signatures.KindPool, "connections", "Pooled connections in use").within("hikaricp_connections_max"),
		entry("hikaricp_connections_idle", signatures.KindPool, "connections", "Pooled connections idle").left(),
		entry("hikaricp_connections_pending", signatures.KindPool, "threads", "Threads waiting for a pooled connection"),
		entry("hikaricp_connections_max", "", "connections", "Pool size limit"),
		// Threads.
		entry("tomcat_threads_busy_threads", signatures.KindThreads, "threads", "Tomcat worker threads busy").within("tomcat_threads_config_max_threads"),
		entry("tomcat_threads_current_threads", "", "threads", "Tomcat worker threads"),
		entry("tomcat_threads_config_max_threads", "", "threads", "Tomcat worker thread limit"),
		entry("jvm_threads_live_threads", signatures.KindThreads, "threads", "JVM threads"),
		entry("jvm_threads_current", signatures.KindThreads, "threads", "JVM threads"),
		entry("jvm_threads_peak_threads", "", "threads", "Most JVM threads so far"),
		entry("jvm_threads_daemon_threads", "", "threads", "JVM daemon threads"),
		entry("executor_active_threads", signatures.KindThreads, "threads", "Executor threads busy").within("executor_pool_max_threads"),
		entry("executor_pool_max_threads", "", "threads", "Executor thread limit"),
		entry("executor_queued_tasks", signatures.KindThreadQueue, "tasks", "Tasks waiting for an executor thread"),
		// Databases, caches and messaging.
		entry("pg_stat_database_deadlocks", signatures.KindDBWait, "count", "PostgreSQL deadlocks"),
		entry("pg_replication_lag", signatures.KindDBReplicationLag, "seconds", "PostgreSQL replication lag"),
		entry("pg_replication_lag_seconds", signatures.KindDBReplicationLag, "seconds", "PostgreSQL replication lag"),
		entry("mysql_slave_status_seconds_behind_master", signatures.KindDBReplicationLag, "seconds", "MySQL replication lag"),
		entry("mysql_global_status_innodb_row_lock_waits", signatures.KindDBWait, "count", "MySQL row lock waits"),
		entry("mysql_global_status_innodb_row_lock_time", signatures.KindDBWait, "ms", "MySQL time waiting for row locks"),
		entry("mysql_global_status_innodb_buffer_pool_wait_free", signatures.KindMemory, "count", "MySQL waits for a free buffer page"),
		entry("redis_memory_used_bytes", signatures.KindMemory, "bytes", "Redis memory in use").within("redis_memory_max_bytes"),
		entry("redis_memory_max_bytes", "", "bytes", "Redis memory limit"),
		entry("kafka_consumergroup_lag", signatures.KindConsumerLag, "messages", "Kafka consumer group lag"),
		entry("oracle_db_cpu_pct", signatures.KindCPU, "percent", "Oracle CPU in use").of(100),
		entry("oracle_db_session_active", "", "sessions", "Oracle active sessions"),
		entry("oracle_db_wait_time_ms", signatures.KindDBWait, "ms", "Oracle wait time"),
		entry("oracle_db_lock_waits", signatures.KindDBWait, "count", "Oracle lock waits"),
		entry("oracle_db_parse_rate", "", "parses/s", "Oracle SQL parses"),
		entry("oracle_db_physical_reads", "", "reads/s", "Oracle physical reads"),
		entry("oracle_db_redo_mb_s", "", "MB/s", "Oracle redo generated"),
		// Circuit breakers, each state a series of its own.
		entry(`resilience4j_circuitbreaker_state{state="open"}`, signatures.KindBreakerOpen, "ratio", "Circuit breaker open").of(1),
		entry("envoy_cluster_circuit_breakers_default_cx_open", signatures.KindBreakerOpen, "ratio", "Envoy connection limit reached").of(1),
		entry("envoy_cluster_circuit_breakers_default_rq_open", signatures.KindBreakerOpen, "ratio", "Envoy request limit reached").of(1),
		// Requests.
		entry("http_requests_total", signatures.KindThroughput, "requests", "HTTP requests"),
		entry("http_server_requests_seconds_count", signatures.KindThroughput, "requests", "HTTP requests"),
		// LLM serving and GPUs.
		entry("vllm:kv_cache_usage_perc", signatures.KindKVCache, "ratio", "vLLM KV cache in use").of(1),
		entry("vllm:gpu_cache_usage_perc", signatures.KindKVCache, "ratio", "vLLM GPU KV cache in use").of(1),
		entry("vllm:cpu_cache_usage_perc", signatures.KindKVCache, "ratio", "vLLM CPU KV cache in use").of(1),
		entry("vllm:num_requests_running", "", "requests", "vLLM requests running"),
		entry("vllm:num_requests_waiting", signatures.KindInferenceQueue, "requests", "vLLM requests waiting"),
		entry("vllm:num_preemptions_total", signatures.KindPreemption, "count", "vLLM preemptions"),
		entry("vllm:generation_tokens_total", signatures.KindThroughput, "tokens", "vLLM tokens generated"),
		entry("vllm:prompt_tokens_total", signatures.KindThroughput, "tokens", "vLLM prompt tokens"),
		entry("gpu_cache_usage_perc", signatures.KindKVCache, "ratio", "KV cache in use").of(1),
		entry("num_requests_running", "", "requests", "Requests running"),
		entry("num_requests_waiting", signatures.KindInferenceQueue, "requests", "Requests waiting"),
		entry("generation_tokens_total", signatures.KindThroughput, "tokens", "Tokens generated"),
		entry("tgi_queue_size", signatures.KindInferenceQueue, "requests", "TGI requests queued"),
		entry("tgi_batch_current_size", "", "requests", "TGI batch size"),
		entry("tgi_request_generated_tokens_sum", signatures.KindThroughput, "tokens", "TGI tokens generated"),
		// One series for each kv_cache_block_type: a share in use, and counts of
		// blocks and of tokens in one. The label's values are NVIDIA's documented
		// ones, not confirmed against a live exporter.
		entry(`nv_trt_llm_kv_cache_block_metrics{kv_cache_block_type="fraction"}`, signatures.KindKVCache, "ratio", "TensorRT-LLM KV cache in use").of(1),
		entry(`nv_trt_llm_kv_cache_block_metrics{kv_cache_block_type="free"}`, signatures.KindKVCache, "blocks", "TensorRT-LLM KV cache blocks free").falling(),
		entry("nv_trt_llm_kv_cache_block_metrics", "", "", "TensorRT-LLM KV cache blocks"),
		entry("nv_inference_pending_request_count", signatures.KindInferenceQueue, "requests", "Triton requests pending"),
		entry("nv_inference_count", signatures.KindThroughput, "inferences", "Triton inferences"),
		entry("DCGM_FI_DEV_GPU_UTIL", signatures.KindGPUCompute, "percent", "GPU busy").of(100),
		entry("DCGM_FI_DEV_MEM_COPY_UTIL", signatures.KindGPUCompute, "percent", "GPU memory bandwidth in use").of(100),
		entry("DCGM_FI_DEV_FB_USED", "", "MiB", "GPU memory used"),
		entry("DCGM_FI_DEV_FB_FREE", "", "MiB", "GPU memory free"),
		entry("DCGM_FI_DEV_POWER_USAGE", signatures.KindGPUThermal, "W", "GPU power"),
		entry("DCGM_FI_DEV_GPU_TEMP", signatures.KindGPUThermal, "C", "GPU temperature"),
		entry("DCGM_FI_PROF_SM_ACTIVE", signatures.KindGPUCompute, "ratio", "GPU streaming multiprocessors active").of(1),
		entry("DCGM_FI_PROF_SM_OCCUPANCY", "", "ratio", "GPU streaming multiprocessor occupancy").of(1),
		entry("DCGM_FI_PROF_PIPE_TENSOR_ACTIVE", signatures.KindGPUCompute, "ratio", "GPU tensor pipe active").of(1),
		entry("DCGM_FI_PROF_DRAM_ACTIVE", signatures.KindGPUCompute, "ratio", "GPU memory interface active").of(1),
		entry("gen_ai_client_token_usage_sum", signatures.KindThroughput, "tokens", "Tokens used"),
	),

	in(DynatraceSelector, nil,
		entry("builtin:host.cpu.usage", signatures.KindCPU, "percent", "Host CPU in use").of(100),
		entry("builtin:host.cpu.idle", signatures.KindCPU, "percent", "Host CPU idle").falling(),
		entry("builtin:host.cpu.load", signatures.KindCPU, "", "Load average (1 min)"),
		entry("builtin:host.cpu.load5m", signatures.KindCPU, "", "Load average (5 min)").detail(),
		entry("builtin:host.cpu.load15m", signatures.KindCPU, "", "Load average (15 min)").detail(),
		entry("builtin:host.mem.usage", signatures.KindMemory, "percent", "Host memory in use").of(100),
		entry("builtin:host.mem.used", signatures.KindMemory, "bytes", "Host memory in use"),
		entry("builtin:host.mem.avail.bytes", signatures.KindMemory, "bytes", "Host memory available").falling(),
		entry("builtin:host.mem.avail.pct", signatures.KindMemory, "percent", "Host memory available").falling(),
		entry("builtin:host.mem.total", "", "bytes", "Host memory installed"),
		entry("builtin:host.disk.utilTime", signatures.KindDiskBusy, "percent", "Disk time in use").of(100),
		entry("builtin:host.disk.queueLength", signatures.KindDiskQueue, "count", "Disk requests waiting"),
		entry("builtin:host.net.nic.packets.dropped", signatures.KindNetLoss, "count", "Packets the host dropped"),
		entry("builtin:tech.generic.cpu.usage", signatures.KindCPU, "percent", "Process CPU in use").of(100),
		entry("builtin:tech.generic.mem.usage", signatures.KindMemory, "percent", "Process memory in use").of(100),
		entry("builtin:tech.generic.mem.workingSetSize", signatures.KindMemory, "bytes", "Process working-set memory"),
		entry("builtin:tech.jvm.memory.gc.suspensionTime", signatures.KindGC, "percent", "JVM time suspended by garbage collection").of(100),
		entry("builtin:tech.jvm.memory.gc.collectionTime", signatures.KindGC, "ms", "JVM garbage collection time"),
		entry("builtin:tech.jvm.memory.pool.used", signatures.KindMemory, "bytes", "JVM memory in use").within("builtin:tech.jvm.memory.pool.max"),
		entry("builtin:tech.jvm.memory.pool.committed", "", "bytes", "JVM memory committed"),
		entry("builtin:tech.jvm.memory.pool.max", "", "bytes", "JVM memory limit"),
		entry("builtin:containers.cpu.usagePercent", signatures.KindCPU, "percent", "Container CPU in use"),
		entry("builtin:containers.cpu.throttledTime", signatures.KindCPUThrottle, "ns", "Container CPU time throttled"),
		entry("builtin:containers.memory.usagePercent", signatures.KindMemory, "percent", "Container memory in use").of(100),
		entry("builtin:containers.memory.outOfMemoryKills", signatures.KindScaling, "count", "Out-of-memory kills"),
		entry("builtin:kubernetes.container.restarts", signatures.KindScaling, "count", "Container restarts"),
		entry("builtin:kubernetes.container.oom_kills", signatures.KindScaling, "count", "Out-of-memory kills"),
		entry("builtin:service.cpu.time", signatures.KindCPU, "", "Service CPU time"),
		entry("builtin:service.response.time", signatures.KindLatency, "us", "Service response time"),
		entry("builtin:service.response.server", signatures.KindLatency, "us", "Service response time, server side"),
		entry("builtin:service.errors.total.rate", signatures.KindErrors, "percent", "Service failure rate").of(100),
		entry("builtin:service.errors.total.count", signatures.KindErrors, "count", "Service failures"),
		entry("builtin:service.errors.server.rate", signatures.KindErrors, "percent", "Service failure rate, server side").of(100),
		entry("builtin:service.requestCount.total", signatures.KindThroughput, "count", "Service requests"),
		entry("builtin:service.requestCount.server", signatures.KindThroughput, "count", "Service requests, server side"),
	),

	in(Canonical, []string{"gpu-inference"},
		entry("llm.gpu.kv_cache_usage_pct", signatures.KindKVCache, "percent", "KV cache in use").of(100),
		entry("llm.gpu.compute_utilization_pct", signatures.KindGPUCompute, "percent", "GPU busy").of(100),
		entry("llm.gpu.memory_bandwidth_pct", signatures.KindGPUCompute, "percent", "GPU memory bandwidth in use").of(100),
		entry("llm.gpu.requests_waiting", signatures.KindInferenceQueue, "requests", "Inference requests waiting"),
		entry("llm.gpu.preemptions_per_sec", signatures.KindPreemption, "preemptions/s", "Inference preemptions"),
		entry("llm.gpu.queue_time_ms", signatures.KindInferenceQueue, "ms", "Inference queue time"),
		entry("llm.gpu.prefill_time_ms", signatures.KindInferencePhaseTime, "ms", "Prefill time"),
		entry("llm.gpu.decode_time_ms", signatures.KindInferencePhaseTime, "ms", "Decode time"),
	),
	in(Canonical, []string{"oracle-database"},
		entry("oracle.db.cpu_pct", signatures.KindCPU, "percent", "Oracle CPU in use").of(100),
		entry("oracle.db.session_active", "", "sessions", "Oracle active sessions"),
		entry("oracle.db.wait_time_ms", signatures.KindDBWait, "ms", "Oracle wait time"),
		entry("oracle.db.lock_waits", signatures.KindDBWait, "count", "Oracle lock waits"),
		entry("oracle.db.parse_rate", "", "parses/s", "Oracle SQL parses"),
		entry("oracle.db.physical_reads", "", "reads/s", "Oracle physical reads"),
		entry("oracle.db.redo_mb_s", "", "MB/s", "Oracle redo generated"),
	),

	in(Canonical, []string{"elasticsearch"}, clusterHealth("elasticsearch", "Elasticsearch")...),
	in(Canonical, []string{"opensearch"}, clusterHealth("opensearch", "OpenSearch")...),
	in(Canonical, []string{"elasticsearch", "opensearch"},
		entry("kibana.status", "", "ratio", "Kibana status"),
		entry("logstash.heap_percent", signatures.KindMemory, "percent", "Logstash heap in use").of(100),
		entry("logstash.heap_bytes", signatures.KindMemory, "bytes", "Logstash heap in use").detail(),
		entry("logstash.threads", signatures.KindThreads, "threads", "Logstash JVM threads"),
		entry("logstash.cpu_percent", signatures.KindCPU, "percent", "Logstash process CPU in use").of(100),
		entry("logstash.events_in", signatures.KindThroughput, "count", "Logstash events received"),
		entry("logstash.events_out", signatures.KindThroughput, "count", "Logstash events sent"),
		entry("logstash.pipeline.events_in", signatures.KindThroughput, "count", "Logstash pipeline events received"),
		entry("logstash.pipeline.events_out", signatures.KindThroughput, "count", "Logstash pipeline events sent"),
		// A total since Logstash started, of all events' time together.
		entry("logstash.pipeline.event_duration_ms", "", "ms", "Logstash pipeline time spent on events"),
		entry("logstash.pipeline.queue_events", signatures.KindQueueDepth, "count", "Logstash pipeline events queued"),
		entry("logstash.pipeline.queue_bytes", signatures.KindQueueDepth, "bytes", "Logstash pipeline queue size").detail(),
	),

	in(Collector, []string{"linux-hosts"},
		entry("linux-hosts/load_avg_1m", signatures.KindCPU, "cores", "Load average (1 min)"),
		entry("linux-hosts/mem_available_mb", signatures.KindMemory, "bytes", "Host memory available").falling().within("linux-hosts/mem_total_mb"),
		entry("linux-hosts/mem_total_mb", "", "bytes", "Host memory installed"),
	),
	// The go-runtime pack measures the collector agent, never a target.
	in(Collector, []string{"go-runtime"},
		entry("go-runtime/go_sys_mb", "", "bytes", "Collector agent memory"),
		entry("go-runtime/goroutines", "", "count", "Collector agent goroutines"),
		entry("go-runtime/heap_alloc_mb", "", "bytes", "Collector agent heap"),
		entry("go-runtime/num_cpu", "", "cores", "Collector agent CPU cores"),
	),
	in(Collector, []string{"ssh-linux"},
		entry("ssh-linux/system.load.1m", signatures.KindCPU, "ratio", "Load average (1 min)"),
		entry("ssh-linux/system.load.5m", signatures.KindCPU, "ratio", "Load average (5 min)").detail(),
		entry("ssh-linux/system.load.15m", signatures.KindCPU, "ratio", "Load average (15 min)").detail(),
		entry("ssh-linux/system.memory.available", signatures.KindMemory, "bytes", "Host memory available").falling().within("ssh-linux/system.memory.total"),
		entry("ssh-linux/system.memory.total", "", "bytes", "Host memory installed"),
		entry("ssh-linux/system.uptime", "", "ms", "Host uptime"),
	),
	in(Collector, []string{"jmx"},
		entry("jmx/jvm.threads", signatures.KindThreads, "count", "JVM threads"),
		entry("jmx/jvm.uptime", "", "ms", "JVM uptime"),
		entry("jmx/jvm.heap.used", signatures.KindMemory, "bytes", "JVM heap in use"),
	),
	in(Collector, []string{"jdbc"},
		entry("jdbc/jdbc.connection_health.duration", signatures.KindLatency, "ms", "Database health query time"),
	),

	// The collector accepts OpenTelemetry gauges and cumulative monotonic sums,
	// in the units it can normalize: a time arrives in milliseconds.
	in(OTelMetric, nil, memoryStates("system.memory.usage", "bytes")...),
	in(OTelMetric, nil, memoryStates("system.memory.utilization", "ratio")...),
	in(OTelMetric, nil, processorStates("system.cpu.utilization", "Host CPU")...),
	in(OTelMetric, nil, processorStates("process.cpu.utilization", "Process CPU")...),
	in(OTelMetric, nil,
		entry("system.cpu.utilization", signatures.KindCPU, "ratio", "Host CPU in use").of(1),
		entry("system.cpu.time", signatures.KindCPU, "ms", "Host CPU time"),
		entry(`system.cpu.time{state="idle"}`, signatures.KindCPU, "ms", "Host CPU time idle").falling(),
		entry(`system.cpu.time{cpu.mode="idle"}`, signatures.KindCPU, "ms", "Host CPU time idle").falling(),
		entry(`system.cpu.time{system.cpu.state="idle"}`, signatures.KindCPU, "ms", "Host CPU time idle").falling(),
		entry("system.memory.usage", signatures.KindMemory, "bytes", "Host memory in use").within("system.memory.limit"),
		entry("system.memory.utilization", signatures.KindMemory, "ratio", "Host memory in use").of(1),
		entry("system.memory.limit", "", "bytes", "Host memory installed"),
		entry("system.disk.io_time", signatures.KindDiskBusy, "ms", "Disk time in use"),
		entry("system.network.dropped", signatures.KindNetLoss, "count", "Packets the host dropped"),
		entry("system.network.packet.dropped", signatures.KindNetLoss, "count", "Packets the host dropped"),
		entry("process.cpu.time", signatures.KindCPU, "ms", "Process CPU time"),
		entry("process.cpu.utilization", signatures.KindCPU, "ratio", "Process CPU in use").of(1),
		entry("process.memory.usage", signatures.KindMemory, "bytes", "Process resident memory"),
		entry("process.memory.virtual", "", "bytes", "Process address space"),
		entry("jvm.cpu.time", signatures.KindCPU, "ms", "JVM CPU time"),
		entry("jvm.cpu.recent_utilization", signatures.KindCPU, "ratio", "JVM CPU in use").of(1),
		entry("jvm.system.cpu.utilization", signatures.KindCPU, "ratio", "Host CPU in use, seen by the JVM").of(1),
		entry("jvm.system.cpu.load_1m", signatures.KindCPU, "", "Load average (1 min), seen by the JVM"),
		entry("jvm.cpu.count", "", "", "CPUs the JVM may use"),
		entry("jvm.memory.used", signatures.KindMemory, "bytes", "JVM memory in use").within("jvm.memory.limit"),
		entry("jvm.memory.committed", "", "bytes", "JVM memory committed"),
		entry("jvm.memory.limit", "", "bytes", "JVM memory limit"),
		entry("jvm.memory.used_after_last_gc", "", "bytes", "JVM memory in use after a collection"),
		entry("jvm.thread.count", signatures.KindThreads, "count", "JVM threads"),
		entry("container.cpu.time", signatures.KindCPU, "ms", "Container CPU time"),
		// Memory usage counts the page cache in, which the working set leaves out.
		entry("container.memory.usage", signatures.KindMemory, "bytes", "Container memory with its page cache").within("k8s.container.memory_limit").detail(),
		entry("container.memory.working_set", signatures.KindMemory, "bytes", "Container working-set memory").within("k8s.container.memory_limit"),
		entry("container.memory.rss", signatures.KindMemory, "bytes", "Container resident memory").within("k8s.container.memory_limit"),
		entry("container.memory.available", signatures.KindMemory, "bytes", "Container memory available").falling(),
		entry("k8s.pod.cpu.time", signatures.KindCPU, "ms", "Pod CPU time"),
		entry("k8s.pod.memory.usage", signatures.KindMemory, "bytes", "Pod memory with its page cache").detail(),
		entry("k8s.pod.memory.working_set", signatures.KindMemory, "bytes", "Pod working-set memory"),
		entry("k8s.pod.memory.rss", signatures.KindMemory, "bytes", "Pod resident memory"),
		entry("k8s.pod.memory.available", signatures.KindMemory, "bytes", "Pod memory available").falling(),
		entry("k8s.node.cpu.time", signatures.KindCPU, "ms", "Node CPU time"),
		entry("k8s.node.memory.usage", signatures.KindMemory, "bytes", "Node memory with its page cache").detail(),
		entry("k8s.node.memory.working_set", signatures.KindMemory, "bytes", "Node working-set memory"),
		entry("k8s.node.memory.rss", signatures.KindMemory, "bytes", "Node resident memory"),
		entry("k8s.node.memory.available", signatures.KindMemory, "bytes", "Node memory available").falling(),
		entry("k8s.container.cpu_limit", "", "", "Container CPU limit"),
		entry("k8s.container.memory_limit", "", "bytes", "Container memory limit"),
		entry("k8s.container.memory_request", "", "bytes", "Container memory requested"),
		entry("k8s.deployment.desired", signatures.KindReplicasDesired, "count", "Replicas wanted"),
		entry("k8s.deployment.available", signatures.KindReplicasReady, "count", "Available replicas"),
		entry("k8s.hpa.desired_replicas", signatures.KindReplicasDesired, "count", "Replicas the autoscaler wants"),
		entry("k8s.container.restarts", signatures.KindScaling, "count", "Container restarts"),
	),

	in(CloudWatch, nil,
		entry("CPUUtilization", signatures.KindCPU, "percent", "CPU in use").of(100),
		// Credits are there to be spent: nothing is slower until none is left, and
		// how many there were at most is not known.
		entry("CPUCreditBalance", signatures.KindCPU, "count", "CPU credits left").falling().detail(),
		entry("MemoryUtilization", signatures.KindMemory, "percent", "Memory in use").of(100),
		entry("FreeableMemory", signatures.KindMemory, "bytes", "Memory available").falling(),
		entry("DatabaseConnections", "", "count", "Database connections"),
		entry("Deadlocks", signatures.KindDBWait, "count/s", "Database deadlocks"),
		entry("DiskQueueDepth", signatures.KindDiskQueue, "count", "Disk requests waiting"),
		entry("ReplicaLag", signatures.KindDBReplicationLag, "ms", "Read replica lag"),
		entry("AuroraReplicaLag", signatures.KindDBReplicationLag, "ms", "Aurora replica lag"),
		entry("SelectLatency", signatures.KindDBQueryTime, "ms", "Aurora query time"),
		entry("DMLLatency", signatures.KindDBQueryTime, "ms", "Aurora write statement time"),
		entry("CacheHitRate", signatures.KindCacheHit, "percent", "Cache lookups answered").falling(),
		entry("ReadLatency", signatures.KindLatency, "ms", "Disk read time"),
		entry("WriteLatency", signatures.KindLatency, "ms", "Disk write time"),
		entry("ApproximateAgeOfOldestMessage", signatures.KindResidenceTime, "ms", "Age of the oldest message"),
		entry("ApproximateNumberOfMessagesVisible", signatures.KindQueueDepth, "count", "Messages waiting"),
		entry("NumberOfMessagesSent", signatures.KindArrivalRate, "count", "Messages sent"),
		entry("ThrottledRequests", signatures.KindRateLimit, "count", "Requests throttled"),
		entry("Throttles", signatures.KindRateLimit, "count", "Invocations throttled"),
		entry("RequestCount", signatures.KindThroughput, "count", "Requests"),
		entry("TargetResponseTime", signatures.KindLatency, "ms", "Target response time"),
		entry("HTTPCode_Target_5XX_Count", signatures.KindErrors, "count", "Target 5xx responses"),
		entry("HTTPCode_ELB_5XX_Count", signatures.KindErrors, "count", "Load balancer 5xx responses"),
	),
	in(AzureMonitor, nil,
		entry("Percentage CPU", signatures.KindCPU, "percent", "CPU in use").of(100),
		entry("CpuPercentage", signatures.KindCPU, "percent", "CPU in use").of(100),
		entry("cpu_percent", signatures.KindCPU, "percent", "CPU in use").of(100),
		entry("CPU Credits Remaining", signatures.KindCPU, "count", "CPU credits left").falling().detail(),
		entry("Available Memory Bytes", signatures.KindMemory, "bytes", "Memory available").falling(),
		entry("MemoryPercentage", signatures.KindMemory, "percent", "Memory in use").of(100),
		entry("memory_percent", signatures.KindMemory, "percent", "Memory in use").of(100),
		entry("deadlock", signatures.KindDBWait, "count", "Database deadlocks"),
		entry("physical_replication_delay_in_seconds", signatures.KindDBReplicationLag, "ms", "Read replica lag"),
		entry("ActiveMessages", signatures.KindQueueDepth, "count", "Messages waiting"),
		entry("DeadletteredMessages", signatures.KindDeadLetters, "count", "Dead letters"),
		entry("IncomingMessages", signatures.KindArrivalRate, "count", "Messages sent"),
		entry("ThrottledRequests", signatures.KindRateLimit, "count", "Requests throttled"),
		entry("HttpResponseTime", signatures.KindLatency, "ms", "Response time"),
		entry("Http5xx", signatures.KindErrors, "count", "5xx responses"),
		entry("ServerErrors", signatures.KindErrors, "count", "Server errors"),
		// Azure OpenAI, under the names the collector's own query template
		// gives them and the provider's.
		entry("azure_openai_requests_total", signatures.KindThroughput, "count", "Azure OpenAI requests"),
		entry("azure_openai_requests_429_throttled", signatures.KindRateLimit, "count", "Azure OpenAI requests throttled"),
		entry("azure_openai_prompt_tokens", signatures.KindThroughput, "count", "Azure OpenAI prompt tokens"),
		entry("azure_openai_generated_tokens", signatures.KindThroughput, "count", "Azure OpenAI tokens generated"),
		entry("azure_openai_time_to_response_ms", signatures.KindLatency, "ms", "Azure OpenAI response time"),
		entry("azure_openai_provisioned_managed_utilization_v2", signatures.KindRateLimit, "percent", "Azure OpenAI provisioned throughput in use").of(100),
		entry("ProcessedPromptTokens", signatures.KindThroughput, "count", "Azure OpenAI prompt tokens"),
		entry("GeneratedTokens", signatures.KindThroughput, "count", "Azure OpenAI tokens generated"),
		entry("AzureOpenAITimeToResponse", signatures.KindLatency, "ms", "Azure OpenAI response time"),
		entry("ProvisionedManagedUtilizationV2", signatures.KindRateLimit, "percent", "Azure OpenAI provisioned throughput in use").of(100),
	),
)
