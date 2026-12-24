package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

type grantIssuanceStore interface {
	IssueTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, input storage.TestStartGrantInput) (bool, *storage.TestQuotaReservation, error)
	VoidTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID, grantID string, verifiedPeerRefusal bool) (bool, bool, error)
}

type intendedSlotStore interface {
	SetTestIntendedSlot(ctx context.Context, id string, intendedSlot int, primaryOwnerID string, primaryGeneration uint64) (bool, error)
}

type expiredLeaseTerminationStore interface {
	TerminateExpiredSchedulerLeaseTerm(ctx context.Context, name, grantOwnerID string, grantGeneration uint64, fenceHeadroom time.Duration) (bool, error)
}

type executeStartGrantRequest struct {
	TestID                      string            `json:"test_id"`
	GrantID                     string            `json:"grant_id"`
	GrantSlot                   int               `json:"grant_slot"`
	GrantOwnerID                string            `json:"grant_owner_id"`
	GrantGeneration             uint64            `json:"grant_generation"`
	OverrideCapacityShortfall   bool              `json:"override_capacity_shortfall,omitempty"`
	OverrideScriptShakeoutError bool              `json:"override_script_shakeout_error,omitempty"`
	SkipLaunchWindowPreflight   bool              `json:"skip_launch_window_preflight,omitempty"`
	ExcludeScheduleID           string            `json:"exclude_schedule_id,omitempty"`
	FromPromotion               bool              `json:"from_promotion,omitempty"`
	AsyncDispatch               bool              `json:"async_dispatch,omitempty"`
	IssuedAt                    time.Time         `json:"issued_at,omitempty"`
	Actor                       testCreationActor `json:"actor,omitempty"`
}

type executeStartGrantResponse struct {
	GrantID              string                `json:"grant_id"`
	GrantOwnerID         string                `json:"grant_owner_id,omitempty"`
	GrantGeneration      uint64                `json:"grant_generation,omitempty"`
	Accepted             bool                  `json:"accepted"`
	CommittedInWindow    bool                  `json:"committed_in_window"`
	RefusedPreWindow     bool                  `json:"refused_pre_window"`
	DeferToPendingReason string                `json:"defer_to_pending_reason,omitempty"`
	OutcomeStatus        string                `json:"outcome_status,omitempty"`
	Test                 *ManagedTest          `json:"test,omitempty"`
	ErrorCode            string                `json:"error_code,omitempty"`
	ErrorMessage         string                `json:"error_message,omitempty"`
	BlockingConflicts    []LaunchConflict      `json:"blocking_conflicts,omitempty"`
	CapacityAdvisory     *CapacityAdvisory     `json:"capacity_advisory,omitempty"`
	ScriptShakeout       *ScriptShakeoutReport `json:"script_shakeout,omitempty"`
	OverrideAvailable    bool                  `json:"override_available,omitempty"`
	CancelAvailable      bool                  `json:"cancel_available,omitempty"`
	RetryAfterSeconds    int                   `json:"retry_after_seconds,omitempty"`
}

type grantWakeRequest struct {
	TestID    string `json:"test_id,omitempty"`
	GrantID   string `json:"grant_id,omitempty"`
	GrantSlot int    `json:"grant_slot,omitempty"`
}

type voidRefusedGrantRequest struct {
	TestID          string                    `json:"test_id"`
	GrantID         string                    `json:"grant_id"`
	GrantSlot       int                       `json:"grant_slot"`
	GrantOwnerID    string                    `json:"grant_owner_id"`
	GrantGeneration uint64                    `json:"grant_generation"`
	Response        executeStartGrantResponse `json:"response"`
}

type slotInventoryResponse struct {
	ExecutionSlot       int                       `json:"execution_slot"`
	Admitted            bool                      `json:"admitted"`
	LeaseOwnerID        string                    `json:"lease_owner_id,omitempty"`
	LeaseGeneration     uint64                    `json:"lease_generation,omitempty"`
	NoUsableGenerator   bool                      `json:"no_usable_generator,omitempty"`
	CapacitySweepActive bool                      `json:"capacity_sweep_active,omitempty"`
	Inventory           []GeneratorInventoryEntry `json:"inventory,omitempty"`
}

type remoteGrantAdmissionUnavailableError struct {
	message string
	cause   error
}

func (e *remoteGrantAdmissionUnavailableError) Error() string {
	if e == nil || strings.TrimSpace(e.message) == "" {
		return "worker start grant execution outcome unavailable"
	}
	return e.message
}

func (e *remoteGrantAdmissionUnavailableError) Unwrap() error {
	return errStartAdmissionEvidenceStale
}

type wrappedStartErrorMessage struct {
	sentinel error
	message  string
}

func (e *wrappedStartErrorMessage) Error() string { return e.message }
func (e *wrappedStartErrorMessage) Unwrap() error { return e.sentinel }

func encodeStartErrorForGrantResponse(err error, resp *executeStartGrantResponse) {
	if err == nil || resp == nil {
		return
	}
	resp.ErrorMessage = err.Error()
	switch {
	case errors.Is(err, errRecoverySpareRequiresPodReservations):
		resp.ErrorCode = "recovery_spare_requires_pod_reservations"
	case errors.Is(err, errWrongExecutionSlot):
		resp.ErrorCode = "wrong_execution_slot"
	case errors.Is(err, errPrimarySlotRequired):
		resp.ErrorCode = "primary_slot_required"
	case errors.Is(err, errPreparationInProgress):
		resp.ErrorCode = "preparation_in_progress"
	case errors.Is(err, errPreparationAbortedTermRotation):
		resp.ErrorCode = "preparation_aborted_term_rotation"
	case errors.Is(err, errNoUsableGenerator):
		resp.ErrorCode = "no_usable_generator"
	case errors.Is(err, errNotExecutionLeader):
		resp.ErrorCode = "execution_term_ended"
	case errors.Is(err, errSlotPlacementConflict):
		resp.ErrorCode = "slot_placement_conflict"
	case errors.Is(err, storage.ErrDeploymentLeaseActive):
		resp.ErrorCode = "deployment_lease_active"
	case retryableStartSecretRequirement(err):
		resp.ErrorCode = "retryable_secret_requirement"
	case errors.Is(err, errRunPolicyConfiguration):
		resp.ErrorCode = "run_policy_configuration"
	case errors.Is(err, errStopAtWindowExpired):
		resp.ErrorCode = "stop_at_window_expired"
	case errors.Is(err, errRunnerShuttingDown), startAdmissionTemporarilyUnavailable(err):
		resp.ErrorCode = "start_admission_temporarily_unavailable"
		resp.RetryAfterSeconds = 1
	}

	var windowErr *LaunchWindowConflictError
	if errors.As(err, &windowErr) {
		resp.ErrorCode = "launch_window_conflict"
		resp.BlockingConflicts = append([]LaunchConflict(nil), windowErr.Conflicts...)
		return
	}
	var placementErr *StartPlacementConflictError
	if errors.As(err, &placementErr) {
		resp.ErrorCode = "generator_placement_conflict"
		resp.BlockingConflicts = append([]LaunchConflict(nil), placementErr.Conflicts...)
		return
	}
	var capacityErr *CapacityShortfallError
	if errors.As(err, &capacityErr) {
		resp.ErrorCode = "capacity_shortfall"
		resp.CapacityAdvisory = capacityErr.Advisory
		resp.OverrideAvailable = true
		return
	}
	var browserDensityErr *BrowserDensityGateError
	if errors.As(err, &browserDensityErr) {
		resp.ErrorCode = "browser_density_release_gate"
		resp.CapacityAdvisory = browserDensityErr.Advisory
		return
	}
	var shakeoutErr *ScriptShakeoutGateError
	if errors.As(err, &shakeoutErr) {
		resp.ErrorCode = "script_shakeout_failed"
		resp.ScriptShakeout = shakeoutErr.Report
		resp.OverrideAvailable = true
		resp.CancelAvailable = true
		return
	}
	if resp.ErrorCode == "" {
		resp.ErrorCode = "start_rejected"
	}
}

func decodeGrantResponseError(testID string, resp *executeStartGrantResponse) error {
	if resp == nil {
		return &remoteGrantAdmissionUnavailableError{message: "missing start grant response from worker"}
	}
	msg := strings.TrimSpace(resp.ErrorMessage)
	switch resp.ErrorCode {
	case "":
		return nil
	case "recovery_spare_requires_pod_reservations":
		return &wrappedStartErrorMessage{sentinel: errRecoverySpareRequiresPodReservations, message: firstNonEmpty(msg, errRecoverySpareRequiresPodReservations.Error())}
	case "launch_window_conflict":
		return &LaunchWindowConflictError{Conflicts: append([]LaunchConflict(nil), resp.BlockingConflicts...)}
	case "generator_placement_conflict":
		return &StartPlacementConflictError{Conflicts: append([]LaunchConflict(nil), resp.BlockingConflicts...)}
	case "capacity_shortfall":
		return &CapacityShortfallError{TestID: testID, Advisory: resp.CapacityAdvisory, Message: msg}
	case "browser_density_release_gate":
		return &BrowserDensityGateError{TestID: testID, Advisory: resp.CapacityAdvisory, Message: msg}
	case "script_shakeout_failed":
		report := resp.ScriptShakeout
		if report == nil {
			report = &ScriptShakeoutReport{Passed: false, Summary: msg}
		}
		return &ScriptShakeoutGateError{TestID: testID, Report: report}
	case "start_admission_temporarily_unavailable":
		return &remoteGrantAdmissionUnavailableError{message: firstNonEmpty(msg, errStartAdmissionEvidenceStale.Error())}
	case "wrong_execution_slot":
		return &wrappedStartErrorMessage{sentinel: errWrongExecutionSlot, message: firstNonEmpty(msg, errWrongExecutionSlot.Error())}
	case "primary_slot_required":
		return &wrappedStartErrorMessage{sentinel: errPrimarySlotRequired, message: firstNonEmpty(msg, errPrimarySlotRequired.Error())}
	case "preparation_in_progress":
		return &wrappedStartErrorMessage{sentinel: errPreparationInProgress, message: firstNonEmpty(msg, errPreparationInProgress.Error())}
	case "preparation_aborted_term_rotation":
		return &wrappedStartErrorMessage{sentinel: errPreparationAbortedTermRotation, message: firstNonEmpty(msg, errPreparationAbortedTermRotation.Error())}
	case "no_usable_generator":
		return &wrappedStartErrorMessage{sentinel: errNoUsableGenerator, message: firstNonEmpty(msg, errNoUsableGenerator.Error())}
	case "execution_term_ended":
		return &wrappedStartErrorMessage{sentinel: errNotExecutionLeader, message: firstNonEmpty(msg, errNotExecutionLeader.Error())}
	case "slot_placement_conflict":
		return &wrappedStartErrorMessage{sentinel: errSlotPlacementConflict, message: firstNonEmpty(msg, errSlotPlacementConflict.Error())}
	case "deployment_lease_active":
		return &wrappedStartErrorMessage{sentinel: storage.ErrDeploymentLeaseActive, message: firstNonEmpty(msg, storage.ErrDeploymentLeaseActive.Error())}
	case "retryable_secret_requirement":
		return &startSecretRequirementError{message: firstNonEmpty(msg, "test secret requirements are not satisfied"), retryable: true}
	case "run_policy_configuration":
		return &wrappedStartErrorMessage{sentinel: errRunPolicyConfiguration, message: firstNonEmpty(msg, errRunPolicyConfiguration.Error())}
	case "stop_at_window_expired":
		return &wrappedStartErrorMessage{sentinel: errStopAtWindowExpired, message: firstNonEmpty(msg, errStopAtWindowExpired.Error())}
	default:
		if msg == "" {
			msg = "remote worker refused start grant"
		}
		return errors.New(msg)
	}
}

func (tr *TestRunner) setTestIntendedSlotBestEffort(ctx context.Context, testID string, intendedSlot int, term executionLeaseTerm) {
	if tr == nil || tr.testStore == nil || !tr.durableExecutionFence || strings.TrimSpace(testID) == "" || intendedSlot < 0 {
		return
	}
	store, ok := tr.testStore.(intendedSlotStore)
	if !ok {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var updated bool
	err := tr.trackDurableWrite(func() error {
		var writeErr error
		updated, writeErr = store.SetTestIntendedSlot(ctx, testID, intendedSlot, term.ownerID, term.generation)
		return writeErr
	})
	if err == nil && updated {
		tr.mu.Lock()
		if cur := tr.tests[testID]; cur != nil {
			ps := managedTestEffectivePlacementState(cur)
			if ps == "unbound" || ps == "bound_idle" {
				cur.intendedSlot = intendedSlot
			}
		}
		tr.mu.Unlock()
	}
}

func (tr *TestRunner) markTestWaitingForControllerCapacity(testID string, intendedSlot int, expectedTerm *executionLeaseTerm) error {
	if tr == nil {
		return nil
	}
	pinned, pinErr := tr.resolveTestSlotConstraint(testID)
	leaveSlotZero := pinErr == nil && canLeavePrimarySlotZero(pinned, tr.effectiveScaleOutMaxSlots())
	reason := "waiting for controller capacity"
	if !leaveSlotZero {
		reason = "waiting for peak pod capacity: primary slot 0 at capacity"
		if pinned != nil && *pinned == 0 {
			intendedSlot = 0
		}
	}
	tr.mu.Lock()
	resolvedID := tr.resolveRefKeyLocked(testID)
	test := tr.tests[resolvedID]
	if test == nil {
		tr.mu.Unlock()
		return fmt.Errorf("test not found: %s", testID)
	}
	if err := tr.markTestPendingLockedWithExpectedTerm(test, reason, expectedTerm); err != nil {
		tr.mu.Unlock()
		return err
	}
	tr.mu.Unlock()
	if expectedTerm != nil {
		tr.setTestIntendedSlotBestEffort(context.Background(), resolvedID, intendedSlot, *expectedTerm)
	} else if term, err := tr.captureExecutionLeaseTerm(); err == nil {
		tr.setTestIntendedSlotBestEffort(context.Background(), resolvedID, intendedSlot, term)
	}
	return nil
}

func (tr *TestRunner) notifyPrimaryPromotionWake(testID string, reason string) {
	tr.notifyPrimaryPromotionWakeWithTerminalError(testID, reason, "")
}

func (tr *TestRunner) notifyPrimaryPromotionWakeWithTerminalError(testID string, reason string, terminalError string) {
	tr.notifyPrimaryPromotionWakeWithGrantTerminalError(testID, "", reason, terminalError)
}

func (tr *TestRunner) notifyPrimaryPromotionWakeWithGrantTerminalError(testID, grantID, reason, terminalError string) {
	tr.notifyPrimaryPromotionWakeWithGrantDetails(testID, grantID, reason, "", "", terminalError)
}

func (tr *TestRunner) notifyPrimaryPromotionWakeWithPendingReason(testID, reason, pendingReason string) {
	tr.notifyPrimaryPromotionWakeWithGrantPendingReason(testID, "", reason, pendingReason)
}

func (tr *TestRunner) notifyPrimaryPromotionWakeWithGrantPendingReason(testID, grantID, reason, pendingReason string) {
	tr.notifyPrimaryPromotionWakeWithGrantDetails(testID, grantID, reason, "", pendingReason, "")
}

func (tr *TestRunner) notifyPrimaryPromotionWakeWithGrantDetails(testID, grantID, reason, waitKind, pendingReason, terminalError string) {
	if tr == nil {
		return
	}
	tr.sendPrimaryPromotionWakeRequest(promotionWakeRequest{
		TestID:        testID,
		GrantID:       strings.TrimSpace(grantID),
		ExecutionSlot: tr.runnerExecutionSlot(),
		Reason:        reason,
		WaitKind:      strings.TrimSpace(waitKind),
		PendingReason: strings.TrimSpace(pendingReason),
		TerminalError: strings.TrimSpace(terminalError),
	})
}

func (tr *TestRunner) sendPrimaryPromotionWakeRequest(req promotionWakeRequest) {
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() < 1 || tr.peerCommandCaller == nil {
		return
	}
	if req.ExecutionSlot <= 0 {
		req.ExecutionSlot = tr.runnerExecutionSlot()
	}
	go func() {
		backoffs := []time.Duration{0, 100 * time.Millisecond, 250 * time.Millisecond}
		for attempt, delay := range backoffs {
			if delay > 0 {
				timer := time.NewTimer(delay)
				timerC := timer.C
				<-timerC
				timer.Stop()
			}
			tr.mu.RLock()
			shuttingDown := tr.shuttingDown
			tr.mu.RUnlock()
			if shuttingDown || !tr.holdsExecutionLeadership() {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			var resp map[string]any
			status, err := tr.peerCommandCaller(ctx, 0, "promotion-wake", req, &resp, internalCommandMaxBodyBytes)
			cancel()
			if err == nil && status < http.StatusInternalServerError && status != http.StatusServiceUnavailable {
				return
			}
			if attempt+1 == len(backoffs) {
				slog.Warn("worker promotion-wake notification to primary failed after retries", "test_id", req.TestID, "reason", req.Reason, "status", status, "error", err)
			}
		}
	}()
}

func (tr *TestRunner) notifyPrimaryMirrorWake() {
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() < 1 || tr.peerCommandCaller == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var resp map[string]any
		_, _ = tr.peerCommandCaller(ctx, 0, "mirror-wake", map[string]any{}, &resp, internalCommandMaxBodyBytes)
	}()
}

func (tr *TestRunner) refreshTestProjectionFromStore(id string) {
	if tr == nil || tr.testStore == nil || strings.TrimSpace(id) == "" {
		return
	}
	readSeq := tr.grantStateSeq.Load()
	rec, err := tr.testStore.GetTest(id)
	if err != nil || rec == nil {
		return
	}
	tr.testReloadMu.Lock()
	defer tr.testReloadMu.Unlock()
	_, _ = tr.applyStoredTestRecordsLocked(
		[]*storage.TestRecord{rec},
		storedTestApplyScope{
			limitDeletes:         true,
			readRefresh:          true,
			grantStateReadSeq:    readSeq,
			hasGrantStateReadSeq: true,
		},
		tr.holdsExecutionLeadership(),
		tr.currentExecutionFenceToken(),
	)
}

func (tr *TestRunner) testStreamRequiresFanout(testID string) bool {
	if tr == nil {
		return false
	}
	if !tr.holdsExecutionLeadership() {
		return true
	}
	ownSlot := tr.runnerExecutionSlot()
	tr.mu.RLock()
	cur := tr.tests[tr.resolveRefKeyLocked(testID)]
	need := cur != nil && managedTestEffectiveOwnerSlot(cur) != ownSlot
	tr.mu.RUnlock()
	return need
}

func (tr *TestRunner) notifyFanoutStateChanged() {
	if tr == nil {
		return
	}
	tr.mu.RLock()
	hook := tr.fanoutStateChanged
	tr.mu.RUnlock()
	if hook != nil {
		hook()
	}
}

func overlayTestStatusRank(status string) int {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "QUEUED", "PENDING", "SCHEDULED", "RESERVED":
		return 1
	case "SHAKEOUT", "SHAKEOUT_REVIEW":
		return 2
	case "INITIALIZING":
		return 3
	case "RUNNING", "PAUSED":
		return 4
	case "STOPPING":
		return 5
	case "COMPLETE", "FAILED", "ABORTED", "CANCELLED":
		return 6
	default:
		return 0
	}
}

func (tr *TestRunner) applyRemoteWorkerTestOverlay(testID string, remoteTest *ManagedTest) {
	if tr == nil || remoteTest == nil || strings.TrimSpace(testID) == "" {
		return
	}
	updated := false
	tr.mu.Lock()
	cur := tr.tests[testID]
	if cur != nil && !isTerminalTestStatus(cur.Status) {
		prevStatus := cur.Status
		curRank := overlayTestStatusRank(cur.Status)
		remoteStatus := strings.TrimSpace(remoteTest.Status)
		remoteRank := overlayTestStatusRank(remoteStatus)
		if remoteStatus == "" || remoteRank >= curRank {
			updated = true
			if remoteStatus != "" {
				cur.Status = remoteTest.Status
			}
			if !strings.EqualFold(strings.TrimSpace(prevStatus), strings.TrimSpace(cur.Status)) &&
				cur.durableExecutionGeneration > 0 && !isTerminalTestStatus(cur.Status) {
				cur.grantStateSeq = tr.grantStateSeq.Add(1)
			}
			cur.Error = remoteTest.Error
			if remoteTest.StartedAt != nil {
				cur.StartedAt = cloneTimePtr(remoteTest.StartedAt)
			}
			if remoteTest.EndedAt != nil {
				cur.EndedAt = cloneTimePtr(remoteTest.EndedAt)
			}
			if remoteTest.PendingSince != nil {
				cur.PendingSince = cloneTimePtr(remoteTest.PendingSince)
			}
			cur.PendingReason = remoteTest.PendingReason
			if len(remoteTest.GeneratorShards) > 0 {
				cur.GeneratorShards = append([]GeneratorShardSummary(nil), remoteTest.GeneratorShards...)
			}
		}
	}
	tr.mu.Unlock()
	if updated {
		tr.notifyFanoutStateChanged()
	}
}

