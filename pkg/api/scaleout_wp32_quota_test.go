package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type wp32RuntimeControlBackend struct {
	mu            sync.Mutex
	scaleCalls    []int
	failNextScale error
	failNextDur   error
	paused        bool
}

func (b *wp32RuntimeControlBackend) Run(*TestRunner, *ManagedTest) {}

func (b *wp32RuntimeControlBackend) ScaleVUsers(_ *TestRunner, _ *ManagedTest, _ string, targetVUsers int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scaleCalls = append(b.scaleCalls, targetVUsers)
	if b.failNextScale != nil {
		err := b.failNextScale
		b.failNextScale = nil
		return err
	}
	return nil
}

func (b *wp32RuntimeControlBackend) AdjustDuration(_ *TestRunner, _ *ManagedTest, _ time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failNextDur != nil {
		err := b.failNextDur
		b.failNextDur = nil
		return err
	}
	return nil
}

func (b *wp32RuntimeControlBackend) PauseTest(*TestRunner, *ManagedTest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.paused = true
	return nil
}

func (b *wp32RuntimeControlBackend) ResumeTest(*TestRunner, *ManagedTest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.paused = false
	return nil
}

// wp32MemorySlotStore layers multi-slot quota reservations, slot-1 test saves,
// and slot-bound fleet pools onto multiSlotMemoryLeaseStore because SQLite
// triggers intentionally block non-zero slots outside PostgreSQL.
type wp32MemorySlotStore struct {
	*multiSlotMemoryLeaseStore
	qmu        sync.Mutex
	quotas     map[string]*storage.TestQuotaReservation
	pools      map[string]*storage.FleetPool
	poolTarget map[string][]string
	genMeta    map[string]*storage.GeneratorMetadata
}

func newWP32MemorySlotStore(base *multiSlotMemoryLeaseStore) *wp32MemorySlotStore {
	return &wp32MemorySlotStore{
		multiSlotMemoryLeaseStore: base,
		quotas:                    make(map[string]*storage.TestQuotaReservation),
		pools:                     make(map[string]*storage.FleetPool),
		poolTarget:                make(map[string][]string),
		genMeta:                   make(map[string]*storage.GeneratorMetadata),
	}
}

