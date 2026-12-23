package generatorrpc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/protocol"
	"github.com/jasonczech/apexload/pkg/scrub"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type assignmentStageDecisionKind uint8

const (
	assignmentStagePrepare assignmentStageDecisionKind = iota + 1
	assignmentStageAccepted
	assignmentStageRejected
	assignmentStageWait
)

type assignmentStageDecision struct {
	kind              assignmentStageDecisionKind
	plan              *assignmentStagePlan
	wait              <-chan struct{}
	errorMessage      string
	availableCapacity int32
	err               error
}

// assignmentRuntimePreflightError distinguishes a generator-specific runtime
// incompatibility from ordinary admission rejections. AssignWork exposes this
// condition as gRPC FailedPrecondition after rolling the staged reservation
// back, so controllers cannot mistake an incompatible generator for a normal
// negative-capacity acknowledgement.
type assignmentRuntimePreflightError struct {
	message string
}

func (e *assignmentRuntimePreflightError) Error() string {
	if e == nil {
		return "runtime preflight failed"
	}
	return e.message
}

// pendingAssignmentStage is coordinator-owned reservation state. At most one
// group per test is prepared concurrently, which keeps late-group duration,
// archive-writer creation, and duplicate retry semantics deterministic.
type pendingAssignmentStage struct {
	runtimeResources        assignmentRuntimeResources
	token                   uint64
	testID                  string
	groupName               string
	executionGeneration     uint64
	scriptID                string
	protocol                string
	vusers                  int32
	persistentJavaLifecycle bool
	legacyJavaLifecycle     bool
	persistentJavaDemand    int64
	sharedJavaDemand        int64
	done                    chan struct{}
}

// assignmentStagePlan is an immutable execution-preparation snapshot. The
// request is synchronously RPC-owned and read-only; scriptContent is copied out
// of the mutable cache before the compatibility lock is released.
type assignmentStagePlan struct {
	runtimeResources        assignmentRuntimeResources
	token                   uint64
	validated               validatedWorkAssignment
	hadCurrent              bool
	currentGuard            [sha256.Size]byte
	executionEnabled        bool
	scriptID                string
	scriptContent           []byte
	protocol                string
	persistentJavaLifecycle bool
	legacyJavaLifecycle     bool
	persistentJavaDemand    int64
	sharedJava              bool
	executionDuration       time.Duration
	durationOffset          time.Duration
	nextDuration            time.Duration
	nextDurationSeconds     int64
	nextLifecycle           assignmentLifecycleState
	nextCommitted           bool
	startPaused             bool
	needsArchive            bool
}

type preparedAssignmentStage struct {
	execution                       *groupExecution
	writer                          *archiveRecorder
	createdWriter                   bool
	browserDocumentCaptureRequested bool
	javaCapacity                    javaVuserCapacityObservation
	// sharedFallback: the runner refused a group admitted as shared, so it runs
	// on dedicated JVMs and must fit (and be recorded against) dedicated capacity.
	sharedFallback       bool
	sharedFallbackDemand int64
}

// AssignWork is the transport facade for the two-phase staging transition:
// bounded request validation, one coordinator reservation, unlocked execution
// preparation, and an atomic coordinator commit or rollback.
func (service *Service) AssignWork(ctx context.Context, assignment *pb.WorkAssignment) (ack *pb.AssignmentAck, callErr error) {
	defer func() {
		if callErr == nil && ack.GetAccepted() {
			ack.BrowserDocumentProofVersion = assignment.GetBrowserDocumentProofVersion()
			ack.BrowserInteractionEvidenceVersion = assignment.GetBrowserInteractionEvidenceVersion()
			ack.BrowserAuthoredDefinition = assignment.GetBrowserAuthoredDefinition()
		}
	}()
	defer func() {
		if assignment != nil && (callErr != nil || !ack.GetAccepted()) {
			service.abortSourcePlanStage(assignment.TestId, assignment.ExecutionGeneration, assignment.RunSupervisionToken)
		}
	}()
	defer func() {
		if callErr != nil || !ack.GetAccepted() {
			return
		}
		service.mu.RLock()
		execution := service.executions[assignment.GetTestId()][assignment.GetGroupName()]
		service.mu.RUnlock()
		if execution != nil && execution.engine != nil {
			ack.JavaVm = javaVMOutcome(execution.engine.JavaVMPlacements())
			ack.ScriptSourcedRedactionDroppedGroups = execution.engine.ScriptSourcedRedactionDroppedGroups()
		}
	}()
	defer func() {
		if ack != nil && !ack.Accepted && assignment.GetRuntimeResourceClaim() != nil {
			ack.RuntimeResourceAdmission = runtimeResourceAdmission(assignment.RuntimeResourceClaim, nil)
		}
		if callErr == nil && ack.GetAccepted() && assignment.GetRuntimeResourceClaim() != nil {
			service.mu.RLock()
			current := service.assignments[assignment.GetTestId()]
			ack.RuntimeResourceAdmission = runtimeResourceAdmission(current.groupRuntimeResourceClaims[assignment.GetGroupName()], current.groupRuntimeResources[assignment.GetGroupName()])
			service.mu.RUnlock()
			if !ValidRuntimeResourceAdmission(assignment.RuntimeResourceClaim, ack.RuntimeResourceAdmission) {
				ack = nil
				callErr = status.Error(codes.Aborted, "runtime_resource_reservation_unavailable")
				return
			}
		}
		if callErr == nil && ack.GetAccepted() && assignment.GetJavaHost() != nil {
			service.mu.RLock()
			execution := service.executions[assignment.GetTestId()][assignment.GetGroupName()]
			service.mu.RUnlock()
			if execution == nil || execution.engine == nil {
				ack = nil
				callErr = status.Error(codes.Aborted, "java_host_reservation_unavailable")
				return
			}
			placements := execution.engine.JavaBrokerPlacements()
			caps := service.javaHostCapabilities()
			if len(placements) != 1 || caps == nil {
				ack = nil
				callErr = status.Error(codes.Aborted, "java_host_reservation_unavailable")
				return
			}
			ack.JavaHost = &pb.JavaHostPlacement{Selection: proto.Clone(assignment.GetJavaHost()).(*pb.JavaHostSelection), ReservationId: placements[0].ReservationID, Mode: caps.Mode, Containment: caps.Containment, MaxHosts: caps.MaxHosts, MaxVusers: caps.MaxVusers}
		}
	}()

	validated, err := validateWorkAssignment(assignment, service.scriptCache.maxBytes(), TransportSecurityFromEnv().AllowsSecretDelivery())
	if err != nil {
		return nil, err
	}
	if service.runSupervisionRequired && !validRunSupervisionToken(assignment.GetRunSupervisionToken()) {
		return nil, status.Errorf(codes.FailedPrecondition, "run_supervision_token must contain exactly %d non-zero bytes", RunSupervisionTokenSize)
	}
	if len(assignment.GetRunSupervisionToken()) > 0 && !validRunSupervisionToken(assignment.GetRunSupervisionToken()) {
		return nil, status.Errorf(codes.InvalidArgument, "run_supervision_token must contain exactly %d non-zero bytes", RunSupervisionTokenSize)
	}
	if target := assignment.GetArchiveSourceTarget(); target != "" && (!validArchiveSourceTarget(target) || !validRunSupervisionToken(assignment.GetRunSupervisionToken())) {
		return nil, status.Error(codes.InvalidArgument, "invalid archive source target or missing supervision token")
	}
	if err := validateAdoptionGrace(assignment); err != nil {
		return nil, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
	}
	if validated.rejectionMessage != "" {
		service.mu.RLock()
		available := service.availableCapacityLocked()
		service.mu.RUnlock()
		return &pb.AssignmentAck{Accepted: false, ErrorMessage: validated.rejectionMessage, AvailableCapacity: available}, nil
	}

	// Retention cleanup is filesystem work and must happen before, never under,
	// the coordinator compatibility lock.
	service.sweepArchivedRecords(time.Now())
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, status.FromContextError(err).Err()
			}
		}
		javaCapacity := service.assignmentJavaVuserCapacityObservation(validated)
		service.mu.Lock()
		decision := service.lifecycleCoordinator.reserveStageLocked(service, validated, javaCapacity)
		service.mu.Unlock()
		if decision.err != nil {
			return nil, decision.err
		}
		switch decision.kind {
		case assignmentStageAccepted:
			return &pb.AssignmentAck{Accepted: true, AvailableCapacity: decision.availableCapacity}, nil
		case assignmentStageRejected:
			return &pb.AssignmentAck{Accepted: false, ErrorMessage: decision.errorMessage, AvailableCapacity: decision.availableCapacity}, nil
		case assignmentStageWait:
			if ctx == nil {
				<-decision.wait
				continue
			}
			select {
			case <-decision.wait:
				continue
			case <-ctx.Done():
				return nil, status.FromContextError(ctx.Err()).Err()
			}
		case assignmentStagePrepare:
		default:
			return nil, status.Error(codes.Internal, "assignment coordinator returned an invalid staging decision")
		}

		plan := decision.plan
		prepared, prepareErr := service.prepareAssignmentStage(ctx, plan)
		if prepareErr != nil {
			service.mu.Lock()
			service.lifecycleCoordinator.rollbackStageLocked(assignment.GetTestId(), plan.token)
			available := service.availableCapacityLocked()
			service.mu.Unlock()
			if preflightErr, ok := prepareErr.(*assignmentRuntimePreflightError); ok {
				return nil, status.Error(codes.FailedPrecondition, preflightErr.Error())
			}
			switch status.Code(prepareErr) {
			case codes.Canceled, codes.DeadlineExceeded:
				return nil, prepareErr
			}
			return &pb.AssignmentAck{Accepted: false, ErrorMessage: prepareErr.Error(), AvailableCapacity: available}, nil
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				service.cleanupPreparedAssignmentStage(plan, prepared)
				service.mu.Lock()
				service.lifecycleCoordinator.rollbackStageLocked(assignment.GetTestId(), plan.token)
				service.mu.Unlock()
				return nil, status.FromContextError(err).Err()
			}
		}

		service.metricsBroker.lockPublication()
		service.mu.Lock()
		batch, available, commitErr := service.lifecycleCoordinator.commitStageLocked(service, plan, prepared)
		service.mu.Unlock()
		if batch != nil {
			service.publishLifecycleTransitionLocked(batch)
		}
		service.metricsBroker.unlockPublication()
		if commitErr != nil {
			service.cleanupPreparedAssignmentStage(plan, prepared)
			service.mu.Lock()
			service.lifecycleCoordinator.rollbackStageLocked(assignment.GetTestId(), plan.token)
			service.mu.Unlock()
			return nil, commitErr
		}
		return &pb.AssignmentAck{Accepted: true, AvailableCapacity: available}, nil
	}
}

