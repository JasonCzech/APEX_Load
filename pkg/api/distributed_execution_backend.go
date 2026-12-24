package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/distributed/generatorrpc"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/storage"
	grpcCodes "google.golang.org/grpc/codes"
	grpcStatus "google.golang.org/grpc/status"
)

const (
	maxDistributedTargetsPerRun       = 256
	maxStartupRollbackStopConcurrency = 16
	// maxDistributedStartupAssignmentWorkers bounds how many generators are
	// staged and assigned concurrently during distributed startup.
	maxDistributedStartupAssignmentWorkers = 16
)

var errDistributedGeneratorTargetUnknown = errors.New("distributed generator target is not recorded")

func authoredMessageDetailMaxItems(script *dsl.Script) int {
	if script == nil || script.Config.Results.MessageDetail == nil {
		return 0
	}
	if value := script.Config.Results.MessageDetail.MaxItems; value > 0 {
		return min(value, 4096)
	}
	return 128
}

func authoredMessageDetailMaxItemBytes(script *dsl.Script) int64 {
	if script == nil || script.Config.Results.MessageDetail == nil {
		return 0
	}
	if value := script.Config.Results.MessageDetail.MaxItemBytes; value > 0 {
		return min(value, int64(16<<20))
	}
	return 1 << 20
}

func authoredMessageDetailMaxTotalBytes(script *dsl.Script) int64 {
	if script == nil || script.Config.Results.MessageDetail == nil {
		return 0
	}
	if value := script.Config.Results.MessageDetail.MaxTotalBytes; value > 0 {
		return min(value, int64(1<<30))
	}
	return 16 << 20
}

func validateDistributedRunTargetCount(targets []string) error {
	if len(targets) > maxDistributedTargetsPerRun {
		return fmt.Errorf("distributed run targets %d generators; limit is %d", len(targets), maxDistributedTargetsPerRun)
	}
	return nil
}

type generatorDial func(ctx context.Context, target string) (generatorClient, error)

type generatorClient interface {
	DistributeScript(ctx context.Context, script generatorrpc.Script) (generatorrpc.ScriptResult, error)
	AssignWork(ctx context.Context, assignment generatorrpc.Assignment) (generatorrpc.AssignmentResult, error)
	AdjustVUsers(ctx context.Context, adjustment generatorrpc.VUserAdjustment) (generatorrpc.AdjustmentResult, error)
	AdjustDuration(ctx context.Context, adjustment generatorrpc.DurationAdjustment) (generatorrpc.DurationResult, error)
	OpenMetricsStream(ctx context.Context) (*generatorrpc.MetricsStream, error)
	OpenHeartbeat(ctx context.Context) (*generatorrpc.HeartbeatStream, error)
	StopTest(ctx context.Context, testID string, graceful bool) (generatorrpc.StopResult, error)
	GetArchiveArtifact(ctx context.Context, request generatorrpc.ArchiveArtifactRequest) ([]byte, error)
	Close() error
}

type setupTimeoutMetricsClient interface {
	OpenMetricsStreamWithSetupTimeout(parent context.Context, setupTimeout time.Duration) (*generatorrpc.MetricsStream, error)
}

type coordinatedWorkCommitClient interface {
	CommitWorkAt(ctx context.Context, testID string, executionGeneration uint64, startAt time.Time) (generatorrpc.WorkCommitResult, error)
}

type supervisedWorkCommitClient interface {
	CommitWorkSupervisedAt(ctx context.Context, testID string, executionGeneration uint64, startAt time.Time, token []byte) (generatorrpc.WorkCommitResult, error)
}

type runSupervisionGeneratorClient interface {
	ClaimRunSupervision(context.Context, generatorrpc.RunSupervisionClaim) (generatorrpc.RunSupervisionResult, error)
}

type supervisedStopClient interface {
	StopTestAtGenerationWithToken(context.Context, string, bool, uint64, []byte) (generatorrpc.StopResult, error)
}

// acknowledgedPauseClient is implemented by the production generator RPC
// client. It is optional so older in-process test adapters can continue to use
// the legacy stream signal; real distributed clients always take the unary ACK
// path below.
type acknowledgedPauseClient interface {
	SetPaused(context.Context, generatorrpc.PauseControl) (generatorrpc.PauseResult, error)
}

type distributedPauseUncertainError struct {
	testID            string
	unresolvedTargets []string
	err               error
}

func (e *distributedPauseUncertainError) Error() string { return e.err.Error() }
func (e *distributedPauseUncertainError) Unwrap() error { return e.err }

type distributedDurationUncertainError struct {
	testID            string
	unresolvedTargets []string
	err               error
}

func (e *distributedDurationUncertainError) Error() string { return e.err.Error() }
func (e *distributedDurationUncertainError) Unwrap() error { return e.err }

type distributedVUserUncertainError struct {
	testID            string
	unresolvedTargets []string
	err               error
}

func (e *distributedVUserUncertainError) Error() string { return e.err.Error() }
func (e *distributedVUserUncertainError) Unwrap() error { return e.err }

// distributedStopFanoutError reports that a remote stop failed after at least
// one StopTest RPC was dispatched. A transport failure cannot prove that the
// generator did not apply the request, so callers must keep the controller in
// its fail-closed STOPPING state instead of restoring RUNNING.
type distributedStopFanoutError struct {
	attemptedTargets    []string
	acknowledgedTargets []string
	failedErrors        []error
	err                 error
}

func (e *distributedStopFanoutError) Error() string {
	return e.err.Error()
}

func (e *distributedStopFanoutError) Unwrap() error {
	return e.err
}

func (e *distributedStopFanoutError) MayHaveApplied() bool {
	return len(e.attemptedTargets) > 0
}

func (e *distributedStopFanoutError) AttemptedTargets() []string {
	return append([]string(nil), e.attemptedTargets...)
}

func (e *distributedStopFanoutError) AcknowledgedTargets() []string {
	return append([]string(nil), e.acknowledgedTargets...)
}

func distributedStopMayHaveApplied(err error) bool {
	var mutationErr interface{ MayHaveApplied() bool }
	return errors.As(err, &mutationErr) && mutationErr.MayHaveApplied()
}

func (b *distributedExecutionBackend) openMetricsStream(ctx context.Context, client generatorClient, testID string, executionGeneration uint64) (*generatorrpc.MetricsStream, error) {
	return b.openMetricsStreamWithSetupTimeout(ctx, client, testID, executionGeneration, b.timeout)
}

func (b *distributedExecutionBackend) openMetricsStreamWithSetupTimeout(ctx context.Context, client generatorClient, testID string, executionGeneration uint64, setupTimeout time.Duration) (*generatorrpc.MetricsStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if setupTimeout <= 0 {
		setupTimeout = b.timeout
	}
	if bounded, ok := client.(executionTestSetupMetricsClient); ok {
		return bounded.OpenMetricsStreamWithSetupTimeoutForTestGeneration(ctx, setupTimeout, testID, executionGeneration)
	}
	if scoped, ok := client.(executionTestMetricsClient); ok {
		return scoped.OpenMetricsStreamForTestGeneration(ctx, testID, executionGeneration)
	}
	if executionGeneration > 0 {
		if bounded, ok := client.(executionGenerationSetupMetricsClient); ok {
			return bounded.OpenMetricsStreamWithSetupTimeoutForGeneration(ctx, setupTimeout, executionGeneration)
		}
		if generationClient, ok := client.(executionGenerationMetricsClient); ok {
			return generationClient.OpenMetricsStreamForGeneration(ctx, executionGeneration)
		}
		return nil, fmt.Errorf("generator client does not support execution-fenced metrics streams")
	}
	if bounded, ok := client.(setupTimeoutMetricsClient); ok {
		return bounded.OpenMetricsStreamWithSetupTimeout(ctx, setupTimeout)
	}
	// Test adapters and legacy clients do not expose the bounded setup method.
	// Production generatorrpc clients always take the bounded path above.
	return client.OpenMetricsStream(ctx)
}

type generatorLoadSnapshot struct {
	JavaHost                       *JavaHostCapabilitySummary
	podPlacementOwned              bool
	PodCapacity                    *protocol.CapacitySnapshot
	Target                         string
	GeneratorID                    string
	AvailableCapacity              int32
	Stats                          generatorrpc.GeneratorStats
	HeartbeatOK                    bool
	CPULimitCores                  float64
	MemoryLimitBytes               int64
	MaxVUsers                      int32
	Version                        string
	SupportedProtocols             []string
	CompatibleFeatures             []string
	RuntimeCapacities              []generatorrpc.ProtocolRuntimeCapacity
	RunSupervisionExpirationsTotal uint64
	RunSupervisionEscalationsTotal uint64
	LastSafetyExit                 *generatorrpc.GeneratorSafetyExitEvidence
	SafetyExits                    []generatorrpc.GeneratorSafetyExitEvidence
}

func cloneRemoteGeneratorSafetyExitEvidence(value *generatorrpc.GeneratorSafetyExitEvidence) *generatorrpc.GeneratorSafetyExitEvidence {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneRemoteGeneratorSafetyExitEvidenceList(values []generatorrpc.GeneratorSafetyExitEvidence) []generatorrpc.GeneratorSafetyExitEvidence {
	return append([]generatorrpc.GeneratorSafetyExitEvidence(nil), values...)
}

// sharedJVMAssignmentTimeout bounds an assignment that stages shared JVMs: the
// generator's whole preparation budget plus room for the RPC itself.
const sharedJVMAssignmentTimeout = engine.JavaSharedPrepareTimeout + 30*time.Second

func cloneProtocolRuntimeCapacities(values []generatorrpc.ProtocolRuntimeCapacity) []generatorrpc.ProtocolRuntimeCapacity {
	if len(values) == 0 {
		return nil
	}
	out := make([]generatorrpc.ProtocolRuntimeCapacity, len(values))
	copy(out, values)
	for index := range out {
		out[index].Features = append([]string(nil), values[index].Features...)
		if values[index].Resources != nil {
			resources := *values[index].Resources
			out[index].Resources = &resources
		}
		if values[index].SharedJVM != nil {
			shared := *values[index].SharedJVM
			out[index].SharedJVM = &shared
		}
	}
	return out
}

type generatorTargetSpec struct {
	Address   string
	Region    string
	Version   string
	Protocols []string
	Features  []string
	Labels    map[string]string
}

func validateDistributedShardRunGoals(group TestGroup, peakShards []GeneratorShardSummary) error {
	if len(peakShards) <= 1 {
		return nil
	}
	var globalIterations int
	var maxTransactions int64
	if group.RunLogicGoals != nil {
		globalIterations = group.RunLogicGoals.GlobalIterations
		maxTransactions = group.RunLogicGoals.MaxTransactions
	}
	if group.script != nil {
		if globalIterations <= 0 {
			globalIterations = group.script.Config.RunLogic.GlobalIterations
		}
		if maxTransactions <= 0 {
			maxTransactions = group.script.Config.RunLogic.MaxTransactions
		}
	}
	if globalIterations > 0 || maxTransactions > 0 {
		return fmt.Errorf("global iteration/transaction goals require a single generator shard because cross-generator goal coordination is unavailable")
	}
	return nil
}

type distributedExecutionBackend struct {
	targetsMu               sync.RWMutex
	targets                 []generatorTargetSpec
	discoveredTargets       []generatorTargetSpec
	enrolledTargets         map[string]generatorTargetSpec
	slotTargetsBound        bool
	boundSlot               int
	timeout                 time.Duration
	stopGrace               time.Duration
	dial                    generatorDial
	drainMu                 sync.RWMutex
	drainStates             map[string]string
	capacityDrains          map[string]capacityDrain
	terminatingGeneratorIDs map[string]struct{}
	testLeaseFences         map[distributedTestLeaseFenceKey]uint64
	nextTestLeaseFence      uint64
	identityMu              sync.RWMutex
	targetIDs               map[string]string
	idTargets               map[string]string
	// executionIdentities is each target's process identity from its latest
	// epoch claim on a dispatch path (LC-15); under identityMu.
	executionIdentities map[string]notedExecutionIdentity
	placementMu         sync.Mutex
	pendingTargetVUsers map[string]int
	evacuationMu        sync.Mutex
	inventoryProbeOnce  sync.Once
	inventoryProbeGate  chan struct{}
	// epochFleet is the epoch keeper's latest renewal outcome (HA-20 start gate).
	epochFleet generatorEpochFleetState
	// ownershipFaults are generators held by another live slot's lineage; this
	// slot neither claims nor places on them (SO-55).
	ownershipFaults generatorOwnershipFaults
	// otherSlotOwners maps a canonical generator target key to the other
	// slots configured with it (setOtherSlotTargetOwners); SO-55 faults a
	// generator only when one of them holds a live lease that could own it.
	ownershipMu     sync.Mutex
	otherSlotOwners map[string][]int
	// appliedSlotOwners is otherSlotOwners as the latest applied partition
	// set it, before any failing bind's merge (mergeSlotTargetOwnership).
	appliedSlotOwners  map[string][]int
	visibleConfigSlots map[int]bool
	ownershipSlot      int
	ownershipApplied   bool
	// onIdentityRecorded, if set, is invoked (outside all backend locks) the first
	// time a generator's id↔target mapping is established or changes — i.e. when a
	// generator (re)connects. The Server uses it to apply a persisted metadata
	// cordon to the now-live drain state.
	onIdentityRecorded    func(generatorID string)
	requireRunSupervision bool
	runSupervisionTTL     time.Duration
	runSupervisionRenew   time.Duration
	ensureRunCapacity     func(context.Context, *ManagedTest) error
	releaseRunCapacity    func(*ManagedTest, bool)
	executionSlot         func() int
	// clockProbeInterval re-measures generator clocks during a run; zero
	// means clockProbeInterval() (30 s by default). Tests shorten it before
	// starting a run.
	clockProbeInterval time.Duration
	// runAdoptionFinalizingWait bounds a successor's wait for a run whose
	// generator still finalizes its terminal outcome; zero means
	// defaultRunAdoptionFinalizingWait. Tests shorten it.
	runAdoptionFinalizingWait time.Duration
	activeMetricStreams       atomic.Int64
}

func (b *distributedExecutionBackend) ActiveMetricStreamCount() int64 {
	if b == nil {
		return 0
	}
	return b.activeMetricStreams.Load()
}

func (*distributedExecutionBackend) requiresInitialRampReadinessProbe() {}

func stagePeakGroupsForPlacement(groups []TestGroup, scenarioMode string) []TestGroup {
	if normalizeScenarioMode(scenarioMode) == "goal_oriented" {
		return groups
	}
	out := append([]TestGroup(nil), groups...)
	for i := range out {
		for _, stage := range out[i].Stages {
			if stage.TargetVUsers > out[i].VUsers {
				out[i].VUsers = stage.TargetVUsers
			}
		}
	}
	return out
}

// reserveInitialPlacement accounts for concurrently launching runs that have
// already selected generator targets before their AssignWork RPCs commit,
// preventing simultaneous starts with PodReservationsEnabled=false from
// piling onto the same generator and exhausting its cap.
func (b *distributedExecutionBackend) reserveInitialPlacement(
	groups []TestGroup,
	loadByTarget map[string]generatorLoadSnapshot,
	allowedTargets []string,
	allTargets []string,
	assignment *GeneratorAssignmentSettings,
	targetSpecs []generatorTargetSpec,
) (map[string][]GeneratorShardSummary, map[string]generatorLoadSnapshot, func()) {
	adjusted := make(map[string]generatorLoadSnapshot, len(loadByTarget))
	b.placementMu.Lock()
	for target, snapshot := range loadByTarget {
		snapshot.RuntimeCapacities = cloneProtocolRuntimeCapacities(snapshot.RuntimeCapacities)
		if pending := b.pendingTargetVUsers[target]; pending > 0 {
			snapshot.AvailableCapacity = max(int32(0), snapshot.AvailableCapacity-int32(pending))
			snapshot.Stats.ActiveVUsers += int32(pending)
		}
		adjusted[target] = snapshot
	}
	defaultLoad := loadSnapshotsForTargets(adjusted, allowedTargets)
	shards := planDistributedGroupShardsForCandidates(groups, adjusted, defaultLoad, allTargets, allowedTargets, assignment, targetSpecs)
	reservedByTarget := make(map[string]int)
	for _, groupShards := range shards {
		for _, shard := range groupShards {
			if shard.Target != "" && shard.VUsers > 0 {
				reservedByTarget[shard.Target] += shard.VUsers
			}
		}
	}
	if len(reservedByTarget) > 0 {
		if b.pendingTargetVUsers == nil {
			b.pendingTargetVUsers = make(map[string]int, len(reservedByTarget))
		}
		for target, count := range reservedByTarget {
			b.pendingTargetVUsers[target] += count
		}
	}
	b.placementMu.Unlock()

	var releaseOnce sync.Once
	release := func() {
		if len(reservedByTarget) == 0 {
			return
		}
		releaseOnce.Do(func() {
			b.placementMu.Lock()
			for target, count := range reservedByTarget {
				remaining := b.pendingTargetVUsers[target] - count
				if remaining <= 0 {
					delete(b.pendingTargetVUsers, target)
				} else {
					b.pendingTargetVUsers[target] = remaining
				}
			}
			b.placementMu.Unlock()
		})
	}
	return shards, adjusted, release
}

// setOnIdentityRecorded registers a hook fired when a generator (re)connects.
func (b *distributedExecutionBackend) setOnIdentityRecorded(hook func(generatorID string)) {
	b.identityMu.Lock()
	b.onIdentityRecorded = hook
	b.identityMu.Unlock()
}

func (b *distributedExecutionBackend) setCapacityLifecycle(ensure func(context.Context, *ManagedTest) error, release func(*ManagedTest, bool)) {
	b.ensureRunCapacity = ensure
	b.releaseRunCapacity = release
}

func newDistributedExecutionBackend(targets []string, timeout time.Duration, dial generatorDial) *distributedExecutionBackend {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if dial == nil {
		dial = func(ctx context.Context, target string) (generatorClient, error) {
			return generatorrpc.Dial(ctx, target)
		}
	}

	clonedTargets := make([]generatorTargetSpec, 0, len(targets))
	for _, target := range targets {
		spec := parseGeneratorTargetSpec(target)
		if spec.Address == "" {
			continue
		}
		clonedTargets = append(clonedTargets, spec)
	}
	return &distributedExecutionBackend{
		targets:             clonedTargets,
		discoveredTargets:   clonedTargets,
		enrolledTargets:     make(map[string]generatorTargetSpec),
		timeout:             timeout,
		stopGrace:           max(2*timeout, 5*time.Second),
		dial:                dial,
		drainStates:         make(map[string]string),
		testLeaseFences:     make(map[distributedTestLeaseFenceKey]uint64),
		targetIDs:           make(map[string]string),
		idTargets:           make(map[string]string),
		runSupervisionTTL:   60 * time.Second,
		runSupervisionRenew: 10 * time.Second,
	}
}

func (b *distributedExecutionBackend) enableRunSupervision(ttl, renew time.Duration) {
	if b == nil {
		return
	}
	b.requireRunSupervision = true
	if ttl > 0 {
		b.runSupervisionTTL = ttl
	}
	if renew > 0 {
		b.runSupervisionRenew = renew
	}
}

func (b *distributedExecutionBackend) configuredTargets() []string {
	specs := b.configuredTargetSpecs()
	targets := make([]string, 0, len(specs))
	for _, target := range specs {
		if b.generatorDrainState(target.Address) != "active" || b.ownershipFaults.faulted(target.Address) {
			continue
		}
		targets = append(targets, target.Address)
	}
	return targets
}

func (b *distributedExecutionBackend) configuredTargetSpecs() []generatorTargetSpec {
	b.targetsMu.RLock()
	defer b.targetsMu.RUnlock()
	return append([]generatorTargetSpec(nil), b.targets...)
}

// SetTargets replaces the configured/discovered portion of the generator fleet
// while preserving independently enrolled reverse generators.
// It accepts raw target entries
// (same syntax as APEXLOAD_GENERATORS). Used by dynamic discovery (e.g. dns://
// headless-service entries) to track generators as autoscaling adds or removes
// pods. Drain states keyed by address are preserved across updates.
func (b *distributedExecutionBackend) SetTargets(targets []string) {
	specs := make([]generatorTargetSpec, 0, len(targets))
	configured := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		spec := parseGeneratorTargetSpec(target)
		if spec.Address == "" {
			continue
		}
		if _, duplicate := configured[spec.Address]; duplicate {
			continue
		}
		specs = append(specs, spec)
		configured[spec.Address] = struct{}{}
	}
	b.targetsMu.Lock()
	defer b.targetsMu.Unlock()
	b.discoveredTargets = specs
	b.rebuildTargetsLocked()
	for _, spec := range b.targets {
		configured[spec.Address] = struct{}{}
	}
	b.ownershipFaults.retain(configured)

	b.identityMu.Lock()
	for target, id := range b.targetIDs {
		if _, ok := configured[target]; !ok {
			delete(b.targetIDs, target)
			if b.idTargets[id] == target {
				delete(b.idTargets, id)
			}
		}
	}
	b.identityMu.Unlock()
}

