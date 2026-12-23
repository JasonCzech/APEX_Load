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
		if e.Polarity == signatures.LowerIsWorse && RoleOf(e.Kind) == RoleCause && (e.Bound == nil || *e.Bound != 0) {
			t.Errorf("%s is what is left of something, which is bounded by zero", id)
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
			if m, ok := Lookup(PrometheusMetric, metric); ok && (m.Kind != e.Kind || m.Polarity != e.Polarity) {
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
	idle := func(label, value string) bool { return label == "mode" && value == "idle" }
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
		"cloudwatch/DiskQueueDepth":                                        signatures.KindQueueDepth,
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
	for _, own := range []string{signatures.KindDownstreamLatency, signatures.KindAppCrash, signatures.KindGeneratorPressure, signatures.KindProviderEvent} {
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
