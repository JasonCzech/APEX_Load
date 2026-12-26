package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// deviceAppQueue is a leading controller whose device scripts need an upload
// before their shakeout; runs that start go to a backend spy.
type deviceAppQueue struct {
	runner     *TestRunner
	store      *storage.SQLiteStore
	leadership *executionLeadership
	backend    *executionBackendSpy
	cloud      *fakeDeviceCloud
	faults     *deviceAppQueueFaults
	// scheduler holds the sweep's lease, so every sweep is its.
	scheduler *scenarioScheduler
	mu        sync.Mutex
	// shakeoutErr is what every shakeout ends with.
	shakeoutErr error
	shakeouts   []string
}

// deviceAppQueueFaults is a store that is away for some calls.
type deviceAppQueueFaults struct {
	SQLiteStore *storage.SQLiteStore
	// occurrences fails the reads of a run's occurrence while it is set;
	// saves counts the next saves of a run's groups that fail.
	occurrences atomic.Bool
	saves       atomic.Int32
	// start, when set, answers for the commit that starts a run.
	start atomic.Pointer[func() error]
	// getRead and listRead, when set, hold the next read of a run, or of all
	// runs, once its rows were read.
	getRead, listRead atomic.Pointer[func()]
}

func (s *deviceAppQueueFaults) GetTest(id string) (*storage.TestRecord, error) {
	record, err := s.SQLiteStore.GetTest(id)
	if hold := s.getRead.Swap(nil); hold != nil {
		(*hold)()
	}
	return record, err
}

func (s *deviceAppQueueFaults) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	records, err := s.SQLiteStore.ListTests(projectID, folderID)
	if hold := s.listRead.Swap(nil); hold != nil {
		(*hold)()
	}
	return records, err
}

func (s *deviceAppQueueFaults) SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test *storage.TestRecord, leaseName, leaseOwnerID, deploymentLease, deploymentOwner, deploymentToken string) (bool, error) {
	if start := s.start.Load(); start != nil {
		return true, (*start)()
	}
	return s.SQLiteStore.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(test, leaseName, leaseOwnerID, deploymentLease, deploymentOwner, deploymentToken)
}

func (s *deviceAppQueueFaults) GetScenarioScheduleOccurrenceByTestID(testID string) (*storage.ScenarioScheduleOccurrence, error) {
	if s.occurrences.Load() {
		return nil, errors.New("the store is away")
	}
	return s.SQLiteStore.GetScenarioScheduleOccurrenceByTestID(testID)
}

func (s *deviceAppQueueFaults) UpdateTestVUserScaleIfLeaseHeld(update storage.TestVUserScaleUpdate, leaseName, leaseOwnerID string) (bool, error) {
	if s.saves.Load() > 0 {
		s.saves.Add(-1)
		return false, errors.New("the store is away")
	}
	return s.SQLiteStore.UpdateTestVUserScaleIfLeaseHeld(update, leaseName, leaseOwnerID)
}

func newDeviceAppQueue(t *testing.T, cloud *fakeDeviceCloud) *deviceAppQueue {
	t.Helper()
	useFakeDeviceCloud(t, cloud)
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	faults := &deviceAppQueueFaults{SQLiteStore: store}
	q := &deviceAppQueue{store: store, faults: faults, cloud: cloud, leadership: newExecutionLeadership(sqliteOverlay(faults), "device-app-queue"), backend: &executionBackendSpy{called: make(chan string, 8)}}
	q.runner = NewTestRunner(8, NewHub(), sqliteOverlay(faults), WithExecutionLeadership(q.leadership), WithExecutionBackend(q.backend))
	q.leadership.tick()
	if !q.leadership.IsAdmitted() {
		t.Fatal("no execution term")
	}
	shakeout := runGroupShakeout
	runGroupShakeout = func(_ context.Context, _ string, script *dsl.Script, _ string, _ engine.SecretResolver) ([]string, error) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.shakeouts = append(q.shakeouts, script.Config.Appium.App.Ref)
		return nil, q.shakeoutErr
	}
	t.Cleanup(func() {
		q.runner.beginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := q.runner.waitPromotePendingReruns(ctx); err != nil {
			t.Errorf("an app upload outlived the controller: %v", err)
		}
		q.leadership.relinquish()
		runGroupShakeout = shakeout
	})
	return q
}

func (q *deviceAppQueue) create(t *testing.T, name string, script *dsl.Script, shakeout bool) *ManagedTest {
	t.Helper()
	q.runner.StoreScript(script)
	created, err := q.runner.CreateTest(CreateTestRequest{Name: name, ProjectID: storage.DefaultProjectID, Duration: "30s", ScriptID: script.ID, VUsers: 1, ScriptShakeout: shakeout})
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func (q *deviceAppQueue) deviceRun(t *testing.T, name string) *ManagedTest {
	t.Helper()
	return q.create(t, name, deviceAppScript(name+"-script", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build of "+name)}), true)
}

// scheduledRun sweeps a due schedule of a device scenario and returns the
// schedule's and the run's ids.
func (q *deviceAppQueue) scheduledRun(t *testing.T) (scheduleID, testID string) {
	t.Helper()
	return q.scheduledScript(t, deviceAppScript("scheduled-shop", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "the nightly build")}), true)
}

func (q *deviceAppQueue) scheduledScript(t *testing.T, script *dsl.Script, shakeout bool) (scheduleID, testID string) {
	t.Helper()
	q.runner.StoreScript(script)
	scenario, err := q.runner.StoreScenario(CreateScenarioRequest{Name: "Nightly", Duration: "1m", ScriptShakeout: shakeout, Groups: []CreateGroupEntry{{Name: "phones", ScriptID: script.ID, VUsers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	schedule := saveDueScenarioScheduleForStartRegression(t, q.runner, scenario, "nightly", time.Now().UTC().Truncate(time.Minute))
	q.sweep(t, *schedule.NextRunAt)
	occurrence, err := q.store.LatestScenarioScheduleOccurrence(schedule.ID)
	if err != nil || occurrence == nil || occurrence.TestID == "" {
		t.Fatalf("occurrence = %+v, %v", occurrence, err)
	}
	return schedule.ID, occurrence.TestID
}

func (q *deviceAppQueue) sweep(t *testing.T, at time.Time) {
	t.Helper()
	if q.scheduler == nil {
		q.scheduler = newScenarioScheduler(q.runner)
	}
	q.scheduler.now = func() time.Time { return at }
	if err := q.scheduler.RunDueSchedules(); err != nil {
		t.Fatalf("sweep: %v", err)
	}
}

// onSchedule is what the calendar and the schedule say of a run.
func (q *deviceAppQueue) onSchedule(t *testing.T, scheduleID, testID string) (*storage.ScenarioScheduleOccurrence, *storage.ScenarioSchedule) {
	t.Helper()
	occurrence, err := q.store.GetScenarioScheduleOccurrenceByTestID(testID)
	if err != nil || occurrence == nil {
		t.Fatalf("occurrence = %+v, %v", occurrence, err)
	}
	schedule, err := q.store.GetScenarioSchedule(scheduleID)
	if err != nil || schedule == nil {
		t.Fatalf("schedule = %+v, %v", schedule, err)
	}
	return occurrence, schedule
}

func (q *deviceAppQueue) wantReviewOnSchedule(t *testing.T, scheduleID, testID, why string) {
	t.Helper()
	eventually(t, "the schedule to show the review", func() bool {
		occurrence, _ := q.onSchedule(t, scheduleID, testID)
		return occurrence.Status == "blocked"
	})
	occurrence, schedule := q.onSchedule(t, scheduleID, testID)
	if occurrence.ReasonCode != "script_shakeout_review" || !strings.Contains(occurrence.ConflictSummary, why) || occurrence.MaterializedAt != nil {
		t.Fatalf("occurrence = %+v", occurrence)
	}
	if schedule.NextRequiredAction != "operator_decision_required" || !strings.Contains(schedule.LastError, why) || schedule.LastRunAt != nil {
		t.Fatalf("schedule = %q, %q, last run %v", schedule.NextRequiredAction, schedule.LastError, schedule.LastRunAt)
	}
	if run, _ := q.runner.GetTest(testID); run == nil || run.Status != "SHAKEOUT_REVIEW" {
		t.Fatalf("run = %+v", run)
	}
}

func (q *deviceAppQueue) start(t *testing.T, id string) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- q.runner.StartTest(id) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("start: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the start request waits for the upload")
	}
}

func (q *deviceAppQueue) uploading(t *testing.T) {
	t.Helper()
	select {
	case <-q.cloud.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no upload started")
	}
}

// begin starts read and returns once it has its rows at point; finish lets it
// go on and waits for its end.
func (q *deviceAppQueue) begin(t *testing.T, point *atomic.Pointer[func()], read func()) (finish func()) {
	t.Helper()
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finish = sync.OnceFunc(func() { close(release); <-done })
	t.Cleanup(finish)
	hold := func() { close(held); <-release }
	point.Store(&hold)
	go func() { defer close(done); read() }()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the read never reached the store")
	}
	return finish
}

// across runs change while read is held at point.
func (q *deviceAppQueue) across(t *testing.T, point *atomic.Pointer[func()], read, change func()) {
	t.Helper()
	finish := q.begin(t, point, read)
	change()
	finish()
}

// editPacing changes the pacing of a run's group as the Command Center does.
func (q *deviceAppQueue) editPacing(t *testing.T, id, group, revision string) {
	t.Helper()
	if _, err := q.runner.UpdateTestGroupRuntimeSettings(id, group, revision, &RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 2000}}, []string{"pacing"}); err != nil {
		t.Fatal(err)
	}
}