// ActivateSlotBinding binds the controller execution slot on the backend without
// clearing previously discovered dns:// targets; it returns true when the bound
// slot changed (requiring an initial static seed + DNS rediscovery).
func (b *distributedExecutionBackend) ActivateSlotBinding(slot int) bool {
	if b == nil {
		return false
	}
	b.targetsMu.Lock()
	changed := !b.slotTargetsBound || b.boundSlot != slot
	b.slotTargetsBound = true
	b.boundSlot = slot
	if changed {
		// SO-42: drop reverse-enrolled targets bound under the prior slot/role.
		b.enrolledTargets = make(map[string]generatorTargetSpec)
		b.rebuildTargetsLocked()
		b.ownershipFaults.clear()
	}
	configured := make(map[string]struct{}, len(b.targets))
	for _, spec := range b.targets {
		configured[spec.Address] = struct{}{}
	}
	b.targetsMu.Unlock()
	if changed {
		b.identityMu.Lock()
		for target, id := range b.targetIDs {
			if _, ok := configured[target]; !ok {
				delete(b.targetIDs, target)
				if b.idTargets[id] == target {
					delete(b.idTargets, id)
				}
			}
		}
		b.identityMu.Unlock()
	}
	return changed
}

// BindSlotTargets activates and replaces the static/discovered targets for an
// admitted controller execution slot, enabling generator epoch claims for it.
func (b *distributedExecutionBackend) BindSlotTargets(slot int, targets []string) {
	if b == nil {
		return
	}
	b.targetsMu.Lock()
	changed := !b.slotTargetsBound || b.boundSlot != slot
	b.slotTargetsBound = true
	b.boundSlot = slot
	if changed {
		b.enrolledTargets = make(map[string]generatorTargetSpec)
		b.ownershipFaults.clear()
	}
	b.targetsMu.Unlock()
	b.SetTargets(targets)
}

// narrowSlotTargets removes, while slot is bound, every configured or
// discovered target whose canonical key drop reports, keeping the rest of the
// binding (a failing slot bind, SO-43). Reports whether any was removed.
func (b *distributedExecutionBackend) narrowSlotTargets(slot int, drop func(key string) bool) bool {
	if b == nil {
		return false
	}
	b.targetsMu.Lock()
	if !b.slotTargetsBound || b.boundSlot != slot {
		b.targetsMu.Unlock()
		return false
	}
	kept := make([]generatorTargetSpec, 0, len(b.discoveredTargets))
	for _, spec := range b.discoveredTargets {
		if !drop(canonicalGeneratorTargetKey(spec.Address)) {
			kept = append(kept, spec)
		}
	}
	if len(kept) == len(b.discoveredTargets) {
		b.targetsMu.Unlock()
		return false
	}
	b.discoveredTargets = kept
	b.rebuildTargetsLocked()
	configured := make(map[string]struct{}, len(b.targets))
	for _, spec := range b.targets {
		configured[spec.Address] = struct{}{}
	}
	b.ownershipFaults.retain(configured)
	b.targetsMu.Unlock()
	b.identityMu.Lock()
	for target, id := range b.targetIDs {
		if _, ok := configured[target]; !ok {
			delete(b.targetIDs, target)
			if b.idTargets[id] == target {
				delete(b.idTargets, id)
			}
		}
	}
	b.identityMu.Unlock()
	return true
}

// ClearSlotTargets clears static/discovered and enrolled reverse targets when
// stepping down to standby so a non-owning instance never dials or claims any
// generator across slot boundaries.
func (b *distributedExecutionBackend) ClearSlotTargets() {
	if b == nil {
		return
	}
	b.targetsMu.Lock()
	b.slotTargetsBound = false
	b.boundSlot = -1
	b.enrolledTargets = make(map[string]generatorTargetSpec)
	b.targetsMu.Unlock()
	b.ownershipFaults.clear()
	b.clearSlotTargetOwnership()
	b.SetTargets(nil)
}

// ClearEnrolledTargets drops all reverse-enrolled generator targets without
// disturbing static discovery targets (used on HA standby transitions when
// multi-controller scale-out is disabled).
func (b *distributedExecutionBackend) ClearEnrolledTargets() {
	if b == nil {
		return
	}
	b.targetsMu.Lock()
	b.enrolledTargets = make(map[string]generatorTargetSpec)
	b.rebuildTargetsLocked()
	configured := make(map[string]struct{}, len(b.targets))
	for _, spec := range b.targets {
		configured[spec.Address] = struct{}{}
	}
	b.targetsMu.Unlock()

	b.identityMu.Lock()
	for target, id := range b.targetIDs {
		if _, ok := configured[target]; !ok {
			delete(b.targetIDs, target)
			if b.idTargets[id] == target {
				delete(b.idTargets, id)
			}
		}
	}
	b.identityMu.Unlock()
}

func (b *distributedExecutionBackend) hasBoundSlotTargets(slot int) bool {
	if b == nil {
		return false
	}
	b.targetsMu.RLock()
	defer b.targetsMu.RUnlock()
	return len(b.targets) > 0 && b.slotTargetsBound && b.boundSlot == slot
}

func (b *distributedExecutionBackend) AddTarget(target string) {
	spec := parseGeneratorTargetSpec(target)
	if spec.Address == "" {
		return
	}
	b.targetsMu.Lock()
	defer b.targetsMu.Unlock()
	if b.enrolledTargets == nil {
		b.enrolledTargets = make(map[string]generatorTargetSpec)
	}
	b.enrolledTargets[spec.Address] = spec
	b.rebuildTargetsLocked()
}

func (b *distributedExecutionBackend) RemoveTarget(target string) {
	target = strings.TrimSpace(target)
	b.targetsMu.Lock()
	defer b.targetsMu.Unlock()
	delete(b.enrolledTargets, target)
	b.rebuildTargetsLocked()
	for _, current := range b.targets {
		if current.Address == target {
			return // The address is still explicitly configured/discovered.
		}
	}
	b.identityMu.Lock()
	if id := b.targetIDs[target]; id != "" {
		delete(b.targetIDs, target)
		if b.idTargets[id] == target {
			delete(b.idTargets, id)
		}
	}
	b.identityMu.Unlock()
}

// rebuildTargetsLocked publishes a deterministic union. Explicit discovery
// metadata takes precedence when both sources name the same address.
func (b *distributedExecutionBackend) rebuildTargetsLocked() {
	targets := append([]generatorTargetSpec(nil), b.discoveredTargets...)
	seen := make(map[string]bool, len(targets))
	for _, spec := range targets {
		seen[spec.Address] = true
	}
	addresses := make([]string, 0, len(b.enrolledTargets))
	for address := range b.enrolledTargets {
		if !seen[address] {
			addresses = append(addresses, address)
		}
	}
	sort.Strings(addresses)
	for _, address := range addresses {
		targets = append(targets, b.enrolledTargets[address])
	}
	b.targets = targets
}

func (b *distributedExecutionBackend) SetGeneratorDrainState(target string, state string) error {
	target = strings.TrimSpace(target)
	state, err := normalizeGeneratorDrainState(state)
	if err != nil {
		return err
	}
	found := false
	for _, configured := range b.configuredTargetSpecs() {
		if configured.Address == target {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("generator target %q is not configured on this controller", target)
	}

	id := b.GeneratorIDForTarget(target)
	b.drainMu.Lock()
	defer b.drainMu.Unlock()
	if state == "active" {
		delete(b.drainStates, target)
		if id != "" {
			delete(b.drainStates, id)
		}
		return nil
	}
	key := target
	if id != "" {
		key = id
		delete(b.drainStates, target)
	}
	b.drainStates[key] = state
	return nil
}

func (b *distributedExecutionBackend) SetGeneratorDrainStateByID(generatorID string, state string) (string, error) {
	generatorID = strings.TrimSpace(generatorID)
	if generatorID == "" {
		return "", fmt.Errorf("generator_id is required")
	}
	state, err := normalizeGeneratorDrainState(state)
	if err != nil {
		return "", err
	}
	target := b.GeneratorTargetForID(generatorID)
	if target == "" {
		return "", fmt.Errorf("generator_id %q is not configured on this controller", generatorID)
	}
	b.drainMu.Lock()
	defer b.drainMu.Unlock()
	if state == "active" {
		delete(b.drainStates, generatorID)
		if target != "" {
			delete(b.drainStates, target)
		}
		return target, nil
	}
	if target != "" {
		delete(b.drainStates, target)
	}
	b.drainStates[generatorID] = state
	return target, nil
}

type distributedTestLeaseFenceKey struct {
	test   *ManagedTest
	target string
}

// fenceTestExecutionLease stops renewal only for one logical assignment. The
// returned token is incarnation-scoped; a stale cleanup cannot clear a newer
// fence for the same test and target.
func (b *distributedExecutionBackend) fenceTestExecutionLease(test *ManagedTest, target string) uint64 {
	key := distributedTestLeaseFenceKey{test: test, target: strings.TrimSpace(target)}
	if key.test == nil || key.target == "" {
		return 0
	}
	b.drainMu.Lock()
	defer b.drainMu.Unlock()
	if b.testLeaseFences == nil {
		b.testLeaseFences = make(map[distributedTestLeaseFenceKey]uint64)
	}
	b.nextTestLeaseFence++
	if b.nextTestLeaseFence == 0 {
		b.nextTestLeaseFence++
	}
	b.testLeaseFences[key] = b.nextTestLeaseFence
	return b.nextTestLeaseFence
}

func (b *distributedExecutionBackend) testExecutionLeaseFenced(test *ManagedTest, target string) bool {
	b.drainMu.RLock()
	defer b.drainMu.RUnlock()
	return b.testLeaseFences[distributedTestLeaseFenceKey{test: test, target: strings.TrimSpace(target)}] != 0
}

func (b *distributedExecutionBackend) clearTestExecutionLeaseFences(test *ManagedTest) {
	if test == nil {
		return
	}
	b.drainMu.Lock()
	for key := range b.testLeaseFences {
		if key.test == test {
			delete(b.testLeaseFences, key)
		}
	}
	b.drainMu.Unlock()
}

func (b *distributedExecutionBackend) filterTestPlacementTargets(test *ManagedTest, targets []string) []string {
	filtered := make([]string, 0, len(targets))
	for _, target := range targets {
		if b.testExecutionLeaseFenced(test, target) {
			continue
		}
		filtered = append(filtered, target)
	}
	return filtered
}

func (b *distributedExecutionBackend) ApplyGeneratorDrainStates(states map[string]string) {
	b.drainMu.Lock()
	defer b.drainMu.Unlock()
	b.drainStates = make(map[string]string)
	for key, state := range states {
		key = strings.TrimSpace(key)
		state = strings.ToLower(strings.TrimSpace(state))
		if key == "" || state == "" || state == "active" {
			continue
		}
		switch state {
		case "cordoned", "draining":
			b.drainStates[key] = state
		}
	}
}

// GeneratorDrainStates returns only operator intent suitable for persistence.
// Use the effective state readers for placement and inventory.
func (b *distributedExecutionBackend) GeneratorDrainStates() map[string]string {
	b.drainMu.RLock()
	defer b.drainMu.RUnlock()
	out := make(map[string]string, len(b.drainStates))
	for target, state := range b.drainStates {
		out[target] = state
	}
	return out
}

func (b *distributedExecutionBackend) generatorDrainState(target string) string {
	target = strings.TrimSpace(target)
	id := b.GeneratorIDForTarget(target)
	b.drainMu.RLock()
	defer b.drainMu.RUnlock()
	if _, terminating := b.terminatingGeneratorIDs[id]; terminating && id != "" {
		return "draining"
	}
	if id != "" {
		if state := b.drainStates[id]; state != "" {
			return state
		}
	}
	if state := b.drainStates[target]; state != "" {
		return state
	}
	if b.capacityCordonedLocked(id) {
		return "cordoned"
	}
	return "active"
}

func normalizeGeneratorDrainState(state string) (string, error) {
	state = strings.ToLower(strings.TrimSpace(state))
	switch state {
	case "", "active":
		return "active", nil
	case "cordoned", "draining":
		return state, nil
	default:
		return "", fmt.Errorf("unsupported drain_state %q", state)
	}
}

func (b *distributedExecutionBackend) recordGeneratorIdentity(target string, generatorID string) {
	target = strings.TrimSpace(target)
	generatorID = strings.TrimSpace(generatorID)
	if target == "" || generatorID == "" {
		return
	}
	if validateReverseReportedIdentity(target, generatorID) != nil {
		return
	}
	b.identityMu.Lock()
	changed := b.idTargets[generatorID] != target
	b.targetIDs[target] = generatorID
	b.idTargets[generatorID] = target
	hook := b.onIdentityRecorded
	b.identityMu.Unlock()

	if target != generatorID {
		b.drainMu.Lock()
		if state := b.drainStates[target]; state != "" {
			if b.drainStates[generatorID] == "" {
				b.drainStates[generatorID] = state
			}
			delete(b.drainStates, target)
		}
		b.drainMu.Unlock()
	}

	// Only fire on a genuine (re)connect (new/changed mapping), not on every
	// steady-state re-probe, and outside all backend locks so the hook can safely
	// call back into the backend (SetGeneratorDrainStateByID) and the store.
	if changed && hook != nil {
		hook(generatorID)
	}
}

func validateReverseReportedIdentity(target, reportedID string) error {
	if enrolledID, reverse := generatorrpc.ReverseGeneratorID(target); reverse && strings.TrimSpace(reportedID) != enrolledID {
		return fmt.Errorf("reported generator identity does not match the enrolled tunnel")
	}
	return nil
}

func (b *distributedExecutionBackend) GeneratorIDForTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	b.identityMu.RLock()
	defer b.identityMu.RUnlock()
	return b.targetIDs[target]
}

func (b *distributedExecutionBackend) GeneratorTargetForID(generatorID string) string {
	generatorID = strings.TrimSpace(generatorID)
	if generatorID == "" {
		return ""
	}
	b.identityMu.RLock()
	defer b.identityMu.RUnlock()
	return b.idTargets[generatorID]
}

// GeneratorDrainStateByID returns a generator's current drain state ("active" if
// unset), resolving both the id-keyed and target-keyed drain entries. The target
// is resolved before taking drainMu so the two locks are never held together.
func (b *distributedExecutionBackend) GeneratorDrainStateByID(generatorID string) string {
	return b.generatorDrainStateByID(generatorID, true)
}

// GeneratorOperatorDrainStateByID excludes transient pod and capacity overlays,
// so metadata reconciliation and rollback cannot turn it into durable intent.
func (b *distributedExecutionBackend) GeneratorOperatorDrainStateByID(generatorID string) string {
	return b.generatorDrainStateByID(generatorID, false)
}

func (b *distributedExecutionBackend) generatorDrainStateByID(generatorID string, includeTransient bool) string {
	generatorID = strings.TrimSpace(generatorID)
	if generatorID == "" {
		return "active"
	}
	target := b.GeneratorTargetForID(generatorID)
	b.drainMu.RLock()
	defer b.drainMu.RUnlock()
	if _, terminating := b.terminatingGeneratorIDs[generatorID]; terminating && includeTransient {
		return "draining"
	}
	if state := b.drainStates[generatorID]; state != "" {
		return state
	}
	if target != "" {
		if state := b.drainStates[target]; state != "" {
			return state
		}
	}
	if includeTransient && b.capacityCordonedLocked(generatorID) {
		return "cordoned"
	}
	return "active"
}

func (b *distributedExecutionBackend) allowedTargetsForTest(test *ManagedTest) ([]string, error) {
	assignment, err := normalizeGeneratorAssignmentSettings(test.Assignment)
	if err != nil {
		return nil, err
	}
	if assignment == nil || assignment.Mode != generatorAssignmentModeSpecificHosts {
		return b.configuredTargets(), nil
	}
	specs := b.configuredTargetSpecs()
	configured := make(map[string]struct{}, len(specs))
	for _, target := range specs {
		configured[target.Address] = struct{}{}
	}
	// Pool-scoped selections (assignment.PoolID set) are enforced leniently: a pool
	// member that is offline/draining on this controller is skipped rather than
	// failing the run. Explicit specific_hosts selections stay strict.
	poolScoped := strings.TrimSpace(assignment.PoolID) != ""
	allowed := make([]string, 0, len(assignment.SelectedTargets))
	for _, target := range assignment.SelectedTargets {
		if _, ok := configured[target]; !ok {
			if poolScoped {
				continue
			}
			return nil, fmt.Errorf("assignment target %q is not configured on this controller", target)
		}
		if drainState := b.generatorDrainState(target); drainState != "active" {
			if poolScoped {
				continue
			}
			return nil, fmt.Errorf("assignment target %q is %s and cannot accept new work", target, drainState)
		}
		allowed = append(allowed, target)
	}
	if len(allowed) == 0 {
		if poolScoped {
			return nil, fmt.Errorf("fleet pool has no active generators configured on this controller")
		}
		return nil, fmt.Errorf("no explicit assignment targets are configured for this controller")
	}
	return allowed, nil
}

func (b *distributedExecutionBackend) explicitGroupTargetsForTest(test *ManagedTest) ([]string, error) {
	if test == nil || len(test.Groups) == 0 {
		return nil, nil
	}
	specs := b.configuredTargetSpecs()
	configured := make(map[string]struct{}, len(specs))
	for _, spec := range specs {
		configured[spec.Address] = struct{}{}
	}
	targets := make([]string, 0)
	for _, group := range test.Groups {
		assignment := group.Assignment
		if assignment == nil || assignment.Mode != generatorAssignmentModeSpecificHosts {
			continue
		}
		for _, target := range assignment.SelectedTargets {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			if _, ok := configured[target]; !ok {
				return nil, fmt.Errorf("group %q assignment target %q is not configured on this controller", group.Name, target)
			}
			if drainState := b.generatorDrainState(target); drainState != "active" {
				return nil, fmt.Errorf("group %q assignment target %q is %s and cannot accept new work", group.Name, target, drainState)
			}
			targets = append(targets, target)
		}
	}
	return orderedUniqueTargets(targets), nil
}

func hasExplicitAutoGroup(groups []TestGroup) bool {
	for _, group := range groups {
		if group.Assignment != nil && group.Assignment.Mode == generatorAssignmentModeAuto {
			return true
		}
	}
	return false
}

