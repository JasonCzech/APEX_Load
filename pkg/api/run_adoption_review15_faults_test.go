package api

// Review round 15 regressions: a stop racing the evacuation hold's own write
// keeps its actor; a restore's definite answer is not made retryable by the
// background finalization's failure; a live table budget shortfall is busy
// only while other preparations' recovery reservations cause it; and the
// store's failure behind a public check message is logged when a run is held.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Adoption Low 1: a stop that met the evacuation hold's write lost who
// stopped the run. The write read the hold's actor before it took tr.mu, and
// a stop arriving after it released tr.mu but before its status write was
// unregistered with the hold: either way the stop answered 503, the hold was
// written with no stopped-by actor, and nothing retried it.
func TestStopRacingTheEvacuationHoldWriteKeepsItsActor(t *testing.T) {
	stopper := testCreationActor{Type: "user", Subject: "ops@example.test"}
	assertHeldWithActor := func(t *testing.T, f *evacuationRollbackFixture) {
		t.Helper()
		f.awaitHoldRetry(t)
		record, err := f.store.GetTest(f.test.ID)
		if err != nil {
			t.Fatal(err)
		}
		if record.Status != "STOPPING" || !strings.HasPrefix(record.Error, uncertainEvacuationReasonPrefix) ||
			!strings.Contains(record.Error, pendingEvacuationDetail) || record.StoppedBySubject != stopper.Subject {
			t.Fatalf("held run = %s %q stopped_by %q; want the hold with the stop's actor", record.Status, record.Error, record.StoppedBySubject)
		}
		if f.tr.runEvacuationHoldPending(f.test) {
			t.Fatal("the hold is still pending after its retry ended")
		}
		f.tr.mu.RLock()
		held, actor := interruptedEvacuationAwaitingProofLocked(f.test), f.test.StoppedBySubject
		f.tr.mu.RUnlock()
		if !held || actor != stopper.Subject {
			t.Fatalf("in memory: held %v stopped_by %q", held, actor)
		}
	}

	t.Run("while the write waits for the runner lock", func(t *testing.T) {
		f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
		faults := newStatusWriteFaultStore(f.store)
		f.tr.testStore = faults
		f.tr.holdDeferredRunEvacuation(f.test, f.term(), pendingEvacuationDetail)
		f.tr.evacuationHoldsMu.Lock()
		h := f.tr.evacuationHolds[f.test.ID]
		f.tr.evacuationHoldsMu.Unlock()
		if h == nil {
			t.Fatal("no pending hold")
		}
		lock := f.tr.evacuationHoldWriteLock(f.test.ID)
		// With tr.mu held no write of the hold can finish; one the background
		// retry started before it failed on the store and left the hold.
		f.tr.mu.Lock()
		faults.fail.Store(false)
		done := make(chan error, 1)
		go func() { done <- h.persist() }()
		deadline := time.Now().Add(5 * time.Second)
		for lock.TryLock() {
			lock.Unlock()
			if time.Now().After(deadline) {
				f.tr.mu.Unlock()
				t.Fatal("no write took the hold's write lock")
			}
			time.Sleep(time.Millisecond)
		}
		// The write holds its lock and waits for tr.mu.
		time.Sleep(20 * time.Millisecond)
		handled, err := f.tr.stopRunWithPendingEvacuationHoldLocked(f.test, stopper)
		f.tr.mu.Unlock()
		if !handled || !errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("stop = %v %v; want a retryable 503", handled, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("persist: %v", err)
		}
		assertHeldWithActor(t, f)
	})

	t.Run("after the write released the runner lock", func(t *testing.T) {
		f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
		faults := newStatusWriteFaultStore(f.store)
		var armed atomic.Bool
		var stopped atomic.Bool
		var stopErr atomic.Value
		faults.beforeWrite = func() {
			if !armed.CompareAndSwap(true, false) {
				return
			}
			// The hold's status write, outside tr.mu: a stop arrives now.
			f.tr.mu.Lock()
			handled, err := f.tr.stopRunWithPendingEvacuationHoldLocked(f.test, stopper)
			f.tr.mu.Unlock()
			stopped.Store(handled)
			if err != nil {
				stopErr.Store(err)
			}
		}
		f.tr.testStore = faults
		f.tr.holdDeferredRunEvacuation(f.test, f.term(), pendingEvacuationDetail)
		armed.Store(true)
		faults.fail.Store(false)
		waitFor(t, "the stop during the hold's write", func() bool { return !armed.Load() })
		err, _ := stopErr.Load().(error)
		if !stopped.Load() || !errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("stop = %v %v; want a retryable 503", stopped.Load(), err)
		}
		assertHeldWithActor(t, f)
	})
}

