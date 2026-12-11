//go:build postgres_integration

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestScaleOutWP4PostgresAutoscalerDrainRetireAndStandbyLifecycle(t *testing.T) {
	store, primary, worker, standby := setupWP24PostgresCluster(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Enable fast cooldowns for deterministic Phase 4 lifecycle verification.
	cs := primary.srv.runner.GetSystemSettings()
	cs.ControllerScaling.ScaleOutCooldownSeconds = 0
	cs.ControllerScaling.ScaleInCooldownSeconds = 0
	cs.ControllerScaling.PlacementThreshold = 0.75
	cs.ControllerScaling.ScaleOutThreshold = 0.80
	cs.ControllerScaling.ReleaseHysteresis = 0.10
	if _, err := primary.srv.runner.UpdateSystemSettings(cs); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	// Step worker down to standby before enabling autoscaling so DesiredSlots=1
	// starts cleanly with only slot 0 active.
	worker.srv.leadership.relinquish()
	worker.srv.leadership.setContendGate(func() bool { return false })
	if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register worker as initial standby: %v", err)
	}

	primary.srv.scaleOutStandbys = 1
	primary.srv.scaleOutAutoscaling = true
	worker.srv.scaleOutAutoscaling = true
	standby.srv.scaleOutAutoscaling = true
	// The primary picks a standby to retire, and Q2 releases its hold, only
	// with a working controller pod list (SO-46), as an autoscaling
	// controller has in a cluster. Its pods carry the controller IDs as
	// names, one per running controller.
	kube := &wp4FakeKubeRestarter{pods: []KubePodRef{
		{Name: primary.srv.controllerID, Phase: "Running", Ready: true},
		{Name: worker.srv.controllerID, Phase: "Running", Ready: true},
		{Name: standby.srv.controllerID, Phase: "Running", Ready: true},
	}}
	primary.srv.kubeRestarter = kube
	primary.srv.k8sRestart.Namespace = "apexload"
	if !primary.srv.controllerKubePodsListable() {
		t.Fatal("primary has no controller pod client")
	}

	// Ensure standby registration is fresh.
	if err := standby.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register standby: %v", err)
	}

	// Simulate sustained high load on Primary (slot 0) while standbys hold no slot.
	slot0 := 0
	if _, err := store.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
		ID:                primary.srv.controllerID,
		ProcessNonce:      primary.srv.processNonce,
		InternalAddr:      primary.srv.controllerInternalAddress(),
		ExecutionSlot:     &slot0,
		State:             "saturated",
		WrappingKeyStatus: "ready",
		LoadScoreMilli:    860,
	}, controllerInstanceTTL); err != nil {
		t.Fatalf("upsert primary saturated load: %v", err)
	}

	st, err := primary.srv.evaluateScaleOutOnce(ctx, now)
	if err != nil || st.DesiredSlots != 1 {
		t.Fatalf("eval 1 high load = (%+v, %v), want DesiredSlots=1", st, err)
	}
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(5*time.Second))
	if err != nil || st.DesiredSlots != 2 {
		t.Fatalf("eval 2 sustained high load = (%+v, %v), want DesiredSlots=2", st, err)
	}

	// Slot 1 is now open; re-enable worker contention and acquire slot 1 dynamically.
	worker.srv.leadership.setContendGate(nil)
	acquireAndAwaitWP24Slot(t, worker, 1)
	if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("register worker on slot 1: %v", err)
	}

	// Verify /api/v1/system/controllers exposes scale_state cleanly.
	status, _, body := doJSONRequest(t, http.MethodGet, primary.http.URL+"/api/v1/system/controllers", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /api/v1/system/controllers status=%d body=%s", status, string(body))
	}
	var ctrlResp ControllerInstancesResponse
	if err := json.Unmarshal(body, &ctrlResp); err != nil {
		t.Fatalf("decode ControllerInstancesResponse: %v", err)
	}
	if ctrlResp.ScaleState == nil || ctrlResp.ScaleState.DesiredSlots != 2 {
		t.Fatalf("expected DesiredSlots=2 in scale_state, got %+v", ctrlResp.ScaleState)
	}

	// Simulate low load across both slots; standby had acquired slot 1 earlier in setupWP24PostgresCluster (`worker`).
	slot1 := 1
	if _, err := store.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
		ID:                primary.srv.controllerID,
		ProcessNonce:      primary.srv.processNonce,
		InternalAddr:      primary.srv.controllerInternalAddress(),
		ExecutionSlot:     &slot0,
		State:             "accepting",
		WrappingKeyStatus: "ready",
		LoadScoreMilli:    100,
	}, controllerInstanceTTL); err != nil {
		t.Fatalf("upsert primary low load: %v", err)
	}
	if _, err := store.UpsertControllerInstanceContext(ctx, storage.ControllerInstanceRecord{
		ID:                worker.srv.controllerID,
		ProcessNonce:      worker.srv.processNonce,
		InternalAddr:      worker.srv.controllerInternalAddress(),
		ExecutionSlot:     &slot1,
		State:             "accepting",
		WrappingKeyStatus: "ready",
		LoadScoreMilli:    100,
	}, controllerInstanceTTL); err != nil {
		t.Fatalf("upsert worker low load: %v", err)
	}

	// Two sustained low-load ticks place slot 1 into DrainingSlots first, then next eval empties DrainingSlots -> RetiredSlots and drops DesiredSlots to 1.
	_, _ = primary.srv.evaluateScaleOutOnce(ctx, now.Add(10*time.Second))
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(15*time.Second))
	if err != nil {
		t.Fatalf("eval scale-in drain entry: %v", err)
	}
	if len(st.DrainingSlots) != 1 || st.DrainingSlots[0] != 1 {
		t.Fatalf("expected DrainingSlots=[1] before retirement, got %+v", st)
	}
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(16*time.Second))
	if err != nil {
		t.Fatalf("eval scale-in retire: %v", err)
	}
	if st.DesiredSlots != 1 || len(st.RetiredSlots) == 0 || st.RetiredSlots[0] != 1 {
		t.Fatalf("expected DesiredSlots=1 and RetiredSlots=[1], got %+v", st)
	}

	// Worker heartbeat observes retired slot 1 and voluntarily releases its slot-1 lease!
	if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("worker registerControllerInstanceOnce: %v", err)
	}
	if worker.srv.runner.runnerExecutionSlot() != 0 && worker.srv.leadership.IsLeader() {
		t.Fatalf("expected worker to release retired slot 1 lease")
	}

	// Primary now sees 3 live instances (primary + 2 standbys) > requiredReplicas (1+1=2) -> selects 1 standby for retirement.
	if err := worker.srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("worker re-register as standby: %v", err)
	}
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(20*time.Second))
	if err != nil {
		t.Fatalf("eval standby retirement: %v", err)
	}
	if st.RetiringInstanceID == "" || st.HeldDesiredReplicas < 3 {
		t.Fatalf("expected RetiringInstanceID set and HeldDesiredReplicas>=3 before Q2 passes, got %+v", st)
	}

	// Retiring controller refreshes heartbeat -> reports state="retiring" and /readiness returns 503 reason="retiring".
	var retiringSrv *Server
	switch st.RetiringInstanceID {
	case worker.srv.controllerID:
		retiringSrv = worker.srv
	case standby.srv.controllerID:
		retiringSrv = standby.srv
	default:
		t.Fatalf("unexpected RetiringInstanceID %q", st.RetiringInstanceID)
	}
	if err := retiringSrv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("retiringSrv registerControllerInstanceOnce: %v", err)
	}
	readinessResp := retiringSrv.systemReadiness(ctx)
	if readinessResp.Status != readinessStatusNotReady || readinessResp.Reason != "retiring" {
		t.Fatalf("retiring readiness = %+v, want not_ready/retiring", readinessResp)
	}

	// Q2 goes by the pod list, not the registry: while the retiring pod is
	// still Ready and carries no deletion cost, the hold stays.
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(22*time.Second))
	if err != nil {
		t.Fatalf("eval Q2 while the retiring pod is still ready: %v", err)
	}
	if st.RetiringInstanceID != retiringSrv.controllerID || st.HeldDesiredReplicas < 3 {
		t.Fatalf("expected the hold kept while the retiring pod is still ready, got %+v", st)
	}

	// The kubelet sees /readiness fail (the pod is not Ready) and the retiring
	// pod's lowest deletion cost is set, as the retiring controller does on
	// its own pod.
	kube.mu.Lock()
	for i := range kube.pods {
		if kube.pods[i].Name == retiringSrv.controllerID {
			kube.pods[i].Ready = false
			kube.pods[i].Annotations = map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}
		}
	}
	kube.mu.Unlock()

	// Primary Q2 check observes the retiring pod not ready with its deletion cost -> releases HeldDesiredReplicas to 2!
	st, err = primary.srv.evaluateScaleOutOnce(ctx, now.Add(25*time.Second))
	if err != nil {
		t.Fatalf("eval Q2 release: %v", err)
	}
	if st.HeldDesiredReplicas != 2 {
		t.Fatalf("expected HeldDesiredReplicas=2 after Q2 passes, got %+v", st)
	}
}
