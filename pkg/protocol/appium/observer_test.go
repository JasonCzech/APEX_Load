package appium

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// A failed device step carries no HTTP status, so its class comes from its
// message: a wait that ran out is a timeout, and a session the server ended
// is session_lost and ends the iteration.
func TestAppiumFailureClasses(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	missing := run(t, device, protocol.Action{Name: "Missing", Type: "appium_tap", Target: "Checkout", Params: map[string]any{"timeout_ms": float64(300)}})
	if missing.Success || missing.StatusCode != 0 || !strings.HasPrefix(missing.ErrorMessage, "timeout: no element matched") || missing.LifecycleControl != nil {
		t.Fatalf("a missing element = %+v", missing)
	}
	wrongText := run(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "Search", Params: map[string]any{"text": "no match", "timeout_ms": float64(600)}})
	if wrongText.Success || wrongText.StatusCode != 0 || !strings.HasPrefix(wrongText.ErrorMessage, "timeout: element \"Search\" shows") {
		t.Fatalf("a wait for missing text = %+v", wrongText)
	}
	unknown := run(t, device, protocol.Action{Name: "Odd", Type: "appium_execute"})
	if unknown.Success || unknown.StatusCode != 0 || strings.HasPrefix(unknown.ErrorMessage, "timeout:") || strings.HasPrefix(unknown.ErrorMessage, protocol.SessionLostPrefix) {
		t.Fatalf("a bad step = %+v", unknown)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	lost := run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	if lost.Success || lost.StatusCode != 0 || !strings.HasPrefix(lost.ErrorMessage, protocol.SessionLostPrefix) ||
		!strings.Contains(lost.ErrorMessage, "invalid session id") ||
		lost.LifecycleControl == nil || !lost.LifecycleControl.EndIteration || !lost.LifecycleControl.Failed {
		t.Fatalf("a lost session = %+v", lost)
	}
}

