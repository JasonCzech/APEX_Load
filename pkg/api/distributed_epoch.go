package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

const (
	// A controller may discover many generator pods at once. Keep epoch
	// maintenance bounded so a bad discovery result or an unreachable fleet
	// cannot create one long-lived dial goroutine per target on every renewal.
	maxGeneratorEpochKeeperWorkers   = 16
	maxGeneratorEpochKeeperTransit   = 2 * time.Second
	maxGeneratorEpochKeeperInterval  = 5 * time.Second
	generatorEpochKeeperRetryDelay   = 250 * time.Millisecond
	generatorEpochKeeperFollowerPoll = 100 * time.Millisecond
)

type executionEpochGeneratorClient interface {
	ClaimExecutionEpoch(context.Context, uint64, string, time.Duration) (generatorrpc.ExecutionEpochResult, error)
}

type testExecutionEpochGeneratorClient interface {
	ClaimTestExecutionEpoch(context.Context, string, uint64, string, time.Duration) (generatorrpc.ExecutionEpochResult, error)
}

type executionGenerationStopClient interface {
	StopTestAtGeneration(context.Context, string, bool, uint64) (generatorrpc.StopResult, error)
}

type executionGenerationMetricsClient interface {
	OpenMetricsStreamForGeneration(context.Context, uint64) (*generatorrpc.MetricsStream, error)
}

type executionGenerationSetupMetricsClient interface {
	OpenMetricsStreamWithSetupTimeoutForGeneration(context.Context, time.Duration, uint64) (*generatorrpc.MetricsStream, error)
}

type executionTestMetricsClient interface {
	OpenMetricsStreamForTestGeneration(context.Context, string, uint64) (*generatorrpc.MetricsStream, error)
}

type executionTestSetupMetricsClient interface {
	OpenMetricsStreamWithSetupTimeoutForTestGeneration(context.Context, time.Duration, string, uint64) (*generatorrpc.MetricsStream, error)
}

func (tr *TestRunner) generatorExecutionClaim() (uint64, string, time.Time, error) {
	if tr == nil || tr.leadership == nil {
		return 0, "", time.Time{}, nil
	}
	generation, leaseOwnerID, deadline, ok := tr.leadership.executionGeneratorClaim()
	if !ok || generation == 0 || leaseOwnerID == "" || deadline.IsZero() || !time.Now().Before(deadline) {
		return 0, "", time.Time{}, errNotExecutionLeader
	}
	return generation, leaseOwnerID, deadline, nil
}

func claimGeneratorExecutionEpoch(ctx context.Context, client generatorClient, generation uint64, leaseOwnerID string, leaseDeadline time.Time, maxTransit time.Duration) error {
	_, err := claimGeneratorExecutionEpochWithAdoptions(ctx, client, generation, leaseOwnerID, leaseDeadline, maxTransit, nil)
	return err
}

// adoptionEpochGeneratorClient is implemented by generator clients that can
// carry HA run adoptions inside a process-epoch claim.
type adoptionEpochGeneratorClient interface {
	ClaimExecutionEpochWithAdoptions(context.Context, uint64, string, time.Duration, []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error)
}

