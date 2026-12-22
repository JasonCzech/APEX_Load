package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
)

// deviceWindow is one generator's window: one sample per value, a second
// apart from at, on the label.
func deviceWindow(label string, at time.Time, skipped, dropped int64, cpu ...float64) *protocol.DeviceSummary {
	summary := &protocol.DeviceSummary{}
	for i, value := range cpu {
		summary.AddSamples(label, "com.example.app", []protocol.DeviceSample{{
			At:      at.Add(time.Duration(i) * time.Second),
			Values:  map[string]float64{protocol.DeviceMetricCPUPct: value, protocol.DeviceMetricBatteryPct: 90 - float64(i)},
			Sources: map[string]string{protocol.DeviceMetricCPUPct: "mobile: shell top"},
		}})
	}
	summary.AddCounters(label, skipped, dropped)
	return summary
}

func checkDeviceSeries(t *testing.T, path string, got *protocol.DeviceSummary) {
	t.Helper()
	if got == nil || got.SampleCount != 3 || got.SkippedTicks != 2 || got.DroppedSamples != 1 {
		t.Fatalf("%s: device = %+v", path, got)
	}
	device := got.Devices["Pixel 8"]
	cpu := device.Metrics[protocol.DeviceMetricCPUPct]
	if device.AppPackage != "com.example.app" || cpu == nil || cpu.Count != 3 || math.Abs(cpu.Avg-20) > 1e-9 || cpu.Max != 30 || cpu.Last != 30 || cpu.Source != "mobile: shell top" {
		t.Fatalf("%s: Pixel 8 = %+v, cpu %+v", path, device, cpu)
	}
}

