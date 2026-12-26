package appium

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The app-state checks of an iOS session. Its device log is read only once
// the app stopped, for the reason (ios_stop_reason.go), so the app's state
// (mobile: queryAppState) is what shows that the app stopped, and the same
// command shows that WebDriverAgent did, which a lookup hides: the driver
// answers any failed lookup as "no such element".
//
// The state is asked after every step, before a stable step settles, and
// about every 2 s while a step waits. A check during a wait runs inside the
// pause between two looks, so it holds the next look back only when it
// takes longer than the pause, and one that gets no answer leaves the wait
// the time to look again; the others run after the step's time is taken. A
// frozen app still answers "in front": only the freeze check finds it, which
// the script has to ask for (ios_freeze.go).
const (
	// appStateEvery is the time between two checks while a step waits; a
	// slow answer makes it longer, so checks take a tenth of a wait at most.
	appStateEvery = 2 * time.Second
	// appStateLag is how long after a command the first check of a settle
	// comes: a crashed app still answered "in front" at 22 ms and no longer
	// at 0.7 s in the lab, and a check before that only delays the looks for
	// a quick screen.
	appStateLag = time.Second
	// wdaRecheck is how far apart two failed answers must be to show that
	// WebDriverAgent stopped.
	wdaRecheck = time.Second
	// closingApp is how long an app the script closed may still answer that
	// it runs, and a frozen one it left that it is in front.
	closingApp = 2 * time.Second
	// maxAppStateAsks bounds one check that needs a second answer.
	maxAppStateAsks = 4
	// pauseBeforeCheck is how long after the last answer about the app a step
	// takes it that the script paused, and looks for a stop before it runs.
	pauseBeforeCheck = 2 * time.Second
	// iosHomeScreen is the app of the Home screen, asked about when the
	// session's own app is not known.
	iosHomeScreen = "com.apple.springboard"

	// What protocol.DeviceStepAppStateKey says on a step.
	AppLeftFront         = "the app left the front"
	AppEndedInBackground = "the app ended in the background"
	AppNotRunning        = "the app was not running"
)

var (
	// errAppStopped ends the wait of a step whose app stopped.
	errAppStopped = errors.New("the app stopped")
	// errWDAStopped is a session whose WebDriverAgent is gone: no command on
	// it can succeed, and only a new session recovers.
	errWDAStopped = errors.New("WebDriverAgent stopped answering")
)

// iosApp is what the checks know of the app expected in front
// (crashWatch.app). It starts again with each session and each app.
type iosApp struct {
	name string
	// state is the last state that counts: appStateUnknown until one was
	// answered, not running once the script closed the app.
	state int
	// answered: the latest check was answered with a state. silent: it got no
	// answer in time.
	answered, silent bool
	// frontAt is when the app was last seen in front, closedAt when the
	// script closed it (zero once it runs again).
	frontAt, closedAt time.Time
	// frontSince is when an app that was not in front was first asked and
	// answered that it is.
	frontSince time.Time
	// aliveFrom is the latest time the app surely had not stopped yet: when
	// the last command that opened it was sent or, if later, just before it
	// was last seen in front. An exit logged before that is an older one.
	aliveFrom time.Time
	// ended: it was seen to have left the front, or sent away, before it
	// stopped. unread: and why is not
	// read from the log yet (appStopped): only a crash counts there.
	ended, unread bool
	// lookedAt is when it was last asked about and answered. unsure is when
	// the command of a step that did not settle was sent, until the app is
	// seen in front long enough after it: it may have left the front since.
	lookedAt, unsure time.Time
	// goneAt is a first "not running" that a second answer has to confirm;
	// silentAt the first of the failed answers in a row that say
	// WebDriverAgent could not be reached.
	goneAt, silentAt time.Time
	// due is when a waiting step asks next.
	due time.Time
	// stopped is a stop found and not yet counted.
	stopped *crashEvent
	// pid is the app's process as the freeze check went on (0: not known), and
	// frozenAt when a freeze of it was counted (ios_freeze.go). givenUpAt is
	// when a close of it was given up (ios_close.go). They end with the app's
	// process, and the pid never leaves the memory.
	pid                 int
	frozenAt, givenUpAt time.Time
	// leftAt is when the script put something else in front of it while it was
	// frozen: an answered look is none at it until it is seen in front again
	// (zero then).
	leftAt time.Time
	// behind are the watched apps that the script left for another one
	// (app_state_behind.go), and unasked counts the checks since one was asked
	// about. exit is an end of this app that a read of the log for another one
	// showed (noteExits).
	behind  []iosApp
	exit    appExit
	unasked int
	// process is the app's process as a launch step knows it (0: not known), in
	// memory only. resumed is an app that came back from the background and was
	// not compared with it yet, cold a launch of it that started a new process
	// after all, and startedAgain that its counted crash needs no restart
	// (app_state_behind.go). processFrom is when process was asked for.
	// cameBack: process is not sure, as the app was away and came back to the
	// front since then, or the iPad did not name it when asked again.
	process      int
	processFrom  time.Time
	cameBack     bool
	resumed      *resumedApp
	cold         *launchOutcome
	startedAgain bool
}

