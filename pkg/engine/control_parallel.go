package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const (
	defaultParallelConcurrency = 4
	maxParallelConcurrency     = 16
)

type parallelBranchResult struct {
	index                      int
	name                       string
	started, completed         time.Time
	quotaWaits                 []timeInterval
	variables                  map[string]string
	extracted                  map[string]int
	err                        error
	failed                     bool
	nonCutoffFailure           bool
	publicationRedactionFailed bool
	// phases sums the branch's request phases for the parent's open
	// authored transactions (a branch VUser has none of its own).
	phases sourceTransactionPhaseRollup
	// traces are the branch's slowest and first failed requests that sent a
	// trace context.
	traces sourceTransactionTraceExemplars
}

type parallelResultSink struct {
	downstream ResultSink
	failed     atomic.Bool
	// dispatchBranch is set when the block started from an async callback:
	// the branch's work is that dispatch's, and its phases go to the
	// parent's transactions opened during it. Otherwise dispatch work of the
	// branch's own (its async callbacks) joins none of the parent's open
	// transactions, which were all opened outside that dispatch.
	dispatchBranch bool
	// phases sums the branch's request phases for the parent's open
	// authored transactions.
	phasesMu sync.Mutex
	phases   sourceTransactionPhaseRollup
	traces   sourceTransactionTraceExemplars
}

func (s *parallelResultSink) RecordResult(result *protocol.Result) error {
	if result != nil && !result.Success {
		s.failed.Store(true)
	}
	s.notePhases(result)
	if s.downstream == nil {
		return nil
	}
	return s.downstream.RecordResult(result)
}

// notePhases applies noteSourceTransactionPhases' rule to a branch request.
func (s *parallelResultSink) notePhases(result *protocol.Result) {
	if s == nil || result == nil || result.BusinessTransaction {
		return
	}
	if resultOutsideSourceTransactions(result) {
		return
	}
	if dispatch, _ := result.ProtocolEvidence["async_dispatch"].(bool); dispatch && !s.dispatchBranch {
		return
	}
	if exemplar, ok := sourceTransactionTraceExemplarOf(result); ok {
		s.phasesMu.Lock()
		s.traces.offer(exemplar)
		s.phasesMu.Unlock()
	}
	sample, ok := sourceTransactionPhaseSample(result)
	if !ok {
		return
	}
	s.phasesMu.Lock()
	s.phases.merge(sample)
	s.phasesMu.Unlock()
}

func (s *parallelResultSink) phaseTotals() sourceTransactionPhaseRollup {
	s.phasesMu.Lock()
	defer s.phasesMu.Unlock()
	return s.phases
}

func (s *parallelResultSink) traceExemplars() sourceTransactionTraceExemplars {
	s.phasesMu.Lock()
	defer s.phasesMu.Unlock()
	return s.traces
}

func (s *parallelResultSink) RecordTransaction(result *protocol.Result) error {
	if result != nil && !result.Success {
		s.failed.Store(true)
	}
	if downstream, ok := s.downstream.(TransactionSink); ok {
		return downstream.RecordTransaction(result)
	}
	return s.RecordResult(result)
}

type parallelBranchDebugSink struct {
	downstream   DebugEvidenceSink
	emittedError atomic.Bool
}

func (p *parallelBranchDebugSink) RecordDebugActionEvent(event ReplayActionEvent) {
	if !event.Success {
		p.emittedError.Store(true)
	}
	if p.downstream != nil {
		p.downstream.RecordDebugActionEvent(event)
	}
}