func (s *wp32MemorySlotStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test != nil && strings.HasPrefix(test.ID, "wp32-") {
		state, found, err := s.SchedulerLeaseStateContext(context.Background(), leaseName)
		if err != nil {
			return false, err
		}
		if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(leaseOwnerID) {
			return false, nil
		}
		clone := *test
		clone.ExecutionSlot = 0
		clone.IntendedSlot = 0
		clone.GrantSlot = 0
		clone.PlacementState = "unbound"
		return true, s.SQLiteStore.SaveTest(&clone)
	}
	return s.multiSlotMemoryLeaseStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

func (s *wp32MemorySlotStore) UpdateTestVUserScaleIfLeaseHeld(update storage.TestVUserScaleUpdate, leaseName, leaseOwnerID string) (bool, error) {
	if strings.HasPrefix(update.ID, "wp32-") {
		state, found, err := s.SchedulerLeaseStateContext(context.Background(), leaseName)
		if err != nil {
			return false, err
		}
		if !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(leaseOwnerID) {
			return false, nil
		}
		return s.SQLiteStore.UpdateTestVUserScale(update)
	}
	return s.multiSlotMemoryLeaseStore.UpdateTestVUserScaleIfLeaseHeld(update, leaseName, leaseOwnerID)
}

func (s *wp32MemorySlotStore) ResizeTestQuotaReservationIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *storage.TestQuotaReservation, error) {
	state, found, err := s.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if err != nil || !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(primaryOwnerID) || state.Generation != primaryGeneration {
		return false, nil, nil
	}
	s.qmu.Lock()
	res, exists := s.quotas[testID]
	s.qmu.Unlock()
	if !exists {
		return true, nil, storage.ErrTestQuotaReservationNotFound
	}
	proj, err := s.SQLiteStore.GetProject(res.ProjectID)
	if err != nil {
		return true, nil, err
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	res = s.quotas[testID]
	target := max(res.ReservedVUsers, newReservedVUsers)
	if proj != nil && proj.Settings.MaxVUsers > 0 {
		total := 0
		for _, item := range s.quotas {
			if normalizeProjectID(item.ProjectID) != normalizeProjectID(res.ProjectID) {
				continue
			}
			if item.TestID == testID {
				total += target
			} else {
				total += item.ReservedVUsers
			}
		}
		if total > proj.Settings.MaxVUsers {
			return true, nil, &storage.TestQuotaExceededError{Scope: "project_vusers", Reason: "project VUser limit exceeded"}
		}
	}
	res.ReservedVUsers = target
	if newWindowEndAt != nil && !newWindowEndAt.IsZero() {
		t := newWindowEndAt.UTC()
		if res.WindowEndAt == nil || t.After(*res.WindowEndAt) {
			res.WindowEndAt = &t
		}
	}
	res.UpdatedAt = time.Now().UTC()
	out := *res
	out.WindowEndAt = cloneTimePtr(res.WindowEndAt)
	return true, &out, nil
}

func (s *wp32MemorySlotStore) ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *storage.TestQuotaReservation, error) {
	if workerSlot < 1 || workerGeneration == 0 {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(workerSlot)
	if err != nil {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	wState, wFound, wErr := s.SchedulerLeaseStateContext(ctx, leaseName)
	if wErr != nil || !wFound || wState.Expired || wState.Generation != workerGeneration {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	s.qmu.Lock()
	res, ok := s.quotas[testID]
	currentSlot := 0
	if ok && res != nil {
		currentSlot = res.ExecutionSlot
	}
	s.qmu.Unlock()
	if ok && currentSlot != workerSlot {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	return s.ResizeTestQuotaReservationIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, newReservedVUsers, newWindowEndAt)
}

func (s *wp32MemorySlotStore) ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *storage.TestQuotaReservation, error) {
	if workerSlot < 1 || workerGeneration == 0 {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(workerSlot)
	if err != nil {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	wState, wFound, wErr := s.SchedulerLeaseStateContext(ctx, leaseName)
	if wErr != nil || !wFound || wState.Expired || wState.Generation != workerGeneration {
		return true, nil, storage.ErrTestQuotaReservationConflict
	}
	return s.ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, targetReservedVUsers, floorVUsers, restoredWindowEndAt, updateWindowEnd)
}

func (s *wp32MemorySlotStore) ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *storage.TestQuotaReservation, error) {
	state, found, err := s.SchedulerLeaseStateContext(ctx, storage.ExecutionLeaseName)
	if err != nil || !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(primaryOwnerID) || state.Generation != primaryGeneration {
		return false, nil, nil
	}
	rec, _ := s.SQLiteStore.GetTest(testID)
	s.qmu.Lock()
	defer s.qmu.Unlock()
	res, exists := s.quotas[testID]
	if !exists {
		return true, nil, storage.ErrTestQuotaReservationNotFound
	}
	effective := min(res.ReservedVUsers, max(0, max(targetReservedVUsers, floorVUsers)))
	res.ReservedVUsers = effective
	if updateWindowEnd {
		res.WindowEndAt = cloneTimePtr(restoredWindowEndAt)
		if rec != nil && rec.CapacityWindowEndAt != nil && !rec.CapacityWindowEndAt.IsZero() {
			persistedEnd := rec.CapacityWindowEndAt.UTC()
			if res.WindowEndAt == nil || persistedEnd.After(*res.WindowEndAt) {
				res.WindowEndAt = &persistedEnd
			}
		}
	}
	res.UpdatedAt = time.Now().UTC()
	out := *res
	out.WindowEndAt = cloneTimePtr(res.WindowEndAt)
	return true, &out, nil
}

func (s *wp32MemorySlotStore) GetTestQuotaReservation(_ context.Context, testID string) (*storage.TestQuotaReservation, error) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	res, ok := s.quotas[testID]
	if !ok {
		return nil, storage.ErrTestQuotaReservationNotFound
	}
	out := *res
	out.WindowEndAt = cloneTimePtr(res.WindowEndAt)
	return &out, nil
}

func (s *wp32MemorySlotStore) GetFleetPool(id string) (*storage.FleetPool, error) {
	s.qmu.Lock()
	if pool, ok := s.pools[id]; ok {
		clone := *pool
		s.qmu.Unlock()
		return &clone, nil
	}
	s.qmu.Unlock()
	return s.SQLiteStore.GetFleetPool(id)
}

func (s *wp32MemorySlotStore) GetGeneratorMetadata(generatorID string) (*storage.GeneratorMetadata, error) {
	s.qmu.Lock()
	if gm, ok := s.genMeta[generatorID]; ok && gm != nil {
		clone := *gm
		s.qmu.Unlock()
		return &clone, nil
	}
	s.qmu.Unlock()
	return s.SQLiteStore.GetGeneratorMetadata(generatorID)
}

func (s *wp32MemorySlotStore) PatchGeneratorMetadata(generatorID string, patch storage.GeneratorMetadataPatch) (*storage.GeneratorMetadata, error) {
	if patch.FleetPoolID != nil {
		s.qmu.Lock()
		_, inMem := s.pools[strings.TrimSpace(*patch.FleetPoolID)]
		if inMem {
			existing := s.genMeta[generatorID]
			if existing == nil {
				existing = &storage.GeneratorMetadata{GeneratorID: generatorID}
			}
			clone := *existing
			if patch.Target != nil {
				clone.Target = strings.TrimSpace(*patch.Target)
			}
			poolID := strings.TrimSpace(*patch.FleetPoolID)
			clone.FleetPoolID = &poolID
			if patch.Cordoned != nil {
				clone.Cordoned = *patch.Cordoned
			}
			clone.UpdatedAt = time.Now().UTC()
			s.genMeta[generatorID] = &clone
			ret := clone
			s.qmu.Unlock()
			return &ret, nil
		}
		s.qmu.Unlock()
	}
	return s.SQLiteStore.PatchGeneratorMetadata(generatorID, patch)
}

func (s *wp32MemorySlotStore) PatchGeneratorMetadataIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, generatorID string, patch storage.GeneratorMetadataPatch) (bool, *storage.GeneratorMetadata, error) {
	state, found, err := s.SchedulerLeaseStateContext(ctx, leaseName)
	if err != nil || !found || state.Expired || strings.TrimSpace(state.OwnerID) != strings.TrimSpace(ownerID) || state.Generation != generation {
		return false, nil, err
	}
	meta, err := s.PatchGeneratorMetadata(generatorID, patch)
	if err != nil {
		return true, nil, err
	}
	_ = sql.ErrNoRows
	return true, meta, nil
}

