package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type hookQuotaReservationStore struct {
	*multiSlotMemoryLeaseStore
	onResize atomic.Value // func()
}

func (h *hookQuotaReservationStore) ResizeTestQuotaReservationIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *storage.TestQuotaReservation, error) {
	held, res, err := h.multiSlotMemoryLeaseStore.ResizeTestQuotaReservationIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, newReservedVUsers, newWindowEndAt)
	if fn, _ := h.onResize.Load().(func()); fn != nil {
		fn()
	}
	return held, res, err
}

func TestR4Slot0StartSyncsReservedVUsersAndFailedScaleUpPreservesFloor(t *testing.T) {
	store := &hookQuotaReservationStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "r4-slot0-sync.db"),
	}
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)

	primary := startWP24ControllerNode(t, store, "r4-p0", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	tr := primary.srv.runner

	now := time.Now().UTC().Truncate(time.Microsecond)
	term, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	test := &ManagedTest{
		ID:             "t-r4-slot0-sync",
		RefKey:         "ref-r4-slot0-sync",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Slot 0 Staged Sync",
		Status:         "PENDING",
		CreatedAt:      now,
		Duration:       60 * time.Second,
		TotalVUsers:    4,
		executionSlot:  0,
		placementState: "unbound",
		Groups: []TestGroup{
			{
				Name:   "g1",
				VUsers: 4,
				Stages: []storage.LoadStage{
					{Duration: "10s", TargetVUsers: 4},
					{Duration: "20s", TargetVUsers: 14},
				},
			},
		},
	}
	if err := store.SaveTest(buildManagedTestRecord(test)); err != nil {
		t.Fatalf("SaveTest(slot0-sync): %v", err)
	}
	test.Status = "INITIALIZING"
	test.placementState = "in_window"
	test.executionFence = term.ownerID
	test.executionGeneration = term.generation
	tr.mu.Lock()
	tr.tests[test.ID] = test
	tr.mu.Unlock()

	if err := tr.saveManagedTestStartRecord(test); err != nil {
		t.Fatalf("saveManagedTestStartRecord: %v", err)
	}
	if test.reservedVUsers != 14 {
		t.Fatalf("SO-14: slot-0 saveManagedTestStartRecord left reservedVUsers=%d, want 14", test.reservedVUsers)
	}
	if q, qErr := store.GetTestQuotaReservation(context.Background(), test.ID); qErr != nil || q.ReservedVUsers != 14 {
		t.Fatalf("SO-14: GetTestQuotaReservation = (%+v, %v), want 14", q, qErr)
	}

	// Subsequent persistTest must preserve reservedVUsers=14 instead of zeroing tests.reserved_vusers.
	test.Status = "RUNNING"
	if err := tr.saveManagedTestRecord(test); err != nil {
		t.Fatalf("saveManagedTestRecord: %v", err)
	}
	rec, err := store.GetTest(test.ID)
	if err != nil || rec.ReservedVUsers != 14 {
		t.Fatalf("SO-14: GetTest after saveManagedTestRecord reserved_vusers=%d err=%v, want 14", rec.ReservedVUsers, err)
	}

	// Failed scale-up on missing group must not shrink reservation below admission ceiling (14).
	scaleErr := tr.scaleVUsersNowWithOptions(test.ID, "nonexistent-group", 20, false, nil, ScaleVUsersOptions{})
	if scaleErr == nil {
		t.Fatal("expected group not found error")
	}
	if qAfter, qErr := store.GetTestQuotaReservation(context.Background(), test.ID); qErr != nil || qAfter.ReservedVUsers != 14 {
		t.Fatalf("SO-14: reservation after failed scale-up = (%+v, %v), want 14", qAfter, qErr)
	}

	// Mark test active (cancel != nil) so post-reserve slot-loss simulation reaches
	// requireTestExecutionSlotLocked after reserveRuntimeQuotaOffLock in both paths.
	tr.mu.Lock()
	test.cancel = func() {}
	tr.mu.Unlock()
	store.onResize.Store(func() {
		tr.mu.Lock()
		test.executionSlot = 1
		tr.mu.Unlock()
	})
	if _, rampErr := tr.startVUserScaleRamp(context.Background(), test.ID, "g1", 20, 10*time.Second); !errors.Is(rampErr, errWrongExecutionSlot) {
		t.Fatalf("expected post-reserve errWrongExecutionSlot from startVUserScaleRamp, got %v", rampErr)
	}
	if qAfter, qErr := store.GetTestQuotaReservation(context.Background(), test.ID); qErr != nil || qAfter.ReservedVUsers != 14 {
		t.Fatalf("SO-14: reservation after ramp post-reserve rollback = (%+v, %v), want 14", qAfter, qErr)
	}

	tr.mu.Lock()
	test.executionSlot = 0
	tr.mu.Unlock()
	if scaleSlotErr := tr.scaleVUsersNowWithOptions(test.ID, "g1", 22, false, nil, ScaleVUsersOptions{}); !errors.Is(scaleSlotErr, errWrongExecutionSlot) {
		t.Fatalf("expected post-reserve errWrongExecutionSlot from scaleVUsersNowWithOptions, got %v", scaleSlotErr)
	}
	if qAfter, qErr := store.GetTestQuotaReservation(context.Background(), test.ID); qErr != nil || qAfter.ReservedVUsers != 14 {
		t.Fatalf("SO-14: reservation after instant post-reserve rollback = (%+v, %v), want 14", qAfter, qErr)
	}
	store.onResize.Store(func() {})
}

