package appium

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The whole device log (MP4.3, config.appium.evidence.device_log): every
// line the session's log reads return, from every process (the run
// report's viewer filters to the app's), kept in a bounded buffer per
// device session (protocol.DeviceLogBuffer) and handed to the engine, which
// scrubs it before the run archive keeps it. The log is read where crash
// detection already reads it, in the gaps between steps (after each step,
// at an iteration's start and as the virtual user ends), so keeping it adds
// no command to a step. Only Android's logcat is read: crash detection
// does not read the iOS syslog, so an iOS session keeps no log.

// FeatureDeviceLogV1 is the runtime feature of a generator that keeps the
// whole device log (config.appium.evidence.device_log).
const FeatureDeviceLogV1 = "device_log_v1"

const (
	// deviceClockTimeout bounds the device time read that measures the
	// clock offset.
	deviceClockTimeout = 5 * time.Second
	// deviceTimeFormat asks for the device time with its zone (moment.js
	// tokens, as Appium takes them).
	deviceTimeFormat = "YYYY-MM-DDTHH:mm:ss.SSSZ"
	// backlogSlack keeps backlog lines logged this long before the session
	// was asked for (the app's start as the session opened is logged
	// before the first read).
	backlogSlack = 2 * time.Second
	// maxClosedDeviceLogs bounds the closed sessions' logs held until the
	// engine takes them; the engine takes them after every renewal, so
	// more wait only when it cannot (a parallel branch's renewals). Past it
	// the oldest gives up its lines and is only counted
	// (DeviceEvidenceOmittedHandoff); maxClosedDeviceLogEntries bounds those
	// counted ones too.
	maxClosedDeviceLogs       = 8
	maxClosedDeviceLogEntries = 64
	// serverLogBufferEntries is how many log entries the Appium server
	// holds between two reads (appium-adb's logcat buffer, 10,000 by
	// default): a read that returns that many may have lost older ones.
	serverLogBufferEntries = 10000
	// shellClockResolution is the error a nanosecond device time read
	// through mobile: shell adds (the date command's own time to run).
	shellClockResolution = time.Millisecond
)

// deviceLogs is the virtual user's device log state, guarded by
// Appium.busy.
type deviceLogs struct {
	enabled bool
	// current is the open session's log (nil before a session opens).
	current *sessionLog
	// closed are the logs of sessions a renewal replaced, and of the open
	// session up to a take, waiting for the engine.
	closed []protocol.DeviceLogArtifact
	// dropped counts closed logs given up past maxClosedDeviceLogEntries
	// (not even counted in the archive).
	dropped int
	// localShell: the provider is local, so the device time may be read
	// with date through mobile: shell (as the shell metric sources are
	// sent only then); shellOff: the server refused mobile: shell, so it is
	// not asked again.
	localShell bool
	shellOff   bool
}

// sessionLog is one device session's log.
type sessionLog struct {
	recording string
	sequence  int
	buffer    *protocol.DeviceLogBuffer
	clock     protocol.DeviceLogClock
	platform  string
	logType   string
	// sessionStarted is when the session was asked for (generator clock):
	// backlog lines from well before it are not the session's.
	sessionStarted time.Time
	startedAt      time.Time
	lastRead       time.Time
	// read: a read of the log succeeded, so the log exists even if empty.
	read bool
	// unreadableSince is when the log became unreadable (zero: readable).
	unreadableSince time.Time
	// reported: the log was never read and its omission was handed over
	// already.
	reported bool
}

func parseDeviceLogConfig(config map[string]any, provider string) *deviceLogs {
	on, _ := config["appium_evidence_device_log"].(bool)
	return &deviceLogs{enabled: on, localShell: strings.EqualFold(strings.TrimSpace(provider), deviceprovider.Local)}
}

// beginDeviceLog starts a new session's log as the session opens: the
// previous session's log is closed. sessionStarted is when the session was
// asked for. The clock is measured later (measureDeviceLogClock), once the
// metric probe has said whether the server runs shell commands.
func (a *Appium) beginDeviceLog(sessionStarted time.Time) {
	logs := a.deviceLogs
	if logs == nil || !logs.enabled {
		return
	}
	a.closeDeviceLog()
	logs.current = &sessionLog{buffer: protocol.NewDeviceLogBuffer(protocol.MaxDeviceLogBytes), sessionStarted: sessionStarted, startedAt: time.Now(), sequence: 1}
}

