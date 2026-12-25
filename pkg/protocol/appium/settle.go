package appium

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// FeatureDeviceTimingV1 is the runtime feature of settle timing: a script
// that sets config.appium.timing or a step's settle parameters needs a
// generator that honours them.
const FeatureDeviceTimingV1 = "device_timing_v1"

// Settle modes: how long a step is timed after its command is sent.
const (
	// SettleReady times the step until the element in params.ready is found.
	SettleReady = "ready"
	// SettleStable times it until the screen stops changing.
	SettleStable = "stable"
	// SettleNone times the whole step, as before settle timing.
	SettleNone = "none"
	// SettleAuto (config only) lets each step type choose: taps settle
	// stable (ready when they name params.ready), app launches only when they
	// name params.ready.
	SettleAuto = "auto"
)

// SettleModes are the values of a step's params.settle; ConfigSettleModes
// those of config.appium.timing.settle.
var (
	SettleModes       = []string{SettleReady, SettleStable, SettleNone}
	ConfigSettleModes = []string{SettleAuto, SettleStable, SettleNone}
	// SettleSteps are the step types that may settle.
	SettleSteps = []string{"appium_tap", "appium_type", "appium_activate_app", "appium_execute"}
	// Probes are what a stable settle compares.
	Probes = []string{ProbeSource, ProbeScreenshot}
)

const (
	ProbeSource     = "source"
	ProbeScreenshot = "screenshot"

	defaultStableWindow = 500 * time.Millisecond
	// minStableSettleMargin is the least time a stable settle has, beyond
	// the window itself, for the screen to change.
	minStableSettleMargin = time.Second
	maxStableWindow       = time.Minute
	// settlePollPause is the pause between two screen observations.
	settlePollPause = 50 * time.Millisecond
	// hubProbeCount status calls measure the hub round trip; hubProbeTimeout
	// bounds each.
	hubProbeCount   = 3
	hubProbeTimeout = 5 * time.Second

	// DeviceStepEvidence is the protocol evidence key of a step's timing.
	DeviceStepEvidence = "device_step"
	// DeviceStepRecordingKey and DeviceStepOrderKey place a step in its
	// device session (on its DeviceStepEvidence): the session's recording
	// (protocol.DeviceEvidenceSession Recording) and the step's order in
	// it (protocol.DeviceVideoIndexEntry Step).
	DeviceStepRecordingKey = "recording"
	DeviceStepOrderKey     = "step"
	// DeviceStepSentOffsetKey is the time in ms from the step's start
	// (Result.StartTime) to its command being sent, after the element
	// lookup or a launch's preparation: the step's UI time, and a launch's
	// time, count from there, so the run report places them from it.
	DeviceStepSentOffsetKey = "sent_offset_ms"
	// WarningHubRTTExceedsUI marks a step whose perceived time was shorter
	// than the measured hub round trip: its corrected time is 0 and the
	// correction unreliable.
	WarningHubRTTExceedsUI = "appium_hub_rtt_exceeds_ui"
)

// timingConfig is the script's config.appium.timing.
type timingConfig struct {
	settle        string
	stable        time.Duration
	probe         string
	hubCorrection bool
}

func parseTimingConfig(config map[string]any) timingConfig {
	timing := timingConfig{
		settle:        NormalizeTimingChoice(protocol.ConfigString(config, "appium_timing_settle")),
		stable:        configDuration(config, "appium_timing_stable_ms", defaultStableWindow),
		probe:         NormalizeTimingChoice(protocol.ConfigString(config, "appium_timing_probe")),
		hubCorrection: true,
	}
	if timing.settle == "" {
		timing.settle = SettleAuto
	}
	if timing.probe == "" {
		timing.probe = ProbeSource
	}
	timing.stable = min(timing.stable, maxStableWindow)
	if off, ok := config["appium_timing_hub_correction"].(bool); ok && !off {
		timing.hubCorrection = false
	}
	return timing
}

