package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestR6SO11DrainingWorkerRestartAllowsOrphanContention(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so11.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: store,
		scaleState: storage.ControllerScaleState{
			DesiredSlots:     2,
			DrainingSlots:    []int{1},
			ManualDrainSlots: []int{2},
			RetiredSlots:     []int{3},
		},
		slotEmptiness: map[int]storage.WorkerSlotEmptiness{
			1: {Slot: 1, LiveLease: false, ActiveTests: 1},
			2: {Slot: 2, LiveLease: false, PendingGrants: 1},
			3: {Slot: 3, LiveLease: false, PendingArchives: 1},
			4: {Slot: 4, LiveLease: false, OpenLiveTables: 1},
		},
	}
	srv := NewServer(ServerConfig{
		Store:               fakeStore,
		ScaleOutEnabled:     true,
		ScaleOutAutoscaling: true,
		ScaleOutMaxSlots:    4,
	})
	srv.setCachedScaleOutState(fakeStore.scaleState)

	for _, slot := range []int{1, 2, 3, 4} {
		if !srv.isControllerSlotContentionAllowed(slot) {
			t.Fatalf("expected orphaned draining/retired/above-max slot %d to allow contention for recovery (SO-11)", slot)
		}
	}

	// Empty slot in manual drain remains closed to contention.
	fakeStore.mu.Lock()
	fakeStore.slotEmptiness[2] = storage.WorkerSlotEmptiness{Slot: 2, LiveLease: false}
	fakeStore.mu.Unlock()
	srv.orphanRecoveryCacheMu.Lock()
	srv.orphanRecoveryCache = nil
	srv.orphanRecoveryCacheMu.Unlock()
	if srv.isControllerSlotContentionAllowed(2) {
		t.Fatal("expected clean manually drained slot 2 with zero work to refuse contention")
	}
}

func TestR6SO13RollingUpdateAndEvictedPodsSuppressRetire(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so13.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	now := time.Now().UTC()
	slot0 := 0
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.ControllerScaleState{DesiredSlots: 1},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
			{ID: "ctrl-sb-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(time.Second)},
			{ID: "ctrl-sb-b", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second)},
		},
	}
	kube := &wp4FakeKubeRestarter{}
	srv := NewServer(ServerConfig{
		Store:               fakeStore,
		ScaleOutEnabled:     true,
		ScaleOutAutoscaling: true,
		ScaleOutMaxSlots:    4,
		ScaleOutStandbys:    1,
		KubeRestarter:       kube,
		K8sRestart:          K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(nil, "ctrl-0")
	srv.leadership.leader.Store(true)
	defer srv.leadership.relinquish()
	srv.runner.leadership = srv.leadership

	// Two ReplicaSets active -> rolling update surge must not mark ctrl-sb-b retiring,
	// and Failed/Succeeded evicted pods must be ignored.
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-old"},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-old"},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-new"},
		{Name: "ctrl-evicted", Phase: "Failed", Ready: false, OwnerReplicaSetUID: "rs-old"},
		{Name: "ctrl-done", Phase: "Succeeded", Ready: false, OwnerReplicaSetUID: "rs-old"},
	}
	kube.mu.Unlock()

	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", err)
	}
	if st.RetiringInstanceID != "" {
		t.Fatalf("expected RetiringInstanceID empty during 2-ReplicaSet rolling update, got %q", st.RetiringInstanceID)
	}
	if st.HeldDesiredReplicas < 3 {
		t.Fatalf("expected HeldDesiredReplicas >= 3 during rolling update, got %d", st.HeldDesiredReplicas)
	}
}

