package appium

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The log fixtures are lab captures from an Android 16 emulator (Appium
// 3.9.1, UiAutomator2): android_logcat_crash.json is a trimmed read after
// `adb shell am crash com.google.android.contacts`, android_logcat_anr.json
// the four lines a frozen Contacts wrote when it stopped answering a tap.
// android_logcat_other_app_crash.json is synthetic: another app's crash and
// not-responding lines, and an app whose name only starts like Contacts'.
func logFixture(t *testing.T, name string) []logEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var entries []logEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	return entries
}

const crashedByAdb = "android.app.RemoteServiceException$CrashedByAdbException"

func TestCrashDetectedFromAndroidFatalException(t *testing.T) {
	events := parseAndroidLog(logFixture(t, "android_logcat_crash.json"), contactsPackage)
	if len(events) != 1 {
		t.Fatalf("events %+v", events)
	}
	event := events[0]
	if event.kind != crashKindCrash || event.app != contactsPackage || event.process != contactsPackage ||
		event.exception != crashedByAdb || event.message != "shell-induced crash" || event.source != crashSourceLog {
		t.Fatalf("event %+v", event)
	}
	if len(event.frames) != 10 || event.frames[0] != "at android.app.ActivityThread.throwRemoteServiceException(ActivityThread.java:2377)" {
		t.Fatalf("frames %q", event.frames)
	}
	if event.at.UnixMilli() != 1797780370254 || len(event.lines) != 13 {
		t.Fatalf("at %s, %d lines", event.at, len(event.lines))
	}

	// The same read through a session: the step during which it is found
	// fails as app_crash, names the exception and counts it; the next step
	// starts the app again first.
	fake := &fakeAppium{logBatches: [][]logEntry{nil, logFixture(t, "android_logcat_crash.json")}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) ||
		!strings.Contains(result.ErrorMessage, crashedByAdb+": shell-induced crash") || !result.NotRetryable {
		t.Fatalf("crashed step: success %v, %q, retryable %v", result.Success, result.ErrorMessage, !result.NotRetryable)
	}
	excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
	if excerpt["kind"] != crashKindCrash || excerpt["exception"] != crashedByAdb || excerpt["timestamp"] == nil || excerpt["detected_before_step"] != nil {
		t.Fatalf("excerpt %v", excerpt)
	}
	if encoded, _ := json.Marshal(excerpt); len(encoded) > maxCrashExcerptBytes {
		t.Fatalf("excerpt of %d bytes", len(encoded))
	}
	if device := result.ClientMetrics.Device; device == nil || !device.CrashWatch || device.AppCrashes != 1 || device.AppNotResponding != 0 {
		t.Fatalf("device metrics %+v", result.ClientMetrics.Device)
	}
	next := run(t, device, protocol.Action{Name: "Query", Type: "appium_type", Target: "Search", Value: "acme"})
	if !next.Success || next.ProtocolEvidence[DeviceRelaunchEvidence] == nil || next.DeviceLaunch != "" {
		t.Fatalf("next step: %+v", next)
	}
	if !slices.ContainsFunc(fake.executed, func(command map[string]any) bool { return command["script"] == "mobile: activateApp" }) {
		t.Fatalf("not relaunched: %v", fake.executed)
	}
	if next.ClientMetrics != nil && next.ClientMetrics.Device != nil && len(next.ClientMetrics.Device.Measures) > 0 {
		t.Fatalf("the relaunch was measured: %+v", next.ClientMetrics.Device)
	}
	// Only one crash, however many steps follow.
	if third := run(t, device, protocol.Action{Name: "Again", Type: "appium_tap", Target: "Search"}); !third.Success {
		t.Fatalf("third step: %q", third.ErrorMessage)
	}
	if device.crash.crashes != 1 {
		t.Fatalf("%d crashes counted", device.crash.crashes)
	}
}

func TestNotRespondingDetectedFromLog(t *testing.T) {
	lines := logFixture(t, "android_logcat_anr.json")
	events := parseAndroidLog(lines, contactsPackage)
	if len(events) != 1 {
		t.Fatalf("events %+v", events)
	}
	if event := events[0]; event.kind != crashKindNotResponding || event.process != contactsPackage ||
		!strings.HasPrefix(event.reason, "Input dispatching timed out") || len(event.lines) != 3 {
		t.Fatalf("event %+v", event)
	}
	// The WindowManager line and the ActivityManager one land in two reads
	// (the stack dump takes about 13 s): still one event.
	watch := newCrashWatch(evidenceConfig{})
	first := watch.dedupe(parseAndroidLog(lines[:2], contactsPackage))
	second := watch.dedupe(parseAndroidLog(lines[2:], contactsPackage))
	watch.count(first)
	watch.count(second)
	if len(first) != 1 || len(second) != 0 || watch.notResponding != 1 || watch.crashes != 0 {
		t.Fatalf("first %d, second %d, counted %d/%d", len(first), len(second), watch.notResponding, watch.crashes)
	}
	// Through a session: the step fails as app_not_responding.
	fake := &fakeAppium{logBatches: [][]logEntry{nil, lines}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppNotRespondingPrefix) ||
		result.ClientMetrics.Device.AppNotResponding != 1 || result.ClientMetrics.Device.AppCrashes != 0 {
		t.Fatalf("step: %q, %+v", result.ErrorMessage, result.ClientMetrics.Device)
	}
}

