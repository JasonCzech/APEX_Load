package appium

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	shopPID = 54548
	// freezeLimit is the limit these tests ask for, in seconds: short, so
	// that a freeze is.
	freezeLimit = 0.3
	freezeTime  = 300 * time.Millisecond

	freezeOn     = "accessibilityDeadline=0.3"
	freezeOff    = "accessibilityDeadline=0"
	freezeReason = "app_not_responding: " + shopApp + " stopped responding: it did not become idle for a look at its screen within 0.3 s (frozen, or busy without a pause)"
)

// fakeFreeze is an app whose main thread can stand still, and how
// WebDriverAgent looks at it: without a limit a look waits until the app is
// back. With one it is refused after the limit, and for as long as the limit
// after that every look is refused at once. A lookup hides the refusal.
type fakeFreeze struct {
	// until is when the app is back. onTap, onActivate and onMobile freeze it
	// for that long with the next tap, activation or other mobile: command;
	// a tap waits for the end while the idle waits are on.
	until                       time.Time
	onTap, onActivate, onMobile time.Duration
	// quick is how many checks fail at once although the app is fine;
	// quickAfterTap makes the first one after the next tap do it.
	quick         int
	quickAfterTap bool
	// refusedAt is the last refusal that was no memory of an older one.
	refusedAt time.Time
	// pid is the process a refusal names (0: the app's), infoPID and infoApp
	// what mobile: activeAppInfo answers (none: the app); noInfo fails it.
	pid, infoPID int
	infoApp      string
	noInfo       bool
	infoAsks     int
	// closeHold is how long closing the app takes while it is frozen.
	closeHold time.Duration
	// refused counts the refused looks, blind the taps on a frozen app.
	refused, blind int
	// limitAtOpening are the limits that were on as the app was opened.
	limitAtOpening []float64
}

func (z *fakeFreeze) frozen() bool { return time.Now().Before(z.until) }

func (f *fakeAppium) answerFreeze(path, script string, body map[string]any, reply func(int, any)) bool {
	x, z := &f.xcui, &f.xcui.freeze
	limit := time.Duration(x.waits[freezeSetting] * float64(time.Second))
	switch {
	case path == "/session":
		if _, known := x.waits[freezeSetting]; known {
			x.waits[freezeSetting], x.copies = 0, nil
		}
		return false
	case script == "mobile: activeAppInfo":
		z.infoAsks++
		if z.noInfo {
			reply(500, map[string]any{"error": "unknown error", "message": "no active app"})
			return true
		}
		pid, app := z.infoPID, z.infoApp
		if pid == 0 {
			pid = shopPID
		}
		if app == "" {
			app = shopApp
		}
		reply(200, map[string]any{"pid": pid, "bundleId": app, "name": "", "processArguments": map[string]any{}})
		return true
	case script == "mobile: activateApp", script == "mobile: launchApp":
		z.limitAtOpening = append(z.limitAtOpening, x.waits[freezeSetting])
		z.until, z.onActivate = time.Now().Add(z.onActivate), 0
		return false
	case script == "mobile: terminateApp":
		if z.frozen() {
			time.Sleep(z.closeHold)
			z.until = time.Time{}
		}
		return false
	case script == "mobile: scroll" && z.onMobile > 0:
		z.until, z.onMobile = time.Now().Add(z.onMobile), 0
	}
	lookup := path == "/session/s1/element"
	if !lookup && !strings.HasPrefix(path, "/session/s1/element/") && path != "/session/s1/source" && script != "mobile: source" && script != "mobile: scroll" {
		return false
	}
	refuse := func() bool {
		z.refused++
		if lookup {
			reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
			return true
		}
		pid := z.pid
		if pid == 0 {
			pid = shopPID
		}
		reply(404, map[string]any{"error": "stale element reference", "message": fmt.Sprintf("The application with process identifier %d did not confirm its main run loop is responsive within %.1f second(s) and is likely in an unresponsive state. Consider resolving the issue", pid, limit.Seconds())})
		return true
	}
	switch {
	case limit == 0:
		time.Sleep(time.Until(z.until))
	case time.Since(z.refusedAt) < limit:
		return refuse()
	case z.quick > 0:
		z.quick, z.refusedAt = z.quick-1, time.Now()
		return refuse()
	case time.Until(z.until) > limit:
		time.Sleep(limit)
		z.refusedAt = time.Now()
		return refuse()
	default:
		time.Sleep(time.Until(z.until))
	}
	if strings.HasSuffix(path, "/click") && z.quickAfterTap {
		z.quick, z.quickAfterTap = 1, false
	}
	if strings.HasSuffix(path, "/click") && z.onTap > 0 {
		z.until, z.onTap = time.Now().Add(z.onTap), 0
		if x.waits[idleWaitSetting] > 0 {
			time.Sleep(time.Until(z.until))
		}
	}
	return false
}

// onFreeze changes the fake's app between two steps.
func (f *fakeAppium) onFreeze(change func(*fakeFreeze)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.xcui.freeze)
}

func freezeWaits() map[string]float64 {
	waits := noXCUIWaits()
	waits[freezeSetting] = 0
	return waits
}

