package api

// distributed_stream.go — split from distributed_execution_backend.go (same package, behavior-preserving).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	grpcCodes "google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

func distributedMonitoringArtifacts(tr *TestRunner, test *ManagedTest) *runArtifacts {
	if tr == nil || test == nil {
		return nil
	}
	elasticEnabled := tr.testUsesElasticTraceEvidence(test)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	current := tr.tests[test.ID]
	if current == nil {
		return nil
	}
	// Omitted bindings may inherit a scenario selection. Admission only creates
	// the bounded trace buffer; startMonitoring checks the frozen durable jobs
	// outside this lock before activating a native Dynatrace worker.
	nativeSelection := runMonitoringEnabled(current.ProjectID) &&
		(current.MonitorBindings != nil && len(current.MonitorBindings.Sources) > 0 ||
			current.MonitorBindings == nil && current.ScenarioID != "")
	if current.ELKCapture == nil && current.DynatraceCapture == nil && !nativeSelection && !elasticEnabled {
		return nil
	}
	artifacts := current.elkArtifacts
	if artifacts == nil {
		artifacts = current.dynatraceArtifacts
	}
	if artifacts == nil {
		artifacts = &runArtifacts{runner: tr, test: current, elasticTraceEnabled: elasticEnabled}
	}
	current.elkArtifacts = artifacts
	current.dynatraceArtifacts = artifacts
	return artifacts
}

type distributedPreparationRollback struct {
	goalControl             *goalControllerState
	browserClockTracker     *browserClockTracker
	controlGeneration       uint64
	remoteActivated         bool
	remoteActivationPending bool
	lifecycleCtx            context.Context
	lifecycleCancel         context.CancelFunc
}

func (rt *distributedTestRuntime) resetForPreparation(
	firstTarget string,
	clientsByTarget map[string]generatorClient,
	streamsByTarget map[string]*generatorrpc.MetricsStream,
	groupShards map[string][]GeneratorShardSummary,
	lifecycleCtx context.Context,
	lifecycleCancel context.CancelFunc,
) {
	rt.remoteTarget = firstTarget
	rt.remoteClient = clientsByTarget[firstTarget]
	rt.remoteMetricsStream = streamsByTarget[firstTarget]
	rt.remoteGroupTargets = primaryTargetsFromShards(groupShards)
	rt.remoteGroupShards = cloneGroupShardMap(groupShards)
	rt.remoteRetiredGroups = nil
	rt.remoteRetiredGroupTargets = nil
	rt.remoteDevicesOpened = nil
	rt.remoteDeviceErrors = nil
	rt.remoteClientsByTarget = cloneClientMap(clientsByTarget)
	clearDistributedThroughputCapStateLocked(rt)
	rt.remoteArchiveClientsByTarget = nil
	rt.remoteMetricsStreamsByTarget = cloneMetricsStreamMap(streamsByTarget)
	rt.remoteMetricsBatchesByTarget = make(map[string]generatorrpc.MetricsBatch)
	rt.remoteDevicePendingByTarget = nil
	rt.remoteTransactionResponseTimeSLA = nil
	rt.remoteTransactionResponseTimeSLALegacyByTarget = nil
	rt.remoteTargetStates = make(map[string]string)
	rt.remoteFinalizing = false
	rt.remoteLifecycleCtx = lifecycleCtx
	rt.remoteLifecycleCancel = lifecycleCancel
	rt.remoteStopFinalizerRunning = false
	rt.remoteWorkloadCompleted = false
	resetRemoteLoadEndedLocked(rt)
	rt.remoteMetricsLastPublishedAt = time.Time{}
	rt.remoteMetricsFlushScheduled = false
	rt.remoteMetricsAcceptedRevision = 0
	rt.remoteMetricsPublishedRevision = 0
	rt.remoteMetricsStoredRevisionByTarget = nil
	rt.remoteMetricsGateRevision = 0
	rt.remoteMetricsPublishGate = make(chan struct{}, 1)
	rt.remoteMetricsPublishGate <- struct{}{}
	rt.remoteGoalAcceptedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
	rt.remoteGoalPublishedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
	rt.remoteGoalUpdateRunning = false
	rt.remoteGoalUpdateRevision = 0
	rt.remoteActivated = false
	rt.remoteActivationPending = true
	rt.remoteControlGeneration++
	if rt.remoteClient == nil && len(clientsByTarget) == 1 {
		for target, client := range clientsByTarget {
			rt.remoteTarget = target
			rt.remoteClient = client
			rt.remoteMetricsStream = streamsByTarget[target]
			break
		}
	}
}

func (rt *distributedTestRuntime) restorePreparation(r distributedPreparationRollback) {
	rt.remoteTarget = ""
	rt.remoteClient = nil
	rt.remoteMetricsStream = nil
	rt.remoteGroupTargets = nil
	rt.remoteGroupShards = nil
	rt.remoteRetiredGroups = nil
	rt.remoteRetiredGroupTargets = nil
	rt.remoteDevicesOpened = nil
	rt.remoteDeviceErrors = nil
	rt.remoteClientsByTarget = nil
	clearDistributedThroughputCapStateLocked(rt)
	rt.remoteArchiveClientsByTarget = nil
	rt.remoteMetricsStreamsByTarget = nil
	rt.remoteMetricsBatchesByTarget = nil
	rt.remoteDevicePendingByTarget = nil
	rt.remoteTransactionResponseTimeSLA = nil
	rt.remoteTransactionResponseTimeSLALegacyByTarget = nil
	rt.remoteTargetStates = nil
	rt.remoteFinalizing = false
	rt.remoteLifecycleCtx = r.lifecycleCtx
	rt.remoteLifecycleCancel = r.lifecycleCancel
	rt.remoteStopFinalizerRunning = false
	rt.remoteWorkloadCompleted = false
	resetRemoteLoadEndedLocked(rt)
	rt.remoteMetricsLastPublishedAt = time.Time{}
	rt.remoteMetricsFlushScheduled = false
	rt.remoteMetricsAcceptedRevision = 0
	rt.remoteMetricsPublishedRevision = 0
	rt.remoteMetricsStoredRevisionByTarget = nil
	rt.remoteMetricsGateRevision = 0
	rt.remoteMetricsPublishGate = nil
	rt.remoteGoalAcceptedErrorWindows = nil
	rt.remoteGoalPublishedErrorWindows = nil
	rt.remoteGoalUpdateRunning = false
	rt.remoteGoalUpdateRevision = 0
	rt.remoteActivated = r.remoteActivated
	rt.remoteActivationPending = r.remoteActivationPending
	rt.remoteControlGeneration = r.controlGeneration
}

func (test *ManagedTest) prepareDistributedRuntimeState(
	backend testExecutionBackend,
	firstTarget string,
	clientsByTarget map[string]generatorClient,
	streamsByTarget map[string]*generatorrpc.MetricsStream,
	groupShards map[string][]GeneratorShardSummary,
	lifecycleCtx context.Context,
	lifecycleCancel context.CancelFunc,
	now time.Time,
) distributedPreparationRollback {
	rollback := distributedPreparationRollback{
		goalControl:             test.goalControl,
		browserClockTracker:     test.browserClockTracker,
		controlGeneration:       test.remoteControlGeneration,
		remoteActivated:         test.remoteActivated,
		remoteActivationPending: test.remoteActivationPending,
		lifecycleCtx:            test.remoteLifecycleCtx,
		lifecycleCancel:         test.remoteLifecycleCancel,
	}
	test.multiEngine = nil
	test.executionBackend = backend
	test.GeneratorShards = flattenGroupShards(groupShards)
	test.initBrowserClockTracker()
	test.distributedTestRuntime.resetForPreparation(
		firstTarget,
		clientsByTarget,
		streamsByTarget,
		groupShards,
		lifecycleCtx,
		lifecycleCancel,
	)
	// Coverage requires each generator from its assignment.
	for target := range clientsByTarget {
		telemetrySourceLedgerLocked(test).assign(target, now)
	}
	// Goal-oriented distributed runs evaluate the goal controller from the
	// per-target consumeMetrics goroutines (applyRemoteMetricsBatch). Initialize
	// the controller state here, mirroring the local path (startManagedTestRun),
	// so the first scale decision does not dereference a nil pointer and crash
	// the controller.
	if test.goalControl == nil {
		test.goalControl = &goalControllerState{}
	}
	test.StartedAt = &now
	test.EndedAt = nil
	test.Status = "RUNNING"
	test.PendingSince = nil
	test.PendingReason = ""
	test.QueuePosition = 0
	test.Error = ""
	test.jointHeldFromStart = true
	return rollback
}

func (r distributedPreparationRollback) restore(test *ManagedTest) {
	test.multiEngine = nil
	test.executionBackend = nil
	test.browserClockTracker = r.browserClockTracker
	test.GeneratorShards = nil
	test.distributedTestRuntime.restorePreparation(r)
	test.goalControl = r.goalControl
	// Preparation is undone: so is the record that calibration finished.
	test.goalCalibrationSpent = false
	test.StartedAt = nil
	test.EndedAt = nil
	test.Status = "INITIALIZING"
	test.jointHeldFromStart = false
}

func (b *distributedExecutionBackend) startDistributedTestRun(tr *TestRunner, test *ManagedTest, groupShards map[string][]GeneratorShardSummary, clientsByTarget map[string]generatorClient, streamsByTarget map[string]*generatorrpc.MetricsStream) (bool, error) {
	started, activate, err := b.prepareDistributedTestRun(tr, test, groupShards, clientsByTarget, streamsByTarget)
	if err != nil || !started {
		return started, err
	}
	activate()
	return true, nil
}

// prepareDistributedTestRun durably commits the controller-side RUNNING state
// but deliberately does not start metrics consumers or stage schedules. The
// distributed backend uses the returned activation only after every generator
// acknowledges CommitWork, closing the assignment/startup race without exposing
// a half-committed run to controller schedulers.
func (b *distributedExecutionBackend) prepareDistributedTestRun(tr *TestRunner, test *ManagedTest, groupShards map[string][]GeneratorShardSummary, clientsByTarget map[string]generatorClient, streamsByTarget map[string]*generatorrpc.MetricsStream, scheduledStart ...time.Time) (bool, func(), error) {
	now := time.Now()
	if len(scheduledStart) > 0 && scheduledStart[0].After(now) {
		now = scheduledStart[0]
	}
	lifecycleCtx, lifecycleCancel := tr.executionOperationContext(context.Background())
	return b.prepareDistributedTestRunWithLifecycle(tr, test, groupShards, clientsByTarget, streamsByTarget, lifecycleCtx, lifecycleCancel, now)
}

// prepareDistributedTestRunWithLifecycle installs the same lifecycle context
// that owns the metrics streams. The run execution context is canceled as soon
// as a graceful stop is accepted, while this context intentionally remains live
// until terminal metrics are consumed (or leadership/shutdown fences it).
func (b *distributedExecutionBackend) prepareDistributedTestRunWithLifecycle(tr *TestRunner, test *ManagedTest, groupShards map[string][]GeneratorShardSummary, clientsByTarget map[string]generatorClient, streamsByTarget map[string]*generatorrpc.MetricsStream, lifecycleCtx context.Context, lifecycleCancel context.CancelFunc, now time.Time) (bool, func(), error) {
	now = atMicrosecond(now)
	if lifecycleCtx == nil {
		lifecycleCtx = context.Background()
	}
	if lifecycleCancel == nil {
		lifecycleCtx, lifecycleCancel = context.WithCancel(lifecycleCtx)
	}
	orderedTargets := orderedGeneratorTargets(clientsByTarget, b.configuredTargets())
	firstTarget := ""
	if len(orderedTargets) > 0 {
		firstTarget = orderedTargets[0]
	}

	tr.mu.Lock()
	ctx := test.executionCtx
	if tr.shuttingDown || tr.tests[test.ID] != test || test.Status != "INITIALIZING" || ctx == nil || ctx.Err() != nil || lifecycleCtx.Err() != nil || !tr.isExecutionLeader() {
		tr.mu.Unlock()
		lifecycleCancel()
		return false, nil, nil //nolint:nilerr // a run cancelled, replaced or fenced before preparation reports not prepared, not a failure
	}
	rollback := test.prepareDistributedRuntimeState(
		b,
		firstTarget,
		clientsByTarget,
		streamsByTarget,
		groupShards,
		lifecycleCtx,
		lifecycleCancel,
		now,
	)
	if err := tr.saveManagedTestRecord(test); err != nil {
		// No metrics consumer has been launched yet. Restore the durable startup
		// state and detach every remote handle so the caller can stop/close the
		// accepted work before failTestBeforeRun persists FAILED.
		rollback.restore(test)
		tr.mu.Unlock()
		lifecycleCancel()
		return false, nil, fmt.Errorf("persist distributed RUNNING transition: %w", err)
	}
	tr.mu.Unlock()

	var activateOnce sync.Once
	activate := func() {
		activateOnce.Do(func() {
			tr.mu.Lock()
			// Stop is deliberately allowed while CommitWork is in flight. If it
			// won the race, do not resurrect metrics/stage activity after the
			// final commit acknowledgement arrives.
			if tr.tests[test.ID] != test || test.Status != "RUNNING" || test.remoteFinalizing {
				tr.mu.Unlock()
				return
			}
			test.remoteActivated = true
			test.remoteActivationPending = false
			eventSnapshot := cloneManagedTestFieldsLocked(test)
			snapshotTime := time.Now()
			if test.StartedAt != nil {
				snapshotTime = *test.StartedAt
			}
			snapshot := buildRunLiveStateSnapshotLocked(test, snapshotTime)
			tr.mu.Unlock()
			tr.cacheRunSnapshot(snapshot)
			tr.broadcastEvent("test_started", eventSnapshot)
			orderedTargets := orderedMetricsTargets(streamsByTarget, b.configuredTargets())
			tr.startLiveBrowserIntelligence(test, orderedTargets)
			for _, target := range orderedTargets {
				go b.consumeMetrics(lifecycleCtx, tr, test, target, streamsByTarget[target])
			}
			preBaseline, _ := testexec.ResourceBaselineWindows(test.ResourceBaseline)
			preBaseline += testexec.StartDelayWindow(test.StartDelay)
			go tr.startDistributedStageSchedulesAfterBaseline(ctx, test, preBaseline)
		})
	}
	return true, activate, nil
}

func persistFreshDistributedScheduledStart(tr *TestRunner, test *ManagedTest, rpcTimeout time.Duration) (time.Time, error) {
	return persistFreshDistributedScheduledStartWithMaxLead(tr, test, rpcTimeout, coordinatedStartLeadBound)
}

func persistFreshDistributedScheduledStartWithMaxLead(tr *TestRunner, test *ManagedTest, rpcTimeout, maxAllowedLead time.Duration) (time.Time, error) {
	if tr == nil || test == nil {
		return time.Time{}, fmt.Errorf("coordinated start is unavailable")
	}
	ackWindow := distributedCommitAckTimeout(rpcTimeout)
	baseLead := distributedCommitStartLead(rpcTimeout)
	maxLead := max(baseLead, maxAllowedLead)
	const maxBarrierPersistenceAttempts = 4
	var lastSaveElapsed time.Duration
	for attempt := 1; attempt <= maxBarrierPersistenceAttempts; attempt++ {
		lead := baseLead
		if attempt > 1 {
			extra := max(lastSaveElapsed*2, time.Duration(attempt-1)*time.Second)
			lead = min(baseLead+extra, maxLead)
		}
		attemptBegan := time.Now()
		startAt := atMicrosecond(attemptBegan.Add(lead))
		tr.mu.Lock()
		if tr.tests[test.ID] != test || test.Status != "RUNNING" || test.remoteFinalizing || test.executionCtx == nil || test.executionCtx.Err() != nil {
			tr.mu.Unlock()
			return time.Time{}, fmt.Errorf("test is no longer awaiting coordinated activation")
		}
		coordinated := startAt
		test.StartedAt = &coordinated
		err := tr.saveManagedTestRecord(test)
		tr.mu.Unlock()
		if err != nil {
			return time.Time{}, err
		}
		lastSaveElapsed = time.Since(attemptBegan)
		// Leave a small dispatch margin beyond the complete ACK deadline. If a
		// slow save consumed it, persist a new exact barrier before fanout.
		if time.Until(startAt) > ackWindow+250*time.Millisecond {
			return startAt, nil
		}
	}
	return time.Time{}, fmt.Errorf("coordinated start persistence repeatedly consumed the commit safety window")
}

func (tr *TestRunner) startDistributedStageSchedulesAfterBaseline(ctx context.Context, test *ManagedTest, preBaseline time.Duration) {
	if test == nil {
		return
	}
	// StartedAt is a coordinated future barrier. A zero-baseline schedule still
	// waits for that epoch so its first hold/ramp cannot run before load starts.
	if !tr.waitTestActiveRuntime(ctx, test.ID, preBaseline) {
		return
	}
	if !tr.waitTestRunning(ctx, test.ID) {
		return
	}
	tr.startStageSchedules(ctx, test, nil)
	tr.startTrafficProfileSchedules(ctx, test, nil)
}

