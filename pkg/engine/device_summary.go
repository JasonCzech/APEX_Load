package engine

import (
	"bytes"
	"cmp"
	"log/slog"
	"slices"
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
// counters the collector remembers; a new session past it evicts the least
// recently updated eighth (evictDeviceCounters).
const maxDeviceCounterSessions = 4096

// maxDeviceEvictedSessions bounds the evicted sessions whose crash totals
// the collector keeps as a baseline (only those that counted a crash or a
// not-responding event); past it the least recently updated eighth goes.
const maxDeviceEvictedSessions = 4 * maxDeviceCounterSessions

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
	// updated orders the readings by their last update, for eviction.
	updated uint64
}

// deviceCrashBaseline is an evicted session's crash and not-responding
// running totals, from which its next reading continues.
type deviceCrashBaseline struct {
	crashes, notResponding int64
	updated                uint64
}

// addDeviceSamples counts a result's device samples into the window's
// summary. The result's skipped and dropped counts are its session's
// running totals, so the window counts what they grew by since the
// session's previous result (all of them for a session's first result, or
// when a count went back, which only a new session does); rounds a retried
// attempt could not carry (TrimmedSamples) are this result's alone. Its
// crash and not-responding totals count the same way, except that a
// session whose reading was evicted (evictDeviceCounters) continues from
// its evicted totals rather than counting them again; its skipped and
// dropped totals have no baseline and count again once, as for a new
// session (an over-count, never a lost round).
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
	previous, seen := mc.deviceCounters[key]
	if !seen {
		if baseline, evicted := mc.deviceCrashBaselines[key]; evicted {
			// Not a new session: its reading was evicted. Its crash totals
			// continue from the evicted ones, so no crash is counted twice.
			delete(mc.deviceCrashBaselines, key)
			previous, seen = deviceCounterReading{crashes: baseline.crashes, notResponding: baseline.notResponding}, true
		}
	}
	if seen {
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
		if _, known := mc.deviceCounters[key]; !known && len(mc.deviceCounters) >= maxDeviceCounterSessions {
			mc.evictDeviceCounters()
		}
		mc.deviceCounterSeq++
		current.updated = mc.deviceCounterSeq
		mc.deviceCounters[key] = current
	}
	(*summary).AddCounters(device.DeviceLabel, delta.skipped, delta.dropped+int64(max(device.TrimmedSamples, 0)))
	// Crashes and not-responding events count into the window they were
	// reported in (window counts, which merge across generators); the run
	// total is the merged run summary's, and the running totals per
	// window are derived after the merge (protocol.DeviceCrashRunningTotals).
	(*summary).AddCrashCounts(device.DeviceLabel, device.CrashWatch, device.NoHangWatch, delta.crashes, delta.notResponding)
	(*summary).AddHangCheck(device.DeviceLabel, device.DeviceModel, device.NoHangPending, device.NoHangProved)
}

// evictDeviceCounters makes room for new sessions: it forgets the least
// recently updated eighth of the remembered ones (sessions that ended
// without their end-of-session flush, or idle the longest). An evicted
// session that counted a crash or a not-responding event leaves its totals
// as a baseline (deviceCrashBaselines, bounded the same way), so if it
// reports again it does not count its whole running total as new events.
func (mc *MetricsCollector) evictDeviceCounters() {
	for _, key := range leastRecentlyUpdated(mc.deviceCounters, maxDeviceCounterSessions/8, func(reading deviceCounterReading) uint64 { return reading.updated }) {
		reading := mc.deviceCounters[key]
		delete(mc.deviceCounters, key)
		if reading.crashes <= 0 && reading.notResponding <= 0 {
			// Nothing to count twice: a later reading counts as a new
			// session's.
			continue
		}
		if mc.deviceCrashBaselines == nil {
			mc.deviceCrashBaselines = make(map[deviceCounterKey]deviceCrashBaseline)
		}
		mc.deviceCrashBaselines[key] = deviceCrashBaseline{crashes: reading.crashes, notResponding: reading.notResponding, updated: reading.updated}
	}
	if len(mc.deviceCrashBaselines) > maxDeviceEvictedSessions {
		// A session silent through this many evictions that reports again
		// counts its totals again once.
		for _, key := range leastRecentlyUpdated(mc.deviceCrashBaselines, len(mc.deviceCrashBaselines)-maxDeviceEvictedSessions+maxDeviceEvictedSessions/8, func(baseline deviceCrashBaseline) uint64 { return baseline.updated }) {
			delete(mc.deviceCrashBaselines, key)
		}
	}
}

// leastRecentlyUpdated returns the n keys of entries whose update order is
// lowest.
func leastRecentlyUpdated[V any](entries map[deviceCounterKey]V, n int, updated func(V) uint64) []deviceCounterKey {
	keys := make([]deviceCounterKey, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b deviceCounterKey) int { return cmp.Compare(updated(entries[a]), updated(entries[b])) })
	return keys[:min(max(n, 0), len(keys))]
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
// receives is already scrubbed and within protocol.MaxDeviceLogBytes. The
// Appium protocol hands logs over when config.appium.evidence.device_log
// is on; the run archive writers (controller and generator) keep them as
// device artifacts.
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
	Apps        []string
	// Recording names the device session and Sequence numbers its logs
	// (protocol.DeviceLogArtifact).
	Recording string
	Sequence  int
	Clock     protocol.DeviceLogClock
	StartedAt time.Time
	EndedAt   time.Time
	// Text is the log, one line per line, with a marker line where the
	// middle was left out.
	Text []byte
	// OmittedLines and OmittedBytes count what was left out.
	OmittedLines int64
	OmittedBytes int64
}

