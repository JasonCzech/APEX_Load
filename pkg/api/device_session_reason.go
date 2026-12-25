package api

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// deviceSessionErrorStart opens the error of a device session that was asked
// for and did not open (pkg/protocol/appium, openSession). What follows can
// hold the driver's own words.
const deviceSessionErrorStart = "start the appium session"

// errDeviceStillOpeningText is the engine's reason for a device whose session
// the end of the run cut off (engine.errDeviceStillOpening).
const errDeviceStillOpeningText = "the session was still opening when the run ended"

const (
	deviceServerUnreachable = "the Appium server could not be reached"
	deviceHostNotAllowed    = "the run's runtime policy does not allow the Appium server's host"
	deviceNotInTime         = "no session opened in time: check the device is not locked, or raise Session start timeout"
	deviceHelperNotStarted  = "WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up"
	deviceCredentials       = "the Appium server refused the credentials"
	deviceAppNotInstalled   = "the app could not be installed or opened"
	deviceAppSignature      = "the app could not be installed or opened because of its signature: check that it is signed for this iPad, that its provisioning profile is valid and that the iPad trusts its developer"
)

type deviceReason struct {
	words  *regexp.Regexp
	reason string
}

func deviceReasonFor(reasons []deviceReason, said string) string {
	for _, known := range reasons {
		if known.words.MatchString(said) {
			return known.reason
		}
	}
	return ""
}

// How APEX itself opens an error (pkg/protocol/appium). These come first: the
// advice after such an opening, and the driver's words after that, name other
// causes too.
var deviceOwnReasons = []deviceReason{
	{regexp.MustCompile(`^no session after .*raise session start timeout`), deviceNotInTime},
	{regexp.MustCompile(`^no session after `), "no session opened in time: check the iPad is not locked and trusts the Mac, and see the Appium log"},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) was not ready in time\..*the script sets appium:wdalaunchtimeout itself`),
		"WebDriverAgent (the helper app) was not ready in time: raise appium:wdaLaunchTimeout in the script's Capabilities, or remove it, and check the iPad is unlocked"},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) was not ready in time`),
		"WebDriverAgent (the helper app) was not ready in time: raise Session start timeout, and check the iPad is unlocked"},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) did not start`), deviceHelperNotStarted},
	{regexp.MustCompile(`(?s)^webdriveragent \(the helper app\) runs but could not open a session.*(?:invalid code signature|not been explicitly trusted)`), deviceAppSignature},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) runs but could not open a session`),
		"WebDriverAgent (the helper app) runs but could not open a session, often because the app under test did not start"},
	{regexp.MustCompile(`^appium opened a simulator that the script does not name`),
		"Appium opened a simulator that the script does not name: write the iPad's udid in the script"},
	{regexp.MustCompile(`^the server opened the device that device \d+ of the device list already runs on`),
		"the Appium server opened a device that another entry of the device list already uses: give each entry the udid of its own device"},
}

// Why no answer of the server came: "appium POST /session: ...".
var deviceTransportReasons = []deviceReason{
	{regexp.MustCompile(`is not allowed by the ci runtime policy`), deviceHostNotAllowed},
	{regexp.MustCompile(`http 40[13] with a response that is not json`), deviceCredentials},
	{regexp.MustCompile(`with a response that is not json|response exceeds \d+ bytes`), "the server at the script's Appium address did not answer as an Appium server does"},
	{regexp.MustCompile(`connection refused|connection reset|no such host|no route to host|network is unreachable|dial |tls|x509`), deviceServerUnreachable},
	{regexp.MustCompile(`context canceled`), "the run ended before the session opened"},
	{regexp.MustCompile(`deadline exceeded|\btimeout\b`), deviceNotInTime},
}

// What a driver, or a device cloud, says of a session it refused. "timeout" is
// a word of its own: a capability such as newCommandTimeout is no timeout.
var deviceDriverReasons = []deviceReason{
	{regexp.MustCompile(`http 40[13]`), deviceCredentials},
	// adb's own word for a device that has not accepted the computer.
	{regexp.MustCompile(`device (?:\S+ )?(?:is )?unauthorized|adb_vendor_keys|device still authorizing`),
		"the device has not accepted USB debugging from this computer: unlock it and accept the question on its screen"},
	{regexp.MustCompile(`unauthorized|invalid credentials`), deviceCredentials},
	// The app under test is signed and installed too: what does not name
	// WebDriverAgent is about the app.
	{regexp.MustCompile(`unable to launch webdriveragent|webdriveragentrunner|xcodebuild`), deviceHelperNotStarted},
	{regexp.MustCompile(`failed to verify code signature|valid provisioning profile for this executable|applicationverificationfailed|invalid code signature|not been explicitly trusted`), deviceAppSignature},
	{regexp.MustCompile(`(?:failed|unable|could not|cannot|can't) (?:to )?install|install_failed|installation failed`), deviceAppNotInstalled},
	{regexp.MustCompile(`code ?sign|provisioning profile|development team`), deviceHelperNotStarted},
	{regexp.MustCompile(`unknown device|device not found|no devices? |not in the list of connected devices|could not find a connected|device offline|not connected`),
		"the Appium server did not find the device"},
	{regexp.MustCompile(`not installed|does not exist or is not accessible`), deviceAppNotInstalled},
	{regexp.MustCompile(`deadline exceeded|timed out|\btimeout\b`), deviceNotInTime},
}

