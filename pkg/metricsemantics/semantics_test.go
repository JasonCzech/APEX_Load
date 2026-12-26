package metricsemantics

import (
	"slices"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

func TestTableIsConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range All() {
		id := e.ID()
		if seen[id] {
			t.Errorf("%s is listed twice", id)
		}
		seen[id] = true
		if e.Key == "" || e.Label == "" {
			t.Errorf("%s has no key or label", id)
		}
		if _, known := KindNamed(e.Kind); e.Kind != "" && (!known || e.Kind == KindNone) {
			t.Errorf("%s: unknown kind %q", id, e.Kind)
		}
		if (e.Kind == "") != (e.Polarity == signatures.Neutral) {
			t.Errorf("%s: kind %q worsens %q", id, e.Kind, e.Polarity)
		}
		if e.Role != RoleOf(e.Kind) && e.Role != RoleDetail {
			t.Errorf("%s: kind %q has role %q", id, e.Kind, e.Role)
		}
		if e.Polarity == signatures.LowerIsWorse && RoleOf(e.Kind) == RoleCause && e.Key != "hikaricp_connections_idle" && (e.Bound == nil || *e.Bound != 0) {
			t.Errorf("%s is what is left of something, which is bounded by zero", id)
		}
		if limit, ok := Lookup(e.Namespace, e.LimitedBy); e.LimitedBy != "" && (!ok || limit.Kind != "" || limit.Unit != e.Unit || e.Kind == "" || e.Bound != nil && *e.Bound != 0) {
			t.Errorf("%s: %s cannot be its limit", id, e.LimitedBy)
		}
		if (e.Namespace == PrometheusQuery) != (len(e.Metrics) > 0) {
			t.Errorf("%s: only a shipped query names the metrics it reads", id)
		}
	}
}

// A shipped query and the metric it reads must say the same, or the edit check
// would call the shipped expression an edit.
func TestQueriesAgreeWithTheirMetrics(t *testing.T) {
	for _, e := range All() {
		// The presets for used memory and CPU invert what is left.
		if e.Namespace != PrometheusQuery || e.Key == "host_cpu_percent" || e.Key == "host_memory_percent" {
			continue
		}
		for _, metric := range e.Metrics {
			var part Part
			if metric == "nv_trt_llm_kv_cache_block_metrics" {
				// Only one of its parts is a share, which the query selects.
				part = Labels(map[string]string{"kv_cache_block_type": "fraction"})
			}
			if m, ok := Metric(PrometheusMetric, metric, part); ok && (m.Kind != e.Kind || m.Polarity != e.Polarity) {
				t.Errorf("%s is %s, its metric %s is %s", e.Key, e.Kind, metric, m.Kind)
			}
		}
	}
}

func TestQueryNeedsItsMetric(t *testing.T) {
	if _, ok := Query("vllm_kv_cache_usage", []string{"vllm:gpu_cache_usage_perc"}); !ok {
		t.Error("a fallback metric is the shipped query's too")
	}
	if e, ok := Query("vllm_kv_cache_usage", []string{"my_metric"}); ok {
		t.Errorf("an edited query kept its meaning: %+v", e)
	}
}

func TestMetricReadsTheSelectedPart(t *testing.T) {
	idle := Labels(map[string]string{"mode": "idle"})
	if e, ok := Metric(PrometheusMetric, "node_cpu_seconds_total", idle); !ok || e.Kind != signatures.KindCPU || e.Polarity != signatures.LowerIsWorse {
		t.Errorf("idle time: %+v", e)
	}
	if e, ok := Metric(PrometheusMetric, "node_cpu_seconds_total", nil); !ok || e.Polarity != signatures.HigherIsWorse {
		t.Errorf("all time: %+v", e)
	}
}

// The words of these names mislead the keywords; the table is what corrects
// them.
func TestMisleadingNames(t *testing.T) {
	for id, keyword := range map[string]string{
		"prometheus_metric/node_memory_MemTotal_bytes":                     signatures.KindMemory,
		"prometheus_metric/container_spec_memory_limit_bytes":              signatures.KindMemory,
		"prometheus_metric/container_cpu_cfs_periods_total":                signatures.KindCPU,
		"prometheus_metric/machine_cpu_cores":                              signatures.KindCPU,
		"prometheus_metric/process_virtual_memory_bytes":                   signatures.KindMemory,
		"prometheus_metric/go_memstats_next_gc_bytes":                      signatures.KindGC,
		"prometheus_metric/go_gc_gomemlimit_bytes":                         signatures.KindGC,
		"prometheus_metric/jvm_gc_memory_allocated_bytes_total":            signatures.KindGC,
		"prometheus_metric/jvm_memory_max_bytes":                           signatures.KindMemory,
		"prometheus_metric/kube_horizontalpodautoscaler_spec_max_replicas": signatures.KindScaling,
		"collector/linux-hosts/mem_total_mb":                               signatures.KindMemory,
		"collector/go-runtime/num_cpu":                                     signatures.KindCPU,
	} {
		e, ok := byID[id]
		if !ok || e.Kind != "" {
			t.Errorf("%s: %+v", id, e)
		}
		if got := signatures.Classify(e.Key); got != keyword {
			t.Errorf("%s: the keywords read %q, not %q; it no longer misleads them", id, got, keyword)
		}
	}
}

