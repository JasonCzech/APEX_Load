package signatures

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

// Queue kinds Little's law reads at a broker hop.
const (
	KindQueueDepth    = "queue_depth"
	KindArrivalRate   = "arrival_rate"
	KindResidenceTime = "residence_time"
)

// classifiers are tried in order, the most specific first, so a JVM GC
// metric is gc rather than memory and a consumer-lag metric is not a queue
// depth. Each matches whole name tokens or a phrase of joined tokens.
var classifiers = []struct {
	kind    string
	tokens  []string
	phrases []string
}{
	{KindDeadLetters, []string{"dlq", "deadletter", "deadletters"}, []string{"dead_letter"}},
	{KindRebalance, []string{"rebalance", "rebalances", "rebalancing"}, nil},
	{KindConsumerLag, nil, []string{"consumer_lag", "records_lag", "offset_lag"}},
	{KindRetries, []string{"retry", "retries", "retried", "redelivered", "redeliveries"}, nil},
	{KindPreemption, []string{"preemption", "preemptions"}, []string{"num_preemptions"}},
	{KindKVCache, nil, []string{"kv_cache", "gpu_cache_usage", "cpu_cache_usage", "cache_config", "block_table"}},
	{KindGPUCompute, []string{"hbm"}, []string{"dcgm_fi_dev_gpu_util", "dcgm_fi_dev_mem_copy_util", "mem_copy_util", "sm_active", "tensor_active", "dram_active", "gpu_utilization", "gpu_util"}},
	{KindInferenceQueue, nil, []string{"num_requests_waiting", "request_queue_time", "inference_queue"}},
	{KindRateLimit, []string{"ratelimit", "throttled", "429"}, []string{"rate_limit", "ptu_utilization", "provisioned_managed_utilization"}},
	{KindGC, []string{"gc", "garbage"}, []string{"suspension_time", "collection_time"}},
	{KindDeployEvent, []string{"rollout", "rollouts"}, []string{"deployment_event", "deploy_event"}},
	{KindNodeCondition, nil, []string{"node_condition", "node_status_condition", "node_not_ready"}},
	{KindScaling, []string{"replica", "replicas", "restart", "restarts", "oom", "coldstart", "scaling"}, []string{"cold_start", "oom_kill"}},
	// After scaling, so a pod's restarts and OOM kills stay scaling.
	{KindAppCrash, []string{"crash", "crashes", "crashed", "anr", "anrs"}, []string{"app_crash", "app_crashes", "app_not_responding", "not_responding"}},
	{KindNetLoss, []string{"retrans", "retransmit", "retransmits", "retransmitted", "retransmission", "retransmissions"},
		[]string{"packet_loss", "packet_drop", "packets_drop", "packet_dropped", "packets_dropped", "dropped_packet", "dropped_packets", "network_drop", "network_receive_drop", "network_transmit_drop", "network_dropped", "net_drop"}},
	// Before queue depths and pools: a disk's queue and a thread pool's are
	// neither a broker's nor a connection pool's.
	{KindDiskQueue, nil, []string{"disk_queue", "disk_io_queue", "io_time_weighted"}},
	{KindDiskBusy, nil, []string{"disk_busy", "disk_io_time", "disk_io_util", "disk_util_time"}},
	{KindThreadQueue, nil, []string{"thread_queue", "thread_pool_queue", "threadpool_queue", "executor_queued", "queued_task", "queued_tasks"}},
	{KindThreads, nil, []string{"threads_busy", "busy_threads", "thread_busy", "jvm_threads", "jvm_thread", "thread_count", "threads_live", "live_threads"}},
	{KindResidenceTime, []string{"residence", "sojourn"}, []string{"time_in_queue", "message_age", "queue_time"}},
	{KindArrivalRate, []string{"enqueue", "enqueued", "arrival", "arrivals", "incoming"}, []string{"publish_rate", "produce_rate"}},
	{KindQueueDepth, []string{"depth", "backlog", "queued"}, []string{"queue_size", "messages_ready", "queue_length"}},
	{KindPool, []string{"pool"}, []string{"active_connections", "connections_active", "pending_acquire"}},
	{KindDBWait, []string{"deadlock", "deadlocks"}, []string{"lock_wait", "db_wait", "row_lock", "buffer_wait", "query_wait"}},
	{KindDBQueryTime, nil, []string{"statement_time", "statement_duration", "query_time", "query_duration"}},
	{KindBreakerOpen, nil, []string{"breaker_open", "breakers_open", "circuit_open"}},
	{KindCPU, []string{"cpu", "processor"}, nil},
	{KindMemory, []string{"memory", "mem", "heap", "rss"}, nil},
}