// waitTestActiveRuntime waits until the run has consumed required active time
// since its coordinated StartedAt. Unlike a delay started after CommitWork ACKs,
// this remains correct when activation is late, and it freezes across pauses.
func (tr *TestRunner) waitTestActiveRuntime(ctx context.Context, testID string, required time.Duration) bool {
	poll := executionClockPollInterval
	if required > 0 {
		poll = min(required, executionClockPollInterval)
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		tr.mu.RLock()
		test := tr.tests[testID]
		status := ""
		active := time.Duration(0)
		if test != nil {
			status = test.Status
			active = testActiveRuntimeLocked(test, time.Now().UTC())
		}
		tr.mu.RUnlock()
		if test == nil || isTerminalTestStatus(status) || status == "STOPPING" {
			return false
		}
		if active >= required {
			return status == "RUNNING" || tr.waitTestRunning(ctx, testID)
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// snapshotRemoteClients copies, under tr.mu, the fields clientForTest reads.
func (b *distributedExecutionBackend) snapshotRemoteClients(tr *TestRunner, test *ManagedTest) (map[string]generatorClient, generatorClient, string) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return cloneClientMap(test.remoteClientsByTarget), test.remoteClient, test.remoteTarget
}

// clientFromSnapshot mirrors clientForTest on a lock-free snapshot; dials unlocked.
func (b *distributedExecutionBackend) clientFromSnapshot(clientsByTarget map[string]generatorClient, single generatorClient, target string) (generatorClient, error) {
	if len(clientsByTarget) == 1 {
		for _, client := range clientsByTarget {
			return client, nil
		}
	}
	if single != nil {
		return single, nil
	}
	if target == "" {
		return nil, errDistributedGeneratorTargetUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
	defer cancel()
	client, err := b.dial(ctx, target)
	if err != nil {
		return nil, fmt.Errorf("connect generator: %w", err)
	}
	return client, nil
}

// clientsFromSnapshot mirrors clientsForTest on a lock-free snapshot.
func (b *distributedExecutionBackend) clientsFromSnapshot(clientsByTarget map[string]generatorClient, single generatorClient, target string) (map[string]generatorClient, error) {
	if len(clientsByTarget) > 0 {
		return clientsByTarget, nil
	}
	client, err := b.clientFromSnapshot(clientsByTarget, single, target)
	if err != nil {
		return nil, err
	}
	return map[string]generatorClient{target: client}, nil
}

// resolveClientsLocked is snapshotRemoteClients + clientsFromSnapshot — the lock-safe
// replacement for clientsForTest(test).
func (b *distributedExecutionBackend) resolveClientsLocked(tr *TestRunner, test *ManagedTest) (map[string]generatorClient, error) {
	clientsByTarget, single, target := b.snapshotRemoteClients(tr, test)
	return b.clientsFromSnapshot(clientsByTarget, single, target)
}

// groupClientFromSnapshot mirrors clientForGroup on a lock-free snapshot.
func (b *distributedExecutionBackend) groupClientFromSnapshot(groupTarget string, groupTargetOK bool, clientsByTarget map[string]generatorClient, single generatorClient, target string) (generatorClient, error) {
	if groupTargetOK {
		if client := clientsByTarget[groupTarget]; client != nil {
			return client, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
		defer cancel()
		client, err := b.dial(ctx, groupTarget)
		if err != nil {
			return nil, fmt.Errorf("connect generator: %w", err)
		}
		return client, nil
	}
	return b.clientFromSnapshot(clientsByTarget, single, target)
}

// snapshotMetricsStreams mirrors metricsStreamsForTest but reads under tr.mu.
func (b *distributedExecutionBackend) snapshotMetricsStreams(tr *TestRunner, test *ManagedTest) map[string]*generatorrpc.MetricsStream {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if len(test.remoteMetricsStreamsByTarget) > 0 {
		return cloneMetricsStreamMap(test.remoteMetricsStreamsByTarget)
	}
	if test.remoteMetricsStream == nil || test.remoteTarget == "" {
		return nil
	}
	return map[string]*generatorrpc.MetricsStream{test.remoteTarget: test.remoteMetricsStream}
}

func (b *distributedExecutionBackend) rollbackShardVUsers(_ context.Context, testID string, executionGeneration uint64, groupName string, clients map[string]generatorClient, attempted []GeneratorShardSummary, previousByTarget map[string]int, runSupervisionToken []byte) error {
	rollbackErrs := make([]error, 0)
	for _, shard := range attempted {
		client := clients[shard.Target]
		if client == nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("selected generator %q is not connected", shard.Target))
			continue
		}
		if err := b.rollbackSingleShardVUsers(testID, executionGeneration, groupName, client, previousByTarget[shard.Target], runSupervisionToken); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("adjust rollback on %s: %w", shard.Target, err))
		}
	}
	return errors.Join(rollbackErrs...)
}

// rollbackSingleShardVUsers retries an idempotent absolute-target adjustment.
// It deliberately uses fresh bounded contexts: the forward request's context
// may have expired after the generator applied it but before returning its ACK.
func (b *distributedExecutionBackend) rollbackSingleShardVUsers(testID string, executionGeneration uint64, groupName string, client generatorClient, previousVUsers int, runSupervisionToken []byte) error {
	if previousVUsers < 0 || previousVUsers > maxManagedTestVUsers {
		return fmt.Errorf("rollback VUser count must be between 0 and %d", maxManagedTestVUsers)
	}
	var rollbackErr error
	for attempt := 0; attempt < durableTransitionAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
		adjustment, err := client.AdjustVUsers(ctx, generatorrpc.VUserAdjustment{
			TestID:              testID,
			ExecutionGeneration: executionGeneration,
			GroupName:           groupName,
			TargetVUsers:        int32(previousVUsers),
			RunSupervisionToken: runSupervisionToken,
		})
		cancel()
		if err == nil && adjustment.Accepted && int(adjustment.CurrentVUsers) == previousVUsers {
			return nil
		}
		if isDistributedGroupCompletedError(err) || isDistributedAssignmentGoneError(err) {
			return nil
		}
		if err != nil {
			rollbackErr = err
		} else if !adjustment.Accepted {
			rollbackErr = fmt.Errorf("generator did not accept rollback for %s", testID)
		} else {
			rollbackErr = fmt.Errorf("generator reported %d VUsers after rollback, want %d", adjustment.CurrentVUsers, previousVUsers)
		}
		if attempt+1 < durableTransitionAttempts {
			time.Sleep(durableTransitionRetryDelay)
		}
	}
	return rollbackErr
}

func testGroupCurrentShardVUsers(test *ManagedTest, groupName string) int {
	vusers, _ := testGroupVUsers(test, groupName)
	return vusers
}

func (b *distributedExecutionBackend) closeRemoteResources(tr *TestRunner, test *ManagedTest) {
	unlockControl := tr.lockDistributedTopologyControl(test.ID)
	defer unlockControl()
	// Snapshot the streams/clients and clear the fields under the lock, then do
	// the blocking gRPC closes outside the lock (they must not be held under mu).
	tr.mu.Lock()
	streamsByTarget := test.remoteMetricsStreamsByTarget
	singleStream := test.remoteMetricsStream
	clientsByTarget := test.remoteClientsByTarget
	archiveClientsByTarget := test.remoteArchiveClientsByTarget
	singleClient := test.remoteClient
	lifecycleCancel := test.remoteLifecycleCancel
	runSupervisionKeeper := detachRunSupervisionKeeperLocked(test)
	test.remoteMetricsStream = nil
	test.remoteMetricsStreamsByTarget = nil
	test.remoteClient = nil
	test.remoteClientsByTarget = nil
	test.remoteArchiveClientsByTarget = nil
	test.remoteGroupTargets = nil
	test.remoteGroupShards = nil
	test.remoteMetricsBatchesByTarget = nil
	test.remoteDevicePendingByTarget = nil
	clearDistributedThroughputCapStateLocked(&test.distributedTestRuntime)
	test.remoteTransactionResponseTimeSLA = nil
	test.remoteTransactionResponseTimeSLALegacyByTarget = nil
	test.remoteTargetStates = nil
	test.remoteGoalAcceptedErrorWindows = nil
	test.remoteGoalPublishedErrorWindows = nil
	test.remoteGoalUpdateRunning = false
	test.remoteGoalUpdateRevision = 0
	test.remoteLifecycleCtx = nil
	test.remoteLifecycleCancel = nil
	test.remoteRunSupervisionFencedTargets = nil
	clear(test.remoteRunSupervisionToken[:])
	test.remoteStopFinalizerRunning = false
	test.remoteWorkloadCompleted = false
	resetRemoteLoadEndedLocked(&test.distributedTestRuntime)
	test.remoteActivated = false
	test.remoteActivationPending = false
	clearDistributedRunSecretSnapshotsLocked(test)
	test.remoteControlGeneration++
	bumpRemoteScaleTopologyEpochLocked(test)
	tr.mu.Unlock()
	b.clearTestExecutionLeaseFences(test)
	if lifecycleCancel != nil {
		lifecycleCancel()
	}
	runSupervisionJoinCtx, runSupervisionJoinCancel := context.WithTimeout(context.Background(), b.runSupervisionKeeperJoinTimeout())
	if err := stopAndWaitRunSupervisionKeeper(runSupervisionJoinCtx, runSupervisionKeeper); err != nil {
		slog.Warn("timed out joining generator run supervision during remote cleanup", "test_id", test.ID, "error", err)
	}
	runSupervisionJoinCancel()

	if len(streamsByTarget) > 0 {
		for _, stream := range streamsByTarget {
			_ = stream.CloseSend()
		}
	} else if singleStream != nil {
		_ = singleStream.CloseSend()
	}
	if len(clientsByTarget) > 0 {
		for _, client := range clientsByTarget {
			_ = client.Close()
		}
	} else if singleClient != nil {
		_ = singleClient.Close()
	}
	for _, client := range archiveClientsByTarget {
		if client != nil {
			_ = client.Close()
		}
	}
}

// startDistributedStopFinalizer keeps the remote lifecycle channel alive after
// the controller cancels executionCtx. A graceful generator ACK only means
// GracefulStop was requested; VUsers may still be finishing an action. Terminal
// metrics win normally. If they do not arrive within the bounded grace window,
// the finalizer escalates to an exact-generation forced stop and terminalizes
// only after every generator confirms that forced teardown completed.
func (b *distributedExecutionBackend) startDistributedStopFinalizer(tr *TestRunner, test *ManagedTest, executionGeneration uint64) {
	if b == nil || tr == nil || test == nil {
		return
	}
	tr.mu.Lock()
	if tr.tests[test.ID] != test || test.Status != "STOPPING" || test.remoteStopFinalizerRunning {
		tr.mu.Unlock()
		return
	}
	test.remoteStopFinalizerRunning = true
	lifecycleCtx := test.remoteLifecycleCtx
	var stopAtExtraGrace time.Duration
	if test.stopAtTriggered {
		_, postOverhead := stopAtOverheadWindows(test.StartDelay, test.ResourceBaseline, test.Groups)
		stopAtExtraGrace = postOverhead
		if test.StopAt != nil && !test.StopAt.IsZero() {
			if untilStop := time.Until(atMicrosecond(test.StopAt.UTC())); untilStop > stopAtExtraGrace {
				stopAtExtraGrace = untilStop
			}
		}
	}
	tr.mu.Unlock()
	if lifecycleCtx == nil {
		lifecycleCtx = context.Background()
	}
	grace := b.stopGrace
	if grace <= 0 {
		grace = max(2*b.timeout, 5*time.Second)
	}
	grace += stopAtExtraGrace
	go func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-lifecycleCtx.Done():
			return
		case <-timer.C:
		}

		retryDelay := min(max(b.timeout, 25*time.Millisecond), time.Second)
		for {
			tr.mu.RLock()
			current := tr.tests[test.ID]
			status := ""
			finalizing := false
			if current != nil {
				status = current.Status
				finalizing = current.remoteFinalizing
			}
			tr.mu.RUnlock()
			if current != test || isTerminalTestStatus(status) || finalizing {
				return
			}

			clients, err := b.resolveClientsLocked(tr, test)
			allAlreadyCompletedStopAt := false
			if err == nil {
				activeClients := make(map[string]generatorClient, len(clients))
				allCompleted := len(clients) > 0
				tr.mu.RLock()
				for target, client := range clients {
					state := test.remoteTargetStates[target]
					if remoteTargetStateDone(state) {
						if !strings.EqualFold(state, "COMPLETE") && !strings.EqualFold(state, "completed") && !remoteTargetStateIntentionallyRemoved(state) {
							allCompleted = false
						}
						continue
					}
					allCompleted = false
					activeClients[target] = client
				}
				allAlreadyCompletedStopAt = allCompleted && test.stopAtTriggered && test.StoppedBySubject == "" && test.autoStopTrigger == nil
				tr.mu.RUnlock()
				if len(clients) > 0 && len(activeClients) == 0 {
					err = nil
				} else {
					err = b.forceStopDistributedTargets(lifecycleCtx, test.ID, executionGeneration, activeClients, runSupervisionTokenForTest(tr, test))
				}
			}
			if err == nil {
				tr.mu.RLock()
				controlGeneration := test.remoteControlGeneration
				tr.mu.RUnlock()
				if finalStatus, claimed := tr.awaitStoppedOutcome(lifecycleCtx, test, controlGeneration, allAlreadyCompletedStopAt, distributedTerminalBatchWait); claimed {
					b.completeDistributedTestRun(tr, test, finalStatus, "")
				}
				return
			}
			slog.Warn("forced distributed stop retry failed", "test_id", test.ID, "error", err)
			retryTimer := time.NewTimer(retryDelay)
			select {
			case <-lifecycleCtx.Done():
				retryTimer.Stop()
				return
			case <-retryTimer.C:
			}
		}
	}()
}

// finalizeAcknowledgedForcedStop runs only after every target acknowledged a
// graceful=false Stop RPC. At that point remote execution teardown is complete,
// so retain the durable STOPPING fence while the normal archive/terminal path
// finishes, then publish ABORTED (COMPLETE when the load had already ended
// before the stop and every generator completed). A concurrent graceful finalizer observes
// remoteFinalizing and exits without issuing a later duplicate escalation.
func (b *distributedExecutionBackend) finalizeAcknowledgedForcedStop(tr *TestRunner, test *ManagedTest) {
	if b == nil || tr == nil || test == nil {
		return
	}
	tr.mu.RLock()
	controlGeneration, lifecycleCtx := test.remoteControlGeneration, test.remoteLifecycleCtx
	tr.mu.RUnlock()
	if lifecycleCtx == nil {
		lifecycleCtx = context.Background()
	}
	finalStatus, claimed, wait := tr.claimStoppedOutcome(lifecycleCtx, test, controlGeneration, false, false)
	switch {
	case claimed:
		go b.completeDistributedTestRun(tr, test, finalStatus, "")
	case wait:
		go func() {
			if finalStatus, claimed := tr.awaitStoppedOutcome(lifecycleCtx, test, controlGeneration, false, distributedTerminalBatchWait); claimed {
				b.completeDistributedTestRun(tr, test, finalStatus, "")
			}
		}()
	}
}

func (b *distributedExecutionBackend) forceStopDistributedTargets(parent context.Context, testID string, executionGeneration uint64, clients map[string]generatorClient, runSupervisionToken []byte) error {
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	if len(targets) == 0 {
		return fmt.Errorf("distributed generator targets are unavailable")
	}
	type result struct {
		target string
		err    error
	}
	results := make(chan result, len(targets))
	for _, target := range targets {
		target := target
		go func() {
			client := clients[target]
			if client == nil {
				results <- result{target: target, err: fmt.Errorf("generator client is unavailable")}
				return
			}
			ctx, cancel := context.WithTimeout(parent, b.timeout)
			ack, err := stopGeneratorTestWithToken(ctx, client, testID, false, executionGeneration, runSupervisionToken)
			cancel()
			if err == nil && !ack.Acknowledged {
				err = fmt.Errorf("generator did not acknowledge forced stop")
			}
			results <- result{target: target, err: err}
		}()
	}
	var errs []error
	for range targets {
		result := <-results
		if result.err != nil {
			errs = append(errs, fmt.Errorf("force stop remote test on %s: %w", result.target, result.err))
		}
	}
	return errors.Join(errs...)
}

// recordDistributedMetricsReceipt retains peer counter absence while adding
// controller timing; controller bookkeeping is not a generator measurement.
func recordDistributedMetricsReceipt(batch *generatorrpc.MetricsBatch, receivedAtUnixMs int64) {
	if batch.Telemetry == nil {
		batch.Telemetry = &generatorrpc.MetricsTelemetry{DroppedResultsUnavailable: true}
	}
	if batch.Telemetry.WindowMs == 0 && batch.WindowMs > 0 {
		batch.Telemetry.WindowMs = batch.WindowMs
	}
	batch.Telemetry.ControllerReceivedAtUnixMs = receivedAtUnixMs
	if batch.Telemetry.PublishedAtUnixMs > 0 {
		batch.Telemetry.TransportLagMs = float64(receivedAtUnixMs - batch.Telemetry.PublishedAtUnixMs)
	}
}

// qualifyRemoteMetricsReceipt stamps a received publication with the
// controller's receipt time and qualifies its cross-host stages by target's
// clock calibration at that time.
func qualifyRemoteMetricsReceipt(tr *TestRunner, test *ManagedTest, target string, batch *generatorrpc.MetricsBatch, receivedAt time.Time) {
	recordDistributedMetricsReceipt(batch, receivedAt.UnixMilli())
	tr.mu.RLock()
	calibrations := test.clockCalibrations
	tr.mu.RUnlock()
	offset, clockQuality := calibrations.quality(target, receivedAt)
	qualifyCrossHostTelemetry(batch.Telemetry, offset, clockQuality, batch.CollectionWindows...)
	if batch.Telemetry != nil {
		batch.Telemetry.ReceivedAt, batch.Telemetry.ReceivedMonotonic = receivedAt.Round(0), receivedAt.Sub(clockProcessStart)
	}
}

