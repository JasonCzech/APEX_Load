package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func remAutoscaleMetricsBody(t *testing.T, srv *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handlePrometheusMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d", rec.Code)
	}
	return rec.Body.String()
}

// SO-12: a transient registry read failure must not drop the primary's
// desired-replicas signal; it serves the last complete observation of the
// same lease term for a bounded window and withholds it afterwards.
func TestRemSO12PrimaryServesLastKnownSignalOnRegistryReadFailure(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "cluster-rem12")
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so12.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer baseStore.Close()
	slot0, slot1 := 0, 1
	fakeStore := &wp4ScaleOutFakeStore{
		SQLiteStore: baseStore,
		scaleState:  storage.ControllerScaleState{DesiredSlots: 2, HeldDesiredReplicas: 4},
		liveControllers: []storage.ControllerInstanceRecord{
			{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting"},
			{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting"},
			{ID: "ctrl-sb", State: "standby"},
			{ID: "ctrl-sb2", State: "standby"},
		},
	}
	leader := newExecutionLeadership(baseStore, "ctrl-0")
	leader.mu.Lock()
	leader.leader.Store(true)
	leader.reconciling.Store(false)
	leader.durableGeneration = 10
	leader.leaseOwnerID = "ctrl-0/nonce/10"
	leader.localLeaseDeadline = time.Now().Add(20 * time.Second)
	leader.mu.Unlock()
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 fakeStore,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = leader
	srv.runner.leadership = leader
	srv.setCachedScaleOutState(fakeStore.scaleState)

	const want = `apexload_controller_autoscaling{fleet="cluster-rem12",signal="desired_replicas"} 4`
	if body := remAutoscaleMetricsBody(t, srv); !strings.Contains(body, want) {
		t.Fatalf("expected %q on a healthy scrape:\n%s", want, body)
	}

	fakeStore.mu.Lock()
	fakeStore.listControllersErr = context.DeadlineExceeded
	fakeStore.mu.Unlock()
	body := remAutoscaleMetricsBody(t, srv)
	if !strings.Contains(body, want) || !strings.Contains(body, `apexload_controller_autoscaling_valid_until{fleet="cluster-rem12"}`) {
		t.Fatalf("one failed registry read must serve the last-known desired_replicas (SO-12), got:\n%s", body)
	}

	// A new lease term never reuses the previous term's observation.
	leader.mu.Lock()
	leader.durableGeneration = 11
	leader.mu.Unlock()
	if body := remAutoscaleMetricsBody(t, srv); strings.Contains(body, `apexload_controller_autoscaling{`) {
		t.Fatalf("a different lease generation must not serve the stale observation:\n%s", body)
	}
	leader.mu.Lock()
	leader.durableGeneration = 10
	leader.mu.Unlock()

	// Past the staleness bound the series disappears, so the ScaledObject
	// query errors and the HPA holds instead of scaling.
	srv.lastControllerAutoscalingSignalMu.Lock()
	srv.lastControllerAutoscalingSignal.observedAt = time.Now().Add(-controllerAutoscalingSignalMaxStaleness - time.Second)
	srv.lastControllerAutoscalingSignalMu.Unlock()
	if body := remAutoscaleMetricsBody(t, srv); strings.Contains(body, `apexload_controller_autoscaling{`) {
		t.Fatalf("an observation older than the staleness bound must be withheld:\n%s", body)
	}

	// A cold scale-state cache whose refresh fails also serves last-known
	// rather than computing from an all-zero default state.
	fakeStore.mu.Lock()
	fakeStore.listControllersErr = nil
	fakeStore.mu.Unlock()
	if body := remAutoscaleMetricsBody(t, srv); !strings.Contains(body, want) {
		t.Fatalf("expected recovery to a fresh observation:\n%s", body)
	}
	srv.scaleOutStateMu.Lock()
	srv.scaleOutStateLoaded = false
	srv.scaleOutStateMu.Unlock()
	failing := &remFailingScaleStateStore{wp4ScaleOutFakeStore: fakeStore}
	srv.store = failing
	if body := remAutoscaleMetricsBody(t, srv); !strings.Contains(body, want) {
		t.Fatalf("a failed cold scale-state read must serve last-known, not a default-state value (SO-12):\n%s", body)
	}
}

type remFailingScaleStateStore struct {
	*wp4ScaleOutFakeStore
}

func (s *remFailingScaleStateStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	return storage.ControllerScaleState{}, errors.New("database is locked")
}

// SO-46: with controller autoscaling on but no Kubernetes pod client, no
// pod-deletion-cost annotation can be set or verified, so the Q2 gate must
// refuse to release a retiring standby.
func TestRemSO46Q2RefusesScaleInWithoutKubeClientUnderAutoscaling(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so46.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	instances := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", State: "accepting"},
		{ID: "ctrl-sb", State: "retiring"},
	}
	autoscaled := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutAutoscaling: true})
	if autoscaled.retiringPodReadyToTerminateQ2("ctrl-sb", instances, nil, false, nil) {
		t.Fatal("Q2 must fail closed under autoscaling when no Kubernetes pod client is available (SO-46)")
	}
	fixed := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true})
	if !fixed.retiringPodReadyToTerminateQ2("ctrl-sb", instances, nil, false, nil) {
		t.Fatal("fixed mode keeps the registry-state Q2 gate")
	}
}

// remBlockingScaleStateStore blocks scale-state reads until their context
// ends while block is set, modelling a saturated database pool.
type remBlockingScaleStateStore struct {
	*storage.SQLiteStore
	block            bool
	state            storage.ControllerScaleState
	highestSlotCalls int
}

