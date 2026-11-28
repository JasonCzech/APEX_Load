package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
	"google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

func expiredTargetEpochError(generation uint64, targets ...string) error {
	errs := make([]error, 0, len(targets))
	for _, target := range targets {
		errs = append(errs, &generatorEpochTargetError{target: target, err: &generatorExecutionEpochRejection{generation: generation, currentGeneration: generation, message: generatorrpc.ExecutionGenerationExpiredMessage}})
	}
	return errors.Join(errs...)
}

func TestExpiredGeneratorEpochTargetsNamesOnlyLapsedTargets(t *testing.T) {
	const generation = 9
	renewalErr := errors.Join(
		fmt.Errorf("pass: %w", expiredTargetEpochError(generation, "gen-a")),
		&generatorEpochTargetError{target: "gen-b", err: errors.New("unreachable")},
		&generatorEpochTargetError{target: "gen-c", err: &generatorExecutionEpochRejection{generation: generation, currentGeneration: generation + 1, message: generatorrpc.ExecutionGenerationExpiredMessage}},
		&generatorEpochTargetError{target: "gen-d", err: &generatorExecutionEpochRejection{generation: generation, currentGeneration: generation, message: "execution generation belongs to a different controller lease owner"}},
		expiredTargetEpochError(generation-1, "gen-e"),
	)
	got := expiredGeneratorEpochTargets(renewalErr, generation)
	if _, ok := got["gen-a"]; !ok || len(got) != 1 {
		t.Fatalf("expired targets = %v, want only gen-a", got)
	}
	// The logged text is unchanged.
	if text := (&generatorEpochTargetError{target: "gen-b", err: errors.New("unreachable")}).Error(); text != "renew generator gen-b execution generation: unreachable" {
		t.Fatalf("target error text = %q", text)
	}
}

// Runs the rotation cannot hand over keep the current term while any of their
// load may still be live on a generator that did not lapse.
func TestLapsedEpochRotationSparesRunsLiveOnHealthyGenerators(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*ManagedTest)
		expired []string
		want    bool
	}{
		{name: "fail policy on a healthy generator", mutate: func(test *ManagedTest) { test.Assignment = &GeneratorAssignmentSettings{} }, expired: []string{"gen-b:9091"}, want: false},
		{name: "fail policy, no lapse evidence", mutate: func(test *ManagedTest) { test.Assignment = &GeneratorAssignmentSettings{} }, want: false},
		{name: "fail policy, every participant lapsed", mutate: func(test *ManagedTest) { test.Assignment = &GeneratorAssignmentSettings{} }, expired: []string{"gen-a:9091"}, want: true},
		{name: "fail policy, finished participant ignored", mutate: func(test *ManagedTest) {
			test.Assignment = &GeneratorAssignmentSettings{}
			test.remoteClientsByTarget["gen-b:9091"] = &startupLifecycleFakeClient{accept: true}
			test.remoteTargetStates = map[string]string{"gen-b:9091": "COMPLETE"}
		}, expired: []string{"gen-a:9091"}, want: true},
		{name: "continue policy armed for an older term", mutate: func(test *ManagedTest) { test.continuityArmedGeneration-- }, expired: []string{"gen-b:9091"}, want: false},
		{name: "finalizing", mutate: func(test *ManagedTest) { test.remoteFinalizing = true }, expired: []string{"gen-a:9091"}, want: false},
		{name: "single-client run", mutate: func(test *ManagedTest) {
			test.Assignment = &GeneratorAssignmentSettings{}
			test.remoteClientsByTarget = nil
		}, expired: []string{"gen-a:9091"}, want: false},
		{name: "initializing", mutate: func(test *ManagedTest) { test.Status = "INITIALIZING" }, expired: []string{"gen-a:9091"}, want: false},
		{name: "finished run still collecting", mutate: func(test *ManagedTest) { test.Status = "FAILED" }, expired: []string{"gen-a:9091"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			client := &startupLifecycleFakeClient{accept: true}
			test, _ := armedContinueRun("run", generation, client)
			tc.mutate(test)
			if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, Status: test.Status, StartTime: time.Now(), Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			runner.mu.Lock()
			runner.tests[test.ID] = test
			runner.mu.Unlock()
			renewalErr := expiredTargetEpochError(generation, tc.expired...)
			if len(tc.expired) == 0 {
				renewalErr = expiredEpochError(generation)
			}
			if got := runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr); got != tc.want {
				t.Fatalf("recovery = %v, want %v", got, tc.want)
			}
			if !tc.want {
				lease, err := store.GetSchedulerLease(executionLeaseName)
				if err != nil || lease.Generation != generation || lease.OwnerID != owner || !leadership.IsAdmitted() {
					t.Fatalf("refused rotation changed the term: %#v %v admitted=%v", lease, err, leadership.IsAdmitted())
				}
				runner.mu.RLock()
				marked := test.continuityHandoff
				runner.mu.RUnlock()
				if marked {
					t.Fatal("a refused rotation left a handoff mark behind")
				}
				return
			}
			next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
			assertLeaseNeverFree(t, store, next, nextOwner)
			client.mu.Lock()
			stops := client.stopped
			client.mu.Unlock()
			if stops != 1 {
				t.Fatalf("old-term stops on the lapsed generator = %d, want the ordinary loss-path stop", stops)
			}
		})
	}
}