func TestR6SO46PodDeletionCostReadbackOtherNotReadyAndStartupClear(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so46.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	// Startup ListPods failure must NOT lock out retry; nil Annotations on readback fails verification;
	// startup annotation presence clears cleanly once ListPods recovers.
	kube := &r6FlakyKubeRestarter{
		listErr: errors.New("temporary apiserver timeout"),
		pods: []KubePodRef{
			{
				Name:  "apexload-controller-abc",
				Phase: "Running",
				Ready: true,
			},
		},
	}
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		KubeRestarter:         kube,
		K8sRestart:            K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	t.Setenv("APEXLOAD_POD_NAME", "apexload-controller-abc")

	// Startup ListPods failure leaves retiringPodCostInitChecked=false so the next pass retries.
	srv.reconcileRetiringPodDeletionCost(context.Background(), false)
	srv.retiringPodCostMu.Lock()
	initChecked := srv.retiringPodCostInitChecked
	srv.retiringPodCostMu.Unlock()
	if initChecked {
		t.Fatal("expected retiringPodCostInitChecked=false after failed startup ListPods")
	}

	kube.mu.Lock()
	kube.listErr = nil
	kube.pods[0].Annotations = map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}
	kube.mu.Unlock()

	// Startup stale annotation when !retiring must trigger a clear patch once ListPods succeeds.
	srv.reconcileRetiringPodDeletionCost(context.Background(), false)
	kube.mu.Lock()
	clearCount := len(kube.patches)
	kube.pods[0].Annotations = nil // simulate nil annotation map on pod readback
	kube.mu.Unlock()
	if clearCount != 1 {
		t.Fatalf("expected startup clear patch for stale pod-deletion-cost, got %d patches", clearCount)
	}

	// Patch while pod.Annotations == nil on readback must NOT cache retiringPodCostPatched=true.
	srv.reconcileRetiringPodDeletionCost(context.Background(), true)
	srv.retiringPodCostMu.Lock()
	cachedPatched := srv.retiringPodCostPatched
	srv.retiringPodCostMu.Unlock()
	if cachedPatched {
		t.Fatal("expected retiringPodCostPatched=false when pod.Annotations is nil on readback")
	}

	// Reflect annotation in readback and retry -> succeeds and caches retiringPodCostPatched=true.
	kube.mu.Lock()
	kube.pods[0].Annotations = map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}
	kube.mu.Unlock()
	srv.reconcileRetiringPodDeletionCost(context.Background(), true)
	srv.retiringPodCostMu.Lock()
	cachedPatched = srv.retiringPodCostPatched
	srv.retiringPodCostMu.Unlock()
	if !cachedPatched {
		t.Fatal("expected retiringPodCostPatched=true after ListPods readback confirmation")
	}

	// Q2 gate checks: must fail if annotation missing, or if another non-terminating pod is !Ready.
	instances := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", State: "accepting"},
		{ID: "ctrl-sb-a", State: "standby"},
		{ID: "ctrl-sb-b/u1", State: "retiring"},
	}
	// Missing annotation on ctrl-sb-b -> false.
	if srv.retiringPodReadyToTerminateQ2("ctrl-sb-b/u1", instances, []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: false},
	}, true, nil) {
		t.Fatal("Q2 must fail when retiring pod lacks pod-deletion-cost annotation")
	}
	// Other pod ctrl-sb-a !Ready -> false.
	if srv.retiringPodReadyToTerminateQ2("ctrl-sb-b/u1", instances, []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: false},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: false, Annotations: map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}},
	}, true, nil) {
		t.Fatal("Q2 must fail when another non-retiring pod is !Ready")
	}
	// Other pod Ready, retiring pod !Ready + annotation present, plus Failed evicted pod -> true.
	if !srv.retiringPodReadyToTerminateQ2("ctrl-sb-b/u1", instances, []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-old", Phase: "Failed", Ready: false},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: false, Annotations: map[string]string{podDeletionCostAnnotationKey: podDeletionCostRetiringValue}},
	}, true, nil) {
		t.Fatal("Q2 should pass once retiring pod has pod-deletion-cost and all other active pods are Ready")
	}
}

