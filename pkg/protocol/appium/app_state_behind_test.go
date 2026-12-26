package appium

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

func activateApp(bundle string) protocol.Action {
	return protocol.Action{Name: "Open", Type: "appium_activate_app", Params: map[string]any{"bundle_id": bundle}}
}

func appIs(fake *fakeAppium, app string, state int) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.xcui.app.stateOf == nil {
		fake.xcui.app.stateOf = map[string]int{}
	}
	fake.xcui.app.stateOf[app] = state
}

func asksFor(fake *fakeAppium, app string) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	count := 0
	for _, asked := range fake.xcui.app.asked {
		if asked == app {
			count++
		}
	}
	return count
}

// behindMaps is a session whose script left the shop for Maps.
func behindMaps(t *testing.T) (*fakeAppium, *Appium) {
	t.Helper()
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	appIs(fake, shopApp, appStateBackground)
	if result := run(t, device, activateApp(mapsApp)); !result.Success || device.ios.name != mapsApp {
		t.Fatalf("%q, %s in front", result.ErrorMessage, device.ios.name)
	}
	return fake, device
}

// A crash of the app that the script left for another one counts and is shown
// on the step, which does not fail; iOS ending it there is none.
func TestIOSCrashOfAnAppBehindIsCounted(t *testing.T) {
	for name, exit := range map[string]string{"crash": segvExit, "memory": jetsamExit, "SIGKILL": killExit, "closed": closedExit} {
		fake, device := behindMaps(t)
		logged(fake, 0, boardExit(shopApp, exit))
		appIs(fake, shopApp, appStateNotRunning)
		result := run(t, device, snap())
		crash, shown := result.ProtocolEvidence[DeviceBackgroundCrashEvidence].(map[string]any)
		want := 0
		if name == "crash" {
			want = 1
		}
		if !result.Success || device.crash.crashes != want || shown != (want == 1) || device.crash.relaunch || shown && crash["app"] != shopApp {
			t.Errorf("%s: %d crashes, %v, %q", name, device.crash.crashes, crash, result.ErrorMessage)
		}
		if run(t, device, snap()); device.crash.crashes != want {
			t.Errorf("%s: counted %d times", name, device.crash.crashes)
		}
	}
}

// It is looked for before the script opens the app again, also once the script
// closed the app in front, and as the virtual user ends.
func TestIOSCrashOfAnAppBehindIsFoundBeforeItOpensAgain(t *testing.T) {
	for _, way := range []string{"opened", "opened, none in front", "flush"} {
		fake, device := behindMaps(t)
		if way == "opened, none in front" {
			run(t, device, protocol.Action{Type: "appium_terminate_app", Params: map[string]any{"bundle_id": mapsApp}})
			appIs(fake, mapsApp, appStateNotRunning)
		}
		logged(fake, 0, boardExit(shopApp, abortExit))
		appIs(fake, shopApp, appStateNotRunning)
		if way == "flush" {
			device.flushCrashes()
		} else {
			result := run(t, device, activateApp(shopApp))
			if result.ProtocolEvidence[DeviceBackgroundCrashEvidence] == nil {
				t.Errorf("%s: %q %v", way, result.ErrorMessage, result.ProtocolEvidence)
			}
		}
		if device.crash.crashes != 1 {
			t.Errorf("%s: %d crashes", way, device.crash.crashes)
		}
	}
}

// An app behind that the script closed did not crash, and is not asked about
// on the next step.
func TestIOSAppBehindClosedByTheScript(t *testing.T) {
	fake, device := behindMaps(t)
	appIs(fake, shopApp, appStateNotRunning)
	logged(fake, 0, boardExit(shopApp, segvExit))
	setStates(fake)
	// The check before the close finds the crash; one after it is the script's.
	run(t, device, terminateShop)
	before, asked := device.crash.crashes, asksFor(fake, shopApp)
	logged(fake, 0, boardExit(shopApp, segvExit))
	run(t, device, snap())
	if before != 1 || device.crash.crashes != 1 || asksFor(fake, shopApp) != asked {
		t.Fatalf("%d then %d crashes, %d more asks", before, device.crash.crashes, asksFor(fake, shopApp)-asked)
	}
}

// Both apps crash between two checks: the read of the log for one also holds
// the end of the other.
func TestIOSBothAppsCrash(t *testing.T) {
	fake, device := behindMaps(t)
	logged(fake, 0, boardExit(shopApp, segvExit))
	logged(fake, 0, boardExit(mapsApp, abortExit))
	appIs(fake, shopApp, appStateNotRunning)
	appIs(fake, mapsApp, appStateNotRunning)
	result := run(t, device, snap())
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, mapsApp+" stopped: iOS says it crashed: SIGABRT") || device.crash.crashes != 2 || result.ProtocolEvidence[DeviceBackgroundCrashEvidence] == nil {
		t.Fatalf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
	}
}

// Only the script's own server shows why an app ended, so a device cloud is not
// asked about an app behind.
func TestIOSAppBehindOnACloud(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	device.ownIOS = false
	run(t, device, activateApp(mapsApp))
	asked := asksFor(fake, shopApp)
	run(t, device, snap())
	if len(device.ios.behind) != 0 || asksFor(fake, shopApp) != asked {
		t.Fatalf("%d asks", asksFor(fake, shopApp)-asked)
	}
}

// processes makes the app in front answer with another process id once it was
// sent away.
func processes(device *Appium, fake *fakeAppium, onReopen int, exit string) {
	device.ios.process = shopPID
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.xcui.freeze.reopenPID = onReopen
	if exit != "" {
		fake.xcui.syslog.lines = append(fake.xcui.syslog.lines, syslogLine{time.Now(), boardExit(shopApp, exit)})
	}
}