// liveTableCheckpointFaultStore fails the live table checkpoint publication
// with err while fail is set.
type liveTableCheckpointFaultStore struct {
	*storage.SQLiteStore
	fail atomic.Bool
	err  error
}

func (s *liveTableCheckpointFaultStore) PublishLiveTableCheckpoint(ctx context.Context, id string, revision uint64, payload []byte, term storage.LiveTableExecutionTerm) error {
	if s.fail.Load() {
		return s.err
	}
	return s.SQLiteStore.PublishLiveTableCheckpoint(ctx, id, revision, payload, term)
}

// Adoption Low 2: a restore that found a table's finalization interrupted
// joined the finalization's own failure into its answer, so a store outage,
// a busy table or a key failure in it made the definite "cannot resume"
// retryable (the whole restore ran again for the window, then the run was
// held) or a key hold. The answer stays definite, the failure is kept as
// text, and the background retry finalizes the tables once the store
// answers.
func TestInterruptedFinalizationRestoreIsDefiniteWhateverItsCleanupAnswers(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "store outage", err: runAdoptionStoreError(errors.New("pq: the database system is in recovery mode"))},
		{name: "busy table", err: liveTableBusyError("project table prior owner is draining")},
		{name: "key failure", err: markedError{err: errors.New("checkpoint key refused"), mark: errRunAdoptionKeyMismatch}},
		{name: "key service outage", err: markedError{err: errors.New("checkpoint key service throttled"), mark: errRunAdoptionKeyAccess}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, _ := newLiveRuntimeFixture(t, "memory", "discard")
			options := &storage.LiveTableOptions{Durability: "durable", EndMode: "discard"}
			test := liveIntegrationNewRun(t, runner, store, "interrupted-cleanup", []storage.ScenarioDataPoolBinding{
				{PoolID: "live-seed", Alias: "first", AccessMode: "live", LiveOptions: options},
				{PoolID: "live-seed", Alias: "second", AccessMode: "live", LiveOptions: options},
			})
			ctx := context.Background()
			if err := runner.prepareLiveTables(ctx, test); err != nil {
				t.Fatal(err)
			}
			firstID, secondID := liveTableID(test.ID, "first"), liveTableID(test.ID, "second")
			run := runner.liveRun(test.ID)
			first := run.tables[firstID]
			if err := first.table.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if err := runner.checkpointLiveTable(ctx, run, first, true); err != nil {
				t.Fatal(err)
			}
			if err := store.CloseLiveTable(ctx, firstID, first.table.Stats().Revision, liveStorageTerm(run.term)); err != nil {
				t.Fatal(err)
			}
			runner.liveTablesMu.Lock()
			delete(runner.liveTables, test.ID)
			runner.liveTablesMu.Unlock()
			// The second table's close (its checkpoint) fails during the
			// restore's finalization.
			faults := &liveTableCheckpointFaultStore{SQLiteStore: store, err: tc.err}
			faults.fail.Store(true)
			runner.dataPoolStore = sqliteOverlay(faults)
			window, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			calls := 0
			err := retryRunAdoptionKeyAccess(window, func() error {
				calls++
				return runner.restoreLiveTables(window, test, run.term)
			})
			if calls != 1 || !errors.Is(err, errLiveTableFinalizationInterrupted) || runAdoptionStepRetryable(err) ||
				errors.Is(err, errRunAdoptionKeyMismatch) || errors.Is(err, errRunAdoptionKeyRefused) || errors.Is(err, tc.err) {
				t.Fatalf("restore = %v after %d calls; want the definite answer, once", err, calls)
			}
			if !strings.Contains(err.Error(), "live table recovery finalization failed") || !strings.Contains(err.Error(), tc.err.Error()) {
				t.Fatalf("restore = %q; want the finalization's failure kept as text", err)
			}
			restored := runner.liveRun(test.ID)
			if restored == nil || !liveTablesClosed(restored) {
				t.Fatal("the frozen tables are not registered closed")
			}
			runner.terminalRetryMu.Lock()
			_, retrying := runner.terminalRetrying[liveTableRetryKey(test.ID, restored)]
			runner.terminalRetryMu.Unlock()
			if !retrying {
				t.Fatal("the failed finalization of the registered tables is not retried")
			}
			faults.fail.Store(false)
			waitFor(t, "the background finalization", func() bool {
				recovery, err := store.ReadLiveTableRecovery(ctx, secondID, test.ProjectID)
				return err == nil && recovery.Table.State == "closed"
			})
		})
	}
}

