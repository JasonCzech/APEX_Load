package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func deviceResult(lifetime uint64, label string, mem float64, at time.Time, skipped, dropped int) *protocol.Result {
	return &protocol.Result{
		ActionName: "Tap", Success: true, Duration: 300 * time.Millisecond, DependencyType: "appium", VUserLifetime: lifetime,
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{
			DeviceLabel: label, AppPackage: "com.example.app", SkippedTicks: skipped, DroppedSamples: dropped,
			Samples: []protocol.DeviceSample{{At: at, Values: map[string]float64{protocol.DeviceMetricMemPSSMB: mem},
				Sources: map[string]string{protocol.DeviceMetricMemPSSMB: "mobile: getPerformanceData memoryinfo"}}},
		}},
	}
}

// A window's device summary groups samples by device label with each
// metric's average, maximum, latest value and count, and counts only the
// skipped ticks and dropped rounds the window added to each session's
// running totals.
func TestDeviceSummaryAggregatesAWindowPerLabel(t *testing.T) {
	mc := NewMetricsCollector(16)
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	first := mc.computeSnapshot([]*protocol.Result{
		compactMetricsResult(deviceResult(1, "Pixel 8", 100, start, 2, 0)),
		compactMetricsResult(deviceResult(1, "Pixel 8", 140, start.Add(2*time.Second), 3, 1)),
		compactMetricsResult(deviceResult(2, "iPhone 15", 80, start.Add(time.Second), 0, 0)),
	}, time.Second)
	device := first.Device
	if device == nil || device.SampleCount != 3 || device.SkippedTicks != 3 || device.DroppedSamples != 1 || len(device.Devices) != 2 {
		t.Fatalf("summary = %+v", device)
	}
	pixel := device.Devices["Pixel 8"]
	mem := pixel.Metrics[protocol.DeviceMetricMemPSSMB]
	if pixel.SampleCount != 2 || pixel.AppPackage != "com.example.app" || mem.Count != 2 || mem.Avg != 120 || mem.Max != 140 || mem.Last != 140 || mem.Source == "" {
		t.Fatalf("Pixel 8 = %+v, mem %+v", pixel, mem)
	}
	// The next window counts what the running totals grew by.
	second := mc.computeSnapshot([]*protocol.Result{compactMetricsResult(deviceResult(1, "Pixel 8", 90, start.Add(3*time.Second), 5, 1))}, time.Second)
	if second.Device == nil || second.Device.SkippedTicks != 2 || second.Device.DroppedSamples != 0 || second.Device.SampleCount != 1 {
		t.Fatalf("second window = %+v", second.Device)
	}
	if second.Requests != 1 {
		t.Fatalf("a device step is still a request: %d", second.Requests)
	}
}

// A renewal onto another device keeps the virtual user's sampler and its
// running counts: the new label is credited only what the counts grew by,
// and so is the old one when the session moves back.
func TestDeviceCountersFollowTheSamplerAcrossRenewals(t *testing.T) {
	mc := NewMetricsCollector(16)
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	windows := []struct {
		label            string
		skipped, dropped int
	}{{"Pixel 8", 4, 2}, {"Galaxy S24", 5, 2}, {"Galaxy S24", 7, 3}, {"Pixel 8", 8, 3}}
	var total protocol.DeviceSummary
	for i, window := range windows {
		snap := mc.computeSnapshot([]*protocol.Result{compactMetricsResult(deviceResult(1, window.label, 100, start.Add(time.Duration(i)*time.Second), window.skipped, window.dropped))}, time.Second)
		merged := &total
		protocol.MergeDeviceSummaries(&merged, snap.Device)
		total = *merged
	}
	if total.SkippedTicks != 8 || total.DroppedSamples != 3 {
		t.Fatalf("run counts = %d skipped, %d dropped; want the sampler's 8 and 3", total.SkippedTicks, total.DroppedSamples)
	}
	pixel, galaxy := total.Devices["Pixel 8"], total.Devices["Galaxy S24"]
	if pixel.SkippedTicks != 5 || pixel.DroppedSamples != 2 || galaxy.SkippedTicks != 3 || galaxy.DroppedSamples != 1 {
		t.Fatalf("Pixel 8 = %d/%d, Galaxy S24 = %d/%d", pixel.SkippedTicks, pixel.DroppedSamples, galaxy.SkippedTicks, galaxy.DroppedSamples)
	}
}

