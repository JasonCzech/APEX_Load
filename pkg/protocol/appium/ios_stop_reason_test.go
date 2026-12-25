package appium

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// fakeSyslog is the device log an XCUITest session serves: a read answers
// what came since the last one. The server has its own clock, which stamps
// the entries and every answer's Date header.
type fakeSyslog struct {
	// lines are the entries not read yet, each from its own time on.
	lines []syslogLine
	// reads counts the reads of the syslog, on any platform; readHold is how
	// long each takes, and fails how many of the next fail.
	reads, fails int
	readHold     time.Duration
	// ahead is how far the server's clock is ahead of the test's, and behind
	// how far the Date header, in whole seconds, is behind that clock. noDate
	// leaves the header out.
	ahead, behind time.Duration
	noDate        bool
	dated         time.Time
	// onRead, when set, is called as a read arrives.
	onRead func()
	// onActivate is the status the app ends with while the next activation
	// runs, which then takes activateHold.
	onActivate   string
	activateHold time.Duration
}

type syslogLine struct {
	at      time.Time
	message string
}

// stampDate writes the header an answer's log times are measured against.
func (s *fakeSyslog) stampDate(header http.Header) {
	if s.noDate {
		header["Date"] = nil
		return
	}
	s.dated = time.Now()
	header.Set("Date", s.headerTime().Format(http.TimeFormat))
}

func (s *fakeSyslog) headerTime() time.Time { return s.dated.Add(s.ahead).UTC().Truncate(time.Second) }

// stamp is the server's time for what happened at at.
func (s *fakeSyslog) stamp(at time.Time) float64 {
	return float64(s.headerTime().Add(s.behind).Add(at.Sub(s.dated)).UnixMilli())
}

func (f *fakeAppium) answerSyslog(path, script string, body map[string]any, reply func(int, any)) bool {
	s := &f.xcui.syslog
	if script == "mobile: activateApp" && s.onActivate != "" {
		s.lines = append(s.lines, syslogLine{time.Now().Add(s.activateHold / 10), boardExit(shopApp, s.onActivate)})
		s.onActivate = ""
		f.mu.Unlock()
		time.Sleep(s.activateHold)
		f.mu.Lock()
		return false
	}
	if path != "/session/s1/se/log" || body["type"] != "syslog" {
		return false
	}
	s.reads++
	f.logReads++
	if s.onRead != nil {
		s.onRead()
	}
	if s.readHold > 0 {
		time.Sleep(s.readHold)
	}
	if s.fails > 0 {
		s.fails--
		reply(500, map[string]any{"error": "unknown error", "message": "No logs currently available. Is the device " + realUDID + " started?"})
		return true
	}
	entries, later := []logEntry{}, []syslogLine(nil)
	for _, line := range s.lines {
		if line.at.After(time.Now()) {
			later = append(later, line)
			continue
		}
		entries = append(entries, logEntry{Timestamp: s.stamp(line.at), Level: "ALL", Message: line.message})
	}
	s.lines = later
	reply(200, entries)
	return true
}

// Exits as iPadOS 27.3 logged them on the lab's simulator, in the two forms
// of the entry: the app named before the words, and after them.
const (
	trapExit      = "specific, status:<RBSProcessExitStatus| domain:signal(2) code:SIGTRAP(5)>"
	segvExit      = "specific, status:<RBSProcessExitStatus| domain:signal(2) code:SIGSEGV(11)>"
	abortExit     = "specific, status:<RBSProcessExitStatus| domain:signal(2) code:SIGABRT(6)>"
	closedExit    = "specific, status:<RBSProcessExitStatus| domain:runningboard(15) code:0>"
	forceQuitExit = "specific, status:<RBSProcessExitStatus| domain:frontboard(10) code:force-quit(0xfbfbfbfb)>"
	voluntaryExit = "voluntary"

	trapReason   = "iOS says it crashed: SIGTRAP (its own code stopped on an error)"
	closedReason = "iOS says it was closed on request; no step of this script did that"
)