func (b *distributedExecutionBackend) consumeMetrics(ctx context.Context, tr *TestRunner, test *ManagedTest, target string, stream *generatorrpc.MetricsStream) {
	if b != nil {
		b.activeMetricStreams.Add(1)
		defer b.activeMetricStreams.Add(-1)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tr.mu.RLock()
	executionGeneration := test.executionGeneration
	tr.mu.RUnlock()
receiveLoop:
	for {
		batch, err := stream.Receive()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("distributed metrics stream stopped", "test_id", test.ID, "error", err)
			// A continue-policy run whose generation lapsed is rebound, not failed (HA-20).
			if b.rebindFencedContinuityStream(ctx, tr, test, target, executionGeneration, err) || ctx.Err() != nil {
				return
			}
			b.failDistributedTestOnStreamError(tr, test, target, err)
			return
		}
		// A gRPC implementation may deliver an already-buffered message while
		// cancellation races Receive. Never let that message mutate controller
		// state after test stop or synchronous leadership-epoch cancellation.
		if ctx.Err() != nil {
			return
		}
		if batch.TestID != test.ID {
			continue
		}
		terminal := isTerminalRemoteLifecycle(batch.LifecycleState)
		var (
			fence    distributedMetricsConsumerFence
			current  bool
			stopping bool
		)
		if terminal {
			fence, current = captureDistributedMetricsConsumerFence(tr, test, target, stream, ctx, executionGeneration, true)
		} else {
			// While a stop requested on the controller is in progress, a window
			// the generator collected before it stopped can still arrive ahead
			// of its terminal batch, which carries the final drain. The window
			// is counted, unless the run's finalization has begun, and it is not
			// published. The consumer reads on.
			fence, current, stopping = captureDistributedMetricsWindowFence(tr, test, target, stream, ctx, executionGeneration)
		}
		if !current && !stopping {
			return
		}
		if batch.ExecutionGeneration != executionGeneration {
			b.failDistributedTestOnStreamError(tr, test, target, fmt.Errorf("metrics generation %d does not match test generation %d", batch.ExecutionGeneration, executionGeneration))
			return
		}
		if err := validateReverseReportedIdentity(target, batch.GeneratorID); err != nil {
			b.failDistributedTestOnStreamError(tr, test, target, err)
			return
		}
		qualifyRemoteMetricsReceipt(tr, test, target, &batch, time.Now())
		// Source coverage counts each received publication once, including
		// duplicates and late arrivals the live view rejects, and never the
		// controller's own retries of the same publication below.
		tr.mu.Lock()
		observeTelemetryPublicationLocked(tr, test, target, fence, terminal || test.Status == "STOPPING", batch, time.Now())
		tr.mu.Unlock()
		var (
			live        *LiveMetrics
			finalStatus string
			finalError  string
			fresh       bool
			publication distributedMetricsPublication
		)
		if !terminal {
			// Reject duplicate/stale windows before they reserve a delayed flush
			// or enter the per-sample alert/stop pipeline.
			var outcome distributedWindowStore
			fence, outcome = b.storeDistributedWindow(tr, test, target, stream, ctx, executionGeneration, batch, fence)
			switch outcome {
			case distributedWindowSkipped:
				continue receiveLoop
			case distributedWindowConsumerEnded:
				return
			}
			var (
				publish    bool
				flushDelay time.Duration
				flushFrom  time.Time
			)
			for {
				publish, flushDelay, flushFrom = b.shouldPublishDistributedMetricsBatch(tr, test, time.Now(), fence)
				if publish || flushDelay >= 0 || distributedMetricsConsumerFenceCurrent(tr, test, target, fence, false) {
					break
				}
				if owned, awaitsTerminal := distributedMetricsWindowOwnership(tr, test, target, fence); !owned {
					if awaitsTerminal {
						continue receiveLoop
					}
					return
				}
				fence, current, stopping = captureDistributedMetricsWindowFence(tr, test, target, stream, ctx, executionGeneration)
				if !current {
					if stopping {
						continue receiveLoop
					}
					return
				}
			}
			if !publish {
				if flushDelay >= 0 {
					go b.flushStoredDistributedMetricsAfterDelay(ctx, tr, test, target, flushDelay, flushFrom, fence)
				}
				continue receiveLoop
			}
			for {
				// A stored window is never terminal (terminal batches take the
				// branch below), so it carries no final status.
				live, _, _, fresh, publication = b.applyStoredRemoteMetricsBatch(tr, test, target, fence)
				if fresh {
					break
				}
				if distributedMetricsConsumerFenceCurrent(tr, test, target, fence, false) {
					continue receiveLoop
				}
				if owned, awaitsTerminal := distributedMetricsWindowOwnership(tr, test, target, fence); !owned {
					if awaitsTerminal {
						continue receiveLoop
					}
					return
				}
				fence, current, stopping = captureDistributedMetricsWindowFence(tr, test, target, stream, ctx, executionGeneration)
				if !current {
					if stopping {
						continue receiveLoop
					}
					return
				}
			}
		} else {
			savedFinalStatus := ""
			savedFinalError := ""
			for {
				live, finalStatus, finalError, fresh, publication = b.applyRemoteMetricsBatchWithFreshness(tr, test, target, batch, false, fence)
				if finalStatus != "" {
					savedFinalStatus = finalStatus
					savedFinalError = finalError
				}
				if !fresh {
					if distributedMetricsConsumerFenceCurrent(tr, test, target, fence, true) ||
						!distributedMetricsConsumerStillOwned(tr, test, target, fence, true) {
						return
					}
					fence, current = captureDistributedMetricsConsumerFence(tr, test, target, stream, ctx, executionGeneration, true)
					if !current {
						return
					}
					continue
				}
				publicationResult := b.publishDistributedMetricsRevision(ctx, tr, test, live, publication)
				if publicationResult.lifecycleCurrent {
					finalStatus = savedFinalStatus
					finalError = savedFinalError
					break
				}
				if !distributedMetricsConsumerStillOwned(tr, test, target, fence, true) {
					return
				}
				fence, current = captureDistributedMetricsConsumerFence(tr, test, target, stream, ctx, executionGeneration, true)
				if !current {
					return
				}
			}
			switch finalStatus {
			case "COMPLETE":
				b.completeDistributedTestRun(tr, test, "COMPLETE", "")
			case "ABORTED":
				b.completeDistributedTestRun(tr, test, "ABORTED", finalError)
			case "FAILED":
				b.completeDistributedTestRun(tr, test, "FAILED", finalError)
			}
			return
		}

		publicationResult := b.publishDistributedMetricsRevision(ctx, tr, test, live, publication)
		if !publicationResult.lifecycleCurrent {
			if owned, awaitsTerminal := distributedMetricsWindowOwnership(tr, test, target, fence); !owned && !awaitsTerminal {
				return
			}
		}
	}
}

func isTerminalRemoteLifecycle(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "COMPLETE", "FAILED", "ABORTED":
		return true
	default:
		return false
	}
}

// remoteMetricsBatchSupersedes reports whether next is allowed to replace the
// latest snapshot for one generator. Millisecond timestamps can collide during
// the staged-to-committed handoff: AssignWork's STAGED snapshot and CommitWork's
// RUNNING snapshot are commonly produced in the same millisecond. Treat that
// lifecycle transition as authoritative while continuing to reject ordinary
// duplicate/stale windows and any non-terminal update after a terminal state.
func remoteMetricsBatchSupersedes(prior, next generatorrpc.MetricsBatch) bool {
	if next.SourceEpoch != "" && prior.SourceEpoch != "" && next.SourceEpoch != prior.SourceEpoch {
		// A restarted generator process starts a new epoch whose sequences
		// begin again at one. The newer epoch wins; a late window from an
		// older epoch never replaces it. Lifecycle validity still applies.
		if next.SourceEpochStartedUnixMs <= prior.SourceEpochStartedUnixMs {
			return false
		}
		if isTerminalRemoteLifecycle(next.LifecycleState) {
			return true
		}
		return !isTerminalRemoteLifecycle(prior.LifecycleState)
	}
	if next.BatchSequence > 0 && prior.BatchSequence > 0 {
		if next.BatchSequence > prior.BatchSequence {
			// Continue below so lifecycle validity is still enforced.
		} else {
			return false
		}
	}
	if isTerminalRemoteLifecycle(next.LifecycleState) {
		return true
	}
	if isTerminalRemoteLifecycle(prior.LifecycleState) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(prior.LifecycleState), generatorrpc.MetricsLifecycleFinalizing) &&
		!strings.EqualFold(strings.TrimSpace(next.LifecycleState), generatorrpc.MetricsLifecycleFinalizing) {
		return false
	}
	if next.BatchSequence > 0 && prior.BatchSequence > 0 {
		return true
	}
	if next.TimestampUnixMs <= 0 || prior.TimestampUnixMs <= 0 {
		return true
	}
	if next.TimestampUnixMs > prior.TimestampUnixMs {
		return true
	}
	if next.TimestampUnixMs < prior.TimestampUnixMs {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(prior.LifecycleState), "STAGED") &&
		!strings.EqualFold(strings.TrimSpace(next.LifecycleState), "STAGED")
}

type distributedGoalErrorAccumulator struct {
	timestamp        time.Time
	cumulativeErrors int64
}

// distributedMetricsPublication binds a computed aggregate to the execution
// and topology snapshots from which it was built. errorWindows carries the
// latest non-terminal window for every target in that aggregate; the goal
// controller's existing source/timestamp dedupe makes replay bounded and safe.
// collections identifies the exact collections in the snapshot, so only their
// successful guarded installation proves prior end-to-end publication.
type distributedMetricsPublication struct {
	revision            uint64
	executionGeneration uint64
	topologyGeneration  uint64
	terminal            bool
	finalizing          bool
	target              string
	stream              *generatorrpc.MetricsStream
	streamBound         bool
	errorWindows        map[string]distributedGoalErrorAccumulator
	collections         map[string]distributedWindowMark
	timings             map[string]distributedPublicationTiming
	// sources counts the generator windows the point carries.
	sources int
}

type distributedMetricsPublicationResult struct {
	published        bool
	lifecycleCurrent bool
}

var errStaleDistributedGoalScale = errors.New("distributed goal scale became stale before admission")

type distributedMetricsConsumerFence struct {
	ctx                 context.Context
	executionGeneration uint64
	topologyGeneration  uint64
	target              string
	stream              *generatorrpc.MetricsStream
	enforced            bool
}

func remoteMetricsStreamOwnedLocked(test *ManagedTest, target string, stream *generatorrpc.MetricsStream) bool {
	if test == nil || stream == nil {
		return false
	}
	// Once the per-target map exists it is authoritative. Falling through to
	// the legacy single-target fields when the map omits/replaces a target would
	// let an evacuated primary stream retain ownership and repopulate state.
	if test.remoteMetricsStreamsByTarget != nil {
		return test.remoteMetricsStreamsByTarget[target] == stream
	}
	return test.remoteTarget == target && test.remoteMetricsStream == stream
}

func distributedMetricsConsumerStillOwnedLocked(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence, terminal bool) bool {
	if !fence.enforced {
		return true
	}
	if fence.ctx == nil || fence.ctx.Err() != nil ||
		tr.tests[test.ID] != test ||
		!tr.isExecutionLeader() ||
		test.executionGeneration != fence.executionGeneration ||
		!remoteMetricsStreamOwnedLocked(test, target, fence.stream) ||
		isTerminalTestStatus(test.Status) {
		return false
	}
	if terminal {
		switch test.Status {
		case "RUNNING", "PAUSED", "STOPPING":
			return true
		default:
			return false
		}
	}
	return (test.Status == "RUNNING" || test.Status == "PAUSED") && !test.remoteFinalizing
}

type distributedWindowStore int

const (
	// distributedWindowStored: the window was accepted while the consumer may
	// publish it.
	distributedWindowStored distributedWindowStore = iota
	// distributedWindowSkipped: the window is a duplicate or stale, or it
	// arrived during a stop. It was counted without being published, or
	// dropped once the run's finalization began. The consumer reads on.
	distributedWindowSkipped
	// distributedWindowConsumerEnded: the consumer no longer owns the stream.
	distributedWindowConsumerEnded
)

// storeDistributedWindow stores a non-terminal window, recapturing the fence
// when the topology changed since it was taken. During a stop requested on the
// controller, it counts the window without publishing it. Once the run's
// finalization has begun, the window is dropped. Either way the consumer reads
// on for the terminal batch.
func (b *distributedExecutionBackend) storeDistributedWindow(tr *TestRunner, test *ManagedTest, target string, stream *generatorrpc.MetricsStream, ctx context.Context, executionGeneration uint64, batch generatorrpc.MetricsBatch, fence distributedMetricsConsumerFence) (distributedMetricsConsumerFence, distributedWindowStore) {
	for !b.storeRemoteMetricsBatchOnly(tr, test, target, batch, fence) {
		if distributedMetricsConsumerFenceCurrent(tr, test, target, fence, false) {
			return fence, distributedWindowSkipped
		}
		var current, stopping bool
		fence, current, stopping = captureDistributedMetricsWindowFence(tr, test, target, stream, ctx, executionGeneration)
		if !current {
			if stopping {
				b.storeRemoteMetricsBatchOnly(tr, test, target, batch, fence)
				return fence, distributedWindowSkipped
			}
			return fence, distributedWindowConsumerEnded
		}
	}
	return fence, storedDistributedWindowOutcome(tr, test, target, fence)
}

// storedDistributedWindowOutcome decides, after a window was stored, whether
// the consumer publishes it. It does not look at the topology: publication
// rebases a fence the topology moved past.
func storedDistributedWindowOutcome(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence) distributedWindowStore {
	switch owned, awaitsTerminal := distributedMetricsWindowOwnership(tr, test, target, fence); {
	case owned:
		return distributedWindowStored
	case awaitsTerminal:
		// Stored during a stop: counted, not published; the consumer reads on.
		return distributedWindowSkipped
	default:
		return distributedWindowConsumerEnded
	}
}

// distributedMetricsWindowOwnership reports, under one read lock, whether a
// consumer still owns its stream for non-terminal windows and, when it does
// not, whether it should read on for the generator's terminal batch: a stop
// requested on the controller (by an operator, a threshold or goal rule, a CI
// abort or a shutdown) is in progress, and that batch, which carries the
// final drain, is still to come.
func distributedMetricsWindowOwnership(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence) (owned, awaitsTerminal bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	if distributedMetricsConsumerStillOwnedLocked(tr, test, target, fence, false) {
		return true, false
	}
	return false, distributedMetricsConsumerAwaitsTerminalLocked(tr, test, target, fence)
}

func distributedMetricsConsumerAwaitsTerminalLocked(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence) bool {
	return test.Status == "STOPPING" && distributedMetricsConsumerStillOwnedLocked(tr, test, target, fence, true)
}

// captureDistributedMetricsWindowFence captures a fence for a non-terminal
// window and, under the same read lock, reports whether the window is
// current or, if not, whether the consumer awaits the terminal batch.
func captureDistributedMetricsWindowFence(tr *TestRunner, test *ManagedTest, target string, stream *generatorrpc.MetricsStream, ctx context.Context, executionGeneration uint64) (distributedMetricsConsumerFence, bool, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	fence := distributedMetricsConsumerFence{
		ctx:                 ctx,
		executionGeneration: executionGeneration,
		topologyGeneration:  test.remoteControlGeneration,
		target:              target,
		stream:              stream,
		enforced:            true,
	}
	if distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fence, false) {
		return fence, true, false
	}
	return fence, false, distributedMetricsConsumerAwaitsTerminalLocked(tr, test, target, fence)
}

// distributedMetricsStoppingWindowLocked reports whether a non-terminal
// window may still be stored and counted: a stop requested on the controller
// is in progress, its finalization has not begun, and the consumer owns the
// stream for the terminal batch to come.
func distributedMetricsStoppingWindowLocked(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence) bool {
	return test.Status == "STOPPING" && !test.remoteFinalizing && distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fence, true)
}

func distributedMetricsConsumerFenceCurrentLocked(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence, terminal bool) bool {
	return distributedMetricsConsumerStillOwnedLocked(tr, test, target, fence, terminal) &&
		(!fence.enforced || test.remoteControlGeneration == fence.topologyGeneration)
}

func distributedMetricsConsumerFenceCurrent(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence, terminal bool) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fence, terminal)
}

func distributedMetricsConsumerStillOwned(tr *TestRunner, test *ManagedTest, target string, fence distributedMetricsConsumerFence, terminal bool) bool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return distributedMetricsConsumerStillOwnedLocked(tr, test, target, fence, terminal)
}

func captureDistributedMetricsConsumerFence(tr *TestRunner, test *ManagedTest, target string, stream *generatorrpc.MetricsStream, ctx context.Context, executionGeneration uint64, terminal bool) (distributedMetricsConsumerFence, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	fence := distributedMetricsConsumerFence{
		ctx:                 ctx,
		executionGeneration: executionGeneration,
		topologyGeneration:  test.remoteControlGeneration,
		target:              target,
		stream:              stream,
		enforced:            true,
	}
	return fence, distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fence, terminal)
}

