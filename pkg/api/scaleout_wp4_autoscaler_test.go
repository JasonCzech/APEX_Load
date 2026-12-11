package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
	mu                 sync.Mutex
	scaleState         storage.ControllerScaleState
	slotEmptiness      map[int]storage.WorkerSlotEmptiness
	liveControllers    []storage.ControllerInstanceRecord
	listControllersErr error
	saveCalls          int
}

func (s *wp4ScaleOutFakeStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scaleState, nil
}

func (s *wp4ScaleOutFakeStore) SaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, state storage.ControllerScaleState) (bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	s.saveCalls++
	return true, state, nil
}

func (s *wp4ScaleOutFakeStore) CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, expectedVersion int64, state storage.ControllerScaleState) (bool, bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scaleState.Revision != expectedVersion {
		return true, false, s.scaleState, nil
	}
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	s.saveCalls++
	return true, true, state, nil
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
	if s.listControllersErr != nil {
		return nil, s.listControllersErr
	}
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

	kube := &wp4FakeKubeRestarter{
		pods: []KubePodRef{{
			Name:        "apexload-controller-retire-xyz",
			Phase:       "Running",
			Ready:       true,
			Annotations: map[string]string{},
		}},
	}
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
	srv.leadership = newExecutionLeadership(nil, "standby-retire")
	srv.setCachedScaleOutState(storage.ControllerScaleState{
		DesiredSlots:       1,
		RetiringInstanceID: "standby-retire",
	})
	if !srv.isRetiringController() {
		t.Fatal("expected standby controller (IsLeader=false, slot=0) to report retiring")
	}
	srv.leadership.leader.Store(true)
	if srv.isRetiringController() {
		t.Fatal("active slot holder must not report retiring even if controllerID matches")
	}
	srv.leadership.leader.Store(false)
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

	// Annotation patch sets pod-deletion-cost = -2147483647 when retiring, then clears when un-retired.
	srv.reconcileRetiringPodDeletionCost(context.Background(), true)
	kube.mu.Lock()
	kube.pods[0].Annotations[podDeletionCostAnnotationKey] = podDeletionCostRetiringValue
	kube.mu.Unlock()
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
	kube := &wp4FakeKubeRestarter{
		pods: []KubePodRef{{
			Name:        "apexload-controller-retire-xyz",
			Phase:       "Running",
			Ready:       true,
			Annotations: map[string]string{},
		}},
	}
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
	if st.DesiredSlots != 1 || st.RetiringInstanceID != "ctrl-standby-b" || st.HeldDesiredReplicas != 4 {
		t.Fatalf("expected RetiringInstanceID=ctrl-standby-b and HeldDesiredReplicas=4 (kube pods incl Pending) while Q2 blocked, got %+v", st)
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

	// Retiring pod flips /readiness to 503 (Ready=false) with pod-deletion-cost verified and zero Pending pods -> Q2 releases HeldDesiredReplicas step by step (3 -> 2)!
	kube.mu.Lock()
	kube.pods[2].Ready = false
	kube.pods[2].Annotations = map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(ctx, now.Add(40*time.Second))
	if err != nil {
		t.Fatalf("tick retire Q2 pass: %v", err)
	}
	if st.HeldDesiredReplicas != 2 || st.RetiringInstanceID != "ctrl-standby-b" {
		t.Fatalf("expected HeldDesiredReplicas=2 after Q2 passes, got %+v", st)
	}
}

func TestWP4AdversarialRegressionsMetricsQ2MaxSlotsAndSync(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "cluster-wp4-reg")
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-reg.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	slot0, slot1, slot2, slot3 := 0, 1, 2, 3
	kube := &wp4FakeKubeRestarter{
		pods: []KubePodRef{{
			Name:        "apexload-controller-retire-xyz",
			Phase:       "Running",
			Ready:       true,
			Annotations: map[string]string{},
		}},
	}
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots:  3,
			DrainingSlots: []int{2},
		},
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, ActiveTests: 1, FleetPools: 2, LiveLease: true},
			2: {Slot: 2, ActiveTests: 0, FleetPools: 1, LiveLease: true},
			3: {Slot: 3, ActiveTests: 1, LiveLease: true},
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100},
			{ID: "ctrl-1-pod/uuid1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 100},
			{ID: "ctrl-2-pod/uuid2", ExecutionSlot: &slot2, State: "draining", LoadScoreMilli: 100},
		},
	}

	leader := newExecutionLeadership(baseStore, "ctrl-0-pod/uuid0")
	leader.mu.Lock()
	leader.leader.Store(true)
	leader.reconciling.Store(false)
	leader.durableGeneration = 10
	leader.leaseOwnerID = "ctrl-0-pod/uuid0/nonce/10"
	leader.localLeaseDeadline = time.Now().Add(20 * time.Second)
	leader.mu.Unlock()

	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeStore,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      0,
		KubeRestarter:         kube,
		K8sRestart: K8sRestartSettings{
			Enabled:   true,
			Namespace: "apexload",
		},
	})
	srv.controllerID = "ctrl-0-pod/uuid0"
	srv.leadership = leader
	srv.runner.leadership = leader

	// High #2: HeldDesiredReplicas==0 while RetiredSlots=[2] still holds a live worker lease -> metrics must include extraHeld=1 (desired_replicas=3, desired_slots=2).
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{
		DesiredSlots:        2,
		HeldDesiredReplicas: 0,
		RetiredSlots:        []int{2},
	}
	fakeStore.mu.Unlock()
	srv.setCachedScaleOutState(fakeStore.scaleState)
	rec := httptest.NewRecorder()
	srv.handlePrometheusMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `apexload_controller_autoscaling{fleet="cluster-wp4-reg",signal="desired_replicas"} 3`) {
		t.Fatalf("expected desired_replicas=3 including extraHeld worker pod, got:\n%s", rec.Body.String())
	}

	// Medium #3a: stale sync-scale-state with older UpdatedAt is ignored without overwriting newer cache, and refreshScaleOutStateCache preserves newer cache too.
	newer := time.Now().UTC()
	older := newer.Add(-10 * time.Second)
	srv.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 3, UpdatedAt: newer})
	staleBody := `{"scale_state":{"desired_slots":1,"retiring_instance_id":"ctrl-0-pod/uuid0","updated_at":"` + older.Format(time.RFC3339Nano) + `"}}`
	recSync := httptest.NewRecorder()
	srv.handleInternalSyncScaleState(recSync, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/sync-scale-state", strings.NewReader(staleBody)))
	if recSync.Code != http.StatusOK || !strings.Contains(recSync.Body.String(), `"ignored_stale":true`) {
		t.Fatalf("expected 200 ignored_stale:true from handleInternalSyncScaleState, got code=%d body=%s", recSync.Code, recSync.Body.String())
	}
	if cached, ok := srv.cachedScaleOutState(); !ok || cached.DesiredSlots != 3 || cached.RetiringInstanceID != "" {
		t.Fatalf("stale sync-scale-state overwrote newer state: ok=%v cached=%+v", ok, cached)
	}
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 1, RetiringInstanceID: "ctrl-0-pod/uuid0", UpdatedAt: older}
	fakeStore.mu.Unlock()
	if refreshed, err := srv.refreshScaleOutStateCache(context.Background()); err != nil || refreshed.DesiredSlots != 3 {
		t.Fatalf("refreshScaleOutStateCache overwrote newer cache with stale DB state: (%+v, %v)", refreshed, err)
	}

	// Medium #3 metrics fail-safe: a transient ListLiveControllerInstances error never publishes a
	// recomputed (possibly undercounted) value. Within the staleness bound the primary serves its last
	// complete observation (SO-12); without one it omits apexload_controller_autoscaling.
	fakeStore.mu.Lock()
	fakeStore.listControllersErr = context.DeadlineExceeded
	fakeStore.mu.Unlock()
	srv.rememberControllerAutoscalingSignal(controllerAutoscalingSignal{})
	recErr := httptest.NewRecorder()
	srv.handlePrometheusMetrics(recErr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if strings.Contains(recErr.Body.String(), `apexload_controller_autoscaling{`) {
		t.Fatalf("metrics must omit apexload_controller_autoscaling on live controller lookup error without a recent observation, got:\n%s", recErr.Body.String())
	}
	fakeStore.mu.Lock()
	fakeStore.listControllersErr = nil
	fakeStore.mu.Unlock()

	// Low #3 metrics grouping: all apexload_fleet_autoscaling lines precede # HELP apexload_fleet_autoscaling_valid_until.
	recGroup := httptest.NewRecorder()
	srv.handlePrometheusMetrics(recGroup, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	bodyGroup := recGroup.Body.String()
	validUntilHeaderIdx := strings.Index(bodyGroup, "# HELP apexload_fleet_autoscaling_valid_until")
	lastFleetSampleIdx := strings.LastIndex(bodyGroup, "apexload_fleet_autoscaling{")
	if validUntilHeaderIdx < 0 || lastFleetSampleIdx > validUntilHeaderIdx {
		t.Fatalf("apexload_fleet_autoscaling samples must not interleave after valid_until header:\n%s", bodyGroup)
	}

	// Medium #4 + Low #2: hasDueUnboundQueuedRun ignores QUEUED drafts, SHAKEOUT_REVIEW, nil ScheduledStartAt SCHEDULED, and project quota PENDING; matches controller capacity PENDING.
	now := time.Now().UTC()
	srv.runner.mu.Lock()
	srv.runner.tests["draft"] = &ManagedTest{ID: "draft", Status: "QUEUED", executionSlot: 0}
	srv.runner.tests["shakeout"] = &ManagedTest{ID: "shakeout", Status: "SHAKEOUT_REVIEW", executionSlot: 0}
	srv.runner.tests["sched-nil"] = &ManagedTest{ID: "sched-nil", Status: "SCHEDULED", executionSlot: 0}
	srv.runner.tests["proj-pend"] = &ManagedTest{ID: "proj-pend", Status: "PENDING", PendingReason: "waiting for project test slot", executionSlot: 0}
	srv.runner.mu.Unlock()
	if srv.hasDueUnboundQueuedRun(now) {
		t.Fatal("draft/shakeout/unscheduled/project-quota waits must not trigger controller capacity demand")
	}
	srv.runner.mu.Lock()
	srv.runner.tests["ctrl-pend"] = &ManagedTest{ID: "ctrl-pend", Status: "PENDING", PendingReason: "waiting for controller capacity", executionSlot: 0}
	srv.runner.mu.Unlock()
	if !srv.hasDueUnboundQueuedRun(now) {
		t.Fatal("controller capacity PENDING wait must trigger controller demand")
	}
	// Low #1: unbound QUEUED/PENDING runs do not report fake execution_slot=0 in API projections, and hasLocalActiveSlotWork detects grantSlot.
	srv.decorateManagedTestsScaleOut(context.Background(), srv.runner.tests["draft"], srv.runner.tests["ctrl-pend"])
	if srv.runner.tests["draft"].ExecutionSlot != nil || srv.runner.tests["ctrl-pend"].ExecutionSlot != nil {
		t.Fatalf("unbound pre-execution runs must omit execution_slot, got draft=%v pending=%v", srv.runner.tests["draft"].ExecutionSlot, srv.runner.tests["ctrl-pend"].ExecutionSlot)
	}
	srv.runner.mu.Lock()
	srv.runner.tests["granted-slot3"] = &ManagedTest{ID: "granted-slot3", Status: "PENDING", executionSlot: 0, grantSlot: 3, placementState: "granted"}
	srv.runner.mu.Unlock()
	if !srv.hasLocalActiveSlotWork(3) {
		t.Fatal("hasLocalActiveSlotWork(3) must detect pending granted test on grantSlot=3")
	}
	srv.runner.mu.Lock()
	delete(srv.runner.tests, "granted-slot3")
	srv.runner.mu.Unlock()

	// Round 2 High #2: hysteresis-band saturation (score 0.68 in (0.65, 0.75) with State="saturated") + queued demand scales out!
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 1}
	fakeStore.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "saturated", LoadScoreMilli: 680, StartedAt: now},
		{ID: "ctrl-sb-a/uuidA", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(time.Second)},
	}
	fakeStore.mu.Unlock()
	srv.setCachedScaleOutState(fakeStore.scaleState)
	stHyst, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil || stHyst.DesiredSlots != 2 {
		t.Fatalf("expected hysteresis saturated slot + controller capacity queue to scale out 1->2, got (%+v, %v)", stHyst, err)
	}
	srv.runner.mu.Lock()
	delete(srv.runner.tests, "ctrl-pend")
	srv.runner.mu.Unlock()

	// Round 2 High #1: Terminating K8s pod after heartbeat stop must NOT cascade retire remaining healthy standby (standbys=1 -> required=2).
	prevStandbys := srv.scaleOutStandbys
	srv.scaleOutStandbys = 1
	fakeStore.mu.Lock()
	fakeStore.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-sb-a/uuidA", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(time.Second)},
	}
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 1, RetiringInstanceID: "ctrl-sb-b/uuidB"}
	fakeStore.mu.Unlock()
	srv.setCachedScaleOutState(fakeStore.scaleState)
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0-pod", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: false, Terminating: true},
	}
	kube.mu.Unlock()
	stTerm, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(500*time.Millisecond))
	srv.scaleOutStandbys = prevStandbys
	if err != nil || stTerm.RetiringInstanceID != "" || stTerm.HeldDesiredReplicas != 0 {
		t.Fatalf("terminating retiring pod with stopped heartbeat must clear RetiringInstanceID without retiring ctrl-sb-a, got (%+v, %v)", stTerm, err)
	}

	// High #3: pod-name prefix match & fail-closed on missing pod & 1-by-1 step-down.
	srv.controllerID = "ctrl-0-pod/uuid0"
	fakeStore.mu.Lock()
	fakeStore.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0-pod/uuid0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-sb-a/uuidA", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb-b/uuidB", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(2 * time.Second)},
	}
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 1, RetiringInstanceID: "ctrl-sb-b/uuidB"}
	fakeStore.mu.Unlock()
	// Live heartbeat present in instances, pod not listed in Kube -> must fail closed (ready=false)!
	kube.mu.Lock()
	kube.pods = []KubePodRef{{Name: "ctrl-0-pod", Phase: "Running", Ready: true}}
	kube.mu.Unlock()
	if srv.retiringPodReadyToTerminateQ2("ctrl-sb-b/uuidB", fakeStore.liveControllers, kube.pods, true, nil) {
		t.Fatal("retiringPodReadyToTerminateQ2 must fail closed when live instance has no matched pod yet")
	}
	// Pod name prefix matches "ctrl-sb-b/uuidB" -> once Ready=false, Q2 returns true and steps down 1 by 1 (3 -> 2).
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0-pod", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: false, Annotations: map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}},
	}
	kube.mu.Unlock()
	if !srv.retiringPodReadyToTerminateQ2("ctrl-sb-b/uuidB", fakeStore.liveControllers, kube.pods, true, nil) {
		t.Fatal("expected pod-name prefix match ctrl-sb-b for ctrl-sb-b/uuidB with Ready=false to pass Q2")
	}
	stQ2, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil || stQ2.HeldDesiredReplicas != 2 {
		t.Fatalf("expected 1-by-1 step down HeldDesiredReplicas=2, got %+v err=%v", stQ2, err)
	}

	// Medium #1: lowering max_slots closes all >= maxSlots immediately, prunes clean ManualDrainSlots >= maxSlots, and allows out-of-order draining to pop cleanly.
	cs := srv.runner.GetSystemSettings()
	cs.ControllerScaling.MaxSlots = 1
	if _, err := srv.runner.UpdateSystemSettings(cs); err != nil {
		t.Fatalf("UpdateSystemSettings(MaxSlots=1): %v", err)
	}
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{
		DesiredSlots:     4,
		DrainingSlots:    []int{1, 3},
		RetiredSlots:     []int{2},
		ManualDrainSlots: []int{2},
	}
	fakeStore.slotEmptiness = map[int]storage.WorkerSlotEmptiness{
		1: {Slot: 1, ActiveTests: 0, LiveLease: false}, // lower slot finishes first
		2: {Slot: 2, ActiveTests: 0, LiveLease: false},
		3: {Slot: 3, ActiveTests: 1, LiveLease: true}, // top slot still draining
	}
	_ = slot3
	fakeStore.mu.Unlock()
	srv.setCachedScaleOutState(fakeStore.scaleState)
	// Round 2/3 Medium #1 & Low #1: allow manual resume for stale ManualDrainSlots >= maxSlots while preserving RetiredSlots/DrainingSlots >= maxSlots.
	recResumeAbove := httptest.NewRecorder()
	srv.mux.ServeHTTP(recResumeAbove, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/2/resume", nil))
	if recResumeAbove.Code != http.StatusOK {
		t.Fatalf("resume stale ManualDrainSlots=2 >= maxSlots=1 status = %d body=%s", recResumeAbove.Code, recResumeAbove.Body.String())
	}
	if !slicesContainAll(fakeStore.scaleState.RetiredSlots, 2) || len(fakeStore.scaleState.ManualDrainSlots) != 0 {
		t.Fatalf("resume >= maxSlots must preserve RetiredSlots=[2] and clear ManualDrainSlots, got %+v", fakeStore.scaleState)
	}
	// Re-seed ManualDrainSlots=[2] and verify automatic pruning once slot 2 is clean/leased-released and slot 3 finishes.
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{
		DesiredSlots:     4,
		DrainingSlots:    []int{1, 2, 3},
		ManualDrainSlots: []int{2},
	}
	fakeStore.mu.Unlock()
	srv.setCachedScaleOutState(fakeStore.scaleState)
	if srv.isSlotOpenForPlacement(1) || srv.isSlotOpenForPlacement(2) || srv.isControllerSlotContentionAllowed(1) {
		t.Fatal("slots >= lowered max_slots must immediately close for placement and contention")
	}
	stPop1, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Second))
	if err != nil || stPop1.DesiredSlots != 4 || !slicesContainAll(stPop1.RetiredSlots, 1, 2) || len(stPop1.ManualDrainSlots) != 0 {
		t.Fatalf("out-of-order completion while slot 3 busy = (%+v, %v)", stPop1, err)
	}
	fakeStore.mu.Lock()
	fakeStore.slotEmptiness[3] = storage.WorkerSlotEmptiness{Slot: 3, ActiveTests: 0, LiveLease: false}
	fakeStore.mu.Unlock()
	stPop2, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(2*time.Second))
	if err != nil || stPop2.DesiredSlots != 1 || len(stPop2.RetiredSlots) != 0 {
		t.Fatalf("expected full top-down pop DesiredSlots=1 RetiredSlots=[] after slot 3 empties, got %+v err=%v", stPop2, err)
	}
}

