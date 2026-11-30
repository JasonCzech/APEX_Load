package api

// Regression tests for review round 2 of the HA-03/HA-05/HA-07 adoption fixes
// (M1, L4, L5). They build on the fakes in run_adoption_failover_faults_test.go
// and run_adoption_review_faults_test.go.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/storage"
)

// Review round 2, M1 (HA-03): runs whose steps come after a few hung capacity
// confirmations must not fail because the lease deadline was read once before
// the claim pass; the lease is renewed meanwhile. And each run is secured as
// soon as it is installed, not after every other run's steps, so the
// supervision TTL its claim granted cannot run out first.
func TestRunAdoptionStepsFollowTheRenewedLeaseAndSecureEachRunAtOnce(t *testing.T) {
	clients := map[string]generatorClient{}
	runTargets := map[string]string{}
	var all, healthy []*haAuditGenerator
	for i := 0; i < 3; i++ {
		hung := &hangingCapacityGenerator{&haAuditGenerator{name: fmt.Sprintf("gen-hung-%d:9091", i)}}
		clients[hung.name] = hung
		runTargets[fmt.Sprintf("r2b-hung-%d", i)] = hung.name
		all = append(all, hung.haAuditGenerator)
	}
	for i := 0; i < 6; i++ {
		g := &haAuditGenerator{name: fmt.Sprintf("gen-ok-%d:9091", i)}
		clients[g.name] = g
		runTargets[fmt.Sprintf("r2b-ok-%d", i)] = g.name
		all = append(all, g)
		healthy = append(healthy, g)
	}
	t.Cleanup(func() {
		for _, g := range all {
			g.gone.Store(true)
		}
	})
	runner, tests := adoptionRunsOnOwnGenerators(t, clients, runTargets, true)
	runner.execution.(*distributedExecutionBackend).enableRunSupervision(time.Minute, 10*time.Second)
	leader := runner.leadership
	// A short lease, renewed as the renewal loop would: the 15 s of hung
	// confirmations outlast its first deadline.
	leader.ttl = 8 * time.Second
	leader.renew = time.Second
	leader.tick()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				leader.tick()
			}
		}
	}()
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	close(stop)
	<-done
	if !leader.IsLeader() {
		t.Fatal("lease was not kept")
	}
	for i, g := range healthy {
		id := fmt.Sprintf("r2b-ok-%d", i)
		runner.mu.RLock()
		finish, message := "", ""
		present := tests[id].adoptedResume != nil
		if present {
			finish, message = tests[id].adoptedResume.finishStatus, tests[id].adoptedResume.finishMessage
		}
		runner.mu.RUnlock()
		if !present || finish != "" {
			t.Errorf("healthy run %s failed with the lease held: pending=%v %q %s", id, present, finish, message)
			continue
		}
		capacity, secured := g.calls(&g.capacityCalls), g.calls(&g.supervisionClaims)
		if len(capacity) != 1 || len(secured) == 0 {
			t.Errorf("%s: capacity confirmations %d, supervision claims %d", g.name, len(capacity), len(secured))
			continue
		}
		if gap := secured[0].at.Sub(capacity[0].at); gap > 2*time.Second {
			t.Errorf("%s was secured %s after its run was installed (Phase A took %s): securing waited for the other runs' steps", g.name, gap.Round(time.Millisecond), elapsed.Round(time.Millisecond))
		}
	}
}