func orderedUniqueTargets(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func loadSnapshotsForTargets(loadByTarget map[string]generatorLoadSnapshot, targets []string) map[string]generatorLoadSnapshot {
	if len(loadByTarget) == 0 || len(targets) == 0 {
		return nil
	}
	out := make(map[string]generatorLoadSnapshot, len(targets))
	for _, target := range targets {
		if snapshot, ok := loadByTarget[target]; ok {
			out[target] = snapshot
		}
	}
	return out
}

func (tr *TestRunner) enrichGeneratorTargetSpecsWithLabels(specs []generatorTargetSpec) []generatorTargetSpec {
	if len(specs) == 0 {
		return nil
	}
	out := make([]generatorTargetSpec, len(specs))
	copy(out, specs)
	if tr == nil {
		for i := range out {
			out[i].Labels = cloneStringMap(out[i].Labels)
		}
		return out
	}
	inventory := tr.cachedGeneratorInventory()
	if len(inventory) == 0 {
		for i := range out {
			out[i].Labels = cloneStringMap(out[i].Labels)
		}
		return out
	}
	// The inventory refresh path already joins durable fleet metadata into each
	// heartbeat entry. Consume that immutable cache here: placement/start gates
	// call this helper while holding tr.mu and must never perform fleet-store I/O.
	labelsByTarget := make(map[string]map[string]string, len(inventory))
	for _, item := range inventory {
		if len(item.Labels) == 0 {
			continue
		}
		if target := strings.TrimSpace(item.Target); target != "" {
			labelsByTarget[target] = mergeStringMaps(labelsByTarget[target], item.Labels)
		}
		if id := strings.TrimSpace(item.GeneratorID); id != "" {
			labelsByTarget[id] = mergeStringMaps(labelsByTarget[id], item.Labels)
		}
	}
	for i := range out {
		out[i].Labels = mergeStringMaps(out[i].Labels, labelsByTarget[out[i].Address])
	}
	return out
}

func (b *distributedExecutionBackend) Run(tr *TestRunner, test *ManagedTest) {
	tr.mu.RLock()
	podSettings := cloneSystemSettings(tr.settings)
	tr.mu.RUnlock()
	if recoverySpareVUsers(test) > 0 && !podSettings.CapacityPlanning.PodReservationsEnabled {
		tr.failTestBeforeRunAndLog(test, "reserved recovery capacity requires peak pod reservations")
		return
	}
	var podClaims []storage.PodCapacityReservation
	var runSupervisionToken [generatorrpc.RunSupervisionTokenSize]byte
	var runSupervisionTokenBytes []byte
	if b.requireRunSupervision {
		if _, err := rand.Read(runSupervisionToken[:]); err != nil {
			tr.failTestBeforeRunAndLog(test, fmt.Sprintf("generate run supervision token: %v", err))
			return
		}
		runSupervisionTokenBytes = append([]byte(nil), runSupervisionToken[:]...)
	}
	executionGeneration, executionLeaseOwnerID, _, termErr := tr.generatorExecutionClaim()
	if termErr != nil {
		tr.failTestBeforeRunAndLog(test, fmt.Sprintf("capture generator execution term: %v", termErr))
		return
	}
	tr.mu.Lock()
	if err := validateManagedTestWorkloadBounds(test); err != nil {
		tr.mu.Unlock()
		tr.failTestBeforeRunAndLog(test, fmt.Sprintf("invalid workload: %v", err))
		return
	}
	if test.executionGeneration > 0 && test.executionGeneration != executionGeneration {
		expected := test.executionGeneration
		tr.mu.Unlock()
		tr.failTestBeforeRunAndLog(test, fmt.Sprintf("generator execution term changed before launch (expected %d, current %d)", expected, executionGeneration))
		return
	}
	assignment, err := normalizeGeneratorAssignmentSettings(test.Assignment)
	if err != nil {
		tr.mu.Unlock()
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}
	if err := tr.validateGeneratorLossTolerance(assignment); err != nil {
		tr.mu.Unlock()
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}
	if assignment != nil && strings.TrimSpace(assignment.PoolID) != "" && tr.fleetStore != nil {
		pool, poolErr := tr.fleetStore.GetFleetPool(strings.TrimSpace(assignment.PoolID))
		if poolErr != nil {
			tr.mu.Unlock()
			tr.failTestBeforeRunAndLog(test, fmt.Sprintf("fleet pool %q not found", strings.TrimSpace(assignment.PoolID)))
			return
		}
		if domainErr := tr.validateFleetPoolForProject(pool, test.ProjectID); domainErr != nil {
			tr.mu.Unlock()
			tr.failTestBeforeRunAndLog(test, domainErr.Error())
			return
		}
	}
	test.Assignment = assignment
	requireTestExecutionLease := assignmentToleratesGeneratorLoss(assignment)
	// Only a supervised continue-policy run may outlive this controller.
	var adoptionGrace time.Duration
	if b.requireRunSupervision {
		adoptionGrace = tr.runAdoptionGrace(test)
	}
	test.executionGeneration = executionGeneration
	tr.setStopAtTriggeredLocked(test, false)
	test.stopAtDurationAdjustFallback = false
	test.stopAtContinuityDirty = false
	if b.requireRunSupervision {
		test.remoteRunSupervisionToken = runSupervisionToken
	}
	clearDistributedRunSecretSnapshotsLocked(test)
	calibrationParent := test.executionCtx
	tr.mu.Unlock()
	if calibrationParent == nil {
		calibrationParent = context.Background()
	}

	// The run's app files go to their device clouds before anything is
	// staged: the generators get the reference, not the file.
	uploadCtx, releaseUpload := tr.executionOperationContext(calibrationParent)
	uploadErr := tr.uploadDeviceApps(uploadCtx, test)
	releaseUpload()
	if uploadErr != nil {
		tr.failTestBeforeRunAndLog(test, "device app: "+uploadErr.Error())
		return
	}
	devicesCtx, releaseDevices := tr.executionOperationContext(calibrationParent)
	devicesErr := tr.checkRunDevices(devicesCtx, test)
	releaseDevices()
	if devicesErr != nil {
		tr.failTestBeforeRunAndLog(test, devicesErr.Error())
		return
	}
	if err := tr.settleStopAtDuration(test, "provenance capture"); err != nil {
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}

	// Goal calibration probes each group from the controller before anything
	// is staged, so the receipts, paced scripts and per-iteration costs are
	// in the captured configuration and every shard's assignment. It runs
	// under the execution lease: a stop or a lost leadership interrupts it.
	calibrationCtx, releaseCalibration := tr.executionOperationContext(calibrationParent)
	calibrationErr := tr.runPreRunGoalCalibration(calibrationCtx, test, true)
	releaseCalibration()
	if calibrationErr != nil {
		tr.failTestBeforeRunAndLog(test, fmt.Sprintf("goal calibration: %v", calibrationErr))
		return
	}

	// Capture and persist the immutable configuration before any generator work
	// is staged. The stored snapshot survives controller restart/failover and is
	// never replaced by later scale, duration, or runtime-control mutations.
	initialProvenance := maskRunArchiveProvenance(buildRunArchiveProvenance(tr, test))
	if initialProvenance.TelemetryPolicy == nil {
		initialProvenance.TelemetryPolicy = captureTelemetryBudgetPolicy(initialProvenance.ExecutionSettings, true, time.Now())
	}
	if initialProvenance.TelemetryPolicy == nil {
		tr.failTestBeforeRunAndLog(test, "resolve telemetry policy: invalid settings")
		return
	}
	if _, persistInitialErr := tr.persistInitialArchiveProvenance(test, &initialProvenance); persistInitialErr != nil {
		tr.failTestBeforeRunAndLog(test, fmt.Sprintf("persist initial archive provenance: %v", persistInitialErr))
		return
	}
	// Capacity is reconciled before any generator supervision lease is armed.
	// Cloud cold-start latency therefore cannot consume the deadman TTL.
	if b.ensureRunCapacity != nil {
		tr.mu.RLock()
		capacityParent := test.executionCtx
		capacityStartable := !tr.shuttingDown && tr.tests[test.ID] == test && test.Status == "INITIALIZING" && capacityParent != nil && capacityParent.Err() == nil
		tr.mu.RUnlock()
		if !capacityStartable {
			return
		}
		capacityCtx, cancelCapacity := tr.executionOperationContext(capacityParent)
		capacityErr := b.ensureRunCapacity(capacityCtx, test)
		cancelCapacity()
		if capacityErr != nil {
			tr.failTestBeforeRunAndLog(test, "generator capacity provisioning failed: "+capacityErr.Error())
			return
		}
	}
	var capacityConsumed atomic.Bool
	if b.releaseRunCapacity != nil {
		defer func() {
			if !capacityConsumed.Load() {
				// No generator accepted work, so there can be no generator-owned
				// archive artifact. Release burst capacity immediately instead of
				// waiting for the maximum-lifetime cost fence.
				b.releaseRunCapacity(test, true)
			}
		}()
	}
	targetSpecs := tr.enrichGeneratorTargetSpecsWithLabels(b.configuredTargetSpecs())
	if len(targetSpecs) == 0 {
		tr.failTestBeforeRunAndLog(test, "no generator targets configured")
		return
	}
	allowedTargets, err := b.allowedTargetsForTest(test)
	if err != nil {
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}
	groupTargets, err := b.explicitGroupTargetsForTest(test)
	if err != nil {
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}
	allTargets := append([]string(nil), allowedTargets...)
	if hasExplicitAutoGroup(test.Groups) {
		allTargets = append(allTargets, b.configuredTargets()...)
	}
	allTargets = append(allTargets, groupTargets...)
	allTargets = orderedUniqueTargets(allTargets)
	if err := validateDistributedRunTargetCount(allTargets); err != nil {
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}

	tr.mu.RLock()
	executionCtx := test.executionCtx
	// A goal or traffic-profile run's groups start capped at their targets
	// (the profile's first point), so seed VUsers cannot run uncapped before
	// the first target is applied.
	initialThroughputCaps := goalThroughputCapsLocked(test, time.Now().UTC())
	tr.mu.RUnlock()
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	// Metrics must outlive executionCtx during a graceful stop so the generator's
	// terminal lifecycle batch can prove quiescence. This context is still bound
	// to controller leadership and shutdown, and closeRemoteResources cancels it
	// after terminalization.
	remoteLifecycleCtx, remoteLifecycleCancel := tr.executionOperationContext(context.Background())
	remoteLifecycleTransferred := false
	defer func() {
		if !remoteLifecycleTransferred {
			remoteLifecycleCancel()
		}
	}()
	clientsByTarget := make(map[string]generatorClient)
	streamsByTarget := make(map[string]*generatorrpc.MetricsStream)
	distributedScripts := make(map[string]map[string]struct{})
	// The first compiled copy staged for each library script id, by content
	// hash (see distributedStagedScriptID).
	firstStagedScriptHash := make(map[string]string)
	loadByTarget := make(map[string]generatorLoadSnapshot)
	// identityByTarget is each generator's process identity from this term's
	// epoch claim, recorded with the archive sources (LC-15).
	identityByTarget := make(map[string]generatorrpc.ExecutionIdentity)
	startedTargets := make(map[string]struct{})
	// Startup stages generators concurrently, so attempted-target bookkeeping is
	// written from worker goroutines. cleanup only reads it after every worker
	// has been joined.
	var startedTargetsMu sync.Mutex
	markStartedTarget := func(target string) {
		capacityConsumed.Store(true)
		startedTargetsMu.Lock()
		startedTargets[target] = struct{}{}
		startedTargetsMu.Unlock()
	}
	var stopInitialLeaseKeeper context.CancelFunc
	var stopRunSupervisionKeeper func()
	cleanup := func(stopStarted bool) {
		if stopRunSupervisionKeeper != nil {
			stopRunSupervisionKeeper()
			stopRunSupervisionKeeper = nil
		}
		if stopInitialLeaseKeeper != nil {
			stopInitialLeaseKeeper()
			stopInitialLeaseKeeper = nil
		}
		if stopStarted {
			stopJobs := make(chan generatorClient, len(startedTargets))
			for target := range startedTargets {
				if client := clientsByTarget[target]; client != nil {
					stopJobs <- client
				}
			}
			close(stopJobs)
			var stopWorkers sync.WaitGroup
			workerCount := min(len(stopJobs), maxStartupRollbackStopConcurrency)
			for range workerCount {
				stopWorkers.Add(1)
				go func() {
					defer stopWorkers.Done()
					for client := range stopJobs {
						stopCtx, stopCancel := context.WithTimeout(context.Background(), b.timeout)
						_, _ = stopGeneratorTestWithToken(stopCtx, client, test.ID, false, executionGeneration, runSupervisionTokenBytes)
						stopCancel()
					}
				}()
			}
			stopWorkers.Wait()
		}
		for _, stream := range streamsByTarget {
			_ = stream.CloseSend()
		}
		tr.releasePodClaims(podClaims, clientsByTarget, executionLeaseOwnerID, executionGeneration)
		for _, client := range clientsByTarget {
			_ = client.Close()
		}
		tr.clearDistributedRunSecretSnapshots(test)
		tr.mu.Lock()
		if tr.tests[test.ID] == test {
			clear(test.remoteRunSupervisionToken[:])
		}
		tr.mu.Unlock()
	}
	failStartup := func(message string) {
		cleanup(true)
		tr.failTestBeforeRunAndLog(test, message)
	}
	type discoveryResult struct {
		target   string
		client   generatorClient
		load     generatorLoadSnapshot
		identity generatorrpc.ExecutionIdentity
		err      error
		fatalErr error
	}
	discoveryCtx, discoveryCancel := context.WithCancel(executionCtx)
	jobs := make(chan string, len(allTargets))
	results := make(chan discoveryResult, len(allTargets))
	workerCount := min(len(allTargets), maxGeneratorEpochKeeperWorkers)
	var discoveryWorkers sync.WaitGroup
	discoveryWorkers.Add(workerCount)
	for range workerCount {
		go func() {
			defer discoveryWorkers.Done()
			for target := range jobs {
				targetCtx, targetCancel := context.WithTimeout(discoveryCtx, b.timeout)
				client, dialErr := b.dial(targetCtx, target)
				if dialErr != nil {
					targetCancel()
					results <- discoveryResult{target: target, err: dialErr}
					continue
				}
				currentGeneration, currentLeaseOwnerID, claimDeadline, claimErr := tr.generatorExecutionClaim()
				if claimErr != nil || currentGeneration != executionGeneration || currentLeaseOwnerID != executionLeaseOwnerID {
					targetCancel()
					_ = client.Close()
					results <- discoveryResult{target: target, fatalErr: fmt.Errorf("execution leadership changed during generator discovery")}
					continue
				}
				claimed, claimErr := claimGeneratorExecutionEpochWithAdoptions(targetCtx, client, executionGeneration, executionLeaseOwnerID, claimDeadline, b.timeout, nil)
				if claimErr != nil {
					targetCancel()
					_ = client.Close()
					results <- discoveryResult{target: target, err: claimErr}
					continue
				}
				load := b.probeGeneratorLoad(targetCtx, target, client)
				targetCancel()
				if !load.HeartbeatOK {
					_ = client.Close()
					results <- discoveryResult{target: target, err: fmt.Errorf("generator heartbeat probe failed")}
					continue
				}
				results <- discoveryResult{target: target, client: client, load: load, identity: claimed.Identity}
			}
		}()
	}
	for _, target := range allTargets {
		jobs <- target
	}
	close(jobs)
	go func() {
		discoveryWorkers.Wait()
		close(results)
	}()
	var discoveryFatal error
	for result := range results {
		if result.fatalErr != nil && discoveryFatal == nil {
			discoveryFatal = result.fatalErr
		}
		if result.err != nil {
			slog.Warn("distributed generator unavailable during placement", "target", result.target, "error", result.err)
			continue
		}
		if result.client != nil {
			if capabilityErr := messagingGoalCapabilityError(test.GoalConfig, result.load.CompatibleFeatures); capabilityErr != nil {
				_ = result.client.Close()
				discoveryFatal = fmt.Errorf("generator %s: %w", result.target, capabilityErr)
				continue
			}
			if test.preparationID != "" {
				if err := preparationCapabilityError(result.load.CompatibleFeatures); err != nil {
					_ = result.client.Close()
					discoveryFatal = fmt.Errorf("generator %s: %w", result.target, err)
					continue
				}
			}
			if test.TerminationMode == "iterations" && !stringSliceContainsEqualFold(result.load.CompatibleFeatures, generatorrpc.FeatureIterationTerminationV1) {
				_ = result.client.Close()
				discoveryFatal = fmt.Errorf("generator %s lacks iteration_termination_v1; no traffic was started", result.target)
				continue
			}
			if correlation := tr.runCorrelationAssignment(test.ID); len(correlation.Origins) > 0 {
				if !stringSliceContainsEqualFold(result.load.CompatibleFeatures, generatorrpc.FeatureRunCorrelationV1) {
					_ = result.client.Close()
					discoveryFatal = fmt.Errorf("generator %s lacks run_correlation_v1; no traffic was started", result.target)
					continue
				}
				if correlation.requiresPolicyV2() && !stringSliceContainsEqualFold(result.load.CompatibleFeatures, generatorrpc.FeatureCorrelationPolicyV2) {
					_ = result.client.Close()
					discoveryFatal = fmt.Errorf("generator %s lacks correlation_policy_v2; no traffic was started", result.target)
					continue
				}
			}
			if tr.testUsesMessagingTraceCarrier(test.ID) && !stringSliceContainsEqualFold(result.load.CompatibleFeatures, generatorrpc.FeatureMessagingTraceCarrierV1) {
				_ = result.client.Close()
				discoveryFatal = fmt.Errorf("generator %s lacks messaging_trace_carrier_v1; no traffic was started", result.target)
				continue
			}
			if b.requireRunSupervision && !stringSliceContainsEqualFold(result.load.CompatibleFeatures, generatorrpc.FeatureRunSupervisionV1) {
				_ = result.client.Close()
				slog.Warn("distributed generator lacks required run supervision", "target", result.target, "feature", generatorrpc.FeatureRunSupervisionV1)
				continue
			}
			clientsByTarget[result.target] = result.client
			loadByTarget[result.target] = result.load
			identityByTarget[result.target] = result.identity
		}
	}
	discoveryCancel()
	if discoveryFatal != nil {
		failStartup(discoveryFatal.Error())
		return
	}
	if len(clientsByTarget) == 0 {
		tr.failTestBeforeRunAndLog(test, "no reachable generator targets configured")
		return
	}
	configurePodLoads(podSettings, loadByTarget)
	tr.mu.Lock()
	if test.StopAt != nil && !test.StopAt.IsZero() {
		if snap, stopErr := recomputeManagedTestDurationForStopAtLocked(test, atMicrosecond(time.Now().UTC())); stopErr != nil {
			tr.mu.Unlock()
			failStartup(stopErr.Error())
			return
		} else if snap.applied && test.Duration != snap.duration {
			if saveErr := tr.saveManagedTestRecord(test); saveErr != nil {
				restoreManagedTestDurationSnapshotLocked(test, snap)
				tr.mu.Unlock()
				failStartup(fmt.Sprintf("persist stop_at duration before assignment: %v", saveErr))
				return
			}
		}
	}
	tr.mu.Unlock()
	reservationGroups, err := runtimeReservationGroups(test, podSettings.CapacityPlanning.PodReservationsEnabled)
	if err != nil {
		cleanup(false)
		tr.failTestBeforeRunAndLog(test, err.Error())
		return
	}
	placementGroups := stagePeakGroupsForPlacement(reservationGroups, test.ScenarioMode)
	peakGroupShards, adjustedLoadByTarget, releasePendingPlacement := b.reserveInitialPlacement(placementGroups, loadByTarget, allowedTargets, allTargets, assignment, targetSpecs)
	defer releasePendingPlacement()
	// Validate the complete discovered placement before staging any group. A
	// later unplaceable group must not start earlier groups and then abort them.
	if !podSettings.CapacityPlanning.PodReservationsEnabled {
		for _, group := range placementGroups {
			if len(peakGroupShards[group.Name]) == 0 {
				failStartup("insufficient compatible generator capacity for complete placement: " + generatorPlacementRejectionMessage(group, adjustedLoadByTarget, targetSpecs, assignment))
				return
			}
		}
	}
	for _, group := range test.Groups {
		if !groupRequestsBrowserHARCapture(group) {
			continue
		}
		for _, shard := range peakGroupShards[group.Name] {
			if shard.Target != "" && !protocol.RuntimeFeaturesSatisfy(loadByTarget[shard.Target].CompatibleFeatures, generatorrpc.FeatureBrowserNativeHARV1) {
				failStartup("generator does not support browser_native_har_v1: " + shard.Target)
				return
			}
		}
	}
	if podSettings.CapacityPlanning.PodReservationsEnabled {
		podClaims, err = tr.reservePodPlacement(executionCtx, test, loadByTarget, peakGroupShards, clientsByTarget, executionGeneration, executionLeaseOwnerID)
		if err != nil {
			cleanup(false)
			// A preparation reserves capacity at once: a prepare-only run fails
			// with its preparation instead of parking in PENDING with a binding
			// nothing would release.
			if tr.failBoundPreparation(test) {
				tr.failTestBeforeRunAndLog(test, "preparation could not reserve peak pod capacity: "+err.Error())
				return
			}
			if pendingErr := tr.requeueBeforePodWork(test, "waiting for peak pod capacity: "+err.Error(), executionGeneration, executionLeaseOwnerID); pendingErr != nil {
				tr.failTestBeforeRunAndLog(test, pendingErr.Error())
			}
			return
		}
		tr.mu.Lock()
		test.podCapacityEnabled = true
		tr.mu.Unlock()
	}
	preBaseline, postBaseline := testexec.ResourceBaselineWindows(test.ResourceBaseline)
	preBaseline += testexec.StartDelayWindow(test.StartDelay)
	if err := tr.prepareLiveTables(executionCtx, test); err != nil {
		failStartup("initialize live tables: " + err.Error())
		return
	}
	rendezvousTerm := executionLeaseTerm{ownerID: executionLeaseOwnerID, generation: executionGeneration}
	rendezvousTransferred := false
	defer func() {
		if !rendezvousTransferred {
			tr.dropRunRendezvous(test.ID, rendezvousTerm)
		}
	}()
	activeGroupShards := make(map[string][]GeneratorShardSummary, len(peakGroupShards))
	initialLoadByTarget := make(map[string]generatorLoadSnapshot, len(adjustedLoadByTarget))
	for target, snapshot := range adjustedLoadByTarget {
		snapshot.RuntimeCapacities = cloneProtocolRuntimeCapacities(snapshot.RuntimeCapacities)
		initialLoadByTarget[target] = snapshot
	}
	allocationScripts := make([]*dsl.Script, len(test.Groups))
	allocationUsers := make([]int, len(test.Groups))
	for i, group := range test.Groups {
		allocationScripts[i] = group.script
		for _, shard := range peakGroupShards[group.Name] {
			allocationUsers[i] += shard.VUsers
		}
		if group.stageDriven && (isDeviceGroup(group) || engine.HasAllocatedParameters(group.script)) {
			failStartup("stage-driven rescaling cannot preserve a device list, unique parameter cursors or observer identities; use a fixed population with a planned ramp")
			return
		}
	}
	allocations, allocationErr := engine.PlanScenarioParameterAllocations(allocationScripts, allocationUsers)
	if allocationErr != nil {
		failStartup(allocationErr.Error())
		return
	}
	allocationByGroup := map[string]engine.ParameterAllocation{}
	for i, group := range test.Groups {
		allocationByGroup[group.Name] = allocations[i]
	}
	sourcePlan, sourceErr := distributedSourcePlan(test.Groups, test.ProjectID, executionGeneration)
	if sourceErr != nil {
		failStartup(sourceErr.Error())
		return
	}
	if sourcePlan != nil {
		selected := ""
		for _, g := range test.Groups {
			shards := peakGroupShards[g.Name]
			if len(shards) != 1 || selected != "" && selected != shards[0].Target {
				failStartup("source-plan groups require one generator")
				return
			}
			selected = shards[0].Target
		}
		if !stringSliceContainsEqualFold(loadByTarget[selected].CompatibleFeatures, generatorrpc.FeatureSourcePlanV1) {
			failStartup("generator lacks source_plan_execution_v1; no traffic was started")
			return
		}
	}
	var shardNamespaceBase uint64
	var redactionDroppedGroups []string
	// One placement-settle budget covers every group, so a multi-group start
	// never waits once per group while earlier groups' stages age.
	// The budget starts at the first group that has to wait.
	var archiveSettleDeadline time.Time
	for index, group := range test.Groups {
		if group.script == nil {
			failStartup(fmt.Sprintf("group %q has no compiled script", group.Name))
			return
		}

		peakShards := peakGroupShards[group.Name]
		if len(peakShards) == 0 {
			failStartup(generatorPlacementRejectionMessage(group, loadByTarget, targetSpecs, assignment))
			return
		}
		if err := validateDistributedShardRunGoals(group, peakShards); err != nil {
			failStartup(fmt.Sprintf("prepare distributed group %q: %v", group.Name, err))
			return
		}
		shards := initialGroupShardsForRun(group, peakShards, initialLoadByTarget)
		if (groupCurrentVUsers(group) > 0 || javaHostSettings(group) != nil) && len(shards) == 0 {
			failStartup(fmt.Sprintf("prepare distributed group %q: insufficient runtime capacity for initial VUsers", group.Name))
			return
		}
		for _, shard := range shards {
			if shard.Target == "" {
				continue
			}
			snapshot := initialLoadByTarget[shard.Target]
			if shard.VUsers > 0 {
				snapshot.AvailableCapacity -= int32(shard.VUsers)
				snapshot.Stats.ActiveVUsers += int32(shard.VUsers)
			}
			consumeGroupRuntimeCapacity(&snapshot, group, shard.VUsers)
			initialLoadByTarget[shard.Target] = snapshot
		}
		if uint64(len(peakShards)) > ^uint64(0)-shardNamespaceBase {
			failStartup(fmt.Sprintf("prepare shard coordinates for group %q: namespace index overflow", group.Name))
			return
		}
		shards, err = decorateDistributedShardCoordinates(shards, peakShards, shardNamespaceBase)
		if err != nil {
			failStartup(fmt.Sprintf("prepare shard coordinates for group %q: %v", group.Name, err))
			return
		}
		shardNamespaceBase += uint64(len(peakShards))
		shards = assignShardParameterRanges(shards, peakShards, allocationByGroup[group.Name])
		_, _, resourceInitStrategy := distributedGroupRuntimeConfig(test, group)
		for i := range shards {
			peak := shardVUsersForTarget(peakShards, shards[i].Target)
			claim, claimErr := generatorrpc.NewRuntimeResourceClaim(group.script, resourceInitStrategy, peak)
			if claimErr != nil {
				failStartup("invalid Event Hubs processor resource plan")
				return
			}
			shards[i].RuntimeResourceClaim = claim
		}
		activeGroupShards[group.Name] = cloneGeneratorShardSummaries(shards)
		if err := tr.prepareGroupRendezvous(executionCtx, test, group, shards, false, executionLeaseTerm{ownerID: executionLeaseOwnerID, generation: executionGeneration}); err != nil {
			failStartup("initialize distributed rendezvous: " + err.Error())
			return
		}
		liveBindingsJSON := tr.liveBindingJSONForGroup(test.ID, group.Name)

		secretProjectID := group.script.ProjectID
		if strings.TrimSpace(secretProjectID) == "" {
			secretProjectID = test.ProjectID
		}
		secretResolver := tr.secretResolverForRunGroup(test, index, secretProjectID)
		secretResolver = overlayRuntimeSecretResolver(group.runtimeSecretValues, secretResolver)
		secretBundle, err := resolveDistributedSecretBundle(group.script, secretResolver)
		if err != nil {
			failStartup(fmt.Sprintf("prepare secrets for group %q: %v", group.Name, err))
			return
		}
		if err := validateDistributedSecretTransport(secretBundle); err != nil {
			failStartup(fmt.Sprintf("prepare secrets for group %q: %v", group.Name, err))
			return
		}
		unbundledSecrets, err := distributedUnbundledSecretNames(group.script, secretBundle)
		if err != nil {
			failStartup(fmt.Sprintf("prepare secrets for group %q: %v", group.Name, err))
			return
		}
		secretBundleID := ""
		if len(secretBundle) > 0 {
			secretBundleID = uuid.NewString()
		}
		correlation := tr.runCorrelationAssignment(test.ID)
		for _, shard := range shards {
			if strings.TrimSpace(shard.Target) == "" {
				continue
			}
			if err := validateDistributedSecretTarget(shard.Target, loadByTarget[shard.Target], secretBundle, unbundledSecrets); err != nil {
				failStartup(fmt.Sprintf("prepare secrets for group %q: %v", group.Name, err))
				return
			}
			if err := validateDistributedBrowserProxyTarget(shard.Target, loadByTarget[shard.Target], group.script); err != nil {
				failStartup(fmt.Sprintf("prepare group %q: %v", group.Name, err))
				return
			}
		}
		if err := tr.storeDistributedRunSecretSnapshot(test, group.Name, secretBundleID, secretBundle); err != nil {
			failStartup(fmt.Sprintf("retain run secret snapshot for group %q: %v", group.Name, err))
			return
		}

		scriptContent, contentHash, dataFiles, err := generatorrpc.PrepareDistributedScript(group.shippedScript())
		if err != nil {
			failStartup(fmt.Sprintf("stage script %q: %v", group.ScriptName, err))
			return
		}
		stagedScriptID := distributedStagedScriptID(firstStagedScriptHash, group.ScriptID, contentHash)
		rampUp, rampDown, initStrategy := distributedGroupRuntimeConfig(test, group)

		for _, shard := range shards {
			if javaHostSettings(group) != nil && (shard.JavaHost == nil || sourcePlan != nil) {
				failStartup("java_host_frozen_selection_missing_or_source_plan_unsupported")
				return
			}
			if err := validateJavaHostRun(test, group, shard.JavaHost); err != nil {
				failStartup(err.Error())
				return
			}
		}
		plans, planErr := planDistributedGroupTargetAssignments(shards, clientsByTarget, distributedScripts, stagedScriptID)
		if planErr != nil {
			failStartup(planErr.Error())
			return
		}
		requireNativeHAR := dsl.BrowserHARCaptureRequested(group.script)
		for i := range plans {
			plans[i].jointEvidence = generatorAcceptsJointEvidence(loadByTarget[plans[i].target].CompatibleFeatures)
			plans[i].throughputCap = generatorAcceptsThroughputCap(loadByTarget[plans[i].target].CompatibleFeatures)
			if len(liveBindingsJSON) > 0 && !stringSliceContainsEqualFold(loadByTarget[plans[i].target].CompatibleFeatures, generatorrpc.FeatureLiveTablesV1) {
				failStartup("generator does not support live_tables_v1: " + plans[i].target)
				return
			}
			if requireNativeHAR && !protocol.RuntimeFeaturesSatisfy(loadByTarget[plans[i].target].CompatibleFeatures, generatorrpc.FeatureBrowserNativeHARV1) {
				failStartup("generator does not support browser_native_har_v1: " + plans[i].target)
				return
			}
		}
		if !distributedRunStartable(tr, test) {
			cleanup(true)
			return
		}
		archiveTargets := make([]string, 0, len(shards))
		for _, shard := range shards {
			archiveTargets = append(archiveTargets, shard.Target)
		}
		if err := tr.prepareStartingRunArchiveSources(executionCtx, &archiveSettleDeadline, test, archiveTargets, executionGeneration, runSupervisionTokenBytes); err != nil {
			failStartup(err.Error())
			return
		}
		logRunArchiveSourceProcessRecordFailure(test.ID, tr.recordRunArchiveSourceProcesses(executionCtx, test, archiveTargets, identityByTarget, executionGeneration, false))
		// The archive hold may have waited for a fresh inventory: recheck that
		// the run is still to start before dispatching it.
		if !distributedRunStartable(tr, test) {
			cleanup(true)
			return
		}
		if err := tr.bindRunArchiveSourcePlans(test, plans); err != nil {
			failStartup(err.Error())
			return
		}
		throughputCapTPS, throughputCapSet := initialThroughputCaps[group.Name]
		outcomes := b.assignDistributedGroupTargets(
			executionCtx,
			plans,
			generatorrpc.Script{
				ID:                  stagedScriptID,
				ExecutionGeneration: executionGeneration,
				Content:             scriptContent,
				ContentHash:         contentHash,
			},
			generatorrpc.Assignment{PrepareOnly: test.preparationID != "",
				RequireBrowserNativeHAR:           requireNativeHAR,
				BrowserAuthoredDefinition:         group.browserAuthoredDefinition,
				BrowserInteractionEvidenceVersion: requestedBrowserInteractionVersion(group.script),
				PreferBrowserOutcomeClocks:        true,
				PreferBrowserDocumentProof:        dsl.BrowserDocumentCaptureRequested(group.script),
				SourcePlan:                        sourcePlan,
				LiveTableBindingsJSON:             liveBindingsJSON,
				RendezvousConfigJSON:              tr.rendezvousAssignment(test.ID, group.Name),
				TerminationMode:                   test.TerminationMode,
				TestID:                            test.ID,
				ExecutionGeneration:               executionGeneration,
				ScenarioID:                        test.ScenarioID,
				RunCorrelationOrigins:             correlation.Origins,
				CorrelationCarriers:               correlation.Carriers,
				CorrelationTestName:               correlation.TestName,
				JointEvidenceProjection:           runJointProjection(test),
				ThroughputCapEnabled:              throughputCapSet,
				ThroughputCapTPS:                  throughputCapTPS,
				ThroughputCapInitialCost:          group.throughputCapInitialCost,
				RequireTestExecutionLease:         requireTestExecutionLease,
				GroupName:                         group.Name,
				ParameterPopulation:               uint32(allocationByGroup[group.Name].Population),
				ParameterOffset:                   uint32(allocationByGroup[group.Name].Offset),
				DeviceBaseOffset:                  deviceBaseOffset(group, allocationByGroup[group.Name]),
				TargetDuration:                    test.Duration,
				StartOffset:                       groupStartOffsetDuration(group),
				ScriptID:                          stagedScriptID,
				ExpectedScriptHash:                contentHash,
				RampUp:                            rampUp,
				RampDown:                          rampDown,
				InitStrategy:                      initStrategy,
				PreBaseline:                       preBaseline,
				PostBaseline:                      postBaseline,
				DataFiles:                         dataFiles,
				RedactionRules:                    group.redactionRules,
				SecretBundle:                      secretBundle,
				SecretBundleID:                    secretBundleID,
				RunSupervisionToken:               append([]byte(nil), runSupervisionTokenBytes...),
				AdoptionGrace:                     adoptionGrace,
				MessageDetailMaxItems:             authoredMessageDetailMaxItems(group.script),
				MessageDetailMaxItemBytes:         authoredMessageDetailMaxItemBytes(group.script),
				MessageDetailMaxTotalBytes:        authoredMessageDetailMaxTotalBytes(group.script),
				TransactionResponseTimeSLAMs: func() float64 {
					threshold, _ := effectiveTransactionResponseTimeSLAForTestGroup(test, group.Name)
					return threshold
				}(),
				DeviceTransitionSLABuiltin: transactionSLADeviceTransitionBuiltinForTestGroup(test, group.Name),
			},
			group.ScriptName,
			func() bool { return distributedRunStartable(tr, test) },
			markStartedTarget,
		)
		// Report in placement order so a fleet failure is reproducible instead of
		// reflecting whichever generator happened to answer first.
		for _, outcome := range outcomes {
			if outcome.notStartable {
				cleanup(true)
				return
			}
			if outcome.err != nil {
				failStartup(outcome.err.Error())
				return
			}
		}
		for index, plan := range plans {
			if distributedScripts[plan.target] == nil {
				distributedScripts[plan.target] = make(map[string]struct{})
			}
			if outcomes[index].scriptDistributed {
				distributedScripts[plan.target][stagedScriptID] = struct{}{}
			}
			snapshot := loadByTarget[plan.target]
			for shardIndex, shard := range plan.shards {
				if admission := outcomes[index].results[shardIndex].RuntimeResourceAdmission; admission != nil {
					for i := range activeGroupShards[group.Name] {
						if activeGroupShards[group.Name][i].ShardOrdinal == shard.ShardOrdinal {
							activeGroupShards[group.Name][i].RuntimeResourceAdmission = generatorrpc.CloneRuntimeResourceAdmission(admission)
						}
					}
				}
				if placement := outcomes[index].results[shardIndex].JavaHost; placement != nil {
					for i := range activeGroupShards[group.Name] {
						if activeGroupShards[group.Name][i].ShardOrdinal == shard.ShardOrdinal && activeGroupShards[group.Name][i].JavaHost != nil {
							activeGroupShards[group.Name][i].JavaHost.ReservationID = placement.ReservationId
						}
					}
				}
				if vm := outcomes[index].results[shardIndex].JavaVM; vm != nil {
					for i := range activeGroupShards[group.Name] {
						if activeGroupShards[group.Name][i].ShardOrdinal == shard.ShardOrdinal {
							activeGroupShards[group.Name][i].JavaVM = &JavaVMShardOutcome{Mode: vm.GetMode(), Reason: vm.GetReason(), JVMs: int(vm.GetJvms()), VUsersPerJVM: int(vm.GetVusersPerJvm()), Warnings: append([]string(nil), vm.GetWarnings()...)}
						}
					}
				}
				if outcomes[index].results[shardIndex].ScriptSourcedRedactionDropped {
					redactionDroppedGroups = append(redactionDroppedGroups, group.Name)
				}
				snapshot.AvailableCapacity = outcomes[index].results[shardIndex].AvailableCapacity
				snapshot.Stats.ActiveVUsers += int32(shard.VUsers)
			}
			loadByTarget[plan.target] = snapshot
		}
	}
	tr.recordScriptSourcedRedactionDropped(test, redactionDroppedGroups...)
	releasePendingPlacement()

	assignedClients := make(map[string]generatorClient, len(startedTargets))
	for target, client := range clientsByTarget {
		if _, assigned := startedTargets[target]; assigned {
			assignedClients[target] = client
			continue
		}
		// Placement probes are not run participants. Do not retain them in the
		// completion/archive client set or wait forever for a lifecycle batch they
		// will never emit.
		_ = client.Close()
		delete(clientsByTarget, target)
	}
	// The test-execution lease must be established before run supervision is
	// claimed: a generator with RequireTestExecutionLease set rejects a run
	// supervision claim unless it already holds a current lease for this
	// generation (see distributed_resilience.go's requireTestExecutionLease
	// and the generator-side check in run_supervision.go). Claiming run
	// supervision first would ask for something this block hasn't created yet.
	if requireTestExecutionLease {
		currentGeneration, currentOwnerID, leaseDeadline, claimErr := tr.generatorExecutionClaim()
		if claimErr != nil || currentGeneration != executionGeneration || currentOwnerID != executionLeaseOwnerID {
			failStartup("execution leadership changed before assignment lease establishment")
			return
		}
		if claimErr := b.renewGeneratorTestExecutionClients(executionCtx, test.ID, assignedClients, executionGeneration, executionLeaseOwnerID, leaseDeadline); claimErr != nil {
			failStartup(fmt.Sprintf("establish loss-tolerance assignment leases: %v", claimErr))
			return
		}
		initialLeaseCtx, cancelInitialLeaseKeeper := context.WithCancel(executionCtx)
		stopInitialLeaseKeeper = cancelInitialLeaseKeeper
		go b.maintainStagedGeneratorTestExecutionLeases(initialLeaseCtx, tr, test, executionGeneration, assignedClients)
	}

	if b.requireRunSupervision {
		if err := b.claimRunSupervisionClients(executionCtx, test.ID, assignedClients, executionGeneration, executionLeaseOwnerID, runSupervisionToken[:]); err != nil {
			failStartup(fmt.Sprintf("establish generator run supervision: %v", err))
			return
		}
		stopRunSupervisionKeeper = b.startRunSupervisionKeeper(executionCtx, tr, test, assignedClients, executionGeneration, executionLeaseOwnerID, runSupervisionToken)
	}
	if err := tr.openLiveTableChannels(remoteLifecycleCtx, test.ID, executionGeneration, runSupervisionTokenBytes, activeGroupShards, assignedClients); err != nil {
		failStartup(err.Error())
		return
	}
	if err := tr.openRendezvousChannels(remoteLifecycleCtx, test.ID, executionGeneration, runSupervisionTokenBytes, activeGroupShards, assignedClients); err != nil {
		failStartup(err.Error())
		return
	}
	// Every generator now holds this run's supervision lease and placement is
	// final, so a successor would have everything it needs to adopt the run.
	tr.armRunContinuity(executionCtx, test, executionGeneration, executionLeaseOwnerID, runSupervisionTokenBytes, activeGroupShards)

	for _, target := range orderedGeneratorTargets(assignedClients, allowedTargets) {
		if _, ok := streamsByTarget[target]; ok {
			continue
		}
		stream, err := b.openMetricsStream(remoteLifecycleCtx, assignedClients[target], test.ID, executionGeneration)
		if err != nil {
			failStartup(fmt.Sprintf("open generator metrics stream for %q: %v", target, err))
			return
		}
		streamsByTarget[target] = stream
	}

	// Every group is staged and nothing is committed: check the HTTP/3
	// origins from the generators that will run them.
	if err := b.runDistributedHTTP3Preflight(executionCtx, tr, test, activeGroupShards, assignedClients, loadByTarget, executionGeneration); err != nil {
		failStartup(err.Error())
		return
	}
	if test.preparationID != "" {
		if err := b.installPreparationReadiness(tr, test, activeGroupShards, assignedClients, executionGeneration, runSupervisionTokenBytes); err != nil {
			failStartup(err.Error())
			return
		}
	}
	if err := tr.awaitPreparedStart(test); err != nil {
		failStartup(err.Error())
		return
	}
	if err := tr.recheckPreparedDevices(executionCtx, test); err != nil {
		failStartup(err.Error())
		return
	}
	if err := b.checkPreparedDeviceHubs(executionCtx, tr, test); err != nil {
		failStartup(err.Error())
		return
	}

	started, activate, startErr := b.prepareDistributedTestRunWithLifecycle(tr, test, activeGroupShards, assignedClients, streamsByTarget, remoteLifecycleCtx, remoteLifecycleCancel, time.Now())
	if startErr != nil {
		failStartup(startErr.Error())
		return
	}
	if !started {
		cleanup(true)
		return
	}
	remoteLifecycleTransferred = true
	// Choose and durably persist the exact barrier only after the initial RUNNING
	// transition. If persistence consumes its safety window, regenerate a later
	// barrier before any generator is allowed to commit.
	commitStartAt, barrierErr := persistFreshDistributedScheduledStart(tr, test, b.timeout)
	if barrierErr != nil {
		message := fmt.Sprintf("persist coordinated distributed start: %v", barrierErr)
		if terminalErr := b.failClosedDistributedCommit(tr, test, message); terminalErr != nil {
			slog.Error("distributed start persistence failure teardown remains retryable", "test_id", test.ID, "error", terminalErr)
		}
		return
	}
	tr.mu.RLock()
	commitStopAtErr := stopAtStartWindowError(test, commitStartAt)
	tr.mu.RUnlock()
	if commitStopAtErr != nil {
		if terminalErr := b.failClosedDistributedCommit(tr, test, commitStopAtErr.Error()); terminalErr != nil {
			slog.Error("distributed stop_at expiry teardown remains retryable", "test_id", test.ID, "error", terminalErr)
		}
		return
	}
	if err := b.commitDistributedWork(executionCtx, test.ID, executionGeneration, commitStartAt, assignedClients, runSupervisionToken[:]); err != nil {
		message := fmt.Sprintf("commit distributed work: %v", err)
		if terminalErr := b.failClosedDistributedCommit(tr, test, message); terminalErr != nil {
			slog.Error("distributed commit failure teardown remains retryable", "test_id", test.ID, "error", terminalErr)
		}
		return
	}
	test.harvestClientBrowserClockBrackets(assignedClients)
	activate()
	tr.mu.Lock()
	var (
		asyncDistributedStopAtDur     time.Duration
		asyncDistributedStopAtReadyAt time.Time
	)
	if test.StopAt != nil && !test.StopAt.IsZero() && dsl.CanonicalTerminationMode(test.TerminationMode) != dsl.TerminationIterations {
		if snap, stopErr := recomputeManagedTestDurationForStopAtLocked(test, commitStartAt); stopErr != nil {
			tr.markStopAtDurationAdjustFallbackLocked(test)
		} else if snap.applied && test.Duration != snap.duration {
			if saveErr := tr.saveManagedTestRecord(test); saveErr != nil {
				restoreManagedTestDurationSnapshotLocked(test, snap)
				tr.markStopAtDurationAdjustFallbackLocked(test)
				slog.Warn("persist committed stop_at duration failed; falling back to deadline cutoff", "test_id", test.ID, "error", saveErr)
			} else {
				loadCutoff, hasCutoff := testStopAtLoadCutoff(test)
				readyAt := commitStartAt.Add(preBaseline).Add(250 * time.Millisecond)
				if sourcePlan != nil || stopAtHasFixedDurationGroup(test) || (hasCutoff && !readyAt.Before(loadCutoff)) {
					tr.markStopAtDurationAdjustFallbackLocked(test)
				} else {
					asyncDistributedStopAtDur = test.Duration
					asyncDistributedStopAtReadyAt = readyAt
				}
			}
		}
	}
	fallbackImmediately := test.stopAtDurationAdjustFallback
	syncGen := test.executionGeneration
	tr.mu.Unlock()
	if fallbackImmediately {
		tr.syncStopAtContinuityState(test)
	}
	if asyncDistributedStopAtDur > 0 {
		go func(readyAt time.Time, gen uint64) {
			if !waitForWallClockDeadline(remoteLifecycleCtx, readyAt) {
				return
			}
			tr.syncInitialStopAtDuration(remoteLifecycleCtx, test, gen, true, func(dur time.Duration) error {
				return b.AdjustDuration(tr, test, dur)
			})
		}(asyncDistributedStopAtReadyAt, syncGen)
	}
	tr.retainRunRendezvousUntil(remoteLifecycleCtx, test.ID, rendezvousTerm)
	rendezvousTransferred = true
	go b.observeGeneratorClocks(remoteLifecycleCtx, tr, test)
	if len(podClaims) > 0 {
		store := tr.testStore.(podCapacityStore)
		for _, claim := range podClaims {
			_ = tr.transitionPodLedger(store, claim.Target, claim.TestID, claim.Incarnation, claim.ReservationID, "committed", tr.executionLeaseName(), executionLeaseOwnerID, executionGeneration)
		}
		go func() {
			<-remoteLifecycleCtx.Done()
			tr.releasePodClaimsWithDial(b, podClaims)
		}()
	}
	stopRunSupervisionKeeper = nil // ownership is now retained by ManagedTest cleanup.
	if requireTestExecutionLease {
		// The staged keeper protects the assignment through metrics setup and
		// coordinated commit. Once the live topology is published, start its
		// topology-aware successor before cancelling the staged owner so there is
		// no unowned handoff window and no duplicate steady-state renewal loop.
		b.handoffStagedGeneratorTestExecutionLeaseKeeper(executionCtx, tr, test, executionGeneration, stopInitialLeaseKeeper)
		stopInitialLeaseKeeper = nil
	}
}

// distributedTargetAssignmentPlan is the unit of startup work for one
// generator: stage the group's script once (when that generator has not
// received it yet) and then assign every shard placed on it, in placement
// order.
type distributedTargetAssignmentPlan struct {
	archiveSourceTarget string
	target              string
	client              generatorClient
	shards              []GeneratorShardSummary
	distributeScript    bool
	// jointEvidence says the target advertises native_joint_evidence_v4 and
	// receives the run's joint evidence projection.
	jointEvidence bool
	// throughputCap says the target advertises throughput_cap_v1 and
	// receives its share of a goal group's throughput cap.
	throughputCap bool
}

// distributedTargetAssignmentOutcome carries a plan's result back to the
// single-threaded merge step. Nothing here is applied by the worker itself so
// controller-side state stays deterministic regardless of completion order.
type distributedTargetAssignmentOutcome struct {
	target            string
	notStartable      bool
	err               error
	scriptDistributed bool
	results           []generatorrpc.AssignmentResult
}

// distributedStagedScriptID names the compiled copy of a group's script that
// a load generator caches and pins, by id. Groups of one library script can
// compile different copies (per-group parameter overrides or runtime
// settings), and a generator holds one copy per id: the first copy staged
// for a script id in a run keeps the library id, as before, and identical
// copies share it; another copy is staged under the library id plus its
// content hash, so each distinct copy is cached and pinned on its own.
func distributedStagedScriptID(firstHashByScript map[string]string, scriptID, contentHash string) string {
	first, seen := firstHashByScript[scriptID]
	if !seen {
		firstHashByScript[scriptID] = contentHash
		return scriptID
	}
	if first == contentHash {
		return scriptID
	}
	return scriptID + "@" + contentHash
}

// distributedGroupStagedScriptID returns the id the run's startup staged
// groupName's compiled copy (whose content hash is contentHash) under:
// distributedStagedScriptID over the test's groups in their order, as
// startup applies it. Only the first earlier group of the same script is
// prepared again, to learn its hash. A group not in groups keeps the
// library id.
func distributedGroupStagedScriptID(groups []TestGroup, groupName, scriptID, contentHash string) (string, error) {
	first := map[string]string{}
	for _, group := range groups {
		if group.Name == groupName {
			return distributedStagedScriptID(first, scriptID, contentHash), nil
		}
		if group.ScriptID != scriptID {
			continue
		}
		if _, seen := first[scriptID]; seen {
			continue
		}
		if group.script == nil {
			return "", fmt.Errorf("group %q has no compiled script", group.Name)
		}
		_, hash, _, err := generatorrpc.PrepareDistributedScript(group.shippedScript())
		if err != nil {
			return "", fmt.Errorf("prepare the compiled script of group %q: %w", group.Name, err)
		}
		first[scriptID] = hash
	}
	return scriptID, nil
}

// planDistributedGroupTargetAssignments buckets a group's shards by generator
// in first-appearance order. Shard coordinates are already decided by
// decorateDistributedShardCoordinates before this point, so the plan (and the
// resulting assignment) never depends on RPC completion order.
func planDistributedGroupTargetAssignments(shards []GeneratorShardSummary, clientsByTarget map[string]generatorClient, distributedScripts map[string]map[string]struct{}, scriptID string) ([]distributedTargetAssignmentPlan, error) {
	plans := make([]distributedTargetAssignmentPlan, 0, len(shards))
	indexByTarget := make(map[string]int, len(shards))
	for _, shard := range shards {
		if strings.TrimSpace(shard.Target) == "" {
			continue
		}
		index, ok := indexByTarget[shard.Target]
		if !ok {
			client := clientsByTarget[shard.Target]
			if client == nil {
				return nil, fmt.Errorf("selected generator %q is not connected", shard.Target)
			}
			_, staged := distributedScripts[shard.Target][scriptID]
			plans = append(plans, distributedTargetAssignmentPlan{
				target:           shard.Target,
				client:           client,
				distributeScript: !staged,
			})
			index = len(plans) - 1
			indexByTarget[shard.Target] = index
		}
		plans[index].shards = append(plans[index].shards, shard)
	}
	return plans, nil
}

// assignDistributedGroupTargets stages the script and assigns shards on every
// planned generator concurrently, with bounded fan-out. Generators are
// independent of each other during startup, so a fleet no longer pays the sum
// of every per-target round trip. Outcomes are returned in plan order and every
// queued plan runs to completion, so the caller can report the first failure in
// placement order rather than whichever RPC happened to fail first.
func (b *distributedExecutionBackend) assignDistributedGroupTargets(ctx context.Context, plans []distributedTargetAssignmentPlan, script generatorrpc.Script, template generatorrpc.Assignment, scriptName string, startable func() bool, markStarted func(string)) []distributedTargetAssignmentOutcome {
	outcomes := make([]distributedTargetAssignmentOutcome, len(plans))
	if len(plans) == 0 {
		return outcomes
	}
	allocationOffsets := map[uint32]uint32{}
	allocationPopulation := template.ParameterOffset
	var allocationShards []GeneratorShardSummary
	for _, plan := range plans {
		allocationShards = append(allocationShards, plan.shards...)
	}
	sort.Slice(allocationShards, func(i, j int) bool { return allocationShards[i].ShardOrdinal < allocationShards[j].ShardOrdinal })
	groupVUsers, shardCount := 0, len(allocationShards)
	for _, shard := range allocationShards {
		allocationOffsets[shard.ShardOrdinal] = allocationPopulation
		allocationPopulation += uint32(shard.VUsers)
		groupVUsers += shard.VUsers
	}

	// A shared-eligible script makes each generator start its shared JVMs inside
	// AssignWork; the content is the exact script the generators receive.
	var parsedScript dsl.Script
	parsed := json.Unmarshal(script.Content, &parsedScript) == nil
	sharedJVM := parsed && engine.NewJavaVuserCapacityPlan(&parsedScript).SharedJVM()
	// A script whose observers check their sessions makes each generator open
	// them inside AssignWork, unless the stage is traffic-free.
	sessionPreflight := parsed && !template.PrepareOnly && engine.HasBrowserSessionPreflight(&parsedScript)
	// Likewise the generator asks a device group's Appium servers whether they
	// answer.
	deviceHubCheck := template.DeviceBaseOffset != nil && !template.PrepareOnly
	runPlan := func(index int) {
		plan := plans[index]
		outcome := distributedTargetAssignmentOutcome{target: plan.target, results: make([]generatorrpc.AssignmentResult, len(plan.shards))}
		defer func() { outcomes[index] = outcome }()
		if startable != nil && !startable() {
			outcome.notStartable = true
			return
		}
		if plan.distributeScript {
			rpcCtx, rpcCancel := context.WithTimeout(ctx, b.timeout)
			_, distributeErr := plan.client.DistributeScript(rpcCtx, script)
			rpcCancel()
			if distributeErr != nil {
				outcome.err = fmt.Errorf("distribute script %q: %v", scriptName, distributeErr)
				return
			}
			outcome.scriptDistributed = true
		}
		for shardIndex, shard := range plan.shards {
			if startable != nil && !startable() {
				outcome.notStartable = true
				return
			}
			// AssignWork has uncertain commit semantics: a deadline or lost response
			// can occur after the generator accepted the shard. Track every attempted
			// target before the RPC so startup cleanup always issues an idempotent
			// StopTest and cannot orphan load on an ambiguous result.
			if markStarted != nil {
				markStarted(plan.target)
			}
			assignment := template
			assignment.ArchiveSourceTarget = plan.archiveSourceTarget
			// Only a target with the capability gets the projection: an older
			// generator would ignore it and disagree on the assignment
			// fingerprint. Its windows' joint evidence stays unavailable.
			assignment.JointEvidenceProjection = nil
			if plan.jointEvidence {
				assignment.JointEvidenceProjection = template.JointEvidenceProjection.Clone()
			}
			// Likewise the throughput cap: each capable target holds its share
			// of the group's goal; an older one runs its shard uncapped.
			assignment.ThroughputCapEnabled, assignment.ThroughputCapTPS = false, 0
			if plan.throughputCap && template.ThroughputCapEnabled {
				assignment.ThroughputCapEnabled = true
				assignment.ThroughputCapTPS = throughputCapShare(template.ThroughputCapTPS, shard.VUsers, groupVUsers, shardCount)
			}
			assignment.JavaHost = shard.JavaHost.selection()
			assignment.RuntimeResourceClaim = shardRuntimeResourceClaim(shard)
			assignment.Region = b.regionForTarget(plan.target)
			assignment.VUserCount = int32(shard.VUsers)
			assignment.ShardOrdinal = shard.ShardOrdinal
			assignment.ShardCount = shard.ShardCount
			assignment.VUserIDOffset = shard.VUserIDOffset
			assignment.ParameterPopulation = allocationPopulation
			if template.ParameterPopulation > 0 {
				assignment.ParameterPopulation = template.ParameterPopulation
			}
			assignment.ParameterOffset = allocationOffsets[shard.ShardOrdinal]
			if shard.ParameterPopulation > 0 {
				// The placement already fixed this shard's range (peak-sized).
				assignment.ParameterPopulation, assignment.ParameterOffset = shard.ParameterPopulation, shard.ParameterOffset
			}
			assignment.RedactionRules = cloneRedactionRules(template.RedactionRules)
			assignmentTimeout := b.timeout
			if shard.JavaHost != nil {
				// Refresh negotiation on this same client before sending the frozen
				// selection. A drift never selects a different runtime.
				probeCtx, probeCancel := context.WithTimeout(ctx, b.timeout)
				observed := b.probeGeneratorLoad(probeCtx, plan.target, plan.client)
				probeCancel()
				if !javaHostPlacementStillAdvertised(shard.JavaHost, observed) {
					outcome.err = fmt.Errorf("java_host_profile_changed on %q", plan.target)
					return
				}
				assignmentTimeout = time.Duration(shard.JavaHost.PreparationMS) * time.Millisecond
			} else if sharedJVM {
				// The generator starts and stages the shared JVMs inside this call.
				assignmentTimeout = max(assignmentTimeout, sharedJVMAssignmentTimeout)
			}
			if sessionPreflight {
				assignmentTimeout = max(assignmentTimeout, b.timeout+engine.BrowserSessionPreflightTimeout)
			}
			if deviceHubCheck {
				assignmentTimeout = max(assignmentTimeout, b.timeout+engine.DeviceHubPreflightTimeout)
			}
			rpcCtx, rpcCancel := context.WithTimeout(ctx, assignmentTimeout)
			result, assignErr := plan.client.AssignWork(rpcCtx, assignment)
			rpcCancel()
			if assignErr == nil && !result.Accepted && len(assignment.ScriptContent) == 0 && len(script.Content) > 0 &&
				strings.Contains(strings.ToLower(result.ErrorMessage), "script") {
				// Retry once with inline script content if a concurrent run replaced or
				// evicted the unpinned cache entry between DistributeScript and AssignWork.
				assignment.ScriptContent = script.Content
				retryCtx, retryCancel := context.WithTimeout(ctx, assignmentTimeout)
				result, assignErr = plan.client.AssignWork(retryCtx, assignment)
				retryCancel()
			}
			if assignErr != nil {
				outcome.err = fmt.Errorf("assign work for group %q on %q: %v", template.GroupName, plan.target, assignErr)
				return
			}
			if !result.Accepted {
				outcome.err = fmt.Errorf("generator rejected group %q on %q: %s", template.GroupName, plan.target, result.ErrorMessage)
				return
			}
			if shard.JavaHost != nil && !javaHostPlacementAcknowledged(shard.JavaHost, result.JavaHost) {
				outcome.err = fmt.Errorf("java_host_reservation_acknowledgement_invalid on %q", plan.target)
				return
			}
			if assignment.RuntimeResourceClaim != nil && !generatorrpc.ValidRuntimeResourceAdmission(assignment.RuntimeResourceClaim, result.RuntimeResourceAdmission) {
				outcome.err = fmt.Errorf("eventhubs resource admission acknowledgement invalid on %q", plan.target)
				return
			}
			outcome.results[shardIndex] = result
		}
	}
	workerCount := min(len(plans), maxDistributedStartupAssignmentWorkers)
	if workerCount <= 1 {
		for index := range plans {
			runPlan(index)
		}
		return outcomes
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for index := range jobs {
				runPlan(index)
			}
		}()
	}
	for index := range plans {
		jobs <- index
	}
	close(jobs)
	workers.Wait()
	return outcomes
}

