package api

// Regression tests for review round 3 of the HA-03/HA-05/HA-07 fixes (H1, M4,
// M5, and the redesigned start-up wrapping-key check's M2 and L1).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/keywrap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// silentClaimClient is a generator that never answers: every claim is
// refused (Unavailable) at once, or hangs until its transit bound.
type silentClaimClient struct {
	adoptionFakeClient
	hang bool
}

func (c *silentClaimClient) ClaimExecutionEpochWithAdoptions(ctx context.Context, _ uint64, _ string, _ time.Duration, _ []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	if c.hang {
		<-ctx.Done()
		return generatorrpc.ExecutionEpochResult{}, status.FromContextError(ctx.Err()).Err()
	}
	return generatorrpc.ExecutionEpochResult{}, status.Error(codes.Unavailable, "gone")
}

// H1 (HA-03): however many generators do not answer, they never hold the
// claim slots against another generator's first claim.
func TestRunAdoptionSilentGeneratorsNeverStarveAnotherGeneratorsFirstClaim(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix string
		hang   bool
		pass   time.Duration
	}{
		// Refused at once: the pass is short, as in the reviewer's proof.
		{name: "direct generators refusing", prefix: "silent-", pass: 2 * time.Second},
		// Hanging until the claim's 2 s transit bound: every first claim of a
		// silent generator takes a slot for 2 s, so 48 of them cost 6 s.
		{name: "reverse generators hanging", prefix: generatorrpc.ReverseTargetPrefix + "silent-", hang: true, pass: runAdoptionClaimBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			byTarget := map[string][]generatorrpc.RunAdoption{}
			var targets []string
			for i := range 48 {
				target := fmt.Sprintf("%s%02d", tc.prefix, i)
				targets = append(targets, target)
				byTarget[target] = []generatorrpc.RunAdoption{{TestID: "run-" + target}}
			}
			for i := range 16 {
				target := fmt.Sprintf("healthy-%02d", i)
				targets = append(targets, target)
				byTarget[target] = []generatorrpc.RunAdoption{{TestID: "run-" + target}}
			}
			b := newDistributedExecutionBackend(targets, time.Second, func(_ context.Context, target string) (generatorClient, error) {
				if strings.HasPrefix(target, tc.prefix) {
					return &silentClaimClient{hang: tc.hang}, nil
				}
				return &adoptionFakeClient{outcome: pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED}, nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), tc.pass)
			defer cancel()
			results := b.claimRunAdoptions(ctx, byTarget, 4, "owner", time.Now().Add(time.Minute))
			var starved []string
			for target, result := range results {
				if strings.HasPrefix(target, "healthy") && (result.err != nil || result.outcomes["run-"+target].Outcome != pb.RunAdoptionOutcome_RUN_ADOPTION_OUTCOME_ADOPTED) {
					starved = append(starved, target)
				}
			}
			if len(starved) > 0 || len(results) != len(targets) {
				t.Fatalf("%d of 16 healthy generators got no claim answer behind the silent ones (%v); %d results", len(starved), starved, len(results))
			}
		})
	}
}