// classifyInference disambiguates LLM serving, GPU and rate-limit metric
// families before the general classifier table, preventing tokens such as
// "mem" in DCGM_FI_DEV_MEM_COPY_UTIL, "cpu" in vllm:cpu_cache_usage_perc or
// "queue_time" in request_queue_time from falling into host memory, host CPU
// or broker residence-time kinds.
func classifyInference(n tokenized) string {
	set := n.set
	switch {
	case set["preemption"] || set["preemptions"] || n.has("_num_preemptions_"):
		return KindPreemption
	case n.has("_kv_cache_") || n.has("_gpu_cache_usage_") ||
		n.has("_cpu_cache_usage_") || n.has("_cache_config_") ||
		n.has("_block_table_"):
		return KindKVCache
	case n.has("_dcgm_fi_dev_gpu_util_") || n.has("_dcgm_fi_dev_mem_copy_util_") ||
		n.has("_mem_copy_util_") || n.has("_sm_active_") ||
		n.has("_tensor_active_") || n.has("_dram_active_") ||
		n.has("_gpu_utilization_") || n.has("_gpu_util_") || set["hbm"]:
		return KindGPUCompute
	case n.has("_num_requests_waiting_") || n.has("_request_queue_time_") ||
		n.has("_inference_queue_") || n.has("_pending_request_count_"):
		return KindInferenceQueue
	case set["ratelimit"] || n.throttledCalls() || set["429"] || n.has("_rate_limit_") ||
		n.has("_ptu_utilization_") || n.has("_provisioned_managed_utilization_"):
		return KindRateLimit
	case set["ttft"] || n.has("_time_to_first_token_"):
		return KindTTFT
	case set["tpot"] || n.has("_time_per_output_token_") || n.has("_inter_token_latency_") || n.has("_time_per_token_"):
		return KindTPOT
	}
	inferenceFamily := set["vllm"] || set["tgi"] || set["nim"] || set["triton"] || set["trt"] ||
		n.has("_nv_trt_llm_") || n.has("_nv_inference_") || n.has("_gen_ai_")
	if inferenceFamily {
		if n.has("_queue_size_") || n.has("_time_in_queue_") ||
			n.has("_queue_time_") || n.has("_queue_duration_") || set["waiting"] {
			return KindInferenceQueue
		}
		if n.has("_cache_usage_") || n.has("_kv_blocks_") {
			return KindKVCache
		}
	}
	return ""
}

// tokenized is a metric name split into words: as written, at camelCase
// boundaries, and with plurals made singular, so "consumerLag" and
// "lock_waits" read like "consumer_lag" and "lock_wait".
type tokenized struct {
	set    map[string]bool
	joined []string
}

func tokenize(name string) tokenized {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	// "Requests/Second" reads like "requests_per_second".
	name = perSecondSpellings.Replace(name)
	camel := split(splitCamel(name))
	singular := make([]string, len(camel))
	for i, t := range camel {
		singular[i] = t
		if len(t) >= 4 && strings.HasSuffix(t, "s") && !strings.HasSuffix(t, "ss") {
			singular[i] = strings.TrimSuffix(t, "s")
		}
	}
	n := tokenized{set: map[string]bool{}}
	for _, tokens := range [][]string{split(name), camel, singular} {
		for _, t := range tokens {
			n.set[t] = true
		}
		n.joined = append(n.joined, "_"+strings.Join(tokens, "_")+"_")
	}
	return n
}

var perSecondSpellings = strings.NewReplacer("/Second", "_per_second", "/second", "_per_second", "/sec", "_per_sec")

// splitCamel puts a space at each camelCase boundary: before an upper-case
// letter that follows a lower-case one or a digit, and before the last
// letter of an upper-case run that starts a word ("DLQMessages").
func splitCamel(name string) string {
	runes := []rune(name)
	var out strings.Builder
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]) ||
			unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])) {
			out.WriteByte(' ')
		}
		out.WriteRune(r)
	}
	return out.String()
}

// has reports whether any variant contains the phrase, given with its
// bounding underscores.
func (n tokenized) has(phrase string) bool {
	return slices.ContainsFunc(n.joined, func(joined string) bool { return strings.Contains(joined, phrase) })
}

func (n tokenized) any(tokens []string) bool {
	return slices.ContainsFunc(tokens, func(t string) bool { return n.set[t] })
}

// throttledCalls reports throttling of calls. Time spent throttled is a
// scheduler's measure, not a rate limit; "per second" is only the rate's
// unit.
func (n tokenized) throttledCalls() bool {
	if !n.set["throttled"] || n.any(durationTokens) {
		return false
	}
	return !n.set["second"] || n.has("_per_second_")
}

