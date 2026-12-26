package appium

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	killed, simctl, closed, opened = "mobile: killApp", "mobile: simctl", "mobile: terminateApp", "mobile: activateApp"

	// closeTook is how long a close takes that XCTest gives up.
	closeTook = 200 * time.Millisecond
)

var (
	executeClose = mobile(closed, map[string]any{"bundleId": shopApp})
	simctlKill   = map[string]any{"command": "terminate", "args": []any{shopApp}}
)

// frozenShop is a session whose app a step found frozen, for good. A close is
// believed for any time a test may take.
func frozenShop(t *testing.T, freeze fakeFreeze) (*fakeAppium, *Appium) {
	t.Helper()
	fake := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}, xcui: fakeXCUITest{freeze: freeze}}
	device := startFreezeShop(t, fake, nil)
	checked(t, device)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Hour) })
	if result := run(t, device, wait("Search", 20*time.Second)); !isFreeze(result) || !device.frozen() {
		t.Fatalf("%q", result.ErrorMessage)
	}
	device.freeze.closeTimes = closeTimes{kill: 20 * time.Second, terminate: 20 * time.Second, givenUp: 10 * time.Minute}
	controls(fake)
	return fake, device
}

// givenUpShop is a frozen app that could not be killed, and whose close XCTest
// gave up.
func givenUpShop(t *testing.T) (*fakeAppium, *Appium) {
	t.Helper()
	fake, device := frozenShop(t, fakeFreeze{killFails: true, givenUp: true, closeHold: closeTook})
	device.freeze.closeTimes.givenUp = closeTook / 2
	notClosed(t, device, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, simctl, closed)
	device.freeze.closeTimes.givenUp = 10 * time.Minute
	return fake, device
}

// controls are the commands that opened or closed the app since the last call.
func controls(fake *fakeAppium) []string {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	sent := slices.DeleteFunc(fake.launch.scripts, func(script string) bool { return script == "mobile: queryAppState" })
	fake.launch.scripts = nil
	return sent
}

func wantControls(t *testing.T, fake *fakeAppium, want ...string) {
	t.Helper()
	if got := controls(fake); !slices.Equal(got, want) {
		t.Fatalf("commands %v, want %v", got, want)
	}
}

// notClosed is a step that failed because the frozen app is still there, on a
// session that goes on. Its result holds no process id and no line of a log.
func notClosed(t *testing.T, device *Appium, result *protocol.Result) {
	t.Helper()
	if result.Success || !strings.HasSuffix(result.ErrorMessage, errNotClosed.Error()) || device.SessionLost() || result.LifecycleControl != nil ||
		stepMark(result, protocol.DeviceStepNoAnswerKey) || device.crash.crashes != 0 {
		t.Fatalf("%q, lost %v, %d crashes, %v", result.ErrorMessage, device.SessionLost(), device.crash.crashes, result.ProtocolEvidence)
	}
	kept := *result
	kept.DependencyTarget = "" // the test server's port
	text, err := json.Marshal(kept)
	if err != nil || holdsNumber(string(text), "54548") || strings.Contains(string(text), exitWords) {
		t.Fatalf("%v: %s", err, text)
	}
}

func launchedCold(t *testing.T, result *protocol.Result) {
	t.Helper()
	if !result.Success || result.DeviceLaunch != LaunchCold {
		t.Fatalf("%q, %v", result.ErrorMessage, result.ProtocolEvidence)
	}
	if name, value := launchMeasure(t, result); name != protocol.DeviceMetricLaunchColdMs || value != milliseconds(result.Duration) {
		t.Fatalf("%s %v in %s", name, value, result.Duration)
	}
}