// claimGeneratorExecutionEpochWithAdoptions is claimGeneratorExecutionEpoch
// carrying run adoptions. With adoptions it requires an adoption-capable client
// and returns the generator's per-run outcomes; the lease-bounded transit and
// TTL rules are identical, so adoption can never extend load past the lease.
func claimGeneratorExecutionEpochWithAdoptions(ctx context.Context, client generatorClient, generation uint64, leaseOwnerID string, leaseDeadline time.Time, maxTransit time.Duration, adoptions []generatorrpc.RunAdoption) (generatorrpc.ExecutionEpochResult, error) {
	var result generatorrpc.ExecutionEpochResult
	err := func() error {
		if generation == 0 {
			return nil
		}
		if leaseOwnerID == "" {
			return fmt.Errorf("execution lease owner is unavailable")
		}
		if ctx == nil {
			return fmt.Errorf("execution claim context is required")
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("execution claim context: %w", err)
		}
		claiming, ok := client.(executionEpochGeneratorClient)
		if !ok {
			return fmt.Errorf("generator client does not support execution fencing")
		}
		adopting, adoptionCapable := client.(adoptionEpochGeneratorClient)
		if len(adoptions) > 0 && !adoptionCapable {
			return fmt.Errorf("generator client does not support run adoption")
		}
		if leaseDeadline.IsZero() {
			return fmt.Errorf("execution lease deadline is unavailable")
		}
		if maxTransit <= 0 {
			return fmt.Errorf("execution claim transit bound must be positive")
		}
		now := time.Now()
		remaining := leaseDeadline.Sub(now)
		if remaining < 3*time.Millisecond {
			return fmt.Errorf("execution lease has insufficient time remaining for a safe claim")
		}
		transitBudget := min(maxTransit, remaining/3)
		if parentDeadline, ok := ctx.Deadline(); ok {
			parentRemaining := time.Until(parentDeadline)
			if parentRemaining <= 0 {
				return fmt.Errorf("execution claim context: %w", context.DeadlineExceeded)
			}
			transitBudget = min(transitBudget, parentRemaining)
		}
		if transitBudget < time.Millisecond {
			return fmt.Errorf("execution claim has less than one millisecond of transit budget")
		}
		// The generator starts its relative TTL only when the request arrives. Remove
		// the entire maximum transit window so even a request delivered at its RPC
		// deadline cannot keep load alive past the controller's local lease deadline.
		safeTTL := remaining - transitBudget
		if safeTTL < time.Millisecond {
			return fmt.Errorf("execution lease has less than one millisecond of safe generator ttl")
		}
		claimCtx, cancel := context.WithTimeout(ctx, transitBudget)
		defer cancel()
		var err error
		if len(adoptions) > 0 {
			result, err = adopting.ClaimExecutionEpochWithAdoptions(claimCtx, generation, leaseOwnerID, safeTTL, adoptions)
		} else {
			result, err = claiming.ClaimExecutionEpoch(claimCtx, generation, leaseOwnerID, safeTTL)
		}
		if err != nil {
			return err
		}
		if err := claimCtx.Err(); err != nil {
			return fmt.Errorf("execution claim exceeded its transit bound: %w", err)
		}
		if !time.Now().Before(leaseDeadline) {
			return fmt.Errorf("execution lease expired while claiming generator")
		}
		if !result.Accepted || result.CurrentGeneration != generation {
			return &generatorExecutionEpochRejection{
				generation:        generation,
				currentGeneration: result.CurrentGeneration,
				message:           result.ErrorMessage,
			}
		}
		return nil
	}()
	return result, err
}

// generatorExecutionEpochRejection is a generator's negative acknowledgement of
// a process-scoped epoch claim. Generators answer these with an accepted-false
// ack rather than a gRPC status, so the reason survives only as free text.
// Keeping it structured lets call sites classify the cause without re-parsing a
// formatted error string; the rendered text is unchanged.
type generatorExecutionEpochRejection struct {
	generation        uint64
	currentGeneration uint64
	message           string
}

func (e *generatorExecutionEpochRejection) Error() string {
	return fmt.Sprintf("generator rejected execution generation %d (current %d): %s", e.generation, e.currentGeneration, e.message)
}