// settleMode is how the step is timed: its params.settle, else ready when it
// names params.ready, else the script's default for a tap, else none.
func (a *Appium) settleMode(action *protocol.Action) string {
	kind := strings.ToLower(strings.TrimSpace(action.Type))
	if kind == launchStep {
		// A launch is always timed until its ready element (its target).
		return SettleReady
	}
	if !slices.Contains(SettleSteps, kind) {
		return SettleNone
	}
	if mode, _ := action.Params["settle"].(string); strings.TrimSpace(mode) != "" {
		return strings.ToLower(strings.TrimSpace(mode))
	}
	if ready, _ := action.Params["ready"].(string); strings.TrimSpace(ready) != "" {
		return SettleReady
	}
	// An app launch settles only on its ready element: an app already in
	// front, or one whose task brings back a screen already up, leaves the
	// screen as it is, and a launch is timed to the screen the author names.
	if kind != "appium_tap" {
		return SettleNone
	}
	if a.timing.settle == SettleNone {
		return SettleNone
	}
	return SettleStable
}

// stepTiming records when the step's own command was sent and answered. A
// command retried (an element not ready) keeps the last attempt.
type stepTiming struct {
	ctx            context.Context
	action         *protocol.Action
	mode           string
	sent, answered time.Time
	// reached: the last attempt's command reached the device (see
	// commandReached).
	reached bool
	// baseline is the screen just before the command, which a stable settle
	// must see change (hasBaseline false: the read failed twice, so any
	// screen counts, and the step's evidence says its time is unverified).
	baseline    [sha256.Size]byte
	hasBaseline bool
	// hadIndicator: a lean baseline already held an indicator that may be
	// turning (maybeTurning).
	hadIndicator bool
	// restore puts back what prepare switched off (the idle wait).
	restore func(attempts int)
	// waitsOff: an XCUITest session's idle waits are off for the command.
	// readyBefore: the element the step waits for was there before it
	// (xcuitest.go).
	waitsOff, readyBefore bool
	// readyUnknown: a look for that element before the command got no answer
	// and none missed it, so it may have been there. The step is timed only
	// when a look after the command is answered that the element is missing.
	readyUnknown bool
	// inDoubt: when the step's screen came is not known: the app refused a
	// look during the step (ios_freeze.go), or the screen before the command
	// could not be read (oldScreenUnread).
	inDoubt bool
	// launch is what a launch step did (launch.go); nil for other steps.
	launch *launchOutcome
}

// prepare readies a settled step just before each attempt of its command,
// off the timed path. A stable settle reads the screen the command leaves
// first, with the idle wait on so the read shows a quiet screen; an attempt
// after one the screen refused (an overlay, an element redrawn) reads it
// again, since what was on screen then may be gone. Then the idle wait is
// switched off, so the first read after the command is not held until the
// screen has been quiet. An error is a look at a frozen app: the command is
// not sent.
func (a *Appium) prepare(t *stepTiming) error {
	if t.mode == SettleNone {
		return nil
	}
	ctx, cancel := context.WithTimeout(t.ctx, defaultCommandTimeout)
	defer cancel()
	if t.mode == SettleStable {
		// The first attempt reads with the idle wait still on, so the read
		// shows a quiet screen; a later one reads with it off, as waiting for
		// a screen that refused the command to go quiet could use up the
		// step's wait.
		t.hasBaseline = false
		a.xcui.stepFull = false
		screen, err := a.observeScreen(ctx)
		if err != nil && transientObservation(ctx, err) && pause(ctx, settlePollPause) == nil {
			// A read can fail while the screen changes under UiAutomator2:
			// read once more, as without a baseline the old screen could
			// settle the step.
			screen, err = a.observeScreen(ctx)
		}
		if err != nil {
			screen, err = a.fallBackToFullRead(ctx, err)
		}
		still := true
		if err == nil && t.waitsOff && a.xcuitest() {
			// A later attempt reads with the idle waits off, often while the
			// screen that refused the command is being redrawn. A half-drawn
			// one as the old screen would let the finished one settle the
			// step, so it counts only when a second read is the same.
			var again string
			if err = pause(ctx, settlePollPause); err == nil {
				again, err = a.observeScreen(ctx)
				still = again == screen
			}
		}
		if appFrozen(err) {
			return err
		}
		if err == nil && still {
			t.baseline, t.hasBaseline = sha256.Sum256([]byte(screen)), true
			t.hadIndicator = a.readsLean() && maybeTurning(screen)
		}
	}
	if a.xcuitest() {
		return a.prepareXCUITest(ctx, t)
	}
	if t.restore == nil {
		t.restore = a.suspendIdleWait(ctx)
	}
	return nil
}

