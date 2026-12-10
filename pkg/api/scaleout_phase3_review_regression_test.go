package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutPhase3Round1Slot0StartVsGrantQuotaRace(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	primary.srv.runner.setExecutionBackend(backend)
	worker.srv.runner.setExecutionBackend(backend)
	t.Cleanup(func() {
		select {
		case <-backend.release:
		default:
			close(backend.release)
		}
	})

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "r1-race-script")

	proj, err := store.GetProject(storage.DefaultProjectID)
	if err != nil || proj == nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxConcurrentTests = 1
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 100)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 200)

	testGrant, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Grant Path Test",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
		Assignment: &GeneratorAssignmentSettings{
			Mode:            generatorAssignmentModeSpecificHosts,
			SelectedTargets: []string{"apexload-generator-slot-1-0:9090"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest(grant): %v", err)
	}
	testLocal, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Local Slot0 Path Test",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
		Assignment: &GeneratorAssignmentSettings{
			Mode:            generatorAssignmentModeSpecificHosts,
			SelectedTargets: []string{"apexload-generator-slot-0-0:9090"},
		},
	})
	if err != nil {
		t.Fatalf("CreateTest(local): %v", err)
	}

	// Verify inFlightGrantReservationVUsers makes Slot-0 in-memory capacity counts see an in-flight grant before durable commit completes.
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[testGrant.ID].inFlightGrantReservationVUsers = 2
	if !testReservesRuntimeCapacity(primary.srv.runner.tests[testGrant.ID]) {
		primary.srv.runner.mu.Unlock()
		t.Fatal("expected inFlightGrantReservationVUsers > 0 to reserve runtime capacity in memory")
	}
	primary.srv.runner.tests[testGrant.ID].inFlightGrantReservationVUsers = 0
	primary.srv.runner.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(2)
	errCh := make(chan error, 2)
	go func() {
		defer wg.Done()
		errCh <- primary.srv.runner.StartTestWithOptions(testGrant.ID, StartTestOptions{})
	}()
	go func() {
		defer wg.Done()
		errCh <- primary.srv.runner.StartTestWithOptions(testLocal.ID, StartTestOptions{})
	}()
	wg.Wait()
	close(errCh)
	for sErr := range errCh {
		if sErr != nil {
			t.Fatalf("concurrent StartTestWithOptions error = %v, want nil (winner starts, loser queues PENDING)", sErr)
		}
	}

	store.qmu.Lock()
	activeCount := len(store.quotas)
	store.qmu.Unlock()
	if activeCount != 1 {
		t.Fatalf("expected strictly 1 active/granted quota reservation under MaxConcurrentTests=1, got %d", activeCount)
	}

	gRec, _ := primary.srv.runner.GetTest(testGrant.ID)
	lRec, _ := primary.srv.runner.GetTest(testLocal.ID)
	pendingCount := 0
	runningOrInit := 0
	for _, r := range []*ManagedTest{gRec, lRec} {
		if r.Status == "PENDING" {
			pendingCount++
		} else if r.Status == "INITIALIZING" || r.Status == "RUNNING" || r.Status == "STARTING" {
			runningOrInit++
		}
	}
	if pendingCount != 1 || runningOrInit != 1 {
		t.Fatalf("expected 1 running/initializing and 1 PENDING loser, got grant=%q local=%q", gRec.Status, lRec.Status)
	}
}

func TestScaleOutPhase3Round1PollPendingWorkerGrantsVoidAndMetadataPreservation(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	worker.srv.startTestMirrorCadence()
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)
	t.Cleanup(func() {
		select {
		case <-backend.release:
		default:
			close(backend.release)
		}
	})

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "r1-poll-script")
	seedWP32ControllerInstanceLoad(t, store, primary, 0, 900)
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)

	// Case A: Timed-out grant + Worker pre-window refusal in pollPendingWorkerGrants -> void-refused-grant clears quota and queues PENDING when DeferToPendingReason is set.
	testA, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "Poll Void Refusal",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "1m",
	})
	if err != nil {
		t.Fatalf("CreateTest(A): %v", err)
	}
	origCaller := primary.srv.runner.peerCommandCaller
	primary.srv.runner.peerCommandCaller = func(ctx context.Context, slot int, command string, reqBody, respBody any, maxBytes int64) (int, error) {
		if slot == 1 && command == "execute-start-grant" {
			return 0, context.DeadlineExceeded
		}
		return origCaller(ctx, slot, command, reqBody, respBody, maxBytes)
	}
	defer func() { primary.srv.runner.peerCommandCaller = origCaller }()

	// Inject Worker pre-window no_usable_generator refusal BEFORE worker poll runs.
	worker.srv.runner.generatorAvailabilityOverride = func() error { return errNoUsableGenerator }
	startErr := primary.srv.runner.StartTest(testA.ID)
	if startErr == nil || !startAdmissionTemporarilyUnavailable(startErr) {
		t.Fatalf("expected temporary admission error on timeout, got %v", startErr)
	}

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		rec, _ := store.GetTest(testA.ID)
		_, qErr := store.GetTestQuotaReservation(context.Background(), testA.ID)
		if rec != nil && rec.PlacementState == "unbound" && rec.GrantID == "" && errors.Is(qErr, storage.ErrTestQuotaReservationNotFound) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	recA, _ := store.GetTest(testA.ID)
	if recA == nil || recA.PlacementState != "unbound" || recA.GrantID != "" {
		t.Fatalf("expected pollPendingWorkerGrants -> void-refused-grant to void grant & clear quota, got %+v", recA)
	}
	if _, qErr := store.GetTestQuotaReservation(context.Background(), testA.ID); !errors.Is(qErr, storage.ErrTestQuotaReservationNotFound) {
		t.Fatalf("expected quota reservation deleted after void-refused-grant, got %v", qErr)
	}

	// Clear generator override for Case B.
	worker.srv.runner.generatorAvailabilityOverride = nil

	// Case B: Timed-out grant preserves GrantStartOptions (OverrideCapacityShortfall, SkipLaunchWindowPreflight) + Actor across worker orphan pickup and clears GrantStartOptions once in_window!
	testB, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:       "Poll Metadata Preservation",
		ScriptID:   script.ID,
		VUsers:     2,
		Duration:   "1m",
		StartDelay: "2h",
	})
	if err != nil {
		t.Fatalf("CreateTest(B): %v", err)
	}
	startErrB := primary.srv.runner.StartTestWithOptions(testB.ID, StartTestOptions{
		OverrideCapacityShortfall: true,
		SkipLaunchWindowPreflight: true,
		actor:                     testCreationActor{Type: "user", Subject: "bob@example.com", DisplayName: "Bob"},
	})
	if startErrB == nil || !startAdmissionTemporarilyUnavailable(startErrB) {
		t.Fatalf("expected temporary admission error on B timeout, got %v", startErrB)
	}
	// Wait for worker poller to reconstruct SkipLaunchWindowPreflight + Actor and reach RUNNING!
	select {
	case enteredID := <-backend.entered:
		if enteredID != testB.ID {
			t.Fatalf("expected worker poller to run %s (despite future start window), got %s", testB.ID, enteredID)
		}
	case <-time.After(6 * time.Second):
		recB, _ := store.GetTest(testB.ID)
		t.Fatalf("worker poller did not recover & run grant with SkipLaunchWindowPreflight: rec=%+v", recB)
	}
	recB, _ := store.GetTest(testB.ID)
	if recB == nil || recB.PlacementState != "in_window" || recB.StartedBySubject != "bob@example.com" {
		t.Fatalf("expected in_window with preserved StartedBySubject='bob@example.com', got %+v", recB)
	}
	wB, ok := worker.srv.runner.GetTest(testB.ID)
	if ok && wB.StartAuthorization != nil && wB.StartAuthorization.GrantStartOptions != nil {
		t.Fatalf("expected GrantStartOptions cleared on entering in_window, got %+v", wB.StartAuthorization.GrantStartOptions)
	}
}

func TestScaleOutPhase3Round1InlineShakeoutRollbackAndTargetPoolRebindAndDrain(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()
	script := makeWP32LaunchScript(t, primary, worker, targetSrv.URL, "r1-f3467-script")

	// 1. Finding 6: Worker Inline Shakeout Launch persistence failure rolls ManagedTest back out of STARTING, cancels temp ctx, and clears passiveOperationToken.
	seedWP32ControllerInstanceLoad(t, store, worker, 1, 100)
	workerTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker captureExecutionLeaseTerm: %v", err)
	}
	primaryTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary captureExecutionLeaseTerm: %v", err)
	}
	testShake, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:           "Inline Shakeout Launch Rollback",
		ScriptID:       script.ID,
		VUsers:         2,
		Duration:       "1m",
		ScriptShakeout: true,
	})
	if err != nil {
		t.Fatalf("CreateTest(shake): %v", err)
	}
	now := time.Now().UTC()
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), primaryTerm.ownerID, primaryTerm.generation, storage.TestStartGrantInput{
		TestID: testShake.ID, RefKey: testShake.RefKey, ProjectID: storage.DefaultProjectID, StartTime: testShake.CreatedAt,
		TargetSlot: 1, GrantOwnerID: workerTerm.ownerID, GrantGeneration: workerTerm.generation,
		GrantID: "grant-inline-rollback", ReservedVUsers: 2, WindowStartAt: now,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	// Inject a failing SaveTestStartInlineShakeoutLaunch error for testShake.ID while keeping Case B SHAKEOUT commit working.
	store.setFailInlineShakeoutTestID(testShake.ID)
	defer store.setFailInlineShakeoutTestID("")

	resp := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
		TestID:          testShake.ID,
		GrantID:         "grant-inline-rollback",
		GrantSlot:       1,
		GrantOwnerID:    workerTerm.ownerID,
		GrantGeneration: workerTerm.generation,
	})
	if !resp.CommittedInWindow || resp.Accepted || !strings.Contains(resp.ErrorMessage, "persist inline shakeout launch") {
		t.Fatalf("expected inline shakeout persistence failure response, got %+v", resp)
	}
	wTest, ok := worker.srv.runner.GetTest(testShake.ID)
	if !ok || wTest.Status != "QUEUED" || wTest.placementState != "unbound" || wTest.reservedVUsers != 0 || wTest.passiveOperationToken != "" {
		t.Fatalf("Finding 4/6: expected clean exit to QUEUED/unbound/reservedVUsers=0 with empty passiveOperationToken, got status=%q placement=%q reserved=%d token=%q",
			wTest.Status, wTest.placementState, wTest.reservedVUsers, wTest.passiveOperationToken)
	}
	if _, qErr := store.GetTestQuotaReservation(context.Background(), testShake.ID); !errors.Is(qErr, storage.ErrTestQuotaReservationNotFound) {
		t.Fatalf("Finding 4: expected quota reservation deleted after inline shakeout exit, got err=%v", qErr)
	}

	// 2. Finding 3 & 4: ExecutionTarget PUT respects bound-pool conflict; FleetPool cross-slot rebind checks shared target & retries drop-pool-targets.
	targetA := &storage.ExecutionTarget{
		ID: "r1-target-a", Name: "R1 Target A", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 0,
		Static:        &storage.StaticExecutionTargetSpec{Targets: []string{"127.0.0.1:9401"}},
	}
	if err := store.SQLiteStore.CreateExecutionTarget(targetA); err != nil {
		t.Fatalf("CreateExecutionTarget: %v", err)
	}
	pool1 := &storage.FleetPool{ID: "r1-pool-1", Name: "R1 Pool 1", CloudProvider: "static", Status: "active", ExecutionTargetID: targetA.ID, ExecutionSlot: 0}
	pool2 := &storage.FleetPool{ID: "r1-pool-2", Name: "R1 Pool 2", CloudProvider: "static", Status: "active", ExecutionTargetID: targetA.ID, ExecutionSlot: 0}
	if err := store.SaveFleetPool(pool1); err != nil {
		t.Fatalf("SaveFleetPool(1): %v", err)
	}
	if err := store.SaveFleetPool(pool2); err != nil {
		t.Fatalf("SaveFleetPool(2): %v", err)
	}
	// Changing bound ExecutionTarget's execution_slot 0 -> 1 via PUT must be rejected with 409 Conflict!
	loadedT, _ := store.GetExecutionTarget(targetA.ID)
	putBoundStatus, _, _ := wp34DoJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/system/execution-targets/"+targetA.ID, ExecutionTargetRequest{
		Name: targetA.Name, Kind: targetA.Kind, Region: targetA.Region,
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: ptrInt(1), Static: targetA.Static, UpdatedAt: loadedT.UpdatedAt,
	})
	if putBoundStatus != http.StatusConflict {
		t.Fatalf("expected 409 when changing bound execution_target slot via PUT, got %d", putBoundStatus)
	}

	p1Loaded, _ := store.GetFleetPool(pool1.ID)
	rebindSharedStatus, _, rebindSharedBody := wp34DoJSONRequest(t, http.MethodPut, primary.http.URL+"/api/v1/fleet/pools/"+pool1.ID, map[string]any{
		"name":                p1Loaded.Name,
		"cloud_provider":      "static",
		"status":              "active",
		"execution_target_id": targetA.ID,
		"execution_slot":      1,
		"updated_at":          p1Loaded.UpdatedAt,
	})
	if rebindSharedStatus != http.StatusConflict || !strings.Contains(string(rebindSharedBody), "shared") {
		t.Fatalf("expected 409 for rebinding pool with shared execution target, got %d body=%s", rebindSharedStatus, string(rebindSharedBody))
	}

	// Verify dropTargetsFromOldSlotAfterRebind retries failed drop-pool-targets RPCs via enqueueTerminalRetry when slot 1 peer transiently returns 503 then 200.
	var dropCalls atomic.Int32
	dropDone := make(chan struct{})
	var peerCommandsMu sync.Mutex
	var recordedPeerCommands []string
	origWorkerHandler := worker.http.Config.Handler
	worker.http.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/v1/commands/drop-pool-targets":
			n := dropCalls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			origWorkerHandler.ServeHTTP(w, r)
			select {
			case <-dropDone:
			default:
				close(dropDone)
			}
			return
		case "/internal/v1/commands/set-generator-drain-state":
			peerCommandsMu.Lock()
			recordedPeerCommands = append(recordedPeerCommands, "set-generator-drain-state")
			peerCommandsMu.Unlock()
		}
		origWorkerHandler.ServeHTTP(w, r)
	})
	t.Cleanup(func() { worker.http.Config.Handler = origWorkerHandler })

	primary.srv.dropTargetsFromOldSlotAfterRebind(context.Background(), pool1.ID, 1, targetA.ID, 0)
	select {
	case <-dropDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("expected failed drop-pool-targets RPC to retry via enqueueTerminalRetry (calls=%d)", dropCalls.Load())
	}

	// 3. Finding 7: restartGeneratorPod forwards set-generator-drain-state to worker slot 1 before DeletePod.
	kube := &fakeKubeRestarter{
		pods: []KubePodRef{{Name: "apexload-generator-slot-1-0", IP: "10.0.1.5"}},
	}
	primary.srv.kubeRestarter = kube
	primary.srv.k8sRestart = K8sRestartSettings{Enabled: true, Namespace: "apex"}
	primary.srv.runner.setExecutionBackend(&wp34DrainableBackend{})
	worker.srv.runner.setExecutionBackend(&wp34DrainableBackend{
		entries: []GeneratorInventoryEntry{{
			GeneratorID:   "gen-slot1-pod",
			Target:        "10.0.1.5:9090",
			Status:        "connected",
			ExecutionSlot: 1,
		}},
		drainStates: make(map[string]string),
	})
	drainBackend := worker.srv.runner.getExecutionBackend().(*wp34DrainableBackend)
	_ = worker.srv.systemInventory(context.Background())
	_, err = primary.srv.restartGeneratorPod(httptest.NewRequest(http.MethodPost, "/api/v1/system/restart", nil), SystemRestartRequest{
		TargetType: restartTargetGenerator,
		Scope:      restartScopePod,
		Target:     "10.0.1.5:9090",
		Force:      true,
	})
	if err != nil {
		t.Fatalf("restartGeneratorPod: %v", err)
	}
	peerCommandsMu.Lock()
	gotCommands := append([]string(nil), recordedPeerCommands...)
	peerCommandsMu.Unlock()
	if len(gotCommands) != 1 || gotCommands[0] != "set-generator-drain-state" {
		t.Fatalf("expected set-generator-drain-state forwarded to slot 1, got %v", gotCommands)
	}
	if len(kube.deletes) != 1 || kube.deletes[0].name != "apexload-generator-slot-1-0" {
		t.Fatalf("expected DeletePod on apexload-generator-slot-1-0, got %+v", kube.deletes)
	}
	drainBackend.mu.Lock()
	drainedState := drainBackend.drainStates["10.0.1.5:9090"]
	drainBackend.mu.Unlock()
	if drainedState != "draining" {
		t.Fatalf("expected worker backend drain state 'draining' for 10.0.1.5:9090, got %q", drainedState)
	}
}

