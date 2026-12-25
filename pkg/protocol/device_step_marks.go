package protocol

// Marks on a device step's device_step evidence that say how far its UI
// time can be trusted. Each is written only when it holds.
const (
	// DeviceStepReadyBeforeTapKey: the element the step waits for was on
	// screen before its command was sent, or may have been (a look before
	// the command got no answer, and none after it missed the element), so
	// nothing was timed. The step passes, has no ui_ms, and is judged against
	// no target.
	DeviceStepReadyBeforeTapKey = "ready_before_tap"
	// DeviceStepReadyCheckUnavailableKey: a look for the element the step
	// waits for got no answer, so when the element came is not known. Beside
	// DeviceStepReadyBeforeTapKey it was the look before the command. Alone,
	// the app refused a look during the step (iOS, with the freeze check on),
	// and a look that missed the element may have been refused too, or, with
	// DeviceStepBaselineUnavailableKey, the screen before the command could
	// not be read. Either way the step has no ui_ms and is judged against no
	// target.
	DeviceStepReadyCheckUnavailableKey = "ready_check_unavailable"
	// DeviceStepBaselineUnavailableKey: the screen before the command of a
	// stable settle could not be read, so the old screen may have settled the
	// step. On iOS such a step is not timed (beside
	// DeviceStepReadyCheckUnavailableKey); on Android its time is unverified.
	DeviceStepBaselineUnavailableKey = "baseline_unavailable"
	// DeviceStepReadyAtFirstLookKey: the first look after the command that
	// was answered found the element (looks that failed may have come before
	// it), so the screen came at some moment between the command and that
	// look (ui_resolution_ms says how long that was).
	DeviceStepReadyAtFirstLookKey = "ready_at_first_look"
	// DeviceStepIdleWaitIncludedKey: the driver's wait for the app to be
	// still was on, or may have been, so the time may include it.
	DeviceStepIdleWaitIncludedKey = "idle_wait_included"
	// DeviceStepScreenReadKey is DeviceScreenReadFull when the server
	// refused the quick screen read, so the session read whole screens.
	DeviceStepScreenReadKey = "screen_read"
	DeviceScreenReadFull    = "full"
	// DeviceStepAppStateKey says in words that the app was not in front
	// after the step though it had not crashed (iOS).
	DeviceStepAppStateKey = "app_state"
)

// WarningIdleWaitIncluded marks a step with DeviceStepIdleWaitIncludedKey.
const WarningIdleWaitIncluded = "appium_idle_wait_included"

// deviceStepEvidenceKey is the protocol evidence key of a device step's
// timing (appium.DeviceStepEvidence).
const deviceStepEvidenceKey = "device_step"

// DeviceStepMark reports whether evidence carries a device step mark.
func DeviceStepMark(evidence map[string]any, key string) bool {
	step, _ := evidence[deviceStepEvidenceKey].(map[string]any)
	marked, _ := step[key].(bool)
	return marked
}

// DeviceIdleWaitEvidence, true on a transaction row's evidence, says that a
// step inside it carries DeviceStepIdleWaitIncludedKey. The row has no
// device_step evidence of its own: that belongs to the step's row.
const DeviceIdleWaitEvidence = "device_idle_wait_included"

// DeviceIdleWaitIncluded reports a row, a device step's or a transaction's,
// whose time may include the driver's idle wait.
func DeviceIdleWaitIncluded(evidence map[string]any) bool {
	marked, _ := evidence[DeviceIdleWaitEvidence].(bool)
	return marked || DeviceStepMark(evidence, DeviceStepIdleWaitIncludedKey)
}

// DeviceRowNotTimed reports a row whose dimensions say it holds a device
// step that was not timed (DeviceTransitionNotTimed): no response-time
// target, rule or comparison judges it.
func DeviceRowNotTimed(dimensions map[string]string) bool {
	return dimensions[DeviceTransitionDimension] == DeviceTransitionNotTimed
}
