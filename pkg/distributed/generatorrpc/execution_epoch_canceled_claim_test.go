// Regression test for audit defect HA-04
// (docs/qa/reviews/ha-leadership-failover-audit-2026-11-27.md).

package generatorrpc

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// HA-04: a cancelled first claim of a new generation leaves that generation
// current but dead, and the run it adopted uncontrollable.
//
// The successor's first claim of generation 2 carries the adoption of an
// orphaned continue-policy run. The generation is persisted, then the caller's
// context is cancelled before the claim commits. The commit still makes
// generation 2 current and still rebinds the run to it under the rotated token
// ("a retrying successor will find the run adopted"), but leaves the epoch with
// no expiry. The retry that comment promises is then refused as expired before
// it reaches the confirm-adoption path, so the successor can neither confirm
// the adoption nor supervise the run it now owns.
//
// The control subtest runs the identical sequence without the cancellation and
// must pass: it proves the claim, the adoption and the retry are well formed.
func TestHAAuditCancelledAdoptionClaimCanBeRetried(t *testing.T) {
	for _, tc := range []struct {
		name             string
		cancelFirstClaim bool
	}{
		{"control_first_claim_completes", false},
		{"first_claim_cancelled_during_persistence", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, token := startAdoptableRun(t, 10*time.Second, 150*time.Millisecond)
			if orphan := waitForOrphan(t, service); orphan.executionGeneration != 1 {
				t.Fatalf("setup: orphan generation = %d, want 1", orphan.executionGeneration)
			}
			newToken := supervisionTestToken(22)
			claim := func() *pb.ExecutionEpochClaim {
				return &pb.ExecutionEpochClaim{
					ExecutionGeneration: 2, LeaseTtlMilliseconds: 5_000, ExecutionLeaseOwnerId: "controller/2",
					Adoptions: []*pb.RunAdoption{{TestId: "run", PriorGeneration: 1, PriorRunSupervisionToken: token, NewRunSupervisionToken: newToken}},
				}
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var persistedGeneration atomic.Uint64
			if tc.cancelFirstClaim {
				// The claim persists the new generation outside Service.mu. Cancel
				// the caller's context from inside that step, after the state is
				// durable and before the claim commits: no timing is involved.
				service.mu.Lock()
				originalPersist := service.executionEpochManager.persistState
				service.executionEpochManager.persistState = func(state *executionEpochStateStore, generation uint64, leaseOwner string) error {
					err := originalPersist(state, generation, leaseOwner)
					if err == nil {
						persistedGeneration.Store(generation)
					}
					cancel()
					return err
				}
				service.mu.Unlock()
			}

			first, err := service.ClaimExecutionEpoch(ctx, claim())
			if tc.cancelFirstClaim {
				if status.Code(err) != codes.Canceled {
					t.Fatalf("setup: cancelled first claim = (%+v, %v), want Canceled", first, err)
				}
				if got := persistedGeneration.Load(); got != 2 {
					t.Fatalf("setup: generation persisted before the cancellation = %d, want 2", got)
				}
			} else if err != nil || !first.GetAccepted() || len(first.GetAdoptions()) != 1 ||
				first.GetAdoptions()[0].GetOutcome() != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
				t.Fatalf("control: first claim = (%+v, %v), want accepted with the run ADOPTED", first, err)
			}
			service.mu.RLock()
			currentGeneration, expiresAt := service.executionGeneration, service.executionExpiresAt
			assignment, assigned := service.assignments["run"]
			service.mu.RUnlock()
			if !assigned {
				t.Fatal("setup: the run was stopped by the first claim; nothing is left to adopt")
			}
			t.Logf("after the first claim: current generation %d, epoch expiry zero=%v, run generation %d, run bound to the rotated token=%v",
				currentGeneration, expiresAt.IsZero(), assignment.executionGeneration, sameRunSupervisionToken(assignment.runSupervisionTokenHash, newToken))

			// The successor retries the same claim: same generation, owner and adoptions.
			retry, err := service.ClaimExecutionEpoch(context.Background(), claim())
			if err != nil {
				t.Fatalf("retried claim: %v", err)
			}
			if !retry.GetAccepted() {
				t.Errorf("HA-04: the retry of the generation-2 claim was refused: accepted=false current_generation=%d error=%q",
					retry.GetCurrentGeneration(), retry.GetErrorMessage())
			}
			if got := retry.GetAdoptions(); len(got) != 1 || got[0].GetOutcome() != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
				t.Errorf("HA-04: the retry did not confirm the adoption: adoptions=%+v, want one result with outcome ADOPTED", got)
			}
			supervision, err := service.ClaimRunSupervision(context.Background(), &pb.RunSupervisionClaim{
				TestId: "run", ExecutionGeneration: 2, ExecutionLeaseOwnerId: "controller/2",
				RunSupervisionToken: newToken, RequestedTtlMilliseconds: 60_000,
			})
			if err != nil || !supervision.GetAccepted() {
				t.Errorf("HA-04: the successor cannot supervise the run it adopted: ack=(accepted=%v state=%s error=%q) err=%v",
					supervision.GetAccepted(), supervision.GetState(), supervision.GetErrorMessage(), err)
			}
		})
	}
}

