package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

type errListInstancesStore struct {
	*wp32LaunchSlotStore
}

func (e *errListInstancesStore) ListLiveControllerInstancesContext(context.Context) ([]storage.ControllerInstanceRecord, error) {
	return nil, errors.New("registry read error")
}

func TestR2FixedModeStandbyReserveAndOrphanRecovery(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r2-so10.db"))
	makeNode := func(id string) *Server {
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
		t.Cleanup(func() {
			if srv.leadership != nil {
				srv.leadership.relinquish()
			}
		})
		return srv
	}

	ctrl0 := makeNode("r2-fixed-0")
	ctrl1 := makeNode("r2-fixed-1")
	ctrl2 := makeNode("r2-fixed-2")

	// Heartbeat all 3 live fixed-mode controllers before contention.
	for _, s := range []*Server{ctrl0, ctrl1, ctrl2} {
		if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", s.controllerID, err)
		}
	}

	// ctrl0 claims slot 0, ctrl1 claims slot 1; ctrl2 must stay a warm standby (3 live - 1 standby = slots 0..1).
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: ctrl0}, 0)
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: ctrl1}, 1)
	ctrl2.leadership.tick()
	if ctrl2.isExecutionLeader() {
		t.Fatalf("ctrl2 took slot %d despite fixed-mode standbys=1 reserve", ctrl2.leadership.slot())
	}
	// SO-61: a standby reports noExecutionSlot (it used to report 0 and so
	// passed "is slot 0" checks); it never leaks the scan cursor either.
	if got := ctrl2.leadership.slot(); got != noExecutionSlot {
		t.Fatalf("standby leadership.slot() = %d, want noExecutionSlot (never leak scan cursor)", got)
	}

	// When ctrl0 steps down and marks itself retiring, ctrl2 takes slot 0.
	ctrl0.leadership.relinquish()
	if recs, err := store.ListLiveControllerInstancesContext(context.Background()); err == nil {
		for _, rec := range recs {
			if rec.ID == ctrl0.controllerID {
				rec.State = "retiring"
				rec.ExecutionSlot = nil
				rec.HeartbeatAt = time.Now().UTC()
				if _, upErr := store.UpsertControllerInstanceContext(context.Background(), rec, time.Minute); upErr != nil {
					t.Fatalf("mark ctrl0 retiring: %v", upErr)
				}
			}
		}
	}
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: ctrl2}, 0)

	// Re-register ctrl1 and ctrl2 with their active slots. With ctrl0 retiring and 3 non-retiring
	// controllers (ctrl1, ctrl2, ctrl3), allowedSlots = 2 (slots 0..1), so ctrl3 must stay standby
	// while slot 2 is empty.
	ctrl3 := makeNode("r2-fixed-3")
	for _, s := range []*Server{ctrl1, ctrl2, ctrl3} {
		if err := s.registerControllerInstanceOnce(context.Background()); err != nil {
			t.Fatalf("registerControllerInstanceOnce(%s): %v", s.controllerID, err)
		}
	}
	ctrl3.leadership.tick()
	if ctrl3.isExecutionLeader() {
		t.Fatalf("ctrl3 took slot %d while slot 2 was empty under fixed-mode standbys=1", ctrl3.leadership.slot())
	}

	// While slot 1 is held in ManualDrainSlots (draining before retirement), slot 2 must remain
	// blocked to preserve the warm standby; once slot 1 is unheld and in RetiredSlots, slot 2
	// becomes the 2nd active ordinal and is permitted while slot 3 remains blocked.
	ctrl3.scaleOutStateMu.Lock()
	ctrl3.scaleOutState = storage.ControllerScaleState{ManualDrainSlots: []int{1}}
	ctrl3.scaleOutStateLoaded = true
	ctrl3.scaleOutStateMu.Unlock()
	if !ctrl3.fixedModeStandbyReserveBlocksSlot(2) {
		t.Fatal("fixedModeStandbyReserveBlocksSlot(2) = false while slot 1 is held in ManualDrainSlots, want blocked true")
	}

	ctrl1.leadership.relinquish()
	if recs, err := store.ListLiveControllerInstancesContext(context.Background()); err == nil {
		for _, rec := range recs {
			if rec.ID == ctrl1.controllerID {
				rec.ExecutionSlot = nil
				rec.State = "standby"
				rec.HeartbeatAt = time.Now().UTC()
				if _, upErr := store.UpsertControllerInstanceContext(context.Background(), rec, time.Minute); upErr != nil {
					t.Fatalf("clear ctrl1 slot: %v", upErr)
				}
			}
		}
	}
	ctrl3.scaleOutStateMu.Lock()
	ctrl3.scaleOutState = storage.ControllerScaleState{RetiredSlots: []int{1}}
	ctrl3.scaleOutStateLoaded = true
	ctrl3.scaleOutStateMu.Unlock()
	if ctrl3.fixedModeStandbyReserveBlocksSlot(2) {
		t.Fatal("fixedModeStandbyReserveBlocksSlot(2) = true when slot 1 is unheld and in RetiredSlots")
	}
	if !ctrl3.fixedModeStandbyReserveBlocksSlot(3) {
		t.Fatal("fixedModeStandbyReserveBlocksSlot(3) = false, want standby reserve block for 3rd active ordinal")
	}
	ctrl3.scaleOutStateMu.Lock()
	ctrl3.scaleOutState = storage.ControllerScaleState{}
	ctrl3.scaleOutStateMu.Unlock()
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: ctrl1}, 1)
	if err := ctrl1.registerControllerInstanceOnce(context.Background()); err != nil {
		t.Fatalf("re-register ctrl1: %v", err)
	}

	// Registry read error must fail closed for standby-reserve worker slots.
	errSrv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 &errListInstancesStore{wp32LaunchSlotStore: store},
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutAutoscaling:   false,
		ScaleOutMaxSlots:      8,
		ScaleOutStandbys:      1,
	})
	if !errSrv.fixedModeStandbyReserveBlocksSlot(1) {
		t.Fatal("fixedModeStandbyReserveBlocksSlot(1) = false on registry read error, want fail-closed true")
	}

	// Once slot 2 holds orphaned work, even the standby-reserved slot 2 is contended for orphan recovery.
	now := time.Now().UTC()
	if err := store.SaveTest(&storage.TestRecord{
		ID:             "r2-orphan-slot2",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Orphan Slot 2 Run",
		Status:         "RUNNING",
		StartTime:      now,
		ExecutionSlot:  2,
		PlacementState: "in_window",
		TotalVUsers:    1,
	}); err != nil {
		t.Fatalf("SaveTest orphan: %v", err)
	}
	store.qmu.Lock()
	store.placements["r2-orphan-slot2"] = wp32PlacementOverlay{
		ExecutionSlot:  2,
		PlacementState: "in_window",
	}
	store.qmu.Unlock()
	ctrl3.orphanRecoveryCacheMu.Lock()
	ctrl3.orphanRecoveryCache = nil
	ctrl3.orphanRecoveryCacheMu.Unlock()
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: ctrl3}, 2)
}