func boardExit(app, status string) string {
	return "2026-12-23 18:53:10.123 Df SpringBoard[9119:1f2ae3f7] [com.apple.FrontBoard:Process] [app<" + app + ">:54548] Process exited: <RBSProcessExitContext| " + status + ">."
}

func workspaceExit(app, status string) string {
	return "2026-12-23 18:53:10.124 Df SpringBoard[9119:1f2ae3f7] [com.apple.SpringBoard:Workspace] Process exited: <FBApplicationProcess: 0x105f3c200; app<" + app + ">:54548(v81F2)> -> <RBSProcessExitContext| " + status + ">"
}

// logged adds an entry to the device's log, at a time before now or later.
func logged(fake *fakeAppium, after time.Duration, message string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.xcui.syslog.lines = append(fake.xcui.syslog.lines, syslogLine{time.Now().Add(after), message})
}

func logReads(fake *fakeAppium) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return fake.xcui.syslog.reads
}

// stopNote is the reason a crashed step's evidence gives, which its error
// ends with too.
func stopNote(t *testing.T, result *protocol.Result) string {
	t.Helper()
	excerpt, _ := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
	note, _ := excerpt["note"].(string)
	closed, _ := excerpt["closed_from_outside"].(bool)
	happened := " stopped: "
	if closed {
		happened = " was closed from outside the script: "
	}
	if !isCrash(result) || !strings.Contains(result.ErrorMessage, happened+note+". It was not running (app state 1, read twice), last seen in front ") {
		t.Fatalf("%q, evidence %v", result.ErrorMessage, excerpt)
	}
	return note
}

// stopWith is a step during which the app stops, with these entries in the
// device's log.
func stopWith(t *testing.T, syslog fakeSyslog, entries ...string) (*fakeAppium, *protocol.Result) {
	t.Helper()
	fake := &fakeAppium{xcui: fakeXCUITest{syslog: syslog}}
	device := startShop(t, fake, nil)
	for _, entry := range entries {
		logged(fake, 0, entry)
	}
	setStates(fake, appStateNotRunning)
	return fake, run(t, device, snap())
}

var (
	activateShop  = protocol.Action{Type: "appium_activate_app", Params: map[string]any{"bundle_id": shopApp}}
	terminateShop = protocol.Action{Type: "appium_terminate_app", Params: map[string]any{"bundle_id": shopApp}}
)

func TestSyslogExitLineNamesSignal(t *testing.T) {
	for name, exit := range map[string]string{"app first": boardExit(shopApp, segvExit), "words first": workspaceExit(shopApp, segvExit)} {
		fake, result := stopWith(t, fakeSyslog{}, "a line before it", exit, "a line after it")
		const reason = "iOS says it crashed: SIGSEGV (it used memory it may not use)"
		if note := stopNote(t, result); note != reason {
			t.Fatalf("%s: %q", name, result.ErrorMessage)
		}
		if start := "app_crash: " + shopApp + " stopped: " + reason + ". "; !strings.HasPrefix(result.ErrorMessage, start) {
			t.Fatalf("%s: %q", name, result.ErrorMessage)
		}
		excerpt := result.ProtocolEvidence[DeviceCrashEvidence].(map[string]any)
		if excerpt["source"] != crashSourceAppState || excerpt["kind"] != crashKindCrash || excerpt["lines"] != nil || logReads(fake) != 1 {
			t.Fatalf("%s: evidence %v after %d reads", name, excerpt, logReads(fake))
		}
	}
}

