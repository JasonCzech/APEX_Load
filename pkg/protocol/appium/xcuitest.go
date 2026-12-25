package appium

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// xcuiWaitSettings are XCUITest's waits for a still screen, in seconds.
// waitForIdleTimeout holds a tap, typing and an app launch until the app is
// idle (10 s by default, before and after the command, so a tap on an app
// with an endless animation takes 20 s); animationCoolOffTimeout holds a
// screen read and a gesture (2 s by default).
var xcuiWaitSettings = []string{idleWaitSetting, "animationCoolOffTimeout"}

// hungXCUITestWait replaces hungCommandWait while the idle waits are on or
// unknown: a healthy tap took 20.5 s on an app that never stood still.
const hungXCUITestWait = 30 * time.Second

const (
	// readyConfirmPause is how long after the look before a command found the
	// element the step waits for it is looked for again. After a tap that
	// slides a screen in or back, both screens' elements are found for about
	// 0.3 s, and the old one's are gone by 0.6 s after the tap (measured on a
	// simulator), so one hit does not show that the element is there to stay.
	readyConfirmPause = 500 * time.Millisecond
	// appOpeningPause is how long after a command that brought an app to the
	// front was answered the next command may go out. While the app zooms
	// open its elements are found at their final places, but a tap lands
	// elsewhere: taps sent up to 0.1 s after that answer hit another button
	// (measured on a simulator; a real iPad gets more room).
	appOpeningPause = time.Second
	// appOpeningPoll spaces the reads of the app's state in that time.
	appOpeningPoll = 300 * time.Millisecond
	// idleWaitMargin is how long a step whose command ran with the idle waits
	// on has at least after the command's answer (a stable settle the stable
	// window more). A screen read waits for a still screen too (2 s, then
	// about 1.5 s for a whole read), and so does a look by XPath (2 s), which
	// leaves such a ready step two looks.
	idleWaitMargin = 4 * time.Second
	// xcuiLeanAttributes are left out of the screen read a settle compares:
	// working them out takes most of a full read's time (1.6 to 4 s on a
	// simulator, against 0.1 to 0.2 s without them). They are named per
	// call, as the driver's setting would change the script's own reads too.
	xcuiLeanAttributes = "visible,accessible"
	// xcuiConfirmAttributes keeps visible, which the loading check needs.
	xcuiConfirmAttributes = "accessible"
	// xcuiTurningSpinner finds an activity indicator that is on screen and
	// has not stopped (see indicatorStopped).
	xcuiTurningSpinner = "type == 'XCUIElementTypeActivityIndicator' AND visible == 1 AND NOT (value == '0' OR value CONTAINS[c] 'halted' OR label CONTAINS[c] 'halted')"
)

// xcuiSession is what settle timing knows of an XCUITest session; a new
// session starts from its zero value.
type xcuiSession struct {
	// waits are the idle waits that are on, with the raw values the server
	// answered, which are written back as they came. known is false when
	// they could not be read, or a failed write left them in doubt.
	waits map[string]any
	known bool
	// left: a hard stop kept them from being put back (putBackXCUIWaits).
	left bool
	// leanRead: the server answered the lean screen read. fullRead: it
	// refused it, so the session reads whole screens throughout.
	leanRead, fullRead bool
	// stepFull: this step's reads are whole screens because both lean reads
	// before its command failed; fallbacks counts such steps.
	stepFull  bool
	fallbacks int
}

// leanFallbacks is after how many steps that needed a whole read, without the
// server ever answering the lean one, the session reads whole screens.
const leanFallbacks = 3

// xcuitest reports a session on XCUITest, the usual iOS driver.
func (a *Appium) xcuitest() bool {
	if automation := a.capabilityString("appium:automationName", "automationName"); automation != "" {
		return strings.EqualFold(automation, "xcuitest")
	}
	return a.platform() == "ios"
}

// onIOS reports an iOS session, also one that names another driver.
func (a *Appium) onIOS() bool {
	return a.xcuitest() || a.launchPlatform() == "ios"
}

