package appium

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// FeatureDeviceLaunchV1 is the runtime feature of app launch timing: a
// script with an appium_launch_app step needs a generator that measures it.
const FeatureDeviceLaunchV1 = "device_launch_v1"

// launchStep is the step type that measures an app launch.
const launchStep = "appium_launch_app"

// Launch modes: what a launch step asks for (params.mode).
const (
	// LaunchCold starts the app's process: the app is closed first.
	LaunchCold = protocol.DeviceLaunchCold
	// LaunchWarm brings back an app whose process is running in the
	// background: the app is sent to the background first.
	LaunchWarm = protocol.DeviceLaunchWarm
)

// LaunchModes are the values of a launch step's params.mode.
var LaunchModes = []string{LaunchCold, LaunchWarm}

const (
	// DeviceLaunchEvidence is the protocol evidence key of a launch step's
	// launch: the mode asked for and counted, the OS's launch state and
	// time when it reported them, and how the app was prepared.
	DeviceLaunchEvidence = "device_launch"
	// WarningLaunchModeMismatch marks a launch the OS (or the app's state
	// just before it) says was of the other mode than the one asked for: the
	// step succeeds and is counted under the mode that happened.
	WarningLaunchModeMismatch = "appium_launch_mode_mismatch"
	// WarningLaunchOSStatus marks a launch am start -W answered with a
	// Status other than ok (such as timeout): the ready element was found, so the
	// step succeeds, but its time includes am's whole wait and no launch
	// time (launch_cold_ms, launch_warm_ms) is counted.
	WarningLaunchOSStatus = "appium_launch_os_status"
	// WarningLaunchStateUnknown marks a warm launch on iOS before which the
	// app's state could not be read: it may still have been in front, so no
	// launch time is counted (evidence not_counted says why).
	WarningLaunchStateUnknown = "appium_launch_state_unknown"
	// ErrorLaunchPreconditionUnmet starts the error of a launch whose
	// preparation could not reach the mode's starting point (the app still
	// in front after it was closed or sent to the background): nothing is
	// launched or measured.
	ErrorLaunchPreconditionUnmet = "appium_launch_precondition_unmet"
)

// OS launch states, as a launch's evidence names them. Android reports cold,
// warm and hot; a hot launch brings an app's task back to the front without
// starting an activity. iOS reports none.
const (
	osLaunchCold = "cold"
	osLaunchWarm = "warm"
	osLaunchHot  = "hot"
)

// App states, as mobile: queryAppState answers them (the same numbers on
// iOS and Android, but on iOS 0 is an unknown state, and an app that is not
// installed answers 1).
const (
	appStateNotInstalled = 0
	appStateNotRunning   = 1
	appStateSuspended    = 2
	appStateBackground   = 3
	appStateForeground   = 4
	appStateUnknown      = -1
)

const (
	// launchStateWait bounds the wait for an app to stop (cold) or leave the
	// front (warm) before it is launched; launchStatePoll spaces the reads.
	launchStateWait = 2 * time.Second
	launchStatePoll = 100 * time.Millisecond
	// launchMeasureSource is the source the device summary names for a
	// launch time.
	launchMeasureSource = launchStep
	// maxActivityLength bounds an activity name.
	maxActivityLength = 2 * maxAppPackageLength
)

// androidActivity is the shape of an activity a launch may start: a class
// name, relative (".Main") or full, optionally after its package and a
// slash. Only such a name goes into the device's am command.
var androidActivity = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+/)?\.?[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)

// ValidAndroidActivity reports an activity a launch step may start.
func ValidAndroidActivity(activity string) bool {
	activity = strings.TrimSpace(activity)
	return len(activity) <= maxActivityLength && androidActivity.MatchString(activity)
}

// ActivityPackage is the package an activity names before its slash
// ("com.example/.Main"), "" when it names none.
func ActivityPackage(activity string) string {
	pkg, _, found := strings.Cut(strings.TrimSpace(activity), "/")
	if !found {
		return ""
	}
	return pkg
}