func TestEachKnownExitHasItsText(t *testing.T) {
	signal := func(code string) string {
		return "specific, status:<RBSProcessExitStatus| domain:signal(2) code:" + code + ">"
	}
	for status, want := range map[string]appExit{
		trapExit:             {reason: trapReason, crashed: true},
		signal("5"):          {reason: trapReason, crashed: true},
		segvExit:             {reason: "iOS says it crashed: SIGSEGV (it used memory it may not use)", crashed: true},
		abortExit:            {reason: "iOS says it crashed: SIGABRT (it gave up after an error)", crashed: true},
		signal("SIGKILL(9)"): {reason: "iOS says a signal ended it (SIGKILL)", byMemory: true},
		signal("9"):          {reason: "iOS says a signal ended it (9)", byMemory: true},
		closedExit:           {reason: closedReason, fromOutside: true},
		forceQuitExit:        {reason: "iOS says it was force-quit; no step of this script did that", fromOutside: true},
		voluntaryExit:        {reason: "iOS says the app ended itself"},
		signal("SIGBUS(10)"): {reason: "iOS says a signal ended it (SIGBUS)", crashed: true},
		signal("SIGILL(4)"):  {reason: "iOS says a signal ended it (SIGILL)", crashed: true},
		signal("15"):         {reason: "iOS says a signal ended it (15)"},
		"specific, status:<RBSProcessExitStatus| domain:jetsam(1) code:per-process-limit(3)>": {reason: "iOS says it ended the app to free memory", byMemory: true},
	} {
		for _, entry := range []string{boardExit(shopApp, status), workspaceExit(shopApp, status), boardExit(shopApp+"((null))", status)} {
			if exit, found := parseAppExit(entry, shopApp); !found || exit != want {
				t.Errorf("%s: %+v, want %+v", entry, exit, want)
			}
		}
	}
}

// A domain and code nobody has seen yet are named, cleaned and short.
func TestUnknownExitKeepsCleanedPair(t *testing.T) {
	const unknown = "iOS gives a reason APEX Load does not know yet: "
	for status, want := range map[string]string{
		"domain:frontboard(10) code:watchdog(0x8badf00d)":                                   "frontboard(10), watchdog(0x8badf00d)",
		"domain:runningboard(15) code:7":                                                    "runningboard(15), 7",
		"domain:spring/board%(20) code:per-process_limit\u00e9(3)":                          "springboard(20), per-process_limit(3)",
		"domain:" + strings.Repeat("d", 60) + "(4) code:" + strings.Repeat("c", 60) + "(5)": strings.Repeat("d", 32) + "(4), " + strings.Repeat("c", 32) + "(5)",
	} {
		exit, found := parseAppExit(boardExit(shopApp, "specific, status:<RBSProcessExitStatus| "+status+">"), shopApp)
		if !found || exit.reason != unknown+want || exit.fromOutside {
			t.Errorf("%s: %+v", status, exit)
		}
	}
}

func TestExitInAnotherFormKeepsNothingRaw(t *testing.T) {
	for _, status := range []string{
		"", "killed", "specific, status:<RBSProcessExitStatus| domain:2 code:5>", "specific, status:<RBSProcessExitStatus| domain:signal(2) code:>",
		"specific, status:<RBSProcessExitStatus| domain:signal(2) code:SIGTRAP(123456789012345)>",
		"specific, status:<RBSProcessExitStatus| domain:runningboard(15) code:0123456789012>",
	} {
		if exit, found := parseAppExit(boardExit(shopApp, status), shopApp); !found || exit.reason != stopInUnknownWords {
			t.Errorf("%q: %+v, found %v", status, exit, found)
		}
	}
}

func TestExitOfAnotherAppIsIgnored(t *testing.T) {
	t.Parallel()
	others := []string{
		boardExit(shopApp+".widget", trapExit), workspaceExit(shopApp+"ping", trapExit), boardExit("com.example", trapExit), boardExit(mapsApp, trapExit),
		// Entries about this app that are no exit in words, or not in these.
		"runningboardd[9122:1f2ad325] [app<" + shopApp + ">:54548] termination reported by launchd (2, 5, 5)",
		"runningboardd[9122:1f2ad325] process [app<" + shopApp + "((null))>:54548] exited with context <RBSProcessExitContext| " + trapExit + ">",
	}
	for _, entry := range others {
		if exit, found := parseAppExit(entry, shopApp); found {
			t.Errorf("%s: %+v", entry, exit)
		}
	}
	if _, result := stopWith(t, fakeSyslog{}, others...); stopNote(t, result) != stopNotLogged {
		t.Fatalf("%q", result.ErrorMessage)
	}
	// Both apps in one entry: this one is named too.
	if _, found := parseAppExit("app<"+shopApp+".widget> "+boardExit(shopApp, trapExit), shopApp); !found {
		t.Error("an entry that names a longer bundle id first was left out")
	}
}

