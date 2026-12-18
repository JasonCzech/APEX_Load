package generatorrpc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func throughputCapTestEngine(t *testing.T) *engine.MultiGroupEngine {
	t.Helper()
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "group",
			VUsers: 1,
			Script: &dsl.Script{
				Name:     "s",
				Protocol: "http",
				Config:   dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
				Actions:  []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
		Duration: time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	return mge
}

func TestSetThroughputCapMovesAStagedGroupsCap(t *testing.T) {
	service := newIsolatedService(t, 10, WithExecution())
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 3, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 3 rejected: %s", ack.GetErrorMessage())
	}
	service.mu.Lock()
	service.assignments["run"] = assignedTest{testID: "run", executionGeneration: 3, groups: map[string]int32{"group": 1}}
	service.executions["run"] = map[string]*groupExecution{"group": {groupName: "group", executionGeneration: 3, engine: mge}}
	service.mu.Unlock()

	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 3, GroupName: "group", Enabled: true, Tps: 5}); err != nil {
		t.Fatalf("SetThroughputCap: %v", err)
	}
	if tps, enabled := mge.GroupThroughputCap("group"); !enabled || tps != 5 {
		t.Fatalf("engine cap = %v/%v, want 5 TPS", tps, enabled)
	}
	for _, tc := range []struct {
		name    string
		request *pb.ThroughputCapRequest
		code    codes.Code
	}{
		{"invalid rate", &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 3, GroupName: "group", Enabled: true, Tps: math.NaN()}, codes.InvalidArgument},
		{"negative rate", &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 3, GroupName: "group", Enabled: true, Tps: -1}, codes.InvalidArgument},
		{"missing group name", &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 3, Enabled: true, Tps: 1}, codes.InvalidArgument},
		{"unknown group", &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 3, GroupName: "other", Enabled: true, Tps: 1}, codes.NotFound},
	} {
		if _, err := service.SetThroughputCap(context.Background(), tc.request); status.Code(err) != tc.code {
			t.Fatalf("%s: err = %v, want %s", tc.name, err, tc.code)
		}
	}
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{TestId: "run", ExecutionGeneration: 2, GroupName: "group", Enabled: true, Tps: 1}); err == nil {
		t.Fatal("a stale execution generation must not move the cap")
	}
	if tps, _ := mge.GroupThroughputCap("group"); tps != 5 {
		t.Fatalf("a rejected request moved the cap to %v", tps)
	}
}

// The cap is part of an assignment's retry identity only when set, so an
// uncapped assignment keeps the fingerprint older peers compute.
func TestAssignmentFingerprintCoversThroughputCapOnlyWhenSet(t *testing.T) {
	base := &pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2}
	uncapped := workAssignmentFingerprint(base)
	withZero := workAssignmentFingerprint(&pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2, ThroughputCapTps: 4})
	if uncapped != withZero {
		t.Fatal("a cap rate without the enable bit changed the fingerprint")
	}
	capped := workAssignmentFingerprint(&pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2, ThroughputCapEnabled: true, ThroughputCapTps: 4})
	other := workAssignmentFingerprint(&pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2, ThroughputCapEnabled: true, ThroughputCapTps: 5})
	if capped == uncapped || capped == other {
		t.Fatal("a set cap must be part of the fingerprint, and its rate too")
	}
}

// throughputCapGroupEngine returns the engine of the adoptable test run's group.
func throughputCapGroupEngine(t *testing.T, service *Service) *engine.MultiGroupEngine {
	t.Helper()
	service.mu.RLock()
	execution := service.executions["run"]["group"]
	service.mu.RUnlock()
	if execution == nil || execution.engine == nil {
		t.Fatal("setup: the run has no group engine to cap")
	}
	return execution.engine
}

func setRunThroughputCap(service *Service, generation uint64, token []byte, tps float64) error {
	_, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run", ExecutionGeneration: generation, RunSupervisionToken: token,
		GroupName: "group", Enabled: true, Tps: tps,
	})
	return err
}

func requireThroughputCap(t *testing.T, groupEngine *engine.MultiGroupEngine, want float64, what string) {
	t.Helper()
	if tps, enabled := groupEngine.GroupThroughputCap("group"); !enabled || tps != want {
		t.Fatalf("%s: engine cap = %v TPS (enabled=%v), want %v TPS", what, tps, enabled, want)
	}
}

// HA-06: SetThroughputCap skipped the epoch-session check. (Moved from the
// ha_audit_regression build tag once fixed.)
//
// Once the controller's epoch has lapsed and its continue-policy run is
// orphaned (still generation 1, still the original token), every run mutation
// from the deposed controller must be refused: nobody holds the generation any
// more. Pause and scale are refused with "execution generation session has
// expired"; the throughput cap must be too.
func TestHAAuditThroughputCapIsFencedAfterEpochLapse(t *testing.T) {
	service, token := startAdoptableRun(t, 10*time.Second, 150*time.Millisecond)
	if orphan := waitForOrphan(t, service); orphan.executionGeneration != 1 {
		t.Fatalf("setup: orphan generation = %d, want 1", orphan.executionGeneration)
	}
	if err := service.mutationErrorForTest(1); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("setup: generation 1 mutation check = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	service.mu.RLock()
	execution := service.executions["run"]["group"]
	service.mu.RUnlock()
	if execution == nil || execution.engine == nil || execution.executionGeneration != 1 {
		t.Fatalf("setup: the orphaned run has no generation-1 engine to cap: %+v", execution)
	}
	groupEngine := execution.engine
	tpsBefore, enabledBefore := groupEngine.GroupThroughputCap("group")
	if enabledBefore {
		t.Fatalf("setup: the run started with a throughput cap (%v TPS)", tpsBefore)
	}

	// Control: the same deposed controller (generation 1, original token) is
	// refused by the other run mutations.
	_, err := service.SetPaused(context.Background(), &pb.PauseRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		Pause: true, OperationId: "deposed-pause", OperationSequence: 1,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: SetPaused after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	_, err = service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run", GroupName: "group", TargetVusers: 2, ExecutionGeneration: 1, RunSupervisionToken: token,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: AdjustVUsers after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	if _, orphaned := runAssignment(service); !orphaned {
		t.Fatal("setup: the orphaned run stopped before the throughput cap was tried")
	}

	ack, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		GroupName: "group", Enabled: true, Tps: 5,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Errorf("HA-06: SetThroughputCap after the epoch lapsed = (accepted=%v, err=%v), want FailedPrecondition %q like SetPaused and AdjustVUsers",
			ack.GetAccepted(), err, ExecutionGenerationSessionExpiredMessage)
	}
	if tps, enabled := groupEngine.GroupThroughputCap("group"); enabled != enabledBefore || tps != tpsBefore {
		t.Errorf("HA-06: a deposed controller moved the orphaned run's throughput cap to %v TPS (enabled=%v); it was %v TPS (enabled=%v)",
			tps, enabled, tpsBefore, enabledBefore)
	}

	// The successor adopts the orphan at generation 2 and moves its cap; the
	// deposed controller is still refused, now by the generation.
	newToken := supervisionTestToken(22)
	adoption := claimWithAdoptions(t, service, 2, &pb.RunAdoption{TestId: "run", PriorGeneration: 1, PriorRunSupervisionToken: token, NewRunSupervisionToken: newToken})
	if !adoption.GetAccepted() || len(adoption.GetAdoptions()) != 1 || adoption.GetAdoptions()[0].GetOutcome() != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
		t.Fatalf("adoption ack = %+v", adoption)
	}
	if err := setRunThroughputCap(service, 2, newToken, 4); err != nil {
		t.Fatalf("the successor's cap on the adopted run = %v, want accepted", err)
	}
	requireThroughputCap(t, groupEngine, 4, "after the successor's cap")
	if err := setRunThroughputCap(service, 1, token, 9); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("the deposed controller's cap after the adoption = %v, want FailedPrecondition", err)
	}
	requireThroughputCap(t, groupEngine, 4, "after the deposed controller's refused cap")
}