func (q *deviceAppQueue) idle(t *testing.T) {
	t.Helper()
	eventually(t, "the upload to end", func() bool {
		q.runner.mu.RLock()
		defer q.runner.mu.RUnlock()
		return len(q.runner.deviceAppUploads) == 0
	})
}

func (q *deviceAppQueue) wantStarted(t *testing.T, id string) {
	t.Helper()
	select {
	case started := <-q.backend.called:
		if started != id {
			t.Fatalf("started %s, want %s", started, id)
		}
	case <-time.After(15 * time.Second):
		test, _ := q.runner.GetTest(id)
		t.Fatalf("run %s did not start: %s %q %q", id, test.Status, test.PendingReason, test.Error)
	}
}

func (q *deviceAppQueue) wantNotStarted(t *testing.T) {
	t.Helper()
	select {
	case started := <-q.backend.called:
		t.Fatalf("%s started", started)
	case <-time.After(300 * time.Millisecond):
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func queueHTTPScript(id string) *dsl.Script {
	return &dsl.Script{ID: id, Name: id, Version: "1.0.0", Protocol: "http", ProjectID: storage.DefaultProjectID,
		Config: dsl.ScriptConfig{BaseURL: "https://example.test"}, Actions: []dsl.Action{{Name: "request", Type: "request", Target: "/"}}}
}

// Neither the start request nor the queue waits for an upload, the run keeps
// its place and its authorization, and the shakeout and the run open the one
// uploaded build.
func TestQueueDoesNotWaitForAnAppUpload(t *testing.T) {
	q := newDeviceAppQueue(t, newGatedDeviceCloud())
	run := q.deviceRun(t, "shop")
	q.start(t, run.ID)
	q.uploading(t)
	const reason = "waiting for the app upload: shop.apk to browserstack"
	waiting, _ := q.runner.GetTest(run.ID)
	if waiting.Status != "PENDING" || waiting.PendingReason != reason {
		t.Fatalf("status = %s, reason = %q", waiting.Status, waiting.PendingReason)
	}
	if row, err := q.store.GetTest(run.ID); err != nil || row.Status != "PENDING" || managedTestFromRecord(row).PendingReason != reason {
		t.Fatalf("stored = %+v, %v", row, err)
	}

	// Another start of the same run joins the upload; a preparation says why
	// it cannot go on.
	q.start(t, run.ID)
	if err := q.runner.StartTestWithOptions(run.ID, StartTestOptions{prepareOnly: true}); !errors.Is(err, errPreparationCapacityUnavailable) || !strings.Contains(err.Error(), "still being uploaded") {
		t.Fatalf("prepare = %v", err)
	}

	// A queued run behind it goes on.
	other := q.create(t, "other", queueHTTPScript("other-script"), false)
	q.runner.mu.Lock()
	err := q.runner.markTestPendingLockedWithExpectedTerm(q.runner.tests[other.ID], "capacity unavailable", nil)
	q.runner.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	promoted := make(chan struct{})
	go func() { q.runner.promotePendingTests(); close(promoted) }()
	select {
	case <-promoted:
	case <-time.After(10 * time.Second):
		t.Fatal("the promotion pass waits for the upload")
	}
	q.wantStarted(t, other.ID)

	close(q.cloud.gate)
	q.wantStarted(t, run.ID)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cloud.count() != 1 || len(q.shakeouts) != 1 || q.shakeouts[0] != "bs://upload-1" {
		t.Fatalf("uploads = %v, shakeouts = %v", q.cloud.uploads, q.shakeouts)
	}
	row, err := q.store.GetTest(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if groups := decodeStoredGroups(row.Groups); len(groups) != 1 || groups[0].DeviceApp == nil || groups[0].DeviceApp.Ref != "bs://upload-1" {
		t.Fatalf("stored groups = %+v", groups)
	}
}

// A failed upload is a failed shakeout: a person decides, nothing retries.
func TestFailedAppUploadGoesToShakeoutReview(t *testing.T) {
	cloud := newGatedDeviceCloud()
	cloud.err = errors.New("the app is not signed")
	q := newDeviceAppQueue(t, cloud)
	run := q.deviceRun(t, "shop")
	q.start(t, run.ID)
	q.uploading(t)
	close(cloud.gate)
	review := waitForStatusAny(t, q.runner, run.ID, 10*time.Second, "SHAKEOUT_REVIEW", "FAILED", "RUNNING")
	if review.Status != "SHAKEOUT_REVIEW" || !strings.Contains(review.Error, "upload the app shop.apk to browserstack: the app is not signed") || strings.Contains(review.Error, "lab-key") {
		t.Fatalf("status = %s, error = %q", review.Status, review.Error)
	}
	q.idle(t)
	q.runner.promotePendingTests()
	q.wantNotStarted(t)
	if row, err := q.store.GetTest(run.ID); err != nil || row.Status != "SHAKEOUT_REVIEW" || cloud.count() != 1 {
		t.Fatalf("stored = %+v, %v, uploads = %v", row, err, cloud.uploads)
	}
	// Continue starts it; its preparation then uploads.
	if err := q.runner.StartTestWithOptions(run.ID, StartTestOptions{OverrideScriptShakeoutError: true}); err != nil {
		t.Fatal(err)
	}
	q.wantStarted(t, run.ID)
}

// A row read before the run's last change must not put the run back where it
// was: a review would leave its schedule waiting, an edit would be lost.
func TestReviewIsNotUndoneByAnOlderRead(t *testing.T) {
	created := time.Now().UTC().Truncate(time.Microsecond)
	type placement struct {
		state      string
		slot       int
		generation uint64
	}
	none, slot := placement{state: "unbound"}, placement{state: "bound_idle", slot: 1}
	slotAndTerm, term := placement{state: "bound_idle", slot: 1, generation: 4}, placement{state: "unbound", generation: 4}
	for _, tc := range []struct {
		current string
		stored  []string
		// newer: a run in this status never had the stored one, so the row is
		// newer whenever it was read.
		newer      bool
		placements []placement
	}{
		{current: "SHAKEOUT_REVIEW", stored: []string{"QUEUED", "PENDING", "SHAKEOUT_REVIEW"}, placements: []placement{none, slot, slotAndTerm, term}},
		{current: "QUEUED", stored: []string{"QUEUED", "PENDING", "SHAKEOUT_REVIEW"}, placements: []placement{none, slot, slotAndTerm, term}},
		{current: "PENDING", stored: []string{"QUEUED", "PENDING", "SHAKEOUT_REVIEW"}, placements: []placement{none, slot, slotAndTerm, term}},
		{current: "SHAKEOUT_REVIEW", stored: []string{"SCHEDULED", "RESERVED"}, placements: []placement{none, slot}},
		{current: "QUEUED", stored: []string{"SCHEDULED", "RESERVED"}, placements: []placement{none, slot}},
		{current: "PENDING", stored: []string{"SCHEDULED", "RESERVED"}, placements: []placement{none, slot}},
		{current: "SCHEDULED", stored: []string{"SCHEDULED"}, placements: []placement{none, slot}},
		{current: "RESERVED", stored: []string{"RESERVED"}, placements: []placement{none, slot}},
		{current: "SCHEDULED", stored: []string{"QUEUED", "PENDING", "SHAKEOUT_REVIEW", "INITIALIZING", "ABORTED"}, newer: true, placements: []placement{none, slot}},
		{current: "RESERVED", stored: []string{"QUEUED", "PENDING", "SHAKEOUT_REVIEW", "INITIALIZING", "ABORTED"}, newer: true, placements: []placement{none, slot}},
	} {
		for _, stored := range tc.stored {
			for _, at := range tc.placements {
				t.Run(fmt.Sprintf("%s and a stored %s, %s in slot %d and term %d", tc.current, stored, at.state, at.slot, at.generation), func(t *testing.T) {
					run := &ManagedTest{
						ID: "nightly-1", RefKey: "ref-nightly-1", ProjectID: storage.DefaultProjectID, CreatedAt: created, Status: tc.current,
						placementState: at.state, executionSlot: at.slot, durableExecutionGeneration: at.generation, grantStateSeq: 5,
					}
					row := &storage.TestRecord{
						ID: "nightly-1", RefKey: "ref-nightly-1", ProjectID: storage.DefaultProjectID, StartTime: created, Status: stored,
						PlacementState: at.state, ExecutionSlot: at.slot, ExecutionGeneration: at.generation,
					}
					if got := staleStoredTestReadWithReadSeq(run, row, 4, true); got == tc.newer {
						t.Errorf("a read from before the last change: refused = %v", got)
					}
					// A later read is news: another controller changed the run.
					if staleStoredTestReadWithReadSeq(run, row, 5, true) {
						t.Error("a read from after the last change was refused")
					}
				})
			}
		}
	}
}

// A read that began before the app was uploaded, and ends before the queue goes
// on, does not take the reference away: the app is uploaded once.
func TestAppUploadIsNotUndoneByAnOlderRead(t *testing.T) {
	for name, tc := range map[string]struct {
		point func(*deviceAppQueue) *atomic.Pointer[func()]
		read  func(*testing.T, *deviceAppQueue, string)
	}{
		"a request for the run": {
			func(q *deviceAppQueue) *atomic.Pointer[func()] { return &q.faults.getRead },
			func(_ *testing.T, q *deviceAppQueue, id string) { q.runner.GetTest(id) },
		},
		"a leader's reload": {
			func(q *deviceAppQueue) *atomic.Pointer[func()] { return &q.faults.listRead },
			func(t *testing.T, q *deviceAppQueue, _ string) {
				if err := q.runner.reloadStoredTests(); err != nil {
					t.Error(err)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			q := newDeviceAppQueue(t, newGatedDeviceCloud())
			run := q.deviceRun(t, "shop")
			q.start(t, run.ID)
			q.uploading(t)
			promoting, promote := make(chan struct{}, 1), make(chan struct{})
			hold := func() {
				select {
				case promoting <- struct{}{}:
				default:
				}
				<-promote
			}
			q.runner.promotePendingPassHook.Store(&hold)
			resume := sync.OnceFunc(func() { close(promote) })
			defer resume()
			q.across(t, tc.point(q), func() { tc.read(t, q, run.ID) }, func() {
				close(q.cloud.gate)
				select {
				case <-promoting:
				case <-time.After(10 * time.Second):
					t.Fatal("the upload did not wake the queue")
				}
			})
			resume()
			q.wantStarted(t, run.ID)
			q.mu.Lock()
			defer q.mu.Unlock()
			if q.cloud.count() != 1 || len(q.shakeouts) != 1 || q.shakeouts[0] != "bs://upload-1" {
				t.Fatalf("uploads = %v, shakeouts = %v", q.cloud.uploads, q.shakeouts)
			}
		})
	}
}

// Nor does a read that began before an edit of a waiting group undo the edit.
func TestGroupSettingsEditIsNotUndoneByAnOlderRead(t *testing.T) {
	start := time.Now().UTC().Add(6 * time.Hour)
	for _, tc := range []struct {
		status     string
		reload     bool
		parameters bool
	}{
		{status: "QUEUED"},
		{status: "PENDING"},
		{status: "QUEUED", parameters: true},
		{status: "PENDING", parameters: true},
		{status: "PENDING", reload: true},
		{status: "SCHEDULED", reload: true},
		{status: "RESERVED", reload: true},
		{status: "PENDING", reload: true, parameters: true},
		{status: "SCHEDULED", reload: true, parameters: true},
		{status: "RESERVED", reload: true, parameters: true},
	} {
		t.Run(fmt.Sprintf("%s, a leader's reload %v, parameters %v", tc.status, tc.reload, tc.parameters), func(t *testing.T) {
			q := newDeviceAppQueue(t, &fakeDeviceCloud{})
			script := httpScript("shop-script", "shop-script")
			script.Parameters = []dsl.Parameter{{Name: "Region", Type: "list", Values: []string{"east", "west"}, Update: "once", Selection: "random"}}
			q.runner.StoreScript(script)
			req := CreateTestRequest{Name: "shop", ProjectID: storage.DefaultProjectID, Duration: "30s", ScriptID: script.ID, VUsers: 1}
			if tc.status == "SCHEDULED" || tc.status == "RESERVED" {
				req.ScheduledStartAt, req.ReserveLaunchWindow = &start, tc.status == "RESERVED"
			}
			run, err := q.runner.CreateTest(req)
			if err != nil {
				t.Fatal(err)
			}
			q.runner.mu.Lock()
			group := q.runner.tests[run.ID].Groups[0].Name
			if tc.status == "PENDING" {
				err = q.runner.markTestPendingLockedWithExpectedTerm(q.runner.tests[run.ID], "capacity unavailable", nil)
			}
			status := q.runner.tests[run.ID].Status
			q.runner.mu.Unlock()
			if err != nil || status != tc.status {
				t.Fatalf("status = %s, %v", status, err)
			}
			view, err := q.runner.GetTestGroupParametersView(run.ID, group)
			if err != nil {
				t.Fatal(err)
			}
			point, read := &q.faults.getRead, func() { q.runner.GetTest(run.ID) }
			if tc.reload {
				point, read = &q.faults.listRead, func() {
					if err := q.runner.reloadStoredTests(); err != nil {
						t.Error(err)
					}
				}
			}
			q.across(t, point, read, func() {
				if !tc.parameters {
					q.editPacing(t, run.ID, group, view.Revision)
					return
				}
				parameters := cloneScriptParameters(view.Parameters)
				parameters[0].Selection = "sequential"
				if _, err := q.runner.UpdateTestGroupParameters(run.ID, group, view.Revision, parameters); err != nil {
					t.Fatal(err)
				}
			})
			q.runner.mu.RLock()
			defer q.runner.mu.RUnlock()
			got := q.runner.tests[run.ID].Groups[0]
			if tc.parameters {
				if got.script.Parameters[0].Selection != "sequential" {
					t.Fatalf("parameters = %+v", got.script.Parameters)
				}
			} else if got.RuntimeSettings == nil || got.RuntimeSettings.Pacing == nil || got.script.Config.Pacing.DelayMs != 2000 {
				t.Fatalf("settings = %+v", got.RuntimeSettings)
			}
		})
	}
}

// A request that read a run before the last leader changed or deleted it, and
// ends while the next leader reloads, leaves the older row in memory. The
// reload refuses its newer row once, and still ends with what is stored.
func TestTakeoverReloadEndsWithTheNewerRow(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted %v", deleted), func(t *testing.T) {
			q := newDeviceAppQueue(t, &fakeDeviceCloud{})
			run := q.create(t, "shop", httpScript("shop-script", "shop-script"), false)
			row := func() *storage.TestRecord {
				record, err := q.store.GetTest(run.ID)
				if err != nil {
					t.Fatal(err)
				}
				return record
			}
			save := func(record *storage.TestRecord) {
				if err := q.store.SaveTest(record); err != nil {
					t.Fatal(err)
				}
			}
			// The run has been in an execution term, and is back in the queue.
			db, err := sql.Open("sqlite", q.store.BackendInfo().DSN)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`UPDATE tests SET execution_generation = 4, placement_state = 'bound_idle' WHERE id = ?`, run.ID); err != nil {
				t.Fatal(err)
			}
			older := row()
			group := decodeStoredGroups(older.Groups)[0].Name
			q.editPacing(t, run.ID, group, mustGroupSettingsRevision(t, q.runner, run.ID, group))
			newer := row()
			save(older)

			finishRequest := q.begin(t, &q.faults.getRead, func() { q.runner.GetTest(run.ID) })
			q.runner.mu.Lock()
			delete(q.runner.tests, run.ID) // this controller had not seen the run yet
			q.runner.mu.Unlock()
			save(newer)
			finishReload := q.begin(t, &q.faults.listRead, func() {
				if err := q.runner.reloadStoredTests(); err != nil {
					t.Error(err)
				}
			})
			finishRequest()
			inMemory := func() (known bool, delay int) {
				q.runner.mu.RLock()
				defer q.runner.mu.RUnlock()
				test := q.runner.tests[run.ID]
				if test == nil {
					return false, 0
				}
				return true, test.Groups[0].script.Config.Pacing.DelayMs
			}
			if known, delay := inMemory(); !known || delay == 2000 {
				t.Fatalf("the request left known = %v, delay = %d", known, delay)
			}
			if deleted {
				if err := q.store.DeleteTest(run.ID); err != nil {
					t.Fatal(err)
				}
			}
			finishReload()
			if known, delay := inMemory(); known == deleted || (known && delay != 2000) {
				t.Fatalf("the reload left known = %v, delay = %d", known, delay)
			}
		})
	}
}

