package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/protocol"
)

const defaultScriptDebugConcurrencyGracefulStopTimeout = 10 * time.Second

var (
	errScriptDebugConcurrencyGlobalCapacity  = errors.New("global multi-VUser debug capacity exhausted")
	errScriptDebugConcurrencyProjectCapacity = errors.New("project already has an active multi-VUser debug run")
	errScriptDebugNotAvailableForConcurrency = errors.New("Not available for a multi-VUser run")
)

func (m *ScriptDebugManager) concurrencyGracefulTimeout() time.Duration {
	if m != nil && m.concurrencyGracefulStopTimeout > 0 {
		return m.concurrencyGracefulStopTimeout
	}
	return defaultScriptDebugConcurrencyGracefulStopTimeout
}

func (m *ScriptDebugManager) concurrencyAdmissionProblem(projectID string, limits ScriptDebugConcurrencyLimits) (string, bool, bool) {
	if m == nil {
		return "", false, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.concurrencyAdmissionProblemLocked(projectID, limits)
}

func (m *ScriptDebugManager) concurrencyAdmissionProblemLocked(projectID string, limits ScriptDebugConcurrencyLimits) (string, bool, bool) {
	if m == nil {
		return "", false, false
	}
	targetProject := normalizeProjectID(projectID)
	var activeTotal, projectActive int
	for _, s := range m.sessions {
		if s == nil {
			continue
		}
		s.mu.RLock()
		isConcurrency := s.Mode == "concurrency"
		terminal := (replaySessionStatusTerminal(s.Status) && s.workerHasFinishedLocked()) || s.retired || s.workerAbandoned
		sessProject := normalizeProjectID(s.ProjectID)
		s.mu.RUnlock()
		if !isConcurrency || terminal {
			continue
		}
		activeTotal++
		if replaySessionProjectMatches(sessProject, targetProject) {
			projectActive++
		}
	}
	if limits.MaxActive > 0 && activeTotal >= limits.MaxActive {
		return fmt.Sprintf("Global multi-VUser debug limit reached (%d of %d active); retry after an active run finishes.", activeTotal, limits.MaxActive), true, false
	}
	if limits.MaxPerProject > 0 && projectActive >= limits.MaxPerProject {
		return fmt.Sprintf("Project already has %d active multi-VUser debug run(s) (limit %d).", projectActive, limits.MaxPerProject), false, true
	}
	return "", false, false
}

func prepareConcurrencyExecutionScript(script *dsl.Script, plan resolvedConcurrencyPlan, continueOnError *bool) (*dsl.Script, error) {
	if script == nil {
		return nil, fmt.Errorf("script is required")
	}
	prepared := cloneScriptDefinition(script)
	if prepared == nil {
		return nil, fmt.Errorf("script is required")
	}
	evidence, hasValidJavaApproval := readJavaVuserAuthoringApproval(script)
	if hasValidJavaApproval && !libraryScriptHashMatches(script, evidence.ContentHash) {
		hasValidJavaApproval = false
	}

	prepared.Config.RunLogic.WorkloadModel = "closed"
	prepared.Config.RunLogic.TerminationMode = plan.TerminationMode
	if plan.TerminationMode == dsl.TerminationIterations {
		prepared.Config.RunLogic.Iterations = plan.IterationsPerVUser
	} else {
		// S1: duration mode clears the script's iteration cap so VUsers iterate
		// until duration elapses.
		prepared.Config.RunLogic.Iterations = 0
	}
	if plan.ThinkTimeIgnore {
		prepared.Config.ThinkTime.Ignore = true
	}
	effectiveContinue := debugContinueOnError(continueOnError, prepared)
	prepared.Config.ErrorHandling.ContinueOnError = dsl.ContinueOnErrorValue(effectiveContinue)
	if err := dsl.ValidateTermination(plan.TerminationMode, plan.Duration, prepared); err != nil {
		return nil, err
	}
	if hasValidJavaApproval {
		stampJavaVuserAuthoringApproval(prepared, evidence.SessionID)
	}
	return prepared, nil
}

func buildConcurrencyRedactionConfig(
	script *dsl.Script,
	rules []engine.RedactionRule,
	runtimeSecretValues map[string]string,
	resolver engine.SecretResolver,
) (*engine.RedactionConfig, error) {
	redactionCfg, err := engine.NewRedactionConfig(rules)
	if err != nil {
		return nil, err
	}
	var secretValues []string
	namedSecrets := make(map[string]string, len(runtimeSecretValues))
	for k, v := range runtimeSecretValues {
		namedSecrets[k] = v
	}
	if resolver != nil && script != nil {
		secretValues = append(secretValues, engine.RuntimeProtocolAuthCompositeValues(script, resolver)...)
		refNames, err := engine.ReferencedSecretNames(script)
		if err != nil {
			return nil, err
		}
		for _, name := range refNames {
			if _, exists := namedSecrets[name]; exists {
				continue
			}
			if val, ok := resolver.Resolve(name); ok && engine.IsUsableResolvedSecretValue(val) {
				namedSecrets[name] = val
			}
		}
	}
	if len(namedSecrets) > 0 {
		secretValues = append(secretValues, runtimeSecretValueList(engine.WithoutShortIdentityOverrideSecrets(script, namedSecrets))...)
	}
	if len(secretValues) > 0 {
		redactionCfg, err = engine.WithSecretValueRedactionChecked(redactionCfg, secretValues)
		if err != nil {
			return nil, err
		}
	}
	return redactionCfg, nil
}

func harOptionsForConcurrencyDebug(req *ScriptDebugStartRequest) protocol.ReplayHAROptions {
	if req != nil && req.RuntimeProfile != nil && req.RuntimeProfile.HAROptions != nil {
		return *req.RuntimeProfile.HAROptions
	}
	return engine.DefaultDebugReplayHAROptions()
}

// StartConcurrencyChecked validates capacity and termination bounds, creates an
// isolated concurrency session, and launches a single-group MultiGroupEngine
// worker reusing session lease, redaction, and fence mechanics.
func (m *ScriptDebugManager) StartConcurrencyChecked(
	scriptID string,
	script *dsl.Script,
	req ScriptDebugStartRequest,
	plan resolvedConcurrencyPlan,
	runtimeSecretValues map[string]string,
) (*ScriptDebugSession, error) {
	if m == nil {
		if req.releaseExecutionContext != nil {
			req.releaseExecutionContext()
		}
		return nil, errScriptDebugManagerClosed
	}
	if err := replayReviewGateError(script); err != nil {
		if req.releaseExecutionContext != nil {
			req.releaseExecutionContext()
		}
		return nil, err
	}
	if !plan.Preflight.Valid {
		if req.releaseExecutionContext != nil {
			req.releaseExecutionContext()
		}
		if plan.GlobalCapacityReached {
			return nil, fmt.Errorf("%w: %s", errScriptDebugConcurrencyGlobalCapacity, plan.AdmissionConflictReason)
		}
		if plan.ProjectCapacityReached {
			return nil, fmt.Errorf("%w: %s", errScriptDebugConcurrencyProjectCapacity, plan.AdmissionConflictReason)
		}
		return nil, fmt.Errorf("concurrency preflight invalid: %s", strings.Join(plan.Preflight.Issues, "; "))
	}

	preparedScript, err := prepareConcurrencyExecutionScript(script, plan, req.ContinueOnError)
	if err != nil {
		if req.releaseExecutionContext != nil {
			req.releaseExecutionContext()
		}
		return nil, err
	}

	redactionCfg, err := buildConcurrencyRedactionConfig(preparedScript, req.RedactionRules, runtimeSecretValues, req.SecretResolver)
	if err != nil {
		if req.releaseExecutionContext != nil {
			req.releaseExecutionContext()
		}
		return nil, fmt.Errorf("redaction config: %w", err)
	}

	executionCtx := req.executionContext
	if executionCtx == nil {
		executionCtx = context.Background()
	}
	releaseExecutionContext := req.releaseExecutionContext
	if releaseExecutionContext == nil {
		releaseExecutionContext = func() {}
	}
	sessionID := strings.TrimSpace(req.ReplaySessionID)
	releaseReservation := func() {}
	var leaseSignal *replaySessionLeaseSignal
	if m.reserveID != nil {
		reservedID, release, signal, err := m.reserveID(executionCtx, sessionID, preparedScript.ProjectID)
		if err != nil {
			releaseExecutionContext()
			return nil, err
		}
		sessionID = reservedID
		releaseReservation = release
		leaseSignal = signal
	} else if sessionID == "" {
		sessionID = uuid.New().String()
	}

	groupName := strings.TrimSpace(req.GroupName)
	if groupName == "" {
		groupName = strings.TrimSpace(preparedScript.Name) + "-debug"
		if strings.TrimSpace(preparedScript.Name) == "" {
			groupName = "script-debug"
		}
	}

	now := m.retention.clock()
	workerCtx, workerCancel := context.WithCancel(executionCtx)
	leaseFailure := watchReplaySessionLease(workerCtx, workerCancel, leaseSignal)
	actionGraphDigest := strings.TrimSpace(req.ActionGraphDigest)
	if actionGraphDigest == "" {
		actionGraphDigest, _ = scriptCorrelationActionGraphDigest(preparedScript)
	}
	contentHash := ""
	if actionGraphDigest != "" {
		contentHash = actionGraphDigest
	}
	contentRevision := strings.TrimSpace(req.ResolvedContentRevision)

	durationMs := float64(plan.Duration / time.Millisecond)
	rampUpDur := time.Duration(plan.Options.RampUpSeconds) * time.Second
	logLevel := effectiveConcurrencyLogLevel(req.LogLevel, preparedScript)
	runtimeProfile := replayRuntimeProfileForDebug(preparedScript, req, plan.ThinkTimeIgnore)
	runtimeProfile.LogLevel = logLevel

	retention := newConcurrencyRetentionBuffer(
		defaultScriptDebugConcurrencyMaxEvents,
		defaultScriptDebugConcurrencyMaxEventBytes,
		defaultScriptDebugConcurrencyFailureReserve,
		defaultScriptDebugConcurrencyMaxLogs,
		defaultScriptDebugConcurrencyMaxLogBytes,
	)

	session := &ScriptDebugSession{
		SessionIncarnation:           uuid.New().String(),
		executionContext:             executionCtx,
		workerContext:                workerCtx,
		runtimeUnavailableReason:     ScriptDebugRuntimeNotPaused,
		ID:                           sessionID,
		Mode:                         "concurrency",
		ScriptID:                     scriptID,
		ProjectID:                    normalizeProjectID(preparedScript.ProjectID),
		ContentHash:                  contentHash,
		Status:                       ScriptDebugRunning,
		Group:                        groupName,
		Protocol:                     preparedScript.Protocol,
		LogLevel:                     logLevel,
		RuntimeOverrideFields:        runtimeOverrideAppliedPaths(req.RuntimeOverrides),
		RuntimeProfile:               runtimeProfile,
		Preflight:                    cloneReplayPreflight(req.Preflight),
		StartedAt:                    &now,
		CurrentEventIndex:            -1,
		RunID:                        debugRunIdentity(req.RunID, sessionID),
		ContinueOnError:              debugContinueOnError(req.ContinueOnError, preparedScript),
		cancel:                       workerCancel,
		lastActivityAt:               now,
		stateChanged:                 make(chan struct{}),
		correlationActionGraphDigest: actionGraphDigest,
		reservation:                  leaseSignal,
		releaseID:                    releaseReservation,
		workerDone:                   make(chan struct{}),
		concurrencyRetention:         retention,
		Concurrency: &ScriptDebugSessionConcurrency{
			Config: plan.Options,
			Progress: &ScriptDebugConcurrencyProgress{
				Phase:         "preparing",
				DurationMs:    durationMs,
				PlannedVUsers: plan.Options.VUsers,
			},
		},
	}

	sink := newScriptDebugConcurrencySink(
		m,
		session,
		plan.Options.VUsers,
		plan.SampledVUsers,
		now,
		rampUpDur,
		logLevel,
		redactionCfg,
		retention,
	)
	session.concurrencySink = sink

	retention.appendLog(logLevel, "info", "session", fmt.Sprintf("Multi-VUser debug session started (%d VUsers, %s)", plan.Options.VUsers, plan.TerminationMode), "", nil, 0, nil, now)

	var pruneReleases []*replaySessionLeaseSignal
	defer func() { releaseRetainedReplaySessionSignals(pruneReleases) }()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		workerCancel()
		releaseExecutionContext()
		releaseReservation()
		return nil, errScriptDebugManagerClosed
	}
	_, pruneReleases = m.pruneExpiredLocked(now)
	if reason, globalCap, projectCap := m.concurrencyAdmissionProblemLocked(preparedScript.ProjectID, plan.Limits); reason != "" {
		m.mu.Unlock()
		workerCancel()
		releaseExecutionContext()
		releaseReservation()
		if globalCap {
			return nil, fmt.Errorf("%w: %s", errScriptDebugConcurrencyGlobalCapacity, reason)
		}
		if projectCap {
			return nil, fmt.Errorf("%w: %s", errScriptDebugConcurrencyProjectCapacity, reason)
		}
		return nil, fmt.Errorf("%w: %s", errScriptDebugSessionCapacity, reason)
	}
	if existing := m.sessions[sessionID]; existing != nil {
		m.mu.Unlock()
		workerCancel()
		releaseExecutionContext()
		releaseReservation()
		return nil, errScriptDebugSessionIDConflict
	}
	m.sessions[sessionID] = session
	_, enforceReleases := m.enforceMaxSessionsLocked(now, sessionID)
	pruneReleases = append(pruneReleases, enforceReleases...)
	if m.retention.maxSessions > 0 && len(m.sessions) > m.retention.maxSessions {
		delete(m.sessions, sessionID)
		m.mu.Unlock()
		workerCancel()
		releaseExecutionContext()
		releaseReservation()
		return nil, errScriptDebugSessionCapacity
	}
	m.mu.Unlock()

	cachedResolver := engine.CacheSecretResolverForRun(req.SecretResolver)
	harOpts := harOptionsForConcurrencyDebug(&req)
	groupCfg := engine.GroupConfig{
		Name:            groupName,
		Script:          preparedScript,
		VUsers:          plan.Options.VUsers,
		VUserIDOffset:   0,
		RampUp:          rampUpDur,
		RunID:           session.RunID,
		RedactionConfig: redactionCfg,
		SecretResolver:  cachedResolver,
		ResultSink:      sink,
		IterationSink:   sink,
		LogHandler:      sink.NewLogHandler(),
		DebugEvidence: &engine.DebugEvidenceOptions{
			SampledVUsers: plan.SampledVUsers,
			HAROptions:    harOpts,
			Sink:          sink,
		},
	}

	mge, mgeErr := engine.NewMultiGroup(engine.MultiGroupConfig{
		TerminationMode:      plan.TerminationMode,
		Groups:               []engine.GroupConfig{groupCfg},
		Duration:             plan.Duration,
		MaxRetainedSnapshots: 2,
	})
	if mgeErr != nil {
		m.handleConcurrencyPreRunError(executionCtx, releaseExecutionContext, workerCancel, leaseFailure, session, sink, redactionCfg, logLevel, mgeErr)
		return session.snapshot(), nil
	}

	if compiledRedaction := mge.GroupRedactionConfig(0); compiledRedaction != nil {
		sink.setRedactionConfig(compiledRedaction)
	}
	execStart := m.retention.clock()

	var alreadyStopped bool
	var earlyStopStage int
	current := m.withCurrentSession(session, func() {
		session.mu.Lock()
		if !session.retired && !session.workerAbandoned {
			session.concurrencyEngine = mge
		}
		alreadyStopped = session.concurrencyServerStopped ||
			replaySessionStatusTerminal(session.Status) ||
			session.retired ||
			session.workerAbandoned ||
			session.reservation.failureOrExpired(time.Now()) != nil
		earlyStopStage = session.concurrencyStopStage
		if !alreadyStopped && earlyStopStage < 2 {
			session.StartedAt = &execStart
		}
		session.mu.Unlock()
	})

	if !current || alreadyStopped {
		mge.Stop()
		workerCancel()
	} else if earlyStopStage >= 2 {
		sink.stoppedByOperator.Store(true)
		mge.Stop()
		workerCancel()
	} else {
		sink.setExecutionStart(execStart)
		m.broadcastIfCurrent("script_debug_started", session, -1, nil, nil, nil)
	}
	go m.reconcileWorkerCancellation(workerCtx, executionCtx, session)

	if current && !alreadyStopped && earlyStopStage == 1 {
		sink.stoppedByOperator.Store(true)
		mge.GracefulStop()
		m.armConcurrencyHardStopTimer(session, mge)
	}

	go m.runConcurrencyWorker(
		workerCtx,
		executionCtx,
		workerCancel,
		releaseExecutionContext,
		leaseFailure,
		session,
		mge,
		sink,
		plan,
		preparedScript,
		scriptID,
		contentRevision,
		contentHash,
		durationMs,
		rampUpDur,
	)

	return session.snapshot(), nil
}

