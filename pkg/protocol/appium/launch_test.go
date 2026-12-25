package appium

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeLaunch is one app's lifecycle as mobile: queryAppState,
// terminateApp, backgroundApp, activateApp and startActivity see it.
type fakeLaunch struct {
	// state is the app's state (appState* numbers).
	state int
	// unknownReads is how many state reads answer 0, as iOS does for an
	// unknown state (negative: all of them).
	unknownReads int
	// keepAlive restarts the app in the background after it is closed, as
	// an app the OS keeps alive (an alarm clock) does.
	keepAlive bool
	// stuck leaves the app where it is when it is closed or sent to the
	// background.
	stuck bool
	// output is what startActivity answers (am start -W's text).
	output string
	// scripts lists the lifecycle commands answered, in order.
	scripts []string
	// intents lists the intents startActivity was asked to start.
	intents []string
	// uninstalled leaves the app not installed (state 0) once it is closed.
	uninstalled bool
	// current is what mobile: getCurrentPackage answers.
	current string
	// startDelay slows startActivity's answer (am start -W's wait).
	startDelay time.Duration
}

var fakeLaunchScripts = []string{"mobile: queryAppState", "mobile: terminateApp", "mobile: backgroundApp", "mobile: activateApp", "mobile: startActivity", "mobile: getCurrentPackage"}

func (l *fakeLaunch) handles(body map[string]any) bool {
	script, _ := body["script"].(string)
	return slices.Contains(fakeLaunchScripts, script)
}

func (l *fakeLaunch) answer(body map[string]any) (int, any) {
	script, _ := body["script"].(string)
	l.scripts = append(l.scripts, script)
	var args map[string]any
	if list, _ := body["args"].([]any); len(list) > 0 {
		args, _ = list[0].(map[string]any)
	}
	switch script {
	case "mobile: queryAppState":
		if l.unknownReads != 0 {
			l.unknownReads--
			return http.StatusOK, 0
		}
		return http.StatusOK, l.state
	case "mobile: getCurrentPackage":
		return http.StatusOK, l.current
	case "mobile: terminateApp":
		if l.stuck {
			return http.StatusOK, false
		}
		l.state = appStateNotRunning
		if l.keepAlive {
			l.state = appStateBackground
		}
		if l.uninstalled {
			l.state = appStateNotInstalled
		}
		return http.StatusOK, true
	case "mobile: backgroundApp":
		if l.state == appStateForeground && !l.stuck {
			l.state = appStateBackground
		}
		return http.StatusOK, nil
	case "mobile: activateApp":
		l.state = appStateForeground
		return http.StatusOK, nil
	}
	intent, _ := args["intent"].(string)
	l.intents = append(l.intents, intent)
	time.Sleep(l.startDelay)
	l.state = appStateForeground
	return http.StatusOK, l.output
}

const (
	contactsPackage  = "com.google.android.contacts"
	contactsActivity = "com.android.contacts.activities.PeopleActivity"
)

// amStart is am start -W's answer for a launch the OS reports.
func amStart(state string, total int) string {
	return fmt.Sprintf("Starting: Intent { act=android.intent.action.MAIN cmp=%s/%s }\nStatus: ok\nLaunchState: %s\nActivity: %s/%s\nTotalTime: %d\nWaitTime: %d\nComplete", contactsPackage, contactsActivity, state, contactsPackage, contactsActivity, total, total+2)
}

// amBroughtToFront is its answer for a hot launch: the task came back to
// the front and no activity started.
const amBroughtToFront = "Starting: Intent { act=android.intent.action.MAIN }\nWarning: Activity not started, its current task has been brought to the front\nStatus: ok\nLaunchState: UNKNOWN (0)\nActivity: x/y\nWaitTime: 40\nComplete"

func contactsCapabilities(activity bool) map[string]any {
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:appPackage": contactsPackage}
	if activity {
		capabilities["appium:appActivity"] = contactsActivity
	}
	return capabilities
}

// noHubCorrection leaves the hub round trip in: a ready element found at
// once can come back quicker than the measured round trip.
var noHubCorrection = map[string]any{"appium_timing_hub_correction": false}

func launchAction(mode string) protocol.Action {
	return protocol.Action{Name: "Launch", Type: launchStep, Target: "Results", Params: map[string]any{"mode": mode}}
}

func launchEvidence(t *testing.T, result *protocol.Result) map[string]any {
	t.Helper()
	evidence, _ := result.ProtocolEvidence[DeviceLaunchEvidence].(map[string]any)
	if evidence == nil {
		t.Fatalf("no %s evidence on %+v", DeviceLaunchEvidence, result.ProtocolEvidence)
	}
	return evidence
}

// lifecycle is the app lifecycle commands the fake answered, in order.
func lifecycle(fake *fakeAppium) []string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return slices.Clone(fake.launch.scripts)
}

func launchMeasure(t *testing.T, result *protocol.Result) (string, float64) {
	t.Helper()
	if result.ClientMetrics == nil || result.ClientMetrics.Device == nil || len(result.ClientMetrics.Device.Measures) != 1 {
		t.Fatalf("no launch measure on %+v", result.ClientMetrics)
	}
	for name, value := range result.ClientMetrics.Device.Measures[0].Values {
		return name, value
	}
	t.Fatal("an empty launch measure")
	return "", 0
}