// TestDeviceLabelsAreBounded: a window keeps MaxDeviceSummaryLabels device
// labels; the samples of any later one count under the overflow label, in
// the engine and in a merge across generators.
func TestDeviceLabelsAreBounded(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	var results []*protocol.Result
	for i := range protocol.MaxDeviceSummaryLabels + 10 {
		results = append(results, compactMetricsResult(deviceResult(uint64(i+1), fmt.Sprintf("device-%03d", i), float64(i), at, 0, 0)))
	}
	snap := NewMetricsCollector(16).computeSnapshot(results, time.Second)
	if got := len(snap.Device.Devices); got != protocol.MaxDeviceSummaryLabels+1 {
		t.Fatalf("%d labels kept", got)
	}
	other := snap.Device.Devices[protocol.DeviceSummaryOtherLabel]
	if other == nil || other.SampleCount != 10 || snap.Device.SampleCount != int64(protocol.MaxDeviceSummaryLabels+10) {
		t.Fatalf("overflow = %+v (total %d)", other, snap.Device.SampleCount)
	}
	// Merging a second generator's devices keeps the same bound.
	var merged *protocol.DeviceSummary
	protocol.MergeDeviceSummaries(&merged, snap.Device)
	extra := &protocol.DeviceSummary{}
	extra.AddSamples("late-device", "", []protocol.DeviceSample{{At: at, Values: map[string]float64{protocol.DeviceMetricCPUPct: 5}}})
	protocol.MergeDeviceSummaries(&merged, extra)
	if len(merged.Devices) != protocol.MaxDeviceSummaryLabels+1 || merged.Devices[protocol.DeviceSummaryOtherLabel].SampleCount != 11 {
		t.Fatalf("merged = %d labels, overflow %+v", len(merged.Devices), merged.Devices[protocol.DeviceSummaryOtherLabel])
	}
}

// flushingProtocol answers every step and holds samples taken after the
// last one until the engine flushes them.
type flushingProtocol struct {
	scriptedResultProtocol
	pending *protocol.DeviceMetrics
	flushes int
}

func (p *flushingProtocol) FlushDeviceSamples() *protocol.DeviceMetrics {
	p.flushes++
	pending := p.pending
	p.pending = nil
	return pending
}

// Samples the observer took after the virtual user's last step reach the
// window's device summary when the virtual user ends; the flushed row is no
// request and no result sink sees it.
func TestDeviceSamplesAfterTheLastStepReachTheEngine(t *testing.T) {
	at := time.Now()
	proto := &flushingProtocol{
		scriptedResultProtocol: func() *protocol.Result {
			return &protocol.Result{ActionName: "Tap", Success: true, Duration: time.Millisecond, DependencyType: "appium"}
		},
		pending: &protocol.DeviceMetrics{DeviceLabel: "Pixel 8", SampleCount: 4, SkippedTicks: 1, Samples: []protocol.DeviceSample{
			{At: at, Values: map[string]float64{protocol.DeviceMetricBatteryPct: 91}},
			{At: at.Add(time.Second), Values: map[string]float64{protocol.DeviceMetricBatteryPct: 90}},
		}, SessionRecord: map[string]any{"provider": "local", "model": "Pixel 8", "metric_sources": map[string]any{
			protocol.DeviceMetricMemPSSMB: map[string]any{"source": "mobile: getPerformanceData memoryinfo", "scope": "app", "app_note": "not found in 3 samples"},
		}}},
	}
	sink := &allResultsSink{}
	vu := &VUser{
		ID: 7, Group: "Mobile", Proto: proto, Metrics: NewMetricsCollector(64), ResultSink: sink,
		Script: &dsl.Script{Protocol: "appium", Config: dsl.ScriptConfig{RunLogic: dsl.RunLogicConfig{Iterations: 1}},
			Actions: []dsl.Action{{Name: "Tap", Type: "appium_tap", Target: "id=ok"}}},
	}
	vu.Run(context.Background())
	if proto.flushes != 1 {
		t.Fatalf("flushed %d times", proto.flushes)
	}
	var results []*protocol.Result
	for drained := false; !drained; {
		select {
		case r := <-vu.Metrics.ch:
			results = append(results, r)
		default:
			drained = true
		}
	}
	snap := vu.Metrics.computeSnapshot(results, time.Second)
	if snap.Device == nil || snap.Device.SampleCount != 2 || snap.Device.SkippedTicks != 1 {
		t.Fatalf("device summary = %+v", snap.Device)
	}
	if sessions := snap.Device.Sessions; len(sessions) != 1 || sessions[0].Group != "Mobile" || sessions[0].VUserID != 7 || !strings.Contains(string(sessions[0].Record), "not found in 3 samples") {
		t.Fatalf("flushed session record = %+v", sessions)
	}
	battery := snap.Device.Devices["Pixel 8"].Metrics[protocol.DeviceMetricBatteryPct]
	if battery == nil || battery.Last != 90 || battery.Max != 91 {
		t.Fatalf("battery = %+v", battery)
	}
	if snap.Requests != 1 || snap.ByAction["Device samples"] != nil {
		t.Fatalf("the flushed row counted as a request: %d requests, actions %v", snap.Requests, snap.ByAction)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	for _, result := range sink.results {
		if result.SampleKind == protocol.SampleKindDeviceSamples {
			t.Fatal("a result sink saw the flushed row")
		}
	}
}

// A publisher slower than the collection tick (a 5 s metrics interval over
// 1 s windows) publishes the device samples of every window since its
// previous publication, once; other readers of the latest snapshot still
// see that window's own samples, and the final publication takes the rest.
func TestDevicePublicationSpansUnpublishedWindows(t *testing.T) {
	mc := NewMetricsCollector(16)
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	window := func(i int) {
		mc.publishSnapshot([]*protocol.Result{compactMetricsResult(deviceResult(1, "Pixel 8", float64(100+i), start.Add(time.Duration(i)*time.Second), 0, 0))}, time.Second)
	}
	for i := range 5 {
		window(i)
	}
	if latest, _ := mc.LatestSnapshot(); latest.Device == nil || latest.Device.SampleCount != 1 {
		t.Fatalf("latest window = %+v", latest.Device)
	}
	published, ok := mc.LatestSnapshotTakingDevice()
	if !ok || published.Device == nil || published.Device.SampleCount != 5 {
		t.Fatalf("publication = %+v", published.Device)
	}
	mem := published.Device.Devices["Pixel 8"].Metrics[protocol.DeviceMetricMemPSSMB]
	if mem.Count != 5 || mem.Avg != 102 || mem.Max != 104 || mem.Last != 104 {
		t.Fatalf("mem = %+v", mem)
	}
	if again, _ := mc.LatestSnapshotTakingDevice(); again.Device != nil {
		t.Fatalf("a publication repeated samples: %+v", again.Device)
	}
	window(5)
	window(6)
	if rest := mc.TakeUnpublishedDevice(); rest == nil || rest.SampleCount != 2 {
		t.Fatalf("final take = %+v", rest)
	}
	if mc.TakeUnpublishedDevice() != nil {
		t.Fatal("the final take repeated samples")
	}
}

func samplerResult(sampler uint64, skipped int, flush bool) *protocol.Result {
	r := deviceResult(1, "Pixel 8", 100, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), skipped, 0)
	r.ClientMetrics.Device.Sampler = sampler
	if flush {
		r.SampleKind = protocol.SampleKindDeviceSamples
	}
	return compactMetricsResult(r)
}