// M4 (HA-03): runs whose generator answered its claim and then hangs on its
// capacity confirmation do not hold the others' steps, so every healthy run
// is secured well inside the minimum supervision TTL the claim granted.
func TestRunAdoptionHungRunsDoNotDelaySecuringTheOthers(t *testing.T) {
	const hungRuns = 8 // 8 x 5 s of confirmations would outlast the 30 s minimum TTL
	clients := map[string]generatorClient{}
	runTargets := map[string]string{}
	var all, healthy []*haAuditGenerator
	for i := range hungRuns {
		hung := &hangingCapacityGenerator{&haAuditGenerator{name: fmt.Sprintf("gen-hung-%d:9091", i)}}
		clients[hung.name] = hung
		runTargets[fmt.Sprintf("m4-hung-%d", i)] = hung.name
		all = append(all, hung.haAuditGenerator)
	}
	for i := range 4 {
		g := &haAuditGenerator{name: fmt.Sprintf("gen-ok-%d:9091", i)}
		clients[g.name] = g
		runTargets[fmt.Sprintf("m4-ok-%d", i)] = g.name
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
	started := time.Now()
	elapsed := haAuditRunBounded(t, "adoptOrphanedRuns", runner.adoptOrphanedRuns)
	for i, g := range healthy {
		id := fmt.Sprintf("m4-ok-%d", i)
		if finish, present := adoptionPending(runner, tests[id]); !present || finish != "" {
			t.Errorf("healthy run %s = pending %v %q", id, present, finish)
		}
		secured := g.calls(&g.supervisionClaims)
		if len(secured) == 0 {
			t.Errorf("%s was never secured", g.name)
			continue
		}
		if after := secured[0].at.Sub(started); after > 10*time.Second {
			t.Errorf("%s was secured %s after the takeover began, behind %d hung runs", g.name, after.Round(time.Millisecond), hungRuns)
		}
	}
	if elapsed > runAdoptionClaimBudget {
		t.Errorf("Phase A took %s with %d hung runs; their confirmations are not concurrent", elapsed.Round(time.Millisecond), hungRuns)
	}
}

// M5: every fail-closed reason the controller writes, and every operator or CI
// stop, classifies alike on every path that finishes an interrupted run:
// adoption of a stopping run, the key-mismatch hold and reconcile's hold
// (each then finalized from its pending-proof reason).
func TestFailClosedStopReasonsClassifyAlikeOnEveryPath(t *testing.T) {
	// The reasons as the code writes them; the source check below fails when
	// a writer changes its text without the classifier.
	written := map[string]string{
		"remote VUser state is uncertain: ":         "testexecution.go",
		"remote duration state is uncertain: ":      "testexecution.go",
		"pause/resume state is uncertain: ":         "testexecution.go",
		"persist coordinated distributed start: ":   "distributed_execution_backend.go",
		"commit distributed work: ":                 "distributed_execution_backend.go",
		"generator evacuation state is uncertain: ": "distributed_resilience.go",
		"ci abort reason: ":                         "testexecution.go",
	}
	for prefix, file := range written {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), `"`+prefix) {
			t.Fatalf("%s no longer writes %q; update failClosedStopReasonPrefixes and this test", file, prefix)
		}
	}
	for _, tc := range []struct {
		reason, want string
	}{
		{"", "ABORTED"},
		{"ci abort reason: pipeline cancelled", "ABORTED"},
		{"remote VUser state is uncertain: scale lost", "FAILED"},
		{"remote duration state is uncertain: extend lost", "FAILED"},
		{"pause/resume state is uncertain: generator gen-a did not answer", "FAILED"},
		{"persist coordinated distributed start: database unavailable", "FAILED"},
		{"commit distributed work: generator rejected commit", "FAILED"},
		{uncertainEvacuationReasonPrefix + "replacement unreachable", "FAILED"},
		{"controller failover: the run could not be adopted by the new controller: gen-a lost", "FAILED"},
		{adoptedRunPendingAbortedProofPrefix + "awaiting generator stop proof: gen-a", "ABORTED"},
		{adoptedRunPendingFailedProofPrefix + "awaiting generator stop proof: gen-a", "FAILED"},
	} {
		adoption, _ := stoppingRunAdoptionOutcome(tc.reason)
		reconciled, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reconciledInterruptedRunHoldReason("STOPPING", tc.reason) + "; " + interruptedDistributedStopReason))
		keyHeld := keyMismatchHoldReason(true, tc.reason, errors.New("wrong key"))
		keyFinal, _ := interruptedRunOutcome(keyHeld)
		keyNextTerm, _ := stoppingRunAdoptionOutcome(keyHeld)
		if adoption != tc.want || reconciled != tc.want || keyFinal != tc.want || keyNextTerm != tc.want {
			t.Errorf("%q: adoption %s, reconcile hold %s, key-mismatch hold %s (next term %s); want %s", tc.reason, adoption, reconciled, keyFinal, keyNextTerm, tc.want)
		}
	}
	// A run that was not stopping ends FAILED on every path.
	if outcome, _ := interruptedRunDecidedOutcome("RUNNING", ""); outcome != "FAILED" {
		t.Errorf("running run = %s, want FAILED", outcome)
	}
	if outcome, _ := interruptedRunOutcome(withoutInterruptedDistributedStopReason(reconciledInterruptedRunHoldReason("RUNNING", "") + "; " + interruptedDistributedStopReason)); outcome != "FAILED" {
		t.Errorf("reconciled running run = %s, want FAILED", outcome)
	}
	if outcome, _ := interruptedRunOutcome(keyMismatchHoldReason(false, "", errors.New("wrong key"))); outcome != "FAILED" {
		t.Errorf("key-mismatch hold of a running run = %s, want FAILED", outcome)
	}
}