type flakyShakeoutTransitionStore struct {
	*wp32LaunchSlotStore
	failRemaining atomic.Int32
}

func (f *flakyShakeoutTransitionStore) TransitionTestFromShakeout(t storage.TestShakeoutTransition) (storage.TestStatusTransitionResult, error) {
	if f.failRemaining.Load() > 0 {
		f.failRemaining.Add(-1)
		return "", errors.New("transient database failure")
	}
	return f.wp32LaunchSlotStore.TransitionTestFromShakeout(t)
}

func TestR4WorkerRetainedShakeoutRetryResumesAndClears(t *testing.T) {
	base := newMultiSlotMemoryLeaseStore(t, "r4-shakeout-retry.db")
	flaky := &flakyShakeoutTransitionStore{wp32LaunchSlotStore: newWP32LaunchSlotStore(base)}
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)

	primary := startWP24ControllerNode(t, flaky, "r4-sh-primary", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker := startWP24ControllerNode(t, flaky, "r4-sh-worker1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)

	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary captureExecutionLeaseTerm: %v", err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker captureExecutionLeaseTerm: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	rec := &storage.TestRecord{
		ID:        "t-r4-sh-retry",
		RefKey:    "ref-r4-sh-retry",
		ProjectID: storage.DefaultProjectID,
		Name:      "Worker Shakeout Retry",
		Status:    "PENDING",
		StartTime: now,
		Duration:  30,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := flaky.SaveTest(rec); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	if heldG, _, gErr := flaky.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:          rec.ID,
		ProjectID:       rec.ProjectID,
		TargetSlot:      1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
		GrantID:         "grant-sh-1",
		ReservedVUsers:  1,
	}); gErr != nil || !heldG {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", heldG, gErr)
	}
	rec.Status = "SHAKEOUT"
	if accepted, aErr := flaky.SaveTestStartWithGrantAcceptance(rec, worker.srv.runner.executionLeaseName(), wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID:            "grant-sh-1",
		ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, aErr)
	}
	fp := scriptShakeoutInputFingerprint{EvidenceSHA256: "ev-1", ProcessSHA256: "proc-1", ReusableAfterRestart: true}
	mt := managedTestFromRecord(rec)
	mt.executionSlot = 1
	mt.placementState = "in_window"
	mt.intendedSlot = 1
	mt.lastGrantID = "grant-sh-1"
	mt.executionFence = wTerm.ownerID
	mt.executionGeneration = wTerm.generation
	mt.pendingScriptShakeoutOutcome = &pendingScriptShakeoutOutcome{
		Report:                ScriptShakeoutReport{Passed: true, Summary: "ok"},
		ExecutableFingerprint: fp,
		ExecutionTerm:         wTerm,
		PassStatus:            "PENDING",
		PendingSince:          &now,
		PendingReason:         "waiting after shakeout",
		ReleaseSlotPlacement:  true,
		LastGrantOutcome:      buildLastGrantOutcomeSnapshot("grant-sh-1", "PENDING", nil, "waiting after shakeout"),
		HasWakeMetadata:       true,
		WakePromoteOnSuccess:  true,
		WakeWaitKind:          "retry",
		WakePendingReason:     "",
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mt.ID] = mt
	worker.srv.runner.mu.Unlock()

	// Also stub promotion-wake RPC from worker -> primary cleanly and record wake payloads.
	var wakeMu sync.Mutex
	var wakes []promotionWakeRequest
	worker.srv.runner.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
		if targetSlot == 0 && command == "promotion-wake" {
			if wakeReq, ok := reqBody.(promotionWakeRequest); ok {
				wakeMu.Lock()
				wakes = append(wakes, wakeReq)
				wakeMu.Unlock()
			}
			return http.StatusOK, nil
		}
		return http.StatusOK, nil
	}

	// Inject transient failure on first sweep cycle, then clear failure for second sweep cycle.
	flaky.failRemaining.Store(20)
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	stillShakeout := worker.srv.runner.tests[mt.ID].Status == "SHAKEOUT"
	stillRetained := worker.srv.runner.tests[mt.ID].pendingScriptShakeoutOutcome != nil
	worker.srv.runner.mu.RUnlock()
	if !stillShakeout || !stillRetained {
		t.Fatalf("expected retained outcome to remain in SHAKEOUT during transient failure (status=%v retained=%v)", stillShakeout, stillRetained)
	}

	flaky.failRemaining.Store(0)
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	finalStatus := worker.srv.runner.tests[mt.ID].Status
	finalOutcome := worker.srv.runner.tests[mt.ID].pendingScriptShakeoutOutcome
	finalGrantID := worker.srv.runner.tests[mt.ID].grantID
	worker.srv.runner.mu.RUnlock()
	if finalStatus != "PENDING" || finalOutcome != nil || finalGrantID != "" {
		t.Fatalf("SO-27: after recovery got status=%q outcome=%+v grantID=%q, want (PENDING, nil, \"\")", finalStatus, finalOutcome, finalGrantID)
	}
	// Also assert ReleaseSlotPlacement=false keeps executionSlot=1 / placementState=bound_idle on worker.
	boundRec := &storage.TestRecord{
		ID:        "t-r4-sh-bound",
		RefKey:    "ref-r4-sh-bound",
		ProjectID: storage.DefaultProjectID,
		Name:      "Worker Shakeout Bound Idle",
		Status:    "PENDING",
		StartTime: now,
		Duration:  30,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := flaky.SaveTest(boundRec); err != nil {
		t.Fatalf("SaveTest(bound): %v", err)
	}
	if heldG, _, gErr := flaky.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:          boundRec.ID,
		ProjectID:       boundRec.ProjectID,
		TargetSlot:      1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
		GrantID:         "grant-sh-bound",
		ReservedVUsers:  1,
	}); gErr != nil || !heldG {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(bound): held=%v err=%v", heldG, gErr)
	}
	boundRec.Status = "SHAKEOUT"
	if accepted, aErr := flaky.SaveTestStartWithGrantAcceptance(boundRec, worker.srv.runner.executionLeaseName(), wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID:            "grant-sh-bound",
		ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance(bound): accepted=%v err=%v", accepted, aErr)
	}
	mtBound := managedTestFromRecord(boundRec)
	mtBound.executionSlot = 1
	mtBound.placementState = "in_window"
	mtBound.intendedSlot = 1
	mtBound.lastGrantID = "grant-sh-bound"
	mtBound.executionFence = wTerm.ownerID
	mtBound.executionGeneration = wTerm.generation
	mtBound.pendingScriptShakeoutOutcome = &pendingScriptShakeoutOutcome{
		Report:                ScriptShakeoutReport{Passed: true, Summary: "ok"},
		ExecutableFingerprint: fp,
		ExecutionTerm:         wTerm,
		PassStatus:            "PENDING",
		PendingSince:          &now,
		PendingReason:         "waiting on worker generator",
		ReleaseSlotPlacement:  false,
		LastGrantOutcome:      buildLastGrantOutcomeSnapshot("grant-sh-bound", "PENDING", errNoUsableGenerator, ""),
		HasWakeMetadata:       true,
		WakePromoteOnSuccess:  true,
		WakeWaitKind:          "generator",
		WakePendingReason:     "waiting on worker generator",
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mtBound.ID] = mtBound
	worker.srv.runner.mu.Unlock()

	wakeMu.Lock()
	wakes = nil
	wakeMu.Unlock()
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	bStatus := worker.srv.runner.tests[mtBound.ID].Status
	bSlot := worker.srv.runner.tests[mtBound.ID].executionSlot
	bPS := worker.srv.runner.tests[mtBound.ID].placementState
	bGrant := worker.srv.runner.tests[mtBound.ID].grantID
	worker.srv.runner.mu.RUnlock()
	if bStatus != "PENDING" || bSlot != 1 || bPS != "bound_idle" || bGrant != "" {
		t.Fatalf("SO-27 bound_idle: got (status=%q slot=%d ps=%q grant=%q), want (PENDING, 1, bound_idle, \"\")", bStatus, bSlot, bPS, bGrant)
	}

	deadline := time.Now().Add(2 * time.Second)
	var gotWake *promotionWakeRequest
	for time.Now().Before(deadline) {
		wakeMu.Lock()
		for i := range wakes {
			if wakes[i].TestID == mtBound.ID {
				copyWake := wakes[i]
				gotWake = &copyWake
				break
			}
		}
		wakeMu.Unlock()
		if gotWake != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if gotWake == nil || gotWake.GrantID != "grant-sh-bound" || gotWake.WaitKind != "generator" || gotWake.PendingReason != "waiting on worker generator" {
		t.Fatalf("SO-27: unexpected promotion-wake payload = %+v, want GrantID=grant-sh-bound WaitKind=generator PendingReason=waiting on worker generator", gotWake)
	}

	// Non-retryable persistence error (e.g. fenced identity/generation) clears retained outcome instead of retrying forever.
	mtFenced := &ManagedTest{
		ID:                  "t-r4-sh-fenced",
		RefKey:              "ref-r4-sh-fenced",
		ProjectID:           storage.DefaultProjectID,
		Name:                "Worker Shakeout Fenced",
		Status:              "SHAKEOUT",
		CreatedAt:           now,
		executionSlot:       1,
		placementState:      "in_window",
		executionFence:      wTerm.ownerID,
		executionGeneration: wTerm.generation,
		Groups:              []TestGroup{{Name: "g1", VUsers: 1}},
		pendingScriptShakeoutOutcome: &pendingScriptShakeoutOutcome{
			Report:        ScriptShakeoutReport{Passed: true, Summary: "ok"},
			ExecutionTerm: wTerm,
			PassStatus:    "QUEUED",
		},
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mtFenced.ID] = mtFenced
	worker.srv.runner.mu.Unlock()
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	fencedOutcome := worker.srv.runner.tests[mtFenced.ID].pendingScriptShakeoutOutcome
	worker.srv.runner.mu.RUnlock()
	if fencedOutcome != nil {
		t.Fatalf("SO-27: expected non-retryable failure to clear pendingScriptShakeoutOutcome, still had %+v", fencedOutcome)
	}
}

