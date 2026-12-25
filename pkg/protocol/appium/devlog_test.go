package appium

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// deviceLogConfig turns the device log on, with the hub correction off as
// the crash tests have it.
func deviceLogConfig() map[string]any {
	config := maps.Clone(noHubCorrection)
	config["appium_evidence_device_log"] = true
	return config
}

// deviceLogLines are the artifact's kept lines, head then tail.
func deviceLogLines(artifact protocol.DeviceLogArtifact) []string {
	return append(slices.Clone(artifact.Head), artifact.Tail...)
}

// The device log keeps every line a read returns, from every process, in
// the session it was read in: the backlog only from just before the
// session was asked for (with the device clock known), each later read
// whole. A take starts the open session's next log; a renewal closes the
// session's log and starts a new recording's.
func TestDeviceLogKeptAcrossStepsAndRenewal(t *testing.T) {
	zone := time.FixedZone("device", 2*3600)
	const ahead = 1500 * time.Millisecond
	deviceNow := func() time.Time { return time.Now().Add(ahead).In(zone) }
	now := deviceNow()
	backlog := []logEntry{
		threadtime(now.Add(-time.Hour), 100, 100, "I", "Old", "an hour before the session"),
		threadtime(now.Add(-time.Hour), 100, 100, "I", "Old", "continued"),
		threadtime(now.Add(-200*time.Millisecond), 900, 900, "I", "ActivityManager", "Start proc 4321:"+contactsPackage+"/u0a1 for activity"),
		{Timestamp: 0, Level: "ALL", Message: "\tat continuation without a time"},
	}
	stepLines := []logEntry{
		threadtime(now.Add(time.Second), 4321, 4321, "D", "Contacts", "opened search"),
		{Level: "ALL", Message: threadtime(now.Add(time.Second), 77, 77, "W", "Other", "first\nsecond").Message},
	}
	fake := &fakeAppium{deviceClock: deviceNow, logBatches: [][]logEntry{backlog, stepLines, {threadtime(now.Add(2*time.Second), 4321, 4321, "I", "Contacts", "typed")}}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("%d logs", len(logs))
	}
	first := logs[0]
	lines := deviceLogLines(first)
	if first.Sequence != 1 || !protocol.ValidDeviceRecording(first.Recording) || first.Kind != protocol.ArtifactDeviceLog ||
		first.LogType != "logcat" || first.Platform != "android" || first.App != contactsPackage {
		t.Fatalf("log %+v", first)
	}
	if slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, "an hour before") || line == "continued" }) {
		t.Fatalf("the old backlog was kept: %q", lines)
	}
	if !slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, "Start proc 4321") }) ||
		!slices.Contains(lines, "\tat continuation without a time") || !slices.Contains(lines, "second") || len(lines) != 5 {
		t.Fatalf("lines %q", lines)
	}
	clock := first.Clock
	if !clock.Known() || clock.Unavailable != "" || *clock.DeviceUTCOffsetMinutes != 120 || clock.Source != protocol.DeviceClockSourceDeviceTime || fake.shellDateReads != 0 {
		t.Fatalf("clock %+v", clock)
	}
	if offset := time.Duration(*clock.OffsetMs) * time.Millisecond; offset < ahead-250*time.Millisecond || offset > ahead+250*time.Millisecond || clock.ErrorMs > 250 {
		t.Fatalf("offset %v ± %dms, want about %v", offset, clock.ErrorMs, ahead)
	}
	// A take with nothing read since keeps nothing new.
	if again := device.TakeDeviceLogArtifacts(); len(again) != 0 {
		t.Fatalf("an empty second take: %+v", again)
	}
	if result := run(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "Search", Value: "acme"}); !result.Success {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
	device.busy.Lock()
	device.lost.Store(true)
	device.busy.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	closed := device.TakeClosedDeviceLogArtifacts()
	if len(closed) != 1 || closed[0].Recording != first.Recording || closed[0].Sequence != 2 || !slices.ContainsFunc(deviceLogLines(closed[0]), func(line string) bool { return strings.HasSuffix(line, "typed") }) {
		t.Fatalf("closed %+v", closed)
	}
	if again := device.TakeClosedDeviceLogArtifacts(); len(again) != 0 {
		t.Fatalf("closed taken twice: %+v", again)
	}
	// The renewed session's log is its own recording's, from 1; read but
	// empty, it is none.
	if renewed := device.TakeDeviceLogArtifacts(); len(renewed) != 0 {
		t.Fatalf("an empty renewed log was kept: %+v", renewed)
	}
	fake.mu.Lock()
	fake.logOnScreenshot = []logEntry{threadtime(time.Now().Add(ahead).In(zone), 4321, 4321, "I", "Contacts", "renewed")}
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	renewed := device.TakeDeviceLogArtifacts()
	if len(renewed) != 1 || renewed[0].Recording == first.Recording || renewed[0].Sequence != 1 || renewed[0].Recording != device.evidence.recording {
		t.Fatalf("renewed %+v", renewed)
	}
	if fake.deviceTimeReads != 2 {
		t.Fatalf("%d device time reads, want one per session", fake.deviceTimeReads)
	}
}

