package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// This file words the errors of a device script in APEX's own words. A
// driver's error text can name the device (its name, udid or serial), so it
// stays on the run's own page: the log, reports, exports and everything else
// that leaves it use these reasons.

// DeviceSessionErrorStart opens the error of a device session that was asked
// for and did not open (pkg/protocol/appium, openSession). What follows can
// hold the driver's own words.
const DeviceSessionErrorStart = "start the appium session"

// DeviceStillOpening is the reason of a device whose session the end of the
// run cut off (errDeviceStillOpening).
const DeviceStillOpening = "the session was still opening when the run ended"

// DeviceSharedInitRunning is the reason of a group whose init runs once and
// had its session, but was cut off by the end of the run: none of the group's
// own sessions was asked for (errDeviceSharedInitRunning).
const DeviceSharedInitRunning = "the shared init was still running when the run ended"

// deviceTeardownNotInTime is the reason of a shared teardown's session that
// the teardown's time limit cut off (errDeviceTeardownNotInTime).
const deviceTeardownNotInTime = "no session opened in time for the shared teardown: raise APEXLOAD_TEARDOWN_TIMEOUT"

// deviceEndReasons are the errors the engine itself gives a session.
var deviceEndReasons = []string{DeviceStillOpening, DeviceSharedInitRunning, deviceTeardownNotInTime}

const (
	deviceSessionNotRequested = "the session could not be requested: check the script's Appium settings"
	deviceSessionRefused      = "the Appium server refused the session"
	deviceServerUnreachable   = "the Appium server could not be reached"
	deviceHostNotAllowed      = "the run's runtime policy does not allow the Appium server's host"
	DeviceNotInTime           = "no session opened in time: check the device is not locked, or raise Session start timeout"
	deviceHelperNotStarted    = "WebDriverAgent (the helper app) did not start: unlock the iPad, check it trusts the Mac, that Developer Mode is on and that signing is set up"
	deviceCredentials         = "the Appium server refused the credentials"
	DeviceNotFound            = "the Appium server did not find the device"
	deviceNoUsableAnswer      = "the Appium server gave no usable answer"
	deviceAppNotInstalled     = "the app could not be installed or opened"
	deviceAppSignature        = "the app could not be installed or opened because of its signature: check that it is signed for this iPad, that its provisioning profile is valid and that the iPad trusts its developer"
	deviceNotInTimeIPad       = "no session opened in time: check the iPad is not locked and trusts the Mac, and see the Appium log"
	deviceHelperOwnLimit      = "WebDriverAgent (the helper app) was not ready in time: raise appium:wdaLaunchTimeout in the script's Capabilities, or remove it, and check the iPad is unlocked"
	deviceHelperNotInTime     = "WebDriverAgent (the helper app) was not ready in time: raise Session start timeout, and check the iPad is unlocked"
	deviceHelperNoSession     = "WebDriverAgent (the helper app) runs but could not open a session, often because the app under test did not start"
	deviceSimulatorOpened     = "Appium opened a simulator that the script does not name: write the iPad's udid in the script"
	deviceAlreadyUsed         = "the Appium server opened a device that another entry of the device list already uses: give each entry the udid of its own device"
	deviceNotAppium           = "the server at the script's Appium address did not answer as an Appium server does"
	deviceRunEnded            = "the run ended before the session opened"
	deviceNoUSBDebugging      = "the device has not accepted USB debugging from this computer: unlock it and accept the question on its screen"
	deviceNoneFits            = "no device that fits the script was available: check the device and the system version it asks for"
	deviceNoneFree            = "no device was free"
	deviceUnreadReference     = "a secret or parameter in the script's device settings could not be read"
	deviceMaskedSetting       = "a device setting of the script is masked and must be entered again"
	deviceNoneNamed           = "the script does not say which device to open"
	deviceListTooShort        = "the script's device list has no device for this virtual user"
	deviceAppNotUploaded      = "the app file was not uploaded to the device provider"
)

