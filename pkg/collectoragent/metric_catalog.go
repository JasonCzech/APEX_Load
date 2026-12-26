package collectoragent

import "github.com/jasonczech/apexload/pkg/analysis"

// FixedPackMetrics lists, for every collector pack whose metric names are
// compiled in, each metric with the unit it arrives in after normalisation
// (for example mem_total_mb is reported in bytes). Metric SLA authoring reads
// it; TestFixedPackCatalogMatchesEmittedSamples keeps it in step with what
// the collector actually emits.
func FixedPackMetrics() map[string][]analysis.MetricSLACatalogEntry {
	return map[string][]analysis.MetricSLACatalogEntry{
		"linux-hosts": {
			{Metric: "load_avg_1m", Unit: "cores", DisplayName: "Load average (1 min)"},
			{Metric: "mem_available_mb", Unit: "bytes", DisplayName: "Available memory"},
			{Metric: "mem_total_mb", Unit: "bytes", DisplayName: "Total memory"},
		},
		"go-runtime": {
			{Metric: "go_sys_mb", Unit: "bytes", DisplayName: "Go runtime system memory"},
			{Metric: "goroutines", Unit: "count", DisplayName: "Goroutines"},
			{Metric: "heap_alloc_mb", Unit: "bytes", DisplayName: "Heap allocated"},
			{Metric: "num_cpu", Unit: "cores", DisplayName: "CPU cores"},
		},
		"ssh-linux": {
			{Metric: "system.load.15m", Unit: "ratio", DisplayName: "Load average (15 min)"},
			{Metric: "system.load.1m", Unit: "ratio", DisplayName: "Load average (1 min)"},
			{Metric: "system.load.5m", Unit: "ratio", DisplayName: "Load average (5 min)"},
			{Metric: "system.memory.available", Unit: "bytes", DisplayName: "Available memory"},
			{Metric: "system.memory.total", Unit: "bytes", DisplayName: "Total memory"},
			{Metric: "system.uptime", Unit: "ms", DisplayName: "Uptime"},
		},
	}
}

// DynamicMetricPacks are collector packs whose metric names depend on the
// monitored target, so SLAs on them are matched against reported evidence.
var DynamicMetricPacks = []string{"jmx", "jdbc", "prometheus", "otel-metrics", "cloudwatch", "azure-monitor", "kafka-offsets", "servicebus-runtime", "solace-semp", "ibmmq-queues"}