// A cold launch closes the running app, confirms it stopped, then starts
// its activity and waits for the ready element.
func TestLaunchAppColdTerminatesThenStarts(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1, launch: &fakeLaunch{state: appStateForeground, output: amStart("COLD", 480)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("cold"))
	if !result.Success {
		t.Fatalf("launch failed: %s", result.ErrorMessage)
	}
	want := []string{"mobile: queryAppState", "mobile: terminateApp", "mobile: queryAppState", "mobile: startActivity"}
	if got := lifecycle(fake); !slices.Equal(got, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
	if fake.launch.intents[0] != contactsPackage+"/"+contactsActivity {
		t.Fatalf("intent %q", fake.launch.intents[0])
	}
	if fake.readyLooks != 2 {
		t.Fatalf("%d looks for the ready element, want 2", fake.readyLooks)
	}
	evidence := launchEvidence(t, result)
	if evidence["terminated"] != true || evidence["app_state_before"] != appStateNotRunning || evidence["start_command"] != "startActivity" {
		t.Fatalf("evidence %v", evidence)
	}

	// An app already closed is not closed again.
	fake.launch.scripts, fake.launch.state = nil, appStateNotRunning
	if result := run(t, device, launchAction("cold")); !result.Success || launchEvidence(t, result)["terminated"] != false {
		t.Fatalf("a launch of a closed app = %+v", result)
	}
	if got := lifecycle(fake); !slices.Equal(got, []string{"mobile: queryAppState", "mobile: startActivity"}) {
		t.Fatalf("commands %v", got)
	}

	// An app that is not installed is no launch.
	fake.launch.scripts, fake.launch.state = nil, appStateNotInstalled
	if result := run(t, device, launchAction("cold")); result.Success || !strings.Contains(result.ErrorMessage, "is not installed") {
		t.Fatalf("a launch of a missing app = %+v", result)
	}
}

// A warm launch sends the app in front to the background, confirms it left
// the front, then activates it (no activity known) and waits for the ready
// element.
func TestLaunchAppWarmBackgroundsThenActivates(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("warm"))
	if !result.Success {
		t.Fatalf("launch failed: %s", result.ErrorMessage)
	}
	want := []string{"mobile: queryAppState", "mobile: backgroundApp", "mobile: queryAppState", "mobile: activateApp"}
	if got := lifecycle(fake); !slices.Equal(got, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
	evidence := launchEvidence(t, result)
	if evidence["backgrounded"] != true || evidence["app_state_before"] != appStateBackground || evidence["start_command"] != "activateApp" || evidence["counted_as"] != LaunchWarm || evidence["counted_from"] != "app_state" {
		t.Fatalf("evidence %v", evidence)
	}
	if result.DeviceLaunch != LaunchWarm || result.DeviceTransition {
		t.Fatalf("launch %q, transition %v", result.DeviceLaunch, result.DeviceTransition)
	}

	// With an activity the warm launch starts it, for the OS's figure.
	fake.launch.scripts, fake.launch.state, fake.launch.output = nil, appStateForeground, amStart("WARM", 229)
	action := launchAction("warm")
	action.Params["activity"] = ".People"
	if result := run(t, device, action); !result.Success {
		t.Fatalf("launch failed: %s", result.ErrorMessage)
	}
	if got := lifecycle(fake); !slices.Equal(got, []string{"mobile: queryAppState", "mobile: backgroundApp", "mobile: queryAppState", "mobile: startActivity"}) {
		t.Fatalf("commands %v", got)
	}
	if fake.launch.intents[0] != contactsPackage+"/.People" {
		t.Fatalf("intent %q", fake.launch.intents[0])
	}
}

// The step's Duration is launch_ms: from the start command to the first
// look that found the ready element, less the hub round trip; the
// preparation (closing the app) is overhead, and the launch time is the
// device's launch_cold_ms measure.
func TestLaunchAppDurationIsLaunchMs(t *testing.T) {
	fake := &fakeAppium{readyAfter: 3, statusDelay: 20 * time.Millisecond, launch: &fakeLaunch{state: appStateForeground, output: amStart("COLD", 300)}}
	device, err := startAppium(t, fake, contactsCapabilities(true))
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, launchAction("cold"))
	if !result.Success {
		t.Fatalf("launch failed: %s", result.ErrorMessage)
	}
	launch, step := launchEvidence(t, result), stepEvidence(t, result)
	if diff := ms(launch["launch_ms"]) - result.Duration; launch["launch_ms"] != step["ui_ms"] || diff < -time.Microsecond || diff > time.Microsecond {
		t.Fatalf("launch_ms %v, ui_ms %v, duration %s", launch["launch_ms"], step["ui_ms"], result.Duration)
	}
	if step["settle"] != SettleReady || ms(step["hub_rtt_ms"]) < 20*time.Millisecond {
		t.Fatalf("step evidence %v", step)
	}
	// Three misses, each followed by a 50 ms pause, come before the hit.
	if result.Duration < 3*settlePollPause-ms(step["hub_rtt_ms"]) || result.Duration >= wall {
		t.Fatalf("duration %s for a step of %s", result.Duration, wall)
	}
	if got := result.Duration + result.ExcludedTime; got < wall-5*time.Millisecond || got > wall+5*time.Millisecond {
		t.Fatalf("duration %s + excluded %s = %s, want the step's %s", result.Duration, result.ExcludedTime, got, wall)
	}
	name, value := launchMeasure(t, result)
	if name != protocol.DeviceMetricLaunchColdMs || value != launch["launch_ms"] {
		t.Fatalf("measure %s = %v, want launch_cold_ms = %v", name, value, launch["launch_ms"])
	}
	if result.ClientMetrics.Device.Measures[0].Sources[name] != launchStep || result.ClientMetrics.Device.SampleCount != 0 {
		t.Fatalf("device metrics %+v", result.ClientMetrics.Device)
	}
	// The measure is stamped when the ready element was found: after the
	// preparation and the launch, within the step.
	at := result.ClientMetrics.Device.Measures[0].At
	if at.Before(result.StartTime.Add(result.Duration)) || at.After(result.StartTime.Add(wall)) {
		t.Fatalf("measure at %s, step from %s for %s (launch %s)", at, result.StartTime, wall, result.Duration)
	}
	if result.DeviceLaunch != LaunchCold || result.DeviceTransition {
		t.Fatalf("launch %q, transition %v", result.DeviceLaunch, result.DeviceTransition)
	}
	if len(result.WarningCodes) != 0 {
		t.Fatalf("warnings %v", result.WarningCodes)
	}
}