// Key check M2: a wrapping key that is configured but cannot be built keeps
// the controller from leading and fails readiness, with a clear reason.
func TestUnbuildableWrappingKeyRefusesLeadershipAndReadiness(t *testing.T) {
	for _, env := range []string{keywrap.KeyVaultKeyIDEnvVar, keywrap.KMSKeyIDEnvVar, keywrap.PreviousKeyVaultKeyIDEnvVar, keywrap.PreviousKMSKeyIDEnvVar} {
		t.Setenv(env, "")
	}
	t.Setenv(keywrap.MasterKeyEnvVar, strings.Repeat("a", 32))
	t.Setenv(keywrap.PreviousMasterKeyEnvVar, "too-short")
	_, buildErr := keywrap.NewConfiguredKeyWrapper(false)
	if buildErr == nil || !keywrap.WrappingKeyConfigured() {
		t.Fatalf("fixture: the short previous key built (%v)", buildErr)
	}
	store := testCanaryStore(t)
	runner := NewTestRunner(10, NewHub(), store)
	t.Cleanup(runner.beginShutdown)
	leadership := newExecutionLeadership(store, "unbuildable-key-controller")
	server := &Server{runner: runner, store: store, leadership: leadership}
	server.wrappingKey.configErr = buildErr
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.RunExecutionLeadership(ctx)
	}()
	time.Sleep(300 * time.Millisecond)
	if leadership.IsLeader() {
		t.Fatal("a controller whose wrapping key cannot be built took execution leadership")
	}
	check := server.metadataStoreReadiness(context.Background())
	if check.Status != readinessStatusNotReady || check.Details["reason"] != "wrapping_key_configuration_invalid" {
		t.Fatalf("readiness = %+v, want not ready for the key configuration", check)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunExecutionLeadership did not return after its context ended")
	}
	if details := wrappingKeyReadinessDetails(); details["previous_provider"] != "local" || details["previous_conflict"] != false {
		t.Fatalf("wrapping key details = %v, want the previous key named", details)
	}
}

// outageThenWrapper fails every key operation until healed, then behaves as
// the wrapped key.
type outageThenWrapper struct {
	keywrap.KeyWrapper
	healed func() bool
}

func (w outageThenWrapper) WrapKey(ctx context.Context, plaintext, aad []byte) (keywrap.WrappedKey, error) {
	if !w.healed() {
		return keywrap.WrappedKey{}, errors.New("key service unreachable")
	}
	return w.KeyWrapper.WrapKey(ctx, plaintext, aad)
}

func (w outageThenWrapper) UnwrapKey(ctx context.Context, wrapped keywrap.WrappedKey, aad []byte) ([]byte, error) {
	if !w.healed() {
		return nil, errors.New("key service unreachable")
	}
	return w.KeyWrapper.UnwrapKey(ctx, wrapped, aad)
}

// Key check L1: a requested REBIND stays in force until a check of the
// process actually completes; one that could not be made does not use it up.
func TestWrappingKeyRebindSurvivesAKeyServiceOutage(t *testing.T) {
	t.Setenv(wrappingKeyRebindEnvVar, "1")
	store := testCanaryStore(t)
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 1, "installed"), false); err != nil {
		t.Fatal(err)
	}
	healAt := time.Now().Add(1500 * time.Millisecond)
	replacement := outageThenWrapper{KeyWrapper: testWrappingKey(t, 2, "replacement"), healed: func() bool { return time.Now().After(healAt) }}
	runner := NewTestRunner(10, NewHub(), store, WithRunContinuityKeyWrapper(replacement))
	t.Cleanup(runner.beginShutdown)
	server := &Server{runner: runner, store: store}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if !server.awaitInstallationWrappingKey(ctx) {
		t.Fatal("the rebind requested for this start was used up by a check that could not be made")
	}
	if err := verifyInstallationWrappingKey(context.Background(), store, testWrappingKey(t, 2, "replacement"), false); err != nil {
		t.Fatalf("the replacement key was not recorded: %v", err)
	}
}