// opened notes that a command sent at sent opened the app.
func (s *iosApp) opened(sent time.Time) {
	now := time.Now()
	*s = iosApp{name: s.name, state: appStateForeground, frontAt: now, lookedAt: now, aliveFrom: sent, behind: s.behind}
}

// closed notes that the script closed the app or tried to. A frozen one may
// still run, so what is known of its process stays.
func (s *iosApp) closed() {
	*s = iosApp{name: s.name, state: appStateNotRunning, frontAt: s.frontAt, closedAt: time.Now(), pid: s.pid, frozenAt: s.frozenAt, givenUpAt: s.givenUpAt, leftAt: s.leftAt, behind: s.behind}
}

// checksAppState reports a session whose app's state is asked.
func (a *Appium) checksAppState() bool {
	return a.crash != nil && !a.crash.stateRefused && a.onIOS() && !a.lost.Load() && a.session != "" && a.driver != nil
}

// expectedApp is what the checks know of the app expected in front now.
func (a *Appium) expectedApp() *iosApp {
	if a.ios.name != a.crash.app {
		next := iosApp{name: a.crash.app, state: appStateUnknown}
		if left := a.freeze.behind; left.name == next.name {
			// It is as frozen as it was left: the looks since were at others.
			next.pid, next.frozenAt, next.leftAt = left.pid, left.frozenAt, left.frozenAt
			a.freeze.behind = iosApp{}
		}
		if a.frozen() {
			a.freeze.behind = a.ios
			a.freeze.behind.behind = nil
		}
		a.leaveBehind(&next)
		a.ios = next
	}
	return &a.ios
}

// startAppState asks for the app's state as a session opens: only an app
// that was seen running can stop (one that is not installed answers "not
// running" too).
func (a *Appium) startAppState(ctx context.Context) {
	a.ios = iosApp{name: a.crash.app, state: appStateUnknown}
	w := a.crash
	w.stateRefused, w.stateAnswered, w.seenInFront, w.seenBehind, w.notRunning = false, false, false, false, false
	if a.checksAppState() && a.crash.app != "" {
		// openSession decides whether the session's record is a new one.
		pending := a.recordPending
		_, _ = a.askAppState(ctx, hubProbeTimeout)
		a.recordPending = pending
		if s := &a.ios; a.readsStopReason() && s.answered && s.state == appStateForeground && !a.driver.looks.now().needsLook {
			// For the first step that compares it (noteProcess).
			s.processFrom = time.Now()
			s.process = a.appProcess(ctx, s.name)
		}
	}
}