// readXCUIWaits notes the new session's idle waits. The driver leaves its
// settings out of the answer when WebDriverAgent did not give them, so an
// answer without them is asked for once more.
func (a *Appium) readXCUIWaits(ctx context.Context) {
	a.xcui = xcuiSession{}
	a.resetFreezeCheck()
	for range 2 {
		probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
		var settings map[string]any
		err := a.driver.call(probeCtx, http.MethodGet, a.settingsPath(), nil, &settings)
		cancel()
		if _, answered := settings[idleWaitSetting].(float64); err == nil && answered {
			a.xcui.waits, a.xcui.known = map[string]any{}, true
			for _, name := range xcuiWaitSettings {
				if seconds, _ := settings[name].(float64); seconds > 0 {
					a.xcui.waits[name] = settings[name]
				}
			}
			a.noteFreezeSetting(ctx, settings)
			return
		}
		if unknownCommand(err) {
			// A server without settings has none of this one either.
			return
		}
		if ctx.Err() != nil {
			break
		}
	}
	a.freeze.unread = a.wantsFreezeCheck()
}

// suspendXCUIWaits switches the idle waits off. off is true when they are
// (also when the session has none on); restore puts them back. A failed
// write that may have been carried out is put back at once.
func (a *Appium) suspendXCUIWaits(ctx context.Context) (off bool, restore func(attempts int)) {
	if !a.xcui.known {
		return false, nil
	}
	if len(a.xcui.waits) == 0 {
		return true, nil
	}
	if ctx.Err() != nil {
		// Nothing is sent, so the waits are as they were.
		return false, nil
	}
	err := a.writeXCUIWaits(ctx, true)
	refused := unknownCommand(err)
	if err != nil && ctx.Err() == nil && !refused {
		// The answer may be lost and the write done. Appium skips a write
		// of the value its own copy holds, and its copy changes only once
		// WebDriverAgent answered: after a second 0 both hold 0, so the
		// restore is not skipped.
		err = a.writeXCUIWaits(ctx, true)
	}
	if err != nil {
		a.xcui.known = !refused && !isSessionGone(err) && a.resetXCUIWaits(ctx)
		a.xcui.left = !a.xcui.known && a.stoppedHard()
		return false, nil
	}
	return true, func(attempts int) {
		ctx, cancel := a.putBackContext(ctx)
		defer cancel()
		if err := a.writeXCUIWaits(ctx, false); err != nil {
			a.xcui.known = attempts > 1 && !isSessionGone(err) && a.resetXCUIWaits(ctx)
			a.xcui.left = !a.xcui.known && a.stoppedHard()
		}
	}
}

// putBackContext is for the writes that put the idle waits back: they are sent
// also when the step's own context has ended. After a hard stop they are not,
// as the session is deleted next and an iPad's recorder needs the time. Between
// teardown steps they are: nothing records then, and the next step needs the
// waits.
func (a *Appium) putBackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx = context.WithoutCancel(ctx)
	if a.tearingDown {
		return context.WithCancel(ctx)
	}
	return a.pullContext(ctx)
}

// lateWaitsTimeout bounds putBackXCUIWaits.
const lateWaitsTimeout = time.Second

// putBackXCUIWaits makes up, before the teardown steps, for the idle waits that
// a hard stop left off: a tap would not wait for a still screen. They are
// written once, as the originals: Appium's own copy holds the 0 of a write that
// was carried out, so it does not skip this one.
func (a *Appium) putBackXCUIWaits() {
	a.tearingDown = true
	if !a.xcui.left {
		return
	}
	a.busy.Lock()
	defer a.busy.Unlock()
	a.xcui.left = false
	if !a.sessionReady() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), lateWaitsTimeout)
	defer cancel()
	a.xcui.known = a.writeXCUIWaits(ctx, false) == nil
}

// resetXCUIWaits puts the idle waits back after a write of them failed: 0
// first, as Appium skips a write of the value its own copy holds, then the
// originals, also when the 0 failed: the server may take one setting and
// refuse the other, and Appium still carries out a write whose answer took too
// long, so the originals must be the last it gets. Each write has its own
// time. It is tried once, also when the step's own context has ended, and
// reports whether both writes were answered.
func (a *Appium) resetXCUIWaits(ctx context.Context) bool {
	ctx, cancel := a.putBackContext(ctx)
	defer cancel()
	off := a.writeXCUIWaits(ctx, true)
	back := a.writeXCUIWaits(ctx, false)
	return off == nil && back == nil
}

