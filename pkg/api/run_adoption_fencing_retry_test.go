package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fencingAdoptionClient is a generator that applies every claim (it adopts the
// runs it carries) but answers not accepted, with message, for the first
// refusals claims, as a generator still draining a fenced fail-policy run
// does (generatorrpc.executionEpochManager.finalizeClaimLocked); later claims
// are accepted. current, when set, is the generation it reports.
type fencingAdoptionClient struct {
	adoptionFakeClient
	refusals int32
	message  string
	current  uint64
	attempts atomic.Int32
}

func (c *fencingAdoptionClient) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	result, err := c.adoptionFakeClient.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
	if c.attempts.Add(1) <= c.refusals {
		result.Accepted, result.ErrorMessage = false, c.message
		if c.current != 0 {
			result.CurrentGeneration = c.current
		}
	}
	return result, err
}

// A generator answers an adoption claim that lands while it still drains a
// fenced fail-policy run with accepted=false ("fencing did not complete"),
// although it applied the claim and adopted the run; it expects the same claim
// again. The claim pass retries that answer within its budget, and the retry
// confirms the adoption, so the continue-policy run is not failed (re-review
// MEDIUM). Any other refusal still ends the claim at once.
func TestRunAdoptionClaimRetriesWhileGeneratorFencing(t *testing.T) {
	adoption := map[string][]generatorrpc.RunAdoption{"gen": {{TestID: "run", PriorGeneration: 1, PriorToken: []byte{1}, NewToken: []byte{2}}}}
	for _, tc := range []struct {
		name     string
		client   *fencingAdoptionClient
		retried  bool
		accepted bool
	}{
		{name: "still fencing, then accepted", client: &fencingAdoptionClient{refusals: 3, message: generatorrpc.ExecutionGenerationFencingIncompleteMessage}, retried: true, accepted: true},
		{name: "a claim whose lease lapsed before its acknowledgement is not retried", client: &fencingAdoptionClient{refusals: 1, message: generatorrpc.ExecutionGenerationExpiredMessage}},
		{name: "a higher generation claimed the generator", client: &fencingAdoptionClient{refusals: 1, message: generatorrpc.ExecutionGenerationFencingIncompleteMessage, current: 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.client.outcome = pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED
			backend := newDistributedExecutionBackend([]string{"gen"}, time.Second, func(context.Context, string) (generatorClient, error) { return tc.client, nil })
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			results := backend.claimRunAdoptions(ctx, adoption, 2, "owner", time.Now().Add(time.Minute))
			result := results["gen"]
			attempts := tc.client.attempts.Load()
			if tc.retried != (attempts > 1) {
				t.Fatalf("claim attempts = %d, retried want %v", attempts, tc.retried)
			}
			if !tc.accepted {
				if result.err == nil {
					t.Fatal("a refusal that is not a pending fence was taken as accepted")
				}
				return
			}
			if result.err != nil || attempts != tc.client.refusals+1 {
				t.Fatalf("claim = %v after %d attempts, want accepted after %d", result.err, attempts, tc.client.refusals+1)
			}
			if outcome := result.outcomes["run"]; outcome.Outcome != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
				t.Fatalf("the adoption the generator applied was discarded: %+v", result.outcomes)
			}
		})
	}
}

// End to end through Phase A: the continue-policy run is adopted and bound,
// not failed, when its generator first answers that it is still fencing.
func TestPhaseAAdoptsRunWhenGeneratorFirstAnswersFencing(t *testing.T) {
	runner, store, _ := newAdoptionTestRunner(t)
	client := &fencingAdoptionClient{refusals: 2, message: generatorrpc.ExecutionGenerationFencingIncompleteMessage}
	client.outcome = pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED
	backend := newDistributedExecutionBackend([]string{"gen-a:9091"}, time.Second, func(context.Context, string) (generatorClient, error) { return client, nil })
	runner.execution = backend
	test := storedRaceContinueRun(t, runner, store, "fencing-run")
	if err := runner.adoptOrphanedRuns(); err != nil {
		t.Fatalf("adoptOrphanedRuns: %v", err)
	}
	runner.mu.RLock()
	resume, status := test.adoptedResume, test.Status
	runner.mu.RUnlock()
	if status != "RUNNING" || resume == nil || resume.finishStatus != "" || len(resume.adopted) != 1 {
		t.Fatalf("after Phase A: status=%s resume=%+v, want the run adopted", status, resume)
	}
	if attempts := client.attempts.Load(); attempts != 3 {
		t.Fatalf("claim attempts = %d, want 3", attempts)
	}
	backend.closeRemoteResources(runner, test)
}

