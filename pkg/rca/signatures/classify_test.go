package signatures

import "testing"

func TestClassifyCorrections(t *testing.T) {
	for name, want := range map[string]string{
		"container_cpu_cfs_throttled_seconds_total": KindCPU,
		"builtin:containers.cpu.throttledTime":      KindCPU,
		"throttledTime":                             "",
		"ThrottledRequests":                         KindRateLimit,
		"jvm_memory_pool_bytes":                     KindMemory,
		"innodb_buffer_pool_bytes":                  KindMemory,
		"pg_replication_lag":                        "",
		"mysql_replica_lag_seconds":                 "",
		"schedule_lag":                              "",
		"consumerLag":                               KindConsumerLag,
		"lock_waits":                                KindDBWait,
		"oracle.db.lock_waits":                      KindDBWait,
		"DLQMessages":                               KindDeadLetters,
		"consumer_rebalances":                       KindRebalance,
		"dcgm.mem_copy_utilization_pct":             KindGPUCompute,
		"llm.gpu.compute_utilization_pct":           KindGPUCompute,
		"llm.gpu.requests_waiting":                  KindInferenceQueue,
		"DCGM_FI_DEV_FB_USED":                       "",
		"gpu_memory_used_bytes":                     "",
		"node_memory_MemAvailable_bytes":            KindMemory,
		"http_requests_throttled_per_second":        KindRateLimit,
		"ThrottledRequests/Second":                  KindRateLimit,
		"gpu_inference_429_total":                   KindRateLimit,
		"gpu_oom_kills":                             KindScaling,
	} {
		if got := Classify(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestPolarity(t *testing.T) {
	for name, want := range map[string]string{
		"node_memory_MemAvailable_bytes": LowerIsWorse,
		"jvm_memory_free_bytes":          LowerIsWorse,
		"node_cpu_idle_percent":          LowerIsWorse,
		"db_connection_pool_idle":        LowerIsWorse,
		"ratelimit_remaining_requests":   LowerIsWorse,
		"host_memory_percent":            HigherIsWorse,
		"Innodb_buffer_pool_wait_free":   HigherIsWorse,
		"FreeableMemory":                 LowerIsWorse,
		"deployment_replicas_available":  HigherIsWorse,
	} {
		if got := Describe(name).Polarity; got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