func (tr *TestRunner) tryRelayRemoteStopFromPrimary(ctx context.Context, id string, abortReason string, actor testCreationActor, forceAbort bool) (bool, error) {
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() != 0 || tr.peerCommandCaller == nil {
		return false, nil
	}
	tr.refreshTestProjectionFromStore(id)
	tr.mu.RLock()
	resolvedID := tr.resolveRefKeyLocked(id)
	test := tr.tests[resolvedID]
	if test == nil {
		tr.mu.RUnlock()
		return false, nil
	}
	slot := test.executionSlot
	ps := managedTestEffectivePlacementState(test)
	terminal := isTerminalTestStatus(test.Status)
	tr.mu.RUnlock()
	if slot < 1 || ps != "in_window" || terminal {
		return false, nil
	}
	mode := "stop"
	if abortReason != "" {
		mode = "abort_ci"
	} else if forceAbort {
		mode = "abort"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
		Code  string `json:"code,omitempty"`
	}
	status, err := tr.peerCommandCaller(ctx, slot, "stop-test", stopTestPeerCommandRequest{
		TestID: resolvedID,
		Mode:   mode,
		Reason: abortReason,
		Actor:  actor,
	}, &resp, internalCommandMaxBodyBytes)
	tr.refreshTestProjectionFromStore(resolvedID)
	if err != nil {
		return true, &remoteStopUnavailableError{err: err}
	}
	if status >= http.StatusBadRequest {
		msg := firstNonEmpty(strings.TrimSpace(resp.Error), fmt.Sprintf("remote stop-test on slot %d returned HTTP %d", slot, status))
		code := strings.TrimSpace(resp.Code)
		if code == "owner_slot_mismatch" || status == http.StatusConflict {
			tr.mu.RLock()
			refreshed := tr.tests[resolvedID]
			convergedToPrimaryOrTerminal := refreshed != nil &&
				(isTerminalTestStatus(refreshed.Status) ||
					(managedTestEffectiveOwnerSlot(refreshed) == 0 &&
						(isPreExecutionTestStatus(refreshed.Status) ||
							strings.EqualFold(strings.TrimSpace(refreshed.Status), "RESERVED") ||
							strings.EqualFold(strings.TrimSpace(refreshed.Status), "SCHEDULED"))))
			tr.mu.RUnlock()
			if convergedToPrimaryOrTerminal {
				return false, nil
			}
			return true, &wrappedStartErrorMessage{sentinel: errWrongExecutionSlot, message: msg}
		}
		switch code {
		case "run_stop_record_retry":
			return true, &wrappedStartErrorMessage{sentinel: errRunAdoptionHoldStopRetry, message: msg}
		case "test_lifecycle_transition_in_progress":
			return true, &wrappedStartErrorMessage{sentinel: errStartAdmissionEvidenceStale, message: msg}
		case "not_execution_leader":
			return true, &wrappedStartErrorMessage{sentinel: errNotExecutionLeader, message: msg}
		}
		if status == http.StatusServiceUnavailable {
			return true, &remoteStopUnavailableError{err: errors.New(msg)}
		}
		return true, errors.New(msg)
	}
	return true, nil
}

func (tr *TestRunner) resolveTestIDByRef(id string) string {
	if tr == nil {
		return id
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return tr.resolveRefKeyLocked(id)
}

func (tr *TestRunner) remoteWorkerInWindowLeaseActiveState(ctx context.Context, slot int, expectedGen uint64) (bool, error) {
	if tr == nil || !tr.scaleOutEnabled || slot < 1 || slot == tr.runnerExecutionSlot() || tr.testStore == nil {
		return false, nil
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil || leaseName == "" {
		return false, nil //nolint:nilerr // non-worker slot has no lease name
	}
	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, ok := tr.testStore.(leaseReader)
	if !ok || reader == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		state   storage.SchedulerLeaseState
		found   bool
		readErr error
	)
	_ = tr.trackDurableWrite(func() error {
		state, found, readErr = reader.SchedulerLeaseStateContext(ctx, leaseName)
		return readErr
	})
	if readErr != nil {
		return false, readErr
	}
	active := found && !state.Expired && strings.TrimSpace(state.OwnerID) != "" && state.Generation > 0 &&
		(expectedGen == 0 || state.Generation == expectedGen)
	return active, nil
}

// remoteWorkerInWindowTermEnded reports whether the worker term (slot,
// expectedGen) that stamped an in-window pre-execution row has ended for
// good, so the primary may reclaim the row (SO-65). A term that has merely
// expired has not ended: its owner may still renew it in place. Once it has
// been expired for longer than the fence headroom, this ends it first with
// TerminateExpiredSchedulerLeaseTerm, the operation grant voids use, so the
// owner can no longer revive it. The storage reclaim verifies the term is
// ended in its own transaction. With expectedGen 0 the term is the row's
// current one. Any read error, or a store without these operations, reports
// not ended.
func (tr *TestRunner) remoteWorkerInWindowTermEnded(ctx context.Context, slot int, expectedGen uint64) (bool, error) {
	if tr == nil || !tr.scaleOutEnabled || slot < 1 || slot == tr.runnerExecutionSlot() || tr.testStore == nil {
		return false, nil
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(slot)
	if err != nil || leaseName == "" {
		return false, nil //nolint:nilerr // non-worker slot has no lease name
	}
	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, ok := tr.testStore.(leaseReader)
	if !ok || reader == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		state   storage.SchedulerLeaseState
		found   bool
		readErr error
	)
	_ = tr.trackDurableWrite(func() error {
		state, found, readErr = reader.SchedulerLeaseStateContext(ctx, leaseName)
		return readErr
	})
	if readErr != nil {
		return false, readErr
	}
	if !found || strings.TrimSpace(state.OwnerID) == "" {
		return true, nil
	}
	if expectedGen > 0 && state.Generation != expectedGen {
		return true, nil
	}
	if !state.Expired || state.ExpiresAt.IsZero() || state.Generation == 0 {
		return false, nil
	}
	headroom := 2 * time.Second
	if tr.leadership != nil {
		headroom = tr.leadership.fenceHeadroom()
	}
	if time.Now().UTC().Before(state.ExpiresAt.Add(headroom)) {
		return false, nil
	}
	termStore, ok := tr.testStore.(expiredLeaseTerminationStore)
	if !ok || termStore == nil {
		return false, nil
	}
	var (
		terminated bool
		termErr    error
	)
	_ = tr.trackDurableWrite(func() error {
		terminated, termErr = termStore.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName, state.OwnerID, state.Generation, headroom)
		return termErr
	})
	if termErr != nil {
		return false, termErr
	}
	return terminated, nil
}

func (tr *TestRunner) isRemoteWorkerInWindowLeaseActive(ctx context.Context, slot int) bool {
	active, err := tr.remoteWorkerInWindowLeaseActiveState(ctx, slot, 0)
	return err == nil && active
}

func (tr *TestRunner) issueGrantForRemoteSlot(
	ctx context.Context,
	id string,
	candidate slotPlacementCandidate,
	opts StartTestOptions,
	primaryTerm executionLeaseTerm,
) (*executeStartGrantRequest, *ManagedTest, error) {
	if candidate.Slot < 1 {
		return nil, nil, fmt.Errorf("remote grant requires slot >= 1, got %d", candidate.Slot)
	}
	if err := tr.validateExpectedStartTerm(&primaryTerm); err != nil {
		return nil, nil, err
	}
	id = tr.resolveTestIDByRef(id)
	if err := tr.validateRetiredExecution(id, opts.PreparationID); err != nil {
		return nil, nil, err
	}
	if err := tr.checkManagedTestArchivedExecutionByID(id); err != nil {
		return nil, nil, err
	}
	if err := tr.validateCIRunPolicyForStart(id); err != nil {
		return nil, nil, err
	}
	if err := tr.validateStartSecretRequirements(id); err != nil {
		return nil, nil, err
	}
	if err := tr.refreshTestCapacityBindingFromStore(id); err != nil {
		return nil, nil, err
	}

	var preflightErr error
	var blocked bool
	var grantReq *executeStartGrantRequest
	var grantedTest *ManagedTest

	for attempt := 0; attempt < startAdmissionPhaseAttempts; attempt++ {
		if err := tr.validateExpectedStartTerm(&primaryTerm); err != nil {
			return nil, nil, err
		}
		now := time.Now().UTC()
		evidence, evErr := tr.loadStartLaunchEvidence(id, now)
		if evErr != nil {
			return nil, nil, evErr
		}
		if err := tr.validateCIRunPolicyForStartAtProjectRevision(id, evidence.launchWindow.projectQuota.updatedAt); err != nil {
			preflightErr = err
			if errors.Is(err, errStartAdmissionEvidenceStale) {
				continue
			}
			return nil, nil, err
		}

		tr.mu.Lock()
		test, ok := tr.tests[id]
		if !ok || test == nil {
			tr.mu.Unlock()
			return nil, nil, fmt.Errorf("test not found: %s", id)
		}
		if err := tr.validateGeneratorLossTolerance(test.Assignment); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if err := validateExpectedStartRecoveryIdentityLocked(test, opts); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if !testexecIsStartable(test.Status) {
			err := fmt.Errorf("test is %s and cannot be started", test.Status)
			tr.mu.Unlock()
			return nil, nil, err
		}
		ps := managedTestEffectivePlacementState(test)
		if ps == "granted" {
			tr.mu.Unlock()
			if !tr.reconcileStaleRemoteGrantForTest(ctx, id, primaryTerm) && attempt+1 < startAdmissionPhaseAttempts {
				continue
			}
			return nil, nil, &remoteGrantAdmissionUnavailableError{
				message: fmt.Sprintf("start grant for test %s is still in flight on worker slot; retry shortly", id),
			}
		}
		if ps != "unbound" && ps != "bound_idle" {
			err := fmt.Errorf("test placement_state %q cannot accept a new grant", ps)
			tr.mu.Unlock()
			return nil, nil, err
		}
		if strings.TrimSpace(test.inFlightGrantToken) != "" || test.inFlightGrantReservationVUsers > 0 {
			tr.mu.Unlock()
			return nil, nil, &remoteGrantAdmissionUnavailableError{
				message: fmt.Sprintf("start grant for test %s is already being issued; retry shortly", id),
			}
		}
		if test.passiveOperationToken != "" {
			tr.mu.Unlock()
			preflightErr = errStartAdmissionEvidenceStale
			if attempt+1 < startAdmissionPhaseAttempts {
				continue
			}
			return nil, nil, errStartAdmissionEvidenceStale
		}
		if test.preparationID != "" && !opts.prepareOnly && opts.PreparationID == "" {
			tr.mu.Unlock()
			return nil, nil, errPreparationInProgress
		}
		if test.runtimeHydrationError != "" {
			tr.mu.Unlock()
			return nil, nil, fmt.Errorf("test runtime could not be restored: %s", test.runtimeHydrationError)
		}
		if err := tr.projectDeletionErrorLocked(test.ProjectID); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if err := recoverySpareSettingsError(test, tr.settings); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		for index, group := range test.groupSpecs {
			if issues := launchReviewGateIssues(group.Script); len(issues) > 0 {
				tr.mu.Unlock()
				return nil, nil, fmt.Errorf("group[%d]: %s", index, strings.Join(issues, "; "))
			}
		}
		if err := tr.validateStartLaunchEvidenceFenceLocked(evidence); err != nil {
			tr.mu.Unlock()
			preflightErr = err
			if errors.Is(err, errStartAdmissionEvidenceStale) {
				continue
			}
			return nil, nil, err
		}
		test.expectedProjectUpdatedAt = evidence.launchWindow.projectQuota.updatedAt
		test.expectedStartAdmissionRevision = evidence.startAdmissionRevision
		if err := stopAtStartWindowError(test, now); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if err := stopAtProjectMaxDurationError(test, now, evidence.launchWindow.projectQuota); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if err := startLaunchEvidenceRetryError(test, now, evidence.launchWindow); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		if !opts.SkipLaunchWindowPreflight {
			if err := tr.launchStartWindowErrorWithEvidenceLocked(test, now, id, opts.excludeScheduleID, evidence.launchWindow); err != nil {
				tr.mu.Unlock()
				return nil, nil, err
			}
		}
		if err := tr.launchTimeslotRevalidationErrorWithEvidenceLocked(test, now, evidence.launchWindow); err != nil {
			tr.mu.Unlock()
			return nil, nil, err
		}
		quota, quotaOK := evidence.launchWindow.projectQuota.quotaFor(test)
		quotaBlocked, reason := true, "waiting for project quota evidence to be refreshed"
		if quotaOK {
			activeSlots, reservationErr := boundTimeslotsActiveAtFromEvidence(evidence.launchWindow, now)
			quotaBlocked, reason = tr.evaluateQuotaBlockWithTimeslotsAndProjectQuotaForPlacementLocked(
				test, "", now, activeSlots, reservationErr, quota, false,
			)
		}
		if quotaBlocked && tr.deviceAppUploads[test.ID] == nil {
			if opts.prepareOnly {
				tr.mu.Unlock()
				return nil, nil, fmt.Errorf("%w: %s", errPreparationCapacityUnavailable, reason)
			}
			authSnap := cloneQueuedStartAuthorization(test.StartAuthorization)
			actorSnap, actorChanged := applyTestStartedByActor(test, opts.actor)
			applyRequestedStartAuthorizations(test, opts, now)
			if err := tr.markTestPendingLockedWithExpectedTerm(test, reason, &primaryTerm); err != nil {
				test.StartAuthorization = authSnap
				if actorChanged {
					restoreTestStartedByActor(test, actorSnap)
				}
				tr.mu.Unlock()
				return nil, nil, err
			}
			tr.mu.Unlock()
			tr.setTestIntendedSlotBestEffort(ctx, id, candidate.Slot, primaryTerm)
			return nil, nil, nil
		}
		// The worker's shakeout opens device sessions: this controller
		// uploads their app before it grants the slot.
		if parked, err := tr.parkForDeviceAppUploadLocked(test, opts, &primaryTerm); err != nil || parked {
			tr.mu.Unlock()
			return nil, nil, err
		}

		// Snapshot grant inputs under lock and stage in-flight capacity reservation.
		ceiling := tr.admissionQuotaVUsers(test)
		poolID := testAssignedPoolID(test)
		startAt := calendarTestStart(test)
		if startAt.IsZero() || ((test.StartedAt == nil || test.StartedAt.IsZero()) && startAt.Before(now)) {
			startAt = now
		}
		window := launchWindowForTestAt(test, startAt, now)
		var windowEndPtr *time.Time
		if !window.OpenEnded && !window.EndAt.IsZero() {
			t := window.EndAt.UTC()
			windowEndPtr = &t
		}
		recGens := make([]string, 0, len(test.GeneratorShards))
		for _, shard := range test.GeneratorShards {
			if t := strings.TrimSpace(shard.Target); t != "" {
				recGens = append(recGens, t)
			}
		}
		grantID := uuid.NewString()
		startedSubj, startedName := startAuthorizationActor(test, opts.actor)
		effectiveOpts := startOptionsWithAuthorization(test, opts)
		authTemp := &ManagedTest{
			CapacityAdvisory:     test.CapacityAdvisory,
			ScriptShakeout:       test.ScriptShakeout,
			Error:                test.Error,
			StartAuthorization:   cloneQueuedStartAuthorization(test.StartAuthorization),
			StartedBySubject:     test.StartedBySubject,
			StartedByDisplayName: test.StartedByDisplayName,
			CreatedBySubject:     test.CreatedBySubject,
			CreatedByDisplayName: test.CreatedByDisplayName,
		}
		applyRequestedStartAuthorizations(authTemp, opts, now)
		grantAuth := cloneQueuedStartAuthorization(authTemp.StartAuthorization)
		if grantAuth != nil {
			grantAuth.LastGrantOutcome = nil
			if isEmptyQueuedStartAuthorization(grantAuth) {
				grantAuth = nil
			}
		}
		if effectiveOpts.OverrideCapacityShortfall || effectiveOpts.OverrideScriptShakeoutError || opts.SkipLaunchWindowPreflight {
			if grantAuth == nil {
				grantAuth = &QueuedStartAuthorization{}
			}
			grantAuth.GrantStartOptions = &GrantStartOptionsSnapshot{
				GrantID:                     grantID,
				OverrideCapacityShortfall:   effectiveOpts.OverrideCapacityShortfall,
				OverrideScriptShakeoutError: effectiveOpts.OverrideScriptShakeoutError,
				SkipLaunchWindowPreflight:   opts.SkipLaunchWindowPreflight,
			}
		}
		grantAttemptToken := uuid.NewString()
		test.inFlightGrantToken = grantAttemptToken
		test.inFlightGrantReservationVUsers = ceiling
		grantInput := storage.TestStartGrantInput{
			TestID:                   test.ID,
			RefKey:                   test.RefKey,
			ProjectID:                test.ProjectID,
			StartTime:                test.CreatedAt,
			TargetSlot:               candidate.Slot,
			GrantOwnerID:             candidate.OwnerID,
			GrantGeneration:          candidate.Generation,
			GrantID:                  grantID,
			ReservedVUsers:           ceiling,
			PoolID:                   poolID,
			RecommendedGenerators:    recGens,
			WindowStartAt:            window.StartAt,
			WindowEndAt:              windowEndPtr,
			GlobalMaxConcurrentTests: tr.settings.General.MaxConcurrentTests,
			PersistStartMetadata:     true,
			StartAuthorization:       grantAuth,
			StartedBySubject:         startedSubj,
			StartedByDisplayName:     startedName,
		}
		tr.mu.Unlock()

		grantStore, ok := tr.testStore.(grantIssuanceStore)
		if !ok {
			tr.clearInFlightGrantReservationVUsers(id, grantAttemptToken)
			return nil, nil, errors.New("durable start grant storage is unavailable")
		}
		var (
			held     bool
			quotaRes *storage.TestQuotaReservation
			grantErr error
		)
		_ = tr.trackDurableWrite(func() error {
			held, quotaRes, grantErr = grantStore.IssueTestStartGrantIfLeaseHeld(ctx, primaryTerm.ownerID, primaryTerm.generation, grantInput)
			return grantErr
		})
		if grantErr != nil {
			var qErr *storage.TestQuotaExceededError
			if errors.As(grantErr, &qErr) {
				tr.mu.Lock()
				cur := tr.tests[id]
				if cur == nil || cur.inFlightGrantToken != grantAttemptToken {
					tr.mu.Unlock()
					if cur == nil {
						return nil, nil, sql.ErrNoRows
					}
					return nil, nil, errStartAdmissionEvidenceStale
				}
				cur.inFlightGrantToken = ""
				cur.inFlightGrantReservationVUsers = 0
				if !testexecIsStartable(cur.Status) {
					tr.mu.Unlock()
					return nil, nil, errStartAdmissionEvidenceStale
				}
				authSnap := cloneQueuedStartAuthorization(cur.StartAuthorization)
				actorSnap, actorChanged := applyTestStartedByActor(cur, opts.actor)
				applyRequestedStartAuthorizations(cur, opts, now)
				// Show the queue's plain quota wording, not the ledger's
				// point-in-time counts; the raw refusal goes to the log.
				deferReason := pendingQuotaDeferralReason(qErr)
				slog.Info("start grant deferred by the quota ledger", "test_id", id, "reason", qErr.Reason)
				cur.promotionQuotaDeferralReason = deferReason
				if err := tr.markTestPendingLockedWithExpectedTerm(cur, deferReason, &primaryTerm); err != nil {
					cur.StartAuthorization = authSnap
					if actorChanged {
						restoreTestStartedByActor(cur, actorSnap)
					}
					tr.mu.Unlock()
					return nil, nil, err
				}
				tr.mu.Unlock()
				tr.setTestIntendedSlotBestEffort(ctx, id, candidate.Slot, primaryTerm)
				return nil, nil, nil
			}
			tr.clearInFlightGrantReservationVUsers(id, grantAttemptToken)
			if errors.Is(grantErr, storage.ErrTestGrantConflict) {
				msg := grantErr.Error()
				switch {
				case strings.Contains(msg, "is pinned to slot"):
					return nil, nil, fmt.Errorf("%w: %w", errSlotPlacementConflict, grantErr)
				case strings.Contains(msg, "incarnation start_time changed"), strings.Contains(msg, "ref_key mismatch"):
					return nil, nil, fmt.Errorf("%w: %w", storage.ErrTestStartIdentityChanged, grantErr)
				default:
					return nil, nil, errors.Join(errStartAdmissionEvidenceStale, grantErr)
				}
			}
			if !errors.Is(grantErr, sql.ErrNoRows) {
				return nil, nil, errors.Join(errStartAdmissionEvidenceStale, grantErr)
			}
			return nil, nil, grantErr
		}
		if !held {
			tr.clearInFlightGrantReservationVUsers(id, grantAttemptToken)
			return nil, nil, errNotExecutionLeader
		}

		tr.mu.Lock()
		cur := tr.tests[id]
		if cur == nil || cur.inFlightGrantToken != grantAttemptToken || !testexecIsStartable(cur.Status) {
			if cur != nil && cur.inFlightGrantToken == grantAttemptToken {
				cur.inFlightGrantToken = ""
				cur.inFlightGrantReservationVUsers = 0
			}
			tr.mu.Unlock()
			var (
				voidHeld, voided bool
				voidErr          error
			)
			_ = tr.trackDurableWrite(func() error {
				voidHeld, voided, voidErr = grantStore.VoidTestStartGrantIfLeaseHeld(context.Background(), primaryTerm.ownerID, primaryTerm.generation, id, grantID, false)
				return voidErr
			})
			if voidErr != nil || !voidHeld || !voided {
				slog.Warn("failed to void grant after local test state changed", "test_id", id, "grant_id", grantID, "held", voidHeld, "voided", voided, "error", voidErr)
			}
			tr.refreshTestProjectionFromStore(id)
			return nil, nil, errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("test %s changed while start grant %s was being committed", id, grantID))
		}
		cur.inFlightGrantToken = ""
		cur.inFlightGrantReservationVUsers = 0
		cur.placementState = "granted"
		cur.intendedSlot = candidate.Slot
		cur.grantSlot = candidate.Slot
		cur.grantOwnerID = candidate.OwnerID
		cur.grantGeneration = candidate.Generation
		cur.grantID = grantID
		cur.grantStateSeq = tr.grantStateSeq.Add(1)
		recordObservedGrantIDLocked(cur, grantID)
		cur.StartAuthorization = cloneQueuedStartAuthorization(grantAuth)
		if startedSubj != "" {
			cur.StartedBySubject = startedSubj
			cur.StartedByDisplayName = startedName
		}
		if quotaRes != nil {
			cur.reservedVUsers = quotaRes.ReservedVUsers
			if !hasBoundCapacityTimeslot(cur) {
				cur.CapacityWindowStartAt = cloneTimePtr(&quotaRes.WindowStartAt)
				cur.CapacityWindowEndAt = cloneTimePtr(quotaRes.WindowEndAt)
			}
			cur.reservedWindowEndAt = cloneTimePtr(quotaRes.WindowEndAt)
		} else {
			cur.reservedVUsers = ceiling
			if !hasBoundCapacityTimeslot(cur) {
				cur.CapacityWindowStartAt = cloneTimePtr(&window.StartAt)
				cur.CapacityWindowEndAt = cloneTimePtr(windowEndPtr)
			}
			cur.reservedWindowEndAt = cloneTimePtr(windowEndPtr)
		}
		grantedTest = cur
		tr.mu.Unlock()
		tr.notifyFanoutStateChanged()

		grantReq = &executeStartGrantRequest{
			TestID:                      id,
			GrantID:                     grantID,
			GrantSlot:                   candidate.Slot,
			GrantOwnerID:                candidate.OwnerID,
			GrantGeneration:             candidate.Generation,
			OverrideCapacityShortfall:   effectiveOpts.OverrideCapacityShortfall,
			OverrideScriptShakeoutError: effectiveOpts.OverrideScriptShakeoutError,
			SkipLaunchWindowPreflight:   opts.SkipLaunchWindowPreflight,
			ExcludeScheduleID:           opts.excludeScheduleID,
			IssuedAt:                    atMicrosecond(now.UTC()),
			Actor:                       opts.actor,
		}
		break
	}
	if blocked {
		return nil, nil, nil
	}
	if preflightErr != nil {
		return nil, nil, preflightErr
	}
	return grantReq, grantedTest, nil
}

