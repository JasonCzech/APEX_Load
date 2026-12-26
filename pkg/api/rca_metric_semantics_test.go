package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/metricsemantics"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/prometheus"
	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
	"github.com/jasonczech/apexload/pkg/storage"
)

func promSemantics(q prometheus.Query, dimensions map[string]string, decisions ...rcaMetricKind) (signatures.Semantics, string, *rcaMetricSemantics) {
	if q.Name == "" {
		q.Name = q.ID
	}
	m := newRCAMetricSemantics(&RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "prom", PrometheusSelection: &prometheus.Selection{Queries: []prometheus.Query{q}}}}}, decisions)
	semantics, role := m.provider(analysis.MetricPoint{Source: "prom", MetricName: q.Name, Unit: q.Unit, Dimensions: dimensions,
		Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, QueryID: q.ID, MetricID: q.ID}})
	return semantics, role, m
}

func TestRCAMetricSemanticsOfQueries(t *testing.T) {
	declared := func(value float64) signatures.Bound {
		return signatures.Bound{Value: value, Source: signatures.BoundDeclared}
	}
	const typed, keyword = signatures.SourceTyped, signatures.SourceKeyword
	for name, tc := range map[string]struct {
		query      prometheus.Query
		dimensions map[string]string
		want       signatures.Semantics
		role       string
	}{
		"shipped": {query: prometheus.Query{ID: "host_memory_percent", Unit: "%", Expression: `100 * (1 - sum(node_memory_MemAvailable_bytes) / sum(node_memory_MemTotal_bytes))`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"free memory as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (1 - node_memory_MemFree_bytes / node_memory_MemTotal_bytes)`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"free memory, the page cache taken out": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (1 - (node_memory_MemFree_bytes + node_memory_Cached_bytes + node_memory_Buffers_bytes) / node_memory_MemTotal_bytes)`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"a container's memory with its cache, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_usage_bytes / container_spec_memory_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"a container's memory without its cache, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (container_memory_usage_bytes - container_memory_cache) / container_spec_memory_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"a host's page cache and what is mapped, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * node_memory_Active_bytes / node_memory_MemTotal_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"a container's page cache, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_cache / container_spec_memory_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"a container's page cache, over the pod's limit": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_cache / kube_pod_container_resource_limits_memory_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"a container's page cache, over a recorded limit": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_cache / cluster:namespace:pod_memory:active:kube_pod_container_resource_limits`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"a container's page cache, over its reservation": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_cache / container_spec_memory_reservation_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"the page cache beside a peak that is not listed": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (container_memory_max_usage_bytes - container_memory_cache) / container_spec_memory_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"two parts of the page cache, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (node_memory_Cached_bytes + node_memory_Buffers_bytes) / node_memory_MemTotal_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}, role: metricsemantics.RoleDetail},
		"memory used lately, its page cache taken out": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (node_memory_Active_bytes - node_memory_Active_file_bytes) / node_memory_MemTotal_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"the page cache beside memory that is not listed": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * (node_memory_AnonPages_bytes + node_memory_Mapped_bytes) / node_memory_MemTotal_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"a container's working set, as a share": {query: prometheus.Query{ID: "memory_percent", Unit: "%", Expression: `100 * container_memory_working_set_bytes / container_spec_memory_limit_bytes`}, dimensions: map[string]string{"instance": "a", "pod": "b"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"shipped for one host": {query: prometheus.Query{ID: "host_memory_percent", Unit: "%", Expression: `100 * (1 - sum by (instance) (node_memory_MemAvailable_bytes) / sum by (instance) (node_memory_MemTotal_bytes))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"shipped ID averaged over hosts inside 1 - x": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[2m])))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"the busiest processor inside 1 - x": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `100 * (1 - min(rate(node_cpu_seconds_total{mode="idle"}[2m])))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"the idlest processor inside 1 - x": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `100 * (1 - max(rate(node_cpu_seconds_total{mode="idle"}[2m])))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"a host's disks averaged": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * avg by (instance) (rate(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"one disk of a host": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * avg by (instance, device) (rate(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"instance": "a:9100", "device": "sda"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"one disk name over hosts": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * avg by (device) (rate(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"device": "sda"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"shipped ID now returning what is free": {query: prometheus.Query{ID: "host_memory_percent", Unit: "bytes", Expression: `sum(node_memory_MemAvailable_bytes)`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.LowerIsWorse, Bound: declared(0), Unit: "bytes", Source: typed, Summed: true}},
		"shipped ID on another metric": {query: prometheus.Query{ID: "http_request_rate", Unit: "bytes", Expression: `avg(jvm_memory_used_bytes)`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Unit: "bytes", Source: typed, LimitedBy: "prometheus_metric/jvm_memory_max_bytes", Blended: true}},
		"scaled": {query: prometheus.Query{ID: "cache", Expression: `max(vllm:kv_cache_usage_perc) * 100`},
			want: signatures.Semantics{Kind: signatures.KindKVCache, Polarity: signatures.HigherIsWorse, Bound: declared(100), Source: typed}},
		"the share of KV cache blocks in use": {query: prometheus.Query{ID: "trtllm_kv_cache_usage", Unit: "percent", Expression: `avg by (model, pod) (nv_trt_llm_kv_cache_block_metrics{kv_cache_block_type="fraction"}) * 100`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Kind: signatures.KindKVCache, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "percent", Source: typed, Blended: true}},
		"one engine's share of KV cache": {query: prometheus.Query{ID: "cache", Unit: "ratio", Expression: `avg by (engine, pod) (vllm:kv_cache_usage_perc)`}, dimensions: map[string]string{"pod": "a", "engine": "0"},
			want: signatures.Semantics{Kind: signatures.KindKVCache, Polarity: signatures.HigherIsWorse, Bound: declared(1), Unit: "ratio", Source: typed}},
		"a pod's containers throttled, as it was shipped": {query: prometheus.Query{ID: "pod_cpu_throttled_percent", Unit: "%", Expression: `100 * sum by (namespace, pod) (rate(container_cpu_cfs_throttled_periods_total[2m])) / sum by (namespace, pod) (rate(container_cpu_cfs_periods_total[2m]))`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Kind: signatures.KindCPUThrottle, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"a pod's most throttled container": {query: prometheus.Query{ID: "pod_cpu_throttled_percent", Unit: "%", Expression: `100 * max by (namespace, pod) (rate(container_cpu_cfs_throttled_periods_total[2m]) / rate(container_cpu_cfs_periods_total[2m]))`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Kind: signatures.KindCPUThrottle, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"one container throttled": {query: prometheus.Query{ID: "pod_cpu_throttled_percent", Unit: "%", Expression: `100 * sum by (pod, container) (rate(container_cpu_cfs_throttled_periods_total[2m])) / sum by (pod, container) (rate(container_cpu_cfs_periods_total[2m]))`}, dimensions: map[string]string{"pod": "a", "container": "app"},
			want: signatures.Semantics{Kind: signatures.KindCPUThrottle, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"a pod's containers' memory averaged": {query: prometheus.Query{ID: "memory", Unit: "bytes", Expression: `avg by (pod) (container_memory_working_set_bytes)`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Unit: "bytes", Source: typed, LimitedBy: "prometheus_metric/container_spec_memory_limit_bytes", Blended: true}},
		"a container's memory averaged": {query: prometheus.Query{ID: "memory", Unit: "bytes", Expression: `avg by (pod, container) (container_memory_working_set_bytes)`}, dimensions: map[string]string{"pod": "a", "container": "app"},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Unit: "bytes", Source: typed, LimitedBy: "prometheus_metric/container_spec_memory_limit_bytes"}},
		"the busiest host": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `max(100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[2m]))))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"the idlest host": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `min(100 * (1 - avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[2m]))))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"the host whose disks are busiest": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * max(avg by (instance) (rate(node_disk_io_time_seconds_total[2m])))`},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"the fullest host": {query: prometheus.Query{ID: "host_memory_percent", Unit: "%", Expression: `100 * max(1 - sum by (instance) (node_memory_MemAvailable_bytes) / sum by (instance) (node_memory_MemTotal_bytes))`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed}},
		"KV cache blocks free": {query: prometheus.Query{ID: "trtllm_kv_cache_usage", Unit: "blocks", Expression: `max by (pod) (nv_trt_llm_kv_cache_block_metrics{kv_cache_block_type="free"})`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Kind: signatures.KindKVCache, Polarity: signatures.LowerIsWorse, Bound: declared(0), Unit: "blocks", Source: typed, Blended: true}},
		"KV cache shares and counts together": {query: prometheus.Query{ID: "trtllm_kv_cache_usage", Unit: "percent", Expression: `avg by (model, pod) (nv_trt_llm_kv_cache_block_metrics) * 100`}, dimensions: map[string]string{"pod": "a"},
			want: signatures.Semantics{Polarity: signatures.Neutral, Unit: "percent", Source: typed}, role: rca.RoleContext},
		"summed": {query: prometheus.Query{ID: "cache", Expression: `sum(vllm:kv_cache_usage_perc)`},
			want: signatures.Semantics{Kind: signatures.KindKVCache, Polarity: signatures.HigherIsWorse, Source: typed, Summed: true}},
		"shipped ID now summed": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * sum by (instance) (rate(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed, Summed: true}},
		"shipped ID now summed, or nothing": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * sum by (instance) (rate(node_disk_io_time_seconds_total[2m])) or vector(0)`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed, Summed: true}},
		"shipped ID now a share of 1": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `max by (instance) (rate(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed}},
		"shipped ID now an increase": {query: prometheus.Query{ID: "host_disk_busy_percent", Unit: "%", Expression: `100 * max by (instance) (increase(node_disk_io_time_seconds_total[2m]))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindDiskBusy, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed}},
		"shipped ID now ratios summed": {query: prometheus.Query{ID: "tomcat_threads_busy_percent", Unit: "%", Expression: `100 * sum(tomcat_threads_busy_threads / tomcat_threads_config_max_threads)`},
			want: signatures.Semantics{Kind: signatures.KindThreads, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed, Summed: true}},
		"a limit": {query: prometheus.Query{ID: "memory_limit", Expression: `max(container_spec_memory_limit_bytes)`},
			want: signatures.Semantics{Polarity: signatures.Neutral, Unit: "", Source: typed, Metric: "prometheus_metric/container_spec_memory_limit_bytes"}, role: rca.RoleContext},
		"a limit in other units": {query: prometheus.Query{ID: "memory_limit", Expression: `max(container_spec_memory_limit_bytes) / 1024`},
			want: signatures.Semantics{Polarity: signatures.Neutral, Source: typed}, role: rca.RoleContext},
		"several pools summed": {query: prometheus.Query{ID: "pools", Expression: `sum(hikaricp_connections_active)`},
			want: signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.HigherIsWorse, Source: typed, Summed: true}},
		"requests": {query: prometheus.Query{ID: "traffic", Expression: `sum(rate(http_requests_total[1m]))`},
			want: signatures.Semantics{Kind: signatures.KindThroughput, Polarity: signatures.LowerIsWorse, Source: typed, Summed: true}, role: rca.RoleContext},
		"idle by selector": {query: prometheus.Query{ID: "spare", Expression: `avg(rate(node_cpu_seconds_total{mode="idle"}[1m]))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.LowerIsWorse, Bound: declared(0), Source: typed, Blended: true}},
		"a host's idle processors": {query: prometheus.Query{ID: "spare", Expression: `avg by (instance) (rate(node_cpu_seconds_total{mode="idle"}[1m]))`}, dimensions: map[string]string{"instance": "a:9100"},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.LowerIsWorse, Bound: declared(0), Source: typed}},
		"pools averaged": {query: prometheus.Query{ID: "pools", Expression: `avg(hikaricp_connections_active)`},
			want: signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.HigherIsWorse, Source: typed, LimitedBy: "prometheus_metric/hikaricp_connections_max", Blended: true}},
		"the fullest pool": {query: prometheus.Query{ID: "pools", Expression: `max(hikaricp_connections_active)`},
			want: signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.HigherIsWorse, Source: typed, LimitedBy: "prometheus_metric/hikaricp_connections_max"}},
		"one pod's pools averaged": {query: prometheus.Query{ID: "pools", Expression: `avg(hikaricp_connections_active{pod="a"})`},
			want: signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.HigherIsWorse, Source: typed, LimitedBy: "prometheus_metric/hikaricp_connections_max", Blended: true}},
		"one pool of one pod": {query: prometheus.Query{ID: "pools", Expression: `avg(hikaricp_connections_active{pod="a",pool="main"})`},
			want: signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.HigherIsWorse, Source: typed, LimitedBy: "prometheus_metric/hikaricp_connections_max"}},
		"idle by label": {query: prometheus.Query{ID: "cpu_time", Expression: `avg by (mode) (rate(node_cpu_seconds_total[1m]))`}, dimensions: map[string]string{"mode": "idle"},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.LowerIsWorse, Bound: declared(0), Source: typed, Blended: true}},
		"busy by label": {query: prometheus.Query{ID: "cpu_time", Expression: `avg by (mode) (rate(node_cpu_seconds_total[1m]))`}, dimensions: map[string]string{"mode": "user"},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Source: typed, Blended: true}},
		"inverted falls back to the name": {query: prometheus.Query{ID: "cpu_busy", Expression: `1 - avg(rate(node_cpu_seconds_total{mode="idle"}[1m]))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Source: keyword}},
		"shipped ID now a free ratio": {query: prometheus.Query{ID: "host_memory_percent", Unit: "%", Expression: `100 * sum(node_memory_MemAvailable_bytes) / sum(node_memory_MemTotal_bytes)`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.LowerIsWorse, Unit: "%", Source: typed, Blended: true}},
		"shipped ID now a miss ratio": {query: prometheus.Query{ID: "redis_cache_hit_percent", Unit: "%", Expression: `100 * sum(rate(redis_keyspace_misses_total[2m])) / (sum(rate(redis_keyspace_hits_total[2m])) + sum(rate(redis_keyspace_misses_total[2m])))`},
			want: signatures.Semantics{Kind: signatures.KindCacheHit, Polarity: signatures.HigherIsWorse, Unit: "%", Source: typed, Blended: true}},
		"shipped ID by busy modes": {query: prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `100 * sum(rate(node_cpu_seconds_total{mode!="idle"}[2m])) / sum(rate(node_cpu_seconds_total[2m]))`},
			want: signatures.Semantics{Kind: signatures.KindCPU, Polarity: signatures.HigherIsWorse, Bound: declared(100), Unit: "%", Source: typed, Blended: true}},
		"shipped ID that no longer says": {query: prometheus.Query{ID: "host_memory_percent", Unit: "%", Expression: `100 * deriv(node_memory_MemAvailable_bytes[5m])`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.LowerIsWorse, Source: keyword}},
		"nodes not ready": {query: prometheus.Query{ID: "bad_nodes", Expression: `sum by (node) (kube_node_status_condition{condition="Ready",status!="true"})`},
			want: signatures.Semantics{Kind: signatures.KindNodeCondition, Polarity: signatures.HigherIsWorse, Source: typed, Summed: true}},
		"unlisted metric's own name": {query: prometheus.Query{ID: "q7", Expression: `avg(cart_heap_free_bytes)`},
			want: signatures.Semantics{Kind: signatures.KindMemory, Polarity: signatures.LowerIsWorse, Source: keyword}},
		"nothing known": {query: prometheus.Query{ID: "orders", Expression: `avg(orders_open)`}},
	} {
		got, role, m := promSemantics(tc.query, tc.dimensions)
		if got != tc.want || role != tc.role {
			t.Errorf("%s: %+v role %q, want %+v role %q", name, got, role, tc.want, tc.role)
		}
		if named := limitationCodes(m.limitations()) == limitationMetricSemanticsKeywordOnly; named != (tc.want.Source == keyword) {
			t.Errorf("%s: limitations %v", name, m.limitations())
		}
	}
}

func TestRCAMetricSemanticsOfSelectors(t *testing.T) {
	m := newRCAMetricSemantics(&RunArchiveManifest{}, nil)
	read := func(name, selector, unit string) (signatures.Semantics, string) {
		return m.provider(analysis.MetricPoint{Source: "dt", MetricName: name, Unit: unit, Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, MetricID: "metrics:0a1b", CatalogPath: selector, Statistic: "avg"}})
	}
	if s, _ := read("spare", "builtin:host.cpu.idle:avg", "percent"); s.Kind != signatures.KindCPU || s.Polarity != signatures.LowerIsWorse || s.Bound.Source == "" {
		t.Errorf("idle: %+v", s)
	}
	if s, role := read("cpu_and_all", "builtin:service.response.time:avg", "ms"); s.Kind != signatures.KindLatency || role != rca.RoleContext {
		t.Errorf("latency: %+v %q", s, role)
	}
	if s, _ := read("m", "builtin:host.cpu.usage:avg", "%"); s.Bound != (signatures.Bound{Value: 100, Source: signatures.BoundDeclared}) {
		t.Errorf("bound: %+v", s)
	}
	for selector, blended := range map[string]bool{
		"builtin:host.cpu.usage:avg":               false,
		"builtin:host.cpu.usage:splitBy():avg":     true,
		"builtin:host.cpu.usage:splitBy():max":     false,
		"builtin:host.cpu.usage:splitBy():min":     true,
		"builtin:host.mem.avail.pct:splitBy():min": false,
		"builtin:host.mem.avail.pct:splitBy():max": true,
	} {
		point := analysis.MetricPoint{Source: "dt", MetricName: "m", Unit: "percent", Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, CatalogPath: selector, Statistic: selector[strings.LastIndex(selector, ":")+1:]}}
		if s, _ := m.provider(point); s.Blended != blended {
			t.Errorf("%s: %+v", selector, s)
		}
		point.Dimensions = map[string]string{"dt.entity.host": "HOST-1"}
		if s, _ := m.provider(point); s.Blended {
			t.Errorf("%s of one host: %+v", selector, s)
		}
	}
	for selector, blended := range map[string]bool{
		`builtin:host.disk.utilTime:splitBy("dt.entity.host"):avg`:                       true,
		`builtin:host.disk.utilTime:splitBy("dt.entity.host","dt.entity.disk"):avg`:      false,
		`builtin:host.disk.utilTime:filter(eq("dt.entity.host","HOST-1")):splitBy():avg`: true,
		`builtin:host.cpu.usage:filter(eq("dt.entity.host","HOST-1")):splitBy():avg`:     false,
		`builtin:host.disk.utilTime:splitBy("dt.entity.host"):max`:                       false,
		`builtin:host.disk.utilTime:avg`:                                                 false,
	} {
		dimensions := map[string]string{}
		if strings.Contains(selector, `splitBy("dt.entity.host"`) {
			dimensions["dt.entity.host"] = "HOST-1"
		}
		if strings.Contains(selector, "dt.entity.disk") {
			dimensions["dt.entity.disk"] = "DISK-1"
		}
		point := analysis.MetricPoint{Source: "dt", MetricName: "m", Unit: "percent", Dimensions: dimensions, Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, CatalogPath: selector, Statistic: selector[strings.LastIndex(selector, ":")+1:]}}
		if s, _ := m.provider(point); s.Blended != blended || s.Bound.Value != 100 {
			t.Errorf("%s: %+v", selector, s)
		}
	}
	// A host's or a pod's containers each have their own limit, so their average is of several.
	for _, kind := range []string{"memory", "cpu"} {
		for by, blended := range map[string]bool{"dt.entity.host": true, "dt.entity.cloud_application_instance": true, "dt.entity.container_group_instance": false} {
			for statistic, several := range map[string]bool{"avg": blended, "max": false} {
				selector := "builtin:containers." + kind + ".usagePercent"
				dimensions := map[string]string{by: "ENTITY-1"}
				point := analysis.MetricPoint{Source: "dt", MetricName: "m", Unit: "percent", Dimensions: dimensions, Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderDynatrace, CatalogPath: selector + `:splitBy("` + by + `"):` + statistic, Statistic: statistic}}
				if s, _ := m.provider(point); s.Blended != several || s.Source != signatures.SourceTyped {
					t.Errorf("containers' %s, %s by %s: %+v", kind, statistic, by, s)
				}
				if s, _ := m.imported("prod", selector, "percent", map[string]string{by: "ENTITY-1", "statistic": statistic}); s.Blended != several || s.Source != signatures.SourceTyped {
					t.Errorf("imported containers' %s, %s by %s: %+v", kind, statistic, by, s)
				}
			}
		}
	}
	if s, _ := read("elasticsearch.node.cpu_percent", "", "percent"); s.Kind != signatures.KindCPU || s.Bound.Value != 100 || s.Source != signatures.SourceTyped {
		t.Errorf("Elasticsearch: %+v", s)
	}
	if s, _ := read("m", "builtin:host.cpu.usage:avg:toUnit(Percent,Ratio)", "ratio"); s.Kind != signatures.KindCPU || s.Bound.Source != "" {
		t.Errorf("converted: %+v", s)
	}
	if s, _ := read("m", "ext:cart.heap.free:avg", "bytes"); s.Kind != signatures.KindMemory || s.Polarity != signatures.LowerIsWorse || s.Source != signatures.SourceKeyword {
		t.Errorf("unlisted: %+v", s)
	}
	if s, _ := m.imported("prod", "node_memory_MemAvailable_bytes", "bytes", nil); s.Source != signatures.SourceTyped || s.Polarity != signatures.LowerIsWorse {
		t.Errorf("imported: %+v", s)
	}
	for _, idle := range []struct{ metric, label, value string }{
		{"node_cpu_seconds_total", "mode", "idle"},
		{"kube_node_status_condition", "condition", "Ready"},
		{"system.memory.usage", "system.memory.state", "free"},
	} {
		if s, _ := m.imported("prod", idle.metric, "", map[string]string{idle.label: idle.value}); s.Source != signatures.SourceTyped || s.Polarity != signatures.LowerIsWorse {
			t.Errorf("an imported %s{%s=%q}: %+v", idle.metric, idle.label, idle.value, s)
		}
	}
	if s, _ := m.imported("prod", "FreeableMemory", "bytes", nil); s.Source != signatures.SourceTyped || s.Polarity != signatures.LowerIsWorse {
		t.Errorf("imported from a cloud: %+v", s)
	}
	for metric, bounded := range map[string]map[string]bool{"CPUUtilization": {"": false, "percent": true}, "cpu_percent": {"": false, "percent": false}} {
		for unit, want := range bounded {
			if s, _ := m.imported("prod", metric, unit, nil); s.Kind != signatures.KindCPU || (s.Bound.Source != "") != want {
				t.Errorf("imported %s in %q: %+v", metric, unit, s)
			}
		}
	}
}

// An imported cloud or Dynatrace average that names no instance may be a group's.
func TestRCAImportedAveragesMayStandForSeveral(t *testing.T) {
	m := newRCAMetricSemantics(&RunArchiveManifest{}, nil)
	for name, tc := range map[string]struct {
		metric, unit string
		dimensions   map[string]string
		blended      bool
		summed       bool
	}{
		"a group's":                {"CPUUtilization", "percent", map[string]string{"AutoScalingGroupName": "web"}, true, false},
		"no labels":                {"CPUUtilization", "percent", nil, true, false},
		"one instance's":           {"CPUUtilization", "percent", map[string]string{"InstanceId": "i-1", "statistic": "Average"}, false, false},
		"the group's busiest":      {"CPUUtilization", "percent", map[string]string{"statistic": "Maximum"}, false, false},
		"the group's idlest":       {"CPUUtilization", "percent", map[string]string{"statistic": "Minimum"}, true, false},
		"the group's added up":     {"CPUUtilization", "percent", map[string]string{"statistic": "Sum"}, false, true},
		"most memory left":         {"FreeableMemory", "bytes", map[string]string{"statistic": "Maximum"}, true, false},
		"least memory left":        {"FreeableMemory", "bytes", map[string]string{"statistic": "Minimum"}, false, false},
		"Azure":                    {"Percentage CPU", "percent", nil, true, false},
		"every host of Dynatrace":  {"builtin:host.cpu.usage", "percent", nil, true, false},
		"one host of Dynatrace":    {"builtin:host.cpu.usage", "percent", map[string]string{"dt.entity.host": "HOST-1"}, false, false},
		"one host's ten disks":     {"builtin:host.disk.utilTime", "percent", map[string]string{"dt.entity.host": "HOST-1"}, true, false},
		"one disk":                 {"builtin:host.disk.utilTime", "percent", map[string]string{"dt.entity.host": "HOST-1", "dt.entity.disk": "DISK-1"}, false, false},
		"a group of hosts":         {"builtin:host.cpu.usage", "percent", map[string]string{"dt.entity.host_group": "HOST_GROUP-1"}, true, false},
		"a scraped metric, itself": {"DCGM_FI_DEV_GPU_UTIL", "percent", nil, false, false},
	} {
		s, _ := m.imported("prod", tc.metric, tc.unit, tc.dimensions)
		if s.Source != signatures.SourceTyped || s.Blended != tc.blended || s.Summed != tc.summed || tc.summed && s.Bound.Source != "" {
			t.Errorf("%s: %+v", name, s)
		}
		// An operator's decision says what it measures, not of how many.
		polarity := signatures.HigherIsWorse
		if tc.metric == "FreeableMemory" {
			polarity = signatures.LowerIsWorse
		}
		kind := signatures.KindCPU
		if strings.Contains(tc.metric, "disk") {
			kind = signatures.KindDiskBusy
		}
		decided := newRCAMetricSemantics(&RunArchiveManifest{}, []rcaMetricKind{{ID: "a", rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: "prod", Metric: tc.metric, Kind: kind, Polarity: polarity}}})
		if s, _ := decided.imported("prod", tc.metric, tc.unit, tc.dimensions); s.Source != signatures.SourceOverride || s.Blended != tc.blended || s.Summed != tc.summed || tc.summed && s.Bound.Source != "" {
			t.Errorf("a decision on %s: %+v", name, s)
		}
	}
	// So does one on a cloud's metric that is not listed, and on no other's.
	for label, want := range map[string]bool{"period_seconds": true, "host": false} {
		m := newRCAMetricSemantics(&RunArchiveManifest{}, []rcaMetricKind{{ID: "a", rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: "prod", Metric: "BusyShare", Kind: signatures.KindCPU}}})
		if s, _ := m.imported("prod", "BusyShare", "percent", map[string]string{"statistic": "Average", label: "60"}); s.Blended != want {
			t.Errorf("%s: %+v", label, s)
		}
	}
}

// An imported series that is not read has the role it would have had, and
// says nothing of how its metric was read.
func TestRCAImportedRoleOfAnUnreadSeriesIsTheReadOnes(t *testing.T) {
	decision := func(id, metric, kind string) rcaMetricKind {
		return rcaMetricKind{ID: id, rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: "prom", Metric: metric, Kind: kind}}
	}
	decisions := []rcaMetricKind{decision("a", "foo_total", "none"), decision("b", "foo_total", signatures.KindCPU), decision("c", "bar", signatures.KindLatency),
		decision("d", "builtin:service.response.time", signatures.KindCPU)}
	for _, c := range []struct{ source, metric, role string }{
		{"prom", "foo_total", rca.RoleContext},
		{"prom", "bar", rca.RoleContext},
		{"prom", "builtin:service.response.time", ""},
		{"other", "builtin:service.response.time", rca.RoleContext},
		{"other", "foo_total", ""},
		{"other", "cart_cpu_usage", ""},
	} {
		m := newRCAMetricSemantics(&RunArchiveManifest{}, decisions)
		role := m.importedRole(c.source, c.metric, nil)
		for _, l := range m.limitations() {
			if l.Code != limitationMetricSemanticsUnmatched || strings.Contains(l.Detail, c.source+"/"+c.metric) {
				t.Errorf("%s/%s: %+v", c.source, c.metric, l)
			}
		}
		if _, read := m.imported(c.source, c.metric, "", nil); role != c.role || read != c.role {
			t.Errorf("%s/%s: unread %q, read %q, want %q", c.source, c.metric, role, read, c.role)
		}
	}
}

// A decision nothing in the run is about is named, with why when that is known.
func TestRCAMetricDecisionsThatMatchNothingAreNamed(t *testing.T) {
	decide := func(id, source, metric string) rcaMetricKind {
		return rcaMetricKind{ID: id, rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: source, Metric: metric, Kind: signatures.KindPool}}
	}
	query := prometheus.Query{ID: "pool_busy", Name: "Pool in use", Unit: "%", Expression: "avg(x)"}
	manifest := &RunArchiveManifest{MonitorCoverage: []RunMonitorCoverage{{SourceID: "prom", PrometheusSelection: &prometheus.Selection{Queries: []prometheus.Query{query}}}}}
	m := newRCAMetricSemantics(manifest, []rcaMetricKind{decide("a", "prom", "Pool in use"), decide("b", "prom", "pool_busy"), decide("c", "prom", "gone"), decide("d", "other", "x"), decide("e", "csv", "unread"), decide("f", "agent", "heap")})
	m.provider(analysis.MetricPoint{Source: "prom", MetricName: "Pool in use", Unit: "%", Provider: &analysis.ProviderMeasurement{QueryID: "pool_busy"}})
	m.importedRole("csv", "unread", nil)
	m.collected(packGoRuntime, analysis.MetricPoint{Source: "agent", MetricName: "heap"})
	limitations := m.limitations()
	want := "no series of this run is of the metrics these decisions name: other/x (nothing of this source was read), prom/gone, prom/pool_busy (the ID of a query whose metric is Pool in use); a decision is found by the source and the metric name that the run recorded"
	if len(limitations) != 1 || limitations[0].Code != limitationMetricSemanticsUnmatched || limitations[0].Detail != want {
		t.Fatalf("%+v", limitations)
	}
}

func TestRCAMetricKindDecisionsComeFirst(t *testing.T) {
	bound := 40.0
	decision := func(id string, kind rcaMetricKindDefinition) rcaMetricKind {
		kind.SourceID, kind.Metric = "prom", "host_cpu_percent"
		return rcaMetricKind{ID: id, Revision: 1, rcaMetricKindDefinition: kind}
	}
	shipped := prometheus.Query{ID: "host_cpu_percent", Unit: "%", Expression: `100 * (1 - avg(rate(node_cpu_seconds_total{mode="idle"}[2m])))`}
	got, role, m := promSemantics(shipped, nil, decision("a", rcaMetricKindDefinition{Kind: signatures.KindPool, Polarity: signatures.LowerIsWorse, Bound: &bound, Unit: "percent"}), decision("b", rcaMetricKindDefinition{Kind: signatures.KindGC}))
	want := signatures.Semantics{Kind: signatures.KindPool, Polarity: signatures.LowerIsWorse, Bound: signatures.Bound{Value: 40, Source: signatures.BoundOperator}, Unit: "%", Source: signatures.SourceOverride, Blended: true}
	if got != want || role != "" || limitationCodes(m.limitations()) != limitationMetricSemanticsOverrideConflict || !strings.Contains(m.limitations()[0].Detail, "prom/host_cpu_percent") {
		t.Fatalf("%+v %q %v", got, role, m.limitations())
	}
	// More replicas and fewer are causes of their own, so no way of them is the worse.
	for _, kind := range []string{signatures.KindReplicasReady, signatures.KindReplicasDesired} {
		for polarity, said := range map[string]string{signatures.LowerIsWorse: limitationMetricSemanticsPolarityUnused, signatures.HigherIsWorse: "", "": ""} {
			got, _, m := promSemantics(shipped, nil, decision("a", rcaMetricKindDefinition{Kind: kind, Polarity: polarity}))
			if got.Kind != kind || got.Polarity != signatures.HigherIsWorse || limitationCodes(m.limitations()) != said {
				t.Errorf("%s, %q: %+v %v", kind, polarity, got, m.limitations())
			}
		}
	}
	if got, role, _ := promSemantics(shipped, nil, decision("a", rcaMetricKindDefinition{Kind: metricsemantics.KindNone})); got.Kind != "" || got.Source != signatures.SourceOverride || role != rca.RoleContext {
		t.Fatalf("none: %+v %q", got, role)
	}
	if got, _, _ := promSemantics(shipped, nil, decision("a", rcaMetricKindDefinition{Kind: signatures.KindCPU, Bound: &bound, Unit: "cores"})); got.Bound.Source == signatures.BoundOperator {
		t.Fatalf("a bound in another unit: %+v", got)
	}
	// A decided limit in another unit is not used, is said not to be, and does
	// not take the limit the metric is declared with.
	cpu := func(bound float64, unit string) (signatures.Bound, []rca.Limitation) {
		got, _, m := promSemantics(shipped, nil, decision("a", rcaMetricKindDefinition{Kind: signatures.KindCPU, Bound: &bound, Unit: unit}))
		return got.Bound, m.limitations()
	}
	if got, said := cpu(0.9, "ratio"); got != (signatures.Bound{Value: 100, Source: signatures.BoundDeclared}) || limitationCodes(said) != limitationMetricSemanticsBoundUnit ||
		!strings.Contains(said[0].Detail, "prom/host_cpu_percent (limit in ratio, metric in %)") {
		t.Fatalf("a limit in another unit: %+v %v", got, said)
	}
	for _, unit := range []string{"", "%", "percent"} {
		if got, said := cpu(90, unit); got != (signatures.Bound{Value: 90, Source: signatures.BoundOperator}) || len(said) != 0 {
			t.Fatalf("a limit in %q: %+v %v", unit, got, said)
		}
	}
	// What a value stands for is read from the query, whatever it is decided to
	// measure and whether or not the metric is known.
	for expression, want := range map[string][2]bool{
		`avg(myapp_pool_busy_percent)`:            {false, true},
		`100 * (1 - avg(myapp_pool_free_ratio))`:  {false, true},
		`max(myapp_pool_busy_percent)`:            {false, false},
		`100 * (1 - min(myapp_pool_free_ratio))`:  {false, false},
		`sum(myapp_pool_busy_percent)`:            {true, false},
		`myapp_pool_busy_percent`:                 {false, false},
		`avg by (pod, pool) (myapp_pool_percent)`: {false, false},
	} {
		dimensions := map[string]string{}
		if strings.Contains(expression, "by (pod, pool)") {
			dimensions = map[string]string{"pod": "a", "pool": "main"}
		}
		got, _, _ := promSemantics(prometheus.Query{ID: "mine", Unit: "%", Expression: expression}, dimensions,
			rcaMetricKind{ID: "a", rcaMetricKindDefinition: rcaMetricKindDefinition{SourceID: "prom", Metric: "mine", Kind: signatures.KindPool, Bound: &bound}})
		if got.Bound.Value != bound || [2]bool{got.Summed, got.Blended} != want {
			t.Errorf("a decision on %s: %+v", expression, got)
		}
	}
	// A decision keeps the limit of what it only confirms, and a metric that is
	// a limit stays one.
	of := func(metric string, kind rcaMetricKindDefinition) rcaMetricKind {
		kind.SourceID, kind.Metric = "prom", metric
		return rcaMetricKind{ID: "a", Revision: 1, rcaMetricKindDefinition: kind}
	}
	pool, size := prometheus.Query{ID: "pool", Expression: `hikaricp_connections_active`}, prometheus.Query{ID: "size", Expression: `hikaricp_connections_max`}
	if got, _, _ := promSemantics(pool, nil, of("pool", rcaMetricKindDefinition{Kind: signatures.KindPool})); got.LimitedBy != "prometheus_metric/hikaricp_connections_max" || got.Source != signatures.SourceOverride {
		t.Fatalf("confirmed: %+v", got)
	}
	if got, _, _ := promSemantics(pool, nil, of("pool", rcaMetricKindDefinition{Kind: signatures.KindPool, Bound: &bound})); got.LimitedBy != "" || got.Bound.Value != bound {
		t.Fatalf("with a bound of its own: %+v", got)
	}
	if got, _, _ := promSemantics(pool, nil, of("pool", rcaMetricKindDefinition{Kind: signatures.KindThreads})); got.LimitedBy != "" {
		t.Fatalf("called something else: %+v", got)
	}
	if got, _, _ := promSemantics(size, nil, of("size", rcaMetricKindDefinition{Kind: metricsemantics.KindNone})); got.Metric != "prometheus_metric/hikaricp_connections_max" || got.Kind != "" {
		t.Fatalf("a limit called nothing: %+v", got)
	}
	// A repeated decision no series was read by is no conflict of this run.
	other := decision("c", rcaMetricKindDefinition{Kind: signatures.KindGC})
	other.Metric = "elsewhere"
	again := other
	again.ID = "d"
	if _, _, m := promSemantics(shipped, nil, other, again); limitationCodes(m.limitations()) != limitationMetricSemanticsUnmatched {
		t.Fatalf("%v", m.limitations())
	}
}

func TestRCAMetricKindDefinitionsAreValidatedAndGated(t *testing.T) {
	server := rcaGraphServer(t)
	path := "/api/v1/analysis/rca-metric-kinds?project_id=" + storage.DefaultProjectID
	for name, definition := range map[string]map[string]any{
		"unknown kind":     {"source_id": "prom", "metric": "m", "kind": "magic"},
		"engine's kind":    {"source_id": "prom", "metric": "m", "kind": signatures.KindDownstreamLatency},
		"no source":        {"metric": "m", "kind": "cpu"},
		"no metric":        {"source_id": "prom", "kind": "cpu"},
		"bad polarity":     {"source_id": "prom", "metric": "m", "kind": "cpu", "polarity": "neutral"},
		"negative bound":   {"source_id": "prom", "metric": "m", "kind": "cpu", "bound": -1},
		"none with bound":  {"source_id": "prom", "metric": "m", "kind": "none", "bound": 1},
		"fewer replicas":   {"source_id": "prom", "metric": "m", "kind": signatures.KindReplicasReady, "polarity": signatures.LowerIsWorse},
		"unknown field":    {"source_id": "prom", "metric": "m", "kind": "cpu", "extra": true},
		"a mapping's body": {"dependency": "x", "provider": monitorprovider.ProviderDynatrace, "entity_id": "E", "decision": rca.MappingApproved},
	} {
		if reply := timeslotRequest(t, server, http.MethodPost, path, map[string]any{"name": name, "definition": definition}); reply.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, reply.Code, reply.Body.String())
		}
	}
	saved := timeslotRequest(t, server, http.MethodPost, path, map[string]any{"name": "ok", "definition": map[string]any{"source_id": "prom", "metric": "m", "kind": "cpu"}})
	var definition storage.AnalysisDefinition
	if saved.Code != http.StatusOK || json.Unmarshal(saved.Body.Bytes(), &definition) != nil || definition.Kind != storage.AnalysisDefinitionKindRCAMetricKind {
		t.Fatalf("%d %s", saved.Code, saved.Body.String())
	}
	// A metric has one decision: a second would have no effect.
	if reply := timeslotRequest(t, server, http.MethodPost, path, map[string]any{"name": "again", "definition": map[string]any{"source_id": "prom", "metric": "m", "kind": "memory"}}); reply.Code != http.StatusConflict || !strings.Contains(reply.Body.String(), definition.ID) {
		t.Fatalf("a second decision: %d %s", reply.Code, reply.Body.String())
	}
	// A decision of one kind is not another kind's.
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/analysis/rca-mappings/"+definition.ID+"?project_id="+storage.DefaultProjectID, nil); reply.Code != http.StatusNotFound {
		t.Fatalf("read as a mapping: %d", reply.Code)
	}
	t.Setenv("APEXLOAD_RCA_V2_PROJECTS", "")
	if reply := timeslotRequest(t, server, http.MethodGet, path, nil); reply.Code != http.StatusConflict {
		t.Fatalf("gate off: %d", reply.Code)
	}
}

// Memory available on the host supports pressure as it falls and not as it
// rises, whatever its query is called; an operator's decision then changes the
// answer to the same request.
func TestRCAMetricSemanticsDecideTheHypothesis(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after float64
		pressure      bool
	}{{"falling", 8e9, 1e9, true}, {"rising", 1e9, 8e9, false}} {
		t.Run(tc.name, func(t *testing.T) {
			server := rcaGraphServer(t)
			store := server.store.(*storage.SQLiteStore)
			record := exemplarArchiveFixture(t, server, store, "rca-run", func(i int, tx *TransactionEvent) {
				tx.DurationMs = 100 + float64(i%7)
				if i >= 200 {
					tx.DurationMs = 400 + float64(i%7)
				}
			})
			query := prometheus.Query{ID: "spare", Name: "spare", Expression: `sum by (instance) (node_memory_MemAvailable_bytes)`, Unit: "bytes", Semantics: "gauge"}
			var points []analysis.MetricPoint
			for i := range 36 {
				value := tc.before
				if i >= 15 {
					value = tc.after
				}
				value += float64(i%3) * 1e7
				points = append(points, analysis.MetricPoint{Source: "prom", MetricName: "spare", Kind: analysis.KindGauge, Unit: "bytes", Quality: analysis.QualityValid,
					TimestampUTC: exemplarFixtureStart.Add(time.Duration(i) * 10 * time.Second), Value: &value,
					Provider: &analysis.ProviderMeasurement{Name: monitorprovider.ProviderPrometheus, Mode: "evaluation_point", QueryID: "spare", MetricID: "spare", Statistic: "gauge", EvaluationStepSeconds: 10}})
			}
			writeArchiveSidecar(t, record, "monitor_points.jsonl", points, func(m *RunArchiveManifest) {
				m.MonitorEvidenceFile = "monitor_points.jsonl"
				m.MonitorCoverage = []RunMonitorCoverage{{SourceID: "prom", PrometheusSelection: &prometheus.Selection{Queries: []prometheus.Query{query}}}}
			})
			t.Setenv("APEXLOAD_RCA_V2_PROJECTS", storage.DefaultProjectID)
			first := completedRCAAssessment(t, server, "rca-run", map[string]any{})
			if got := rcaHypothesis(first, "resource_pressure") != nil; got != tc.pressure || first.Inputs.MetricKinds != "" {
				t.Fatalf("pressure %v, want %v: %+v %+v", got, tc.pressure, first.Hypotheses, first.Limitations)
			}
			kind, polarity := metricsemantics.KindNone, ""
			if !tc.pressure {
				kind, polarity = signatures.KindMemory, signatures.HigherIsWorse
			}
			path := "/api/v1/analysis/rca-metric-kinds"
			project := "?project_id=" + storage.DefaultProjectID
			reply := timeslotRequest(t, server, http.MethodPost, path+project, map[string]any{"name": "spare", "definition": map[string]any{"source_id": "prom", "metric": "spare", "kind": kind, "polarity": polarity}})
			var saved storage.AnalysisDefinition
			if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &saved) != nil {
				t.Fatalf("%d %s", reply.Code, reply.Body.String())
			}
			second := completedRCAAssessment(t, server, "rca-run", map[string]any{})
			if got := rcaHypothesis(second, "resource_pressure") != nil; got == tc.pressure || second.Inputs.MetricKinds == "" || second.AnalysisID == first.AnalysisID {
				t.Fatalf("decided: pressure %v, inputs %+v, %+v", got, second.Inputs, second.Hypotheses)
			}
			// Withdrawn, the first answer stands again.
			if reply := timeslotRequest(t, server, http.MethodDelete, fmt.Sprintf("%s/%s%s&revision=%d", path, saved.ID, project, saved.Revision), nil); reply.Code >= 300 {
				t.Fatalf("delete: %d %s", reply.Code, reply.Body.String())
			}
			third := completedRCAAssessment(t, server, "rca-run", map[string]any{})
			if got := rcaHypothesis(third, "resource_pressure") != nil; got != tc.pressure || third.Inputs.MetricKinds != "" {
				t.Fatalf("withdrawn: pressure %v, inputs %+v", got, third.Inputs)
			}
		})
	}
}

// Every query the platform ships still says which way its metric moves it, so
// none is taken for an edit.
func TestRCAMetricSemanticsKeepShippedQueriesTyped(t *testing.T) {
	raw, err := os.ReadFile("../prometheus/testdata/dashboard-presets.json")
	if err != nil {
		t.Fatal(err)
	}
	var queries []prometheus.Query
	if err := json.Unmarshal(raw, &queries); err != nil {
		t.Fatal(err)
	}
	for _, pack := range prometheus.InferenceMetricPacks() {
		rendered, err := pack.BuildQueries(prometheus.PackRenderOptions{})
		if err != nil {
			t.Fatal(pack.ID, err)
		}
		queries = append(queries, rendered...)
	}
	for _, q := range queries {
		entry, ok := metricsemantics.Lookup(metricsemantics.PrometheusQuery, q.ID)
		if !ok {
			t.Errorf("%s is not in the table", q.ID)
			continue
		}
		if got, _, _ := promSemantics(q, nil); got.Kind != entry.Kind || got.Polarity != entry.Polarity || got.Source != signatures.SourceTyped {
			t.Errorf("%s reads %+v, declared %s %s", q.ID, got, entry.Kind, entry.Polarity)
		}
	}
}
