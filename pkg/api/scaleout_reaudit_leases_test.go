package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func newReauditScaleOutNode(t *testing.T, store storage.Store, id string) *Server {
	t.Helper()
	t.Setenv("APEXLOAD_CONTROLLER_ID", id)
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   false,
		ScaleOutMaxSlots:      4,
		ScaleOutStandbys:      0,
	})
	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
	})
	return srv
}

// TestReauditSO61StandbyNeverReportsSlotZero: an instance that holds no slot
// reports noExecutionSlot, so it never passes an "is slot 0" check.
func TestReauditSO61StandbyNeverReportsSlotZero(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-so61-standby.db"))
	standby := newReauditScaleOutNode(t, store, "reaudit-so61-standby")
	if standby.isExecutionLeader() {
		t.Fatal("fresh node already leads")
	}
	if got := standby.runner.runnerExecutionSlot(); got == 0 {
		t.Fatalf("standby runnerExecutionSlot() = 0, want noExecutionSlot (%d)", noExecutionSlot)
	}
	if role := standby.controllerInstanceRole(); role != "standby" {
		t.Fatalf("standby role = %q", role)
	}
	if _, err := standby.runner.createTest(CreateTestRequest{Name: "so61"}, false); err != errPrimarySlotRequired {
		t.Fatalf("standby createTest err = %v, want errPrimarySlotRequired", err)
	}
	if role, slot, gen, owner := standby.currentPeerSenderEnvelopeFields(); slot != "" || gen != "" || owner != "" {
		t.Fatalf("standby peer envelope = (%q, %q, %q, %q), want no slot", role, slot, gen, owner)
	}
}

// TestReauditSO61WorkerTermLossDoesNotMarkOrTearDownSlotZero: a worker that
// loses its term records no adoption mark under slot 0, and its loss cleanup
// tears down its own slot's runs, not slot 0's.
func TestReauditSO61WorkerTermLossDoesNotMarkOrTearDownSlotZero(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-so61-worker.db"))
	primary := newReauditScaleOutNode(t, store, "reaudit-so61-primary")
	worker := newReauditScaleOutNode(t, store, "reaudit-so61-worker")
	for _, s := range []*Server{primary, worker} {
		if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register %s: %v", s.controllerID, err)
		}
	}
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: worker}, 1)

	var ownCancelled, mirroredCancelled atomic.Bool
	worker.runner.mu.Lock()
	worker.runner.tests["so61-own"] = &ManagedTest{ID: "so61-own", Status: "RUNNING", executionSlot: 1, placementState: "in_window", cancel: func() { ownCancelled.Store(true) }}
	worker.runner.tests["so61-mirrored"] = &ManagedTest{ID: "so61-mirrored", Status: "RUNNING", executionSlot: 0, placementState: "in_window", cancel: func() { mirroredCancelled.Store(true) }}
	worker.runner.mu.Unlock()

	worker.leadership.mu.Lock()
	worker.leadership.transitionToFollowerLocked()
	worker.leadership.mu.Unlock()
	waitForLossCallbacks(t, worker.leadership)

	worker.runner.markRunAdoptionDone(99)
	if got := worker.runner.slotAdoptionDoneGeneration(0); got != 0 {
		t.Fatalf("worker that lost its term marked slot 0 adoption done at generation %d", got)
	}
	if mirroredCancelled.Load() {
		t.Fatal("worker term loss tore down a mirrored slot-0 run")
	}
	if !ownCancelled.Load() {
		t.Fatal("worker term loss did not tear down its own slot-1 run")
	}
	if worker.runner.runnerExecutionSlot() == 0 {
		t.Fatal("worker without a term reports slot 0")
	}
}

// TestReauditSO52LowerVacantSlotKeepsPendingRefusal: a scan that acquires a
// lower vacant slot whose previous holder was another controller must decide
// a pending wrapping-key refusal from the slot this replica led, not from the
// vacant slot's previous owner.
func TestReauditSO52LowerVacantSlotKeepsPendingRefusal(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "reaudit-so52.db")
	primaryL := newSlotExecutionLeadership(store, "reaudit-primary-52", 0)
	peerL := newSlotExecutionLeadership(store, "reaudit-peer-52", 1)
	workerL := newSlotExecutionLeadership(store, "reaudit-worker-52", 2)
	workerL.setMaxSlots(3)
	blocked := false
	pendingRefusal := false
	workerL.setLeadingRefusalHooks(func() bool { return pendingRefusal }, func() { blocked = true })

	primaryL.tick()
	peerL.tick()
	workerL.tick()
	if !primaryL.IsLeader() || !peerL.IsLeader() || !workerL.IsLeader() || workerL.slot() != 2 {
		t.Fatalf("initial leaders: primary=%v peer=%v worker=(%v,%d)", primaryL.IsLeader(), peerL.IsLeader(), workerL.IsLeader(), workerL.slot())
	}
	// Another controller held slot 1 and released it: slot 1 is vacant, its
	// previous owner a peer.
	peerL.relinquish()

	workerL.withLeadingForRefusal(func(leading bool) {
		if !leading {
			t.Fatal("worker not leading when recording refusal")
		}
		pendingRefusal = true
	})
	workerL.mu.Lock()
	workerL.transitionToFollowerLocked()
	workerL.mu.Unlock()
	waitForLossCallbacks(t, workerL)
	waitForQueuedReleases(t, workerL)
	if err := store.ReleaseSchedulerLease("controller-execution-slot-2", workerL.leaseOwnerID); err != nil {
		t.Fatalf("release slot 2: %v", err)
	}
	time.Sleep(5 * time.Millisecond)

	// Rescan: slot 0 is held, slot 1 vacant (peer was its last owner), slot 2
	// last held by this replica. The refusal must stay pending.
	workerL.tick()
	if blocked {
		t.Fatal("SO-52: acquiring vacant slot 1 (last owned by a peer) turned the pending refusal into a contention block although slot 2, which this replica led, was not taken over")
	}
	primaryL.relinquish()
	workerL.relinquish()
}

