//go:build ha_audit_regression

// HA/failover audit regression tests (2026-11-27).
//
// Each test in this file documents an OPEN defect from
// docs/qa/ha-audit/STATIC_FINDINGS.md and is EXPECTED TO FAIL until that defect
// is fixed. The build constraint keeps the file out of the default
// `go test ./...`; run it with
//
//	go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/api/
//
// When a defect is fixed, move its test into the ordinary suite (drop the build
// constraint) so it guards the fix from then on. HA-03's test moved to
// run_adoption_failover_faults_test.go, with the helpers it shares with this
// file (haAuditMarshalJSON).

package api

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

// haAuditEventLog records events from several goroutines in the order they
// happened.
type haAuditEventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *haAuditEventLog) add(event string) {
	l.mu.Lock()
	l.events = append(l.events, event)
	l.mu.Unlock()
}

func (l *haAuditEventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// haAuditOrderedLeaseStore always grants the lease and records each release in
// the shared event log.
type haAuditOrderedLeaseStore struct {
	log      *haAuditEventLog
	released chan string
}

func (s *haAuditOrderedLeaseStore) TryAcquireSchedulerLease(string, string, time.Time, time.Duration) (bool, error) {
	return true, nil
}

func (s *haAuditOrderedLeaseStore) ReleaseSchedulerLease(_ string, ownerID string) error {
	s.log.add("durable lease released")
	select {
	case s.released <- ownerID:
	default:
	}
	return nil
}

// HA-14: a recovery-callback panic releases the durable lease before this
// replica's loss cleanup has run.
//
// failAcquireCallback (execution_leadership.go:687-706) steps down, which only
// queues the loss callback behind the worker iteration that is still running,
// and then releases the durable lease on that same iteration. Another replica
// can therefore acquire and start recovery while this replica's onLoss teardown
// (the only code that can stop work it still holds live clients for) has not
// begun. The neighbouring paths state and keep the opposite order: relinquish()
// waits for pendingLoss == 0 before releasing (:427-446) and
// relinquishAfterRecoveryFailure queues the release behind the loss callback
// (:708-738, "Loss cleanup runs first ... then the exact durable token is
// released").
func TestHAAuditRecoveryPanicReleasesLeaseOnlyAfterLossCleanup(t *testing.T) {
	log := &haAuditEventLog{}
	store := &haAuditOrderedLeaseStore{log: log, released: make(chan string, 8)}
	l := newExecutionLeadership(store, "ha-audit-recovery-panic")

	lossStarted := make(chan struct{})
	allowLoss := make(chan struct{})
	lossReturned := make(chan struct{})
	var releaseLoss, lossOnce sync.Once
	finishLoss := func() { releaseLoss.Do(func() { close(allowLoss) }) }
	t.Cleanup(finishLoss)

	l.setOnAcquire(func() {
		log.add("recovery callback panicked")
		panic("ha-audit: recovery callback panic")
	})
	l.setOnLoss(func() {
		lossOnce.Do(func() {
			log.add("loss cleanup started")
			close(lossStarted)
			select {
			case <-allowLoss:
			case <-time.After(10 * time.Second):
			}
			log.add("loss cleanup returned")
			close(lossReturned)
		})
	})

	l.tick()
	select {
	case <-lossStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup never started after the recovery callback panicked; events: %v", log.snapshot())
	}

	// Loss cleanup is running and has not returned. The durable lease must still
	// be held, or a successor can lead while this replica has torn nothing down.
	releasedDuringCleanup := false
	select {
	case <-store.released:
		releasedDuringCleanup = true
	case <-time.After(150 * time.Millisecond):
	}

	finishLoss()
	select {
	case <-lossReturned:
	case <-time.After(5 * time.Second):
		t.Fatalf("loss cleanup did not return; events: %v", log.snapshot())
	}
	if releasedDuringCleanup {
		t.Fatalf("HA-14: the durable execution lease was released before loss cleanup had returned, so another replica could lead while this one still held its runs; events in order: %v", log.snapshot())
	}
	select {
	case <-store.released:
	case <-time.After(5 * time.Second):
		t.Fatalf("the durable lease was never released after loss cleanup returned; a failed recovery must still relinquish it; events: %v", log.snapshot())
	}
}

// HA-02: the Controller-failover record overstates the unobserved gap.
//
// installAdoptedRun (run_adoption.go:1002-1012) takes the start of the gap from
// test.LiveMetrics, the copy this replica holds in memory. A replica that
// followed the run holds the copy from its first hydration: while the row's
// identity is unchanged every later refresh, including the reload on taking
// leadership, reuses the replica's history and live metrics
// (persistence.go:1111-1122, 1285, 1386-1391). The leader's per-tick samples
// go to test history only (metrics.go:776), never to the row, so nothing
// refreshes that copy. RunFailover.LastObservedAt is documented as "the newest
// live-metrics sample persisted before the failover" (run_continuity.go:69-71).
//
// Two controllers share one store. A leads and persists a sample every 5 s for
// 30 s; B follows from the first sample on. A is lost and B adopts.
func TestHAAuditFailoverGapStartsAtTheLastRecordedSample(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	wrapper := testContinuityWrapper(t)
	ctx := context.Background()
	const runID = "ha02-run"
	const target = "gen-a:9091"

	// Controller A leads.
	leaderLease := newExecutionLeadership(store, "controller-a")
	leaderLease.tick()
	leaderOwner, leaderGeneration := leaderLease.executionLeaseTerm()
	if leaderOwner == "" || leaderGeneration == 0 {
		t.Fatal("controller A did not acquire the execution lease")
	}
	leader := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
	leader.leadership = leaderLease
	leader.durableExecutionFence = true
	t.Cleanup(leader.beginShutdown)

	// Controller B follows.
	successorLease := newExecutionLeadership(store, "controller-b")
	successorLease.tick()
	if successorLease.IsLeader() {
		t.Fatal("controller B acquired the lease while controller A held it")
	}
	successor := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
	successor.leadership = successorLease
	successor.durableExecutionFence = true
	t.Cleanup(successor.beginShutdown)
	successor.execution = newDistributedExecutionBackend([]string{target}, time.Second, func(context.Context, string) (generatorClient, error) {
		return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
	})
	followerRefresh := func() {
		t.Helper()
		// The body of refreshTestsForHARead without its request coalescer.
		successor.testReloadMu.Lock()
		defer successor.testReloadMu.Unlock()
		if err := successor.refreshStoredTestsForFollowerLocked(); err != nil {
			t.Fatalf("follower refresh: %v", err)
		}
	}

	// A starts a continue-policy run a minute ago, arms its checkpoint and
	// records the first sample.
	runStart := time.Now().UTC().Add(-60 * time.Second).Truncate(time.Millisecond)
	if err := store.SaveTest(&storage.TestRecord{
		ID: runID, Name: runID, Status: "RUNNING", StartTime: runStart, StartedAt: &runStart, Groups: []any{},
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: "continue"},
	}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	token := bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize)
	sealed, err := sealRunSupervisionToken(ctx, wrapper, runID, leaderGeneration, token)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	checkpoint := haAuditMarshalJSON(t, runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: leaderGeneration, ExecutionLeaseOwnerID: leaderOwner,
		RunSupervisionToken: sealed,
		Shards:              map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: target, VUsers: 5}}},
	})
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(runID, checkpoint, executionLeaseName, leaderOwner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("arm checkpoint: %s %v", result, err)
	}
	tick := func(at time.Time, totalTx int64) {
		t.Helper()
		// The write the leader makes on every metrics tick (metrics.go:776).
		if err := leader.saveLiveMetricsHistory(runID, at, &LiveMetrics{Timestamp: at, TotalTx: totalTx}); err != nil {
			t.Fatalf("persist live metrics: %v", err)
		}
	}
	tick(runStart, 10)

	// B sees the run for the first time.
	followerRefresh()
	successor.mu.RLock()
	followed := successor.tests[runID]
	var followedAt time.Time
	if followed != nil && followed.LiveMetrics != nil {
		followedAt = followed.LiveMetrics.Timestamp
	}
	successor.mu.RUnlock()
	if followed == nil || !followedAt.Equal(runStart) {
		t.Fatalf("fixture: the follower did not hydrate the run with its first sample (run %v, live metrics at %v, want %v)", followed != nil, followedAt, runStart)
	}

	// A keeps running for 30 s, recording a sample every 5 s; B keeps polling.
	lastSample := runStart
	for elapsed := 5 * time.Second; elapsed <= 30*time.Second; elapsed += 5 * time.Second {
		lastSample = runStart.Add(elapsed)
		tick(lastSample, int64(10+elapsed/time.Second))
		followerRefresh()
	}
	stored := &ManagedTest{ID: runID}
	if err := successor.loadStoredTestHistoryLimit(stored, maxManagedTestHistory); err != nil || stored.LiveMetrics == nil || !stored.LiveMetrics.Timestamp.Equal(lastSample) {
		t.Fatalf("fixture: the store does not hold the leader's last sample at %v: %+v %v", lastSample, stored.LiveMetrics, err)
	}

	// A is lost; B takes the lease and runs acquisition recovery up to Phase A.
	if err := store.ReleaseSchedulerLease(executionLeaseName, leaderOwner); err != nil {
		t.Fatalf("release lost lease: %v", err)
	}
	successorLease.tick()
	_, successorGeneration := successorLease.executionLeaseTerm()
	if !successorLease.IsLeader() || successorGeneration <= leaderGeneration {
		t.Fatalf("controller B did not take over (generation %d after %d)", successorGeneration, leaderGeneration)
	}
	if listed, err := successor.reloadActiveStoredTests(); err != nil || !listed {
		t.Fatalf("reload active tests: listed=%v err=%v", listed, err)
	}
	if err := successor.adoptOrphanedRuns(); err != nil {
		t.Fatalf("adoptOrphanedRuns: %v", err)
	}
	successor.mu.RLock()
	adopted := successor.tests[runID]
	var failovers []RunFailover
	var resume *adoptedRunResume
	if adopted != nil {
		failovers = append(failovers, adopted.continuityFailovers...)
		resume = adopted.adoptedResume
	}
	successor.mu.RUnlock()
	if len(failovers) != 1 || resume == nil || resume.finishStatus != "" || failovers[0].AdoptedGenerators != 1 {
		t.Fatalf("fixture: the run was not adopted: failovers=%+v resume=%+v", failovers, resume)
	}
	failover := failovers[0]

	wantGap := failover.AdoptedAt.Sub(lastSample).Seconds()
	if failover.LastObservedAt == nil {
		t.Fatalf("HA-02: the failover record has no last_observed_at; the previous leader's last persisted sample is at %s (gap %.1f s)",
			lastSample.Format(time.RFC3339Nano), wantGap)
	}
	if drift := failover.LastObservedAt.Sub(lastSample); drift < -time.Second || drift > time.Second {
		t.Errorf("HA-02: last_observed_at = %s, want the previous leader's last persisted sample %s (it is %.1f s earlier; run start was %s)",
			failover.LastObservedAt.Format(time.RFC3339Nano), lastSample.Format(time.RFC3339Nano), lastSample.Sub(*failover.LastObservedAt).Seconds(), runStart.Format(time.RFC3339Nano))
	}
	if failover.GapSeconds < wantGap-1 || failover.GapSeconds > wantGap+1 {
		t.Errorf("HA-02: gap_seconds = %.1f, want %.1f (adoption at %s minus the last persisted sample); the record overstates the unobserved window by %.1f s",
			failover.GapSeconds, wantGap, failover.AdoptedAt.Format(time.RFC3339Nano), failover.GapSeconds-wantGap)
	}
}