func (t *stepTiming) command(run func() error) error {
	t.sent = time.Now()
	err := run()
	t.answered = time.Now()
	t.reached = commandReached(t.ctx, err)
	return err
}

// commandReached reports whether a step's command reached the device: the
// server carried it out, or gave no answer (the connection dropped or the
// wait ran out after the request was sent, so it may have been carried
// out). It did not when the server answered with an error (it refused the
// command), when the request never left (the connection was never made: a
// dial, proxy or DNS failure), or when the run stopped while it was out.
func commandReached(ctx context.Context, err error) bool {
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	var refused *webdriverError
	var dns *net.DNSError
	if errors.As(err, &refused) || errors.As(err, &dns) {
		return false
	}
	var op *net.OpError
	return !errors.As(err, &op) || (op.Op != "dial" && op.Op != "proxyconnect")
}

// finish puts back what prepare switched off, unless the step's error says
// the session is gone (a new one starts with its own idle wait).
func (t *stepTiming) finish(err error) {
	if err != nil && isSessionGone(err) {
		t.restore = nil
	}
	if t.restore != nil {
		// A run stopping does not wait on a second try: the session is
		// deleted next.
		attempts := 2
		if t.ctx.Err() != nil {
			attempts = 1
		}
		t.restore(attempts)
		t.restore = nil
	}
}

// settled is the outcome of observing the screen after a command.
type settled struct {
	// at is when the first observation showing the settled state came back;
	// lastPending when the last observation that did not came back (the
	// command's own answer when the first observation settled; on XCUITest
	// its sending, as the screen may have come while the command ran).
	at, lastPending time.Time
	// firstLook: the first look for the ready element found it, or the first
	// that was answered (see settleReady).
	firstLook bool
}

// transientObservation reports a failed screen read worth reading again
// before the step's wait runs out: not one that ends the session, not one
// that says the app is not running or frozen, and not the step's own context
// ending.
func transientObservation(ctx context.Context, err error) bool {
	var failure *webdriverError
	return ctx.Err() == nil && !isSessionGone(err) && !appFrozen(err) && !(errors.As(err, &failure) && failure.appNotRunning())
}

// settle observes the screen after the step's command until it is settled
// in the step's mode, or the step's wait runs out.
func (a *Appium) settle(ctx context.Context, action *protocol.Action, mode string, timing stepTiming) (settled, error) {
	timeout := a.waitTimeout(action)
	if mode == SettleStable {
		// A short step wait (a tap that dismisses a popup if one is there)
		// still leaves room for the screen to hold for the stable window.
		timeout = max(timeout, a.timing.stable+minStableSettleMargin)
	}
	deadline := timing.sent.Add(timeout)
	if a.idleWaitIncluded(&timing) {
		// The command itself may have waited for a still screen for longer
		// than the step's wait.
		margin := idleWaitMargin
		if mode == SettleStable {
			margin += a.timing.stable
		}
		if needed := timing.answered.Add(margin); needed.After(deadline) {
			deadline = needed
			timeout = deadline.Sub(timing.sent).Round(time.Millisecond)
		}
	}
	waitCtx, cancel := context.WithDeadline(ctx, deadline.Add(defaultCommandTimeout))
	defer cancel()
	a.deferAppCheck(timing.sent)
	switch mode {
	case SettleReady:
		return a.settleReady(waitCtx, action, deadline, timeout, timing)
	case SettleStable:
		return a.settleStable(waitCtx, action, deadline, timeout, timing)
	}
	return settled{}, fmt.Errorf("unknown settle mode %q", mode)
}