// A warm launch that brought up a new process was a cold one, although the app
// never answered that it was not running. A crash logged for it is counted.
func TestIOSWarmLaunchOfAnAppThatEndedUnseen(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	for name, test := range map[string]struct {
		pid     int
		exit    string
		crashes int
		counted string
	}{
		"same process": {shopPID, "", 0, LaunchWarm},
		"memory":       {shopPID + 7, jetsamExit, 0, LaunchCold},
		"crash":        {shopPID + 7, segvExit, 1, ""},
	} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		processes(device, fake, test.pid, test.exit)
		setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
		result := run(t, device, warm)
		if device.crash.crashes != test.crashes || result.Success != (test.crashes == 0) || result.DeviceLaunch != test.counted {
			t.Errorf("%s: %d crashes, launch %q, %q", name, device.crash.crashes, result.DeviceLaunch, result.ErrorMessage)
			continue
		}
		if test.crashes == 1 {
			if !isCrash(result) || !strings.Contains(result.ErrorMessage, "SIGSEGV") || strings.Contains(result.ErrorMessage, "not running") {
				t.Errorf("%s: %q", name, result.ErrorMessage)
			}
			// The app runs again already.
			opened := activated(fake)
			if after := run(t, device, snap()); !after.Success || activated(fake) != opened || device.crash.crashes != 1 {
				t.Errorf("%s: started again, %q", name, after.ErrorMessage)
			}
			continue
		}
		want := protocol.DeviceMetricLaunchWarmMs
		if test.counted == LaunchCold {
			want = protocol.DeviceMetricLaunchColdMs
		}
		if metric, _ := launchMeasure(t, result); metric != want || launchEvidence(t, result)["counted_as"] != test.counted {
			t.Errorf("%s: %s, %v", name, metric, launchEvidence(t, result))
		}
		if logReads(fake) != 0 && test.pid == shopPID {
			t.Errorf("%s: %d reads of the log", name, logReads(fake))
		}
	}
}

// The process is asked for before the app is sent away and after it is back.
func TestIOSWarmLaunchNotesTheProcess(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
	opened := fake.xcui.freeze.infoAsks
	run(t, device, protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}})
	if fake.xcui.freeze.infoAsks-opened != 2 || device.ios.process != shopPID {
		t.Fatalf("%d asks, known %v", fake.xcui.freeze.infoAsks, device.ios.process == shopPID)
	}
}

// So is a crash while mobile: backgroundApp waits, which brings the app back.
func TestIOSCrashWhileBackgroundAppWaits(t *testing.T) {
	away := protocol.Action{Name: "Away", Type: "appium_execute", Params: map[string]any{"script": "mobile: backgroundApp", "args": map[string]any{"seconds": float64(5)}}}
	for exit, crashes := range map[string]int{segvExit: 1, jetsamExit: 0} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		processes(device, fake, shopPID+7, exit)
		result := run(t, device, away)
		if device.crash.crashes != crashes || isCrash(result) != (crashes == 1) {
			t.Errorf("%s: %d crashes, %q", exit, device.crash.crashes, result.ErrorMessage)
		}
	}
}

// Also when the launch then fails, as the app opens on another screen than the
// one that the step waits for. iOS ending the app is still no crash.
func TestIOSCrashDuringAWarmLaunchThatFails(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Orders", Params: map[string]any{"mode": LaunchWarm, "timeout_ms": float64(300)}}
	for exit, crashes := range map[string]int{segvExit: 1, jetsamExit: 0} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		processes(device, fake, shopPID+7, exit)
		setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
		result := run(t, device, warm)
		if result.Success || device.crash.crashes != crashes || isCrash(result) != (crashes == 1) || result.DeviceLaunch != LaunchWarm {
			t.Errorf("%s: %d crashes, launch %q, %q", exit, device.crash.crashes, result.DeviceLaunch, result.ErrorMessage)
		}
		if crashes == 1 && (!strings.Contains(result.ErrorMessage, "SIGSEGV") || !strings.Contains(result.ErrorMessage, "the step's own error")) {
			t.Errorf("%q", result.ErrorMessage)
		}
	}
}

// An app that came back to the front without a step that opened it is the one
// expected there: its end counts, whatever ended it, and it is started again.
func TestIOSAppBehindThatCameBackIsInFront(t *testing.T) {
	for name, back := range map[string]int{"back": appStateForeground, "still behind": appStateBackground} {
		fake, device := behindMaps(t)
		appIs(fake, mapsApp, appStateBackground)
		appIs(fake, shopApp, back)
		if result := run(t, device, snap()); !result.Success {
			t.Fatalf("%s: %q", name, result.ErrorMessage)
		}
		logged(fake, 0, boardExit(shopApp, jetsamExit))
		appIs(fake, shopApp, appStateNotRunning)
		result, opened := run(t, device, snap()), activated(fake)
		run(t, device, snap())
		crashes, front, starts := 0, mapsApp, 0
		if back == appStateForeground {
			crashes, front, starts = 1, shopApp, 1
		}
		if device.crash.crashes != crashes || isCrash(result) != (crashes == 1) || device.ios.name != front || activated(fake)-opened != starts {
			t.Errorf("%s: %d crashes, %s in front, %d starts, %q", name, device.crash.crashes, device.ios.name, activated(fake)-opened, result.ErrorMessage)
		}
	}
	// Two apps side by side are both in front: the one opened last stays.
	fake, device := behindMaps(t)
	appIs(fake, shopApp, appStateForeground)
	if run(t, device, snap()); device.ios.name != mapsApp {
		t.Errorf("%s in front", device.ios.name)
	}
}