func (b *distributedExecutionBackend) shouldPublishDistributedMetricsBatch(tr *TestRunner, test *ManagedTest, now time.Time, fences ...distributedMetricsConsumerFence) (bool, time.Duration, time.Time) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(fences) > 0 && !distributedMetricsConsumerFenceCurrentLocked(tr, test, fences[0].target, fences[0], false) {
		return false, -1, time.Time{}
	}
	// The gate publishes about once a second. Generators publish right after
	// each collection, so their windows arrive close together: the gate
	// publishes as soon as every connected generator has a new window (at
	// least the minimum spacing after its last publication), and otherwise
	// waits a short coalescing window for the missing ones, never publishing
	// a partial set sooner than a second after its last publication. A gate
	// that published at once only a full second after its last publication
	// held the second of two windows arriving together for about a second,
	// which was reported as controller fan-out.
	if test.remoteMetricsLastPublishedAt.IsZero() {
		test.remoteMetricsLastPublishedAt = now
		test.remoteMetricsGateRevision = test.remoteMetricsAcceptedRevision
		test.remoteMetricsFlushScheduled = false
		return true, 0, time.Time{}
	}
	since := now.Sub(test.remoteMetricsLastPublishedAt)
	complete := distributedMetricsEveryTargetHasNewWindowLocked(test)
	// A partial set is published once overdue, whatever flush is pending: a
	// lost flush can never hold publication back beyond it.
	overdue := since >= time.Second+2*distributedMetricsCoalescingWindow
	if (complete && since >= distributedMetricsMinimumSpacing) || overdue {
		test.remoteMetricsLastPublishedAt = now
		test.remoteMetricsGateRevision = test.remoteMetricsAcceptedRevision
		test.remoteMetricsFlushScheduled = false
		return true, 0, time.Time{}
	}
	if !test.remoteMetricsFlushScheduled {
		test.remoteMetricsFlushScheduled = true
		delay := distributedMetricsMinimumSpacing - since
		if !complete {
			delay = max(distributedMetricsCoalescingWindow, time.Second-since)
		}
		return false, delay, test.remoteMetricsLastPublishedAt
	}
	return false, -1, time.Time{}
}

const (
	// distributedMetricsMinimumSpacing is the shortest interval between two
	// gate publications of a complete set of windows: the one-second cadence
	// less a quarter, so arrival jitter never defers one by a whole second. A
	// partial set waits for the full second.
	distributedMetricsMinimumSpacing = time.Second - time.Second/4
	// distributedMetricsCoalescingWindow is how long a new window waits for
	// its siblings before the gate publishes without them.
	distributedMetricsCoalescingWindow = 150 * time.Millisecond
)

// distributedMetricsEveryTargetHasNewWindowLocked reports whether every
// generator the run is connected to stored a window after the gate's last
// publication.
func distributedMetricsEveryTargetHasNewWindowLocked(test *ManagedTest) bool {
	if len(test.remoteClientsByTarget) == 0 {
		return true
	}
	for target := range test.remoteClientsByTarget {
		// A generator whose workload ended sends no further window.
		if batch, ok := test.remoteMetricsBatchesByTarget[target]; ok && isTerminalRemoteLifecycle(batch.LifecycleState) {
			continue
		}
		if test.remoteMetricsStoredRevisionByTarget[target] <= test.remoteMetricsGateRevision {
			return false
		}
	}
	return true
}

func (b *distributedExecutionBackend) flushStoredDistributedMetricsAfterDelay(ctx context.Context, tr *TestRunner, test *ManagedTest, target string, delay time.Duration, flushFrom time.Time, fences ...distributedMetricsConsumerFence) {
	// A flush that ends without publishing releases its reservation, so the
	// gate can schedule another one.
	releaseLocked := func() {
		if test.remoteMetricsFlushScheduled && test.remoteMetricsLastPublishedAt.Equal(flushFrom) {
			test.remoteMetricsFlushScheduled = false
		}
	}
	release := func() {
		tr.mu.Lock()
		releaseLocked()
		tr.mu.Unlock()
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			release()
			return
		case <-timer.C:
		}
	} else {
		select {
		case <-ctx.Done():
			release()
			return
		default:
		}
	}

	tr.mu.Lock()
	if len(fences) > 0 && !distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fences[0], false) {
		releaseLocked()
		tr.mu.Unlock()
		return
	}
	if ctx.Err() != nil || isTerminalTestStatus(test.Status) || test.remoteMetricsBatchesByTarget == nil {
		if test.remoteMetricsFlushScheduled && test.remoteMetricsLastPublishedAt.Equal(flushFrom) {
			test.remoteMetricsFlushScheduled = false
		}
		tr.mu.Unlock()
		return
	}
	// A newer immediate publication invalidates this timer. The equality token
	// also prevents an old timer from consuming a newer scheduled flush.
	if !test.remoteMetricsFlushScheduled || !test.remoteMetricsLastPublishedAt.Equal(flushFrom) {
		tr.mu.Unlock()
		return
	}
	test.remoteMetricsLastPublishedAt = time.Now()
	test.remoteMetricsGateRevision = test.remoteMetricsAcceptedRevision
	test.remoteMetricsFlushScheduled = false
	tr.mu.Unlock()

	live, _, _, fresh, publication := b.applyStoredRemoteMetricsBatch(tr, test, target, fences...)
	if live != nil && fresh {
		b.publishDistributedMetricsRevision(ctx, tr, test, live, publication)
	}
}

// distributedMetricsPublicationLifecycleValidLocked is evaluated inside
// publishLiveMetrics' installation critical section. Non-terminal samples may
// flow while running, paused, or draining after a graceful stop, but never once
// remote finalization has started. A terminal batch is allowed to install its
// final snapshot while remoteFinalizing is true, before completeTestRun commits
// the terminal test status.
func distributedMetricsPublicationLifecycleValidLocked(test *ManagedTest, publication distributedMetricsPublication) bool {
	if test == nil || isTerminalTestStatus(test.Status) {
		return false
	}
	if publication.terminal {
		switch test.Status {
		case "RUNNING", "PAUSED", "STOPPING":
			return true
		default:
			return false
		}
	}
	return (test.Status == "RUNNING" || test.Status == "PAUSED") && !test.remoteFinalizing
}

// publishDistributedMetricsRevision serializes the final publication step and
// rejects a computed aggregate when a newer revision has already won. The
// ownership/generation/lifecycle guard runs under the exact tr.mu acquisition
// that installs LiveMetrics and History, closing replacement/finalization races.
// Goal-controller mutation and scale reservation also occur in that admitted
// critical section, so a losing revision is observationally inert.
func (b *distributedExecutionBackend) publishDistributedMetricsRevision(ctx context.Context, tr *TestRunner, test *ManagedTest, live *LiveMetrics, publication distributedMetricsPublication) distributedMetricsPublicationResult {
	result := distributedMetricsPublicationResult{}
	if tr == nil || test == nil || live == nil || publication.revision == 0 {
		return result
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tr.mu.Lock()
	gate := test.remoteMetricsPublishGate
	if gate == nil {
		gate = make(chan struct{}, 1)
		gate <- struct{}{}
		test.remoteMetricsPublishGate = gate
	}
	tr.mu.Unlock()

	select {
	case <-ctx.Done():
		return result
	case <-gate:
	}
	defer func() { gate <- struct{}{} }()
	if ctx.Err() != nil {
		return result
	}
	tr.refreshDistributedPublicationTiming(test, live, publication)

	var (
		runGoalUpdate   bool
		runCapSync      bool
		goalGroupVUsers map[string]int
		goalUpdate      goalControllerUpdate
	)
	installed := tr.publishLiveMetrics(test, live, distributedMonitoringArtifacts(tr, test), func() bool {
		if ctx.Err() != nil ||
			tr.tests[test.ID] != test ||
			!tr.isExecutionLeader() ||
			test.executionGeneration != publication.executionGeneration ||
			test.remoteControlGeneration != publication.topologyGeneration ||
			(publication.streamBound && !remoteMetricsStreamOwnedLocked(test, publication.target, publication.stream)) ||
			!distributedMetricsPublicationLifecycleValidLocked(test, publication) {
			return false
		}
		result.lifecycleCurrent = true
		if publication.revision <= test.remoteMetricsPublishedRevision {
			return false
		}

		updateTestLLMRollingWindowLocked(test, live)
		applyRuntimeGoalTargetsToLiveMetrics(test, live)
		loadReady := !publication.finalizing && !test.resumePersistPending && test.ScenarioMode == "goal_oriented" && test.GoalConfig != nil && tr.testLoadReadyLocked(test, time.Now().UTC())
		if !publication.finalizing && !test.resumePersistPending && test.ScenarioMode == "goal_oriented" && test.GoalConfig != nil && test.Status == "RUNNING" {
			// As locally: every published running sample enters the goal window.
			if test.goalControl == nil {
				test.goalControl = &goalControllerState{}
			}
			recordPublishedGoalThroughputWithReadiness(test, live, loadReady)
		}
		if loadReady {
			if test.goalControl == nil {
				test.goalControl = &goalControllerState{}
			}
			if test.remoteGoalPublishedErrorWindows == nil {
				test.remoteGoalPublishedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
			}
			for source, acceptedWindow := range publication.errorWindows {
				publishedWindow := test.remoteGoalPublishedErrorWindows[source]
				if !acceptedWindow.timestamp.After(publishedWindow.timestamp) ||
					acceptedWindow.cumulativeErrors < publishedWindow.cumulativeErrors {
					continue
				}
				recordGoalErrorWindow(
					test.goalControl,
					source,
					acceptedWindow.timestamp,
					acceptedWindow.cumulativeErrors-publishedWindow.cumulativeErrors,
				)
				test.remoteGoalPublishedErrorWindows[source] = acceptedWindow
			}
			goalGroupVUsers = liveGroupVUsers(test, live)
			currentTotalVUsers := totalGroupVUsers(goalGroupVUsers)
			goalUpdate = evaluateGoalControllerForTest(test, live.Timestamp, currentTotalVUsers, live)
			live.GoalStatus = goalUpdate.Status
			if !publication.terminal && goalUpdate.ShouldScale && !test.remoteGoalUpdateRunning {
				test.remoteGoalUpdateRunning = true
				test.remoteGoalUpdateRevision = publication.revision
				runGoalUpdate = true
			} else if !publication.terminal && !runGoalUpdate {
				runCapSync = distributedGroupCapNeedsSyncLocked(test, live.Timestamp)
			}
		}
		test.remoteMetricsPublishedRevision = publication.revision
		if test.runTotals.publishedWindows == nil {
			test.runTotals.publishedWindows = make(map[string]distributedWindowMark)
		}
		// A point whose every collection was already published carries no new
		// observation: it is not counted in the render population (TEL-A).
		live.Telemetry.publicationRepeated = distributedPublicationRepeatedLocked(test, publication)
		for target, collection := range publication.collections {
			test.runTotals.publishedWindows[target] = collection
		}
		// The installed point carries the joint evidence of the batches
		// accepted since the last one (B5).
		if live.NativeEvidence != nil {
			live.NativeEvidence.JointPublications = takePendingJointPublicationsLocked(test, live.NativeEvidence.Publication)
		}
		// And their device windows, each exactly once: a stored batch keeps
		// no device summary, so a generator that finished early repeats
		// nothing and two windows accepted between points both count.
		live.Device = takePendingRemoteDeviceSummariesLocked(test)
		return true
	})
	if !installed {
		return result
	}
	result.published = true

	// Keep thresholds inside the per-test publication gate so an older
	// aggregate cannot evaluate after a newer revision.
	tr.evaluateThresholdAlertsAndStops(test, live, !publication.terminal && !publication.finalizing)
	if runCapSync {
		go tr.syncGoalThroughputCaps(test.ID)
	}
	if runGoalUpdate {
		goalLive := *live
		if live.GoalStatus != nil {
			statusCopy := *live.GoalStatus
			goalLive.GoalStatus = &statusCopy
		}
		go func() {
			defer func() {
				tr.mu.Lock()
				if test.remoteGoalUpdateRevision == publication.revision {
					test.remoteGoalUpdateRunning = false
					test.remoteGoalUpdateRevision = 0
				}
				tr.mu.Unlock()
			}()
			tr.mu.RLock()
			updateCurrent := tr.tests[test.ID] == test &&
				tr.isExecutionLeader() &&
				test.executionGeneration == publication.executionGeneration &&
				test.remoteControlGeneration == publication.topologyGeneration &&
				test.remoteMetricsPublishedRevision == publication.revision &&
				test.remoteGoalUpdateRevision == publication.revision &&
				test.Status == "RUNNING" &&
				!test.remoteFinalizing
			tr.mu.RUnlock()
			if !updateCurrent {
				return
			}
			applyGoalControllerUpdateWithGuardedManagedScaler(tr, test, &goalLive, goalGroupVUsers, goalUpdate, func(groupName string, target int, guard vuserScaleAdmissionGuard) error {
				return tr.scaleDistributedGoalVUsersNowWithGuard(test, groupName, target, publication, guard)
			})
			tr.mu.RLock()
			stillNeedsCapSync := tr.tests[test.ID] == test &&
				tr.isExecutionLeader() &&
				test.executionGeneration == publication.executionGeneration &&
				test.Status == "RUNNING" &&
				!test.remoteFinalizing &&
				distributedGroupCapNeedsSyncLocked(test, time.Now().UTC())
			tr.mu.RUnlock()
			if stillNeedsCapSync {
				tr.syncGoalThroughputCaps(test.ID)
			}
		}()
	}
	return result
}

// scaleDistributedGoalVUsersNow carries publication ownership through the
// group/topology control gate into the exact tr.mu critical section that
// reserves the scale. A pre-check in the publisher goroutine is insufficient:
// a newer metrics revision, topology, or same-ID run can win while that
// goroutine waits to enter scaleVUsersNow.
func (tr *TestRunner) scaleDistributedGoalVUsersNow(test *ManagedTest, groupName string, target int, publication distributedMetricsPublication) error {
	return tr.scaleDistributedGoalVUsersNowWithGuard(test, groupName, target, publication, nil)
}

func (tr *TestRunner) scaleDistributedGoalVUsersNowWithGuard(test *ManagedTest, groupName string, target int, publication distributedMetricsPublication, extraGuard vuserScaleAdmissionGuard) error {
	if tr == nil || test == nil {
		return fmt.Errorf("%w: managed test is unavailable", errStaleDistributedGoalScale)
	}
	unlockRuntimeAdj := tr.lockTestRuntimeAdjustmentShared(test.ID)
	defer unlockRuntimeAdj()
	return tr.scaleVUsersNowWithAdmissionGuard(test.ID, groupName, target, false, func(current *ManagedTest) error {
		if current != test ||
			!tr.isExecutionLeader() ||
			test.executionGeneration != publication.executionGeneration ||
			test.remoteControlGeneration != publication.topologyGeneration ||
			test.remoteMetricsPublishedRevision != publication.revision ||
			test.remoteGoalUpdateRevision != publication.revision ||
			test.Status != "RUNNING" ||
			test.remoteFinalizing {
			return fmt.Errorf("%w: publication revision %d no longer owns run %s", errStaleDistributedGoalScale, publication.revision, test.ID)
		}
		if extraGuard != nil {
			if err := extraGuard(current); err != nil {
				return err
			}
		}
		return goalMaxVUsersGuard(groupName, target)(current)
	})
}

func stageDistributedGoalErrorWindowLocked(tr *TestRunner, test *ManagedTest, target string, batch generatorrpc.MetricsBatch) {
	if tr == nil || test == nil ||
		test.ScenarioMode != "goal_oriented" ||
		test.GoalConfig == nil ||
		generatorrpc.IsMetricsCollectionFinal(batch.LifecycleState) ||
		batch.TimestampUnixMs <= 0 ||
		!tr.testLoadReadyLocked(test, time.Now().UTC()) {
		return
	}
	timestamp := time.UnixMilli(batch.TimestampUnixMs)
	if test.remoteGoalAcceptedErrorWindows == nil {
		test.remoteGoalAcceptedErrorWindows = make(map[string]distributedGoalErrorAccumulator)
	}
	window := test.remoteGoalAcceptedErrorWindows[target]
	if !timestamp.After(window.timestamp) {
		return
	}
	window.timestamp = timestamp
	window.cumulativeErrors += distributedBatchErrorCount(batch)
	test.remoteGoalAcceptedErrorWindows[target] = window
}

func (b *distributedExecutionBackend) storeRemoteMetricsBatchOnly(tr *TestRunner, test *ManagedTest, target string, batch generatorrpc.MetricsBatch, fences ...distributedMetricsConsumerFence) bool {
	if validateReverseReportedIdentity(target, batch.GeneratorID) != nil {
		return false
	}
	batch.RegionMetrics = controllerApprovedRegionMetrics(batch.RegionMetrics, b.regionForTarget(target))
	freshTransactions := append([]generatorrpc.TransactionMetric(nil), batch.Transactions...)
	// The generator's own window, before a terminal batch takes on its last.
	own := batch
	tr.mu.Lock()
	stored := false
	retiredAny := false
	capSyncNeeded := false
	terminal := isTerminalRemoteLifecycle(batch.LifecycleState)
	defer func() {
		tr.mu.Unlock()
		if retiredAny && tr != nil {
			tr.scheduleReconcileRetiredShardAccounting(test.ID)
			if capSyncNeeded {
				go tr.syncGoalThroughputCaps(test.ID)
			}
		}
		if stored {
			if terminal {
				tr.persistTelemetryCheckpointImmediate(test)
			} else {
				tr.persistTelemetryCheckpoint(test)
			}
		}
	}()
	if len(fences) > 0 && !distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fences[0], terminal) &&
		(terminal || !distributedMetricsStoppingWindowLocked(tr, test, target, fences[0])) {
		return false
	}
	if test.remoteMetricsBatchesByTarget == nil {
		test.remoteMetricsBatchesByTarget = make(map[string]generatorrpc.MetricsBatch)
	}
	if terminal {
		if prior, ok := test.remoteMetricsBatchesByTarget[target]; ok {
			batch = mergeTerminalRemoteMetricsBatchWithPrior(batch, prior)
		}
	}
	if prior, ok := test.remoteMetricsBatchesByTarget[target]; ok {
		if !remoteMetricsBatchSupersedes(prior, batch) {
			if batch.BatchSequence > 0 && isTerminalRemoteLifecycle(prior.LifecycleState) {
				telemetrySourceLedgerLocked(test).observeJointBenign(target, batch)
			}
			return false
		}
		missing := int64(0)
		if prior.Telemetry != nil {
			missing = prior.Telemetry.MissingMetricWindows
		}
		// Sequences restart with each source epoch, so a gap is only measured
		// within one epoch.
		if prior.BatchSequence > 0 && prior.SourceEpoch == batch.SourceEpoch && batch.BatchSequence > prior.BatchSequence && batch.BatchSequence-prior.BatchSequence > 1 {
			gap := batch.BatchSequence - prior.BatchSequence - 1
			if gap > math.MaxInt64 {
				missing = math.MaxInt64
			} else if missing <= math.MaxInt64-int64(gap) {
				missing += int64(gap)
			} else {
				missing = math.MaxInt64
			}
		}
		if missing > 0 {
			if batch.Telemetry == nil {
				batch.Telemetry = &generatorrpc.MetricsTelemetry{DroppedResultsUnavailable: true}
			}
			batch.Telemetry.MissingMetricWindows = missing
		}
	}
	carryRemoteHTTPVersionMixLocked(test, target, &batch)
	fresh := countDistributedWindowLocked(test, target, own, &batch)
	acceptRemoteDeviceSummaryLocked(test, target, &batch, fresh)
	observeRemoteShardDeliveryLocked(test, target, own)
	test.remoteMetricsBatchesByTarget[target] = batch
	noteRemoteLoadEndedLocked(test, target, batch.LifecycleState, time.Now())
	// Each generator's stages and run totals are counted where its batch is
	// accepted: publications are throttled fleet-wide, so most batches are
	// only stored.
	stageRecorderLocked(test).observeGeneratorBatch(target, batch)
	if test.liveBrowserIntelligence != nil {
		ownForLive := own
		ownForLive.Telemetry = batch.Telemetry
		test.liveBrowserIntelligence.observeGeneratorBatch(target, ownForLive, terminal)
	}
	if !repeatedFinalCollection(batch) {
		rememberJointPublicationLocked(test, target, batch)
	} else {
		telemetrySourceLedgerLocked(test).observeJointBenign(target, batch)
	}
	if len(batch.TransactionResponseTimeSLA) > 0 {
		delete(test.remoteTransactionResponseTimeSLALegacyByTarget, target)
	} else if !repeatedFinalCollection(batch) {
		accumulateRemoteTransactionResponseTimeSLALegacy(test, target, freshTransactions)
	}
	rebuildRemoteTransactionResponseTimeSLA(test)
	test.remoteMetricsAcceptedRevision++
	if test.remoteMetricsStoredRevisionByTarget == nil {
		test.remoteMetricsStoredRevisionByTarget = make(map[string]uint64)
	}
	test.remoteMetricsStoredRevisionByTarget[target] = test.remoteMetricsAcceptedRevision
	stageDistributedGoalErrorWindowLocked(tr, test, target, batch)
	if !terminal && !test.remoteFinalizing && !remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target]) {
		for _, groupMetric := range batch.Groups {
			if !groupMetric.Completed {
				continue
			}
			groupName := strings.TrimSpace(groupMetric.Name)
			if groupName != "" && retireGroupShardTargetLocked(test, groupName, target) {
				retiredAny = true
			}
		}
		if retiredAny {
			capSyncNeeded = distributedGroupCapNeedsSyncLocked(test, time.Now().UTC())
			if capSyncNeeded && test.goalControl == nil && (test.Status == "RUNNING" || test.Status == "PAUSED") && !test.remoteFinalizing {
				test.goalControl = &goalControllerState{}
			}
		}
	}
	stored = true
	return true
}