func TestR2VacantWorkerSlotFleetsSkipsActiveExpiredSlot(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "ns/apexload-test")
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r2-so45.db"))
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      3,
	})
	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
	})
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 0)

	// Seed an active running test on expired/vacant slot 1; slot 2 is empty and expired.
	if err := store.SaveTest(&storage.TestRecord{
		ID:             "r2-slot1-active",
		ProjectID:      storage.DefaultProjectID,
		Name:           "Continue-Policy Worker Run",
		Status:         "RUNNING",
		StartTime:      time.Now().UTC(),
		ExecutionSlot:  1,
		PlacementState: "in_window",
		TotalVUsers:    2,
	}); err != nil {
		t.Fatalf("SaveTest: %v", err)
	}
	store.qmu.Lock()
	store.placements["r2-slot1-active"] = wp32PlacementOverlay{
		ExecutionSlot:  1,
		PlacementState: "in_window",
	}
	store.qmu.Unlock()

	vacant := srv.vacantWorkerSlotFleets(time.Now().UTC())
	if len(vacant) != 1 || vacant[0] != "ns/apexload-test-slot-2" {
		t.Fatalf("vacantWorkerSlotFleets = %v, want [ns/apexload-test-slot-2] (slot-1 holds active work)", vacant)
	}
}

