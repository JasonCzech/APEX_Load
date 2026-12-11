//go:build postgres_integration

package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

const unverifiedRecoveryTestName = "gen0-gone.gen.svc:9090"

// unverifiedRecoveryFixture is a PostgreSQL store (worker slots hold leases
// and quota reservations only there) with a scale-out primary on slot 0 and
// runs a lost slot-1 holder started, plus a server whose slot-1 recovery
// waits for slot 0's generator names.
type unverifiedRecoveryFixture struct {
	t       *testing.T
	st      *storage.SQLiteStore
	srv     *Server
	wrapper keywrap.KeyWrapper
	dials   *atomic.Int32
	backend *distributedExecutionBackend
}

// unverifiedRunExtra sets up one fixture run further.
type unverifiedRunExtra struct {
	// stop is the reason of a stop in progress when the holder was lost.
	stop string
	// sealer seals a continue-policy run's checkpoint instead of the
	// fixture's wrapper.
	sealer keywrap.KeyWrapper
}

// newUnverifiedRecoveryFixture starts runs (id to failover policy) on slot 1
// under a holder that is then lost by a graceful relinquish. A continue-policy
// run is armed for adoption; extra sets up a run further.
func newUnverifiedRecoveryFixture(t *testing.T, runs map[string]string, extra map[string]unverifiedRunExtra) *unverifiedRecoveryFixture {
	t.Helper()
	st := openSetBasedBootPostgres(t)
	srv := NewServer(ServerConfig{Store: st, MaxConcurrent: 8, Addr: ":8080"})
	origRunner, origLeadership := srv.runner, srv.leadership
	t.Cleanup(func() {
		srv.runner, srv.leadership = origRunner, origLeadership
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	srv.scaleOutEnabled = true
	srv.scaleOutMaxSlots = 3
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	windowEnd := now.Add(30 * time.Minute)
	project := storage.DefaultProjectID

	// A scale-out primary: a single-slot holder of slot 0 takes the legacy
	// lease, which keeps every worker slot out.
	primary := newMultiSlotExecutionLeadership(st, "unverified-primary", 2)
	primary.tick()
	if !primary.IsLeader() || primary.slot() != 0 {
		t.Fatal("fixture: the primary must take slot 0")
	}
	t.Cleanup(primary.relinquish)
	primaryOwner, primaryGeneration := primary.executionLeaseTerm()
	lost := newSlotExecutionLeadership(st, "worker-lost", 1)
	lost.tick()
	if !lost.IsLeader() {
		t.Fatal("fixture: the lost holder must take slot 1")
	}
	lostOwner, lostGeneration := lost.executionLeaseTerm()
	slotLease := lost.effectiveLeaseName()
	wrapper := testContinuityWrapper(t)
	for id, policy := range runs {
		record := &storage.TestRecord{ID: id, RefKey: id, Name: id, Status: "QUEUED", ProjectID: project, StartTime: now,
			TotalVUsers: 5, Groups: []any{}, Assignment: &GeneratorAssignmentSettings{FailoverPolicy: policy}}
		if err := st.SaveTest(record); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
		if held, _, err := st.IssueTestStartGrantIfLeaseHeld(ctx, primaryOwner, primaryGeneration, storage.TestStartGrantInput{
			TestID: id, RefKey: id, ProjectID: project, StartTime: now, TargetSlot: 1, GrantOwnerID: lostOwner,
			GrantGeneration: lostGeneration, GrantID: "grant-" + id, ReservedVUsers: 5, WindowStartAt: now, WindowEndAt: &windowEnd,
		}); err != nil || !held {
			t.Fatalf("grant %s: %v %v", id, held, err)
		}
		accepted := *record
		accepted.Status = "INITIALIZING"
		accepted.ExecutionSlot = 1
		accepted.PlacementState = "in_window"
		accepted.ReservedVUsers = 5
		accepted.CapacityWindowStartAt, accepted.CapacityWindowEndAt = &now, &windowEnd
		if held, err := st.SaveTestStartWithGrantAcceptance(&accepted, slotLease, lostOwner, storage.TestStartGrantAcceptance{
			GrantID: "grant-" + id, ExpectedGeneration: lostGeneration,
		}, storage.DefaultDeploymentLeaseName, "", ""); err != nil || !held {
			t.Fatalf("accept %s: %v %v", id, held, err)
		}
		if result, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, "RUNNING", nil, "", "", slotLease, lostOwner); err != nil || result != storage.TestStatusTransitionUpdated {
			t.Fatalf("start %s: %s %v", id, result, err)
		}
		if reservation, err := st.GetTestQuotaReservation(ctx, id); err != nil || reservation.ExecutionSlot != 1 {
			t.Fatalf("fixture: %s must hold a slot-1 quota reservation, got %+v %v", id, reservation, err)
		}
		if reason := extra[id].stop; reason != "" {
			if result, err := st.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, "STOPPING", nil, reason, "", slotLease, lostOwner); err != nil || result != storage.TestStatusTransitionUpdated {
				t.Fatalf("stop %s: %s %v", id, result, err)
			}
		}
		if policy != failoverPolicyContinue {
			continue
		}
		sealer := wrapper
		if extra[id].sealer != nil {
			sealer = extra[id].sealer
		}
		sealed, err := sealRunSupervisionToken(ctx, sealer, id, lostGeneration, bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		checkpoint, _ := json.Marshal(runContinuityCheckpoint{
			Version: runContinuityCheckpointVersion, ExecutionGeneration: lostGeneration, ExecutionLeaseOwnerID: lostOwner,
			RunSupervisionToken: sealed,
			Shards:              map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: "10.97.6.1:9090", VUsers: 5}}},
		})
		if result, err := st.UpdateTestContinuityCheckpointIfLeaseHeld(id, string(checkpoint), slotLease, lostOwner); err != nil || result != storage.TestStatusTransitionUpdated {
			t.Fatalf("persist checkpoint: %s %v", result, err)
		}
	}
	lost.relinquish() // graceful: the lease row is released at once

	var dials atomic.Int32
	backend := newDistributedExecutionBackend(nil, time.Second, func(context.Context, string) (generatorClient, error) {
		dials.Add(1)
		return nil, errors.New("unreachable")
	})
	return &unverifiedRecoveryFixture{t: t, st: st, srv: srv, wrapper: wrapper, dials: &dials, backend: backend}
}

