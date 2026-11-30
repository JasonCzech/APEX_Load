package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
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

// HA-18 (review): the failover origin was noted when Phase A bound the
// ABORTED outcome, so a run whose stop proof then failed, held as
// interrupted and ended by a controller stop, was still reported as the
// failover's ("first origin wins"). It is now noted only when the outcome is
// applied.
func TestFailoverAbortOriginIsNotedOnlyWhenTheOutcomeIsApplied(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	newRun := func(t *testing.T, id string) (*TestRunner, *ManagedTest, *scriptedTestPersistence, chan map[string]any) {
		t.Helper()
		runner := NewTestRunner(1, NewHub(), base)
		t.Cleanup(runner.beginShutdown)
		received := abortedRunCapture(t, runner, notificationEventTestAborted)
		test := &ManagedTest{ID: id, Name: id, Status: "STOPPING", CreatedAt: time.Now().UTC().Truncate(time.Microsecond)}
		if err := base.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.Name, Status: test.Status, StartTime: test.CreatedAt}); err != nil {
			t.Fatal(err)
		}
		runner.tests[test.ID] = test
		store := &scriptedTestPersistence{testPersistence: base, err: errors.New("temporary database outage")}
		runner.testStore = store
		return runner, test, store, received
	}
	backend := newDistributedExecutionBackend(nil, 100*time.Millisecond, nil)
	origin := func(runner *TestRunner, test *ManagedTest) string {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		return test.abortOrigin
	}

	t.Run("applied", func(t *testing.T) {
		runner, test, _, received := newRun(t, "failover-abort-applied")
		if err := runner.completeAdoptedRunAfterStopProof(backend, test, "ABORTED", "confirmed stop"); err != nil {
			t.Fatal(err)
		}
		if payload := slackPayloadText(expectNotification(t, received)); !strings.Contains(payload, "after a controller failover") {
			t.Errorf("an applied failover abort = %s, want it attributed to the failover", payload)
		}
		expectNoNotification(t, received)
	})

	t.Run("applied, terminal write retried", func(t *testing.T) {
		// The completion retry applies the same outcome: still the failover's.
		runner, test, store, received := newRun(t, "failover-abort-retried")
		store.failUpdateCall = failCalls(1, durableTransitionAttempts)
		_ = runner.completeAdoptedRunAfterStopProof(backend, test, "ABORTED", "confirmed stop")
		if payload := slackPayloadText(expectNotification(t, received)); !strings.Contains(payload, "after a controller failover") {
			t.Errorf("a retried failover abort = %s, want it attributed to the failover", payload)
		}
	})

	t.Run("bound, held, then ended by a controller stop", func(t *testing.T) {
		runner, test, _, received := newRun(t, "failover-abort-held")
		var token [generatorrpc.RunSupervisionTokenSize]byte
		runner.bindRunAdoptionOutcome(backend, test, nil, nil, nil, nil, 2, 1, "controller-b/epoch-2", token, nil, nil, "ABORTED", "operator stop in flight")
		runner.mu.RLock()
		bound := test.adoptedResume != nil && test.adoptedResume.finishStatus == "ABORTED"
		runner.mu.RUnlock()
		if !bound {
			t.Fatal("Phase A did not bind the ABORTED outcome")
		}
		if got := origin(runner, test); got != "" {
			t.Fatalf("origin after Phase A bound the outcome = %q, want none until it is applied", got)
		}
		// Stop proof failed and the run was held; a stop this controller
		// makes itself, with no actor, ends it.
		runner.mu.Lock()
		runner.noteTestAbortOriginLocked(test, testCreationActor{})
		runner.mu.Unlock()
		if err := runner.completeTestRun(test, "ABORTED", time.Now().UTC(), "stopped", nil); err != nil {
			t.Fatal(err)
		}
		if payload := slackPayloadText(expectNotification(t, received)); !strings.Contains(payload, "aborted_by=controller\"") || strings.Contains(payload, "aborted_by=controller_failover") {
			t.Errorf("a held run ended by a controller stop = %s, want aborted_by=controller", payload)
		}
	})
}

