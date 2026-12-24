package appium

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The freeze check of an XCUITest session on the script's own Appium server,
// which the script asks for with appium:settings[accessibilityDeadline]. With
// that limit WebDriverAgent refuses to look at an app that does not become
// idle in time. Without it the look blocks until the app is back, and nothing
// else can ask meanwhile, so the limit has to be on before a freeze.
//
// What a refusal is worth: a lookup hides it ("no such element"), only a read
// of the screen or a command on an element tells it. For as long as the limit
// after it, WebDriverAgent refuses every look at once, also when the app is
// back; and it refuses at once when the check itself fails. So a refusal
// counts as a freeze only when about the whole limit passed for it, and one
// of no such weight still puts the step's time in doubt.
//
// APEX writes the limit itself: off while an app opens, on only after the app
// answered a look.
const (
	freezeSetting = "accessibilityDeadline"
	// maxProvenFreezeLimit is the longest limit with which a zero is claimed:
	// no freeze of about 5 s was seen.
	maxProvenFreezeLimit = 5 * time.Second
	// freezeLookTimeout bounds one read of the screen that tests the app. The
	// first refusal in the lab came after 7 s: the wait for a still screen and
	// the limit.
	freezeLookTimeout = 20 * time.Second
	// thawWait is how long a step waits until the app answers a look again,
	// thawPoll the pause between two tries.
	thawWait = 20 * time.Second
	thawPoll = 500 * time.Millisecond
	// frozenCloseTimeout is added to the time of a step that closes a frozen
	// app: that took 76 to 79 s on a simulator.
	frozenCloseTimeout = 150 * time.Second

	// notIdleSign is in WebDriverAgent's refusal, which also holds the app's
	// process id; notIdleText is what an error says instead.
	notIdleSign = "did not confirm its main run loop is responsive"
	notIdleText = "the app did not become idle for a look at its screen"
)

var notIdlePID = regexp.MustCompile(`process identifier (\d{1,10}) ` + notIdleSign)

// refusedLook is WebDriverAgent refusing to look at an app.
type refusedLook struct {
	// pid is the process it names, 0 for none. It is compared in memory only.
	pid int
	// waited: about the whole limit passed for it, so the app was frozen or
	// busy without a pause for that long.
	waited bool
}

func refusalOf(err error) *refusedLook {
	var failure *webdriverError
	if errors.As(err, &failure) {
		return failure.refused
	}
	return nil
}

// lookRefused reports a refused look; appFrozen one that shows a freeze.
// Asking again after that gets the same answer.
func lookRefused(err error) bool { return refusalOf(err) != nil }

func appFrozen(err error) bool {
	refused := refusalOf(err)
	return refused != nil && refused.waited
}

// lookLog keeps what the server's answers say of the app's screen.
type lookLog struct {
	mu sync.Mutex
	// watched: refusals are recognized. limit is what the script asked for, 0
	// for no check.
	watched bool
	limit   time.Duration
	state   lookState
}

type lookState struct {
	// on: the limit is on, or a write that failed left that in doubt.
	on bool
	// mayWait: a step's own command is due that may be held until the app is
	// idle.
	mayWait bool
	// slowSent and slowEnded are of the last failed command that took about
	// the whole limit or was cut off; a refusal right after it is part of the
	// same wait.
	slowSent, slowEnded time.Time
	// goodAt is when the last answered look came back. needsLook: the app
	// refused one since; unanswered: one got no answer since.
	goodAt                time.Time
	needsLook, unanswered bool
	// refusals counts the refused looks of the session.
	refusals int
	// proved: a look was answered with the limit on. blocked: such a command
	// took about the whole limit, so a freeze may have ended behind it.
	proved, blocked bool
}

func (l *lookLog) now() lookState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *lookLog) change(change func(*lookState)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change(&l.state)
}

func (l *lookLog) commandsMayWait(may bool) {
	l.change(func(s *lookState) { s.mayWait = may })
}

// refusal recognizes a refused look by the server's whole message.
func (l *lookLog) refusal(message string) *refusedLook {
	if !l.watched || !strings.Contains(message, notIdleSign) {
		return nil
	}
	refused := &refusedLook{}
	if match := notIdlePID.FindStringSubmatch(message); match != nil {
		refused.pid, _ = strconv.Atoi(match[1])
	}
	return refused
}

// isLook reports a command that is answered only by looking at the screen.
func isLook(path string, body any) bool {
	if command, ok := body.(map[string]any); ok && command["script"] == "mobile: source" {
		return true
	}
	return strings.HasSuffix(path, "/element") || strings.HasSuffix(path, "/source") || strings.HasSuffix(path, "/text")
}