// A parallel branch opens its own device session in the virtual user's
// lifetime, with its own running counts: interleaved results of the two
// samplers each count only what their own totals grew by, and each
// sampler's end-of-session flush forgets it, a record-only flush (no
// counts) included.
func TestDeviceCountersKeepParallelSamplersApartAndForgetEndedOnes(t *testing.T) {
	mc := NewMetricsCollector(16)
	var total protocol.DeviceSummary
	add := func(results ...*protocol.Result) {
		snap := mc.computeSnapshot(results, time.Second)
		merged := &total
		protocol.MergeDeviceSummaries(&merged, snap.Device)
		total = *merged
	}
	add(samplerResult(0, 10, false))
	add(samplerResult(7, 3, false))
	add(samplerResult(0, 11, false))
	add(samplerResult(7, 5, false))
	if total.SkippedTicks != 16 {
		t.Fatalf("skipped = %d; want the parent's 11 and the branch's 5", total.SkippedTicks)
	}
	add(samplerResult(7, 6, true))
	if total.SkippedTicks != 17 || len(mc.deviceCounters) != 1 {
		t.Fatalf("after the branch's flush: skipped %d, %d samplers remembered", total.SkippedTicks, len(mc.deviceCounters))
	}
	// The virtual user's record-only flush carries no counts: it adds none
	// and leaves nothing behind.
	recordOnly := compactMetricsResult(&protocol.Result{SampleKind: protocol.SampleKindDeviceSamples, VUserLifetime: 1,
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{DeviceLabel: "Pixel 8"}}})
	add(recordOnly)
	if total.SkippedTicks != 17 || len(mc.deviceCounters) != 0 {
		t.Fatalf("after the record-only flush: skipped %d, %d samplers remembered", total.SkippedTicks, len(mc.deviceCounters))
	}
}