// launchOutcome is what a launch step did and what the OS said of it.
type launchOutcome struct {
	requested string
	bundle    string
	activity  string
	// command is the start command sent: startActivity or activateApp.
	command string
	// stateBefore is the app's state just before the start command.
	stateBefore  int
	terminated   bool
	backgrounded bool
	// closeSent: a cold launch sent its close, which may have been carried out
	// also when the launch failed.
	closeSent bool
	// stateUnknown: nothing showed that the app left the front before a warm
	// launch.
	stateUnknown bool
	// restarted: the app was running again (in the background) after it was
	// closed for a cold launch, as an app the OS keeps alive is.
	restarted bool
	// activityNote says why an activity was not started (the app was
	// activated instead).
	activityNote string
	// unmet is the app state that left the launch's precondition unmet
	// (appStateUnknown: none).
	unmet int
	// started: the start command was sent; startedOK: it succeeded (the
	// app was started), which crash detection's app-state check needs.
	started   bool
	startedOK bool
	// osState is the OS's launch state (osLaunch*), "" when it reported
	// none; osLaunchMs its launch time (hasOSLaunch false when it reported
	// none, never 0), osWaitMs the whole wait it reported.
	osState     string
	osLaunchMs  float64
	hasOSLaunch bool
	osWaitMs    float64
	hasOSWait   bool
	// osStatus is am's Status line when it is not "ok" (e.g. timeout).
	osStatus string
	// measured is the launch time the step reports (launch_ms) and the
	// metric it is counted under; set when the ready element was found.
	measured     bool
	launchMs     float64
	launchMetric string
	// readyAt is when the look that found the ready element came back.
	readyAt time.Time
}

// countedAs is the mode the launch is counted under, and what said so: the
// OS's launch state when it reported one (warm and hot are both warm), else
// the app's state just before the launch (not running: cold), else the
// mode asked for.
func (o *launchOutcome) countedAs() (mode, from string) {
	switch o.osState {
	case osLaunchCold:
		return LaunchCold, "os"
	case osLaunchWarm, osLaunchHot:
		return LaunchWarm, "os"
	}
	switch o.stateBefore {
	case appStateNotRunning:
		return LaunchCold, "app_state"
	case appStateSuspended, appStateBackground, appStateForeground:
		return LaunchWarm, "app_state"
	}
	return o.requested, "requested"
}

// launchBundle is the app a launch step launches: params.bundle_id, else the
// session's app (appium:appPackage on Android, appium:bundleId on iOS, also
// inside appium:options, or as the server answered them), else
// config.appium.app.id.
func (a *Appium) launchBundle(action *protocol.Action) string {
	if bundle, _ := action.Params["bundle_id"].(string); strings.TrimSpace(bundle) != "" {
		return strings.TrimSpace(bundle)
	}
	if bundle := a.capabilityApp(); bundle != "" {
		return bundle
	}
	if a.app.ID != "" {
		return a.app.ID
	}
	return a.openedApp
}

// capabilityApp is the app the session's capabilities name, by its platform
// ("" for none).
func (a *Appium) capabilityApp() string {
	var keys []string
	for _, name := range deviceprovider.AppIDCapabilities(a.launchPlatform()) {
		keys = append(keys, "appium:"+name, name)
	}
	return a.capabilityString(keys...)
}

// sessionApp is the Android app the session opened with, whose
// appium:appActivity a launch of it may start: appium:appPackage, else
// config.appium.app.id, else the app an appium:app session installed.
func (a *Appium) sessionApp() string {
	if app := a.capabilityString("appium:appPackage", "appPackage"); app != "" {
		return app
	}
	if a.app.ID != "" {
		return a.app.ID
	}
	return a.openedApp
}