func TestScaleOutPhase3Round1ExecutionPlansHandleQueuedGrantedTests(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	okTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okTarget.Close()
	script := makeWP32LaunchScript(t, primary, worker, okTarget.URL, "r1-plan-script")

	scnNow := time.Now().UTC()
	scn := &storage.Scenario{
		ID: "r1-plan-scn", Name: "R1 Plan Scn", ProjectID: storage.DefaultProjectID, Duration: "1m",
		CreatedAt: scnNow, UpdatedAt: scnNow,
	}
	if err := store.SaveScenario(scn, []storage.ScenarioScript{{ScenarioID: scn.ID, ScriptID: script.ID, VUsers: 1}}); err != nil {
		t.Fatalf("SaveScenario: %v", err)
	}
	if err := primary.srv.runner.refreshSchedulerContentForHASweep(); err != nil {
		t.Fatalf("refreshSchedulerContentForHASweep: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	// 1. resolveTestSlotConstraint pins 'granted' -> grantSlot and 'in_window' -> executionSlot.
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests["r1-pin-granted"] = &ManagedTest{
		ID: "r1-pin-granted", ProjectID: storage.DefaultProjectID, Status: "QUEUED",
		placementState: "granted", grantSlot: 1, grantID: "g-pin-1",
	}
	primary.srv.runner.tests["r1-pin-window"] = &ManagedTest{
		ID: "r1-pin-window", ProjectID: storage.DefaultProjectID, Status: "RUNNING",
		placementState: "in_window", executionSlot: 1,
	}
	primary.srv.runner.mu.Unlock()
	if slot, err := primary.srv.runner.resolveTestSlotConstraint("r1-pin-granted"); err != nil || slot == nil || *slot != 1 {
		t.Fatalf("resolveTestSlotConstraint(granted) = (%v, %v), want 1", slot, err)
	}
	if slot, err := primary.srv.runner.resolveTestSlotConstraint("r1-pin-window"); err != nil || slot == nil || *slot != 1 {
		t.Fatalf("resolveTestSlotConstraint(in_window) = (%v, %v), want 1", slot, err)
	}

	// 2. Sequential recovery with entry in QUEUED + granted returns deferred *remoteGrantAdmissionUnavailableError (does NOT fail entry).
	seqTest, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "Seq Granted Entry", ScriptID: script.ID, VUsers: 1, Duration: "1m", MaterializationKey: "seq-granted-mat",
	})
	if err != nil {
		t.Fatalf("CreateTest(seq): %v", err)
	}
	leaseTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	seqRun := &storage.ExecutionPlanRun{
		ID: "r1-seq-granted-run", PlanID: "r1-seq-plan", ProjectID: storage.DefaultProjectID,
		RunMode: "sequential", Status: "running", Revision: 1, CreatedAt: now, UpdatedAt: now,
		Entries: []storage.ExecutionPlanRunEntry{{
			Order: 0, PlanName: "Seq Granted", ScenarioID: scn.ID, Status: "running",
			TestID: seqTest.ID, MaterializationKey: "seq-granted-mat", RunName: seqTest.Name,
		}},
	}
	if _, err := store.CreateExecutionPlanRunIfAbsent(seqRun); err != nil {
		t.Fatalf("CreateExecutionPlanRunIfAbsent(seq): %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[seqTest.ID].placementState = "granted"
	primary.srv.runner.tests[seqTest.ID].grantSlot = 1
	primary.srv.runner.tests[seqTest.ID].grantID = "g-seq-1"
	primary.srv.runner.mu.Unlock()

	action := sequentialPlanRecoveryAction{
		runID: seqRun.ID, idx: 0, leaseTerm: leaseTerm,
		entry:    storage.ExecutionPlanEntry{Order: 0, ScenarioID: scn.ID},
		snapshot: seqRun.Entries[0], testID: seqTest.ID,
	}
	primary.srv.runner.populateSequentialRecoveryTest(&action)
	if action.start {
		t.Fatal("expected populateSequentialRecoveryTest action.start == false for QUEUED+granted")
	}
	primary.srv.runner.seqMu.Lock()
	if primary.srv.runner.seqPlanRuns == nil {
		primary.srv.runner.seqPlanRuns = make(map[string]*seqPlanRunState)
	}
	primary.srv.runner.seqPlanRuns[seqRun.ID] = &seqPlanRunState{
		runID: seqRun.ID, planID: seqRun.PlanID, projectID: storage.DefaultProjectID,
		status: "running", revision: 1, leaseTerm: leaseTerm,
		statuses: seqRun.Entries, entries: []storage.ExecutionPlanEntry{{Order: 0, ScenarioID: scn.ID}},
	}
	primary.srv.runner.seqMu.Unlock()
	resumeErr := primary.srv.runner.resumeRecoveredSequentialPlanRun(action)
	if !executionPlanStartDeferred(resumeErr) || !executionPlanOnlyDeferredStarts(resumeErr) {
		t.Fatalf("expected deferred *remoteGrantAdmissionUnavailableError from sequential recovery on QUEUED+granted, got %v", resumeErr)
	}
	gotSeqRun, _ := store.GetExecutionPlanRun(seqRun.ID)
	if gotSeqRun == nil || gotSeqRun.Status != "running" || gotSeqRun.Entries[0].Status != "running" {
		t.Fatalf("expected sequential plan run & entry to remain 'running' while QUEUED+granted, got %+v", gotSeqRun)
	}

	// 3. Parallel plan handoff retry with entry in QUEUED + granted leaves run non-failed & marks waiting without failing entry!
	parTest, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name: "Par Granted Entry", ScriptID: script.ID, VUsers: 1, Duration: "1m", MaterializationKey: "par-granted-mat",
	})
	if err != nil {
		t.Fatalf("CreateTest(par): %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[parTest.ID].placementState = "granted"
	primary.srv.runner.tests[parTest.ID].grantSlot = 1
	primary.srv.runner.tests[parTest.ID].grantID = "g-par-1"
	primary.srv.runner.mu.Unlock()
	parRun := &storage.ExecutionPlanRun{
		ID: "r1-par-granted-run", PlanID: "r1-par-plan", ProjectID: storage.DefaultProjectID,
		RunMode: "parallel", Status: "completed", Revision: 1, CreatedAt: now, UpdatedAt: now,
		Entries: []storage.ExecutionPlanRunEntry{{
			Order: 0, PlanName: "Par Granted", ScenarioID: scn.ID, Status: "created",
			TestID: parTest.ID, MaterializationKey: "par-granted-mat", RunName: parTest.Name,
		}},
	}
	if _, err := store.CreateExecutionPlanRunIfAbsent(parRun); err != nil {
		t.Fatalf("CreateExecutionPlanRunIfAbsent(par): %v", err)
	}
	handoffErr := primary.srv.runner.handoffParallelExecutionPlanTestsOnceWithTerm(parRun, leaseTerm)
	if !executionPlanStartDeferred(handoffErr) {
		t.Fatalf("expected parallel handoff on QUEUED+granted to return deferred grant wait error, got %v", handoffErr)
	}
	gotParRun, _ := store.GetExecutionPlanRun(parRun.ID)
	if gotParRun == nil || gotParRun.Status == "failed" || gotParRun.Entries[0].Status != "created" || gotParRun.Entries[0].Detail != executionPlanEntryAwaitingGenerator {
		t.Fatalf("expected parallel plan entry to stay 'created' with awaiting marker, got %+v", gotParRun)
	}
}

type wp34DrainableBackend struct {
	localExecutionBackend
	entries     []GeneratorInventoryEntry
	mu          sync.Mutex
	drainStates map[string]string
}

func (b *wp34DrainableBackend) SystemInventory(context.Context) []GeneratorInventoryEntry {
	return append([]GeneratorInventoryEntry(nil), b.entries...)
}

func (b *wp34DrainableBackend) SetGeneratorDrainState(target, state string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drainStates[target] = state
	return nil
}

func (b *wp34DrainableBackend) GeneratorDrainStates() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]string, len(b.drainStates))
	for k, v := range b.drainStates {
		out[k] = v
	}
	return out
}