// A frozen app is killed, on a simulator with simctl, and then closed as
// always, for a cold launch and for both forms of a step that closes it. The
// log is not read, and none of it is part of the launch time.
func TestFrozenAppIsKilled(t *testing.T) {
	t.Parallel()
	const hold = 500 * time.Millisecond
	for name, test := range map[string]struct {
		real  bool
		kills []string
	}{"iPad": {true, []string{killed}}, "simulator": {false, []string{killed, simctl}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := frozenShop(t, fakeFreeze{realDevice: test.real, killHold: hold})
			result, wall := timedRun(t, device, launchAction(LaunchCold))
			launchedCold(t, result)
			wantControls(t, fake, append(test.kills, closed, opened)...)
			if result.ExcludedTime < hold || result.Duration > wall-hold {
				t.Fatalf("%s, excluded %s of %s", result.Duration, result.ExcludedTime, wall)
			}
			if want := `{"args":["` + shopApp + `"],"command":"terminate","timeout":20000}`; !test.real && fake.xcui.freeze.simctl != want {
				t.Fatalf("simctl %s", fake.xcui.freeze.simctl)
			}
			for _, step := range []protocol.Action{terminateShop, executeClose} {
				other, device := frozenShop(t, fakeFreeze{realDevice: test.real})
				if result := run(t, device, step); !result.Success {
					t.Fatalf("%q", result.ErrorMessage)
				}
				wantControls(t, other, append(test.kills, closed)...)
				// It is closed now, so the launch only opens it.
				launchedCold(t, run(t, device, launchAction(LaunchCold)))
				wantControls(t, other, opened)
				if logReads(fake)+logReads(other) != 0 {
					t.Fatalf("%d reads", logReads(fake)+logReads(other))
				}
			}
		})
	}
}

// Where the kill fails, a close that XCTest carries out in time is believed.
func TestFrozenAppIsClosedWithoutAKill(t *testing.T) {
	t.Parallel()
	fake, device := frozenShop(t, fakeFreeze{realDevice: true, killFails: true, closeHold: closeTook})
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, closed, opened)
}

// An iPad answers a kill before the process is gone. The close waits until it
// is, so that XCTest does not wait for it, but not long for an app that
// survives the kill.
func TestKillThatTakesAMomentIsWaitedFor(t *testing.T) {
	t.Parallel()
	fake, device := frozenShop(t, fakeFreeze{realDevice: true, killLag: closeTook, givenUp: true, closeHold: 10 * time.Second})
	device.freeze.closeTimes.givenUp, device.launchStateLimit = 5*time.Second, 20*time.Second
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, closed, opened)

	fake, device = frozenShop(t, fakeFreeze{realDevice: true, killLag: time.Hour})
	device.launchStateLimit = closeTook
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, closed, opened)
}

// A frozen app that the script left for another one is still killed when a step
// closes it, whatever the other one answered since.
func TestFrozenAppBehindAnotherIsKilled(t *testing.T) {
	t.Parallel()
	activateMaps := protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": mapsApp}}
	leave := func(t *testing.T, freeze fakeFreeze) (*fakeAppium, *Appium) {
		t.Helper()
		fake, device := frozenShop(t, freeze)
		for _, action := range []protocol.Action{activateMaps, wait("Search", 20*time.Second), tap(nil)} {
			if result := run(t, device, action); !result.Success {
				t.Fatalf("%s: %q", action.Type, result.ErrorMessage)
			}
		}
		if looks := device.driver.looks.now(); !looks.on || !looks.goodAt.After(device.freeze.behind.frozenAt) || device.ios.name != mapsApp {
			t.Fatalf("%+v", looks)
		}
		wantControls(t, fake, opened)
		return fake, device
	}
	for _, step := range []protocol.Action{launchAction(LaunchCold), terminateShop, executeClose} {
		fake, device := leave(t, fakeFreeze{killHold: closeTook})
		if result := run(t, device, step); !result.Success || device.freeze.closedPID != shopPID {
			t.Fatalf("%s: %q", step.Type, result.ErrorMessage)
		}
		sent := controls(fake)
		if !slices.Equal(sent[:3], []string{killed, simctl, closed}) {
			t.Fatalf("%s: commands %v", step.Type, sent)
		}
		// It is closed, so the next step that closes it is as any other.
		if run(t, device, terminateShop); device.crash.crashes != 0 {
			t.Fatalf("%d crashes", device.crash.crashes)
		}
		wantControls(t, fake, closed)
	}
	// A close that is given up stays in doubt, and the other app stays the one
	// in front.
	fake, device := leave(t, fakeFreeze{killFails: true, givenUp: true, closeHold: closeTook})
	device.freeze.closeTimes.givenUp = closeTook / 2
	notClosed(t, device, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, simctl, closed)
	if !device.freeze.behind.closeInDoubt() || device.ios.name != mapsApp || device.ios.closeInDoubt() {
		t.Fatalf("%s is in front, in doubt %v", device.ios.name, device.freeze.behind.closeInDoubt())
	}
	notClosed(t, device, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, simctl, closed)
	logged(fake, 0, boardExit(shopApp, closedExit))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	device.freeze.closeTimes.givenUp = 10 * time.Minute
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	// Opened again, it is any app once it answered a look.
	fake, device = leave(t, fakeFreeze{})
	run(t, device, activateShop)
	if result := run(t, device, wait("Search", 20*time.Second)); !result.Success || device.frozen() {
		t.Fatalf("%q", result.ErrorMessage)
	}
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, opened, closed, opened)
	// While it stays frozen, opening it changes nothing.
	fake, device = leave(t, fakeFreeze{onActivate: time.Hour})
	run(t, device, activateShop)
	killedOnce(t, fake, device, opened)
}