func TestCrashInOtherAppIgnored(t *testing.T) {
	if events := parseAndroidLog(logFixture(t, "android_logcat_other_app_crash.json"), contactsPackage); len(events) != 0 {
		t.Fatalf("another app's crash detected: %+v", events)
	}
	// The other app's events are its own.
	if events := parseAndroidLog(logFixture(t, "android_logcat_other_app_crash.json"), "com.example.otherapp"); len(events) != 2 ||
		events[0].kind != crashKindCrash || events[1].kind != crashKindNotResponding {
		t.Fatalf("other app: %+v", events)
	}
	// A named process of the app is the app.
	if !appProcess(contactsPackage+":remote", contactsPackage) || appProcess(contactsPackage+"extra", contactsPackage) {
		t.Fatal("process match")
	}
	// No app known: nothing is detected.
	if events := parseAndroidLog(logFixture(t, "android_logcat_crash.json"), ""); len(events) != 0 {
		t.Fatalf("no app: %+v", events)
	}
	fake := &fakeAppium{logBatches: [][]logEntry{nil, logFixture(t, "android_logcat_other_app_crash.json")}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
}

func TestLogBacklogDiscardedAtInit(t *testing.T) {
	fake := &fakeAppium{logBatches: [][]logEntry{logFixture(t, "android_logcat_crash.json")}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if fake.logReads != 1 {
		t.Fatalf("%d log reads at Init", fake.logReads)
	}
	result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"})
	if !result.Success || fake.logReads != 2 || device.crash.crashes != 0 {
		t.Fatalf("a crash from before the session was counted: %q, %d reads", result.ErrorMessage, fake.logReads)
	}
	// The first step carries the watch, with nothing counted.
	if device := result.ClientMetrics.Device; device == nil || !device.CrashWatch || device.AppCrashes != 0 {
		t.Fatalf("device metrics %+v", result.ClientMetrics)
	}
	if device.record.CrashLogSource != "logcat" || device.record.CrashWatchApp != contactsPackage || device.record.CrashWatchFrom != crashWatchFromCapability ||
		device.record.CrashLogUnavailable != "" {
		t.Fatalf("record %+v", device.record)
	}
	// A new session reads and discards its backlog too.
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	// The session was lost (as after a device restart) and is renewed.
	device.busy.Lock()
	device.lost = true
	device.busy.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.sessions != 2 {
		t.Fatalf("%d sessions", fake.sessions)
	}
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success || device.crash.crashes != 0 {
		t.Fatalf("after renewal: %q", result.ErrorMessage)
	}
}

// A crash between iterations is counted then and named by the next step.
func TestCrashBetweenIterationsNamedByNextStep(t *testing.T) {
	fake := &fakeAppium{logBatches: [][]logEntry{nil, nil, logFixture(t, "android_logcat_crash.json")}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Screenshot", Type: "appium_screenshot"})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !strings.Contains(result.ErrorMessage, "detected before the step began") {
		t.Fatalf("next step: %q", result.ErrorMessage)
	}
	if excerpt := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any); excerpt["detected_before_step"] != true {
		t.Fatalf("excerpt %v", excerpt)
	}
	if result.ProtocolEvidence[DeviceRelaunchEvidence] == nil || device.crash.crashes != 1 {
		t.Fatalf("relaunch %v, %d crashes", result.ProtocolEvidence[DeviceRelaunchEvidence], device.crash.crashes)
	}
}

// A provider that blocks the log command leaves the app-state check: a
// failed step that needed the app finds it not running on two reads.
func TestBlockedLogFallsBackToAppState(t *testing.T) {
	fake := &fakeAppium{logBlocked: true, appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), map[string]any{"appium_timing_hub_correction": false, "appium_evidence_relaunch_after_crash": false})
	if err != nil {
		t.Fatal(err)
	}
	if device.record.CrashLogSource != "" || !strings.Contains(device.record.CrashLogUnavailable, "log types") {
		t.Fatalf("record %+v", device.record)
	}
	result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !strings.Contains(result.ErrorMessage, "device log is unavailable") ||
		!strings.Contains(result.ErrorMessage, "no element matched") {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
	if fake.appStateRead != 2 {
		t.Fatalf("%d app-state reads, want 2", fake.appStateRead)
	}
	if excerpt := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any); excerpt["source"] != crashSourceAppState {
		t.Fatalf("excerpt %v", excerpt)
	}
	// A tap whose element was never found sent nothing: no transition,
	// crash or not.
	if result.DeviceTransition {
		t.Fatal("a tap that sent nothing became a transition")
	}
	// The app stays down: no new crash for the next failed step, and no
	// relaunch (relaunch_after_crash false).
	next := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if strings.HasPrefix(next.ErrorMessage, protocol.AppCrashPrefix) || next.ProtocolEvidence[DeviceRelaunchEvidence] != nil || device.crash.crashes != 1 {
		t.Fatalf("next: %q, %d crashes", next.ErrorMessage, device.crash.crashes)
	}
	if slices.ContainsFunc(fake.executed, func(command map[string]any) bool { return command["script"] == "mobile: activateApp" }) {
		t.Fatal("relaunched with relaunch_after_crash off")
	}

	// One read that misreports the app (as queryAppState does for Settings)
	// is no crash: the second read finds it in front.
	misread := &fakeAppium{logBlocked: true, appStates: []float64{appStateNotRunning, appStateForeground}}
	device, err = startAppiumWith(t, misread, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !strings.Contains(result.ErrorMessage, "no element matched") || device.crash.crashes != 0 {
		t.Fatalf("misread app state: %q", result.ErrorMessage)
	}
}

// With a readable log that shows nothing, a failed step keeps its own
// error: the app state is not asked (H1), whatever it would answer.
func TestReadableLogLeavesFailedStepItsError(t *testing.T) {
	fake := &fakeAppium{appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if result.Success || strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || fake.appStateRead != 0 || device.crash.crashes != 0 {
		t.Fatalf("step: %q, %d app-state reads", result.ErrorMessage, fake.appStateRead)
	}
}

// A launch that fails before or in its start command never counts as a
// crash (it closes the app itself); one whose start command succeeded and
// that then finds the app not running does, when the log is unavailable.
func TestLaunchFailureIsNoCrashUnlessItStarted(t *testing.T) {
	// The cold launch's close leaves the app running: precondition unmet.
	fake := &fakeAppium{logBlocked: true, launch: &fakeLaunch{state: appStateForeground, stuck: true, output: amStart("COLD", 300)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	device.launchStateLimit = 150 * time.Millisecond
	result := run(t, device, launchAction("cold"))
	if result.Success || !strings.HasPrefix(result.ErrorMessage, ErrorLaunchPreconditionUnmet) || device.crash.crashes != 0 {
		t.Fatalf("failed preparation: %q", result.ErrorMessage)
	}
	// am start's own error: the start command failed.
	fake = &fakeAppium{logBlocked: true, launch: &fakeLaunch{state: appStateNotRunning, output: "Starting: Intent { cmp=x/.NoSuch }\nError type 3\nError: Activity class {x/x.NoSuch} does not exist."}}
	if device, err = startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection); err != nil {
		t.Fatal(err)
	}
	result = run(t, device, launchAction("cold"))
	if result.Success || strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 0 {
		t.Fatalf("failed start command: %q", result.ErrorMessage)
	}
	// Started, then never ready, and the app is gone: a crash, with the
	// launch's tags kept (its own command failed: a failed launch) but no
	// launch measure.
	fake = &fakeAppium{logBlocked: true, readyAfter: 1000, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 300)}}
	if device, err = startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection); err != nil {
		t.Fatal(err)
	}
	launch := launchAction("cold")
	launch.Params["timeout_ms"] = float64(300)
	fake.mu.Lock()
	fake.appStates = []float64{appStateNotRunning}
	fake.mu.Unlock()
	result = run(t, device, launch)
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 1 || result.DeviceLaunch != LaunchCold {
		t.Fatalf("started launch: %q, launch %q", result.ErrorMessage, result.DeviceLaunch)
	}
	if result.ClientMetrics != nil && result.ClientMetrics.Device != nil && len(result.ClientMetrics.Device.Measures) > 0 {
		t.Fatalf("a crashed launch was measured: %+v", result.ClientMetrics.Device.Measures)
	}
}

// A step whose own command succeeded but that found a crash, or that names
// one from before it, is no transition or launch; one that failed itself
// keeps its tags.
func TestCrashedStepTags(t *testing.T) {
	crash := logFixture(t, "android_logcat_crash.json")
	// A launch that succeeded, with a crash found by the read after it.
	fake := &fakeAppium{readyAfter: 1, logBatches: [][]logEntry{nil, crash}, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 300)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("cold"))
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || result.DeviceLaunch != "" || result.DeviceTransition {
		t.Fatalf("launch: %q, launch %q, transition %v", result.ErrorMessage, result.DeviceLaunch, result.DeviceTransition)
	}
	if result.ClientMetrics != nil && result.ClientMetrics.Device != nil && len(result.ClientMetrics.Device.Measures) > 0 {
		t.Fatalf("measured: %+v", result.ClientMetrics.Device.Measures)
	}
	// A tap that succeeded: no transition.
	fake = &fakeAppium{logBatches: [][]logEntry{nil, crash}}
	if device, err = startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection); err != nil {
		t.Fatal(err)
	}
	if result = run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); result.DeviceTransition {
		t.Fatalf("succeeded tap kept its transition: %q", result.ErrorMessage)
	}
	// A tap whose element was never found sent nothing: it keeps its own
	// error under the crash, and is no transition.
	fake = &fakeAppium{logBatches: [][]logEntry{nil, crash}}
	if device, err = startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection); err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !strings.Contains(result.ErrorMessage, "the step's own error") || result.DeviceTransition {
		t.Fatalf("failed tap: %q, transition %v", result.ErrorMessage, result.DeviceTransition)
	}
	// A tap carried out that failed itself (no answer) keeps its missed
	// transition under the crash.
	fake = &fakeAppium{logBatches: [][]logEntry{nil, crash}, looks: 2, dropClicks: 1}
	if device, err = startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection); err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(400)}})
	if !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !strings.Contains(result.ErrorMessage, "the step's own error") || !result.DeviceTransition {
		t.Fatalf("dropped tap: %q, transition %v", result.ErrorMessage, result.DeviceTransition)
	}
}

