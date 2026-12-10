package api

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func newReauditAutoscalerServer(t *testing.T, deployedStandbys int, settingStandbys int, state storage.ControllerScaleState, live []storage.ControllerInstanceRecord) (*Server, *wp4ScaleOutFakeStore, *wp4FakeKubeRestarter) {
	t.Helper()
	baseStore, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "reaudit-autoscaler.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = baseStore.Close() })
	fakeStore := &wp4ScaleOutFakeStore{SQLiteStore: baseStore, scaleState: state, liveControllers: live}
	kube := &wp4FakeKubeRestarter{}
	srv := NewServer(ServerConfig{
		Store:               fakeStore,
		ScaleOutEnabled:     true,
		ScaleOutAutoscaling: true,
		ScaleOutMaxSlots:    4,
		ScaleOutStandbys:    deployedStandbys,
		KubeRestarter:       kube,
		K8sRestart:          K8sRestartSettings{Enabled: true, Namespace: "apexload"},
	})
	srv.controllerID = "ctrl-0"
	srv.leadership = newExecutionLeadership(nil, "ctrl-0")
	srv.leadership.leader.Store(true)
	t.Cleanup(srv.leadership.relinquish)
	srv.runner.leadership = srv.leadership
	settings := srv.runner.GetSystemSettings()
	standbys := settingStandbys
	settings.ControllerScaling.Standbys = &standbys
	if _, err := srv.runner.UpdateSystemSettings(settings); err != nil {
		t.Fatalf("UpdateSystemSettings: %v", err)
	}
	return srv, fakeStore, kube
}

// TestReauditSO74NoRetirementBelowDeployedFloor: with the standby setting
// below the deployed count, the autoscaler's floor (KEDA minReplicaCount,
// from the deployed standbys) keeps every pod; a standby retired below it
// would never be removed.
func TestReauditSO74NoRetirementBelowDeployedFloor(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	live := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-sb-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb-b", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second)},
	}
	srv, _, kube := newReauditAutoscalerServer(t, 2, 0, storage.ControllerScaleState{DesiredSlots: 1}, live)
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
	}
	kube.mu.Unlock()
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", err)
	}
	if st.RetiringInstanceID != "" {
		t.Fatalf("SO-74: retired %q below the deployed floor of 3 replicas (setting standbys=0, deployed standbys=2)", st.RetiringInstanceID)
	}
}

// TestReauditSO74RetiringStandbyUnretiredAfterTimeout: a standby retired but
// never removed (its pod stays) is un-retired after a bounded time.
func TestReauditSO74RetiringStandbyUnretiredAfterTimeout(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	live := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-sb-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb-b", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second)},
	}
	srv, fake, kube := newReauditAutoscalerServer(t, 0, 0, storage.ControllerScaleState{DesiredSlots: 1}, live)
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
	}
	kube.mu.Unlock()
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", err)
	}
	retiring := st.RetiringInstanceID
	if retiring == "" {
		t.Fatal("expected a surplus standby to be marked retiring above the floor")
	}
	// The pod is never removed (it stays Ready and live).
	for _, at := range []time.Duration{time.Minute, 3 * time.Minute} {
		st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(at))
		if err != nil {
			t.Fatalf("evaluateScaleOutOnce(+%s): %v", at, err)
		}
		if st.RetiringInstanceID != retiring {
			t.Fatalf("retirement of %q dropped early at +%s (now %q)", retiring, at, st.RetiringInstanceID)
		}
	}
	st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(retiringStandbyRemovalTimeout+time.Minute))
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce(after timeout): %v", err)
	}
	if st.RetiringInstanceID != "" {
		t.Fatalf("SO-74: standby %q still retiring %s after it was marked, though its pod was never removed", st.RetiringInstanceID, retiringStandbyRemovalTimeout+time.Minute)
	}
	fake.mu.Lock()
	persisted := fake.scaleState.RetiringInstanceID
	fake.mu.Unlock()
	if persisted != "" {
		t.Fatalf("un-retirement not persisted: %q", persisted)
	}
}

