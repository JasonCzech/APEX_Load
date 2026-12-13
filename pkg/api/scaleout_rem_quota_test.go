package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/config"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/storage"
)

// remQuotaGoalStartRunner returns a slot-0 runner on SQLite and a 4-VUser goal
// run whose goal allows 50 VUsers, marked INITIALIZING in the claimed term.
func remQuotaGoalStartRunner(t *testing.T, scaleOut bool) (*TestRunner, *storage.SQLiteStore, *ManagedTest) {
	t.Helper()
	t.Setenv(config.EnvArchiveDir, t.TempDir())
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "rem-quota-ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadership := newExecutionLeadership(store, "rem-quota-ledger")
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("did not acquire leadership")
	}
	t.Cleanup(leadership.relinquish)
	opts := []TestRunnerOption{WithExecutionLeadership(leadership)}
	if scaleOut {
		opts = append(opts, WithScaleOut(true, 2))
	}
	runner := NewTestRunner(1, NewHub(), store, opts...)
	runner.StoreScript(&dsl.Script{
		ID: "rem-quota-script", Name: "Rem Quota", Protocol: "http", Version: "1.0.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{{Name: "request", Type: "request", Method: "GET", Target: "/"}},
	})
	created, err := runner.CreateTest(CreateTestRequest{
		Name: "Goal ledger", Duration: "5m",
		Groups: []CreateGroupEntry{{Name: "buyers", ScriptID: "rem-quota-script", VUsers: 4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	executingTerm, executionFence, _, err := runner.generatorExecutionClaim()
	if err != nil {
		t.Fatal(err)
	}
	goalMax := 50
	runner.mu.Lock()
	test := runner.tests[created.ID]
	test.GoalConfig = &GoalConfig{MaxVUsers: &goalMax}
	test.Status = "INITIALIZING"
	test.executionGeneration = executingTerm
	test.executionFence = executionFence
	runner.mu.Unlock()
	return runner, store, test
}

// TestRemQuotaSlot0LedgerUsesAdmissionFigure (SO-14): a slot-0 start and a
// grant reserve the figure admission decided on. With scale-out that is
// max(managedTestCapacityVUsers, admissionVUserCeiling), so a goal run's
// max_vusers counts; without it the start record carries the baseline figure,
// which does not (whether a ledger row is written then is the single
// controller baseline's business, not asserted here).
func TestRemQuotaSlot0LedgerUsesAdmissionFigure(t *testing.T) {
	t.Run("scale-out off start record", func(t *testing.T) {
		runner, _, test := remQuotaGoalStartRunner(t, false)
		runner.mu.Lock()
		want := runner.admissionQuotaVUsers(test)
		got := runner.newManagedTestStartPersistenceSnapshot(test).record.PrecomputedQuotaCeiling
		runner.mu.Unlock()
		if want != 4 || got != want {
			t.Fatalf("flag-off start record figure = %d (admission %d), want the baseline 4", got, want)
		}
	})

	t.Run("scale-out slot-0 start", func(t *testing.T) {
		runner, store, test := remQuotaGoalStartRunner(t, true)
		runner.mu.Lock()
		want := max(managedTestCapacityVUsers(test), admissionVUserCeiling(test))
		admitted := runner.admissionQuotaVUsers(test)
		got := runner.newManagedTestStartPersistenceSnapshot(test).record.PrecomputedQuotaCeiling
		saveErr := runner.saveManagedTestStartRecord(test)
		runner.mu.Unlock()
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		if want != 50 || admitted != want || got != want {
			t.Fatalf("scale-out start figure = %d (admission %d), want max(capacity, ceiling) = %d (50)", got, admitted, want)
		}
		res, err := store.GetTestQuotaReservation(context.Background(), test.ID)
		if err != nil {
			t.Fatalf("GetTestQuotaReservation: %v", err)
		}
		if res.ReservedVUsers != want {
			t.Fatalf("slot-0 ledger reserved_vusers = %d, want the admission figure %d", res.ReservedVUsers, want)
		}
	})

	t.Run("scale-out grant", func(t *testing.T) {
		store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "rem-quota-grant.db"))
		l := newExecutionLeadership(store, "ctrl-rem-quota-grant")
		l.tick()
		defer l.relinquish()
		okLease, wLease, lErr := store.TryAcquireSchedulerLeaseTerm(storage.WorkerExecutionLeasePrefix+"1", "w1", time.Now().UTC(), 30*time.Second)
		if lErr != nil || !okLease || wLease == nil {
			t.Fatalf("acquire worker slot 1 lease: ok=%v err=%v", okLease, lErr)
		}
		defer func() { _ = store.ReleaseSchedulerLease(storage.WorkerExecutionLeasePrefix+"1", wLease.OwnerID) }()
		tr := NewTestRunner(2, NewHub(), store, WithExecutionLeadership(l), WithScaleOut(true, 2))
		tr.durableExecutionFence = true
		tr.projectStore = store
		tr.scenarioStore = store
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		goalMax := 50
		mt := &ManagedTest{
			ID: "t-rem-quota-grant", RefKey: "ref-rem-quota-grant", ProjectID: storage.DefaultProjectID,
			Name: "Goal grant", Status: "QUEUED", placementState: "unbound", CreatedAt: now,
			Groups: []TestGroup{{Name: "g1", VUsers: 4}}, TotalVUsers: 4,
			GoalConfig: &GoalConfig{MaxVUsers: &goalMax},
			groupSpecs: []engine.GroupConfig{{Name: "g1", VUsers: 4, Script: &dsl.Script{ID: "s-rem-quota", Name: "S", ProjectID: storage.DefaultProjectID}}},
		}
		if err := store.SaveTest(&storage.TestRecord{
			ID: mt.ID, RefKey: mt.RefKey, ProjectID: mt.ProjectID, Name: mt.Name, Status: "QUEUED",
			TotalVUsers: 4, Duration: 60, StartTime: now, Groups: []any{map[string]any{"name": "g1", "vusers": 4}},
			PlacementState: "unbound",
		}); err != nil {
			t.Fatal(err)
		}
		tr.mu.Lock()
		tr.tests[mt.ID] = mt
		want := max(managedTestCapacityVUsers(mt), admissionVUserCeiling(mt))
		tr.mu.Unlock()
		grantReq, _, grantErr := tr.issueGrantForRemoteSlot(context.Background(), mt.ID, slotPlacementCandidate{Slot: 1, OwnerID: wLease.OwnerID, Generation: wLease.Generation}, StartTestOptions{}, term)
		if grantErr != nil || grantReq == nil {
			t.Fatalf("issueGrantForRemoteSlot: req=%v err=%v", grantReq, grantErr)
		}
		res, err := store.GetTestQuotaReservation(context.Background(), mt.ID)
		if err != nil {
			t.Fatalf("GetTestQuotaReservation: %v", err)
		}
		if want != 50 || res.ReservedVUsers != want {
			t.Fatalf("grant reserved_vusers = %d, want max(capacity, ceiling) = %d (50)", res.ReservedVUsers, want)
		}
	})
}

type connDoneShakeoutTransitionStore struct {
	*wp32LaunchSlotStore
	failRemaining atomic.Int32
}

func (f *connDoneShakeoutTransitionStore) TransitionTestFromShakeout(t storage.TestShakeoutTransition) (storage.TestStatusTransitionResult, error) {
	if f.failRemaining.Load() > 0 {
		f.failRemaining.Add(-1)
		return "", fmt.Errorf("transition test from shakeout: %w", sql.ErrConnDone)
	}
	return f.wp32LaunchSlotStore.TransitionTestFromShakeout(t)
}

// TestRemQuotaClosedConnectionKeepsRetainedShakeoutOutcome (SO-27): a closed
// connection while a worker persists a retained shakeout outcome must keep
// the outcome so the next sweep resumes it, instead of dropping it and leaving
// the run in SHAKEOUT holding its reservation. A closed database is not
// retried (L6): the store never reopens, so the retry loop would spin until
// the process exits.
func TestRemQuotaClosedConnectionKeepsRetainedShakeoutOutcome(t *testing.T) {
	if !shakeoutOutcomePersistRetryable(fmt.Errorf("write: %w", sql.ErrConnDone)) {
		t.Fatal("a closed connection must keep the retained outcome")
	}
	if shakeoutOutcomePersistRetryable(errors.New("sql: database is closed")) {
		t.Fatal("a closed database must not keep a retry loop spinning")
	}
	if shakeoutOutcomePersistRetryable(errNotExecutionLeader) {
		t.Fatal("a lost term must still drop the retained outcome")
	}

	base := newMultiSlotMemoryLeaseStore(t, "rem-quota-so27.db")
	flaky := &connDoneShakeoutTransitionStore{wp32LaunchSlotStore: newWP32LaunchSlotStore(base)}
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)
	primary := startWP24ControllerNode(t, flaky, "rem-so27-primary", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	worker := startWP24ControllerNode(t, flaky, "rem-so27-worker1", keyPath)
	acquireAndAwaitWP24Slot(t, worker, 1)
	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	wTerm, err := worker.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	rec := &storage.TestRecord{
		ID: "t-rem-so27", RefKey: "ref-rem-so27", ProjectID: storage.DefaultProjectID,
		Name: "Closed connection", Status: "PENDING", StartTime: now, Duration: 30,
		Groups: []any{map[string]any{"name": "g1", "vusers": 1}},
	}
	if err := flaky.SaveTest(rec); err != nil {
		t.Fatal(err)
	}
	if held, _, gErr := flaky.IssueTestStartGrantIfLeaseHeld(context.Background(), pTerm.ownerID, pTerm.generation, storage.TestStartGrantInput{
		TestID: rec.ID, ProjectID: rec.ProjectID, TargetSlot: 1,
		GrantOwnerID: wTerm.ownerID, GrantGeneration: wTerm.generation, GrantID: "grant-so27", ReservedVUsers: 1,
	}); gErr != nil || !held {
		t.Fatalf("IssueTestStartGrantIfLeaseHeld: held=%v err=%v", held, gErr)
	}
	rec.Status = "SHAKEOUT"
	if accepted, aErr := flaky.SaveTestStartWithGrantAcceptance(rec, worker.srv.runner.executionLeaseName(), wTerm.ownerID, storage.TestStartGrantAcceptance{
		GrantID: "grant-so27", ExpectedGeneration: wTerm.generation,
	}, storage.DefaultDeploymentLeaseName, "", ""); aErr != nil || !accepted {
		t.Fatalf("SaveTestStartWithGrantAcceptance: accepted=%v err=%v", accepted, aErr)
	}
	mt := managedTestFromRecord(rec)
	mt.executionSlot = 1
	mt.placementState = "in_window"
	mt.intendedSlot = 1
	mt.lastGrantID = "grant-so27"
	mt.executionFence = wTerm.ownerID
	mt.executionGeneration = wTerm.generation
	mt.pendingScriptShakeoutOutcome = &pendingScriptShakeoutOutcome{
		Report:                ScriptShakeoutReport{Passed: true, Summary: "ok"},
		ExecutableFingerprint: scriptShakeoutInputFingerprint{EvidenceSHA256: "ev", ProcessSHA256: "proc", ReusableAfterRestart: true},
		ExecutionTerm:         wTerm,
		PassStatus:            "PENDING",
		PendingSince:          &now,
		PendingReason:         "waiting after shakeout",
		ReleaseSlotPlacement:  true,
		LastGrantOutcome:      buildLastGrantOutcomeSnapshot("grant-so27", "PENDING", nil, "waiting after shakeout"),
		HasWakeMetadata:       true,
		WakePromoteOnSuccess:  true,
		WakeWaitKind:          "retry",
	}
	worker.srv.runner.mu.Lock()
	worker.srv.runner.tests[mt.ID] = mt
	worker.srv.runner.mu.Unlock()
	worker.srv.runner.peerCommandCaller = func(context.Context, int, string, any, any, int64) (int, error) {
		return http.StatusOK, nil
	}

	flaky.failRemaining.Store(20)
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	status := worker.srv.runner.tests[mt.ID].Status
	retained := worker.srv.runner.tests[mt.ID].pendingScriptShakeoutOutcome != nil
	worker.srv.runner.mu.RUnlock()
	if status != "SHAKEOUT" || !retained {
		t.Fatalf("SO-27: after a closed connection got status=%q retained=%v, want SHAKEOUT with the outcome retained", status, retained)
	}

	flaky.failRemaining.Store(0)
	worker.srv.resumeRetainedWorkerShakeoutOutcomes(1)
	worker.srv.runner.mu.RLock()
	status = worker.srv.runner.tests[mt.ID].Status
	retained = worker.srv.runner.tests[mt.ID].pendingScriptShakeoutOutcome != nil
	worker.srv.runner.mu.RUnlock()
	if status != "PENDING" || retained {
		t.Fatalf("SO-27: next sweep got status=%q retained=%v, want PENDING with the outcome applied", status, retained)
	}
}

// TestRemQuotaGrantNon2xxAnswerIsNotAVerdict (admission Low): a non-2xx
// execute-start-grant answer is never read as a commit or a refusal, whatever
// its JSON body says.
func TestRemQuotaGrantNon2xxAnswerIsNotAVerdict(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "rem-quota-4xx.db"))
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)
	primary := startWP24ControllerNode(t, store, "rem-4xx-p", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	pTerm, err := primary.srv.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []executeStartGrantResponse{
		{GrantID: "grant-4xx", Accepted: true, CommittedInWindow: true, OutcomeStatus: "RUNNING"},
		{GrantID: "grant-4xx", RefusedPreWindow: true, ErrorCode: "launch_conflict", ErrorMessage: "refused"},
	} {
		body := body
		primary.srv.runner.peerCommandCaller = func(_ context.Context, _ int, _ string, _ any, respOut any, _ int64) (int, error) {
			raw, _ := json.Marshal(body)
			_ = json.Unmarshal(raw, respOut)
			return http.StatusConflict, nil
		}
		fallback, execErr := primary.srv.runner.dispatchRemoteStartGrantWithFallback(context.Background(), &executeStartGrantRequest{
			TestID: "t-rem-4xx", GrantID: "grant-4xx", GrantSlot: 1, GrantOwnerID: "w", GrantGeneration: 9,
		}, pTerm, nil)
		var unavailable *remoteGrantAdmissionUnavailableError
		if fallback || !errors.As(execErr, &unavailable) {
			t.Fatalf("409 with body %+v returned (%v, %v), want an admission-unavailable error", body, fallback, execErr)
		}
	}
}

