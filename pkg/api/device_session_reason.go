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

// The reasons themselves are worded in pkg/engine (device_reason.go), whose log
// uses them too.
const (
	deviceSessionErrorStart   = engine.DeviceSessionErrorStart
	errDeviceStillOpeningText = engine.DeviceStillOpening
	deviceNoAnswerStart       = engine.DeviceNoAnswerStart
	deviceNotInTime           = engine.DeviceNotInTime
	deviceNotFound            = engine.DeviceNotFound
	deviceStepFailed          = engine.DeviceStepFailed
	deviceNotOpened           = engine.DeviceNotOpened
	deviceNotReopened         = engine.DeviceNotReopened
	deviceStepDriverError     = engine.DeviceStepDriverError
)

func deviceSessionAnswer(said string) (answer string, requested bool) {
	return engine.DeviceSessionAnswer(said)
}

// plainDeviceSessionReason is why a session did not open, in APEX's words
// only: a run's error leaves APEX, for example in a GitHub check. The "Device
// session" row keeps the full text.
func plainDeviceSessionReason(said string) string { return engine.DeviceSessionReason(said) }

// plainDeviceStepReason is why APEX itself failed a device step; empty for
// any other error, such as a driver's.
func plainDeviceStepReason(said string) string { return engine.DeviceStepReason(said) }

// plainDeviceRowError is the error of a failed row of a device script in
// APEX's words only, for the error patterns and the exports: a report, its
// findings and the brief a CI job prints hold those, and a driver's words can
// name the device. ok is false for a row of any other protocol. The archived
// rows themselves, and the Device tab, keep the full error.
func plainDeviceRowError(tx TransactionEvent) (reason string, ok bool) {
	return engine.DeviceRowReason(engine.DeviceErrorRow{ErrorMessage: tx.ErrorMessage, DependencyType: tx.DependencyType, ActionName: tx.ActionName,
		Phase: tx.Phase, BusinessTransaction: tx.BusinessTransaction, DurationMs: tx.DurationMs})
}

// rowErrorClass is the error class of an archived row, "" for one that
// succeeded.
func rowErrorClass(tx *TransactionEvent) string {
	return engine.ClassifyRowError(tx.StatusCode, tx.ErrorMessage, tx.ErrorClass, tx.Success)
}

// plainDeviceFailureReason is why a device's session never opened, in APEX's
// words only, for what leaves the run's own page: a comparison, a report and
// its exports. It is empty when no error was recorded. A report from before
// failure_reason_plain has only the full error to go by.
func plainDeviceFailureReason(device DeviceExperienceDevice) string {
	if plain := strings.TrimSpace(device.FailureReasonPlain); plain != "" {
		return plain
	}
	said := strings.TrimSpace(device.FailureReason)
	if said == "" || said == deviceNoErrorRecorded {
		return ""
	}
	return plainDeviceSessionReason(said)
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

// deviceDebugOwnError matches the error of a debug session that APEX wrote
// without a word of the driver: what it prepares before it opens the session,
// how it ends, and the lost lead or reservation of the controller.
var deviceDebugOwnError = regexp.MustCompile(`^(?:(?:device list|data source init|prepare replay data|prepare replay credential redaction|prepare runtime secret redaction|prepare debugger secret masking): .*|` +
	`inspect script secret references: project secret resolution exceeded its overall deadline: context (?:canceled|deadline exceeded)|` +
	`(?:source transaction "(?:[^"\\]|\\.)*"|\d+ source transactions) ended without (?:a )?matching end markers?|` +
	`Debugger session (?:pruned after retention window|pruned to enforce session cap|stopped after idle timeout)|` +
	`replay worker ignored cancellation past the abandon grace period; session orphaned and its lease force-released|` +
	`replay stopped after action failure|context canceled|context deadline exceeded|` +
	regexp.QuoteMeta(errNotExecutionLeader.Error()) + `|` + regexp.QuoteMeta(errReplaySessionLeaseLost.Error()) + `)$`)

// deviceDebugPreparation matches a preparation that failed with an error that
// can quote the script, a redaction rule or a table, any of which can name the
// device: only what was being prepared is shown.
var deviceDebugPreparation = regexp.MustCompile(`^(inspect script secret references|inspect retained import credentials|redaction config|browser session identity|initialize isolated replay tables): `)

// deviceDebugNoSecret opens the error of a session whose script names project
// secrets that have no value; the names follow.
const deviceDebugNoSecret = "inspect script secret references: required project secret(s) are not configured"

// plainDeviceDebugError is why a debug session of a device script failed, in
// APEX's words only, for what leaves the debugger, such as a support bundle.
// The debugger itself shows the full error.
func plainDeviceDebugError(said string) string {
	said = strings.TrimSpace(said)
	if session, ok := strings.CutPrefix(said, "protocol init: "); ok {
		return deviceNotOpened + plainDeviceSessionReason(session)
	}
	if deviceDebugOwnError.MatchString(said) {
		return said
	}
	if strings.HasPrefix(said, deviceDebugNoSecret+": ") {
		return deviceDebugNoSecret
	}
	if match := deviceDebugPreparation.FindStringSubmatch(said); match != nil {
		return match[1] + " failed"
	}
	if preparing, ok := strings.CutPrefix(said, "prepare replay iteration"); ok {
		_, cause, _ := strings.Cut(preparing, ": ")
		if engine.IsDeviceRenewalError(cause) {
			return plainDeviceDebugStepError(cause)
		}
		return "the next iteration could not be prepared"
	}
	return plainDeviceDebugStepError(said)
}

// plainDeviceDebugStepError is the error of a failed step of such a session,
// worded as a run's failed row is; empty for an empty error.
func plainDeviceDebugStepError(said string) string {
	reason, _ := plainDeviceRowError(TransactionEvent{ErrorMessage: said, DependencyType: "appium"})
	return reason
}

// deviceErrorPatternActions names the actions behind a pattern of failed
// device steps, for a line that shows the pattern's text only: APEX's plain
// reason, unlike the full error, does not say what the step looked for. It is
// empty for every other pattern.
func deviceErrorPatternActions(pattern RunArchiveErrorPattern) string {
	if len(pattern.Actions) == 0 || !engine.IsDeviceStepReason(pattern.Sample) {
		return ""
	}
	return "; actions: " + strings.Join(pattern.Actions, ", ")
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