// measureDeviceLogClock measures the open session's device clock offset,
// before its log is probed (the probe's backlog is placed with it).
func (a *Appium) measureDeviceLogClock(ctx context.Context) {
	if logs := a.deviceLogs; logs != nil && logs.current != nil {
		logs.current.clock = a.measureDeviceClock(ctx)
	}
}

// nameDeviceLog gives the open session's log its session's recording name,
// once the session's evidence began (beginEvidenceSession).
func (a *Appium) nameDeviceLog() {
	if a.deviceLogs == nil || a.deviceLogs.current == nil || a.evidence == nil {
		return
	}
	a.deviceLogs.current.recording = a.evidence.recording
}

// closeDeviceLog moves the open session's log to the closed ones. Past
// maxClosedDeviceLogs kept logs, the oldest gives up its lines and is only
// counted; past maxClosedDeviceLogEntries the oldest counted one goes.
func (a *Appium) closeDeviceLog() {
	logs := a.deviceLogs
	if logs == nil || logs.current == nil {
		return
	}
	if artifact, ok := a.deviceLogArtifact(logs.current); ok {
		kept := 0
		for _, closed := range logs.closed {
			if closed.OmittedReason == "" {
				kept++
			}
		}
		if artifact.OmittedReason == "" && kept >= maxClosedDeviceLogs {
			oldest := slices.IndexFunc(logs.closed, func(closed protocol.DeviceLogArtifact) bool { return closed.OmittedReason == "" })
			slog.Warn("a device log gave up its lines: too many closed sessions' logs were waiting", "recording", logs.closed[oldest].Recording)
			logs.closed[oldest] = omittedDeviceLog(logs.closed[oldest], protocol.DeviceEvidenceOmittedHandoff)
		}
		if len(logs.closed) >= maxClosedDeviceLogEntries {
			logs.dropped++
			slog.Warn("a device log was dropped: too many closed sessions' logs were waiting", "recording", logs.closed[0].Recording)
			logs.closed = logs.closed[1:]
		}
		logs.closed = append(logs.closed, artifact)
	}
	logs.current = nil
}

// omittedDeviceLog is a log reduced to its omission: no lines, a reason.
func omittedDeviceLog(log protocol.DeviceLogArtifact, reason string) protocol.DeviceLogArtifact {
	return protocol.DeviceLogArtifact{
		Kind: protocol.ArtifactDeviceLog, DeviceLabel: log.DeviceLabel, Platform: log.Platform, LogType: log.LogType,
		Recording: log.Recording, Sequence: log.Sequence, StartedAt: log.StartedAt, EndedAt: log.EndedAt, OmittedReason: reason,
	}
}

// deviceLogArtifact is a session's log as the engine takes it, emptying
// its buffer. A log read but empty is none (an archive keeps no empty
// device file); a log never read is handed over once as an omission
// (DeviceEvidenceOmittedLogUnreadable), so the archive says why the
// session has none. A log still unreadable as it is taken ends with a line
// that marks the gap.
func (a *Appium) deviceLogArtifact(log *sessionLog) (protocol.DeviceLogArtifact, bool) {
	if !protocol.ValidDeviceRecording(log.recording) {
		return protocol.DeviceLogArtifact{}, false
	}
	now := time.Now()
	if !log.read {
		if log.reported {
			return protocol.DeviceLogArtifact{}, false
		}
		log.reported = true
		return protocol.DeviceLogArtifact{
			Kind: protocol.ArtifactDeviceLog, DeviceLabel: a.record.DeviceLabel, Platform: log.platform, Recording: log.recording,
			Sequence: log.sequence, StartedAt: log.startedAt, EndedAt: now, OmittedReason: protocol.DeviceEvidenceOmittedLogUnreadable,
		}, true
	}
	if !log.unreadableSince.IsZero() && log.buffer.Len() > 0 {
		log.buffer.Add(protocol.DeviceLogGapMarker(log.unreadableSince, now))
		log.unreadableSince = now
	}
	if log.buffer.Len() == 0 {
		return protocol.DeviceLogArtifact{}, false
	}
	ended := log.lastRead
	if ended.IsZero() {
		ended = now
	}
	head, tail, omittedLines, omittedBytes := log.buffer.Take()
	artifact := protocol.DeviceLogArtifact{
		Kind: protocol.ArtifactDeviceLog, DeviceLabel: a.record.DeviceLabel, Platform: log.platform, LogType: log.logType,
		Recording: log.recording, Sequence: log.sequence, Clock: log.clock,
		StartedAt: log.startedAt, EndedAt: ended,
		Head: head, Tail: tail, OmittedLines: omittedLines, OmittedBytes: omittedBytes,
	}
	if w := a.crash; w != nil {
		artifact.App, artifact.Apps = w.app, w.appList()
	}
	return artifact, true
}