// askAppState asks once, for at most limit, for the state of the app
// expected in front. again means that the answer counts only with a second
// one, at expectedApp().due. The error is errAppStopped, or one that ends
// the session; no answer in time shows nothing and is no error.
func (a *Appium) askAppState(ctx context.Context, limit time.Duration) (again bool, err error) {
	s, app := a.expectedApp(), a.crash.app
	if app == "" {
		app = iosHomeScreen
	}
	asked := time.Now()
	askCtx, cancel := context.WithTimeout(ctx, limit)
	state, err := a.appState(askCtx, app)
	s.silent = err != nil && askCtx.Err() != nil
	cancel()
	now := time.Now()
	s.due = now.Add(a.betweenAppChecks(now.Sub(asked)))
	s.answered = false
	if w := a.crash; s.name != "" && !w.seenInFront {
		// The session claims its crash count from here on, or says why not.
		// A check without an answer leaves the reason as it was.
		if err == nil {
			w.seenInFront = state == appStateForeground
			w.seenBehind = w.seenBehind || state == appStateSuspended || state == appStateBackground
			w.notRunning = w.notRunning || state == appStateNotRunning
		}
		defer a.noteCrashRecord()
	}
	switch {
	case wdaUnreachable(err):
		s.goneAt = time.Time{}
		if s.silentAt.IsZero() {
			s.silentAt = now
		} else if now.Sub(s.silentAt) >= wdaRecheck {
			return false, fmt.Errorf("%w: %w", errWDAStopped, err)
		}
		s.due = s.silentAt.Add(wdaRecheck)
		return true, nil
	case err != nil && isSessionGone(err):
		return false, err
	case unknownCommand(err) && !a.crash.stateAnswered:
		// Nothing can show a stop in this session. A server that answered
		// before knows the command: a hub's odd 404 shows nothing.
		a.crash.stateRefused = true
		a.noteCrashRecord()
		return false, nil
	case err != nil:
		s.goneAt = time.Time{}
		return false, nil
	}
	s.silentAt = time.Time{}
	if s.name == "" {
		return false, nil
	}
	if state == appStateForeground && !s.leftAt.IsZero() && now.Sub(s.leftAt) >= closingApp {
		// It is back, and the looks from here on are at it. Right after it
		// left, the answer may be late.
		s.leftAt, s.frozenAt = time.Time{}, now
	}
	if state >= appStateSuspended && !s.closedAt.IsZero() && a.frozen() {
		// Still the process that the script tried to close: its end, whenever
		// that comes, is no crash.
		s.answered = true
		return false, nil
	}
	again, err = s.note(state, asked, now)
	if w := a.crash; state == appStateForeground && w.relaunch && w.relaunchTries > 0 && w.relaunchApp == s.name {
		// A start whose command failed opened it after all. One that only runs
		// in the background is still to be started, unless the script went on to
		// another app (followFront, followAppControl).
		w.relaunch, w.relaunchTries = false, 0
	}
	if s.stopped != nil {
		// It ran, though too briefly to be seen.
		a.crash.seenInFront = true
	}
	return again, err
}

// note judges one state, asked for at asked and answered at now.
func (s *iosApp) note(state int, asked, now time.Time) (again bool, err error) {
	s.answered = state >= appStateNotRunning
	if s.answered {
		s.lookedAt = now
	}
	running := state >= appStateSuspended
	if state != appStateNotRunning {
		s.goneAt = time.Time{}
	}
	switch {
	case state < appStateNotRunning:
		// 0 is "unknown" on iOS.
		return false, nil
	case running && !s.closedAt.IsZero() && now.Sub(s.closedAt) < closingApp:
		return false, nil
	case running:
		if s.state == appStateNotRunning {
			// Something else started it again: a new process.
			s.pid, s.frozenAt, s.leftAt = 0, time.Time{}, time.Time{}
		}
		if s.process != 0 && state == appStateForeground && s.state != appStateForeground {
			s.cameBack = true
		}
		if state == appStateForeground && s.state != appStateForeground {
			s.frontSince = asked
		}
		s.state, s.closedAt, s.ended, s.unread = state, time.Time{}, false, false
		if alive := asked.Add(-frontAnswerLag); alive.After(s.aliveFrom) {
			s.aliveFrom = alive
		}
		if state == appStateForeground {
			s.frontAt = now
			if asked.Sub(s.unsure) >= appStateLag {
				s.unsure = time.Time{}
			}
		}
		return false, nil
	case s.state < appStateSuspended:
		// It was not seen running, or is known to have stopped.
		s.state = appStateNotRunning
		return false, nil
	case s.goneAt.IsZero():
		s.goneAt = now
	}
	if now.Sub(s.goneAt) < appStateRecheck {
		s.due = s.goneAt.Add(appStateRecheck)
		return true, nil
	}
	s.goneAt = time.Time{}
	front := s.state == appStateForeground
	s.process, s.cameBack, s.startedAgain = 0, false, false
	s.state, s.pid, s.frozenAt, s.leftAt = appStateNotRunning, 0, time.Time{}, time.Time{}
	if !front {
		// iPadOS ends apps in the background as it needs their memory, so
		// only a crash that it logged counts (appStopped).
		s.ended, s.unread = true, true
		return false, nil
	}
	s.stopped = &crashEvent{kind: crashKindCrash, app: s.name, at: now.UTC(), source: crashSourceAppState, lastFront: s.frontAt,
		note: stopNotAsked, unsure: !s.unsure.IsZero()}
	return false, errAppStopped
}