// TestRemQuotaWorkerCommandsRefuseVerifiedSenderWithoutSlot (admission Low):
// the worker-scoped primary commands refuse an authenticated sender that holds
// no slot, in the handler as well as at routing.
func TestRemQuotaWorkerCommandsRefuseVerifiedSenderWithoutSlot(t *testing.T) {
	store := newWP32LaunchSlotStore(newMultiSlotMemoryLeaseStore(t, "rem-quota-noslot.db"))
	keyPath := filepath.Join(t.TempDir(), "peer.key")
	writeWP24KeyRingFile(t, keyPath, []byte("01234567890123456789012345678901"), nil)
	primary := startWP24ControllerNode(t, store, "rem-noslot-p", keyPath)
	acquireAndAwaitWP24Slot(t, primary, 0)
	peerCtx := context.WithValue(context.Background(), verifiedPeerContextKey{}, verifiedPeerInfo{
		SourceController: "standby", SenderRole: "standby", HasSenderSlot: false,
	})
	for _, tc := range []struct {
		name    string
		body    string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{"void-refused-grant", `{"test_id":"t-x","grant_id":"g-x","grant_slot":1,"grant_owner_id":"w","grant_generation":3}`, primary.srv.handleInternalVoidRefusedGrant},
		{"reserve-run-quota", `{"test_id":"t-x","new_reserved_vusers":5,"worker_slot":1,"execution_generation":3}`, primary.srv.handleInternalReserveRunQuota},
		{"release-run-quota", `{"test_id":"t-x","target_reserved_vusers":0,"floor_vusers":0,"worker_slot":1,"execution_generation":3}`, primary.srv.handleInternalReleaseRunQuota},
	} {
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/commands/"+tc.name, strings.NewReader(tc.body)).WithContext(peerCtx)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		tc.handler(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s from a verified sender without a slot answered %d (%s), want 403", tc.name, rr.Code, strings.TrimSpace(rr.Body.String()))
		}
	}
}