// The exit of an app's helper process (its web view's) names the app inside
// its own name: it is not the app's exit, and does not hide the app's.
func TestHelperProcessExitIsNotTheApps(t *testing.T) {
	t.Parallel()
	helper := "xpcservice<com.apple.WebKit.WebContent([app<" + shopApp + ">:123])>:456"
	others := []string{
		"2026-12-23 18:53:10.125 Df SpringBoard[9119:1f2ae3f7] [com.apple.FrontBoard:Process] [" + helper + "] Process exited: <RBSProcessExitContext| " + closedExit + ">.",
		"2026-12-23 18:53:10.126 Df SpringBoard[9119:1f2ae3f7] Process exited: <FBExtensionProcess: 0x105f3c200; " + helper + " -> <RBSProcessExitContext| " + closedExit + ">>",
	}
	for _, entry := range others {
		if exit, found := parseAppExit(entry, shopApp); found {
			t.Errorf("%s: %+v", entry, exit)
		}
	}
	// The helper's exit is the last one logged.
	_, result := stopWith(t, fakeSyslog{}, append([]string{boardExit(shopApp, segvExit)}, others...)...)
	if note := stopNote(t, result); note != "iOS says it crashed: SIGSEGV (it used memory it may not use)" {
		t.Fatalf("%q", note)
	}
}

// An exit from before the app was last opened or seen is not this stop,
// however the server's clock runs and also as the newest entry.
func TestOlderExitIsNotThisStop(t *testing.T) {
	for _, ahead := range []time.Duration{0, 3 * time.Hour, -3 * time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{xcui: fakeXCUITest{syslog: fakeSyslog{ahead: ahead}}}
			device := startShop(t, fake, map[string]any{"appium_evidence_relaunch_after_crash": false})
			logged(fake, -10*time.Second, boardExit(shopApp, trapExit))
			setStates(fake, appStateNotRunning)
			if note := stopNote(t, run(t, device, snap())); note != stopLogEmpty {
				t.Fatalf("an old exit: %q", note)
			}
			// One from now is found on the same clock.
			setStates(fake, appStateNotRunning, appStateNotRunning)
			logged(fake, 0, boardExit(shopApp, segvExit))
			device.ios.opened(time.Now().Add(-time.Second))
			if note := stopNote(t, run(t, device, snap())); !strings.Contains(note, "SIGSEGV") {
				t.Fatalf("a new exit: %q", note)
			}
		})
	}
}

// A crashed app still answers "in front" for a moment.
func TestExitJustBeforeAFrontAnswerCounts(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	logged(fake, -500*time.Millisecond, boardExit(shopApp, trapExit))
	if result := run(t, device, snap()); !result.Success {
		t.Fatalf("%q", result.ErrorMessage)
	}
	setStates(fake, appStateNotRunning)
	if note := stopNote(t, run(t, device, snap())); note != trapReason {
		t.Fatalf("%q", note)
	}
}

func TestLastOfTwoExitsCounts(t *testing.T) {
	if _, result := stopWith(t, fakeSyslog{}, boardExit(shopApp, segvExit), workspaceExit(shopApp, trapExit)); stopNote(t, result) != trapReason {
		t.Fatalf("%q", result.ErrorMessage)
	}
}

