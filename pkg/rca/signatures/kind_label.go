package signatures

import "strings"

// kindLabels name the kinds whose own name does not read as words, as inside a
// sentence and in the singular.
var kindLabels = map[string]string{
	KindLatency: "response time", KindErrors: "the error rate", KindCPU: "CPU", KindGC: "garbage collection", KindPool: "pool use",
	KindRebalance: "consumer group rebalancing", KindDeadLetters: "the dead-letter count", KindRetries: "the retry count", KindScaling: "pod scaling",
	KindDBWait: "database wait", KindDNS: "DNS time", KindConnect: "connection time", KindTLS: "TLS handshake time", KindKVCache: "KV cache use",
	KindGPUCompute: "GPU use", KindRateLimit: "rate limiting", KindTTFT: "time to first token", KindTPOT: "time per output token",
	KindCPUThrottle: "CPU throttling", KindDiskBusy: "disk busy time", KindNetLoss: "packet loss", KindThreads: "thread use", KindThreadQueue: "the thread pool's queue",
	KindCacheHit: "the cache hit rate", KindDBQueryTime: "database query time", KindDBReplicationLag: "database replication lag", KindBreakerOpen: "the circuit breakers' state",
	KindEviction: "pod eviction", KindReplicasDesired: "the desired replica count", KindReplicasReady: "the ready replica count", KindDeployEvent: "deployment activity",
	KindInferencePhaseTime: "prefill and decode time", KindGPUThermal: "GPU heat throttling", KindAppCrash: "the app crash count",
	KindDeviceCPU: "app CPU on the device", KindDeviceMemory: "app memory on the device", KindDeviceTemperature: "device temperature", KindDeviceJank: "the late frame rate",
	KindDeviceHarness: "device hub time", KindDownstreamLatency: "dependency response time", KindDownstreamErrors: "the dependency error rate", KindPayloadSize: "response size",
	KindProviderEvent: "provider event activity", KindGeneratorPressure: "load generator pressure", KindValidityAnomaly: "doubt about the run's own load",
}

// KindLabel names a kind for a reader, inside a sentence.
func KindLabel(kind string) string {
	if label := kindLabels[kind]; label != "" {
		return label
	}
	return strings.ReplaceAll(kind, "_", " ")
}

// KindLabels are the labels of several.
func KindLabels(kinds []string) []string {
	out := make([]string, len(kinds))
	for i, kind := range kinds {
		out[i] = KindLabel(kind)
	}
	return out
}