func claimGeneratorTestExecutionLease(ctx context.Context, client generatorClient, testID string, generation uint64, leaseOwnerID string, leaseDeadline time.Time, maxTransit time.Duration) error {
	if generation == 0 {
		return fmt.Errorf("assignment-scoped execution leases require a fenced execution generation")
	}
	if testID == "" {
		return fmt.Errorf("test id is required for assignment-scoped execution lease")
	}
	if leaseOwnerID == "" {
		return fmt.Errorf("execution lease owner is unavailable")
	}
	if ctx == nil {
		return fmt.Errorf("execution claim context is required")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("execution claim context: %w", err)
	}
	claiming, ok := client.(testExecutionEpochGeneratorClient)
	if !ok {
		return fmt.Errorf("generator client does not support assignment-scoped execution fencing")
	}
	if leaseDeadline.IsZero() || maxTransit <= 0 {
		return fmt.Errorf("execution lease deadline and transit bound are required")
	}
	remaining := time.Until(leaseDeadline)
	if remaining < 3*time.Millisecond {
		return fmt.Errorf("execution lease has insufficient time remaining for a safe assignment claim")
	}
	transitBudget := min(maxTransit, remaining/3)
	if parentDeadline, ok := ctx.Deadline(); ok {
		parentRemaining := time.Until(parentDeadline)
		if parentRemaining <= 0 {
			return fmt.Errorf("execution claim context: %w", context.DeadlineExceeded)
		}
		transitBudget = min(transitBudget, parentRemaining)
	}
	if transitBudget < time.Millisecond {
		return fmt.Errorf("assignment claim has less than one millisecond of transit budget")
	}
	safeTTL := remaining - transitBudget
	if safeTTL < time.Millisecond {
		return fmt.Errorf("execution lease has less than one millisecond of safe assignment ttl")
	}
	claimCtx, cancel := context.WithTimeout(ctx, transitBudget)
	defer cancel()
	result, err := claiming.ClaimTestExecutionEpoch(claimCtx, testID, generation, leaseOwnerID, safeTTL)
	if err != nil {
		return err
	}
	if err := claimCtx.Err(); err != nil {
		return fmt.Errorf("assignment claim exceeded its transit bound: %w", err)
	}
	if !time.Now().Before(leaseDeadline) {
		return fmt.Errorf("execution lease expired while claiming generator assignment")
	}
	if !result.Accepted || result.CurrentGeneration != generation {
		return fmt.Errorf("generator rejected test %s execution generation %d (current %d): %s", testID, generation, result.CurrentGeneration, result.ErrorMessage)
	}
	return nil
}

func stopGeneratorTest(ctx context.Context, client generatorClient, testID string, graceful bool, generation uint64) (generatorrpc.StopResult, error) {
	if generation == 0 {
		return client.StopTest(ctx, testID, graceful)
	}
	stopping, ok := client.(executionGenerationStopClient)
	if !ok {
		return generatorrpc.StopResult{}, fmt.Errorf("generator client does not support execution-fenced stop")
	}
	return stopping.StopTestAtGeneration(ctx, testID, graceful, generation)
}

// maintainGeneratorExecutionEpoch keeps the controller's durable execution
// generation live on every configured generator for the entire leadership
// epoch, including periods with no running tests. Generators deliberately
// refuse to revive an expired generation, so tying renewal only to a test run
// would make the next run fail after an idle period longer than the generator
// claim TTL.
//
// Connections are scoped to one leadership epoch and reused across renewal
// cycles. They are all closed synchronously on lease loss. Target snapshots are
// refreshed every cycle so DNS discovery and autoscaling changes are observed.
func (b *distributedExecutionBackend) maintainGeneratorExecutionEpoch(ctx context.Context, tr *TestRunner) {
	if b == nil || tr == nil || tr.leadership == nil {
		return
	}
	for {
		if !tr.holdsExecutionLeadership() {
			if !waitForGeneratorEpochKeeper(ctx, generatorEpochKeeperFollowerPoll) {
				return
			}
			continue
		}
		generation, leaseOwnerID, _, err := tr.generatorExecutionClaim()
		if err != nil {
			if !waitForGeneratorEpochKeeper(ctx, generatorEpochKeeperFollowerPoll) {
				return
			}
			continue
		}

		// Capture the leadership-epoch cancellation token, then verify the term
		// again. A loss between the first snapshot and operationContext must not
		// let a stale keeper start claiming generators.
		epochCtx, epochCancel := tr.executionOperationContext(ctx)
		confirmedGeneration, confirmedOwnerID, _, confirmErr := tr.generatorExecutionClaim()
		if confirmErr != nil || confirmedGeneration != generation || confirmedOwnerID != leaseOwnerID || epochCtx.Err() != nil {
			epochCancel()
			if ctx.Err() != nil {
				return
			}
			continue
		}

		// The first claim of a new generation fences every orphaned run it does
		// not adopt; let acquisition reconcile send the adoption claims first.
		tr.awaitRunAdoptionReconcile(epochCtx, generation)
		clients := tr.retainAdoptedEpochClients()
		b.maintainGeneratorExecutionTerm(epochCtx, tr, generation, leaseOwnerID, clients)
		closeGeneratorEpochKeeperClients(clients)
		epochCancel()
		if ctx.Err() != nil {
			return
		}
	}
}