// One that did not run as the script left it, or that the script closed behind,
// is followed too when a link in the other app opens it: its crash counts and it
// is started again.
func TestIOSClosedAppThatALinkOpens(t *testing.T) {
	closeShop := func(t *testing.T, fake *fakeAppium, device *Appium) {
		run(t, device, terminateShop)
		appIs(fake, shopApp, appStateNotRunning)
	}
	for name, leave := range map[string]func(*testing.T, *fakeAppium, *Appium){
		"closed, then left": func(t *testing.T, fake *fakeAppium, device *Appium) {
			closeShop(t, fake, device)
			run(t, device, activateApp(mapsApp))
		},
		"left, then closed": func(t *testing.T, fake *fakeAppium, device *Appium) {
			appIs(fake, shopApp, appStateBackground)
			run(t, device, activateApp(mapsApp))
			closeShop(t, fake, device)
		},
		"ended by iOS": func(t *testing.T, fake *fakeAppium, device *Appium) {
			appIs(fake, shopApp, appStateBackground)
			run(t, device, snap())
			appIs(fake, shopApp, appStateNotRunning)
			run(t, device, snap())
			run(t, device, activateApp(mapsApp))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			leave(t, fake, device)
			run(t, device, snap())
			if device.ios.name != mapsApp || device.crash.crashes != 0 {
				t.Fatalf("%s in front, %d crashes", device.ios.name, device.crash.crashes)
			}
			// Right after a close the app may still answer.
			for i := range device.ios.behind {
				if s := &device.ios.behind[i]; !s.closedAt.IsZero() {
					s.closedAt = time.Now().Add(-closingApp)
				}
			}
			appIs(fake, mapsApp, appStateBackground)
			appIs(fake, shopApp, appStateForeground)
			if result := run(t, device, snap()); !result.Success || device.ios.name != shopApp || appNote(result) != nil {
				t.Fatalf("%s in front, %v, %q", device.ios.name, appNote(result), result.ErrorMessage)
			}
			logged(fake, 0, boardExit(shopApp, segvExit))
			appIs(fake, shopApp, appStateNotRunning)
			result, opened := run(t, device, snap()), activated(fake)
			after := run(t, device, snap())
			if !isCrash(result) || device.crash.crashes != 1 || !after.Success || activated(fake) != opened+1 {
				t.Errorf("%d crashes, %d starts, %q, %q", device.crash.crashes, activated(fake)-opened, result.ErrorMessage, after.ErrorMessage)
			}
		})
	}
}

// A frozen app whose close is in doubt may still answer that it is in front. It
// is not followed there, as its end is the script's.
func TestIOSFrozenAppBehindInClosingIsNotFollowed(t *testing.T) {
	fake, device := behindMaps(t)
	run(t, device, terminateShop)
	device.ios.behind[0].closedAt = time.Now().Add(-time.Minute)
	device.freeze.behind = iosApp{name: shopApp, pid: shopPID, frozenAt: time.Now(), givenUpAt: time.Now()}
	appIs(fake, mapsApp, appStateBackground)
	appIs(fake, shopApp, appStateForeground)
	asked := asksFor(fake, shopApp)
	if run(t, device, snap()); device.ios.name != mapsApp || asksFor(fake, shopApp) != asked {
		t.Errorf("%s in front, %d asks", device.ios.name, asksFor(fake, shopApp)-asked)
	}
}

// An app last seen in front that stops counts as a crash and is started again,
// whatever ended it and whatever is in front by the time APEX asks: the other app
// may be there only because this one stopped.
func TestIOSStopInFrontCountsWhateverIsInFrontAfterIt(t *testing.T) {
	tap := protocol.Action{Name: "Tap", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(5000), "ready": "Results"}}
	beside := func(t *testing.T, fake *fakeAppium, device *Appium) {
		appIs(fake, shopApp, appStateForeground)
		run(t, device, snap())
	}
	for name, test := range map[string]struct {
		exit   string
		before func(*testing.T, *fakeAppium, *Appium)
		step   protocol.Action
	}{
		"memory":               {jetsamExit, nil, snap()},
		"memory during a wait": {jetsamExit, nil, tap},
		"SIGKILL":              {killExit, nil, snap()},
		"crash":                {segvExit, nil, snap()},
		"no reason":            {"", nil, snap()},
		"side by side":         {jetsamExit, beside, snap()},
		// It is still "not running" to APEX, which asks about it now and then.
		"ended, then opened beside": {jetsamExit, func(t *testing.T, fake *fakeAppium, device *Appium) {
			appIs(fake, shopApp, appStateNotRunning)
			run(t, device, snap())
			beside(t, fake, device)
			if state := device.ios.behind[0].state; state != appStateNotRunning {
				t.Fatalf("state %d", state)
			}
		}, snap()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			if test.before != nil {
				test.before(t, fake, device)
			}
			if test.exit != "" {
				logged(fake, 0, boardExit(mapsApp, test.exit))
			}
			appIs(fake, mapsApp, appStateNotRunning)
			appIs(fake, shopApp, appStateForeground)
			opened := activated(fake)
			result := run(t, device, test.step)
			if !isCrash(result) || strings.Contains(result.ErrorMessage, "in the background") {
				t.Errorf("%q", result.ErrorMessage)
			}
			run(t, device, snap())
			if device.crash.crashes != 1 || activated(fake)-opened != 1 || device.ios.name != mapsApp {
				t.Errorf("%d crashes, %d starts, %s in front", device.crash.crashes, activated(fake)-opened, device.ios.name)
			}
		})
	}
}

// A check between the stop of the app in front and its restart finds the other
// app in front. The restart still comes, also after one that failed.
func TestIOSRestartIsKeptWhileAnotherAppIsInFront(t *testing.T) {
	pause := func(_ *testing.T, device *Appium) { device.ios.lookedAt = time.Now().Add(-pauseBeforeCheck) }
	iteration := func(t *testing.T, device *Appium) {
		if err := device.BeginIteration(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		between func(*testing.T, *Appium)
		fails   int
	}{
		"pause":                      {pause, 0},
		"iteration":                  {iteration, 0},
		"pause, a start fails":       {pause, 1},
		"iteration, two starts fail": {iteration, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			appIs(fake, shopApp, appStateForeground)
			run(t, device, snap())
			logged(fake, 0, boardExit(mapsApp, jetsamExit))
			appIs(fake, mapsApp, appStateNotRunning)
			if result := run(t, device, snap()); !isCrash(result) {
				t.Fatalf("%q", result.ErrorMessage)
			}
			fails, client := test.fails, device.driver.client
			device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
				if fails > 0 && request.GetBody != nil {
					body, _ := request.GetBody()
					if sent, _ := io.ReadAll(body); strings.Contains(string(sent), "mobile: activateApp") {
						fails--
						return nil, errors.New("no answer")
					}
				}
				return client.Do(request)
			})}
			opened := activated(fake)
			var last *protocol.Result
			for range test.fails + 1 {
				test.between(t, device)
				if device.ios.name != mapsApp {
					t.Fatalf("%s in front", device.ios.name)
				}
				last = run(t, device, snap())
			}
			if last.ProtocolEvidence[DeviceRelaunchEvidence] == nil || activated(fake)-opened != 1 || device.crash.crashes != 1 || device.ios.name != mapsApp {
				t.Errorf("%d starts, %d crashes, %s in front", activated(fake)-opened, device.crash.crashes, device.ios.name)
			}
		})
	}
}