// The OS's launch time is evidence beside launch_ms when the OS reports
// one (am start -W's TotalTime); a hot launch, an activated app and iOS
// report none, and it is then absent, never 0.
func TestLaunchAppRecordsOSLaunchTimeWhenReported(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 474)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	evidence := launchEvidence(t, run(t, device, launchAction("cold")))
	if evidence["os_launch_ms"] != float64(474) || evidence["os_wait_ms"] != float64(476) || evidence["os_state"] != osLaunchCold || evidence["counted_from"] != "os" {
		t.Fatalf("evidence %v", evidence)
	}

	fake.launch.state, fake.launch.output = appStateBackground, amBroughtToFront
	result := run(t, device, launchAction("warm"))
	evidence = launchEvidence(t, result)
	if _, ok := evidence["os_launch_ms"]; ok || evidence["os_state"] != osLaunchHot || evidence["os_wait_ms"] != float64(40) || len(result.WarningCodes) != 0 {
		t.Fatalf("a hot launch: evidence %v, warnings %v", evidence, result.WarningCodes)
	}

	ios := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	iosDevice, err := startAppiumWith(t, ios, map[string]any{"platformName": "iOS", "appium:bundleId": "com.example.searchauth"}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result = run(t, iosDevice, launchAction("cold"))
	evidence = launchEvidence(t, result)
	if !result.Success || evidence["start_command"] != "activateApp" || evidence["app"] != "com.example.searchauth" {
		t.Fatalf("an iOS launch = %+v, evidence %v", result, evidence)
	}
	for _, key := range []string{"os_launch_ms", "os_state", "os_wait_ms"} {
		if _, ok := evidence[key]; ok {
			t.Fatalf("iOS evidence has %s: %v", key, evidence)
		}
	}
	action := launchAction("cold")
	action.Params["activity"] = ".Main"
	if result := run(t, iosDevice, action); result.Success || !strings.Contains(result.ErrorMessage, "Android only") {
		t.Fatalf("an iOS launch with an activity = %+v", result)
	}
}

// When the OS says the launch was of the other mode, the step succeeds with
// a warning and is counted under the OS's mode: an app the OS kept alive
// launches warm on a cold request, and an app killed in the background
// launches cold on a warm one.
func TestLaunchAppModeMismatchWarns(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, keepAlive: true, output: amStart("WARM", 210)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	// The app comes back in the background: the wait for it to stop runs
	// out (shortened here), and it is launched anyway.
	device.launchStateLimit = 150 * time.Millisecond
	result := run(t, device, launchAction("cold"))
	if !result.Success || !slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) || result.DeviceLaunch != LaunchWarm {
		t.Fatalf("a cold request launched warm = %+v", result)
	}
	if name, _ := launchMeasure(t, result); name != protocol.DeviceMetricLaunchWarmMs {
		t.Fatalf("counted under %s", name)
	}
	if evidence := launchEvidence(t, result); evidence["mode"] != LaunchCold || evidence["counted_as"] != LaunchWarm || evidence["app_state_before"] != appStateBackground || evidence["restarted"] != true {
		t.Fatalf("evidence %v", evidence)
	}

	fake.launch.keepAlive, fake.launch.state, fake.launch.output = false, appStateNotRunning, amStart("COLD", 500)
	result = run(t, device, launchAction("warm"))
	if !result.Success || !slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) || result.DeviceLaunch != LaunchCold {
		t.Fatalf("a warm request launched cold = %+v", result)
	}
	if name, _ := launchMeasure(t, result); name != protocol.DeviceMetricLaunchColdMs {
		t.Fatalf("counted under %s", name)
	}

	// With no OS state, the app's state before the launch decides.
	activated := &fakeAppium{launch: &fakeLaunch{state: appStateNotRunning}}
	plain, err := startAppiumWith(t, activated, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, plain, launchAction("warm")); !slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) || result.DeviceLaunch != LaunchCold {
		t.Fatalf("a warm request of a closed app = %+v", result)
	}
}