func (m *ScriptDebugManager) handleConcurrencyPreRunError(
	executionCtx context.Context,
	releaseExecutionContext func(),
	workerCancel context.CancelFunc,
	leaseFailure *replaySessionLeaseSignal,
	session *ScriptDebugSession,
	sink *scriptDebugConcurrencySink,
	redactionCfg *engine.RedactionConfig,
	logLevel string,
	mgeErr error,
) {
	completedAt := m.retention.clock()
	cleanErr := mgeErr.Error()
	if redactionCfg != nil {
		cleanErr = redactionCfg.ScrubText(cleanErr)
	} else {
		cleanErr = "Concurrency execution initialization failed"
	}

	leaseErr := leaseFailure.retainForTerminal(m.retention.terminalTTL)
	fenceErr := replayExecutionFenceError(executionCtx, leaseFailure)
	terminalFenceEstablished := leaseErr == nil && fenceErr == nil

	var abandoned bool
	current := m.withCurrentSession(session, func() {
		session.mu.Lock()
		if session.concurrencyStopTimer != nil {
			session.concurrencyStopTimer.Stop()
			session.concurrencyStopTimer = nil
		}
		if session.workerAbandoned {
			abandoned = true
			session.mu.Unlock()
			return
		}
		session.CompletedAt = &completedAt
		session.terminalAt = &completedAt
		session.Status = ScriptDebugFailed
		session.terminalFenceEstablished = terminalFenceEstablished
		session.invalidateRuntimeStateLocked(ScriptDebugRuntimeSessionTerminal)
		session.concurrencyEngine = nil
		if session.Concurrency != nil {
			session.Concurrency.Progress = nil
			session.Concurrency.Summary = nil
		}
		if !terminalFenceEstablished {
			sink.markEvidenceUnavailable()
			session.omitRuntimeEvidenceLocked()
			switch {
			case fenceErr != nil:
				session.Error = fenceErr.Error()
			case leaseErr != nil:
				session.Error = leaseErr.Error()
			default:
				session.Error = errReplaySessionLeaseLost.Error()
			}
			session.rejectCorrelationEvidenceLocked("debugger session lost its replay-session integrity fence")
		} else {
			session.Error = cleanErr
			sink.retentionMu.Lock()
			if !sink.evidenceUnavailable.Load() {
				sink.retention.appendLog(logLevel, "error", "session", cleanErr, "", nil, 0, nil, completedAt)
			}
			sink.retentionMu.Unlock()
		}
		session.signalStateChangedLocked()
		session.mu.Unlock()
	})

	if current && !abandoned {
		m.broadcastTerminal("script_debug_failed", session, -1, nil, nil, nil)
		if !terminalFenceEstablished {
			m.retireUnfencedSession(session)
		}
	}
	m.finishWorker(session)
	releaseExecutionContext()
	workerCancel()
}