// A lost session ends its iteration; the engine renews it before the next,
// and a step in between fails as session_lost, repeating what the server
// said, without reaching the server.
func TestAppiumReopensALostSessionAtTheNextIteration(t *testing.T) {
	fake := &fakeAppium{looks: 2}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	if device.SessionLost() {
		t.Fatal("a live session reported lost")
	}
	if err := device.RenewSession(context.Background()); err != nil || fake.sessions != 1 {
		t.Fatalf("renewing a live session: %v, sessions %d", err, fake.sessions)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	if result := run(t, device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search"}); result.Success || !strings.HasPrefix(result.ErrorMessage, protocol.SessionLostPrefix) {
		t.Fatalf("a tap on an ended session = %+v", result)
	}
	fake.mu.Lock()
	before := len(fake.commands)
	fake.mu.Unlock()
	after := run(t, device, protocol.Action{Name: "Teardown step", Type: "appium_screenshot"})
	if after.Success || !strings.HasPrefix(after.ErrorMessage, protocol.SessionLostPrefix) || !strings.HasSuffix(after.ErrorMessage, "A session is either terminated or not started") ||
		strings.Count(after.ErrorMessage, protocol.SessionLostPrefix) != 1 || after.LifecycleControl == nil || !after.LifecycleControl.EndIteration {
		t.Fatalf("a step after the loss = %+v", after)
	}
	fake.mu.Lock()
	sent := len(fake.commands) - before
	fake.mu.Unlock()
	if sent != 0 {
		t.Fatalf("a step after the loss sent %d commands", sent)
	}
	if !device.SessionLost() {
		t.Fatal("an ended session not reported lost")
	}
	if err := device.RenewSession(context.Background()); err != nil || fake.sessions != 2 || device.SessionLost() {
		t.Fatalf("reopen: %v, sessions %d", err, fake.sessions)
	}
	if result := run(t, device, protocol.Action{Name: "Go", Type: "appium_tap", Target: "Search"}); !result.Success {
		t.Fatalf("a tap on the new session = %+v", result)
	}
	if err := device.Teardown(context.Background()); err != nil || !fake.deleted {
		t.Fatalf("teardown: %v, deleted %v", err, fake.deleted)
	}
}

// A session that cannot be opened again reports each failure as session_lost
// and spaces the attempts: the next waits for the backoff, or for the end of
// the run, whichever comes first.
func TestAppiumSpacesFailedRenewals(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.ended = true
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	device.capabilities = map[string]any{"platformName": "Windows"}
	err = device.RenewSession(context.Background())
	if err == nil || !strings.HasPrefix(err.Error(), protocol.SessionLostPrefix+" could not reopen the appium session (attempt 1)") || !strings.Contains(err.Error(), "session not created") {
		t.Fatalf("reopen on a refusing server = %v", err)
	}
	if !device.SessionLost() {
		t.Fatal("a failed renewal must leave the session lost")
	}
	if wait := time.Until(device.nextRenewal); wait < 4*time.Second || wait > initialRenewalBackoff {
		t.Fatalf("next renewal in %s, want about %s", wait, initialRenewalBackoff)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := device.RenewSession(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > time.Second {
		t.Fatalf("a renewal during the backoff = %v after %s", err, time.Since(started))
	}
	fake.mu.Lock()
	sessions := fake.sessions
	fake.mu.Unlock()
	if sessions != 1 {
		t.Fatalf("a renewal during the backoff asked for a session: %d sessions", sessions)
	}
	device.nextRenewal = time.Time{}
	device.capabilities = map[string]any{"platformName": "iOS"}
	if err := device.RenewSession(context.Background()); err != nil || device.SessionLost() || device.renewFailures != 0 {
		t.Fatalf("renewal once the device is back: %v", err)
	}
}

func TestRenewalBackoffDoublesToItsCap(t *testing.T) {
	for failures, want := range map[int]time.Duration{1: 5 * time.Second, 2: 10 * time.Second, 3: 20 * time.Second, 5: 80 * time.Second, 6: 2 * time.Minute, 60: 2 * time.Minute} {
		if got := renewalBackoff(failures); got != want {
			t.Errorf("renewalBackoff(%d) = %s, want %s", failures, got, want)
		}
	}
}

// The capabilities the server answered with are kept: they name the device
// it actually allocated.
func TestAppiumSessionKeepsReturnedCapabilities(t *testing.T) {
	device, err := startAppium(t, &fakeAppium{}, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	if got := device.SessionCapabilities(); got["deviceName"] != "iPad (10th generation)" || got["platformName"] != "iOS" {
		t.Fatalf("session capabilities = %v", got)
	}
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A hub may not redirect a governed run to a host its policy does not allow,
// or off http(s).
func TestAppiumRefusesRedirectOutsideTargetPolicy(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect was followed to %s", r.URL)
	}))
	t.Cleanup(elsewhere.Close)
	target := strings.Replace(elsewhere.URL, "127.0.0.1", "localhost", 1)
	for _, location := range []string{target + "/session", "file:///etc/passwd"} {
		hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, location, http.StatusTemporaryRedirect)
		}))
		device := &Appium{}
		err := device.Init(context.Background(), map[string]any{
			"appium_server_url":            hub.URL,
			"appium_capabilities":          map[string]any{"platformName": "iOS"},
			protocol.TargetPolicyConfigKey: []string{"127.0.0.1"},
		})
		hub.Close()
		if err == nil {
			t.Fatalf("a redirect to %s was accepted", location)
		}
		if strings.HasPrefix(location, "file:") {
			if !strings.Contains(err.Error(), "redirected to a file URL") {
				t.Fatalf("a redirect off http: %v", err)
			}
		} else if !strings.Contains(err.Error(), `"localhost" is not allowed`) {
			t.Fatalf("a redirect outside the policy: %v", err)
		}
	}
}

// The redirect policy follows five redirects, not a sixth, and never moves
// from https to http, which would resend the hub's credentials in clear text.
func TestAppiumRedirectLimitAndDowngrade(t *testing.T) {
	check := redirectPolicy(nil)
	request := func(raw string) *http.Request {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: parsed}
	}
	var via []*http.Request
	for hop := 1; hop <= maxWebDriverRedirects; hop++ {
		via = append(via, request("http://hub.example.test/wd/hub"))
		if err := check(request("http://hub.example.test/wd/hub"), via); err != nil {
			t.Fatalf("redirect %d refused: %v", hop, err)
		}
	}
	via = append(via, request("http://hub.example.test/wd/hub"))
	if err := check(request("http://hub.example.test/wd/hub"), via); err == nil || !strings.Contains(err.Error(), "more than 5 times") {
		t.Fatalf("redirect %d = %v", len(via), err)
	}
	secure := []*http.Request{request("https://hub.example.test/wd/hub/session")}
	if err := check(request("http://hub.example.test/wd/hub/session"), secure); err == nil || !strings.Contains(err.Error(), "from https to http") {
		t.Fatalf("an https to http redirect = %v", err)
	}
	if err := check(request("https://hub2.example.test/wd/hub/session"), secure); err != nil {
		t.Fatalf("an https to https redirect: %v", err)
	}
}