// writeXCUIWaits sets the idle waits that are on to 0, or back to what they
// were, and waits up to hubProbeTimeout for the answer.
func (a *Appium) writeXCUIWaits(ctx context.Context, off bool) error {
	values := make(map[string]any, len(a.xcui.waits))
	for name, original := range a.xcui.waits {
		values[name] = original
		if off {
			values[name] = 0
		}
	}
	ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	return a.driver.call(ctx, http.MethodPost, a.settingsPath(), map[string]any{"settings": values}, nil)
}

func (a *Appium) settingsPath() string {
	return "/session/" + url.PathEscape(a.session) + "/appium/settings"
}

// idleWaitIncluded reports a step on XCUITest whose command ran with the
// idle waits on, or possibly on. One that sent no command counts too: the
// waits are off only around a settled step's command.
func (a *Appium) idleWaitIncluded(t *stepTiming) bool {
	if !a.xcuitest() || t.waitsOff {
		return false
	}
	return !a.xcui.known || len(a.xcui.waits) > 0
}

// hungAfter is how long the server must have been silent in the step for
// its last command to count as unanswered.
func (a *Appium) hungAfter(t *stepTiming) time.Duration {
	if a.idleWaitIncluded(t) {
		return hungXCUITestWait
	}
	return hungCommandWait
}

// noteIdleWait marks a step whose command may have waited for a still
// screen (protocol.DeviceStepIdleWaitIncludedKey).
func (a *Appium) noteIdleWait(result *protocol.Result, t *stepTiming) {
	if t.sent.IsZero() || !a.idleWaitIncluded(t) {
		return
	}
	mergeStepEvidence(result, protocol.DeviceStepIdleWaitIncludedKey, true)
	result.WarningCodes = append(result.WarningCodes, protocol.WarningIdleWaitIncluded)
}

// prepareXCUITest is prepare's last part on XCUITest: the idle waits off,
// then the look that tells whether the element the step waits for is there
// already. That look comes last, so little can change before the command. It
// counts only when a second one, readyConfirmPause later, finds the element
// too. When either got no answer, the looks after the command tell (see
// readyUnknown). The error is a look at a frozen app.
func (a *Appium) prepareXCUITest(ctx context.Context, t *stepTiming) error {
	if !t.waitsOff {
		t.waitsOff, t.restore = a.suspendXCUIWaits(ctx)
		a.driver.looks.commandsMayWait(!t.waitsOff)
	}
	t.readyBefore, t.readyUnknown = false, false
	if t.mode != SettleReady || t.launch != nil {
		return nil
	}
	using, target := readyElement(t.action)
	if strings.TrimSpace(target) == "" {
		return nil
	}
	there, err := a.lookBefore(ctx, using, target)
	if there {
		if there, err = false, pause(ctx, readyConfirmPause); err == nil {
			there, err = a.lookBefore(ctx, using, target)
		}
	}
	if appFrozen(err) {
		return err
	}
	t.readyBefore, t.readyUnknown = there, err != nil
	return nil
}

// lookBefore looks for an element before a command, once more when the look
// failed or missed: the driver answers a lookup that broke inside
// WebDriverAgent as "no such element" too, so one such answer does not show
// that the element is missing. The error is that of a look that failed.
func (a *Appium) lookBefore(ctx context.Context, using, target string) (there bool, err error) {
	_, err = a.driver.findElement(ctx, a.session, using, target)
	if err != nil && (errors.Is(err, errNoSuchElement) || transientObservation(ctx, err)) && pause(ctx, settlePollPause) == nil {
		_, err = a.driver.findElement(ctx, a.session, using, target)
	}
	if errors.Is(err, errNoSuchElement) {
		return false, nil
	}
	return err == nil, err
}