// note follows a command sent at sent; answered is false when no WebDriver
// answer came back.
func (l *lookLog) note(path string, body any, sent time.Time, answered bool, err error) {
	if !l.watched {
		return
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	s, long := &l.state, l.limit*9/10
	tookLong := func(since time.Time) bool { return l.limit > 0 && now.Sub(since) >= long }
	look := isLook(path, body)
	if refused := refusalOf(err); refused != nil {
		refused.waited = tookLong(sent) || !s.slowSent.IsZero() && sent.Sub(s.slowEnded) < l.limit && tookLong(s.slowSent)
		s.refusals++
		s.needsLook, s.unanswered = true, false
	} else if look && err == nil {
		s.goodAt, s.slowSent = now, time.Time{}
		s.needsLook, s.unanswered = false, false
		s.proved = s.proved || s.on
	} else if look && !answered {
		s.unanswered = true
	}
	switch {
	case err != nil && (tookLong(sent) || errors.Is(err, context.DeadlineExceeded)):
		s.slowSent, s.slowEnded = sent, now
	case err == nil && !look && s.on && s.mayWait && tookLong(sent):
		s.blocked = true
	}
}

// freezeCheck is what the adapter knows of its session's check.
type freezeCheck struct {
	// usable: the session's server has the setting, and no write of it failed.
	usable bool
	// unproven: a look or a session of this virtual user left it open whether
	// the app froze, so its zero is not claimed any more.
	unproven bool
	// triedAt is when the check could not be switched on, gaveUpAt when a step
	// stopped waiting for an answered look: neither is tried again before a
	// look was answered.
	triedAt, gaveUpAt time.Time
	// wait, when set, replaces thawWait (tests).
	wait time.Duration
}

// takeFreezeLimit takes the script's limit out of the session's request and
// keeps it: the session opens the app, and the server's settings show whether
// it knows the limit only when it was not asked for it.
func (a *Appium) takeFreezeLimit() {
	a.freeze = freezeCheck{}
	a.driver.looks.watched = a.ownIOS && a.xcuitest()
	if !a.driver.looks.watched {
		return
	}
	var written any
	a.capabilities, written = deviceprovider.TakeAppiumSetting(a.capabilities, freezeSetting)
	seconds, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(written)), 64)
	if err == nil && seconds > 0 && !math.IsInf(seconds, 0) && seconds <= maxElementTimeout.Seconds() {
		a.driver.looks.limit = time.Duration(seconds * float64(time.Second))
	}
}

// wantsFreezeCheck reports a script that asked for the check.
func (a *Appium) wantsFreezeCheck() bool { return a.driver != nil && a.driver.looks.limit > 0 }

// noteFreezeSetting starts the check of a new session, whose limit is off
// (WebDriverAgent resets it): the settings the server answered hold it only
// where it is known.
func (a *Appium) noteFreezeSetting(settings map[string]any) {
	_, known := settings[freezeSetting].(float64)
	a.freeze.usable = known && a.wantsFreezeCheck()
}

// resetFreezeCheck ends the check of the session before a new one.
func (a *Appium) resetFreezeCheck() {
	a.endFreezeCheck()
	a.freeze = freezeCheck{unproven: a.freeze.unproven, wait: a.freeze.wait}
	a.driver.looks.change(func(s *lookState) { *s = lookState{} })
}

// endFreezeCheck ends a session's check: one in which no look was answered
// with the limit on proves no zero.
func (a *Appium) endFreezeCheck() {
	if a.freeze.usable && !a.driver.looks.now().proved {
		a.freeze.unproven = true
	}
}

// seesFreezes reports whether zero not-responding events mean that no freeze
// of about 5 s was seen while a step looked. A screenshot probe looks at no
// element, so a frozen screen is a still one to it.
func (a *Appium) seesFreezes() bool {
	return a.freeze.usable && !a.freeze.unproven && a.driver.looks.limit <= maxProvenFreezeLimit && a.timing.probe != ProbeScreenshot && !a.driver.looks.now().blocked
}

// looksInDoubt reports that the app refused a look since before, or with the
// limit on had not answered one again by then: looks that missed an element
// may have been refused too.
func (a *Appium) looksInDoubt(before lookState) bool {
	return a.wantsFreezeCheck() && (before.on && before.needsLook || a.driver.looks.now().refusals != before.refusals)
}

