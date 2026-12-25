package appium

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	jetsamExit = "specific, status:<RBSProcessExitStatus| domain:jetsam(1) code:per-process-limit(3)>"
	killExit   = "specific, status:<RBSProcessExitStatus| domain:signal(2) code:SIGKILL(9)>"
	inBack     = "crashed while it was in the background"
)

var homeButton = protocol.Action{Type: "appium_execute", Params: map[string]any{"script": "mobile: pressButton", "args": map[string]any{"name": "home"}}}

// paused makes the next step one that follows a pause.
func paused(device *Appium) { device.ios.lookedAt = time.Now().Add(-time.Minute) }

// An app that stops while it is in the background counts only when the log
// says that it crashed: iOS ends healthy apps there.
func TestIOSBackgroundCrashNeedsACrashSignal(t *testing.T) {
	for name, exit := range map[string]string{"SIGSEGV": segvExit, "SIGABRT": abortExit, "memory": jetsamExit, "SIGKILL": killExit, "closed": closedExit, "ended itself": voluntaryExit, "no line": ""} {
		crashes := exit == segvExit || exit == abortExit
		for _, way := range []string{"as it goes there", "in a pause"} {
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			entry := func() {
				if exit != "" {
					logged(fake, 0, boardExit(shopApp, exit))
				}
			}
			var result *protocol.Result
			if way == "as it goes there" {
				entry()
				setStates(fake, appStateForeground, appStateNotRunning)
				result = run(t, device, homeButton)
			} else {
				setStates(fake, appStateBackground)
				run(t, device, snap())
				entry()
				setStates(fake, appStateNotRunning)
				paused(device)
				result = run(t, device, snap())
			}
			if !crashes {
				if !result.Success || device.crash.crashes != 0 || appNote(result) != AppEndedInBackground {
					t.Errorf("%s %s: %d crashes, %q %v", name, way, device.crash.crashes, result.ErrorMessage, appNote(result))
				}
				continue
			}
			if !isCrash(result) || !strings.Contains(result.ErrorMessage, inBack+": iOS says it crashed") || device.crash.crashes != 1 || device.crash.relaunch {
				t.Errorf("%s %s: %d crashes, relaunch %v, %q", name, way, device.crash.crashes, device.crash.relaunch, result.ErrorMessage)
			}
			if again := run(t, device, snap()); !again.Success || device.crash.crashes != 1 {
				t.Errorf("%s %s, again: %d crashes, %q", name, way, device.crash.crashes, again.ErrorMessage)
			}
		}
	}
}

func TestIOSWarmLaunchCountsACrashOnTheWayBack(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	for exit, crashes := range map[string]int{segvExit: 1, jetsamExit: 0} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		logged(fake, 0, boardExit(shopApp, exit))
		setStates(fake, appStateForeground, appStateForeground, appStateNotRunning, appStateForeground)
		result := run(t, device, warm)
		if device.crash.crashes != crashes || result.Success != (crashes == 0) || crashes == 1 && (!strings.Contains(result.ErrorMessage, inBack) || result.DeviceLaunch != "" || device.crash.relaunch) {
			t.Errorf("%s: %d crashes, launch %q, relaunch %v, %q", exit, device.crash.crashes, result.DeviceLaunch, device.crash.relaunch, result.ErrorMessage)
		}
	}
}

// The check before a launch can be answered "in front" just after a crash.
func TestIOSLaunchCountsAStopItReadsItself(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateForeground, appStateNotRunning, appStateNotRunning, appStateNotRunning, appStateForeground)
	result := run(t, device, protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchCold}})
	if !isCrash(result) || device.crash.crashes != 1 {
		t.Fatalf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
	}
}

// A launch that failed without closing the app leaves it one that can crash.
func TestIOSFailedLaunchThatClosedNothing(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	device.launchStateLimit = 100 * time.Millisecond
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	if result := run(t, device, warm); result.Success || !strings.Contains(result.ErrorMessage, "still in front") {
		t.Fatalf("%q", result.ErrorMessage)
	}
	// It was sent away, so it counts only with a crash.
	logged(fake, 0, boardExit(shopApp, segvExit))
	setStates(fake, appStateNotRunning)
	if result := run(t, device, snap()); !isCrash(result) || device.crash.crashes != 1 {
		t.Fatalf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
	}
}

func TestIOSCrashInAPauseIsNotBlamedOnTheNextStep(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	run(t, device, snap())
	fake.mu.Lock()
	fake.xcui.app.crashedAt = time.Now().Add(-time.Second)
	fake.mu.Unlock()
	paused(device)
	result := run(t, device, snap())
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, "before the step began") || device.crash.crashes != 1 || activated(fake) != 1 {
		t.Fatalf("%d crashes, %d starts, %q", device.crash.crashes, activated(fake), result.ErrorMessage)
	}
}

// After a tap that did not settle the app may have left the front: an end for
// memory found after a pause is then no crash.
func TestIOSMemoryEndAfterAnUnsettledTapIsNoCrash(t *testing.T) {
	for name, test := range map[string]struct {
		exit    string
		pause   bool
		crashes int
	}{
		"memory, after a pause":  {jetsamExit, true, 0},
		"crash, after a pause":   {segvExit, true, 1},
		"memory, on the tap too": {jetsamExit, false, 1},
	} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		if !test.pause {
			logged(fake, 0, boardExit(shopApp, test.exit))
			setStates(fake, appStateNotRunning)
		}
		result := run(t, device, tap(map[string]any{"settle": "none"}))
		if test.pause {
			logged(fake, 0, boardExit(shopApp, test.exit))
			setStates(fake, appStateNotRunning, appStateNotRunning, appStateForeground)
			paused(device)
			result = run(t, device, activateShop)
		}
		if device.crash.crashes != test.crashes || result.Success != (test.crashes == 0) {
			t.Errorf("%s: %d crashes, %q", name, device.crash.crashes, result.ErrorMessage)
		}
	}
}

