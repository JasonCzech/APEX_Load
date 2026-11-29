package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// abortedRunCapture subscribes one Slack-format webhook to events on runner
// and returns what it receives.
func abortedRunCapture(t *testing.T, runner *TestRunner, events ...string) chan map[string]any {
	t.Helper()
	t.Setenv("APEXLOAD_ALLOW_PRIVATE_WEBHOOKS", "true")
	received := make(chan map[string]any, 16)
	hook := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		received <- payload
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(hook.Close)
	runner.notifier = newNotificationDispatcher(hook.Client())
	settings := NotificationsSettings{Webhooks: []NotificationWebhookSettings{{Enabled: true, URL: hook.URL, Format: notificationFormatSlack, Events: events}}}
	if err := validateNotificationsSettings(settings); err != nil {
		t.Fatalf("subscribing to %v: %v", events, err)
	}
	runner.notifications.Store(settings)
	return received
}

// slackPayloadText is every text field of a Slack payload, joined.
func slackPayloadText(payload map[string]any) string {
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func initializingRun(runner *TestRunner, id string) *ManagedTest {
	executionCtx, cancel := context.WithCancel(context.Background())
	test := &ManagedTest{ID: id, Name: id, Status: "INITIALIZING", executionCtx: executionCtx, cancel: cancel}
	runner.tests[test.ID] = test
	return test
}

// HA-18: a graceful shutdown aborts the runs it stops (here one that had not
// started; a fail-policy distributed run ends ABORTED the same way) and a
// webhook subscribed to test_aborted hears of it once, as the controller's.
func TestShutdownAbortSendsOneTestAbortedNotificationAsTheControllers(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.setExecutionBackend(&lifecycleTransitionBackend{})
	received := abortedRunCapture(t, runner, notificationEventTestAborted)
	test := initializingRun(runner, "shutdown-abort")

	runner.beginShutdown()
	if err := runner.stopActiveTests(context.Background()); err != nil {
		t.Fatalf("stopActiveTests: %v", err)
	}
	if test.Status != "ABORTED" {
		t.Fatalf("status = %s, want ABORTED", test.Status)
	}
	payload := slackPayloadText(expectNotification(t, received))
	for _, want := range []string{"Test Aborted", "shutdown-abort", "it was shut down while the run was active", "warning"} {
		if !strings.Contains(payload, want) {
			t.Errorf("notification lacks %q: %s", want, payload)
		}
	}
	// A second stop of the finished run, by the shutdown or a user, sends
	// nothing more.
	_ = runner.stopActiveTests(context.Background())
	_ = runner.StopTestAsActor(test.ID, testCreationActor{Type: "user", Subject: "ops@example.test"})
	expectNoNotification(t, received)
}

// A user's abort is a user's, once, and a webhook subscribed only to
// test_complete and test_failed (the subscriptions that existed before) is
// not sent it.
func TestUserAbortSendsOneTestAbortedNotificationAsAUsers(t *testing.T) {
	t.Run("subscribed to test_aborted", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.setExecutionBackend(&lifecycleTransitionBackend{})
		received := abortedRunCapture(t, runner, notificationEventTestAborted)
		test := initializingRun(runner, "user-abort")
		actor := testCreationActor{Type: "user", Subject: "ops@example.test", DisplayName: "Operator One"}
		if err := runner.StopTestAsActor(test.ID, actor); err != nil {
			t.Fatalf("stop: %v", err)
		}
		payload := slackPayloadText(expectNotification(t, received))
		if !strings.Contains(payload, "Aborted by a user") || strings.Contains(payload, "Operator One") || strings.Contains(payload, "ops@example.test") || strings.Contains(payload, "warning") {
			t.Errorf("user abort notification = %s; want it attributed to a user, without the operator's identity or a warning", payload)
		}
		// Double abort: the run is already terminal.
		_ = runner.StopTestAsActor(test.ID, actor)
		expectNoNotification(t, received)
	})
	t.Run("subscribed to test_complete and test_failed only", func(t *testing.T) {
		runner := NewTestRunner(1, NewHub(), nil)
		runner.setExecutionBackend(&lifecycleTransitionBackend{})
		received := abortedRunCapture(t, runner, "test_complete", "test_failed")
		test := initializingRun(runner, "user-abort-unsubscribed")
		if err := runner.StopTestAsActor(test.ID, testCreationActor{Type: "user", Subject: "ops@example.test"}); err != nil {
			t.Fatalf("stop: %v", err)
		}
		expectNoNotification(t, received)
	})
}

