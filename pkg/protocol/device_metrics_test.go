package protocol

import (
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