// Without a capability naming the app, the apps steps activate or launch
// are watched, the latest first, at most maxWatchedApps; a system app never
// is. A crash of any of them counts, named with its package, and the
// relaunch starts the app that crashed.
func TestWatchedAppFollowsTheScript(t *testing.T) {
	const shop = "com.example.shop"
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: "com.google.android.apps.nexuslauncher"}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
	device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	// The relaunch waits for a crashed app to go; the fake keeps it in front.
	device.launchStateLimit = 50 * time.Millisecond
	if device.crash.app != "" || device.record.CrashWatchApp != "" || !strings.Contains(device.record.CrashWatchReason, "no capability names the app") {
		t.Fatalf("watch at open: %q, record %+v", device.crash.app, device.record)
	}
	activate := func(bundle string) *protocol.Result {
		return run(t, device, protocol.Action{Name: "Activate", Type: "appium_activate_app", Params: map[string]any{"bundle_id": bundle}})
	}
	if result := activate(contactsPackage); !result.Success || device.crash.app != contactsPackage || device.crash.appFrom != crashWatchFromStep ||
		device.record.CrashWatchApp != contactsPackage || device.record.CrashWatchFrom != crashWatchFromStep || device.record.CrashWatchReason != "" {
		t.Fatalf("after activating Contacts: %q, %+v", device.crash.app, device.record)
	}
	if result := activate(shop); !result.Success || device.crash.app != shop || device.record.CrashWatchApps != shop+","+contactsPackage {
		t.Fatalf("after activating the shop: %q, %+v", device.crash.app, device.record)
	}
	// The launcher brought forward is not watched.
	if result := activate("com.google.android.apps.nexuslauncher"); !result.Success || device.crash.app != shop || device.crash.watching("com.google.android.apps.nexuslauncher") {
		t.Fatalf("after the launcher: %q", device.crash.app)
	}
	// A crash of Contacts, behind the shop, counts and names Contacts but
	// leaves the step successful with a warning, and is not relaunched.
	// Then the shop's crash fails its step and relaunches the shop.
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"), nil, retarget(logFixture(t, "android_logcat_crash.json"), contactsPackage, shop))
	fake.mu.Unlock()
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if background, _ := result.ProtocolEvidence[DeviceBackgroundCrashEvidence].(map[string]any); !result.Success || background["app"] != contactsPackage ||
		!slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) || device.crash.crashes != 1 {
		t.Fatalf("Contacts' crash: %q, %v, %v", result.ErrorMessage, result.WarningCodes, result.ProtocolEvidence)
	}
	result = run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if result.ProtocolEvidence[DeviceRelaunchEvidence] != nil {
		t.Fatalf("relaunched a background app: %v", result.ProtocolEvidence[DeviceRelaunchEvidence])
	}
	if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+shop) {
		t.Fatalf("the shop's crash: %q", result.ErrorMessage)
	}
	if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); result.ProtocolEvidence[DeviceRelaunchEvidence] == nil ||
		result.ProtocolEvidence[DeviceRelaunchEvidence].(map[string]any)["app"] != shop {
		t.Fatalf("relaunch %v", result.ProtocolEvidence[DeviceRelaunchEvidence])
	}
	// At most maxWatchedApps: the oldest leaves.
	for _, app := range []string{"com.example.a", "com.example.b", "com.example.c"} {
		activate(app)
	}
	if got := device.crash.appList(); !slices.Equal(got, []string{"com.example.c", "com.example.b", "com.example.a", shop}) {
		t.Fatalf("watched %v", got)
	}
}

// With a capability naming app A, a crash of A after the script activated
// app B (in front) still counts, named A, as a background crash: the step
// succeeds with WarningBackgroundAppCrash, the crash count is 1, and A is
// not relaunched. The capability app is never dropped.
func TestCrashInAppAAfterActivatingB(t *testing.T) {
	const shop = "com.example.shop"
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}}); !result.Success || device.crash.app != shop {
		t.Fatalf("activate: %q, watching %v", result.ErrorMessage, device.crash.appList())
	}
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	background, _ := result.ProtocolEvidence[DeviceBackgroundCrashEvidence].(map[string]any)
	if !result.Success || result.ErrorMessage != "" || background["app"] != contactsPackage || background["relaunch"] != "skipped: not in front" ||
		!slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) || result.ProtocolEvidence[DeviceCrashEvidence] != nil {
		t.Fatalf("A's crash: %q, %v, %v", result.ErrorMessage, result.WarningCodes, result.ProtocolEvidence)
	}
	if device.crash.crashes != 1 || device.crash.relaunch {
		t.Fatalf("crashes %d, relaunch pending %v", device.crash.crashes, device.crash.relaunch)
	}
	if device := result.ClientMetrics; device == nil || device.Device == nil || device.Device.AppCrashes != 1 {
		t.Fatalf("crash count on the step: %+v", result.ClientMetrics)
	}
	fake.mu.Lock()
	fake.executed = nil
	fake.mu.Unlock()
	if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !result.Success || result.ProtocolEvidence[DeviceRelaunchEvidence] != nil {
		t.Fatalf("next step: %q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	fake.mu.Lock()
	activated := slices.ContainsFunc(fake.executed, func(command map[string]any) bool { return command["script"] == "mobile: activateApp" })
	fake.mu.Unlock()
	if activated {
		t.Fatal("activateApp sent for a background app")
	}
	for _, app := range []string{"com.example.a", "com.example.b", "com.example.c", "com.example.d"} {
		run(t, device, protocol.Action{Name: "Other", Type: "appium_activate_app", Params: map[string]any{"bundle_id": app}})
	}
	if !device.crash.watching(contactsPackage) || len(device.crash.apps) != maxWatchedApps {
		t.Fatalf("watched %v", device.crash.appList())
	}
}

// An app that crashes as the script first launches it is detected: the
// watch switches as soon as the start command succeeded, before the
// step's own read, though the step then fails waiting for the app.
func TestFirstLaunchCrashIsDetected(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1000, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 300), current: "com.google.android.apps.nexuslauncher"}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
	device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if device.crash.app != "" {
		t.Fatalf("watching %q before the launch", device.crash.app)
	}
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	launch := launchAction("cold")
	launch.Params["bundle_id"] = contactsPackage
	launch.Params["activity"] = contactsActivity
	launch.Params["timeout_ms"] = float64(300)
	result := run(t, device, launch)
	if !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+contactsPackage) || !strings.Contains(result.ErrorMessage, "the step's own error: timeout") ||
		device.crash.app != contactsPackage || device.crash.crashes != 1 {
		t.Fatalf("first launch: %q, watching %q", result.ErrorMessage, device.crash.app)
	}
	// Only the launched app is watched.
	if before := device.crash.appList(); !slices.Equal(before, []string{contactsPackage}) {
		t.Fatalf("watched %v", before)
	}
}