// Without a device time the log has no offset and says why; its backlog
// is left out (it cannot be told from earlier sessions'), later reads are
// kept. The older system_time route, to the second, is used when mobile:
// getDeviceTime is unknown.
func TestDeviceLogClockFallbacks(t *testing.T) {
	backlog := []logEntry{threadtime(time.Now(), 1, 1, "I", "Backlog", "line")}
	later := []logEntry{threadtime(time.Now(), 1, 1, "I", "Step", "line")}
	fake := &fakeAppium{logBatches: [][]logEntry{backlog, later}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 || logs[0].Clock.OffsetMs != nil || logs[0].Clock.Unavailable == "" {
		t.Fatalf("logs %+v", logs)
	}
	if lines := deviceLogLines(logs[0]); len(lines) != 1 || !strings.Contains(lines[0], "Step") {
		t.Fatalf("lines %q", lines)
	}

	seconds := &fakeAppium{deviceClock: func() time.Time { return time.Now().Add(-3 * time.Second).UTC() }, systemTimeOnly: true, logBatches: [][]logEntry{nil, later}}
	device, err = startAppiumWith(t, seconds, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs = device.TakeDeviceLogArtifacts()
	if len(logs) != 1 || !logs[0].Clock.Known() || logs[0].Clock.ErrorMs < 500 || seconds.deviceTimeReads != 2 || logs[0].Clock.Source != protocol.DeviceClockSourceSystemTime {
		t.Fatalf("second-resolution clock %+v (%d reads)", logs, seconds.deviceTimeReads)
	}
	if offset := *logs[0].Clock.OffsetMs; offset < -4000 || offset > -2000 {
		t.Fatalf("offset %dms, want about -3000 (±1000 for the second's resolution)", offset)
	}
}

// Off by default: no device time is read and no log is kept.
func TestDeviceLogOffByDefault(t *testing.T) {
	fake := &fakeAppium{deviceClock: time.Now, logBatches: [][]logEntry{nil, {threadtime(time.Now(), 1, 1, "I", "T", "m")}}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if logs := device.TakeDeviceLogArtifacts(); len(logs) != 0 || fake.deviceTimeReads != 0 {
		t.Fatalf("logs %+v, %d device time reads", logs, fake.deviceTimeReads)
	}
	if !slices.Contains(device.RuntimeCapabilities().Features, FeatureDeviceLogV1) {
		t.Fatal("the generator does not announce device_log_v1")
	}
}

// A log that could not be read for a while says so where the gap is; a
// session whose log never became readable keeps none.
func TestDeviceLogMarksTheUnreadableGap(t *testing.T) {
	fake := &fakeAppium{logBlocked: true}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	// A log never read is handed over once, as an omission with no lines.
	if logs := device.TakeDeviceLogArtifacts(); len(logs) != 1 || logs[0].OmittedReason != protocol.DeviceEvidenceOmittedLogUnreadable || len(deviceLogLines(logs[0])) != 0 || logs[0].Recording != device.evidence.recording {
		t.Fatalf("an unread log: %+v", logs)
	}
	if again := device.TakeDeviceLogArtifacts(); len(again) != 0 {
		t.Fatalf("the omission was handed over twice: %+v", again)
	}
	device.crash.reprobeSteps = 1
	fake.mu.Lock()
	fake.logBlocked = false
	fake.logBatches = [][]logEntry{nil, {threadtime(time.Now(), 1, 1, "I", "T", "after the gap")}}
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %+v", logs)
	}
	lines := deviceLogLines(logs[0])
	if len(lines) < 2 || !protocol.IsDeviceLogMarker(lines[0]) || !strings.Contains(lines[0], "could not be read") || !strings.HasSuffix(lines[len(lines)-1], "after the gap") {
		t.Fatalf("lines %q", lines)
	}
}

// A single failed log read (the server may have served it and forgotten
// its lines) marks the stretch from the last read when the log is read
// again, though the log never became unreadable.
func TestDeviceLogMarksAFailedRead(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	for len(fake.logBatches) < fake.logReads+1 {
		fake.logBatches = append(fake.logBatches, nil)
	}
	fake.logBatches[fake.logReads] = []logEntry{threadtime(time.Now(), 1, 1, "I", "T", "before")}
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	fake.logFailNext = true
	for len(fake.logBatches) < fake.logReads+2 {
		fake.logBatches = append(fake.logBatches, nil)
	}
	fake.logBatches[fake.logReads] = []logEntry{threadtime(time.Now(), 1, 1, "I", "T", "lost with the read")}
	fake.logBatches[fake.logReads+1] = []logEntry{threadtime(time.Now(), 1, 1, "I", "T", "after")}
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if device.crash.unavailable != "" {
		t.Fatalf("one failed read made the log unavailable: %s", device.crash.unavailable)
	}
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %+v", logs)
	}
	lines := deviceLogLines(logs[0])
	marker := slices.IndexFunc(lines, protocol.IsDeviceLogMarker)
	before := slices.IndexFunc(lines, func(line string) bool { return strings.HasSuffix(line, "before") })
	after := slices.IndexFunc(lines, func(line string) bool { return strings.HasSuffix(line, "after") })
	if before < 0 || after < 0 || marker < before || marker > after || !strings.Contains(lines[marker], "could not be read") || slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, "lost with the read") }) {
		t.Fatalf("lines %q", lines)
	}
}