func (b *distributedExecutionBackend) maintainGeneratorExecutionTerm(ctx context.Context, tr *TestRunner, generation uint64, leaseOwnerID string, clients map[string]generatorClient) {
	for {
		cycleStarted := time.Now()
		currentGeneration, currentOwnerID, leaseDeadline, err := tr.generatorExecutionClaim()
		if err != nil || currentGeneration != generation || currentOwnerID != leaseOwnerID || ctx.Err() != nil {
			return
		}

		tr.refreshGeneratorOwnershipFaults(ctx)
		targets := b.generatorEpochKeeperTargets()
		renewalErr := b.claimConfiguredGeneratorExecutionEpoch(ctx, clients, targets, generation, leaseOwnerID, leaseDeadline)
		b.recordGeneratorEpochPass(generation, leaseOwnerID, targets, clients, renewalErr)
		if renewalErr != nil && (tr.recoverExpiredGeneratorEpoch(ctx, generation, leaseOwnerID, renewalErr) || tr.recoverAheadGeneratorEpoch(ctx, generation, leaseOwnerID, renewalErr)) {
			return
		}
		remaining := time.Until(leaseDeadline)
		if remaining <= 0 {
			return
		}

		next := remaining / 3
		if renewalErr != nil {
			slog.Warn("generator execution epoch keeper renewal failed", "generation", generation, "error", renewalErr)
			next = remaining / 10
			if next > generatorEpochKeeperRetryDelay {
				next = generatorEpochKeeperRetryDelay
			}
		} else if next > maxGeneratorEpochKeeperInterval {
			next = maxGeneratorEpochKeeperInterval
		}
		// Slow/unreachable targets consumed part of this lease window. Measure
		// the next attempt from cycle start rather than response completion.
		next -= time.Since(cycleStarted)
		if next < time.Millisecond {
			next = time.Millisecond
		}
		if !waitForGeneratorEpochKeeper(ctx, next) {
			return
		}
	}
}

func (b *distributedExecutionBackend) generatorEpochKeeperTargets() []string {
	if b == nil {
		return nil
	}
	b.targetsMu.RLock()
	slotBound := b.slotTargetsBound
	boundSlot := b.boundSlot
	b.targetsMu.RUnlock()
	if b.executionSlot != nil {
		slot := b.executionSlot()
		if slot >= 1 && (!slotBound || boundSlot != slot) {
			return nil
		}
	}
	// Keep cordoned/draining targets process-fenced too. Run-scoped loss fences
	// are renewed independently and must never interrupt unrelated assignments.
	unique := make(map[string]struct{})
	for _, spec := range b.configuredTargetSpecs() {
		// A generator another live slot holds is not this slot's to claim:
		// claiming it would only be refused again (SO-55).
		if spec.Address != "" && !b.ownershipFaults.faulted(spec.Address) {
			unique[spec.Address] = struct{}{}
		}
	}
	targets := make([]string, 0, len(unique))
	for target := range unique {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	return targets
}

type generatorEpochKeeperJob struct {
	target string
	client generatorClient
}

type generatorEpochKeeperResult struct {
	target string
	client generatorClient
	err    error
}

// claimConfiguredGeneratorExecutionEpoch performs one bounded renewal pass.
// The clients map is owned by the caller and is updated only after every worker
// exits, which keeps target refresh and leadership-loss teardown race-free.
func (b *distributedExecutionBackend) claimConfiguredGeneratorExecutionEpoch(ctx context.Context, clients map[string]generatorClient, targets []string, generation uint64, leaseOwnerID string, leaseDeadline time.Time) error {
	configured := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		configured[target] = struct{}{}
	}
	for target, client := range clients {
		if _, ok := configured[target]; ok {
			continue
		}
		if client != nil {
			_ = client.Close()
		}
		delete(clients, target)
	}
	if len(targets) == 0 {
		return nil
	}

	cycleCtx, cycleCancel := context.WithDeadline(ctx, leaseDeadline)
	defer cycleCancel()
	jobs := make(chan generatorEpochKeeperJob)
	results := make(chan generatorEpochKeeperResult, len(targets))
	workerCount := min(maxGeneratorEpochKeeperWorkers, len(targets))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for job := range jobs {
				client := job.client
				var err error
				if client == nil {
					client, err = b.dialGeneratorEpochKeeperClient(cycleCtx, job.target, leaseDeadline)
				}
				if err == nil {
					err = claimGeneratorExecutionEpoch(cycleCtx, client, generation, leaseOwnerID, leaseDeadline, b.generatorEpochKeeperTransit())
				}
				results <- generatorEpochKeeperResult{target: job.target, client: client, err: err}
			}
		}()
	}

	queued := 0
