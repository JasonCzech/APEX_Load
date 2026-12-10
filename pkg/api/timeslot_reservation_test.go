package api

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

// failingReservationStore makes every reservation lookup error, to exercise the
// fail-closed admission path.
type failingReservationStore struct{ err error }

func (f failingReservationStore) GetCapacityReservation(string) (*storage.CapacityReservation, error) {
	return nil, f.err
}

func (f failingReservationStore) UpdateCapacityReservationBinding(string, *string, *string, time.Time) (bool, error) {
	return false, f.err
}

func (f failingReservationStore) ClearCapacityReservationBinding(string, string, time.Time) (bool, error) {
	return false, f.err
}

func (f failingReservationStore) ListCapacityReservationsByTimeRange(string, time.Time, time.Time) ([]*storage.CapacityReservation, error) {
	return nil, f.err
}

func reservedInt(v int) *int       { return &v }
func reservedStr(v string) *string { return &v }

func TestTimeslotReservedGeneratorsAvoidsCeilingOverflow(t *testing.T) {
	settings := defaultSystemSettings(1)
	settings.CapacityPlanning.Generator.MaxVUsers = 10000
	vusers := math.MaxInt
	reservation := &storage.CapacityReservation{
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &vusers},
	}
	want := 1 + (math.MaxInt-1)/settings.CapacityPlanning.Generator.MaxVUsers
	if got := timeslotReservedGenerators(settings, reservation); got != want {
		t.Fatalf("reserved generators = %d, want %d", got, want)
	}
}