// killedOnce is a frozen app that a cold launch kills, after the commands in
// before. The app is then well, so the next cold launch closes it as always.
func killedOnce(t *testing.T, fake *fakeAppium, device *Appium, before ...string) {
	t.Helper()
	for _, want := range [][]string{append(before, killed, simctl, closed, opened), {closed, opened}} {
		launchedCold(t, run(t, device, launchAction(LaunchCold)))
		wantControls(t, fake, want...)
	}
	if device.crash.crashes != 0 || device.crash.notResponding != 1 || device.freeze.behind.pid != 0 || device.frozen() {
		t.Fatalf("%d crashes, %d freezes, %+v", device.crash.crashes, device.crash.notResponding, device.freeze.behind)
	}
}

// A frozen app that the script opens again without closing it stays frozen, so
// the next cold launch kills it. One that answered a look before is not frozen
// any more, however often it is opened.
func TestOpeningAFrozenAppEndsNoFreeze(t *testing.T) {
	t.Parallel()
	fake, device := frozenShop(t, fakeFreeze{onActivate: time.Hour})
	run(t, device, activateShop)
	killedOnce(t, fake, device, opened)

	fake, device = frozenShop(t, fakeFreeze{})
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	if result := run(t, device, wait("Search", 20*time.Second)); !result.Success {
		t.Fatalf("%q", result.ErrorMessage)
	}
	run(t, device, activateShop)
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, opened, closed, opened)
}

// What the Home screen answers says nothing of the frozen app behind it, which
// is killed when a step closes it. Back in front, its own answer counts.
func TestFrozenAppBehindTheHomeScreenIsKilled(t *testing.T) {
	t.Parallel()
	show := func(fake *fakeAppium, front string, state int) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.xcui.freeze.other, fake.launch.state = front, state
	}
	answered := func(t *testing.T, device *Appium, action protocol.Action) {
		t.Helper()
		if result := run(t, device, action); !result.Success {
			t.Fatalf("%s: %q", action.Type, result.ErrorMessage)
		}
	}
	back := func(t *testing.T, fake *fakeAppium, device *Appium) {
		t.Helper()
		show(fake, "", appStateForeground)
		if !device.ios.leftAt.IsZero() {
			device.ios.leftAt = time.Now().Add(-closingApp)
		}
		answered(t, device, snap())
	}
	// leave presses Home and has it answer a look. With late the app still
	// says that it is in front right after the press.
	leave := func(t *testing.T, late bool) (*fakeAppium, *Appium) {
		t.Helper()
		fake, device := frozenShop(t, fakeFreeze{})
		if !late {
			show(fake, iosHomeScreen, appStateBackground)
		}
		answered(t, device, mobile("mobile: pressButton", map[string]any{"name": "home"}))
		show(fake, iosHomeScreen, appStateBackground)
		answered(t, device, wait("Search", 20*time.Second))
		if !device.driver.looks.now().goodAt.After(device.ios.frozenAt) || !device.frozen() {
			t.Fatalf("%+v", device.ios)
		}
		controls(fake)
		return fake, device
	}
	for _, late := range []bool{false, true} {
		fake, device := leave(t, late)
		killedOnce(t, fake, device)
	}
	// Without a look at the Home screen.
	fake, device := frozenShop(t, fakeFreeze{})
	show(fake, iosHomeScreen, appStateBackground)
	answered(t, device, mobile("mobile: pressButton", map[string]any{"name": "home"}))
	controls(fake)
	killedOnce(t, fake, device)
	// Its icon brings it back, still frozen.
	fake, device = leave(t, false)
	back(t, fake, device)
	killedOnce(t, fake, device)
	// Its icon brings it back, and it is well.
	fake, device = leave(t, false)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	back(t, fake, device)
	answered(t, device, wait("Search", 20*time.Second))
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, closed, opened)
	// Closed there, and opened by its icon.
	fake, device = leave(t, false)
	answered(t, device, terminateShop)
	wantControls(t, fake, killed, simctl, closed)
	device.ios.closedAt = time.Now().Add(-closingApp)
	back(t, fake, device)
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, closed, opened)
	// iPadOS ended it there, and its icon starts a new process.
	fake, device = leave(t, false)
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	show(fake, iosHomeScreen, appStateNotRunning)
	answered(t, device, snap())
	back(t, fake, device)
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, closed, opened)
}