// unverifiedSuccessor is one controller taking slot 1 whose recovery keeps
// failing only on slot 0's unresolved generator name.
type unverifiedSuccessor struct {
	leadership *executionLeadership
	runner     *TestRunner
	acquiredAt time.Time
	done       chan struct{}
}

func unverifiedRecoveryError() error {
	return &slotTargetsUnverifiedError{slot: 1, names: []string{unverifiedRecoveryTestName}}
}

// successorOptions configure a controller taking slot 1.
type successorOptions struct {
	// runFailAfter is the run end delay.
	runFailAfter time.Duration
	// store, if set, wraps f.st for the controller (its lease and its
	// runner, which fences its writes only when both use the same store
	// instance).
	store *holdRefusingStore
	// step is each recovery attempt; nil fails every attempt on slot 0's
	// unresolved name.
	step func() error
	// giveUp and unverifiedGiveUp are the recovery budgets; zero keeps
	// the defaults.
	giveUp, unverifiedGiveUp time.Duration
}

// takeSlotUnverified makes a new controller take slot 1 and run its
// acquisition recovery, whose bind waits for slot 0's names, with the given
// run end delay, on f.srv (takeSlot).
func (f *unverifiedRecoveryFixture) takeSlotUnverified(owner string, runFailAfter time.Duration, store *holdRefusingStore) *unverifiedSuccessor {
	f.t.Helper()
	return f.takeSlot(owner, successorOptions{runFailAfter: runFailAfter, store: store})
}

