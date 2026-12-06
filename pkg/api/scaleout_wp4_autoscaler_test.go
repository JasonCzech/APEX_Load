package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type wp4FakeKubeRestarter struct {
	mu      sync.Mutex
	pods    []KubePodRef
	patches []map[string]*string
	podName string
}

func (f *wp4FakeKubeRestarter) DeletePod(context.Context, string, string) error { return nil }
func (f *wp4FakeKubeRestarter) RolloutRestart(context.Context, string, string, string) error {
	return nil
}
func (f *wp4FakeKubeRestarter) PodByIP(context.Context, string, string, string) (KubePodRef, error) {
	return KubePodRef{}, nil
}
func (f *wp4FakeKubeRestarter) ListPods(context.Context, string, string) ([]KubePodRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]KubePodRef, len(f.pods))
	copy(out, f.pods)
	return out, nil
}
func (f *wp4FakeKubeRestarter) ScaleStatefulSet(context.Context, string, string, int) error {
	return nil
}
func (f *wp4FakeKubeRestarter) PatchPodAnnotations(_ context.Context, _ string, name string, annotations map[string]*string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.podName = name
	copied := make(map[string]*string, len(annotations))
	for k, v := range annotations {
		if v != nil {
			val := *v
			copied[k] = &val
		} else {
			copied[k] = nil
		}
	}
	f.patches = append(f.patches, copied)
	return nil
}

type wp4ScaleOutFakeStore struct {
	*storage.SQLiteStore
	mu              sync.Mutex
	scaleState      storage.ControllerScaleState
	slotEmptiness   map[int]storage.WorkerSlotEmptiness
	liveControllers []storage.ControllerInstanceRecord
	saveCalls       int
}

func (s *wp4ScaleOutFakeStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scaleState, nil
}

func (s *wp4ScaleOutFakeStore) SaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, state storage.ControllerScaleState) (bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scaleState = state
	s.saveCalls++
	return true, state, nil
}

func (s *wp4ScaleOutFakeStore) CheckWorkerSlotEmptinessContext(_ context.Context, slot int) (storage.WorkerSlotEmptiness, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if emp, ok := s.slotEmptiness[slot]; ok {
		return emp, nil
	}
	return storage.WorkerSlotEmptiness{Slot: slot}, nil
}

func (s *wp4ScaleOutFakeStore) ListLiveControllerInstancesContext(context.Context) ([]storage.ControllerInstanceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]storage.ControllerInstanceRecord, len(s.liveControllers))
	copy(out, s.liveControllers)
	return out, nil
}

func TestWP4RetiringReadiness503AndPodDeletionCostAnnotation(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-retire.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	kube := &wp4FakeKubeRestarter{}
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		KubeRestarter:         kube,
		K8sRestart: K8sRestartSettings{
			Enabled:   true,
			Namespace: "apexload",
		},
	})
	t.Setenv("APEXLOAD_POD_NAME", "apexload-controller-retire-xyz")

	srv.controllerID = "standby-retire"
	srv.setCachedScaleOutState(storage.ControllerScaleState{
		DesiredSlots:       1,
		RetiringInstanceID: "standby-retire",
	})
	if !srv.isRetiringController() {
		t.Fatal("expected controller to report retiring")
	}
	if srv.isControllerSlotContentionAllowed(0) || srv.isControllerSlotContentionAllowed(1) {
		t.Fatal("retiring controller must not contend for any execution slot")
	}

	// Readiness returns 503 with reason="retiring".
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/readiness", nil)
	rec := httptest.NewRecorder()
	srv.handleSystemReadiness(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp SystemReadinessResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode readiness response: %v", err)
	}
	if resp.Reason != "retiring" || resp.Status != readinessStatusNotReady {
		t.Fatalf("unexpected readiness response: %+v", resp)
	}

	// Annotation patch sets pod-deletion-cost = -1000 when retiring, then clears when un-retired.
	srv.reconcileRetiringPodDeletionCost(context.Background(), true)
	srv.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 2})
	srv.reconcileRetiringPodDeletionCost(context.Background(), false)

	kube.mu.Lock()
	defer kube.mu.Unlock()
	if kube.podName != "apexload-controller-retire-xyz" || len(kube.patches) != 2 {
		t.Fatalf("unexpected patches: pod=%q len=%d", kube.podName, len(kube.patches))
	}
	if v := kube.patches[0][podDeletionCostAnnotationKey]; v == nil || *v != "-2147483647" {
		t.Fatalf("first patch = %#v, want -2147483647", kube.patches[0])
	}
	if v, ok := kube.patches[1][podDeletionCostAnnotationKey]; !ok || v != nil {
		t.Fatalf("second patch = %#v, want nil clear", kube.patches[1])
	}
}