// A flushed session record is published as a step's protocol evidence
// would be: scrubbed under the publication redaction config, with no
// scrub marker inside the record, and not at all while runtime
// credentials cannot be redacted.
func TestFlushedSessionRecordIsPublishedLikeStepEvidence(t *testing.T) {
	config, err := NewRedactionConfig([]RedactionRule{{Pattern: "customer-[0-9]+", Replacement: "CUSTOMER"}})
	if err != nil {
		t.Fatal(err)
	}
	record := map[string]any{"provider": "local", "model": "Pixel 8", "app_package": "com.customer-42.app",
		"metric_sources": map[string]any{protocol.DeviceMetricCPUPct: map[string]any{"source": "mobile: shell top", "note": "customer-42 seen"}}}
	vu := &VUser{ID: 1, Group: "Mobile", RedactionConfig: config}
	published := vu.publishableDeviceSessionRecord(record)
	if published == nil || published["app_package"] != "com.CUSTOMER.app" {
		t.Fatalf("published = %v", published)
	}
	if note := published["metric_sources"].(map[string]any)[protocol.DeviceMetricCPUPct].(map[string]any)["note"]; note != "CUSTOMER seen" {
		t.Fatalf("note = %v", note)
	}
	if _, marked := published[ProtocolEvidenceAuthoredRequestMarker]; marked {
		t.Fatal("a scrub marker landed inside the record")
	}
	if record["app_package"] != "com.customer-42.app" {
		t.Fatal("publishing changed the sampler's record")
	}
	blocked := &VUser{ID: 1, Group: "Mobile", RedactionConfig: config, runtimeCredentialRedactionErr: fmt.Errorf("runtime credential cannot be redacted")}
	if got := blocked.publishableDeviceSessionRecord(record); got != nil {
		t.Fatalf("published while credentials cannot be redacted: %v", got)
	}
}

// crashResult is a device step carrying its session's crash running totals.
func crashResult(lifetime uint64, label string, crashes, notResponding int) *protocol.Result {
	return &protocol.Result{
		ActionName: "Tap", Success: crashes == 0, Duration: 300 * time.Millisecond, DependencyType: "appium", VUserLifetime: lifetime,
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{
			DeviceLabel: label, CrashWatch: true, AppCrashes: crashes, AppNotResponding: notResponding,
		}},
	}
}

// Crashes and not-responding events count into the window that reported
// them, per device label, from each session's running totals; the merged
// windows give the run total and the per-window running totals.
func TestDeviceCrashCountsAreWindowCountsWithRunningTotals(t *testing.T) {
	mc := NewMetricsCollector(16)
	var windows []*protocol.DeviceSummary
	for _, results := range [][]*protocol.Result{
		{crashResult(1, "Pixel 8", 0, 0), crashResult(2, "Galaxy S24", 0, 0)},
		{crashResult(1, "Pixel 8", 1, 0)},
		// A step without the watch (no crash counts) keeps the totals.
		{deviceResult(1, "Pixel 8", 100, time.Now(), 0, 0), crashResult(2, "Galaxy S24", 0, 1)},
		{crashResult(1, "Pixel 8", 2, 0)},
	} {
		snap := mc.computeSnapshot(compactAll(results), time.Second)
		windows = append(windows, snap.Device)
	}
	if windows[0] == nil || !windows[0].Devices["Pixel 8"].CrashWatch || windows[0].AppCrashes != 0 {
		t.Fatalf("first window = %+v", windows[0])
	}
	if windows[1].AppCrashes != 1 || windows[1].Devices["Pixel 8"].AppCrashes != 1 {
		t.Fatalf("second window = %+v", windows[1])
	}
	if windows[2].AppCrashes != 0 || windows[2].AppNotResponding != 1 || windows[2].Devices["Galaxy S24"].AppNotResponding != 1 {
		t.Fatalf("third window = %+v", windows[2])
	}
	if windows[3].AppCrashes != 1 {
		t.Fatalf("fourth window = %+v", windows[3])
	}
	var run *protocol.DeviceSummary
	for _, window := range windows {
		protocol.MergeDeviceSummaries(&run, window)
	}
	if run.AppCrashes != 2 || run.AppNotResponding != 1 || run.Devices["Pixel 8"].AppCrashes != 2 {
		t.Fatalf("run = %+v", run)
	}
	running := protocol.DeviceCrashRunningTotals(windows)
	if got := running[0]["Pixel 8"]; got.AppCrashes != 0 {
		t.Fatalf("running[0] = %v", running[0])
	}
	if got := running[2]["Pixel 8"]; got.AppCrashes != 1 {
		t.Fatalf("running[2] = %v", running[2])
	}
	if pixel, galaxy := running[3]["Pixel 8"], running[3]["Galaxy S24"]; pixel.AppCrashes != 2 || galaxy.AppNotResponding != 1 {
		t.Fatalf("running[3] = %v", running[3])
	}
	// Root-cause analysis reads each window's own counts.
	counts := protocol.DeviceCrashWindowCounts(windows)
	if counts[0]["Pixel 8"].AppCrashes != 0 || counts[1]["Pixel 8"].AppCrashes != 1 || counts[2]["Pixel 8"].AppCrashes != 0 || counts[3]["Pixel 8"].AppCrashes != 1 ||
		counts[2]["Galaxy S24"].AppNotResponding != 1 || counts[3]["Galaxy S24"].AppNotResponding != 0 {
		t.Fatalf("window counts = %v", counts)
	}
	// A watched session without a device label and without a crash lists
	// no device; one with a crash counts under "unknown".
	snap := mc.computeSnapshot(compactAll([]*protocol.Result{crashResult(3, "", 0, 0)}), time.Second)
	if snap.Device != nil && len(snap.Device.Devices) > 0 {
		t.Fatalf("an unlabeled quiet session listed a device: %+v", snap.Device.Devices)
	}
	snap = mc.computeSnapshot(compactAll([]*protocol.Result{crashResult(3, "", 1, 0)}), time.Second)
	if snap.Device == nil || snap.Device.Devices[protocol.DeviceSummaryUnknownLabel] == nil || snap.Device.AppCrashes != 1 {
		t.Fatalf("an unlabeled crash: %+v", snap.Device)
	}
}