// readyElement is the element a ready settle waits for: a launch's target
// (located by params.using), else the step's params.ready (located by
// params.ready_using); accessibility id unless the step names another.
func readyElement(action *protocol.Action) (using, target string) {
	targetKey, usingKey := "ready", "ready_using"
	target, _ = action.Params[targetKey].(string)
	if strings.EqualFold(strings.TrimSpace(action.Type), launchStep) {
		target, usingKey = action.Target, "using"
	}
	using = defaultLocator
	if named, _ := action.Params[usingKey].(string); strings.TrimSpace(named) != "" {
		using = strings.ToLower(strings.TrimSpace(named))
	}
	return using, target
}

// settleStart is the last moment the next screen was surely not there when
// the first observation after the command shows it: on XCUITest the
// command's sending (its tap answers some time after it touched the screen),
// elsewhere its answer.
func (a *Appium) settleStart(timing stepTiming) time.Time {
	if a.xcuitest() {
		return timing.sent
	}
	return timing.answered
}

func (a *Appium) settleReady(ctx context.Context, action *protocol.Action, deadline time.Time, timeout time.Duration, timing stepTiming) (settled, error) {
	using, target := readyElement(action)
	if strings.TrimSpace(target) == "" {
		if strings.EqualFold(strings.TrimSpace(action.Type), launchStep) {
			return settled{}, fmt.Errorf("%s needs a target, the element that shows the app is ready", action.Type)
		}
		return settled{}, fmt.Errorf("%s with When the step ends set to When the next screen's element shows (params.settle ready) needs Next screen's element (params.ready)", action.Type)
	}
	pending := a.settleStart(timing)
	var lastErr error
	// absent: a look was answered that the element is not there. On XCUITest
	// only such a look moves pending: one that failed says nothing about the
	// element.
	absent := false
	for {
		asked := time.Now()
		_, err := a.driver.findElement(ctx, a.session, using, target)
		observed := time.Now()
		if err == nil {
			return settled{at: observed, lastPending: pending, firstLook: !absent}, nil
		}
		lastErr = nil
		if !errors.Is(err, errNoSuchElement) {
			if !transientObservation(ctx, err) {
				return settled{}, err
			}
			lastErr = err
		} else {
			absent = true
		}
		switch {
		case !a.xcuitest():
			pending = observed
		case lastErr == nil:
			// The element may have come just after the look read the
			// screen: the miss shows the screen only as of its sending.
			pending = asked
		}
		if observed.Add(settlePollPause).After(deadline) {
			if lastErr != nil {
				return settled{}, fmt.Errorf("%s the next screen was not ready within %s of the %s; the last look for %s %q failed: %w", timeoutPrefix, timeout, action.Type, using, target, lastErr)
			}
			return settled{}, fmt.Errorf("%s the next screen was not ready: no element matched %s %q within %s of the %s", timeoutPrefix, using, target, timeout, action.Type)
		}
		if err := a.pauseAfterMiss(ctx, settlePollPause); err != nil {
			return settled{}, err
		}
	}
}

