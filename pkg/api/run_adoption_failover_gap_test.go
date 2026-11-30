package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"github.com/jasonczech/apexload/pkg/storage"
)

// HA-02: the Controller-failover record took the start of its unobserved gap
// from test.LiveMetrics, the copy the successor holds in memory. A replica
// that followed the run holds the copy from its first hydration: while the
// row's identity is unchanged every later refresh, including the reload on
// taking leadership, reuses its history and live metrics, and the leader's
// per-tick samples go to the test history only, never to the row. So the gap
// was overstated by the run's age, and omitted when that copy had no sample.
// failoverGapStart now reads the durable data the lost term wrote.

const failoverGapTarget = "gen-a:9091"

// failoverGapController is one controller of a shared store: its lease and
// runner. Its generator answers every adoption claim with outcome.
type failoverGapController struct {
	lease  *executionLeadership
	runner *TestRunner
}

func newFailoverGapController(t *testing.T, store *storage.SQLiteStore, wrapper keywrap.KeyWrapper, owner string, outcome pb.RunAdoptionOutcome) *failoverGapController {
	t.Helper()
	lease := newExecutionLeadership(store, owner)
	lease.tick()
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(wrapper))
	runner.leadership = lease
	runner.durableExecutionFence = true
	t.Cleanup(runner.beginShutdown)
	runner.execution = newDistributedExecutionBackend([]string{failoverGapTarget}, time.Second, func(context.Context, string) (generatorClient, error) {
		return &adoptionFakeClient{outcome: outcome, cause: pb.RunTerminalCause_RUN_TERMINAL_CAUSE_DURATION_ELAPSED}, nil
	})
	return &failoverGapController{lease: lease, runner: runner}
}

// follow is the body of refreshTestsForHARead without its request coalescer.
func (c *failoverGapController) follow(t *testing.T) {
	t.Helper()
	c.runner.testReloadMu.Lock()
	defer c.runner.testReloadMu.Unlock()
	if err := c.runner.refreshStoredTestsForFollowerLocked(); err != nil {
		t.Fatalf("follower refresh: %v", err)
	}
}

// sample is the write the leader makes on every metrics tick.
func (c *failoverGapController) sample(t *testing.T, runID string, at time.Time, totalTx int64) {
	t.Helper()
	if err := c.runner.saveLiveMetricsHistory(runID, at, &LiveMetrics{Timestamp: at, TotalTx: totalTx}); err != nil {
		t.Fatalf("persist live metrics: %v", err)
	}
}

// takeOver loses from's lease (a crash, or the release of a graceful
// hand-over), lets c take the lease, and runs acquisition recovery up to
// Phase A. It returns the run's failover history on c.
func (c *failoverGapController) takeOver(t *testing.T, store *storage.SQLiteStore, from *failoverGapController, runID string) []RunFailover {
	t.Helper()
	fromOwner, fromGeneration := from.lease.executionLeaseTerm()
	if err := store.ReleaseSchedulerLease(executionLeaseName, fromOwner); err != nil {
		t.Fatalf("release lost lease: %v", err)
	}
	c.lease.tick()
	if _, generation := c.lease.executionLeaseTerm(); !c.lease.IsLeader() || generation <= fromGeneration {
		t.Fatalf("the successor did not take over (generation %d after %d)", generation, fromGeneration)
	}
	if listed, err := c.runner.reloadActiveStoredTests(); err != nil || !listed {
		t.Fatalf("reload active tests: listed=%v err=%v", listed, err)
	}
	if err := c.runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("adoptOrphanedRuns: %v", err)
	}
	c.runner.mu.RLock()
	defer c.runner.mu.RUnlock()
	adopted := c.runner.tests[runID]
	if adopted == nil || adopted.adoptedResume == nil {
		t.Fatalf("the run was not adopted: %+v", adopted)
	}
	return append([]RunFailover(nil), adopted.continuityFailovers...)
}