// retarget names another app in a log's lines.
func retarget(entries []logEntry, from, to string) []logEntry {
	out := slices.Clone(entries)
	for i := range out {
		out[i].Message = strings.ReplaceAll(out[i].Message, from, to)
	}
	return out
}

// threadtime builds a logcat entry in the threadtime format.
func threadtime(at time.Time, pid, tid int, level, tag, message string) logEntry {
	return logEntry{Timestamp: float64(at.UnixMilli()), Level: "ALL", Message: fmt.Sprintf("%s %5d %5d %s %-8s: %s", at.Format("01-02 15:04:05.000"), pid, tid, level, tag, message)}
}

// A native crash is named by the tombstone's full process name: libc's
// fatal-signal line cuts the name to its last 15 characters. The excerpt is
// synthetic, in the shape Android 16's crash_dump writes.
func TestNativeCrashDetectedFromTombstone(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	tombstone := func(app string) []logEntry {
		return []logEntry{
			threadtime(at, 12300, 12345, "F", "libc", "Fatal signal 11 (SIGSEGV), code 1 (SEGV_MAPERR), fault addr 0x0 in tid 12345 (RenderThread), pid 12300 ("+app[max(0, len(app)-15):]+")"),
			threadtime(at.Add(80*time.Millisecond), 12400, 12400, "F", "DEBUG", "*** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***"),
			threadtime(at.Add(80*time.Millisecond), 12400, 12400, "F", "DEBUG", "Build fingerprint: 'google/sdk_gphone64_arm64/emu64a:16/BP22.250221.010/13193326:userdebug/dev-keys'"),
			threadtime(at.Add(80*time.Millisecond), 12400, 12400, "F", "DEBUG", "ABI: 'arm64'"),
			threadtime(at.Add(81*time.Millisecond), 12400, 12400, "F", "DEBUG", "Cmdline: "+app),
			threadtime(at.Add(81*time.Millisecond), 12400, 12400, "F", "DEBUG", "pid: 12300, tid: 12345, name: RenderThread  >>> "+app+" <<<"),
			threadtime(at.Add(81*time.Millisecond), 12400, 12400, "F", "DEBUG", "uid: 10145"),
			threadtime(at.Add(81*time.Millisecond), 12400, 12400, "F", "DEBUG", "signal 11 (SIGSEGV), code 1 (SEGV_MAPERR), fault addr 0x0000000000000000"),
			threadtime(at.Add(81*time.Millisecond), 12400, 12400, "F", "DEBUG", "Cause: null pointer dereference"),
			threadtime(at.Add(82*time.Millisecond), 12400, 12400, "F", "DEBUG", "backtrace:"),
			threadtime(at.Add(82*time.Millisecond), 12400, 12400, "F", "DEBUG", "      #00 pc 000000000004f2a0  /data/app/~~x/"+app+"/lib/arm64/libnative.so (crash_now+16)"),
			threadtime(at.Add(82*time.Millisecond), 12400, 12400, "F", "DEBUG", "      #01 pc 0000000000052b10  /apex/com.android.art/lib64/libart.so (art_quick_generic_jni_trampoline+144)"),
		}
	}
	events := parseAndroidLog(tombstone(contactsPackage), contactsPackage)
	if len(events) != 1 {
		t.Fatalf("events %+v", events)
	}
	event := events[0]
	if event.process != contactsPackage || event.exception != "native signal 11 (SIGSEGV)" || len(event.frames) != 2 ||
		!strings.Contains(event.frames[0], "crash_now") || event.at != at {
		t.Fatalf("event %+v", event)
	}
	// Another app's tombstone, whose cut name happens to end like a
	// process of ours, is not ours.
	if events := parseAndroidLog(tombstone("com.example.contacts"), "android.contacts"); len(events) != 0 {
		t.Fatalf("another app's tombstone: %+v", events)
	}
	// Split across two reads: the second read finishes the block.
	parser := newAndroidLogParser([]string{contactsPackage})
	lines := tombstone(contactsPackage)
	if first := parser.parse(lines[:4]); len(first) != 0 {
		t.Fatalf("decided before the process was named: %+v", first)
	}
	if second := parser.parse(lines[4:]); len(second) != 1 || second[0].exception != "native signal 11 (SIGSEGV)" {
		t.Fatalf("second read: %+v", second)
	}
	// The signal is paired on the tombstone's pid line (Cmdline comes
	// first): another process's signal is left alone, and spent once its
	// own tombstone is decided.
	other := threadtime(at, 4444, 4444, "F", "libc", "Fatal signal 6 (SIGABRT), code -1 (SI_QUEUE) in tid 4444 (worker), pid 4444 (example.worker)")
	parser = newAndroidLogParser([]string{contactsPackage})
	events = nil
	for _, event := range parser.parse(append([]logEntry{other}, tombstone(contactsPackage)...)) {
		events = append(events, event.copy())
	}
	if len(events) != 1 || events[0].exception != "native signal 11 (SIGSEGV)" || strings.Contains(strings.Join(events[0].lines, "\n"), "SIGABRT") {
		t.Fatalf("paired with another pid's signal: %+v", events)
	}
	if _, kept := parser.signals["4444"]; !kept || len(parser.signals) != 1 {
		t.Fatalf("signals left %v", parser.signals)
	}
	// A stale signal of a reused pid, older than openBlockAge, is evicted:
	// the exception comes from the tombstone's own signal line.
	stale := threadtime(at.Add(-time.Minute), 12300, 12345, "F", "libc", "Fatal signal 6 (SIGABRT), code -1 (SI_QUEUE) in tid 12345 (main), pid 12300 (droid.contacts)")
	events = parseAndroidLog(append([]logEntry{stale}, tombstone(contactsPackage)[1:]...), contactsPackage)
	if len(events) != 1 || events[0].exception != "native signal 11 (SIGSEGV)" || !events[0].at.Equal(at.Add(80*time.Millisecond)) ||
		strings.Contains(strings.Join(events[0].lines, "\n"), "SIGABRT") {
		t.Fatalf("stale signal: %+v", events)
	}
	// Another app's tombstone spends its signal.
	parser = newAndroidLogParser([]string{contactsPackage})
	if got := parser.parse(tombstone("com.example.other")); len(got) != 0 || len(parser.signals) != 0 {
		t.Fatalf("another app's tombstone: %d events, signals %v", len(got), parser.signals)
	}
}