type r6SlotAndScaleStore struct {
	*multiSlotMemoryLeaseStore
	mu         sync.Mutex
	scaleState storage.ControllerScaleState
}

func (s *r6SlotAndScaleStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scaleState, nil
}

func (s *r6SlotAndScaleStore) SaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, state storage.ControllerScaleState) (bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	return true, state, nil
}

func (s *r6SlotAndScaleStore) CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(_ context.Context, _ string, _ uint64, expectedVersion int64, state storage.ControllerScaleState) (bool, bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scaleState.Revision != expectedVersion {
		return true, false, s.scaleState, nil
	}
	state.Revision = s.scaleState.Revision + 1
	s.scaleState = state
	return true, true, state, nil
}

func TestR6SO47AndSO48LeaseCrossCheckAndHeartbeatDropCache(t *testing.T) {
	base := newMultiSlotMemoryLeaseStore(t, "r6-so47-48.db")
	store := &r6SlotAndScaleStore{
		multiSlotMemoryLeaseStore: base,
		scaleState:                storage.DefaultControllerScaleState(),
	}
	now := time.Now().UTC()
	slot0 := 0
	slot1 := 1

	ok0, _, err := store.TryAcquireSchedulerLeaseTerm(storage.ExecutionLeaseName, "ctrl-0/a1b2c3d0/1", now, time.Minute)
	if err != nil || !ok0 {
		t.Fatalf("acquire slot 0: %v", err)
	}
	ok1, _, err := store.TryAcquireSchedulerLeaseTerm("controller-execution-slot-1", "ctrl-sb-won/a1b2c3d4/1", now, time.Minute)
	if err != nil || !ok1 {
		t.Fatalf("acquire slot 1: %v", err)
	}

	// Upsert live registry with high load on slot 1, and ctrl-sb-won STILL showing ExecutionSlot:nil (stale 20s row).
	_, _ = store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:             "ctrl-0",
		ProcessNonce:   "n0",
		ExecutionSlot:  &slot0,
		State:          "saturated",
		LoadScoreMilli: 920,
		StartedAt:      now,
	}, time.Minute)
	_, _ = store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:             "ctrl-sb-won",
		ProcessNonce:   "n1",
		ExecutionSlot:  nil, // stale heartbeat before slot promotion reflected
		State:          "standby",
		LoadScoreMilli: 920,
		StartedAt:      now.Add(2 * time.Second),
	}, time.Minute)
	_, _ = store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID:             "ctrl-sb-idle",
		ProcessNonce:   "n2",
		State:          "standby",
		LoadScoreMilli: 10,
		StartedAt:      now.Add(time.Second),
	}, time.Minute)

	// SO-47: selectRetiringStandbyCandidate skips ctrl-sb-won because durable slot 1 lease is held by ctrl-sb-won.
	live, _ := store.ListLiveControllerInstancesContext(context.Background())
	// Release manual slot-0 lease so srv.leadership.tick() acquires the real primary lease term.
	_ = store.ReleaseSchedulerLease(storage.ExecutionLeaseName, "ctrl-0/a1b2c3d0/1")
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(store, "ctrl-0")
	srv.leadership.setSlotContendFilter(srv.isControllerSlotContentionAllowed)
	srv.leadership.tick()
	if !srv.leadership.IsLeader() {
		t.Fatal("srv.leadership.tick() did not acquire slot 0 primary lease")
	}
	defer srv.leadership.relinquish()
	srv.runner.leadership = srv.leadership
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.ScaleOutCooldownSeconds = 0
	settings.ControllerScaling.ScaleInCooldownSeconds = 0
	_, _ = srv.runner.UpdateSystemSettings(settings)

	_, slotHolders := srv.listLiveExecutionSlotLeaseOwners(context.Background(), 4)
	if got := selectRetiringStandbyCandidate(live, "ctrl-0", slotHolders); got == "ctrl-sb-won" {
		t.Fatalf("selectRetiringStandbyCandidate chose active lease holder %q (SO-47)", got)
	}

	// SO-48: Seed slot 1 cached record with high load, then delete its controller_instances row
	// (simulating missed heartbeat under DB pool saturation while slot 1 durable lease stays live).
	srv.rememberSlotInstanceRecord(slot1, storage.ControllerInstanceRecord{
		ID:             "ctrl-sb-won",
		ExecutionSlot:  &slot1,
		State:          "saturated",
		LoadScoreMilli: 920,
	})
	_ = store.DeleteControllerInstanceContext(context.Background(), "ctrl-sb-won", "n1")
	pTerm, termErr := srv.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", termErr)
	}
	if held, _, sErr := store.SaveControllerScaleStateIfPrimaryLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.ControllerScaleState{DesiredSlots: 2}); sErr != nil || !held {
		t.Fatalf("seed DesiredSlots=2: held=%v err=%v", held, sErr)
	}

	_, _ = srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Second))
	st2, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce with cached slot record: %v", err)
	}
	if st2.DesiredSlots != 3 {
		t.Fatalf("expected DesiredSlots=3 using cached saturated slot 1 record across missed heartbeat (SO-48), got %+v", st2)
	}
}