// A new session starts the app anew, so it knows of no frozen one.
func TestNewSessionForgetsTheFrozenApp(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]protocol.Action{
		"in front":          snap(),
		"behind another":    {Type: "appium_activate_app", Params: map[string]any{"bundle_id": mapsApp}},
		"behind the screen": mobile("mobile: pressButton", map[string]any{"name": "home"}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := frozenShop(t, fakeFreeze{})
			// The step does not wait for the app.
			device.freeze.gaveUpAt = time.Now()
			run(t, device, leave)
			if !device.frozen() && device.freeze.behind.frozenAt.IsZero() {
				t.Fatalf("%+v", device.ios)
			}
			fake.onFreeze(func(z *fakeFreeze) { z.until, z.other = time.Time{}, "" })
			device.markSessionLost(errors.New("gone"))
			if err := device.RenewSession(context.Background()); err != nil {
				t.Fatal(err)
			}
			controls(fake)
			launchedCold(t, run(t, device, launchAction(LaunchCold)))
			if sent := controls(fake); slices.Contains(sent, killed) || device.frozen() || device.freeze.behind.pid != 0 {
				t.Fatalf("commands %v, %+v", sent, device.freeze.behind)
			}
		})
	}
}

// A close that took too long, or was cut off, fails the step and nothing opens
// the app. The next step that closes it kills it.
func TestCloseThatIsGivenUpFailsTheStep(t *testing.T) {
	t.Parallel()
	for name, times := range map[string]closeTimes{
		"given up": {kill: 20 * time.Second, terminate: 20 * time.Second, givenUp: closeTook / 2},
		"cut off":  {kill: 20 * time.Second, terminate: closeTook / 2, givenUp: 10 * time.Minute},
	} {
		for _, step := range []protocol.Action{launchAction(LaunchCold), terminateShop, executeClose} {
			t.Run(name+" "+step.Type, func(t *testing.T) {
				t.Parallel()
				fake, device := frozenShop(t, fakeFreeze{killFails: true, givenUp: true, closeHold: closeTook})
				device.freeze.closeTimes = times
				notClosed(t, device, run(t, device, step))
				// The fake answers no other command before the close is over.
				fake.onFreeze(func(z *fakeFreeze) { z.killFails = false })
				if sent := controls(fake); slices.Contains(sent, opened) || !device.ios.closeInDoubt() {
					t.Fatalf("commands %v", sent)
				}
				device.freeze.closeTimes = frozenCloseTimes
				launchedCold(t, run(t, device, launchAction(LaunchCold)))
				wantControls(t, fake, killed, simctl, closed, opened)
				if logReads(fake) != 0 || device.ios.closeInDoubt() {
					t.Fatalf("%d reads", logReads(fake))
				}
			})
		}
	}
}

// After such a close WebDriverAgent takes the app for ended. The next one is
// believed only once the log shows the end of the process.
func TestCloseInDoubtNeedsTheExit(t *testing.T) {
	t.Parallel()
	fake, device := givenUpShop(t)
	// The end of an older process, and of one with a longer number, is not it.
	logged(fake, 0, strings.Replace(boardExit(shopApp, closedExit), "54548", "54547", 1))
	logged(fake, 0, strings.Replace(boardExit(shopApp, closedExit), "54548", "545481", 1))
	// Nor the end of its web view's process, which names it and its pid.
	logged(fake, 0, "SpringBoard[9119:1f2ae3f7] [xpcservice<com.apple.WebKit.WebContent([app<"+shopApp+">:54548])>:456] Process exited: <RBSProcessExitContext| "+closedExit+">.")
	for reads := 1; reads <= 3; reads++ {
		if reads == 3 {
			fake.xcui.syslog.fails = 1
		}
		notClosed(t, device, run(t, device, launchAction(LaunchCold)))
		wantControls(t, fake, killed, simctl, closed)
		if logReads(fake) != reads {
			t.Fatalf("%d reads, want %d", logReads(fake), reads)
		}
	}
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	logged(fake, 0, workspaceExit(shopApp, closedExit))
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	wantControls(t, fake, killed, simctl, closed, opened)
	if next := run(t, device, wait("Search", 20*time.Second)); !next.Success || logReads(fake) != 4 || device.crash.crashes != 0 || device.crash.notResponding != 1 {
		t.Fatalf("%q, %d reads, %d crashes", next.ErrorMessage, logReads(fake), device.crash.crashes)
	}
}