func (vu *VUser) executeParallelBlock(ctx context.Context, action dsl.Action, phase string) bool {
	started := time.Now()
	// Branch VUsers carry no transaction state, so the block resolves its
	// correlation context once: inside an open transaction every branch keeps
	// that transaction's trace, and otherwise the branches share the block's.
	ctx, endTransactionRoot := vu.correlationContext(ctx, &protocol.Action{Name: action.Name})
	defer endTransactionRoot()
	success, idleWindows, cutOffOnly := vu.runParallelBranchesWithOutcome(ctx, action.Control, phase)
	// The block's sample leaves out the time its branches only queued for
	// quota; the enclosing transactions and iteration do too, and so does an
	// enclosing parallel block when this one runs in a branch.
	var idleQuota time.Duration
	for _, window := range idleWindows {
		idleQuota += window.end.Sub(window.start)
	}
	vu.llmQuotaWait += idleQuota
	if vu.trackQuotaWaitIntervals {
		vu.noteQuotaWaitIntervals(idleWindows...)
	}
	result := &protocol.Result{
		ActionName:   action.Name,
		Group:        vu.Group,
		Region:       vu.Region,
		Phase:        phase,
		StartTime:    started,
		Duration:     max(0, time.Since(started)-idleQuota),
		Success:      success,
		AuthoredStep: vu.currentBrowserAuthoredStep(),
	}
	if action.Attribution != nil {
		result.Hierarchy = strings.TrimSpace(vu.interpolate(action.Attribution.HierarchyPath))
		result.PageName = strings.TrimSpace(vu.interpolate(action.Attribution.PageName))
	}
	if !success {
		result.ErrorMessage = "one or more parallel branches failed"
	}
	var debugMeta *debugActionMeta
	if vu.debugSink != nil {
		if cutOffOnly {
			debugMeta = &debugActionMeta{SuppressDebugEvent: true}
		} else {
			debugMeta = vu.newDebugSequenceActionMeta(action, nil, "", false, 0, 0)
		}
	}
	vu.recordResultWithDebugMeta(result, vu.Script.Config.ErrorHandling, vu.Script.Config.Log, debugMeta)
	return success
}

func (vu *VUser) runParallelBranches(ctx context.Context, control *dsl.ControlFlow, phase string) bool {
	success, _ := vu.runParallelBranchesTimed(ctx, control, phase)
	return success
}

// runParallelBranchesTimed runs the branches and also returns the windows
// when some branch queued for quota and none was busy.
func (vu *VUser) runParallelBranchesTimed(ctx context.Context, control *dsl.ControlFlow, phase string) (bool, []timeInterval) {
	success, idleWindows, _ := vu.runParallelBranchesWithOutcome(ctx, control, phase)
	return success, idleWindows
}

func (vu *VUser) runParallelBranchesWithOutcome(ctx context.Context, control *dsl.ControlFlow, phase string) (bool, []timeInterval, bool) {
	if vu == nil || vu.Script == nil || control == nil || len(control.Branches) < 2 {
		return false, nil, false
	}
	if vu.runtimeCredentialRedactionError() != nil {
		return false, nil, false
	}
	if !parallelActionsRuntimeSafe(control.Branches) {
		return false, nil, false
	}
	if safety, ok := vu.Proto.(protocol.ParallelSafetyProvider); !ok || !safety.ParallelSafe() {
		return false, nil, false
	}
	concurrency := control.Concurrency
	if concurrency <= 0 {
		concurrency = defaultParallelConcurrency
	}
	concurrency = min(concurrency, maxParallelConcurrency, len(control.Branches))
	branchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]parallelBranchResult, len(control.Branches))
	semaphore := make(chan struct{}, concurrency)
	// Branches share the parent's dispatch-epoch counter; create it before
	// they start, as they run concurrently.
	vu.asyncDispatchEpochCounter()
	var wg sync.WaitGroup
	for index, branch := range control.Branches {
		index, branch := index, branch
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-branchCtx.Done():
				nonCutoff := ctx.Err() == nil || !vu.cutOffByStop(ctx.Err().Error())
				results[index] = parallelBranchResult{index: index, name: branch.Name, err: branchCtx.Err(), failed: true, nonCutoffFailure: nonCutoff}
				return
			}
			result := vu.runParallelBranch(branchCtx, index, branch, phase)
			results[index] = result
			if control.FailFast && (result.err != nil || result.failed) {
				cancel()
			}
		}()
	}
	wg.Wait()
	spans := make([]quotaWaitSpan, 0, len(results))
	for _, result := range results {
		spans = append(spans, quotaWaitSpan{start: result.started, end: result.completed, waits: result.quotaWaits})
	}
	idleWindows := idleQuotaWindows(spans)
	// Branch requests ran inside the parent's open authored transactions.
	// When the block ran from an async callback they are dispatch work, which
	// joins only the transactions opened during that dispatch, like the
	// callback's own requests (sourceTransactionTakes).
	for _, result := range results {
		vu.addSourceTransactionPhases(result.phases, vu.asyncDispatchActive())
		vu.offerSourceTransactionTraces(result.traces, vu.asyncDispatchActive())
	}
	for _, result := range results {
		if result.publicationRedactionFailed {
			vu.failRuntimeCredentialRedaction(fmt.Errorf("runtime credential redaction capacity exceeded"))
			return false, idleWindows, false
		}
	}
	success := true
	nonCutoffFailure := false
	for _, result := range results {
		if result.err != nil || result.failed {
			success = false
			if result.nonCutoffFailure || (result.err != nil && !vu.cutOffByStop(result.err.Error())) {
				nonCutoffFailure = true
			}
		}
		branchName := strings.TrimSpace(result.name)
		for key := range result.extracted {
			if value, ok := result.variables[key]; ok {
				if err := vu.mergeExtractions(&protocol.Result{Extractions: map[string]string{"parallel." + branchName + "." + key: value}}); err != nil {
					success = false
					nonCutoffFailure = true
				}
			}
		}
	}
	cutOffOnly := !success && !nonCutoffFailure && vu.interruptedByStop()
	return success, idleWindows, cutOffOnly
}