// watchFreezes readies the check before a step's clock starts and returns how
// long that took: off for a step that opens an app, on for one that leaves
// the app alone. It goes on only after the app answered a look, so its start
// is over, and once the app's process is known.
func (a *Appium) watchFreezes(ctx context.Context, action *protocol.Action) time.Duration {
	if action == nil || !a.wantsFreezeCheck() || !a.checksAppState() {
		return 0
	}
	started := time.Now()
	if opensApp(action) {
		a.freezeCheckOff(ctx)
		return time.Since(started)
	}
	s, looks := a.expectedApp(), a.driver.looks.now()
	if !a.freeze.usable || a.closesApp(action, nil) != "" || s.name == "" || looks.on && s.pid != 0 ||
		s.state != appStateForeground && s.state != appStateUnknown || !a.freeze.triedAt.IsZero() && !looks.goodAt.After(a.freeze.triedAt) {
		return 0
	}
	if !a.freezeCheckOn(ctx, s) && ctx.Err() == nil {
		// The step runs without the check.
		a.freeze.triedAt, a.freeze.unproven = time.Now(), true
	}
	return time.Since(started)
}

func (a *Appium) freezeCheckOn(ctx context.Context, s *iosApp) bool {
	err := a.lookAtScreen(ctx, freezeLookTimeout)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && transientObservation(ctx, err) && pause(ctx, settlePollPause) == nil {
		// A read can fail while the screen changes.
		err = a.lookAtScreen(ctx, freezeLookTimeout)
	}
	if err != nil {
		return false
	}
	// Asked only here, while the app answers: on a frozen app the question
	// held WebDriverAgent for 37 s.
	if s.pid = a.appProcess(ctx, s.name); s.pid == 0 {
		return false
	}
	if a.driver.looks.now().on {
		return true
	}
	a.driver.looks.change(func(s *lookState) { s.on = true })
	if a.writeFreezeLimit(ctx, a.driver.looks.limit) == nil {
		if first := time.Now().Add(a.betweenAppChecks(0)); s.due.After(first) {
			s.due = first
		}
		return true
	}
	if ctx.Err() == nil {
		a.freeze.usable = false
	}
	a.freezeCheckOff(ctx)
	return false
}

// freezeCheckOff takes the limit off, before an app opens: a check that
// fails while it starts would hide its screen for as long as the limit. A
// write that failed is tried once more, and ends the check for the session.
func (a *Appium) freezeCheckOff(ctx context.Context) {
	if !a.wantsFreezeCheck() || !a.driver.looks.now().on {
		return
	}
	err := a.writeFreezeLimit(ctx, 0)
	if err != nil && ctx.Err() == nil {
		a.freeze.usable, a.freeze.unproven = false, true
		err = a.writeFreezeLimit(ctx, 0)
	}
	if err == nil {
		a.driver.looks.change(func(s *lookState) { s.on = false })
	}
}

func (a *Appium) writeFreezeLimit(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	return a.driver.call(ctx, http.MethodPost, a.settingsPath(), map[string]any{"settings": map[string]any{freezeSetting: limit.Seconds()}}, nil)
}

// appProcess is the process id of the app when it is the one in front, else 0.
func (a *Appium) appProcess(ctx context.Context, app string) int {
	ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	var active struct {
		PID    int    `json:"pid"`
		Bundle string `json:"bundleId"`
	}
	if a.driver.execute(ctx, a.session, "mobile: activeAppInfo", nil, &active) != nil || active.Bundle != app {
		return 0
	}
	return active.PID
}

// lookAtScreen reads the screen once, for at most limit, only to see whether
// the app answers.
func (a *Appium) lookAtScreen(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	_, err := a.readXCUIScreen(ctx)
	if unknownCommand(err) && !a.xcui.fullRead {
		_, err = a.driver.pageSource(ctx, a.session)
	}
	return err
}

// lookDuringWait looks at the screen after a check of the app's state in a
// wait whose last look missed: a frozen app is missed too. Only a freeze is
// an error. Where ctx ends with the wait, half of what is left of it stays.
func (a *Appium) lookDuringWait(ctx context.Context) error {
	s := a.expectedApp()
	if !s.answered || s.state != appStateForeground || !s.goneAt.IsZero() {
		return nil
	}
	limit := freezeLookTimeout
	if end, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(end)/2)
	}
	if limit < elementPollInterval {
		return nil
	}
	started := time.Now()
	err := a.lookAtScreen(ctx, limit)
	s.due = time.Now().Add(a.betweenAppChecks(time.Since(started)))
	if appFrozen(err) {
		return err
	}
	return nil
}

