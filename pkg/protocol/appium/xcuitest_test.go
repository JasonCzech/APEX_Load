package appium

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeXCUITest is what an XCUITest session adds to fakeAppium: the lean
// screen read, the lookup of a turning spinner, and WebDriverAgent's
// settings behind Appium's own copy of them.
type fakeXCUITest struct {
	// waits are WebDriverAgent's settings (nil: the server has no settings
	// endpoint); copies is Appium's copy, which lets it skip a write.
	waits, copies map[string]float64
	// loseSettings is how many settings writes WebDriverAgent takes without
	// Appium seeing its answer; failSettings how many do nothing and fail.
	loseSettings, failSettings int
	// settingsRefused answers the settings writes as an unknown command;
	// settingRefused is one setting WebDriverAgent does not take.
	settingsRefused bool
	settingRefused  string
	// settingsHold is how long the next settings write takes.
	settingsHold time.Duration
	// deleteHold, when set, holds the session's delete until it is closed.
	deleteHold chan struct{}
	// sourceHold is how long each lean screen read takes.
	sourceHold time.Duration
	// commandWaits is the waitForIdleTimeout each tap, typing and launch
	// ran with; commandHold is how long one takes while it is above 0.
	commandWaits []float64
	commandHold  time.Duration
	// screen is the last screen read, with every attribute.
	screen string
	// fullReads counts the plain page-source reads, leanReads and
	// confirmReads the mobile: source ones; leanRefused makes the server
	// not know that command.
	fullReads, leanReads, confirmReads int
	// jsonReads counts the freeze check's own looks. moving makes an XML read
	// wait out animationCoolOffTimeout first, as it does on a screen with an
	// animation.
	jsonReads   int
	moving      bool
	leanRefused bool
	// confirmErrors is how many confirming reads fail.
	confirmErrors int
	// spinnerLookup is what a lookup of a turning spinner does: "" finds
	// one, "blind" never does, as the driver answers a broken lookup,
	// "fails" answers another error, "lost" ends the session.
	spinnerLookup  string
	spinnerLookups int
	// screenshots makes a screenshot show the next of the sources.
	screenshots bool
	// readyAnswers are what successive looks for "Results" answer: "there",
	// "gone", or "fails", an error after failedLook. None leaves the looks to
	// readyAfter. readyHold is how long each of them takes.
	readyAnswers []string
	readyHold    time.Duration
	// app answers for the app's state and for WebDriverAgent
	// (app_state_test.go).
	app fakeIOSApp
	// syslog is the device's log (ios_stop_reason_test.go).
	syslog fakeSyslog
	// freeze is the app's main thread and WebDriverAgent's check of it
	// (ios_freeze_test.go).
	freeze fakeFreeze
	// device answers the questions about the device (ios_device_test.go).
	device fakeIOSDevice
	// recorder is WebDriverAgent's screen recorder (ios_video_test.go).
	recorder fakeRecorder
	// scripts are the mobile: commands sent on any session, Android's too.
	scripts []string
}

// failedLook is how long a look that fails takes.
const failedLook = 200 * time.Millisecond

var (
	visibleAttribute    = regexp.MustCompile(` visible="[^"]*"`)
	accessibleAttribute = regexp.MustCompile(` accessible="[^"]*"`)
)

// answerXCUITest answers a command only an XCUITest session gives its own
// meaning; false leaves it to the common handler.
func (f *fakeAppium) answerXCUITest(method, path string, body map[string]any, reply func(int, any)) bool {
	x := &f.xcui
	script, _ := body["script"].(string)
	if script != "" {
		x.scripts = append(x.scripts, script)
	}
	if f.answerIOSDevice(method, path, script, body, reply) || f.answerSyslog(path, script, body, reply) || f.answerIOSApp(method, path, script, body, reply) || f.answerRecorder(script, body, reply) || f.answerFreeze(path, script, body, reply) {
		return true
	}
	switch {
	case x.deleteHold != nil && method == http.MethodDelete:
		f.deletes++
		hold := x.deleteHold
		f.mu.Unlock()
		<-hold
		f.mu.Lock()
		return false
	case x.waits != nil && path == "/session/s1/appium/settings":
		f.answerSettings(method, body, reply)
	case script == "mobile: source":
		f.answerSource(body, reply)
	case x.screenshots && path == "/session/s1/screenshot":
		reply(200, base64.StdEncoding.EncodeToString([]byte(f.nextScreen())))
	case len(x.readyAnswers) > 0 && path == "/session/s1/element" && body["value"] == "Results":
		answer := x.readyAnswers[min(f.readyLooks, len(x.readyAnswers)-1)]
		f.readyLooks++
		time.Sleep(x.readyHold)
		switch answer {
		case "there":
			reply(200, map[string]any{webdriverElementKey: "e2"})
		case "gone":
			reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
		default:
			time.Sleep(failedLook)
			reply(502, map[string]any{"error": "unknown error", "message": "bad gateway"})
		}
	case path == "/session/s1/element" && body["using"] == "-ios predicate string":
		x.spinnerLookups++
		switch {
		case x.spinnerLookup == "lost":
			reply(404, map[string]any{"error": "invalid session id", "message": "the session ended"})
		case x.spinnerLookup == "fails":
			reply(400, map[string]any{"error": "invalid selector", "message": "Locator Strategy '-ios predicate string' is not supported for this session"})
		case x.spinnerLookup == "" && showsLoadingIndicator(x.screen):
			reply(200, map[string]any{webdriverElementKey: "e3"})
		default:
			reply(404, map[string]any{"error": "no such element", "message": "An element could not be located"})
		}
	default:
		if x.waits != nil && (strings.HasSuffix(path, "/click") || strings.HasSuffix(path, "/value") || script == "mobile: activateApp") {
			wait := x.waits[idleWaitSetting]
			x.commandWaits = append(x.commandWaits, wait)
			if wait > 0 {
				time.Sleep(x.commandHold)
			}
		}
		return false
	}
	return true
}

func (f *fakeAppium) answerSettings(method string, body map[string]any, reply func(int, any)) {
	x := &f.xcui
	if method == http.MethodGet {
		reply(200, x.waits)
		return
	}
	settings, _ := body["settings"].(map[string]any)
	names := slices.Sorted(maps.Keys(settings))
	for _, name := range names {
		f.commands[len(f.commands)-1] += fmt.Sprintf(" %s=%v", name, settings[name])
	}
	switch {
	case x.settingsRefused:
		reply(404, map[string]any{"error": "unknown command", "message": "The requested resource could not be found"})
		return
	case x.failSettings > 0:
		x.failSettings--
		reply(500, map[string]any{"error": "unknown error", "message": "the settings were not taken"})
		return
	}
	time.Sleep(x.settingsHold)
	x.settingsHold = 0
	if x.copies == nil {
		x.copies = map[string]float64{}
	}
	for _, name := range names {
		value := settings[name].(float64)
		if copied, ok := x.copies[name]; ok && copied == value {
			continue
		}
		if name == x.settingRefused {
			reply(400, map[string]any{"error": "invalid argument", "message": name + " cannot be set"})
			return
		}
		x.waits[name] = value
		if x.loseSettings > 0 {
			x.loseSettings--
			reply(500, map[string]any{"error": "unknown error", "message": "the settings answer was lost"})
			return
		}
		x.copies[name] = value
	}
	reply(200, nil)
}

func (f *fakeAppium) answerSource(body map[string]any, reply func(int, any)) {
	x := &f.xcui
	args, _ := body["args"].([]any)
	options, _ := args[0].(map[string]any)
	if x.moving && options["format"] == "xml" {
		time.Sleep(time.Duration(x.waits["animationCoolOffTimeout"] * float64(time.Second)))
	}
	switch {
	case x.leanRefused:
		reply(405, map[string]any{"error": "unknown method", "message": "Unknown mobile command 'mobile: source'"})
	case options["format"] == "json" && options["excludedAttributes"] == "visible,accessible":
		x.jsonReads++
		reply(200, map[string]any{"type": "Application", "name": "Shop", "children": []any{map[string]any{"type": "Window", "name": nil}}})
	case options["format"] == "xml" && options["excludedAttributes"] == "visible,accessible":
		if f.sourceErrors > 0 {
			f.sourceErrors--
			reply(500, map[string]any{"error": "unknown error", "message": "Could not get the page source: the view hierarchy changed"})
			return
		}
		x.leanReads++
		time.Sleep(x.sourceHold)
		reply(200, accessibleAttribute.ReplaceAllString(visibleAttribute.ReplaceAllString(f.nextScreen(), ""), ""))
	case options["format"] == "xml" && options["excludedAttributes"] == "accessible":
		x.confirmReads++
		if x.confirmErrors > 0 {
			x.confirmErrors--
			reply(500, map[string]any{"error": "unknown error", "message": "the screen could not be read"})
			return
		}
		reply(200, accessibleAttribute.ReplaceAllString(x.screen, ""))
	default:
		reply(400, map[string]any{"error": "invalid argument", "message": fmt.Sprintf("source options %v", options)})
	}
}