// Where the log never shows the end, the doubt is over after a while.
func TestCloseIsNotInDoubtForEver(t *testing.T) {
	t.Parallel()
	fake, device := givenUpShop(t)
	fake.xcui.syslog.fails = 1000
	device.ios.givenUpAt = time.Now().Add(time.Minute - closeDoubtLimit)
	notClosed(t, device, run(t, device, launchAction(LaunchCold)))
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	device.ios.givenUpAt = time.Now().Add(-closeDoubtLimit)
	launchedCold(t, run(t, device, launchAction(LaunchCold)))
	if logReads(fake) != 1 {
		t.Fatalf("%d reads", logReads(fake))
	}
}

// An app that still runs after the script tried to close it, and ends later,
// did not crash.
func TestLateEndOfAClosedAppIsNoCrash(t *testing.T) {
	t.Parallel()
	fake, device := givenUpShop(t)
	device.ios.closedAt = time.Now().Add(-time.Minute)
	for _, state := range []int{appStateForeground, appStateNotRunning} {
		fake.mu.Lock()
		fake.launch.state = state
		fake.mu.Unlock()
		if result := run(t, device, snap()); !result.Success || device.crash.crashes != 0 || !device.frozen() {
			t.Fatalf("state %d: %q, %d crashes", state, result.ErrorMessage, device.crash.crashes)
		}
	}
}

// The end of a process the script closed is no reason of a later stop, also
// when it is logged after the app was opened again.
func TestExitOfTheClosedProcessIsNoLaterStop(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]string{"closed": closedExit, "killed": forceQuitExit} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := frozenShop(t, fakeFreeze{})
			launchedCold(t, run(t, device, launchAction(LaunchCold)))
			time.Sleep(hostClockStep + 100*time.Millisecond)
			logged(fake, 0, boardExit(shopApp, status))
			logged(fake, 0, workspaceExit(shopApp, status))
			fake.mu.Lock()
			fake.launch.state = appStateNotRunning
			fake.mu.Unlock()
			if note := stopNote(t, run(t, device, snap())); note != stopNotLogged || device.crash.crashes != 1 {
				t.Fatalf("%q", note)
			}
		})
	}
}

// But that of an app that outlived the step that was to close it is: it was not
// closed.
func TestCrashAfterACloseThatFailedHasItsReason(t *testing.T) {
	t.Parallel()
	fake, device := frozenShop(t, fakeFreeze{})
	if result := run(t, device, mobile(killed, map[string]any{"bundleId": shopApp})); result.Success || device.freeze.closedPID != shopPID {
		t.Fatalf("%q", result.ErrorMessage)
	}
	fake.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	device.ios.closedAt = time.Now().Add(-time.Minute)
	for _, action := range []protocol.Action{wait("Search", 20*time.Second), tap(nil)} {
		if result := run(t, device, action); !result.Success {
			t.Fatalf("%q", result.ErrorMessage)
		}
	}
	time.Sleep(hostClockStep + 100*time.Millisecond)
	logged(fake, 0, boardExit(shopApp, trapExit))
	fake.mu.Lock()
	fake.launch.state = appStateNotRunning
	fake.mu.Unlock()
	if note := stopNote(t, run(t, device, snap())); !strings.Contains(note, "SIGTRAP") {
		t.Fatalf("%q", note)
	}
}