func (service *Service) waitForPendingStage(ctx context.Context, testID string) error {
	for {
		service.mu.RLock()
		pending := service.lifecycleCoordinator.pendingStages[testID]
		var done <-chan struct{}
		if pending != nil {
			done = pending.done
		}
		service.mu.RUnlock()
		if done == nil {
			return nil
		}
		if ctx == nil {
			<-done
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
}

func (service *Service) waitForAllPendingStages(ctx context.Context) error {
	for {
		service.mu.RLock()
		waiters := make([]<-chan struct{}, 0, len(service.lifecycleCoordinator.pendingStages))
		for _, pending := range service.lifecycleCoordinator.pendingStages {
			if pending != nil {
				waiters = append(waiters, pending.done)
			}
		}
		service.mu.RUnlock()
		if len(waiters) == 0 {
			return nil
		}
		for _, done := range waiters {
			if ctx == nil {
				<-done
				continue
			}
			select {
			case <-done:
			case <-ctx.Done():
				return status.FromContextError(ctx.Err()).Err()
			}
		}
	}
}

func (coordinator *assignmentLifecycleCoordinator) reserveStageLocked(service *Service, validated validatedWorkAssignment, capacityObservations ...javaVuserCapacityObservation) assignmentStageDecision {
	request := validated.request
	var javaCapacity javaVuserCapacityObservation
	if len(capacityObservations) > 0 {
		javaCapacity = capacityObservations[0]
	}
	available := service.availableCapacityLocked()
	if err := service.validateMutationGenerationLocked(request.GetExecutionGeneration()); err != nil {
		return assignmentStageDecision{err: err, availableCapacity: available}
	}
	if err := service.validatePodCapacityAssignmentLocked(request.GetTestId(), request.GetGroupName(), javaHostPreparedVUsers(request)); err != nil {
		return rejectedAssignmentStage(err.Error(), available)
	}
	if request.GetExecutionGeneration() == 0 && service.executionEpochManager.runSupervisionRestartFenceInherited {
		return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, runSupervisionRestartFenceMessage), availableCapacity: available}
	}
	if request.GetExecutionGeneration() > 0 && strings.TrimSpace(request.GetExpectedScriptHash()) == "" {
		return assignmentStageDecision{err: status.Error(codes.InvalidArgument, "expected_script_hash is required for fenced assignments"), availableCapacity: available}
	}
	if service.draining {
		return rejectedAssignmentStage("generator is draining", available)
	}
	if service.archiveManager.deletingTest(request.GetTestId()) {
		return rejectedAssignmentStage("test id archive is being retired", available)
	}
	if _, stopping := coordinator.stoppingTests[request.GetTestId()]; stopping {
		return rejectedAssignmentStage("test id is stopping", available)
	}
	if control := coordinator.pendingControls[request.GetTestId()]; control != nil {
		return assignmentStageDecision{kind: assignmentStageWait, wait: control.done, availableCapacity: available}
	}
	if pending := coordinator.pendingStages[request.GetTestId()]; pending != nil {
		return assignmentStageDecision{kind: assignmentStageWait, wait: pending.done, availableCapacity: available}
	}

	current, currentExists := service.assignments[request.GetTestId()]
	if currentExists && SourcePlanDigest(current.sourcePlan) != SourcePlanDigest(request.SourcePlan) {
		return rejectedAssignmentStage("source-plan manifest changed", available)
	}
	if current.committed && current.sourcePlan != nil {
		if _, exists := current.groups[request.GroupName]; !exists {
			return rejectedAssignmentStage("source-plan membership is sealed", available)
		}
	}
	if !currentExists && service.archiveManager.retainedTest(request.GetTestId()) {
		return rejectedAssignmentStage("test id already has a retained completed archive", available)
	}
	if currentExists {
		if current.archiveSourceTarget != request.GetArchiveSourceTarget() {
			return rejectedAssignmentStage("all groups in a test must use the same archive source target", available)
		}
		if dsl.CanonicalTerminationMode(current.terminationMode) != dsl.CanonicalTerminationMode(request.GetTerminationMode()) || (current.terminationMode == "iterations" && current.committed) {
			return rejectedAssignmentStage("iteration runs cannot admit late groups or mixed termination modes", available)
		}
		if current.executionGeneration != request.GetExecutionGeneration() {
			return assignmentStageDecision{err: status.Errorf(codes.FailedPrecondition, "test belongs to execution generation %d", current.executionGeneration), availableCapacity: available}
		}
		if current.requireTestExecutionLease != request.GetRequireTestExecutionLease() {
			return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, "all groups in a test must use the same assignment lease policy"), availableCapacity: available}
		}
		if !sameRunSupervisionTokenHash(current.runSupervisionTokenHash, runSupervisionTokenHash(request.GetRunSupervisionToken())) {
			return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, "all groups in a test must use the same run supervision token"), availableCapacity: available}
		}
		if current.adoptionGrace != service.effectiveAdoptionGrace(request) {
			return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, "all groups in a test must use the same adoption grace"), availableCapacity: available}
		}
		if existing, groupExists := current.groups[request.GetGroupName()]; groupExists {
			existingFingerprint, fingerprintExists := current.groupAssignments[request.GetGroupName()]
			existingSecretBundleID := current.groupSecretBundleIDs[request.GetGroupName()]
			if existing == request.GetVuserCount() && fingerprintExists && sameSHA256Digest(existingFingerprint, validated.fingerprint) && existingSecretBundleID == request.GetSecretBundleId() {
				return assignmentStageDecision{kind: assignmentStageAccepted, availableCapacity: available}
			}
			return rejectedAssignmentStage("group is already assigned; use AdjustVUsers to resize it", available)
		}
	}

	if err := coordinator.assignmentObjectAdmissionErrorLocked(service, validated); err != nil {
		return assignmentStageDecision{err: status.Error(codes.ResourceExhausted, err.Error()), availableCapacity: available}
	}
	if len(request.GetScriptContent()) > 0 {
		if err := verifyExpectedScriptHash(request.GetExpectedScriptHash(), request.GetScriptContent()); err != nil {
			return rejectedAssignmentStage(err.Error(), available)
		}
		if err := service.cacheScriptLocked(request.GetScriptId(), request.GetScriptContent(), request.GetExpectedScriptHash()); err != nil {
			return rejectedAssignmentStage("cache inline script: "+err.Error(), available)
		}
	}
	lookupHash := strings.TrimSpace(request.GetExpectedScriptHash())
	if lookupHash == "" && len(request.GetScriptContent()) > 0 {
		lookupHash = scriptContentHash(request.GetScriptContent())
	}
	resolvedScriptID, cached, ok := service.touchScriptVersionLocked(request.GetScriptId(), lookupHash)
	if !ok {
		return rejectedAssignmentStage("script is not cached and no inline script content was provided", available)
	}
	if err := verifyExpectedScriptHash(request.GetExpectedScriptHash(), cached.content); err != nil {
		return rejectedAssignmentStage(err.Error(), available)
	}
	persistentJavaDemand := int64(0)
	sharedJavaDemand := int64(0)
	sharedJava := false
	if request.GetJavaHost() == nil && cached.requiresPhaseLifecycle {
		if strings.EqualFold(strings.TrimSpace(validated.initStrategy), "at_once") {
			return rejectedAssignmentStage("init_strategy at_once is incompatible with persistent java_vuser lifecycle; use at_runtime", available)
		}
		if service.legacyJavaRuntimeOccupiedLocked() {
			return rejectedAssignmentStage("persistent java_vuser lifecycle cannot share generator process slots with an active legacy full_lifecycle assignment", available)
		}
		// A shared-eligible script on a runner that hosts shared JVMs charges
		// the runner's live shared envelope. Otherwise (or if the runner later
		// refuses the claim) the engine's dedicated capacity check applies.
		if shared, ok := javaCapacity.sharedCapacity(); ok && cached.javaVuserCapacity.SharedJVM() && request.GetVuserCount() > 0 {
			sharedJava, sharedJavaDemand = true, int64(request.GetVuserCount())
			pending := coordinator.pendingSharedJavaVusersLocked()
			if left := sharedJVMAvailable(shared, service.activeSharedJavaVusersLocked()+pending, pending); sharedJavaDemand > left {
				return rejectedAssignmentStage(fmt.Sprintf("insufficient java_vuser shared JVM capacity: %d available", left), available)
			}
		} else {
			persistentJavaDemand = cached.javaVuserCapacity.Demand(int(request.GetVuserCount()))
		}
		if maxVUsers, ok := javaCapacity.persistentMaxVUsers(); ok && !sharedJava {
			projected := service.activePersistentJavaVusersLocked() +
				coordinator.pendingPersistentJavaVusersLocked() +
				persistentJavaDemand
			if projected > maxVUsers {
				return rejectedAssignmentStage(fmt.Sprintf("insufficient java_vuser runtime capacity: maximum %d", maxVUsers), available)
			}
		}
	} else if request.GetJavaHost() == nil && strings.EqualFold(cached.protocol, "java_vuser") &&
		service.persistentJavaRuntimeOccupiedLocked() {
		return rejectedAssignmentStage("legacy java_vuser full_lifecycle cannot share generator process slots with an active persistent lifecycle assignment", available)
	}
	// Persistent Java capacity is accounted above from the unlocked
	// observation. Legacy full_lifecycle actions still time-share process slots
	// and have no pinned placement demand. Other protocol capability providers
	// retain their existing admission path.
	if !strings.EqualFold(cached.protocol, "java_vuser") {
		if instance, getErr := protocol.Get(cached.protocol); getErr == nil {
			if capabilities, supported, capabilityErr := protocol.ReadRuntimeCapabilities(instance); capabilityErr != nil {
				return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, capabilityErr.Error()), availableCapacity: available}
			} else if supported && capabilities.MaxVUsers > 0 {
				projected := int64(request.GetVuserCount()) + service.activeProtocolVUsersLocked(cached.protocol) + coordinator.pendingProtocolVUsersLocked(cached.protocol)
				if projected > capabilities.MaxVUsers {
					return rejectedAssignmentStage(fmt.Sprintf("insufficient %s runtime capacity: maximum %d", cached.protocol, capabilities.MaxVUsers), available)
				}
			}
		}
	}
	additional := int64(javaHostPreparedVUsers(request))
	if request.SourcePlan != nil {
		additional = sourcePlanUsers(request.SourcePlan)
		if currentExists {
			additional = 0
		}
	}
	if service.capacityVUsers64Locked()+coordinator.pendingVUsersLocked()+additional > int64(service.maxVUsers) {
		return rejectedAssignmentStage("insufficient generator capacity", available)
	}

	lateCommittedGroup := current.committed && service.executionEnabled
	staged, lifecycleErr := coordinator.stage(current, lateCommittedGroup)
	if lifecycleErr != nil {
		return assignmentStageDecision{err: status.Error(codes.FailedPrecondition, lifecycleErr.Error()), availableCapacity: available}
	}
	executionDuration := validated.targetDuration
	executionDurationOffset := validated.requestedDurationOffset
	existingDuration := assignedTestDuration(current)
	nextDuration := current.duration
	nextDurationSeconds := current.durationSeconds
	if lateCommittedGroup {
		if executionDuration <= 0 {
			executionDuration = existingDuration
		}
		if existingDuration > 0 && executionDuration > existingDuration {
			return rejectedAssignmentStage("late group remaining duration exceeds the test target duration", available)
		}
		if validated.requestedDurationOffset > 0 {
			if existingDuration > 0 && validated.logicalTargetDuration != existingDuration {
				return rejectedAssignmentStage("late group duration offset does not align with the test target duration", available)
			}
		} else if existingDuration > executionDuration {
			executionDurationOffset = existingDuration - executionDuration
		}
	} else if existingDuration == 0 && validated.logicalTargetDuration > 0 {
		nextDuration = validated.logicalTargetDuration
		nextDurationSeconds = compatibilityDurationSeconds(validated.logicalTargetDuration)
	} else if validated.logicalTargetDuration > 0 && existingDuration != validated.logicalTargetDuration {
		return rejectedAssignmentStage("all groups in a test must use the same target duration", available)
	}

	var runtimeResources assignmentRuntimeResources
	if cached.protocol == "eventhubs" || request.RuntimeResourceClaim != nil {
		var resourceErr error
		runtimeResources, resourceErr = reserveAssignmentRuntimeResourcesLocked(cached.content, validated.initStrategy, request)
		if resourceErr != nil {
			return rejectedAssignmentStage(resourceErr.Error(), available)
		}
	}
	coordinator.nextStagePlanToken++
	if coordinator.nextStagePlanToken == 0 {
		coordinator.nextStagePlanToken++
	}
	token := coordinator.nextStagePlanToken
	pending := &pendingAssignmentStage{
		runtimeResources: runtimeResources, token: token,
		testID:                  request.GetTestId(),
		groupName:               request.GetGroupName(),
		executionGeneration:     request.GetExecutionGeneration(),
		scriptID:                resolvedScriptID,
		protocol:                cached.protocol,
		vusers:                  int32(additional),
		persistentJavaLifecycle: request.GetJavaHost() == nil && cached.requiresPhaseLifecycle,
		legacyJavaLifecycle:     request.GetJavaHost() == nil && strings.EqualFold(cached.protocol, "java_vuser") && !cached.requiresPhaseLifecycle,
		persistentJavaDemand:    persistentJavaDemand,
		sharedJavaDemand:        sharedJavaDemand,
		done:                    make(chan struct{}),
	}
	coordinator.pendingStages[request.GetTestId()] = pending
	return assignmentStageDecision{
		kind: assignmentStagePrepare,
		plan: &assignmentStagePlan{
			runtimeResources: runtimeResources, token: token,
			validated:               validated,
			hadCurrent:              currentExists,
			currentGuard:            assignmentControlFingerprint(current, currentExists),
			executionEnabled:        service.executionEnabled,
			scriptID:                resolvedScriptID,
			scriptContent:           append([]byte(nil), cached.content...),
			protocol:                cached.protocol,
			persistentJavaLifecycle: request.GetJavaHost() == nil && cached.requiresPhaseLifecycle,
			legacyJavaLifecycle:     request.GetJavaHost() == nil && strings.EqualFold(cached.protocol, "java_vuser") && !cached.requiresPhaseLifecycle,
			persistentJavaDemand:    persistentJavaDemand,
			sharedJava:              sharedJava,
			executionDuration:       executionDuration,
			durationOffset:          executionDurationOffset,
			nextDuration:            nextDuration,
			nextDurationSeconds:     nextDurationSeconds,
			nextLifecycle:           staged.lifecycle,
			nextCommitted:           staged.committed,
			startPaused:             current.paused || request.GetStartPaused(),
			needsArchive:            service.executionEnabled || nextDuration > 0,
		},
		availableCapacity: available,
	}
}