// xcuiWaits are WebDriverAgent's defaults, in seconds.
func xcuiWaits() map[string]float64 {
	return map[string]float64{"waitForIdleTimeout": 10, "animationCoolOffTimeout": 2, "snapshotMaxDepth": 50}
}

// noXCUIWaits are the settings of a session whose waits are off: no step of
// it can include one, so its wait is not made longer.
func noXCUIWaits() map[string]float64 {
	return map[string]float64{"waitForIdleTimeout": 0, "animationCoolOffTimeout": 0}
}

func startIPad(t *testing.T, fake *fakeAppium) *Appium {
	t.Helper()
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	return device
}

func tap(params map[string]any) protocol.Action {
	return protocol.Action{Type: "appium_tap", Target: "Search", Params: params}
}

// settingsWrites are the settings writes the server got, in order.
func settingsWrites(fake *fakeAppium) []string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var writes []string
	for _, command := range fake.commands {
		if rest, ok := strings.CutPrefix(command, "POST /session/s1/appium/settings "); ok {
			writes = append(writes, rest)
		}
	}
	return writes
}

const (
	xcuiWaitsOff = "animationCoolOffTimeout=0 waitForIdleTimeout=0"
	xcuiWaitsOn  = "animationCoolOffTimeout=2 waitForIdleTimeout=10"
)

func spinnerScreen(attributes string) string {
	return `<AppiumAUT><XCUIElementTypeActivityIndicator type="XCUIElementTypeActivityIndicator" ` + attributes + ` accessible="true"/></AppiumAUT>`
}

// A row highlighted for a moment is a change, but the same list after it is
// not the next screen: the step waits for the one that comes later.
func TestIOSReturnToOldScreenIsNotSettled(t *testing.T) {
	sources := []string{"<list/>", "<list highlighted='1'/>"}
	for range 8 {
		sources = append(sources, "<list/>")
	}
	fake := &fakeAppium{sources: append(sources, "<results/>")}
	result := run(t, startIPad(t, fake), tap(nil))
	if !result.Success || result.Duration < 8*settlePollPause {
		t.Fatalf("success %v in %s, want the reads of the old screen counted (%q)", result.Success, result.Duration, result.ErrorMessage)
	}
	// Android keeps its rule: there the old screen after another settles.
	android := &fakeAppium{sources: []string{"<list/>", "<list highlighted='1'/>", "<list/>"}}
	device, err := startAppiumWith(t, android, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, tap(nil)); !result.Success {
		t.Fatalf("Android: %q", result.ErrorMessage)
	}
}

func TestUnchangedScreenErrorSaysUnchanged(t *testing.T) {
	for name, sources := range map[string][]string{
		"never changed": {"<list/>"},
		"came back":     {"<list/>", "<list highlighted='1'/>", "<list/>"},
	} {
		result := run(t, startIPad(t, &fakeAppium{sources: sources, xcui: fakeXCUITest{waits: noXCUIWaits()}}), tap(map[string]any{"timeout_ms": float64(1200)}))
		if result.Success || !result.DeviceTransition || !result.NotRetryable || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || !strings.Contains(result.ErrorMessage, "the screen is the same as before the tap") {
			t.Fatalf("%s: success %v, transition %v, %q", name, result.Success, result.DeviceTransition, result.ErrorMessage)
		}
	}
}

func TestIOSRefreshWithSpinnerMaySettleOnSameScreen(t *testing.T) {
	spinner := spinnerScreen(`value="In progress" visible="true"`)
	fake := &fakeAppium{sources: []string{"<list/>", "<list/>", spinner, spinner, "<list/>"}}
	result := run(t, startIPad(t, fake), tap(nil))
	if !result.Success || result.Duration < 3*settlePollPause {
		t.Fatalf("a refresh: success %v in %s, %q", result.Success, result.Duration, result.ErrorMessage)
	}
	// A spinner gone again when the driver is asked for it was there.
	brief := &fakeAppium{sources: []string{"<list/>", spinner, "<list/>"}, xcui: fakeXCUITest{spinnerLookup: "blind"}}
	if result := run(t, startIPad(t, brief), tap(nil)); !result.Success {
		t.Fatalf("a brief spinner: %q", result.ErrorMessage)
	}
	// One the old screen already kept off screen is no sign of a refresh.
	hidden := spinnerScreen(`value="In progress" visible="false"`)
	kept := &fakeAppium{sources: []string{hidden, hidden + "<highlight/>", hidden}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	if result := run(t, startIPad(t, kept), tap(map[string]any{"timeout_ms": float64(1200)})); result.Success || !strings.Contains(result.ErrorMessage, "same as before the tap") {
		t.Fatalf("a kept spinner: success %v, %q", result.Success, result.ErrorMessage)
	}
}

// A screenshot does not say what turns, so the driver is asked, once for each
// screenshot that differs from the old screen until one shows a refresh.
func TestIOSScreenshotRefreshMaySettleOnSameScreen(t *testing.T) {
	start := func(fake *fakeAppium, capabilities map[string]any) *Appium {
		fake.xcui.screenshots = true
		device, err := startAppiumWith(t, fake, capabilities, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100), "appium_timing_probe": ProbeScreenshot})
		if err != nil {
			t.Fatal(err)
		}
		return device
	}
	turning := func(frame int) string {
		return spinnerScreen(fmt.Sprintf(`value="1" label="In progress" visible="true" frame="%d"`, frame))
	}
	short := tap(map[string]any{"timeout_ms": float64(1200)})
	fake := &fakeAppium{sources: []string{"<list/>", "<list/>", turning(1), turning(2), turning(3), "<list/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	result := run(t, start(fake, ipad), short)
	if !result.Success || result.Duration < 4*settlePollPause || fake.xcui.spinnerLookups != 1 {
		t.Fatalf("a refresh: success %v in %s, %d lookups, %q", result.Success, result.Duration, fake.xcui.spinnerLookups, result.ErrorMessage)
	}
	// Without an indicator the old screen is not the next one.
	highlight := &fakeAppium{sources: []string{"<list/>", "<list highlighted='1'/>", "<list/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	if result := run(t, start(highlight, ipad), short); result.Success || highlight.xcui.spinnerLookups != 1 || !strings.Contains(result.ErrorMessage, "same as before the tap") {
		t.Fatalf("a highlight: success %v, %d lookups, %q", result.Success, highlight.xcui.spinnerLookups, result.ErrorMessage)
	}
	// A lookup that ends the session ends the step.
	lost := &fakeAppium{sources: []string{"<list/>", turning(1)}, xcui: fakeXCUITest{waits: noXCUIWaits(), spinnerLookup: "lost"}}
	device := start(lost, ipad)
	if result := run(t, device, short); result.Success || !device.SessionLost() {
		t.Fatalf("a lost session: success %v, %q", result.Success, result.ErrorMessage)
	}
	// Android is not asked, and settles on the old screen as before.
	android := &fakeAppium{sources: highlight.sources}
	if result := run(t, start(android, androidTablet), short); !result.Success || android.xcui.spinnerLookups != 0 {
		t.Fatalf("Android: success %v, %d lookups, %q", result.Success, android.xcui.spinnerLookups, result.ErrorMessage)
	}
}

// The waits are seconds on XCUITest: what is written back is what was read.
func TestXCUITestIdleWaitsSuspendedAndRestoredRaw(t *testing.T) {
	for name, action := range map[string]protocol.Action{
		"tap, stable":    tap(nil),
		"tap, ready":     tap(map[string]any{"ready": "Results"}),
		"typing, stable": {Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"settle": "stable"}},
		"launch":         {Type: launchStep, Target: "Results", Params: map[string]any{"mode": "warm", "bundle_id": "com.example.shop"}},
	} {
		fake := &fakeAppium{readyAfter: 2, looks: 2, launch: &fakeLaunch{state: appStateBackground}, xcui: fakeXCUITest{waits: xcuiWaits()}}
		if action.Type == "appium_type" {
			fake.sources = []string{"<list/>", "<results/>"}
		}
		result := run(t, startIPad(t, fake), action)
		if !result.Success {
			t.Fatalf("%s: %s", name, result.ErrorMessage)
		}
		if writes := settingsWrites(fake); !slices.Equal(writes, []string{xcuiWaitsOff, xcuiWaitsOn}) || !maps.Equal(fake.xcui.waits, xcuiWaits()) {
			t.Fatalf("%s: writes %v, left at %v", name, writes, fake.xcui.waits)
		}
		if !slices.Equal(fake.xcui.commandWaits, []float64{0}) {
			t.Fatalf("%s: the command ran with waits %v", name, fake.xcui.commandWaits)
		}
		if evidence := stepEvidence(t, result); evidence[protocol.DeviceStepIdleWaitIncludedKey] != nil || len(result.WarningCodes) != 0 {
			t.Fatalf("%s: evidence %v, warnings %v", name, evidence, result.WarningCodes)
		}
	}
	// A wait the script's own capabilities turned off is not touched.
	fake := &fakeAppium{xcui: fakeXCUITest{waits: map[string]float64{"waitForIdleTimeout": 0, "animationCoolOffTimeout": 0.5}}}
	run(t, startIPad(t, fake), tap(nil))
	if writes := settingsWrites(fake); !slices.Equal(writes, []string{"animationCoolOffTimeout=0", "animationCoolOffTimeout=0.5"}) {
		t.Fatalf("writes %v", writes)
	}
}

// Appium skips a write of the value its copy holds, and its copy misses a
// write whose answer was lost: writing the original back at once would do
// nothing and leave the waits off for the rest of the session.
func TestRestoreAfterLostSuspendAnswer(t *testing.T) {
	for name, xcui := range map[string]fakeXCUITest{
		"first setting": {loseSettings: 1},
		"one failed":    {failSettings: 1},
	} {
		fake := &fakeAppium{xcui: xcui}
		fake.xcui.waits = xcuiWaits()
		// Appium's copy holds the originals from an earlier step.
		fake.xcui.copies = map[string]float64{"waitForIdleTimeout": 10, "animationCoolOffTimeout": 2}
		device := startIPad(t, fake)
		result := run(t, device, tap(nil))
		if !result.Success || !maps.Equal(fake.xcui.waits, xcuiWaits()) || !device.xcui.known {
			t.Fatalf("%s: success %v, waits left at %v, writes %v", name, result.Success, fake.xcui.waits, settingsWrites(fake))
		}
		if !slices.Equal(fake.xcui.commandWaits, []float64{0}) || slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) {
			t.Fatalf("%s: the tap ran with waits %v, warnings %v", name, fake.xcui.commandWaits, result.WarningCodes)
		}
	}
}

