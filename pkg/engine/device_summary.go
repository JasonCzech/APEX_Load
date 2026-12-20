package engine

import (
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceSamplers hands out parallel branch sampler identities
// (VUser.deviceSampler); 0 is a virtual user's own.
var deviceSamplers atomic.Uint64

func nextDeviceSampler() uint64 { return deviceSamplers.Add(1) }

// maxDeviceCounterSessions bounds the device sessions whose running
// counters the collector remembers.
const maxDeviceCounterSessions = 4096

// deviceCounterKey names one device sampler: its virtual user's lifetime
// (or, without one, its ID and group) and the protocol instance within it
// (0 for the virtual user's own, another for each parallel branch run).
// The label is not part of it: the sampler, and its running counts,
// outlive a renewal onto another device, so a delta is credited to the
// label the current result carries.
type deviceCounterKey struct {
	lifetime uint64
	sampler  uint64
	vuser    int
	group    string
}

type deviceCounterReading struct {
	skipped, dropped int64
}

// addDeviceSamples counts a result's device samples into the window's
// summary. The result's skipped and dropped counts are its session's
// running totals, so the window counts what they grew by since the
// session's previous result (all of them for a session's first result, or
// when a count went back, which only a new session does); rounds a retried
// attempt could not carry (TrimmedSamples) are this result's alone.
func (mc *MetricsCollector) addDeviceSamples(summary **protocol.DeviceSummary, r *protocol.Result) {
	device := r.ClientMetrics.Device
	if *summary == nil {
		*summary = &protocol.DeviceSummary{}
	}
	(*summary).AddSamples(device.DeviceLabel, device.AppPackage, device.Samples)
	(*summary).AddMeasures(device.DeviceLabel, device.AppPackage, device.Measures)
	(*summary).AddSession(r.Group, r.VUserID, r.StartTime, device.SessionRecord)
	key := deviceCounterKey{lifetime: r.VUserLifetime, sampler: device.Sampler}
	if r.VUserLifetime == 0 {
		key.vuser, key.group = r.VUserID, r.Group
	}
	current := deviceCounterReading{skipped: int64(max(device.SkippedTicks, 0)), dropped: int64(max(device.DroppedSamples, 0))}
	delta := current
	if previous, seen := mc.deviceCounters[key]; seen {
		if current.skipped >= previous.skipped {
			delta.skipped -= previous.skipped
		}
		if current.dropped >= previous.dropped {
			delta.dropped -= previous.dropped
		}
	}
	if r.SampleKind == protocol.SampleKindDeviceSamples {
		// The sampler's end-of-session flush is its last result: forget it,
		// so ended sessions never fill the map (and a record-only flush,
		// which carries no counts, stores nothing).
		delete(mc.deviceCounters, key)
	} else {
		if mc.deviceCounters == nil {
			mc.deviceCounters = make(map[deviceCounterKey]deviceCounterReading)
		}
		if _, seen := mc.deviceCounters[key]; !seen && len(mc.deviceCounters) >= maxDeviceCounterSessions {
			// Forget the sessions seen so far: a session counted again from
			// its running totals over-counts once, never loses rounds.
			clear(mc.deviceCounters)
		}
		mc.deviceCounters[key] = current
	}
	(*summary).AddCounters(device.DeviceLabel, delta.skipped, delta.dropped+int64(max(device.TrimmedSamples, 0)))
}

// flushDeviceSamples records the device samples the protocol's observer
// took after the virtual user's last step (protocol.DeviceSampleFlusher),
// which no step's result will carry: as a protocol.SampleKindDeviceSamples
// result that only the metrics collector reads (it is no request, and the
// result sinks never see it).
func (vu *VUser) flushDeviceSamples() {
	if vu == nil || vu.Metrics == nil {
		return
	}
	flusher, ok := vu.Proto.(protocol.DeviceSampleFlusher)
	if !ok {
		return
	}
	var device *protocol.DeviceMetrics
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Warn("device sample flush panicked", "vuser", vu.ID, "group", vu.Group, "panic", recoveredPanicLogTextWithConfig(recovered, vu.RedactionConfig))
				device = nil
			}
		}()
		device = flusher.FlushDeviceSamples()
	}()
	if device == nil {
		// Nothing to hand over: the result still ends the sampler's
		// session, so the collector forgets its running counts.
		device = &protocol.DeviceMetrics{}
	}
	device.Sampler = vu.deviceSampler
	device.SessionRecord = vu.publishableDeviceSessionRecord(device.SessionRecord)
	vu.Metrics.Record(&protocol.Result{
		ActionName:    "Device samples",
		SampleKind:    protocol.SampleKindDeviceSamples,
		Group:         vu.Group,
		Region:        vu.Region,
		Phase:         "teardown",
		StartTime:     time.Now(),
		Success:       true,
		VUserID:       vu.ID,
		VUserLifetime: vu.lifetime,
		ClientMetrics: &protocol.ClientMetrics{Device: device},
	})
}

// publishableDeviceSessionRecord is a flushed session record as a step's
// protocol evidence would publish it (recordResult): none while runtime
// credentials cannot be redacted; otherwise scrubbed under the publication
// redaction config, as the evidence entry it is (so markers the scrub adds
// stay outside the record), then bounded as result evidence is.
func (vu *VUser) publishableDeviceSessionRecord(record map[string]any) map[string]any {
	if len(record) == 0 || vu.runtimeCredentialRedactionError() != nil {
		return nil
	}
	evidence := map[string]any{deviceprovider.EvidenceKey: record}
	evidence = scrubSensitiveProtocolEvidence(evidence, vu.resultPublicationRedactionConfig())
	evidence = protocol.BoundProtocolEvidence(evidence)
	published, _ := evidence[deviceprovider.EvidenceKey].(map[string]any)
	return published
}