func TestR6SO49MaxSlotsClampingAndSettingsRejection(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so49.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	srv := NewServer(ServerConfig{
		Store:            store,
		ScaleOutEnabled:  true,
		ScaleOutMaxSlots: 3,
	})
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.MaxSlots = 8
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	if got := srv.effectiveMaxSlots(); got != 3 {
		t.Fatalf("effectiveMaxSlots() = %d, want clamped to deployed 3", got)
	}
	if got := srv.runner.effectiveScaleOutMaxSlots(); got != 3 {
		t.Fatalf("effectiveScaleOutMaxSlots() = %d, want clamped to deployed 3", got)
	}

	// HTTP PUT /api/v1/system/settings must reject MaxSlots > ScaleOutMaxSlots.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil)
	getRec := httptest.NewRecorder()
	srv.handleGetSystemSettings(getRec, getReq)
	etag := getRec.Header().Get("ETag")

	body, _ := json.Marshal(map[string]any{
		"controller_scaling": map[string]any{
			"max_slots":                          6,
			"placement_threshold":                0.75,
			"scale_out_threshold":                0.80,
			"release_hysteresis":                 0.10,
			"max_active_metric_streams_per_slot": 64,
			"max_hosted_sessions_per_slot":       32,
			"scale_out_cooldown_seconds":         60,
			"scale_in_cooldown_seconds":          300,
		},
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader(body))
	putReq.Header.Set("If-Match", etag)
	putRec := httptest.NewRecorder()
	srv.handleUpdateSystemSettings(putRec, putReq)
	if putRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /api/v1/system/settings with max_slots=6 (> deployed 3) = %d %s, want 400", putRec.Code, putRec.Body.String())
	}
}

type r6CASSpyStore struct {
	*wp4ScaleOutFakeStore
	onFirstCompare func()
	casInjected    bool
}

func (s *r6CASSpyStore) CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx context.Context, ownerID string, gen uint64, expectedVersion int64, state storage.ControllerScaleState) (bool, bool, storage.ControllerScaleState, error) {
	s.mu.Lock()
	if !s.casInjected && s.onFirstCompare != nil {
		s.casInjected = true
		cb := s.onFirstCompare
		s.mu.Unlock()
		cb()
	} else {
		s.mu.Unlock()
	}
	return s.wp4ScaleOutFakeStore.CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx, ownerID, gen, expectedVersion, state)
}