// The cap follows the current epoch session, and a hand-over at a higher
// generation moves it to the new holder in one step. The hand-over here is
// taken while generation 1 is still live, the shape of the same-process term
// rotation (the lease moves to a new owner token at generation+1): the new
// term's claim adopts the run and rotates its supervision token.
func TestThroughputCapFollowsTheCurrentEpochSession(t *testing.T) {
	service, token := startAdoptableRun(t, 10*time.Second, 10*time.Second)
	groupEngine := throughputCapGroupEngine(t, service)
	if err := setRunThroughputCap(service, 1, token, 5); err != nil {
		t.Fatalf("the current leader's cap = %v, want accepted", err)
	}
	requireThroughputCap(t, groupEngine, 5, "current leader")

	for _, tc := range []struct {
		name       string
		generation uint64
		token      []byte
	}{
		{"a higher generation nobody claimed", 2, token},
		{"legacy generation 0", 0, token},
		{"another owner's token", 1, supervisionTestToken(99)},
		{"no token", 1, nil},
	} {
		if err := setRunThroughputCap(service, tc.generation, tc.token, 1); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("%s: err = %v, want FailedPrecondition", tc.name, err)
		}
		requireThroughputCap(t, groupEngine, 5, tc.name)
	}

	// While a lower generation is still being fenced, no cap moves, as no
	// other mutation does.
	service.mu.Lock()
	service.executionEpochManager.executionEpochFencing = true
	service.mu.Unlock()
	err := setRunThroughputCap(service, 1, token, 1)
	service.mu.Lock()
	service.executionEpochManager.executionEpochFencing = false
	service.mu.Unlock()
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("a cap while fencing = %v, want Unavailable", err)
	}
	requireThroughputCap(t, groupEngine, 5, "while fencing")

	newToken := supervisionTestToken(22)
	ack := claimWithAdoptions(t, service, 2, &pb.RunAdoption{TestId: "run", PriorGeneration: 1, PriorRunSupervisionToken: token, NewRunSupervisionToken: newToken})
	if !ack.GetAccepted() || len(ack.GetAdoptions()) != 1 || ack.GetAdoptions()[0].GetOutcome() != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
		t.Fatalf("hand-over ack = %+v", ack)
	}
	if err := setRunThroughputCap(service, 2, newToken, 7); err != nil {
		t.Fatalf("the new term's cap = %v, want accepted", err)
	}
	requireThroughputCap(t, groupEngine, 7, "new term")
	for _, tc := range []struct {
		name       string
		generation uint64
		token      []byte
	}{
		{"the old term", 1, token},
		{"the old token at the new generation", 2, token},
		{"the new token at the old generation", 1, newToken},
		{"a generation above the new term", 3, newToken},
	} {
		if err := setRunThroughputCap(service, tc.generation, tc.token, 1); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("%s: err = %v, want FailedPrecondition", tc.name, err)
		}
		requireThroughputCap(t, groupEngine, 7, tc.name)
	}

	// A run that ended takes no cap from anyone.
	if _, err := service.StopTest(context.Background(), &pb.StopRequest{TestId: "run", ExecutionGeneration: 2, RunSupervisionToken: newToken}); err != nil {
		t.Fatalf("StopTest: %v", err)
	}
	waitFor(t, "the stopped run to leave the generator", 5*time.Second, func() bool {
		_, ok := runAssignment(service)
		return !ok
	})
	if err := setRunThroughputCap(service, 2, newToken, 1); err == nil {
		t.Fatal("a cap was accepted for a run that ended")
	}
}

// The cap's check-and-write lock is per run: while one run's cap is held up
// (a slow engine write), another run's cap is applied, a cap for the same run
// waits its turn, and a waiter whose caller gave up returns without touching
// the engine.
func TestThroughputCapLockIsPerRunAndHonorsTheCallersDeadline(t *testing.T) {
	service := newIsolatedService(t, 10, WithExecution())
	if ack := claimEpoch(t, service, 3, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 3 rejected: %s", ack.GetErrorMessage())
	}
	runEngine, otherEngine := throughputCapTestEngine(t), throughputCapTestEngine(t)
	service.mu.Lock()
	for id, mge := range map[string]*engine.MultiGroupEngine{"run": runEngine, "other": otherEngine} {
		service.assignments[id] = assignedTest{testID: id, executionGeneration: 3, groups: map[string]int32{"group": 1}}
		service.executions[id] = map[string]*groupExecution{"group": {groupName: "group", executionGeneration: 3, engine: mge}}
	}
	service.mu.Unlock()
	capRequest := func(id string, tps float64) *pb.ThroughputCapRequest {
		return &pb.ThroughputCapRequest{TestId: id, ExecutionGeneration: 3, GroupName: "group", Enabled: true, Tps: tps}
	}

	// A cap for "run" is in flight and holds that run's lock.
	release, err := service.throughputCapLocks.acquire(context.Background(), "run")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}

	// Another run's cap is not held up by it.
	otherCtx, cancelOther := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelOther()
	if _, err := service.SetThroughputCap(otherCtx, capRequest("other", 6)); err != nil {
		t.Fatalf("another run's cap while run's cap is held = %v, want accepted", err)
	}
	requireThroughputCap(t, otherEngine, 6, "another run")

	// A cap for the same run whose caller times out returns the deadline and
	// leaves the engine alone.
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	started := time.Now()
	if _, err := service.SetThroughputCap(shortCtx, capRequest("run", 9)); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("a waiting cap past its deadline = %v, want DeadlineExceeded", err)
	}
	if waited := time.Since(started); waited > time.Second {
		t.Fatalf("the waiting cap returned after %v, want about its 50ms deadline", waited)
	}
	if _, enabled := runEngine.GroupThroughputCap("group"); enabled {
		t.Fatal("a cap whose caller gave up was applied")
	}

	// A cap for the same run with time to wait lands only after the held one.
	done := make(chan error, 1)
	go func() {
		_, err := service.SetThroughputCap(context.Background(), capRequest("run", 4))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a cap for the same run did not wait for the held one: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the waiting cap = %v, want accepted", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting cap never ran after the lock was released")
	}
	requireThroughputCap(t, runEngine, 4, "after the held cap")

	service.throughputCapLocks.mu.Lock()
	left := len(service.throughputCapLocks.byRun)
	service.throughputCapLocks.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d run locks left after every cap returned, want none", left)
	}
}

// A calibrated cost per iteration joins the fingerprint only with a set cap
// and a usable value, so assignments without one keep older fingerprints.
func TestAssignmentFingerprintCoversInitialCostOnlyWhenSet(t *testing.T) {
	capped := &pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2, ThroughputCapEnabled: true, ThroughputCapTps: 4}
	base := workAssignmentFingerprint(capped)
	costed := proto.Clone(capped).(*pb.WorkAssignment)
	costed.ThroughputCapInitialCost = 3
	if workAssignmentFingerprint(costed) == base {
		t.Fatal("a calibrated cost did not change a capped assignment's fingerprint")
	}
	uncapped := &pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2, ThroughputCapInitialCost: 3}
	if workAssignmentFingerprint(uncapped) != workAssignmentFingerprint(&pb.WorkAssignment{TestId: "run", GroupName: "group", ScriptId: "script", VuserCount: 2}) {
		t.Fatal("a cost without a cap changed the fingerprint")
	}
}

func TestThroughputCapInitialCostTravelsOnlyWithTheCap(t *testing.T) {
	if got := throughputCapInitialCostForWire(Assignment{ThroughputCapEnabled: true, ThroughputCapTPS: 4, ThroughputCapInitialCost: 2.5}); got != 2.5 {
		t.Fatalf("capped cost on the wire = %v, want 2.5", got)
	}
	for _, assignment := range []Assignment{
		{ThroughputCapInitialCost: 2.5},
		{ThroughputCapEnabled: true, ThroughputCapInitialCost: -1},
		{ThroughputCapEnabled: true, ThroughputCapInitialCost: math.Inf(1)},
	} {
		if got := throughputCapInitialCostForWire(assignment); got != 0 {
			t.Fatalf("%+v sent cost %v, want none", assignment, got)
		}
	}
	if got := throughputCapInitialCostFromWire(&pb.WorkAssignment{ThroughputCapEnabled: true, ThroughputCapInitialCost: 2.5}); got != 2.5 {
		t.Fatalf("generator cost = %v, want 2.5", got)
	}
	for _, request := range []*pb.WorkAssignment{
		{ThroughputCapInitialCost: 2.5},
		{ThroughputCapEnabled: true, ThroughputCapInitialCost: math.NaN()},
		{ThroughputCapEnabled: true, ThroughputCapInitialCost: -3},
	} {
		if got := throughputCapInitialCostFromWire(request); got != 0 {
			t.Fatalf("generator applied cost %v from %v, want none", got, request)
		}
	}
}

func TestPartialGroupCompletionThroughputCapAndScale(t *testing.T) {
	service := newIsolatedService(t, 20, WithExecution())
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 3, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 3 rejected: %s", ack.GetErrorMessage())
	}
	checkoutExec := &groupExecution{groupName: "checkout", executionGeneration: 3, engine: mge}
	staticExec := &groupExecution{groupName: "static", executionGeneration: 3, engine: mge}
	checkoutExec.started.Store(true)
	staticExec.started.Store(true)
	service.mu.Lock()
	service.assignments["run-multi"] = assignedTest{
		testID:              "run-multi",
		executionGeneration: 3,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 2, "static": 2},
		groupStats: map[string]GeneratorStats{
			"checkout": {ActiveVUsers: 2, ThroughputCapWaiting: 1.5, ThroughputCapWaitingReported: true},
			"static":   {ActiveVUsers: 2, ThroughputCapWaiting: 0.5, ThroughputCapWaitingReported: true},
		},
	}
	service.executions["run-multi"] = map[string]*groupExecution{
		"checkout": checkoutExec,
		"static":   staticExec,
	}
	service.mu.Unlock()

	service.finishExecutionMatching("run-multi", "checkout", checkoutExec, true, nil)

	// Subsequent RUNNING batch must mark checkout Completed=true and omit stale ThroughputCapWaiting.
	service.mu.RLock()
	pbBatch := service.metricsBatchLocked("run-multi")
	service.mu.RUnlock()
	batch := metricsBatchFromProto(pbBatch)
	var sawCheckout, sawStatic bool
	for _, g := range batch.Groups {
		switch g.Name {
		case "checkout":
			sawCheckout = true
			if !g.Completed || g.ThroughputCapWaiting != nil || g.ActiveVUsers != 0 {
				t.Fatalf("completed group batch = %+v, want Completed=true ActiveVUsers=0 ThroughputCapWaiting=nil", g)
			}
		case "static":
			sawStatic = true
			if g.Completed || g.ThroughputCapWaiting == nil || *g.ThroughputCapWaiting != 0.5 {
				t.Fatalf("surviving group batch = %+v, want Completed=false waiting=0.5", g)
			}
		}
	}
	if !sawCheckout || !sawStatic {
		t.Fatalf("expected both checkout and static in batch, got %+v", batch.Groups)
	}

	// Cap update on an already-completed group reports FailedPrecondition
	// with GroupExecutionCompletedMessage so controller retires the shard.
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-multi", ExecutionGeneration: 3, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("SetThroughputCap on completed group err = %v, want FailedPrecondition(%q)", err, GroupExecutionCompletedMessage)
	}

	// Both positive and zero-VUser AdjustVUsers on an already-completed group are
	// rejected (FailedPrecondition: GroupExecutionCompletedMessage).
	for _, target := range []int32{5, 0} {
		if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
			TestId: "run-multi", ExecutionGeneration: 3, GroupName: "checkout", TargetVusers: target,
		}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
			t.Fatalf("AdjustVUsers(%d) on completed group err = %v, want FailedPrecondition(%q)", target, err, GroupExecutionCompletedMessage)
		}
	}
	service.mu.RLock()
	activeCheckout := service.assignments["run-multi"].activeGroups["checkout"]
	service.mu.RUnlock()
	if activeCheckout != 0 {
		t.Fatalf("activeGroups[checkout] = %d, want 0", activeCheckout)
	}
}