func TestR4Section45AdmissionLows(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r4-lows.db"))
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)

	primary := startWP24ControllerNode(t, store, "r4-lows-p", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker := startWP24ControllerNode(t, store, "r4-lows-w1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)

	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary term: %v", err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker term: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Low 1: Non-2xx (e.g. 403/400) without CommittedInWindow or RefusedPreWindow must NOT count as success.
	primary.srv.runner.peerCommandCaller = func(ctx context.Context, targetSlot int, command string, reqBody any, respOut any, maxRespBytes int64) (int, error) {
		return http.StatusForbidden, nil
	}
	canFallback, execErr := primary.srv.runner.dispatchRemoteStartGrantWithFallback(context.Background(), &executeStartGrantRequest{
		TestID:          "t-low1",
		GrantID:         "grant-low1",
		GrantSlot:       1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
	}, pTerm, nil)
	if canFallback || execErr == nil {
		t.Fatalf("Low 1: non-2xx grant response without body returned (%v, %v), want unavailable error", canFallback, execErr)
	}

	// Low 4: nextPromotablePendingTestExcludingWithTimeslotsLocked skips PENDING rows whose placementState is granted.
	primary.srv.runner.mu.Lock()
	grantedPending := &ManagedTest{
		ID:             "t-low4-granted",
		ProjectID:      storage.DefaultProjectID,
		Status:         "PENDING",
		CreatedAt:      now,
		placementState: "granted",
		grantSlot:      1,
		grantID:        "grant-low4",
		Groups:         []TestGroup{{Name: "g1", VUsers: 1}},
	}
	primary.srv.runner.tests[grantedPending.ID] = grantedPending
	picked := primary.srv.runner.nextPromotablePendingTestExcludingWithTimeslotsLocked(nil, now, nil, nil, nil)
	delete(primary.srv.runner.tests, grantedPending.ID)
	primary.srv.runner.mu.Unlock()
	if picked != nil {
		t.Fatalf("Low 4: promotion selected already-granted PENDING test %q", picked.ID)
	}

	// Low 5: Stale replay of grant-old while grant-new is active after requeue never returns CommittedInWindow or Accepted.
	requeuedRec := &storage.TestRecord{
		ID:        "t-low5-replay",
		RefKey:    "ref-low5-replay",
		ProjectID: storage.DefaultProjectID,
		Name:      "Low5 Replay",
		Status:    "PENDING",
		StartTime: now,
		Duration:  30,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := store.SaveTest(requeuedRec); err != nil {
		t.Fatalf("SaveTest(low5): %v", err)
	}
	if heldG, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:          requeuedRec.ID,
		ProjectID:       requeuedRec.ProjectID,
		TargetSlot:      1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
		GrantID:         "grant-new",
		ReservedVUsers:  1,
	}); gErr != nil || !heldG {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(low5): held=%v err=%v", heldG, gErr)
	}
	requeuedRec, err = store.GetTest(requeuedRec.ID)
	if err != nil {
		t.Fatalf("GetTest(low5): %v", err)
	}
	mt5 := managedTestFromRecord(requeuedRec)
	mt5.placementState = "granted"
	mt5.grantSlot = 1
	mt5.grantOwnerID = wTerm.ownerID
	mt5.grantGeneration = wTerm.generation
	mt5.grantID = "grant-new"
	mt5.lastGrantID = "grant-old"
	mt5.grantHistory = []string{"grant-old"}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mt5.ID] = mt5
	worker.srv.runner.mu.Unlock()
	worker.srv.runner.recordCompletedWorkerGrantOutcome("grant-old", mt5.ID, mt5.CreatedAt, executeStartGrantResponse{
		GrantID:           "grant-old",
		CommittedInWindow: true,
		Accepted:          false,
		OutcomeStatus:     "PENDING",
	})

	respStale := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
		TestID:          mt5.ID,
		GrantID:         "grant-old",
		GrantSlot:       1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
	})
	if respStale.Accepted || respStale.CommittedInWindow || !respStale.RefusedPreWindow {
		t.Fatalf("Low 5: stale grant-old replay while granted returned %+v, want RefusedPreWindow=true Accepted=false CommittedInWindow=false", respStale)
	}

	// Also verify stale grant-old replay AFTER grant-new has moved into in_window/RUNNING.
	requeuedRec.Status = "INITIALIZING"
	if accepted, aErr := store.SaveTestStartWithGrantAcceptance(requeuedRec, worker.srv.runner.executionLeaseName(), wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID:            "grant-new",
		ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance(low5): accepted=%v err=%v", accepted, aErr)
	}
	respStaleInWindow := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
		TestID:          mt5.ID,
		GrantID:         "grant-old",
		GrantSlot:       1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
	})
	if respStaleInWindow.Accepted || respStaleInWindow.CommittedInWindow || !respStaleInWindow.RefusedPreWindow {
		t.Fatalf("Low 5: stale grant-old replay after grant-new accepted returned %+v, want RefusedPreWindow=true Accepted=false CommittedInWindow=false", respStaleInWindow)
	}

	// Cross-slot stale replay: Worker 1 still remembers grant-cross-old in lastGrantID and completedWorkerGrants,
	// while Worker 2 took the run into in_window RUNNING (DB grant_id already cleared to "").
	wLease2, err := storage.ExecutionLeaseNameForSlot(2)
	if err != nil {
		t.Fatalf("ExecutionLeaseNameForSlot(2): %v", err)
	}
	heldW2, termW2, err := store.TryAcquireSchedulerLeaseTermContext(context.Background(), wLease2, "r4-lows-w2/n2/1", now, 2*time.Minute)
	if err != nil || !heldW2 {
		t.Fatalf("acquire slot 2: held=%v err=%v", heldW2, err)
	}
	defer func() { _ = store.ReleaseSchedulerLease(wLease2, termW2.OwnerID) }()

	crossRec := &storage.TestRecord{
		ID:        "t-low5-cross",
		RefKey:    "ref-low5-cross",
		ProjectID: storage.DefaultProjectID,
		Name:      "Low5 Cross Slot",
		Status:    "PENDING",
		StartTime: now,
		Duration:  30,
		Groups:    []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := store.SaveTest(crossRec); err != nil {
		t.Fatalf("SaveTest(cross): %v", err)
	}
	if heldG, _, gErr := store.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID:          crossRec.ID,
		ProjectID:       crossRec.ProjectID,
		TargetSlot:      2,
		GrantOwnerID:    termW2.OwnerID,
		GrantGeneration: termW2.Generation,
		GrantID:         "grant-cross-new",
		ReservedVUsers:  1,
	}); gErr != nil || !heldG {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld(cross): held=%v err=%v", heldG, gErr)
	}
	crossRec.Status = "INITIALIZING"
	if accepted, aErr := store.SaveTestStartWithGrantAcceptance(crossRec, wLease2, termW2.OwnerID, storage.TestStartGrantAcceptance{
		GrantID:            "grant-cross-new",
		ExpectedGeneration: termW2.Generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance(cross): accepted=%v err=%v", accepted, aErr)
	}
	mtCross := managedTestFromRecord(crossRec)
	mtCross.lastGrantID = "grant-cross-old"
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mtCross.ID] = mtCross
	worker.srv.runner.mu.Unlock()
	worker.srv.runner.recordCompletedWorkerGrantOutcome("grant-cross-old", mtCross.ID, mtCross.CreatedAt, executeStartGrantResponse{
		GrantID:           "grant-cross-old",
		CommittedInWindow: true,
		Accepted:          false,
		OutcomeStatus:     "PENDING",
	})
	respCrossStale := worker.srv.executeWorkerStartGrant(context.Background(), executeStartGrantRequest{
		TestID:          mtCross.ID,
		GrantID:         "grant-cross-old",
		GrantSlot:       1,
		GrantOwnerID:    wTerm.ownerID,
		GrantGeneration: wTerm.generation,
	})
	if respCrossStale.Accepted || respCrossStale.CommittedInWindow || !respCrossStale.RefusedPreWindow {
		t.Fatalf("Low 5 cross-slot: stale grant-cross-old replay returned %+v, want RefusedPreWindow=true Accepted=false CommittedInWindow=false", respCrossStale)
	}

	// PR R3 DELETE-body regression test: DELETE with JSON body must pass rejectUnexpectedNonEntityBody,
	// whereas GET and HEAD with bodies still fail 400.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/tests/t-note/notes/n1", bytes.NewReader([]byte(`{"updated_at":"2026-01-01T00:00:00Z"}`)))
	delRR := httptest.NewRecorder()
	if !rejectUnexpectedNonEntityBody(delRR, delReq) {
		t.Fatalf("DELETE with body was rejected with status=%d", delRR.Code)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, "/api/v1/tests/t-note", bytes.NewReader([]byte(`{"unexpected":true}`)))
		rr := httptest.NewRecorder()
		if rejectUnexpectedNonEntityBody(rr, req) || rr.Code != http.StatusBadRequest {
			t.Fatalf("%s with body returned allowed=%v status=%d, want (false, 400)", method, rr.Code != http.StatusBadRequest, rr.Code)
		}
	}
}
