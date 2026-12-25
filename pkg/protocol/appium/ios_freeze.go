package appium

import (
	"context"
	"errors"
	"fmt"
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
// after it, WebDriverAgent refuses every look without asking the app, also when
// it is back; and it refuses at once when the check itself fails. So a refusal
// counts as a freeze only when about the whole limit passed for it, and one
// of no such weight still puts the step's time in doubt.
//
// APEX writes the limit itself: off while an app opens, on only after the app
// answered a look. That look holds up the step it comes before while the app
// goes on loading, so it comes only before a step that is timed from its
// command. One that is timed from the look for its element on, such as an
// appium_wait, would get too short a time: it runs without the check until
// such a step came.
const (
	freezeSetting = "accessibilityDeadline"
	// minFreezeLimit is the shortest limit that is taken, as maxElementTimeout
	// is the longest: a shorter one does not surely tell a freeze from a check
	// that failed at once, which takes a read up to 4 s (refusalTime, after the
	// wait for a still screen).
	minFreezeLimit = 5 * time.Second
	// maxProvenFreezeLimit is the longest limit with which a zero is claimed:
	// no freeze of about 5 s was seen.
	maxProvenFreezeLimit = 5 * time.Second
	// refusalTime is how long a refusal takes that needs no waiting (2.03 s in
	// the lab). The first one of a freeze takes the limit more.
	refusalTime = 2 * time.Second
	// minWaitLook is the least time worth starting a look with in a wait: one
	// that is cut off before a refusal can come tells nothing, and the next
	// lookup has to wait for it all the same. hiddenLook is what a look has
	// after a lookup that may have been refused.
	minWaitLook = refusalTime + 200*time.Millisecond
	hiddenLook  = refusalTime + 500*time.Millisecond
	// freezeLookTimeout bounds one look that tests the app.
	freezeLookTimeout = 20 * time.Second
	// thawWait is how long a step waits until the app answers a look again,
	// thawPoll the pause between two tries.
	thawWait = 20 * time.Second
	thawPoll = 500 * time.Millisecond
	// frozenCloseTimeout is added to the time of a step that closes a frozen
	// app (ios_close.go).
	frozenCloseTimeout = 150 * time.Second

	// notIdleSign is in WebDriverAgent's refusal, which also holds the app's
	// process id; notIdleText is what an error says instead.
	notIdleSign = "did not confirm its main run loop is responsive"
	notIdleText = "the app did not become idle for a look at its screen"
)

// Why a script's freeze check could not tell whether the app froze, as the
// session record says it (FreezeCheckUnavailable).
const (
	freezeOnDeviceCloud   = "it works only on your own Appium server, not on a device cloud"
	freezeLimitNotTaken   = "the accessibilityDeadline in the script is not a number of seconds from 5 to 600, so the check stayed off"
	freezeSettingsUnread  = "the Appium server's settings could not be read as the session opened"
	freezeNotOffered      = "the Appium server did not list the setting (it needs XCUITest driver 12.22.4 or newer)"
	freezeLimitTooLong    = "the limit is over 5 s, and a zero is claimed only with 5 s"
	freezeScreenshotProbe = "the screenshot probe looks at no element, so a frozen screen looks like a still one"
	freezeNotWritten      = "the setting could not be written to the Appium server"
	freezeNoAnswerBefore  = "the check could not be switched on: the app did not answer a look at its screen before a step"
	freezeAppNotConfirmed = "the check could not be switched on: the app under test was not confirmed as the app in front"
	freezeNeverLooked     = "no look was answered with the check on; it switches on only before a step timed from its command, such as a tap that waits for the next screen"
	freezeMayBeHidden     = "a command or a look took about as long as the limit where the check could not see, so a freeze may be hidden"
	freezeNoAnswer        = "a look at the screen got no answer"
	freezeNotCounted      = "the app refused a look that could not be counted as a freeze of the app under test"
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
	// exempt: the step opens or closes an app, so that its commands and looks
	// take long is no sign of a freeze.
	exempt bool
	// slowSent and slowEnded are when a row of failed commands that took about
	// the whole limit or were cut off began and ended, with no answered look
	// between them; a refusal right after it is part of the same wait.
	slowSent, slowEnded time.Time
	// hiddenAt is when the last lookup missed that took about the whole limit
	// with it on: it may have been refused. hiddenLate: it took so much longer
	// that the refusal can be refusalTime older than the miss, as one by XPath,
	// which XCTest tries again for that long.
	hiddenAt   time.Time
	hiddenLate bool
	// goodAt is when the last answered look came back. needsLook: the app
	// refused one since; unanswered: one got no answer since.
	goodAt                time.Time
	needsLook, unanswered bool
	// refusals counts the looks of the session that were refused, or may have
	// been.
	refusals int
	// proved: a look was answered with the limit on. blocked: a freeze may
	// be hidden behind something that took about the whole limit.
	proved, blocked bool
}

// tookLong reports a time of about the whole limit.
func (l *lookLog) tookLong(d time.Duration) bool { return l.limit > 0 && d >= l.limit*9/10 }

// remembers is how long after a refusal a look is refused too if it is sent by
// then: 3 s with the limit of 5 s, as a refusal is final only after refusalTime
// (a longer limit is remembered longer than this). It holds from the miss on
// only if that came at once after the refusal (hiddenLate).
func (l *lookLog) remembers() time.Duration { return l.limit * 3 / 5 }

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

// note follows a command sent at sent that ended at now; answered is false
// when no WebDriver answer came back.
func (l *lookLog) note(path string, body any, sent, now time.Time, answered bool, err error) {
	if !l.watched {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s, look, refused := &l.state, isLook(path, body), refusalOf(err)
	tookLong := func(since time.Time) bool { return l.tookLong(now.Sub(since)) }
	held := tookLong(sent) || !s.slowSent.IsZero() && sent.Sub(s.slowEnded) < l.limit && tookLong(s.slowSent)
	if look && !s.on {
		// Without the limit a look waits until a frozen app is back.
		s.blocked = s.blocked || held && !s.exempt
		if answered {
			s.slowSent = time.Time{}
		}
	}
	switch {
	case refused != nil:
		refused.waited = held
		s.refusals++
		s.needsLook, s.unanswered, s.hiddenAt = true, false, time.Time{}
	case look && err == nil:
		remembers := l.remembers()
		if s.mayWait || s.hiddenLate {
			// The look may have waited 2 s for a still screen first, or the
			// refusal is up to 2 s older than the miss: 1 s of the 3 is left.
			remembers /= 3
		}
		if !s.hiddenAt.IsZero() && sent.Sub(s.hiddenAt) >= remembers {
			// WebDriverAgent may have forgotten a refusal by now, so this
			// answer does not show that there was none.
			s.refusals++
			s.blocked = true
		}
		s.goodAt, s.slowSent, s.hiddenAt = now, time.Time{}, time.Time{}
		s.needsLook, s.unanswered = false, false
		s.proved = s.proved || s.on
	case look && !answered:
		s.unanswered = true
	}
	switch {
	case err != nil && !s.exempt && (tookLong(sent) || errors.Is(err, context.DeadlineExceeded)):
		if s.slowSent.IsZero() || sent.Sub(s.slowEnded) >= l.limit {
			s.slowSent = sent
		}
		s.slowEnded = now
		if look && refused == nil && s.on && tookLong(sent) {
			s.hiddenAt, s.hiddenLate = now, now.Sub(sent) >= l.limit+refusalTime
		}
	case err == nil && !look && s.mayWait && (s.on || !s.exempt) && tookLong(sent):
		s.blocked = true
	}
}

// freezeCheck is what the adapter knows of its session's check.
type freezeCheck struct {
	// usable: the session's server has the setting, and no write of it failed.
	// unread: its settings were not answered as it opened, so whether it has
	// the setting is not known.
	usable, unread bool
	// unproven: a look or a session of this virtual user left it open whether
	// the app froze, so its zero is not claimed any more.
	unproven bool
	// asked: the script wrote the setting. why is the first cause that keeps
	// its zero from being claimed, "" while there is none.
	asked bool
	why   string
	// triedAt is when the check could not be switched on, gaveUpAt when a step
	// stopped waiting for an answered look: neither is tried again before a
	// look was answered.
	triedAt, gaveUpAt time.Time
	// closedPID is the process of the last frozen app that a step closed
	// (compared in memory only), and closeTimes bound the next close
	// (ios_close.go).
	closedPID  int
	closeTimes closeTimes
	// behind is what was known of a frozen app as the script brought another
	// one to the front. It counts as frozen until it is closed, or back in
	// front and answers a look (expectedApp), as the looks until then are at
	// the other app.
	behind iosApp
	// wait, when set, replaces thawWait (tests).
	wait time.Duration
}

// takeFreezeLimit takes the script's limit out of the session's request and
// keeps it: the session opens the app, and the server's settings show whether
// it knows the limit only when it was not asked for it. On a device cloud there
// is no check, and the limit alone would hide screens and lengthen steps.
func (a *Appium) takeFreezeLimit() {
	a.freeze = freezeCheck{closeTimes: frozenCloseTimes}
	if !a.xcuitest() {
		return
	}
	var written any
	a.capabilities, written = deviceprovider.TakeAppiumSetting(a.capabilities, freezeSetting)
	a.freeze.asked = written != nil
	if a.driver.looks.watched = a.ownIOS; !a.ownIOS {
		return
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(written)), 64)
	if err == nil && seconds >= minFreezeLimit.Seconds() && seconds <= maxElementTimeout.Seconds() {
		a.driver.looks.limit = time.Duration(seconds * float64(time.Second))
	}
}

// wantsFreezeCheck reports a script that asked for the check.
func (a *Appium) wantsFreezeCheck() bool { return a.driver != nil && a.driver.looks.limit > 0 }

// noteFreezeSetting starts the check of a new session: the settings the
// server answered hold the limit only where it is known. It is off
// (WebDriverAgent resets it) unless the server was started with one.
func (a *Appium) noteFreezeSetting(ctx context.Context, settings map[string]any) {
	limit, known := settings[freezeSetting].(float64)
	a.freeze.usable = known && a.wantsFreezeCheck()
	if a.freeze.usable && limit > 0 {
		a.driver.looks.change(func(s *lookState) { s.on = true })
		a.freezeCheckOff(ctx)
	}
}

// resetFreezeCheck ends the check of the session before a new one.
func (a *Appium) resetFreezeCheck() {
	a.endFreezeCheck()
	a.freeze = freezeCheck{unproven: a.freeze.unproven, asked: a.freeze.asked, why: a.freeze.why, wait: a.freeze.wait, closeTimes: a.freeze.closeTimes}
	a.driver.looks.change(func(s *lookState) { *s = lookState{} })
}

// endFreezeCheck ends a session's check: one in which no look was answered
// with the limit on proves no zero, nor one in which a freeze may be hidden,
// also by its last lookup.
func (a *Appium) endFreezeCheck() {
	switch looks := a.driver.looks.now(); {
	case a.freeze.unread:
		a.unprove(freezeSettingsUnread)
	case !a.freeze.usable:
	case looks.blocked || !looks.hiddenAt.IsZero():
		a.unprove(freezeMayBeHidden)
	case !looks.proved:
		a.unprove(freezeNeverLooked)
	}
}

// unprove ends the claim that zero not-responding events means no freeze.
func (a *Appium) unprove(why string) {
	a.freeze.unproven = true
	if a.freeze.why == "" {
		a.freeze.why = why
	}
}

// freezeUnavailable is why seesFreezes is false for a script that asked for
// the check, "" for one that did not. The first cause found stays.
func (a *Appium) freezeUnavailable() string {
	if !a.freeze.asked {
		return ""
	}
	if a.freeze.why != "" {
		return a.freeze.why
	}
	switch {
	case !a.ownIOS:
		a.freeze.why = freezeOnDeviceCloud
	case !a.wantsFreezeCheck():
		a.freeze.why = freezeLimitNotTaken
	case a.freeze.unread:
		a.freeze.why = freezeSettingsUnread
	case !a.freeze.usable:
		a.freeze.why = freezeNotOffered
	case a.driver.looks.limit > maxProvenFreezeLimit:
		a.freeze.why = freezeLimitTooLong
	case a.timing.probe == ProbeScreenshot:
		a.freeze.why = freezeScreenshotProbe
	case a.driver.looks.now().blocked:
		a.freeze.why = freezeMayBeHidden
	}
	return a.freeze.why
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
// long that took: off for a step that opens an app, or that starts while the
// app is not in front and so may open it (a tap on its icon does), on for one
// that leaves the app alone and is timed from its command. It goes on only
// after the app answered a look, so its start is over, and once the app's
// process is known. It then stays on until the next opening. A teardown step
// does not switch it on: that waits for a frozen app, and they share little time.
func (a *Appium) watchFreezes(ctx context.Context, action *protocol.Action) time.Duration {
	if action == nil || !a.wantsFreezeCheck() || !a.checksAppState() {
		return 0
	}
	started, s, looks := time.Now(), a.expectedApp(), a.driver.looks.now()
	closes := a.closesApp(action, nil) != ""
	opens := opensApp(action) || s.state != appStateForeground && s.state != appStateUnknown
	a.driver.looks.change(func(s *lookState) { s.exempt = opens || closes })
	switch {
	case closes:
		return 0
	case opens:
		a.freezeCheckOff(ctx)
		return time.Since(started)
	case a.tearingDown, a.settleMode(action) == SettleNone, !a.freeze.usable, s.name == "", looks.on && s.pid != 0,
		!a.freeze.triedAt.IsZero() && !looks.goodAt.After(a.freeze.triedAt):
		return 0
	}
	if failed := a.freezeCheckOn(ctx, s); failed != "" && ctx.Err() == nil {
		// The step runs without the check.
		a.freeze.triedAt = time.Now()
		a.unprove(failed)
	}
	return time.Since(started)
}

// freezeCheckOn switches the check on; "" when it is, else why not.
func (a *Appium) freezeCheckOn(ctx context.Context, s *iosApp) string {
	err := a.lookAtScreen(ctx, freezeLookTimeout)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && transientObservation(ctx, err) && pause(ctx, settlePollPause) == nil {
		// A read can fail while the screen changes.
		err = a.lookAtScreen(ctx, freezeLookTimeout)
	}
	if err != nil {
		return freezeNoAnswerBefore
	}
	// Asked only here, while the app answers: on a frozen app the question
	// held WebDriverAgent for 37 s.
	if s.pid = a.appProcess(ctx, s.name); s.pid == 0 {
		return freezeAppNotConfirmed
	}
	if s.pid == a.freeze.closedPID {
		// The step that was to close it did not.
		a.freeze.closedPID = 0
	}
	if a.driver.looks.now().on {
		return ""
	}
	a.driver.looks.change(func(s *lookState) { s.on = true })
	if a.writeFreezeLimit(ctx, a.driver.looks.limit) == nil {
		if first := time.Now().Add(a.betweenAppChecks(0)); s.due.After(first) {
			s.due = first
		}
		return ""
	}
	if ctx.Err() == nil {
		a.freeze.usable = false
	}
	a.freezeCheckOff(ctx)
	return freezeNotWritten
}

// freezeCheckOff takes the limit off, before an app opens: a check that
// fails while it starts would hide its screen for as long as the limit. A
// write that failed is tried once more, and ends the check for the session.
// After a failed write -1 switches it off: Appium skips a write of the value
// its own copy holds, and that may be 0 while WebDriverAgent has the limit.
func (a *Appium) freezeCheckOff(ctx context.Context) {
	if !a.wantsFreezeCheck() || !a.driver.looks.now().on {
		return
	}
	const surelyOff = -time.Second
	off := time.Duration(0)
	if !a.freeze.usable {
		off = surelyOff
	}
	err := a.writeFreezeLimit(ctx, off)
	if err != nil && ctx.Err() == nil {
		a.freeze.usable = false
		a.unprove(freezeNotWritten)
		err = a.writeFreezeLimit(ctx, surelyOff)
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
// the app answers. As JSON the read is refused as any other, but it does not
// first wait for a still screen (up to 2 s), as the XML of a settle does.
func (a *Appium) lookAtScreen(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return a.driver.execute(ctx, a.session, "mobile: source", []any{map[string]any{"format": "json", "excludedAttributes": xcuiLeanAttributes}}, nil)
}

// lookDuringWait looks at the screen after a check of the app's state in a
// wait whose last look missed: a frozen app is missed too. Only a freeze is
// an error. Where ctx ends with the wait, half of what is left of it stays,
// but the look has hiddenLook after a miss that may have been a refusal: no
// lookup can find anything until WebDriverAgent has forgotten that.
func (a *Appium) lookDuringWait(ctx context.Context) error {
	s := a.expectedApp()
	if !s.answered || s.state != appStateForeground || !s.goneAt.IsZero() {
		return nil
	}
	limit := freezeLookTimeout
	if end, ok := ctx.Deadline(); ok {
		left := time.Until(end)
		limit = min(limit, left/2)
		if !a.driver.looks.now().hiddenAt.IsZero() {
			limit = max(limit, min(left, hiddenLook))
		}
	}
	if limit < minWaitLook {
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
// limit on a check has to start and be refused within that.
func (a *Appium) betweenAppChecks(took time.Duration) time.Duration {
	wait := max(appStateEvery, 10*took)
	if a.driver.looks.now().on {
		wait = min(wait, a.driver.looks.remembers())
	}
	return wait
}

// appFroze is the freeze a failed step met, or finds now: a lookup hides it,
// and a wait can end first. A refusal that is not surely a freeze of the app's
// is no event, but leaves the zero unproven, and so does a look that got no
// answer, unless the app answers one now.
func (a *Appium) appFroze(ctx context.Context, action *protocol.Action, err error) []crashEvent {
	if err == nil || !a.wantsFreezeCheck() || !a.checksAppState() || opensApp(action) {
		return nil
	}
	s, refused, looks := a.expectedApp(), refusalOf(err), a.driver.looks.now()
	if (refused == nil || !refused.waited) && stepNeedsApp(action) && s.answered && s.state == appStateForeground && (looks.on || looks.unanswered) {
		refused = refusalOf(a.lookAtScreen(ctx, freezeLookTimeout))
	}
	if ctx.Err() == nil && a.driver.looks.now().unanswered {
		a.unprove(freezeNoAnswer)
	}
	switch {
	case refused == nil || s.answered && s.state != appStateForeground:
		return nil
	case !refused.waited || !s.answered || s.pid == 0 || refused.pid != s.pid:
		// The last is another process, such as a sign-in sheet's.
		if ctx.Err() == nil {
			a.unprove(freezeNotCounted)
		}
		return nil
	}
	event := crashEvent{kind: crashKindNotResponding, app: s.name, at: time.Now().UTC(), source: crashSourceAppState, repeated: a.frozen(),
		reason: fmt.Sprintf("it did not become idle for a look at its screen within %s s (frozen, or busy without a pause)", strconv.FormatFloat(a.driver.looks.limit.Seconds(), 'f', -1, 64))}
	if !event.repeated {
		s.frozenAt = time.Now()
	}
	return []crashEvent{event}
}

// frozen reports a freeze counted for the app that is not over: the app
// answered no look since, and its process did not end. Opening it again ends
// no freeze. After the script left it, or while a close of it is in doubt, an
// answered look shows nothing.
func (a *Appium) frozen() bool {
	at := a.ios.frozenAt
	return a.ios.closeInDoubt() || !at.IsZero() && a.driver != nil && (!a.ios.leftAt.IsZero() || !a.driver.looks.now().goodAt.After(at))
}

// closesFrozenApp is the app that a step closes while it is frozen, which
// takes longer than a command may; nil for none.
func (a *Appium) closesFrozenApp(action *protocol.Action) *iosApp {
	front, behind := a.frozen(), !a.freeze.behind.frozenAt.IsZero()
	if !front && !behind {
		return nil
	}
	app := a.closesApp(action, nil)
	if strings.EqualFold(strings.TrimSpace(action.Type), launchStep) && strings.EqualFold(strings.TrimSpace(stringParam(action, "mode")), LaunchCold) {
		app = a.launchBundle(action)
	}
	switch {
	case front && app == a.ios.name:
		return &a.ios
	case behind && app == a.freeze.behind.name:
		return &a.freeze.behind
	}
	return nil
}

// awaitThaw waits, before a step that needs no other app state, until the app
// answers a look again after it refused one, and returns how long that took.
// It never closes the app. After thawWait the step runs all the same, and the
// steps after it do not wait again until a look was answered. Teardown steps do
// not wait: they share little time, also after a hard stop.
func (a *Appium) awaitThaw(ctx context.Context, action *protocol.Action) time.Duration {
	if action == nil || a.tearingDown || !a.wantsFreezeCheck() || !a.checksAppState() || opensApp(action) || a.closesApp(action, nil) != "" {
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
		if a.expectedApp().state != appStateForeground {
			break
		}
		if left > 0 {
			err := a.lookAtScreen(ctx, min(left, freezeLookTimeout))
			if err == nil {
				break
			}
			// A freeze that no step's event counted.
			if appFrozen(err) && !a.frozen() {
				a.unprove(freezeNotCounted)
			}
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
	a.driver.looks.change(func(s *lookState) {
		// What the last lookup hid stays open.
		s.blocked = s.blocked || !s.hiddenAt.IsZero()
		s.needsLook, s.unanswered, s.slowSent, s.hiddenAt = false, false, time.Time{}, time.Time{}
	})
}