func (vu *VUser) runParallelBranch(ctx context.Context, index int, branch dsl.ParallelBranch, phase string) (result parallelBranchResult) {
	result = parallelBranchResult{index: index, name: strings.TrimSpace(branch.Name), started: time.Now()}
	defer func() { result.completed = time.Now() }()
	if err := vu.runtimeCredentialRedactionError(); err != nil {
		result.err, result.failed, result.nonCutoffFailure = err, true, true
		return
	}
	instance, err := getProtocolSafely(vu.Script.Protocol, vu.resultPublicationRedactionConfig())
	if err != nil {
		result.err, result.failed, result.nonCutoffFailure = err, true, true
		return
	}
	dispatchBranch := vu.asyncDispatchActive()
	sink := &parallelResultSink{downstream: vu.ResultSink, dispatchBranch: dispatchBranch}
	var branchDebugSink *parallelBranchDebugSink
	var branchDebug DebugEvidenceSink
	if vu.debugSink != nil {
		branchDebugSink = &parallelBranchDebugSink{downstream: vu.debugSink}
		branchDebug = branchDebugSink
	}
	variables := cloneStringMap(vu.Variables)
	if variables == nil {
		variables = make(map[string]string)
	}
	branchVU := &VUser{
		correlation:                  vu.correlation,
		browserInteractionVersion:    vu.browserInteractionVersion,
		browserDocumentProofVersion:  vu.browserDocumentProofVersion,
		ID:                           vu.ID,
		sourceSamplers:               vu.sourceSamplers,
		sourceParameters:             vu.sourceParameters,
		TotalVUsers:                  vu.TotalVUsers,
		Group:                        vu.Group,
		Region:                       vu.Region,
		RunID:                        vu.RunID,
		Proto:                        instance,
		Script:                       vu.Script,
		browserAuthoredSource:        vu.browserAuthoredSource,
		browserAuthoredDefinition:    vu.browserAuthoredDefinition,
		Metrics:                      vu.Metrics,
		ThroughputCap:                vu.ThroughputCap,
		capTally:                     vu.capTally,
		ResultSink:                   sink,
		Variables:                    variables,
		DataProvider:                 vu.DataProvider,
		LiveTableClient:              vu.LiveTableClient,
		LiveTableClientID:            vu.LiveTableClientID,
		LiveTableBindings:            vu.LiveTableBindings,
		liveTables:                   vu.liveTables,
		Parameters:                   NewParameterRuntime(vu.Script.Parameters, vu.DataProvider, vu.ID),
		ParameterAllocation:          vu.ParameterAllocation,
		SecretResolver:               vu.SecretResolver,
		RedactionConfig:              vu.RedactionConfig,
		importedCredentialInspection: vu.importedCredentialInspection,
		redactionNotices:             vu.redactionNotices,
		SnapshotStore:                vu.SnapshotStore,
		PauseControl:                 vu.PauseControl,
		IterationRateLimiter:         vu.IterationRateLimiter,
		QuotaPacer:                   vu.QuotaPacer,
		trackQuotaWaitIntervals:      vu.QuotaPacer != nil,
		quotaPauseBypass:             vu.quotaPauseBypass,
		Rendezvous:                   vu.Rendezvous,
		ExecutionGoals:               vu.ExecutionGoals,
		HardStopCtx:                  vu.HardStopCtx,
		RunHardStopCtx:               vu.RunHardStopCtx,
		ActionBoundaryCtx:            vu.ActionBoundaryCtx,
		debugSink:                    branchDebug,
		debugSampled:                 vu.debugSampled,
		debugHARCapture:              vu.debugHARCapture,
		debugActionIndex:             vu.debugActionIndex,
		logHandler:                   vu.logHandler,
		extractedVariables:           make(map[string]int),
		sourceTransactions:           make(map[string]*sourceTransactionRuntimeState),
		asyncDispatchBranch:          dispatchBranch,
		asyncDispatchEpochs:          vu.asyncDispatchEpochs,
	}
	if dispatchBranch {
		// Everything the branch records is this dispatch's work.
		branchVU.asyncDispatchEpoch = vu.asyncDispatchEpoch
	}
	defer func() { result.phases, result.traces = sink.phaseTotals(), sink.traceExemplars() }()
	if vu.liveTables != nil {
		branchVU.liveTableLane = vu.liveTables.branchLane(vu.liveTableLane, index)
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := branchVU.settleLiveTableLeases(cleanupCtx, false, true); err != nil {
				result.err, result.failed = err, true
			}
		}()
	}
	// A branch's samples belong to the parent's iteration.
	branchVU.currentIteration.Store(vu.currentIteration.Load())
	// A branch's device shares the parent's pixel rule and byte budget, and
	// its evidence goes to the parent's archive.
	branchVU.deviceShare.Store(vu.deviceEvidenceShare())
	branchVU.deviceArtifactTarget = vu.deviceArtifactSink()
	branchVU.runCtx, branchVU.lifetime = vu.runCtx, vu.lifetime
	// The branch's protocol instance opens its own device session, whose
	// sampler keeps its own running counts.
	branchVU.deviceSampler = nextDeviceSampler()
	defer func() { result.publicationRedactionFailed = branchVU.runtimePublicationUnavailable() }()
	defer branchVU.closeErrorLogs()
	branchVU.ensureImportedCredentialInspection()
	branchVU.bindRuntimeTextRedactor()
	if err := branchVU.prepareNativeServices(); err != nil {
		result.err, result.failed, result.nonCutoffFailure = err, true, true
		return
	}
	config := vuserProtoConfig(buildProtoConfigForRunModeWithSecretResolver(vu.Script, "load", branchVU.secretResolver()), vu.ID)
	if branchVU.debugSampled {
		config = injectDebugEvidenceProtoConfig(config, branchVU.debugHARCapture)
	}
	if vu.browserDocumentProofVersion != 0 {
		config["browser_document_proof_version"] = vu.browserDocumentProofVersion
	}
	if vu.browserDocumentProofVersion == 0 || vu.browserDocumentProofVersion >= 3 {
		if sink, ok := vu.ResultSink.(protocol.BrowserSourceJournalProvider); ok && dsl.BrowserDocumentCaptureRequested(vu.Script) {
			config["browser_document_source_journal"] = sink
		}
	}
	if vu.browserInteractionVersion != 0 {
		config["browser_interaction_evidence_version"] = vu.browserInteractionVersion
	}
	if vu.sourceSamplers != nil {
		vu.sourceSamplers.bindProtocolConfig(config, vu.Script)
	}
	if err := callProtocolInit(ctx, instance, config, vu.RedactionConfig); err != nil {
		result.err, result.failed = err, true
		if !vu.cutOffByStop(err.Error()) {
			result.nonCutoffFailure = true
		}
		return
	}
	defer func() {
		// The samples the branch's observer took after its last step, which
		// no step will carry.
		branchVU.flushDeviceSamples()
		branchVU.handOffDeviceLogs(vu.ResultSink)
		if teardownErr := branchVU.closeBranchProtocol(ctx, instance); teardownErr != nil && result.err == nil {
			result.err, result.failed = teardownErr, true
			if !vu.cutOffByStop(teardownErr.Error()) {
				result.nonCutoffFailure = true
			}
		}
		// A device cloud's video of the branch's session is fetched when
		// the virtual user ends, with its own sessions'.
		if parent, ok := vu.Proto.(protocol.DeviceVideoCollector); ok {
			if branch, ok := instance.(protocol.DeviceVideoCollector); ok {
				parent.AdoptDeviceVideos(branch)
			}
		}
	}()
	if source, ok := vu.Proto.(protocol.VerificationSnapshotter); ok {
		if destination, ok := instance.(protocol.VerificationController); ok {
			for _, check := range source.VerificationSnapshot() {
				if err := destination.ConfigureVerification(check); err != nil {
					result.err, result.failed, result.nonCutoffFailure = err, true, true
					return
				}
			}
		}
	}
	// Branches inherit the parent iteration's data bindings and ordinal
	// allocation before priming so vuser_id, value_for_each_vuser, and
	// block_size match the parent VUser without advancing shared cursors.
	if branchVU.Parameters != nil {
		skip := branchVU.Parameters.inheritSourceParameterStateMask(vu.Parameters)
		if allocated := branchVU.Parameters.inheritAllocatedParameterStateMask(vu.Parameters); len(allocated) > 0 {
			if skip == nil {
				skip = allocated
			} else {
				for k, v := range allocated {
					if v {
						skip[k] = true
					}
				}
			}
		}
		branchVU.Parameters.primeExcluding(skip)
	}
	_ = branchVU.refreshImportedCredentialRuntimeValues()
	cfg := &vu.Script.Config
	ignoreErrors := strings.EqualFold(strings.TrimSpace(phase), "teardown")
	if !branchVU.runNestedLifecycleActions(ctx, branch.Steps, phase, ignoreErrors, branchVU.makeLogger(cfg.Log), cfg.Log, cfg.ErrorHandling) {
		result.failed = true
		if !vu.interruptedByStop() {
			result.nonCutoffFailure = true
		}
	}
	if sink.failed.Load() {
		result.failed = true
		result.nonCutoffFailure = true
	} else if result.failed && branchDebugSink != nil && branchDebugSink.emittedError.Load() {
		result.nonCutoffFailure = true
	}
	result.variables = branchVU.Variables
	result.extracted = branchVU.extractedVariables
	result.quotaWaits = branchVU.llmQuotaWaitIntervals
	return
}