// A durable error may hide a committed rotation: the old term must stop being
// used (step down), never be kept.
type failingRotationStore struct {
	SQLiteStore *storage.SQLiteStore
	commit      bool
}

func (s *failingRotationStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permitted []string) (bool, *storage.SchedulerLease, error) {
	if s.commit {
		if _, _, err := s.SQLiteStore.RotateSchedulerLeaseTerm(ctx, name, owner, generation, newOwner, ttl, permitted); err != nil {
			return false, nil, err
		}
	}
	return false, nil, errors.New("rotation outcome unavailable")
}

func TestLapsedEpochRotationStepsDownOnAmbiguousCommit(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			leadership.store = sqliteOverlay(&failingRotationStore{SQLiteStore: store, commit: committed})
			client := &startupLifecycleFakeClient{accept: true}
			armedLiveContinueRun(t, runner, store, "run", generation, client)
			if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
				t.Fatal("an ambiguous rotation kept the old term")
			}
			if next, nextOwner, _, ok := leadership.executionGeneratorClaim(); ok && next == generation && nextOwner == owner {
				t.Fatal("the old term is still usable after an ambiguous rotation")
			}
			// The continue-policy run was handed off, not stopped, so whoever
			// acquires next can adopt it within the grace.
			waitForCondition(t, 5*time.Second, func() bool {
				client.mu.Lock()
				defer client.mu.Unlock()
				return client.closed == 1
			}, "old-term teardown")
			client.mu.Lock()
			stops := client.stopped
			client.mu.Unlock()
			if stops != 0 {
				t.Fatalf("handed-off run was stopped %d times", stops)
			}
			lease, err := store.GetSchedulerLease(executionLeaseName)
			if err != nil {
				t.Fatal(err)
			}
			wantGeneration := generation
			if committed {
				wantGeneration = generation + 1
			}
			if lease.Generation != wantGeneration {
				t.Fatalf("lease after the ambiguous rotation = %#v, want generation %d", lease, wantGeneration)
			}
			// Whichever token holds the row (the old one when nothing
			// committed, the rotated one when the answer was lost) is released
			// after the old term's teardown, so no unused term holds the lease
			// for a TTL past the handed-over runs' grace.
			waitForCondition(t, 5*time.Second, func() bool {
				current, err := store.GetSchedulerLease(executionLeaseName)
				return err == nil && current.Generation == wantGeneration && !current.ExpiresAt.After(current.UpdatedAt)
			}, "the unused token to be released")
			// The rotated token is never reused by this replica.
			leadership.store = store
			leadership.tick()
			waitForCondition(t, 5*time.Second, leadership.IsAdmitted, "reacquisition")
			if next, nextOwner, _, ok := leadership.executionGeneratorClaim(); !ok || next != wantGeneration+1 || nextOwner == lease.OwnerID || nextOwner == owner {
				t.Fatalf("reacquired term %d/%q ok=%v; released tokens %q/%q must not be reused", next, nextOwner, ok, lease.OwnerID, owner)
			}
		})
	}
}