func (s *remBlockingScaleStateStore) GetControllerScaleStateContext(ctx context.Context) (storage.ControllerScaleState, error) {
	if !s.block {
		return s.state, nil
	}
	<-ctx.Done()
	return storage.ControllerScaleState{}, ctx.Err()
}

func (s *remBlockingScaleStateStore) HighestActiveWorkerSlotContext(ctx context.Context) (int, error) {
	s.highestSlotCalls++
	return s.SQLiteStore.HighestActiveWorkerSlotContext(ctx)
}

// SO-48: a slow scale-state read before the registry upsert must not consume
// the whole heartbeat budget, or a live slot holder drops out of the registry.
func TestRemSO48HeartbeatPreReadIsBoundedAndUpsertStillLands(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so48-hb.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer base.Close()
	store := &remBlockingScaleStateStore{SQLiteStore: base, block: true}
	srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 4})
	srv.controllerID = "ctrl-hb"
	srv.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 2})

	ctx, cancel := context.WithTimeout(context.Background(), controllerHeartbeatTimeout)
	defer cancel()
	if err := srv.registerControllerInstanceOnce(ctx); err != nil {
		t.Fatalf("heartbeat failed behind a blocked scale-state read (SO-48): %v", err)
	}
	live, err := base.ListLiveControllerInstancesContext(context.Background())
	if err != nil {
		t.Fatalf("ListLiveControllerInstancesContext: %v", err)
	}
	found := false
	for _, inst := range live {
		found = found || inst.ID == "ctrl-hb"
	}
	if !found {
		t.Fatalf("heartbeat row missing after bounded pre-read: %+v", live)
	}
	if cached, ok := srv.cachedScaleOutState(); !ok || cached.DesiredSlots != 2 {
		t.Fatalf("a failed heartbeat pre-read must keep the cached scale state, got %+v ok=%v", cached, ok)
	}

	// A successful pre-read refreshes the cache without the multi-statement
	// highest-active-slot scan.
	store.block = false
	store.state = storage.ControllerScaleState{DesiredSlots: 3, UpdatedAt: time.Now().UTC()}
	ctx2, cancel2 := context.WithTimeout(context.Background(), controllerHeartbeatTimeout)
	defer cancel2()
	if err := srv.registerControllerInstanceOnce(ctx2); err != nil {
		t.Fatalf("heartbeat with a healthy pre-read: %v", err)
	}
	if cached, ok := srv.cachedScaleOutState(); !ok || cached.DesiredSlots != 3 {
		t.Fatalf("a successful heartbeat pre-read must refresh the cached scale state, got %+v ok=%v", cached, ok)
	}
	if store.highestSlotCalls != 0 {
		t.Fatalf("heartbeat must not run the highest-active-slot scan, ran it %d times", store.highestSlotCalls)
	}
}

// remAutoscalePrimary uses the in-memory lease store over SQLite (as the R6
// tests do): SQLite refuses worker execution slot leases, which the trigger
// tests need, while the controller registry stays in real SQLite.
func remAutoscalePrimary(t *testing.T, dbName string) (*r6SlotAndScaleStore, *Server) {
	t.Helper()
	return remAutoscalePrimaryWithKube(t, dbName, nil)
}

// remAutoscalePrimaryWithKube is remAutoscalePrimary with a Kubernetes pod
// client when kube is not nil.
func remAutoscalePrimaryWithKube(t *testing.T, dbName string, kube KubeRestarter) (*r6SlotAndScaleStore, *Server) {
	t.Helper()
	store := &r6SlotAndScaleStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, dbName),
		scaleState:                storage.DefaultControllerScaleState(),
	}
	cfg := ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
	}
	if kube != nil {
		cfg.KubeRestarter = kube
		cfg.K8sRestart = K8sRestartSettings{Enabled: true, Namespace: "apexload"}
	}
	srv := NewServer(cfg)
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(store, "ctrl-0")
	srv.leadership.setSlotContendFilter(srv.isControllerSlotContentionAllowed)
	srv.leadership.tick()
	if !srv.leadership.IsLeader() {
		t.Fatal("primary did not acquire slot 0")
	}
	t.Cleanup(srv.leadership.relinquish)
	srv.runner.leadership = srv.leadership
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.ScaleOutCooldownSeconds = 0
	settings.ControllerScaling.ScaleInCooldownSeconds = 0
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	return store, srv
}

func remSeedSlotOneHolderWithoutRegistryRow(t *testing.T, store *r6SlotAndScaleStore, srv *Server, primaryLoadMilli int64) {
	t.Helper()
	remSeedSlotHolderWithoutRegistryRow(t, store, srv, 1, "ctrl-w1/a1b2c3d4/1", primaryLoadMilli)
}

// remSeedSlotHolderWithoutRegistryRow registers the primary (slot 0), gives
// slot's lease to leaseOwner with no registry row, and seeds DesiredSlots 2.
func remSeedSlotHolderWithoutRegistryRow(t *testing.T, store *r6SlotAndScaleStore, srv *Server, slot int, leaseOwner string, primaryLoadMilli int64) {
	t.Helper()
	now := time.Now().UTC()
	if ok, _, err := store.TryAcquireSchedulerLeaseTerm(fmt.Sprintf("controller-execution-slot-%d", slot), leaseOwner, now, time.Minute); err != nil || !ok {
		t.Fatalf("acquire slot %d: ok=%v err=%v", slot, ok, err)
	}
	slot0 := 0
	if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
		ID: "ctrl-0", ProcessNonce: "n0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: primaryLoadMilli, StartedAt: now,
	}, time.Minute); err != nil {
		t.Fatalf("upsert primary: %v", err)
	}
	term, err := srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatalf("captureExecutionLeaseTerm: %v", err)
	}
	if held, _, err := store.SaveControllerScaleStateIfPrimaryLeaseHeld(context.Background(), term.ownerID, term.generation, storage.ControllerScaleState{DesiredSlots: 2}); err != nil || !held {
		t.Fatalf("seed DesiredSlots=2: held=%v err=%v", held, err)
	}
}