func rejectedAssignmentStage(message string, available int32) assignmentStageDecision {
	return assignmentStageDecision{kind: assignmentStageRejected, errorMessage: message, availableCapacity: available}
}

func (coordinator *assignmentLifecycleCoordinator) assignmentObjectAdmissionErrorLocked(service *Service, validated validatedWorkAssignment) error {
	request := validated.request
	_, testExists := service.assignments[request.GetTestId()]
	testCount := len(service.assignments)
	groupCount := 0
	executionCount := 0
	for _, assigned := range service.assignments {
		groupCount += len(assigned.groups)
	}
	for _, groups := range service.executions {
		executionCount += len(groups)
	}
	for testID := range coordinator.pendingStages {
		if _, active := service.assignments[testID]; !active {
			testCount++
		}
		groupCount++
		if service.executionEnabled {
			executionCount++
		}
	}
	if !testExists && testCount >= service.maxAssignedTests {
		return fmt.Errorf("generator active test limit exceeded (%d)", service.maxAssignedTests)
	}
	if groupCount >= service.maxAssignedGroups {
		return fmt.Errorf("generator active group limit exceeded (%d)", service.maxAssignedGroups)
	}
	if service.executionEnabled {
		if executionCount >= service.maxExecutions {
			return fmt.Errorf("generator active execution limit exceeded (%d)", service.maxExecutions)
		}
		return service.archiveManager.writerAdmissionError(request.GetTestId())
	}
	effectiveDuration := validated.targetDuration
	if existing, ok := service.assignments[request.GetTestId()]; ok && assignedTestDuration(existing) > effectiveDuration {
		effectiveDuration = assignedTestDuration(existing)
	}
	if effectiveDuration > 0 {
		return service.archiveManager.writerAdmissionError(request.GetTestId())
	}
	return nil
}

func (coordinator *assignmentLifecycleCoordinator) pendingVUsersLocked() int64 {
	var total int64
	for _, pending := range coordinator.pendingStages {
		if pending != nil {
			total += int64(pending.vusers)
		}
	}
	return total
}

func (coordinator *assignmentLifecycleCoordinator) pendingProtocolVUsersLocked(protocolName string) int64 {
	var total int64
	for _, pending := range coordinator.pendingStages {
		if pending != nil && strings.EqualFold(pending.protocol, protocolName) {
			total += int64(pending.vusers)
		}
	}
	return total
}