// countDistributedWindowLocked counts one generator's accepted window (its
// own, before a terminal batch takes on its last window) toward the run's
// totals, once (runTotalsAccumulator.newDistributedWindow), as a live sample
// counts it (distributedWindowCounts). It marks the accepted envelope's timing
// as repeated only when an available collection identity proves it: an older
// generator with no identity must still have its terminal timing sampled.
// Telemetry is copied because the caller's batch may be retained elsewhere.
// It reports whether the window was fresh (counted now). The caller holds
// tr.mu.
func countDistributedWindowLocked(test *ManagedTest, target string, own generatorrpc.MetricsBatch, accepted *generatorrpc.MetricsBatch) bool {
	var window *runTotalsWindow
	fresh := test.runTotals.newDistributedWindow(target, own)
	if fresh {
		retainTelemetryCollectionLocked(test, target, own)
		counts := distributedWindowCounts(own, test.Groups)
		window = &counts
	}
	test.runTotals.countWindow(window, test.History, test.Groups)
	if accepted.Telemetry != nil {
		telemetry := *accepted.Telemetry
		telemetry.CollectionPublished = false
		carriedTelemetry := (own.Telemetry == nil || own.Telemetry.DroppedResultsUnavailable) && !telemetry.DroppedResultsUnavailable
		telemetry.CollectionRepeated = !fresh && (carriedTelemetry ||
			(own.Telemetry != nil && (own.Telemetry.CollectionSequence > 0 || own.Telemetry.PublishedAtUnixMs > 0)))
		accepted.Telemetry = &telemetry
	}
	return fresh
}

// A lifecycle-only replay retains metrics for the live summary, but does not
// introduce another interval of joint evidence or legacy raw SLA samples.
func repeatedFinalCollection(batch generatorrpc.MetricsBatch) bool {
	return generatorrpc.IsMetricsCollectionFinal(batch.LifecycleState) && batch.Telemetry != nil && batch.Telemetry.CollectionRepeated
}

// collectionEvidenceBatchLocked preserves the first accepted envelope identity
// for an explicitly final collection. Native evidence readers deduplicate this
// identity; assigning the later lifecycle sequence would invent another window.
// An unseen final collection keeps its own identity and remains real evidence.
// The caller holds tr.mu.
func collectionEvidenceBatchLocked(test *ManagedTest, target string, batch generatorrpc.MetricsBatch) generatorrpc.MetricsBatch {
	if !repeatedFinalCollection(batch) {
		return batch
	}
	first := test.runTotals.windows[target]
	mark, identified := distributedCollectionMark(batch)
	if identified && first.sameCollection(mark) && first.batchSequence > 0 {
		batch.BatchSequence, batch.TimestampUnixMs = first.batchSequence, first.batchTimestamp
	}
	return batch
}

func rebuildRemoteTransactionResponseTimeSLA(test *ManagedTest) {
	if test == nil {
		return
	}
	test.remoteTransactionResponseTimeSLA = make(map[string]*transactionResponseTimeSLAAccumulator)
	targets := make([]string, 0, len(test.remoteMetricsBatchesByTarget))
	for target := range test.remoteMetricsBatchesByTarget {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	for _, target := range targets {
		batch := test.remoteMetricsBatchesByTarget[target]
		rows := append([]generatorrpc.TransactionResponseTimeSLACompliance(nil), batch.TransactionResponseTimeSLA...)
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Group == rows[j].Group {
				return rows[i].Transaction < rows[j].Transaction
			}
			return rows[i].Group < rows[j].Group
		})
		if len(rows) == 0 {
			mergeRemoteTransactionResponseTimeSLALegacyTarget(test, target)
			continue
		}
		for _, row := range rows {
			group, transaction := strings.TrimSpace(row.Group), strings.TrimSpace(row.Transaction)
			policy, configured := transactionSLAPolicyForTestGroup(test, group)
			if !configured {
				continue
			}
			if row.TotalCount < 0 || row.EligibleSuccessCount < 0 || row.ExcludedErrorCount < 0 || row.MissedCount < 0 ||
				row.MissedCount > row.EligibleSuccessCount || row.EligibleSuccessCount > row.TotalCount ||
				row.ExcludedErrorCount > row.TotalCount-row.EligibleSuccessCount {
				// What the two counts leave of the total was not timed.
				continue
			}
			if transaction == "" {
				if row.TotalCount == 0 && policy.DefaultThresholdMs != nil && !math.IsNaN(row.ThresholdMs) && !math.IsInf(row.ThresholdMs, 0) && math.Abs(row.ThresholdMs-*policy.DefaultThresholdMs) <= 0.000001 {
					// Trailing unobserved group-default row; emitted by remoteTransactionResponseTimeSLAResults.
					continue
				}
				continue
			}
			threshold, reqPct, _, _, active := policy.Lookup(transaction)
			if !active || math.IsNaN(row.ThresholdMs) || math.IsInf(row.ThresholdMs, 0) || math.Abs(row.ThresholdMs-threshold) > 0.000001 {
				continue
			}
			if row.RequiredMetPct > 0 && math.Abs(row.RequiredMetPct-reqPct) > 0.000001 {
				continue
			}
			if row.TotalCount == 0 {
				// Trailing unobserved configured transaction row from a shard; emitted when truly unobserved across all shards.
				continue
			}
			key := group + "\x00" + strings.ToLower(transaction)
			acc := test.remoteTransactionResponseTimeSLA[key]
			if acc == nil {
				if len(test.remoteTransactionResponseTimeSLA) >= maxDistributedMetricSeries {
					continue
				}
				acc = &transactionResponseTimeSLAAccumulator{displayName: transaction, thresholdMs: threshold, requiredMetPct: reqPct}
				test.remoteTransactionResponseTimeSLA[key] = acc
			}
			acc.total = saturatingMetricCountAdd(acc.total, row.TotalCount)
			acc.eligible = saturatingMetricCountAdd(acc.eligible, row.EligibleSuccessCount)
			acc.excluded = saturatingMetricCountAdd(acc.excluded, row.ExcludedErrorCount)
			acc.missed = saturatingMetricCountAdd(acc.missed, row.MissedCount)
		}
	}
}

func mergeRemoteTransactionResponseTimeSLALegacyTarget(test *ManagedTest, target string) {
	legacy := test.remoteTransactionResponseTimeSLALegacyByTarget[target]
	keys := make([]string, 0, len(legacy))
	for key := range legacy {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.SplitN(key, "\x00", 2)
		if len(parts) != 2 {
			continue
		}
		policy, configured := transactionSLAPolicyForTestGroup(test, parts[0])
		if !configured {
			continue
		}
		thr, pct, _, _, active := policy.Lookup(parts[1])
		if !active {
			continue
		}
		source := legacy[key]
		lowerKey := parts[0] + "\x00" + strings.ToLower(parts[1])
		acc := test.remoteTransactionResponseTimeSLA[lowerKey]
		if acc == nil {
			if len(test.remoteTransactionResponseTimeSLA) >= maxDistributedMetricSeries {
				continue
			}
			displayTx := source.displayName
			if displayTx == "" {
				displayTx = parts[1]
			}
			acc = &transactionResponseTimeSLAAccumulator{displayName: displayTx, thresholdMs: thr, requiredMetPct: pct}
			test.remoteTransactionResponseTimeSLA[lowerKey] = acc
		}
		acc.total = saturatingMetricCountAdd(acc.total, source.total)
		acc.eligible = saturatingMetricCountAdd(acc.eligible, source.eligible)
		acc.excluded = saturatingMetricCountAdd(acc.excluded, source.excluded)
		acc.missed = saturatingMetricCountAdd(acc.missed, source.missed)
	}
}

func effectiveTransactionResponseTimeSLAForTestGroup(test *ManagedTest, groupName string) (float64, bool) {
	if test == nil {
		return 0, false
	}
	var defaultMs float64
	if test.GoalConfig != nil && test.GoalConfig.TransactionResponseTimeSLAMs != nil {
		defaultMs = *test.GoalConfig.TransactionResponseTimeSLAMs
	}
	for index := range test.Groups {
		if strings.TrimSpace(test.Groups[index].Name) != strings.TrimSpace(groupName) {
			continue
		}
		if test.Groups[index].ResolvedTransactionSLA != nil {
			// The Appium built-in is derived again by the generator from the
			// shipped script; a scalar would judge every row against it.
			if !test.Groups[index].ResolvedTransactionSLA.TransitionsOnly && test.Groups[index].ResolvedTransactionSLA.DefaultThresholdMs != nil && *test.Groups[index].ResolvedTransactionSLA.DefaultThresholdMs > 0 {
				return *test.Groups[index].ResolvedTransactionSLA.DefaultThresholdMs, true
			}
			return 0, false
		}
		if test.Groups[index].TransactionResponseTimeSLAMs != nil {
			return *test.Groups[index].TransactionResponseTimeSLAMs, true
		}
		return defaultMs, defaultMs > 0
	}
	return 0, false
}

// transactionSLADeviceTransitionBuiltinForTestGroup reports whether the
// group's stored policy has the Appium device-transition built-in: the
// assignment then asks the generator to derive it, as the archive judges it.
func transactionSLADeviceTransitionBuiltinForTestGroup(test *ManagedTest, groupName string) bool {
	if test == nil {
		return false
	}
	for index := range test.Groups {
		if strings.TrimSpace(test.Groups[index].Name) != strings.TrimSpace(groupName) {
			continue
		}
		policy := test.Groups[index].ResolvedTransactionSLA
		return policy != nil && policy.RequiresFeatureDeviceTransitionSLAV1()
	}
	return false
}

func transactionSLAPolicyForTestGroup(test *ManagedTest, groupName string) (dsl.ResolvedTransactionSLAPolicy, bool) {
	if test == nil {
		return dsl.ResolvedTransactionSLAPolicy{}, false
	}
	var defaultMs *float64
	if test.GoalConfig != nil && test.GoalConfig.TransactionResponseTimeSLAMs != nil {
		defaultMs = test.GoalConfig.TransactionResponseTimeSLAMs
	}
	for index := range test.Groups {
		if strings.TrimSpace(test.Groups[index].Name) != strings.TrimSpace(groupName) {
			continue
		}
		g := test.Groups[index]
		if g.ResolvedTransactionSLA != nil && (g.ResolvedTransactionSLA.TransitionsOnly || g.ResolvedTransactionSLA.ToScriptConfig() != nil) {
			return *g.ResolvedTransactionSLA, true
		}
		threshold := g.TransactionResponseTimeSLAMs
		thrSrc := dsl.TransactionSLASourceGroupDefault
		if threshold == nil {
			threshold = defaultMs
			thrSrc = dsl.TransactionSLASourceScenarioDefault
		}
		if threshold != nil && *threshold > 0 {
			thr := *threshold
			return dsl.ResolvedTransactionSLAPolicy{
				DefaultThresholdMs:          &thr,
				DefaultRequiredMetPct:       dsl.DefaultTransactionSLARequiredMetPct,
				DefaultThresholdSource:      thrSrc,
				DefaultRequiredMetPctSource: dsl.TransactionSLASourceBuiltin,
			}, true
		}
		return dsl.ResolvedTransactionSLAPolicy{}, false
	}
	return dsl.ResolvedTransactionSLAPolicy{}, false
}

func accumulateRemoteTransactionResponseTimeSLALegacy(test *ManagedTest, target string, transactions []generatorrpc.TransactionMetric) {
	if test == nil || len(transactions) == 0 {
		return
	}
	if test.remoteTransactionResponseTimeSLALegacyByTarget == nil {
		test.remoteTransactionResponseTimeSLALegacyByTarget = make(map[string]map[string]*transactionResponseTimeSLAAccumulator)
	}
	legacy := test.remoteTransactionResponseTimeSLALegacyByTarget[target]
	if legacy == nil {
		legacy = make(map[string]*transactionResponseTimeSLAAccumulator)
		test.remoteTransactionResponseTimeSLALegacyByTarget[target] = legacy
	}
	for _, transaction := range transactions {
		policy, configured := transactionSLAPolicyForTestGroup(test, transaction.Group)
		if !configured {
			continue
		}
		judge := dsl.NewTransactionSLAJudgeFromResolved(policy, 0)
		var dimensions map[string]string
		if transaction.NotTimed {
			dimensions = map[string]string{protocol.DeviceTransitionDimension: protocol.DeviceTransitionNotTimed}
		}
		decision := judge.JudgeSample(true, transaction.Name, transaction.Success, transaction.DurationMs, dimensions)
		if decision.Judgement != dsl.TransactionSLAExcludedError &&
			decision.Judgement != dsl.TransactionSLAMet &&
			decision.Judgement != dsl.TransactionSLAMissed {
			continue
		}
		group := strings.TrimSpace(transaction.Group)
		key := group + "\x00" + strings.ToLower(decision.Transaction)
		acc := legacy[key]
		if acc == nil {
			if len(legacy) >= maxDistributedMetricSeries {
				continue
			}
			acc = &transactionResponseTimeSLAAccumulator{displayName: decision.Transaction, thresholdMs: decision.ThresholdMs, requiredMetPct: decision.RequiredMetPct}
			legacy[key] = acc
		}
		acc.total++
		switch decision.Judgement {
		case dsl.TransactionSLAExcludedError:
			acc.excluded++
		case dsl.TransactionSLAMet:
			acc.eligible++
		case dsl.TransactionSLAMissed:
			acc.eligible++
			acc.missed++
		}
	}
}

func saturatingMetricCountAdd(left, right int64) int64 {
	if right > 0 && left > math.MaxInt64-right {
		return math.MaxInt64
	}
	return left + right
}

