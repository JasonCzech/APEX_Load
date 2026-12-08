//go:build postgres_integration

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// TestDualSlotSharedPostgresSafeguards verifies end-to-end against PostgreSQL
// that a worker runner on controller-execution-slot-1 holding a higher durable
// generation than primary never modifies, fails, adopts, stops, or fences
// generators of primary's active RUNNING run, while independently rotating and
// idle-releasing its own worker slot lease.
func TestDualSlotSharedPostgresSafeguards(t *testing.T) {
	store := openSetBasedBootPostgres(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	primaryLeadership := newMultiSlotExecutionLeadership(store, "controller-primary", 2)
	primaryLeadership.tick()
	if !primaryLeadership.IsLeader() {
		t.Fatal("primary failed to acquire slot-0 lease")
	}
	_, gen0 := primaryLeadership.executionLeaseTerm()
	primaryRunner := NewTestRunner(10, NewHub(), store,
		WithExecutionLeadership(primaryLeadership),
		WithRunContinuityKeyWrapper(testContinuityWrapper(t)),
	)
	t.Cleanup(primaryRunner.beginShutdown)
	primaryTerm, err := primaryRunner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture primary term: %v", err)
	}

	// Slot 1 acquires controller-execution-slot-1 and rotates it so wGen1 > gen0.
	workerLeadership := newSlotExecutionLeadership(store, "controller-worker-1", 1)
	workerLeadership.tick()
	if !workerLeadership.IsLeader() {
		t.Fatal("worker failed to acquire slot-1 lease")
	}
	wOwner1, wGen1 := workerLeadership.executionLeaseTerm()
	if rotated, next, err := store.RotateSchedulerLeaseTerm(context.Background(), "controller-execution-slot-1", wOwner1, wGen1, "controller-worker-1/rotated/2", time.Minute, nil); err != nil || !rotated || next == nil {
		t.Fatalf("rotate worker slot-1 term: rotated=%v err=%v", rotated, err)
	} else if next.Generation <= gen0 {
		t.Fatalf("worker generation %d did not exceed primary generation %d", next.Generation, gen0)
	} else {
		workerLeadership.mu.Lock()
		workerLeadership.leaseOwnerID = next.OwnerID
		workerLeadership.durableGeneration = next.Generation
		workerLeadership.leaseExpiresAt = next.ExpiresAt
		workerLeadership.mu.Unlock()
		wGen1 = next.Generation
	}

	// Primary persists a RUNNING distributed run with continue failover policy.
	spy := &spyGeneratorClient{}
	runID := "pg-primary-running"
	primaryRecord := &storage.TestRecord{
		ID:        runID,
		RefKey:    runID,
		Name:      runID,
		ProjectID: storage.DefaultProjectID,
		StartTime: now,
		StartedAt: &now,
		Status:    "QUEUED",
		Groups:    []any{},
	}
	if err := store.SaveTest(primaryRecord); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	startRecord := *primaryRecord
	startRecord.Status = "INITIALIZING"
	startRecord.ExecutionGeneration = gen0
	if saved, err := store.SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease(&startRecord, storage.ExecutionLeaseName, primaryTerm.ownerID, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !saved {
		t.Fatalf("SaveTestStart: saved=%v err=%v", saved, err)
	}
	assignmentRaw, _ := json.Marshal(&GeneratorAssignmentSettings{FailoverPolicy: failoverPolicyContinue})
	startRecord.Status = "RUNNING"
	startRecord.Assignment = string(assignmentRaw)
	if ok, err := store.SaveTestIfLeaseHeld(&startRecord, storage.ExecutionLeaseName, primaryTerm.ownerID); err != nil || !ok {
		t.Fatalf("SaveTestIfLeaseHeld assignment: ok=%v err=%v", ok, err)
	}

	// Create worker runner sharing the same PG database + generator backend spy.
	workerBackend := newDistributedExecutionBackend([]string{"gen-primary:9091"}, 200*time.Millisecond, func(context.Context, string) (generatorClient, error) {
		return spy, nil
	})
	workerRunner := NewTestRunner(10, NewHub(), store,
		WithExecutionLeadership(workerLeadership),
		WithExecutionBackend(workerBackend),
		WithRunContinuityKeyWrapper(testContinuityWrapper(t)),
	)
	t.Cleanup(workerRunner.beginShutdown)

	if err := workerRunner.reloadAndReconcile(); err != nil {
		t.Fatalf("worker reloadAndReconcile: %v", err)
	}
	if err := workerRunner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("worker adoptOrphanedRuns: %v", err)
	}
	if pending := workerRunner.resolveInterruptedDistributedRuns(context.Background(), wGen1, nil); pending != 0 {
		t.Fatalf("worker resolveInterruptedDistributedRuns = %d, want 0", pending)
	}
	if marked := workerRunner.markContinuityHandoff(wGen1); marked != 0 {
		t.Fatalf("worker markContinuityHandoff = %d, want 0", marked)
	}
	if targets := workerBackend.generatorEpochKeeperTargets(); targets != nil {
		t.Fatalf("worker generatorEpochKeeperTargets() = %v, want nil", targets)
	}
	if spy.epochClaims.Load() != 0 || spy.stopCalls.Load() != 0 {
		t.Fatalf("worker sent generator RPCs against primary generator: epochClaims=%d stopCalls=%d", spy.epochClaims.Load(), spy.stopCalls.Load())
	}

	// Confirm slot 1 can idle-release while primary's slot-0 run is still RUNNING.
	if released, err := store.ReleaseSchedulerLeaseTermIfTestsIdle(context.Background(), "controller-execution-slot-1", "controller-worker-1/rotated/2", wGen1); err != nil || !released {
		t.Fatalf("worker ReleaseSchedulerLeaseTermIfTestsIdle while slot-0 RUNNING = %v %v, want true", released, err)
	}

	// Primary's run remains slot 0, RUNNING, and completes cleanly under slot 0.
	durable, err := store.GetTest(runID)
	if err != nil {
		t.Fatalf("GetTest %s: %v", runID, err)
	}
	if durable.ExecutionSlot != 0 || durable.Status != "RUNNING" {
		t.Fatalf("primary durable run = status %q slot %d, want RUNNING slot 0", durable.Status, durable.ExecutionSlot)
	}
	end := time.Now().UTC()
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(runID, "COMPLETE", &end, "", storage.ExecutionLeaseName, primaryTerm.ownerID); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("primary complete run = %v %v, want updated", res, err)
	}
	_ = generatorrpc.RunSupervisionClaim{}
}

