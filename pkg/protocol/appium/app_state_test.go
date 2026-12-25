package appium

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	shopApp = "com.example.shop"
	mapsApp = "com.example.maps"
	// wdaRefused is Appium's text for a WebDriverAgent that is gone.
	wdaRefused = "Could not proxy command to the remote server. Original error: connect ECONNREFUSED 127.0.0.1:8100"
)

// fakeIOSApp is the app and WebDriverAgent behind an XCUITest session, as
// the lab's simulator answered for them.
type fakeIOSApp struct {
	// states are what successive state reads answer, the last repeating;
	// without any the app is in front until it crashes.
	states []int
	// asks counts the state reads, asked names the apps, askedAt their
	// times.
	asks    int
	asked   []string
	askedAt []time.Time
	// stateOf are the states of single apps, which go before states.
	stateOf map[string]int
	// crashOnTap stops the app with the next tap. Its state still says "in
	// front" for crashLag (4 at 22 ms, 1 by 0.7 s in the lab); no element is
	// found any more, and a screen read shows the Home screen. With
	// crashedText it shows the app closing, then is refused by
	// WebDriverAgent, which goes by the same state.
	crashOnTap  bool
	crashLag    time.Duration
	crashedText bool
	crashedAt   time.Time
	// wdaGone: WebDriverAgent died. A lookup finds nothing, any other
	// command is refused by Appium; a new session has a new one. wdaDies
	// makes the next tap do it, after its answer.
	wdaGone, wdaDies bool
	// refusals is how many state reads answer as if WebDriverAgent were gone.
	refusals int
	// hold is how long a state read takes to answer.
	hold time.Duration
	// holdOf is the same for single apps.
	holdOf map[string]time.Duration
	// unknown: the server does not know the state command.
	unknown bool
	// oddRefusal: it refuses the command as a hub might, in words that do
	// not say that it does not know it.
	oddRefusal bool
	// missing: the app is not installed.
	missing bool
}

func (f *fakeAppium) answerIOSApp(method, path, script string, body map[string]any, reply func(int, any)) bool {
	if f.capabilities["platformName"] != "iOS" {
		return false
	}
	x := &f.xcui.app
	refuse := func() { reply(500, map[string]any{"error": "unknown error", "message": wdaRefused}) }
	noElement := func() {
		reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
	}
	stopped := !x.crashedAt.IsZero()
	switch {
	case path == "/session" || path == "/status" || method == http.MethodDelete:
		if path == "/session" {
			x.wdaGone = false
		}
		return false
	case x.wdaGone && path == "/session/s1/element":
		noElement()
	case script == "mobile: queryAppState" && len(f.appStates) == 0 && f.launch == nil:
		f.commands[len(f.commands)-1] += " queryAppState"
		args, _ := body["args"].([]any)
		options, _ := args[0].(map[string]any)
		x.asks++
		x.asked = append(x.asked, fmt.Sprint(options["bundleId"]))
		x.askedAt = append(x.askedAt, time.Now())
		if hold := max(x.hold, x.holdOf[fmt.Sprint(options["bundleId"])]); hold > 0 {
			f.mu.Unlock()
			time.Sleep(hold)
			f.mu.Lock()
		}
		switch {
		case x.wdaGone:
			refuse()
		case x.refusals > 0:
			x.refusals--
			refuse()
		case x.unknown:
			reply(405, map[string]any{"error": "unknown method", "message": "Unknown mobile command 'mobile: queryAppState'"})
		case x.oddRefusal:
			reply(400, map[string]any{"error": "invalid argument", "message": "the script is not allowed"})
		case x.stateOf[fmt.Sprint(options["bundleId"])] != 0:
			reply(200, x.stateOf[fmt.Sprint(options["bundleId"])])
		case len(x.states) > 0:
			reply(200, x.states[min(x.asks, len(x.states))-1])
		case stopped && time.Since(x.crashedAt) >= x.crashLag:
			reply(200, appStateNotRunning)
		default:
			reply(200, appStateForeground)
		}
	case x.wdaGone:
		refuse()
	case script == "mobile: activateApp" && len(x.stateOf) > 0:
		// It runs again, and what was in front no longer is.
		args, _ := body["args"].([]any)
		options, _ := args[0].(map[string]any)
		x.stateOf[fmt.Sprint(options["bundleId"])] = appStateForeground
		return false
	case script == "mobile: isAppInstalled":
		reply(200, !x.missing)
	case script == "mobile: activateApp" && stopped:
		x.crashedAt = time.Time{}
		return false
	case stopped && path == "/session/s1/element":
		noElement()
	case stopped && script == "mobile: source":
		if x.crashedText && time.Since(x.crashedAt) < x.crashLag {
			reply(200, fmt.Sprintf("<closing after=%d/>", time.Since(x.crashedAt)))
			return true
		}
		if x.crashedText {
			reply(400, map[string]any{"error": "invalid element state", "message": "The application under test with bundle id '" + shopApp + "' is not running, possibly crashed"})
			return true
		}
		reply(200, "<springboard/>")
	case strings.HasSuffix(path, "/click") && x.crashOnTap:
		x.crashOnTap, x.crashedAt = false, time.Now()
		return false
	case strings.HasSuffix(path, "/click") && x.wdaDies:
		x.wdaDies, x.wdaGone = false, true
		reply(200, nil)
	default:
		return false
	}
	return true
}

func startShop(t *testing.T, fake *fakeAppium, extra map[string]any) *Appium {
	t.Helper()
	config := map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)}
	for key, value := range extra {
		config[key] = value
	}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp}, config)
	if err != nil {
		t.Fatal(err)
	}
	return device
}

func wait(target string, timeout time.Duration) protocol.Action {
	return protocol.Action{Name: "Wait", Type: "appium_wait", Target: target, Params: map[string]any{"timeout_ms": float64(timeout.Milliseconds())}}
}

func snap() protocol.Action { return protocol.Action{Name: "Shot", Type: "appium_screenshot"} }

func isCrash(result *protocol.Result) bool {
	return !result.Success && strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix)
}

func appNote(result *protocol.Result) any {
	evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
	return evidence[protocol.DeviceStepAppStateKey]
}

// setStates makes the state reads from here on answer states.
func setStates(fake *fakeAppium, states ...int) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.xcui.app.states, fake.xcui.app.asks = states, 0
}

func activated(fake *fakeAppium) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	count := 0
	for _, command := range fake.executed {
		if command["script"] == "mobile: activateApp" {
			count++
		}
	}
	return count
}