func remoteTransactionResponseTimeSLAResults(test *ManagedTest) []TransactionResponseTimeSLAResult {
	if test == nil {
		return nil
	}
	keys := make([]string, 0, len(test.remoteTransactionResponseTimeSLA))
	for key := range test.remoteTransactionResponseTimeSLA {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	results := make([]TransactionResponseTimeSLAResult, 0, len(keys))
	observedGroups := make(map[string]bool)
	observedTx := make(map[string]bool, len(keys))
	for _, key := range keys {
		parts := strings.SplitN(key, "\x00", 2)
		acc := test.remoteTransactionResponseTimeSLA[key]
		displayTx := acc.displayName
		if displayTx == "" {
			displayTx = parts[1]
		}
		policy, configured := transactionSLAPolicyForTestGroup(test, parts[0])
		if !configured {
			continue
		}
		thr, pct, thrSrc, pctSrc, active := policy.Lookup(displayTx)
		if !active {
			continue
		}
		observedGroups[parts[0]] = true
		observedTx[parts[0]+"\x00"+strings.ToLower(displayTx)] = true
		results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(parts[0], displayTx, thr, pct, thrSrc, pctSrc, acc, false))
	}
	for _, group := range test.Groups {
		name := strings.TrimSpace(group.Name)
		policy, configured := transactionSLAPolicyForTestGroup(test, name)
		if !configured {
			continue
		}
		for _, entry := range policy.ConfiguredTransactionTargets() {
			normName := dsl.NormalizeTransactionSLAMetricName(entry.Name)
			if normName == "" || observedTx[name+"\x00"+strings.ToLower(normName)] {
				continue
			}
			pct := policy.DefaultRequiredMetPct
			pctSrc := policy.DefaultRequiredMetPctSource
			if entry.RequiredMetPct != nil && *entry.RequiredMetPct > 0 {
				pct = *entry.RequiredMetPct
				pctSrc = entry.RequiredMetPctSource
			}
			results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(name, normName, *entry.ThresholdMs, pct, entry.ThresholdSource, pctSrc, nil, true))
		}
		if !observedGroups[name] && !policy.TransitionsOnly && policy.DefaultThresholdMs != nil && *policy.DefaultThresholdMs > 0 {
			results = append(results, buildTransactionResponseTimeSLAResultWithPolicy(name, "", *policy.DefaultThresholdMs, policy.DefaultRequiredMetPct, policy.DefaultThresholdSource, policy.DefaultRequiredMetPctSource, nil, false))
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Group == results[j].Group {
			return results[i].Transaction < results[j].Transaction
		}
		return results[i].Group < results[j].Group
	})
	return results
}

func (b *distributedExecutionBackend) failDistributedTestOnStreamError(tr *TestRunner, test *ManagedTest, target string, err error) {
	tr.mu.RLock()
	intentionalRemoval := remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target])
	tr.mu.RUnlock()
	if intentionalRemoval {
		return
	}
	if b.tolerateMetricsStreamLoss(tr, test, target, err) {
		return
	}
	tr.mu.Lock()
	finalError := b.remoteTargetLossMessageLocked(test, target, err, time.Now())
	if test.remoteFinalizing || isTerminalTestStatus(test.Status) {
		tr.mu.Unlock()
		return
	}
	if test.remoteTargetStates == nil {
		test.remoteTargetStates = make(map[string]string)
	}
	if remoteTargetStateDone(test.remoteTargetStates[target]) {
		tr.mu.Unlock()
		return
	}
	test.remoteTargetStates[target] = "FAILED"
	test.remoteFinalizing = true
	tr.mu.Unlock()

	b.completeDistributedTestRun(tr, test, "FAILED", finalError)
}

const (
	// remoteTargetStateEvacuating fences lifecycle messages and stream closure
	// before the source StopTest RPC. A real generator emits COMPLETE before that
	// RPC returns, so waiting until topology commit to mark the source can
	// prematurely finalize a sole-source run.
	remoteTargetStateEvacuating = "evacuating"
	// remoteTargetStateEvacuated is the fixed sentinel stored after topology
	// commit. It is independent of any free-text operator reason.
	remoteTargetStateEvacuated = "evacuated"
)

func remoteTargetStateIntentionallyRemoved(state string) bool {
	normalized := strings.ToLower(strings.TrimSpace(state))
	switch normalized {
	case remoteTargetStateEvacuating, remoteTargetStateEvacuated, "operator_evacuate", "generator_loss":
		return true
	default:
		return strings.Contains(normalized, "evacuat")
	}
}

func remoteTargetStateDone(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "complete", "failed", "aborted":
		return true
	default:
		return remoteTargetStateIntentionallyRemoved(state)
	}
}

// applyRetiredShardGroupStateLocked reconciles a distributed group's VUsers,
// total capacity, and terminal RuntimeState under tr.mu after shard retirement.
func mergeRemoteGroupTargetsWithShardsLocked(existing map[string]string, shards map[string][]GeneratorShardSummary) map[string]string {
	merged := make(map[string]string, len(existing)+len(shards))
	for groupName, target := range existing {
		if _, trackedByShards := shards[groupName]; !trackedByShards && target != "" {
			merged[groupName] = target
		}
	}
	for groupName, target := range primaryTargetsFromShards(shards) {
		merged[groupName] = target
	}
	return merged
}

// applyRetiredShardGroupStateLocked reconciles a distributed group's VUsers,
// total capacity, and terminal RuntimeState under tr.mu after shard retirement.
func applyRetiredShardGroupStateLocked(test *ManagedTest, groupName string, ended bool, remainingVUsers int) {
	if test == nil || groupName == "" {
		return
	}
	for i := range test.Groups {
		if test.Groups[i].Name != groupName {
			continue
		}
		if test.Groups[i].stageDriven {
			test.Groups[i].currentVUsers = remainingVUsers
		} else {
			test.Groups[i].VUsers = remainingVUsers
		}
		if ended {
			test.Groups[i].VUsers = 0
			test.Groups[i].currentVUsers = 0
			test.Groups[i].RuntimeState = "ended"
			if test.remoteRetiredGroups == nil {
				test.remoteRetiredGroups = make(map[string]bool)
			}
			test.remoteRetiredGroups[groupName] = true
		}
		break
	}
	test.TotalVUsers = capacityVUsersForGroups(test.Groups)
}

func groupScaleFenceLocked(test *ManagedTest, groupName string) uint64 {
	if test == nil {
		return 0
	}
	return test.remoteScaleTopologyEpoch + test.remoteGroupScaleEpochs[groupName]
}

func bumpRemoteGroupScaleEpochLocked(test *ManagedTest, groupName string) {
	if test == nil {
		return
	}
	test.remoteCapEpoch++
	if test.remoteGroupScaleEpochs == nil {
		test.remoteGroupScaleEpochs = make(map[string]uint64)
	}
	test.remoteGroupScaleEpochs[groupName]++
}

func bumpRemoteScaleTopologyEpochLocked(test *ManagedTest) {
	if test == nil {
		return
	}
	test.remoteCapEpoch++
	test.remoteScaleTopologyEpoch++
}

func isWindowlessTerminalMetricsBatch(batch, prior generatorrpc.MetricsBatch) bool {
	if batch.FleetMetrics != nil ||
		len(batch.Transactions) > 0 ||
		len(batch.TransactionMetrics) > 0 ||
		len(batch.DependencyMetrics) > 0 ||
		len(batch.SOAPMetrics) > 0 ||
		len(batch.NetworkProfileMetrics) > 0 ||
		len(batch.ActionMetrics) > 0 ||
		len(batch.ActionDimensionMetrics) > 0 ||
		len(batch.ActionPropertyMetrics) > 0 ||
		len(batch.PropertyMetrics) > 0 ||
		len(batch.JointMetrics) > 0 ||
		batch.JointInfo != nil ||
		len(batch.RegionMetrics) > 0 ||
		batch.Browser != nil ||
		len(batch.BrowserByDevice) > 0 ||
		!batch.Device.Empty() {
		return false
	}
	for _, group := range batch.Groups {
		if group.Metrics != nil || len(group.TransactionMetrics) > 0 || group.Requests > 0 || group.RequestErrors > 0 {
			return false
		}
	}
	batchMark, batchIdentified := distributedCollectionMark(batch)
	priorMark, priorIdentified := distributedCollectionMark(prior)
	if batchIdentified && priorIdentified {
		if batchMark.epoch == priorMark.epoch {
			if batchMark.collection > 0 {
				return batchMark.collection <= priorMark.collection
			}
			return batchMark.publishedAt <= priorMark.publishedAt
		}
		return !(priorMark.epoch == "" || batchMark.epoch == "" || batchMark.epochStartedMs > priorMark.epochStartedMs)
	}
	if batchIdentified && !priorIdentified {
		return false
	}
	if len(batch.CollectionWindows) > 0 ||
		batch.SLAEligible != nil ||
		batch.SLAMissed != nil {
		return false
	}
	return true
}

func cloneGeneratorClockQuality(in *generatorrpc.ClockQuality) *generatorrpc.ClockQuality {
	if in == nil {
		return nil
	}
	copied := *in
	return &copied
}

func carryTerminalGroupCumulativeOnly(prior []generatorrpc.GroupMetric) []generatorrpc.GroupMetric {
	if len(prior) == 0 {
		return nil
	}
	out := make([]generatorrpc.GroupMetric, 0, len(prior))
	for _, group := range prior {
		name := strings.TrimSpace(group.Name)
		if name == "" {
			continue
		}
		entry := generatorrpc.GroupMetric{
			Name:      group.Name,
			Completed: group.Completed,
		}
		if group.CompletedIterations != nil {
			v := *group.CompletedIterations
			entry.CompletedIterations = &v
		}
		out = append(out, entry)
	}
	return out
}

func mergeTerminalRemoteMetricsBatchWithPrior(batch, prior generatorrpc.MetricsBatch) generatorrpc.MetricsBatch {
	windowless := isWindowlessTerminalMetricsBatch(batch, prior)
	if windowless {
		if batch.WindowMs <= 0 && prior.WindowMs > 0 {
			batch.WindowMs = prior.WindowMs
		}
		if batch.RequestCountsVersion == 0 {
			batch.RequestCountsVersion = prior.RequestCountsVersion
		}
		if batch.GroupTransactionsVersion == 0 {
			batch.GroupTransactionsVersion = prior.GroupTransactionsVersion
		}
		if batch.ActionMetricsVersion == 0 {
			batch.ActionMetricsVersion = prior.ActionMetricsVersion
		}
		if batch.LLMSummaryVersion == 0 {
			batch.LLMSummaryVersion = prior.LLMSummaryVersion
		}
		if batch.PhaseSketchVersion == 0 {
			batch.PhaseSketchVersion = prior.PhaseSketchVersion
		}
		if batch.TransactionSLACountsVersion == 0 {
			batch.TransactionSLACountsVersion = prior.TransactionSLACountsVersion
		}
		if len(batch.CollectionWindows) == 0 && len(prior.CollectionWindows) > 0 {
			batch.CollectionWindows = append([]generatorrpc.MetricsCollectionWindow(nil), prior.CollectionWindows...)
			batch.CollectionWindowsComplete = prior.CollectionWindowsComplete
		}
		if len(batch.Transactions) == 0 {
			batch.Transactions = prior.Transactions
		}
		if batch.FleetMetrics == nil {
			batch.FleetMetrics = prior.FleetMetrics
		}
		if len(batch.TransactionMetrics) == 0 {
			batch.TransactionMetrics = prior.TransactionMetrics
		}
		if len(batch.DependencyMetrics) == 0 {
			batch.DependencyMetrics = prior.DependencyMetrics
		}
		if len(batch.SOAPMetrics) == 0 {
			batch.SOAPMetrics = prior.SOAPMetrics
		}
		if len(batch.NetworkProfileMetrics) == 0 {
			batch.NetworkProfileMetrics = prior.NetworkProfileMetrics
		}
		if len(batch.ActionMetrics) == 0 {
			batch.ActionMetrics = prior.ActionMetrics
		}
		if len(batch.ActionDimensionMetrics) == 0 {
			batch.ActionDimensionMetrics = prior.ActionDimensionMetrics
		}
		if len(batch.ActionPropertyMetrics) == 0 {
			batch.ActionPropertyMetrics = prior.ActionPropertyMetrics
		}
		if len(batch.PropertyMetrics) == 0 {
			batch.PropertyMetrics = prior.PropertyMetrics
		}
		if len(batch.JointMetrics) == 0 && batch.JointInfo == nil {
			batch.JointMetrics = prior.JointMetrics
			batch.JointInfo = prior.JointInfo
		}
		if len(batch.RegionMetrics) == 0 {
			batch.RegionMetrics = prior.RegionMetrics
		}
		if batch.Browser == nil {
			batch.Browser = prior.Browser
		}
		if len(batch.BrowserByDevice) == 0 {
			batch.BrowserByDevice = prior.BrowserByDevice
		}
		if batch.SLAEligible == nil && batch.SLAMissed == nil && batch.TransactionSLACountsVersion == prior.TransactionSLACountsVersion {
			batch.SLAEligible = cloneInt64Ptr(prior.SLAEligible)
			batch.SLAMissed = cloneInt64Ptr(prior.SLAMissed)
		}
	}
	if batch.Stats.CompletedIterations == 0 && prior.Stats.CompletedIterations > 0 {
		batch.Stats.CompletedIterations = prior.Stats.CompletedIterations
	}
	if batch.BrowserDocuments == nil && prior.BrowserDocuments != nil {
		batch.BrowserDocuments = prior.BrowserDocuments.Clone()
		if batch.BrowserDocuments != nil && batch.BrowserDocumentsVersion == 0 {
			batch.BrowserDocumentsVersion = prior.BrowserDocumentsVersion
		}
	}
	if batch.MessagingProgress == nil && prior.MessagingProgress != nil {
		batch.MessagingProgress = prior.MessagingProgress.Clone()
		if batch.MessagingProgress != nil && batch.MessagingProgressVersion == 0 {
			batch.MessagingProgressVersion = prior.MessagingProgressVersion
		}
	}
	if batch.HTTPVersionMix == nil && prior.HTTPVersionMix != nil {
		cloned := *prior.HTTPVersionMix
		batch.HTTPVersionMix = &cloned
	}
	if len(batch.Groups) == 0 {
		if windowless {
			batch.Groups = prior.Groups
		} else {
			batch.Groups = carryTerminalGroupCumulativeOnly(prior.Groups)
		}
	} else {
		batch.Groups = carryTerminalGroupTelemetry(batch.Groups, prior.Groups, windowless)
	}
	if len(batch.TransactionResponseTimeSLA) == 0 && len(prior.TransactionResponseTimeSLA) > 0 {
		batch.TransactionResponseTimeSLA = append([]generatorrpc.TransactionResponseTimeSLACompliance(nil), prior.TransactionResponseTimeSLA...)
	}
	if prior.Telemetry != nil && !prior.Telemetry.DroppedResultsUnavailable &&
		(batch.Telemetry == nil || batch.Telemetry.DroppedResultsUnavailable) {
		mergedTelemetry := *prior.Telemetry
		mergedTelemetry.TransportLagQuality = cloneGeneratorClockQuality(prior.Telemetry.TransportLagQuality)
		mergedTelemetry.CollectedAtQuality = cloneGeneratorClockQuality(prior.Telemetry.CollectedAtQuality)
		if batch.Telemetry != nil {
			if batch.Telemetry.ControllerReceivedAtUnixMs > 0 {
				mergedTelemetry.ControllerReceivedAtUnixMs = batch.Telemetry.ControllerReceivedAtUnixMs
			}
			if batch.Telemetry.MissingMetricWindows > mergedTelemetry.MissingMetricWindows {
				mergedTelemetry.MissingMetricWindows = batch.Telemetry.MissingMetricWindows
			}
		}
		batch.Telemetry = &mergedTelemetry
	}
	return batch
}

func deleteRetiredGroupTargetsForEvacuatedTargetLocked(rt *distributedTestRuntime, target string) {
	if rt == nil || target == "" || len(rt.remoteRetiredGroupTargets) == 0 {
		return
	}
	suffix := "\x00" + target
	for key := range rt.remoteRetiredGroupTargets {
		if strings.HasSuffix(key, suffix) {
			delete(rt.remoteRetiredGroupTargets, key)
		}
	}
}

func mergeActiveGroupShardsWithCompletedLocked(test *ManagedTest, excludedTarget string) []GeneratorShardSummary {
	if test == nil {
		return nil
	}
	merged := cloneGroupShardMap(test.remoteGroupShards)
	if merged == nil {
		merged = make(map[string][]GeneratorShardSummary)
	}
	seen := make(map[string]struct{}, len(test.GeneratorShards))
	for groupName, shards := range merged {
		for _, shard := range shards {
			seen[groupName+"\x00"+shard.Target] = struct{}{}
		}
	}
	for _, prev := range test.GeneratorShards {
		if prev.Group == "" || prev.Target == "" || prev.Target == excludedTarget {
			continue
		}
		key := prev.Group + "\x00" + prev.Target
		if _, ok := seen[key]; ok {
			continue
		}
		if test.remoteRetiredGroups[prev.Group] || test.remoteRetiredGroupTargets[key] || remoteTargetStateDone(test.remoteTargetStates[prev.Target]) {
			merged[prev.Group] = append(merged[prev.Group], prev)
			seen[key] = struct{}{}
		}
	}
	return flattenGroupShards(merged)
}