// One lapsed generator in an otherwise healthy fleet must not re-adopt every
// healthy run (the keeper path): the lapse has to touch an active run, or no
// generator may hold the term, or nothing may be active.
func TestLapsedEpochRotationNeedsTheLapseToTouchWork(t *testing.T) {
	for _, tc := range []struct {
		name         string
		accepted     bool
		withRun      bool
		wantRotation bool
	}{
		{name: "healthy run elsewhere, fleet usable", accepted: true, withRun: true, wantRotation: false},
		{name: "healthy run elsewhere, no usable generator", accepted: false, withRun: true, wantRotation: true},
		// With archive work pending the idle release refuses; nothing is active,
		// so the rotation costs no run anything.
		{name: "nothing active", accepted: true, withRun: false, wantRotation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			backend := runner.execution.(*distributedExecutionBackend)
			if tc.withRun {
				armedLiveContinueRun(t, runner, store, "healthy-run", generation, &startupLifecycleFakeClient{accept: true})
			} else {
				now := time.Now().UTC()
				if err := store.SaveTest(&storage.TestRecord{ID: "old-run", Name: "old-run", ProjectID: storage.DefaultProjectID, Status: "FAILED", StartTime: now.Add(-time.Minute), EndTime: &now, Groups: []any{}}); err != nil {
					t.Fatal(err)
				}
				if err := store.SaveArchiveFinalizationJob(&storage.ArchiveFinalizationJob{TestID: "old-run", ProjectID: storage.DefaultProjectID, ArchiveRecord: storage.RunArchiveRecord{TestID: "old-run", CreatedAt: now.Add(-time.Minute), CompletedAt: now, ArchivePath: "/archive/old-run", ManifestPath: "/archive/old-run/manifest.json"}}); err != nil {
					t.Fatal(err)
				}
			}
			clients := map[string]generatorClient{}
			if tc.accepted {
				clients["gen-a:9091"] = &startupLifecycleFakeClient{}
			}
			renewalErr := expiredTargetEpochError(generation, "gen-d:9091")
			backend.recordGeneratorEpochPass(generation, owner, []string{"gen-a:9091", "gen-d:9091"}, clients, renewalErr)
			if got := runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr); got != tc.wantRotation {
				t.Fatalf("recovery = %v, want %v", got, tc.wantRotation)
			}
			if !tc.wantRotation {
				lease, err := store.GetSchedulerLease(executionLeaseName)
				if err != nil || lease.Generation != generation || lease.OwnerID != owner || !leadership.IsAdmitted() {
					t.Fatalf("term changed: %#v %v", lease, err)
				}
				return
			}
			next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
			assertLeaseNeverFree(t, store, next, nextOwner)
		})
	}
}

// Every generator fences its streams at the same lapse, so two handlers for
// the same run can both pass the eligibility check before either rotates. The
// one that loses the race must not fail the run the winner handed over.
func TestConcurrentFencedStreamsDoNotFailTheHandedOverRun(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	client := &startupLifecycleFakeClient{accept: true}
	live := armedLiveContinueRun(t, runner, store, "orphaned-run", generation, client)
	runner.mu.Lock()
	live.remoteClientsByTarget["gen-b:9091"] = client
	runner.mu.Unlock()

	// Hold leadership so both handlers reach generatorExecutionClaim first.
	leadership.mu.Lock()
	var wg sync.WaitGroup
	for _, target := range []string{"gen-a:9091", "gen-b:9091"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			endMetricsStream(backend, runner, live, target, generation, fencedMetricsStreamError())
		}()
	}
	time.Sleep(200 * time.Millisecond)
	leadership.mu.Unlock()
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(rebindFencedStreamWindow + 10*time.Second):
		t.Fatal("stream loss handling did not return")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	waitForAdoptionAt(t, runner, live.ID, next)
	client.mu.Lock()
	stops := client.stopped
	client.mu.Unlock()
	runner.mu.RLock()
	oldStatus, oldFinalizing := live.Status, live.remoteFinalizing
	runner.mu.RUnlock()
	if stops != 0 || oldStatus == "FAILED" || oldFinalizing {
		t.Fatalf("a losing handler ran the failure path: stops=%d status=%s finalizing=%v", stops, oldStatus, oldFinalizing)
	}
	if record, err := store.GetTest(live.ID); err != nil || record.Status != "RUNNING" {
		t.Fatalf("stored run = %#v (%v), want RUNNING", record, err)
	}
}

// A rotation refused because another run still finalizes is retried by the
// fenced stream's handler (within the orphan grace) rather than failing the
// continue-policy run at once.
func TestFencedStreamRetriesARefusedRotation(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	client := &startupLifecycleFakeClient{accept: true}
	live := armedLiveContinueRun(t, runner, store, "orphaned-run", generation, client)
	finalizing := &ManagedTest{ID: "finalizing", Name: "finalizing", Status: "FAILED", distributedTestRuntime: distributedTestRuntime{remoteArchiveClientsByTarget: map[string]generatorClient{"gen-a:9091": &startupLifecycleFakeClient{}}}}
	runner.mu.Lock()
	runner.tests[finalizing.ID] = finalizing
	runner.mu.Unlock()

	done := make(chan bool, 1)
	go func() {
		endMetricsStream(backend, runner, live, "gen-a:9091", generation, fencedMetricsStreamError())
		done <- true
	}()
	time.Sleep(4 * rebindFencedStreamRetryDelay)
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.Generation != generation {
		t.Fatalf("rotated while archive transfer was in flight: %#v %v", lease, err)
	}
	// The other run's archive transfer finishes.
	runner.mu.Lock()
	finalizing.remoteArchiveClientsByTarget = nil
	runner.mu.Unlock()
	select {
	case <-done:
	case <-time.After(rebindFencedStreamWindow + 5*time.Second):
		t.Fatal("stream loss handling did not return")
	}
	next, _ := waitForRotatedTerm(t, leadership, generation, owner)
	waitForAdoptionAt(t, runner, live.ID, next)
}

