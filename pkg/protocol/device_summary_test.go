package protocol

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func sessionRecordOfBytes(n int) map[string]any {
	return map[string]any{"provider": "local", "model": "Pixel 8", "note": strings.Repeat("n", n)}
}

// Flushed session records never cost a window its device series: a summary
// over the wire budget sheds them first, oldest first, and counts them;
// records past the cap, in one window or a merge, are counted too; only a
// summary whose samples and counts alone are over is not sent.
func TestDeviceSessionRecordsYieldToTheSeries(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	summary := &DeviceSummary{}
	summary.AddSamples("Pixel 8", "com.example.app", []DeviceSample{{At: at, Values: map[string]float64{DeviceMetricCPUPct: 12}}})
	summary.AddCounters("Pixel 8", 3, 1)
	for vuser := range MaxDeviceSummarySessions {
		summary.AddSession("mobile", vuser, at.Add(time.Duration(vuser)*time.Second), sessionRecordOfBytes(maxDeviceSessionRecordBytes-60))
	}
	if len(summary.Sessions) != MaxDeviceSummarySessions || summary.SessionsDropped != 0 {
		t.Fatalf("kept %d sessions, dropped %d", len(summary.Sessions), summary.SessionsDropped)
	}
	raw, version := EncodeDeviceSummary(summary)
	if raw == "" || len(raw) > MaxDeviceSummaryBytes {
		t.Fatalf("encoded %d bytes", len(raw))
	}
	decoded := DecodeDeviceSummary(raw, version)
	if decoded == nil || decoded.SampleCount != 1 || decoded.SkippedTicks != 3 || decoded.DroppedSamples != 1 {
		t.Fatalf("the series did not survive: %+v", decoded)
	}
	kept := len(decoded.Sessions)
	if kept == 0 || kept == MaxDeviceSummarySessions || decoded.SessionsDropped != int64(MaxDeviceSummarySessions-kept) {
		t.Fatalf("kept %d sessions, counted %d dropped", kept, decoded.SessionsDropped)
	}
	if decoded.Sessions[0].VUserID == 0 {
		t.Fatal("the oldest record was kept over newer ones")
	}
	if len(summary.Sessions) != MaxDeviceSummarySessions {
		t.Fatal("encoding shed the caller's records")
	}

	// Past the cap: in one window, and in a merge of two.
	window := &DeviceSummary{}
	for vuser := range MaxDeviceSummarySessions + 5 {
		window.AddSession("mobile", vuser, at, sessionRecordOfBytes(10))
	}
	window.AddSession("mobile", 1, at.Add(time.Minute), sessionRecordOfBytes(20))
	if len(window.Sessions) != MaxDeviceSummarySessions || window.SessionsDropped != 5 || !strings.Contains(string(window.Sessions[1].Record), strings.Repeat("n", 20)) {
		t.Fatalf("window kept %d, dropped %d", len(window.Sessions), window.SessionsDropped)
	}
	other := &DeviceSummary{}
	for vuser := range 10 {
		other.AddSession("tablet", vuser, at, sessionRecordOfBytes(10))
	}
	var merged *DeviceSummary
	MergeDeviceSummaries(&merged, window)
	MergeDeviceSummaries(&merged, other)
	if len(merged.Sessions) != MaxDeviceSummarySessions || merged.SessionsDropped != 15 {
		t.Fatalf("merged kept %d, dropped %d", len(merged.Sessions), merged.SessionsDropped)
	}

	// Samples and counts alone over the budget: nothing is sent.
	huge := &DeviceSummary{}
	for label := range MaxDeviceSummaryLabels {
		values, sources := map[string]float64{}, map[string]string{}
		for metric := range MaxDeviceSummaryMetrics {
			name := fmt.Sprintf("metric_%0*d", maxDeviceSummaryTextBytes-7, metric)
			values[name], sources[name] = 1, strings.Repeat("s", maxDeviceSummaryTextBytes)
		}
		huge.AddSamples(fmt.Sprintf("device %0*d", maxDeviceSummaryTextBytes-7, label), "", []DeviceSample{{At: at, Values: values, Sources: sources}})
	}
	if raw, _ := EncodeDeviceSummary(huge); raw != "" {
		t.Fatalf("an over-budget series was sent (%d bytes)", len(raw))
	}
}

// A step's measures (an app launch's time) count in the device's metrics,
// not as sample rounds, and survive the collector's copy and a retry.
func TestDeviceSummaryCountsStepMeasures(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	measure := func(ms float64) DeviceSample {
		return DeviceSample{At: at, Values: map[string]float64{DeviceMetricLaunchColdMs: ms}, Sources: map[string]string{DeviceMetricLaunchColdMs: "appium_launch_app"}}
	}
	var summary DeviceSummary
	summary.AddMeasures("Pixel", "com.example", []DeviceSample{measure(500), measure(700)})
	metric := summary.Devices["Pixel"].Metrics[DeviceMetricLaunchColdMs]
	if summary.SampleCount != 0 || summary.Devices["Pixel"].SampleCount != 0 || metric == nil || metric.Count != 2 || metric.Avg != 600 || metric.Max != 700 || metric.Source != "appium_launch_app" {
		t.Fatalf("summary %+v, metric %+v", summary, metric)
	}
	if summary.Empty() {
		t.Fatal("a summary with a launch time is empty")
	}
	compact := CompactDeviceMetrics(&DeviceMetrics{DeviceLabel: "Pixel", Measures: []DeviceSample{measure(500)}})
	if len(compact.Measures) != 1 || compact.Measures[0].Values[DeviceMetricLaunchColdMs] != 500 {
		t.Fatalf("compact %+v", compact)
	}
	earlier := &Result{ClientMetrics: &ClientMetrics{Device: &DeviceMetrics{Measures: []DeviceSample{measure(400)}}}}
	later := &Result{ClientMetrics: &ClientMetrics{Device: &DeviceMetrics{Measures: []DeviceSample{measure(450)}}}}
	CarryDeviceSamples(earlier, later)
	if got := later.ClientMetrics.Device.Measures; len(got) != 2 || got[0].Values[DeviceMetricLaunchColdMs] != 400 {
		t.Fatalf("carried %+v", got)
	}
	if clone := later.ClientMetrics.Device.Clone(); &clone.Measures[0] == &later.ClientMetrics.Device.Measures[0] {
		t.Fatal("the clone shares its measures")
	}
}

// A 96-rune label of 4-byte runes, as a session record may hold, keeps its
// trailing device tag in the summary, so two such devices stay apart.
func TestDeviceSummaryKeepsTheTagOfALongMultibyteLabel(t *testing.T) {
	stem := strings.Repeat("\U0001F4F1", 86)
	first, second := stem+" · 0a1b2c", stem+" · 3d4e5f"
	summary := &DeviceSummary{}
	at := time.Unix(1_700_000_000, 0).UTC()
	summary.AddSamples(first, "", []DeviceSample{{At: at, Values: map[string]float64{DeviceMetricMemPSSMB: 1}}})
	summary.AddSamples(second, "", []DeviceSample{{At: at, Values: map[string]float64{DeviceMetricMemPSSMB: 2}}})
	if len(summary.Devices) != 2 || summary.Devices[first] == nil || summary.Devices[second] == nil {
		t.Fatalf("labels = %v; want both tagged labels kept whole", DeviceSummaryLabels(summary))
	}
}