// takeSlot makes a new controller take slot 1 and run its acquisition
// recovery on f.srv.
func (f *unverifiedRecoveryFixture) takeSlot(owner string, opts successorOptions) *unverifiedSuccessor {
	f.t.Helper()
	var testStore storage.Store = f.st
	var leaseStore executionLeaseStore = f.st
	if opts.store != nil {
		testStore, leaseStore = opts.store, opts.store
	}
	leadership := newSlotExecutionLeadership(leaseStore, owner, 1)
	runner := NewTestRunner(10, NewHub(), testStore, WithExecutionBackend(f.backend), WithExecutionLeadership(leadership), WithRunContinuityKeyWrapper(f.wrapper))
	f.t.Cleanup(runner.beginShutdown)
	acquiredAt := time.Now()
	leadership.tick()
	if !leadership.IsLeader() {
		f.t.Fatalf("fixture: %s must take slot 1", owner)
	}
	leadership.reconciling.Store(true) // acquisition recovery: not admitted
	f.srv.runner, f.srv.leadership = runner, leadership
	f.srv.executionRecoveryUnverifiedRunFailAfter = opts.runFailAfter
	f.srv.executionRecoveryGiveUp, f.srv.executionRecoveryUnverifiedGiveUp = opts.giveUp, opts.unverifiedGiveUp
	f.srv.executionRecoveryStep = opts.step
	if f.srv.executionRecoveryStep == nil {
		f.srv.executionRecoveryStep = unverifiedRecoveryError
	}
	successor := &unverifiedSuccessor{leadership: leadership, runner: runner, acquiredAt: acquiredAt, done: make(chan struct{})}
	f.t.Cleanup(func() { successor.lose(f.t) })
	go func() {
		defer close(successor.done)
		f.srv.recoverExecutionLeadership()
	}()
	return successor
}

// lose ends the successor's term by a graceful relinquish and waits for its
// recovery to return.
func (u *unverifiedSuccessor) lose(t *testing.T) {
	u.leadership.relinquish()
	select {
	case <-u.done:
	case <-time.After(10 * time.Second):
		t.Error("recovery did not return after its term was lost")
	}
}

func (f *unverifiedRecoveryFixture) stored(id string) *storage.TestRecord {
	f.t.Helper()
	record, err := f.st.GetTest(id)
	if err != nil {
		f.t.Fatalf("get %s: %v", id, err)
	}
	return record
}

func (f *unverifiedRecoveryFixture) heldUnverified(id string) bool {
	record := f.stored(id)
	return record.Status == "STOPPING" && strings.Contains(record.Error, unverifiedRecoveryTestName) &&
		strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase)
}

// requireEndedUnverified checks id ended FAILED through the unverified
// recovery, no earlier than notBefore, with its quota reservation released.
func (f *unverifiedRecoveryFixture) requireEndedUnverified(id string, notBefore time.Time) {
	f.t.Helper()
	f.requireEndedUnverifiedAs(id, "FAILED", notBefore)
}

// requireEndedUnverifiedAs is requireEndedUnverified with the status.
func (f *unverifiedRecoveryFixture) requireEndedUnverifiedAs(id, status string, notBefore time.Time) {
	f.t.Helper()
	record := f.stored(id)
	if record.Status != status || record.EndTime == nil || !strings.Contains(record.Error, unverifiedRecoveryTestName) ||
		!strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase) ||
		strings.Contains(record.Error, interruptedDistributedStopReason) || strings.Contains(record.Error, "cleanup proof") {
		f.t.Fatalf("%s = %s %q (ended %v); want %s with the reason naming %s", id, record.Status, record.Error, record.EndTime, status, unverifiedRecoveryTestName)
	}
	if record.EndTime.Before(notBefore) {
		f.t.Fatalf("%s ended at %s, before %s: its generators may still have been running", id, record.EndTime, notBefore)
	}
	if reservation, err := f.st.GetTestQuotaReservation(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
		f.t.Fatalf("%s quota reservation after the run ended = %+v %v; want it released", id, reservation, err)
	}
}