// confirmAppState asks for the app's state until the answer counts.
func (a *Appium) confirmAppState(ctx context.Context) error {
	if !a.checksAppState() {
		return nil
	}
	for range maxAppStateAsks {
		again, err := a.askAppState(ctx, hubProbeTimeout)
		if err != nil || !again || pause(ctx, time.Until(a.ios.due)) != nil {
			return err
		}
	}
	return nil
}

// checkAppIfDue asks for the app's state during a wait when it is time to.
// Where ctx ends with the wait, an answer that does not come leaves half of
// what is left of it: the check after the step asks again.
func (a *Appium) checkAppIfDue(ctx context.Context) error {
	if !a.checksAppState() || time.Now().Before(a.expectedApp().due) {
		return nil
	}
	limit := hubProbeTimeout
	if end, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(end)/2)
	}
	if limit < elementPollInterval {
		return nil
	}
	_, err := a.askAppState(ctx, limit)
	return err
}

// deferAppCheck leaves the moments after a step's command to the looks for
// its screen.
func (a *Appium) deferAppCheck(sent time.Time) {
	if !a.checksAppState() {
		return
	}
	if s, first := a.expectedApp(), sent.Add(min(appStateLag, a.betweenAppChecks(0))); s.due.Before(first) {
		s.due = first
	}
}

// pauseWatching pauses between two looks of a wait, with a check of the
// app's state in the pause when one is due.
func (a *Appium) pauseWatching(ctx context.Context, d time.Duration) error {
	until := time.Now().Add(d)
	if err := a.checkAppIfDue(ctx); err != nil {
		return err
	}
	return pause(ctx, time.Until(until))
}

// pauseAfterMiss is pauseWatching after a look that missed. With the freeze
// check on, the screen is read once after each check of the state, as a
// lookup answers for a frozen app that the element is missing.
func (a *Appium) pauseAfterMiss(ctx context.Context, d time.Duration) error {
	if a.driver == nil || !a.driver.looks.now().on || !a.checksAppState() || time.Now().Before(a.expectedApp().due) {
		return a.pauseWatching(ctx, d)
	}
	started := time.Now()
	if err := a.checkAppIfDue(ctx); err != nil {
		return err
	}
	if err := a.lookDuringWait(ctx); err != nil {
		return err
	}
	return pause(ctx, time.Until(started.Add(d)))
}

// appStopped returns the stop of the app that a wait found, or that a check
// finds now, and the crashes of the apps behind it. An app that was last seen
// in front stopped there, whatever ended it and whatever is in front by now:
// only an earlier answer that it had left the front, or a step that sent it
// away, makes its end one in the background, which counts only if iOS logged a
// crash. The error ends the session.
func (a *Appium) appStopped(ctx context.Context) ([]crashEvent, error) {
	if !a.checksAppState() {
		return nil, nil
	}
	s := a.expectedApp()
	if s.stopped == nil {
		if err := a.confirmAppState(ctx); err != nil && !errors.Is(err, errAppStopped) {
			return nil, err
		}
	}
	var found []crashEvent
	switch {
	case s.stopped != nil:
		found = []crashEvent{*s.stopped}
		s.stopped = nil
		if len(s.behind) > 0 {
			// Before a read of the log for one behind, which would take its entry.
			a.addStopReason(ctx, &found[0])
		}
	case s.unread:
		s.unread = false
		found = a.backgroundCrash(ctx, s)
	default:
		found = a.endedUnseen(ctx, s)
	}
	if s.silent {
		// The others would most likely wait in vain too, on every step.
		return found, nil
	}
	behind := a.crashesBehind(ctx)
	if len(found) == 0 {
		// Else what was found is judged by the app that was expected there.
		a.followFront()
	}
	return append(found, behind...), nil
}