func (coordinator *assignmentLifecycleCoordinator) commitStageLocked(service *Service, plan *assignmentStagePlan, prepared *preparedAssignmentStage) (*pb.MetricsBatch, int32, error) {
	if plan == nil || plan.validated.request == nil {
		return nil, service.availableCapacityLocked(), status.Error(codes.Internal, "assignment stage plan is unavailable")
	}
	request := plan.validated.request
	pending := coordinator.pendingStages[request.GetTestId()]
	if pending == nil || pending.token != plan.token {
		return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "assignment stage reservation is no longer current")
	}
	if err := service.validateMutationGenerationLocked(request.GetExecutionGeneration()); err != nil {
		return nil, service.availableCapacityLocked(), err
	}
	if service.draining {
		return nil, service.availableCapacityLocked(), status.Error(codes.Unavailable, "generator is draining")
	}
	if err := service.validatePodCapacityAssignmentLocked(request.GetTestId(), request.GetGroupName(), javaHostPreparedVUsers(request)); err != nil {
		return nil, service.availableCapacityLocked(), status.Error(codes.ResourceExhausted, err.Error())
	}
	if request.RuntimeResourceClaim != nil && !ValidRuntimeResourceAdmission(request.RuntimeResourceClaim, runtimeResourceAdmission(request.RuntimeResourceClaim, plan.runtimeResources.reservation)) {
		return nil, service.availableCapacityLocked(), status.Error(codes.FailedPrecondition, "runtime resource reservation changed")
	}
	current, currentExists := service.assignments[request.GetTestId()]
	if currentExists && SourcePlanDigest(current.sourcePlan) != SourcePlanDigest(request.SourcePlan) {
		return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "source-plan manifest changed")
	}
	if current.committed && current.sourcePlan != nil {
		if _, exists := current.groups[request.GroupName]; !exists {
			return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "source-plan membership is sealed")
		}
	}
	if currentExists != plan.hadCurrent || !sameSHA256Digest(assignmentControlFingerprint(current, currentExists), plan.currentGuard) {
		return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "test assignment changed while execution was prepared")
	}
	if service.capacityVUsers64Locked()+coordinator.pendingVUsersLocked() > int64(service.maxVUsers) {
		return nil, service.availableCapacityLocked(), status.Error(codes.ResourceExhausted, "insufficient generator capacity")
	}
	if strings.EqualFold(plan.protocol, "java_vuser") {
		if plan.persistentJavaLifecycle && service.legacyJavaRuntimeOccupiedLocked() {
			return nil, service.availableCapacityLocked(), status.Error(codes.ResourceExhausted, "persistent java_vuser lifecycle cannot share generator process slots with an active legacy full_lifecycle assignment")
		}
		if plan.legacyJavaLifecycle && service.persistentJavaRuntimeOccupiedLocked() {
			return nil, service.availableCapacityLocked(), status.Error(codes.ResourceExhausted, "legacy java_vuser full_lifecycle cannot share generator process slots with an active persistent lifecycle assignment")
		}
	}
	if plan.persistentJavaLifecycle {
		if prepared == nil {
			return nil, service.availableCapacityLocked(), status.Error(codes.Internal, "prepared Java runtime capacity is unavailable")
		}
		if maxVUsers, ok := prepared.javaCapacity.persistentMaxVUsers(); ok {
			occupied := service.activePersistentJavaVusersLocked() + coordinator.pendingPersistentJavaVusersLocked() + prepared.sharedFallbackDemand
			if occupied > maxVUsers {
				return nil, service.availableCapacityLocked(), status.Errorf(codes.ResourceExhausted, "insufficient java_vuser runtime capacity: maximum %d", maxVUsers)
			}
		} else if plan.executionEnabled {
			return nil, service.availableCapacityLocked(), status.Error(codes.FailedPrecondition, prepared.javaCapacity.persistentRuntimeError().Error())
		}
	}
	if !strings.EqualFold(plan.protocol, "java_vuser") {
		if instance, getErr := protocol.Get(plan.protocol); getErr == nil {
			if capabilities, supported, capabilityErr := protocol.ReadRuntimeCapabilities(instance); capabilityErr != nil {
				return nil, service.availableCapacityLocked(), status.Error(codes.FailedPrecondition, capabilityErr.Error())
			} else if supported && capabilities.MaxVUsers > 0 {
				occupied := service.activeProtocolVUsersLocked(plan.protocol) + coordinator.pendingProtocolVUsersLocked(plan.protocol)
				if occupied > capabilities.MaxVUsers {
					return nil, service.availableCapacityLocked(), status.Errorf(codes.ResourceExhausted, "insufficient %s runtime capacity: maximum %d", plan.protocol, capabilities.MaxVUsers)
				}
			}
		}
	}
	if plan.executionEnabled && (prepared == nil || prepared.execution == nil) {
		return nil, service.availableCapacityLocked(), status.Error(codes.Internal, "prepared execution is unavailable")
	}
	if current.groups != nil {
		if _, exists := current.groups[request.GetGroupName()]; exists {
			return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "assignment group changed while execution was prepared")
		}
	}

	next := cloneAssignmentForStage(current)
	if request.SourcePlan != nil {
		next.sourcePlan = cloneSourcePlan(request.SourcePlan)
	}
	next.testID = request.GetTestId()
	next.archiveSourceTarget = request.GetArchiveSourceTarget()
	next.terminationMode = request.GetTerminationMode()
	next.lifecycle = plan.nextLifecycle
	next.executionGeneration = request.GetExecutionGeneration()
	next.requireTestExecutionLease = request.GetRequireTestExecutionLease()
	if len(request.GetRunSupervisionToken()) > 0 {
		next.runSupervisionTokenHash = runSupervisionTokenHash(request.GetRunSupervisionToken())
	}
	next.adoptionGrace = service.effectiveAdoptionGrace(request)
	next.committed = plan.nextCommitted
	next.paused = plan.startPaused
	next.duration = plan.nextDuration
	next.durationSeconds = plan.nextDurationSeconds
	next.groups[request.GetGroupName()] += request.GetVuserCount()
	if next.stagedGroups == nil {
		next.stagedGroups = make(map[string]bool)
	}
	next.stagedGroups[request.GetGroupName()] = true
	if plan.executionEnabled {
		// Configured assignment capacity is not live load. The execution engine
		// publishes authoritative zero/ramping counts after commit; seeding this
		// gauge with the target makes unstarted peer groups appear fully active.
		next.activeGroups[request.GetGroupName()] = 0
	} else {
		// Preserve the legacy capacity-only service contract when no execution
		// engine exists to publish live gauges.
		next.activeGroups[request.GetGroupName()] += request.GetVuserCount()
	}
	if len(next.groupAssignments) == 0 {
		next.prepareOnly = request.GetPrepareOnly()
		if claim := service.podCapacityClaims[request.GetTestId()]; claim != nil && next.prepareOnly {
			next.preparationCapacityClaim = proto.Clone(claim).(*pb.PodCapacityClaim)
		}
	} else {
		next.prepareOnly = next.prepareOnly && request.GetPrepareOnly()
	}
	if plan.runtimeResources.managed {
		next.groupRuntimeResourcePeaks[request.GroupName] = plan.runtimeResources.peak
		if request.RuntimeResourceClaim != nil {
			next.groupRuntimeResourceClaims[request.GroupName] = CloneRuntimeResourceClaim(request.RuntimeResourceClaim)
		}
		if plan.runtimeResources.reservation != nil {
			next.groupRuntimeResources[request.GroupName] = plan.runtimeResources.reservation
		}
	}
	next.groupAssignments[request.GetGroupName()] = plan.validated.fingerprint
	next.groupSecretBundleIDs[request.GetGroupName()] = request.GetSecretBundleId()
	stagedScriptID := plan.scriptID
	if stagedScriptID == "" {
		stagedScriptID = request.GetScriptId()
	}
	next.groupScripts[request.GetGroupName()] = stagedScriptID
	if request.GetJavaHost() != nil {
		next.groupJavaHosts[request.GetGroupName()] = request.GetJavaHost().PolicySha256
		next.groupJavaHostPrepared[request.GetGroupName()] = request.GetJavaHost().PreparedVusers
	}
	if plan.sharedJava && (prepared == nil || !prepared.sharedFallback) {
		next.groupSharedJVM[request.GetGroupName()] = true
		next.groupSharedJVMVUsers[request.GetGroupName()] = request.GetVuserCount()
	} else {
		delete(next.groupSharedJVM, request.GetGroupName())
		delete(next.groupSharedJVMVUsers, request.GetGroupName())
	}
	next.vuserCount += request.GetVuserCount()

	if plan.executionEnabled {
		if service.executions[request.GetTestId()] == nil {
			service.executions[request.GetTestId()] = make(map[string]*groupExecution)
		}
		if service.executions[request.GetTestId()][request.GetGroupName()] != nil {
			return nil, service.availableCapacityLocked(), status.Error(codes.Aborted, "prepared execution group is no longer current")
		}
		service.executions[request.GetTestId()][request.GetGroupName()] = prepared.execution
	}
	service.assignments[request.GetTestId()] = next
	pending.runtimeResources.reservation = nil
	coordinator.finishPendingStageLocked(request.GetTestId(), plan.token)
	if prepared != nil && prepared.writer != nil {
		prepared.writer.bindExecution(request.GetExecutionGeneration(), request.GetGroupName(), ArchiveSourceIdentity(request.GetTestId(), request.GetRunSupervisionToken(), request.GetArchiveSourceTarget()))
		prepared.writer.bindBrowserDocumentCapture(prepared.browserDocumentCaptureRequested)
		prepared.writer.bindBrowserDocumentProofVersion(assignedBrowserDocumentProofVersion(request))
	}
	coordinator.scheduleStageExpiryLocked(service, request.GetTestId())
	return service.metricsBatchLocked(request.GetTestId()), service.availableCapacityLocked(), nil
}

func (coordinator *assignmentLifecycleCoordinator) rollbackStageLocked(testID string, token uint64) bool {
	return coordinator.finishPendingStageLocked(testID, token)
}

func (coordinator *assignmentLifecycleCoordinator) finishPendingStageLocked(testID string, token uint64) bool {
	pending := coordinator.pendingStages[testID]
	if pending == nil || pending.token != token {
		return false
	}
	if pending.runtimeResources.reservation != nil {
		pending.runtimeResources.reservation.Release()
		pending.runtimeResources.reservation = nil
	}
	delete(coordinator.pendingStages, testID)
	close(pending.done)
	return true
}

func (coordinator *assignmentLifecycleCoordinator) configureStageTTL(ttl time.Duration) {
	if coordinator != nil && ttl > 0 {
		coordinator.stageTTL = ttl
	}
}

func (coordinator *assignmentLifecycleCoordinator) stageTTLValue() time.Duration {
	if coordinator == nil || coordinator.stageTTL <= 0 {
		return defaultAssignmentStageTTL
	}
	return coordinator.stageTTL
}

func (coordinator *assignmentLifecycleCoordinator) scheduleStageExpiryLocked(service *Service, testID string) {
	if coordinator == nil || strings.TrimSpace(testID) == "" || coordinator.stageTTL <= 0 || !service.hasStagedExecutionLocked(testID) {
		return
	}
	coordinator.stopStageTimerLocked(testID)
	coordinator.nextStageTimerToken++
	if coordinator.nextStageTimerToken == 0 {
		coordinator.nextStageTimerToken++
	}
	token := coordinator.nextStageTimerToken
	coordinator.stageTokens[testID] = token
	if coordinator.stageExpiresAt == nil {
		coordinator.stageExpiresAt = make(map[string]time.Time)
	}
	coordinator.stageExpiresAt[testID] = time.Now().Add(coordinator.stageTTL)
	coordinator.stageTimers[testID] = time.AfterFunc(coordinator.stageTTL, func() {
		service.expireStagedAssignment(testID, token)
	})
}

func (coordinator *assignmentLifecycleCoordinator) stopStageTimerLocked(testID string) {
	if coordinator == nil {
		return
	}
	delete(coordinator.stageTokens, testID)
	delete(coordinator.stageExpiresAt, testID)
	timer := coordinator.stageTimers[testID]
	delete(coordinator.stageTimers, testID)
	if timer != nil {
		timer.Stop()
	}
}

func (coordinator *assignmentLifecycleCoordinator) claimStageExpiryLocked(service *Service, testID string, token uint64) bool {
	if coordinator == nil || coordinator.stageTokens[testID] != token || !service.hasStagedExecutionLocked(testID) {
		return false
	}
	if coordinator.pendingStages[testID] != nil {
		// Another group of this test is still preparing (shared JVMs or a Java
		// host can take minutes inside its AssignWork). Its completion re-arms
		// the timer; until then keep one armed rather than expire the run.
		coordinator.scheduleStageExpiryLocked(service, testID)
		return false
	}
	coordinator.stopStageTimerLocked(testID)
	return true
}

func cloneAssignmentForStage(current assignedTest) assignedTest {
	next := current
	next.groupRuntimeResourceClaims = CloneRuntimeResourceClaims(current.groupRuntimeResourceClaims)
	if next.groupRuntimeResourceClaims == nil {
		next.groupRuntimeResourceClaims = map[string]*pb.RuntimeResourceClaim{}
	}
	next.groupRuntimeResourcePeaks = cloneStringInt32Map(current.groupRuntimeResourcePeaks)
	if next.groupRuntimeResourcePeaks == nil {
		next.groupRuntimeResourcePeaks = map[string]int32{}
	}
	next.groupRuntimeResources = make(map[string]protocol.RuntimeResourceReservation, len(current.groupRuntimeResources))
	for name, reservation := range current.groupRuntimeResources {
		next.groupRuntimeResources[name] = reservation
	}
	next.groups = cloneStringInt32Map(current.groups)
	next.activeGroups = cloneStringInt32Map(current.activeGroups)
	next.stagedGroups = make(map[string]bool, len(current.stagedGroups))
	for name, staged := range current.stagedGroups {
		next.stagedGroups[name] = staged
	}
	next.groupAssignments = cloneStringFingerprintMap(current.groupAssignments)
	next.groupSecretBundleIDs = cloneStringMap(current.groupSecretBundleIDs)
	next.groupScripts = cloneStringMap(current.groupScripts)
	next.groupJavaHostPrepared = cloneStringInt32Map(current.groupJavaHostPrepared)
	if next.groupJavaHostPrepared == nil {
		next.groupJavaHostPrepared = map[string]int32{}
	}
	next.groupJavaHosts = cloneStringMap(current.groupJavaHosts)
	if next.groupJavaHosts == nil {
		next.groupJavaHosts = make(map[string]string)
	}
	next.groupSharedJVM = make(map[string]bool, len(current.groupSharedJVM))
	for name, shared := range current.groupSharedJVM {
		next.groupSharedJVM[name] = shared
	}
	next.groupSharedJVMVUsers = cloneStringInt32Map(current.groupSharedJVMVUsers)
	if next.groupSharedJVMVUsers == nil {
		next.groupSharedJVMVUsers = map[string]int32{}
	}
	if next.groups == nil {
		next.groups = make(map[string]int32)
	}
	if next.activeGroups == nil {
		next.activeGroups = make(map[string]int32)
	}
	if next.groupStats == nil {
		next.groupStats = make(map[string]GeneratorStats)
	}
	if next.groupTelemetry == nil {
		next.groupTelemetry = make(map[string]MetricsTelemetry)
	}
	if next.groupTransactions == nil {
		next.groupTransactions = make(map[string][]TransactionMetric)
	}
	if next.groupAssignments == nil {
		next.groupAssignments = make(map[string][sha256.Size]byte)
	}
	if next.groupSecretBundleIDs == nil {
		next.groupSecretBundleIDs = make(map[string]string)
	}
	if next.groupScripts == nil {
		next.groupScripts = make(map[string]string)
	}
	return next
}

