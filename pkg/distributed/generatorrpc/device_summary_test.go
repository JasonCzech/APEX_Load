package generatorrpc

import (
	"context"
	"encoding/json"
	"github.com/jasonczech/apexload/pkg/dsl"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"google.golang.org/protobuf/proto"
)

func wireDeviceSummary(label string, cpu float64, at time.Time) *protocol.DeviceSummary {
	summary := &protocol.DeviceSummary{}
	summary.AddSamples(label, "com.example.app", []protocol.DeviceSample{
		{At: at, Values: map[string]float64{protocol.DeviceMetricCPUPct: cpu, protocol.DeviceMetricMemPSSMB: 210}, Sources: map[string]string{protocol.DeviceMetricCPUPct: "mobile: shell top"}},
	})
	summary.AddCounters(label, 2, 1)
	return summary
}

// TestDeviceSummaryRoundTripsOverTheWire: a generator's window device
// summary (the engine snapshot's, merged across its groups) rides the
// MetricsBatch as JSON with its version, reaches the controller's batch
// intact and unaliased, and lands in the generator's archived interval
// (JSON and Parquet). An older generator sends none; an unknown version or
// a malformed summary reads as unknown.
func TestDeviceSummaryRoundTripsOverTheWire(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	var groups metricsAggregateSet
	mergeSnapshotSideChannelAggregates(&groups, engine.MetricsSnapshot{Device: wireDeviceSummary("Pixel 8", 40, at)})
	aggregates := mergeMetricsAggregateSets(map[string]metricsAggregateSet{"a": groups, "b": {Device: wireDeviceSummary("Pixel 8", 20, at.Add(time.Second))}})
	if !metricsAggregateSetHasEvidence(metricsAggregateSet{Device: aggregates.Device}) {
		t.Fatal("a device-only window has no evidence")
	}
	batch := (&Service{}).metricsBatchForMetrics("run", 7, GeneratorStats{}, nil, aggregates, false, nil, "running", "", nil)
	if batch.GetDeviceSummaryVersion() != protocol.DeviceSummaryVersion || batch.GetDeviceSummaryJson() == "" {
		t.Fatalf("batch device = %q v%d", batch.GetDeviceSummaryJson(), batch.GetDeviceSummaryVersion())
	}
	encoded, err := proto.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var received pb.MetricsBatch
	if err := proto.Unmarshal(encoded, &received); err != nil {
		t.Fatal(err)
	}
	decoded := metricsBatchFromProto(&received)
	device := decoded.Device
	if device == nil || device.SampleCount != 2 || device.SkippedTicks != 4 || device.DroppedSamples != 2 {
		t.Fatalf("decoded = %+v", device)
	}
	cpu := device.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct]
	if cpu.Count != 2 || cpu.Avg != 30 || cpu.Max != 40 || cpu.Last != 20 || cpu.Source != "mobile: shell top" {
		t.Fatalf("cpu = %+v", cpu)
	}
	cpu.Last = -1
	if aggregates.Device.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct].Last != 20 {
		t.Fatal("the decoded summary aliases the source")
	}

	// The generator's archived interval keeps it, on both archive formats.
	archived := archiveIntervalSummary{Device: protocol.DecodeDeviceSummary(batch.GetDeviceSummaryJson(), batch.GetDeviceSummaryVersion())}
	raw, err := json.Marshal(archived)
	if err != nil {
		t.Fatal(err)
	}
	var restored archiveIntervalSummary
	if err := json.Unmarshal(raw, &restored); err != nil || restored.Device == nil || restored.Device.SampleCount != 2 {
		t.Fatalf("JSON archive = %+v, %v", restored.Device, err)
	}
	parquet := toParquetSummaries([]archiveIntervalSummary{restored})
	var fromParquet protocol.DeviceSummary
	if err := json.Unmarshal([]byte(parquet[0].DeviceJSON), &fromParquet); err != nil || fromParquet.SampleCount != 2 {
		t.Fatalf("Parquet archive = %q, %v", parquet[0].DeviceJSON, err)
	}

	// An older generator sends no summary; a newer version or a malformed
	// one is unknown, never a zero series.
	for name, wire := range map[string]*pb.MetricsBatch{
		"older generator": {TestId: "run"},
		"newer version":   {TestId: "run", DeviceSummaryJson: batch.GetDeviceSummaryJson(), DeviceSummaryVersion: protocol.DeviceSummaryVersion + 1},
		"malformed":       {TestId: "run", DeviceSummaryJson: `{"sample_count":"x"}`, DeviceSummaryVersion: protocol.DeviceSummaryVersion},
	} {
		if got := metricsBatchFromProto(wire).Device; got != nil {
			t.Errorf("%s: device = %+v", name, got)
		}
	}
	// A window without device samples sends nothing.
	if empty := (&Service{}).metricsBatchForMetrics("run", 7, GeneratorStats{}, nil, metricsAggregateSet{}, false, nil, "running", "", nil); empty.GetDeviceSummaryJson() != "" || empty.GetDeviceSummaryVersion() != 0 {
		t.Fatal("an empty window sent a device summary")
	}
}