// deviceSessionReasons are all the texts DeviceSessionReason gives, each with
// the class ClassifyError gives the errors it is made from. A driver's own
// words can put a single error in another class, which an exported row holds
// beside its reason (ClassifyRowError).
var deviceSessionReasons = map[string]string{
	DeviceNotInTime:       ErrorClassTimeout,
	deviceNotInTimeIPad:   ErrorClassTimeout,
	deviceHelperOwnLimit:  ErrorClassTimeout,
	deviceHelperNotInTime: ErrorClassTimeout,

	deviceTeardownNotInTime: ErrorClassTimeout,

	deviceServerUnreachable: ErrorClassConnection,

	DeviceStillOpening:        ErrorClassOther,
	DeviceSharedInitRunning:   ErrorClassOther,
	deviceSessionNotRequested: ErrorClassOther,
	deviceSessionRefused:      ErrorClassOther,
	deviceHostNotAllowed:      ErrorClassOther,
	deviceHelperNotStarted:    ErrorClassOther,
	deviceHelperNoSession:     ErrorClassOther,
	deviceCredentials:         ErrorClassOther,
	DeviceNotFound:            ErrorClassOther,
	deviceNoUsableAnswer:      ErrorClassOther,
	deviceAppNotInstalled:     ErrorClassOther,
	deviceAppSignature:        ErrorClassOther,
	deviceSimulatorOpened:     ErrorClassOther,
	deviceAlreadyUsed:         ErrorClassOther,
	deviceNotAppium:           ErrorClassOther,
	deviceRunEnded:            ErrorClassOther,
	deviceNoUSBDebugging:      ErrorClassOther,
	deviceNoneFits:            ErrorClassOther,
	deviceNoneFree:            ErrorClassOther,
	deviceUnreadReference:     ErrorClassOther,
	deviceMaskedSetting:       ErrorClassOther,
	deviceNoneNamed:           ErrorClassOther,
	deviceListTooShort:        ErrorClassOther,
	deviceAppNotUploaded:      ErrorClassOther,
}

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
	{regexp.MustCompile(`^no session after .*raise session start timeout`), DeviceNotInTime},
	{regexp.MustCompile(`^no session after `), deviceNotInTimeIPad},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) was not ready in time\..*the script sets appium:wdalaunchtimeout itself`), deviceHelperOwnLimit},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) was not ready in time`), deviceHelperNotInTime},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) did not start`), deviceHelperNotStarted},
	{regexp.MustCompile(`(?s)^webdriveragent \(the helper app\) runs but could not open a session.*(?:invalid code signature|not been explicitly trusted)`), deviceAppSignature},
	{regexp.MustCompile(`^webdriveragent \(the helper app\) runs but could not open a session`), deviceHelperNoSession},
	{regexp.MustCompile(`^appium opened a simulator that the script does not name`), deviceSimulatorOpened},
	{regexp.MustCompile(`^the server opened the device that device \d+ of the device list already runs on`), deviceAlreadyUsed},
	{regexp.MustCompile(`^appium did not return a session id`), deviceNoUsableAnswer},
}

// Why no answer of the server came: "appium POST /session: ...".
var deviceTransportReasons = []deviceReason{
	{regexp.MustCompile(`is not allowed by the ci runtime policy`), deviceHostNotAllowed},
	{regexp.MustCompile(`http 40[13] with a response that is not json`), deviceCredentials},
	{regexp.MustCompile(`with a response that is not json|response exceeds \d+ bytes`), deviceNotAppium},
	{regexp.MustCompile(`connection refused|connection reset|no such host|no route to host|network is unreachable|dial |tls|x509`), deviceServerUnreachable},
	{regexp.MustCompile(`context canceled`), deviceRunEnded},
	{regexp.MustCompile(`deadline exceeded|\btimeout\b`), DeviceNotInTime},
}

// What a driver, or a device cloud, says of a session it refused. "timeout" is
// a word of its own: a capability such as newCommandTimeout is no timeout.
var deviceDriverReasons = []deviceReason{
	{regexp.MustCompile(`http 40[13]`), deviceCredentials},
	// adb's own word for a device that has not accepted the computer.
	{regexp.MustCompile(`device (?:\S+ )?(?:is )?unauthorized|adb_vendor_keys|device still authorizing`), deviceNoUSBDebugging},
	{regexp.MustCompile(`unauthorized|invalid credentials`), deviceCredentials},
	// The app under test is signed and installed too: what does not name
	// WebDriverAgent is about the app.
	{regexp.MustCompile(`unable to launch webdriveragent|webdriveragentrunner|xcodebuild`), deviceHelperNotStarted},
	{regexp.MustCompile(`failed to verify code signature|valid provisioning profile for this executable|applicationverificationfailed|invalid code signature|not been explicitly trusted`), deviceAppSignature},
	{regexp.MustCompile(`(?:failed|unable|could not|cannot|can't) (?:to )?install|install_failed|installation failed`), deviceAppNotInstalled},
	{regexp.MustCompile(`code ?sign|provisioning profile|development team`), deviceHelperNotStarted},
	// What names the device comes before what says that none is available: a
	// text can hold both.
	{regexp.MustCompile(`unknown device|device not found|not in the list of connected devices|could not find a connected`), DeviceNotFound},
	// A device cloud that has no such device, busy or not.
	{regexp.MustCompile(`no (?:real )?(?:matching|suitable) (?:real )?devices?\b|no (?:real )?devices? (?:(?:is|are|was|were) )?(?:currently )?(?:free|available) (?:with|for|matching|that)\b`), deviceNoneFits},
	// A device cloud or a grid whose devices are all taken.
	{regexp.MustCompile(`no (?:real )?devices? (?:(?:is|are|was|were) )?(?:currently )?(?:free|available)\b|all (?:matching )?devices (?:are |were )?(?:currently )?(?:busy|in use)\b`), deviceNoneFree},
	{regexp.MustCompile(`no devices? |device offline|not connected`), DeviceNotFound},
	{regexp.MustCompile(`not installed|does not exist or is not accessible`), deviceAppNotInstalled},
	{regexp.MustCompile(`deadline exceeded|timed out|\btimeout\b`), DeviceNotInTime},
}