enqueue:
	for _, target := range targets {
		if cycleCtx.Err() != nil {
			break
		}
		select {
		case jobs <- generatorEpochKeeperJob{target: target, client: clients[target]}:
			queued++
		case <-cycleCtx.Done():
			break enqueue
		}
	}
	close(jobs)
	workers.Wait()

	failures := make([]error, 0)
	for range queued {
		result := <-results
		if result.err != nil {
			if result.client != nil {
				_ = result.client.Close()
			}
			delete(clients, result.target)
			failures = append(failures, &generatorEpochTargetError{target: result.target, err: result.err})
			continue
		}
		clients[result.target] = result.client
	}
	if queued != len(targets) {
		failures = append(failures, fmt.Errorf("execution epoch renewal pass ended before all targets were queued: %w", cycleCtx.Err()))
	}
	return errors.Join(failures...)
}

func (b *distributedExecutionBackend) dialGeneratorEpochKeeperClient(ctx context.Context, target string, leaseDeadline time.Time) (generatorClient, error) {
	if b == nil || b.dial == nil {
		return nil, fmt.Errorf("generator dialer is unavailable")
	}
	remaining := time.Until(leaseDeadline)
	if remaining < 3*time.Millisecond {
		return nil, fmt.Errorf("execution lease has insufficient time remaining to dial generator")
	}
	dialBudget := min(b.generatorEpochKeeperTransit(), remaining/3)
	if dialBudget < time.Millisecond {
		return nil, fmt.Errorf("execution epoch dial has less than one millisecond of transit budget")
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialBudget)
	defer cancel()
	client, err := b.dial(dialCtx, target)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, fmt.Errorf("generator dial returned a nil client")
	}
	if err := dialCtx.Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("generator dial exceeded its transit bound: %w", err)
	}
	return client, nil
}

func (b *distributedExecutionBackend) generatorEpochKeeperTransit() time.Duration {
	if b == nil || b.timeout <= 0 {
		return maxGeneratorEpochKeeperTransit
	}
	return min(b.timeout, maxGeneratorEpochKeeperTransit)
}

func closeGeneratorEpochKeeperClients(clients map[string]generatorClient) {
	for target, client := range clients {
		if client != nil {
			_ = client.Close()
		}
		delete(clients, target)
	}
}

func waitForGeneratorEpochKeeper(ctx context.Context, delay time.Duration) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (b *distributedExecutionBackend) renewGeneratorExecutionEpoch(ctx context.Context, tr *TestRunner, test *ManagedTest, generation uint64) {
	if generation == 0 || tr == nil || test == nil {
		return
	}
	for {
		cycleStarted := time.Now()
		currentGeneration, leaseOwnerID, leaseDeadline, err := tr.generatorExecutionClaim()
		if err != nil || currentGeneration != generation {
			return
		}

		// Take a fresh snapshot every cycle. Generator-loss evacuation can add a
		// participant after the run starts; renewing only the startup map would
		// let that replacement's session expire underneath an otherwise-live run.
		tr.mu.RLock()
		if tr.tests[test.ID] != test || test.executionGeneration != generation || test.executionCtx == nil || test.executionCtx.Err() != nil {
			tr.mu.RUnlock()
			return
		}
		clients := cloneClientMap(test.remoteClientsByTarget)
		tr.mu.RUnlock()
		for target := range clients {
			if b.testExecutionLeaseFenced(test, target) {
				delete(clients, target)
			}
		}
		if len(clients) == 0 {
			// A single-target loss evacuation temporarily leaves no live topology
			// participant between source fencing and replacement commit. Keep the
			// run renewer alive so it can take over from the staged-lease keeper.
			if !waitForGeneratorEpochKeeper(ctx, generatorEpochKeeperFollowerPoll) {
				return
			}
			continue
		}

		remaining := time.Until(leaseDeadline)
		if remaining <= 0 {
			return
		}
		renewalErr := b.renewGeneratorTestExecutionClients(ctx, test.ID, clients, generation, leaseOwnerID, leaseDeadline)
		var next time.Duration
		if renewalErr != nil {
			slog.Warn("generator execution generation renewal failed", "test_id", test.ID, "generation", generation, "error", renewalErr)
			next = remaining / 10
			if next > 250*time.Millisecond {
				next = 250 * time.Millisecond
			}
		} else {
			next = remaining / 3
			if next > 5*time.Second {
				next = 5 * time.Second
			}
		}
		// Account for time already spent on the fanout so a slow renewal cycle
		// cannot postpone the next attempt past the controller's local deadline.
		next -= time.Since(cycleStarted)
		if next < 10*time.Millisecond {
			next = 10 * time.Millisecond
		}
		timer := time.NewTimer(next)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
	}
}