// A webhook with no event filter gets every event: it received test_aborted
// before HA-18 and still does, now with who aborted the run.
func TestUnfilteredWebhookStillReceivesTestAborted(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.setExecutionBackend(&lifecycleTransitionBackend{})
	received := abortedRunCapture(t, runner)
	test := initializingRun(runner, "unfiltered-abort")
	if err := runner.StopTest(test.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if payload := slackPayloadText(expectNotification(t, received)); !strings.Contains(payload, "Aborted by the controller") {
		t.Errorf("an abort with no actor = %s, want it attributed to the controller", payload)
	}
}

func TestTestAbortOriginPrecedence(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	user := testCreationActor{Type: "user", Subject: "ops@example.test"}
	for _, tc := range []struct {
		name  string
		setup func(test *ManagedTest)
		want  string
	}{
		{"nothing recorded", func(*ManagedTest) {}, testAbortOriginController},
		{"user stop", func(test *ManagedTest) { runner.noteTestAbortOriginLocked(test, user) }, testAbortOriginUser},
		{"automatic stop", func(test *ManagedTest) { runner.noteTestAbortOriginLocked(test, testCreationActor{}) }, testAbortOriginController},
		{"failover finished a stop", func(test *ManagedTest) { noteFailoverAbortOriginLocked(test) }, testAbortOriginControllerFailover},
		// A user stop recorded durably (stopped_by) survives the failover
		// that finished it: the successor's note does not override it.
		{"failover finished a user's stop", func(test *ManagedTest) {
			test.StoppedBySubject = "ops@example.test"
			noteFailoverAbortOriginLocked(test)
		}, testAbortOriginUser},
		// The first stop decides: a shutdown's stop of a run a user already
		// stopped, or a failover's note after a shutdown's stop, changes
		// nothing.
		{"user then shutdown", func(test *ManagedTest) {
			runner.noteTestAbortOriginLocked(test, user)
			runner.shuttingDown = true
			runner.noteTestAbortOriginLocked(test, testCreationActor{})
			runner.shuttingDown = false
		}, testAbortOriginUser},
		{"shutdown then failover", func(test *ManagedTest) {
			runner.shuttingDown = true
			runner.noteTestAbortOriginLocked(test, testCreationActor{})
			runner.shuttingDown = false
			noteFailoverAbortOriginLocked(test)
		}, testAbortOriginControllerShutdown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			test := &ManagedTest{ID: "run"}
			tc.setup(test)
			// The broadcast passes a field copy of the run.
			if got := testAbortOrigin(cloneManagedTestFieldsLocked(test)); got != tc.want {
				t.Fatalf("origin = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTestAbortedNotificationPayloads(t *testing.T) {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	event := func(origin string) NotificationEvent {
		e := NotificationEvent{Type: notificationEventTestAborted, TestID: "run", TestName: "Run", Status: "ABORTED", Timestamp: at}
		applyTestAbortedNotificationDetail(&e, &ManagedTest{ID: "run", abortOrigin: origin})
		return e
	}
	for origin, wantKind := range map[string]string{
		testAbortOriginUser:               "CUSTOM_INFO",
		testAbortOriginControllerShutdown: "CUSTOM_ALERT",
		testAbortOriginControllerFailover: "CUSTOM_ALERT",
		testAbortOriginController:         "CUSTOM_ALERT",
	} {
		e := event(origin)
		if !slices.Contains(e.Conditions, "aborted_by="+origin) || e.Summary == "" {
			t.Errorf("%s: event = %+v", origin, e)
		}
		if kind := buildDynatraceNotificationPayload(NotificationWebhookSettings{}, e)["eventType"]; kind != wantKind {
			t.Errorf("%s: Dynatrace event type = %v, want %s", origin, kind, wantKind)
		}
		if tags := fmt.Sprint(buildGrafanaNotificationPayload(e)["tags"]); !strings.Contains(tags, "aborted_by:"+origin) {
			t.Errorf("%s: Grafana tags = %s", origin, tags)
		}
		if cloud := buildCloudEventNotificationPayload(NotificationWebhookSettings{}, e); cloud.Type != "com.apexload.test.aborted.v1" || !slices.Contains(cloud.Data.Event.Conditions, "aborted_by="+origin) {
			t.Errorf("%s: CloudEvent = %s %+v", origin, cloud.Type, cloud.Data.Event)
		}
	}
}

// The dashboard's webhook event picker offers exactly the events the server
// accepts, so a new one (test_aborted) cannot be left out of either.
func TestDashboardNotificationEventPickerMatchesSupportedEvents(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "dashboard", "src", "components", "SettingsPage.tsx"))
	if err != nil {
		t.Skipf("dashboard source not available: %v", err)
	}
	block := regexp.MustCompile(`(?s)const NOTIFICATION_EVENTS = \[(.*?)\] as const`).FindSubmatch(source)
	if block == nil {
		t.Fatal("NOTIFICATION_EVENTS not found in SettingsPage.tsx")
	}
	var dashboard []string
	for _, match := range regexp.MustCompile(`'([a-z_]+)'`).FindAllSubmatch(block[1], -1) {
		dashboard = append(dashboard, string(match[1]))
	}
	var server []string
	for event := range supportedNotificationEvents {
		server = append(server, event)
	}
	slices.Sort(dashboard)
	slices.Sort(server)
	if !slices.Equal(dashboard, server) {
		t.Fatalf("dashboard events %v, server events %v", dashboard, server)
	}
}