// keepDeviceLog adds the entries of a log read to the open session's log.
// A backlog (the session's first read) keeps only the lines logged from
// just before the session was asked for (widened by the offset's error),
// which needs the device clock; without it the backlog is left out, as
// crash detection leaves it out. A re-probe's read after the session's log
// was read before is no backlog: the server returns the lines since the
// last read. A read that returns as many entries as the server's buffer
// holds is marked: older lines may have been dropped by the server.
func (a *Appium) keepDeviceLog(entries []logEntry, logType string, backlog bool) {
	logs := a.deviceLogs
	if logs == nil || logs.current == nil {
		return
	}
	log := logs.current
	now := time.Now()
	if log.read {
		backlog = false
	}
	previousRead := log.lastRead
	log.read, log.lastRead = true, now
	if log.logType == "" {
		log.logType = logType
	}
	if log.platform == "" && a.crash != nil {
		log.platform = a.crash.platform
	}
	if !log.unreadableSince.IsZero() {
		// The log is readable again: a line marks the gap.
		log.buffer.Add(protocol.DeviceLogGapMarker(log.unreadableSince, now))
		log.unreadableSince = time.Time{}
	} else if !backlog && len(entries) >= serverLogBufferEntries {
		if previousRead.IsZero() {
			previousRead = log.startedAt
		}
		log.buffer.Add(protocol.DeviceLogBufferFullMarker(now, previousRead))
	}
	var since time.Time
	if backlog {
		if !log.clock.Known() {
			return
		}
		slack := backlogSlack + time.Duration(log.clock.ErrorMs)*time.Millisecond
		since = log.sessionStarted.Add(-slack).Add(time.Duration(*log.clock.OffsetMs) * time.Millisecond)
	}
	keeping := !backlog
	for _, entry := range entries {
		for line := range strings.SplitSeq(strings.TrimRight(entry.Message, "\r\n"), "\n") {
			line = strings.TrimRight(line, "\r")
			if backlog {
				// A line without a time (a continuation) follows the last
				// timed line's decision.
				if instant, ok := log.clock.DeviceInstant(protocol.ParseDeviceLogLine(line, log.platform)); ok {
					keeping = !instant.Before(since)
				}
			}
			if keeping {
				log.buffer.Add(line)
			}
		}
	}
}

// noteDeviceLogSessionLost ends the open session's log with a line saying
// the session was lost, once: what the device logged after the last read
// was not read in this session.
func (a *Appium) noteDeviceLogSessionLost() {
	logs := a.deviceLogs
	if logs == nil || logs.current == nil || !logs.current.read {
		return
	}
	log := logs.current
	last := log.lastRead
	if !log.unreadableSince.IsZero() {
		last = log.unreadableSince
		log.unreadableSince = time.Time{}
	}
	log.buffer.Add(protocol.DeviceLogSessionLostMarker(time.Now(), last))
}

// drainLostSessionLog reads the log of a session whose automation server
// died once more before the session is given up: the server still holds
// the session and serves its log through adb, and the lines that explain
// the loss (the app's crash, the instrumentation's) were logged since the
// last read. It returns the time it took, which the step leaves out.
func (a *Appium) drainLostSessionLog(ctx context.Context) time.Duration {
	logs, w := a.deviceLogs, a.crash
	if logs == nil || logs.current == nil || w == nil || w.logType == "" || a.session == "" || a.driver == nil {
		return 0
	}
	started := time.Now()
	readCtx, cancel := context.WithTimeout(ctx, crashLogReadTimeout)
	defer cancel()
	if entries, err := a.driver.readLog(readCtx, a.session, w.logPath, w.logType); err == nil {
		a.keepDeviceLog(entries, w.logType, false)
	}
	return time.Since(started)
}

// noteDeviceLogUnreadable marks the time the session's log stopped being
// readable, so the line that marks the gap says from when.
func (a *Appium) noteDeviceLogUnreadable() {
	if logs := a.deviceLogs; logs != nil && logs.current != nil && logs.current.unreadableSince.IsZero() {
		logs.current.unreadableSince = time.Now()
	}
}

