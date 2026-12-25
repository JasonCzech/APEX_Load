package appium

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

var (
	ipad          = map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest"}
	androidTablet = map[string]any{"platformName": "Android", "appium:automationName": "UiAutomator2"}
)

func timedRun(t *testing.T, device *Appium, action protocol.Action) (*protocol.Result, time.Duration) {
	t.Helper()
	started := time.Now()
	result := run(t, device, action)
	return result, time.Since(started)
}

func stepEvidence(t *testing.T, result *protocol.Result) map[string]any {
	t.Helper()
	evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
	if evidence == nil {
		t.Fatalf("no %s evidence on %+v", DeviceStepEvidence, result.ProtocolEvidence)
	}
	return evidence
}

func ms(value any) time.Duration {
	f, _ := value.(float64)
	return time.Duration(f * float64(time.Millisecond))
}

// The step ends at the first look that finds the ready element, not when
// the tap's command returned, and its overhead is reported apart.
func TestSettleReadyTimesFirstSuccessfulPoll(t *testing.T) {
	// The first two looks come before the tap.
	fake := &fakeAppium{readyAfter: 5}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"ready": "Results"}})
	if !result.Success {
		t.Fatalf("tap failed: %s", result.ErrorMessage)
	}
	evidence := stepEvidence(t, result)
	if evidence["settle"] != SettleReady || fake.readyLooks != 6 {
		t.Fatalf("settle %v after %d looks, want ready after 6", evidence["settle"], fake.readyLooks)
	}
	// Three misses, each followed by a 50 ms pause, come before the hit.
	if result.Duration < 3*settlePollPause || result.Duration > wall {
		t.Fatalf("duration %s for a step of %s, want at least %s", result.Duration, wall, 3*settlePollPause)
	}
	if diff := ms(evidence["ui_ms"]) - result.Duration; diff < -time.Millisecond || diff > time.Millisecond {
		t.Fatalf("ui_ms %v, duration %s", evidence["ui_ms"], result.Duration)
	}
	if got := result.Duration + result.ExcludedTime; got < wall-5*time.Millisecond || got > wall+5*time.Millisecond {
		t.Fatalf("duration %s + excluded %s = %s, want the step's %s", result.Duration, result.ExcludedTime, got, wall)
	}
	if resolution := ms(evidence["ui_resolution_ms"]); resolution <= 0 || resolution > result.Duration {
		t.Fatalf("resolution %s for a perceived %s", resolution, result.Duration)
	}
	if !result.DeviceTransition {
		t.Fatal("a settled tap is not marked a transition")
	}
	if _, ok := evidence["hub_rtt_ms"]; ok {
		t.Fatal("hub_rtt_ms reported with the correction off")
	}
}

// A stable settle ends at the first read of the final screen, not when the
// stable window confirmed it.
func TestSettleStableTimesFirstMatchingRead(t *testing.T) {
	// The first read is the screen before the tap; the next still shows it.
	fake := &fakeAppium{sources: []string{"<list/>", "<list/>", "<spinner/>", "<results/>"}}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(300)})
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success {
		t.Fatalf("tap failed: %s", result.ErrorMessage)
	}
	evidence := stepEvidence(t, result)
	if evidence["settle"] != SettleStable || evidence["probe"] != ProbeSource {
		t.Fatalf("evidence %+v", evidence)
	}
	// The third read showed the final screen after two earlier ones; the
	// reads that confirmed it for 300 ms are overhead.
	if result.Duration < 2*settlePollPause || result.Duration > wall-300*time.Millisecond {
		t.Fatalf("duration %s of a %s step, want the first read of the final screen", result.Duration, wall)
	}
	if fake.sourceReads < 4 {
		t.Fatalf("%d source reads", fake.sourceReads)
	}
}