// Adoption Low 2 (in general): a finalization retry of the run's tables was
// keyed by run and lease owner only, so a retry left by tables a later restore
// of the same term replaced, or by an earlier term of the same process,
// took the slot of the current tables' retry, then ended at its first attempt:
// the current tables got none.
func TestLiveTableRetryOfReplacedTablesDoesNotTakeTheCurrentSlot(t *testing.T) {
	failing := func(f *evacuationRollbackFixture, term executionLeaseTerm) *runLiveTables {
		live := f.registerLiveTables(term)
		// A table without a snapshot fails finalization.
		live.tables = map[string]*runLiveTable{"t": {}}
		return live
	}
	retrying := func(f *evacuationRollbackFixture, key string) bool {
		f.tr.terminalRetryMu.Lock()
		defer f.tr.terminalRetryMu.Unlock()
		_, ok := f.tr.terminalRetrying[key]
		return ok
	}
	f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
	replaced := failing(f, f.term())
	if err := f.tr.finalizeRecoveredLiveTables(context.Background(), f.test, replaced); err == nil {
		t.Fatal("the failing finalization succeeded")
	}
	current := failing(f, f.term())
	if err := f.tr.finalizeRecoveredLiveTables(context.Background(), f.test, current); err == nil {
		t.Fatal("the failing finalization succeeded")
	}
	if !retrying(f, liveTableRetryKey(f.test.ID, current)) {
		t.Fatal("the current tables' retry was dropped for the replaced tables' retry")
	}
	waitFor(t, "the replaced tables' retry to end", func() bool { return !retrying(f, liveTableRetryKey(f.test.ID, replaced)) })
	if !retrying(f, liveTableRetryKey(f.test.ID, current)) {
		t.Fatal("the current tables' retry ended with the replaced tables' retry")
	}
	term := f.term()
	rotated := executionLeaseTerm{ownerID: term.ownerID, generation: term.generation + 1}
	if liveTableTermRetryKey(f.test.ID, term) == liveTableTermRetryKey(f.test.ID, rotated) ||
		liveTableRetryKey(f.test.ID, &runLiveTables{term: term}) == liveTableRetryKey(f.test.ID, &runLiveTables{term: rotated}) {
		t.Fatal("two terms of the same process share a live-table retry key")
	}
	f.tr.liveTablesMu.Lock()
	delete(f.tr.liveTables, f.test.ID)
	f.tr.liveTablesMu.Unlock()
	f.awaitLiveTableRetries(t)
}

// addLiveTableRecoveryReservation adds budget in project to the recovery
// reservations, as another preparation in flight holds it, until the test
// ends or the returned release runs.
func addLiveTableRecoveryReservation(t *testing.T, runner *TestRunner, project string, budget int64) {
	t.Helper()
	runner.liveTablesMu.Lock()
	runner.liveTablesRecoveryReserved += budget
	if runner.liveTablesRecoveryByProject == nil {
		runner.liveTablesRecoveryByProject = map[string]int64{}
	}
	runner.liveTablesRecoveryByProject[project] += budget
	runner.liveTablesMu.Unlock()
	t.Cleanup(func() {
		runner.liveTablesMu.Lock()
		runner.liveTablesRecoveryReserved -= budget
		runner.liveTablesRecoveryByProject[project] -= budget
		if runner.liveTablesRecoveryByProject[project] == 0 {
			delete(runner.liveTablesRecoveryByProject, project)
		}
		runner.liveTablesMu.Unlock()
	})
}

// addInstalledLiveTables registers another run's tables of budget in project,
// which no preparation's end frees.
func addInstalledLiveTables(t *testing.T, runner *TestRunner, id, project string, budget int64) {
	t.Helper()
	runner.liveTablesMu.Lock()
	if runner.liveTables == nil {
		runner.liveTables = map[string]*runLiveTables{}
	}
	runner.liveTables[id] = &runLiveTables{testID: id, projectID: project, budget: budget}
	runner.liveTablesMu.Unlock()
	t.Cleanup(func() {
		runner.liveTablesMu.Lock()
		delete(runner.liveTables, id)
		runner.liveTablesMu.Unlock()
	})
}