// SO-48: a slot holder whose lease is live but whose registry row (and cached
// record) is missing must not clear the scale-out trigger of a saturated
// primary.
func TestRemSO48UnknownLoadHolderDoesNotClearScaleOut(t *testing.T) {
	store, srv := remAutoscalePrimary(t, "rem-so48-out.db")
	remSeedSlotOneHolderWithoutRegistryRow(t, store, srv, 920)
	now := time.Now().UTC()
	if _, err := srv.evaluateScaleOutOnce(context.Background(), now); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	st, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if st.DesiredSlots != 3 {
		t.Fatalf("expected scale-out to 3 slots with a saturated primary and an unknown-load slot 1 holder (SO-48), got %+v", st)
	}
}

// SO-48: the same unknown-load holder must not read as idle and start a
// scale-in drain of its slot.
func TestRemSO48UnknownLoadHolderDoesNotStartScaleIn(t *testing.T) {
	store, srv := remAutoscalePrimary(t, "rem-so48-in.db")
	remSeedSlotOneHolderWithoutRegistryRow(t, store, srv, 100)
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		st, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Duration(i)*5*time.Second))
		if err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
		if len(st.DrainingSlots) != 0 || st.DesiredSlots != 2 {
			t.Fatalf("tick %d drained a live slot holder of unknown load (SO-48): %+v", i, st)
		}
	}
}

// SO-48: the cached record stands in for a missing heartbeat only for a
// bounded time.
func TestRemSO48CachedSlotRecordExpires(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so48-cache.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 4})
	slot1 := 1
	srv.rememberSlotInstanceRecord(1, storage.ControllerInstanceRecord{ID: "ctrl-w1", ExecutionSlot: &slot1, LoadScoreMilli: 900})
	if _, ok := srv.cachedSlotInstanceRecord(1, "ctrl-w1"); !ok {
		t.Fatal("fresh cached record must be usable")
	}
	srv.scaleOutSlotInstanceMu.Lock()
	srv.scaleOutLastSlotSeenAt[1] = time.Now().Add(-slotInstanceRecordMaxAge - time.Second)
	srv.scaleOutSlotInstanceMu.Unlock()
	if _, ok := srv.cachedSlotInstanceRecord(1, "ctrl-w1"); ok {
		t.Fatal("a cached record older than slotInstanceRecordMaxAge must not stand in for the holder's load")
	}
}

// SO-49: a stored max_slots above the deployed maximum is clamped and the
// clamp is visible on the controllers scale-state view.
func TestRemSO49ClampSurfacedOnScaleStateView(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-so49.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutMaxSlots: 3})
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.MaxSlots = 8
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	view := srv.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.MaxSlots != 3 || !view.MaxSlotsClamped || view.ConfiguredMaxSlots != 8 || view.DeployedMaxSlots != 3 {
		t.Fatalf("expected clamped view (max 3, configured 8, deployed 3), got %+v", view)
	}

	settings.ControllerScaling.MaxSlots = 2
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	view = srv.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.MaxSlots != 2 || view.MaxSlotsClamped || view.ConfiguredMaxSlots != 0 {
		t.Fatalf("expected unclamped view with max 2, got %+v", view)
	}
}

func remWP4Primary(t *testing.T, dbName string, fakeStore func(*storage.SQLiteStore) *wp4ScaleOutFakeStore, kube KubeRestarter) (*wp4ScaleOutFakeStore, *Server) {
	t.Helper()
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), dbName))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = baseStore.Close() })
	store := fakeStore(baseStore)
	cfg := ServerConfig{
		Store:               store,
		ScaleOutEnabled:     true,
		ScaleOutAutoscaling: true,
		ScaleOutMaxSlots:    4,
		ScaleOutStandbys:    1,
	}
	if kube != nil {
		cfg.KubeRestarter = kube
		cfg.K8sRestart = K8sRestartSettings{Enabled: true, Namespace: "apexload"}
	}
	srv := NewServer(cfg)
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(nil, "ctrl-0")
	srv.leadership.leader.Store(true)
	t.Cleanup(srv.leadership.relinquish)
	srv.runner.leadership = srv.leadership
	return store, srv
}

// SO-46 / L7b at tick level: under autoscaling with no Kubernetes pod client
// a retiring standby is un-retired at once, no new one is chosen, and the
// replica hold keeps every observed pod.
func TestRemSO46TickKeepsHoldAndUnretiresWithoutPodClient(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	store, srv := remWP4Primary(t, "rem-so46-tick.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			scaleState:  storage.ControllerScaleState{DesiredSlots: 1, RetiringInstanceID: "ctrl-sb-c", HeldDesiredReplicas: 4},
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb-a", State: "standby", StartedAt: now.Add(time.Second)},
				{ID: "ctrl-sb-b", State: "standby", StartedAt: now.Add(2 * time.Second)},
				{ID: "ctrl-sb-c", State: "retiring", StartedAt: now.Add(3 * time.Second)},
			},
		}
	}, nil)
	for i := 0; i < 3; i++ {
		st, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Duration(i)*5*time.Second))
		if err != nil {
			t.Fatalf("tick %d: %v", i, err)
		}
		if st.RetiringInstanceID != "" {
			t.Fatalf("tick %d: a standby stays retiring without a pod client (SO-46): %+v", i, st)
		}
		if st.HeldDesiredReplicas < 4 {
			t.Fatalf("tick %d: the hold dropped below the 4 observed pods without a pod client (SO-46): %+v", i, st)
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.scaleState.RetiringInstanceID != "" || store.scaleState.HeldDesiredReplicas < 4 {
		t.Fatalf("persisted scale state retires or lowers the hold: %+v", store.scaleState)
	}
}