func TestWP4AutoscalerScaleOutAutoDrainCancelAndQ2Gate(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-auto.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	slot0 := 0
	slot1 := 1
	kube := &wp4FakeKubeRestarter{}
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.DefaultControllerScaleState(),
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, ActiveTests: 1, LiveLease: true},
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 850, WrappingKeyStatus: "ready"},
			{ID: "ctrl-standby-a", State: "standby", LoadScoreMilli: 50, WrappingKeyStatus: "ready"},
		},
	}

	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeStore,
		HAExecutionLeadership: false, // unit-level Primary runner (slot 0)
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
		KubeRestarter:         kube,
		K8sRestart: K8sRestartSettings{
			Enabled:   true,
			Namespace: "apexload",
		},
	})
	srv.controllerID = "ctrl-0"
	// Set zero cooldowns so multi-step state machine transitions run deterministically in milliseconds.
	cs := srv.runner.GetSystemSettings()
	cs.ControllerScaling.ScaleOutCooldownSeconds = 0
	cs.ControllerScaling.ScaleInCooldownSeconds = 0
	cs.ControllerScaling.PlacementThreshold = 0.75
	cs.ControllerScaling.ScaleOutThreshold = 0.80
	cs.ControllerScaling.ReleaseHysteresis = 0.10
	if _, err := srv.runner.UpdateSystemSettings(cs); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}

	now := time.Now().UTC()
	ctx := context.Background()

	// 1. Sustained high load across open slots (2 ticks >= ScaleOutThreshold) scales desired_slots 1 -> 2.
	st, err := srv.evaluateScaleOutOnce(ctx, now)
	if err != nil || st.DesiredSlots != 1 {
		t.Fatalf("tick 1 high load = (%+v, %v), want DesiredSlots=1", st, err)
	}
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(5*time.Second))
	if err != nil || st.DesiredSlots != 2 {
		t.Fatalf("tick 2 sustained high load = (%+v, %v), want DesiredSlots=2", st, err)
	}

	// 2. Worker joins slot 1; load drops below PlacementThreshold - ReleaseHysteresis (0.65) -> enters DrainingSlots=[1] while active work remains.
	fakeStore.mu.Lock()
	fakeStore.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 200, WrappingKeyStatus: "ready"},
		{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 200, WrappingKeyStatus: "ready"},
		{ID: "ctrl-standby-a", State: "standby", LoadScoreMilli: 50, WrappingKeyStatus: "ready"},
	}
	fakeStore.mu.Unlock()

	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("tick 3 low load: %v", err)
	}
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(15*time.Second))
	if err != nil {
		t.Fatalf("tick 4 sustained low load: %v", err)
	}
	if len(st.DrainingSlots) != 1 || st.DrainingSlots[0] != 1 || st.DesiredSlots != 2 {
		t.Fatalf("expected DrainingSlots=[1] DesiredSlots=2 while ActiveTests=1, got %+v", st)
	}
	// Placement and session routing must reject draining slot 1.
	if srv.isSlotOpenForPlacement(1) {
		t.Fatal("expected draining slot 1 to be closed to placement/session routing")
	}

	// 3. New placement demand cancels auto-drain of slot 1 without changing DesiredSlots!
	srv.noteScaleOutDemand("test_placement")
	fakeStore.mu.Lock()
	fakeStore.liveControllers[0].LoadScoreMilli = 780 // >= PlacementThreshold
	fakeStore.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(16*time.Second))
	if err != nil || len(st.DrainingSlots) != 0 || st.DesiredSlots != 2 {
		t.Fatalf("expected auto-drain canceled on new demand, got %+v err=%v", st, err)
	}

	// 4. Low load again drains slot 1; once slot 1 work empties and worker drops lease, standby enters retirement + Q2 gate!
	fakeStore.mu.Lock()
	fakeStore.liveControllers[0].LoadScoreMilli = 150
	fakeStore.mu.Unlock()
	_, _ = srv.evaluateScaleOutOnce(ctx, now.Add(20*time.Second))
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(25*time.Second))
	if err != nil || len(st.DrainingSlots) != 1 || st.DrainingSlots[0] != 1 {
		t.Fatalf("expected re-drain of slot 1, got %+v err=%v", st, err)
	}

	// Empty slot 1 -> moves to RetiredSlots=[1], DesiredSlots=1.
	fakeStore.mu.Lock()
	fakeStore.slotEmptiness[1] = storage.WorkerSlotEmptiness{Slot: 1, ActiveTests: 0, LiveLease: false}
	// Former slot 1 controller released its lease -> now 2 standbys + 1 primary = 3 pods > required (1+1=2).
	fakeStore.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 150, StartedAt: now, WrappingKeyStatus: "ready"},
		{ID: "ctrl-standby-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(time.Second), WrappingKeyStatus: "ready"},
		{ID: "ctrl-standby-b", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second), WrappingKeyStatus: "ready"},
	}
	kube.mu.Lock()
	// Q2 blocked initially: ctrl-standby-b is still Ready=true, AND a Pending pod exists!
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-standby-a", Phase: "Running", Ready: false}, // unrelated unready non-retiring pod shouldn't trigger early release if Pending or retiring pod is Ready
		{Name: "ctrl-standby-b", Phase: "Running", Ready: true},
		{Name: "ctrl-scaleout-pending", Phase: "Pending", Ready: false},
	}
	kube.mu.Unlock()
	fakeStore.mu.Unlock()

	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(30*time.Second))
	if err != nil {
		t.Fatalf("tick retire Q2 blocked: %v", err)
	}
	if st.DesiredSlots != 1 || st.RetiringInstanceID != "ctrl-standby-b" || st.HeldDesiredReplicas < 3 {
		t.Fatalf("expected RetiringInstanceID=ctrl-standby-b and HeldDesiredReplicas>=3 while Q2 blocked, got %+v", st)
	}

	// Pending pod finishes starting, but ctrl-standby-b is STILL Ready=true -> Q2 must STILL hold!
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-standby-a", Phase: "Running", Ready: true},
		{Name: "ctrl-standby-b", Phase: "Running", Ready: true},
	}
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(35*time.Second))
	if err != nil || st.HeldDesiredReplicas < 3 {
		t.Fatalf("expected HeldDesiredReplicas>=3 while retiring pod still Ready=true, got %+v err=%v", st, err)
	}

	// Retiring pod flips /readiness to 503 (Ready=false) and zero Pending pods -> Q2 releases HeldDesiredReplicas to 2!
	kube.mu.Lock()
	kube.pods[2].Ready = false
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(40*time.Second))
	if err != nil {
		t.Fatalf("tick retire Q2 pass: %v", err)
	}
	if st.HeldDesiredReplicas != 2 || st.RetiringInstanceID != "ctrl-standby-b" {
		t.Fatalf("expected HeldDesiredReplicas=2 after Q2 passes, got %+v", st)
	}
}