func slicesContainAll(haystack []int, needles ...int) bool {
	for _, n := range needles {
		found := false
		for _, v := range haystack {
			if v == n {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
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

func TestWP4ManualDrainRetiresInFixedAndAutoscalingModes(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-manual-drain.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	now := time.Now().UTC()
	slot0, slot1 := 0, 1
	// Case A: Fixed mode (ScaleOutAutoscaling=false) manual drain -> holds while busy, retires once empty, worker releases lease, resume clears.
	fakeFixed := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.DefaultControllerScaleState(),
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, ActiveTests: 1, LiveLease: true},
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 100, StartedAt: now.Add(time.Second)},
		},
	}
	primaryFixed := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeFixed,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   false,
		ScaleOutMaxSlots:      2,
	})
	primaryFixed.controllerID = "ctrl-0"

	recDrain := httptest.NewRecorder()
	primaryFixed.mux.ServeHTTP(recDrain, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/drain", nil))
	if recDrain.Code != http.StatusOK {
		t.Fatalf("fixed drain slot 1 status = %d body=%s", recDrain.Code, recDrain.Body.String())
	}
	st, err := primaryFixed.evaluateScaleOutOnce(context.Background(), now)
	if err != nil || slices.Contains(st.RetiredSlots, 1) || !slices.Contains(st.ManualDrainSlots, 1) {
		t.Fatalf("busy fixed slot 1 must remain in ManualDrainSlots and not retire yet: %+v err=%v", st, err)
	}

	fakeFixed.mu.Lock()
	fakeFixed.slotEmptiness[1] = storage.WorkerSlotEmptiness{Slot: 1, ActiveTests: 0, LiveLease: true}
	fakeFixed.mu.Unlock()
	st, err = primaryFixed.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil || !slices.Contains(st.RetiredSlots, 1) || !slices.Contains(st.ManualDrainSlots, 1) {
		t.Fatalf("empty fixed slot 1 must advance to RetiredSlots while preserving ManualDrainSlots: %+v err=%v", st, err)
	}

	// Verify worker sees RetiredSlots=[1] via sync and releases slot 1 once local work is empty.
	workerLeader := newExecutionLeadership(baseStore, "ctrl-1")
	workerLeader.mu.Lock()
	workerLeader.setTargetSlotLocked(1)
	workerLeader.leader.Store(true)
	workerLeader.durableGeneration = 1
	workerLeader.leaseOwnerID = "ctrl-1/nonce/1"
	workerLeader.localLeaseDeadline = time.Now().Add(20 * time.Second)
	workerLeader.mu.Unlock()
	workerSrv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeFixed,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   false,
		ScaleOutMaxSlots:      2,
	})
	workerSrv.controllerID = "ctrl-1"
	workerSrv.leadership = workerLeader
	workerSrv.runner.leadership = workerLeader
	syncBody, _ := json.Marshal(map[string]any{"scale_state": st})
	recSync := httptest.NewRecorder()
	workerSrv.handleInternalSyncScaleState(recSync, httptest.NewRequest(http.MethodPost, "/internal/v1/commands/sync-scale-state", bytes.NewReader(syncBody)))
	if recSync.Code != http.StatusOK {
		t.Fatalf("worker sync-scale-state status = %d", recSync.Code)
	}
	if workerLeader.IsLeader() {
		t.Fatal("expected worker on retired slot 1 to release its lease once empty")
	}

	// Resume slot 1 in fixed mode clears both ManualDrainSlots and RetiredSlots.
	recResume := httptest.NewRecorder()
	primaryFixed.mux.ServeHTTP(recResume, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/resume", nil))
	if recResume.Code != http.StatusOK {
		t.Fatalf("fixed resume slot 1 status = %d body=%s", recResume.Code, recResume.Body.String())
	}
	if len(fakeFixed.scaleState.ManualDrainSlots) != 0 || len(fakeFixed.scaleState.RetiredSlots) != 0 {
		t.Fatalf("expected fixed resume to clear ManualDrainSlots and RetiredSlots, got %+v", fakeFixed.scaleState)
	}

	// Case B: Autoscaling mode (ScaleOutAutoscaling=true) manual drain on DesiredSlots=2:
	// holds standby while ActiveTests > 0, then retires slot 1, pops DesiredSlots 2->1, sets RetiringInstanceID,
	// and preserves ManualDrainSlots=[1] until admin calls /resume.
	fakeAuto := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.ControllerScaleState{DesiredSlots: 2},
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, ActiveTests: 1, LiveLease: true},
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 900, StartedAt: now},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 100, StartedAt: now.Add(time.Second)},
			{ID: "ctrl-sb", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(2 * time.Second)},
		},
	}
	// Retiring a standby under autoscaling needs a pod client (SO-46).
	autoKube := &wp4FakeKubeRestarter{pods: []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-1", Phase: "Running", Ready: true},
		{Name: "ctrl-sb", Phase: "Running", Ready: true},
	}}
	primaryAuto := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeAuto,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      2,
		ScaleOutStandbys:      1,
		KubeRestarter:         autoKube,
		K8sRestart:            K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	primaryAuto.controllerID = "ctrl-0"
	cs := primaryAuto.runner.GetSystemSettings()
	cs.ControllerScaling.ScaleOutCooldownSeconds = 0
	cs.ControllerScaling.ScaleInCooldownSeconds = 0
	if _, err := primaryAuto.runner.UpdateSystemSettings(cs); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	recAutoDrain := httptest.NewRecorder()
	primaryAuto.mux.ServeHTTP(recAutoDrain, httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/1/drain", nil))
	if recAutoDrain.Code != http.StatusOK {
		t.Fatalf("auto drain slot 1 status = %d", recAutoDrain.Code)
	}
	stAuto, err := primaryAuto.evaluateScaleOutOnce(context.Background(), now)
	if err != nil || stAuto.DesiredSlots != 2 || stAuto.RetiringInstanceID != "" {
		t.Fatalf("manual drain while active must hold DesiredSlots=2 and retire no standby: %+v err=%v", stAuto, err)
	}

	fakeAuto.mu.Lock()
	fakeAuto.slotEmptiness[1] = storage.WorkerSlotEmptiness{Slot: 1, ActiveTests: 0, LiveLease: false}
	fakeAuto.liveControllers = []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 900, StartedAt: now},
		{ID: "ctrl-1", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb", State: "standby", LoadScoreMilli: 10, StartedAt: now.Add(2 * time.Second)},
	}
	fakeAuto.mu.Unlock()
	stAuto, err = primaryAuto.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil || stAuto.DesiredSlots != 1 || !slices.Contains(stAuto.ManualDrainSlots, 1) || stAuto.RetiringInstanceID == "" {
		t.Fatalf("empty manual drain in autoscaling mode must pop DesiredSlots=1, keep ManualDrainSlots=[1], and set RetiringInstanceID, got %+v err=%v", stAuto, err)
	}
	// Even with high load on slot 0, slot 1 stays blocked by ManualDrainSlots until /resume!
	stAuto2, err := primaryAuto.evaluateScaleOutOnce(context.Background(), now.Add(10*time.Second))
	if err != nil || stAuto2.DesiredSlots != 1 {
		t.Fatalf("autoscaler must not reopen manually drained slot 1 before resume: %+v err=%v", stAuto2, err)
	}
}

