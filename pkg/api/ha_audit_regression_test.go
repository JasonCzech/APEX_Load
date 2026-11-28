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
// file (haAuditMarshalJSON); HA-14's to execution_lease_acquire_panic_test.go.

package api

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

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