// Why APEX asked no server for a session.
var deviceNotRequestedReasons = []deviceReason{
	{regexp.MustCompile(`is not allowed by the ci runtime policy`), deviceHostNotAllowed},
	{regexp.MustCompile(`holds a reference (?:the run could not resolve|that is not resolved here)`), "a secret or parameter in the script's device settings could not be read"},
	{regexp.MustCompile(` is masked: enter the `), "a device setting of the script is masked and must be entered again"},
	{regexp.MustCompile(`has no udid|name no udid|capability udid `), "the script does not say which device to open"},
	{regexp.MustCompile(`was not uploaded to the device provider`), "the app file was not uploaded to the device provider"},
}

// deviceNoAnswerStart opens, in lower case, the error of a session request
// that no server answered.
const deviceNoAnswerStart = "appium post /session: "

// deviceSessionAnswer is what the lower-case error says came of the session
// that was asked for: past "start the appium session: ", or past "start the
// appium session with app <the app's reference>: ".
func deviceSessionAnswer(said string) (answer string, requested bool) {
	_, asked, requested := strings.Cut(said, deviceSessionErrorStart)
	_, answer, _ = strings.Cut(asked, ": ")
	return answer, requested
}

// plainDeviceSessionReason is why a session did not open, in APEX's words
// only: a driver's own can name the device or hold its serial, and a run's
// error leaves APEX, for example in a GitHub check. The "Device session" row
// keeps the full text.
func plainDeviceSessionReason(said string) string {
	said = strings.ToLower(strings.TrimSpace(said))
	if strings.Contains(said, errDeviceStillOpeningText) {
		return errDeviceStillOpeningText
	}
	asked, requested := deviceSessionAnswer(said)
	if !requested {
		if reason := deviceReasonFor(deviceNotRequestedReasons, said); reason != "" {
			return reason
		}
		return "the session could not be requested: check the script's Appium settings"
	}
	if reason := deviceReasonFor(deviceOwnReasons, asked); reason != "" {
		return reason
	}
	if strings.HasPrefix(asked, deviceNoAnswerStart) {
		if reason := deviceReasonFor(deviceTransportReasons, asked); reason != "" {
			return reason
		}
		return deviceServerUnreachable
	}
	if reason := deviceReasonFor(deviceDriverReasons, asked); reason != "" {
		return reason
	}
	return "the Appium server refused the session"
}

// scriptShakeoutGroupTimeout is how long the shakeout of one group may take.
const scriptShakeoutGroupTimeout = 30 * time.Second

// shakeoutDetails says where a device script's full error is, and who can
// read it (route_catalog.go). A run on another controller can lose the report
// when that controller's answer does not arrive.
const shakeoutDetails = ". The full error, if it was recorded, is in the shakeout report in the audit log, which a system administrator can read."

// shakeoutPreparation matches what the engine says when it could not prepare a
// shakeout: no driver has said anything by then.
var shakeoutPreparation = regexp.MustCompile(`^(inspect script secret references|inspect retained import credentials|prepare runtime secret redaction|device list|data source init|prepare shakeout data|prepare shakeout credential redaction): `)

// shakeoutStep is the start of a failed step's error (engine.runShakeoutAction).
var shakeoutStep = regexp.MustCompile(`^(?:init|action) ("(?:[^"\\]|\\.)*") (?:failed|error|extraction retention failed): `)

// deviceStepReason is a way APEX itself fails a device step. reason is what is
// shown, with the wait that the error names in place of its %s: nothing else
// of the error is.
type deviceStepReason struct {
	words  *regexp.Regexp
	reason string
}