// awaitAppOpening waits, after a command on XCUITest that brought an app to
// the front, until its opening animation is over, and returns how long that
// took. answered is when the command was answered. Where the command did not
// say which app it opened, the app's state is asked until it is in front: one
// that stops after that stopped in front.
func (a *Appium) awaitAppOpening(ctx context.Context, answered time.Time) time.Duration {
	if answered.IsZero() || !a.xcuitest() {
		return 0
	}
	started := time.Now()
	for {
		left := time.Until(answered.Add(appOpeningPause))
		if left <= 0 {
			break
		}
		if a.checksAppState() && a.expectedApp().name != "" && a.expectedApp().state != appStateForeground {
			if _, err := a.askAppState(ctx, hubProbeTimeout); err != nil {
				// The check after the step finds the same.
				break
			}
			if a.expectedApp().state != appStateForeground {
				left = min(left, appOpeningPoll)
			} else {
				left = time.Until(answered.Add(appOpeningPause))
			}
		}
		if pause(ctx, left) != nil {
			// The run stops.
			break
		}
	}
	return time.Since(started)
}

// opensApp reports a step whose command leaves an app opening in front.
func opensApp(action *protocol.Action) bool {
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case launchStep, "appium_activate_app":
		return true
	}
	control, _ := executedAppControl(action)
	return control == appOpens
}

// readsFull reports that a settle compares whole screen reads.
func (a *Appium) readsFull() bool {
	return a.xcui.fullRead || a.xcui.stepFull
}

// readXCUIScreen reads the screen a stable settle compares: lean, or whole
// where the lean read was not taken (fallBackToFullRead).
func (a *Appium) readXCUIScreen(ctx context.Context) (string, error) {
	if a.readsFull() {
		return a.driver.pageSource(ctx, a.session)
	}
	screen, err := a.driver.xcuiSource(ctx, a.session, xcuiLeanAttributes)
	if err == nil {
		a.xcui.leanRead = true
	}
	return screen, err
}

// fallBackToFullRead is tried when both reads of the screen before a
// command failed with cause, on a server that never answered the lean read
// but answers the plain one: this step reads whole screens. The session does
// from here on once the server says it does not know the lean read, or after
// leanFallbacks such steps, as two failed reads may only be a screen in
// motion. It is decided only here, before a command, so the reads of one step
// always compare the same form. A read the app refused shows that the server
// knows it.
func (a *Appium) fallBackToFullRead(ctx context.Context, cause error) (string, error) {
	if !a.xcuitest() || a.timing.probe != ProbeSource || a.xcui.leanRead || a.xcui.fullRead || lookRefused(cause) || !transientObservation(ctx, cause) {
		return "", cause
	}
	screen, err := a.driver.pageSource(ctx, a.session)
	if err != nil {
		return "", cause
	}
	a.xcui.stepFull = true
	a.xcui.fallbacks++
	a.xcui.fullRead = unknownCommand(cause) || a.xcui.fallbacks >= leanFallbacks
	return screen, nil
}

// readsLean reports that a settle compares lean screen reads, which do not
// say what is visible.
func (a *Appium) readsLean() bool {
	return a.timing.probe == ProbeSource && a.xcuitest() && !a.readsFull()
}

// xcuiIndicator matches an activity indicator, on screen or not.
var xcuiIndicator = regexp.MustCompile(`<XCUIElementTypeActivityIndicator\b[^>]*>`)

// maybeTurning reports a lean screen read holding an activity indicator
// that has not stopped; whether it is on screen the read does not say.
func maybeTurning(screen string) bool {
	return slices.ContainsFunc(xcuiIndicator.FindAllString(screen, -1), func(tag string) bool {
		return !indicatorStopped(tag)
	})
}

// indicatorStopped reports an activity indicator that is not turning: an app
// can leave one on screen. iPadOS 27 gives it the value "0" and the label
// "Progress halted", and a turning one "1" and "In progress" (seen on a
// simulator); the value needs no language. One without either is turning.
func indicatorStopped(tag string) bool {
	return slices.ContainsFunc(progressAttribute.FindAllStringSubmatch(tag, -1), func(match []string) bool {
		return match[1] == "value" && match[2] == "0" || match[1] != "text" && strings.Contains(strings.ToLower(match[2]), "halted")
	})
}