// startFreezeShop opens a session whose script asks for the freeze check.
func startFreezeShop(t *testing.T, fake *fakeAppium, extra map[string]any) *Appium {
	t.Helper()
	if fake.xcui.waits == nil {
		fake.xcui.waits = freezeWaits()
	}
	config := map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)}
	for key, value := range extra {
		config[key] = value
	}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp, "appium:settings[accessibilityDeadline]": freezeLimit}, config)
	if err != nil {
		t.Fatal(err)
	}
	device.freeze.wait = 2 * time.Second
	return device
}

// freezeWrites are the writes of the limit the server got, in order.
func freezeWrites(fake *fakeAppium) []string {
	return slices.DeleteFunc(settingsWrites(fake), func(write string) bool { return !strings.HasPrefix(write, freezeSetting) })
}

func isFreeze(result *protocol.Result) bool {
	return !result.Success && strings.HasPrefix(result.ErrorMessage, protocol.AppNotRespondingPrefix)
}

func noHangWatch(result *protocol.Result) bool {
	return result.ClientMetrics != nil && result.ClientMetrics.Device != nil && result.ClientMetrics.Device.NoHangWatch
}

func stepMark(result *protocol.Result, mark string) bool {
	return protocol.DeviceStepMark(result.ProtocolEvidence, mark)
}

func ready(timeout time.Duration) protocol.Action {
	return tap(map[string]any{"ready": "Results", "timeout_ms": float64(timeout.Milliseconds())})
}

func mobile(script string, args map[string]any) protocol.Action {
	return protocol.Action{Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
}

// A script that does not ask for the check gets the commands it always got,
// also from a server that knows the limit, and its zero stays not measured.
func TestWithoutTheCapabilityNothingChanges(t *testing.T) {
	var before []string
	for _, waits := range []map[string]float64{noXCUIWaits(), freezeWaits()} {
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: waits}}
		device := startShop(t, fake, nil)
		for i, action := range []protocol.Action{tap(nil), ready(time.Second), wait("Search", time.Second), activateShop, terminateShop, wait("Gone", 300*time.Millisecond)} {
			if i == 4 {
				setStates(fake, appStateNotRunning)
			}
			if result := run(t, device, action); result.ClientMetrics != nil && result.ClientMetrics.Device != nil && result.ClientMetrics.Device.CrashWatch && !noHangWatch(result) {
				t.Fatalf("%s: %+v", action.Type, result.ClientMetrics.Device)
			}
		}
		if flushed := device.FlushDeviceSamples(); flushed != nil && flushed.CrashWatch && !flushed.NoHangWatch {
			t.Fatalf("flushed %+v", flushed)
		}
		if writes := freezeWrites(fake); len(writes) != 0 || fake.xcui.freeze.infoAsks != 0 {
			t.Fatalf("writes %v, %d questions about the app in front", writes, fake.xcui.freeze.infoAsks)
		}
		if _, sent := fake.capabilities["appium:settings[accessibilityDeadline]"]; sent {
			t.Fatalf("capabilities %v", fake.capabilities)
		}
		// How often a wait looks follows the clock; what it sends does not.
		commands := slices.Compact(slices.Clone(fake.commands))
		if before != nil && !slices.Equal(commands, before) {
			t.Fatalf("commands\n%v\nwere\n%v", commands, before)
		}
		before = commands
	}
}