func TestSymptomKindsAreNeverCauses(t *testing.T) {
	for _, kind := range []string{KindNone, signatures.KindLatency, signatures.KindErrors, signatures.KindThroughput} {
		if RoleOf(kind) != RoleContext {
			t.Errorf("%s has role %s", kind, RoleOf(kind))
		}
	}
	for _, own := range []string{signatures.KindDownstreamLatency, signatures.KindAppCrash, signatures.KindGeneratorPressure, signatures.KindProviderEvent,
		signatures.KindDeviceCPU, signatures.KindDeviceMemory, signatures.KindDeviceTemperature, signatures.KindDeviceJank, signatures.KindDeviceHarness} {
		if _, ok := KindNamed(own); ok {
			t.Errorf("an operator cannot call a metric %s", own)
		}
	}
}

func TestFingerprintFollowsTheTable(t *testing.T) {
	changed := All()
	i := slices.IndexFunc(changed, func(e Entry) bool { return strings.HasSuffix(e.Key, "MemAvailable_bytes") })
	changed[i].Polarity = signatures.HigherIsWorse
	if fingerprint(changed) == Fingerprint() || Fingerprint() != fingerprint(All()) {
		t.Fatal("the fingerprint does not follow the table")
	}
}

func TestMetricReadsLaterPartsOfOneMetric(t *testing.T) {
	const condition = "kube_node_status_condition"
	for name, tc := range map[string]struct {
		namespace, metric string
		labels            map[string]string
		kind, polarity    string
	}{
		"ready":             {PrometheusMetric, condition, map[string]string{"condition": "Ready", "status": "true"}, signatures.KindNodeCondition, signatures.LowerIsWorse},
		"not ready":         {PrometheusMetric, condition, map[string]string{"condition": "Ready", "status": "false"}, signatures.KindNodeCondition, signatures.HigherIsWorse},
		"ready not known":   {PrometheusMetric, condition, map[string]string{"condition": "Ready", "status": "unknown"}, signatures.KindNodeCondition, signatures.HigherIsWorse},
		"pressure":          {PrometheusMetric, condition, map[string]string{"condition": "DiskPressure", "status": "true"}, signatures.KindNodeCondition, signatures.HigherIsWorse},
		"no pressure":       {PrometheusMetric, condition, map[string]string{"condition": "DiskPressure", "status": "false"}, "", signatures.Neutral},
		"memory free":       {OTelMetric, "system.memory.utilization", map[string]string{"system.memory.state": "free"}, signatures.KindMemory, signatures.LowerIsWorse},
		"memory available":  {OTelMetric, "system.memory.usage", map[string]string{"state": "available"}, signatures.KindMemory, signatures.LowerIsWorse},
		"memory page cache": {OTelMetric, "system.memory.utilization", map[string]string{"system.memory.state": "cached"}, "", signatures.Neutral},
		"memory buffers":    {OTelMetric, "system.memory.usage", map[string]string{"system.memory.state": "buffers"}, "", signatures.Neutral},
		"memory used":       {OTelMetric, "system.memory.utilization", map[string]string{"system.memory.state": "used"}, signatures.KindMemory, signatures.HigherIsWorse},
		"processor idle":    {OTelMetric, "system.cpu.utilization", map[string]string{"system.cpu.state": "idle"}, signatures.KindCPU, signatures.LowerIsWorse},
		"processor busy":    {OTelMetric, "system.cpu.utilization", map[string]string{"cpu.mode": "user"}, signatures.KindCPU, signatures.HigherIsWorse},
	} {
		if e, ok := Metric(tc.namespace, tc.metric, Labels(tc.labels)); !ok || e.Kind != tc.kind || e.Polarity != tc.polarity {
			t.Errorf("%s: %+v", name, e)
		}
	}
}