func TestWP4ControllerAndVacantSlotPrometheusMetrics(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "cluster-wp4")
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-metrics.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Primary (slot 0) emits controller autoscaling + member + zero demand for vacant slots 1..2.
	leader := newExecutionLeadership(store, "primary-ctrl")
	leader.mu.Lock()
	leader.leader.Store(true)
	leader.reconciling.Store(false)
	leader.durableGeneration = 10
	leader.leaseOwnerID = "primary-ctrl/nonce/10"
	leader.localLeaseDeadline = time.Now().Add(20 * time.Second)
	leader.mu.Unlock()

	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      3,
		ScaleOutStandbys:      1,
	})
	srv.controllerID = "primary-ctrl"
	srv.leadership = leader
	srv.runner.leadership = leader
	srv.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 2})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	srv.handlePrometheusMetrics(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`apexload_controller_fleet_member{fleet="cluster-wp4",controller_id="primary-ctrl",state="accepting"} 1`,
		`apexload_controller_autoscaling{fleet="cluster-wp4",signal="desired_replicas"} 3`,
		`apexload_controller_autoscaling{fleet="cluster-wp4",signal="desired_slots"} 2`,
		`apexload_controller_autoscaling_valid_until{fleet="cluster-wp4"}`,
		`apexload_fleet_autoscaling{fleet="cluster-wp4-slot-1",signal="total_vusers"} 0`,
		`apexload_fleet_autoscaling{fleet="cluster-wp4-slot-2",signal="active_vusers"} 0`,
		`apexload_fleet_autoscaling_valid_until{fleet="cluster-wp4-slot-2"}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in /metrics body:\n%s", want, body)
		}
	}

	// Standby/retiring instance emits fleet_member=0 and NEVER emits controller_autoscaling.
	standbyLeader := newExecutionLeadership(store, "retiring-ctrl")
	standbySrv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      3,
	})
	standbySrv.controllerID = "retiring-ctrl"
	standbySrv.leadership = standbyLeader
	standbySrv.runner.leadership = standbyLeader
	standbySrv.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 1, RetiringInstanceID: "retiring-ctrl"})

	rec2 := httptest.NewRecorder()
	standbySrv.handlePrometheusMetrics(rec2, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body2 := rec2.Body.String()
	if !strings.Contains(body2, `apexload_controller_fleet_member{fleet="cluster-wp4",controller_id="retiring-ctrl",state="retiring"} 0`) {
		t.Fatalf("expected retiring fleet_member=0 in:\n%s", body2)
	}
	if strings.Contains(body2, `apexload_controller_autoscaling{`) {
		t.Fatalf("standby/retiring replica must not emit apexload_controller_autoscaling:\n%s", body2)
	}
}

func TestWP4AdminSlotDrainResumeAndTestOwnerProjection(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-admin.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	// Scale-out disabled refuses manual drain with 409 Conflict, and omits execution_slot on tests.
	singleSrv := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: baseStore})
	recDisabled := httptest.NewRecorder()
	singleSrv.mux.ServeHTTP(recDisabled, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/drain", nil))
	if recDisabled.Code != http.StatusConflict {
		t.Fatalf("scale-out disabled drain status = %d, want 409", recDisabled.Code)
	}

	slot0 := 0
	slot1 := 1
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.ControllerScaleState{DesiredSlots: 2},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting"},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting"},
		},
	}
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeStore,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	srv.controllerID = "ctrl-0"

	// Slot 0 cannot be drained (400 Bad Request).
	recSlot0 := httptest.NewRecorder()
	srv.mux.ServeHTTP(recSlot0, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/0/drain", nil))
	if recSlot0.Code != http.StatusBadRequest {
		t.Fatalf("slot 0 drain status = %d, want 400", recSlot0.Code)
	}

	// Drain slot 1 succeeds and records ManualDrainSlots=[1].
	recDrain := httptest.NewRecorder()
	srv.mux.ServeHTTP(recDrain, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/drain", nil))
	if recDrain.Code != http.StatusOK {
		t.Fatalf("slot 1 drain status = %d body=%s", recDrain.Code, recDrain.Body.String())
	}
	var drainView ControllerScaleStateView
	if err := json.Unmarshal(recDrain.Body.Bytes(), &drainView); err != nil {
		t.Fatalf("decode drain view: %v", err)
	}
	if len(drainView.ManualDrainSlots) != 1 || drainView.ManualDrainSlots[0] != 1 {
		t.Fatalf("expected ManualDrainSlots=[1], got %+v", drainView)
	}

	// Resume slot 1 succeeds and clears ManualDrainSlots.
	recResume := httptest.NewRecorder()
	srv.mux.ServeHTTP(recResume, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/resume", nil))
	if recResume.Code != http.StatusOK {
		t.Fatalf("slot 1 resume status = %d body=%s", recResume.Code, recResume.Body.String())
	}
	var resumeView ControllerScaleStateView
	if err := json.Unmarshal(recResume.Body.Bytes(), &resumeView); err != nil {
		t.Fatalf("decode resume view: %v", err)
	}
	if len(resumeView.ManualDrainSlots) != 0 {
		t.Fatalf("expected empty ManualDrainSlots after resume, got %+v", resumeView)
	}

	// Read-only execution_slot and owner_controller_id projected on GET /api/v1/tests & GET /api/v1/tests/{id}.
	srv.runner.mu.Lock()
	srv.runner.tests["run-owned-slot1"] = &ManagedTest{
		ID:            "run-owned-slot1",
		ProjectID:     storage.DefaultProjectID,
		Name:          "Slot 1 Owned",
		Status:        "RUNNING",
		executionSlot: 1,
		CreatedAt:     time.Now().UTC(),
	}
	srv.runner.mu.Unlock()

	recGet := httptest.NewRecorder()
	srv.mux.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/v1/tests/run-owned-slot1", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET test status = %d body=%s", recGet.Code, recGet.Body.String())
	}
	var gotTest struct {
		ExecutionSlot     *int   `json:"execution_slot"`
		OwnerControllerID string `json:"owner_controller_id"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &gotTest); err != nil {
		t.Fatalf("decode test response: %v", err)
	}
	if gotTest.ExecutionSlot == nil || *gotTest.ExecutionSlot != 1 || gotTest.OwnerControllerID != "ctrl-1" {
		t.Fatalf("unexpected slot/owner projection: %+v", gotTest)
	}
}
