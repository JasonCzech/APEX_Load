package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// deviceBatch is one generator's collected window carrying samples device
// samples of label.
func deviceBatch(testID string, sequence int64, label string, samples int) generatorrpc.MetricsBatch {
	at := time.UnixMilli(1_000 * sequence).UTC()
	cpu := make([]float64, samples)
	for i := range cpu {
		cpu[i] = float64(10 * (i + 1))
	}
	batch := collected(distributedRunTotalsBatch(testID, sequence, 10, 0), uint64(sequence), 1_000*sequence)
	batch.Device = deviceWindow(label, at, 0, 0, cpu...)
	return batch
}

// deviceSampleCounts sums the device sample counts of the points, in total
// and per label.
func deviceSampleCounts(points []*LiveMetrics) (int64, map[string]int64) {
	total, byLabel := int64(0), map[string]int64{}
	for _, point := range points {
		if point == nil || point.Device == nil {
			continue
		}
		total += point.Device.SampleCount
		for label, device := range point.Device.Devices {
			byLabel[label] += device.SampleCount
		}
	}
	return total, byLabel
}

func publishStoredDevice(t *testing.T, runner *TestRunner, run *ManagedTest, backend *distributedExecutionBackend, target string) {
	t.Helper()
	live, _, _, fresh, publication := backend.applyStoredRemoteMetricsBatch(runner, run, target)
	if !fresh || !backend.publishDistributedMetricsRevision(context.Background(), runner, run, live, publication).published {
		t.Fatalf("publication after %s was not published", target)
	}
}

// A distributed run's live points and saved history carry each generator's
// device window once: a generator that finished early does not repeat its
// last window in every later point, so the summed history matches the sum
// of the generators' windows (what their archives, and so the report, hold).
func TestDistributedDeviceWindowsPublishOnceAfterAGeneratorFinishes(t *testing.T) {
	runner, run, backend := distributedRunTotalsRun(t, "device-early-finish", []TestGroup{{Name: "buyers", VUsers: 2}}, "gen-a", "gen-b")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveTest(&storage.TestRecord{ID: run.ID, Name: run.Name, Status: "RUNNING", StartTime: time.UnixMilli(0).UTC()}); err != nil {
		t.Fatal(err)
	}
	runner.historyStore = store
	accept := func(target string, batch generatorrpc.MetricsBatch) {
		t.Helper()
		if !backend.storeRemoteMetricsBatchOnly(runner, run, target, batch) {
			t.Fatalf("%s window %d was not accepted", target, batch.BatchSequence)
		}
	}

	accept("gen-a", deviceBatch(run.ID, 1, "Pixel A", 2))
	accept("gen-b", deviceBatch(run.ID, 1, "Pixel B", 3))
	publishStoredDevice(t, runner, run, backend, "gen-b")
	// gen-a ends: its terminal batch brings its last window (the samples
	// flushed as its VUsers ended).
	terminal := deviceBatch(run.ID, 2, "Pixel A", 1)
	terminal.LifecycleState = "COMPLETE"
	terminal.TimestampUnixMs = 1_500
	publishTerminal(t, runner, run, backend, "gen-a", terminal)
	// gen-b runs on for four more windows.
	for sequence := int64(2); sequence <= 5; sequence++ {
		accept("gen-b", deviceBatch(run.ID, sequence, "Pixel B", 1))
		publishStoredDevice(t, runner, run, backend, "gen-b")
	}

	runner.mu.RLock()
	history := append([]*LiveMetrics(nil), run.History...)
	runner.mu.RUnlock()
	if len(history) != 6 {
		t.Fatalf("history has %d points, want 6", len(history))
	}
	total, byLabel := deviceSampleCounts(history)
	if total != 10 || byLabel["Pixel A"] != 3 || byLabel["Pixel B"] != 7 {
		t.Fatalf("history device samples = %d %v, want 10 (Pixel A 3, Pixel B 7)", total, byLabel)
	}
	for i, point := range history[2:] {
		if point.Device == nil || point.Device.Devices["Pixel A"] != nil {
			t.Fatalf("point %d after gen-a finished carries device %+v", i+2, point.Device)
		}
	}

	// The saved history rows are the same points.
	rows, err := store.GetHistoryLimit(run.ID, 0)
	if err != nil || len(rows) != 6 {
		t.Fatalf("saved history = %d rows, %v", len(rows), err)
	}
	saved := make([]*LiveMetrics, 0, len(rows))
	for _, row := range rows {
		record, ok := row.(storage.IntervalSummaryRecord)
		if !ok {
			t.Fatalf("history row is %T", row)
		}
		saved = append(saved, intervalSummaryRecordToLiveMetrics(record))
	}
	if total, byLabel := deviceSampleCounts(saved); total != 10 || byLabel["Pixel A"] != 3 || byLabel["Pixel B"] != 7 {
		t.Fatalf("saved history device samples = %d %v, want 10 (Pixel A 3, Pixel B 7)", total, byLabel)
	}
	runner.mu.RLock()
	pending := len(run.remoteDevicePendingByTarget)
	stored := run.remoteMetricsBatchesByTarget["gen-a"].Device
	runner.mu.RUnlock()
	if pending != 0 || stored != nil {
		t.Fatalf("after the last point: %d generators pending, stored gen-a device %+v", pending, stored)
	}
}

