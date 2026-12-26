package signatures

import "testing"

func TestClassifyCorrections(t *testing.T) {
	for name, want := range map[string]string{
		"container_cpu_cfs_throttled_seconds_total": KindCPUThrottle,
		"builtin:containers.cpu.throttledTime":      KindCPUThrottle,
		"DiskQueueDepth":                            KindDiskQueue,
		"node_disk_io_time_seconds_total":           KindDiskBusy,
		"node_disk_io_time_weighted_seconds_total":  KindDiskQueue,
		"disk_utilization_percent":                  "",
		"node_netstat_Tcp_RetransSegs":              KindNetLoss,
		"node_network_receive_drop_total":           KindNetLoss,
		"dropped_messages_total":                    "",
		"tomcat_threads_busy_threads":               KindThreads,
		"jvm.thread.count":                          KindThreads,
		"executor_queued_tasks":                     KindThreadQueue,
		"hikaricp_threads_pending_pool":             KindPool,
		"rabbitmq_messages_queued":                  KindQueueDepth,
		"gpu_cpu_throttled":                         "",
		"cpu_thermal_throttle_count":                "",
		"node_cpu_core_throttles_total":             "",
		"throttledTime":                             "",
		"ThrottledRequests":                         KindRateLimit,
		"jvm_memory_pool_bytes":                     KindMemory,
		"innodb_buffer_pool_bytes":                  KindMemory,
		"pg_replication_lag":                        KindDBReplicationLag,
		"mysql_slave_status_seconds_behind_master":  KindDBReplicationLag,
		"kafka_partition_replica_lag":               "",
		"redis_cache_hit_ratio":                     KindCacheHit,
		"CacheHitRate":                              KindCacheHit,
		"vllm_prefix_cache_hit_rate":                "",
		"cache_hits_total":                          "",
		"mysql_statement_time_ms":                   KindDBQueryTime,
		"payments_circuit_breaker_open":             KindBreakerOpen,
		"resilience4j_circuitbreaker_state":         "",
		"mysql_replica_lag_seconds":                 KindDBReplicationLag,
		"hpa_desired_replicas":                      KindReplicasDesired,
		"kube_deployment_status_replicas_available": KindReplicasReady,
		"deployment_replicas_unavailable":           KindScaling,
		"kube_node_status_condition":                KindNodeCondition,
		"pod_evicted_percent":                       KindEviction,
		"redis_evicted_keys_total":                  "",
		"deployment_rollout_percent":                KindDeployEvent,
		"node_pressure_cpu_waiting_seconds_total":   KindCPU,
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
		"redis_cache_hit_ratio":          LowerIsWorse,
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