func testexecIsStartable(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "QUEUED", "PENDING", "SCHEDULED", "RESERVED", "SHAKEOUT_REVIEW":
		return true
	default:
		return false
	}
}

func (tr *TestRunner) dispatchRemoteStartGrantAndHandleVerdict(
	ctx context.Context,
	req *executeStartGrantRequest,
	primaryTerm executionLeaseTerm,
) error {
	_, err := tr.dispatchRemoteStartGrantWithFallback(ctx, req, primaryTerm, nil)
	return err
}

func (tr *TestRunner) dispatchRemoteStartGrantWithFallback(
	ctx context.Context,
	req *executeStartGrantRequest,
	primaryTerm executionLeaseTerm,
	canFallbackToOtherSlot func(slot int) bool,
) (bool, error) {
	if tr == nil || req == nil {
		return false, nil
	}
	if tr.peerCommandCaller == nil {
		return false, &remoteGrantAdmissionUnavailableError{message: "peer command caller unavailable for remote start grant"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rpcCtx, cancel := context.WithTimeout(ctx, forwardedPeerWriteMinWindow+15*time.Second)
	defer cancel()

	var resp executeStartGrantResponse
	status, err := tr.peerCommandCaller(rpcCtx, req.GrantSlot, "execute-start-grant", req, &resp, executeStartGrantMaxResponseBytes)
	if err != nil {
		// Strict No-Void-On-Timeout rule: never void 'granted' on timeout or transport error.
		tr.sendBestEffortGrantWake(req.GrantSlot, req.TestID, req.GrantID)
		tr.refreshTestProjectionFromStore(req.TestID)
		return false, &remoteGrantAdmissionUnavailableError{
			message: fmt.Sprintf("worker slot %d timed out or could not be reached for grant %s: %v", req.GrantSlot, req.GrantID, err),
			cause:   err,
		}
	}
	// Only a 2xx answer is the worker's verdict. The worker handler answers
	// every outcome with 200; a non-2xx answer came from the peer layer or a
	// rejected request, and its JSON body is never read as a commit or a
	// verified refusal (which would void the grant).
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		tr.sendBestEffortGrantWake(req.GrantSlot, req.TestID, req.GrantID)
		tr.refreshTestProjectionFromStore(req.TestID)
		return false, &remoteGrantAdmissionUnavailableError{
			message: fmt.Sprintf("worker slot %d returned status %d for grant %s", req.GrantSlot, status, req.GrantID),
		}
	}

	if !resp.CommittedInWindow && (resp.ErrorCode == "start_admission_temporarily_unavailable" || resp.ErrorCode == "execution_term_ended") {
		tr.sendBestEffortGrantWake(req.GrantSlot, req.TestID, req.GrantID)
		tr.refreshTestProjectionFromStore(req.TestID)
		return false, &remoteGrantAdmissionUnavailableError{
			message: firstNonEmpty(resp.ErrorMessage, fmt.Sprintf("worker slot %d admission unavailable for grant %s (%s)", req.GrantSlot, req.GrantID, resp.ErrorCode)),
		}
	}

	if resp.RefusedPreWindow && !resp.CommittedInWindow {
		// Verified peer refusal before entering window: safe to void the grant cleanly.
		held, _, voidErr := tr.voidVerifiedGrantRefusal(context.Background(), req.TestID, req.GrantID, primaryTerm)
		if !held && tr.testStore != nil {
			if _, hasGrantStore := tr.testStore.(grantIssuanceStore); hasGrantStore {
				if voidErr != nil {
					return false, &remoteGrantAdmissionUnavailableError{message: voidErr.Error(), cause: voidErr}
				}
				return false, errNotExecutionLeader
			}
		}
		if voidErr != nil {
			return false, &remoteGrantAdmissionUnavailableError{message: voidErr.Error(), cause: voidErr}
		}
		tr.refreshTestProjectionFromStore(req.TestID)
		tr.mu.RLock()
		stillGranted := managedTestEffectivePlacementState(tr.tests[req.TestID]) == "granted"
		tr.mu.RUnlock()
		if stillGranted {
			return false, &remoteGrantAdmissionUnavailableError{
				message: fmt.Sprintf("start grant %s for test %s remained granted after refusal void attempt", req.GrantID, req.TestID),
			}
		}
		deferReason := strings.TrimSpace(resp.DeferToPendingReason)
		if resp.ErrorCode == "no_usable_generator" {
			tr.setSlotGeneratorWaitBackoff(req.GrantSlot)
		} else if deferReason != "" {
			tr.setSlotPodCapacityWaitBackoff(req.GrantSlot)
		}
		if (resp.ErrorCode == "no_usable_generator" || deferReason != "") && canFallbackToOtherSlot != nil && canFallbackToOtherSlot(req.GrantSlot) {
			return true, nil
		}
		if resp.ErrorCode == "no_usable_generator" {
			tr.setTestIntendedSlotBestEffort(context.Background(), req.TestID, req.GrantSlot, primaryTerm)
		}
		if deferReason != "" {
			effectiveReason, intendedSlot := tr.workerPodDeferReasonAndIntendedSlot(req.TestID, req.GrantSlot, deferReason)
			var pendingErr error
			tr.mu.Lock()
			if cur := tr.tests[req.TestID]; cur != nil && testexecIsStartable(cur.Status) {
				pendingErr = tr.markTestPendingLockedWithExpectedTerm(cur, effectiveReason, &primaryTerm)
			}
			tr.mu.Unlock()
			if pendingErr != nil {
				return false, pendingErr
			}
			tr.setTestIntendedSlotBestEffort(context.Background(), req.TestID, intendedSlot, primaryTerm)
			return false, nil
		}
		if decoded := decodeGrantResponseError(req.TestID, &resp); decoded != nil {
			return false, decoded
		}
		return false, errors.New(firstNonEmpty(resp.ErrorMessage, "worker refused start grant before execution"))
	}

	// Grant committed into window (or terminal post-shakeout outcome).
	tr.refreshTestProjectionFromStore(req.TestID)
	if resp.Test != nil {
		tr.applyRemoteWorkerTestOverlay(req.TestID, resp.Test)
	}
	if deferReason := strings.TrimSpace(resp.DeferToPendingReason); deferReason != "" {
		tr.setSlotPodCapacityWaitBackoff(req.GrantSlot)
		if canFallbackToOtherSlot != nil && canFallbackToOtherSlot(req.GrantSlot) {
			return true, nil
		}
		effectiveReason, intendedSlot := tr.workerPodDeferReasonAndIntendedSlot(req.TestID, req.GrantSlot, deferReason)
		var pendingErr error
		tr.mu.Lock()
		if cur := tr.tests[req.TestID]; cur != nil && testexecIsStartable(cur.Status) {
			pendingErr = tr.markTestPendingLockedWithExpectedTerm(cur, effectiveReason, &primaryTerm)
		}
		tr.mu.Unlock()
		if pendingErr != nil {
			return false, pendingErr
		}
		tr.setTestIntendedSlotBestEffort(context.Background(), req.TestID, intendedSlot, primaryTerm)
		return false, nil
	}
	if !resp.Accepted && strings.EqualFold(strings.TrimSpace(resp.OutcomeStatus), "SHAKEOUT") {
		if resp.ErrorCode == "no_usable_generator" {
			tr.setSlotGeneratorWaitBackoff(req.GrantSlot)
		}
		return false, &remoteGrantAdmissionUnavailableError{
			message: firstNonEmpty(strings.TrimSpace(resp.ErrorMessage), fmt.Sprintf("worker slot %d is finalizing post-shakeout transition for grant %s", req.GrantSlot, req.GrantID)),
		}
	}
	if !resp.Accepted && resp.ErrorCode != "" {
		if resp.ErrorCode == "execution_term_ended" {
			return false, &remoteGrantAdmissionUnavailableError{
				message: firstNonEmpty(strings.TrimSpace(resp.ErrorMessage), fmt.Sprintf("worker slot %d execution term ended while evaluating grant %s", req.GrantSlot, req.GrantID)),
			}
		}
		if resp.ErrorCode == "no_usable_generator" {
			tr.setSlotGeneratorWaitBackoff(req.GrantSlot)
			if canFallbackToOtherSlot != nil && canFallbackToOtherSlot(req.GrantSlot) {
				return true, nil
			}
			tr.mu.RLock()
			cur := tr.tests[req.TestID]
			isUnbound := cur != nil && cur.executionSlot == 0 && managedTestEffectivePlacementState(cur) == "unbound"
			tr.mu.RUnlock()
			if isUnbound {
				tr.setTestIntendedSlotBestEffort(context.Background(), req.TestID, 0, primaryTerm)
			} else {
				tr.setTestIntendedSlotBestEffort(context.Background(), req.TestID, req.GrantSlot, primaryTerm)
			}
		}
		return false, decodeGrantResponseError(req.TestID, &resp)
	}
	return false, nil
}

func (tr *TestRunner) clearInFlightGrantReservationVUsers(testID, token string) {
	if tr == nil || testID == "" || strings.TrimSpace(token) == "" {
		return
	}
	tr.mu.Lock()
	if cur := tr.tests[testID]; cur != nil && cur.inFlightGrantToken == token {
		cur.inFlightGrantToken = ""
		cur.inFlightGrantReservationVUsers = 0
	}
	tr.mu.Unlock()
}

func clearGrantStartOptionsLocked(test *ManagedTest) {
	if test == nil || test.StartAuthorization == nil {
		return
	}
	test.StartAuthorization.GrantStartOptions = nil
	test.StartAuthorization.LastGrantOutcome = nil
	if isEmptyQueuedStartAuthorization(test.StartAuthorization) {
		test.StartAuthorization = nil
	}
}

func (tr *TestRunner) voidVerifiedGrantRefusal(ctx context.Context, testID, grantID string, primaryTerm executionLeaseTerm) (bool, bool, error) {
	if tr == nil || tr.testStore == nil {
		return false, false, nil
	}
	grantStore, ok := tr.testStore.(grantIssuanceStore)
	if !ok {
		return false, false, nil
	}
	var held, voided bool
	err := tr.trackDurableWrite(func() error {
		var writeErr error
		held, voided, writeErr = grantStore.VoidTestStartGrantIfLeaseHeld(ctx, primaryTerm.ownerID, primaryTerm.generation, testID, grantID, true)
		return writeErr
	})
	return held, voided, err
}

func (s *Server) handleInternalVoidRefusedGrant(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	primaryTerm, err := s.runner.captureExecutionLeaseTerm()
	if err != nil {
		writeNotExecutionLeader(w, "", err)
		return
	}
	var req voidRefusedGrantRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.TestID) == "" || strings.TrimSpace(req.GrantID) == "" {
		writeError(w, http.StatusBadRequest, "test_id and grant_id are required")
		return
	}
	if peer, verified := verifiedPeerFromContext(r.Context()); verified {
		// A verified sender that reports no slot holds no grant to refuse.
		// Defense in depth: routing already refuses a worker-scoped command
		// from a sender without a worker slot (owner_routing.go).
		if !peer.HasSenderSlot || req.GrantSlot != peer.SenderSlot || (peer.SenderGeneration > 0 && req.GrantGeneration != peer.SenderGeneration) {
			writeError(w, http.StatusForbidden, "grant refusal identity does not match authenticated peer slot term")
			return
		}
	}
	held, voided, voidErr := s.runner.voidVerifiedGrantRefusal(r.Context(), req.TestID, req.GrantID, primaryTerm)
	if !held && s.store != nil {
		if _, hasGrantStore := s.store.(grantIssuanceStore); hasGrantStore {
			if voidErr != nil {
				writeError(w, http.StatusServiceUnavailable, voidErr.Error())
			} else {
				writeNotExecutionLeader(w, "", errNotExecutionLeader)
			}
			return
		}
	}
	if voidErr != nil {
		writeError(w, http.StatusServiceUnavailable, voidErr.Error())
		return
	}
	if voided {
		s.runner.refreshTestProjectionFromStore(req.TestID)
		deferReason := strings.TrimSpace(req.Response.DeferToPendingReason)
		refusalErr := decodeGrantResponseError(req.TestID, &req.Response)
		if refusalErr == nil && deferReason == "" && (req.Response.RefusedPreWindow || strings.TrimSpace(req.Response.ErrorMessage) != "") {
			refusalErr = errors.New(firstNonEmpty(strings.TrimSpace(req.Response.ErrorMessage), "worker refused start grant before execution"))
		}
		if deferReason != "" {
			if req.Response.ErrorCode == "no_usable_generator" {
				s.runner.setSlotGeneratorWaitBackoff(req.GrantSlot)
			} else {
				s.runner.setSlotPodCapacityWaitBackoff(req.GrantSlot)
			}
			effectiveReason, intendedSlot := s.runner.workerPodDeferReasonAndIntendedSlot(req.TestID, req.GrantSlot, deferReason)
			var (
				pendingErr error
				wasQueued  bool
			)
			s.runner.mu.Lock()
			if cur := s.runner.tests[req.TestID]; cur != nil && testexecIsStartable(cur.Status) {
				wasQueued = true
				pendingErr = s.runner.markTestPendingLockedWithExpectedTerm(cur, effectiveReason, &primaryTerm)
			}
			s.runner.mu.Unlock()
			if errors.Is(pendingErr, errNotExecutionLeader) {
				writeNotExecutionLeader(w, "", pendingErr)
				return
			}
			if pendingErr != nil && wasQueued {
				retryFn := func() error {
					s.runner.mu.Lock()
					cur := s.runner.tests[req.TestID]
					if cur == nil || !testexecIsStartable(cur.Status) {
						s.runner.mu.Unlock()
						return nil
					}
					err := s.runner.markTestPendingLockedWithExpectedTerm(cur, effectiveReason, &primaryTerm)
					s.runner.mu.Unlock()
					if err != nil {
						return err
					}
					s.runner.setTestIntendedSlotBestEffort(context.Background(), req.TestID, intendedSlot, primaryTerm)
					s.runner.reconcileAsyncScheduledRemoteStartOutcomeWithTerm(req.TestID, nil, primaryTerm)
					return nil
				}
				if durableBackgroundRetryable(pendingErr) || errors.Is(pendingErr, errStartAdmissionEvidenceStale) {
					s.runner.enqueueTerminalRetryForTerms("void-defer-pending:"+req.TestID, "defer refused remote start to pending", retryFn, []executionLeaseTerm{primaryTerm})
				}
			} else {
				s.runner.setTestIntendedSlotBestEffort(r.Context(), req.TestID, intendedSlot, primaryTerm)
				s.runner.reconcileAsyncScheduledRemoteStartOutcomeWithTerm(req.TestID, nil, primaryTerm)
			}
		} else {
			if refusalErr == nil {
				refusalErr = errors.New("worker refused start grant before execution")
			}
			var (
				isPendingStatus   bool
				ciIdentity        queuedStartRecoveryIdentity
				ciIdentityOK      bool
				ciStartupEligible bool
			)
			s.runner.mu.RLock()
			if cur := s.runner.tests[req.TestID]; cur != nil {
				isPendingStatus = strings.EqualFold(strings.TrimSpace(cur.Status), "PENDING")
				if ciRunAwaitingExecution(cur) {
					if _, ciErr := decodeCIRunMetadata(cur.MaterializationKey); ciErr == nil {
						ciIdentity, ciIdentityOK = queuedStartRecoveryIdentityForTest(cur)
						ciStartupEligible = queuedCIStartupRecoveryEligible(cur)
					}
				}
			}
			s.runner.mu.RUnlock()
			enqueueDeferRetry := func(retryKey string, fn func() error, err error) {
				if err != nil && !errors.Is(err, errNotExecutionLeader) && (durableBackgroundRetryable(err) || errors.Is(err, errStartAdmissionEvidenceStale)) {
					s.runner.enqueueTerminalRetryForTerms(retryKey, "update pending state after refused remote start", fn, []executionLeaseTerm{primaryTerm})
				}
			}
			if isPendingStatus {
				var (
					gateErr      *ScriptShakeoutGateError
					capShortfall *CapacityShortfallError
					pendingErr   error
				)
				switch {
				case errors.Is(refusalErr, errNoUsableGenerator):
					s.runner.setSlotGeneratorWaitBackoff(req.GrantSlot)
					deferFn := func() error {
						return s.runner.deferPendingPromotionGateWithTerm(req.TestID, formatPendingPromotionDeferralReason(req.TestID, refusalErr.Error()), primaryTerm)
					}
					pendingErr = deferFn()
					enqueueDeferRetry("pending-void-defer:"+req.TestID, deferFn, pendingErr)
					s.runner.enqueuePendingPromotionRetryWithTerm(primaryTerm)
				case errors.As(refusalErr, &gateErr):
					s.runner.mu.RLock()
					pCur := s.runner.tests[req.TestID]
					s.runner.mu.RUnlock()
					if pCur != nil {
						s.runner.recordSystemTestAudit("test.script_shakeout.review", "blocked", pCur, map[string]any{"report": gateErr.Report})
					}
					message := pendingScriptShakeoutManualReviewReasonPrefix + " " + gateErr.Error()
					deferFn := func() error {
						return s.runner.deferPendingPromotionGateWithTerm(req.TestID, message, primaryTerm)
					}
					pendingErr = deferFn()
					enqueueDeferRetry("pending-void-shakeout:"+req.TestID, deferFn, pendingErr)
					if advErr := s.runner.advanceActiveSequentialPlanShakeoutReview(req.TestID, gateErr.Error(), primaryTerm); advErr != nil && !errors.Is(advErr, errNotExecutionLeader) {
						slog.Warn("sequential execution-plan SHAKEOUT_REVIEW advance failed after refused grant", "test_id", req.TestID, "error", advErr)
					}
				case startAdmissionTemporarilyUnavailable(refusalErr):
					s.runner.enqueuePendingPromotionRetryWithTerm(primaryTerm)
				case errors.As(refusalErr, &capShortfall):
					message := pendingCapacityAuthorizationReasonPrefix + " " + refusalErr.Error()
					deferFn := func() error {
						return s.runner.deferPendingPromotionGateWithTerm(req.TestID, message, primaryTerm)
					}
					pendingErr = deferFn()
					enqueueDeferRetry("pending-void-cap:"+req.TestID, deferFn, pendingErr)
				case retryableStartSecretRequirement(refusalErr):
					message := pendingSecretRequirementsReasonPrefix + " " + refusalErr.Error()
					deferFn := func() error {
						return s.runner.deferPendingPromotionGateWithTerm(req.TestID, message, primaryTerm)
					}
					pendingErr = deferFn()
					enqueueDeferRetry("pending-void-secret:"+req.TestID, deferFn, pendingErr)
					s.runner.enqueuePendingPromotionRetryWithTerm(primaryTerm)
				case isTerminalPendingRemotePromotionError(refusalErr):
					failFn := func() error {
						return s.runner.failPendingPromotionGateWithTerm(req.TestID, "pending test promotion gate failed: "+refusalErr.Error(), primaryTerm)
					}
					pendingErr = failFn()
					enqueueDeferRetry("pending-void-terminal:"+req.TestID, failFn, pendingErr)
				default:
					s.runner.setSlotGeneratorWaitBackoff(req.GrantSlot)
					deferFn := func() error {
						return s.runner.deferPendingPromotionGateWithTerm(req.TestID, formatPendingPromotionDeferralReason(req.TestID, refusalErr.Error()), primaryTerm)
					}
					pendingErr = deferFn()
					enqueueDeferRetry("pending-void-default:"+req.TestID, deferFn, pendingErr)
					s.runner.enqueuePendingPromotionRetryWithTerm(primaryTerm)
				}
				if errors.Is(pendingErr, errNotExecutionLeader) {
					writeNotExecutionLeader(w, "", pendingErr)
					return
				}
			} else if ciIdentityOK {
				if isRetryableScheduledRemoteRefusal(refusalErr) {
					if ciStartupEligible {
						s.runner.enqueueQueuedCIRecoveryRetryForIdentityWithTerm(req.TestID, ciIdentity, primaryTerm)
					}
				} else {
					message := "remote worker refused queued CI start: " + refusalErr.Error()
					failFn := func() error {
						return s.runner.failCIRunBeforeExecutionForIdentityWithTerm(req.TestID, message, true, &primaryTerm, &ciIdentity)
					}
					if failErr := failFn(); failErr != nil && !errors.Is(failErr, errNotExecutionLeader) && (durableBackgroundRetryable(failErr) || errors.Is(failErr, errStartAdmissionEvidenceStale)) {
						s.runner.enqueueTerminalRetryForTerms("ci-void-refusal:"+req.TestID, "fail queued CI run after remote refusal", failFn, []executionLeaseTerm{primaryTerm})
					}
				}
			} else {
				s.runner.reconcileAsyncScheduledRemoteStartOutcomeWithTerm(req.TestID, refusalErr, primaryTerm)
			}
		}
		s.runner.ReconcilePendingTests()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"voided": voided,
	})
}