// A ready element that never shows fails the launch as a timeout; the
// launch state is kept in its evidence and its error, and no launch time is
// counted.
func TestLaunchAppReadyTimeoutKeepsLaunchState(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1_000_000, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 474)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	action := launchAction("cold")
	action.Params["timeout_ms"] = float64(300)
	result, wall := timedRun(t, device, action)
	if result.Success || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || !strings.Contains(result.ErrorMessage, "the OS reported a cold launch of 474 ms") {
		t.Fatalf("a launch whose app never got ready = %+v", result)
	}
	evidence := launchEvidence(t, result)
	if evidence["os_launch_ms"] != float64(474) || evidence["launch_ms"] != nil {
		t.Fatalf("evidence %v", evidence)
	}
	if result.ClientMetrics != nil && result.ClientMetrics.Device != nil && len(result.ClientMetrics.Device.Measures) > 0 {
		t.Fatalf("a failed launch counted %+v", result.ClientMetrics.Device.Measures)
	}
	if result.DeviceLaunch != LaunchCold || result.DeviceTransition || !result.NotRetryable {
		t.Fatalf("launch %q, transition %v, not retryable %v", result.DeviceLaunch, result.DeviceTransition, result.NotRetryable)
	}
	// The failed row is timed from the start command; the preparation
	// before it is overhead, as for a measured launch.
	if result.ExcludedTime <= 0 || result.Duration < 200*time.Millisecond || result.Duration+result.ExcludedTime > wall {
		t.Fatalf("duration %s, excluded %s, step %s", result.Duration, result.ExcludedTime, wall)
	}
}

// A failed launch is timed as a measured one: from the start command, less
// the server round trip.
func TestLaunchAppReadyTimeoutLeavesHubRoundTripOut(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1_000_000, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 474)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), nil)
	if err != nil {
		t.Fatal(err)
	}
	device.hubRTT = 100 * time.Millisecond
	action := launchAction("cold")
	action.Params["timeout_ms"] = float64(300)
	result, wall := timedRun(t, device, action)
	if result.Success {
		t.Fatalf("launch = %+v", result)
	}
	if result.ExcludedTime < 100*time.Millisecond || result.Duration < 50*time.Millisecond || result.Duration+result.ExcludedTime > wall {
		t.Fatalf("duration %s, excluded %s, step %s", result.Duration, result.ExcludedTime, wall)
	}
}

func TestReadAndroidLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, text, state string
		launch            float64
		hasLaunch         bool
	}{
		{"cold", amStart("COLD", 474), osLaunchCold, 474, true},
		{"warm", amStart("WARM", 229), osLaunchWarm, 229, true},
		{"hot with a time", amStart("HOT", 80), osLaunchHot, 80, true},
		{"brought to the front", amBroughtToFront, osLaunchHot, 0, false},
		{"brought to the front with a time", strings.Replace(amBroughtToFront, "WaitTime: 40", "TotalTime: 35\nWaitTime: 40", 1), osLaunchHot, 35, true},
		{"already on top", "Warning: Activity not started, intent has been delivered to currently running top-most instance.\nStatus: ok\nLaunchState: UNKNOWN (0)\nTotalTime: 0\nWaitTime: 12", osLaunchHot, 0, false},
		{"before Android 10", "Status: ok\nThisTime: 300\nTotalTime: 310\nWaitTime: 330\nComplete", "", 310, true},
		{"nothing", "", "", 0, false},
	} {
		var outcome launchOutcome
		if err := outcome.readAndroidLaunch(tc.text); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if outcome.osState != tc.state || outcome.hasOSLaunch != tc.hasLaunch || outcome.osLaunchMs != tc.launch {
			t.Errorf("%s: state %q, launch %v (%v)", tc.name, outcome.osState, outcome.osLaunchMs, outcome.hasOSLaunch)
		}
	}
}

