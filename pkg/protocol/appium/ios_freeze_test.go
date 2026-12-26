package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	shopPID = 54548
	// askedLimit is the limit the scripts of these tests ask for, in seconds,
	// and freezeTime the one the check then works with: short, so that a
	// freeze is. Where a refusal has to be quick, a test sets a longer one.
	askedLimit = 5.0
	freezeTime = 300 * time.Millisecond

	freezeOn     = "accessibilityDeadline=0.3"
	freezeOff    = "accessibilityDeadline=0"
	freezeNoMore = "accessibilityDeadline=-1"
	freezeReason = "app_not_responding: " + shopApp + " stopped responding: it did not become idle for a look at its screen within 0.3 s (frozen, or busy without a pause)"
)

// fakeFreeze is an app whose main thread can stand still, and how
// WebDriverAgent looks at it: without a limit a look waits until the app is
// back. With one it is refused after the limit, and for as long as the limit
// after that every look is refused without asking the app. A lookup hides the
// refusal.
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
	// refusalHold is how long a refusal takes that asks no app (2 s in
	// WebDriverAgent, which tries again for that long).
	refusalHold time.Duration
	// failLooks is how many of the check's own looks fail without a refusal,
	// as a read can while the screen changes; onLook is called with each.
	failLooks int
	onLook    func()
	// serverLimit is the limit a new session has, in seconds: that of a
	// server started with one.
	serverLimit float64
	// refusedAt is the last refusal that was no memory of an older one.
	refusedAt time.Time
	// pid is the process a refusal names (0: the app's), infoPID and infoApp
	// what mobile: activeAppInfo answers (none: the app); noInfo fails it.
	// reopenPID is what it answers once the app was opened or sent away.
	pid, infoPID, reopenPID int
	infoApp                 string
	noInfo                  bool
	infoAsks                int
	// closeHold is how long closing the app takes while it is frozen. With
	// givenUp it is answered with true and leaves the app frozen.
	closeHold time.Duration
	givenUp   bool
	// realDevice takes mobile: killApp, any other mobile: simctl, whose last
	// arguments are kept. killHold is how long a kill takes; killFails lets it
	// fail. One that works is over killLag after its answer, at diesAt.
	realDevice, killFails bool
	killHold, killLag     time.Duration
	diesAt                time.Time
	simctl                string
	// other is the app in front when that is not the shop: it runs, and looks
	// at it are answered.
	other string
	// refused counts the refused looks, blind the taps on a frozen app.
	refused, blind int
	// limitAtOpening are the limits that were on as the app was opened.
	limitAtOpening []float64
}

func (z *fakeFreeze) reopen() {
	if z.reopenPID != 0 {
		z.infoPID, z.reopenPID = z.reopenPID, 0
	}
}

func (z *fakeFreeze) frozen() bool { return time.Now().Before(z.until) }

func (f *fakeAppium) answerFreeze(path, script string, body map[string]any, reply func(int, any)) bool {
	x, z := &f.xcui, &f.xcui.freeze
	limit := time.Duration(x.waits[freezeSetting] * float64(time.Second))
	bundle := ""
	if args, _ := body["args"].([]any); len(args) == 1 {
		named, _ := args[0].(map[string]any)
		bundle, _ = named["bundleId"].(string)
	}
	if !z.diesAt.IsZero() && time.Now().After(z.diesAt) {
		z.until, z.diesAt, f.launch.state = time.Time{}, time.Time{}, appStateNotRunning
	}
	switch {
	case script == "mobile: queryAppState" && z.other != "" && bundle == z.other:
		reply(200, appStateForeground)
		return true
	case path == "/session":
		if _, known := x.waits[freezeSetting]; known {
			x.waits[freezeSetting], x.copies = z.serverLimit, nil
			if z.serverLimit > 0 {
				x.copies = map[string]float64{freezeSetting: z.serverLimit}
			}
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
			if z.other != "" {
				pid, app = shopPID+1, z.other
			}
		}
		reply(200, map[string]any{"pid": pid, "bundleId": app, "name": "", "processArguments": map[string]any{}})
		return true
	case script == "mobile: backgroundApp":
		z.reopen()
		return false
	case script == "mobile: activateApp", script == "mobile: launchApp":
		z.reopen()
		z.limitAtOpening = append(z.limitAtOpening, x.waits[freezeSetting])
		if z.other = ""; bundle == mapsApp {
			z.other = bundle
			return false
		}
		z.until, z.onActivate = time.Now().Add(z.onActivate), 0
		return false
	case (script == "mobile: killApp" || script == "mobile: simctl") && f.launch != nil:
		f.launch.scripts = append(f.launch.scripts, script)
		kills := script == "mobile: killApp"
		if !kills {
			sent, _ := json.Marshal(body["args"].([]any)[0])
			z.simctl = string(sent)
		}
		if kills != z.realDevice {
			message := "Killing app can only be performed on a real device"
			if !kills {
				message = "simctl command can only be performed on a simulator"
			}
			reply(500, map[string]any{"error": "unknown error", "message": message})
			return true
		}
		time.Sleep(z.killHold)
		works := !z.killFails && (z.frozen() || f.launch.state != appStateNotRunning)
		if works && z.killLag > 0 {
			z.diesAt = time.Now().Add(z.killLag)
		} else if works {
			z.until, f.launch.state = time.Time{}, appStateNotRunning
		}
		switch {
		case kills:
			reply(200, works)
		case works:
			reply(200, map[string]any{"stdout": "", "stderr": "", "code": 0})
		default:
			reply(500, map[string]any{"error": "unknown error", "message": "Command 'xcrun simctl terminate' exited with code 3"})
		}
		return true
	case script == "mobile: terminateApp":
		if f.launch != nil && f.launch.state == appStateNotRunning {
			f.launch.scripts = append(f.launch.scripts, script)
			reply(200, false)
			return true
		}
		if z.frozen() {
			time.Sleep(z.closeHold)
			if !z.givenUp {
				z.until = time.Time{}
			}
		}
		return false
	case script == "mobile: scroll" && z.onMobile > 0:
		z.until, z.onMobile = time.Now().Add(z.onMobile), 0
	}
	lookup := path == "/session/s1/element"
	if !lookup && !strings.HasPrefix(path, "/session/s1/element/") && path != "/session/s1/source" && script != "mobile: source" && script != "mobile: scroll" {
		return false
	}
	if args, _ := body["args"].([]any); script == "mobile: source" && len(args) == 1 && args[0].(map[string]any)["format"] == "json" {
		if z.onLook != nil {
			z.onLook()
		}
		if z.failLooks > 0 {
			z.failLooks--
			reply(404, map[string]any{"error": "stale element reference", "message": "The previously found element is not present in the current view anymore"})
			return true
		}
	}
	if z.other != "" {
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
	if limit > 0 && time.Since(z.refusedAt) < limit {
		time.Sleep(z.refusalHold)
		if time.Since(z.refusedAt) < limit {
			return refuse()
		}
	}
	switch {
	case limit <= 0:
		time.Sleep(time.Until(z.until))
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
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp, "appium:settings[accessibilityDeadline]": askedLimit}, config)
	if err != nil {
		t.Fatal(err)
	}
	device.freeze.wait = 2 * time.Second
	if device.wantsFreezeCheck() {
		device.driver.looks.limit = freezeTime
	}
	return device
}