func (tr *TestRunner) sendBestEffortGrantWake(slot int, testID, grantID string) {
	if tr == nil || tr.peerCommandCaller == nil || slot < 1 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var resp map[string]any
		_, _ = tr.peerCommandCaller(ctx, slot, "grant-wake", grantWakeRequest{
			TestID:    testID,
			GrantID:   grantID,
			GrantSlot: slot,
		}, &resp, internalCommandMaxBodyBytes)
	}()
}

func (tr *TestRunner) startTestViaPrimaryPlacement(id string, opts StartTestOptions, expectedTerm *executionLeaseTerm) error {
	ctx := opts.traceContext
	if ctx == nil {
		ctx = context.Background()
	}
	var primaryTerm executionLeaseTerm
	if expectedTerm != nil {
		primaryTerm = *expectedTerm
	} else {
		captured, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			return err
		}
		primaryTerm = captured
		expectedTerm = &primaryTerm
	}

	resolvedID := tr.resolveTestIDByRef(id)
	if tr.reconcileStaleRemoteGrantForTest(ctx, resolvedID, primaryTerm) {
		return &remoteGrantAdmissionUnavailableError{
			message: fmt.Sprintf("start grant for test %s is still in flight on worker slot; retry shortly", resolvedID),
		}
	}
	var excludedSlots map[int]bool
	for {
		selection, err := tr.selectEligibleSlotExcludingForTest(ctx, resolvedID, opts, false, excludedSlots)
		if err != nil {
			return err
		}
		if selection.ControllerCapacityWait || selection.Candidate == nil {
			return tr.markTestWaitingForControllerCapacity(resolvedID, selection.IntendedSlot, expectedTerm)
		}
		if selection.Candidate.Slot == 0 {
			localPodBlocked := false
			tr.mu.RLock()
			if cur := tr.tests[resolvedID]; cur != nil {
				localPodBlocked, _ = tr.evaluateLocalPodPlacementBlockLocked(cur)
			}
			tr.mu.RUnlock()
			availErr := tr.startGeneratorAvailabilityErrorFor(resolvedID)
			if availErr != nil || localPodBlocked {
				if excludedSlots == nil {
					excludedSlots = make(map[int]bool)
				}
				excludedSlots[0] = true
				retrySel, retryErr := tr.selectEligibleSlotExcludingForTestWithOptions(ctx, resolvedID, opts, false, excludedSlots, (availErr != nil && !localPodBlocked) || !canLeavePrimarySlotZero(selection.PinnedSlot, tr.effectiveScaleOutMaxSlots()))
				if retryErr != nil {
					return retryErr
				}
				if retrySel.Candidate != nil {
					continue
				}
				if availErr != nil {
					tr.setTestIntendedSlotBestEffort(ctx, resolvedID, 0, primaryTerm)
					return availErr
				}
				if (selection.PinnedSlot == nil || *selection.PinnedSlot != 0) && tr.effectiveScaleOutMaxSlots() > 1 {
					intended := retrySel.IntendedSlot
					if intended < 1 {
						intended = 1
					}
					if retrySel.AllCandidatesInGeneratorBackoff {
						tr.enqueuePendingPromotionRetryWithTerm(primaryTerm)
					}
					return tr.markTestWaitingForControllerCapacity(resolvedID, intended, expectedTerm)
				}
			}
			return tr.startTestWithOptionsAndExpectedTermCore(resolvedID, opts, expectedTerm)
		}

		// Target slot >= 1: issue grant on Primary and execute synchronously on Worker k.
		grantReq, _, err := tr.issueGrantForRemoteSlot(ctx, resolvedID, *selection.Candidate, opts, primaryTerm)
		if err != nil || grantReq == nil {
			return err
		}
		retryOther, err := tr.dispatchRemoteStartGrantWithFallback(ctx, grantReq, primaryTerm, func(refusedSlot int) bool {
			if excludedSlots == nil {
				excludedSlots = make(map[int]bool)
			}
			excludedSlots[refusedSlot] = true
			retrySel, retryErr := tr.selectEligibleSlotExcludingForTest(ctx, resolvedID, opts, false, excludedSlots)
			return retryErr == nil && retrySel.Candidate != nil
		})
		if retryOther {
			continue
		}
		return err
	}
}

func (tr *TestRunner) workerPodDeferReasonAndIntendedSlot(testID string, grantSlot int, rawReason string) (string, int) {
	trimmed := strings.TrimSpace(rawReason)
	if tr == nil || trimmed == "" || grantSlot < 1 {
		return trimmed, grantSlot
	}
	lowerTrimmed := strings.ToLower(trimmed)
	maxSlots := tr.effectiveScaleOutMaxSlots()
	if maxSlots <= 1 {
		if !strings.Contains(lowerTrimmed, "controller capacity") && !strings.Contains(lowerTrimmed, "peak pod capacity") {
			trimmed = "waiting for peak pod capacity: " + trimmed
		}
		return trimmed, grantSlot
	}
	pinned, pinErr := tr.resolveTestSlotConstraint(testID)
	if pinErr != nil || pinned != nil {
		if !strings.Contains(lowerTrimmed, "controller capacity") && !strings.Contains(lowerTrimmed, "peak pod capacity") {
			trimmed = "waiting for peak pod capacity: " + trimmed
		}
		return trimmed, grantSlot
	}
	intended := grantSlot + 1
	if tr.slotCandidateProvider != nil {
		if _, maxOccupied, err := tr.slotCandidateProvider(context.Background()); err == nil && maxOccupied+1 > intended {
			intended = maxOccupied + 1
		}
	}
	if intended >= maxSlots {
		intended = maxSlots - 1
	}
	if intended < 1 {
		intended = 1
	}
	if tr.scaleOutDemandHook != nil {
		tr.scaleOutDemandHook("test_placement")
	}
	if !strings.Contains(lowerTrimmed, "controller capacity") {
		trimmed = "waiting for controller capacity: " + trimmed
	}
	return trimmed, intended
}

func (tr *TestRunner) trackInFlightGrantStart(testID string) func() {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return func() {}
	}
	tr.mu.Lock()
	if tr.inFlightGrants == nil {
		tr.inFlightGrants = make(map[string]int)
	}
	tr.inFlightGrants[testID]++
	tr.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			tr.mu.Lock()
			if count := tr.inFlightGrants[testID]; count <= 1 {
				delete(tr.inFlightGrants, testID)
			} else {
				tr.inFlightGrants[testID] = count - 1
			}
			tr.mu.Unlock()
		})
	}
}

func (tr *TestRunner) markGrantWoken(grantID string) {
	if tr == nil || strings.TrimSpace(grantID) == "" {
		return
	}
	tr.slotPlacementMu.Lock()
	if tr.wokenGrantIDs == nil {
		tr.wokenGrantIDs = make(map[string]struct{})
	}
	tr.wokenGrantIDs[strings.TrimSpace(grantID)] = struct{}{}
	tr.slotPlacementMu.Unlock()
}

func (s *Server) handleInternalGrantWake(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req grantWakeRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}
	if strings.TrimSpace(req.GrantID) != "" {
		s.runner.markGrantWoken(req.GrantID)
	}
	if strings.TrimSpace(req.TestID) != "" {
		if err := s.ensureManagedTestHydratedForCommand(strings.TrimSpace(req.TestID)); err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
	}
	s.wakeGrantRunner()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"controller_id": s.controllerID,
		"slot":          s.runner.runnerExecutionSlot(),
	})
}

func (s *Server) handleInternalSlotInventory(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil {
		writeError(w, http.StatusServiceUnavailable, "runner unavailable")
		return
	}
	admitted := s.runner.isExecutionLeader()
	var (
		ownerID string
		gen     uint64
	)
	if admitted {
		if term, err := s.runner.captureExecutionLeaseTerm(); err == nil {
			ownerID = term.ownerID
			gen = term.generation
		}
	}
	entries, _ := s.runner.cachedGeneratorInventorySnapshot()
	noUsable := s.runner.startGeneratorAvailabilityError() != nil
	sweepActive := s.capacitySweep.pendingCount() > 0
	if !sweepActive && !admitted && s.leadership != nil && s.leadership.IsLeader() {
		sweepActive = true
	}
	writeJSON(w, http.StatusOK, slotInventoryResponse{
		ExecutionSlot:       s.runner.runnerExecutionSlot(),
		Admitted:            admitted,
		LeaseOwnerID:        ownerID,
		LeaseGeneration:     gen,
		NoUsableGenerator:   noUsable,
		CapacitySweepActive: sweepActive,
		Inventory:           cloneGeneratorInventoryEntries(entries),
	})
}

func (s *Server) handleInternalExecuteStartGrant(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req executeStartGrantRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.TestID = strings.TrimSpace(req.TestID)
	req.GrantID = strings.TrimSpace(req.GrantID)
	if req.TestID == "" || req.GrantID == "" || req.GrantSlot < 1 || req.GrantGeneration == 0 || strings.TrimSpace(req.GrantOwnerID) == "" {
		writeError(w, http.StatusBadRequest, "test_id, grant_id, grant_slot >= 1, grant_owner_id, and grant_generation are required")
		return
	}
	resp := s.executeWorkerStartGrant(r.Context(), req)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) resolvePostCommitOwnershipLossGrantResponse(testID, contextPrefix string, persistErr error) executeStartGrantResponse {
	return s.resolvePostCommitOwnershipLossGrantResponseWithPhase(testID, contextPrefix, persistErr, false, false)
}

func (s *Server) resolvePostCommitOwnershipLossGrantResponseWithPhase(
	testID, contextPrefix string,
	persistErr error,
	requirePostShakeout bool,
	alreadyInWindow bool,
) executeStartGrantResponse {
	return s.resolveWorkerPostCommitOwnershipLossGrantResponse(
		executeStartGrantRequest{TestID: testID},
		"",
		time.Time{},
		"",
		contextPrefix,
		persistErr,
		requirePostShakeout,
		alreadyInWindow,
	)
}

func (s *Server) resolveWorkerPostCommitOwnershipLossGrantResponse(
	req executeStartGrantRequest,
	expectedProjectID string,
	expectedStartTime time.Time,
	expectedIncarnation string,
	contextPrefix string,
	persistErr error,
	requirePostShakeout bool,
	alreadyInWindow bool,
) executeStartGrantResponse {
	resp := executeStartGrantResponse{
		GrantID:         req.GrantID,
		GrantOwnerID:    req.GrantOwnerID,
		GrantGeneration: req.GrantGeneration,
	}
	var matchingInWindow *storage.TestRecord
	if !errors.Is(persistErr, storage.ErrTestStartIdentityChanged) && s != nil && s.store != nil {
		if rec, err := s.store.GetTest(req.TestID); err == nil && rec != nil {
			incarnationMatch := expectedIncarnation == ""
			if !incarnationMatch {
				if storedInc, incErr := storage.TestRunIncarnation(rec.InitialProvenance); incErr == nil && (storedInc == "" || storedInc == expectedIncarnation) {
					incarnationMatch = true
				}
			}
			identityMatch := (expectedProjectID == "" || normalizeProjectID(rec.ProjectID) == expectedProjectID) &&
				(expectedStartTime.IsZero() || rec.StartTime.UTC().Truncate(time.Microsecond).Equal(expectedStartTime)) &&
				incarnationMatch
			recPS := recordEffectivePlacementState(rec)
			ranAndCompleted := isTerminalTestStatus(rec.Status) && recPS == "completed" &&
				(rec.StartedAt != nil || strings.EqualFold(strings.TrimSpace(rec.Status), "COMPLETE")) &&
				strings.TrimSpace(rec.GrantID) == ""
			inWindowOrCompletedDirect := recPS == "in_window" ||
				(requirePostShakeout && req.GrantSlot > 0 && req.GrantGeneration > 0 && ranAndCompleted)
			if identityMatch && inWindowOrCompletedDirect &&
				(req.GrantSlot == 0 || rec.ExecutionSlot == req.GrantSlot) &&
				(req.GrantGeneration == 0 || rec.ExecutionGeneration >= req.GrantGeneration) {
				matchingInWindow = rec
				if !requirePostShakeout || !strings.EqualFold(strings.TrimSpace(rec.Status), "SHAKEOUT") {
					resp.Accepted = true
					resp.CommittedInWindow = true
					resp.RefusedPreWindow = false
					resp.OutcomeStatus = rec.Status
					if s.runner != nil {
						s.runner.refreshTestProjectionFromStore(req.TestID)
						if mt, ok := s.runner.GetTest(req.TestID); ok && strings.EqualFold(strings.TrimSpace(mt.Status), strings.TrimSpace(rec.Status)) {
							resp.Test = maskManagedTest(mt)
						}
					}
					if resp.Test == nil {
						resp.Test = maskManagedTest(managedTestFromRecord(rec))
					}
					return resp
				}
			}
		}
	}
	encodeStartErrorForGrantResponse(fmt.Errorf("%s: %w", contextPrefix, persistErr), &resp)
	resp.CommittedInWindow = alreadyInWindow || matchingInWindow != nil
	resp.RefusedPreWindow = !resp.CommittedInWindow &&
		resp.ErrorCode != "start_admission_temporarily_unavailable" &&
		resp.ErrorCode != "execution_term_ended"
	return resp
}

func (tr *TestRunner) clearNonRunningShakeoutGrantStateLocked(cur *ManagedTest, grantID string, releaseSlot bool) bool {
	if tr == nil || cur == nil ||
		cur.cancel != nil || cur.executionCtx != nil ||
		strings.TrimSpace(cur.inFlightGrantToken) != "" ||
		(strings.TrimSpace(cur.grantID) != "" && strings.TrimSpace(cur.grantID) != strings.TrimSpace(grantID)) {
		return false
	}
	curStatus := strings.ToUpper(strings.TrimSpace(cur.Status))
	curPS := managedTestEffectivePlacementState(cur)
	if (curStatus != "PENDING" && curStatus != "QUEUED" && curStatus != "SHAKEOUT_REVIEW") || curPS == "in_window" {
		return false
	}
	prevOwner := managedTestEffectiveOwnerSlot(cur)
	if releaseSlot {
		cur.executionSlot = 0
		cur.durableExecutionGeneration = 0
		cur.intendedSlot = 0
		cur.placementState = "unbound"
	} else if cur.durableExecutionGeneration > 0 || cur.executionSlot >= 1 {
		cur.placementState = "bound_idle"
	} else {
		cur.placementState = "unbound"
	}
	cur.grantSlot = 0
	cur.grantOwnerID = ""
	cur.grantGeneration = 0
	cur.grantID = ""
	cur.reservedVUsers = 0
	cur.reservedWindowEndAt = nil
	cur.grantStateSeq = tr.grantStateSeq.Add(1)
	return managedTestEffectiveOwnerSlot(cur) != prevOwner
}

func (tr *TestRunner) clearNonRunningShakeoutOutcomeOnError(testID string) {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return
	}
	tr.mu.Lock()
	if cur := tr.tests[testID]; cur != nil && cur.passiveOperationToken == "" && cur.cancel == nil && cur.executionCtx == nil {
		cur.pendingScriptShakeoutOutcome = nil
		releasePassiveExecutionFenceLocked(cur)
	}
	tr.mu.Unlock()
	tr.refreshTestProjectionFromStore(testID)
}

const maxCompletedWorkerGrantOutcomes = 256

type cachedWorkerGrantOutcome struct {
	testID    string
	createdAt time.Time
	resp      executeStartGrantResponse
}

func (tr *TestRunner) recordCompletedWorkerGrantOutcome(grantID, testID string, createdAt time.Time, resp executeStartGrantResponse) {
	if tr == nil {
		return
	}
	trimmedGrantID := strings.TrimSpace(grantID)
	if trimmedGrantID == "" ||
		resp.Accepted ||
		(resp.RefusedPreWindow && !resp.CommittedInWindow) ||
		resp.ErrorCode == "start_admission_temporarily_unavailable" ||
		resp.ErrorCode == "execution_term_ended" ||
		strings.EqualFold(strings.TrimSpace(resp.OutcomeStatus), "SHAKEOUT") {
		return
	}
	cachedResp := resp
	cachedResp.Test = nil
	tr.slotPlacementMu.Lock()
	if tr.completedWorkerGrants == nil {
		tr.completedWorkerGrants = make(map[string]cachedWorkerGrantOutcome)
	}
	if _, exists := tr.completedWorkerGrants[trimmedGrantID]; !exists {
		tr.completedWorkerGrantOrder = append(tr.completedWorkerGrantOrder, trimmedGrantID)
	}
	tr.completedWorkerGrants[trimmedGrantID] = cachedWorkerGrantOutcome{
		testID:    testID,
		createdAt: createdAt.UTC().Truncate(time.Microsecond),
		resp:      cachedResp,
	}
	delete(tr.refusedWorkerGrants, trimmedGrantID)
	for len(tr.completedWorkerGrantOrder) > maxCompletedWorkerGrantOutcomes {
		evictID := tr.completedWorkerGrantOrder[0]
		tr.completedWorkerGrantOrder = tr.completedWorkerGrantOrder[1:]
		delete(tr.completedWorkerGrants, evictID)
	}
	tr.slotPlacementMu.Unlock()
}

func (tr *TestRunner) recordRefusedWorkerGrantOutcome(grantID, testID string, createdAt time.Time, resp executeStartGrantResponse) {
	if tr == nil {
		return
	}
	trimmedGrantID := strings.TrimSpace(grantID)
	if trimmedGrantID == "" ||
		!resp.RefusedPreWindow ||
		resp.CommittedInWindow ||
		resp.ErrorCode == "start_admission_temporarily_unavailable" ||
		resp.ErrorCode == "execution_term_ended" {
		return
	}
	cachedResp := resp
	cachedResp.Test = nil
	tr.slotPlacementMu.Lock()
	if tr.refusedWorkerGrants == nil {
		tr.refusedWorkerGrants = make(map[string]cachedWorkerGrantOutcome)
	}
	if _, exists := tr.refusedWorkerGrants[trimmedGrantID]; !exists {
		tr.refusedWorkerGrantOrder = append(tr.refusedWorkerGrantOrder, trimmedGrantID)
	}
	tr.refusedWorkerGrants[trimmedGrantID] = cachedWorkerGrantOutcome{
		testID:    testID,
		createdAt: createdAt.UTC().Truncate(time.Microsecond),
		resp:      cachedResp,
	}
	for len(tr.refusedWorkerGrantOrder) > maxCompletedWorkerGrantOutcomes {
		evictID := tr.refusedWorkerGrantOrder[0]
		tr.refusedWorkerGrantOrder = tr.refusedWorkerGrantOrder[1:]
		delete(tr.refusedWorkerGrants, evictID)
	}
	tr.slotPlacementMu.Unlock()
}

func buildLastGrantOutcomeSnapshot(grantID, outcomeStatus string, err error, deferToPendingReason string) *LastGrantOutcomeSnapshot {
	trimmedGrantID := strings.TrimSpace(grantID)
	if trimmedGrantID == "" {
		return nil
	}
	snap := &LastGrantOutcomeSnapshot{
		GrantID:              trimmedGrantID,
		OutcomeStatus:        outcomeStatus,
		DeferToPendingReason: deferToPendingReason,
	}
	if err != nil {
		var tmp executeStartGrantResponse
		encodeStartErrorForGrantResponse(err, &tmp)
		snap.ErrorCode = tmp.ErrorCode
		snap.ErrorMessage = tmp.ErrorMessage
		snap.BlockingConflicts = append([]LaunchConflict(nil), tmp.BlockingConflicts...)
		snap.CapacityAdvisory = cloneCapacityAdvisory(tmp.CapacityAdvisory)
		snap.OverrideAvailable = tmp.OverrideAvailable
		snap.CancelAvailable = tmp.CancelAvailable
	}
	return snap
}