// Artifact is the log as a device artifact of the run archive: its
// identity, its size and what describes it (protocol.DeviceLogInfo). The
// text itself is the log's Text.
func (log ScrubbedDeviceLog) Artifact() protocol.DeviceArtifact {
	lines := int64(bytes.Count(log.Text, []byte{'\n'}))
	if len(log.Text) > 0 && log.Text[len(log.Text)-1] != '\n' {
		lines++
	}
	info := protocol.DeviceLogInfo{
		Platform: log.Platform, LogType: log.LogType, App: log.App, Apps: slices.Clone(log.Apps),
		Lines: lines, OmittedLines: log.OmittedLines, OmittedBytes: log.OmittedBytes, DeviceLogClock: log.Clock,
	}.Clean()
	return protocol.DeviceArtifact{
		Kind: protocol.ArtifactDeviceLog, Recording: log.Recording, Sequence: log.Sequence,
		Bytes: int64(len(log.Text)), ContentType: protocol.DeviceArtifactContentType(protocol.ArtifactDeviceLog),
		StartedAt: log.StartedAt, EndedAt: log.EndedAt, Group: log.Group, VUserID: log.VUserID, Log: &info,
	}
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
	vu.recordDeviceLogs(sink, takeDeviceLogs(provider.TakeDeviceLogArtifacts))
}

// handOffClosedDeviceLogs gives the logs of the device sessions a renewal
// replaced to the sink, as handOffDeviceLogs does, so a virtual user whose
// session is renewed many times holds no closed session's log until it
// ends.
func (vu *VUser) handOffClosedDeviceLogs(sink ResultSink) {
	if vu == nil {
		return
	}
	provider, ok := vu.Proto.(protocol.ClosedDeviceLogArtifactProvider)
	if !ok {
		return
	}
	vu.recordDeviceLogs(sink, takeDeviceLogs(provider.TakeClosedDeviceLogArtifacts))
}

// recordDeviceLogs scrubs logs and gives them to the sink. A log the
// protocol could not keep (OmittedReason), and every log while runtime
// credentials cannot be redacted (handoff_failed), is counted in the
// archive's device evidence as video and screenshots are, so the archive
// says why a session has no log.
func (vu *VUser) recordDeviceLogs(sink ResultSink, logs []protocol.DeviceLogArtifact) {
	if len(logs) == 0 {
		return
	}
	logSink, ok := sink.(DeviceLogArtifactSink)
	if !ok {
		slog.Warn("device logs have no run archive to go to and were dropped", "vuser", vu.ID, "logs", len(logs))
		return
	}
	countSink, _ := sink.(DeviceArtifactSink)
	if countSink == nil {
		countSink = vu.deviceArtifactSink()
	}
	omit := func(log protocol.DeviceLogArtifact, reason string) {
		if countSink == nil {
			return
		}
		// The omission carries no text, so it needs no scrubbing.
		omitted := protocol.DeviceArtifact{Kind: protocol.ArtifactDeviceLog, Recording: log.Recording, Sequence: log.Sequence, Group: vu.Group, VUserID: vu.ID, OmittedReason: reason}
		if err := countSink.RecordDeviceArtifact(omitted); err != nil {
			slog.Warn("a device log left out could not be counted", "vuser", vu.ID, "err", err)
		}
	}
	if err := vu.runtimeCredentialRedactionError(); err != nil {
		slog.Warn("device logs were dropped: runtime credentials cannot be redacted", "vuser", vu.ID, "logs", len(logs))
		for _, log := range logs {
			reason := log.OmittedReason
			if reason == "" {
				reason = protocol.DeviceEvidenceOmittedHandoff
			}
			omit(log, reason)
		}
		return
	}
	for _, log := range logs {
		if log.OmittedReason != "" {
			omit(log, log.OmittedReason)
			continue
		}
		scrubbed := vu.scrubDeviceLog(log)
		if len(scrubbed.Text) == 0 {
			// A log read but empty is no file: an archive keeps no
			// empty device file.
			continue
		}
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
	// The clock's reason holds server text (its error, the device's
	// answer), and the apps come from the device: they are scrubbed as the
	// session record's are.
	clock := log.Clock
	clock.Unavailable = scrubSensitiveTextWithConfig(clock.Unavailable, config)
	var apps []string
	if len(log.Apps) > 0 {
		apps = scrub(log.Apps)
	}
	return ScrubbedDeviceLog{
		Kind: log.Kind, VUserID: vu.ID, Group: vu.Group,
		DeviceLabel: scrubSensitiveTextWithConfig(log.DeviceLabel, config), Platform: log.Platform,
		LogType: log.LogType, App: scrubSensitiveTextWithConfig(log.App, config), Apps: apps,
		Recording: log.Recording, Sequence: log.Sequence, Clock: clock,
		StartedAt: log.StartedAt, EndedAt: log.EndedAt,
		Text: text, OmittedLines: omittedLines, OmittedBytes: omittedBytes,
	}
}

func takeDeviceLogs(take func() []protocol.DeviceLogArtifact) (out []protocol.DeviceLogArtifact) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return take()
}