func TestSettleNeverStableFailsAsTimeout(t *testing.T) {
	fake := &fakeAppium{changing: true, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(900)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || !strings.Contains(result.ErrorMessage, "params.ready") {
		t.Fatalf("a screen that never settles: success %v, %q", result.Success, result.ErrorMessage)
	}
	if !result.DeviceTransition {
		t.Fatal("a missed transition is not marked a transition")
	}
	if !result.NotRetryable {
		t.Fatal("a tap carried out whose screen never settled may be retried, tapping again")
	}
	// Only the crash check's log read after the step is left out.
	if result.ExcludedTime != device.crashCheckTook {
		t.Fatalf("a failed step reported %s excluded, the crash check took %s", result.ExcludedTime, device.crashCheckTook)
	}
}

func TestHubCorrectionSubtractsMedianRTT(t *testing.T) {
	fake := &fakeAppium{readyAfter: 4, statusDelay: 60 * time.Millisecond}
	device, err := startAppium(t, fake, ipad)
	if err != nil {
		t.Fatal(err)
	}
	if device.hubRTT < 60*time.Millisecond || device.hubRTT > time.Second {
		t.Fatalf("hub round trip %s, want about 60 ms", device.hubRTT)
	}
	result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"ready": "Results"}})
	evidence := stepEvidence(t, result)
	if diff := ms(evidence["hub_rtt_ms"]) - device.hubRTT; diff < -time.Millisecond || diff > time.Millisecond {
		t.Fatalf("hub_rtt_ms %v, measured %s", evidence["hub_rtt_ms"], device.hubRTT)
	}
	// Four misses with their pauses take well over the round trip, so the
	// corrected time is the raw time less it.
	if result.Duration <= 0 || slices.Contains(result.WarningCodes, WarningHubRTTExceedsUI) {
		t.Fatalf("duration %s, warnings %v", result.Duration, result.WarningCodes)
	}
	// BeginIteration measures again.
	fake.mu.Lock()
	fake.statusDelay = 0
	fake.mu.Unlock()
	if err := device.BeginIteration(context.Background()); err != nil || device.hubRTT >= 60*time.Millisecond {
		t.Fatalf("after BeginIteration: %s, %v", device.hubRTT, err)
	}
}

func TestHubCorrectionFloorsAtZeroWithWarning(t *testing.T) {
	fake := &fakeAppium{statusDelay: 400 * time.Millisecond, readyAfter: 2}
	device, err := startAppium(t, fake, ipad)
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"ready": "Results"}})
	if !result.Success || result.Duration != 0 || !slices.Contains(result.WarningCodes, WarningHubRTTExceedsUI) {
		t.Fatalf("duration %s, warnings %v, success %v", result.Duration, result.WarningCodes, result.Success)
	}
	if result.ExcludedTime < wall-5*time.Millisecond {
		t.Fatalf("excluded %s of a %s step", result.ExcludedTime, wall)
	}
}

// settle none restores the timing before settle timing: the whole step.
func TestSettleNoneKeepsTheWholeStep(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_settle": "none"})
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success || result.DeviceTransition || result.ExcludedTime != device.crashCheckTook || result.Duration > wall || result.Duration+result.ExcludedTime < wall-5*time.Millisecond {
		t.Fatalf("duration %s of %s, excluded %s, transition %v", result.Duration, wall, result.ExcludedTime, result.DeviceTransition)
	}
	evidence := stepEvidence(t, result)
	if evidence["settle"] != SettleNone || ms(evidence["command_ms"]) <= 0 || fake.sourceReads != 0 {
		t.Fatalf("evidence %+v after %d source reads", evidence, fake.sourceReads)
	}
	// A step's params.settle still settles it.
	result = run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"settle": "stable"}})
	if !result.DeviceTransition || stepEvidence(t, result)["settle"] != SettleStable {
		t.Fatalf("params.settle stable ignored: %+v", result.ProtocolEvidence)
	}
}