func (s *Server) executeWorkerStartGrant(ctx context.Context, req executeStartGrantRequest) executeStartGrantResponse {
	resp := executeStartGrantResponse{
		GrantID:         req.GrantID,
		GrantOwnerID:    req.GrantOwnerID,
		GrantGeneration: req.GrantGeneration,
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tr := s.runner
	if !tr.isExecutionLeader() || tr.runnerExecutionSlot() != req.GrantSlot {
		resp.RefusedPreWindow = true
		resp.ErrorCode = "execution_term_ended"
		resp.ErrorMessage = errNotExecutionLeader.Error()
		return resp
	}
	workerTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil || workerTerm.ownerID != strings.TrimSpace(req.GrantOwnerID) || workerTerm.generation != req.GrantGeneration {
		resp.RefusedPreWindow = true
		resp.ErrorCode = "execution_term_ended"
		resp.ErrorMessage = errNotExecutionLeader.Error()
		return resp
	}

	releaseInFlight := tr.trackInFlightGrantStart(req.TestID)
	defer releaseInFlight()
	if s.leadership != nil && s.leadership.SlotStepDownPending() {
		resp.RefusedPreWindow = true
		resp.ErrorCode = "execution_term_ended"
		resp.ErrorMessage = "worker slot is stepping down"
		return resp
	}
	unlockControl, err := tr.lockTestLifecycleControl(ctx, req.TestID)
	if err != nil {
		resp.RefusedPreWindow = false
		resp.ErrorCode = "start_admission_temporarily_unavailable"
		resp.ErrorMessage = err.Error()
		resp.RetryAfterSeconds = 1
		return resp
	}
	defer unlockControl()
	var observedTestCreatedAt time.Time
	defer func() {
		if req.GrantID == "" {
			return
		}
		if resp.RefusedPreWindow && !resp.CommittedInWindow &&
			resp.ErrorCode != "start_admission_temporarily_unavailable" &&
			resp.ErrorCode != "execution_term_ended" {
			tr.recordRefusedWorkerGrantOutcome(req.GrantID, req.TestID, observedTestCreatedAt, resp)
			return
		}
		tr.recordCompletedWorkerGrantOutcome(req.GrantID, req.TestID, observedTestCreatedAt, resp)
	}()

	if err := s.ensureManagedTestHydratedForCommandWithGrant(req.TestID, req.GrantID); err != nil {
		resp.ErrorCode = "start_admission_temporarily_unavailable"
		resp.ErrorMessage = err.Error()
		resp.RetryAfterSeconds = 1
		return resp
	}

	tr.mu.RLock()
	test := tr.tests[req.TestID]
	if test == nil {
		tr.mu.RUnlock()
		resp.RefusedPreWindow = true
		resp.ErrorCode = "start_rejected"
		resp.ErrorMessage = fmt.Sprintf("test not found: %s", req.TestID)
		return resp
	}
	observedTestCreatedAt = test.CreatedAt.UTC().Truncate(time.Microsecond)
	curPS := managedTestEffectivePlacementState(test)
	trimmedReqGrant := strings.TrimSpace(req.GrantID)
	if curPS == "in_window" && test.executionSlot == req.GrantSlot &&
		strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT") &&
		trimmedReqGrant != "" && strings.TrimSpace(test.lastGrantID) == trimmedReqGrant {
		tr.mu.RUnlock()
		resp.Accepted = false
		resp.CommittedInWindow = true
		resp.OutcomeStatus = "SHAKEOUT"
		resp.ErrorCode = "start_admission_temporarily_unavailable"
		resp.ErrorMessage = fmt.Sprintf("worker slot %d is finalizing post-shakeout transition for grant %s", req.GrantSlot, req.GrantID)
		resp.RetryAfterSeconds = 1
		if latest, ok := tr.GetTest(req.TestID); ok {
			resp.Test = maskManagedTest(latest)
		}
		return resp
	}
	if (curPS == "in_window" || (curPS == "completed" && isTerminalTestStatus(test.Status))) && test.executionSlot == req.GrantSlot &&
		!strings.EqualFold(strings.TrimSpace(test.Status), "PENDING") &&
		!strings.EqualFold(strings.TrimSpace(test.Status), "QUEUED") &&
		!strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT") &&
		trimmedReqGrant != "" && strings.TrimSpace(test.lastGrantID) == trimmedReqGrant {
		// Idempotent replay of an already-accepted grant on this worker slot.
		curStatus := test.Status
		tr.mu.RUnlock()
		resp.Accepted = true
		resp.CommittedInWindow = true
		resp.OutcomeStatus = curStatus
		if !req.AsyncDispatch && !isTerminalTestStatus(curStatus) {
			if latest, ok := s.waitForStartResponseState(req.TestID); ok {
				resp.OutcomeStatus = latest.Status
				resp.Test = maskManagedTest(latest)
				return resp
			}
		}
		if latest, ok := tr.GetTest(req.TestID); ok {
			resp.Test = maskManagedTest(latest)
		}
		return resp
	}
	if curPS != "granted" || test.grantID != req.GrantID || test.grantSlot != req.GrantSlot {
		if trimmedReqGrant != "" && ((strings.TrimSpace(test.grantID) != "" && strings.TrimSpace(test.grantID) != trimmedReqGrant) ||
			(strings.TrimSpace(test.lastGrantID) != "" && strings.TrimSpace(test.lastGrantID) != trimmedReqGrant &&
				!slices.Contains(test.uncommittedGrantIDs, trimmedReqGrant))) {
			activeGrant := firstNonEmpty(strings.TrimSpace(test.grantID), strings.TrimSpace(test.lastGrantID))
			activeSlot := test.grantSlot
			if activeSlot <= 0 {
				activeSlot = test.executionSlot
			}
			tr.mu.RUnlock()
			resp.RefusedPreWindow = true
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = fmt.Sprintf("stale grant %s superseded by newer grant %s on slot %d", trimmedReqGrant, activeGrant, activeSlot)
			return resp
		}
		curCreatedAt := test.CreatedAt.UTC().Truncate(time.Microsecond)
		curStatus := test.Status
		curExecSlot := test.executionSlot
		curErr := test.Error
		curPendingReason := test.PendingReason
		var durableOutcome *LastGrantOutcomeSnapshot
		if test.StartAuthorization != nil && test.StartAuthorization.LastGrantOutcome != nil &&
			trimmedReqGrant != "" && strings.TrimSpace(test.StartAuthorization.LastGrantOutcome.GrantID) == trimmedReqGrant {
			snap := *test.StartAuthorization.LastGrantOutcome
			durableOutcome = &snap
		}
		matchedGrant := trimmedReqGrant != "" &&
			!slices.Contains(test.uncommittedGrantIDs, trimmedReqGrant) &&
			(strings.TrimSpace(test.lastGrantID) == trimmedReqGrant || slices.Contains(test.grantHistory, trimmedReqGrant))
		tr.mu.RUnlock()
		if trimmedReqGrant != "" &&
			((curPS == "in_window" && (!strings.EqualFold(strings.TrimSpace(curStatus), "SHAKEOUT") || curExecSlot != req.GrantSlot)) ||
				(curPS == "completed" && isTerminalTestStatus(curStatus))) {
			resp.RefusedPreWindow = true
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = fmt.Sprintf("stale grant %s superseded by %s state on slot %d", trimmedReqGrant, curPS, curExecSlot)
			return resp
		}
		if trimmedReqGrant != "" {
			tr.slotPlacementMu.Lock()
			refusedCached, okRefused := tr.refusedWorkerGrants[trimmedReqGrant]
			cached, ok := tr.completedWorkerGrants[trimmedReqGrant]
			tr.slotPlacementMu.Unlock()
			if okRefused && refusedCached.testID == req.TestID && (refusedCached.createdAt.IsZero() || refusedCached.createdAt.Equal(curCreatedAt)) {
				replayed := refusedCached.resp
				if latest, ok := tr.GetTest(req.TestID); ok {
					replayed.Test = maskManagedTest(latest)
				}
				return replayed
			}
			if ok && cached.testID == req.TestID && (cached.createdAt.IsZero() || cached.createdAt.Equal(curCreatedAt)) {
				replayed := cached.resp
				if latest, ok := tr.GetTest(req.TestID); ok {
					replayed.Test = maskManagedTest(latest)
				}
				return replayed
			}
		}
		if durableOutcome != nil {
			resp.CommittedInWindow = true
			resp.Accepted = false
			resp.OutcomeStatus = firstNonEmpty(durableOutcome.OutcomeStatus, curStatus)
			resp.ErrorCode = durableOutcome.ErrorCode
			resp.ErrorMessage = durableOutcome.ErrorMessage
			resp.DeferToPendingReason = durableOutcome.DeferToPendingReason
			resp.BlockingConflicts = append([]LaunchConflict(nil), durableOutcome.BlockingConflicts...)
			resp.CapacityAdvisory = cloneCapacityAdvisory(durableOutcome.CapacityAdvisory)
			resp.OverrideAvailable = durableOutcome.OverrideAvailable
			resp.CancelAvailable = durableOutcome.CancelAvailable
			if resp.ErrorCode == "script_shakeout_failed" {
				resp.ScriptShakeout = &ScriptShakeoutReport{
					Passed:  false,
					Summary: firstNonEmpty(resp.ErrorMessage, strings.TrimSpace(curErr), "script shakeout evidence failed; full load test has not started"),
				}
			}
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			return resp
		}
		if matchedGrant && strings.EqualFold(strings.TrimSpace(curStatus), "SHAKEOUT_REVIEW") {
			summary := firstNonEmpty(strings.TrimSpace(curErr), "script shakeout evidence failed; full load test has not started")
			resp.CommittedInWindow = true
			resp.Accepted = false
			resp.OutcomeStatus = "SHAKEOUT_REVIEW"
			resp.ErrorCode = "script_shakeout_failed"
			resp.ErrorMessage = summary
			resp.ScriptShakeout = &ScriptShakeoutReport{Passed: false, Summary: summary}
			resp.OverrideAvailable = true
			resp.CancelAvailable = true
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			return resp
		}
		if matchedGrant && strings.EqualFold(strings.TrimSpace(curStatus), "PENDING") && strings.TrimSpace(curPendingReason) != "" {
			trimmedReason := strings.TrimSpace(curPendingReason)
			lowerReason := strings.ToLower(trimmedReason)
			resp.CommittedInWindow = true
			resp.Accepted = false
			resp.OutcomeStatus = "PENDING"
			switch {
			case lowerReason == "waiting for controller capacity" ||
				strings.HasPrefix(lowerReason, "waiting for controller capacity:") ||
				strings.HasPrefix(lowerReason, "waiting for peak pod capacity:"):
				resp.DeferToPendingReason = trimmedReason
			case strings.HasPrefix(trimmedReason, pendingScriptShakeoutManualReviewReasonPrefix):
				summary := firstNonEmpty(strings.TrimSpace(strings.TrimPrefix(trimmedReason, pendingScriptShakeoutManualReviewReasonPrefix)), trimmedReason)
				resp.ErrorCode = "script_shakeout_failed"
				resp.ErrorMessage = summary
				resp.ScriptShakeout = &ScriptShakeoutReport{Passed: false, Summary: summary}
				resp.OverrideAvailable = true
				resp.CancelAvailable = true
			case strings.HasPrefix(trimmedReason, pendingRetryableShakeoutEvidenceReasonPrefix):
				resp.ErrorCode = "retryable_secret_requirement"
				resp.ErrorMessage = firstNonEmpty(strings.TrimSpace(strings.TrimPrefix(trimmedReason, pendingRetryableShakeoutEvidenceReasonPrefix)), trimmedReason)
			case strings.HasPrefix(trimmedReason, pendingCapacityAuthorizationReasonPrefix):
				resp.ErrorCode = "capacity_shortfall"
				resp.OverrideAvailable = true
				resp.ErrorMessage = firstNonEmpty(strings.TrimSpace(strings.TrimPrefix(trimmedReason, pendingCapacityAuthorizationReasonPrefix)), trimmedReason)
			case strings.HasPrefix(trimmedReason, pendingSecretRequirementsReasonPrefix):
				resp.ErrorCode = "retryable_secret_requirement"
				resp.ErrorMessage = firstNonEmpty(strings.TrimSpace(strings.TrimPrefix(trimmedReason, pendingSecretRequirementsReasonPrefix)), trimmedReason)
			case strings.Contains(lowerReason, errNoUsableGenerator.Error()) || trimmedReason == pendingNoUsableGeneratorReason:
				resp.ErrorCode = "no_usable_generator"
				resp.ErrorMessage = trimmedReason
			default:
				resp.ErrorCode = "start_admission_temporarily_unavailable"
				resp.ErrorMessage = trimmedReason
				resp.RetryAfterSeconds = 1
			}
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			return resp
		}
		resp.RefusedPreWindow = true
		resp.ErrorCode = "execution_term_ended"
		resp.ErrorMessage = fmt.Sprintf("grant %s is no longer active (placement_state=%s)", req.GrantID, curPS)
		return resp
	}
	wasUnboundBeforeGrant := test.executionSlot == 0 && test.durableExecutionGeneration == 0 && test.executionGeneration == 0
	expectedProjectID := normalizeProjectID(test.ProjectID)
	expectedStartTime := test.CreatedAt.UTC().Truncate(time.Microsecond)
	expectedIncarnation := managedTestRunIncarnation(test)
	tr.mu.RUnlock()

	if err := s.bindAndValidateSlotGeneratorTargets(req.GrantSlot); err != nil {
		slog.Warn("failed to bind generator targets before worker grant execution", "test_id", req.TestID, "slot", req.GrantSlot, "error", err)
	}
	if gateErr := tr.startGeneratorAvailabilityErrorFor(req.TestID); gateErr != nil {
		resp.RefusedPreWindow = true
		encodeStartErrorForGrantResponse(gateErr, &resp)
		return resp
	}
	if err := tr.validateRetiredExecution(req.TestID, ""); err != nil {
		resp.RefusedPreWindow = true
		encodeStartErrorForGrantResponse(err, &resp)
		return resp
	}
	if err := tr.validateStartSecretRequirements(req.TestID); err != nil {
		resp.RefusedPreWindow = true
		encodeStartErrorForGrantResponse(err, &resp)
		return resp
	}

	opts := StartTestOptions{
		OverrideCapacityShortfall:   req.OverrideCapacityShortfall,
		OverrideScriptShakeoutError: req.OverrideScriptShakeoutError,
		SkipLaunchWindowPreflight:   req.SkipLaunchWindowPreflight,
		excludeScheduleID:           req.ExcludeScheduleID,
		actor:                       req.Actor,
	}
	if _, err := tr.validateScriptShakeoutPassForStart(req.TestID, opts, &workerTerm); err != nil {
		resp.RefusedPreWindow = true
		encodeStartErrorForGrantResponse(err, &resp)
		return resp
	}

	needShakeout := tr.scriptShakeoutRequiredForStart(req.TestID, opts)
	reservationCtx, cancelReservation := tr.executionOperationContext(context.Background())
	defer cancelReservation()
	if needShakeout {
		opts.shakeoutAdmissionReservation = &shakeoutAdmissionReservation{ctx: reservationCtx}
		defer func() {
			tr.mu.Lock()
			if cur := tr.tests[req.TestID]; cur != nil && cur.shakeoutAdmissionReservation == opts.shakeoutAdmissionReservation {
				cur.shakeoutAdmissionReservation = nil
			}
			tr.mu.Unlock()
		}()
	}

	var shakeoutInputFingerprint scriptShakeoutInputFingerprint
	var shakeoutTest *ManagedTest
	var wasPending bool
	var pendingSinceBeforeShakeout *time.Time
	for attempt := 0; attempt < startAdmissionPhaseAttempts; attempt++ {
		retryable := attempt+1 < startAdmissionPhaseAttempts
		preEvidence, evErr := tr.loadStartLaunchEvidence(req.TestID, time.Now().UTC())
		if evErr != nil {
			if retryable && errors.Is(evErr, errStartAdmissionEvidenceStale) {
				continue
			}
			encodeStartErrorForGrantResponse(evErr, &resp)
			resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
			return resp
		}

		needShakeout = tr.scriptShakeoutRequiredForStart(req.TestID, opts)
		if needShakeout {
			if opts.shakeoutAdmissionReservation == nil {
				opts.shakeoutAdmissionReservation = &shakeoutAdmissionReservation{ctx: reservationCtx}
				defer func() {
					tr.mu.Lock()
					if cur := tr.tests[req.TestID]; cur != nil && cur.shakeoutAdmissionReservation == opts.shakeoutAdmissionReservation {
						cur.shakeoutAdmissionReservation = nil
					}
					tr.mu.Unlock()
				}()
			}
			fp, fpErr := tr.scriptShakeoutExecutableFingerprint(req.TestID)
			if fpErr != nil {
				if retryable && errors.Is(fpErr, errStartAdmissionEvidenceStale) {
					continue
				}
				encodeStartErrorForGrantResponse(fpErr, &resp)
				resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
				return resp
			}
			shakeoutInputFingerprint = fp
		}

		tr.mu.Lock()
		test = tr.tests[req.TestID]
		if test == nil || managedTestEffectivePlacementState(test) != "granted" || test.grantID != req.GrantID {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = "grant state changed before worker commit"
			return resp
		}
		if !tr.executionLeaseTermLocallyCurrent(workerTerm) {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = errNotExecutionLeader.Error()
			return resp
		}
		if err := tr.validateStartLaunchEvidenceFenceLocked(preEvidence); err != nil {
			tr.mu.Unlock()
			if retryable && errors.Is(err, errStartAdmissionEvidenceStale) {
				continue
			}
			encodeStartErrorForGrantResponse(err, &resp)
			resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
			return resp
		}
		workerPhase1Now := atMicrosecond(time.Now().UTC())
		phase1MinAnchor := grantStopAtMinAnchorLocked(test, req.IssuedAt)
		workerPhase1StopAtNow := stopAtEffectiveNowForMinAnchor(workerPhase1Now, phase1MinAnchor)
		if stopErr := stopAtStartWindowError(test, workerPhase1StopAtNow); stopErr != nil {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(stopErr, &resp)
			return resp
		}
		if quotaDurErr := stopAtProjectMaxDurationError(test, workerPhase1StopAtNow, preEvidence.launchWindow.projectQuota); quotaDurErr != nil {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(quotaDurErr, &resp)
			return resp
		}
		tr.refreshCapacityAdvisoryLocked(test)
		effectiveOpts := startOptionsWithAuthorization(test, opts)
		if err := buildStartGovernanceError(req.TestID, test.CapacityAdvisory, effectiveOpts); err != nil {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(err, &resp)
			return resp
		}
		javaConflicts, placementConflicts, conflictErr := tr.startRuntimeGateConflictsLocked(test, preEvidence)
		if conflictErr != nil {
			tr.mu.Unlock()
			if retryable && errors.Is(conflictErr, errStartAdmissionEvidenceStale) {
				continue
			}
			encodeStartErrorForGrantResponse(conflictErr, &resp)
			resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
			return resp
		}
		if len(javaConflicts) > 0 {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(fmt.Errorf("%s: %s", javaConflicts[0].Code, javaConflicts[0].Message), &resp)
			return resp
		}
		if len(placementConflicts) > 0 {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(&StartPlacementConflictError{Conflicts: placementConflicts}, &resp)
			return resp
		}
		if blocked, reason := tr.evaluateLocalPodPlacementBlockLocked(test); blocked {
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			resp.DeferToPendingReason = reason
			return resp
		}

		if needShakeout {
			prevSlot := test.executionSlot
			prevPS := test.placementState
			prevIntended := test.intendedSlot
			prevStatus := test.Status
			prevPendingSince := cloneTimePtr(test.PendingSince)
			prevPendingReason := test.PendingReason
			prevQueuePos := test.QueuePosition
			prevError := test.Error
			prevAuth := cloneQueuedStartAuthorization(test.StartAuthorization)
			prevFence := test.executionFence
			prevGen := test.executionGeneration
			prevToken := test.passiveOperationToken
			prevAdmRes := test.shakeoutAdmissionReservation
			prevExpProj := test.expectedProjectUpdatedAt
			prevExpRev := test.expectedStartAdmissionRevision
			actorSnap, actorChanged := applyTestStartedByActor(test, opts.actor)
			applyRequestedStartAuthorizations(test, opts, time.Now().UTC())
			clearGrantStartOptionsLocked(test)

			test.executionSlot = req.GrantSlot
			test.placementState = "in_window"
			test.intendedSlot = req.GrantSlot
			claimed, claimErr := tr.claimPassiveExecutionFenceLocked(test, &workerTerm)
			if claimErr != nil {
				test.executionSlot = prevSlot
				test.placementState = prevPS
				test.intendedSlot = prevIntended
				test.StartAuthorization = prevAuth
				if actorChanged {
					restoreTestStartedByActor(test, actorSnap)
				}
				tr.mu.Unlock()
				resp.RefusedPreWindow = true
				encodeStartErrorForGrantResponse(claimErr, &resp)
				return resp
			}
			if err := tr.installTestExecutionContextLocked(test, &workerTerm); err != nil {
				if claimed {
					test.executionFence = prevFence
					test.executionGeneration = prevGen
					test.passiveOperationToken = prevToken
				}
				test.executionSlot = prevSlot
				test.placementState = prevPS
				test.intendedSlot = prevIntended
				test.StartAuthorization = prevAuth
				if actorChanged {
					restoreTestStartedByActor(test, actorSnap)
				}
				tr.mu.Unlock()
				resp.RefusedPreWindow = true
				encodeStartErrorForGrantResponse(err, &resp)
				return resp
			}

			test.expectedProjectUpdatedAt = preEvidence.launchWindow.projectQuota.updatedAt
			test.expectedStartAdmissionRevision = preEvidence.startAdmissionRevision
			test.Status = "SHAKEOUT"
			test.PendingSince = nil
			test.PendingReason = ""
			setQueuedStartAuthorizationPendingReason(test, "")
			test.QueuePosition = 0
			test.Error = ""
			test.shakeoutAdmissionReservation = opts.shakeoutAdmissionReservation
			test.pendingGrantAcceptance = &storage.TestStartGrantAcceptance{
				GrantID:            req.GrantID,
				ExpectedGeneration: req.GrantGeneration,
			}
			owned, persistErr := tr.persistManagedTestStartOutsideLockLocked(test, "SHAKEOUT")
			if owned {
				test.pendingGrantAcceptance = nil
			}
			if persistErr != nil {
				if owned {
					clearScriptShakeoutContextLocked(test)
					test.executionSlot = prevSlot
					test.placementState = prevPS
					test.intendedSlot = prevIntended
					test.executionFence = prevFence
					test.executionGeneration = prevGen
					test.passiveOperationToken = prevToken
					test.Status = prevStatus
					test.PendingSince = prevPendingSince
					test.PendingReason = prevPendingReason
					test.QueuePosition = prevQueuePos
					test.Error = prevError
					test.StartAuthorization = prevAuth
					test.shakeoutAdmissionReservation = prevAdmRes
					test.expectedProjectUpdatedAt = prevExpProj
					test.expectedStartAdmissionRevision = prevExpRev
					if actorChanged {
						restoreTestStartedByActor(test, actorSnap)
					}
				}
				tr.mu.Unlock()
				if owned && retryable && errors.Is(persistErr, errStartAdmissionEvidenceStale) {
					continue
				}
				if !owned {
					return s.resolveWorkerPostCommitOwnershipLossGrantResponse(
						req, expectedProjectID, expectedStartTime, expectedIncarnation,
						"persist grant shakeout state", persistErr, true, false,
					)
				}
				encodeStartErrorForGrantResponse(fmt.Errorf("persist grant shakeout state: %w", persistErr), &resp)
				resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
				return resp
			}
			releasePassiveOperationTokenLocked(test)
			recordCommittedGrantIDLocked(test, req.GrantID)
			test.grantSlot = 0
			test.grantOwnerID = ""
			test.grantGeneration = 0
			test.grantID = ""
			test.grantStateSeq = tr.grantStateSeq.Add(1)
			tr.broadcastEvent("script_shakeout_started", cloneManagedTestLifecycleEvent(test))
			shakeoutTest = test
			wasPending = req.FromPromotion || strings.EqualFold(strings.TrimSpace(prevStatus), "PENDING")
			if wasPending {
				if prevPendingSince != nil && !prevPendingSince.IsZero() {
					ts := prevPendingSince.UTC()
					pendingSinceBeforeShakeout = &ts
				} else {
					ts := time.Now().UTC()
					pendingSinceBeforeShakeout = &ts
				}
			}
			tr.mu.Unlock()
			break
		}

		// Case A: Direct Grant -> INITIALIZING (no shakeout required).
		prevSlot := test.executionSlot
		prevPS := test.placementState
		prevIntended := test.intendedSlot
		prevGrantSlot := test.grantSlot
		prevGrantOwner := test.grantOwnerID
		prevGrantGen := test.grantGeneration
		prevGrantID := test.grantID
		prevStatus := test.Status
		prevPendingSince := cloneTimePtr(test.PendingSince)
		prevPendingReason := test.PendingReason
		prevQueuePos := test.QueuePosition
		prevError := test.Error
		prevCtx := test.executionCtx
		prevCancel := test.cancel
		prevBackend := test.executionBackend
		prevFence := test.executionFence
		prevGen := test.executionGeneration
		prevToken := test.passiveOperationToken
		prevAuth := cloneQueuedStartAuthorization(test.StartAuthorization)
		prevExpProj := test.expectedProjectUpdatedAt
		prevExpRev := test.expectedStartAdmissionRevision
		prevStopAtMinAnchor := test.stopAtMinAnchorAt
		actorSnap, actorChanged := applyTestStartedByActor(test, opts.actor)
		applyRequestedStartAuthorizations(test, opts, time.Now().UTC())
		clearGrantStartOptionsLocked(test)

		test.expectedProjectUpdatedAt = preEvidence.launchWindow.projectQuota.updatedAt
		test.expectedStartAdmissionRevision = preEvidence.startAdmissionRevision
		if !phase1MinAnchor.IsZero() && phase1MinAnchor.After(test.stopAtMinAnchorAt) {
			test.stopAtMinAnchorAt = phase1MinAnchor
		}
		test.executionSlot = req.GrantSlot
		test.placementState = "in_window"
		test.intendedSlot = req.GrantSlot
		test.grantSlot = 0
		test.grantOwnerID = ""
		test.grantGeneration = 0
		test.grantID = ""
		test.pendingGrantAcceptance = &storage.TestStartGrantAcceptance{
			GrantID:            req.GrantID,
			ExpectedGeneration: req.GrantGeneration,
		}
		stopAtSnap, stopAtErr := recomputeManagedTestDurationForStopAtLocked(test, workerPhase1StopAtNow)
		if stopAtErr != nil {
			test.stopAtMinAnchorAt = prevStopAtMinAnchor
			test.pendingGrantAcceptance = nil
			test.executionSlot = prevSlot
			test.placementState = prevPS
			test.intendedSlot = prevIntended
			test.grantSlot = prevGrantSlot
			test.grantOwnerID = prevGrantOwner
			test.grantGeneration = prevGrantGen
			test.grantID = prevGrantID
			test.StartAuthorization = prevAuth
			test.expectedProjectUpdatedAt = prevExpProj
			test.expectedStartAdmissionRevision = prevExpRev
			if actorChanged {
				restoreTestStartedByActor(test, actorSnap)
			}
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(stopAtErr, &resp)
			return resp
		}
		if err := tr.markTestInitializingLockedWithExpectedTerm(test, &workerTerm); err != nil {
			restoreManagedTestDurationSnapshotLocked(test, stopAtSnap)
			test.stopAtMinAnchorAt = prevStopAtMinAnchor
			test.pendingGrantAcceptance = nil
			test.executionSlot = prevSlot
			test.placementState = prevPS
			test.intendedSlot = prevIntended
			test.grantSlot = prevGrantSlot
			test.grantOwnerID = prevGrantOwner
			test.grantGeneration = prevGrantGen
			test.grantID = prevGrantID
			test.StartAuthorization = prevAuth
			test.expectedProjectUpdatedAt = prevExpProj
			test.expectedStartAdmissionRevision = prevExpRev
			if actorChanged {
				restoreTestStartedByActor(test, actorSnap)
			}
			tr.mu.Unlock()
			resp.RefusedPreWindow = true
			encodeStartErrorForGrantResponse(err, &resp)
			return resp
		}
		owned, persistErr := tr.persistManagedTestStartOutsideLockLocked(test, "INITIALIZING")
		if owned {
			test.pendingGrantAcceptance = nil
		}
		if persistErr != nil {
			if owned {
				if test.cancel != nil {
					test.cancel()
				}
				test.executionSlot = prevSlot
				test.placementState = prevPS
				test.intendedSlot = prevIntended
				test.grantSlot = prevGrantSlot
				test.grantOwnerID = prevGrantOwner
				test.grantGeneration = prevGrantGen
				test.grantID = prevGrantID
				test.Status = prevStatus
				test.PendingSince = prevPendingSince
				test.PendingReason = prevPendingReason
				test.QueuePosition = prevQueuePos
				test.Error = prevError
				test.executionCtx = prevCtx
				test.cancel = prevCancel
				test.executionBackend = prevBackend
				test.executionFence = prevFence
				test.executionGeneration = prevGen
				test.passiveOperationToken = prevToken
				test.StartAuthorization = prevAuth
				test.expectedProjectUpdatedAt = prevExpProj
				test.expectedStartAdmissionRevision = prevExpRev
				test.stopAtMinAnchorAt = prevStopAtMinAnchor
				restoreManagedTestDurationSnapshotLocked(test, stopAtSnap)
				if actorChanged {
					restoreTestStartedByActor(test, actorSnap)
				}
			}
			tr.mu.Unlock()
			if owned && retryable && errors.Is(persistErr, errStartAdmissionEvidenceStale) {
				continue
			}
			if !owned {
				return s.resolveWorkerPostCommitOwnershipLossGrantResponse(
					req, expectedProjectID, expectedStartTime, expectedIncarnation,
					"persist initializing grant state", persistErr, true, false,
				)
			}
			encodeStartErrorForGrantResponse(fmt.Errorf("persist initializing grant state: %w", persistErr), &resp)
			resp.RefusedPreWindow = resp.ErrorCode != "start_admission_temporarily_unavailable" && resp.ErrorCode != "execution_term_ended"
			return resp
		}
		if prevCancel != nil {
			prevCancel()
		}
		releasePassiveOperationTokenLocked(test)
		recordCommittedGrantIDLocked(test, req.GrantID)
		tr.recordTestStartActivity(test, opts.actor)
		prepared := test
		tr.mu.Unlock()

		go tr.runTest(prepared)
		resp.Accepted = true
		resp.CommittedInWindow = true
		if !req.AsyncDispatch {
			if latest, ok := s.waitForStartResponseState(req.TestID); ok {
				resp.OutcomeStatus = latest.Status
				resp.Test = maskManagedTest(latest)
				return resp
			}
		}
		if latest, ok := tr.GetTest(req.TestID); ok {
			resp.OutcomeStatus = latest.Status
			resp.Test = maskManagedTest(latest)
		} else {
			resp.OutcomeStatus = "INITIALIZING"
		}
		return resp
	}

	// Worker has now durably entered 'in_window' in SHAKEOUT under GrantAcceptance.
	resp.CommittedInWindow = true

	report, opErr := tr.runScriptShakeoutReport(shakeoutTest)
	if opErr != nil {
		if !tr.executionLeaseTermCurrent(workerTerm) {
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = errNotExecutionLeader.Error()
		} else {
			encodeStartErrorForGrantResponse(opErr, &resp)
		}
		tr.notifyPrimaryMirrorWake()
		return resp
	}
	schedulePendingShakeoutOutcomeRetry := func(pendingOutcome pendingScriptShakeoutOutcome, failureErr error, clearGrant bool, promoteOnSuccess bool, releaseSlot bool, waitKind string, terminalError string, pendingReason string) {
		if s == nil {
			return
		}
		pendingOutcome.HasWakeMetadata = true
		pendingOutcome.WakePromoteOnSuccess = promoteOnSuccess
		pendingOutcome.WakeWaitKind = waitKind
		pendingOutcome.WakeTerminalError = terminalError
		pendingOutcome.WakePendingReason = pendingReason
		tr.mu.Lock()
		if cur := tr.tests[req.TestID]; cur != nil && cur.pendingScriptShakeoutOutcome != nil {
			cur.pendingScriptShakeoutOutcome.HasWakeMetadata = true
			cur.pendingScriptShakeoutOutcome.WakePromoteOnSuccess = promoteOnSuccess
			cur.pendingScriptShakeoutOutcome.WakeWaitKind = waitKind
			cur.pendingScriptShakeoutOutcome.WakeTerminalError = terminalError
			cur.pendingScriptShakeoutOutcome.WakePendingReason = pendingReason
		}
		tr.mu.Unlock()
		termCopy := workerTerm
		testID := req.TestID
		grantIDCopy := req.GrantID
		outcomeSeed := pendingOutcome
		outcomeSeed.Report = cloneScriptShakeoutReport(pendingOutcome.Report)
		outcomeSeed.PendingSince = cloneTimePtr(pendingOutcome.PendingSince)
		cacheCompletedOutcome := func(status, curErr string, gateReport *ScriptShakeoutReport) {
			finalResp := executeStartGrantResponse{
				GrantID:           grantIDCopy,
				GrantOwnerID:      termCopy.ownerID,
				GrantGeneration:   termCopy.generation,
				CommittedInWindow: true,
				Accepted:          false,
				OutcomeStatus:     status,
			}
			if status == "SHAKEOUT_REVIEW" {
				summary := firstNonEmpty(strings.TrimSpace(curErr), strings.TrimSpace(terminalError), "script shakeout evidence failed; full load test has not started")
				finalResp.ErrorCode = "script_shakeout_failed"
				finalResp.ErrorMessage = summary
				finalResp.OverrideAvailable = true
				finalResp.CancelAvailable = true
				if gateReport != nil {
					copiedReport := cloneScriptShakeoutReport(*gateReport)
					finalResp.ScriptShakeout = &copiedReport
				} else if !outcomeSeed.Report.Passed {
					copiedReport := cloneScriptShakeoutReport(outcomeSeed.Report)
					finalResp.ScriptShakeout = &copiedReport
				} else {
					finalResp.ScriptShakeout = &ScriptShakeoutReport{Passed: false, Summary: summary}
				}
			} else if status == "PENDING" && waitKind == "pod" {
				finalResp.DeferToPendingReason = pendingReason
			} else if failureErr != nil {
				encodeStartErrorForGrantResponse(failureErr, &finalResp)
			} else if status == "PENDING" || status == "QUEUED" {
				finalResp.ErrorCode = "start_admission_temporarily_unavailable"
				finalResp.ErrorMessage = firstNonEmpty(strings.TrimSpace(outcomeSeed.PendingReason), "awaiting re-admission after script shakeout")
				finalResp.RetryAfterSeconds = 1
			}
			tr.recordCompletedWorkerGrantOutcome(grantIDCopy, testID, observedTestCreatedAt, finalResp)
		}
		emitPostShakeoutWake := func(status string) {
			if status == "SHAKEOUT_REVIEW" {
				tr.notifyPrimaryPromotionWakeWithGrantTerminalError(testID, grantIDCopy, "post_shakeout_outcome", "")
				return
			}
			if promoteOnSuccess {
				tr.notifyPrimaryPromotionWakeWithGrantDetails(testID, grantIDCopy, "post_shakeout_pending", waitKind, pendingReason, terminalError)
				return
			}
			tr.notifyPrimaryPromotionWakeWithGrantTerminalError(testID, grantIDCopy, "post_shakeout_outcome", terminalError)
		}
		s.launchBackground(func() {
			delay := 50 * time.Millisecond
			for tr.executionSlotRetryAllowed(termCopy) {
				tr.mu.Lock()
				cur := tr.tests[testID]
				if cur == nil || isTerminalTestStatus(cur.Status) {
					tr.mu.Unlock()
					return
				}
				curStatus := strings.ToUpper(strings.TrimSpace(cur.Status))
				if curStatus != "SHAKEOUT" {
					if curStatus == "PENDING" || curStatus == "QUEUED" || curStatus == "SHAKEOUT_REVIEW" {
						curErrMsg := cur.Error
						fanoutDirty := false
						if clearGrant {
							fanoutDirty = tr.clearNonRunningShakeoutGrantStateLocked(cur, grantIDCopy, curStatus != "SHAKEOUT_REVIEW" && releaseSlot)
						}
						tr.mu.Unlock()
						cacheCompletedOutcome(curStatus, curErrMsg, nil)
						if fanoutDirty {
							tr.notifyFanoutStateChanged()
						}
						emitPostShakeoutWake(curStatus)
						return
					}
					tr.mu.Unlock()
					return
				}
				if tr.durableExecutionFence && (cur.executionFence != termCopy.ownerID || cur.executionGeneration != termCopy.generation) {
					tr.mu.Unlock()
					return
				}
				waitForToken := cur.passiveOperationToken != ""
				if !waitForToken {
					clearScriptShakeoutContextLocked(cur)
					if cur.pendingScriptShakeoutOutcome == nil {
						outcomeCopy := outcomeSeed
						outcomeCopy.Report = cloneScriptShakeoutReport(outcomeSeed.Report)
						outcomeCopy.PendingSince = cloneTimePtr(outcomeSeed.PendingSince)
						cur.pendingScriptShakeoutOutcome = &outcomeCopy
					}
				}
				tr.mu.Unlock()

				if !waitForToken {
					retryErr := tr.resumePendingScriptShakeoutOutcome(testID, &termCopy)
					var gateErr *ScriptShakeoutGateError
					if retryErr == nil || errors.As(retryErr, &gateErr) {
						tr.mu.Lock()
						cur = tr.tests[testID]
						if cur == nil || isTerminalTestStatus(cur.Status) {
							tr.mu.Unlock()
							return
						}
						curStatus = strings.ToUpper(strings.TrimSpace(cur.Status))
						if curStatus == "SHAKEOUT" {
							tr.mu.Unlock()
						} else {
							if curStatus != "PENDING" && curStatus != "QUEUED" && curStatus != "SHAKEOUT_REVIEW" {
								tr.mu.Unlock()
								return
							}
							curErrMsg := cur.Error
							fanoutDirty := false
							if clearGrant {
								fanoutDirty = tr.clearNonRunningShakeoutGrantStateLocked(cur, grantIDCopy, retryErr == nil && curStatus != "SHAKEOUT_REVIEW" && releaseSlot)
							}
							tr.mu.Unlock()
							var gateReport *ScriptShakeoutReport
							if gateErr != nil {
								gateReport = gateErr.Report
							}
							cacheCompletedOutcome(curStatus, curErrMsg, gateReport)
							if fanoutDirty {
								tr.notifyFanoutStateChanged()
							}
							emitPostShakeoutWake(curStatus)
							return
						}
					} else if !shakeoutOutcomePersistRetryable(retryErr) {
						tr.clearNonRunningShakeoutOutcomeOnError(testID)
						if errors.Is(retryErr, errStoredTestTransitionFenced) && tr.testStore != nil {
							tr.mu.RLock()
							stillShakeout := tr.tests[testID] != nil && strings.EqualFold(strings.TrimSpace(tr.tests[testID].Status), "SHAKEOUT") && tr.tests[testID].durableExecutionGeneration > 0
							tr.mu.RUnlock()
							if stillShakeout {
								if rec, recErr := tr.testStore.GetTest(testID); recErr == nil && rec != nil &&
									!strings.EqualFold(strings.TrimSpace(rec.Status), "SHAKEOUT") &&
									recordEffectivePlacementState(rec) == "unbound" &&
									rec.ExecutionSlot == 0 && rec.ExecutionGeneration == 0 {
									tr.mu.Lock()
									if cur := tr.tests[testID]; cur != nil && cur.passiveOperationToken == "" && cur.cancel == nil && cur.executionCtx == nil && strings.EqualFold(strings.TrimSpace(cur.Status), "SHAKEOUT") {
										cur.executionSlot = 0
										cur.durableExecutionGeneration = 0
									}
									tr.mu.Unlock()
									tr.refreshTestProjectionFromStore(testID)
								}
							}
						}
						if errors.Is(retryErr, errStoredTestTransitionFenced) && tr.executionSlotRetryAllowed(termCopy) {
							tr.mu.RLock()
							cur := tr.tests[testID]
							curStatus, curErrMsg := "", ""
							if cur != nil {
								curStatus = strings.ToUpper(strings.TrimSpace(cur.Status))
								curErrMsg = cur.Error
							}
							tr.mu.RUnlock()
							if curStatus == "PENDING" || curStatus == "QUEUED" || curStatus == "SHAKEOUT_REVIEW" {
								cacheCompletedOutcome(curStatus, curErrMsg, nil)
								emitPostShakeoutWake(curStatus)
							}
						}
						return
					}
				}
				timer := time.NewTimer(delay)
				select {
				case <-tr.shutdownDone():
					timer.Stop()
					return
				case <-timer.C:
				}
				delay = min(delay*2, time.Second)
			}
		})
	}
	releasePreExecSlot := wasUnboundBeforeGrant && shakeoutInputFingerprint.ReusableAfterRestart
	if report.Passed {
		currentSHA256, fingerprintErr := tr.scriptShakeoutExecutableFingerprint(req.TestID)
		switch {
		case fingerprintErr != nil:
			if retryableStartSecretRequirement(fingerprintErr) {
				verifyPassStatus := "QUEUED"
				var verifyPendingSince *time.Time
				verifyPendingReason := ""
				if wasPending {
					verifyPassStatus = "PENDING"
					verifyPendingSince = cloneTimePtr(pendingSinceBeforeShakeout)
					if verifyPendingSince == nil {
						ts := time.Now().UTC()
						verifyPendingSince = &ts
					}
					verifyPendingReason = "awaiting capacity after script shakeout"
				}
				verifyLastGrant := &LastGrantOutcomeSnapshot{
					GrantID:       strings.TrimSpace(req.GrantID),
					OutcomeStatus: verifyPassStatus,
					ErrorCode:     "start_admission_temporarily_unavailable",
					ErrorMessage:  firstNonEmpty(verifyPendingReason, "awaiting re-admission after script shakeout"),
				}
				err := tr.markScriptShakeoutVerificationPendingWithOutcome(
					req.TestID, report, shakeoutInputFingerprint, verifyPassStatus, verifyPendingSince, verifyPendingReason, &workerTerm, fingerprintErr, false, verifyLastGrant, releasePreExecSlot,
				)
				if shakeoutOutcomePersistRetryable(err) {
					pendingOutcome := pendingScriptShakeoutOutcome{
						Report:                cloneScriptShakeoutReport(report),
						ExecutableFingerprint: shakeoutInputFingerprint,
						ExecutionTerm:         workerTerm,
						PassStatus:            verifyPassStatus,
						PendingSince:          cloneTimePtr(verifyPendingSince),
						PendingReason:         verifyPendingReason,
						LastGrantOutcome:      verifyLastGrant,
						ReleaseSlotPlacement:  releasePreExecSlot,
						VerificationPending:   true,
					}
					schedulePendingShakeoutOutcomeRetry(pendingOutcome, nil, true, wasPending, releasePreExecSlot, "retry", "", "")
					resp.OutcomeStatus = "SHAKEOUT"
				} else {
					tr.clearNonRunningShakeoutOutcomeOnError(req.TestID)
					resp.OutcomeStatus = verifyPassStatus
				}
				if latest, ok := tr.GetTest(req.TestID); ok {
					resp.Test = maskManagedTest(latest)
					if !shakeoutOutcomePersistRetryable(err) {
						resp.OutcomeStatus = latest.Status
					}
				}
				encodeStartErrorForGrantResponse(err, &resp)
				return resp
			}
			report.Passed = false
			report.Summary = "Script shakeout completed, but its executable input evidence could not be verified; full load test has not started."
			report.Results = append(report.Results, ScriptShakeoutResult{GroupName: "executable inputs", Status: "failed", Error: fingerprintErr.Error()})
		case currentSHA256 != shakeoutInputFingerprint:
			report.Passed = false
			report.Summary = "Script shakeout inputs changed while the check was running; full load test has not started."
			report.Results = append(report.Results, ScriptShakeoutResult{GroupName: "executable inputs", Status: "failed", Error: "the executable snapshot or a versioned secret source changed during shakeout"})
		default:
			shakeoutInputFingerprint = currentSHA256
			releasePreExecSlot = wasUnboundBeforeGrant && currentSHA256.ReusableAfterRestart
		}
	}
	if !report.Passed {
		reportCopy := cloneScriptShakeoutReport(report)
		reviewLastGrant := buildLastGrantOutcomeSnapshot(req.GrantID, "SHAKEOUT_REVIEW", &ScriptShakeoutGateError{
			TestID: req.TestID,
			Report: &reportCopy,
		}, "")
		reviewOutcome := pendingScriptShakeoutOutcome{
			Report:           cloneScriptShakeoutReport(report),
			ExecutionTerm:    workerTerm,
			LastGrantOutcome: reviewLastGrant,
		}
		gateErr := tr.markScriptShakeoutOutcome(req.TestID, reviewOutcome, &workerTerm)
		var gateFailedErr *ScriptShakeoutGateError
		outcomePersisted := errors.As(gateErr, &gateFailedErr)
		if !outcomePersisted && gateErr != nil && shakeoutOutcomePersistRetryable(gateErr) {
			schedulePendingShakeoutOutcomeRetry(reviewOutcome, nil, true, false, false, "", "", "")
			resp.OutcomeStatus = "SHAKEOUT"
		} else if outcomePersisted {
			tr.mu.Lock()
			fanoutDirty := tr.clearNonRunningShakeoutGrantStateLocked(tr.tests[req.TestID], req.GrantID, false)
			tr.mu.Unlock()
			if fanoutDirty {
				tr.notifyFanoutStateChanged()
			}
			tr.notifyPrimaryPromotionWake(req.TestID, "post_shakeout_outcome")
			resp.OutcomeStatus = "SHAKEOUT_REVIEW"
		} else {
			tr.clearNonRunningShakeoutOutcomeOnError(req.TestID)
		}
		if latest, ok := tr.GetTest(req.TestID); ok {
			resp.Test = maskManagedTest(latest)
			if resp.OutcomeStatus == "" {
				resp.OutcomeStatus = latest.Status
			}
		}
		encodeStartErrorForGrantResponse(gateErr, &resp)
		return resp
	}

	exitShakeoutWindowAfterLaunchFailure := func(failureErr error) {
		passStatus := "QUEUED"
		var pendingSince *time.Time
		pendingReason := ""
		terminalWakeErr := ""
		if wasPending {
			passStatus = "PENDING"
			pendingSince = cloneTimePtr(pendingSinceBeforeShakeout)
			if pendingSince == nil {
				ts := time.Now().UTC()
				pendingSince = &ts
			}
			var capShortfall *CapacityShortfallError
			switch {
			case errors.As(failureErr, &capShortfall):
				pendingReason = pendingCapacityAuthorizationReasonPrefix + " " + failureErr.Error()
			case retryableStartSecretRequirement(failureErr):
				pendingReason = pendingSecretRequirementsReasonPrefix + " " + failureErr.Error()
			default:
				pendingReason = formatPendingPromotionDeferralReason(req.TestID, failureErr.Error())
			}
			if isTerminalPendingRemotePromotionError(failureErr) {
				terminalWakeErr = failureErr.Error()
			}
		} else if !isRetryableScheduledRemoteRefusal(failureErr) {
			terminalWakeErr = failureErr.Error()
		}
		pendingOutcome := pendingScriptShakeoutOutcome{
			Report:                cloneScriptShakeoutReport(report),
			ExecutableFingerprint: shakeoutInputFingerprint,
			ExecutionTerm:         workerTerm,
			PassStatus:            passStatus,
			PendingSince:          pendingSince,
			PendingReason:         pendingReason,
			LastGrantOutcome:      buildLastGrantOutcomeSnapshot(req.GrantID, passStatus, failureErr, ""),
			ReleaseSlotPlacement:  releasePreExecSlot,
		}
		outcomeErr := tr.markScriptShakeoutOutcome(req.TestID, pendingOutcome, &workerTerm)
		if outcomeErr == nil {
			tr.mu.Lock()
			fanoutDirty := tr.clearNonRunningShakeoutGrantStateLocked(tr.tests[req.TestID], req.GrantID, releasePreExecSlot)
			tr.mu.Unlock()
			if fanoutDirty {
				tr.notifyFanoutStateChanged()
			}
			waitKind := "retry"
			if errors.Is(failureErr, errNoUsableGenerator) {
				waitKind = "generator"
			}
			if terminalWakeErr != "" {
				waitKind = ""
			}
			if req.AsyncDispatch {
				if wasPending {
					tr.notifyPrimaryPromotionWakeWithGrantDetails(req.TestID, req.GrantID, "post_shakeout_pending", waitKind, pendingReason, terminalWakeErr)
				} else {
					tr.notifyPrimaryPromotionWakeWithGrantTerminalError(req.TestID, req.GrantID, "post_shakeout_outcome", terminalWakeErr)
				}
			}
			resp.OutcomeStatus = passStatus
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			encodeStartErrorForGrantResponse(failureErr, &resp)
		} else if shakeoutOutcomePersistRetryable(outcomeErr) {
			waitKind := "retry"
			if errors.Is(failureErr, errNoUsableGenerator) {
				waitKind = "generator"
			}
			if terminalWakeErr != "" {
				waitKind = ""
			}
			schedulePendingShakeoutOutcomeRetry(pendingOutcome, failureErr, true, wasPending, releasePreExecSlot, waitKind, terminalWakeErr, pendingReason)
			resp.OutcomeStatus = "SHAKEOUT"
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			encodeStartErrorForGrantResponse(failureErr, &resp)
		} else {
			tr.clearNonRunningShakeoutOutcomeOnError(req.TestID)
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
				resp.OutcomeStatus = latest.Status
			}
			if errors.Is(outcomeErr, errNotExecutionLeader) && !errors.Is(failureErr, errNotExecutionLeader) {
				encodeStartErrorForGrantResponse(outcomeErr, &resp)
			} else {
				encodeStartErrorForGrantResponse(failureErr, &resp)
			}
		}
	}

	// Re-check Phase-2 worker gates and atomically commit InlineShakeoutLaunch -> INITIALIZING.
	for phase2Attempt := 0; phase2Attempt < startAdmissionPhaseAttempts; phase2Attempt++ {
		phase2Retryable := phase2Attempt+1 < startAdmissionPhaseAttempts
		postEvidence, postEvErr := tr.loadStartLaunchEvidence(req.TestID, time.Now().UTC())
		if postEvErr != nil {
			if phase2Retryable && errors.Is(postEvErr, errStartAdmissionEvidenceStale) {
				continue
			}
			exitShakeoutWindowAfterLaunchFailure(postEvErr)
			return resp
		}
		if genErr := tr.startGeneratorAvailabilityErrorFor(req.TestID); genErr != nil {
			exitShakeoutWindowAfterLaunchFailure(genErr)
			return resp
		}

		tr.mu.Lock()
		test = tr.tests[req.TestID]
		if test == nil || test.Status != "SHAKEOUT" || managedTestEffectivePlacementState(test) != "in_window" {
			tr.mu.Unlock()
			resp.ErrorCode = "execution_term_ended"
			resp.ErrorMessage = "shakeout state changed before inline launch commit"
			return resp
		}
		if !tr.executionLeaseTermLocallyCurrent(workerTerm) {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(errNotExecutionLeader)
			return resp
		}
		if fenceErr := tr.validateStartLaunchEvidenceFenceLocked(postEvidence); fenceErr != nil {
			tr.mu.Unlock()
			if phase2Retryable && errors.Is(fenceErr, errStartAdmissionEvidenceStale) {
				continue
			}
			exitShakeoutWindowAfterLaunchFailure(fenceErr)
			return resp
		}
		workerPhase2Now := atMicrosecond(time.Now().UTC())
		phase2MinAnchor := grantStopAtMinAnchorLocked(test, req.IssuedAt)
		workerPhase2StopAtNow := stopAtEffectiveNowForMinAnchor(workerPhase2Now, phase2MinAnchor)
		if stopErr := stopAtStartWindowError(test, workerPhase2StopAtNow); stopErr != nil {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(stopErr)
			return resp
		}
		if quotaDurErr := stopAtProjectMaxDurationError(test, workerPhase2StopAtNow, postEvidence.launchWindow.projectQuota); quotaDurErr != nil {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(quotaDurErr)
			return resp
		}
		tr.refreshCapacityAdvisoryLocked(test)
		effOpts := startOptionsWithAuthorization(test, opts)
		if govErr := buildStartGovernanceError(req.TestID, test.CapacityAdvisory, effOpts); govErr != nil {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(govErr)
			return resp
		}
		jc, pc, rErr := tr.startRuntimeGateConflictsLocked(test, postEvidence)
		if rErr != nil {
			tr.mu.Unlock()
			if phase2Retryable && errors.Is(rErr, errStartAdmissionEvidenceStale) {
				continue
			}
			exitShakeoutWindowAfterLaunchFailure(rErr)
			return resp
		}
		if len(jc) > 0 {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(fmt.Errorf("%s: %s", jc[0].Code, jc[0].Message))
			return resp
		}
		if len(pc) > 0 {
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(&StartPlacementConflictError{Conflicts: pc})
			return resp
		}
		if podBlocked, podReason := tr.evaluateLocalPodPlacementBlockLocked(test); podBlocked {
			tr.mu.Unlock()
			pendingSince := cloneTimePtr(pendingSinceBeforeShakeout)
			if pendingSince == nil {
				ts := time.Now().UTC()
				pendingSince = &ts
			}
			pendingOutcome := pendingScriptShakeoutOutcome{
				Report:                cloneScriptShakeoutReport(report),
				ExecutableFingerprint: shakeoutInputFingerprint,
				ExecutionTerm:         workerTerm,
				PassStatus:            "PENDING",
				PendingSince:          pendingSince,
				PendingReason:         podReason,
				LastGrantOutcome:      buildLastGrantOutcomeSnapshot(req.GrantID, "PENDING", nil, podReason),
				ReleaseSlotPlacement:  releasePreExecSlot,
			}
			outcomeErr := tr.markScriptShakeoutOutcome(req.TestID, pendingOutcome, &workerTerm)
			if outcomeErr != nil {
				if shakeoutOutcomePersistRetryable(outcomeErr) {
					schedulePendingShakeoutOutcomeRetry(pendingOutcome, nil, true, true, releasePreExecSlot, "pod", "", podReason)
					resp.OutcomeStatus = "SHAKEOUT"
					if latest, ok := tr.GetTest(req.TestID); ok {
						resp.Test = maskManagedTest(latest)
					}
				} else {
					tr.clearNonRunningShakeoutOutcomeOnError(req.TestID)
					if latest, ok := tr.GetTest(req.TestID); ok {
						resp.Test = maskManagedTest(latest)
						resp.OutcomeStatus = latest.Status
					}
				}
				encodeStartErrorForGrantResponse(outcomeErr, &resp)
				return resp
			}
			tr.mu.Lock()
			fanoutDirty := tr.clearNonRunningShakeoutGrantStateLocked(tr.tests[req.TestID], req.GrantID, releasePreExecSlot)
			tr.mu.Unlock()
			if fanoutDirty {
				tr.notifyFanoutStateChanged()
			}
			if req.AsyncDispatch {
				tr.notifyPrimaryPromotionWakeWithGrantDetails(req.TestID, req.GrantID, "post_shakeout_pending", "pod", podReason, "")
			}
			resp.OutcomeStatus = "PENDING"
			if latest, ok := tr.GetTest(req.TestID); ok {
				resp.Test = maskManagedTest(latest)
			}
			resp.DeferToPendingReason = podReason
			return resp
		}

		launchPrevSlot := test.executionSlot
		launchPrevPS := test.placementState
		launchPrevIntended := test.intendedSlot
		launchPrevGrantSlot := test.grantSlot
		launchPrevGrantOwner := test.grantOwnerID
		launchPrevGrantGen := test.grantGeneration
		launchPrevGrantID := test.grantID
		launchPrevStatus := test.Status
		launchPrevPendingSince := cloneTimePtr(test.PendingSince)
		launchPrevPendingReason := test.PendingReason
		launchPrevQueuePos := test.QueuePosition
		launchPrevError := test.Error
		launchPrevCtx := test.executionCtx
		launchPrevCancel := test.cancel
		launchPrevBackend := test.executionBackend
		launchPrevFence := test.executionFence
		launchPrevGen := test.executionGeneration
		launchPrevAuth := cloneQueuedStartAuthorization(test.StartAuthorization)
		launchPrevValidatedPass := test.validatedScriptShakeoutPass
		launchPrevValidatedTerm := test.validatedScriptShakeoutTerm
		launchPrevExpProj := test.expectedProjectUpdatedAt
		launchPrevExpRev := test.expectedStartAdmissionRevision

		clearScriptShakeoutContextLocked(test)
		test.executionFence = ""
		test.executionGeneration = 0
		test.passiveOperationToken = ""
		applyScriptShakeoutPass(test, shakeoutInputFingerprint, report, workerTerm)
		clearGrantStartOptionsLocked(test)
		test.expectedProjectUpdatedAt = postEvidence.launchWindow.projectQuota.updatedAt
		test.expectedStartAdmissionRevision = postEvidence.startAdmissionRevision
		test.executionSlot = req.GrantSlot
		test.placementState = "in_window"
		test.intendedSlot = req.GrantSlot
		test.grantSlot = 0
		test.grantOwnerID = ""
		test.grantGeneration = 0
		test.grantID = ""
		test.pendingInlineShakeoutLaunch = &storage.TestStartInlineShakeoutLaunch{
			GrantID:            req.GrantID,
			ExpectedGeneration: req.GrantGeneration,
		}
		var phase2StopAtSnap stopAtDurationSnapshot
		launchPrevStopAtMinAnchor := test.stopAtMinAnchorAt
		rollbackLaunchToShakeoutLocked := func(cancelCurrent bool) {
			if cancelCurrent && test.cancel != nil {
				test.cancel()
			}
			restoreManagedTestDurationSnapshotLocked(test, phase2StopAtSnap)
			test.stopAtMinAnchorAt = launchPrevStopAtMinAnchor
			test.pendingInlineShakeoutLaunch = nil
			test.executionSlot = launchPrevSlot
			test.placementState = launchPrevPS
			test.intendedSlot = launchPrevIntended
			test.grantSlot = launchPrevGrantSlot
			test.grantOwnerID = launchPrevGrantOwner
			test.grantGeneration = launchPrevGrantGen
			test.grantID = launchPrevGrantID
			test.Status = launchPrevStatus
			test.PendingSince = launchPrevPendingSince
			test.PendingReason = launchPrevPendingReason
			test.QueuePosition = launchPrevQueuePos
			test.Error = launchPrevError
			test.executionCtx = launchPrevCtx
			test.cancel = launchPrevCancel
			test.executionBackend = launchPrevBackend
			test.executionFence = launchPrevFence
			test.executionGeneration = launchPrevGen
			test.StartAuthorization = launchPrevAuth
			test.validatedScriptShakeoutPass = launchPrevValidatedPass
			test.validatedScriptShakeoutTerm = launchPrevValidatedTerm
			test.expectedProjectUpdatedAt = launchPrevExpProj
			test.expectedStartAdmissionRevision = launchPrevExpRev
			releasePassiveOperationTokenLocked(test)
		}
		if !phase2MinAnchor.IsZero() && phase2MinAnchor.After(test.stopAtMinAnchorAt) {
			test.stopAtMinAnchorAt = phase2MinAnchor
		}
		var phase2StopAtErr error
		phase2StopAtSnap, phase2StopAtErr = recomputeManagedTestDurationForStopAtLocked(test, workerPhase2StopAtNow)
		if phase2StopAtErr != nil {
			rollbackLaunchToShakeoutLocked(false)
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(phase2StopAtErr)
			return resp
		}
		if err := tr.markTestInitializingLockedWithExpectedTerm(test, &workerTerm); err != nil {
			rollbackLaunchToShakeoutLocked(false)
			tr.mu.Unlock()
			exitShakeoutWindowAfterLaunchFailure(err)
			return resp
		}
		owned, initErr := tr.persistManagedTestStartOutsideLockLocked(test, "INITIALIZING")
		if owned {
			test.pendingInlineShakeoutLaunch = nil
		}
		if initErr != nil {
			if owned {
				rollbackLaunchToShakeoutLocked(true)
			}
			tr.mu.Unlock()
			if owned && phase2Retryable && errors.Is(initErr, errStartAdmissionEvidenceStale) {
				continue
			}
			if owned {
				exitShakeoutWindowAfterLaunchFailure(fmt.Errorf("persist inline shakeout launch: %w", initErr))
				return resp
			}
			return s.resolveWorkerPostCommitOwnershipLossGrantResponse(
				req, expectedProjectID, expectedStartTime, expectedIncarnation,
				"persist inline shakeout launch", initErr, true, true,
			)
		}
		if launchPrevCancel != nil {
			launchPrevCancel()
		}
		releasePassiveOperationTokenLocked(test)
		recordCommittedGrantIDLocked(test, req.GrantID)
		tr.broadcastEvent("script_shakeout_passed", cloneManagedTestLifecycleEvent(test))
		tr.recordTestStartActivity(test, opts.actor)
		prepared := test
		tr.mu.Unlock()

		go tr.runTest(prepared)
		resp.Accepted = true
		resp.CommittedInWindow = true
		if !req.AsyncDispatch {
			if latest, ok := s.waitForStartResponseState(req.TestID); ok {
				resp.OutcomeStatus = latest.Status
				resp.Test = maskManagedTest(latest)
				return resp
			}
		}
		if latest, ok := tr.GetTest(req.TestID); ok {
			resp.OutcomeStatus = latest.Status
			resp.Test = maskManagedTest(latest)
		} else {
			resp.OutcomeStatus = "INITIALIZING"
		}
		return resp
	}
	return resp
}