func TestCapabilityFormsAndOffValues(t *testing.T) {
	bracket, bare := "appium:settings[accessibilityDeadline]", "settings[accessibilityDeadline]"
	for name, test := range map[string]struct {
		settings map[string]any
		want     time.Duration
	}{
		"prefixed":            {map[string]any{bracket: 5.0}, 5 * time.Second},
		"bare":                {map[string]any{bare: 5.0}, 5 * time.Second},
		"prefixed map":        {map[string]any{"appium:settings": map[string]any{freezeSetting: 5.0}}, 5 * time.Second},
		"bare map":            {map[string]any{"settings": map[string]any{freezeSetting: 5.0}}, 5 * time.Second},
		"a number as text":    {map[string]any{bracket: " 2.5 "}, 2500 * time.Millisecond},
		"bracket before map":  {map[string]any{"appium:settings": map[string]any{freezeSetting: 7.0}, bracket: 5.0}, 5 * time.Second},
		"none":                {nil, 0},
		"zero":                {map[string]any{bracket: 0.0}, 0},
		"zero before the map": {map[string]any{"appium:settings": map[string]any{freezeSetting: 7.0}, bracket: 0.0}, 0},
		"negative":            {map[string]any{bracket: -1.0}, 0},
		"text":                {map[string]any{bracket: "on"}, 0},
		"a switch":            {map[string]any{bracket: true}, 0},
		"not a number":        {map[string]any{bracket: "NaN"}, 0},
		"endless":             {map[string]any{bracket: "Inf"}, 0},
	} {
		capabilities := map[string]any{"platformName": "iOS", "appium:bundleId": shopApp}
		for key, value := range test.settings {
			capabilities[key] = value
		}
		fake := &fakeAppium{xcui: fakeXCUITest{waits: freezeWaits()}}
		device, err := startAppiumWith(t, fake, capabilities, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := device.driver.looks.limit; got != test.want || device.freeze.usable != (test.want > 0) {
			t.Errorf("%s: limit %s, usable %v, want %s", name, got, device.freeze.usable, test.want)
		}
	}
}

// The server is not asked for the limit: the session would open the app with
// it, and its settings would then list it whether it knows it or not. The
// script's other settings go along, and its own maps stay as they were.
func TestCapabilityIsNotSentToTheServer(t *testing.T) {
	inner := map[string]any{freezeSetting: 5.0, "snapshotMaxDepth": 60.0}
	capabilities := map[string]any{"platformName": "iOS", "appium:bundleId": shopApp, "appium:settings": inner,
		"settings": map[string]any{freezeSetting: 5.0}, "settings[accessibilityDeadline]": 5.0, "appium:settings[accessibilityDeadline]": 5.0}
	fake := &fakeAppium{xcui: fakeXCUITest{waits: freezeWaits()}}
	if _, err := startAppiumWith(t, fake, capabilities, nil); err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(fake.capabilities)
	if strings.Contains(string(sent), freezeSetting) || !strings.Contains(string(sent), `"appium:settings":{"snapshotMaxDepth":60}`) || strings.Contains(string(sent), `"settings"`) {
		t.Fatalf("sent %s", sent)
	}
	if len(inner) != 2 || len(capabilities) != 6 {
		t.Fatalf("the script's capabilities are now %v", capabilities)
	}
}

// Every way a step can meet a frozen app ends it early, as not responding.
func TestFrozenAppIsNotResponding(t *testing.T) {
	const lasting = 6 * time.Second
	for name, test := range map[string]struct {
		action protocol.Action
		freeze func(*fakeFreeze)
		// notSent: the app was frozen before the step's command.
		notSent bool
	}{
		"ready":  {ready(20 * time.Second), func(z *fakeFreeze) { z.onTap = lasting }, false},
		"stable": {tap(map[string]any{"timeout_ms": 20000.0}), func(z *fakeFreeze) { z.onTap = lasting }, false},
		"wait":   {wait("Search", 20*time.Second), func(z *fakeFreeze) { z.until = time.Now().Add(lasting) }, true},
		"text": {protocol.Action{Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "9 results", "timeout_ms": 20000.0}},
			func(z *fakeFreeze) { z.until = time.Now().Add(lasting) }, true},
		"execute":      {mobile("mobile: scroll", map[string]any{"direction": "down"}), func(z *fakeFreeze) { z.onMobile = lasting }, true},
		"already":      {ready(20 * time.Second), func(z *fakeFreeze) { z.until = time.Now().Add(lasting) }, true},
		"already, any": {tap(nil), func(z *fakeFreeze) { z.until = time.Now().Add(lasting) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2, readyAfter: 1_000_000}
			device := startFreezeShop(t, fake, nil)
			if first := run(t, device, wait("Search", time.Second)); !first.Success || noHangWatch(first) {
				t.Fatalf("first: %q, %+v", first.ErrorMessage, first.ClientMetrics)
			}
			fake.onFreeze(test.freeze)
			result, wall := timedRun(t, device, test.action)
			if result.ErrorMessage != freezeReason || !result.NotRetryable || wall > 5*time.Second {
				t.Fatalf("after %s: %q", wall, result.ErrorMessage)
			}
			excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
			if excerpt["kind"] != crashKindNotResponding || excerpt["source"] != crashSourceAppState || excerpt["app"] != shopApp {
				t.Fatalf("excerpt %v", excerpt)
			}
			if device.crash.notResponding != 1 || device.crash.crashes != 0 || result.ClientMetrics.Device.AppNotResponding != 1 || stepUIMs(result) != nil {
				t.Fatalf("%d not responding, %d crashes, %v", device.crash.notResponding, device.crash.crashes, result.ProtocolEvidence)
			}
			if tapped := fake.taps > 0; tapped == test.notSent || result.DeviceTransition != tapped {
				t.Fatalf("%d taps, transition %v", fake.taps, result.DeviceTransition)
			}
		})
	}
}

// A wait that ends before the app answered is explained by one read after it.
func TestCutOffWaitFindsFreezeAfterTheStep(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(5 * time.Second) })
	result := run(t, device, wait("Search", 200*time.Millisecond))
	if !strings.HasPrefix(result.ErrorMessage, freezeReason+"; the step's own error: timeout:") || device.crash.notResponding != 1 {
		t.Fatalf("%q", result.ErrorMessage)
	}
	if result.Duration > 400*time.Millisecond || result.ExcludedTime < 50*time.Millisecond {
		t.Fatalf("duration %s, excluded %s", result.Duration, result.ExcludedTime)
	}
}

// A backend that is only slow gives good reads: the step passes with its
// time, and nothing is left to wait for.
func TestSlowScreenWithGoodReadsKeepsItsTime(t *testing.T) {
	fake := &fakeAppium{looks: 2, readyAfter: 40}
	device := startFreezeShop(t, fake, nil)
	result := run(t, device, ready(10*time.Second))
	if !result.Success || stepUIMs(result) == nil || stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) || !result.DeviceTransition {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	// One read before the limit went on, and at least one in the wait.
	if fake.xcui.leanReads < 2 || device.crash.notResponding != 0 || device.driver.looks.now().needsLook {
		t.Fatalf("%d reads, %d not responding", fake.xcui.leanReads, device.crash.notResponding)
	}
	missing := run(t, device, wait("Gone", 700*time.Millisecond))
	if missing.Success || isFreeze(missing) || !strings.HasPrefix(missing.ErrorMessage, "timeout: no element matched") || stepMark(missing, protocol.DeviceStepNoAnswerKey) {
		t.Fatalf("%q", missing.ErrorMessage)
	}
}