// Why APEX asked no server for a session.
var deviceNotRequestedReasons = []deviceReason{
	{regexp.MustCompile(`is not allowed by the ci runtime policy`), deviceHostNotAllowed},
	{regexp.MustCompile(`holds a reference (?:the run could not resolve|that is not resolved here)`), deviceUnreadReference},
	{regexp.MustCompile(` is masked: enter the `), deviceMaskedSetting},
	{regexp.MustCompile(`has no udid|name no udid|capability udid `), deviceNoneNamed},
	{regexp.MustCompile(`the vuser was given no device of it`), deviceListTooShort},
	{regexp.MustCompile(`was not uploaded to the device provider`), deviceAppNotUploaded},
}

// DeviceNoAnswerStart opens, in lower case, the error of a session request
// that no server answered.
const DeviceNoAnswerStart = "appium post /session: "

// DeviceSessionAnswer is what the lower-case error says came of the session
// that was asked for: past "start the appium session: ", or past "start the
// appium session with app <the app's reference>: ".
func DeviceSessionAnswer(said string) (answer string, requested bool) {
	_, asked, requested := strings.Cut(said, DeviceSessionErrorStart)
	_, answer, _ = strings.Cut(asked, ": ")
	return answer, requested
}

// DeviceSessionReason is why a session did not open, in APEX's words
// only: a driver's own can name the device or hold its serial, and a run's
// error leaves APEX, for example in a GitHub check. The "Device session" row
// keeps the full text.
func DeviceSessionReason(said string) string {
	if reason := plainSessionReasonOf(strings.TrimSpace(said)); reason != "" {
		return reason
	}
	said = strings.ToLower(strings.TrimSpace(said))
	for _, reason := range deviceEndReasons {
		if strings.Contains(said, strings.ToLower(reason)) {
			return reason
		}
	}
	asked, requested := DeviceSessionAnswer(said)
	if !requested {
		// A renewal that is refused without asking again repeats the last
		// session's own error, without the opening (Appium.reopenSession).
		if reason := deviceReasonFor(deviceOwnReasons, said); reason != "" {
			return reason
		}
		if reason := deviceReasonFor(deviceNotRequestedReasons, said); reason != "" {
			return reason
		}
		return deviceSessionNotRequested
	}
	if reason := deviceReasonFor(deviceOwnReasons, asked); reason != "" {
		return reason
	}
	if strings.HasPrefix(asked, DeviceNoAnswerStart) {
		if reason := deviceReasonFor(deviceTransportReasons, asked); reason != "" {
			return reason
		}
		return deviceServerUnreachable
	}
	if reason := deviceReasonFor(deviceDriverReasons, asked); reason != "" {
		return reason
	}
	return deviceSessionRefused
}