func (s *wp32MemorySlotStore) ListFleetPools(limit, offset int) ([]*storage.FleetPool, error) {
	base, err := s.SQLiteStore.ListFleetPools(limit, offset)
	if err != nil {
		return nil, err
	}
	s.qmu.Lock()
	for _, p := range s.pools {
		clone := *p
		base = append(base, &clone)
	}
	s.qmu.Unlock()
	return base, nil
}

func (s *wp32MemorySlotStore) ListFleetPoolMembers(poolID string) ([]*storage.FleetPoolMember, error) {
	s.qmu.Lock()
	targets, ok := s.poolTarget[poolID]
	s.qmu.Unlock()
	if ok {
		out := make([]*storage.FleetPoolMember, 0, len(targets))
		for i, addr := range targets {
			out = append(out, &storage.FleetPoolMember{
				ID:          poolID + "-m-" + string(rune('a'+i)),
				PoolID:      poolID,
				GeneratorID: addr,
				Target:      addr,
				Status:      "ready",
			})
		}
		return out, nil
	}
	return s.SQLiteStore.ListFleetPoolMembers(poolID)
}

func setupWP32MemoryCluster(t *testing.T) (*wp32MemorySlotStore, *wp24TestNode, *wp24TestNode) {
	t.Helper()
	wstore := newWP32MemorySlotStore(newMultiSlotMemoryLeaseStore(t, "wp32.db"))
	keyPath, _, _, primary, _ := setupWP24PrimaryAndStandbyWithStore(t, wstore, nil)
	worker := startWP24ControllerNode(t, wstore, "ctrl-worker-1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := worker.srv.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("register worker: %v", err)
	}
	return wstore, primary, worker
}