func (a *Appium) settleStable(ctx context.Context, action *protocol.Action, deadline time.Time, timeout time.Duration, timing stepTiming) (settled, error) {
	var (
		current   [sha256.Size]byte
		seen      bool
		firstSeen time.Time
		pending   = a.settleStart(timing)
		previous  = pending
		lastErr   error
		// loading: the last read showed a loading indicator.
		loading bool
		// left: a read has shown a screen other than the one before the
		// command. Until then the old screen is not the next one, however
		// long it stays: a tap waiting on its backend changes nothing yet.
		left = !timing.hasBaseline
		// strict (XCUITest): the old screen is not the next one either when
		// it comes back after another (a row highlighted for a moment, then
		// the same list), unless a loading indicator showed in between
		// (refreshed): a refresh may bring the same list back. unchanged:
		// the last read showed the old screen.
		strict               = a.xcuitest()
		unchanged, refreshed bool
	)
	for {
		asked := time.Now()
		screen, err := a.observeScreen(ctx)
		observed := time.Now()
		// read is the moment this read shows the screen of: on XCUITest its
		// sending, as the screen may change while the answer is made.
		read := observed
		if a.xcuitest() {
			read = asked
		}
		sum := sha256.Sum256([]byte(screen))
		if err == nil && strict && timing.hasBaseline && sum != timing.baseline && !refreshed {
			var lookErr error
			if refreshed, lookErr = a.refreshShows(ctx, screen, timing.hadIndicator); lookErr != nil {
				return settled{}, lookErr
			}
		}
		if err != nil {
			if !transientObservation(ctx, err) {
				return settled{}, err
			}
			lastErr = err
		} else if timing.hasBaseline && sum == timing.baseline && (!left || strict && !refreshed) {
			seen, pending, lastErr, loading, unchanged = false, read, nil, false, true
		} else if turning, lookErr := a.screenLoading(ctx, screen); lookErr != nil {
			return settled{}, lookErr
		} else if left, lastErr, unchanged = true, nil, false; turning {
			// A spinner's page source stays the same while it turns: a
			// loading screen is not the next one, however long it holds. It
			// does leave the old screen: a refresh that brings back the same
			// list is timed to the list's return.
			seen, pending, loading, refreshed = false, read, true, true
		} else if loading = false; !seen || sum != current {
			// The screen changed: the last read before this one did not yet
			// show the state now on screen.
			current, seen, firstSeen = sum, true, observed
			pending = previous
		} else if observed.Sub(firstSeen) >= a.timing.stable {
			turning, confirmErr := a.confirmNotLoading(ctx, screen)
			switch {
			case confirmErr != nil && !transientObservation(ctx, confirmErr):
				return settled{}, confirmErr
			case confirmErr != nil:
				lastErr = confirmErr
			case turning:
				seen, pending, loading, refreshed = false, observed, true, true
			default:
				// The Home screen after a crash holds still too.
				if stopErr := a.confirmAppState(ctx); stopErr != nil {
					return settled{}, stopErr
				}
				return settled{at: firstSeen, lastPending: pending}, nil
			}
		}
		if err == nil {
			// Only a read that came back marks the last state seen before a
			// change: a failed one showed nothing.
			previous = read
		}
		if observed.Add(settlePollPause).After(deadline) {
			switch {
			case lastErr != nil:
				return settled{}, fmt.Errorf("%s the screen could not be read for %s after the %s: %w", timeoutPrefix, timeout, action.Type, lastErr)
			case loading:
				return settled{}, fmt.Errorf("%s the screen was still loading (a spinner or a progress bar at 0 showed) %s after the %s; enter the element that shows the next screen under Next screen's element (params.ready), or set When the step ends to Do not time a screen (params.settle none) on a step whose screen keeps such a bar", timeoutPrefix, timeout, action.Type)
			case unchanged && strict:
				return settled{}, fmt.Errorf("%s the screen is the same as before the tap %s after the %s (it did not change, or the old screen came back); enter the element that shows the next screen under Next screen's element (params.ready), or set When the step ends to Do not time a screen (params.settle none) on a step that leaves the screen as it is", timeoutPrefix, timeout, action.Type)
			case !left:
				// The old screen stayed up: a backend slower than the wait, or a
				// step that changes nothing on screen. Either way no next screen
				// came, and timing the step as its command would report the
				// slowest responses as the fastest.
				return settled{}, fmt.Errorf("%s the screen did not change within %s of the %s; enter the element that shows the next screen under Next screen's element (params.ready), or set When the step ends to Do not time a screen (params.settle none) on a step that leaves the screen as it is", timeoutPrefix, timeout, action.Type)
			}
			return settled{}, fmt.Errorf("%s the screen did not settle within %s of the %s (it never stayed the same for %s); enter the element that shows the next screen is ready under Next screen's element (params.ready)", timeoutPrefix, timeout, action.Type, a.timing.stable)
		}
		paused := time.Now()
		if err := a.pauseWatching(ctx, settlePollPause); err != nil {
			return settled{}, err
		}
		if a.xcuitest() {
			// The new screen has to be read twice: a slow answer about the
			// app's state does not use up the time for that.
			deadline = deadline.Add(max(0, time.Since(paused)-settlePollPause))
		}
	}
}