// backgroundCrash is the crash of an app that is not running and was not in
// front, none unless the device's log says that it crashed: iOS ends a
// healthy app there too.
func (a *Appium) backgroundCrash(ctx context.Context, s *iosApp) []crashEvent {
	if !a.readsStopReason() {
		return nil
	}
	exit := a.stopReason(ctx, s.name, s.aliveFrom)
	if !exit.crashed {
		return nil
	}
	a.crash.seenInFront = true
	return []crashEvent{{kind: crashKindCrash, app: s.name, at: time.Now().UTC(), source: crashSourceAppState,
		lastFront: s.frontAt, note: exit.reason, background: true, reasoned: true}}
}

// countCrashOnLeaving counts the crash of an app that stopped as a warm
// launch sent it to the background. The launch step names it: the start that
// follows would otherwise pass as a cold launch.
func (a *Appium) countCrashOnLeaving(ctx context.Context, bundle string) {
	if !a.checksAppState() {
		return
	}
	s := a.expectedApp()
	if s.name != bundle {
		return
	}
	found := a.backgroundCrash(ctx, s)
	if len(found) == 0 {
		return
	}
	s.state, s.ended = appStateNotRunning, true
	a.crash.count(found)
	a.crash.pending = append(a.crash.pending, found...)
}

// checkBeforeAppControl looks, before a step that opens, closes or hides an
// app, or that follows a pause, whether the app expected in front stopped
// since the last check: the step's command would overwrite what is known of
// it, a launch would start it again as if nothing had happened, and another
// step would be blamed for it. A stop found is counted as before the step. An
// app the script closed is none. While a close of a frozen app is in doubt,
// its end is the script's (ios_close.go). An end that a read of the log showed
// meanwhile, for an app that had already answered, is looked for again, as the
// command would wipe it too. It returns what the look took, which is left out
// of the step's time.
func (a *Appium) checkBeforeAppControl(ctx context.Context, action *protocol.Action) time.Duration {
	if action == nil || !a.checksAppState() {
		return 0
	}
	s := a.expectedApp()
	if s.startedAgain {
		// The app that crashed runs again already.
		s.startedAgain, a.crash.relaunch, a.crash.crashed = false, false, false
	}
	if !(opensApp(action) || hidesApp(action) || a.closesApp(action, nil) != "") && time.Since(s.lookedAt) < pauseBeforeCheck {
		return 0
	}
	started := time.Now()
	if !a.lookBeforeStep(ctx) {
		return 0
	}
	for again := range maxAppStateAsks - 1 {
		kept := a.keptEnd()
		if kept.IsZero() {
			break
		}
		// An app that ended can still answer that it runs, for a moment. An
		// answer from after that shows that it does.
		if again > 0 && pause(ctx, min(time.Until(kept.Add(frontAnswerLag)), frontAnswerLag+hostClockStep)) != nil {
			break
		}
		if !a.lookBeforeStep(ctx) {
			break
		}
	}
	a.noteProcess(ctx, action)
	return time.Since(started)
}

// lookBeforeStep looks once for a stop of the app expected in front and of
// those behind it, and counts it as before the step. It returns false when
// there is none to ask about.
func (a *Appium) lookBeforeStep(ctx context.Context) bool {
	s := a.expectedApp()
	// Only the stop of an app last seen running can count, one in the
	// background only where the log can show a crash.
	running := s.state == appStateForeground || s.state >= appStateSuspended && a.readsStopReason()
	front := s.name != "" && (running || s.stopped != nil || s.unread)
	if s.closeInDoubt() || !front && len(s.behind) == 0 {
		return false
	}
	var stopped []crashEvent
	if !front {
		stopped = a.crashesBehind(ctx)
		a.followFront()
	} else {
		// An error ends the session, which the step finds.
		stopped, _ = a.appStopped(ctx)
	}
	if len(stopped) > 0 {
		a.countBeforeStep(ctx, stopped)
	}
	return true
}