func TestR2WorkerWrappingKeyRefusalUsesActualSlotLease(t *testing.T) {
	store := newMultiSlotMemoryLeaseStore(t, "r2-so52.db")

	// Slot 0 is held by primary; worker leads slot 1.
	primaryL := newSlotExecutionLeadership(store, "r2-primary-52", 0)
	workerL := newSlotExecutionLeadership(store, "r2-worker-52", 1)
	workerL.setMaxSlots(3)

	blocked := false
	pendingRefusal := false
	workerL.setLeadingRefusalHooks(
		func() bool { return pendingRefusal },
		func() { blocked = true },
	)

	primaryL.tick()
	workerL.tick()
	if !primaryL.IsLeader() || !workerL.IsLeader() || workerL.slot() != 1 {
		t.Fatalf("initial leaders: primary=(%v,%d) worker=(%v,%d)", primaryL.IsLeader(), primaryL.slot(), workerL.IsLeader(), workerL.slot())
	}

	// Worker observes a wrapping-key refusal while leading slot 1 and transitions to follower.
	workerL.withLeadingForRefusal(func(leading bool) {
		if !leading {
			t.Fatal("expected worker to be leading when recording refusal")
		}
		pendingRefusal = true
	})
	workerL.mu.Lock()
	workerL.transitionToFollowerLocked()
	workerL.setTargetSlotLocked(0)
	workerL.mu.Unlock()
	waitForLossCallbacks(t, workerL)
	waitForQueuedReleases(t, workerL)
	if err := store.ReleaseSchedulerLease("controller-execution-slot-1", workerL.leaseOwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease: %v", err)
	}

	// Rescanning from slot 0 sees primary holding slot 0, so it must inspect slot 1
	// (where its own expired token remains) and NOT block itself!
	workerL.tick()
	if blocked {
		t.Fatal("SO-52: worker blocked itself against primary slot-0 holder after slot-1 wrapping-key refusal")
	}
	if !workerL.IsLeader() || workerL.slot() != 1 {
		t.Fatalf("expected worker to re-acquire slot 1, got leader=%v slot=%d", workerL.IsLeader(), workerL.slot())
	}

	// Now step down again, let a DIFFERENT peer acquire slot 1, and verify worker DOES block.
	workerL.mu.Lock()
	workerL.transitionToFollowerLocked()
	workerL.setTargetSlotLocked(0)
	workerL.mu.Unlock()
	waitForLossCallbacks(t, workerL)
	waitForQueuedReleases(t, workerL)
	if err := store.ReleaseSchedulerLease("controller-execution-slot-1", workerL.leaseOwnerID); err != nil {
		t.Fatalf("ReleaseSchedulerLease(2): %v", err)
	}
	peerL := newSlotExecutionLeadership(store, "r2-peer-52", 1)
	peerL.tick()
	if !peerL.IsLeader() || peerL.slot() != 1 {
		t.Fatalf("peer failed to acquire slot 1: %v %d", peerL.IsLeader(), peerL.slot())
	}

	workerL.tick()
	if !blocked {
		t.Fatal("expected worker to block once another controller took over its previously led slot 1")
	}
	primaryL.relinquish()
	peerL.relinquish()
	workerL.relinquish()
}

type liveLeaseTOCTOUStore struct {
	*wp32LaunchSlotStore
	interceptSlot int
}

func (s *liveLeaseTOCTOUStore) CheckWorkerSlotEmptinessContext(ctx context.Context, slot int) (storage.WorkerSlotEmptiness, error) {
	emp, err := s.wp32LaunchSlotStore.CheckWorkerSlotEmptinessContext(ctx, slot)
	if err == nil && slot == s.interceptSlot {
		emp.LiveLease = true
	}
	return emp, err
}

func TestR2VacantWorkerSlotFleetsSkipsLiveLeaseInEmptinessCheck(t *testing.T) {
	t.Setenv("APEXLOAD_FLEET_ID", "ns/apexload-test")
	base := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "r2-so45-toctou.db"))
	store := &liveLeaseTOCTOUStore{wp32LaunchSlotStore: base, interceptSlot: 1}
	srv := NewServer(ServerConfig{
		Addr:                  "127.0.0.1:0",
		Store:                 store,
		HAExecutionLeadership: true,
		ScaleOutEnabled:       true,
		ScaleOutMaxSlots:      3,
	})
	t.Cleanup(func() {
		if srv.leadership != nil {
			srv.leadership.relinquish()
		}
	})
	acquireAndAwaitWP24Slot(t, &wp24TestNode{srv: srv}, 0)

	vacant := srv.vacantWorkerSlotFleets(time.Now().UTC())
	if len(vacant) != 1 || vacant[0] != "ns/apexload-test-slot-2" {
		t.Fatalf("vacantWorkerSlotFleets = %v, want [ns/apexload-test-slot-2] (slot-1 LiveLease TOCTOU must skip)", vacant)
	}
}