var (
	gpuTokens         = []string{"gpu", "dcgm", "hbm"}
	gpuComputeTokens  = []string{"bandwidth", "compute", "util", "utilization", "hbm"}
	gpuComputePhrases = []string{"_sm_active_", "_tensor_active_", "_dram_active_", "_mem_copy_util_"}
	gpuQueueTokens    = []string{"queue", "waiting"}
	cacheTokens       = []string{"cache"}
	messagingTokens   = []string{"consumer", "consumergroup", "kafka", "record", "records", "offset", "topic", "queue", "subscription", "message", "messages"}
	replicationTokens = []string{"replication", "replica", "replicas"}
	replicaTokens     = []string{"replica", "replicas"}
	shareTokens       = []string{"ratio", "rate", "percent", "percentage", "pct"}
	throttleTokens    = []string{"throttled", "throttling", "throttle", "throttles"}
	durationTokens    = []string{"time", "seconds", "duration"}
	// inverseTokens mark a measure of what is left, which worsens as it
	// falls; they apply to the capacity kinds in invertible.
	inverseTokens = []string{"available", "free", "freeable", "idle", "remaining", "headroom"}
	// waitTokens count waits for what is free, which rise as it runs out.
	waitTokens = []string{"wait", "waits", "waiting"}
	invertible = []string{KindCPU, KindMemory, KindPool, KindGPUCompute, KindKVCache, KindRateLimit}
)

// preclassify settles the names whose words would otherwise read as another
// kind. It reports false when the tables should decide.
func preclassify(n tokenized) (string, bool) {
	switch {
	case n.set["preemption"] || n.set["preemptions"]:
		return KindPreemption, true
	case n.any(gpuTokens):
		// A GPU's memory and utilization are never the host's.
		switch {
		case n.has("_kv_cache_") || n.any(cacheTokens) && n.any([]string{"usage", "utilization"}):
			return KindKVCache, true
		case n.any(gpuComputeTokens) || slices.ContainsFunc(gpuComputePhrases, n.has):
			return KindGPUCompute, true
		case n.any(gpuQueueTokens):
			return KindInferenceQueue, true
		}
		return "", false
	case n.any(throttleTokens) && (n.set["thermal"] || n.any([]string{"core", "package"}) && n.set["throttles"]):
		// A hot processor slowed itself; no limit held a container back.
		return "", true
	case n.any([]string{"cpu", "cfs"}) && n.any(throttleTokens):
		return KindCPUThrottle, true
	case n.any([]string{"memory", "heap", "buffer"}) && n.set["pool"]:
		return KindMemory, true
	case n.set["lag"] && n.any(replicationTokens):
		// A broker's replicas behind their leader are not a database's.
		if n.any(messagingTokens) || n.set["partition"] {
			return "", true
		}
		return KindDBReplicationLag, true
	case n.has("_seconds_behind_master_") || n.has("_seconds_behind_source_") || n.has("_replication_delay_"):
		return KindDBReplicationLag, true
	case n.any(replicaTokens) && n.set["desired"]:
		return KindReplicasDesired, true
	case n.any(replicaTokens) && n.set["unavailable"]:
		// Some may have been lost, started, or be replaced.
		return "", true
	case n.any(replicaTokens) && n.any([]string{"available", "ready"}):
		return KindReplicasReady, true
	case n.any([]string{"eviction", "evictions", "evicted"}) && n.any([]string{"pod", "pods", "node", "kubelet"}):
		// A cache evicts too.
		return KindEviction, true
	case n.set["cache"] && n.set["hit"] && n.any(shareTokens) && !n.set["prefix"]:
		// A count of hits follows the load, and a model server's prefix cache
		// is no store's.
		return KindCacheHit, true
	case n.set["lag"] && n.any(messagingTokens):
		return KindConsumerLag, true
	}
	return "", false
}

// Polarity says which way a measure worsens.
const (
	HigherIsWorse = "higher_is_worse"
	LowerIsWorse  = "lower_is_worse"
	// Neutral measures worsen neither way; they have no kind.
	Neutral = "neutral"
)

// Sources of a metric's semantics.
const (
	// SourceKeyword marks semantics read from a metric's name.
	SourceKeyword = "keyword"
	// SourceTyped marks semantics declared for the metric (metricsemantics).
	SourceTyped = "typed"
	// SourceOverride marks an operator's decision about the metric.
	SourceOverride = "override"
)

// Where a bound came from.
const (
	BoundDeclared = "declared"
	BoundOperator = "operator"
)

// Bound is the value a measure cannot pass, in its series' unit; one without
// a Source is not known.
type Bound struct {
	Value  float64
	Source string
}

// Semantics is what a metric measures: its evidence kind, which way it
// worsens, its bound and unit, and how that was decided. It is zero when
// nothing says; a typed one with no Kind is evidence of nothing.
type Semantics struct {
	Kind     string
	Polarity string
	Bound    Bound
	Unit     string
	Source   string
	// Metric is the declared metric it was read as, and LimitedBy the one that
	// measures its limit over time, both by their key in one table of
	// metrics; empty when not declared or no longer the metric's own value.
	Metric, LimitedBy string
	// Summed says the value adds up several things' own, so the whole that one
	// of them is a share of is not its whole. Blended says it stands for several
	// by an average, or by the best of them: that it has room does not say each
	// has.
	Summed, Blended bool
}

