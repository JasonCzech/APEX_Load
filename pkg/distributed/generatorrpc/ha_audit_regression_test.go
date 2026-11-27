//go:build ha_audit_regression

// HA/failover audit regression tests (2026-11-27).
//
// Each test in this file documents an OPEN defect from
// docs/qa/ha-audit/STATIC_FINDINGS.md and is EXPECTED TO FAIL until that defect
// is fixed. The build constraint keeps the file out of the default
// `go test ./...`; run it with
//
//	go test -tags ha_audit_regression -run 'TestHAAudit' -count=1 ./pkg/distributed/generatorrpc/
//
// When a defect is fixed, move its test into the ordinary suite (drop the build
// constraint) so it guards the fix from then on.

package generatorrpc

import (
	"context"
	"strings"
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

// HA-06: SetThroughputCap skips the epoch-session check.
//
// Once the controller's epoch has lapsed and its continue-policy run is
// orphaned (still generation 1, still the original token), every run mutation
// from the deposed controller must be refused: nobody holds the generation any
// more. Pause and scale are refused with "execution generation session has
// expired"; the throughput cap is still applied.
func TestHAAuditThroughputCapIsFencedAfterEpochLapse(t *testing.T) {
	service, token := startAdoptableRun(t, 10*time.Second, 150*time.Millisecond)
	if orphan := waitForOrphan(t, service); orphan.executionGeneration != 1 {
		t.Fatalf("setup: orphan generation = %d, want 1", orphan.executionGeneration)
	}
	if err := service.mutationErrorForTest(1); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("setup: generation 1 mutation check = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	service.mu.RLock()
	execution := service.executions["run"]["group"]
	service.mu.RUnlock()
	if execution == nil || execution.engine == nil || execution.executionGeneration != 1 {
		t.Fatalf("setup: the orphaned run has no generation-1 engine to cap: %+v", execution)
	}
	groupEngine := execution.engine
	tpsBefore, enabledBefore := groupEngine.GroupThroughputCap("group")
	if enabledBefore {
		t.Fatalf("setup: the run started with a throughput cap (%v TPS)", tpsBefore)
	}

	// Control: the same deposed controller (generation 1, original token) is
	// refused by the other run mutations.
	_, err := service.SetPaused(context.Background(), &pb.PauseRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		Pause: true, OperationId: "deposed-pause", OperationSequence: 1,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: SetPaused after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	_, err = service.AdjustVUsers(context.Background(), &pb.VUserAdjustment{
		TestId: "run", GroupName: "group", TargetVusers: 2, ExecutionGeneration: 1, RunSupervisionToken: token,
	})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), ExecutionGenerationSessionExpiredMessage) {
		t.Fatalf("control: AdjustVUsers after the epoch lapsed = %v, want FailedPrecondition %q", err, ExecutionGenerationSessionExpiredMessage)
	}
	if _, orphaned := runAssignment(service); !orphaned {
		t.Fatal("setup: the orphaned run stopped before the throughput cap was tried")
	}

	ack, err := service.SetThroughputCap(context.Background(), &pb.ThroughputCapRequest{
		TestId: "run", ExecutionGeneration: 1, RunSupervisionToken: token,
		GroupName: "group", Enabled: true, Tps: 5,
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("HA-06: SetThroughputCap after the epoch lapsed = (accepted=%v, err=%v), want %s like SetPaused and AdjustVUsers",
			ack.GetAccepted(), err, codes.FailedPrecondition)
	}
	if tps, enabled := groupEngine.GroupThroughputCap("group"); enabled != enabledBefore || tps != tpsBefore {
		t.Errorf("HA-06: a deposed controller moved the orphaned run's throughput cap to %v TPS (enabled=%v); it was %v TPS (enabled=%v)",
			tps, enabled, tpsBefore, enabledBefore)
	}
}