// The term that created a scheduled run does not keep it from starting.
func TestRecurringRunStartsUnderAnExecutionTerm(t *testing.T) {
	q := newDeviceAppQueue(t, &fakeDeviceCloud{})
	if !q.runner.durableExecutionFence {
		t.Fatal("the runner has no execution term")
	}
	scheduleID, testID := q.scheduledScript(t, queueHTTPScript("nightly-http"), false)
	q.wantStarted(t, testID)
	if occurrence, _ := q.onSchedule(t, scheduleID, testID); occurrence.Status != "materialized" {
		t.Fatalf("occurrence = %+v", occurrence)
	}
}

// A scheduled run waits for its upload in the queue. How that ends is on its
// schedule: the run started, or a person has to decide.
func TestScheduledRunShowsHowItsAppUploadEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		uploadErr, shakeoutErr error
		why                    string
	}{
		"uploaded":         {},
		"the upload fails": {uploadErr: errors.New("the app is not signed"), why: "the app is not signed"},
		// A device script's shakeout error is not APEX's own text here, so the
		// schedule shows the plain reason and not the words themselves.
		"its shakeout fails": {shakeoutErr: errors.New("no Login button"), why: "the shakeout failed"},
	} {
		t.Run(name, func(t *testing.T) {
			// The upload answers at once: it must not begin while the
			// scheduler still records that the run is queued.
			cloud := &fakeDeviceCloud{err: tc.uploadErr}
			q := newDeviceAppQueue(t, cloud)
			q.shakeoutErr = tc.shakeoutErr
			var early atomic.Int32
			q.runner.beforeScenarioScheduleStartLifecycleRelease = func() {
				time.Sleep(200 * time.Millisecond)
				early.Store(int32(cloud.count()))
			}
			scheduleID, testID := q.scheduledRun(t)
			if early.Load() != 0 {
				t.Fatal("the upload began before the scheduler had recorded the run")
			}
			if tc.why != "" {
				q.wantReviewOnSchedule(t, scheduleID, testID, tc.why)
				q.idle(t)
				q.wantNotStarted(t)
				return
			}
			q.wantStarted(t, testID)
			occurrence, schedule := q.onSchedule(t, scheduleID, testID)
			if occurrence.Status != "materialized" || occurrence.ReasonCode != "started" || schedule.LastError != "" || schedule.NextRequiredAction != "" || schedule.LastRunAt == nil {
				t.Fatalf("occurrence = %+v, schedule = %q, %q", occurrence, schedule.NextRequiredAction, schedule.LastError)
			}
		})
	}
}