func seedWP32WorkerRunningTest(t *testing.T, store *wp32MemorySlotStore, primary, worker *wp24TestNode, testID string, reservedVUsers int, windowEnd time.Time) (*ManagedTest, *wp32RuntimeControlBackend) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	script := &dsl.Script{
		ID:        "wp32-script-" + testID,
		Name:      "WP32 Script " + testID,
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions: []dsl.Action{
			{Name: "get", Type: "request", Method: "GET", Target: "/"},
		},
	}
	storedScript, err := primary.srv.runner.StoreScriptDurable(script)
	if err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}
	for _, node := range []*wp24TestNode{primary, worker} {
		node.srv.runner.mu.Lock()
		node.srv.runner.scripts[storedScript.ID] = storedScript
		node.srv.runner.mu.Unlock()
	}

	rec := &storage.TestRecord{
		ID:          testID,
		RefKey:      "WP32-" + strings.ToUpper(testID),
		ProjectID:   storage.DefaultProjectID,
		Name:        "WP32 Run " + testID,
		Status:      "RUNNING",
		TotalVUsers: 10,
		Duration:    int64(5 * time.Minute),
		StartTime:   now,
		StartedAt:   &now,
		Groups: encodeStoredGroups([]TestGroup{
			{Name: "buyers", ScriptID: script.ID, Protocol: "http", VUsers: 6, RuntimeState: "running", script: script, baseScript: script},
			{Name: "browsers", ScriptID: script.ID, Protocol: "http", VUsers: 4, RuntimeState: "running", script: script, baseScript: script},
		}),
	}
	if err := store.SQLiteStore.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest(%s): %v", testID, err)
	}

	store.qmu.Lock()
	store.quotas[testID] = &storage.TestQuotaReservation{
		TestID:         testID,
		ProjectID:      storage.DefaultProjectID,
		ExecutionSlot:  1,
		State:          "active",
		ReservedVUsers: reservedVUsers,
		WindowStartAt:  now,
		WindowEndAt:    &windowEnd,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	store.qmu.Unlock()

	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker captureExecutionLeaseTerm: %v", err)
	}

	backend := &wp32RuntimeControlBackend{}
	worker.srv.runner.setExecutionBackend(backend)

	managed := managedTestFromRecord(rec)
	managed.executionSlot = 1
	managed.placementState = "in_window"
	managed.reservedVUsers = reservedVUsers
	managed.StartedAt = &now
	managed.executionFence = wTerm.ownerID
	managed.executionGeneration = wTerm.generation
	managed.durableExecutionGeneration = wTerm.generation
	managed.remoteActivated = true
	managed.CapacityWindowStartAt = &now
	managed.CapacityWindowEndAt = &windowEnd
	if err := worker.srv.runner.restoreManagedTestRuntimeAndRepair(managed); err != nil {
		t.Fatalf("restoreManagedTestRuntimeAndRepair: %v", err)
	}

	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[managed.ID] = managed
	worker.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
	worker.srv.runner.mu.Unlock()

	primaryCopy := managedTestFromRecord(rec)
	primaryCopy.executionSlot = 1
	primaryCopy.placementState = "in_window"
	primaryCopy.reservedVUsers = reservedVUsers
	primaryCopy.CapacityWindowStartAt = &now
	primaryCopy.CapacityWindowEndAt = &windowEnd
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests[managed.ID] = primaryCopy
	primary.srv.runner.observeAndIndexRefKeyLocked(managed.RefKey, managed.ID)
	primary.srv.runner.mu.Unlock()

	return managed, backend
}

func TestScaleOutWP32AdmissionVUserCeilingGoalAndObserver(t *testing.T) {
	maxGoal := 40
	test := &ManagedTest{
		ID:           "wp32-goal-ceiling",
		TotalVUsers:  14,
		Duration:     5 * time.Minute,
		ScenarioMode: "goal_oriented",
		GoalConfig:   &GoalConfig{MaxVUsers: &maxGoal},
		Assignment:   &GeneratorAssignmentSettings{RecoverySpareVUsers: 6},
		Groups: []TestGroup{
			{Name: "load-1", VUsers: 5, Role: "load"},
			{Name: "load-2", VUsers: 5, Role: "load"},
			{Name: "canary", VUsers: 4, Role: GroupRoleObserver},
		},
	}
	if got := admissionVUserCeiling(test); got != 50 {
		t.Fatalf("admissionVUserCeiling(goal+observer+spare) = %d, want 50", got)
	}

	staged := &ManagedTest{
		ID:          "wp32-staged-ceiling",
		TotalVUsers: 10,
		Duration:    10 * time.Minute,
		Groups: []TestGroup{
			{Name: "g1", VUsers: 10, Stages: []storage.LoadStage{{TargetVUsers: 25, Duration: "5m"}, {TargetVUsers: 15, Duration: "5m"}}},
		},
	}
	if got := admissionVUserCeiling(staged); got != 25 {
		t.Fatalf("admissionVUserCeiling(staged) = %d, want 25", got)
	}
}