// A restart whose command failed although it opened the app is over once the
// app answers that it runs: it is not opened over another one later.
func TestIOSRestartThatFailedButOpenedTheAppIsOver(t *testing.T) {
	for name, state := range map[string]int{"in front": appStateForeground, "behind": appStateBackground} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			logged(fake, 0, boardExit(mapsApp, jetsamExit))
			appIs(fake, mapsApp, appStateNotRunning)
			if result := run(t, device, snap()); !isCrash(result) {
				t.Fatalf("%q", result.ErrorMessage)
			}
			toShop := func() {
				appIs(fake, mapsApp, appStateBackground)
				appIs(fake, shopApp, appStateForeground)
			}
			client := device.driver.client
			device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
				lost := false
				if request.GetBody != nil {
					body, _ := request.GetBody()
					sent, _ := io.ReadAll(body)
					lost = strings.Contains(string(sent), "mobile: activateApp")
				}
				response, err := client.Do(request)
				if !lost || err != nil {
					return response, err
				}
				_ = response.Body.Close()
				if state == appStateBackground {
					// The same step taps a link to the shop.
					toShop()
				}
				return nil, errors.New("no answer")
			})}
			opened := activated(fake)
			run(t, device, snap())
			if state == appStateForeground {
				if device.crash.relaunch || device.ios.name != mapsApp {
					t.Fatalf("restart pending %v, %s in front", device.crash.relaunch, device.ios.name)
				}
				toShop()
			}
			for range 2 {
				run(t, device, snap())
			}
			if activated(fake)-opened != 1 || device.crash.crashes != 1 || device.crash.relaunch || device.ios.name != shopApp {
				t.Errorf("%d starts, %d crashes, restart pending %v, %s in front", activated(fake)-opened, device.crash.crashes, device.crash.relaunch, device.ios.name)
			}
		})
	}
}

// failingStarts makes the next starts of an app fail; each calls onStart first.
func failingStarts(device *Appium, fails int, onStart func()) {
	client := device.driver.client
	device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
		if fails > 0 && request.GetBody != nil {
			body, _ := request.GetBody()
			if sent, _ := io.ReadAll(body); strings.Contains(string(sent), "mobile: activateApp") {
				fails--
				onStart()
				return nil, errors.New("no answer")
			}
		}
		return client.Do(request)
	})}
}

// A restart that failed and left the app in the background is tried again: the
// app is not open. Another app that was in front since the crash changes nothing.
func TestIOSRestartThatLeftTheAppInTheBackgroundIsTriedAgain(t *testing.T) {
	for name, other := range map[string]bool{"home screen in front": false, "another app in front since the crash": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var fake *fakeAppium
			var device *Appium
			app := shopApp
			if other {
				app = mapsApp
				fake, device = behindMaps(t)
				appIs(fake, shopApp, appStateForeground)
			} else {
				fake = &fakeAppium{}
				device = startShop(t, fake, nil)
			}
			run(t, device, snap())
			logged(fake, 0, boardExit(app, segvExit))
			appIs(fake, app, appStateNotRunning)
			if result := run(t, device, snap()); !isCrash(result) {
				t.Fatalf("%q", result.ErrorMessage)
			}
			opened := activated(fake)
			failingStarts(device, 1, func() { appIs(fake, app, appStateBackground) })
			if result := run(t, device, snap()); appNote(result) != AppLeftFront || !device.crash.relaunch || device.ios.name != app {
				t.Fatalf("restart pending %v, %s expected in front, %v", device.crash.relaunch, device.ios.name, appNote(result))
			}
			again := run(t, device, snap())
			if again.ProtocolEvidence[DeviceRelaunchEvidence] == nil || activated(fake)-opened != 1 || device.crash.relaunch || device.crash.crashes != 1 {
				t.Errorf("%d starts, %d crashes, restart pending %v", activated(fake)-opened, device.crash.crashes, device.crash.relaunch)
			}
			appIs(fake, app, appStateForeground)
			run(t, device, snap())
			if activated(fake)-opened != 1 {
				t.Errorf("%d starts", activated(fake)-opened)
			}
		})
	}
}

// A step that sends the app to the background after a failed restart is what
// the script wants: the app is not brought back.
func TestIOSFailedRestartIsOverOnceTheScriptHidesTheApp(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	logged(fake, 0, boardExit(shopApp, segvExit))
	appIs(fake, shopApp, appStateNotRunning)
	if result := run(t, device, snap()); !isCrash(result) {
		t.Fatalf("%q", result.ErrorMessage)
	}
	opened := activated(fake)
	failingStarts(device, 1, func() { appIs(fake, shopApp, appStateBackground) })
	home := protocol.Action{Name: "Home", Type: "appium_execute", Params: map[string]any{"script": "mobile: pressButton", "args": map[string]any{"name": "home"}}}
	if result := run(t, device, home); !result.Success {
		t.Fatalf("%q", result.ErrorMessage)
	}
	run(t, device, snap())
	if activated(fake) != opened || device.crash.relaunch {
		t.Errorf("%d starts, restart pending %v", activated(fake)-opened, device.crash.relaunch)
	}
}