// checked switches the check on, as before a tap that is timed to its next
// screen, and runs a wait.
func checked(t *testing.T, device *Appium) *protocol.Result {
	t.Helper()
	action := tap(nil)
	device.busy.Lock()
	device.watchFreezes(context.Background(), &action)
	device.busy.Unlock()
	return run(t, device, wait("Search", time.Second))
}

// reasonAt is freezeReason with another limit.
func reasonAt(limit string) string { return strings.Replace(freezeReason, "0.3 s", limit, 1) }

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
		fake.onFreeze(func(z *fakeFreeze) { z.infoAsks = 0 }) // The session asks once as it opens.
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
		"a number as text":    {map[string]any{bracket: " 5.5 "}, 5500 * time.Millisecond},
		"bracket before map":  {map[string]any{"appium:settings": map[string]any{freezeSetting: 7.0}, bracket: 5.0}, 5 * time.Second},
		"the shortest":        {map[string]any{bracket: 5.0}, 5 * time.Second},
		"too short":           {map[string]any{bracket: 4.9}, 0},
		"the longest":         {map[string]any{bracket: 600.0}, maxElementTimeout},
		"too long":            {map[string]any{bracket: 601.0}, 0},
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
	const lasting = time.Hour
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
			// A look on a busy machine must not take as long as the limit.
			device.driver.looks.limit = time.Second
			if first := checked(t, device); !first.Success || noHangWatch(first) {
				t.Fatalf("first: %q, %+v", first.ErrorMessage, first.ClientMetrics)
			}
			fake.onFreeze(test.freeze)
			result, wall := timedRun(t, device, test.action)
			if result.ErrorMessage != reasonAt("1 s") || !result.NotRetryable || wall > 15*time.Second {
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
	device.driver.looks.limit = time.Second
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	result := run(t, device, wait("Search", 200*time.Millisecond))
	if !strings.HasPrefix(result.ErrorMessage, reasonAt("1 s")+"; the step's own error: timeout:") || device.crash.notResponding != 1 {
		t.Fatalf("%q", result.ErrorMessage)
	}
	if result.Duration >= time.Second || result.ExcludedTime < 50*time.Millisecond {
		t.Fatalf("duration %s, excluded %s", result.Duration, result.ExcludedTime)
	}
}

// A wait a little longer than the limit has its first lookup hidden and its
// last one cut off. The freeze counts from the first.
func TestWaitALittleLongerThanTheLimitFindsTheFreeze(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{refusalHold: freezeTime}}}
	device := startFreezeShop(t, fake, nil)
	device.driver.looks.limit = 2 * time.Second
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	result := run(t, device, wait("Search", 2500*time.Millisecond))
	if !strings.HasPrefix(result.ErrorMessage, reasonAt("2 s")+"; the step's own error: timeout:") || device.crash.notResponding != 1 {
		t.Fatalf("%q", result.ErrorMessage)
	}
}

// What a row of answers says, with the times of the lab: a lookup of a
// frozen app misses after 5.04 s, a refusal without waiting takes 2 s.
func TestLookLogFollowsARowOfAnswers(t *testing.T) {
	const find, source, scroll = "/session/s1/element", "/session/s1/source", "/session/s1/execute/sync"
	missed := &webdriverError{status: 404, code: "no such element"}
	refused := func() error { return &webdriverError{refused: &refusedLook{pid: shopPID}} }
	type answer struct {
		path       string
		sent, back float64
		err        error
	}
	slow := answer{find, 0, 5.04, missed}
	state := func(change func(*lookState)) lookState {
		s := lookState{on: true}
		change(&s)
		return s
	}
	on, off := state(func(*lookState) {}), lookState{}
	waits := state(func(s *lookState) { s.mayWait = true })
	opening, offWaits := lookState{exempt: true, mayWait: true}, lookState{mayWait: true}
	closing := state(func(s *lookState) { s.exempt, s.mayWait = true, true })
	for name, test := range map[string]struct {
		state   lookState
		answers []answer
		// waited: the last answer is a refusal that shows a freeze. refusals
		// and blocked are what the log holds at the end.
		waited   bool
		refusals int
		blocked  bool
	}{
		"cut off after a slow miss":      {on, []answer{slow, {source, 5.06, 5.53, context.DeadlineExceeded}, {find, 5.55, 6, context.DeadlineExceeded}, {source, 7.4, 9.4, refused()}}, true, 1, false},
		"answered in between":            {on, []answer{slow, {source, 5.06, 5.13, nil}, {find, 5.55, 6, context.DeadlineExceeded}, {source, 7.4, 9.4, refused()}}, false, 1, false},
		"long after the slow miss":       {on, []answer{slow, {source, 10.1, 12.1, refused()}}, false, 1, false},
		"a slow miss, then an answer":    {on, []answer{slow, {source, 5.06, 5.13, nil}}, false, 0, false},
		"a slow miss, answered too late": {on, []answer{slow, {find, 5.3, 5.6, missed}, {source, 8.5, 10.1, nil}}, false, 1, true},
		"a slow command, no lookup":      {on, []answer{{scroll, 0, 5.04, missed}, {source, 12, 12.1, nil}}, false, 0, false},
		// A healthy app whose every lookup is slow: the second one would have
		// been refused too, as it was sent soon enough.
		"slow lookups, one hit":       {on, []answer{{find, 0, 4.6, missed}, {find, 4.95, 9.55, nil}}, false, 0, false},
		"slow lookups, idle waits on": {waits, []answer{{find, 0, 4.6, missed}, {find, 4.95, 9.55, nil}}, false, 0, false},
		// The second lookup may have waited 2 s before it asked the app.
		"idle waits on, sent later": {waits, []answer{slow, {find, 6.3, 10.2, nil}}, false, 1, true},
		// A refusal by XPath is about 2 s older than its miss.
		"by XPath, answered later":          {on, []answer{{find, 0, 7.04, missed}, {source, 9.5, 10.1, nil}}, false, 1, true},
		"by XPath, idle wait before it":     {on, []answer{{find, 0, 9.08, missed}, {source, 11.4, 12.1, nil}}, false, 1, true},
		"by XPath, answered at once":        {on, []answer{{find, 0, 9.08, missed}, {source, 9.1, 9.2, nil}}, false, 0, false},
		"by XPath, idle waits on, answered": {waits, []answer{{find, 0, 7.5, missed}, {source, 7.52, 7.6, nil}}, false, 0, false},
		// Without the limit a look waits until the app is back.
		"unchecked, held, found":     {off, []answer{{find, 0, 8.3, nil}}, false, 0, true},
		"unchecked, held, missed":    {off, []answer{{find, 0, 8.3, missed}}, false, 0, true},
		"unchecked, held, cut off":   {off, []answer{{find, 0, 8.3, context.DeadlineExceeded}}, false, 0, true},
		"unchecked, held over two":   {off, []answer{{find, 0, 3, context.DeadlineExceeded}, {source, 3.1, 7, nil}}, false, 0, true},
		"unchecked, answers":         {off, []answer{{find, 0, 3, missed}, {find, 3.1, 6, missed}, {find, 6.1, 9, nil}}, false, 0, false},
		"unchecked, answers again":   {off, []answer{{find, 0, 0.1, context.DeadlineExceeded}, {find, 0.2, 0.3, missed}, {find, 4.7, 4.8, missed}}, false, 0, false},
		"the app opens":              {opening, []answer{{find, 0, 8.3, nil}, {scroll, 9, 15, nil}}, false, 0, false},
		"unchecked, the tap is held": {offWaits, []answer{{scroll, 0, 8.3, nil}}, false, 0, true},
		"checked, the tap is held":   {waits, []answer{{scroll, 0, 8.3, nil}}, false, 0, true},
		"a frozen app is closed":     {closing, []answer{{scroll, 0, 76, nil}}, false, 0, true},
	} {
		log := lookLog{watched: true, limit: 5 * time.Second, state: test.state}
		started := time.Now()
		at := func(seconds float64) time.Time { return started.Add(time.Duration(seconds * float64(time.Second))) }
		var last error
		for _, a := range test.answers {
			last = a.err
			log.note(a.path, nil, at(a.sent), at(a.back), !errorIsDeadline(a.err), a.err)
		}
		if state := log.now(); appFrozen(last) != test.waited || state.refusals != test.refusals || state.blocked != test.blocked {
			t.Errorf("%s: a freeze %v, %d refusals, blocked %v", name, appFrozen(last), state.refusals, state.blocked)
		}
	}
}