// Memory the page cache fills, and credits there are to be spent, run low in
// health: they only describe memory available and CPU. What is left of memory is a
// cause.
func TestWhatRunsLowInHealthIsNoCause(t *testing.T) {
	free := map[string]string{"system.memory.state": "free"}
	for _, tc := range []struct {
		namespace, metric string
		labels            map[string]string
		role              string
	}{
		{PrometheusMetric, "node_memory_MemFree_bytes", nil, RoleDetail},
		{PrometheusMetric, "node_memory_MemAvailable_bytes", nil, RoleCause},
		{PrometheusMetric, "node_memory_Inactive_file_bytes", nil, RoleContext},
		{PrometheusMetric, "node_memory_Inactive_bytes", nil, RoleContext},
		{PrometheusMetric, "node_memory_Active_file_bytes", nil, RoleContext},
		{PrometheusMetric, "node_memory_SReclaimable_bytes", nil, RoleContext},
		{PrometheusMetric, "kube_deployment_status_replicas_unavailable", nil, RoleContext},
		{PrometheusMetric, "container_memory_usage_bytes", nil, RoleDetail},
		{PrometheusMetric, "container_memory_working_set_bytes", nil, RoleCause},
		{OTelMetric, "system.memory.utilization", free, RoleDetail},
		{OTelMetric, "system.memory.usage", free, RoleDetail},
		{OTelMetric, "system.memory.usage", map[string]string{"state": "available"}, RoleCause},
		{OTelMetric, "container.memory.usage", nil, RoleDetail},
		{OTelMetric, "k8s.pod.memory.usage", nil, RoleDetail},
		{OTelMetric, "k8s.node.memory.usage", nil, RoleDetail},
		{OTelMetric, "k8s.pod.memory.working_set", nil, RoleCause},
		{CloudWatch, "CPUCreditBalance", nil, RoleDetail},
		{CloudWatch, "CPUUtilization", nil, RoleCause},
		{AzureMonitor, "CPU Credits Remaining", nil, RoleDetail},
		{Canonical, "logstash.pipeline.queue_events", nil, RoleCause},
		{Canonical, "logstash.pipeline.queue_bytes", nil, RoleDetail},
	} {
		if e, ok := Metric(tc.namespace, tc.metric, Labels(tc.labels)); !ok || e.Role != tc.role {
			t.Errorf("%s: %+v", tc.metric, e)
		}
	}
	if e, _ := Lookup(Canonical, "logstash.pipeline.queue_events"); e.Kind != signatures.KindQueueDepth {
		t.Errorf("events queued: %+v", e)
	}
}

// A measure that is not of the whole of something has no limit, so its level
// is never read as near one or clear of it.
func TestPartsHaveNoLimitOfTheirOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		namespace, metric string
		labels            map[string]string
		limited           bool
	}{
		"one state of the processor":     {OTelMetric, "system.cpu.utilization", map[string]string{"state": "user"}, false},
		"one state of a process":         {OTelMetric, "process.cpu.utilization", map[string]string{"cpu.mode": "system"}, false},
		"the processor idle":             {OTelMetric, "system.cpu.utilization", map[string]string{"state": "idle"}, true},
		"the processor as a whole":       {OTelMetric, "system.cpu.utilization", nil, true},
		"connections idle, which regrow": {PrometheusMetric, "hikaricp_connections_idle", nil, false},
		"connections in use":             {PrometheusMetric, "hikaricp_connections_active", nil, true},
	} {
		e, ok := Metric(tc.namespace, tc.metric, Labels(tc.labels))
		if limited := e.Bound != nil || e.LimitedBy != ""; !ok || limited != tc.limited {
			t.Errorf("%s: %+v", name, e)
		}
	}
}

// Memory used lately less the page cache is what programs hold.
func TestCountsPageCacheOfWhatIsLeftWithoutIt(t *testing.T) {
	for name, tc := range map[string]struct {
		reads []string
		want  bool
	}{
		"used lately":                     {[]string{"node_memory_Active_bytes", "node_memory_MemTotal_bytes"}, true},
		"used lately, less the cache":     {[]string{"node_memory_Active_bytes", "node_memory_Cached_bytes", "node_memory_MemTotal_bytes"}, false},
		"the cache":                       {[]string{"node_memory_Cached_bytes", "node_memory_MemTotal_bytes"}, true},
		"the cache over a limit":          {[]string{"container_memory_cache", "kube_pod_container_resource_limits_memory_bytes"}, true},
		"the cache beside unlisted usage": {[]string{"container_memory_cache", "container_memory_max_usage_bytes"}, false},
	} {
		if got := CountsPageCache(tc.reads); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