// retireGroupShardTargetLocked removes completedTarget from groupName's shard
// map on a still-running test so SetGroupThroughputCaps, ScaleVUsers, and goal
// sizing only act on surviving active shards. Caller holds tr.mu.
func retireGroupShardTargetLocked(test *ManagedTest, groupName, completedTarget string) bool {
	if test == nil || groupName == "" || completedTarget == "" {
		return false
	}
	shards := test.remoteGroupShards[groupName]
	if len(shards) == 0 {
		if target, ok := test.remoteGroupTargets[groupName]; ok && target != "" && (target == completedTarget || remoteTargetStateDone(test.remoteTargetStates[target])) {
			delete(test.remoteGroupTargets, groupName)
			key := throughputCapKey(target, groupName)
			if test.remoteThroughputCaps != nil {
				delete(test.remoteThroughputCaps, key)
			}
			if test.remoteShardDeliveryCapacity != nil {
				delete(test.remoteShardDeliveryCapacity, key)
			}
			bumpRemoteGroupScaleEpochLocked(test, groupName)
			if test.remoteRetiredGroups == nil {
				test.remoteRetiredGroups = make(map[string]bool)
			}
			test.remoteRetiredGroups[groupName] = true
			if test.remoteRetiredGroupTargets == nil {
				test.remoteRetiredGroupTargets = make(map[string]bool)
			}
			test.remoteRetiredGroupTargets[groupName+"\x00"+target] = true
			test.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(test, "")
			if _, inFlight := test.scaleAdjustmentPrevious[groupName]; !inFlight {
				applyRetiredShardGroupStateLocked(test, groupName, true, 0)
			}
			return true
		}
		return false
	}
	remaining := make([]GeneratorShardSummary, 0, len(shards))
	remainingVUsers := 0
	removed := false
	for _, shard := range shards {
		if shard.Target == completedTarget || remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
			removed = true
			if test.remoteRetiredGroupTargets == nil {
				test.remoteRetiredGroupTargets = make(map[string]bool)
			}
			test.remoteRetiredGroupTargets[groupName+"\x00"+shard.Target] = true
			shardKey := throughputCapKey(shard.Target, groupName)
			if test.remoteThroughputCaps != nil {
				delete(test.remoteThroughputCaps, shardKey)
			}
			if test.remoteShardDeliveryCapacity != nil {
				delete(test.remoteShardDeliveryCapacity, shardKey)
			}
			continue
		}
		remaining = append(remaining, shard)
		remainingVUsers += max(shard.VUsers, 0)
	}
	if !removed {
		return false
	}
	test.remoteGroupShards[groupName] = remaining
	test.remoteGroupTargets = mergeRemoteGroupTargetsWithShardsLocked(test.remoteGroupTargets, test.remoteGroupShards)
	key := throughputCapKey(completedTarget, groupName)
	if test.remoteThroughputCaps != nil {
		delete(test.remoteThroughputCaps, key)
	}
	if test.remoteShardDeliveryCapacity != nil {
		delete(test.remoteShardDeliveryCapacity, key)
	}
	bumpRemoteGroupScaleEpochLocked(test, groupName)
	if len(remaining) > 0 && test.ScenarioMode == "goal_oriented" {
		test.remoteCapSyncPending = true
	}
	if len(remaining) == 0 {
		if test.remoteRetiredGroups == nil {
			test.remoteRetiredGroups = make(map[string]bool)
		}
		test.remoteRetiredGroups[groupName] = true
	}
	test.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(test, "")
	if _, inFlight := test.scaleAdjustmentPrevious[groupName]; !inFlight {
		applyRetiredShardGroupStateLocked(test, groupName, len(remaining) == 0, remainingVUsers)
	}
	return true
}

// retireCompletedRemoteTargetShardsLocked removes a completed generator's
// shards (and legacy remoteGroupTargets mappings) from a still-running test so
// ScaleVUsers, goal sizing, and max_vusers guards only see active shards. Caller
// holds tr.mu.
func retireCompletedRemoteTargetShardsLocked(test *ManagedTest, completedTarget string) bool {
	if test == nil || completedTarget == "" {
		return false
	}
	retired := false
	seen := make(map[string]bool, len(test.remoteGroupShards)+len(test.remoteGroupTargets))
	for groupName := range test.remoteGroupShards {
		seen[groupName] = true
		if retireGroupShardTargetLocked(test, groupName, completedTarget) {
			retired = true
		}
	}
	for groupName := range test.remoteGroupTargets {
		if seen[groupName] {
			continue
		}
		if retireGroupShardTargetLocked(test, groupName, completedTarget) {
			retired = true
		}
	}
	return retired
}

func (b *distributedExecutionBackend) applyRemoteMetricsBatch(tr *TestRunner, test *ManagedTest, target string, batch generatorrpc.MetricsBatch) (*LiveMetrics, string, string) {
	live, finalStatus, finalError, _, _ := b.applyRemoteMetricsBatchWithFreshness(tr, test, target, batch, false)
	return live, finalStatus, finalError
}

// applyStoredRemoteMetricsBatch publishes the newest snapshot already accepted
// for target. Callers are responsible for ensuring one accepted window maps to
// at most one call (the immediate path or the token-fenced delayed flush).
func (b *distributedExecutionBackend) applyStoredRemoteMetricsBatch(tr *TestRunner, test *ManagedTest, target string, fences ...distributedMetricsConsumerFence) (*LiveMetrics, string, string, bool, distributedMetricsPublication) {
	return b.applyRemoteMetricsBatchWithFreshness(tr, test, target, generatorrpc.MetricsBatch{}, true, fences...)
}

// applyRemoteMetricsBatchWithFreshness reports whether the supplied metrics
// state was accepted for publication. A rejected duplicate/stale batch still
// returns the current aggregate for compatibility with direct callers, but
// fresh=false keeps it out of threshold alert and stop evaluation.
func (b *distributedExecutionBackend) applyRemoteMetricsBatchWithFreshness(tr *TestRunner, test *ManagedTest, target string, batch generatorrpc.MetricsBatch, alreadyStored bool, fences ...distributedMetricsConsumerFence) (*LiveMetrics, string, string, bool, distributedMetricsPublication) {
	if !alreadyStored && validateReverseReportedIdentity(target, batch.GeneratorID) != nil {
		return nil, "", "", false, distributedMetricsPublication{}
	}
	if !alreadyStored {
		batch.RegionMetrics = controllerApprovedRegionMetrics(batch.RegionMetrics, b.regionForTarget(target))
	}
	tr.mu.Lock()
	accepted := false
	revision := uint64(0)
	if alreadyStored {
		if test.remoteMetricsBatchesByTarget == nil {
			tr.mu.Unlock()
			return nil, "", "", false, distributedMetricsPublication{}
		}
		stored, ok := test.remoteMetricsBatchesByTarget[target]
		if !ok || isTerminalRemoteLifecycle(stored.LifecycleState) {
			tr.mu.Unlock()
			return nil, "", "", false, distributedMetricsPublication{}
		}
		if len(fences) > 0 && !distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fences[0], false) {
			tr.mu.Unlock()
			return nil, "", "", false, distributedMetricsPublication{}
		}
		batch = stored
		accepted = true
		revision = test.remoteMetricsAcceptedRevision
	} else {
		if len(fences) > 0 && !distributedMetricsConsumerFenceCurrentLocked(tr, test, target, fences[0], isTerminalRemoteLifecycle(batch.LifecycleState)) {
			tr.mu.Unlock()
			return nil, "", "", false, distributedMetricsPublication{}
		}
		if test.remoteMetricsBatchesByTarget == nil {
			test.remoteMetricsBatchesByTarget = make(map[string]generatorrpc.MetricsBatch)
		}
		own := batch
		noteRemoteDevicesOpenedLocked(test, target, own.Groups)
		noteRemoteDeviceSessionErrorsLocked(test, own.Transactions)
		// A terminal lifecycle batch (COMPLETE/FAILED/ABORTED) is a state signal
		// that the generator emits with no transaction window
		// (metricsBatchForState). Don't let it erase the metrics already reported
		// for this target.
		if isTerminalRemoteLifecycle(batch.LifecycleState) {
			if prior, ok := test.remoteMetricsBatchesByTarget[target]; ok {
				batch = mergeTerminalRemoteMetricsBatchWithPrior(batch, prior)
			}
		}
		if prior, ok := test.remoteMetricsBatchesByTarget[target]; ok && !remoteMetricsBatchSupersedes(prior, batch) {
			// A terminal batch can win storage/target-lifecycle handling before an
			// unrelated topology generation changes, then lose guarded live
			// publication. Its consumer must be able to recompute and republish
			// that same terminal snapshot under a rebased, still-owned fence.
			// Production terminal retries are always stream-bound; ordinary
			// duplicate/direct callers remain stale.
			terminalRepublication := isTerminalRemoteLifecycle(batch.LifecycleState) &&
				len(fences) > 0 &&
				fences[0].enforced &&
				strings.EqualFold(strings.TrimSpace(test.remoteTargetStates[target]), strings.TrimSpace(batch.LifecycleState))
			if terminalRepublication {
				// Keep the accepted collection's timing ownership, including a
				// replay marker, when retrying a guarded publication.
				batch = prior
				accepted = true
				test.remoteMetricsAcceptedRevision++
				revision = test.remoteMetricsAcceptedRevision
				stageRecorderLocked(test).observeGeneratorBatch(target, batch)
				if test.liveBrowserIntelligence != nil {
					ownForLive := own
					ownForLive.Telemetry = batch.Telemetry
					test.liveBrowserIntelligence.observeGeneratorBatch(target, ownForLive, isTerminalRemoteLifecycle(batch.LifecycleState))
				}
			} else {
				batch = prior
			}
		} else {
			carryRemoteHTTPVersionMixLocked(test, target, &batch)
			fresh := countDistributedWindowLocked(test, target, own, &batch)
			acceptRemoteDeviceSummaryLocked(test, target, &batch, fresh)
			observeRemoteShardDeliveryLocked(test, target, own)
			test.remoteMetricsBatchesByTarget[target] = batch
			accepted = true
			test.remoteMetricsAcceptedRevision++
			revision = test.remoteMetricsAcceptedRevision
			stageRecorderLocked(test).observeGeneratorBatch(target, batch)
			if test.liveBrowserIntelligence != nil {
				ownForLive := own
				ownForLive.Telemetry = batch.Telemetry
				test.liveBrowserIntelligence.observeGeneratorBatch(target, ownForLive, isTerminalRemoteLifecycle(batch.LifecycleState))
			}
			stageDistributedGoalErrorWindowLocked(tr, test, target, batch)
		}
	}
	batches := make(map[string]generatorrpc.MetricsBatch, len(test.remoteMetricsBatchesByTarget))
	collections := make(map[string]distributedWindowMark, len(test.remoteMetricsBatchesByTarget))
	timings := make(map[string]distributedPublicationTiming, len(test.remoteMetricsBatchesByTarget))
	for key, value := range test.remoteMetricsBatchesByTarget {
		if collection, identified := distributedCollectionMark(value); identified {
			collections[key] = collection
			telemetry := *value.Telemetry
			telemetry.CollectionPublished = test.runTotals.publishedWindows[key].sameCollection(collection)
			value.Telemetry = &telemetry
		}
		if value.Telemetry != nil {
			timingTelemetry := *value.Telemetry
			if timingTelemetry.WindowMs == 0 && value.WindowMs > 0 {
				timingTelemetry.WindowMs = value.WindowMs
			}
			timings[key] = distributedPublicationTiming{lifecycleState: value.LifecycleState, telemetry: timingTelemetry}
		}
		batches[key] = value
	}
	publication := distributedMetricsPublication{}
	if accepted {
		publication = distributedMetricsPublication{
			revision:            revision,
			executionGeneration: test.executionGeneration,
			topologyGeneration:  test.remoteControlGeneration,
			terminal:            isTerminalRemoteLifecycle(batch.LifecycleState),
			finalizing:          strings.EqualFold(strings.TrimSpace(batch.LifecycleState), generatorrpc.MetricsLifecycleFinalizing),
			target:              target,
			errorWindows:        make(map[string]distributedGoalErrorAccumulator, len(test.remoteGoalAcceptedErrorWindows)),
			collections:         collections,
			timings:             timings,
			sources:             len(batches),
		}
		if len(fences) > 0 && fences[0].enforced {
			publication.stream = fences[0].stream
			publication.streamBound = true
		}
		for source, window := range test.remoteGoalAcceptedErrorWindows {
			publication.errorWindows[source] = window
		}
	}
	if test.remoteTargetStates == nil {
		test.remoteTargetStates = make(map[string]string)
	}
	ignoreTargetTerminal := remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[target])
	finalStatus := ""
	finalError := ""
	retiredAny := false
	capSyncNeeded := false
	if !test.remoteFinalizing && !ignoreTargetTerminal {
		noteRemoteLoadEndedLocked(test, target, batch.LifecycleState, time.Now())
		switch batch.LifecycleState {
		case "ABORTED":
			test.remoteTargetStates[target] = "ABORTED"
			bumpRemoteScaleTopologyEpochLocked(test)
			deleteDistributedTargetThroughputCapStateLocked(&test.distributedTestRuntime, target)
			finalStatus = "ABORTED"
			finalError = batch.LifecycleError
			test.remoteFinalizing = true
		case "FAILED":
			test.remoteTargetStates[target] = "FAILED"
			bumpRemoteScaleTopologyEpochLocked(test)
			deleteDistributedTargetThroughputCapStateLocked(&test.distributedTestRuntime, target)
			finalStatus = "FAILED"
			finalError = b.remoteTargetFailureMessageLocked(test, target, "failed", firstNonEmpty(batch.LifecycleError, "remote generator reported failure"), time.Now())
			test.remoteFinalizing = true
		case "COMPLETE":
			test.remoteTargetStates[target] = "COMPLETE"
			bumpRemoteScaleTopologyEpochLocked(test)
			deleteDistributedTargetThroughputCapStateLocked(&test.distributedTestRuntime, target)
			allComplete := true
			for remoteTarget := range test.remoteClientsByTarget {
				state := test.remoteTargetStates[remoteTarget]
				if !strings.EqualFold(state, "COMPLETE") && !strings.EqualFold(state, "completed") && !remoteTargetStateIntentionallyRemoved(state) {
					allComplete = false
					break
				}
			}
			if len(test.remoteClientsByTarget) == 0 {
				state := test.remoteTargetStates[target]
				allComplete = strings.EqualFold(state, "COMPLETE") || strings.EqualFold(state, "completed")
			}
			if allComplete {
				if test.Status == "STOPPING" && !test.remoteLoadEndedBeforeStop && (!test.stopAtTriggered || test.StoppedBySubject != "" || test.autoStopTrigger != nil) {
					finalStatus = "ABORTED"
				} else {
					finalStatus = "COMPLETE"
					test.remoteWorkloadCompleted = true
				}
				test.remoteFinalizing = true
			} else {
				if retireCompletedRemoteTargetShardsLocked(test, target) {
					retiredAny = true
				}
				if test.ScenarioMode == "goal_oriented" {
					// Surviving shards must immediately pick up the completed shard's
					// share of the group throughput cap on the next metrics sync.
					test.remoteCapSyncPending = true
				}
			}
		default:
			if accepted {
				for peerTarget, peerBatch := range batches {
					if isTerminalRemoteLifecycle(peerBatch.LifecycleState) || remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[peerTarget]) {
						continue
					}
					for _, groupMetric := range peerBatch.Groups {
						if !groupMetric.Completed {
							continue
						}
						groupName := strings.TrimSpace(groupMetric.Name)
						if groupName != "" && retireGroupShardTargetLocked(test, groupName, peerTarget) {
							retiredAny = true
						}
					}
				}
			}
		}
	}
	if retiredAny {
		capSyncNeeded = distributedGroupCapNeedsSyncLocked(test, time.Now().UTC())
		if capSyncNeeded && test.goalControl == nil && (test.Status == "RUNNING" || test.Status == "PAUSED") && !test.remoteFinalizing {
			test.goalControl = &goalControllerState{}
		}
	}
	observationValidUntil := distributedObservationValidUntilLocked(test, batches, time.Now())
	tr.mu.Unlock()
	if retiredAny && tr != nil {
		tr.scheduleReconcileRetiredShardAccounting(test.ID)
		if capSyncNeeded {
			go tr.syncGoalThroughputCaps(test.ID)
		}
	}
	if accepted && !alreadyStored {
		if finalStatus != "" {
			tr.persistTelemetryCheckpointImmediate(test)
		} else {
			tr.persistTelemetryCheckpoint(test)
		}
	}

	// aggregateDistributedMetricsBatches only reads test.ID + the batches
	// snapshot, so it is safe to run without the lock. Goal-controller mutation
	// is deliberately deferred until this publication wins guarded admission.
	aggregated, fleetTPS, groupTPS := aggregateDistributedMetricsBatches(test.ID, batches)
	tr.mu.Lock()
	live := buildLiveMetricsFromDistributedBatch(test, aggregated, fleetTPS, groupTPS)
	if live.Telemetry != nil {
		live.Telemetry.Sources, live.Telemetry.Loss = telemetrySourceRollupLocked(test)
		live.Telemetry.Coverage = telemetryLiveCoverageLocked(test, time.Now())
	}
	qualifyExpectedMessagingProgress(test, live, batches)
	qualifyExpectedGroupCapWaitingLocked(test, live, batches)
	if live.Telemetry != nil {
		// A cold assigned peer is absent from the resident batch map. Its missing
		// counter must not qualify the observed subset as whole-fleet zero loss.
		for peer := range test.remoteClientsByTarget {
			if remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[peer]) {
				continue
			}
			peerBatch, present := batches[peer]
			if !present || peerBatch.Telemetry == nil || peerBatch.Telemetry.DroppedResultsUnavailable {
				live.Telemetry.DroppedResultsAvailable = false
			}
		}
	}
	if live.NativeEvidence != nil {
		live.NativeEvidence.Publication = nativePublicationEvidence(target, collectionEvidenceBatchLocked(test, target, batch), batches, runJointProjection(test))
		// Include assigned peers before their first metric batch, so cold or lost
		// sources cannot make a partial fleet appear completely covered.
		expected := make([]string, 0, len(test.remoteClientsByTarget))
		for peer := range test.remoteClientsByTarget {
			if !remoteTargetStateIntentionallyRemoved(test.remoteTargetStates[peer]) {
				expected = append(expected, peer)
			}
		}
		if len(expected) > 0 {
			sort.Strings(expected)
			live.NativeEvidence.Publication.ExpectedSources = expected
		}
	}
	live.ObservationValidUntil = &observationValidUntil
	applyRuntimeGoalTargetsToLiveMetrics(test, live)
	tr.mu.Unlock()
	live.GeneratorResources = b.buildGeneratorResourceSnapshots(test, batches)
	if inventory, _ := tr.cachedGeneratorInventorySnapshot(); len(inventory) > 0 {
		for _, entry := range inventory {
			for _, resource := range live.GeneratorResources {
				if resource.Target == entry.Target {
					resource.PodCapacity = entry.PodCapacity
				}
			}
		}
	}
	return live, finalStatus, finalError, accepted, publication
}