// failoverGapRun stores a continue-policy RUNNING run started at start and
// arms its checkpoint under leader's term.
func failoverGapRun(t *testing.T, store *storage.SQLiteStore, wrapper keywrap.KeyWrapper, leader *failoverGapController, runID string, start time.Time) {
	t.Helper()
	owner, generation := leader.lease.executionLeaseTerm()
	if owner == "" || generation == 0 || !leader.lease.IsLeader() {
		t.Fatal("the first controller did not acquire the execution lease")
	}
	if err := store.SaveTest(&storage.TestRecord{
		ID: runID, Name: runID, Status: "RUNNING", StartTime: start, StartedAt: &start, Groups: []any{},
		Assignment: &GeneratorAssignmentSettings{FailoverPolicy: "continue"},
	}); err != nil {
		t.Fatalf("save run: %v", err)
	}
	sealed, err := sealRunSupervisionToken(context.Background(), wrapper, runID, generation, bytes.Repeat([]byte{7}, generatorrpc.RunSupervisionTokenSize))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	checkpoint := haAuditMarshalJSON(t, runContinuityCheckpoint{
		Version: runContinuityCheckpointVersion, ExecutionGeneration: generation, ExecutionLeaseOwnerID: owner,
		RunSupervisionToken: sealed, ArmedAt: start,
		Shards: map[string][]GeneratorShardSummary{"ga": {{Group: "ga", Target: failoverGapTarget, VUsers: 5}}},
	})
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(runID, checkpoint, executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("arm checkpoint: %s %v", result, err)
	}
}

// backdateAdoption moves the run's recorded failovers back by d in the
// stored checkpoint, as if the term that holds it had adopted the run d ago:
// every adoption in a test happens now, so the samples that term writes
// afterwards would otherwise be in the future.
func backdateAdoption(t *testing.T, store *storage.SQLiteStore, holder *failoverGapController, runID string, d time.Duration) []RunFailover {
	t.Helper()
	record, err := store.GetTest(runID)
	if err != nil || record == nil {
		t.Fatalf("read run: %v", err)
	}
	checkpoint, present, err := decodeRunContinuityCheckpoint(record.ContinuityCheckpoint)
	if err != nil || !present || len(checkpoint.Failovers) == 0 {
		t.Fatalf("stored checkpoint has no failover: present=%v err=%v %+v", present, err, checkpoint)
	}
	for i := range checkpoint.Failovers {
		checkpoint.Failovers[i].AdoptedAt = checkpoint.Failovers[i].AdoptedAt.Add(-d)
		if observed := checkpoint.Failovers[i].LastObservedAt; observed != nil {
			moved := observed.Add(-d)
			checkpoint.Failovers[i].LastObservedAt = &moved
		}
	}
	owner, _ := holder.lease.executionLeaseTerm()
	if result, err := store.UpdateTestContinuityCheckpointIfLeaseHeld(runID, haAuditMarshalJSON(t, checkpoint), executionLeaseName, owner); err != nil || result != storage.TestStatusTransitionUpdated {
		t.Fatalf("backdate checkpoint: %s %v", result, err)
	}
	return checkpoint.Failovers
}

func newFailoverGapStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// assertFailoverGap checks a failover record's gap starts at want (within a
// second) and equals AdoptedAt minus it.
func assertFailoverGap(t *testing.T, failover RunFailover, want time.Time, what string) {
	t.Helper()
	if failover.LastObservedAt == nil {
		t.Fatalf("the failover record has no last_observed_at; want %s (%s)", want.Format(time.RFC3339Nano), what)
	}
	if drift := failover.LastObservedAt.Sub(want); drift < -time.Second || drift > time.Second {
		t.Errorf("last_observed_at = %s, want %s (%s); it is %.1f s off",
			failover.LastObservedAt.Format(time.RFC3339Nano), want.Format(time.RFC3339Nano), what, drift.Seconds())
	}
	if got, wantGap := failover.GapSeconds, failover.AdoptedAt.Sub(*failover.LastObservedAt).Seconds(); got != wantGap || got < 0 {
		t.Errorf("gap_seconds = %.3f, want adopted_at minus last_observed_at = %.3f", got, wantGap)
	}
}