// The retry window HA-04 opens is narrow: only the owner of the canceled
// claim may use it, only until the expiry that claim asked for, and only by
// repeating the same adoptions. Anything else still needs a higher generation.
// (A canceled claim that adopted nothing stays non-revivable:
// TestExecutionEpochCanceledHigherClaimAfterRestartCannotBeRevived.)
func TestCanceledEpochClaimRetryIsBoundedToOwnerWindowAndAdoptions(t *testing.T) {
	for _, tc := range []struct {
		name          string
		owner         string
		wait          time.Duration
		dropAdoptions bool
		otherToken    bool
	}{
		{name: "control_same_owner_in_window", owner: "controller/2"},
		{name: "different_owner", owner: "controller/other"},
		{name: "after_the_window", owner: "controller/2", wait: 700 * time.Millisecond},
		{name: "without_the_adoption", owner: "controller/2", dropAdoptions: true},
		{name: "other_new_token", owner: "controller/2", otherToken: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, token := startAdoptableRun(t, 10*time.Second, 150*time.Millisecond)
			if orphan := waitForOrphan(t, service); orphan.executionGeneration != 1 {
				t.Fatalf("setup: orphan generation = %d, want 1", orphan.executionGeneration)
			}
			claim := func(owner string, newToken []byte, adopt bool) *pb.ExecutionEpochClaim {
				request := &pb.ExecutionEpochClaim{ExecutionGeneration: 2, LeaseTtlMilliseconds: 500, ExecutionLeaseOwnerId: owner}
				if adopt {
					request.Adoptions = []*pb.RunAdoption{{TestId: "run", PriorGeneration: 1, PriorRunSupervisionToken: token, NewRunSupervisionToken: newToken}}
				}
				return request
			}
			newToken := supervisionTestToken(22)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			service.mu.Lock()
			originalPersist := service.executionEpochManager.persistState
			service.executionEpochManager.persistState = func(state *executionEpochStateStore, generation uint64, leaseOwner string) error {
				err := originalPersist(state, generation, leaseOwner)
				cancel()
				return err
			}
			service.mu.Unlock()
			if _, err := service.ClaimExecutionEpoch(ctx, claim("controller/2", newToken, true)); status.Code(err) != codes.Canceled {
				t.Fatalf("setup: canceled claim error = %v, want Canceled", err)
			}
			time.Sleep(tc.wait)
			retryToken := newToken
			if tc.otherToken {
				retryToken = supervisionTestToken(23)
			}
			retry, err := service.ClaimExecutionEpoch(context.Background(), claim(tc.owner, retryToken, !tc.dropAdoptions))
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			wantAccepted := tc.name == "control_same_owner_in_window"
			if retry.GetAccepted() != wantAccepted {
				t.Fatalf("retry accepted = %v (error %q), want %v", retry.GetAccepted(), retry.GetErrorMessage(), wantAccepted)
			}
		})
	}
}

