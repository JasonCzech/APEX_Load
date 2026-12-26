// Package engine implements the core VUser (virtual user) execution engine.
//
// The engine manages a pool of goroutines (one per VUser), schedules their execution
// via a pacing algorithm (ramp-up, steady-state), and aggregates metrics in a
// zero-lock hot path using buffered channels.
//
// Key design:
//   - 1 VUser = 1 goroutine, parked on an 8 KB stack between actions;
//     designed for 10k+ VUsers per pod
//   - Metrics use buffered channels (cap 10,000) to avoid lock contention
//   - sync.Pool reuses request/response buffers to reduce GC pressure
//   - T-digest for streaming percentile (p50/p95/p99) computation
//
// Example usage:
//
//	cfg := engine.Config{
//	    Script:   script,
//	    VUsers:   100,
//	    Duration: 5 * time.Minute,
//	    RampUp:   30 * time.Second,
//	}
//	eng, err := engine.New(cfg)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	result, err := eng.Run(ctx)
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/livetable"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	// MaxEngineVUsers is a defense-in-depth admission limit at the goroutine
	// creation boundary. API/controller validation uses the same value, but the
	// engine must remain safe for CLI and direct library callers as well.
	MaxEngineVUsers = 1_000_000
	MaxEngineGroups = 256
)

// Engine orchestrates VUser goroutines and metrics collection.
//
// The engine manages the full lifecycle of a load test:
//   - Init phase: Protocol initialization and setup actions
//   - Ramp-up phase: Gradual increase of active VUsers per pacing config
//   - Steady-state phase: All VUsers running; actions repeated until duration expires
//   - Teardown phase: Cleanup actions, graceful shutdown
//
// Metrics are collected asynchronously via buffered channels to minimize
// contention. Call MetricsSnapshot() periodically (e.g., every second) to
// extract aggregated metrics during or after a run.
type Engine struct {
	browserAuthoredDefinition protocol.BrowserAuthoredDefinition
	liveTableClient           livetable.Client
	liveTableClientID         string
	liveTableBindings         []LiveTableBinding
	runtimeResources          *engineRuntimeResources
	runtimePause              *engineRuntimePause
	pooledPilot               *javaPooledPilot
	brokerExecution           *javaBrokerExecution
	sharedExecution           *javaSharedGroup
	evidenceSchedule          []VUserLifetime
	evidenceStarted           func(time.Time)
	completionObserver        func(int, bool)
	script                    *dsl.Script
	vusers                    int
	duration                  time.Duration
	terminationMode           string
	rampUp                    time.Duration
	metrics                   *MetricsCollector
	data                      *DataProvider
	mu                        sync.Mutex // guards cancel
	cancel                    context.CancelFunc
	softStop                  context.CancelFunc
	secrets                   SecretResolver
	redaction                 *RedactionConfig
	// importedCredentials is the run's single retained-credential locator walk.
	// Every VUser this engine creates is handed it; see
	// runtimeSecretValuesForScript.
	importedCredentials *importedCredentialInspection
	// redactionNotices records a run-scoped script-sourced redaction drop so the
	// run result carries it, not only the process log.
	redactionNotices *scriptSourcedRedactionNotices
	sourceParameters *sourceParameterState
	sourceSamplers   *sourceSamplerRuntime
	// javaVuserCapacityLimit is populated by the governed runtime validation
	// immediately before Run acquires its process-wide persistent-session lease.
	javaVuserCapacityLimit int64

	// runHardStop cancels the run's explicit hard-stop context (Stop
	// only; the duration's timeout does not).
	runHardStop context.CancelFunc
}

// Config contains configuration for Engine creation.
type Config struct {
	// BrowserAuthoredDefinition is trusted original-source provenance, never DSL configuration.
	BrowserAuthoredDefinition protocol.BrowserAuthoredDefinition `json:"-"`
	// Live table capabilities are trusted caller wiring, never DSL configuration.
	// Governed single-group Java runtimes use the same admitted client boundary
	// as GroupConfig; an unmanaged script cannot manufacture a binding.
	LiveTableClient            livetable.Client
	LiveTableClientID          string
	LiveTableBindings          []LiveTableBinding
	RuntimeResourcePeakVUsers  int
	RuntimeResourceReservation protocol.RuntimeResourceReservation
	// EvidenceSchedule is trusted benchmark wiring, never DSL/API configuration.
	EvidenceSchedule []VUserLifetime
	// EvidenceStarted receives the schedule's clock origin; callbacks must return promptly.
	EvidenceStarted func(time.Time)
	// CompletionObserver runs after protocol cleanup, once per started VUser.
	CompletionObserver func(int, bool)
	TerminationMode    string
	Script             *dsl.Script      // Test script (required)
	VUsers             int              // Number of virtual users (required, > 0)
	Duration           time.Duration    // Total test duration (required, > 0)
	RampUp             time.Duration    // Ramp-up period (can be 0 for immediate start)
	RedactionConfig    *RedactionConfig // Optional caller-supplied runtime redaction rules/values
	SecretResolver     SecretResolver
	// TimingObserver receives value-free result timings from the metrics consumer.
	// It must return promptly. It is intended for controlled evidence collection,
	// is never exposed through script configuration, and is nil in normal runs.
	TimingObserver func(ResultTiming)
	// InitializationObserver runs after a VUser completes its init phase. Calls
	// may be concurrent; the observer must return promptly. Benchmark use only.
	InitializationObserver func(int)
}