func storeBackedRunner(t *testing.T) (*TestRunner, *storage.SQLiteStore) {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Now().UTC()
	if err := store.SaveProject(&storage.Project{ID: "proj-a", Name: "Project A", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	runner := NewTestRunner(100, NewHub(), store)
	runner.StoreScript(&dsl.Script{
		ID: "script-1", Name: "S", Protocol: "http", Version: "1", ProjectID: "proj-a",
		Actions: []dsl.Action{{Name: "Home", Type: "GET", Target: "/"}},
	})
	return runner, store
}

func approvedTimeslot(now time.Time) *storage.CapacityReservation {
	return &storage.CapacityReservation{
		ID: "ts-1", ProjectID: "proj-a",
		StartAt: now.Add(-time.Hour), EndAt: now.Add(time.Hour),
		ApprovalState:     "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: reservedInt(1000)},
	}
}

func TestCreateTestBindsTimeslot(t *testing.T) {
	runner, store := storeBackedRunner(t)
	if err := store.SaveCapacityReservation(approvedTimeslot(time.Now())); err != nil {
		t.Fatalf("save timeslot: %v", err)
	}
	tid := "ts-1"
	test, err := runner.CreateTest(CreateTestRequest{
		Name: "T", Duration: "10m", ScriptID: "script-1", VUsers: 100, ProjectID: "proj-a", TimeslotID: &tid,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	if test.TimeslotID == nil || *test.TimeslotID != "ts-1" {
		t.Fatalf("test.TimeslotID = %v, want ts-1", test.TimeslotID)
	}
	reloaded, err := store.GetCapacityReservation("ts-1")
	if err != nil {
		t.Fatalf("get timeslot: %v", err)
	}
	if reloaded.BoundTestID == nil || *reloaded.BoundTestID != test.ID {
		t.Fatalf("timeslot not bound to the test: %v", reloaded.BoundTestID)
	}
}

func TestManualStartUsesActualTimeForFutureCapacityTimeslot(t *testing.T) {
	for _, testCase := range []struct {
		name          string
		reserveWindow bool
		wantStatus    string
	}{
		{name: "scheduled", wantStatus: "SCHEDULED"},
		{name: "reserved", reserveWindow: true, wantStatus: "RESERVED"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			runner, store := storeBackedRunner(t)
			futureStart := ceilToNextQuarterHour(time.Now().UTC().Add(time.Hour))
			slotID := "future-slot-" + testCase.name
			if err := saveBoundReservationFixture(store, &storage.CapacityReservation{
				ID: slotID, ProjectID: "proj-a", StartAt: futureStart, EndAt: futureStart.Add(time.Hour),
				ApprovalState:     "approved",
				RequestedCapacity: &storage.CapacityReservationRequest{VUsers: reservedInt(100)},
			}); err != nil {
				t.Fatalf("SaveCapacityReservation: %v", err)
			}
			created, err := runner.CreateTest(CreateTestRequest{
				Name: "Future " + testCase.name, Duration: "10m", ScriptID: "script-1", VUsers: 10, ProjectID: "proj-a",
				ScheduledStartAt: &futureStart, ReserveLaunchWindow: testCase.reserveWindow, TimeslotID: &slotID,
			})
			if err != nil {
				t.Fatalf("CreateTest: %v", err)
			}
			if created.Status != testCase.wantStatus {
				t.Fatalf("created status = %q, want %q", created.Status, testCase.wantStatus)
			}
			started := make(chan string, 1)
			runner.setExecutionBackend(&scheduleExecutionBackend{started: started})
			if err := runner.StartTest(created.ID); err == nil || !strings.Contains(err.Error(), "no longer fits") {
				t.Fatalf("early StartTest error = %v, want actual-time timeslot rejection", err)
			}
			select {
			case id := <-started:
				t.Fatalf("future-slot test %q dispatched early", id)
			case <-time.After(100 * time.Millisecond):
			}
			current, _ := runner.GetTest(created.ID)
			if current.Status != testCase.wantStatus {
				t.Fatalf("status after rejected early start = %q, want %q", current.Status, testCase.wantStatus)
			}
		})
	}
}

func TestSaveNewManagedTestWithTimeslotIsIdempotentForSameMaterialization(t *testing.T) {
	runner, store := storeBackedRunner(t)
	if err := store.SaveCapacityReservation(approvedTimeslot(time.Now())); err != nil {
		t.Fatalf("save timeslot: %v", err)
	}
	tid := "ts-1"
	test, err := runner.CreateTest(CreateTestRequest{
		Name: "T", Duration: "10m", ScriptID: "script-1", VUsers: 100, ProjectID: "proj-a", TimeslotID: &tid,
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	leaseTerm, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	if err := runner.saveNewManagedTestRecordWithTerm(test, leaseTerm); err != nil {
		t.Fatalf("idempotent save: %v", err)
	}
	reservation, err := store.GetCapacityReservation(tid)
	if err != nil {
		t.Fatalf("GetCapacityReservation: %v", err)
	}
	if reservation.BoundTestID == nil || *reservation.BoundTestID != test.ID {
		t.Fatalf("bound test = %v, want %s", reservation.BoundTestID, test.ID)
	}
}

func TestCreateTestTimeslotStrictRejects(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*storage.CapacityReservation)
		wantErr string
	}{
		{"unapproved", func(ts *storage.CapacityReservation) { ts.ApprovalState = "pending" }, "approved"},
		{"wrong project", func(ts *storage.CapacityReservation) { ts.ProjectID = "proj-other" }, "different project"},
		{"capacity short", func(ts *storage.CapacityReservation) {
			ts.RequestedCapacity = &storage.CapacityReservationRequest{VUsers: reservedInt(50)}
		}, "reserves only"},
		{"window too small", func(ts *storage.CapacityReservation) { ts.EndAt = time.Now().Add(2 * time.Minute) }, "does not fit"},
		{"already bound", func(ts *storage.CapacityReservation) { ts.BoundTestID = reservedStr("other-test") }, "no longer bindable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner, store := storeBackedRunner(t)
			ts := approvedTimeslot(time.Now())
			tc.mutate(ts)
			saveReservationProjects(t, store, ts.ProjectID)
			if err := saveBoundReservationFixture(store, ts); err != nil {
				t.Fatalf("save timeslot: %v", err)
			}
			tid := "ts-1"
			_, err := runner.CreateTest(CreateTestRequest{
				Name: "T", Duration: "10m", ScriptID: "script-1", VUsers: 100, ProjectID: "proj-a", TimeslotID: &tid,
			})
			if err == nil {
				t.Fatalf("expected create to fail (%s)", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want contains %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestReservationAdmissionFailsClosedOnLookupError(t *testing.T) {
	runner, _ := storeBackedRunner(t)
	runner.settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators = 10
	// Swap in a store whose reservation lookup always errors (e.g. SQLITE_BUSY).
	runner.reservationStore = failingReservationStore{err: errors.New("database is locked")}

	test := &ManagedTest{ID: "x", ProjectID: "project-b", TotalVUsers: 100, Status: "QUEUED",
		CapacityAdvisory: &CapacityAdvisory{RecommendedGenerators: 4}}

	blocked, reason := evaluateReservedCapacityBlockWithLoadedEvidenceForTest(t, runner, test, "")

	if !blocked {
		t.Fatal("admission must fail CLOSED (hold the test) when the reservation lookup errors")
	}
	if !strings.Contains(reason, "reservation state") {
		t.Fatalf("reason = %q, want a transient reservation-state hold", reason)
	}
}

func TestReservationAwareAdmissionBlocksOtherTenant(t *testing.T) {
	runner, store := storeBackedRunner(t)
	runner.settings.CapacityPlanning.Availability.ConfiguredAvailableGenerators = 10
	now := time.Now()
	// project-a holds an approved, bound timeslot reserving 8 of 10 generators.
	saveReservationProjects(t, store, "project-a")
	if err := saveBoundReservationFixture(store, &storage.CapacityReservation{
		ID: "ts-a", ProjectID: "project-a", StartAt: now.Add(-time.Hour), EndAt: now.Add(time.Hour),
		ApprovalState: "approved", BoundTestID: reservedStr("a-test"),
		RequestedCapacity: &storage.CapacityReservationRequest{Generators: reservedInt(8)},
	}); err != nil {
		t.Fatalf("save timeslot: %v", err)
	}

	testB := &ManagedTest{ID: "b-test", ProjectID: "project-b", TotalVUsers: 100, Status: "QUEUED", CapacityAdvisory: &CapacityAdvisory{RecommendedGenerators: 4}}
	testA := &ManagedTest{ID: "a2", ProjectID: "project-a", TotalVUsers: 100, Status: "QUEUED", CapacityAdvisory: &CapacityAdvisory{RecommendedGenerators: 4}}

	blockedB, reason := evaluateReservedCapacityBlockWithLoadedEvidenceForTest(t, runner, testB, "")
	blockedA, _ := evaluateReservedCapacityBlockWithLoadedEvidenceForTest(t, runner, testA, "")

	if !blockedB {
		t.Fatal("project-b should be blocked: project-a's bound timeslot reserves 8 of 10 generators (shared=2 < 4)")
	}
	if !strings.Contains(reason, "shared generator capacity") {
		t.Fatalf("block reason = %q", reason)
	}
	if blockedA {
		t.Fatal("project-a holds the reservation and should admit its own run")
	}

	// Control: release and reject the timeslot before deleting it. Approved or
	// bound reservations are intentionally protected from destructive deletion.
	if changed, err := store.ClearCapacityReservationBinding("ts-a", "a-test", time.Now().UTC()); err != nil || !changed {
		t.Fatalf("clear timeslot binding = %v, %v", changed, err)
	}
	if changed, err := store.UpdateCapacityReservationApprovalState("ts-a", []string{"approved"}, "rejected", time.Now().UTC()); err != nil || !changed {
		t.Fatalf("reject timeslot = %v, %v", changed, err)
	}
	if err := store.DeleteCapacityReservation("ts-a"); err != nil {
		t.Fatalf("delete timeslot: %v", err)
	}
	stillBlocked, _ := evaluateReservedCapacityBlockWithLoadedEvidenceForTest(t, runner, testB, "")
	if stillBlocked {
		t.Fatal("with no bound timeslot, project-b should admit")
	}
}

// countingCapacityBindingListStore counts the bulk reciprocal-binding query the
// HA list-read refresh issues, so a request burst can be measured.
type countingCapacityBindingListStore struct {
	storage.Store
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *countingCapacityBindingListStore) ListTestCapacityBindings(testIDs []string) ([]storage.TestCapacityBindingState, error) {
	if s.calls.Add(1) == 1 {
		s.once.Do(func() { close(s.entered) })
		<-s.release
	}
	return s.Store.(interface {
		ListTestCapacityBindings([]string) ([]storage.TestCapacityBindingState, error)
	}).ListTestCapacityBindings(testIDs)
}

// TestCapacityBindingHAListRefreshCoalescesRequestBurst pins the coalescing
// contract of refreshCapacityBindingsForHAListRead now that it runs on the
// shared haRefreshCoalescer: concurrent list reads issue one reciprocal-binding
// query, and a later sequential read still issues a fresh one so it can observe
// a cross-replica mutation.
func TestCapacityBindingHAListRefreshCoalescesRequestBurst(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "coalesce-bindings.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer base.Close()
	store := &countingCapacityBindingListStore{
		Store:   base,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	releaseQuery := sync.OnceFunc(func() { close(store.release) })
	defer releaseQuery()
	now := time.Now().UTC()
	if err := base.SaveTest(&storage.TestRecord{
		ID: "coalesce-test", Name: "coalesce", Status: "QUEUED", ProjectID: storage.DefaultProjectID,
		StartTime: now, Duration: int64(10 * time.Minute), Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	leadership := newExecutionLeadership(base, "coalesce-follower")
	runner := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(leadership))

	const callers = 20
	var group sync.WaitGroup
	group.Add(callers)
	for range callers {
		go func() {
			defer group.Done()
			runner.refreshCapacityBindingsForHAListRead()
		}()
	}
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no caller reached the reciprocal-binding query")
	}
	// Hold the query open until every other caller has provably parked on the
	// shared refresh rather than queueing its own.
	awaitRefreshParked(t, &runner.capacityBindingRefresh, callers-1)
	releaseQuery()
	group.Wait()
	if got := store.calls.Load(); got != 1 {
		t.Fatalf("ListTestCapacityBindings calls during the burst = %d, want 1", got)
	}

	runner.refreshCapacityBindingsForHAListRead()
	if got := store.calls.Load(); got != 2 {
		t.Fatalf("ListTestCapacityBindings calls after a sequential read = %d, want 2", got)
	}
}