// A fatal-exception block that two reads split is carried to the next
// read (L4).
func TestFatalBlockSplitAcrossReads(t *testing.T) {
	crash := logFixture(t, "android_logcat_crash.json")
	start := slices.IndexFunc(crash, func(entry logEntry) bool { return strings.Contains(entry.Message, "FATAL EXCEPTION") })
	if start < 0 {
		t.Fatal("no FATAL EXCEPTION line in the fixture")
	}
	parser := newAndroidLogParser([]string{contactsPackage})
	if first := parser.parse(crash[:start+1]); len(first) != 0 {
		t.Fatalf("first read: %+v", first)
	}
	second := parser.parse(crash[start+1:])
	if len(second) != 1 || second[0].exception != crashedByAdb || len(second[0].frames) != 10 {
		t.Fatalf("second read: %+v", second)
	}
	// A further read of other lines finds nothing new.
	if third := parser.parse(crash); len(third) != 1 {
		// The fixture read again is a new crash (a new FATAL line).
		t.Fatalf("third read: %d", len(third))
	}
}

// The not-responding block ends at another app's "ANR in" line: its
// reason is not ours (L5).
func TestNotRespondingContinuationStopsAtAnotherApp(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	lines := []logEntry{
		threadtime(at, 600, 640, "E", "ActivityManager", "ANR in "+contactsPackage+" ("+contactsPackage+"/"+contactsActivity+")"),
		threadtime(at, 600, 640, "E", "ActivityManager", "PID: 29038"),
		threadtime(at.Add(time.Second), 600, 640, "E", "ActivityManager", "ANR in com.example.otherapp (com.example.otherapp/.Main)"),
		threadtime(at.Add(time.Second), 600, 640, "E", "ActivityManager", "Reason: executing service com.example.otherapp/.Sync"),
	}
	events := parseAndroidLog(lines, contactsPackage)
	if len(events) != 1 || events[0].reason != "" || len(events[0].lines) != 2 {
		t.Fatalf("events %+v", events)
	}
}

// iOS logs are not read (the syslog parser is unverified): no detection,
// and no log command after the steps.
func TestUnknownLogFormatDetectsNothing(t *testing.T) {
	fake := &fakeAppium{logTypes: []string{"syslog", "crashlog"}, logBatches: [][]logEntry{nil, logFixture(t, "android_logcat_crash.json")}}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:bundleId": contactsPackage}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if device.crash.logType != "" || !strings.Contains(device.record.CrashLogUnavailable, "iOS") {
		t.Fatalf("log type %q, record %+v", device.crash.logType, device.record)
	}
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("step: %q", result.ErrorMessage)
	}
	if fake.logReads != 0 {
		t.Fatalf("%d iOS log reads", fake.logReads)
	}
	if events := parseAndroidLog([]logEntry{{Message: "FATAL EXCEPTION: main"}, {Message: "Process: " + contactsPackage + ", PID: 1"}}, contactsPackage); len(events) != 0 {
		t.Fatalf("lines without the threadtime format: %+v", events)
	}
}

// crash_watch is claimed only while something can detect a crash. An iOS
// session (its log is never read) whose app is named still has the
// failed-step app-state check, so it is watched; an iOS session with no
// known app, and an Android session that found none, have neither
// detection, so their results claim no crash_watch (their zero is no
// measured zero) until a step brings an app forward.
func TestCrashWatchOnlyWhereACrashCanBeDetected(t *testing.T) {
	watched := func(result *protocol.Result) bool {
		return result.ClientMetrics != nil && result.ClientMetrics.Device != nil && result.ClientMetrics.Device.CrashWatch
	}
	tap := protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}
	missing := protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}}

	// iOS, app named: watched through the app-state check, which finds a
	// crash after a failed step.
	ios := &fakeAppium{appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, ios, map[string]any{"platformName": "iOS", "appium:bundleId": "com.example.searchauth"}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, tap); !result.Success || !watched(result) {
		t.Fatalf("iOS with its app: %q, %+v", result.ErrorMessage, result.ClientMetrics)
	}
	if result := run(t, device, missing); !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !watched(result) || result.ClientMetrics.Device.AppCrashes != 1 {
		t.Fatalf("iOS app-state crash: %q, %+v", result.ErrorMessage, result.ClientMetrics)
	}

	// iOS, no app known (an appium:app session): nothing is watched.
	device, err = startAppiumWith(t, &fakeAppium{appStates: []float64{appStateNotRunning}}, map[string]any{"platformName": "iOS", "appium:app": "/apps/searchauth.ipa"}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if device.crash.app != "" || device.record.CrashWatchReason == "" {
		t.Fatalf("watch at open: %q, record %+v", device.crash.app, device.record)
	}
	for _, action := range []protocol.Action{tap, missing} {
		if result := run(t, device, action); watched(result) || strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) {
			t.Fatalf("iOS without an app claimed the watch: %q, %+v", result.ErrorMessage, result.ClientMetrics)
		}
	}

	// Android, only the launcher in front: nothing is watched until a step
	// activates an app, whose result then claims the watch.
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: "com.google.android.apps.nexuslauncher"}}
	device, err = startAppiumWith(t, fake, map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if device.crash.app != "" || device.crash.logType == "" {
		t.Fatalf("watch at open: %q, log %q", device.crash.app, device.crash.logType)
	}
	if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !result.Success || watched(result) {
		t.Fatalf("Android without an app: %q, %+v", result.ErrorMessage, result.ClientMetrics)
	}
	result := run(t, device, protocol.Action{Name: "Activate", Type: "appium_activate_app", Params: map[string]any{"bundle_id": contactsPackage}})
	if !result.Success || !watched(result) || result.ClientMetrics.Device.AppCrashes != 0 {
		t.Fatalf("after activating Contacts: %q, %+v", result.ErrorMessage, result.ClientMetrics)
	}
}

// TestRealAppiumDetectsForcedCrash force-crashes Contacts on the lab's
// Android emulator during a step sequence (`am crash` through mobile:
// shell, which needs Appium started with
// --allow-insecure=uiautomator2:adb_shell): exactly one step fails as
// app_crash with an excerpt naming CrashedByAdbException, the session counts
// one crash, and the next step starts the app again.
func TestRealAppiumDetectsForcedCrash(t *testing.T) {
	serverURL := strings.TrimSpace(os.Getenv(realAppiumServerEnv))
	if serverURL == "" {
		t.Skipf("set %s to a real Appium server to run the real-Appium suite (see docs/qa/TEST_PROGRAM.md)", realAppiumServerEnv)
	}
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{
		"appium_server_url": serverURL,
		"appium_capabilities": map[string]any{
			"platformName":             "Android",
			"appium:automationName":    "UiAutomator2",
			"appium:deviceName":        "emulator-5554",
			"appium:appPackage":        contactsPackage,
			"appium:appActivity":       contactsActivity,
			"appium:noReset":           true,
			"appium:newCommandTimeout": 120,
		},
		"appium_element_timeout_ms": float64(20000),
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	t.Cleanup(func() { _ = device.Teardown(context.Background()) })
	if device.record.CrashLogSource != "logcat" || device.crash.app != contactsPackage {
		t.Fatalf("crash watch: log %q (%s), app %q", device.crash.logType, device.crash.unavailable, device.crash.app)
	}
	ready := protocol.Action{Name: "Ready", Type: "appium_wait", Target: realContactsReady, Params: map[string]any{"using": "id"}}
	steps := []protocol.Action{
		ready,
		{Name: "Crash", Type: "appium_execute", Params: map[string]any{"script": "mobile: shell", "args": map[string]any{"command": "am", "args": []any{"crash", contactsPackage}}}},
		{Name: "Pause", Type: "appium_execute", Params: map[string]any{"script": "mobile: shell", "args": map[string]any{"command": "sleep", "args": []any{"2"}}}},
		ready,
		ready,
	}
	var crashed []*protocol.Result
	var last *protocol.Result
	relaunched := -1
	for i, step := range steps {
		result, err := device.Execute(context.Background(), &step)
		if err != nil {
			t.Fatalf("%s: %v", step.Name, err)
		}
		last = result
		t.Logf("%d %-6s success=%v excluded=%s %s", i, step.Name, result.Success, result.ExcludedTime.Round(time.Millisecond), result.ErrorMessage)
		if strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) {
			crashed = append(crashed, result)
		}
		if result.ProtocolEvidence[DeviceRelaunchEvidence] != nil && relaunched < 0 {
			relaunched = i
			t.Logf("relaunch %v", result.ProtocolEvidence[DeviceRelaunchEvidence])
		}
	}
	if len(crashed) != 1 {
		t.Fatalf("%d app_crash steps", len(crashed))
	}
	excerpt, _ := crashed[0].ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
	t.Logf("excerpt %v", excerpt)
	if excerpt["exception"] != crashedByAdb || excerpt["source"] != crashSourceLog || excerpt["timestamp"] == nil {
		t.Fatalf("excerpt %v", excerpt)
	}
	if device.crash.crashes != 1 || device.crash.notResponding != 0 {
		t.Fatalf("counted %d crashes, %d not responding", device.crash.crashes, device.crash.notResponding)
	}
	if device := crashed[0].ClientMetrics.Device; device == nil || device.AppCrashes != 1 {
		t.Fatalf("device metrics %+v", crashed[0].ClientMetrics)
	}
	// A step after the crashed one started the app again, and the last
	// step found it.
	if relaunched < 0 {
		t.Fatal("no step relaunched the app")
	}
	if !last.Success {
		t.Fatalf("the app was not back after the relaunch: %q", last.ErrorMessage)
	}
}