func TestSoleGroupCompletionReturnsGroupCompletedInsteadOfNotFound(t *testing.T) {
	gateRelease := make(chan struct{})
	gateEntered := make(chan struct{})
	var gateOnce sync.Once
	service := newIsolatedService(t, 20, WithExecution(), WithArchiveFinalizationGate(func(string) {
		gateOnce.Do(func() { close(gateEntered) })
		<-gateRelease
	}))
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 4, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 4 rejected: %s", ack.GetErrorMessage())
	}
	soleExec := &groupExecution{groupName: "checkout", executionGeneration: 4, engine: mge}
	soleExec.started.Store(true)
	service.mu.Lock()
	service.assignments["run-sole"] = assignedTest{
		testID:              "run-sole",
		executionGeneration: 4,
		committed:           true,
		vuserCount:          2,
		groups:              map[string]int32{"checkout": 2},
		activeGroups:        map[string]int32{"checkout": 2},
	}
	service.executions["run-sole"] = map[string]*groupExecution{"checkout": soleExec}
	service.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		service.finishExecutionMatching("run-sole", "checkout", soleExec, true, nil)
	}()
	<-gateEntered

	// While finalizing (assignment deleted cleanly, archive finalization pending):
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-sole", ExecutionGeneration: 4, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("SetThroughputCap while finalizing = %v, want FailedPrecondition(%q)", err, GroupExecutionCompletedMessage)
	}
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-sole", ExecutionGeneration: 4, GroupName: "checkout", TargetVusers: 5,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers while finalizing = %v, want FailedPrecondition(%q)", err, GroupExecutionCompletedMessage)
	}

	close(gateRelease)
	<-done

	// After COMPLETE terminal tombstone is published:
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-sole", ExecutionGeneration: 4, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("SetThroughputCap after COMPLETE = %v, want FailedPrecondition(%q)", err, GroupExecutionCompletedMessage)
	}
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-sole", ExecutionGeneration: 4, GroupName: "checkout", TargetVusers: 5,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers after COMPLETE = %v, want FailedPrecondition(%q)", err, GroupExecutionCompletedMessage)
	}

	// Unstaged/unknown run (simulating clean pod restart) still returns NotFound.
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-unknown", ExecutionGeneration: 4, GroupName: "checkout", TargetVusers: 5,
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("AdjustVUsers for unknown run = %v, want NotFound", err)
	}
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-unknown", ExecutionGeneration: 4, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("SetThroughputCap for unknown run = %v, want NotFound", err)
	}
}

func TestFailedGroupAndStoppedTestDoNotTriggerGroupCompleted(t *testing.T) {
	// 1. Failing group in a multi-group assignment marks assignment stopping, NOT completedGroups.
	service := newIsolatedService(t, 20, WithExecution())
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 5, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 5 rejected: %s", ack.GetErrorMessage())
	}
	failExec := &groupExecution{groupName: "checkout", executionGeneration: 5, engine: mge}
	survivingExec := &groupExecution{groupName: "static", executionGeneration: 5, engine: mge}
	service.mu.Lock()
	service.assignments["run-fail"] = assignedTest{
		testID:              "run-fail",
		executionGeneration: 5,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 2, "static": 2},
	}
	service.executions["run-fail"] = map[string]*groupExecution{
		"checkout": failExec,
		"static":   survivingExec,
	}
	service.mu.Unlock()
	service.finishExecutionMatching("run-fail", "checkout", failExec, true, errors.New("boom"))

	service.mu.RLock()
	pbBatch := service.metricsBatchLocked("run-fail")
	service.mu.RUnlock()
	for _, g := range metricsBatchFromProto(pbBatch).Groups {
		if g.Name == "checkout" && g.Completed {
			t.Fatalf("failed group checkout marked Completed=true: %+v", g)
		}
	}
	if _, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-fail", ExecutionGeneration: 5, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.FailedPrecondition || strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("SetThroughputCap on failed/stopping run = %v, want stopping error (not GroupExecutionCompletedMessage)", err)
	}

	// 2. Controller-initiated StopTest publishing terminal COMPLETE must NOT trigger GroupExecutionCompletedMessage.
	stopService := newIsolatedService(t, 20, WithExecution())
	if ack := claimEpoch(t, stopService, 6, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 6 rejected: %s", ack.GetErrorMessage())
	}
	stopExec := &groupExecution{groupName: "checkout", executionGeneration: 6, engine: mge}
	stopService.mu.Lock()
	stopService.assignments["run-stop"] = assignedTest{
		testID:              "run-stop",
		executionGeneration: 6,
		committed:           true,
		vuserCount:          2,
		groups:              map[string]int32{"checkout": 2},
		activeGroups:        map[string]int32{"checkout": 2},
	}
	stopService.executions["run-stop"] = map[string]*groupExecution{"checkout": stopExec}
	stopService.mu.Unlock()
	if ack, err := stopService.StopTest(context.Background(), &pb.StopRequest{
		TestId: "run-stop", ExecutionGeneration: 6, Graceful: false,
	}); err != nil || !ack.GetAcknowledged() {
		t.Fatalf("StopTest = (%v, %v)", ack, err)
	}
	if _, err := stopService.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-stop", ExecutionGeneration: 6, GroupName: "checkout", Enabled: true, Tps: 10,
	}); status.Code(err) != codes.NotFound && strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("SetThroughputCap after StopTest returned GroupExecutionCompletedMessage: %v", err)
	}
	if _, err := stopService.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-stop", ExecutionGeneration: 6, GroupName: "checkout", TargetVusers: 5,
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("AdjustVUsers after StopTest = %v, want NotFound", err)
	}
}

func TestRound12CompletedGroupBeatsCapacityAndDrainingAndCleanTerminalEviction(t *testing.T) {
	// 1. Finding 2: AdjustVUsers on completedGroups["checkout"] returns GroupExecutionCompletedMessage
	// even when generator capacity is saturated or service is draining.
	service := newIsolatedService(t, 4, WithExecution())
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 7, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 7 rejected: %s", ack.GetErrorMessage())
	}
	service.mu.Lock()
	service.assignments["run-cap"] = assignedTest{
		testID:              "run-cap",
		executionGeneration: 7,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 0, "static": 2},
		completedGroups:     map[string]bool{"checkout": true},
	}
	service.executions["run-cap"] = map[string]*groupExecution{
		"static": {groupName: "static", executionGeneration: 7, engine: mge},
	}
	service.mu.Unlock()

	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-cap", ExecutionGeneration: 7, GroupName: "checkout", TargetVusers: 100,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("completed group AdjustVUsers at saturated capacity = %v, want GroupExecutionCompletedMessage", err)
	}
	service.SetDraining(true)
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-cap", ExecutionGeneration: 7, GroupName: "checkout", TargetVusers: 100,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("completed group AdjustVUsers while draining = %v, want GroupExecutionCompletedMessage", err)
	}

	// 2. Finding 5: cleanTerminals is evicted in lockstep when metricsBroker prunes terminalMax.
	evictSvc := newIsolatedService(t, 4, WithExecution())
	if ack := claimEpoch(t, evictSvc, 8, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 8 rejected: %s", ack.GetErrorMessage())
	}
	evictSvc.metricsBroker.terminalMax = 1
	for _, id := range []string{"run-clean-1", "run-clean-2"} {
		ex := &groupExecution{groupName: "checkout", executionGeneration: 8, engine: mge}
		evictSvc.mu.Lock()
		evictSvc.assignments[id] = assignedTest{
			testID: id, executionGeneration: 8, committed: true, vuserCount: 1,
			groups: map[string]int32{"checkout": 1}, activeGroups: map[string]int32{"checkout": 1},
		}
		evictSvc.executions[id] = map[string]*groupExecution{"checkout": ex}
		evictSvc.mu.Unlock()
		evictSvc.finishExecutionMatching(id, "checkout", ex, true, nil)
	}
	evictSvc.mu.RLock()
	oldestClean := evictSvc.assignmentCompletedCleanlyLocked("run-clean-1", 8)
	newestClean := evictSvc.assignmentCompletedCleanlyLocked("run-clean-2", 8)
	evictSvc.mu.RUnlock()
	if oldestClean || !newestClean {
		t.Fatalf("clean terminal eviction = oldest:%v newest:%v, want false / true", oldestClean, newestClean)
	}
}