// An app that crashes while it starts does so before the command that
// starts it is answered.
func TestCrashDuringLaunchHasItsReason(t *testing.T) {
	early := fakeSyslog{onActivate: trapExit, activateHold: 1500 * time.Millisecond}
	t.Run("activate", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{xcui: fakeXCUITest{syslog: early}}
		device := startShop(t, fake, nil)
		setStates(fake, appStateForeground, appStateNotRunning)
		if note := stopNote(t, run(t, device, activateShop)); note != trapReason {
			t.Fatalf("%q", note)
		}
	})
	t.Run("launch", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{readyAfter: 1_000_000, xcui: fakeXCUITest{syslog: early}}
		device := startShop(t, fake, nil)
		// In front before the check and the launch, closed by the launch.
		setStates(fake, appStateForeground, appStateForeground, appStateNotRunning)
		if note := stopNote(t, run(t, device, launchAction(LaunchCold))); note != trapReason {
			t.Fatalf("%q", note)
		}
	})
	t.Run("relaunch by APEX", func(t *testing.T) {
		t.Parallel()
		fake := &fakeAppium{}
		device := startShop(t, fake, nil)
		setStates(fake, appStateNotRunning)
		logged(fake, 0, boardExit(shopApp, segvExit))
		stopNote(t, run(t, device, snap()))
		fake.mu.Lock()
		fake.xcui.syslog.onActivate, fake.xcui.syslog.activateHold = early.onActivate, early.activateHold
		fake.mu.Unlock()
		if note := stopNote(t, run(t, device, snap())); note != trapReason || activated(fake) != 1 || device.crash.crashes != 2 {
			t.Fatalf("%q, %d activations, %d crashes", note, activated(fake), device.crash.crashes)
		}
	})
}

func TestScriptCloseThenCrashNamesTheCrash(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning)
	run(t, device, terminateShop)
	logged(fake, 0, boardExit(shopApp, closedExit))
	setStates(fake, appStateForeground)
	run(t, device, activateShop)
	setStates(fake, appStateNotRunning)
	logged(fake, 0, boardExit(shopApp, trapExit))
	if note := stopNote(t, run(t, device, snap())); note != trapReason {
		t.Fatalf("%q", note)
	}
}

// The script's own close, logged just before the script opens the app
// again, looks up to a second younger than it is: it is never taken for
// somebody else's.
func TestScriptCloseIsNotBlamedOnOthers(t *testing.T) {
	fake := &fakeAppium{xcui: fakeXCUITest{syslog: fakeSyslog{behind: 900 * time.Millisecond}}}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning)
	run(t, device, terminateShop)
	logged(fake, 0, boardExit(shopApp, closedExit))
	time.Sleep(50 * time.Millisecond)
	if note := stopNote(t, run(t, device, activateShop)); note != stopNotLogged {
		t.Fatalf("%q", note)
	}
	// A crash as close before the start is allowed the second.
	log := hostLog{answered: time.Now(), hostTime: time.Unix(1_800_000_000, 0)}
	at := func(after time.Duration) float64 { return float64(log.hostTime.Add(after).UnixMilli()) }
	for name, test := range map[string]struct {
		status string
		after  time.Duration
		want   string
	}{
		"closed 0.5 s after":   {closedExit, 500 * time.Millisecond, ""},
		"closed 1.1 s after":   {closedExit, 1100 * time.Millisecond, closedReason},
		"force-quit 0.5 s":     {forceQuitExit, 500 * time.Millisecond, ""},
		"crashed 0.5 s after":  {trapExit, 500 * time.Millisecond, trapReason},
		"crashed 0.1 s before": {trapExit, -100 * time.Millisecond, ""},
	} {
		log.entries = []logEntry{{Timestamp: at(test.after), Message: boardExit(shopApp, test.status)}}
		if exit := log.lastExit(shopApp, log.answered); exit.reason != test.want {
			t.Errorf("%s: %q", name, exit.reason)
		}
	}
}

func TestScriptCloseReadsNoLog(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateForeground, appStateNotRunning)
	for _, step := range []protocol.Action{terminateShop, snap()} {
		if result := run(t, device, step); !result.Success {
			t.Fatalf("%s: %q", step.Type, result.ErrorMessage)
		}
	}
	launched := &fakeAppium{launch: &fakeLaunch{state: appStateForeground}}
	if result := run(t, startShop(t, launched, nil), launchAction(LaunchCold)); !result.Success || logReads(fake)+logReads(launched) != 0 {
		t.Fatalf("%q, %d and %d reads", result.ErrorMessage, logReads(fake), logReads(launched))
	}
}