// M2: with 5 pods and 4 required, one pod's missed heartbeat must not lower
// the hold. The primary lists pods because a hold is in place, and only a
// successful pod list may lower it.
func TestRemHoldNotLoweredByMissedHeartbeat(t *testing.T) {
	now := time.Now().UTC()
	slot0, slot1, slot2 := 0, 1, 2
	pods := []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-1", Phase: "Running", Ready: true},
		{Name: "ctrl-2", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true},
	}
	kube := &r6FlakyKubeRestarter{pods: pods, listErr: errors.New("apiserver timeout")}
	store, srv := remWP4Primary(t, "rem-m2.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			// The previous tick held all 5 pods (e.g. during the retire back-off).
			scaleState: storage.ControllerScaleState{DesiredSlots: 3, HeldDesiredReplicas: 5},
			// ctrl-sb-b missed its heartbeats: 4 registry rows for 5 pods.
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-2", ExecutionSlot: &slot2, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb-a", State: "standby", StartedAt: now.Add(time.Second)},
			},
		}
	}, kube)

	// Pod list fails: keep the hold.
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("tick with failing pod list: %v", err)
	}
	if st.HeldDesiredReplicas != 5 {
		t.Fatalf("hold lowered from 5 without a successful pod list (M2): %+v", st)
	}

	// Pod list succeeds and still shows 5 pods: keep the hold.
	kube.mu.Lock()
	kube.listErr = nil
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("tick with pod list: %v", err)
	}
	if st.HeldDesiredReplicas != 5 {
		t.Fatalf("hold lowered from 5 while the pod list shows 5 pods (M2): %+v", st)
	}

	// The fifth pod is really gone: the pod list may lower the hold.
	kube.mu.Lock()
	kube.pods = pods[:4]
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("tick after pod removal: %v", err)
	}
	if st.HeldDesiredReplicas > 4 {
		t.Fatalf("a successful pod list showing 4 pods should release the hold: %+v", st)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.scaleState.HeldDesiredReplicas > 4 {
		t.Fatalf("persisted hold not released: %+v", store.scaleState)
	}
}