// Switching the waits off failed twice, but WebDriverAgent took what it was
// sent: the waits are put back at once, and the next step switches them off.
func TestFailedSuspendPutsTheIdleWaitsBack(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits(), loseSettings: 2}}
	device := startIPad(t, fake)
	result := run(t, device, tap(nil))
	if want := []string{xcuiWaitsOff, xcuiWaitsOff, xcuiWaitsOff, xcuiWaitsOn}; !result.Success || !slices.Equal(settingsWrites(fake), want) || !maps.Equal(fake.xcui.waits, xcuiWaits()) || !device.xcui.known {
		t.Fatalf("success %v, writes %v, waits left at %v", result.Success, settingsWrites(fake), fake.xcui.waits)
	}
	if !slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) {
		t.Fatal("the tap ran with the waits on and does not say so")
	}
	if result := run(t, device, tap(nil)); slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) || !slices.Equal(fake.xcui.commandWaits, []float64{10, 0}) {
		t.Fatalf("the next tap: warnings %v, waits %v", result.WarningCodes, fake.xcui.commandWaits)
	}

	// One setting is taken and the other refused: the one taken is put back.
	partly := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits(), settingRefused: idleWaitSetting}}
	device = startIPad(t, partly)
	run(t, device, tap(nil))
	if !maps.Equal(partly.xcui.waits, xcuiWaits()) || device.xcui.known {
		t.Fatalf("one refused: waits left at %v, known %v", partly.xcui.waits, device.xcui.known)
	}
}

// hungSettings is an Appium server that takes every settings write and
// answers none of the first hung ones before the client gives up.
type hungSettings struct {
	hung   int
	writes []float64
}