// An app that is back before the limit ends answers the look: the step
// passes with the time the user waited.
func TestShortBlockKeepsItsTime(t *testing.T) {
	const block = freezeTime * 2 / 3
	fake := &fakeAppium{looks: 2, readyAfter: 1, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: block}}}
	device := startFreezeShop(t, fake, nil)
	result := run(t, device, ready(5*time.Second))
	if ms, _ := stepUIMs(result).(float64); !result.Success || ms < milliseconds(block)*0.9 || ms > milliseconds(block)+150 {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if fake.xcui.freeze.refused != 0 || device.crash.notResponding != 0 {
		t.Fatalf("%d refused, %d not responding", fake.xcui.freeze.refused, device.crash.notResponding)
	}
}

// A check that fails at once hides a healthy app for as long as the limit.
// The step passes, but the misses may have been false: it has no UI time.
func TestQuickAlarmLeavesNoTime(t *testing.T) {
	for name, action := range map[string]protocol.Action{"ready": ready(5 * time.Second), "stable": tap(nil)} {
		fake := &fakeAppium{looks: 2, readyAfter: 1}
		device := startFreezeShop(t, fake, nil)
		run(t, device, wait("Search", time.Second))
		fake.onFreeze(func(z *fakeFreeze) { z.quickAfterTap = true })
		result := run(t, device, action)
		if !result.Success || device.crash.notResponding != 0 || fake.xcui.freeze.refused == 0 {
			t.Fatalf("%s: %q, %d refused", name, result.ErrorMessage, fake.xcui.freeze.refused)
		}
		if stepUIMs(result) != nil || !stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) || stepMark(result, protocol.DeviceStepReadyBeforeTapKey) || result.DeviceTransition {
			t.Fatalf("%s: transition %v, %v", name, result.DeviceTransition, result.ProtocolEvidence)
		}
	}
	// A wait says so too, and keeps its text.
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	device.ios.due = time.Time{}
	fake.onFreeze(func(z *fakeFreeze) { z.quick = 1 })
	if result := run(t, device, wait("Search", 5*time.Second)); !result.Success || result.ResponseBody != "3 results" || !stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if next := run(t, device, wait("Search", time.Second)); !next.Success || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
		t.Fatalf("next: %q, %v", next.ErrorMessage, next.ProtocolEvidence)
	}
}

// A refusal that made no event still holds the next step until the app
// answers a look, so its element is not missed.
func TestFreezeTextWithoutEventHoldsNextStep(t *testing.T) {
	fake := &fakeAppium{looks: 2, readyAfter: 0}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.quick = 1 })
	first := run(t, device, mobile("mobile: scroll", map[string]any{"direction": "down"}))
	if first.Success || isFreeze(first) || first.ErrorMessage != notIdleText {
		t.Fatalf("%q", first.ErrorMessage)
	}
	next := run(t, device, wait("Search", 2*time.Second))
	if !next.Success || next.ExcludedTime < freezeTime/2 || next.Duration > freezeTime/2 || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
		t.Fatalf("%q in %s, excluded %s, %v", next.ErrorMessage, next.Duration, next.ExcludedTime, next.ProtocolEvidence)
	}
}

func refusedError(quick bool) error {
	return fmt.Errorf("wrapped: %w", &webdriverError{status: 404, code: "stale element reference", message: notIdleText, masked: notIdleText, refused: &refusedLook{pid: shopPID, waited: !quick}})
}

// The text comes with the code of a stale element and the status of an
// unknown command. It is neither, nor a lost session.
func TestFreezeTextIsNotRetried(t *testing.T) {
	ctx := context.Background()
	for _, code := range []string{"stale element reference", "no such element", "unknown error", "error"} {
		for _, status := range []int{404, 500} {
			for _, quick := range []bool{false, true} {
				err := &webdriverError{status: status, code: code, message: notIdleText, masked: notIdleText, refused: &refusedLook{waited: !quick}}
				if err.Is(errStaleElement) || err.Is(errNoSuchElement) || unknownCommand(err) || isSessionGone(err) || err.deviceUnreachable() || err.appNotRunning() || wdaUnreachable(err) {
					t.Errorf("%s (%d) is taken for something else", code, status)
				}
			}
		}
	}
	if frozen := refusedError(false); !appFrozen(frozen) || elementNotReady(frozen) || transientObservation(ctx, frozen) {
		t.Error("a freeze is tried again")
	}
	if quick := refusedError(true); !lookRefused(quick) || appFrozen(quick) || !elementNotReady(quick) || !transientObservation(ctx, quick) {
		t.Error("a refusal that came at once is not tried again")
	}
}