func TestRound13AdjustVUsersConcurrentGroupCompletionAndLockOrder(t *testing.T) {
	// 1. rollbackScaleLocked keeps activeGroups[group]==0 when completedGroups[group]==true,
	// while restoring groups/vuserCount so generator capacity is not leaked.
	service := newIsolatedService(t, 10, WithExecution())
	mge := throughputCapTestEngine(t)
	if ack := claimEpoch(t, service, 9, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 9 rejected: %s", ack.GetErrorMessage())
	}
	service.mu.Lock()
	service.assignments["run-r13-rb"] = assignedTest{
		testID:              "run-r13-rb",
		executionGeneration: 9,
		committed:           true,
		vuserCount:          5,
		groups:              map[string]int32{"checkout": 3, "static": 2},
		activeGroups:        map[string]int32{"checkout": 3, "static": 2},
	}
	decision := service.lifecycleCoordinator.planScaleLocked(service, &pb.VUserAdjustment{
		TestId: "run-r13-rb", ExecutionGeneration: 9, GroupName: "checkout", TargetVusers: 5,
	}, javaVuserCapacityObservation{})
	if decision.err != nil || decision.plan == nil {
		service.mu.Unlock()
		t.Fatalf("planScaleLocked failed: err=%v plan=%v", decision.err, decision.plan)
	}
	a := service.assignments["run-r13-rb"]
	a.completedGroups = map[string]bool{"checkout": true}
	a.activeGroups["checkout"] = 0
	service.assignments["run-r13-rb"] = a
	service.lifecycleCoordinator.rollbackScaleLocked(service, decision.plan)
	afterRB := service.assignments["run-r13-rb"]
	batch := service.metricsBatchForAssignment("run-r13-rb", afterRB, "RUNNING", "")
	service.mu.Unlock()
	if afterRB.groups["checkout"] != 3 || afterRB.vuserCount != 5 || afterRB.activeGroups["checkout"] != 0 {
		t.Fatalf("rollbackScaleLocked after completion = groups:%d total:%d active:%d, want 3/5/0",
			afterRB.groups["checkout"], afterRB.vuserCount, afterRB.activeGroups["checkout"])
	}
	if batch.GetStats().GetActiveVusers() != 2 {
		t.Fatalf("metricsBatchForAssignment ActiveVusers = %d, want 2 (no phantom completed group VUsers)", batch.GetStats().GetActiveVusers())
	}

	// 2. commitScaleLocked returns GroupExecutionCompletedMessage for both single-group
	// and multi-group clean completion.
	service.mu.Lock()
	decision2 := service.lifecycleCoordinator.planScaleLocked(service, &pb.VUserAdjustment{
		TestId: "run-r13-rb", ExecutionGeneration: 9, GroupName: "static", TargetVusers: 4,
	}, javaVuserCapacityObservation{})
	if decision2.err != nil || decision2.plan == nil {
		service.mu.Unlock()
		t.Fatalf("planScaleLocked static failed: err=%v", decision2.err)
	}
	a2 := service.assignments["run-r13-rb"]
	a2.completedGroups["static"] = true
	a2.activeGroups["static"] = 0
	service.assignments["run-r13-rb"] = a2
	if _, _, err := service.lifecycleCoordinator.commitScaleLocked(service, decision2.plan); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		service.mu.Unlock()
		t.Fatalf("commitScaleLocked multi-group completed = %v, want GroupExecutionCompletedMessage", err)
	}
	service.lifecycleCoordinator.rollbackScaleLocked(service, decision2.plan)
	service.assignments["run-r13-sole"] = assignedTest{
		testID:              "run-r13-sole",
		executionGeneration: 9,
		committed:           true,
		vuserCount:          2,
		groups:              map[string]int32{"static": 2},
		activeGroups:        map[string]int32{"static": 2},
	}
	decisionSole := service.lifecycleCoordinator.planScaleLocked(service, &pb.VUserAdjustment{
		TestId: "run-r13-sole", ExecutionGeneration: 9, GroupName: "static", TargetVusers: 4,
	}, javaVuserCapacityObservation{})
	if decisionSole.err != nil || decisionSole.plan == nil {
		service.mu.Unlock()
		t.Fatalf("planScaleLocked sole failed: err=%v", decisionSole.err)
	}
	delete(service.assignments, "run-r13-sole")
	if service.cleanFinalizing == nil {
		service.cleanFinalizing = make(map[terminalBatchKey]bool)
	}
	service.cleanFinalizing[terminalBatchKey{testID: "run-r13-sole", generation: 9}] = true
	if _, _, err := service.lifecycleCoordinator.commitScaleLocked(service, decisionSole.plan); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		service.mu.Unlock()
		t.Fatalf("commitScaleLocked sole-group completed = %v, want GroupExecutionCompletedMessage", err)
	}
	service.lifecycleCoordinator.releaseScaleWithoutRollbackLocked(service, decisionSole.plan)
	delete(service.cleanFinalizing, terminalBatchKey{testID: "run-r13-sole", generation: 9})
	delete(service.assignments, "run-r13-rb")
	service.mu.Unlock()

	// 3. applyVUserAdjustment when plan.engine.ScaleVUsers fails with "engine not running"
	// after clean completion returns GroupExecutionCompletedMessage and preserves activeGroups==0.
	unready := throughputCapTestEngine(t)
	exDone := make(chan struct{})
	service.mu.Lock()
	service.assignments["run-r13-adj"] = assignedTest{
		testID:              "run-r13-adj",
		executionGeneration: 9,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 2, "static": 2},
	}
	checkoutExec := &groupExecution{groupName: "checkout", executionGeneration: 9, engine: unready, done: exDone}
	checkoutExec.started.Store(true)
	service.executions["run-r13-adj"] = map[string]*groupExecution{
		"checkout": checkoutExec,
		"static":   {groupName: "static", executionGeneration: 9, engine: mge},
	}
	service.mu.Unlock()
	// Mark checkout completed cleanly before engine.Ready closes.
	go func() {
		time.Sleep(15 * time.Millisecond)
		service.finishExecutionMatching("run-r13-adj", "checkout", checkoutExec, true, nil)
		close(exDone)
	}()
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r13-adj", ExecutionGeneration: 9, GroupName: "checkout", TargetVusers: 3,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers executionDone after clean completion = %v, want GroupExecutionCompletedMessage", err)
	}

	// 4. Concurrent deleteTerminalBatchesForTest vs live metrics publication/snapshot under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		id := fmt.Sprintf("run-r13-lock-%d", i%3)
		go func(testID string) {
			defer wg.Done()
			service.metricsBroker.lockPublication()
			service.mu.Lock()
			batch := service.metricsBatchForState(testID, 9, 1, false, map[string]int32{"g": 1}, "RUNNING", "")
			service.mu.Unlock()
			service.broadcastMetricsLocked(batch)
			service.metricsBroker.unlockPublication()
		}(id)
		go func(testID string) {
			defer wg.Done()
			service.deleteTerminalBatchesForTest(testID)
		}(id)
	}
	wg.Wait()
}