// Describe reads a provider series' semantics from its metric name.
func Describe(name string) Semantics {
	n := tokenize(name)
	kind := classify(n)
	if kind == "" {
		return Semantics{}
	}
	s := Semantics{Kind: kind, Polarity: HigherIsWorse, Source: SourceKeyword}
	if kind == KindCacheHit || slices.Contains(invertible, kind) && n.any(inverseTokens) && !n.any(waitTokens) {
		s.Polarity = LowerIsWorse
	}
	return s
}

// Classify names the evidence kind a provider series measures from its
// metric name, or "" when no kind applies. It is a deterministic keyword
// match; the evaluation corpus checks it with the signatures.
func Classify(name string) string { return classify(tokenize(name)) }

func classify(n tokenized) string {
	if kind, settled := preclassify(n); settled {
		return kind
	}
	// A GPU's memory, utilization and throttling are never the host's.
	gpu := n.any(gpuTokens)
	kind := classifyTables(n)
	if gpu && (kind == KindCPU || kind == KindCPUThrottle || kind == KindMemory || kind == KindRateLimit && !n.set["429"] && !n.set["ratelimit"]) {
		return ""
	}
	return kind
}

func classifyTables(n tokenized) string {
	if kind := classifyInference(n); kind != "" {
		return kind
	}
	for _, c := range classifiers {
		if c.kind == KindRateLimit {
			if n.set["ratelimit"] || n.throttledCalls() || n.set["429"] || slices.ContainsFunc(c.phrases, func(p string) bool { return n.has("_" + p + "_") }) {
				return c.kind
			}
			continue
		}
		if n.any(c.tokens) || slices.ContainsFunc(c.phrases, func(p string) bool { return n.has("_" + p + "_") }) {
			return c.kind
		}
	}
	return ""
}

// Fingerprint identifies the signature set, its scoring weights and the
// classifier exactly, so a change to any value changes every analysis's
// frozen inputs even when Version is not bumped. A change to the judging
// logic itself still bumps Version.
func Fingerprint() string { return DefaultWeights.Fingerprint() }

// Fingerprint is that of the signature set scored by these weights.
func (w Weights) Fingerprint() string {
	type described struct {
		Name, Falsification string
		Required, Competing []string
		LeadsTo             []string
		Indicators          []Indicator
		Symptoms            []string
		Phases              []PhaseIndicator
		ErrorClasses        []string
		InWindow            bool
		Ceiling, Reason     string
		Principal           string
		RequiresAll         bool
		DisproofNeeds       string
		NeedsPlace          bool
		// Disproof says the check is judged by more than the indicators.
		Disproof bool
	}
	var set []described
	for _, s := range All() {
		set = append(set, described{s.Name, s.Falsification, s.Required, s.Competing, s.LeadsTo, s.Indicators, s.Symptoms, s.Phases, s.ErrorClasses, s.InWindow, s.Ceiling, s.CeilingReason, s.Principal, s.RequiresAll, s.DisproofNeeds, s.NeedsPlace, s.Disproof != nil})
	}
	// The classifier table's fields are unexported, which JSON would skip.
	type keywords struct {
		Kind            string
		Tokens, Phrases []string
	}
	var table []keywords
	for _, c := range classifiers {
		table = append(table, keywords{c.kind, c.tokens, c.phrases})
	}
	weights := []float64{w.Unconnected, w.Unordered, w.PenaltyFollows, w.PenaltyFlat, w.PenaltyFlatLoose, w.PenaltyAgainst, w.BonusLoadStep, w.BonusPhase, w.PenaltyPhase, w.FollowsInWindow, w.SupportDecay, w.ZCap, w.BonusErrorClass, w.PenaltyHealthyGenerators, replicasReadyLong.Seconds(), w.State, w.StateBeside, w.BonusLagged, w.BonusDose, w.BonusCoRecovered, payloadMinShare, causeOverLong.Seconds(), MaxFalsificationReferences}
	body, _ := json.Marshal(struct {
		Version     string
		Signatures  []described
		Classifiers []keywords
		Rules       [][]string
		Weights     []float64
		Limits      map[string]Limit
	}{Version, set, table, [][]string{gpuTokens, gpuComputeTokens, gpuComputePhrases, gpuQueueTokens, cacheTokens, messagingTokens, replicationTokens, replicaTokens, shareTokens, throttleTokens, durationTokens, inverseTokens, waitTokens, invertible}, weights, limits})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:6])
}