func (b *distributedExecutionBackend) renewGeneratorTestExecutionClients(ctx context.Context, testID string, clients map[string]generatorClient, generation uint64, leaseOwnerID string, leaseDeadline time.Time) error {
	if len(clients) == 0 {
		return nil
	}
	targets := make([]string, 0, len(clients))
	for target := range clients {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	jobs := make(chan string, len(targets))
	errCh := make(chan error, len(targets))
	for _, target := range targets {
		jobs <- target
	}
	close(jobs)
	workerCount := min(maxGeneratorEpochKeeperWorkers, len(targets))
	// Bound one saturated worker round to a fraction of the remaining lease.
	// Otherwise the first 16 unreachable targets can consume the entire safety
	// window and starve healthy targets later in deterministic order. Reserving
	// two thirds of the window also leaves room for a complete retry pass.
	rounds := (len(targets) + workerCount - 1) / workerCount
	remaining := time.Until(leaseDeadline)
	transit := b.generatorEpochKeeperTransit()
	if fairTransit := remaining / time.Duration(3*rounds); fairTransit < transit {
		transit = fairTransit
	}
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for target := range jobs {
				client := clients[target]
				if client == nil {
					errCh <- fmt.Errorf("renew generator %s execution generation: client is unavailable", target)
					continue
				}
				err := claimGeneratorTestExecutionLease(ctx, client, testID, generation, leaseOwnerID, leaseDeadline, transit)
				if err != nil {
					errCh <- fmt.Errorf("renew generator %s execution generation: %w", target, err)
					continue
				}
				errCh <- nil
			}
		}()
	}
	workers.Wait()
	failures := make([]error, 0)
	for range targets {
		if err := <-errCh; err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// claimGeneratorProcessExecutionEpochClients renews the process-scoped
// execution epoch (Service.executionExpiresAt) on an explicit client set.
//
// Staged clients are deliberately absent from test.remoteClientsByTarget until
// topology commit, so neither renewGeneratorExecutionEpoch nor
// renewGeneratorTestExecutionClients covers them, and both of those renew only
// the narrower assignment lease anyway. Without this the staged set depends
// entirely on the controller-lifetime fleet keeper
// (maintainGeneratorExecutionEpoch) happening to include the same target, and a
// lapsed process epoch does not merely reject the next assignment claim: the
// generator force-stops and deletes the staged assignment outright.
func (b *distributedExecutionBackend) claimGeneratorProcessExecutionEpochClients(ctx context.Context, clients map[string]generatorClient, generation uint64, leaseOwnerID string, leaseDeadline time.Time) error {
	if len(clients) == 0 {
		return nil
	}
	targets := make([]string, 0, len(clients))
	for target := range clients {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	jobs := make(chan string, len(targets))
	errCh := make(chan error, len(targets))
	for _, target := range targets {
		jobs <- target
	}
	close(jobs)
	workerCount := min(maxGeneratorEpochKeeperWorkers, len(targets))
	// Same fairness bound as renewGeneratorTestExecutionClients: one saturated
	// worker round may not consume the whole remaining lease window, or the first
	// unreachable targets would starve healthy ones later in deterministic order.
	rounds := (len(targets) + workerCount - 1) / workerCount
	transit := b.generatorEpochKeeperTransit()
	if fairTransit := time.Until(leaseDeadline) / time.Duration(3*rounds); fairTransit < transit {
		transit = fairTransit
	}
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for target := range jobs {
				client := clients[target]
				if client == nil {
					errCh <- fmt.Errorf("renew generator %s process execution epoch: client is unavailable", target)
					continue
				}
				if err := claimGeneratorExecutionEpoch(ctx, client, generation, leaseOwnerID, leaseDeadline, transit); err != nil {
					errCh <- fmt.Errorf("renew generator %s process execution epoch: %w", target, err)
					continue
				}
				errCh <- nil
			}
		}()
	}
	workers.Wait()
	failures := make([]error, 0)
	for range targets {
		if err := <-errCh; err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// anyErrorInTree reports whether match holds for any single error in err's tree,
// walking %w wrapping and errors.Join branches in the same order errors.As does
// but without stopping at the first candidate.
//
// errors.As is the wrong primitive for these classifiers. It stops at the first
// error assignable to the target type, and the callers below then have to look
// *past* the type — at a rejection's free-text message, or at a status code and
// message — so a non-matching error of the very same shape masks a matching one
// behind it. Generators report "fenced by a higher generation", "a different
// controller holds the lease" and "this generation's session lapsed" with the
// identical boxed type (see claimGeneratorExecutionEpoch and
// executionEpochClaimReject), and the fan-out helpers in this file join their
// per-target failures in worker completion order, so which one errors.As reached
// first was a coin flip on identical fleet state.
func anyErrorInTree(err error, match func(error) bool) bool {
	for err != nil {
		if match(err) {
			return true
		}
		switch unwrappable := err.(type) {
		case interface{ Unwrap() error }:
			err = unwrappable.Unwrap()
		case interface{ Unwrap() []error }:
			for _, branch := range unwrappable.Unwrap() {
				if anyErrorInTree(branch, match) {
					return true
				}
			}
			return false
		default:
			return false
		}
	}
	return false
}

// generatorProcessExecutionEpochExpired reports whether any error in the tree is
// a process-scoped epoch claim the generator rejected because its session for
// that same generation had already lapsed. planClaimLocked never revives a
// lapsed generation in place, so this is the shape a "nobody renewed this
// generator's process epoch" fault takes on the claim path — the assignment path
// reports the identical generator state as generatorExecutionEpochSessionExpired
// instead. The tree is walked exhaustively, so this survives both the per-target
// fan-out wrappers in claimGeneratorProcessExecutionEpochClients and a joined
// sibling rejection of a different kind that happens to sort ahead of it.
func generatorProcessExecutionEpochExpired(err error) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		rejection, ok := candidate.(*generatorExecutionEpochRejection)
		return ok && rejection.message == generatorrpc.ExecutionGenerationExpiredMessage
	})
}

