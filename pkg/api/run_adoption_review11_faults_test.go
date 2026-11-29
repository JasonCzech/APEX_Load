package api

// Review round 11 regressions for HA-03 and HA-05: store errors that end in a
// context deadline while the window is open, deterministic store answers, the
// outcome a stop of a run with a pending hold records, a stop answered from
// memory, a refusal seen while leading after the lease is lost, and the CI
// abort reason of a held run.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// recordFailingHoldStore is failingHoldStore that also fails full record
// writes of the run as STOPPING (the stop path's write) while fail is set.
type recordFailingHoldStore struct {
	*failingHoldStore
}

func (s *recordFailingHoldStore) SaveTestWithRunMonitors(test *storage.TestRecord, leaseName, leaseOwner string, terminal bool) (bool, error) {
	if test.ID == s.runID && test.Status == "STOPPING" && s.fail.Load() {
		return false, errors.New("database is restarting")
	}
	return s.SQLiteStore.SaveTestWithRunMonitors(test, leaseName, leaseOwner, terminal)
}

func (s *recordFailingHoldStore) SaveTestIfLeaseHeld(test *storage.TestRecord, leaseName, leaseOwnerID string) (bool, error) {
	if test.ID == s.runID && test.Status == "STOPPING" && s.fail.Load() {
		return false, errors.New("database is restarting")
	}
	return s.SQLiteStore.SaveTestIfLeaseHeld(test, leaseName, leaseOwnerID)
}

// M1: a store error that ends in a context deadline while the preparation
// window is still open (a statement's own timeout, a connect timeout) was not
// retried and failed the run as an unusable checkpoint. It is a store outage
// the window retries. Deterministic answers (L2) are not.
func TestStoreDeadlineWithTheWindowOpenIsAnOutage(t *testing.T) {
	timeout := fmt.Errorf("failed to connect to `user=u database=db`: timeout: %w", context.DeadlineExceeded)
	if !errors.Is(runAdoptionStoreError(timeout), errRunAdoptionStoreUnavailable) {
		t.Fatalf("a connect timeout is not a store outage: %v", runAdoptionStoreError(timeout))
	}
	calls := 0
	window, cancel := context.WithTimeout(context.Background(), runAdoptionPrepBudget)
	defer cancel()
	err := retryRunAdoptionKeyAccess(window, func() error {
		calls++
		if calls < 3 {
			// The statement's own timeout, as the rendezvous claim's 5 s.
			return runAdoptionStoreError(context.DeadlineExceeded)
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("retried = %v after %d calls; want success on the third", err, calls)
	}
	for _, answer := range []error{storage.ErrLiveTableLimit, storage.ErrLiveTableConflict, storage.ErrOwnedProjectNotFound,
		storage.ErrLiveTableFenced, storage.ErrLiveTableClosed, storage.ErrLiveTableCorrupt} {
		if errors.Is(runAdoptionStoreError(answer), errRunAdoptionStoreUnavailable) {
			t.Errorf("%v reads as a store outage", answer)
		}
	}
}

// M2: a stop on a run whose hold is pending replaced the run's own reason: a
// stopping run whose outcome was decided FAILED ended ABORTED, and a CI abort
// dropped its reason. The stop is decided as the ordinary path decides it.
func TestStopOnAPendingHoldKeepsTheDecidedOutcome(t *testing.T) {
	cause := errors.New("sealed by another key")
	for _, tc := range []struct {
		name               string
		stopping           bool
		reason, abort      string
		want, wantAbortTag string
	}{
		{name: "operator stop of a running run", want: "ABORTED"},
		{name: "operator stop of a fail-closed stopping run", stopping: true, reason: "remote VUser state is uncertain: gen-1 did not answer", want: "FAILED"},
		{name: "operator stop of a run with a pending FAILED proof", stopping: true, reason: adoptedRunPendingFailedProofPrefix + "generator lost", want: "FAILED"},
		{name: "operator stop of an operator-stopping run", stopping: true, want: "ABORTED"},
		{name: "CI abort of a running run", abort: "timed_out", want: "ABORTED", wantAbortTag: "timed_out"},
		{name: "CI abort of a fail-closed stopping run", stopping: true, reason: "remote VUser state is uncertain", abort: "cancelled", want: "ABORTED", wantAbortTag: "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := &runAdoptionHoldRetry{stopping: tc.stopping, reason: tc.reason, cause: cause, stopRequested: true, stopReason: tc.abort}
			detail := entry.detailLocked()
			outcome, prior := interruptedRunOutcome(detail)
			if outcome != tc.want {
				t.Fatalf("outcome = %s for %q; want %s", outcome, detail, tc.want)
			}
			if tc.wantAbortTag != "" {
				// As the finalized run records it: the decided reason, then
				// the resolution's own message.
				finalized := prior + "; " + interruptedDistributedStopReason
				if got := ciAbortReasonFromError(finalized); got != tc.wantAbortTag {
					t.Fatalf("CI abort reason = %q from %q; want %q", got, finalized, tc.wantAbortTag)
				}
			}
		})
	}
}

// Lease review M and L1: a stop of a run whose hold is pending was answered
// from memory and lost when the term changed, the retry was replaced or the
// controller shut down. The stop writes the stopping hold synchronously under
// the hold's term, with the stopped-by actor; a failed write is a retryable
// error, and a stop the retry can no longer apply takes the ordinary path.
func TestStopOfARunWithAPendingHoldIsDurableOrRetryable(t *testing.T) {
	t.Run("written at once, with the actor", func(t *testing.T) {
		runner, tests, _, _ := holdRetryFixture(t)
		if err := runner.StopTestAsActor("kms-run-00", testCreationActor{Type: "user", Subject: "ops@example.test", DisplayName: "Ops"}); err != nil {
			t.Fatalf("stop: %v", err)
		}
		record, err := runner.testStore.GetTest("kms-run-00")
		if err != nil {
			t.Fatal(err)
		}
		if record.Status != "STOPPING" || !strings.Contains(record.Error, "pending ABORTED cleanup proof") || record.StoppedBySubject != "ops@example.test" {
			t.Fatalf("stored = %s %q by %q; want the stopping hold with its actor", record.Status, record.Error, record.StoppedBySubject)
		}
		if held, _ := heldInterrupted(runner, tests["kms-run-00"]); !held {
			t.Fatal("not held in memory")
		}
		// It survives a term change: the next term does not adopt it.
		runner.leadership.relinquish()
		reacquireLeadership(t, runner.leadership)
		runner.mu.Lock()
		tests["kms-run-00"].executionFence = ""
		runner.mu.Unlock()
		if err := runner.adoptOrphanedRuns(); err != nil {
			t.Fatal(err)
		}
		if _, adopted := adoptionPending(runner, tests["kms-run-00"]); adopted {
			t.Fatal("a later term adopted a run an operator stopped")
		}
	})
	t.Run("a failed write is retryable", func(t *testing.T) {
		runner, _, failing, _ := holdRetryFixture(t)
		runner.testStore = &recordFailingHoldStore{failingHoldStore: failing}
		err := runner.StopTest("kms-run-00")
		if !errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("stop with the store failing = %v; want a retryable error", err)
		}
		record, _ := failing.GetTest("kms-run-00")
		if record.Status != "RUNNING" {
			t.Fatalf("stored = %s", record.Status)
		}
		// The stop is left on the retry, which writes it once the store
		// answers (a retried stop would find the run held by then).
		failing.fail.Store(false)
		waitFor(t, "the retry to write the stopping hold", func() bool {
			record, _ := failing.GetTest("kms-run-00")
			return record.Status == "STOPPING" && strings.Contains(record.Error, "pending ABORTED")
		})
	})
	t.Run("a retry that can no longer apply it takes the ordinary path", func(t *testing.T) {
		runner, _, _, _ := holdRetryFixture(t)
		runner.beginShutdown()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := runner.waitRunAdoptionHoldRetries(ctx); err != nil {
			t.Fatal(err)
		}
		if err := runner.StopTest("kms-run-00"); err == nil || errors.Is(err, errRunAdoptionHoldStopRetry) {
			t.Fatalf("stop after shutdown = %v; want the ordinary path's answer, not an accepted stop", err)
		}
	})
}