func cloneStringInt32Map(values map[string]int32) map[string]int32 {
	if values == nil {
		return nil
	}
	clone := make(map[string]int32, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

func cloneStringFingerprintMap(values map[string][sha256.Size]byte) map[string][sha256.Size]byte {
	if values == nil {
		return nil
	}
	clone := make(map[string][sha256.Size]byte, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

func assignmentControlFingerprint(assignment assignedTest, exists bool) [sha256.Size]byte {
	h := sha256.New()
	fingerprintWriteBool(h, exists)
	if !exists {
		return fingerprintDigest(h)
	}
	fingerprintWriteString(h, assignment.testID)
	fingerprintWriteString(h, assignment.archiveSourceTarget)
	fingerprintWriteUint64(h, uint64(assignment.lifecycle))
	fingerprintWriteUint64(h, assignment.executionGeneration)
	fingerprintWriteBool(h, assignment.requireTestExecutionLease)
	fingerprintWriteBytes(h, assignment.runSupervisionTokenHash[:])
	fingerprintWriteUint64(h, uint64(uint32(assignment.vuserCount)))
	fingerprintWriteBool(h, assignment.paused)
	fingerprintWriteBool(h, assignment.committed)
	fingerprintWriteUint64(h, uint64(assignment.duration))
	fingerprintWriteUint64(h, uint64(assignment.durationSeconds))
	names := make([]string, 0, len(assignment.groups))
	for name := range assignment.groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fingerprintWriteString(h, name)
		fingerprintWriteUint64(h, uint64(uint32(assignment.groups[name])))
		assignmentFingerprint := assignment.groupAssignments[name]
		fingerprintWriteBytes(h, assignmentFingerprint[:])
		fingerprintWriteString(h, assignment.groupSecretBundleIDs[name])
		fingerprintWriteString(h, assignment.groupScripts[name])
		peak, managed := assignment.groupRuntimeResourcePeaks[name]
		fingerprintWriteBool(h, managed)
		fingerprintWriteUint64(h, uint64(peak))
		fingerprintWriteString(h, assignment.groupJavaHosts[name])
		fingerprintWriteUint64(h, uint64(assignment.groupJavaHostPrepared[name]))
		fingerprintWriteBool(h, assignment.groupSharedJVM[name])
		fingerprintWriteUint64(h, uint64(uint32(assignment.groupSharedJVMVUsers[name])))
	}
	return fingerprintDigest(h)
}

func (service *Service) prepareAssignmentStage(ctx context.Context, plan *assignmentStagePlan) (_ *preparedAssignmentStage, err error) {
	if plan == nil || plan.validated.request == nil {
		return nil, status.Error(codes.Internal, "assignment stage plan is unavailable")
	}
	request := plan.validated.request
	// Reject before any runtime capacity provider or helper can be invoked.
	if request.GetPrepareOnly() && (request.GetJavaHost() != nil || plan.protocol == "java_vuser") {
		return nil, status.Error(codes.FailedPrecondition, "runtime cannot guarantee traffic-free preparation")
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, status.FromContextError(ctxErr).Err()
		}
	}
	prepared := &preparedAssignmentStage{}
	if request.GetJavaHost() != nil && (!plan.executionEnabled || service.javaHostRuntime == nil) {
		return nil, status.Error(codes.FailedPrecondition, "java_host_backend_unavailable")
	}
	if plan.persistentJavaLifecycle {
		// Capability providers may probe a JVM or sidecar. Preparation runs
		// outside the service coordinator lock so the probe cannot stall
		// assignments, heartbeats, or control operations.
		prepared.javaCapacity = observeJavaVuserCapacity()
	}
	defer func() {
		if err != nil {
			service.cleanupPreparedAssignmentStage(plan, prepared)
		}
	}()

	if !plan.executionEnabled {
		if !plan.needsArchive {
			return prepared, nil
		}
		testName := request.GetScriptId()
		var header struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(plan.scriptContent, &header) == nil && strings.TrimSpace(header.Name) != "" {
			testName = header.Name
		}
		writer, created, archiveErr := service.archiveManager.ensureWriter(request.GetTestId(), testName)
		if archiveErr != nil {
			return nil, archiveErr
		}
		prepared.writer = writer
		prepared.createdWriter = created
		return prepared, nil
	}

	var script dsl.Script
	if err := json.Unmarshal(plan.scriptContent, &script); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode script: %v", err)
	}
	if err := engine.RetiredBrunoRuntimeError(&script); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	prepared.browserDocumentCaptureRequested = dsl.BrowserDocumentCaptureRequested(&script)
	if len(request.GetRunCorrelationOrigins()) > 0 {
		if err := engine.ValidateRunCorrelationHeaders(&script, request.GetTestId()); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	if err := validateSourcePlanScript(request, &script); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}

	javaHost, hostErr := service.javaHostGroupOptions(request, &script, &script)
	if hostErr != nil {
		return nil, status.Error(codes.FailedPrecondition, hostErr.Error())
	}
	applyAssignmentMessageDetailBudget(&script, request)
	if javaHost != nil {
		javaHost.ScriptSHA256, err = engine.JavaPooledScriptSHA256(&script)
		if err != nil {
			return nil, err
		}
	}
	if err := http3StagingError(&script); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	var instance protocol.Protocol
	var getErr error
	if javaHost == nil {
		instance, getErr = protocol.Get(strings.ToLower(strings.TrimSpace(script.Protocol)))
	}
	if javaHost == nil && getErr == nil {
		if strings.EqualFold(script.Protocol, "java_vuser") {
			observation := prepared.javaCapacity
			if !observation.probed {
				capabilities, supported, capabilityErr := protocol.ReadRuntimeCapabilities(instance)
				observation = javaVuserCapacityObservation{
					probed:       true,
					capabilities: capabilities,
					supported:    supported,
					err:          capabilityErr,
				}
			}
			if observation.err != nil {
				return nil, status.Error(codes.FailedPrecondition, observation.err.Error())
			}
			if admissionErr := javaVuserDistributedContainmentError(observation.capabilities, observation.supported); admissionErr != nil {
				return nil, status.Error(codes.FailedPrecondition, admissionErr.Error())
			}
			prepared.javaCapacity = observation
			if requiredProtocolRuntimeFeature(&script) == "" {
				legacyAvailable, supported := legacyRuntimeAvailable(instance)
				if !supported || !legacyAvailable {
					return nil, status.Errorf(codes.FailedPrecondition, "%s legacy one-shot runtime is unavailable on this generator", script.Protocol)
				}
			} else if runtimeErr := prepared.javaCapacity.persistentRuntimeError(); runtimeErr != nil {
				return nil, status.Error(codes.FailedPrecondition, runtimeErr.Error())
			}
		} else {
			capabilities, hasCapabilities, capabilityErr := protocol.ReadRuntimeCapabilities(instance)
			if capabilityErr != nil {
				return nil, status.Error(codes.FailedPrecondition, capabilityErr.Error())
			}
			// The browser runtime's features are advertised from its instance,
			// not its capabilities (browserRuntimeFeatures).
			advertised := capabilities.Features
			if strings.EqualFold(strings.TrimSpace(script.Protocol), "browser") {
				advertised = append(append([]string(nil), advertised...), browserInstanceFeatures(instance)...)
			}
			if hasCapabilities && !capabilities.Available {
				return nil, status.Errorf(codes.FailedPrecondition, "%s runtime is unavailable on this generator", script.Protocol)
			}
			if required := requiredProtocolRuntimeFeature(&script); required != "" && !protocol.RuntimeFeaturesSatisfy(advertised, required) {
				return nil, status.Errorf(codes.FailedPrecondition, "%s runtime does not advertise required capability %s", script.Protocol, required)
			}
		}
	}
	if protocol.BrowserInteractionHasDispatch(int(request.GetBrowserInteractionEvidenceVersion())) && !dsl.BrowserInteractionCaptureRequested(&script) {
		return nil, status.Errorf(codes.InvalidArgument, "interaction evidence v%d requires browser interaction capture", request.GetBrowserInteractionEvidenceVersion())
	}
	if request.GetBrowserDocumentProofVersion() > 0 {
		if request.GetBrowserDocumentProofVersion() >= 2 {
			max, ok := instance.(interface{ BrowserDocumentReceiptMaxVersion() int })
			if !ok || max.BrowserDocumentReceiptMaxVersion() < int(request.GetBrowserDocumentProofVersion()) {
				return nil, status.Error(codes.FailedPrecondition, "runtime does not support browser receipt lifetime v2")
			}
		}
		if request.GetBrowserDocumentProofVersion() == 3 {
			if _, ok := instance.(protocol.BrowserSourceLeaseProvider); !ok {
				return nil, status.Error(codes.FailedPrecondition, "runtime lacks independent source ledger")
			}
		}
		if err := validateBrowserDocumentProofRuntime(&script, instance); err != nil {
			return nil, err
		}
	}
	if request.GetBrowserInteractionEvidenceVersion() == 3 {
		if _, ok := instance.(protocol.BrowserInteractionEvidenceV3Provider); !ok {
			return nil, status.Error(codes.FailedPrecondition, "runtime does not support browser interaction evidence v3")
		}
	}
	if request.GetBrowserInteractionEvidenceVersion() == 4 {
		if _, ok := instance.(protocol.BrowserInteractionEvidenceV4Provider); !ok {
			return nil, status.Error(codes.FailedPrecondition, "runtime does not support browser interaction evidence v4")
		}
	}
	if source := request.GetBrowserAuthoredDefinition(); source != nil {
		runtimeSource := engine.BrowserOriginalAuthoredDefinition(&script)
		if !runtimeSource.Valid() || runtimeSource.StructureSHA256 != source.StructureSha256 {
			return nil, status.Error(codes.InvalidArgument, "browser original source structure does not match runtime")
		}
	}
	// Assignments allow literal credentials (including credential-bearing JVM
	// -D system properties) in the DSL while still rejecting structural and
	// process-control option violations.
	validationIssues := dsl.ValidateScriptIssuesWithPreservedImportCredentials(&script)
	if len(validationIssues) > 0 {
		bestEffortRC := stagingValidationRedactionConfig(&script, request.GetSecretBundle())
		const maxValidationMessageBytes = 16 << 10
		message := scrub.ValueLabel(bestEffortRC.ScrubText(strings.Join(validationIssues, "; ")), scrub.Policy{})
		if len(message) > maxValidationMessageBytes {
			message = boundedtext.TruncateUTF8(message, maxValidationMessageBytes-len("...[truncated]")) + "...[truncated]"
		}
		return nil, status.Errorf(codes.InvalidArgument, "validate script: %s", message)
	}
	// The controller always bundles every required name and may also bundle
	// bound referenced-but-not-required names, such as a secret behind an
	// inactive proxy credential, so generators without
	// secret_bundle_required_only_v1 still receive them. Staging demands only
	// the required names (engine.RequiredSecretNames) and admits any
	// referenced name, but no name the script does not reference.
	referencedSecrets, err := engine.ReferencedSecretResolutionKeys(&script)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "inspect script secret references")
	}
	requiredSecrets, err := engine.RequiredSecretResolutionKeys(&script)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "inspect script secret references")
	}
	if err := validateAssignmentSecretBundle(requiredSecrets, referencedSecrets, request.GetSecretBundle()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	runLogic := script.Config.RunLogic
	if plan.validated.shardCount > 1 && (runLogic.GlobalIterations > 0 || runLogic.MaxTransactions > 0) {
		return nil, status.Error(codes.InvalidArgument, "global iteration/transaction goals require a single shard because no cross-generator goal coordinator is available")
	}
	if plan.durationOffset > 0 && (runLogic.Iterations > 0 || runLogic.GlobalIterations > 0 || runLogic.MaxTransactions > 0) {
		return nil, status.Error(codes.InvalidArgument, "bounded iteration/transaction goals cannot resume from a duration offset without a progress checkpoint")
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, status.FromContextError(ctxErr).Err()
		}
	}
	duration := plan.executionDuration
	if duration <= 0 && request.GetTerminationMode() != "iterations" {
		duration = time.Second
	}
	if err := dsl.ValidateTermination(request.GetTerminationMode(), duration, &script); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	stagedDataFiles, err := assignmentDataFiles(request, &script, service.scriptCache.maxBytes())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "validate staged data files: %v", err)
	}
	runtimeSecrets := secretBundleResolver(request.GetSecretBundle())
	redactionConfig, err := engine.NewRedactionConfig(redactionRulesFromProto(request.GetRedactionRules()))
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "build redaction config: %v", err)
	}
	platformManagedSecrets := append(
		secretBundleValues(&script, request.GetSecretBundle()),
		engine.RuntimeProtocolAuthCompositeValues(&script, runtimeSecrets)...,
	)
	redactionConfig, err = engine.WithSecretValueRedactionChecked(redactionConfig, platformManagedSecrets)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "prepare runtime secret redaction: %v", err)
	}
	// Literal credentials in the executable DSL are registered as script-sourced
	// runtime redaction material alongside the platform-managed secret bundle
	// only when the script sets config.log.redact_run_evidence to true, while
	// HasRuntimeSecretMaterial() stays scoped strictly to platform-managed
	// secrets. Structural locator errors fail closed whatever the setting,
	// whereas a script-sourced matcher budget overflow degrades best-effort
	// without disturbing the platform-managed matcher (matching engine.New /
	// NewMultiGroup).
	importedCredentials, err := engine.ImportedCredentialValues(&script)
	if err != nil {
		msg := scrub.ValueLabel(redactionConfig.ScrubText(err.Error()), scrub.Policy{})
		return nil, status.Errorf(codes.InvalidArgument, "inspect script-sourced credentials: %s", msg)
	}
	if engine.ScriptRedactsRunEvidence(&script) && len(importedCredentials) > 0 {
		if scriptSourcedRedaction, scriptSourcedErr := engine.WithScriptSourcedSecretValueRedaction(
			redactionConfig,
			importedCredentials,
		); scriptSourcedErr != nil {
			msg := scrub.ValueLabel(redactionConfig.ScrubText(scriptSourcedErr.Error()), scrub.Policy{})
			slog.Warn("distributed staging skipped script-sourced redaction after matcher budget limit", "reason", msg)
		} else {
			redactionConfig = scriptSourcedRedaction
		}
	}
	if request.GetPrepareOnly() && (javaHost != nil || script.Protocol == "java_vuser") {
		return nil, status.Error(codes.FailedPrecondition, "runtime does not support traffic-free preparation")
	}
	var preflight protocol.RuntimePreflightResult
	var preflightErr error
	if javaHost == nil && !request.GetPrepareOnly() {
		preflight, preflightErr = engine.PreflightScriptRuntime(ctx, &script, runtimeSecrets)
	}
	if preflightErr != nil {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, status.FromContextError(ctxErr).Err()
			}
		}
		if errors.Is(preflightErr, context.Canceled) || errors.Is(preflightErr, context.DeadlineExceeded) {
			return nil, status.FromContextError(preflightErr).Err()
		}
		message := redactionConfig.ScrubText(preflightErr.Error())
		const maxRuntimePreflightMessageBytes = 16 << 10
		if len(message) > maxRuntimePreflightMessageBytes {
			message = boundedtext.TruncateUTF8(message, maxRuntimePreflightMessageBytes-len("...[truncated]")) + "...[truncated]"
		}
		return nil, &assignmentRuntimePreflightError{message: fmt.Sprintf("%s runtime preflight failed: %s", script.Protocol, message)}
	}
	for _, warning := range preflight.Warnings {
		slog.Warn("assignment runtime preflight warning", "protocol", script.Protocol, "code", normalizedRuntimeWarningCode(warning))
	}
	// The controller asks for the Appium built-in when its stored policy has
	// it; an older controller archives none, so it is not judged live either.
	slaJudge := dsl.NewTransactionSLAJudgeForAssignedScript(&script, request.GetTransactionResponseTimeSlaMs(), request.GetDeviceTransitionSlaBuiltin())
	results := &transactionBuffer{
		slaJudge:    slaJudge,
		lastDrainAt: time.Now(),
	}
	writer, created, archiveErr := service.archiveManager.ensureWriter(request.GetTestId(), script.Name)
	if archiveErr != nil {
		return nil, status.Errorf(codes.Internal, "initialize archive recorder: %v", archiveErr)
	}
	writer.bindExecution(request.GetExecutionGeneration(), request.GetGroupName(), ArchiveSourceIdentity(request.GetTestId(), request.GetRunSupervisionToken(), request.GetArchiveSourceTarget()))
	writer.bindBrowserDocumentCapture(prepared.browserDocumentCaptureRequested)
	writer.bindBrowserDocumentProofVersion(assignedBrowserDocumentProofVersion(request))
	prepared.writer = writer
	prepared.createdWriter = created
	if engine.HasAllocatedParameters(&script) && (request.GetParameterPopulation() == 0 || uint64(request.GetParameterOffset())+uint64(request.GetVuserCount()) > uint64(request.GetParameterPopulation())) {
		return nil, fmt.Errorf("invalid distributed parameter allocation")
	}
	if err := checkAssignedDevices(&script, request); err != nil {
		return nil, err
	}
	jointProjection, err := jointProjectionFromProto(request.GetJointEvidenceProjection())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "joint_evidence_projection: %v", err)
	}
	groupConfig := engine.MultiGroupConfig{
		JointProjection: jointProjection,
		TerminationMode: request.GetTerminationMode(),
		Groups: []engine.GroupConfig{{
			RuntimeResourcePeakFrozen:         plan.runtimeResources.managed,
			RuntimeResourcePeakVUsers:         int(plan.runtimeResources.peak),
			RuntimeResourceReservation:        plan.runtimeResources.reservation,
			JavaBroker:                        javaHost,
			Name:                              request.GetGroupName(),
			BrowserAuthoredDefinition:         browserAuthoredDefinitionFromProto(request.GetBrowserAuthoredDefinition()),
			BrowserDocumentProofVersion:       assignedBrowserDocumentProofVersion(request),
			BrowserInteractionEvidenceVersion: assignedBrowserInteractionVersion(request),
			StartOffset:                       plan.validated.startOffset,
			Region:                            strings.TrimSpace(request.GetRegion()),
			RunID:                             request.GetTestId(),
			ScenarioID:                        request.GetScenarioId(),
			RunCorrelationOrigins:             append([]string(nil), request.GetRunCorrelationOrigins()...),
			CorrelationCarriers:               append([]string(nil), request.GetCorrelationCarriers()...),
			CorrelationTestName:               request.GetCorrelationTestName(),
			Script:                            &script,
			VUsers:                            int(request.GetVuserCount()),
			RampUp:                            plan.validated.rampUp,
			RampDown:                          plan.validated.rampDown,
			AllowZeroVUsers:                   request.GetVuserCount() == 0,
			InitStrategy:                      plan.validated.initStrategy,
			TransactionResponseTimeSLAMs:      request.GetTransactionResponseTimeSlaMs(),
			WithoutDeviceTransitionSLABuiltin: !request.GetDeviceTransitionSlaBuiltin(),
			ThroughputCapTPS:                  request.GetThroughputCapTps(),
			ThroughputCapEnabled:              request.GetThroughputCapEnabled(),
			ThroughputCapInitialCost:          throughputCapInitialCostFromWire(request),
			DataShard: engine.DataShardConfig{
				Ordinal: request.GetShardOrdinal(),
				Count:   plan.validated.shardCount,
			},
			StagedDataFiles:     stagedDataFiles,
			VUserIDOffset:       int(request.GetVuserIdOffset()),
			ParameterAllocation: engine.ParameterAllocation{Population: int(request.GetParameterPopulation()), Offset: int(request.GetParameterOffset()), Iterations: script.Config.RunLogic.Iterations},
			DeviceBaseOffset:    int(request.GetDeviceBaseOffset()),
			VUserIDSpan:         int(maxGeneratorVUsers),
			ResultSink:          combineSinks(writer, results),
			RedactionConfig:     redactionConfig,
			SecretResolver:      runtimeSecrets,
		}},
		Duration:     duration,
		PreBaseline:  plan.validated.preBaseline,
		PostBaseline: plan.validated.postBaseline,
		StartPaused:  plan.startPaused,
		// A drop found later, in a VUser, still reaches the controller through
		// the archive manifest this writer finalizes.
		ScriptSourcedRedactionDropped: writer.recordScriptSourcedRedactionDropped,
	}
	bindings, err := decodeLiveTableBindings(request.GetLiveTableBindingsJson())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if len(bindings) > 0 {
		groupConfig.Groups[0].LiveTableBindings = bindings
		groupConfig.Groups[0].LiveTableClient = newLiveTableProxy(bindings)
		groupConfig.Groups[0].LiveTableClientID = request.GetTestId() + "/" + request.GetGroupName()
	}
	barriers, err := decodeRendezvousAssignment(request.GetRendezvousConfigJson(), &script, groupConfig.Groups[0].VUsers)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if barriers != nil {
		groupConfig.Groups[0].DistributedRendezvousClient = newRendezvousProxy()
	}
	mge, err := engine.NewMultiGroup(groupConfig)
	if err != nil {
		msg := scrub.ValueLabel(redactionConfig.ScrubText(err.Error()), scrub.Policy{})
		return nil, status.Errorf(codes.InvalidArgument, "build execution engine: %s", msg)
	}
	if mgeRedaction := mge.GroupRedactionConfig(0); mgeRedaction != nil {
		redactionConfig = mgeRedaction
	}
	prepared.execution = &groupExecution{
		javaHost:            javaHost != nil,
		javaShared:          plan.sharedJava,
		stagedConfig:        &groupConfig,
		groupName:           request.GetGroupName(),
		executionGeneration: request.GetExecutionGeneration(),
		engine:              mge,
		durationOffset:      plan.durationOffset,
		redactionConfig:     redactionConfig,
		results:             results,
		publisherDone:       make(chan struct{}),
		done:                make(chan struct{}),
	}
	if javaHost != nil {
		if err := mge.PreflightRuntime(ctx); err != nil {
			return nil, status.Error(codes.FailedPrecondition, "java_host_preparation_failed")
		}
	}
	if plan.sharedJava {
		// Start and stage the shared JVMs now, inside the staging deadline,
		// so commit never waits on cold JVM starts at the fleet barrier.
		if err := mge.PreflightRuntime(ctx); err != nil {
			_ = mge.ClosePreparedRuntime()
			if ctx != nil && ctx.Err() != nil {
				return nil, status.FromContextError(ctx.Err()).Err()
			}
			return nil, status.Error(codes.FailedPrecondition, redactionConfig.ScrubText(err.Error()))
		}
		// A runner refusal leaves the group on dedicated JVMs: commit then
		// charges and records it as dedicated, never as shared.
		for _, placement := range mge.JavaVMPlacements() {
			if placement.Mode != "shared" {
				prepared.sharedFallback = true
				prepared.sharedFallbackDemand = engine.NewJavaVuserCapacityPlan(&script).Demand(int(request.GetVuserCount()))
				prepared.execution.javaShared = false
			}
		}
	}
	if !request.GetPrepareOnly() && engine.HasBrowserSessionPreflight(&script) {
		// Open the observers' sessions inside the staging deadline: the
		// commit's start lead is too short to open browsers. Traffic-free
		// preparation leaves them unchecked. A failure rejects the assignment
		// with the observers it names.
		if err := mge.PreflightBrowserSessions(ctx); err != nil {
			if ctx != nil && ctx.Err() != nil {
				return nil, status.FromContextError(ctx.Err()).Err()
			}
			return nil, errors.New(redactionConfig.ScrubText(err.Error()))
		}
	}
	if !request.GetPrepareOnly() {
		// Traffic-free preparation leaves the device hubs unasked, until
		// CheckPreparation is told to ask them just before the start.
		if err := mge.PreflightDeviceHubs(ctx); err != nil {
			if ctx != nil && ctx.Err() != nil {
				return nil, status.FromContextError(ctx.Err()).Err()
			}
			return nil, errors.New(redactionConfig.ScrubText(err.Error()))
		}
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, status.FromContextError(ctxErr).Err()
		}
	}
	return prepared, nil
}