// An observer that cannot detect a frozen app says so in the window's
// summary, and the mark survives the compaction, the wire and the merge; a
// device without it (Android, an older generator) keeps a measured zero.
func TestNoHangWatchReachesTheMergedSummary(t *testing.T) {
	mc := NewMetricsCollector(16)
	ipad := crashResult(1, "iPad Air", 1, 0)
	ipad.ClientMetrics.Device.NoHangWatch = true
	snap := mc.computeSnapshot(compactAll([]*protocol.Result{ipad, crashResult(2, "Pixel 8", 0, 0)}), time.Second)
	raw, version := protocol.EncodeDeviceSummary(snap.Device)
	var run *protocol.DeviceSummary
	protocol.MergeDeviceSummaries(&run, protocol.DecodeDeviceSummary(raw, version))
	// A later window without the mark does not take it back.
	later := &protocol.DeviceSummary{}
	later.AddCrashCounts("iPad Air", true, false, 0, 0)
	protocol.MergeDeviceSummaries(&run, later)
	for label, want := range map[string]struct {
		noHang, hangMeasured bool
		crashes              int64
	}{"iPad Air": {true, false, 1}, "Pixel 8": {false, true, 0}} {
		device := run.Devices[label]
		if device == nil || device.NoHangWatch != want.noHang || device.HangMeasured() != want.hangMeasured || !device.CrashMeasured() || device.AppCrashes != want.crashes {
			t.Errorf("%s: %+v", label, device)
		}
	}
	// An event counted on such a label is still an event.
	run.AddCrashCounts("iPad Air", true, true, 0, 1)
	if !run.Devices["iPad Air"].HangMeasured() {
		t.Error("a counted not-responding event reads as not measured")
	}
}