// M2: a live slot-lease holder with no registry row counts as a live replica,
// so the primary sees a surplus, lists pods and holds instead of publishing
// fewer replicas than are running.
func TestRemUnregisteredLeaseHolderCountsAsLiveReplica(t *testing.T) {
	store := &r6SlotAndScaleStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "rem-m2-lease.db"),
		scaleState:                storage.DefaultControllerScaleState(),
	}
	kube := &r6FlakyKubeRestarter{pods: []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-w1", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true},
	}}
	srv := NewServer(ServerConfig{
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
		KubeRestarter:         kube,
		K8sRestart:            K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(store, "ctrl-0")
	srv.leadership.setSlotContendFilter(srv.isControllerSlotContentionAllowed)
	srv.leadership.tick()
	if !srv.leadership.IsLeader() {
		t.Fatal("primary did not acquire slot 0")
	}
	defer srv.leadership.relinquish()
	srv.runner.leadership = srv.leadership
	settings := srv.runner.GetSystemSettings()
	settings.ControllerScaling.ScaleOutCooldownSeconds = 0
	settings.ControllerScaling.ScaleInCooldownSeconds = 0
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	remSeedSlotOneHolderWithoutRegistryRow(t, store, srv, 700)
	now := time.Now().UTC()
	for _, id := range []string{"ctrl-sb-a", "ctrl-sb-b"} {
		if _, err := store.UpsertControllerInstanceContext(context.Background(), storage.ControllerInstanceRecord{
			ID: id, ProcessNonce: "n-" + id, State: "standby", StartedAt: now,
		}, time.Minute); err != nil {
			t.Fatalf("upsert %s: %v", id, err)
		}
	}
	// Required: 2 slots + 1 standby = 3. Registry rows: 3 (ctrl-0 and two
	// standbys), so without the slot 1 holder there is no surplus and no pod
	// list; the holder has no row, and 4 pods run.
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if st.HeldDesiredReplicas < 4 {
		t.Fatalf("expected a hold covering the 4 running pods including the unregistered slot 1 holder (M2), got %+v", st)
	}
	// The surplus rests on a holder without a registry row (possibly a
	// crashed pod whose lease outlives its row): no retire candidate.
	if st.RetiringInstanceID != "" {
		t.Fatalf("picked retire candidate %q while a counted holder has no registry row (L1): %+v", st.RetiringInstanceID, st)
	}
}

// L1: a holder with two slot leases and no registry row is one pod, counted
// once at its lowest slot.
func TestRemCountLiveSlotHoldersDeduplicatesByHolder(t *testing.T) {
	slot0, slot1, slot2, slot3 := 0, 1, 2, 3
	instances := []storage.ControllerInstanceRecord{{ID: "ctrl-0", ExecutionSlot: &slot0}}
	liveBySlot := map[int]storage.ControllerInstanceRecord{
		0: instances[0],
		1: {ID: "ctrl-w", ExecutionSlot: &slot1},
		2: {ID: "ctrl-w", ExecutionSlot: &slot2},
		3: {ID: "ctrl-x", ExecutionSlot: &slot3},
	}
	owners := map[int]string{0: "ctrl-0", 1: "ctrl-w", 2: "ctrl-w", 3: "ctrl-x"}
	for i := 0; i < 20; i++ { // map order must not matter
		counted, unregistered := countLiveSlotHolders(instances, liveBySlot, owners)
		if len(counted) != 3 || len(unregistered) != 2 {
			t.Fatalf("expected 3 counted / 2 unregistered, got %d / %d: %+v", len(counted), len(unregistered), counted)
		}
		if unregistered[0].ID != "ctrl-w" || *unregistered[0].ExecutionSlot != 1 || unregistered[1].ID != "ctrl-x" {
			t.Fatalf("expected ctrl-w at its lowest slot 1, then ctrl-x: %+v", unregistered)
		}
	}
	if counted, unregistered := countLiveSlotHolders(instances, map[int]storage.ControllerInstanceRecord{0: instances[0]}, map[int]string{0: "ctrl-0"}); len(counted) != 1 || unregistered != nil {
		t.Fatalf("registered holders only: counted=%+v unregistered=%+v", counted, unregistered)
	}
}

// M1 (round 2): the metrics path counts registry rows only. A worker holding
// slot 2 >= desired_slots with a live lease but no registry row must still be
// covered by the published desired_replicas.
func TestRemMetricsCoverUnregisteredSlotHolder(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "cluster-rem-m1")
	store := &r6SlotAndScaleStore{
		multiSlotMemoryLeaseStore: newMultiSlotMemoryLeaseStore(t, "rem-m1.db"),
		scaleState:                storage.ControllerScaleState{DesiredSlots: 2},
	}
	leader := newExecutionLeadership(store, "ctrl-0")
	leader.mu.Lock()
	leader.leader.Store(true)
	leader.reconciling.Store(false)
	leader.durableGeneration = 10
	leader.leaseOwnerID = "ctrl-0/nonce/10"
	leader.localLeaseDeadline = time.Now().Add(20 * time.Second)
	leader.mu.Unlock()
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   true,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      1,
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = leader
	srv.runner.leadership = leader
	now := time.Now().UTC()
	slot0, slot1 := 0, 1
	for _, rec := range []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ProcessNonce: "n0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
		{ID: "ctrl-1", ProcessNonce: "n1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
		{ID: "ctrl-sb", ProcessNonce: "n2", State: "standby", StartedAt: now},
	} {
		if _, err := store.UpsertControllerInstanceContext(context.Background(), rec, time.Minute); err != nil {
			t.Fatalf("upsert %s: %v", rec.ID, err)
		}
	}
	if ok, _, err := store.TryAcquireSchedulerLeaseTerm("controller-execution-slot-2", "ctrl-h/a1b2c3d4/1", now, time.Minute); err != nil || !ok {
		t.Fatalf("acquire slot 2: ok=%v err=%v", ok, err)
	}
	// Lease-aware required: 2 slots + 1 standby + the slot 2 holder = 4 pods.
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if st.HeldDesiredReplicas < 4 {
		t.Fatalf("tick must hold at the lease-aware required count 4 while a holder has no row, got %+v", st)
	}
	const want = `apexload_controller_autoscaling{fleet="cluster-rem-m1",signal="desired_replicas"} 4`
	if body := remAutoscaleMetricsBody(t, srv); !strings.Contains(body, want) {
		t.Fatalf("metrics must publish desired_replicas covering the unregistered slot holder (%q):\n%s", want, body)
	}
}

type remHighestSlotStore struct {
	*wp4ScaleOutFakeStore
	highest int
}

func (s *remHighestSlotStore) HighestActiveWorkerSlotContext(context.Context) (int, error) {
	return s.highest, nil
}

// L4 (round 1) / L3a: the primary's autoscaling tick raises
// maxObservedScaleOutSlots from the highest-active-slot scan it already runs.
func TestRemPrimaryTickRaisesMaxObservedSlots(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-l3a.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer base.Close()
	slot0 := 0
	now := time.Now().UTC()
	store := &remHighestSlotStore{
		wp4ScaleOutFakeStore: &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			scaleState:  storage.ControllerScaleState{DesiredSlots: 1},
			slotEmptiness: map[int]storage.WorkerSlotEmptiness{
				6: {Slot: 6, ActiveTests: 1},
			},
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb", State: "standby", StartedAt: now},
			},
		},
		highest: 6,
	}
	srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutAutoscaling: true, ScaleOutMaxSlots: 4, ScaleOutStandbys: 1})
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(nil, "ctrl-0")
	srv.leadership.leader.Store(true)
	defer srv.leadership.relinquish()
	srv.runner.leadership = srv.leadership
	srv.scaleOutStateMu.RLock()
	before := srv.maxObservedScaleOutSlots
	srv.scaleOutStateMu.RUnlock()
	if before >= 7 {
		t.Fatalf("precondition: maxObservedScaleOutSlots already %d", before)
	}
	if _, err := srv.evaluateScaleOutOnce(context.Background(), now); err != nil {
		t.Fatalf("tick: %v", err)
	}
	srv.scaleOutStateMu.RLock()
	after := srv.maxObservedScaleOutSlots
	srv.scaleOutStateMu.RUnlock()
	if after != 7 {
		t.Fatalf("primary tick must raise maxObservedScaleOutSlots to cover active slot 6 (7), got %d", after)
	}
}