// reacquireLeadership makes a leadership that lost its lease lead again under
// a new term (the release lands on the callback worker).
func reacquireLeadership(t *testing.T, leadership *executionLeadership) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !leadership.IsLeader() {
		if time.Now().After(deadline) {
			t.Fatal("no new term")
		}
		leadership.mu.Lock()
		leadership.acquireNotBefore = time.Time{}
		leadership.mu.Unlock()
		leadership.tick()
		if !leadership.IsLeader() {
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// Lease review L: a leader whose background recheck saw its active key
// refused contended again as soon as it lost the lease. The refusal becomes
// the contention block once leadership is lost to another controller (since
// review round 16: once the lease row's last owner is another controller's;
// an own release alone is no such loss), and clears when a recheck accepts
// the key.
func TestRefusalSeenWhileLeadingBlocksContentionOnceTheLeaseIsLost(t *testing.T) {
	ctx := context.Background()
	store := testCanaryStore(t)
	installed, previous := testWrappingKey(t, 1, "installed"), testWrappingKey(t, 2, "previous")
	if err := verifyInstallationWrappingKey(ctx, store, installed, false); err != nil {
		t.Fatal(err)
	}
	var refuse, down atomic.Bool
	down.Store(true)
	ring, err := keywrap.NewKeyRingWrapper(toggledRefusalKey{KeyWrapper: installed, refuse: &refuse}, toggledRefusalKey{KeyWrapper: previous, down: &down})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(ring))
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "recheck-leader")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.recheck, server.wrappingKey.health = 400*time.Millisecond, time.Hour
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(func() {
		cancel()
		_ = server.waitForBackground(context.Background())
	})
	if !server.awaitInstallationWrappingKey(runCtx) {
		t.Fatal("did not contend")
	}
	leadership.tick()
	if !leadership.IsLeader() {
		t.Fatal("did not lead")
	}
	t.Cleanup(leadership.relinquish)
	refuse.Store(true)
	waitFor(t, "the leading refusal", func() bool { return server.wrappingKey.leadingRefusal() != nil })
	leadership.relinquish()
	const peer = "recheck-peer-controller/peer/1"
	if acquired, _, err := store.TryAcquireSchedulerLeaseTerm(executionLeaseName, peer, time.Now(), time.Minute); err != nil || !acquired {
		t.Fatalf("peer acquisition: %v %v", acquired, err)
	}
	if err := store.ReleaseSchedulerLease(executionLeaseName, peer); err != nil {
		t.Fatal(err)
	}
	leadership.mu.Lock()
	leadership.acquireNotBefore = time.Time{}
	leadership.mu.Unlock()
	leadership.tick()
	if leadership.IsLeader() {
		t.Fatal("a controller whose active key is refused, not leading, acquired the lease after another controller held it")
	}
	if check := server.metadataStoreReadiness(ctx); check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_refused" {
		t.Fatalf("readiness = %+v; want not ready once the leadership is lost", check)
	}
	refuse.Store(false)
	waitFor(t, "a recheck to accept the key", func() bool { return server.wrappingKey.mismatchError() == nil })
	reacquireLeadership(t, leadership)
}