// idleWaitSetting is UiAutomator2's wait for the app to go idle before it
// answers a command. Left on while the screen is watched, the first read
// after a tap blocks until the screen has been quiet for a while, adding
// that quiet time to the step's perceived time (measured on an Android 16
// emulator: a screen ready at about 430 ms read as about 1,250 ms).
const idleWaitSetting = "waitForIdleTimeout"

// readIdleWait notes the session's idle wait when its driver has one, so a
// settle can switch it off while it watches the screen and put it back.
func (a *Appium) readIdleWait(ctx context.Context) {
	a.idleWait = 0
	if a.xcuitest() {
		a.readXCUIWaits(ctx)
		return
	}
	automation, _ := a.sessionCapabilities["automationName"].(string)
	if automation == "" {
		// Some hubs answer the capability with its vendor prefix.
		automation, _ = a.sessionCapabilities["appium:automationName"].(string)
	}
	if !strings.EqualFold(strings.TrimSpace(automation), "uiautomator2") {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	var settings map[string]any
	if err := a.driver.call(probeCtx, http.MethodGet, "/session/"+url.PathEscape(a.session)+"/appium/settings", nil, &settings); err != nil {
		return
	}
	if ms, ok := settings[idleWaitSetting].(float64); ok && ms > 0 {
		a.idleWait = time.Duration(ms * float64(time.Millisecond))
	}
}

// suspendIdleWait switches the idle wait off for a settle and returns what
// puts it back; nil when the session has none or the server refused.
func (a *Appium) suspendIdleWait(ctx context.Context) func(attempts int) {
	if a.idleWait <= 0 {
		return nil
	}
	if err := a.setIdleWait(ctx, 0); err != nil {
		return nil
	}
	restore := a.idleWait
	return func(attempts int) {
		// Put back even when the step's wait ran out; tried twice, since a
		// failure leaves later unsettled steps without the idle wait.
		for range attempts {
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hubProbeTimeout)
			err := a.setIdleWait(restoreCtx, restore)
			cancel()
			if err == nil || isSessionGone(err) {
				return
			}
		}
	}
}

func (a *Appium) setIdleWait(ctx context.Context, wait time.Duration) error {
	body := map[string]any{"settings": map[string]any{idleWaitSetting: wait.Milliseconds()}}
	return a.driver.call(ctx, http.MethodPost, "/session/"+url.PathEscape(a.session)+"/appium/settings", body, nil)
}

// loadingIndicator matches a progress indicator the page source shows as
// on screen: Android's ProgressBar (displayed) and iOS's activity indicator
// (visible, and always a spinner).
var loadingIndicator = regexp.MustCompile(`<(?:android\.widget\.ProgressBar|XCUIElementTypeActivityIndicator)\b[^>]*\b(?:displayed|visible)="true"[^>]*>`)