// L5 (round 1) / L3b: an unknown-load slot clears the placement trigger, so
// placement demand alone does not scale out while that slot may have room.
func TestRemUnknownLoadSlotClearsPlacementTrigger(t *testing.T) {
	store, srv := remAutoscalePrimary(t, "rem-l3b.db")
	// Primary at 0.76: above placement (0.75), below scale-out (0.80).
	remSeedSlotOneHolderWithoutRegistryRow(t, store, srv, 760)
	srv.noteScaleOutDemand("placement")
	st, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC())
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if st.DesiredSlots != 2 {
		t.Fatalf("placement demand must not scale out while slot 1's load is unknown (L5), got %+v", st)
	}
}

// L3 (round 1) / L3c: with a real surplus but a failing pod list, no retire
// candidate is picked, the hold keeps every pod, and the view reports why.
func TestRemRetireSkippedOnPodListErrorAndReasonSurfaced(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	kube := &r6FlakyKubeRestarter{listErr: errors.New("pods is forbidden: RBAC denied")}
	_, srv := remWP4Primary(t, "rem-l3c.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			scaleState:  storage.ControllerScaleState{DesiredSlots: 1},
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb-a", State: "standby", StartedAt: now.Add(time.Second)},
				{ID: "ctrl-sb-b", State: "standby", StartedAt: now.Add(2 * time.Second)},
				{ID: "ctrl-sb-c", State: "standby", StartedAt: now.Add(3 * time.Second)},
				{ID: "ctrl-sb-d", State: "standby", StartedAt: now.Add(4 * time.Second)},
			},
		}
	}, kube)
	// Required: 1 slot + 1 standby = 2; 5 live replicas.
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if st.RetiringInstanceID != "" {
		t.Fatalf("retire candidate %q picked while the pod list fails (L3): %+v", st.RetiringInstanceID, st)
	}
	if st.HeldDesiredReplicas < 5 {
		t.Fatalf("hold must keep the 5 live replicas while the pod list fails: %+v", st)
	}
	view := srv.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.HoldFrozenReason != scaleHoldFrozenPodListFailed || !strings.Contains(view.PodListError, "RBAC denied") {
		t.Fatalf("view must report the frozen hold and the pod list error (M2), got %+v", view)
	}

	// Once the pod list works and shows the surplus, the reason clears.
	kube.mu.Lock()
	kube.listErr = nil
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-c", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-d", Phase: "Running", Ready: true},
	}
	kube.mu.Unlock()
	if _, err := srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second)); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if view := srv.currentControllerScaleStateView(context.Background(), nil); view == nil || view.HoldFrozenReason != "" || view.PodListError != "" {
		t.Fatalf("frozen-hold reason must clear once the pod list works, got %+v", view)
	}
}

// L3d: during a drain, a failing pod list must not lower the hold to the
// registry count (one heartbeat missing); a working list may.
func TestRemDrainHoldKeptOnPodListError(t *testing.T) {
	now := time.Now().UTC()
	slot0, slot1 := 0, 1
	kube := &r6FlakyKubeRestarter{listErr: errors.New("apiserver timeout")}
	_, srv := remWP4Primary(t, "rem-l3d.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			scaleState:  storage.ControllerScaleState{DesiredSlots: 2, DrainingSlots: []int{1}, HeldDesiredReplicas: 5},
			slotEmptiness: map[int]storage.WorkerSlotEmptiness{
				1: {Slot: 1, ActiveTests: 1, LiveLease: true},
			},
			// 5 pods run; ctrl-sb-b missed its heartbeats.
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-1", ExecutionSlot: &slot1, State: "draining", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb-a", State: "standby", StartedAt: now},
				{ID: "ctrl-sb-c", State: "standby", StartedAt: now},
			},
		}
	}, kube)
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if !slices.Contains(st.DrainingSlots, 1) || st.HeldDesiredReplicas != 5 {
		t.Fatalf("drain hold lowered from 5 without a successful pod list: %+v", st)
	}
	kube.mu.Lock()
	kube.listErr = nil
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true},
		{Name: "ctrl-1", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true},
		{Name: "ctrl-sb-c", Phase: "Running", Ready: true},
	}
	kube.mu.Unlock()
	st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if st.HeldDesiredReplicas != 4 {
		t.Fatalf("a working pod list showing 4 running pods sets the drain hold to 4, got %+v", st)
	}
}

func remUpsertControllerRows(t *testing.T, store *r6SlotAndScaleStore, recs ...storage.ControllerInstanceRecord) {
	t.Helper()
	for _, rec := range recs {
		if rec.ProcessNonce == "" {
			rec.ProcessNonce = "n-" + rec.ID
		}
		if rec.StartedAt.IsZero() {
			rec.StartedAt = time.Now().UTC()
		}
		if _, err := store.UpsertControllerInstanceContext(context.Background(), rec, time.Minute); err != nil {
			t.Fatalf("upsert %s: %v", rec.ID, err)
		}
	}
}

func remRunningPods(names ...string) []KubePodRef {
	pods := make([]KubePodRef, 0, len(names))
	for _, name := range names {
		pods = append(pods, KubePodRef{Name: name, Phase: "Running", Ready: true})
	}
	return pods
}