// Past maxDeviceCounterSessions the collector evicts the least recently
// updated sessions. A brand-new session's first reading counts its crashes;
// an evicted session that reports again continues from its evicted crash
// totals instead of counting them again (no phantom crashes), while its
// skipped and dropped totals count again once, as before.
func TestDeviceCounterEvictionNeverCountsACrashTwice(t *testing.T) {
	mc := NewMetricsCollector(16)
	window := func(results ...*protocol.Result) *protocol.DeviceSummary {
		t.Helper()
		snap := mc.computeSnapshot(compactAll(results), time.Second)
		if snap.Device == nil {
			return &protocol.DeviceSummary{}
		}
		return snap.Device
	}
	// A new session's first reading counts.
	if got := window(crashResult(1, "Pixel 8", 3, 1)); got.AppCrashes != 3 || got.AppNotResponding != 1 {
		t.Fatalf("new session's first reading: %+v", got)
	}
	// A quiet sampler with skipped ticks, and enough other sessions to fill
	// the map; lifetime 3 keeps reporting, so it is the most recent.
	window(deviceResult(2, "Pixel 8", 100, time.Now(), 5, 0))
	fill := make([]*protocol.Result, 0, maxDeviceCounterSessions)
	for lifetime := uint64(3); lifetime < maxDeviceCounterSessions+1; lifetime++ {
		fill = append(fill, crashResult(lifetime, "Other", 0, 0))
	}
	window(fill...)
	window(crashResult(3, "Other", 0, 0))
	if len(mc.deviceCounters) != maxDeviceCounterSessions {
		t.Fatalf("%d sessions remembered, want %d", len(mc.deviceCounters), maxDeviceCounterSessions)
	}
	// One more session evicts the least recently updated eighth.
	if got := window(crashResult(100000, "Galaxy S24", 2, 0)); got.AppCrashes != 2 {
		t.Fatalf("new session after the cap: %+v", got)
	}
	if len(mc.deviceCounters) != maxDeviceCounterSessions-maxDeviceCounterSessions/8+1 {
		t.Fatalf("%d sessions remembered after eviction", len(mc.deviceCounters))
	}
	for _, lifetime := range []uint64{1, 2} {
		if _, kept := mc.deviceCounters[deviceCounterKey{lifetime: lifetime}]; kept {
			t.Fatalf("lifetime %d, among the least recently updated, was not evicted", lifetime)
		}
	}
	if _, kept := mc.deviceCounters[deviceCounterKey{lifetime: 3}]; !kept {
		t.Fatal("the most recently updated session was evicted")
	}
	// Only a session that counted something leaves a baseline.
	if _, ok := mc.deviceCrashBaselines[deviceCounterKey{lifetime: 1}]; !ok || len(mc.deviceCrashBaselines) != 1 {
		t.Fatalf("baselines %v", mc.deviceCrashBaselines)
	}
	// The evicted session reports its unchanged totals: nothing new.
	if got := window(crashResult(1, "Pixel 8", 3, 1)); got.AppCrashes != 0 || got.AppNotResponding != 0 {
		t.Fatalf("evicted session counted its totals again: %+v", got)
	}
	if len(mc.deviceCrashBaselines) != 0 {
		t.Fatalf("the baseline was not taken up: %v", mc.deviceCrashBaselines)
	}
	// Then counts only what its totals grow by.
	if got := window(crashResult(1, "Pixel 8", 4, 1)); got.AppCrashes != 1 || got.AppNotResponding != 0 {
		t.Fatalf("after the evicted session's next crash: %+v", got)
	}
	// Skipped ticks keep their semantics: an evicted sampler's total counts
	// again once.
	if got := window(deviceResult(2, "Pixel 8", 100, time.Now(), 6, 0)); got.SkippedTicks != 6 {
		t.Fatalf("evicted sampler's skipped ticks = %d, want 6", got.SkippedTicks)
	}

	// The baselines are bounded too: the least recently updated go first.
	mc = NewMetricsCollector(16)
	mc.deviceCounters = make(map[deviceCounterKey]deviceCounterReading, maxDeviceCounterSessions)
	mc.deviceCrashBaselines = make(map[deviceCounterKey]deviceCrashBaseline, maxDeviceEvictedSessions)
	for i := range maxDeviceEvictedSessions {
		mc.deviceCrashBaselines[deviceCounterKey{lifetime: uint64(i + 1)}] = deviceCrashBaseline{crashes: 1, updated: uint64(i + 1)}
	}
	for i := range maxDeviceCounterSessions {
		lifetime := uint64(maxDeviceEvictedSessions + i + 1)
		mc.deviceCounters[deviceCounterKey{lifetime: lifetime}] = deviceCounterReading{crashes: 1, updated: lifetime}
	}
	mc.evictDeviceCounters()
	if len(mc.deviceCrashBaselines) != maxDeviceEvictedSessions-maxDeviceEvictedSessions/8 {
		t.Fatalf("%d baselines kept", len(mc.deviceCrashBaselines))
	}
	if _, kept := mc.deviceCrashBaselines[deviceCounterKey{lifetime: 1}]; kept {
		t.Fatal("the oldest baseline was kept")
	}
	if _, kept := mc.deviceCrashBaselines[deviceCounterKey{lifetime: maxDeviceEvictedSessions + 1}]; !kept {
		t.Fatal("a just-evicted session left no baseline")
	}
}

func compactAll(results []*protocol.Result) []*protocol.Result {
	for i, result := range results {
		results[i] = compactMetricsResult(result)
	}
	return results
}

// deviceLogProtocol hands over a kept device log at teardown.
type deviceLogProtocol struct {
	scriptedResultProtocol
	logs []protocol.DeviceLogArtifact
}

func (p *deviceLogProtocol) TakeDeviceLogArtifacts() []protocol.DeviceLogArtifact {
	logs := p.logs
	p.logs = nil
	return logs
}

// deviceLogSink keeps device logs only (no device artifact sink: a run
// whose video and screenshots go nowhere).
type deviceLogSink struct {
	logs []ScrubbedDeviceLog
}

// countingDeviceLogSink also counts the device artifacts left out.
type countingDeviceLogSink struct {
	deviceLogSink
	omitted []protocol.DeviceArtifact
}

func (s *countingDeviceLogSink) RecordDeviceArtifact(artifact protocol.DeviceArtifact) error {
	s.omitted = append(s.omitted, artifact)
	return nil
}

func (s *deviceLogSink) RecordResult(*protocol.Result) error { return nil }

func (s *deviceLogSink) RecordDeviceLogArtifact(log ScrubbedDeviceLog) error {
	s.logs = append(s.logs, log)
	return nil
}