// A read with a context already done (a step stopped by the run's end) is
// never sent, so the server keeps its lines: no gap is marked, and the next
// read keeps them all.
func TestDeviceLogDoneContextMarksNoGap(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	reads := fake.logReads
	fake.mu.Unlock()
	done, cancel := context.WithCancel(context.Background())
	cancel()
	device.readCrashLog(done)
	fake.mu.Lock()
	if fake.logReads != reads {
		fake.mu.Unlock()
		t.Fatalf("a read was sent with a done context")
	}
	for len(fake.logBatches) < fake.logReads+1 {
		fake.logBatches = append(fake.logBatches, nil)
	}
	fake.logBatches[fake.logReads] = []logEntry{threadtime(time.Now(), 1, 1, "I", "T", "kept by the server")}
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %+v", logs)
	}
	lines := deviceLogLines(logs[0])
	if slices.ContainsFunc(lines, protocol.IsDeviceLogMarker) || !slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, "kept by the server") }) {
		t.Fatalf("lines %q", lines)
	}
}

// devicelogLocalConfig is deviceLogConfig with the local provider (whose
// shell commands may be sent) and no metrics.
func deviceLogLocalConfig() map[string]any {
	config := deviceLogConfig()
	config["appium_provider"] = "local"
	config["appium_metrics_enabled"] = false
	return config
}