// partitionedAfterFencingClient answers its first claim "fencing did not
// complete" (so it has answered), then cannot be reached until healAt, after
// which it accepts.
type partitionedAfterFencingClient struct {
	adoptionFakeClient
	healAt   time.Time
	attempts atomic.Int32
}

func (c *partitionedAfterFencingClient) ClaimExecutionEpochWithAdoptions(ctx context.Context, generation uint64, owner string, ttl time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	first := c.attempts.Add(1) == 1
	if !first && time.Now().Before(c.healAt) {
		return generatorrpc.ExecutionEpochResult{}, status.Error(codes.Unavailable, "partitioned")
	}
	result, err := c.adoptionFakeClient.ClaimExecutionEpochWithAdoptions(ctx, generation, owner, ttl, adoptions)
	if first {
		result.Accepted, result.ErrorMessage = false, generatorrpc.ExecutionGenerationFencingIncompleteMessage
	}
	return result, err
}

// silentAdoptionClient never answers a claim.
type silentAdoptionClient struct {
	adoptionFakeClient
}

func (c *silentAdoptionClient) ClaimExecutionEpochWithAdoptions(context.Context, uint64, string, time.Duration, []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	return generatorrpc.ExecutionEpochResult{}, status.Error(codes.Unavailable, "unreachable")
}

// A generator's own earlier answer is not another generator's: A answers
// "fencing did not complete", B accepts, C is silent, and then a partition
// cuts A. A must not count itself among the others that answered and give up
// after its claim budget while C is still silent; it keeps retrying and is
// accepted once the partition heals. C, silent while both others answered,
// is still given up on.
func TestRunAdoptionGeneratorDoesNotCountItsOwnAnswerAsAnothers(t *testing.T) {
	adoption := func(id string) []generatorrpc.RunAdoption {
		return []generatorrpc.RunAdoption{{TestID: id, PriorGeneration: 1, PriorToken: []byte{1}, NewToken: []byte{2}}}
	}
	a := &partitionedAfterFencingClient{healAt: time.Now().Add(runAdoptionTargetClaimBudget + 1500*time.Millisecond)}
	a.outcome = pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED
	b := &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}
	c := &silentAdoptionClient{}
	clients := map[string]generatorClient{"gen-a:9091": a, "gen-b:9091": b, "gen-c:9091": c}
	backend := newDistributedExecutionBackend([]string{"gen-a:9091", "gen-b:9091", "gen-c:9091"}, time.Second, func(_ context.Context, target string) (generatorClient, error) {
		return clients[target], nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	results := backend.claimRunAdoptions(ctx, map[string][]generatorrpc.RunAdoption{
		"gen-a:9091": adoption("run-a"), "gen-b:9091": adoption("run-b"), "gen-c:9091": adoption("run-c"),
	}, 2, "owner", time.Now().Add(time.Minute))
	if ctx.Err() != nil {
		t.Fatal("the claim pass ran out its whole context: C was never given up on")
	}
	if result := results["gen-a:9091"]; result.err != nil || result.outcomes["run-a"].Outcome != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED {
		t.Fatalf("A = %v %+v after %d claims: it was given up on while C was still silent", result.err, result.outcomes, a.attempts.Load())
	}
	if result := results["gen-b:9091"]; result.err != nil {
		t.Fatalf("B = %v", result.err)
	}
	if result := results["gen-c:9091"]; result.err == nil {
		t.Fatal("C, which never answered, was taken as claimed")
	}
}