func distributedRunStartable(tr *TestRunner, test *ManagedTest) bool {
	if tr == nil || test == nil || !tr.isExecutionLeader() {
		return false
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	current := tr.tests[test.ID]
	return !tr.shuttingDown && current == test && test.Status == "INITIALIZING" && test.executionCtx != nil && test.executionCtx.Err() == nil
}

func decorateDistributedShardCoordinates(active []GeneratorShardSummary, peak []GeneratorShardSummary, namespaceBaseOption ...uint64) ([]GeneratorShardSummary, error) {
	namespaceBase := uint64(0)
	if len(namespaceBaseOption) > 0 {
		namespaceBase = namespaceBaseOption[0]
	}
	if len(active) == 0 {
		return nil, nil
	}
	if len(peak) == 0 || uint64(len(peak)) > uint64(^uint32(0)) {
		return nil, fmt.Errorf("invalid peak shard count %d", len(peak))
	}
	for index, shard := range peak {
		if shard.VUsers < 0 {
			return nil, fmt.Errorf("peak shard %d has negative vuser count", index)
		}
	}
	used := make([]bool, len(peak))
	decorated := cloneGeneratorShardSummaries(active)
	for activeIndex := range decorated {
		peakIndex := -1
		for candidate := range peak {
			if !used[candidate] && peak[candidate].Target == decorated[activeIndex].Target {
				peakIndex = candidate
				break
			}
		}
		if peakIndex < 0 {
			return nil, fmt.Errorf("active target %q is absent from peak placement", decorated[activeIndex].Target)
		}
		used[peakIndex] = true
		namespaceIndex := namespaceBase + uint64(peakIndex)
		if namespaceIndex > ^uint64(0)/generatorrpc.DistributedVUserIDNamespaceSize {
			return nil, fmt.Errorf("shard vuser id namespace offset overflows uint64")
		}
		decorated[activeIndex].ShardOrdinal = uint32(peakIndex)
		decorated[activeIndex].ShardCount = uint32(len(peak))
		decorated[activeIndex].VUserIDOffset = namespaceIndex * generatorrpc.DistributedVUserIDNamespaceSize
	}
	return decorated, nil
}

// assignShardParameterRanges gives every shard of one group a disjoint range
// of dense logical VUser ordinals. A range is as long as the shard's planned
// peak, so a stage-driven shard can grow without entering the next shard's
// range. peak is indexed by ShardOrdinal (decorateDistributedShardCoordinates).
func assignShardParameterRanges(active, peak []GeneratorShardSummary, allocation engine.ParameterAllocation) []GeneratorShardSummary {
	out := cloneGeneratorShardSummaries(active)
	spans := make([]int, len(peak))
	for ordinal := range peak {
		spans[ordinal] = max(0, peak[ordinal].VUsers)
	}
	for _, shard := range out {
		if int(shard.ShardOrdinal) < len(spans) && shard.VUsers > spans[shard.ShardOrdinal] {
			spans[shard.ShardOrdinal] = shard.VUsers
		}
	}
	offsets := make([]int, len(spans))
	next := allocation.Offset
	for ordinal, span := range spans {
		offsets[ordinal] = next
		next += span
	}
	population := allocation.Population
	if population <= 0 {
		population = next
	}
	for i := range out {
		if int(out[i].ShardOrdinal) >= len(offsets) {
			continue
		}
		out[i].ParameterOffset = uint32(offsets[out[i].ShardOrdinal])
		out[i].ParameterPopulation = uint32(population)
		out[i].ParameterSpan = uint32(spans[out[i].ShardOrdinal])
	}
	return out
}

func distributedGroupRuntimeConfig(test *ManagedTest, group TestGroup) (time.Duration, time.Duration, string) {
	rampUp := group.rampUpDur
	rampDown := time.Duration(0)
	initStrategy := strings.TrimSpace(group.Initialization)
	if test != nil {
		for _, spec := range test.groupSpecs {
			if spec.Name != group.Name {
				continue
			}
			rampUp = spec.RampUp
			rampDown = spec.RampDown
			if strings.TrimSpace(spec.InitStrategy) != "" {
				initStrategy = spec.InitStrategy
			}
			break
		}
	}
	if initStrategy == "" {
		initStrategy = "at_runtime"
	}
	return rampUp, rampDown, initStrategy
}

func distributedEvacuationRemainingRamp(configuredRamp, steadyElapsed time.Duration) time.Duration {
	return max(configuredRamp-steadyElapsed, time.Duration(0))
}

func groupStartOffsetDuration(group TestGroup) time.Duration {
	value, err := time.ParseDuration(strings.TrimSpace(group.StartOffset))
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func remainingGroupStartOffset(configured, steadyElapsed time.Duration) time.Duration {
	return max(configured-steadyElapsed, time.Duration(0))
}

func distributedCommitStartLead(rpcTimeout time.Duration) time.Duration {
	// Commit is a local staged-state transition and gets a dedicated bounded ACK
	// window. The common barrier must be strictly later than that entire window:
	// otherwise a fast generator can start while a slow peer is still able to
	// time out or reject, producing partial fleet load before fail-closed cleanup.
	ackWindow := distributedCommitAckTimeout(rpcTimeout)
	margin := ackWindow / 10
	if margin < 500*time.Millisecond {
		margin = 500 * time.Millisecond
	}
	if margin > time.Second {
		margin = time.Second
	}
	return ackWindow + margin
}

func distributedCommitAckTimeout(rpcTimeout time.Duration) time.Duration {
	if rpcTimeout <= 0 {
		rpcTimeout = 10 * time.Second
	}
	// A commit only flips already-validated staged state. Bounding this phase
	// avoids making every run wait the generic (often 10s) generator RPC timeout
	// while retaining a barrier that provably covers its complete failure window.
	return min(rpcTimeout, 2*time.Second)
}

func (b *distributedExecutionBackend) commitDistributedWork(parent context.Context, testID string, executionGeneration uint64, startAt time.Time, clients map[string]generatorClient, runSupervisionToken ...[]byte) error {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return err
	}
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	if len(targets) == 0 {
		return fmt.Errorf("no assigned generator clients")
	}
	committers := make(map[string]coordinatedWorkCommitClient, len(targets))
	supervisedCommitters := make(map[string]supervisedWorkCommitClient, len(targets))
	for _, target := range targets {
		client := clients[target]
		if client == nil {
			return fmt.Errorf("generator client %q is unavailable", target)
		}
		committer, ok := client.(coordinatedWorkCommitClient)
		if !ok {
			return fmt.Errorf("generator client %q does not support coordinated staged work commit", target)
		}
		committers[target] = committer
		if b.requireRunSupervision {
			supervised, ok := client.(supervisedWorkCommitClient)
			if !ok {
				return fmt.Errorf("generator client %q does not support supervised staged work commit", target)
			}
			supervisedCommitters[target] = supervised
		}
	}

	type commitResult struct {
		target string
		err    error
	}
	results := make(chan commitResult, len(targets))
	for _, target := range targets {
		target := target
		go func() {
			ctx, cancel := context.WithTimeout(parent, distributedCommitAckTimeout(b.timeout))
			var result generatorrpc.WorkCommitResult
			var err error
			if b.requireRunSupervision {
				var token []byte
				if len(runSupervisionToken) > 0 {
					token = runSupervisionToken[0]
				}
				result, err = supervisedCommitters[target].CommitWorkSupervisedAt(ctx, testID, executionGeneration, startAt, token)
			} else {
				result, err = committers[target].CommitWorkAt(ctx, testID, executionGeneration, startAt)
			}
			cancel()
			if err == nil && !result.Accepted {
				err = fmt.Errorf("generator rejected commit: %s", strings.TrimSpace(result.ErrorMessage))
			} else if err == nil && b.requireRunSupervision && (!result.RunSupervisionArmed || result.RunSupervisionTTL < 30*time.Second) {
				err = fmt.Errorf("generator did not arm the required run supervision lease")
			}
			results <- commitResult{target: target, err: err}
		}()
	}
	failures := make([]error, 0)
	for range targets {
		result := <-results
		if result.err != nil {
			failures = append(failures, fmt.Errorf("commit work on %s: %w", result.target, result.err))
		}
	}
	return errors.Join(failures...)
}

func (b *distributedExecutionBackend) failClosedDistributedCommit(tr *TestRunner, test *ManagedTest, message string) error {
	if tr == nil || test == nil {
		return fmt.Errorf("distributed commit failure has no managed test")
	}
	tr.mu.Lock()
	if tr.tests[test.ID] != test || isTerminalTestStatus(test.Status) {
		tr.mu.Unlock()
		return nil
	}
	test.Status = "STOPPING"
	test.Error = message
	test.remoteFinalizing = true
	persistErr := retryDurableTransition(func() error { return tr.saveManagedTestRecord(test) })
	tr.cancelAllVUserScaleRampsLocked(test)
	cancel := test.cancel
	eventSnapshot := cloneManagedTestFieldsLocked(test)
	tr.mu.Unlock()
	tr.broadcastEvent("test_stopping", eventSnapshot)

	stopAndFinalize := func() error {
		tr.mu.RLock()
		stillSame := tr.tests[test.ID] == test
		tr.mu.RUnlock()
		if !stillSame {
			return nil
		}
		if err := b.StopTestContext(context.Background(), tr, test); err != nil {
			return err
		}
		b.closeRemoteResources(tr, test)
		return tr.completeTestRun(test, "FAILED", time.Now(), message, nil)
	}
	stopErr := stopAndFinalize()
	if cancel != nil {
		cancel()
	}
	if stopErr != nil {
		tr.enqueueTermFencedRetry("commit-stop:"+test.ID, "distributed startup commit teardown", stopAndFinalize)
	}
	var persistWrapped error
	if persistErr != nil {
		persistWrapped = fmt.Errorf("persist distributed commit failure STOPPING state: %w", persistErr)
	}
	return errors.Join(persistWrapped, stopErr)
}

func (b *distributedExecutionBackend) StopTest(tr *TestRunner, test *ManagedTest) error {
	return b.stopTestContext(context.Background(), tr, test, true)
}

func (b *distributedExecutionBackend) StopTestContext(parent context.Context, tr *TestRunner, test *ManagedTest) error {
	return b.stopTestContext(parent, tr, test, true)
}

func (b *distributedExecutionBackend) AbortTest(tr *TestRunner, test *ManagedTest) error {
	return b.stopTestContext(context.Background(), tr, test, false)
}

func (b *distributedExecutionBackend) AbortTestContext(parent context.Context, tr *TestRunner, test *ManagedTest) error {
	return b.stopTestContext(parent, tr, test, false)
}

func (b *distributedExecutionBackend) stopTestContext(parent context.Context, tr *TestRunner, test *ManagedTest, graceful bool) error {
	if parent == nil {
		parent = context.Background()
	}
	tr.mu.RLock()
	clientsByTarget, single, remoteTarget := cloneClientMap(test.remoteClientsByTarget), test.remoteClient, test.remoteTarget
	remoteStates := cloneStringMap(test.remoteTargetStates)
	status := test.Status
	executionGeneration := test.executionGeneration
	executionCtx := test.executionCtx
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	tr.mu.RUnlock()
	// Stop work is canceled by either the caller's deadline (shutdown/API) or
	// the run/leadership epoch. Using executionCtx alone would silently ignore a
	// bounded parent whenever a live run context was present.
	stopBase, stopBaseCancel := context.WithCancel(parent)
	defer stopBaseCancel()
	// Once STOPPING is durable, executionCtx is intentionally canceled to halt
	// local run work. Teardown retries must nevertheless reach the exact remote
	// generation; binding them to that already-canceled context would make every
	// retry fail before dialing or dispatching a Stop RPC. The caller supplies the
	// bounded teardown context and the generation fence prevents stopping a newer
	// incarnation of the same test.
	if executionCtx != nil && status != "STOPPING" {
		stopExecutionCancel := context.AfterFunc(executionCtx, stopBaseCancel)
		defer stopExecutionCancel()
	}
	clients := clientsByTarget
	var dialed generatorClient
	if len(clients) == 0 {
		if single != nil {
			clients = map[string]generatorClient{remoteTarget: single}
		} else {
			if remoteTarget == "" {
				finished, err := tr.finishStoppedRunEvacuationRestartWithoutSurvivor(stopBase, b, test)
				if err != nil {
					return err
				}
				if finished {
					return nil
				}
				tr.mu.RLock()
				clientsByTarget = cloneClientMap(test.remoteClientsByTarget)
				remoteStates = cloneStringMap(test.remoteTargetStates)
				single = test.remoteClient
				remoteTarget = strings.TrimSpace(test.remoteTarget)
				executionGeneration = test.executionGeneration
				runSupervisionToken = cloneRunSupervisionToken(test.remoteRunSupervisionToken)
				tr.mu.RUnlock()
				if len(clientsByTarget) > 0 {
					clients = clientsByTarget
				} else if single != nil {
					clients = map[string]generatorClient{remoteTarget: single}
				} else if remoteTarget == "" {
					return errDistributedGeneratorTargetUnknown
				}
			}
			if len(clients) == 0 {
				ctx, cancel := context.WithTimeout(stopBase, b.timeout)
				client, err := b.dial(ctx, remoteTarget)
				cancel()
				if err != nil {
					return fmt.Errorf("connect generator: %w", err)
				}
				dialed = client
				defer dialed.Close()
				clients = map[string]generatorClient{remoteTarget: client}
			}
		}
	}
	activeClients := make(map[string]generatorClient, len(clients))
	for target, client := range clients {
		if remoteTargetStateDone(remoteStates[target]) {
			continue
		}
		activeClients[target] = client
	}
	targets := orderedGeneratorTargets(activeClients, b.configuredTargets())
	type stopResult struct {
		target    string
		attempted bool
		pending   int32
		err       error
	}
	results := make(chan stopResult, len(targets))
	for _, target := range targets {
		target := target
		go func() {
			if err := stopBase.Err(); err != nil {
				results <- stopResult{target: target, err: err}
				return
			}
			client := clients[target]
			if client == nil {
				results <- stopResult{target: target, err: fmt.Errorf("generator client is unavailable")}
				return
			}
			ctx, cancel := context.WithTimeout(stopBase, b.timeout)
			stop, err := stopGeneratorTestWithToken(ctx, client, test.ID, graceful, executionGeneration, runSupervisionToken)
			cancel()
			if err == nil && !stop.Acknowledged {
				err = fmt.Errorf("generator did not acknowledge stop for %s", test.ID)
			}
			results <- stopResult{target: target, attempted: true, pending: stop.PendingVUsers, err: err}
		}()
	}
	var stopErrs []error
	var failedErrors []error
	attemptedTargets := make([]string, 0, len(targets))
	acknowledgedTargets := make([]string, 0, len(targets))
	for range targets {
		result := <-results
		if result.attempted {
			attemptedTargets = append(attemptedTargets, result.target)
		}
		err := result.err
		if err != nil {
			code := grpcStatus.Code(err)
			if code == grpcCodes.Canceled || code == grpcCodes.Unavailable || code == grpcCodes.NotFound {
				if status == "COMPLETE" || status == "FAILED" {
					continue
				}
			}
			stopErrs = append(stopErrs, fmt.Errorf("stop remote test on %s: %w", result.target, err))
			failedErrors = append(failedErrors, err)
			continue
		}
		acknowledgedTargets = append(acknowledgedTargets, result.target)
	}
	sort.Strings(attemptedTargets)
	sort.Strings(acknowledgedTargets)
	stopErr := errors.Join(stopErrs...)
	if stopErr == nil {
		if graceful {
			b.startDistributedStopFinalizer(tr, test, executionGeneration)
		} else {
			b.finalizeAcknowledgedForcedStop(tr, test)
		}
		return nil
	}
	return &distributedStopFanoutError{
		attemptedTargets:    attemptedTargets,
		acknowledgedTargets: acknowledgedTargets,
		failedErrors:        failedErrors,
		err:                 stopErr,
	}
}

func initialGroupShardsForRun(group TestGroup, peakShards []GeneratorShardSummary, loadByTarget map[string]generatorLoadSnapshot) []GeneratorShardSummary {
	if javaHostSettings(group) != nil {
		return initialJavaHostShards(group, peakShards)
	}
	peakTotal := 0
	for _, shard := range peakShards {
		peakTotal += shard.VUsers
	}
	if !group.stageDriven && peakTotal == group.VUsers {
		return cloneGeneratorShardSummaries(peakShards)
	}
	targets := shardTargets(peakShards)
	if group.stageDriven {
		group.VUsers = groupCurrentVUsers(group)
	}
	bounded := make(map[string]generatorLoadSnapshot, len(peakShards))
	for _, shard := range peakShards {
		load := loadByTarget[shard.Target]
		load.AvailableCapacity = int32(shard.VUsers)
		bounded[shard.Target] = load
	}
	return capacityWeightedShardsForGroupIncludingZero(group, targets, bounded, shardStrategyForGroupShards(peakShards))
}

func isDistributedEngineOrGroupExitedError(err error) bool {
	if err == nil {
		return false
	}
	var grpcErr interface{ GRPCStatus() *grpcStatus.Status }
	if !errors.As(err, &grpcErr) || grpcErr.GRPCStatus() == nil || grpcErr.GRPCStatus().Code() != grpcCodes.FailedPrecondition {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "scale running group: engine not running") ||
		strings.Contains(msg, "scale running group: group not found:") ||
		strings.Contains(msg, "scale running group: engine stopped while waiting for group ") ||
		strings.Contains(msg, "execution stopped before scaling became ready")
}

func isDistributedScalingRejectedBeforeMutationError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, engine.ErrInitialRampInProgress) || isDistributedGroupCompletedError(err) || isDistributedAssignmentGoneError(err) {
		return true
	}
	var grpcErr interface{ GRPCStatus() *grpcStatus.Status }
	if !errors.As(err, &grpcErr) || grpcErr.GRPCStatus() == nil {
		return false
	}
	code := grpcErr.GRPCStatus().Code()
	msg := err.Error()
	if code == grpcCodes.ResourceExhausted {
		return true
	}
	if code == grpcCodes.Unavailable {
		return strings.Contains(msg, "generator is draining and cannot increase vusers")
	}
	if code == grpcCodes.FailedPrecondition {
		return strings.Contains(msg, "execution stopped before scaling became ready") ||
			strings.Contains(msg, "test assignment is stopping") ||
			strings.Contains(msg, "runtime resource immutable peak exceeded") ||
			strings.Contains(msg, "java_host_additional_ready_reservation_required") ||
			strings.Contains(msg, "java_shared_jvm_additional_slots_required") ||
			strings.Contains(msg, "group assignment is staged but not committed") ||
			strings.Contains(msg, "test assignment is staged but not committed") ||
			strings.Contains(msg, "source-plan population is fixed") ||
			strings.Contains(msg, "iteration runs do not support scaling") ||
			strings.Contains(msg, "scaling open workload groups is not supported") ||
			strings.Contains(msg, "group script is no longer available in the generator cache") ||
			strings.Contains(msg, "scale running group: engine not running") ||
			strings.Contains(msg, "scale running group: group not found:") ||
			strings.Contains(msg, "scale running group: engine stopped while waiting for group ")
	}
	return false
}