// TestReauditSO75DrainHoldTracksRunningPodsWithoutRatchet: during a drain,
// the held replica count follows the running pods each tick. A Pending
// replacement for an evicted pod does not raise it, and it comes back down.
func TestReauditSO75DrainHoldTracksRunningPodsWithoutRatchet(t *testing.T) {
	now := time.Now().UTC()
	slot0, slot1 := 0, 1
	live := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-1", ExecutionSlot: &slot1, State: "draining", LoadScoreMilli: 100, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second)},
	}
	state := storage.ControllerScaleState{DesiredSlots: 2, DrainingSlots: []int{1}, LastScaleInAt: &now}
	srv, fake, kube := newReauditAutoscalerServer(t, 1, 1, state, live)
	fake.mu.Lock()
	fake.slotEmptiness = map[int]storage.WorkerSlotEmptiness{1: {Slot: 1, ActiveTests: 1, LiveLease: true}}
	fake.mu.Unlock()
	setPods := func(pods ...KubePodRef) {
		kube.mu.Lock()
		kube.pods = pods
		kube.mu.Unlock()
	}
	running := func(name string) KubePodRef {
		return KubePodRef{Name: name, Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"}
	}
	setPods(running("ctrl-0"), running("ctrl-1"), running("ctrl-sb-a"))
	st, err := srv.evaluateScaleOutOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("evaluateScaleOutOnce: %v", err)
	}
	base := st.HeldDesiredReplicas
	if base < 3 {
		t.Fatalf("drain hold = %d, want >= 3 running pods", base)
	}
	// The standby pod is evicted: its object is Failed and a replacement is Pending.
	for i := 0; i < 4; i++ {
		setPods(running("ctrl-0"), running("ctrl-1"),
			KubePodRef{Name: "ctrl-sb-a", Phase: "Failed", OwnerReplicaSetUID: "rs-1"},
			KubePodRef{Name: "ctrl-sb-new", Phase: "Pending", OwnerReplicaSetUID: "rs-1"},
			KubePodRef{Name: "ctrl-sb-new2", Phase: "Pending", OwnerReplicaSetUID: "rs-1"})
		st, err = srv.evaluateScaleOutOnce(context.Background(), now.Add(time.Duration(i+1)*time.Second))
		if err != nil {
			t.Fatalf("evaluateScaleOutOnce(evicted %d): %v", i, err)
		}
		if st.HeldDesiredReplicas > base {
			t.Fatalf("SO-75: drain hold rose to %d (from %d) on Pending replacement pods", st.HeldDesiredReplicas, base)
		}
	}
}

// TestReauditSO74RetirementStopsAfterRepeatedFailures: when retired standbys
// are repeatedly not removed (KEDA's real floor is above the computed one),
// the primary stops retiring after retireMaxConsecutiveFailures instead of
// cycling retire / un-retire forever.
func TestReauditSO74RetirementStopsAfterRepeatedFailures(t *testing.T) {
	now := time.Now().UTC()
	slot0 := 0
	live := []storage.ControllerInstanceRecord{
		{ID: "ctrl-0", ExecutionSlot: &slot0, State: "accepting", LoadScoreMilli: 100, StartedAt: now},
		{ID: "ctrl-sb-a", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(time.Second)},
		{ID: "ctrl-sb-b", State: "standby", LoadScoreMilli: 20, StartedAt: now.Add(2 * time.Second)},
	}
	srv, _, kube := newReauditAutoscalerServer(t, 0, 0, storage.ControllerScaleState{DesiredSlots: 1}, live)
	kube.mu.Lock()
	kube.pods = []KubePodRef{
		{Name: "ctrl-0", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-a", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
		{Name: "ctrl-sb-b", Phase: "Running", Ready: true, OwnerReplicaSetUID: "rs-1"},
	}
	kube.mu.Unlock()
	at := now
	tick := func() storage.ControllerScaleState {
		t.Helper()
		st, err := srv.evaluateScaleOutOnce(context.Background(), at)
		if err != nil {
			t.Fatalf("evaluateScaleOutOnce(%s): %v", at.Sub(now), err)
		}
		return st
	}
	for cycle := 1; cycle <= retireMaxConsecutiveFailures; cycle++ {
		if st := tick(); st.RetiringInstanceID == "" {
			t.Fatalf("cycle %d: expected a surplus standby to be marked retiring", cycle)
		}
		at = at.Add(retiringStandbyRemovalTimeout + time.Minute)
		if st := tick(); st.RetiringInstanceID != "" {
			t.Fatalf("cycle %d: standby %q not un-retired after the bound", cycle, st.RetiringInstanceID)
		}
		at = at.Add(2*retiringStandbyRemovalTimeout + time.Minute)
	}
	for i := 0; i < 3; i++ {
		if st := tick(); st.RetiringInstanceID != "" {
			t.Fatalf("SO-74: retired %q again after %d consecutive failed retirements", st.RetiringInstanceID, retireMaxConsecutiveFailures)
		}
		at = at.Add(retiringStandbyRemovalTimeout + time.Minute)
	}
	// The stop is not for process life: after the cool-off it retries.
	at = at.Add(retireStopCoolOff)
	if st := tick(); st.RetiringInstanceID == "" {
		t.Fatalf("retirement still stopped %s after it stopped", retireStopCoolOff)
	}
}

// TestReauditSO74RetirementStopClearsOnFloorChange: a stopped retirement
// resumes at once when the computed floor or the standby setting changes.
func TestReauditSO74RetirementStopClearsOnFloorChange(t *testing.T) {
	srv := &Server{}
	now := time.Now().UTC()
	key := retireFloorKey{deployedFloor: 3, standbys: 2}
	for i := 0; i < retireMaxConsecutiveFailures; i++ {
		srv.commitRetireOutcome("", retireOutcomeUnretired, key, now)
	}
	later := now.Add(3 * retiringStandbyRemovalTimeout)
	if !srv.retireSuppressed(later, key) {
		t.Fatal("retirement not stopped after repeated failures")
	}
	if srv.retireSuppressed(later, retireFloorKey{deployedFloor: 3, standbys: 1}) {
		t.Fatal("SO-74: retirement stayed stopped after the standby setting changed")
	}
	if srv.retireFailures != 0 {
		t.Fatalf("failure count not reset on resume: %d", srv.retireFailures)
	}
}