// TestDualSlotCrossSlotReadsControlsAndSelfHealPostgres verifies Round 5 fixes
// end-to-end against shared PostgreSQL:
// 1. Cross-slot GetTest / ListTests / GetTestMetricsWindowContext freshness & live metrics.
// 2. Worker-slot rendezvous & self-heal CAS persistence using controller-execution-slot-1.
// 3. Cross-slot control & primary-only route 409 Conflict refusals.
func TestDualSlotCrossSlotReadsControlsAndSelfHealPostgres(t *testing.T) {
	store := openSetBasedBootPostgres(t)
	now := time.Now().UTC().Truncate(time.Microsecond)

	primaryLeadership := newMultiSlotExecutionLeadership(store, "pg-primary", 2)
	primaryLeadership.tick()
	if !primaryLeadership.IsLeader() || !primaryLeadership.IsAdmitted() {
		t.Fatal("primary failed to acquire slot 0")
	}
	primaryOwner, gen0 := primaryLeadership.executionLeaseTerm()
	primaryRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(primaryLeadership))
	t.Cleanup(primaryRunner.beginShutdown)
	liveState := newMemoryCacheBackend(cacheRuntimeConfig{KeyPrefix: "pg-test:"})
	primaryRunner.setLiveStateStore(liveState)

	workerLeadership := newSlotExecutionLeadership(store, "pg-worker-1", 1)
	workerLeadership.tick()
	if !workerLeadership.IsLeader() || !workerLeadership.IsAdmitted() {
		t.Fatal("worker failed to acquire slot 1")
	}
	workerOwner, wGen1 := workerLeadership.executionLeaseTerm()
	workerRunner := NewTestRunner(10, NewHub(), store, WithExecutionLeadership(workerLeadership))
	t.Cleanup(workerRunner.beginShutdown)
	workerRunner.setLiveStateStore(liveState)

	// Persist active runs on slot 0 and slot 1.
	slot0ID := "pg-cross-slot0"
	slot1ID := "pg-cross-slot1"
	for _, tc := range []struct {
		id   string
		slot int
		own  string
		gen  uint64
	}{
		{slot0ID, 0, primaryOwner, gen0},
		{slot1ID, 1, workerOwner, wGen1},
	} {
		rec := &storage.TestRecord{
			ID:                  tc.id,
			RefKey:              tc.id,
			Name:                tc.id,
			ProjectID:           storage.DefaultProjectID,
			StartTime:           now,
			StartedAt:           &now,
			Status:              "RUNNING",
			ExecutionGeneration: tc.gen,
			Groups:              []any{},
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", tc.id, err)
		}
		if tc.slot > 0 {
			if ok, err := store.SetTestExecutionSlot(context.Background(), tc.id, tc.slot); err != nil || !ok {
				t.Fatalf("SetTestExecutionSlot(%s, %d) = (%v, %v)", tc.id, tc.slot, ok, err)
			}
		}
	}
	// Publish live snapshot for slot-0 run to shared LiveStateStore; worker slot must see it.
	_ = liveState.SetRunSnapshot(context.Background(), RunLiveStateSnapshot{
		TestID:    slot0ID,
		UpdatedAt: now,
		LiveMetrics: &LiveMetrics{
			Timestamp:    now,
			ActiveVUsers: 42,
			TPS:          120.5,
		},
	}, time.Minute)
	// Seed worker's cache with slot0ID as RUNNING first so stale-cache bypass is exercised.
	workerRunner.haTestRefresh.expire()
	if snap, ok := workerRunner.GetTestSummary(slot0ID); !ok || snap.Status != "RUNNING" {
		t.Fatalf("worker initial GetTestSummary(%s) = (%v, %+v), want RUNNING", slot0ID, ok, snap)
	}
	if win, ok, err := workerRunner.GetTestMetricsWindowContext(context.Background(), slot0ID, nil, 10); err != nil || !ok || win.LiveMetrics == nil || win.LiveMetrics.ActiveVUsers != 42 {
		t.Fatalf("worker GetTestMetricsWindowContext(%s) = (ok=%v err=%v live=%+v), want ActiveVUsers=42", slot0ID, ok, err, win)
	}

	// Primary completes slot0ID -> worker GetTestSummary/GetTestMetricsWindowContext/ListTests must reflect COMPLETE immediately.
	endAt := now.Add(5 * time.Second)
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(slot0ID, "COMPLETE", &endAt, "", storage.ExecutionLeaseName, primaryOwner); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("primary UpdateTestStatus(%s): res=%v err=%v", slot0ID, res, err)
	}
	workerRunner.haTestRefresh.expire()
	if snap, ok := workerRunner.GetTestSummary(slot0ID); !ok || snap.Status != "COMPLETE" {
		t.Fatalf("worker GetTestSummary(%s) after primary complete = (%v, status=%q), want COMPLETE", slot0ID, ok, snap.Status)
	}
	var listedStatus string
	for _, item := range workerRunner.ListTests() {
		if item.ID == slot0ID {
			listedStatus = item.Status
		}
	}
	if listedStatus != "COMPLETE" {
		t.Fatalf("worker ListTests status for %s = %q, want COMPLETE", slot0ID, listedStatus)
	}

	// Primary also reads slot1ID as RUNNING -> worker completes slot1ID -> primary sees COMPLETE without overwriting slot 0 state.
	primaryRunner.haTestRefresh.expire()
	if snap, ok := primaryRunner.GetTestSummary(slot1ID); !ok || snap.Status != "RUNNING" {
		t.Fatalf("primary initial GetTestSummary(%s) = (%v, %+v), want RUNNING", slot1ID, ok, snap)
	}
	if res, err := store.UpdateTestStatusIfActiveAndLeaseHeld(slot1ID, "COMPLETE", &endAt, "", "controller-execution-slot-1", workerOwner); err != nil || res != storage.TestStatusTransitionUpdated {
		t.Fatalf("worker UpdateTestStatus(%s): res=%v err=%v", slot1ID, res, err)
	}
	if snap, ok := primaryRunner.GetTestSummary(slot1ID); !ok || snap.Status != "COMPLETE" {
		t.Fatalf("primary GetTestSummary(%s) after worker complete = (%v, status=%q), want COMPLETE", slot1ID, ok, snap.Status)
	}

	// Worker rendezvous on slot1ID (active) must succeed under worker term, and selfHealRepositoryCASUpdater must persist under slot 1.
	slot1Active := "pg-rdv-slot1"
	if err := store.SaveTest(&storage.TestRecord{
		ID: slot1Active, RefKey: slot1Active, Name: slot1Active, ProjectID: storage.DefaultProjectID,
		StartTime: now, StartedAt: &now, Status: "RUNNING", Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(%s): %v", slot1Active, err)
	}
	if ok, err := store.SetTestExecutionSlot(context.Background(), slot1Active, 1); err != nil || !ok {
		t.Fatalf("SetTestExecutionSlot(%s): ok=%v err=%v", slot1Active, ok, err)
	}
	if err := store.InitializeRendezvous(context.Background(), storage.RendezvousRecord{
		RunID: slot1Active, Group: "g1", ProjectID: storage.DefaultProjectID, Snapshot: []byte(`{"rev":0}`),
	}, workerRunner.liveStorageTerm(executionLeaseTerm{ownerID: workerOwner, generation: wGen1})); err != nil {
		t.Fatalf("worker InitializeRendezvous(%s): %v", slot1Active, err)
	}

	repo := &storage.ObjectRepository{
		ID:        "object-repo-pg-selfheal",
		ProjectID: storage.DefaultProjectID,
		Name:      "SelfHeal",
		Objects: []storage.RepositoryObject{{
			LogicalName: "Btn",
			Candidates:  []storage.RepositoryObjectCandidate{{Kind: "css", Value: "#btn", Confidence: 60}},
		}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SaveObjectRepository(repo); err != nil {
		t.Fatalf("SaveObjectRepository: %v", err)
	}
	workerSrv := &Server{store: store, runner: workerRunner, leadership: workerLeadership, haExecution: true}
	opCtx, releaseOp := workerRunner.executionOperationContext(context.Background())
	defer releaseOp()
	workerSrv.persistSelfHealToRepository(opCtx, storage.DefaultProjectID, &dsl.Script{
		ProjectID: storage.DefaultProjectID,
		Actions: []dsl.Action{{
			Name:      "Btn",
			Type:      "browser_click",
			ObjectRef: repo.ID + ":Btn",
			Metadata:  resolvedObjectRefMetadata(repo.ID, "Btn"),
		}},
	}, &engine.ReplayReport{
		Events: []engine.ReplayActionEvent{healEventWithObjectRef("Btn", repo.ID, "Btn", "[data-test='btn']", "css", 95)},
	})
	healedRepo, err := store.GetObjectRepository(repo.ID)
	if err != nil {
		t.Fatalf("GetObjectRepository: %v", err)
	}
	if len(healedRepo.Objects[0].Candidates) < 2 {
		t.Fatalf("worker slot self-heal did not persist candidate via slot-1 lease: %+v", healedRepo.Objects[0].Candidates)
	}

	// Cross-slot HTTP stop of slot0ID on workerSrv must return 409 Conflict cleanly.
	stopReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+slot0ID+"/stop", nil)
	stopReq.SetPathValue("id", slot0ID)
	stopW := httptest.NewRecorder()
	workerSrv.handleStopTest(stopW, stopReq)
	if stopW.Code != http.StatusConflict || !strings.Contains(stopW.Body.String(), "slot") {
		t.Fatalf("worker handleStopTest(%s) = %d %s, want 409", slot0ID, stopW.Code, stopW.Body.String())
	}

	// Primary DELETE on QUEUED worker-slot CI run AND on COMPLETE worker-slot CI run with
	// unfinished archive work (while slot-1 lease is unexpired) must return 409 Conflict with 0 GitHub calls,
	// while primary DELETE on finished slot1ID deletes cleanly and worker ListTests prunes it.
	var githubCalls atomic.Int64
	ghStub := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		githubCalls.Add(1)
		rw.WriteHeader(http.StatusOK)
	}))
	defer ghStub.Close()

	ciQueuedID := "pg-queued-ci-slot1"
	ciCompleteArchiveID := "pg-complete-ci-archive-slot1"
	ciMeta, err := encodeCIRunMetadata(ciRunMetadata{
		SchemaVersion: ciRunSchemaVersion,
		PublishCheck:  true,
		Source:        ciRunSource{Provider: "github", ServerURL: ghStub.URL, APIURL: ghStub.URL, Repository: "org/repo", RunID: "88"},
	})
	if err != nil {
		t.Fatalf("encodeCIRunMetadata: %v", err)
	}
	for _, tc := range []struct {
		id     string
		status string
		endAt  *time.Time
	}{
		{ciQueuedID, "QUEUED", nil},
		{ciCompleteArchiveID, "COMPLETE", &endAt},
	} {
		if err := store.SaveTest(&storage.TestRecord{
			ID: tc.id, RefKey: tc.id, Name: tc.id, ProjectID: storage.DefaultProjectID,
			MaterializationKey: ciMeta, Status: tc.status, StartTime: now, EndTime: tc.endAt, Groups: []any{},
		}); err != nil {
			t.Fatalf("SaveTest(%s): %v", tc.id, err)
		}
		if ok, err := store.SetTestExecutionSlot(context.Background(), tc.id, 1); err != nil || !ok {
			t.Fatalf("SetTestExecutionSlot(%s): ok=%v err=%v", tc.id, ok, err)
		}
	}
	if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{
		TestID:    ciCompleteArchiveID,
		ProjectID: storage.DefaultProjectID,
		ArchiveRecord: storage.RunArchiveRecord{
			TestID:     ciCompleteArchiveID,
			ArchiveURI: "s3://test/pending-slot1",
		},
		PersistArtifacts: true,
	}); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob(%s): %v", ciCompleteArchiveID, err)
	}

	primarySrv := &Server{store: store, runner: primaryRunner, leadership: primaryLeadership, haExecution: true}
	for _, targetID := range []string{ciQueuedID, ciCompleteArchiveID} {
		delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/"+targetID, nil)
		delReq.SetPathValue("id", targetID)
		delW := httptest.NewRecorder()
		primarySrv.handleDeleteTest(delW, delReq)
		if delW.Code != http.StatusConflict {
			t.Fatalf("primary handleDeleteTest(%s) = %d %s, want 409", targetID, delW.Code, delW.Body.String())
		}
	}
	if githubCalls.Load() != 0 {
		t.Fatalf("primary handleDeleteTest on active/unfinished slot-1 CI runs made %d GitHub calls, want 0", githubCalls.Load())
	}

	// Primary deletes finished slot1ID -> worker ListTests must prune slot1ID instead of keeping a ghost.
	delTermReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/"+slot1ID, nil)
	delTermReq.SetPathValue("id", slot1ID)
	delTermW := httptest.NewRecorder()
	primarySrv.handleDeleteTest(delTermW, delTermReq)
	if delTermW.Code != http.StatusOK {
		t.Fatalf("primary handleDeleteTest(%s) = %d %s, want 200", slot1ID, delTermW.Code, delTermW.Body.String())
	}
	workerRunner.haTestRefresh.expire()
	for _, item := range workerRunner.ListTests() {
		if item.ID == slot1ID {
			t.Fatalf("deleted terminal ownSlot run %s remained as a ghost in worker ListTests on PG", slot1ID)
		}
	}
	_ = errors.New
}