// A tap whose app stops ends its wait when the state says so, not when the
// wait runs out, and the next step starts the app again.
func TestIOSCrashEndsLongWaitEarly(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"ready":  {"ready": "Results", "timeout_ms": float64(30_000)},
		"stable": {"timeout_ms": float64(30_000)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{readyAfter: 1_000_000, xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true, crashLag: 300 * time.Millisecond}}}
			fake.xcui.app.crashedText = name == "stable"
			device := startShop(t, fake, nil)
			result, wall := timedRun(t, device, tap(params))
			if !isCrash(result) || !result.NotRetryable || !result.DeviceTransition || wall > 6*time.Second {
				t.Fatalf("after %s: %q", wall, result.ErrorMessage)
			}
			if device.crash.crashes != 1 || result.ClientMetrics.Device.AppCrashes != 1 || !strings.Contains(result.ErrorMessage, "stopped") {
				t.Fatalf("%d crashes, %+v, %q", device.crash.crashes, result.ClientMetrics.Device, result.ErrorMessage)
			}
			excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
			if excerpt["source"] != crashSourceAppState || excerpt["app"] != shopApp || excerpt["last_in_front"] == nil {
				t.Fatalf("excerpt %v", excerpt)
			}
			next := run(t, device, snap())
			if !next.Success || next.ProtocolEvidence[DeviceRelaunchEvidence] == nil || activated(fake) != 1 || device.crash.crashes != 1 {
				t.Fatalf("next: %q, %d activations, %d crashes", next.ErrorMessage, activated(fake), device.crash.crashes)
			}
		})
	}
}

// The wait for a tap's own element ends early too, and so does a wait for a
// text the element does not show.
func TestIOSCrashEndsAWaitForAnElement(t *testing.T) {
	for name, action := range map[string]protocol.Action{
		"tap":  {Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(30_000)}},
		"text": {Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "9 results", "timeout_ms": float64(30_000)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2}
			device := startShop(t, fake, nil)
			setStates(fake, appStateForeground, appStateNotRunning)
			result, wall := timedRun(t, device, action)
			if !isCrash(result) || result.DeviceTransition || wall-device.crashCheckTook > 5*time.Second || device.crash.crashes != 1 {
				t.Fatalf("after %s: %q, %d crashes", wall, result.ErrorMessage, device.crash.crashes)
			}
			if fake.xcui.app.asks != 3 {
				t.Fatalf("%d state reads", fake.xcui.app.asks)
			}
			if gap := fake.xcui.app.askedAt[len(fake.xcui.app.askedAt)-1].Sub(fake.xcui.app.askedAt[len(fake.xcui.app.askedAt)-2]); gap < appStateRecheck {
				t.Fatalf("the second read came %s after the first", gap)
			}
		})
	}
}

// A step that passed while the app stopped names the crash, once.
func TestIOSAppStoppedDuringPassingStepIsCounted(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, map[string]any{"appium_evidence_relaunch_after_crash": false})
	setStates(fake, appStateNotRunning)
	result, wall := timedRun(t, device, snap())
	if !isCrash(result) || strings.Contains(result.ErrorMessage, "own error") || device.crash.crashes != 1 {
		t.Fatalf("%q, %d crashes", result.ErrorMessage, device.crash.crashes)
	}
	if result.Duration > wall-appStateRecheck || result.ExcludedTime < appStateRecheck {
		t.Fatalf("the state reads are in the step's time: duration %s, excluded %s of %s", result.Duration, result.ExcludedTime, wall)
	}
	// It stays down: nothing new for the steps after it, which say so.
	for range 2 {
		next := run(t, device, snap())
		if !next.Success || device.crash.crashes != 1 || appNote(next) != AppNotRunning || activated(fake) != 0 {
			t.Fatalf("next: %q, %d crashes, note %v", next.ErrorMessage, device.crash.crashes, appNote(next))
		}
	}
	// Back in front and stopped again is a second crash.
	setStates(fake, appStateForeground, appStateNotRunning)
	run(t, device, snap())
	if again := run(t, device, snap()); !isCrash(again) || device.crash.crashes != 2 {
		t.Fatalf("again: %q, %d crashes", again.ErrorMessage, device.crash.crashes)
	}
}

// One read that says "not running" is no crash.
func TestIOSMisreadStateIsNotACrash(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning, appStateForeground)
	if result := run(t, device, snap()); !result.Success || device.crash.crashes != 0 || fake.xcui.app.asks != 2 || appNote(result) != nil {
		t.Fatalf("%q, %d crashes, %d reads", result.ErrorMessage, device.crash.crashes, fake.xcui.app.asks)
	}
}

// The Home screen a crash leaves holds still, and is not the next screen.
func TestStableDoesNotSettleOnHomeScreenAfterCrash(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true}}}
	device := startShop(t, fake, nil)
	result := run(t, device, tap(nil))
	if !isCrash(result) || !result.DeviceTransition || stepUIMs(result) != nil || device.crash.crashes != 1 {
		t.Fatalf("%q, transition %v, %d crashes, %v", result.ErrorMessage, result.DeviceTransition, device.crash.crashes, result.ProtocolEvidence)
	}
	// The check comes after the next screen's time is taken.
	slow := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{hold: 150 * time.Millisecond}}}
	device = startShop(t, slow, nil)
	device.ios.due = time.Now().Add(time.Hour)
	if result := run(t, device, tap(nil)); !result.Success || result.Duration > 100*time.Millisecond || result.ExcludedTime < 300*time.Millisecond || slow.xcui.app.asks != 3 {
		t.Fatalf("duration %s, excluded %s, %d reads, %q", result.Duration, result.ExcludedTime, slow.xcui.app.asks, result.ErrorMessage)
	}
}

func stepUIMs(result *protocol.Result) any {
	evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
	return evidence["ui_ms"]
}

// A check inside a wait takes the place of the pause between two looks.
func TestIOSStateCheckFitsInThePause(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{hold: 150 * time.Millisecond}}}
	device := startShop(t, fake, nil)
	device.ios.due = time.Time{}
	asks := fake.xcui.app.asks
	started := time.Now()
	if err := device.pauseWatching(context.Background(), elementPollInterval); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > elementPollInterval+50*time.Millisecond || fake.xcui.app.asks != asks+1 {
		t.Fatalf("the pause took %s with %d reads", took, fake.xcui.app.asks-asks)
	}
	// The next is due only after appStateEvery.
	if err := device.pauseWatching(context.Background(), time.Millisecond); err != nil || fake.xcui.app.asks != asks+1 || time.Until(device.ios.due) < time.Second {
		t.Fatalf("%v, %d reads, due in %s", err, fake.xcui.app.asks-asks, time.Until(device.ios.due))
	}
}