// A tap on a frozen app is not sent: it would land once the app is back.
func TestTapIsNotSentToAFrozenApp(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	// The element is found just before the app freezes.
	action := tap(nil)
	timing := stepTiming{ctx: context.Background(), action: &action, mode: SettleStable}
	device.step = &timing
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(5 * time.Second) })
	sent := false
	err := device.command(func() error { sent = true; return nil })
	device.step = nil
	if !appFrozen(err) || sent || !timing.sent.IsZero() {
		t.Fatalf("%v, sent %v", err, sent)
	}
}

// A refused read shows that the server knows the lean one.
func TestFreezeDoesNotSwitchToFullReads(t *testing.T) {
	for _, quick := range []bool{false, true} {
		fake := &fakeAppium{looks: 2}
		device := startFreezeShop(t, fake, nil)
		run(t, device, wait("Search", time.Second))
		device.xcui.leanRead = false
		full := fake.xcui.fullReads
		if _, err := device.fallBackToFullRead(context.Background(), refusedError(quick)); !lookRefused(err) || device.xcui.fullRead || fake.xcui.fullReads != full {
			t.Fatalf("%v, full reads %v", err, device.xcui.fullRead)
		}
	}
}

// The app's process id is in the server's text, and nowhere in a result.
func TestFreezeTextHasNoPid(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: 3 * time.Second}}}
	device := startFreezeShop(t, fake, nil)
	results := []*protocol.Result{run(t, device, ready(5*time.Second)), run(t, device, tap(nil))}
	fake.onFreeze(func(z *fakeFreeze) { z.quick, z.pid = 1, shopPID+1 })
	results = append(results, run(t, device, mobile("mobile: scroll", nil)))
	raw, err := json.Marshal([]any{results, device.record, device.FlushDeviceSamples()})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "not_responding") || strings.Contains(string(raw), "5454") || strings.Contains(string(raw), "run loop") {
		t.Fatalf("%s", raw)
	}
}

// An app that takes long to start is not frozen, however it is opened: the
// limit is off meanwhile, and goes on again after a look was answered.
func TestSlowStartIsNoFreeze(t *testing.T) {
	const slow = 900 * time.Millisecond
	t.Run("session", func(t *testing.T) {
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{until: time.Now().Add(slow)}}}
		device := startFreezeShop(t, fake, nil)
		if result := run(t, device, wait("Search", 5*time.Second)); !result.Success || device.crash.notResponding != 0 {
			t.Fatalf("%q", result.ErrorMessage)
		}
		if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn}) {
			t.Fatalf("writes %v", writes)
		}
	})
	for name, action := range map[string]protocol.Action{
		"launch": launchAction("warm"), "activate": activateShop,
		"execute": mobile("mobile: activateApp", map[string]any{"bundleId": shopApp}),
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}}
			device := startFreezeShop(t, fake, nil)
			run(t, device, wait("Search", time.Second))
			fake.onFreeze(func(z *fakeFreeze) { z.onActivate = slow })
			opened := run(t, device, action)
			next := run(t, device, wait("Search", 5*time.Second))
			if !opened.Success || !next.Success || device.crash.notResponding != 0 || !slices.Equal(fake.xcui.freeze.limitAtOpening, []float64{0}) {
				t.Fatalf("%q, then %q, limits %v", opened.ErrorMessage, next.ErrorMessage, fake.xcui.freeze.limitAtOpening)
			}
			if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff, freezeOn}) || device.ios.pid != shopPID {
				t.Fatalf("writes %v", writes)
			}
		})
	}
	t.Run("relaunch", func(t *testing.T) {
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true}}}
		device := startFreezeShop(t, fake, nil)
		if result := run(t, device, tap(nil)); !isCrash(result) {
			t.Fatalf("%q", result.ErrorMessage)
		}
		fake.onFreeze(func(z *fakeFreeze) { z.onActivate = slow })
		result := run(t, device, wait("Search", 5*time.Second))
		if !result.Success || result.ProtocolEvidence[DeviceRelaunchEvidence] == nil || device.crash.notResponding != 0 || !slices.Equal(fake.xcui.freeze.limitAtOpening, []float64{0}) {
			t.Fatalf("%q, limits %v", result.ErrorMessage, fake.xcui.freeze.limitAtOpening)
		}
		if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff, freezeOn}) {
			t.Fatalf("writes %v", writes)
		}
	})
}

// An app that never comes up answers no look, so the limit never goes on:
// no event, and no zero either.
func TestLaunchThatFreezesForeverClaimsNoZero(t *testing.T) {
	fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateNotRunning}, xcui: fakeXCUITest{freeze: fakeFreeze{onActivate: 4 * time.Second}}}
	device := startFreezeShop(t, fake, nil)
	launch := launchAction("cold")
	launch.Params["timeout_ms"] = 300.0
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	result, err := device.Execute(ctx, &launch)
	if err != nil || result.Success || isFreeze(result) || len(freezeWrites(fake)) != 0 {
		t.Fatalf("%v, %q, writes %v", err, result.ErrorMessage, freezeWrites(fake))
	}
	flushed := device.FlushDeviceSamples()
	if flushed == nil || flushed.CrashWatch && !flushed.NoHangWatch || flushed.AppNotResponding != 0 {
		t.Fatalf("flushed %+v", flushed)
	}
}