// L3 (round 3): a restarted container gets a new controller ID, and its old
// slot lease (30 s) outlives its old registry row (20 s). When the pod list
// succeeds and covers every counted instance, the pod count is authoritative:
// the old and new IDs of one pod are one replica, not two.
func TestRemRestartedHolderCountedOnceWhenPodListSucceeds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pods     []KubePodRef
		wantHold int
	}{
		// 3 pods behind 4 counted IDs: required 3 (2 slots + 1 standby),
		// so there is no surplus and the hold is the lease-aware required
		// count, not 4.
		{name: "pod list covers every instance", pods: remRunningPods("ctrl-0", "ctrl-w1", "ctrl-sb"), wantHold: 3},
		// The list misses ctrl-sb, whose row is live: the list is not
		// authoritative, and the registry count (4) stands.
		{name: "pod list misses a registered instance", pods: remRunningPods("ctrl-0", "ctrl-w1"), wantHold: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kube := &r6FlakyKubeRestarter{pods: tc.pods}
			store, srv := remAutoscalePrimaryWithKube(t, "rem-r3-l3.db", kube)
			// The old container (ID ctrl-w1/old) still holds slot 1; the new
			// one (ctrl-w1/new) has registered as a standby. Both run in pod
			// ctrl-w1.
			remSeedSlotHolderWithoutRegistryRow(t, store, srv, 1, "ctrl-w1/old/a1b2c3d4/1", 500)
			remUpsertControllerRows(t, store,
				storage.ControllerInstanceRecord{ID: "ctrl-w1/new", State: "standby"},
				storage.ControllerInstanceRecord{ID: "ctrl-sb", State: "standby"},
			)
			st, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC())
			if err != nil {
				t.Fatalf("tick: %v", err)
			}
			if st.HeldDesiredReplicas != tc.wantHold {
				t.Fatalf("expected hold %d, got %+v", tc.wantHold, st)
			}
			if st.RetiringInstanceID != "" {
				t.Fatalf("no retire candidate while a counted holder has no registry row: %+v", st)
			}
		})
	}
}

// L6 (round 3): the round-2 M1 hold (an unregistered slot holder counted at
// the lease-aware required count) is released once the holder re-registers
// or releases its slot, with a working pod list.
func TestRemUnregisteredHolderHoldReleased(t *testing.T) {
	setup := func(t *testing.T, kube *r6FlakyKubeRestarter) (*r6SlotAndScaleStore, *Server) {
		t.Helper()
		store, srv := remAutoscalePrimaryWithKube(t, "rem-r3-l6.db", kube)
		// Slot 2 (>= desired_slots 2) is held by ctrl-h with no registry row:
		// required = 2 slots + 1 standby + the slot 2 holder = 4. Load 0.70
		// sits between the scale-in (0.65) and placement (0.75) thresholds,
		// so no drain hold confounds the M1 hold.
		remSeedSlotHolderWithoutRegistryRow(t, store, srv, 2, "ctrl-h/a1b2c3d4/1", 700)
		slot1 := 1
		remUpsertControllerRows(t, store,
			storage.ControllerInstanceRecord{ID: "ctrl-1", ExecutionSlot: &slot1, State: "accepting", LoadScoreMilli: 700},
			storage.ControllerInstanceRecord{ID: "ctrl-sb", State: "standby"},
		)
		st, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC())
		if err != nil {
			t.Fatalf("tick 1: %v", err)
		}
		if st.HeldDesiredReplicas != 4 || len(st.DrainingSlots) != 0 {
			t.Fatalf("precondition: hold at the lease-aware required count 4 and no drain, got %+v", st)
		}
		return store, srv
	}

	t.Run("holder releases its slot", func(t *testing.T) {
		kube := &r6FlakyKubeRestarter{pods: remRunningPods("ctrl-0", "ctrl-1", "ctrl-sb", "ctrl-h")}
		store, srv := setup(t, kube)
		if err := store.ReleaseSchedulerLease("controller-execution-slot-2", "ctrl-h/a1b2c3d4/1"); err != nil {
			t.Fatalf("release slot 2: %v", err)
		}
		kube.mu.Lock()
		kube.pods = remRunningPods("ctrl-0", "ctrl-1", "ctrl-sb")
		kube.mu.Unlock()
		st, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC().Add(5*time.Second))
		if err != nil {
			t.Fatalf("tick 2: %v", err)
		}
		// Only a successful pod list may lower a hold above the required
		// count (3 now): a released hold proves the list ran and was used.
		if st.HeldDesiredReplicas != 0 || len(st.DrainingSlots) != 0 {
			t.Fatalf("hold must be released once the holder released its slot, got %+v", st)
		}
	})

	t.Run("holder re-registers", func(t *testing.T) {
		kube := &r6FlakyKubeRestarter{pods: remRunningPods("ctrl-0", "ctrl-1", "ctrl-sb", "ctrl-h")}
		store, srv := setup(t, kube)
		slot2 := 2
		remUpsertControllerRows(t, store, storage.ControllerInstanceRecord{ID: "ctrl-h", ExecutionSlot: &slot2, State: "accepting", LoadScoreMilli: 700})
		st, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC().Add(5*time.Second))
		if err != nil {
			t.Fatalf("tick 2: %v", err)
		}
		if st.HeldDesiredReplicas != 0 || len(st.DrainingSlots) != 0 {
			t.Fatalf("hold must be released once the holder re-registered, got %+v", st)
		}
		// The registered row now carries the pod in the computed requirement.
		live, err := store.ListLiveControllerInstancesContext(context.Background())
		if err != nil {
			t.Fatalf("list live: %v", err)
		}
		if view := srv.currentControllerScaleStateView(context.Background(), live); view == nil || view.DesiredReplicas != 4 {
			t.Fatalf("desired replicas must still cover the re-registered slot 2 holder, got %+v", view)
		}
	})
}