// What the script closes has not crashed: a terminate step, a mobile:
// command, a cold launch that got no further, an app another one replaced.
func TestIOSAppClosedByScriptIsNotACrash(t *testing.T) {
	execute := func(script string, args map[string]any) protocol.Action {
		return protocol.Action{Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
	}
	activate := func(bundle string) protocol.Action {
		return protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": bundle}}
	}
	terminate := protocol.Action{Type: "appium_terminate_app", Params: map[string]any{"bundle_id": shopApp}}
	for name, test := range map[string]struct {
		steps  []protocol.Action
		states []int
	}{
		"terminate":      {steps: []protocol.Action{terminate, snap(), wait("Gone", 400*time.Millisecond)}, states: []int{appStateNotRunning}},
		"still closing":  {steps: []protocol.Action{terminate, snap(), snap()}, states: []int{appStateForeground, appStateNotRunning}},
		"mobile command": {steps: []protocol.Action{execute("mobile: terminateApp", map[string]any{"bundleId": shopApp}), snap()}, states: []int{appStateNotRunning}},
		"reinstall":      {steps: []protocol.Action{execute("mobile: installApp", map[string]any{"app": "/apps/shop.ipa"}), snap()}, states: []int{appStateNotRunning}},
		"no space":       {steps: []protocol.Action{execute("mobile:terminateApp", map[string]any{"bundleId": shopApp}), snap()}, states: []int{appStateNotRunning}},
		"two spaces":     {steps: []protocol.Action{execute(" mobile:  terminateApp", map[string]any{"bundleId": shopApp}), snap()}, states: []int{appStateNotRunning}},
		"simctl":         {steps: []protocol.Action{execute("mobile: simctl", map[string]any{"command": "terminate", "args": []any{shopApp}}), snap()}, states: []int{appStateNotRunning}},
		"simctl install": {steps: []protocol.Action{execute("mobile: simctl", map[string]any{"command": "install", "args": []any{"/apps/Shop.app"}}), snap()}, states: []int{appStateNotRunning}},
		"another app":    {steps: []protocol.Action{activate("com.apple.springboard"), snap()}, states: []int{appStateNotRunning}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			// The app is in front as the first step looks before it closes
			// or leaves it.
			setStates(fake, append([]int{appStateForeground}, test.states...)...)
			for _, step := range test.steps {
				if result := run(t, device, step); isCrash(result) || appNote(result) == AppNotRunning {
					t.Fatalf("%s: %q, note %v", step.Type, result.ErrorMessage, appNote(result))
				}
			}
			if device.crash.crashes != 0 {
				t.Fatalf("%d crashes", device.crash.crashes)
			}
		})
	}
	// The other app is the one watched from then on.
	for name, step := range map[string]protocol.Action{"step": activate(mapsApp), "mobile command": execute("mobile: launchApp", map[string]any{"bundleId": mapsApp}),
		"no space": execute("mobile:launchApp", map[string]any{"bundleId": mapsApp}), "simctl": execute("mobile: simctl", map[string]any{"command": "launch", "args": []any{"--terminate-running-process", mapsApp, "-v"}})} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		appIs(fake, shopApp, appStateBackground)
		appIs(fake, mapsApp, appStateForeground)
		run(t, device, step)
		appIs(fake, mapsApp, appStateNotRunning)
		result := run(t, device, snap())
		asked := fake.xcui.app.asked
		if !isCrash(result) || !strings.Contains(result.ErrorMessage, mapsApp) || !slices.Contains(asked, mapsApp) {
			t.Fatalf("%s: %q, asked %v", name, result.ErrorMessage, asked)
		}
	}
	// An app started again after it was closed can crash.
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateForeground, appStateNotRunning, appStateForeground, appStateNotRunning)
	run(t, device, terminate)
	run(t, device, activate(shopApp))
	if result := run(t, device, snap()); !isCrash(result) || device.crash.crashes != 1 {
		t.Fatalf("started again: %q", result.ErrorMessage)
	}
	// A cold launch closes the app itself.
	launched := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	device = startShop(t, launched, nil)
	if result := run(t, device, launchAction("cold")); !result.Success || device.crash.crashes != 0 || !slices.Contains(lifecycle(launched), "mobile: terminateApp") {
		t.Fatalf("a cold launch: %q, %d crashes", result.ErrorMessage, device.crash.crashes)
	}
}

func TestIOSAppEndedInBackgroundIsNotACrash(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateBackground, appStateNotRunning)
	left := run(t, device, snap())
	ended := run(t, device, snap())
	if !left.Success || appNote(left) != AppLeftFront || !ended.Success || appNote(ended) != AppEndedInBackground || device.crash.crashes != 0 || device.crash.relaunch {
		t.Fatalf("left: %q %v; ended: %q %v; %d crashes", left.ErrorMessage, appNote(left), ended.ErrorMessage, appNote(ended), device.crash.crashes)
	}
	// Sent there by the script, and gone before anything asked.
	fake = &fakeAppium{}
	device = startShop(t, fake, nil)
	setStates(fake, appStateForeground, appStateNotRunning)
	hidden := run(t, device, protocol.Action{Type: "appium_execute", Params: map[string]any{"script": "mobile: backgroundApp", "args": map[string]any{"seconds": -1}}})
	if !hidden.Success || appNote(hidden) != AppEndedInBackground || device.crash.crashes != 0 {
		t.Fatalf("hidden: %q, note %v", hidden.ErrorMessage, appNote(hidden))
	}
}

// An app that is not installed answers "not running" as well.
func TestIOSAppNeverSeenRunningIsNotACrash(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{appStateNotRunning}}}}
	device := startShop(t, fake, nil)
	if result := run(t, device, wait("Gone", 400*time.Millisecond)); isCrash(result) || device.crash.crashes != 0 || appNote(result) != AppNotRunning {
		t.Fatalf("%q, note %v", result.ErrorMessage, appNote(result))
	}
}

func TestIOSStateZeroIsUnknown(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, 0)
	if result := run(t, device, snap()); !result.Success || device.crash.crashes != 0 || appNote(result) != nil {
		t.Fatalf("%q, note %v", result.ErrorMessage, appNote(result))
	}
	// A launch goes on, counted as the mode asked for.
	for _, mode := range LaunchModes {
		launched := &fakeAppium{launch: &fakeLaunch{state: 0, stuck: true}}
		device := startShop(t, launched, nil)
		device.launchStateLimit = 150 * time.Millisecond
		result := run(t, device, launchAction(mode))
		if evidence := launchEvidence(t, result); !result.Success || evidence["counted_from"] != "requested" || result.DeviceLaunch != mode || (evidence["launch_ms"] == nil) != (mode == LaunchWarm) {
			t.Fatalf("%s launch: %q, %v", mode, result.ErrorMessage, evidence)
		}
	}
	// So does one whose server does not answer for the state.
	for _, mode := range LaunchModes {
		device := startShop(t, &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{unknown: true}}}, nil)
		device.launchStateLimit = 150 * time.Millisecond
		result := run(t, device, launchAction(mode))
		if evidence := launchEvidence(t, result); !result.Success || evidence["counted_from"] != "requested" || result.DeviceLaunch != mode {
			t.Fatalf("%s launch without a state: %q, %v", mode, result.ErrorMessage, evidence)
		}
	}
	// So does the relaunch after a crash: it waits for "not running".
	relaunched := &fakeAppium{}
	device = startShop(t, relaunched, nil)
	device.launchStateLimit = 600 * time.Millisecond
	setStates(relaunched, appStateNotRunning, appStateNotRunning, 0, 0, appStateNotRunning, appStateForeground)
	run(t, device, snap())
	if result := run(t, device, snap()); !result.Success || activated(relaunched) != 1 || relaunched.xcui.app.asks != 6 {
		t.Fatalf("relaunch: %q, %d activations after %d reads", result.ErrorMessage, activated(relaunched), relaunched.xcui.app.asks)
	}
}