func activeRunCounts(runner *TestRunner) (active, projectActive int) {
	runner.mu.RLock()
	defer runner.mu.RUnlock()
	return runner.countActiveTestsLocked(), runner.countActiveTestsForProjectLocked(storage.DefaultProjectID)
}

// TestUnverifiedRecoveryEndsTheSlotsRunsAcrossSuccessors (round-6 H1 and M1,
// round-7 H-a, M-a and M-b): slot 1's holder dies with a continue-policy run
// (armed for adoption) and two fail-policy runs RUNNING, and the controllers
// that take slot 1 after it cannot resolve one of slot 0's names.
//
// The first successor claims no generator: it holds the fail-policy runs at
// once with a reason naming the name, and leaves the continue-policy run
// RUNNING, so adoption could still resume it if the name resolved. Admission
// stays closed, yet an administrator's attestation for a run it held is
// accepted (TestUnverifiedRecoveryEndsNoRunOnceItsBindSucceeded checks a
// held run without its note is not). Its term is then lost.
//
// The second successor cannot resolve the name either. It ends the run the
// first one held, and holds and ends the continue-policy run, but only once
// its own run end delay has passed since it took the slot. Their quota and
// concurrency are released, admission stays closed, and the waiting recovery
// alone does not keep the slot busy.
func TestUnverifiedRecoveryEndsTheSlotsRunsAcrossSuccessors(t *testing.T) {
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r7-continue": failoverPolicyContinue, "r7-fail": "", "r7-attest": ""}, nil)
	srv := f.srv

	first := f.takeSlotUnverified("worker-first", time.Hour, nil)
	waitForCondition(t, 5*time.Second, func() bool {
		return f.heldUnverified("r7-fail") && f.heldUnverified("r7-attest")
	}, "the fail-policy runs held at once with the unresolved name")
	waitForCondition(t, 5*time.Second, func() bool {
		_, _, attempts := srv.executionRecovery.snapshot()
		return attempts >= 3
	}, "several recovery attempts")
	if record := f.stored("r7-continue"); record.Status != "RUNNING" || strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase) || hasInterruptedDistributedStopReason(record.Error) {
		t.Fatalf("H-a: the continue-policy run while the names may still resolve = %s %q; want it left RUNNING for adoption", record.Status, record.Error)
	}
	if active, projectActive := activeRunCounts(first.runner); active != 3 || projectActive != 3 {
		t.Fatalf("fixture: the slot's runs must still hold concurrency and quota, got %d / %d", active, projectActive)
	}
	if !srv.hasLocalActiveSlotWork(1) {
		t.Fatal("M1: a slot whose runs have not ended must report local work")
	}
	if f.dials.Load() != 0 {
		t.Fatalf("H1: %d generator dials while slot 0's names do not resolve; want none", f.dials.Load())
	}

	resolve := func(id string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/"+id+"/interrupted-stop/resolve",
			strings.NewReader(`{"attestation":"`+interruptedRunResolutionAttestation+`","note":"generator pods deleted"}`))
		req.SetPathValue("id", id)
		srv.handleResolveInterruptedRun(rec, req)
		return rec
	}
	if rec := resolve("r7-attest"); rec.Code != http.StatusOK {
		t.Fatalf("M-a: attestation for a run the recovering holder held = %d %s; want 200", rec.Code, rec.Body.String())
	}
	if record := f.stored("r7-attest"); record.Status != "FAILED" || !strings.Contains(record.Error, "attested") {
		t.Fatalf("M-a: attested run = %s %q; want FAILED with the attestation", record.Status, record.Error)
	}
	if reservation, err := f.st.GetTestQuotaReservation(context.Background(), "r7-attest"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("M-a: attested run's quota reservation = %+v %v; want it released", reservation, err)
	}
	if first.leadership.IsAdmitted() {
		t.Fatal("the attestation must not open admission")
	}
	first.lose(t) // for example, an operator deletes the stuck pod

	const runFailAfter = 1500 * time.Millisecond
	second := f.takeSlotUnverified("worker-second", runFailAfter, nil)
	waitForCondition(t, 10*time.Second, func() bool {
		return f.stored("r7-continue").Status == "FAILED" && f.stored("r7-fail").Status == "FAILED"
	}, "the second successor ends the slot's runs")
	notBefore := second.acquiredAt.Add(runFailAfter)
	f.requireEndedUnverified("r7-fail", notBefore)
	f.requireEndedUnverified("r7-continue", notBefore)
	if active, projectActive := activeRunCounts(second.runner); active != 0 || projectActive != 0 {
		t.Fatalf("H1: concurrency / project quota after the runs ended = %d / %d, want 0 / 0", active, projectActive)
	}
	if second.leadership.IsAdmitted() {
		t.Fatal("H1: admission must stay closed until the bind succeeds")
	}
	if active, _, _ := srv.executionRecovery.snapshot(); !active {
		t.Fatal("H1: recovery must still be waiting for slot 0's names")
	}
	if srv.hasLocalActiveSlotWork(1) {
		t.Fatal("M1: once the runs ended, a recovery waiting for slot 0's names is not local work")
	}
	if f.dials.Load() != 0 {
		t.Fatalf("H1: %d generator dials while slot 0's names do not resolve; want none", f.dials.Load())
	}
}