// Every line of a kept device log is scrubbed before the log leaves the
// virtual user, and none leaves while runtime credentials cannot be
// redacted.
func TestDeviceLogIsScrubbed(t *testing.T) {
	config, err := NewRedactionConfig([]RedactionRule{{Pattern: "customer-[0-9]+", Replacement: "CUSTOMER"}})
	if err != nil {
		t.Fatal(err)
	}
	raw := func() []protocol.DeviceLogArtifact {
		return []protocol.DeviceLogArtifact{{
			Kind: protocol.ArtifactDeviceLog, DeviceLabel: "Pixel 8", LogType: "logcat", App: "com.example.customer-7",
			Apps: []string{"com.example.customer-7", "com.example.other"}, Recording: strings.Repeat("a", 32), Sequence: 1,
			Clock: protocol.DeviceLogClock{Unavailable: "the device time could not be read: hub said customer-9 has no device"},
			Head:  []string{"12-20 10:26:10.403 100 100 I Synthetic: signed in as customer-42"},
			Tail:  []string{"12-20 10:26:11.403 100 100 I Synthetic: login password=synthetic-pass-1"},
		}, {
			Kind: protocol.ArtifactDeviceLog, Recording: strings.Repeat("b", 32), Sequence: 1, OmittedReason: protocol.DeviceEvidenceOmittedLogUnreadable,
		}}
	}
	sink := &countingDeviceLogSink{}
	vu := &VUser{ID: 3, Group: "Mobile", RedactionConfig: config, Proto: &deviceLogProtocol{logs: raw()}}
	vu.handOffDeviceLogs(sink)
	if len(sink.logs) != 1 {
		t.Fatalf("%d logs handed over", len(sink.logs))
	}
	text := string(sink.logs[0].Text)
	if strings.Contains(text, "customer-42") || !strings.Contains(text, "signed in as CUSTOMER") || strings.Contains(text, "synthetic-pass-1") {
		t.Fatalf("log not scrubbed: %q", text)
	}
	if sink.logs[0].Kind != protocol.ArtifactDeviceLog || sink.logs[0].VUserID != 3 || sink.logs[0].DeviceLabel != "Pixel 8" {
		t.Fatalf("log = %+v", sink.logs[0])
	}
	// The clock's reason and the app names leave scrubbed too.
	if got := sink.logs[0]; strings.Contains(got.Clock.Unavailable, "customer-9") || got.App != "com.example.CUSTOMER" || got.Apps[0] != "com.example.CUSTOMER" || got.Apps[1] != "com.example.other" {
		t.Fatalf("log text fields not scrubbed: %+v", got)
	}
	// A log the protocol could not keep is counted, with no text.
	if len(sink.omitted) != 1 || sink.omitted[0].Kind != protocol.ArtifactDeviceLog || sink.omitted[0].OmittedReason != protocol.DeviceEvidenceOmittedLogUnreadable ||
		sink.omitted[0].Recording != strings.Repeat("b", 32) || sink.omitted[0].Group != "Mobile" || sink.omitted[0].VUserID != 3 {
		t.Fatalf("omitted %+v", sink.omitted)
	}
	blockedSink := &countingDeviceLogSink{}
	blocked := &VUser{ID: 3, Group: "Mobile", RedactionConfig: config, Proto: &deviceLogProtocol{logs: raw()}, runtimeCredentialRedactionErr: fmt.Errorf("runtime credential cannot be redacted")}
	blocked.handOffDeviceLogs(blockedSink)
	if len(blockedSink.logs) != 0 {
		t.Fatalf("handed over while credentials cannot be redacted: %d", len(blockedSink.logs))
	}
	// Each is counted instead: handoff_failed, or the protocol's own reason.
	if len(blockedSink.omitted) != 2 || blockedSink.omitted[0].OmittedReason != protocol.DeviceEvidenceOmittedHandoff || blockedSink.omitted[1].OmittedReason != protocol.DeviceEvidenceOmittedLogUnreadable {
		t.Fatalf("omitted while credentials cannot be redacted: %+v", blockedSink.omitted)
	}
}

// closedDeviceLogProtocol also hands over the logs of sessions a renewal
// replaced.
type closedDeviceLogProtocol struct {
	deviceLogProtocol
	closed []protocol.DeviceLogArtifact
}

func (p *closedDeviceLogProtocol) TakeClosedDeviceLogArtifacts() []protocol.DeviceLogArtifact {
	logs := p.closed
	p.closed = nil
	return logs
}

