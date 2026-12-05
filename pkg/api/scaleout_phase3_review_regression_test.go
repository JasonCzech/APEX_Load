package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	if !ok || wTest.Status == "STARTING" || wTest.passiveOperationToken != "" {
		t.Fatalf("Finding 6: expected rollback out of STARTING with empty passiveOperationToken, got status=%q token=%q", wTest.Status, wTest.passiveOperationToken)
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