func TestReadAndroidLaunchFailsOnAmErrors(t *testing.T) {
	for name, text := range map[string]string{
		"no such activity": "Starting: Intent { cmp=x/.NoSuch }\nError type 3\nError: Activity class {x/x.NoSuch} does not exist.",
		"error line only":  "Starting: Intent { cmp=x/.Main }\nError: Activity not started, unable to resolve Intent",
	} {
		var outcome launchOutcome
		if err := outcome.readAndroidLaunch(text); err == nil || !strings.Contains(err.Error(), "am start reported") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// am giving up its wait (Status: timeout) is no OS launch time, not a failed
// launch: the status is kept and the ready element decides.
func TestReadAndroidLaunchKeepsTimeoutStatus(t *testing.T) {
	var outcome launchOutcome
	if err := outcome.readAndroidLaunch(amTimedOut); err != nil {
		t.Fatal(err)
	}
	if outcome.osStatus != "timeout" || outcome.hasOSLaunch || outcome.osState != osLaunchCold {
		t.Fatalf("outcome %+v", outcome)
	}
}

// amTimedOut is am start -W giving up waiting for the launch to report.
const amTimedOut = "Starting: Intent { cmp=x/.Main }\nStatus: timeout\nLaunchState: COLD\nWaitTime: 10012\nComplete"

func TestLaunchAppContinuesAfterAmTimeout(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1, launch: &fakeLaunch{state: appStateNotRunning, output: amTimedOut}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("cold"))
	if !result.Success || fake.readyLooks == 0 {
		t.Fatalf("launch = %+v, %d looks", result, fake.readyLooks)
	}
	evidence := launchEvidence(t, result)
	if evidence["os_status"] != "timeout" || evidence["os_launch_ms"] != nil || evidence["launch_ms"] == nil || result.DeviceLaunch != LaunchCold {
		t.Fatalf("evidence %v, counted %q", evidence, result.DeviceLaunch)
	}
	// Its time is am's wait, not the app's launch: a warning, no measure.
	if !slices.Contains(result.WarningCodes, WarningLaunchOSStatus) {
		t.Fatalf("warnings %v", result.WarningCodes)
	}
	if result.ClientMetrics != nil && result.ClientMetrics.Device != nil && len(result.ClientMetrics.Device.Measures) > 0 {
		t.Fatalf("an am timeout counted %+v", result.ClientMetrics.Device.Measures)
	}
}

// A start command that answers after the step's wait ran out still gets
// one look for the ready element before the step fails.
func TestLaunchAppLooksOnceAfterASlowStart(t *testing.T) {
	for _, tc := range []struct {
		readyAfter int
		success    bool
	}{{0, true}, {1, false}} {
		fake := &fakeAppium{readyAfter: tc.readyAfter, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 240), startDelay: 250 * time.Millisecond}}
		device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
		if err != nil {
			t.Fatal(err)
		}
		action := launchAction("cold")
		action.Params["timeout_ms"] = float64(100)
		result := run(t, device, action)
		if result.Success != tc.success || fake.readyLooks != 1 {
			t.Fatalf("ready after %d: success %v (%s), %d looks", tc.readyAfter, result.Success, result.ErrorMessage, fake.readyLooks)
		}
	}
}

// A launch whose app cannot be brought to its starting point fails with
// ErrorLaunchPreconditionUnmet, naming the state seen; nothing is launched
// or measured.
func TestLaunchAppPreconditionUnmetFails(t *testing.T) {
	for _, mode := range LaunchModes {
		fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, stuck: true, output: amStart("COLD", 300)}}
		device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
		if err != nil {
			t.Fatal(err)
		}
		device.launchStateLimit = 150 * time.Millisecond
		result := run(t, device, launchAction(mode))
		if result.Success || !strings.HasPrefix(result.ErrorMessage, ErrorLaunchPreconditionUnmet+":") || !strings.Contains(result.ErrorMessage, "app state 4") {
			t.Fatalf("%s: %+v", mode, result)
		}
		if slices.Contains(lifecycle(fake), "mobile: startActivity") || fake.readyLooks != 0 {
			t.Fatalf("%s: launched anyway: %v", mode, lifecycle(fake))
		}
		if evidence := launchEvidence(t, result); evidence["precondition_unmet"] != "app state 4" || evidence["launch_ms"] != nil {
			t.Fatalf("%s: evidence %v", mode, evidence)
		}
		if result.ClientMetrics != nil && result.ClientMetrics.Device != nil && len(result.ClientMetrics.Device.Measures) > 0 {
			t.Fatalf("%s: measured %+v", mode, result.ClientMetrics.Device)
		}
		if result.DeviceLaunch != mode {
			t.Fatalf("%s: counted as %q", mode, result.DeviceLaunch)
		}
	}
}

// am start's own failure ends the launch at once, not after the ready
// element's wait.
func TestLaunchAppFailsFastOnAmError(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateNotRunning, output: "Starting: Intent { cmp=x/.NoSuch }\nError type 3\nError: Activity class {x/x.NoSuch} does not exist."}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, launchAction("cold"))
	if result.Success || !strings.Contains(result.ErrorMessage, `am start reported "Error: Activity class`) || wall > time.Second || fake.readyLooks != 0 {
		t.Fatalf("launch = %+v after %s, %d looks", result, wall, fake.readyLooks)
	}
}

// A launch that fails before it launches (a lost session, no target) still
// counts as an attempt of the mode it asked for.
func TestLaunchAppFailedBeforeLaunchKeepsRequestedMode(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	noTarget := launchAction("warm")
	noTarget.Target = ""
	if result := run(t, device, noTarget); result.Success || result.DeviceLaunch != LaunchWarm {
		t.Fatalf("launch without a target = %+v", result)
	}
	device.markSessionLost(fmt.Errorf("synthetic loss"))
	result := run(t, device, launchAction("cold"))
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) || result.DeviceLaunch != LaunchCold {
		t.Fatalf("launch on a lost session = %+v", result)
	}
	noMode := launchAction("")
	if result := run(t, device, noMode); result.DeviceLaunch != "" {
		t.Fatalf("a launch with no mode counted as %q", result.DeviceLaunch)
	}
}