func errorIsDeadline(err error) bool { return errors.Is(err, context.DeadlineExceeded) }

// The check's own look does not wait for a still screen, as an XML read does,
// so a wait on a moving screen is not made longer.
func TestLooksOfTheCheckDoNotWaitForAStillScreen(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{moving: true, waits: map[string]float64{idleWaitSetting: 10, "animationCoolOffTimeout": 2, freezeSetting: 0}}}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	device.ios.due = time.Time{}
	fake.looks = -10
	result := run(t, device, wait("Search", 20*time.Second))
	if !result.Success || fake.xcui.jsonReads < 2 || fake.xcui.leanReads+fake.xcui.fullReads != 0 {
		t.Fatalf("%q in %s, %d looks, %d and %d reads", result.ErrorMessage, result.Duration, fake.xcui.jsonReads, fake.xcui.leanReads, fake.xcui.fullReads)
	}
	// A look that a refusal cannot reach in time is not sent.
	looks := fake.xcui.jsonReads
	device.ios.due = time.Time{}
	ctx, cancel := context.WithTimeout(context.Background(), 2*minWaitLook-100*time.Millisecond)
	defer cancel()
	if err := device.lookDuringWait(ctx); err != nil || fake.xcui.jsonReads != looks {
		t.Fatalf("%v, %d looks", err, fake.xcui.jsonReads-looks)
	}
	// With the limit on the next check comes soon enough to be refused.
	device.driver.looks.limit = 5 * time.Second
	for took, want := range map[time.Duration]time.Duration{70 * time.Millisecond: appStateEvery, 2 * time.Second: 3 * time.Second} {
		if got := device.betweenAppChecks(took); got != want {
			t.Errorf("after a check of %s the next comes in %s, want %s", took, got, want)
		}
	}
}

// A backend that is only slow gives good reads: the step passes with its
// time, and nothing is left to wait for.
func TestSlowScreenWithGoodReadsKeepsItsTime(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, readyAfter: 40}
	device := startFreezeShop(t, fake, nil)
	result := run(t, device, ready(10*time.Second))
	if !result.Success || stepUIMs(result) == nil || stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) || !result.DeviceTransition {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	// One read before the limit went on, and at least one in the wait.
	if fake.xcui.jsonReads < 2 || device.crash.notResponding != 0 || device.driver.looks.now().needsLook {
		t.Fatalf("%d looks, %d not responding", fake.xcui.jsonReads, device.crash.notResponding)
	}
	missing := run(t, device, wait("Gone", 700*time.Millisecond))
	if missing.Success || isFreeze(missing) || !strings.HasPrefix(missing.ErrorMessage, "timeout: no element matched") || stepMark(missing, protocol.DeviceStepNoAnswerKey) {
		t.Fatalf("%q", missing.ErrorMessage)
	}
}

// An app that is back before the limit ends answers the look: the step
// passes with the time the user waited.
func TestShortBlockKeepsItsTime(t *testing.T) {
	const block, limit = time.Second, 2 * time.Second
	fake := &fakeAppium{looks: 2, readyAfter: 2, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: block}}}
	device := startFreezeShop(t, fake, nil)
	device.driver.looks.limit = limit
	result := run(t, device, ready(5*time.Second))
	if ms, _ := stepUIMs(result).(float64); !result.Success || ms < milliseconds(block)*0.9 || ms > milliseconds(limit) {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if fake.xcui.freeze.refused != 0 || device.crash.notResponding != 0 {
		t.Fatalf("%d refused, %d not responding", fake.xcui.freeze.refused, device.crash.notResponding)
	}
}

// A check that fails at once hides a healthy app for as long as the limit.
// The step passes, but the misses may have been false: it has no UI time.
func TestQuickAlarmLeavesNoTime(t *testing.T) {
	t.Parallel()
	for name, action := range map[string]protocol.Action{"ready": ready(5 * time.Second), "stable": tap(nil)} {
		fake := &fakeAppium{looks: 2, readyAfter: 2}
		device := startFreezeShop(t, fake, nil)
		device.driver.looks.limit = time.Second
		checked(t, device)
		fake.onFreeze(func(z *fakeFreeze) { z.quickAfterTap = true })
		result := run(t, device, action)
		if !result.Success || device.crash.notResponding != 0 || fake.xcui.freeze.refused == 0 {
			t.Fatalf("%s: %q, %d refused", name, result.ErrorMessage, fake.xcui.freeze.refused)
		}
		if stepUIMs(result) != nil || !stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) || stepMark(result, protocol.DeviceStepReadyBeforeTapKey) || result.DeviceTransition {
			t.Fatalf("%s: transition %v, %v", name, result.DeviceTransition, result.ProtocolEvidence)
		}
	}
	// So do the steps whose time holds the look for their element. A wait
	// keeps its text.
	for _, action := range []protocol.Action{wait("Search", 20*time.Second), tap(map[string]any{"settle": "none", "timeout_ms": 20000.0}), typing(20 * time.Second)} {
		fake := &fakeAppium{looks: 2}
		device := startFreezeShop(t, fake, nil)
		device.driver.looks.limit = time.Second
		checked(t, device)
		device.ios.due = time.Time{}
		fake.onFreeze(func(z *fakeFreeze) { z.quick = 1 })
		if result := run(t, device, action); !result.Success || action.Type == "appium_wait" && result.ResponseBody != "3 results" || !stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) {
			t.Fatalf("%s: %q, %v", action.Type, result.ErrorMessage, result.ProtocolEvidence)
		}
		if next := run(t, device, action); !next.Success || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
			t.Fatalf("next %s: %q, %v", action.Type, next.ErrorMessage, next.ProtocolEvidence)
		}
	}
}