// checkAssignedDevices refuses a shard of a device list group that does not
// say where its group starts, or whose VUsers would run past the list: it
// would open another VUser's device.
func checkAssignedDevices(script *dsl.Script, request *pb.WorkAssignment) error {
	devices := len(dsl.AppiumDevices(script))
	if devices == 0 {
		return nil
	}
	if request.DeviceBaseOffset == nil {
		return errors.New("the assignment has a device list but does not say where its group starts in it")
	}
	base, offset := uint64(request.GetDeviceBaseOffset()), uint64(request.GetParameterOffset())
	if base > offset || offset-base+uint64(request.GetVuserCount()) > uint64(devices) {
		return fmt.Errorf("the assignment's VUsers do not fit its device list of %d: they are %d from ordinal %d, in a group that starts at %d", devices, request.GetVuserCount(), offset, base)
	}
	return nil
}

func applyAssignmentMessageDetailBudget(script *dsl.Script, request *pb.WorkAssignment) {
	if script == nil || request == nil || script.Config.Results.MessageDetail == nil {
		return
	}
	detail := script.Config.Results.MessageDetail
	if value := int(request.GetMessageDetailMaxItems()); value > 0 {
		detail.MaxItems = min(detail.MaxItems, value)
		if detail.MaxItems <= 0 {
			detail.MaxItems = value
		}
	}
	if value := request.GetMessageDetailMaxItemBytes(); value > 0 {
		detail.MaxItemBytes = minPositiveInt64(detail.MaxItemBytes, value)
	}
	if value := request.GetMessageDetailMaxTotalBytes(); value > 0 {
		detail.MaxTotalBytes = minPositiveInt64(detail.MaxTotalBytes, value)
	}
}