// addEvictingProjectTable loads a project table of budget in project that an
// idle release is checkpointing (evicting), which leaves the map once its
// checkpoint is written.
func addEvictingProjectTable(t *testing.T, runner *TestRunner, instance, project string, budget int64) {
	t.Helper()
	ready := make(chan struct{})
	close(ready)
	runner.liveTablesMu.Lock()
	if runner.projectLiveTables == nil {
		runner.projectLiveTables = map[string]*projectLiveTableRuntime{}
	}
	runner.projectLiveTables[instance] = &projectLiveTableRuntime{ready: ready, projectID: project, instanceID: instance, budget: budget, evicting: true}
	runner.liveTablesMu.Unlock()
	t.Cleanup(func() {
		runner.liveTablesMu.Lock()
		delete(runner.projectLiveTables, instance)
		runner.liveTablesMu.Unlock()
	})
}

// Adoption Low 3: a live table budget shortfall was marked busy whatever
// caused it, but running runs' tables and loaded project tables are not freed
// within the preparation window: the run waited the window and was held
// instead of failing at once. Busy now means the run fits once the other
// preparations' recovery reservations end. A project table being released
// (evicting) is transient too: it leaves the map once its checkpoint is
// written (review round 16, B1).
func TestLiveTableRestoreBudgetShortfallIsBusyOnlyForOtherReservations(t *testing.T) {
	for _, tc := range []struct {
		name string
		// installed, reserved and evicting are the project budget other runs'
		// tables, other preparations and a project table being released take,
		// given this run's budget.
		installed, reserved, evicting func(own int64) int64
		busy                          bool
	}{
		{name: "running runs' tables", installed: func(own int64) int64 { return liveTableProjectBudget - own + 1 }, busy: false},
		{name: "other preparations' reservations", reserved: func(own int64) int64 { return liveTableProjectBudget - own + 1 }, busy: true},
		{name: "both, fitting once the preparations end", installed: func(own int64) int64 { return liveTableProjectBudget - 2*own }, reserved: func(own int64) int64 { return own + 1 }, busy: true},
		{name: "both, not fitting even then", installed: func(own int64) int64 { return liveTableProjectBudget - own + 1 }, reserved: func(own int64) int64 { return own }, busy: false},
		{name: "a project table being released", evicting: func(own int64) int64 { return liveTableProjectBudget - own + 1 }, busy: true},
		{name: "a released table beside running runs' tables, fitting once it is gone", installed: func(own int64) int64 { return liveTableProjectBudget - 2*own }, evicting: func(own int64) int64 { return own + 1 }, busy: true},
		{name: "a released table beside running runs' tables, not fitting even then", installed: func(own int64) int64 { return liveTableProjectBudget - own + 1 }, evicting: func(own int64) int64 { return own }, busy: false},
	} {
		for _, stage := range []string{"reservation", "registration"} {
			t.Run(tc.name+" at the "+stage, func(t *testing.T) {
				runner, _, test := newLiveRuntimeFixture(t, "durable", "discard")
				term, err := runner.captureExecutionLeaseTerm()
				if err != nil {
					t.Fatal(err)
				}
				own := runner.liveRun(test.ID).budget
				pressure := func() {
					if tc.installed != nil {
						addInstalledLiveTables(t, runner, "neighbour", test.ProjectID, tc.installed(own))
					}
					if tc.reserved != nil {
						addLiveTableRecoveryReservation(t, runner, test.ProjectID, tc.reserved(own))
					}
					if tc.evicting != nil {
						addEvictingProjectTable(t, runner, "idle-instance", test.ProjectID, tc.evicting(own))
					}
				}
				if stage == "reservation" {
					pressure()
				} else {
					var once atomic.Bool
					runner.beforeLiveTableRestoreRegistration = func() {
						if once.CompareAndSwap(false, true) {
							pressure()
						}
					}
				}
				err = runner.restoreLiveTables(context.Background(), test, term)
				if err == nil || !strings.Contains(err.Error(), "budget is exhausted") || errors.Is(err, errRunAdoptionLiveTableBusy) != tc.busy {
					t.Fatalf("restore = %v (busy %v); want a budget shortfall, busy %v", err, errors.Is(err, errRunAdoptionLiveTableBusy), tc.busy)
				}
				runner.liveTablesMu.Lock()
				reserved := runner.liveTablesRecoveryReserved
				runner.liveTablesMu.Unlock()
				want := int64(0)
				if tc.reserved != nil {
					want = tc.reserved(own)
				}
				if reserved != want {
					t.Fatalf("%d bytes reserved after the failed restore; want the other preparations' %d", reserved, want)
				}
			})
		}
	}
}

