package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutWP31PeerMirrorWakeAndCadence(t *testing.T) {
	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker instance: %v", err)
	}

	worker.srv.startTestMirrorCadence()
	t.Cleanup(func() {
		cancelBackgroundSlots(&worker.srv.testMirrorCancel)
	})

	// Persist a new run in DB without mirror-waking worker yet.
	now := time.Now().UTC().Truncate(time.Microsecond)
	runID := "wp31-mirror-wake-run"
	if err := store.SaveTest(&storage.TestRecord{
		ID:          runID,
		RefKey:      "WP31-MW-1",
		ProjectID:   storage.DefaultProjectID,
		Name:        "Mirror Wake Run",
		Status:      "QUEUED",
		TotalVUsers: 2,
		StartTime:   now,
		Groups:      []any{},
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}

	// Simulate an already-fresh refresh window on worker so mirror-wake must expire it.
	worker.srv.runner.haTestRefresh.mu.Lock()
	worker.srv.runner.haTestRefresh.freshAt = time.Now()
	worker.srv.runner.haTestRefresh.mu.Unlock()

	var wakeResp struct {
		OK           bool   `json:"ok"`
		ControllerID string `json:"controller_id"`
	}
	status, err := primary.srv.postInternalPeerCommand(context.Background(), 1, "mirror-wake", map[string]any{}, &wakeResp, 0)
	if err != nil || status != http.StatusOK || !wakeResp.OK || wakeResp.ControllerID != "ctrl-worker-1" {
		t.Fatalf("postInternalPeerCommand(mirror-wake): status=%d resp=%+v err=%v", status, wakeResp, err)
	}

	// Verify cadence wakes up and pulls the run into worker's mirror cache.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got, ok := worker.srv.runner.GetTest(runID); ok && got != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("worker mirror did not observe %s after mirror-wake", runID)
}