func parallelActionsRuntimeSafe(branches []dsl.ParallelBranch) bool {
	for _, branch := range branches {
		if len(dsl.ValidateParallelBranchRuntimeSafety(branch.Steps, "branch")) > 0 {
			return false
		}
		stack := append([]dsl.Action(nil), branch.Steps...)
		for len(stack) > 0 {
			action := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			switch dsl.CanonicalActionType(strings.ToLower(strings.TrimSpace(action.Type))) {
			case "java_vuser_run", "browser":
				return false
			}
			if action.Control != nil {
				for _, nested := range action.Control.ActionBranches() {
					stack = append(stack, nested.Actions...)
				}
			}
		}
	}
	return true
}

func parallelRuntimeError(actionName string) error {
	return fmt.Errorf("control_parallel %q is not runtime-safe for this protocol or branch set", strings.TrimSpace(actionName))
}

// branchEvidenceTimeout caps a branch's device evidence finish (tests
// shorten it); branchTeardownTimeout bounds its protocol teardown.
var (
	branchEvidenceTimeout = 10 * time.Second
	branchTeardownTimeout = 5 * time.Second
)

// closeBranchProtocol closes a parallel branch's protocol instance: its
// device evidence is finished first under its own deadline, so a slow pull
// never eats the teardown's, and the session is then closed under a fresh
// one. A hard stop cuts the evidence short; the session is still closed
// under its own deadline. Evidence never fails the branch; only the
// teardown's error is returned.
func (vu *VUser) closeBranchProtocol(ctx context.Context, instance interface {
	Teardown(context.Context) error
}) error {
	func() {
		evidenceCtx, cancel := vu.deviceEvidenceContext(min(branchEvidenceTimeout, teardownTimeout()))
		defer cancel()
		vu.finishDeviceArtifacts(evidenceCtx)
	}()
	teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), branchTeardownTimeout)
	defer cancel()
	return callProtocolTeardown(teardownCtx, instance, vu.resultPublicationRedactionConfig())
}