type reauditObservedScaleStateStore struct {
	*wp32LaunchSlotStore
	onRead   func()
	override *storage.ControllerScaleState
	delay    time.Duration
}

func (s *reauditObservedScaleStateStore) GetControllerScaleStateContext(ctx context.Context) (storage.ControllerScaleState, error) {
	if s.onRead != nil {
		s.onRead()
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return storage.ControllerScaleState{}, ctx.Err()
		}
	}
	if s.override != nil {
		return *s.override, nil
	}
	return s.wp32LaunchSlotStore.GetControllerScaleStateContext(ctx)
}

// TestReauditSO73WorkerAcceptsGrantsWhileDecidingNotToRelease: a worker whose
// slot is not retiring checks on every heartbeat whether to release it. That
// check must not raise the step-down flag (which makes grant acceptance refuse
// with "worker slot is stepping down") nor read the database while it decides.
func TestReauditSO73WorkerAcceptsGrantsWhileDecidingNotToRelease(t *testing.T) {
	base := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-so73.db"))
	store := &reauditObservedScaleStateStore{wp32LaunchSlotStore: base}
	primary := newReauditScaleOutNode(t, store, "reaudit-so73-primary")
	worker := newReauditScaleOutNode(t, store, "reaudit-so73-worker")
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: worker}, 1)
	worker.setCachedScaleOutState(storage.ControllerScaleState{DesiredSlots: 2})

	var refusedWindow atomic.Bool
	store.onRead = func() {
		// A grant arriving now is refused exactly when this flag is up.
		if worker.leadership.SlotStepDownPending() {
			refusedWindow.Store(true)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for i := 0; i < 5; i++ {
		if worker.leadership.SlotStepDownPending() {
			t.Fatal("step-down flag up before the check")
		}
		worker.maybeReleaseRetiredWorkerSlot()
	}
	store.onRead = nil
	if refusedWindow.Load() {
		t.Fatal("SO-73: worker raised its step-down flag (refusing grants) while deciding not to release its slot")
	}
	if !worker.isExecutionLeader() || worker.leadership.slot() != 1 {
		t.Fatalf("worker released slot 1 although nothing indicated a release (leader=%v slot=%d)", worker.isExecutionLeader(), worker.leadership.slot())
	}

	// A retired slot is still released.
	retired := storage.ControllerScaleState{DesiredSlots: 1, RetiredSlots: []int{1}}
	worker.setCachedScaleOutState(retired)
	store.override = &retired
	worker.maybeReleaseRetiredWorkerSlot()
	if worker.leadership.IsLeader() {
		t.Fatal("worker kept retired slot 1")
	}
}

// TestReauditSO73SlowConfirmReadWidensUntilRelease: a database slower than
// the confirm-read bound must not block a retired slot's release forever.
// Each failed confirm widens the bound, so the release lands once the bound
// covers the read.
func TestReauditSO73SlowConfirmReadWidensUntilRelease(t *testing.T) {
	base := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-so73-slow.db"))
	store := &reauditObservedScaleStateStore{wp32LaunchSlotStore: base}
	primary := newReauditScaleOutNode(t, store, "reaudit-so73s-primary")
	worker := newReauditScaleOutNode(t, store, "reaudit-so73s-worker")
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: worker}, 1)
	retired := storage.ControllerScaleState{DesiredSlots: 1, RetiredSlots: []int{1}}
	worker.setCachedScaleOutState(retired)
	store.override = &retired
	store.delay = scaleOutReleaseConfirmReadTimeout + 300*time.Millisecond

	worker.maybeReleaseRetiredWorkerSlot()
	if !worker.leadership.IsLeader() {
		t.Fatal("released slot 1 although the confirm read timed out")
	}
	if worker.leadership.SlotStepDownPending() {
		t.Fatal("step-down flag left up after an unconfirmed release")
	}
	worker.maybeReleaseRetiredWorkerSlot()
	if worker.leadership.IsLeader() {
		t.Fatal("SO-73: a confirm read slower than the base bound blocked the retired slot's release on the next heartbeat too")
	}
	if got := worker.releaseConfirmMisses.Load(); got != 0 {
		t.Fatalf("confirm misses not reset after a confirmed read: %d", got)
	}
}