func TestScaleOutWP31MirrorDeltaSyncDoesNotSkipBoundIdleOrGranted(t *testing.T) {
	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	workerRunner := worker.srv.runner

	now := time.Now().UTC().Truncate(time.Microsecond)
	// Seed cached stale snapshots on worker so applyStoredTestRecordsLocked
	// must overwrite them whenever stored placementState is bound_idle or granted.
	workerRunner.mu.Lock()
	workerRunner.tests["bound-idle-run"] = &ManagedTest{
		ID:             "bound-idle-run",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Old Bound Idle Name",
		Status:         "QUEUED",
		executionSlot:  1,
		placementState: "in_window",
		CreatedAt:      now,
	}
	workerRunner.tests["granted-run"] = &ManagedTest{
		ID:             "granted-run",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Old Granted Name",
		Status:         "QUEUED",
		executionSlot:  1,
		placementState: "in_window",
		CreatedAt:      now,
	}
	workerRunner.tests["active-window-run"] = &ManagedTest{
		ID:             "active-window-run",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Local Active Window Name",
		Status:         "QUEUED",
		executionSlot:  1,
		placementState: "in_window",
		CreatedAt:      now,
	}
	workerRunner.mu.Unlock()

	records := []*storage.TestRecord{
		{
			ID:                  "bound-idle-run",
			ProjectID:           storage.DefaultProjectID,
			Name:                "Updated Bound Idle Name",
			Status:              "QUEUED",
			ExecutionSlot:       1,
			ExecutionGeneration: 2,
			PlacementState:      "bound_idle",
			IntendedSlot:        1,
			StartTime:           now,
			Groups:              []any{},
		},
		{
			ID:                  "granted-run",
			ProjectID:           storage.DefaultProjectID,
			Name:                "Updated Granted Name",
			Status:              "QUEUED",
			ExecutionSlot:       1,
			ExecutionGeneration: 2,
			PlacementState:      "granted",
			GrantSlot:           1,
			GrantOwnerID:        "ctrl-worker-1/owner/1",
			GrantID:             "grant-1",
			ReservedVUsers:      5,
			StartTime:           now,
			Groups:              []any{},
		},
		{
			ID:                  "active-window-run",
			ProjectID:           storage.DefaultProjectID,
			Name:                "Remote Snapshot Name",
			Status:              "RUNNING",
			ExecutionSlot:       1,
			ExecutionGeneration: 2,
			PlacementState:      "in_window",
			StartTime:           now,
			Groups:              []any{},
		},
	}

	candidates := workerRunner.reloadHydrationCandidates(records, workerRunner.currentExecutionFenceToken(), true, 1)
	seenCandidates := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		seenCandidates[c.ID] = true
	}
	if !seenCandidates["bound-idle-run"] {
		t.Fatal("expected bound_idle record for own slot to be a reload hydration candidate")
	}
	if !seenCandidates["granted-run"] {
		t.Fatal("expected granted record for own slot to be a reload hydration candidate")
	}
	if seenCandidates["active-window-run"] {
		t.Fatal("expected own-slot active in_window record to be skipped by reloadHydrationCandidates")
	}

	workerRunner.testReloadMu.Lock()
	_, err := workerRunner.applyStoredTestRecordsLocked(records, storedTestApplyScope{readRefresh: true}, workerRunner.holdsExecutionLeadership(), workerRunner.currentExecutionFenceToken())
	workerRunner.testReloadMu.Unlock()
	if err != nil {
		t.Fatalf("applyStoredTestRecordsLocked: %v", err)
	}
	workerRunner.mu.RLock()
	bound := workerRunner.tests["bound-idle-run"]
	granted := workerRunner.tests["granted-run"]
	activeWin := workerRunner.tests["active-window-run"]
	workerRunner.mu.RUnlock()

	if bound == nil || bound.Name != "Updated Bound Idle Name" || bound.placementState != "bound_idle" || bound.intendedSlot != 1 {
		t.Fatalf("bound-idle-run not refreshed on worker: %+v", bound)
	}
	if granted == nil || granted.Name != "Updated Granted Name" || granted.placementState != "granted" || granted.grantSlot != 1 || granted.grantID != "grant-1" || granted.reservedVUsers != 5 {
		t.Fatalf("granted-run not refreshed on worker: %+v", granted)
	}
	if activeWin == nil || activeWin.Name != "Local Active Window Name" || activeWin.placementState != "in_window" {
		t.Fatalf("active-window-run should remain untouched on own-slot readRefresh: %+v", activeWin)
	}

	primaryRunner := primary.srv.runner
	primaryRunner.mu.Lock()
	primaryRunner.tests["primary-local-running"] = &ManagedTest{
		ID:            "primary-local-running",
		ProjectID:     storage.DefaultProjectID,
		Name:          "Live Running In Memory",
		Status:        "RUNNING",
		executionSlot: 0,
		CreatedAt:     now,
	}
	primaryRunner.tests["primary-worker-grant-refused"] = &ManagedTest{
		ID:             "primary-worker-grant-refused",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Before Worker Refusal",
		Status:         "QUEUED",
		executionSlot:  0,
		placementState: "granted",
		grantSlot:      1,
		grantID:        "grant-refused",
		CreatedAt:      now,
	}
	primaryRunner.mu.Unlock()

	primaryRecords := []*storage.TestRecord{
		{
			ID:             "primary-local-running",
			ProjectID:      storage.DefaultProjectID,
			Name:           "Lagging Stored Row",
			Status:         "PENDING",
			ExecutionSlot:  0,
			PlacementState: "unbound",
			StartTime:      now,
			Groups:         []any{},
		},
		{
			ID:             "primary-worker-grant-refused",
			ProjectID:      storage.DefaultProjectID,
			Name:           "After Worker Refusal",
			Status:         "QUEUED",
			ExecutionSlot:  0,
			PlacementState: "unbound",
			GrantSlot:      0,
			StartTime:      now,
			Groups:         []any{},
		},
	}

	primaryRunner.testReloadMu.Lock()
	_, err = primaryRunner.applyStoredTestRecordsLocked(primaryRecords, storedTestApplyScope{readRefresh: true}, primaryRunner.holdsExecutionLeadership(), primaryRunner.currentExecutionFenceToken())
	primaryRunner.testReloadMu.Unlock()
	if err != nil {
		t.Fatalf("primary applyStoredTestRecordsLocked: %v", err)
	}

	primaryRunner.mu.RLock()
	primaryRunning := primaryRunner.tests["primary-local-running"]
	primaryRefused := primaryRunner.tests["primary-worker-grant-refused"]
	primaryRunner.mu.RUnlock()

	if primaryRunning == nil || primaryRunning.Status != "RUNNING" || primaryRunning.Name != "Live Running In Memory" {
		t.Fatalf("primary-local-running should keep in-memory RUNNING state on readRefresh: %+v", primaryRunning)
	}
	if primaryRefused == nil || primaryRefused.Name != "After Worker Refusal" || primaryRefused.placementState != "unbound" || primaryRefused.grantSlot != 0 {
		t.Fatalf("primary-worker-grant-refused should refresh on readRefresh: %+v", primaryRefused)
	}
}