// An app gone after its close (state 0) is reported as not installed, not as
// still running.
func TestLaunchAppReportsAppUninstalledAfterClose(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, uninstalled: true, output: amStart("COLD", 300)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	device.launchStateLimit = 150 * time.Millisecond
	result := run(t, device, launchAction("cold"))
	if result.Success || !strings.Contains(result.ErrorMessage, "is not installed") || strings.Contains(result.ErrorMessage, "still running") {
		t.Fatalf("launch = %+v", result)
	}
}

// A session that installs its app (appium:app, no package) launches the app
// it opened with: the package in front when the first session opened, kept
// for later sessions (after a close the launcher is in front).
func TestLaunchAppFallsBackToTheOpenedApp(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1, launch: &fakeLaunch{state: appStateForeground, current: contactsPackage, output: amStart("COLD", 480)}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk", "appium:appActivity": contactsActivity}
	device, err := startAppiumWith(t, fake, capabilities, launchStepsConfig)
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, launchAction("cold"))
	if !result.Success {
		t.Fatalf("launch failed: %s", result.ErrorMessage)
	}
	if got := lifecycle(fake); len(got) == 0 || got[0] != "mobile: getCurrentPackage" || len(fake.launch.intents) != 1 || fake.launch.intents[0] != contactsPackage+"/"+contactsActivity {
		t.Fatalf("commands %v, intents %q, evidence %v", got, strings.Join(fake.launch.intents, ","), launchEvidence(t, result))
	}
	// A renewed session opens on the launcher: the app stays the one found.
	fake.mu.Lock()
	fake.launch.current = "com.google.android.apps.nexuslauncher"
	fake.mu.Unlock()
	if err := device.openSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	result = run(t, device, launchAction("warm"))
	if !result.Success || launchEvidence(t, result)["app"] != contactsPackage {
		t.Fatalf("launch after renewal = %+v", result)
	}
	if calls := slices.Index(lifecycle(fake)[1:], "mobile: getCurrentPackage"); calls >= 0 {
		t.Fatalf("app found again: %v", lifecycle(fake))
	}

	// Unknown, or a session that did not start its app (the app in front is
	// another): the step asks for params.bundle_id.
	notLaunched := maps.Clone(capabilities)
	notLaunched["appium:autoLaunch"] = false
	for name, tc := range map[string]struct {
		current      string
		capabilities map[string]any
	}{
		"unknown":           {"", capabilities},
		"not auto-launched": {contactsPackage, notLaunched},
		"launcher in front": {"com.google.android.apps.nexuslauncher", capabilities},
		"system UI":         {"com.android.systemui", capabilities},
		"permission dialog": {"com.google.android.permissioncontroller", capabilities},
	} {
		unknown := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: tc.current}}
		device, err = startAppiumWith(t, unknown, tc.capabilities, launchStepsConfig)
		if err != nil {
			t.Fatal(err)
		}
		if result := run(t, device, launchAction("cold")); result.Success || !strings.Contains(result.ErrorMessage, "needs params.bundle_id") || slices.Contains(lifecycle(unknown), "mobile: terminateApp") {
			t.Fatalf("%s: launch = %+v, %v", name, result, lifecycle(unknown))
		}
	}
}

// launchStepsConfig is a script with a launch step, no hub correction.
var launchStepsConfig = map[string]any{"appium_timing_hub_correction": false, "appium_launch_steps": true}

// A script without a launch step does not look for the opened app.
func TestOpenedAppIsLookedForOnlyForLaunchScripts(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: contactsPackage}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
	device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	// Crash detection still asks which app is in front, once, to know whose
	// crashes to count; it does not make it the app a launch starts.
	if device.openedApp != "" || device.crash.app != contactsPackage || countOf(lifecycle(fake), "mobile: getCurrentPackage") != 1 {
		t.Fatalf("opened app %q, crash app %q, commands %v", device.openedApp, device.crash.app, lifecycle(fake))
	}
}

// An opened app a launch finds not installed is dropped and looked for
// again as the next session opens.
func TestOpenedAppNotInstalledIsLookedForAgain(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateNotInstalled, current: contactsPackage}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
	device, err := startAppiumWith(t, fake, capabilities, launchStepsConfig)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, launchAction("cold")); result.Success || !strings.Contains(result.ErrorMessage, "is not installed") || device.openedApp != "" {
		t.Fatalf("launch = %+v, opened app %q", result, device.openedApp)
	}
	fake.mu.Lock()
	fake.launch.current = "com.android.camera2"
	fake.mu.Unlock()
	if err := device.openSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if device.openedApp != "com.android.camera2" {
		t.Fatalf("opened app %q", device.openedApp)
	}
}

// An opened app whose launch never showed the ready element is dropped and
// looked for again; an app the step names is kept.
func TestOpenedAppDroppedWhenItsLaunchNeverGetsReady(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1_000_000, launch: &fakeLaunch{state: appStateNotRunning, current: contactsPackage}}
	capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
	device, err := startAppiumWith(t, fake, capabilities, launchStepsConfig)
	if err != nil {
		t.Fatal(err)
	}
	named := launchAction("cold")
	named.Params["bundle_id"] = contactsPackage
	named.Params["timeout_ms"] = float64(100)
	if result := run(t, device, named); result.Success || device.openedApp != contactsPackage {
		t.Fatalf("named launch: success %v, opened app %q", result.Success, device.openedApp)
	}
	action := launchAction("cold")
	action.Params["timeout_ms"] = float64(100)
	if result := run(t, device, action); result.Success || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || device.openedApp != "" {
		t.Fatalf("fallback launch: %+v, opened app %q", result, device.openedApp)
	}
	fake.mu.Lock()
	fake.launch.current = "com.android.camera2"
	fake.mu.Unlock()
	if err := device.openSession(context.Background()); err != nil || device.openedApp != "com.android.camera2" {
		t.Fatalf("opened app %q, %v", device.openedApp, err)
	}
}

