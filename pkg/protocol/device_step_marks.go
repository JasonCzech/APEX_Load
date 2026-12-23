package protocol

// Marks on a device step's device_step evidence that say how far its UI
// time can be trusted. Each is written only when it holds.
const (
	// DeviceStepReadyBeforeTapKey: the element the step waits for was on
	// screen before its command was sent, so nothing was timed. The step
	// passes, has no ui_ms, and is judged against no target.
	DeviceStepReadyBeforeTapKey = "ready_before_tap"
	// DeviceStepReadyAtFirstLookKey: the first look after the command
	// already found the element, so the screen came at some moment between
	// the command and that look (ui_resolution_ms says how long that was).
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

// DeviceRowNotTimed reports a row whose dimensions say it holds a device
// step that was not timed (DeviceTransitionNotTimed): no response-time
// target, rule or comparison judges it.
func DeviceRowNotTimed(dimensions map[string]string) bool {
	return dimensions[DeviceTransitionDimension] == DeviceTransitionNotTimed
}