// An app whose state is unknown before a warm launch may be in front: it is
// sent to the background as one in front is, and only a known state behind
// makes the time a warm launch time.
func TestIOSWarmLaunchFromAnUnknownState(t *testing.T) {
	launch := func(t *testing.T, app *fakeLaunch, unknown int) (*protocol.Result, []string) {
		fake := &fakeAppium{launch: app}
		device := startShop(t, fake, nil)
		device.launchStateLimit = 350 * time.Millisecond
		if unknown > 0 {
			// The launch step looks once before it starts.
			unknown++
		}
		fake.mu.Lock()
		app.scripts, app.unknownReads = nil, unknown
		fake.mu.Unlock()
		result := run(t, device, launchAction(LaunchWarm))
		return result, lifecycle(fake)
	}
	// Unknown before it, and once more after.
	result, commands := launch(t, &fakeLaunch{state: appStateForeground}, 2)
	evidence := launchEvidence(t, result)
	name, _ := launchMeasure(t, result)
	if want := []string{"mobile: queryAppState", "mobile: queryAppState", "mobile: backgroundApp", "mobile: queryAppState", "mobile: queryAppState", "mobile: activateApp"}; !slices.Equal(commands[:min(len(commands), len(want))], want) {
		t.Fatalf("commands %v", commands)
	}
	if !result.Success || slices.Contains(result.WarningCodes, WarningLaunchStateUnknown) || name != protocol.DeviceMetricLaunchWarmMs || evidence["counted_from"] != "app_state" || evidence["backgrounded"] != true || evidence["app_state_before"] != appStateBackground {
		t.Fatalf("%q, %v, %s, %v", result.ErrorMessage, result.WarningCodes, name, evidence)
	}
	// Unknown throughout: the step passes, with no launch time.
	for state, app := range map[string]*fakeLaunch{"in front": {state: appStateForeground, stuck: true}, "behind": {state: appStateForeground}} {
		result, commands = launch(t, app, -1)
		evidence = launchEvidence(t, result)
		if !result.Success || result.DeviceLaunch != LaunchWarm || !slices.Contains(commands, "mobile: backgroundApp") || !slices.Contains(result.WarningCodes, WarningLaunchStateUnknown) {
			t.Fatalf("%s: %q, %v, %v", state, result.ErrorMessage, result.WarningCodes, commands)
		}
		if why, _ := evidence["not_counted"].(string); !strings.Contains(why, "could not be read") || evidence["launch_ms"] != nil || len(result.ClientMetrics.Device.Measures) != 0 {
			t.Fatalf("%s: %v, %+v", state, evidence, result.ClientMetrics.Device)
		}
	}
	// Seen in front after all: the launch would not be a warm one.
	result, commands = launch(t, &fakeLaunch{state: appStateForeground, stuck: true}, 1)
	if result.Success || !strings.Contains(result.ErrorMessage, ErrorLaunchPreconditionUnmet) || slices.Contains(commands, "mobile: activateApp") {
		t.Fatalf("still in front: %q, %v", result.ErrorMessage, commands)
	}
}

// The launch says that the app is not installed, which its state does not.
func TestIOSLaunchOfAMissingApp(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateNotRunning}, xcui: fakeXCUITest{app: fakeIOSApp{missing: true}}}
	device := startShop(t, fake, nil)
	result := run(t, device, launchAction("cold"))
	if result.Success || !strings.Contains(result.ErrorMessage, shopApp+" is not installed on the device") || slices.Contains(lifecycle(fake), "mobile: activateApp") || device.crash.crashes != 0 {
		t.Fatalf("%q, %v", result.ErrorMessage, lifecycle(fake))
	}
}

// No state in time shows nothing: the session and the step stay as they are.
func TestIOSStateTimeoutKeepsSession(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	fake.mu.Lock()
	fake.xcui.app.hold = hubProbeTimeout + 300*time.Millisecond
	fake.mu.Unlock()
	result, wall := timedRun(t, device, snap())
	if !result.Success || device.SessionLost() || device.crash.crashes != 0 || !device.crash.detects() || wall < hubProbeTimeout || result.Duration > time.Second {
		t.Fatalf("%q in %s of %s, lost %v", result.ErrorMessage, result.Duration, wall, device.SessionLost())
	}
	// A slow answer spaces the checks of the waits after it.
	if due := time.Until(device.ios.due); due < 40*time.Second {
		t.Fatalf("asked again in %s", due)
	}
}

// A state answer that comes late or not at all does not use up the wait of
// the step it was asked in.
func TestIOSSlowStateDoesNotFailAWait(t *testing.T) {
	const slow = 2500 * time.Millisecond
	t.Run("element", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		fake.mu.Lock()
		fake.xcui.app.hold = slow
		fake.mu.Unlock()
		device.ios.due = time.Time{}
		if result := run(t, device, wait("Search", 2*time.Second)); !result.Success || fake.xcui.app.asks != 3 {
			t.Fatalf("%q after %d state reads", result.ErrorMessage, fake.xcui.app.asks)
		}
	})
	t.Run("stable", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{looks: 2, changing: true, xcui: fakeXCUITest{waits: noXCUIWaits()}}
		device := startShop(t, fake, nil)
		fake.mu.Lock()
		fake.xcui.app.hold = slow
		fake.mu.Unlock()
		device.ios.due = time.Time{}
		// The next screen comes while the state is asked.
		still := time.AfterFunc(1500*time.Millisecond, func() {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.changing = false
		})
		defer still.Stop()
		if result := run(t, device, tap(map[string]any{"timeout_ms": float64(2000)})); !result.Success || fake.xcui.app.asks != 4 {
			t.Fatalf("%q after %d state reads", result.ErrorMessage, fake.xcui.app.asks)
		}
	})
}