// stagedPlanRun is a plan's staged run, QUEUED, owned by materialization key.
func stagedPlanRun(t *testing.T, runner *TestRunner, store *storage.SQLiteStore, id string, cached bool) {
	t.Helper()
	created := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: "QUEUED", StartTime: created, MaterializationKey: "plan-key-" + id, Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	if cached {
		runner.tests[id] = &ManagedTest{ID: id, Name: id, Status: "QUEUED", CreatedAt: created, MaterializationKey: "plan-key-" + id}
	}
}

// HA-18 (review): a plan's staged run that Stop plan ended ABORTED before it
// started sent no test_aborted. It sends one, as the user's when a user
// stopped the plan and the controller's otherwise, and a repeated end sends
// nothing more.
func TestStagedPlanRunAbortedByStopPlanSendsOneTestAborted(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	runner := NewTestRunner(1, NewHub(), store)
	t.Cleanup(runner.beginShutdown)
	received := abortedRunCapture(t, runner, notificationEventTestAborted)

	for _, tc := range []struct {
		name, id, stopDetail, want string
		cached                     bool
	}{
		{"a user stopped the plan", "staged-user", executionPlanRunStopDetail + " by Operator One", "Aborted by a user", true},
		{"the plan was stopped without an actor", "staged-controller", executionPlanRunStopDetail, "Aborted by the controller", true},
		{"a recovered entry with no cached run", "staged-recovered", executionPlanRunStopDetail + " by Operator One", "Aborted by a user", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stagedPlanRun(t, runner, store, tc.id, tc.cached)
			if err := runner.abortExecutionPlanStagedTestWithTerm(tc.id, tc.stopDetail, executionLeaseTerm{}, "plan-key-"+tc.id); err != nil {
				t.Fatalf("abort staged run: %v", err)
			}
			payload := slackPayloadText(expectNotification(t, received))
			if !strings.Contains(payload, tc.want) || !strings.Contains(payload, tc.id) || strings.Contains(payload, "Operator One") {
				t.Errorf("notification = %s, want %q for %s without the operator's name", payload, tc.want, tc.id)
			}
			if record, err := store.GetTest(tc.id); err != nil || record.Status != "ABORTED" || record.Error != executionPlanStagedRunStoppedDetail {
				t.Fatalf("staged run row = %+v, %v", record, err)
			}
			// A repeated end (a retried plan advance) sends nothing more.
			if err := runner.abortExecutionPlanStagedTestWithTerm(tc.id, tc.stopDetail, executionLeaseTerm{}, "plan-key-"+tc.id); err != nil {
				t.Fatalf("repeated abort: %v", err)
			}
			expectNoNotification(t, received)
		})
	}

	// A staged run that failed to materialize ends FAILED and sends no
	// test_aborted.
	stagedPlanRun(t, runner, store, "staged-failed", true)
	if err := runner.failExecutionPlanStagedTestWithTerm("staged-failed", "materialization failed", executionLeaseTerm{}, "plan-key-staged-failed"); err != nil {
		t.Fatal(err)
	}
	expectNoNotification(t, received)
}

// stagedAbortReadFaults is a store whose GetTest calls can fail or run a hook,
// numbered from 1.
type stagedAbortReadFaults struct {
	*storage.SQLiteStore
	mu     sync.Mutex
	calls  int
	fail   map[int]bool
	before map[int]func()
}

func (s *stagedAbortReadFaults) GetTest(id string) (*storage.TestRecord, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	if hook := s.before[call]; hook != nil {
		hook()
	}
	if s.fail[call] {
		return nil, errors.New("temporary database outage")
	}
	return s.SQLiteStore.GetTest(id)
}