func TestWP4HasPendingControllerCapacityTestDetectsPinnedAndUnbound(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "wp4-pending-wake.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	srv := NewServer(ServerConfig{Addr: "127.0.0.1:0", Store: baseStore, ScaleOutEnabled: true})
	srv.runner.mu.Lock()
	srv.runner.tests["proj-only"] = &ManagedTest{ID: "proj-only", Status: "PENDING", PendingReason: "waiting for project test slot"}
	srv.runner.mu.Unlock()
	if srv.hasPendingControllerCapacityTest() {
		t.Fatal("project test slot wait must not match hasPendingControllerCapacityTest")
	}

	srv.runner.mu.Lock()
	srv.runner.tests["pinned-cap"] = &ManagedTest{ID: "pinned-cap", Status: "PENDING", PendingReason: "waiting for controller capacity", executionSlot: 1, grantSlot: 1, placementState: "bound"}
	srv.runner.mu.Unlock()
	if !srv.hasPendingControllerCapacityTest() {
		t.Fatal("pinned slot PENDING wait must match hasPendingControllerCapacityTest")
	}

	srv.runner.mu.Lock()
	delete(srv.runner.tests, "pinned-cap")
	srv.runner.tests["unbound-cap"] = &ManagedTest{ID: "unbound-cap", Status: "PENDING", PendingReason: "waiting for controller capacity", executionSlot: 0}
	srv.runner.mu.Unlock()
	if !srv.hasPendingControllerCapacityTest() {
		t.Fatal("unbound PENDING wait must match hasPendingControllerCapacityTest")
	}
}