func TestLateExitLineIsFoundBySecondRead(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning)
	logged(fake, appStateRecheck+500*time.Millisecond, boardExit(shopApp, trapExit))
	if note := stopNote(t, run(t, device, snap())); note != trapReason || logReads(fake) != 2 {
		t.Fatalf("%q after %d reads", note, logReads(fake))
	}
}

func TestAtMostTwoLogReadsPerStop(t *testing.T) {
	t.Parallel()
	fake, result := stopWith(t, fakeSyslog{}, "a line")
	if stopNote(t, result) != stopNotLogged || logReads(fake) != 2 {
		t.Fatalf("%q after %d reads", result.ErrorMessage, logReads(fake))
	}
	fake, _ = stopWith(t, fakeSyslog{fails: 9})
	if logReads(fake) != 2 {
		t.Fatalf("%d failed reads", logReads(fake))
	}
}

func TestPassingStepsReadNoLog(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	for _, step := range []protocol.Action{tap(nil), snap(), wait("Gone", 300*time.Millisecond), activateShop} {
		if err := device.BeginIteration(context.Background()); err != nil {
			t.Fatal(err)
		}
		run(t, device, step)
	}
	// A stop found as the virtual user ends is only counted.
	setStates(fake, appStateNotRunning)
	if flushed := device.FlushDeviceSamples(); flushed == nil || flushed.AppCrashes != 1 || logReads(fake) != 0 {
		t.Fatalf("%+v, %d reads", flushed, logReads(fake))
	}
}

// The log is read after the step's time is taken, and out of the
// transactions around it.
func TestLogReadIsNotStepTime(t *testing.T) {
	t.Parallel()
	const hold = 400 * time.Millisecond
	fake := &fakeAppium{xcui: fakeXCUITest{syslog: fakeSyslog{readHold: hold}}}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning)
	result, wall := timedRun(t, device, snap())
	if reads := 2*hold + stopReasonPause; stopNote(t, result) != stopLogEmpty || result.ExcludedTime < reads || result.Duration > wall-reads {
		t.Fatalf("duration %s, excluded %s of %s", result.Duration, result.ExcludedTime, wall)
	}
	// Between iterations it is no step's time at all.
	fake = &fakeAppium{}
	device = startShop(t, fake, nil)
	setStates(fake, appStateNotRunning, appStateNotRunning, appStateNotRunning, appStateForeground)
	logged(fake, 0, boardExit(shopApp, trapExit))
	if err := device.BeginIteration(context.Background()); err != nil {
		t.Fatal(err)
	}
	reads := logReads(fake)
	if result := run(t, device, snap()); stopNote(t, result) != trapReason || !strings.HasSuffix(result.ErrorMessage, " before (detected before the step began)") || reads != 1 || logReads(fake) != 1 {
		t.Fatalf("%q, %d reads, then %d", result.ErrorMessage, reads, logReads(fake))
	}
}

// Appium keeps the newest 10,000 entries: a full read may have lost the
// exit, unless it reaches back to when the app was still there.
func TestFullBufferSaysItDidNotReachBack(t *testing.T) {
	for name, test := range map[string]struct {
		entries int
		oldest  time.Duration
		want    string
	}{
		"lost":         {serverLogBufferEntries, 0, stopLogCut},
		"reaches back": {serverLogBufferEntries, -time.Minute, stopNotLogged},
		"not full":     {serverLogBufferEntries - 1, 0, stopNotLogged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			setStates(fake, appStateNotRunning)
			// Long after the app was last seen in front.
			device.ios.aliveFrom = time.Now().Add(-10 * time.Second)
			logged(fake, test.oldest, "the oldest line")
			for range test.entries - 1 {
				logged(fake, 0, "a line")
			}
			if note := stopNote(t, run(t, device, snap())); note != test.want {
				t.Fatalf("%q", note)
			}
		})
	}
}