func minPositiveInt64(current, ceiling int64) int64 {
	if current <= 0 || current > ceiling {
		return ceiling
	}
	return current
}

func javaVuserDistributedContainmentError(capabilities protocol.RuntimeCapabilities, supported bool) error {
	if !supported {
		return fmt.Errorf("java_vuser runtime does not advertise governed capabilities")
	}
	if !javaVuserRuntimeContained(capabilities.Features) {
		return fmt.Errorf("java_vuser runtime does not advertise required process containment capabilities")
	}
	if !capabilities.Available {
		return fmt.Errorf("java_vuser runtime is unavailable on this generator")
	}
	return nil
}

func requiredRuntimeFeature(script *dsl.Script) string {
	base := requiredBaseRuntimeFeature(script)
	for _, feature := range append(append(append(dsl.RequiredMessagingRuntimeFeatures(script), dsl.RequiredCompositionRuntimeFeatures(script)...), dsl.RequiredBrowserRuntimeFeatures(script)...), append(dsl.RequiredHTTPRuntimeFeatures(script), dsl.RequiredAppiumRuntimeFeatures(script)...)...) {
		if base != "" {
			base += "+"
		}
		base += feature
	}
	if script != nil && len(script.Config.Results.PropertyAnalytics) > 0 {
		if base != "" {
			base += "+"
		}
		base += dsl.FeaturePropertyAnalyticsV1
	}
	if script != nil && dsl.TransactionSLAConfigHasExtendedRules(script.Config.TransactionSLA) {
		if base != "" {
			base += "+"
		}
		base += dsl.FeatureTransactionSLAV1
	}
	if dsl.RequiresJMeterMessaging(script) {
		if base != "" {
			base += "+"
		}
		base += dsl.FeatureJMeterMessagingV1
	}
	if dsl.RequiresLRFidelity(script) {
		if base != "" {
			return base + "+" + dsl.FeatureLRFidelityV1
		}
		return dsl.FeatureLRFidelityV1
	}
	return base
}
func requiredBaseRuntimeFeature(script *dsl.Script) string {
	if script == nil {
		return ""
	}
	detailRequested := false
	if detail := script.Config.Results.MessageDetail; detail != nil {
		mode := strings.ToLower(strings.TrimSpace(detail.Mode))
		if mode == "sampled" || mode == "adaptive" {
			detailRequested = true
		}
	}
	parallelRequested := scriptRequestsControlParallel(script)
	if detailRequested && parallelRequested {
		return FeatureMessageDetailControlParallelV1
	}
	if detailRequested {
		return FeatureMessageDetailCaptureV1
	}
	if parallelRequested {
		return FeatureControlParallelV1
	}
	if !strings.EqualFold(strings.TrimSpace(script.Protocol), "java_vuser") {
		return ""
	}
	if javaVuserActionsRequirePhaseLifecycle(script.Init) ||
		javaVuserActionsRequirePhaseLifecycle(script.Actions) ||
		javaVuserActionsRequirePhaseLifecycle(script.Teardown) {
		return protocol.FeatureJavaVuserPersistentLifecycleV1
	}
	return ""
}

func scriptRequestsControlParallel(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	stack := append(append(append([]dsl.Action(nil), script.Init...), script.Actions...), script.Teardown...)
	for len(stack) > 0 {
		action := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if dsl.CanonicalActionType(strings.ToLower(strings.TrimSpace(action.Type))) == "control_parallel" {
			return true
		}
		if action.Control != nil {
			for _, branch := range action.Control.ActionBranches() {
				stack = append(stack, branch.Actions...)
			}
		}
	}
	return false
}

func javaVuserActionsRequirePhaseLifecycle(actions []dsl.Action) bool {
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
				if javaVuserActionsRequirePhaseLifecycle(branch.Actions) {
					return true
				}
			}
		}
	}
	return false
}

func legacyRuntimeAvailable(instance protocol.Protocol) (available bool, supported bool) {
	legacy, supported := instance.(interface{ LegacyRuntimeAvailable() bool })
	if !supported {
		return false, false
	}
	defer func() {
		if recover() != nil {
			available = false
		}
	}()
	return legacy.LegacyRuntimeAvailable(), true
}

func normalizedRuntimeWarningCode(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 {
		return "runtime_preflight_warning"
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return "runtime_preflight_warning"
	}
	return value
}

func (service *Service) cleanupPreparedAssignmentStage(plan *assignmentStagePlan, prepared *preparedAssignmentStage) {
	if prepared != nil && prepared.execution != nil {
		_ = prepared.execution.engine.ClosePreparedRuntime()
	}
	if service == nil || plan == nil || prepared == nil || !prepared.createdWriter || prepared.writer == nil {
		return
	}
	testID := plan.validated.request.GetTestId()
	if writer := service.archiveManager.takeWriterIf(testID, prepared.writer); writer != nil {
		service.archiveManager.deleteBrowserJournal(testID)
		if err := writer.Discard(); err != nil {
			slog.Warn("discard failed execution archive", "test_id", testID, "error", err)
		}
	}
}