// A canceled higher claim whose adoptions all failed (here: a restarted
// generator that has no such run) adopted nothing, so a same-owner retry must
// not revive the generation.
func TestCanceledEpochClaimThatAdoptedNothingIsNotRevived(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "epoch.json")
	first := newEpochTestService(t, statePath)
	if ack := claimEpoch(t, first, 1, time.Second); !ack.GetAccepted() {
		t.Fatalf("initial claim rejected: %s", ack.GetErrorMessage())
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	if err := first.Shutdown(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	shutdownCancel()

	restarted := newEpochTestService(t, statePath)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	restarted.mu.Lock()
	originalPersist := restarted.executionEpochManager.persistState
	restarted.executionEpochManager.persistState = func(state *executionEpochStateStore, generation uint64, leaseOwner string) error {
		err := originalPersist(state, generation, leaseOwner)
		cancel()
		return err
	}
	restarted.mu.Unlock()
	claim := func() *pb.ExecutionEpochClaim {
		return &pb.ExecutionEpochClaim{
			ExecutionGeneration: 2, LeaseTtlMilliseconds: 1000, ExecutionLeaseOwnerId: "controller/2",
			Adoptions: []*pb.RunAdoption{{TestId: "ghost", PriorGeneration: 1, PriorRunSupervisionToken: supervisionTestToken(1), NewRunSupervisionToken: supervisionTestToken(2)}},
		}
	}
	if _, err := restarted.ClaimExecutionEpoch(ctx, claim()); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled claim error = %v, want Canceled", err)
	}
	ack, err := restarted.ClaimExecutionEpoch(context.Background(), claim())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range ack.GetAdoptions() {
		t.Logf("adoption %s outcome %s", a.GetTestId(), a.GetOutcome())
	}
	if ack.GetAccepted() {
		t.Errorf("canceled higher generation that adopted nothing was revived after restart: %+v", ack)
	}
}

// A canceled first claim whose only adoption found the run already stopping
// must still be retryable, or the successor never learns the run's outcome
// and the generation stays dead (HA-04, review round 2).
func TestCanceledEpochClaimForAStoppingRunIsRetryable(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "control", true: "canceled"}[cancelFirst], func(t *testing.T) {
			service, token := startAdoptableRun(t, 30*time.Second, 5*time.Second)
			service.mu.Lock()
			service.lifecycleCoordinator.stoppingTests["run"] = struct{}{}
			service.mu.Unlock()
			t.Cleanup(func() {
				service.mu.Lock()
				delete(service.lifecycleCoordinator.stoppingTests, "run")
				service.mu.Unlock()
			})
			claim := func() *pb.ExecutionEpochClaim {
				return &pb.ExecutionEpochClaim{ExecutionGeneration: 2, LeaseTtlMilliseconds: 5_000, ExecutionLeaseOwnerId: "controller/2",
					Adoptions: []*pb.RunAdoption{{TestId: "run", PriorGeneration: 1, PriorRunSupervisionToken: token, NewRunSupervisionToken: supervisionTestToken(31)}}}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if cancelFirst {
				service.mu.Lock()
				original := service.executionEpochManager.persistState
				service.executionEpochManager.persistState = func(state *executionEpochStateStore, generation uint64, owner string) error {
					err := original(state, generation, owner)
					cancel()
					return err
				}
				service.mu.Unlock()
				if _, err := service.ClaimExecutionEpoch(ctx, claim()); status.Code(err) != codes.Canceled {
					t.Fatalf("setup: canceled claim error = %v", err)
				}
			}
			ack, err := service.ClaimExecutionEpoch(context.Background(), claim())
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("accepted=%v error=%q adoptions=%v", ack.GetAccepted(), ack.GetErrorMessage(), ack.GetAdoptions())
			if !ack.GetAccepted() {
				t.Errorf("retry refused: %q; the successor never learns the run is already stopping", ack.GetErrorMessage())
			}
		})
	}
}
