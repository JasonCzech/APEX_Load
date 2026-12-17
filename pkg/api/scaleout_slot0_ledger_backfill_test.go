package api

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// M1: a run started with scale-out off has no quota ledger row. When the
// primary later takes slot 0 with scale-out on, it writes the row at the
// admission figure (not the stored workload's ceiling) before admitting work,
// so a scale-out start counts it.
func TestScaleOutSlotZeroBackfillsLedgerOfFlagOffRuns(t *testing.T) {
	sqlStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "m1.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlStore.Close() })
	now := time.Now().UTC().Truncate(time.Microsecond)
	const projectID = "proj-m1"
	if err := sqlStore.SaveProject(&storage.Project{ID: projectID, Name: "M1", Settings: storage.ProjectSettings{MaxVUsers: 10, MaxConcurrentTests: 5}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	newRun := func(id string, vusers int) *ManagedTest {
		return &ManagedTest{
			ID: id, RefKey: "ref-" + id, ProjectID: projectID, Name: id, Status: "PENDING", CreatedAt: now,
			Duration: time.Minute, TotalVUsers: vusers, placementState: "unbound",
			Groups: []TestGroup{{Name: "g1", VUsers: vusers}},
		}
	}
	// A traffic profile drives "mapped" (peak 3); the two static staged
	// groups run one after the other. Admission counts their time-overlapped
	// peak (3 + 4 = 7); the stored workload's ceiling adds both (3 + 4 + 4).
	profiledRun := func(id string) *ManagedTest {
		hold := []storage.LoadStage{{Type: "hold", Duration: "10s", TargetVUsers: 4}}
		return &ManagedTest{
			ID: id, RefKey: "ref-" + id, ProjectID: projectID, Name: id, Status: "PENDING", CreatedAt: now,
			Duration: 20 * time.Second, TotalVUsers: 9, placementState: "unbound",
			Groups: []TestGroup{
				{Name: "mapped", VUsers: 1},
				{Name: "wave-1", VUsers: 4, Stages: hold},
				{Name: "wave-2", VUsers: 4, StartOffset: "10s", Stages: hold},
			},
			TrafficProfile: &TrafficProfile{RuntimeTarget: "vusers", Mappings: []TrafficProfileMapping{{GroupName: "mapped", PeakTarget: 3}}},
		}
	}
	const storedCeiling = 11

	// Both runners are built before the start: a runner built later loads
	// the stored tests and, without a lease at construction, fails an
	// in-flight start as interrupted.
	flagOff := NewTestRunner(10, NewHub(), sqlStore)
	primary := NewTestRunner(10, NewHub(), sqlStore)
	t.Cleanup(primary.beginShutdown)

	// Scale-out off: the start writes no ledger row.
	running := profiledRun("t-m1-flagoff")
	if err := sqlStore.SaveTest(buildManagedTestRecord(running)); err != nil {
		t.Fatal(err)
	}
	running.Status, running.placementState = "INITIALIZING", "in_window"
	flagOff.mu.Lock()
	flagOff.tests[running.ID] = running
	flagOff.mu.Unlock()
	if err := flagOff.saveManagedTestStartRecord(running); err != nil {
		t.Fatalf("scale-out off start: %v", err)
	}
	if q, qErr := sqlStore.GetTestQuotaReservation(context.Background(), running.ID); !errors.Is(qErr, sql.ErrNoRows) {
		t.Fatalf("fixture: scale-out off start ledger = (%+v, %v), want no row", q, qErr)
	}

	// Scale-out on: the primary takes slot 0 and has the run loaded
	// (reloadAndReconcile loads it before its backfill step).
	if rec, err := sqlStore.GetTest(running.ID); err != nil || rec.Status != "INITIALIZING" {
		t.Fatalf("fixture: stored run = (%+v, %v), want INITIALIZING", rec, err)
	}
	primary.scaleOutEnabled = true
	leader := newExecutionLeadership(sqlStore, "m1-primary")
	leader.tick()
	t.Cleanup(leader.relinquish)
	primary.leadership = leader
	primary.durableExecutionFence = true
	loaded := profiledRun(running.ID)
	loaded.Status, loaded.placementState = "RUNNING", "in_window"
	primary.mu.Lock()
	primary.tests[loaded.ID] = loaded
	primary.mu.Unlock()
	figure := primary.admissionQuotaVUsers(loaded)
	if figure <= 0 || figure >= storedCeiling {
		t.Fatalf("fixture: admission figure %d must differ from (and be below) the stored ceiling %d", figure, storedCeiling)
	}
	if err := primary.backfillSlotZeroQuotaLedger(); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	q, err := sqlStore.GetTestQuotaReservation(context.Background(), running.ID)
	if err != nil || q.ReservedVUsers != figure || q.ExecutionSlot != 0 || q.State != "active" || q.ProjectID != projectID {
		t.Fatalf("backfilled ledger row = (%+v, %v), want an active slot-0 row of %d VUsers", q, err, figure)
	}
	if rec, err := sqlStore.GetTest(running.ID); err != nil || rec.ReservedVUsers != figure {
		t.Fatalf("backfilled tests.reserved_vusers = (%+v, %v), want %d", rec, err, figure)
	}
	if err := primary.backfillSlotZeroQuotaLedger(); err != nil {
		t.Fatalf("second backfill: %v", err)
	}

	// A scale-out slot-0 start that would fit beside the run's admission
	// figure only without the backfilled row (figure + next = 11 > 10).
	next := newRun("t-m1-next", storedCeiling-figure)
	if err := sqlStore.SaveTest(buildManagedTestRecord(next)); err != nil {
		t.Fatal(err)
	}
	primary.mu.Lock()
	if err := primary.claimTestExecutionFence(next); err != nil {
		primary.mu.Unlock()
		t.Fatalf("claim fence: %v", err)
	}
	next.Status, next.placementState = "INITIALIZING", "in_window"
	primary.tests[next.ID] = next
	primary.mu.Unlock()
	if err := primary.saveManagedTestStartRecord(next); !errors.Is(err, storage.ErrTestQuotaExceeded) {
		t.Fatalf("scale-out start past the backfilled run = %v, want ErrTestQuotaExceeded", err)
	}
}

type slotZeroBackfillCountingStore struct {
	SQLiteStore *storage.SQLiteStore
	calls       atomic.Int32
	onWrite     func()
}

func (s *slotZeroBackfillCountingStore) BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx context.Context, ownerID string, generation uint64, figures map[string]int) (bool, int, error) {
	s.calls.Add(1)
	s.onWrite()
	return s.SQLiteStore.BackfillSlotZeroQuotaReservationsIfLeaseHeld(ctx, ownerID, generation, figures)
}

// M1: slot-0 acquisition recovery runs the backfill with scale-out on, before
// CI recovery and pending promotion can start a run, and never with it off.
func TestReloadAndReconcileBackfillsSlotZeroLedgerOnlyWithScaleOut(t *testing.T) {
	for _, scaleOut := range []bool{true, false} {
		raw, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "m1-hook.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		store := &slotZeroBackfillCountingStore{SQLiteStore: raw}
		runner := NewTestRunner(10, NewHub(), sqliteOverlay(store))
		t.Cleanup(runner.beginShutdown)
		store.onWrite = func() {
			if runner.durableWritesInFlight.Load() == 0 {
				t.Error("backfill was invisible to the durable write gauge")
			}
		}
		runner.scaleOutEnabled = scaleOut
		leader := newExecutionLeadership(raw, "m1-hook")
		leader.tick()
		t.Cleanup(leader.relinquish)
		runner.leadership = leader
		runner.durableExecutionFence = true
		var steps []string
		runner.acquireRecoveryStepHook = func(step string) { steps = append(steps, step) }
		if err := runner.reloadAndReconcile(); err != nil {
			t.Fatalf("scale-out=%v reloadAndReconcile: %v", scaleOut, err)
		}
		if runner.durableWritesInFlight.Load() != 0 {
			t.Fatal("backfill left a durable write in flight")
		}
		want := int32(0)
		wantSteps := []string{"ci_snapshot_cleanup", "ci_recovery", "pending_promotion"}
		if scaleOut {
			want = 1
			wantSteps = append([]string{"quota_ledger_backfill"}, wantSteps...)
		}
		if got := store.calls.Load(); got != want {
			t.Fatalf("scale-out=%v backfill calls = %d, want %d", scaleOut, got, want)
		}
		if !slices.Equal(steps, wantSteps) {
			t.Fatalf("scale-out=%v recovery steps = %v, want %v", scaleOut, steps, wantSteps)
		}
	}
}