func typing(timeout time.Duration) protocol.Action {
	return protocol.Action{Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"timeout_ms": float64(timeout.Milliseconds())}}
}

// A refusal that made no event still holds the next step until the app
// answers a look, so its element is not missed. The zero is withdrawn: it is
// open what the refusal meant.
func TestFreezeTextWithoutEventHoldsNextStep(t *testing.T) {
	const limit = time.Second
	fake := &fakeAppium{looks: 2, readyAfter: 0}
	device := startFreezeShop(t, fake, nil)
	device.driver.looks.limit = limit
	if last := checked(t, device); noHangWatch(last) {
		t.Fatalf("%+v", last.ClientMetrics.Device)
	}
	fake.onFreeze(func(z *fakeFreeze) { z.quick = 1 })
	first := run(t, device, mobile("mobile: scroll", map[string]any{"direction": "down"}))
	if first.Success || isFreeze(first) || first.ErrorMessage != notIdleText || !noHangWatch(first) {
		t.Fatalf("%q", first.ErrorMessage)
	}
	next := run(t, device, wait("Search", 2*time.Second))
	if !next.Success || next.ExcludedTime < limit/2 || next.Duration > limit/2 || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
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
	checked(t, device)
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
		checked(t, device)
		device.xcui.leanRead = false
		full := fake.xcui.fullReads
		if _, err := device.fallBackToFullRead(context.Background(), refusedError(quick)); !lookRefused(err) || device.xcui.fullRead || fake.xcui.fullReads != full {
			t.Fatalf("%v, full reads %v", err, device.xcui.fullRead)
		}
	}
}

// The app's process id is in the server's text, and nowhere in a result.
func TestFreezeTextHasNoPid(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: 3 * time.Second}}}
	device := startFreezeShop(t, fake, nil)
	results := []*protocol.Result{run(t, device, ready(5*time.Second)), run(t, device, tap(nil))}
	fake.onFreeze(func(z *fakeFreeze) { z.quick, z.pid = 1, shopPID+1 })
	results = append(results, run(t, device, mobile("mobile: scroll", nil)))
	for _, result := range results {
		result.DependencyTarget = "" // the test server's port
	}
	raw, err := json.Marshal([]any{results, device.record, device.FlushDeviceSamples()})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "not_responding") || holdsNumber(string(raw), "5454[89]") || strings.Contains(string(raw), "run loop") {
		t.Fatalf("%s", raw)
	}
}

// An app that takes long to start is not frozen, however it is opened: the
// limit is off meanwhile. A step that is timed from the look for its element
// on has all of the time the user saw, as without the check, also when it is
// not the first one: only a step that is timed from its command switches the
// check on.
func TestSlowStartIsNoFreeze(t *testing.T) {
	const slow, enough = 4 * time.Second, 30 * time.Second
	loads := func(t *testing.T, fake *fakeAppium, device *Appium, action protocol.Action, writes ...string) *protocol.Result {
		t.Helper()
		result := run(t, device, action)
		fake.mu.Lock()
		back := fake.xcui.freeze.until
		fake.mu.Unlock()
		if left := back.Sub(result.StartTime); !result.Success || left < 500*time.Millisecond || result.Duration < left || result.ExcludedTime > left && result.ProtocolEvidence[DeviceRelaunchEvidence] == nil {
			t.Fatalf("%s: %q in %s, excluded %s, the app was loading for %s", action.Type, result.ErrorMessage, result.Duration, result.ExcludedTime, left)
		}
		if got := freezeWrites(fake); !slices.Equal(got, writes) {
			t.Fatalf("writes %v, want %v", got, writes)
		}
		return result
	}
	// thenChecks runs a tap that switches the check on, and a wait after it
	// that is checked.
	thenChecks := func(t *testing.T, fake *fakeAppium, device *Appium, writes ...string) {
		t.Helper()
		for _, action := range []protocol.Action{tap(nil), wait("Search", enough)} {
			if result := run(t, device, action); !result.Success {
				t.Fatalf("%q", result.ErrorMessage)
			}
		}
		if got := freezeWrites(fake); !slices.Equal(got, append(writes, freezeOn)) || device.ios.pid != shopPID || device.crash.notResponding != 0 {
			t.Fatalf("writes %v, %d not responding", got, device.crash.notResponding)
		}
	}
	loading := func(z *fakeFreeze) { z.until = time.Now().Add(slow) }
	steps := map[string]protocol.Action{"wait": wait("Search", enough), "tap": tap(map[string]any{"settle": "none", "timeout_ms": 30000.0}), "type": typing(enough)}
	for name, step := range steps {
		t.Run("session, "+name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{until: time.Now().Add(slow)}}}
			device := startFreezeShop(t, fake, nil)
			loads(t, fake, device, step)
			// The app goes on loading after its first screen.
			fake.onFreeze(loading)
			loads(t, fake, device, step)
			thenChecks(t, fake, device)
		})
	}
	for name, action := range map[string]protocol.Action{
		"launch": launchAction("warm"), "activate": activateShop,
		"execute": mobile("mobile: activateApp", map[string]any{"bundleId": shopApp}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}}
			device := startFreezeShop(t, fake, nil)
			checked(t, device)
			fake.onFreeze(func(z *fakeFreeze) { z.onActivate = slow })
			opened := run(t, device, action)
			if name == "launch" {
				// Its own wait for the app took that time.
				fake.onFreeze(loading)
			}
			// Neither a screenshot nor a command between them reads the screen.
			run(t, device, snap())
			run(t, device, mobile("mobile: hideKeyboard", nil))
			loads(t, fake, device, wait("Search", enough), freezeOn, freezeOff)
			if !opened.Success || !slices.Equal(fake.xcui.freeze.limitAtOpening, []float64{0}) {
				t.Fatalf("%q, limits %v", opened.ErrorMessage, fake.xcui.freeze.limitAtOpening)
			}
			thenChecks(t, fake, device, freezeOn, freezeOff)
		})
	}
	t.Run("relaunch", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{app: fakeIOSApp{crashOnTap: true}}}
		device := startFreezeShop(t, fake, nil)
		if result := run(t, device, tap(nil)); !isCrash(result) {
			t.Fatalf("%q", result.ErrorMessage)
		}
		fake.onFreeze(func(z *fakeFreeze) { z.onActivate = slow })
		result := loads(t, fake, device, wait("Search", enough), freezeOn, freezeOff)
		if result.ProtocolEvidence[DeviceRelaunchEvidence] == nil || !slices.Equal(fake.xcui.freeze.limitAtOpening, []float64{0}) {
			t.Fatalf("limits %v", fake.xcui.freeze.limitAtOpening)
		}
	})
}