// On the local provider the device time is read with date +%s.%N%z through
// mobile: shell, to the nanosecond: the error bound is half the round trip
// plus a millisecond, not the half second getDeviceTime's whole seconds
// add.
func TestDeviceLogClockFromShellDate(t *testing.T) {
	zone := time.FixedZone("device", -5*3600)
	const ahead = 1500 * time.Millisecond
	fake := &fakeAppium{shellDate: "nanos", deviceClock: func() time.Time { return time.Now().Add(ahead).In(zone) }, logBatches: [][]logEntry{nil, {threadtime(time.Now().Add(ahead).In(zone), 1, 1, "I", "T", "line")}}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogLocalConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %+v", logs)
	}
	clock := logs[0].Clock
	if !clock.Known() || clock.Source != protocol.DeviceClockSourceShellDate || *clock.DeviceUTCOffsetMinutes != -300 || fake.shellDateReads != 1 || fake.deviceTimeReads != 0 {
		t.Fatalf("clock %+v (%d shell reads, %d device time reads)", clock, fake.shellDateReads, fake.deviceTimeReads)
	}
	if clock.ErrorMs != clock.RoundTripMs/2+1 && clock.ErrorMs != (clock.RoundTripMs+1)/2+1 {
		t.Fatalf("error %dms for a %dms round trip, want half of it plus 1ms", clock.ErrorMs, clock.RoundTripMs)
	}
	if offset := time.Duration(*clock.OffsetMs) * time.Millisecond; offset < ahead-100*time.Millisecond || offset > ahead+100*time.Millisecond {
		t.Fatalf("offset %v, want about %v", offset, ahead)
	}
	t.Logf("clock: offset %dms ± %dms (round trip %dms, %s)", *clock.OffsetMs, clock.ErrorMs, clock.RoundTripMs, clock.Source)
}

// A server that refuses mobile: shell, or a date without %N, falls back to
// getDeviceTime; a refusal is remembered across renewals, and so is a
// refusal the metric probe saw. A generic provider never sends the shell.
func TestDeviceLogClockShellFallbacks(t *testing.T) {
	deviceNow := func() time.Time { return time.Now().Add(time.Second).UTC() }
	refused := &fakeAppium{shellDate: "refused", deviceClock: deviceNow}
	device, err := startAppiumWith(t, refused, contactsCapabilities(false), deviceLogLocalConfig())
	if err != nil {
		t.Fatal(err)
	}
	if clock := device.deviceLogs.current.clock; clock.Source != protocol.DeviceClockSourceDeviceTime || !clock.Known() || refused.shellDateReads != 1 {
		t.Fatalf("refused shell: clock %+v (%d shell reads)", clock, refused.shellDateReads)
	}
	device.busy.Lock()
	device.lost.Store(true)
	device.busy.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if clock := device.deviceLogs.current.clock; clock.Source != protocol.DeviceClockSourceDeviceTime || refused.shellDateReads != 1 || refused.deviceTimeReads != 2 {
		t.Fatalf("after the renewal: clock %+v (%d shell reads, %d device time reads)", clock, refused.shellDateReads, refused.deviceTimeReads)
	}

	literal := &fakeAppium{shellDate: "literal", deviceClock: deviceNow}
	device, err = startAppiumWith(t, literal, contactsCapabilities(false), deviceLogLocalConfig())
	if err != nil {
		t.Fatal(err)
	}
	if clock := device.deviceLogs.current.clock; clock.Source != protocol.DeviceClockSourceDeviceTime || literal.shellDateReads != 1 || literal.deviceTimeReads != 1 {
		t.Fatalf("a date without %%N: clock %+v", clock)
	}
	// It is not remembered as a refusal: the next session asks again.
	if device.deviceLogs.shellOff {
		t.Fatal("an unparsable answer was taken for a refusal")
	}

	// The metric probe already found the shell off: no shell read.
	device.busy.Lock()
	device.sampler = &deviceSampler{rejected: map[string]string{"mobile: shell top": shellOffReason}}
	reads := literal.shellDateReads
	clock := device.measureDeviceClock(context.Background())
	device.busy.Unlock()
	if clock.Source != protocol.DeviceClockSourceDeviceTime || literal.shellDateReads != reads {
		t.Fatalf("with the sampler's refusal: clock %+v, %d shell reads", clock, literal.shellDateReads-reads)
	}

	generic := &fakeAppium{shellDate: "nanos", deviceClock: deviceNow}
	if _, err := startAppiumWith(t, generic, contactsCapabilities(false), deviceLogConfig()); err != nil {
		t.Fatal(err)
	}
	if generic.shellDateReads != 0 || generic.deviceTimeReads != 1 {
		t.Fatalf("generic provider: %d shell reads", generic.shellDateReads)
	}
}