// Once that doubt is over, as the log showed the end or the time for it passed,
// it is any app again: a link opens it, it is followed, and its crash counts.
func TestIOSFrozenAppBehindWhoseCloseWasGivenUpIsAskedAgain(t *testing.T) {
	for name, givenUp := range map[string]time.Time{"log showed the end": {}, "doubt passed": time.Now().Add(-closeDoubtLimit)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			run(t, device, terminateShop)
			device.ios.behind[0].closedAt = time.Now().Add(-time.Minute)
			device.freeze.behind = iosApp{name: shopApp, pid: shopPID, frozenAt: time.Now().Add(-time.Minute), givenUpAt: givenUp}
			appIs(fake, mapsApp, appStateBackground)
			appIs(fake, shopApp, appStateForeground)
			if run(t, device, snap()); device.ios.name != shopApp {
				t.Fatalf("%s in front", device.ios.name)
			}
			run(t, device, snap())
			logged(fake, 0, boardExit(shopApp, segvExit))
			appIs(fake, shopApp, appStateNotRunning)
			result, opened := run(t, device, snap()), activated(fake)
			run(t, device, snap())
			if !isCrash(result) || device.crash.crashes != 1 || activated(fake) != opened+1 {
				t.Errorf("%d crashes, %d starts, %q", device.crash.crashes, activated(fake)-opened, result.ErrorMessage)
			}
		})
	}
}

// An app that ended behind and was opened again beside the one in front is
// asked about now and then, so its next crash counts.
func TestIOSEndedAppOpenedBesideTheOther(t *testing.T) {
	fake, device := behindMaps(t)
	appIs(fake, shopApp, appStateNotRunning)
	run(t, device, snap())
	appIs(fake, shopApp, appStateForeground)
	asked := asksFor(fake, shopApp)
	for range endedAppEvery {
		run(t, device, snap())
	}
	if more := asksFor(fake, shopApp) - asked; more != 1 || device.ios.name != mapsApp {
		t.Fatalf("%d more questions, %s in front", more, device.ios.name)
	}
	logged(fake, 0, boardExit(shopApp, segvExit))
	appIs(fake, shopApp, appStateNotRunning)
	if result := run(t, device, snap()); device.crash.crashes != 1 || !result.Success || result.ProtocolEvidence[DeviceBackgroundCrashEvidence] == nil {
		t.Errorf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
	}
}

// One that iOS ended behind and that a link starts again is noticed too, but it
// is not asked about on each step while the app expected in front is there.
func TestIOSEndedAppBehindIsAskedOnlyWhenItCanBeInFront(t *testing.T) {
	fake, device := behindMaps(t)
	appIs(fake, shopApp, appStateNotRunning)
	run(t, device, snap())
	asked := asksFor(fake, shopApp)
	if run(t, device, snap()); asksFor(fake, shopApp) != asked {
		t.Errorf("asked %d times more", asksFor(fake, shopApp)-asked)
	}
	appIs(fake, mapsApp, appStateBackground)
	appIs(fake, shopApp, appStateForeground)
	if run(t, device, snap()); device.ios.name != shopApp || device.ios.state != appStateForeground || device.crash.crashes != 0 {
		t.Errorf("%s in front, %d crashes", device.ios.name, device.crash.crashes)
	}
}

// A crash that is known to be of an app in the background is not taken for one
// of the app on the screen, although the step failed with neither in front.
func TestIOSBackgroundCrashIsNotTakenAsInFront(t *testing.T) {
	fake, device := behindMaps(t)
	appIs(fake, mapsApp, appStateBackground)
	logged(fake, 0, boardExit(shopApp, segvExit))
	appIs(fake, shopApp, appStateNotRunning)
	result := run(t, device, protocol.Action{Name: "Tap", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(200)}})
	if result.Success || isCrash(result) || device.crash.crashes != 1 || device.crash.relaunch || device.ios.name != mapsApp || result.ProtocolEvidence[DeviceBackgroundCrashEvidence] == nil {
		t.Fatalf("%d crashes, relaunch %v, %q", device.crash.crashes, device.crash.relaunch, result.ErrorMessage)
	}
}

// After one question about an app that got no answer in time, a step asks
// about no other app.
func TestIOSOneUnansweredQuestionIsEnough(t *testing.T) {
	const notesApp = "com.example.notes"
	for name, silent := range map[string]string{"in front": notesApp, "behind": mapsApp} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			run(t, device, activateApp(notesApp))
			// Maps is asked about after the shop.
			if len(device.ios.behind) != 2 || device.ios.behind[1].name != mapsApp {
				t.Fatalf("%d apps behind", len(device.ios.behind))
			}
			slices.Reverse(device.ios.behind)
			fake.mu.Lock()
			fake.xcui.app.holdOf = map[string]time.Duration{silent: hubProbeTimeout + time.Second}
			fake.mu.Unlock()
			shop, maps := asksFor(fake, shopApp), asksFor(fake, mapsApp)
			run(t, device, snap())
			want := 0
			if silent == mapsApp {
				want = 1
			}
			if asksFor(fake, shopApp) != shop || asksFor(fake, mapsApp)-maps != want {
				t.Errorf("%d and %d more questions", asksFor(fake, shopApp)-shop, asksFor(fake, mapsApp)-maps)
			}
		})
	}
}