func (h *hungSettings) RoundTrip(r *http.Request) (*http.Response, error) {
	// A context whose time is up has ended by now.
	time.Sleep(time.Millisecond)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	var body struct{ Settings map[string]float64 }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, err
	}
	h.writes = append(h.writes, body.Settings[idleWaitSetting])
	if len(h.writes) <= h.hung {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"value":null}`))}, nil
}

// Appium still carries out a write whose answer took too long, so the
// originals must be the last it gets, also when the 0 before them hung.
func TestHungSettingsWritesEndWithTheIdleWaits(t *testing.T) {
	for name, test := range map[string]struct {
		hung    int
		restore bool
		want    []float64
	}{
		"switching off":           {hung: 3, want: []float64{0, 0, 0, 10}},
		"switching off, all hung": {hung: 4, want: []float64{0, 0, 0, 10}},
		"putting back":            {hung: 2, restore: true, want: []float64{10, 0, 10}},
		"putting back, one hung":  {hung: 1, restore: true, want: []float64{10, 0, 10}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := &hungSettings{}
				device := &Appium{
					driver:  &webdriver{base: &url.URL{Scheme: "http", Host: "appium.test"}, client: &http.Client{Transport: server}},
					session: "s1",
					xcui:    xcuiSession{waits: map[string]any{idleWaitSetting: float64(10)}, known: true},
				}
				if test.restore {
					_, restore := device.suspendXCUIWaits(context.Background())
					server.hung, server.writes = test.hung, nil
					restore(2)
				} else {
					server.hung = test.hung
					if off, _ := device.suspendXCUIWaits(context.Background()); off {
						t.Fatal("the waits count as off")
					}
				}
				// Only a 0 and originals that were both answered leave no doubt.
				if known := test.hung == 1; !slices.Equal(server.writes, test.want) || device.xcui.known != known {
					t.Fatalf("writes %v, want %v; known %v, want %v", server.writes, test.want, device.xcui.known, known)
				}
			})
		})
	}
}

// After a hard stop no idle wait is put back at the step's end: the session is
// deleted next. A write already on its way is not waited for, and the waits
// count as unknown.
func TestHardStopDoesNotPutTheIdleWaitsBack(t *testing.T) {
	for name, during := range map[string]bool{"stopped before the write": false, "stopped during the write": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := &hungSettings{}
				hard, stopHard := context.WithCancel(context.Background())
				defer stopHard()
				device := &Appium{
					driver:      &webdriver{base: &url.URL{Scheme: "http", Host: "appium.test"}, client: &http.Client{Transport: server}},
					session:     "s1",
					xcui:        xcuiSession{waits: map[string]any{idleWaitSetting: float64(10)}, known: true},
					runHardStop: hard,
				}
				_, restore := device.suspendXCUIWaits(context.Background())
				server.hung = 10
				want := []float64{0}
				if during {
					want = []float64{0, 10}
					time.AfterFunc(time.Second, stopHard)
				} else {
					stopHard()
				}
				before := time.Now()
				restore(2)
				if took := time.Since(before); took > time.Second+10*time.Millisecond || !slices.Equal(server.writes, want) || device.xcui.known {
					t.Fatalf("writes %v, want %v; %v waited, known %v", server.writes, want, took, device.xcui.known)
				}
			})
		})
	}
}

// A step that a hard stop cuts short leaves the idle waits off, and the teardown
// steps get them back before the first one. A teardown step that settles puts
// them back itself.
func TestTeardownStepsHaveTheIdleWaitsAfterAHardStop(t *testing.T) {
	for name, hung := range map[string]bool{"the server answers": false, "the server is slow": true} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: xcuiWaits(), readyAnswers: []string{"gone"}}}
			device := startIPad(t, fake)
			hard, stopHard := context.WithCancel(context.Background())
			defer stopHard()
			device.BindRunHardStop(hard)
			step := tap(map[string]any{"ready": "Results"})
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = device.Execute(hard, &step)
			}()
			waitFor(t, "the step's tap is sent", func() bool {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return len(fake.xcui.commandWaits) == 1
			})
			stopHard()
			<-done
			if hung {
				fake.mu.Lock()
				fake.xcui.settingsHold = lateWaitsTimeout + 200*time.Millisecond
				fake.mu.Unlock()
			}
			before := time.Now()
			device.BeginTeardownSteps()
			if took := time.Since(before); took > lateWaitsTimeout+time.Second || device.xcui.known == hung {
				t.Fatalf("took %v, known %v", took, device.xcui.known)
			}
			fake.mu.Lock()
			fake.xcui.readyAnswers = []string{"gone", "there"}
			fake.readyLooks = 0
			fake.mu.Unlock()
			for _, action := range []protocol.Action{tap(map[string]any{"settle": SettleNone}), step, tap(map[string]any{"settle": SettleNone})} {
				if _, err := device.Execute(context.Background(), &action); err != nil {
					t.Fatal(err)
				}
			}
			// The settled tap has them off, unless the server left them in doubt.
			want := []float64{0, 10, 0, 10}
			if hung {
				want = []float64{0, 10, 10, 10}
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if !slices.Equal(fake.xcui.commandWaits, want) {
				t.Fatalf("the taps ran with an idle wait of %v, want %v", fake.xcui.commandWaits, want)
			}
		})
	}
}

// The step's context can end around the write: one never sent leaves nothing
// in doubt, one that was out is put back all the same.
func TestSuspendWhenTheContextEnds(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits()}}
	device := startIPad(t, fake)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if off, restore := device.suspendXCUIWaits(ended); off || restore != nil || !device.xcui.known || len(settingsWrites(fake)) != 0 {
		t.Fatalf("never sent: off %v, known %v, writes %v", off, device.xcui.known, settingsWrites(fake))
	}
	fake.mu.Lock()
	fake.xcui.settingsHold = 400 * time.Millisecond
	fake.mu.Unlock()
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	off, _ := device.suspendXCUIWaits(short)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if off || !device.xcui.known || !maps.Equal(fake.xcui.waits, xcuiWaits()) {
		t.Fatalf("cut off: off %v, known %v, waits left at %v", off, device.xcui.known, fake.xcui.waits)
	}
}

// A tap that waited for a still screen longer than the step's wait still
// leaves time to see the next screen.
func TestIdleWaitLeavesTimeToSettle(t *testing.T) {
	short := func(params map[string]any) protocol.Action {
		params["timeout_ms"] = float64(300)
		return tap(params)
	}
	// The element comes at the second look after the tap.
	late := []string{"gone", "gone", "gone", "there"}
	for name, action := range map[string]protocol.Action{"stable": short(map[string]any{}), "ready": short(map[string]any{"ready": "Results"})} {
		fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: xcuiWaits(), settingsRefused: true, commandHold: 1200 * time.Millisecond, readyAnswers: late}}
		result := run(t, startIPad(t, fake), action)
		if !result.Success || result.Duration < 1200*time.Millisecond || !slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) {
			t.Errorf("%s: success %v in %s, warnings %v, %q", name, result.Success, result.Duration, result.WarningCodes, result.ErrorMessage)
		}
		// A command as slow with the waits off, and one on Android, have the
		// step's wait only.
		slow := &fakeAppium{looks: 2, clickDelay: 1200 * time.Millisecond, xcui: fakeXCUITest{waits: xcuiWaits(), readyAnswers: late}}
		if result := run(t, startIPad(t, slow), action); result.Success {
			t.Errorf("%s: the waits were off and the step passed in %s", name, result.Duration)
		}
		android := &fakeAppium{looks: 2, clickDelay: 1200 * time.Millisecond, readyAfter: 1}
		device, err := startAppiumWith(t, android, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
		if err != nil {
			t.Fatal(err)
		}
		if result := run(t, device, action); result.Success {
			t.Errorf("%s: Android passed in %s", name, result.Duration)
		}
	}
}

// With the waits on a look by XPath waits for a still screen itself, so a
// ready step has time for a second one.
func TestIdleWaitLeavesTimeForASecondHeldLook(t *testing.T) {
	held := []string{"gone", "gone", "gone", "there"}
	action := tap(map[string]any{"ready": "Results", "ready_using": "xpath", "timeout_ms": float64(300)})
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: xcuiWaits(), settingsRefused: true, readyAnswers: held, readyHold: 1100 * time.Millisecond}}
	if result := run(t, startIPad(t, fake), action); !result.Success || fake.readyLooks != 4 {
		t.Fatalf("success %v after %d looks, %q", result.Success, fake.readyLooks, result.ErrorMessage)
	}
	if idleWaitMargin < 2*time.Second+settlePollPause {
		t.Fatalf("%s leaves no second look after one held for 2 s", idleWaitMargin)
	}
}

// A restore whose answer was lost, or that did nothing, writes 0 first and
// then the originals; when that fails too the waits are in doubt, and the
// session's later steps say so and write no more.
func TestRestoreAfterAFailedRestore(t *testing.T) {
	restoreFails := func(lose, fail int) (*fakeAppium, *Appium) {
		fake := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits()}}
		device := startIPad(t, fake)
		timing := stepTiming{ctx: context.Background(), action: &protocol.Action{}, mode: SettleStable}
		device.prepare(&timing)
		fake.mu.Lock()
		fake.xcui.loseSettings, fake.xcui.failSettings = lose, fail
		fake.mu.Unlock()
		timing.finish(nil)
		return fake, device
	}
	for _, counts := range [][2]int{{1, 0}, {0, 1}} {
		fake, device := restoreFails(counts[0], counts[1])
		if want := []string{xcuiWaitsOff, xcuiWaitsOn, xcuiWaitsOff, xcuiWaitsOn}; !slices.Equal(settingsWrites(fake), want) || !maps.Equal(fake.xcui.waits, xcuiWaits()) || !device.xcui.known {
			t.Fatalf("lost and failed %v: writes %v, waits %v", counts, settingsWrites(fake), fake.xcui.waits)
		}
	}
	fake, device := restoreFails(0, 2)
	writes := len(settingsWrites(fake))
	result := run(t, device, tap(nil))
	if stepEvidence(t, result)[protocol.DeviceStepIdleWaitIncludedKey] != true || len(settingsWrites(fake)) != writes {
		t.Fatalf("waits in doubt: evidence %v, writes %v", stepEvidence(t, result), settingsWrites(fake))
	}
}

// A run that stops during a step still puts the waits back, once.
func TestRunStopPutsTheIdleWaitsBackOnce(t *testing.T) {
	fake := &fakeAppium{looks: 2, sources: []string{"<same/>"}, xcui: fakeXCUITest{waits: xcuiWaits()}}
	device := startIPad(t, fake)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(400*time.Millisecond, cancel)
	action := tap(nil)
	if result, err := device.Execute(ctx, &action); err != nil || result.Success || result.DeviceTransition {
		t.Fatalf("result %+v, %v", result, err)
	}
	if writes := settingsWrites(fake); !slices.Equal(writes, []string{xcuiWaitsOff, xcuiWaitsOn}) {
		t.Fatalf("writes %v", writes)
	}
}

func TestIdleWaitReadAgainAfterRenewal(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits(), leanRefused: true}}
	device := startIPad(t, fake)
	run(t, device, tap(nil))
	if !device.xcui.fullRead {
		t.Fatal("the lean read was refused, but the session does not read whole screens")
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, tap(nil))
	if !device.SessionLost() {
		t.Fatal("the session was not lost")
	}
	// The new session has settings and a driver of its own.
	fake.mu.Lock()
	fake.xcui.waits, fake.xcui.copies = map[string]float64{"waitForIdleTimeout": 3}, nil
	fake.xcui.leanRefused = false
	fake.commands = nil
	fake.mu.Unlock()
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := run(t, device, tap(nil))
	if writes := settingsWrites(fake); !result.Success || !slices.Equal(writes, []string{"waitForIdleTimeout=0", "waitForIdleTimeout=3"}) {
		t.Fatalf("after the renewal: success %v, writes %v", result.Success, writes)
	}
	if device.xcui.fullRead || stepEvidence(t, result)[protocol.DeviceStepScreenReadKey] != nil {
		t.Fatal("the new session kept the old one's screen read")
	}
}

func TestIdleWaitIncludedIsMarked(t *testing.T) {
	typing := protocol.Action{Type: "appium_type", Target: "Search", Value: "acme"}
	for name, test := range map[string]struct {
		xcui     fakeXCUITest
		action   protocol.Action
		included bool
	}{
		"no settings endpoint":  {action: tap(nil), included: true},
		"writes refused":        {xcui: fakeXCUITest{waits: xcuiWaits(), settingsRefused: true}, action: tap(nil), included: true},
		"writes fail":           {xcui: fakeXCUITest{waits: xcuiWaits(), failSettings: 1000}, action: tap(nil), included: true},
		"answer without them":   {xcui: fakeXCUITest{waits: map[string]float64{"snapshotMaxDepth": 50}}, action: tap(nil), included: true},
		"no settle":             {xcui: fakeXCUITest{waits: xcuiWaits()}, action: typing, included: true},
		"no settle, waits off":  {xcui: fakeXCUITest{waits: map[string]float64{"waitForIdleTimeout": 0}}, action: typing},
		"suspended":             {xcui: fakeXCUITest{waits: xcuiWaits()}, action: tap(nil)},
		"a wait sends no input": {xcui: fakeXCUITest{waits: xcuiWaits()}, action: protocol.Action{Type: "appium_wait", Target: "Search"}},
	} {
		fake := &fakeAppium{xcui: test.xcui}
		device := startIPad(t, fake)
		var writes []string
		for step := range 2 {
			result := run(t, device, test.action)
			evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
			if marked := evidence[protocol.DeviceStepIdleWaitIncludedKey] == true; !result.Success || marked != test.included || slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) != test.included {
				t.Errorf("%s, step %d: success %v, evidence %v, warnings %v", name, step+1, result.Success, evidence, result.WarningCodes)
			}
			// Neither refusal is asked for again.
			if step == 0 {
				writes = settingsWrites(fake)
			} else if again := settingsWrites(fake); test.included && len(again) != len(writes) {
				t.Errorf("%s: writes %v", name, again)
			}
		}
	}
	// A failed step says so too.
	result := run(t, startIPad(t, &fakeAppium{sources: []string{"<same/>"}}), tap(map[string]any{"timeout_ms": float64(1200)}))
	if result.Success || stepEvidence(t, result)[protocol.DeviceStepIdleWaitIncludedKey] != true {
		t.Fatalf("a failed step: %+v", result)
	}
}

// A healthy tap may take 20.5 s with the waits on, so only a longer silence
// is a hung server then.
func TestIdleWaitGivesASilentCommandLonger(t *testing.T) {
	device := startIPad(t, &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits()}})
	if got := device.hungAfter(&stepTiming{waitsOff: true}); got != 11*time.Second {
		t.Fatalf("waits off: %s", got)
	}
	if got := device.hungAfter(&stepTiming{}); got != 30*time.Second {
		t.Fatalf("waits on: %s", got)
	}
	android := &Appium{capabilities: map[string]any{"platformName": "Android"}}
	if got := android.hungAfter(&stepTiming{}); got != 11*time.Second {
		t.Fatalf("Android: %s", got)
	}
}

// The time putting the waits back takes is not the step's, nor is the time
// before the command.
func TestIOSOverheadStaysOutOfTheUITime(t *testing.T) {
	fake := &fakeAppium{readyAfter: 3, xcui: fakeXCUITest{waits: xcuiWaits(), commandHold: 400 * time.Millisecond}}
	result, wall := timedRun(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"}))
	if !result.Success || result.Duration >= 400*time.Millisecond {
		t.Fatalf("success %v in %s", result.Success, result.Duration)
	}
	if got := result.Duration + result.ExcludedTime; got < wall-10*time.Millisecond || got > wall+10*time.Millisecond {
		t.Fatalf("duration %s + excluded %s, want the step's %s", result.Duration, result.ExcludedTime, wall)
	}
}

func TestIOSStableReadsLeaveOutVisibleAndAccessible(t *testing.T) {
	fake := &fakeAppium{sources: []string{"<list/>", "<list/>", "<results/>"}}
	result := run(t, startIPad(t, fake), tap(nil))
	if !result.Success || fake.xcui.leanReads < 4 || fake.xcui.fullReads != 0 || fake.xcui.confirmReads != 0 {
		t.Fatalf("success %v, %d lean, %d full, %d confirming reads", result.Success, fake.xcui.leanReads, fake.xcui.fullReads, fake.xcui.confirmReads)
	}
	if evidence := stepEvidence(t, result); evidence[protocol.DeviceStepScreenReadKey] != nil || evidence["baseline_unavailable"] != nil {
		t.Fatalf("evidence %v", evidence)
	}
	// A change only in what the read leaves out is no change.
	fake = &fakeAppium{sources: []string{`<list visible="true"/>`, `<list visible="false"/>`}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	if result := run(t, startIPad(t, fake), tap(map[string]any{"timeout_ms": float64(1200)})); result.Success {
		t.Fatal("settled on a screen that differs only in its visible attribute")
	}
}

func TestIOSSourceFallbackWhenRefused(t *testing.T) {
	spinner := spinnerScreen(`value="In progress" visible="true"`)
	fake := &fakeAppium{sources: []string{"<list/>", spinner, spinner, "<results/>"}, xcui: fakeXCUITest{leanRefused: true}}
	device := startIPad(t, fake)
	fake.commands = nil
	result := run(t, device, tap(nil))
	if !result.Success || result.Duration < 2*settlePollPause {
		t.Fatalf("success %v in %s, %q", result.Success, result.Duration, result.ErrorMessage)
	}
	evidence := stepEvidence(t, result)
	if evidence[protocol.DeviceStepScreenReadKey] != protocol.DeviceScreenReadFull || evidence["baseline_unavailable"] != nil {
		t.Fatalf("evidence %v", evidence)
	}
	asked := 0
	for _, command := range fake.commands {
		if strings.HasSuffix(command, "/execute/sync") {
			asked++
		}
	}
	// The whole session reads whole screens, which say what is visible.
	fake.mu.Lock()
	fake.commands = nil
	fake.sources = nil
	fake.mu.Unlock()
	if result := run(t, device, tap(nil)); !result.Success || stepEvidence(t, result)[protocol.DeviceStepScreenReadKey] != protocol.DeviceScreenReadFull {
		t.Fatalf("the next step: %+v", result)
	}
	if asked != 2 || slices.ContainsFunc(fake.commands, func(command string) bool { return strings.HasSuffix(command, "/execute/sync") }) || fake.xcui.spinnerLookups != 0 {
		t.Fatalf("the lean read was tried %d times, then %v; %d spinner lookups", asked, fake.commands, fake.xcui.spinnerLookups)
	}
}

// Two failed reads on a session that answered the lean read before are the
// screen's trouble, not a refusal.
func TestIOSFailedReadsDoNotEndTheLeanRead(t *testing.T) {
	fake := &fakeAppium{}
	device := startIPad(t, fake)
	run(t, device, tap(nil))
	fake.mu.Lock()
	fake.sourceErrors = 2
	fake.mu.Unlock()
	result := run(t, device, tap(nil))
	if !result.Success || device.xcui.fullRead || fake.xcui.fullReads != 0 || stepEvidence(t, result)["baseline_unavailable"] != true {
		t.Fatalf("full read %v, %d full reads, evidence %v", device.xcui.fullRead, fake.xcui.fullReads, stepEvidence(t, result))
	}
}

// Without the screen from before the tap, the old screen settles the step, so
// an iPad's step is not timed: it has no UI time and is no transition.
func TestIOSUnreadOldScreenIsNotTimed(t *testing.T) {
	fake := &fakeAppium{sources: []string{"<list/>"}}
	device := startIPad(t, fake)
	run(t, device, tap(nil))
	fake.mu.Lock()
	fake.sourceErrors = 2
	fake.mu.Unlock()
	// The screen never changes, and the step would settle on it.
	result := run(t, device, tap(nil))
	evidence := stepEvidence(t, result)
	if !result.Success || result.DeviceTransition || evidence[protocol.DeviceStepReadyCheckUnavailableKey] != true || evidence[protocol.DeviceStepBaselineUnavailableKey] != true {
		t.Fatalf("success %v, transition %v, evidence %v", result.Success, result.DeviceTransition, evidence)
	}
	if evidence["ui_ms"] != nil || evidence["ui_resolution_ms"] != nil || evidence[protocol.DeviceStepReadyBeforeTapKey] != nil || result.Duration >= device.timing.stable {
		t.Fatalf("timed after all: %s, %v", result.Duration, evidence)
	}
	// Android's step keeps its time, as before.
	android := &fakeAppium{sources: []string{"<list/>"}}
	tablet, err := startAppiumWith(t, android, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	android.mu.Lock()
	android.sourceErrors = 2
	android.mu.Unlock()
	result = run(t, tablet, tap(nil))
	evidence = stepEvidence(t, result)
	if !result.Success || !result.DeviceTransition || evidence["ui_ms"] == nil || evidence[protocol.DeviceStepReadyCheckUnavailableKey] != nil || evidence[protocol.DeviceStepBaselineUnavailableKey] != true {
		t.Fatalf("Android: success %v, transition %v, evidence %v", result.Success, result.DeviceTransition, evidence)
	}
}

func TestIOSSpinnerStillBlocksStable(t *testing.T) {
	spinner := spinnerScreen(`value="In progress" visible="true"`)
	sources := []string{"<list/>"}
	for range 8 {
		sources = append(sources, spinner)
	}
	fake := &fakeAppium{sources: append(sources, "<results/>")}
	result := run(t, startIPad(t, fake), tap(nil))
	if !result.Success || result.Duration < 7*settlePollPause || fake.xcui.spinnerLookups != 8 || fake.xcui.confirmReads != 0 {
		t.Fatalf("success %v in %s, %d lookups, %d confirming reads", result.Success, result.Duration, fake.xcui.spinnerLookups, fake.xcui.confirmReads)
	}
	// One left in the hierarchy off screen does not hold the step.
	hidden := &fakeAppium{sources: []string{"<list/>", spinnerScreen(`value="In progress" visible="false"`)}}
	result, wall := timedRun(t, startIPad(t, hidden), tap(nil))
	if !result.Success || hidden.xcui.confirmReads != 1 || result.Duration > wall-100*time.Millisecond {
		t.Fatalf("a hidden spinner: success %v in %s of %s, %d confirming reads", result.Success, result.Duration, wall, hidden.xcui.confirmReads)
	}
}

func TestIOSHaltedAndTurningSpinner(t *testing.T) {
	halted := `<XCUIElementTypeActivityIndicator value="0" label="Progress halted" visible="true"/>`
	turning := `<XCUIElementTypeActivityIndicator value="1" label="In progress" visible="true"/>`
	stuck := &fakeAppium{sources: []string{"<list/>", "<results>" + halted + turning + "</results>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	result := run(t, startIPad(t, stuck), tap(map[string]any{"timeout_ms": float64(1200)}))
	if result.Success || !strings.Contains(result.ErrorMessage, "still loading") {
		t.Fatalf("a halted spinner hides a turning one: success %v, %q", result.Success, result.ErrorMessage)
	}
	// A halted one alone needs no question.
	done := &fakeAppium{sources: []string{"<list/>", "<results>" + halted + "</results>"}}
	result = run(t, startIPad(t, done), tap(nil))
	if !result.Success || done.xcui.spinnerLookups != 0 || done.xcui.confirmReads != 0 {
		t.Fatalf("a halted spinner: success %v, %d lookups, %d confirming reads", result.Success, done.xcui.spinnerLookups, done.xcui.confirmReads)
	}
	if !strings.Contains(xcuiTurningSpinner, "value == '0'") || !strings.Contains(xcuiTurningSpinner, "'halted'") {
		t.Fatalf("the lookup %q finds halted spinners", xcuiTurningSpinner)
	}
}

// The driver answers a broken lookup as "no such element": before a step
// settles, a read that reports its failure must say no spinner is there.
func TestIOSSpinnerLookupErrorIsNotSettled(t *testing.T) {
	spinner := spinnerScreen(`value="In progress" visible="true"`)
	for _, lookup := range []string{"blind", "fails"} {
		fake := &fakeAppium{sources: []string{"<list/>", spinner}, xcui: fakeXCUITest{waits: noXCUIWaits(), spinnerLookup: lookup}}
		result := run(t, startIPad(t, fake), tap(map[string]any{"timeout_ms": float64(1200)}))
		if result.Success || fake.xcui.confirmReads == 0 {
			t.Fatalf("%s: success %v, %d confirming reads", lookup, result.Success, fake.xcui.confirmReads)
		}
	}
	// The confirming read failing settles nothing either.
	fake := &fakeAppium{sources: []string{"<list/>", spinner}, xcui: fakeXCUITest{waits: noXCUIWaits(), spinnerLookup: "blind", confirmErrors: 1000}}
	result := run(t, startIPad(t, fake), tap(map[string]any{"timeout_ms": float64(1200)}))
	if result.Success || !strings.Contains(result.ErrorMessage, "the screen could not be read") {
		t.Fatalf("success %v, %q", result.Success, result.ErrorMessage)
	}
	// One failure is only asked again.
	hidden := &fakeAppium{sources: []string{"<list/>", spinnerScreen(`value="In progress" visible="false"`)}, xcui: fakeXCUITest{confirmErrors: 1}}
	if result := run(t, startIPad(t, hidden), tap(nil)); !result.Success || hidden.xcui.confirmReads != 2 {
		t.Fatalf("success %v, %d confirming reads", result.Success, hidden.xcui.confirmReads)
	}
}

func TestReadyBeforeTapIsNotTimed(t *testing.T) {
	for _, action := range []protocol.Action{
		tap(map[string]any{"ready": "Results"}),
		{Type: "appium_type", Target: "Search", Value: "acme", Params: map[string]any{"ready": "Results"}},
	} {
		fake := &fakeAppium{clickDelay: 100 * time.Millisecond, xcui: fakeXCUITest{waits: xcuiWaits()}}
		result, wall := timedRun(t, startIPad(t, fake), action)
		evidence := stepEvidence(t, result)
		if !result.Success || result.DeviceTransition || evidence[protocol.DeviceStepReadyBeforeTapKey] != true || evidence["settle"] != SettleReady || fake.readyLooks != 2 {
			t.Fatalf("success %v, transition %v, %d looks, evidence %v", result.Success, result.DeviceTransition, fake.readyLooks, evidence)
		}
		for _, key := range []string{"ui_ms", "ui_resolution_ms", "hub_rtt_ms", protocol.DeviceStepReadyAtFirstLookKey, protocol.DeviceStepIdleWaitIncludedKey} {
			if _, ok := evidence[key]; ok {
				t.Fatalf("a step that was not timed has %s: %v", key, evidence)
			}
		}
		if diff := ms(evidence["command_ms"]) - result.Duration; diff < -time.Millisecond || diff > time.Millisecond {
			t.Fatalf("duration %s, the command took %v ms", result.Duration, evidence["command_ms"])
		}
		if got := result.Duration + result.ExcludedTime; got < wall-10*time.Millisecond || got > wall+10*time.Millisecond {
			t.Fatalf("duration %s + excluded %s, want the step's %s", result.Duration, result.ExcludedTime, wall)
		}
		if !maps.Equal(fake.xcui.waits, xcuiWaits()) {
			t.Fatalf("waits left at %v", fake.xcui.waits)
		}
	}
	// A launch closes or hides the app first: its element is not looked for
	// before it.
	launched := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	result := run(t, startIPad(t, launched), protocol.Action{Type: launchStep, Target: "Results", Params: map[string]any{"mode": "cold", "bundle_id": "com.example.shop"}})
	if evidence := stepEvidence(t, result); !result.Success || launched.readyLooks != 1 || evidence[protocol.DeviceStepReadyBeforeTapKey] != nil || evidence["ui_ms"] == nil {
		t.Fatalf("a launch: success %v after %d looks, evidence %v", result.Success, launched.readyLooks, evidence)
	}
	// Android is not asked and times the step as before.
	android := &fakeAppium{}
	device, err := startAppiumWith(t, android, androidTablet, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	result = run(t, device, tap(map[string]any{"ready": "Results"}))
	if evidence := stepEvidence(t, result); android.readyLooks != 1 || !result.DeviceTransition || evidence["ui_ms"] == nil || evidence[protocol.DeviceStepReadyAtFirstLookKey] != nil {
		t.Fatalf("Android: %d looks, evidence %v", android.readyLooks, evidence)
	}
}

// A screen sliding away still answers the first look before the command; half
// a second later it is gone, so the step is timed.
func TestReadyOnAScreenSlidingAwayIsTimed(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{waits: xcuiWaits(), readyAnswers: []string{"there", "gone", "gone", "there"}}}
	result, wall := timedRun(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"}))
	evidence := stepEvidence(t, result)
	if !result.Success || !result.DeviceTransition || fake.readyLooks != 4 || evidence["ui_ms"] == nil || evidence[protocol.DeviceStepReadyBeforeTapKey] != nil {
		t.Fatalf("success %v, transition %v, %d looks, evidence %v", result.Success, result.DeviceTransition, fake.readyLooks, evidence)
	}
	// The pause between the looks is not the step's time.
	if result.Duration > wall-readyConfirmPause || result.ExcludedTime < readyConfirmPause {
		t.Fatalf("duration %s, excluded %s of %s", result.Duration, result.ExcludedTime, wall)
	}
}

// Only an answered look shows that the element is missing: one that failed
// before the command is repeated once, and when that fails too the step is
// timed only if a look after the command misses the element.
func TestAFailedLookBeforeTheCommand(t *testing.T) {
	for name, test := range map[string]struct {
		answers     []string
		looks       int
		timed       bool
		unavailable any
	}{
		"second look repeated":              {answers: []string{"there", "fails", "there"}, looks: 3},
		"first look repeated":               {answers: []string{"fails", "there", "there"}, looks: 3},
		"repeat says gone":                  {answers: []string{"there", "fails", "gone", "there"}, looks: 4, timed: true},
		"no second answer":                  {answers: []string{"there", "fails", "fails", "there"}, looks: 4, unavailable: true},
		"no answer at all":                  {answers: []string{"fails", "fails", "there"}, looks: 3, unavailable: true},
		"no answer, also after the command": {answers: []string{"fails", "fails", "fails", "there"}, looks: 4, unavailable: true},
		"gone after the command":            {answers: []string{"there", "fails", "fails", "gone", "there"}, looks: 5, timed: true},
	} {
		fake := &fakeAppium{clickDelay: 100 * time.Millisecond, xcui: fakeXCUITest{waits: xcuiWaits(), readyAnswers: test.answers}}
		result, wall := timedRun(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"}))
		evidence := stepEvidence(t, result)
		if !result.Success || fake.taps != 1 || fake.readyLooks != test.looks || result.DeviceTransition != test.timed {
			t.Errorf("%s: success %v, %d taps, %d looks, transition %v", name, result.Success, fake.taps, fake.readyLooks, result.DeviceTransition)
		}
		if (evidence["ui_ms"] != nil) != test.timed || (evidence[protocol.DeviceStepReadyBeforeTapKey] == true) == test.timed || evidence["ready_check_unavailable"] != test.unavailable {
			t.Errorf("%s: evidence %v", name, evidence)
		}
		if diff := ms(evidence["command_ms"]) - result.Duration; !test.timed && (diff < -time.Millisecond || diff > time.Millisecond) {
			t.Errorf("%s: duration %s, the command took %v ms", name, result.Duration, evidence["command_ms"])
		}
		if got := result.Duration + result.ExcludedTime; got < wall-10*time.Millisecond || got > wall+10*time.Millisecond || !maps.Equal(fake.xcui.waits, xcuiWaits()) {
			t.Errorf("%s: duration %s + excluded %s of %s, waits left at %v", name, result.Duration, result.ExcludedTime, wall, fake.xcui.waits)
		}
	}
}

// A run that stops between the two looks sends no command.
func TestRunStopBetweenTheLooksBeforeTheCommand(t *testing.T) {
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: xcuiWaits()}}
	device := startIPad(t, fake)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for looks := 0; looks == 0; time.Sleep(20 * time.Millisecond) {
			fake.mu.Lock()
			looks = fake.readyLooks
			fake.mu.Unlock()
		}
		cancel()
	}()
	action := tap(map[string]any{"ready": "Results"})
	result, err := device.Execute(ctx, &action)
	<-stopped
	if err != nil || result.Success || result.DeviceTransition || result.NotRetryable {
		t.Fatalf("result %+v, %v", result, err)
	}
	if fake.taps != 0 || fake.readyLooks != 1 || !maps.Equal(fake.xcui.waits, xcuiWaits()) || !device.xcui.known {
		t.Fatalf("%d taps, %d looks, waits left at %v", fake.taps, fake.readyLooks, fake.xcui.waits)
	}
}

// A look that failed says nothing about the element: the timing's resolution
// counts from the last one that was answered.
func TestAFailedLookProvesNothing(t *testing.T) {
	ready := tap(map[string]any{"ready": "Results"})
	fake := &fakeAppium{xcui: fakeXCUITest{readyAnswers: []string{"gone", "gone", "fails", "there"}}}
	evidence := stepEvidence(t, run(t, startIPad(t, fake), ready))
	if evidence[protocol.DeviceStepReadyAtFirstLookKey] != true || evidence["ui_resolution_ms"] != evidence["ui_ms"] || ms(evidence["ui_ms"]) < failedLook {
		t.Fatalf("no look answered before the hit: %v", evidence)
	}
	fake = &fakeAppium{clickDelay: 100 * time.Millisecond, xcui: fakeXCUITest{readyAnswers: []string{"gone", "gone", "gone", "fails", "there"}}}
	evidence = stepEvidence(t, run(t, startIPad(t, fake), ready))
	if resolution := ms(evidence["ui_resolution_ms"]); evidence[protocol.DeviceStepReadyAtFirstLookKey] != nil || resolution < failedLook || resolution > ms(evidence["ui_ms"])-100*time.Millisecond {
		t.Fatalf("one look answered before the failed one: %v", evidence)
	}
	// Android counts from the last look, as before.
	android := &fakeAppium{xcui: fakeXCUITest{readyAnswers: []string{"fails", "there"}}}
	device, err := startAppiumWith(t, android, androidTablet, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	if evidence := stepEvidence(t, run(t, device, ready)); ms(evidence["ui_resolution_ms"]) >= failedLook || ms(evidence["ui_ms"]) < failedLook {
		t.Fatalf("Android: %v", evidence)
	}
}

func TestFirstLookResolutionCountsFromSend(t *testing.T) {
	// The looks before the tap miss, the first after it hits.
	fake := &fakeAppium{readyAfter: 2, clickDelay: 200 * time.Millisecond}
	evidence := stepEvidence(t, run(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"})))
	if evidence[protocol.DeviceStepReadyAtFirstLookKey] != true || evidence["ui_resolution_ms"] != evidence["ui_ms"] || ms(evidence["ui_ms"]) < 200*time.Millisecond {
		t.Fatalf("evidence %v", evidence)
	}
	// A later look is resolved by the look before it.
	fake = &fakeAppium{readyAfter: 4, clickDelay: 200 * time.Millisecond}
	evidence = stepEvidence(t, run(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"})))
	if evidence[protocol.DeviceStepReadyAtFirstLookKey] != nil || ms(evidence["ui_resolution_ms"]) >= 200*time.Millisecond {
		t.Fatalf("evidence %v", evidence)
	}
	// A stable step whose first read shows the next screen knows no more.
	fake = &fakeAppium{clickDelay: 200 * time.Millisecond}
	evidence = stepEvidence(t, run(t, startIPad(t, fake), tap(nil)))
	if evidence["ui_resolution_ms"] != evidence["ui_ms"] || evidence[protocol.DeviceStepReadyAtFirstLookKey] != nil {
		t.Fatalf("a stable step: %v", evidence)
	}
	// Android counts from the tap's answer, as before.
	fake = &fakeAppium{clickDelay: 200 * time.Millisecond}
	device, err := startAppiumWith(t, fake, androidTablet, noHubCorrection)
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []map[string]any{{"ready": "Results"}, nil} {
		if evidence := stepEvidence(t, run(t, device, tap(params))); ms(evidence["ui_ms"]) < 200*time.Millisecond || ms(evidence["ui_resolution_ms"]) >= 200*time.Millisecond {
			t.Fatalf("Android: %v", evidence)
		}
	}
}

func TestResolutionNeverExceedsUIMs(t *testing.T) {
	fake := &fakeAppium{readyAfter: 2, clickDelay: 200 * time.Millisecond, statusDelay: 100 * time.Millisecond}
	device, err := startAppium(t, fake, ipad)
	if err != nil {
		t.Fatal(err)
	}
	evidence := stepEvidence(t, run(t, device, tap(map[string]any{"ready": "Results"})))
	if ui, resolution := ms(evidence["ui_ms"]), ms(evidence["ui_resolution_ms"]); ui <= 0 || resolution != ui {
		t.Fatalf("evidence %v", evidence)
	}
}

// No command of the XCUITest timing goes to an Android session.
func TestAndroidSessionGetsNoXCUITestCommand(t *testing.T) {
	fake := &fakeAppium{idleWait: 10000, readyAfter: 1, sourceErrors: 2}
	device, err := startAppiumWith(t, fake, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []protocol.Action{tap(nil), tap(map[string]any{"ready": "Results"}), {Type: "appium_type", Target: "Search", Value: "acme"}} {
		result := run(t, device, action)
		if !result.Success || slices.Contains(result.WarningCodes, protocol.WarningIdleWaitIncluded) || stepEvidence(t, result)[protocol.DeviceStepIdleWaitIncludedKey] != nil {
			t.Fatalf("%s: %+v", action.Type, result)
		}
	}
	x := fake.xcui
	if x.leanReads+x.confirmReads+x.spinnerLookups != 0 || slices.ContainsFunc(settingsWrites(fake), func(write string) bool { return strings.Contains(write, "animation") }) {
		t.Fatalf("%d lean and %d confirming reads, %d spinner lookups, settings %v", x.leanReads, x.confirmReads, x.spinnerLookups, settingsWrites(fake))
	}
}

// While an app zooms open its elements are found but a tap misses them: the
// next command waits, and no measured time includes the wait.
func TestIOSNextStepWaitsForAnOpenedApp(t *testing.T) {
	execute := func(script string, args map[string]any) protocol.Action {
		return protocol.Action{Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
	}
	launch := func(mode string) protocol.Action {
		action := launchAction(mode)
		action.Target = "Search"
		return action
	}
	app := map[string]any{"bundleId": shopApp}
	missed := protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": shopApp, "ready": "Results", "timeout_ms": float64(200)}}
	for name, test := range map[string]struct {
		action        protocol.Action
		waits, failed bool
	}{
		"warm launch":      {action: launch(LaunchWarm), waits: true},
		"cold launch":      {action: launch(LaunchCold), waits: true},
		"activate":         {action: protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": shopApp}}, waits: true},
		"screen not shown": {action: missed, waits: true, failed: true},
		"execute":          {action: execute("mobile:activateApp", app), waits: true},
		"deep link":        {action: execute("mobile: deepLink", map[string]any{"url": "shop://cart"}), waits: true},
		"simctl openurl":   {action: execute("mobile: simctl", map[string]any{"command": "openurl", "args": []any{"shop://cart"}}), waits: true},
		"back in 5 s":      {action: execute("mobile: backgroundApp", map[string]any{"seconds": float64(5)}), waits: true},
		"back at once":     {action: execute("mobile: backgroundApp", map[string]any{"seconds": map[string]any{"timeout": float64(0)}}), waits: true},
		"background":       {action: execute("mobile: backgroundApp", map[string]any{"seconds": float64(-1)})},
		"background bare":  {action: execute("mobile: backgroundApp", nil)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{launch: &fakeLaunch{state: appStateBackground}, readyAfter: 1_000_000, xcui: fakeXCUITest{waits: noXCUIWaits()}}
			device := startShop(t, fake, nil)
			result, wall := timedRun(t, device, test.action)
			if result.Success == test.failed {
				t.Fatalf("success %v: %q", result.Success, result.ErrorMessage)
			}
			// All of the wait is left out, and nothing else of the step.
			if waited := result.ExcludedTime >= appOpeningPause-300*time.Millisecond; waited != test.waits || wall-result.Duration-result.ExcludedTime > 100*time.Millisecond || result.Duration+result.ExcludedTime > wall {
				t.Fatalf("waited %v: %s and excluded %s of %s", waited, result.Duration, result.ExcludedTime, wall)
			}
		})
	}
	// An answer that was lost: the app may be opening all the same.
	lost := &fakeAppium{launch: &fakeLaunch{state: appStateBackground}, dropActivate: true}
	result := run(t, startShop(t, lost, nil), protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": shopApp}})
	if result.Success || result.ExcludedTime < appOpeningPause-300*time.Millisecond || stepEvidence(t, result)[protocol.DeviceStepNoAnswerKey] != true {
		t.Fatalf("answer lost: %q, excluded %s, %v", result.ErrorMessage, result.ExcludedTime, result.ProtocolEvidence)
	}
	// A run that stops ends the wait, and Android has none.
	device := startShop(t, &fakeAppium{}, nil)
	stopping, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if took := device.awaitAppOpening(stopping, time.Now()); took < 40*time.Millisecond || took > appOpeningPause/2 {
		t.Fatalf("a stopping run waited %s", took)
	}
	device.capabilities, device.sessionCapabilities = map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}, nil
	if took := device.awaitAppOpening(context.Background(), time.Now()); took != 0 {
		t.Fatalf("Android waited %s", took)
	}
}

// The app that is started again after a crash opens the same way: the step's
// own command waits for it, outside the step's time.
func TestIOSStepWaitsForTheRelaunchedApp(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning, appStateNotRunning, appStateNotRunning, appStateForeground)
	run(t, device, snap())
	result, wall := timedRun(t, device, snap())
	if !result.Success || activated(fake) != 1 || result.ExcludedTime < appOpeningPause || result.Duration > appOpeningPause/2 || result.Duration+result.ExcludedTime > wall {
		t.Fatalf("%q after %d activations: %s and excluded %s of %s", result.ErrorMessage, activated(fake), result.Duration, result.ExcludedTime, wall)
	}
}

// An app that stops while it opens stopped in front, whichever command
// brought it back, and is a crash; one that never came back is not.
func TestIOSCrashWhileTheAppOpens(t *testing.T) {
	execute := func(script string, args map[string]any) protocol.Action {
		return protocol.Action{Type: "appium_execute", Params: map[string]any{"script": script, "args": args}}
	}
	away := execute("mobile: backgroundApp", map[string]any{"seconds": float64(-1)})
	link := execute("mobile: deepLink", map[string]any{"url": "shop://cart"})
	for name, test := range map[string]struct {
		before *protocol.Action
		action protocol.Action
		states []int
		crash  bool
	}{
		"back after 5 s": {action: execute("mobile: backgroundApp", map[string]any{"seconds": float64(5)}), states: []int{appStateForeground, appStateNotRunning}, crash: true},
		"opened by link": {before: &away, action: link, states: []int{appStateForeground, appStateNotRunning}, crash: true},
		"opened slowly":  {before: &away, action: link, states: []int{appStateBackground, appStateBackground, appStateForeground, appStateNotRunning}, crash: true},
		"never back":     {before: &away, action: link, states: []int{appStateBackground, appStateNotRunning}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			if test.before != nil {
				setStates(fake, appStateBackground)
				run(t, device, *test.before)
			}
			setStates(fake, test.states...)
			result := run(t, device, test.action)
			if crashed := strings.HasPrefix(result.ErrorMessage, protocol.AppCrashPrefix); crashed != test.crash || result.Success == test.crash || (device.crash.crashes == 1) != test.crash {
				t.Fatalf("%q with %d crashes", result.ErrorMessage, device.crash.crashes)
			}
		})
	}
}

// The driver's own reading of backgroundApp's seconds.
func TestIOSBackgroundAppComesBack(t *testing.T) {
	for name, test := range map[string]struct {
		seconds any
		want    bool
	}{
		"number":            {float64(5), true},
		"whole number":      {5, true},
		"0":                 {float64(0), true},
		"negative":          {float64(-1), false},
		"text":              {"5", false},
		"none":              {nil, false},
		"true":              {true, false},
		"timeout":           {map[string]any{"timeout": float64(5000)}, true},
		"timeout as text":   {map[string]any{"timeout": "5000"}, true},
		"no timeout":        {map[string]any{"timeout": nil}, false},
		"negative timeout":  {map[string]any{"timeout": float64(-1)}, false},
		"timeout not a no.": {map[string]any{"timeout": "soon"}, false},
	} {
		if got := comesBack(test.seconds); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The driver answers a lookup that broke as "no such element" too: one such
// answer before the tap does not show that the element was missing.
func TestIOSOneMissBeforeTheTapIsNotEnough(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{readyAnswers: []string{"gone", "there"}}}
	result := run(t, startIPad(t, fake), tap(map[string]any{"ready": "Results"}))
	evidence := stepEvidence(t, result)
	if !result.Success || result.DeviceTransition || evidence[protocol.DeviceStepReadyBeforeTapKey] != true || evidence["ui_ms"] != nil {
		t.Fatalf("success %v, transition %v, evidence %v", result.Success, result.DeviceTransition, evidence)
	}
}

// What a look or a screen read shows may have changed just after it was sent:
// the resolution counts from there, not from its answer.
func TestIOSResolutionCountsFromTheSendOfTheLastMiss(t *testing.T) {
	const hold = 300 * time.Millisecond
	ready := &fakeAppium{xcui: fakeXCUITest{readyAnswers: []string{"gone", "gone", "gone", "there"}, readyHold: hold}}
	stable := &fakeAppium{sources: []string{"<list/>", "<list/>", "<results/>"}, xcui: fakeXCUITest{sourceHold: hold}}
	for name, result := range map[string]*protocol.Result{
		"ready":  run(t, startIPad(t, ready), tap(map[string]any{"ready": "Results"})),
		"stable": run(t, startIPad(t, stable), tap(nil)),
	} {
		resolution, _ := stepEvidence(t, result)["ui_resolution_ms"].(float64)
		if !result.Success || resolution < float64((2*hold).Milliseconds()) {
			t.Errorf("%s: success %v, resolution %v ms, evidence %v", name, result.Success, resolution, stepEvidence(t, result))
		}
	}
}

// A tap tried again reads the old screen while it is being redrawn: two reads
// that differ are no old screen.
func TestIOSRetriedTapDoesNotSettleOnAHalfDrawnScreen(t *testing.T) {
	for name, tc := range map[string]struct {
		sources []string
		timed   bool
	}{
		"redrawing": {[]string{"<list/>", "<half/>", "<list/>"}, false},
		"at rest":   {[]string{"<list/>", "<list/>", "<list/>", "<results/>"}, true},
	} {
		fake := &fakeAppium{sources: tc.sources, staleClicks: 1, xcui: fakeXCUITest{waits: xcuiWaits()}}
		result := run(t, startIPad(t, fake), tap(nil))
		evidence := stepEvidence(t, result)
		if !result.Success || result.DeviceTransition != tc.timed || (evidence[protocol.DeviceStepBaselineUnavailableKey] == true) == tc.timed {
			t.Errorf("%s: success %v, transition %v, evidence %v, %q", name, result.Success, result.DeviceTransition, evidence, result.ErrorMessage)
		}
	}
}

// Two failed lean reads may be a screen in motion: that step reads whole
// screens, and the session does only once it happened to several steps.
func TestIOSFailedReadsBeforeTheFirstLeanOne(t *testing.T) {
	fake := &fakeAppium{}
	device := startIPad(t, fake)
	for step := range leanFallbacks {
		fake.mu.Lock()
		fake.sourceErrors = 2
		fake.mu.Unlock()
		result := run(t, device, tap(nil))
		if !result.Success || stepEvidence(t, result)[protocol.DeviceStepScreenReadKey] != protocol.DeviceScreenReadFull || device.xcui.fullRead != (step == leanFallbacks-1) {
			t.Fatalf("step %d: whole screens for good %v, evidence %v", step, device.xcui.fullRead, stepEvidence(t, result))
		}
	}
}