// resolveOpenedApp looks, as a session opens, for the app a session that
// only installs one (appium:app or kobiton:app, nothing names its package or bundle id) opened with, for
// a script with a launch step: the package the device sampler resolved
// (a.record.AppPackage), else the app in front just after the session
// opened (mobile: getCurrentPackage), which is the installed app. Android
// only: an iOS script with a launch step names its app. It runs before any
// step could close the app (after which the launcher is in front). A system app (the launcher,
// the system UI, a permission dialog) is not kept; until an app is found it
// is looked for again as each later session opens, and once found it is
// kept for the virtual user's sessions.
func (a *Appium) resolveOpenedApp(ctx context.Context) {
	if !a.launchSteps || a.openedApp != "" || a.app.ID != "" || !a.opensInstalledApp() || a.capabilityApp() != "" {
		return
	}
	if a.launchPlatform() != "android" {
		return
	}
	if mayBeTheInstalledApp(a.record.AppPackage) {
		a.openedApp = strings.TrimSpace(a.record.AppPackage)
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	var current string
	if err := a.driver.execute(probeCtx, a.session, "mobile: getCurrentPackage", nil, &current); err == nil && mayBeTheInstalledApp(current) {
		a.openedApp = strings.TrimSpace(current)
	}
}

// opensInstalledApp reports a session that installs an app and starts it,
// so the app in front as it opens is that app.
func (a *Appium) opensInstalledApp() bool {
	return a.capabilityString("appium:app", "app", "kobiton:app") != "" && !a.autoLaunchOff()
}

// androidSystemApps are packages that can be in front as a session opens
// without being the session's app.
var androidSystemApps = []string{"com.android.systemui", "com.android.permissioncontroller", "com.google.android.permissioncontroller", "com.google.android.apps.nexuslauncher", "com.miui.home"}

// openedAndroidApp reports a package that may be taken as the app a
// session opened with: a valid package that is not a system app in front
// instead of it (the launcher, the system UI, a permission dialog: the
// permission controller, or before Android 10 the package installer).
func openedAndroidApp(pkg string) bool {
	pkg = strings.TrimSpace(pkg)
	lower := strings.ToLower(pkg)
	return validAndroidPackage(pkg) && !slices.Contains(androidSystemApps, pkg) &&
		!strings.Contains(lower, "launcher") && !strings.Contains(lower, "packageinstaller")
}

// forgetOpenedApp drops the opened app when a launch of it found it not
// installed or never showed its ready element, so the next session looks
// for it again; an app the step or the capabilities named is left alone.
func (a *Appium) forgetOpenedApp(action *protocol.Action, bundle string) {
	if a.openedApp == "" || bundle != a.openedApp || strings.TrimSpace(stringParam(action, "bundle_id")) != "" || a.capabilityApp() != "" {
		return
	}
	a.openedApp = ""
}

// capabilityString is the first of the keys the requested capabilities, or
// else the ones the server answered with, set; a key with the appium:
// prefix is also looked for, unprefixed, inside appium:options.
func (a *Appium) capabilityString(keys ...string) string {
	for _, capabilities := range []map[string]any{a.capabilities, a.sessionCapabilities} {
		options, _ := capabilities["appium:options"].(map[string]any)
		for _, key := range keys {
			if value, _ := capabilities[key].(string); strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
			if bare, prefixed := strings.CutPrefix(key, "appium:"); prefixed {
				if value, _ := options[bare].(string); strings.TrimSpace(value) != "" {
					return strings.TrimSpace(value)
				}
			}
		}
	}
	return ""
}

// autoLaunchOff reports appium:autoLaunch false: the session opened without
// starting its app, so the app in front is not it.
func (a *Appium) autoLaunchOff() bool {
	for _, capabilities := range []map[string]any{a.capabilities, a.sessionCapabilities} {
		options, _ := capabilities["appium:options"].(map[string]any)
		for _, value := range []any{capabilities["appium:autoLaunch"], capabilities["autoLaunch"], options["autoLaunch"]} {
			if on, ok := value.(bool); ok && !on {
				return true
			}
		}
	}
	return false
}

// launchPlatform is the session's platform: platformName, else what the
// app capabilities imply (an Android package or an iOS bundle id).
func (a *Appium) launchPlatform() string {
	if platform := a.platform(); platform != "" {
		return platform
	}
	if a.capabilityString("appium:appPackage", "appPackage", "appium:appActivity", "appActivity") != "" {
		return "android"
	}
	if a.capabilityString("appium:bundleId", "bundleId") != "" {
		return "ios"
	}
	return ""
}

// uiAutomator2 reports a UiAutomator2 session, the driver whose
// mobile: startActivity a launch uses.
func (a *Appium) uiAutomator2() bool {
	return strings.EqualFold(a.capabilityString("appium:automationName", "automationName"), "uiautomator2")
}

// launchActivity is the Android activity a launch starts: params.activity,
// else the session's appium:appActivity when the session's app is the one
// launched, else none (the launch then activates the app). params.activity
// must be a well-formed activity of the launched app; a capability that is
// not, or a session not on UiAutomator2 (whose mobile: startActivity the
// launch uses), leaves the app to be activated, with a note saying why.
func (a *Appium) launchActivity(action *protocol.Action, bundle string) (activity, note string, err error) {
	if explicit := strings.TrimSpace(stringParam(action, "activity")); explicit != "" {
		if !ValidAndroidActivity(explicit) {
			return "", "", fmt.Errorf("%s: %q is not an Android activity name", action.Type, boundReason(explicit))
		}
		if pkg := ActivityPackage(explicit); pkg != "" && pkg != bundle {
			return "", "", fmt.Errorf("%s: params.activity %q belongs to %s, not to the launched app %s", action.Type, explicit, pkg, bundle)
		}
		activity = explicit
	} else if a.sessionApp() == bundle {
		capability := a.capabilityString("appium:appActivity", "appActivity")
		switch {
		case capability == "":
		case !ValidAndroidActivity(capability) || (ActivityPackage(capability) != "" && ActivityPackage(capability) != bundle):
			return "", boundReason(fmt.Sprintf("the session's appium:appActivity %q is not an activity of %s a launch may start; the app was activated, so the OS reported no launch time", capability, bundle)), nil
		default:
			activity = capability
		}
	}
	if activity != "" && !a.uiAutomator2() {
		return "", boundReason(fmt.Sprintf("activity %q not started: mobile: startActivity needs a UiAutomator2 session; the app was activated, so the OS reported no launch time", activity)), nil
	}
	return activity, "", nil
}

// launchApp prepares and starts a launch step's app: closed for a cold
// launch, in the background for a warm one; then the start command, timed
// from when it is sent (the settle that follows waits for the ready
// element). With an activity (Android) the start is am start -W
// (mobile: startActivity), whose answer carries the OS's launch state and
// time; otherwise mobile: activateApp, which reports none.
func (a *Appium) launchApp(ctx context.Context, action *protocol.Action, result *protocol.Result) error {
	mode := strings.ToLower(strings.TrimSpace(stringParam(action, "mode")))
	if !slices.Contains(LaunchModes, mode) {
		return fmt.Errorf("%s needs Launch type (params.mode), one of %s", action.Type, strings.Join(LaunchModes, ", "))
	}
	if strings.TrimSpace(action.Target) == "" {
		return fmt.Errorf("%s needs Next screen's element (target), an element that shows the app is ready", action.Type)
	}
	outcome := &launchOutcome{requested: mode, stateBefore: appStateUnknown, unmet: appStateUnknown}
	if a.step != nil {
		a.step.launch = outcome
	}
	outcome.bundle = a.launchBundle(action)
	if outcome.bundle == "" {
		return fmt.Errorf("%s needs params.bundle_id, or the session's appium:appPackage (Android) or appium:bundleId (iOS), or config.appium.app.id; the app the session installed could not be identified", action.Type)
	}
	if a.launchPlatform() == "android" {
		if !validAndroidPackage(outcome.bundle) {
			return fmt.Errorf("%s: %q is not an Android package name", action.Type, outcome.bundle)
		}
		var err error
		if outcome.activity, outcome.activityNote, err = a.launchActivity(action, outcome.bundle); err != nil {
			return err
		}
	} else if activity := stringParam(action, "activity"); strings.TrimSpace(activity) != "" {
		return fmt.Errorf("%s: params.activity applies to Android only", action.Type)
	}
	state, err := a.launchState(ctx, outcome.bundle)
	if err != nil {
		return fmt.Errorf("read the state of %s before the launch: %w", outcome.bundle, err)
	}
	if state == appStateNotInstalled && !a.onIOS() || a.missingOnIOS(ctx, outcome.bundle, state) {
		a.forgetOpenedApp(action, outcome.bundle)
		return fmt.Errorf("%s is not installed on the device", outcome.bundle)
	}
	// iOS can answer "in front" for a moment after a crash, to the check
	// before the step too: an app last seen there that is not running now is
	// counted before the launch starts it again.
	if state == appStateNotRunning && a.checksAppState() {
		if s := a.expectedApp(); s.name == outcome.bundle && s.state == appStateForeground {
			// An error ends the session, which the start finds.
			if stopped, err := a.appStopped(ctx); err == nil && len(stopped) > 0 {
				a.countBeforeStep(ctx, stopped)
			}
		}
	}
	switch mode {
	case LaunchCold:
		// A frozen app may run although its state says that it does not.
		if frozen := a.closesFrozenApp(action); frozen != nil || state != appStateNotRunning {
			outcome.closeSent = true
			if frozen != nil {
				err = a.closeFrozenApp(ctx, frozen)
			} else {
				err = a.driver.execute(ctx, a.session, "mobile: terminateApp", appArgs(outcome.bundle), nil)
			}
			if err != nil {
				return fmt.Errorf("close %s before a cold launch: %w", outcome.bundle, err)
			}
			outcome.terminated = true
			if state, err = a.waitAppState(ctx, outcome.bundle, func(state int) bool { return state == appStateNotRunning }); err != nil {
				return fmt.Errorf("confirm %s closed before a cold launch: %w", outcome.bundle, err)
			}
			switch state {
			case appStateNotRunning:
			case appStateSuspended, appStateBackground:
				// The OS started it again in the background (an app it keeps
				// alive): launched anyway, it is counted warm, with the
				// mismatch warning.
				outcome.restarted = true
			case appStateNotInstalled:
				if a.onIOS() {
					// Unknown: the close was answered, so the launch goes on,
					// counted as the mode asked for.
					break
				}
				outcome.unmet = state
				a.forgetOpenedApp(action, outcome.bundle)
				return fmt.Errorf("%s: %s is not installed on the device (app state %d after mobile: terminateApp)", ErrorLaunchPreconditionUnmet, outcome.bundle, state)
			default:
				outcome.unmet = state
				return fmt.Errorf("%s: %s was still running (app state %d) %s after mobile: terminateApp; a cold launch needs it closed (state %d)", ErrorLaunchPreconditionUnmet, outcome.bundle, state, a.launchWait(), appStateNotRunning)
			}
		}
	case LaunchWarm:
		// On iOS an app whose state is unknown may be in front.
		unknown := func(state int) bool { return a.onIOS() && state < appStateNotRunning }
		if state == appStateForeground || unknown(state) {
			// -1: stay in the background until the app is activated.
			if err := a.driver.execute(ctx, a.session, "mobile: backgroundApp", []any{map[string]any{"seconds": -1}}, nil); err != nil {
				return fmt.Errorf("send %s to the background before a warm launch: %w", outcome.bundle, err)
			}
			outcome.backgrounded = true
			if state, err = a.waitAppState(ctx, outcome.bundle, func(state int) bool { return state != appStateForeground && !unknown(state) }); err != nil {
				return fmt.Errorf("confirm %s in the background before a warm launch: %w", outcome.bundle, err)
			}
			if state == appStateForeground {
				outcome.unmet = state
				return fmt.Errorf("%s: %s was still in front (app state %d) %s after mobile: backgroundApp; a warm launch needs it in the background", ErrorLaunchPreconditionUnmet, outcome.bundle, state, a.launchWait())
			}
			outcome.stateUnknown = unknown(state)
			if state == appStateNotRunning {
				a.countCrashOnLeaving(ctx, outcome.bundle)
			}
		}
	}
	// An app the OS kept alive (an alarm, a service) or that never ran is
	// launched anyway: the OS's launch state, or this state, says which
	// launch it was.
	outcome.stateBefore = state
	if outcome.activity != "" {
		intent := outcome.activity
		if !strings.Contains(intent, "/") {
			intent = outcome.bundle + "/" + intent
		}
		outcome.command = "startActivity"
		var out any
		err = a.command(func() error {
			return a.driver.execute(ctx, a.session, "mobile: startActivity", []any{map[string]any{"intent": intent, "wait": true}}, &out)
		})
		outcome.started = true
		if err != nil {
			return err
		}
		text, _ := out.(string)
		result.ResponseBody = text
		if err := outcome.readAndroidLaunch(text); err != nil {
			return err
		}
		outcome.startedOK = true
		return nil
	}
	outcome.command = "activateApp"
	err = a.command(func() error {
		return a.driver.execute(ctx, a.session, "mobile: activateApp", appArgs(outcome.bundle), nil)
	})
	outcome.started = true
	outcome.startedOK = err == nil
	return err
}

func stringParam(action *protocol.Action, key string) string {
	value, _ := action.Params[key].(string)
	return value
}

// appArgs are a mobile app command's arguments: iOS names the app
// bundleId, Android appId; each ignores the other.
func appArgs(bundle string) []any {
	return []any{map[string]any{"bundleId": bundle, "appId": bundle}}
}

// appState asks for the app's state (mobile: queryAppState), and notes that
// the session's server knows the command.
func (a *Appium) appState(ctx context.Context, bundle string) (int, error) {
	var state any
	if err := a.driver.execute(ctx, a.session, "mobile: queryAppState", appArgs(bundle), &state); err != nil {
		return appStateUnknown, err
	}
	if a.crash != nil {
		a.crash.stateAnswered = true
	}
	switch typed := state.(type) {
	case float64:
		return int(typed), nil
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
			return parsed, nil
		}
	}
	return appStateUnknown, fmt.Errorf("mobile: queryAppState answered %v", state)
}