// Engine capabilities are advertised by this generator binary, not by each
// protocol plugin. Only external runtime capabilities need plugin validation.
// http3StagingError refuses HTTP/3 work this generator process cannot run.
// HTTP/3 support comes from the operator flag and the build, not from the
// http protocol instance, so it is not a protocol runtime capability.
func http3StagingError(script *dsl.Script) error {
	exact, upgrade := dsl.ScriptHTTP3Policies(script)
	if !exact && !upgrade {
		return nil
	}
	if err := http3ExecutionError(); err != nil {
		return err
	}
	if upgrade {
		return http3UpgradeExecutionError()
	}
	return nil
}

// AbortStagedGroup removes a single uncommitted staged group on an assignment
// without disturbing sibling committed groups (e.g., when evacuation stages onto
// an already-participating generator and must roll back before CommitWork).
func (service *Service) AbortStagedGroup(ctx context.Context, request *pb.StagedGroupAbortRequest) (*pb.StopAck, error) {
	if request == nil || strings.TrimSpace(request.GetTestId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "test_id is required")
	}
	if strings.TrimSpace(request.GetGroupName()) == "" {
		return nil, status.Error(codes.InvalidArgument, "group_name is required")
	}
	if err := service.validateRunMutationToken(request.GetTestId(), request.GetExecutionGeneration(), request.GetRunSupervisionToken()); err != nil {
		return nil, err
	}
	testID := request.GetTestId()
	groupName := request.GetGroupName()
	for {
		if ctx != nil && ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		service.mu.Lock()
		if control := service.lifecycleCoordinator.pendingControls[testID]; control != nil {
			wait := control.done
			service.mu.Unlock()
			if err := service.waitForControlDecision(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		if pending := service.lifecycleCoordinator.pendingStages[testID]; pending != nil {
			wait := pending.done
			service.mu.Unlock()
			if err := service.waitForControlDecision(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		if err := service.validateMutationGenerationLocked(request.GetExecutionGeneration()); err != nil {
			service.mu.Unlock()
			return nil, err
		}
		assignment, exists := service.assignments[testID]
		if exists && assignment.executionGeneration != request.GetExecutionGeneration() {
			gen := assignment.executionGeneration
			service.mu.Unlock()
			return nil, status.Errorf(codes.FailedPrecondition, "test belongs to execution generation %d", gen)
		}
		if err := service.validateRunMutationTokenLocked(testID, request.GetExecutionGeneration(), request.GetRunSupervisionToken()); err != nil {
			service.mu.Unlock()
			return nil, err
		}
		if !exists {
			if service.lifecycleCoordinator.isStoppingLocked(testID) {
				service.mu.Unlock()
				return nil, status.Error(codes.FailedPrecondition, "test assignment is stopping")
			}
			service.mu.Unlock()
			return &pb.StopAck{Acknowledged: true}, nil
		}
		if service.lifecycleCoordinator.isStoppingLocked(testID) || assignment.terminalError != "" {
			service.mu.Unlock()
			return nil, status.Error(codes.FailedPrecondition, "test assignment is stopping")
		}
		groupVUsers, groupExists := assignment.groups[groupName]
		if !groupExists {
			service.mu.Unlock()
			return &pb.StopAck{Acknowledged: true}, nil
		}
		var exec *groupExecution
		if execs := service.executions[testID]; execs != nil {
			exec = execs[groupName]
		}
		isStaged := false
		if service.executionEnabled {
			isStaged = exec != nil && !exec.started.Load()
		} else {
			isStaged = assignment.stagedGroups[groupName] || !assignment.committed
		}
		if !isStaged {
			service.mu.Unlock()
			return nil, status.Error(codes.FailedPrecondition, "group assignment is already committed")
		}
		assignment.vuserCount -= groupVUsers
		if assignment.vuserCount < 0 {
			assignment.vuserCount = 0
		}
		if res := assignment.groupRuntimeResources[groupName]; res != nil {
			res.Release()
		}
		delete(assignment.groups, groupName)
		delete(assignment.activeGroups, groupName)
		delete(assignment.stagedGroups, groupName)
		delete(assignment.completedGroups, groupName)
		delete(assignment.groupStats, groupName)
		delete(assignment.groupTelemetry, groupName)
		delete(assignment.groupCollectionWindows, groupName)
		delete(assignment.groupTransactions, groupName)
		delete(assignment.groupAggregates, groupName)
		delete(assignment.groupTransactionResponseTimeSLA, groupName)
		delete(assignment.groupHTTPVersions, groupName)
		delete(assignment.groupAssignments, groupName)
		delete(assignment.groupSecretBundleIDs, groupName)
		delete(assignment.groupScripts, groupName)
		delete(assignment.groupJavaHosts, groupName)
		delete(assignment.groupJavaHostPrepared, groupName)
		delete(assignment.groupSharedJVM, groupName)
		delete(assignment.groupSharedJVMVUsers, groupName)
		delete(assignment.groupRuntimeResourcePeaks, groupName)
		delete(assignment.groupRuntimeResourceClaims, groupName)
		delete(assignment.groupRuntimeResources, groupName)
		if execs := service.executions[testID]; execs != nil {
			delete(execs, groupName)
			if len(execs) == 0 {
				delete(service.executions, testID)
			}
		}
		var discardWriter *archiveRecorder
		var finalWriter *archiveRecorder
		var trackedFinalizer bool
		var finalizeCleanTest bool
		if len(assignment.groups) == 0 {
			delete(service.assignments, testID)
			delete(service.executions, testID)
			service.stopCompletionTimerLocked(testID)
			service.stopStageTimerLocked(testID)
			service.clearTestExecutionLeaseLocked(testID)
			service.clearRunSupervisionLocked(testID)
			discardWriter = service.archiveManager.takeWriter(testID)
		} else {
			if writer := service.archiveManager.writer(testID); writer != nil {
				writer.unbindExecutionGroup(groupName)
			}
			if service.executionEnabled && assignment.committed && len(service.executions[testID]) == 0 {
				service.markStoppingLocked(testID, assignment.executionGeneration)
				assignment.terminalCause = executionsTerminalCause(assignment)
				service.clearTestExecutionLeaseLocked(testID)
				service.clearRunSupervisionLocked(testID)
				releaseAssignmentRuntimeResources(assignment)
				if service.cleanFinalizing == nil {
					service.cleanFinalizing = make(map[terminalBatchKey]bool)
				}
				service.cleanFinalizing[terminalBatchKey{testID: testID, generation: assignment.executionGeneration}] = true
				delete(service.assignments, testID)
				service.stopCompletionTimerLocked(testID)
				service.stopStageTimerLocked(testID)
				finalWriter = service.archiveManager.takeWriter(testID)
				trackedFinalizer = finalWriter != nil && service.archiveManager.addFinalizer()
				finalizeCleanTest = true
			} else {
				service.assignments[testID] = assignment
				if !service.hasStagedExecutionLocked(testID) {
					service.stopStageTimerLocked(testID)
				}
			}
		}
		service.mu.Unlock()
		if exec != nil {
			if exec.cancel != nil {
				exec.cancel()
			}
			if exec.engine != nil {
				_ = exec.engine.ClosePreparedRuntime()
			}
			exec.stagedDoneOnce.Do(func() {
				if exec.done != nil {
					close(exec.done)
				}
			})
		}
		if discardWriter != nil {
			service.archiveManager.deleteBrowserJournal(testID)
			if err := discardWriter.Discard(); err != nil {
				slog.Warn("discard aborted staged test archive", "test_id", testID, "error", err)
			}
		}
		if finalizeCleanTest {
			if trackedFinalizer {
				defer service.archiveManager.finalizerDone()
			}
			service.finishStoppedTestWithState(testID, assignment, finalWriter, "COMPLETE", "")
		}
		return &pb.StopAck{Acknowledged: true}, nil
	}
}

func requiredProtocolRuntimeFeature(script *dsl.Script) string {
	required := requiredRuntimeFeature(script)
	external := []string{}
	for _, feature := range strings.Split(required, "+") {
		switch feature {
		case "", dsl.FeatureParallelLoopControlV1, dsl.FeatureOpenArrivalV2, dsl.FeatureDataJSONLV1, dsl.FeatureLLMInferenceV1, dsl.FeaturePropertyAnalyticsV1, dsl.FeatureTransactionSLAV1, dsl.FeatureLRFidelityV1, FeatureControlParallelV1, FeatureMessageDetailCaptureV1, FeatureMessageDetailControlParallelV1,
			// Process-level: checked by http3StagingError, not by the
			// protocol instance's runtime capabilities.
			dsl.FeatureNativeHTTP3V1, dsl.FeatureHTTP3UpgradeV1:
		default:
			external = append(external, feature)
		}
	}
	return strings.Join(external, "+")
}

// validateAdoptionGrace rejects adoption grace the generator could not honour
// safely: adoption proves lineage with the run-supervision token, so a grace
// without one is refused rather than silently ignored.
func validateAdoptionGrace(assignment *pb.WorkAssignment) error {
	if assignment.GetAdoptionGrace() == nil {
		return nil
	}
	grace := assignment.GetAdoptionGrace().AsDuration()
	switch {
	case grace < 0:
		return status.Error(codes.InvalidArgument, "adoption_grace must not be negative")
	case grace == 0:
		return nil
	case !validRunSupervisionToken(assignment.GetRunSupervisionToken()):
		return status.Error(codes.InvalidArgument, "adoption_grace requires a run_supervision_token")
	}
	return nil
}

// effectiveAdoptionGrace caps the requested grace at this generator's limit.
func (service *Service) effectiveAdoptionGrace(assignment *pb.WorkAssignment) time.Duration {
	if assignment.GetAdoptionGrace() == nil {
		return 0
	}
	return min(max(assignment.GetAdoptionGrace().AsDuration(), 0), service.maxAdoptionGrace)
}

func stagingValidationRedactionConfig(script *dsl.Script, bundle map[string]string) *engine.RedactionConfig {
	rc, err := engine.NewRedactionConfig(nil)
	if err != nil {
		return nil
	}
	if values := secretBundleValues(script, bundle); len(values) > 0 {
		if withBundle, attachErr := engine.WithSecretValueRedactionChecked(rc, values); attachErr == nil {
			rc = withBundle
		}
	}
	if engine.ScriptRedactsRunEvidence(script) {
		if imported, inspectErr := engine.ImportedCredentialValues(script); inspectErr == nil && len(imported) > 0 {
			if withScript, attachErr := engine.WithScriptSourcedSecretValueRedaction(rc, imported); attachErr == nil {
				rc = withScript
			}
		}
	}
	return rc
}