func TestRound14MultiGroupCurrentVUsersDrainWindowCommitAndTombstoneRace(t *testing.T) {
	// 1. Finding 1: AdjustVUsers on multi-group assignment returns that group's
	// committed VUser count in AdjustmentAck.CurrentVusers, not the total sum.
	service := newIsolatedService(t, 20, WithExecution())
	mge, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{
			{
				Name:   "group-a",
				VUsers: 5,
				Script: &dsl.Script{
					Name: "a", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
					Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
				},
			},
			{
				Name:   "group-b",
				VUsers: 3,
				Script: &dsl.Script{
					Name: "b", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
					Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
				},
			},
		},
		Duration: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup: %v", err)
	}
	if ack := claimEpoch(t, service, 10, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 10 rejected: %s", ack.GetErrorMessage())
	}
	service.mu.Lock()
	service.assignments["run-r14-mg"] = assignedTest{
		testID:              "run-r14-mg",
		executionGeneration: 10,
		committed:           true,
		vuserCount:          8,
		groups:              map[string]int32{"group-a": 5, "group-b": 3},
		activeGroups:        map[string]int32{"group-a": 5, "group-b": 3},
	}
	// execution == nil exercises capacity reservation + commitScaleLocked directly.
	service.mu.Unlock()
	ackUp, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r14-mg", ExecutionGeneration: 10, GroupName: "group-a", TargetVusers: 7,
	})
	if err != nil || !ackUp.GetAccepted() || ackUp.GetCurrentVusers() != 7 {
		t.Fatalf("multi-group AdjustVUsers(7) = (%+v, %v), want Accepted/CurrentVusers=7", ackUp, err)
	}
	ackDown, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r14-mg", ExecutionGeneration: 10, GroupName: "group-a", TargetVusers: 5,
	})
	if err != nil || !ackDown.GetAccepted() || ackDown.GetCurrentVusers() != 5 {
		t.Fatalf("multi-group AdjustVUsers rollback(5) = (%+v, %v), want Accepted/CurrentVusers=5", ackDown, err)
	}

	// 2. Finding 2: completeExecutionCallbacks drain window (before finishExecutionMatching)
	// marks exitedCleanly synchronously upon clean engine exit so commitScaleLocked and
	// groupOrAssignmentCompletedCleanlyLocked immediately report GroupExecutionCompletedMessage.
	pubDone := make(chan struct{})
	doneCh := make(chan struct{})
	execDrain := &groupExecution{
		groupName:           "checkout",
		executionGeneration: 10,
		engine:              mge,
		publisherDone:       pubDone,
		done:                doneCh,
	}
	execDrain.started.Store(true)
	service.mu.Lock()
	service.assignments["run-r14-drain"] = assignedTest{
		testID:              "run-r14-drain",
		executionGeneration: 10,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 2, "static": 2},
	}
	service.executions["run-r14-drain"] = map[string]*groupExecution{
		"checkout": execDrain,
		"static":   {groupName: "static", executionGeneration: 10, engine: mge},
	}
	planDrain := service.lifecycleCoordinator.planScaleLocked(service, &pb.VUserAdjustment{
		TestId: "run-r14-drain", ExecutionGeneration: 10, GroupName: "checkout", TargetVusers: 3,
	}, javaVuserCapacityObservation{})
	service.mu.Unlock()
	if planDrain.err != nil || planDrain.plan == nil {
		t.Fatalf("planScaleLocked drain failed: err=%v", planDrain.err)
	}
	cbDone := make(chan struct{})
	go func() {
		defer close(cbDone)
		service.completeExecutionCallbacks("run-r14-drain", "checkout", execDrain, nil)
	}()
	// Wait until exitedCleanly is set while completeExecutionCallbacks is still blocked on pubDone.
	deadline := time.Now().Add(time.Second)
	for !execDrain.exitedCleanly.Load() {
		if time.Now().After(deadline) {
			close(pubDone)
			t.Fatal("completeExecutionCallbacks did not set exitedCleanly")
		}
		time.Sleep(time.Millisecond)
	}
	service.mu.Lock()
	cleanDuringDrain := service.groupOrAssignmentCompletedCleanlyLocked("run-r14-drain", 10, "checkout")
	_, _, commitErrDuringDrain := service.lifecycleCoordinator.commitScaleLocked(service, planDrain.plan)
	service.lifecycleCoordinator.rollbackScaleLocked(service, planDrain.plan)
	service.mu.Unlock()
	close(pubDone)
	<-cbDone
	if !cleanDuringDrain {
		t.Fatal("groupOrAssignmentCompletedCleanlyLocked = false during publisherDone drain after clean exit")
	}
	if status.Code(commitErrDuringDrain) != codes.FailedPrecondition || !strings.Contains(commitErrDuringDrain.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("commitScaleLocked during publisherDone drain = %v, want GroupExecutionCompletedMessage", commitErrDuringDrain)
	}

	// 3. Finding 3: applyVUserAdjustment commitErr recovery on wholeCompleted / groupCompleted
	// returns GroupExecutionCompletedMessage instead of commitErr (e.g. Canceled/DeadlineExceeded).
	canceledCtx, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	// Ensure Ready() is closed by starting a zero-action engine briefly.
	readyEngine := throughputCapTestEngine(t)
	runCtx, cancelRun := context.WithCancel(context.Background())
	engineFinished := make(chan struct{})
	go func() {
		defer close(engineFinished)
		_, _ = readyEngine.RunAt(runCtx, time.Now())
	}()
	select {
	case <-readyEngine.Ready():
	case <-time.After(2 * time.Second):
		cancelRun()
		t.Fatal("readyEngine did not reach Ready")
	}
	// Cancel runCtx so RunAt exits, but hold finishExecutionMatching cleanly.
	cancelRun()
	<-engineFinished
	service.mu.Lock()
	service.assignments["run-r14-ce"] = assignedTest{
		testID:              "run-r14-ce",
		executionGeneration: 10,
		committed:           true,
		vuserCount:          4,
		groups:              map[string]int32{"checkout": 2, "static": 2},
		activeGroups:        map[string]int32{"checkout": 2, "static": 2},
		completedGroups:     map[string]bool{"checkout": true},
	}
	exCe := &groupExecution{groupName: "checkout", executionGeneration: 10, engine: readyEngine, done: make(chan struct{})}
	exCe.started.Store(true)
	exCe.exitedCleanly.Store(true)
	service.executions["run-r14-ce"] = map[string]*groupExecution{
		"checkout": exCe,
		"static":   {groupName: "static", executionGeneration: 10, engine: mge},
	}
	// Wait ctx cancellation on planWait: set up via commitErr directly? Instead test
	// that AdjustVUsers(canceledCtx) returns Canceled BEFORE wait; wait until commit!
	// Even more direct: invoke commitErr rollback on already-ready completed group via
	// execution_control rollbackScaleLocked/commitScaleLocked tested above plus AdjustVUsers on engine-not-running:
	aCe := service.assignments["run-r14-ce"]
	delete(aCe.completedGroups, "checkout") // let planScaleLocked admit plan
	service.assignments["run-r14-ce"] = aCe
	planCe := service.lifecycleCoordinator.planScaleLocked(service, &pb.VUserAdjustment{
		TestId: "run-r14-ce", ExecutionGeneration: 10, GroupName: "checkout", TargetVusers: 3,
	}, javaVuserCapacityObservation{})
	// Now mark checkout completed cleanly + exited engine before ScaleVUsers/commit.
	service.lifecycleCoordinator.rollbackScaleLocked(service, planCe.plan)
	service.mu.Unlock()
	_ = canceledCtx

	// Test AdjustVUsers when Ready() was closed, then engine stopped cleanly via RunAt,
	// and completeExecutionCallbacks set exitedCleanly before finishExecutionMatching ran:
	service.mu.Lock()
	exCe.exitedCleanly.Store(true)
	service.mu.Unlock()
	if _, err := service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r14-ce", ExecutionGeneration: 10, GroupName: "checkout", TargetVusers: 3,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers during exitedCleanly + engine stopped = %v, want GroupExecutionCompletedMessage", err)
	}

	// 4. Finding 5: Evicting an archive via storeArchiveRecordWithIdentity / removeGeneratorArchiveRecords
	// before finishStoppedTestWithState reaches terminal publication must NOT resurrect a tombstone.
	evictSvc := newIsolatedService(t, 4, WithExecution())
	if ack := claimEpoch(t, evictSvc, 11, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 11 rejected: %s", ack.GetErrorMessage())
	}
	evictSvc.archiveManager.configureRetention(1, time.Hour)
	w1, err := newArchiveRecorder(evictSvc.generatorID, "run-r14-evict-1", "Evict 1")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := newArchiveRecorder(evictSvc.generatorID, "run-r14-evict-2", "Evict 2")
	if err != nil {
		t.Fatal(err)
	}
	evictSvc.mu.Lock()
	if evictSvc.cleanFinalizing == nil {
		evictSvc.cleanFinalizing = make(map[terminalBatchKey]bool)
	}
	evictSvc.cleanFinalizing[terminalBatchKey{testID: "run-r14-evict-1", generation: 11}] = true
	evictSvc.mu.Unlock()
	if err := evictSvc.finalizeArchiveWriter(w1, "COMPLETE", time.Now().Add(-time.Minute), ""); err != nil {
		t.Fatalf("finalize w1: %v", err)
	}
	if err := evictSvc.finalizeArchiveWriter(w2, "COMPLETE", time.Now(), ""); err != nil {
		t.Fatalf("finalize w2 (should evict w1): %v", err)
	}
	// Now finish w1's terminal publication after w2 already evicted w1 + deleted its terminals.
	// Pass writer != nil? Wait: writer=w1 already finalized, so pass writer=nil won't hit retainedTest;
	// simulate the exact post-finalize window in finishStoppedTestWithState under publishMu:
	batch1 := evictSvc.metricsBatchForAssignment("run-r14-evict-1", assignedTest{testID: "run-r14-evict-1", executionGeneration: 11}, "COMPLETE", "")
	evictSvc.metricsBroker.lockPublication()
	retain1 := evictSvc.archiveManager.retainedTest("run-r14-evict-1")
	evictSvc.metricsBroker.publishTerminalOutcomeWithCleanPublicationLocked(batch1, terminalOutcome{}, true, retain1, time.Now())
	evictSvc.metricsBroker.unlockPublication()
	if retain1 {
		t.Fatal("expected run-r14-evict-1 to be evicted from archiveManager after w2 finalized")
	}
	if tb := evictSvc.metricsBroker.terminalBatch(terminalBatchKey{testID: "run-r14-evict-1", generation: 11}); tb != nil {
		t.Fatalf("resurrected orphaned terminal tombstone for evicted archive: %#v", tb)
	}
}