// noteAppState says on the step that the app is not in front.
func (a *Appium) noteAppState(result *protocol.Result) {
	if !a.checksAppState() {
		return
	}
	a.countColdAfterAll(result)
	if !a.ios.answered {
		return
	}
	switch s := &a.ios; {
	case s.state == appStateSuspended || s.state == appStateBackground:
		mergeStepEvidence(result, protocol.DeviceStepAppStateKey, AppLeftFront)
	case s.ended:
		mergeStepEvidence(result, protocol.DeviceStepAppStateKey, AppEndedInBackground)
	case s.state == appStateNotRunning && s.closedAt.IsZero():
		mergeStepEvidence(result, protocol.DeviceStepAppStateKey, AppNotRunning)
	}
}

// followAppControl notes, before the step settles, that its command opened,
// closed or hid the app: an app the script closed has not stopped by itself.
// sent is when the command was sent.
func (a *Appium) followAppControl(action *protocol.Action, commandErr error, launch *launchOutcome, sent time.Time) {
	if action == nil || !a.checksAppState() {
		return
	}
	brought := a.noteScriptAppControl(action, commandErr, launch)
	s := a.expectedApp()
	resumed := s.resumes(action, commandErr, launch)
	s.cold = nil
	if closed := a.closesApp(action, launch); closed != "" {
		for i := range s.behind {
			if s.behind[i].name == closed {
				s.behind[i].closed()
			}
		}
	}
	// A warm launch that failed after it sent the app away closed nothing.
	left := launch != nil && launch.backgrounded && !launch.startedOK && launch.bundle == s.name
	switch {
	case s.name == "":
	case brought == s.name:
		pid, frozen := s.pid, a.frozen()
		s.opened(sent)
		if frozen {
			// Opening an app does not wake it. Only a look from here on that
			// it answers shows that it is well.
			s.pid, s.frozenAt = pid, time.Now()
		}
		a.forgetRefusedLooks()
	case brought != "" || hidesApp(action) || left:
		if a.frozen() {
			s.leftAt = time.Now()
		}
		if s.state == appStateForeground {
			s.state = appStateBackground
		}
	case a.closesApp(action, launch) == s.name:
		// Also when the command failed: its answer may be lost. An app it
		// left running is seen running again.
		s.closed()
		a.forgetRefusedLooks()
	}
	if w := a.crash; hidesApp(action) && commandErr == nil && w.relaunch && w.relaunchTries > 0 && w.relaunchApp == s.name {
		// The script wants it in the background: a restart that failed before
		// this step is not tried again.
		w.relaunch, w.relaunchTries = false, 0
	}
	if brought == "" && s.state == appStateForeground && !sent.IsZero() && a.settleMode(action) == SettleNone {
		s.unsure = sent
	}
	if goesAndComesBack(action) {
		// Until the comparison after it, which may get no answer.
		s.cameBack = true
	}
	s.resumed = resumed
}

// closesApp is the app a step closed or tried to; "" for none.
func (a *Appium) closesApp(action *protocol.Action, launch *launchOutcome) string {
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case "appium_terminate_app":
		return strings.TrimSpace(stringParam(action, "bundle_id"))
	case launchStep:
		if launch != nil && !launch.startedOK && launch.closeSent {
			return launch.bundle
		}
	case "appium_execute":
		if control, bundle := executedAppControl(action); control == appCloses {
			if bundle == "" {
				return a.crash.app
			}
			return bundle
		}
	}
	return ""
}

// hidesApp reports a step that sent the app to the background.
func hidesApp(action *protocol.Action) bool {
	control, _ := executedAppControl(action)
	return control == appHides
}

// What a mobile: command does to an app.
type appControl int

const (
	appUntouched appControl = iota
	appOpens
	appCloses
	appHides
)