func TestScaleOutWP32WorkerLocalScaleAndDurationWithinReservedCeilingBypassPrimary(t *testing.T) {
	store, primary, worker := setupWP32MemoryCluster(t)
	now := time.Now().UTC()
	windowEnd := now.Add(10 * time.Minute)
	managed, backend := seedWP32WorkerRunningTest(t, store, primary, worker, "wp32-local-bypass", 20, windowEnd)

	// Take down Primary completely while worker stays admitted on slot 1.
	primary.srv.leadership.relinquish()
	primary.http.Close()

	// Scale up within reserved ceiling (10 -> 18 <= 20) and scale down (18 -> 8).
	if err := worker.srv.runner.ScaleVUsers(managed.ID, "buyers", 14); err != nil {
		t.Fatalf("worker ScaleVUsers up within ceiling failed while Primary down: %v", err)
	}
	if err := worker.srv.runner.ScaleVUsers(managed.ID, "buyers", 4); err != nil {
		t.Fatalf("worker ScaleVUsers down within ceiling failed while Primary down: %v", err)
	}

	// Adjust duration within CapacityWindowEndAt (5m -> 8m < 10m).
	if err := worker.srv.runner.AdjustDuration(managed.ID, 8*time.Minute); err != nil {
		t.Fatalf("worker AdjustDuration within window failed while Primary down: %v", err)
	}

	// RuntimeAdjustmentPreview within ceiling & window must report allowed without Primary.
	preview, err := worker.srv.runner.PreviewRuntimeAdjustment(managed.ID, RuntimeAdjustmentRequest{
		Groups: []RuntimeAdjustmentGroupRequest{{Name: "buyers", TargetDuration: "9m", TargetVUsers: ptrInt(12)}},
	})
	if err != nil {
		t.Fatalf("PreviewRuntimeAdjustment while Primary down: %v", err)
	}
	if preview.Decision != "allowed" {
		t.Fatalf("preview.Decision = %q, conflicts=%+v, want allowed", preview.Decision, preview.Conflicts)
	}

	backend.mu.Lock()
	calls := append([]int(nil), backend.scaleCalls...)
	backend.mu.Unlock()
	if len(calls) != 2 || calls[0] != 14 || calls[1] != 4 {
		t.Fatalf("unexpected backend scaleCalls = %v, want [14 4]", calls)
	}
}