// How pkg/protocol/appium opens the error of a failed step. <text> stands for
// a quoted selector or screen text, <wait> for a duration. A driver's own
// error opens with "appium " and matches none.
var deviceStepReasons = func() []deviceStepReason {
	reasons := []struct{ opening, reason string }{
		{`timeout: no element matched [^"]*<text> within <wait>`, "no element matched within %s"},
		{`timeout: the next screen was not ready: no element matched [^"]*<text> within <wait>`, "the next screen's element did not show within %s"},
		{`timeout: the next screen was not ready within <wait>`, "the next screen was not ready within %s"},
		{`timeout: the screen could not be read for <wait>`, "the screen could not be read for %s"},
		{`timeout: the screen was still loading \([^)]*\) <wait>`, "the screen was still loading after %s"},
		{`timeout: the screen is the same as before the tap <wait>`, "the screen was the same as before the step after %s"},
		{`timeout: the screen did not change within <wait>`, "the screen did not change within %s"},
		{`timeout: the screen did not settle within <wait>`, "the screen did not settle within %s"},
		{`timeout: element <text> was not ready for \S+ within <wait>`, "the element was found but was not ready within %s"},
		{`timeout: element <text> could not be read within <wait>`, "the element could not be read within %s"},
		{`timeout: element <text> shows <text>, not <text> within <wait>`, "the element did not show the expected text within %s"},
		{`app_crash: \S+ was closed from outside the script`, "the app was closed from outside the script"},
		{`app_crash: `, "the app crashed or stopped"},
		{`app_not_responding: `, "the app stopped responding"},
		{`(?:session_lost: the appium session ended: )?webdriveragent stopped answering`, "WebDriverAgent (the helper app) stopped answering"},
		{`session_lost: `, "the device session ended"},
		{`appium_launch_precondition_unmet: \S+ is not installed on the device`, "the app is not installed on the device"},
		{`appium_launch_precondition_unmet: `, "the app could not be closed or sent to the background before the launch"},
		{`\S+ is not installed on the device$`, "the app is not installed on the device"},
		{`appium_\w+ needs `, "a setting of the step is missing"},
		{`refusing to execute action <text> with an unresolved \{\{param\.\*\}\} reference`, "a parameter of the step has no value"},
	}
	known := make([]deviceStepReason, 0, len(reasons))
	for _, reason := range reasons {
		opening := strings.NewReplacer(`<text>`, `"(?:[^"\\]|\\.)*"`, `<wait>`, `([0-9][0-9.hmsnµ]*)`).Replace(reason.opening)
		known = append(known, deviceStepReason{regexp.MustCompile(`(?i)^` + opening), reason.reason})
	}
	return known
}()

// plainDeviceStepReason is why APEX itself failed a device step; empty for
// any other error, such as a driver's.
func plainDeviceStepReason(said string) string {
	for _, known := range deviceStepReasons {
		match := known.words.FindStringSubmatch(said)
		switch {
		case match == nil:
		case len(match) == 1:
			return known.reason
		default:
			if wait, err := time.ParseDuration(match[1]); err == nil {
				return fmt.Sprintf(known.reason, wait)
			}
		}
	}
	return ""
}

// plainDeviceShakeoutError is why the shakeout of a device script failed, for
// the run's error: like plainDeviceSessionReason, without the driver's words.
// ownIOS says the script opens an iPad on its own Appium server, where
// WebDriverAgent may have to be built first; limitEnded, that the shakeout's
// own time was over when it failed.
func plainDeviceShakeoutError(said string, ownIOS, limitEnded bool) string {
	if session, ok := strings.CutPrefix(said, "protocol init: "); ok {
		reason := plainDeviceSessionReason(session)
		answer, _ := deviceSessionAnswer(strings.ToLower(session))
		if reason == deviceNotInTime && strings.HasPrefix(answer, deviceNoAnswerStart) {
			// The shakeout's own limit ended the wait.
			first := "check the device is free and not locked"
			if ownIOS {
				first = "open the device once before the run (a first WebDriverAgent build takes minutes)"
			}
			reason = fmt.Sprintf("no session opened within the %d seconds a shakeout has: %s, or run without the shakeout", int(scriptShakeoutGroupTimeout.Seconds()), first)
		}
		return reason + shakeoutDetails
	}
	if shakeoutPreparation.MatchString(said) {
		return said
	}
	// Without a step's name the error can be from before the first step.
	failed := "the shakeout failed"
	if match := shakeoutStep.FindStringSubmatch(said); match != nil {
		failed = "a step of the script failed"
		if name, err := strconv.Unquote(match[1]); err == nil {
			failed = fmt.Sprintf("the step %q failed", name)
		}
		said = said[len(match[0]):]
		if reason := plainDeviceStepReason(said); reason != "" {
			return failed + ": " + reason + shakeoutDetails
		}
	}
	// The error names the deadline only when the limit cut the step itself off,
	// not when it ended during the clean-up after another failure.
	if limitEnded && strings.Contains(said, context.DeadlineExceeded.Error()) {
		return fmt.Sprintf("%s: the %d seconds a shakeout has were over. If the session was slow to start, open the device once before the run; if the script itself takes longer, run without the shakeout", failed, int(scriptShakeoutGroupTimeout.Seconds())) + shakeoutDetails
	}
	if class := engine.ClassifyError(0, said, false); class != "" && class != engine.ErrorClassOther {
		failed += " (" + strings.ReplaceAll(class, "_", " ") + ")"
	}
	return failed + shakeoutDetails
}

// opensOwnIPad reports a script that opens an iPad on its own Appium server,
// not on a device cloud.
func opensOwnIPad(script *dsl.Script) bool {
	return script != nil && deviceprovider.OwnIOS(script.Config.Appium.Provider.Name, script.Config.Appium.Capabilities)
}