// An app that stopped is a crash only, also when a look was refused before.
func TestStoppedAppIsNotAlsoFrozen(t *testing.T) {
	fake := &fakeAppium{looks: 2, readyAfter: 1, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: time.Minute}}}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	action := ready(time.Second)
	device.ios.due = time.Now().Add(time.Hour)
	setStates(fake, appStateNotRunning)
	if result := run(t, device, action); !isCrash(result) || strings.Contains(result.ErrorMessage, "not_responding") || device.crash.crashes != 1 || device.crash.notResponding != 0 {
		t.Fatalf("%q, %d crashes, %d not responding", result.ErrorMessage, device.crash.crashes, device.crash.notResponding)
	}
}

// A refusal for an app behind another one is no freeze of the app in front.
func TestAppBehindIsNotFrozen(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.onMobile = 2 * time.Second })
	setStates(fake, appStateBackground)
	result := run(t, device, mobile("mobile: scroll", nil))
	if result.Success || isFreeze(result) || appNote(result) != AppLeftFront || device.crash.notResponding != 0 || device.freeze.unproven {
		t.Fatalf("%q, note %v", result.ErrorMessage, appNote(result))
	}
}

// A refusal that names another process, or an app whose process is not
// known, is no event. The step fails, and no zero is claimed any more.
func TestAnotherProcessIsNotTheApp(t *testing.T) {
	for name, set := range map[string]func(*fakeFreeze){
		"another process":  func(z *fakeFreeze) { z.pid = 777 },
		"another app":      func(z *fakeFreeze) { z.infoApp = mapsApp },
		"no answer":        func(z *fakeFreeze) { z.noInfo = true },
		"process unknown":  func(z *fakeFreeze) { z.infoPID = 1 },
		"a freeze of ours": func(*fakeFreeze) {},
	} {
		fake := &fakeAppium{looks: 2}
		set(&fake.xcui.freeze)
		device := startFreezeShop(t, fake, nil)
		run(t, device, wait("Search", time.Second))
		fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(2 * time.Second) })
		result := run(t, device, wait("Search", 5*time.Second))
		ours := name == "a freeze of ours"
		if isFreeze(result) != ours || device.crash.notResponding > 0 != ours || device.crash.announcedNoHang == ours {
			t.Errorf("%s: %q, no zero %v", name, result.ErrorMessage, device.crash.announcedNoHang)
		}
		// Once as the limit goes on, or before each step while it cannot.
		if asks, known := fake.xcui.freeze.infoAsks, device.ios.pid != 0; known && asks != 1 || asks > 2 {
			t.Errorf("%s: the process was asked for %d times", name, asks)
		}
	}
}

// An app that ended in the background and that something else started again
// is a new process: the freeze and the process id of the old one are over.
func TestAnAppStartedAgainIsANewProcess(t *testing.T) {
	now := time.Now()
	for state, kept := range map[int]bool{appStateNotRunning: false, appStateBackground: true} {
		app := &iosApp{name: shopApp, state: state, answered: true, pid: 1, frozenAt: now}
		if _, err := app.note(appStateForeground, now, now); err != nil || app.pid != 0 != kept || app.frozenAt.IsZero() == kept {
			t.Errorf("after state %d: pid %d, frozen %v, %v", state, app.pid, app.frozenAt, err)
		}
	}
}

func TestDeadWDAIsNotAFreeze(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{app: fakeIOSApp{wdaDies: true}}}
	device := startFreezeShop(t, fake, nil)
	result := run(t, device, ready(10*time.Second))
	if result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) || device.crash.notResponding != 0 {
		t.Fatalf("%q, %d not responding", result.ErrorMessage, device.crash.notResponding)
	}
}

// The device did answer: that the app is frozen.
func TestFreezeIsNotNoAnswer(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	action := wait("Search", 200*time.Millisecond)
	result := &protocol.Result{ProtocolEvidence: map[string]any{}}
	mergeStepEvidence(result, protocol.DeviceStepNoAnswerKey, true)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(2 * time.Second) })
	own := fmt.Errorf("%s no element", timeoutPrefix)
	err, check := device.checkCrashes(context.Background(), &action, result, own, own, nil)
	if !check.found || !strings.HasPrefix(err.Error(), freezeReason) || stepMark(result, protocol.DeviceStepNoAnswerKey) {
		t.Fatalf("%v, %v", err, result.ProtocolEvidence)
	}
}

// The step after a freeze waits until the app answers, outside its own time,
// and finds the app as it was: nothing opens or closes it.
func TestNextStepWaitsForTheThaw(t *testing.T) {
	fake := &fakeAppium{looks: 2, readyAfter: 1, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: 1500 * time.Millisecond}}}
	device := startFreezeShop(t, fake, nil)
	if result := run(t, device, ready(5*time.Second)); !isFreeze(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(freezeTime * 3 / 2) })
	next := run(t, device, wait("Search", time.Second))
	if !next.Success || next.Duration > 200*time.Millisecond || next.ExcludedTime < freezeTime || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
		t.Fatalf("%q in %s, excluded %s", next.ErrorMessage, next.Duration, next.ExcludedTime)
	}
	if device.crash.notResponding != 1 || len(fake.executed) != 0 || next.ProtocolEvidence[DeviceRelaunchEvidence] != nil {
		t.Fatalf("%d not responding, commands %v", device.crash.notResponding, fake.executed)
	}
	// A freeze after that is a new one.
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(2 * time.Second) })
	if again := run(t, device, wait("Search", 5*time.Second)); !isFreeze(again) || device.crash.notResponding != 2 {
		t.Fatalf("again: %q, %d not responding", again.ErrorMessage, device.crash.notResponding)
	}
}