func TestOnlyScreenChangingStepsSettleByDefault(t *testing.T) {
	fake := &fakeAppium{readyAfter: 2}
	device, err := startAppium(t, fake, ipad)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []protocol.Action{
		{Type: "appium_type", Target: "Search", Value: "acme"},
		{Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe"}},
		{Type: "appium_screenshot"},
		{Type: "appium_wait", Target: "Search"},
		{Type: "appium_terminate_app", Params: map[string]any{"bundle_id": "com.example"}},
		// An app launch settles only on the ready element it names.
		{Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example"}},
	} {
		// The crash check's log read after a step is left out of it, and
		// is all that is, but for the wait while an activated app opens.
		result := run(t, device, action)
		opening := result.ExcludedTime - device.crashCheckTook
		if opens := opensApp(&action); result.DeviceTransition || opens != (opening > 0) || opening < 0 || opening > appOpeningPause+500*time.Millisecond {
			t.Errorf("%s settled by default, or left %s out", action.Type, opening)
		}
	}
	if fake.sourceReads != 0 {
		t.Fatalf("%d source reads", fake.sourceReads)
	}
	for _, action := range []protocol.Action{
		{Type: "appium_tap", Target: "Search"},
		{Type: "appium_activate_app", Params: map[string]any{"bundle_id": "com.example", "ready": "Results"}},
		{Type: "appium_execute", Params: map[string]any{"script": "mobile: swipe", "settle": "stable"}},
	} {
		if result := run(t, device, action); !result.DeviceTransition {
			t.Errorf("%s did not settle", action.Type)
		}
	}
}

// UiAutomator2 waits for the app to go idle before it answers; a settle
// switches that off while it watches the screen and puts the session's
// value back, so the quiet time is not counted as the step's.
func TestSettleSuspendsTheUiAutomator2IdleWait(t *testing.T) {
	fake := &fakeAppium{idleWait: 10000, sources: []string{"<list/>", "<results/>"}}
	android := map[string]any{"platformName": "iOS", "appium:automationName": "UiAutomator2"}
	device, err := startAppiumWith(t, fake, android, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	if device.idleWait != 10*time.Second {
		t.Fatalf("idle wait read as %s", device.idleWait)
	}
	run(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	run(t, device, protocol.Action{Type: "appium_type", Target: "Query", Value: "dark"})
	var order []string
	for _, command := range fake.commands {
		switch {
		case strings.Contains(command, "/appium/settings "):
			order = append(order, command[strings.LastIndex(command, " ")+1:])
		case strings.HasSuffix(command, "/click"):
			order = append(order, "tap")
		case strings.HasSuffix(command, "/source"):
			if len(order) == 0 || order[len(order)-1] != "read" {
				order = append(order, "read")
			}
		}
	}
	// The screen the tap leaves read while the idle wait is on (a quiet
	// screen), then the wait off before the tap (off the timed path), the
	// screen read after it, back on; the type step does not settle.
	want := []string{"read", "waitForIdleTimeout=0", "tap", "read", "waitForIdleTimeout=10000"}
	if !slices.Equal(order, want) {
		t.Fatalf("settings and reads in order %v, want %v", order, want)
	}
}

// A session on another driver, or a server without the settings endpoint,
// is left as it is.
func TestSettleLeavesOtherDriversIdleWaitAlone(t *testing.T) {
	fake := &fakeAppium{idleWait: 10000}
	device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "Espresso"}, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	run(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	unsettable := &fakeAppium{}
	android, err := startAppiumWith(t, unsettable, map[string]any{"platformName": "iOS", "appium:automationName": "UiAutomator2"}, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, android, protocol.Action{Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("a tap failed without a settings endpoint: %s", result.ErrorMessage)
	}
	for _, command := range append(fake.commands, unsettable.commands...) {
		if strings.HasPrefix(command, "POST ") && strings.Contains(command, "/appium/settings") {
			t.Fatalf("settings changed: %s", command)
		}
	}
}

// A tap that waits on its backend leaves the old screen up: that screen
// staying the same is not the next one settling.
func TestSettleStableWaitsForTheScreenToLeaveTheOldOne(t *testing.T) {
	sources := []string{"<list/>"}
	for range 8 {
		sources = append(sources, "<list/>")
	}
	fake := &fakeAppium{sources: append(sources, "<results/>")}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success || result.Duration < 7*settlePollPause {
		t.Fatalf("success %v in %s, want the eight reads of the old screen counted", result.Success, result.Duration)
	}
}

// A tap whose screen never leaves the old one in its wait fails as a
// timeout: a backend slower than the wait, timed as the tap's command,
// would read as the fastest response of the run.
func TestSettleStableUnchangedScreenFailsAsTimeout(t *testing.T) {
	fake := &fakeAppium{sources: []string{"<same/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(600)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || !strings.Contains(result.ErrorMessage, "did not change") || !result.NotRetryable {
		t.Fatalf("success %v, not retryable %v, %q", result.Success, result.NotRetryable, result.ErrorMessage)
	}
	if result.Duration < wall-50*time.Millisecond {
		t.Fatalf("failed step %s of a %s step", result.Duration, wall)
	}
}

// A command attempt the screen refused (an overlay intercepting the tap)
// reads the screen it leaves again before the next: the overlay gone, the
// old screen is not the next one.
func TestSettleRereadsTheScreenBeforeEachAttempt(t *testing.T) {
	sources := []string{"<overlay/>", "<list/>"}
	for range 6 {
		sources = append(sources, "<list/>")
	}
	fake := &fakeAppium{staleClicks: 1, sources: append(sources, "<results/>")}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success || result.Duration < 5*settlePollPause {
		t.Fatalf("success %v in %s, want the reads of the old screen after the overlay counted", result.Success, result.Duration)
	}
}

// A read that fails while the screen changes is read again.
func TestSettleReadsAgainAfterATransientFailure(t *testing.T) {
	fake := &fakeAppium{sources: []string{"<list/>", "<results/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	// The baseline is read; the next two reads fail.
	run(t, device, protocol.Action{Type: "appium_wait", Target: "Search"})
	fake.mu.Lock()
	fake.sourceReads, fake.sourceErrors = 0, 0
	fake.mu.Unlock()
	device.step = nil
	timing := stepTiming{ctx: context.Background(), mode: SettleStable}
	device.prepare(&timing)
	fake.mu.Lock()
	fake.sourceErrors = 2
	fake.mu.Unlock()
	_ = timing.command(func() error { return nil })
	outcome, err := device.settle(context.Background(), &protocol.Action{Type: "appium_tap"}, SettleStable, timing)
	if err != nil || outcome.at.IsZero() {
		t.Fatalf("settle after failed reads: %+v, %v", outcome, err)
	}
	// A failed read followed by reads of the old screen ends as the screen
	// not changing, not as a read failure.
	fake.mu.Lock()
	fake.sources, fake.sourceReads, fake.sourceErrors = []string{"<results/>"}, 0, 1
	fake.mu.Unlock()
	timing.baseline = sha256.Sum256([]byte("<results/>"))
	if _, err := device.settle(context.Background(), &protocol.Action{Type: "appium_tap", Params: map[string]any{"timeout_ms": float64(300)}}, SettleStable, timing); err == nil || !strings.Contains(err.Error(), "did not change") {
		t.Fatalf("a read failure then the old screen: %v", err)
	}
	// Failing to the end names the read's failure.
	fake.mu.Lock()
	fake.sourceErrors = 1000
	fake.mu.Unlock()
	_, err = device.settle(context.Background(), &protocol.Action{Type: "appium_tap", Params: map[string]any{"timeout_ms": float64(300)}}, SettleStable, timing)
	if err == nil || !strings.HasPrefix(err.Error(), timeoutPrefix) || !strings.Contains(err.Error(), "view hierarchy changed") {
		t.Fatalf("reads failing to the end: %v", err)
	}
}

// A spinner's page source holds still while it turns: the loading screen
// is not the next one, so the step runs to the screen after it.
func TestSettleStableWaitsOutALoadingIndicator(t *testing.T) {
	sources := []string{"<list/>"}
	for range 8 {
		sources = append(sources, `<hierarchy><android.widget.ProgressBar index="0" text="0.0" displayed="true"/></hierarchy>`)
	}
	fake := &fakeAppium{sources: append(sources, `<hierarchy><android.widget.ProgressBar text="0.0" displayed="false"/><results/></hierarchy>`)}
	device, err := startAppiumWith(t, fake, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success || result.Duration < 7*settlePollPause {
		t.Fatalf("success %v in %s, want the eight reads of the spinner counted", result.Success, result.Duration)
	}
	// A spinner that never goes says so.
	spinning := &fakeAppium{sources: []string{"<list/>", `<XCUIElementTypeActivityIndicator type="XCUIElementTypeActivityIndicator" visible="true"/>`}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err = startAppiumWith(t, spinning, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, _ = timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(1500)}})
	if result.Success || !strings.Contains(result.ErrorMessage, "still loading") {
		t.Fatalf("a spinner that never goes: success %v, %q", result.Success, result.ErrorMessage)
	}
	// Page source as UiAutomator2 gives it (attributes cut): a spinner reads
	// 0, a bar a finished screen keeps reads its level.
	for source, want := range map[string]bool{
		`<android.widget.ProgressBar displayed="false"/>`:       false,
		`<android.widget.ProgressBar text="" displayed="true">`: true,
		`<android.widget.ProgressBar index="1" class="android.widget.ProgressBar" text="0.0" resource-id="com.android.settings:id/progress_bar_animation" displayed="true" window-id="14" />`: true,
		`<android.widget.ProgressBar index="1" class="android.widget.ProgressBar" text="46.0" resource-id="android:id/progress" displayed="true" window-id="14" />`:                           false,
		`<android.widget.ProgressBar text="100.0" displayed="true"/><android.widget.ProgressBar text="0.0" displayed="true"/>`:                                                                true,
		`<XCUIElementTypeActivityIndicator type="XCUIElementTypeActivityIndicator" visible="false"/>`:                                                                                         false,
		`<XCUIElementTypeActivityIndicator value="0" name="busy" label="Progress halted" visible="true"/>`:                                                                                    false,
		`<XCUIElementTypeActivityIndicator value="0" name="busy" label="Angehalten" visible="true"/>`:                                                                                         false,
		`<XCUIElementTypeActivityIndicator value="1" name="busy" label="In progress" visible="true"/>`:                                                                                        true,
		`<XCUIElementTypeActivityIndicator value="Progress halted" visible="true"/>`:                                                                                                          false,
		`<android.widget.ProgressBar class="android.widget.ProgressBar" visible="true"/>`:                                                                                                     false,
		`<android.widget.TextView text="ProgressBar displayed=&quot;true&quot;" displayed="true"/>`:                                                                                           false,
	} {
		if got := showsLoadingIndicator(source); got != want {
			t.Errorf("showsLoadingIndicator(%s) = %v, want %v", source, got, want)
		}
	}
	// A refresh: a spinner, then the same list again. The step is timed to
	// the list's return, not failed as a screen that never changed.
	back := &fakeAppium{sources: []string{"<list/>", "<list/>", `<android.widget.ProgressBar text="0.0" displayed="true"/>`, `<android.widget.ProgressBar text="0.0" displayed="true"/>`, "<list/>"}}
	device, err = startAppiumWith(t, back, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result, _ = timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(1500)}})
	if !result.Success || result.Duration < 2*settlePollPause {
		t.Fatalf("a refresh: success %v in %s, %q", result.Success, result.Duration, result.ErrorMessage)
	}
}

// A bar with a level is screen content: a page-load bar that pauses for
// the stable window settles the step there, as any screen holding still
// does (params.ready names the loaded screen instead).
func TestSettleStableCountsALevelBarAsContent(t *testing.T) {
	bar := func(level string) string {
		return `<hierarchy><android.widget.ProgressBar text="` + level + `" resource-id="app:id/load" displayed="true"/></hierarchy>`
	}
	for name, sources := range map[string][]string{
		"storage bar at rest":  {"<list/>", bar("46.0")},
		"compose bar 0..1":     {"<list/>", bar("0.12"), bar("0.46")},
		"animated to a level":  {"<list/>", bar("12.0"), bar("46.0")},
		"two bars with levels": {"<list/>", `<hierarchy>` + bar("20.0") + bar("80.0") + `</hierarchy>`},
	} {
		fake := &fakeAppium{sources: sources}
		device, err := startAppiumWith(t, fake, androidTablet, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
		if err != nil {
			t.Fatal(err)
		}
		if result, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(1500)}}); !result.Success {
			t.Errorf("%s: %q", name, result.ErrorMessage)
		}
	}
}

// A short step wait (a tap that dismisses a popup if one is there) still
// leaves the screen room to hold for the stable window.
func TestSettleStableHasRoomBeyondAShortStepWait(t *testing.T) {
	// The element is there at once (the fake shows it from its third look).
	fake := &fakeAppium{looks: 2}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	if result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(400)}}); !result.Success {
		t.Fatalf("a tap with a 400 ms wait and a 500 ms window: %s", result.ErrorMessage)
	}
}

// A failed step is a missed transition only once its command reached the
// device: one whose element was never found, or whose command the server
// refused, moved nothing.
func TestFailedStepIsATransitionOnlyOnceItsCommandReachedTheDevice(t *testing.T) {
	notFound := &fakeAppium{}
	device, err := startAppiumWith(t, notFound, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Login", Params: map[string]any{"timeout_ms": float64(300)}})
	if result.Success || result.DeviceTransition || notFound.taps != 0 {
		t.Fatalf("element never found: success %v, transition %v, %d taps", result.Success, result.DeviceTransition, notFound.taps)
	}

	// The fake shows the element from its third look: found at once.
	refused := &fakeAppium{looks: 2, staleClicks: 1000}
	device, err = startAppiumWith(t, refused, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(400)}})
	if result.Success || result.DeviceTransition || result.NotRetryable || refused.taps != 0 || refused.staleClicks == 1000 {
		t.Fatalf("command refused: success %v, transition %v, not retryable %v, %d taps, %d refusals left", result.Success, result.DeviceTransition, result.NotRetryable, refused.taps, refused.staleClicks)
	}

	// The tap carried out, its screen never came: a missed transition.
	unchanged := &fakeAppium{looks: 2, sources: []string{"<same/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err = startAppiumWith(t, unchanged, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result = run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(400)}})
	if result.Success || !result.DeviceTransition || unchanged.taps != 1 {
		t.Fatalf("screen never came: success %v, transition %v, %d taps", result.Success, result.DeviceTransition, unchanged.taps)
	}
}

// A failed read of the screen before the command is read once more: the
// old screen must still change before the step settles.
func TestSettleStableReadsTheBaselineAgainOnce(t *testing.T) {
	sources := []string{"<list/>"}
	for range 6 {
		sources = append(sources, "<list/>")
	}
	fake := &fakeAppium{sources: append(sources, "<results/>"), sourceErrors: 1}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success || result.Duration < 5*settlePollPause || fake.sourceErrors != 0 {
		t.Fatalf("success %v in %s (%d read errors left), want the reads of the old screen counted", result.Success, result.Duration, fake.sourceErrors)
	}
	if _, marked := stepEvidence(t, result)["baseline_unavailable"]; marked {
		t.Fatalf("a baseline read on the second try is marked unavailable: %+v", result.ProtocolEvidence)
	}
}

// When no read of the screen before the command works, the old screen
// can settle the step, so its evidence says the time is unverified.
func TestSettleStableMarksAnUnreadBaseline(t *testing.T) {
	// Two lean reads, then the plain read that tells whether the server
	// takes the lean one.
	fake := &fakeAppium{sources: []string{"<list/>"}, sourceErrors: 3}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(1500)}})
	if !result.Success {
		t.Fatalf("tap failed: %s", result.ErrorMessage)
	}
	if evidence := stepEvidence(t, result); evidence["baseline_unavailable"] != true || fake.sourceErrors != 0 {
		t.Fatalf("evidence %+v with %d read errors left, want baseline_unavailable", evidence, fake.sourceErrors)
	}
	// A ready settle has no baseline and is never marked.
	ready := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"ready": "Results"}})
	if _, marked := stepEvidence(t, ready)["baseline_unavailable"]; marked {
		t.Fatalf("a ready settle is marked: %+v", ready.ProtocolEvidence)
	}
}