func controllerApprovedRegionMetrics(in []generatorrpc.MetricAggregate, region string) []generatorrpc.MetricAggregate {
	region = strings.TrimSpace(region)
	if region == "" || len(in) == 0 {
		return nil
	}
	normalized := make([]generatorrpc.MetricAggregate, 0, len(in))
	for _, aggregate := range in {
		aggregate.Name = region
		normalized = append(normalized, aggregate)
	}
	return mergeGeneratorMetricAggregateSeries(normalized)
}

func distributedBatchErrorCount(batch generatorrpc.MetricsBatch) int64 {
	if batch.FleetMetrics != nil {
		return batch.FleetMetrics.Errors
	}
	var errors int64
	for _, tx := range batch.Transactions {
		if !tx.Success {
			errors++
		}
	}
	return errors
}

// qualifyExpectedGroupCapWaitingLocked leaves a sharded group's cap-waiting
// state unknown until every active assigned shard has reported active VUsers
// with a cap-waiting sample (or completed), preventing a cold or newly-scaled
// peer from making a partial shard subset read as all-shards-waiting.
// Caller holds tr.mu.
func qualifyExpectedGroupCapWaitingLocked(test *ManagedTest, live *LiveMetrics, batches map[string]generatorrpc.MetricsBatch) {
	if test == nil || live == nil || len(test.remoteGroupShards) == 0 || len(live.GroupMetrics) == 0 {
		return
	}
	for groupName, groupLive := range live.GroupMetrics {
		if groupLive == nil || (groupLive.CapWaitingVUsers == nil && groupLive.capAllShardsWaiting == nil) {
			continue
		}
		for _, shard := range test.remoteGroupShards[groupName] {
			if shard.VUsers <= 0 || shard.Target == "" || remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
				continue
			}
			peerBatch, present := batches[shard.Target]
			if !present {
				groupLive.CapWaitingVUsers = nil
				groupLive.capAllShardsWaiting = nil
				break
			}
			if isTerminalRemoteLifecycle(peerBatch.LifecycleState) {
				continue
			}
			observed := false
			for _, gm := range peerBatch.Groups {
				if strings.TrimSpace(gm.Name) != groupName {
					continue
				}
				if gm.Completed || (gm.ActiveVUsers > 0 && gm.ThroughputCapWaiting != nil) {
					observed = true
				}
				break
			}
			if !observed {
				groupLive.CapWaitingVUsers = nil
				groupLive.capAllShardsWaiting = nil
				break
			}
		}
	}
}

func (b *distributedExecutionBackend) completeDistributedTestRun(tr *TestRunner, test *ManagedTest, finalStatus string, finalError string) {
	completedAt := atMicrosecond(time.Now())
	tr.mu.RLock()
	elk, dynatrace := test.elkArtifacts, test.dynatraceArtifacts
	finalStatus, finalError = deviceGroupsFinalState(test.Groups, remoteDevicesOpenedLocked(test), finalStatus, finalError)
	finalError = withDeviceSessionError(test.Groups, finalError, test.remoteDeviceErrors)
	if ended, all := remoteLoadEndedLocked(test); all && !ended.IsZero() && finalStatus != "FAILED" {
		// What the generators waited for after the load is not part of it.
		completedAt = atMicrosecond(ended)
	}
	tr.mu.RUnlock()
	elk.stopMonitoring()
	dynatrace.stopMonitoring()
	tr.stopAndJoinLiveBrowserIntelligence(test, completedAt)
	if finalStatus == "FAILED" || finalStatus == "ABORTED" {
		// Failure/abort cleanup and archive transfer are best effort and may be
		// slow when a target is unreachable. Publish the already-derived terminal
		// outcome durably before attempting remote cleanup so the run cannot
		// remain visibly active behind transport or archive timeouts.
		// Snapshot controller-owned target/resource evidence before terminal
		// compaction reduces canonical history to its latest point.
		targetHistory := snapshotRemoteArchiveTargetHistory(tr, test)
		if test.cancel != nil {
			test.cancel()
		}
		if err := tr.completeTestRun(test, finalStatus, completedAt, finalError, nil); err != nil {
			slog.Error("distributed terminal transition remains retryable after bounded persistence retries", "test_id", test.ID, "status", finalStatus, "error", err)
		}
		// An ABORTED outcome represents forced/abrupt teardown. Once a graceful
		// stop has been upgraded to abort, cleanup retries must never downgrade
		// the generator intent back to graceful.
		gracefulCleanup := finalStatus != "ABORTED"
		if err := b.stopRemainingRemoteTargets(tr, test, gracefulCleanup); err != nil {
			slog.Warn("failed to stop remaining remote targets after distributed terminal outcome", "test_id", test.ID, "status", finalStatus, "error", err)
		}
		unlockArchiveCommit := tr.lockArchiveCommitFence(test.ID)
		tr.mu.RLock()
		owned := tr.tests[test.ID] == test
		tr.mu.RUnlock()
		var archiveRecord *storage.RunArchiveRecord
		var archiveErr error
		if owned {
			archiveRecord, archiveErr = b.stageRemoteArchiveWithTargetHistory(tr, test, finalStatus, finalError, completedAt, false, targetHistory)
		}
		b.closeRemoteResources(tr, test)
		if archiveErr != nil {
			tr.recordRemoteArchiveFailure(test, storage.RunArchiveFailureRemoteCollection)
			unlockArchiveCommit()
			slog.Error("failed to collect best-effort archive after distributed terminal outcome", "test_id", test.ID, "status", finalStatus, "error", archiveErr)
			return
		}
		if archiveRecord != nil {
			tr.persistAndAttachRunArchiveUnderFence(test, archiveRecord)
		} else if owned {
			tr.recordRemoteArchiveFailure(test, storage.RunArchiveFailureRemoteUnavailable)
		}
		tr.mu.RLock()
		archiveTerminal := archiveRecord != nil && test.Archive != nil
		tr.mu.RUnlock()
		unlockArchiveCommit()
		if b.releaseRunCapacity != nil {
			b.releaseRunCapacity(test, archiveTerminal)
		}
		return
	}
	unlockArchiveCommit := tr.lockArchiveCommitFence(test.ID)
	tr.mu.RLock()
	owned := tr.tests[test.ID] == test
	tr.mu.RUnlock()
	if !owned {
		unlockArchiveCommit()
		b.closeRemoteResources(tr, test)
		if test.cancel != nil {
			test.cancel()
		}
		return
	}
	archiveRecord, archiveErr := b.stageRemoteArchive(tr, test, finalStatus, finalError, completedAt, finalStatus == "COMPLETE")
	staged := archiveRecord != nil
	if archiveErr != nil && !isArchiveOutputAdmissionError(archiveErr) {
		finalStatus = "FAILED"
		finalError = testexec.AppendRunError(finalError, "remote archive stage failed", archiveErr)
	} else if archiveErr != nil {
		// The generators finished; controller output capacity only prevents
		// archive availability. The durable failure marker below and retained
		// source intent expose recovery without rewriting the execution result.
		slog.Error("distributed archive output admission failed without changing the execution outcome", "test_id", test.ID, "error", archiveErr)
	}
	b.closeRemoteResources(tr, test)
	if test.cancel != nil {
		test.cancel()
	}
	if archiveRecord != nil {
		// Commit terminality before creating/publishing the archive intent. If the
		// controller crashes after staging, startup orphan recovery now sees the
		// authoritative terminal row instead of reconciling the run as FAILED.
		err := tr.persistStoredTerminalTestStatusUnlocked(test, finalStatus, &completedAt, finalError)
		if isStoredTestTransitionCancelled(err) {
			// The durable row was deleted by the current owner; this stale remote
			// completion must not publish an archive or enqueue publication retries.
			archiveRecord = nil
			err = nil
		}
		if err == nil && archiveRecord != nil {
			// The execution outcome is already durable and all generator data has
			// been collected. Publish terminal API/WS state before potentially slow
			// object publication; the catalog remains absent until its own commit.
			err = tr.completeTestRunUnderArchiveFence(test, finalStatus, completedAt, finalError, nil)
		}
		if err == nil {
			if archiveRecord != nil {
				publishCtx, cancel := context.WithTimeout(context.Background(), archiveFinalizationAttemptTimeout)
				err = tr.finalizeRunArchiveDurablyUnderFence(publishCtx, test, archiveRecord, true)
				cancel()
			}
		}
		if err != nil {
			// The archive manifest already contains the authoritative execution
			// outcome. Publication/catalog failures remain in the durable outbox and
			// must not rewrite that outcome.
			slog.Error("distributed archive publication remains durably retryable", "test_id", test.ID, "error", err)
			tr.enqueueRunArchiveFinalizationRetry(test, archiveRecord, true)
			archiveRecord = nil
		}
	}
	if err := tr.completeTestRunUnderArchiveFence(test, finalStatus, completedAt, finalError, archiveRecord); err != nil {
		slog.Error("distributed terminal transition remains retryable after bounded persistence retries", "test_id", test.ID, "status", finalStatus, "error", err)
	}
	if !staged {
		// No archive of this run was staged here, so no commit of one will
		// release the joint batches held for its sidecar (B5); a recovery
		// archive written later is marked truncated.
		tr.mu.Lock()
		releaseHeldJointPublicationsLocked(test)
		tr.mu.Unlock()
	}
	if archiveErr != nil {
		tr.recordRemoteArchiveFailure(test, storage.RunArchiveFailureRemoteCollection)
	}
	unlockArchiveCommit()
	if b.releaseRunCapacity != nil {
		tr.mu.RLock()
		archiveTerminal := archiveRecord != nil && test.Archive != nil
		tr.mu.RUnlock()
		b.releaseRunCapacity(test, archiveTerminal)
	}
}

func (tr *TestRunner) persistAndAttachRunArchive(test *ManagedTest, archiveRecord *storage.RunArchiveRecord) {
	if tr == nil || test == nil || archiveRecord == nil {
		return
	}
	unlockArchiveCommit := tr.lockArchiveCommitFence(test.ID)
	defer unlockArchiveCommit()
	tr.persistAndAttachRunArchiveUnderFence(test, archiveRecord)
}

func (tr *TestRunner) persistAndAttachRunArchiveUnderFence(test *ManagedTest, archiveRecord *storage.RunArchiveRecord) {
	tr.mu.RLock()
	owned := tr.tests[test.ID] == test
	tr.mu.RUnlock()
	if !owned {
		return
	}
	publishCtx, cancel := context.WithTimeout(context.Background(), archiveFinalizationAttemptTimeout)
	err := tr.finalizeRunArchiveDurablyUnderFence(publishCtx, test, archiveRecord, true)
	cancel()
	if err != nil {
		slog.Error("distributed archive publication remains durably retryable", "test_id", test.ID, "error", err)
		tr.enqueueRunArchiveFinalizationRetry(test, archiveRecord, true)
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.tests[test.ID] != test {
		return
	}
	announce := !sameAttachedArchive(test.Archive, archiveRecord)
	test.Archive = archiveRecord
	tr.archives[test.ID] = archiveRecord
	if announce {
		tr.notifyArchiveAttached(test.ID)
	}
}

const distributedFailureCleanupTimeout = time.Second

func (b *distributedExecutionBackend) stopRemainingRemoteTargets(tr *TestRunner, test *ManagedTest, graceful bool) error {
	tr.mu.RLock()
	hasRemoteTargets := len(test.remoteClientsByTarget) > 0 || test.remoteClient != nil || strings.TrimSpace(test.remoteTarget) != ""
	tr.mu.RUnlock()
	if !hasRemoteTargets {
		return nil
	}
	cleanupTimeout := min(b.timeout, distributedFailureCleanupTimeout)
	if cleanupTimeout <= 0 {
		cleanupTimeout = distributedFailureCleanupTimeout
	}
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cleanupCancel()
	unlockControl, err := tr.lockTestLifecycleControl(cleanupCtx, test.ID)
	if err != nil {
		return fmt.Errorf("acquire remote stop lifecycle control: %w", err)
	}
	defer unlockControl()

	tr.mu.RLock()
	clientsByTarget, single, remoteTarget := cloneClientMap(test.remoteClientsByTarget), test.remoteClient, test.remoteTarget
	executionGeneration := test.executionGeneration
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	states := make(map[string]string, len(test.remoteTargetStates))
	for k, v := range test.remoteTargetStates {
		states[k] = v
	}
	tr.mu.RUnlock()
	clients, err := b.clientsFromSnapshot(clientsByTarget, single, remoteTarget)
	if err != nil {
		return err
	}
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	type stopResult struct {
		target string
		err    error
	}
	results := make(chan stopResult, len(targets))
	pending := 0
	for _, target := range targets {
		if isTerminalRemoteLifecycle(states[target]) {
			continue
		}
		pending++
		target := target
		go func() {
			_, stopErr := stopGeneratorTestWithToken(cleanupCtx, clients[target], test.ID, graceful, executionGeneration, runSupervisionToken)
			results <- stopResult{target: target, err: stopErr}
		}()
	}

	stopErrs := make([]error, 0)
	for pending > 0 {
		select {
		case <-cleanupCtx.Done():
			return errors.Join(errors.Join(stopErrs...), fmt.Errorf("remote stop cleanup deadline: %w", cleanupCtx.Err()))
		case result := <-results:
			pending--
			if result.err == nil {
				continue
			}
			code := grpcStatus.Code(result.err)
			if code == grpcCodes.Canceled || code == grpcCodes.Unavailable || code == grpcCodes.NotFound {
				continue
			}
			stopErrs = append(stopErrs, fmt.Errorf("stop remote target %s: %w", result.target, result.err))
		}
	}
	return errors.Join(stopErrs...)
}

func (b *distributedExecutionBackend) probeGeneratorLoad(ctx context.Context, target string, client generatorClient) generatorLoadSnapshot {
	snapshot := generatorLoadSnapshot{
		Target:      target,
		GeneratorID: target,
		// Failed probes supply no capacity evidence. In particular, callers
		// must not mistake an unreachable generator for an unlimited one.
	}
	heartbeat, err := client.OpenHeartbeat(ctx)
	if err != nil {
		slog.Warn("open generator heartbeat failed during placement", "target", target, "error", err)
		return snapshot
	}
	defer heartbeat.CloseSend()
	if err := heartbeat.Send(generatorrpc.Heartbeat{GeneratorID: "controller", TimestampUnixMs: time.Now().UnixMilli()}); err != nil {
		slog.Warn("send generator heartbeat probe failed during placement", "target", target, "error", err)
		return snapshot
	}
	response, err := heartbeat.Receive()
	if err != nil {
		slog.Warn("receive generator heartbeat probe failed during placement", "target", target, "error", err)
		return snapshot
	}
	if err := validateReverseReportedIdentity(target, response.GeneratorID); err != nil {
		slog.Warn("generator heartbeat identity rejected", "target", target, "error", err)
		return snapshot
	}
	snapshot.GeneratorID = response.GeneratorID
	snapshot.PodCapacity = generatorrpc.PodCapacityFromProto(response.PodCapacity)
	if snapshot.PodCapacity != nil {
		snapshot.PodCapacity.ObservedAtUnixMS = time.Now().UnixMilli()
	}
	if snapshot.GeneratorID == "" {
		snapshot.GeneratorID = target
	}
	b.recordGeneratorIdentity(target, snapshot.GeneratorID)
	snapshot.AvailableCapacity = response.AvailableCapacity
	snapshot.Stats = response.Stats
	snapshot.CPULimitCores = response.CPULimitCores
	snapshot.MemoryLimitBytes = response.MemoryLimitBytes
	snapshot.MaxVUsers = response.MaxVUsers
	snapshot.Version = strings.TrimSpace(response.Version)
	snapshot.SupportedProtocols = normalizedProtocolList(response.SupportedProtocols)
	snapshot.CompatibleFeatures = normalizedProtocolList(response.CompatibleFeatures)
	snapshot.RuntimeCapacities = cloneProtocolRuntimeCapacities(response.RuntimeCapacities)
	snapshot.JavaHost = javaHostCapabilitySummary(response.JavaHost, response.CompatibleFeatures)
	snapshot.RunSupervisionExpirationsTotal = response.RunSupervisionExpirationsTotal
	snapshot.RunSupervisionEscalationsTotal = response.RunSupervisionEscalationsTotal
	snapshot.LastSafetyExit = cloneRemoteGeneratorSafetyExitEvidence(response.LastSafetyExit)
	snapshot.SafetyExits = cloneRemoteGeneratorSafetyExitEvidenceList(response.SafetyExits)
	snapshot.HeartbeatOK = true
	return snapshot
}

// testActiveRuntimeLocked is the run's pause-aware active time since its
// coordinated StartedAt. The caller holds tr.mu.
func testActiveRuntimeLocked(test *ManagedTest, now time.Time) time.Duration {
	if test == nil || test.StartedAt == nil {
		return 0
	}
	active := now.Sub(test.StartedAt.UTC()) - test.CumulativePause
	if test.PausedAt != nil && !test.PausedAt.IsZero() && now.After(*test.PausedAt) {
		pauseStart := test.PausedAt.UTC()
		if pauseStart.Before(test.StartedAt.UTC()) {
			pauseStart = test.StartedAt.UTC()
		}
		active -= now.Sub(pauseStart)
	}
	return active
}