func (m *ScriptDebugManager) armConcurrencyHardStopTimer(session *ScriptDebugSession, mge *engine.MultiGroupEngine) {
	if m == nil || session == nil || mge == nil {
		return
	}
	timeout := m.concurrencyGracefulTimeout()
	session.mu.Lock()
	if replaySessionStatusTerminal(session.Status) || session.concurrencyStopStage != 1 || session.workerAbandoned || session.concurrencyFinalizing {
		session.mu.Unlock()
		return
	}
	if session.concurrencyStopTimer != nil {
		session.concurrencyStopTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(timeout, func() {
		var shouldHardStop bool
		session.mu.Lock()
		if !replaySessionStatusTerminal(session.Status) && session.concurrencyStopStage == 1 && !session.workerAbandoned && !session.concurrencyFinalizing {
			session.concurrencyStopStage = 2
			shouldHardStop = true
			session.appendConcurrencyControlLogLocked("warn", "Graceful stop deadline reached; forcing immediate stop", time.Now())
			m.scheduleWorkerAbandonBackstopLocked(session)
		}
		if session.concurrencyStopTimer == timer {
			session.concurrencyStopTimer = nil
		}
		session.mu.Unlock()
		if shouldHardStop {
			mge.Stop()
		}
	})
	session.concurrencyStopTimer = timer
	session.mu.Unlock()
}

func (m *ScriptDebugManager) runConcurrencyWorker(
	workerCtx context.Context,
	executionCtx context.Context,
	workerCancel context.CancelFunc,
	releaseExecutionContext func(),
	leaseFailure *replaySessionLeaseSignal,
	session *ScriptDebugSession,
	mge *engine.MultiGroupEngine,
	sink *scriptDebugConcurrencySink,
	plan resolvedConcurrencyPlan,
	preparedScript *dsl.Script,
	scriptID string,
	contentRevision string,
	contentHash string,
	durationMs float64,
	rampUpDur time.Duration,
) {
	defer m.finishWorker(session)
	defer releaseExecutionContext()
	defer workerCancel()

	type mgeOutcome struct {
		res *engine.MultiGroupRunResult
		err error
	}
	runDone := make(chan mgeOutcome, 1)
	go func() {
		res, err := mge.Run(workerCtx)
		runDone <- mgeOutcome{res: res, err: err}
	}()

readyWait:
	for {
		select {
		case <-mge.Ready():
			break readyWait
		case <-workerCtx.Done():
			break readyWait
		case outcome := <-runDone:
			m.finalizeConcurrencyWorker(executionCtx, leaseFailure, session, mge, sink, plan, preparedScript, scriptID, contentRevision, contentHash, durationMs, outcome.res, outcome.err)
			return
		}
	}

	resolvePhase := func() string {
		now := time.Now()
		session.mu.RLock()
		stopStage := session.concurrencyStopStage
		session.mu.RUnlock()
		if stopStage > 0 {
			return "stopping"
		}
		if plan.TerminationMode == dsl.TerminationDuration && plan.Duration > 0 && now.Sub(sink.runStartedAt) >= plan.Duration {
			return "stopping"
		}
		if int(sink.startedVUsers.Load()) < plan.Options.VUsers || (rampUpDur > 0 && now.Sub(sink.runStartedAt) < rampUpDur) {
			return "ramping"
		}
		return "steady"
	}

	publishProgress := func(phase string) {
		var activePtr *int
		if snap, ok := mge.LatestSnapshot(); ok {
			active := int(snap.ActiveVUsers)
			activePtr = &active
		}
		prog := sink.snapshotProgress(phase, durationMs, activePtr)
		published := false
		if !m.withCurrentWorkerSession(session, func() {
			session.mu.Lock()
			session.lastActivityAt = m.retention.clock()
			published = applyConcurrencyProgressLocked(session, prog)
			session.mu.Unlock()
		}) || !published {
			return
		}
		m.broadcastIfCurrent("script_debug_concurrency_progress", session, -1, nil, nil, nil)
	}

	// Publish transition out of "preparing" right when VUsers are ready.
	publishProgress(resolvePhase())

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	var finalOutcome mgeOutcome
waitLoop:
	for {
		select {
		case finalOutcome = <-runDone:
			break waitLoop
		case <-ticker.C:
			publishProgress(resolvePhase())
		}
	}

	m.finalizeConcurrencyWorker(executionCtx, leaseFailure, session, mge, sink, plan, preparedScript, scriptID, contentRevision, contentHash, durationMs, finalOutcome.res, finalOutcome.err)
}

func applyConcurrencyProgressLocked(session *ScriptDebugSession, prog *ScriptDebugConcurrencyProgress) bool {
	if session == nil || prog == nil || session.Concurrency == nil || replaySessionStatusTerminal(session.Status) || session.concurrencyFinalizing {
		return false
	}
	if session.concurrencyStopStage > 0 || session.concurrencyOperatorStop || session.concurrencyServerStopped {
		prog.Phase = "stopping"
	} else if session.Concurrency.Progress != nil && (session.Concurrency.Progress.Phase == "stopping" || session.Concurrency.Progress.Phase == "finalizing") {
		prog.Phase = session.Concurrency.Progress.Phase
	}
	session.Concurrency.Progress = prog
	return true
}

func (m *ScriptDebugManager) finalizeConcurrencyWorker(
	executionCtx context.Context,
	leaseFailure *replaySessionLeaseSignal,
	session *ScriptDebugSession,
	mge *engine.MultiGroupEngine,
	sink *scriptDebugConcurrencySink,
	plan resolvedConcurrencyPlan,
	preparedScript *dsl.Script,
	scriptID string,
	contentRevision string,
	contentHash string,
	durationMs float64,
	runRes *engine.MultiGroupRunResult,
	runErr error,
) {
	session.mu.Lock()
	session.concurrencyFinalizing = true
	if session.concurrencyStopTimer != nil {
		session.concurrencyStopTimer.Stop()
		session.concurrencyStopTimer = nil
	}
	operatorStop := session.concurrencyOperatorStop
	if operatorStop {
		sink.stoppedByOperator.Store(true)
	}
	publishedFinalizing := false
	if session.Concurrency != nil && !replaySessionStatusTerminal(session.Status) {
		session.Concurrency.Progress = sink.snapshotProgress("finalizing", durationMs, nil)
		publishedFinalizing = true
	}
	session.mu.Unlock()
	if publishedFinalizing {
		m.broadcastIfCurrent("script_debug_concurrency_progress", session, -1, nil, nil, nil)
	}

	var extraWarnings []string
	if droppedGroups := mge.ScriptSourcedRedactionDroppedGroups(); len(droppedGroups) > 0 {
		extraWarnings = append(extraWarnings, engine.ScriptSourcedRedactionDroppedWarnings(droppedGroups)...)
	}

	completedAt := m.retention.clock()
	summary := sink.BuildSummary(
		plan,
		scriptID,
		preparedScript.Name,
		contentRevision,
		contentHash,
		completedAt,
		runRes,
		mge.CompletedIterations(),
		runErr,
		extraWarnings,
	)
	sink.releaseSummaryAccumulators()

	leaseErr := leaseFailure.retainForTerminal(m.retention.terminalTTL)
	fenceErr := replayExecutionFenceError(executionCtx, leaseFailure)
	terminalFenceEstablished := leaseErr == nil && fenceErr == nil

	var (
		retainedEvents []engine.ReplayActionEvent
		droppedEvents  int
	)
	sink.retentionMu.Lock()
	if !sink.evidenceUnavailable.Load() && sink.retention != nil {
		retainedEvents = sink.retention.mergedEventsLocked()
	}
	if sink.retention != nil {
		droppedEvents = sink.retention.failureEventsDropped + sink.retention.sampledEventsDropped
	}
	sink.retentionMu.Unlock()

	messageType := "script_debug_completed"
	abandoned := false
	var terminalReport *engine.ReplayReport

	current := m.withCurrentSession(session, func() {
		session.mu.Lock()
		if session.concurrencyStopTimer != nil {
			session.concurrencyStopTimer.Stop()
			session.concurrencyStopTimer = nil
		}
		if session.workerAbandoned {
			abandoned = true
			session.mu.Unlock()
			return
		}
		session.CompletedAt = &completedAt
		session.invalidateRuntimeStateLocked(ScriptDebugRuntimeSessionTerminal)
		session.concurrencyEngine = nil
		session.terminalFenceEstablished = terminalFenceEstablished
		session.DroppedEventCount = droppedEvents

		if !terminalFenceEstablished {
			sink.markEvidenceUnavailable()
			session.omitRuntimeEvidenceLocked()
			session.FinalReport = nil
			if session.Concurrency != nil {
				session.Concurrency.Progress = nil
				session.Concurrency.Summary = nil
			}
			session.Status = ScriptDebugFailed
			if fenceErr != nil {
				session.Error = fenceErr.Error()
			} else if leaseErr != nil {
				session.Error = leaseErr.Error()
			} else {
				session.Error = errReplaySessionLeaseLost.Error()
			}
			session.rejectCorrelationEvidenceLocked("debugger session lost its replay-session integrity fence")
			messageType = "script_debug_failed"
			session.mu.Unlock()
			return
		}

		if session.RuntimeEvidenceUnavailable || sink.evidenceUnavailable.Load() {
			sink.markEvidenceUnavailable()
			session.omitRuntimeEvidenceLocked()
			omitConcurrencySummaryEvidence(summary)
			retainedEvents = nil
		}

		stopped := sink.stoppedByOperator.Load() || session.concurrencyOperatorStop
		serverStopped := session.concurrencyServerStopped
		serverReason := strings.TrimSpace(session.concurrencyStopReason)
		cleanErr := ""
		if runErr != nil && !errors.Is(runErr, context.Canceled) {
			cleanErr = sink.scrubText(runErr.Error())
		}

		report := &engine.ReplayReport{
			ReplaySessionID:   session.ID,
			ScriptHash:        contentHash,
			ScriptRevision:    contentRevision,
			RuntimeProfile:    cloneEngineReplayRuntimeProfile(&session.RuntimeProfile),
			Group:             session.Group,
			Protocol:          preparedScript.Protocol,
			StartedAt:         sink.runStartedAt,
			CompletedAt:       completedAt,
			DroppedEventCount: droppedEvents,
			Success:           summary != nil && summary.Outcome == "passed",
			Stopped:           stopped,
			Error:             cleanErr,
		}

		publishSummary := true
		if stopped {
			session.Status = ScriptDebugStopped
			session.Error = ""
			report.Stopped = true
			report.Success = false
			report.Error = ""
			messageType = "script_debug_stopped"
		} else if serverStopped {
			publishSummary = false
			if session.Status == ScriptDebugFailed {
				if strings.TrimSpace(session.Error) == "" {
					session.Error = serverReason
				}
				if strings.TrimSpace(session.Error) == "" {
					session.Error = cleanErr
				}
				report.Stopped = false
				report.Success = false
				report.Error = session.Error
				messageType = "script_debug_failed"
			} else {
				session.Status = ScriptDebugStopped
				if serverReason != "" {
					session.Error = serverReason
				}
				report.Stopped = true
				report.Success = false
				report.Error = session.Error
				messageType = "script_debug_stopped"
			}
		} else if cleanErr != "" {
			session.Status = ScriptDebugFailed
			session.Error = cleanErr
			report.Success = false
			report.Error = cleanErr
			messageType = "script_debug_failed"
		} else {
			session.Status = ScriptDebugCompleted
			session.Error = ""
			messageType = "script_debug_completed"
		}

		session.FinalReport = report
		reportCopy := *report
		reportCopy.Events = retainedEvents
		terminalReport = &reportCopy
		if session.Concurrency != nil {
			session.Concurrency.Progress = nil
			if publishSummary {
				session.Concurrency.Summary = summary
			} else {
				session.Concurrency.Summary = nil
			}
		}
		if replaySessionStatusTerminal(session.Status) {
			session.terminalAt = &completedAt
		}
		session.signalStateChangedLocked()
		session.mu.Unlock()
	})

	if !current || abandoned {
		return
	}

	if terminalFenceEstablished {
		m.broadcastTerminal(messageType, session, -1, nil, nil, terminalReport)
	} else {
		m.broadcastTerminal(messageType, session, -1, nil, nil, nil)
		m.retireUnfencedSession(session)
	}
}

func omitConcurrencySummaryEvidence(summary *ScriptDebugConcurrencySummary) {
	if summary == nil {
		return
	}
	if summary.ScriptName != "" {
		summary.ScriptName = "Script name omitted"
	}
	summary.OutcomeReasons = nil
	summary.Warnings = nil
	for i := range summary.Transactions {
		summary.Transactions[i].Name = fmt.Sprintf("Transaction #%d", i+1)
	}
	for i := range summary.Requests {
		summary.Requests[i].Name = fmt.Sprintf("Action #%d", i+1)
	}
	for i := range summary.VUserRows {
		summary.VUserRows[i].InitError = ""
		if summary.VUserRows[i].FirstError != nil {
			summary.VUserRows[i].FirstError.Action = "Action evidence unavailable"
			summary.VUserRows[i].FirstError.Message = "Runtime evidence unavailable"
		}
	}
	for i := range summary.ErrorGroups {
		summary.ErrorGroups[i].Action = "Action evidence unavailable"
		summary.ErrorGroups[i].Message = "Runtime evidence unavailable"
		summary.ErrorGroups[i].SampleEventIDs = nil
	}
}

// isConcurrencyHTTPStatusError maps manager sentinel errors to HTTP codes.
func concurrencyStartErrorHTTPStatus(err error) (int, bool) {
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, errScriptDebugConcurrencyGlobalCapacity):
		return http.StatusServiceUnavailable, true
	case errors.Is(err, errScriptDebugConcurrencyProjectCapacity):
		return http.StatusBadRequest, true
	default:
		return 0, false
	}
}
