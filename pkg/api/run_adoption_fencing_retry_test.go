package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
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
		{name: "lapsed generation is not retried", client: &fencingAdoptionClient{refusals: 1, message: generatorrpc.ExecutionGenerationExpiredMessage}},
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