// The leader is killed 30 s into a run that a standby has followed from its
// first sample.
func TestFailoverGapStartsAtTheLastRecordedSample(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-run"
	leader := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	successor := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	if successor.lease.IsLeader() {
		t.Fatal("controller B acquired the lease while controller A held it")
	}
	runStart := time.Now().UTC().Add(-60 * time.Second).Truncate(time.Millisecond)
	failoverGapRun(t, store, wrapper, leader, runID, runStart)
	leader.sample(t, runID, runStart, 10)
	successor.follow(t)
	successor.runner.mu.RLock()
	followed := successor.runner.tests[runID]
	hydrated := followed != nil && followed.LiveMetrics != nil && followed.LiveMetrics.Timestamp.Equal(runStart)
	successor.runner.mu.RUnlock()
	if !hydrated {
		t.Fatal("fixture: the follower did not hydrate the run with its first sample")
	}
	lastSample := runStart
	for elapsed := 5 * time.Second; elapsed <= 30*time.Second; elapsed += 5 * time.Second {
		lastSample = runStart.Add(elapsed)
		leader.sample(t, runID, lastSample, int64(10+elapsed/time.Second))
		successor.follow(t)
	}

	failovers := successor.takeOver(t, store, leader, runID)
	if len(failovers) != 1 || failovers[0].AdoptedGenerators != 1 {
		t.Fatalf("failovers = %+v, want one that adopted the generator", failovers)
	}
	assertFailoverGap(t, failovers[0], lastSample, "the previous leader's last persisted sample, not the follower's first hydration")
	if gap := failovers[0].GapSeconds; gap < 29 || gap > 32 {
		t.Errorf("gap_seconds = %.1f, want about 30 s", gap)
	}
}

// A SIGTERM hand-over: the leader writes its last sample and releases the
// lease at once; the successor adopts seconds later. The record must say
// seconds, not the run's age (the lab's C1 said 37 s for an 8 s hand-over).
func TestFailoverGapOfASigtermHandoverIsTheHandoverTime(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-sigterm"
	leader := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	successor := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	now := time.Now().UTC().Truncate(time.Millisecond)
	runStart := now.Add(-45 * time.Second)
	failoverGapRun(t, store, wrapper, leader, runID, runStart)
	leader.sample(t, runID, runStart, 1)
	successor.follow(t)
	lastSample := now.Add(-8 * time.Second)
	for at := runStart.Add(5 * time.Second); !at.After(lastSample); at = at.Add(5 * time.Second) {
		leader.sample(t, runID, at, 2)
	}
	leader.sample(t, runID, lastSample, 3)

	failovers := successor.takeOver(t, store, leader, runID)
	if len(failovers) != 1 {
		t.Fatalf("failovers = %+v", failovers)
	}
	assertFailoverGap(t, failovers[0], lastSample, "the last sample written before the hand-over")
	if gap := failovers[0].GapSeconds; gap < 7 || gap > 10 {
		t.Errorf("gap_seconds = %.1f, want about 8 s (the hand-over), not the run's 45 s age", gap)
	}
}

// A leader killed after the load finished, while it collected archives: its
// last sample is the end of the load, and the generators report the run
// complete. The lab's B9 reported 146 s unobserved for a 120 s run.
func TestFailoverGapOfALeaderLostCollectingArchivesStartsAtTheEndOfLoad(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-archive-phase"
	leader := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	successor := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ALREADY_COMPLETED)
	now := time.Now().UTC().Truncate(time.Millisecond)
	runStart := now.Add(-90 * time.Second)
	failoverGapRun(t, store, wrapper, leader, runID, runStart)
	leader.sample(t, runID, runStart, 1)
	successor.follow(t)
	loadEnd := runStart.Add(60 * time.Second)
	for at := runStart.Add(5 * time.Second); !at.After(loadEnd); at = at.Add(5 * time.Second) {
		leader.sample(t, runID, at, 2)
	}
	// The leader then collects archives for 20 s, writing no sample, and is lost.

	failovers := successor.takeOver(t, store, leader, runID)
	if len(failovers) != 1 || failovers[0].CompletedGenerators != 1 || failovers[0].AdoptedGenerators != 0 {
		t.Fatalf("failovers = %+v, want one whose generator finished during the gap", failovers)
	}
	assertFailoverGap(t, failovers[0], loadEnd, "the end of the load")
	if gap := time.Duration(failovers[0].GapSeconds * float64(time.Second)); gap >= now.Sub(runStart) {
		t.Errorf("gap_seconds = %.1f, as long as the whole run", failovers[0].GapSeconds)
	}
}