func TestScaleOutWP32WorkerScaleResumeDurationAndRuntimeAdjustmentQuotaRPC(t *testing.T) {
	store, primary, worker := setupWP32MemoryCluster(t)
	now := time.Now().UTC()
	windowEnd := now.Add(6 * time.Minute)
	managed, backend := seedWP32WorkerRunningTest(t, store, primary, worker, "wp32-quota-rpc", 20, windowEnd)

	// 1. ScaleVUsers above reserved ceiling (10 -> 25): raises Primary ledger to 25.
	if err := worker.srv.runner.ScaleVUsers(managed.ID, "buyers", 21); err != nil {
		t.Fatalf("ScaleVUsers above reserved ceiling: %v", err)
	}
	res, err := store.GetTestQuotaReservation(context.Background(), managed.ID)
	if err != nil || res.ReservedVUsers != 25 {
		t.Fatalf("GetTestQuotaReservation after scale-up: res=%+v err=%v", res, err)
	}

	// 2. AdjustDuration extending past CapacityWindowEndAt (6m -> 12m): extends Primary window_end_at.
	if err := worker.srv.runner.AdjustDuration(managed.ID, 12*time.Minute); err != nil {
		t.Fatalf("AdjustDuration extending window: %v", err)
	}
	resAfterDur, err := store.GetTestQuotaReservation(context.Background(), managed.ID)
	if err != nil || resAfterDur.WindowEndAt == nil || !resAfterDur.WindowEndAt.After(windowEnd) {
		t.Fatalf("GetTestQuotaReservation after duration extend: res=%+v err=%v", resAfterDur, err)
	}

	// 3. Pause + Resume with elapsed pause delta > 0 extending window.
	if err := worker.srv.runner.PauseTest(managed.ID); err != nil {
		t.Fatalf("PauseTest: %v", err)
	}
	worker.srv.runner.mu.Lock()
	pastPause := worker.srv.runner.tests[managed.ID].PausedAt.Add(-3 * time.Minute)
	worker.srv.runner.tests[managed.ID].PausedAt = &pastPause
	worker.srv.runner.mu.Unlock()
	prevWindow := *resAfterDur.WindowEndAt
	if err := worker.srv.runner.ResumeTest(managed.ID); err != nil {
		t.Fatalf("ResumeTest: %v", err)
	}
	resAfterResume, err := store.GetTestQuotaReservation(context.Background(), managed.ID)
	if err != nil || resAfterResume.WindowEndAt == nil || !resAfterResume.WindowEndAt.After(prevWindow) {
		t.Fatalf("WindowEndAt after ResumeTest = %v (prev %v), err=%v", resAfterResume, prevWindow, err)
	}

	// 4. Multi-group ApplyRuntimeAdjustment (buyers 21->10, browsers 4->30, 14m) reserves aggregate 40 upfront.
	preview, err := worker.srv.runner.PreviewRuntimeAdjustment(managed.ID, RuntimeAdjustmentRequest{
		Groups: []RuntimeAdjustmentGroupRequest{
			{Name: "buyers", TargetDuration: "14m", TargetVUsers: ptrInt(10)},
			{Name: "browsers", TargetDuration: "14m", TargetVUsers: ptrInt(30)},
		},
	})
	if err != nil || preview.Decision != "allowed" {
		t.Fatalf("PreviewRuntimeAdjustment: decision=%v err=%v", preview, err)
	}
	if _, err := worker.srv.runner.ApplyRuntimeAdjustment(managed.ID, RuntimeAdjustmentRequest{
		ExpectedRevision: preview.Revision,
		Groups: []RuntimeAdjustmentGroupRequest{
			{Name: "buyers", TargetDuration: "14m", TargetVUsers: ptrInt(10)},
			{Name: "browsers", TargetDuration: "14m", TargetVUsers: ptrInt(30)},
		},
	}); err != nil {
		t.Fatalf("ApplyRuntimeAdjustment: %v", err)
	}
	resAfterAdj, err := store.GetTestQuotaReservation(context.Background(), managed.ID)
	if err != nil || resAfterAdj.ReservedVUsers != 40 {
		t.Fatalf("ReservedVUsers after ApplyRuntimeAdjustment = %+v, want 40 (err=%v)", resAfterAdj, err)
	}

	// 5. Project MaxVUsers limit blocks Worker scale-up cleanly on Primary.
	proj, err := store.GetProject(storage.DefaultProjectID)
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	proj.Settings.MaxVUsers = 42
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject(MaxVUsers=42): %v", err)
	}
	if err := worker.srv.runner.ScaleVUsers(managed.ID, "buyers", 20); err == nil {
		t.Fatal("expected ScaleVUsers breaching project MaxVUsers=42 to be blocked by Primary")
	}

	// 6. Generator failure on scale-up triggers compensating release-run-quota rollback.
	proj.Settings.MaxVUsers = 100
	if err := store.SaveProject(proj); err != nil {
		t.Fatalf("SaveProject(MaxVUsers=100): %v", err)
	}
	backend.mu.Lock()
	backend.failNextScale = errors.New("generator rpc failed")
	backend.mu.Unlock()
	if err := worker.srv.runner.ScaleVUsers(managed.ID, "buyers", 18); err == nil {
		t.Fatal("expected ScaleVUsers with injected backend failure to error")
	}
	resAfterRollback, err := store.GetTestQuotaReservation(context.Background(), managed.ID)
	if err != nil || resAfterRollback.ReservedVUsers != 40 {
		t.Fatalf("ReservedVUsers after rollback = %+v, want 40 (err=%v)", resAfterRollback, err)
	}

	// 7. HTTP handler maps unreachable Primary during ceiling bump -> 503 + Retry-After: 2 (Q10).
	primary.srv.leadership.relinquish()
	primary.http.Close()
	body, _ := json.Marshal(map[string]any{"group": "buyers", "target_vusers": 25})
	req, _ := http.NewRequest(http.MethodPatch, worker.http.URL+"/api/v1/tests/"+managed.ID+"/vusers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH vusers when Primary down: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("PATCH vusers status = %d, want 503", resp.StatusCode)
	}
	if gotRetry := resp.Header.Get("Retry-After"); gotRetry != "2" {
		t.Fatalf("Retry-After = %q, want \"2\"", gotRetry)
	}
	var errPayload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&errPayload); err != nil || errPayload["code"] != "primary_controller_unavailable" {
		t.Fatalf("503 payload = %+v, want code=primary_controller_unavailable (err=%v)", errPayload, err)
	}
}