type reauditCountingRegistryStore struct {
	*wp32LaunchSlotStore
	lists atomic.Int64
}

func (s *reauditCountingRegistryStore) ListLiveControllerInstancesContext(ctx context.Context) ([]storage.ControllerInstanceRecord, error) {
	s.lists.Add(1)
	return s.wp32LaunchSlotStore.ListLiveControllerInstancesContext(ctx)
}

// TestReauditFixedModeStandbyReserveReadsOncePerScan: the fixed-mode standby
// reserve check runs for every slot a leadership tick scans; its registry and
// lease reads are shared across the scan instead of repeated per slot.
func TestReauditFixedModeStandbyReserveReadsOncePerScan(t *testing.T) {
	store := &reauditCountingRegistryStore{wp32LaunchSlotStore: newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-reserve-cache.db"))}
	mk := func(id string) *Server {
		t.Setenv("APEXLOAD_CONTROLLER_ID", id)
		srv := NewServer(ServerConfig{
			Addr:                  "127.0.0.1:0",
			Store:                 store,
			HAExecutionLeadership: true,
			ScaleOutEnabled:       true,
			ScaleOutAutoscaling:   false,
			ScaleOutMaxSlots:      8,
			ScaleOutStandbys:      1,
		})
		t.Cleanup(func() { srv.leadership.relinquish() })
		return srv
	}
	primary := mk("reaudit-reserve-primary")
	standby := mk("reaudit-reserve-standby")
	for _, s := range []*Server{primary, standby} {
		if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)
	// Two live controllers with one standby reserved: the standby's scan
	// checks every worker slot and is refused each one.
	before := store.lists.Load()
	standby.leadership.tick()
	if standby.isExecutionLeader() {
		t.Fatalf("standby took slot %d despite the reserve", standby.leadership.slot())
	}
	if got := store.lists.Load() - before; got != 1 {
		t.Fatalf("one contention scan over 7 worker slots listed the registry %d times, want 1", got)
	}
}

// reauditDeadWorkerTermStore reports one worker term as expired long ago and
// records the terminations the primary asks for.
type reauditDeadWorkerTermStore struct {
	testPersistence
	state      storage.SchedulerLeaseState
	terminated atomic.Int64
}

func (s *reauditDeadWorkerTermStore) SchedulerLeaseStateContext(_ context.Context, name string) (storage.SchedulerLeaseState, bool, error) {
	if name != "controller-execution-slot-1" {
		return storage.SchedulerLeaseState{}, false, nil
	}
	return s.state, true, nil
}

func (s *reauditDeadWorkerTermStore) TerminateExpiredSchedulerLeaseTerm(_ context.Context, name, ownerID string, generation uint64, _ time.Duration) (bool, error) {
	if name == "controller-execution-slot-1" && ownerID == s.state.OwnerID && generation == s.state.Generation {
		s.terminated.Add(1)
		return true, nil
	}
	return false, nil
}

// TestReauditDeadWorkerPreExecutionTermEndedBySweep: the primary's periodic
// grant sweep ends the term of a dead worker behind an in-window SHAKEOUT
// row, so a worker frozen inside a transaction (which the storage write path
// skips) cannot keep that row unreclaimable.
func TestReauditDeadWorkerPreExecutionTermEndedBySweep(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "reaudit-dead-worker-sweep.db"))
	primary := newReauditScaleOutNode(t, store, "reaudit-dead-sweep-primary")
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: primary}, 0)
	stub := &reauditDeadWorkerTermStore{
		testPersistence: primary.runner.testStore,
		state: storage.SchedulerLeaseState{
			OwnerID:    "dead-worker",
			Generation: 7,
			Expired:    true,
			ExpiresAt:  time.Now().UTC().Add(-time.Minute),
		},
	}
	primary.runner.testStore = stub
	primary.runner.mu.Lock()
	primary.runner.tests["dead-shakeout"] = &ManagedTest{ID: "dead-shakeout", Status: "SHAKEOUT", executionSlot: 1, executionGeneration: 7, placementState: "in_window"}
	primary.runner.mu.Unlock()

	primary.sweepExpiredPrimaryGrants(context.Background())
	if got := stub.terminated.Load(); got != 1 {
		t.Fatalf("sweep ended the dead worker term %d times, want 1", got)
	}

	// Inside the headroom the sweep leaves the term alone.
	stub.terminated.Store(0)
	stub.state.ExpiresAt = time.Now().UTC()
	primary.sweepExpiredPrimaryGrants(context.Background())
	if got := stub.terminated.Load(); got != 0 {
		t.Fatalf("sweep ended a term still inside the fence headroom (%d)", got)
	}
}