func TestScaleOutPhase3Round2Regressions(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	// Finding 3: PeeksGeneratorTarget (PATCH /api/v1/system/generators/drain) and PeeksPoolID (POST /api/v1/fleet/provision-requests)
	// succeed at hop 1 on worker slot 1 instead of failing 503 controller_routing_loop.
	wBackend := &wp34DrainableBackend{
		entries:     []GeneratorInventoryEntry{{GeneratorID: "gen-slot1-r2", Target: "10.88.1.1:9090"}},
		drainStates: make(map[string]string),
	}
	worker.srv.runner.setExecutionBackend(wBackend)
	et1 := &storage.ExecutionTarget{
		ID: "r2-et-slot1", Name: "R2 ET Slot1", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 1, Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.88.1.1:9090"}},
	}
	store.seedExecTargetOverlay(et1)
	pool1 := &storage.FleetPool{
		ID: "r2-pool-slot1", Name: "R2 Pool Slot1", CloudProvider: "static", Status: "active",
		ExecutionSlot: 1, ExecutionTargetID: et1.ID, MaxSize: 2, DesiredSize: 0,
	}
	store.qmu.Lock()
	store.pools[pool1.ID] = pool1
	store.poolTarget[pool1.ID] = []string{"10.88.1.1:9090"}
	store.qmu.Unlock()
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary: %v", err)
	}
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(0)
	primary.srv.invalidateSlotPeerCache(1)

	drainStatus, _, drainBody := wp34DoJSONRequest(t, http.MethodPatch, primary.http.URL+"/api/v1/system/generators/drain", map[string]any{
		"target":      "10.88.1.1:9090",
		"drain_state": "draining",
	})
	if drainStatus != http.StatusOK {
		t.Fatalf("Finding 3(drain): status=%d body=%s", drainStatus, string(drainBody))
	}
	if gotDrain := wBackend.GeneratorDrainStates()["10.88.1.1:9090"]; gotDrain != "draining" {
		t.Fatalf("Finding 3(drain): expected worker drainState=draining, got %q", gotDrain)
	}

	provStatus, _, provBody := wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/fleet/provision-requests", map[string]any{
		"fleet_pool_id": pool1.ID,
		"desired_count": 1,
	})
	if strings.Contains(string(provBody), "controller_routing_loop") ||
		provStatus == http.StatusServiceUnavailable ||
		provStatus == http.StatusConflict ||
		(provStatus != http.StatusCreated && provStatus != http.StatusOK && !strings.Contains(string(provBody), "capacity backend is unavailable")) {
		t.Fatalf("Finding 3(provision-requests): expected worker hop-1 routing without loop/mismatch, status=%d body=%s",
			provStatus, string(provBody))
	}

	// Finding 6: validatePrimaryWindowExtensionForQuota must not double-count StartDelay / RampDown overhead.
	now := time.Now().UTC().Truncate(time.Second)
	resStart := now.Add(-1 * time.Minute)
	resEnd := now.Add(12 * time.Minute)
	newEndAt := now.Add(11*time.Minute + 30*time.Second)
	tsID := "r2-ts-bounds"
	extTestID := "r2-ext-test"
	tsMaxVU := 20
	startedAt := now.Add(-30 * time.Second)
	if err := store.SaveTest(&storage.TestRecord{
		ID: extTestID, ProjectID: storage.DefaultProjectID, Name: "R2 Extension Test",
		Status: "RUNNING", StartTime: startedAt, StartedAt: &startedAt, TotalVUsers: 10,
		Duration: int64(8 * time.Minute), Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(extTest): %v", err)
	}
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID: tsID, ProjectID: storage.DefaultProjectID,
		StartAt: resStart, EndAt: resEnd, ApprovalState: "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &tsMaxVU},
		BoundTestID:       &extTestID,
	}); err != nil {
		t.Fatalf("SaveCapacityReservation: %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests["r2-ext-test"] = &ManagedTest{
		ID:          "r2-ext-test",
		ProjectID:   storage.DefaultProjectID,
		Name:        "R2 Extension Test",
		Status:      "RUNNING",
		StartedAt:   &startedAt,
		Duration:    8 * time.Minute,
		DurationStr: "8m",
		TotalVUsers: 10,
		TimeslotID:  &tsID,
		Groups: []TestGroup{{
			Name:        "g1",
			VUsers:      10,
			StartOffset: "3m",
			RampDown:    "2m",
		}},
	}
	primary.srv.runner.mu.Unlock()
	if err := primary.srv.validatePrimaryWindowExtensionForQuota("r2-ext-test", 12, &newEndAt); err != nil {
		t.Fatalf("Finding 6: expected newEndAt fitting inside bound timeslot without double-counted StartDelay/RampDown, got %v", err)
	}

	// Finding 8: POST/PATCH/DELETE notes on a COMPLETE + in_window worker run route to worker slot 1 and succeed (not 409).
	noteRunID := "r2-note-worker-run"
	endTime := now.Add(-10 * time.Second)
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[noteRunID] = &ManagedTest{
		ID:             noteRunID,
		ProjectID:      storage.DefaultProjectID,
		Name:           "Worker Complete InWindow Note Run",
		Status:         "COMPLETE",
		EndedAt:        &endTime,
		CreatedAt:      now.Add(-time.Minute),
		executionSlot:  1,
		placementState: "in_window",
		Groups:         []TestGroup{{Name: "g1", VUsers: 1}},
	}
	worker.srv.runner.mu.Unlock()
	if err := store.SaveTest(&storage.TestRecord{
		ID: noteRunID, ProjectID: storage.DefaultProjectID, Name: "Worker Complete InWindow Note Run",
		Status: "COMPLETE", ExecutionSlot: 0, PlacementState: "unbound", StartTime: now.Add(-time.Minute), EndTime: &endTime, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(noteRun): %v", err)
	}
	store.qmu.Lock()
	store.placements[noteRunID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
	store.qmu.Unlock()
	cNoteStatus, _, cNoteBody := wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+noteRunID+"/notes", map[string]any{"body": "in-window worker note"})
	if cNoteStatus != http.StatusCreated {
		t.Fatalf("Finding 8(POST note): status=%d body=%s", cNoteStatus, string(cNoteBody))
	}
	var createdNote storage.TestNote
	if err := json.Unmarshal(cNoteBody, &createdNote); err != nil || createdNote.ID == "" {
		t.Fatalf("unmarshal note: %v body=%s", err, string(cNoteBody))
	}
	uNoteStatus, _, uNoteBody := wp34DoJSONRequest(t, http.MethodPatch, primary.http.URL+"/api/v1/tests/"+noteRunID+"/notes/"+createdNote.ID, map[string]any{
		"body": "updated worker note", "updated_at": createdNote.UpdatedAt,
	})
	if uNoteStatus != http.StatusOK {
		t.Fatalf("Finding 8(PATCH note): status=%d body=%s", uNoteStatus, string(uNoteBody))
	}
	var updatedNote storage.TestNote
	_ = json.Unmarshal(uNoteBody, &updatedNote)
	dNoteStatus, _, dNoteBody := wp34DoJSONRequest(t, http.MethodDelete, primary.http.URL+"/api/v1/tests/"+noteRunID+"/notes/"+createdNote.ID, map[string]any{
		"updated_at": updatedNote.UpdatedAt,
	})
	if dNoteStatus != http.StatusNoContent && dNoteStatus != http.StatusOK {
		t.Fatalf("Finding 8(DELETE note): status=%d body=%s", dNoteStatus, string(dNoteBody))
	}

	// Finding 9: void-refused-grant with non-generator error code does NOT set slotGeneratorWaitBackoff.
	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture primary term: %v", err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("capture worker term: %v", err)
	}
	script := makeWP32LaunchScript(t, primary, worker, "https://example.invalid", "r2-void-script")
	r2VoidTest, err := primary.srv.runner.CreateTest(CreateTestRequest{Name: "R2 Void Test", ScriptID: script.ID, VUsers: 1, Duration: "1m"})
	if err != nil {
		t.Fatalf("CreateTest(void): %v", err)
	}
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID: r2VoidTest.ID, RefKey: r2VoidTest.RefKey, ProjectID: storage.DefaultProjectID, StartTime: r2VoidTest.CreatedAt,
		TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "r2-grant-cap", ReservedVUsers: 1, WindowStartAt: now,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	primary.srv.runner.slotPlacementMu.Lock()
	delete(primary.srv.runner.generatorWaitBackoffUntil, 1)
	primary.srv.runner.slotPlacementMu.Unlock()
	worker.srv.invalidateSlotPeerCache(0)
	vStatus, vErr := worker.srv.postInternalPeerCommand(context.Background(), 0, "void-refused-grant", voidRefusedGrantRequest{
		TestID: r2VoidTest.ID, GrantID: "r2-grant-cap", GrantSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation,
		Response: executeStartGrantResponse{RefusedPreWindow: true, ErrorCode: "capacity_shortfall", ErrorMessage: "shortfall"},
	}, nil, internalCommandMaxBodyBytes)
	if vErr != nil || vStatus != http.StatusOK {
		t.Fatalf("void-refused-grant: status=%d err=%v", vStatus, vErr)
	}
	primary.srv.runner.slotPlacementMu.Lock()
	backoffAfterCap := primary.srv.runner.generatorWaitBackoffUntil[1]
	primary.srv.runner.slotPlacementMu.Unlock()
	if !backoffAfterCap.IsZero() {
		t.Fatalf("Finding 9: non-generator refusal must not set slotGeneratorWaitBackoff, got %v", backoffAfterCap)
	}

	// Finding 10: standby NewServer startup does NOT backfill missing RefKey; Primary slot-0 recovery DOES.
	sbStore := newMultiSlotMemoryLeaseStore(t, "r2-refkey-standby.db")
	if err := sbStore.SaveTest(&storage.TestRecord{
		ID: "r2-unkeyed-test", ProjectID: storage.DefaultProjectID, Name: "Unkeyed Test",
		Status: "COMPLETE", StartTime: now, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(unkeyed): %v", err)
	}
	standbyNode := startWP24ControllerNode(t, sbStore, "ctrl-r2-standby", filepath.Join(t.TempDir(), "r2-peer.json"))
	// Before acquiring slot 0, standby must NOT backfill RefKey.
	gotUnkeyed, _ := sbStore.GetTest("r2-unkeyed-test")
	if gotUnkeyed == nil || gotUnkeyed.RefKey != "" {
		t.Fatalf("Finding 10: standby boot unexpectedly backfilled RefKey=%q", gotUnkeyed.RefKey)
	}
	acquireAndAwaitWP24Slot(t, standbyNode, 0)
	gotKeyed, _ := sbStore.GetTest("r2-unkeyed-test")
	if gotKeyed == nil || gotKeyed.RefKey == "" {
		t.Fatalf("Finding 10: expected Primary slot-0 recovery to backfill RefKey, got %q", gotKeyed.RefKey)
	}

	// Finding 11: resolveSpecificHostsSlotConstraint resolves raw host:port on standalone remote static ExecutionTarget.
	et2 := &storage.ExecutionTarget{
		ID: "r2-et-slot2", Name: "R2 ET Slot2", Kind: "static", Region: "local", Status: "active",
		ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
		ExecutionSlot: 2, Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.99.0.10:9090"}},
	}
	store.seedExecTargetOverlay(et2)
	gotSlot, gotOK, sErr := primary.srv.runner.resolveSpecificHostsSlotConstraint([]string{"10.99.0.10:9090"})
	if sErr != nil || !gotOK || gotSlot != 2 {
		t.Fatalf("Finding 11: resolveSpecificHostsSlotConstraint = (%d, %v, %v), want (2, true, nil)", gotSlot, gotOK, sErr)
	}
}

func TestScaleOutPhase3Round3Regressions(t *testing.T) {
	store, primary, worker := setupWP32LaunchCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	// Finding 2: Worker PATCH /api/v1/tests/{id}/vusers enforces bound timeslot MaxVUsers on Primary quota validation.
	// Allow generous project quota (100 VUsers), while timeslot caps at 15 VUsers.
	proj, projErr := store.GetProject(storage.DefaultProjectID)
	if projErr != nil || proj == nil {
		t.Fatalf("GetProject: %v", projErr)
	}
	proj.Settings.MaxVUsers = 100
	proj.Settings.MaxConcurrentTests = 5
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tsID := "r3-ts-vuser-cap"
	runID := "wp32-r3-worker-scale"
	tsMaxVU := 15
	startedAt := now.Add(-15 * time.Second)
	scaleScript := makeWP32LaunchScript(t, primary, worker, "http://127.0.0.1:1", "r3-scale-script")
	capWindowEnd := startedAt.Add(5 * time.Minute)
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID: tsID, ProjectID: storage.DefaultProjectID,
		StartAt: now.Add(-time.Minute), EndAt: now.Add(10 * time.Minute), ApprovalState: "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &tsMaxVU},
	}); err != nil {
		t.Fatalf("SaveCapacityReservation(pre): %v", err)
	}
	scaleRec := &storage.TestRecord{
		ID: runID, RefKey: "R3-VU-1", ProjectID: storage.DefaultProjectID, Name: "R3 Worker VUser Scale Run",
		Status: "RUNNING", ExecutionSlot: 0, PlacementState: "unbound",
		TimeslotID: &tsID,
		StartTime:  startedAt, StartedAt: &startedAt, TotalVUsers: 10, Duration: int64(5 * time.Minute),
		Groups: encodeStoredGroups([]TestGroup{{Name: "g1", ScriptID: scaleScript.ID, Protocol: "http", VUsers: 10, RuntimeState: "running", script: scaleScript.Script, baseScript: scaleScript.Script}}),
	}
	if err := store.SaveTest(scaleRec); err != nil {
		t.Fatalf("SaveTest(scale): %v", err)
	}
	if err := store.SaveCapacityReservation(&storage.CapacityReservation{
		ID: tsID, ProjectID: storage.DefaultProjectID,
		StartAt: now.Add(-time.Minute), EndAt: now.Add(10 * time.Minute), ApprovalState: "approved",
		RequestedCapacity: &storage.CapacityReservationRequest{VUsers: &tsMaxVU},
		BoundTestID:       &runID,
	}); err != nil {
		t.Fatalf("SaveCapacityReservation(r3): %v", err)
	}
	store.qmu.Lock()
	wTerm, _ := worker.srv.runner.captureExecutionLeaseTerm()
	store.placements[runID] = wp32PlacementOverlay{
		ExecutionSlot:       1,
		ExecutionGeneration: wTerm.generation,
		PlacementState:      "in_window",
		ReservedVUsers:      10,
	}
	store.qmu.Unlock()
	if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register primary: %v", err)
	}
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	primary.srv.invalidateSlotPeerCache(0)
	primary.srv.invalidateSlotPeerCache(1)
	worker.srv.invalidateSlotPeerCache(0)

	scaleBackend := &wp32RuntimeControlBackend{}
	worker.srv.runner.setExecutionBackend(scaleBackend)
	pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID: runID, RefKey: "R3-VU-1", ProjectID: storage.DefaultProjectID, StartTime: startedAt,
		TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "g-r3-scale", ReservedVUsers: 10, WindowStartAt: startedAt,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	wManaged := managedTestFromRecord(scaleRec)
	wManaged.executionSlot = 1
	wManaged.placementState = "in_window"
	wManaged.reservedVUsers = 10
	wManaged.StartedAt = &startedAt
	wCtx, wCancel := context.WithCancel(context.Background())
	t.Cleanup(wCancel)
	wManaged.executionCtx = wCtx
	wManaged.cancel = wCancel
	wManaged.executionFence = wTerm.ownerID
	wManaged.executionGeneration = wTerm.generation
	wManaged.durableExecutionGeneration = wTerm.generation
	wManaged.remoteActivated = true
	wManaged.CapacityWindowStartAt = &startedAt
	wManaged.CapacityWindowEndAt = &capWindowEnd
	if err := worker.srv.runner.restoreManagedTestRuntimeAndRepair(wManaged); err != nil {
		t.Fatalf("restoreManagedTestRuntimeAndRepair(worker): %v", err)
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[runID] = wManaged
	worker.srv.runner.observeAndIndexRefKeyLocked(wManaged.RefKey, wManaged.ID)
	worker.srv.runner.mu.Unlock()

	pManaged := managedTestFromRecord(scaleRec)
	pManaged.executionSlot = 1
	pManaged.placementState = "in_window"
	pManaged.reservedVUsers = 10
	pManaged.CapacityWindowStartAt = &startedAt
	pManaged.CapacityWindowEndAt = &capWindowEnd
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[runID] = pManaged
	primary.srv.runner.observeAndIndexRefKeyLocked(pManaged.RefKey, pManaged.ID)
	primary.srv.runner.mu.Unlock()

	// Scaling to 20 exceeds bound timeslot MaxVUsers=15 (even though project quota allows 100) -> MUST be rejected.
	failScaleStatus, _, failScaleBody := wp34DoJSONRequest(t, http.MethodPatch, primary.http.URL+"/api/v1/tests/"+runID+"/vusers", map[string]any{
		"group": "g1", "target_vusers": 20, "duration": "0s",
	})
	if failScaleStatus == http.StatusOK {
		t.Fatalf("Finding 2: expected scaling past bound timeslot MaxVUsers=15 to fail, got 200: %s", string(failScaleBody))
	}
	// Scaling to 12 fits inside bound timeslot MaxVUsers=15 -> MUST succeed (or proceed past admission validation).
	okScaleStatus, _, okScaleBody := wp34DoJSONRequest(t, http.MethodPatch, primary.http.URL+"/api/v1/tests/"+runID+"/vusers", map[string]any{
		"group": "g1", "target_vusers": 12, "duration": "0s",
	})
	if okScaleStatus != http.StatusOK {
		t.Fatalf("Finding 2: expected scaling within bound timeslot (12 <= 15) to succeed, got %d: %s", okScaleStatus, string(okScaleBody))
	}

	// Finding 3: Non-peeking JSON body mutation retries once across 409 X-APEXLoad-Owner-Mismatch: 1
	// both when target1 was a stale remote peer AND when target1 was stale local capture.
	mismatchRunID := "r3-mismatch-retry-run"
	endTime := now.Add(-5 * time.Second)
	if err := store.SaveTest(&storage.TestRecord{
		ID: mismatchRunID, ProjectID: storage.DefaultProjectID, Name: "R3 Mismatch Retry Run",
		Status: "COMPLETE", ExecutionSlot: 0, PlacementState: "unbound", StartTime: now.Add(-time.Minute), EndTime: &endTime, Groups: []any{},
	}); err != nil {
		t.Fatalf("SaveTest(mismatch): %v", err)
	}
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[mismatchRunID] = &ManagedTest{
		ID: mismatchRunID, ProjectID: storage.DefaultProjectID, Name: "R3 Mismatch Retry Run",
		Status: "COMPLETE", EndedAt: &endTime, CreatedAt: now.Add(-time.Minute),
		executionSlot: 0, placementState: "completed", Groups: []TestGroup{{Name: "g1", VUsers: 1}},
	}
	primary.srv.runner.mu.Unlock()
	peerHitCount := atomic.Int32{}
	fakeStalePeer := httptest.NewServer(withSignedTestPeerResponse(worker.srv.peerKeyRing, worker.srv.controllerID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerHitCount.Add(1)
		// Simulate stale peer completing archive finalization between target1 lookup and hop-1 arrival.
		store.qmu.Lock()
		store.placements[mismatchRunID] = wp32PlacementOverlay{ExecutionSlot: 0, PlacementState: "completed"}
		store.qmu.Unlock()
		w.Header().Set(ownerMismatchHeader, "1")
		writeError(w, http.StatusConflict, "stale remote peer")
	})))
	defer fakeStalePeer.Close()
	store.qmu.Lock()
	store.placements[mismatchRunID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
	store.qmu.Unlock()
	primary.srv.slotPeerCacheMu.Lock()
	primary.srv.slotPeerCache[1] = slotPeerCacheEntry{
		controllerID: worker.srv.controllerID,
		peerAddr:     strings.TrimPrefix(fakeStalePeer.URL, "http://"),
		resolvedAt:   time.Now(),
	}
	primary.srv.slotPeerCacheMu.Unlock()
	notePayload := map[string]any{"body": "Finding 3 remote mismatch retry body"}
	retryNoteStatus, _, retryNoteBody := wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+mismatchRunID+"/notes", notePayload)
	if retryNoteStatus != http.StatusCreated || peerHitCount.Load() != 1 || !strings.Contains(string(retryNoteBody), "Finding 3 remote mismatch retry body") {
		t.Fatalf("Finding 3(remote mismatch): status=%d hits=%d body=%s", retryNoteStatus, peerHitCount.Load(), string(retryNoteBody))
	}
	// Verify localOwnerMismatchCaptureBody captures partial local reads and populates r.GetBody cleanly on retry.
	localPayload := []byte(`{"body":"Finding 3 local capture body"}`)
	localReq := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+mismatchRunID+"/notes", io.NopCloser(bytes.NewReader(localPayload)))
	capture := newLocalOwnerMismatchCaptureBody(localReq.Body, requestMaxBodyBytes(localReq))
	localReq.Body = capture
	partial := make([]byte, 8)
	if n, rErr := localReq.Body.Read(partial); rErr != nil || n != 8 {
		t.Fatalf("local capture partial read: n=%d err=%v", n, rErr)
	}
	if !capture.populateGetBodyAfterInterceptedMismatch(localReq) || !canRetryAfterOwnerMismatch(localReq) {
		t.Fatalf("Finding 3(local capture): expected rewindable body after intercepted mismatch")
	}
	if err := resetRequestBodyForRetry(localReq); err != nil {
		t.Fatalf("resetRequestBodyForRetry: %v", err)
	}
	replayed, err := io.ReadAll(localReq.Body)
	if err != nil || string(replayed) != string(localPayload) {
		t.Fatalf("Finding 3(local capture): replayed=%q err=%v, want %q", string(replayed), err, string(localPayload))
	}

	// Finding 4: Note created on terminal in_window worker run BEFORE run_archives exists persists archive_refresh_jobs,
	// both worker and Primary skip while still in_window, and Primary processes it after CompleteArchiveFinalization transitions completed.
	archiveRoot := t.TempDir()
	t.Setenv("APEXLOAD_ARCHIVE_DIR", archiveRoot)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	r3ArchQuota := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r3-archive-refresh.db"))
	r3ArchOverlay := sqliteOverlay(r3ArchQuota)
	r3ArchTest, r3ArchRec := createArchiveFinalizationTest(t, r3ArchQuota.SQLiteStore, "r3-worker-inwin-archive", archiveRoot)
	if err := os.Remove(filepath.Join(archiveRoot, r3ArchTest.ID, testNotesArchiveFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove initial test_notes.json: %v", err)
	}
	// Place run in worker slot 1, placement_state=in_window, WITH pending archive_finalization_jobs and NO run_archives row yet.
	if err := r3ArchQuota.DeleteRunArchive(r3ArchTest.ID); err != nil {
		t.Fatalf("DeleteRunArchive: %v", err)
	}
	finalJob := &storage.ArchiveFinalizationJob{
		TestID:        r3ArchTest.ID,
		ProjectID:     r3ArchTest.ProjectID,
		IntentToken:   "r3-fin-intent-1",
		ArchiveRecord: *r3ArchRec,
	}
	if err := r3ArchQuota.SaveArchiveFinalizationJob(finalJob); err != nil {
		t.Fatalf("SaveArchiveFinalizationJob: %v", err)
	}
	r3ArchQuota.qmu.Lock()
	r3ArchQuota.placements[r3ArchTest.ID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
	r3ArchQuota.qmu.Unlock()
	// Simulate pre-completion worker note edit before run_archives row is committed:
	if err := r3ArchOverlay.CreateTestNoteAndArchiveRefresh(&storage.TestNote{
		ID: "r3-note-during-upload", TestID: r3ArchTest.ID, Body: "note during archive upload",
		CreatedBy: "op", UpdatedBy: "op", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateTestNoteAndArchiveRefresh: %v", err)
	}
	refreshJob, err := r3ArchOverlay.GetArchiveRefreshJob(r3ArchTest.ID)
	if err != nil || refreshJob == nil {
		t.Fatalf("Finding 4: expected archive_refresh_jobs persisted during in_window before run_archives, got (%v, %v)", refreshJob, err)
	}
	// Worker slot 1 calling processArchiveRefreshJob -> MUST leave refreshJob untouched for Primary!
	wArchRunner := NewTestRunner(1, NewHub(), r3ArchOverlay, WithExecutionLeadership(newSlotExecutionLeadership(&fakeLeaseStore{dfltOK: true}, "r3-w1", 1)))
	wArchRunner.leadership.leader.Store(true)
	wArchRunner.leadership.reconciling.Store(false)
	if err := wArchRunner.processArchiveRefreshJob(context.Background(), refreshJob); err != nil {
		t.Fatalf("worker processArchiveRefreshJob: %v", err)
	}
	// Primary slot 0 also skips while placement_state is still in_window.
	pArchRunner := NewTestRunner(1, NewHub(), r3ArchOverlay)
	if err := pArchRunner.processArchiveRefreshJob(context.Background(), refreshJob); err != nil {
		t.Fatalf("Primary pre-completed processArchiveRefreshJob: %v", err)
	}
	stillPending, err := r3ArchOverlay.GetArchiveRefreshJob(r3ArchTest.ID)
	if err != nil || stillPending == nil || stillPending.IntentToken != refreshJob.IntentToken {
		t.Fatalf("Finding 4: expected refresh job pending while in_window, got (%+v, %v)", stillPending, err)
	}
	// Initial archive finalization commits run_archives (refreshToken="") -> closes placement_state='completed' and preserves refreshJob.
	committed, err := r3ArchOverlay.CompleteArchiveFinalization(r3ArchTest.ID, finalJob.IntentToken, "", r3ArchRec)
	if err != nil || !committed {
		t.Fatalf("CompleteArchiveFinalization: committed=%v err=%v", committed, err)
	}
	r3ArchQuota.qmu.Lock()
	r3ArchQuota.placements[r3ArchTest.ID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "completed"}
	r3ArchQuota.qmu.Unlock()
	// Now Primary slot 0 runs processArchiveRefreshJob -> embeds r3-note-during-upload into test_notes.json and deletes refreshJob.
	if err := pArchRunner.processArchiveRefreshJob(context.Background(), stillPending); err != nil {
		t.Fatalf("Primary processArchiveRefreshJob: %v", err)
	}
	if _, err := r3ArchOverlay.GetArchiveRefreshJob(r3ArchTest.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("Finding 4: expected archive_refresh_jobs deleted after Primary refresh, got err=%v", err)
	}
	committedArchive, err := r3ArchOverlay.GetRunArchive(r3ArchTest.ID)
	if err != nil || committedArchive == nil {
		t.Fatalf("Finding 4: GetRunArchive after Primary refresh: (%+v, %v)", committedArchive, err)
	}
	notesRaw, err := os.ReadFile(filepath.Join(committedArchive.ArchivePath, testNotesArchiveFileName))
	if err != nil || !strings.Contains(string(notesRaw), "note during archive upload") {
		t.Fatalf("Finding 4: expected refreshed archive at %q to include note uploaded during in_window, err=%v raw=%s", committedArchive.ArchivePath, err, string(notesRaw))
	}
}

func TestScaleOutPhase3Round4Regressions(t *testing.T) {
	// Finding 1: Lock ordering under concurrent ScaleVUsers, AdjustDuration, ResumeTest, and ApplyRuntimeAdjustment (no AB-BA deadlock).
	t.Run("Finding1_NoLockOrderInversion", func(t *testing.T) {
		runner := NewTestRunner(2, NewHub(), nil)
		backend := &scalableExecutionBackendSpy{calls: make(chan scaleBackendCall, 256)}
		runner.setExecutionBackend(backend)
		go func() {
			for range backend.calls {
			}
		}()
		t.Cleanup(func() { close(backend.calls) })

		now := time.Now().UTC()
		testID := "r4-lock-order"
		runner.mu.Lock()
		runner.tests[testID] = &ManagedTest{
			ID:           testID,
			Name:         "R4 Lock Order",
			Status:       "RUNNING",
			ScenarioMode: "vuser_driven",
			ProjectID:    storage.DefaultProjectID,
			Duration:     5 * time.Minute,
			DurationStr:  "5m",
			TotalVUsers:  10,
			StartedAt:    &now,
			CreatedAt:    now,
			Groups: []TestGroup{
				{Name: "buyers", VUsers: 5, currentVUsers: 5},
				{Name: "browsers", VUsers: 5, currentVUsers: 5},
			},
		}
		runner.mu.Unlock()

		var wg sync.WaitGroup
		stopAt := time.Now().Add(250 * time.Millisecond)
		wg.Add(3)
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				_ = runner.ScaleVUsers(testID, "buyers", 4+(i%5))
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				_ = runner.AdjustDuration(testID, time.Duration(4+(i%3))*time.Minute)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				preview, err := runner.PreviewRuntimeAdjustment(testID, RuntimeAdjustmentRequest{
					Groups: []RuntimeAdjustmentGroupRequest{{Name: "buyers", TargetDuration: "6m", TargetVUsers: ptrInt(6 + (i % 3))}},
				})
				if err == nil && preview != nil && preview.Decision == "allowed" {
					_, _ = runner.ApplyRuntimeAdjustment(testID, RuntimeAdjustmentRequest{
						ExpectedRevision: preview.Revision,
						Groups:           []RuntimeAdjustmentGroupRequest{{Name: "buyers", TargetDuration: "6m", TargetVUsers: ptrInt(6 + (i % 3))}},
					})
				}
			}
		}()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Finding 1: concurrent ScaleVUsers/AdjustDuration/ApplyRuntimeAdjustment deadlocked")
		}
	})

	// Findings 2 & 3: Open-ended TerminationMode=="iterations" preserves CapacityWindowEndAt==nil and window_end_at==NULL on ResumeTest & ApplyRuntimeAdjustment;
	// gradual VUser ramp checks current==target before reserving and shrinks unreached ceiling on cancel/replace/finish.
	t.Run("Finding2And3_IterationsWindowAndGradualRampQuota", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		proj, err := store.GetProject(storage.DefaultProjectID)
		if err != nil || proj == nil {
			t.Fatalf("GetProject: %v", err)
		}
		proj.Settings.MaxVUsers = 100
		proj.Settings.MaxConcurrentTests = 5
		if err := store.SaveProject(proj); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
		pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
		wTerm, _ := worker.srv.runner.captureExecutionLeaseTerm()
		now := time.Now().UTC().Truncate(time.Microsecond)
		startedAt := now.Add(-time.Minute)
		pausedAt := now.Add(-15 * time.Second)
		runID := "wp32-r4-iter-resume"

		rec := &storage.TestRecord{
			ID:              runID,
			RefKey:          "WPR4-IT",
			ProjectID:       storage.DefaultProjectID,
			Name:            "R4 Iterations & Ramp",
			Status:          "QUEUED",
			TerminationMode: "iterations",
			ScenarioMode:    "vuser_driven",
			Duration:        int64(10 * time.Minute),
			TotalVUsers:     10,
			StartTime:       startedAt,
			Groups:          encodeStoredGroups([]TestGroup{{Name: "g1", VUsers: 10}}),
		}
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest: %v", err)
		}
		if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
			TestID: runID, RefKey: "WPR4-IT", ProjectID: storage.DefaultProjectID, StartTime: startedAt,
			TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "g-r4-iter",
			ReservedVUsers: 10, WindowStartAt: startedAt,
		}); gErr != nil || !held {
			t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
		}
		acceptRec := *rec
		acceptRec.Status = "INITIALIZING"
		acceptRec.ExecutionSlot = 1
		acceptRec.ExecutionGeneration = wTerm.generation
		acceptRec.PlacementState = "in_window"
		acceptRec.ReservedVUsers = 10
		acceptRec.StartedAt = &startedAt
		if saved, sErr := store.SaveTestStartWithGrantAcceptance(&acceptRec, "controller-execution-slot-1", wTerm.ownerID, storage.TestStartGrantAcceptance{
			GrantID: "g-r4-iter", ExpectedGeneration: wTerm.generation,
		}, storage.DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
			t.Fatalf("SaveTestStartWithGrantAcceptance: saved=%v err=%v", saved, sErr)
		}
		if _, uErr := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(runID, "PAUSED", nil, "", "", "controller-execution-slot-1", wTerm.ownerID); uErr != nil {
			t.Fatalf("UpdateTestStatus(PAUSED): %v", uErr)
		}
		store.qmu.Lock()
		store.placements[runID] = wp32PlacementOverlay{
			ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window", ReservedVUsers: 10,
		}
		store.qmu.Unlock()

		execCtx, cancelExec := context.WithCancel(context.Background())
		t.Cleanup(cancelExec)
		managed := managedTestFromRecord(&acceptRec)
		managed.Status = "PAUSED"
		managed.TerminationMode = "iterations"
		managed.StartedAt = &startedAt
		managed.PausedAt = &pausedAt
		managed.executionSlot = 1
		managed.placementState = "in_window"
		managed.reservedVUsers = 10
		managed.executionCtx = execCtx
		managed.cancel = cancelExec
		managed.executionFence = wTerm.ownerID
		managed.executionGeneration = wTerm.generation
		managed.durableExecutionGeneration = wTerm.generation
		managed.distributedTestRuntime.remoteTargetStates = map[string]string{"127.0.0.1:9091": "PAUSED"}

		backend := &wp32RuntimeControlBackend{paused: true}
		worker.srv.runner.setExecutionBackend(backend)
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[runID] = managed
		worker.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
		worker.srv.runner.mu.Unlock()

		// Finding 2a: ResumeTest on TerminationMode=="iterations" must preserve nil window_end_at.
		if err := worker.srv.runner.ResumeTest(runID); err != nil {
			t.Fatalf("ResumeTest(iterations): %v", err)
		}
		qAfterResume, qErr := store.GetTestQuotaReservation(context.Background(), runID)
		if qErr != nil || qAfterResume == nil || qAfterResume.WindowEndAt != nil {
			t.Fatalf("Finding 2: ResumeTest(iterations) leaked WindowEndAt=%+v (err=%v)", qAfterResume, qErr)
		}

		// Finding 2b: ApplyRuntimeAdjustment on TerminationMode=="iterations" must preserve nil window_end_at and CapacityWindowEndAt==nil.
		preview, err := worker.srv.runner.PreviewRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetVUsers: ptrInt(12)}},
		})
		if err != nil || preview == nil || preview.Decision != "allowed" {
			t.Fatalf("PreviewRuntimeAdjustment: (%+v, %v)", preview, err)
		}
		if _, err := worker.srv.runner.ApplyRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
			ExpectedRevision: preview.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetVUsers: ptrInt(12)}},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment(iterations): %v", err)
		}
		qAfterAdj, _ := store.GetTestQuotaReservation(context.Background(), runID)
		worker.srv.runner.mu.RLock()
		winEndLocal := managed.CapacityWindowEndAt
		worker.srv.runner.mu.RUnlock()
		if qAfterAdj == nil || qAfterAdj.WindowEndAt != nil || winEndLocal != nil {
			t.Fatalf("Finding 2: ApplyRuntimeAdjustment(iterations) leaked window end: quota=%+v local=%v", qAfterAdj, winEndLocal)
		}

		// Finding 3a: startVUserScaleRamp when currentVUsers == targetVUsers returns cleanly without changing reserved_vusers.
		if ramp, err := worker.srv.runner.startVUserScaleRamp(context.Background(), runID, "g1", 12, time.Second); err != nil || ramp != nil {
			t.Fatalf("Finding 3a: startVUserScaleRamp(current==target) = (%v, %v), want (nil, nil)", ramp, err)
		}

		// Finding 3b: start gradual ramp 12 -> 40, then cancel before steps complete -> reserved_vusers shrinks back to 12.
		// Switch mode to duration so gradual ramp is allowed without iteration-control rejection.
		worker.srv.runner.mu.Lock()
		managed.TerminationMode = "duration"
		worker.srv.runner.mu.Unlock()
		ramp, err := worker.srv.runner.startVUserScaleRamp(context.Background(), runID, "g1", 40, 10*time.Second)
		if err != nil || ramp == nil {
			t.Fatalf("startVUserScaleRamp(40): ramp=%v err=%v", ramp, err)
		}
		qDuringRamp, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qDuringRamp == nil || qDuringRamp.ReservedVUsers != 40 {
			t.Fatalf("expected ReservedVUsers=40 while ramp active, got %+v", qDuringRamp)
		}
		ramp.cancel()
		select {
		case <-ramp.done:
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled ramp did not finish")
		}
		qAfterCancel, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qAfterCancel == nil || qAfterCancel.ReservedVUsers != 12 {
			t.Fatalf("Finding 3b: expected ReservedVUsers to shrink back to 12 after cancelled ramp, got %+v", qAfterCancel)
		}
	})

	// Finding 5: Local 409 owner mismatch retry consumes rate limit once and does NOT double-record auth.login.
	t.Run("Finding5_RateLimitAndLoginAuditSingleOnRetry", func(t *testing.T) {
		t.Setenv("APEXLOAD_API_KEY_RATE_LIMIT_PER_MINUTE", "1")
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		enableTrustedHeaderAuth(t, primary.srv)
		worker.srv.runner.loadSystemSettings(2)
		if err := primary.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register primary: %v", err)
		}
		if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register worker: %v", err)
		}

		svcKey := "r4-single-meter-svc-key"
		sum := sha256.Sum256([]byte(svcKey))
		now := time.Now().UTC()
		if err := store.SaveServiceAccount(&storage.ServiceAccount{
			ID: "r4-svc-1", Name: "R4 Svc", KeyHash: fmt.Sprintf("%x", sum[:]),
			Active: true, GlobalRoles: []string{RoleSystemAdmin}, Scopes: []string{"automation:*"},
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveServiceAccount: %v", err)
		}
		if err := store.SaveUser(&storage.User{
			ID: "r4-audit-user", Subject: "r4-audit-user", Active: true,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveUser: %v", err)
		}
		if err := store.SaveUserRoleBinding(&storage.UserRoleBinding{
			ID: "r4-audit-admin", UserID: "r4-audit-user", ScopeType: "global",
			Role: RoleSystemAdmin, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveUserRoleBinding: %v", err)
		}

		// Create a run placed in slot 1 (worker), while primary has stale placement overlay slot=0 so hop0 executes locally first!
		runID := "r4-mismatch-ratelimit-run"
		if err := store.SaveTest(&storage.TestRecord{
			ID: runID, ProjectID: storage.DefaultProjectID, Name: "R4 Mismatch RateLimit",
			Status: "RUNNING", ExecutionSlot: 1, PlacementState: "in_window", StartTime: now.Add(-time.Minute), Groups: []any{},
		}); err != nil {
			t.Fatalf("SaveTest: %v", err)
		}
		// Seed slot 1 as owner of runID on worker so hop1 succeeds when creating note.
		worker.srv.runner.mu.Lock()
		worker.srv.runner.tests[runID] = &ManagedTest{
			ID: runID, ProjectID: storage.DefaultProjectID, Name: "R4 Mismatch RateLimit",
			Status: "RUNNING", CreatedAt: now.Add(-time.Minute), executionSlot: 1, placementState: "in_window",
			Groups: []TestGroup{{Name: "g1", VUsers: 1}},
		}
		worker.srv.runner.mu.Unlock()
		// Seed primary locally as thinking slot=0 until handler returns 409 mismatch and updates store placement to slot=1!
		primary.srv.runner.mu.Lock()
		primary.srv.runner.tests[runID] = &ManagedTest{
			ID: runID, ProjectID: storage.DefaultProjectID, Name: "R4 Mismatch RateLimit",
			Status: "RUNNING", CreatedAt: now.Add(-time.Minute), executionSlot: 1, placementState: "in_window",
			Groups: []TestGroup{{Name: "g1", VUsers: 1}},
		}
		primary.srv.runner.mu.Unlock()
		// Intercept worker LookupTestPlacement on primary to return slot=0 on call 1 and slot=1 on call 2 (fresh retry),
		// by setting store placement to slot 0 first and having a thin wrapper via primary local mismatch:
		store.qmu.Lock()
		store.placements[runID] = wp32PlacementOverlay{ExecutionSlot: 0, PlacementState: "in_window"}
		store.qmu.Unlock()
		// Wait: on primary, handleCreateTestNote checks requireTestExecutionSlot -> ManagedTest has executionSlot: 1 so primary returns 409 X-APEXLoad-Owner-Mismatch!
		// Before retry, update store placement to slot=1 on a one-shot hook? Even simpler: let target1 route to a fake remote peer with X-APEXLoad-Owner-Mismatch:1
		// AND also test local target1 returning mismatch by switching store placement right when primary's handler runs — actually primary's worker.srv IS slot 1, so let's flip store placement inside primary's note handler? No: fake peer handles target1 -> flips store to slot 0 -> target2 runs locally! Wait: if target1 is LOCAL (slot 0 in store while ManagedTest has executionSlot=1), when primary's handler returns 409 mismatch, primary invalidates cache & calls resolveRouteOwnerTarget(..., forceFresh=true) which reads store.placements; we want a test of LOCAL target1 -> peer target2 AND auth login count!
		// We can run target1 locally on primary (store says slot=0 while ManagedTest has executionSlot=1? If store says slot=0, target2 would also see slot=0 unless updated). Use a quick spy wrapper on store or flip store in a goroutine/pre-hook? Better: keep fakeStaleLocal on primary? No, primary IS target1 when store says slot=0, and to make target2 see slot=1 we wrap primary.srv.cache.SetSlotOwner or override nothing: swap store placement right inside a middleware around next? No, test directly via primary.srv.withOwnerRouting!
		var flipped atomic.Bool
		testHandler := primary.srv.withOwnerRouting("POST /api/v1/tests/{id}/notes", authMiddleware(
			primary.srv.authSettingsForRequest, primary.srv.store, primary.srv.cache,
			withAuthAuditRecorder(primary.srv),
		)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !flipped.Swap(true) {
				store.qmu.Lock()
				store.placements[runID] = wp32PlacementOverlay{ExecutionSlot: 1, PlacementState: "in_window"}
				store.qmu.Unlock()
				writeOwnerSlotMismatchConflict(w, "slot moved to 1")
				return
			}
			w.WriteHeader(http.StatusCreated)
		})))
		primary.srv.invalidateSlotPeerCache(0)
		primary.srv.invalidateSlotPeerCache(1)
		worker.srv.invalidateSlotPeerCache(0)
		req := httptest.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/tests/"+runID+"/notes", strings.NewReader(`{"body":"retry rate-limit note"}`))
		req.SetPathValue("id", runID)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-APEXLoad-API-Key", svcKey)
		// Force trusted-header auth also via user headers on a second request for auth.login check; first check rate limit!
		rec := httptest.NewRecorder()
		testHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("Finding 5(rate-limit): expected retry after local mismatch to succeed 201 on worker (consuming only 1 token), got %d: %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-RateLimit-Remaining") != "0" {
			t.Fatalf("Finding 5(rate-limit): expected X-RateLimit-Remaining=0, got %q", rec.Header().Get("X-RateLimit-Remaining"))
		}

		// Trusted-header user login audit must fire once on success and 0 times for the intercepted mismatch attempt.
		flipped.Store(false)
		store.qmu.Lock()
		store.placements[runID] = wp32PlacementOverlay{ExecutionSlot: 0, PlacementState: "in_window"}
		store.qmu.Unlock()
		beforeAudits, _ := store.ListAuditEvents(storage.AuditEventFilter{Action: "auth.session.login", Limit: 100})
		reqLogin := httptest.NewRequest(http.MethodPost, primary.http.URL+"/api/v1/tests/"+runID+"/notes", strings.NewReader(`{"body":"retry audit note"}`))
		reqLogin.SetPathValue("id", runID)
		reqLogin.Header.Set("Content-Type", "application/json")
		reqLogin.Header.Set("X-Auth-Request-User", "r4-audit-user")
		reqLogin.Header.Set("X-APEXLoad-Roles", RoleSystemAdmin)
		recLogin := httptest.NewRecorder()
		testHandler.ServeHTTP(recLogin, reqLogin)
		if recLogin.Code != http.StatusCreated {
			t.Fatalf("Finding 5(audit): expected 201 after retry, got %d: %s", recLogin.Code, recLogin.Body.String())
		}
		afterAudits, _ := store.ListAuditEvents(storage.AuditEventFilter{Action: "auth.session.login", Limit: 100})
		if delta := len(afterAudits) - len(beforeAudits); delta != 1 {
			t.Fatalf("Finding 5(audit): expected exactly 1 auth.session.login audit across local mismatch + peer retry, got delta=%d", delta)
		}
	})

	// Finding 6 (API level): DELETE /api/v1/compute/execution-targets/{id} enforces Primary lease and blocks active capacity refs.
	t.Run("Finding6_APIExecutionTargetDeleteFencing", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		et := &storage.ExecutionTarget{
			ID: "r4-api-et-del", Name: "R4 API ET Del", Kind: "static", Region: "local",
			ConnectivityMode: "direct", StandingOwner: "apex", BurstOwner: "disabled", ArchiveMode: "controller_pull",
			ExecutionSlot: 0, Status: "active", Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.55.0.1:9090"}},
		}
		pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
		if held, err := store.CreateExecutionTargetIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, et); err != nil || !held {
			t.Fatalf("CreateExecutionTargetIfLeaseHeld: held=%v err=%v", held, err)
		}
		now := time.Now().UTC()
		if err := store.SaveProvisioningRequest(&storage.ProvisioningRequest{
			ID: "r4-api-prov", FleetPoolID: "missing-pool", ExecutionTargetID: et.ID, ExecutionSlot: 0,
			Status: "provisioning", DesiredCount: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("SaveProvisioningRequest: %v", err)
		}
		delStatus, _, delBody := wp34DoJSONRequest(t, http.MethodDelete, primary.http.URL+"/api/v1/system/execution-targets/"+et.ID, nil)
		if delStatus != http.StatusConflict {
			t.Fatalf("Finding 6: expected 409 when provisioning_requests active, got %d: %s", delStatus, string(delBody))
		}
		if err := store.SaveProvisioningRequest(&storage.ProvisioningRequest{
			ID: "r4-api-prov", FleetPoolID: "missing-pool", ExecutionTargetID: et.ID, ExecutionSlot: 0,
			Status: "failed", DesiredCount: 1, CreatedAt: now, UpdatedAt: now.Add(time.Second),
		}); err != nil {
			t.Fatalf("SaveProvisioningRequest(failed): %v", err)
		}
		delStatus, _, delBody = wp34DoJSONRequest(t, http.MethodDelete, primary.http.URL+"/api/v1/system/execution-targets/"+et.ID, nil)
		if delStatus != http.StatusNoContent {
			t.Fatalf("Finding 6: expected 204 once provisioning request terminal, got %d: %s", delStatus, string(delBody))
		}
	})

	// Finding 7: restartGeneratorWorkload matches slot-N StatefulSets, gates only on targetSlot's runs/VUsers, and returns 404 for unknown slot targets.
	t.Run("Finding7_WorkloadRestartSlotMatchingAndScoping", func(t *testing.T) {
		entries := []GeneratorInventoryEntry{
			{Target: "10.0.0.1:9090", GeneratorID: "apexload-generator-0", Status: "connected", ActiveVUsers: 9, ExecutionSlot: 0},
		}
		server, _, restarter, spyStore := newRestartServer(t, entries)
		server.scaleOutEnabled = true
		server.scaleOutMaxSlots = 4
		server.runner.scaleOutEnabled = true
		server.runner.scaleOutMaxSlots = 4
		slot1 := 1
		server.store = &r4RestartLiveInstanceStore{
			metricsStoreSpy: spyStore,
			instances: []storage.ControllerInstanceRecord{
				{ID: "ctrl-slot-1", ExecutionSlot: &slot1, State: "active"},
			},
		}
		server.runner.peerCommandCaller = func(_ context.Context, targetSlot int, command string, _ any, out any, _ int64) (int, error) {
			if targetSlot == 1 && command == "slot-inventory" {
				if resp, ok := out.(*slotInventoryResponse); ok && resp != nil {
					*resp = slotInventoryResponse{
						ExecutionSlot: 1,
						Inventory: []GeneratorInventoryEntry{
							{Target: "10.0.1.1:9090", GeneratorID: "apexload-generator-slot-1-0", Status: "connected", ActiveVUsers: 0, ExecutionSlot: 1},
						},
					}
				}
				return http.StatusOK, nil
			}
			return http.StatusNotFound, errors.New("unexpected peer command")
		}
		server.runner.mu.Lock()
		server.runner.tests["r4-slot0-busy"] = &ManagedTest{
			ID: "r4-slot0-busy", Status: "RUNNING", executionSlot: 0, intendedSlot: 0, placementState: "in_window",
		}
		server.runner.mu.Unlock()

		// Unknown slot target must return 404 instead of silently falling back to slot 0.
		badResp, _ := postRestart(t, server, SystemRestartRequest{
			TargetType: restartTargetGenerator, Scope: restartScopeWorkload,
			Target: "apexload-generator-slot-99", Reason: "check unknown", Confirmation: "apexload-generator-slot-99",
		})
		if badResp.Code != http.StatusNotFound {
			t.Fatalf("Finding 7: expected 404 for unknown slot workload target, got %d: %s", badResp.Code, badResp.Body.String())
		}

		// Slot 1 is idle while slot 0 has an active run and 9 VUsers -> restarting slot 1 StatefulSet must succeed!
		okResp, okResult := postRestart(t, server, SystemRestartRequest{
			TargetType: restartTargetGenerator, Scope: restartScopeWorkload,
			Target: "apexload-generator-slot-1", Reason: "roll slot 1", Confirmation: "apexload-generator-slot-1",
		})
		if okResp.Code != http.StatusOK || okResult.Workload != "apexload-generator-slot-1" || okResult.ActiveVUsers != 0 || okResult.ActiveRunCount != 0 {
			t.Fatalf("Finding 7: slot 1 restart = (%d, %+v) body=%s", okResp.Code, okResult, okResp.Body.String())
		}
		calls := restarter.rolloutCalls()
		if len(calls) != 1 || calls[0].name != "apexload-generator-slot-1" {
			t.Fatalf("Finding 7: rollout calls = %#v, want apexload-generator-slot-1", calls)
		}
	})
}