// betweenAppChecks is the time to the next check of a waiting step after one
// that took so long: checks take a tenth of a wait at most. But after a
// refusal the screen is hidden for only as long as the limit, and with the
// limit on a check has to fall into that.
func (a *Appium) betweenAppChecks(took time.Duration) time.Duration {
	wait := max(appStateEvery, 10*took)
	if limit := a.driver.looks.limit; a.driver.looks.now().on {
		wait = min(wait, max(limit-time.Second, limit/2))
	}
	return wait
}

// appFroze is the freeze a failed step met, or finds now: a lookup hides it,
// and a wait can end first. One that is not surely the app's is no event, but
// leaves the zero unproven.
func (a *Appium) appFroze(ctx context.Context, action *protocol.Action, err error) []crashEvent {
	if err == nil || !a.wantsFreezeCheck() || !a.checksAppState() || opensApp(action) {
		return nil
	}
	s, refused := a.expectedApp(), refusalOf(err)
	if (refused == nil || !refused.waited) && stepNeedsApp(action) && s.answered && s.state == appStateForeground && a.driver.looks.now().on {
		refused = refusalOf(a.lookAtScreen(ctx, freezeLookTimeout))
	}
	if ctx.Err() == nil && a.driver.looks.now().unanswered {
		a.freeze.unproven = true
	}
	switch {
	case refused == nil || !refused.waited:
		return nil
	case !s.answered:
		a.freeze.unproven = a.freeze.unproven || ctx.Err() == nil
		return nil
	case s.state != appStateForeground:
		return nil
	case s.pid == 0 || refused.pid != s.pid:
		// Another process, such as a sign-in sheet's.
		a.freeze.unproven = true
		return nil
	}
	event := crashEvent{kind: crashKindNotResponding, app: s.name, at: time.Now().UTC(), source: crashSourceAppState, repeated: a.frozen(),
		reason: fmt.Sprintf("it did not become idle for a look at its screen within %s s (frozen, or busy without a pause)", strconv.FormatFloat(a.driver.looks.limit.Seconds(), 'f', -1, 64))}
	if !event.repeated {
		s.frozenAt = time.Now()
	}
	return []crashEvent{event}
}

// frozen reports a freeze counted for the app that is not over: no look was
// answered since, and the app was not started again.
func (a *Appium) frozen() bool {
	at := a.ios.frozenAt
	return !at.IsZero() && a.driver != nil && !a.driver.looks.now().goodAt.After(at)
}

// closesFrozenApp reports a step that closes the app while it is frozen,
// which takes longer than a command may.
func (a *Appium) closesFrozenApp(action *protocol.Action) bool {
	if !a.frozen() {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(action.Type), launchStep) {
		return strings.EqualFold(strings.TrimSpace(stringParam(action, "mode")), LaunchCold) && a.launchBundle(action) == a.ios.name
	}
	return a.closesApp(action, nil) == a.ios.name
}

// awaitThaw waits, before a step that needs no other app state, until the app
// answers a look again after it refused one, and returns how long that took.
// It never closes the app. After thawWait the step runs all the same, and the
// steps after it do not wait again until a look was answered.
func (a *Appium) awaitThaw(ctx context.Context, action *protocol.Action) time.Duration {
	if action == nil || !a.wantsFreezeCheck() || !a.checksAppState() || opensApp(action) || a.closesApp(action, nil) != "" {
		return 0
	}
	looks := a.driver.looks.now()
	if !looks.needsLook || !a.freeze.gaveUpAt.IsZero() && !looks.goodAt.After(a.freeze.gaveUpAt) {
		return 0
	}
	started, wait := time.Now(), thawWait
	if a.freeze.wait > 0 {
		wait = a.freeze.wait
	}
	for {
		stopped, err := a.appStopped(ctx)
		if err != nil {
			// The step finds the lost session.
			break
		}
		if len(stopped) > 0 {
			a.countBeforeStep(ctx, stopped)
			break
		}
		left := time.Until(started.Add(wait))
		if a.expectedApp().state != appStateForeground || left > 0 && a.lookAtScreen(ctx, min(left, freezeLookTimeout)) == nil {
			break
		}
		if time.Until(started.Add(wait)) <= thawPoll {
			a.freeze.gaveUpAt = time.Now()
			break
		}
		if pause(ctx, thawPoll) != nil {
			break
		}
	}
	return time.Since(started)
}

// forgetRefusedLooks starts anew with an app the script opened or closed.
func (a *Appium) forgetRefusedLooks() {
	a.freeze.gaveUpAt = time.Time{}
	a.driver.looks.change(func(s *lookState) { s.needsLook, s.unanswered, s.slowSent = false, false, time.Time{} })
}
