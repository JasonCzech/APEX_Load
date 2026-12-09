//go:build postgres_integration

package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/protocol"
)

func openRawPostgresDBForTest(t *testing.T, scopedURL string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", scopedURL)
	if err != nil {
		t.Fatalf("sql.Open pgx: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOwnershipSafeguardsPostgres(t *testing.T) {
	pg, scopedURL := newPostgresTestStore(t, "ownership_safeguards")
	s := pg.SQLiteStore
	rawDB := openRawPostgresDBForTest(t, scopedURL)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Worker lease requires an existing primary lease row with slot_aware = TRUE.
	if acquired, _, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-1", now, time.Minute); err == nil || acquired {
		t.Fatalf("worker lease acquired without primary slot_aware row: acquired=%v err=%v", acquired, err)
	}

	// Acquire primary lease (slot 0) through the slot-aware store, then worker lease (slot 1).
	held0, term0, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-owner", now, time.Minute)
	if err != nil || !held0 || term0 == nil || !term0.SlotAware {
		t.Fatalf("acquire primary lease: held=%v term=%+v err=%v", held0, term0, err)
	}
	held1, term1, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-1-owner", now, time.Minute)
	if err != nil || !held1 || term1 == nil || !term1.SlotAware {
		t.Fatalf("acquire worker lease: held=%v term=%+v err=%v", held1, term1, err)
	}

	// Create one slot-0 test and one slot-1 test, each with initial provenance.
	slot0Test := &TestRecord{
		ID:        "run-slot-0",
		RefKey:    "run-slot-0",
		Name:      "slot0",
		ProjectID: DefaultProjectID,
		StartTime: now,
		StartedAt: &now,
		Status:    "RUNNING",
		Groups:    []any{},
	}
	slot1Test := &TestRecord{
		ID:        "run-slot-1",
		RefKey:    "run-slot-1",
		Name:      "slot1",
		ProjectID: DefaultProjectID,
		StartTime: now.Add(time.Second),
		StartedAt: ptrTime(now.Add(time.Second)),
		Status:    "QUEUED",
		Groups:    []any{},
	}
	for _, rec := range []*TestRecord{slot0Test, slot1Test} {
		if err := s.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest %s: %v", rec.ID, err)
		}
		prov, _ := json.Marshal(map[string]any{"run_incarnation": "inc-" + rec.ID})
		if ok, err := s.SaveTestInitialProvenance(rec.ID, DefaultProjectID, string(prov)); err != nil || !ok {
			t.Fatalf("SaveTestInitialProvenance %s: ok=%v err=%v", rec.ID, ok, err)
		}
	}
	if ok, err := s.SetTestExecutionSlot(ctx, slot1Test.ID, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot: ok=%v err=%v", ok, err)
	}
	reloaded1, err := s.GetTest(slot1Test.ID)
	if err != nil || reloaded1.ExecutionSlot != 1 {
		t.Fatalf("reloaded slot-1 test = %+v (err=%v), want ExecutionSlot=1", reloaded1, err)
	}
	// Full-row saves never clobber execution_slot.
	reloaded1.ExecutionSlot = 0
	if ok, err := s.SaveTestIfLeaseHeld(reloaded1, "controller-execution-slot-1", term1.OwnerID); err != nil || !ok {
		t.Fatalf("SaveTestIfLeaseHeld slot-1 own row: ok=%v err=%v", ok, err)
	}
	if check, err := s.GetTest(slot1Test.ID); err != nil || check.ExecutionSlot != 1 {
		t.Fatalf("SaveTestIfLeaseHeld overwrote execution_slot: %+v err=%v", check, err)
	}
	reloaded1.ExecutionSlot = 0
	if ok, err := s.SaveTestWithRunMonitors(reloaded1, "controller-execution-slot-1", term1.OwnerID, false); err != nil || !ok {
		t.Fatalf("SaveTestWithRunMonitors slot-1 own row: ok=%v err=%v", ok, err)
	}
	if check, err := s.GetTest(slot1Test.ID); err != nil || check.ExecutionSlot != 1 {
		t.Fatalf("SaveTestWithRunMonitors overwrote execution_slot: %+v err=%v", check, err)
	}

	// Cross-slot fencing: slot-1 holder is refused on slot-0 row; slot-0 holder is refused on active slot-1 row.
	t.Run("CrossSlotStatementFencing", func(t *testing.T) {
		if ok, err := s.SaveTestIfLeaseHeld(slot0Test, "controller-execution-slot-1", term1.OwnerID); err != nil || ok {
			t.Fatalf("slot-1 saved slot-0 test: ok=%v err=%v", ok, err)
		}
		if ok, err := s.SaveTestIfLeaseHeld(slot1Test, ExecutionLeaseName, term0.OwnerID); err != nil || ok {
			t.Fatalf("slot-0 saved slot-1 test: ok=%v err=%v", ok, err)
		}

		res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(slot0Test.ID, "FAILED", &now, "bad", "controller-execution-slot-1", term1.OwnerID)
		if err != nil || res != TestStatusTransitionFenced {
			t.Fatalf("slot-1 updated slot-0 status: %v %v", res, err)
		}
		res, err = s.UpdateTestStatusIfActiveAndLeaseHeld(slot1Test.ID, "FAILED", &now, "bad", ExecutionLeaseName, term0.OwnerID)
		if err != nil || res != TestStatusTransitionFenced {
			t.Fatalf("slot-0 updated slot-1 status: %v %v", res, err)
		}

		res, err = s.TransitionTestToPending(TestPendingTransition{
			ID:                       slot1Test.ID,
			RefKey:                   slot1Test.RefKey,
			ProjectID:                DefaultProjectID,
			StartTime:                slot1Test.StartTime,
			ExpectedStatus:           "QUEUED",
			PendingSince:             now,
			ExecutionLeaseName:       ExecutionLeaseName,
			ExecutionLeaseOwnerID:    term0.OwnerID,
			ExecutionLeaseGeneration: term0.Generation,
		})
		if err != nil || res != TestStatusTransitionFenced {
			t.Fatalf("slot-0 transitioned slot-1 pending: %v %v", res, err)
		}

		if ok, err := s.AdvanceTestExecutionGenerationIfLeaseTermHeld(slot0Test.ID, "controller-execution-slot-1", term1.OwnerID, term1.Generation); err != nil || ok {
			t.Fatalf("slot-1 advanced slot-0 generation: %v %v", ok, err)
		}
		if res, err := s.CompareAndSwapTestContinuityCheckpointIfLeaseHeld(slot0Test.ID, "", `{"version":1}`, "controller-execution-slot-1", term1.OwnerID); err != nil || res != TestStatusTransitionFenced {
			t.Fatalf("slot-1 wrote slot-0 continuity: %v %v", res, err)
		}

		ok, err := s.SaveTelemetryCheckpoint(TelemetryCheckpointWrite{
			ID:             slot0Test.ID,
			RunIncarnation: "inc-" + slot0Test.ID,
			ProjectID:      DefaultProjectID,
			StartTime:      slot0Test.StartTime,
			Generation:     term1.Generation,
			LeaseName:      "controller-execution-slot-1",
			LeaseOwnerID:   term1.OwnerID,
			Revision:       1,
			Payload:        `{"rev":1}`,
		})
		if err != nil || ok {
			t.Fatalf("slot-1 wrote slot-0 telemetry checkpoint: %v %v", ok, err)
		}

		if _, saved, err := s.PrepareRunArchiveCollection(slot0Test.ID, DefaultProjectID, slot0Test.StartTime, map[string]string{"g:1": strings.Repeat("a", 64)}, "controller-execution-slot-1", term1.OwnerID); err != nil || saved {
			t.Fatalf("slot-1 prepared slot-0 archive collection: saved=%v err=%v", saved, err)
		}

		claim0 := PodCapacityReservation{
			Target:        "gen-slot0:9091",
			TestID:        slot0Test.ID,
			Incarnation:   "pod-1",
			ReservationID: "res-0",
			ModelVersion:  protocol.CapacityReservationModel,
			Generation:    term1.Generation,
			Revision:      1,
			Budget:        protocol.CapacityVector{VUsers: 10},
			Demand:        protocol.CapacityVector{VUsers: 10},
			State:         "pending",
		}
		if err := s.ReservePodCapacity([]PodCapacityReservation{claim0}, "controller-execution-slot-1", term1.OwnerID, term1.Generation); err == nil {
			t.Fatal("slot-1 reserved pod capacity for slot-0 test")
		}
		if err := s.TransitionPodCapacity("gen-slot1:9091", "missing-test-for-worker", "pod-1", "res-1", "committed", "controller-execution-slot-1", term1.OwnerID, term1.Generation); err == nil || !strings.Contains(err.Error(), "slot fenced") {
			t.Fatalf("slot-1 committed pod capacity for missing test row = %v, want slot fenced error", err)
		}
		if err := s.TransitionPodCapacity("gen-slot0:9091", slot0Test.ID, "pod-1", "res-0", "released", "controller-execution-slot-1", term1.OwnerID, term1.Generation); err == nil || !strings.Contains(err.Error(), "slot fenced") {
			t.Fatalf("slot-1 released pod capacity for slot-0 test row = %v, want slot fenced error", err)
		}
		if err := s.TransitionPodCapacity("gen-slot1:9091", "missing-test-for-worker", "pod-1", "res-1", "released", "controller-execution-slot-1", term1.OwnerID, term1.Generation); err != nil {
			t.Fatalf("slot-1 idempotent release for missing test row = %v, want nil", err)
		}

		// Monitor batch on slot-0 run cannot be accepted under slot-1 lease.
		jobSpec := &RunMonitorJob{
			ID:         "mon-job-0",
			ProjectID:  DefaultProjectID,
			RunID:      slot0Test.ID,
			ScenarioID: "sc-1",
			State:      "collecting",
			ExpiresAt:  now.Add(time.Hour),
			StartedAt:  now,
			Source:     MonitorSource{ID: "src-0", Pack: monitorprovider.PackPrometheusQuery, CollectorID: "col-0"},
		}
		jobRaw, _ := json.Marshal(jobSpec)
		jobValues, err := runMonitorJobPayloadValues(string(jobRaw))
		if err != nil {
			t.Fatalf("runMonitorJobPayloadValues: %v", err)
		}
		if _, err := s.db.Exec(`INSERT INTO run_monitor_jobs (id, project_id, test_id, collector_id, state, next_sequence, expires_at, source_id, management_config_key, `+runMonitorJobPayloadColumns+`) VALUES (?, ?, ?, ?, 'collecting', 0, ?, ?, NULL, ?, ?, ?, ?)`,
			joinArgs([]any{jobSpec.ID, DefaultProjectID, slot0Test.ID, "col-0", now.Add(time.Hour), jobSpec.Source.ID}, jobValues)...); err != nil {
			t.Fatalf("insert run_monitor_jobs: %v", err)
		}
		if err := s.AcceptProviderMonitorBatch(DefaultProjectID, "col-0", MonitorBatchReceipt{
			JobID:      jobSpec.ID,
			Sequence:   0,
			Digest:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			ReceivedAt: now,
		}, ProviderMonitorBatch{}, "controller-execution-slot-1", term1.OwnerID, term1.Generation); err == nil {
			t.Fatal("slot-1 accepted provider monitor batch for slot-0 test")
		}
	})

	// Live-table and rendezvous persistence must match the referenced test's execution_slot.
	t.Run("LiveTablesAndRendezvousSlotFencing", func(t *testing.T) {
		liveTerm0 := LiveTableExecutionTerm{LeaseName: ExecutionLeaseName, OwnerID: term0.OwnerID, Generation: term0.Generation}
		liveTerm1 := LiveTableExecutionTerm{LeaseName: "controller-execution-slot-1", OwnerID: term1.OwnerID, Generation: term1.Generation}

		rec1 := LiveTableRecord{
			ID:             "live-slot1-tbl",
			TestID:         slot1Test.ID,
			ProjectID:      DefaultProjectID,
			RunIncarnation: "inc-" + slot1Test.ID,
			Alias:          "orders",
			Profile:        "native",
			Durability:     "durable",
			SeedDigest:     strings.Repeat("b", 64),
			SeedMetadata:   `{"v":1}`,
		}
		rec0OnSlot1 := rec1
		rec0OnSlot1.ID = "live-slot0-wrong"
		rec0OnSlot1.TestID = slot0Test.ID
		rec0OnSlot1.RunIncarnation = "inc-" + slot0Test.ID
		if _, err := s.InitializeLiveTable(ctx, rec0OnSlot1, []byte("cp0"), liveTerm1); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-1 initialized live table for slot-0 test = %v, want ErrLiveTableFenced", err)
		}
		if _, err := s.InitializeLiveTable(ctx, rec1, []byte("cp1"), liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 initialized live table for slot-1 test = %v, want ErrLiveTableFenced", err)
		}
		if _, err := s.InitializeLiveTable(ctx, rec1, []byte("cp1"), liveTerm1); err != nil {
			t.Fatalf("slot-1 InitializeLiveTable(own slot) = %v, want nil", err)
		}
		if err := s.ClaimLiveTable(ctx, rec1.ID, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 ClaimLiveTable(slot-1 table) = %v, want ErrLiveTableFenced", err)
		}
		if err := s.ClaimLiveTable(ctx, rec1.ID, liveTerm1); err != nil {
			t.Fatalf("slot-1 ClaimLiveTable(own slot) = %v, want nil", err)
		}
		if err := s.CloseLiveTable(ctx, rec1.ID, 0, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 CloseLiveTable(slot-1 table) = %v, want ErrLiveTableFenced", err)
		}
		if err := s.CloseLiveTable(ctx, rec1.ID, 0, liveTerm1); err != nil {
			t.Fatalf("slot-1 CloseLiveTable(own slot) = %v, want nil", err)
		}

		rdvWrong := RendezvousRecord{RunID: slot0Test.ID, Group: "g1", ProjectID: DefaultProjectID, Snapshot: []byte(`{"r":0}`)}
		if err := s.InitializeRendezvous(ctx, rdvWrong, liveTerm1); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-1 InitializeRendezvous(slot-0 test) = %v, want ErrLiveTableFenced", err)
		}
		rdv1 := RendezvousRecord{RunID: slot1Test.ID, Group: "g1", ProjectID: DefaultProjectID, Snapshot: []byte(`{"r":1}`)}
		if err := s.InitializeRendezvous(ctx, rdv1, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 InitializeRendezvous(slot-1 test) = %v, want ErrLiveTableFenced", err)
		}
		if err := s.InitializeRendezvous(ctx, rdv1, liveTerm1); err != nil {
			t.Fatalf("slot-1 InitializeRendezvous(own slot) = %v, want nil", err)
		}
		if err := s.SaveRendezvous(ctx, RendezvousRecord{RunID: slot1Test.ID, Group: "g1", ProjectID: DefaultProjectID, Revision: 1, Snapshot: []byte(`{"r":2}`)}, 0, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 SaveRendezvous(slot-1 test) = %v, want ErrLiveTableFenced", err)
		}
		if err := s.SaveRendezvous(ctx, RendezvousRecord{RunID: slot1Test.ID, Group: "g1", ProjectID: DefaultProjectID, Revision: 1, Snapshot: []byte(`{"r":2}`)}, 0, liveTerm1); err != nil {
			t.Fatalf("slot-1 SaveRendezvous(own slot) = %v, want nil", err)
		}
		if _, err := s.ClaimRendezvous(ctx, slot1Test.ID, "g1", DefaultProjectID, liveTerm0); !errors.Is(err, ErrLiveTableFenced) {
			t.Fatalf("slot-0 ClaimRendezvous(slot-1 test) = %v, want ErrLiveTableFenced", err)
		}
		if _, err := s.ClaimRendezvous(ctx, slot1Test.ID, "g1", DefaultProjectID, liveTerm1); err != nil {
			t.Fatalf("slot-1 ClaimRendezvous(own slot) = %v, want nil", err)
		}
	})

	// Idle release & lease rotation scope active-test checks by execution_slot.
	t.Run("IdleReleaseAndRotationScopedBySlot", func(t *testing.T) {
		// slot1Test is QUEUED (non-executing), while slot0Test is RUNNING.
		// Slot 1 must rotate AND release idle cleanly despite slot-0 RUNNING test.
		rotated1, nextTerm1, err := s.RotateSchedulerLeaseTerm(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation, "worker-1-rotated", time.Minute, nil)
		if err != nil || !rotated1 || nextTerm1 == nil {
			t.Fatalf("RotateSchedulerLeaseTerm slot-1 while slot-0 running = %v %v", rotated1, err)
		}
		term1 = nextTerm1

		released1, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation)
		if err != nil || !released1 {
			t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle slot-1 = %v %v, want true", released1, err)
		}

		// Slot 0 refuses idle release while slot 0 run is RUNNING.
		released0, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, ExecutionLeaseName, term0.OwnerID, term0.Generation)
		if err != nil || released0 {
			t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle slot-0 = %v %v, want false", released0, err)
		}

		// Re-acquire slot 1 and make slot1Test RUNNING: now slot 1 is NOT idle.
		held1, term1, err = s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-1-running", time.Now().UTC(), time.Minute)
		if err != nil || !held1 {
			t.Fatalf("re-acquire slot-1: %v %v", held1, err)
		}
		start1 := *slot1Test
		start1.Status = "RUNNING"
		if ok, err := s.SaveTestIfLeaseHeld(&start1, "controller-execution-slot-1", term1.OwnerID); err != nil || !ok {
			t.Fatalf("mark slot-1 RUNNING: %v %v", ok, err)
		}
		released1, err = s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1.OwnerID, term1.Generation)
		if err != nil || released1 {
			t.Fatalf("slot-1 idle released while slot-1 test RUNNING: %v %v", released1, err)
		}
	})

	// DeleteTestIfLeaseHeld / DeleteProjectIfLeaseHeld / MoveTest rules.
	t.Run("PrimaryLifecycleOnWorkerSlotTests", func(t *testing.T) {
		// Primary cannot delete active slot-1 test -> LeaseFencedDeleteActive.
		res, err := s.DeleteTestIfLeaseHeld(slot1Test.ID, ExecutionLeaseName, term0.OwnerID)
		if err != nil || res != LeaseFencedDeleteActive {
			t.Fatalf("primary delete active slot-1 = %v %v, want active", res, err)
		}
		// Worker slot cannot delete projects or slot-0 tests.
		res, err = s.DeleteTestIfLeaseHeld(slot0Test.ID, "controller-execution-slot-1", term1.OwnerID)
		if err != nil || res != LeaseFencedDeleteFenced {
			t.Fatalf("worker delete slot-0 = %v %v, want fenced", res, err)
		}
		proj := &Project{ID: "worker-proj", Name: "worker-proj", CreatedAt: now, UpdatedAt: now}
		if err := s.SaveProject(proj); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
		res, err = s.DeleteProjectIfLeaseHeld(proj.ID, "controller-execution-slot-1", term1.OwnerID)
		if err != nil || res != LeaseFencedDeleteFenced {
			t.Fatalf("worker DeleteProjectIfLeaseHeld = %v %v, want fenced", res, err)
		}

		// Move a finished slot-1 test to another project, then DeleteTest & DeleteProject work.
		targetProj := &Project{ID: "dest-proj", Name: "dest-proj", CreatedAt: now, UpdatedAt: now}
		if err := s.SaveProject(targetProj); err != nil {
			t.Fatalf("SaveProject dest: %v", err)
		}
		finished := &TestRecord{
			ID:        "run-slot-1-done",
			RefKey:    "run-slot-1-done",
			Name:      "slot1-done",
			ProjectID: proj.ID,
			StartTime: now,
			Status:    "COMPLETE",
			Groups:    []any{},
		}
		if err := s.SaveTest(finished); err != nil {
			t.Fatalf("SaveTest finished: %v", err)
		}
		if ok, err := s.SetTestExecutionSlot(ctx, finished.ID, 1); err != nil || !ok {
			t.Fatalf("SetTestExecutionSlot finished: ok=%v err=%v", ok, err)
		}
		// Add an unfinished archive finalization job -> primary DeleteTestIfLeaseHeld & DeleteProjectIfLeaseHeld must block while worker slot-1 lease is live.
		if err := s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{
			TestID:      finished.ID,
			ProjectID:   proj.ID,
			IntentToken: "tok-1",
			ArchiveRecord: RunArchiveRecord{
				TestID:      finished.ID,
				CompletedAt: now,
			},
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveArchiveFinalizationJob: %v", err)
		}
		res, err = s.DeleteTestIfLeaseHeld(finished.ID, ExecutionLeaseName, term0.OwnerID)
		if err != nil || res != LeaseFencedDeleteActive {
			t.Fatalf("primary delete archiving slot-1 test = %v %v, want active", res, err)
		}
		res, err = s.DeleteProjectIfLeaseHeld(proj.ID, ExecutionLeaseName, term0.OwnerID)
		if err != nil || res != LeaseFencedDeleteActive {
			t.Fatalf("primary DeleteProjectIfLeaseHeld with archiving slot-1 test = %v %v, want active", res, err)
		}
		if err := s.DeleteArchiveFinalizationJob(finished.ID); err != nil {
			t.Fatalf("DeleteArchiveFinalizationJob: %v", err)
		}
		if err := s.MoveTest(finished.ID, nil); err != nil {
			t.Fatalf("MoveTest on COMPLETE execution_slot=1 test: %v", err)
		}
		if moved, err := s.GetTest(finished.ID); err != nil || moved.ExecutionSlot != 1 {
			t.Fatalf("moved row = %+v err=%v", moved, err)
		}
		if res, err := s.DeleteTestIfLeaseHeld(finished.ID, ExecutionLeaseName, term0.OwnerID); err != nil || res != LeaseFencedDeleteDeleted {
			t.Fatalf("primary delete finished slot-1 test = %v %v, want deleted", res, err)
		}
		_ = targetProj
		if res, err := s.DeleteProjectIfLeaseHeld(proj.ID, ExecutionLeaseName, term0.OwnerID); err != nil || res != LeaseFencedDeleteDeleted {
			t.Fatalf("primary DeleteProjectIfLeaseHeld empty proj = %v %v, want deleted", res, err)
		}
	})

	// Finish slot1Test so we can test Guard A & Guard B triggers with a raw non-slot-aware PG connection.
	t.Run("PostgresGuardAAndGuardBTriggers", func(t *testing.T) {
		end := time.Now().UTC()
		if res, err := s.UpdateTestStatusIfActiveAndLeaseHeld(slot1Test.ID, "COMPLETE", &end, "", "controller-execution-slot-1", term1.OwnerID); err != nil || res != TestStatusTransitionUpdated {
			t.Fatalf("finish slot1Test: %v %v", res, err)
		}

		// Raw connection NEVER sets apexload.slot_aware, simulating a pre-WP2.1 controller.
		// Guard A: refuses INSERT/UPDATE/DELETE on non-zero execution_slot.
		if _, err := rawDB.ExecContext(ctx, `INSERT INTO tests (id, name, project_id, start_time, status, execution_slot) VALUES ('raw-slot-1', 'raw', $1, $2, 'QUEUED', 1)`, DefaultProjectID, now); err == nil {
			t.Fatal("raw Guard A allowed INSERT with execution_slot=1")
		}
		if _, err := rawDB.ExecContext(ctx, `UPDATE tests SET name = 'hijack' WHERE id = $1`, slot1Test.ID); err == nil {
			t.Fatal("raw Guard A allowed UPDATE on execution_slot=1 row")
		}
		if _, err := rawDB.ExecContext(ctx, `UPDATE tests SET execution_slot = 1 WHERE id = $1`, slot0Test.ID); err == nil {
			t.Fatal("raw Guard A allowed promoting slot-0 row to execution_slot=1")
		}
		if _, err := rawDB.ExecContext(ctx, `DELETE FROM tests WHERE id = $1`, slot1Test.ID); err == nil {
			t.Fatal("raw Guard A allowed DELETE on execution_slot=1 row")
		}
		// Guard A allows ordinary slot-0 writes from non-slot-aware connections.
		if _, err := rawDB.ExecContext(ctx, `UPDATE tests SET name = 'slot0-updated-raw' WHERE id = $1`, slot0Test.ID); err != nil {
			t.Fatalf("raw Guard A blocked slot-0 UPDATE: %v", err)
		}

		// Guard B: raw non-slot-aware acquisition of controller-execution-leader is blocked while worker lease is unexpired.
		rawLeaseSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
		if _, err := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "old-non-slot-aware"); err == nil {
			t.Fatal("raw Guard B allowed non-slot-aware primary acquisition while worker slot-1 lease is live")
		}

		// Expire worker lease, but insert an unresolved collection intent on slot1Test: Guard B must STILL block.
		if err := s.ReleaseSchedulerLease("controller-execution-slot-1", term1.OwnerID); err != nil {
			t.Fatalf("ReleaseSchedulerLease slot-1: %v", err)
		}
		slot1Latest, err := s.GetTest(slot1Test.ID)
		if err != nil {
			t.Fatalf("GetTest slot1: %v", err)
		}
		if _, err := rawDB.ExecContext(ctx, `INSERT INTO run_archive_collection_intents (test_id, project_id, test_start_time, intent_token, sources_json, resolved, exhausted, created_at, updated_at) VALUES ($1, $2, $3, 'raw-tok', '{}', 0, 0, clock_timestamp(), clock_timestamp())`,
			slot1Latest.ID, slot1Latest.ProjectID, slot1Latest.StartTime); err != nil {
			t.Fatalf("insert intent: %v", err)
		}
		if _, err := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "old-non-slot-aware"); err == nil {
			t.Fatal("raw Guard B allowed non-slot-aware primary acquisition while worker collection intent unresolved")
		}

		// Resolve collection intent -> now worker lease is expired AND no non-terminal or archiving slot >= 1 work remains -> Guard B permits non-slot-aware primary acquisition and stamps slot_aware = FALSE.
		if _, err := rawDB.ExecContext(ctx, `UPDATE run_archive_collection_intents SET resolved = 1 WHERE test_id = $1`, slot1Latest.ID); err != nil {
			t.Fatalf("resolve intent: %v", err)
		}
		if _, err := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "old-non-slot-aware"); err != nil {
			t.Fatalf("raw Guard B refused non-slot-aware primary even after worker work drained: %v", err)
		}
		lease0, err := s.GetSchedulerLease(ExecutionLeaseName)
		if err != nil || lease0.SlotAware {
			t.Fatalf("raw primary lease = %+v (err=%v), want SlotAware=false", lease0, err)
		}

		// Worker lease acquisition must fail while primary has slot_aware = FALSE!
		if acquired, _, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-blocked", time.Now().UTC(), time.Minute); err == nil || acquired {
			t.Fatalf("worker acquired while primary slot_aware=false: acquired=%v err=%v", acquired, err)
		}

		// Slot-aware primary takes back the lease (even if primary later expires, slot_aware stays TRUE), allowing worker to renew/acquire.
		if _, err := rawDB.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 minute' WHERE name = $1`, ExecutionLeaseName); err != nil {
			t.Fatalf("expire raw primary: %v", err)
		}
		held0, term0, err = s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "primary-reacquired", time.Now().UTC(), time.Minute)
		if err != nil || !held0 || !term0.SlotAware {
			t.Fatalf("primary reacquire: held=%v term=%+v err=%v", held0, term0, err)
		}
		if err := s.ReleaseSchedulerLease(ExecutionLeaseName, term0.OwnerID); err != nil {
			t.Fatalf("expire slot-aware primary: %v", err)
		}
		// Even with primary expired, SlotAware=TRUE permits worker slot renewal/acquisition!
		held1a, term1a, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", fmt.Sprintf("worker-after-primary-%d", time.Now().UnixNano()), time.Now().UTC(), time.Minute)
		if err != nil || !held1a {
			t.Fatalf("worker acquire when primary expired with SlotAware=true: held=%v err=%v", held1a, err)
		}
		if err := s.ReleaseSchedulerLease("controller-execution-slot-1", term1a.OwnerID); err != nil {
			t.Fatalf("ReleaseSchedulerLease slot-1 (term1a): %v", err)
		}

		// Phase 3 contract: post-window archive_refresh_jobs on a completed slot-1 test belongs to
		// Primary slot 0 (does NOT block slot-1 ReleaseSchedulerLeaseTermIfTestsIdle or Guard B),
		// whereas an initial archive_finalization_jobs (refresh_token = '') on slot-1 blocks both.
		slot1Latest2, err := s.GetTest(slot1Test.ID)
		if err != nil {
			t.Fatalf("GetTest slot1Latest2: %v", err)
		}
		held1b, term1b, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-refresh-owner", time.Now().UTC(), time.Minute)
		if err != nil || !held1b {
			t.Fatalf("reacquire slot 1: held=%v err=%v", held1b, err)
		}
		if _, err := s.BumpArchiveRefreshJob(slot1Latest2.ID); err != nil {
			t.Fatalf("BumpArchiveRefreshJob: %v", err)
		}
		releasedWithRefresh, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1b.OwnerID, term1b.Generation)
		if err != nil || !releasedWithRefresh {
			t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle with post-window archive_refresh_jobs = (%v, %v), want (true, nil)", releasedWithRefresh, err)
		}
		if err := s.DeleteArchiveRefreshJob(slot1Latest2.ID); err != nil {
			t.Fatalf("DeleteArchiveRefreshJob: %v", err)
		}
		held1c, term1c, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "worker-initial-job-owner", time.Now().UTC(), time.Minute)
		if err != nil || !held1c {
			t.Fatalf("reacquire slot 1 (initial job): held=%v err=%v", held1c, err)
		}
		if err := s.SaveArchiveFinalizationJob(&ArchiveFinalizationJob{
			TestID:      slot1Latest2.ID,
			ProjectID:   slot1Latest2.ProjectID,
			IntentToken: "tok-guard-b",
			ArchiveRecord: RunArchiveRecord{
				TestID:      slot1Latest2.ID,
				CompletedAt: now,
			},
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveArchiveFinalizationJob: %v", err)
		}
		releasedWithInitialJob, err := s.ReleaseSchedulerLeaseTermIfTestsIdle(ctx, "controller-execution-slot-1", term1c.OwnerID, term1c.Generation)
		if err != nil || releasedWithInitialJob {
			t.Fatalf("ReleaseSchedulerLeaseTermIfTestsIdle with open initial archive_finalization_jobs = (%v, %v), want (false, nil)", releasedWithInitialJob, err)
		}
		if err := s.ReleaseSchedulerLeaseContext(ctx, "controller-execution-slot-1", term1c.OwnerID); err != nil {
			t.Fatalf("ReleaseSchedulerLeaseContext(slot-1): %v", err)
		}
		if _, err := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "old-non-slot-aware-initial"); err == nil {
			t.Fatal("raw Guard B allowed non-slot-aware primary acquisition while worker initial archive_finalization_jobs exists")
		}
		if err := s.DeleteArchiveFinalizationJob(slot1Latest2.ID); err != nil {
			t.Fatalf("DeleteArchiveFinalizationJob: %v", err)
		}
	})

	// READ COMMITTED concurrent interleaving test for Guard B: non-slot-aware primary acquisition
	// vs slot-aware worker acquisition can NEVER both commit in either interleaving.
	t.Run("PostgresGuardBReadCommittedConcurrentNoWriteSkew", func(t *testing.T) {
		rawLeaseSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
		workerSlotSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`

		for _, rawFirst := range []bool{true, false} {
			// Reset leases via a slot-aware transaction so controller-execution-leader has slot_aware = TRUE,
			// worker_lease_until = NULL, and no active worker leases exist before the race.
			resetTx, err := rawDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin resetTx: %v", err)
			}
			if _, err := resetTx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
				_ = resetTx.Rollback()
				t.Fatalf("set slot_aware on resetTx: %v", err)
			}
			if _, err := resetTx.ExecContext(ctx, `DELETE FROM scheduler_leases WHERE name LIKE 'controller-execution-slot-%'`); err != nil {
				_ = resetTx.Rollback()
				t.Fatalf("clean worker leases: %v", err)
			}
			if _, err := resetTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 minute', worker_lease_until = NULL WHERE name = $1`, ExecutionLeaseName); err != nil {
				_ = resetTx.Rollback()
				t.Fatalf("expire primary lease before race: %v", err)
			}
			if err := resetTx.Commit(); err != nil {
				t.Fatalf("commit resetTx: %v", err)
			}
			heldReset, termReset, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, fmt.Sprintf("reset-primary-%v-%d", rawFirst, time.Now().UnixNano()), time.Now().UTC(), time.Minute)
			if err != nil || !heldReset {
				t.Fatalf("reset primary lease: held=%v err=%v", heldReset, err)
			}
			if err := s.ReleaseSchedulerLease(ExecutionLeaseName, termReset.OwnerID); err != nil {
				t.Fatalf("release reset primary lease: %v", err)
			}

			txRaw, err := rawDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin txRaw: %v", err)
			}
			txWorker, err := rawDB.BeginTx(ctx, nil)
			if err != nil {
				_ = txRaw.Rollback()
				t.Fatalf("begin txWorker: %v", err)
			}
			if _, err := txWorker.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
				_ = txRaw.Rollback()
				_ = txWorker.Rollback()
				t.Fatalf("set slot_aware on txWorker: %v", err)
			}

			var rawErr, workerErr error
			if rawFirst {
				_, rawErr = txRaw.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "raw-before-worker")
				var wg sync.WaitGroup
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, workerErr = txWorker.ExecContext(ctx, workerSlotSQL, "controller-execution-slot-2", "worker-after-raw")
				}()
				time.Sleep(50 * time.Millisecond)
				if rawErr == nil {
					rawErr = txRaw.Commit()
				} else {
					_ = txRaw.Rollback()
				}
				wg.Wait()
				if workerErr == nil {
					workerErr = txWorker.Commit()
				} else {
					_ = txWorker.Rollback()
				}
			} else {
				_, workerErr = txWorker.ExecContext(ctx, workerSlotSQL, "controller-execution-slot-2", "worker-before-raw")
				var wg sync.WaitGroup
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, rawErr = txRaw.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "raw-after-worker")
				}()
				time.Sleep(50 * time.Millisecond)
				if workerErr == nil {
					workerErr = txWorker.Commit()
				} else {
					_ = txWorker.Rollback()
				}
				wg.Wait()
				if rawErr == nil {
					rawErr = txRaw.Commit()
				} else {
					_ = txRaw.Rollback()
				}
			}

			if rawErr == nil && workerErr == nil {
				t.Fatalf("rawFirst=%v: Guard B write skew allowed BOTH non-slot-aware primary and worker slot-2 to commit!", rawFirst)
			}
			if rawFirst && (rawErr != nil || workerErr == nil) {
				t.Fatalf("rawFirst=true: unexpected errors rawErr=%v workerErr=%v (want rawErr=nil workerErr!=nil)", rawErr, workerErr)
			}
			if !rawFirst && (workerErr != nil || rawErr == nil) {
				t.Fatalf("rawFirst=false: unexpected errors rawErr=%v workerErr=%v (want rawErr!=nil workerErr=nil)", rawErr, workerErr)
			}
		}
	})

	// Regression tests for Round 2 trigger EPQ & slot_aware preservation fixes:
	// 1. Releasing/expiring slot-1 concurrently with a shorter-TTL slot-2 acquire preserves slot-2's worker_lease_until.
	// 2. Releasing an expired slot-1 lease after a non-slot-aware primary validly acquired leader does NOT flip leader.slot_aware to TRUE.
	t.Run("PostgresGuardBWorkerReleaseEPQAndSlotAwarePreservation", func(t *testing.T) {
		resetTx, err := rawDB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin resetTx: %v", err)
		}
		if _, err := resetTx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			_ = resetTx.Rollback()
			t.Fatal(err)
		}
		if _, err := resetTx.ExecContext(ctx, `DELETE FROM scheduler_leases WHERE name LIKE 'controller-execution-slot-%'`); err != nil {
			_ = resetTx.Rollback()
			t.Fatal(err)
		}
		if _, err := resetTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 minute', worker_lease_until = NULL WHERE name = $1`, ExecutionLeaseName); err != nil {
			_ = resetTx.Rollback()
			t.Fatal(err)
		}
		if err := resetTx.Commit(); err != nil {
			t.Fatal(err)
		}
		heldP, termP, err := s.TryAcquireSchedulerLeaseTerm(ExecutionLeaseName, "epq-primary", time.Now().UTC(), 2*time.Minute)
		if err != nil || !heldP {
			t.Fatalf("acquire primary: held=%v err=%v", heldP, err)
		}
		defer func() { _ = s.ReleaseSchedulerLease(ExecutionLeaseName, termP.OwnerID) }()

		// 1. Slot 1 acquires 120s TTL; slot 2 acquires 30s TTL concurrently with slot 1 release -> worker_lease_until stays > clock_timestamp() and raw primary is still blocked.
		heldS1, termS1, err := s.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "epq-slot1", time.Now().UTC(), 2*time.Minute)
		if err != nil || !heldS1 {
			t.Fatalf("acquire slot-1: held=%v err=%v", heldS1, err)
		}
		slot2SQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ('controller-execution-slot-2', 'epq-slot2', clock_timestamp(), clock_timestamp() + INTERVAL '30 seconds', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
		releaseS1SQL := `UPDATE scheduler_leases SET expires_at = updated_at WHERE name = 'controller-execution-slot-1' AND owner_id = $1`

		txS2, err := rawDB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := txS2.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			_ = txS2.Rollback()
			t.Fatal(err)
		}
		txS1Rel, err := rawDB.BeginTx(ctx, nil)
		if err != nil {
			_ = txS2.Rollback()
			t.Fatal(err)
		}
		if _, err := txS1Rel.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			_ = txS2.Rollback()
			_ = txS1Rel.Rollback()
			t.Fatal(err)
		}
		if _, err := txS2.ExecContext(ctx, slot2SQL); err != nil {
			_ = txS2.Rollback()
			_ = txS1Rel.Rollback()
			t.Fatalf("txS2 exec: %v", err)
		}
		var relErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, relErr = txS1Rel.ExecContext(ctx, releaseS1SQL, termS1.OwnerID)
		}()
		time.Sleep(50 * time.Millisecond)
		if err := txS2.Commit(); err != nil {
			_ = txS1Rel.Rollback()
			wg.Wait()
			t.Fatalf("txS2 commit: %v", err)
		}
		wg.Wait()
		if relErr != nil {
			_ = txS1Rel.Rollback()
			t.Fatalf("txS1Rel exec: %v", relErr)
		}
		if err := txS1Rel.Commit(); err != nil {
			t.Fatalf("txS1Rel commit: %v", err)
		}

		// After slot-1 release, slot-2 still holds a valid lease and a raw
		// non-slot-aware primary acquisition must remain blocked (even without
		// cross-row worker_lease_until updates on slot 0).
		if stateS2, foundS2, stateErr := s.SchedulerLeaseStateContext(ctx, "controller-execution-slot-2"); stateErr != nil || !foundS2 || stateS2.Expired {
			t.Fatalf("after slot-1 release + concurrent slot-2 acquire: slot-2 state=(%+v, found=%v, err=%v), want live", stateS2, foundS2, stateErr)
		}
		rawBlockedSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
		if _, rawErr := rawDB.ExecContext(ctx, rawBlockedSQL, ExecutionLeaseName, "raw-non-slot-aware-blocked"); rawErr == nil {
			t.Fatal("raw non-slot-aware primary acquire unexpectedly succeeded while slot-2 was active")
		}

		// 2. After both worker leases expire and non-slot-aware primary acquires leader, calling ReleaseSchedulerLeaseContext on expired slot-1 must NOT flip slot_aware back to TRUE!
		if _, err := rawDB.ExecContext(ctx, `SELECT 1`); err != nil {
			t.Fatal(err)
		}
		cleanTx, err := rawDB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cleanTx.ExecContext(ctx, `SELECT set_config('apexload.slot_aware', '1', true)`); err != nil {
			_ = cleanTx.Rollback()
			t.Fatal(err)
		}
		if _, err := cleanTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '1 minute' WHERE name = 'controller-execution-slot-2'`); err != nil {
			_ = cleanTx.Rollback()
			t.Fatal(err)
		}
		// Simulate slot-1 having paused past expiry BEFORE its ReleaseSchedulerLeaseContext call arrives:
		if _, err := cleanTx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = clock_timestamp() - INTERVAL '10 seconds' WHERE name = 'controller-execution-slot-1'`); err != nil {
			_ = cleanTx.Rollback()
			t.Fatal(err)
		}
		if err := cleanTx.Commit(); err != nil {
			t.Fatal(err)
		}
		rawLeaseSQL := `INSERT INTO scheduler_leases (name, owner_id, acquired_at, expires_at, updated_at, generation)
			VALUES ($1, $2, clock_timestamp(), clock_timestamp() + INTERVAL '1 minute', clock_timestamp(), 1)
			ON CONFLICT (name) DO UPDATE SET owner_id = EXCLUDED.owner_id, expires_at = EXCLUDED.expires_at, updated_at = EXCLUDED.updated_at, generation = scheduler_leases.generation + 1`
		if _, err := rawDB.ExecContext(ctx, rawLeaseSQL, ExecutionLeaseName, "raw-non-slot-aware-2"); err != nil {
			t.Fatalf("raw primary acquire after worker expiry: %v", err)
		}
		if err := s.ReleaseSchedulerLeaseContext(ctx, "controller-execution-slot-1", termS1.OwnerID); err != nil {
			t.Fatalf("ReleaseSchedulerLeaseContext(expired slot-1): %v", err)
		}
		leaseAfter, err := s.GetSchedulerLease(ExecutionLeaseName)
		if err != nil || leaseAfter.SlotAware {
			t.Fatalf("leader SlotAware after expired slot-1 release = %v (err=%v), want false", leaseAfter != nil && leaseAfter.SlotAware, err)
		}
	})
}

func ptrTime(t time.Time) *time.Time {
	return &t
}