// A warm launch of an app that came back to the front by itself is compared with
// the process it has now, not with one from before it was away. One that is
// launched straight from behind is compared with the one it had; where that is
// not sure, only an end that iOS logged makes the launch a cold one.
func TestIOSWarmLaunchAfterTheAppCameBack(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	restarted := func(fake *fakeAppium) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.xcui.freeze.infoPID = shopPID + 7
	}
	leave := func(t *testing.T, fake *fakeAppium, device *Appium) {
		appIs(fake, shopApp, appStateBackground)
		run(t, device, activateApp(mapsApp))
	}
	beside := func(t *testing.T, fake *fakeAppium, device *Appium) {
		leave(t, fake, device)
		appIs(fake, shopApp, appStateForeground)
		run(t, device, snap())
		restarted(fake)
		appIs(fake, shopApp, appStateBackground)
	}
	for name, test := range map[string]struct {
		before  func(*testing.T, *fakeAppium, *Appium)
		front   string
		counted string
	}{
		"back from another app": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			leave(t, fake, device)
			restarted(fake)
			appIs(fake, mapsApp, appStateBackground)
			appIs(fake, shopApp, appStateForeground)
			run(t, device, snap())
		}, shopApp, LaunchWarm},
		// The iPad still names the other app as the active one before the launch.
		"back from another app, end logged": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			leave(t, fake, device)
			appIs(fake, mapsApp, appStateBackground)
			appIs(fake, shopApp, appStateForeground)
			run(t, device, snap())
			restarted(fake)
			logged(fake, 0, boardExit(shopApp, jetsamExit))
		}, shopApp, LaunchCold},
		"away for a time, not compared": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			fake.mu.Lock()
			fake.xcui.freeze.reopenPID = shopPID + 7
			fake.mu.Unlock()
			hold := func(holds map[string]time.Duration) {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				fake.xcui.app.holdOf = holds
			}
			hold(map[string]time.Duration{shopApp: hubProbeTimeout + time.Second})
			run(t, device, protocol.Action{Name: "Away", Type: "appium_execute", Params: map[string]any{"script": "mobile: backgroundApp", "args": map[string]any{"seconds": float64(5)}}})
			hold(nil)
			if device.ios.process != shopPID {
				t.Fatal("the process was compared")
			}
			run(t, device, snap())
		}, shopApp, LaunchWarm},
		"back from an app no step opened": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			appIs(fake, shopApp, appStateBackground)
			run(t, device, snap())
			restarted(fake)
			appIs(fake, shopApp, appStateForeground)
			run(t, device, snap())
		}, shopApp, LaunchWarm},
		"straight from behind": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			leave(t, fake, device)
			restarted(fake)
		}, mapsApp, LaunchCold},
		"was beside the other": {beside, mapsApp, LaunchWarm},
		"was beside the other, end logged": {func(t *testing.T, fake *fakeAppium, device *Appium) {
			beside(t, fake, device)
			logged(fake, 0, boardExit(shopApp, jetsamExit))
		}, mapsApp, LaunchCold},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
			if run(t, device, warm); device.ios.process != shopPID {
				t.Fatal("the first launch did not note the process")
			}
			test.before(t, fake, device)
			if device.ios.name != test.front {
				t.Fatalf("%s in front", device.ios.name)
			}
			if test.front == shopApp {
				fake.mu.Lock()
				fake.xcui.app.stateOf = nil
				fake.mu.Unlock()
				setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
			}
			result := run(t, device, warm)
			mismatch := slices.Contains(result.WarningCodes, WarningLaunchModeMismatch)
			if !result.Success || result.DeviceLaunch != test.counted || mismatch != (test.counted == LaunchCold) || device.crash.crashes != 0 {
				t.Errorf("counted as %q, mismatch %v, %d crashes, %q", result.DeviceLaunch, mismatch, device.crash.crashes, result.ErrorMessage)
			}
		})
	}
}

// The app expected in front ends while the log is read for one behind, so that
// read holds its entry: its stop still says why, and in the background its
// crash still counts.
func TestIOSAppInFrontEndsDuringAReadForOneBehind(t *testing.T) {
	for name, test := range map[string]struct {
		state   int
		exit    string
		later   string
		lateBy  time.Duration
		crashes int
		says    string
	}{
		"memory":                   {appStateForeground, jetsamExit, "", 0, 1, mapsApp + " stopped: iOS says it ended the app to free memory"},
		"closed":                   {appStateForeground, closedExit, "", 0, 1, mapsApp + " was closed from outside the script: " + closedReason},
		"crash in the background":  {appStateBackground, segvExit, "", 0, 1, mapsApp + " crashed while it was in the background: iOS says it crashed: SIGSEGV"},
		"memory in the background": {appStateBackground, jetsamExit, "", 0, 0, ""},
		// It was started again and crashed before anything saw it run.
		"memory, then a crash":                   {appStateForeground, jetsamExit, segvExit, 0, 1, "iOS says it crashed: SIGSEGV"},
		"memory in the background, then a crash": {appStateBackground, jetsamExit, segvExit, 0, 1, mapsApp + " crashed while it was in the background: iOS says it crashed: SIGSEGV"},
		// The entry comes after the first read of the log.
		"memory, then a crash logged late":                   {appStateForeground, jetsamExit, segvExit, 800 * time.Millisecond, 1, "iOS says it crashed: SIGSEGV"},
		"memory in the background, then a crash logged late": {appStateBackground, jetsamExit, segvExit, 800 * time.Millisecond, 1, mapsApp + " crashed while it was in the background: iOS says it crashed: SIGSEGV"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			appIs(fake, mapsApp, test.state)
			run(t, device, snap())
			appIs(fake, shopApp, appStateNotRunning)
			fake.mu.Lock()
			// Called as the fake holds its lock.
			fake.xcui.syslog.onRead = func() {
				fake.xcui.syslog.onRead = nil
				fake.xcui.syslog.lines = append(fake.xcui.syslog.lines, syslogLine{time.Now(), boardExit(mapsApp, test.exit)})
				fake.xcui.app.stateOf[mapsApp] = appStateNotRunning
			}
			fake.mu.Unlock()
			if result := run(t, device, snap()); !result.Success || device.crash.crashes != 0 || logReads(fake) == 0 {
				t.Fatalf("%d crashes, %d reads, %q", device.crash.crashes, logReads(fake), result.ErrorMessage)
			}
			if test.later != "" {
				logged(fake, test.lateBy, boardExit(mapsApp, test.later))
			}
			result := run(t, device, snap())
			if device.crash.crashes != test.crashes || isCrash(result) != (test.says != "") || !strings.Contains(result.ErrorMessage, test.says) {
				t.Errorf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
			}
			if result.Duration > stopReasonPause/2 {
				t.Errorf("the reads are in the step's time: %v", result.Duration)
			}
		})
	}
}