func TestParseShellDeviceTime(t *testing.T) {
	at, ok := parseShellDeviceTime("1766400000.123456789+0100\n")
	if !ok || at.Unix() != 1766400000 || at.Nanosecond() != 123456789 {
		t.Fatalf("parsed %v %v", at, ok)
	}
	if _, zone := at.Zone(); zone != 3600 {
		t.Fatalf("zone %d", zone)
	}
	for _, raw := range []string{"1766400000.N+0100", "1766400000.%N+0100", "1766400000+0100", "1766400000.123456789", "1766400000.000000000+0000", "Mon Dec 22 10:00:00 UTC 2026", "1766400000.12345+0100", ""} {
		if _, ok := parseShellDeviceTime(raw); ok {
			t.Errorf("%q parsed", raw)
		}
	}
}

// When the automation server dies under a step, the server still holds the
// session: its log is read once more (the lines that explain the loss) and
// ends with a line saying the session was lost. When even that read fails,
// the line still says so.
func TestDeviceLogDrainsALostSession(t *testing.T) {
	for _, served := range []bool{true, false} {
		now := time.Now()
		fake := &fakeAppium{logAfterCrash: served, logBatches: [][]logEntry{nil, {threadtime(now, 1, 1, "I", "Step", "before")}, {threadtime(now, 4321, 4321, "E", "AndroidRuntime", "FATAL EXCEPTION: main")}}}
		device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
		if err != nil {
			t.Fatal(err)
		}
		run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
		fake.mu.Lock()
		fake.crashed = true
		fake.mu.Unlock()
		if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); result.Success || !device.SessionLost() {
			t.Fatalf("served=%v: the step did not lose the session: %+v", served, result)
		}
		if err := device.RenewSession(context.Background()); err != nil {
			t.Fatal(err)
		}
		closed := device.TakeClosedDeviceLogArtifacts()
		if len(closed) != 1 {
			t.Fatalf("served=%v: closed %+v", served, closed)
		}
		lines := deviceLogLines(closed[0])
		last := lines[len(lines)-1]
		if !protocol.IsDeviceLogMarker(last) || !strings.Contains(last, "the device session was lost at") {
			t.Fatalf("served=%v: last line %q", served, last)
		}
		drained := slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, "FATAL EXCEPTION") })
		if drained != served {
			t.Fatalf("served=%v: lines %q", served, lines)
		}
	}
}

// A read that returns as many entries as the server's buffer holds is
// marked: older lines may have been dropped by the server between reads.
func TestDeviceLogMarksAFullServerBuffer(t *testing.T) {
	full := make([]logEntry, serverLogBufferEntries)
	for i := range full {
		full[i] = threadtime(time.Now(), 1, 1, "V", "Chatty", "line")
	}
	fake := &fakeAppium{logBatches: [][]logEntry{nil, {threadtime(time.Now(), 1, 1, "I", "T", "few")}, full}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs := device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %d", len(logs))
	}
	lines := deviceLogLines(logs[0])
	markers := 0
	for i, line := range lines {
		if protocol.IsDeviceLogMarker(line) {
			markers++
			if i != 1 || !strings.Contains(line, "buffer was full") {
				t.Fatalf("marker %d: %q", i, line)
			}
		}
	}
	if markers != 1 || len(lines) != serverLogBufferEntries+2 {
		t.Fatalf("%d markers in %d lines", markers, len(lines))
	}
}