// progressAttribute reads one attribute of a matched indicator tag.
var progressAttribute = regexp.MustCompile(`\b(text|value|label)="([^"]*)"`)

// showsLoadingIndicator reports a page source showing a spinner, whose
// source stays the same while it turns: an iOS activity indicator that has
// not stopped (indicatorStopped), or an Android ProgressBar whose value is not above 0.
// UiAutomator2 reports a bar's value in its text: "0.0" for a spinner (seen
// on a real emulator: the Wi-Fi scan's bar) and the level for a bar with
// one (storage "46.0", battery "100.0"; Compose bars 0..1). A bar with a
// level is screen content like any other: while it fills the screen keeps
// changing, and one that pauses for the stable window settles the step, as
// any screen that holds still does. A bar whose driver writes no value (no
// text attribute) says nothing either way. A screenshot shows none of this:
// with the screenshot probe a turning spinner keeps changing instead (and on
// XCUITest the driver is asked for one, see refreshShows).
func showsLoadingIndicator(screen string) bool {
	if !strings.Contains(screen, "ProgressBar") && !strings.Contains(screen, "ActivityIndicator") {
		return false
	}
	for _, tag := range loadingIndicator.FindAllString(screen, -1) {
		attrs := map[string]string{}
		for _, match := range progressAttribute.FindAllStringSubmatch(tag, -1) {
			if _, ok := attrs[match[1]]; !ok {
				attrs[match[1]] = match[2]
			}
		}
		if !strings.HasPrefix(tag, "<android.widget.ProgressBar") {
			if !indicatorStopped(tag) {
				return true
			}
			continue
		}
		text, written := attrs["text"]
		if !written {
			continue
		}
		if level, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err != nil || !(level > 0) {
			return true
		}
	}
	return false
}

// observeScreen reads what a stable settle compares.
func (a *Appium) observeScreen(ctx context.Context) (string, error) {
	if a.timing.probe == ProbeScreenshot {
		return a.driver.screenshot(ctx, a.session)
	}
	if a.xcuitest() {
		return a.readXCUIScreen(ctx)
	}
	return a.driver.pageSource(ctx, a.session)
}

// measureHubRTT sets hubRTT to the median of hubProbeCount status calls; a
// probe that fails is left out, and none succeeding keeps the last figure.
// It is measured for the step correction and for the device sampler, whose
// budget leaves the round trip out whatever hub_correction says (steps use
// it only with hub_correction on). For the sampler alone it is measured at
// most once per samplerRTTRefresh, not at every iteration.
func (a *Appium) measureHubRTT(ctx context.Context) {
	if a.driver == nil || (!a.timing.hubCorrection && a.sampler == nil) {
		return
	}
	if !a.timing.hubCorrection && !a.hubMeasuredAt.IsZero() && time.Since(a.hubMeasuredAt) < samplerRTTRefresh {
		return
	}
	samples := make([]time.Duration, 0, hubProbeCount)
	for range hubProbeCount {
		probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
		started := time.Now()
		err := a.driver.status(probeCtx)
		elapsed := time.Since(started)
		cancel()
		if err == nil {
			samples = append(samples, elapsed)
		}
		if ctx.Err() != nil {
			return
		}
	}
	if len(samples) == 0 {
		return
	}
	slices.Sort(samples)
	a.hubRTT = samples[len(samples)/2]
	// Only a measurement that worked waits for the next refresh.
	a.hubMeasuredAt = time.Now()
}

// samplerRTTRefresh is how often the hub round trip is measured again when
// only the device sampler uses it.
const samplerRTTRefresh = time.Minute

// BeginIteration measures the hub round trip again (a device cloud's path
// may change over a run) and takes a sample round a tick owed while the
// previous iteration's steps held the session. Iteration setup is outside
// the iteration's time, so the round needs no exclusion; its samples ride
// on the next step's result.
func (a *Appium) BeginIteration(ctx context.Context) error {
	a.busy.Lock()
	defer a.busy.Unlock()
	a.measureHubRTT(ctx)
	// A crash between iterations is counted now and named by the next
	// step, as found before it.
	a.watchBetweenIterations(ctx)
	a.takeOwedRound(ctx)
	return nil
}