// executedAppControl is what an appium_execute step's command does to an
// app, and the app it names. Installing over an app and changing its
// permissions end it too.
func executedAppControl(action *protocol.Action) (appControl, string) {
	if !strings.EqualFold(strings.TrimSpace(action.Type), "appium_execute") {
		return appUntouched, ""
	}
	args, _ := action.Params["args"].(map[string]any)
	bundle, _ := args["bundleId"].(string)
	bundle = strings.TrimSpace(bundle)
	switch mobileCommand(stringParam(action, "script")) {
	case "mobile: launchApp", "mobile: activateApp", "mobile: deepLink":
		return appOpens, bundle
	case "mobile: terminateApp", "mobile: killApp", "mobile: removeApp", "mobile: clearApp", "mobile: installApp", "mobile: setPermission", "mobile: resetPermission":
		return appCloses, bundle
	case "mobile: backgroundApp":
		if comesBack(args["seconds"]) {
			return appOpens, ""
		}
		return appHides, bundle
	case "mobile: pressButton":
		if name, _ := args["name"].(string); strings.EqualFold(strings.TrimSpace(name), "home") {
			return appHides, ""
		}
	case "mobile: simctl":
		return simctlAppControl(args)
	}
	return appUntouched, ""
}

// comesBack reports the seconds of a mobile: backgroundApp after which the
// driver brings the app back by itself: a number that is not negative, also
// as {timeout: milliseconds}. For anything else, a number written as text
// included, the app stays in the background.
func comesBack(seconds any) bool {
	if options, ok := seconds.(map[string]any); ok {
		if text, isText := options["timeout"].(string); isText {
			number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
			return err == nil && number >= 0
		}
		seconds = options["timeout"]
	}
	switch number := seconds.(type) {
	case float64:
		return number >= 0
	case int:
		return number >= 0
	case int64:
		return number >= 0
	case json.Number:
		value, err := number.Float64()
		return err == nil && value >= 0
	}
	return false
}

// mobileCommand is a script's command as the driver reads it: it takes any
// or no space after "mobile:".
func mobileCommand(script string) string {
	script = strings.TrimSpace(script)
	if name, ok := strings.CutPrefix(script, "mobile:"); ok {
		return "mobile: " + strings.TrimSpace(name)
	}
	return script
}

// simctlAppControl is what mobile: simctl (simulators only) does to an app,
// and the app its arguments name.
func simctlAppControl(args map[string]any) (appControl, string) {
	command, _ := args["command"].(string)
	list, _ := args["args"].([]any)
	var names []string
	for _, arg := range list {
		if text, _ := arg.(string); text != "" && !strings.HasPrefix(text, "-") {
			names = append(names, text)
		}
	}
	named := func(i int) string {
		if i < len(names) {
			return names[i]
		}
		return ""
	}
	switch command {
	case "launch":
		return appOpens, named(0)
	case "openurl":
		return appOpens, ""
	case "terminate", "uninstall":
		return appCloses, named(0)
	case "install":
		return appCloses, ""
	case "privacy":
		// <action> <service> [bundle id]
		return appCloses, named(2)
	}
	return appUntouched, ""
}

// missingOnIOS reports, before an iOS launch, that the app is not
// installed. Its state does not say so: it answers "not running". It is
// asked only for an app not seen running yet; a server that does not answer
// leaves the launch to show it.
func (a *Appium) missingOnIOS(ctx context.Context, bundle string, state int) bool {
	if !a.onIOS() || state > appStateNotRunning || a.ios.name == bundle && !a.ios.frontAt.IsZero() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	installed := true
	err := a.driver.execute(ctx, a.session, "mobile: isAppInstalled", appArgs(bundle), &installed)
	return err == nil && !installed
}

// wdaUnreachable reports Appium saying that it could not reach
// WebDriverAgent.
func wdaUnreachable(err error) bool {
	var failure *webdriverError
	return errors.As(err, &failure) && failure.code == "unknown error" &&
		strings.Contains(failure.message, "Could not proxy command to the remote server")
}

// appNotRunning reports WebDriverAgent refusing a command because the app it
// started is not running. Asking again gets the same answer.
func (e *webdriverError) appNotRunning() bool {
	return strings.Contains(e.message, "is not running, possibly crashed")
}