// deviceStepReason is a way APEX itself fails a device step. reason is what is
// shown, with the wait that the error names in place of its %s: nothing else
// of the error is.
type deviceStepReason struct {
	words  *regexp.Regexp
	reason string
	// plain matches the reason itself, whole, and class is the error class of
	// the error it stands for.
	plain *regexp.Regexp
	class string
}

// pattern is a regular expression of the reason with any wait.
func (r deviceStepReason) pattern() string {
	return strings.ReplaceAll(regexp.QuoteMeta(r.reason), "%s", `[0-9][0-9.hmsnµ]*`)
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
		{`unresolved secret reference\(s\) `, "a secret of the step has no value"},
		{`unresolved file asset reference\(s\) `, "a file of the step is missing"},
	}
	known := make([]deviceStepReason, 0, len(reasons))
	for _, reason := range reasons {
		opening := strings.NewReplacer(`<text>`, `"(?:[^"\\]|\\.)*"`, `<wait>`, `([0-9][0-9.hmsnµ]*)`).Replace(reason.opening)
		step := deviceStepReason{words: regexp.MustCompile(`(?i)^` + opening), reason: reason.reason, class: ErrorClassOther}
		step.plain = regexp.MustCompile(`^` + step.pattern() + `$`)
		switch {
		case strings.HasPrefix(reason.opening, "timeout: "):
			step.class = ErrorClassTimeout
		case strings.HasPrefix(reason.opening, "app_crash: "):
			step.class = ErrorClassAppCrash
		case strings.HasPrefix(reason.opening, "app_not_responding: "):
			step.class = ErrorClassAppNotResponding
		case strings.Contains(reason.opening, "session_lost: "):
			step.class = ErrorClassSessionLost
		}
		known = append(known, step)
	}
	return known
}()