// TestDeviceMetricsMergeAcrossGenerators: the controller merges the
// generators' window summaries by device label: counts add, averages are
// weighted by sample count, the latest value (by sample time) wins and the
// maximum is the larger; a generator without a summary (an older one)
// leaves the others' series as they are.
func TestDeviceMetricsMergeAcrossGenerators(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	batches := map[string]generatorrpc.MetricsBatch{
		// gen-a's Pixel sample is the latest one; gen-b's two are earlier.
		"gen-a": {TestID: "run", GeneratorID: "gen-a", TimestampUnixMs: at.UnixMilli(), WindowMs: 1000, Device: deviceWindow("Pixel 8", at.Add(10*time.Second), 1, 0, 50)},
		"gen-b": {TestID: "run", GeneratorID: "gen-b", TimestampUnixMs: at.UnixMilli(), WindowMs: 1000, Device: func() *protocol.DeviceSummary {
			summary := deviceWindow("Pixel 8", at, 2, 1, 10, 30)
			protocol.MergeDeviceSummaries(&summary, deviceWindow("iPhone 15", at, 0, 0, 5))
			return summary
		}()},
		"gen-old": {TestID: "run", GeneratorID: "gen-old", TimestampUnixMs: at.UnixMilli(), WindowMs: 1000},
	}
	combined, _, _ := aggregateDistributedMetricsBatches("run", batches)
	live := buildLiveMetricsFromDistributedBatch(&ManagedTest{ID: "run"}, combined, 0, nil)
	device := live.Device
	if device == nil || device.SampleCount != 4 || device.SkippedTicks != 3 || device.DroppedSamples != 1 || len(device.Devices) != 2 {
		t.Fatalf("fleet device = %+v", device)
	}
	pixel := device.Devices["Pixel 8"]
	cpu := pixel.Metrics[protocol.DeviceMetricCPUPct]
	if pixel.SampleCount != 3 || cpu.Count != 3 || math.Abs(cpu.Avg-30) > 1e-9 || cpu.Max != 50 || cpu.Last != 50 || !cpu.LastAt.Equal(at.Add(10*time.Second)) {
		t.Fatalf("Pixel 8 = %+v, cpu %+v", pixel, cpu)
	}
	if battery := pixel.Metrics[protocol.DeviceMetricBatteryPct]; battery.Last != 90 || battery.Max != 90 {
		t.Fatalf("battery = %+v", battery)
	}
	if iphone := device.Devices["iPhone 15"]; iphone == nil || iphone.SampleCount != 1 {
		t.Fatalf("iPhone 15 = %+v", iphone)
	}
	// The live payload names it "device".
	encoded, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"device":{"sample_count":4`) {
		t.Fatalf("live payload = %s", encoded)
	}
	// A terminal batch without a window does not take on the prior
	// window's device series: that window was published once already
	// (TestDistributedDeviceWindowsPublishOnceAfterAGeneratorFinishes).
	merged := mergeTerminalRemoteMetricsBatchWithPrior(generatorrpc.MetricsBatch{TestID: "run"}, batches["gen-a"])
	if merged.Device != nil {
		t.Fatalf("terminal merge = %+v", merged.Device)
	}
}

// TestDeviceSeriesPersistOnHistoryAndArchivePaths: one interval's device
// series is written on BOTH paths a new series needs, and reads back the
// same on each: the database history a restarted controller restores, the
// archive's interval summaries (paged, downsampled, the archive-backed
// history of a pruned run, a distributed fleet merge) and the archived
// report's run-level device metrics. The browser document_loads count
// rides the same history path (the series that was once dropped there).
func TestDeviceSeriesPersistOnHistoryAndArchivePaths(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	live := &LiveMetrics{
		Timestamp: at, TotalTx: 3, TPS: 3,
		Device:          deviceWindow("Pixel 8", at, 2, 1, 10, 20, 30),
		Browser:         &BrowserLiveMetrics{Samples: 5, DocumentLoads: 2, AvgFCPMs: 700},
		BrowserByDevice: map[string]*BrowserDeviceLiveMetrics{"Pixel": {DeviceProfile: "Pixel", Samples: 5, DocumentLoads: 2, AvgFCPMs: 700}},
	}

	// History: the row the live publisher saves, restored after a restart.
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveTest(&storage.TestRecord{ID: "device-run", Name: "Device", Status: "RUNNING", StartTime: at}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory("device-run", at, cloneLiveMetrics(live)); err != nil {
		t.Fatal(err)
	}
	history, err := store.GetHistoryLimit("device-run", 0)
	if err != nil || len(history) != 1 {
		t.Fatalf("history = %d rows, %v", len(history), err)
	}
	record, ok := history[0].(storage.IntervalSummaryRecord)
	if !ok {
		t.Fatalf("history row is %T", history[0])
	}
	restored := intervalSummaryRecordToLiveMetrics(record)
	checkDeviceSeries(t, "history", restored.Device)
	if restored.Browser == nil || restored.Browser.DocumentLoads != 2 || restored.BrowserByDevice["Pixel"].DocumentLoads != 2 {
		t.Fatalf("history browser = %+v / %+v", restored.Browser, restored.BrowserByDevice["Pixel"])
	}

	// Archive: the interval file the writer records, read back every way.
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-run", Name: "Device"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordIntervalSummary(cloneLiveMetrics(live)); err != nil {
		t.Fatal(err)
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	paged, _, err := loadArchiveIntervalSummaries(archive, archivePage{Limit: 10}, "", groupFilterQuery{})
	if err != nil || len(paged) != 1 {
		t.Fatalf("paged = %d, %v", len(paged), err)
	}
	checkDeviceSeries(t, "archive summaries", paged[0].Device)
	downsampled, _, err := loadArchiveIntervalSummariesDownsampled(archive, 10)
	if err != nil || len(downsampled) != 1 {
		t.Fatalf("downsampled = %d, %v", len(downsampled), err)
	}
	checkDeviceSeries(t, "downsampled summaries", downsampled[0].Device)
	encoded, err := json.Marshal(paged[0])
	if err != nil {
		t.Fatal(err)
	}
	var row archiveHistoryRow
	if err := json.Unmarshal(encoded, &row); err != nil {
		t.Fatal(err)
	}
	checkDeviceSeries(t, "archive-backed history", archiveHistoryRowToLiveMetrics(&row).Device)
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	checkDeviceSeries(t, "report", report.DeviceMetrics)

	// A distributed run's archive merges the generators' archived
	// intervals of one window by label, as the live merge does.
	fleet := mergeArchivePhaseRows(t,
		map[string]any{"timestamp": at, "test_id": "device-run", "total_transactions": 1, "device": deviceWindow("Pixel 8", at, 2, 1, 10, 20)},
		map[string]any{"timestamp": at, "test_id": "device-run", "total_transactions": 1, "device": deviceWindow("Pixel 8", at.Add(2*time.Second), 0, 0, 30)},
	)
	checkDeviceSeries(t, "distributed archive", fleet.Device)
}

// The report's device sessions carry what the sampler kept for each
// metric, and which app the metrics describe.
func TestArchiveDeviceSessionsCarryMetricSources(t *testing.T) {
	sessions := newArchiveDeviceSessionAccumulator()
	sessions.merge(TransactionEvent{Group: "pixel", VUserID: 1, ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: map[string]any{
		"provider": "local", "model": "Pixel 8", "platform": "Android", "app_package": "com.example.app", "app_package_from": "capabilities",
		"metric_sources": map[string]any{
			protocol.DeviceMetricCPUPct:     map[string]any{"source": "mobile: shell top", "scope": "app", "app_note": "the app's process was not found for 3 samples"},
			protocol.DeviceMetricFrameP90Ms: map[string]any{"unavailable": "gfxinfo failed 3 times"},
		},
	}}})
	got := sessions.result()
	if len(got) != 1 || got[0].AppPackage != "com.example.app" || got[0].AppPackageFrom != "capabilities" {
		t.Fatalf("sessions = %#v", got)
	}
	cpu, frames := got[0].MetricSources[protocol.DeviceMetricCPUPct], got[0].MetricSources[protocol.DeviceMetricFrameP90Ms]
	if cpu.Source != "mobile: shell top" || cpu.Scope != deviceprovider.MetricScopeApp || cpu.AppNote == "" || frames.Unavailable == "" {
		t.Fatalf("metric sources = %#v", got[0].MetricSources)
	}

	// A record that changed after the VUser's last step reaches the report
	// through the window's device summary (flushed when the VUser ended),
	// over the wire and back, and replaces the step's older one; an older
	// flushed record does not replace a newer step's.
	stepAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	timed := newArchiveDeviceSessionAccumulator()
	timed.merge(TransactionEvent{Group: "pixel", VUserID: 1, Timestamp: stepAt, ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: map[string]any{
		"provider": "local", "model": "Pixel 8", "platform": "Android",
		"metric_sources": map[string]any{protocol.DeviceMetricCPUPct: map[string]any{"source": "mobile: shell top", "scope": "app"}},
	}}})
	window := &protocol.DeviceSummary{}
	window.AddSession("pixel", 1, stepAt.Add(time.Minute), map[string]any{
		"provider": "local", "model": "Pixel 8", "platform": "Android",
		"metric_sources": map[string]any{protocol.DeviceMetricCPUPct: map[string]any{"source": "mobile: shell top", "scope": "app", "app_note": "not found in 3 samples"}},
	})
	window.AddSession("pixel", 2, stepAt.Add(-time.Minute), map[string]any{"provider": "local", "model": "stale"})
	timed.merge(TransactionEvent{Group: "pixel", VUserID: 2, Timestamp: stepAt, ProtocolEvidence: map[string]any{deviceprovider.EvidenceKey: map[string]any{"provider": "local", "model": "current"}}})
	raw, version := protocol.EncodeDeviceSummary(window)
	timed.mergeFlushed(protocol.DecodeDeviceSummary(raw, version))
	flushed := timed.result()
	if len(flushed) != 2 || flushed[0].MetricSources[protocol.DeviceMetricCPUPct].AppNote != "not found in 3 samples" || flushed[1].Model != "current" {
		t.Fatalf("sessions after the flush = %#v", flushed)
	}
	var report *protocol.DeviceSummary
	mergeReportDeviceMetrics(&report, window)
	if report != nil {
		t.Fatalf("a window of session records alone made device metrics: %+v", report)
	}
}

// TestOldGeneratorRejectedForDeviceObserverScript: a script that samples
// device metrics needs device_metrics_v1, so in a mixed fleet a generator
// that does not advertise it (one that would neither sample nor send a
// device summary) is never given the group, however much room it has.
func TestOldGeneratorRejectedForDeviceObserverScript(t *testing.T) {
	on := true
	script := &dsl.Script{
		Name: "Device run", Protocol: "appium",
		Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{
			ServerURL:    "http://appium.test:4723",
			Capabilities: map[string]any{"platformName": "Android", "appium:appPackage": "com.example.app"},
			Metrics:      dsl.AppiumMetricsConfig{Enabled: &on},
		}},
		Actions: []dsl.Action{{Name: "Tap", Type: "appium_tap", Target: "id=ok"}},
	}
	group := TestGroup{Name: "mobile", Protocol: "appium", VUsers: 1, script: script}
	required := groupRequiredRuntimeFeature(group)
	if !slices.Contains(strings.Split(required, "+"), dsl.FeatureDeviceMetricsV1) {
		t.Fatalf("required features = %q", required)
	}
	newFeatures := strings.Split(required, "+")
	oldFeatures := slices.DeleteFunc(slices.Clone(newFeatures), func(feature string) bool { return feature == dsl.FeatureDeviceMetricsV1 })
	specs := []generatorTargetSpec{
		{Address: "gen-old", Protocols: []string{"appium"}, Features: oldFeatures},
		{Address: "gen-new", Protocols: []string{"appium"}, Features: newFeatures},
	}
	loads := map[string]generatorLoadSnapshot{
		"gen-old": {Target: "gen-old", AvailableCapacity: 100, SupportedProtocols: []string{"appium"}, CompatibleFeatures: oldFeatures, HeartbeatOK: true},
		"gen-new": {Target: "gen-new", AvailableCapacity: 5, SupportedProtocols: []string{"appium"}, CompatibleFeatures: newFeatures, HeartbeatOK: true},
	}
	index := newGeneratorCompatibilityIndex(specs, loads)
	if index.targetCanRun("gen-old", "appium", required, nil) {
		t.Fatal("a generator without device_metrics_v1 can run a device metrics script")
	}
	if !index.targetCanRun("gen-new", "appium", required, nil) {
		t.Fatal("a generator with device_metrics_v1 cannot run it")
	}
	if got := planDistributedGroupTargets([]TestGroup{group}, loads, []string{"gen-old", "gen-new"}, nil, specs); got["mobile"] != "gen-new" {
		t.Fatalf("placement = %v", got)
	}
}

// TestDeviceReportCountsEverySampleAcrossCollectionWindows: a local run
// publishing every 5 collection windows (metrics_interval_seconds 5 over
// the collector's 1 s windows) still archives every device sample once:
// each publication carries the windows since the previous one, the final
// publication the rest, and the report's run-level count equals the
// samples recorded.
func TestDeviceReportCountsEverySampleAcrossCollectionWindows(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	collector := engine.NewMetricsCollector(64)
	collector.Start(10 * time.Millisecond)
	recorded := 0
	record := func() {
		recorded++
		collector.Record(&protocol.Result{ActionName: "Tap", Success: true, Duration: time.Millisecond, StartTime: time.Now(), DependencyType: "appium",
			ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: "Pixel 8", Samples: []protocol.DeviceSample{
				{At: time.Now(), Values: map[string]float64{protocol.DeviceMetricCPUPct: float64(recorded)}},
			}}}})
		<-collector.CollectionTicked()
		<-collector.CollectionTicked()
	}
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-windows", Name: "Device windows"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	var published int64
	publish := func(snap engine.MetricsSnapshot) {
		live := buildLiveMetricsForBroadcast(snap, nil, time.Now())
		if live.Device != nil {
			published += live.Device.SampleCount
		}
		if err := writer.RecordIntervalSummary(live); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		for range 5 {
			record()
		}
		latest, _ := collector.LatestSnapshot()
		if latest.Device != nil && latest.Device.SampleCount > 1 {
			t.Fatalf("the latest window alone holds %d samples", latest.Device.SampleCount)
		}
		snap, ok := collector.LatestSnapshotTakingDevice()
		if !ok {
			t.Fatal("no snapshot")
		}
		publish(snap)
	}
	if published < 9 {
		t.Fatalf("publications carried %d of %d samples", published, recorded)
	}
	recorded++
	collector.Record(&protocol.Result{ActionName: "Tap", Success: true, Duration: time.Millisecond, StartTime: time.Now(), DependencyType: "appium",
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: "Pixel 8", Samples: []protocol.DeviceSample{
			{At: time.Now(), Values: map[string]float64{protocol.DeviceMetricCPUPct: 99}},
		}}}})
	collector.Stop()
	final, _ := collector.LatestSnapshot()
	final.Device = collector.TakeUnpublishedDevice()
	publish(final)
	archive, err := writer.Finalize("COMPLETE", time.Now(), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	if report.DeviceMetrics == nil || report.DeviceMetrics.SampleCount != int64(recorded) || published != int64(recorded) {
		t.Fatalf("report counts %+v, publications %d, recorded %d", report.DeviceMetrics, published, recorded)
	}
	if cpu := report.DeviceMetrics.Devices["Pixel 8"].Metrics[protocol.DeviceMetricCPUPct]; cpu.Count != int64(recorded) || cpu.Max != 99 || cpu.Last != 99 {
		t.Fatalf("cpu = %+v", cpu)
	}
}

func terminalDeviceSummary(labels int, textBytes int) *protocol.DeviceSummary {
	summary := &protocol.DeviceSummary{}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for i := range labels {
		values, sources := map[string]float64{}, map[string]string{}
		names := protocol.DeviceMetricNames
		if textBytes > 64 {
			// The longest summary the bounds allow: every metric slot used,
			// each name and source at its byte bound.
			names = nil
			for m := range protocol.MaxDeviceSummaryMetrics {
				names = append(names, fmt.Sprintf("metric_%0*d", textBytes-7, m))
			}
		}
		for _, name := range names {
			values[name] = float64(i)
			sources[name] = fmt.Sprintf("%s-%0*d", name, max(textBytes-len(name)-1, 1), i)
		}
		label := fmt.Sprintf("Pixel %0*d", max(textBytes-6, 1), i)
		summary.AddSamples(label, "com.example.app", []protocol.DeviceSample{{At: at, Values: values, Sources: sources}})
	}
	return summary
}

// A terminal run summary keeps its live point's device summary of 65
// labels without dropping the point's browser and group collections; the
// history tail carries no second copy; and a device summary too large for
// the limit goes before those collections do.
func TestTerminalSummaryKeepsCollectionsBesideADeviceSummary(t *testing.T) {
	point := func(second int, device *protocol.DeviceSummary) *LiveMetrics {
		return &LiveMetrics{
			Timestamp: time.Date(2026, 12, 20, 10, 0, second, 0, time.UTC), TotalTx: int64(second), TPS: 1,
			Browser:      &BrowserLiveMetrics{Samples: 3, DocumentLoads: 1, AvgFCPMs: 700},
			GroupMetrics: map[string]*GroupLiveMetrics{"mobile": {Name: "mobile", VUsers: 1, Transactions: int64(second)}},
			Device:       device,
		}
	}
	for name, tc := range map[string]struct {
		textBytes  int
		keepDevice bool
	}{"realistic labels": {textBytes: 24, keepDevice: true}, "longest labels": {textBytes: 256, keepDevice: false}} {
		device := terminalDeviceSummary(protocol.MaxDeviceSummaryLabels+1, tc.textBytes)
		tail, live := point(1, device), point(2, device.Clone())
		test := &ManagedTest{ID: "device-terminal", History: []*LiveMetrics{tail, live}, LiveMetrics: live}
		encoded := terminalRunSummaryJSON(test)
		if encoded == "" || len(encoded) > maxTerminalRunSummaryBytes {
			t.Fatalf("%s: summary is %d bytes", name, len(encoded))
		}
		var summary terminalRunSummary
		if err := json.Unmarshal([]byte(encoded), &summary); err != nil {
			t.Fatal(err)
		}
		got := summary.LiveMetrics.Metrics
		if got.Browser == nil || got.Browser.DocumentLoads != 1 || got.GroupMetrics["mobile"] == nil {
			t.Fatalf("%s: the live point lost its collections: %+v", name, got)
		}
		if kept := got.Device != nil && len(got.Device.Devices) == protocol.MaxDeviceSummaryLabels+1; kept != tc.keepDevice {
			t.Fatalf("%s: live device kept = %t", name, kept)
		}
		if summary.HistoryTail != nil && summary.HistoryTail.Metrics.Device != nil {
			t.Fatalf("%s: the history tail repeats the device summary", name)
		}
	}
}

// The protocol registers once per test binary (-count reruns the test).
var (
	deviceBroadcastRegistration sync.Once
	deviceBroadcastSamples      atomic.Int64
)

type deviceBroadcastProtocol struct{ samples *atomic.Int64 }

func (*deviceBroadcastProtocol) Name() string                               { return "device_broadcast_mp22_test" }
func (*deviceBroadcastProtocol) Init(context.Context, map[string]any) error { return nil }
func (*deviceBroadcastProtocol) Teardown(context.Context) error             { return nil }
func (*deviceBroadcastProtocol) HealthCheck(context.Context) error          { return nil }
func (p *deviceBroadcastProtocol) Execute(ctx context.Context, action *protocol.Action) (*protocol.Result, error) {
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

// TestLocalBroadcasterPublishesEveryDeviceSampleOnce drives the real local
// run pipeline (startManagedTestRun's broadcaster) at a 3 s cadence over the
// engine's 1 s collection windows: each publication carries the device
// samples of every window since the previous one, so what was published
// plus what the final publication would take is exactly what was sampled.
// A broadcaster that read only the latest window would publish about a
// third, and leave the rest to be counted again at the end.
func TestLocalBroadcasterPublishesEveryDeviceSampleOnce(t *testing.T) {
	deviceBroadcastRegistration.Do(func() {
		protocol.Register("device_broadcast_mp22_test", func() protocol.Protocol { return &deviceBroadcastProtocol{samples: &deviceBroadcastSamples} })
	})
	sampled := &deviceBroadcastSamples
	sampled.Store(0)
	runner := NewTestRunner(2, NewHub(), nil)
	t.Cleanup(runner.beginShutdown)
	runner.settings.General.MetricsIntervalSeconds = 3
	script := &dsl.Script{Name: "device-broadcast", Protocol: "device_broadcast_mp22_test", Actions: []dsl.Action{{Name: "tap", Type: "request", Target: "/"}}}
	testRun := &ManagedTest{
		ID: "device-broadcast", Name: "Device broadcast", ProjectID: storage.DefaultProjectID, Status: "INITIALIZING",
		Duration: 30 * time.Second, DurationStr: (30 * time.Second).String(),
		Groups:      []TestGroup{{Name: "mobile", ScriptName: script.Name, VUsers: 1}},
		TotalVUsers: 1,
		groupSpecs:  []engine.GroupConfig{{Name: "mobile", Script: script, VUsers: 1}},
	}
	runner.tests[testRun.ID] = testRun
	mge, err := runner.buildRunEngine(testRun, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, metricsDone, metricsStopped, started, err := runner.startManagedTestRun(testRun, mge, nil)
	if err != nil || !started {
		t.Fatalf("startManagedTestRun = started %v err %v", started, err)
	}
	runCtx, stopRun := context.WithTimeout(ctx, 7500*time.Millisecond)
	defer stopRun()
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_, _ = mge.Run(runCtx)
	}()
	select {
	case <-runDone:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not end")
	}
	close(metricsDone)
	select {
	case <-metricsStopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the broadcaster did not stop")
	}
	runner.mu.RLock()
	var published, largest int64
	publications := 0
	for _, point := range testRun.History {
		if point != nil && point.Device != nil {
			publications++
			published += point.Device.SampleCount
			largest = max(largest, point.Device.SampleCount)
		}
	}
	runner.mu.RUnlock()
	var remainder int64
	if rest := mge.TakeUnpublishedDevice(); rest != nil {
		remainder = rest.SampleCount
	}
	if publications < 2 || largest < 15 {
		t.Fatalf("%d publications, the largest carrying %d samples: the cadence did not span several windows", publications, largest)
	}
	if published+remainder != sampled.Load() {
		t.Fatalf("published %d + left %d samples, sampled %d", published, remainder, sampled.Load())
	}
}

// Flushed session records a window left out (past 32, here the last
// VUser's, newer than its last step's record) are counted in the report's
// omitted sessions and named as stale: that VUser's listed session is the
// older record its step carried.
func TestArchiveReportCountsDroppedFlushedSessionRecords(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	window := deviceWindow("Pixel 8", at, 0, 0, 10)
	for vuser := 1; vuser <= protocol.MaxDeviceSummarySessions+1; vuser++ {
		window.AddSession("pixel", vuser, at.Add(time.Minute), map[string]any{"provider": "local", "model": "Pixel 8", "platform": "Android"})
	}
	if len(window.Sessions) != protocol.MaxDeviceSummarySessions || window.SessionsDropped != 1 {
		t.Fatalf("window kept %d session records, dropped %d", len(window.Sessions), window.SessionsDropped)
	}
	writer, err := newRunArchiveWriter(&ManagedTest{ID: "device-stale", Name: "Device"}, RunArchiveProvenance{})
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.RecordIntervalSummary(&LiveMetrics{Timestamp: at, TotalTx: 1, Device: window}); err != nil {
		t.Fatal(err)
	}
	archive, err := writer.Finalize("COMPLETE", at.Add(time.Second), "", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildRunArchiveReport(archive)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.DeviceSessions) != protocol.MaxDeviceSummarySessions || report.DeviceSessionsOmitted != 1 || report.DeviceSessionsStale != 1 {
		t.Fatalf("report: %d sessions, %d omitted, %d stale", len(report.DeviceSessions), report.DeviceSessionsOmitted, report.DeviceSessionsStale)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"device_sessions_omitted":1,"device_sessions_stale":1`) {
		t.Fatal("the report JSON does not name the stale session records")
	}
}