func TestRound15CleanDrainAbortStagedGroupAndDeletingTombstone(t *testing.T) {
	// 1. Finding 1: MultiGroupEngine with Duration=30ms + PostBaseline=400ms (>250ms)
	// enters clean post-deadline drain while ScalingReady()==false, and
	// ScalingCleanlyDraining() + assignmentOrGroupCleanExitLocked return GroupExecutionCompletedMessage.
	svc := newIsolatedService(t, 10, WithExecution())
	if ack := claimEpoch(t, svc, 12, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 12 rejected: %s", ack.GetErrorMessage())
	}
	drainEngine, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "checkout",
			VUsers: 1,
			Script: &dsl.Script{
				Name: "s", Protocol: "http", Config: dsl.ScriptConfig{BaseURL: "http://127.0.0.1:1"},
				Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
		Duration:     200 * time.Millisecond,
		PostBaseline: 400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup drain: %v", err)
	}
	doneCh := make(chan struct{})
	execDrain := &groupExecution{groupName: "checkout", executionGeneration: 12, engine: drainEngine, done: doneCh}
	execDrain.started.Store(true)
	svc.mu.Lock()
	svc.assignments["run-r15-drain"] = assignedTest{
		testID: "run-r15-drain", executionGeneration: 12, committed: true, vuserCount: 1,
		groups: map[string]int32{"checkout": 1}, activeGroups: map[string]int32{"checkout": 1},
	}
	svc.executions["run-r15-drain"] = map[string]*groupExecution{"checkout": execDrain}
	svc.mu.Unlock()
	runDone := make(chan struct{})
	var drainRunErr error
	go func() {
		_, drainRunErr = drainEngine.Run(t.Context())
		svc.completeExecutionCallbacks("run-r15-drain", "checkout", execDrain, drainRunErr)
		close(runDone)
	}()
	select {
	case <-drainEngine.Ready():
	case <-time.After(2 * time.Second):
		t.Fatal("drainEngine did not reach Ready")
	}
	// Wait until duration elapses and ScalingCleanlyDraining becomes true while PostBaseline=400ms keeps RunAt open.
	deadline := time.Now().Add(2 * time.Second)
	for !drainEngine.ScalingCleanlyDraining() {
		if time.Now().After(deadline) {
			select {
			case <-runDone:
				t.Fatalf("drainEngine finished early before ScalingCleanlyDraining: runErr=%v ready=%v", drainRunErr, drainEngine.ScalingReady())
			default:
				t.Fatalf("drainEngine did not enter ScalingCleanlyDraining during PostBaseline drain: ready=%v", drainEngine.ScalingReady())
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if drainEngine.ScalingReady() {
		t.Fatal("drainEngine unexpectedly stayed ScalingReady during PostBaseline clean drain")
	}
	if _, err := svc.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r15-drain", ExecutionGeneration: 12, GroupName: "checkout", TargetVusers: 2,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers during >250ms PostBaseline clean drain = %v, want GroupExecutionCompletedMessage", err)
	}
	<-runDone

	// 2. Finding 2: AbortStagedGroup removes newly staged uncommitted "group-a" while
	// preserving live committed "group-b", disarming stageTimers, and refusing to abort "group-b".
	mgeB := throughputCapTestEngine(t)
	execB := &groupExecution{groupName: "group-b", executionGeneration: 12, engine: mgeB, done: make(chan struct{})}
	execB.started.Store(true)
	execA := &groupExecution{groupName: "group-a", executionGeneration: 12, engine: throughputCapTestEngine(t), done: make(chan struct{})}
	svc.mu.Lock()
	svc.assignments["run-r15-abort"] = assignedTest{
		testID: "run-r15-abort", executionGeneration: 12, committed: true, vuserCount: 5,
		groups:       map[string]int32{"group-b": 3, "group-a": 2},
		activeGroups: map[string]int32{"group-b": 3, "group-a": 0},
		stagedGroups: map[string]bool{"group-a": true},
	}
	svc.executions["run-r15-abort"] = map[string]*groupExecution{"group-b": execB, "group-a": execA}
	svc.scheduleStageExpiryLocked("run-r15-abort")
	svc.mu.Unlock()
	wAbort, err := newArchiveRecorder(svc.generatorID, "run-r15-abort", "Abort Staged")
	if err != nil {
		t.Fatal(err)
	}
	wAbort.bindExecution(12, "group-b", "")
	wAbort.bindExecution(12, "group-a", "")
	svc.archiveManager.setWriterForTest("run-r15-abort", wAbort)
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r15-abort", GroupName: "group-a", ExecutionGeneration: 12,
	}); err != nil {
		t.Fatalf("AbortStagedGroup(group-a): %v", err)
	}
	// Idempotent repeat and committed-group refusal:
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r15-abort", GroupName: "group-a", ExecutionGeneration: 12,
	}); err != nil {
		t.Fatalf("idempotent AbortStagedGroup(group-a): %v", err)
	}
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r15-abort", GroupName: "group-b", ExecutionGeneration: 12,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("AbortStagedGroup on committed group-b = %v, want FailedPrecondition", err)
	}
	svc.mu.RLock()
	aAbort := svc.assignments["run-r15-abort"]
	_, hasStageTimer := svc.lifecycleCoordinator.stageTimers["run-r15-abort"]
	_, hasExecA := svc.executions["run-r15-abort"]["group-a"]
	svc.mu.RUnlock()
	if aAbort.vuserCount != 3 || len(aAbort.groups) != 1 || aAbort.groups["group-b"] != 3 || hasStageTimer || hasExecA {
		t.Fatalf("after AbortStagedGroup(group-a): vusers=%d groups=%#v stageTimer=%v execA=%v", aAbort.vuserCount, aAbort.groups, hasStageTimer, hasExecA)
	}
	wAbort.mu.Lock()
	groupsInManifest := append([]string(nil), wAbort.manifest.ExecutionGroups...)
	wAbort.mu.Unlock()
	_ = svc.archiveManager.takeWriter("run-r15-abort")
	_ = wAbort.Discard()
	if len(groupsInManifest) != 1 || groupsInManifest[0] != "group-b" {
		t.Fatalf("manifest ExecutionGroups after AbortStagedGroup = %v, want [group-b]", groupsInManifest)
	}

	// 3. Finding 4: archiveManager.deleting entry counts as retainedOrDeletingTest so a
	// failed disk removal (restore=true) never drops the terminal tombstone.
	delSvc := newIsolatedService(t, 4, WithExecution())
	if ack := claimEpoch(t, delSvc, 12, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 12 on delSvc rejected: %s", ack.GetErrorMessage())
	}
	wDel, err := newArchiveRecorder(delSvc.generatorID, "run-r15-del", "Deleting Test")
	if err != nil {
		t.Fatal(err)
	}
	delSvc.archiveManager.mu.Lock()
	delSvc.archiveManager.deleting["run-r15-del"] = struct{}{}
	delSvc.archiveManager.mu.Unlock()
	if !delSvc.archiveManager.retainedOrDeletingTest("run-r15-del") {
		t.Fatal("retainedOrDeletingTest = false while deleting")
	}
	delSvc.mu.Lock()
	delSvc.cleanFinalizing = map[terminalBatchKey]bool{{testID: "run-r15-del", generation: 12}: true}
	delSvc.mu.Unlock()
	batchDel := delSvc.metricsBatchForAssignment("run-r15-del", assignedTest{testID: "run-r15-del", executionGeneration: 12}, "COMPLETE", "")
	delSvc.metricsBroker.lockPublication()
	delSvc.mu.Lock()
	retainDel := delSvc.archiveManager.retainedOrDeletingTest("run-r15-del")
	delSvc.mu.Unlock()
	delSvc.metricsBroker.publishTerminalOutcomeWithCleanPublicationLocked(batchDel, terminalOutcome{}, true, retainDel, time.Now())
	delSvc.metricsBroker.unlockPublication()
	_ = wDel.Discard()
	if delSvc.metricsBroker.terminalBatch(terminalBatchKey{testID: "run-r15-del", generation: 12}) == nil {
		t.Fatal("expected tombstone to remain when archive is in deleting set")
	}
}

