package engine

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func deviceSampleResult() *protocol.Result {
	return &protocol.Result{
		ActionName: "Tap", Success: true, Duration: 400 * time.Millisecond, DependencyType: "appium",
		ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{
			SampleCount: 1,
			Samples: []protocol.DeviceSample{{
				At:      time.Now(),
				Values:  map[string]float64{protocol.DeviceMetricMemPSSMB: 58, protocol.DeviceMetricBatteryPct: 100},
				Sources: map[string]string{protocol.DeviceMetricMemPSSMB: "mobile: getPerformanceData memoryinfo"},
			}},
		}},
	}
}

// A device observer's samples are not page samples: they never enter the
// browser summary; the collector's copy keeps only their values (for the
// window's device summary), and every copy of the result's evidence keeps
// them, deep.
func TestDeviceSamplesStayOutOfBrowserSummaryAndSurviveCopies(t *testing.T) {
	snap := NewMetricsCollector(100).computeSnapshot([]*protocol.Result{deviceSampleResult()}, time.Second)
	if snap.Browser != nil || len(snap.BrowserByDevice) != 0 {
		t.Fatalf("device samples counted as browser metrics: %+v", snap.Browser)
	}
	if snap.Device == nil || snap.Device.SampleCount != 1 {
		t.Fatalf("device summary = %+v", snap.Device)
	}
	compacted := compactMetricsResult(deviceSampleResult())
	if compacted.ClientMetrics == nil || compacted.ClientMetrics.Device == nil || len(compacted.ClientMetrics.Device.Samples) != 1 ||
		compacted.ClientMetrics.Device.Samples[0].Values[protocol.DeviceMetricMemPSSMB] != 58 || compacted.ClientMetrics.HasBrowserMetrics() {
		t.Fatalf("the collector's copy = %+v", compacted.ClientMetrics)
	}

	input := deviceSampleResult()
	bounded := deviceSampleResult()
	boundResultMetadata(bounded)
	for name, copied := range map[string]*protocol.ClientMetrics{
		"clone":   cloneClientMetrics(input.ClientMetrics),
		"bounded": bounded.ClientMetrics,
	} {
		if copied == nil || copied.Device == nil || len(copied.Device.Samples) != 1 || copied.Device.Samples[0].Values[protocol.DeviceMetricMemPSSMB] != 58 {
			t.Fatalf("%s copy lost the samples: %+v", name, copied)
		}
		if name == "clone" {
			copied.Device.Samples[0].Values[protocol.DeviceMetricMemPSSMB] = 0
			if input.ClientMetrics.Device.Samples[0].Values[protocol.DeviceMetricMemPSSMB] != 58 {
				t.Fatalf("the %s copy shares the samples", name)
			}
		}
	}
}

// A retried attempt's device samples go with the attempt that is
// published, oldest first, with the step waits added up.
func TestRetriedAttemptCarriesDeviceSamplesForward(t *testing.T) {
	sample := func(mem float64) protocol.DeviceSample {
		return protocol.DeviceSample{At: time.Now(), Values: map[string]float64{protocol.DeviceMetricMemPSSMB: mem}}
	}
	attempts := []*protocol.Result{
		{ActionName: "Tap", ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{Samples: []protocol.DeviceSample{sample(50)}, SampleCount: 1, StepWaitMs: 30}},
			WarningCodes:     []string{protocol.WarningDeviceSampleTimedOut},
			ProtocolEvidence: map[string]any{protocol.DeviceObserverEvidenceKey: map[string]any{"provider": "local"}}},
		{ActionName: "Tap"},
		{ActionName: "Tap", Success: true, ClientMetrics: &protocol.ClientMetrics{Device: &protocol.DeviceMetrics{Samples: []protocol.DeviceSample{sample(60)}, SampleCount: 2, StepWaitMs: 10}}},
	}
	call := 0
	vu := newControlFlowVUser(scriptedResultProtocol(func() *protocol.Result {
		result := attempts[call]
		call++
		return result
	}), nil, nil)
	action := &protocol.Action{Name: "Tap", Type: "appium_tap"}
	result, err := vu.executeRetryInternal(context.Background(), action, dsl.ErrorHandlingConfig{MaxRetries: 2, RetryDelayMs: 1}, nil, nil)
	if err != nil || result == nil || !result.Success {
		t.Fatalf("result %+v, %v", result, err)
	}
	device := result.ClientMetrics.Device
	if device == nil || len(device.Samples) != 2 || device.Samples[0].Values[protocol.DeviceMetricMemPSSMB] != 50 || device.Samples[1].Values[protocol.DeviceMetricMemPSSMB] != 60 {
		t.Fatalf("device = %+v", device)
	}
	if device.SampleCount != 2 || device.StepWaitMs != 40 {
		t.Fatalf("count %d, wait %v", device.SampleCount, device.StepWaitMs)
	}
	// The first attempt's device record and sample-timeout warning are the
	// published attempt's too.
	if !slices.Contains(result.WarningCodes, protocol.WarningDeviceSampleTimedOut) {
		t.Fatalf("warnings = %v", result.WarningCodes)
	}
	if record, _ := result.ProtocolEvidence[protocol.DeviceObserverEvidenceKey].(map[string]any); record["provider"] != "local" {
		t.Fatalf("evidence = %v", result.ProtocolEvidence)
	}
}

func TestAppiumMetricsConfigReachesTheProtocol(t *testing.T) {
	off := false
	cfg := map[string]any{}
	appendAppiumConfig(cfg, &dsl.Script{Config: dsl.ScriptConfig{Appium: dsl.AppiumConfig{Metrics: dsl.AppiumMetricsConfig{Enabled: &off, IntervalMs: 2000}}}})
	if cfg["appium_metrics_enabled"] != false || cfg["appium_metrics_interval_ms"] != float64(2000) {
		t.Fatalf("config = %v", cfg)
	}
	cfg = map[string]any{}
	appendAppiumConfig(cfg, &dsl.Script{})
	if _, set := cfg["appium_metrics_enabled"]; set {
		t.Fatalf("an unset switch reached the protocol: %v", cfg)
	}
	if _, set := cfg["appium_launch_steps"]; set {
		t.Fatalf("a script with no launch step set appium_launch_steps: %v", cfg)
	}
	cfg = map[string]any{}
	appendAppiumConfig(cfg, &dsl.Script{Actions: []dsl.Action{{Name: "Launch", Type: "appium_launch_app"}}})
	if cfg["appium_launch_steps"] != true {
		t.Fatalf("a launch script's config = %v", cfg)
	}
}

// scriptedResultProtocol answers each step with the next result next gives.
type scriptedResultProtocol func() *protocol.Result

func (scriptedResultProtocol) Name() string                               { return "appium" }
func (scriptedResultProtocol) Init(context.Context, map[string]any) error { return nil }
func (scriptedResultProtocol) Teardown(context.Context) error             { return nil }
func (scriptedResultProtocol) HealthCheck(context.Context) error          { return nil }
func (next scriptedResultProtocol) Execute(context.Context, *protocol.Action) (*protocol.Result, error) {
	return next(), nil
}
