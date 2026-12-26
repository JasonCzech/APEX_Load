package appium

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// What the app-state checks of an iOS session (app_state.go) cannot see in the
// state of the app in front: a crash of an app that the script left for
// another one, and one of an app that was started again before anything asked.
// Both are read only on the script's own Appium server, as only the device's
// log tells such a crash from iOS ending a healthy app.

// endedAppEvery is every how many checks an app behind that does not run is
// asked about while the app expected in front is there: it can be opened again
// beside that one.
const endedAppEvery = 10

// leaveBehind keeps, as next becomes the app expected in front, what is known
// of the app before it and of the others behind that are still watched. One
// that does not run stays too: a link can open it again.
func (a *Appium) leaveBehind(next *iosApp) {
	if !a.readsStopReason() {
		return
	}
	left := a.ios
	behind := left.behind
	left.behind, left.resumed, left.cold = nil, nil, nil
	if left.name != "" {
		// Not asked about since it was left.
		left.state, left.lookedAt, left.unasked = min(left.state, appStateBackground), time.Time{}, 0
		behind = append(behind, left)
	}
	next.behind = slices.DeleteFunc(behind, func(b iosApp) bool {
		if b.name == next.name && b.state >= appStateSuspended {
			next.process, next.processFrom, next.cameBack, next.aliveFrom, next.exit = b.process, b.processFrom, b.cameBack, b.aliveFrom, b.exit
		}
		return b.name == next.name || !a.crash.watching(b.name)
	})
}

// crashesBehind returns the crashes, found now, of the apps that the script
// left for the one in front. While that one may be frozen nothing is asked: the
// freeze is the step's outcome, and a crash behind it is found later.
func (a *Appium) crashesBehind(ctx context.Context) []crashEvent {
	for i := range a.ios.behind {
		a.ios.behind[i].answered = false
	}
	if len(a.ios.behind) == 0 || a.frozen() {
		return nil
	}
	if looks := a.driver.looks.now(); looks.needsLook || looks.unanswered {
		return nil
	}
	var found []crashEvent
	silent, elsewhere := false, a.notInFront()
	for i := range a.ios.behind {
		s := &a.ios.behind[i]
		// One that does not run can only matter again once it is on the screen.
		// After a question that got no answer in time, the others wait for the
		// next step.
		s.unasked++
		if !silent && !a.stillClosing(s) && (s.state >= appStateSuspended || elsewhere || s.unasked >= endedAppEvery) {
			s.unasked = 0
			silent = !a.askBehind(ctx, s)
		}
		front := s.stopped != nil
		if !front && !s.unread {
			continue
		}
		s.stopped, s.unread = nil, false
		events := a.backgroundCrash(ctx, s)
		for i := range events {
			// It was back on the screen, without a step that opened it.
			events[i].background = !front
		}
		found = append(found, events...)
	}
	return found
}

// notInFront reports that the app expected in front answered that it is not.
func (a *Appium) notInFront() bool {
	return a.ios.answered && a.ios.state != appStateForeground
}

// stillClosing reports an app behind that was frozen as the script tried to
// close it, while that close is in doubt (ios_close.go): it may still run, and
// its end is no crash. After that it is any app that the script closed.
func (a *Appium) stillClosing(s *iosApp) bool {
	return !s.closedAt.IsZero() && a.freeze.behind.name == s.name && a.freeze.behind.closeInDoubt()
}

// followFront expects an app behind in front from here on, once it answered
// that it is there while the expected one is not: a tap in the other app came
// back to it, say, and no step opened it. An app that stopped in front and is
// still to be started again stays the expected one: the other may be in front
// only because it stopped. That is over once a start whose command failed left
// it running and the other came to the front after that start.
func (a *Appium) followFront() {
	w := a.crash
	restart := w.relaunch && w.relaunchApp == w.app
	if !a.notInFront() || restart && (w.relaunchTries == 0 || a.ios.state < appStateSuspended) {
		return
	}
	at := slices.IndexFunc(a.ios.behind, func(b iosApp) bool {
		return b.answered && b.state == appStateForeground && (!restart || b.frontSince.After(w.relaunchSent))
	})
	if at < 0 {
		return
	}
	if restart {
		w.relaunch, w.relaunchTries = false, 0
	}
	back := a.ios.behind[at]
	a.crash.bringForward(back.name, a.crash.watchedFrom(back.name))
	s := a.expectedApp()
	s.state, s.answered, s.frontAt, s.lookedAt, s.aliveFrom = back.state, true, back.frontAt, back.lookedAt, back.aliveFrom
	a.crash.seenInFront = true
	a.crash.down[back.name], a.crash.closed[back.name] = false, false
	a.noteCrashRecord()
}