// A read that ends just after the Process: line is followed by another
// before the event leaves the step, so the excerpt keeps the exception and
// the frames.
func TestCrashSplitAfterProcessLineKeepsFrames(t *testing.T) {
	crash := logFixture(t, "android_logcat_crash.json")
	process := slices.IndexFunc(crash, func(entry logEntry) bool { return strings.Contains(entry.Message, "Process: "+contactsPackage) })
	fake := &fakeAppium{logBatches: [][]logEntry{nil, crash[:process+1], crash[process+1:]}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"})
	excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
	if excerpt["exception"] != crashedByAdb || len(excerpt["frames"].([]any)) != 10 || fake.logReads != 3 {
		t.Fatalf("excerpt %v after %d reads", excerpt, fake.logReads)
	}
	if !strings.Contains(result.ErrorMessage, crashedByAdb) {
		t.Fatalf("message %q", result.ErrorMessage)
	}
}

// Without a device log, the app counted down stays down until it is started
// again or a step that needs it succeeds; only then can a failed step find a
// new crash.
func TestFallbackAppDownClearsOnlyWhenTheAppIsBack(t *testing.T) {
	fake := &fakeAppium{logBlocked: true, appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), map[string]any{"appium_timing_hub_correction": false, "appium_evidence_relaunch_after_crash": false})
	if err != nil {
		t.Fatal(err)
	}
	missing := protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}}
	if result := run(t, device, missing); !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) {
		t.Fatalf("first: %q", result.ErrorMessage)
	}
	// A screenshot needs no app: the app stays down.
	run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if result := run(t, device, missing); strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 1 {
		t.Fatalf("after a screenshot: %q, %d crashes", result.ErrorMessage, device.crash.crashes)
	}
	// A tap that succeeded: the app is back, so the next failure is judged.
	if result := run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("tap: %q", result.ErrorMessage)
	}
	if result := run(t, device, missing); !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 2 {
		t.Fatalf("after the app was back: %q, %d crashes", result.ErrorMessage, device.crash.crashes)
	}
}

// An unavailable log is probed again (every reprobeSteps steps here); once
// readable, the record says it recovered and crashes are read again.
func TestUnavailableLogIsProbedAgain(t *testing.T) {
	fake := &fakeAppium{logBlocked: true}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	device.crash.reprobeSteps = 2
	fake.mu.Lock()
	fake.logBlocked = false
	fake.logBatches = [][]logEntry{logFixture(t, "android_logcat_other_app_crash.json")}
	fake.mu.Unlock()
	if result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"}); !result.Success || device.crash.logType != "" {
		t.Fatalf("probed too soon: %q, %q", result.ErrorMessage, device.crash.logType)
	}
	// The recovering step crashes the app itself: the re-probe runs before
	// its command, so the backlog it discards (another app's crash) ends
	// before the step's own lines, which fail it.
	fake.mu.Lock()
	fake.logOnScreenshot = logFixture(t, "android_logcat_crash.json")
	fake.mu.Unlock()
	result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if device.crash.logType != "logcat" || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+contactsPackage) {
		t.Fatalf("recovering step: %q, %q", result.ErrorMessage, device.crash.logType)
	}
	if device.record.CrashLogSource != "logcat" || device.record.CrashLogUnavailable != "" || !strings.Contains(device.record.CrashLogRecovered, "readable again") {
		t.Fatalf("record %+v", device.record)
	}
	if device.crash.crashes != 1 {
		t.Fatalf("crashes %d (the other app's backlog crash must not count)", device.crash.crashes)
	}
}

// After a crash the relaunch waits for the dying process to go before it
// activates the app, and says how long; an app that never goes is named
// by its state, and activated anyway.
func TestRelaunchWaitsForTheCrashedApp(t *testing.T) {
	for _, tc := range []struct {
		states []float64
		gone   bool
	}{
		{[]float64{appStateForeground, appStateBackground, appStateNotRunning}, true},
		{[]float64{appStateForeground}, false},
	} {
		fake := &fakeAppium{logBatches: [][]logEntry{nil, logFixture(t, "android_logcat_crash.json")}}
		device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
		if err != nil {
			t.Fatal(err)
		}
		device.launchStateLimit = 600 * time.Millisecond
		run(t, device, protocol.Action{Name: "Open search", Type: "appium_tap", Target: "Search"})
		fake.mu.Lock()
		fake.appStates = tc.states
		fake.mu.Unlock()
		result := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
		relaunch, _ := result.ProtocolEvidence[DeviceRelaunchEvidence].(map[string]any)
		wait, _ := relaunch["wait_ms"].(float64)
		fake.mu.Lock()
		reads := fake.appStateRead
		activated := slices.ContainsFunc(fake.executed, func(command map[string]any) bool { return command["script"] == "mobile: activateApp" })
		fake.mu.Unlock()
		switch {
		case !activated || relaunch["relaunch_ms"].(float64) < wait:
			t.Fatalf("relaunch %v, activated %v", relaunch, activated)
		case tc.gone && (reads != 3 || relaunch["app_state_before"] != nil || wait < 150):
			t.Fatalf("gone: %d reads, relaunch %v", reads, relaunch)
		case !tc.gone && (relaunch["app_state_before"] != appStateForeground || wait < 500):
			t.Fatalf("never gone: relaunch %v", relaunch)
		}
	}
}