// A script whose steps after an opening are all timed from their lookup is
// never checked, and claims no zero.
func TestScriptWithoutATimedTapIsNotChecked(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}}
	device := startFreezeShop(t, fake, nil)
	fake.onFreeze(func(z *fakeFreeze) { z.infoAsks = 0 }) // The session asks once as it opens.
	for range 2 {
		for _, action := range []protocol.Action{activateShop, wait("Search", time.Second), tap(map[string]any{"settle": "none"}), typing(time.Second), snap(), wait("Search", time.Second)} {
			if result := run(t, device, action); !result.Success {
				t.Fatalf("%s: %q", action.Type, result.ErrorMessage)
			}
		}
	}
	if writes := freezeWrites(fake); len(writes) != 0 || fake.xcui.jsonReads != 0 || fake.xcui.freeze.infoAsks != 0 {
		t.Fatalf("writes %v, %d looks", writes, fake.xcui.jsonReads)
	}
	// Only the end of the session says that the check never ran, and the
	// record goes out with it.
	if got := device.record.FreezeCheckUnavailable; got != "" {
		t.Fatalf("the record says %q while the zero is claimed", got)
	}
	flushed := device.FlushDeviceSamples()
	if flushed == nil || !flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
	if record, ok := deviceprovider.RecordFromEvidence(flushed.SessionRecord); !ok || record.FreezeCheckUnavailable != freezeNeverLooked {
		t.Fatalf("the flushed record %v", flushed.SessionRecord)
	}
}

// A written limit that is not taken says so; a script that wrote none is told
// nothing.
func TestAFreezeLimitThatIsNotTakenIsSaid(t *testing.T) {
	t.Parallel()
	for why, written := range map[string]any{freezeLimitNotTaken: 3.0, "": nil} {
		capabilities := map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp}
		if written != nil {
			capabilities["appium:settings[accessibilityDeadline]"] = written
		}
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits()}}
		device, err := startAppiumWith(t, fake, capabilities, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result := run(t, device, wait("Search", time.Second)); !result.Success || !noHangWatch(result) {
			t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics)
		}
		if got := device.record.FreezeCheckUnavailable; got != why {
			t.Fatalf("%v: the record says %q, want %q", written, got, why)
		}
	}
}

// A tap on the app's icon opens it too. The limit is off for any step that
// starts while the app is not in front.
func TestAppOpenedFromTheHomeScreenIsNotFrozen(t *testing.T) {
	const slow = 900 * time.Millisecond
	for name, test := range map[string]struct {
		leave protocol.Action
		state int
	}{
		"hidden": {mobile("mobile: pressButton", map[string]any{"name": "home"}), appStateBackground},
		"closed": {terminateShop, appStateNotRunning},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2, readyAfter: 2}
			device := startFreezeShop(t, fake, nil)
			checked(t, device)
			setStates(fake, test.state)
			run(t, device, test.leave)
			// It is in front again before the next check, 2 s after the last.
			setStates(fake, test.state, appStateForeground)
			device.ios.due = time.Now().Add(time.Hour)
			if !device.ios.closedAt.IsZero() {
				device.ios.closedAt = time.Now().Add(-closingApp)
			}
			fake.onFreeze(func(z *fakeFreeze) { z.onTap = slow })
			fake.mu.Lock()
			fake.xcui.app.asks = 1
			fake.mu.Unlock()
			result := run(t, device, ready(5*time.Second))
			if ms, _ := stepUIMs(result).(float64); !result.Success || ms < milliseconds(slow)*0.9 || device.crash.notResponding != 0 || fake.xcui.freeze.refused != 0 {
				t.Fatalf("%q, %d refused, %v", result.ErrorMessage, fake.xcui.freeze.refused, result.ProtocolEvidence)
			}
			if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff}) {
				t.Fatalf("writes %v", writes)
			}
			if next := checked(t, device); noHangWatch(next) || !slices.Equal(freezeWrites(fake), []string{freezeOn, freezeOff, freezeOn}) {
				t.Fatalf("%+v, writes %v", next.ClientMetrics, freezeWrites(fake))
			}
		})
	}
}

// Without the limit a look waits for a frozen app. One that took that long
// leaves it open whether the app froze.
func TestLongLookWithoutTheLimitClaimsNoZero(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		limit, frozen time.Duration
	}{"about the limit": {time.Second, 1300 * time.Millisecond}, "shorter": {4 * time.Second, freezeTime}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{looks: 2}
			device := startFreezeShop(t, fake, nil)
			device.driver.looks.limit = test.limit
			run(t, device, wait("Search", time.Second))
			fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(test.frozen) })
			if result := run(t, device, tap(nil)); !result.Success || noHangWatch(result) != (test.frozen > test.limit) || !device.driver.looks.now().on {
				t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics.Device)
			}
		})
	}
	// So does a step's own, in each iteration that opens the app. The time the
	// app takes to open says nothing.
	fake := &fakeAppium{looks: 2, readyAfter: 2, launch: &fakeLaunch{state: appStateForeground}}
	device := startFreezeShop(t, fake, nil)
	const held = 2600 * time.Millisecond
	device.driver.looks.limit = 2 * time.Second
	opened := launchAction("warm")
	for _, frozen := range []bool{false, true} {
		fake.onFreeze(func(z *fakeFreeze) { z.onActivate = held })
		run(t, device, opened)
		if frozen {
			fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(held) })
		}
		first, next := run(t, device, wait("Search", 5*time.Second)), run(t, device, tap(nil))
		if !first.Success || !next.Success || !device.driver.looks.now().on || device.crash.announcedNoHang != frozen {
			t.Fatalf("%q, %q, no zero %v, want %v", first.ErrorMessage, next.ErrorMessage, device.crash.announcedNoHang, frozen)
		}
	}
	// A wait without the check that was cut off soon says nothing, as long as
	// the app answers after it.
	fake = &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{until: time.Now().Add(time.Second)}}}
	device = startFreezeShop(t, fake, nil)
	device.driver.looks.limit = 4 * time.Second
	if result := run(t, device, wait("Search", freezeTime)); result.Success || isFreeze(result) || device.freeze.unproven || device.driver.looks.now().unanswered || device.driver.looks.now().blocked {
		t.Fatalf("%q, unproven %v", result.ErrorMessage, device.freeze.unproven)
	}
}

