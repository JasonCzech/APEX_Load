package engine

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// Error taxonomy classes. Kept in one place so the engine (single-pod) and the
// controller (distributed) classify identically and the dashboard can rely on a
// stable key set.
const (
	ErrorClassTimeout    = "timeout"
	ErrorClassConnection = "connection"
	ErrorClassHTTP4xx    = "http_4xx"
	ErrorClassHTTP5xx    = "http_5xx"
	ErrorClassAssertion  = "assertion"
	// ErrorClassResourceLimit is a session the generator refused or closed
	// to protect itself (browser memory or evidence budgets), not a target
	// failure.
	ErrorClassResourceLimit = "resource_limit"
	// ErrorClassSessionLost is an observer that lost its session during an
	// iteration: a browser observer sent to sign in or whose Aura session was
	// rejected, or a device observer whose Appium session ended.
	ErrorClassSessionLost = "session_lost"
	// ErrorClassAppCrash is a device step during or after which the app
	// under test crashed (a fatal exception in the device log, or the app
	// found not running after a failed step).
	ErrorClassAppCrash = "app_crash"
	// ErrorClassAppNotResponding is a device step during or after which the
	// app stopped responding (an Android ANR, or a freeze the iOS check
	// found).
	ErrorClassAppNotResponding = "app_not_responding"
	ErrorClassOther            = "other"
)

// IsErrorClass reports one of the taxonomy classes.
func IsErrorClass(class string) bool {
	switch class {
	case ErrorClassTimeout, ErrorClassConnection, ErrorClassHTTP4xx, ErrorClassHTTP5xx, ErrorClassAssertion, ErrorClassResourceLimit,
		ErrorClassSessionLost, ErrorClassAppCrash, ErrorClassAppNotResponding, ErrorClassOther:
		return true
	}
	return false
}

// ClassifyRowError is ClassifyError of an archived row. A device row that was
// exported and imported again has APEX's own reason in place of its full error,
// and exported is the class of that error, which the export wrote beside it: it
// counts there, and only there. Without it (an older export) the reason's own
// class does.
func ClassifyRowError(statusCode int, errorMessage, exported string, success bool) string {
	if !success && exported != "" && IsErrorClass(exported) && plainDeviceRowText(errorMessage) {
		return exported
	}
	return ClassifyError(statusCode, errorMessage, success)
}

// ClassifyError buckets a failed result into a taxonomy class for the error
// breakdown graph. A successful result returns "" (not an error). Apart from a
// lost observer session and a crashed or unresponsive device app, which the
// engine and the device observer name themselves, HTTP status codes are
// authoritative when present; otherwise the error message is inspected
// for transport-level (timeout/connection) and validation (assertion) signatures.
func ClassifyError(statusCode int, errorMessage string, success bool) string {
	if success {
		return ""
	}
	if class := plainDeviceErrorClass(errorMessage); class != "" {
		return class
	}
	msg := strings.ToLower(errorMessage)
	// The engine names a lost observer session itself, whatever status the
	// sign-in page's document carried.
	if strings.HasPrefix(msg, sessionLostPrefix) {
		return ErrorClassSessionLost
	}
	// The device observer names a crashed or unresponsive app itself, before
	// any status a failed command carried.
	switch {
	case strings.HasPrefix(msg, protocol.AppCrashPrefix):
		return ErrorClassAppCrash
	case strings.HasPrefix(msg, protocol.AppNotRespondingPrefix):
		return ErrorClassAppNotResponding
	}
	switch {
	case statusCode >= 500 && statusCode <= 599:
		return ErrorClassHTTP5xx
	case statusCode >= 400 && statusCode <= 499:
		return ErrorClassHTTP4xx
	}
	switch {
	case strings.HasPrefix(msg, "browser resource limit") ||
		strings.Contains(msg, "response capture memory budget") ||
		strings.Contains(msg, "decode memory budget"):
		return ErrorClassResourceLimit
	case containsAny(msg, "timeout", "timed out", "deadline exceeded"):
		return ErrorClassTimeout
	case containsAny(msg, "connection refused", "connection reset", "no such host", "broken pipe", "connection closed", "dial ", "eof"):
		return ErrorClassConnection
	case containsAny(msg, "assert", "validation", "expected "):
		return ErrorClassAssertion
	default:
		return ErrorClassOther
	}
}