func setupWP32WorkerManagedRun(t *testing.T, id string, maxProjectVUsers int, groups []TestGroup) (*wp32LaunchSlotStore, *wp24TestNode, *wp24TestNode, *ManagedTest) {
	t.Helper()
	store, primary, worker := setupWP32LaunchCluster(t)
	t.Cleanup(func() {
		cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)
	})
	proj, err := store.GetProject(storage.DefaultProjectID)
	if err != nil || proj == nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxVUsers = maxProjectVUsers
	proj.Settings.MaxConcurrentTests = 5
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject: %v", err)
	}
	pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
	wTerm, _ := worker.srv.runner.captureExecutionLeaseTerm()
	now := time.Now().UTC().Truncate(time.Microsecond)
	startedAt := now.Add(-time.Minute)
	winEnd := startedAt.Add(10 * time.Minute)
	total := 0
	for _, g := range groups {
		total += g.VUsers
	}
	rec := &storage.TestRecord{
		ID:                  id,
		RefKey:              "WPR5-" + id[len(id)-3:],
		ProjectID:           storage.DefaultProjectID,
		Name:                "R5 " + id,
		Status:              "QUEUED",
		TerminationMode:     "duration",
		ScenarioMode:        "vuser_driven",
		Duration:            int64(10 * time.Minute),
		TotalVUsers:         total,
		StartTime:           startedAt,
		CapacityWindowEndAt: &winEnd,
		Groups:              encodeStoredGroups(groups),
	}
	if err := store.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if held, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID: id, RefKey: rec.RefKey, ProjectID: storage.DefaultProjectID, StartTime: startedAt,
		TargetSlot: 1, GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "g-" + id,
		ReservedVUsers: total, WindowStartAt: startedAt, WindowEndAt: &winEnd,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	acceptRec := *rec
	acceptRec.Status = "INITIALIZING"
	acceptRec.ExecutionSlot = 1
	acceptRec.ExecutionGeneration = wTerm.generation
	acceptRec.PlacementState = "in_window"
	acceptRec.ReservedVUsers = total
	acceptRec.StartedAt = &startedAt
	acceptRec.CapacityWindowEndAt = &winEnd
	if saved, sErr := store.SaveTestStartWithGrantAcceptance(&acceptRec, "controller-execution-slot-1", wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID: "g-" + id, ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); sErr != nil || !saved {
		t.Fatalf("SaveTestStartWithGrantAcceptance: saved=%v err=%v", saved, sErr)
	}
	if _, uErr := store.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, "RUNNING", nil, "", "", "controller-execution-slot-1", wTerm.ownerID); uErr != nil {
		t.Fatalf("UpdateTestStatus(RUNNING): %v", uErr)
	}
	store.qmu.Lock()
	store.placements[id] = wp32PlacementOverlay{
		ExecutionSlot: 1, ExecutionGeneration: wTerm.generation, PlacementState: "in_window", ReservedVUsers: total,
		CapacityWindowEndAt: cloneTimePtr(&winEnd),
	}
	store.qmu.Unlock()

	execCtx, cancelExec := context.WithCancel(context.Background())
	t.Cleanup(cancelExec)
	managed := managedTestFromRecord(&acceptRec)
	managed.Status = "RUNNING"
	managed.StartedAt = &startedAt
	managed.CapacityWindowEndAt = &winEnd
	managed.executionSlot = 1
	managed.placementState = "in_window"
	managed.reservedVUsers = total
	managed.executionCtx = execCtx
	managed.cancel = cancelExec
	managed.executionFence = wTerm.ownerID
	managed.executionGeneration = wTerm.generation
	managed.durableExecutionGeneration = wTerm.generation
	managed.distributedTestRuntime.remoteTargetStates = map[string]string{"127.0.0.1:9091": "RUNNING"}

	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[id] = managed
	worker.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
	worker.srv.runner.mu.Unlock()
	return store, primary, worker, managed
}