// While the run uploads its occurrence is queued and says what it waits for.
// A schedule that went on to a newer run keeps what it says about that one.
func TestScheduledReviewLeavesANewerRunsScheduleAlone(t *testing.T) {
	cloud := newGatedDeviceCloud()
	cloud.err = errors.New("the app is not signed")
	q := newDeviceAppQueue(t, cloud)
	scheduleID, testID := q.scheduledRun(t)
	q.uploading(t)
	occurrence, schedule := q.onSchedule(t, scheduleID, testID)
	if occurrence.Status != "queued" || occurrence.ReasonCode != "quota_pending" || occurrence.ConflictSummary != "waiting for the app upload: shop.apk to browserstack" {
		t.Fatalf("occurrence = %+v", occurrence)
	}
	newer := q.deviceRun(t, "newer")
	schedule.LastRunTestID = newer.ID
	if err := q.store.SaveScenarioSchedule(schedule); err != nil {
		t.Fatal(err)
	}
	close(cloud.gate)
	eventually(t, "the occurrence to show the review", func() bool {
		occurrence, _ = q.onSchedule(t, scheduleID, testID)
		return occurrence.Status == "blocked"
	})
	if _, schedule = q.onSchedule(t, scheduleID, testID); schedule.LastError != "" || schedule.NextRequiredAction != "" || schedule.LastRunTestID != newer.ID {
		t.Fatalf("schedule = %q, %q, %q", schedule.NextRequiredAction, schedule.LastError, schedule.LastRunTestID)
	}
}