// A helper of Appium, or the settings shown when the app did not start, is
// not kept as the opened app; the next session looks again.
func TestOpenedAppIsNeverAppiumsOwn(t *testing.T) {
	for _, pkg := range neverTheInstalledApp {
		fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: pkg}}
		capabilities := map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2", "appium:app": "/apps/contacts.apk"}
		device, err := startAppiumWith(t, fake, capabilities, launchStepsConfig)
		if err != nil {
			t.Fatal(err)
		}
		if device.openedApp != "" {
			t.Fatalf("opened app %q", device.openedApp)
		}
		fake.mu.Lock()
		fake.launch.current = contactsPackage
		fake.mu.Unlock()
		if err := device.openSession(context.Background()); err != nil || device.openedApp != contactsPackage {
			t.Fatalf("after %s: opened app %q, %v", pkg, device.openedApp, err)
		}
		device.openedApp, device.record.AppPackage = "", pkg
		if device.resolveOpenedApp(context.Background()); device.openedApp != contactsPackage {
			t.Fatalf("the session answered %s: opened app %q", pkg, device.openedApp)
		}
	}
}

func TestOpenedAndroidApp(t *testing.T) {
	for pkg, want := range map[string]bool{
		contactsPackage: true, "com.android.settings": true, "": false, "not a package": false,
		"com.android.systemui": false, "com.android.permissioncontroller": false, "com.google.android.permissioncontroller": false,
		"com.google.android.apps.nexuslauncher": false, "com.sec.android.app.launcher": false,
		"com.huawei.android.launcher": false, "com.miui.home": false,
		"com.android.packageinstaller": false, "com.google.android.packageinstaller": false,
	} {
		if got := openedAndroidApp(pkg); got != want {
			t.Errorf("%q: %v", pkg, got)
		}
	}
}

// A failed launch whose time is shorter than the server round trip is 0,
// with the same warning as a measured one.
func TestLaunchAppFailedLaunchWarnsWhenHubRoundTripExceedsIt(t *testing.T) {
	fake := &fakeAppium{readyAfter: 1_000_000, launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 474)}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(true), nil)
	if err != nil {
		t.Fatal(err)
	}
	device.hubRTT = 10 * time.Second
	action := launchAction("cold")
	action.Params["timeout_ms"] = float64(100)
	result := run(t, device, action)
	if result.Success || result.Duration != 0 || !slices.Contains(result.WarningCodes, WarningHubRTTExceedsUI) {
		t.Fatalf("duration %s, warnings %v, %s", result.Duration, result.WarningCodes, result.ErrorMessage)
	}
}

// The session's appium:appActivity is used only when a launch may start it:
// an inner class (with $, which the device's shell would expand), another
// app's activity or a session not on UiAutomator2 leave the app activated,
// with a note; params.activity stays strict.
func TestLaunchAppActivityFallbacks(t *testing.T) {
	for name, tc := range map[string]struct {
		capabilities map[string]any
		params       map[string]any
		command      string
		note         string
		fails        string
	}{
		"inner class capability": {capabilities: map[string]any{"appium:appActivity": "com.android.contacts.People$Inner"}, command: "activateApp", note: "is not an activity of"},
		"other app's capability": {capabilities: map[string]any{"appium:appActivity": "com.other/.Main"}, command: "activateApp", note: "is not an activity of"},
		"not UiAutomator2":       {capabilities: map[string]any{"appium:automationName": "Espresso", "appium:appActivity": contactsActivity}, command: "activateApp", note: "needs a UiAutomator2 session"},
		"relative capability":    {capabilities: map[string]any{"appium:appActivity": ".People"}, command: "startActivity"},
		"strict param":           {params: map[string]any{"activity": "com.android.contacts.People$Inner"}, fails: "is not an Android activity name"},
		"param of another app":   {params: map[string]any{"activity": "com.other/.Main"}, fails: "belongs to com.other"},
	} {
		capabilities := contactsCapabilities(false)
		maps.Copy(capabilities, tc.capabilities)
		fake := &fakeAppium{launch: &fakeLaunch{state: appStateNotRunning, output: amStart("COLD", 300)}}
		device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
		if err != nil {
			t.Fatal(err)
		}
		action := launchAction("cold")
		maps.Copy(action.Params, tc.params)
		result := run(t, device, action)
		if tc.fails != "" {
			if result.Success || !strings.Contains(result.ErrorMessage, tc.fails) {
				t.Errorf("%s: %+v", name, result)
			}
			continue
		}
		evidence := launchEvidence(t, result)
		note, _ := evidence["activity_note"].(string)
		if !result.Success || evidence["start_command"] != tc.command || !strings.Contains(note, tc.note) || (tc.note == "" && note != "") {
			t.Errorf("%s: success %v, evidence %v", name, result.Success, evidence)
		}
		if _, ok := evidence["os_launch_ms"]; ok != (tc.command == "startActivity") {
			t.Errorf("%s: os_launch_ms present %v", name, ok)
		}
	}
}