func TestScaleOutPhase3Round5Regressions(t *testing.T) {
	setupWorkerManagedRun := func(t *testing.T, id string, groups []TestGroup) (*wp32LaunchSlotStore, *wp24TestNode, *wp24TestNode, *ManagedTest) {
		return setupWP32WorkerManagedRun(t, id, 200, groups)
	}

	// Finding 1: ApplyRuntimeAdjustment gradual transition transfers quota shrink ownership onto each gradual ramp
	// and activeAndRampFloorVUsersLocked accounts for simultaneous multi-group ramps.
	t.Run("High1_ApplyRuntimeAdjustmentGradualRampShrinksOnCancel", func(t *testing.T) {
		runID := "wp32-r5-adj-grad"
		store, _, worker, managed := setupWorkerManagedRun(t, runID, []TestGroup{
			{Name: "g1", VUsers: 6, currentVUsers: 6},
			{Name: "g2", VUsers: 6, currentVUsers: 6},
		})
		worker.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})

		preview, err := worker.srv.runner.PreviewRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
			Transition:   "gradual",
			RampDuration: "10s",
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(20)},
				{Name: "g2", TargetVUsers: ptrInt(15)},
			},
		})
		if err != nil || preview == nil || preview.Decision != "allowed" {
			t.Fatalf("PreviewRuntimeAdjustment: (%+v, %v)", preview, err)
		}
		if _, err := worker.srv.runner.ApplyRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
			ExpectedRevision: preview.Revision,
			Transition:       "gradual",
			RampDuration:     "10s",
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(20)},
				{Name: "g2", TargetVUsers: ptrInt(15)},
			},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment(gradual): %v", err)
		}
		qPeak, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qPeak == nil || qPeak.ReservedVUsers != 35 {
			t.Fatalf("expected ReservedVUsers=35 during multi-group gradual ramps, got %+v", qPeak)
		}

		worker.srv.runner.mu.RLock()
		ramp1 := managed.vuserScaleRamps["g1"]
		ramp2 := managed.vuserScaleRamps["g2"]
		worker.srv.runner.mu.RUnlock()
		if ramp1 == nil || ramp2 == nil {
			t.Fatalf("expected both gradual ramps active: ramp1=%v ramp2=%v", ramp1, ramp2)
		}

		// Cancel g1 first -> floor must retain g2's 15 target (6+15=21).
		ramp1.cancel()
		select {
		case <-ramp1.done:
		case <-time.After(3 * time.Second):
			t.Fatal("ramp1 cancel timed out")
		}
		qMid, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qMid == nil || qMid.ReservedVUsers != 21 {
			t.Fatalf("High 1: expected ReservedVUsers=21 while g2 still ramps (6+15), got %+v", qMid)
		}

		// Cancel g2 -> unreached quota shrinks all the way back to 12 (6+6).
		ramp2.cancel()
		select {
		case <-ramp2.done:
		case <-time.After(3 * time.Second):
			t.Fatal("ramp2 cancel timed out")
		}
		qEnd, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qEnd == nil || qEnd.ReservedVUsers != 12 {
			t.Fatalf("High 1: expected ReservedVUsers=12 after both gradual ramps cancelled, got %+v", qEnd)
		}
	})

	// Finding 2: Replacing an active ramp with a failing immediate ScaleVUsers shrinks back to active floor
	// for both higher (50 > 40) and lower (35 < 40) immediate targets.
	t.Run("High2_ImmediateScaleFailureAfterCancelingRampShrinks", func(t *testing.T) {
		runID := "wp32-r5-imm-fail"
		store, _, worker, _ := setupWorkerManagedRun(t, runID, []TestGroup{{Name: "g1", VUsers: 10, currentVUsers: 10}})
		backend := &wp32RuntimeControlBackend{}
		worker.srv.runner.setExecutionBackend(backend)

		for _, tc := range []struct {
			name   string
			target int
		}{
			{name: "higher_target_50", target: 50},
			{name: "lower_target_35", target: 35},
		} {
			t.Run(tc.name, func(t *testing.T) {
				backend.mu.Lock()
				backend.failNextScale = nil
				backend.mu.Unlock()
				ramp, err := worker.srv.runner.startVUserScaleRamp(context.Background(), runID, "g1", 40, 10*time.Second)
				if err != nil || ramp == nil {
					t.Fatalf("startVUserScaleRamp(40): ramp=%v err=%v", ramp, err)
				}
				qRamp, _ := store.GetTestQuotaReservation(context.Background(), runID)
				if qRamp == nil || qRamp.ReservedVUsers != 40 {
					t.Fatalf("expected ReservedVUsers=40 while ramp active, got %+v", qRamp)
				}

				backend.mu.Lock()
				backend.failNextScale = errors.New("simulated generator scale failure")
				backend.mu.Unlock()
				if sErr := worker.srv.runner.ScaleVUsers(runID, "g1", tc.target); sErr == nil {
					t.Fatalf("expected ScaleVUsers(%d) to fail", tc.target)
				}
				select {
				case <-ramp.done:
				case <-time.After(3 * time.Second):
					t.Fatal("replaced ramp did not exit")
				}
				qAfterFail, _ := store.GetTestQuotaReservation(context.Background(), runID)
				if qAfterFail == nil || qAfterFail.ReservedVUsers != 10 {
					t.Fatalf("High 2(%s): expected ReservedVUsers=10 after rollback, got %+v", tc.name, qAfterFail)
				}
			})
		}
	})

	// Finding 3: Concurrent finishVUserScaleRamp and startVUserScaleRamp preserve shrink ownership.
	t.Run("High3_ConcurrentFinishAndStartRampPreservesShrinkOwnership", func(t *testing.T) {
		runID := "wp32-r5-conc-ramp"
		store, _, worker, managed := setupWorkerManagedRun(t, runID, []TestGroup{{Name: "g1", VUsers: 10, currentVUsers: 10}})
		worker.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})

		ramp1, err := worker.srv.runner.startVUserScaleRamp(context.Background(), runID, "g1", 40, 10*time.Second)
		if err != nil || ramp1 == nil {
			t.Fatalf("startVUserScaleRamp(40): (%v, %v)", ramp1, err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			ramp1.cancel()
		}()
		var ramp2 *vuserScaleRamp
		var r2Err error
		go func() {
			defer wg.Done()
			ramp2, r2Err = worker.srv.runner.startVUserScaleRamp(context.Background(), runID, "g1", 35, 10*time.Second)
		}()
		wg.Wait()
		if r2Err != nil {
			t.Fatalf("concurrent startVUserScaleRamp(35): %v", r2Err)
		}
		select {
		case <-ramp1.done:
		case <-time.After(3 * time.Second):
			t.Fatal("ramp1 did not finish")
		}
		if ramp2 != nil {
			ramp2.cancel()
			select {
			case <-ramp2.done:
			case <-time.After(3 * time.Second):
				t.Fatal("ramp2 did not finish")
			}
		}
		worker.srv.runner.mu.RLock()
		activeV := groupCurrentVUsers(managed.Groups[0])
		worker.srv.runner.mu.RUnlock()
		qFinal, _ := store.GetTestQuotaReservation(context.Background(), runID)
		if qFinal == nil || qFinal.ReservedVUsers != activeV {
			t.Fatalf("High 3: expected ReservedVUsers=%d after both ramps finished, got %+v", activeV, qFinal)
		}
	})

	// Finding 4: ApplyRuntimeAdjustment takes exclusive runtimeAdjustmentGate lock against AdjustDuration / ScaleVUsers
	// without breaking concurrent per-group ScaleVUsers.
	t.Run("High4_ApplyRuntimeAdjustmentSerializesCleanly", func(t *testing.T) {
		runID := "wp32-r5-adj-ser"
		_, _, worker, _ := setupWorkerManagedRun(t, runID, []TestGroup{
			{Name: "g1", VUsers: 5, currentVUsers: 5},
			{Name: "g2", VUsers: 5, currentVUsers: 5},
		})
		worker.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})

		var wg sync.WaitGroup
		stopAt := time.Now().Add(200 * time.Millisecond)
		wg.Add(3)
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				_ = worker.srv.runner.ScaleVUsers(runID, "g1", 5+(i%3))
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				_ = worker.srv.runner.AdjustDuration(runID, time.Duration(8+(i%3))*time.Minute)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(stopAt); i++ {
				preview, err := worker.srv.runner.PreviewRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
					Groups: []RuntimeAdjustmentGroupRequest{{Name: "g2", TargetDuration: "9m", TargetVUsers: ptrInt(5 + (i % 3))}},
				})
				if err == nil && preview != nil && preview.Decision == "allowed" {
					_, _ = worker.srv.runner.ApplyRuntimeAdjustment(runID, RuntimeAdjustmentRequest{
						ExpectedRevision: preview.Revision,
						Groups:           []RuntimeAdjustmentGroupRequest{{Name: "g2", TargetDuration: "9m", TargetVUsers: ptrInt(5 + (i % 3))}},
					})
				}
			}
		}()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("High 4: concurrent ApplyRuntimeAdjustment/AdjustDuration/ScaleVUsers deadlocked")
		}
	})

	// Finding 6 & Low 8: CloudConnection & FleetPool Primary lease fencing + non-pool ClusterConnection 409 message.
	t.Run("Medium6_PrimaryFencingOnCloudAndFleetPool", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		// Worker slot 1 must reject cloud connection write/test handlers directly with 409 owner-mismatch.
		cloudReq := map[string]any{
			"id":             "r5-cloud",
			"name":           "R5 Cloud",
			"provider":       storage.CloudProviderAWS,
			"auth_mode":      storage.CloudAuthAWSAmbient,
			"aws_partition":  storage.AWSPartitionCommercial,
			"aws_account_id": "123456789012",
			"aws_region":     "us-east-1",
		}
		wRec := httptest.NewRecorder()
		wBody, _ := json.Marshal(cloudReq)
		worker.srv.handleCreateCloudConnection(wRec, httptest.NewRequest(http.MethodPost, "/api/v1/system/cloud-connections", bytes.NewReader(wBody)))
		if wRec.Code != http.StatusConflict {
			t.Fatalf("worker handleCreateCloudConnection = %d %s, want 409", wRec.Code, wRec.Body.String())
		}

		// Primary creates cloud connection and a fleet pool.
		pStatus, _, pBody := wp34DoJSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/system/cloud-connections", cloudReq)
		if pStatus != http.StatusCreated {
			t.Fatalf("primary create cloud connection = %d %s", pStatus, string(pBody))
		}
		pool := &storage.FleetPool{
			ID: "r5-fenced-pool", Name: "R5 Fenced Pool", CloudProvider: "static",
			ExecutionSlot: 0, Status: "active", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		}
		pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
		if held, sErr := store.SaveFleetPoolIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, pool); sErr != nil || !held {
			t.Fatalf("SaveFleetPoolIfLeaseHeld: held=%v err=%v", held, sErr)
		}
		savedPool, _ := store.GetFleetPool(pool.ID)

		// Advance Primary lease generation behind primary.srv.runner's cached lease view.
		if err := store.ReleaseSchedulerLease(storage.ExecutionLeaseName, pTerm.ownerID); err != nil {
			t.Fatalf("ReleaseSchedulerLease(primary): %v", err)
		}
		if acq, _, rErr := store.TryAcquireSchedulerLeaseTerm(storage.ExecutionLeaseName, "new-primary-owner", time.Now().UTC(), 2*time.Minute); rErr != nil || !acq {
			t.Fatalf("advance Primary lease owner: acq=%v err=%v", acq, rErr)
		}
		updPoolBody, _ := json.Marshal(map[string]any{
			"name": "R5 Fenced Pool Renamed", "cloud_provider": "static", "updated_at": savedPool.UpdatedAt,
		})
		reqUpdPool := httptest.NewRequest(http.MethodPut, "/api/v1/fleet/pools/"+pool.ID, bytes.NewReader(updPoolBody))
		reqUpdPool.SetPathValue("id", pool.ID)
		recUpdPool := httptest.NewRecorder()
		primary.srv.handleUpdateFleetPool(recUpdPool, reqUpdPool)
		if recUpdPool.Code != http.StatusServiceUnavailable {
			t.Fatalf("stale handleUpdateFleetPool = %d %s, want 503", recUpdPool.Code, recUpdPool.Body.String())
		}
		reqDelPool := httptest.NewRequest(http.MethodDelete, "/api/v1/fleet/pools/"+pool.ID, nil)
		reqDelPool.SetPathValue("id", pool.ID)
		recDelPool := httptest.NewRecorder()
		primary.srv.handleDeleteFleetPool(recDelPool, reqDelPool)
		if recDelPool.Code != http.StatusServiceUnavailable {
			t.Fatalf("stale handleDeleteFleetPool = %d %s, want 503", recDelPool.Code, recDelPool.Body.String())
		}
		reqDelCloud := httptest.NewRequest(http.MethodDelete, "/api/v1/system/cloud-connections/r5-cloud", nil)
		reqDelCloud.SetPathValue("id", "r5-cloud")
		recDelCloud := httptest.NewRecorder()
		primary.srv.handleDeleteCloudConnection(recDelCloud, reqDelCloud)
		if recDelCloud.Code != http.StatusServiceUnavailable {
			t.Fatalf("stale handleDeleteCloudConnection = %d %s, want 503", recDelCloud.Code, recDelCloud.Body.String())
		}
	})

	t.Run("Low8_ClusterConnectionNonPoolConflict", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		cluster := &storage.ClusterConnection{
			ID: "r5-domain-ref-cluster", Name: "R5 Domain Cluster", Kind: storage.ClusterKindInCluster,
			Namespace: "apexload", TLSMode: storage.ClusterTLSSystemRoots, AuthMode: storage.ClusterAuthInCluster, Status: "active",
		}
		if err := store.CreateClusterConnection(cluster); err != nil {
			t.Fatalf("CreateClusterConnection: %v", err)
		}
		if err := store.SaveDomain(&storage.Domain{ID: "domain-r5", Name: "Domain R5"}); err != nil {
			t.Fatalf("SaveDomain: %v", err)
		}
		if ok, err := store.UpsertDomainDeploymentTargetIfUnchanged(&storage.DomainDeploymentTarget{
			DomainID: "domain-r5", Provider: "kubernetes", DefaultClusterID: cluster.ID,
		}, time.Time{}); err != nil || !ok {
			t.Fatalf("UpsertDomainDeploymentTargetIfUnchanged: ok=%v err=%v", ok, err)
		}
		delClusterReq := httptest.NewRequest(http.MethodDelete, "/api/v1/system/clusters/"+cluster.ID, nil)
		delClusterReq.SetPathValue("id", cluster.ID)
		delClusterRec := httptest.NewRecorder()
		primary.srv.handleDeleteClusterConnection(delClusterRec, delClusterReq)
		if delClusterRec.Code != http.StatusConflict || strings.Contains(delClusterRec.Body.String(), "0 fleet pool(s)") {
			t.Fatalf("Low 8: handleDeleteClusterConnection = %d %s", delClusterRec.Code, delClusterRec.Body.String())
		}
	})

	// Medium 7 & Low 9: scaleOutMaxSlots == 1 returns 404 for slot-1 workload restart,
	// and restartGeneratorPod checks live slot inventory + active slot runs.
	t.Run("Medium7AndLow9_MaxSlotsOneAndGeneratorPodRestartGate", func(t *testing.T) {
		entries := []GeneratorInventoryEntry{
			{Target: "10.0.0.1:9090", GeneratorID: "apexload-generator-0", Status: "connected", ActiveVUsers: 0, ExecutionSlot: 0},
		}
		server, _, restarter, _ := newRestartServer(t, entries)
		server.scaleOutEnabled = true
		server.scaleOutMaxSlots = 1
		server.runner.scaleOutEnabled = true
		server.runner.scaleOutMaxSlots = 1
		if got := server.effectiveMaxSlots(); got != 1 {
			t.Fatalf("Medium 7: effectiveMaxSlots() = %d, want 1", got)
		}
		badResp, _ := postRestart(t, server, SystemRestartRequest{
			TargetType: restartTargetGenerator, Scope: restartScopeWorkload,
			Target: "apexload-generator-slot-1", Reason: "check maxSlots=1", Confirmation: "apexload-generator-slot-1",
		})
		if badResp.Code != http.StatusNotFound {
			t.Fatalf("Medium 7: expected 404 for slot-1 with maxSlots=1, got %d: %s", badResp.Code, badResp.Body.String())
		}

		// Low 9: non-force generator pod restart must be blocked when slot has an active run even if generator VUsers == 0.
		server.runner.mu.Lock()
		server.runner.tests["r5-pod-active-run"] = &ManagedTest{
			ID: "r5-pod-active-run", Status: "RUNNING", executionSlot: 0, intendedSlot: 0, placementState: "in_window",
		}
		server.runner.mu.Unlock()
		blockedResp, blockedResult := postRestart(t, server, SystemRestartRequest{
			TargetType: restartTargetGenerator, Scope: restartScopePod,
			Target: "10.0.0.1:9090", Reason: "restart idle pod during active run", Confirmation: "10.0.0.1:9090",
		})
		if blockedResp.Code != http.StatusConflict || blockedResult.ActiveRunCount != 1 || len(restarter.deleteCalls()) != 0 {
			t.Fatalf("Low 9: expected 409 blocked with active_run_count=1 and 0 deletes, got (%d, %+v, deletes=%d) body=%s",
				blockedResp.Code, blockedResult, len(restarter.deleteCalls()), blockedResp.Body.String())
		}
	})
}