type wp31Slot1RecoveryStore struct {
	*multiSlotMemoryLeaseStore
}

func stampWP31Slot1ShakeoutRecord(rec *storage.TestRecord) {
	if rec == nil || rec.ID != "wp31-crashed-shakeout" {
		return
	}
	rec.ExecutionSlot = 1
	if rec.Status == "SHAKEOUT" {
		rec.PlacementState = "in_window"
		rec.ReservedVUsers = 8
	} else {
		rec.PlacementState = "completed"
		rec.ReservedVUsers = 0
	}
}

func (s *wp31Slot1RecoveryStore) GetTest(id string) (*storage.TestRecord, error) {
	rec, err := s.multiSlotMemoryLeaseStore.GetTest(id)
	if err == nil {
		stampWP31Slot1ShakeoutRecord(rec)
	}
	return rec, err
}

func (s *wp31Slot1RecoveryStore) ListTests(projectID string, folderID *string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.ListTests(projectID, folderID)
	for _, rec := range rows {
		stampWP31Slot1ShakeoutRecord(rec)
	}
	return rows, err
}

func (s *wp31Slot1RecoveryStore) ListTestsByStatus(statuses []string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.ListTestsByStatus(statuses)
	for _, rec := range rows {
		stampWP31Slot1ShakeoutRecord(rec)
	}
	return rows, err
}

func (s *wp31Slot1RecoveryStore) GetTestsByIDs(ids []string) ([]*storage.TestRecord, error) {
	rows, err := s.multiSlotMemoryLeaseStore.GetTestsByIDs(ids)
	for _, rec := range rows {
		stampWP31Slot1ShakeoutRecord(rec)
	}
	return rows, err
}

func (s *wp31Slot1RecoveryStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, endedAt *time.Time, errMsg, summary, leaseName, ownerID string) (storage.TestStatusTransitionResult, error) {
	if id == "wp31-crashed-shakeout" {
		if leaseName != "controller-execution-slot-1" || strings.TrimSpace(ownerID) == "" {
			return storage.TestStatusTransitionFenced, nil
		}
		return s.multiSlotMemoryLeaseStore.UpdateTestStatusIfActiveWithSummary(id, status, endedAt, errMsg, summary)
	}
	return s.multiSlotMemoryLeaseStore.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endedAt, errMsg, summary, leaseName, ownerID)
}