// The same during the check before a step that opens the app, whose command
// would wipe what was read: the crash counts as before the step.
func TestIOSAppEndsDuringTheCheckBeforeAStepOpensIt(t *testing.T) {
	const notesApp = "com.example.notes"
	launchShop := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm, "bundle_id": shopApp}}
	for name, test := range map[string]struct {
		// ends is the app that crashes while the log is read for ended.
		ends, ended string
		step        protocol.Action
		lag         time.Duration
	}{
		"in front":                      {mapsApp, shopApp, activateApp(mapsApp), 0},
		"in front, still answers":       {mapsApp, shopApp, activateApp(mapsApp), 700 * time.Millisecond},
		"in front, another one opens":   {mapsApp, shopApp, activateApp(notesApp), 0},
		"behind, activated":             {shopApp, mapsApp, activateApp(shopApp), 0},
		"behind, launched":              {shopApp, mapsApp, launchShop, 0},
		"behind, launched, answers yet": {shopApp, mapsApp, launchShop, 700 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := behindMaps(t)
			front := test.ends == mapsApp
			if !front {
				appIs(fake, mapsApp, appStateBackground)
				run(t, device, activateApp(notesApp))
			}
			run(t, device, snap())
			appIs(fake, test.ended, appStateNotRunning)
			fake.mu.Lock()
			// Called as the fake holds its lock.
			fake.xcui.syslog.onRead = func() {
				fake.xcui.syslog.onRead = nil
				fake.xcui.syslog.lines = append(fake.xcui.syslog.lines, syslogLine{time.Now(), boardExit(test.ends, segvExit)})
				if test.lag == 0 {
					fake.xcui.app.stateOf[test.ends] = appStateNotRunning
					return
				}
				time.AfterFunc(test.lag, func() { appIs(fake, test.ends, appStateNotRunning) })
			}
			fake.mu.Unlock()
			result := run(t, device, test.step)
			if device.crash.crashes != 1 || isCrash(result) != front || (result.ProtocolEvidence[DeviceBackgroundCrashEvidence] != nil) == front {
				t.Fatalf("%d crashes, %q", device.crash.crashes, result.ErrorMessage)
			}
			if front && (!strings.Contains(result.ErrorMessage, "SIGSEGV") || !strings.Contains(result.ErrorMessage, "detected before the step began")) {
				t.Errorf("%q", result.ErrorMessage)
			}
			if run(t, device, snap()); device.crash.crashes != 1 {
				t.Errorf("counted %d times", device.crash.crashes)
			}
		})
	}
}

// iPadOS starts a crashed app again by itself between two steps (Single App
// Mode), so no check sees it gone. The next step that sends it away and brings it
// back finds another process before that: a logged crash counts as before the
// step, and the launch is still a warm one.
func TestIOSAppThatIOSStartedAgainBetweenSteps(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	away := protocol.Action{Name: "Away", Type: "appium_execute", Params: map[string]any{"script": "mobile: backgroundApp", "args": map[string]any{"seconds": float64(5)}}}
	for name, test := range map[string]struct {
		step    protocol.Action
		exit    string
		read    bool
		crashes int
	}{
		"warm launch":                    {warm, segvExit, false, 1},
		"warm launch, read for another":  {warm, segvExit, true, 1},
		"warm launch, memory":            {warm, jetsamExit, false, 0},
		"warm launch, nothing logged":    {warm, "", false, 0},
		"away for a time":                {away, segvExit, false, 1},
		"away for a time, nothing known": {away, "", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			states := func() {
				setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
			}
			states()
			if run(t, device, warm); device.ios.process != shopPID {
				t.Fatal("the first launch did not note the process")
			}
			// Entries have whole milliseconds.
			time.Sleep(20 * time.Millisecond)
			if test.exit != "" {
				logged(fake, 0, boardExit(shopApp, test.exit))
			}
			fake.mu.Lock()
			fake.xcui.freeze.infoPID = shopPID + 7
			fake.mu.Unlock()
			// It is seen in front well after that.
			time.Sleep(frontAnswerLag + hostClockStep)
			if result := run(t, device, snap()); !result.Success {
				t.Fatalf("%q", result.ErrorMessage)
			}
			if test.read {
				if _, err := device.readHostLog(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if test.step.Type == launchStep {
				states()
			} else {
				setStates(fake)
			}
			asks := fake.xcui.freeze.infoAsks
			result := run(t, device, test.step)
			if device.crash.crashes != test.crashes || isCrash(result) != (test.crashes == 1) || slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) || result.DeviceLaunch == LaunchCold {
				t.Fatalf("%d crashes, launch %q, %v, %q", device.crash.crashes, result.DeviceLaunch, result.WarningCodes, result.ErrorMessage)
			}
			if test.crashes == 1 && (!strings.Contains(result.ErrorMessage, "SIGSEGV") || !strings.Contains(result.ErrorMessage, "detected before the step began") || strings.Contains(result.ErrorMessage, "this step started it again")) {
				t.Errorf("%q", result.ErrorMessage)
			}
			if fake.xcui.freeze.infoAsks-asks != 2 || result.Duration > stopReasonPause/2 {
				t.Errorf("%d questions for the process, %v", fake.xcui.freeze.infoAsks-asks, result.Duration)
			}
			// It runs already, and the crash is counted once.
			opened := activated(fake)
			if after := run(t, device, snap()); !after.Success || activated(fake) != opened || device.crash.crashes != test.crashes {
				t.Errorf("%d crashes, started again %v, %q", device.crash.crashes, activated(fake) != opened, after.ErrorMessage)
			}
		})
	}
}