const grantOrphanPickupGrace = 2 * time.Second

func (s *Server) sweepGrantPlacementCycle(ctx context.Context, immediate bool) {
	if s == nil || s.runner == nil || !s.scaleOutEnabled || !s.runner.isExecutionLeader() {
		return
	}
	ownSlot := s.runner.runnerExecutionSlot()
	if ownSlot == 0 {
		s.logPlacementSweepBind(0, s.bindAndValidateSlotGeneratorTargets(0))
		s.sweepExpiredPrimaryGrants(ctx)
		return
	}
	s.logPlacementSweepBind(ownSlot, s.bindAndValidateSlotGeneratorTargets(ownSlot))
	s.resumeRetainedWorkerShakeoutOutcomes(ownSlot)
	s.pollPendingWorkerGrants(ctx, ownSlot, immediate)
}

// placementSweepBindLog rate-limits the placement sweep's log of the slot's
// generator target bind, which it repeats every second (R10 L2): a failure
// is logged at once, then again only when its error changes or every
// slotTargetOverlapLogEvery while it lasts, and the bind's recovery once.
type placementSweepBindLog struct {
	mu      sync.Mutex
	failing map[int]placementSweepBindFailure
}

type placementSweepBindFailure struct {
	msg string
	at  time.Time
}

// note records the bind result for slot and reports whether to log it as a
// failure (warn) or as the end of one (recovered).
func (l *placementSweepBindLog) note(slot int, err error) (warn, recovered bool) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	last, failing := l.failing[slot]
	if err == nil {
		delete(l.failing, slot)
		return false, failing
	}
	msg := err.Error()
	if failing && last.msg == msg && now.Sub(last.at) < slotTargetOverlapLogEvery {
		return false, false
	}
	if l.failing == nil {
		l.failing = make(map[int]placementSweepBindFailure)
	}
	l.failing[slot] = placementSweepBindFailure{msg: msg, at: now}
	return true, false
}