func (b *distributedExecutionBackend) ScaleVUsers(tr *TestRunner, test *ManagedTest, groupName string, targetVUsers int) (resultErr error) {
	tr.mu.RLock()
	podCapacityEnabled := test.podCapacityEnabled || tr.settings.CapacityPlanning.PodReservationsEnabled
	tr.mu.RUnlock()
	if podCapacityEnabled {
		tr.podCapacityMutationMu.Lock()
		defer tr.podCapacityMutationMu.Unlock()
	}
	var rollbackPodCapacity func()
	defer func() {
		if resultErr != nil && rollbackPodCapacity != nil {
			rollbackPodCapacity()
		}
	}()
	if targetVUsers < 0 || targetVUsers > maxManagedTestVUsers {
		return fmt.Errorf("target vusers must be between 0 and %d", maxManagedTestVUsers)
	}

	tr.mu.RLock()
	if tr.tests[test.ID] != test || test.Status != "RUNNING" || test.remoteFinalizing {
		status := test.Status
		tr.mu.RUnlock()
		if status == "PAUSED" {
			return fmt.Errorf("distributed test %w and cannot be scaled", errTestPausedWhileScaling)
		}
		return fmt.Errorf("distributed test is %s and cannot be scaled", status)
	}
	controlGeneration := test.remoteControlGeneration
	capEpoch := groupScaleFenceLocked(test, groupName)
	executionGeneration := test.executionGeneration
	executionCtx := test.executionCtx
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	groupExists := false
	var scaleGroup TestGroup
	for _, group := range test.Groups {
		if group.Name == groupName {
			groupExists = true
			scaleGroup = group
			break
		}
	}
	rawShards, hadShardsKey := test.remoteGroupShards[groupName]
	rawShards = cloneGeneratorShardSummaries(rawShards)
	shards := rawShards
	if len(rawShards) > 0 && len(test.remoteTargetStates) > 0 {
		shards = make([]GeneratorShardSummary, 0, len(rawShards))
		for _, shard := range rawShards {
			if remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
				continue
			}
			shards = append(shards, shard)
		}
	}
	groupTarget, groupTargetOK := test.remoteGroupTargets[groupName]
	previousGroupVUsers, hasPreviousGroupVUsers := test.scaleAdjustmentPrevious[groupName]
	if !hasPreviousGroupVUsers || len(shards) != len(rawShards) {
		if len(shards) > 0 {
			previousGroupVUsers = 0
			for _, shard := range shards {
				previousGroupVUsers += max(shard.VUsers, 0)
			}
		} else {
			previousGroupVUsers = testGroupCurrentShardVUsers(test, groupName)
		}
	}
	clientsByTarget, single, remoteTarget := cloneClientMap(test.remoteClientsByTarget), test.remoteClient, test.remoteTarget
	singleTarget := firstNonEmpty(groupTarget, remoteTarget)
	singleTargetDone := len(shards) == 0 && singleTarget != "" && remoteTargetStateDone(test.remoteTargetStates[singleTarget])
	tr.mu.RUnlock()
	if isDeviceGroup(scaleGroup) && targetVUsers == 0 {
		return b.endDeviceGroup(tr, test, groupName, singleTarget, shards, clientsByTarget, single, executionCtx, executionGeneration, runSupervisionToken)
	}
	if singleTargetDone && !hadShardsKey && len(rawShards) == 0 {
		retired := false
		tr.mu.Lock()
		if tr.tests[test.ID] == test && test.executionGeneration == executionGeneration && remoteTargetStateDone(test.remoteTargetStates[singleTarget]) {
			if retireGroupShardTargetLocked(test, groupName, singleTarget) {
				retired = true
			} else {
				applyRetiredShardGroupStateLocked(test, groupName, true, 0)
				bumpRemoteGroupScaleEpochLocked(test, groupName)
				retired = true
			}
		}
		tr.mu.Unlock()
		if retired {
			tr.scheduleReconcileRetiredShardAccounting(test.ID)
		}
		return grpcStatus.Errorf(grpcCodes.FailedPrecondition, "%s: all shards for group %s have already completed", generatorrpc.GroupExecutionCompletedMessage, groupName)
	}
	if scaleGroup.RuntimeState == "ended" || ((len(rawShards) > 0 || hadShardsKey) && len(shards) == 0) {
		if len(rawShards) > 0 || (hadShardsKey && scaleGroup.RuntimeState != "ended") {
			retired := false
			tr.mu.Lock()
			if tr.tests[test.ID] == test && test.executionGeneration == executionGeneration {
				for _, shard := range rawShards {
					if shard.Target != "" && remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
						if retireGroupShardTargetLocked(test, groupName, shard.Target) {
							retired = true
						}
					}
				}
				if !retired {
					for _, group := range test.Groups {
						if group.Name == groupName && group.RuntimeState != "ended" {
							applyRetiredShardGroupStateLocked(test, groupName, true, 0)
							bumpRemoteGroupScaleEpochLocked(test, groupName)
							retired = true
							break
						}
					}
				}
			}
			tr.mu.Unlock()
			if retired {
				tr.scheduleReconcileRetiredShardAccounting(test.ID)
			}
		}
		return grpcStatus.Errorf(grpcCodes.FailedPrecondition, "%s: all shards for group %s have already completed", generatorrpc.GroupExecutionCompletedMessage, groupName)
	}
	if javaHostSettings(scaleGroup) != nil {
		return b.scaleJavaHostGroup(tr, test, scaleGroup, shards, clientsByTarget, executionCtx, executionGeneration, controlGeneration, capEpoch, runSupervisionToken, targetVUsers)
	}
	if previousGroupVUsers < 0 || previousGroupVUsers > maxManagedTestVUsers {
		return fmt.Errorf("stored group VUser count must be between 0 and %d", maxManagedTestVUsers)
	}
	for _, shard := range shards {
		if shard.VUsers < 0 || shard.VUsers > maxManagedTestVUsers {
			return fmt.Errorf("stored shard VUser count must be between 0 and %d", maxManagedTestVUsers)
		}
	}
	if executionCtx == nil {
		executionCtx = context.Background()
	}

	if !groupExists {
		return fmt.Errorf("test group not found: %s", groupName)
	}
	promotedLegacyTarget := false
	if len(shards) == 0 {
		if groupTargetOK && groupTarget != "" {
			shards = []GeneratorShardSummary{{Group: groupName, Target: groupTarget, VUsers: previousGroupVUsers}}
			promotedLegacyTarget = true
		}
	}
	if len(shards) == 0 {
		client, err := b.groupClientFromSnapshot(groupTarget, groupTargetOK, clientsByTarget, single, remoteTarget)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(executionCtx, b.timeout)
		defer cancel()
		if podCapacityEnabled {
			rollbackPodCapacity, err = tr.expandPodScale(ctx, test.ID, groupName, []GeneratorShardSummary{{Target: firstNonEmpty(groupTarget, remoteTarget), VUsers: targetVUsers}}, map[string]generatorClient{firstNonEmpty(groupTarget, remoteTarget): client})
			if err != nil {
				return err
			}
		}
		adjustment, err := client.AdjustVUsers(ctx, generatorrpc.VUserAdjustment{
			TestID:              test.ID,
			ExecutionGeneration: executionGeneration,
			GroupName:           groupName,
			TargetVUsers:        int32(targetVUsers),
			RunSupervisionToken: runSupervisionToken,
		})
		singleTarget := firstNonEmpty(groupTarget, remoteTarget)
		if isDistributedGroupCompletedError(err) || isDistributedAssignmentGoneError(err) || isDistributedScalingRejectedBeforeMutationError(err) {
			retired := false
			tr.mu.Lock()
			if tr.tests[test.ID] == test && test.executionGeneration == executionGeneration {
				if isDistributedGroupCompletedError(err) || remoteTargetStateDone(test.remoteTargetStates[singleTarget]) {
					if retireGroupShardTargetLocked(test, groupName, singleTarget) {
						retired = true
					} else {
						applyRetiredShardGroupStateLocked(test, groupName, true, 0)
						bumpRemoteGroupScaleEpochLocked(test, groupName)
						retired = true
					}
				}
			}
			tr.mu.Unlock()
			if retired {
				tr.scheduleReconcileRetiredShardAccounting(test.ID)
			}
			return fmt.Errorf("adjust remote vusers: %w", err)
		}
		if err != nil || !adjustment.Accepted {
			forwardErr := err
			if forwardErr != nil {
				forwardErr = fmt.Errorf("adjust remote vusers: %w", forwardErr)
			} else {
				forwardErr = fmt.Errorf("generator did not accept vuser adjustment for %s", test.ID)
			}
			tr.mu.RLock()
			targetDone := tr.tests[test.ID] == test && test.executionGeneration == executionGeneration && remoteTargetStateDone(test.remoteTargetStates[singleTarget])
			tr.mu.RUnlock()
			if !targetDone {
				rollbackErr := b.rollbackSingleShardVUsers(test.ID, executionGeneration, groupName, client, previousGroupVUsers, runSupervisionToken)
				if rollbackErr != nil {
					return &distributedVUserUncertainError{
						testID:            test.ID,
						unresolvedTargets: []string{firstNonEmpty(singleTarget, "generator")},
						err:               errors.Join(forwardErr, fmt.Errorf("restore remote vusers after ambiguous adjustment: %w", rollbackErr)),
					}
				}
			}
			return forwardErr
		}
		tr.mu.Lock()
		targetDone := remoteTargetStateDone(test.remoteTargetStates[singleTarget])
		current := distributedControlCommitCurrentLocked(tr, test, "RUNNING", controlGeneration) && groupScaleFenceLocked(test, groupName) == capEpoch && !targetDone
		retiredOnDone := false
		if !current && targetDone && tr.tests[test.ID] == test && test.executionGeneration == executionGeneration {
			if retireGroupShardTargetLocked(test, groupName, singleTarget) {
				retiredOnDone = true
			} else {
				applyRetiredShardGroupStateLocked(test, groupName, true, 0)
				bumpRemoteGroupScaleEpochLocked(test, groupName)
				retiredOnDone = true
			}
		}
		tr.mu.Unlock()
		if retiredOnDone {
			tr.scheduleReconcileRetiredShardAccounting(test.ID)
		}
		if !current {
			if !targetDone {
				rollbackErr := b.rollbackSingleShardVUsers(test.ID, executionGeneration, groupName, client, previousGroupVUsers, runSupervisionToken)
				if rollbackErr != nil {
					return &distributedVUserUncertainError{
						testID:            test.ID,
						unresolvedTargets: []string{firstNonEmpty(singleTarget, "generator")},
						err:               fmt.Errorf("distributed scale became stale; rollback vusers: %w", rollbackErr),
					}
				}
			}
			return fmt.Errorf("distributed scale became stale before commit")
		}
		return nil
	}

	clients, err := b.clientsFromSnapshot(clientsByTarget, single, remoteTarget)
	if err != nil {
		return err
	}
	targets := shardTargets(shards)
	loadByTarget := make(map[string]generatorLoadSnapshot, len(targets))
	type loadProbeResult struct {
		target   string
		snapshot generatorLoadSnapshot
		err      error
	}
	loadCh := make(chan loadProbeResult, len(targets))
	for _, target := range targets {
		target := target
		client := clients[target]
		if client == nil {
			return fmt.Errorf("selected generator %q is not connected", target)
		}
		go func() {
			ctx, cancel := context.WithTimeout(executionCtx, b.timeout)
			defer cancel()
			snapshot := b.probeGeneratorLoad(ctx, target, client)
			currentShardVUsers := shardVUsersForTarget(shards, target)
			snapshot.AvailableCapacity += int32(currentShardVUsers)
			restoreGroupRuntimeCapacity(&snapshot, scaleGroup, currentShardVUsers)
			for _, shard := range shards {
				if shard.Target == target {
					if err := boundRuntimeResourceScaleLoad(&snapshot, shard, scaleGroup); err != nil {
						loadCh <- loadProbeResult{target: target, err: err}
						return
					}
				}
			}
			loadCh <- loadProbeResult{target: target, snapshot: snapshot}
		}()
	}
	for range targets {
		result := <-loadCh
		if result.err != nil {
			return result.err
		}
		loadByTarget[result.target] = result.snapshot
	}
	scaleGroup.VUsers = targetVUsers
	scaleLoads, spanByTarget, boundedBySpan := capScaleLoadsByShardSpan(shards, loadByTarget, targetVUsers)
	nextShards := capacityWeightedShardsForGroupIncludingZero(scaleGroup, targets, scaleLoads, shardStrategyForGroupShards(shards))
	if len(nextShards) == 0 {
		if boundedBySpan {
			return fmt.Errorf("selected generators cannot accommodate %d VUsers within planned shard parameter spans without overlapping ordinals", targetVUsers)
		}
		return fmt.Errorf("selected generators have insufficient generator or runtime capacity for %d VUsers", targetVUsers)
	}
	nextShards, err = preserveShardCoordinatesByTarget(nextShards, shards)
	if err != nil {
		return fmt.Errorf("preserve distributed shard coordinates: %w", err)
	}
	if boundedBySpan {
		for _, shard := range nextShards {
			if span, ok := spanByTarget[shard.Target]; ok && shard.VUsers > span {
				return fmt.Errorf("selected generators cannot accommodate %d VUsers within planned shard parameter spans without overlapping ordinals", targetVUsers)
			}
		}
	}
	previousByTarget := make(map[string]int, len(shards))
	if podCapacityEnabled {
		rollbackPodCapacity, err = tr.expandPodScale(executionCtx, test.ID, groupName, nextShards, clients)
		if err != nil {
			return err
		}
	}
	for _, shard := range shards {
		previousByTarget[shard.Target] = shard.VUsers
	}
	type adjustResult struct {
		shard GeneratorShardSummary
		err   error
	}
	adjustCh := make(chan adjustResult, len(nextShards))
	for _, shard := range nextShards {
		shard := shard
		client := clients[shard.Target]
		if client == nil {
			adjustCh <- adjustResult{shard: shard, err: fmt.Errorf("selected generator %q is not connected", shard.Target)}
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(executionCtx, b.timeout)
			defer cancel()
			adjustment, err := client.AdjustVUsers(ctx, generatorrpc.VUserAdjustment{
				TestID:              test.ID,
				ExecutionGeneration: executionGeneration,
				GroupName:           groupName,
				TargetVUsers:        int32(shard.VUsers),
				RunSupervisionToken: runSupervisionToken,
			})
			if err != nil {
				adjustCh <- adjustResult{shard: shard, err: fmt.Errorf("adjust remote vusers on %s: %w", shard.Target, err)}
				return
			}
			if !adjustment.Accepted {
				adjustCh <- adjustResult{shard: shard, err: fmt.Errorf("generator did not accept vuser adjustment for %s on %s", test.ID, shard.Target)}
				return
			}
			adjustCh <- adjustResult{shard: shard}
		}()
	}
	attempted := make([]GeneratorShardSummary, 0, len(nextShards))
	var completedTargets []string
	var goneTargets []string
	var preMutationRejectedTargets []string
	var adjustErr error
	for range nextShards {
		result := <-adjustCh
		if isDistributedGroupCompletedError(result.err) {
			// Generator rejected scaling before mutating any state because this
			// group has already ended on that shard; do not roll it back.
			completedTargets = append(completedTargets, result.shard.Target)
		} else if isDistributedAssignmentGoneError(result.err) {
			goneTargets = append(goneTargets, result.shard.Target)
		} else if clients[result.shard.Target] != nil && isDistributedScalingRejectedBeforeMutationError(result.err) {
			preMutationRejectedTargets = append(preMutationRejectedTargets, result.shard.Target)
		} else if clients[result.shard.Target] != nil {
			// A transport error is ambiguous: the generator may have applied the
			// adjustment before its response was lost. Compensate every dispatched
			// RPC, not merely the requests whose acknowledgements arrived. Structured
			// pre-mutation rejections guarantee no state was mutated.
			attempted = append(attempted, result.shard)
		}
		if result.err != nil && adjustErr == nil {
			adjustErr = result.err
			continue
		}
	}
	if adjustErr != nil {
		liveAttempted := make([]GeneratorShardSummary, 0, len(attempted))
		retiredAny := false
		tr.mu.Lock()
		activeRun := tr.tests[test.ID] == test && test.executionGeneration == executionGeneration
		for _, shard := range attempted {
			if activeRun && remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
				completedTargets = append(completedTargets, shard.Target)
				continue
			}
			liveAttempted = append(liveAttempted, shard)
		}
		if activeRun {
			for _, target := range goneTargets {
				if remoteTargetStateDone(test.remoteTargetStates[target]) {
					completedTargets = append(completedTargets, target)
				}
			}
			for _, target := range preMutationRejectedTargets {
				if remoteTargetStateDone(test.remoteTargetStates[target]) {
					completedTargets = append(completedTargets, target)
				}
			}
			for _, target := range completedTargets {
				if retireGroupShardTargetLocked(test, groupName, target) {
					retiredAny = true
				} else if promotedLegacyTarget && !hadShardsKey && len(shards) == 1 {
					applyRetiredShardGroupStateLocked(test, groupName, true, 0)
					bumpRemoteGroupScaleEpochLocked(test, groupName)
					retiredAny = true
				}
			}
		}
		tr.mu.Unlock()
		if retiredAny {
			tr.scheduleReconcileRetiredShardAccounting(test.ID)
		}
		if len(liveAttempted) > 0 {
			if rollbackErr := b.rollbackShardVUsers(executionCtx, test.ID, executionGeneration, groupName, clients, liveAttempted, previousByTarget, runSupervisionToken); rollbackErr != nil {
				return &distributedVUserUncertainError{
					testID:            test.ID,
					unresolvedTargets: shardTargets(liveAttempted),
					err:               errors.Join(adjustErr, fmt.Errorf("rollback shard vusers: %w", rollbackErr)),
				}
			}
		}
		return adjustErr
	}
	tr.mu.Lock()
	current := distributedControlCommitCurrentLocked(tr, test, "RUNNING", controlGeneration) && groupScaleFenceLocked(test, groupName) == capEpoch
	curShards, hasCur := test.remoteGroupShards[groupName]
	curTargetSet := make(map[string]struct{}, len(curShards))
	for _, s := range curShards {
		curTargetSet[s.Target] = struct{}{}
	}
	if current {
		for _, shard := range nextShards {
			if remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
				current = false
				break
			}
			if hasCur || hadShardsKey {
				if _, stillPresent := curTargetSet[shard.Target]; !stillPresent {
					current = false
					break
				}
			}
		}
	}
	if !current {
		activeRun := tr.tests[test.ID] == test && test.executionGeneration == executionGeneration
		retiredOnDone := false
		liveAttempted := make([]GeneratorShardSummary, 0, len(attempted))
		for _, shard := range attempted {
			if remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
				if activeRun {
					if retireGroupShardTargetLocked(test, groupName, shard.Target) {
						retiredOnDone = true
					} else if promotedLegacyTarget && !hadShardsKey && len(shards) == 1 {
						applyRetiredShardGroupStateLocked(test, groupName, true, 0)
						bumpRemoteGroupScaleEpochLocked(test, groupName)
						retiredOnDone = true
					}
				}
				continue
			}
			if hasCur || hadShardsKey {
				if _, stillPresent := curTargetSet[shard.Target]; !stillPresent {
					continue
				}
			}
			liveAttempted = append(liveAttempted, shard)
		}
		if activeRun {
			for _, shard := range nextShards {
				if remoteTargetStateDone(test.remoteTargetStates[shard.Target]) {
					if retireGroupShardTargetLocked(test, groupName, shard.Target) {
						retiredOnDone = true
					} else if promotedLegacyTarget && !hadShardsKey && len(shards) == 1 {
						applyRetiredShardGroupStateLocked(test, groupName, true, 0)
						bumpRemoteGroupScaleEpochLocked(test, groupName)
						retiredOnDone = true
					}
				}
			}
		}
		tr.mu.Unlock()
		if retiredOnDone {
			tr.scheduleReconcileRetiredShardAccounting(test.ID)
		}
		if len(liveAttempted) > 0 {
			if rollbackErr := b.rollbackShardVUsers(executionCtx, test.ID, executionGeneration, groupName, clients, liveAttempted, previousByTarget, runSupervisionToken); rollbackErr != nil {
				return &distributedVUserUncertainError{
					testID:            test.ID,
					unresolvedTargets: shardTargets(liveAttempted),
					err:               fmt.Errorf("distributed scale became stale before commit; rollback shard vusers: %w", rollbackErr),
				}
			}
		}
		return fmt.Errorf("distributed scale became stale before commit")
	}
	if test.remoteRetiredGroupTargets != nil {
		for _, shard := range nextShards {
			delete(test.remoteRetiredGroupTargets, groupName+"\x00"+shard.Target)
		}
	}
	if !promotedLegacyTarget || hadShardsKey || len(test.remoteGroupShards) > 0 {
		if test.remoteGroupShards == nil {
			test.remoteGroupShards = make(map[string][]GeneratorShardSummary)
		}
		test.remoteGroupShards[groupName] = cloneGeneratorShardSummaries(nextShards)
		test.remoteGroupTargets = mergeRemoteGroupTargetsWithShardsLocked(test.remoteGroupTargets, test.remoteGroupShards)
		test.GeneratorShards = mergeActiveGroupShardsWithCompletedLocked(test, "")
	} else if test.remoteGroupTargets != nil && len(nextShards) > 0 {
		test.remoteGroupTargets[groupName] = nextShards[0].Target
	}
	applyRetiredShardGroupStateLocked(test, groupName, false, targetVUsers)
	bumpRemoteGroupScaleEpochLocked(test, groupName)
	shardsSnapshot := cloneGroupShardMap(test.remoteGroupShards)
	tr.mu.Unlock()
	// Keep the adoption checkpoint's placement current so a successor resumes
	// with the scaled VUser counts.
	if _, ownerID, _, claimErr := tr.generatorExecutionClaim(); claimErr == nil && tr.runAdoptionEnabled() {
		tr.armRunContinuity(executionCtx, test, executionGeneration, ownerID, runSupervisionToken, shardsSnapshot)
	}
	return nil
}