// A log with nothing from the time of the stop does not say that iOS gave no
// reason: the server's capture may never have started, or have ended before.
func TestLogWithoutThatTimeIsNotNoReason(t *testing.T) {
	t.Parallel()
	if fake, result := stopWith(t, fakeSyslog{}); stopNote(t, result) != stopLogEmpty || logReads(fake) != 2 {
		t.Fatalf("%q after %d reads", result.ErrorMessage, logReads(fake))
	}
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	logged(fake, -2*time.Minute, "an old line")
	logged(fake, -time.Minute, "the last line before the capture ended")
	setStates(fake, appStateNotRunning)
	if result := run(t, device, snap()); stopNote(t, result) != stopLogEmpty || logReads(fake) != 2 {
		t.Fatalf("%q after %d reads", result.ErrorMessage, logReads(fake))
	}
}

// A proxy between APEX and Appium can write a Date header of its own. One
// that is behind the entries' clock would make an old exit look new.
func TestDateOfAnotherClockGivesNoReason(t *testing.T) {
	t.Parallel()
	fake := &fakeAppium{xcui: fakeXCUITest{syslog: fakeSyslog{behind: 5 * time.Second}}}
	device := startShop(t, fake, nil)
	logged(fake, -3*time.Second, boardExit(shopApp, closedExit))
	logged(fake, 0, "a line")
	setStates(fake, appStateNotRunning)
	if note := stopNote(t, run(t, device, snap())); note != stopLogUnread {
		t.Fatalf("%q", note)
	}
}

// The script's own close can be logged after the script opened the app again,
// and the crash that followed later still.
func TestCloseFromOutsideIsBelievedAfterTheSecondRead(t *testing.T) {
	for name, test := range map[string]struct{ later, want string }{
		"a crash after it": {boardExit(shopApp, trapExit), trapReason}, "nothing after it": {"a line", closedReason},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeAppium{}
			device := startShop(t, fake, nil)
			setStates(fake, appStateNotRunning)
			device.ios.aliveFrom = time.Now().Add(-2 * time.Second)
			logged(fake, 0, boardExit(shopApp, closedExit))
			logged(fake, appStateRecheck+500*time.Millisecond, test.later)
			if note := stopNote(t, run(t, device, snap())); note != test.want || logReads(fake) != 2 {
				t.Fatalf("%q after %d reads", note, logReads(fake))
			}
		})
	}
}

func TestUnreadableLogKeepsTheCrash(t *testing.T) {
	exit := boardExit(shopApp, trapExit)
	for name, test := range map[string]struct {
		syslog  fakeSyslog
		entries []string
		want    string
	}{
		"no log":                {fakeSyslog{fails: 9}, []string{exit}, stopLogUnread},
		"no date":               {fakeSyslog{noDate: true}, []string{exit}, stopLogUnread},
		"the first read failed": {fakeSyslog{fails: 1}, []string{exit}, trapReason},
		// What the failed read took is lost.
		"nothing in the second": {fakeSyslog{fails: 1}, []string{"a line"}, stopLogUnread},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, result := stopWith(t, test.syslog, test.entries...)
			if note := stopNote(t, result); note != test.want || result.ClientMetrics.Device.AppCrashes != 1 || strings.Contains(result.ErrorMessage, "No logs") {
				t.Fatalf("%q, %+v", result.ErrorMessage, result.ClientMetrics.Device)
			}
			noDeviceText(t, "the result", result)
		})
	}
	// A run that stops waits for nothing more.
	fake := &fakeAppium{}
	device := startShop(t, fake, nil)
	setStates(fake, appStateNotRunning)
	stopping, cancel := context.WithCancel(context.Background())
	fake.mu.Lock()
	fake.xcui.syslog.readHold, fake.xcui.syslog.onRead = 300*time.Millisecond, cancel
	fake.mu.Unlock()
	action := snap()
	result, err := device.Execute(stopping, &action)
	if err != nil || stopNote(t, result) != stopLogUnread || logReads(fake) != 1 {
		t.Fatalf("%v, %q after %d reads", err, result.ErrorMessage, logReads(fake))
	}
}

// holdsNumber reports a number in a text that is not a part of a longer one, of
// a time or of an id.
func holdsNumber(text, number string) bool {
	return regexp.MustCompile(`(^|[^0-9a-f.])` + number + `($|[^0-9a-f])`).MatchString(text)
}

