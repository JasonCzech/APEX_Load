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