// The first second after a tap belongs to the looks for its screen: the
// state would still say "in front".
func TestIOSStateIsNotAskedRightAfterATap(t *testing.T) {
	fake := &fakeAppium{looks: 2, readyAfter: 1_000_000, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device := startShop(t, fake, nil)
	device.ios.due = time.Time{}
	started := time.Now()
	run(t, device, tap(map[string]any{"ready": "Results", "timeout_ms": float64(1500)}))
	if asked := fake.xcui.app.askedAt; len(asked) != 3 || asked[1].Sub(started) < appStateLag || asked[1].Sub(started) > appStateLag+400*time.Millisecond {
		t.Fatalf("asked at %v, started %v", asked, started)
	}
}

// Finds hide a dead WebDriverAgent; the state check shows it, and the
// session is renewed as any lost one is.
func TestLookupHiddenByDeadWDAStillRenews(t *testing.T) {
	for name, capabilities := range map[string]map[string]any{
		"app known":   {"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp},
		"app unknown": ipad,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
			if err != nil {
				t.Fatal(err)
			}
			fake.mu.Lock()
			fake.xcui.app.wdaGone = true
			fake.mu.Unlock()
			result, wall := timedRun(t, device, wait("Gone", 30*time.Second))
			if result.Success || !device.SessionLost() || !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) || !strings.Contains(result.ErrorMessage, "WebDriverAgent stopped answering") {
				t.Fatalf("lost %v, %q", device.SessionLost(), result.ErrorMessage)
			}
			if wall < wdaRecheck || wall > 5*time.Second || result.LifecycleControl == nil || !result.LifecycleControl.EndIteration || stepEvidence(t, result)[protocol.DeviceStepNoAnswerKey] != true {
				t.Fatalf("after %s: %+v", wall, result)
			}
			if err := device.RenewSession(context.Background()); err != nil || device.SessionLost() || fake.sessions != 2 || fake.deletes != 1 {
				t.Fatalf("renewal: %v, %d sessions, %d deletes", err, fake.sessions, fake.deletes)
			}
			if next := run(t, device, snap()); !next.Success {
				t.Fatalf("after the renewal: %q", next.ErrorMessage)
			}
		})
	}
}

// A tap that passed as WebDriverAgent died, and one it refused.
func TestWDAGoneAfterTwoProxyErrorsRenewsSession(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{app: fakeIOSApp{wdaDies: true}}}
	device := startShop(t, fake, nil)
	result, wall := timedRun(t, device, tap(map[string]any{"settle": SettleNone}))
	if !device.SessionLost() || !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) || result.DeviceTransition || result.Duration > wall-wdaRecheck {
		t.Fatalf("lost %v in %s of %s, %q", device.SessionLost(), result.Duration, wall, result.ErrorMessage)
	}
	asked := fake.xcui.app.askedAt
	if gap := asked[len(asked)-1].Sub(asked[len(asked)-2]); fake.xcui.app.asks != 3 || gap < wdaRecheck {
		t.Fatalf("%d state reads, the last %s apart", fake.xcui.app.asks, gap)
	}
	if err := device.RenewSession(context.Background()); err != nil || fake.sessions != 2 {
		t.Fatalf("renewal: %v, %d sessions", err, fake.sessions)
	}
	fake.mu.Lock()
	fake.xcui.app.wdaGone = true
	fake.mu.Unlock()
	if result := run(t, device, snap()); !device.SessionLost() || !strings.Contains(result.ErrorMessage, "own error") {
		t.Fatalf("a refused step: %q", result.ErrorMessage)
	}
}

func TestOneProxyErrorKeepsSession(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	fake.mu.Lock()
	fake.xcui.app.refusals = 1
	fake.mu.Unlock()
	if result := run(t, device, snap()); !result.Success || device.SessionLost() || !device.ios.silentAt.IsZero() {
		t.Fatalf("lost %v, %q", device.SessionLost(), result.ErrorMessage)
	}
}

// A screen read that says the app is not running is not asked again until
// the wait runs out, whether or not the app crashed.
func TestNotRunningPossiblyCrashedStopsTheWait(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true, crashedText: true}}}
	device := startShop(t, fake, nil)
	result, wall := timedRun(t, device, tap(map[string]any{"timeout_ms": float64(20_000)}))
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, "possibly crashed") || wall > 3*time.Second {
		t.Fatalf("after %s: %q", wall, result.ErrorMessage)
	}
	// The app the session started ended behind another one.
	other := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true, crashedText: true, states: []int{appStateForeground}}}}
	device = startShop(t, other, nil)
	result, wall = timedRun(t, device, tap(map[string]any{"timeout_ms": float64(20_000)}))
	if result.Success || isCrash(result) || !strings.Contains(result.ErrorMessage, "possibly crashed") || wall > 3*time.Second {
		t.Fatalf("after %s: %q", wall, result.ErrorMessage)
	}
	refused := &webdriverError{status: 400, code: "invalid element state", message: "The application under test with bundle id 'x' is not running, possibly crashed"}
	if elementNotReady(refused) || !elementNotReady(&webdriverError{status: 400, code: "invalid element state", message: "not enabled"}) {
		t.Fatal("a tap on an app that is not running is tried again")
	}
}

// A crash between iterations is named by the next step as found before it,
// and one after the last step is counted.
func TestIOSCrashBetweenStepsIsCounted(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning, appStateNotRunning, appStateNotRunning, appStateForeground)
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, snap())
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, "detected before the step began") || activated(fake) != 1 || device.crash.crashes != 1 {
		t.Fatalf("%q, %d activations, %d crashes", result.ErrorMessage, activated(fake), device.crash.crashes)
	}
	setStates(fake, appStateNotRunning)
	if flushed := device.FlushDeviceSamples(); flushed == nil || flushed.AppCrashes != 2 || !flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
}

// An iOS session says that it cannot see a frozen app, and one whose server
// has no state command that it cannot see a crash either.
func TestIOSSessionClaimsOnlyWhatItCanSee(t *testing.T) {
	result := run(t, startShop(t, &fakeAppium{}, nil), snap())
	if device := result.ClientMetrics.Device; !device.CrashWatch || !device.NoHangWatch {
		t.Fatalf("%+v", device)
	}
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{unknown: true}}}
	device := startShop(t, fake, nil)
	for range 2 {
		if result := run(t, device, snap()); !result.Success || result.ClientMetrics != nil && result.ClientMetrics.Device != nil && (result.ClientMetrics.Device.CrashWatch || result.ClientMetrics.Device.NoHangWatch) {
			t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics)
		}
	}
	if fake.xcui.app.asks != 1 {
		t.Fatalf("asked %d times", fake.xcui.app.asks)
	}
	if !strings.Contains(device.record.CrashWatchReason, "queryAppState") {
		t.Fatalf("record %+v", device.record)
	}
}

// claims is whether the result, or none of its metrics, says that the
// session watches for crashes.
func claims(result *protocol.Result) bool {
	return result.ClientMetrics != nil && result.ClientMetrics.Device != nil && result.ClientMetrics.Device.CrashWatch
}