// A server can be started with a limit of its own, which would be on as the
// script opens the app.
func TestServersOwnLimitIsSwitchedOff(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits(), freeze: fakeFreeze{serverLimit: 5}}}
	device := startFreezeShop(t, fake, nil)
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOff}) || fake.xcui.waits[freezeSetting] != 0 || device.driver.looks.now().on {
		t.Fatalf("writes %v, limit %v", writes, fake.xcui.waits[freezeSetting])
	}
	// A script that does not ask for the check gets no write.
	fake = &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits(), freeze: fakeFreeze{serverLimit: 5}}}
	startShop(t, fake, nil)
	if writes := freezeWrites(fake); len(writes) != 0 {
		t.Fatalf("writes %v", writes)
	}
}

// An app that never comes up answers no look, so the limit never goes on:
// no event, and no zero either.
func TestLaunchThatFreezesForeverClaimsNoZero(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	fake := &fakeAppium{looks: 2, readyAfter: 2, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: time.Minute}}}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	action := ready(time.Second)
	device.ios.due = time.Now().Add(time.Hour)
	setStates(fake, appStateNotRunning)
	if result := run(t, device, action); !isCrash(result) || strings.Contains(result.ErrorMessage, "not_responding") || device.crash.crashes != 1 || device.crash.notResponding != 0 {
		t.Fatalf("%q, %d crashes, %d not responding", result.ErrorMessage, device.crash.crashes, device.crash.notResponding)
	}
}

// A refusal for an app behind another one is no freeze of the app in front.
func TestAppBehindIsNotFrozen(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.onMobile = 2 * time.Second })
	setStates(fake, appStateBackground)
	result := run(t, device, mobile("mobile: scroll", nil))
	if result.Success || isFreeze(result) || appNote(result) != AppLeftFront || device.crash.notResponding != 0 || device.freeze.unproven {
		t.Fatalf("%q, note %v", result.ErrorMessage, appNote(result))
	}
	// Back in front it is still frozen as the next step waits for it. No
	// step's event counts that, so no zero is claimed.
	setStates(fake, appStateForeground)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(3 * freezeTime) })
	if next := run(t, device, snap()); !next.Success || device.crash.notResponding != 0 || !noHangWatch(next) {
		t.Fatalf("%q, %+v", next.ErrorMessage, next.ClientMetrics)
	}
}

// A refusal that names another process, or an app whose process is not
// known, is no event. The step fails, and no zero is claimed any more.
func TestAnotherProcessIsNotTheApp(t *testing.T) {
	t.Parallel()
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
		fake.onFreeze(func(z *fakeFreeze) { z.infoAsks = 0 }) // The session asks once as it opens.
		checked(t, device)
		fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(2 * time.Second) })
		result := run(t, device, wait("Search", 20*time.Second))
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
		app := &iosApp{name: shopApp, state: state, answered: true, pid: 1, frozenAt: now, leftAt: now}
		if _, err := app.note(appStateForeground, now, now); err != nil || app.pid != 0 != kept || app.frozenAt.IsZero() == kept || app.leftAt.IsZero() == kept {
			t.Errorf("after state %d: pid %d, frozen %v, %v", state, app.pid, app.frozenAt, err)
		}
	}
	// Both are over with a stop, in front or behind.
	for _, state := range []int{appStateForeground, appStateBackground} {
		app := &iosApp{name: shopApp, state: state, pid: 1, frozenAt: now, leftAt: now, goneAt: now.Add(-appStateRecheck)}
		if _, _ = app.note(appStateNotRunning, now, now); app.pid != 0 || !app.frozenAt.IsZero() || !app.leftAt.IsZero() || app.stopped == nil && !app.ended {
			t.Errorf("stopped after state %d: pid %d, frozen %v", state, app.pid, app.frozenAt)
		}
	}
}

func TestDeadWDAIsNotAFreeze(t *testing.T) {
	t.Parallel()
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
	checked(t, device)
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
	t.Parallel()
	fake := &fakeAppium{looks: 2, readyAfter: 2, xcui: fakeXCUITest{freeze: fakeFreeze{onTap: time.Hour}}}
	device := startFreezeShop(t, fake, nil)
	if result := run(t, device, ready(5*time.Second)); !isFreeze(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	const left = 4 * time.Second
	device.freeze.wait = 30 * time.Second
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(left) })
	next := run(t, device, wait("Search", 20*time.Second))
	if !next.Success || next.Duration > left/2 || next.ExcludedTime < left/2 || stepMark(next, protocol.DeviceStepReadyCheckUnavailableKey) {
		t.Fatalf("%q in %s, excluded %s", next.ErrorMessage, next.Duration, next.ExcludedTime)
	}
	if device.crash.notResponding != 1 || len(fake.executed) != 0 || next.ProtocolEvidence[DeviceRelaunchEvidence] != nil {
		t.Fatalf("%d not responding, commands %v", device.crash.notResponding, fake.executed)
	}
	// A freeze after that is a new one.
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	if again := run(t, device, wait("Search", 20*time.Second)); !isFreeze(again) || device.crash.notResponding != 2 {
		t.Fatalf("again: %q, %d not responding", again.ErrorMessage, device.crash.notResponding)
	}
}

// A freeze that lasts is waited for once and counted once; every step in it
// fails as not responding, and APEX does not close the app.
func TestLastingFreezeWaitsAndCountsOnce(t *testing.T) {
	t.Parallel()
	const waited = 6 * time.Second
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	device.freeze.wait = waited
	var excluded []time.Duration
	for range 4 {
		result := run(t, device, wait("Search", 20*time.Second))
		if !strings.HasPrefix(result.ErrorMessage, freezeReason) || result.ProtocolEvidence[DeviceCrashEvidence] == nil {
			t.Fatalf("%q", result.ErrorMessage)
		}
		excluded = append(excluded, result.ExcludedTime)
	}
	if excluded[1] < waited*3/4 || excluded[2] > waited/2 || excluded[3] > waited/2 {
		t.Fatalf("excluded %v", excluded)
	}
	if device.crash.notResponding != 1 || len(fake.executed) != 0 {
		t.Fatalf("%d not responding, commands %v", device.crash.notResponding, fake.executed)
	}
}