func TestR6SO50AndSection5CooldownRefusalFailoverAndCPU(t *testing.T) {
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so50.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()

	now := time.Now().UTC()
	slot0 := 0
	slot1 := 1
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState: storage.ControllerScaleState{
			DesiredSlots: 2,
			Revision:     1,
		},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 860, StartedAt: now},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 860, StartedAt: now},
		},
	}
	// Inject concurrent ManualDrainSlots=[1] right before evaluateScaleOutOnce commits.
	spyStore := &r6CASSpyStore{
		wp4ScaleOutFakeStore: fakeStore,
		onFirstCompare: func() {
			fakeStore.mu.Lock()
			defer fakeStore.mu.Unlock()
			fakeStore.scaleState.ManualDrainSlots = []int{1}
			fakeStore.scaleState.RetiredSlots = []int{1}
			fakeStore.scaleState.Revision++
		},
	}

	srv := NewServer(ServerConfig{
		Store:                 spyStore,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	srv.controllerID = "ctrl-0"

	// Non-zero cooldown test (Section 5).
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.ScaleOutCooldownSeconds = 60
	settings.ControllerScaling.ScaleInCooldownSeconds = 300
	_, _ = srv.runner.UpdateSystemSettings(settings)

	// Two sustained high-load ticks with concurrent manual drain injection -> CAS retry preserves ManualDrainSlots=[1]!
	_, _ = srv.evaluateScaleOutOnce(context.Background(), now)
	st, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce CAS retry: %v", err)
	}
	if !slices.Contains(st.ManualDrainSlots, 1) {
		t.Fatalf("mid-tick manual drain on slot 1 was lost (SO-50): %+v", st)
	}
	if st.DesiredSlots != 3 {
		t.Fatalf("expected DesiredSlots=3 on initial scale-out, got %+v", st)
	}

	// Within 60s ScaleOutCooldownSeconds -> high load MUST NOT scale out to 4 immediately!
	fakeStore.mu.Lock()
	fakeStore.liveControllers = append(fakeStore.liveControllers, storage.ControllerInstanceRecord{
		ID: "ctrl-2", ExecutionSlot: intPtr(2), State: "accepting", LoadScoreMilli: 900, StartedAt: now,
	})
	fakeStore.mu.Unlock()
	_, _ = srv.evaluateScaleOutOnce(context.Background(), now.Add(10*time.Second))
	stCooldown, _ := srv.evaluateScaleOutOnce(context.Background(), now.Add(20*time.Second))
	if stCooldown.DesiredSlots != 3 {
		t.Fatalf("expected ScaleOutCooldownSeconds=60 to block scale-out to 4 at +20s, got %+v", stCooldown)
	}

	// Session-refusal trigger after cooldown elapses scales out to 4 (only PlacementThreshold=0.75 needed).
	fakeStore.mu.Lock()
	for i := range fakeStore.liveControllers {
		fakeStore.liveControllers[i].LoadScoreMilli = 760
	}
	fakeStore.mu.Unlock()
	srv.recordSessionLoadRefusal(context.Background())
	srv.scaleOutDemandMu.Lock()
	if srv.scaleOutSessionRefusalAt.IsZero() {
		srv.scaleOutDemandMu.Unlock()
		t.Fatal("recordSessionLoadRefusal did not record scaleOutSessionRefusalAt")
	}
	srv.scaleOutSessionRefusalAt = now.Add(74 * time.Second)
	srv.scaleOutDemandMu.Unlock()
	stRefusal, _ := srv.evaluateScaleOutOnce(context.Background(), now.Add(75*time.Second))
	if stRefusal.DesiredSlots != 4 {
		t.Fatalf("expected session refusal to scale out DesiredSlots=4 after cooldown, got %+v", stRefusal)
	}

	// New primary continues from durable stored scale state.
	standbyPrimary := NewServer(ServerConfig{
		Store:                 fakeStore,
		HAExecutionLeadership: false,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	standbyPrimary.controllerID = "ctrl-new-primary"
	continued, contErr := standbyPrimary.evaluateScaleOutOnce(context.Background(), now.Add(80*time.Second))
	if contErr != nil || continued.DesiredSlots != 4 || !slices.Contains(continued.ManualDrainSlots, 1) {
		t.Fatalf("new primary failed to continue from stored scale state: %+v err=%v", continued, contErr)
	}

	// Manual drain transition in autoscaled mode immediately retires an empty slot.
	fakeStore.mu.Lock()
	fakeStore.scaleState = storage.ControllerScaleState{DesiredSlots: 3}
	fakeStore.slotEmptiness = map[int]storage.WorkerSlotEmptiness{2: {Slot: 2}}
	fakeStore.mu.Unlock()
	drainReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/controllers/slots/2/drain", nil)
	drainReq.SetPathValue("slot", "2")
	drainRec := httptest.NewRecorder()
	standbyPrimary.handleManualSlotDrainTransition(drainRec, drainReq, true)
	if drainRec.Code != http.StatusOK {
		t.Fatalf("manual drain empty slot in autoscaled mode status = %d body=%s", drainRec.Code, drainRec.Body.String())
	}
	fakeStore.mu.Lock()
	retiredNow := slices.Contains(fakeStore.scaleState.RetiredSlots, 2)
	fakeStore.mu.Unlock()
	if !retiredNow {
		t.Fatalf("expected empty slot 2 to enter RetiredSlots immediately in autoscaled mode, got %+v", fakeStore.scaleState)
	}

	// Metrics lifecycle sampler does not mutate heartbeat sampler delta window.
	srv.controllerLoad.mu.Lock()
	srv.controllerLoad.lastSampleAt = time.Time{}
	srv.controllerLoad.mu.Unlock()
	_ = srv.sampleControllerLoad()
	srv.controllerLoad.mu.Lock()
	prevSampleAt := srv.controllerLoad.lastSampleAt
	srv.controllerLoad.mu.Unlock()
	_ = srv.controllerLifecycleStateForMetrics()
	srv.controllerLoad.mu.Lock()
	afterMetricSampleAt := srv.controllerLoad.lastSampleAt
	srv.controllerLoad.mu.Unlock()
	if !afterMetricSampleAt.Equal(prevSampleAt) {
		t.Fatal("controllerLifecycleStateForMetrics must use sampleControllerLoadForMetrics without advancing heartbeat lastSampleAt")
	}

	// K8s loopback suppression low check.
	srvK8s := NewServer(ServerConfig{Addr: ":8080", ScaleOutEnabled: true})
	t.Setenv("APEXLOAD_CONTROLLER_INTERNAL_ADDR", "")
	t.Setenv("APEXLOAD_POD_IP", "")
	t.Setenv("POD_IP", "10.42.0.18")
	t.Setenv("APEXLOAD_K8S_NAMESPACE", "apexload")
	if got := srvK8s.controllerInternalAddress(); got != "10.42.0.18:8080" {
		t.Fatalf("controllerInternalAddress with POD_IP = %q, want 10.42.0.18:8080", got)
	}

	// Real OS/runtime CPU reader smoke check (SO-01).
	cpu1, ok1 := readProcessCPUSeconds()
	if !ok1 || cpu1 < 0 {
		t.Fatalf("readProcessCPUSeconds = (%v, %t), want (>=0, true)", cpu1, ok1)
	}
}

func TestR6SO53ReadinessProbeTimeoutGraceWindow(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so53.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	srv := NewServer(ServerConfig{MaxConcurrent: 2, Addr: ":8080", Store: store})
	srv.staticFS = readinessTestStaticFS()
	// The grace window is a scale-out behavior (plan section 4.7); without
	// scale-out readiness keeps the baseline (TestScaleOutRemSO53...).
	srv.scaleOutEnabled = true
	// The blocking backend holds its run until the run's context ends.
	t.Cleanup(srv.cancelReadinessProbeFlights)

	var block atomicBool
	backend := &r6BlockingInventoryBackend{
		block: &block,
		entries: []GeneratorInventoryEntry{{
			Target:      "generator-0:9090",
			GeneratorID: "generator-0",
			Status:      "connected",
		}},
	}
	srv.runner.setExecutionBackend(backend)
	refreshRuntimeReadinessForTest(t, srv)

	// Warm healthy readiness sample.
	warm := srv.systemReadinessWithin(context.Background(), time.Second)
	if warm.Status == readinessStatusNotReady {
		t.Fatalf("warm readiness = %+v, want Ready/Degraded", warm)
	}
	_ = assertReadinessCheck(t, warm, "generator_rpc", readinessStatusReady)

	// Transient timeout within 15s grace window keeps generator_rpc Ready with cached_grace=true.
	block.Store(true)
	graced := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
	if graced.Status == readinessStatusNotReady {
		t.Fatalf("expected transient probe timeout within grace window to stay Ready/Degraded, got %+v", graced)
	}
	gen := assertReadinessCheck(t, graced, "generator_rpc", readinessStatusReady)
	if gen.Details["cached_grace"] != true {
		t.Fatalf("expected cached_grace=true on graced check, got %#v", gen.Details)
	}

	// Low 3: a canceled readiness scrape must neither evict the cached ready
	// check nor cancel the shared background run it joined; the run is
	// detached from every request.
	srv.readinessCacheMu.Lock()
	runBeforeCancel := srv.readinessProbeFlights["generator_rpc"]
	srv.readinessCacheMu.Unlock()
	if runBeforeCancel == nil {
		t.Fatal("expected a generator_rpc background run in flight")
	}
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	time.AfterFunc(15*time.Millisecond, cancelFn)
	_ = srv.systemReadinessWithin(cancelCtx, time.Second)
	select {
	case <-runBeforeCancel.done:
		t.Fatal("canceling a readiness request ended the shared background run")
	case <-time.After(50 * time.Millisecond):
	}
	srv.readinessCacheMu.Lock()
	runAfterCancel := srv.readinessProbeFlights["generator_rpc"]
	srv.readinessCacheMu.Unlock()
	if runAfterCancel != runBeforeCancel {
		t.Fatal("canceled readiness request replaced the shared background run")
	}
	afterCancel := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
	if afterCancel.Status == readinessStatusNotReady {
		t.Fatalf("canceled probe evicted cached readiness grace: got %+v", afterCancel)
	}
	genAfterCancel := assertReadinessCheck(t, afterCancel, "generator_rpc", readinessStatusReady)
	if genAfterCancel.Details["cached_grace"] != true {
		t.Fatalf("expected cached_grace=true preserved after canceled scrape, got %#v", genAfterCancel.Details)
	}

	// Repeated timeout checks must never fail via select race between results and probeCtx.Done().
	for i := 0; i < 20; i++ {
		again := srv.systemReadinessWithin(context.Background(), 20*time.Millisecond)
		if again.Status == readinessStatusNotReady {
			t.Fatalf("iteration %d: transient probe_timeout failed readiness unexpectedly: %+v", i, again)
		}
	}

	// Expire cached observation beyond readinessProbeGraceWindow -> must fail closed with probe_timeout.
	srv.readinessCacheMu.Lock()
	entry := srv.readinessCachedChecks["generator_rpc"]
	entry.observedAt = time.Now().UTC().Add(-(readinessProbeGraceWindow + time.Second))
	srv.readinessCachedChecks["generator_rpc"] = entry
	srv.readinessCacheMu.Unlock()

	expired := srv.systemReadinessWithin(context.Background(), 30*time.Millisecond)
	if expired.Status != readinessStatusNotReady {
		t.Fatalf("expected expired grace readiness to return NotReady, got %+v", expired)
	}
	genExp := assertReadinessCheck(t, expired, "generator_rpc", readinessStatusNotReady)
	if genExp.Details["reason"] != "probe_timeout" {
		t.Fatalf("expected reason=probe_timeout after grace expiry, got %#v", genExp.Details)
	}
}

func TestR6SO49DeployedMaxSlotsCeilingPreservedAcrossRuntimeUpdate(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "r6-so49.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	srvBoot := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	settings := srvBoot.runner.GetSystemSettings()
	settings.ControllerScaling.MaxSlots = 2
	if _, err := srvBoot.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("seed settings max_slots=2: %v", err)
	}

	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
	})
	if srv.runner.scaleOutMaxSlots != 4 || srv.effectiveMaxSlots() != 2 || srv.runner.effectiveScaleOutMaxSlots() != 2 {
		t.Fatalf("boot caps = (deployed=%d effective=%d runnerEffective=%d), want (4, 2, 2)",
			srv.runner.scaleOutMaxSlots, srv.effectiveMaxSlots(), srv.runner.effectiveScaleOutMaxSlots())
	}

	getRec := httptest.NewRecorder()
	srv.handleGetSystemSettings(getRec, httptest.NewRequest(http.MethodGet, "/api/v1/system/settings", nil))
	var current map[string]any
	_ = json.Unmarshal(getRec.Body.Bytes(), &current)
	rev, _ := current["revision"].(string)

	updatedSettings := srv.runner.GetSystemSettings()
	updatedSettings.ControllerScaling.MaxSlots = 4
	putBody, _ := json.Marshal(updatedSettings)
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/settings", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("If-Match", `"`+rev+`"`)
	putRec := httptest.NewRecorder()
	srv.handleUpdateSystemSettings(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT system settings = %d %s", putRec.Code, putRec.Body.String())
	}
	if srv.effectiveMaxSlots() != 4 || srv.runner.effectiveScaleOutMaxSlots() != 4 || srv.leadership.effectiveMaxSlots() != 4 {
		t.Fatalf("raised max_slots not honored across Server/Runner/Leadership: srv=%d runner=%d leadership=%d",
			srv.effectiveMaxSlots(), srv.runner.effectiveScaleOutMaxSlots(), srv.leadership.effectiveMaxSlots())
	}
}