func TestNoUsableGeneratorGateJudgesKeeperTransitTimeouts(t *testing.T) {
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, nil)
	for _, renewalErr := range []error{
		&generatorEpochTargetError{target: "a", err: fmt.Errorf("execution claim exceeded its transit bound: %w", context.DeadlineExceeded)},
		&generatorEpochTargetError{target: "a", err: grpcStatus.Error(codes.DeadlineExceeded, "context deadline exceeded")},
	} {
		backend.recordGeneratorEpochPass(7, "owner", []string{"a"}, map[string]generatorClient{}, renewalErr)
		if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable {
			t.Fatalf("a keeper transit timeout refused starts: %v", renewalErr)
		}
	}
	backend.recordGeneratorEpochPass(7, "owner", []string{"a"}, map[string]generatorClient{}, &generatorEpochTargetError{target: "a", err: errors.New("connection refused")})
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); !unusable {
		t.Fatal("a definite refusal did not close starts")
	}
	// A fleet that only times out, pass after pass (a cut), is unusable too;
	// one accepting pass resets the count.
	timeout := &generatorEpochTargetError{target: "a", err: fmt.Errorf("claim: %w", context.DeadlineExceeded)}
	for pass := 1; pass <= unusableAfterInconclusivePasses; pass++ {
		backend.recordGeneratorEpochPass(7, "owner", []string{"a"}, map[string]generatorClient{}, timeout)
		if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable != (pass == unusableAfterInconclusivePasses) {
			t.Fatalf("after %d timed-out passes unusable=%v", pass, unusable)
		}
	}
	backend.recordGeneratorEpochPass(7, "owner", []string{"a"}, map[string]generatorClient{"a": &startupLifecycleFakeClient{}}, nil)
	backend.recordGeneratorEpochPass(7, "owner", []string{"a"}, map[string]generatorClient{}, timeout)
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable {
		t.Fatal("an accepting pass did not reset the timed-out pass count")
	}
}

func TestLapseEvidenceIsKeptPerTerm(t *testing.T) {
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, nil)
	backend.recordGeneratorEpochLapse(7, "owner", "a")
	backend.recordGeneratorEpochPass(7, "owner", []string{"a", "b"}, map[string]generatorClient{}, expiredTargetEpochError(7, "b"))
	if got := backend.lapsedGeneratorTargets(7, "owner"); len(got) != 2 {
		t.Fatalf("lapsed = %v, want a and b", got)
	}
	if got := backend.lapsedGeneratorTargets(8, "owner"); len(got) != 0 {
		t.Fatalf("another term saw lapse evidence: %v", got)
	}
	backend.recordGeneratorEpochLapse(8, "next", "c")
	if got := backend.lapsedGeneratorTargets(7, "owner"); len(got) != 0 {
		t.Fatalf("evidence of an older term survived a new term: %v", got)
	}
}

func TestFencedStreamRebindAppliesOnlyToHandOverableRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		mutate func(*ManagedTest)
	}{
		{name: "transport loss", err: grpcStatus.Error(codes.Unavailable, "connection reset")},
		{name: "other precondition", err: grpcStatus.Error(codes.FailedPrecondition, "metrics stream test does not match")},
		{name: "fail policy", err: fencedMetricsStreamError(), mutate: func(test *ManagedTest) { test.Assignment = &GeneratorAssignmentSettings{} }},
		{name: "not armed for this term", err: fencedMetricsStreamError(), mutate: func(test *ManagedTest) { test.continuityArmedGeneration = 0 }},
		{name: "finalizing", err: fencedMetricsStreamError(), mutate: func(test *ManagedTest) { test.remoteFinalizing = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			backend := runner.execution.(*distributedExecutionBackend)
			test, _ := armedContinueRun("run", generation, &startupLifecycleFakeClient{accept: true})
			test.executionGeneration = generation
			if tc.mutate != nil {
				tc.mutate(test)
			}
			runner.mu.Lock()
			runner.tests[test.ID] = test
			runner.mu.Unlock()
			if backend.rebindFencedContinuityStream(context.Background(), runner, test, "gen-a:9091", generation, tc.err) {
				t.Fatal("stream loss was deferred to a rebind")
			}
			lease, err := store.GetSchedulerLease(executionLeaseName)
			if err != nil || lease.Generation != generation || lease.OwnerID != owner || !leadership.IsAdmitted() {
				t.Fatalf("term changed: %#v %v", lease, err)
			}
		})
	}
	if metricsStreamExecutionGenerationFencedMessage != "metrics stream execution generation was fenced" {
		t.Fatal("the fence classifier no longer matches the generator's status message")
	}
}