func (s *Server) logPlacementSweepBind(slot int, err error) {
	warn, recovered := s.placementSweepBindLog.note(slot, err)
	switch {
	case warn && slot == 0:
		slog.Warn("failed to refresh slot 0 generator targets during placement sweep", "error", err, "repeated_every", slotTargetOverlapLogEvery)
	case warn:
		slog.Warn("failed to refresh worker slot generator targets during placement sweep", "slot", slot, "error", err, "repeated_every", slotTargetOverlapLogEvery)
	case recovered:
		slog.Info("placement sweep generator target refresh succeeded again", "slot", slot)
	}
}

type retainedWorkerShakeoutCandidate struct {
	id                string
	grantID           string
	releaseSlot       bool
	hasWakeMetadata   bool
	promoteOnSuccess  bool
	waitKind          string
	terminalError     string
	wakePendingReason string
}

func (s *Server) resumeRetainedWorkerShakeoutOutcomes(ownSlot int) {
	if s == nil || s.runner == nil || ownSlot < 1 {
		return
	}
	term, err := s.runner.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	s.runner.mu.RLock()
	var candidates []retainedWorkerShakeoutCandidate
	for id, test := range s.runner.tests {
		if test == nil || test.executionSlot != ownSlot {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(test.Status), "SHAKEOUT") &&
			test.pendingScriptShakeoutOutcome != nil &&
			test.passiveOperationToken == "" &&
			s.runner.inFlightGrants[id] == 0 {
			outcome := test.pendingScriptShakeoutOutcome
			grantID := strings.TrimSpace(test.lastGrantID)
			if grantID == "" && outcome.LastGrantOutcome != nil {
				grantID = strings.TrimSpace(outcome.LastGrantOutcome.GrantID)
			}
			cand := retainedWorkerShakeoutCandidate{
				id:          id,
				grantID:     grantID,
				releaseSlot: outcome.Report.Passed && outcome.ReleaseSlotPlacement,
			}
			if outcome.HasWakeMetadata {
				cand.hasWakeMetadata = true
				cand.promoteOnSuccess = outcome.WakePromoteOnSuccess
				cand.waitKind = outcome.WakeWaitKind
				cand.terminalError = outcome.WakeTerminalError
				cand.wakePendingReason = outcome.WakePendingReason
			} else {
				cand.promoteOnSuccess = strings.EqualFold(strings.TrimSpace(outcome.PassStatus), "PENDING")
				cand.wakePendingReason = strings.TrimSpace(outcome.PendingReason)
				if outcome.LastGrantOutcome != nil && strings.TrimSpace(outcome.LastGrantOutcome.ErrorCode) == "no_usable_generator" {
					cand.waitKind = "generator"
				} else if strings.HasPrefix(strings.ToLower(cand.wakePendingReason), "waiting for peak pod capacity:") {
					cand.waitKind = "pod"
				} else if outcome.VerificationPending {
					cand.waitKind = "retry"
					cand.wakePendingReason = ""
				} else if outcome.Report.Passed && cand.promoteOnSuccess {
					cand.waitKind = "retry"
				}
			}
			candidates = append(candidates, cand)
		}
	}
	s.runner.mu.RUnlock()
	for _, cand := range candidates {
		if s.runner.executionLeaseTermEnded(term) {
			return
		}
		if unlockControl, lErr := s.runner.lockTestLifecycleControl(context.Background(), cand.id); lErr == nil {
			err := s.runner.resumePendingScriptShakeoutOutcome(cand.id, &term)
			var gateErr *ScriptShakeoutGateError
			transitioned := err == nil || errors.As(err, &gateErr)
			if !transitioned && errors.Is(err, errStartAdmissionEvidenceStale) {
				s.runner.mu.RLock()
				cur := s.runner.tests[cand.id]
				transitioned = cur != nil && !strings.EqualFold(strings.TrimSpace(cur.Status), "SHAKEOUT") && !isTerminalTestStatus(cur.Status)
				s.runner.mu.RUnlock()
			}
			if transitioned {
				var curStatus, resolvedGrantID string
				var fanoutDirty, wakeReady bool
				s.runner.mu.Lock()
				if cur := s.runner.tests[cand.id]; cur != nil && !strings.EqualFold(strings.TrimSpace(cur.Status), "SHAKEOUT") && !isTerminalTestStatus(cur.Status) {
					curStatus = strings.ToUpper(strings.TrimSpace(cur.Status))
					if curStatus == "PENDING" || curStatus == "QUEUED" || curStatus == "SHAKEOUT_REVIEW" {
						wakeReady = true
						resolvedGrantID = firstNonEmpty(strings.TrimSpace(cur.lastGrantID), cand.grantID)
						shouldRelease := err == nil && curStatus != "SHAKEOUT_REVIEW" && cand.releaseSlot && cur.placementState != "bound_idle"
						fanoutDirty = s.runner.clearNonRunningShakeoutGrantStateLocked(cur, resolvedGrantID, shouldRelease)
					}
				}
				s.runner.mu.Unlock()
				if fanoutDirty {
					s.runner.notifyFanoutStateChanged()
				}
				if wakeReady {
					if curStatus == "SHAKEOUT_REVIEW" {
						s.runner.notifyPrimaryPromotionWakeWithGrantTerminalError(cand.id, resolvedGrantID, "post_shakeout_outcome", "")
					} else if cand.promoteOnSuccess {
						s.runner.notifyPrimaryPromotionWakeWithGrantDetails(cand.id, resolvedGrantID, "post_shakeout_pending", cand.waitKind, cand.wakePendingReason, cand.terminalError)
					} else {
						s.runner.notifyPrimaryPromotionWakeWithGrantTerminalError(cand.id, resolvedGrantID, "post_shakeout_outcome", cand.terminalError)
					}
				}
			} else if !shakeoutOutcomePersistRetryable(err) {
				s.runner.clearNonRunningShakeoutOutcomeOnError(cand.id)
			}
			unlockControl()
		}
	}
}