// DeviceStepReason is why APEX itself failed a device step; empty for
// any other error, such as a driver's.
func DeviceStepReason(said string) string {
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

// deviceRenewalError is how the adapter opens the error of a lost session that
// could not be opened again; what follows is the error of that opening. The
// engine's row for it names no dependency.
var deviceRenewalError = regexp.MustCompile(`^session_lost: could not reopen the appium session \(attempt \d+\): `)

// How DeviceRowReason words a failed row.
const (
	DeviceNotOpened       = "the device session did not open: "
	DeviceNotReopened     = "the device session ended and could not be opened again: "
	DeviceStepDriverError = "the Appium server reported an error on the step: "
	deviceStepNoAnswer    = "the Appium server did not answer the step in time"
	DeviceStepFailed      = "the device step failed"
)

// What the engine itself writes on a row, in place of an adapter's error.
var deviceRowEngineErrors = []string{"transaction failed", "transaction stopped", "one or more parallel branches failed", "runtime credential redaction failed", "extraction retention failed", "source transaction ended without a matching end marker"}

// deviceDriverCodes are the W3C codes of a driver's error answer
// (webdriverError): fixed words of the protocol, not of the driver.
const deviceDriverCodes = `(element click intercepted|element not interactable|insecure certificate|invalid argument|invalid cookie domain|invalid element state|invalid selector|invalid session id|javascript error|move target out of bounds|no such alert|no such cookie|no such element|no such frame|no such shadow root|no such window|detached shadow root|script timeout|session not created|stale element reference|timeout|unable to capture screen|unable to set cookie|unexpected alert open|unknown command|unknown error|unknown method|unsupported operation)`

// deviceDriverError matches such an answer.
var deviceDriverError = regexp.MustCompile(`(?i)\bappium ` + deviceDriverCodes + `(?:: | \(http \d+\))`)

// deviceNoAnswerError matches a request that got no usable answer.
var deviceNoAnswerError = regexp.MustCompile(`(?i)\bappium (?:get|post|delete) \S+: `)

// DeviceErrorRow is what DeviceRowReason reads of a row.
type DeviceErrorRow struct {
	ErrorMessage        string
	DependencyType      string
	ActionName          string
	Phase               string
	BusinessTransaction bool
	DurationMs          float64
}

// DeviceRowReason is the error of a failed row of a device script in
// APEX's words only, for the error patterns: a report, its exports, its
// findings and the brief a CI job prints hold those, and a driver's words can
// name the device. ok is false for a row of any other protocol. The rows
// themselves, and the Device tab, keep the full error. A text that it worded
// itself, as an imported run's rows hold, stays as it is, without the error
// class that earlier exports wrote behind it.
func DeviceRowReason(row DeviceErrorRow) (reason string, ok bool) {
	said := strings.TrimSpace(row.ErrorMessage)
	if said == "" {
		return "", false
	}
	if opening := deviceRenewalError.FindString(said); opening != "" {
		return DeviceNotReopened + DeviceSessionReason(said[len(opening):]), true
	}
	if strings.HasPrefix(said, DeviceNotReopened) {
		if reason := plainSessionReasonOf(said); reason != "" {
			return DeviceNotReopened + reason, true
		}
	}
	// A transaction's row has the dependency of the step that failed it.
	if !strings.EqualFold(strings.TrimSpace(row.DependencyType), "appium") {
		return "", false
	}
	if plain, _ := cutDeviceErrorClass(said); IsDeviceStepReason(plain) || plainSessionReasonOf(plain) != "" {
		return plain, true
	}
	if reason := DeviceStepReason(said); reason != "" {
		return reason, true
	}
	if deviceSessionInitRow(row) {
		return DeviceNotOpened + DeviceSessionReason(said), true
	}
	for _, own := range deviceRowEngineErrors {
		if strings.HasPrefix(said, own) {
			return own, true
		}
	}
	if match := deviceDriverError.FindStringSubmatch(said); match != nil {
		return DeviceStepDriverError + strings.ToLower(match[1]), true
	}
	if deviceNoAnswerError.MatchString(said) {
		switch ClassifyError(0, said, false) {
		case ErrorClassTimeout:
			return deviceStepNoAnswer, true
		case ErrorClassConnection:
			return deviceServerUnreachable, true
		}
		return deviceNoUsableAnswer, true
	}
	return DeviceStepFailed, true
}

// cutDeviceErrorClass splits off the error class that earlier exports wrote
// behind a reason, as in "the device step failed (timeout)". Nothing writes it
// any more: an exported row has a field for it.
func cutDeviceErrorClass(text string) (reason, class string) {
	at := strings.LastIndex(text, " (")
	if at < 0 || !strings.HasSuffix(text, ")") {
		return text, ""
	}
	class = strings.ReplaceAll(text[at+2:len(text)-1], " ", "_")
	if !IsErrorClass(class) {
		return text, ""
	}
	return text[:at], class
}

const (
	deviceServerError    = "the Appium server reported an error: "
	deviceServerNoAnswer = "the Appium server did not answer in time"
)

// DeviceServerReasonPattern is a regular expression of what DeviceServerReason
// says.
const DeviceServerReasonPattern = `(?:` + deviceServerError + deviceDriverCodes + `|` + deviceServerNoAnswer + `|` + deviceServerUnreachable + `|` + deviceNoUsableAnswer + `)`

// DeviceServerReason is what the Appium server did with a request that is no
// step's, such as a session's close; empty for an error that names no request.
func DeviceServerReason(said string) string {
	if match := deviceDriverError.FindStringSubmatch(said); match != nil {
		return deviceServerError + strings.ToLower(match[1])
	}
	if !deviceNoAnswerError.MatchString(said) {
		return ""
	}
	switch ClassifyError(0, said, false) {
	case ErrorClassTimeout:
		return deviceServerNoAnswer
	case ErrorClassConnection:
		return deviceServerUnreachable
	}
	return deviceNoUsableAnswer
}

// deviceSessionInitRow reports the engine's own row for a session that did not
// open (engine.recordDeviceSessionInitFailure). A script's step or transaction
// can have the same name, in init too, but its row took time.
func deviceSessionInitRow(row DeviceErrorRow) bool {
	return row.ActionName == deviceSessionInitFailureAction && row.Phase == "init" && !row.BusinessTransaction && row.DurationMs == 0
}

// deviceStepPattern matches, whole, what DeviceRowReason says of a failed
// step, which other steps' failures can share. The engine's own words are left
// out: the rows of every protocol have them.
var deviceStepPattern = func() *regexp.Regexp {
	texts := []string{
		regexp.QuoteMeta(DeviceStepDriverError) + `[a-z ]+`,
		regexp.QuoteMeta(DeviceStepFailed),
		regexp.QuoteMeta(deviceStepNoAnswer),
		regexp.QuoteMeta(deviceServerUnreachable),
		regexp.QuoteMeta(deviceNoUsableAnswer),
	}
	for _, known := range deviceStepReasons {
		texts = append(texts, known.pattern())
	}
	return regexp.MustCompile(`^(?:` + strings.Join(texts, "|") + `)$`)
}()

// IsDeviceStepReason reports a text that is, whole, what DeviceRowReason says
// of a failed step in words that are not the engine's for every protocol.
func IsDeviceStepReason(text string) bool { return deviceStepPattern.MatchString(text) }

// IsDeviceRenewalError reports the error of a lost session that could not be
// opened again.
func IsDeviceRenewalError(said string) bool { return deviceRenewalError.MatchString(said) }

// plainSessionReasonOf is the reason in a text that DeviceRowReason already
// worded: an exported run holds those, and is read again once it is imported.
func plainSessionReasonOf(said string) string {
	said, _ = cutDeviceErrorClass(said)
	for _, opening := range []string{DeviceNotOpened, DeviceNotReopened} {
		if reason, ok := strings.CutPrefix(said, opening); ok && deviceSessionReasons[reason] != "" {
			return reason
		}
	}
	return ""
}

// plainDeviceErrorClass is the error class of a text that DeviceRowReason
// worded, so that an imported run counts its failures as the run itself did;
// empty for any other text.
func plainDeviceErrorClass(text string) string {
	if !strings.HasPrefix(text, "the ") && !strings.HasPrefix(text, "a ") && !strings.HasPrefix(text, "no element matched within ") && !strings.HasPrefix(text, "WebDriverAgent (the helper app) stopped") {
		return ""
	}
	session := plainSessionReasonOf(text)
	if session != "" && strings.HasPrefix(text, DeviceNotReopened) {
		return ErrorClassSessionLost
	}
	if plain, class := cutDeviceErrorClass(text); class != "" && (session != "" || IsDeviceStepReason(plain)) {
		return class
	}
	if session != "" {
		return deviceSessionReasons[session]
	}
	switch text {
	case deviceStepNoAnswer:
		return ErrorClassTimeout
	case deviceServerUnreachable:
		return ErrorClassConnection
	}
	for _, known := range deviceStepReasons {
		if known.plain.MatchString(text) {
			return known.class
		}
	}
	return ""
}

// plainDeviceRowText reports a text that, whole, DeviceRowReason gives.
func plainDeviceRowText(text string) bool {
	return IsDeviceStepReason(text) || plainSessionReasonOf(text) != "" || slices.Contains(deviceRowEngineErrors, text)
}