// askBehind asks for the state of an app behind until the answer counts. No
// answer shows nothing; it returns false when none came in time.
func (a *Appium) askBehind(ctx context.Context, s *iosApp) bool {
	for range maxAppStateAsks {
		asked := time.Now()
		askCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
		state, err := a.appState(askCtx, s.name)
		late := askCtx.Err() != nil
		cancel()
		if err != nil {
			s.goneAt, s.answered = time.Time{}, false
			return !late
		}
		again, _ := s.note(state, asked, time.Now())
		if !again || pause(ctx, time.Until(s.due)) != nil {
			break
		}
	}
	return true
}

// noteExits keeps what a log just read says about the end of the app expected
// in front and of those behind, for when their state shows it, or when their
// process shows one that their state never did (noteProcess).
func (a *Appium) noteExits(log hostLog) {
	if !log.oneClock() {
		return
	}
	note := func(s *iosApp) {
		if s.name == "" || s.state < appStateSuspended {
			return
		}
		since := s.aliveFrom
		if s.process != 0 && s.processFrom.Before(since) {
			since = s.processFrom
		}
		if exit := log.lastExit(s.name, since); exit.reason != "" {
			s.exit = exit
		}
	}
	note(&a.ios)
	for i := range a.ios.behind {
		note(&a.ios.behind[i])
	}
}

// keptEnd is when the last end that noteExits kept was logged, of the apps
// that answered in the latest check that they run. It is zero without one, and
// for an end that the app was seen running after.
func (a *Appium) keptEnd() time.Time {
	var last time.Time
	note := func(s *iosApp) {
		if s.answered && s.state >= appStateSuspended && s.exit.at.After(s.aliveFrom) && s.exit.at.After(last) {
			last = s.exit.at
		}
	}
	note(&a.ios)
	for i := range a.ios.behind {
		note(&a.ios.behind[i])
	}
	return last
}

// takeExit returns and forgets the end of an app that noteExits kept, none if
// the app was seen running after it.
func (a *Appium) takeExit(app string, aliveFrom time.Time) appExit {
	s := &a.ios
	if s.name != app {
		at := slices.IndexFunc(s.behind, func(b iosApp) bool { return b.name == app })
		if at < 0 {
			return appExit{}
		}
		s = &s.behind[at]
	}
	exit := s.exit
	s.exit = appExit{}
	if !exit.at.After(aliveFrom) {
		return appExit{}
	}
	return exit
}

// resumedApp is an app that a step sent to the background and brought back:
// its process before that (0: not known), when it surely ran, and the launch
// step that did it (nil: mobile: backgroundApp with a time). unsure: the
// process may be one from before the app was last seen in front. processFrom is
// when process was asked for, and exit an end since then that noteExits kept.
type resumedApp struct {
	process     int
	processFrom time.Time
	exit        appExit
	unsure      bool
	aliveFrom   time.Time
	launch      *launchOutcome
}

// goesAndComesBack reports mobile: backgroundApp with a time.
func goesAndComesBack(action *protocol.Action) bool {
	control, _ := executedAppControl(action)
	return control == appOpens && mobileCommand(stringParam(action, "script")) == "mobile: backgroundApp"
}

// noteProcess asks, before a step that sends the app in front away and brings
// it back, for its process: the same app with another one ended in between. It
// is asked each time, as iPadOS can start a crashed app again before a check
// sees it gone (Single App Mode): a process other than the one known before
// means that, and the crash that iOS logged for it is counted as before the
// step. Without an answer the process known before stays, but is not sure. A
// frozen app is not asked, as the question would hold WebDriverAgent.
func (a *Appium) noteProcess(ctx context.Context, action *protocol.Action) {
	s := a.expectedApp()
	if !a.readsStopReason() || s.state != appStateForeground || a.frozen() || a.driver.looks.now().needsLook {
		return
	}
	warm := strings.EqualFold(strings.TrimSpace(action.Type), launchStep) && strings.EqualFold(strings.TrimSpace(stringParam(action, "mode")), LaunchWarm)
	if !(warm && a.launchBundle(action) == s.name || goesAndComesBack(action)) {
		return
	}
	asked, process := time.Now(), 0
	if !s.silent {
		// Else the answer would most likely not come either.
		process = a.appProcess(ctx, s.name)
	}
	if process == 0 {
		s.cameBack = true
		return
	}
	was, since := s.process, s.processFrom
	s.process, s.processFrom, s.cameBack = process, asked, false
	if was == 0 || was == process {
		return
	}
	if exit := a.stopReason(ctx, s.name, since); exit.crashed {
		a.countBeforeStep(ctx, []crashEvent{{kind: crashKindCrash, app: s.name, at: time.Now().UTC(), source: crashSourceLog, reasoned: true,
			exception: exit.reason, message: ownRunningAgain}})
		// So it needs no restart.
		a.crash.relaunch, a.crash.crashed = false, false
	}
}