// The protocol registers once per test binary (-count reruns the test).
var (
	generatorDeviceRegistration sync.Once
	generatorDeviceSamples      atomic.Int64
)

type generatorDeviceProtocol struct{ samples *atomic.Int64 }

func (*generatorDeviceProtocol) Name() string                               { return "generator_device_mp22_test" }
func (*generatorDeviceProtocol) Init(context.Context, map[string]any) error { return nil }
func (*generatorDeviceProtocol) Teardown(context.Context) error             { return nil }
func (*generatorDeviceProtocol) HealthCheck(context.Context) error          { return nil }
func (p *generatorDeviceProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
	select {
	case <-ctx.Done():
	case <-time.After(100 * time.Millisecond):
	}
	count := p.samples.Add(1)
	return &protocol.Result{ActionName: action.Name, Success: true, Duration: 100 * time.Millisecond,
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: "Pixel 8", SampleCount: int(count), Samples: []protocol.DeviceSample{
			{At: time.Now(), Values: map[string]float64{protocol.DeviceMetricCPUPct: float64(count)}},
		}}}}, nil
}

// A generator's metrics collection takes the device samples of every
// engine collection window since its previous one: a collection after
// several windows carries them all, and the stopped-run capture carries the
// rest, so the batches hold every sample exactly once.
func TestGeneratorCollectionTakesDeviceSamplesAcrossWindows(t *testing.T) {
	generatorDeviceRegistration.Do(func() {
		protocol.Register("generator_device_mp22_test", func() protocol.Protocol { return &generatorDeviceProtocol{samples: &generatorDeviceSamples} })
	})
	sampled := &generatorDeviceSamples
	sampled.Store(0)
	script := &dsl.Script{Name: "device", Protocol: "generator_device_mp22_test", Actions: []dsl.Action{{Name: "tap", Type: "request", Target: "/"}}}
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{Groups: []engine.GroupConfig{{Name: "mobile", Script: script, VUsers: 1}}, Duration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	service := newIsolatedService(t, 10, WithExecution())
	execution := &groupExecution{groupName: "mobile", engine: mge, done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 5500*time.Millisecond)
	defer cancel()
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_, _ = mge.Run(ctx)
	}()
	time.Sleep(3500 * time.Millisecond)
	first, ok := service.collectExecutionMetricsWithIdle(execution, true)
	if !ok || first.aggregates.Device == nil || first.aggregates.Device.SampleCount < 15 {
		t.Fatalf("a collection after several windows carried %+v", first.aggregates.Device)
	}
	execution.metricsMu.Lock()
	execution.lastMetrics = &first
	execution.metricsMu.Unlock()
	select {
	case <-runDone:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not end")
	}
	assignment := &assignedTest{testID: "run"}
	service.captureStoppedExecutionMetrics(assignment, []*groupExecution{execution})
	rest := assignment.groupAggregates["mobile"].Device
	if rest == nil {
		t.Fatal("the stopped-run capture carried no device samples")
	}
	if total := first.aggregates.Device.SampleCount + rest.SampleCount; total != sampled.Load() {
		t.Fatalf("collections carried %d + %d samples, sampled %d", first.aggregates.Device.SampleCount, rest.SampleCount, sampled.Load())
	}
}