// A freeze that lasts is waited for once and counted once; every step in it
// fails as not responding, and APEX does not close the app.
func TestLastingFreezeWaitsAndCountsOnce(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	device.freeze.wait = 1500 * time.Millisecond
	var excluded []time.Duration
	for range 4 {
		result := run(t, device, wait("Search", 5*time.Second))
		if !strings.HasPrefix(result.ErrorMessage, freezeReason) || result.ProtocolEvidence[DeviceCrashEvidence] == nil {
			t.Fatalf("%q", result.ErrorMessage)
		}
		excluded = append(excluded, result.ExcludedTime)
	}
	if excluded[1] < time.Second || excluded[2] > 900*time.Millisecond || excluded[3] > 900*time.Millisecond {
		t.Fatalf("excluded %v", excluded)
	}
	if device.crash.notResponding != 1 || len(fake.executed) != 0 {
		t.Fatalf("%d not responding, commands %v", device.crash.notResponding, fake.executed)
	}
}

// An app that is ended while it is frozen is a crash of its own, named by
// the step that waited for it, and started again.
func TestFrozenAppThatIsKilledIsAlsoCounted(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	if result := run(t, device, wait("Search", 5*time.Second)); !isFreeze(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	fake.mu.Lock()
	fake.xcui.app.crashedAt = time.Now()
	fake.xcui.freeze.until = time.Time{}
	fake.mu.Unlock()
	logged(fake, 0, boardExit(shopApp, segvExit))
	result := run(t, device, wait("Search", time.Second))
	if !isCrash(result) || !strings.HasSuffix(result.ErrorMessage, "SIGSEGV (it used memory it may not use) (detected before the step began)") || result.ProtocolEvidence[DeviceRelaunchEvidence] == nil {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if device.crash.notResponding != 1 || device.crash.crashes != 1 || activated(fake) != 1 {
		t.Fatalf("%d not responding, %d crashes, %d activations", device.crash.notResponding, device.crash.crashes, activated(fake))
	}
}

// Closing a frozen app takes longer than a command may, and is no part of
// the launch time. A run that stops does not wait for it.
func TestClosingAFrozenAppHasMoreTime(t *testing.T) {
	frozen := func(t *testing.T) (*fakeAppium, *Appium) {
		fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}, xcui: fakeXCUITest{freeze: fakeFreeze{closeHold: time.Second}}}
		device := startFreezeShop(t, fake, nil)
		run(t, device, wait("Search", time.Second))
		fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
		if result := run(t, device, wait("Search", 5*time.Second)); !isFreeze(result) {
			t.Fatalf("%q", result.ErrorMessage)
		}
		return fake, device
	}
	launch, other := launchAction("cold"), terminateShop
	other.Params = map[string]any{"bundle_id": mapsApp}
	warm := launchAction("warm")
	fake, device := frozen(t)
	for name, test := range map[string]struct {
		action protocol.Action
		want   bool
	}{"cold launch": {launch, true}, "terminate": {terminateShop, true}, "another app": {other, false}, "warm launch": {warm, false}, "tap": {tap(nil), false}} {
		if got := device.closesFrozenApp(&test.action); got != test.want {
			t.Errorf("%s closes the frozen app: %v", name, got)
		}
	}
	result := run(t, device, launch)
	if !result.Success || result.Duration > 500*time.Millisecond || result.ExcludedTime < time.Second || result.DeviceLaunch != LaunchCold {
		t.Fatalf("%q in %s, excluded %s, %v", result.ErrorMessage, result.Duration, result.ExcludedTime, result.ProtocolEvidence)
	}
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff}) || device.closesFrozenApp(&launch) {
		t.Fatalf("writes %v", writes)
	}
	if next := run(t, device, wait("Search", time.Second)); !next.Success || device.crash.notResponding != 1 || device.crash.crashes != 0 {
		t.Fatalf("next: %q", next.ErrorMessage)
	}
	_, device = frozen(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := device.Execute(ctx, &terminateShop); err != nil || time.Since(started) > 2*time.Second {
		t.Fatalf("%v after %s", err, time.Since(started))
	}
}

// A run that stops ends the wait for a frozen app at once.
func TestStopEndsTheWaitForAFrozenApp(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	run(t, device, wait("Search", 5*time.Second))
	device.freeze.wait = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	action := wait("Search", 30*time.Second)
	if _, err := device.Execute(ctx, &action); err != nil || time.Since(started) > 2*time.Second || device.freeze.unproven {
		t.Fatalf("%v after %s", err, time.Since(started))
	}
}