type remFailingStateHighestStore struct {
	*remHighestSlotStore
}

func (s *remFailingStateHighestStore) GetControllerScaleStateContext(context.Context) (storage.ControllerScaleState, error) {
	return storage.ControllerScaleState{}, errors.New("scale state read timed out")
}

// L4 (round 3): a primary tick (autoscaling or fixed mode) that fails before
// its own highest-active-slot scan still raises maxObservedScaleOutSlots.
func TestRemPrimaryTickFailingBeforeScanStillRaisesMaxObservedSlots(t *testing.T) {
	for _, autoscaling := range []bool{true, false} {
		t.Run(fmt.Sprintf("autoscaling=%v", autoscaling), func(t *testing.T) {
			base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-r3-l4.db"))
			if err != nil {
				t.Fatalf("NewSQLiteStore: %v", err)
			}
			defer base.Close()
			store := &remFailingStateHighestStore{remHighestSlotStore: &remHighestSlotStore{
				wp4ScaleOutFakeStore: &wp4ScaleOutFakeStore{SQLiteStore: base},
				highest:              6,
			}}
			srv := NewServer(ServerConfig{Store: store, ScaleOutEnabled: true, ScaleOutAutoscaling: autoscaling, ScaleOutMaxSlots: 4, ScaleOutStandbys: 1})
			srv.controllerID = "ctrl-0"
			srv.leadership = newExecutionLeadership(nil, "ctrl-0")
			srv.leadership.leader.Store(true)
			defer srv.leadership.relinquish()
			srv.runner.leadership = srv.leadership
			if _, err := srv.evaluateScaleOutOnce(context.Background(), time.Now().UTC()); err == nil {
				t.Fatal("expected the tick to fail on the scale state read")
			}
			srv.scaleOutStateMu.RLock()
			after := srv.maxObservedScaleOutSlots
			srv.scaleOutStateMu.RUnlock()
			if after < 7 {
				t.Fatalf("a failed tick must still observe active slot 6 (maxObservedScaleOutSlots >= 7), got %d", after)
			}
		})
	}
}

// M2 (round 3): the controllers view says whether its hold reason fields are
// authoritative; only the primary records them.
func TestRemHoldReasonAuthoritativeOnlyOnPrimary(t *testing.T) {
	kube := &r6FlakyKubeRestarter{listErr: errors.New("pods is forbidden")}
	_, primary := remWP4Primary(t, "rem-r3-m2.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{SQLiteStore: base, scaleState: storage.ControllerScaleState{DesiredSlots: 1}}
	}, kube)
	primary.noteScaleHoldFrozen(time.Now(), false, errors.New("pods is forbidden"), true)
	view := primary.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || !view.HoldReasonAuthoritative || view.HoldFrozenReason != scaleHoldFrozenPodListFailed {
		t.Fatalf("primary view must be authoritative and carry the reason, got %+v", view)
	}

	// The same server after losing slot 0: a follower records nothing and
	// must say its empty reason is not authoritative.
	primary.leadership.leader.Store(false)
	view = primary.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.HoldReasonAuthoritative || view.HoldFrozenReason != "" || view.PodListError != "" {
		t.Fatalf("follower view must not be authoritative nor report a reason, got %+v", view)
	}
}

// L4 (round 4): an authoritative reply must mean a tick on this primary
// recorded the hold state recently. A new primary before its first tick, or a
// primary whose ticks stopped recording, says its empty reason is not
// authoritative and when it last observed the hold.
func TestRemHoldReasonAuthoritativeNeedsRecentTick(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	_, primary := remWP4Primary(t, "rem-r4-l4.db", func(base *storage.SQLiteStore) *wp4ScaleOutFakeStore {
		return &wp4ScaleOutFakeStore{
			SQLiteStore: base,
			scaleState:  storage.ControllerScaleState{DesiredSlots: 1},
			liveControllers: []storage.ControllerInstanceRecord{
				{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 700, StartedAt: now},
				{ID: "ctrl-sb", State: "standby", StartedAt: now},
			},
		}
	}, nil)
	view := primary.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.HoldReasonAuthoritative || view.HoldReasonObservedAt != nil {
		t.Fatalf("a primary before its first tick must not be authoritative nor report an observation time, got %+v", view)
	}

	if _, err := primary.evaluateScaleOutOnce(context.Background(), time.Now().UTC()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	view = primary.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || !view.HoldReasonAuthoritative || view.HoldReasonObservedAt == nil {
		t.Fatalf("after a tick the primary is authoritative and reports when it observed the hold, got %+v", view)
	}

	// The last record is older than the window: ticks have stopped
	// recording (failing, or no tick since failover).
	stale := time.Now().Add(-2 * scaleHoldFrozenViewTTL).UTC()
	primary.noteScaleHoldFrozen(stale, false, errors.New("pods is forbidden"), true)
	view = primary.currentControllerScaleStateView(context.Background(), nil)
	if view == nil || view.HoldReasonAuthoritative || view.HoldFrozenReason != "" || view.PodListError != "" {
		t.Fatalf("a stale record must not be authoritative nor report its reason, got %+v", view)
	}
	if view.HoldReasonObservedAt == nil || !view.HoldReasonObservedAt.Equal(stale) {
		t.Fatalf("hold_reason_observed_at must report the stale record time %s, got %+v", stale, view.HoldReasonObservedAt)
	}
}