// A session whose automation server died (a real UiAutomator2 crash) is lost
// although the server still holds it: renewal deletes it first, so a device
// cloud frees the device, and so does teardown when the run ends first.
func TestAppiumRenewsASessionWhoseAutomationServerDied(t *testing.T) {
	for _, renew := range []bool{true, false} {
		fake := &fakeAppium{}
		device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
		if err != nil {
			t.Fatal(err)
		}
		fake.mu.Lock()
		fake.crashed = true
		fake.mu.Unlock()
		crashed := run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
		if crashed.Success || !strings.HasPrefix(crashed.ErrorMessage, protocol.SessionLostPrefix) || !strings.Contains(crashed.ErrorMessage, "instrumentation process is not running") ||
			crashed.LifecycleControl == nil || !crashed.LifecycleControl.EndIteration || !device.SessionLost() {
			t.Fatalf("a step after the automation server died = %+v", crashed)
		}
		if renew {
			if err := device.RenewSession(context.Background()); err != nil || fake.sessions != 2 {
				t.Fatalf("renew: %v, sessions %d", err, fake.sessions)
			}
		} else if err := device.Teardown(context.Background()); err != nil {
			t.Fatalf("teardown: %v", err)
		}
		fake.mu.Lock()
		deleted := fake.deleted
		fake.mu.Unlock()
		if !deleted {
			t.Fatalf("renew=%v: the abandoned session was not deleted", renew)
		}
	}
}

// An abandoned session whose delete fails at renewal is kept and freed at
// teardown, with the session that replaced it.
func TestAppiumKeepsAnAbandonedSessionItCouldNotDelete(t *testing.T) {
	fake := &fakeAppium{}
	device, err := startAppium(t, fake, map[string]any{"platformName": "iOS"})
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.crashed, fake.deleteFails = true, 1
	fake.mu.Unlock()
	run(t, device, protocol.Action{Name: "Evidence", Type: "appium_screenshot"})
	if err := device.RenewSession(context.Background()); err != nil {
		t.Fatalf("renew: %v", err)
	}
	if len(device.abandoned) != 1 {
		t.Fatal("an abandoned session the server would not delete was forgotten")
	}
	fake.mu.Lock()
	fake.crashed = false
	fake.mu.Unlock()
	if err := device.Teardown(context.Background()); err != nil {
		t.Fatalf("teardown: %v", err)
	}
	fake.mu.Lock()
	deletes := fake.deletes
	fake.mu.Unlock()
	if deletes != 3 || len(device.abandoned) != 0 {
		t.Fatalf("deletes = %d (want the failed one, then the new and the abandoned session), abandoned %q", deletes, device.abandoned)
	}
}

// A text wait that runs out during a command still says what it waited for.
func TestAppiumTextWaitThatRunsOutMidCommandIsATimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			_, _ = w.Write([]byte(`{"value":{"sessionId":"s1","capabilities":{}}}`))
		case strings.HasSuffix(r.URL.Path, "/element"):
			_, _ = w.Write([]byte(`{"value":{"` + webdriverElementKey + `":"e1"}}`))
		case strings.HasSuffix(r.URL.Path, "/text"):
			select {
			case <-r.Context().Done():
			case <-time.After(400 * time.Millisecond):
			}
			_, _ = w.Write([]byte(`{"value":"Loading"}`))
		default:
			_, _ = w.Write([]byte(`{"value":null}`))
		}
	}))
	defer slow.Close()
	device := &Appium{}
	if err := device.Init(context.Background(), map[string]any{"appium_server_url": slow.URL, "appium_capabilities": map[string]any{"platformName": "iOS"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.freeWDAPort)
	result := run(t, device, protocol.Action{Name: "Results", Type: "appium_wait", Target: "results", Params: map[string]any{"text": "3 results", "timeout_ms": float64(700)}})
	if result.Success || !strings.HasPrefix(result.ErrorMessage, timeoutPrefix) || strings.Contains(result.ErrorMessage, "context deadline exceeded") && !strings.Contains(result.ErrorMessage, "could not be read") {
		t.Fatalf("a wait that ran out mid-command = %q", result.ErrorMessage)
	}
}