// Two windows of one generator accepted between publications both reach the
// next point, merged by label (the second does not replace the first).
func TestDistributedDeviceWindowsBetweenPublicationsBothCount(t *testing.T) {
	runner, run, backend := distributedRunTotalsRun(t, "device-two-windows", []TestGroup{{Name: "buyers", VUsers: 1}}, "gen-a")
	if !backend.storeRemoteMetricsBatchOnly(runner, run, "gen-a", deviceBatch(run.ID, 1, "Pixel 8", 2)) ||
		!backend.storeRemoteMetricsBatchOnly(runner, run, "gen-a", deviceBatch(run.ID, 2, "Pixel 8", 3)) {
		t.Fatal("a window was not accepted")
	}
	publishStoredDevice(t, runner, run, backend, "gen-a")
	runner.mu.RLock()
	device := run.LiveMetrics.Device
	runner.mu.RUnlock()
	if device == nil || device.SampleCount != 5 {
		t.Fatalf("device = %+v, want 5 samples", device)
	}
	// Window 1 averaged 15 over 2 samples, window 2 20 over 3.
	cpu := device.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct]
	if cpu == nil || cpu.Count != 5 || math.Abs(cpu.Avg-18) > 1e-9 || cpu.Max != 30 {
		t.Fatalf("cpu = %+v, want 5 samples averaging 18, max 30", cpu)
	}
	// A later point with no new window carries no device data.
	if !backend.storeRemoteMetricsBatchOnly(runner, run, "gen-a", collected(distributedRunTotalsBatch(run.ID, 3, 10, 0), 3, 3_000)) {
		t.Fatal("window 3 was not accepted")
	}
	publishStoredDevice(t, runner, run, backend, "gen-a")
	runner.mu.RLock()
	device = run.LiveMetrics.Device
	runner.mu.RUnlock()
	if device != nil {
		t.Fatalf("a point without a device window carries %+v", device)
	}
}