// recordReason is the reason in the session record a step carries, and
// whether it carries one.
func recordReason(result *protocol.Result) (string, bool) {
	record, carried := result.ProtocolEvidence["device_observer"].(map[string]any)
	reason, _ := record["crash_watch_reason"].(string)
	return reason, carried
}

// An iOS session counts crashes only from when its app was seen in front:
// with a wrong bundle id, or a server that gives no state, it would never
// see one. Until then its record says why.
func TestIOSCrashCountStartsWhenTheAppIsSeen(t *testing.T) {
	activate := protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": shopApp}}
	t.Run("ordinary", func(t *testing.T) {
		device := startShop(t, &fakeAppium{}, nil)
		result := run(t, device, snap())
		if reason, carried := recordReason(result); !claims(result) || !carried || reason != "" {
			t.Fatalf("claims %v, record %v, %q", claims(result), carried, reason)
		}
		if _, carried := recordReason(run(t, device, snap())); carried {
			t.Fatal("the record was sent twice")
		}
	})
	t.Run("wrong bundle id", func(t *testing.T) {
		fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{appStateNotRunning}}}}
		device := startShop(t, fake, nil)
		for i := range 2 {
			result := run(t, device, snap())
			if reason, carried := recordReason(result); claims(result) || carried != (i == 0) || carried && !strings.Contains(reason, shopApp+" was not seen running") {
				t.Fatalf("step %d: %+v, record %v, %q", i, result.ClientMetrics, carried, reason)
			}
		}
		if flushed := device.FlushDeviceSamples(); flushed != nil && flushed.CrashWatch {
			t.Fatalf("flushed %+v", flushed)
		}
	})
	t.Run("started late", func(t *testing.T) {
		fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{appStateNotRunning}}}}
		device := startShop(t, fake, nil)
		if result := run(t, device, snap()); claims(result) {
			t.Fatalf("before it ran: %+v", result.ClientMetrics.Device)
		}
		setStates(fake, appStateForeground, appStateNotRunning)
		started := run(t, device, snap())
		if reason, carried := recordReason(started); !claims(started) || started.ClientMetrics.Device.AppCrashes != 0 || !carried || reason != "" {
			t.Fatalf("once it ran: %+v, record %v, %q", started.ClientMetrics, carried, reason)
		}
		if stopped := run(t, device, snap()); !isCrash(stopped) || !claims(stopped) || stopped.ClientMetrics.Device.AppCrashes != 1 {
			t.Fatalf("stopped: %q, %+v", stopped.ErrorMessage, stopped.ClientMetrics)
		}
	})
	t.Run("stopped as it started", func(t *testing.T) {
		device := startShop(t, &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{appStateNotRunning}}}}, nil)
		if result := run(t, device, activate); !isCrash(result) || !claims(result) || result.ClientMetrics.Device.AppCrashes != 1 {
			t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics)
		}
	})
	t.Run("no state", func(t *testing.T) {
		// Starting the app shows that it runs, not that its stop would be
		// seen.
		device := startShop(t, &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{oddRefusal: true}}}, nil)
		if reason, _ := recordReason(run(t, device, snap())); !strings.Contains(reason, "gave no state for the app "+shopApp) {
			t.Fatalf("reason %q", reason)
		}
		if result := run(t, device, activate); !result.Success || claims(result) || device.crash.detects() {
			t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics)
		}
	})
	t.Run("renewed", func(t *testing.T) {
		// Each session shows it anew; the count of the one before stays.
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		setStates(fake, appStateNotRunning)
		run(t, device, snap())
		device.markSessionLost(errWDAStopped)
		if err := device.RenewSession(context.Background()); err != nil {
			t.Fatal(err)
		}
		if result := run(t, device, snap()); claims(result) || result.ClientMetrics.Device.AppCrashes != 1 {
			t.Fatalf("renewed: %+v", result.ClientMetrics)
		}
	})
}

// An app only seen behind another one can never count as stopped: such a
// session claims nothing until the app is in front, and keeps its claim
// when the app leaves the front again.
func TestIOSCrashCountNeedsTheAppInFront(t *testing.T) {
	for _, state := range []int{appStateSuspended, appStateBackground} {
		fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{state}}}}
		device := startShop(t, fake, nil)
		result := run(t, device, snap())
		if reason, carried := recordReason(result); claims(result) || !carried || !strings.Contains(reason, shopApp+" was only seen behind another app") {
			t.Fatalf("state %d: %+v, record %v, %q", state, result.ClientMetrics, carried, reason)
		}
		// It ended there: it did run, so the reason stays.
		setStates(fake, appStateNotRunning)
		if result := run(t, device, snap()); !result.Success || claims(result) || !strings.Contains(device.record.CrashWatchReason, "only seen behind") {
			t.Fatalf("state %d, then ended: %q, %+v, %q", state, result.ErrorMessage, result.ClientMetrics, device.record.CrashWatchReason)
		}
		setStates(fake, appStateForeground, state)
		for i := range 2 {
			result := run(t, device, snap())
			// The claim and the record are sent once, on the first step.
			if reason, carried := recordReason(result); claims(result) != (i == 0) || carried != (i == 0) || reason != "" || !device.crash.detects() {
				t.Fatalf("state %d, step %d after it was in front: %+v, record %v, %q", state, i, result.ClientMetrics, carried, reason)
			}
		}
	}
}

// A session whose first step launches the app claims its count from that
// step, wherever the app was before.
func TestIOSLaunchAsFirstStepClaimsTheCount(t *testing.T) {
	for _, mode := range LaunchModes {
		for _, state := range []int{appStateNotRunning, appStateSuspended, appStateBackground, appStateForeground} {
			device := startShop(t, &fakeAppium{launch: &fakeLaunch{state: state}}, nil)
			result := run(t, device, launchAction(mode))
			if reason, carried := recordReason(result); !result.Success || !claims(result) || !carried || reason != "" {
				t.Errorf("%s launch from state %d: %q, %+v, record %v, %q", mode, state, result.ErrorMessage, result.ClientMetrics, carried, reason)
			}
		}
	}
}

// An answered "not running" stays the reason through checks that get no
// answer, until the script opens another app.
func TestIOSNotRunningReasonStays(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{states: []int{appStateNotRunning}}}}
	device := startShop(t, fake, nil)
	run(t, device, snap())
	refuse := func(on bool) {
		fake.mu.Lock()
		fake.xcui.app.oddRefusal = on
		fake.mu.Unlock()
	}
	for name, unanswered := range map[string]func(){
		"no answer": func() { refuse(true) },
		"unknown":   func() { refuse(false); setStates(fake, 0) },
	} {
		unanswered()
		result := run(t, device, snap())
		if _, carried := recordReason(result); carried || !strings.Contains(device.record.CrashWatchReason, shopApp+" was not seen running") {
			t.Fatalf("%s: record sent %v, %q", name, carried, device.record.CrashWatchReason)
		}
	}
	refuse(true)
	result := run(t, device, protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": mapsApp}})
	if reason, _ := recordReason(result); !strings.Contains(reason, "gave no state for the app "+mapsApp) {
		t.Fatalf("another app: %q", reason)
	}
}

