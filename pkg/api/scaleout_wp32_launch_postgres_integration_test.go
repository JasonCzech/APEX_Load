//go:build postgres_integration

package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutWP32PostgresWorkerInlineShakeoutStopAndExpiredGrantVoid(t *testing.T) {
	store, primary, worker, _ := setupWP24PostgresCluster(t)
	defer cancelBackgroundSlots(&primary.srv.testMirrorCancel, &worker.srv.testMirrorCancel)

	ctx := context.Background()
	backend := newWP32BlockingBackend()
	worker.srv.runner.setExecutionBackend(backend)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	script := makeWP32LaunchScript(t, primary, worker, target.URL, "wp32-pg-launch-script")

	// Saturate Primary slot 0 so starts route to healthy Worker slot 1.
	seedSlotLoad := func(node *wp24TestNode, slot int, loadMilli int64) {
		s := slot
		if _, err := store.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
			ID:                node.srv.controllerID,
			ProcessNonce:      node.srv.processNonce,
			InternalAddr:      node.srv.controllerInternalAddress(),
			ExecutionSlot:     &s,
			State:             "accepting",
			WrappingKeyStatus: "healthy",
			LoadScoreMilli:    loadMilli,
		}, 30*time.Second); err != nil {
			t.Fatalf("UpsertControllerInstanceContext(slot=%d): %v", slot, err)
		}
	}
	seedSlotLoad(primary, 0, 900)
	seedSlotLoad(worker, 1, 100)

	// 1. End-to-end POST /api/v1/tests/{id}/start (with ScriptShakeout: true) forwarded from Worker -> Primary -> Worker grant -> inline shakeout -> RUNNING -> Stop relay -> COMPLETE.
	runObj, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:           "PG WP32 Inline Shakeout Run",
		ScriptID:       script.ID,
		VUsers:         4,
		Duration:       "2m",
		ScriptShakeout: true,
	})
	if err != nil {
		t.Fatalf("CreateTest(runObj): %v", err)
	}
	startStatus, _, startRaw := doWP32JSONRequest(t, http.MethodPost, worker.http.URL+"/api/v1/tests/"+runObj.ID+"/start", map[string]any{})
	if startStatus != http.StatusOK && startStatus != http.StatusAccepted {
		t.Fatalf("POST /start via worker = %d body=%s, want 200 or 202", startStatus, string(startRaw))
	}
	select {
	case enteredID := <-backend.entered:
		if enteredID != runObj.ID {
			t.Fatalf("worker backend entered %s, want %s", enteredID, runObj.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("worker backend did not enter RUNNING after inline shakeout")
	}

	durableRun, err := store.GetTest(runObj.ID)
	if err != nil || durableRun.ExecutionSlot != 1 || durableRun.PlacementState != "in_window" {
		t.Fatalf("expected PG row slot=1 placement=in_window, got %+v err=%v", durableRun, err)
	}
	qRes, err := store.GetTestQuotaReservation(ctx, runObj.ID)
	if err != nil || qRes.State != "active" || qRes.ExecutionSlot != 1 {
		t.Fatalf("expected active PG quota reservation on slot 1, got %+v err=%v", qRes, err)
	}

	stopStatus, _, stopRaw := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+runObj.ID+"/stop", map[string]any{})
	if stopStatus != http.StatusOK {
		t.Fatalf("POST /stop on primary = %d body=%s, want 200", stopStatus, string(stopRaw))
	}
	deadline := time.Now().Add(5 * time.Second)
	finalized := false
	for time.Now().Before(deadline) {
		cur, _ := store.GetTest(runObj.ID)
		if cur != nil && cur.Status == "COMPLETE" && cur.PlacementState == "completed" {
			if _, qErr := store.GetTestQuotaReservation(ctx, runObj.ID); qErr != nil {
				finalized = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !finalized {
		cur, _ := store.GetTest(runObj.ID)
		t.Fatalf("PG run did not finalize cleanly after stop relay: %+v", cur)
	}

	// 2. Abort directly on 'granted' (Primary aborts and cleans test_quota_reservations without worker relay).
	grantedObj, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "PG WP32 Granted Abort Run",
		ScriptID: script.ID,
		VUsers:   3,
		Duration: "2m",
	})
	if err != nil {
		t.Fatalf("CreateTest(grantedObj): %v", err)
	}
	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("primary term: %v", err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("worker term: %v", err)
	}
	grantReq, _, grantErr := primary.srv.runner.issueGrantForRemoteSlot(ctx, grantedObj.ID, slotPlacementCandidate{
		Slot:         1,
		ControllerID: worker.srv.controllerID,
		OwnerID:      wTerm.ownerID,
		Generation:   wTerm.generation,
	}, StartTestOptions{}, pTerm)
	if grantErr != nil || grantReq == nil {
		t.Fatalf("issueGrantForRemoteSlot: grantReq=%+v err=%v", grantReq, grantErr)
	}
	durGranted, _ := store.GetTest(grantedObj.ID)
	if durGranted == nil || durGranted.PlacementState != "granted" || durGranted.GrantSlot != 1 {
		t.Fatalf("expected PG granted state before abort, got %+v", durGranted)
	}
	abortStatus, _, abortRaw := doWP32JSONRequest(t, http.MethodPost, primary.http.URL+"/api/v1/tests/"+grantedObj.ID+"/abort", map[string]any{})
	if abortStatus != http.StatusOK {
		t.Fatalf("POST /abort on granted run = %d body=%s, want 200", abortStatus, string(abortRaw))
	}
	afterAbort, _ := store.GetTest(grantedObj.ID)
	if afterAbort == nil || afterAbort.Status != "ABORTED" || afterAbort.PlacementState != "completed" || afterAbort.GrantSlot != 0 || afterAbort.GrantID != "" {
		t.Fatalf("expected ABORTED/completed with cleared grant after aborting granted run, got %+v", afterAbort)
	}
	if _, qErr := store.GetTestQuotaReservation(ctx, grantedObj.ID); !errors.Is(qErr, storage.ErrTestQuotaReservationNotFound) && qErr == nil {
		t.Fatalf("expected PG quota reservation deleted after granted abort, got err=%v", qErr)
	}

	// 3. Expired Worker lease + headroom: sweepExpiredPrimaryGrants calls TerminateExpiredSchedulerLeaseTerm + VoidTestStartGrantIfLeaseHeld.
	worker.srv.leadership.setContendGate(func() bool { return false })
	worker.srv.leadership.relinquish()
	shortOwner := worker.srv.controllerID + "/short-lived"
	acq, shortLease, err := store.TryAcquireSchedulerLeaseTermContext(ctx, "controller-execution-slot-1", shortOwner, time.Now().UTC(), 500*time.Millisecond)
	if err != nil || !acq || shortLease == nil {
		t.Fatalf("TryAcquireSchedulerLeaseTermContext(short): acq=%v lease=%+v err=%v", acq, shortLease, err)
	}

	expObj, err := primary.srv.runner.CreateTest(CreateTestRequest{
		Name:     "PG WP32 Expired Worker Grant Void",
		ScriptID: script.ID,
		VUsers:   3,
		Duration: "2m",
	})
	if err != nil {
		t.Fatalf("CreateTest(expObj): %v", err)
	}
	expReq, _, expErr := primary.srv.runner.issueGrantForRemoteSlot(ctx, expObj.ID, slotPlacementCandidate{
		Slot:         1,
		ControllerID: worker.srv.controllerID,
		OwnerID:      shortLease.OwnerID,
		Generation:   shortLease.Generation,
	}, StartTestOptions{}, pTerm)
	if expErr != nil || expReq == nil {
		t.Fatalf("issueGrantForRemoteSlot(expObj): %v", expErr)
	}

	// Lower Primary fence headroom for this test so 500ms lease + 50ms headroom is expired after ~650ms.
	primary.srv.leadership.mu.Lock()
	origTTL := primary.srv.leadership.ttl
	primary.srv.leadership.ttl = 500 * time.Millisecond
	primary.srv.leadership.mu.Unlock()
	defer func() {
		primary.srv.leadership.mu.Lock()
		primary.srv.leadership.ttl = origTTL
		primary.srv.leadership.mu.Unlock()
	}()
	time.Sleep(650 * time.Millisecond)

	primary.srv.sweepExpiredPrimaryGrants(ctx)

	afterSweep, err := store.GetTest(expObj.ID)
	if err != nil {
		t.Fatalf("GetTest(expObj): %v", err)
	}
	if afterSweep.PlacementState != "unbound" || afterSweep.GrantSlot != 0 || afterSweep.GrantID != "" {
		t.Fatalf("expected sweepExpiredPrimaryGrants to void expired grant, got %+v", afterSweep)
	}
	if _, qErr := store.GetTestQuotaReservation(ctx, expObj.ID); qErr == nil {
		t.Fatalf("expected expired grant quota reservation deleted after sweep")
	}
	slot1LeaseAfter, foundAfter, lErr := store.SchedulerLeaseStateContext(ctx, "controller-execution-slot-1")
	if lErr != nil || !foundAfter || slot1LeaseAfter.OwnerID != "" || slot1LeaseAfter.Generation <= shortLease.Generation {
		t.Fatalf("expected TerminateExpiredSchedulerLeaseTerm to clear owner & bump generation, got %+v found=%v err=%v", slot1LeaseAfter, foundAfter, lErr)
	}
}