// With no capability app, a renewed session derives the app in front again
// and watches it, after the script's most recent app (which the renewed
// session's steps most likely still use); the older one it replaced is
// dropped.
func TestRenewalWatchesTheScriptAppFirst(t *testing.T) {
	const first, shop, later = "com.example.first", "com.example.shop", "com.example.later"
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: first}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/shop.apk"}
	device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if device.crash.app != first || device.crash.appFrom != crashWatchFromInFront {
		t.Fatalf("at open: %q from %q", device.crash.app, device.crash.appFrom)
	}
	if result := run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}}); !result.Success {
		t.Fatalf("activate: %q", result.ErrorMessage)
	}
	if got := device.crash.appList(); !slices.Equal(got, []string{shop, first}) {
		t.Fatalf("before renewal %v", got)
	}
	fake.mu.Lock()
	fake.launch.current = later
	fake.mu.Unlock()
	device.busy.Lock()
	device.lost = true
	device.busy.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := device.crash.appList(); !slices.Equal(got, []string{shop, later}) || device.crash.appFrom != crashWatchFromStep {
		t.Fatalf("after renewal %v (app %q from %q)", got, device.crash.app, device.crash.appFrom)
	}
	if device.record.CrashWatchApp != shop || device.record.CrashWatchApps != shop+","+later {
		t.Fatalf("record %+v", device.record)
	}
	// With no script app, the app in front is watched first.
	fake.mu.Lock()
	fake.launch.current = first
	fake.mu.Unlock()
	device.crash.apps = nil
	device.busy.Lock()
	device.lost = true
	device.busy.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := device.crash.appList(); !slices.Equal(got, []string{first}) || device.crash.appFrom != crashWatchFromInFront {
		t.Fatalf("without a script app %v", got)
	}
}

// "In front" is the app the script last activated or launched, except
// after a failed step: the script activated the shop, came back to Contacts
// with a back tap, and Contacts crashed during a tap that then failed. The
// crash is the tap's outcome, Contacts is the app in front again, and the
// next step relaunches it.
func TestCrashAfterABackTapFailsTheStep(t *testing.T) {
	const shop = "com.example.shop"
	// The confirming read finds the shop in the background; then Contacts
	// is gone (the relaunch's wait).
	fake := &fakeAppium{appStates: []float64{appStateBackground, appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}}); !result.Success || device.crash.app != shop {
		t.Fatalf("activate: %q", result.ErrorMessage)
	}
	if result := run(t, device, protocol.Action{Name: "Back", Type: "appium_tap", Target: "Search", Params: map[string]any{"settle": "none"}}); !result.Success {
		t.Fatalf("back tap: %q", result.ErrorMessage)
	}
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	result := run(t, device, protocol.Action{Name: "Checkout", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+contactsPackage) || !strings.Contains(result.ErrorMessage, "the step's own error") ||
		result.ProtocolEvidence[DeviceBackgroundCrashEvidence] != nil || slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) {
		t.Fatalf("failed tap: %q, %v", result.ErrorMessage, result.WarningCodes)
	}
	if device.crash.app != contactsPackage || device.record.CrashWatchApp != contactsPackage || device.crash.crashes != 1 {
		t.Fatalf("in front %q, record %q, crashes %d", device.crash.app, device.record.CrashWatchApp, device.crash.crashes)
	}
	if excerpt := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any); excerpt["taken_as_in_front"] != true || excerpt["instead_of"] != shop ||
		!strings.Contains(result.ErrorMessage, "taken as the app on screen") {
		t.Fatalf("excerpt %v, message %q", excerpt, result.ErrorMessage)
	}
	next := run(t, device, protocol.Action{Name: "Shot", Type: "appium_screenshot"})
	if relaunch, _ := next.ProtocolEvidence[DeviceRelaunchEvidence].(map[string]any); !next.Success || relaunch["app"] != contactsPackage {
		t.Fatalf("next: %q, relaunch %v", next.ErrorMessage, next.ProtocolEvidence[DeviceRelaunchEvidence])
	}
}

// An event is judged as of when it was detected. A background crash found
// between iterations stays a background crash when the next step is a cold
// launch of that app: the launch succeeds, keeps its measure and carries
// the warning. An in-front crash found between iterations still fails the
// next step, an activation of another app, as detected before it began.
func TestCrashBetweenIterationsKeepsItsStamp(t *testing.T) {
	const shop = "com.example.shop"
	fake := &fakeAppium{readyAfter: 1, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 300)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}}); !result.Success || device.crash.app != shop {
		t.Fatalf("activate: %q", result.ErrorMessage)
	}
	fake.mu.Lock()
	fake.launch.state = appStateNotRunning
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("cold"))
	if !result.Success || result.DeviceLaunch != "cold" || launchEvidence(t, result)["launch_ms"] == nil ||
		!slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) || result.ProtocolEvidence[DeviceCrashEvidence] != nil {
		t.Fatalf("launch: %q, %v, %v", result.ErrorMessage, result.WarningCodes, result.ProtocolEvidence)
	}
	if background := result.ProtocolEvidence[DeviceBackgroundCrashEvidence].(map[string]any); background["app"] != contactsPackage || background["detected_before_step"] != true {
		t.Fatalf("background %v", background)
	}
	if device.crash.app != contactsPackage || device.crash.crashes != 1 {
		t.Fatalf("in front %q, crashes %d", device.crash.app, device.crash.crashes)
	}

	// Contacts, now in front, crashes between iterations; the next step
	// activates the shop.
	fake.mu.Lock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	fake.logBatches = append(fake.logBatches, logFixture(t, "android_logcat_crash.json"))
	fake.mu.Unlock()
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+contactsPackage) || !strings.Contains(result.ErrorMessage, "detected before the step began") {
		t.Fatalf("activation: %q", result.ErrorMessage)
	}
	if device.crash.crashes != 2 {
		t.Fatalf("crashes %d", device.crash.crashes)
	}
}

// On the step whose re-probe made the log readable again, a failed step
// still gets the app-state check: a crash while the log was unreadable went
// with the discarded backlog.
// An app that the script closed or opened with a mobile command of its own is as
// closed or open as by the steps for it: on iOS, where only the app's state shows
// a crash, one the script closed is none.
func TestExecutedAppControlIsTheScripts(t *testing.T) {
	const app = "com.google.android.contacts"
	missing := protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}}
	execute := func(script string, args map[string]any) protocol.Action {
		return protocol.Action{Name: script, Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
	}
	for _, key := range []string{"bundleId", "appId"} {
		fake := &fakeAppium{logBlocked: true, appStates: []float64{appStateNotRunning}}
		device, err := startAppiumWith(t, fake, contactsCapabilities(false), map[string]any{"appium_timing_hub_correction": false, "appium_evidence_relaunch_after_crash": false})
		if err != nil {
			t.Fatal(err)
		}
		if device.crash.app != app {
			t.Fatalf("watching %q", device.crash.app)
		}
		run(t, device, execute("mobile: terminateApp", map[string]any{key: app}))
		if result := run(t, device, missing); strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 0 {
			t.Fatalf("the script closed it: %q", result.ErrorMessage)
		}
		run(t, device, execute("mobile: launchApp", map[string]any{key: app}))
		if result := run(t, device, missing); !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || device.crash.crashes != 1 {
			t.Fatalf("gone since the script opened it: %q", result.ErrorMessage)
		}
	}
	for name, c := range map[string]struct {
		action protocol.Action
		app    string
		closes bool
	}{
		"another command": {execute("mobile: swipe", map[string]any{"direction": "up"}), "", false},
		"no app named":    {execute("mobile: terminateApp", nil), "", false},
		"an activity":     {execute("mobile: startActivity", map[string]any{"component": "com.example.shop/.Main"}), "com.example.shop", false},
		"a script":        {execute("return 1", map[string]any{"bundleId": app}), "", false},
	} {
		if got, closes := executedAppControl(&c.action); got != c.app || closes != c.closes {
			t.Errorf("%s: %q %v", name, got, closes)
		}
	}
}