// One odd refusal from a server that has answered for the app's state ends
// nothing: the next check asks again, and a stop still counts.
func TestIOSOddRefusalKeepsTheCount(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	refuse := func(on bool) {
		fake.mu.Lock()
		fake.xcui.app.unknown = on
		fake.mu.Unlock()
	}
	refuse(true)
	if result := run(t, device, snap()); !result.Success || !claims(result) || device.crash.stateRefused || device.record.CrashWatchReason != "" {
		t.Fatalf("refused once: %q, %+v, %q", result.ErrorMessage, result.ClientMetrics, device.record.CrashWatchReason)
	}
	refuse(false)
	setStates(fake, appStateNotRunning)
	if result := run(t, device, snap()); !isCrash(result) || !claims(result) || result.ClientMetrics.Device.AppCrashes != 1 {
		t.Fatalf("stopped: %q, %+v", result.ErrorMessage, result.ClientMetrics)
	}
	// A new session's server may be another one.
	refuse(true)
	device.markSessionLost(errWDAStopped)
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !device.crash.stateRefused || device.crash.detects() {
		t.Fatal("the new session's refusal does not count")
	}
}

// The reason why nothing shows a stop outlives the apps the script opens.
func TestIOSRefusedStateReasonStays(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{app: fakeIOSApp{unknown: true}}}
	device := startShop(t, fake, nil)
	run(t, device, snap())
	result := run(t, device, protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": mapsApp}})
	reason, carried := recordReason(result)
	if !carried || device.record.CrashWatchApp != mapsApp || !strings.Contains(reason, "queryAppState") || claims(result) {
		t.Fatalf("record %+v, %q", device.record, reason)
	}
}

// An iOS session on another driver is checked, and marked, as one on
// XCUITest, but no log is read there for the reason.
func TestIOSSessionOnAnotherDriver(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "FlutterIntegration", "appium:bundleId": shopApp}, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, snap()); !claims(result) || !result.ClientMetrics.Device.NoHangWatch {
		t.Fatalf("%+v", result.ClientMetrics)
	}
	setStates(fake, appStateNotRunning)
	if result := run(t, device, snap()); !isCrash(result) || result.ClientMetrics.Device.AppCrashes != 1 || stopNote(t, result) != stopNotAsked || logReads(fake) != 0 {
		t.Fatalf("%q, %+v, %d log reads", result.ErrorMessage, result.ClientMetrics, logReads(fake))
	}
}

// An Android package left in the capabilities names no iOS app: the bundle
// id, or config.appium.app.id, is launched, watched and reported.
func TestIOSIgnoresAnAndroidPackage(t *testing.T) {
	appID := map[string]any{"appium_app": map[string]any{"id": shopApp}}
	for name, test := range map[string]struct{ capabilities, config map[string]any }{
		"bundle id":  {map[string]any{"platformName": "iOS", "appium:appPackage": contactsPackage, "appium:bundleId": shopApp}, nil},
		"in options": {map[string]any{"platformName": "iOS", "appium:options": map[string]any{"appPackage": contactsPackage, "bundleId": shopApp}}, nil},
		"app id":     {map[string]any{"platformName": "iOS", "appPackage": contactsPackage}, appID},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{}
			device, err := startAppiumWith(t, fake, test.capabilities, test.config)
			if err != nil {
				t.Fatal(err)
			}
			if asked := fake.xcui.app.asked; len(asked) != 1 || asked[0] != shopApp {
				t.Fatalf("asked about %v", asked)
			}
			action := launchAction(LaunchCold)
			if watched, launched, app := device.crash.app, device.launchBundle(&action), device.record.AppID; watched != shopApp || launched != shopApp || app != shopApp {
				t.Fatalf("watches %q, launches %q, reports %q", watched, launched, app)
			}
		})
	}
	device, err := startAppiumWith(t, &fakeAppium{}, map[string]any{"platformName": "Android", "appium:appPackage": contactsPackage, "appium:bundleId": shopApp}, appID)
	if err != nil {
		t.Fatal(err)
	}
	action := launchAction(LaunchCold)
	if device.crash.app != contactsPackage || device.launchBundle(&action) != contactsPackage {
		t.Fatalf("Android watches %q, launches %q", device.crash.app, device.launchBundle(&action))
	}
}

func TestExecutedAppControl(t *testing.T) {
	simctl := func(command string, args ...any) map[string]any {
		return map[string]any{"script": "mobile: simctl", "args": map[string]any{"command": command, "args": args}}
	}
	for name, test := range map[string]struct {
		params map[string]any
		want   appControl
		bundle string
	}{
		"tab":             {map[string]any{"script": "mobile:\tkillApp", "args": map[string]any{"bundleId": shopApp}}, appCloses, shopApp},
		"home button":     {map[string]any{"script": "mobile: pressButton", "args": map[string]any{"name": "home"}}, appHides, ""},
		"volume button":   {map[string]any{"script": "mobile: pressButton", "args": map[string]any{"name": "volumeup"}}, appUntouched, ""},
		"open a url":      {simctl("openurl", "shop://cart"), appOpens, ""},
		"deep link":       {map[string]any{"script": "mobile: deepLink", "args": map[string]any{"url": "shop://cart"}}, appOpens, ""},
		"away for 5 s":    {map[string]any{"script": "mobile: backgroundApp", "args": map[string]any{"seconds": float64(5)}}, appOpens, ""},
		"away":            {map[string]any{"script": "mobile: backgroundApp"}, appHides, ""},
		"uninstall":       {simctl("uninstall", shopApp), appCloses, shopApp},
		"permission":      {simctl("privacy", "revoke", "photos", shopApp), appCloses, shopApp},
		"all permissions": {simctl("privacy", "reset", "all"), appCloses, ""},
		"status bar":      {simctl("status_bar", "clear"), appUntouched, ""},
		"no command":      {map[string]any{"script": "mobile: simctl"}, appUntouched, ""},
		"another script":  {map[string]any{"script": "terminateApp"}, appUntouched, ""},
	} {
		if got, bundle := executedAppControl(&protocol.Action{Type: "appium_execute", Params: test.params}); got != test.want || bundle != test.bundle {
			t.Errorf("%s: %v %q", name, got, bundle)
		}
	}
}