func preserveShardCoordinatesByTarget(next []GeneratorShardSummary, previous []GeneratorShardSummary) ([]GeneratorShardSummary, error) {
	previousByTarget := make(map[string]GeneratorShardSummary, len(previous))
	for _, shard := range previous {
		if _, duplicate := previousByTarget[shard.Target]; duplicate {
			return nil, fmt.Errorf("duplicate previous shard target %q", shard.Target)
		}
		previousByTarget[shard.Target] = shard
	}
	out := cloneGeneratorShardSummaries(next)
	for index := range out {
		prior, ok := previousByTarget[out[index].Target]
		if !ok {
			return nil, fmt.Errorf("new shard target %q has no stable coordinate", out[index].Target)
		}
		out[index].ShardOrdinal = prior.ShardOrdinal
		out[index].ShardCount = prior.ShardCount
		out[index].VUserIDOffset = prior.VUserIDOffset
		out[index].ParameterOffset = prior.ParameterOffset
		out[index].ParameterPopulation = prior.ParameterPopulation
		out[index].ParameterSpan = prior.ParameterSpan
		out[index].RuntimeResourceClaim = shardRuntimeResourceClaim(prior)
		out[index].RuntimeResourceAdmission = generatorrpc.CloneRuntimeResourceAdmission(prior.RuntimeResourceAdmission)
		// Scaling keeps the JVMs staged at assignment, so their outcome stands.
		out[index].JavaVM = cloneJavaVMShardOutcome(prior.JavaVM)
	}
	return out, nil
}