// A kill that the script wrote itself is sent once, as it is. Whatever came of
// it, the next cold launch works.
func TestScriptsOwnKillIsSentAsWritten(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		freeze fakeFreeze
		script string
		args   map[string]any
		passes bool
	}{
		"works":             {fakeFreeze{realDevice: true}, killed, map[string]any{"bundleId": shopApp}, true},
		"answers false":     {fakeFreeze{realDevice: true, killFails: true}, killed, map[string]any{"bundleId": shopApp}, true},
		"on a simulator":    {fakeFreeze{}, killed, map[string]any{"bundleId": shopApp}, false},
		"simctl":            {fakeFreeze{}, simctl, simctlKill, true},
		"simctl on an iPad": {fakeFreeze{realDevice: true}, simctl, simctlKill, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := frozenShop(t, test.freeze)
			if result := run(t, device, mobile(test.script, test.args)); result.Success != test.passes {
				t.Fatalf("%q", result.ErrorMessage)
			}
			wantControls(t, fake, test.script)
			// An app that still runs is seen running, and stays the frozen one.
			device.ios.closedAt = time.Now().Add(-time.Minute)
			run(t, device, snap())
			fake.onFreeze(func(z *fakeFreeze) { z.killFails = false })
			gone := fake.launch.state == appStateNotRunning
			launchedCold(t, run(t, device, launchAction(LaunchCold)))
			if sent := controls(fake); sent[0] != killed || gone != (name == "works" || name == "simctl") || device.crash.crashes != 0 || logReads(fake) != 0 {
				t.Fatalf("commands %v, gone %v, %d crashes", sent, gone, device.crash.crashes)
			}
		})
	}
}

// Without the check, and for an app that is not frozen, or not any more, the
// commands are what they were.
func TestOnlyAFrozenAppIsKilled(t *testing.T) {
	t.Parallel()
	steps := func(t *testing.T, fake *fakeAppium, device *Appium) {
		t.Helper()
		controls(fake)
		launchedCold(t, run(t, device, launchAction(LaunchCold)))
		wantControls(t, fake, closed, opened)
		run(t, device, terminateShop)
		run(t, device, activateShop)
		run(t, device, executeClose)
		wantControls(t, fake, closed, opened, closed)
		if logReads(fake) != 0 || device.freeze.closedPID != 0 {
			t.Fatalf("%d reads", logReads(fake))
		}
	}
	unchecked := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}, xcui: fakeXCUITest{waits: freezeWaits()}}
	device := startShop(t, unchecked, nil)
	unchecked.onFreeze(func(z *fakeFreeze) { z.until = time.Now().Add(time.Second) })
	steps(t, unchecked, device)
	calm := &fakeAppium{looks: 2, launch: &fakeLaunch{state: appStateForeground}}
	device = startFreezeShop(t, calm, nil)
	checked(t, device)
	steps(t, calm, device)
	back, device := frozenShop(t, fakeFreeze{})
	back.onFreeze(func(z *fakeFreeze) { z.until = time.Time{} })
	if result := run(t, device, wait("Search", 20*time.Second)); !result.Success {
		t.Fatalf("%q", result.ErrorMessage)
	}
	steps(t, back, device)
}

// A run that stops ends the close at once, wherever it is.
func TestStopEndsTheClose(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	for name, freeze := range map[string]fakeFreeze{"in the kill": {killHold: hold}, "in the close": {killFails: true, closeHold: hold}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, device := frozenShop(t, freeze)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			time.AfterFunc(300*time.Millisecond, cancel)
			action, started := launchAction(LaunchCold), time.Now()
			result, err := device.Execute(ctx, &action)
			if took := time.Since(started); err != nil || result.Success || took > hold-200*time.Millisecond {
				t.Fatalf("%v, %q after %s", err, result.ErrorMessage, took)
			}
			if sent := controls(fake); slices.Contains(sent, opened) || freeze.killHold > 0 && slices.Contains(sent, closed) {
				t.Fatalf("commands %v", sent)
			}
		})
	}
}

// A kill that gets no answer is left: here the close then gets none either.
func TestKillThatHangsIsLeft(t *testing.T) {
	t.Parallel()
	const hold = 2 * time.Second
	_, device := frozenShop(t, fakeFreeze{killHold: hold})
	device.freeze.closeTimes.kill, device.freeze.closeTimes.terminate = hold/10, hold/10
	result := run(t, device, terminateShop)
	if result.Success || !strings.HasSuffix(result.ErrorMessage, errNotClosed.Error()) || result.Duration > hold*9/10 {
		t.Fatalf("%q in %s", result.ErrorMessage, result.Duration)
	}
}