// generatorExecutionEpochSessionExpired reports whether any error in the tree is
// a generator rejection caused by a lapsed process-scoped execution epoch, as
// opposed to a generation mismatch or a fenced assignment. The tree is walked
// exhaustively, so this survives both the per-target fan-out wrappers in
// renewGeneratorTestExecutionClients and a joined sibling status of a different
// kind that happens to sort ahead of it.
//
// This is the *mutation* shape of a lapsed epoch. A caller that re-claims the
// process epoch first will see generatorProcessExecutionEpochExpired for the
// same underlying state, because a claim is rejected before any mutation is
// attempted.
func generatorExecutionEpochSessionExpired(err error) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		grpcErr, ok := candidate.(interface{ GRPCStatus() *grpcStatus.Status })
		if !ok {
			return false
		}
		state := grpcErr.GRPCStatus()
		return state.Code() == codes.FailedPrecondition && state.Message() == generatorrpc.ExecutionGenerationSessionExpiredMessage
	})
}

// A Stop RPC rejected for a lapsed epoch or the wrong run identity cannot
// succeed when retried with the same generation and token. These refusals are
// not stop proof.
func generatorStopIdentityUnusable(err error) bool {
	return anyErrorInTree(err, func(candidate error) bool {
		grpcErr, ok := candidate.(interface{ GRPCStatus() *grpcStatus.Status })
		if !ok {
			return false
		}
		state := grpcErr.GRPCStatus()
		if state.Code() != codes.FailedPrecondition {
			return false
		}
		message := state.Message()
		switch message {
		case generatorrpc.ExecutionGenerationSessionExpiredMessage,
			"run supervision token does not match the stopping assignment",
			"run supervision token does not match the terminal assignment",
			"run supervision token is required for the stopping assignment",
			"run supervision token is required for the terminal assignment",
			"run supervision is required",
			"run supervision token does not match the assignment":
			return true
		}
		return strings.HasPrefix(message, "execution generation ") &&
			strings.Contains(message, " is not active; current generation is ")
	})
}