func inferShardParameterSpans(shards []GeneratorShardSummary) (map[string]int, int) {
	if len(shards) == 0 {
		return nil, 0
	}
	spans := make(map[string]int, len(shards))
	hasExplicitOrPopulation := false
	needLegacyInference := make([]GeneratorShardSummary, 0, len(shards))
	for _, shard := range shards {
		if shard.ParameterSpan > 0 {
			hasExplicitOrPopulation = true
			spans[shard.Target] = int(shard.ParameterSpan)
			continue
		}
		if shard.ParameterPopulation > 0 {
			hasExplicitOrPopulation = true
			needLegacyInference = append(needLegacyInference, shard)
		} else {
			spans[shard.Target] = 0
		}
	}
	if !hasExplicitOrPopulation {
		return nil, 0
	}
	if len(needLegacyInference) > 0 {
		ordered := cloneGeneratorShardSummaries(shards)
		sort.SliceStable(ordered, func(i, j int) bool {
			if ordered[i].ParameterOffset != ordered[j].ParameterOffset {
				return ordered[i].ParameterOffset < ordered[j].ParameterOffset
			}
			return ordered[i].ShardOrdinal < ordered[j].ShardOrdinal
		})
		for idx, shard := range ordered {
			if shard.ParameterSpan > 0 || shard.ParameterPopulation == 0 {
				continue
			}
			var inferred uint32
			if idx+1 < len(ordered) {
				if ordered[idx+1].ParameterOffset >= shard.ParameterOffset {
					inferred = ordered[idx+1].ParameterOffset - shard.ParameterOffset
				}
			} else if shard.ParameterPopulation >= shard.ParameterOffset {
				inferred = shard.ParameterPopulation - shard.ParameterOffset
			}
			spans[shard.Target] = int(inferred)
		}
	}
	total := 0
	for _, span := range spans {
		total += span
	}
	return spans, total
}

