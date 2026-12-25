package analysis

import (
	"strings"
	"testing"
	"time"
)

func validDeviceSLA() MetricSLA {
	return MetricSLA{ID: "no-crashes", Family: MetricSLAFamilyDevice, Metric: DeviceSLAMetricAppCrashes, Unit: "count", Statistic: "max", Comparator: "eq", Threshold: 0, Severity: "fail", Enabled: true}
}

func TestMetricSLADeviceFamilyValidates(t *testing.T) {
	for _, entry := range DeviceMetrics {
		sla := validDeviceSLA()
		sla.Metric, sla.Unit = entry.Metric, entry.Unit
		if err := sla.Validate(MetricSLAScopeSystemDefault); err != nil {
			t.Fatalf("%s: %v", entry.Metric, err)
		}
		if err := sla.Validate(MetricSLAScopeScenario); err != nil {
			t.Fatalf("%s as a scenario SLA: %v", entry.Metric, err)
		}
	}
	cases := []struct {
		name   string
		mutate func(*MetricSLA)
		want   string
	}{
		{name: "device label filter", mutate: func(s *MetricSLA) { s.Dimensions = map[string]string{DeviceMetricSLADimension: "pixel-7"} }},
		{name: "avg statistic", mutate: func(s *MetricSLA) { s.Statistic = "avg" }},
		{name: "unknown metric", mutate: func(s *MetricSLA) { s.Metric = "cpu_usage" }, want: "device metric"},
		{name: "wrong unit", mutate: func(s *MetricSLA) { s.Unit = "percent" }, want: "measured in count"},
		{name: "empty unit", mutate: func(s *MetricSLA) { s.Unit = "" }, want: "measured in count"},
		{name: "min statistic", mutate: func(s *MetricSLA) { s.Statistic = "min" }, want: "avg or max"},
		{name: "source", mutate: func(s *MetricSLA) { s.SourceID = "src" }, want: "cannot name a monitor source"},
		{name: "pack", mutate: func(s *MetricSLA) { s.Pack = "jmx" }, want: "cannot name a monitor source"},
		{name: "other dimension", mutate: func(s *MetricSLA) { s.Dimensions = map[string]string{"host": "a"} }, want: "device_label"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sla := validDeviceSLA()
			tc.mutate(&sla)
			err := sla.Validate(MetricSLAScopeScenario)
			if tc.want == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
	if err := ValidateMetricSLADefaults([]MetricSLA{validLatencySLA(), validMonitorSLA(), validDeviceSLA()}); err != nil {
		t.Fatalf("a device default sits beside the other families: %v", err)
	}
	// An SLA persisted before the device family keeps validating.
	if err := validMonitorSLA().Validate(MetricSLAScopeSystemDefault); err != nil {
		t.Fatal(err)
	}
	if !IsDeviceCounterMetric(DeviceSLAMetricAppCrashes) || !IsDeviceCounterMetric(DeviceSLAMetricAppNotResponding) || IsDeviceCounterMetric(DeviceSLAMetricMemPSS) {
		t.Fatal("only crashes and not-responding events are counters")
	}
}

func TestDeviceSLADefaultCoverageIsSixty(t *testing.T) {
	if got := MetricSLADefaultMinCoveragePct(MetricSLAFamilyDevice); got != 60 {
		t.Fatalf("device default coverage = %v, want 60", got)
	}
	for _, family := range []string{MetricSLAFamilyNetworkLatency, MetricSLAFamilyMonitor} {
		if got := MetricSLADefaultMinCoveragePct(family); got != DefaultMetricSLAMinCoveragePct {
			t.Fatalf("%s default coverage = %v, want %v", family, got, DefaultMetricSLAMinCoveragePct)
		}
	}
	start := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	// Seven of ten buckets covered: 70% passes a device SLA, not a monitor one.
	acc := NewMetricSLASampleAccumulator(start, start.Add(10*time.Minute), time.Minute)
	for i := 0; i < 7; i++ {
		acc.AddAggregate(start.Add(time.Duration(i)*time.Minute+time.Second), 2, 300, 290, 310)
	}
	device := validDeviceSLA()
	device.Metric, device.Unit, device.Statistic, device.Comparator, device.Threshold = DeviceSLAMetricMemPSS, "MiB", "max", "lte", 400
	if got := JudgeMetricSLASamples(device, acc); got.Status != MetricSLAStatusPass || got.Samples != 14 {
		t.Fatalf("device SLA at 70%% coverage = %+v, want pass on 14 samples", got)
	}
	monitor := validMonitorSLA()
	monitor.Threshold = 1000
	if got := JudgeMetricSLASamples(monitor, acc); got.Status != MetricSLAStatusNotEvaluated || !strings.Contains(got.Message, "95%") {
		t.Fatalf("monitor SLA at 70%% coverage = %+v, want not evaluated below 95%%", got)
	}
	device.MinCoveragePct = 80
	if got := JudgeMetricSLASamples(device, acc); got.Status != MetricSLAStatusNotEvaluated {
		t.Fatalf("an explicit device coverage still applies: %+v", got)
	}
}

func TestMetricSLAAggregateSamplesWeighByCount(t *testing.T) {
	start := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	acc := NewMetricSLASampleAccumulator(start, start.Add(2*time.Minute), time.Minute)
	acc.AddAggregate(start.Add(time.Second), 3, 10, 5, 20)
	acc.AddAggregate(start.Add(70*time.Second), 1, 50, 50, 50)
	acc.AddAggregate(start.Add(80*time.Second), 0, 900, 900, 900)
	acc.AddAggregate(start.Add(-time.Second), 5, 900, 900, 900)
	if avg, _ := acc.Statistic("avg"); avg != 20 {
		t.Fatalf("avg = %v, want (3*10+50)/4 = 20", avg)
	}
	if hi, _ := acc.Statistic("max"); hi != 50 {
		t.Fatalf("max = %v", hi)
	}
	if acc.Samples() != 4 || acc.CoveragePct() != 100 {
		t.Fatalf("samples %d coverage %v", acc.Samples(), acc.CoveragePct())
	}
	rows := NewMetricSLASampleAccumulator(start, start.Add(4*time.Minute), time.Minute)
	for i := 0; i < 4; i++ {
		rows.MarkCovered(start.Add(time.Duration(i)*time.Minute + time.Second))
	}
	sparse := NewMetricSLASampleAccumulator(start, start.Add(4*time.Minute), time.Minute)
	sparse.Add(start.Add(time.Second), 0)
	if sparse.CoveragePct() != 25 {
		t.Fatalf("sparse coverage %v", sparse.CoveragePct())
	}
	sparse.MergeCoverage(rows)
	if sparse.CoveragePct() != 100 {
		t.Fatalf("merged coverage %v", sparse.CoveragePct())
	}
}