func TestNoLogLinePidOrUDIDInResult(t *testing.T) {
	t.Parallel()
	private := []string{
		"backboardd[77:1] connected " + realUDID + " " + personalName, "BankApp[4711:1] [com.example.bank:Login] user signed in",
		boardExit("com.example.bank", trapExit),
	}
	for name, exit := range map[string]string{
		"known": workspaceExit(shopApp, trapExit), "unknown": workspaceExit(shopApp, "specific, status:<RBSProcessExitStatus| domain:odd(3) code:4>"),
		"no status": workspaceExit(shopApp, personalName+" 54548"), "none": "a line",
	} {
		fake := &fakeAppium{xcui: fakeXCUITest{device: fakeIOSDevice{infos: []map[string]any{realInfo(0)}}}}
		device, err := startAppiumWith(t, fake, map[string]any{"platformName": "iOS", "appium:automationName": "XCUITest", "appium:bundleId": shopApp, "appium:udid": realUDID}, local(noHubCorrection))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range append(private, exit) {
			logged(fake, 0, line)
		}
		setStates(fake, appStateNotRunning)
		result := run(t, device, snap())
		stopNote(t, result)
		result.DependencyTarget = "" // the test server's port
		kept, err := json.Marshal(map[string]any{"result": result, "record": device.SessionRecord()})
		if err != nil {
			t.Fatal(err)
		}
		noDeviceText(t, name, string(kept))
		for _, raw := range []string{"v81F2", "SpringBoard", "RBSProcess", "Process exited", "bank", "105f3c200", "2026-12-23 18:53"} {
			if strings.Contains(string(kept), raw) {
				t.Errorf("%s: the result holds %q: %s", name, raw, kept)
			}
		}
		for _, pid := range []string{"54548", "4711", "9119"} {
			if holdsNumber(string(kept), pid) {
				t.Errorf("%s: the result holds %q: %s", name, pid, kept)
			}
		}
	}
}

// A kept device log is Android's only: the lines read for a reason go
// nowhere.
func TestDeviceLogSettingKeepsNoIOSLog(t *testing.T) {
	fake := &fakeAppium{}
	device := startShop(t, fake, map[string]any{"appium_evidence_device_log": true})
	logged(fake, 0, boardExit(shopApp, trapExit))
	setStates(fake, appStateNotRunning)
	if note := stopNote(t, run(t, device, snap())); note != trapReason {
		t.Fatalf("%q", note)
	}
	if logs := device.TakeDeviceLogArtifacts(); len(logs) != 1 || logs[0].OmittedReason != protocol.DeviceEvidenceOmittedLogUnreadable || len(deviceLogLines(logs[0])) != 0 {
		t.Fatalf("logs %+v", logs)
	}
	const why = "an iPad's or iPhone's log is read only after the app stopped, to find the reason, and APEX Load does not keep it"
	if device.crash.logType != "" || device.record.CrashLogSource != "" || device.record.CrashLogUnavailable != why {
		t.Fatalf("record %+v", device.record)
	}
}

// On a device cloud a stop is reported as before.
func TestCloudIOSGetsNoLogRead(t *testing.T) {
	generic, _ := deviceprovider.Lookup(deviceprovider.Generic)
	previous := lookupProvider
	t.Cleanup(func() { lookupProvider = previous })
	lookupProvider = func(string) (deviceprovider.Provider, error) { return cloudNamed{generic}, nil }
	fake, result := stopWith(t, fakeSyslog{}, boardExit(shopApp, trapExit))
	if note := stopNote(t, result); note != "iOS does not say why" || logReads(fake) != 0 {
		t.Fatalf("%q after %d reads", note, logReads(fake))
	}
	record, _ := result.ProtocolEvidence[deviceprovider.EvidenceKey].(map[string]any)
	if want := "iOS crash logs are not read yet; the app's state shows that it stopped, not why"; record["crash_log_unavailable"] != want {
		t.Fatalf("record %v", record)
	}
	if slices.ContainsFunc(fake.commands, func(command string) bool { return strings.HasSuffix(command, "/log") }) {
		t.Fatalf("commands %v", fake.commands)
	}
}
