package protocol

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// DeviceObserverEvidenceKey is the protocol evidence key of a device
// session record (deviceprovider.EvidenceKey).
const DeviceObserverEvidenceKey = "device_observer"

// DeviceStepNoAnswerKey, on a failed step's device_step evidence, says that
// the step's last command got no usable answer from the device server (it
// was unreachable, hung, or could not reach the device), as against a step
// that failed on a device still there. A device SLA reads it to tell a
// device that finished its work from one that was lost.
const DeviceStepNoAnswerKey = "no_answer"

// WarningDeviceSampleTimedOut marks the first step after a device sample
// round (or a session's metrics probe) ran past its cap: the server may
// still have been finishing that command when the step's first command
// arrived, so the step's time may include it.
const WarningDeviceSampleTimedOut = "appium_device_sample_timed_out"

// DeviceBackgroundCrashEvidenceKey is the protocol evidence key of a crash
// or not-responding event of a watched app that was not in front: the step
// carries it with WarningBackgroundAppCrash and does not fail.
const DeviceBackgroundCrashEvidenceKey = "device_background_crash"

// WarningBackgroundAppCrash marks a step during or after which a watched
// app behind the one in front crashed or stopped responding.
const WarningBackgroundAppCrash = "appium_background_app_crash"

// Device metric names: what a device observer samples between steps
// (pkg/protocol/appium). A sample carries the ones its sources supplied.
const (
	// DeviceMetricCPUPct is the app's share of the whole device's CPU, in
	// percent: 100 means every core is busy, not one (top counts 100 per
	// core; its figure is divided by the core count). On a 4-core device an
	// app that keeps one core busy reads 25.
	DeviceMetricCPUPct = "cpu_pct"
	// DeviceMetricMemPSSMB is the app's proportional set size, in MiB
	// (1 MiB = 1024 KiB; dumpsys reports KiB).
	DeviceMetricMemPSSMB = "mem_pss_mb"
	// DeviceMetricBatteryPct is the device's battery level, 0 to 100.
	DeviceMetricBatteryPct = "battery_pct"
	// DeviceMetricBatteryTempC is the battery temperature, in °C.
	DeviceMetricBatteryTempC = "battery_temp_c"
	// DeviceMetricNetRxBytes and DeviceMetricNetTxBytes are the bytes
	// received and sent since the previous sample (counters are reported
	// as deltas; the first sample of a session has none).
	DeviceMetricNetRxBytes = "net_rx_bytes"
	DeviceMetricNetTxBytes = "net_tx_bytes"
	// DeviceMetricJankyFramesPct is the share of the app's frames rendered
	// since the previous sample that missed their deadline. The session's
	// probe only starts the count, so the first value covers the frames
	// since the probe, not since the app started.
	DeviceMetricJankyFramesPct = "janky_frames_pct"
	// DeviceMetricFrameP90Ms is the 90th percentile frame time of the app's
	// frames rendered since the previous sample (counted as for
	// DeviceMetricJankyFramesPct).
	DeviceMetricFrameP90Ms = "frame_p90_ms"
)

// DeviceMetricNames lists the device metrics in display order.
var DeviceMetricNames = []string{
	DeviceMetricCPUPct, DeviceMetricMemPSSMB, DeviceMetricBatteryPct, DeviceMetricBatteryTempC,
	DeviceMetricNetRxBytes, DeviceMetricNetTxBytes, DeviceMetricJankyFramesPct, DeviceMetricFrameP90Ms,
}

// Device step measures: values a step measured (DeviceMetrics.Measures),
// not a sample round. They are summarized per device label like the
// sampled metrics (count, average, maximum, last), but are never sampled.
const (
	// DeviceMetricLaunchColdMs and DeviceMetricLaunchWarmMs are the launch
	// times of appium_launch_app steps, in milliseconds, under the mode the
	// launch was counted as (the OS-reported one when it differs).
	DeviceMetricLaunchColdMs = "launch_cold_ms"
	DeviceMetricLaunchWarmMs = "launch_warm_ms"
)

// DeviceMeasureNames lists the device step measures in display order.
var DeviceMeasureNames = []string{DeviceMetricLaunchColdMs, DeviceMetricLaunchWarmMs}

// MaxCarriedDeviceMeasures bounds the step measures one result carries.
const MaxCarriedDeviceMeasures = 16