func TestStartsReopenOnceAGeneratorAcceptsTheTerm(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	if err := fixture.runner.startGeneratorAvailabilityError(); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("gate = %v, want errNoUsableGenerator", err)
	}
	// Generators answer again: the very next keeper pass reopens starts.
	fixture.dialer.restored.Store(true)
	waitForCondition(t, 5*time.Second, func() bool { return fixture.runner.startGeneratorAvailabilityError() == nil }, "starts to reopen")
}

func TestNoUsableGeneratorGateJudgesOnlyTheCurrentTermsLatestPass(t *testing.T) {
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, nil)
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable {
		t.Fatal("a term with no completed pass was judged")
	}
	backend.recordGeneratorEpochPass(7, "owner", []string{"a", "b"}, map[string]generatorClient{}, nil)
	if targets, unusable := backend.noUsableGeneratorForTerm(7, "owner"); !unusable || targets != 2 {
		t.Fatalf("unusable=%v targets=%d, want true/2", unusable, targets)
	}
	for _, term := range []struct {
		generation uint64
		owner      string
	}{{8, "owner"}, {7, "other"}, {0, "owner"}, {7, ""}} {
		if _, unusable := backend.noUsableGeneratorForTerm(term.generation, term.owner); unusable {
			t.Fatalf("pass of term 7/owner judged term %d/%q", term.generation, term.owner)
		}
	}
	backend.recordGeneratorEpochPass(7, "owner", []string{"a", "b"}, map[string]generatorClient{"b": &startupLifecycleFakeClient{}}, nil)
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable {
		t.Fatal("one usable generator must not refuse starts")
	}
	backend.recordGeneratorEpochPass(7, "owner", nil, map[string]generatorClient{}, nil)
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); unusable {
		t.Fatal("an empty fleet is reported by placement, not by this gate")
	}
}

// A generator that lapsed earlier in the term and holds the generation again
// (restart revalidation, or a pod recreated at the same address) is no longer
// lapse evidence: a fail-policy run live on it must not be fenced by a rotation
// another generator's lapse triggers.
func TestLapseEvidenceClearsWhenAGeneratorHoldsTheTermAgain(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	client := &startupLifecycleFakeClient{accept: true}
	test, _ := armedContinueRun("fail-run", generation, client)
	test.Assignment = &GeneratorAssignmentSettings{}
	if err := store.SaveTest(&storage.TestRecord{ID: test.ID, Name: test.ID, Status: test.Status, StartTime: time.Now(), Groups: []any{}}); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	backend.recordGeneratorEpochLapse(generation, owner, "gen-a:9091")
	renewalErr := expiredTargetEpochError(generation, "gen-d:9091")
	backend.recordGeneratorEpochPass(generation, owner, []string{"gen-a:9091", "gen-d:9091"}, map[string]generatorClient{"gen-a:9091": client}, renewalErr)
	if _, stale := backend.lapsedGeneratorTargets(generation, owner)["gen-a:9091"]; stale {
		t.Fatal("a generator that accepted the term is still lapse evidence")
	}
	if runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, renewalErr) {
		t.Fatal("rotated over a fail-policy run live on a generator that holds the term")
	}
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.Generation != generation || !leadership.IsAdmitted() {
		t.Fatalf("term changed: %#v %v", lease, err)
	}
	client.mu.Lock()
	stops := client.stopped
	client.mu.Unlock()
	if stops != 0 {
		t.Fatalf("fail-policy run stopped %d times", stops)
	}
}

// The automatic start paths (queued CI recovery, scheduled starts) refuse
// before admission too, and keep the run startable for their own retry.
func TestAutomaticStartsRefuseWithoutAUsableGeneratorAndKeepTheRun(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	term, err := fixture.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	before, _ := fixture.runner.GetTest(fixture.testID)
	if err := fixture.runner.startTestUnlessNoUsableGenerator(fixture.testID, StartTestOptions{}, &term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("gated start = %v, want errNoUsableGenerator", err)
	}
	time.Sleep(200 * time.Millisecond)
	after, _ := fixture.runner.GetTest(fixture.testID)
	if after.Status != before.Status || after.Error != "" {
		t.Fatalf("refused automatic start changed the test: %q -> %q (%q)", before.Status, after.Status, after.Error)
	}
	if !retryableCIRunStartError(&noUsableGeneratorError{targets: 1, generation: term.generation}) {
		t.Fatal("the CI start route would record the run FAILED instead of retrying")
	}
}