// setReconcilePendingPassHook and setPromotePendingPassHook install (or, with
// nil, clear) the runner's test-only pass hooks.
func setReconcilePendingPassHook(tr *TestRunner, hook func(pass int)) {
	if hook == nil {
		tr.reconcilePendingPassHook.Store(nil)
		return
	}
	tr.reconcilePendingPassHook.Store(&hook)
}

func setPromotePendingPassHook(tr *TestRunner, hook func()) {
	if hook == nil {
		tr.promotePendingPassHook.Store(nil)
		return
	}
	tr.promotePendingPassHook.Store(&hook)
}

// remQuotaGate is a channel a blocked promotion pass waits on; open closes
// it once, so cleanup can release whatever a failed test left blocked.
type remQuotaGate struct {
	ch   chan struct{}
	once sync.Once
}

func (g *remQuotaGate) open() { g.once.Do(func() { close(g.ch) }) }

// remQuotaPromotion is a scale-out slot-0 runner whose promotion passes are
// counted, and the first len(release) of them blocked until their gate opens.
type remQuotaPromotion struct {
	tr         *TestRunner
	leadership *executionLeadership
	passes     atomic.Int32
	maxRunning atomic.Int32
	started    []chan struct{}
	release    []*remQuotaGate
}

// remQuotaPromotionRunner returns a scale-out slot-0 runner on SQLite with no
// server loops, so every promotion pass comes from the test, and a hook that
// counts passes and blocks the first gates of them on their gates. The
// lease is renewed every second for the test's whole run (round-2 L4: a slow
// -race run must not lose slot 0 between steps). Cleanup opens the gates,
// waits for the promotion reruns, stops renewing and closes the store, in
// that order.
func remQuotaPromotionRunner(t *testing.T, name string, gates int) *remQuotaPromotion {
	t.Helper()
	p := &remQuotaPromotion{}
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), name+".db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadership := newExecutionLeadership(store, name)
	p.leadership = leadership
	leadership.tick()
	if !leadership.IsAdmitted() {
		t.Fatal("did not acquire slot 0")
	}
	stopRenewing := make(chan struct{})
	renewing := make(chan struct{})
	go func() {
		defer close(renewing)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopRenewing:
				return
			case <-ticker.C:
				leadership.tick()
			}
		}
	}()
	t.Cleanup(func() {
		close(stopRenewing)
		<-renewing
		leadership.relinquish()
	})
	tr := NewTestRunner(1, NewHub(), store, WithExecutionLeadership(leadership), WithScaleOut(true, 2))
	p.tr = tr
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tr.waitPromotePendingReruns(ctx); err != nil {
			t.Errorf("a promotion rerun outlived the test: %v", err)
		}
	})
	for range gates {
		p.started = append(p.started, make(chan struct{}))
		p.release = append(p.release, &remQuotaGate{ch: make(chan struct{})})
	}
	t.Cleanup(func() {
		for _, gate := range p.release {
			gate.open()
		}
	})
	var running atomic.Int32
	setPromotePendingPassHook(tr, func() {
		n := running.Add(1)
		for {
			m := p.maxRunning.Load()
			if n <= m || p.maxRunning.CompareAndSwap(m, n) {
				break
			}
		}
		if pass := int(p.passes.Add(1)); pass <= gates {
			close(p.started[pass-1])
			<-p.release[pass-1].ch
		}
		running.Add(-1)
	})
	t.Cleanup(func() { setPromotePendingPassHook(tr, nil) })
	return p
}