// A publication that loses its guard (here the topology changed after it was
// built), and a stale one that loses to a newer revision, take no device
// data: the windows wait for the next installed point, which carries each
// once.
func TestDistributedDeviceWindowsSurviveARejectedPublication(t *testing.T) {
	runner, run, backend := distributedRunTotalsRun(t, "device-rejected", []TestGroup{{Name: "buyers", VUsers: 1}}, "gen-a")
	accept := func(batch generatorrpc.MetricsBatch) {
		t.Helper()
		if !backend.storeRemoteMetricsBatchOnly(runner, run, "gen-a", batch) {
			t.Fatalf("window %d was not accepted", batch.BatchSequence)
		}
	}
	accept(deviceBatch(run.ID, 1, "Pixel 8", 2))
	live, _, _, fresh, publication := backend.applyStoredRemoteMetricsBatch(runner, run, "gen-a")
	if !fresh {
		t.Fatal("the first build was not fresh")
	}
	runner.mu.Lock()
	run.remoteControlGeneration++
	runner.mu.Unlock()
	if backend.publishDistributedMetricsRevision(context.Background(), runner, run, live, publication).published {
		t.Fatal("a publication built before the topology change was installed")
	}
	runner.mu.RLock()
	points, pending := len(run.History), len(run.remoteDevicePendingByTarget)
	runner.mu.RUnlock()
	if points != 0 || pending != 1 {
		t.Fatalf("after the rejected publication: %d points, %d generators pending", points, pending)
	}

	// The retry carries the held window; a stale build published after a
	// newer one carries nothing.
	accept(deviceBatch(run.ID, 2, "Pixel 8", 3))
	staleLive, _, _, _, stalePublication := backend.applyStoredRemoteMetricsBatch(runner, run, "gen-a")
	accept(deviceBatch(run.ID, 3, "Pixel 8", 1))
	publishStoredDevice(t, runner, run, backend, "gen-a")
	if backend.publishDistributedMetricsRevision(context.Background(), runner, run, staleLive, stalePublication).published {
		t.Fatal("a stale revision was installed after a newer one")
	}
	accept(deviceBatch(run.ID, 4, "Pixel 8", 4))
	publishStoredDevice(t, runner, run, backend, "gen-a")

	runner.mu.RLock()
	history := append([]*LiveMetrics(nil), run.History...)
	runner.mu.RUnlock()
	total, _ := deviceSampleCounts(history)
	if len(history) != 2 || total != 10 || history[0].Device.SampleCount != 6 || history[1].Device.SampleCount != 4 {
		t.Fatalf("history = %d points with %d device samples, want 2 points with 6 + 4", len(history), total)
	}
}

// A batch that re-sends a collection already accepted (a lifecycle change
// such as STOPPING, or the COMPLETE that follows a FINALIZING batch carrying
// the same final collection) adds no device window, even when it carries
// the window's device summary again.
func TestDistributedDeviceWindowsCountOnceAcrossLifecycleResends(t *testing.T) {
	runner, run, backend := distributedRunTotalsRun(t, "device-resends", []TestGroup{{Name: "buyers", VUsers: 1}}, "gen-a")
	accept := func(batch generatorrpc.MetricsBatch) {
		t.Helper()
		if !backend.storeRemoteMetricsBatchOnly(runner, run, "gen-a", batch) {
			t.Fatalf("%s batch %d was not accepted", batch.LifecycleState, batch.BatchSequence)
		}
	}
	// resend re-sends collection's window as batch sequence, in state.
	resend := func(collection generatorrpc.MetricsBatch, sequence int64, state string) generatorrpc.MetricsBatch {
		batch := deviceBatch(run.ID, sequence, "Pixel 8", int(collection.Device.SampleCount))
		batch.Telemetry = &generatorrpc.MetricsTelemetry{CollectionSequence: collection.Telemetry.CollectionSequence, PublishedAtUnixMs: collection.Telemetry.PublishedAtUnixMs, CollectedAtUnixMs: collection.Telemetry.CollectedAtUnixMs}
		batch.LifecycleState = state
		return batch
	}

	accept(deviceBatch(run.ID, 1, "Pixel 8", 2))
	second := deviceBatch(run.ID, 2, "Pixel 8", 3)
	accept(second)
	accept(resend(second, 3, "STOPPING"))
	publishStoredDevice(t, runner, run, backend, "gen-a")

	// The final collection arrives FINALIZING, then again as COMPLETE.
	final := deviceBatch(run.ID, 4, "Pixel 8", 1)
	final.LifecycleState = "FINALIZING"
	accept(final)
	terminal := resend(final, 5, "COMPLETE")
	terminal.TimestampUnixMs = 9_000
	publishTerminal(t, runner, run, backend, "gen-a", terminal)

	runner.mu.RLock()
	history := append([]*LiveMetrics(nil), run.History...)
	pending := len(run.remoteDevicePendingByTarget)
	runner.mu.RUnlock()
	total, byLabel := deviceSampleCounts(history)
	if len(history) != 2 || total != 6 || byLabel["Pixel 8"] != 6 || history[0].Device.SampleCount != 5 || history[1].Device.SampleCount != 1 || pending != 0 {
		t.Fatalf("history = %d points with %d device samples (%v), %d pending; want 5 + 1 and none pending", len(history), total, byLabel, pending)
	}
}