// A run waiting for its start time or launch window holds no runtime. It must
// not keep the leader from re-binding lapsed generators: its own start is now
// refused while none is usable, so it would never drain.
func TestScheduledAndReservedRunsDoNotBlockTheRotation(t *testing.T) {
	for _, status := range []string{"SCHEDULED", "RESERVED"} {
		t.Run(status, func(t *testing.T) {
			runner, store, leadership, generation, owner := rotationTestRunner(t)
			now := time.Now().UTC()
			if err := store.SaveTest(&storage.TestRecord{ID: "later", Name: "later", ProjectID: storage.DefaultProjectID, Status: status, StartTime: now, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			later := now.Add(24 * time.Hour)
			runner.mu.Lock()
			runner.tests["later"] = &ManagedTest{ID: "later", Name: "later", Status: status, ScheduledStartAt: &later}
			runner.mu.Unlock()
			if !runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredEpochError(generation)) {
				t.Fatalf("a %s run with no runtime kept the leader from re-binding its lapsed generators", status)
			}
			next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
			assertLeaseNeverFree(t, store, next, nextOwner)
			if record, err := store.GetTest("later"); err != nil || record.Status != status {
				t.Fatalf("rotation changed the %s run: %#v %v", status, record, err)
			}
		})
	}
}

// A recurring schedule's occurrence refused for want of a usable generator is
// left start-retrying (the scheduled-start recovery retries it), not FAILED.
func TestScheduledOccurrenceRefusedForNoUsableGeneratorIsRetried(t *testing.T) {
	refusal := &noUsableGeneratorError{targets: 2, generation: 3}
	if !scenarioScheduleStartRetryableAfterOneShot(&ManagedTest{Status: "QUEUED"}, refusal) {
		t.Fatal("a refused scheduled start would be recorded FAILED")
	}
	if scenarioScheduleStartRetryableAfterOneShot(&ManagedTest{Status: "INITIALIZING"}, refusal) {
		t.Fatal("a run that already left QUEUED is not the refused one")
	}
	occurrence := &storage.ScenarioScheduleOccurrence{}
	markScenarioScheduleOccurrenceStartRetrying(occurrence, &ManagedTest{ID: "run"}, refusal)
	if occurrence.Status != "queued" || occurrence.ReasonCode != "start_retrying" || !strings.Contains(occurrence.ConflictSummary, "load generator") {
		t.Fatalf("occurrence = %+v", occurrence)
	}
	recorder := httptest.NewRecorder()
	writeNoUsableGenerator(recorder, "run", refusal)
	if recorder.Code != http.StatusServiceUnavailable || recorder.Header().Get("Retry-After") == "" || !strings.Contains(recorder.Body.String(), "load_generators_unavailable") {
		t.Fatalf("refusal response = %d %v %s", recorder.Code, recorder.Header(), recorder.Body.String())
	}
}

// Fair-share promotion is an automatic start too: while no generator accepts
// the term the PENDING run stays PENDING instead of being admitted and FAILED.
func TestPendingPromotionWaitsForAUsableGenerator(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	fixture.runner.mu.Lock()
	test := fixture.runner.tests[fixture.testID]
	if err := fixture.runner.markTestPendingLocked(test, "awaiting capacity"); err != nil {
		fixture.runner.mu.Unlock()
		t.Fatalf("mark pending: %v", err)
	}
	fixture.runner.mu.Unlock()
	term, err := fixture.runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.runner.promotePendingTestsWithTerm(term); !errors.Is(err, errStartAdmissionEvidenceStale) || !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("promotion = %v, want a retryable refusal", err)
	}
	fixture.runner.promotePendingTests()
	time.Sleep(500 * time.Millisecond)
	if got, _ := fixture.runner.GetTest(fixture.testID); got.Status != "PENDING" || got.Error != "" {
		t.Fatalf("pending run = %s (%q), want PENDING", got.Status, got.Error)
	}
}