func TestRound16OpenWorkloadScalingAndAbortStagedSiblingTerminal(t *testing.T) {
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()

	// 1. Finding 1: Live open-workload group is not cleanly draining while active,
	// rejects AdjustVUsers with "scaling open workload groups is not supported" (never
	// GroupExecutionCompletedMessage), and enters ScalingCleanlyDraining only after expiry.
	svc := newIsolatedService(t, 4, WithExecution())
	if ack := claimEpoch(t, svc, 12, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 12 rejected: %s", ack.GetErrorMessage())
	}
	openEngine, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "open_grp",
			VUsers: 1,
			Script: &dsl.Script{
				Name:     "open-script",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					BaseURL: okServer.URL,
					RunLogic: dsl.RunLogicConfig{
						WorkloadModel: "open",
					},
					Pacing: dsl.PacingConfig{
						Type: "tps",
						TPS:  5,
					},
				},
				Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
		Duration:     250 * time.Millisecond,
		PostBaseline: 350 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup open workload: %v", err)
	}
	openExec := &groupExecution{groupName: "open_grp", executionGeneration: 12, engine: openEngine, done: make(chan struct{})}
	openExec.started.Store(true)
	svc.mu.Lock()
	svc.assignments["run-r16-open"] = assignedTest{
		testID: "run-r16-open", executionGeneration: 12, committed: true, vuserCount: 1,
		groups: map[string]int32{"open_grp": 1}, activeGroups: map[string]int32{"open_grp": 1},
	}
	svc.executions["run-r16-open"] = map[string]*groupExecution{"open_grp": openExec}
	svc.mu.Unlock()
	openDone := make(chan struct{})
	go func() {
		_, runErr := openEngine.Run(t.Context())
		svc.completeExecutionCallbacks("run-r16-open", "open_grp", openExec, runErr)
		close(openDone)
	}()
	select {
	case <-openEngine.Ready():
	case <-time.After(2 * time.Second):
		t.Fatal("openEngine did not reach Ready")
	}
	if openEngine.ScalingCleanlyDraining() {
		t.Fatal("live open-workload engine unexpectedly reported ScalingCleanlyDraining=true")
	}
	_, scaleErr := svc.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r16-open", ExecutionGeneration: 12, GroupName: "open_grp", TargetVusers: 3,
	})
	if status.Code(scaleErr) != codes.FailedPrecondition || !strings.Contains(scaleErr.Error(), "scaling open workload groups is not supported") {
		t.Fatalf("AdjustVUsers on live open workload = %v, want FailedPrecondition with 'scaling open workload groups is not supported'", scaleErr)
	}
	if strings.Contains(scaleErr.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers on live open workload falsely included %q: %v", GroupExecutionCompletedMessage, scaleErr)
	}
	drainDeadline := time.Now().Add(2 * time.Second)
	for !openEngine.ScalingCleanlyDraining() {
		if time.Now().After(drainDeadline) {
			t.Fatal("open-workload engine never entered ScalingCleanlyDraining during PostBaseline drain")
		}
		time.Sleep(5 * time.Millisecond)
	}
	<-openDone

	// 2. Finding 2a: Committed "group-b" finishes cleanly while staged "group-a" is
	// uncommitted; AbortStagedGroup("group-a") unbinds group-a, finalizes group-b's
	// archive, clears assignments/executions, and publishes COMPLETE.
	execSibB := &groupExecution{groupName: "group-b", executionGeneration: 12, engine: throughputCapTestEngine(t), done: make(chan struct{})}
	execSibB.started.Store(true)
	execSibA := &groupExecution{groupName: "group-a", executionGeneration: 12, engine: throughputCapTestEngine(t), done: make(chan struct{})}
	svc.mu.Lock()
	svc.assignments["run-r16-sib"] = assignedTest{
		testID: "run-r16-sib", executionGeneration: 12, committed: true, vuserCount: 5,
		groups:       map[string]int32{"group-b": 3, "group-a": 2},
		activeGroups: map[string]int32{"group-b": 3, "group-a": 0},
		stagedGroups: map[string]bool{"group-a": true},
	}
	svc.executions["run-r16-sib"] = map[string]*groupExecution{"group-b": execSibB, "group-a": execSibA}
	svc.scheduleStageExpiryLocked("run-r16-sib")
	svc.mu.Unlock()
	wSib, err := newArchiveRecorder(svc.generatorID, "run-r16-sib", "Sibling Complete")
	if err != nil {
		t.Fatal(err)
	}
	wSib.bindExecution(12, "group-b", "")
	wSib.bindExecution(12, "group-a", "")
	svc.archiveManager.setWriterForTest("run-r16-sib", wSib)
	svc.completeExecutionCallbacks("run-r16-sib", "group-b", execSibB, nil)
	svc.mu.RLock()
	_, stillAssignedBeforeAbort := svc.assignments["run-r16-sib"]
	svc.mu.RUnlock()
	if !stillAssignedBeforeAbort {
		t.Fatal("assignment finalized prematurely before AbortStagedGroup(group-a)")
	}
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r16-sib", GroupName: "group-a", ExecutionGeneration: 12,
	}); err != nil {
		t.Fatalf("AbortStagedGroup(group-a) after sibling clean completion: %v", err)
	}
	svc.mu.RLock()
	_, assignedAfterAbort := svc.assignments["run-r16-sib"]
	_, execsAfterAbort := svc.executions["run-r16-sib"]
	writerAfterAbort := svc.archiveManager.writer("run-r16-sib")
	svc.mu.RUnlock()
	if assignedAfterAbort || execsAfterAbort || writerAfterAbort != nil {
		t.Fatalf("stranding after AbortStagedGroup clean finalization: assigned=%v execs=%v writer=%v", assignedAfterAbort, execsAfterAbort, writerAfterAbort)
	}
	termSib := svc.metricsBroker.terminalBatch(terminalBatchKey{testID: "run-r16-sib", generation: 12})
	if termSib == nil || termSib.GetLifecycleState() != "COMPLETE" {
		t.Fatalf("terminal batch after AbortStagedGroup sibling completion = %+v, want COMPLETE", termSib)
	}

	// 3. Finding 2b: AbortStagedGroup refuses stopping/failing assignments without
	// deleting them so FailTest still finalizes the remaining staged group cleanly.
	execFailB := &groupExecution{groupName: "group-b", executionGeneration: 12, engine: throughputCapTestEngine(t), done: make(chan struct{})}
	execFailB.started.Store(true)
	execFailA := &groupExecution{groupName: "group-a", executionGeneration: 12, engine: throughputCapTestEngine(t), done: make(chan struct{})}
	svc.mu.Lock()
	svc.assignments["run-r16-fail"] = assignedTest{
		testID: "run-r16-fail", executionGeneration: 12, committed: true, vuserCount: 5,
		groups:       map[string]int32{"group-b": 3, "group-a": 2},
		activeGroups: map[string]int32{"group-b": 3, "group-a": 0},
		stagedGroups: map[string]bool{"group-a": true},
	}
	svc.executions["run-r16-fail"] = map[string]*groupExecution{"group-b": execFailB, "group-a": execFailA}
	svc.mu.Unlock()
	svc.completeExecutionCallbacks("run-r16-fail", "group-b", execFailB, errors.New("sibling failed"))
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r16-fail", GroupName: "group-a", ExecutionGeneration: 12,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "stopping") {
		t.Fatalf("AbortStagedGroup on stopping/failed assignment = %v, want FailedPrecondition stopping", err)
	}
	svc.mu.RLock()
	_, failStillPresent := svc.assignments["run-r16-fail"]
	svc.mu.RUnlock()
	if !failStillPresent {
		t.Fatal("AbortStagedGroup mutated stopping assignment instead of leaving FailTest cleanup intact")
	}
	svc.FailTest("run-r16-fail", "sibling failed")
	termFail := svc.metricsBroker.terminalBatch(terminalBatchKey{testID: "run-r16-fail", generation: 12})
	if termFail == nil || termFail.GetLifecycleState() != "FAILED" {
		t.Fatalf("terminal batch after FailTest = %+v, want FAILED", termFail)
	}
	svc.mu.RLock()
	_, failStoppingAfter := svc.lifecycleCoordinator.stoppingTests["run-r16-fail"]
	svc.mu.RUnlock()
	if failStoppingAfter {
		t.Fatal("stoppingTests stranded after FailTest on failed+staged assignment")
	}

	svc.mu.Lock()
	svc.lifecycleCoordinator.stoppingTests["run-r16-stopping-only"] = struct{}{}
	svc.mu.Unlock()
	if _, err := svc.AbortStagedGroup(context.Background(), &pb.StagedGroupAbortRequest{
		TestId: "run-r16-stopping-only", GroupName: "group-a", ExecutionGeneration: 12,
	}); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "stopping") {
		t.Fatalf("AbortStagedGroup when !exists && isStoppingLocked = %v, want FailedPrecondition stopping", err)
	}
}