func capScaleLoadsByShardSpan(shards []GeneratorShardSummary, loadByTarget map[string]generatorLoadSnapshot, targetVUsers int) (map[string]generatorLoadSnapshot, map[string]int, bool) {
	spans, totalSpan := inferShardParameterSpans(shards)
	if totalSpan <= 0 || targetVUsers > totalSpan {
		return loadByTarget, spans, false
	}
	bounded := make(map[string]generatorLoadSnapshot, len(loadByTarget))
	for target, snapshot := range loadByTarget {
		if span, ok := spans[target]; ok && int(snapshot.AvailableCapacity) > span {
			if span < 0 {
				snapshot.AvailableCapacity = 0
			} else {
				snapshot.AvailableCapacity = int32(span)
			}
		}
		bounded[target] = snapshot
	}
	return bounded, spans, true
}

func (b *distributedExecutionBackend) AdjustDuration(tr *TestRunner, test *ManagedTest, newDuration time.Duration) error {
	tr.mu.RLock()
	for _, g := range test.Groups {
		if javaHostSettings(g) != nil {
			tr.mu.RUnlock()
			return fmt.Errorf("java_host_fixed_run_lifetime")
		}
	}
	previousDuration := test.durationAdjustmentPrevious
	if previousDuration <= 0 {
		previousDuration = test.Duration
	}
	executionGeneration := test.executionGeneration
	executionCtx := test.executionCtx
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	tr.mu.RUnlock()
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	clients, err := b.resolveClientsLocked(tr, test)
	if err != nil {
		return err
	}
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	tr.mu.RLock()
	targets = activePauseTargetsLocked(test, targets)
	tr.mu.RUnlock()
	attempted := make([]string, 0, len(targets))
	for _, target := range targets {
		attempted = append(attempted, target)
		ctx, cancel := context.WithTimeout(executionCtx, b.timeout)
		result, err := clients[target].AdjustDuration(ctx, generatorrpc.DurationAdjustment{
			TestID:                test.ID,
			ExecutionGeneration:   executionGeneration,
			TargetDuration:        newDuration,
			TargetDurationSeconds: distributedCompatibilityDurationSeconds(newDuration),
			RunSupervisionToken:   runSupervisionToken,
		})
		cancel()
		if err != nil {
			forwardErr := fmt.Errorf("adjust remote duration on %s: %w", target, err)
			rollbackErrs, unresolved := b.rollbackDurations(test.ID, executionGeneration, clients, attempted, previousDuration, runSupervisionToken)
			joined := errors.Join(append([]error{forwardErr}, rollbackErrs...)...)
			if len(unresolved) > 0 {
				return &distributedDurationUncertainError{testID: test.ID, unresolvedTargets: unresolved, err: joined}
			}
			return joined
		}
		if !result.Accepted {
			forwardErr := fmt.Errorf("generator %s did not accept duration adjustment for %s", target, test.ID)
			rollbackErrs, unresolved := b.rollbackDurations(test.ID, executionGeneration, clients, attempted, previousDuration, runSupervisionToken)
			joined := errors.Join(append([]error{forwardErr}, rollbackErrs...)...)
			if len(unresolved) > 0 {
				return &distributedDurationUncertainError{testID: test.ID, unresolvedTargets: unresolved, err: joined}
			}
			return joined
		}
	}
	return nil
}

func (b *distributedExecutionBackend) rollbackDurations(testID string, executionGeneration uint64, clients map[string]generatorClient, attempted []string, previousDuration time.Duration, runSupervisionToken []byte) ([]error, []string) {
	rollbackErrs := make([]error, 0)
	unresolved := make([]string, 0)
	for i := len(attempted) - 1; i >= 0; i-- {
		target := attempted[i]
		client := clients[target]
		if client == nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("restore remote duration on %s: generator is not connected", target))
			unresolved = append(unresolved, target)
			continue
		}
		var rollbackErr error
		for attempt := 0; attempt < durableTransitionAttempts; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
			result, err := client.AdjustDuration(ctx, generatorrpc.DurationAdjustment{
				TestID:                testID,
				ExecutionGeneration:   executionGeneration,
				TargetDuration:        previousDuration,
				TargetDurationSeconds: distributedCompatibilityDurationSeconds(previousDuration),
				RunSupervisionToken:   runSupervisionToken,
			})
			cancel()
			if err == nil && result.Accepted {
				rollbackErr = nil
				break
			}
			if err != nil {
				rollbackErr = err
			} else {
				rollbackErr = fmt.Errorf("generator did not accept duration rollback for %s", testID)
			}
			if attempt+1 < durableTransitionAttempts {
				time.Sleep(durableTransitionRetryDelay)
			}
		}
		if rollbackErr != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("restore remote duration on %s: %w", target, rollbackErr))
			unresolved = append(unresolved, target)
		}
	}
	sort.Strings(unresolved)
	return rollbackErrs, unresolved
}

func distributedCompatibilityDurationSeconds(duration time.Duration) int64 {
	if duration <= 0 {
		return 0
	}
	seconds := int64(duration / time.Second)
	if duration%time.Second != 0 {
		seconds++
	}
	return seconds
}

func (b *distributedExecutionBackend) PauseTest(tr *TestRunner, test *ManagedTest) error {
	if used, err := b.applyAcknowledgedPauseControl(tr, test, true); used {
		return err
	}
	streams := b.snapshotMetricsStreams(tr, test)
	if len(streams) == 0 {
		return fmt.Errorf("distributed metrics stream is not initialized")
	}
	targets := orderedMetricsTargets(streams, b.configuredTargets())
	tr.mu.RLock()
	targets = activePauseTargetsLocked(test, targets)
	executionGeneration := test.executionGeneration
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	tr.mu.RUnlock()
	if len(targets) == 0 {
		return fmt.Errorf("no active generator pause participants")
	}
	return applyPauseControlFanout(test.ID, true, targets, func(target string, pause bool) error {
		if !tr.pauseTargetActive(test, target) {
			return nil
		}
		err := streams[target].SendPause(generatorrpc.PauseControl{TestID: test.ID, ExecutionGeneration: executionGeneration, Pause: pause, RunSupervisionToken: runSupervisionToken})
		if err != nil && !tr.pauseTargetActive(test, target) {
			return nil
		}
		return err
	})
}

func (b *distributedExecutionBackend) ResumeTest(tr *TestRunner, test *ManagedTest) error {
	if used, err := b.applyAcknowledgedPauseControl(tr, test, false); used {
		return err
	}
	streams := b.snapshotMetricsStreams(tr, test)
	if len(streams) == 0 {
		return fmt.Errorf("distributed metrics stream is not initialized")
	}
	targets := orderedMetricsTargets(streams, b.configuredTargets())
	tr.mu.RLock()
	targets = activePauseTargetsLocked(test, targets)
	executionGeneration := test.executionGeneration
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	tr.mu.RUnlock()
	if len(targets) == 0 {
		return fmt.Errorf("no active generator pause participants")
	}
	return applyPauseControlFanout(test.ID, false, targets, func(target string, pause bool) error {
		if !tr.pauseTargetActive(test, target) {
			return nil
		}
		err := streams[target].SendPause(generatorrpc.PauseControl{TestID: test.ID, ExecutionGeneration: executionGeneration, Pause: pause, RunSupervisionToken: runSupervisionToken})
		if err != nil && !tr.pauseTargetActive(test, target) {
			return nil
		}
		return err
	})
}

func (b *distributedExecutionBackend) applyAcknowledgedPauseControl(tr *TestRunner, test *ManagedTest, pause bool) (bool, error) {
	clients, err := b.resolveClientsLocked(tr, test)
	if err != nil {
		return true, err
	}
	targets := orderedGeneratorTargets(clients, b.configuredTargets())
	if len(targets) == 0 {
		return true, fmt.Errorf("distributed generator clients are not initialized")
	}
	tr.mu.RLock()
	targets = activePauseTargetsLocked(test, targets)
	required, scopeErr := processorPauseTargetsLocked(test)
	executionCtx := test.executionCtx
	tr.mu.RUnlock()
	if len(targets) == 0 {
		return true, fmt.Errorf("no active generator pause participants")
	}
	if scopeErr != nil {
		return true, scopeErr
	}
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	for _, target := range targets {
		if _, ok := clients[target].(acknowledgedPauseClient); !ok {
			if len(required) > 0 {
				return true, fmt.Errorf("processor pause requires acknowledged generator controls")
			}
			// Legacy/unit-test adapters remain compatible for nonprocessor work.
			return false, nil
		}
	}
	if pause && len(required) > 0 {
		if err := b.checkProcessorPauseCapabilities(executionCtx, tr, test, clients, targets, required); err != nil {
			return true, err
		}
	}

	tr.mu.Lock()
	executionGeneration := test.executionGeneration
	runSupervisionToken := cloneRunSupervisionToken(test.remoteRunSupervisionToken)
	test.remotePauseOperationSequence++
	if test.remotePauseOperationSequence == 0 {
		test.remotePauseOperationSequence++
	}
	operationSequence := test.remotePauseOperationSequence
	tr.mu.Unlock()
	operationID := uuid.NewString()
	attempted := make([]string, 0, len(targets))
	for _, target := range targets {
		if !tr.pauseTargetActive(test, target) {
			continue
		}
		attempted = append(attempted, target)
		client := clients[target].(acknowledgedPauseClient)
		if err := b.applyPauseControlWithRetry(executionCtx, client, generatorrpc.PauseControl{
			TestID:              test.ID,
			ExecutionGeneration: executionGeneration,
			Pause:               pause,
			RequireQuiescence:   pause && required[target],
			OperationID:         operationID,
			OperationSequence:   operationSequence,
			RunSupervisionToken: runSupervisionToken,
		}, func() bool { return tr.pauseTargetActive(test, target) }); err != nil {
			if !tr.pauseTargetActive(test, target) {
				continue
			}
			forwardErr := fmt.Errorf("apply acknowledged remote %s on %s: %w", pauseOperationName(pause), target, err)
			compensationID := uuid.NewString()
			tr.mu.Lock()
			test.remotePauseOperationSequence++
			if test.remotePauseOperationSequence == 0 {
				test.remotePauseOperationSequence++
			}
			compensationSequence := test.remotePauseOperationSequence
			tr.mu.Unlock()
			unresolved := make([]string, 0)
			compensationErrs := []error{forwardErr}
			for i := len(attempted) - 1; i >= 0; i-- {
				rollbackTarget := attempted[i]
				if !tr.pauseTargetActive(test, rollbackTarget) {
					continue
				}
				rollbackClient := clients[rollbackTarget].(acknowledgedPauseClient)
				rollbackErr := b.applyPauseControlWithRetry(context.Background(), rollbackClient, generatorrpc.PauseControl{
					TestID:              test.ID,
					ExecutionGeneration: executionGeneration,
					Pause:               !pause,
					RequireQuiescence:   !pause && required[rollbackTarget],
					OperationID:         compensationID,
					OperationSequence:   compensationSequence,
					RunSupervisionToken: runSupervisionToken,
				}, func() bool { return tr.pauseTargetActive(test, rollbackTarget) })
				if rollbackErr != nil && tr.pauseTargetActive(test, rollbackTarget) {
					unresolved = append(unresolved, rollbackTarget)
					compensationErrs = append(compensationErrs, fmt.Errorf("compensate remote %s on %s: %w", pauseOperationName(!pause), rollbackTarget, rollbackErr))
				}
			}
			joined := errors.Join(compensationErrs...)
			if len(unresolved) > 0 {
				sort.Strings(unresolved)
				return true, &distributedPauseUncertainError{testID: test.ID, unresolvedTargets: unresolved, err: joined}
			}
			return true, joined
		}
	}
	return true, nil
}

func pauseOperationName(pause bool) string {
	if pause {
		return "pause"
	}
	return "resume"
}

func (b *distributedExecutionBackend) applyPauseControlWithRetry(parent context.Context, client acknowledgedPauseClient, control generatorrpc.PauseControl, stillActive func() bool) error {
	var lastErr error
	for attempt := 0; attempt < durableTransitionAttempts; attempt++ {
		if !stillActive() {
			return nil
		}
		ctx, cancel := context.WithTimeout(parent, b.timeout)
		result, err := client.SetPaused(ctx, control)
		cancel()
		if !stillActive() {
			return nil
		}
		if err == nil {
			err = generatorrpc.ValidatePauseAcknowledgement(control, result)
		}
		if err == nil && result.Accepted && result.ErrorMessage == "" && result.CurrentPaused == control.Pause && result.AppliedOperationID == control.OperationID && result.AppliedOperationSequence == control.OperationSequence {
			return nil
		}
		switch {
		case err != nil:
			lastErr = err
		case !result.Accepted || result.ErrorMessage != "":
			lastErr = fmt.Errorf("generator rejected operation %s: %s", control.OperationID, result.ErrorMessage)
		case result.AppliedOperationID != control.OperationID:
			lastErr = fmt.Errorf("generator acknowledged operation %q, want %q", result.AppliedOperationID, control.OperationID)
		case result.AppliedOperationSequence != control.OperationSequence:
			lastErr = fmt.Errorf("generator acknowledged operation sequence %d, want %d", result.AppliedOperationSequence, control.OperationSequence)
		default:
			lastErr = fmt.Errorf("generator pause state is %t, want %t", result.CurrentPaused, control.Pause)
		}
		if attempt+1 < durableTransitionAttempts {
			time.Sleep(durableTransitionRetryDelay)
		}
	}
	return lastErr
}

func applyPauseControlFanout(testID string, pause bool, targets []string, send func(target string, pause bool) error) error {
	attempted := make([]string, 0, len(targets))
	operation := "pause"
	rollbackOperation := "resume"
	if !pause {
		operation = "resume"
		rollbackOperation = "pause"
	}
	for _, target := range targets {
		attempted = append(attempted, target)
		if err := send(target, pause); err != nil {
			errList := []error{fmt.Errorf("send remote %s control to %s: %w", operation, target, err)}
			for i := len(attempted) - 1; i >= 0; i-- {
				rollbackTarget := attempted[i]
				if rollbackErr := send(rollbackTarget, !pause); rollbackErr != nil {
					errList = append(errList, fmt.Errorf("send compensating remote %s control to %s: %w", rollbackOperation, rollbackTarget, rollbackErr))
				}
			}
			return errors.Join(errList...)
		}
	}
	return nil
}

// The snapshot* helpers below read the mutable remote* fields under tr.mu and return
// plain locals (cloning map/slice headers) so the control methods can resolve clients,
// dial, and make blocking gRPC calls WITHOUT holding tr.mu — mirroring the read/clear
// pattern in closeRemoteResources. They replace the direct clientsForTest/clientForGroup/
// metricsStreamsForTest reads, which raced the teardown/finalize mutators.