// The next occurrence was blocked before it had a run, while this run waited
// for its app: the schedule keeps saying what the blocked one needs, and the
// sweep has nothing to write.
func TestScheduledReviewKeepsANewerBlockedOccurrence(t *testing.T) {
	for reason, block := range map[string]func(*storage.ScenarioSchedule){
		"timeslot_unavailable": func(schedule *storage.ScenarioSchedule) { schedule.TimeslotID = "unapproved" },
		"environment_unavailable": func(schedule *storage.ScenarioSchedule) {
			schedule.BlackoutWindows = []storage.ScenarioScheduleWindow{{StartTime: "00:00", EndTime: "00:00"}}
		},
	} {
		t.Run(reason, func(t *testing.T) {
			cloud := newGatedDeviceCloud()
			cloud.err = errors.New("the app is not signed")
			q := newDeviceAppQueue(t, cloud)
			scheduleID, testID := q.scheduledRun(t)
			q.uploading(t)
			_, schedule := q.onSchedule(t, scheduleID, testID)
			at := *schedule.NextRunAt
			if err := q.store.SaveCapacityReservation(&storage.CapacityReservation{
				ID: "unapproved", ProjectID: schedule.ProjectID, StartAt: at, EndAt: at.Add(time.Hour), ApprovalState: "pending",
			}); err != nil {
				t.Fatal(err)
			}
			save := func(change func(*storage.ScenarioSchedule)) {
				t.Helper()
				_, schedule := q.onSchedule(t, scheduleID, testID)
				change(schedule)
				if err := q.store.SaveScenarioSchedule(schedule); err != nil {
					t.Fatal(err)
				}
			}
			wantBlocked := func() *storage.ScenarioSchedule {
				t.Helper()
				_, schedule := q.onSchedule(t, scheduleID, testID)
				latest, err := q.store.LatestScenarioScheduleOccurrence(scheduleID)
				if err != nil || latest.ReasonCode != reason || schedule.NextRequiredAction != "resolve_conflict" || schedule.LastError != latest.ConflictSummary {
					t.Fatalf("schedule = %q, %q, latest = %+v, %v", schedule.NextRequiredAction, schedule.LastError, latest, err)
				}
				return schedule
			}
			wantUnwritten := func() {
				t.Helper()
				revision := wantBlocked().Revision
				for range 2 {
					q.sweep(t, at)
					if now := wantBlocked().Revision; now != revision {
						t.Fatalf("a sweep wrote the schedule: revision %d, was %d", now, revision)
					}
				}
			}
			save(block)
			q.sweep(t, at)
			wantUnwritten()

			close(cloud.gate)
			eventually(t, "the occurrence to show the review", func() bool {
				occurrence, _ := q.onSchedule(t, scheduleID, testID)
				return occurrence.Status == "blocked"
			})
			wantUnwritten()

			// A schedule that says something else is put right once.
			save(func(schedule *storage.ScenarioSchedule) { schedule.NextRequiredAction = "operator_decision_required" })
			q.sweep(t, at)
			wantUnwritten()
		})
	}
}

// A newer occurrence that was skipped has nothing to say, so the schedule
// still shows the review of the run that waited.
func TestScheduledReviewShowsPastANewerSkippedOccurrence(t *testing.T) {
	for reason, skip := range map[string]func(*testing.T, *deviceAppQueue, *storage.ScenarioSchedule){
		"missed_run_skipped": func(t *testing.T, q *deviceAppQueue, schedule *storage.ScenarioSchedule) {
			schedule.MissedRunPolicy = "skip"
			if err := q.store.SaveScenarioSchedule(schedule); err != nil {
				t.Fatal(err)
			}
			q.sweep(t, schedule.NextRunAt.Add(2*time.Minute))
		},
		"operator_skipped": func(t *testing.T, q *deviceAppQueue, schedule *storage.ScenarioSchedule) {
			schedule.BlackoutWindows = []storage.ScenarioScheduleWindow{{StartTime: "00:00", EndTime: "00:00"}}
			if err := q.store.SaveScenarioSchedule(schedule); err != nil {
				t.Fatal(err)
			}
			q.sweep(t, *schedule.NextRunAt)
			_, schedule = q.onSchedule(t, schedule.ID, schedule.LastRunTestID)
			schedule.BlackoutWindows = nil
			if err := q.store.SaveScenarioSchedule(schedule); err != nil {
				t.Fatal(err)
			}
			blocked, err := q.store.LatestScenarioScheduleOccurrence(schedule.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, found, err := q.runner.ResolveScenarioScheduleOccurrence(schedule.ScenarioID, schedule.ID, blocked.ID, ScheduleOccurrenceResolutionRequest{Action: "skip"}); err != nil || !found {
				t.Fatalf("skip = %v, %v", found, err)
			}
		},
	} {
		t.Run(reason, func(t *testing.T) {
			cloud := newGatedDeviceCloud()
			cloud.err = errors.New("the app is not signed")
			q := newDeviceAppQueue(t, cloud)
			scheduleID, testID := q.scheduledRun(t)
			q.uploading(t)
			_, schedule := q.onSchedule(t, scheduleID, testID)
			skip(t, q, schedule)
			latest, err := q.store.LatestScenarioScheduleOccurrence(scheduleID)
			if err != nil || latest.Status != "skipped" || latest.ReasonCode != reason || latest.TestID == testID {
				t.Fatalf("latest = %+v, %v", latest, err)
			}
			close(cloud.gate)
			q.wantReviewOnSchedule(t, scheduleID, testID, "the app is not signed")
		})
	}
}

// An approval that ended without the schedule being told is taken off the
// stored schedule by the sweep that finds out, and the next one has nothing
// to write.
func TestSweepStoresThatAnApprovalIsGone(t *testing.T) {
	for status, want := range map[string]struct{ reason, action string }{
		"rejected":   {"approval_rejected", "approval_rejected"},
		"superseded": {"approval_state_inconsistent", "operator_decision_required"},
	} {
		t.Run(status, func(t *testing.T) {
			fixture := newScenarioScheduleApprovalFixture(t)
			if blocked := fixture.sweep(t); blocked.ReasonCode != "approval_required" {
				t.Fatalf("occurrence = %+v", blocked)
			}
			fixture.approval.Status = status
			if err := fixture.store.SaveScenarioScheduleApproval(fixture.approval); err != nil {
				t.Fatal(err)
			}
			for sweep := range 2 {
				at := fixture.now.Add(time.Duration(sweep+1) * time.Second)
				fixture.scheduler.now = func() time.Time { return at }
				occurrence, schedule := fixture.sweep(t), fixture.schedule
				if occurrence.ReasonCode != want.reason || schedule.NextRequiredAction != want.action || schedule.PendingApprovalID != "" || schedule.LastError != occurrence.ConflictSummary {
					t.Fatalf("sweep %d: occurrence = %+v, schedule = %q, %q, approval %q", sweep, occurrence, schedule.NextRequiredAction, schedule.LastError, schedule.PendingApprovalID)
				}
				if first := fixture.now.Add(time.Second); !schedule.UpdatedAt.Equal(first) {
					t.Fatalf("sweep %d: the schedule was written at %v, want only %v", sweep, schedule.UpdatedAt, first)
				}
			}
		})
	}
}

// A review the store could not put on the schedule is put there later: by
// the same controller, by one that takes over, or by the schedule's sweep.
func TestScheduledReviewIsRepaired(t *testing.T) {
	for name, repair := range map[string]func(*testing.T, *deviceAppQueue, string){
		"the same controller": func(_ *testing.T, q *deviceAppQueue, _ string) { q.faults.occurrences.Store(false) },
		"a takeover": func(t *testing.T, q *deviceAppQueue, _ string) {
			q.crash(t)
			q.runner.reconcileStaleMaterializedScheduleOccurrences()
		},
		"the sweep": func(t *testing.T, q *deviceAppQueue, scheduleID string) {
			// The controller went away before it moved the schedule on.
			schedule, err := q.store.GetScenarioSchedule(scheduleID)
			if err != nil {
				t.Fatal(err)
			}
			latest, err := q.store.LatestScenarioScheduleOccurrence(scheduleID)
			if err != nil {
				t.Fatal(err)
			}
			schedule.LastRunTestID, schedule.NextRunAt = "", &latest.PlannedAt
			q.crash(t)
			q.runner.mu.Lock()
			err = q.runner.saveScenarioScheduleLocked(schedule)
			q.runner.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			q.sweep(t, latest.PlannedAt)
		},
	} {
		t.Run(name, func(t *testing.T) {
			cloud := newGatedDeviceCloud()
			cloud.err = errors.New("the app is not signed")
			q := newDeviceAppQueue(t, cloud)
			scheduleID, testID := q.scheduledRun(t)
			q.uploading(t)
			q.faults.occurrences.Store(true)
			close(cloud.gate)
			waitForStatusAny(t, q.runner, testID, 10*time.Second, "SHAKEOUT_REVIEW", "FAILED", "RUNNING")
			q.idle(t)
			if occurrence, _ := q.onSchedule(t, scheduleID, testID); occurrence.Status != "queued" {
				t.Fatalf("occurrence = %+v", occurrence)
			}
			repair(t, q, scheduleID)
			q.wantReviewOnSchedule(t, scheduleID, testID, "the app is not signed")
		})
	}
}

// crash ends the controller's term with everything it still had to retry,
// and a new term begins with the store back.
func (q *deviceAppQueue) crash(t *testing.T) {
	t.Helper()
	q.leadership.relinquish()
	time.Sleep(4 * executionPlanRetryInitialDelay)
	q.faults.occurrences.Store(false)
	q.leadership.tick()
	if !q.leadership.IsAdmitted() {
		t.Fatal("no new term")
	}
}

// A finished upload outlives a store that is briefly away.
func TestFailedSaveOfAnUploadedAppIsTriedAgain(t *testing.T) {
	q := newDeviceAppQueue(t, newGatedDeviceCloud())
	run := q.deviceRun(t, "shop")
	q.start(t, run.ID)
	q.uploading(t)
	q.faults.saves.Store(2)
	close(q.cloud.gate)
	q.wantStarted(t, run.ID)
	row, err := q.store.GetTest(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if groups := decodeStoredGroups(row.Groups); q.faults.saves.Load() != 0 || q.cloud.count() != 1 || groups[0].DeviceApp == nil || groups[0].DeviceApp.Ref != "bs://upload-1" {
		t.Fatalf("failures left = %d, uploads = %v, groups = %+v", q.faults.saves.Load(), q.cloud.uploads, groups)
	}
}

// A run started again after its review opens the app in the account its
// script names by then, also when it first waits for capacity.
func TestReviewedRunChecksItsAppsAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		account string
		waits   bool
		uploads int
	}{
		"the same account":              {"lab", false, 1},
		"another account":               {"qa", false, 2},
		"another account, after a wait": {"qa", true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			q := newDeviceAppQueue(t, &fakeDeviceCloud{})
			q.shakeoutErr = errors.New("no Login button")
			run := q.deviceRun(t, "shop")
			q.start(t, run.ID)
			waitForStatusAny(t, q.runner, run.ID, 10*time.Second, "SHAKEOUT_REVIEW", "FAILED", "RUNNING")
			q.idle(t)
			q.mu.Lock()
			q.shakeoutErr = nil
			q.mu.Unlock()
			q.runner.mu.Lock()
			test := q.runner.tests[run.ID]
			edited := *test.Groups[0].script
			edited.Config.Appium.ServerURL = strings.Replace(testDeviceAppHub, "lab:", tc.account+":", 1)
			test.Groups[0].script, test.groupSpecs[0].Script = &edited, &edited
			var err error
			if tc.waits {
				err = q.runner.markTestPendingLockedWithExpectedTerm(test, "waiting for controller capacity", nil)
			}
			q.runner.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if tc.waits {
				q.runner.promotePendingTests()
			} else {
				q.start(t, run.ID)
			}
			q.wantStarted(t, run.ID)
			q.mu.Lock()
			defer q.mu.Unlock()
			if want := fmt.Sprintf("bs://upload-%d", tc.uploads); q.cloud.count() != tc.uploads || len(q.shakeouts) != 2 || q.shakeouts[1] != want {
				t.Fatalf("uploads = %v, shakeouts = %v", q.cloud.uploads, q.shakeouts)
			}
		})
	}
}