// holdRefusingStore refuses the unverified-recovery hold of one run: its
// first limit writes, or every write when limit is zero.
type holdRefusingStore struct {
	*storage.SQLiteStore
	refuse   string
	limit    int32
	refusals atomic.Int32
}

func (s *holdRefusingStore) UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status string, endTime *time.Time, errStr, summary, leaseName, leaseOwnerID string) (storage.TestStatusTransitionResult, error) {
	if id == s.refuse && status == "STOPPING" && strings.Contains(errStr, slotTargetsUnverifiedHoldPhrase) &&
		(s.limit == 0 || s.refusals.Load() < s.limit) {
		s.refusals.Add(1)
		return "", errors.New("injected: hold refused")
	}
	return s.SQLiteStore.UpdateTestStatusIfActiveAndLeaseHeldWithSummary(id, status, endTime, errStr, summary, leaseName, leaseOwnerID)
}

// TestUnverifiedRecoveryEndsHeldRunsWhenAnotherHoldKeepsFailing (round-7
// Low): one run's hold keeps failing; the run that was held still ends once
// the run end delay has passed, and the other keeps waiting, held by
// reconcile, for stop proof or attestation.
func TestUnverifiedRecoveryEndsHeldRunsWhenAnotherHoldKeepsFailing(t *testing.T) {
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r7l-held": "", "r7l-refused": ""}, nil)
	const runFailAfter = time.Second
	store := &holdRefusingStore{SQLiteStore: f.st, refuse: "r7l-refused"}
	successor := f.takeSlotUnverified("worker-low", runFailAfter, store)
	if !successor.runner.durableExecutionFence {
		t.Fatal("fixture: the runner must fence its writes")
	}
	waitForCondition(t, 5*time.Second, func() bool { return store.refusals.Load() > 0 }, "the hold of r7l-refused is refused")
	waitForCondition(t, 10*time.Second, func() bool { return f.stored("r7l-held").Status == "FAILED" }, "the held run ends")
	f.requireEndedUnverified("r7l-held", successor.acquiredAt.Add(runFailAfter))
	if record := f.stored("r7l-refused"); record.Status != "STOPPING" || record.EndTime != nil || strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase) {
		t.Fatalf("the run whose hold was refused = %s %q; want it still held by reconcile, not ended", record.Status, record.Error)
	}
}

