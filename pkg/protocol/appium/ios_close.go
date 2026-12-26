package appium

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Closing a frozen app of an XCUITest session (ios_freeze.go). mobile:
// terminateApp waits in XCTest behind every look the app did not answer, for
// about a minute each. So the app is killed first, which goes past XCTest.
// Where the kill fails, XCTest gives the close up after 90 s, but
// WebDriverAgent answers true all the same and takes the app for ended while
// it still runs. Opening the app then would hold the session for minutes.

// closeTimes bound one kill command and mobile: terminateApp, together within
// frozenCloseTimeout. givenUp is how long a close may take and be believed.
type closeTimes struct{ kill, terminate, givenUp time.Duration }

var frozenCloseTimes = closeTimes{kill: 20 * time.Second, terminate: 110 * time.Second, givenUp: 85 * time.Second}

// closeDoubtLimit ends the doubt about a close that XCTest gave up: the app
// ends once XCTest is through (under 4 minutes in the lab), and when the
// device's log cannot be read, or no longer holds that, nothing else shows it.
const closeDoubtLimit = 5 * time.Minute

var errNotClosed = errors.New("the frozen app could not be closed; a later cold launch tries again")

// closeInDoubt reports a close that XCTest gave up, while nothing showed that
// the app ended.
func (s *iosApp) closeInDoubt() bool {
	return !s.givenUpAt.IsZero() && time.Since(s.givenUpAt) < closeDoubtLimit
}

// closeFrozenApp closes the frozen app s (closesFrozenApp). Without an error
// its process ended.
func (a *Appium) closeFrozenApp(ctx context.Context, s *iosApp) error {
	times := a.freeze.closeTimes
	killed := a.killFrozenApp(ctx, s.name, times.kill)
	if killed {
		// An iPad answers before the process is gone, and XCTest would wait
		// for one that it still sees running.
		_, _ = a.waitAppState(ctx, s.name, func(state int) bool { return state == appStateNotRunning })
	} else if a.tearingDown {
		// All teardown steps together have half a minute, so only an app that
		// ended already goes on to terminateApp, which then answers at once.
		if state, err := a.launchState(ctx, s.name); err != nil || state != appStateNotRunning || s.closeInDoubt() {
			return errNotClosed
		}
	}
	// Also after a kill: WebDriverAgent then no longer expects the app to run.
	closeCtx, cancel := context.WithTimeout(ctx, times.terminate)
	defer cancel()
	var closed any
	sent := time.Now()
	err := a.driver.execute(closeCtx, a.session, "mobile: terminateApp", appArgs(s.name), &closed)
	switch {
	case time.Since(sent) >= times.givenUp || errors.Is(err, context.DeadlineExceeded):
		s.givenUpAt = time.Now()
		return errNotClosed
	case err != nil:
		return err
	case !killed && closed != true && s.closeInDoubt():
		// WebDriverAgent did nothing. The log may show the end (takeOwnExit).
		if _, _ = a.readHostLog(ctx); s.closeInDoubt() {
			return errNotClosed
		}
	}
	s.pid, s.frozenAt, s.givenUpAt, s.leftAt = 0, time.Time{}, time.Time{}, time.Time{}
	return nil
}

// killFrozenApp kills the app without XCTest: with mobile: killApp, or on a
// simulator, which refuses that, with simctl. Both also fail for an app that
// does not run.
func (a *Appium) killFrozenApp(ctx context.Context, app string, limit time.Duration) bool {
	send := func(script string, args map[string]any, answer any) error {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return a.driver.execute(ctx, a.session, script, []any{args}, answer)
	}
	var killed any
	var refused *webdriverError
	err := send("mobile: killApp", map[string]any{"bundleId": app}, &killed)
	if errors.As(err, &refused) && strings.Contains(refused.message, "only be performed on a real device") {
		return send("mobile: simctl", map[string]any{"command": "terminate", "args": []string{app}, "timeout": limit.Milliseconds()}, nil) == nil
	}
	return err == nil && killed == true
}

// takeOwnExit takes the end of the frozen app that a step closed out of a log
// just read: however late it is logged, it is the reason of no stop.
func (a *Appium) takeOwnExit(entries []logEntry) {
	pid := ">:" + strconv.Itoa(a.freeze.closedPID)
	for i, entry := range entries {
		if strings.Contains(entry.Message, exitWords) && (namesProcess(entry.Message, pid+"]") || namesProcess(entry.Message, pid+"(")) {
			entries[i].Message = ""
			for _, s := range []*iosApp{&a.ios, &a.freeze.behind} {
				if s.pid == a.freeze.closedPID {
					s.givenUpAt = time.Time{}
				}
			}
		}
	}
}

// namesProcess reports a process id (in end) of an app's own name, not one
// that stands inside another process's: a helper's entry names its app with
// the app's pid, and its end is not the app's (insideIdentity).
func namesProcess(message, end string) bool {
	for from := 0; ; {
		at := strings.Index(message[from:], end)
		if at < 0 {
			return false
		}
		at += from
		from = at + len(end)
		if name := strings.LastIndex(message[:at], "app<"); name < 0 || !insideIdentity(message[:name]) {
			return true
		}
	}
}