type failOnSecondScaleBackend struct {
	mu    sync.Mutex
	calls int
}

func (b *failOnSecondScaleBackend) Run(*TestRunner, *ManagedTest) {}
func (b *failOnSecondScaleBackend) StartTest(*TestRunner, *ManagedTest, StartTestOptions) error {
	return nil
}
func (b *failOnSecondScaleBackend) StopTest(*TestRunner, *ManagedTest) error   { return nil }
func (b *failOnSecondScaleBackend) PauseTest(*TestRunner, *ManagedTest) error  { return nil }
func (b *failOnSecondScaleBackend) ResumeTest(*TestRunner, *ManagedTest) error { return nil }
func (b *failOnSecondScaleBackend) AdjustDuration(*TestRunner, *ManagedTest, time.Duration) error {
	return errors.New("simulated backend duration failure")
}
func (b *failOnSecondScaleBackend) ScaleVUsers(_ *TestRunner, _ *ManagedTest, _ string, _ int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.calls == 2 {
		return errors.New("simulated second group scale failure")
	}
	return nil
}
func (b *failOnSecondScaleBackend) ResetTest(*TestRunner, *ManagedTest) error { return nil }

func TestScaleOutPhase3Round6Regressions(t *testing.T) {
	t.Run("High2_RuntimeAdjustmentRampCancelSwapAndPartialRollback", func(t *testing.T) {
		// 1. Equal-target ApplyRuntimeAdjustment cancels an active gradual ramp.
		runCancel := "wp32-r6-eq-cancel"
		store, _, worker, _ := setupWP32WorkerManagedRun(t, runCancel, 200, []TestGroup{{Name: "g1", VUsers: 10, currentVUsers: 10}})
		worker.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		ramp, err := worker.srv.runner.startVUserScaleRamp(context.Background(), runCancel, "g1", 50, 10*time.Second)
		if err != nil || ramp == nil {
			t.Fatalf("startVUserScaleRamp: (%v, %v)", ramp, err)
		}
		preview, err := worker.srv.runner.PreviewRuntimeAdjustment(runCancel, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetVUsers: ptrInt(10)}},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment: %v", err)
		}
		if _, err := worker.srv.runner.ApplyRuntimeAdjustment(runCancel, RuntimeAdjustmentRequest{
			ExpectedRevision: preview.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetVUsers: ptrInt(10)}},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment equal-target ramp cancel: %v", err)
		}
		select {
		case <-ramp.done:
		case <-time.After(3 * time.Second):
			t.Fatal("active ramp was not cancelled by equal-target ApplyRuntimeAdjustment")
		}
		qRes, _ := store.GetTestQuotaReservation(context.Background(), runCancel)
		if qRes == nil || qRes.ReservedVUsers != 10 {
			t.Fatalf("expected ReservedVUsers=10 after equal-target ramp cancel, got %+v", qRes)
		}

		// 2. Reduction-before-increase swap succeeds at MaxVUsers ceiling even when increase is listed first.
		runSwap := "wp32-r6-swap"
		_, _, worker2, _ := setupWP32WorkerManagedRun(t, runSwap, 110, []TestGroup{
			{Name: "g1", VUsers: 100, currentVUsers: 100},
			{Name: "g2", VUsers: 10, currentVUsers: 10},
		})
		worker2.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		swapPrev, err := worker2.srv.runner.PreviewRuntimeAdjustment(runSwap, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g2", TargetVUsers: ptrInt(90)},
				{Name: "g1", TargetVUsers: ptrInt(20)},
			},
		})
		if err != nil || swapPrev.Decision != "allowed" {
			t.Fatalf("swap Preview = (%+v, %v), want allowed", swapPrev, err)
		}
		if _, err := worker2.srv.runner.ApplyRuntimeAdjustment(runSwap, RuntimeAdjustmentRequest{
			ExpectedRevision: swapPrev.Revision,
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g2", TargetVUsers: ptrInt(90)},
				{Name: "g1", TargetVUsers: ptrInt(20)},
			},
		}); err != nil {
			t.Fatalf("ApplyRuntimeAdjustment down+up swap failed: %v", err)
		}

		// 3. Partial rollback after cancelling active ramp releases headroom down to post-rollback floor (no leak).
		runFail := "wp32-r6-ramp-fail"
		store3, _, worker3, managed3 := setupWP32WorkerManagedRun(t, runFail, 200, []TestGroup{
			{Name: "g1", VUsers: 20, currentVUsers: 20},
			{Name: "g2", VUsers: 30, currentVUsers: 30},
		})
		worker3.srv.runner.setExecutionBackend(&failOnSecondScaleBackend{})
		ramp3, err := worker3.srv.runner.startVUserScaleRamp(context.Background(), runFail, "g1", 80, 10*time.Second)
		if err != nil {
			t.Fatalf("startVUserScaleRamp(80): %v", err)
		}
		qBefore, _ := store3.GetTestQuotaReservation(context.Background(), runFail)
		if qBefore == nil || qBefore.ReservedVUsers != 110 {
			t.Fatalf("expected ReservedVUsers=110 with 20->80 + 30, got %+v (inmem=%d)", qBefore, managed3.reservedVUsers)
		}
		failPrev, err := worker3.srv.runner.PreviewRuntimeAdjustment(runFail, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(40)},
				{Name: "g2", TargetVUsers: ptrInt(50)},
			},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment: %v", err)
		}
		if _, aErr := worker3.srv.runner.ApplyRuntimeAdjustment(runFail, RuntimeAdjustmentRequest{
			ExpectedRevision: failPrev.Revision,
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g1", TargetVUsers: ptrInt(40)},
				{Name: "g2", TargetVUsers: ptrInt(50)},
			},
		}); aErr == nil {
			t.Fatal("expected partial-failure ApplyRuntimeAdjustment to fail on second group")
		}
		select {
		case <-ramp3.done:
		case <-time.After(3 * time.Second):
			t.Fatal("ramp3 did not exit")
		}
		qAfter, _ := store3.GetTestQuotaReservation(context.Background(), runFail)
		if qAfter == nil || qAfter.ReservedVUsers != 50 {
			t.Fatalf("High 2.3: expected ReservedVUsers=50 after rollback (no leak), got %+v", qAfter)
		}
	})

	t.Run("High3_DomainDeploymentTargetFencingAndMedium5And6And7And8", func(t *testing.T) {
		runDur := "wp32-r6-dur-sync"
		store, primary, worker, managedDur := setupWP32WorkerManagedRun(t, runDur, 200, []TestGroup{{Name: "g1", VUsers: 5, currentVUsers: 5}})
		worker.srv.runner.setExecutionBackend(&failOnSecondScaleBackend{})
		if managedDur.CapacityWindowEndAt == nil {
			t.Fatal("expected initial CapacityWindowEndAt on worker managed run")
		}
		oldWin := *managedDur.CapacityWindowEndAt
		if dErr := worker.srv.runner.AdjustDuration(runDur, 20*time.Minute); dErr == nil {
			t.Fatal("expected AdjustDuration to fail")
		}
		savedDurTest, _ := store.GetTest(runDur)
		savedQuota, _ := store.GetTestQuotaReservation(context.Background(), runDur)
		if savedDurTest == nil || savedDurTest.CapacityWindowEndAt == nil || !savedDurTest.CapacityWindowEndAt.Equal(oldWin) {
			t.Fatalf("Medium 5: tests.capacity_window_end_at = %v, want %v", savedDurTest.CapacityWindowEndAt, oldWin)
		}
		if savedQuota == nil || savedQuota.WindowEndAt == nil || !savedQuota.WindowEndAt.Equal(oldWin) {
			t.Fatalf("Medium 5: quota window_end_at = %v, want %v", savedQuota.WindowEndAt, oldWin)
		}

		// High 3: DomainDeploymentTarget rejects standby worker (409) and deposed primary (503).
		_ = store.SaveDomain(&storage.Domain{ID: "r6-domain", Name: "R6 Domain"})
		updBody := []byte(`{"provider":"static"}`)
		wUpdReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/deployment-targets/r6-domain", bytes.NewReader(updBody))
		wUpdReq.SetPathValue("id", "r6-domain")
		wUpdRec := httptest.NewRecorder()
		worker.srv.handleUpdateDomainDeploymentTarget(wUpdRec, wUpdReq)
		if wUpdRec.Code != http.StatusConflict {
			t.Fatalf("worker handleUpdateDomainDeploymentTarget = %d %s, want 409", wUpdRec.Code, wUpdRec.Body.String())
		}

		// Medium 7: handlePatchGeneratorMetadata rejects slot-0 pool from slot-1 controller.
		poolS0 := &storage.FleetPool{ID: "r6-pool-s0", Name: "R6 Pool S0", CloudProvider: "static", ExecutionSlot: 0, Status: "active"}
		pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
		if held, cErr := store.CreateFleetPoolWithMembersIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, poolS0, nil); cErr != nil || !held {
			t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: held=%v err=%v", held, cErr)
		}
		patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/fleet/generators/gen-r6", bytes.NewReader([]byte(`{"target":"10.46.0.20:9090","fleet_pool_id":"r6-pool-s0"}`)))
		patchReq.SetPathValue("id", "gen-r6")
		patchRec := httptest.NewRecorder()
		worker.srv.handlePatchGeneratorMetadata(patchRec, patchReq)
		if patchRec.Code != http.StatusConflict {
			t.Fatalf("Medium 7: cross-slot handlePatchGeneratorMetadata = %d %s, want 409", patchRec.Code, patchRec.Body.String())
		}

		// Medium 6: Deposed primary on probe health handlers returns 503.
		if err := store.CreateClusterConnection(&storage.ClusterConnection{
			ID: "r6-cluster", Name: "R6 Cluster", Kind: storage.ClusterKindInCluster,
			Namespace: "apexload", TLSMode: storage.ClusterTLSSystemRoots, AuthMode: storage.ClusterAuthInCluster, Status: "active",
		}); err != nil {
			t.Fatalf("CreateClusterConnection: %v", err)
		}
		_ = store.ReleaseSchedulerLease(storage.ExecutionLeaseName, pTerm.ownerID)
		_, _, _ = store.TryAcquireSchedulerLeaseTerm(storage.ExecutionLeaseName, "r6-other-primary", time.Now().UTC(), 2*time.Minute)

		testClusterReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/clusters/r6-cluster/test", nil)
		testClusterReq.SetPathValue("id", "r6-cluster")
		testClusterRec := httptest.NewRecorder()
		primary.srv.handleTestClusterConnection(testClusterRec, testClusterReq)
		if testClusterRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Medium 6: deposed handleTestClusterConnection = %d %s, want 503", testClusterRec.Code, testClusterRec.Body.String())
		}
		pDelDomainReq := httptest.NewRequest(http.MethodDelete, "/api/v1/system/deployment-targets/r6-domain", nil)
		pDelDomainReq.SetPathValue("id", "r6-domain")
		pDelDomainRec := httptest.NewRecorder()
		primary.srv.handleDeleteDomainDeploymentTarget(pDelDomainRec, pDelDomainReq)
		if pDelDomainRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("High 3: deposed handleDeleteDomainDeploymentTarget = %d %s, want 503", pDelDomainRec.Code, pDelDomainRec.Body.String())
		}

		// Medium 8a: restartGeneratorWorkload blocks non-force slot-1 restart when live slot-1 inventory is unavailable.
		srvRestart, _, restarter, _ := newRestartServer(t, []GeneratorInventoryEntry{
			{Target: "10.0.0.1:9090", GeneratorID: "apexload-generator-0", Status: "connected", ActiveVUsers: 0, ExecutionSlot: 0},
		})
		srvRestart.scaleOutEnabled = true
		srvRestart.scaleOutMaxSlots = 2
		srvRestart.runner.scaleOutEnabled = true
		srvRestart.runner.scaleOutMaxSlots = 2
		srvRestart.runner.peerCommandCaller = func(context.Context, int, string, any, any, int64) (int, error) {
			return http.StatusServiceUnavailable, errors.New("slot 1 peer unavailable")
		}
		wlResp, _ := postRestart(t, srvRestart, SystemRestartRequest{
			TargetType: restartTargetGenerator, Scope: restartScopeWorkload,
			Target: "apexload-generator-slot-1", Reason: "test unconfirmed slot 1", Confirmation: "apexload-generator-slot-1",
		})
		if wlResp.Code != http.StatusConflict || len(restarter.rolloutCalls()) != 0 {
			t.Fatalf("Medium 8: expected 409 blocked with 0 rollouts when slot-1 live inventory missing, got (%d, rollouts=%d) body=%s",
				wlResp.Code, len(restarter.rolloutCalls()), wlResp.Body.String())
		}
	})
}