// DeviceMetrics are the device samples a step's result carries: those the
// observer took in the gap before the step (never inside a timed step).
type DeviceMetrics struct {
	// Samples are the rounds taken since the previous result that carried
	// samples, oldest first.
	Samples []DeviceSample `json:"samples,omitempty"`
	// Measures are values the step itself measured (an app launch's time,
	// DeviceMeasureNames), one entry per measurement. They count in the
	// device summary's metrics but not as sample rounds.
	Measures []DeviceSample `json:"measures,omitempty"`
	// SampleCount is how many rounds the virtual user's device sessions
	// have taken so far, and SkippedTicks how many sampling ticks got no
	// round at all. A tick that falls inside a step owes a round, which the
	// next step's start takes (see StepWaitMs); it is counted only when no
	// round settled it: another tick fell inside a step before it was taken
	// (at most one round is owed), the session was free at the next tick
	// first, or sampling was paused after a round timed out (until a step
	// went through).
	SampleCount  int `json:"sample_count"`
	SkippedTicks int `json:"skipped_ticks,omitempty"`
	// DroppedSamples is the observer's running count of rounds left out
	// because more were waiting than one result carries. TrimmedSamples
	// counts those this result's retried attempts carried that did not fit
	// (protocol.CarryDeviceSamples); it is this result's alone, so all the
	// rounds lost are the last DroppedSamples plus every TrimmedSamples.
	DroppedSamples int `json:"dropped_samples,omitempty"`
	TrimmedSamples int `json:"trimmed_samples,omitempty"`
	// DeviceLabel names the device the samples came from.
	DeviceLabel string `json:"device_label,omitempty"`
	// AppPackage is the app the per-app metrics describe.
	AppPackage string `json:"app_package,omitempty"`
	// StepWaitMs is how long this step waited for a sample round: one
	// already running when it was ready, or one a tick owed that the step
	// took before its clock started. It is not part of the step's time, nor
	// of the transactions and iteration around the step.
	StepWaitMs float64 `json:"step_wait_ms,omitempty"`
	// CrashWatch says the observer watches the app for crashes and
	// not-responding events (pkg/protocol/appium crash detection), set only
	// while it watches an app and so can detect one; then
	// AppCrashes and AppNotResponding are the observer's running totals of
	// those it detected, like SampleCount, so the metrics collector counts
	// what they grew by. Every result that carries device metrics carries
	// the current totals.
	CrashWatch       bool `json:"crash_watch,omitempty"`
	AppCrashes       int  `json:"app_crashes,omitempty"`
	AppNotResponding int  `json:"app_not_responding,omitempty"`
	// NoHangWatch says the observer cannot detect a frozen app on this
	// device (iOS: XCUITest reports a frozen app as running in front, and the
	// freeze check was off or could not tell), so
	// AppNotResponding is not measured, whatever CrashWatch says. Set only
	// with CrashWatch. A result without it, an older generator's included,
	// keeps CrashWatch's meaning for both counts.
	NoHangWatch bool `json:"no_hang_watch,omitempty"`
	// NoHangPending says the freeze check is on but no look was answered
	// with it yet, so a zero is not proven so far; NoHangProved that one was.
	// A count stays unmeasured while only NoHangPending was ever said
	// (DeviceLabelSummary.HangUnproven). Both stay false where there is no
	// freeze check.
	NoHangPending bool `json:"no_hang_pending,omitempty"`
	NoHangProved  bool `json:"no_hang_proved,omitempty"`
	// DeviceModel is the hardware model of an iPad ("iPad15,3"), else empty:
	// a live result names such a device "iPad".
	DeviceModel string `json:"device_model,omitempty"`
	// SessionRecord is the device session record (its protocol evidence)
	// when it changed after the last step: only a flush at the end of the
	// virtual user carries it (DeviceSampleFlusher), since no step result
	// will. The engine passes it to the window's DeviceSummary.Sessions.
	SessionRecord map[string]any `json:"session_record,omitempty"`
	// Sampler names, within the virtual user's lifetime, the protocol
	// instance whose observer took the samples: 0 for the virtual user's
	// own, another value for each parallel branch's (which opens its own
	// session with its own running counts). The engine sets it; it never
	// leaves the process.
	Sampler uint64 `json:"-"`
}

// DeviceSample is one sample round: the values its sources supplied, the
// source of each, when the generator took it, and the interval it covers.
type DeviceSample struct {
	At      time.Time          `json:"at"`
	Values  map[string]float64 `json:"values,omitempty"`
	Sources map[string]string  `json:"sources,omitempty"`
	// RoundMs is how long the round's commands took.
	RoundMs float64 `json:"round_ms"`
	// IntervalMs is the time from the session's previous round (its probe
	// included, whether or not the probe kept a sample) to this one, in
	// milliseconds: the span the counter deltas and frame values cover. A
	// counter or frame source that did not answer in the previous round (cut
	// off, failed, resting, or new) gives no value in this sample: its read
	// only starts a new span. The session's first round (the probe at
	// session open, or after a renewal) has none.
	IntervalMs float64 `json:"interval_ms,omitempty"`
}

// Clone copies the device metrics, samples included.
func (d *DeviceMetrics) Clone() *DeviceMetrics {
	if d == nil {
		return nil
	}
	out := *d
	out.Samples = cloneDeviceSamples(d.Samples)
	out.Measures = cloneDeviceSamples(d.Measures)
	out.SessionRecord = cloneEvidenceMap(d.SessionRecord)
	return &out
}