// TestUnverifiedRecoveryEndsNoRunOnceItsBindSucceeded (round-8 M1): slot 0's
// name resolves long enough for one bind of the successor's recovery to
// succeed, so the run recovery runs: it offers a continue-policy run for
// adoption, which fails (its generator does not answer), and holds another
// whose key material it cannot open. A later step fails, and the name stops
// resolving again. The successor may have claimed generators, so past its
// run end delay, and in its final try when it steps down, it ends none of
// the slot's runs, not even the one it held before the bind: they wait for
// stop proof or the attestation. While it recovers it takes the attestation
// of a run its recovery held with the note, and refuses it for a held run
// without the note.
func TestUnverifiedRecoveryEndsNoRunOnceItsBindSucceeded(t *testing.T) {
	foreign, err := keywrap.NewLocalAESKeyWrapper(keywrap.LocalKeyOptions{Key: bytes.Repeat([]byte("m"), 32), KeyID: "test"})
	if err != nil {
		t.Fatalf("foreign key wrapper: %v", err)
	}
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r8m1-continue": failoverPolicyContinue, "r8m1-sealed": failoverPolicyContinue, "r8m1-fail": ""},
		map[string]unverifiedRunExtra{"r8m1-sealed": {sealer: foreign}})
	srv := f.srv
	// The slots' generators by address, so binding them needs no DNS; slot
	// 1's is the one the continue-policy runs' checkpoints name.
	srv.rawGeneratorTargets = []string{"10.97.6.{slot}:9090"}
	var calls atomic.Int32
	bound := make(chan error, 1)
	const runFailAfter = 500 * time.Millisecond
	successor := f.takeSlot("worker-flap", successorOptions{runFailAfter: runFailAfter, unverifiedGiveUp: 3 * time.Second, step: func() error {
		if calls.Add(1) != 2 {
			return unverifiedRecoveryError()
		}
		// The name resolves: the bind and the run recovery run.
		err := srv.runExecutionRecoverySteps()
		bound <- err
		if err != nil {
			return err
		}
		return errors.New("injected: a later recovery step failed")
	}})
	select {
	case err := <-bound:
		if err != nil {
			t.Fatalf("fixture: the recovery steps once the name resolved = %v; want them to succeed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fixture: the name never resolved")
	}
	if f.dials.Load() == 0 {
		t.Fatal("fixture: the run recovery must have offered r8m1-continue to its generator")
	}
	if record := f.stored("r8m1-sealed"); record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) || strings.Contains(record.Error, slotTargetsUnverifiedHoldPhrase) {
		t.Fatalf("fixture: the run whose key material could not be opened = %s %q; want it held without the note", record.Status, record.Error)
	}
	if !srv.recoveringSlotHolderMayResolve("r8m1-fail") {
		t.Fatal("fixture: the recovering holder takes the attestation of the run its recovery held with the note")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tests/r8m1-sealed/interrupted-stop/resolve",
		strings.NewReader(`{"attestation":"`+interruptedRunResolutionAttestation+`","note":"generator pods deleted"}`))
	req.SetPathValue("id", "r8m1-sealed")
	srv.handleResolveInterruptedRun(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("L3: attestation for a held run without the note on a recovering holder = %d %s; want 503 until admission", rec.Code, rec.Body.String())
	}
	if active, _, _ := srv.executionRecovery.snapshot(); !active || !successor.leadership.IsLeader() || successor.leadership.IsAdmitted() {
		t.Fatal("fixture: the attestation must reach a holder that is still recovering")
	}

	select {
	case <-successor.done:
	case <-time.After(15 * time.Second):
		t.Fatal("recovery never gave up")
	}
	if calls.Load() < 4 {
		t.Fatalf("fixture: %d attempts; want several past the run end delay", calls.Load())
	}
	if successor.leadership.IsLeader() {
		t.Fatal("fixture: the successor must step down once its budget ran out")
	}
	for _, id := range []string{"r8m1-continue", "r8m1-sealed", "r8m1-fail"} {
		record := f.stored(id)
		if isTerminalTestStatus(record.Status) || record.EndTime != nil {
			t.Fatalf("M1: %s was ended by a term whose bind succeeded: %s %q", id, record.Status, record.Error)
		}
		if reservation, err := f.st.GetTestQuotaReservation(context.Background(), id); err != nil || reservation.ExecutionSlot != 1 {
			t.Fatalf("M1: %s quota reservation = %+v %v; want it kept until the run ends", id, reservation, err)
		}
	}
	if !f.heldUnverified("r8m1-fail") {
		t.Fatalf("M1: the run held before the bind = %q; want it still held with the note, for a later term", f.stored("r8m1-fail").Error)
	}
}