// Once no upload is under way, a run that still names one shows the quota
// that really holds it.
func TestAppUploadReasonGivesWayToAQuotaBlock(t *testing.T) {
	runner := NewTestRunner(1, NewHub(), nil)
	runner.scaleOutEnabled = true
	const reason = "waiting for the app upload: shop.apk to browserstack"
	test := &ManagedTest{ID: "waits", Status: "PENDING", CreatedAt: time.Now(), PendingReason: reason}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	runner.tests[test.ID] = test
	refresh := func() string {
		// Without quota evidence the run is blocked.
		runner.refreshPendingQueueMetadataWithTimeslotsLocked(time.Now(), nil, nil, nil)
		return test.PendingReason
	}
	runner.deviceAppUploads = map[string]*deviceAppRunUpload{test.ID: {test: test}}
	if got := refresh(); got != reason {
		t.Fatalf("while it uploads = %q", got)
	}
	delete(runner.deviceAppUploads, test.ID)
	if got := refresh(); !strings.Contains(got, "quota") {
		t.Fatalf("with no upload = %q", got)
	}
}

// A sequential plan does not wait for a person when an entry's app cannot be
// uploaded: it goes by its failure policy, as after a failed shakeout.
func TestSequentialPlanAdvancesPastAFailedAppUpload(t *testing.T) {
	q := newDeviceAppQueue(t, &fakeDeviceCloud{err: errors.New("the app is not signed")})
	run := q.deviceRun(t, "shop")
	planRun := registerSequentialPlanRun(t, q.runner, q.store, run.ID)
	q.start(t, run.ID)
	eventually(t, "the plan to stop at the failed run", func() bool {
		got, err := q.store.GetExecutionPlanRun(planRun)
		return err == nil && got.Status == "halted"
	})
	failed, _ := q.runner.GetTest(run.ID)
	if failed.Status != "FAILED" || !strings.Contains(failed.Error, "the app is not signed") {
		t.Fatalf("status = %s, error = %q", failed.Status, failed.Error)
	}
}

