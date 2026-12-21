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
	// crashes and notResponding are the session's crash and
	// not-responding running totals (MP2.4).
	crashes, notResponding int64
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
	current := deviceCounterReading{
		skipped: int64(max(device.SkippedTicks, 0)), dropped: int64(max(device.DroppedSamples, 0)),
		crashes: int64(max(device.AppCrashes, 0)), notResponding: int64(max(device.AppNotResponding, 0)),
	}
	delta := current
	if previous, seen := mc.deviceCounters[key]; seen {
		if current.skipped >= previous.skipped {
			delta.skipped -= previous.skipped
		}
		if current.dropped >= previous.dropped {
			delta.dropped -= previous.dropped
		}
		// Crash totals are carried only by the results that report them; a
		// result without the watch keeps the previous totals.
		if !device.CrashWatch {
			current.crashes, current.notResponding = previous.crashes, previous.notResponding
			delta.crashes, delta.notResponding = 0, 0
		} else {
			if current.crashes >= previous.crashes {
				delta.crashes -= previous.crashes
			}
			if current.notResponding >= previous.notResponding {
				delta.notResponding -= previous.notResponding
			}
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
	// Crashes and not-responding events count into the window they were
	// reported in (window counts, which merge across generators); the run
	// total is the merged run summary's, and the running totals per
	// window are derived after the merge (protocol.DeviceCrashRunningTotals).
	(*summary).AddCrashCounts(device.DeviceLabel, device.CrashWatch, delta.crashes, delta.notResponding)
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
				slog.Warn("device sample flush panicked", "vuser", vu.ID, "panic", recoveredPanicLogTextWithConfig(recovered, vu.RedactionConfig))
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
	return publishableDeviceSessionRecordWith(record, vu.resultPublicationRedactionConfig())
}

// publishableDeviceSessionRecordWith scrubs a session record with a
// published redaction snapshot.
func publishableDeviceSessionRecordWith(record map[string]any, config *RedactionConfig) map[string]any {
	if len(record) == 0 || config.publicationUnavailable() {
		return nil
	}
	evidence := map[string]any{deviceprovider.EvidenceKey: record}
	evidence = scrubSensitiveProtocolEvidence(evidence, config)
	evidence = protocol.BoundProtocolEvidence(evidence)
	published, _ := evidence[deviceprovider.EvidenceKey].(map[string]any)
	return published
}

// DeviceLogArtifactSink retains a device session's log (a
// protocol.ArtifactDeviceLog artifact) in the run archive. The text it
// receives is already scrubbed and within protocol.MaxDeviceLogBytes. No
// protocol hands logs over yet and no sink exists: keeping the whole log,
// its config key and its storage arrive together in MP4.3.
type DeviceLogArtifactSink interface {
	RecordDeviceLogArtifact(ScrubbedDeviceLog) error
}

// ScrubbedDeviceLog is a device session's log after the engine scrubbed
// every line: what a DeviceLogArtifactSink receives.
type ScrubbedDeviceLog struct {
	Kind        string
	VUserID     int
	Group       string
	DeviceLabel string
	Platform    string
	LogType     string
	App         string
	StartedAt   time.Time
	EndedAt     time.Time
	// Text is the log, one line per line, with a marker line where the
	// middle was left out.
	Text []byte
	// OmittedLines and OmittedBytes count what was left out.
	OmittedLines int64
	OmittedBytes int64
}

// handOffDeviceLogs takes the device logs a protocol kept and gives them,
// scrubbed, to a sink that retains them. Every line is scrubbed with the
// result publication redaction config before the log leaves the virtual
// user; while runtime credentials cannot be redacted, no log leaves it.
// Without such a sink the logs are dropped (logged once per handoff).
func (vu *VUser) handOffDeviceLogs(sink ResultSink) {
	if vu == nil {
		return
	}
	provider, ok := vu.Proto.(protocol.DeviceLogArtifactProvider)
	if !ok {
		return
	}
	logs := takeDeviceLogs(provider)
	if len(logs) == 0 {
		return
	}
	logSink, ok := sink.(DeviceLogArtifactSink)
	if !ok {
		slog.Warn("device logs have no run archive to go to and were dropped", "vuser", vu.ID, "logs", len(logs))
		return
	}
	if err := vu.runtimeCredentialRedactionError(); err != nil {
		slog.Warn("device logs were dropped: runtime credentials cannot be redacted", "vuser", vu.ID, "logs", len(logs))
		return
	}
	for _, log := range logs {
		scrubbed := vu.scrubDeviceLog(log)
		if err := logSink.RecordDeviceLogArtifact(scrubbed); err != nil {
			slog.Warn("device log was not retained in the run archive", "vuser", vu.ID, "err", err)
		}
	}
}

// scrubDeviceLog scrubs every line of a device log and writes it within
// the device log bound (scrubbing can lengthen a line).
func (vu *VUser) scrubDeviceLog(log protocol.DeviceLogArtifact) ScrubbedDeviceLog {
	config := vu.resultPublicationRedactionConfig()
	scrub := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = scrubSensitiveTextWithConfig(line, config)
		}
		return out
	}
	text, omittedLines, omittedBytes := protocol.ComposeDeviceLog(scrub(log.Head), scrub(log.Tail), log.OmittedLines, log.OmittedBytes, protocol.MaxDeviceLogBytes)
	return ScrubbedDeviceLog{
		Kind: log.Kind, VUserID: vu.ID, Group: vu.Group,
		DeviceLabel: scrubSensitiveTextWithConfig(log.DeviceLabel, config), Platform: log.Platform,
		LogType: log.LogType, App: log.App, StartedAt: log.StartedAt, EndedAt: log.EndedAt,
		Text: text, OmittedLines: omittedLines, OmittedBytes: omittedBytes,
	}
}

func takeDeviceLogs(provider protocol.DeviceLogArtifactProvider) (out []protocol.DeviceLogArtifact) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return provider.TakeDeviceLogArtifacts()
}