// launchState is the app's state for a launch or a relaunch. An iOS
// session that does not answer for it in time leaves it unknown (0 on iOS),
// which does not hold the launch back.
func (a *Appium) launchState(ctx context.Context, bundle string) (int, error) {
	if !a.onIOS() {
		return a.appState(ctx, bundle)
	}
	askCtx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
	defer cancel()
	state, err := a.appState(askCtx, bundle)
	if err != nil && ctx.Err() == nil && !isSessionGone(err) && !wdaUnreachable(err) {
		return 0, nil
	}
	return state, err
}

// launchWait bounds a launch's wait for the app's state (launchStateWait
// unless a test set launchStateLimit).
func (a *Appium) launchWait() time.Duration {
	if a.launchStateLimit > 0 {
		return a.launchStateLimit
	}
	return launchStateWait
}

// waitAppState reads the app's state until done says it is reached or
// launchWait runs out, and returns the last state read.
func (a *Appium) waitAppState(ctx context.Context, bundle string, done func(int) bool) (int, error) {
	deadline := time.Now().Add(a.launchWait())
	for {
		state, err := a.launchState(ctx, bundle)
		if err != nil || done(state) || time.Now().Add(launchStatePoll).After(deadline) {
			return state, err
		}
		if err := pause(ctx, launchStatePoll); err != nil {
			return state, err
		}
	}
}