// RunResult contains final test results after execution completes.
type RunResult struct {
	CompletedIterations int64
	TeardownErrors      int64 // Protocol cleanup failures; never inferred from log output.
	// JavaVMPlacements reports how a script that asked for shared JVMs ran.
	JavaVMPlacements  []JavaVMPlacement
	DroppedResults    int64           // Evidence is incomplete when this is nonzero.
	Duration          time.Duration   // Actual test duration
	TotalTransactions int64           // Total completed transactions across all VUsers
	TotalErrors       int64           // Total failed transactions
	FinalSnapshot     MetricsSnapshot // Aggregated metrics at end of run
	// NotTimedTransactions counts the TotalTransactions that held a device
	// step whose screen was there before its command: no response-time goal
	// judges their time.
	NotTimedTransactions int64
	// Warnings are operator-facing notes about how the run was executed that
	// do not fail it, such as script-sourced run-evidence redaction dropped on a
	// matcher bound. They never carry credential values.
	Warnings []string
}

// ScriptSourcedRedactionDropped reports whether a matcher bound forced this
// run's script-sourced run-evidence redaction to be dropped (so far).
func (e *Engine) ScriptSourcedRedactionDropped() bool {
	return e != nil && len(e.redactionNotices.scopes()) > 0
}

// New creates a new Engine with the given config.
//
// Validation:
//   - script must not be nil
//   - vusers must be > 0
//   - duration must be > 0
//
// The returned engine is not yet running; call Run() to start it.
func New(cfg Config) (*Engine, error) {
	if barriers, err := dsl.ScriptDistributedRendezvous(cfg.Script); err != nil {
		return nil, err
	} else if len(barriers) > 0 {
		return nil, fmt.Errorf("distributed rendezvous requires an admitted multi-group run")
	}
	if aliases, err := dsl.ScriptLiveTableAliases(cfg.Script); err != nil {
		return nil, err
	} else if len(aliases) > 0 && cfg.LiveTableClient == nil {
		return nil, fmt.Errorf("live_table requires an admitted client and bindings or explicitly seeded isolated replay")
	}
	if err := validateLiveTableBindings(cfg.Script, cfg.LiveTableClient, cfg.LiveTableClientID, cfg.LiveTableBindings); err != nil {
		return nil, err
	}
	if cfg.Script == nil {
		return nil, fmt.Errorf("script is required")
	}
	if err := validateMessageDetailRuntimeSupport(cfg.Script); err != nil {
		return nil, err
	}
	if err := importExecutionGateError(cfg.Script, "launch"); err != nil {
		return nil, err
	}
	if javaVuserScriptUsesPhaseLifecycle(cfg.Script) && javaVuserScriptHasLegacyRunAction(cfg.Script) {
		return nil, fmt.Errorf("java_vuser scripts must not mix persistent phase methods with legacy full_lifecycle actions")
	}
	if issues := dsl.ValidateWorkloadSettingsIssues(cfg.Script.Config.RunLogic, cfg.Script.Config.Pacing); len(issues) > 0 {
		return nil, fmt.Errorf("invalid workload settings: %s", issues[0])
	}
	if cfg.VUsers <= 0 {
		return nil, fmt.Errorf("vusers must be positive")
	}
	if cfg.VUsers > MaxEngineVUsers {
		return nil, fmt.Errorf("vusers must not exceed %d", MaxEngineVUsers)
	}
	if err := dsl.ValidateTermination(cfg.TerminationMode, cfg.Duration, cfg.Script); err != nil {
		return nil, err
	}
	if err := validateEvidenceSchedule(cfg); err != nil {
		return nil, err
	}
	dataProvider, err := NewDataProvider(cfg.Script.DataSources)
	if err != nil {
		return nil, fmt.Errorf("initialize data sources: %s", scrubSensitiveTextWithConfig(err.Error(), cfg.RedactionConfig))
	}
	if HasAllocatedParameters(cfg.Script) && isOpenWorkload(cfg.Script) {
		return nil, fmt.Errorf("unique parameter allocation, browser session identities and a device list require a closed workload")
	}
	if err := checkDeviceRange(cfg.Script, 0, cfg.VUsers); err != nil {
		return nil, err
	}
	if err := ValidateParameterAllocationTopology(cfg.Script); err != nil {
		return nil, err
	}
	allocation := ParameterAllocation{Population: cfg.VUsers, Iterations: cfg.Script.Config.RunLogic.Iterations}
	if _, _, err := CompileParameterAllocation(cfg.Script.Parameters, dataProvider, allocation); err != nil {
		return nil, err
	}
	secretResolver := cfg.SecretResolver
	if secretResolver == nil {
		secretResolver = newDefaultSecretResolverForProject(cfg.Script.ProjectID)
	}
	secretResolver, secretValues, err := snapshotReferencedSecrets(cfg.Script, secretResolver)
	if err != nil {
		return nil, fmt.Errorf("inspect script secret references: %s", scrubSensitiveTextWithConfig(err.Error(), cfg.RedactionConfig))
	}
	secretValues, scriptSourcedValues, importedCredentials, err := runtimeSecretValuesForScript(cfg.Script, secretResolver, secretValues)
	if err != nil {
		return nil, fmt.Errorf("inspect retained import credentials: %s", scrubSensitiveTextWithConfig(err.Error(), cfg.RedactionConfig))
	}
	secretValues, scriptSourcedValues = mergedRuntimeSecretValuesByOrigin(
		cfg.RedactionConfig,
		secretValues,
		scriptSourcedValues,
		scriptRedactsRunEvidence(cfg.Script),
	)
	runtimeRedaction, scriptSourcedDropped, err := buildRuntimeSecretRedaction(nil, secretValues, scriptSourcedValues)
	if err != nil {
		return nil, fmt.Errorf("prepare runtime secret redaction: %s", scrubSensitiveTextWithConfig(err.Error(), cfg.RedactionConfig))
	}
	redactionNotices := newScriptSourcedRedactionNotices(true)
	if scriptSourcedDropped {
		warnScriptSourcedRedactionDropped("script", cfg.Script.Name)
		redactionNotices.record("")
	}
	redactionConfig := ensureDynamicSecretRegistry(attachRuntimeSecretRedaction(inboundRuntimeRedactionBase(cfg.RedactionConfig, runtimeRedaction), runtimeRedaction))
	redactionConfig = withAuthoredEvidenceScrubbing(redactionConfig, scriptRedactsRunEvidence(cfg.Script))
	runtimeResources, resourceErr := newEngineRuntimeResources([]GroupConfig{{Name: "", Script: cfg.Script, VUsers: cfg.VUsers, RuntimeResourcePeakVUsers: cfg.RuntimeResourcePeakVUsers, RuntimeResourceReservation: cfg.RuntimeResourceReservation}})
	if resourceErr != nil {
		return nil, resourceErr
	}
	shared, err := newJavaSharedGroup(GroupConfig{Name: cfg.Script.Name, ScenarioID: cfg.Script.ID, Script: cfg.Script}, cfg.VUsers)
	if err != nil {
		return nil, err
	}
	metrics := NewMetricsCollector(10000)
	metrics.timingObserver = cfg.TimingObserver
	metrics.initializationObserver = cfg.InitializationObserver
	if judge := dsl.NewTransactionSLAJudgeForScript(cfg.Script, 0); judge != nil {
		metrics.SetTransactionResponseTimeSLAJudges(map[string]*dsl.TransactionSLAJudge{"": judge})
	}
	return &Engine{
		sharedExecution:   shared,
		liveTableClient:   cfg.LiveTableClient,
		liveTableClientID: cfg.LiveTableClientID,
		liveTableBindings: cloneLiveTableBindings(cfg.LiveTableBindings),
		runtimeResources:  runtimeResources,
		runtimePause:      newEngineRuntimePause(runtimeResources, false),
		evidenceSchedule:  append([]VUserLifetime(nil), cfg.EvidenceSchedule...),
		evidenceStarted:   cfg.EvidenceStarted, completionObserver: cfg.CompletionObserver,
		script:                    cfg.Script,
		browserAuthoredDefinition: cfg.BrowserAuthoredDefinition,
		vusers:                    cfg.VUsers,
		duration:                  cfg.Duration,
		terminationMode:           cfg.TerminationMode,
		rampUp:                    cfg.RampUp,
		metrics:                   metrics,
		data:                      dataProvider,
		secrets:                   secretResolver,
		redaction:                 redactionConfig,
		importedCredentials:       importedCredentials,
		redactionNotices:          redactionNotices,
	}, nil
}