// Evacuating a lost generator keeps the device windows it delivered before
// it was lost: the next installed point publishes them.
func TestDistributedDeviceWindowsSurviveEvacuation(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_GENERATOR_ARCHIVE_MIN_FREE_BYTES", "1")
	sut := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(sut.Close)
	replacement, _ := newTestGeneratorRPCClient(t, "gen-b", 10, generatorrpc.WithExecution())
	backend := newDistributedExecutionBackend([]string{"gen-a", "gen-b"}, 750*time.Millisecond, func(_ context.Context, target string) (generatorClient, error) {
		if target != "gen-b" {
			return nil, fmt.Errorf("lost generator %q is unreachable", target)
		}
		return replacement, nil
	})
	script := &dsl.Script{ID: "device-evacuation", Name: "Device evacuation", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: sut.URL}, Actions: []dsl.Action{{Name: "home", Type: "GET", Target: "/"}}}
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	started := time.Now()
	source := &deadSourceEvacuationClient{evacuationFakeGeneratorClient: newEvacuationFakeGeneratorClient("gen-a")}
	test := &ManagedTest{
		ID:           "device-evacuation",
		Name:         "Device evacuation",
		Status:       "RUNNING",
		Duration:     time.Minute,
		StartedAt:    &started,
		executionCtx: runCtx,
		cancel:       cancel,
		Assignment:   &GeneratorAssignmentSettings{TolerateGeneratorLoss: true},
		Groups:       []TestGroup{{Name: "buyers", ScriptID: script.ID, ScriptName: script.Name, Protocol: "http", VUsers: 2, script: script}},
		distributedTestRuntime: distributedTestRuntime{
			remoteGroupShards:            map[string][]GeneratorShardSummary{"buyers": {{Group: "buyers", Target: "gen-a", VUsers: 2}}},
			remoteClientsByTarget:        map[string]generatorClient{"gen-a": source},
			remoteMetricsStreamsByTarget: make(map[string]*generatorrpc.MetricsStream),
			remoteMetricsBatchesByTarget: make(map[string]generatorrpc.MetricsBatch),
			remoteDevicePendingByTarget:  map[string]*protocol.DeviceSummary{"gen-a": deviceWindow("Pixel 8", time.UnixMilli(1_000).UTC(), 0, 0, 10, 20, 30)},
			remoteTargetStates:           map[string]string{"gen-a": "RUNNING"},
			remoteLifecycleCtx:           runCtx,
			remoteActivated:              true,
		},
		executionBackend: backend,
	}
	hub := NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	runner := NewTestRunner(1, hub, nil)
	runner.tests[test.ID] = test
	const leaseTTL = time.Second
	configureEvacuationExecutionLease(runner, test, 93, "device-evacuation/93", leaseTTL)
	renewEvacuationExecutionLease(t, runner, leaseTTL)

	impacts, err := backend.evacuateGenerator(runner, test, "gen-a", false, true)
	if err != nil || len(impacts) != 1 || len(impacts[0].ToShards) != 1 || impacts[0].ToShards[0].Target != "gen-b" {
		t.Fatalf("evacuation = %+v, %v; want buyers moved to gen-b", impacts, err)
	}
	runner.mu.Lock()
	_, sourceStillRuns := test.remoteClientsByTarget["gen-a"]
	device := takePendingRemoteDeviceSummariesLocked(test)
	runner.mu.Unlock()
	if sourceStillRuns {
		t.Fatal("the evacuated generator is still a run participant")
	}
	if device == nil || device.SampleCount != 3 || device.Devices["Pixel 8"] == nil || device.Devices["Pixel 8"].SampleCount != 3 {
		t.Fatalf("pending device windows after the evacuation = %+v, want gen-a's 3 samples", device)
	}
}