func (s *Server) pollPendingWorkerGrants(ctx context.Context, ownSlot int, immediate bool) {
	term, err := s.runner.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	type grantCandidate struct {
		testID  string
		grantID string
		opts    StartTestOptions
	}
	s.runner.mu.RLock()
	candidates := make([]grantCandidate, 0)
	for _, test := range s.runner.tests {
		if test == nil {
			continue
		}
		if managedTestEffectivePlacementState(test) != "granted" ||
			test.grantSlot != ownSlot ||
			test.grantID == "" ||
			test.grantOwnerID != term.ownerID ||
			test.grantGeneration != term.generation {
			continue
		}
		if s.runner.inFlightGrants[test.ID] > 0 {
			continue
		}
		opts := startOptionsWithAuthorization(test, StartTestOptions{})
		if test.StartAuthorization != nil && test.StartAuthorization.GrantStartOptions != nil &&
			(test.StartAuthorization.GrantStartOptions.GrantID == "" || test.StartAuthorization.GrantStartOptions.GrantID == test.grantID) {
			if test.StartAuthorization.GrantStartOptions.OverrideCapacityShortfall {
				opts.OverrideCapacityShortfall = true
			}
			if test.StartAuthorization.GrantStartOptions.OverrideScriptShakeoutError {
				opts.OverrideScriptShakeoutError = true
			}
			if test.StartAuthorization.GrantStartOptions.SkipLaunchWindowPreflight {
				opts.SkipLaunchWindowPreflight = true
			}
		}
		subject, displayName := startAuthorizationActor(test, testCreationActor{})
		if subject != "" {
			opts.actor = testCreationActor{Type: "user", Subject: subject, DisplayName: displayName}
		}
		candidates = append(candidates, grantCandidate{
			testID:  test.ID,
			grantID: test.grantID,
			opts:    opts,
		})
	}
	s.runner.mu.RUnlock()

	now := time.Now().UTC()
	activeGrantSet := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		activeGrantSet[c.grantID] = struct{}{}
	}
	s.runner.slotPlacementMu.Lock()
	for grantID := range s.runner.grantFirstSeenAt {
		if _, ok := activeGrantSet[grantID]; !ok {
			delete(s.runner.grantFirstSeenAt, grantID)
		}
	}
	for grantID := range s.runner.wokenGrantIDs {
		if _, ok := activeGrantSet[grantID]; !ok {
			delete(s.runner.wokenGrantIDs, grantID)
		}
	}
	dueCandidates := make([]grantCandidate, 0, len(candidates))
	for _, c := range candidates {
		_, woken := s.runner.wokenGrantIDs[c.grantID]
		if immediate || woken {
			dueCandidates = append(dueCandidates, c)
			continue
		}
		if s.runner.grantFirstSeenAt == nil {
			s.runner.grantFirstSeenAt = make(map[string]time.Time)
		}
		firstSeen, seen := s.runner.grantFirstSeenAt[c.grantID]
		if !seen {
			s.runner.grantFirstSeenAt[c.grantID] = now
			continue
		}
		if !now.Before(firstSeen.Add(grantOrphanPickupGrace)) {
			dueCandidates = append(dueCandidates, c)
		}
	}
	s.runner.slotPlacementMu.Unlock()

	for _, c := range dueCandidates {
		if ctx.Err() != nil {
			return
		}
		req := executeStartGrantRequest{
			TestID:                      c.testID,
			GrantID:                     c.grantID,
			GrantSlot:                   ownSlot,
			GrantOwnerID:                term.ownerID,
			GrantGeneration:             term.generation,
			OverrideCapacityShortfall:   c.opts.OverrideCapacityShortfall,
			OverrideScriptShakeoutError: c.opts.OverrideScriptShakeoutError,
			SkipLaunchWindowPreflight:   c.opts.SkipLaunchWindowPreflight,
			AsyncDispatch:               true,
			Actor:                       c.opts.actor,
		}
		s.launchBackground(func() {
			s.runner.slotPlacementMu.Lock()
			cachedRefused, hasCached := s.runner.refusedWorkerGrants[c.grantID]
			completed, hasCompleted := s.runner.completedWorkerGrants[c.grantID]
			s.runner.slotPlacementMu.Unlock()
			var resp executeStartGrantResponse
			if hasCached && cachedRefused.testID == c.testID {
				resp = cachedRefused.resp
			} else if hasCompleted && completed.testID == c.testID {
				resp = completed.resp
			} else {
				rCtx, cancel := context.WithTimeout(context.Background(), forwardedPeerWriteMinWindow)
				defer cancel()
				resp = s.executeWorkerStartGrant(rCtx, req)
			}
			if resp.RefusedPreWindow && !resp.CommittedInWindow &&
				resp.ErrorCode != "start_admission_temporarily_unavailable" &&
				resp.ErrorCode != "execution_term_ended" {
				vCtx, vCancel := context.WithTimeout(context.Background(), forwardedPeerWriteMinWindow)
				defer vCancel()
				vStatus, vErr := s.postInternalPeerCommand(vCtx, 0, "void-refused-grant", voidRefusedGrantRequest{
					TestID:          c.testID,
					GrantID:         c.grantID,
					GrantSlot:       ownSlot,
					GrantOwnerID:    term.ownerID,
					GrantGeneration: term.generation,
					Response:        resp,
				}, nil, internalCommandMaxBodyBytes)
				if (vErr != nil || vStatus >= http.StatusBadRequest) && resp.ErrorCode != "no_usable_generator" && resp.DeferToPendingReason == "" {
					s.runner.notifyPrimaryPromotionWake(c.testID, "worker_grant_void")
				}
				return
			}
			stillGrantedSameGrant := true
			if resp.ErrorCode == "execution_term_ended" {
				s.runner.refreshTestProjectionFromStore(c.testID)
				s.runner.mu.RLock()
				cur := s.runner.tests[c.testID]
				stillGrantedSameGrant = cur != nil &&
					managedTestEffectivePlacementState(cur) == "granted" &&
					strings.TrimSpace(cur.grantID) == strings.TrimSpace(c.grantID)
				s.runner.mu.RUnlock()
			}
			if !resp.CommittedInWindow && (resp.RefusedPreWindow || resp.ErrorCode != "" || resp.DeferToPendingReason != "") &&
				resp.ErrorCode != "no_usable_generator" && resp.DeferToPendingReason == "" &&
				(resp.ErrorCode != "execution_term_ended" || stillGrantedSameGrant) {
				s.runner.notifyPrimaryPromotionWake(c.testID, "worker_grant_poll")
			}
		})
	}
}

func (tr *TestRunner) reconcileStaleRemoteGrantForTest(ctx context.Context, testID string, primaryTerm executionLeaseTerm) bool {
	if tr == nil || !tr.scaleOutEnabled || tr.testStore == nil || strings.TrimSpace(testID) == "" {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tr.refreshTestProjectionFromStore(testID)
	tr.mu.RLock()
	test := tr.tests[testID]
	if test == nil || managedTestEffectivePlacementState(test) != "granted" || test.grantSlot < 1 || test.grantID == "" {
		tr.mu.RUnlock()
		return false
	}
	grantID := test.grantID
	grantSlot := test.grantSlot
	grantOwner := test.grantOwnerID
	grantGen := test.grantGeneration
	tr.mu.RUnlock()

	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, hasReader := tr.testStore.(leaseReader)
	grantStore, hasGrantStore := tr.testStore.(grantIssuanceStore)
	if !hasReader || !hasGrantStore {
		return true
	}
	leaseName, err := storage.ExecutionLeaseNameForSlot(grantSlot)
	if err != nil || leaseName == "" {
		return true
	}
	leaseState, found, readErr := reader.SchedulerLeaseStateContext(ctx, leaseName)
	if readErr != nil {
		// Strict No-Void-On-Timeout: never void an uncertain grant read.
		return true
	}
	termChanged := !found || leaseState.OwnerID != grantOwner || leaseState.Generation != grantGen
	if !termChanged && leaseState.Expired && !leaseState.ExpiresAt.IsZero() {
		headroom := 2 * time.Second
		if tr.leadership != nil {
			headroom = tr.leadership.fenceHeadroom()
		}
		if termStore, ok := tr.testStore.(expiredLeaseTerminationStore); ok && !time.Now().UTC().Before(leaseState.ExpiresAt.Add(headroom)) {
			var terminated bool
			_ = tr.trackDurableWrite(func() error {
				var termErr error
				terminated, termErr = termStore.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName, grantOwner, grantGen, headroom)
				return termErr
			})
			if terminated {
				termChanged = true
			}
		}
	}
	if !termChanged {
		tr.sendBestEffortGrantWake(grantSlot, testID, grantID)
		return true
	}

	var held, voided bool
	voidErr := tr.trackDurableWrite(func() error {
		var err error
		held, voided, err = grantStore.VoidTestStartGrantIfLeaseHeld(ctx, primaryTerm.ownerID, primaryTerm.generation, testID, grantID, false)
		return err
	})
	if !held {
		return true
	}
	if voided {
		slog.Info("voided stale worker start grant inline on retry", "test_id", testID, "grant_id", grantID, "slot", grantSlot)
	}
	if voided || voidErr == nil {
		tr.refreshTestProjectionFromStore(testID)
		tr.reconcileAsyncScheduledRemoteStartOutcomeWithTerm(testID, nil, primaryTerm)
	}
	tr.mu.RLock()
	stillGranted := managedTestEffectivePlacementState(tr.tests[testID]) == "granted"
	tr.mu.RUnlock()
	return stillGranted
}

// workerSlotTerm names one worker term: a slot and the generation it stamped.
type workerSlotTerm struct {
	slot       int
	generation uint64
}

// endDeadWorkerPreExecutionTerms ends the worker terms behind in-window
// SHAKEOUT/INITIALIZING rows once they have stayed expired past the fence
// headroom (remoteWorkerInWindowTermEnded). The storage status writes end
// such a term too, but they skip a worker lease row another transaction
// holds; this sweep uses TerminateExpiredSchedulerLeaseTerm, which waits
// briefly and evicts the exact expired holder, so a worker frozen inside a
// transaction cannot keep its pre-execution rows from being reclaimed.
func (s *Server) endDeadWorkerPreExecutionTerms(ctx context.Context, terms map[workerSlotTerm]struct{}) {
	for term := range terms {
		if ctx.Err() != nil {
			return
		}
		ended, err := s.runner.remoteWorkerInWindowTermEnded(ctx, term.slot, term.generation)
		if err != nil {
			slog.Debug("dead worker term check failed", "slot", term.slot, "generation", term.generation, "error", err)
			continue
		}
		if ended {
			slog.Debug("worker term behind in-window pre-execution work has ended", "slot", term.slot, "generation", term.generation)
		}
	}
}

type vacantTerminalPlacementRow struct {
	testID string
	slot   int
}

func (s *Server) sweepExpiredPrimaryGrants(ctx context.Context) {
	if s == nil || s.runner == nil || s.store == nil || !s.runner.isPrimaryExecutionLeader() {
		return
	}
	primaryTerm, err := s.runner.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	type grantedRow struct {
		testID     string
		grantID    string
		grantSlot  int
		grantOwner string
		grantGen   uint64
		ciRun      bool
	}
	s.runner.mu.RLock()
	rows := make([]grantedRow, 0)
	vacantTerminalRows := make([]vacantTerminalPlacementRow, 0)
	deadWorkerTerms := make(map[workerSlotTerm]struct{})
	for _, test := range s.runner.tests {
		if test == nil {
			continue
		}
		if s.runner.canPrimaryReclaimOrphanedWorkerPreExecutionLocked(test) {
			deadWorkerTerms[workerSlotTerm{slot: test.executionSlot, generation: effectiveRemoteWorkerExecutionGeneration(test)}] = struct{}{}
		}
		ps := managedTestEffectivePlacementState(test)
		if ps == "in_window" && test.executionSlot >= 1 && isTerminalTestStatus(test.Status) {
			vacantTerminalRows = append(vacantTerminalRows, vacantTerminalPlacementRow{
				testID: test.ID,
				slot:   test.executionSlot,
			})
		}
		if ps != "granted" || test.grantSlot < 1 || test.grantID == "" {
			continue
		}
		_, isCI := func() (ciRunMetadata, error) { return decodeCIRunMetadata(test.MaterializationKey) }()
		rows = append(rows, grantedRow{
			testID:     test.ID,
			grantID:    test.grantID,
			grantSlot:  test.grantSlot,
			grantOwner: test.grantOwnerID,
			grantGen:   test.grantGeneration,
			ciRun:      isCI == nil,
		})
	}
	s.runner.mu.RUnlock()
	if len(vacantTerminalRows) > 0 {
		s.sweepVacantWorkerTerminalPlacements(ctx, primaryTerm, vacantTerminalRows)
	}
	s.endDeadWorkerPreExecutionTerms(ctx, deadWorkerTerms)
	if len(rows) == 0 {
		return
	}

	type leaseReader interface {
		SchedulerLeaseStateContext(ctx context.Context, name string) (storage.SchedulerLeaseState, bool, error)
	}
	reader, hasReader := s.store.(leaseReader)
	grantStore, hasGrantStore := s.store.(grantIssuanceStore)
	if !hasReader || !hasGrantStore {
		return
	}
	termStore, hasTermStore := s.store.(expiredLeaseTerminationStore)
	headroom := s.leadership.fenceHeadroom()
	now := time.Now().UTC()

	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		leaseName, err := storage.ExecutionLeaseNameForSlot(row.grantSlot)
		if err != nil || leaseName == "" {
			continue
		}
		leaseState, found, readErr := reader.SchedulerLeaseStateContext(ctx, leaseName)
		if readErr != nil {
			continue
		}
		termChanged := !found || leaseState.OwnerID != row.grantOwner || leaseState.Generation != row.grantGen
		if !termChanged && leaseState.Expired && !leaseState.ExpiresAt.IsZero() && !now.Before(leaseState.ExpiresAt.Add(headroom)) && hasTermStore {
			var terminated bool
			_ = s.runner.trackDurableWrite(func() error {
				var termErr error
				terminated, termErr = termStore.TerminateExpiredSchedulerLeaseTerm(ctx, leaseName, row.grantOwner, row.grantGen, headroom)
				return termErr
			})
			if terminated {
				termChanged = true
			}
		}
		if !termChanged {
			continue
		}
		var (
			held   bool
			voided bool
		)
		voidErr := s.runner.trackDurableWrite(func() error {
			var err error
			held, voided, err = grantStore.VoidTestStartGrantIfLeaseHeld(ctx, primaryTerm.ownerID, primaryTerm.generation, row.testID, row.grantID, false)
			return err
		})
		if !held {
			return
		}
		if !voided && voidErr == nil {
			s.runner.refreshTestProjectionFromStore(row.testID)
		}
		if voided {
			slog.Info("voided stale worker start grant after slot term change/expiry",
				"test_id", row.testID, "grant_id", row.grantID, "slot", row.grantSlot)
			s.runner.refreshTestProjectionFromStore(row.testID)
			s.runner.mu.RLock()
			cur := s.runner.tests[row.testID]
			isPending := cur != nil && strings.EqualFold(strings.TrimSpace(cur.Status), "PENDING")
			isQueuedScheduled := cur != nil && !isPending && !row.ciRun &&
				strings.EqualFold(strings.TrimSpace(cur.Status), "QUEUED") &&
				strings.TrimSpace(cur.ScenarioID) != ""
			var ciIdentity queuedStartRecoveryIdentity
			var ciIdentityOK bool
			if cur != nil && row.ciRun && queuedCIStartupRecoveryEligible(cur) {
				ciIdentity, ciIdentityOK = queuedStartRecoveryIdentityForTest(cur)
			}
			isScheduledRelated := cur != nil && !row.ciRun && strings.TrimSpace(cur.ScenarioID) != ""
			s.runner.mu.RUnlock()
			if isPending {
				if isScheduledRelated {
					s.runner.reconcileAsyncScheduledRemoteStartOutcomeWithTerm(row.testID, nil, primaryTerm)
				}
				s.runner.ReconcilePendingTests()
			} else if ciIdentityOK {
				s.runner.enqueueQueuedCIRecoveryRetryForIdentityWithTerm(row.testID, ciIdentity, primaryTerm)
			} else if isQueuedScheduled {
				if occStore, ok := s.runner.scenarioStore.(scenarioScheduleOccurrenceByTestStore); ok && occStore != nil {
					reconcileVoidedQueuedScheduled := func() error {
						if err := s.runner.requireExecutionLeaseTermCurrent(primaryTerm); err != nil {
							return err
						}
						s.runner.refreshTestProjectionFromStore(row.testID)
						occ, occErr := occStore.GetScenarioScheduleOccurrenceByTestID(row.testID)
						if occErr != nil && !errors.Is(occErr, sql.ErrNoRows) {
							return errors.Join(errStartAdmissionEvidenceStale, occErr)
						}
						s.runner.mu.RLock()
						latestCur := s.runner.tests[row.testID]
						s.runner.mu.RUnlock()
						if latestCur == nil {
							return nil
						}
						if occ != nil && occ.TestID == row.testID &&
							strings.EqualFold(strings.TrimSpace(occ.Status), "queued") &&
							strings.EqualFold(strings.TrimSpace(occ.ReasonCode), "start_retrying") {
							s.runner.enqueueQueuedCIRecoveryRetryForManagedTestWithTerm(latestCur, primaryTerm)
							return nil
						}
						if occ != nil && occ.TestID == row.testID && strings.EqualFold(strings.TrimSpace(occ.Status), "materialized") {
							var pendingErr error
							s.runner.mu.Lock()
							latest := s.runner.tests[row.testID]
							if latest == latestCur && strings.EqualFold(strings.TrimSpace(latest.Status), "QUEUED") {
								pendingErr = s.runner.markTestPendingLockedWithExpectedTerm(latest, formatPendingPromotionDeferralReason(row.testID, "re-queuing scheduled run after worker slot lease expiry"), &primaryTerm)
							}
							s.runner.mu.Unlock()
							if pendingErr != nil {
								return pendingErr
							}
						}
						if recErr := s.runner.reconcileAsyncScheduledRemoteStartOutcomeErrWithTerm(row.testID, nil, primaryTerm); recErr != nil {
							return recErr
						}
						s.runner.ReconcilePendingTests()
						return nil
					}
					if recErr := reconcileVoidedQueuedScheduled(); recErr != nil &&
						(!errors.Is(recErr, errNotExecutionLeader) || errors.Is(recErr, errStartAdmissionEvidenceStale)) {
						s.runner.enqueueTerminalRetryForTerms("voided-grant-scheduled:"+row.testID+":"+row.grantID, "reconcile voided scheduled grant", reconcileVoidedQueuedScheduled, []executionLeaseTerm{primaryTerm})
					}
				}
			}
		}
	}
}

func (s *Server) sweepVacantWorkerTerminalPlacements(ctx context.Context, primaryTerm executionLeaseTerm, rows []vacantTerminalPlacementRow) {
	if s == nil || s.runner == nil || s.store == nil || len(rows) == 0 {
		return
	}
	releaseStore, ok := s.store.(interface {
		ReleaseVacantWorkerTerminalPlacementIfLeaseHeld(context.Context, string, uint64, string, int) (bool, bool, bool, error)
	})
	if !ok {
		return
	}
	wakeArchive := false
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if s.runner.isRemoteWorkerInWindowLeaseActive(ctx, row.slot) {
			continue
		}
		var held, released, hasArchiveJob bool
		_ = s.runner.trackDurableWrite(func() error {
			var err error
			held, released, hasArchiveJob, err = releaseStore.ReleaseVacantWorkerTerminalPlacementIfLeaseHeld(ctx, primaryTerm.ownerID, primaryTerm.generation, row.testID, row.slot)
			return err
		})
		if !held {
			return
		}
		if released {
			slog.Info("released vacant worker slot terminal in_window placement", "test_id", row.testID, "slot", row.slot)
			s.runner.refreshTestProjectionFromStore(row.testID)
		} else if hasArchiveJob {
			wakeArchive = true
		}
	}
	if wakeArchive {
		s.wakeArchiveFinalizationRetry()
	}
}