type r6FlakyKubeRestarter struct {
	mu      sync.Mutex
	listErr error
	pods    []KubePodRef
	patches []map[string]*string
}

func (f *r6FlakyKubeRestarter) DeletePod(context.Context, string, string) error { return nil }
func (f *r6FlakyKubeRestarter) RolloutRestart(context.Context, string, string, string) error {
	return nil
}
func (f *r6FlakyKubeRestarter) PodByIP(context.Context, string, string, string) (KubePodRef, error) {
	return KubePodRef{}, nil
}
func (f *r6FlakyKubeRestarter) ListPods(context.Context, string, string) ([]KubePodRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]KubePodRef, len(f.pods))
	copy(out, f.pods)
	return out, nil
}
func (f *r6FlakyKubeRestarter) ScaleStatefulSet(context.Context, string, string, int) error {
	return nil
}
func (f *r6FlakyKubeRestarter) PatchPodAnnotations(_ context.Context, _ string, _ string, annotations map[string]*string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (a *atomicBool) Load() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.v
}

func (a *atomicBool) Store(v bool) {
	a.mu.Lock()
	a.v = v
	a.mu.Unlock()
}

type r6BlockingInventoryBackend struct {
	block   *atomicBool
	entries []GeneratorInventoryEntry
}

func (*r6BlockingInventoryBackend) Run(*TestRunner, *ManagedTest) {}

func (b *r6BlockingInventoryBackend) SystemInventory(ctx context.Context) []GeneratorInventoryEntry {
	if b.block != nil && b.block.Load() {
		<-ctx.Done()
		return nil
	}
	return append([]GeneratorInventoryEntry(nil), b.entries...)
}

var _ = errors.New
var _ = strings.TrimSpace