// The same when the iPad does not name the process right before the launch, or
// when the app is launched from behind another one: the end that iOS logged is
// from before the app was last seen running, so it counts as before the step.
// The process is known from an earlier launch or from the opening session.
func TestIOSAppThatIOSStartedAgainBeforeALaunchThatCouldNotAsk(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	for name, test := range map[string]struct {
		launched, unnamed, behind, read, fails bool
		exit                                   string
		crashes                                int
	}{
		"not named":                             {launched: true, unnamed: true, exit: segvExit, crashes: 1},
		"not named, read for another":           {launched: true, unnamed: true, read: true, exit: segvExit, crashes: 1},
		"not named, memory":                     {launched: true, unnamed: true, exit: jetsamExit},
		"behind":                                {launched: true, behind: true, exit: segvExit, crashes: 1},
		"behind, read for another":              {launched: true, behind: true, read: true, exit: segvExit, crashes: 1},
		"first launch of the session":           {exit: segvExit, crashes: 1},
		"first launch of the session, no crash": {exit: jetsamExit},
		// A launch whose screen does not come is no failed launch either when
		// the crash is from before it.
		"not named, launch fails":         {launched: true, unnamed: true, fails: true, exit: segvExit, crashes: 1},
		"not named, memory, launch fails": {launched: true, unnamed: true, fails: true, exit: jetsamExit},
		"behind, launch fails":            {launched: true, behind: true, fails: true, exit: segvExit, crashes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			states := func() {
				setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
			}
			if test.launched {
				states()
				run(t, device, warm)
			}
			if device.ios.process != shopPID {
				t.Fatal("the process is not known")
			}
			if test.behind {
				appIs(fake, shopApp, appStateBackground)
				run(t, device, activateApp(mapsApp))
			}
			// Entries have whole milliseconds.
			time.Sleep(20 * time.Millisecond)
			logged(fake, 0, boardExit(shopApp, test.exit))
			fake.mu.Lock()
			fake.xcui.freeze.infoPID = shopPID + 7
			fake.mu.Unlock()
			// It is seen running well after that.
			time.Sleep(frontAnswerLag + hostClockStep)
			if result := run(t, device, snap()); !result.Success {
				t.Fatalf("%q", result.ErrorMessage)
			}
			if test.read {
				if _, err := device.readHostLog(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if test.unnamed {
				fake.mu.Lock()
				fake.xcui.freeze.infoApp = mapsApp
				fake.mu.Unlock()
				client := device.driver.client
				device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
					if request.GetBody != nil {
						body, _ := request.GetBody()
						if sent, _ := io.ReadAll(body); strings.Contains(string(sent), "mobile: backgroundApp") {
							fake.mu.Lock()
							fake.xcui.freeze.infoApp = ""
							fake.mu.Unlock()
						}
					}
					return client.Do(request)
				})}
			}
			fake.mu.Lock()
			fake.xcui.app.stateOf = nil
			fake.mu.Unlock()
			states()
			launch, counted := warm, LaunchWarm
			if test.fails {
				launch.Target, launch.Params = "Orders", map[string]any{"mode": LaunchWarm, "timeout_ms": float64(300)}
			}
			if test.crashes == 1 {
				counted = ""
			}
			result := run(t, device, launch)
			if device.crash.crashes != test.crashes || isCrash(result) != (test.crashes == 1) || slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) || result.Success != (test.crashes == 0 && !test.fails) || result.DeviceLaunch != counted {
				t.Fatalf("%d crashes, launch %q, %v, %q", device.crash.crashes, result.DeviceLaunch, result.WarningCodes, result.ErrorMessage)
			}
			if test.crashes == 1 && (!strings.Contains(result.ErrorMessage, "SIGSEGV") || !strings.Contains(result.ErrorMessage, "detected before the step began") || strings.Contains(result.ErrorMessage, "this step started it again")) {
				t.Errorf("%q", result.ErrorMessage)
			}
			opened := activated(fake)
			if after := run(t, device, snap()); !after.Success || activated(fake) != opened || device.crash.crashes != test.crashes {
				t.Errorf("%d crashes, started again %v, %q", device.crash.crashes, activated(fake) != opened, after.ErrorMessage)
			}
		})
	}
}

// Without an answer right before the launch, the process known from an earlier
// step does not make it a cold one: only an end that iOS logged does.
func TestIOSWarmLaunchWithAnOldProcess(t *testing.T) {
	warm := protocol.Action{Name: "Launch", Type: launchStep, Target: "Search", Params: map[string]any{"mode": LaunchWarm}}
	for exit, counted := range map[string]string{"": LaunchWarm, jetsamExit: LaunchCold} {
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		processes(device, fake, shopPID+7, exit)
		fake.xcui.freeze.infoApp = mapsApp
		client := device.driver.client
		device.driver.client = &http.Client{Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
			if body, err := request.GetBody(); err == nil {
				if sent, _ := io.ReadAll(body); strings.Contains(string(sent), "mobile: backgroundApp") {
					fake.mu.Lock()
					fake.xcui.freeze.infoApp = ""
					fake.mu.Unlock()
				}
			}
			return client.Do(request)
		})}
		setStates(fake, appStateForeground, appStateForeground, appStateBackground, appStateForeground)
		if result := run(t, device, warm); !result.Success || result.DeviceLaunch != counted || device.crash.crashes != 0 {
			t.Errorf("%q: launch %q, %d crashes, %q", exit, result.DeviceLaunch, device.crash.crashes, result.ErrorMessage)
		}
	}
}

// An end that was kept so is no reason of a later stop, once the app was seen
// running after it.
func TestIOSKeptEndOfAnAppThatRunsAgainIsForgotten(t *testing.T) {
	fake, device := behindMaps(t)
	appIs(fake, shopApp, appStateNotRunning)
	logged(fake, 0, boardExit(mapsApp, jetsamExit))
	run(t, device, snap())
	if device.ios.exit.reason == "" {
		t.Fatal("nothing kept")
	}
	time.Sleep(frontAnswerLag + hostClockStep)
	run(t, device, snap())
	logged(fake, 0, boardExit(mapsApp, segvExit))
	appIs(fake, mapsApp, appStateNotRunning)
	if result := run(t, device, snap()); !isCrash(result) || !strings.Contains(result.ErrorMessage, "SIGSEGV") {
		t.Errorf("%q", result.ErrorMessage)
	}
}
