package protocol

import (
	"slices"
	"testing"
	"time"
)

func TestDeviceOnlyClientMetricsAreNotBrowserMetrics(t *testing.T) {
	device := &ClientMetrics{Device: &DeviceMetrics{SampleCount: 1, Samples: []DeviceSample{{At: time.Now(), Values: map[string]float64{DeviceMetricMemPSSMB: 58}}}}}
	if device.HasBrowserMetrics() {
		t.Fatal("device samples count as browser metrics")
	}
	if (*ClientMetrics)(nil).HasBrowserMetrics() || !(&ClientMetrics{FCPMs: 1}).HasBrowserMetrics() || !(&ClientMetrics{BrowserEngine: "chromium", Device: device.Device}).HasBrowserMetrics() {
		t.Fatal("HasBrowserMetrics misreads browser measures")
	}
	clone := device.Device.Clone()
	clone.Samples[0].Values[DeviceMetricMemPSSMB] = 1
	if device.Device.Samples[0].Values[DeviceMetricMemPSSMB] != 58 {
		t.Fatal("the clone shares its samples' values")
	}
	if (*DeviceMetrics)(nil).Clone() != nil {
		t.Fatal("nil clone")
	}
}

// Carried samples that do not fit are counted on the result that would
// have carried them; the observer's running drop count is left as it is,
// so it never goes down from one step to the next.
func TestCarriedSamplesThatDoNotFitAreCountedApart(t *testing.T) {
	samples := func(n int) []DeviceSample {
		out := make([]DeviceSample, n)
		for i := range out {
			out[i] = DeviceSample{At: time.Unix(int64(i), 0)}
		}
		return out
	}
	earlier := &Result{ClientMetrics: &ClientMetrics{Device: &DeviceMetrics{Samples: samples(100), SampleCount: 100, DroppedSamples: 4}}}
	later := &Result{ClientMetrics: &ClientMetrics{Device: &DeviceMetrics{Samples: samples(50), SampleCount: 150, DroppedSamples: 4}}}
	CarryDeviceSamples(earlier, later)
	device := later.ClientMetrics.Device
	if len(device.Samples) != MaxCarriedDeviceSamples || device.TrimmedSamples != 30 || device.DroppedSamples != 4 || device.SampleCount != 150 {
		t.Fatalf("samples %d, trimmed %d, dropped %d, count %d", len(device.Samples), device.TrimmedSamples, device.DroppedSamples, device.SampleCount)
	}
	if earlier.ClientMetrics.Device != nil {
		t.Fatal("the retried attempt kept its samples")
	}
}

// A failed, retried attempt's background crash (its evidence and warning)
// goes to the published attempt, marked from_earlier_attempt; one that has
// its own keeps the most recent earlier excerpt as earlier_attempt, never
// a chain.
func TestCarryKeepsABackgroundCrash(t *testing.T) {
	background := func(r *Result) map[string]any {
		excerpt, _ := r.ProtocolEvidence[DeviceBackgroundCrashEvidenceKey].(map[string]any)
		return excerpt
	}
	first := &Result{WarningCodes: []string{WarningBackgroundAppCrash}, ProtocolEvidence: map[string]any{DeviceBackgroundCrashEvidenceKey: map[string]any{"app": "com.example.a", "relaunch": "skipped: not in front"}}}
	second := &Result{}
	CarryDeviceSamples(first, second)
	if !slices.Contains(second.WarningCodes, WarningBackgroundAppCrash) || background(second)["app"] != "com.example.a" || background(second)["from_earlier_attempt"] != true {
		t.Fatalf("second = %v, %v", second.WarningCodes, second.ProtocolEvidence)
	}
	// Three attempts, each with its own: the published one keeps only the
	// one before it.
	attempts := []*Result{}
	for _, app := range []string{"com.example.a", "com.example.b", "com.example.c"} {
		attempts = append(attempts, &Result{WarningCodes: []string{WarningBackgroundAppCrash}, ProtocolEvidence: map[string]any{DeviceBackgroundCrashEvidenceKey: map[string]any{"app": app}}})
	}
	CarryDeviceSamples(attempts[0], attempts[1])
	CarryDeviceSamples(attempts[1], attempts[2])
	last := background(attempts[2])
	earlier, _ := last["earlier_attempt"].(map[string]any)
	if len(attempts[2].WarningCodes) != 1 || last["app"] != "com.example.c" || earlier["app"] != "com.example.b" || earlier["earlier_attempt"] != nil || last["from_earlier_attempt"] != nil {
		t.Fatalf("last = %v", last)
	}
	// An attempt with none after one that carried: only the most recent
	// excerpt moves over.
	fourth := &Result{}
	CarryDeviceSamples(attempts[2], fourth)
	if moved := background(fourth); moved["app"] != "com.example.c" || moved["earlier_attempt"] != nil || moved["from_earlier_attempt"] != true {
		t.Fatalf("fourth = %v", moved)
	}
}

// A retried attempt's mark that a frozen app is not detected goes to the
// later attempt with its crash counts.
func TestCarryKeepsNoHangWatch(t *testing.T) {
	result := func(device *DeviceMetrics) *Result { return &Result{ClientMetrics: &ClientMetrics{Device: device}} }
	later := result(&DeviceMetrics{})
	CarryDeviceSamples(result(&DeviceMetrics{CrashWatch: true, NoHangWatch: true}), later)
	if device := later.ClientMetrics.Device; !device.CrashWatch || !device.NoHangWatch {
		t.Fatalf("%+v", device)
	}
}

// A retried attempt's device record and sample-timeout warning go to the
// later attempt, which keeps its own record if it has one.
func TestCarryKeepsTheDeviceRecordAndWarning(t *testing.T) {
	earlier := &Result{WarningCodes: []string{"other", WarningDeviceSampleTimedOut}, ProtocolEvidence: map[string]any{DeviceObserverEvidenceKey: "first", "device_step": "x"}}
	later := &Result{}
	CarryDeviceSamples(earlier, later)
	if len(later.WarningCodes) != 1 || later.WarningCodes[0] != WarningDeviceSampleTimedOut || later.ProtocolEvidence[DeviceObserverEvidenceKey] != "first" || len(later.ProtocolEvidence) != 1 {
		t.Fatalf("later = %v, %v", later.WarningCodes, later.ProtocolEvidence)
	}
	newer := &Result{WarningCodes: []string{WarningDeviceSampleTimedOut}, ProtocolEvidence: map[string]any{DeviceObserverEvidenceKey: "second"}}
	CarryDeviceSamples(earlier, newer)
	if len(newer.WarningCodes) != 1 || newer.ProtocolEvidence[DeviceObserverEvidenceKey] != "second" {
		t.Fatalf("newer = %v, %v", newer.WarningCodes, newer.ProtocolEvidence)
	}
}