// androidLaunchLine matches a line of am start -W's answer.
var androidLaunchLine = regexp.MustCompile(`^\s*(LaunchState|TotalTime|WaitTime|Warning|Status|Error(?: type \d+)?):\s*(.*?)\s*$`)

// readAndroidLaunch reads am start -W's answer: LaunchState (COLD, WARM or
// HOT; UNKNOWN when no activity started), TotalTime (the OS's launch time,
// to the first frame) and WaitTime (the whole command). "Activity not
// started" (the app's task brought to the front, or the intent delivered to
// the activity already on top) is a hot launch; a TotalTime above 0 is kept
// whatever the state, and one of 0 or none is no launch time. Android
// before 10 reports no LaunchState. An Error line fails the launch at once
// rather than waiting out the ready element; a Status other than ok
// (timeout: am gave up waiting for the first frame) is kept as osStatus and
// the ready element still decides (finishLaunch then counts no launch time).
func (o *launchOutcome) readAndroidLaunch(text string) error {
	var state string
	var failure error
	notStarted := false
	for _, line := range strings.Split(text, "\n") {
		match := androidLaunchLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		switch match[1] {
		case "LaunchState":
			if fields := strings.Fields(match[2]); len(fields) > 0 {
				state = strings.ToUpper(fields[0])
			}
		case "Warning":
			if strings.Contains(match[2], "Activity not started") {
				notStarted = true
			}
		case "TotalTime":
			if value, err := strconv.ParseFloat(match[2], 64); err == nil && value > 0 {
				o.osLaunchMs, o.hasOSLaunch = value, true
			}
		case "WaitTime":
			if value, err := strconv.ParseFloat(match[2], 64); err == nil && value >= 0 {
				o.osWaitMs, o.hasOSWait = value, true
			}
		case "Status":
			// "Status: timeout" is am giving up waiting for the launch to
			// report, not a failed launch: there is no OS launch time, and
			// the ready element still decides.
			if !strings.EqualFold(match[2], "ok") {
				o.osStatus = boundReason(strings.ToLower(match[2]))
			}
		default:
			if failure == nil {
				failure = fmt.Errorf("mobile: startActivity: am start reported %q", boundReason(strings.TrimSpace(line)))
			}
		}
	}
	switch {
	case notStarted:
		o.osState = osLaunchHot
	case state == "COLD":
		o.osState = osLaunchCold
	case state == "WARM":
		o.osState = osLaunchWarm
	case state == "HOT":
		o.osState = osLaunchHot
	}
	return failure
}