// TestUnverifiedRecoveryRetriesAHoldThatFailedAtTheEnd (round-8 M2): at the
// run end the hold of the continue-policy run fails once while the run held
// earlier ends; the next attempt holds and ends the continue-policy run too.
func TestUnverifiedRecoveryRetriesAHoldThatFailedAtTheEnd(t *testing.T) {
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r8m2-continue": failoverPolicyContinue, "r8m2-fail": ""}, nil)
	const runFailAfter = time.Second
	// One hold: each of its durable write attempts is refused.
	store := &holdRefusingStore{SQLiteStore: f.st, refuse: "r8m2-continue", limit: durableTransitionAttempts}
	successor := f.takeSlotUnverified("worker-m2", runFailAfter, store)
	if !successor.runner.durableExecutionFence {
		t.Fatal("fixture: the runner must fence its writes")
	}
	waitForCondition(t, 10*time.Second, func() bool { return f.stored("r8m2-continue").Status == "FAILED" },
		"the continue-policy run ends once its hold succeeds")
	if got := store.refusals.Load(); got != durableTransitionAttempts {
		t.Fatalf("fixture: %d refused writes; want one failed hold (%d)", got, durableTransitionAttempts)
	}
	notBefore := successor.acquiredAt.Add(runFailAfter)
	f.requireEndedUnverified("r8m2-fail", notBefore)
	f.requireEndedUnverified("r8m2-continue", notBefore)
}

// TestUnverifiedRecoveryEndsHeldRunsOnItsFinalAttempt (round-8 L6 and L1):
// the successor's first attempt fails on slot 0's unresolved name and holds
// the run a CI abort was stopping, whose recorded reason is long; then the
// bind fails on a configuration conflict until the ordinary budget runs out.
// Only the final try before stepping down, past the run end delay, can end
// the runs: it holds the continue-policy run and ends both, the stopping one
// ABORTED with its CI abort reason and the hold's note kept.
func TestUnverifiedRecoveryEndsHeldRunsOnItsFinalAttempt(t *testing.T) {
	ciReason := "ci abort reason: timed_out; " + strings.Repeat("the pipeline step timed out waiting for the run; ", 22)
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r8f-continue": failoverPolicyContinue, "r8f-stop": ""}, map[string]unverifiedRunExtra{"r8f-stop": {stop: ciReason}})
	var calls atomic.Int32
	const runFailAfter = time.Second
	successor := f.takeSlot("worker-final", successorOptions{runFailAfter: runFailAfter, giveUp: 1200 * time.Millisecond, step: func() error {
		if calls.Add(1) == 1 {
			return unverifiedRecoveryError()
		}
		return errors.New("slot 1 generator target configuration conflict: injected")
	}})
	select {
	case <-successor.done:
	case <-time.After(15 * time.Second):
		t.Fatal("recovery never gave up")
	}
	if successor.leadership.IsLeader() {
		t.Fatal("fixture: the successor must step down once its budget ran out")
	}
	notBefore := successor.acquiredAt.Add(runFailAfter)
	f.requireEndedUnverified("r8f-continue", notBefore)
	f.requireEndedUnverifiedAs("r8f-stop", "ABORTED", notBefore)
	if got := ciAbortReasonFromError(f.stored("r8f-stop").Error); got != "timed_out" {
		t.Fatalf("L1: the ended run's CI abort reason = %q, want timed_out", got)
	}
}

