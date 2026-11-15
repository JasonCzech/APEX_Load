package browsercontract

import "strings"

// Screenshot capture policies the browser runtime implements
// (config.browser.capture_screenshots).
const (
	// ScreenshotCaptureOff takes no automatic screenshot, not even for a
	// failed action. A browser_screenshot step or an action's own capture
	// request still takes one.
	ScreenshotCaptureOff = "off"
	// ScreenshotCaptureOnError takes one only for a failed action. It is the
	// runtime default.
	ScreenshotCaptureOnError = "on_error"
	// ScreenshotCapturePerAction takes one after every action.
	ScreenshotCapturePerAction = "per_action"
)

// ScreenshotCapturePolicies lists the canonical screenshot capture values.
var ScreenshotCapturePolicies = []string{ScreenshotCaptureOff, ScreenshotCaptureOnError, ScreenshotCapturePerAction}

// NormalizeScreenshotCapture maps a stored capture_screenshots value to the
// policy the runtime applies. Unset is on_error. Legacy spellings kept by
// stored scripts and templates are accepted: always (every action),
// on_failure (failed actions) and none/disabled (off). ok is false for any
// other value, which the runtime treats as the default.
func NormalizeScreenshotCapture(value string) (policy string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", ScreenshotCaptureOnError, "on_failure":
		return ScreenshotCaptureOnError, true
	case ScreenshotCapturePerAction, "always":
		return ScreenshotCapturePerAction, true
	case ScreenshotCaptureOff, "none", "disabled":
		return ScreenshotCaptureOff, true
	default:
		return ScreenshotCaptureOnError, false
	}
}

// HARCaptureModes lists the HAR capture modes the browser runtime implements
// for config.browser.har_capture and its legacy alias har_capture_policy.
var HARCaptureModes = []string{"off", "on_error", "on_sla_breach", "manual", "always"}

// ValidHARCaptureMode reports whether value names a HAR capture mode.
func ValidHARCaptureMode(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	for _, mode := range HARCaptureModes {
		if normalized == mode {
			return true
		}
	}
	return false
}
