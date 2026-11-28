package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 1, H1 (HA-19 x HA-20): inside the last ttl/10 before its local
// deadline the store refuses this replica's fenced writes. While the replica
// still leads under the same token (a renewal in flight can continue the
// term), that refusal must be retryable, not "lease lost": callers drop a
// lost-lease transition for good, and here no successor exists to redo it.

func TestHeadroomRefusalIsRetryableWhileTheSameTermGoesOn(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveTest(&storage.TestRecord{ID: "run", Name: "run", Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	localNow := start
	var clockMu sync.Mutex
	leadership := newExecutionLeadership(store, "controller-a")
	leadership.ttl = 30 * time.Second
	leadership.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return localNow
	}
	leadership.tick()
	defer leadership.relinquish()
	owner, generation := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("leadership was not acquired")
	}
	// Two renewals failed; 28 s after the last good one the replica is inside
	// the 3 s headroom but before its 30 s local deadline.
	clockMu.Lock()
	localNow = start.Add(28 * time.Second)
	clockMu.Unlock()
	if !leadership.IsLeader() {
		t.Fatal("precondition: still the leader before the local deadline")
	}
	now := time.Now().UTC()
	result, err := store.UpdateTestStatusIfActiveAndLeaseHeld("run", "COMPLETE", &now, "", executionLeaseName, owner)
	if result == storage.TestStatusTransitionFenced || !errors.Is(err, storage.ErrSchedulerLeaseLocalDeadline) {
		t.Fatalf("terminal write inside the headroom = (%q, %v), want the retryable local-deadline error", result, err)
	}
	if isStoredTestTransitionCancelled(err) {
		t.Fatal("the headroom refusal is treated as lease loss")
	}
	// The renewal lands before the local deadline: the same term goes on and
	// the retried write commits.
	leadership.tick()
	after, afterGeneration := leadership.executionLeaseTerm()
	if after != owner || afterGeneration != generation {
		t.Fatalf("term after renewal = %q/%d, want the same %q/%d", after, afterGeneration, owner, generation)
	}
	result, err = store.UpdateTestStatusIfActiveAndLeaseHeld("run", "COMPLETE", &now, "", executionLeaseName, owner)
	if err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("retried terminal write = (%q, %v), want updated", result, err)
	}
	// Once the term has ended for the token (here: relinquished), the same
	// refusal is a lease loss again.
	if err := store.SaveTest(&storage.TestRecord{ID: "after", Name: "after", Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	leadership.relinquish()
	result, err = store.UpdateTestStatusIfActiveAndLeaseHeld("after", "COMPLETE", &now, "", executionLeaseName, owner)
	if err != nil || result != storage.TestStatusTransitionFenced {
		t.Fatalf("write after the term ended = (%q, %v), want fenced", result, err)
	}
}

// F1T shape at runner level: the fail-policy run's FAILED transition lands
// ~28 s after the last good renewal, inside the headroom. It must be retried,
// so that once the third renewal keeps the term the run is durably FAILED and
// no longer blocks the term rotation that rebinds the lapsed generators.
func TestHeadroomRefusedTerminalTransitionIsRetriedUnderTheSameTerm(t *testing.T) {
	runner, store, leadership := newAdoptionTestRunner(t)
	owner, generation := leadership.executionLeaseTerm()
	if owner == "" {
		t.Fatal("no term")
	}
	if err := store.SaveTest(&storage.TestRecord{ID: "fail-run", Name: "fail-run", Status: "RUNNING", ProjectID: storage.DefaultProjectID, StartTime: time.Now().UTC(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	test := &ManagedTest{ID: "fail-run", Name: "fail-run", Status: "RUNNING", executionFence: owner, executionGeneration: generation}
	test.remoteFinalizing = true
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()

	var clockMu sync.Mutex
	shift := 28 * time.Second
	leadership.mu.Lock()
	leadership.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return time.Now().Add(shift)
	}
	leadership.mu.Unlock()
	if !leadership.IsAdmitted() {
		t.Fatal("precondition: admitted inside the headroom")
	}
	err := runner.completeTestRunUnderArchiveFence(test, "FAILED", time.Now(), metricsStreamExecutionGenerationFencedMessage, nil)
	if err == nil || isStoredTestTransitionCancelled(err) {
		t.Fatalf("completion inside the headroom = %v, want a retryable error", err)
	}
	// The third renewal succeeds (database back): same term continues, and the
	// queued completion retry makes the run durably FAILED.
	leadership.tick()
	if after, afterGeneration := leadership.executionLeaseTerm(); after != owner || afterGeneration != generation {
		t.Fatalf("term after renewal = %q/%d", after, afterGeneration)
	}
	waitForCondition(t, 10*time.Second, func() bool {
		stored, err := store.GetTest("fail-run")
		return err == nil && stored.Status == "FAILED"
	}, "the completion retry to commit FAILED")
	runner.mu.RLock()
	_, _, _, rotatable := runner.termRotationRunsLocked(generation, map[string]struct{}{"gen-a:9091": {}})
	memStatus := test.Status
	runner.mu.RUnlock()
	if memStatus != "FAILED" || !rotatable {
		t.Fatalf("after the retry: in-memory %s, rotation possible=%v; want FAILED and rotatable", memStatus, rotatable)
	}
}

// A fenced transaction's QueryRow statements are not wrapped with
// ErrSchedulerLeaseLocalDeadline (database/sql gives no way to build a
// *sql.Row carrying another error). Their errors at the deadline (the
// statement context ended, or the deadline rollback already ended the
// transaction) classify exactly as the wrapped error does: retryable, never
// "transition cancelled".
func TestFencedQueryRowErrorsAtTheLocalDeadlineAreRetryable(t *testing.T) {
	for _, err := range []error{
		storage.ErrSchedulerLeaseLocalDeadline,
		fmt.Errorf("%w: %w", storage.ErrSchedulerLeaseLocalDeadline, context.DeadlineExceeded),
		context.DeadlineExceeded,
		context.Canceled,
		sql.ErrTxDone,
		fmt.Errorf("update test status: %w", context.Canceled),
	} {
		if isStoredTestTransitionCancelled(err) {
			t.Errorf("%v classified as a cancelled transition", err)
		}
		if !durableBackgroundRetryable(err) {
			t.Errorf("%v classified as not retryable", err)
		}
	}
}