// noteDeviceLogReadFailed marks a failed log read. Appium's log read is
// destructive: a read the client gave up on (a timeout, a cancelled step,
// a reset connection) may have been served, and the lines the device
// logged since the last read lost. The next read that succeeds marks the
// stretch from the last read with a gap line, as an unreadable stretch is.
func (a *Appium) noteDeviceLogReadFailed() {
	logs := a.deviceLogs
	if logs == nil || logs.current == nil || !logs.current.unreadableSince.IsZero() {
		return
	}
	since := logs.current.lastRead
	if since.IsZero() {
		since = time.Now()
	}
	logs.current.unreadableSince = since
}

// measureDeviceClock reads the device's time once, bracketed by the
// command's send and answer: the offset is the device time minus the
// command's midpoint. On an Android session of the local provider whose
// server runs shell commands, date +%s.%N%z through mobile: shell gives the
// time to the nanosecond (error: half the round trip plus a millisecond).
// Otherwise, or when the shell is refused or its answer has no fraction
// (a date without %N), mobile: getDeviceTime is asked, then the older
// device system_time route. A device time given to the second
// (UiAutomator2's getDeviceTime reads it with date +%T) is taken at the
// middle of its second, and its error bound grows by half a second. If
// none answers a time, the log has no offset and says why.
func (a *Appium) measureDeviceClock(ctx context.Context) protocol.DeviceLogClock {
	if a.driver == nil || a.session == "" {
		return protocol.DeviceLogClock{Unavailable: "no device session"}
	}
	readCtx, cancel := context.WithTimeout(ctx, deviceClockTimeout)
	defer cancel()
	if clock, ok := a.measureShellClock(readCtx); ok {
		return clock
	}
	var raw string
	source := protocol.DeviceClockSourceDeviceTime
	sent := time.Now()
	err := a.driver.execute(readCtx, a.session, "mobile: getDeviceTime", []any{map[string]any{"format": deviceTimeFormat}}, &raw)
	answered := time.Now()
	if err != nil && !isSessionGone(err) && readCtx.Err() == nil {
		raw, source = "", protocol.DeviceClockSourceSystemTime
		sent = time.Now()
		err = a.driver.call(readCtx, http.MethodGet, "/session/"+url.PathEscape(a.session)+"/appium/device/system_time", nil, &raw)
		answered = time.Now()
	}
	if err != nil {
		return protocol.DeviceLogClock{Unavailable: boundReason("the device time could not be read: " + err.Error())}
	}
	device, resolution, err := parseDeviceTime(raw)
	if err != nil {
		return protocol.DeviceLogClock{Unavailable: boundReason(err.Error())}
	}
	return deviceClockFrom(device.Add(resolution/2), sent, answered, resolution/2, source)
}

// deviceClockFrom is the clock a device time read between sent and
// answered gives, its error bound half the round trip plus resolutionError.
func deviceClockFrom(device, sent, answered time.Time, resolutionError time.Duration, source string) protocol.DeviceLogClock {
	roundTrip := answered.Sub(sent)
	midpoint := sent.Add(roundTrip / 2)
	offset := device.Sub(midpoint).Milliseconds()
	_, zone := device.Zone()
	zoneMinutes := zone / 60
	return protocol.DeviceLogClock{
		OffsetMs: &offset, ErrorMs: (roundTrip/2 + resolutionError).Milliseconds(), RoundTripMs: roundTrip.Milliseconds(),
		MeasuredAt: midpoint.UTC(), DeviceUTCOffsetMinutes: &zoneMinutes, Source: source,
	}
}

// measureShellClock reads the device time with date +%s.%N%z through
// mobile: shell, when the server may run it: an Android session of the
// local provider (the shell metric sources' rule) whose server has not
// refused the shell, in this session's metric probe or an earlier clock
// read. A refusal is remembered; an answer without nanoseconds (a date
// without %N prints the letter) falls back to getDeviceTime.
func (a *Appium) measureShellClock(ctx context.Context) (protocol.DeviceLogClock, bool) {
	logs := a.deviceLogs
	if logs == nil || !logs.localShell || logs.shellOff || a.launchPlatform() != "android" || a.samplerRefusedShell() {
		return protocol.DeviceLogClock{}, false
	}
	sent := time.Now()
	raw, err := a.shell(ctx, "date", "+%s.%N%z")
	answered := time.Now()
	if err != nil {
		if shellRefused(err) {
			logs.shellOff = true
		}
		return protocol.DeviceLogClock{}, false
	}
	device, ok := parseShellDeviceTime(raw)
	if !ok {
		return protocol.DeviceLogClock{}, false
	}
	return deviceClockFrom(device, sent, answered, shellClockResolution, protocol.DeviceClockSourceShellDate), true
}