// Opening an iOS session does not ask for the app in front (8.7 s once in
// the lab).
func TestIOSSessionDoesNotAskForTheAppInFront(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:app": "/apps/shop.ipa"}, launchStepsConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.executed) != 0 || device.openedApp != "" {
		t.Fatalf("executed %v, opened app %q", fake.executed, device.openedApp)
	}
	if result := run(t, device, launchAction("cold")); result.Success || !strings.Contains(result.ErrorMessage, "appium:bundleId (iOS)") {
		t.Fatalf("launch: %q", result.ErrorMessage)
	}
}

// Android sessions are asked nothing new and claim nothing new.
func TestAndroidSessionGetsNoStateCheck(t *testing.T) {
	fake := &fakeAppium{appStates: []float64{appStateNotRunning}}
	device, err := startAppiumWith(t, fake, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []protocol.Action{tap(nil), wait("Gone", 400*time.Millisecond), snap()} {
		if result := run(t, device, action); isCrash(result) || appNote(result) != nil {
			t.Fatalf("%s: %q", action.Type, result.ErrorMessage)
		} else if metrics := result.ClientMetrics; metrics != nil && metrics.Device != nil && metrics.Device.NoHangWatch {
			t.Fatalf("%+v", metrics.Device)
		}
	}
	if fake.appStateRead != 0 || device.crash.crashes != 0 || logReads(fake) != 0 {
		t.Fatalf("%d state reads, %d crashes, %d syslog reads", fake.appStateRead, device.crash.crashes, logReads(fake))
	}
}

// No step of an Android session sends a command only XCUITest has.
func TestAndroidSessionGetsNoIOSCommand(t *testing.T) {
	fake := &fakeAppium{launch: &fakeLaunch{state: appStateForeground, current: contactsPackage}, logBatches: [][]logEntry{nil, logFixture(t, "android_logcat_crash.json")}}
	capabilities := contactsCapabilities(false)
	capabilities["appium:settings[accessibilityDeadline]"] = 5.0
	device, err := startAppiumWith(t, fake, capabilities, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	device.launchStateLimit = 100 * time.Millisecond
	app := map[string]any{"bundle_id": contactsPackage}
	crashed := false
	for _, action := range []protocol.Action{
		tap(nil), snap(), tap(map[string]any{"ready": "Results"}), wait("Gone", 400*time.Millisecond),
		{Type: "appium_terminate_app", Params: app}, {Type: "appium_activate_app", Params: app},
		{Type: "appium_execute", Params: map[string]any{"script": "mobile: terminateApp", "args": map[string]any{"appId": contactsPackage}}},
		launchAction("cold"), launchAction("warm"),
	} {
		if err := device.BeginIteration(context.Background()); err != nil {
			t.Fatal(err)
		}
		crashed = isCrash(run(t, device, action)) || crashed
	}
	device.FlushDeviceSamples()
	if !crashed || device.crash.crashes != 1 || logReads(fake) != 0 {
		t.Fatalf("crash found %v, %d counted, %d syslog reads", crashed, device.crash.crashes, logReads(fake))
	}
	allowed := append([]string{"mobile: shell"}, fakeLaunchScripts...)
	for _, script := range fake.xcui.scripts {
		if !slices.Contains(allowed, script) {
			t.Errorf("an Android session was sent %s", script)
		}
	}
	if slices.ContainsFunc(fake.commands, func(command string) bool { return strings.Contains(command, "queryAppState") }) || !slices.Contains(fake.xcui.scripts, "mobile: terminateApp") {
		t.Fatalf("commands %v, scripts %v", fake.commands, fake.xcui.scripts)
	}
	if fake.capabilities["appium:settings[accessibilityDeadline]"] != 5.0 || slices.ContainsFunc(fake.commands, func(command string) bool {
		return strings.HasPrefix(command, "POST") && strings.Contains(command, "settings")
	}) {
		t.Fatalf("capabilities %v, commands %v", fake.capabilities, fake.commands)
	}
}

// An Android launch still needs the app's state.
func TestAndroidLaunchWithoutAStateFails(t *testing.T) {
	device, err := startAppiumWith(t, &fakeAppium{}, contactsCapabilities(false), noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, launchAction("cold")); result.Success || !strings.Contains(result.ErrorMessage, "read the state of "+contactsPackage) {
		t.Fatalf("%q", result.ErrorMessage)
	}
}

// An app that dies in a pause is counted when the next step would open, close
// or hide it, which would hide the stop. One the script closed or hid is none.
func TestIOSCrashInAPauseIsCountedBeforeAnAppStep(t *testing.T) {
	execute := func(script string, args map[string]any) protocol.Action {
		return protocol.Action{Name: script, Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
	}
	launch := func(mode string) protocol.Action {
		return protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": mode}}
	}
	byBundle := func(kind, app string) protocol.Action {
		return protocol.Action{Name: kind, Type: kind, Params: map[string]any{"bundle_id": app}}
	}
	for name, next := range map[string]protocol.Action{
		"warm launch":        launch(LaunchWarm),
		"cold launch":        launch(LaunchCold),
		"activate":           byBundle("appium_activate_app", shopApp),
		"activate another":   byBundle("appium_activate_app", mapsApp),
		"terminate":          byBundle("appium_terminate_app", shopApp),
		"Home button":        execute("mobile: pressButton", map[string]any{"name": "home"}),
		"background":         execute("mobile: backgroundApp", map[string]any{"seconds": float64(-1)}),
		"execute, terminate": execute("mobile: terminateApp", map[string]any{"bundleId": shopApp}),
	} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		run(t, device, snap())
		fake.mu.Lock()
		fake.xcui.app.crashedAt = time.Now().Add(-time.Second)
		fake.mu.Unlock()
		result := run(t, device, next)
		if !isCrash(result) || !strings.Contains(result.ErrorMessage, "before the step began") || device.crash.crashes != 1 {
			t.Errorf("%s: %d crashes, step %v %q", name, device.crash.crashes, result.Success, result.ErrorMessage)
		}
	}
	for name, first := range map[string]protocol.Action{
		"terminated by the script": byBundle("appium_terminate_app", shopApp),
		"hidden by the script":     execute("mobile: pressButton", map[string]any{"name": "home"}),
	} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		run(t, device, snap())
		if first.Type == "appium_execute" {
			// Behind the Home screen.
			setStates(fake, appStateBackground)
		}
		if result := run(t, device, first); !result.Success {
			t.Fatalf("%s: %q", name, result.ErrorMessage)
		}
		// The closed or hidden app ends; the activate starts it again.
		setStates(fake)
		fake.mu.Lock()
		fake.xcui.app.crashedAt = time.Now().Add(-time.Second)
		fake.mu.Unlock()
		if result := run(t, device, byBundle("appium_activate_app", shopApp)); !result.Success || device.crash.crashes != 0 {
			t.Errorf("%s: %d crashes, %q", name, device.crash.crashes, result.ErrorMessage)
		}
	}
}