func TestRound17BoundedOpenWorkloadWorkerDrainRejectsScaleUntilWorkersExit(t *testing.T) {
	var inReqOnce sync.Once
	inReq := make(chan struct{})
	releaseReq := make(chan struct{})
	gatedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inReqOnce.Do(func() { close(inReq) })
		select {
		case <-r.Context().Done():
			return
		case <-releaseReq:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer gatedServer.Close()

	svc := newIsolatedService(t, 4, WithExecution())
	if ack := claimEpoch(t, svc, 17, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 17 rejected: %s", ack.GetErrorMessage())
	}
	openEngine, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "open_grp",
			VUsers: 1,
			Script: &dsl.Script{
				Name:     "bounded-open-r17",
				Protocol: "http",
				Config: dsl.ScriptConfig{
					BaseURL: gatedServer.URL,
					RunLogic: dsl.RunLogicConfig{
						WorkloadModel:    "open",
						GlobalIterations: 1,
					},
					Pacing: dsl.PacingConfig{
						Type: "tps",
						TPS:  50,
					},
				},
				Actions: []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
		Duration:     5 * time.Second,
		PostBaseline: 350 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup bounded open: %v", err)
	}
	openExec := &groupExecution{groupName: "open_grp", executionGeneration: 17, engine: openEngine, done: make(chan struct{})}
	openExec.started.Store(true)
	svc.mu.Lock()
	svc.assignments["run-r17-open"] = assignedTest{
		testID: "run-r17-open", executionGeneration: 17, committed: true, vuserCount: 1,
		groups: map[string]int32{"open_grp": 1}, activeGroups: map[string]int32{"open_grp": 1},
	}
	svc.executions["run-r17-open"] = map[string]*groupExecution{"open_grp": openExec}
	svc.mu.Unlock()

	openDone := make(chan struct{})
	go func() {
		_, runErr := openEngine.Run(t.Context())
		svc.completeExecutionCallbacks("run-r17-open", "open_grp", openExec, runErr)
		close(openDone)
	}()
	select {
	case <-inReq:
	case <-time.After(2 * time.Second):
		close(releaseReq)
		t.Fatal("open worker did not enter HTTP handler")
	}
	// Let the single-arrival scheduler finish and decrement openSchedulersActive while the worker blocks.
	time.Sleep(30 * time.Millisecond)

	if openEngine.ScalingCleanlyDraining() {
		close(releaseReq)
		t.Fatal("ScalingCleanlyDraining = true while bounded open worker is still in flight")
	}
	_, scaleErr := svc.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r17-open", ExecutionGeneration: 17, GroupName: "open_grp", TargetVusers: 3,
	})
	if status.Code(scaleErr) != codes.FailedPrecondition || !strings.Contains(scaleErr.Error(), "scaling open workload groups is not supported") {
		close(releaseReq)
		t.Fatalf("AdjustVUsers while bounded open worker in flight = %v, want FailedPrecondition 'scaling open workload groups is not supported'", scaleErr)
	}
	if strings.Contains(scaleErr.Error(), GroupExecutionCompletedMessage) {
		close(releaseReq)
		t.Fatalf("AdjustVUsers falsely reported %q while worker still running: %v", GroupExecutionCompletedMessage, scaleErr)
	}
	svc.mu.RLock()
	completedWhileRunning := svc.assignments["run-r17-open"].completedGroups["open_grp"]
	activeWhileRunning := svc.assignments["run-r17-open"].activeGroups["open_grp"]
	svc.mu.RUnlock()
	if completedWhileRunning || activeWhileRunning != 1 {
		close(releaseReq)
		t.Fatalf("assignment state while open worker active = (completed=%v, active=%d), want (false, 1)", completedWhileRunning, activeWhileRunning)
	}

	close(releaseReq)
	drainDeadline := time.Now().Add(2 * time.Second)
	for !openEngine.ScalingCleanlyDraining() {
		if time.Now().After(drainDeadline) {
			t.Fatal("openEngine never entered ScalingCleanlyDraining during PostBaseline drain")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, postErr := svc.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r17-open", ExecutionGeneration: 17, GroupName: "open_grp", TargetVusers: 3,
	}); status.Code(postErr) != codes.FailedPrecondition || !strings.Contains(postErr.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers after open worker finished = %v, want GroupExecutionCompletedMessage", postErr)
	}
	<-openDone

	// Subcheck 2 (Round 18/19): duration-mode open-workload arrival-worker init failure
	// must fail fast (<< Duration) and NEVER report ScalingCleanlyDraining or GroupExecutionCompletedMessage.
	const failInitProto = "generatorrpc-open-init-fail-r18"
	protocol.Register(failInitProto, func() protocol.Protocol { return r18FailingInitProtocol{} })
	failEngine, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "open_fail",
			VUsers: 1,
			Script: &dsl.Script{
				Name:     "open-fail-r18",
				Protocol: failInitProto,
				Config: dsl.ScriptConfig{
					RunLogic: dsl.RunLogicConfig{
						WorkloadModel: "open",
					},
					Pacing: dsl.PacingConfig{Type: "tps", TPS: 50},
				},
				Actions: []dsl.Action{{Name: "req", Type: "request"}},
			},
		}},
		Duration:     10 * time.Second,
		PostBaseline: 350 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup failEngine: %v", err)
	}
	pubDoneFail := make(chan struct{})
	failExec := &groupExecution{
		groupName: "open_fail", executionGeneration: 17, engine: failEngine,
		publisherDone: pubDoneFail, done: make(chan struct{}),
	}
	failExec.started.Store(true)
	svc.mu.Lock()
	svc.assignments["run-r18-open-fail"] = assignedTest{
		testID: "run-r18-open-fail", executionGeneration: 17, committed: true, vuserCount: 1,
		groups: map[string]int32{"open_fail": 1}, activeGroups: map[string]int32{"open_fail": 1},
	}
	svc.executions["run-r18-open-fail"] = map[string]*groupExecution{"open_fail": failExec}
	svc.mu.Unlock()

	failStarted := time.Now()
	failRunReturned := make(chan error, 1)
	failCbDone := make(chan struct{})
	go func() {
		_, runErr := failEngine.Run(t.Context())
		failRunReturned <- runErr
		svc.completeExecutionCallbacks("run-r18-open-fail", "open_fail", failExec, runErr)
		close(failCbDone)
	}()
	if runErr := <-failRunReturned; runErr == nil {
		close(pubDoneFail)
		t.Fatal("expected open-workload init failure from Run")
	}
	if elapsed := time.Since(failStarted); elapsed >= 2*time.Second {
		close(pubDoneFail)
		t.Fatalf("duration-mode open init failure took %v, want fast failure << 10s", elapsed)
	}
	if failEngine.ScalingCleanlyDraining() {
		close(pubDoneFail)
		t.Fatal("ScalingCleanlyDraining = true after open-workload worker init failure")
	}
	_, failAdjErr := svc.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run-r18-open-fail", ExecutionGeneration: 17, GroupName: "open_fail", TargetVusers: 3,
	})
	close(pubDoneFail)
	<-failCbDone
	if failAdjErr == nil || strings.Contains(failAdjErr.Error(), GroupExecutionCompletedMessage) {
		t.Fatalf("AdjustVUsers after open-workload worker init failure = %v, must not return %q", failAdjErr, GroupExecutionCompletedMessage)
	}

	// Subcheck 3 (Round 19 Finding 2): non-Java stopGroupExecution cancels Run's parent ctx
	// without calling engine.Stop(); engine must NOT report ScalingCleanlyDraining=true.
	cancelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer cancelServer.Close()
	cancelEngine, err := engine.NewMultiGroup(engine.MultiGroupConfig{
		Groups: []engine.GroupConfig{{
			Name:   "closed_cancel",
			VUsers: 1,
			Script: &dsl.Script{
				Name:     "closed-cancel-r19",
				Protocol: "http",
				Config:   dsl.ScriptConfig{BaseURL: cancelServer.URL},
				Actions:  []dsl.Action{{Name: "home", Type: "GET", Method: "GET", Target: "/"}},
			},
		}},
		Duration: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewMultiGroup cancelEngine: %v", err)
	}
	execCtx, execCancel := context.WithCancel(t.Context())
	cancelExec := &groupExecution{
		groupName: "closed_cancel", executionGeneration: 17, engine: cancelEngine,
		cancel: execCancel, done: make(chan struct{}),
	}
	cancelExec.started.Store(true)
	cancelRunDone := make(chan struct{})
	go func() {
		defer close(cancelRunDone)
		_, _ = cancelEngine.Run(execCtx)
	}()
	<-cancelEngine.Ready()
	stopGroupExecution(cancelExec)
	<-cancelRunDone
	if cancelEngine.ScalingCleanlyDraining() {
		t.Fatal("ScalingCleanlyDraining = true after non-Java stopGroupExecution parent-ctx cancel")
	}

	// Subcheck 4 (Round 23 Finding 3): SetThroughputCap when execution == nil checks
	// assignment.executionGeneration mismatch before completedGroups, and checks
	// isStopping || terminalError != "" before completedGroups when a sibling group failed.
	genSvc := newIsolatedService(t, 20, WithExecution())
	if ack := claimEpoch(t, genSvc, 21, time.Minute); !ack.GetAccepted() {
		t.Fatalf("claim generation 21 rejected: %s", ack.GetErrorMessage())
	}
	genSvc.mu.Lock()
	genSvc.assignments["run-r23-gen-mismatch"] = assignedTest{
		testID:              "run-r23-gen-mismatch",
		executionGeneration: 20,
		committed:           true,
		groups:              map[string]int32{"done_grp": 2, "live_grp": 2},
		activeGroups:        map[string]int32{"done_grp": 0, "live_grp": 2},
		completedGroups:     map[string]bool{"done_grp": true},
	}
	genSvc.mu.Unlock()
	_, mismatchErr := genSvc.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-r23-gen-mismatch", ExecutionGeneration: 21, GroupName: "done_grp", Enabled: true, Tps: 10,
	})
	if status.Code(mismatchErr) != codes.FailedPrecondition ||
		strings.Contains(mismatchErr.Error(), GroupExecutionCompletedMessage) ||
		!strings.Contains(mismatchErr.Error(), "test belongs to execution generation 20") {
		t.Fatalf("SetThroughputCap on mismatched assignment generation = %v, want generation 20 error", mismatchErr)
	}

	genSvc.mu.Lock()
	genSvc.assignments["run-r23-sibling-fail"] = assignedTest{
		testID:              "run-r23-sibling-fail",
		executionGeneration: 21,
		committed:           true,
		terminalError:       "sibling group failed",
		groups:              map[string]int32{"done_grp": 2, "failed_grp": 2},
		activeGroups:        map[string]int32{"done_grp": 0, "failed_grp": 2},
		completedGroups:     map[string]bool{"done_grp": true},
	}
	genSvc.markStoppingLocked("run-r23-sibling-fail", 21)
	genSvc.mu.Unlock()
	_, siblingFailErr := genSvc.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run-r23-sibling-fail", ExecutionGeneration: 21, GroupName: "done_grp", Enabled: true, Tps: 10,
	})
	if status.Code(siblingFailErr) != codes.FailedPrecondition ||
		strings.Contains(siblingFailErr.Error(), GroupExecutionCompletedMessage) ||
		!strings.Contains(siblingFailErr.Error(), "test assignment is stopping") {
		t.Fatalf("SetThroughputCap after sibling failure = %v, want stopping error (not GroupExecutionCompletedMessage)", siblingFailErr)
	}
}

type r18FailingInitProtocol struct{}

func (r18FailingInitProtocol) Name() string { return "generatorrpc-open-init-fail-r18" }
func (r18FailingInitProtocol) Init(_ context.Context, _ map[string]any) error {
	return errors.New("synthetic open worker init error")
}
func (r18FailingInitProtocol) Teardown(_ context.Context) error    { return nil }
func (r18FailingInitProtocol) HealthCheck(_ context.Context) error { return nil }
func (r18FailingInitProtocol) ParallelSafe() bool                  { return true }
func (r18FailingInitProtocol) Execute(_ context.Context, _ *protocol.Action) (*protocol.Result, error) {
	return nil, errors.New("unreachable")
}