// finishLaunch records a launch step's launch after its settle: the
// evidence, the mode it is counted under (result.DeviceLaunch), and, when
// the ready element was found, its launch time (the step's perceived
// Duration) with a warning when the mode counted is not the one asked for.
// A failed launch keeps its launch state in its evidence and its error.
func (a *Appium) finishLaunch(result *protocol.Result, launch *launchOutcome, err error) error {
	counted, from := launch.countedAs()
	result.DeviceLaunch = counted
	evidence := map[string]any{
		"mode":         launch.requested,
		"counted_as":   counted,
		"counted_from": from,
		"terminated":   launch.terminated,
		"backgrounded": launch.backgrounded,
	}
	if launch.bundle != "" {
		evidence["app"] = launch.bundle
	}
	if launch.activity != "" {
		evidence["activity"] = launch.activity
	}
	if launch.command != "" {
		evidence["start_command"] = launch.command
	}
	if launch.stateBefore != appStateUnknown {
		evidence["app_state_before"] = launch.stateBefore
	}
	if launch.restarted {
		evidence["restarted"] = true
	}
	if launch.activityNote != "" {
		evidence["activity_note"] = launch.activityNote
	}
	if launch.unmet != appStateUnknown {
		evidence["precondition_unmet"] = fmt.Sprintf("app state %d", launch.unmet)
	}
	if launch.osState != "" {
		evidence["os_state"] = launch.osState
	}
	if launch.hasOSLaunch {
		evidence["os_launch_ms"] = launch.osLaunchMs
	}
	if launch.osStatus != "" {
		evidence["os_status"] = launch.osStatus
	}
	if launch.hasOSWait {
		evidence["os_wait_ms"] = launch.osWaitMs
	}
	if err == nil && launch.stateUnknown {
		result.WarningCodes = append(result.WarningCodes, WarningLaunchStateUnknown)
		evidence["not_counted"] = "the app's state could not be read after it was sent to the background, so it may still have been in front: this is no warm launch time"
	} else if err == nil && launch.started && !launch.readyAt.IsZero() {
		launch.launchMs = milliseconds(result.Duration)
		evidence["launch_ms"] = launch.launchMs
		if launch.osStatus != "" {
			// am waited out its own limit before it answered, and the first
			// look for the ready element came only after: the step's time
			// is am's wait, not the app's launch, so none is counted.
			result.WarningCodes = append(result.WarningCodes, WarningLaunchOSStatus)
		} else {
			launch.measured = true
			launch.launchMetric = protocol.DeviceMetricLaunchColdMs
			if counted == LaunchWarm {
				launch.launchMetric = protocol.DeviceMetricLaunchWarmMs
			}
		}
		if counted != launch.requested {
			result.WarningCodes = append(result.WarningCodes, WarningLaunchModeMismatch)
		}
	}
	if result.ProtocolEvidence == nil {
		result.ProtocolEvidence = map[string]any{}
	}
	result.ProtocolEvidence[DeviceLaunchEvidence] = evidence
	if err != nil && launch.started {
		state := "no launch state reported"
		if launch.osState != "" {
			state = "the OS reported a " + launch.osState + " launch"
			if launch.hasOSLaunch {
				state += fmt.Sprintf(" of %s ms", strconv.FormatFloat(launch.osLaunchMs, 'f', -1, 64))
			}
		}
		return fmt.Errorf("%w (%s launch of %s: %s)", err, launch.requested, launch.bundle, state)
	}
	return err
}

// attachLaunchMeasure puts a measured launch time on the step's device
// metrics, so the device summary counts it per device label under
// launch_cold_ms or launch_warm_ms. The running counts are the sampler's
// (none without one), as a result carrying samples would have them.
func (a *Appium) attachLaunchMeasure(result *protocol.Result, launch *launchOutcome) {
	if launch == nil || !launch.measured {
		return
	}
	if result.ClientMetrics == nil {
		result.ClientMetrics = &protocol.ClientMetrics{}
	}
	device := result.ClientMetrics.Device
	if device == nil {
		device = &protocol.DeviceMetrics{DeviceLabel: a.record.DeviceLabel, AppPackage: a.record.AppPackage}
		if s := a.sampler; s != nil {
			device.SampleCount = s.count
			device.SkippedTicks = int(s.reportedSkipped)
			device.DroppedSamples = s.dropped
			if s.app != "" {
				device.AppPackage = s.app
			}
		}
		result.ClientMetrics.Device = device
	}
	device.Measures = append(device.Measures, protocol.DeviceSample{
		At:      launch.readyAt,
		Values:  map[string]float64{launch.launchMetric: launch.launchMs},
		Sources: map[string]string{launch.launchMetric: launchMeasureSource},
	})
}