func (b *distributedExecutionBackend) handoffStagedGeneratorTestExecutionLeaseKeeper(ctx context.Context, tr *TestRunner, test *ManagedTest, generation uint64, stopStaged context.CancelFunc) {
	// Publish the successor goroutine before cancelling the setup owner. The
	// already-established lease remains valid during scheduling, while this
	// ordering prevents either an ownership gap or two long-lived renewal loops.
	go b.renewGeneratorExecutionEpoch(ctx, tr, test, generation)
	if stopStaged != nil {
		stopStaged()
	}
}

// maintainStagedGeneratorTestExecutionLeases keeps initial or evacuation
// assignments fenced while they remain intentionally absent from the live
// topology. The normal per-run renewal loop takes over after topology commit.
//
// Both scopes are renewed here. The assignment lease is clamped to, and
// rejected by, the generator's process epoch, and a staged target is in no
// other renewal set until commit publishes it, so renewing only the assignment
// lease would silently delegate the staged epoch's liveness to the
// controller-lifetime fleet keeper. The generator-loss evacuation fence makes
// that fatal rather than merely racy: see waitForLostGeneratorEpochFence.
func (b *distributedExecutionBackend) maintainStagedGeneratorTestExecutionLeases(ctx context.Context, tr *TestRunner, test *ManagedTest, generation uint64, clients map[string]generatorClient) {
	if test == nil {
		return
	}
	if len(clients) == 0 {
		return
	}
	for {
		cycleStarted := time.Now()
		currentGeneration, leaseOwnerID, leaseDeadline, err := tr.generatorExecutionClaim()
		if err != nil || currentGeneration != generation || ctx.Err() != nil {
			return
		}
		currentClients := make(map[string]generatorClient, len(clients))
		for target, client := range clients {
			if !b.testExecutionLeaseFenced(test, target) {
				currentClients[target] = client
			}
		}
		if len(currentClients) == 0 {
			return
		}
		// Process epoch first: the assignment claim is both rejected and clamped
		// against it, so renewing in the other order would leave the assignment
		// lease pinned to a deadline that is about to lapse.
		epochErr := b.claimGeneratorProcessExecutionEpochClients(ctx, currentClients, generation, leaseOwnerID, leaseDeadline)
		renewalErr := errors.Join(epochErr, b.renewGeneratorTestExecutionClients(ctx, test.ID, currentClients, generation, leaseOwnerID, leaseDeadline))
		// Cancellation is the normal handoff/teardown path, not a renewal fault.
		if renewalErr != nil && ctx.Err() == nil {
			slog.Warn("staged generator execution lease renewal failed", "test_id", test.ID, "generation", generation, "error", renewalErr)
		}
		remaining := time.Until(leaseDeadline)
		if remaining <= 0 {
			return
		}
		next := remaining / 3
		if renewalErr != nil {
			next = min(remaining/10, generatorEpochKeeperRetryDelay)
		} else if next > maxGeneratorEpochKeeperInterval {
			next = maxGeneratorEpochKeeperInterval
		}
		next -= time.Since(cycleStarted)
		if next < time.Millisecond {
			next = time.Millisecond
		}
		if !waitForGeneratorEpochKeeper(ctx, next) {
			return
		}
	}
}