// A pending-row shakeout whose outcome write was retained (SHAKEOUT) is
// finished by promotion even while the gate is closed: finishing it admits
// nothing, and its SHAKEOUT row would otherwise block the rotation that
// reopens the gate, for ever.
func TestPendingPromotionFinishesARetainedShakeoutOutcomeWhileTheGateIsClosed(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	runner := fixture.runner
	term, err := runner.captureExecutionLeaseTerm()
	if err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	test := runner.tests[fixture.testID]
	if err := runner.markTestPendingLocked(test, "awaiting capacity"); err != nil {
		runner.mu.Unlock()
		t.Fatal(err)
	}
	pendingSince := time.Now().UTC()
	test.Status = "SHAKEOUT"
	test.executionFence = term.ownerID
	test.executionGeneration = term.generation
	test.pendingScriptShakeoutOutcome = &pendingScriptShakeoutOutcome{
		Report:        ScriptShakeoutReport{Passed: true},
		ExecutionTerm: term,
		PassStatus:    "PENDING",
		PendingSince:  &pendingSince,
		PendingReason: "awaiting capacity",
	}
	if err := runner.saveManagedTestRecord(test); err != nil {
		runner.mu.Unlock()
		t.Fatal(err)
	}
	runner.mu.Unlock()
	if err := runner.startGeneratorAvailabilityError(); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("gate = %v, want closed", err)
	}
	if err := runner.promotePendingTestsWithTerm(term); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("promotion = %v, want the gate refusal after the outcome", err)
	}
	runner.mu.RLock()
	status, outcome := test.Status, test.pendingScriptShakeoutOutcome
	runner.mu.RUnlock()
	if status != "PENDING" || outcome != nil {
		t.Fatalf("retained outcome not finished: status=%s outcome=%v", status, outcome != nil)
	}
	if !runner.recoverExpiredGeneratorEpoch(context.Background(), term.generation, term.ownerID, expiredTargetEpochError(term.generation, "gen-a:9091", "gen-b:9091")) {
		t.Fatal("the leader could not re-bind its lapsed generators")
	}
}

// A term only past its local deadline has not ended: a renewal in flight can
// revive it. A fenced stream seen then must neither give the run up as handed
// over (nobody would own it) nor fail it; it waits, and rebinds once the term
// is current again.
func TestFencedStreamDuringALocallyExpiredTermWaitsForTheTerm(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	backend := runner.execution.(*distributedExecutionBackend)
	live := armedLiveContinueRun(t, runner, store, "run", generation, &startupLifecycleFakeClient{accept: true})
	leadership.mu.Lock()
	saved := leadership.localLeaseDeadline
	leadership.localLeaseDeadline = time.Now().Add(-time.Millisecond)
	leadership.mu.Unlock()
	handled := make(chan bool, 1)
	go func() {
		handled <- backend.rebindFencedContinuityStream(context.Background(), runner, live, "gen-a:9091", generation, fencedMetricsStreamError())
	}()
	time.Sleep(4 * rebindFencedStreamRetryDelay)
	select {
	case result := <-handled:
		t.Fatalf("handler returned %v while the term was only locally expired", result)
	default:
	}
	// The renewal in flight lands: the same term continues.
	leadership.mu.Lock()
	leadership.localLeaseDeadline = saved
	leadership.mu.Unlock()
	select {
	case result := <-handled:
		if !result {
			t.Fatal("the run was failed after its term revived")
		}
	case <-time.After(rebindFencedStreamWindow + 5*time.Second):
		t.Fatal("stream loss handling did not return")
	}
	next, nextOwner := waitForRotatedTerm(t, leadership, generation, owner)
	assertLeaseNeverFree(t, store, next, nextOwner)
	waitForAdoptionAt(t, runner, live.ID, next)
}

// A start for a test that is not waiting to start gets its ordinary answer,
// not a retry loop, while the gate is closed.
func TestNoUsableGeneratorGateAppliesOnlyToStartableTests(t *testing.T) {
	fixture := newNoUsableGeneratorFixture(t)
	if err := fixture.runner.startGeneratorAvailabilityErrorFor(fixture.testID); !errors.Is(err, errNoUsableGenerator) {
		t.Fatalf("gate for a startable test = %v", err)
	}
	if err := fixture.runner.startGeneratorAvailabilityErrorFor("no-such-test"); err != nil {
		t.Fatalf("gate for an unknown test = %v", err)
	}
	fixture.runner.mu.Lock()
	fixture.runner.tests["running"] = &ManagedTest{ID: "running", Status: "RUNNING"}
	fixture.runner.mu.Unlock()
	if err := fixture.runner.startGeneratorAvailabilityErrorFor("running"); err != nil {
		t.Fatalf("gate for a running test = %v", err)
	}
}