// registerSequentialPlanRun makes the test the running first entry of a
// sequential plan and returns the plan run's id.
func registerSequentialPlanRun(t *testing.T, runner *TestRunner, store *storage.SQLiteStore, testID string) string {
	t.Helper()
	now := time.Now().UTC()
	scenario := &storage.Scenario{ID: "sc-app", ProjectID: storage.DefaultProjectID, Name: "App", Duration: "1m", CreatedAt: now, UpdatedAt: now}
	plan := &storage.ExecutionPlan{ID: "plan-app", ProjectID: storage.DefaultProjectID, Name: "Apps", RunMode: "sequential", Entries: []storage.ExecutionPlanEntry{{Order: 1, ScenarioID: scenario.ID, FailurePolicy: "halt"}}}
	run := &storage.ExecutionPlanRun{ID: "plan-run-app", PlanID: plan.ID, ProjectID: storage.DefaultProjectID, RunMode: "sequential", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
		Entries: []storage.ExecutionPlanRunEntry{{Order: 1, ScenarioID: scenario.ID, ScenarioName: scenario.Name, RunName: plan.Name, FailurePolicy: "halt", Status: "running", TestID: testID, MaterializationKey: "plan-app-entry"}}}
	for _, err := range []error{store.SaveScenario(scenario, nil), store.SaveExecutionPlan(plan), store.SaveExecutionPlanRun(run)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	test := runner.tests[testID]
	test.MaterializationKey = "plan-app-entry"
	record := buildManagedTestRecord(test)
	runner.mu.Unlock()
	if err := store.SaveTest(record); err != nil {
		t.Fatal(err)
	}
	runner.seqMu.Lock()
	defer runner.seqMu.Unlock()
	runner.seqPlanRuns[run.ID] = &seqPlanRunState{runID: run.ID, planID: plan.ID, planName: plan.Name, projectID: run.ProjectID, status: "running", revision: 1, entries: plan.Entries,
		statuses: append([]storage.ExecutionPlanRunEntry(nil), run.Entries...), createdAt: now, leaseTerm: term}
	runner.seqPlanByTest[testID] = run.ID
	return run.ID
}

// Whatever ends the run or the controller's hold on it ends its upload.
func TestAppUploadEndsWithItsRun(t *testing.T) {
	for name, tc := range map[string]struct {
		end    func(*deviceAppQueue, string) error
		status string
	}{
		"stopped": {func(q *deviceAppQueue, id string) error { return q.runner.StopTest(id) }, "terminal"},
		"aborted": {func(q *deviceAppQueue, id string) error { return q.runner.AbortTest(id) }, "terminal"},
		"deleted": {func(q *deviceAppQueue, id string) error {
			if err := q.runner.StopTest(id); err != nil {
				return err
			}
			_, err := q.runner.DeleteTestDurable(id)
			return err
		}, ""},
		"its stop_at passes": {func(q *deviceAppQueue, id string) error {
			past := time.Now().Add(-time.Second)
			q.runner.mu.Lock()
			defer q.runner.mu.Unlock()
			q.runner.tests[id].StopAt = &past
			return nil
		}, "terminal"},
		"leadership lost": {func(q *deviceAppQueue, id string) error { q.leadership.relinquish(); return nil }, "PENDING"},
		"shutdown":        {func(q *deviceAppQueue, id string) error { q.runner.beginShutdown(); return nil }, "PENDING"},
	} {
		t.Run(name, func(t *testing.T) {
			q := newDeviceAppQueue(t, newGatedDeviceCloud())
			run := q.deviceRun(t, "shop")
			q.start(t, run.ID)
			q.uploading(t)
			if err := tc.end(q, run.ID); err != nil {
				t.Fatal(err)
			}
			q.idle(t)
			q.cloud.mu.Lock()
			canceled := q.cloud.canceled
			q.cloud.mu.Unlock()
			if canceled != 1 {
				t.Fatalf("canceled uploads = %d", canceled)
			}
			q.wantNotStarted(t)
			row, err := q.store.GetTest(run.ID)
			switch {
			case tc.status == "":
				if err == nil && row != nil {
					t.Fatalf("the deleted run is stored: %+v", row)
				}
			case err != nil:
				t.Fatal(err)
			case tc.status == "terminal" && !isTerminalTestStatus(row.Status), tc.status == "PENDING" && row.Status != "PENDING":
				t.Fatalf("stored status = %s, want %s", row.Status, tc.status)
			default:
				if groups := decodeStoredGroups(row.Groups); groups[0].DeviceApp != nil {
					t.Fatalf("a canceled upload was kept: %+v", groups[0].DeviceApp)
				}
			}
		})
	}
}

// A controller that takes over a waiting run, or comes back after a restart,
// uploads its app and starts it.
func TestTakeoverStartsTheAppUploadAgain(t *testing.T) {
	q := newDeviceAppQueue(t, newGatedDeviceCloud())
	run := q.deviceRun(t, "shop")
	q.start(t, run.ID)
	q.uploading(t)
	q.leadership.relinquish()
	q.idle(t)
	q.leadership.tick()
	if !q.leadership.IsAdmitted() {
		t.Fatal("no new term")
	}
	if err := q.runner.reloadStoredTests(); err != nil {
		t.Fatal(err)
	}
	q.runner.promotePendingTests()
	q.uploading(t)
	close(q.cloud.gate)
	q.wantStarted(t, run.ID)
	if q.cloud.count() != 2 {
		t.Fatalf("uploads = %v, want the canceled one and one more", q.cloud.uploads)
	}
}

// An edit while the app uploads: the run ends up with the file its script
// names, and an unrelated edit costs no second upload.
func TestQueuedRunEditedDuringItsAppUpload(t *testing.T) {
	for name, tc := range map[string]struct {
		edit    func(*testing.T, *dsl.Script)
		uploads int
		ref     string
	}{
		"another file": {func(t *testing.T, s *dsl.Script) {
			s.Config.Appium.App.File = storedTestApp(t, storage.DefaultProjectID, "the next build")
		}, 2, "bs://upload-2"},
		"another account": {func(_ *testing.T, s *dsl.Script) {
			s.Config.Appium.ServerURL = strings.Replace(testDeviceAppHub, "lab:", "qa:", 1)
		}, 2, "bs://upload-2"},
		"a reference instead": {func(_ *testing.T, s *dsl.Script) {
			s.Config.Appium.App = dsl.AppiumAppConfig{Ref: "bs://named"}
		}, 1, "bs://named"},
		"unrelated": {func(_ *testing.T, s *dsl.Script) { s.Config.Pacing.DelayMs = 2000 }, 1, "bs://upload-1"},
	} {
		t.Run(name, func(t *testing.T) {
			q := newDeviceAppQueue(t, newGatedDeviceCloud())
			run := q.deviceRun(t, "shop")
			q.start(t, run.ID)
			q.uploading(t)
			q.runner.mu.Lock()
			test := q.runner.tests[run.ID]
			edited := *test.Groups[0].script
			tc.edit(t, &edited)
			test.Groups[0].script, test.groupSpecs[0].Script = &edited, &edited
			q.runner.mu.Unlock()
			if tc.uploads == 2 {
				q.uploading(t)
			}
			close(q.cloud.gate)
			q.wantStarted(t, run.ID)
			q.mu.Lock()
			defer q.mu.Unlock()
			if q.cloud.count() != tc.uploads || len(q.shakeouts) != 1 || q.shakeouts[0] != tc.ref {
				t.Fatalf("uploads = %v, shakeouts = %v", q.cloud.uploads, q.shakeouts)
			}
		})
	}
}

// Only a few runs upload at once; each one that ends lets the next begin.
func TestQueuedAppUploadsAreBounded(t *testing.T) {
	q := newDeviceAppQueue(t, newGatedDeviceCloud())
	ids := map[string]bool{}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		run := q.deviceRun(t, name)
		q.start(t, run.ID)
		ids[run.ID] = true
	}
	for range maxDeviceAppRunUploads {
		q.uploading(t)
	}
	select {
	case <-q.cloud.started:
		t.Fatal("more uploads than the limit")
	case <-time.After(300 * time.Millisecond):
	}
	close(q.cloud.gate)
	for len(ids) > 0 {
		select {
		case id := <-q.backend.called:
			delete(ids, id)
		case <-time.After(20 * time.Second):
			t.Fatalf("still waiting: %v", ids)
		}
	}
	if q.cloud.count() != 6 {
		t.Fatalf("uploads = %d", q.cloud.count())
	}
}

// A retry is asked for during each pass of the retry loop, by that pass or by
// another: none is lost, and passes that fail come further and further apart.
func TestPromotionRetryKeepsALateRequest(t *testing.T) {
	q := newDeviceAppQueue(t, &fakeDeviceCloud{})
	term, err := q.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	var passes atomic.Int32
	refuse := func() error {
		passes.Add(1)
		q.runner.enqueuePendingPromotionRetryWithTerm(term)
		return storage.ErrDeploymentLeaseActive
	}
	q.faults.start.Store(&refuse)
	run := q.create(t, "waiting", queueHTTPScript("waiting-script"), false)
	q.runner.mu.Lock()
	err = q.runner.markTestPendingLockedWithExpectedTerm(q.runner.tests[run.ID], "capacity unavailable", nil)
	q.runner.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	q.runner.enqueuePendingPromotionRetryWithTerm(term)
	time.Sleep(time.Second)
	// After 25, 50, 100, 200 and 400 ms: five at most, against 40 at 25 ms.
	if tried := passes.Load(); tried < 2 || tried > 6 {
		t.Fatalf("passes in a second = %d", tried)
	}
	q.faults.start.Store(nil)
	q.wantStarted(t, run.ID)
	eventually(t, "the retry to end", func() bool {
		q.runner.mu.RLock()
		defer q.runner.mu.RUnlock()
		return !q.runner.pendingPromotionRetryActive
	})
}