func TestRecoveredLogStepChecksTheAppState(t *testing.T) {
	fake := &fakeAppium{logBlocked: true, appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), map[string]any{"appium_timing_hub_correction": false, "appium_evidence_relaunch_after_crash": false})
	if err != nil {
		t.Fatal(err)
	}
	device.crash.reprobeSteps = 1
	fake.mu.Lock()
	fake.logBlocked = false
	fake.logBatches = [][]logEntry{logFixture(t, "android_logcat_crash.json")}
	fake.mu.Unlock()
	result := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if device.crash.logType != "logcat" || result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || fake.appStateRead != 2 {
		t.Fatalf("recovering step: %q, log %q, %d app-state reads", result.ErrorMessage, device.crash.logType, fake.appStateRead)
	}
	if excerpt := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any); excerpt["source"] != crashSourceAppState || !strings.Contains(fmt.Sprint(excerpt), "readable again") {
		t.Fatalf("excerpt %v", excerpt)
	}
	// The next failed step has a readable log: its own error stands.
	next := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if strings.HasPrefix(next.ErrorMessage, protocol.AppCrashPrefix) || fake.appStateRead != 2 {
		t.Fatalf("next: %q, %d app-state reads", next.ErrorMessage, fake.appStateRead)
	}
}

// promotionFixture: Contacts (the capability app) then the shop are
// watched, the shop in front, and the next log read holds the given
// entries.
func promotionFixture(t *testing.T, states []float64) (*fakeAppium, *Appium) {
	t.Helper()
	fake := &fakeAppium{appStates: states}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	device.launchStateLimit = 50 * time.Millisecond
	if result := run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example.shop"}}); !result.Success {
		t.Fatalf("activate: %q", result.ErrorMessage)
	}
	return fake, device
}

func nextLogRead(fake *fakeAppium, entries ...[]logEntry) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.logBatches = make([][]logEntry, fake.logReads)
	var batch []logEntry
	for _, e := range entries {
		batch = append(batch, e...)
	}
	fake.logBatches = append(fake.logBatches, batch)
}

// The guards on promoting a background crash of a failed step.
func TestBackgroundCrashPromotionGuards(t *testing.T) {
	const shop = "com.example.shop"
	missing := protocol.Action{Name: "Checkout", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}}

	// (a) The app in front crashed too: its crash is the outcome and the
	// relaunch target; Contacts' stays a background warning.
	fake, device := promotionFixture(t, []float64{appStateBackground})
	nextLogRead(fake, logFixture(t, "android_logcat_crash.json"), retarget(logFixture(t, "android_logcat_crash.json"), contactsPackage, shop))
	result := run(t, device, missing)
	if !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+shop) || !slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) ||
		device.crash.app != shop || device.crash.relaunchApp != shop || !device.crash.relaunch {
		t.Fatalf("(a): %q, %v, in front %q, relaunch %q", result.ErrorMessage, result.WarningCodes, device.crash.app, device.crash.relaunchApp)
	}

	// (b) The step itself brought the shop forward (an activation that
	// then failed its ready wait): Contacts' crash is no crash of the step.
	fake, device = promotionFixture(t, []float64{appStateBackground})
	nextLogRead(fake, logFixture(t, "android_logcat_crash.json"))
	result = run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop, "ready": "Checkout", "timeout_ms": float64(200)}})
	if strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || result.Success || !slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) || device.crash.app != shop {
		t.Fatalf("(b): %q, %v, in front %q", result.ErrorMessage, result.WarningCodes, device.crash.app)
	}

	// (c) The shop is in the foreground: the step's failure is its own, and
	// Contacts' crash a background warning; the step stays retryable.
	fake, device = promotionFixture(t, []float64{appStateForeground})
	nextLogRead(fake, logFixture(t, "android_logcat_crash.json"))
	result = run(t, device, missing)
	if strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || result.NotRetryable || !slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) ||
		device.crash.app != shop || device.crash.relaunch {
		t.Fatalf("(c): %q, %v, in front %q", result.ErrorMessage, result.WarningCodes, device.crash.app)
	}
	if fake.appStateRead != 1 {
		t.Fatalf("(c): %d app-state reads, want 1", fake.appStateRead)
	}

	// (b') An execute step may have brought an app forward (mobile:
	// startActivity): it never promotes, even when it fails.
	fake, device = promotionFixture(t, []float64{appStateBackground})
	nextLogRead(fake, logFixture(t, "android_logcat_crash.json"))
	result = run(t, device, protocol.Action{Name: "Start", Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe", "ready": "Checkout", "timeout_ms": float64(200)}})
	if result.Success || strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix) || !slices.Contains(result.WarningCodes, WarningBackgroundAppCrash) || device.crash.app != shop || fake.appStateRead != 0 {
		t.Fatalf("(b'): %q, %v, in front %q, %d app-state reads", result.ErrorMessage, result.WarningCodes, device.crash.app, fake.appStateRead)
	}

	// Two background apps crashed at the same moment: one is promoted, the
	// smaller package name; the other stays a background warning.
	const other = "com.example.other"
	fake, device = promotionFixture(t, []float64{appStateBackground, appStateNotRunning})
	run(t, device, protocol.Action{Name: "Other", Type: "appium_activate_app", Params: map[string]any{"bundle_id": other}})
	run(t, device, protocol.Action{Name: "Shop", Type: "appium_activate_app", Params: map[string]any{"bundle_id": shop}})
	nextLogRead(fake, logFixture(t, "android_logcat_crash.json"), retarget(logFixture(t, "android_logcat_crash.json"), contactsPackage, other))
	result = run(t, device, missing)
	background, _ := result.ProtocolEvidence[DeviceBackgroundCrashEvidence].(map[string]any)
	if !strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix+" "+other) || background["app"] != contactsPackage || device.crash.app != other || device.crash.relaunchApp != other {
		t.Fatalf("two: %q, background %v, in front %q", result.ErrorMessage, background, device.crash.app)
	}
}

// The excerpt's 8 KiB bound counts the keys added to it (a background
// crash's relaunch note).
func TestCrashExcerptBoundIncludesExtras(t *testing.T) {
	event := crashEvent{kind: crashKindCrash, app: contactsPackage, exception: "java.lang.IllegalStateException", source: crashSourceLog}
	for i := range 200 {
		event.lines = append(event.lines, fmt.Sprintf("line %03d %s", i, strings.Repeat("x", 100)))
		event.frames = append(event.frames, fmt.Sprintf("at frame%03d", i))
	}
	excerpt := crashExcerpt([]crashEvent{event}, map[string]any{"relaunch": "skipped: not in front", "padding": strings.Repeat("p", 2000)})
	encoded, err := json.Marshal(excerpt)
	if err != nil || len(encoded) > maxCrashExcerptBytes || excerpt["relaunch"] != "skipped: not in front" {
		t.Fatalf("%d bytes, %v", len(encoded), err)
	}
}