// TestUnverifiedRecoveryEndsNoRunOnceAnotherBindSucceeded (round-9 L1): while
// the successor's recovery waits for slot 0's name, a bind of the slot
// outside recovery (a drop-pool or metadata-patch bind) succeeds, so the
// term may claim generators, although recovery's own binds keep failing on
// the name. Past its run end delay, and in its final try when it steps
// down, recovery ends none of the slot's runs, not even the one it held
// before that bind.
func TestUnverifiedRecoveryEndsNoRunOnceAnotherBindSucceeded(t *testing.T) {
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r9l1-continue": failoverPolicyContinue, "r9l1-fail": ""}, nil)
	srv := f.srv
	srv.rawGeneratorTargets = []string{"10.97.6.{slot}:9090"}
	var calls atomic.Int32
	bound := make(chan error, 1)
	const runFailAfter = 500 * time.Millisecond
	successor := f.takeSlot("worker-other-bind", successorOptions{runFailAfter: runFailAfter, unverifiedGiveUp: 3 * time.Second, step: func() error {
		if calls.Add(1) == 2 {
			bound <- srv.bindAndValidateSlotGeneratorTargets(1)
		}
		return unverifiedRecoveryError()
	}})
	select {
	case err := <-bound:
		if err != nil {
			t.Fatalf("fixture: the bind outside recovery = %v; want it to succeed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fixture: the bind outside recovery never ran")
	}
	select {
	case <-successor.done:
	case <-time.After(15 * time.Second):
		t.Fatal("recovery never gave up")
	}
	if calls.Load() < 4 {
		t.Fatalf("fixture: %d attempts; want several past the run end delay", calls.Load())
	}
	if successor.leadership.IsLeader() {
		t.Fatal("fixture: the successor must step down once its budget ran out")
	}
	for _, id := range []string{"r9l1-continue", "r9l1-fail"} {
		record := f.stored(id)
		if isTerminalTestStatus(record.Status) || record.EndTime != nil {
			t.Fatalf("L1: %s was ended by a term whose bind outside recovery succeeded: %s %q", id, record.Status, record.Error)
		}
		if reservation, err := f.st.GetTestQuotaReservation(context.Background(), id); err != nil || reservation.ExecutionSlot != 1 {
			t.Fatalf("L1: %s quota reservation = %+v %v; want it kept until the run ends", id, reservation, err)
		}
	}
	if !f.heldUnverified("r9l1-fail") {
		t.Fatalf("fixture: the run held before the bind = %q; want it still held with the note", f.stored("r9l1-fail").Error)
	}
}

// TestUnverifiedRecoveryKeepsTheCIAbortReasonWithManyNames (round-9 L2): a CI
// abort was stopping the run with a long recorded reason, and dozens of slot
// 0's names do not resolve, so the hold's note cannot follow the reason. The
// run still ends ABORTED with its CI abort reason readable.
func TestUnverifiedRecoveryKeepsTheCIAbortReasonWithManyNames(t *testing.T) {
	ciReason := "ci abort reason: timed_out; " + strings.Repeat("the pipeline step timed out waiting for the run; ", 22)
	f := newUnverifiedRecoveryFixture(t, map[string]string{"r9l2-stop": ""}, map[string]unverifiedRunExtra{"r9l2-stop": {stop: ciReason}})
	names := []string{unverifiedRecoveryTestName}
	for i := 1; i < 40; i++ {
		names = append(names, fmt.Sprintf("gen0-%02d.generators.loadtest.svc:9090", i))
	}
	const runFailAfter = time.Second
	successor := f.takeSlot("worker-ci", successorOptions{runFailAfter: runFailAfter, step: func() error {
		return &slotTargetsUnverifiedError{slot: 1, names: names}
	}})
	waitForCondition(t, 10*time.Second, func() bool { return f.stored("r9l2-stop").Status == "ABORTED" }, "the CI-stopped run ends")
	f.requireEndedUnverifiedAs("r9l2-stop", "ABORTED", successor.acquiredAt.Add(runFailAfter))
	if got := ciAbortReasonFromError(f.stored("r9l2-stop").Error); got != "timed_out" {
		t.Fatalf("L2: the ended run's CI abort reason = %q, want timed_out (error %q)", got, f.stored("r9l2-stop").Error)
	}
}