// The app and the platform come from the capabilities when the step and
// platformName do not name them: appium:options included.
func TestLaunchAppReadsCapabilities(t *testing.T) {
	device := &Appium{capabilities: map[string]any{"appium:options": map[string]any{"appPackage": contactsPackage, "automationName": "UiAutomator2"}}}
	if bundle := device.launchBundle(&protocol.Action{Params: map[string]any{}}); bundle != contactsPackage {
		t.Fatalf("bundle %q", bundle)
	}
	if platform := device.launchPlatform(); platform != "android" || !device.uiAutomator2() {
		t.Fatalf("platform %q, UiAutomator2 %v", platform, device.uiAutomator2())
	}
	ios := &Appium{sessionCapabilities: map[string]any{"bundleId": "com.example.app"}}
	if platform := ios.launchPlatform(); platform != "ios" {
		t.Fatalf("platform %q", platform)
	}
}

// realContactsReady is the Contacts app's search bar, on screen once its
// main list is usable.
const realContactsReady = "com.google.android.contacts:id/open_search_bar"

// TestRealAppiumColdLaunch measures cold and warm launches of the lab
// emulator's Contacts app against a real Appium server (opt-in, like the
// rest of the real-Appium suite). Each cold launch is reported with the
// OS's launch time (am start -W's TotalTime, to the first frame) beside it;
// launch_ms can never be shorter (am start -W answers after that frame),
// and is longer by the start command's own overhead (~35 ms of adb) plus
// the first look for the ready element. Contacts keeps its UI thread busy
// for ~400 ms after its first frame (a find takes ~7 ms on an idle screen,
// ~380 ms right after the launch, and returns at the same moment whether
// sent at once or 300 ms later), so its gap is ~400 ms (median 395 and
// 450 ms in two runs on the lab's Android 16 emulator, 12/21; launch_ms
// 604-848 ms against TotalTime 327-463 ms): the app answers nothing until
// then, and the 150 ms target is not met. An app idle after its first frame
// (the lab's camera2) landed within ~150 ms in an earlier run. The first
// cold launch is a warm-up (first-run work after an install) and is not
// judged.
func TestRealAppiumColdLaunch(t *testing.T) {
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
	t.Logf("hub round trip %s, idle wait %s", device.hubRTT.Round(time.Microsecond), device.idleWait)
	launch := func(mode string) (*protocol.Result, map[string]any) {
		t.Helper()
		action := protocol.Action{Name: mode + " launch", Type: launchStep, Target: realContactsReady, Params: map[string]any{"mode": mode, "using": "id"}}
		result, err := device.Execute(context.Background(), &action)
		if err != nil || !result.Success {
			t.Fatalf("%s launch: %v %+v", mode, err, result)
		}
		return result, launchEvidence(t, result)
	}
	launch(LaunchCold) // warm-up: first-run work after install is not judged
	const iterations = 5
	var gaps []float64
	for i := range iterations {
		result, evidence := launch(LaunchCold)
		osMs, ok := evidence["os_launch_ms"].(float64)
		if !ok || evidence["os_state"] != osLaunchCold || result.DeviceLaunch != LaunchCold {
			t.Fatalf("cold launch %d: evidence %v, counted %q", i+1, evidence, result.DeviceLaunch)
		}
		launchMs := evidence["launch_ms"].(float64)
		gaps = append(gaps, launchMs-osMs)
		step := stepEvidence(t, result)
		t.Logf("cold %d: launch_ms %.1f, os_launch_ms %.0f (TotalTime), gap %+.1f ms, os_wait_ms %v, command_ms %v, resolution_ms %v", i+1, launchMs, osMs, launchMs-osMs, evidence["os_wait_ms"], step["command_ms"], step["ui_resolution_ms"])
	}
	for i := range iterations {
		result, evidence := launch(LaunchWarm)
		if result.DeviceLaunch != LaunchWarm {
			t.Fatalf("warm launch %d: evidence %v, warnings %v", i+1, evidence, result.WarningCodes)
		}
		t.Logf("warm %d: launch_ms %.1f, os_state %v, os_launch_ms %v, os_wait_ms %v", i+1, evidence["launch_ms"], evidence["os_state"], evidence["os_launch_ms"], evidence["os_wait_ms"])
	}
	slices.Sort(gaps)
	// Never faster than the OS's first frame: am start -W answers after it,
	// and the hub correction takes off one round trip while the start
	// command and the look for the ready element each make one. Not the
	// 150 ms lab target (see above), and not seconds behind it.
	if gaps[0] < 0 || gaps[len(gaps)/2] > 1000 {
		t.Fatalf("gaps between launch_ms and the OS's launch time %v ms", gaps)
	}
	t.Logf("median gap %.1f ms", gaps[len(gaps)/2])
}

func countOf(values []string, want string) int {
	count := 0
	for _, value := range values {
		if value == want {
			count++
		}
	}
	return count
}