// A tap sent that got no answer (the connection closed after the request)
// may have been carried out: the step fails, a retry must not tap again,
// and the step is a missed transition. Without settle timing too.
func TestStepSentWithoutAnAnswerIsNotRetried(t *testing.T) {
	for _, params := range []map[string]any{
		{"timeout_ms": float64(400)},
		{"timeout_ms": float64(400), "settle": SettleNone},
	} {
		fake := &fakeAppium{looks: 2, dropClicks: 1}
		device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
		if err != nil {
			t.Fatal(err)
		}
		result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: params})
		// The dropped click's handler may still be running: read under its lock.
		fake.mu.Lock()
		taps, dropClicks := fake.taps, fake.dropClicks
		fake.mu.Unlock()
		if result.Success || !result.NotRetryable || taps != 1 || dropClicks != 0 {
			t.Fatalf("%v: success %v, not retryable %v, %d taps (%q)", params, result.Success, result.NotRetryable, taps, result.ErrorMessage)
		}
		if want := params["settle"] != SettleNone; result.DeviceTransition != want {
			t.Fatalf("%v: transition %v, want %v", params, result.DeviceTransition, want)
		}
	}
}

// neverConnects answers the clicks as a connection that could not be made.
type neverConnects struct {
	next http.RoundTripper
	err  error
}