func TestScaleOutWP32Q4PoolPinningAndSpecificHostsConstraints(t *testing.T) {
	store, primary, _ := setupWP32MemoryCluster(t)

	store.qmu.Lock()
	store.pools["pool-slot-1"] = &storage.FleetPool{
		ID:            "pool-slot-1",
		Name:          "Slot 1 Pool",
		CloudProvider: "static",
		Status:        "active",
		ExecutionSlot: 1,
	}
	store.poolTarget["pool-slot-1"] = []string{"apexload-generator-slot-1-0:9090"}
	store.pools["pool-slot-0"] = &storage.FleetPool{
		ID:            "pool-slot-0",
		Name:          "Slot 0 Pool",
		CloudProvider: "static",
		Status:        "active",
		ExecutionSlot: 0,
	}
	store.poolTarget["pool-slot-0"] = []string{"apexload-generator-slot-0-0:9090"}
	store.qmu.Unlock()

	script := &dsl.Script{
		ID:        "wp32-q4-script",
		Name:      "WP32 Q4 Script",
		Version:   "1",
		Protocol:  "http",
		ProjectID: storage.DefaultProjectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.invalid"},
		Actions:   []dsl.Action{{Name: "get", Type: "request", Method: "GET", Target: "/"}},
	}
	if _, err := primary.srv.runner.StoreScriptDurable(script); err != nil {
		t.Fatalf("StoreScriptDurable: %v", err)
	}

	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary term: %v", err)
	}
	if _, err := store.CreateProjectLiveTable(context.Background(), storage.ProjectLiveTableCreate{
		Definition: storage.ProjectLiveTableDefinition{
			ID:                "dp-project-live",
			ProjectID:         storage.DefaultProjectID,
			Name:              "Project Live Queue",
			CurrentInstanceID: "dp-project-live-inst",
			RetentionDays:     7,
			Config:            storage.ProjectLiveTableConfig{Profile: "native_queue", Columns: []string{"id"}, MaxReceipts: 100},
		},
		Instance: storage.ProjectLiveTableInstance{
			ID:           "dp-project-live-inst",
			TableID:      "dp-project-live",
			ProjectID:    storage.DefaultProjectID,
			SeedDigest:   "seed",
			SeedMetadata: `{"version":1}`,
		},
		Checkpoint: []byte(`{"rows":[]}`),
	}, storage.LiveTableExecutionTerm{
		LeaseName:  storage.ExecutionLeaseName,
		OwnerID:    pTerm.ownerID,
		Generation: pTerm.generation,
	}); err != nil {
		t.Fatalf("CreateProjectLiveTable: %v", err)
	}

	// 1. Q4: POST /api/v1/tests with project live tables + slot 1 fleet pool -> 409 Conflict.
	status, _, respBody := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests", CreateTestRequest{
		Name:     "Q4 Live Pool Test",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "2m",
		DataPools: []storage.ScenarioDataPoolBinding{
			{Alias: "q", ProjectTableID: "dp-project-live", AccessMode: "live", SelectionStrategy: "next", Scope: "project"},
		},
		Assignment: &GeneratorAssignmentSettings{
			Mode:   generatorAssignmentModeAuto,
			PoolID: "pool-slot-1",
		},
	})
	if status != http.StatusConflict {
		t.Fatalf("CreateTest Q4 pool conflict status = %d body=%s, want 409", status, string(respBody))
	}

	// 2. Q4: POST /api/v1/tests/{id}/preparation for unbound test pinned to slot 1 pool -> 409 Conflict.
	status, _, createBody := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests", CreateTestRequest{
		Name:     "Slot1 Pool Prep Test",
		ScriptID: script.ID,
		VUsers:   2,
		Duration: "2m",
		Assignment: &GeneratorAssignmentSettings{
			Mode:   generatorAssignmentModeAuto,
			PoolID: "pool-slot-1",
		},
	})
	if status != http.StatusCreated {
		t.Fatalf("CreateTest(slot1-pool) status = %d body=%s, want 201", status, string(createBody))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(createBody, &created); err != nil || created.ID == "" {
		t.Fatalf("decode created test: %v (%s)", err, string(createBody))
	}
	t.Setenv("APEXLOAD_PREPARATION_PROJECTS", storage.DefaultProjectID)
	status, _, prepBody := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+created.ID+"/preparation", map[string]any{
		"ttl_seconds": 600,
	})
	if status != http.StatusConflict || !strings.Contains(string(prepBody), "slot 0") {
		t.Fatalf("preparation on slot-1 pool status = %d body=%s, want 409 mentioning slot 0", status, string(prepBody))
	}

	// 3. resolveTestSlotConstraint checks.
	primary.srv.runner.mu.Lock()
	primary.srv.runner.tests["wp32-specific-slot1"] = &ManagedTest{
		ID:             "wp32-specific-slot1",
		ProjectID:      storage.DefaultProjectID,
		placementState: "unbound",
		Assignment: &GeneratorAssignmentSettings{
			Mode:            generatorAssignmentModeSpecificHosts,
			SelectedTargets: []string{"apexload-generator-slot-1-0:9090"},
		},
	}
	primary.srv.runner.tests["wp32-specific-mixed"] = &ManagedTest{
		ID:             "wp32-specific-mixed",
		ProjectID:      storage.DefaultProjectID,
		placementState: "unbound",
		Assignment: &GeneratorAssignmentSettings{
			Mode:            generatorAssignmentModeSpecificHosts,
			SelectedTargets: []string{"apexload-generator-slot-0-0:9090", "apexload-generator-slot-1-0:9090"},
		},
	}
	primary.srv.runner.tests["wp32-bound-idle"] = &ManagedTest{
		ID:                         "wp32-bound-idle",
		ProjectID:                  storage.DefaultProjectID,
		executionSlot:              1,
		durableExecutionGeneration: 3,
		placementState:             "bound_idle",
	}
	primary.srv.runner.mu.Unlock()

	if slot, err := primary.srv.runner.resolveTestSlotConstraint("wp32-specific-slot1"); err != nil || slot == nil || *slot != 1 {
		t.Fatalf("resolveTestSlotConstraint(specific-slot1) = %v err=%v, want 1", slot, err)
	}
	if _, err := primary.srv.runner.resolveTestSlotConstraint("wp32-specific-mixed"); !errors.Is(err, errSlotPlacementConflict) {
		t.Fatalf("resolveTestSlotConstraint(specific-mixed) err = %v, want errSlotPlacementConflict", err)
	}
	if slot, err := primary.srv.runner.resolveTestSlotConstraint("wp32-bound-idle"); err != nil || slot == nil || *slot != 1 {
		t.Fatalf("resolveTestSlotConstraint(bound-idle) = %v err=%v, want 1", slot, err)
	}
}

func ptrInt(v int) *int { return &v }

func doWP32JSONRequest(t *testing.T, method, url string, body any) (int, http.Header, []byte) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode %s %s: %v", method, url, err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do(%s %s): %v", method, url, err)
	}
	defer resp.Body.Close()
	bufOut := new(bytes.Buffer)
	_, _ = bufOut.ReadFrom(resp.Body)
	raw := bufOut.Bytes()
	return resp.StatusCode, resp.Header.Clone(), append([]byte(nil), raw...)
}