// An app that is ended while it is frozen is a crash of its own, named by
// the step that waited for it, and started again.
func TestFrozenAppThatIsKilledIsAlsoCounted(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	if result := run(t, device, wait("Search", 20*time.Second)); !isFreeze(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	fake.mu.Lock()
	fake.xcui.app.crashedAt = time.Now()
	fake.xcui.freeze.until = time.Time{}
	fake.mu.Unlock()
	logged(fake, 0, boardExit(shopApp, segvExit))
	result := run(t, device, wait("Search", time.Second))
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, " stopped: iOS says it crashed: SIGSEGV (it used memory it may not use). ") || !strings.HasSuffix(result.ErrorMessage, " before (detected before the step began)") || result.ProtocolEvidence[DeviceRelaunchEvidence] == nil {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if device.crash.notResponding != 1 || device.crash.crashes != 1 || activated(fake) != 1 {
		t.Fatalf("%d not responding, %d crashes, %d activations", device.crash.notResponding, device.crash.crashes, activated(fake))
	}
}

// Closing a frozen app takes longer than a command may, and is no part of
// the launch time.
func TestClosingAFrozenAppHasMoreTime(t *testing.T) {
	t.Parallel()
	launch, other := launchAction("cold"), terminateShop
	other.Params = map[string]any{"bundle_id": mapsApp}
	warm := launchAction("warm")
	fake, device := frozenShop(t, fakeFreeze{killHold: time.Second})
	for name, test := range map[string]struct {
		action protocol.Action
		want   bool
	}{"cold launch": {launch, true}, "terminate": {terminateShop, true}, "another app": {other, false}, "warm launch": {warm, false}, "tap": {tap(nil), false}} {
		if got := device.closesFrozenApp(&test.action) != nil; got != test.want {
			t.Errorf("%s closes the frozen app: %v", name, got)
		}
	}
	result, wall := timedRun(t, device, launch)
	if !result.Success || result.Duration > wall-time.Second || result.ExcludedTime < time.Second || result.DeviceLaunch != LaunchCold {
		t.Fatalf("%q in %s, excluded %s, %v", result.ErrorMessage, result.Duration, result.ExcludedTime, result.ProtocolEvidence)
	}
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeOff}) || device.closesFrozenApp(&launch) != nil {
		t.Fatalf("writes %v", writes)
	}
	if next := run(t, device, wait("Search", time.Second)); !next.Success || device.crash.notResponding != 1 || device.crash.crashes != 0 {
		t.Fatalf("next: %q", next.ErrorMessage)
	}
}

// A run that stops ends the wait for a frozen app at once.
func TestStopEndsTheWaitForAFrozenApp(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	run(t, device, wait("Search", 20*time.Second))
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
	if first := checked(t, device); noHangWatch(first) || !device.crash.announcedWatch || device.crash.announcedNoHang {
		t.Fatalf("%+v", first.ClientMetrics.Device)
	}
	if flushed := device.FlushDeviceSamples(); flushed != nil && flushed.NoHangWatch {
		t.Fatalf("flushed %+v", flushed)
	}
}

// The first step of a session opens the app with the limit off. That alone
// says nothing about the session's zero.
func TestFirstStepDoesNotSpoilTheClaim(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for name, test := range map[string]struct {
		fake  fakeXCUITest
		extra map[string]any
		limit time.Duration
		act   func(*Appium, *fakeAppium)
		why   string
	}{
		"old driver":     {fake: fakeXCUITest{waits: noXCUIWaits()}, why: freezeNotOffered},
		"no settings":    {fake: fakeXCUITest{waits: map[string]float64{}}, why: freezeSettingsUnread},
		"failed write":   {fake: fakeXCUITest{waits: freezeWaits(), failSettings: 1}, why: freezeNotWritten},
		"not taken":      {fake: fakeXCUITest{waits: freezeWaits(), settingRefused: freezeSetting}, why: freezeNotWritten},
		"longer limit":   {limit: maxProvenFreezeLimit + time.Second, why: freezeLimitTooLong},
		"screenshots":    {extra: map[string]any{"appium_timing_probe": ProbeScreenshot}, why: freezeScreenshotProbe},
		"process hidden": {fake: fakeXCUITest{freeze: fakeFreeze{noInfo: true}}, why: freezeAppNotConfirmed},
		"held tap":       {fake: fakeXCUITest{waits: map[string]float64{idleWaitSetting: 10, freezeSetting: 0}, freeze: fakeFreeze{onTap: 2 * freezeTime}}, why: freezeMayBeHidden},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{looks: 2, xcui: test.fake}
			device := startFreezeShop(t, fake, test.extra)
			if test.limit > 0 {
				device.driver.looks.limit = test.limit
			}
			checked(t, device)
			result := run(t, device, tap(map[string]any{"settle": "none"}))
			if !result.Success || !device.crash.announcedNoHang {
				t.Fatalf("%q, a zero is claimed", result.ErrorMessage)
			}
			if got := device.record.FreezeCheckUnavailable; got != test.why {
				t.Fatalf("the record says %q, want %q", got, test.why)
			}
		})
	}
	// A failed write is followed by one that switches the limit off whatever
	// Appium believes it is, and by no further try.
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits(), loseSettings: 1}}
	device := startFreezeShop(t, fake, nil)
	for range 3 {
		checked(t, device)
	}
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn, freezeNoMore}) || fake.xcui.waits[freezeSetting] != -1 {
		t.Fatalf("writes %v, limit %v", writes, fake.xcui.waits[freezeSetting])
	}
	// So also after a launch, when Appium's copy is 0 already.
	again := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: freezeWaits()}}
	later := startFreezeShop(t, again, nil)
	checked(t, later)
	run(t, later, activateShop)
	again.mu.Lock()
	again.xcui.loseSettings = 1
	again.mu.Unlock()
	checked(t, later)
	if writes := freezeWrites(again); !slices.Equal(writes, []string{freezeOn, freezeOff, freezeOn, freezeNoMore}) || again.xcui.waits[freezeSetting] != -1 || later.driver.looks.now().on {
		t.Fatalf("writes %v, limit %v", writes, again.xcui.waits[freezeSetting])
	}
	// Once withdrawn, a new session of the virtual user does not claim it.
	held := startFreezeShop(t, &fakeAppium{looks: 2}, nil)
	checked(t, held)
	held.driver.looks.change(func(s *lookState) { s.blocked = true })
	held.markSessionLost(fmt.Errorf("gone"))
	if err := held.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again := checked(t, held); !held.driver.looks.now().on || !held.crash.announcedNoHang {
		t.Fatalf("after a look that hid a freeze: %+v", again.ClientMetrics)
	}
	device.markSessionLost(fmt.Errorf("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	if checked(t, device); !device.freeze.usable || !device.driver.looks.now().on || !device.crash.announcedNoHang {
		t.Fatalf("usable %v, no zero %v", device.freeze.usable, device.crash.announcedNoHang)
	}
	// The first cause stays, on the new session's record too.
	if got := device.record.FreezeCheckUnavailable; got != freezeNotWritten {
		t.Fatalf("the new session's record says %q", got)
	}
}