// resumes is what a step that opened the app leaves to compare after it; nil
// for none.
func (s *iosApp) resumes(action *protocol.Action, commandErr error, launch *launchOutcome) *resumedApp {
	switch {
	case launch != nil && launch.startedOK && launch.bundle == s.name:
		resumed := &resumedApp{process: s.process, processFrom: s.processFrom, exit: s.exit, unsure: s.cameBack, aliveFrom: s.aliveFrom, launch: launch}
		if launch.terminated || launch.stateBefore == appStateNotRunning {
			// Known to be a new process: it is only noted, for the next launch.
			resumed.process = 0
		}
		return resumed
	case commandErr == nil && s.process != 0 && goesAndComesBack(action):
		return &resumedApp{process: s.process, processFrom: s.processFrom, exit: s.exit, unsure: s.cameBack, aliveFrom: s.aliveFrom}
	}
	return nil
}

// endedUnseen compares the process of an app that came back with the one it
// had. Another one means that the app ended while it was away, although its
// state never said so: the crash that iOS logged for it is returned, also when
// the launch that started it again failed, and a measured launch that was taken
// for a warm one was a cold one (countColdAfterAll). Where the process it had
// is not sure, only an end that iOS logged shows that. An end from before the app
// was last seen running is one that iPadOS started it again after, before the
// step: its crash counts as that, and the launch is still a warm one.
func (a *Appium) endedUnseen(ctx context.Context, s *iosApp) []crashEvent {
	was := s.resumed
	s.resumed = nil
	if was == nil || !a.readsStopReason() || !s.answered || s.state != appStateForeground || a.frozen() {
		return nil
	}
	s.processFrom = time.Now()
	s.process, s.cameBack = a.appProcess(ctx, s.name), false
	if was.process == 0 || s.process == 0 || s.process == was.process {
		return nil
	}
	since := was.aliveFrom
	if !was.processFrom.IsZero() && was.processFrom.Before(since) {
		since = was.processFrom
	}
	if s.exit.reason == "" {
		s.exit = was.exit
	}
	exit := a.stopReason(ctx, s.name, since)
	before := !exit.at.IsZero() && !exit.at.After(was.aliveFrom)
	if was.launch != nil && was.launch.measured && !before && (!was.unsure || !exit.at.IsZero()) {
		s.cold = was.launch
	}
	if !exit.crashed {
		return nil
	}
	s.startedAgain = true
	message := ownStartedAgain
	if before {
		message = ownRunningAgain
	}
	return []crashEvent{{kind: crashKindCrash, app: s.name, at: time.Now().UTC(), source: crashSourceLog, reasoned: true,
		exception: exit.reason, message: message, beforeStep: before}}
}

// countColdAfterAll counts a launch as cold that found the app in the
// background but started a new process.
func (a *Appium) countColdAfterAll(result *protocol.Result) {
	launch := a.ios.cold
	a.ios.cold = nil
	if launch == nil || result.DeviceLaunch != LaunchWarm {
		return
	}
	result.DeviceLaunch, launch.launchMetric = LaunchCold, protocol.DeviceMetricLaunchColdMs
	if evidence, ok := result.ProtocolEvidence[DeviceLaunchEvidence].(map[string]any); ok {
		evidence["counted_as"], evidence["counted_from"] = LaunchCold, "process"
	}
	if launch.requested != LaunchCold && !slices.Contains(result.WarningCodes, WarningLaunchModeMismatch) {
		result.WarningCodes = append(result.WarningCodes, WarningLaunchModeMismatch)
	}
}