// A second failover takes its start from the samples of the term that
// adopted the run first, and keeps the first record.
func TestFailoverGapOfASecondFailoverStartsAtTheIntermediateTermsSample(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-second"
	first := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	second := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	third := newFailoverGapController(t, store, wrapper, "controller-c", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	now := time.Now().UTC().Truncate(time.Millisecond)
	runStart := now.Add(-120 * time.Second)
	failoverGapRun(t, store, wrapper, first, runID, runStart)
	first.sample(t, runID, runStart, 1)
	second.follow(t)
	third.follow(t)
	firstLast := runStart.Add(20 * time.Second)
	first.sample(t, runID, firstLast, 2)

	firstFailovers := second.takeOver(t, store, first, runID)
	if len(firstFailovers) != 1 {
		t.Fatalf("first failover = %+v", firstFailovers)
	}
	assertFailoverGap(t, firstFailovers[0], firstLast, "controller A's last sample")
	// B adopted 60 s ago and writes samples under its own term until it is
	// lost, 15 s ago.
	firstFailovers = backdateAdoption(t, store, second, runID, 60*time.Second)
	secondLast := now.Add(-15 * time.Second)
	second.sample(t, runID, secondLast.Add(-5*time.Second), 3)
	second.sample(t, runID, secondLast, 4)
	third.follow(t)

	failovers := third.takeOver(t, store, second, runID)
	if len(failovers) != 2 {
		t.Fatalf("failovers = %+v, want the first record kept and a second one", failovers)
	}
	if !failovers[0].AdoptedAt.Equal(firstFailovers[0].AdoptedAt) || failovers[0].LastObservedAt == nil || !failovers[0].LastObservedAt.Equal(*firstFailovers[0].LastObservedAt) {
		t.Errorf("the first record changed: %+v, was %+v", failovers[0], firstFailovers[0])
	}
	assertFailoverGap(t, failovers[1], secondLast, "controller B's last sample")
}

// The term that adopted the run is lost before it persisted a sample: the
// second gap starts at that term's adoption, its last known observation.
func TestFailoverGapAfterATermLostBeforeItsFirstSampleStartsAtItsAdoption(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-second-no-sample"
	first := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	second := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	third := newFailoverGapController(t, store, wrapper, "controller-c", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	runStart := time.Now().UTC().Add(-120 * time.Second).Truncate(time.Millisecond)
	failoverGapRun(t, store, wrapper, first, runID, runStart)
	first.sample(t, runID, runStart, 1)
	third.follow(t)

	firstFailovers := second.takeOver(t, store, first, runID)
	if len(firstFailovers) != 1 {
		t.Fatalf("first failover = %+v", firstFailovers)
	}
	// B adopted 30 s ago and was lost before its first metrics tick.
	firstFailovers = backdateAdoption(t, store, second, runID, 30*time.Second)
	failovers := third.takeOver(t, store, second, runID)
	if len(failovers) != 2 {
		t.Fatalf("failovers = %+v", failovers)
	}
	assertFailoverGap(t, failovers[1], firstFailovers[0].AdoptedAt, "controller B's adoption")
	if gap := failovers[1].GapSeconds; gap < 29 || gap > 32 {
		t.Errorf("gap_seconds = %.1f, want about 30 s (since B's adoption), not the run's age", gap)
	}
}

// A run lost before its first sample was persisted, followed by a standby
// that never saw a sample: the record still has a gap, from the run's start.
func TestFailoverGapWithoutAnyHistorySampleStartsAtTheRunStart(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-no-sample"
	leader := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	successor := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	runStart := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Millisecond)
	failoverGapRun(t, store, wrapper, leader, runID, runStart)
	successor.follow(t)

	failovers := successor.takeOver(t, store, leader, runID)
	if len(failovers) != 1 {
		t.Fatalf("failovers = %+v", failovers)
	}
	assertFailoverGap(t, failovers[0], runStart, "the run's start")
}

// The lost leader's clock ran ahead of the successor's: its last sample is
// after the adoption. The gap is zero, and its start is still recorded.
func TestFailoverGapIsZeroNotOmittedWhenTheLastSampleIsAfterTheAdoption(t *testing.T) {
	store := newFailoverGapStore(t)
	wrapper := testContinuityWrapper(t)
	const runID = "ha02-skew"
	leader := newFailoverGapController(t, store, wrapper, "controller-a", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	successor := newFailoverGapController(t, store, wrapper, "controller-b", pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED)
	now := time.Now().UTC().Truncate(time.Millisecond)
	failoverGapRun(t, store, wrapper, leader, runID, now.Add(-30*time.Second))
	successor.follow(t)
	leader.sample(t, runID, now.Add(10*time.Second), 1)

	failovers := successor.takeOver(t, store, leader, runID)
	if len(failovers) != 1 {
		t.Fatalf("failovers = %+v", failovers)
	}
	failover := failovers[0]
	if failover.LastObservedAt == nil || !failover.LastObservedAt.Equal(failover.AdoptedAt) || failover.GapSeconds != 0 {
		t.Fatalf("failover = %+v, want last_observed_at at the adoption and a zero gap", failover)
	}
}

// failoverGapHistoryFake is a history store whose newest-sample read fails,
// blocks until its context ends, or answers.
type failoverGapHistoryFake struct {
	newest      time.Time
	err         error
	block       bool
	sawDeadline time.Duration
}

func (f *failoverGapHistoryFake) SaveHistory(string, time.Time, any) error { return nil }
func (f *failoverGapHistoryFake) GetHistory(string) ([]any, error)         { return nil, f.err }
func (f *failoverGapHistoryFake) NewestTestHistoryTimestamp(ctx context.Context, _ string) (time.Time, bool, error) {
	if deadline, ok := ctx.Deadline(); ok {
		f.sawDeadline = time.Until(deadline)
	}
	if f.block {
		<-ctx.Done()
		return time.Time{}, false, ctx.Err()
	}
	if f.err != nil {
		return time.Time{}, false, f.err
	}
	return f.newest, !f.newest.IsZero(), nil
}

// HA-02 (review): the gap's history read ran with context.Background()
// inside the 15 s adoption pass, and a failed read fell back to the run's
// start, the HA-02 overstatement. It now runs under the pass's context with
// a bounded slice of its budget, and a failed read falls back to the latest
// durable observation the checkpoint holds.
func TestFailoverGapHistoryReadFailureFallsBackToTheCheckpointNotTheRunStart(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	runStart := now.Add(-10 * time.Minute)
	armedAt := now.Add(-20 * time.Second)
	for _, tc := range []struct {
		name       string
		history    *failoverGapHistoryFake
		checkpoint runContinuityCheckpoint
		want       time.Time
	}{
		{"read error: armed_at", &failoverGapHistoryFake{err: errors.New("connection reset")}, runContinuityCheckpoint{ArmedAt: armedAt}, armedAt},
		{"read error: a later previous adoption", &failoverGapHistoryFake{err: errors.New("connection reset")},
			runContinuityCheckpoint{ArmedAt: armedAt, Failovers: []RunFailover{{AdoptedAt: now.Add(-5 * time.Second)}}}, now.Add(-5 * time.Second)},
		{"read timeout: armed_at", &failoverGapHistoryFake{block: true}, runContinuityCheckpoint{ArmedAt: armedAt}, armedAt},
		// A readable history wins over a later armed_at, as before.
		{"read ok: the newest sample", &failoverGapHistoryFake{newest: now.Add(-30 * time.Second)}, runContinuityCheckpoint{ArmedAt: now.Add(-time.Second)}, now.Add(-30 * time.Second)},
		// With nothing durable the run's start is still the last resort.
		{"read error, no checkpoint time: the run start", &failoverGapHistoryFake{err: errors.New("connection reset")}, runContinuityCheckpoint{}, runStart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := NewTestRunner(1, NewHub(), nil)
			runner.historyStore = tc.history
			test := &ManagedTest{ID: "gap-fallback", StartedAt: &runStart}
			ctx, cancel := context.WithTimeout(context.Background(), runAdoptionClaimBudget)
			defer cancel()
			began := time.Now()
			got := runner.failoverGapStart(ctx, test, tc.checkpoint, now)
			if !got.Equal(tc.want) {
				t.Fatalf("gap start = %v, want %v", got, tc.want)
			}
			if elapsed := time.Since(began); elapsed > failoverGapHistoryReadBudget+time.Second {
				t.Fatalf("the history read took %v, beyond its %v budget", elapsed, failoverGapHistoryReadBudget)
			}
			if tc.history.sawDeadline <= 0 || tc.history.sawDeadline > failoverGapHistoryReadBudget {
				t.Fatalf("the history read's deadline was %v away, want within %v", tc.history.sawDeadline, failoverGapHistoryReadBudget)
			}
		})
	}
}

// The read gets at most a quarter of what is left of the adoption pass, and
// none once the pass is out of time.
func TestFailoverGapHistoryReadIsBoundedByTheAdoptionPass(t *testing.T) {
	now := time.Now().UTC()
	runStart := now.Add(-time.Hour)
	armedAt := now.Add(-time.Minute)
	history := &failoverGapHistoryFake{block: true}
	runner := NewTestRunner(1, NewHub(), nil)
	runner.historyStore = history
	test := &ManagedTest{ID: "gap-bounded", StartedAt: &runStart}

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	began := time.Now()
	if got := runner.failoverGapStart(ctx, test, runContinuityCheckpoint{ArmedAt: armedAt}, now); !got.Equal(armedAt) {
		t.Fatalf("gap start = %v, want armed_at %v", got, armedAt)
	}
	if elapsed := time.Since(began); elapsed > 500*time.Millisecond {
		t.Fatalf("the read took %v of an 800 ms pass, want at most about a quarter", elapsed)
	}
	if history.sawDeadline > 250*time.Millisecond {
		t.Fatalf("the read's deadline was %v away, want at most a quarter of the pass", history.sawDeadline)
	}

	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	history.sawDeadline = 0
	if got := runner.failoverGapStart(expired, test, runContinuityCheckpoint{ArmedAt: armedAt}, now); !got.Equal(armedAt) {
		t.Fatalf("an expired pass's gap start = %v, want armed_at %v", got, armedAt)
	}
	if history.sawDeadline != 0 {
		t.Fatal("an expired pass still read the history")
	}
}

// HA-02 (review): with the history unreadable, the gap of a run adopted from
// an evacuation journal took the armed_at of the checkpoint this pass built
// (time.Now) or of a successor's planned roll-forward or restart, seconds
// before the adoption, and recorded a near-zero gap. It now takes only the
// lost term's own arm, the journal's prior checkpoint's, or the previous
// failover when that is later.
func TestFailoverGapOfAnEvacuationJournalNeverStartsAtASuccessorsArm(t *testing.T) {
	adoptedAt := time.Now().UTC().Truncate(time.Millisecond)
	runStart := adoptedAt.Add(-time.Hour)
	priorArm := adoptedAt.Add(-3 * time.Minute)
	successorPlan := adoptedAt.Add(-2 * time.Second)
	shards := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-a", VUsers: 1}}}
	next := map[string][]GeneratorShardSummary{"g": {{Group: "g", Target: "gen-b", VUsers: 1}}}
	prior := func(failovers ...RunFailover) runContinuityCheckpoint {
		return runContinuityCheckpoint{Version: runContinuityCheckpointVersion, ExecutionGeneration: 7, ExecutionLeaseOwnerID: "lost", Shards: shards, ArmedAt: priorArm, Failovers: failovers}
	}
	planned := func(p runContinuityCheckpoint) *runContinuityCheckpoint {
		// A successor's plan as an older release stamped it.
		plan := p
		plan.Shards = next
		plan.ArmedAt = successorPlan
		plan.PendingAdoptions = []runAdoptionIntent{{Generation: 8, OwnerID: "earlier-successor", PreparedAt: successorPlan}}
		return &plan
	}
	journal := func(p runContinuityCheckpoint) runEvacuationCheckpoint {
		return runEvacuationCheckpoint{
			Version: runEvacuationRollForwardCheckpointVersion, TestID: "gap-journal", Source: "gen-a", Generation: 7, OwnerID: "lost",
			PreparedAt: priorArm, Phase: runEvacuationPhaseReplacementCommitting, SourceFencedAt: priorArm, CommittingAt: priorArm,
			BeforeShards: shards, Prior: p, NextShards: next,
		}
	}
	previousFailover := adoptedAt.Add(-time.Minute)
	for _, tc := range []struct {
		name  string
		guard func() runEvacuationCheckpoint
		// adopted is the checkpoint the candidate adopts.
		adopted func(runEvacuationCheckpoint) runContinuityCheckpoint
		want    time.Time
	}{
		{"roll-forward built in this pass", func() runEvacuationCheckpoint { return journal(prior()) },
			func(g runEvacuationCheckpoint) runContinuityCheckpoint {
				c := runEvacuationRollForwardCheckpoint(g)
				c.ArmedAt = adoptedAt.Add(-time.Second) // as this pass stamped it before the fix
				return c
			}, priorArm},
		{"an earlier successor's persisted roll-forward", func() runEvacuationCheckpoint {
			g := journal(prior())
			g.Phase, g.RollForwardCheckpoint, g.RollForwardGeneration, g.RollForwardOwnerID = runEvacuationPhaseRollingForward, planned(g.Prior), 8, "earlier-successor"
			return g
		}, runEvacuationRollForwardCheckpoint, priorArm},
		{"restart built in this pass", func() runEvacuationCheckpoint {
			g := journal(prior())
			g.Version, g.SourceAbsentAt = runEvacuationRestartCheckpointVersion, priorArm
			return g
		}, func(g runEvacuationCheckpoint) runContinuityCheckpoint {
			return runEvacuationRestartCheckpoint(g, "gen-b")
		}, priorArm},
		{"an earlier successor's persisted restart", func() runEvacuationCheckpoint {
			g := journal(prior())
			g.Version, g.Phase, g.RestartCheckpoint, g.RestartGeneration, g.RestartOwnerID = runEvacuationRestartCheckpointVersion, runEvacuationPhaseReplacementRestarting, planned(g.Prior), 8, "earlier-successor"
			return g
		}, func(g runEvacuationCheckpoint) runContinuityCheckpoint {
			return runEvacuationRestartCheckpoint(g, "gen-b")
		}, priorArm},
		{"a later previous failover", func() runEvacuationCheckpoint {
			g := journal(prior(RunFailover{PriorGeneration: 6, Generation: 7, AdoptedAt: previousFailover}))
			g.Phase, g.RollForwardCheckpoint, g.RollForwardGeneration, g.RollForwardOwnerID = runEvacuationPhaseRollingForward, planned(g.Prior), 8, "earlier-successor"
			return g
		}, runEvacuationRollForwardCheckpoint, previousFailover},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guard := tc.guard()
			raw, err := json.Marshal(guard)
			if err != nil {
				t.Fatal(err)
			}
			adopted := tc.adopted(guard)
			runner := NewTestRunner(1, NewHub(), nil)
			runner.historyStore = &failoverGapHistoryFake{err: errors.New("connection reset")}
			test := &ManagedTest{ID: "gap-journal", StartedAt: &runStart}
			candidate := &runAdoptionCandidate{test: test, checkpoint: adopted, continuityRecord: string(raw)}
			ctx, cancel := context.WithTimeout(context.Background(), runAdoptionClaimBudget)
			defer cancel()
			if got := runner.adoptedRunFailoverGapStart(ctx, candidate, adoptedAt); !got.Equal(tc.want) {
				t.Fatalf("gap start = %v (gap %v), want %v (gap %v)", got, adoptedAt.Sub(got), tc.want, adoptedAt.Sub(tc.want))
			}
		})
	}

	// The checkpoints built from a journal keep the lost term's arm.
	g := journal(prior())
	if got := runEvacuationRollForwardCheckpoint(g).ArmedAt; !got.Equal(priorArm) {
		t.Errorf("roll-forward checkpoint armed_at = %v, want the prior arm %v", got, priorArm)
	}
	if got := runEvacuationRestartCheckpoint(g, "gen-b").ArmedAt; !got.Equal(priorArm) {
		t.Errorf("restart checkpoint armed_at = %v, want the prior arm %v", got, priorArm)
	}
	// An ordinary checkpoint is the lost term's own arm; an unreadable record
	// gives none.
	plain, _ := json.Marshal(prior())
	if got := lostTermArmedAt(string(plain)); !got.Equal(priorArm) {
		t.Errorf("plain checkpoint's lost-term arm = %v, want %v", got, priorArm)
	}
	for _, record := range []string{"", "not json", `{"version":9}`} {
		if got := lostTermArmedAt(record); !got.IsZero() {
			t.Errorf("lostTermArmedAt(%q) = %v, want zero", record, got)
		}
	}
}
