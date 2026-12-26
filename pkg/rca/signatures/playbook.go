package signatures

// What a playbook's check is made on, for the caller to name from what a
// hypothesis is about.
const (
	// RoleEvidence is what the cause's evidence was measured on.
	RoleEvidence = "evidence"
	// RoleDependency is what the symptom's requests call.
	RoleDependency = "dependency"
	// RoleTransaction is the symptom's own transaction or action.
	RoleTransaction = "transaction"
	RoleDevice      = "device"
	RoleGenerator   = "generator"
	// RoleResource is what ran out, or came near its limit, as the load grew.
	RoleResource = "resource"
)

// PlaybookNamed stands in a check's text for the name of what plays its role. A check
// that is made on something else, to compare it with that, holds it.
const PlaybookNamed = "{it}"

// Playbook is what to do about a cause once a run supports it. It is advice, in
// words alone: it judges nothing, so it is no part of the fingerprint and may
// change without another analysis.
type Playbook struct {
	// Checks confirm the cause or not, the most telling first.
	Checks []PlaybookCheck
	// Fixes are likely remedies, once a check confirms the cause.
	Fixes []string
	// Owner is who can usually make the checks and the fix.
	Owner string
}

// PlaybookCheck is one thing to look at. Text begins with a verb in lower case,
// to follow the name of what plays Role unless it holds PlaybookNamed.
type PlaybookCheck struct {
	Text string
	// Kind is the evidence kind it looks at.
	Kind string
	Role string
}

// PlaybookOf is a signature's playbook; every signature of All has one.
func PlaybookOf(name string) Playbook { return playbooks[name] }