// grantCountingStore counts the grants it is asked for and has no room for
// any: no worker holds a lease here.
type grantCountingStore struct {
	*wp32LaunchSlotStore
	grants atomic.Int32
}

func (s *grantCountingStore) IssueTestStartGrantIfLeaseHeld(context.Context, string, uint64, storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error) {
	s.grants.Add(1)
	return true, nil, &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: "no room"}
}

// With scale-out, the primary uploads before it grants the run to another
// controller.
func TestRemoteGrantWaitsForTheAppUpload(t *testing.T) {
	cloud := newGatedDeviceCloud()
	useFakeDeviceCloud(t, cloud)
	store := &grantCountingStore{wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "app-grant.db"))}
	leadership := newExecutionLeadership(store, "app-grant")
	leadership.tick()
	defer leadership.relinquish()
	runner := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(leadership), WithExecutionBackend(&executionBackendSpy{called: make(chan string, 2)}))
	runner.scaleOutEnabled, runner.durableExecutionFence = true, true
	runner.projectStore, runner.scenarioStore = store, store
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	script := deviceAppScript("grant-script", testDeviceAppHub, dsl.AppiumAppConfig{File: storedTestApp(t, storage.DefaultProjectID, "build 120")})
	grant := func(id string, upload *DeviceAppUpload) *ManagedTest {
		t.Helper()
		run := deviceAppRun(id, script)
		run.Status, run.RefKey, run.ScriptShakeout, run.placementState, run.TotalVUsers = "QUEUED", "RUN-"+id, true, "unbound", 2
		run.groupSpecs = []engine.GroupConfig{{Name: script.ID, VUsers: 2, Script: script}}
		run.Groups[0].DeviceApp = upload
		if err := store.SaveTest(buildManagedTestRecord(run)); err != nil {
			t.Fatal(err)
		}
		runner.mu.Lock()
		runner.tests[run.ID] = run
		runner.mu.Unlock()
		if _, _, err := runner.issueGrantForRemoteSlot(context.Background(), id, slotPlacementCandidate{Slot: 1, OwnerID: "w1", Generation: 1}, StartTestOptions{}, term); err != nil {
			t.Fatal(err)
		}
		return run
	}
	waiting := grant("app-waiting", nil)
	select {
	case <-cloud.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no upload started")
	}
	runner.mu.RLock()
	status, reason := waiting.Status, waiting.PendingReason
	runner.mu.RUnlock()
	if status != "PENDING" || !strings.HasPrefix(reason, pendingDeviceAppUploadReasonPrefix) || store.grants.Load() != 0 {
		t.Fatalf("status = %s, reason = %q, grants = %d", status, reason, store.grants.Load())
	}
	grant("app-uploaded", &DeviceAppUpload{Provider: "browserstack", Ref: "bs://kept", SHA256: script.Config.Appium.App.File.SHA256})
	if store.grants.Load() != 1 || cloud.count() != 1 {
		t.Fatalf("grants = %d, uploads = %v", store.grants.Load(), cloud.uploads)
	}
	runner.beginShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := runner.waitPromotePendingReruns(ctx); err != nil {
		t.Fatal(err)
	}
}

// A stored run that is compiled again keeps the app it uploaded.
func TestRecompiledRunKeepsItsUploadedApp(t *testing.T) {
	q := newDeviceAppQueue(t, &fakeDeviceCloud{})
	run := q.deviceRun(t, "shop")
	q.runner.mu.RLock()
	test := q.runner.tests[run.ID]
	q.runner.mu.RUnlock()
	upload := &DeviceAppUpload{Provider: "browserstack", Ref: "bs://kept", SHA256: test.Groups[0].script.Config.Appium.App.File.SHA256}
	test.Groups[0].DeviceApp = upload
	test.Groups[0].script = nil
	if err := q.runner.restoreManagedTestRuntime(test); err != nil {
		t.Fatal(err)
	}
	if got := test.Groups[0]; got.script == nil || got.DeviceApp == nil || got.DeviceApp.Ref != "bs://kept" || got.shippedScript().Config.Appium.App.Ref != "bs://kept" {
		t.Fatalf("recompiled group = %+v", got.DeviceApp)
	}
}

// Changing a queued group's settings keeps its upload unless they name
// another app.
func TestGroupSettingsEditKeepsTheUploadedApp(t *testing.T) {
	for name, tc := range map[string]struct {
		settings *RuntimeSettingsOverride
		field    string
		kept     bool
	}{
		"pacing":      {&RuntimeSettingsOverride{Pacing: &dsl.PacingConfig{Type: "fixed_delay", DelayMs: 2000}}, "pacing", true},
		"another app": {&RuntimeSettingsOverride{Appium: &dsl.AppiumConfig{App: dsl.AppiumAppConfig{Ref: "bs://next"}}, OverrideFields: []string{"appium.app.ref"}}, "appium", false},
	} {
		t.Run(name, func(t *testing.T) {
			q := newDeviceAppQueue(t, &fakeDeviceCloud{})
			run := q.deviceRun(t, "shop")
			q.runner.mu.Lock()
			test := q.runner.tests[run.ID]
			group := test.Groups[0].Name
			test.Groups[0].DeviceApp = &DeviceAppUpload{Provider: "browserstack", Ref: "bs://kept", SHA256: test.Groups[0].script.Config.Appium.App.File.SHA256}
			q.runner.mu.Unlock()
			if _, err := q.runner.UpdateTestGroupRuntimeSettings(run.ID, group, mustGroupSettingsRevision(t, q.runner, run.ID, group), tc.settings, []string{tc.field}); err != nil {
				t.Fatal(err)
			}
			q.runner.mu.RLock()
			defer q.runner.mu.RUnlock()
			if got := q.runner.tests[run.ID].Groups[0].DeviceApp; (got != nil) != tc.kept {
				t.Fatalf("app = %+v, want kept = %v", got, tc.kept)
			}
		})
	}
}

// The time a run spends uploading is taken from the time to its stop_at.
func TestStopAtCountsTheAppUpload(t *testing.T) {
	cloud := newGatedDeviceCloud()
	runner, test := startDeviceAppRun(t, cloud, false)
	stopAt := time.Now().UTC().Add(4 * time.Second)
	runner.mu.Lock()
	managed := runner.tests[test.ID]
	managed.StopAt = &stopAt
	// The run fails at its first session instead of calling a real cloud.
	for _, script := range []*dsl.Script{managed.Groups[0].script, managed.groupSpecs[0].Script} {
		script.Config.Appium.ServerURL = "http://127.0.0.1:1/wd/hub"
	}
	runner.mu.Unlock()
	if err := runner.StartTest(test.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cloud.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no upload started")
	}
	time.Sleep(time.Until(stopAt.Add(-2 * time.Second)))
	close(cloud.gate)
	eventually(t, "the run to be shortened to the time left", func() bool {
		runner.mu.RLock()
		defer runner.mu.RUnlock()
		return managed.Duration > 0 && managed.Duration <= 2*time.Second
	})
	waitForStatusAny(t, runner, test.ID, 15*time.Second, "FAILED", "COMPLETE", "STOPPED", "ABORTED")

	later := time.Now().UTC().Add(20 * time.Second)
	run := &ManagedTest{ID: "settle", Status: "INITIALIZING", Duration: time.Minute, StopAt: &later}
	if err := runner.settleStopAtDuration(run, "startup"); err != nil || run.Duration >= time.Minute || run.Duration <= 0 {
		t.Fatalf("duration = %s, %v", run.Duration, err)
	}
}