// HA-18 (review): whether a staged abort sends test_aborted came from a read
// before the write, so a repeated abort whose read failed, or two aborts that
// both read before either committed, sent it twice; and a failed read after
// the commit, or a term lost between the commit and the send, sent nothing.
// The store's write now says which call ended the run, and that call sends it
// once its write committed.
func TestStagedPlanRunAbortNotificationComesFromTheWrite(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	runner := NewTestRunner(1, NewHub(), store)
	t.Cleanup(runner.beginShutdown)
	received := abortedRunCapture(t, runner, notificationEventTestAborted)
	stopDetail := executionPlanRunStopDetail + " by Operator One"
	abort := func(id string) error {
		return runner.abortExecutionPlanStagedTestWithTerm(id, stopDetail, executionLeaseTerm{}, "plan-key-"+id)
	}
	expectAborted := func(t *testing.T, id string) {
		t.Helper()
		payload := slackPayloadText(expectNotification(t, received))
		if !strings.Contains(payload, id) || !strings.Contains(payload, "Aborted by a user") || strings.Contains(payload, "Operator One") {
			t.Fatalf("notification = %s, want %s aborted by a user, without the operator's name", payload, id)
		}
	}

	t.Run("a repeated abort whose read before the write fails", func(t *testing.T) {
		runner.testStore = store
		stagedPlanRun(t, runner, store, "staged-repeat-read-fails", false)
		if err := abort("staged-repeat-read-fails"); err != nil {
			t.Fatal(err)
		}
		expectAborted(t, "staged-repeat-read-fails")
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, fail: map[int]bool{1: true}}
		if err := abort("staged-repeat-read-fails"); err != nil {
			t.Fatalf("repeated abort: %v", err)
		}
		expectNoNotification(t, received)
	})

	t.Run("two aborts that both read before either writes", func(t *testing.T) {
		stagedPlanRun(t, runner, store, "staged-concurrent", false)
		var both sync.WaitGroup
		both.Add(2)
		meet := func() { both.Done(); both.Wait() }
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, before: map[int]func(){1: meet, 2: meet}}
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- abort("staged-concurrent") }()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent abort: %v", err)
			}
		}
		expectAborted(t, "staged-concurrent")
		expectNoNotification(t, received)
	})

	t.Run("the read after the commit fails", func(t *testing.T) {
		stagedPlanRun(t, runner, store, "staged-reread-fails", false)
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, fail: map[int]bool{2: true}}
		if err := abort("staged-reread-fails"); err == nil {
			t.Fatal("the failed read after the commit was not reported")
		}
		expectAborted(t, "staged-reread-fails")
		// The plan advance retries the end: the run is already ended, and
		// nothing more is sent.
		runner.testStore = store
		if err := abort("staged-reread-fails"); err != nil {
			t.Fatalf("retried abort: %v", err)
		}
		expectNoNotification(t, received)
	})

	// Review round 5: a return after the commit that skipped the tr.mu
	// section left the cached run QUEUED and unmarked, so a user's StopTest
	// took its pre-start branch, overwrote the ended row and sent a second
	// test_aborted.
	t.Run("a user stop after the reread fails", func(t *testing.T) {
		const id = "staged-reread-then-stop"
		stagedPlanRun(t, runner, store, id, true)
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, fail: map[int]bool{2: true}}
		if err := abort(id); err == nil {
			t.Fatal("the failed read after the commit was not reported")
		}
		expectAborted(t, id)
		runner.testStore = store
		if err := runner.StopTest(id); err != nil {
			t.Fatalf("user stop after the staged abort: %v", err)
		}
		expectNoNotification(t, received)
	})

	t.Run("both reads fail: the cached run names it", func(t *testing.T) {
		stagedPlanRun(t, runner, store, "staged-reads-fail", true)
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, fail: map[int]bool{1: true, 2: true}}
		if err := abort("staged-reads-fail"); err == nil {
			t.Fatal("the failed read after the commit was not reported")
		}
		expectAborted(t, "staged-reads-fail")
	})

	// Review rounds 3 and 4: a user's StopTest that runs between this call's
	// committed write and its tr.mu section ends the cached run and sends its
	// own test_aborted; this call must not send a second one. A cached run
	// that is merely terminal (a full reload copied this call's committed
	// ABORTED, or a repeated abort that changed nothing refreshed the cache)
	// must not suppress this call's notification.
	t.Run("a user stop between the commit and the lock", func(t *testing.T) {
		const id = "staged-user-stop-race"
		stagedPlanRun(t, runner, store, id, true)
		userStop := func() {
			// What StopTest's pre-start branch does under tr.mu, then its
			// send after unlocking.
			runner.mu.Lock()
			test := runner.tests[id]
			test.Status = "ABORTED"
			test.abortOrigin = testAbortOriginUser
			test.abortNotified = true
			snapshot := cloneManagedTestFieldsLocked(test)
			runner.mu.Unlock()
			runner.broadcastEvent(notificationEventTestAborted, snapshot)
		}
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, before: map[int]func(){2: userStop}}
		if err := abort(id); err != nil {
			t.Fatalf("abort racing a user stop: %v", err)
		}
		expectAborted(t, id)
		expectNoNotification(t, received)
	})

	t.Run("a reload copies the committed ABORTED before the lock", func(t *testing.T) {
		const id = "staged-reload-race"
		stagedPlanRun(t, runner, store, id, true)
		reload := func() {
			runner.mu.Lock()
			runner.tests[id].Status = "ABORTED"
			runner.mu.Unlock()
		}
		runner.testStore = &stagedAbortReadFaults{SQLiteStore: store, before: map[int]func(){2: reload}}
		if err := abort(id); err != nil {
			t.Fatalf("abort racing a reload: %v", err)
		}
		expectAborted(t, id)
		expectNoNotification(t, received)
	})
	runner.testStore = store

	t.Run("the term is lost between the commit and the send", func(t *testing.T) {
		termStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "term.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = termStore.Close() })
		leadership := newExecutionLeadership(termStore, "staged-abort-term")
		leadership.tick()
		if !leadership.IsAdmitted() {
			t.Fatal("leadership acquisition was not admitted")
		}
		termRunner := NewTestRunner(1, NewHub(), termStore, WithExecutionLeadership(leadership))
		t.Cleanup(termRunner.beginShutdown)
		termReceived := abortedRunCapture(t, termRunner, notificationEventTestAborted)
		term, err := termRunner.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		const id = "staged-term-lost"
		stagedPlanRun(t, termRunner, termStore, id, true)
		termRunner.testStore = &stagedAbortReadFaults{SQLiteStore: termStore, before: map[int]func(){2: leadership.relinquish}}
		if err := termRunner.abortExecutionPlanStagedTestWithTerm(id, stopDetail, term, "plan-key-"+id); !errors.Is(err, errNotExecutionLeader) {
			t.Fatalf("abort across a term loss = %v, want errNotExecutionLeader", err)
		}
		if record, err := termStore.GetTest(id); err != nil || record.Status != "ABORTED" {
			t.Fatalf("staged run row = %+v, %v; want ABORTED by the committed write", record, err)
		}
		if payload := slackPayloadText(expectNotification(t, termReceived)); !strings.Contains(payload, id) || !strings.Contains(payload, "Aborted by a user") {
			t.Fatalf("notification = %s, want the committed abort's", payload)
		}
		expectNoNotification(t, termReceived)
	})
}

// HA-18 (review): the recovered-entry event copied the row's stopped_by,
// which a staged end never sets. It carries none: who stopped the plan comes
// from the plan's stop detail as the abort origin, and the operator's
// identity is never sent.
func TestStagedPlanRunAbortedEventCarriesTheOriginNotTheOperator(t *testing.T) {
	record := &storage.TestRecord{ID: "staged", ProjectID: "p", Name: "Staged", StoppedBySubject: "ops@example.test"}
	for _, origin := range []string{testAbortOriginUser, testAbortOriginController} {
		event := executionPlanStagedRunAbortedEvent(record, origin)
		if event.StoppedBySubject != "" || event.StoppedByDisplayName != "" {
			t.Errorf("%s: event carries the operator %q", origin, event.StoppedBySubject)
		}
		if got := testAbortOrigin(event); got != origin || event.ID != "staged" || event.ProjectID != "p" || event.Name != "Staged" || event.Status != "ABORTED" {
			t.Errorf("%s: event = %+v, origin %q", origin, event, got)
		}
	}
}