func (e *Engine) Run(ctx context.Context) (runResult *RunResult, runErr error) {
	// Reject reuse before touching shared state or installing cleanup for a run
	// that may already be active. Pilot slots are permanently bound and single-use.
	if e.pooledPilot != nil && !e.pooledPilot.used.CompareAndSwap(false, true) {
		return nil, errors.New("pooled_pilot_already_used")
	}
	if e.brokerExecution != nil && !e.brokerExecution.used.CompareAndSwap(false, true) {
		return nil, errors.New("java_broker_already_used")
	}
	if err := e.runtimeResources.beginRun(); err != nil {
		return nil, err
	}
	defer e.runtimeResources.release()
	defer e.runtimePause.close()
	if err := nativeScriptExecutionHostError(e.script); err != nil {
		return nil, err
	}
	// Re-check durable import gates at the actual execution boundary. Engine
	// construction and execution are intentionally separate, and callers retain
	// the Script pointer, so a draft can acquire a blocker after New returns.
	// No protocol lookup or runtime preflight may happen before this check.
	if err := importExecutionGateError(e.script, "launch"); err != nil {
		return nil, err
	}
	if err := validateMessageDetailRuntimeSupport(e.script); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := e.runtimeResources.adopt(ctx); err != nil {
		return nil, err
	}
	ctx = e.runtimePause.bind(e.runtimeResources.bind(ctx, ""), "")

	var sourceErr error
	e.sourceParameters, sourceErr = newSourceParameterState([]*dsl.Script{e.script})
	if sourceErr != nil {
		return nil, sourceErr
	}
	e.sourceSamplers, sourceErr = newSourceSamplerRuntime([]*dsl.Script{e.script}, nil)
	if sourceErr != nil {
		return nil, sourceErr
	}
	defer func() { runErr = errors.Join(runErr, e.sourceSamplers.close()) }()
	if e.pooledPilot != nil {
		lifetime, stopLifetime := context.WithCancel(ctx)
		defer stopLifetime()
		e.mu.Lock()
		e.cancel = stopLifetime
		e.mu.Unlock()
		defer func() { runErr = errors.Join(runErr, e.pooledPilot.finish()) }()
		if err := e.pooledPilot.stage(lifetime, stopLifetime, e); err != nil {
			return nil, err
		}
		ctx = lifetime
	}
	if e.brokerExecution != nil {
		lifetime, stop := context.WithCancel(ctx)
		defer stop()
		e.mu.Lock()
		e.cancel = stop
		e.mu.Unlock()
		defer func() { runErr = errors.Join(runErr, e.brokerExecution.finish()) }()
		if err := e.brokerExecution.stage(lifetime, stop, e); err != nil {
			return nil, err
		}
		ctx = lifetime
	}
	if e.sharedExecution != nil {
		defer func() { runErr = errors.Join(runErr, e.sharedExecution.close()) }()
		if err := e.sharedExecution.prepare(ctx, e.secrets); err != nil {
			return nil, fmt.Errorf("protocol runtime: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
		}
		if e.sharedExecution.active() {
			lifetime, stop := context.WithCancel(ctx)
			defer stop()
			e.mu.Lock()
			e.cancel = stop
			e.mu.Unlock()
			if err := e.sharedExecution.start(lifetime, stop); err != nil {
				return nil, fmt.Errorf("protocol runtime: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
			}
			ctx = lifetime
		}
	}
	var cancel context.CancelFunc
	// A Java script's duration end is graceful: at the duration VUsers stop
	// starting iterations and leave at their next action boundary, so the
	// action in flight finishes and end() runs; the hard stop comes only after
	// the drain. Explicit Stop stays immediate.
	var durationEnd time.Time
	drain := time.Duration(0)
	// The explicit hard stop (Stop, or the caller aborting) is its own
	// context: the duration's timeout below never cancels it.
	// No archive is kept by a single-script engine, so nothing waits for a
	// device cloud's recordings here.
	runHardStopCtx, runHardStop := context.WithCancel(ctx)
	defer runHardStop()
	e.mu.Lock()
	e.runHardStop = runHardStop
	e.mu.Unlock()
	if e.terminationMode == dsl.TerminationIterations {
		ctx, cancel = context.WithCancel(ctx)
	} else {
		drain = javaDurationDrain(e.script)
		durationEnd = time.Now().Add(e.duration)
		ctx, cancel = context.WithTimeout(ctx, e.duration+drain)
	}
	startDurationDrain := func(softStop func()) func() {
		if drain <= 0 {
			return func() {}
		}
		timer := time.AfterFunc(time.Until(durationEnd), softStop)
		return func() { timer.Stop() }
	}
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()
	defer cancel()

	proto, err := e.vuserProtocol(0)
	if err != nil {
		return nil, fmt.Errorf("protocol init: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
	}
	if err := e.validateJavaVuserRuntime(ctx, proto); err != nil {
		return nil, fmt.Errorf("protocol runtime: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
	}
	javaCapacityPlan := NewJavaVuserCapacityPlan(e.script)
	var javaCapacityReservation *javaVuserCapacityReservation
	var javaLegacyReservation *javaVuserLegacyRunReservation
	staged := e.pooledPilot != nil || e.brokerExecution != nil || e.sharedExecution.active()
	if !staged && javaCapacityPlan.RequiresPersistentLifecycle() {
		javaCapacityReservation, err = reserveJavaVuserCapacity(javaCapacityPlan.Demand(e.vusers), e.javaVuserCapacityLimit)
		if err != nil {
			return nil, fmt.Errorf("protocol runtime: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
		}
	} else if !staged && javaVuserScriptUsesLegacyOneShot(e.script) {
		javaLegacyReservation, err = reserveLegacyJavaVuserRun()
		if err != nil {
			return nil, fmt.Errorf("protocol runtime: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
		}
	}
	defer javaCapacityReservation.Release()
	defer javaLegacyReservation.Release()

	protoConfig := buildProtoConfigForRunModeWithSecretResolver(e.script, "load", e.secrets)
	e.sourceSamplers.bindProtocolConfig(protoConfig, e.script)
	if _, ok := proto.(protocol.RuntimePreflightProvider); ok {
		targets, targetErr := runtimePreflightTargets(ctx, e.script, e.secrets)
		if targetErr != nil {
			return nil, fmt.Errorf("protocol runtime preflight: %s", scrubSensitiveTextWithConfig(targetErr.Error(), e.redaction))
		}
		preflight, _, preflightErr := protocol.RunRuntimePreflight(ctx, proto, protocol.RuntimePreflightRequest{
			RequiredFeatures: dsl.RequiredNativeRuntimeFeatures(e.script),
			Config:           protoConfig,
			Targets:          targets,
		})
		if preflightErr != nil {
			return nil, fmt.Errorf("protocol runtime preflight: %s", scrubSensitiveTextWithConfig(preflightErr.Error(), e.redaction))
		}
		for _, warning := range preflight.Warnings {
			slog.Warn("protocol runtime preflight warning", "code", safeRuntimeWarningCode(warning))
		}
	}
	mockNamespace := newRuntimeMockNamespace()
	applyRuntimeMockNamespace(protoConfig, mockNamespace)
	if hasDeviceList(e.script) {
		protoConfig[deviceprovider.ConfigOpenDevicesKey] = &deviceprovider.OpenDevices{}
	}
	releaseMockNamespace := protocol.AcquireRuntimeNamespace(mockNamespace)
	defer releaseMockNamespace()
	if !strings.EqualFold(strings.TrimSpace(e.script.Protocol), "java_vuser") {
		if err := callProtocolHealthCheck(ctx, proto, e.redaction); err != nil {
			slog.Warn("health check failed, proceeding anyway", "err", protocolHealthLogError(err))
		}
	} else if _, ok := proto.(protocol.RuntimeHealthChecker); !ok {
		// Defensive fallback for a future java_vuser implementation that exposes
		// static capabilities without the runtime health extension.
		if err := callProtocolHealthCheck(ctx, proto, e.redaction); err != nil {
			return nil, fmt.Errorf("protocol runtime health: %s", scrubSensitiveTextWithConfig(err.Error(), e.redaction))
		}
	}

	e.metrics.Start(time.Second)
	defer e.metrics.Stop()

	iterationRateLimiter := newIterationRateLimiter(e.script)
	if iterationRateLimiter != nil {
		e.metrics.SetTargetTPS(e.script.Config.Pacing.TPS)
		defer iterationRateLimiter.Stop()
	}
	quotaPacer := newGroupQuotaPacer(e.script, DataShardConfig{})
	if isOpenWorkload(e.script) {
		loopCtx, loopCancel := context.WithCancel(ctx)
		boundaryCtx, boundaryCancel := context.WithCancel(ctx)
		explicitGracefulStop := func() {
			boundaryCancel()
			loopCancel()
		}
		e.mu.Lock()
		e.softStop = explicitGracefulStop
		e.mu.Unlock()
		defer startDurationDrain(explicitGracefulStop)()
		defer func() {
			loopCancel()
			boundaryCancel()
			e.mu.Lock()
			e.softStop = nil
			e.mu.Unlock()
		}()
		result, err := e.runOpenWorkload(loopCtx, ctx, boundaryCtx, runHardStopCtx, protoConfig)
		e.metrics.Stop()
		if result != nil {
			if snap, ok := e.metrics.LatestSnapshot(); ok {
				result.FinalSnapshot = snap
			}
		}
		return result, err
	}

	// Execution goals cancel only loopCtx so VUsers stop claiming new
	// iterations; iterations already holding a reservation finish under ctx
	// (hard stop: duration timeout or Stop) and record their transactions.
	loopCtx, loopCancel := context.WithCancel(ctx)
	defer loopCancel()
	boundaryCtx, boundaryCancel := context.WithCancel(ctx)
	defer boundaryCancel()
	explicitGracefulStop := func() {
		boundaryCancel()
		loopCancel()
	}
	var executionGoals *ExecutionGoalLimiter
	if hasExecutionGoals(e.script.Config.RunLogic) {
		executionGoals = NewExecutionGoalLimiter(e.script.Config.RunLogic, loopCancel)
	}
	e.mu.Lock()
	e.softStop = explicitGracefulStop
	e.mu.Unlock()
	defer startDurationDrain(explicitGracefulStop)()
	defer func() {
		e.mu.Lock()
		e.softStop = nil
		e.mu.Unlock()
	}()

	start := time.Now()
	if e.evidenceStarted != nil {
		e.evidenceStarted(start)
	}
	var teardownErrors atomic.Int64
	var wg sync.WaitGroup
	var activeVUsers atomic.Int64
	rendezvous := NewRendezvousCoordinator()

	rampDelay := e.rampDelay()
	var startupErr error

	for i := 0; i < e.vusers; i++ {
		if loopCtx.Err() != nil {
			break
		}

		delay := rampDelay
		if len(e.evidenceSchedule) > 0 {
			delay = time.Until(start.Add(e.evidenceSchedule[i].StartAfter))
		} else if i == 0 {
			delay = 0
		}
		if delay > 0 && !sleepContext(loopCtx, delay) {
			break
		}
		if len(e.evidenceSchedule) > 0 && !time.Now().Before(start.Add(e.evidenceSchedule[i].StopAfter)) {
			startupErr = errors.New("evidence VUser admission missed its lifetime")
			break
		}

		wg.Add(1)
		vuserID := i

		vuProto, err := e.vuserProtocol(vuserID)
		if err != nil {
			safeErr := scrubSensitiveError(err, e.redaction)
			slog.Error("failed to create protocol for vuser", "vuser", vuserID, "err", safeErr)
			wg.Done()
			startupErr = safeErr
			break
		}
		bindProtocolRuntimeRedaction(vuProto, func() *RedactionConfig { return e.redaction })
		vuserConfig, initErr := withDeviceConfig(vuserProtoConfig(protoConfig, vuserID), e.script, vuserID)
		if initErr == nil {
			initErr = callProtocolInit(loopCtx, vuProto, vuserConfig, e.redaction)
		}
		progress := e.metrics.registerMessagingProgress(vuProto, "", e.runtimeResources)
		if err := initErr; err != nil {
			if loopCtx.Err() != nil {
				runProtocolTeardownWithMessagingProgress(vuProto, progress, func() *RedactionConfig { return e.redaction })
				wg.Done()
				break
			}
			safeErr := err
			slog.Error("failed to init protocol for vuser", "vuser", vuserID, "err", protocolInitLogError(e.script, nil, safeErr))
			runProtocolTeardownWithMessagingProgress(vuProto, progress, func() *RedactionConfig { return e.redaction })
			wg.Done()
			startupErr = safeErr
			break
		}
		// A context-ignoring adapter may return success after a peer has already
		// satisfied the exact goal. Do not launch this still-unentitled VUser.
		if loopCtx.Err() != nil {
			runProtocolTeardownWithMessagingProgress(vuProto, progress, func() *RedactionConfig { return e.redaction })
			wg.Done()
			break
		}

		e.metrics.SetActiveVUsers(activeVUsers.Add(1))

		go func() {
			var vu *VUser
			redaction := func() *RedactionConfig {
				if vu != nil {
					return vu.resultPublicationRedactionConfig()
				}
				return e.redaction
			}
			defer wg.Done()
			defer func() { e.metrics.SetActiveVUsers(activeVUsers.Add(-1)) }()
			teardownSettled := false
			teardownClean := false
			defer func() {
				if !teardownSettled {
					teardownErrors.Add(1)
				}
				if e.completionObserver != nil {
					e.completionObserver(vuserID, teardownSettled && teardownClean)
				}
			}()
			defer recoverVUserGoroutine(vuserID, redaction)
			defer func() {
				err := runProtocolTeardownWithMessagingProgress(vuProto, progress, redaction)
				if err != nil {
					teardownErrors.Add(1)
				}
				teardownClean = err == nil
				teardownSettled = true
			}()
			userLoop, userBoundary := loopCtx, boundaryCtx
			if len(e.evidenceSchedule) > 0 {
				var stopLoop, stopBoundary context.CancelFunc
				deadline := start.Add(e.evidenceSchedule[vuserID].StopAfter)
				userLoop, stopLoop = context.WithDeadline(loopCtx, deadline)
				userBoundary, stopBoundary = context.WithDeadline(boundaryCtx, deadline)
				defer stopLoop()
				defer stopBoundary()
			}

			vu = &VUser{
				browserAuthoredDefinition:    e.browserAuthoredDefinition,
				LiveTableClient:              e.liveTableClient,
				LiveTableClientID:            e.liveTableClientID,
				LiveTableBindings:            e.liveTableBindings,
				ID:                           vuserID,
				TotalVUsers:                  e.vusers,
				ParameterAllocation:          &ParameterAllocation{Population: e.vusers, Offset: vuserID, Iterations: e.script.Config.RunLogic.Iterations},
				Proto:                        vuProto,
				Script:                       e.script,
				Metrics:                      e.metrics,
				SecretResolver:               e.secrets,
				RedactionConfig:              e.redaction,
				importedCredentialInspection: e.importedCredentials,
				redactionNotices:             e.redactionNotices,
				sourceParameters:             e.sourceParameters,
				sourceSamplers:               e.sourceSamplers,
				IterationRateLimiter:         iterationRateLimiter,
				QuotaPacer:                   quotaPacer,
				Rendezvous:                   rendezvous,
				ExecutionGoals:               executionGoals,
				HardStopCtx:                  ctx,
				RunHardStopCtx:               runHardStopCtx,
				ActionBoundaryCtx:            userBoundary,
				DataProvider:                 e.data,
			}
			vu.Run(userLoop)
		}()
	}
	if startupErr != nil {
		cancel()
		wg.Wait()
		return nil, fmt.Errorf("initialize configured vuser load: %w", startupErr)
	}

	wg.Wait()
	elapsed := time.Since(start)
	e.metrics.Stop()

	result := &RunResult{
		JavaVMPlacements:     e.JavaVMPlacements(),
		CompletedIterations:  e.metrics.CompletedIterations(),
		TeardownErrors:       teardownErrors.Load(),
		DroppedResults:       e.metrics.current.droppedResults.Load(),
		Duration:             elapsed,
		TotalTransactions:    e.metrics.TotalTransactions(),
		TotalErrors:          e.metrics.TotalErrors(),
		NotTimedTransactions: e.metrics.NotTimedTransactions(),
		Warnings:             e.redactionNotices.warnings(),
	}
	if snap, ok := e.metrics.LatestSnapshot(); ok {
		result.FinalSnapshot = snap
	}
	if e.terminationMode == dsl.TerminationIterations {
		if got, expected := e.metrics.CompletedIterations(), int64(e.vusers)*int64(e.script.Config.RunLogic.Iterations); got != expected {
			return result, fmt.Errorf("iteration work incomplete: completed %d of %d iterations", got, expected)
		}
	}
	return result, nil
}

// validateJavaVuserRuntime keeps direct engine and CLI launches behind the same
// governed runtime boundary as controller and generator assignments. Combined
// lifecycle scripts pin one JVM per live VUser, so direct launches must reserve
// the advertised persistent-runner capacity before any VUser starts.
func (e *Engine) validateJavaVuserRuntime(ctx context.Context, instance protocol.Protocol) error {
	if e == nil || e.pooledPilot != nil || e.brokerExecution != nil || e.sharedExecution.active() || e.script == nil || !strings.EqualFold(strings.TrimSpace(e.script.Protocol), "java_vuser") {
		return nil
	}
	plan := NewJavaVuserCapacityPlan(e.script)
	capabilities, err := validatedJavaVuserRuntimeCapacityForPlan(ctx, instance, plan, plan.Demand(e.vusers))
	if err != nil {
		return err
	}
	e.javaVuserCapacityLimit = capabilities.MaxVUsers
	return nil
}

func javaVuserScriptUsesPhaseLifecycle(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	return javaVuserActionsUsePhaseLifecycle(script.Init) ||
		javaVuserActionsUsePhaseLifecycle(script.Actions) ||
		javaVuserActionsUsePhaseLifecycle(script.Teardown)
}

func javaVuserScriptHasLegacyRunAction(script *dsl.Script) bool {
	if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "java_vuser") {
		return false
	}
	return javaVuserActionsHaveLegacyRunAction(script.Init) ||
		javaVuserActionsHaveLegacyRunAction(script.Actions) ||
		javaVuserActionsHaveLegacyRunAction(script.Teardown)
}

func javaVuserActionsHaveLegacyRunAction(actions []dsl.Action) bool {
	for _, action := range actions {
		if strings.EqualFold(strings.TrimSpace(action.Type), "java_vuser_run") {
			method := ""
			if value, ok := action.Params["method"]; ok && value != nil {
				method = strings.TrimSpace(fmt.Sprint(value))
			}
			if method == "" || strings.EqualFold(method, "full_lifecycle") {
				return true
			}
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if javaVuserActionsHaveLegacyRunAction(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

func javaVuserActionsUsePhaseLifecycle(actions []dsl.Action) bool {
	for _, action := range actions {
		if strings.EqualFold(strings.TrimSpace(action.Type), "java_vuser_run") {
			method := ""
			if value, ok := action.Params["method"]; ok && value != nil {
				method = strings.TrimSpace(fmt.Sprint(value))
			}
			if method != "" && !strings.EqualFold(method, "full_lifecycle") {
				return true
			}
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				if javaVuserActionsUsePhaseLifecycle(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) Stop() {
	e.runtimePause.beginTerminal(true)
	e.mu.Lock()
	cancel, hardStop := e.cancel, e.runHardStop
	e.mu.Unlock()
	if hardStop != nil {
		hardStop()
	}
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) GracefulStop() {
	e.runtimePause.beginTerminal(false)
	e.mu.Lock()
	cancel := e.softStop
	e.mu.Unlock()
	if cancel != nil {
		cancel()
		return
	}
	e.Stop()
}

func (e *Engine) LatestSnapshot() (MetricsSnapshot, bool) {
	return e.metrics.LatestSnapshot()
}

func (e *Engine) rampDelay() time.Duration {
	if e.rampUp <= 0 || e.vusers <= 1 {
		return 0
	}
	return e.rampUp / time.Duration(e.vusers)
}

func (e *Engine) runOpenWorkload(
	schedulerCtx context.Context,
	hardStopCtx context.Context,
	actionBoundaryCtx context.Context,
	runHardStopCtx context.Context,
	protoConfig map[string]any,
) (*RunResult, error) {
	start := time.Now()
	iterationScript := cloneSingleIterationScript(e.script)
	// The single-iteration clone drops pacing, so the arrival workers share
	// one quota pacer built from the authored script.
	quotaPacer := newGroupQuotaPacer(e.script, DataShardConfig{})
	arrivals, bounded := boundedArrivalLimit(e.script, e.vusers)
	loopCtx, loopCancel := context.WithCancel(schedulerCtx)
	defer loopCancel()
	var executionGoals *ExecutionGoalLimiter
	if hasExecutionGoals(e.script.Config.RunLogic) {
		executionGoals = NewExecutionGoalLimiter(e.script.Config.RunLogic, loopCancel)
	}

	var wg sync.WaitGroup
	var activeWorkers atomic.Int64
	var initializedWorkers atomic.Int64
	var initErrMu sync.Mutex
	var firstInitErr error
	inFlightInits := 0
	abortedStartup := false
	finishInitFailure := func(err error) {
		initErrMu.Lock()
		if inFlightInits > 0 {
			inFlightInits--
		}
		if err != nil && firstInitErr == nil {
			firstInitErr = err
		}
		shouldAbort := !abortedStartup && initializedWorkers.Load() == 0 && inFlightInits == 0 && firstInitErr != nil
		if shouldAbort {
			abortedStartup = true
		}
		initErrMu.Unlock()
		if shouldAbort {
			loopCancel()
		}
	}
	setActive := func(delta int64) {
		e.metrics.SetActiveVUsers(activeWorkers.Add(delta))
	}

	inFlightLimit := openWorkloadInFlightLimit(e.script)
	limiter := newInFlightLimiter(inFlightLimit)

	runOpenWorkloadScheduler(loopCtx, e.script.Config.Pacing, DataShardConfig{}, e.script.Config.Pacing.TPS, func() int {
		if bounded {
			return arrivals
		}
		return 0
	}(), nil, nil, func() time.Duration { return time.Since(start) }, false, func(arrival int) {
		// Shed the arrival when the in-flight set is saturated: the SUT cannot
		// keep up, so dropping it protects the generator from unbounded
		// goroutine growth instead of silently throttling to a closed model.
		if !limiter.tryAcquire() {
			e.metrics.RecordSheddedArrival()
			if limiter.shouldWarn() {
				slog.Warn("open workload shedding arrivals: system under test cannot keep up; capping in-flight workers to protect the generator", "max_in_flight", inFlightLimit, "tps", e.script.Config.Pacing.TPS)
			}
			return
		}
		initErrMu.Lock()
		if abortedStartup {
			initErrMu.Unlock()
			limiter.release()
			return
		}
		if firstInitErr != nil && initializedWorkers.Load() == 0 && inFlightInits > 0 {
			// Hold new arrivals while an initial failure is observed and earlier
			// in-flight initializations drain to prove whether any succeeds.
			initErrMu.Unlock()
			limiter.release()
			e.metrics.RecordSheddedArrival()
			return
		}
		inFlightInits++
		initErrMu.Unlock()

		wg.Add(1)
		setActive(1)

		go func(workerID int) {
			var vu *VUser
			redaction := func() *RedactionConfig {
				if vu != nil {
					return vu.resultPublicationRedactionConfig()
				}
				return e.redaction
			}
			defer wg.Done()
			defer limiter.release()
			defer func() { setActive(-1) }()
			defer recoverVUserGoroutine(workerID, redaction)
			initSettled := false
			defer func() {
				if !initSettled {
					finishInitFailure(errors.New("arrival worker init aborted unexpectedly"))
				}
			}()

			vuProto, err := getProtocolSafely(e.script.Protocol, e.redaction)
			if err != nil {
				safeErr := scrubSensitiveError(err, e.redaction)
				slog.Error("failed to create protocol for arrival worker", "arrival", workerID, "err", safeErr)
				initSettled = true
				finishInitFailure(safeErr)
				return
			}
			bindProtocolRuntimeRedaction(vuProto, func() *RedactionConfig { return e.redaction })
			initErr := callProtocolInit(loopCtx, vuProto, vuserProtoConfig(protoConfig, workerID), e.redaction)
			progress := e.metrics.registerMessagingProgress(vuProto, "", e.runtimeResources)
			if err := initErr; err != nil {
				initSettled = true
				if loopCtx.Err() != nil {
					finishInitFailure(nil)
					runProtocolTeardownWithMessagingProgress(vuProto, progress, redaction)
					return
				}
				safeErr := err
				slog.Error("failed to init protocol for arrival worker", "arrival", workerID, "err", protocolInitLogError(e.script, nil, safeErr))
				finishInitFailure(safeErr)
				runProtocolTeardownWithMessagingProgress(vuProto, progress, redaction)
				return
			}
			initErrMu.Lock()
			initSettled = true
			if inFlightInits > 0 {
				inFlightInits--
			}
			if abortedStartup || loopCtx.Err() != nil {
				initErrMu.Unlock()
				runProtocolTeardownWithMessagingProgress(vuProto, progress, redaction)
				return
			}
			initializedWorkers.Add(1)
			initErrMu.Unlock()
			defer runProtocolTeardownWithMessagingProgress(vuProto, progress, redaction)

			vu = &VUser{
				LiveTableClient:              e.liveTableClient,
				LiveTableClientID:            e.liveTableClientID,
				LiveTableBindings:            e.liveTableBindings,
				ID:                           workerID,
				Proto:                        vuProto,
				Script:                       iterationScript,
				browserAuthoredSource:        e.script,
				browserAuthoredDefinition:    e.browserAuthoredDefinition,
				Metrics:                      e.metrics,
				SecretResolver:               e.secrets,
				RedactionConfig:              e.redaction,
				importedCredentialInspection: e.importedCredentials,
				redactionNotices:             e.redactionNotices,
				sourceParameters:             e.sourceParameters,
				sourceSamplers:               e.sourceSamplers,
				ExecutionGoals:               executionGoals,
				QuotaPacer:                   quotaPacer,
				HardStopCtx:                  hardStopCtx,
				RunHardStopCtx:               runHardStopCtx,
				ActionBoundaryCtx:            actionBoundaryCtx,
				DataProvider:                 e.data,
			}
			vu.Run(loopCtx)
		}(arrival)
	}, func(_ int, count int) {
		limiter.recordShed(int64(count))
		e.metrics.RecordSheddedArrivals(int64(count))
		if limiter.shouldWarn() {
			slog.Warn("open workload shedding overdue arrivals: generator scheduler exceeded bounded catch-up burst", "shed", count, "max_catch_up_burst", maxOpenWorkloadCatchUpBurst, "tps", e.script.Config.Pacing.TPS)
		}
	})

	if shed := limiter.Shed(); shed > 0 {
		slog.Warn("open workload shed arrivals over the run (offered TPS exceeded achievable throughput)", "shed", shed, "max_in_flight", inFlightLimit)
	}

	wg.Wait()
	initErrMu.Lock()
	startupErr := firstInitErr
	failedAllInits := (abortedStartup || initializedWorkers.Load() == 0) && startupErr != nil
	initErrMu.Unlock()
	if failedAllInits {
		return nil, fmt.Errorf("open workload could not initialize any arrival worker: %w", startupErr)
	}
	elapsed := time.Since(start)
	result := &RunResult{
		Duration:             elapsed,
		TotalTransactions:    e.metrics.TotalTransactions(),
		TotalErrors:          e.metrics.TotalErrors(),
		NotTimedTransactions: e.metrics.NotTimedTransactions(),
		Warnings:             e.redactionNotices.warnings(),
	}
	if snap, ok := e.metrics.LatestSnapshot(); ok {
		result.FinalSnapshot = snap
	}
	return result, nil
}

func newIterationRateLimiter(script *dsl.Script) *TokenBucket {
	return newShardIterationRateLimiter(script, DataShardConfig{})
}

// closedPacingShardTPS returns this generator's share of a closed-model
// pacing.tps target. pacing.tps is the group's aggregate throughput, so a
// group sharded across N generators paces each one at TPS/N, the same split
// open workloads use (openWorkloadShardTPS).
func closedPacingShardTPS(script *dsl.Script, shard DataShardConfig) float64 {
	if script == nil || dsl.CanonicalPacingType(script.Config.Pacing.Type) != "tps" {
		return 0
	}
	tps := script.Config.Pacing.TPS
	if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return 0
	}
	if shard.Count > 1 {
		return tps / float64(shard.Count)
	}
	return tps
}

func newShardIterationRateLimiter(script *dsl.Script, shard DataShardConfig) *TokenBucket {
	tps := closedPacingShardTPS(script, shard)
	if tps <= 0 {
		return nil
	}
	return NewTokenBucket(tps)
}