// remQuotaWaitFor waits for ch, failing with what (and whether slot 0 is
// still held, the usual reason a pass never starts) after 10 s.
func remQuotaWaitFor(t *testing.T, leadership *executionLeadership, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s (slot 0 admitted: %v)", what, leadership.IsAdmitted())
	}
}

// remQuotaWaitPromotionIdle waits for the single flight to end.
func remQuotaWaitPromotionIdle(t *testing.T, tr *TestRunner) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		tr.promotePendingMu.Lock()
		active := tr.promotePendingActive
		tr.promotePendingMu.Unlock()
		if !active {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the promotion passes never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRemQuotaPromotePendingTestsSingleFlight (admission Low, L4): with
// scale-out on, overlapping promotePendingTests calls never run passes
// concurrently; the calls that arrive during a pass coalesce into exactly one
// more pass, and that rerun runs in the background, so the caller (which may
// be a synchronous stop or abort) returns after its own pass.
func TestRemQuotaPromotePendingTestsSingleFlight(t *testing.T) {
	p := remQuotaPromotionRunner(t, "rem-quota-promote", 2)
	tr, leadership := p.tr, p.leadership

	callerDone := make(chan struct{})
	go func() {
		tr.promotePendingTests()
		close(callerDone)
	}()
	remQuotaWaitFor(t, leadership, p.started[0], "the first pass did not start")
	var callers sync.WaitGroup
	for i := 0; i < 8; i++ {
		callers.Add(1)
		go func() {
			defer callers.Done()
			tr.promotePendingTests()
		}()
	}
	callers.Wait() // each call during the pass only marks it dirty
	if got := p.passes.Load(); got != 1 {
		t.Fatalf("calls during a pass ran passes of their own: passes = %d", got)
	}
	p.release[0].open()
	remQuotaWaitFor(t, leadership, p.started[1], "the coalesced rerun did not start")
	// The rerun is still blocked, yet the first caller has returned.
	remQuotaWaitFor(t, leadership, callerDone, "the caller was held for the coalesced rerun")
	p.release[1].open()
	remQuotaWaitPromotionIdle(t, tr)
	if got := p.passes.Load(); got != 2 {
		t.Fatalf("promotion passes = %d, want the first plus one coalesced rerun", got)
	}
	if got := p.maxRunning.Load(); got != 1 {
		t.Fatalf("concurrent promotion passes = %d, want 1", got)
	}
	// With the flight idle, the next call runs its own pass before returning.
	tr.promotePendingTests()
	if got := p.passes.Load(); got != 3 {
		t.Fatalf("an idle call ran %d passes in total, want 3", got)
	}
}

// TestRemQuotaPromotePendingRerunsStopAtShutdown (round-2 L3): the rerun
// goroutine is counted, so shutdown waits for it before the store closes, and
// once shutdown has begun it starts no further pass, even one a wake asked
// for while its pass ran.
func TestRemQuotaPromotePendingRerunsStopAtShutdown(t *testing.T) {
	p := remQuotaPromotionRunner(t, "rem-quota-promote-shutdown", 2)
	tr, leadership := p.tr, p.leadership

	go tr.promotePendingTests()
	remQuotaWaitFor(t, leadership, p.started[0], "the first pass did not start")
	tr.promotePendingTests() // marks the pass dirty
	p.release[0].open()
	remQuotaWaitFor(t, leadership, p.started[1], "the coalesced rerun did not start")
	tr.promotePendingTests() // asks the rerun for one more pass

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	err := tr.waitPromotePendingReruns(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting for reruns while one is blocked returned %v, want the wait to time out: the rerun is not counted", err)
	}

	tr.beginShutdown()
	p.release[1].open()
	remQuotaWaitPromotionIdle(t, tr)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := tr.waitPromotePendingReruns(ctx); err != nil {
		t.Fatalf("the rerun did not end after shutdown: %v", err)
	}
	if got := p.passes.Load(); got != 2 {
		t.Errorf("promotion passes = %d, want 2: a pass ran after shutdown began", got)
	}
}

// TestRemQuotaRuntimeFiguresBehindMigration118Cases (round-3 L3): the
// reservations the migration 118 storage test seeds as written by the runtime
// carry the figures the runtime admits and records, with scale-out on or off.
// Static groups no mapping covers count only while they run together; a
// profile's mappings are summed at their peaks.
func TestRemQuotaRuntimeFiguresBehindMigration118Cases(t *testing.T) {
	for _, tc := range []struct {
		name string
		test *ManagedTest
		want int
	}{
		{
			name: "static groups one after the other",
			test: &ManagedTest{
				TotalVUsers: 200,
				Duration:    time.Hour,
				Groups: []TestGroup{
					{Name: "first", VUsers: 100, TargetDuration: "30m"},
					{Name: "second", VUsers: 100, TargetDuration: "30m", StartOffset: "30m"},
				},
			},
			want: 100,
		},
		{
			name: "a mapped group with unmapped groups one after the other",
			test: &ManagedTest{
				TotalVUsers: 110,
				Duration:    time.Hour,
				Groups: []TestGroup{
					{Name: "a", VUsers: 10},
					{Name: "b", VUsers: 50, TargetDuration: "30m"},
					{Name: "c", VUsers: 50, TargetDuration: "30m", StartOffset: "30m"},
				},
				TrafficProfile: &TrafficProfile{RuntimeTarget: "vusers", Mappings: []TrafficProfileMapping{{GroupName: "a", PeakTarget: 60}}},
			},
			want: 110,
		},
	} {
		for _, scaleOut := range []bool{false, true} {
			tr := &TestRunner{scaleOutEnabled: scaleOut}
			if got := tr.admissionQuotaVUsers(tc.test); got != tc.want {
				t.Errorf("%s (scale-out %v): the runtime reserves %d, want %d", tc.name, scaleOut, got, tc.want)
			}
		}
	}
}
