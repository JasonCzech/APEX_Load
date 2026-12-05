package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	if !ok || wTest.Status != "QUEUED" || wTest.placementState != "bound_idle" || wTest.reservedVUsers != 0 || wTest.passiveOperationToken != "" {
		t.Fatalf("Finding 4/6: expected clean exit to QUEUED/bound_idle/reservedVUsers=0 with empty passiveOperationToken, got status=%q placement=%q reserved=%d token=%q",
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
	fakeStalePeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerHitCount.Add(1)
		// Simulate stale peer completing archive finalization between target1 lookup and hop-1 arrival.
		store.qmu.Lock()
		store.placements[mismatchRunID] = wp32PlacementOverlay{ExecutionSlot: 0, PlacementState: "completed"}
		store.qmu.Unlock()
		w.Header().Set(ownerMismatchHeader, "1")
		writeError(w, http.StatusConflict, "stale remote peer")
	}))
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