// applySettledTiming sets a settled step's perceived time and its evidence.
func (a *Appium) applySettledTiming(result *protocol.Result, mode string, timing stepTiming, outcome settled, wall time.Duration) {
	raw := outcome.at.Sub(timing.sent)
	ui := raw
	correction := time.Duration(0)
	if a.timing.hubCorrection {
		correction = a.hubRTT
		ui = raw - correction
		if ui < 0 {
			ui = 0
			result.WarningCodes = append(result.WarningCodes, WarningHubRTTExceedsUI)
		}
	}
	resolution := max(0, outcome.at.Sub(outcome.lastPending))
	if a.xcuitest() {
		// Counted from the command, it spans the round trip the UI time
		// leaves out.
		resolution = min(resolution, ui)
	}
	result.Duration = ui
	result.ExcludedTime = max(0, wall-ui)
	evidence := map[string]any{
		"settle":           mode,
		"ui_ms":            milliseconds(ui),
		"command_ms":       milliseconds(timing.answered.Sub(timing.sent)),
		"ui_resolution_ms": milliseconds(resolution),
	}
	if a.timing.hubCorrection {
		evidence["hub_rtt_ms"] = milliseconds(correction)
	}
	if outcome.firstLook && a.xcuitest() {
		evidence[protocol.DeviceStepReadyAtFirstLookKey] = true
	}
	if mode == SettleStable {
		evidence["probe"] = a.timing.probe
		if a.timing.probe == ProbeSource && a.readsFull() {
			evidence[protocol.DeviceStepScreenReadKey] = protocol.DeviceScreenReadFull
		}
		if !timing.hasBaseline {
			// The screen before the command could not be read, so the check
			// that the screen changed was skipped: the step may have settled
			// on the old screen, and its time is unverified.
			evidence[protocol.DeviceStepBaselineUnavailableKey] = true
		}
	}
	a.attachStepEvidence(result, evidence)
}

// applyCommandTiming records an unsettled step's command time; its duration
// stays the whole step, as before settle timing.
func (a *Appium) applyCommandTiming(result *protocol.Result, timing stepTiming) {
	if timing.sent.IsZero() {
		return
	}
	a.attachStepEvidence(result, map[string]any{
		"settle":     SettleNone,
		"command_ms": milliseconds(timing.answered.Sub(timing.sent)),
	})
}

// noteSentOffset adds the time from the step's start to its command being
// sent to its timing evidence (DeviceStepSentOffsetKey); a step whose
// command was never sent gets none.
func noteSentOffset(result *protocol.Result, sent time.Time) {
	if sent.IsZero() || result.StartTime.IsZero() {
		return
	}
	mergeStepEvidence(result, DeviceStepSentOffsetKey, milliseconds(max(0, sent.Sub(result.StartTime))))
}

// mergeStepEvidence adds one value to the step's timing evidence.
func mergeStepEvidence(result *protocol.Result, key string, value any) {
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	evidence, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
	if evidence == nil {
		evidence = map[string]any{}
		result.ProtocolEvidence[DeviceStepEvidence] = evidence
	}
	evidence[key] = value
}

func (a *Appium) attachStepEvidence(result *protocol.Result, evidence map[string]any) {
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	result.ProtocolEvidence[DeviceStepEvidence] = evidence
}

func milliseconds(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000
}

func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// pageSource reads the app's current view hierarchy.
func (d *webdriver) pageSource(ctx context.Context, session string) (string, error) {
	var source string
	err := d.call(ctx, http.MethodGet, "/session/"+url.PathEscape(session)+"/source", nil, &source)
	return source, err
}