// A new session's limit is off, whatever the last one's was.
func TestNewSessionSwitchesTheLimitOnAgain(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	device.markSessionLost(fmt.Errorf("gone"))
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := checked(t, device)
	if writes := freezeWrites(fake); !result.Success || noHangWatch(result) || !slices.Equal(writes, []string{freezeOn, freezeOn}) || fake.xcui.waits[freezeSetting] != freezeTime.Seconds() {
		t.Fatalf("%q, writes %v, %+v", result.ErrorMessage, writes, result.ClientMetrics)
	}
}

// On a device cloud there is no check: the capability is left out of the
// session, where it would only hide screens, and APEX sends nothing of its own.
func TestCloudIOSGetsNoFreezeCheckAndNoLogRead(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	previous := lookupProvider
	t.Cleanup(func() { lookupProvider = previous })
	lookupProvider = func(string) (deviceprovider.Provider, error) { return cloudNamed{generic}, nil }
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	if first := run(t, device, wait("Search", time.Second)); !first.Success || !noHangWatch(first) {
		t.Fatalf("%q, %+v", first.ErrorMessage, first.ClientMetrics)
	}
	if got := device.record.FreezeCheckUnavailable; got != freezeOnDeviceCloud {
		t.Fatalf("the record says %q", got)
	}
	setStates(fake, appStateNotRunning)
	stopped := run(t, device, snap())
	if note := stopNote(t, stopped); note != stopNotAsked || logReads(fake) != 0 {
		t.Fatalf("%q after %d reads", note, logReads(fake))
	}
	if _, sent := fake.capabilities["appium:settings[accessibilityDeadline]"]; sent || device.wantsFreezeCheck() || len(freezeWrites(fake)) != 0 || fake.xcui.freeze.infoAsks != 0 {
		t.Fatalf("capabilities %v, writes %v", fake.capabilities, freezeWrites(fake))
	}
}

// A wait of twice the limit finds a freeze that is over before the wait is:
// the look after the miss that hid it has nearly all of what is left. These
// are the times of the lab.
func TestTenSecondWaitFindsAnEightSecondFreeze(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{refusalHold: refusalTime}}}
	device := startFreezeShop(t, fake, nil)
	device.driver.looks.limit = minFreezeLimit
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(8 * time.Second) })
	if result := run(t, device, wait("Search", 10*time.Second)); result.ErrorMessage != reasonAt("5 s") || device.crash.notResponding != 1 {
		t.Fatalf("%q", result.ErrorMessage)
	}
}

// What a look in a wait may take: half of what is left, but after a miss that
// may have been a refusal nearly all of it.
func TestTimeOfALookInAWait(t *testing.T) {
	for name, test := range map[string]struct {
		left   time.Duration
		hidden bool
		want   time.Duration
	}{
		"half":                       {8 * time.Second, false, 4 * time.Second},
		"too little for a half":      {4 * time.Second, false, 0},
		"hidden":                     {4 * time.Second, true, hiddenLook},
		"hidden, near the end":       {2400 * time.Millisecond, true, 2400 * time.Millisecond},
		"hidden, too little":         {2 * time.Second, true, 0},
		"hidden, half of it is more": {8 * time.Second, true, 4 * time.Second},
	} {
		fake := &fakeAppium{looks: 2}
		device := startFreezeShop(t, fake, nil)
		device.driver.looks.limit = time.Minute
		checked(t, device)
		var limit time.Duration
		client := device.driver.client
		device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
			if end, ok := request.Context().Deadline(); ok {
				limit = time.Until(end)
			}
			return client.Do(request)
		})}
		var err error
		// A busy machine takes time away from the look: one try has to do.
		for range 10 {
			if test.hidden {
				// The look of the try before was answered, which ended it.
				device.driver.looks.change(func(s *lookState) { s.hiddenAt = time.Now() })
			}
			ctx, cancel := context.WithTimeout(context.Background(), test.left)
			limit = 0
			err = device.lookDuringWait(ctx)
			cancel()
			if err != nil || limit > test.want || limit >= test.want-400*time.Millisecond {
				break
			}
		}
		if err != nil || limit > test.want || limit < test.want-400*time.Millisecond {
			t.Errorf("%s: a look of %s, want %s, %v", name, limit, test.want, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return r(request) }

// A look of the check that fails while the screen changes is not made up for
// with a whole read, which would hold a wait for seconds.
func TestFailedLookIsNoFullRead(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{freeze: fakeFreeze{failLooks: 1}}}
	device := startFreezeShop(t, fake, nil)
	if first := checked(t, device); noHangWatch(first) || !device.driver.looks.now().on {
		t.Fatalf("%+v", first.ClientMetrics.Device)
	}
	fake.onFreeze(func(z *fakeFreeze) { z.failLooks = 1 })
	device.ios.due = time.Time{}
	fake.looks = 0
	if result := run(t, device, wait("Search", 20*time.Second)); !result.Success || fake.xcui.freeze.failLooks != 0 || fake.xcui.fullReads != 0 {
		t.Fatalf("%q, %d looks to fail, %d whole reads", result.ErrorMessage, fake.xcui.freeze.failLooks, fake.xcui.fullReads)
	}
}

// Teardown steps share little time, so they do not wait for a frozen app.
func TestTeardownStepsDoNotWaitForAFrozenApp(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	if result := run(t, device, wait("Search", 20*time.Second)); !isFreeze(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	device.freeze.wait = time.Minute
	device.BeginTeardownSteps()
	looks := fake.xcui.freeze.refused
	if result, wall := timedRun(t, device, snap()); !result.Success || fake.xcui.freeze.refused != looks || wall > 30*time.Second {
		t.Fatalf("%q after %s, %d looks", result.ErrorMessage, wall, fake.xcui.freeze.refused-looks)
	}
}

// A run that stops between a lookup that may have been refused and the look
// that would show it leaves the freeze open, also when a teardown step closes
// the app.
func TestStopRightAfterAHiddenRefusalClaimsNoZero(t *testing.T) {
	for name, steps := range map[string][]protocol.Action{"no teardown step": nil, "the app is closed": {terminateShop}} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{looks: 2}
			device := startFreezeShop(t, fake, nil)
			if first := checked(t, device); noHangWatch(first) {
				t.Fatalf("%+v", first.ClientMetrics.Device)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fake.onFreeze(func(z *fakeFreeze) { z.until, z.onLook = time.Now().Add(3*time.Second), cancel })
			device.ios.due = time.Time{}
			action := wait("Search", 20*time.Second)
			if result, err := device.Execute(ctx, &action); err != nil || result.Success || isFreeze(result) || device.driver.looks.now().hiddenAt.IsZero() {
				t.Fatalf("%v, %q", err, result.ErrorMessage)
			}
			device.BeginTeardownSteps()
			for _, step := range steps {
				run(t, device, step)
			}
			device.FlushDeviceSamples()
			if !device.crash.announcedNoHang {
				t.Fatal("a zero is claimed")
			}
		})
	}
}