// A scrubbed log keeps its session's identity and clock, and its archive
// artifact describes it: lines counted (a last line without a newline
// too), what the bound left out, the clock, the app.
func TestScrubbedDeviceLogArtifact(t *testing.T) {
	offset, zone := int64(-750), 330
	recording := strings.Repeat("e", 32)
	measured := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	closed := protocol.DeviceLogArtifact{
		Kind: protocol.ArtifactDeviceLog, Platform: "android", LogType: "logcat", App: "com.example.app", Apps: []string{"com.example.app", "com.example.other"},
		Recording: recording, Sequence: 1, Clock: protocol.DeviceLogClock{OffsetMs: &offset, DeviceUTCOffsetMinutes: &zone, MeasuredAt: measured, ErrorMs: 12},
		Head: []string{"12-20 15:30:00.000 1 1 I T: first", "12-20 15:30:01.000 1 1 I T: second"}, OmittedLines: 4, OmittedBytes: 400,
		StartedAt: measured, EndedAt: measured.Add(time.Minute),
	}
	open := closed
	open.Recording, open.Sequence, open.Head = strings.Repeat("f", 32), 1, []string{"12-20 15:31:00.000 1 1 I T: renewed"}
	sink := &deviceLogSink{}
	proto := &closedDeviceLogProtocol{deviceLogProtocol: deviceLogProtocol{logs: []protocol.DeviceLogArtifact{open}}, closed: []protocol.DeviceLogArtifact{closed}}
	vu := &VUser{ID: 4, Group: "Mobile", Proto: proto}
	// A renewal hands over the replaced session's log at once; the open
	// session's waits for the virtual user's end.
	vu.handOffClosedDeviceLogs(sink)
	if len(sink.logs) != 1 || sink.logs[0].Recording != recording {
		t.Fatalf("after the renewal: %+v", sink.logs)
	}
	vu.handOffDeviceLogs(sink)
	if len(sink.logs) != 2 || sink.logs[1].Recording != open.Recording {
		t.Fatalf("at the end: %+v", sink.logs)
	}
	artifact := sink.logs[0].Artifact()
	if artifact.Kind != protocol.ArtifactDeviceLog || artifact.Recording != recording || artifact.Sequence != 1 || artifact.Group != "Mobile" || artifact.VUserID != 4 ||
		artifact.Bytes != int64(len(sink.logs[0].Text)) || artifact.ContentType != "text/plain; charset=utf-8" || !artifact.StartedAt.Equal(measured) {
		t.Fatalf("artifact %+v", artifact)
	}
	info := artifact.Log
	if info == nil || info.Lines != 3 || info.OmittedLines != 4 || info.App != "com.example.app" || len(info.Apps) != 2 || !info.Known() || *info.OffsetMs != -750 || *info.DeviceUTCOffsetMinutes != 330 || info.ErrorMs != 12 {
		t.Fatalf("info %+v", info)
	}
	if lines := (ScrubbedDeviceLog{Text: []byte("a\nb")}).Artifact().Log.Lines; lines != 2 {
		t.Fatalf("a last line without a newline: %d lines", lines)
	}
	if lines := (ScrubbedDeviceLog{}).Artifact().Log.Lines; lines != 0 {
		t.Fatalf("an empty log: %d lines", lines)
	}
}

// The snapshot ring's size estimate counts a window's flushed session
// records (up to 32 of 8 KiB), not only its labels and metrics.
func TestMetricsSnapshotEstimateCountsDeviceSessions(t *testing.T) {
	plain := &protocol.DeviceSummary{}
	plain.AddSamples("Pixel 8", "com.example.app", []protocol.DeviceSample{{At: time.Unix(1, 0), Values: map[string]float64{protocol.DeviceMetricCPUPct: 5}}})
	withSessions := plain.Clone()
	recordBytes := 0
	for vuser := range protocol.MaxDeviceSummarySessions {
		withSessions.AddSession("pixel", vuser, time.Unix(2, 0), map[string]any{"provider": "local", "note": strings.Repeat("x", 7*1024)})
	}
	if len(withSessions.Sessions) != protocol.MaxDeviceSummarySessions {
		t.Fatalf("kept %d session records", len(withSessions.Sessions))
	}
	for _, session := range withSessions.Sessions {
		recordBytes += len(session.Record)
	}
	added := estimateMetricsSnapshotBytes(MetricsSnapshot{Device: withSessions}) - estimateMetricsSnapshotBytes(MetricsSnapshot{Device: plain})
	if added < recordBytes {
		t.Fatalf("32 session records of %d bytes added %d to the estimate", recordBytes, added)
	}
}

// What the freeze check showed, and the iPad's model, reach the summary.
func TestHangPendingReachesTheMergedSummary(t *testing.T) {
	mc := NewMetricsCollector(16)
	ipad := crashResult(1, "iOS 26.1 · tag", 0, 0)
	ipad.ClientMetrics.Device.NoHangPending = true
	ipad.ClientMetrics.Device.DeviceModel = "iPad15,3"
	snap := mc.computeSnapshot(compactAll([]*protocol.Result{ipad}), time.Second)
	raw, version := protocol.EncodeDeviceSummary(snap.Device)
	var run *protocol.DeviceSummary
	protocol.MergeDeviceSummaries(&run, protocol.DecodeDeviceSummary(raw, version))
	device := run.Devices["iOS 26.1 · tag"]
	if device == nil || device.DeviceModel != "iPad15,3" || device.HangMeasured() {
		t.Fatalf("pending: %+v", device)
	}
	later := &protocol.DeviceSummary{}
	later.AddCrashCounts("iOS 26.1 · tag", true, false, 0, 0)
	later.AddHangCheck("iOS 26.1 · tag", "", false, true)
	protocol.MergeDeviceSummaries(&run, later)
	if !run.Devices["iOS 26.1 · tag"].HangMeasured() {
		t.Fatalf("proved: %+v", run.Devices["iOS 26.1 · tag"])
	}
}