// samplerRefusedShell reports a session whose metric probe found the
// server's shell off.
func (a *Appium) samplerRefusedShell() bool {
	s := a.sampler
	if s == nil {
		return false
	}
	for id, reason := range s.rejected {
		if strings.HasPrefix(id, "mobile: shell") && strings.Contains(reason, shellOffReason) {
			return true
		}
	}
	return false
}

// shellRefused reports a mobile: shell the server will not run (its
// adb_shell insecure feature is off).
func shellRefused(err error) bool {
	text := err.Error()
	return strings.Contains(text, "adb_shell") || strings.Contains(strings.ToLower(text), "insecure feature")
}

// parseShellDeviceTime reads date +%s.%N%z ("1766400000.123456789+0100"):
// seconds since the epoch with nine fraction digits, then the zone. An
// all-zero fraction is not trusted to be finer than the second.
func parseShellDeviceTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	cut := strings.LastIndexAny(raw, "+-")
	if cut <= 0 || len(raw)-cut != 5 {
		return time.Time{}, false
	}
	stamp, zoneText := raw[:cut], raw[cut:]
	seconds, fraction, found := strings.Cut(stamp, ".")
	if !found || len(fraction) != 9 || !allDigits(seconds) || !allDigits(fraction) || strings.Trim(fraction, "0") == "" || len(seconds) > 12 {
		return time.Time{}, false
	}
	zone, err := time.Parse("-0700", zoneText)
	if err != nil {
		return time.Time{}, false
	}
	var secs, nanos int64
	for _, digit := range seconds {
		secs = secs*10 + int64(digit-'0')
	}
	for _, digit := range fraction {
		nanos = nanos*10 + int64(digit-'0')
	}
	return time.Unix(secs, nanos).In(zone.Location()), true
}

func allDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// deviceTimeLayouts are the shapes a device time comes back in.
var deviceTimeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05Z0700"}

// parseDeviceTime reads a device time with its zone and says its
// resolution: a millisecond when it has a fraction other than zero, else a
// second.
func parseDeviceTime(raw string) (time.Time, time.Duration, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range deviceTimeLayouts {
		parsed, err := time.Parse(layout, raw)
		if err != nil {
			continue
		}
		resolution := time.Second
		if parsed.Nanosecond() != 0 {
			resolution = time.Millisecond
		}
		return parsed, resolution, nil
	}
	return time.Time{}, 0, errors.New(boundReason(fmt.Sprintf("the device time %q has no recognised format", firstLine(raw))))
}

var _ protocol.DeviceLogArtifactProvider = (*Appium)(nil)
var _ protocol.ClosedDeviceLogArtifactProvider = (*Appium)(nil)

// TakeDeviceLogArtifacts hands over the closed sessions' logs and the open
// session's (protocol.DeviceLogArtifactProvider); the open session starts a
// new log, its next in sequence. The engine calls it as the virtual user
// ends, right after FlushDeviceSamples read the log one last time.
func (a *Appium) TakeDeviceLogArtifacts() []protocol.DeviceLogArtifact {
	a.busy.Lock()
	defer a.busy.Unlock()
	logs := a.deviceLogs
	if logs == nil {
		return nil
	}
	out := logs.closed
	logs.closed = nil
	if current := logs.current; current != nil {
		if artifact, ok := a.deviceLogArtifact(current); ok {
			out = append(out, artifact)
			if artifact.OmittedReason == "" {
				logs.current = &sessionLog{
					recording: current.recording, sequence: current.sequence + 1, buffer: current.buffer, clock: current.clock,
					platform: current.platform, logType: current.logType, sessionStarted: current.sessionStarted, startedAt: time.Now(),
					lastRead: current.lastRead, read: true, unreadableSince: current.unreadableSince,
				}
			}
		}
	}
	return out
}

// TakeClosedDeviceLogArtifacts hands over the logs of the sessions a
// renewal replaced (protocol.ClosedDeviceLogArtifactProvider).
func (a *Appium) TakeClosedDeviceLogArtifacts() []protocol.DeviceLogArtifact {
	a.busy.Lock()
	defer a.busy.Unlock()
	if a.deviceLogs == nil {
		return nil
	}
	out := slices.Clip(a.deviceLogs.closed)
	a.deviceLogs.closed = nil
	return out
}
