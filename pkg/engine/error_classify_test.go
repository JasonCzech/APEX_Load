package engine

import "testing"

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		message    string
		success    bool
		want       string
	}{
		{name: "success returns empty", statusCode: 200, success: true, want: ""},
		{name: "404 is http_4xx", statusCode: 404, want: ErrorClassHTTP4xx},
		{name: "429 is http_4xx", statusCode: 429, want: ErrorClassHTTP4xx},
		{name: "500 is http_5xx", statusCode: 500, want: ErrorClassHTTP5xx},
		{name: "503 is http_5xx", statusCode: 503, want: ErrorClassHTTP5xx},
		{name: "context deadline exceeded is timeout", statusCode: 0, message: `Get "http://x": context deadline exceeded`, want: ErrorClassTimeout},
		{name: "client timeout phrasing", statusCode: 0, message: "request timed out after 30s", want: ErrorClassTimeout},
		{name: "connection refused is connection", statusCode: 0, message: "dial tcp 10.0.0.1:80: connect: connection refused", want: ErrorClassConnection},
		{name: "EOF is connection", statusCode: 0, message: "unexpected EOF", want: ErrorClassConnection},
		{name: "no such host is connection", statusCode: 0, message: "dial tcp: lookup bad.host: no such host", want: ErrorClassConnection},
		{name: "assertion failure", statusCode: 200, message: "assertion failed: status expected 201 got 200", want: ErrorClassAssertion},
		{name: "validation failure", statusCode: 200, message: "response validation error", want: ErrorClassAssertion},
		{name: "unknown failure is other", statusCode: 0, message: "something weird happened", want: ErrorClassOther},
		{name: "status wins over message", statusCode: 502, message: "context deadline exceeded", want: ErrorClassHTTP5xx},
		{name: "browser resource limit", statusCode: 0, message: "browser resource limit (browser_memory): the browser context was closed to protect the generator", want: ErrorClassResourceLimit},
		{name: "refused browser context", statusCode: 0, message: "browser resource limit: measured browser and generator memory 900 MiB plus a new context would exceed 1000 MiB", want: ErrorClassResourceLimit},
		{name: "lost observer session", statusCode: 0, message: "session_lost: observer 2 (perf2@acme.test) was sent to sign in", want: ErrorClassSessionLost},
		{name: "appium element wait ran out", statusCode: 0, message: `timeout: no element matched accessibility id "Checkout" within 15s`, want: ErrorClassTimeout},
		{name: "appium text wait ran out", statusCode: 0, message: `timeout: element "Search" shows "Loading", not "results" within 15s`, want: ErrorClassTimeout},
		{name: "appium device session ended", statusCode: 0, message: "session_lost: the appium session ended: appium invalid session id: A session is either terminated or not started", want: ErrorClassSessionLost},
		{name: "appium other webdriver error", statusCode: 0, message: "appium unknown error: An unknown server-side error occurred", want: ErrorClassOther},
		{name: "lost session on a 401 sign-in page", statusCode: 401, message: "session_lost: observer 1 (perf1@acme.test) had its Aura session rejected (invalid_session)", want: ErrorClassSessionLost},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyError(tc.statusCode, tc.message, tc.success); got != tc.want {
				t.Fatalf("ClassifyError(%d, %q, %v) = %q, want %q", tc.statusCode, tc.message, tc.success, got, tc.want)
			}
		})
	}
}

// A device step that saw the app crash or stop responding is classed by the
// prefix the observer gives it, before any status code, and an ordinary
// message that only mentions a crash is not.
func TestCrashStepClassifiedAsAppCrash(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		message    string
		want       string
	}{
		{name: "crash from the device log", message: "app_crash: com.example.app crashed: android.app.RemoteServiceException$CrashedByAdbException: shell-induced crash", want: ErrorClassAppCrash},
		{name: "crash found before the step", message: "app_crash: com.example.app crashed: java.lang.IllegalStateException: boom (detected before the step began)", want: ErrorClassAppCrash},
		{name: "crash from the app state", message: `app_crash: com.example.app was not running after the step failed (app state 1); the device log is unavailable; the step's own error: timeout: no element matched accessibility id "Checkout" within 15s`, want: ErrorClassAppCrash},
		{name: "crash wins over a status", statusCode: 500, message: "app_crash: com.example.app crashed", want: ErrorClassAppCrash},
		{name: "not responding", message: "app_not_responding: com.example.app stopped responding: Input dispatching timed out", want: ErrorClassAppNotResponding},
		{name: "a crash mentioned later is not one", message: "assertion failed: expected app_crash: none", want: ErrorClassAssertion},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyError(tc.statusCode, tc.message, false); got != tc.want {
				t.Fatalf("ClassifyError(%d, %q) = %q, want %q", tc.statusCode, tc.message, got, tc.want)
			}
		})
	}
}