// screenLoading reports that the screen just read shows a loading
// indicator. After a lean read the driver is asked for one on screen. It
// answers any failed lookup as "no such element", so not finding one, or
// the lookup failing, is no proof: confirmNotLoading gives that before the
// step settles. Only an error that ends the step is returned.
func (a *Appium) screenLoading(ctx context.Context, screen string) (bool, error) {
	if !a.readsLean() {
		return showsLoadingIndicator(screen), nil
	}
	if !maybeTurning(screen) {
		return false, nil
	}
	return a.turningSpinner(ctx)
}

// turningSpinner asks the driver for an activity indicator that is on screen
// and turning. Only an error that ends the step is returned.
func (a *Appium) turningSpinner(ctx context.Context) (bool, error) {
	_, err := a.driver.findElement(ctx, a.session, "-ios predicate string", xcuiTurningSpinner)
	if err != nil && !errors.Is(err, errNoSuchElement) && !transientObservation(ctx, err) {
		return false, err
	}
	return err == nil, nil
}

// refreshShows reports that a loading indicator showed on a screen read after
// a command, so the old screen may come back as the next one. A lean read
// holds the indicator, even if it was gone again when the driver was asked
// for it; one the old screen already had (hadIndicator) is no sign. In a
// screenshot none can be recognized, so the driver is asked. Only an error
// that ends the step is returned.
func (a *Appium) refreshShows(ctx context.Context, screen string, hadIndicator bool) (bool, error) {
	if a.timing.probe == ProbeScreenshot {
		return a.turningSpinner(ctx)
	}
	return a.readsLean() && !hadIndicator && maybeTurning(screen), nil
}

// confirmNotLoading reads the screen once more, with what is visible, when
// the lean read a step is about to settle on holds an indicator that may be
// turning. Unlike the lookup, this read reports its failure.
func (a *Appium) confirmNotLoading(ctx context.Context, screen string) (loading bool, err error) {
	if !a.readsLean() || !maybeTurning(screen) {
		return false, nil
	}
	if screen, err = a.driver.xcuiSource(ctx, a.session, xcuiConfirmAttributes); err != nil {
		return false, err
	}
	return showsLoadingIndicator(screen), nil
}

// oldScreenUnread reports a stable settle on XCUITest without the screen from
// before its command: the unchanged old screen settles such a step, so its
// screen came at a time not known. Android keeps its time, marked in its
// evidence (applySettledTiming).
func (a *Appium) oldScreenUnread(t *stepTiming) bool {
	return t.mode == SettleStable && !t.hasBaseline && a.xcuitest()
}

// applyNotTimed records a step whose ready element was there before its
// command, or may have been (readyUnknown), or came at a time not known
// (inDoubt): it has no UI time, and its duration is the command's own. The
// engine judges it against no target.
func (a *Appium) applyNotTimed(result *protocol.Result, timing stepTiming, wall time.Duration) {
	command := timing.answered.Sub(timing.sent)
	result.Duration = command
	result.ExcludedTime = max(0, wall-command)
	evidence := map[string]any{
		"settle":     timing.mode,
		"command_ms": milliseconds(command),
	}
	if timing.readyBefore {
		evidence[protocol.DeviceStepReadyBeforeTapKey] = true
	}
	if timing.readyUnknown || timing.inDoubt {
		evidence[protocol.DeviceStepReadyCheckUnavailableKey] = true
	}
	a.attachStepEvidence(result, evidence)
}

// xcuiSource reads the app's view hierarchy without the named attributes.
func (d *webdriver) xcuiSource(ctx context.Context, session, excluded string) (string, error) {
	var source string
	if err := d.execute(ctx, session, "mobile: source", []any{map[string]any{"format": "xml", "excludedAttributes": excluded}}, &source); err != nil {
		return "", err
	}
	if source == "" {
		return "", fmt.Errorf("mobile: source answered no screen")
	}
	return source, nil
}