// A crash goes before an app closed from outside: the first event labels the
// step.
func TestCrashIsNamedBeforeAClose(t *testing.T) {
	device := startShop(t, &fakeAppium{}, nil)
	device.crash.pending = []crashEvent{
		{kind: crashKindCrash, app: shopApp, closed: true, front: true, note: closedReason, source: crashSourceAppState},
		{kind: crashKindCrash, app: shopApp, front: true, note: trapReason, source: crashSourceAppState},
	}
	result := run(t, device, snap())
	excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
	if excerpt["note"] != trapReason || excerpt["closed_from_outside"] != nil {
		t.Fatalf("%v", excerpt)
	}
}

// So it is in the evidence of an app behind the one in front.
func TestCrashExcerptNamesACrashBeforeAClose(t *testing.T) {
	closed := crashEvent{kind: crashKindCrash, app: mapsApp, closed: true, note: closedReason}
	crash := crashEvent{kind: crashKindCrash, app: shopApp, note: trapReason}
	if out := crashExcerpt([]crashEvent{closed, crash}, nil); out["app"] != shopApp || out["closed_from_outside"] != nil || out["events"] != 2 {
		t.Fatalf("%v", out)
	}
	if out := crashExcerpt([]crashEvent{closed}, nil); out["closed_from_outside"] != true {
		t.Fatalf("%v", out)
	}
}

func TestIOSNoRestartBeforeAScriptsOwnOpening(t *testing.T) {
	for _, script := range []string{"mobile: launchApp", "mobile: terminateApp"} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		setStates(fake, appStateNotRunning)
		run(t, device, snap())
		setStates(fake)
		next := run(t, device, protocol.Action{Type: "appium_execute", Params: map[string]any{"script": script, "args": map[string]any{"bundleId": shopApp}}})
		if next.ProtocolEvidence[DeviceRelaunchEvidence] != nil || activated(fake) != 0 {
			t.Errorf("%s: %v, %d starts", script, next.ProtocolEvidence[DeviceRelaunchEvidence], activated(fake))
		}
	}
}

// A restart that fails is tried again, three times in all.
func TestFailedRestartIsTriedAgain(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	client := device.driver.client
	device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
		if request.GetBody != nil {
			body, _ := request.GetBody()
			if sent, _ := io.ReadAll(body); strings.Contains(string(sent), "mobile: activateApp") {
				return nil, errors.New("no answer")
			}
		}
		return client.Do(request)
	})}
	setStates(fake, appStateNotRunning)
	run(t, device, snap())
	tries := 0
	for range 5 {
		if result := run(t, device, snap()); result.ProtocolEvidence[DeviceRelaunchEvidence] != nil {
			tries++
		}
	}
	if tries != maxRelaunchTries || device.crash.crashes != 1 {
		t.Fatalf("%d tries, %d crashes", tries, device.crash.crashes)
	}
}

// A wait whose lookups take about the limit and are answered is no freeze,
// and its time holds them.
func TestSlowLookupsInAWaitAreNoFreeze(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, readyAfter: 3}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	client := device.driver.client
	device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
		if strings.HasSuffix(request.URL.Path, "/e2/text") {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"value":"Results"}`))}, nil
		}
		if strings.HasSuffix(request.URL.Path, "/element") {
			select {
			case <-time.After(freezeTime):
			case <-request.Context().Done():
				return nil, context.Cause(request.Context())
			}
		}
		return client.Do(request)
	})}
	result := run(t, device, wait("Results", 10*time.Second))
	if !result.Success || isFreeze(result) || device.crash.notResponding != 0 || result.Duration < 4*freezeTime ||
		stepMark(result, protocol.DeviceStepReadyCheckUnavailableKey) || !device.seesFreezes() {
		t.Fatalf("%q after %s, %d not responding, sees %v, %v", result.ErrorMessage, result.Duration, device.crash.notResponding, device.seesFreezes(), result.ProtocolEvidence)
	}
}

// A frozen app that iOS ended in a pause is counted before the step that
// would close it.
func TestIOSFrozenAppEndedInAPauseIsCountedBeforeAClose(t *testing.T) {
	t.Parallel()
	fake, device := frozenShop(t, fakeFreeze{})
	logged(fake, 0, boardExit(shopApp, segvExit))
	fake.mu.Lock()
	fake.xcui.freeze.until, fake.launch.state = time.Time{}, appStateNotRunning
	fake.mu.Unlock()
	if result := run(t, device, terminateShop); !isCrash(result) || device.crash.crashes != 1 {
		t.Fatalf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
	}
}

// Settings that did not answer as the session opened are not an old driver,
// and no later session claims the zero.
func TestUnreadSettingsAreNotAnOldDriver(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2, xcui: fakeXCUITest{waits: map[string]float64{}}}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	if device.record.FreezeCheckUnavailable != freezeSettingsUnread {
		t.Fatalf("%q", device.record.FreezeCheckUnavailable)
	}
	fake.mu.Lock()
	fake.xcui.waits = freezeWaits()
	fake.mu.Unlock()
	device.markSessionLost(context.Canceled)
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatal(err)
	}
	checked(t, device)
	if !device.freeze.usable || !device.crash.announcedNoHang {
		t.Fatalf("usable %v, no zero %v", device.freeze.usable, device.crash.announcedNoHang)
	}
}