func TestScaleOutWP31WorkerSlotRecoveryExcludesPrimaryLoops(t *testing.T) {
	store, keyPath, _, _, primary, _ := setupWP24PrimaryAndStandby(t)
	// Ensure Primary's startup recovery has finished before seeding test fixtures.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		active, _, _ := primary.srv.executionRecovery.snapshot()
		if !active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	workerStore := &wp31Slot1RecoveryStore{multiSlotMemoryLeaseStore: store}
	worker := startWP24ControllerNode(t, workerStore, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		active, _, _ := worker.srv.executionRecovery.snapshot()
		if !active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	// Seed a QUEUED CI run (slot-0 recoverQueuedCIRuns must NOT touch it on worker),
	// a test without RefKey (slot-0 backfillTestRefKeysLocked must NOT mutate DB on worker),
	// and a slot-0 SHAKEOUT run (slot-1 recovery must NOT touch it).
	ciMeta, err := encodeCIRunMetadata(ciRunMetadata{
		SchemaVersion: ciRunSchemaVersion,
		Source:        ciRunSource{Provider: "github", Repository: "org/repo", RunID: "77"},
	})
	if err != nil {
		t.Fatalf("encodeCIRunMetadata: %v", err)
	}
	for _, rec := range []*storage.TestRecord{
		{
			ID:                 "wp31-queued-ci",
			ProjectID:          storage.DefaultProjectID,
			Name:               "Queued CI",
			Status:             "QUEUED",
			MaterializationKey: ciMeta,
			StartTime:          now,
			Groups:             []any{},
		},
		{
			ID:        "wp31-no-refkey",
			ProjectID: storage.DefaultProjectID,
			Name:      "No RefKey Yet",
			Status:    "COMPLETE",
			StartTime: now,
			Groups:    []any{},
		},
		{
			ID:        "wp31-slot0-shakeout",
			ProjectID: storage.DefaultProjectID,
			Name:      "Primary Shakeout",
			Status:    "SHAKEOUT",
			StartTime: now,
			Groups:    []any{},
		},
		{
			ID:        "wp31-crashed-shakeout",
			ProjectID: storage.DefaultProjectID,
			Name:      "Crashed Shakeout",
			Status:    "SHAKEOUT",
			StartTime: now,
			Groups:    []any{},
		},
	} {
		if err := store.SaveTest(rec); err != nil {
			t.Fatalf("SaveTest(%s): %v", rec.ID, err)
		}
	}

	// Simulate worker execution recovery.
	worker.srv.recoverExecutionLeadership()

	worker.srv.runner.mu.RLock()
	shakeoutAfter := worker.srv.runner.tests["wp31-crashed-shakeout"]
	slot0After := worker.srv.runner.tests["wp31-slot0-shakeout"]
	worker.srv.runner.mu.RUnlock()
	if shakeoutAfter == nil || shakeoutAfter.Status != "FAILED" || shakeoutAfter.placementState != "completed" || shakeoutAfter.reservedVUsers != 0 {
		t.Fatalf("expected crashed worker SHAKEOUT -> FAILED/completed/reservedVUsers=0, got %+v", shakeoutAfter)
	}
	if slot0After == nil || slot0After.Status != "SHAKEOUT" {
		t.Fatalf("worker recovery unexpectedly mutated slot-0 SHAKEOUT run: %+v", slot0After)
	}

	// Worker must not backfill ref_key in durable store.
	noRef, err := store.GetTest("wp31-no-refkey")
	if err != nil {
		t.Fatalf("GetTest(no-refkey): %v", err)
	}
	if strings.TrimSpace(noRef.RefKey) != "" {
		t.Fatalf("worker recovery unexpectedly wrote durable RefKey=%q", noRef.RefKey)
	}

	// Worker must leave QUEUED CI run untouched (still QUEUED).
	ciRow, err := store.GetTest("wp31-queued-ci")
	if err != nil {
		t.Fatalf("GetTest(ci): %v", err)
	}
	if ciRow.Status != "QUEUED" {
		t.Fatalf("worker recovery altered queued CI run status to %q", ciRow.Status)
	}
}

func TestScaleOutWP33ExecutionTargetAndClusterAdminFencing(t *testing.T) {
	store, keyPath, _, _, primary, standby := setupWP24PrimaryAndStandby(t)
	worker := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)

	seedCloud := &storage.CloudConnection{
		ID:                  "cloud-wp33",
		Name:                "Cloud WP33",
		Provider:            storage.CloudProviderAzure,
		AuthMode:            storage.CloudAuthAzureServicePrincipal,
		AzureTenantID:       "00000000-0000-0000-0000-000000000001",
		AzureSubscriptionID: "00000000-0000-0000-0000-000000000002",
		AzureResourceGroup:  "rg-wp33",
		AzureClientID:       "00000000-0000-0000-0000-000000000003",
		CredentialEnvVar:    "WP33_TEST_SECRET",
		Status:              "active",
	}
	if err := store.CreateCloudConnection(seedCloud); err != nil {
		t.Fatalf("CreateCloudConnection: %v", err)
	}

	// 1. Negative execution_slot -> 400.
	negSlot := -1
	badPayload, _ := json.Marshal(ExecutionTargetRequest{
		Name:               "Bad Neg Slot",
		Kind:               storage.ExecutionTargetAzureContainerApps,
		CloudConnectionID:  seedCloud.ID,
		ConnectivityMode:   storage.ConnectivityReverse,
		StandingOwner:      storage.CapacityOwnerExternal,
		BurstOwner:         storage.CapacityOwnerDisabled,
		ArchiveMode:        storage.ArchiveModeControllerPull,
		ExecutionSlot:      &negSlot,
		AzureContainerApps: &storage.AzureContainerAppsTargetSpec{ResourceGroup: "rg-wp33", EnvironmentName: "env", WarmContainerApp: "warm"},
	})
	rec := httptest.NewRecorder()
	primary.srv.handleCreateExecutionTarget(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/execution-targets", bytes.NewReader(badPayload)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative execution_slot status = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 2. execution_slot >= 1 with apex owner -> 400.
	slot1 := 1
	apexSlotPayload, _ := json.Marshal(ExecutionTargetRequest{
		Name:               "Apex On Worker Slot",
		Kind:               storage.ExecutionTargetAzureContainerApps,
		CloudConnectionID:  seedCloud.ID,
		ConnectivityMode:   storage.ConnectivityReverse,
		StandingOwner:      storage.CapacityOwnerApex,
		BurstOwner:         storage.CapacityOwnerDisabled,
		ArchiveMode:        storage.ArchiveModeControllerPull,
		ExecutionSlot:      &slot1,
		AzureContainerApps: &storage.AzureContainerAppsTargetSpec{ResourceGroup: "rg-wp33", EnvironmentName: "env", WarmContainerApp: "warm"},
	})
	rec = httptest.NewRecorder()
	primary.srv.handleCreateExecutionTarget(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/execution-targets", bytes.NewReader(apexSlotPayload)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("slot>=1 apex standing_owner status = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// 3. Valid execution_slot == 0 on Primary -> 201 Created.
	slot0 := 0
	validPayload, _ := json.Marshal(ExecutionTargetRequest{
		ID:                 "target-wp33-slot0",
		Name:               "Primary Target",
		Kind:               storage.ExecutionTargetAzureContainerApps,
		CloudConnectionID:  seedCloud.ID,
		ConnectivityMode:   storage.ConnectivityReverse,
		StandingOwner:      storage.CapacityOwnerApex,
		BurstOwner:         storage.CapacityOwnerDisabled,
		ArchiveMode:        storage.ArchiveModeControllerPull,
		ExecutionSlot:      &slot0,
		AzureContainerApps: &storage.AzureContainerAppsTargetSpec{ResourceGroup: "rg-wp33", EnvironmentName: "env", WarmContainerApp: "warm"},
	})
	rec = httptest.NewRecorder()
	primary.srv.handleCreateExecutionTarget(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/execution-targets", bytes.NewReader(validPayload)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid slot 0 target create = %d %s, want 201", rec.Code, rec.Body.String())
	}

	// 4. Standby -> 503 not execution leader; Worker -> 409 X-APEXLoad-Owner-Mismatch: 1.
	for _, tc := range []struct {
		name     string
		srv      *Server
		wantCode int
		wantHdr  string
	}{
		{"standby", standby.srv, http.StatusServiceUnavailable, ""},
		{"worker", worker.srv, http.StatusConflict, "1"},
	} {
		w := httptest.NewRecorder()
		tc.srv.handleCreateExecutionTarget(w, httptest.NewRequest(http.MethodPost, "/api/v1/system/execution-targets", bytes.NewReader(validPayload)))
		if w.Code != tc.wantCode || w.Header().Get(ownerMismatchHeader) != tc.wantHdr {
			t.Fatalf("%s handleCreateExecutionTarget = %d mismatch=%q, want %d mismatch=%q", tc.name, w.Code, w.Header().Get(ownerMismatchHeader), tc.wantCode, tc.wantHdr)
		}
		delW := httptest.NewRecorder()
		tc.srv.handleDeleteClusterConnection(delW, newPathRequest(http.MethodDelete, "/api/v1/system/clusters/cls-1", "cls-1"))
		if delW.Code != tc.wantCode || delW.Header().Get(ownerMismatchHeader) != tc.wantHdr {
			t.Fatalf("%s handleDeleteClusterConnection = %d mismatch=%q, want %d mismatch=%q", tc.name, delW.Code, delW.Header().Get(ownerMismatchHeader), tc.wantCode, tc.wantHdr)
		}
	}

	// 5. Cluster connection create & lease-fenced delete on Primary.
	clusterBody, _ := json.Marshal(ClusterConnectionRequest{
		Name:                 "WP33 Cluster",
		Kind:                 storage.ClusterKindInCluster,
		Namespace:            "apexload",
		GeneratorSelector:    "app=generator",
		GeneratorStatefulSet: "apexload-generator",
		TLSMode:              storage.ClusterTLSSystemRoots,
		AuthMode:             storage.ClusterAuthInCluster,
	})
	rec = httptest.NewRecorder()
	primary.srv.handleCreateClusterConnection(rec, httptest.NewRequest(http.MethodPost, "/api/v1/system/clusters", bytes.NewReader(clusterBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("primary handleCreateClusterConnection = %d %s, want 201", rec.Code, rec.Body.String())
	}
	var createdCluster ClusterConnectionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &createdCluster); err != nil {
		t.Fatalf("decode cluster: %v", err)
	}
	recDel := httptest.NewRecorder()
	primary.srv.handleDeleteClusterConnection(recDel, newPathRequest(http.MethodDelete, "/api/v1/system/clusters/"+createdCluster.ID, createdCluster.ID))
	if recDel.Code != http.StatusNoContent && recDel.Code != http.StatusOK {
		t.Fatalf("primary handleDeleteClusterConnection = %d %s, want 200/204", recDel.Code, recDel.Body.String())
	}
}

type wp33PruneBlockedStore struct {
	*multiSlotMemoryLeaseStore
}

func (s *wp33PruneBlockedStore) CheckTestDeletionAllowedForSlot(id string, slot int) (storage.LeaseFencedDeleteResult, error) {
	if id == "run-slot2-active-prune" && slot == 0 {
		return storage.LeaseFencedDeleteActive, nil
	}
	return s.multiSlotMemoryLeaseStore.CheckTestDeletionAllowedForSlot(id, slot)
}

func TestScaleOutWP33SlottedArchiveStagingQuotaAndPruneFence(t *testing.T) {
	baseRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APEXLOAD_ARCHIVE_DIR", baseRoot)
	t.Setenv("APEXLOAD_ARCHIVE_BACKEND", archiveBackendFilesystem)
	t.Setenv("APEXLOAD_ARCHIVE_BACKLOG_MAX_BYTES", "16")

	store := &wp33PruneBlockedStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "wp33.db"),
	}
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, store, nil)
	worker1 := startWP24ControllerNode(t, store, "ctrl-worker-1", keyPath)
	worker2 := startWP24ControllerNode(t, store, "ctrl-worker-2", keyPath)
	acquireAndAwaitWP24Slot(t, worker1, 1)
	acquireAndAwaitWP24Slot(t, worker2, 2)

	if got := resolveSlottedArchiveRoot(0); got != baseRoot {
		t.Fatalf("resolveSlottedArchiveRoot(0) = %q, want %q", got, baseRoot)
	}
	wantSlot2 := filepath.Join(baseRoot, "_slots", "slot-2")
	if got := resolveSlottedArchiveRoot(2); got != wantSlot2 {
		t.Fatalf("resolveSlottedArchiveRoot(2) = %q, want %q", got, wantSlot2)
	}
	if n, ok := parseArchiveSlotDir("slot-2"); !ok || n != 2 {
		t.Fatalf("parseArchiveSlotDir(slot-2) = (%d, %v), want (2, true)", n, ok)
	}
	if _, ok := parseArchiveSlotDir("slot-0"); ok {
		t.Fatal("parseArchiveSlotDir(slot-0) should be false")
	}
	if got := worker2.srv.runner.runnerArchiveRoot(); got != wantSlot2 {
		t.Fatalf("worker2.srv.runner.runnerArchiveRoot() = %q, want %q", got, wantSlot2)
	}

	slot2RunDir := filepath.Join(wantSlot2, "run-slot2-a")
	if err := os.MkdirAll(slot2RunDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Write 100 bytes (> slot-0 limit of 16 bytes) inside _slots/slot-2; slot-0 budget must exclude _slots.
	if err := os.WriteFile(filepath.Join(slot2RunDir, "payload.bin"), bytes.Repeat([]byte("z"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := archiveSlotRootForPath(slot2RunDir); got != wantSlot2 {
		t.Fatalf("archiveSlotRootForPath(%q) = %q, want %q", slot2RunDir, got, wantSlot2)
	}

	// Verify archiveBacklogRootForRecord routes slot-2 records to _slots/slot-2.
	recSlot2 := &storage.RunArchiveRecord{
		TestID:         "run-slot2-a",
		ArchiveBackend: archiveBackendS3,
		ArchivePath:    filepath.Join(wantSlot2, "remote", "run-slot2-a"),
	}
	if err := os.MkdirAll(recSlot2.ArchivePath, 0o755); err != nil {
		t.Fatal(err)
	}
	backlogRoot, err := archiveBacklogRootForRecord(recSlot2)
	if err != nil || backlogRoot != wantSlot2 {
		t.Fatalf("archiveBacklogRootForRecord(slot2) = (%q, %v), want (%q, nil)", backlogRoot, err, wantSlot2)
	}
	relSource, err := managedArchiveSourceRelative(recSlot2)
	if err != nil || relSource != filepath.Join("remote", "run-slot2-a") {
		t.Fatalf("managedArchiveSourceRelative(slot2) = (%q, %v)", relSource, err)
	}

	// Slot-0 budget ignores the 100 bytes inside _slots/slot-2 and still accepts an 8-byte write.
	budget0, err := newArchivePublicationBudget(baseRoot)
	if err != nil {
		t.Fatalf("newArchivePublicationBudget(slot0): %v", err)
	}
	defer budget0.close()
	slot0File, err := os.Create(filepath.Join(baseRoot, "slot0.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer slot0File.Close()
	if n, writeErr := (&archiveOutputFile{file: slot0File, budget: budget0}).Write([]byte("12345678")); writeErr != nil || n != 8 {
		t.Fatalf("slot-0 budget unexpectedly charged _slots bytes: n=%d err=%v", n, writeErr)
	}

	// Primary pruneRunArchiveUnderFence must refuse to prune an active in_window worker archive.
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.SaveTest(&storage.TestRecord{
		ID:        "run-slot2-active-prune",
		ProjectID: storage.DefaultProjectID,
		Name:      "Active Worker Archive",
		Status:    "COMPLETE",
		StartTime: now,
		EndTime:   &now,
		Groups:    []any{},
	}); err != nil {
		t.Fatalf("SaveTest(prune): %v", err)
	}
	pruneErr := primary.srv.pruneRunArchiveUnderFence(context.Background(), &storage.RunArchiveRecord{
		TestID:         "run-slot2-active-prune",
		ArchiveBackend: archiveBackendFilesystem,
		ArchivePath:    slot2RunDir,
		ManifestPath:   filepath.Join(slot2RunDir, runArchiveManifestFileName),
	})
	if pruneErr == nil || !strings.Contains(pruneErr.Error(), "active worker slot") {
		t.Fatalf("expected pruneRunArchiveUnderFence to refuse active worker archive, got: %v", pruneErr)
	}
}