// The zero of a session counts once a look was answered with the limit on.
func TestZeroNeedsAnAnsweredLook(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	if first := run(t, device, snap()); !first.ClientMetrics.Device.CrashWatch || noHangWatch(first) {
		t.Fatalf("%+v", first.ClientMetrics.Device)
	}
	if flushed := device.FlushDeviceSamples(); flushed == nil || !flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
	fake = &fakeAppium{looks: 2}
	device = startFreezeShop(t, fake, nil)
	if first := run(t, device, wait("Search", time.Second)); !first.ClientMetrics.Device.CrashWatch || noHangWatch(first) {
		t.Fatalf("%+v", first.ClientMetrics.Device)
	}
	if flushed := device.FlushDeviceSamples(); flushed != nil && flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
}

// The first step of a session opens the app with the limit off. That alone
// says nothing about the session's zero.
func TestFirstStepDoesNotSpoilTheClaim(t *testing.T) {
	fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateNotRunning}}
	device := startFreezeShop(t, fake, nil)
	for _, action := range []protocol.Action{launchAction("cold"), wait("Search", time.Second), ready(time.Second), terminateShop} {
		if result := run(t, device, action); !result.Success || noHangWatch(result) {
			t.Fatalf("%s: %q, %+v", action.Type, result.ErrorMessage, result.ClientMetrics)
		}
	}
	if flushed := device.FlushDeviceSamples(); flushed != nil && flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
}

func TestZeroIsNotClaimedWhen(t *testing.T) {
	for name, test := range map[string]struct {
		fake  fakeXCUITest
		extra map[string]any
		limit time.Duration
		act   func(*Appium, *fakeAppium)
	}{
		"old driver":     {fake: fakeXCUITest{waits: noXCUIWaits()}},
		"no settings":    {fake: fakeXCUITest{waits: map[string]float64{}}},
		"failed write":   {fake: fakeXCUITest{waits: freezeWaits(), failSettings: 1}},
		"not taken":      {fake: fakeXCUITest{waits: freezeWaits(), settingRefused: freezeSetting}},
		"longer limit":   {limit: maxProvenFreezeLimit + time.Second},
		"screenshots":    {extra: map[string]any{"appium_timing_probe": ProbeScreenshot}},
		"process hidden": {fake: fakeXCUITest{freeze: fakeFreeze{noInfo: true}}},
		"held tap":       {fake: fakeXCUITest{waits: map[string]float64{idleWaitSetting: 10, freezeSetting: 0}, freeze: fakeFreeze{onTap: 2 * freezeTime}}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{looks: 2, xcui: test.fake}
			device := startFreezeShop(t, fake, test.extra)
			if test.limit > 0 {
				device.driver.looks.limit = test.limit
			}
			run(t, device, wait("Search", time.Second))
			result := run(t, device, tap(map[string]any{"settle": "none"}))
			if !result.Success || !device.crash.announcedNoHang {
				t.Fatalf("%q, a zero is claimed", result.ErrorMessage)
			}
		})
	}
	// A failed write is followed by 0 and by no further try.
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits(), loseSettings: 1}}
	device := startFreezeShop(t, fake, nil)
	for range 3 {
		run(t, device, wait("Search", time.Second))
	}
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff}) || fake.xcui.waits[freezeSetting] != 0 {
		t.Fatalf("writes %v, limit %v", writes, fake.xcui.waits[freezeSetting])
	}
	// Once withdrawn, a new session of the virtual user does not claim it.
	device.markSessionLost(fmt.Errorf("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, wait("Search", time.Second)); !device.freeze.usable || !device.driver.looks.now().on || !noHangWatch(result) {
		t.Fatalf("usable %v, %+v", device.freeze.usable, result.ClientMetrics)
	}
}

// A new session's limit is off, whatever the last one's was.
func TestNewSessionSwitchesTheLimitOnAgain(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	run(t, device, wait("Search", time.Second))
	device.markSessionLost(fmt.Errorf("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, wait("Search", time.Second))
	if writes := freezeWrites(fake); !result.Success || noHangWatch(result) || !slices.Equal(writes, []string{freezeOn, freezeOn}) || fake.xcui.waits[freezeSetting] != freezeLimit {
		t.Fatalf("%q, writes %v, %+v", result.ErrorMessage, writes, result.ClientMetrics)
	}
}

// On a device cloud the capability goes to the server as it is written, and
// APEX sends nothing of its own.
func TestCloudIOSKeepsTheCapabilityAndGetsNoLogRead(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	previous := lookupProvider
	t.Cleanup(func() { lookupProvider = previous })
	lookupProvider = func(string) (deviceprovider.Provider, error) { return cloudNamed{generic}, nil }
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	if first := run(t, device, wait("Search", time.Second)); !first.Success || !noHangWatch(first) {
		t.Fatalf("%q, %+v", first.ErrorMessage, first.ClientMetrics)
	}
	setStates(fake, appStateNotRunning)
	stopped := run(t, device, snap())
	if note := stopNote(t, stopped); note != stopNotAsked || logReads(fake) != 0 {
		t.Fatalf("%q after %d reads", note, logReads(fake))
	}
	if fake.capabilities["appium:settings[accessibilityDeadline]"] != freezeLimit || len(freezeWrites(fake)) != 0 || fake.xcui.freeze.infoAsks != 0 {
		t.Fatalf("capabilities %v, writes %v", fake.capabilities, freezeWrites(fake))
	}
}