// A re-probe's read after the session's log was read before keeps every
// line (the server returns the lines since the last read), even with no
// device clock; a log still unreadable when it is taken ends with a line
// marking the gap.
func TestDeviceLogReprobeKeepsTheSessionsLines(t *testing.T) {
	fake := &fakeAppium{logBatches: [][]logEntry{nil, {threadtime(time.Now(), 1, 1, "I", "T", "a")}, {threadtime(time.Now(), 1, 1, "I", "T", "b")}}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), deviceLogConfig())
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	fake.mu.Lock()
	fake.logBlocked = true
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	// Taken while unreadable: the log ends with the gap's line.
	logs := device.TakeDeviceLogArtifacts()
	lines := deviceLogLines(logs[0])
	if len(logs) != 1 || len(lines) != 2 || !strings.HasSuffix(lines[0], ": a") || !strings.Contains(lines[1], "could not be read from") {
		t.Fatalf("taken while unreadable: %q", lines)
	}
	device.crash.reprobeSteps = 1
	fake.mu.Lock()
	fake.logBlocked = false
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	logs = device.TakeDeviceLogArtifacts()
	if len(logs) != 1 {
		t.Fatalf("logs %+v", logs)
	}
	lines = deviceLogLines(logs[0])
	if len(lines) != 2 || !strings.Contains(lines[0], "could not be read from") || !strings.HasSuffix(lines[1], ": b") || logs[0].Sequence != 2 {
		t.Fatalf("after the re-probe: %q", lines)
	}
}

// The backlog's threshold is widened by the offset's error bound, so the
// session's first lines are kept when the clock is coarse.
func TestDeviceLogBacklogAllowsTheClockError(t *testing.T) {
	started := time.Now().UTC()
	offset, zone := int64(0), 0
	device := &Appium{deviceLogs: &deviceLogs{enabled: true, current: &sessionLog{
		buffer: protocol.NewDeviceLogBuffer(protocol.MaxDeviceLogBytes), platform: "android", sessionStarted: started, startedAt: started,
		clock: protocol.DeviceLogClock{OffsetMs: &offset, ErrorMs: 3000, DeviceUTCOffsetMinutes: &zone, MeasuredAt: started},
	}}}
	device.keepDeviceLog([]logEntry{
		threadtime(started.Add(-6*time.Second), 1, 1, "I", "T", "older"),
		threadtime(started.Add(-4*time.Second), 1, 1, "I", "T", "within the error"),
	}, "logcat", true)
	head, tail, _, _ := device.deviceLogs.current.buffer.Take()
	lines := append(head, tail...)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "within the error") {
		t.Fatalf("lines %q", lines)
	}
}

// Past maxClosedDeviceLogs waiting logs the oldest gives up its lines and is
// only counted; past maxClosedDeviceLogEntries the oldest goes.
func TestDeviceLogClosedLogsAreBounded(t *testing.T) {
	device := &Appium{deviceLogs: &deviceLogs{enabled: true}}
	for range maxClosedDeviceLogEntries + 3 {
		log := &sessionLog{buffer: protocol.NewDeviceLogBuffer(protocol.MaxDeviceLogBytes), recording: newRecordingName(), sequence: 1, read: true, startedAt: time.Now()}
		log.buffer.Add("a line")
		device.deviceLogs.current = log
		device.closeDeviceLog()
	}
	closed := device.deviceLogs.closed
	kept := 0
	for _, log := range closed {
		switch {
		case log.OmittedReason == "":
			kept++
		case log.OmittedReason != protocol.DeviceEvidenceOmittedHandoff || len(log.Head)+len(log.Tail) != 0:
			t.Fatalf("omitted %+v", log)
		}
	}
	if len(closed) != maxClosedDeviceLogEntries || kept != maxClosedDeviceLogs || device.deviceLogs.dropped != 3 || closed[len(closed)-1].OmittedReason != "" {
		t.Fatalf("%d closed, %d kept, %d dropped", len(closed), kept, device.deviceLogs.dropped)
	}
}