// Adoption Low 3: a project table load during a run's restore counted the
// restore's own reservation among those that end on their own. A project
// table being released (evicting) is transient (review round 16, B1).
func TestProjectLiveTableLoadBudgetShortfallIsBusyOnlyForOtherReservations(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		installed, reserve, evicting bool
		own                          bool
		busy                         bool
	}{
		{name: "running runs' tables", installed: true},
		{name: "other preparations' reservations", reserve: true, busy: true},
		{name: "the restore's own reservation", reserve: true, own: true},
		{name: "a project table being released", evicting: true, busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, _, d := newProjectTableFixture(t)
			budget := liveTableReservation(projectTableOptions(d.Config))
			pressure := int64(liveTableProjectBudget) - budget + 1
			ctx := context.Background()
			if tc.installed {
				addInstalledLiveTables(t, runner, "neighbour", d.ProjectID, pressure)
			}
			if tc.reserve {
				addLiveTableRecoveryReservation(t, runner, d.ProjectID, pressure)
			}
			if tc.evicting {
				addEvictingProjectTable(t, runner, "idle-instance", d.ProjectID, pressure)
			}
			if tc.own {
				ctx = withLiveTableOwnRecovery(ctx, d.ProjectID, pressure)
			}
			rt, err := runner.projectLiveTableService().acquire(ctx, d.ProjectID, d.ID, "")
			if err == nil {
				runner.projectLiveTableService().release(rt)
			}
			if err == nil || !strings.Contains(err.Error(), "budget is exhausted") || errors.Is(err, errRunAdoptionLiveTableBusy) != tc.busy {
				t.Fatalf("acquire = %v (busy %v); want a budget shortfall, busy %v", err, errors.Is(err, errRunAdoptionLiveTableBusy), tc.busy)
			}
		})
	}
	if got := liveTableOwnRecoveryBudget(withLiveTableOwnRecovery(context.Background(), "project-a", 7), "project-b"); got != 0 {
		t.Fatalf("another project's own reservation = %d", got)
	}
}

// Adoption Low 3: a check whose answer reaches API clients shows only its
// public message, so the warning of a run held for it named no store
// failure. The failure is logged beside it (scrubbed); the hold reason keeps
// only the public message.
func TestHeldRunAdoptionLogsTheStoreCause(t *testing.T) {
	logs := captureLogs(t)
	f := newEvacuationRollForwardFixture(t, rollForwardOptions{})
	cause := errors.New("pq: the database system is in recovery mode (authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJvcHNAZXhhbXBsZS50ZXN0In0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U)")
	unavailable := markedError{err: liveTableCheckReadError("live table project is unavailable", cause), mark: errRunAdoptionLiveTableBusy}
	if err := f.tr.holdDeferredRunAdoption(runAdoptionPrep{test: f.test, unavailable: unavailable}, f.term()); err != nil {
		t.Fatal(err)
	}
	f.awaitHoldRetry(t)
	output := logs.String()
	if !strings.Contains(output, "store_cause") || !strings.Contains(output, "the database system is in recovery mode") || strings.Contains(output, "dozjgNryP4J3jVmNHl0w5N") {
		t.Fatalf("hold warning = %s; want the store's failure, scrubbed", output)
	}
	record, err := f.store.GetTest(f.test.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(record.Error, "live table project is unavailable") || strings.Contains(record.Error, "pq:") {
		t.Fatalf("hold reason = %q; want only the public message", record.Error)
	}
	if attrs := storeCauseLogAttrs(errors.New("plain")); attrs != nil {
		t.Fatalf("attributes for a plain error = %v", attrs)
	}
	var many []error
	for range maxLoggedStoreCauses + 3 {
		many = append(many, liveTableCheckReadError("denied", cause))
	}
	if attrs := storeCauseLogAttrs(errors.Join(many...)); len(attrs) != 2 || strings.Count(attrs[1].(string), "recovery mode") != maxLoggedStoreCauses {
		t.Fatalf("attributes for many causes = %v", attrs)
	}
}