// Pre-existing: a held CI abort's error is "ci abort reason: <reason>; ..."
// once finalized, and the whole tail was normalized, so a timeout read as
// "cancelled".
func TestCIAbortReasonIsReadUpToTheFirstSeparator(t *testing.T) {
	for in, want := range map[string]string{
		"ci abort reason: timed_out": "timed_out",
		"ci abort reason: timed_out; controller execution ownership was interrupted": "timed_out",
		"ci abort reason: cancelled; " + interruptedDistributedStopReason:            "cancelled",
		"ci abort reason: deadline_exceeded, more":                                   "timed_out",
		"something else": "",
	} {
		if got := ciAbortReasonFromError(in); got != want {
			t.Errorf("ciAbortReasonFromError(%q) = %q, want %q", in, got, want)
		}
	}
}

// hangingRendezvousStore hangs ClaimRendezvous until the call's context ends
// while hang is set (a store failing over: the statement never answers).
type hangingRendezvousStore struct {
	SQLiteStore *storage.SQLiteStore
	hang        atomic.Bool
	claims      atomic.Int32
}

func (s *hangingRendezvousStore) InitializeRendezvous(ctx context.Context, record storage.RendezvousRecord, term storage.LiveTableExecutionTerm) error {
	return s.SQLiteStore.InitializeRendezvous(ctx, record, term)
}

func (s *hangingRendezvousStore) ClaimRendezvous(ctx context.Context, run, group, project string, term storage.LiveTableExecutionTerm) (*storage.RendezvousRecord, error) {
	s.claims.Add(1)
	if s.hang.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.SQLiteStore.ClaimRendezvous(ctx, run, group, project, term)
}

func (s *hangingRendezvousStore) SaveRendezvous(ctx context.Context, record storage.RendezvousRecord, previous uint64, term storage.LiveTableExecutionTerm) error {
	return s.SQLiteStore.SaveRendezvous(ctx, record, previous, term)
}

// M1: a rendezvous claim that hangs ends at its own 5 s timeout while the
// window is still open: it is retried as a store outage until the window
// ends, not taken for an unusable checkpoint.
func TestHungRendezvousClaimIsRetriedUntilTheWindowEnds(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	ctx := context.Background()
	group := rendezvousTestGroup()
	test := &ManagedTest{ID: "hung-rendezvous", ProjectID: storage.DefaultProjectID, Name: "Rendezvous", Status: "RUNNING", Groups: []TestGroup{group}}
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, ProjectID: test.ProjectID, Name: test.Name, Status: test.Status, StartTime: time.Now(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	observed := &hangingRendezvousStore{SQLiteStore: store}
	runner.testStore = sqliteOverlay(observed)
	shards := []GeneratorShardSummary{{Group: group.Name, VUsers: group.VUsers}}
	if err := runner.prepareGroupRendezvous(ctx, test, group, shards, false, term); err != nil {
		t.Fatal(err)
	}
	runner.dropRunRendezvous(test.ID, term)
	observed.hang.Store(true)
	window, cancel := context.WithTimeout(ctx, runAdoptionPrepBudget)
	defer cancel()
	err = retryRunAdoptionKeyAccess(window, func() error {
		return runner.restoreRendezvous(window, test, map[string][]GeneratorShardSummary{group.Name: shards}, term)
	})
	if !errors.Is(err, errRunAdoptionStoreUnavailable) || observed.claims.Load() < 2 || window.Err() == nil {
		t.Fatalf("hung claim = %v after %d claims (window ended %v); want a store outage retried until the window ended", err, observed.claims.Load(), window.Err() != nil)
	}
}