// Teardown steps share half a minute: they kill the app or fail at once.
func TestTeardownStepOnlyKills(t *testing.T) {
	t.Parallel()
	for _, step := range []protocol.Action{launchAction(LaunchCold), terminateShop} {
		fake, device := frozenShop(t, fakeFreeze{killFails: true})
		device.BeginTeardownSteps()
		notClosed(t, device, run(t, device, step))
		wantControls(t, fake, killed, simctl)
		fake.onFreeze(func(z *fakeFreeze) { z.killFails = false })
		if result := run(t, device, step); !result.Success {
			t.Fatalf("%q", result.ErrorMessage)
		}
		if sent := controls(fake); !slices.Equal(sent[:3], []string{killed, simctl, closed}) {
			t.Fatalf("commands %v", sent)
		}
	}
}

// One that closes a frozen app that ended meanwhile passes, but not while a
// close of it is in doubt.
func TestTeardownStepClosesAnAppThatEnded(t *testing.T) {
	t.Parallel()
	ended := func(fake *fakeAppium) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.xcui.freeze.until, fake.launch.state = time.Time{}, appStateNotRunning
	}
	fake, device := frozenShop(t, fakeFreeze{})
	ended(fake)
	device.BeginTeardownSteps()
	// The end is counted first: the app is not frozen any more, so it is not
	// killed, and the close answers at once.
	if result := run(t, device, terminateShop); !isCrash(result) || device.frozen() || device.crash.crashes != 1 {
		t.Fatalf("%q", result.ErrorMessage)
	}
	wantControls(t, fake, closed)
	// Once its stop was counted it is not frozen any more.
	fake, device = frozenShop(t, fakeFreeze{})
	ended(fake)
	// The step does not wait for the app, so it is not started again before it.
	device.freeze.gaveUpAt = time.Now()
	if run(t, device, snap()); device.crash.crashes != 1 {
		t.Fatalf("%d crashes", device.crash.crashes)
	}
	device.BeginTeardownSteps()
	if result := run(t, device, terminateShop); !result.Success {
		t.Fatalf("%q", result.ErrorMessage)
	}
	wantControls(t, fake, closed)
	fake, device = givenUpShop(t)
	device.BeginTeardownSteps()
	notClosed(t, device, run(t, device, terminateShop))
	wantControls(t, fake, killed, simctl)
}

// The freeze check is not switched on for a teardown step, which would wait
// for a frozen app; one that is on stays on.
func TestTeardownDoesNotSwitchTheCheckOn(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{looks: 2}
	device := startFreezeShop(t, fake, nil)
	fake.onFreeze(func(z *fakeFreeze) { z.infoAsks = 0 }) // The session asks once as it opens.
	device.BeginTeardownSteps()
	result := run(t, device, tap(nil))
	if writes := freezeWrites(fake); !result.Success || len(writes) != 0 || fake.xcui.freeze.infoAsks != 0 || device.freeze.unproven {
		t.Fatalf("%q, writes %v", result.ErrorMessage, writes)
	}
	fake = &fakeAppium{looks: 2}
	device = startFreezeShop(t, fake, nil)
	checked(t, device)
	device.BeginTeardownSteps()
	run(t, device, tap(nil))
	if writes := freezeWrites(fake); !slices.Equal(writes, []string{freezeOn}) || !device.driver.looks.now().on {
		t.Fatalf("writes %v", writes)
	}
}

// The times of a real close: WebDriverAgent answers after the 90 s of XCTest,
// and all commands fit into the time the step gets for them.
func TestCloseTimes(t *testing.T) {
	t.Parallel()
	device := startFreezeShop(t, &fakeAppium{looks: 2}, nil)
	device.resetFreezeCheck()
	if times := device.freeze.closeTimes; times != frozenCloseTimes || times.givenUp >= 90*time.Second || times.terminate <= 90*time.Second || 2*times.kill+times.terminate > frozenCloseTimeout {
		t.Fatalf("%+v", times)
	}
	// The longest close of the lab ended the app 237 s after the freeze. A doubt
	// that lasts longer fails cold launches of an app that is long gone.
	if closeDoubtLimit < 4*time.Minute || closeDoubtLimit > 5*time.Minute {
		t.Fatalf("%s", closeDoubtLimit)
	}
}