func TestScaleOutPhase3Round7Regressions(t *testing.T) {
	t.Run("High2_High3_Medium7_AdjustmentOrderWindowAndDownscaleQuota", func(t *testing.T) {
		// High 2: increasing within an active upward ramp (10 < 50 <= 100) still runs pass 1 before expanding g2 (10 -> 60).
		runOrder := "wp32-r7-ramp-order"
		storeOrder, _, workerOrder, _ := setupWP32WorkerManagedRun(t, runOrder, 110, []TestGroup{
			{Name: "g1", VUsers: 10, currentVUsers: 10},
			{Name: "g2", VUsers: 10, currentVUsers: 10},
		})
		workerOrder.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		rampOrder, err := workerOrder.srv.runner.startVUserScaleRamp(context.Background(), runOrder, "g1", 100, 10*time.Second)
		if err != nil {
			t.Fatalf("startVUserScaleRamp(100): %v", err)
		}
		orderPrev, err := workerOrder.srv.runner.PreviewRuntimeAdjustment(runOrder, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g2", TargetVUsers: ptrInt(60)},
				{Name: "g1", TargetVUsers: ptrInt(50)},
			},
		})
		if err != nil || orderPrev.Decision != "allowed" {
			t.Fatalf("PreviewRuntimeAdjustment = (%+v, %v), want allowed", orderPrev, err)
		}
		if _, err := workerOrder.srv.runner.ApplyRuntimeAdjustment(runOrder, RuntimeAdjustmentRequest{
			ExpectedRevision: orderPrev.Revision,
			Groups: []RuntimeAdjustmentGroupRequest{
				{Name: "g2", TargetVUsers: ptrInt(60)},
				{Name: "g1", TargetVUsers: ptrInt(50)},
			},
		}); err != nil {
			t.Fatalf("High 2: ApplyRuntimeAdjustment = %v, want nil", err)
		}
		select {
		case <-rampOrder.done:
		case <-time.After(3 * time.Second):
			t.Fatal("rampOrder was not cancelled")
		}
		if qRes, _ := storeOrder.GetTestQuotaReservation(context.Background(), runOrder); qRes == nil || qRes.ReservedVUsers != 110 {
			t.Fatalf("expected ReservedVUsers=110 (50+60), got %+v", qRes)
		}

		// High 3a & 3b: ApplyRuntimeAdjustment restores DB CapacityWindowEndAt when AdjustDuration fails,
		// and updateWindowEnd=false preserves trimmed in-memory CapacityWindowEndAt.
		runDur := "wp32-r7-dur-fail"
		storeDur, _, workerDur, managedDur := setupWP32WorkerManagedRun(t, runDur, 200, []TestGroup{{Name: "g1", VUsers: 10, currentVUsers: 10}})
		workerDur.srv.runner.setExecutionBackend(&failOnSecondScaleBackend{})
		if managedDur.CapacityWindowEndAt == nil {
			t.Fatal("expected initial CapacityWindowEndAt")
		}
		oldWin := *managedDur.CapacityWindowEndAt
		durPrev, err := workerDur.srv.runner.PreviewRuntimeAdjustment(runDur, RuntimeAdjustmentRequest{
			Groups: []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetDuration: "20m"}},
		})
		if err != nil {
			t.Fatalf("PreviewRuntimeAdjustment(20m): %v", err)
		}
		if _, err := workerDur.srv.runner.ApplyRuntimeAdjustment(runDur, RuntimeAdjustmentRequest{
			ExpectedRevision: durPrev.Revision,
			Groups:           []RuntimeAdjustmentGroupRequest{{Name: "g1", TargetDuration: "20m"}},
		}); err == nil {
			t.Fatal("expected ApplyRuntimeAdjustment(20m) to fail on AdjustDuration")
		}
		savedDurTest, _ := storeDur.GetTest(runDur)
		savedDurQuota, _ := storeDur.GetTestQuotaReservation(context.Background(), runDur)
		if savedDurTest == nil || savedDurTest.CapacityWindowEndAt == nil || !savedDurTest.CapacityWindowEndAt.Equal(oldWin) {
			t.Fatalf("High 3a: tests.capacity_window_end_at = %v, want %v", savedDurTest.CapacityWindowEndAt, oldWin)
		}
		if savedDurQuota == nil || savedDurQuota.WindowEndAt == nil || !savedDurQuota.WindowEndAt.Equal(oldWin) {
			t.Fatalf("High 3a: quota window_end_at = %v, want %v", savedDurQuota.WindowEndAt, oldWin)
		}
		// High 3b: releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(updateWindowEnd=false) leaves in-memory window untouched.
		trimmedWin := oldWin.Add(-30 * time.Second).UTC()
		workerDur.srv.runner.mu.Lock()
		managedDur.CapacityWindowEndAt = &trimmedWin
		workerDur.srv.runner.mu.Unlock()
		workerDur.srv.runner.terminalRetryMu.Lock()
		curRaiseSeq := workerDur.srv.runner.quotaRaiseSeq[runDur]
		workerDur.srv.runner.terminalRetryMu.Unlock()
		if err := workerDur.srv.runner.releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(context.Background(), runtimeQuotaAdjustment{
			applied: true, testID: runDur, previousReserved: 5, usedPrimaryRPC: true, raiseSeq: curRaiseSeq,
		}, 10, false); err != nil {
			t.Fatalf("releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock: %v", err)
		}
		workerDur.srv.runner.mu.RLock()
		gotInMemWin := cloneTimePtr(managedDur.CapacityWindowEndAt)
		workerDur.srv.runner.mu.RUnlock()
		if gotInMemWin == nil || !gotInMemWin.Equal(trimmedWin) {
			t.Fatalf("High 3b: in-memory CapacityWindowEndAt = %v, want trimmed %v", gotInMemWin, trimmedWin)
		}

		// Medium 7: direct instant and gradual downscale release reserved quota down to active floor.
		runDown := "wp32-r7-downscale"
		storeDown, _, workerDown, managedDown := setupWP32WorkerManagedRun(t, runDown, 200, []TestGroup{{Name: "g1", VUsers: 80, currentVUsers: 80}})
		workerDown.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		if err := workerDown.srv.runner.ScaleVUsers(runDown, "g1", 50); err != nil {
			t.Fatalf("instant downscale 80->50: %v", err)
		}
		if qRes, _ := storeDown.GetTestQuotaReservation(context.Background(), runDown); qRes == nil || qRes.ReservedVUsers != 50 {
			t.Fatalf("Medium 7 instant: expected ReservedVUsers=50, got %+v (inmem=%d)", qRes, managedDown.reservedVUsers)
		}
		gradRamp, err := workerDown.srv.runner.startVUserScaleRamp(context.Background(), runDown, "g1", 20, 40*time.Millisecond)
		if err != nil {
			t.Fatalf("startVUserScaleRamp(50->20): %v", err)
		}
		select {
		case rampErr := <-gradRamp.done:
			if rampErr != nil {
				t.Fatalf("gradual downscale ramp failed: %v", rampErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("gradual downscale ramp timed out")
		}
		if qRes, _ := storeDown.GetTestQuotaReservation(context.Background(), runDown); qRes == nil || qRes.ReservedVUsers != 20 {
			t.Fatalf("Medium 7 gradual: expected ReservedVUsers=20, got %+v (inmem=%d)", qRes, managedDown.reservedVUsers)
		}

		// Round 8 Medium 1: replacing an upward ramp after another group scaled down shrinks to active floor.
		runClamp := "wp32-r8-ramp-clamp"
		storeClamp, _, workerClamp, managedClamp := setupWP32WorkerManagedRun(t, runClamp, 200, []TestGroup{
			{Name: "g1", VUsers: 50, currentVUsers: 50},
			{Name: "g2", VUsers: 50, currentVUsers: 50},
		})
		workerClamp.srv.runner.setExecutionBackend(&wp32RuntimeControlBackend{})
		upRamp, err := workerClamp.srv.runner.startVUserScaleRamp(context.Background(), runClamp, "g1", 100, 10*time.Second)
		if err != nil {
			t.Fatalf("startVUserScaleRamp(g1->100): %v", err)
		}
		if err := workerClamp.srv.runner.ScaleVUsers(runClamp, "g2", 10); err != nil {
			t.Fatalf("ScaleVUsers(g2->10): %v", err)
		}
		// Replace g1 ramp with equal-target 50 (early currentVUsers == targetVUsers path in startVUserScaleRamp).
		if _, err := workerClamp.srv.runner.startVUserScaleRamp(context.Background(), runClamp, "g1", 50, 10*time.Second); err != nil {
			t.Fatalf("startVUserScaleRamp(g1->50 replace): %v", err)
		}
		select {
		case <-upRamp.done:
		case <-time.After(3 * time.Second):
			t.Fatal("upRamp was not cancelled")
		}
		if qRes, _ := storeClamp.GetTestQuotaReservation(context.Background(), runClamp); qRes == nil || qRes.ReservedVUsers != 60 {
			t.Fatalf("Round 8 Medium 1: expected ReservedVUsers=60 after replacing ramp at 50 + g2=10, got %+v (inmem=%d)", qRes, managedClamp.reservedVUsers)
		}
	})

	t.Run("Low9a_And_Low10b_RebindStaticTargetConflictAndDeadline503", func(t *testing.T) {
		store, primary, worker := setupWP32LaunchCluster(t)
		defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

		// Configure slot-0 APEXLOAD_GENERATORS matching a static execution target on slot 0 about to rebind 0 -> 1.
		primary.srv.rawGeneratorTargets = []string{"10.47.0.10:9090"}
		pTerm, _ := primary.srv.runner.captureExecutionLeaseTerm()
		etMove := &storage.ExecutionTarget{
			ID: "r7-et-static-rebind", Name: "R7 ET Rebind", Kind: storage.ExecutionTargetStatic, Region: "local",
			ConnectivityMode: storage.ConnectivityDirect, StandingOwner: storage.CapacityOwnerApex, BurstOwner: storage.CapacityOwnerDisabled, ArchiveMode: storage.ArchiveModeControllerPull,
			ExecutionSlot: 0, Status: "active", Static: &storage.StaticExecutionTargetSpec{Targets: []string{"10.47.0.10:9090"}},
		}
		if held, err := store.CreateExecutionTargetIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, etMove); err != nil || !held {
			t.Fatalf("CreateExecutionTargetIfLeaseHeld: (%v, %v)", held, err)
		}
		poolMove := &storage.FleetPool{
			ID: "r7-pool-rebind-static", Name: "R7 Static Pool", CloudProvider: "static",
			ExecutionTargetID: etMove.ID, ExecutionSlot: 0, Status: "active",
		}
		if held, err := store.CreateFleetPoolWithMembersIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, poolMove, nil); err != nil || !held {
			t.Fatalf("CreateFleetPoolWithMembersIfLeaseHeld: (%v, %v)", held, err)
		}
		rebindBody, _ := json.Marshal(map[string]any{"execution_slot": 1, "updated_at": poolMove.UpdatedAt})
		rebindReq := httptest.NewRequest(http.MethodPut, "/api/v1/fleet/pools/"+poolMove.ID, bytes.NewReader(rebindBody))
		rebindReq.SetPathValue("id", poolMove.ID)
		rebindRec := httptest.NewRecorder()
		primary.srv.handleUpdateFleetPool(rebindRec, rebindReq)
		if rebindRec.Code != http.StatusConflict || !strings.Contains(rebindRec.Body.String(), "10.47.0.10:9090") {
			t.Fatalf("Low 9a: expected 409 naming 10.47.0.10:9090 when rebinding static target into slot-1 vs slot-0 APEXLOAD_GENERATORS, got %d %s", rebindRec.Code, rebindRec.Body.String())
		}

		// Low 10b: ErrSchedulerLeaseLocalDeadline maps to HTTP 503 on both domain target PUT and DELETE.
		_ = store.SaveDomain(&storage.Domain{ID: "r7-domain", Name: "R7 Domain"})
		primary.srv.domainTargets = &r7DeadlineDomainTargetStore{DomainDeploymentTargetStore: store}
		domReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/deployment-targets/r7-domain", bytes.NewReader([]byte(`{"provider":"kubernetes"}`)))
		domReq.SetPathValue("id", "r7-domain")
		domRec := httptest.NewRecorder()
		primary.srv.handleUpdateDomainDeploymentTarget(domRec, domReq)
		if domRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Low 10b: expected 503 on PUT ErrSchedulerLeaseLocalDeadline, got %d %s", domRec.Code, domRec.Body.String())
		}
		delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/system/deployment-targets/r7-domain", nil)
		delReq.SetPathValue("id", "r7-domain")
		delRec := httptest.NewRecorder()
		primary.srv.handleDeleteDomainDeploymentTarget(delRec, delReq)
		if delRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Low 10b: expected 503 on DELETE ErrSchedulerLeaseLocalDeadline, got %d %s", delRec.Code, delRec.Body.String())
		}
		if rebindStatus, _ := classifyFleetPoolRebindError(storage.ErrSchedulerLeaseLocalDeadline); rebindStatus != http.StatusServiceUnavailable {
			t.Fatalf("Round 8 Low 3: classifyFleetPoolRebindError(ErrSchedulerLeaseLocalDeadline) = %d, want 503", rebindStatus)
		}
		memRec := httptest.NewRecorder()
		writeFleetMembershipError(memRec, storage.ErrSchedulerLeaseLocalDeadline, http.StatusBadRequest)
		if memRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Round 8 Low 3: writeFleetMembershipError(ErrSchedulerLeaseLocalDeadline) = %d, want 503", memRec.Code)
		}
	})
}

type r7DeadlineDomainTargetStore struct {
	storage.DomainDeploymentTargetStore
}

func (d *r7DeadlineDomainTargetStore) UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld(context.Context, string, uint64, *storage.DomainDeploymentTarget, time.Time) (bool, bool, error) {
	return false, false, storage.ErrSchedulerLeaseLocalDeadline
}

func (d *r7DeadlineDomainTargetStore) DeleteDomainDeploymentTargetIfLeaseHeld(context.Context, string, uint64, string) (bool, error) {
	return false, storage.ErrSchedulerLeaseLocalDeadline
}

type r4RestartLiveInstanceStore struct {
	*metricsStoreSpy
	instances []storage.ControllerInstanceRecord
}

func (s *r4RestartLiveInstanceStore) ListLiveControllerInstancesContext(context.Context) ([]storage.ControllerInstanceRecord, error) {
	return s.instances, nil
}
