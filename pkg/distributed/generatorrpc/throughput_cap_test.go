package generatorrpc

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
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