func (n neverConnects) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/click") {
		return nil, n.err
	}
	return n.next.RoundTrip(req)
}

// A tap whose connection was never made (refused, or the host not found)
// never left: the step may be retried and moved no screen.
func TestStepThatNeverConnectedIsRetryableAndNoTransition(t *testing.T) {
	for name, cause := range map[string]error{
		"refused":   &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
		"dns":       &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "hub.invalid", IsNotFound: true}},
		"bare dns":  &net.DNSError{Err: "no such host", Name: "hub.invalid", IsNotFound: true},
		"via proxy": &net.OpError{Op: "proxyconnect", Net: "tcp", Err: syscall.ECONNREFUSED},
	} {
		fake := &fakeAppium{looks: 2}
		device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
		if err != nil {
			t.Fatal(err)
		}
		device.driver.client.Transport = neverConnects{next: device.driver.client.Transport, err: cause}
		result := run(t, device, protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(400)}})
		if result.Success || result.NotRetryable || result.DeviceTransition || fake.taps != 0 {
			t.Fatalf("%s: success %v, not retryable %v, transition %v, %d taps (%q)", name, result.Success, result.NotRetryable, result.DeviceTransition, fake.taps, result.ErrorMessage)
		}
	}
}

// commandReached reads the errors a real request gives: a closed port is a
// dial failure (never left); a dropped connection after the request is no
// answer (may have reached); a server's error answer is a refusal.
func TestCommandReachedClassifiesRealErrors(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := listener.Addr().String()
	_ = listener.Close()
	driver, err := newWebDriver("http://"+closed, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dialErr := driver.elementCommand(ctx, "s1", "e1", "click", map[string]any{}, nil)
	if dialErr == nil || commandReached(ctx, dialErr) {
		t.Fatalf("closed port: %v counted as reached", dialErr)
	}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, true},
		{&url.Error{Op: "Post", URL: "http://hub/x", Err: errors.New("EOF")}, true},
		{fmt.Errorf("appium POST /x: %w", &url.Error{Op: "Post", URL: "http://hub/x", Err: &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}}), true},
		{&url.Error{Op: "Post", URL: "http://hub/x", Err: context.DeadlineExceeded}, true},
		{&webdriverError{status: 404, code: "stale element reference"}, false},
		{&url.Error{Op: "Post", URL: "http://hub/x", Err: &net.DNSError{Err: "no such host", Name: "hub"}}, false},
	} {
		if got := commandReached(ctx, tc.err); got != tc.want {
			t.Fatalf("commandReached(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if commandReached(stopped, &url.Error{Op: "Post", URL: "http://hub/x", Err: context.Canceled}) {
		t.Fatal("a command the run stopped counted as reached")
	}
}

// A run stop during the tap or during its settle says nothing about the
// screen: the step is no transition (and not marked unretryable for an
// answer that never came).
func TestRunStopDuringCommandOrSettleIsNoTransition(t *testing.T) {
	execute := func(device *Appium, stopAfter time.Duration) *protocol.Result {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stop := time.AfterFunc(stopAfter, cancel)
		defer stop.Stop()
		result, err := device.Execute(ctx, &protocol.Action{Type: "appium_tap", Target: "Search", Params: map[string]any{"timeout_ms": float64(3000)}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	slow := &fakeAppium{looks: 2, clickDelay: 600 * time.Millisecond}
	device, err := startAppiumWith(t, slow, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result := execute(device, 200*time.Millisecond)
	if result.Success || result.DeviceTransition || result.NotRetryable {
		t.Fatalf("stopped during the tap: success %v, transition %v, not retryable %v (%q)", result.Success, result.DeviceTransition, result.NotRetryable, result.ErrorMessage)
	}

	// The tap carried out, the screen never settles, the run stops.
	unchanged := &fakeAppium{looks: 2, sources: []string{"<same/>"}, xcui: fakeXCUITest{waits: noXCUIWaits()}}
	device, err = startAppiumWith(t, unchanged, ipad, map[string]any{"appium_timing_hub_correction": false, "appium_timing_stable_ms": float64(100)})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	result = execute(device, 400*time.Millisecond)
	if result.Success || result.DeviceTransition || unchanged.taps != 1 || time.Since(started) > 2*time.Second {
		t.Fatalf("stopped during the settle: success %v, transition %v, %d taps after %s (%q)", result.Success, result.DeviceTransition, unchanged.taps, time.Since(started), result.ErrorMessage)
	}
}

// A step's timing names when its command went out: after the lookup that
// waited for its element, so the run report places its UI time from there.
// A step whose command was never sent names no such time.
func TestStepEvidenceNamesWhenItsCommandWasSent(t *testing.T) {
	// "Search" shows on the third look.
	fake := &fakeAppium{}
	device, err := startAppiumWith(t, fake, ipad, map[string]any{"appium_timing_hub_correction": false})
	if err != nil {
		t.Fatal(err)
	}
	result, wall := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Search"})
	if !result.Success {
		t.Fatalf("tap failed: %s", result.ErrorMessage)
	}
	evidence := stepEvidence(t, result)
	offset := ms(evidence[DeviceStepSentOffsetKey])
	if offset < 2*elementPollInterval || offset > wall {
		t.Fatalf("sent %s after the start of a %s step whose element showed on the third look", offset, wall)
	}
	if ui := ms(evidence["ui_ms"]); offset+ui > wall+time.Millisecond {
		t.Fatalf("sent at %s plus a UI time of %s is past the step's %s", offset, ui, wall)
	}

	missing, _ := timedRun(t, device, protocol.Action{Type: "appium_tap", Target: "Nowhere", Params: map[string]any{"timeout_ms": float64(300)}})
	if missing.Success {
		t.Fatal("a tap on a missing element succeeded")
	}
	if timing, _ := missing.ProtocolEvidence[DeviceStepEvidence].(map[string]any); timing[DeviceStepSentOffsetKey] != nil {
		t.Fatalf("a step that sent nothing names a send time: %v", timing)
	}
}