var playbooks = map[string]Playbook{
	"resource_pressure": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare CPU and memory with their limits and requests, before and during the symptom", Kind: KindCPU, Role: RoleEvidence},
			{Text: "find the process or container that uses the most and whether its work per request grew", Kind: KindMemory, Role: RoleEvidence},
		},
		Fixes: []string{
			"Give it more CPU or memory, or add replicas",
			"Reduce the work each request does there",
		},
	},
	"garbage_collection": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "read the garbage collector's log for pause length, frequency and heap left after each collection", Kind: KindGC, Role: RoleEvidence},
			{Text: "compare the heap in use with its maximum", Kind: KindMemory, Role: RoleEvidence},
		},
		Fixes: []string{
			"Give the heap more room or choose a collector with shorter pauses",
			"Allocate less for each request, and look for a leak if the heap never empties",
		},
	},
	"pool_exhaustion": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare connections in use and waiting with the pool's maximum", Kind: KindPool, Role: RoleEvidence},
			{Text: "look for connections held during slow calls or never returned", Kind: KindPool, Role: RoleEvidence},
		},
		Fixes: []string{
			"Shorten what is done while a connection is held, or raise the pool's maximum if the server behind it has room",
			"Set a wait limit, so callers fail fast rather than queue",
		},
	},
	"consumer_lag": {
		Owner: "Messaging platform team",
		Checks: []PlaybookCheck{
			{Text: "compare the rate messages arrive with the rate they are consumed, by partition", Kind: KindConsumerLag, Role: RoleEvidence},
			{Text: "time how long the consumer spends on one message", Kind: KindLatency, Role: RoleEvidence},
		},
		Fixes: []string{
			"Add consumers, up to the number of partitions",
			"Make the handling of each message faster, or do it in batches",
		},
	},
	"rebalance": {
		Owner: "Messaging platform team",
		Checks: []PlaybookCheck{
			{Text: "read the consumer group's log for members that left or joined, and why", Kind: KindRebalance, Role: RoleEvidence},
			{Text: "compare the time between polls with the group's poll and session limits", Kind: KindRebalance, Role: RoleEvidence},
		},
		Fixes: []string{
			"Raise the poll interval or fetch fewer messages at once, so slow handling does not count as a lost member",
			"Use static membership or cooperative rebalancing",
		},
	},
	"dead_letters": {
		Owner: "Messaging platform team",
		Checks: []PlaybookCheck{
			{Text: "read a few dead-lettered messages and the reason each was given up", Kind: KindDeadLetters, Role: RoleEvidence},
			{Text: "check whether the test's own data makes those messages invalid", Kind: KindDeadLetters, Role: RoleTransaction},
		},
		Fixes: []string{
			"Correct the messages or the handler that refuses them",
			"Retry with a delay before giving a message up",
		},
	},
	"retries": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "find which calls were retried and the first error each got", Kind: KindRetries, Role: RoleEvidence},
			{Text: "compare attempts with requests: more attempts add load to what already fails", Kind: KindRetries, Role: RoleDependency},
		},
		Fixes: []string{
			"Fix the first error",
			"Limit retries with a budget, a growing delay and jitter",
		},
	},
	"cold_start": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "list restarts, kills and new replicas at the symptom's time, with their reasons", Kind: KindScaling, Role: RoleEvidence},
			{Text: "time how long a new instance takes to serve at full speed", Kind: KindReplicasReady, Role: RoleEvidence},
		},
		Fixes: []string{
			"Keep enough instances running, and warm new ones before they take traffic",
			"Make readiness probes wait until an instance can serve",
		},
	},
	"database_wait": {
		Owner: "Database administrator",
		Checks: []PlaybookCheck{
			{Text: "list the longest waits and locks at the symptom's time, and which statements held them", Kind: KindDBWait, Role: RoleEvidence},
			{Text: "look for long transactions and for many sessions that change the same rows", Kind: KindDBWait, Role: RoleEvidence},
		},
		Fixes: []string{
			"Shorten the transactions that hold the locks",
			"Add the missing index, or change rows in one fixed order",
		},
	},
	"network_phase": {
		Owner: "Network team",
		Checks: []PlaybookCheck{
			{Text: "compare DNS, connect and TLS time from the load generators with the same from another place", Kind: KindConnect, Role: RoleDependency},
			{Text: "check whether requests reuse connections", Kind: KindTLS, Role: RoleTransaction},
		},
		Fixes: []string{
			"Reuse connections",
			"Correct the resolver, proxy or certificate check that takes the time",
		},
	},
	"kv_cache_saturation": {
		Owner: "Model serving team",
		Checks: []PlaybookCheck{
			{Text: "compare KV cache use and preemptions with the number and length of requests running", Kind: KindKVCache, Role: RoleEvidence},
			{Text: "check the prompt and output lengths the test sends against those expected", Kind: KindKVCache, Role: RoleTransaction},
		},
		Fixes: []string{
			"Let fewer sequences run at once, or give the cache more memory",
			"Share common prompt prefixes, or shorten prompts",
		},
	},
	"gpu_compute_saturation": {
		Owner: "Model serving team",
		Checks: []PlaybookCheck{
			{Text: "compare GPU compute use with tokens per second as the load grew", Kind: KindGPUCompute, Role: RoleEvidence},
			{Text: "check batch size and whether prefill and decode compete for the same GPU", Kind: KindInferencePhaseTime, Role: RoleEvidence},
		},
		Fixes: []string{
			"Add GPUs or replicas of the model",
			"Use a smaller or quantized model, or tune batching",
		},
	},
	"inference_queueing": {
		Owner: "Model serving team",
		Checks: []PlaybookCheck{
			{Text: "compare requests waiting with requests running on each replica", Kind: KindInferenceQueue, Role: RoleEvidence},
			{Text: "check that requests are spread evenly between the replicas", Kind: KindInferenceQueue, Role: RoleEvidence},
		},
		Fixes: []string{
			"Add replicas, or let each run more sequences if its GPU has room",
			"Refuse or shed requests when the queue is long",
		},
	},
	"rate_limited": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare requests and tokens per minute with the quota", Kind: KindRateLimit, Role: RoleDependency},
			{Text: "read the refused responses for the limit they name and when to retry", Kind: KindRateLimit, Role: RoleDependency},
		},
		Fixes: []string{
			"Ask for a higher quota, or spread calls over more regions or deployments where the provider allows it",
			"Slow callers to the quota, and wait as long as the response asks",
		},
	},
	"device_app_crash": {
		Owner: "Mobile app team",
		Checks: []PlaybookCheck{
			{Text: "open the device's log and video at the crash, and read the first error in the app's own code", Kind: KindAppCrash, Role: RoleDevice},
			{Text: "repeat the step before the crash on the same model and app build as {it}", Kind: KindAppCrash, Role: RoleDevice},
		},
		Fixes: []string{
			"Fix the crash in the app and run again with that build",
			"If only one model or system version crashes, treat it apart from the others",
		},
	},
	"downstream_slowdown": {
		Owner: "Owner of the dependency",
		Checks: []PlaybookCheck{
			{Text: "open traces of its slow calls and find where in the dependency the time went", Kind: KindDownstreamLatency, Role: RoleDependency},
			{Text: "compare its load, resources and recent changes from before the symptom", Kind: KindDownstreamLatency, Role: RoleDependency},
		},
		Fixes: []string{
			"Remove what slowed the dependency",
			"Until then, give calls to it a time limit and a fallback, or cache its answers",
		},
	},
	"downstream_errors": {
		Owner: "Owner of the dependency",
		Checks: []PlaybookCheck{
			{Text: "read the dependency's own log for the failures at the symptom's time", Kind: KindDownstreamErrors, Role: RoleDependency},
			{Text: "check whether the same calls fail outside the test", Kind: KindDownstreamErrors, Role: RoleDependency},
		},
		Fixes: []string{
			"Remove what makes the dependency fail",
			"Until then, stop calling it while it fails and return a fallback",
		},
	},
	"payload_growth": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare a large response with one from before: which fields or rows were added", Kind: KindPayloadSize, Role: RoleDependency},
			{Text: "check whether responses are still compressed", Kind: KindPayloadSize, Role: RoleDependency},
		},
		Fixes: []string{
			"Return only what the caller needs, in pages",
			"Turn compression on again",
		},
	},
	"provider_event": {
		Owner: "Owner of the monitored service",
		Checks: []PlaybookCheck{
			{Text: "open the event in the monitoring product and read what raised it", Kind: KindProviderEvent, Role: RoleEvidence},
			{Text: "check whether the entity's own metrics changed before the symptom, or only with it", Kind: KindProviderEvent, Role: RoleEvidence},
		},
		Fixes: []string{
			"Correct what the event reports",
			"If the slowdown raised the event, look further for the cause",
		},
	},
	"load_generator": {
		Owner: "Performance test owner",
		Checks: []PlaybookCheck{
			{Text: "compare the CPU, memory, ports and garbage collection of {it} with those of the other generators, if there were any", Kind: KindGeneratorPressure, Role: RoleGenerator},
			{Text: "run the same load from more generators than {it} and compare the results", Kind: KindGeneratorPressure, Role: RoleGenerator},
		},
		Fixes: []string{
			"Add generators or give them more CPU, then run again: these results may describe the test",
			"Give each generator fewer virtual users or lighter scripts",
		},
	},
	"broker_backlog": {
		Owner: "Messaging platform team",
		Checks: []PlaybookCheck{
			{Text: "compare the queue's arrival rate with the rate it is drained", Kind: KindQueueDepth, Role: RoleEvidence},
			{Text: "check that its consumers are running and not refused", Kind: KindConsumerLag, Role: RoleEvidence},
		},
		Fixes: []string{
			"Add consumers or make each message cheaper to handle",
			"Slow the senders when the queue is deep",
		},
	},
	"cpu_throttling": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "compare throttled time with the container's CPU limit", Kind: KindCPUThrottle, Role: RoleEvidence},
			{Text: "check whether CPU was free on the node meanwhile", Kind: KindCPU, Role: RoleEvidence},
		},
		Fixes: []string{
			"Raise or remove the CPU limit",
			"Match the number of worker threads to the CPU the container may use",
		},
	},
	"disk_io_saturation": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "find which process and which files read or write the most", Kind: KindDiskBusy, Role: RoleEvidence},
			{Text: "compare operations and bytes per second with what the volume allows", Kind: KindDiskQueue, Role: RoleEvidence},
		},
		Fixes: []string{
			"Move to a faster volume, or one with more provisioned operations",
			"Read and write less: cache, batch, or log less",
		},
	},
	"network_loss": {
		Owner: "Network team",
		Checks: []PlaybookCheck{
			{Text: "compare dropped packets and segments sent again on both ends of the path", Kind: KindNetLoss, Role: RoleEvidence},
			{Text: "check the bandwidth, connection-tracking and packet limits of the host", Kind: KindNetLoss, Role: RoleEvidence},
		},
		Fixes: []string{
			"Remove the limit or the faulty link that drops packets",
			"Spread the traffic over more hosts",
		},
	},
	"thread_exhaustion": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "take thread dumps during the symptom and see what the threads wait for", Kind: KindThreads, Role: RoleEvidence},
			{Text: "compare threads in use and work queued with the pool's maximum", Kind: KindThreadQueue, Role: RoleEvidence},
		},
		Fixes: []string{
			"Shorten or make asynchronous what the threads wait for",
			"Raise the maximum if CPU and memory have room",
		},
	},
	"cache_miss_storm": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare the hit ratio with evictions, expiry times and restarts of the cache", Kind: KindCacheHit, Role: RoleEvidence},
			{Text: "check whether the test's data asks for more different keys than the cache holds", Kind: KindCacheHit, Role: RoleTransaction},
		},
		Fixes: []string{
			"Spread expiry times, and let one request refill a key for the others",
			"Give the cache more memory, and warm it before the load",
		},
	},
	"slow_query": {
		Owner: "Database administrator",
		Checks: []PlaybookCheck{
			{Text: "list the statements whose time grew, and compare their plans with those from before", Kind: KindDBQueryTime, Role: RoleEvidence},
			{Text: "check for missing indexes, stale statistics and more rows read", Kind: KindDBQueryTime, Role: RoleEvidence},
		},
		Fixes: []string{
			"Add the index or rewrite the statement",
			"Refresh statistics, or pin the earlier plan",
		},
	},
	"replication_lag": {
		Owner: "Database administrator",
		Checks: []PlaybookCheck{
			{Text: "compare the lag of each replica with the primary's write rate", Kind: KindDBReplicationLag, Role: RoleEvidence},
			{Text: "check which reads go to replicas", Kind: KindDBReplicationLag, Role: RoleTransaction},
		},
		Fixes: []string{
			"Send reads that must be current to the primary",
			"Give the replicas what they lack to keep up, or write in smaller batches",
		},
	},
	"circuit_breaker": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "find the errors or slow calls that opened the breaker", Kind: KindBreakerOpen, Role: RoleEvidence},
			{Text: "compare its thresholds with how the dependency behaves under normal load", Kind: KindBreakerOpen, Role: RoleDependency},
		},
		Fixes: []string{
			"Remove what made the dependency fail",
			"Adjust the breaker's thresholds, and return a fallback while it is open",
		},
	},
	"node_pressure": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "read the node's conditions and events, and which pods it evicted", Kind: KindNodeCondition, Role: RoleEvidence},
			{Text: "compare what the pods on the node asked for with what they used", Kind: KindEviction, Role: RoleEvidence},
		},
		Fixes: []string{
			"Set requests and limits that match real use, or add nodes",
			"Keep noisy workloads away from these pods",
		},
	},
	"autoscaling_lag": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "time each step from the scaling decision to a ready replica: metric, schedule, image, start", Kind: KindReplicasReady, Role: RoleEvidence},
			{Text: "compare the scaling target with the use at which the service slows", Kind: KindReplicasDesired, Role: RoleEvidence},
		},
		Fixes: []string{
			"Scale earlier: a lower target or more minimum replicas",
			"Make a replica ready sooner",
		},
	},
	"replicas_lost": {
		Owner: "Platform or cluster team",
		Checks: []PlaybookCheck{
			{Text: "check whether a new version was being rolled out, which takes replicas away while it runs", Kind: KindReplicasReady, Role: RoleEvidence},
			{Text: "if not, find out why the replicas stopped being ready: failed readiness checks, crashes, evictions or a node that went away", Kind: KindReplicasReady, Role: RoleEvidence},
			{Text: "compare the time a readiness check may take with how long the service answers under this load", Kind: KindReplicasReady, Role: RoleEvidence},
		},
		Fixes: []string{
			"Let a rollout take fewer replicas away at once, or fix what made the replicas fail",
			"Run enough replicas that the rest can carry the load when some fail",
		},
	},
	"deployment_change": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "list what the deployment changed: version, settings and resources", Kind: KindDeployEvent, Role: RoleEvidence},
			{Text: "run the same load against the previous version of {it}", Kind: KindDeployEvent, Role: RoleEvidence},
		},
		Fixes: []string{
			"Roll the deployment back",
			"Correct the change and deploy again before a full run",
		},
	},
	"capacity_limit": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "run again with a small step on each side of the load where it bends", Kind: KindThroughput, Role: RoleTransaction},
			{Text: "run again with more room for {it} and see whether the bend moves", Kind: KindThroughput, Role: RoleResource},
		},
		Fixes: []string{
			"Give more of the resource that ran out, or add replicas",
			"Plan for load below the bend, and limit what is let in above it",
		},
	},
	"change_introduced": {
		Owner: "Service owner",
		Checks: []PlaybookCheck{
			{Text: "compare the changed settings one by one with the baseline run's", Kind: KindDeployEvent, Role: RoleTransaction},
			{Text: "run again with only the likeliest change undone", Kind: KindDeployEvent, Role: RoleTransaction},
		},
		Fixes: []string{
			"Undo the change that a second run confirms",
			"If the change is wanted, make this run the new baseline",
		},
	},
	"device_resource_pressure": {
		Owner: "Mobile app team",
		Checks: []PlaybookCheck{
			{Text: "profile the app's CPU on the device during the slow step", Kind: KindDeviceCPU, Role: RoleDevice},
			{Text: "run the same step on a faster model than {it} and compare", Kind: KindDeviceCPU, Role: RoleDevice},
		},
		Fixes: []string{
			"Do less work during the step, and none of it on the main thread",
			"Set targets by device class if only slow models miss them",
		},
	},
	"device_memory_growth": {
		Owner: "Mobile app team",
		Checks: []PlaybookCheck{
			{Text: "take heap snapshots before and after repeating the step, and compare what stays", Kind: KindDeviceMemory, Role: RoleDevice},
			{Text: "restart the app in the middle of a run and see whether its steps recover", Kind: KindDeviceMemory, Role: RoleDevice},
		},
		Fixes: []string{
			"Release what each repeat leaves behind",
			"Until then, restart the app between iterations of long runs",
		},
	},
	"device_thermal": {
		Owner: "Mobile app team",
		Checks: []PlaybookCheck{
			{Text: "repeat the step on a cool device of the same model as {it}", Kind: KindDeviceTemperature, Role: RoleDevice},
			{Text: "compare temperature with CPU and late frames over the run", Kind: KindDeviceTemperature, Role: RoleDevice},
		},
		Fixes: []string{
			"Pause between iterations, and take devices off chargers and out of warm racks",
			"Do less sustained work in the app",
		},
	},
	"device_ui_jank": {
		Owner: "Mobile app team",
		Checks: []PlaybookCheck{
			{Text: "record a frame trace of the slow step and find what blocks the main thread", Kind: KindDeviceJank, Role: RoleDevice},
			{Text: "compare {it} with the same step where frames were on time", Kind: KindDeviceJank, Role: RoleDevice},
		},
		Fixes: []string{
			"Move the blocking work off the main thread",
			"Simplify the screen: fewer views, smaller images",
		},
	},
	"device_harness_latency": {
		Owner: "Performance test owner",
		Checks: []PlaybookCheck{
			{Text: "compare the round trip to the device hub with the step times", Kind: KindDeviceHarness, Role: RoleDevice},
			{Text: "run the same steps on a device attached to the load generator, and compare them with {it}", Kind: KindDeviceHarness, Role: RoleDevice},
		},
		Fixes: []string{
			"Run the generator close to the device hub, or use devices attached to it",
			"Leave the hub's time out of the step times that have targets",
		},
	},
}