// One generator timing out while the others still refuse the term must not
// reopen starts the definite refusals closed.
func TestNoUsableGeneratorGateStaysClosedOnAMixedPass(t *testing.T) {
	backend := newDistributedExecutionBackend([]string{"a", "b"}, time.Second, nil)
	targets := []string{"a", "b"}
	backend.recordGeneratorEpochPass(7, "owner", targets, map[string]generatorClient{}, expiredTargetEpochError(7, "a", "b"))
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); !unusable {
		t.Fatal("definite refusal did not close the gate")
	}
	mixed := errors.Join(expiredTargetEpochError(7, "a"), &generatorEpochTargetError{target: "b", err: context.DeadlineExceeded})
	backend.recordGeneratorEpochPass(7, "owner", targets, map[string]generatorClient{}, mixed)
	if _, unusable := backend.noUsableGeneratorForTerm(7, "owner"); !unusable {
		t.Fatal("one timed-out generator reopened starts although none accepts the term")
	}
}

// A rotation that failed before its commit left the old term intact: keep it
// rather than step down and hand the lease (and archive staging) away.
type notCommittedRotationStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (s *notCommittedRotationStore) RotateSchedulerLeaseTerm(context.Context, string, string, uint64, string, time.Duration, []string) (bool, *storage.SchedulerLease, error) {
	return false, nil, fmt.Errorf("%w: connection reset", storage.ErrLeaseTermChangeNotCommitted)
}

func TestLapsedEpochRotationKeepsTheTermWhenNothingCommitted(t *testing.T) {
	runner, store, leadership, generation, owner := rotationTestRunner(t)
	leadership.store = sqliteOverlay(&notCommittedRotationStore{SQLiteStore: store})
	client := &startupLifecycleFakeClient{accept: true}
	live := armedLiveContinueRun(t, runner, store, "run", generation, client)
	if runner.recoverExpiredGeneratorEpoch(context.Background(), generation, owner, expiredTargetEpochError(generation, "gen-a:9091")) {
		t.Fatal("an uncommitted rotation ended the term")
	}
	if next, nextOwner, _, ok := leadership.executionGeneratorClaim(); !ok || next != generation || nextOwner != owner || !leadership.IsAdmitted() {
		t.Fatalf("term after an uncommitted rotation = %d/%q ok=%v", next, nextOwner, ok)
	}
	runner.mu.RLock()
	marked := live.continuityHandoff
	runner.mu.RUnlock()
	if marked {
		t.Fatal("handoff mark left behind")
	}
	if lease, err := store.GetSchedulerLease(executionLeaseName); err != nil || lease.OwnerID != owner || !lease.ExpiresAt.After(lease.UpdatedAt) {
		t.Fatalf("lease = %#v %v, want the old term still held", lease, err)
	}
}

// A consumer stopped while the handler waits for a rotation never fails the
// run; neither does a marked run during shutdown.
func TestFencedStreamHandlerYieldsToConsumerCancellationAndShutdownHandoff(t *testing.T) {
	t.Run("consumer cancelled", func(t *testing.T) {
		runner, store, _, generation, _ := rotationTestRunner(t)
		backend := runner.execution.(*distributedExecutionBackend)
		live := armedLiveContinueRun(t, runner, store, "run", generation, &startupLifecycleFakeClient{accept: true})
		// Block the rotation: another run's archive transfer is in flight.
		runner.mu.Lock()
		runner.tests["busy"] = &ManagedTest{ID: "busy", Status: "FAILED", distributedTestRuntime: distributedTestRuntime{remoteArchiveClientsByTarget: map[string]generatorClient{"gen-a:9091": &startupLifecycleFakeClient{}}}}
		runner.mu.Unlock()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(3*rebindFencedStreamRetryDelay, cancel)
		started := time.Now()
		if !backend.rebindFencedContinuityStream(ctx, runner, live, "gen-a:9091", generation, fencedMetricsStreamError()) {
			t.Fatal("a cancelled consumer's run was handed back for failure")
		}
		if waited := time.Since(started); waited > rebindFencedStreamWindow/2 {
			t.Fatalf("handler ignored the consumer's cancellation for %v", waited)
		}
	})
	t.Run("marked during shutdown", func(t *testing.T) {
		runner, store, _, generation, _ := rotationTestRunner(t)
		backend := runner.execution.(*distributedExecutionBackend)
		live := armedLiveContinueRun(t, runner, store, "run", generation, &startupLifecycleFakeClient{accept: true})
		runner.mu.Lock()
		live.continuityHandoff = true
		runner.shuttingDown = true
		runner.mu.Unlock()
		if !backend.rebindFencedContinuityStream(context.Background(), runner, live, "gen-a:9091", generation, fencedMetricsStreamError()) {
			t.Fatal("a run handed off for shutdown was handed back for failure")
		}
	})
}