// Review round 2, L4: a run acquisition reconcile holds as interrupted
// records its outcome in pending-proof form, so the settle loop, the
// attestation and a later term's adoption all end it the same way: an
// in-flight operator or CI stop ABORTED, anything else FAILED.
func TestReconcileHoldRecordsTheOutcomeOfAnInterruptedRun(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason, want string
	}{
		{name: "running", status: "RUNNING", want: "FAILED"},
		{name: "an operator stop", status: "STOPPING", want: "ABORTED"},
		{name: "a CI abort", status: "STOPPING", reason: "ci abort reason: pipeline cancelled", want: "ABORTED"},
		{name: "a fail-closed stop", status: "STOPPING", reason: "remote VUser state is uncertain: scale lost", want: "FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, store, leadership := newAdoptionTestRunner(t)
			interruptedRunBackend(runner, map[string]bool{"gen-a:9091": true})
			id := "reconciled-" + strings.ReplaceAll(tc.name, " ", "-")
			started := time.Now().UTC().Add(-time.Minute)
			if err := store.SaveTest(&storage.TestRecord{ID: id, Name: id, Status: tc.status, Error: tc.reason, ProjectID: storage.DefaultProjectID, StartTime: started, StartedAt: &started, Groups: []any{}}); err != nil {
				t.Fatal(err)
			}
			owner, generation := leadership.executionLeaseTerm()
			if _, saved, err := store.PrepareRunArchiveCollection(id, storage.DefaultProjectID, started, map[string]string{"gen-a:9091": strings.Repeat("a", 64)}, executionLeaseName, owner); err != nil || !saved {
				t.Fatalf("prepare participant journal = (%v, %v)", saved, err)
			}
			if err := runner.reloadStoredTests(); err != nil {
				t.Fatal(err)
			}
			record, err := store.GetTest(id)
			if err != nil || record.Status != "STOPPING" || !hasInterruptedDistributedStopReason(record.Error) || !strings.Contains(record.Error, tc.reason) {
				t.Fatalf("reconciled hold = %+v, %v", record, err)
			}
			held := withoutInterruptedDistributedStopReason(record.Error)
			if status, _ := interruptedRunOutcome(held); status != tc.want {
				t.Errorf("the finalizer would end the hold %s (%q), want %s", status, record.Error, tc.want)
			}
			if status, _ := stoppingRunAdoptionOutcome(record.Error); status != tc.want {
				t.Errorf("a later term's adoption would end the hold %s (%q), want %s", status, record.Error, tc.want)
			}
			if pending := runner.resolveInterruptedDistributedRuns(context.Background(), generation, nil); pending != 0 {
				t.Fatalf("settle loop: pending = %d", pending)
			}
			record, err = store.GetTest(id)
			if err != nil || record.Status != tc.want || !strings.Contains(record.Error, tc.reason) || strings.Contains(record.Error, "cleanup proof") {
				t.Fatalf("settled run = %+v, %v; want %s", record, err, tc.want)
			}
		})
	}
}

// Review round 2, L5: binding a failed adoption to the term fails only when
// this replica can no longer use the execution lease (its operation context
// is ended only by a loss, and the hold that is then attempted needs the same
// lease term). The run is then out of this term, and the next term adopts it
// again: it is still an adoption candidate, with no runtime and no pending
// outcome left behind.
func TestRunAdoptionBindFailureLeavesTheRunToTheNextTerm(t *testing.T) {
	runner, store, leadership := newAdoptionTestRunner(t)
	gen := &haAuditGenerator{name: "gen-a:9091"}
	t.Cleanup(func() { gen.gone.Store(true) })
	runner.execution = newDistributedExecutionBackend([]string{gen.name}, time.Second, func(context.Context, string) (generatorClient, error) {
		return gen, nil
	})
	test := storedContinueRun(t, runner, store, "unbindable", "continue")
	runner.mu.Lock()
	runner.tests[test.ID] = test
	runner.mu.Unlock()
	owner, generation := leadership.executionLeaseTerm()
	b := runner.execution.(*distributedExecutionBackend)

	leadership.mu.Lock()
	leadership.pendingLoss++ // the loss of the lease is being processed
	leadership.mu.Unlock()
	runner.bindRunAdoptionOutcome(b, test, nil, nil, nil, nil, generation, generation, owner, [generatorrpc.RunSupervisionTokenSize]byte{}, []string{gen.name}, nil, "FAILED", "controller failover: the run could not be adopted by the new controller: gen-a:9091: lost")
	leadership.mu.Lock()
	leadership.pendingLoss--
	leadership.mu.Unlock()

	runner.mu.RLock()
	runtime, pendingOutcome := test.executionCtx != nil || test.cancel != nil, test.adoptedResume != nil
	runner.mu.RUnlock()
	if runtime || pendingOutcome || !runner.isRunAdoptionCandidate(test) {
		t.Fatalf("an unbound run is out of reach: runtime=%v pending outcome=%v candidate=%v", runtime, pendingOutcome, runner.isRunAdoptionCandidate(test))
	}
	// The next term (here this replica again) takes it over.
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatal(err)
	}
	runner.mu.RLock()
	adopted := test.adoptedResume != nil && test.adoptedResume.finishStatus == ""
	runner.mu.RUnlock()
	if !adopted {
		t.Fatalf("the next term did not adopt the run: %+v", test.adoptedResume)
	}
}