func cloneDeviceSamples(samples []DeviceSample) []DeviceSample {
	if samples == nil {
		return nil
	}
	out := make([]DeviceSample, len(samples))
	for i, sample := range samples {
		out[i] = sample
		out[i].Values = maps.Clone(sample.Values)
		out[i].Sources = maps.Clone(sample.Sources)
	}
	return out
}

// MaxCarriedDeviceSamples bounds the samples one result carries.
const MaxCarriedDeviceSamples = 120

// CarryDeviceSamples moves what a device observer put on an earlier result
// that will not be published (a retried attempt) onto the later one, so
// none of it is lost with the attempt: its samples (oldest first), its
// device session record when the later result has none, the sample-timeout
// and background-crash warnings, and a background crash's evidence: moved
// over (marked from_earlier_attempt) when the later result has none, else
// kept as its earlier_attempt; only the most recent earlier excerpt is
// kept, never nested. The counts are running totals, so the later result's
// stand; the step waits add up.
func CarryDeviceSamples(earlier, later *Result) {
	if earlier == nil || later == nil || earlier == later {
		return
	}
	for _, code := range []string{WarningDeviceSampleTimedOut, WarningBackgroundAppCrash} {
		if slices.Contains(earlier.WarningCodes, code) && !slices.Contains(later.WarningCodes, code) {
			later.WarningCodes = append(later.WarningCodes, code)
		}
	}
	if background, ok := earlier.ProtocolEvidence[DeviceBackgroundCrashEvidenceKey].(map[string]any); ok {
		// The earlier attempt's own excerpt only: what it carried from an
		// attempt before it is older.
		moved := make(map[string]any, len(background))
		for key, value := range background {
			if key != "earlier_attempt" && key != "from_earlier_attempt" {
				moved[key] = value
			}
		}
		if later.ProtocolEvidence == nil {
			later.ProtocolEvidence = map[string]any{}
		}
		switch own := later.ProtocolEvidence[DeviceBackgroundCrashEvidenceKey].(type) {
		case nil:
			moved["from_earlier_attempt"] = true
			later.ProtocolEvidence[DeviceBackgroundCrashEvidenceKey] = moved
		case map[string]any:
			own["earlier_attempt"] = moved
		}
	}
	if record, ok := earlier.ProtocolEvidence[DeviceObserverEvidenceKey]; ok {
		if _, has := later.ProtocolEvidence[DeviceObserverEvidenceKey]; !has {
			if later.ProtocolEvidence == nil {
				later.ProtocolEvidence = map[string]any{}
			}
			later.ProtocolEvidence[DeviceObserverEvidenceKey] = record
		}
	}
	if earlier.ClientMetrics == nil || earlier.ClientMetrics.Device == nil {
		return
	}
	from := earlier.ClientMetrics.Device
	earlier.ClientMetrics.Device = nil
	if later.ClientMetrics == nil {
		later.ClientMetrics = &ClientMetrics{}
	}
	to := later.ClientMetrics.Device
	if to == nil {
		later.ClientMetrics.Device = from
		return
	}
	samples := append(append([]DeviceSample{}, from.Samples...), to.Samples...)
	trimmed := from.TrimmedSamples + to.TrimmedSamples
	if excess := len(samples) - MaxCarriedDeviceSamples; excess > 0 {
		samples = samples[excess:]
		trimmed += excess
	}
	to.Samples = samples
	to.TrimmedSamples = trimmed
	if measures := append(append([]DeviceSample{}, from.Measures...), to.Measures...); len(measures) > 0 {
		to.Measures = measures[max(0, len(measures)-MaxCarriedDeviceMeasures):]
	}
	to.StepWaitMs += from.StepWaitMs
	to.SampleCount = max(to.SampleCount, from.SampleCount)
	to.SkippedTicks = max(to.SkippedTicks, from.SkippedTicks)
	to.DroppedSamples = max(to.DroppedSamples, from.DroppedSamples)
	to.CrashWatch = to.CrashWatch || from.CrashWatch
	to.AppCrashes = max(to.AppCrashes, from.AppCrashes)
	to.AppNotResponding = max(to.AppNotResponding, from.AppNotResponding)
	to.NoHangWatch = to.NoHangWatch || from.NoHangWatch
	to.NoHangPending = to.NoHangPending || from.NoHangPending
	to.NoHangProved = to.NoHangProved || from.NoHangProved
	to.DeviceModel = cmp.Or(to.DeviceModel, from.DeviceModel)
}

// HasBrowserMetrics reports client metrics that hold any browser measure:
// false for a device observer's result, which carries only Device, so
// browser summaries never count it as a page sample.
func (m *ClientMetrics) HasBrowserMetrics() bool {
	if m == nil {
		return false
	}
	browser := *m
	browser.Device = nil
	return browser != ClientMetrics{}
}
